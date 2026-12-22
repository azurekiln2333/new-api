package controller

import (
	"context"
	"fmt"
	"net/http"
	"testing"
	"time"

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
}

func prepareProxyEgressProbeFixture(t *testing.T) (service.AuthIdentity, string) {
	t.Helper()
	_, identity, _ := setupAdminUserTest(t)
	prepareProxyEgressHandlerTest(t)

	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	previousRDB, previousEnabled := common.RDB, common.RedisEnabled
	common.RDB, common.RedisEnabled = rdb, true
	service.ClearNodeEgressProbeMemoryForTest()
	t.Cleanup(func() {
		common.RDB, common.RedisEnabled = previousRDB, previousEnabled
		_ = rdb.Close()
	})

	localName := "egress-probe-local-node"
	previousName := common.NodeName
	common.NodeName = localName
	t.Cleanup(func() { common.NodeName = previousName })
	now := common.GetTimestamp()
	require.NoError(t, model.DB.Create(&model.SystemInstance{NodeName: localName, StartedAt: common.StartTime, LastSeenAt: now}).Error)
	endpoint, _, err := model.RegisterEgressEndpoint(t.Context(), model.EgressEndpointKindClusterNode, localName)
	require.NoError(t, err)
	require.NoError(t, service.PublishNodeEgressRuntimeSnapshot(context.Background()))
	return identity, fmt.Sprint(endpoint.Id)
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

// waitProxyEgressProbeState polls the real handler until the background round has
// recorded a state. It never sleeps a fixed amount.
func waitProxyEgressProbeState(t *testing.T, identity service.AuthIdentity, endpointID, want string) proxyEgressProbeItem {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for {
		item := getProxyEgressProbeItem(t, identity, endpointID)
		if item.ProbeState == want {
			return item
		}
		if time.Now().After(deadline) {
			t.Fatalf("probe state %q never reached %q (reason=%q failure=%q)", item.ProbeState, want, item.UnavailableReason, item.FailureReason)
		}
		time.Sleep(50 * time.Millisecond)
	}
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

// TestProxyEgressLocalProbeMemoryFromRealAPI reproduces the reported outage
// through the real endpoint: a single node without a relay URL or a node domain
// must read "online" after one background round, keep that answer across two
// GETs, keep it after the observing process loses its memory, and report the
// same answer from a manual test.
func TestProxyEgressLocalProbeMemoryFromRealAPI(t *testing.T) {
	identity, endpointID := prepareProxyEgressProbeFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	service.StartNodeEgressProbeRefresh(ctx)
	service.WaitForNodeEgressProbeIdleForTest()

	first := waitProxyEgressProbeState(t, identity, endpointID, service.NodeEgressProbeStateOnline)
	assert.True(t, first.Online, "a probed local node must read online")
	assert.True(t, first.Eligible)
	assert.True(t, first.InstanceOnline)
	assert.True(t, first.IsLocal)
	assert.Empty(t, first.UnavailableReason, "a reachable node must not report a reason")
	assert.Empty(t, first.FailureReason)
	require.NotNil(t, first.LastCheckedAt)
	require.NotNil(t, first.LastSuccessAt)
	assert.NotEmpty(t, first.ObservedBy)

	second := getProxyEgressProbeItem(t, identity, endpointID)
	assert.Equal(t, first, second, "two consecutive GETs must not change the result")

	manual := testProxyEgressEndpoint(t, identity, endpointID)
	cancel()
	service.WaitForNodeEgressProbeIdleForTest()
	assert.Equal(t, true, manual["eligible"], manual)
	assert.Equal(t, service.NodeEgressProbeStateOnline, manual["probe_state"])
	assert.Equal(t, true, manual["is_local"])
	assert.Equal(t, true, manual["instance_online"])
	assert.Equal(t, first.ProbeState, manual["probe_state"], "a manual test must agree with the list")
}

// TestProxyEgressLocalProbeSurvivesRestart proves the memory requirement: after
// the observing process is gone, a fresh instance still shows the last result and
// its time from the shared record, without granting itself forwarding
// eligibility from another observer's success.
func TestProxyEgressLocalProbeSurvivesRestart(t *testing.T) {
	identity, endpointID := prepareProxyEgressProbeFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	service.StartNodeEgressProbeRefresh(ctx)
	service.WaitForNodeEgressProbeIdleForTest()
	first := waitProxyEgressProbeState(t, identity, endpointID, service.NodeEgressProbeStateOnline)
	cancel()
	service.WaitForNodeEgressProbeIdleForTest()

	// The observing instance is gone: process memory is empty and the background
	// round no longer runs. The next read must come from the shared record.
	service.ClearNodeEgressProbeMemoryForTest()
	restarted := getProxyEgressProbeItem(t, identity, endpointID)
	require.Equal(t, first.ProbeState, restarted.ProbeState, "the last result must survive a restart")
	require.NotNil(t, restarted.LastCheckedAt)
	assert.Equal(t, *first.LastCheckedAt, *restarted.LastCheckedAt)
	assert.Equal(t, first.ObservedBy, restarted.ObservedBy)
}
