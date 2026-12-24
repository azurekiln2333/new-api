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

// TestProxyClusterViewReportsProgressAndReasons proves the cluster view carries
// each instance's pending phase, failure reason and unresponsive projection so
// the settings dialog reads progress without blocking on the start.
func TestProxyClusterViewReportsProgressAndReasons(t *testing.T) {
	t.Setenv("CRYPTO_SECRET", "synthetic-controller-cluster-secret-32bytes!!")
	prevNodeName := common.NodeName
	common.NodeName = "cluster-node-local"
	t.Cleanup(func() { common.NodeName = prevNodeName })
	setupAdminUserTest(t)
	prepareProxyEgressHandlerTest(t)
	require.NoError(t, model.DB.AutoMigrate(&model.Option{}, &model.Proxy{}, &model.ProxyNode{}, &model.ProxySubscription{}))
	now := common.GetTimestamp()
	_, err := model.UpdateProxyMihomoSettings(t.Context(), model.ProxyMihomoSettingsInput{
		ControllerURL: common.GetPointer(model.ProxyMihomoLocalController),
		Secret:        common.GetPointer("synthetic-controller-secret"),
		LocalSecret:   common.GetPointer("synthetic-local-listener-secret"),
		LocalEnabled:  common.GetPointer(true),
	})
	require.NoError(t, err)

	// Instance A is online and reported a phase; instance B is online, never
	// reported progress within 60 seconds; instance C is online and failed with a
	// bounded reason.
	phaseInfo, err := common.Marshal(service.SystemInstanceInfo{Mihomo: &service.SystemInstanceMihomoInfo{Status: "pending", Phase: "applying"}})
	require.NoError(t, err)
	staleInfo, err := common.Marshal(service.SystemInstanceInfo{Mihomo: &service.SystemInstanceMihomoInfo{Status: "pending", Phase: "waiting"}})
	require.NoError(t, err)
	failedInfo, err := common.Marshal(service.SystemInstanceInfo{Mihomo: &service.SystemInstanceMihomoInfo{Status: "failed", Reason: &service.LocalMihomoReason{Code: service.LocalMihomoReasonProcessExited, Exit: "3"}}})
	require.NoError(t, err)
	require.NoError(t, model.DB.Create(&model.SystemInstance{NodeName: "cluster-node-a", StartedAt: now, LastSeenAt: now, Info: string(phaseInfo)}).Error)
	require.NoError(t, model.DB.Create(&model.SystemInstance{NodeName: "cluster-node-b", StartedAt: now, LastSeenAt: now, Info: string(staleInfo)}).Error)
	require.NoError(t, model.DB.Create(&model.SystemInstance{NodeName: "cluster-node-c", StartedAt: now, LastSeenAt: now, Info: string(failedInfo)}).Error)
	// The stale report uses an old LastSeenAt, still within the online window.
	require.NoError(t, model.DB.Model(&model.SystemInstance{}).Where("node_name = ?", "cluster-node-b").Update("last_seen_at", now-61).Error)

	ctx := t.Context()
	view, err := buildProxyClusterView(ctx)
	require.NoError(t, err)
	require.True(t, view.LocalEnabled)
	statuses := map[string]proxyClusterNodeView{}
	for _, node := range view.Nodes {
		statuses[node.Name] = node
	}
	assert.Equal(t, "pending", statuses["cluster-node-a"].Status)
	assert.Equal(t, "applying", statuses["cluster-node-a"].Phase)
	assert.Equal(t, "unresponsive", statuses["cluster-node-b"].Status)
	assert.Equal(t, "failed", statuses["cluster-node-c"].Status)
	require.NotNil(t, statuses["cluster-node-c"].Reason)
	assert.Equal(t, service.LocalMihomoReasonProcessExited, statuses["cluster-node-c"].Reason.Code)
	assert.Equal(t, "3", statuses["cluster-node-c"].Reason.Exit)
}
