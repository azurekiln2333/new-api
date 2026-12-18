package service

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func nodeUpdateTestConfig(t *testing.T, endpoint string, token string) NodeUpdateWebhookConfig {
	t.Helper()
	config, ok := ParseNodeUpdateWebhookConfig(endpoint, token)
	require.True(t, ok)
	return config
}

func nodeUpdateTestDB(t *testing.T) {
	t.Helper()
	require.NoError(t, model.DB.AutoMigrate(&model.SystemInstance{}, &model.SystemTask{}, &model.SystemTaskLock{}, &model.SessionSigningKeyEpoch{}))
	t.Cleanup(func() {
		model.DB.Exec("DELETE FROM system_task_locks")
		model.DB.Exec("DELETE FROM system_tasks")
		model.DB.Exec("DELETE FROM system_instances")
	})
	model.DB.Exec("DELETE FROM system_task_locks")
	model.DB.Exec("DELETE FROM system_tasks")
	model.DB.Exec("DELETE FROM system_instances")
}

func claimNodeUpdateTask(t *testing.T, task *model.SystemTask, runnerID string) {
	t.Helper()
	_, claimed, err := model.ClaimSystemTask(task.ID, NodeUpdateTaskType, runnerID, common.GetTimestamp()+60)
	require.NoError(t, err)
	require.True(t, claimed)
}

func nodeUpdateTestInstance(t *testing.T, name string, updateCapable bool, lastSeenAgo int64, startedAt int64, bootID string) {
	t.Helper()
	now := common.GetTimestamp()
	info := SystemInstanceInfo{BootID: bootID}
	require.NoError(t, model.UpsertSystemInstance(name, info, startedAt, now-lastSeenAgo))
	require.NoError(t, model.DB.Model(&model.SystemInstance{}).Where("node_name = ?", name).Update("update_capable", updateCapable).Error)
}

func TestNodeUpdateWebhookConfigValidationAndRedaction(t *testing.T) {
	valid := []struct{ raw, token string }{
		{"http://watchtower:8080/v1/update", "secret"},
		{"http://127.0.0.1:8080/v1/update", "secret"},
		{"https://host.docker.internal:8080/v1/update", "secret"},
	}
	for _, tc := range valid {
		config, ok := ParseNodeUpdateWebhookConfig(tc.raw, tc.token)
		assert.True(t, ok, tc.raw)
		assert.True(t, config.Configured())
	}
	invalid := []struct{ raw, token string }{
		{"", "secret"},
		{"http://watchtower:8080/v1/update", ""},
		{"ftp://watchtower:8080/v1/update", "secret"},
		{"file:///etc/passwd", "secret"},
		{"http:///v1/update", "secret"},
		{"http://user:pass@watchtower:8080/v1/update", "secret"},
		{":8080/v1/update", "secret"},
	}
	for _, tc := range invalid {
		config, ok := ParseNodeUpdateWebhookConfig(tc.raw, tc.token)
		assert.False(t, ok, tc.raw)
		assert.False(t, config.Configured())
	}

	var seenAuth string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenAuth = r.Header.Get("Authorization")
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()
	config := nodeUpdateTestConfig(t, server.URL+"/v1/update", "top-secret-token")
	ok, message := postNodeUpdateWebhook(context.Background(), config, 5*time.Second)
	require.True(t, ok, message)
	assert.Equal(t, "Bearer top-secret-token", seenAuth)

	unauthorized := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer unauthorized.Close()
	config = nodeUpdateTestConfig(t, unauthorized.URL+"/v1/update", "top-secret-token")
	ok, message = postNodeUpdateWebhook(context.Background(), config, 5*time.Second)
	assert.False(t, ok)
	assert.NotContains(t, message, "top-secret-token")
	assert.NotContains(t, message, unauthorized.URL)
	assert.NotContains(t, message, "watchtower")

	// A connection reset after acceptance looks like a transport error and is
	// treated as accepted so rolling mode waits on the heartbeat.
	closedServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {}))
	closedEndpoint, _ := url.Parse(closedServer.URL + "/v1/update")
	closedServer.Close()
	closed := NodeUpdateWebhookConfig{endpoint: closedEndpoint, token: "x"}
	ok, message = postNodeUpdateWebhook(context.Background(), closed, 2*time.Second)
	assert.True(t, ok, message)
}

func TestNodeUpdateTargetValidation(t *testing.T) {
	instances := []*model.SystemInstance{
		{NodeName: "a", LastSeenAt: 100, UpdateCapable: true},
		{NodeName: "b", LastSeenAt: 100, UpdateCapable: true},
		{NodeName: "c", LastSeenAt: 100, UpdateCapable: false},
		{NodeName: "d", LastSeenAt: 1, UpdateCapable: true},
	}
	now := int64(100)
	targets, err := ValidateNodeUpdateTargets(instances, now, NodeUpdateModeRolling, nil)
	require.NoError(t, err)
	assert.Equal(t, []string{"a", "b"}, targets)

	targets, err = ValidateNodeUpdateTargets(instances, now, NodeUpdateModeRolling, []string{"b", "a", "a"})
	require.NoError(t, err)
	assert.Equal(t, []string{"a", "b"}, targets)

	_, err = ValidateNodeUpdateTargets(instances, now, "invalid", []string{"a"})
	assert.ErrorIs(t, err, errNodeUpdateInvalidMode)
	_, err = ValidateNodeUpdateTargets(instances, now, NodeUpdateModeRolling, []string{"missing"})
	assert.ErrorIs(t, err, errNodeUpdateUnknownNode)
	_, err = ValidateNodeUpdateTargets(instances, now, NodeUpdateModeRolling, []string{"d"})
	assert.ErrorIs(t, err, errNodeUpdateOfflineNode)
	_, err = ValidateNodeUpdateTargets(instances, now, NodeUpdateModeRolling, []string{"c"})
	assert.ErrorIs(t, err, errNodeUpdateUnconfiguredNode)
	_, err = ValidateNodeUpdateTargets([]*model.SystemInstance{{NodeName: "c", LastSeenAt: 100}}, now, NodeUpdateModeRolling, nil)
	assert.ErrorIs(t, err, errNodeUpdateNoTargets)
}

func TestNodeUpdateOrderPutsSelfLastInRollingOnly(t *testing.T) {
	assert.Equal(t, []string{"a", "b", "self"}, NodeUpdateOrder(NodeUpdateModeRolling, []string{"self", "a", "b"}, "self"))
	assert.Equal(t, []string{"a", "b"}, NodeUpdateOrder(NodeUpdateModeRolling, []string{"a", "b"}, "self"))
	assert.Equal(t, []string{"self", "a", "b"}, NodeUpdateOrder(NodeUpdateModeParallel, []string{"self", "a", "b"}, "self"))
}

func TestNodeUpdateDuplicateTriggerGuard(t *testing.T) {
	nodeUpdateTestDB(t)
	now := common.GetTimestamp()
	nodeUpdateTestInstance(t, "a", true, 0, now-100, "boot-a")
	first, err := StartNodeUpdateTask(NodeUpdateModeRolling, []string{"a"}, "a")
	require.NoError(t, err)
	_, err = StartNodeUpdateTask(NodeUpdateModeParallel, []string{"a"}, "a")
	assert.ErrorIs(t, err, ErrNodeUpdateAlreadyRunning)
	require.NoError(t, model.DB.Model(&model.SystemTask{}).Where("task_id = ?", first.TaskID).
		Updates(map[string]any{"status": model.SystemTaskStatusSucceeded, "active_key": nil}).Error)
	next, err := StartNodeUpdateTask(NodeUpdateModeRolling, []string{"a"}, "a")
	require.NoError(t, err)
	assert.NotEqual(t, first.TaskID, next.TaskID)
}

func TestNodeUpdateRollingSelfLastAndFailureAborts(t *testing.T) {
	nodeUpdateTestDB(t)
	now := common.GetTimestamp()
	nodeUpdateTestInstance(t, "a", true, 0, now-100, "boot-a")
	nodeUpdateTestInstance(t, "b", true, 0, now-100, "boot-b")
	nodeUpdateTestInstance(t, "self", true, 0, now-100, "boot-self")

	savedConfig, savedPost, savedSleep := nodeUpdateConfigReader, nodeUpdatePost, nodeUpdateSleep
	savedNode := common.NodeName
	common.NodeName = "self"
	t.Cleanup(func() {
		nodeUpdateConfigReader, nodeUpdatePost, nodeUpdateSleep = savedConfig, savedPost, savedSleep
		common.NodeName = savedNode
	})
	nodeUpdateConfigReader = func() NodeUpdateWebhookConfig {
		return nodeUpdateTestConfig(t, "http://watchtower:8080/v1/update", "token")
	}

	var mu sync.Mutex
	var calls []string
	nodeUpdatePost = func(_ context.Context, _ NodeUpdateWebhookConfig, _ time.Duration) (bool, string) {
		mu.Lock()
		calls = append(calls, "post")
		mu.Unlock()
		return true, ""
	}
	nodeUpdateSleep = func(_ context.Context, _ time.Duration) error {
		// Simulate the remote node restarting after the request was accepted.
		model.DB.Model(&model.SystemInstance{}).Where("node_name = ?", "a").Updates(map[string]any{
			"started_at": now + 1, "last_seen_at": now + 1,
		})
		return nil
	}

	task, err := StartNodeUpdateTask(NodeUpdateModeRolling, []string{"a", "self"}, "self")
	require.NoError(t, err)
	claimNodeUpdateTask(t, task, "r1")
	(&nodeUpdateRunner{runnerID: "r1", task: task, self: "self"}).run(context.Background())

	finished, err := model.GetSystemTaskByTaskID(task.TaskID)
	require.NoError(t, err)
	require.NotNil(t, finished)
	assert.Equal(t, model.SystemTaskStatusSucceeded, finished.Status)
	var state NodeUpdateState
	require.NoError(t, finished.DecodeState(&state))
	assert.Equal(t, []string{"a", "self"}, []string{state.Nodes[0].NodeName, state.Nodes[1].NodeName})
	assert.Equal(t, NodeUpdateStatusCompleted, state.Nodes[0].Status)
	assert.Equal(t, NodeUpdateStatusCompleted, state.Nodes[1].Status)
	assert.Equal(t, 100, state.Progress)
	assert.Len(t, calls, 2)
	// A URL or token never appears in the persisted task row.
	assert.NotContains(t, finished.Payload, "watchtower")
	assert.NotContains(t, finished.Payload, "token")
	assert.NotContains(t, finished.State, "watchtower")

	// Failure aborts the remaining nodes.
	nodeUpdateTestInstance(t, "a", true, 0, now-100, "boot-a")
	nodeUpdateTestInstance(t, "b", true, 0, now-100, "boot-b")
	nodeUpdatePost = func(_ context.Context, _ NodeUpdateWebhookConfig, _ time.Duration) (bool, string) {
		return false, "updater rejected the request (authentication failed)"
	}
	task, err = StartNodeUpdateTask(NodeUpdateModeRolling, []string{"a", "b"}, "self")
	require.NoError(t, err)
	claimNodeUpdateTask(t, task, "r2")
	(&nodeUpdateRunner{runnerID: "r2", task: task, self: "self"}).run(context.Background())
	finished, err = model.GetSystemTaskByTaskID(task.TaskID)
	require.NoError(t, err)
	require.NotNil(t, finished)
	assert.Equal(t, model.SystemTaskStatusFailed, finished.Status)
	require.NoError(t, finished.DecodeState(&state))
	assert.Equal(t, NodeUpdateStatusFailed, state.Nodes[0].Status)
	assert.Equal(t, NodeUpdateStatusSkipped, state.Nodes[1].Status)
}

func TestNodeUpdateParallelTriggersAllTargets(t *testing.T) {
	nodeUpdateTestDB(t)
	now := common.GetTimestamp()
	nodeUpdateTestInstance(t, "a", true, 0, now-100, "boot-a")
	nodeUpdateTestInstance(t, "b", true, 0, now-100, "boot-b")

	savedConfig, savedPost := nodeUpdateConfigReader, nodeUpdatePost
	t.Cleanup(func() { nodeUpdateConfigReader, nodeUpdatePost = savedConfig, savedPost })
	nodeUpdateConfigReader = func() NodeUpdateWebhookConfig {
		return nodeUpdateTestConfig(t, "http://watchtower:8080/v1/update", "token")
	}
	var count atomic.Int32
	nodeUpdatePost = func(_ context.Context, _ NodeUpdateWebhookConfig, _ time.Duration) (bool, string) {
		count.Add(1)
		return true, ""
	}

	task, err := StartNodeUpdateTask(NodeUpdateModeParallel, []string{"a", "b"}, "orchestrator")
	require.NoError(t, err)
	claimNodeUpdateTask(t, task, "r3")
	(&nodeUpdateRunner{runnerID: "r3", task: task, self: "orchestrator"}).run(context.Background())
	finished, err := model.GetSystemTaskByTaskID(task.TaskID)
	require.NoError(t, err)
	require.NotNil(t, finished)
	assert.Equal(t, model.SystemTaskStatusSucceeded, finished.Status)
	assert.Equal(t, int32(2), count.Load())
	var state NodeUpdateState
	require.NoError(t, finished.DecodeState(&state))
	for _, node := range state.Nodes {
		assert.Equal(t, NodeUpdateStatusCompleted, node.Status)
	}
}

func TestSystemInstanceUpdateCapableAndSchemaRoundtrip(t *testing.T) {
	nodeUpdateTestDB(t)
	now := common.GetTimestamp()
	require.NoError(t, model.ReportSystemInstanceHeartbeatWithCapabilities("n1", SystemInstanceInfo{}, now-10, true))
	require.NoError(t, model.ReportSystemInstanceHeartbeatWithCapabilities("n2", SystemInstanceInfo{}, now-10, false))

	var n1, n2 model.SystemInstance
	require.NoError(t, model.DB.Where("node_name = ?", "n1").Take(&n1).Error)
	require.NoError(t, model.DB.Where("node_name = ?", "n2").Take(&n2).Error)
	assert.True(t, n1.UpdateCapable)
	assert.False(t, n2.UpdateCapable)
	view := n1.ToResponse(now)
	assert.True(t, view.UpdateCapable)

	// Re-running AutoMigrate over the existing schema is idempotent and the
	// flag survives a later heartbeat flip.
	require.NoError(t, model.DB.AutoMigrate(&model.SystemInstance{}))
	require.NoError(t, model.ReportSystemInstanceHeartbeatWithCapabilities("n1", SystemInstanceInfo{}, now-10, false))
	require.NoError(t, model.DB.Where("node_name = ?", "n1").Take(&n1).Error)
	assert.False(t, n1.UpdateCapable)

	// An older system_instances row created without the column reads as false.
	require.NoError(t, model.DB.Exec("ALTER TABLE system_instances DROP COLUMN update_capable").Error)
	var legacy model.SystemInstance
	require.NoError(t, model.DB.Where("node_name = ?", "n2").Take(&legacy).Error)
	assert.False(t, legacy.UpdateCapable)
	require.NoError(t, model.DB.AutoMigrate(&model.SystemInstance{}))
	require.NoError(t, model.DB.Where("node_name = ?", "n2").Take(&legacy).Error)
	assert.False(t, legacy.UpdateCapable)
	require.NoError(t, model.DB.AutoMigrate(&model.SystemInstance{}))
}
