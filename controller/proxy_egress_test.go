package controller

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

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

	deleteProof := proxyEgressProof(t, identity, "egress_group_delete", []int{mustProxyEgressID(t, created.ID)})
	response = adminUserRequest(http.MethodDelete, "/api/proxy/egress/groups/"+created.ID+"?expected_revision=3", "", deleteProof,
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

func TestProxyEgressProofBindsActionAndIsSingleUse(t *testing.T) {
	_, identity, _ := setupAdminUserTest(t)
	prepareProxyEgressHandlerTest(t)
	group := &model.EgressGroup{Name: "Proof-bound", NameKey: "proof-bound-key", Description: "", Enabled: true, Revision: 1}
	otherGroup := &model.EgressGroup{Name: "Other-proof-target", NameKey: "other-proof-target-key", Description: "", Enabled: true, Revision: 1}
	require.NoError(t, model.DB.Create(group).Error)
	require.NoError(t, model.DB.Create(otherGroup).Error)
	id := fmt.Sprint(group.Id)
	otherID := fmt.Sprint(otherGroup.Id)
	// The proof is minted for the delete of one group; the still-proven delete
	// action rejects it for another target and rejects its reuse.
	proof := proxyEgressProof(t, identity, "egress_group_delete", []int{group.Id})

	response := adminUserRequest(http.MethodDelete, "/api/proxy/egress/groups/"+otherID+"?expected_revision=1", "", proof,
		identity, common.RoleRootUser, proxyEgressGroupParams(otherID), DeleteEgressGroup)
	assert.Equal(t, http.StatusForbidden, response.Code)
	assert.Contains(t, response.Body.String(), "SECURITY_PROOF_CONTEXT_MISMATCH")
	var stored model.EgressGroup
	require.NoError(t, model.DB.First(&stored, group.Id).Error)

	// A now-session-only action cannot consume a proof minted for delete.
	response = adminUserRequest(http.MethodPut, "/api/proxy/egress/groups/"+id,
		`{"expected_revision":1,"description":"authorized"}`, proof, identity, common.RoleRootUser, proxyEgressGroupParams(id), UpdateEgressGroup)
	assert.Equal(t, http.StatusOK, response.Code, response.Body.String())
	response = adminUserRequest(http.MethodDelete, "/api/proxy/egress/groups/"+id+"?expected_revision=2", "", proof,
		identity, common.RoleRootUser, proxyEgressGroupParams(id), DeleteEgressGroup)
	assert.Equal(t, http.StatusOK, response.Code, response.Body.String())
	response = adminUserRequest(http.MethodDelete, "/api/proxy/egress/groups/"+id+"?expected_revision=3", "", proof,
		identity, common.RoleRootUser, proxyEgressGroupParams(id), DeleteEgressGroup)
	assert.Equal(t, http.StatusForbidden, response.Code)
	assert.Contains(t, response.Body.String(), "SECURITY_PROOF_CONSUMED")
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
	deleteProof := proxyEgressProof(t, identity, "egress_group_delete", []int{groupID})
	response = adminUserRequest(http.MethodDelete, "/api/proxy/egress/groups/"+group.ID+"?expected_revision=1", "", deleteProof,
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
proxy-groups:
  - {name: Pick, type: select, proxies: [Front, Exit]}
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

	assert.ElementsMatch(t, []string{"Front", "Exit"}, names(list("")), "groups stay out of the node list")
	groups := list("?kind=group")
	assert.Equal(t, []string{"Pick"}, names(groups))
	assert.Contains(t, groups.Body.String(), `"members":["Front","Exit"]`)
	assert.Contains(t, groups.Body.String(), `"engine_status"`)
	assert.Equal(t, http.StatusBadRequest, list("?kind=other").Code)
}

func TestProxyProviderFailureTellsTheAdministratorNothingChanged(t *testing.T) {
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/proxy/subscriptions/import", nil)
	proxyWriteError(c, fmt.Errorf("import: %w", &service.ClashProviderUnavailableError{Name: "private-provider"}))
	assert.Equal(t, http.StatusBadGateway, recorder.Code)
	assert.Contains(t, recorder.Body.String(), "nothing was changed")
	assert.NotContains(t, recorder.Body.String(), "private-provider")
}
