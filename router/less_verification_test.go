package router

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/authz"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Every write endpoint of the account and proxy management pages is listed in
// exactly one table or explicitly exempted as a public/auth-flow route. A new
// mounted write route fails the exhaustive check below.
var (
	// These routes are public callbacks or OAuth handshake steps that do not
	// belong to root-only account management.
	exemptAccountWriteRoutes = map[string]bool{
		"POST /api/account/cnb/register":   true,
		"POST /api/account/oauth/start":    true,
		"POST /api/account/oauth/poll":     true,
		"POST /api/account/oauth/complete": true,
	}
	// CPA settings and legacy credential routes keep their existing proof
	// contract outside the source CRUD matrix.
	exemptCPAWriteRoutes = map[string]bool{
		"PUT /api/cpa/settings":                                   true,
		"POST /api/cpa/test":                                      true,
		"POST /api/cpa/credentials/import":                        true,
		"POST /api/cpa/credentials/:auth_index/usage":             true,
		"POST /api/cpa/sources/test":                              true,
		"POST /api/cpa/sources/:id/credentials/:auth_index/usage": true,
	}
	exemptProxyWriteRoutes = map[string]bool{
		"POST /api/proxy/:id/test":    true,
		"POST /api/proxy/:id/quality": true,
	}
	unverifiedAccountWriteRoutes = map[string]bool{
		"POST /api/account/":                           true,
		"PUT /api/account/:id":                         true,
		"DELETE /api/account/:id":                      true,
		"POST /api/account/batch/delete":               true,
		"POST /api/account/batch/clear-error":          true,
		"POST /api/account/batch/update-credentials":   true,
		"POST /api/account/batch/refresh-usage":        true,
		"POST /api/account/batch/update":               true,
		"POST /api/account/:id/usage":                  true,
		"POST /api/account/:id/test":                   true,
		"POST /api/account/import":                     true,
		"POST /api/account/import/credentials":         true,
		"PATCH /api/account/credentials/metadata":      true,
		"PATCH /api/account/cnb/orgs/:id/enabled":      true,
		"POST /api/account/cnb/orgs/:id/probe":         true,
		"POST /api/account/cnb/orgs/:id/quota/refresh": true,
	}
	unverifiedCPASourceRoutes = map[string]bool{
		"POST /api/cpa/sources":                         true,
		"PUT /api/cpa/sources/:id":                      true,
		"DELETE /api/cpa/sources/:id":                   true,
		"PATCH /api/cpa/sources/:id/credentials/status": true,
	}
	retainedProofAccountRoutes = map[string]bool{
		"GET /api/account/export":               true,
		"GET /api/account/export/credentials":   true,
		"POST /api/account/cnb/orgs/:id/rotate": true,
	}
	unverifiedProxyWriteRoutes = map[string]bool{
		"POST /api/proxy/":                           true,
		"PUT /api/proxy/:id":                         true,
		"DELETE /api/proxy/:id":                      true,
		"POST /api/proxy/batch/create":               true,
		"POST /api/proxy/batch/delete":               true,
		"POST /api/proxy/import":                     true,
		"POST /api/proxy/subscriptions/import":       true,
		"POST /api/proxy/nodes/:id/enable":           true,
		"POST /api/proxy/nodes/batch-enable":         true,
		"PUT /api/proxy/mihomo":                      true,
		"POST /api/proxy/mihomo/sync":                true,
		"PUT /api/proxy/cluster/mihomo":              true,
		"POST /api/proxy/egress/groups":              true,
		"PUT /api/proxy/egress/groups/:id":           true,
		"DELETE /api/proxy/egress/groups/:id":        true,
		"POST /api/proxy/egress/groups/:id/select":   true,
		"POST /api/proxy/egress/endpoints/:id/test":  true,
		"PUT /api/proxy/egress/endpoints/:id/domain": true,
	}
	retainedProofProxyRoutes = map[string]bool{
		"POST /api/proxy/export": true,
	}
)

// newVerificationTableRouter mounts the real route groups of both pages so the
// matrix walks the same middleware (root auth, rate limits, permission checks)
// the console calls.
func newVerificationTableRouter(t *testing.T) (*gin.Engine, *model.User, string, *cpaFixture) {
	t.Helper()
	fixture := newCPAFixture(t)
	require.NoError(t, fixture.database.Model(fixture.root).Update("role", common.RoleRootUser).Error)
	require.NoError(t, model.PublishUserAuthCache(fixture.root.Id))
	require.NoError(t, model.EnsureLegacyAccessTokenRetireAt(time.Now().Unix()))
	require.NoError(t, fixture.database.AutoMigrate(
		&model.Account{}, &model.AccountCNB{}, &model.AccountProxyEscrow{},
		&model.CPAAccountMetadata{}, &model.CPASource{},
		&model.Proxy{}, &model.ProxyNode{}, &model.ProxySubscription{},
		&model.EgressEndpoint{}, &model.EgressGroup{}, &model.EgressGroupMember{},
		&model.Channel{}, &model.Option{}, &model.SystemInstance{},
	))
	// SetApiRouter mounts the real /api/account, /api/cpa and /api/proxy groups
	// with their actual permission checks and access-token route rules.
	router := gin.New()
	SetApiRouter(router)
	return router, fixture.root, fixture.browser, fixture
}

// assertRoutesRegistered keeps the tables exhaustive: every mounted write route
// of the two pages appears in exactly one table, and every entry is mounted.
func assertRoutesRegistered(t *testing.T, router *gin.Engine, prefix string, unverified, retained, exempt map[string]bool) {
	t.Helper()
	mounted := map[string]bool{}
	for _, route := range router.Routes() {
		if !strings.HasPrefix(route.Path, prefix) {
			continue
		}
		key := route.Method + " " + route.Path
		mounted[key] = true
		if route.Method == http.MethodGet || route.Method == http.MethodHead || route.Method == http.MethodOptions {
			continue
		}
		if unverified[key] || retained[key] || exempt[key] {
			continue
		}
		t.Errorf("write route %s must be registered in exactly one verification table", key)
	}
	for key := range retained {
		assert.True(t, mounted[key], "retained proof route %s is not mounted", key)
	}
	for key := range unverified {
		assert.True(t, mounted[key], "unverified route %s is not mounted", key)
	}
}

func TestVerificationTablesStayExhaustive(t *testing.T) {
	router, _, _, _ := newVerificationTableRouter(t)
	assertRoutesRegistered(t, router, "/api/account", unverifiedAccountWriteRoutes, retainedProofAccountRoutes, exemptAccountWriteRoutes)
	assertRoutesRegistered(t, router, "/api/cpa", unverifiedCPASourceRoutes, nil, exemptCPAWriteRoutes)
	assertRoutesRegistered(t, router, "/api/proxy", unverifiedProxyWriteRoutes, retainedProofProxyRoutes, exemptProxyWriteRoutes)
}

// tableRequest drives the real router with a bearer token and never sends an
// X-Security-Proof header: these routes must not require one.
func tableRequest(t *testing.T, router *gin.Engine, token, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	request := httptest.NewRequestWithContext(t.Context(), method, path, strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Authorization", "Bearer "+token)
	response := httptest.NewRecorder()
	router.ServeHTTP(response, request)
	return response
}

func tableAccountFixture(t *testing.T) (int, int) {
	t.Helper()
	name, platform, kind := "table local", "anthropic", "oauth"
	local, err := model.CreateAccount(t.Context(), model.AccountInput{
		Name: &name, Platform: &platform, Type: &kind,
		Credentials: map[string]common.RawMessage{"access_token": common.RawMessage(`"synthetic-table-local"`)},
	})
	require.NoError(t, err)
	cnbName, cnbPlatform, cnbKind := "table cnb", "cnb", "apikey"
	cnb, err := model.CreateAccount(t.Context(), model.AccountInput{
		Name: &cnbName, Platform: &cnbPlatform, Type: &cnbKind,
		Credentials: map[string]common.RawMessage{"apiKey": common.RawMessage(`"synthetic-table-cnb"`)},
		Extra:       map[string]common.RawMessage{"org": common.RawMessage(`"synthetic-table-org"`)},
	})
	require.NoError(t, err)
	return local.Id, cnb.Id
}

func tableProxyFixture(t *testing.T) (int, int) {
	t.Helper()
	name, protocol, host, port := "table proxy", "http", "127.0.0.1", 8080
	proxy, err := model.CreateProxy(t.Context(), model.ProxyInput{
		Name: &name, Protocol: &protocol, Host: &host, Port: &port,
	})
	require.NoError(t, err)
	endpoint, _, err := model.RegisterEgressEndpoint(t.Context(), model.EgressEndpointKindClusterNode, "table-node")
	require.NoError(t, err)
	group := &model.EgressGroup{Name: "table-group", NameKey: "table-group-key", Enabled: true, Revision: 1}
	require.NoError(t, model.DB.Create(group).Error)
	require.NoError(t, model.DB.Create(&model.EgressGroupMember{GroupId: group.Id, EndpointId: endpoint.Id}).Error)
	return proxy.Id, group.Id
}

type tableWrite struct {
	name   string
	method string
	path   string
	body   string
}

func (write tableWrite) resolved(accountID, cnbID, proxyID, groupID int) (string, string) {
	values := map[string]string{
		"account": strconv.Itoa(accountID),
		"cnb":     strconv.Itoa(cnbID),
		"proxy":   strconv.Itoa(proxyID),
		"group":   strconv.Itoa(groupID),
	}
	path, body := write.path, write.body
	for key, value := range values {
		body = strings.ReplaceAll(body, ":"+key, value)
	}
	for key, value := range values {
		path = strings.ReplaceAll(path, ":"+key, value)
	}
	return path, body
}

func tableWrites() []tableWrite {
	return []tableWrite{
		{"create account", "POST", "/api/account/", `{"name":"matrix","platform":"anthropic","type":"oauth","credentials":{"access_token":"synthetic-matrix"}}`},
		{"update account", "PUT", "/api/account/:account", `{"notes":"matrix"}`},
		{"delete account", "DELETE", "/api/account/:account", ""},
		{"batch delete accounts", "POST", "/api/account/batch/delete", `{"ids":[99999]}`},
		{"batch clear errors", "POST", "/api/account/batch/clear-error", `{"ids":[99999]}`},
		{"batch update credentials", "POST", "/api/account/batch/update-credentials", `{"ids":[99999],"credentials":{}}`},
		{"batch refresh usage", "POST", "/api/account/batch/refresh-usage", `{"ids":[99999]}`},
		{"batch update accounts", "POST", "/api/account/batch/update", `{"ids":[99999],"patch":{"status":"active"}}`},
		{"refresh account usage", "POST", "/api/account/:account/usage", `{}`},
		{"test account", "POST", "/api/account/:account/test", `{}`},
		{"import accounts", "POST", "/api/account/import", `{"data":{"type":"sub2api-data","accounts":[],"proxies":[]}}`},
		{"import credentials", "POST", "/api/account/import/credentials?source=cliproxy-auth-files", ""},
		{"patch credentials metadata", "PATCH", "/api/account/credentials/metadata", `{"items":[]}`},
		{"patch cnb enabled", "PATCH", "/api/account/cnb/orgs/:cnb/enabled", `{"enabled":false}`},
		{"probe cnb", "POST", "/api/account/cnb/orgs/:cnb/probe", `{}`},
		{"refresh cnb quota", "POST", "/api/account/cnb/orgs/:cnb/quota/refresh", `{}`},
		{"create cpa source", "POST", "/api/cpa/sources", `{"name":"matrix","base_url":"https://cpa.example.test","management_key":"synthetic-matrix-cpa"}`},
		{"update cpa source", "PUT", "/api/cpa/sources/99999", `{"name":"matrix"}`},
		{"delete cpa source", "DELETE", "/api/cpa/sources/99999", ""},
		{"toggle cpa credentials", "PATCH", "/api/cpa/sources/99999/credentials/status", `{"items":[{"auth_index":"matrix","disabled":true}]}`},
		{"create proxy", "POST", "/api/proxy/", `{"name":"matrix-proxy","protocol":"http","host":"127.0.0.1","port":8080}`},
		{"update proxy", "PUT", "/api/proxy/:proxy", `{"name":"matrix-proxy-updated"}`},
		{"delete proxy", "DELETE", "/api/proxy/:proxy", ""},
		{"batch create proxies", "POST", "/api/proxy/batch/create", `{"data":""}`},
		{"batch delete proxies", "POST", "/api/proxy/batch/delete", `{"ids":[99999]}`},
		{"import proxies", "POST", "/api/proxy/import", `{"type":"sub2api-data","accounts":[],"proxies":[]}`},
		{"import clash", "POST", "/api/proxy/subscriptions/import", `{"name":"matrix","source":"url","url":"https://example.test/subscription"}`},
		{"enable proxy node", "POST", "/api/proxy/nodes/99999/enable", `{"enabled":false}`},
		{"enable proxy nodes", "POST", "/api/proxy/nodes/batch-enable", `{"ids":[99999],"enabled":false}`},
		{"save mihomo settings", "PUT", "/api/proxy/mihomo", `{"controller_url":"http://127.0.0.1:9090","listen_host":"127.0.0.1","port_base":1080}`},
		{"sync mihomo", "POST", "/api/proxy/mihomo/sync", `{}`},
		{"deploy cluster mihomo", "PUT", "/api/proxy/cluster/mihomo", `{"enabled":true}`},
		{"create egress group", "POST", "/api/proxy/egress/groups", `{"name":"matrix-egress","enabled":true,"endpoint_ids":[]}`},
		{"select egress group member", "POST", "/api/proxy/egress/groups/:group/select", `{"member":"matrix-missing"}`},
		{"update egress group", "PUT", "/api/proxy/egress/groups/:group", `{"expected_revision":1,"description":"matrix"}`},
		{"delete egress group", "DELETE", "/api/proxy/egress/groups/:group?expected_revision=1", ""},
		{"test egress endpoint", "POST", "/api/proxy/egress/endpoints/99999/test", ""},
		{"update egress domain", "PUT", "/api/proxy/egress/endpoints/99999/domain", `{"domain":"hk.example.test"}`},
	}
}

func TestAccountAndProxyWritesNeedOnlyRootSession(t *testing.T) {
	_, root, _, fixture := newVerificationTableRouter(t)
	rootToken := rootBrowserToken(t, fixture, root.Id)
	_, admin, ordinary := tableActors(t, root.Id)
	adminToken := tableSession(t, admin.Id, "verification-password")
	ordinaryToken := tableSession(t, ordinary.Id, "verification-password")
	pat := createAdminSurfacePAT(t, root.Id,
		authz.Permission{Resource: "option", Action: authz.ActionRead},
		authz.Permission{Resource: "option", Action: authz.ActionWrite})
	accountID, cnbID := tableAccountFixture(t)
	proxyID, groupID := tableProxyFixture(t)

	for _, write := range tableWrites() {
		t.Run(write.name, func(t *testing.T) {
			path, body := write.resolved(accountID, cnbID, proxyID, groupID)
			for _, actor := range []struct {
				name  string
				token string
				code  int
			}{
				{"anonymous", "", http.StatusUnauthorized},
				{"ordinary", ordinaryToken, http.StatusForbidden},
				{"admin", adminToken, http.StatusForbidden},
				{"personal access token", pat, http.StatusForbidden},
			} {
				response := fixture.request(t, write.method, path, actor.token, "", body)
				assert.Equal(t, actor.code, response.Code, actor.name+": "+response.Body.String())
				assert.NotContains(t, response.Body.String(), "SECURITY_PROOF_REQUIRED")
			}
			response := fixture.request(t, write.method, path, rootToken, "", body)
			assert.NotEqual(t, http.StatusForbidden, response.Code, "root session must not require a proof: "+response.Body.String())
			assert.NotContains(t, response.Body.String(), "SECURITY_PROOF_REQUIRED")
			assert.Contains(t, response.Header().Get("Cache-Control"), "no-store")
		})
	}
}

func TestRetainedDisclosureRoutesStillRequireProof(t *testing.T) {
	_, _, rootToken, fixture := newVerificationTableRouter(t)
	rootToken = rootBrowserToken(t, fixture, fixture.root.Id)
	accountID, cnbID := tableAccountFixture(t)
	proxyID, groupID := tableProxyFixture(t)
	_, _, err := model.MutateAccountCNB(t.Context(), cnbID, "0", strings.Repeat("s", 48), "", nil, model.AuditEventDraft{EventId: common.NewRequestId()})
	if err != nil {
		t.Logf("cnb seed skipped: %v", err)
	}
	retained := []tableWrite{
		{"export accounts", "GET", "/api/account/export?ids=:account", ""},
		{"export credentials", "GET", "/api/account/export/credentials?source=native-account-json&ids=:account", ""},
		{"export proxies", "POST", "/api/proxy/export", `{"ids":[:proxy]}`},
	}
	for _, write := range retained {
		t.Run(write.name, func(t *testing.T) {
			path, body := write.resolved(accountID, cnbID, proxyID, groupID)
			if write.name == "export proxies" {
				body = fmt.Sprintf(`{"ids":[%d]}`, proxyID)
			}
			response := fixture.request(t, write.method, path, rootToken, "", body)
			if write.name == "export proxies" {
				response = tableRequest(t, fixture.engine, rootToken, write.method, path, body)
			}
			assert.Equal(t, http.StatusForbidden, response.Code, response.Body.String())
			assert.Contains(t, response.Body.String(), "SECURITY_PROOF_REQUIRED")
		})
	}
}

func tableActors(t *testing.T, rootID int) (int, *model.User, *model.User) {
	t.Helper()
	adminPassword, err := common.Password2Hash("verification-password")
	require.NoError(t, err)
	admin := &model.User{Username: "verification-admin", Password: adminPassword, Role: common.RoleAdminUser, Status: common.UserStatusEnabled, Group: "default", AuthVersion: 1, AffCode: "verification-admin"}
	ordinary := &model.User{Username: "verification-user", Password: adminPassword, Role: common.RoleCommonUser, Status: common.UserStatusEnabled, Group: "default", AuthVersion: 1, AffCode: "verification-user"}
	require.NoError(t, model.DB.Create(admin).Error)
	require.NoError(t, model.DB.Create(ordinary).Error)
	require.NoError(t, model.PublishUserAuthCache(admin.Id))
	require.NoError(t, model.PublishUserAuthCache(ordinary.Id))
	return rootID, admin, ordinary
}

func tableSession(t *testing.T, userID int, password string) string {
	t.Helper()
	bundle, err := service.CreateLoginSession(userID, "password", "127.0.0.1", fmt.Sprintf("verification-table-%d-%d", userID, len(password)))
	require.NoError(t, err)
	return bundle.AccessToken
}

func rootBrowserToken(t *testing.T, fixture *cpaFixture, rootID int) string {
	t.Helper()
	_ = fixture
	return tableSession(t, rootID, "synthetic-cpa-root-password!")
}
