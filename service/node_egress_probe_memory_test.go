package service

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/alicebob/miniredis/v2"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func probeMemoryRedisFixture(t *testing.T) *redis.Client {
	t.Helper()
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	previousRDB, previousEnabled := common.RDB, common.RedisEnabled
	common.RDB, common.RedisEnabled = rdb, true
	t.Cleanup(func() { common.RDB, common.RedisEnabled = previousRDB, previousEnabled })
	return rdb
}

func probeMemoryResetObservations(t *testing.T) {
	t.Helper()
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

// probeMemorySecret sets the shared node relay secret the probe authenticates
// with and restores the previous value.
func probeMemorySecret(t *testing.T) {
	t.Helper()
	previous := os.Getenv("NODE_RELAY_SECRET")
	require.NoError(t, os.Setenv("NODE_RELAY_SECRET", "synthetic-node-relay-secret-0123456789"))
	t.Cleanup(func() { _ = os.Setenv("NODE_RELAY_SECRET", previous) })
}

// TestNodeEgressProbeMemoryAcceptsRevisionChange proves the user's "refresh
// makes every probe fail" report: a channel revision applied while the runtime
// snapshot still holds the previous one must not turn a reachable target into an
// unknown or failed probe.
func TestNodeEgressProbeMemoryAcceptsRevisionChange(t *testing.T) {
	probeMemorySecret(t)
	snapshot := egressHotfixSnapshot(42, 42)
	useEgressReview2Snapshot(t, snapshot, 42)
	nodeSync.mu.Lock()
	nodeSync.states[model.SyncTopicChannels] = NodeSyncTopicState{Revision: 99, AppliedAt: common.GetTimestamp()}
	nodeSync.mu.Unlock()

	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request nodeEgressProbeRequest
		if common.DecodeJson(r.Body, &request) != nil {
			http.Error(w, "bad", http.StatusBadRequest)
			return
		}
		reply := nodeEgressProbeResponse{Version: NodeEgressProtocolVersion, Node: request.Target, StartedAt: request.StartedAt, Ready: true,
			MAC: nodeEgressProbeResponseMAC(request, true)}
		encoded, err := common.Marshal(reply)
		if err != nil {
			http.Error(w, "bad", http.StatusInternalServerError)
			return
		}
		_, _ = w.Write(encoded)
	}))
	t.Cleanup(server.Close)
	parsed, err := url.Parse(server.URL)
	require.NoError(t, err)

	now := common.GetTimestamp()
	target := &model.SystemInstance{NodeName: "probe-memory-node", StartedAt: 1700000001, LastSeenAt: now}
	source := &model.SystemInstance{NodeName: common.GetNodeIdentity().Name, StartedAt: common.StartTime, LastSeenAt: now}
	previousLookup := nodeEgressInstanceLookup
	nodeEgressInstanceLookup = func(name string, _ int64) *model.SystemInstance {
		switch name {
		case target.NodeName:
			return target
		case source.NodeName:
			return source
		}
		return nil
	}
	t.Cleanup(func() { nodeEgressInstanceLookup = previousLookup })
	previousFactory := nodeEgressHTTPClientFactory
	nodeEgressHTTPClientFactory = func(_ string, _ string) (*http.Client, error) {
		return server.Client(), nil
	}
	t.Cleanup(func() { nodeEgressHTTPClientFactory = previousFactory })

	observation := ProbeNodeEgress(t.Context(), target, &SystemInstanceEgressInfo{RelayURL: "https://" + parsed.Host, Ready: true, ProtocolVersion: NodeEgressProtocolVersion})
	assert.True(t, observation.Eligible, "a reachable target must stay online, reason=%q detail=%q state=%q", observation.Reason, observation.FailureDetail, observation.State)
	assert.Empty(t, observation.Reason)
}

// TestNodeEgressProbeMemoryConsecutiveFailures covers the stability rule: one
// failure keeps the last success, three consecutive failures flip the state, and
// one success restores it immediately.
func TestNodeEgressProbeMemoryConsecutiveFailures(t *testing.T) {
	probeMemoryResetObservations(t)
	now := common.GetTimestamp()
	instance := &model.SystemInstance{NodeName: "probe-memory-node", StartedAt: 1700000001, LastSeenAt: now}
	info := &SystemInstanceEgressInfo{RelayURL: "https://probe-memory.invalid", Ready: true, ProtocolVersion: NodeEgressProtocolVersion}
	success := NodeEgressProbeObservation{Eligible: true, CheckedAt: &now}
	recordNodeEgressProbe(instance, info, success, now)

	fail := func(at int64) NodeEgressProbeObservation {
		observation := NodeEgressProbeObservation{Reason: "timeout", CheckedAt: &at}
		recordNodeEgressProbe(instance, info, observation, at)
		return NodeEgressProbeState(instance, info, at)
	}
	assert.True(t, fail(now+1).Eligible, "one failure must not flip a healthy target")
	assert.True(t, fail(now+2).Eligible, "two failures must not flip a healthy target")
	third := fail(now + 3)
	assert.False(t, third.Eligible, "three consecutive failures flip the target")
	assert.Equal(t, "timeout", third.Reason)

	recoveredAt := now + 4
	recovered := NodeEgressProbeObservation{Eligible: true, CheckedAt: &recoveredAt}
	recordNodeEgressProbe(instance, info, recovered, recoveredAt)
	assert.True(t, NodeEgressProbeState(instance, info, recoveredAt).Eligible, "one success must restore immediately")
}

// TestNodeEgressProbeMemoryLocalIncludedInRound proves the local node joins the
// background round, including a single-node deployment where it has no relay URL
// or domain: its readiness comes from the local Redis self check.
func TestNodeEgressProbeMemoryLocalIncludedInRound(t *testing.T) {
	now := common.GetTimestamp()
	localName := common.GetNodeIdentity().Name
	local := &model.SystemInstance{NodeName: localName, StartedAt: common.StartTime, LastSeenAt: now}
	remote := &model.SystemInstance{NodeName: "probe-memory-remote", StartedAt: 1700000001, LastSeenAt: now}
	previousLookup := nodeEgressInstanceLookup
	nodeEgressInstanceLookup = func(name string, _ int64) *model.SystemInstance {
		switch name {
		case localName:
			return local
		case remote.NodeName:
			return remote
		}
		return nil
	}
	t.Cleanup(func() { nodeEgressInstanceLookup = previousLookup })

	snapshot := &model.EgressRuntimeSnapshot{LoadedAt: now,
		Endpoints: []model.EgressEndpoint{
			{Id: 1, Kind: model.EgressEndpointKindClusterNode, SourceKey: localName, Enabled: true},
			{Id: 2, Kind: model.EgressEndpointKindClusterNode, SourceKey: remote.NodeName, Enabled: true},
			{Id: 3, Kind: model.EgressEndpointKindProxy, SourceKey: "42", Enabled: true},
		},
	}
	targets := nodeEgressProbeTargets(snapshot, now)
	names := make([]string, 0, len(targets))
	for _, target := range targets {
		names = append(names, target.instance.NodeName)
	}
	assert.Contains(t, names, localName, "the local node must be refreshed by the background round")
	assert.Contains(t, names, remote.NodeName)
}

// TestNodeEgressProbeMemorySharedAcrossInstances covers "the state does not
// remember": a record written by one observing instance is visible to another
// instance through Redis even after its process memory is gone.
func TestNodeEgressProbeMemorySharedAcrossInstances(t *testing.T) {
	probeMemoryRedisFixture(t)
	probeMemoryResetObservations(t)
	now := common.GetTimestamp()
	instance := &model.SystemInstance{NodeName: "probe-memory-node", StartedAt: 1700000001, LastSeenAt: now}
	info := &SystemInstanceEgressInfo{RelayURL: "https://probe-memory.invalid", Ready: true, ProtocolVersion: NodeEgressProtocolVersion}
	latency := int64(12)
	recordNodeEgressProbe(instance, info, NodeEgressProbeObservation{Eligible: true, CheckedAt: &now, LatencyMs: &latency}, now)

	nodeEgressProbes.Lock()
	nodeEgressProbes.observations = map[nodeEgressProbeKey]NodeEgressProbeObservation{}
	nodeEgressProbes.Unlock()

	previousName := common.NodeName
	common.NodeName = "probe-memory-observer-b"
	t.Cleanup(func() { common.NodeName = previousName })
	shared := NodeEgressProbeState(instance, info, now)
	assert.True(t, shared.CheckedAt != nil && *shared.CheckedAt == now, "another instance must read the same recent result")
	if shared.LatencyMs != nil {
		assert.Equal(t, latency, *shared.LatencyMs)
	}
	// Forwarding eligibility comes from this node's own probe only.
	assert.False(t, nodeEgressProbeEligibleForRelay(instance, info, common.GetTimestamp()))
	nodeEgressProbes.Lock()
	nodeEgressProbes.observations[nodeEgressProbeIdentity(instance, info)] = NodeEgressProbeObservation{Eligible: true, State: NodeEgressProbeStateOnline, CheckedAt: &now}
	nodeEgressProbes.Unlock()
	assert.True(t, nodeEgressProbeEligibleForRelay(instance, info, common.GetTimestamp()))
}

// TestNodeEgressProbeMemoryFailureReasons keeps a timeout and an HTTP 502
// distinguishable: the list shows the category, not one catch-all "unhealthy".
func TestNodeEgressProbeMemoryFailureReasons(t *testing.T) {
	probeMemorySecret(t)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "upstream down", http.StatusBadGateway)
	}))
	t.Cleanup(server.Close)
	parsed, err := url.Parse(server.URL)
	require.NoError(t, err)
	now := common.GetTimestamp()
	target := &model.SystemInstance{NodeName: "probe-memory-node", StartedAt: 1700000001, LastSeenAt: now}
	previousLookup := nodeEgressInstanceLookup
	nodeEgressInstanceLookup = func(name string, _ int64) *model.SystemInstance {
		return &model.SystemInstance{NodeName: name, StartedAt: target.StartedAt, LastSeenAt: now}
	}
	t.Cleanup(func() { nodeEgressInstanceLookup = previousLookup })
	previousFactory := nodeEgressHTTPClientFactory
	nodeEgressHTTPClientFactory = func(_ string, _ string) (*http.Client, error) { return server.Client(), nil }
	t.Cleanup(func() { nodeEgressHTTPClientFactory = previousFactory })
	probeMemoryResetObservations(t)

	observation := ProbeNodeEgress(t.Context(), target, &SystemInstanceEgressInfo{RelayURL: "https://" + parsed.Host, Ready: true, ProtocolVersion: NodeEgressProtocolVersion})
	assert.Equal(t, "http_status", observation.FailureReason)
	assert.Equal(t, "502", observation.FailureDetail)

	timeoutClient := &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) { return nil, context.DeadlineExceeded }}}
	request := nodeEgressProbeRequest{Version: NodeEgressProtocolVersion, Action: "probe", Source: strings.Repeat("s", 20), SourceStartedAt: 1700000000,
		Target: target.NodeName, StartedAt: target.StartedAt, Origin: "https://probe-memory.invalid", Timestamp: now, Nonce: "probe-memory-nonce-0123456789"}
	request.MAC = request.signatureWithMode(false)
	ready, reason, _, err := probeNodeEgressWithMode(t.Context(), timeoutClient, request, false)
	assert.False(t, ready)
	assert.Error(t, err)
	assert.Equal(t, "timeout", reason, "a dial deadline is a timeout, not a generic failure")
}

// TestNodeEgressProbeMemoryKeepsExpiredRecordOnDisplay proves the list keeps
// showing the last result and its time instead of an empty row, while an expired
// record cannot authorize a relay.
func TestNodeEgressProbeMemoryKeepsExpiredRecordOnDisplay(t *testing.T) {
	probeMemoryResetObservations(t)
	now := common.GetTimestamp()
	instance := &model.SystemInstance{NodeName: "probe-memory-node", StartedAt: 1700000001, LastSeenAt: now}
	info := &SystemInstanceEgressInfo{RelayURL: "https://probe-memory.invalid", Ready: true, ProtocolVersion: NodeEgressProtocolVersion}
	checkedAt := now - int64(nodeEgressProbeMaxAge/time.Second) - 1
	recordNodeEgressProbe(instance, info, NodeEgressProbeObservation{Eligible: true, CheckedAt: &checkedAt}, checkedAt)

	observation := NodeEgressProbeState(instance, info, now)
	require.NotNil(t, observation.CheckedAt, "an expired result still shows when it was checked")
	assert.Equal(t, checkedAt, *observation.CheckedAt)
	assert.False(t, observation.Eligible)
	assert.Equal(t, NodeEgressProbeStateUnknown, observation.State)
	assert.Equal(t, "unknown", observation.Reason, "an expired probe record is unknown, not the instance heartbeat stale reason")
	assert.Empty(t, observation.FailureReason)
	assert.Empty(t, observation.FailureDetail)

	// An expired shared record keeps the same meaning on another observer.
	probeMemoryRedisFixture(t)
	recordNodeEgressProbe(instance, info, NodeEgressProbeObservation{Eligible: true, CheckedAt: &checkedAt}, checkedAt)
	nodeEgressProbes.Lock()
	nodeEgressProbes.observations = map[nodeEgressProbeKey]NodeEgressProbeObservation{}
	nodeEgressProbes.Unlock()
	shared := NodeEgressProbeState(instance, info, now)
	require.NotNil(t, shared.CheckedAt)
	assert.Equal(t, checkedAt, *shared.CheckedAt)
	assert.Equal(t, NodeEgressProbeStateUnknown, shared.State)
	assert.Equal(t, "unknown", shared.Reason)
	assert.False(t, shared.Eligible)
}

// TestNodeEgressProbeMemoryDomainTimeoutMatchesDomainPath proves a domain-mode
// probe waits 10 seconds, so a slow public relay is not reported as a failure.
func TestNodeEgressProbeMemoryDomainTimeoutMatchesDomainPath(t *testing.T) {
	probeMemorySecret(t)
	observed := make(chan time.Duration, 1)
	client := &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}}}
	request := nodeEgressProbeRequest{Version: NodeEgressProtocolVersion, Action: "probe", Source: strings.Repeat("s", 20), SourceStartedAt: 1700000000,
		Target: "probe-memory-node", StartedAt: 1700000001, Origin: "https://probe-memory.invalid", Timestamp: common.GetTimestamp(), Nonce: "probe-memory-nonce-0123456789"}
	request.MAC = request.signatureWithMode(true)
	started := time.Now()
	ready, reason, _, err := probeNodeEgressWithMode(t.Context(), client, request, true)
	observed <- time.Since(started)
	assert.False(t, ready)
	assert.Equal(t, "timeout", reason)
	assert.Error(t, err)
	select {
	case elapsed := <-observed:
		assert.GreaterOrEqual(t, elapsed, 8*time.Second, "a domain probe must wait about 10 seconds")
		assert.LessOrEqual(t, elapsed, 11*time.Second)
	case <-time.After(time.Second):
		t.Fatal("the probe never returned")
	}
}
