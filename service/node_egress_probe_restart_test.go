package service

import (
	"context"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/alicebob/miniredis/v2"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func probeRestartRedis(t *testing.T) {
	t.Helper()
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	previousRDB, previousEnabled := common.RDB, common.RedisEnabled
	common.RDB, common.RedisEnabled = client, true
	t.Cleanup(func() {
		common.RDB, common.RedisEnabled = previousRDB, previousEnabled
		_ = client.Close()
	})
	nodeEgressProbes.Lock()
	previous := nodeEgressProbes.observations
	nodeEgressProbes.observations = map[nodeEgressProbeKey]NodeEgressProbeObservation{}
	nodeEgressProbes.Unlock()
	t.Cleanup(func() {
		nodeEgressProbes.Lock()
		nodeEgressProbes.observations = previous
		nodeEgressProbes.Unlock()
	})
}

// TestNodeEgressProbeRestartKeepsLastResult is the "the state does not
// remember" case on one instance: after the observing process loses its memory,
// the list still shows the last result and its time from the shared record. That
// record never grants forwarding eligibility.
func TestNodeEgressProbeRestartKeepsLastResult(t *testing.T) {
	probeRestartRedis(t)
	now := common.GetTimestamp()
	instance := &model.SystemInstance{NodeName: "probe-restart-node", StartedAt: 1700000001, LastSeenAt: now}
	info := &SystemInstanceEgressInfo{}
	latency := int64(7)
	recordNodeEgressProbe(instance, info, NodeEgressProbeObservation{Eligible: true, CheckedAt: &now, LatencyMs: &latency}, now)

	nodeEgressProbes.Lock()
	nodeEgressProbes.observations = map[nodeEgressProbeKey]NodeEgressProbeObservation{}
	nodeEgressProbes.Unlock()

	display := NodeEgressProbeState(instance, info, now)
	require.NotNil(t, display.CheckedAt, "the last result and its time must survive a restart")
	assert.Equal(t, now, *display.CheckedAt)
	assert.Equal(t, NodeEgressProbeStateOnline, display.State)
	assert.Equal(t, common.GetNodeIdentity().Name, display.ObservedBy)
	assert.False(t, nodeEgressProbeEligibleForRelay(instance, info, now), "a shared record never authorizes forwarding")
}

// TestNodeEgressProbeRoundIgnoresStaleSnapshot proves a background round still
// probes while a channel revision has been applied by the sync topic but the
// runtime snapshot was not republished: probing answers reachability, and the
// forwarding digest check stays where it is.
func TestNodeEgressProbeRoundIgnoresStaleSnapshot(t *testing.T) {
	probeRestartRedis(t)
	snapshot := egressHotfixSnapshot(7, 7)
	useEgressReview2Snapshot(t, snapshot, 7)
	nodeSync.mu.Lock()
	nodeSync.states[model.SyncTopicChannels] = NodeSyncTopicState{Revision: 8, AppliedAt: common.GetTimestamp()}
	nodeSync.mu.Unlock()
	require.False(t, nodeEgressSnapshotIsCurrent(snapshot))

	local := &model.SystemInstance{NodeName: common.GetNodeIdentity().Name, StartedAt: common.StartTime, LastSeenAt: common.GetTimestamp()}
	previousLookup := nodeEgressInstanceLookup
	nodeEgressInstanceLookup = func(name string, _ int64) *model.SystemInstance {
		if name == local.NodeName {
			return local
		}
		return nil
	}
	t.Cleanup(func() { nodeEgressInstanceLookup = previousLookup })

	started := refreshNodeEgressProbes(context.Background())
	require.Positive(t, started, "a lagging snapshot must not suspend the round")
	state := NodeEgressProbeState(local, &SystemInstanceEgressInfo{}, common.GetTimestamp())
	assert.Equal(t, NodeEgressProbeStateOnline, state.State, "the local self check must still report its real result")
}
