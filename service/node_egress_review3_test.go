package service

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/alicebob/miniredis/v2"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// useEgressReview3Publication publishes a fresh runtime snapshot and records
// that this node applied both topics at its revisions, the way the sync loop
// does after a reload.
func useEgressReview3Publication(t *testing.T) {
	t.Helper()
	require.NoError(t, PublishNodeEgressRuntimeSnapshot(context.Background()))
	publication := nodeEgressSnapshotPublication.Load()
	require.NotNil(t, publication)
	now := common.GetTimestamp()
	nodeSync.mu.Lock()
	if nodeSync.states == nil {
		nodeSync.states = map[string]NodeSyncTopicState{}
	}
	nodeSync.states[model.SyncTopicEgress] = NodeSyncTopicState{Revision: publication.runtime.Revision, AppliedAt: now}
	nodeSync.states[model.SyncTopicChannels] = NodeSyncTopicState{Revision: publication.channelRevision, AppliedAt: now}
	nodeSync.mu.Unlock()
}

// TestNodeEgressReview3SnapshotWait proves review item k on the wait itself: a
// channel revision already applied while the snapshot is still stale makes the
// sender wait for the republication instead of failing at once.
func TestNodeEgressReview3SnapshotWait(t *testing.T) {
	snapshot := egressHotfixSnapshot(1, 1)
	useEgressReview2Snapshot(t, snapshot, 1)
	nodeSync.mu.Lock()
	nodeSync.states[model.SyncTopicChannels] = NodeSyncTopicState{Revision: 2, AppliedAt: common.GetTimestamp()}
	nodeSync.mu.Unlock()
	require.False(t, nodeEgressSnapshotIsCurrent(snapshot))

	previousWindow, previousInterval := nodeEgressSnapshotWaitWindow, nodeEgressSnapshotPollInterval
	nodeEgressSnapshotWaitWindow, nodeEgressSnapshotPollInterval = 2*time.Second, 20*time.Millisecond
	t.Cleanup(func() {
		nodeEgressSnapshotWaitWindow, nodeEgressSnapshotPollInterval = previousWindow, previousInterval
	})
	published := make(chan struct{})
	go func() {
		time.Sleep(300 * time.Millisecond)
		nodeSync.mu.Lock()
		nodeSync.states[model.SyncTopicChannels] = NodeSyncTopicState{Revision: 1, AppliedAt: common.GetTimestamp()}
		nodeSync.mu.Unlock()
		close(published)
	}()
	read := func() *model.EgressRuntimeSnapshot {
		select {
		case <-published:
			return snapshot
		default:
			return nil
		}
	}
	started := time.Now()
	require.Same(t, snapshot, waitForCurrentNodeEgressSnapshotAt(context.Background(), read),
		"a 300ms publication delay must be absorbed")
	assert.GreaterOrEqual(t, time.Since(started), 250*time.Millisecond)
}

// TestNodeEgressReview3SnapshotWaitTimeoutAndCancel proves the wait is bounded
// and honours the request context.
func TestNodeEgressReview3SnapshotWaitTimeoutAndCancel(t *testing.T) {
	previousWindow, previousInterval := nodeEgressSnapshotWaitWindow, nodeEgressSnapshotPollInterval
	nodeEgressSnapshotWaitWindow, nodeEgressSnapshotPollInterval = 150*time.Millisecond, 20*time.Millisecond
	t.Cleanup(func() {
		nodeEgressSnapshotWaitWindow, nodeEgressSnapshotPollInterval = previousWindow, previousInterval
	})
	read := func() *model.EgressRuntimeSnapshot { return nil }

	started := time.Now()
	assert.Nil(t, waitForCurrentNodeEgressSnapshotAt(context.Background(), read), "a snapshot that never publishes must time out")
	assert.GreaterOrEqual(t, time.Since(started), 140*time.Millisecond)
	assert.Less(t, time.Since(started), time.Second)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	started = time.Now()
	assert.Nil(t, waitForCurrentNodeEgressSnapshotAt(ctx, read))
	assert.Less(t, time.Since(started), 100*time.Millisecond, "a cancelled request must not wait")
}

// TestNodeEgressReview3SnapshotWaitTransport proves the same behaviour on the
// real sender entry point, so a propagation gap no longer surfaces as a relay
// failure for the caller.
func TestNodeEgressReview3SnapshotWaitTransport(t *testing.T) {
	secret := "synthetic-domain-relay-secret-0123456789abcdef"
	origin := "https://node-b.example.com"
	_, ch := setupDomainRelayTestEnv(t, "node-a", "node-b", origin, secret)
	settings, err := model.ReadChannelEgressSettings(ch.Setting)
	require.NoError(t, err)
	next := firstByteTestTransport(func(*http.Request) (*http.Response, error) { return nil, io.EOF })
	// The channel topic applied a revision the published snapshot does not hold
	// yet, which is the refresh gap the sender has to wait through.
	markSnapshotStale := func() {
		publication := nodeEgressSnapshotPublication.Load()
		require.NotNil(t, publication)
		nodeSync.mu.Lock()
		nodeSync.states[model.SyncTopicChannels] = NodeSyncTopicState{Revision: publication.channelRevision + 1, AppliedAt: common.GetTimestamp()}
		nodeSync.mu.Unlock()
		require.False(t, nodeEgressSnapshotIsCurrent(publication.runtime))
	}

	t.Run("publication delayed by 300ms", func(t *testing.T) {
		markSnapshotStale()
		go func() {
			time.Sleep(300 * time.Millisecond)
			_ = PublishNodeEgressRuntimeSnapshot(context.Background())
			publication := nodeEgressSnapshotPublication.Load()
			if publication == nil {
				return
			}
			nodeSync.mu.Lock()
			nodeSync.states[model.SyncTopicEgress] = NodeSyncTopicState{Revision: publication.runtime.Revision, AppliedAt: common.GetTimestamp()}
			nodeSync.states[model.SyncTopicChannels] = NodeSyncTopicState{Revision: publication.channelRevision, AppliedAt: common.GetTimestamp()}
			nodeSync.mu.Unlock()
		}()
		started := time.Now()
		transport, err := WithNodeEgressTransport(t.Context(), ch.Id, settings, next)
		require.NoError(t, err, "a publication delay must not fail the attempt")
		assert.NotNil(t, transport)
		assert.GreaterOrEqual(t, time.Since(started), 250*time.Millisecond, "the sender must wait for the republished snapshot")
	})

	t.Run("publication never arrives", func(t *testing.T) {
		previousWindow := nodeEgressSnapshotWaitWindow
		nodeEgressSnapshotWaitWindow = 200 * time.Millisecond
		t.Cleanup(func() { nodeEgressSnapshotWaitWindow = previousWindow })
		markSnapshotStale()
		started := time.Now()
		_, err := WithNodeEgressTransport(t.Context(), ch.Id, settings, next)
		require.Error(t, err)
		assert.Contains(t, err.Error(), nodeEgressReasonSyncing)
		assert.GreaterOrEqual(t, time.Since(started), 190*time.Millisecond)
	})

	t.Run("cancelled request returns at once", func(t *testing.T) {
		markSnapshotStale()
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		started := time.Now()
		_, err := WithNodeEgressTransport(ctx, ch.Id, settings, next)
		require.Error(t, err)
		assert.Contains(t, err.Error(), nodeEgressReasonSyncing)
		assert.Less(t, time.Since(started), 100*time.Millisecond)
	})
}

// TestNodeEgressReview3ReceiverSnapshotSyncing proves the receiver answers a
// stale runtime snapshot with the syncing status header so the sender retries,
// while an authentication failure keeps the headerless 503.
func TestNodeEgressReview3ReceiverSnapshotSyncing(t *testing.T) {
	secret := "synthetic-domain-relay-secret-0123456789abcdef"
	origin := "https://node-b.example.com"
	_, ch := setupDomainRelayTestEnv(t, "node-a", "node-b", origin, secret)
	publication := nodeEgressSnapshotPublication.Load()
	require.NotNil(t, publication)
	// The channel topic applied a newer revision than the published snapshot
	// holds: that is exactly the refresh gap the sender must retry through.
	nodeSync.mu.Lock()
	nodeSync.states[model.SyncTopicChannels] = NodeSyncTopicState{Revision: publication.channelRevision + 1, AppliedAt: common.GetTimestamp()}
	nodeSync.mu.Unlock()

	body := []byte(`{"model":"gpt-4o"}`)
	bodyHash := sha256.Sum256(body)
	control := egressHotfixLegacyRequest{
		Version: NodeEgressProtocolVersion, Action: "relay", Source: "node-a", SourceStartedAt: common.StartTime,
		Target: "node-b", StartedAt: common.StartTime + 1, Origin: origin, Timestamp: common.GetTimestamp(),
		Nonce: strings.Repeat("k", 32), Hop: 1, ChannelID: ch.Id, Revision: publication.runtime.Revision, ChannelRevision: publication.channelRevision,
		PolicyDigest: strings.Repeat("0", 64), Method: http.MethodPost,
		URL: "https://api.openai.com/v1/chat/completions", Host: "api.openai.com",
		Headers:  []nodeEgressHeader{{Name: "content-type", Values: []string{"application/json"}}},
		BodySize: int64(len(body)), BodyHash: hex.EncodeToString(bodyHash[:]),
	}
	control.MAC = egressHotfixLegacySignature(control, true)
	encoded, err := common.Marshal(control)
	require.NoError(t, err)

	recorder := postNodeEgressControl(t, encoded, body, origin, publication.runtime.Revision, publication.channelRevision+1)
	assert.Equal(t, http.StatusServiceUnavailable, recorder.Code)
	assert.Equal(t, nodeEgressStatusSyncing, recorder.Header().Get(nodeEgressStatusHeader))

	bad := control
	bad.MAC = strings.Repeat("0", sha256.Size*2)
	badEncoded, err := common.Marshal(bad)
	require.NoError(t, err)
	recorder = postNodeEgressControl(t, badEncoded, body, origin, publication.runtime.Revision, publication.channelRevision+1)
	assert.Equal(t, http.StatusServiceUnavailable, recorder.Code)
	assert.Empty(t, recorder.Header().Get(nodeEgressStatusHeader), "an authentication failure must stay headerless")
}

// TestNodeEgressReview3ReceiverHeartbeatCache proves review item l: the receiver
// reads the shared heartbeat cache instead of the registry once per request, and
// still falls back to the snapshot when the read fails.
func TestNodeEgressReview3ReceiverHeartbeatCache(t *testing.T) {
	nodeEgressHeartbeatCache.Lock()
	previousEntries := nodeEgressHeartbeatCache.entries
	nodeEgressHeartbeatCache.entries = make(map[string]nodeEgressHeartbeatEntry)
	nodeEgressHeartbeatCache.Unlock()
	previousReader := nodeEgressHeartbeatReader
	t.Cleanup(func() {
		nodeEgressHeartbeatReader = previousReader
		nodeEgressHeartbeatCache.Lock()
		nodeEgressHeartbeatCache.entries = previousEntries
		nodeEgressHeartbeatCache.Unlock()
	})
	now := common.GetTimestamp()
	var reads atomic.Int32
	nodeEgressHeartbeatReader = func(name string) (*model.SystemInstance, error) {
		reads.Add(1)
		if name == "node-c" {
			return nil, ErrNodeEgressUnavailable
		}
		return &model.SystemInstance{NodeName: name, StartedAt: 1700000001, LastSeenAt: now}, nil
	}
	snapshot := egressHotfixSnapshot(1, 1)
	require.NotNil(t, nodeEgressActiveInstance(snapshot, "node-b", now))
	assert.EqualValues(t, 1, reads.Load())
	for range 5 {
		require.NotNil(t, nodeEgressActiveInstance(snapshot, "node-b", now))
	}
	assert.EqualValues(t, 1, reads.Load(), "a cached heartbeat must not cause a read per request")

	// A failed read still falls back to the still-fresh snapshot heartbeat.
	snapshot.Instances = append(snapshot.Instances, &model.SystemInstance{NodeName: "node-c", StartedAt: 1700000002, LastSeenAt: now})
	instance := nodeEgressActiveInstance(snapshot, "node-c", now)
	require.NotNil(t, instance)
	assert.Equal(t, "node-c", instance.NodeName)
}

// TestNodeEgressReview3ChannelTestPerCandidate proves review item m: the signed
// channel-test mark is set only for a version-2 target and cleared for a legacy
// target, on every attempt and not just the first.
func TestNodeEgressReview3ChannelTestPerCandidate(t *testing.T) {
	now := common.GetTimestamp()
	snapshot := egressHotfixSnapshot(2, 4)
	snapshot.Endpoints = append(snapshot.Endpoints,
		model.EgressEndpoint{Id: 3, Kind: model.EgressEndpointKindClusterNode, SourceKey: "node-c", Enabled: true})
	snapshot.Channels[0].Setting = ptrTestString(`{"egress_node_mode":"include","egress_node_refs":["member:2","member:3"]}`)
	settings, err := model.ReadChannelEgressSettings(snapshot.Channels[0].Setting)
	require.NoError(t, err)
	useEgressReview2Snapshot(t, snapshot, 2)

	previousSecret := os.Getenv("NODE_RELAY_SECRET")
	require.NoError(t, os.Setenv("NODE_RELAY_SECRET", "synthetic-node-relay-secret-0123456789"))
	t.Cleanup(func() { _ = os.Setenv("NODE_RELAY_SECRET", previousSecret) })
	previousRDB, previousEnabled := common.RDB, common.RedisEnabled
	redisServer := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: redisServer.Addr()})
	common.RDB, common.RedisEnabled = rdb, true
	t.Cleanup(func() {
		_ = rdb.Close()
		common.RDB, common.RedisEnabled = previousRDB, previousEnabled
	})
	previousSender := nodeEgressRelaySender
	previousLookup := nodeEgressInstanceLookup
	previousProbes := nodeEgressProbes.observations
	previousName, previousStart := common.NodeName, common.StartTime
	common.NodeName, common.StartTime = "node-a", 1700000000
	t.Cleanup(func() {
		nodeEgressRelaySender = previousSender
		nodeEgressInstanceLookup = previousLookup
		common.NodeName, common.StartTime = previousName, previousStart
		nodeEgressProbes.Lock()
		nodeEgressProbes.observations = previousProbes
		nodeEgressProbes.Unlock()
	})

	source := &model.SystemInstance{NodeName: "node-a", StartedAt: 1700000000, LastSeenAt: now}
	legacy := &model.SystemInstance{NodeName: "node-b", StartedAt: 1700000001, LastSeenAt: now, Info: string(mustJSON(t, SystemInstanceInfo{
		Egress: &SystemInstanceEgressInfo{RelayURL: "https://node-b.internal", Ready: true, ProtocolVersion: NodeEgressProtocolVersion},
		Sync: map[string]NodeSyncTopicState{
			model.SyncTopicEgress:   {Revision: 4, AppliedAt: now},
			model.SyncTopicChannels: {Revision: 2, AppliedAt: now},
		},
	}))}
	scoped := &model.SystemInstance{NodeName: "node-c", StartedAt: 1700000002, LastSeenAt: now, Info: string(mustJSON(t, SystemInstanceInfo{
		EgressDigestVersion: NodeEgressDigestVersion,
		Egress:              &SystemInstanceEgressInfo{RelayURL: "https://node-c.internal", Ready: true, ProtocolVersion: NodeEgressProtocolVersion},
	}))}
	index := map[string]*model.SystemInstance{"node-a": source, "node-b": legacy, "node-c": scoped}
	nodeEgressInstanceLookup = func(name string, _ int64) *model.SystemInstance { return index[name] }
	snapshot.Instances = []*model.SystemInstance{source, legacy, scoped}

	checkedAt := now
	zero := int64(0)
	nodeEgressProbes.Lock()
	nodeEgressProbes.observations = map[nodeEgressProbeKey]NodeEgressProbeObservation{
		{Source: "node-a", SourceStartedAt: 1700000000, Target: "node-b", Origin: "https://node-b.internal", StartedAt: 1700000001, Version: NodeEgressProtocolVersion}: {Eligible: true, LatencyMs: &zero, CheckedAt: &checkedAt},
		{Source: "node-a", SourceStartedAt: 1700000000, Target: "node-c", Origin: "https://node-c.internal", StartedAt: 1700000002, Version: NodeEgressProtocolVersion}: {Eligible: true, LatencyMs: &zero, CheckedAt: &checkedAt},
	}
	nodeEgressProbes.Unlock()

	decision, err := resolveNodeEgressPolicyFor(snapshot, &snapshot.Channels[0], settings, now, true)
	require.NoError(t, err)
	require.Contains(t, decision.allowed, "node-b")
	require.Contains(t, decision.allowed, "node-c")

	var sent []nodeEgressRelayRequest
	nodeEgressRelaySender = func(_ *http.Request, control nodeEgressRelayRequest, _ dto.ChannelSettings, _ bool) (*http.Response, error) {
		sent = append(sent, control)
		return nil, &nodeEgressBeforeWriteError{}
	}
	payload := []byte(`{"model":"gpt-4o"}`)
	req, err := http.NewRequestWithContext(WithNodeEgressChannelTest(context.Background()), http.MethodPost,
		"https://api.openai.com/v1/chat/completions", bytes.NewReader(payload))
	require.NoError(t, err)
	req.GetBody = func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(payload)), nil }
	transport := &nodeEgressTransport{channelID: 100, settings: settings, next: firstByteTestTransport(func(*http.Request) (*http.Response, error) {
		return nil, io.EOF
	})}
	_, err = transport.RoundTrip(req)
	require.Error(t, err)
	require.Len(t, sent, 2, "both candidates must be attempted once before failing")

	targets := make(map[string]nodeEgressRelayRequest, len(sent))
	for _, control := range sent {
		targets[control.Target] = control
	}
	legacyControl, hasLegacy := targets["node-b"]
	require.True(t, hasLegacy)
	assert.False(t, legacyControl.ChannelTest, "an old receiver rejects the unknown channel_test field")
	assert.Equal(t, 0, legacyControl.PolicyDigestVersion)
	assert.Equal(t, decision.legacyDigest, legacyControl.PolicyDigest)
	scopedControl, hasScoped := targets["node-c"]
	require.True(t, hasScoped)
	assert.True(t, scopedControl.ChannelTest, "a version-2 receiver receives the signed channel-test mark")
	assert.Equal(t, NodeEgressDigestVersion, scopedControl.PolicyDigestVersion)
	assert.Equal(t, decision.digest, scopedControl.PolicyDigest)

	for _, control := range sent {
		var oldView egressHotfixLegacyRequest
		encoded, marshalErr := common.Marshal(control)
		require.NoError(t, marshalErr)
		require.NoError(t, common.Unmarshal(encoded, &oldView))
		recoded, marshalErr := common.Marshal(oldView)
		require.NoError(t, marshalErr)
		if control.Target == "node-b" {
			assert.Equal(t, encoded, recoded, "a legacy control must stay byte-identical for an old receiver")
			assert.True(t, hmac.Equal([]byte(control.MAC), []byte(egressHotfixLegacySignature(oldView, false))))
		}
	}
}
