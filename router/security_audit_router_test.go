package router

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/service/authz"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// securityAuditRoutes is the registration contract of the security audit API.
// Every entry must exist exactly once on the production router, carry the audit
// read permission and have an explicit access-token scope rule, so a new route
// cannot be added without a scope decision.
var securityAuditRoutes = []struct {
	method     string
	path       string
	permission authz.Permission
	scope      string
}{
	{http.MethodGet, "/api/security-audit/logs", authz.AuditRead, "scope"},
	{http.MethodGet, "/api/security-audit/logs/:event_id", authz.AuditRead, "scope"},
	{http.MethodGet, "/api/security-audit/settings", authz.AuditRead, "scope"},
	{http.MethodGet, "/api/security-audit/chain", authz.AuditRead, "scope"},
	{http.MethodGet, "/api/security-audit/summary", authz.AuditRead, "scope"},
	{http.MethodPost, "/api/security-audit/export", authz.AuditRead, "scope"},
	{http.MethodPost, "/api/security-audit/clear", authz.AuditRead, "scope"},
	{http.MethodPut, "/api/security-audit/settings/retention", authz.AuditRead, "scope"},
}

func TestSecurityAuditRoutesAreRegisteredWithAuditRead(t *testing.T) {
	engine := newAccessTokenScopeTestEngine(t)
	registered := map[string]int{}
	for _, route := range engine.Routes() {
		registered[route.Method+" "+route.Path]++
	}
	for _, route := range securityAuditRoutes {
		key := route.method + " " + route.path
		assert.Equal(t, 1, registered[key], "%s must be registered exactly once by SetApiRouter", key)

		rule, ok := middleware.AccessTokenRouteRule(key)
		require.True(t, ok, "%s needs an access-token scope rule", key)
		assert.Equal(t, route.scope, rule.Kind(), key)
		assert.Equal(t, authz.AuditRead, route.permission, key)
	}
}

func TestSecurityAuditRoutesRejectUnsignedRequests(t *testing.T) {
	engine := newSecurityAuditRouterForTest(t)
	for _, route := range securityAuditRoutes {
		request := httptest.NewRequest(route.method, route.path, strings.NewReader(`{}`))
		request.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		engine.ServeHTTP(response, request)
		assert.Contains(t, []int{http.StatusUnauthorized, http.StatusForbidden}, response.Code,
			"%s %s must reach the auth middleware", route.method, route.path)
		assert.NotContains(t, response.Body.String(), `"success":true`, route.method+" "+route.path)
	}
}

// newSecurityAuditRouterForTest builds the production router without the relay
// and plugin engines; the security audit group does not depend on them.
func newSecurityAuditRouterForTest(t *testing.T) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)
	previousRedis := common.RedisEnabled
	previousGlobal := common.GlobalApiRateLimitEnable
	common.RedisEnabled = false
	common.GlobalApiRateLimitEnable = false
	t.Cleanup(func() {
		common.RedisEnabled = previousRedis
		common.GlobalApiRateLimitEnable = previousGlobal
	})
	engine := gin.New()
	require.NotPanics(t, func() { SetApiRouter(engine) })
	return engine
}
