package service

import (
	"context"
	"errors"
	"os"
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

	localMihomoReconcileInterval = 10 * time.Second
)

// SystemInstanceMihomoInfo reports this instance's local managed Mihomo status
// inside its periodic heartbeat so every node can project cluster readiness.
type SystemInstanceMihomoInfo struct {
	Status  string `json:"status"`
	Applied int    `json:"applied"`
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
	mu           sync.Mutex
	reconcileMu  sync.Mutex
	process      *ManagedMihomoProcess
	lifecycleCtx context.Context
	status       SystemInstanceMihomoInfo
	trigger      chan struct{}
	started      bool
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
	changed := defaultLocalMihomoManager.status != next
	defaultLocalMihomoManager.status = next
	defaultLocalMihomoManager.mu.Unlock()
	return changed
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
	defaultLocalMihomoManager.mu.Unlock()

	go func() {
		reconcileAndReport := func() {
			if ctx.Err() != nil {
				return
			}
			callCtx, cancel := context.WithTimeout(ctx, 25*time.Second)
			before := CurrentLocalMihomoStatus()
			after := ReconcileLocalMihomoNow(callCtx)
			cancel()
			if before != after {
				reportSystemInstanceWithLog()
			}
		}
		reconcileAndReport()
		ticker := time.NewTicker(localMihomoReconcileInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				StopLocalMihomoManager()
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

// StopLocalMihomoManager stops the local managed kernel child process and resets
// local readiness. It never deletes any files.
func StopLocalMihomoManager() {
	defaultLocalMihomoManager.mu.Lock()
	process := defaultLocalMihomoManager.process
	defaultLocalMihomoManager.status = SystemInstanceMihomoInfo{Status: LocalMihomoStatusDisabled, Applied: 0}
	defaultLocalMihomoManager.mu.Unlock()
	if process != nil {
		process.Stop()
	}
	model.ClearLocalMihomoReady()
}

// ReconcileLocalMihomoNow aligns this instance's managed Mihomo process and
// listener configuration with the durable cluster switch and enabled node list.
func ReconcileLocalMihomoNow(ctx context.Context) SystemInstanceMihomoInfo {
	defaultLocalMihomoManager.reconcileMu.Lock()
	defer defaultLocalMihomoManager.reconcileMu.Unlock()

	enabled, err := model.LocalMihomoEnabled(ctx)
	if err != nil {
		next := SystemInstanceMihomoInfo{Status: LocalMihomoStatusUnavailable, Applied: 0}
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
	if defaultLocalMihomoManager.status.Status == LocalMihomoStatusDisabled {
		defaultLocalMihomoManager.status = SystemInstanceMihomoInfo{Status: LocalMihomoStatusPending, Applied: 0}
	}
	process := defaultLocalMihomoManager.process
	defaultLocalMihomoManager.mu.Unlock()

	if lifecycleCtx == nil {
		lifecycleCtx = ctx
	}
	secret, _, err := process.Ensure(lifecycleCtx)
	if err != nil {
		model.ClearLocalMihomoReady()
		status := LocalMihomoStatusFailed
		if errors.Is(err, ErrManagedMihomoUnavailable) {
			status = LocalMihomoStatusUnavailable
		}
		next := SystemInstanceMihomoInfo{Status: status, Applied: 0}
		setLocalMihomoStatus(next)
		return next
	}
	applied, err := SyncLocalMihomo(ctx, secret)
	if err != nil {
		status := LocalMihomoStatusFailed
		if errors.Is(err, model.ErrProxyMihomoDisabled) {
			status = LocalMihomoStatusDisabled
		}
		next := SystemInstanceMihomoInfo{Status: status, Applied: 0}
		setLocalMihomoStatus(next)
		return next
	}
	next := SystemInstanceMihomoInfo{Status: LocalMihomoStatusReady, Applied: applied}
	setLocalMihomoStatus(next)
	return next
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
	case LocalMihomoStatusUnavailable:
		return 0, ErrManagedMihomoUnavailable
	default:
		return 0, ErrMihomoSync
	}
}

// IsLocalNodeSelfEligible reports whether the local node can serve egress
// directly without cross-node forwarding (used when no remote relay URL/domain
// is configured and there are no other online cluster instances requiring hops).
func IsLocalNodeSelfEligible(instances []*model.SystemInstance, localNodeName string, now int64) bool {
	if localNodeName == "" {
		return false
	}
	onlineCount := 0
	localOnline := false
	for _, instance := range instances {
		if instance == nil {
			continue
		}
		if instance.LastSeenAt > 0 && now >= instance.LastSeenAt && now-instance.LastSeenAt <= model.SystemInstanceStaleAfterSeconds {
			onlineCount++
			if instance.NodeName == localNodeName {
				localOnline = true
			}
		}
	}
	if !localOnline || onlineCount != 1 {
		return false
	}
	publication := nodeEgressSnapshotPublication.Load()
	if publication == nil || publication.runtime == nil || !nodeEgressSnapshotIsCurrent(publication.runtime) {
		return false
	}
	return nodeEgressLocalApplied(publication.runtime.Revision) && nodeEgressLocalChannelsApplied(publication.channelRevision)
}

// LocalEgressSelfProbe verifies local-only readiness on a single-node deployment.
func LocalEgressSelfProbe(instances []*model.SystemInstance, instance *model.SystemInstance) (NodeEgressProbeObservation, bool) {
	now := common.GetTimestamp()
	if instance == nil || instance.NodeName != common.GetNodeIdentity().Name {
		return NodeEgressProbeObservation{}, false
	}
	if !IsLocalNodeSelfEligible(instances, instance.NodeName, now) {
		return NodeEgressProbeObservation{}, false
	}
	zero := int64(0)
	return NodeEgressProbeObservation{
		Eligible:  true,
		LatencyMs: &zero,
		CheckedAt: &now,
		Reason:    "",
	}, true
}
