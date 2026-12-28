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
	// Wait for any background reconcile before the fixture restores model.DB.
	t.Cleanup(service.WaitLocalMihomoBackground)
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

	// 3. PUT /api/proxy/cluster/mihomo enables, disables and retries local mode
	// from the root browser session alone, without step-up proof, and audits.
	resp = adminUserRequest(http.MethodPut, "/api/proxy/cluster/mihomo", `{"enabled":true}`, "", identity, common.RoleRootUser, nil, SetProxyClusterMihomo)
	require.Equal(t, http.StatusOK, resp.Code, resp.Body.String())
	require.NoError(t, common.Unmarshal(decodeProxyEgressResponse(t, resp).Data, &cluster))
	assert.True(t, cluster.LocalEnabled)
	enabled, err := model.LocalMihomoEnabled(t.Context())
	require.NoError(t, err)
	assert.True(t, enabled)

	resp = adminUserRequest(http.MethodPut, "/api/proxy/cluster/mihomo", `{"enabled":false}`, "", identity, common.RoleRootUser, nil, SetProxyClusterMihomo)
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
	// Wait for any background reconcile before the fixture restores model.DB.
	t.Cleanup(service.WaitLocalMihomoBackground)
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
	assert.Equal(t, nodeRuntimeView{status: "unavailable"}, state.forNode(node))

	resp := adminUserRequest(http.MethodPut, "/api/proxy/cluster/mihomo", `{"enabled":true}`, "", identity, common.RoleRootUser, nil, SetProxyClusterMihomo)
	require.Equal(t, http.StatusOK, resp.Code, resp.Body.String())
	state = collectNodeRuntimeState(t.Context())
	assert.True(t, state.enabled)
	assert.Equal(t, "pending", state.forNode(node).status, "enabled engine without heartbeats is pending, not ready")

	now := common.GetTimestamp()
	readyInfo, err := common.Marshal(service.SystemInstanceInfo{Mihomo: &service.SystemInstanceMihomoInfo{Status: service.LocalMihomoStatusReady}})
	require.NoError(t, err)
	require.NoError(t, model.UpsertSystemInstance("cluster-node-remote", string(readyInfo), now-10, now))
	state = collectNodeRuntimeState(t.Context())
	assert.Equal(t, nodeRuntimeView{status: "ready", applied: 1, total: 1}, state.forNode(node), "the heartbeat alone drives readiness once the switch is on")

	// A lost machine serves no traffic, so it must not fail the nodes of the
	// instances that are up.
	require.NoError(t, model.UpsertSystemInstance("cluster-node-lost", string(readyInfo), now-1000, now-1000))
	assert.Equal(t, nodeRuntimeView{status: "ready", applied: 1, total: 1}, collectNodeRuntimeState(t.Context()).forNode(node))

	// A starting instance keeps the node waiting; a failed one names its reason.
	for _, tc := range []struct {
		report service.SystemInstanceMihomoInfo
		want   nodeRuntimeView
	}{
		{service.SystemInstanceMihomoInfo{Status: service.LocalMihomoStatusPending}, nodeRuntimeView{status: "pending", applied: 1, total: 2}},
		{service.SystemInstanceMihomoInfo{Status: service.LocalMihomoStatusFailed, Reason: &service.LocalMihomoReason{Code: service.LocalMihomoReasonPortInUse}},
			nodeRuntimeView{status: "failed", reason: service.LocalMihomoReasonPortInUse, applied: 1, total: 2}},
		{service.SystemInstanceMihomoInfo{Status: service.LocalMihomoStatusReady, Skipped: []service.LocalMihomoReason{{Code: service.LocalMihomoReasonNodeInvalid, Node: "node:1"}}},
			nodeRuntimeView{status: "failed", reason: service.LocalMihomoReasonNodeInvalid, applied: 1, total: 2}},
		{service.SystemInstanceMihomoInfo{Status: service.LocalMihomoStatusReady, Skipped: []service.LocalMihomoReason{{Code: service.LocalMihomoReasonNodeInvalid, Node: "node:2"}}},
			nodeRuntimeView{status: "ready", applied: 2, total: 2}},
	} {
		info, err := common.Marshal(service.SystemInstanceInfo{Mihomo: &tc.report})
		require.NoError(t, err)
		require.NoError(t, model.UpsertSystemInstance("cluster-node-peer", string(info), now-10, now))
		assert.Equal(t, tc.want, collectNodeRuntimeState(t.Context()).forNode(node))
	}
	require.NoError(t, model.DB.Where("node_name = ?", "cluster-node-peer").Delete(&model.SystemInstance{}).Error)

	// Another online instance reporting that its kernel never started must not
	// be counted as ready, even when one peer is ready.
	disabledInfo, err := common.Marshal(service.SystemInstanceInfo{Mihomo: &service.SystemInstanceMihomoInfo{Status: service.LocalMihomoStatusDisabled}})
	require.NoError(t, err)
	require.NoError(t, model.UpsertSystemInstance("cluster-node-idle", string(disabledInfo), now-10, now))
	state = collectNodeRuntimeState(t.Context())
	assert.Equal(t, nodeRuntimeView{status: "failed", applied: 1, total: 2}, state.forNode(node))

	// A stale heartbeat proves nothing even if the last reported status was ready.
	require.NoError(t, model.UpsertSystemInstance("cluster-node-remote", string(readyInfo), now-10, now-100))
	state = collectNodeRuntimeState(t.Context())
	assert.Equal(t, nodeRuntimeView{status: "failed", total: 1}, state.forNode(node), "a stale peer heartbeat is not readiness")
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
	// Wait for any background reconcile before the fixture restores model.DB.
	t.Cleanup(service.WaitLocalMihomoBackground)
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
	staleInfo, err := common.Marshal(service.SystemInstanceInfo{Mihomo: &service.SystemInstanceMihomoInfo{Status: "pending", Phase: "waiting", DeployStartedAt: now - 61}})
	require.NoError(t, err)
	failedInfo, err := common.Marshal(service.SystemInstanceInfo{Mihomo: &service.SystemInstanceMihomoInfo{Status: "failed", Reason: &service.LocalMihomoReason{Code: service.LocalMihomoReasonProcessExited, Exit: "3"}}})
	require.NoError(t, err)
	require.NoError(t, model.DB.Create(&model.SystemInstance{NodeName: "cluster-node-a", StartedAt: now, LastSeenAt: now, Info: string(phaseInfo)}).Error)
	require.NoError(t, model.DB.Create(&model.SystemInstance{NodeName: "cluster-node-b", StartedAt: now, LastSeenAt: now, Info: string(staleInfo)}).Error)
	require.NoError(t, model.DB.Create(&model.SystemInstance{NodeName: "cluster-node-c", StartedAt: now, LastSeenAt: now, Info: string(failedInfo)}).Error)

	// A fresh heartbeat with a stale deploy start must still be unresponsive:
	// the 60-second window is measured from the deployment phase, not LastSeenAt.
	require.NoError(t, model.DB.Model(&model.SystemInstance{}).Where("node_name = ?", "cluster-node-b").Update("last_seen_at", now).Error)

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

func TestProxyClusterViewReportsMasterLocalAndSkippedNodes(t *testing.T) {
	t.Setenv("CRYPTO_SECRET", "synthetic-controller-cluster-secret-32bytes!!")
	prevNodeName := common.NodeName
	common.NodeName = "cluster-node-local"
	t.Cleanup(func() { common.NodeName = prevNodeName })
	setupAdminUserTest(t)
	prepareProxyEgressHandlerTest(t)
	// Wait for any background reconcile before the fixture restores model.DB.
	t.Cleanup(service.WaitLocalMihomoBackground)
	require.NoError(t, model.DB.AutoMigrate(&model.Option{}, &model.Proxy{}, &model.ProxyNode{}, &model.ProxySubscription{}, &model.SystemInstance{}))
	require.NoError(t, model.DB.Where("node_name IN ?", []string{"cluster-node-a", "zzz-master", "gamma-skipped", "cluster-node-local"}).Delete(&model.SystemInstance{}).Error)
	now := common.GetTimestamp()
	_, err := model.UpdateProxyMihomoSettings(t.Context(), model.ProxyMihomoSettingsInput{
		ControllerURL: common.GetPointer(model.ProxyMihomoLocalController),
		Secret:        common.GetPointer("synthetic-controller-secret"),
		LocalSecret:   common.GetPointer("synthetic-local-listener-secret"),
		LocalEnabled:  common.GetPointer(true),
	})
	require.NoError(t, err)

	masterInfo, err := common.Marshal(service.SystemInstanceInfo{
		Role:   service.SystemInstanceRoleInfo{IsMaster: true},
		Mihomo: &service.SystemInstanceMihomoInfo{Status: "ready", Applied: 2},
	})
	require.NoError(t, err)
	// The non-local instance row carries both the master flag and skipped list.
	statusInfo, err := common.Marshal(service.SystemInstanceInfo{
		Mihomo: &service.SystemInstanceMihomoInfo{Status: "ready", Applied: 1,
			Skipped: []service.LocalMihomoReason{{Code: service.LocalMihomoReasonNodeInvalid, Node: "node:7", Port: 17891}}},
	})
	require.NoError(t, err)
	require.NoError(t, model.DB.Create(&model.SystemInstance{NodeName: "cluster-node-a", StartedAt: now, LastSeenAt: now, Info: string(statusInfo)}).Error)
	require.NoError(t, model.DB.Create(&model.SystemInstance{NodeName: "cluster-node-local", StartedAt: now, LastSeenAt: now, Info: string(statusInfo)}).Error)
	require.NoError(t, model.DB.Create(&model.SystemInstance{NodeName: "zzz-master", StartedAt: now, LastSeenAt: now, Info: string(masterInfo)}).Error)
	require.NoError(t, model.DB.Create(&model.SystemInstance{NodeName: "gamma-skipped", StartedAt: now, LastSeenAt: now, Info: string(statusInfo)}).Error)

	view, err := buildProxyClusterView(t.Context())
	require.NoError(t, err)
	statuses := map[string]proxyClusterNodeView{}
	for _, node := range view.Nodes {
		statuses[node.Name] = node
	}
	assert.True(t, statuses["zzz-master"].IsMaster)
	assert.False(t, statuses["cluster-node-local"].IsMaster)
	assert.True(t, statuses["cluster-node-local"].IsLocal)
	assert.False(t, statuses["zzz-master"].IsLocal)
	require.Len(t, statuses["gamma-skipped"].Skipped, 1)
	assert.Equal(t, service.LocalMihomoReasonNodeInvalid, statuses["gamma-skipped"].Skipped[0].Code)
	assert.Equal(t, "node:7", statuses["gamma-skipped"].Skipped[0].Node)
	assert.Equal(t, "zzz-master", view.Nodes[0].Name, "the master instance sorts first")
}
