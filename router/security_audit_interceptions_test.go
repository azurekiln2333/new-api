package router

import (
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/authz"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestSecurityAuditInterceptionsRouteAuthorization exercises the real route
// chain for the C5 interception list, not just the model projection. The list is
// an administrator surface: the trusted AdminAuth + RequirePermission(audit:read)
// middleware decides access, and a personal access token is bounded by the scope
// the route declares. ASVS 5.0.0 V8.2.1 / V8.2.2 / V8.3.1.
func TestSecurityAuditInterceptionsRouteAuthorization(t *testing.T) {
	fixture := setupAdminChannelSurfaceFixture(t)
	require.NoError(t, authz.SetUserPermissions(fixture.adminId, authz.PermissionsMap{
		authz.ResourceAudit: {authz.ActionRead: true},
	}))
	const path = "/api/security-audit/interceptions"

	rule, declared := middleware.AccessTokenRouteRule(http.MethodGet + " " + path)
	require.True(t, declared, "the read must declare its personal access token scope")
	assert.Equal(t, "scope", rule.Kind())
	assert.Equal(t, service.AccessTokenScopeOf(authz.AuditRead), rule.Scope())

	seedSecurityAuditInterceptionLogs(t, fixture)
	var blocked model.InterceptionRecord
	require.NoError(t, fixture.database.Where("request_id = ?", "req-intercept-blocked").Take(&blocked).Error)
	detailPath := path + "/" + strconv.FormatInt(blocked.ID, 10)

	// Audit-read token, distinct from the fixture admin's channel:read token.
	auditPAT := createAdminSurfacePAT(t, fixture.adminId, authz.AuditRead)
	unrelatedPAT := createAdminSurfacePAT(t, fixture.adminId, authz.Permission{Resource: "log", Action: authz.ActionRead})

	for _, test := range []struct {
		name, credential string
		status           int
		code             string
	}{
		{name: "anonymous", status: http.StatusUnauthorized, code: "AUTH_UNAUTHORIZED"},
		{name: "admin session", credential: fixture.adminSession, status: http.StatusOK},
		{name: "admin audit-read PAT", credential: auditPAT, status: http.StatusOK},
		{name: "admin unrelated PAT", credential: unrelatedPAT, status: http.StatusForbidden, code: "ACCESS_TOKEN_SCOPE_DENIED"},
		{name: "ordinary session", credential: fixture.ordinarySession, status: http.StatusForbidden, code: "AUTH_INSUFFICIENT_PRIVILEGE"},
	} {
		t.Run(test.name, func(t *testing.T) {
			response := fixture.request(http.MethodGet, path, test.credential, "")
			require.Equal(t, test.status, response.Code, response.Body.String())
			detail := fixture.request(http.MethodGet, detailPath, test.credential, "")
			require.Equal(t, test.status, detail.Code, detail.Body.String())
			if test.status != http.StatusOK {
				assert.NotContains(t, detail.Body.String(), "req-intercept-blocked")
				assert.Contains(t, response.Body.String(), `"code":"`+test.code+`"`)
				assert.NotContains(t, response.Body.String(), "req-intercept-blocked",
					"a refused caller must not see the interception list")
				return
			}
			assert.Contains(t, response.Body.String(), `"success":true`)
			assert.Contains(t, detail.Body.String(), "req-intercept-blocked")
			assert.Contains(t, detail.Body.String(), `"log":`)
			assert.Contains(t, detail.Header().Get("Cache-Control"), "no-store")
			assert.Contains(t, response.Body.String(), "req-intercept-blocked")
			assert.Contains(t, response.Body.String(), `"kind":"keyword_blocked"`)
			assert.NotContains(t, response.Body.String(), "req-intercept-clean",
				"a clean continue is not an interception")
			cacheDirectives := strings.Split(response.Header().Get("Cache-Control"), ",")
			for i := range cacheDirectives {
				cacheDirectives[i] = strings.TrimSpace(cacheDirectives[i])
			}
			assert.Contains(t, cacheDirectives, "no-store")
		})
	}
}

// TestSecurityAuditInterceptionsKindValidation pins the closed kind filter at the
// HTTP boundary: a typo returns the API's established error envelope, not an
// unfiltered page. ApiErrorMsg intentionally uses HTTP 200 in this project.
func TestSecurityAuditInterceptionsKindValidation(t *testing.T) {
	fixture := setupAdminChannelSurfaceFixture(t)
	require.NoError(t, authz.SetUserPermissions(fixture.adminId, authz.PermissionsMap{
		authz.ResourceAudit: {authz.ActionRead: true},
	}))
	seedSecurityAuditInterceptionLogs(t, fixture)
	const path = "/api/security-audit/interceptions"

	for _, query := range []string{"kind=blocked", "judgment=unknown", "released=maybe", "released=true&released=false"} {
		invalid := fixture.request(http.MethodGet, path+"?"+query, fixture.adminSession, "")
		require.Equal(t, http.StatusOK, invalid.Code, invalid.Body.String())
		assert.Contains(t, invalid.Body.String(), `"success":false`)
		assert.NotContains(t, invalid.Body.String(), "req-intercept-blocked")
	}
	valid := fixture.request(http.MethodGet, path+"?kind=keyword_blocked&judgment=unreviewed&released=false", fixture.adminSession, "")
	require.Equal(t, http.StatusOK, valid.Code, valid.Body.String())
	assert.Contains(t, valid.Body.String(), "req-intercept-blocked")
}

// seedSecurityAuditInterceptionLogs writes one blocked log, one observed log and
// one clean log directly, using the same administrator step source that
// service/log_info_generate.go writes.
func seedSecurityAuditInterceptionLogs(t *testing.T, fixture *adminChannelSurfaceFixture) {
	t.Helper()
	now := common.GetTimestamp()
	blocked := model.NewLogOther()
	blocked.MergeAdmin(map[string]any{"request_plugins": []any{map[string]any{
		"instance": "rp_blocked_words_preset_v1", "name": "Blocked words", "plugin": "request-filter",
		"stage": "ingress", "action": "reject", "hit_action": "reject",
		"findings": []any{map[string]any{"rule": "keywords", "category": "banned-word", "count": 1}},
	}}})
	observed := model.NewLogOther()
	observed.MergeAdmin(map[string]any{"request_plugins": []any{map[string]any{
		"instance": "rp_blocked_words_preset_v1", "name": "Blocked words", "plugin": "request-filter",
		"stage": "ingress", "action": "continue", "hit_action": "observe",
		"findings": []any{map[string]any{"rule": "keywords", "category": "banned-word", "count": 2}},
	}}})
	clean := model.NewLogOther()
	clean.MergeAdmin(map[string]any{"request_plugins": []any{map[string]any{
		"instance": "rp_blocked_words_preset_v1", "name": "Blocked words", "plugin": "request-filter",
		"stage": "ingress", "action": "continue",
	}}})
	for i, row := range []model.Log{
		{UserId: fixture.adminId, Username: "surface-admin", CreatedAt: now - 10, Type: model.LogTypeConsume,
			ModelName: "fixture-model", RequestId: "req-intercept-blocked", Other: blocked.JSONString()},
		{UserId: fixture.adminId, Username: "surface-admin", CreatedAt: now - 20, Type: model.LogTypeConsume,
			ModelName: "fixture-model", RequestId: "req-intercept-observed", Other: observed.JSONString()},
		{UserId: fixture.adminId, Username: "surface-admin", CreatedAt: now - 30, Type: model.LogTypeConsume,
			ModelName: "fixture-model", RequestId: "req-intercept-clean", Other: clean.JSONString()},
	} {
		require.NoError(t, fixture.database.Create(&row).Error, "seed row %d", i)
	}
	require.NoError(t, model.MigrateInterceptionStore())
	require.NoError(t, fixture.database.AutoMigrate(&model.AuditEventOutbox{}))
	require.NoError(t, model.BackfillInterceptions(t.Context()))
}
