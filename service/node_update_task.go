package service

import (
	"context"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

// Node manual update orchestration. The console triggers one cross-node system
// task; whichever node claims it drives every target node through that node's
// own host-local updater webhook (Watchtower HTTP API manual mode). The webhook
// URL and token come only from a node's process environment: task payloads,
// state, API responses and logs carry node names, modes and statuses only.
const (
	NodeUpdateModeRolling  = "rolling"
	NodeUpdateModeParallel = "parallel"

	NodeUpdateStatusPending    = "pending"
	NodeUpdateStatusTriggering = "triggering"
	NodeUpdateStatusRestarting = "restarting"
	NodeUpdateStatusCompleted  = "completed"
	NodeUpdateStatusFailed     = "failed"
	NodeUpdateStatusSkipped    = "skipped"

	// NodeUpdateTaskType is the system task type of the update orchestration.
	NodeUpdateTaskType = model.SystemTaskTypeNodeUpdate

	nodeUpdateRequestTimeout = 20 * time.Second
	nodeUpdatePollInterval   = 500 * time.Millisecond
	nodeUpdateNodeTimeout    = 5 * time.Minute
)

// NodeUpdateInfo describes one selectable target node of an update request.
type NodeUpdateInfo struct {
	NodeName      string `json:"node_name"`
	Online        bool   `json:"online"`
	UpdateCapable bool   `json:"update_capable"`
	Self          bool   `json:"self,omitempty"`
}

// NodeUpdateNodeStatus is the per-node outcome row.
type NodeUpdateNodeStatus struct {
	NodeName  string `json:"node_name"`
	Status    string `json:"status"`
	StartedAt int64  `json:"started_at,omitempty"`
	Message   string `json:"message,omitempty"`
}

// NodeUpdateState is the persisted progress state of a node update task. It is
// written after every per-node transition so the console can poll it.
type NodeUpdateState struct {
	Mode       string                 `json:"mode"`
	Current    string                 `json:"current,omitempty"`
	Progress   int                    `json:"progress"`
	Total      int                    `json:"total"`
	Processed  int                    `json:"processed"`
	Nodes      []NodeUpdateNodeStatus `json:"nodes"`
	StartedAt  int64                  `json:"started_at,omitempty"`
	FinishedAt int64                  `json:"finished_at,omitempty"`
}

// nodeUpdateConfigReader returns this node's updater configuration. It is
// replaced in tests instead of mutating the process environment.
var nodeUpdateConfigReader = LoadNodeUpdateWebhookConfig

// nodeUpdatePost sends one update request to a node's local webhook.
var nodeUpdatePost = postNodeUpdateWebhook

// nodeUpdateSleep waits between status polls; replaced in tests.
var nodeUpdateSleep = func(ctx context.Context, d time.Duration) error {
	ticker := time.NewTicker(d)
	defer ticker.Stop()
	select {
	case <-ticker.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// NormalizeNodeUpdateTargets trims, rejects empty names, de-duplicates and sorts
// a node set so proofs, audit and task payloads agree on one canonical order.
func NormalizeNodeUpdateTargets(nodes []string) ([]string, bool) {
	if len(nodes) == 0 || len(nodes) > 200 {
		return nil, false
	}
	normalized := make([]string, 0, len(nodes))
	for _, node := range nodes {
		node = strings.TrimSpace(node)
		if node != "" {
			normalized = append(normalized, node)
		}
	}
	if len(normalized) == 0 {
		return nil, false
	}
	slices.Sort(normalized)
	return slices.Compact(normalized), true
}

// DescribeNodeUpdateTargets lists every reported instance with its online and
// manual update capability state, primary candidates first.
func DescribeNodeUpdateTargets(instances []*model.SystemInstance, now int64) []NodeUpdateInfo {
	targets := make([]NodeUpdateInfo, 0, len(instances))
	for _, instance := range instances {
		online := instance.LastSeenAt > 0 && now-instance.LastSeenAt <= model.SystemInstanceStaleAfterSeconds
		targets = append(targets, NodeUpdateInfo{
			NodeName:      instance.NodeName,
			Online:        online,
			UpdateCapable: instance.UpdateCapable,
			Self:          instance.NodeName == common.NodeName,
		})
	}
	slices.SortStableFunc(targets, func(a, b NodeUpdateInfo) int {
		if a.Online != b.Online {
			if a.Online {
				return -1
			}
			return 1
		}
		if a.UpdateCapable != b.UpdateCapable {
			if a.UpdateCapable {
				return -1
			}
			return 1
		}
		return strings.Compare(a.NodeName, b.NodeName)
	})
	return targets
}

var (
	errNodeUpdateInvalidMode      = errors.New("invalid node update mode")
	errNodeUpdateInvalidTarget    = errors.New("invalid node update targets")
	errNodeUpdateUnknownNode      = errors.New("unknown node")
	errNodeUpdateOfflineNode      = errors.New("node is offline")
	errNodeUpdateUnconfiguredNode = errors.New("node manual updater is not configured")
	errNodeUpdateNoTargets        = errors.New("no node is ready for manual update")
	// ErrNodeUpdateAlreadyRunning is returned by a duplicate trigger while a
	// node update task is still pending or running.
	ErrNodeUpdateAlreadyRunning     = errors.New("a node update is already in progress")
	errNodeUpdateWebhookUnavailable = errors.New("node manual updater is not configured")
)

// ValidateNodeUpdateTargets rejects unknown, offline or unconfigured nodes and
// returns the canonical target list. An empty request selects every ready
// online node.
func ValidateNodeUpdateTargets(instances []*model.SystemInstance, now int64, mode string, requested []string) ([]string, error) {
	if mode != NodeUpdateModeRolling && mode != NodeUpdateModeParallel {
		return nil, errNodeUpdateInvalidMode
	}
	byName := make(map[string]*model.SystemInstance, len(instances))
	for _, instance := range instances {
		byName[instance.NodeName] = instance
	}
	online := func(instance *model.SystemInstance) bool {
		return instance.LastSeenAt > 0 && now-instance.LastSeenAt <= model.SystemInstanceStaleAfterSeconds
	}
	var targets []string
	if len(requested) == 0 {
		for _, instance := range instances {
			if instance.UpdateCapable && online(instance) {
				targets = append(targets, instance.NodeName)
			}
		}
		slices.Sort(targets)
	} else {
		normalized, ok := NormalizeNodeUpdateTargets(requested)
		if !ok {
			return nil, errNodeUpdateInvalidTarget
		}
		for _, name := range normalized {
			instance, found := byName[name]
			if !found {
				return nil, errNodeUpdateUnknownNode
			}
			if !online(instance) {
				return nil, errNodeUpdateOfflineNode
			}
			if !instance.UpdateCapable {
				return nil, errNodeUpdateUnconfiguredNode
			}
			targets = append(targets, name)
		}
	}
	if len(targets) == 0 {
		return nil, errNodeUpdateNoTargets
	}
	return targets, nil
}

// NodeUpdateOrder returns the dispatch order. Rolling mode always updates the
// handling node last so the orchestrator finishes every other node before it
// restarts itself; other nodes keep their relative order.
func NodeUpdateOrder(mode string, targets []string, self string) []string {
	order := slices.Clone(targets)
	if mode != NodeUpdateModeRolling {
		return order
	}
	return withSelfLast(order, self)
}

func withSelfLast(order []string, self string) []string {
	if slices.Contains(order, self) {
		return append(slices.DeleteFunc(slices.Clone(order), func(name string) bool { return name == self }), self)
	}
	return slices.Clone(order)
}

// StartNodeUpdateTask creates the singleton node update task. Overlapping
// triggers are guarded by the active task lookup and the (type, active_key)
// unique index at the model layer.
func StartNodeUpdateTask(mode string, targets []string, self string) (*model.SystemTask, error) {
	order := NodeUpdateOrder(mode, targets, self)
	state := NodeUpdateState{Mode: mode, Total: len(order), StartedAt: common.GetTimestamp()}
	for _, name := range order {
		state.Nodes = append(state.Nodes, NodeUpdateNodeStatus{NodeName: name, Status: NodeUpdateStatusPending})
	}
	payload := map[string]any{"mode": mode, "nodes": order}
	active, err := model.GetActiveSystemTask(NodeUpdateTaskType)
	if err != nil {
		return nil, err
	}
	if active != nil {
		return nil, ErrNodeUpdateAlreadyRunning
	}
	task, err := model.CreateSystemTask(NodeUpdateTaskType, payload, state)
	if err != nil {
		active, activeErr := model.GetActiveSystemTask(NodeUpdateTaskType)
		if activeErr == nil && active != nil {
			return nil, ErrNodeUpdateAlreadyRunning
		}
		return nil, err
	}
	notifySystemTaskRunner()
	return task, nil
}

// DecodeNodeUpdateState decodes a system task state for the console response.
func DecodeNodeUpdateState(task *model.SystemTask) NodeUpdateState {
	var state NodeUpdateState
	if task != nil {
		_ = task.DecodeState(&state)
	}
	return state
}

// nodeUpdateRunner executes a claimed node update task on the handling node.
type nodeUpdateRunner struct {
	runnerID string
	task     *model.SystemTask
	state    NodeUpdateState
	self     string
	mode     string
	order    []string
}

func (runner *nodeUpdateRunner) persist(ctx context.Context) error {
	return model.UpdateSystemTaskStateWithContext(ctx, runner.task.TaskID, runner.runnerID, runner.state)
}

func (runner *nodeUpdateRunner) refreshProgress() {
	processed := 0
	for _, node := range runner.state.Nodes {
		if node.Status == NodeUpdateStatusCompleted || node.Status == NodeUpdateStatusSkipped {
			processed++
		}
	}
	runner.state.Processed = processed
	if runner.state.Total > 0 {
		runner.state.Progress = processed * 100 / runner.state.Total
	}
}

func (runner *nodeUpdateRunner) findNode(name string) *NodeUpdateNodeStatus {
	for i := range runner.state.Nodes {
		if runner.state.Nodes[i].NodeName == name {
			return &runner.state.Nodes[i]
		}
	}
	return nil
}

func (runner *nodeUpdateRunner) setNode(ctx context.Context, name, status, message string) {
	node := runner.findNode(name)
	if node == nil {
		return
	}
	node.Status = status
	if node.StartedAt == 0 && status != NodeUpdateStatusPending && status != NodeUpdateStatusSkipped {
		node.StartedAt = common.GetTimestamp()
	}
	if message != "" {
		node.Message = message
	}
	runner.refreshProgress()
	runner.persistLogged(ctx)
}

func (runner *nodeUpdateRunner) persistLogged(ctx context.Context) {
	if err := runner.persist(ctx); err != nil {
		runner.logLock(err)
	}
}

func (runner *nodeUpdateRunner) logLock(err error) {
	if errors.Is(err, model.ErrSystemTaskLockLost) {
		common.SysLog(common.LogText("node update task %s lock lost", runner.task.TaskID))
		return
	}
	common.SysLog(common.LogText("node update task %s state update failed", runner.task.TaskID))
}

// snapshotNode captures the heartbeat facts used to detect a restart.
type nodeUpdateSnapshot struct {
	startedAt int64
	bootID    string
	lastSeen  int64
}

func (runner *nodeUpdateRunner) readNode(name string) (nodeUpdateSnapshot, bool, error) {
	var instance model.SystemInstance
	err := model.DB.Where("node_name = ?", name).Take(&instance).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nodeUpdateSnapshot{}, false, nil
		}
		return nodeUpdateSnapshot{}, false, err
	}
	var info SystemInstanceInfo
	_ = common.UnmarshalJsonStr(instance.Info, &info)
	return nodeUpdateSnapshot{startedAt: instance.StartedAt, bootID: info.BootID, lastSeen: instance.LastSeenAt}, true, nil
}

// waitForRestart polls the node's heartbeat until its boot identity or start
// time moves past the captured baseline and the row is fresh again.
func (runner *nodeUpdateRunner) waitForRestart(ctx context.Context, name string, baseline nodeUpdateSnapshot) (bool, string) {
	deadline := time.Now().Add(nodeUpdateNodeTimeout)
	for {
		if ctx.Err() != nil {
			return false, "cancelled"
		}
		current, found, err := runner.readNode(name)
		if err != nil {
			return false, "status query failed"
		}
		if found {
			now := common.GetTimestamp()
			fresh := now-current.lastSeen <= model.SystemInstanceStaleAfterSeconds
			bootMoved := baseline.bootID != "" && current.bootID != "" && current.bootID != baseline.bootID
			restarted := current.startedAt > baseline.startedAt || bootMoved
			if restarted && fresh && current.lastSeen >= baseline.lastSeen {
				return true, ""
			}
		}
		if time.Now().After(deadline) {
			return false, "timed out waiting for the node to restart"
		}
		if err := nodeUpdateSleep(ctx, nodeUpdatePollInterval); err != nil {
			return false, "cancelled"
		}
	}
}

func (runner *nodeUpdateRunner) run(ctx context.Context) {
	var payload struct {
		Mode  string   `json:"mode"`
		Nodes []string `json:"nodes"`
	}
	if err := runner.task.DecodePayload(&payload); err != nil || len(payload.Nodes) == 0 ||
		(payload.Mode != NodeUpdateModeRolling && payload.Mode != NodeUpdateModeParallel) {
		runner.finish(ctx, model.SystemTaskStatusFailed, "invalid node update task payload")
		return
	}
	runner.mode = payload.Mode
	runner.order = NodeUpdateOrder(payload.Mode, payload.Nodes, runner.self)
	runner.state = NodeUpdateState{
		Mode:      payload.Mode,
		Total:     len(runner.order),
		StartedAt: common.GetTimestamp(),
	}
	for _, name := range runner.order {
		runner.state.Nodes = append(runner.state.Nodes, NodeUpdateNodeStatus{NodeName: name, Status: NodeUpdateStatusPending})
	}
	runner.persistLogged(ctx)

	if payload.Mode == NodeUpdateModeParallel {
		runner.runParallel(ctx)
		return
	}
	runner.runRolling(ctx)
}

func (runner *nodeUpdateRunner) runParallel(ctx context.Context) {
	type result struct {
		name    string
		ok      bool
		message string
	}
	results := make(chan result, len(runner.order))
	// Mark every node as triggering first, then dispatch all requests
	// concurrently. Only the runner goroutine mutates runner.state.
	for _, name := range runner.order {
		runner.setNode(ctx, name, NodeUpdateStatusTriggering, "")
	}
	for _, name := range runner.order {
		node := name
		go func() {
			requestCtx, cancel := context.WithTimeout(ctx, nodeUpdateRequestTimeout)
			defer cancel()
			ok, message := runner.triggerUpdater(requestCtx)
			results <- result{name: node, ok: ok, message: message}
		}()
	}
	for range runner.order {
		res := <-results
		if res.ok {
			runner.setNode(ctx, res.name, NodeUpdateStatusCompleted, res.message)
		} else {
			runner.setNode(ctx, res.name, NodeUpdateStatusFailed, res.message)
		}
	}
	runner.finishWithState(ctx)
}

func (runner *nodeUpdateRunner) runRolling(ctx context.Context) {
	for _, name := range runner.order {
		if ctx.Err() != nil {
			runner.skipPending(ctx, "cancelled")
			runner.finish(ctx, model.SystemTaskStatusFailed, "node update cancelled")
			return
		}
		if name == runner.self {
			runner.restartSelfLast(ctx)
			return
		}
		baseline, found, err := runner.readNode(name)
		if err != nil {
			runner.failRolling(ctx, name, "status query failed")
			return
		}
		if !found {
			runner.failRolling(ctx, name, "node is no longer registered")
			return
		}
		runner.state.Current = name
		runner.setNode(ctx, name, NodeUpdateStatusTriggering, "")
		requestCtx, cancel := context.WithTimeout(ctx, nodeUpdateRequestTimeout)
		ok, message := runner.triggerUpdater(requestCtx)
		cancel()
		if !ok {
			runner.failRolling(ctx, name, message)
			return
		}
		runner.setNode(ctx, name, NodeUpdateStatusRestarting, "")
		restarted, waitMessage := runner.waitForRestart(ctx, name, baseline)
		if !restarted {
			runner.failRolling(ctx, name, waitMessage)
			return
		}
		runner.setNode(ctx, name, NodeUpdateStatusCompleted, "")
	}
	runner.state.Current = ""
	runner.finishWithState(ctx)
}

// restartSelfLast records the handling node as completed, persists the task as
// finished, then requests this node's restart. The process cannot observe its
// own replacement, so the accepted request is the terminal outcome.
func (runner *nodeUpdateRunner) restartSelfLast(ctx context.Context) {
	runner.state.Current = runner.self
	runner.setNode(ctx, runner.self, NodeUpdateStatusTriggering, "")
	requestCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), nodeUpdateRequestTimeout)
	ok, message := runner.triggerUpdater(requestCtx)
	cancel()
	if !ok {
		runner.failRolling(ctx, runner.self, message)
		return
	}
	runner.setNode(ctx, runner.self, NodeUpdateStatusCompleted, "")
	runner.state.Current = ""
	runner.finishWithState(ctx)
}

func (runner *nodeUpdateRunner) failRolling(ctx context.Context, name, message string) {
	runner.setNode(ctx, name, NodeUpdateStatusFailed, message)
	runner.skipPending(ctx, "skipped after an earlier node failed")
	runner.state.Current = ""
	runner.finish(ctx, model.SystemTaskStatusFailed, "node update failed: "+name)
}

func (runner *nodeUpdateRunner) skipPending(ctx context.Context, message string) {
	for i := range runner.state.Nodes {
		if runner.state.Nodes[i].Status == NodeUpdateStatusPending {
			runner.state.Nodes[i].Status = NodeUpdateStatusSkipped
			runner.state.Nodes[i].Message = message
		}
	}
	runner.refreshProgress()
	runner.persistLogged(ctx)
}

func (runner *nodeUpdateRunner) finishWithState(ctx context.Context) {
	status := model.SystemTaskStatusSucceeded
	message := ""
	for _, node := range runner.state.Nodes {
		if node.Status == NodeUpdateStatusFailed {
			status = model.SystemTaskStatusFailed
			message = "node update failed: " + node.NodeName
			break
		}
	}
	runner.finish(ctx, status, message)
}

func (runner *nodeUpdateRunner) finish(ctx context.Context, status model.SystemTaskStatus, errorMessage string) {
	runner.state.FinishedAt = common.GetTimestamp()
	runner.refreshProgress()
	runner.persistLogged(ctx)
	if err := model.FinishSystemTaskWithContext(ctx, runner.task.TaskID, runner.runnerID, status, runner.state, errorMessage); err != nil {
		runner.logLock(err)
	}
}

// triggerUpdater posts the manual update request to this host's configured
// updater. The webhook target is host-local, so the same host updater updates
// each container it labels; one request per target node keeps per-node
// progress explicit.
func (runner *nodeUpdateRunner) triggerUpdater(ctx context.Context) (bool, string) {
	config := nodeUpdateConfigReader()
	if !config.Configured() {
		return false, errNodeUpdateWebhookUnavailable.Error()
	}
	return nodeUpdatePost(ctx, config, nodeUpdateRequestTimeout)
}

// NodeUpdateHandler is the SystemTaskHandler for node update orchestration.
type NodeUpdateHandler struct{}

func (NodeUpdateHandler) Type() string { return NodeUpdateTaskType }

func (NodeUpdateHandler) Run(ctx context.Context, task *model.SystemTask, runnerID string) {
	runner := &nodeUpdateRunner{runnerID: runnerID, task: task, self: common.NodeName}
	runner.run(ctx)
}

func init() {
	RegisterSystemTaskHandler(NodeUpdateHandler{})
}

// postNodeUpdateWebhook sends POST to the configured webhook with the bearer
// token. Its error messages never contain the endpoint, the token or the
// response body.
func postNodeUpdateWebhook(ctx context.Context, config NodeUpdateWebhookConfig, timeout time.Duration) (bool, string) {
	requestCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	request, err := http.NewRequestWithContext(requestCtx, http.MethodPost, config.endpoint.String(), nil)
	if err != nil {
		return false, "updater request could not be built"
	}
	request.Header.Set("Authorization", "Bearer "+config.token)
	client := &http.Client{Timeout: timeout}
	response, err := client.Do(request)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return false, "updater request timed out"
		}
		if errors.Is(ctx.Err(), context.Canceled) {
			return false, "cancelled"
		}
		// A reset after the updater accepted the restart is the expected shape:
		// the container is replaced while the connection is open.
		return true, ""
	}
	defer response.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 4096))
	switch {
	case response.StatusCode >= 200 && response.StatusCode < 300:
		return true, ""
	case response.StatusCode == http.StatusUnauthorized || response.StatusCode == http.StatusForbidden:
		return false, "updater rejected the request (authentication failed)"
	default:
		return false, "updater rejected the request (HTTP " + http.StatusText(response.StatusCode) + ")"
	}
}
