package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/binary"
	"encoding/hex"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/alicebob/miniredis/v2"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const egressHotfixSetting = `{"egress_node_mode":"include","egress_node_refs":["member:2"]}`

// egressHotfixLegacyRequest is the pre-digest wire structure. It is deliberately
// a frozen copy: the rolling-upgrade tests must prove that a request encoded by
// an old node decodes on a new receiver and vice versa, so the test cannot use
// the current struct.
type egressHotfixLegacyRequest struct {
	Version         int                `json:"version"`
	Action          string             `json:"action"`
	Source          string             `json:"source"`
	SourceStartedAt int64              `json:"source_started_at"`
	Target          string             `json:"target"`
	StartedAt       int64              `json:"started_at"`
	Origin          string             `json:"origin"`
	Timestamp       int64              `json:"timestamp"`
	Nonce           string             `json:"nonce"`
	Hop             int                `json:"hop"`
	ChannelID       int                `json:"channel_id"`
	Revision        int64              `json:"revision"`
	ChannelRevision int64              `json:"channel_revision"`
	PolicyDigest    string             `json:"policy_digest"`
	Method          string             `json:"method"`
	URL             string             `json:"url"`
	Host            string             `json:"host"`
	Headers         []nodeEgressHeader `json:"headers"`
	BodySize        int64              `json:"body_size"`
	BodyHash        string             `json:"body_hash"`
	MAC             string             `json:"mac"`
}

// egressHotfixLegacySignature reproduces the old node's MAC over the frozen
// structure.
func egressHotfixLegacySignature(request egressHotfixLegacyRequest, domainMode bool) string {
	request.MAC = ""
	encoded, err := common.Marshal(request)
	if err != nil {
		return ""
	}
	return nodeEgressMACWithMode(domainMode, "relay-request", "relay", "1", http.MethodPost, NodeEgressInternalPath, string(encoded))
}

// egressHotfixLegacyDigest is the old digest algorithm: every endpoint, group
// and member plus both global revisions.
func egressHotfixLegacyDigest(t *testing.T, snapshot *model.EgressRuntimeSnapshot, channelID int, channelRevision int64) string {
	t.Helper()
	var channel *model.Channel
	for i := range snapshot.Channels {
		if snapshot.Channels[i].Id == channelID {
			channel = &snapshot.Channels[i]
		}
	}
	require.NotNil(t, channel)
	configuration, err := common.Marshal(struct {
		Revision        int64
		ChannelRevision int64
		ChannelID       int
		ChannelType     int
		BaseURL         *string
		Setting         *string
		OtherSettings   string
		HeaderOverride  *string
		Endpoints       []model.EgressEndpoint
		Groups          []model.EgressGroup
		Members         []model.EgressGroupMember
	}{snapshot.Revision, channelRevision, channel.Id, channel.Type, channel.BaseURL, channel.Setting,
		channel.OtherSettings, channel.HeaderOverride, snapshot.Endpoints, snapshot.Groups, snapshot.Members})
	require.NoError(t, err)
	digest := sha256.Sum256(configuration)
	return hex.EncodeToString(digest[:])
}

func egressHotfixSnapshot(channelRevision, egressRevision int64) *model.EgressRuntimeSnapshot {
	baseURL := "https://api.openai.com"
	setting := egressHotfixSetting
	now := common.GetTimestamp()
	return &model.EgressRuntimeSnapshot{
		Revision: egressRevision, LoadedAt: now,
		Endpoints: []model.EgressEndpoint{
			{Id: 1, Kind: model.EgressEndpointKindClusterNode, SourceKey: "node-a", Enabled: true},
			{Id: 2, Kind: model.EgressEndpointKindClusterNode, SourceKey: "node-b", Enabled: true},
		},
		Channels: []model.Channel{{Id: 100, Type: constant.ChannelTypeOpenAI, BaseURL: &baseURL, Setting: &setting, Status: common.ChannelStatusEnabled}},
		Instances: []*model.SystemInstance{
			{NodeName: "node-a", StartedAt: 1700000000, LastSeenAt: now},
			{NodeName: "node-b", StartedAt: 1700000001, LastSeenAt: now},
		},
	}
}

func ptrTestString(value string) *string { return &value }

func mustJSON(t *testing.T, value any) []byte {
	t.Helper()
	encoded, err := common.Marshal(value)
	require.NoError(t, err)
	return encoded
}

// egressHotfixPeerInfo is the heartbeat a current node writes: it advertises
// the scoped digest and reports both sync topics as applied at the current
// revisions, so the peer is a fully caught-up member of the cluster.
func egressHotfixPeerInfo(t *testing.T, digestVersion int) []byte {
	t.Helper()
	revisions, err := model.GetLatestSyncRevisions()
	require.NoError(t, err)
	now := common.GetTimestamp()
	return mustJSON(t, SystemInstanceInfo{
		EgressDigestVersion: digestVersion,
		Sync: map[string]NodeSyncTopicState{
			model.SyncTopicEgress:   {Revision: revisions[model.SyncTopicEgress], AppliedAt: now},
			model.SyncTopicChannels: {Revision: revisions[model.SyncTopicChannels], AppliedAt: now},
		},
	})
}

func TestNodeEgressForwardingDigestIgnoresUnrelatedRevisions(t *testing.T) {
	settings, err := model.ReadChannelEgressSettings(ptrTestString(egressHotfixSetting))
	require.NoError(t, err)
	base := egressHotfixSnapshot(1, 1)

	t.Run("global revisions do not change the digest", func(t *testing.T) {
		baseDecision, err := resolveNodeEgressPolicy(base, 100, settings, base.LoadedAt)
		require.NoError(t, err)
		bumped := egressHotfixSnapshot(42, 9)
		bumpedDecision, err := resolveNodeEgressPolicy(bumped, 100, settings, bumped.LoadedAt)
		require.NoError(t, err)
		assert.Equal(t, baseDecision.digest, bumpedDecision.digest)
	})

	t.Run("unrelated endpoints and channels do not change the digest", func(t *testing.T) {
		baseDecision, err := resolveNodeEgressPolicy(base, 100, settings, base.LoadedAt)
		require.NoError(t, err)
		unrelated := egressHotfixSnapshot(1, 1)
		unrelated.Endpoints = append(unrelated.Endpoints, model.EgressEndpoint{Id: 3, Kind: model.EgressEndpointKindClusterNode, SourceKey: "node-c", Enabled: true})
		unrelated.Channels = append(unrelated.Channels, model.Channel{Id: 101, Type: constant.ChannelTypeOpenAI})
		other, err := resolveNodeEgressPolicy(unrelated, 100, settings, unrelated.LoadedAt)
		require.NoError(t, err)
		assert.Equal(t, baseDecision.digest, other.digest)
	})

	t.Run("this channel's own settings still change the digest", func(t *testing.T) {
		baseDecision, err := resolveNodeEgressPolicy(base, 100, settings, base.LoadedAt)
		require.NoError(t, err)
		const changedSetting = `{"egress_node_mode":"include","egress_node_refs":["member:2"],"force_format":true}`
		changedSettings, err := model.ReadChannelEgressSettings(ptrTestString(changedSetting))
		require.NoError(t, err)
		changed := egressHotfixSnapshot(1, 1)
		changed.Channels[0].Setting = ptrTestString(changedSetting)
		other, err := resolveNodeEgressPolicy(changed, 100, changedSettings, changed.LoadedAt)
		require.NoError(t, err)
		assert.NotEqual(t, baseDecision.digest, other.digest)
	})

	t.Run("display data stays out of the digest", func(t *testing.T) {
		baseDecision, err := resolveNodeEgressPolicy(base, 100, settings, base.LoadedAt)
		require.NoError(t, err)
		unrelated := egressHotfixSnapshot(1, 1)
		unrelated.Endpoints[1].CreatedAt = 1700000123
		unrelated.Endpoints[1].UpdatedAt = 1700000456
		unrelated.Channels[0].Name = "renamed channel"
		other, err := resolveNodeEgressPolicy(unrelated, 100, settings, unrelated.LoadedAt)
		require.NoError(t, err)
		assert.Equal(t, baseDecision.digest, other.digest)
	})
}

func TestNodeEgressForwardingPolicyVerdict(t *testing.T) {
	settings, err := model.ReadChannelEgressSettings(ptrTestString(egressHotfixSetting))
	require.NoError(t, err)
	snapshot := egressHotfixSnapshot(1, 1)
	decision, err := resolveNodeEgressPolicy(snapshot, 100, settings, snapshot.LoadedAt)
	require.NoError(t, err)
	control := func() *nodeEgressRelayRequest {
		return &nodeEgressRelayRequest{ChannelID: 100, Target: "node-b", PolicyDigest: decision.digest, PolicyDigestVersion: NodeEgressDigestVersion}
	}

	t.Run("matching digest is accepted", func(t *testing.T) {
		verdict := nodeEgressPolicyVerdict(snapshot, control(), common.ChannelStatusEnabled)
		assert.Equal(t, nodeEgressPolicyAccept, verdict.state, verdict.reason)
	})
	t.Run("digest mismatch reports syncing", func(t *testing.T) {
		changed := control()
		changed.PolicyDigest = strings.Repeat("0", 64)
		verdict := nodeEgressPolicyVerdict(snapshot, changed, common.ChannelStatusEnabled)
		assert.Equal(t, nodeEgressPolicySyncing, verdict.state, verdict.reason)
	})
	t.Run("disabled channel is rejected for real traffic", func(t *testing.T) {
		verdict := nodeEgressPolicyVerdict(snapshot, control(), common.ChannelStatusManuallyDisabled)
		assert.Equal(t, nodeEgressPolicyReject, verdict.state, verdict.reason)
	})
	t.Run("disabled channel is accepted for an administrator test", func(t *testing.T) {
		testRequest := control()
		testRequest.ChannelTest = true
		verdict := nodeEgressPolicyVerdict(snapshot, testRequest, common.ChannelStatusManuallyDisabled)
		assert.Equal(t, nodeEgressPolicyAccept, verdict.state, verdict.reason)
	})
	t.Run("legacy sender without digest still requires matching revisions", func(t *testing.T) {
		legacy := &nodeEgressRelayRequest{ChannelID: 100, Target: "node-b", PolicyDigestVersion: 0}
		verdict := nodeEgressPolicyVerdict(snapshot, legacy, common.ChannelStatusEnabled)
		assert.Equal(t, nodeEgressPolicyLegacy, verdict.state, verdict.reason)
	})
	t.Run("unknown digest version is rejected", func(t *testing.T) {
		unknown := control()
		unknown.PolicyDigestVersion = 99
		verdict := nodeEgressPolicyVerdict(snapshot, unknown, common.ChannelStatusEnabled)
		assert.Equal(t, nodeEgressPolicyReject, verdict.state, verdict.reason)
	})
	t.Run("exclude mode refuses a target that is disabled", func(t *testing.T) {
		excludedSetting := `{"egress_node_mode":"exclude","egress_node_refs":["member:1"]}`
		excluded := egressHotfixSnapshot(1, 1)
		excluded.Channels[0].Setting = ptrTestString(excludedSetting)
		excludedSettings, err := model.ReadChannelEgressSettings(ptrTestString(excludedSetting))
		require.NoError(t, err)
		excludedDecision, err := resolveNodeEgressPolicy(excluded, 100, excludedSettings, excluded.LoadedAt)
		require.NoError(t, err)
		require.NotNil(t, excludedDecision.allowed["node-b"])
		request := &nodeEgressRelayRequest{ChannelID: 100, Target: "node-b", PolicyDigest: excludedDecision.digest, PolicyDigestVersion: NodeEgressDigestVersion}
		assert.Equal(t, nodeEgressPolicyAccept, nodeEgressPolicyVerdict(excluded, request, common.ChannelStatusEnabled).state)

		// Disabling the target endpoint leaves the digest unchanged (an exclude
		// list only names the excluded endpoint), so the receiver must refuse
		// it from its own snapshot rather than rely on the digest.
		disabled := egressHotfixSnapshot(1, 1)
		disabled.Channels[0].Setting = ptrTestString(excludedSetting)
		disabled.Endpoints[1].Enabled = false
		verdict := nodeEgressPolicyVerdict(disabled, request, common.ChannelStatusEnabled)
		assert.Equal(t, nodeEgressPolicyReject, verdict.state, verdict.reason)
	})
}

// TestNodeEgressLegacyDigestMatchesOldAlgorithm pins the old digest so a legacy
// sender keeps verifying against the receiver's recomputation.
func TestNodeEgressLegacyDigestMatchesOldAlgorithm(t *testing.T) {
	snapshot := egressHotfixSnapshot(7, 3)
	decision := &nodeEgressDecision{channel: &snapshot.Channels[0], channelRevision: 7}
	want := egressHotfixLegacyDigest(t, snapshot, 100, 7)
	got, err := nodeEgressLegacyDecisionDigest(snapshot, decision)
	require.NoError(t, err)
	assert.Equal(t, want, got)
}

// TestNodeEgressHotfixTargetLivenessUsesLiveHeartbeat checks brief C: the probe
// and forwarding targets come from the latest registry heartbeat row, not from
// the older heartbeat copy kept inside a published snapshot.
func TestNodeEgressHotfixTargetLivenessUsesLiveHeartbeat(t *testing.T) {
	now := common.GetTimestamp()
	snapshot := egressHotfixSnapshot(1, 1)
	stale := now - model.SystemInstanceStaleAfterSeconds - 30
	snapshot.Instances = []*model.SystemInstance{
		{NodeName: "node-a", StartedAt: 1700000000, LastSeenAt: stale},
		{NodeName: "node-b", StartedAt: 1700000001, LastSeenAt: stale},
	}
	previousLookup := nodeEgressInstanceLookup
	nodeEgressInstanceLookup = func(name string, _ int64) *model.SystemInstance {
		return &model.SystemInstance{NodeName: name, StartedAt: 1700000001, LastSeenAt: now,
			Info: `{"egress":{"relay_url":"https://node-b.internal","ready":true,"protocol_version":1}}`}
	}
	t.Cleanup(func() { nodeEgressInstanceLookup = previousLookup })
	previousName := common.NodeName
	common.NodeName = "node-a"
	t.Cleanup(func() { common.NodeName = previousName })

	targets := nodeEgressProbeTargets(snapshot, now)
	var remote *nodeEgressProbeTarget
	for i := range targets {
		if targets[i].instance.NodeName == "node-b" {
			remote = &targets[i]
		}
	}
	require.NotNil(t, remote)
	assert.EqualValues(t, now, remote.instance.LastSeenAt)
}

// TestNodeEgressHotfixSyncingRetry checks brief B and F on the sender side: a
// "configuration syncing" answer is retried with backoff until it clears or the
// window expires, while a rejection or a forwarded answer is never retried.
func TestNodeEgressHotfixSyncingRetry(t *testing.T) {
	previous := nodeEgressRelaySender
	previousWindow := nodeEgressSyncingRetryWindowVar
	nodeEgressSyncingRetryWindowVar = 120 * time.Millisecond
	t.Cleanup(func() {
		nodeEgressRelaySender = previous
		nodeEgressSyncingRetryWindowVar = previousWindow
	})

	t.Run("syncing recovers", func(t *testing.T) {
		var attempts atomic.Int32
		nodeEgressRelaySender = func(*http.Request, nodeEgressRelayRequest, dto.ChannelSettings, bool) (*http.Response, error) {
			if attempts.Add(1) < 2 {
				return nil, errNodeEgressSyncing
			}
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(bytes.NewBufferString("ok"))}, nil
		}
		response, err := nodeEgressSendWithRetry(context.Background(), &http.Request{}, nodeEgressRelayRequest{Target: "node-b"}, dto.ChannelSettings{}, false)
		require.NoError(t, err)
		assert.Equal(t, http.StatusOK, response.StatusCode)
		assert.GreaterOrEqual(t, attempts.Load(), int32(2))
	})

	t.Run("syncing that never clears is named", func(t *testing.T) {
		var attempts atomic.Int32
		nodeEgressRelaySender = func(*http.Request, nodeEgressRelayRequest, dto.ChannelSettings, bool) (*http.Response, error) {
			attempts.Add(1)
			return nil, errNodeEgressSyncing
		}
		_, err := nodeEgressSendWithRetry(context.Background(), &http.Request{}, nodeEgressRelayRequest{Target: "node-b"}, dto.ChannelSettings{}, false)
		require.Error(t, err)
		assert.Contains(t, err.Error(), nodeEgressReasonSyncing)
		assert.GreaterOrEqual(t, attempts.Load(), int32(2))
	})

	t.Run("rejection is named and not retried", func(t *testing.T) {
		var attempts atomic.Int32
		nodeEgressRelaySender = func(*http.Request, nodeEgressRelayRequest, dto.ChannelSettings, bool) (*http.Response, error) {
			attempts.Add(1)
			return nil, errNodeEgressRejected
		}
		_, err := nodeEgressSendWithRetry(context.Background(), &http.Request{}, nodeEgressRelayRequest{Target: "node-b"}, dto.ChannelSettings{}, false)
		require.Error(t, err)
		assert.Equal(t, int32(1), attempts.Load())
		assert.Contains(t, err.Error(), nodeEgressReasonRejected)
	})

	t.Run("a timeout names the relay connection", func(t *testing.T) {
		nodeEgressRelaySender = func(*http.Request, nodeEgressRelayRequest, dto.ChannelSettings, bool) (*http.Response, error) {
			return nil, context.DeadlineExceeded
		}
		_, err := nodeEgressSendWithRetry(context.Background(), &http.Request{}, nodeEgressRelayRequest{Target: "node-b"}, dto.ChannelSettings{}, false)
		require.Error(t, err)
		assert.Contains(t, err.Error(), nodeEgressReasonTimeout)
	})

	t.Run("an answer that was forwarded is never retried", func(t *testing.T) {
		var attempts atomic.Int32
		nodeEgressRelaySender = func(*http.Request, nodeEgressRelayRequest, dto.ChannelSettings, bool) (*http.Response, error) {
			attempts.Add(1)
			return &http.Response{StatusCode: http.StatusBadGateway, Body: io.NopCloser(bytes.NewBufferString("upstream"))}, nil
		}
		_, err := nodeEgressSendWithRetry(context.Background(), &http.Request{}, nodeEgressRelayRequest{Target: "node-b"}, dto.ChannelSettings{}, false)
		require.NoError(t, err)
		assert.Equal(t, int32(1), attempts.Load())
	})
}

// TestNodeEgressHotfixNeverFallsBackToDirect checks brief F: when the bound
// transport.
func TestNodeEgressHotfixNeverFallsBackToDirect(t *testing.T) {
	managedProxyStoreFixture(t)
	require.NoError(t, model.DB.AutoMigrate(&model.SystemInstance{}, &model.Channel{}, &model.EgressEndpoint{}, &model.EgressGroup{}, &model.EgressGroupMember{}, &model.SystemTask{}, &model.SystemTaskLock{}))
	previousRedis, previousEnabled := common.RDB, common.RedisEnabled
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	common.RDB, common.RedisEnabled = rdb, true
	t.Cleanup(func() { common.RDB, common.RedisEnabled = previousRedis, previousEnabled })
	previousSecret := os.Getenv("NODE_RELAY_SECRET")
	require.NoError(t, os.Setenv("NODE_RELAY_SECRET", "synthetic-node-relay-secret-0123456789"))
	t.Cleanup(func() { _ = os.Setenv("NODE_RELAY_SECRET", previousSecret) })
	settings, err := model.ReadChannelEgressSettings(ptrTestString(egressHotfixSetting))
	require.NoError(t, err)
	baseURL := "https://api.openai.com"
	setting := egressHotfixSetting
	channel := model.Channel{Id: 100, Type: constant.ChannelTypeOpenAI, BaseURL: &baseURL, Setting: &setting, Status: common.ChannelStatusEnabled}
	now := common.GetTimestamp()
	snapshot := &model.EgressRuntimeSnapshot{
		Revision: 1, LoadedAt: now,
		Endpoints: []model.EgressEndpoint{
			{Id: 1, Kind: model.EgressEndpointKindClusterNode, SourceKey: "node-a", Enabled: true},
			{Id: 2, Kind: model.EgressEndpointKindClusterNode, SourceKey: "node-b", Enabled: true},
		},
		Channels: []model.Channel{channel},
		Instances: []*model.SystemInstance{
			{NodeName: "node-a", StartedAt: 1700000000, LastSeenAt: now},
			{NodeName: "node-b", StartedAt: 1700000001, LastSeenAt: 0},
		},
	}
	previousName := common.NodeName
	common.NodeName = "node-a"
	previousStart := common.StartTime
	common.StartTime = 1700000000
	previousLookup := nodeEgressInstanceLookup
	nodeEgressInstanceLookup = func(name string, _ int64) *model.SystemInstance {
		for _, inst := range snapshot.Instances {
			if inst.NodeName == name {
				return inst
			}
		}
		return nil
	}
	t.Cleanup(func() {
		common.NodeName = previousName
		common.StartTime = previousStart
		nodeEgressInstanceLookup = previousLookup
	})
	nodeEgressSnapshotPublication.Store(&nodeEgressPublication{runtime: snapshot, channelRevision: 1})
	t.Cleanup(func() { nodeEgressSnapshotPublication.Store(nil) })
	nodeSync.mu.Lock()
	previous := nodeSync.states
	nodeSync.states = map[string]NodeSyncTopicState{
		model.SyncTopicEgress:   {Revision: 1, AppliedAt: now},
		model.SyncTopicChannels: {Revision: 1, AppliedAt: now},
	}
	nodeSync.mu.Unlock()
	t.Cleanup(func() {
		nodeSync.mu.Lock()
		nodeSync.states = previous
		nodeSync.mu.Unlock()
	})
	var direct atomic.Int32
	next := firstByteTestTransport(func(*http.Request) (*http.Response, error) {
		direct.Add(1)
		return nil, io.EOF
	})
	transport, err := WithNodeEgressTransport(context.Background(), 100, settings, next)
	require.NoError(t, err)
	request, err := http.NewRequestWithContext(context.Background(), http.MethodPost, baseURL+"/v1/chat/completions", nil)
	require.NoError(t, err)
	response, err := (&http.Client{Transport: transport}).Do(request)
	assert.Nil(t, response)
	require.Error(t, err)
	assert.Zero(t, direct.Load(), "restricted egress must never use the direct transport")
	var apiErr *types.NewAPIError
	require.ErrorAs(t, err, &apiErr)
	assert.Equal(t, types.ErrorCode("node_egress_unavailable"), apiErr.GetErrorCode())
	assert.Contains(t, apiErr.Error(), nodeEgressReasonOffline)
}

// TestNodeEgressClockSkewTolerated checks the review item: a peer heartbeat a
// few seconds ahead of this node is still live, while one far ahead is refused.
func TestNodeEgressClockSkewTolerated(t *testing.T) {
	now := common.GetTimestamp()
	instance := &model.SystemInstance{NodeName: "node-b", StartedAt: 1700000001, LastSeenAt: now + 1}
	assert.True(t, nodeEgressHeartbeatLive(instance, now), "a one-second clock lead must not read as offline")
	instance.LastSeenAt = now + nodeEgressClockSkewSeconds
	assert.True(t, nodeEgressHeartbeatLive(instance, now))
	instance.LastSeenAt = now + nodeEgressClockSkewSeconds + 1
	assert.False(t, nodeEgressHeartbeatLive(instance, now), "a clock far ahead is treated as offline")
	instance.LastSeenAt = now - model.SystemInstanceStaleAfterSeconds - 1
	assert.False(t, nodeEgressHeartbeatLive(instance, now))
}

// TestNodeEgressHeartbeatCache checks the review item: the shared cache serves a
// short-lived entry without a second read, and a failed read reuses the last
// still-valid heartbeat instead of reporting the peer offline.
func TestNodeEgressHeartbeatCache(t *testing.T) {
	nodeEgressHeartbeatCache.Lock()
	previous := nodeEgressHeartbeatCache.entries
	nodeEgressHeartbeatCache.entries = make(map[string]nodeEgressHeartbeatEntry)
	nodeEgressHeartbeatCache.Unlock()
	t.Cleanup(func() {
		nodeEgressHeartbeatCache.Lock()
		nodeEgressHeartbeatCache.entries = previous
		nodeEgressHeartbeatCache.Unlock()
	})
	now := common.GetTimestamp()
	entry := nodeEgressHeartbeatEntry{
		instance: &model.SystemInstance{NodeName: "node-b", StartedAt: 1700000001, LastSeenAt: now},
		expires:  now + nodeEgressHeartbeatCacheSeconds,
	}
	nodeEgressHeartbeatCache.entries["node-b"] = entry
	got := lookupNodeEgressInstanceCached("node-b", now)
	require.NotNil(t, got)
	assert.Equal(t, "node-b", got.NodeName)
	// Past the window there is no database in this test, so the read fails and
	// the recent entry is used.
	got = lookupNodeEgressInstanceCached("node-b", now+nodeEgressHeartbeatCacheSeconds+1)
	require.NotNil(t, got, "a transient heartbeat read error must reuse the cached entry")
	assert.Equal(t, "node-b", got.NodeName)
}

// TestNodeEgressHotfixEndToEndVersions drives the real transport and the real
// receiver handler. It covers brief A, B, C, E and F and the review items that
// require a frozen legacy encoder and a signed channel-test mark.
func TestNodeEgressHotfixEndToEndVersions(t *testing.T) {
	secret := "synthetic-domain-relay-secret-0123456789abcdef"
	var outerURL string
	outerProxy := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.TLS = nil
		nodeDomainRelayHandlerForIdentity("node-b", common.StartTime+1).ServeHTTP(w, r)
	}))
	t.Cleanup(outerProxy.Close)
	parsedProxy, err := url.Parse(outerProxy.URL)
	require.NoError(t, err)
	outerURL = "https://" + parsedProxy.Host

	_, ch := setupDomainRelayTestEnv(t, "node-a", "node-b", outerURL, secret)
	settings, err := model.ReadChannelEgressSettings(ch.Setting)
	require.NoError(t, err)
	prevOuterTLS := nodeDomainOuterTLSConfig
	prevOuterDial := nodeDomainDialContext
	nodeDomainOuterTLSConfig = func(serverName string) *tls.Config {
		cfg := outerProxy.Client().Transport.(*http.Transport).TLSClientConfig.Clone()
		cfg.ServerName = serverName
		return cfg
	}
	nodeDomainDialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, network, parsedProxy.Host)
	}
	t.Cleanup(func() {
		nodeDomainOuterTLSConfig = prevOuterTLS
		nodeDomainDialContext = prevOuterDial
	})
	prevUpstream := nodeEgressUpstreamClientFactory
	var upstreamHits atomic.Int32
	nodeEgressUpstreamClientFactory = func(_ dto.ChannelSettings, _ *url.URL) *http.Client {
		return &http.Client{Transport: firstByteTestTransport(func(*http.Request) (*http.Response, error) {
			upstreamHits.Add(1)
			return &http.Response{StatusCode: http.StatusOK, Proto: "HTTP/1.1",
				Header: http.Header{"Content-Type": []string{"text/plain"}},
				Body:   io.NopCloser(bytes.NewBufferString("ok"))}, nil
		})}
	}
	t.Cleanup(func() { nodeEgressUpstreamClientFactory = prevUpstream })

	roundTrip := func(ctx context.Context, channelID int, channelSettings dto.ChannelSettings) (*http.Response, error) {
		var direct atomic.Int32
		next := firstByteTestTransport(func(*http.Request) (*http.Response, error) {
			direct.Add(1)
			return nil, io.EOF
		})
		rt, err := WithNodeEgressTransport(ctx, channelID, channelSettings, next)
		require.NoError(t, err)
		payload := []byte(`{"model":"gpt-4o","stream":true}`)
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://api.openai.com/v1/chat/completions", bytes.NewReader(payload))
		require.NoError(t, err)
		req.GetBody = func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(payload)), nil }
		req.Header.Set("Authorization", "Bearer upstream-secret-key")
		req.Header.Set("Content-Type", "application/json")
		resp, err := (&http.Client{Transport: rt}).Do(req)
		assert.Zero(t, direct.Load(), "must never fall back to direct")
		return resp, err
	}

	require.NoError(t, PublishNodeEgressRuntimeSnapshot(t.Context()))
	// Advertise the scoped digest on the peer heartbeat, as a current node does,
	// and record a real successful probe so the node is an eligible target.
	require.NoError(t, model.DB.Model(&model.SystemInstance{}).Where("node_name = ?", "node-b").Update("info",
		string(egressHotfixPeerInfo(t, NodeEgressDigestVersion))).Error)
	nodeEgressHeartbeatCache.Lock()
	nodeEgressHeartbeatCache.entries = map[string]nodeEgressHeartbeatEntry{}
	nodeEgressHeartbeatCache.Unlock()
	observeEgressTargets(t)
	for rev := 1; rev <= 5; rev++ {
		// An unrelated channel write bumps the global channel revision and makes
		// every node re-publish; the scoped digest must not change, so the
		// request has to keep forwarding without a failure.
		require.NoError(t, model.DB.Create(&model.Channel{Type: constant.ChannelTypeOpenAI, Name: "unrelated-" + strconv.Itoa(rev), Key: "sk-unrelated", Group: "default", Status: common.ChannelStatusEnabled}).Error)
		model.BumpSyncTopic(model.SyncTopicChannels)
		require.NoError(t, PublishNodeEgressRuntimeSnapshot(t.Context()))
		markEgressTopicsApplied(t)
		peer, err := lookupNodeEgressInstanceFresh("node-b")
		require.NoError(t, err)
		require.Equal(t, NodeEgressDigestVersion, nodeEgressPeerDigestVersion(peer))
		resp, err := roundTrip(t.Context(), ch.Id, settings)
		require.NoError(t, err, "unrelated channel revision %d must not fail forwarding", rev)
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
		assert.Equal(t, http.StatusOK, resp.StatusCode)
	}
	assert.EqualValues(t, 5, upstreamHits.Load())

	// A channel that is absent from this node's snapshot has not propagated yet,
	// so the transport reports syncing before any request is written and nothing
	// reaches an upstream.
	_, err = WithNodeEgressTransport(t.Context(), ch.Id+1, dto.ChannelSettings{EgressNodeMode: dto.EgressNodeModeInclude, EgressNodeRefs: []string{"member:2"}}, firstByteTestTransport(func(*http.Request) (*http.Response, error) {
		return nil, io.EOF
	}))
	require.Error(t, err)
	assert.Contains(t, err.Error(), nodeEgressReasonSyncing)
	assert.EqualValues(t, 5, upstreamHits.Load())

	// New receiver, old sender: a frozen old-shaped control with the old digest
	// must be accepted, and the same control with mismatched revisions must be
	// answered as syncing before the body is read. The revisions come from the
	// real sync state, not from a test-mutated publication.
	snapshot := nodeEgressSnapshotPublication.Load()
	require.NotNil(t, snapshot)
	runtime := snapshot.runtime
	revisions, err := model.GetLatestSyncRevisions()
	require.NoError(t, err)
	legacyBody := []byte(`{"model":"gpt-4o"}`)
	bodyHash := sha256.Sum256(legacyBody)
	legacy := egressHotfixLegacyRequest{
		Version: NodeEgressProtocolVersion, Action: "relay", Source: "node-a", SourceStartedAt: common.StartTime,
		Target: "node-b", StartedAt: common.StartTime + 1, Origin: runtime.NodeDomains["node-b"],
		Timestamp: common.GetTimestamp(), Nonce: strings.Repeat("a", 32), Hop: 1, ChannelID: ch.Id,
		Revision: runtime.Revision, ChannelRevision: revisions[model.SyncTopicChannels],
		PolicyDigest: egressHotfixLegacyDigest(t, runtime, ch.Id, revisions[model.SyncTopicChannels]),
		Method:       http.MethodPost, URL: "https://api.openai.com/v1/chat/completions", Host: "api.openai.com",
		Headers:  []nodeEgressHeader{{Name: "content-type", Values: []string{"application/json"}}},
		BodySize: int64(len(legacyBody)), BodyHash: hex.EncodeToString(bodyHash[:]),
	}
	legacy.MAC = egressHotfixLegacySignature(legacy, true)
	legacyEncoded, err := common.Marshal(legacy)
	require.NoError(t, err)
	var decoded nodeEgressRelayRequest
	require.NoError(t, common.Unmarshal(legacyEncoded, &decoded))
	assert.Equal(t, 0, decoded.PolicyDigestVersion)
	assert.False(t, decoded.ChannelTest)
	canonical, err := common.Marshal(decoded)
	require.NoError(t, err)
	require.Equal(t, legacyEncoded, canonical, "old sender bytes must round-trip through the new receiver")
	assert.Equal(t, nodeEgressPolicyLegacy, nodeEgressPolicyVerdict(runtime, &decoded, common.ChannelStatusEnabled).state)
	assert.Equal(t, egressHotfixLegacyDigest(t, runtime, ch.Id, revisions[model.SyncTopicChannels]), decoded.PolicyDigest)

	nodeEgressSnapshotPublication.Store(&nodeEgressPublication{runtime: runtime, channelRevision: revisions[model.SyncTopicChannels]})
	// A legacy sender only forwards once it has applied the exact revisions it
	// advertises, and the receiver checks that claim against the heartbeat.
	require.NoError(t, model.DB.Model(&model.SystemInstance{}).Where("node_name = ?", "node-a").Update("info", string(egressHotfixPeerInfo(t, 0))).Error)
	nodeSync.mu.Lock()
	oldStates := nodeSync.states
	nodeSync.states = map[string]NodeSyncTopicState{
		model.SyncTopicEgress:   {Revision: runtime.Revision, AppliedAt: common.GetTimestamp()},
		model.SyncTopicChannels: {Revision: revisions[model.SyncTopicChannels], AppliedAt: common.GetTimestamp()},
	}
	nodeSync.mu.Unlock()
	t.Cleanup(func() {
		nodeSync.mu.Lock()
		nodeSync.states = oldStates
		nodeSync.mu.Unlock()
	})

	hitsBeforeLegacy := upstreamHits.Load()
	accepted := postNodeEgressControl(t, legacyEncoded, legacyBody, runtime.NodeDomains["node-b"], runtime.Revision, revisions[model.SyncTopicChannels])
	assert.Equal(t, http.StatusOK, accepted.Code, accepted.Body.String())
	assert.Equal(t, "ok", accepted.Body.String())
	assert.EqualValues(t, hitsBeforeLegacy+1, upstreamHits.Load())

	// An old sender that is one revision behind this node is answered as
	// syncing before its body is read, and the upstream is never reached.
	stale := legacy
	stale.ChannelRevision = revisions[model.SyncTopicChannels] - 1
	stale.Nonce = strings.Repeat("b", 32)
	stale.MAC = egressHotfixLegacySignature(stale, true)
	staleEncoded, err := common.Marshal(stale)
	require.NoError(t, err)
	syncing := postNodeEgressControl(t, staleEncoded, legacyBody, runtime.NodeDomains["node-b"], runtime.Revision, revisions[model.SyncTopicChannels])
	assert.Equal(t, http.StatusServiceUnavailable, syncing.Code)
	assert.Equal(t, nodeEgressStatusSyncing, syncing.Header().Get(nodeEgressStatusHeader))
	assert.EqualValues(t, hitsBeforeLegacy+1, upstreamHits.Load(), "a syncing answer must not reach the upstream")

	// New sender, old receiver: a legacy-shaped control must be byte-identical
	// after an old structure re-encodes it, and the current decoder must read it
	// with no invented fields.
	legacyShaped := nodeEgressRelayRequest{Version: NodeEgressProtocolVersion, Action: "relay", Source: "node-a", SourceStartedAt: common.StartTime,
		Target: "node-b", StartedAt: common.StartTime + 1, Origin: runtime.NodeDomains["node-b"],
		Timestamp: common.GetTimestamp(), Nonce: strings.Repeat("c", 32), Hop: 1, ChannelID: ch.Id,
		Revision: runtime.Revision, ChannelRevision: revisions[model.SyncTopicChannels],
		PolicyDigest: egressHotfixLegacyDigest(t, runtime, ch.Id, revisions[model.SyncTopicChannels]),
		Method:       http.MethodPost, URL: "https://api.openai.com/v1/chat/completions", Host: "api.openai.com",
		Headers:  []nodeEgressHeader{{Name: "content-type", Values: []string{"application/json"}}},
		BodySize: int64(len(legacyBody)), BodyHash: hex.EncodeToString(bodyHash[:])}
	legacyShapedEncoded, err := common.Marshal(legacyShaped)
	require.NoError(t, err)
	var oldView egressHotfixLegacyRequest
	require.NoError(t, common.Unmarshal(legacyShapedEncoded, &oldView))
	oldReencoded, err := common.Marshal(oldView)
	require.NoError(t, err)
	require.Equal(t, legacyShapedEncoded, oldReencoded, "legacy-shaped control must be byte-identical for an old receiver")
	var back nodeEgressRelayRequest
	require.NoError(t, common.Unmarshal(legacyShapedEncoded, &back))
	assert.Equal(t, 0, back.PolicyDigestVersion)
	assert.False(t, back.ChannelTest)

	// Version 2 controls carry the scoped digest and are byte-stable as well.
	scoped := legacyShaped
	scoped.PolicyDigestVersion = NodeEgressDigestVersion
	scoped.PolicyDigest = strings.Repeat("d", 64)
	scoped.Nonce = strings.Repeat("e", 32)
	scopedEncoded, err := common.Marshal(scoped)
	require.NoError(t, err)
	var scopedBack nodeEgressRelayRequest
	require.NoError(t, common.Unmarshal(scopedEncoded, &scopedBack))
	assert.Equal(t, NodeEgressDigestVersion, scopedBack.PolicyDigestVersion)
	scopedReencoded, err := common.Marshal(scopedBack)
	require.NoError(t, err)
	require.Equal(t, scopedEncoded, scopedReencoded)
}

// TestNodeEgressChannelTestOnlyThroughMarkedAttempt checks brief D: a disabled
// channel forwards only for an attempt carrying the administrator test mark,
// and the mark travels inside the signed control instead of a public header.
func TestNodeEgressChannelTestOnlyThroughMarkedAttempt(t *testing.T) {
	secret := "synthetic-domain-relay-secret-0123456789abcdef"
	var outerURL string
	outerProxy := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.TLS = nil
		nodeDomainRelayHandlerForIdentity("node-b", common.StartTime+1).ServeHTTP(w, r)
	}))
	t.Cleanup(outerProxy.Close)
	parsedProxy, err := url.Parse(outerProxy.URL)
	require.NoError(t, err)
	outerURL = "https://" + parsedProxy.Host

	_, ch := setupDomainRelayTestEnv(t, "node-a", "node-b", outerURL, secret)
	settings, err := model.ReadChannelEgressSettings(ch.Setting)
	require.NoError(t, err)
	prevOuterTLS := nodeDomainOuterTLSConfig
	prevOuterDial := nodeDomainDialContext
	nodeDomainOuterTLSConfig = func(serverName string) *tls.Config {
		cfg := outerProxy.Client().Transport.(*http.Transport).TLSClientConfig.Clone()
		cfg.ServerName = serverName
		return cfg
	}
	nodeDomainDialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, network, parsedProxy.Host)
	}
	t.Cleanup(func() {
		nodeDomainOuterTLSConfig = prevOuterTLS
		nodeDomainDialContext = prevOuterDial
	})
	prevUpstream := nodeEgressUpstreamClientFactory
	var upstreamHits atomic.Int32
	nodeEgressUpstreamClientFactory = func(_ dto.ChannelSettings, _ *url.URL) *http.Client {
		return &http.Client{Transport: firstByteTestTransport(func(*http.Request) (*http.Response, error) {
			upstreamHits.Add(1)
			return &http.Response{StatusCode: http.StatusOK, Proto: "HTTP/1.1", Header: http.Header{}, Body: io.NopCloser(bytes.NewBufferString("ok"))}, nil
		})}
	}
	t.Cleanup(func() { nodeEgressUpstreamClientFactory = prevUpstream })

	// Disable the channel on both sides, then let the snapshot pick it up.
	require.NoError(t, model.DB.Model(&model.SystemInstance{}).Where("node_name = ?", "node-b").Update("info",
		string(egressHotfixPeerInfo(t, NodeEgressDigestVersion))).Error)
	nodeEgressHeartbeatCache.Lock()
	nodeEgressHeartbeatCache.entries = map[string]nodeEgressHeartbeatEntry{}
	nodeEgressHeartbeatCache.Unlock()
	require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", ch.Id).Update("status", common.ChannelStatusManuallyDisabled).Error)
	require.NoError(t, PublishNodeEgressRuntimeSnapshot(t.Context()))
	observeEgressTargets(t)
	snapshot := nodeEgressSnapshotPublication.Load()
	require.NotNil(t, snapshot)
	for _, row := range snapshot.runtime.Channels {
		if row.Id == ch.Id {
			require.Equal(t, common.ChannelStatusManuallyDisabled, row.Status)
		}
	}

	roundTrip := func(ctx context.Context) (*http.Response, error) {
		transport := &nodeEgressTransport{channelID: ch.Id, settings: settings, next: firstByteTestTransport(func(*http.Request) (*http.Response, error) {
			return nil, io.EOF
		})}
		payload := []byte(`{"model":"gpt-4o"}`)
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://api.openai.com/v1/chat/completions", bytes.NewReader(payload))
		require.NoError(t, err)
		req.GetBody = func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(payload)), nil }
		req.Header.Set("Content-Type", "application/json")
		return (&http.Client{Transport: transport}).Do(req)
	}

	// Ordinary traffic on the disabled channel is refused on both ends.
	_, err = roundTrip(t.Context())
	require.Error(t, err)
	assert.Zero(t, upstreamHits.Load())

	// An authenticated administrator test is allowed and really reaches the
	// bound node's upstream. The test mark is carried inside the signed control,
	// so the transport must run with a current snapshot and a live node.
	testCtx := WithNodeEgressChannelTest(t.Context())
	resp, err := roundTrip(testCtx)
	require.NoError(t, err)
	_, _ = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()
	assert.Equal(t, http.StatusOK, resp.StatusCode)
	assert.EqualValues(t, 1, upstreamHits.Load())
}

// postNodeEgressControl calls the receiver handler with a verified peer chain so
// the whole verification path runs for one serialized control and body. The
// caller's revision pair must match this handler's own applied state, exactly
// like a real peer that has already applied the same topics.
func postNodeEgressControl(t *testing.T, encoded, body []byte, origin string, egressRevision, channelRevision int64) *httptest.ResponseRecorder {
	t.Helper()
	// A peer's heartbeat and applied revisions changed, so the short shared
	// cache must not answer with the row this test read before.
	nodeEgressHeartbeatCache.Lock()
	nodeEgressHeartbeatCache.entries = map[string]nodeEgressHeartbeatEntry{}
	nodeEgressHeartbeatCache.Unlock()
	nodeSync.mu.Lock()
	oldStates := nodeSync.states
	nodeSync.states = map[string]NodeSyncTopicState{
		model.SyncTopicEgress:   {Revision: egressRevision, AppliedAt: common.GetTimestamp()},
		model.SyncTopicChannels: {Revision: channelRevision, AppliedAt: common.GetTimestamp()},
	}
	nodeSync.mu.Unlock()
	t.Cleanup(func() {
		nodeSync.mu.Lock()
		nodeSync.states = oldStates
		nodeSync.mu.Unlock()
	})

	bodyBytes := append(prefixControl(t, encoded), body...)
	parsed, err := url.Parse(origin)
	require.NoError(t, err)
	request := httptest.NewRequest(http.MethodPost, origin+NodeEgressInternalPath, bytes.NewReader(bodyBytes))
	request.Host = parsed.Host
	request.TLS = &tls.ConnectionState{Version: tls.VersionTLS13, HandshakeComplete: true}
	request.Header.Set("Content-Type", nodeEgressContentType)
	peerURI, err := url.Parse(mustNodeURI(t, "node-a"))
	require.NoError(t, err)
	certificate := &x509.Certificate{Subject: pkix.Name{CommonName: "node-a"}, URIs: []*url.URL{peerURI}}
	request.TLS.PeerCertificates = []*x509.Certificate{certificate}
	request.TLS.VerifiedChains = [][]*x509.Certificate{{certificate}}

	recorder := httptest.NewRecorder()
	handleNodeEgressRelayWithIdentity(recorder, request, origin, true, "node-b", common.StartTime+1)
	return recorder
}

// markEgressTopicsApplied records that this node has applied the current
// snapshot's revisions, the way the sync loop does after a reload.
func markEgressTopicsApplied(t *testing.T) {
	t.Helper()
	publication := nodeEgressSnapshotPublication.Load()
	require.NotNil(t, publication)
	nodeSync.mu.Lock()
	if nodeSync.states == nil {
		nodeSync.states = map[string]NodeSyncTopicState{}
	}
	nodeSync.states[model.SyncTopicEgress] = NodeSyncTopicState{Revision: publication.runtime.Revision, AppliedAt: common.GetTimestamp()}
	nodeSync.states[model.SyncTopicChannels] = NodeSyncTopicState{Revision: publication.channelRevision, AppliedAt: common.GetTimestamp()}
	nodeSync.mu.Unlock()
}

// observeEgressTargets probes the current snapshot's targets and records the
// observations the forwarding transport requires. It runs the real probe loop,
// so an eligible target is only created where production would create one.
func observeEgressTargets(t *testing.T) {
	t.Helper()
	previousProbe := nodeEgressProbeRunner
	nodeEgressProbeRunner = func(_ context.Context, instance *model.SystemInstance, info *SystemInstanceEgressInfo) NodeEgressProbeObservation {
		checkedAt := common.GetTimestamp()
		zero := int64(0)
		return NodeEgressProbeObservation{Eligible: true, LatencyMs: &zero, CheckedAt: &checkedAt}
	}
	t.Cleanup(func() { nodeEgressProbeRunner = previousProbe })
	publication := nodeEgressSnapshotPublication.Load()
	require.NotNil(t, publication)
	nodeSync.mu.Lock()
	oldStates := nodeSync.states
	nodeSync.states = map[string]NodeSyncTopicState{
		model.SyncTopicEgress:   {Revision: publication.runtime.Revision, AppliedAt: common.GetTimestamp()},
		model.SyncTopicChannels: {Revision: publication.channelRevision, AppliedAt: common.GetTimestamp()},
	}
	nodeSync.mu.Unlock()
	t.Cleanup(func() {
		nodeSync.mu.Lock()
		nodeSync.states = oldStates
		nodeSync.mu.Unlock()
	})
	nodeEgressProbes.Lock()
	nodeEgressProbes.observations = map[nodeEgressProbeKey]NodeEgressProbeObservation{}
	nodeEgressProbes.Unlock()
	t.Cleanup(func() {
		nodeEgressProbes.Lock()
		nodeEgressProbes.observations = map[nodeEgressProbeKey]NodeEgressProbeObservation{}
		nodeEgressProbes.Unlock()
	})
	targets := nodeEgressProbeTargets(publication.runtime, common.GetTimestamp())
	require.NotEmpty(t, targets)
	refreshNodeEgressProbeTargetsWithLimits(t.Context(), targets, common.GetTimestamp(), 8, 1, 2, &nodeEgressProbeRefreshCursor, nodeEgressProbeRunner)
}

func mustNodeURI(t *testing.T, nodeName string) string {
	t.Helper()
	uri, err := nodeEgressNodeURI(nodeName)
	require.NoError(t, err)
	return uri
}

func prefixControl(t *testing.T, encoded []byte) []byte {
	t.Helper()
	var prefix [4]byte
	binary.BigEndian.PutUint32(prefix[:], uint32(len(encoded)))
	return append(prefix[:], encoded...)
}
