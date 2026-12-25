package controller

import (
	"context"
	"fmt"
	"net/http"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type proxyEgressProbeItem struct {
	ID                string `json:"id"`
	SourceKey         string `json:"source_key"`
	Online            bool   `json:"online"`
	Eligible          bool   `json:"eligible"`
	UnavailableReason string `json:"unavailable_reason"`
	LastCheckedAt     *int64 `json:"last_checked_at"`
	LastSuccessAt     *int64 `json:"last_success_at"`
	ProbeState        string `json:"probe_state"`
	FailureReason     string `json:"failure_reason"`
	FailureDetail     string `json:"failure_detail"`
	ObservedBy        string `json:"observed_by"`
	IsLocal           bool   `json:"is_local"`
	InstanceOnline    bool   `json:"instance_online"`
	HeartbeatAt       *int64 `json:"heartbeat_at"`
	IsMaster          bool   `json:"is_master"`
}

type proxyEgressProbeFixture struct {
	identity    service.AuthIdentity
	instance    *model.SystemInstance
	endpointID  string
	redisClient *redis.Client
}

func prepareProxyEgressProbeFixture(t *testing.T) proxyEgressProbeFixture {
	t.Helper()
	_, identity, _ := setupAdminUserTest(t)
	prepareProxyEgressHandlerTest(t)

	mr := miniredis.RunT(t)
	redisClient := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	previousRDB, previousEnabled := common.RDB, common.RedisEnabled
	common.RDB, common.RedisEnabled = nil, false
	service.ClearNodeEgressProbeMemoryForTest()
	t.Cleanup(func() {
		common.RDB, common.RedisEnabled = previousRDB, previousEnabled
		service.ClearNodeEgressProbeMemoryForTest()
		_ = redisClient.Close()
	})

	localName := "egress-probe-local-node"
	previousName := common.NodeName
	common.NodeName = localName
	t.Cleanup(func() { common.NodeName = previousName })
	now := common.GetTimestamp()
	instance := &model.SystemInstance{NodeName: localName, StartedAt: common.StartTime, LastSeenAt: now}
	require.NoError(t, model.DB.Create(instance).Error)
	// Other controller tests share this package's disposable database; clear
	// their registry rows so this fixture is a real single-instance deployment.
	require.NoError(t, model.DB.Where("node_name <> ?", localName).Delete(&model.SystemInstance{}).Error)
	endpoint, _, err := model.RegisterEgressEndpoint(t.Context(), model.EgressEndpointKindClusterNode, localName)
	require.NoError(t, err)
	require.NoError(t, service.PublishNodeEgressRuntimeSnapshot(context.Background()))
	return proxyEgressProbeFixture{identity: identity, instance: instance, endpointID: fmt.Sprint(endpoint.Id), redisClient: redisClient}
}

func getProxyEgressProbeItem(t *testing.T, identity service.AuthIdentity, endpointID string) proxyEgressProbeItem {
	t.Helper()
	response := adminUserRequest(http.MethodGet, "/api/proxy/egress/endpoints?p=1&page_size=20", "", "", identity, common.RoleRootUser, nil, GetEgressEndpoints)
	result := decodeProxyEgressResponse(t, response)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	require.True(t, result.Success, response.Body.String())
	var page struct {
		Items []proxyEgressProbeItem `json:"items"`
	}
	require.NoError(t, common.Unmarshal(result.Data, &page))
	for _, item := range page.Items {
		if item.ID == endpointID {
			return item
		}
	}
	t.Fatalf("endpoint %s not found in %s", endpointID, result.Data)
	return proxyEgressProbeItem{}
}

func testProxyEgressEndpoint(t *testing.T, identity service.AuthIdentity, endpointID string) map[string]any {
	t.Helper()
	response := adminUserRequest(http.MethodPost, "/api/proxy/egress/endpoints/"+endpointID+"/test", "", "",
		identity, common.RoleRootUser, gin.Params{{Key: "id", Value: endpointID}}, TestEgressEndpoint)
	result := decodeProxyEgressResponse(t, response)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	require.True(t, result.Success, response.Body.String())
	var data map[string]any
	require.NoError(t, common.Unmarshal(result.Data, &data))
	return data
}

// assertProxyEgressManualMatchesList runs a manual test and then reads the list
// again: the manual probe records its own result, so the list must agree with
// what the administrator was just told.
func assertProxyEgressManualMatchesList(t *testing.T, identity service.AuthIdentity, endpointID string) proxyEgressProbeItem {
	t.Helper()
	manual := testProxyEgressEndpoint(t, identity, endpointID)
	listed := getProxyEgressProbeItem(t, identity, endpointID)
	assert.Equal(t, manual["probe_state"], listed.ProbeState, "list must show the probe_state the manual test reported")
	assert.Equal(t, manual["failure_reason"], listed.FailureReason, "list must show the failure_reason the manual test reported")
	assert.Equal(t, manual["unavailable_reason"], listed.UnavailableReason, "list must show the unavailable_reason the manual test reported")
	assert.Equal(t, manual["is_local"], listed.IsLocal)
	assert.Equal(t, manual["instance_online"], listed.InstanceOnline)
	assert.Equal(t, manual["eligible"], listed.Eligible)
	return listed
}

// TestProxyEgressEndpointExposesHeartbeatAndMasterRole proves the directory
// carries the instance heartbeat timestamp and master role for every node, so
// the console shows the heartbeat time when no probe ran yet and marks the
// master node without a second request.
func TestProxyEgressEndpointExposesHeartbeatAndMasterRole(t *testing.T) {
	_, identity, _ := setupAdminUserTest(t)
	prepareProxyEgressHandlerTest(t)
	now := common.GetTimestamp()

	master := &model.SystemInstance{
		NodeName:   "egress-meta-master",
		Info:       `{"role":{"is_master":true}}`,
		StartedAt:  common.StartTime,
		LastSeenAt: now - 5,
	}
	require.NoError(t, model.DB.Create(master).Error)
	require.NoError(t, model.DB.Model(master).Update("last_seen_at", master.LastSeenAt).Error)
	worker := &model.SystemInstance{
		NodeName:   "egress-meta-worker",
		Info:       `{"role":{"is_master":false}}`,
		StartedAt:  common.StartTime,
		LastSeenAt: now - 12,
	}
	require.NoError(t, model.DB.Create(worker).Error)
	require.NoError(t, model.DB.Model(worker).Update("last_seen_at", worker.LastSeenAt).Error)
	for _, name := range []string{master.NodeName, worker.NodeName} {
		_, _, err := model.RegisterEgressEndpoint(t.Context(), model.EgressEndpointKindClusterNode, name)
		require.NoError(t, err)
	}

	page := getProxyEgressProbeItemPage(t, identity, 1, 20)
	byKey := make(map[string]proxyEgressProbeItem, len(page))
	for _, item := range page {
		byKey[item.SourceKey] = item
	}
	require.Contains(t, byKey, master.NodeName)
	require.Contains(t, byKey, worker.NodeName)
	require.NotNil(t, byKey[master.NodeName].HeartbeatAt)
	assert.Equal(t, master.LastSeenAt, *byKey[master.NodeName].HeartbeatAt)
	assert.True(t, byKey[master.NodeName].IsMaster, "master role comes from the instance info")
	assert.True(t, byKey[master.NodeName].InstanceOnline)
	require.NotNil(t, byKey[worker.NodeName].HeartbeatAt)
	assert.Equal(t, worker.LastSeenAt, *byKey[worker.NodeName].HeartbeatAt)
	assert.False(t, byKey[worker.NodeName].IsMaster)
	assert.True(t, byKey[worker.NodeName].InstanceOnline)
}

// TestProxyEgressLocalProbeMemoryFromRealAPI reproduces the reported outage
// through the real endpoint: a single node without a relay URL or a node domain
// must read "online" after one background round, keep that answer across two
// GETs, keep it after the observing process loses its memory, and report the
// same answer from a manual test.
func TestProxyEgressLocalProbeMemoryFromRealAPI(t *testing.T) {
	fixture := prepareProxyEgressProbeFixture(t)
	// Before the first Redis-backed round, no shared record exists yet: a
	// single node without Redis must still report online.
	service.ClearNodeEgressProbeMemoryForTest()
	require.Positive(t, service.RunNodeEgressProbeRoundForTest(), "the local node must be probed by the background round")

	first := getProxyEgressProbeItem(t, fixture.identity, fixture.endpointID)
	assert.Equal(t, service.NodeEgressProbeStateOnline, first.ProbeState)
	assert.True(t, first.Online)
	assert.True(t, first.Eligible)
	assert.True(t, first.InstanceOnline)
	assert.True(t, first.IsLocal)
	assert.Empty(t, first.UnavailableReason, "a reachable node must not report a reason")
	assert.Empty(t, first.FailureReason)
	require.NotNil(t, first.LastCheckedAt)
	require.NotNil(t, first.LastSuccessAt)
	assert.NotEmpty(t, first.ObservedBy)

	second := getProxyEgressProbeItem(t, fixture.identity, fixture.endpointID)
	assert.Equal(t, first, second, "two consecutive GETs must not change the result")

	// Simulate a restart: clear only the process memory, keep the shared record.
	// Redis is enabled only now, after the no-Redis online observation.
	common.RDB, common.RedisEnabled = fixture.redisClient, true
	require.Positive(t, service.RunNodeEgressProbeRoundForTest())
	service.ClearNodeEgressProbeMemoryForTest()
	restarted := getProxyEgressProbeItem(t, fixture.identity, fixture.endpointID)
	assert.Equal(t, first.ProbeState, restarted.ProbeState, "the last result must survive a restart")
	assert.Equal(t, *first.LastCheckedAt, *restarted.LastCheckedAt)
	assert.Equal(t, first.ObservedBy, restarted.ObservedBy)
	assertProxyEgressManualMatchesList(t, fixture.identity, fixture.endpointID)
}

// TestProxyEgressLocalProbeMemoryMultiInstanceNoRedis proves the other half of
// A: with a second live instance and no Redis, the local self check cannot
// answer for the cluster, so both the background round and the manual test
// report failed / redis instead of online.
func TestProxyEgressLocalProbeMemoryMultiInstanceNoRedis(t *testing.T) {
	fixture := prepareProxyEgressProbeFixture(t)
	now := common.GetTimestamp()
	require.NoError(t, model.DB.Create(&model.SystemInstance{NodeName: "egress-probe-peer-node", StartedAt: common.StartTime, LastSeenAt: now}).Error)
	require.Positive(t, service.RunNodeEgressProbeRoundForTest())

	listed := getProxyEgressProbeItem(t, fixture.identity, fixture.endpointID)
	assert.Equal(t, service.NodeEgressProbeStateFailed, listed.ProbeState)
	assert.Equal(t, "redis", listed.FailureReason)
	assert.False(t, listed.Eligible)
	assertProxyEgressManualMatchesList(t, fixture.identity, fixture.endpointID)
}

// TestProxyEgressRemoteWithoutRelayAddressKeepsMissingRelayUrl proves a remote
// node with neither a domain nor a relay URL reports missing_relay_url in both
// the manual test and the reason, while the list keeps its unknown state
// instead of recording a failed observation.
func TestProxyEgressRemoteWithoutRelayAddressKeepsMissingRelayUrl(t *testing.T) {
	_, identity, _ := setupAdminUserTest(t)
	prepareProxyEgressHandlerTest(t)
	previousRDB, previousEnabled := common.RDB, common.RedisEnabled
	common.RDB, common.RedisEnabled = nil, false
	service.ClearNodeEgressProbeMemoryForTest()
	t.Cleanup(func() {
		common.RDB, common.RedisEnabled = previousRDB, previousEnabled
		service.ClearNodeEgressProbeMemoryForTest()
	})

	now := common.GetTimestamp()
	remoteName := "egress-probe-no-address"
	remote := &model.SystemInstance{NodeName: remoteName, StartedAt: 1700000001, LastSeenAt: now}
	require.NoError(t, model.DB.Create(remote).Error)
	endpoint, _, err := model.RegisterEgressEndpoint(t.Context(), model.EgressEndpointKindClusterNode, remoteName)
	require.NoError(t, err)
	endpointID := fmt.Sprint(endpoint.Id)

	manual := testProxyEgressEndpoint(t, identity, endpointID)
	assert.Equal(t, false, manual["eligible"])
	assert.Equal(t, "missing_relay_url", manual["unavailable_reason"])
	assert.Equal(t, "missing_relay_url", manual["failure_reason"])
	assert.Equal(t, "unknown", manual["probe_state"])
	assert.Nil(t, manual["last_checked_at"])

	listed := getProxyEgressProbeItem(t, identity, endpointID)
	assert.Equal(t, service.NodeEgressProbeStateUnknown, listed.ProbeState)
	assert.Empty(t, listed.FailureReason)
	assert.Nil(t, listed.LastCheckedAt)
}

// TestProxyEgressProbeStatesVisibleInList proves the list no longer overwrites
// a recorded failed or syncing observation with unknown. The manual test returns
// this round's real result, so it agrees on a single failure and on recovery;
// the list carries the threshold-filtered state.
func TestProxyEgressProbeStatesVisibleInList(t *testing.T) {
	fixture := prepareProxyEgressProbeFixture(t)
	info := &service.SystemInstanceEgressInfo{}
	now := common.GetTimestamp()

	for _, tc := range []struct {
		name         string
		observations []service.NodeEgressProbeObservation
		wantState    string
		wantReason   string
		wantUnavail  string
		wantEligible bool
		wantDetail   string
	}{
		{
			name:         "failed after three consecutive failures",
			observations: []service.NodeEgressProbeObservation{{Eligible: true}, {Reason: "timeout", FailureReason: "timeout"}, {Reason: "timeout", FailureReason: "timeout"}, {Reason: "http_status", FailureDetail: "502", FailureReason: "http_status"}},
			wantState:    service.NodeEgressProbeStateFailed,
			wantReason:   "http_status",
			wantUnavail:  "unhealthy",
			wantDetail:   "502",
		},
		{
			name:         "syncing while configuration propagates",
			observations: []service.NodeEgressProbeObservation{{Reason: "syncing", FailureReason: "syncing"}},
			wantState:    service.NodeEgressProbeStateSyncing,
			wantReason:   "syncing",
			wantUnavail:  "unhealthy",
		},
		{
			name:         "local redis failure",
			observations: []service.NodeEgressProbeObservation{{Reason: "redis", FailureReason: "redis"}},
			wantState:    service.NodeEgressProbeStateFailed,
			wantReason:   "redis",
			wantUnavail:  "unhealthy",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			service.ClearNodeEgressProbeMemoryForTest()
			for i, obs := range tc.observations {
				at := now + int64(i)
				obs.CheckedAt = &at
				service.RecordNodeEgressProbeForTest(fixture.instance, info, obs)
			}
			listed := getProxyEgressProbeItem(t, fixture.identity, fixture.endpointID)
			assert.Equal(t, tc.wantState, listed.ProbeState)
			assert.Equal(t, tc.wantReason, listed.FailureReason)
			assert.Equal(t, tc.wantDetail, listed.FailureDetail)
			assert.Equal(t, tc.wantUnavail, listed.UnavailableReason)
			assert.Equal(t, tc.wantEligible, listed.Eligible)
		})
	}

	// A single failed probe round reports the real result in both the list and
	// the manual test, with the same probe_state and failure_reason.
	service.ClearNodeEgressProbeMemoryForTest()
	at := now
	service.RecordNodeEgressProbeForTest(fixture.instance, info, service.NodeEgressProbeObservation{
		Reason: "http_status", FailureReason: "http_status", FailureDetail: "502", CheckedAt: &at,
	})
	single := getProxyEgressProbeItem(t, fixture.identity, fixture.endpointID)
	assert.Equal(t, service.NodeEgressProbeStateFailed, single.ProbeState)
	assert.Equal(t, "http_status", single.FailureReason)
	assertProxyEgressManualMatchesList(t, fixture.identity, fixture.endpointID)
}

// TestProxyEgressEndpointOrderMatchesInstancesAcrossPages proves sorting happens
// before pagination: a later-created instance that is newer by last_seen_at
// leads the directory, and non-instance exits stay at the end across pages.
func TestProxyEgressEndpointOrderMatchesInstancesAcrossPages(t *testing.T) {
	_, identity, _ := setupAdminUserTest(t)
	prepareProxyEgressHandlerTest(t)
	now := common.GetTimestamp()
	previousName := common.NodeName
	common.NodeName = "egress-order-local"
	t.Cleanup(func() { common.NodeName = previousName })

	// Endpoint ID order is node-old, node-new, local, proxy-7. Heartbeat order
	// is local (newest), node-new, node-old: sorting by instances must put local
	// first on page 1 and proxy-7 last on page 3, with instance order preserved
	// across pages rather than endpoint ID order.
	oldNode := &model.SystemInstance{NodeName: "egress-order-old", StartedAt: 1700000001, LastSeenAt: now - 30}
	newNode := &model.SystemInstance{NodeName: "egress-order-new", StartedAt: 1700000002, LastSeenAt: now - 10}
	localNode := &model.SystemInstance{NodeName: "egress-order-local", StartedAt: common.StartTime, LastSeenAt: now}
	for _, instance := range []*model.SystemInstance{oldNode, newNode, localNode} {
		require.NoError(t, model.DB.Create(instance).Error)
		require.NoError(t, model.DB.Model(instance).Update("last_seen_at", instance.LastSeenAt).Error)
	}
	_, _, err := model.RegisterEgressEndpoint(t.Context(), model.EgressEndpointKindClusterNode, oldNode.NodeName)
	require.NoError(t, err)
	_, _, err = model.RegisterEgressEndpoint(t.Context(), model.EgressEndpointKindClusterNode, newNode.NodeName)
	require.NoError(t, err)
	_, _, err = model.RegisterEgressEndpoint(t.Context(), model.EgressEndpointKindClusterNode, localNode.NodeName)
	require.NoError(t, err)
	_, _, err = model.RegisterEgressEndpoint(t.Context(), model.EgressEndpointKindProxy, "7")
	require.NoError(t, err)

	pageOne := getProxyEgressProbeItemPage(t, identity, 1, 2)
	pageTwo := getProxyEgressProbeItemPage(t, identity, 2, 2)
	pageThree := getProxyEgressProbeItemPage(t, identity, 3, 2)
	require.Len(t, pageOne, 2)
	require.Len(t, pageTwo, 2)
	ordered := append(append(append([]proxyEgressProbeItem{}, pageOne...), pageTwo...), pageThree...)
	index := make(map[string]int, len(ordered))
	for i, item := range ordered {
		index[item.SourceKey] = i
	}
	require.Contains(t, index, newNode.NodeName)
	require.Contains(t, index, localNode.NodeName)
	require.Contains(t, index, oldNode.NodeName)
	require.Contains(t, index, "7")
	assert.Less(t, index[oldNode.NodeName], index[newNode.NodeName], "newest heartbeat leads the directory")
	assert.Less(t, index[newNode.NodeName], index[localNode.NodeName])
	assert.Less(t, index[localNode.NodeName], index["7"], "non-instance exits follow every instance across pages")
	assert.Equal(t, 2, len(pageOne), "pagination still slices the sorted directory")
}

func getProxyEgressProbeItemPage(t *testing.T, identity service.AuthIdentity, page, size int) []proxyEgressProbeItem {
	t.Helper()
	path := fmt.Sprintf("/api/proxy/egress/endpoints?p=%d&page_size=%d", page, size)
	response := adminUserRequest(http.MethodGet, path, "", "", identity, common.RoleRootUser, nil, GetEgressEndpoints)
	result := decodeProxyEgressResponse(t, response)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	require.True(t, result.Success, response.Body.String())
	var data struct {
		Items []proxyEgressProbeItem `json:"items"`
	}
	require.NoError(t, common.Unmarshal(result.Data, &data))
	return data.Items
}
