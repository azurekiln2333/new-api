package router

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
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
	scope      string
}{
	{http.MethodGet, "/api/security-audit/logs", "scope"},
	{http.MethodGet, "/api/security-audit/logs/:event_id", "scope"},
	{http.MethodGet, "/api/security-audit/settings", "scope"},
	{http.MethodGet, "/api/security-audit/chain", "scope"},
	{http.MethodGet, "/api/security-audit/summary", "scope"},
	{http.MethodPost, "/api/security-audit/export", "session"},
	{http.MethodPost, "/api/security-audit/clear", "session"},
	{http.MethodPut, "/api/security-audit/settings/retention", "session"},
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
		if route.scope == "scope" {
			assert.Equal(t, service.AccessTokenScopeOf(authz.AuditRead), rule.Scope(), key)
		} else {
			assert.Empty(t, rule.Scope(), key)
		}
	}
}

func TestSecurityAuditProductionRoutesEnforcePermissionChanges(t *testing.T) {
	fixture := setupAdminChannelSurfaceFixture(t)
	require.NoError(t, fixture.database.Create(&model.AuditLog{
		EventId: "production-audit-event", UserId: fixture.adminId, Username: "surface-admin",
		ActorRole: common.RoleAdminUser, CreatedAt: common.GetTimestamp(),
		Category: model.AuditCategoryOperation, Action: "channel.update", Success: true,
	}).Error)
	for _, granted := range []bool{false, true, false} {
		require.NoError(t, authz.SetUserPermissions(fixture.adminId,
			authz.PermissionsMap{authz.ResourceAudit: {authz.ActionRead: granted}}))
		require.NoError(t, authz.ReloadPolicy())
		for _, route := range securityAuditRoutes {
			if route.method != http.MethodGet {
				continue
			}
			path := strings.ReplaceAll(route.path, ":event_id", "production-audit-event")
			response := fixture.request(route.method, path, fixture.adminSession, "")
			if granted {
				require.Equal(t, http.StatusOK, response.Code, response.Body.String())
				assert.Contains(t, response.Body.String(), `"success":true`)
			} else {
				assert.Equal(t, http.StatusForbidden, response.Code, response.Body.String())
			}
		}
	}
}

func TestSecurityAuditProductionWritesRequireBrowserSession(t *testing.T) {
	fixture := setupAdminChannelSurfaceFixture(t)
	require.NoError(t, fixture.database.Model(&model.User{}).Where("id = ?", fixture.adminId).
		Update("role", common.RoleRootUser).Error)
	rootPAT := createAdminSurfacePAT(t, fixture.adminId, authz.AuditRead)
	for _, route := range securityAuditRoutes {
		if route.method == http.MethodGet {
			continue
		}
		response := fixture.request(route.method, route.path, rootPAT, `{}`)
		require.Equal(t, http.StatusForbidden, response.Code, response.Body.String())
		var result struct {
			Code string `json:"code"`
		}
		require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
		assert.Equal(t, "AUTH_SESSION_REQUIRED", result.Code, route.path)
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
