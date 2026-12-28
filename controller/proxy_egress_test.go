package controller

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type proxyEgressHandlerResponse struct {
	Success bool            `json:"success"`
	Code    string          `json:"code"`
	Data    json.RawMessage `json:"data"`
}

type proxyEgressGroupView struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Enabled     bool     `json:"enabled"`
	Revision    int64    `json:"revision"`
	EndpointIDs []string `json:"endpoint_ids"`
}

func prepareProxyEgressHandlerTest(t *testing.T) {
	t.Helper()
	require.NoError(t, model.DB.AutoMigrate(
		&model.User{}, &model.UserSession{}, &model.AuditEventOutbox{}, &model.SystemTask{}, &model.SystemTaskLock{},
		&model.SystemInstance{}, &model.Channel{}, &model.EgressEndpoint{}, &model.EgressGroup{}, &model.EgressGroupMember{},
	))
}

func proxyEgressProof(t *testing.T, identity service.AuthIdentity, action string, ids []int) string {
	t.Helper()
	payload, err := common.Marshal(service.ProxyManagementContext{Action: action, IDs: ids})
	require.NoError(t, err)
	return issueSecurityEnrollmentProof(t, identity, service.VerificationOperation{
		Scope: service.VerificationScopeProxyManage, Context: payload,
	}, service.VerificationMethodPassword)
}

func registerProxyEgressTestEndpoints(t *testing.T, count int) []model.EgressEndpoint {
	t.Helper()
	endpoints := make([]model.EgressEndpoint, 0, count)
	for i := range count {
		endpoint, _, err := model.RegisterEgressEndpoint(t.Context(), model.EgressEndpointKindClusterNode, fmt.Sprintf("egress-handler-node-%d", i))
		require.NoError(t, err)
		endpoints = append(endpoints, *endpoint)
	}
	return endpoints
}

func decodeProxyEgressResponse(t *testing.T, response *httptest.ResponseRecorder) proxyEgressHandlerResponse {
	t.Helper()
	var result proxyEgressHandlerResponse
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result), response.Body.String())
	return result
}

func proxyEgressGroupParams(id string) gin.Params {
	return gin.Params{{Key: "id", Value: id}}
}

func TestProxyEgressGroupHandlersCRUDAndStringEndpointIDs(t *testing.T) {
	_, identity, _ := setupAdminUserTest(t)
	prepareProxyEgressHandlerTest(t)
	endpoints := registerProxyEgressTestEndpoints(t, 2)
	firstID, secondID := fmt.Sprint(endpoints[0].Id), fmt.Sprint(endpoints[1].Id)

	response := adminUserRequest(http.MethodGet, "/api/proxy/egress/endpoints?p=1&page_size=20", "", "", identity, common.RoleRootUser, nil, GetEgressEndpoints)
	result := decodeProxyEgressResponse(t, response)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	require.True(t, result.Success, response.Body.String())
	var endpointPage struct {
		Items []struct {
			ID        string   `json:"id"`
			Kind      string   `json:"kind"`
			SourceKey string   `json:"source_key"`
			GroupIDs  []string `json:"group_ids"`
		} `json:"items"`
		Total int64 `json:"total"`
	}
	require.NoError(t, common.Unmarshal(result.Data, &endpointPage))
	require.Len(t, endpointPage.Items, 2)
	assert.Equal(t, firstID, endpointPage.Items[0].ID)
	assert.Equal(t, model.EgressEndpointKindClusterNode, endpointPage.Items[0].Kind)
	assert.Equal(t, endpoints[0].SourceKey, endpointPage.Items[0].SourceKey)
	assert.Empty(t, endpointPage.Items[0].GroupIDs)
	assert.EqualValues(t, 2, endpointPage.Total)

	response = adminUserRequest(http.MethodGet, "/api/proxy/egress/groups?p=1&page_size=20", "", "", identity, common.RoleRootUser, nil, GetEgressGroups)
	result = decodeProxyEgressResponse(t, response)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	require.True(t, result.Success, response.Body.String())

	response = adminUserRequest(http.MethodPost, "/api/proxy/egress/groups", fmt.Sprintf(
		`{"name":"North","description":"region","enabled":true,"endpoint_ids":[%q,%q,%q]}`,
		firstID, secondID, firstID,
	), "", identity, common.RoleRootUser, nil, CreateEgressGroup)
	result = decodeProxyEgressResponse(t, response)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	require.True(t, result.Success, response.Body.String())
	var created proxyEgressGroupView
	require.NoError(t, common.Unmarshal(result.Data, &created))
	require.NotEmpty(t, created.ID)
	assert.Equal(t, int64(1), created.Revision)
	assert.Equal(t, []string{firstID, secondID}, created.EndpointIDs, "non-adjacent duplicate endpoint IDs collapse without changing endpoint identity")
	response = adminUserRequest(http.MethodPost, "/api/proxy/egress/groups", fmt.Sprintf(
		`{"name":"North","enabled":true,"endpoint_ids":[%q]}`, firstID,
	), "", identity, common.RoleRootUser, nil, CreateEgressGroup)
	assert.Equal(t, http.StatusConflict, response.Code, response.Body.String(), "duplicate canonical group identity conflicts")
	var memberCount int64
	require.NoError(t, model.DB.Model(&model.EgressGroupMember{}).Where("group_id = ?", mustProxyEgressID(t, created.ID)).Count(&memberCount).Error)
	assert.EqualValues(t, 2, memberCount)

	var auditCount int64
	require.NoError(t, model.DB.Model(&model.AuditEventOutbox{}).Where("action = ?", "proxy.egress_group_create").Count(&auditCount).Error)
	assert.EqualValues(t, 1, auditCount, "successful group creation durably enqueues its audit")
	var audit model.AuditEventOutbox
	require.NoError(t, model.DB.Where("action = ?", "proxy.egress_group_create").First(&audit).Error)
	assert.Equal(t, identity.UserID, audit.ActorUserId)
	assert.True(t, audit.Success)

	response = adminUserRequest(http.MethodGet, "/api/proxy/egress/groups?p=1&page_size=20", "", "", identity, common.RoleRootUser, nil, GetEgressGroups)
	result = decodeProxyEgressResponse(t, response)
	require.True(t, result.Success, response.Body.String())
	var groupPage struct {
		Items []proxyEgressGroupView `json:"items"`
	}
	require.NoError(t, common.Unmarshal(result.Data, &groupPage))
	require.Len(t, groupPage.Items, 1)
	assert.Equal(t, created.ID, groupPage.Items[0].ID)
	assert.Equal(t, []string{firstID, secondID}, groupPage.Items[0].EndpointIDs)

	response = adminUserRequest(http.MethodPut, "/api/proxy/egress/groups/"+created.ID,
		`{"expected_revision":1,"description":"updated"}`, "", identity, common.RoleRootUser, proxyEgressGroupParams(created.ID), UpdateEgressGroup)
	result = decodeProxyEgressResponse(t, response)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	require.True(t, result.Success, response.Body.String())
	var updated proxyEgressGroupView
	require.NoError(t, common.Unmarshal(result.Data, &updated))
	assert.Equal(t, "updated", updated.Description)
	assert.Equal(t, int64(2), updated.Revision)
	assert.Equal(t, []string{firstID, secondID}, updated.EndpointIDs, "omitting endpoint_ids preserves the saved membership")

	response = adminUserRequest(http.MethodPut, "/api/proxy/egress/groups/"+created.ID,
		fmt.Sprintf(`{"expected_revision":2,"endpoint_ids":[]}`), "", identity, common.RoleRootUser, proxyEgressGroupParams(created.ID), UpdateEgressGroup)
	result = decodeProxyEgressResponse(t, response)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	require.True(t, result.Success, response.Body.String())
	require.NoError(t, common.Unmarshal(result.Data, &updated))
	assert.Empty(t, updated.EndpointIDs, "an explicit empty array clears membership")
	assert.Equal(t, int64(3), updated.Revision)

	response = adminUserRequest(http.MethodPut, "/api/proxy/egress/groups/"+created.ID,
		`{"expected_revision":2,"name":"stale"}`, "", identity, common.RoleRootUser, proxyEgressGroupParams(created.ID), UpdateEgressGroup)
	assert.Equal(t, http.StatusConflict, response.Code, response.Body.String())
	var stored model.EgressGroup
	require.NoError(t, model.DB.First(&stored, mustProxyEgressID(t, created.ID)).Error)
	assert.Equal(t, "North", stored.Name)
	assert.Equal(t, int64(3), stored.Revision)

	response = adminUserRequest(http.MethodDelete, "/api/proxy/egress/groups/"+created.ID+"?expected_revision=3", "", "",
		identity, common.RoleRootUser, proxyEgressGroupParams(created.ID), DeleteEgressGroup)
	result = decodeProxyEgressResponse(t, response)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	require.True(t, result.Success, response.Body.String())
	assert.Contains(t, response.Body.String(), `"deleted":true`)
	assert.Error(t, model.DB.First(&stored, mustProxyEgressID(t, created.ID)).Error)
}

func TestProxyEgressHandlersRejectInvalidIDsAndMalformedRequests(t *testing.T) {
	_, identity, _ := setupAdminUserTest(t)
	prepareProxyEgressHandlerTest(t)
	endpoints := registerProxyEgressTestEndpoints(t, 1)
	endpointID := fmt.Sprint(endpoints[0].Id)
	for _, test := range []struct {
		name string
		body string
	}{
		{name: "numeric IDs are not accepted", body: `{"name":"numeric","endpoint_ids":[` + endpointID + `]}`},
		{name: "non decimal ID", body: `{"name":"text","endpoint_ids":["node-a"]}`},
		{name: "leading zero ID", body: `{"name":"leading-zero","endpoint_ids":["01"]}`},
		{name: "negative ID", body: `{"name":"negative","endpoint_ids":["-1"]}`},
		{name: "overflow ID", body: `{"name":"overflow","endpoint_ids":["999999999999999999999999"]}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			response := adminUserRequest(http.MethodPost, "/api/proxy/egress/groups", test.body, "", identity, common.RoleRootUser, nil, CreateEgressGroup)
			assert.Equal(t, http.StatusBadRequest, response.Code, response.Body.String())
		})
	}
	response := adminUserRequest(http.MethodPost, "/api/proxy/egress/groups", `{"name":"unknown","endpoint_ids":["999999999"]}`, "",
		identity, common.RoleRootUser, nil, CreateEgressGroup)
	assert.Equal(t, http.StatusBadRequest, response.Code, response.Body.String())
	var groups int64
	require.NoError(t, model.DB.Model(&model.EgressGroup{}).Count(&groups).Error)
	assert.Zero(t, groups)

	response = adminUserRequest(http.MethodGet, "/api/proxy/egress/endpoints?p=0", "", "", identity, common.RoleRootUser, nil, GetEgressEndpoints)
	assert.Equal(t, http.StatusBadRequest, response.Code)
	response = adminUserRequest(http.MethodGet, "/api/proxy/egress/groups?page_size=101", "", "", identity, common.RoleRootUser, nil, GetEgressGroups)
	assert.Equal(t, http.StatusBadRequest, response.Code)
	response = adminUserRequest(http.MethodPut, "/api/proxy/egress/groups/not-an-id", `{"expected_revision":1,"name":"invalid"}`, "", identity,
		common.RoleRootUser, proxyEgressGroupParams("not-an-id"), UpdateEgressGroup)
	assert.Equal(t, http.StatusBadRequest, response.Code)
	response = adminUserRequest(http.MethodDelete, "/api/proxy/egress/groups/1?expected_revision=bad", "", "", identity,
		common.RoleRootUser, proxyEgressGroupParams("1"), DeleteEgressGroup)
	assert.Equal(t, http.StatusBadRequest, response.Code)
}

func TestProxyEgressHandlersRequireRootBrowserSession(t *testing.T) {
	_, identity, _ := setupAdminUserTest(t)
	prepareProxyEgressHandlerTest(t)
	for _, test := range []struct {
		name    string
		request service.AuthIdentity
		role    int
	}{
		{name: "administrator role", request: identity, role: common.RoleAdminUser},
		{name: "missing browser session", request: service.AuthIdentity{UserID: identity.UserID, UserAuthVersion: identity.UserAuthVersion, SessionVersion: identity.SessionVersion}, role: common.RoleRootUser},
	} {
		t.Run(test.name, func(t *testing.T) {
			response := adminUserRequest(http.MethodGet, "/api/proxy/egress/groups", "", "", test.request, test.role, nil, GetEgressGroups)
			assert.Equal(t, http.StatusForbidden, response.Code, response.Body.String())
		})
	}
	response := adminUserRequest(http.MethodPost, "/api/proxy/egress/groups", `{"name":"admin-write"}`, "", identity, common.RoleAdminUser, nil, CreateEgressGroup)
	assert.Equal(t, http.StatusForbidden, response.Code, response.Body.String(), "an administrator cannot mutate root-only egress groups")

	response = httptest.NewRecorder()
	c, _ := gin.CreateTestContext(response)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/proxy/egress/endpoints", nil)
	c.Set("id", identity.UserID)
	c.Set("username", "enrollment-user")
	c.Set("role", common.RoleRootUser)
	c.Set("session_id", identity.SessionID)
	c.Set("auth_version", identity.UserAuthVersion)
	c.Set("session_version", identity.SessionVersion)
	c.Set("use_access_token", true)
	GetEgressEndpoints(c)
	assert.Equal(t, http.StatusForbidden, response.Code, "a token-authenticated caller cannot use the browser management endpoint")
}

func TestProxyExportProofBindsTargetsAndIsSingleUse(t *testing.T) {
	t.Setenv("CRYPTO_SECRET", "synthetic-controller-export-secret-32bytes!!")
	_, identity, _ := setupAdminUserTest(t)
	prepareProxyEgressHandlerTest(t)
	require.NoError(t, model.DB.AutoMigrate(&model.Option{}, &model.Proxy{}, &model.ProxyNode{}, &model.ProxySubscription{}))
	ids := make([]int, 0, 2)
	for _, name := range []string{"export-target", "export-other"} {
		protocol, host, port, password := "http", "127.0.0.1", 8080, "synthetic-export-password"
		proxy, err := model.CreateProxy(t.Context(), model.ProxyInput{Name: &name, Protocol: &protocol, Host: &host, Port: &port, Password: &password})
		require.NoError(t, err)
		ids = append(ids, proxy.Id)
	}
	export := func(id int, proof string) *httptest.ResponseRecorder {
		return adminUserRequest(http.MethodPost, "/api/proxy/export", fmt.Sprintf(`{"ids":[%d]}`, id), proof, identity, common.RoleRootUser, nil, ExportManagedProxies)
	}
	// Exporting discloses clear passwords, so its proof names the exact rows and works once.
	proof := proxyEgressProof(t, identity, "export", []int{ids[0]})
	for _, test := range []struct {
		name, proof, code string
		id                int
	}{
		{name: "missing", id: ids[0], code: "SECURITY_PROOF_REQUIRED"},
		{name: "another target", id: ids[1], proof: proof, code: "SECURITY_PROOF_CONTEXT_MISMATCH"},
	} {
		response := export(test.id, test.proof)
		assert.Equal(t, http.StatusForbidden, response.Code, test.name)
		assert.Contains(t, response.Body.String(), test.code, test.name)
		assert.NotContains(t, response.Body.String(), "synthetic-export-password", test.name)
	}
	response := export(ids[0], proof)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	assert.Contains(t, response.Body.String(), "synthetic-export-password")
	response = export(ids[0], proof)
	assert.Equal(t, http.StatusForbidden, response.Code)
	assert.Contains(t, response.Body.String(), "SECURITY_PROOF_CONSUMED")
	assert.NotContains(t, response.Body.String(), "synthetic-export-password")
}

func TestProxyEgressBoundGroupsCannotBeDisabledEmptiedOrDeleted(t *testing.T) {
	_, identity, _ := setupAdminUserTest(t)
	prepareProxyEgressHandlerTest(t)
	endpoint := registerProxyEgressTestEndpoints(t, 1)[0]
	endpointID := fmt.Sprint(endpoint.Id)
	response := adminUserRequest(http.MethodPost, "/api/proxy/egress/groups",
		fmt.Sprintf(`{"name":"Bound","enabled":true,"endpoint_ids":[%q]}`, endpointID), "",
		identity, common.RoleRootUser, nil, CreateEgressGroup)
	result := decodeProxyEgressResponse(t, response)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	var group proxyEgressGroupView
	require.NoError(t, common.Unmarshal(result.Data, &group))
	groupID := mustProxyEgressID(t, group.ID)
	setting := fmt.Sprintf(`{"egress_node_mode":"include","egress_node_refs":["group:%d"]}`, groupID)
	channel := &model.Channel{Type: 1, Key: "egress-bound-channel-key", Name: "egress-bound-channel", Models: "test-model", Group: "default", Setting: &setting}
	require.NoError(t, model.DB.Create(channel).Error)

	for _, test := range []struct {
		name string
		body string
	}{
		{name: "disable bound group", body: `{"expected_revision":1,"enabled":false}`},
		{name: "empty bound group", body: `{"expected_revision":1,"endpoint_ids":[]}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			response := adminUserRequest(http.MethodPut, "/api/proxy/egress/groups/"+group.ID, test.body, "",
				identity, common.RoleRootUser, proxyEgressGroupParams(group.ID), UpdateEgressGroup)
			assert.Equal(t, http.StatusConflict, response.Code, response.Body.String())
		})
	}
	response = adminUserRequest(http.MethodDelete, "/api/proxy/egress/groups/"+group.ID+"?expected_revision=1", "", "",
		identity, common.RoleRootUser, proxyEgressGroupParams(group.ID), DeleteEgressGroup)
	assert.Equal(t, http.StatusConflict, response.Code, response.Body.String())
	var stored model.EgressGroup
	require.NoError(t, model.DB.First(&stored, groupID).Error)
	assert.True(t, stored.Enabled)
	assert.Equal(t, int64(1), stored.Revision)
	members, err := model.EgressGroupEndpointIDs(t.Context(), groupID)
	require.NoError(t, err)
	assert.Equal(t, []int{endpoint.Id}, members)
}

func TestProxyEgressGroupAuditFailureRollsBackMutation(t *testing.T) {
	_, identity, _ := setupAdminUserTest(t)
	prepareProxyEgressHandlerTest(t)
	endpoint := registerProxyEgressTestEndpoints(t, 1)[0]
	var beforeSyncCount int64
	require.NoError(t, model.DB.Model(&model.SystemTask{}).Where("type = ?", model.SyncTaskType(model.SyncTopicEgress)).Count(&beforeSyncCount).Error)
	const callback = "test:proxy-egress-audit-failure"
	callbackRegistered := true
	require.NoError(t, model.DB.Callback().Create().Before("gorm:create").Register(callback, func(tx *gorm.DB) {
		if tx.Statement.Table == "audit_event_outbox" {
			_ = tx.AddError(errors.New("private egress audit sink failure"))
		}
	}))
	t.Cleanup(func() {
		if callbackRegistered {
			require.NoError(t, model.DB.Callback().Create().Remove(callback))
		}
	})
	response := adminUserRequest(http.MethodPost, "/api/proxy/egress/groups",
		fmt.Sprintf(`{"name":"must-rollback","enabled":true,"endpoint_ids":[%q]}`, fmt.Sprint(endpoint.Id)), "",
		identity, common.RoleRootUser, nil, CreateEgressGroup)
	assert.Equal(t, http.StatusInternalServerError, response.Code, response.Body.String())
	assert.NotContains(t, response.Body.String(), "private egress audit sink failure")
	var groupCount, auditCount, memberCount int64
	require.NoError(t, model.DB.Model(&model.EgressGroup{}).Where("name = ?", "must-rollback").Count(&groupCount).Error)
	require.NoError(t, model.DB.Model(&model.EgressGroupMember{}).Count(&memberCount).Error)
	require.NoError(t, model.DB.Model(&model.AuditEventOutbox{}).Where("action = ?", "proxy.egress_group_create").Count(&auditCount).Error)
	assert.Zero(t, groupCount)
	assert.Zero(t, memberCount)
	assert.Zero(t, auditCount)
	var afterSyncCount int64
	require.NoError(t, model.DB.Model(&model.SystemTask{}).Where("type = ?", model.SyncTaskType(model.SyncTopicEgress)).Count(&afterSyncCount).Error)
	assert.Equal(t, beforeSyncCount, afterSyncCount, "the failed transaction rolls back its egress sync publication")

	require.NoError(t, model.DB.Callback().Create().Remove(callback))
	callbackRegistered = false
	response = adminUserRequest(http.MethodPost, "/api/proxy/egress/groups",
		fmt.Sprintf(`{"name":"must-rollback","enabled":true,"endpoint_ids":[%q]}`, fmt.Sprint(endpoint.Id)), "",
		identity, common.RoleRootUser, nil, CreateEgressGroup)
	assert.Equal(t, http.StatusOK, response.Code, response.Body.String())
}

func mustProxyEgressID(t *testing.T, value string) int {
	t.Helper()
	id, err := strconv.Atoi(value)
	require.NoError(t, err)
	require.Positive(t, id)
	return id
}

func TestManagedProxyNodesListsGroupRowsWithTheirMembers(t *testing.T) {
	t.Setenv("CRYPTO_SECRET", "synthetic-controller-group-secret-32bytes!!!")
	_, identity, _ := setupAdminUserTest(t)
	prepareProxyEgressHandlerTest(t)
	require.NoError(t, model.DB.AutoMigrate(&model.Option{}, &model.Proxy{}, &model.ProxyNode{}, &model.ProxySubscription{}))
	imported, err := service.ImportClashSubscription(t.Context(), service.ClashSubscriptionImport{
		Name: "synthetic groups", Source: "file", Data: []byte(`
proxies:
  - {name: Front, type: ss, server: front.example.com, port: 443, cipher: aes-256-gcm, password: synthetic-group-password}
  - {name: Exit, type: ss, server: exit.example.com, port: 443, cipher: aes-256-gcm, password: synthetic-group-password}
  - {name: Broken, type: future-transport, password: synthetic-group-password}
proxy-groups:
  - {name: Pick, type: select, proxies: [Broken, Front, Exit]}
  - {name: Auto, type: url-test, proxies: [Front, Exit]}
`),
	})
	require.NoError(t, err)

	list := func(query string) *httptest.ResponseRecorder {
		id := strconv.Itoa(imported.SubscriptionID)
		return adminUserRequest(http.MethodGet, "/api/proxy/subscriptions/"+id+"/nodes"+query, "", "", identity, common.RoleRootUser,
			gin.Params{{Key: "id", Value: id}}, GetManagedProxyNodes)
	}
	names := func(response *httptest.ResponseRecorder) []string {
		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
		assert.NotContains(t, response.Body.String(), "synthetic-group-password")
		var page struct {
			Items []struct {
				Name string `json:"name"`
			} `json:"items"`
		}
		require.NoError(t, common.Unmarshal(decodeProxyEgressResponse(t, response).Data, &page))
		result := make([]string, 0, len(page.Items))
		for _, item := range page.Items {
			result = append(result, item.Name)
		}
		return result
	}

	assert.ElementsMatch(t, []string{"Front", "Exit", "Broken"}, names(list("")), "groups stay out of the node list")
	groups := list("?kind=group")
	assert.Equal(t, []string{"Pick", "Auto"}, names(groups))
	assert.Contains(t, groups.Body.String(), `"members":["Broken","Front","Exit"]`)
	assert.Contains(t, groups.Body.String(), `"engine_status"`)
	assert.Equal(t, http.StatusBadRequest, list("?kind=other").Code)

	// The exit list names the member each manual group runs, picked or not.
	exitGroups := func() map[string]egressGroupResponse {
		response := adminUserRequest(http.MethodGet, "/api/proxy/egress/groups", "", "", identity, common.RoleRootUser, nil, GetEgressGroups)
		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
		var page struct {
			Items []egressGroupResponse `json:"items"`
		}
		require.NoError(t, common.Unmarshal(decodeProxyEgressResponse(t, response).Data, &page))
		byName := make(map[string]egressGroupResponse, len(page.Items))
		for _, item := range page.Items {
			byName[item.Name] = item
		}
		return byName
	}
	pick := exitGroups()["Pick"]
	assert.Equal(t, "Front", pick.Selected, "the first member the engine can run is in use until one is picked")
	assert.Empty(t, exitGroups()["Auto"].Selected, "an automatic group has no manual member")
	_, err = model.SelectEgressGroupMember(t.Context(), mustProxyEgressID(t, pick.ID), "Exit", false)
	require.NoError(t, err)
	assert.Equal(t, "Exit", exitGroups()["Pick"].Selected)
	_, err = model.SelectEgressGroupMember(t.Context(), mustProxyEgressID(t, pick.ID), "DIRECT", true)
	require.NoError(t, err)
	assert.True(t, exitGroups()["Pick"].Direct)
	assert.Equal(t, "DIRECT", exitGroups()["Pick"].Selected)
}

// A node's listener is tested from its node row, so the proxy list can leave the
// engine's own listeners out without losing the test.
func TestManagedProxyNodeRowsCarryTheirListenerAndStayOutOfTheProxyList(t *testing.T) {
	t.Setenv("CRYPTO_SECRET", "synthetic-controller-listener-secret-32bytes!")
	_, identity, _ := setupAdminUserTest(t)
	prepareProxyEgressHandlerTest(t)
	require.NoError(t, model.DB.AutoMigrate(&model.Option{}, &model.Proxy{}, &model.ProxyNode{}, &model.ProxySubscription{}, &model.Account{}))
	imported, err := service.ImportClashSubscription(t.Context(), service.ClashSubscriptionImport{
		Name: "synthetic listeners", Source: "file", Data: []byte(`
proxies:
  - {name: Enabled, type: ss, server: enabled.example.com, port: 443, cipher: aes-256-gcm, password: synthetic-listener-password}
  - {name: Idle, type: ss, server: idle.example.com, port: 443, cipher: aes-256-gcm, password: synthetic-listener-password}
`),
	})
	require.NoError(t, err)
	_, err = model.UpdateProxyMihomoSettings(t.Context(), model.ProxyMihomoSettingsInput{
		ControllerURL: common.GetPointer(model.ProxyMihomoLocalController), Secret: common.GetPointer("synthetic-controller-secret"),
		LocalSecret: common.GetPointer("synthetic-local-listener-secret"), LocalEnabled: common.GetPointer(true),
	})
	require.NoError(t, err)
	var enabled model.ProxyNode
	require.NoError(t, model.DB.Where("subscription_id = ? AND name = ?", imported.SubscriptionID, "Enabled").First(&enabled).Error)
	_, err = model.SetProxyNodeEnabled(t.Context(), enabled.Id, true)
	require.NoError(t, err)
	var listener model.Proxy
	require.NoError(t, model.DB.Where("node_id = ?", enabled.Id).First(&listener).Error)
	_, err = model.CreateProxy(t.Context(), model.ProxyInput{Name: common.GetPointer("Manual"), Protocol: common.GetPointer("http"),
		Host: common.GetPointer("127.0.0.1"), Port: common.GetPointer(8080)})
	require.NoError(t, err)

	type row struct {
		Name            string `json:"name"`
		ProxyID         int    `json:"proxy_id"`
		LastProbeStatus string `json:"last_probe_status"`
		LastCheckedAt   int64  `json:"last_checked_at"`
	}
	rows := func(response *httptest.ResponseRecorder) (map[string]row, int64) {
		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
		var page struct {
			Items []row `json:"items"`
			Total int64 `json:"total"`
		}
		require.NoError(t, common.Unmarshal(decodeProxyEgressResponse(t, response).Data, &page))
		result := make(map[string]row, len(page.Items))
		for _, item := range page.Items {
			result[item.Name] = item
		}
		return result, page.Total
	}
	proxies := func(query string) *httptest.ResponseRecorder {
		return adminUserRequest(http.MethodGet, "/api/proxy/"+query, "", "", identity, common.RoleRootUser, nil, GetManagedProxies)
	}
	nodes := func() map[string]row {
		id := strconv.Itoa(imported.SubscriptionID)
		result, _ := rows(adminUserRequest(http.MethodGet, "/api/proxy/subscriptions/"+id+"/nodes", "", "", identity, common.RoleRootUser,
			gin.Params{{Key: "id", Value: id}}, GetManagedProxyNodes))
		return result
	}

	_, total := rows(proxies(""))
	assert.EqualValues(t, 2, total, "the full list keeps the listener for pickers")
	manual, total := rows(proxies("?exclude_nodes=true"))
	assert.EqualValues(t, 1, total, "the total must match the rows an administrator can page through")
	assert.Contains(t, manual, "Manual")
	assert.Equal(t, http.StatusBadRequest, proxies("?exclude_nodes=maybe").Code)

	before := nodes()
	assert.Equal(t, listener.Id, before["Enabled"].ProxyID)
	assert.Zero(t, before["Idle"].ProxyID, "a node that was never enabled has nothing to test")

	// No engine runs in this test, so the probe cannot leave through the node.
	// That is a finished test with a reason, not a gateway error.
	listenerID := strconv.Itoa(listener.Id)
	response := adminUserRequest(http.MethodPost, "/api/proxy/"+listenerID+"/test", "{}", "", identity, common.RoleRootUser,
		gin.Params{{Key: "id", Value: listenerID}}, TestManagedProxy)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	var result service.ProxyProbeResult
	require.NoError(t, common.Unmarshal(decodeProxyEgressResponse(t, response).Data, &result))
	assert.False(t, result.Success)
	assert.Equal(t, "unavailable", result.FailureClass)
	after := nodes()["Enabled"]
	assert.Equal(t, "unavailable", after.LastProbeStatus, "the reason survives a page reload")
	assert.Equal(t, result.CheckedAt, after.LastCheckedAt)
}

// A quality check also answers whether the proxy works at all, and the proxy
// list shows that answer: the latency, or why the connection failed.
func TestProxyQualityCheckStoresTheConnectionResult(t *testing.T) {
	t.Setenv("CRYPTO_SECRET", "synthetic-controller-quality-secret-32bytes!!")
	_, identity, _ := setupAdminUserTest(t)
	prepareProxyEgressHandlerTest(t)
	require.NoError(t, model.DB.AutoMigrate(&model.Option{}, &model.Proxy{}, &model.ProxyNode{}, &model.ProxySubscription{}, &model.Account{}))
	// The proxy answers the exit lookup itself and refuses every tunnel, so the
	// connection passes and all quality targets fail.
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodConnect {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		time.Sleep(5 * time.Millisecond)
		_, _ = w.Write([]byte(`{"status":"success","query":"203.0.113.9","country":"Testland","countryCode":"TL"}`))
	}))
	t.Cleanup(upstream.Close)
	address, err := url.Parse(upstream.URL)
	require.NoError(t, err)
	port, err := strconv.Atoi(address.Port())
	require.NoError(t, err)
	proxy, err := model.CreateProxy(t.Context(), model.ProxyInput{Name: common.GetPointer("Quality"), Protocol: common.GetPointer("http"),
		Host: common.GetPointer(address.Hostname()), Port: &port})
	require.NoError(t, err)
	proxyID := strconv.Itoa(proxy.Id)
	check := func() model.Proxy {
		response := adminUserRequest(http.MethodPost, "/api/proxy/"+proxyID+"/quality", "{}", "", identity, common.RoleRootUser,
			gin.Params{{Key: "id", Value: proxyID}}, CheckManagedProxyQuality)
		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
		var stored model.Proxy
		require.NoError(t, model.DB.First(&stored, proxy.Id).Error)
		require.NotNil(t, stored.LastLatencyMs)
		return stored
	}

	reachable := check()
	assert.Equal(t, "fail", reachable.LastProbeStatus)
	assert.Positive(t, *reachable.LastLatencyMs, "the connection itself worked")

	upstream.Close()
	unreachable := check()
	assert.Equal(t, "network", unreachable.LastProbeStatus, "the reason names the connection, not a target")
	assert.Equal(t, *reachable.LastLatencyMs, *unreachable.LastLatencyMs, "a failed check never invents a latency")
}

// A CDN replaces a 502 or 504 from this server with its own page, so a failure
// behind the gateway needs another status for its reason to reach the console.
func TestProxyDependencyFailuresKeepTheirReason(t *testing.T) {
	for _, test := range []struct {
		name    string
		err     error
		message string
	}{
		{"provider", &service.ClashProviderUnavailableError{Name: "private-provider"}, "nothing was changed"},
		{"slow subscription", &service.ClashSourceError{Class: "timeout"}, "did not answer in time"},
		{"unknown address", &service.ClashSourceError{Class: "dns"}, "could not be resolved"},
		{"refused download", &service.ClashSourceError{Class: "response"}, "did not return a subscription"},
		{"other network failure", &service.ClashSourceError{Class: "network"}, "could not be reached"},
		{"no proxy", service.ErrManagedProxyUnavailable, "Proxy is unavailable"},
		{"deadline", context.DeadlineExceeded, "timed out"},
	} {
		t.Run(test.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest(http.MethodPost, "/api/proxy/subscriptions/import", nil)
			proxyWriteError(c, fmt.Errorf("import: %w", test.err))
			assert.Equal(t, http.StatusFailedDependency, recorder.Code)
			assert.Contains(t, recorder.Body.String(), test.message)
			assert.NotContains(t, recorder.Body.String(), "private-provider")
		})
	}
}
