package service

import (
	"context"
	"errors"
	"os"
	"strconv"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
)

const (
	LocalMihomoStatusDisabled    = "disabled"
	LocalMihomoStatusPending     = "pending"
	LocalMihomoStatusReady       = "ready"
	LocalMihomoStatusFailed      = "failed"
	LocalMihomoStatusUnavailable = "unavailable"
	// LocalMihomoStatusUnresponsive names an online instance that never
	// reported progress within the 60-second cluster window.
	LocalMihomoStatusUnresponsive = "unresponsive"

	localMihomoReconcileInterval = 10 * time.Second

	// ReconcileLocalMihomoTimeout covers kernel startup (20s) plus plan push
	// (30s) and per-listener checks, so a slow but healthy host is never
	// cancelled mid-deploy and mislabelled as listener_failed.
	ReconcileLocalMihomoTimeout = 90 * time.Second

	// LocalMihomoUnresponsiveAfterSeconds is how long an online instance may
	// stay in a deployment phase without progress before the cluster marks it
	// unresponsive.
	LocalMihomoUnresponsiveAfterSeconds = 60
)

// Bounded per-instance failure reasons reported inside the heartbeat. The
// values name only the failing stage and never carry node passwords, secrets,
// subscription URLs or stderr text.
const (
	LocalMihomoReasonBinaryMissing     = "binary_missing"
	LocalMihomoReasonWorkDirUnwritable = "workdir_unwritable"
	LocalMihomoReasonPortInUse         = "port_in_use"
	LocalMihomoReasonConfigRejected    = "config_rejected"
	LocalMihomoReasonStartTimeout      = "start_timeout"
	LocalMihomoReasonProcessExited     = "process_exited"
	LocalMihomoReasonNodeInvalid       = "node_invalid"
	LocalMihomoReasonChainUnavailable  = "chain_unavailable"
	LocalMihomoReasonListenerFailed    = "listener_failed"
	LocalMihomoReasonDatabaseError     = "database_error"
)

// LocalMihomoReason is the bounded failure detail published with a failed
// instance status.
type LocalMihomoReason struct {
	Code   string `json:"code"`
	Detail string `json:"detail,omitempty"`
	Exit   string `json:"exit,omitempty"`
	Node   string `json:"node,omitempty"`
	Port   int    `json:"port,omitempty"`
}

// SystemInstanceMihomoInfo reports this instance's local managed Mihomo status
// inside its periodic heartbeat so every node can project cluster readiness.
// Phase is an optional coarse stage (waiting, starting, applying, checking)
// carried while the instance is still pending.
type SystemInstanceMihomoInfo struct {
	Status  string             `json:"status"`
	Phase   string             `json:"phase,omitempty"`
	Applied int                `json:"applied"`
	Reason  *LocalMihomoReason `json:"reason,omitempty"`
	// DeployStartedAt is the unix second this deployment attempt began. Pending instances that have not reported progress within the
	// unresponsive window are projected as unresponsive from this timestamp,
	// not from the heartbeat's LastSeenAt.
	DeployStartedAt int64 `json:"deploy_started_at,omitempty"`
	// Skipped lists nodes this instance could not apply. Those nodes stay
	// unavailable here while the remaining nodes become ready.
	Skipped []LocalMihomoReason `json:"skipped,omitempty"`
}

// StatusOrUnavailable projects a reported status onto the bounded set.
func (info SystemInstanceMihomoInfo) Projected() SystemInstanceMihomoInfo {
	switch info.Status {
	case LocalMihomoStatusPending, LocalMihomoStatusReady, LocalMihomoStatusFailed,
		LocalMihomoStatusDisabled, LocalMihomoStatusUnavailable, LocalMihomoStatusUnresponsive:
	default:
		info.Status = LocalMihomoStatusUnavailable
	}
	if info.Status == LocalMihomoStatusReady && info.Reason != nil {
		info.Reason = nil
	}
	return info
}

type localMihomoRoleInfo struct {
	IsMaster bool `json:"is_master"`
}

// LocalMihomoMasterFrom reports whether a raw instance heartbeat names this
// instance as the master node.
func LocalMihomoMasterFrom(raw string) bool {
	var payload struct {
		Role localMihomoRoleInfo `json:"role"`
	}
	return common.UnmarshalJsonStr(raw, &payload) == nil && payload.Role.IsMaster
}

func localMihomoFailure(code string, detail string) SystemInstanceMihomoInfo {
	return SystemInstanceMihomoInfo{Status: LocalMihomoStatusFailed,
		Reason: &LocalMihomoReason{Code: code, Detail: detail}}
}

// NodeRelayDomain returns the configured HTTPS relay origin for nodeName from
// the trusted local runtime snapshot, or "" when no domain is bound.
func NodeRelayDomain(name string) string {
	if name == "" {
		return ""
	}
	snapshot := nodeEgressRuntimeSnapshot()
	if snapshot == nil || len(snapshot.NodeDomains) == 0 {
		return ""
	}
	return snapshot.NodeDomains[name]
}

// NodeRelayDomainSecret returns the shared secret used for domain-mode node
// egress authentication. Explicit NODE_RELAY_SECRET (>=32 bytes) takes priority;
// otherwise the SecretBox-sealed cluster secret from the trusted egress snapshot
// is opened. Returns nil (fail-closed) when neither is available.
func NodeRelayDomainSecret() []byte {
	if secret := os.Getenv("NODE_RELAY_SECRET"); len(secret) >= 32 {
		return []byte(secret)
	}
	snapshot := nodeEgressRuntimeSnapshot()
	if snapshot == nil || snapshot.ClusterSecretEnvelope == "" {
		return nil
	}
	secret, err := model.OpenNodeRelayClusterSecret(snapshot.ClusterSecretEnvelope)
	if err != nil || len(secret) < 32 {
		clear(secret)
		return nil
	}
	return secret
}

type localMihomoManager struct {
	mu            sync.Mutex
	reconcileMu   sync.Mutex
	process       *ManagedMihomoProcess
	lifecycleCtx  context.Context
	managerCtx    context.Context
	managerCancel context.CancelFunc
	status        SystemInstanceMihomoInfo
	trigger       chan struct{}
	started       bool
	// wg tracks every background goroutine this manager starts so a stop can
	// wait for the in-flight reconcile before the caller's resources (for a
	// test, the swapped model.DB) go away.
	wg sync.WaitGroup
}

var defaultLocalMihomoManager = &localMihomoManager{
	process: NewManagedMihomoProcess(),
	status:  SystemInstanceMihomoInfo{Status: LocalMihomoStatusDisabled, Applied: 0},
	trigger: make(chan struct{}, 1),
}

// CurrentLocalMihomoStatus returns this instance's latest local managed Mihomo
// status without blocking on process or network I/O.
func CurrentLocalMihomoStatus() SystemInstanceMihomoInfo {
	defaultLocalMihomoManager.mu.Lock()
	defer defaultLocalMihomoManager.mu.Unlock()
	return defaultLocalMihomoManager.status
}

func currentSystemInstanceMihomoInfo() *SystemInstanceMihomoInfo {
	status := CurrentLocalMihomoStatus()
	return &status
}

func setLocalMihomoStatus(next SystemInstanceMihomoInfo) bool {
	defaultLocalMihomoManager.mu.Lock()
	changed := !localMihomoInfoEqual(defaultLocalMihomoManager.status, next)
	defaultLocalMihomoManager.status = next
	defaultLocalMihomoManager.mu.Unlock()
	return changed
}

// publishLocalMihomoPhase shows deployment progress. A ready instance stays
// ready while the periodic reconcile re-checks it; only the result replaces it.
func publishLocalMihomoPhase(phase string, startedAt int64) {
	defaultLocalMihomoManager.mu.Lock()
	defer defaultLocalMihomoManager.mu.Unlock()
	if defaultLocalMihomoManager.status.Status == LocalMihomoStatusReady {
		return
	}
	defaultLocalMihomoManager.status = SystemInstanceMihomoInfo{Status: LocalMihomoStatusPending, Phase: phase, DeployStartedAt: startedAt}
}

func localMihomoInfoEqual(a, b SystemInstanceMihomoInfo) bool {
	if a.Status != b.Status || a.Phase != b.Phase || a.Applied != b.Applied || a.DeployStartedAt != b.DeployStartedAt {
		return false
	}
	if (a.Reason == nil) != (b.Reason == nil) || (a.Reason != nil && *a.Reason != *b.Reason) {
		return false
	}
	if len(a.Skipped) != len(b.Skipped) {
		return false
	}
	for i := range a.Skipped {
		if a.Skipped[i] != b.Skipped[i] {
			return false
		}
	}
	return true
}

// StartLocalMihomoManager launches the background reconciler that ensures the
// local managed Mihomo kernel matches the cluster switch and enabled node plan.
// Nothing starts while the switch is off.
func StartLocalMihomoManager(ctx context.Context) {
	if ctx == nil {
		return
	}
	defaultLocalMihomoManager.mu.Lock()
	defaultLocalMihomoManager.lifecycleCtx = ctx
	if defaultLocalMihomoManager.started {
		defaultLocalMihomoManager.mu.Unlock()
		TriggerLocalMihomoReconcile()
		return
	}
	defaultLocalMihomoManager.started = true
	defaultLocalMihomoManager.managerCtx, defaultLocalMihomoManager.managerCancel = context.WithCancel(ctx)
	defaultLocalMihomoManager.mu.Unlock()

	defaultLocalMihomoManager.wg.Add(1)
	go func() {
		defer defaultLocalMihomoManager.wg.Done()
		reconcileAndReport := func() {
			if ctx.Err() != nil {
				return
			}
			callCtx, cancel := context.WithTimeout(ctx, ReconcileLocalMihomoTimeout)
			before := CurrentLocalMihomoStatus()
			after := ReconcileLocalMihomoNow(callCtx)
			cancel()
			if !localMihomoInfoEqual(before, after) {
				reportSystemInstanceWithLog()
			}
		}
		reconcileAndReport()
		ticker := time.NewTicker(localMihomoReconcileInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-defaultLocalMihomoManager.trigger:
				reconcileAndReport()
			case <-ticker.C:
				reconcileAndReport()
			}
		}
	}()
}

// TriggerLocalMihomoReconcile schedules a non-blocking local Mihomo reconcile.
func TriggerLocalMihomoReconcile() {
	select {
	case defaultLocalMihomoManager.trigger <- struct{}{}:
	default:
	}
}

// stopLocalMihomo stops the child process, resets readiness and waits for any
// background reconcile this manager started, so a caller's resources are never
// touched after it returns.
func stopLocalMihomo() {
	defaultLocalMihomoManager.mu.Lock()
	if defaultLocalMihomoManager.managerCancel != nil {
		defaultLocalMihomoManager.managerCancel()
		defaultLocalMihomoManager.managerCancel = nil
		defaultLocalMihomoManager.managerCtx = nil
	}
	process := defaultLocalMihomoManager.process
	defaultLocalMihomoManager.status = SystemInstanceMihomoInfo{Status: LocalMihomoStatusDisabled, Applied: 0}
	defaultLocalMihomoManager.mu.Unlock()
	if process != nil {
		process.Stop()
	}
	defaultLocalMihomoManager.wg.Wait()
	model.ClearLocalMihomoReady()
}

// StopLocalMihomoManager stops the local managed kernel child process and resets
// local readiness. It never deletes any files.
func StopLocalMihomoManager() {
	stopLocalMihomo()
}

// WaitLocalMihomoIdle stops the managed kernel and blocks until every
// background reconcile this manager launched has finished. Tests call it in
// cleanup before restoring a swapped model.DB so a goroutine that outlives the
// test never reads a torn-down database handle.
func WaitLocalMihomoIdle() {
	stopLocalMihomo()
}

// ReconcileLocalMihomoNow aligns this instance's managed Mihomo process and
// listener configuration with the durable cluster switch and enabled node list.
func ReconcileLocalMihomoNow(ctx context.Context) SystemInstanceMihomoInfo {
	defaultLocalMihomoManager.reconcileMu.Lock()
	defer defaultLocalMihomoManager.reconcileMu.Unlock()

	deployStartedAt := common.GetTimestamp()
	publishLocalMihomoPhase("waiting", deployStartedAt)
	enabled, err := model.LocalMihomoEnabled(ctx)
	if err != nil {
		next := localMihomoFailure(LocalMihomoReasonDatabaseError, "")
		setLocalMihomoStatus(next)
		return next
	}
	if !enabled {
		defaultLocalMihomoManager.process.Stop()
		model.ClearLocalMihomoReady()
		next := SystemInstanceMihomoInfo{Status: LocalMihomoStatusDisabled, Applied: 0}
		setLocalMihomoStatus(next)
		return next
	}

	defaultLocalMihomoManager.mu.Lock()
	lifecycleCtx := defaultLocalMihomoManager.lifecycleCtx
	process := defaultLocalMihomoManager.process
	defaultLocalMihomoManager.mu.Unlock()

	if lifecycleCtx == nil {
		lifecycleCtx = ctx
	}
	publishLocalMihomoPhase("starting", deployStartedAt)
	secret, _, err := process.Ensure(lifecycleCtx)
	if err != nil {
		model.ClearLocalMihomoReady()
		next := managedMihomoFailureInfo(err)
		setLocalMihomoStatus(next)
		return next
	}
	publishLocalMihomoPhase("applying", deployStartedAt)
	applied, err := SyncLocalMihomo(ctx, secret)
	if err != nil {
		status := LocalMihomoStatusFailed
		if errors.Is(err, model.ErrProxyMihomoDisabled) {
			status = LocalMihomoStatusDisabled
		}
		if status == LocalMihomoStatusDisabled {
			next := SystemInstanceMihomoInfo{Status: status}
			setLocalMihomoStatus(next)
			return next
		}
		var partial *PartialPlanSyncError
		if errors.As(err, &partial) && len(partial.Skipped) > 0 {
			// A bad node must not take down the whole instance: the healthy
			// listeners are already committed, the skipped nodes are named and
			// stay unavailable here, and the instance reports ready with that
			// list so the cluster view marks only the bad nodes.
			skipped := make([]LocalMihomoReason, 0, len(partial.Skipped))
			for _, failure := range partial.Skipped {
				skipped = append(skipped, LocalMihomoReason{Code: failure.Code, Node: failure.Node, Port: failure.Port})
			}
			next := SystemInstanceMihomoInfo{Status: LocalMihomoStatusReady, Applied: applied, Skipped: skipped}
			setLocalMihomoStatus(next)
			return next
		}
		next := localMihomoSyncFailureInfo(err)
		setLocalMihomoStatus(next)
		return next
	}
	next := SystemInstanceMihomoInfo{Status: LocalMihomoStatusReady, Applied: applied}
	setLocalMihomoStatus(next)
	return next
}

// localMihomoSyncFailureInfo turns a per-node plan-push error into the bounded
// failure the instance heartbeat publishes.
func localMihomoSyncFailureInfo(err error) SystemInstanceMihomoInfo {
	var partial *PartialPlanSyncError
	if errors.As(err, &partial) && len(partial.Skipped) > 0 {
		failure := partial.Skipped[0]
		next := localMihomoFailure(failure.Code, "")
		next.Reason.Node = failure.Node
		next.Reason.Port = failure.Port
		return next
	}
	failure := &SyncLocalMihomoFailure{Code: LocalMihomoReasonConfigRejected}
	if !errors.As(err, &failure) {
		failure = &SyncLocalMihomoFailure{Code: LocalMihomoReasonConfigRejected}
	}
	next := localMihomoFailure(failure.Code, "")
	next.Reason.Node = failure.Node
	next.Reason.Port = failure.Port
	return next
}

// ReconcileLocalMihomoAsync runs one background reconcile after the switch is
// persisted. The HTTP handler returns before the kernel starts, so the dialog
// can close and each instance reports progress through its heartbeat.
func ReconcileLocalMihomoAsync() {
	defaultLocalMihomoManager.mu.Lock()
	base := defaultLocalMihomoManager.managerCtx
	if base == nil {
		base = defaultLocalMihomoManager.lifecycleCtx
	}
	if base == nil {
		base = context.Background()
	}
	defaultLocalMihomoManager.wg.Add(1)
	defaultLocalMihomoManager.mu.Unlock()
	go func(ctx context.Context) {
		defer defaultLocalMihomoManager.wg.Done()
		callCtx, cancel := context.WithTimeout(ctx, ReconcileLocalMihomoTimeout)
		defer cancel()
		ReconcileLocalMihomoNow(callCtx)
	}(base)
	TriggerLocalMihomoReconcile()
}

func defaultLifecycleContext() context.Context {
	defaultLocalMihomoManager.mu.Lock()
	defer defaultLocalMihomoManager.mu.Unlock()
	if defaultLocalMihomoManager.lifecycleCtx != nil {
		return defaultLocalMihomoManager.lifecycleCtx
	}
	return context.Background()
}

// PartialPlanSyncError reports a plan push where some nodes were skipped: the
// remaining nodes are usable on this host, and each skipped entry names its
// reason so the cluster view can mark only those nodes.
type PartialPlanSyncError struct {
	Skipped []*SyncLocalMihomoFailure
}

func (failure *PartialPlanSyncError) Error() string {
	if len(failure.Skipped) == 0 {
		return ErrMihomoSync.Error()
	}
	return failure.Skipped[0].Error()
}

func (failure *PartialPlanSyncError) Unwrap() error { return ErrMihomoSync }

// managedMihomoFailureInfo reduces a managed-process start error to the bounded
// instance reason. The exit code is kept, stderr is never copied here.
func managedMihomoFailureInfo(err error) SystemInstanceMihomoInfo {
	var startErr *managedMihomoStartError
	if errors.As(err, &startErr) {
		exitCode := ""
		if startErr.exitCode >= 0 {
			exitCode = strconv.Itoa(startErr.exitCode)
		}
		return SystemInstanceMihomoInfo{Status: LocalMihomoStatusFailed,
			Reason: &LocalMihomoReason{Code: startErr.code, Detail: startErr.detail, Exit: exitCode}}
	}
	return localMihomoFailure(LocalMihomoReasonBinaryMissing, "")
}

// SyncLocalMihomoFailure is the bounded detail reported for a failed plan push.
type SyncLocalMihomoFailure struct {
	Code string
	Node string
	Port int
}

func (failure *SyncLocalMihomoFailure) Error() string { return ErrMihomoSync.Error() }
func (failure *SyncLocalMihomoFailure) Unwrap() error { return ErrMihomoSync }

// ReportLocalMihomoProgress pushes a pending-phase change to the heartbeat right
// away when the overall status did not change.
func ReportLocalMihomoProgress(next SystemInstanceMihomoInfo) {
	if setLocalMihomoStatus(next) {
		go reportSystemInstanceWithLog()
	}
}

// CurrentLocalMihomoInfo returns the latest local status snapshot.
func CurrentLocalMihomoInfo() SystemInstanceMihomoInfo {
	defaultLocalMihomoManager.mu.Lock()
	defer defaultLocalMihomoManager.mu.Unlock()
	return defaultLocalMihomoManager.status
}

// SyncLocalMihomoClusterNow triggers an immediate local sync using the running
// managed kernel's ephemeral secret and bumps SyncTopicEgress so all other
// instances in the cluster refresh their own local kernels within seconds.
func SyncLocalMihomoClusterNow(ctx context.Context) (int, error) {
	status := ReconcileLocalMihomoNow(ctx)
	model.BumpSyncTopic(model.SyncTopicEgress)
	go reportSystemInstanceWithLog()
	switch status.Status {
	case LocalMihomoStatusReady:
		return status.Applied, nil
	case LocalMihomoStatusDisabled:
		return 0, model.ErrProxyMihomoDisabled
	case LocalMihomoStatusFailed:
		if status.Reason != nil {
			return 0, NewManagedMihomoError(ManagedMihomoReason{Code: status.Reason.Code, Detail: status.Reason.Detail}, ErrMihomoSync)
		}
		return 0, ErrMihomoSync
	case LocalMihomoStatusUnavailable:
		return 0, ErrManagedMihomoUnavailable
	default:
		return 0, ErrMihomoSync
	}
}
