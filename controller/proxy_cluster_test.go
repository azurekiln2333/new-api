package controller

import (
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestProxyClusterDomainAndLocalMihomoEndpoints(t *testing.T) {
	t.Setenv("CRYPTO_SECRET", "synthetic-controller-cluster-secret-32bytes!!")
	prevNodeName := common.NodeName
	common.NodeName = "cluster-node-a"
	t.Cleanup(func() { common.NodeName = prevNodeName })
	_, identity, _ := setupAdminUserTest(t)
	prepareProxyEgressHandlerTest(t)
	require.NoError(t, model.DB.AutoMigrate(&model.Option{}, &model.Proxy{}, &model.ProxyNode{}, &model.ProxySubscription{}))

	prevStart := common.StartTime
	common.StartTime = time.Now().Unix() - 5
	t.Cleanup(func() { common.StartTime = prevStart })

	endpoint, _, err := model.RegisterEgressEndpoint(t.Context(), model.EgressEndpointKindClusterNode, "cluster-node-a")
	require.NoError(t, err)
	now := common.GetTimestamp()
	infoBytes, err := common.Marshal(service.SystemInstanceInfo{})
	require.NoError(t, err)
	require.NoError(t, model.DB.Save(&model.SystemInstance{NodeName: "cluster-node-a", StartedAt: common.StartTime, LastSeenAt: now, Info: string(infoBytes)}).Error)

	// 1. Bare domain save via PUT /api/proxy/egress/endpoints/:id/domain from the
	// root browser session alone, without a proof.
	idStr := fmt.Sprint(endpoint.Id)
	resp := adminUserRequest(http.MethodPut, "/api/proxy/egress/endpoints/"+idStr+"/domain",
		`{"domain":"hk.example.com"}`, "", identity, common.RoleRootUser, proxyEgressGroupParams(idStr), UpdateEgressEndpointDomain)
	require.Equal(t, http.StatusOK, resp.Code, resp.Body.String())
	res := decodeProxyEgressResponse(t, resp)
	require.True(t, res.Success)
	assert.Contains(t, string(res.Data), `"hk.example.com"`)
	assert.Equal(t, "https://hk.example.com", service.NodeRelayDomain("cluster-node-a"))

	// Plain HTTP domain must be rejected.
	resp = adminUserRequest(http.MethodPut, "/api/proxy/egress/endpoints/"+idStr+"/domain",
		`{"domain":"http://hk.example.com"}`, "", identity, common.RoleRootUser, proxyEgressGroupParams(idStr), UpdateEgressEndpointDomain)
	assert.Equal(t, http.StatusBadRequest, resp.Code, resp.Body.String())

	// Non-cluster_node endpoint must be rejected.
	proxyEndpoint, _, err := model.RegisterEgressEndpoint(t.Context(), model.EgressEndpointKindProxy, "42")
	require.NoError(t, err)
	proxyEpID := fmt.Sprint(proxyEndpoint.Id)
	resp = adminUserRequest(http.MethodPut, "/api/proxy/egress/endpoints/"+proxyEpID+"/domain",
		`{"domain":"hk.example.com"}`, "", identity, common.RoleRootUser, proxyEgressGroupParams(proxyEpID), UpdateEgressEndpointDomain)
	assert.Equal(t, http.StatusBadRequest, resp.Code, resp.Body.String())

	// 2. GET /api/proxy/cluster reports local_enabled=false and the configured node domain.
	resp = adminUserRequest(http.MethodGet, "/api/proxy/cluster", "", "", identity, common.RoleRootUser, nil, GetProxyCluster)
	require.Equal(t, http.StatusOK, resp.Code, resp.Body.String())
	var cluster struct {
		LocalEnabled bool `json:"local_enabled"`
		Nodes        []struct {
			Name    string `json:"name"`
			Domain  string `json:"domain"`
			Online  bool   `json:"online"`
			Status  string `json:"status"`
			Applied int    `json:"applied"`
		} `json:"nodes"`
	}
	require.NoError(t, common.Unmarshal(decodeProxyEgressResponse(t, resp).Data, &cluster))
	assert.False(t, cluster.LocalEnabled)
	require.Len(t, cluster.Nodes, 1)
	assert.Equal(t, "cluster-node-a", cluster.Nodes[0].Name)
	assert.Equal(t, "hk.example.com", cluster.Nodes[0].Domain)
	assert.True(t, cluster.Nodes[0].Online)
	assert.Equal(t, "disabled", cluster.Nodes[0].Status)

	// 3. PUT /api/proxy/cluster/mihomo enables and disables local mode with proof & audit.
	enableProof := proxyEgressProof(t, identity, "mihomo_deploy", []int{})
	resp = adminUserRequest(http.MethodPut, "/api/proxy/cluster/mihomo", `{"enabled":true}`, enableProof, identity, common.RoleRootUser, nil, SetProxyClusterMihomo)
	require.Equal(t, http.StatusOK, resp.Code, resp.Body.String())
	require.NoError(t, common.Unmarshal(decodeProxyEgressResponse(t, resp).Data, &cluster))
	assert.True(t, cluster.LocalEnabled)
	enabled, err := model.LocalMihomoEnabled(t.Context())
	require.NoError(t, err)
	assert.True(t, enabled)

	disableProof := proxyEgressProof(t, identity, "mihomo_deploy", []int{})
	resp = adminUserRequest(http.MethodPut, "/api/proxy/cluster/mihomo", `{"enabled":false}`, disableProof, identity, common.RoleRootUser, nil, SetProxyClusterMihomo)
	require.Equal(t, http.StatusOK, resp.Code, resp.Body.String())
	require.NoError(t, common.Unmarshal(decodeProxyEgressResponse(t, resp).Data, &cluster))
	assert.False(t, cluster.LocalEnabled)
	assert.Equal(t, "disabled", cluster.Nodes[0].Status)
}

// With the cluster switch off, a populated controller URL must not make the
// runtime look enabled; the instance heartbeat alone drives readiness once the
// switch is on.
func TestManagedProxyNodeRuntimeRequiresClusterEngineAndInstanceHeartbeat(t *testing.T) {
	t.Setenv("CRYPTO_SECRET", "synthetic-controller-cluster-secret-32bytes!!")
	prevNodeName := common.NodeName
	common.NodeName = "runtime-node-a"
	t.Cleanup(func() { common.NodeName = prevNodeName })
	_, identity, _ := setupAdminUserTest(t)
	prepareProxyEgressHandlerTest(t)
	require.NoError(t, model.DB.AutoMigrate(&model.Option{}, &model.Proxy{}, &model.ProxyNode{}, &model.ProxySubscription{}))
	require.NoError(t, model.DB.Where("node_name <> ''").Delete(&model.SystemInstance{}).Error)
	prevStart := common.StartTime
	common.StartTime = time.Now().Unix() - 5
	t.Cleanup(func() { common.StartTime = prevStart })
	_, err := model.UpdateProxyMihomoSettings(t.Context(), model.ProxyMihomoSettingsInput{
		ControllerURL: common.GetPointer("https://controller.example.invalid"),
		Secret:        common.GetPointer("synthetic-controller-secret"),
	})
	require.NoError(t, err)
	enabled, err := model.LocalMihomoEnabled(t.Context())
	require.NoError(t, err)
	assert.False(t, enabled, "the settings write leaves the cluster switch off")
	state := collectNodeRuntimeState(t.Context())
	assert.False(t, state.enabled, "a controller URL without the local switch is not a running engine")
	node := &model.ProxyNode{Id: 1, Enabled: true, Supported: true}
	status, applied, total := state.forNode(node)
	assert.Equal(t, "unavailable", status)
	assert.Zero(t, applied)
	assert.Zero(t, total)

	enableProof := proxyEgressProof(t, identity, "mihomo_deploy", []int{})
	resp := adminUserRequest(http.MethodPut, "/api/proxy/cluster/mihomo", `{"enabled":true}`, enableProof, identity, common.RoleRootUser, nil, SetProxyClusterMihomo)
	require.Equal(t, http.StatusOK, resp.Code, resp.Body.String())
	state = collectNodeRuntimeState(t.Context())
	assert.True(t, state.enabled)
	status, _, _ = state.forNode(node)
	assert.Equal(t, "pending", status, "enabled engine without heartbeats is pending, not ready")

	now := common.GetTimestamp()
	readyInfo, err := common.Marshal(service.SystemInstanceInfo{Mihomo: &service.SystemInstanceMihomoInfo{Status: service.LocalMihomoStatusReady}})
	require.NoError(t, err)
	require.NoError(t, model.UpsertSystemInstance("cluster-node-remote", string(readyInfo), now-10, now))
	state = collectNodeRuntimeState(t.Context())
	status, applied, total = state.forNode(node)
	assert.Equal(t, "ready", status, "the heartbeat alone drives readiness once the switch is on")
	assert.Equal(t, 1, applied)
	assert.Equal(t, 1, total)

	// Another online instance reporting that its kernel never started must not
	// be counted as ready, even when one peer is ready.
	disabledInfo, err := common.Marshal(service.SystemInstanceInfo{Mihomo: &service.SystemInstanceMihomoInfo{Status: service.LocalMihomoStatusDisabled}})
	require.NoError(t, err)
	require.NoError(t, model.UpsertSystemInstance("runtime-node-a", string(disabledInfo), now-10, now))
	state = collectNodeRuntimeState(t.Context())
	status, applied, total = state.forNode(node)
	assert.Equal(t, "failed", status)
	assert.Equal(t, 1, applied)
	assert.Equal(t, 2, total)

	// A stale heartbeat fails the runtime even if the last reported status was ready.
	require.NoError(t, model.UpsertSystemInstance("cluster-node-remote", string(readyInfo), now-10, now-100))
	state = collectNodeRuntimeState(t.Context())
	status, _, _ = state.forNode(node)
	assert.Equal(t, "failed", status, "a stale peer heartbeat fails the runtime")
}
