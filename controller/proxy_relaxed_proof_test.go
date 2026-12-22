package controller

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestProxyRelaxedProofActionsRequireBrowserSessionButNoProof verifies that
// low-risk proxy actions are authorized by the root dashboard session alone,
// while ordinary admins and PAT-authenticated callers remain rejected and
// durable audit events are still written.
func TestProxyRelaxedProofActionsRequireBrowserSessionButNoProof(t *testing.T) {
	t.Setenv("CRYPTO_SECRET", "synthetic-controller-relaxed-secret-32bytes!")
	_, identity, _ := setupAdminUserTest(t)
	prepareProxyEgressHandlerTest(t)
	require.NoError(t, model.DB.AutoMigrate(&model.Option{}, &model.Proxy{}, &model.ProxyNode{}, &model.ProxySubscription{}))

	// Root browser session without X-Security-Proof succeeds on every relaxed action.
	name, protocol, host, port := "relaxed-proof-proxy", "http", "127.0.0.1", 8080
	proxy, err := model.CreateProxy(t.Context(), model.ProxyInput{
		Name: &name, Protocol: &protocol, Host: &host, Port: &port,
	})
	require.NoError(t, err)
	proxyID := fmt.Sprint(proxy.Id)
	response := adminUserRequest(http.MethodPost, "/api/proxy/"+proxyID+"/test", "{}", "", identity, common.RoleRootUser, proxyEgressGroupParams(proxyID), TestManagedProxy)
	assert.Equal(t, http.StatusBadGateway, response.Code, "the probe runs without a proof and reports its real failure")

	endpoint, _, err := model.RegisterEgressEndpoint(t.Context(), model.EgressEndpointKindClusterNode, "relaxed-proof-node")
	require.NoError(t, err)
	endpointID := fmt.Sprint(endpoint.Id)
	response = adminUserRequest(http.MethodPut, "/api/proxy/egress/endpoints/"+endpointID+"/domain",
		`{"domain":"hk.example.com"}`, "", identity, common.RoleRootUser, proxyEgressGroupParams(endpointID), UpdateEgressEndpointDomain)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	assert.Contains(t, string(decodeProxyEgressResponse(t, response).Data), `"hk.example.com"`)

	response = adminUserRequest(http.MethodPost, "/api/proxy/egress/endpoints/"+endpointID+"/test", "", "", identity, common.RoleRootUser, proxyEgressGroupParams(endpointID), TestEgressEndpoint)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())

	response = adminUserRequest(http.MethodPost, "/api/proxy/egress/groups", `{"name":"Relaxed","enabled":true}`, "", identity, common.RoleRootUser, nil, CreateEgressGroup)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	var group proxyEgressGroupView
	require.NoError(t, common.Unmarshal(decodeProxyEgressResponse(t, response).Data, &group))
	groupID := mustProxyEgressID(t, group.ID)

	response = adminUserRequest(http.MethodPut, "/api/proxy/egress/groups/"+group.ID,
		`{"expected_revision":1,"description":"relaxed"}`, "", identity, common.RoleRootUser, proxyEgressGroupParams(group.ID), UpdateEgressGroup)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())

	response = adminUserRequest(http.MethodPost, "/api/proxy/mihomo/sync", "{}", "", identity, common.RoleRootUser, nil, SyncManagedMihomo)
	assert.NotEqual(t, http.StatusForbidden, response.Code, "mihomo sync runs without a proof")

	var auditCount int64
	require.NoError(t, model.DB.Model(&model.AuditEventOutbox{}).Where("action = ?", "proxy.egress_group_create").Count(&auditCount).Error)
	assert.Positive(t, auditCount, "audit events remain durable without a proof")

	// Ordinary administrator and missing browser session are still forbidden.
	for _, test := range []struct {
		name    string
		role    int
		call    func(string, service.AuthIdentity, int) *httptest.ResponseRecorder
	}{
		{
			name: "admin creates an egress group", role: common.RoleAdminUser,
			call: func(_ string, id service.AuthIdentity, role int) *httptest.ResponseRecorder {
				return adminUserRequest(http.MethodPost, "/api/proxy/egress/groups", `{"name":"Admin-Nope"}`, "", id, role, nil, CreateEgressGroup)
			},
		},
		{
			name: "admin saves a domain", role: common.RoleAdminUser,
			call: func(epID string, id service.AuthIdentity, role int) *httptest.ResponseRecorder {
				return adminUserRequest(http.MethodPut, "/api/proxy/egress/endpoints/"+epID+"/domain", `{"domain":"admin.example.com"}`, "", id, role, proxyEgressGroupParams(epID), UpdateEgressEndpointDomain)
			},
		},
		{
			name: "PAT saves a domain", role: common.RoleRootUser,
			call: func(epID string, _ service.AuthIdentity, role int) *httptest.ResponseRecorder {
				patIdentity := service.AuthIdentity{UserID: identity.UserID, UserAuthVersion: identity.UserAuthVersion, SessionVersion: identity.SessionVersion}
				return adminUserRequest(http.MethodPut, "/api/proxy/egress/endpoints/"+epID+"/domain", `{"domain":"pat.example.com"}`, "", patIdentity, role, proxyEgressGroupParams(epID), UpdateEgressEndpointDomain)
			},
		},
		{
			name: "PAT updates an egress group", role: common.RoleRootUser,
			call: func(_ string, _ service.AuthIdentity, role int) *httptest.ResponseRecorder {
				patIdentity := service.AuthIdentity{UserID: identity.UserID, UserAuthVersion: identity.UserAuthVersion, SessionVersion: identity.SessionVersion}
				return adminUserRequest(http.MethodPut, "/api/proxy/egress/groups/"+group.ID, `{"expected_revision":2,"description":"pat"}`, "", patIdentity, role, proxyEgressGroupParams(group.ID), UpdateEgressGroup)
			},
		},
		{
			name: "PAT runs an egress endpoint test", role: common.RoleRootUser,
			call: func(epID string, _ service.AuthIdentity, role int) *httptest.ResponseRecorder {
				patIdentity := service.AuthIdentity{UserID: identity.UserID, UserAuthVersion: identity.UserAuthVersion, SessionVersion: identity.SessionVersion}
				return adminUserRequest(http.MethodPost, "/api/proxy/egress/endpoints/"+epID+"/test", "", "", patIdentity, role, proxyEgressGroupParams(epID), TestEgressEndpoint)
			},
		},
		{
			name: "PAT runs mihomo sync", role: common.RoleRootUser,
			call: func(_ string, _ service.AuthIdentity, role int) *httptest.ResponseRecorder {
				patIdentity := service.AuthIdentity{UserID: identity.UserID, UserAuthVersion: identity.UserAuthVersion, SessionVersion: identity.SessionVersion}
				return adminUserRequest(http.MethodPost, "/api/proxy/mihomo/sync", "{}", "", patIdentity, role, nil, SyncManagedMihomo)
			},
		},
		{
			name: "PAT runs a proxy test", role: common.RoleRootUser,
			call: func(_ string, _ service.AuthIdentity, role int) *httptest.ResponseRecorder {
				patIdentity := service.AuthIdentity{UserID: identity.UserID, UserAuthVersion: identity.UserAuthVersion, SessionVersion: identity.SessionVersion}
				return adminUserRequest(http.MethodPost, "/api/proxy/"+proxyID+"/test", "{}", "", patIdentity, role, proxyEgressGroupParams(proxyID), TestManagedProxy)
			},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			forbidden := test.call(endpointID, identity, test.role)
			assert.Equal(t, http.StatusForbidden, forbidden.Code, forbidden.Body.String())
		})
	}

	// Retained proof actions still reject a root browser session with no proof.
	response = adminUserRequest(http.MethodDelete, "/api/proxy/egress/groups/"+group.ID+"?expected_revision=2", "", "", identity, common.RoleRootUser, proxyEgressGroupParams(group.ID), DeleteEgressGroup)
	assert.Equal(t, http.StatusForbidden, response.Code)
	assert.Contains(t, response.Body.String(), "SECURITY_PROOF_REQUIRED")

	deleteProof := proxyEgressProof(t, identity, "egress_group_delete", []int{groupID})
	response = adminUserRequest(http.MethodDelete, "/api/proxy/egress/groups/"+group.ID+"?expected_revision=2", "", deleteProof, identity, common.RoleRootUser, proxyEgressGroupParams(group.ID), DeleteEgressGroup)
	assert.Equal(t, http.StatusOK, response.Code, response.Body.String())
}
