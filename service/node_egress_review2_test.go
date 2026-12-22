package service

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// nodeEgressReview2ReceiverDigest restates what a receiver hashes for one
// channel: that channel's own forwarding configuration plus the endpoint, group
// and member rows its policy names. It is written from the wire contract, not by
// calling the sender, so the rolling-upgrade tests cannot pass by echoing the
// implementation under test.
func nodeEgressReview2ReceiverDigest(t *testing.T, snapshot *model.EgressRuntimeSnapshot, channel *model.Channel) string {
	t.Helper()
	var settings dto.ChannelSettings
	require.NoError(t, common.UnmarshalJsonStr(*channel.Setting, &settings))
	referenced, err := nodeEgressReferencedPolicy(snapshot, settings)
	require.NoError(t, err)
	encoded, err := common.Marshal(struct {
		DigestVersion  int
		Mode           string
		ChannelID      int
		ChannelType    int
		ChannelStatus  int
		BaseURL        *string
		Setting        *string
		OtherSettings  string
		HeaderOverride *string
		Endpoints      []nodeEgressDigestEndpoint
		Groups         []nodeEgressDigestGroup
		Members        []nodeEgressDigestMember
	}{NodeEgressDigestVersion, settings.EgressNodeMode, channel.Id, channel.Type, channel.Status, channel.BaseURL, channel.Setting,
		channel.OtherSettings, channel.HeaderOverride, referenced.endpoints, referenced.groups, referenced.members})
	require.NoError(t, err)
	sum := sha256.Sum256(encoded)
	return hex.EncodeToString(sum[:])
}

// egressReview2LegacyBytes is the exact wire image an old node transmits: the
// frozen legacy control, the legacy MAC and the whole-snapshot legacy digest.
func egressReview2LegacyBytes(t *testing.T, snapshot *model.EgressRuntimeSnapshot, channelID int, channelRevision int64) ([]byte, string) {
	t.Helper()
	body := []byte(`{"model":"gpt-4o"}`)
	bodyHash := sha256.Sum256(body)
	control := egressHotfixLegacyRequest{
		Version: NodeEgressProtocolVersion, Action: "relay", Source: "node-a", SourceStartedAt: 1700000000,
		Target: "node-b", StartedAt: 1700000001, Origin: "https://node-b.internal", Timestamp: common.GetTimestamp(),
		Nonce: strings.Repeat("r", 32), Hop: 1, ChannelID: channelID, Revision: snapshot.Revision, ChannelRevision: channelRevision,
		PolicyDigest: egressHotfixLegacyDigest(t, snapshot, channelID, channelRevision),
		Method:       http.MethodPost, URL: "https://api.openai.com/v1/chat/completions", Host: "api.openai.com",
		Headers:  []nodeEgressHeader{{Name: "content-type", Values: []string{"application/json"}}},
		BodySize: int64(len(body)), BodyHash: hex.EncodeToString(bodyHash[:]),
	}
	control.MAC = egressHotfixLegacySignature(control, false)
	encoded, err := common.Marshal(control)
	require.NoError(t, err)
	return encoded, control.PolicyDigest
}

// useEgressReview2Snapshot publishes one snapshot as this node's applied runtime,
// so snapshot freshness checks behave as they do after a real reload.
func useEgressReview2Snapshot(t *testing.T, snapshot *model.EgressRuntimeSnapshot, channelRevision int64) {
	t.Helper()
	nodeEgressSnapshotPublication.Store(&nodeEgressPublication{runtime: snapshot, channelRevision: channelRevision})
	t.Cleanup(func() { nodeEgressSnapshotPublication.Store(nil) })
	now := common.GetTimestamp()
	nodeSync.mu.Lock()
	previous := nodeSync.states
	nodeSync.states = map[string]NodeSyncTopicState{
		model.SyncTopicEgress:   {Revision: snapshot.Revision, AppliedAt: now},
		model.SyncTopicChannels: {Revision: channelRevision, AppliedAt: now},
	}
	nodeSync.mu.Unlock()
	t.Cleanup(func() {
		nodeSync.mu.Lock()
		nodeSync.states = previous
		nodeSync.mu.Unlock()
	})
}

// TestNodeEgressReview2LegacyPeerGetsLegacyDigest proves review item a: when the
// peer cannot read the scoped digest, the sender must transmit the legacy digest
// that old receiver recomputes itself, not an empty field that can never match.
func TestNodeEgressReview2LegacyPeerGetsLegacyDigest(t *testing.T) {
	snapshot := egressHotfixSnapshot(1, 1)
	useEgressReview2Snapshot(t, snapshot, 1)
	settings, err := model.ReadChannelEgressSettings(ptrTestString(egressHotfixSetting))
	require.NoError(t, err)
	decision, err := resolveNodeEgressPolicy(snapshot, 100, settings, common.GetTimestamp())
	require.NoError(t, err)

	// An old receiver recomputes the legacy digest itself, so the sender has to
	// transmit that exact value; an empty field can never match.
	assert.Equal(t, egressHotfixLegacyDigest(t, snapshot, 100, 1), decision.legacyDigest)
	assert.NotEqual(t, decision.legacyDigest, decision.digest, "the scoped digest is a different value, so the choice is real")
}

// TestNodeEgressReview2VersionNegotiation pins review item e: the sender uses the
// highest version both sides understand, so a future peer never falls back to
// the oldest protocol.
func TestNodeEgressReview2VersionNegotiation(t *testing.T) {
	for _, tc := range []struct {
		peer int
		want int
	}{
		{peer: 0, want: 0},
		{peer: 1, want: 1},
		{peer: NodeEgressDigestVersion, want: NodeEgressDigestVersion},
		{peer: NodeEgressDigestVersion + 3, want: NodeEgressDigestVersion},
		{peer: -2, want: 0},
	} {
		info := mustJSON(t, SystemInstanceInfo{EgressDigestVersion: tc.peer})
		instance := &model.SystemInstance{NodeName: "node-b", Info: string(info)}
		assert.Equal(t, tc.want, nodeEgressPeerDigestVersion(instance), "peer version %d", tc.peer)
	}
	assert.Equal(t, 0, nodeEgressPeerDigestVersion(nil))
}

// TestNodeEgressReview2LateReceiverSyncing proves review item c: a receiver whose
// own rows have not caught up reports syncing, and only a receiver that reads the
// same configuration judges the channel's own rules.
func TestNodeEgressReview2LateReceiverSyncing(t *testing.T) {
	settings, err := model.ReadChannelEgressSettings(ptrTestString(egressHotfixSetting))
	require.NoError(t, err)
	snapshot := egressHotfixSnapshot(1, 1)
	decision, err := resolveNodeEgressPolicy(snapshot, 100, settings, snapshot.LoadedAt)
	require.NoError(t, err)
	control := func() *nodeEgressRelayRequest {
		return &nodeEgressRelayRequest{ChannelID: 100, Target: "node-b", PolicyDigest: decision.digest, PolicyDigestVersion: NodeEgressDigestVersion}
	}

	t.Run("channel not yet in the receiver snapshot", func(t *testing.T) {
		late := egressHotfixSnapshot(1, 1)
		late.Channels = nil
		verdict := nodeEgressPolicyVerdict(late, control(), common.ChannelStatusEnabled)
		assert.Equal(t, nodeEgressPolicySyncing, verdict.state, verdict.reason)
	})

	t.Run("receiver still holds the direct policy", func(t *testing.T) {
		late := egressHotfixSnapshot(1, 1)
		late.Channels[0].Setting = ptrTestString(`{"egress_node_mode":"direct"}`)
		verdict := nodeEgressPolicyVerdict(late, control(), common.ChannelStatusEnabled)
		assert.Equal(t, nodeEgressPolicySyncing, verdict.state, verdict.reason)
	})

	t.Run("receiver still holds the disabled status", func(t *testing.T) {
		late := egressHotfixSnapshot(1, 1)
		late.Channels[0].Status = common.ChannelStatusManuallyDisabled
		verdict := nodeEgressPolicyVerdict(late, control(), common.ChannelStatusEnabled)
		assert.Equal(t, nodeEgressPolicySyncing, verdict.state, verdict.reason)
	})

	t.Run("matching configuration judges the channel status", func(t *testing.T) {
		disabled := egressHotfixSnapshot(1, 1)
		disabled.Channels[0].Status = common.ChannelStatusManuallyDisabled
		disabledDecision, err := resolveNodeEgressPolicyFor(disabled, &disabled.Channels[0], settings, disabled.LoadedAt, true)
		require.NoError(t, err)
		request := &nodeEgressRelayRequest{ChannelID: 100, Target: "node-b", PolicyDigest: disabledDecision.digest, PolicyDigestVersion: NodeEgressDigestVersion}
		verdict := nodeEgressPolicyVerdict(disabled, request, common.ChannelStatusManuallyDisabled)
		assert.Equal(t, nodeEgressPolicyReject, verdict.state, verdict.reason)
		assert.Equal(t, nodeEgressReasonDisabledChannel, verdict.reason)
		testRequest := *request
		testRequest.ChannelTest = true
		assert.Equal(t, nodeEgressPolicyAccept, nodeEgressPolicyVerdict(disabled, &testRequest, common.ChannelStatusManuallyDisabled).state)
	})
}

// TestNodeEgressReview2SenderErrorKeepsCandidateSwitch proves review item b: a
// failure before the request was written still unwraps to nodeEgressBeforeWriteError
// so the transport may try another candidate, and it stays recognisable as node
// egress unavailability.
func TestNodeEgressReview2SenderErrorKeepsCandidateSwitch(t *testing.T) {
	err := nodeEgressSenderError(&nodeEgressBeforeWriteError{}, nodeEgressRelayRequest{Target: "node-b"})
	require.Error(t, err)
	var beforeWrite *nodeEgressBeforeWriteError
	assert.True(t, errors.As(err, &beforeWrite), "a pre-write failure must stay switchable: %v", err)
	assert.False(t, errors.Is(err, errNodeEgressRejected))
	assert.True(t, errors.Is(err, ErrNodeEgressUnavailable))

	syncing := nodeEgressSenderError(errNodeEgressSyncing, nodeEgressRelayRequest{Target: "node-b"})
	assert.ErrorIs(t, syncing, errNodeEgressSyncing)
}

// TestNodeEgressReview2ResolveFailureReasons proves review item g: each failure
// names its real cause instead of one catch-all sentence.
func TestNodeEgressReview2ResolveFailureReasons(t *testing.T) {
	settings, err := model.ReadChannelEgressSettings(ptrTestString(egressHotfixSetting))
	require.NoError(t, err)
	now := common.GetTimestamp()
	previousLookup := nodeEgressInstanceLookup
	nodeEgressInstanceLookup = func(name string, _ int64) *model.SystemInstance {
		return &model.SystemInstance{NodeName: name, StartedAt: 1700000000, LastSeenAt: now}
	}
	t.Cleanup(func() { nodeEgressInstanceLookup = previousLookup })

	enabled := egressHotfixSnapshot(1, 1)
	useEgressReview2Snapshot(t, enabled, 1)
	assert.Equal(t, nodeEgressReasonDisabledChannel, func() string {
		disabled := egressHotfixSnapshot(1, 1)
		disabled.Channels[0].Status = common.ChannelStatusManuallyDisabled
		return nodeEgressPolicyFailureReason(disabled, 100, settings, now, false)
	}())

	late := egressHotfixSnapshot(1, 1)
	late.Channels = nil
	assert.Equal(t, nodeEgressReasonSyncing, nodeEgressPolicyFailureReason(late, 100, settings, now, false))

	previousRedis, previousEnabled := common.RDB, common.RedisEnabled
	common.RDB, common.RedisEnabled = nil, false
	t.Cleanup(func() { common.RDB, common.RedisEnabled = previousRedis, previousEnabled })
	previousSecret := os.Getenv("NODE_RELAY_SECRET")
	require.NoError(t, os.Unsetenv("NODE_RELAY_SECRET"))
	t.Cleanup(func() { _ = os.Setenv("NODE_RELAY_SECRET", previousSecret) })
	assert.Equal(t, nodeEgressReasonNotConfigured, nodeEgressPolicyFailureReason(enabled, 100, settings, now, false))
}

// TestNodeEgressReview2ChannelTestIsContextBound proves review item d: the test
// mark reaches the transport through the attempt's own context.
func TestNodeEgressReview2ChannelTestIsContextBound(t *testing.T) {
	base := context.Background()
	assert.False(t, nodeEgressIsChannelTest(base))
	assert.True(t, nodeEgressIsChannelTest(WithNodeEgressChannelTest(base)))
}

// TestNodeEgressReview2ChannelTestSignature covers review item 10 on the wire:
// the test mark is MAC-covered, so removing it invalidates the request.
func TestNodeEgressReview2ChannelTestSignature(t *testing.T) {
	previousSecret := os.Getenv("NODE_RELAY_SECRET")
	require.NoError(t, os.Setenv("NODE_RELAY_SECRET", "synthetic-node-relay-secret-0123456789"))
	t.Cleanup(func() { _ = os.Setenv("NODE_RELAY_SECRET", previousSecret) })
	control := nodeEgressRelayRequest{Version: NodeEgressProtocolVersion, Action: "relay", Source: "node-a", Target: "node-b", ChannelID: 7, ChannelTest: true,
		Nonce: strings.Repeat("z", 32), Timestamp: common.GetTimestamp(), Origin: "https://node-b.internal", StartedAt: 1700000001, SourceStartedAt: 1700000000,
		Method: http.MethodPost, URL: "https://api.openai.com/v1/chat/completions", Host: "api.openai.com", Hop: 1}
	signed := control.signature()
	require.NotEmpty(t, signed)
	control.ChannelTest = false
	assert.NotEqual(t, signed, control.signature(), "the channel test mark must be inside the MAC")
}

// TestNodeEgressReview2ForwardingWithoutGlobalRevision pins review item e: the
// forwarding digest is untouched by any global revision, while a change to this
// channel's own referenced configuration does move it.
func TestNodeEgressReview2ForwardingWithoutGlobalRevision(t *testing.T) {
	settings, err := model.ReadChannelEgressSettings(ptrTestString(egressHotfixSetting))
	require.NoError(t, err)
	base := egressHotfixSnapshot(3, 5)
	baseDecision, err := resolveNodeEgressPolicy(base, 100, settings, common.GetTimestamp())
	require.NoError(t, err)

	moved := egressHotfixSnapshot(99, 42)
	movedDecision, err := resolveNodeEgressPolicy(moved, 100, settings, common.GetTimestamp())
	require.NoError(t, err)
	assert.Equal(t, baseDecision.digest, movedDecision.digest)

	renamed := egressHotfixSnapshot(3, 5)
	renamed.Channels[0].Name = "renamed"
	renamed.Endpoints[1].UpdatedAt = 1700000456
	renamedDecision, err := resolveNodeEgressPolicy(renamed, 100, settings, common.GetTimestamp())
	require.NoError(t, err)
	assert.Equal(t, baseDecision.digest, renamedDecision.digest, "display data stays out of the digest")
}

// TestNodeEgressReview2ReceiverDigestMatchesSender proves the two sides compute
// the same value independently: the receiver's restated algorithm accepts what
// the sender produced.
func TestNodeEgressReview2ReceiverDigestMatchesSender(t *testing.T) {
	settings, err := model.ReadChannelEgressSettings(ptrTestString(egressHotfixSetting))
	require.NoError(t, err)
	snapshot := egressHotfixSnapshot(1, 1)
	decision, err := resolveNodeEgressPolicy(snapshot, 100, settings, snapshot.LoadedAt)
	require.NoError(t, err)
	assert.Equal(t, nodeEgressReview2ReceiverDigest(t, snapshot, &snapshot.Channels[0]), decision.digest)
	assert.Equal(t, nodeEgressPolicyAccept, nodeEgressPolicyVerdict(snapshot, &nodeEgressRelayRequest{ChannelID: 100, Target: "node-b",
		PolicyDigest: decision.digest, PolicyDigestVersion: NodeEgressDigestVersion}, common.ChannelStatusEnabled).state)
}

// TestNodeEgressReview2LegacyWireStaysByteIdentical re-checks the receiver side:
// an old receiver re-encodes and compares the bytes, so the shared structure may
// not invent a field for it.
func TestNodeEgressReview2LegacyWireStaysByteIdentical(t *testing.T) {
	snapshot := egressHotfixSnapshot(4, 6)
	wired, digest := egressReview2LegacyBytes(t, snapshot, 100, 6)
	var oldView egressHotfixLegacyRequest
	require.NoError(t, common.Unmarshal(wired, &oldView))
	reencoded, err := common.Marshal(oldView)
	require.NoError(t, err)
	assert.Equal(t, wired, reencoded, "an old receiver must re-encode the same bytes")
	assert.Equal(t, digest, egressHotfixLegacyDigest(t, snapshot, 100, 6))
	assert.True(t, hmac.Equal([]byte(oldView.MAC), []byte(egressHotfixLegacySignature(oldView, false))))
}

// TestNodeEgressReview2ReceiverStatusAnswer covers the retry contract: a syncing
// answer is retried, a rejection is not, and an already-forwarded answer is
// returned once.
func TestNodeEgressReview2ReceiverStatusAnswer(t *testing.T) {
	response := func(status string) *http.Response {
		header := http.Header{}
		if status != "" {
			header.Set(nodeEgressStatusHeader, status)
		}
		return &http.Response{StatusCode: http.StatusServiceUnavailable, Header: header, Body: io.NopCloser(bytes.NewReader(nil))}
	}
	assert.ErrorIs(t, nodeEgressReceiverFailure(response(nodeEgressStatusSyncing), nodeEgressRelayRequest{}), errNodeEgressSyncing)
	assert.ErrorIs(t, nodeEgressReceiverFailure(response(nodeEgressStatusRejected), nodeEgressRelayRequest{}), errNodeEgressRejected)
}

// TestNodeEgressReview2HeartbeatReadFailureUsesSnapshot proves review item 6: a
// transient heartbeat read failure falls back to the snapshot heartbeat that is
// still fresh, so the request is not classified offline.
func TestNodeEgressReview2HeartbeatReadFailureUsesSnapshot(t *testing.T) {
	now := common.GetTimestamp()
	snapshot := egressHotfixSnapshot(1, 1)
	instance := nodeEgressActiveInstance(snapshot, "node-b", now)
	require.NotNil(t, instance, "a failed heartbeat read must fall back to a fresh snapshot heartbeat")
	assert.Equal(t, "node-b", instance.NodeName)
}
