package router

import (
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/internal/testutil"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/authz"
	"github.com/gin-gonic/gin"
	sqlmysql "github.com/go-sql-driver/mysql"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

// securityAuditRoutes is the registration contract of the security audit API.
// Every entry must exist exactly once on the production router, carry the audit
// read permission and have an explicit access-token scope rule, so a new route
// cannot be added without a scope decision.
var securityAuditRoutes = []struct {
	method string
	path   string
	scope  string
}{
	{http.MethodGet, "/api/security-audit/logs", "scope"},
	{http.MethodGet, "/api/security-audit/logs/:event_id", "scope"},
	{http.MethodGet, "/api/security-audit/settings", "scope"},
	{http.MethodGet, "/api/security-audit/chain", "scope"},
	{http.MethodGet, "/api/security-audit/summary", "scope"},
	{http.MethodPost, "/api/security-audit/export", "session"},
	{http.MethodPost, "/api/security-audit/clear", "session"},
	{http.MethodPost, "/api/security-audit/chain/segment", "session"},
	{http.MethodPut, "/api/security-audit/settings/retention", "session"},
	{http.MethodGet, "/api/security-audit/evidence/:request_id", "session"},
	{http.MethodDelete, "/api/security-audit/evidence/:request_id", "session"},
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
	fixture := setupSecurityAuditProductionFixture(t)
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
			path = strings.ReplaceAll(path, ":request_id", "production-request")
			response := fixture.request(route.method, path, fixture.adminSession, "")
			if strings.Contains(route.path, "/evidence/") {
				// Retained evidence is a root-only surface: an administrator with
				// audit:read is refused regardless of the permission grant.
				assert.Equal(t, http.StatusForbidden, response.Code, response.Body.String())
				continue
			}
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
	fixture := setupSecurityAuditProductionFixture(t)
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

// Keep the existing full SQLite fixture, but use an isolated real engine for
// each external-dialect CI pass without changing other router suites.
func setupSecurityAuditProductionFixture(t *testing.T) *adminChannelSurfaceFixture {
	t.Helper()
	dialect := strings.TrimSpace(os.Getenv("TEST_SECURITY_DIALECT"))
	if dialect == "" || dialect == "sqlite" {
		return setupAdminChannelSurfaceFixture(t)
	}
	require.Contains(t, []string{"mysql", "postgres"}, dialect)
	dsn := os.Getenv("AUDIT_" + strings.ToUpper(dialect) + "_DSN")
	if dsn == "" {
		dsn = os.Getenv("TEST_" + strings.ToUpper(dialect) + "_DSN")
	}
	require.NotEmpty(t, dsn, "the selected security dialect requires its real fixture DSN")
	name := "newapi_security_router_" + strings.ReplaceAll(common.GetUUID(), "-", "")
	var source, isolated gorm.Dialector
	dbType := common.DatabaseTypePostgreSQL
	if dialect == "mysql" {
		config, err := sqlmysql.ParseDSN(dsn)
		require.NoError(t, err)
		require.Equal(t, "tcp", config.Net)
		host, _, err := net.SplitHostPort(config.Addr)
		require.NoError(t, err)
		require.True(t, net.ParseIP(host).IsLoopback(), "database fixtures require loopback")
		source = mysql.Open(dsn)
		config.DBName = name
		isolated = mysql.Open(config.FormatDSN())
		dbType = common.DatabaseTypeMySQL
	} else {
		parsed, err := url.Parse(dsn)
		require.NoError(t, err)
		require.True(t, net.ParseIP(parsed.Hostname()).IsLoopback(), "database fixtures require loopback")
		source = postgres.Open(dsn)
		parsed.Path = "/" + name
		isolated = postgres.Open(parsed.String())
	}
	admin, err := gorm.Open(source, &gorm.Config{})
	require.NoError(t, err)
	adminSQL, err := admin.DB()
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, adminSQL.Close()) })
	create := "CREATE DATABASE " + name
	if dialect == "mysql" {
		create += " CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci"
	}
	require.NoError(t, admin.Exec(create).Error)
	t.Cleanup(func() { assert.NoError(t, admin.Exec("DROP DATABASE "+name).Error) })
	database, err := gorm.Open(isolated, &gorm.Config{})
	require.NoError(t, err)
	connection, err := database.DB()
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, connection.Close()) })
	previousDB, previousLogDB := model.DB, model.LOG_DB
	previousMain, previousLog := common.MainDatabaseType(), common.LogDatabaseType()
	previousRedis, previousCache := common.RedisEnabled, common.MemoryCacheEnabled
	previousMaster, previousGlobal := common.IsMasterNode, common.GlobalApiRateLimitEnable
	previousSecret, previousStable := common.CryptoSecret, common.CryptoSecretStable
	previousSessionSecret := common.SessionSecret
	model.DB, model.LOG_DB = database, database
	common.SetDatabaseTypes(dbType, dbType)
	common.RedisEnabled, common.MemoryCacheEnabled = false, false
	common.IsMasterNode, common.GlobalApiRateLimitEnable = true, false
	common.CryptoSecret, common.CryptoSecretStable = "security-audit-router-secret", true
	common.SessionSecret = "security-audit-router-session-secret"
	t.Cleanup(func() {
		model.DB, model.LOG_DB = previousDB, previousLogDB
		common.SetDatabaseTypes(previousMain, previousLog)
		common.RedisEnabled, common.MemoryCacheEnabled = previousRedis, previousCache
		common.IsMasterNode, common.GlobalApiRateLimitEnable = previousMaster, previousGlobal
		common.CryptoSecret, common.CryptoSecretStable = previousSecret, previousStable
		common.SessionSecret = previousSessionSecret
	})
	require.NoError(t, i18n.Init())
	require.NoError(t, database.AutoMigrate(&model.User{}, &model.UserSession{}, &model.UserAccessToken{},
		&model.CasbinRule{}, &model.AuthzRole{}, &model.Option{}, &model.AuditEventOutbox{}))
	require.NoError(t, model.MigrateAuditLogs())
	require.NoError(t, database.AutoMigrate(&model.Log{}))
	testutil.PrepareSessionSigningKey(t, database)
	require.NoError(t, authz.Init(database))
	user := &model.User{Username: "surface-admin", Password: "password-placeholder", Role: common.RoleAdminUser,
		Status: common.UserStatusEnabled, Group: "default", AffCode: "security-router-aff", AuthVersion: 1}
	require.NoError(t, database.Create(user).Error)
	require.NoError(t, model.PublishUserAuthCache(user.Id))
	bundle, err := service.CreateLoginSession(user.Id, "password", "127.0.0.1", "security-router")
	require.NoError(t, err)
	engine := gin.New()
	SetApiRouter(engine)
	t.Logf("security audit production router database: %s", database.Dialector.Name())
	return &adminChannelSurfaceFixture{engine: engine, database: database, adminId: user.Id, adminSession: bundle.AccessToken}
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
