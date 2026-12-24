package router

import (
	"bytes"
	"context"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/internal/testutil"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/lmfp"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/authz"
	settingConfig "github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/console_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// accessTokenExemptRoutes are /api routes that never reach dashboard
// authentication, so a personal access token has no rule to satisfy there.
var accessTokenExemptRoutes = []string{
	// Anonymous pages and setup.
	"GET /api/setup",
	"POST /api/setup",
	"GET /api/status",
	"GET /api/instance-health",
	"GET /api/uptime/status",
	"GET /api/official-status",
	"GET /api/notice",
	"GET /api/user-agreement",
	"GET /api/privacy-policy",
	"GET /api/about",
	"GET /api/home_page_content",
	"GET /api/ratio_config",
	"GET /api/user/groups",
	// Public key possession lookup has its own IP/key-hash guards, not PAT auth.
	"POST /api/key-usage/lookup",
	// CNB organization registration is called by the CNB platform with its own
	// X-Reg-Token header and per-IP/token rate limits, not by a dashboard user.
	"POST /api/account/cnb/register",
	// Edge node API uses node tokens issued by the handshake, never access tokens.
	"POST /api/edge-node/handshake",
	"GET /api/edge-node/snapshot",
	"POST /api/edge-node/leases",
	"POST /api/edge-node/leases/:lease_id/renew",
	"DELETE /api/edge-node/leases/:lease_id",
	"POST /api/edge-node/usage",

	// Anonymous account entry points.
	"GET /api/verification",
	"GET /api/reset_password",
	"POST /api/user/reset",
	"POST /api/user/register",
	"POST /api/user/invitation/validate",
	"GET /api/user/login/encryption-key",
	"POST /api/user/login",
	"POST /api/user/login/2fa",
	"POST /api/user/login/verify",
	"POST /api/user/login/passkey/begin",
	"POST /api/user/login/passkey/finish",
	"POST /api/user/passkey/login/begin",
	"POST /api/user/passkey/login/finish",
	"GET /api/oauth/wechat",
	"POST /api/oauth/wechat",
	"GET /api/oauth/telegram/login",
	"GET /api/oauth/telegram/bind/:flow_token",

	// Browser session cookie endpoints.
	"POST /api/user/auth/refresh",
	"POST /api/user/auth/logout",

	// Payment callbacks.
	"POST /api/stripe/webhook",
	"POST /api/creem/webhook",
	"POST /api/waffo/webhook",
	"POST /api/waffo-pancake/webhook/:env",
	"GET /api/user/epay/notify",
	"POST /api/user/epay/notify",
	"GET /api/subscription/epay/notify",
	"POST /api/subscription/epay/notify",
	"GET /api/subscription/epay/return",
	"POST /api/subscription/epay/return",

	// API key authentication (TokenAuthReadOnly).
	"GET /api/usage/token/",
	"GET /api/log/token",
}

// accessTokenHelperRoutes are declared through handlePermissionRoute outside
// channelPermissionRoutes.
var accessTokenHelperRoutes = map[string]authz.Permission{
	"GET /api/task_plugin_options": authz.TaskPluginBind,
	"GET /api/audit":               authz.AuditRead,
}

func newAccessTokenScopeTestEngine(t *testing.T) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	// A permission route that is also in the static table panics here.
	require.NotPanics(t, func() {
		SetApiRouter(engine)
		SetDashboardRouter(engine)
		SetRelayRouter(engine)
		SetTaskPluginProtocolRouter(engine)
		SetVideoRouter(engine)
		SetTaskRouter(engine)
	})
	return engine
}

func TestAccessTokenRouteRulesCoverEveryDashboardRoute(t *testing.T) {
	engine := newAccessTokenScopeTestEngine(t)
	exempt := map[string]bool{}
	for _, key := range accessTokenExemptRoutes {
		exempt[key] = true
	}
	registered := map[string]bool{}
	panel := map[string]bool{}
	for _, route := range engine.Routes() {
		if !strings.HasPrefix(route.Path, "/api/") && !strings.HasPrefix(route.Path, "/pg/") {
			continue
		}
		key := route.Method + " " + route.Path
		registered[key] = true
		if !exempt[key] {
			panel[key] = true
		}
	}
	for _, key := range accessTokenExemptRoutes {
		assert.True(t, registered[key], "exempt route %s is no longer registered", key)
	}

	declared := map[string]int{}
	for _, key := range middleware.AccessTokenRouteRuleKeys() {
		declared[key]++
	}
	for key := range panel {
		assert.Equal(t, 1, declared[key], "panel route %s must be declared exactly once", key)
	}
	for key := range declared {
		assert.True(t, panel[key], "declared route %s is not a registered panel route", key)
	}

	permissionRoutes := map[string]authz.Permission{}
	for _, route := range channelPermissionRoutes {
		permissionRoutes[route.method+" "+joinPaths("/api/channel", route.path)] = route.permission
	}
	for key, permission := range accessTokenHelperRoutes {
		permissionRoutes[key] = permission
	}
	for key, permission := range permissionRoutes {
		rule, ok := middleware.AccessTokenRouteRule(key)
		require.True(t, ok, key)
		assert.Equal(t, "scope", rule.Kind(), key)
		assert.Equal(t, service.AccessTokenScopeOf(permission), rule.Scope(), key)
	}
}

func TestDashboardPerfMetricsRequiresAdminReadAccess(t *testing.T) {
	setupRelayRouterTestDB(t)
	// The route is Casbin-guarded (authz.LogRead); seeding the global baselines
	// only happens on a master node, so the fixture turns that on for this test.
	previousMaster := common.IsMasterNode
	common.IsMasterNode = true
	t.Cleanup(func() { common.IsMasterNode = previousMaster })
	require.NoError(t, model.DB.AutoMigrate(&model.CasbinRule{}, &model.AuthzRole{}))
	require.NoError(t, authz.Init(model.DB))
	originalRatios := ratio_setting.GroupRatio2JSONString()
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1,"internal":2}`))
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(originalRatios)) })
	require.NoError(t, model.DB.AutoMigrate(&model.UserAccessToken{}, &model.AuditLog{}, &model.PerfMetric{}))
	require.NoError(t, model.DB.Create(&[]model.PerfMetric{
		{ModelName: "dashboard-public", Group: "default", BucketTs: time.Now().Add(-time.Hour).Unix(), RequestCount: 1, SuccessCount: 1},
		{ModelName: "dashboard-private", Group: "internal", BucketTs: time.Now().Add(-time.Hour).Unix(), RequestCount: 2},
	}).Error)
	engine := gin.New()
	SetApiRouter(engine)
	for _, tc := range []struct {
		name, scope string
		role, want  int
	}{
		{"guest", "", 0, http.StatusUnauthorized},
		{"member", "log:read", common.RoleCommonUser, http.StatusForbidden},
		{"admin-profile", "profile:read", common.RoleAdminUser, http.StatusForbidden},
		{"admin-log", "log:read", common.RoleAdminUser, http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/api/data/perf-metrics/summary", nil)
			if tc.role != 0 {
				user := model.User{Username: tc.name, AffCode: tc.name, Role: tc.role, Group: "default", Status: common.UserStatusEnabled}
				require.NoError(t, model.DB.Create(&user).Error)
				suffix, err := common.GenerateRandomCharsKey(43)
				require.NoError(t, err)
				raw := model.AccessTokenPrefix + suffix
				token := model.UserAccessToken{Name: tc.name, TokenHash: model.AccessTokenFingerprint(raw), TokenHint: model.AccessTokenHint(raw)}
				require.NoError(t, token.SetScopes([]string{tc.scope}))
				require.NoError(t, model.CreateUserAccessToken(user.Id, &token, service.AccessTokenMaxPerUser))
				req.Header.Set("Authorization", "Bearer "+raw)
			}
			recorder := httptest.NewRecorder()
			engine.ServeHTTP(recorder, req)
			assert.Equal(t, tc.want, recorder.Code, recorder.Body.String())
			assert.Contains(t, recorder.Header().Get("Cache-Control"), "no-store")
			if tc.want == http.StatusOK {
				assert.Contains(t, recorder.Body.String(), "dashboard-private", "administrator summary retains all active groups")
			}
		})
	}
}

var panelRateLimitTestIPs atomic.Uint32

// newPanelRateLimitTestEngine registers the real API router with the given GA
// ceiling. A high ceiling leaves the per-scope buckets in charge of the
// assertions; the shared-ceiling test asks for a low one explicitly.
func newPanelRateLimitTestEngine(t *testing.T, redisEnabled bool, globalLimit int) *gin.Engine {
	t.Helper()
	previousRedis, previousRDB := common.RedisEnabled, common.RDB
	previousCritical, previousCount, previousWindow := common.CriticalRateLimitEnable, common.CriticalRateLimitNum, common.CriticalRateLimitDuration
	previousGlobal, previousGlobalCount, previousGlobalWindow := common.GlobalApiRateLimitEnable, common.GlobalApiRateLimitNum, common.GlobalApiRateLimitDuration
	previousTurnstile, previousSecure := common.TurnstileCheckEnabled, common.SessionCookieSecure
	previousRegister, previousPasswordRegister := common.RegisterEnabled, common.PasswordRegisterEnabled
	common.RedisEnabled = redisEnabled
	common.CriticalRateLimitEnable, common.CriticalRateLimitNum, common.CriticalRateLimitDuration = true, 1, 71
	common.GlobalApiRateLimitEnable, common.GlobalApiRateLimitNum, common.GlobalApiRateLimitDuration = true, globalLimit, 73
	common.TurnstileCheckEnabled, common.SessionCookieSecure = false, true
	common.RegisterEnabled, common.PasswordRegisterEnabled = true, true
	t.Cleanup(func() {
		common.RedisEnabled, common.RDB = previousRedis, previousRDB
		common.CriticalRateLimitEnable, common.CriticalRateLimitNum, common.CriticalRateLimitDuration = previousCritical, previousCount, previousWindow
		common.GlobalApiRateLimitEnable, common.GlobalApiRateLimitNum, common.GlobalApiRateLimitDuration = previousGlobal, previousGlobalCount, previousGlobalWindow
		common.TurnstileCheckEnabled, common.SessionCookieSecure = previousTurnstile, previousSecure
		common.RegisterEnabled, common.PasswordRegisterEnabled = previousRegister, previousPasswordRegister
	})
	if redisEnabled {
		server := miniredis.RunT(t)
		client := redis.NewClient(&redis.Options{Addr: server.Addr()})
		require.NoError(t, client.Ping(context.Background()).Err())
		common.RDB = client
		t.Cleanup(func() { require.NoError(t, client.Close()) })
	}
	engine := gin.New()
	require.NoError(t, engine.SetTrustedProxies(nil))
	SetApiRouter(engine)
	return engine
}

func panelRateLimitRequest(engine http.Handler, method, path, ip, body string) *httptest.ResponseRecorder {
	request := httptest.NewRequest(method, path, strings.NewReader(body))
	request.RemoteAddr = ip + ":12345"
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Origin", "http://example.com")
	response := httptest.NewRecorder()
	engine.ServeHTTP(response, request)
	return response
}

func TestPanelCriticalRateLimitLoginAliasesShareAllowance(t *testing.T) {
	for _, redisEnabled := range []bool{false, true} {
		t.Run(fmt.Sprintf("redis=%t", redisEnabled), func(t *testing.T) {
			engine := newPanelRateLimitTestEngine(t, redisEnabled, 100)
			ip := fmt.Sprintf("198.19.0.%d", panelRateLimitTestIPs.Add(1))
			// A rejected credential spends the shared login allowance. A bad
			// password-reset token is the one credential failure that needs no
			// database fixture: the code lookup fails before any query.
			badReset := fmt.Sprintf(`{"email":"panel-login-%d@example.com","token":"wrong-reset-code"}`, panelRateLimitTestIPs.Add(1))
			first := panelRateLimitRequest(engine, http.MethodPost, "/api/user/reset", ip, badReset)
			require.Equal(t, http.StatusOK, first.Code, "the rejected credential reaches the handler")
			assert.Contains(t, first.Body.String(), "invalid or has expired")
			// Every login alternative for the same IP shares the exhausted bucket.
			for _, route := range []struct{ method, path string }{
				{http.MethodPost, "/api/user/login"},
				{http.MethodPost, "/api/user/login/2fa"},
				{http.MethodPost, "/api/user/login/verify"},
				{http.MethodPost, "/api/user/login/passkey/begin"},
				{http.MethodPost, "/api/user/login/passkey/finish"},
				{http.MethodPost, "/api/user/passkey/login/begin"},
				{http.MethodPost, "/api/user/passkey/login/finish"},
				{http.MethodPost, "/api/oauth/state"},
				{http.MethodGet, "/api/oauth/github"},
				{http.MethodGet, "/api/oauth/oidc"},
				{http.MethodGet, "/api/oauth/discord"},
				{http.MethodGet, "/api/oauth/linuxdo"},
				{http.MethodGet, "/api/oauth/telegram"},
				{http.MethodGet, "/api/oauth/wechat"},
				{http.MethodPost, "/api/oauth/wechat"},
				{http.MethodGet, "/api/oauth/telegram/login"},
				{http.MethodGet, "/api/oauth/telegram/bind/unverified-flow"},
				{http.MethodGet, "/api/reset_password"},
				{http.MethodPost, "/api/user/reset"},
			} {
				response := panelRateLimitRequest(engine, route.method, route.path, ip, `{}`)
				assert.Equal(t, http.StatusTooManyRequests, response.Code, route.method+" "+route.path)
				assert.Equal(t, "71", response.Header().Get("Retry-After"))
				assert.JSONEq(t, `{"success":false,"code":"RATE_LIMIT_EXCEEDED","message":"Too many requests","message_key":"Too many requests"}`, response.Body.String())
			}
			// Request validation and successful login flows never spend the bucket.
			otherIP := fmt.Sprintf("198.19.0.%d", panelRateLimitTestIPs.Add(1))
			for attempt := range 5 {
				response := panelRateLimitRequest(engine, http.MethodPost, "/api/user/login/2fa", otherIP, `{}`)
				assert.Equal(t, http.StatusOK, response.Code, "invalid parameters %d is not a rejected credential", attempt+1)
				assert.Contains(t, response.Body.String(), "Invalid parameters")
			}
		})
	}
}

func TestPanelCriticalRateLimitRegistrationAndSessionsAreIndependent(t *testing.T) {
	for _, redisEnabled := range []bool{false, true} {
		t.Run(fmt.Sprintf("redis=%t", redisEnabled), func(t *testing.T) {
			engine := newPanelRateLimitTestEngine(t, redisEnabled, 100)
			ip := fmt.Sprintf("198.19.0.%d", panelRateLimitTestIPs.Add(1))
			for _, route := range []struct {
				method, path, body string
				status             int
			}{
				// Truncated JSON demonstrates the invitation registration route
				// without creating a user, consuming an invitation or querying DB.
				{http.MethodPost, "/api/user/register", `{"invitation_code":"private-invitation"`, http.StatusOK},
			} {
				first := panelRateLimitRequest(engine, route.method, route.path, ip, route.body)
				assert.Equal(t, route.status, first.Code, route.path+" must not use another business scope's count")
				second := panelRateLimitRequest(engine, route.method, route.path, ip, route.body)
				assert.Equal(t, http.StatusTooManyRequests, second.Code, route.path)
				assert.Equal(t, "71", second.Header().Get("Retry-After"))
				assert.NotContains(t, second.Body.String(), "private-invitation")
			}
			// Session maintenance is never IP-limited, even when the cookie is
			// missing or stale: an open tab refreshes on a timer, and the
			// session check itself rejects invalid cookies.
			for attempt := range 30 {
				assert.Equal(t, http.StatusUnauthorized, panelRateLimitRequest(engine, http.MethodPost, "/api/user/auth/refresh", ip, `{}`).Code, "refresh %d", attempt+1)
				assert.Equal(t, http.StatusOK, panelRateLimitRequest(engine, http.MethodPost, "/api/user/auth/logout", ip, `{}`).Code, "logout %d", attempt+1)
			}
			// Request-validation failures are not rejected credentials either.
			for attempt := range 5 {
				assert.Equal(t, http.StatusOK, panelRateLimitRequest(engine, http.MethodPost, "/api/user/login/verify", ip, `{}`).Code, "invalid login verification %d", attempt+1)
			}
			// This public panel-critical read has no database/auth fixture. Its
			// business switch may yield 200 or 403, but never another scope's 429.
			first := panelRateLimitRequest(engine, http.MethodGet, "/api/ratio_config", ip, "")
			assert.Contains(t, []int{http.StatusOK, http.StatusForbidden}, first.Code)
			assert.Equal(t, http.StatusTooManyRequests, panelRateLimitRequest(engine, http.MethodGet, "/api/ratio_config", ip, "").Code)
			// Successful session maintenance is never throttled.
			otherIP := fmt.Sprintf("198.19.0.%d", panelRateLimitTestIPs.Add(1))
			for attempt := range 30 {
				assert.Equal(t, http.StatusOK, panelRateLimitRequest(engine, http.MethodPost, "/api/user/auth/logout", otherIP, `{}`).Code, "successful logout %d", attempt+1)
			}
		})
	}
}

func TestPanelCriticalRateLimitScopesStillShareGlobalAPICeiling(t *testing.T) {
	for _, redisEnabled := range []bool{false, true} {
		t.Run(fmt.Sprintf("redis=%t", redisEnabled), func(t *testing.T) {
			engine := newPanelRateLimitTestEngine(t, redisEnabled, 3)
			ip := fmt.Sprintf("198.19.0.%d", panelRateLimitTestIPs.Add(1))
			// Registration, a failed refresh and a request-validation answer
			// each spend one anonymous GA request. Every other scope, session
			// maintenance included, shares that same ceiling.
			assert.Equal(t, http.StatusOK, panelRateLimitRequest(engine, http.MethodPost, "/api/user/register", ip, `{}`).Code)
			assert.Equal(t, http.StatusUnauthorized, panelRateLimitRequest(engine, http.MethodPost, "/api/user/auth/refresh", ip, `{}`).Code)
			assert.Equal(t, http.StatusOK, panelRateLimitRequest(engine, http.MethodPost, "/api/user/login/verify", ip, `{}`).Code)
			response := panelRateLimitRequest(engine, http.MethodPost, "/api/user/login", ip, `{}`)
			assert.Equal(t, http.StatusTooManyRequests, response.Code)
			assert.Equal(t, "73", response.Header().Get("Retry-After"), "the outer GA cap is not bypassed by changing business scopes")
		})
	}
}

func TestAccessTokenCatalogCoversEveryPermission(t *testing.T) {
	catalog := service.AccessTokenCatalog(1, common.RoleRootUser)
	scopes := map[string]bool{}
	resources := map[string]int{}
	for _, group := range catalog {
		for _, resource := range group.Resources {
			resources[resource.Resource]++
			for _, action := range resource.Actions {
				scopes[resource.Resource+":"+action.Action] = true
			}
		}
	}
	for _, permission := range authz.AllPermissions() {
		assert.True(t, scopes[service.AccessTokenScopeOf(permission)], "root catalog lacks %s", service.AccessTokenScopeOf(permission))
	}
	for resource, count := range resources {
		assert.Equal(t, 1, count, "resource %s appears in more than one catalog entry", resource)
	}
}

func TestAccessTokenVerificationScopesAreAllListed(t *testing.T) {
	files, err := filepath.Glob("../service/*.go")
	require.NoError(t, err)
	fileSet := token.NewFileSet()
	var scopes []string
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		parsed, err := parser.ParseFile(fileSet, file, nil, 0)
		require.NoError(t, err)
		for _, declaration := range parsed.Decls {
			general, ok := declaration.(*ast.GenDecl)
			if !ok || general.Tok != token.CONST {
				continue
			}
			for _, spec := range general.Specs {
				value := spec.(*ast.ValueSpec)
				for i, name := range value.Names {
					if !strings.HasPrefix(name.Name, "VerificationScope") || i >= len(value.Values) {
						continue
					}
					literal, ok := value.Values[i].(*ast.BasicLit)
					require.True(t, ok, name.Name)
					scope, err := strconv.Unquote(literal.Value)
					require.NoError(t, err)
					scopes = append(scopes, scope)
				}
			}
		}
	}
	require.NotEmpty(t, scopes)
	for _, scope := range scopes {
		_, listed := service.AccessTokenVerificationScope(scope)
		assert.True(t, listed, "verification scope %s has no access token rule", scope)
	}
}

// adminChannelSurfaceFixture holds one isolated database plus the real routers,
// so the dashboard guards below run through production middleware only.
type adminChannelSurfaceFixture struct {
	engine          *gin.Engine
	database        *gorm.DB
	channelId       int
	adminId         int
	ordinaryId      int
	adminSession    string
	adminPAT        string
	ordinarySession string
}

func setupAdminChannelSurfaceFixture(t *testing.T) *adminChannelSurfaceFixture {
	t.Helper()
	gin.SetMode(gin.TestMode)
	require.NoError(t, i18n.Init())

	previousDB, previousLogDB := model.DB, model.LOG_DB
	previousMainType, previousLogType := common.MainDatabaseType(), common.LogDatabaseType()
	previousMaster, previousRedis, previousSecret := common.IsMasterNode, common.RedisEnabled, common.SessionSecret
	previousCache := common.MemoryCacheEnabled
	previousSQLitePath := common.SQLitePath
	// Claim the temp dir before registering the cleanup below: t.Cleanup runs
	// LIFO and t.TempDir removes its tree in its own late cleanup, so the
	// restore/close must be registered after it to run before the removal.
	taskDir := t.TempDir()
	common.OptionMapRWMutex.Lock()
	previousOptions := common.OptionMap
	common.OptionMap = make(map[string]string)
	common.OptionMapRWMutex.Unlock()
	// Drain asynchronous raw writes before restoring globals or closing the
	// temp handle, so their final SQL cannot escape into the next fixture.
	var tempDB *gorm.DB
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
		err := model.FlushLogRequestRawWriter(ctx)
		cancel()
		require.NoError(t, err, "raw request writers must finish before database restoration")
		model.DB, model.LOG_DB = previousDB, previousLogDB
		common.SetMainDatabaseType(previousMainType)
		common.SetLogDatabaseType(previousLogType)
		common.IsMasterNode, common.RedisEnabled, common.SessionSecret = previousMaster, previousRedis, previousSecret
		common.MemoryCacheEnabled = previousCache
		common.SQLitePath = previousSQLitePath
		common.OptionMapRWMutex.Lock()
		common.OptionMap = previousOptions
		common.OptionMapRWMutex.Unlock()
		if tempDB != nil && tempDB != previousDB {
			if sqlDB, err := tempDB.DB(); err == nil {
				_ = sqlDB.Close()
			}
		}
	})
	// A private temp file per test keeps these rows away from every other
	// fixture, and an empty Option table keeps channel budgeting inactive.
	// Every flag InitDB consults is set before it runs, so an ambient value can
	// neither activate budgeting nor skip the reserved-column setup.
	common.SQLitePath = common.SQLiteDSN(filepath.Join(taskDir, "admin-channel-surface.db"))
	t.Setenv("SQL_DSN", "local")
	t.Setenv("LOG_SQL_DSN", "")
	t.Setenv("CHANNEL_BUDGET_ENABLED", "false")
	common.IsMasterNode, common.RedisEnabled, common.MemoryCacheEnabled = true, false, false
	common.SessionSecret = "admin-channel-surface-test-secret"
	// InitDB reads the activation marker during startup, so seed the Option
	// table on the same file first.
	seed, err := gorm.Open(sqlite.Open(common.SQLitePath), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, seed.AutoMigrate(&model.Option{}))
	seedSQL, err := seed.DB()
	require.NoError(t, err)
	require.NoError(t, seedSQL.Close())
	require.NoError(t, model.InitDB())
	database := model.DB
	tempDB = database
	model.LOG_DB = database
	testutil.PrepareSessionSigningKey(t, database)
	require.NoError(t, database.AutoMigrate(&model.User{}, &model.UserSession{}, &model.UserAccessToken{}, &model.Option{},
		&model.CasbinRule{}, &model.AuthzRole{}, &model.Channel{}, &model.Ability{}, &model.AuditLog{}, &model.Log{}, &model.Token{}))
	require.NoError(t, model.EnsureLegacyAccessTokenRetireAt(time.Now().Unix()))
	require.NoError(t, authz.Init(database))

	admin := &model.User{Username: "surface-admin", Password: "password-placeholder", Role: common.RoleAdminUser,
		Status: common.UserStatusEnabled, Group: "default", AffCode: "surface-admin-aff", AuthVersion: 1}
	require.NoError(t, database.Create(admin).Error)
	ordinary := &model.User{Username: "surface-ordinary", Password: "password-placeholder", Role: common.RoleCommonUser,
		Status: common.UserStatusEnabled, Group: "default", AffCode: "surface-ordinary-aff", AuthVersion: 1}
	require.NoError(t, database.Create(ordinary).Error)

	adminBundle, err := service.CreateLoginSession(admin.Id, "password", "127.0.0.1", "admin-channel-surface")
	require.NoError(t, err)
	ordinaryBundle, err := service.CreateLoginSession(ordinary.Id, "password", "127.0.0.1", "admin-channel-surface")
	require.NoError(t, err)

	channel := &model.Channel{Name: "surface-channel", Type: constant.ChannelTypeOpenAI, Key: "sk-surface-fixture",
		Models: "fixture-model", Group: "default", Status: common.ChannelStatusEnabled}
	require.NoError(t, channel.Insert())

	engine := gin.New()
	require.NoError(t, engine.SetTrustedProxies(nil))
	// The real registration path keeps AdminAuth, RequirePermission and the
	// access-token route rules exactly as production declares them.
	SetApiRouter(engine)
	SetRelayRouter(engine)

	return &adminChannelSurfaceFixture{engine: engine, database: database, channelId: channel.Id,
		adminId: admin.Id, ordinaryId: ordinary.Id,
		adminSession: adminBundle.AccessToken, adminPAT: createAdminSurfacePAT(t, admin.Id, authz.ChannelRead),
		ordinarySession: ordinaryBundle.AccessToken}
}

func createAdminSurfacePAT(t *testing.T, userID int, permissions ...authz.Permission) string {
	t.Helper()
	suffix, err := common.GenerateRandomCharsKey(43)
	require.NoError(t, err)
	raw := model.AccessTokenPrefix + suffix
	scopes := make([]string, 0, len(permissions))
	for _, permission := range permissions {
		scopes = append(scopes, service.AccessTokenScopeOf(permission))
	}
	token := &model.UserAccessToken{Name: "surface token", TokenHash: model.AccessTokenFingerprint(raw), TokenHint: model.AccessTokenHint(raw)}
	require.NoError(t, token.SetScopes(scopes))
	require.NoError(t, model.CreateUserAccessToken(userID, token, service.AccessTokenMaxPerUser))
	return raw
}

func (f *adminChannelSurfaceFixture) request(method, path, credential, body string) *httptest.ResponseRecorder {
	request := httptest.NewRequest(method, path, strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	if credential != "" {
		request.Header.Set("Authorization", "Bearer "+credential)
	}
	response := httptest.NewRecorder()
	f.engine.ServeHTTP(response, request)
	return response
}

// Managed proxy surfaces use the production RootAuth/PAT/cache chain, not a
// manually injected role context. Every new endpoint is independently denied.
func TestManagedProxyRootOnlyRoutesRejectAnonymousUserAdminAndPAT(t *testing.T) {
	fixture := setupAdminChannelSurfaceFixture(t)
	t.Setenv("CRYPTO_SECRET", "synthetic-proxy-router-key")
	root := &model.User{Username: "proxy-root", Password: "password-placeholder", Role: common.RoleRootUser,
		Status: common.UserStatusEnabled, Group: "default", AffCode: "proxy-root-aff", AuthVersion: 1}
	require.NoError(t, fixture.database.Create(root).Error)
	rootPAT := createAdminSurfacePAT(t, root.Id, authz.Permission{Resource: "option", Action: authz.ActionWrite})
	for _, route := range []struct{ method, path string }{
		{http.MethodGet, "/api/proxy/"}, {http.MethodGet, "/api/proxy/1"}, {http.MethodGet, "/api/proxy/1/accounts"},
		{http.MethodGet, "/api/proxy/1/stats"}, {http.MethodPost, "/api/proxy/"}, {http.MethodPut, "/api/proxy/1"},
		{http.MethodDelete, "/api/proxy/1"}, {http.MethodPost, "/api/proxy/batch/create"}, {http.MethodPost, "/api/proxy/batch/delete"},
		{http.MethodPost, "/api/proxy/1/test"}, {http.MethodPost, "/api/proxy/1/quality"},
		{http.MethodPost, "/api/proxy/export"}, {http.MethodPost, "/api/proxy/import"},
		{http.MethodGet, "/api/proxy/subscriptions"}, {http.MethodPost, "/api/proxy/subscriptions/import"},
		{http.MethodGet, "/api/proxy/subscriptions/1/nodes"}, {http.MethodPost, "/api/proxy/nodes/1/enable"},
		{http.MethodGet, "/api/proxy/mihomo"}, {http.MethodPut, "/api/proxy/mihomo"}, {http.MethodPost, "/api/proxy/mihomo/sync"},
	} {
		for _, credential := range []string{"", fixture.ordinarySession, fixture.adminSession, rootPAT} {
			response := fixture.request(route.method, route.path, credential, `{"password":"synthetic-never-echo","url":"https://subscription.invalid/?token=synthetic-never-echo"}`)
			status := http.StatusForbidden
			if credential == "" {
				status = http.StatusUnauthorized
			}
			assert.Equal(t, status, response.Code, route.method+" "+route.path+": "+response.Body.String())
			assert.Contains(t, response.Header().Get("Cache-Control"), "no-store", route.path)
			assert.NotContains(t, response.Body.String(), "synthetic-never-echo")
		}
	}
}

func TestManagedProxyRootCRUDRequiresSingleUseBoundProofAndKeepsSecretsWriteOnly(t *testing.T) {
	fixture := setupAdminChannelSurfaceFixture(t)
	t.Setenv("CRYPTO_SECRET", "synthetic-proxy-router-key")
	previousLogin, previousEncryption := common.PasswordLoginEnabled, common.PasswordLoginEncryptionEnabled
	common.PasswordLoginEnabled, common.PasswordLoginEncryptionEnabled = true, false
	t.Cleanup(func() {
		common.PasswordLoginEnabled, common.PasswordLoginEncryptionEnabled = previousLogin, previousEncryption
	})
	password, err := common.Password2Hash("Synthetic-Proxy-Root-Password!")
	require.NoError(t, err)
	root := &model.User{Username: "proxy-crud-root", Password: password, Role: common.RoleRootUser,
		Status: common.UserStatusEnabled, Group: "default", AffCode: "proxy-crud-root-aff", AuthVersion: 1}
	require.NoError(t, fixture.database.Create(root).Error)
	bundle, err := service.CreateLoginSession(root.Id, "password", "127.0.0.1", "proxy-crud")
	require.NoError(t, err)
	const input = `{"name":"Synthetic proxy","protocol":"http","host":"proxy.invalid","port":8080,"username":"synthetic-user","password":"synthetic-router-password"}`
	response := fixture.request(http.MethodPost, "/api/proxy/", bundle.AccessToken, input)
	require.Equal(t, http.StatusForbidden, response.Code, response.Body.String())
	assert.Contains(t, response.Body.String(), "SECURITY_PROOF_REQUIRED")
	proofResponse := fixture.request(http.MethodPost, "/api/verify", bundle.AccessToken,
		`{"scope":"proxy.manage","context":{"action":"create","ids":[]},"method":"password","password":"Synthetic-Proxy-Root-Password!"}`)
	require.Equal(t, http.StatusOK, proofResponse.Code, proofResponse.Body.String())
	var proof struct {
		Success bool `json:"success"`
		Data    struct {
			Token string `json:"proof_token"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(proofResponse.Body.Bytes(), &proof))
	require.True(t, proof.Success, proofResponse.Body.String())
	require.NotEmpty(t, proof.Data.Token)
	request := httptest.NewRequest(http.MethodPost, "/api/proxy/", strings.NewReader(input))
	request.Header.Set("Authorization", "Bearer "+bundle.AccessToken)
	request.Header.Set("X-Security-Proof", proof.Data.Token)
	response = httptest.NewRecorder()
	fixture.engine.ServeHTTP(response, request)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	var created struct {
		Success bool `json:"success"`
		Data    struct {
			ID                 int  `json:"id"`
			PasswordConfigured bool `json:"password_configured"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &created))
	require.True(t, created.Success, response.Body.String())
	require.Positive(t, created.Data.ID)
	assert.True(t, created.Data.PasswordConfigured)
	assert.NotContains(t, response.Body.String(), "synthetic-router-password")
	for _, path := range []string{"/api/proxy/", "/api/proxy/" + strconv.Itoa(created.Data.ID)} {
		read := fixture.request(http.MethodGet, path, bundle.AccessToken, "")
		require.Equal(t, http.StatusOK, read.Code, read.Body.String())
		assert.NotContains(t, read.Body.String(), "synthetic-router-password")
		assert.Contains(t, read.Header().Get("Cache-Control"), "no-store")
	}
	request = httptest.NewRequest(http.MethodPost, "/api/proxy/", strings.NewReader(input))
	request.Header.Set("Authorization", "Bearer "+bundle.AccessToken)
	request.Header.Set("X-Security-Proof", proof.Data.Token)
	response = httptest.NewRecorder()
	fixture.engine.ServeHTTP(response, request)
	assert.Equal(t, http.StatusForbidden, response.Code)
	assert.Contains(t, response.Body.String(), "SECURITY_PROOF_CONSUMED")
	var events []model.AuditEventOutbox
	require.NoError(t, fixture.database.Where("action = ?", "proxy.create").Find(&events).Error)
	require.Len(t, events, 1)
	encoded, err := common.Marshal(events)
	require.NoError(t, err)
	assert.NotContains(t, string(encoded), "synthetic-router-password")
	assert.NotContains(t, string(encoded), proof.Data.Token)
}

var accountOAuthRateLimitUsers atomic.Uint32

func setupAccountOAuthRateLimitFixture(t *testing.T, redisEnabled bool, criticalLimit, globalLimit int) (*adminChannelSurfaceFixture, string) {
	t.Helper()
	previousCritical, previousCriticalLimit, previousCriticalWindow := common.CriticalRateLimitEnable, common.CriticalRateLimitNum, common.CriticalRateLimitDuration
	previousGlobal, previousGlobalLimit, previousGlobalWindow := common.GlobalApiRateLimitEnable, common.GlobalApiRateLimitNum, common.GlobalApiRateLimitDuration
	previousRDB := common.RDB
	common.CriticalRateLimitEnable, common.CriticalRateLimitNum, common.CriticalRateLimitDuration = true, criticalLimit, 71
	common.GlobalApiRateLimitEnable, common.GlobalApiRateLimitNum, common.GlobalApiRateLimitDuration = true, globalLimit, 73
	t.Cleanup(func() {
		common.CriticalRateLimitEnable, common.CriticalRateLimitNum, common.CriticalRateLimitDuration = previousCritical, previousCriticalLimit, previousCriticalWindow
		common.GlobalApiRateLimitEnable, common.GlobalApiRateLimitNum, common.GlobalApiRateLimitDuration = previousGlobal, previousGlobalLimit, previousGlobalWindow
		common.RDB = previousRDB
	})
	fixture := setupAdminChannelSurfaceFixture(t)
	// The in-memory per-user limiter survives a private SQLite fixture. Give
	// each run a distinct authenticated user ID instead of sharing its bucket.
	rootID := 1000000 + int(accountOAuthRateLimitUsers.Add(1))
	root := &model.User{Id: rootID, Username: fmt.Sprintf("oauth-rate-limit-root-%d", rootID), Password: "password-placeholder",
		Role: common.RoleRootUser, Status: common.UserStatusEnabled, Group: "default",
		AffCode: fmt.Sprintf("oauth-rate-limit-root-aff-%d", rootID), AuthVersion: 1}
	require.NoError(t, fixture.database.Create(root).Error)
	bundle, err := service.CreateLoginSession(root.Id, "password", "127.0.0.1", root.Username)
	require.NoError(t, err)
	if redisEnabled {
		server := miniredis.RunT(t)
		client := redis.NewClient(&redis.Options{Addr: server.Addr()})
		require.NoError(t, client.Ping(t.Context()).Err())
		common.RDB, common.RedisEnabled = client, true
		t.Cleanup(func() { require.NoError(t, client.Close()) })
	}
	// Register again after selecting the limiter backend, using the same real
	// SetApiRouter entry point and the authoritative database/session fixture.
	fixture.engine = gin.New()
	require.NoError(t, fixture.engine.SetTrustedProxies(nil))
	SetApiRouter(fixture.engine)
	return fixture, bundle.AccessToken
}

func accountOAuthRateLimitRequest(engine http.Handler, method, path, ip, token, body string) *httptest.ResponseRecorder {
	request := httptest.NewRequest(method, path, strings.NewReader(body))
	request.RemoteAddr = ip + ":12345"
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("Origin", "http://example.com")
	response := httptest.NewRecorder()
	engine.ServeHTTP(response, request)
	return response
}

func TestAccountOAuthPollingDoesNotSpendWriteCriticalLimits(t *testing.T) {
	for _, redisEnabled := range []bool{false, true} {
		t.Run(fmt.Sprintf("redis=%t", redisEnabled), func(t *testing.T) {
			t.Setenv("SESSION_SECRET", "oauth-rate-limit-session-secret")
			t.Setenv("CRYPTO_SECRET", "oauth-rate-limit-crypto-secret")
			fixture, token := setupAccountOAuthRateLimitFixture(t, redisEnabled, 2, 100)
			ip := fmt.Sprintf("198.19.1.%d", panelRateLimitTestIPs.Add(1))

			start := accountOAuthRateLimitRequest(fixture.engine, http.MethodPost, "/api/account/oauth/start", ip, token,
				"{\"provider\":\"anthropic\",\"method\":\"pkce\"}")
			require.Equal(t, http.StatusOK, start.Code, start.Body.String())
			var startResponse struct {
				Data struct {
					FlowID string `json:"flow_id"`
				} `json:"data"`
			}
			require.NoError(t, common.Unmarshal(start.Body.Bytes(), &startResponse))
			require.NotEmpty(t, startResponse.Data.FlowID)

			for range 5 {
				poll := accountOAuthRateLimitRequest(fixture.engine, http.MethodPost, "/api/account/oauth/poll", ip, token,
					"{\"flow_id\":\""+startResponse.Data.FlowID+"\"}")
				require.Equal(t, http.StatusOK, poll.Code, poll.Body.String())
				assert.Contains(t, poll.Body.String(), "\"status\":\"awaiting_authorization\"")
			}

			// A malformed callback is rejected by OAuth flow validation after the real
			// handler is reached. The signed-in root console stays exempt from the
			// critical and global API buckets (R95).
			complete := accountOAuthRateLimitRequest(fixture.engine, http.MethodPost, "/api/account/oauth/complete", ip, token,
				"{\"flow_id\":\""+startResponse.Data.FlowID+"\",\"code\":\"synthetic-code\",\"state\":\"wrong-state\"}")
			require.Equal(t, http.StatusBadRequest, complete.Code, complete.Body.String())
			assert.Contains(t, complete.Body.String(), "ACCOUNT_OAUTH_INVALID")
		})
	}
}

func TestRootConsoleIgnoresGlobalAPICeiling(t *testing.T) {
	for _, redisEnabled := range []bool{false, true} {
		t.Run(fmt.Sprintf("redis=%t", redisEnabled), func(t *testing.T) {
			t.Setenv("SESSION_SECRET", "oauth-global-rate-limit-session-secret")
			t.Setenv("CRYPTO_SECRET", "oauth-global-rate-limit-crypto-secret")
			fixture, token := setupAccountOAuthRateLimitFixture(t, redisEnabled, 2, 2)
			ip := fmt.Sprintf("198.19.3.%d", panelRateLimitTestIPs.Add(1))

			start := accountOAuthRateLimitRequest(fixture.engine, http.MethodPost, "/api/account/oauth/start", ip, token,
				"{\"provider\":\"anthropic\",\"method\":\"pkce\"}")
			require.Equal(t, http.StatusOK, start.Code, start.Body.String())
			var startResponse struct {
				Data struct {
					FlowID string `json:"flow_id"`
				} `json:"data"`
			}
			require.NoError(t, common.Unmarshal(start.Body.Bytes(), &startResponse))
			require.NotEmpty(t, startResponse.Data.FlowID)

			// The global API ceiling is far below this request count; the
			// signed-in root console stays unaffected (R95).
			for range 10 {
				poll := accountOAuthRateLimitRequest(fixture.engine, http.MethodPost, "/api/account/oauth/poll", ip, token,
					"{\"flow_id\":\""+startResponse.Data.FlowID+"\"}")
				require.Equal(t, http.StatusOK, poll.Code, poll.Body.String())
			}
		})
	}
}

func TestTokenListRoutesAcceptOwnTokensAndRequireAPITokenReadForAll(t *testing.T) {
	fixture := setupAdminChannelSurfaceFixture(t)
	require.NoError(t, fixture.database.Create(&model.Token{UserId: fixture.adminId, Name: "admin-key", Key: "admin-key-route-1", Status: common.TokenStatusEnabled, ExpiredTime: -1}).Error)
	require.NoError(t, fixture.database.Create(&model.Token{UserId: fixture.ordinaryId, Name: "ordinary-key", Key: "ordinary-key-route-1", Status: common.TokenStatusEnabled, ExpiredTime: -1}).Error)
	root := &model.User{Username: "token-root", Password: "password-placeholder", Role: common.RoleRootUser,
		Status: common.UserStatusEnabled, Group: "default", AffCode: "token-root-aff", AuthVersion: 1}
	require.NoError(t, fixture.database.Create(root).Error)
	require.NoError(t, fixture.database.Create(&model.Token{UserId: root.Id, Name: "root-key", Key: "root-key-route-1", Status: common.TokenStatusEnabled, ExpiredTime: -1}).Error)
	rootBundle, err := service.CreateLoginSession(root.Id, "password", "127.0.0.1", "token-root")
	require.NoError(t, err)
	adminOwnPAT := createAdminSurfacePAT(t, fixture.adminId, authz.Permission{Resource: "api_key", Action: authz.ActionRead})
	adminAllPAT := createAdminSurfacePAT(t, fixture.adminId, authz.Permission{Resource: "api_key", Action: authz.ActionRead}, authz.APITokenRead)
	adminAPITokenOnlyPAT := createAdminSurfacePAT(t, fixture.adminId, authz.APITokenRead)
	adminNoPermission := &model.User{Username: "token-admin-no-read", Password: "password-placeholder", Role: common.RoleSupport,
		Status: common.UserStatusEnabled, Group: "default", AffCode: "token-admin-no-read-aff", AuthVersion: 1}
	require.NoError(t, fixture.database.Create(adminNoPermission).Error)
	require.NoError(t, authz.SetUserPermissions(adminNoPermission.Id, authz.PermissionsMap{authz.ResourceAPIToken: {authz.ActionRead: false}}))
	noReadBundle, err := service.CreateLoginSession(adminNoPermission.Id, "password", "127.0.0.1", "token-admin-no-read")
	require.NoError(t, err)
	for _, path := range []string{"/api/token/?p=1&size=10", "/api/token/search?keyword=%25key%25&p=1&size=10"} {
		t.Run(path, func(t *testing.T) {
			own := fixture.request(http.MethodGet, path, adminOwnPAT, "")
			require.Equal(t, http.StatusOK, own.Code, own.Body.String())
			assert.Contains(t, own.Body.String(), "admin-key")
			assert.NotContains(t, own.Body.String(), "ordinary-key")
			assert.NotContains(t, own.Body.String(), "root-key")
			assert.NotContains(t, own.Body.String(), `"username"`)

			all := fixture.request(http.MethodGet, path+"&scope=all", adminAllPAT, "")
			require.Equal(t, http.StatusOK, all.Code, all.Body.String())
			assert.Contains(t, all.Body.String(), `"username":"surface-ordinary"`)
			assert.Contains(t, all.Body.String(), `"username":"token-root"`)

			denied := fixture.request(http.MethodGet, path+"&scope=all", adminOwnPAT, "")
			assert.Equal(t, http.StatusForbidden, denied.Code, denied.Body.String())
			assert.Contains(t, denied.Body.String(), `"code":"ACCESS_TOKEN_SCOPE_DENIED"`)

			baseDenied := fixture.request(http.MethodGet, path, adminAPITokenOnlyPAT, "")
			assert.Equal(t, http.StatusForbidden, baseDenied.Code, baseDenied.Body.String())

			rootOwn := fixture.request(http.MethodGet, path, rootBundle.AccessToken, "")
			require.Equal(t, http.StatusOK, rootOwn.Code, rootOwn.Body.String())
			assert.Contains(t, rootOwn.Body.String(), "root-key")
			assert.NotContains(t, rootOwn.Body.String(), "admin-key")
			assert.NotContains(t, rootOwn.Body.String(), `"username"`)

			rootAll := fixture.request(http.MethodGet, path+"&scope=all", rootBundle.AccessToken, "")
			require.Equal(t, http.StatusOK, rootAll.Code, rootAll.Body.String())
			assert.Contains(t, rootAll.Body.String(), `"username":"surface-ordinary"`)
			assert.Contains(t, rootAll.Body.String(), `"username":"surface-admin"`)

			adminOwn := fixture.request(http.MethodGet, path, fixture.adminSession, "")
			require.Equal(t, http.StatusOK, adminOwn.Code, adminOwn.Body.String())
			assert.Contains(t, adminOwn.Body.String(), "admin-key")
			assert.NotContains(t, adminOwn.Body.String(), "ordinary-key")

			adminAll := fixture.request(http.MethodGet, path+"&scope=all", fixture.adminSession, "")
			require.Equal(t, http.StatusOK, adminAll.Code, adminAll.Body.String())
			assert.Contains(t, adminAll.Body.String(), `"username":"surface-ordinary"`)

			noReadOwn := fixture.request(http.MethodGet, path, noReadBundle.AccessToken, "")
			assert.Equal(t, http.StatusOK, noReadOwn.Code, noReadOwn.Body.String())
			noReadAll := fixture.request(http.MethodGet, path+"&scope=all", noReadBundle.AccessToken, "")
			assert.Equal(t, http.StatusForbidden, noReadAll.Code, noReadAll.Body.String())

			ordinary := fixture.request(http.MethodGet, path, fixture.ordinarySession, "")
			require.Equal(t, http.StatusOK, ordinary.Code, ordinary.Body.String())
			assert.Contains(t, ordinary.Body.String(), "ordinary-key")
			assert.NotContains(t, ordinary.Body.String(), "admin-key")
			ordinaryAll := fixture.request(http.MethodGet, path+"&scope=all", fixture.ordinarySession, "")
			assert.Equal(t, http.StatusForbidden, ordinaryAll.Code, ordinaryAll.Body.String())

			invalid := fixture.request(http.MethodGet, path+"&scope=global", fixture.adminSession, "")
			assert.Contains(t, invalid.Body.String(), `"success":false`)
			assert.NotContains(t, invalid.Body.String(), `"items"`)
		})
	}
}

func TestSiteUsageSummaryRequiresAdminAndLogReadScope(t *testing.T) {
	fixture := setupAdminChannelSurfaceFixture(t)
	const path = "/api/data/site-summary"
	rule, declared := middleware.AccessTokenRouteRule(http.MethodGet + " " + path)
	require.True(t, declared)
	assert.Equal(t, "scope", rule.Kind())
	assert.Equal(t, service.AccessTokenScopeOf(authz.LogRead), rule.Scope())
	require.NoError(t, fixture.database.Create(&model.QuotaData{CreatedAt: 1100, Quota: 17, TokenUsed: 19, Count: 2}).Error)
	logPAT := createAdminSurfacePAT(t, fixture.adminId, authz.LogRead)
	usagePAT := createAdminSurfacePAT(t, fixture.adminId, authz.Permission{Resource: "usage", Action: authz.ActionRead})
	ordinaryLogPAT := createAdminSurfacePAT(t, fixture.ordinaryId, authz.LogRead)
	const query = "?start_timestamp=1000&end_timestamp=2000"
	// Populate the summary cache before checking every denied credential, so
	// cached aggregates cannot bypass current account or token authorization.
	allowed := fixture.request(http.MethodGet, path+query, logPAT, "")
	require.Equal(t, http.StatusOK, allowed.Code, allowed.Body.String())
	assert.Contains(t, allowed.Body.String(), `"quota":17`)
	for _, test := range []struct {
		name, credential string
		status           int
	}{
		{name: "anonymous", status: http.StatusUnauthorized},
		{name: "ordinary session", credential: fixture.ordinarySession, status: http.StatusForbidden},
		{name: "ordinary log PAT", credential: ordinaryLogPAT, status: http.StatusForbidden},
		{name: "admin personal usage PAT", credential: usagePAT, status: http.StatusForbidden},
		{name: "admin unrelated PAT", credential: fixture.adminPAT, status: http.StatusForbidden},
	} {
		t.Run(test.name, func(t *testing.T) {
			response := fixture.request(http.MethodGet, path+query, test.credential, "")
			assert.Equal(t, test.status, response.Code, response.Body.String())
			assert.NotContains(t, response.Body.String(), `"last_24h"`)
		})
	}
	admin := fixture.request(http.MethodGet, path+query, fixture.adminSession, "")
	assert.Equal(t, http.StatusOK, admin.Code, admin.Body.String())
	assert.Contains(t, admin.Body.String(), `"quota":17`)
	require.NoError(t, fixture.database.Model(&model.UserAccessToken{}).
		Where("token_hash = ?", model.AccessTokenFingerprint(logPAT)).
		Update("expires_at", common.GetTimestamp()-1).Error)
	expired := fixture.request(http.MethodGet, path+query, logPAT, "")
	assert.Equal(t, http.StatusUnauthorized, expired.Code, expired.Body.String())
	assert.Contains(t, expired.Body.String(), "ACCESS_TOKEN_EXPIRED")
	assert.NotContains(t, expired.Body.String(), `"last_24h"`)
}

// Every registered credential-store route uses the real production middleware,
// including no-store headers on authentication and role denials (ASVS 5.0.0
// 8.2.1–8.2.3/8.3.1). A hidden menu is not authorization.
func TestReviewTokenPickerRootRoute(t *testing.T) {
	fixture := setupAdminChannelSurfaceFixture(t)
	require.NoError(t, fixture.database.AutoMigrate(&model.Token{}))
	root := &model.User{Username: "review-route-root", Role: common.RoleRootUser, Status: common.UserStatusEnabled, Group: "default", AffCode: "review-route-root", AuthVersion: 1}
	require.NoError(t, fixture.database.Create(root).Error)
	bundle, err := service.CreateLoginSession(root.Id, "password", "127.0.0.1", "review-route-root")
	require.NoError(t, err)
	token := &model.Token{UserId: root.Id, Name: "route-review", Key: "SyntheticRouteReviewKey1234567890", RemainQuota: 10}
	require.NoError(t, token.Insert())
	for _, tc := range []struct {
		credential string
		status     int
	}{{"", http.StatusUnauthorized}, {fixture.adminSession, http.StatusForbidden}, {bundle.AccessToken, http.StatusOK}} {
		res := fixture.request(http.MethodGet, "/api/request_plugin/review_tokens?p=1&page_size=1", tc.credential, "")
		require.Equal(t, tc.status, res.Code, res.Body.String())
		assert.Contains(t, res.Header().Get("Cache-Control"), "no-store")
		assert.NotContains(t, res.Body.String(), token.Key)
		assert.Equal(t, tc.status == http.StatusOK, strings.Contains(res.Body.String(), token.Name))
	}
}

func TestAccountRoutesRequireUncachedLiveRootSessions(t *testing.T) {
	previousGlobal, previousCritical := common.GlobalApiRateLimitEnable, common.CriticalRateLimitEnable
	common.GlobalApiRateLimitEnable, common.CriticalRateLimitEnable = false, false
	t.Cleanup(func() {
		common.GlobalApiRateLimitEnable, common.CriticalRateLimitEnable = previousGlobal, previousCritical
	})
	fixture := setupAdminChannelSurfaceFixture(t)
	t.Setenv("CRYPTO_SECRET", "synthetic-route-account-key")
	account, err := model.CreateAccount(t.Context(), model.AccountInput{
		Name: common.GetPointer("synthetic-private-account-name"), Platform: common.GetPointer("anthropic"), Type: common.GetPointer("oauth"),
		Credentials: map[string]common.RawMessage{"access_token": common.RawMessage(`"synthetic-route-access"`), "refresh_token": common.RawMessage(`"synthetic-route-refresh"`)},
	})
	require.NoError(t, err)
	root := &model.User{Username: "accounts-route-root", Password: "password-placeholder", Role: common.RoleRootUser,
		Status: common.UserStatusEnabled, Group: "default", AffCode: "accounts-route-root-aff", AuthVersion: 1}
	require.NoError(t, fixture.database.Create(root).Error)
	bundle, err := service.CreateLoginSession(root.Id, "password", "127.0.0.1", "accounts-route-root")
	require.NoError(t, err)
	rootPAT := createAdminSurfacePAT(t, root.Id, authz.Permission{Resource: "option", Action: authz.ActionRead})
	metadataRoutes := []struct{ method, path string }{
		{http.MethodGet, "/api/account/credentials"},
		{http.MethodGet, "/api/account/groups"},
		{http.MethodPatch, "/api/account/credentials/metadata"},
	}
	registered := make(map[string]bool)
	for _, route := range fixture.engine.Routes() {
		registered[route.Method+" "+route.Path] = true
	}
	for _, route := range metadataRoutes {
		key := route.method + " " + route.path
		rule, declared := middleware.AccessTokenRouteRule(key)
		require.True(t, declared, "%s must explicitly reject personal and legacy access tokens", key)
		assert.Equal(t, "session", rule.Kind(), key)
		assert.True(t, registered[key], "%s must be registered on the real router", key)
	}
	routes := []gin.RouteInfo{}
	for _, route := range fixture.engine.Routes() {
		// The CNB registration callback authenticates with the X-Reg-Token header
		// rather than a console session, so it has its own contract below.
		if strings.HasPrefix(route.Path, "/api/account/") && route.Path != "/api/account/cnb/register" {
			routes = append(routes, route)
		}
	}
	require.NotEmpty(t, routes, "exercise the actual account routes, never a duplicate test registration")
	for _, route := range routes {
		for _, actor := range []struct {
			name, credential string
			status           int
		}{
			{"anonymous", "", http.StatusUnauthorized},
			{"ordinary user", fixture.ordinarySession, http.StatusForbidden},
			{"non-root administrator", fixture.adminSession, http.StatusForbidden},
			{"root personal access token", rootPAT, http.StatusForbidden},
		} {
			t.Run(route.Method+" "+route.Path+"/"+actor.name, func(t *testing.T) {
				path := strings.ReplaceAll(route.Path, ":id", strconv.Itoa(account.Id))
				if route.Path == "/api/account/export" {
					path += "?ids=" + strconv.Itoa(account.Id)
				}
				response := fixture.request(route.Method, path, actor.credential, `{"ids":[`+strconv.Itoa(account.Id)+`],"credentials":{"access_token":"synthetic-request-secret"}}`)
				assert.Equal(t, actor.status, response.Code, response.Body.String())
				assert.Contains(t, response.Header().Get("Cache-Control"), "no-store")
				assert.Equal(t, "no-cache", response.Header().Get("Pragma"))
				assert.Equal(t, "0", response.Header().Get("Expires"))
				for _, secret := range []string{account.Name, "synthetic-route-access", "synthetic-route-refresh", "synthetic-request-secret", account.Credentials, "credentials_masked"} {
					assert.NotContains(t, response.Body.String(), secret)
				}
			})
		}
	}
	allowed := fixture.request(http.MethodGet, "/api/account/", bundle.AccessToken, "")
	require.Equal(t, http.StatusOK, allowed.Code, allowed.Body.String())
	assert.Contains(t, allowed.Body.String(), account.Name)
	assert.Contains(t, allowed.Header().Get("Cache-Control"), "no-store")
	for _, route := range metadataRoutes {
		body := ""
		switch route.method {
		case http.MethodPatch:
			encoded, err := common.Marshal(map[string]any{
				"items": []model.AccountMetadataIdentity{{Kind: "local", AccountID: account.Id}}, "pinned": true,
			})
			require.NoError(t, err)
			body = string(encoded)
		}
		response := fixture.request(route.method, route.path, bundle.AccessToken, body)
		require.Equal(t, http.StatusOK, response.Code, route.method+" "+route.path+": "+response.Body.String())
		assert.Contains(t, response.Header().Get("Cache-Control"), "no-store")
	}
	storedMetadata, err := model.GetAccount(t.Context(), account.Id)
	require.NoError(t, err)
	assert.True(t, storedMetadata.Pinned)
	assert.Equal(t, account.Credentials, storedMetadata.Credentials, "metadata-only writes must retain encrypted credentials")
	assert.Equal(t, account.Priority, storedMetadata.Priority, "metadata-only writes must not edit scheduler priority")
	assert.Equal(t, account.Status, storedMetadata.Status)
	assert.Equal(t, account.Name, storedMetadata.Name)
	require.NoError(t, fixture.database.Model(root).Update("role", common.RoleAdminUser).Error)
	require.NoError(t, model.PublishUserAuthCache(root.Id))
	denied := fixture.request(http.MethodGet, "/api/account/", bundle.AccessToken, "")
	assert.Equal(t, http.StatusForbidden, denied.Code, "a previously issued root session cannot retain root access after demotion")
	assert.Contains(t, denied.Header().Get("Cache-Control"), "no-store")
	assert.NotContains(t, denied.Body.String(), account.Name)

	// The CNB registration callback is a machine endpoint keyed on X-Reg-Token;
	// without the header a session bearer cannot reach it either.
	register := fixture.request(http.MethodPost, "/api/account/cnb/register", bundle.AccessToken, `{}`)
	assert.Equal(t, http.StatusUnauthorized, register.Code, register.Body.String())
	assert.Contains(t, register.Header().Get("Cache-Control"), "no-store")
}

func TestAccountCredentialFileRoutesDenyUnverifiedAndOversizedRequests(t *testing.T) {
	previousGlobal, previousCritical := common.GlobalApiRateLimitEnable, common.CriticalRateLimitEnable
	common.GlobalApiRateLimitEnable, common.CriticalRateLimitEnable = false, false
	t.Cleanup(func() {
		common.GlobalApiRateLimitEnable, common.CriticalRateLimitEnable = previousGlobal, previousCritical
	})
	fixture := setupAdminChannelSurfaceFixture(t)
	t.Setenv("CRYPTO_SECRET", "synthetic-credential-route-key")
	root := &model.User{Username: "credential-route-root", Password: "password-placeholder", Role: common.RoleRootUser,
		Status: common.UserStatusEnabled, Group: "default", AffCode: "credential-route-root-aff", AuthVersion: 1}
	require.NoError(t, fixture.database.Create(root).Error)
	bundle, err := service.CreateLoginSession(root.Id, "password", "127.0.0.1", "credential-route-root")
	require.NoError(t, err)
	identity, err := service.ParseAccessToken(bundle.AccessToken)
	require.NoError(t, err)
	rootPAT := createAdminSurfacePAT(t, root.Id, authz.Permission{Resource: "option", Action: authz.ActionRead})
	for _, route := range []struct {
		method, path string
		// Import is the daily credential-refresh path: a live root browser
		// session is sufficient, so an unproved request reaches the body
		// parser instead of stopping at a step-up gate. Exporting plaintext
		// credentials keeps the step-up requirement.
		importWithoutProof bool
	}{
		{http.MethodPost, "/api/account/import/credentials?source=cliproxy-auth-files", true},
		{http.MethodGet, "/api/account/export/credentials?source=cliproxy-auth-files&ids=1", false},
	} {
		for _, actor := range []struct {
			name, credential string
			status           int
		}{
			{"anonymous", "", http.StatusUnauthorized},
			{"ordinary user", fixture.ordinarySession, http.StatusForbidden},
			{"non-root administrator", fixture.adminSession, http.StatusForbidden},
			{"root personal access token", rootPAT, http.StatusForbidden},
			{"root without proof", bundle.AccessToken, http.StatusForbidden},
		} {
			expected := actor.status
			if route.importWithoutProof && actor.name == "root without proof" {
				expected = http.StatusBadRequest
			}
			response := fixture.request(route.method, route.path, actor.credential, `{"credentials":"synthetic-route-denial-secret"}`)
			assert.Equal(t, expected, response.Code, route.method+" "+route.path+" "+actor.name+": "+response.Body.String())
			assert.Contains(t, response.Header().Get("Cache-Control"), "no-store")
			assert.Equal(t, "no-cache", response.Header().Get("Pragma"))
			assert.Equal(t, "0", response.Header().Get("Expires"))
			assert.NotContains(t, response.Body.String(), "synthetic-route-denial-secret")
			if actor.name == "root without proof" {
				if route.importWithoutProof {
					assert.NotContains(t, response.Body.String(), "SECURITY_PROOF_REQUIRED")
				} else {
					assert.Contains(t, response.Body.String(), "SECURITY_PROOF_REQUIRED")
				}
			}
		}
	}
	_, before, err := model.ListAccounts(t.Context(), model.AccountFilter{}, 0, 100)
	require.NoError(t, err)
	for _, scenario := range []struct {
		name, query, payload string
		count, status        int
	}{
		{"missing source", "", `{"type":"codex","access_token":"synthetic-limit-secret"}`, 1, http.StatusBadRequest},
		{"unknown source", "?source=unknown", `{"type":"codex","access_token":"synthetic-limit-secret"}`, 1, http.StatusBadRequest},
		{"duplicate source", "?source=cliproxy-auth-files&source=codearts2api", `{}`, 1, http.StatusBadRequest},
		{"unsupported producer", "?source=platform2api-snapshot", `{"items":[]}`, 1, http.StatusNotImplemented},
		{"too many files", "?source=cliproxy-auth-files", `{"type":"codex","access_token":"synthetic-limit-secret"}`, 101, http.StatusRequestEntityTooLarge},
		{"file exceeds one MiB", "?source=cliproxy-auth-files", strings.Repeat(" ", (1<<20)+1), 1, http.StatusRequestEntityTooLarge},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			var body bytes.Buffer
			writer := multipart.NewWriter(&body)
			for i := range scenario.count {
				part, err := writer.CreateFormFile("files", fmt.Sprintf("credential-%03d.json", i))
				require.NoError(t, err)
				_, err = io.WriteString(part, scenario.payload)
				require.NoError(t, err)
			}
			require.NoError(t, writer.Close())
			binding, err := service.BindVerificationOperation(service.VerificationOperation{
				Scope: service.VerificationScopeAccountManage, Context: []byte(`{"action":"import-credentials","ids":[]}`),
			})
			require.NoError(t, err)
			proof, _, err := service.IssueSecurityProof(identity, service.VerificationMethodPassword, binding)
			require.NoError(t, err)
			request := httptest.NewRequest(http.MethodPost, "/api/account/import/credentials"+scenario.query, &body)
			request.Header.Set("Authorization", "Bearer "+bundle.AccessToken)
			request.Header.Set("X-Security-Proof", proof)
			request.Header.Set("Content-Type", writer.FormDataContentType())
			response := httptest.NewRecorder()
			fixture.engine.ServeHTTP(response, request)
			assert.Equal(t, scenario.status, response.Code, response.Body.String())
			assert.Contains(t, response.Header().Get("Cache-Control"), "no-store")
			assert.Equal(t, "no-cache", response.Header().Get("Pragma"))
			assert.Equal(t, "0", response.Header().Get("Expires"))
			assert.NotContains(t, response.Body.String(), "synthetic-limit-secret")
			assert.NotContains(t, response.Body.String(), proof)
			_, after, err := model.ListAccounts(t.Context(), model.AccountFilter{}, 0, 100)
			require.NoError(t, err)
			assert.Equal(t, before, after, "source and transport limits reject before any account write")
		})
	}
}

func TestMonitoringAndUsageVerificationRequireAuthorizedSessions(t *testing.T) {
	fixture := setupAdminChannelSurfaceFixture(t)
	monitorPaths := []string{"/api/log/errors", "/api/log/errors/" + strings.Repeat("a", 64)}
	logPAT := createAdminSurfacePAT(t, fixture.adminId, authz.LogRead)
	for _, path := range monitorPaths {
		for _, credential := range []string{fixture.ordinarySession, logPAT} {
			response := fixture.request(http.MethodGet, path, credential, "")
			assert.Equal(t, http.StatusForbidden, response.Code, response.Body.String())
		}
		response := fixture.request(http.MethodGet, path, "", "")
		assert.Equal(t, http.StatusUnauthorized, response.Code, response.Body.String())
		response = fixture.request(http.MethodGet, path, fixture.adminSession, "")
		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
		assert.Contains(t, response.Body.String(), `"success":true`)
		assert.Equal(t, "no-store", response.Header().Get("Cache-Control"))
	}
	require.NoError(t, authz.SetUserPermissions(fixture.adminId, authz.PermissionsMap{authz.ResourceLog: {authz.ActionRead: false}}))
	for _, path := range monitorPaths {
		response := fixture.request(http.MethodGet, path, fixture.adminSession, "")
		assert.Equal(t, http.StatusForbidden, response.Code, response.Body.String())
	}
	// An explicitly granted ordinary account still cannot cross AdminAuth.
	require.NoError(t, authz.SetUserPermissions(fixture.ordinaryId, authz.PermissionsMap{authz.ResourceLog: {authz.ActionRead: true}}))
	response := fixture.request(http.MethodGet, monitorPaths[0], fixture.ordinarySession, "")
	assert.Equal(t, http.StatusForbidden, response.Code, response.Body.String())

	root := &model.User{Username: "monitor-root", Password: "password-placeholder", Role: common.RoleRootUser,
		Status: common.UserStatusEnabled, Group: "default", AffCode: "monitor-root-aff", AuthVersion: 1}
	require.NoError(t, fixture.database.Create(root).Error)
	bundle, err := service.CreateLoginSession(root.Id, "password", "127.0.0.1", "monitor-root")
	require.NoError(t, err)
	rootPAT := createAdminSurfacePAT(t, root.Id, authz.Permission{Resource: "ops", Action: authz.ActionWrite})
	const verificationPath = "/api/system/tasks/usage-statistics-verify"
	for _, credential := range []string{fixture.ordinarySession, fixture.adminSession, rootPAT} {
		response := fixture.request(http.MethodPost, verificationPath, credential, `{}`)
		assert.Equal(t, http.StatusForbidden, response.Code, response.Body.String())
	}
	for _, invalid := range []struct{ query, body string }{
		{"?target_timestamp=0", ""}, {"?target_timestamp=1&target_timestamp=2", ""},
		{"?target_timestamp=%ZZ", ""}, {"?target_timestamp=%", ""},
		{"?target_timestamp%ZZ=1", ""}, {"?target_timestamp=1;ignored=2", ""},
		{"?target_timestamp=1&ignored=%ZZ", ""}, {"?target_timestamp=1&ignored=2;extra=3", ""},
		{"?target_timestamp=1", `{"target_timestamp":2}`}, {"", `{"target_timestamp":null}`},
		{"", `{"target_timestamp":1.5}`}, {"", `{"unexpected":true}`},
	} {
		response := fixture.request(http.MethodPost, verificationPath+invalid.query, bundle.AccessToken, invalid.body)
		assert.Equal(t, http.StatusBadRequest, response.Code, response.Body.String())
		var verificationCount int64
		require.NoError(t, fixture.database.Model(&model.SystemTask{}).Where("type = ?", model.SystemTaskTypeUsageStatisticsVerify).Count(&verificationCount).Error)
		assert.Zero(t, verificationCount, "invalid query %q and body %q must not enqueue a verification", invalid.query, invalid.body)
	}
	var before int64
	require.NoError(t, fixture.database.Model(&model.SystemTask{}).Count(&before).Error)
	response = fixture.request(http.MethodPost, verificationPath, bundle.AccessToken, `{}`)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	assert.Contains(t, response.Body.String(), `"success":true`)
	assert.Contains(t, response.Body.String(), `"type":"usage_statistics_verify"`)
	var tasks []model.SystemTask
	require.NoError(t, fixture.database.Where("type = ?", model.SystemTaskTypeUsageStatisticsVerify).Find(&tasks).Error)
	require.Len(t, tasks, 1)
	var after int64
	require.NoError(t, fixture.database.Model(&model.SystemTask{}).Count(&after).Error)
	assert.Equal(t, before+1, after, "the authorized call only enqueues one verification")
	response = fixture.request(http.MethodPost, verificationPath, bundle.AccessToken, `{}`)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	require.NoError(t, fixture.database.Model(&model.SystemTask{}).Count(&after).Error)
	assert.Equal(t, before+1, after, "an active verification is reused")
}

// TestAdminChannelSurfaceRejectsOrdinaryCredentials pins the authorization of
// every surface that exposes the administrator's channel fingerprint, the
// channel list and the single-channel test path. ASVS 5.0.0 V8.2.1/V8.2.2 and
// V8.3.1: the trusted middleware must enforce the rule, so a console user or a
// personal access token cannot reach the handler no matter what the frontend
// hides.
func TestAdminChannelSurfaceRejectsOrdinaryCredentials(t *testing.T) {
	fixture := setupAdminChannelSurfaceFixture(t)
	id := strconv.Itoa(fixture.channelId)
	routes := []struct{ method, path, body string }{
		{http.MethodGet, "/api/channel/", ""},
		{http.MethodGet, "/api/channel/" + id, ""},
		{http.MethodPost, "/api/channel/" + id + "/fingerprint", `{"model":"fixture-model"}`},
		{http.MethodGet, "/api/channel/" + id + "/fingerprint/unknown-job", ""},
		{http.MethodPost, "/api/channel/" + id + "/fingerprint/unknown-job/cancel", ""},
		{http.MethodGet, "/api/channel/test/" + id, ""},
		{http.MethodGet, "/pg/channels?group=default", ""},
	}

	// A browser session of an ordinary user is rejected by the role guard.
	for _, route := range routes {
		response := fixture.request(route.method, route.path, fixture.ordinarySession, route.body)
		assert.Equal(t, http.StatusForbidden, response.Code, route.method+" "+route.path)
		assert.Contains(t, response.Body.String(), `"code":"AUTH_INSUFFICIENT_PRIVILEGE"`, route.method+" "+route.path)
		assert.NotContains(t, response.Body.String(), "sk-surface-fixture", route.method+" "+route.path)
		assert.NotContains(t, response.Body.String(), "fixture-model", route.method+" "+route.path)
	}

	// A personal access token only carries the scopes its owner granted, and
	// those scopes never exceed the account's own permissions. This token holds
	// a real personal scope (profile:read) rather than a channel scope.
	profilePAT := createAdminSurfacePAT(t, fixture.ordinaryId, authz.Permission{Resource: "profile", Action: authz.ActionRead})
	require.Contains(t, middleware.AccessTokenRouteRuleKeys(), "GET /api/user/self", "the personal scope belongs to a declared route")
	profileRoute := fixture.request(http.MethodGet, "/api/user/self", profilePAT, "")
	require.Equal(t, http.StatusOK, profileRoute.Code, "the personal scope is valid on its own route: %s", profileRoute.Body.String())
	for _, route := range routes {
		response := fixture.request(route.method, route.path, profilePAT, route.body)
		assert.Equal(t, http.StatusForbidden, response.Code, route.method+" "+route.path)
		assert.NotContains(t, response.Body.String(), "fixture-model", route.method+" "+route.path)
	}

	// A scoped token cannot grant a permission its owner lacks: the same token
	// is refused even though the channel scope is declared on the route.
	channelScopedForOrdinary := createAdminSurfacePAT(t, fixture.ordinaryId, authz.ChannelRead)
	for _, path := range []string{"/api/channel/", "/api/channel/" + id, "/pg/channels?group=default"} {
		response := fixture.request(http.MethodGet, path, channelScopedForOrdinary, "")
		assert.Equal(t, http.StatusForbidden, response.Code, path)
		assert.NotContains(t, response.Body.String(), "fixture-model", path)
	}

	// A real ordinary session proves the fixture is valid: the same account
	// discovers its own allowed groups and models.
	groups := fixture.request(http.MethodGet, "/api/user/self/groups", fixture.ordinarySession, "")
	require.Equal(t, http.StatusOK, groups.Code, groups.Body.String())
	assert.Contains(t, groups.Body.String(), `"default"`)
	models := fixture.request(http.MethodGet, "/api/user/models", fixture.ordinarySession, "")
	require.Equal(t, http.StatusOK, models.Code, models.Body.String())
	assert.Contains(t, models.Body.String(), "fixture-model")
	assert.NotContains(t, models.Body.String(), "sk-surface-fixture")

	// A console request that forges a channel selection in the body is refused
	// before distribution, so the pin cannot be smuggled in by the payload.
	forged := fixture.request(http.MethodPost, "/pg/chat/completions", fixture.ordinarySession,
		`{"model":"fixture-model","group":"default","channel_id":`+id+`,"messages":[{"role":"user","content":"hi"}]}`)
	assert.Equal(t, http.StatusForbidden, forged.Code, forged.Body.String())
	assert.Contains(t, forged.Body.String(), i18n.T(nil, i18n.MsgAuthChannelSelectForbidden))
}

// TestAdminChannelReadTokenCannotOperate pins scope intersection for an
// administrator: a channel:read token lists channels but cannot start, read or
// cancel a fingerprint run, which needs the channel operate scope.
func TestAdminChannelReadTokenCannotOperate(t *testing.T) {
	fixture := setupAdminChannelSurfaceFixture(t)
	id := strconv.Itoa(fixture.channelId)

	read := fixture.request(http.MethodGet, "/api/channel/"+id, fixture.adminPAT, "")
	require.Equal(t, http.StatusOK, read.Code, read.Body.String())

	for _, route := range []struct{ method, path, body string }{
		{http.MethodPost, "/api/channel/" + id + "/fingerprint", `{"model":"fixture-model"}`},
		{http.MethodGet, "/api/channel/" + id + "/fingerprint/unknown-job", ""},
		{http.MethodPost, "/api/channel/" + id + "/fingerprint/unknown-job/cancel", ""},
	} {
		response := fixture.request(route.method, route.path, fixture.adminPAT, route.body)
		assert.Equal(t, http.StatusForbidden, response.Code, route.method+" "+route.path)
		assert.Contains(t, response.Body.String(), `"code":"ACCESS_TOKEN_SCOPE_DENIED"`, route.method+" "+route.path)
	}

	// The role still authorises the operate routes; only the token's narrowing
	// scope stops it, so the same request from the admin session is allowed.
	operatePAT := createAdminSurfacePAT(t, fixture.adminId, authz.ChannelOperate)
	jobRead := fixture.request(http.MethodGet, "/api/channel/"+id+"/fingerprint/unknown-job", operatePAT, "")
	require.Equal(t, http.StatusNotFound, jobRead.Code, jobRead.Body.String())
}

// TestAdminChannelSurfaceAdmitsOnlyAuthorizedAdmins proves the guards above are
// authorisation, not a broken fixture: an administrator reaches the handlers,
// and a model token is still not a dashboard credential.
func TestAdminChannelSurfaceAdmitsOnlyAuthorizedAdmins(t *testing.T) {
	fixture := setupAdminChannelSurfaceFixture(t)
	id := strconv.Itoa(fixture.channelId)

	list := fixture.request(http.MethodGet, "/api/channel/", fixture.adminSession, "")
	require.Equal(t, http.StatusOK, list.Code, list.Body.String())
	assert.Contains(t, list.Body.String(), `"success":true`)
	assert.NotContains(t, list.Body.String(), "sk-surface-fixture")

	channelRead := fixture.request(http.MethodGet, "/api/channel/"+id, fixture.adminPAT, "")
	require.Equal(t, http.StatusOK, channelRead.Code, channelRead.Body.String())
	assert.Contains(t, channelRead.Body.String(), "fixture-model")

	// Reaching the handler is proven without starting paid work: an unknown job
	// id is answered by the handler, while the guard would have rejected the
	// request before it ran.
	jobRead := fixture.request(http.MethodGet, "/api/channel/"+id+"/fingerprint/unknown-job", fixture.adminSession, "")
	require.Equal(t, http.StatusNotFound, jobRead.Code, jobRead.Body.String())
	assert.Contains(t, jobRead.Body.String(), `"success":false`)

	// A model token is never a dashboard credential and cannot reach the same
	// surface through the panel routes.
	ordinaryToken := &model.Token{UserId: fixture.adminId, Key: "surface-model-token-key", Name: "surface-model-token",
		Status: common.TokenStatusEnabled, ExpiredTime: -1, UnlimitedQuota: true, Group: "default"}
	require.NoError(t, ordinaryToken.Insert())
	for _, path := range []string{"/api/channel/", "/api/channel/" + id + "/fingerprint/unknown-job", "/pg/channels?group=default"} {
		response := fixture.request(http.MethodGet, path, ordinaryToken.Key, "")
		assert.Equal(t, http.StatusUnauthorized, response.Code, path)
		assert.NotContains(t, response.Body.String(), "fixture-model", path)
	}
}

// TestFingerprintManualReplyUsesExistingScorerWithoutPaidRequests exercises the
// HTTP contract without referring to implementation symbols introduced later.
// ASVS 5.0.0 V8.2.1, V8.2.2 and V8.3.1: existing role, operate scope and preview
// ownership remain enforced by the real route and trusted service boundary.
func TestFingerprintManualReplyUsesExistingScorerWithoutPaidRequests(t *testing.T) {
	fixture := setupAdminChannelSurfaceFixture(t)
	var upstreamCalls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamCalls.Add(1)
		w.WriteHeader(http.StatusTeapot)
	}))
	t.Cleanup(upstream.Close)
	require.NoError(t, fixture.database.Model(&model.Channel{}).Where("id = ?", fixture.channelId).Update("base_url", upstream.URL).Error)
	otherChannel := &model.Channel{Name: "manual-other-channel", Type: constant.ChannelTypeOpenAI,
		Key: "manual-other-fixture-key\nmanual-other-second-key", Models: "fixture-model", Group: "default", Status: common.ChannelStatusEnabled,
		ChannelInfo: model.ChannelInfo{IsMultiKey: true, MultiKeySize: 2}}
	require.NoError(t, otherChannel.Insert())
	otherAdmin := &model.User{Username: "manual-other-admin", Password: "password-placeholder", Role: common.RoleAdminUser,
		Status: common.UserStatusEnabled, Group: "default", AffCode: "manual-other-admin-aff", AuthVersion: 1}
	require.NoError(t, fixture.database.Create(otherAdmin).Error)
	otherBundle, err := service.CreateLoginSession(otherAdmin.Id, "password", "127.0.0.1", "manual-other-admin")
	require.NoError(t, err)
	operatePAT := createAdminSurfacePAT(t, fixture.adminId, authz.ChannelOperate)
	basePath := "/api/channel/" + strconv.Itoa(fixture.channelId) + "/fingerprint"
	previewResponse := fixture.request(http.MethodPost, basePath+"/preview", fixture.adminSession, `{"model":"fixture-model","count":3}`)
	require.Equal(t, http.StatusOK, previewResponse.Code, previewResponse.Body.String())
	var preview struct {
		Success bool                       `json:"success"`
		Data    service.FingerprintPreview `json:"data"`
	}
	require.NoError(t, common.Unmarshal(previewResponse.Body.Bytes(), &preview))
	require.True(t, preview.Success, previewResponse.Body.String())
	require.Len(t, preview.Data.Probes, 3)

	var beforeUser model.User
	var beforeChannel model.Channel
	require.NoError(t, fixture.database.First(&beforeUser, fixture.adminId).Error)
	require.NoError(t, fixture.database.First(&beforeChannel, fixture.channelId).Error)
	var logsBefore, eventsBefore int64
	require.NoError(t, fixture.database.Model(&model.Log{}).Where("channel_id = ? AND type = ?", fixture.channelId, model.LogTypeConsume).Count(&logsBefore).Error)
	require.NoError(t, fixture.database.Model(&model.UsageEvent{}).Where("channel_id = ?", fixture.channelId).Count(&eventsBefore).Error)
	payload := map[string]any{
		"preview_id": preview.Data.PreviewID, "model": "fixture-model", "count": 3,
		"probe_id": preview.Data.Probes[0].ID, "text": "300 7 298 9", "expected_revision": 0,
	}
	type manualEnvelope struct {
		Success bool                   `json:"success"`
		Message string                 `json:"message"`
		Data    service.FingerprintJob `json:"data"`
	}
	var accepted manualEnvelope
	expectedReplies := make([]lmfp.Reply, 0, len(preview.Data.Probes))
	for index, sample := range preview.Data.Probes {
		// An explicit model-shaped sequence exercises the pinned offline scorer;
		// it is not randomness, a performance loop or an upstream response.
		numbers := make([]string, sample.ExpectedCount)
		for i := range numbers {
			if i%2 == 0 {
				numbers[i] = strconv.Itoa(300 - (i+index)%30)
			} else {
				numbers[i] = strconv.Itoa(5 + (i+index)%20)
			}
		}
		text := strings.Join(numbers, " ")
		require.LessOrEqual(t, utf8.RuneCountInString(text), 4096)
		payload["probe_id"], payload["text"] = sample.ID, text
		payload["expected_revision"] = index
		encoded, err := common.Marshal(payload)
		require.NoError(t, err)
		response := fixture.request(http.MethodPost, basePath+"/reply", fixture.adminSession, string(encoded))
		require.Equal(t, http.StatusOK, response.Code, "R39 manual replies must reach the authenticated local scorer: %s", response.Body.String())
		require.NoError(t, common.Unmarshal(response.Body.Bytes(), &accepted))
		require.True(t, accepted.Success, "R39 manual scoring must accept the original preview sample: %s", response.Body.String())
		require.NotEmpty(t, accepted.Data.ID)
		assert.Equal(t, fixture.channelId, accepted.Data.ChannelID)
		assert.Equal(t, index+1, accepted.Data.Revision)
		assert.Equal(t, 3, accepted.Data.RequestBudget)
		assert.Equal(t, 24000, accepted.Data.TokenBudget)
		assert.Zero(t, accepted.Data.RequestsUsed, "manual scoring must not dispatch a paid request")
		assert.Zero(t, accepted.Data.TokensUsed, "manual text never becomes billable token usage")
		require.Len(t, accepted.Data.Probes, 3)
		assert.Equal(t, sample.Prompt, accepted.Data.Probes[index].Prompt)
		assert.Equal(t, text, accepted.Data.Probes[index].Output)
		assert.Equal(t, sample.ExpectedCount, accepted.Data.Probes[index].ParsedCount)
		assert.Zero(t, accepted.Data.Probes[index].Attempt)
		assert.Zero(t, upstreamCalls.Load(), "manual scoring must never invoke the configured provider")
		expectedReplies = append(expectedReplies, lmfp.Reply{Text: text, ExpectedCount: sample.ExpectedCount})
	}
	detector, err := lmfp.Load(t.Context(), lmfp.Options{})
	require.NoError(t, err)
	expected, err := detector.Analyze(expectedReplies)
	require.NoError(t, err)
	require.NotNil(t, accepted.Data.Analysis)
	assert.Equal(t, expected, accepted.Data.Analysis, "manual text must use the current scorer and retain its exact ranking semantics")
	read := fixture.request(http.MethodGet, basePath+"/"+accepted.Data.ID, fixture.adminSession, "")
	require.Equal(t, http.StatusOK, read.Code, read.Body.String())
	var projected struct {
		Success bool `json:"success"`
		Data    struct {
			Probes []struct {
				ID     string `json:"id"`
				Source string `json:"source"`
				Output string `json:"output"`
			} `json:"probes"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(read.Body.Bytes(), &projected))
	require.True(t, projected.Success)
	require.Len(t, projected.Data.Probes, 3)
	for i, sample := range projected.Data.Probes {
		assert.Equal(t, preview.Data.Probes[i].ID, sample.ID)
		assert.Equal(t, "manual", sample.Source, "manual provenance must survive an authoritative reload")
		assert.Equal(t, expectedReplies[i].Text, sample.Output)
	}
	restored := fixture.request(http.MethodGet, basePath+"/preview/"+preview.Data.PreviewID, fixture.adminSession, "")
	require.Equal(t, http.StatusOK, restored.Code, restored.Body.String())
	assert.Contains(t, restored.Body.String(), accepted.Data.ID, "reload recovers the original job without Start")
	for _, credential := range []string{otherBundle.AccessToken, fixture.adminPAT, fixture.ordinarySession, ""} {
		denied := fixture.request(http.MethodGet, basePath+"/preview/"+preview.Data.PreviewID, credential, "")
		assert.NotContains(t, denied.Body.String(), expectedReplies[0].Text, "recovery cannot reveal another owner's evidence")
	}
	beforeRejected := read.Body.String()
	for _, tc := range []struct {
		name       string
		credential string
		path       string
		change     map[string]any
		status     int
	}{
		{name: "anonymous", status: http.StatusUnauthorized},
		{name: "ordinary session", credential: fixture.ordinarySession, status: http.StatusForbidden},
		{name: "read-only PAT", credential: fixture.adminPAT, status: http.StatusForbidden},
		{name: "different owner", credential: otherBundle.AccessToken, status: http.StatusOK},
		{name: "missing preview", credential: fixture.adminSession, change: map[string]any{"preview_id": ""}, status: http.StatusOK},
		{name: "wrong sample", credential: fixture.adminSession, change: map[string]any{"probe_id": "other-sample"}, status: http.StatusOK},
		{name: "wrong model", credential: fixture.adminSession, change: map[string]any{"model": "other-model"}, status: http.StatusOK},
		{name: "wrong count", credential: fixture.adminSession, change: map[string]any{"count": 2}, status: http.StatusOK},
		{name: "missing model", credential: fixture.adminSession, change: map[string]any{"model": ""}, status: http.StatusOK},
		{name: "negative revision", credential: fixture.adminSession, change: map[string]any{"expected_revision": -1}, status: http.StatusOK},
		{name: "future revision", credential: fixture.adminSession, change: map[string]any{"expected_revision": 99}, status: http.StatusOK},
		{name: "other channel", credential: fixture.adminSession, path: "/api/channel/" + strconv.Itoa(otherChannel.Id) + "/fingerprint/reply", status: http.StatusOK},
		{name: "stale evidence revision", credential: fixture.adminSession, change: map[string]any{"expected_revision": 1}, status: http.StatusOK},
		{name: "missing evidence revision", credential: fixture.adminSession, change: map[string]any{"expected_revision": nil}, status: http.StatusOK},
		{name: "NUL text", credential: fixture.adminSession, change: map[string]any{"text": "300\x00 8"}, status: http.StatusOK},
		{name: "blank text", credential: fixture.adminSession, change: map[string]any{"text": " \n "}, status: http.StatusOK},
		{name: "text over the retained bound", credential: fixture.adminSession, change: map[string]any{"text": strings.Repeat("界", 4097)}, status: http.StatusOK},
		{name: "null text", credential: fixture.adminSession, change: map[string]any{"text": nil}, status: http.StatusOK},
		{name: "nontext JSON", credential: fixture.adminSession, change: map[string]any{"text": 12}, status: http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			input := map[string]any{
				"preview_id": preview.Data.PreviewID, "model": "fixture-model", "count": 3,
				"probe_id": preview.Data.Probes[0].ID, "text": "300 8 298 10", "expected_revision": accepted.Data.Revision,
			}
			for key, value := range tc.change {
				input[key] = value
			}
			encoded, err := common.Marshal(input)
			require.NoError(t, err)
			path := tc.path
			if path == "" {
				path = basePath + "/reply"
			}
			response := fixture.request(http.MethodPost, path, tc.credential, string(encoded))
			require.Equal(t, tc.status, response.Code, response.Body.String())
			var rejected manualEnvelope
			require.NoError(t, common.Unmarshal(response.Body.Bytes(), &rejected))
			assert.False(t, rejected.Success, "invalid or unauthorized manual text must not mutate the evidence")
			assert.Equal(t, beforeRejected, fixture.request(http.MethodGet, basePath+"/"+accepted.Data.ID, fixture.adminSession, "").Body.String())
			assert.Zero(t, upstreamCalls.Load())
		})
	}
	for _, malformed := range []string{`{`, `{"text":null}`, `{"text":"300 8"} {}`, `{"text":"` + strings.Repeat("a", 65537) + `"}`} {
		response := fixture.request(http.MethodPost, basePath+"/reply", fixture.adminSession, malformed)
		var rejected manualEnvelope
		require.NoError(t, common.Unmarshal(response.Body.Bytes(), &rejected))
		assert.False(t, rejected.Success)
		assert.Equal(t, beforeRejected, fixture.request(http.MethodGet, basePath+"/"+accepted.Data.ID, fixture.adminSession, "").Body.String())
	}
	// The existing operate PAT is sufficient; no new permission, secret-view
	// grant or browser-only bypass is introduced for locally supplied text.
	payload["probe_id"], payload["text"], payload["expected_revision"] = preview.Data.Probes[0].ID, "300 8 298 10", accepted.Data.Revision
	encoded, err := common.Marshal(payload)
	require.NoError(t, err)
	patResponse := fixture.request(http.MethodPost, basePath+"/reply", operatePAT, string(encoded))
	require.Equal(t, http.StatusOK, patResponse.Code, patResponse.Body.String())
	var patAccepted manualEnvelope
	require.NoError(t, common.Unmarshal(patResponse.Body.Bytes(), &patAccepted))
	require.True(t, patAccepted.Success, patResponse.Body.String())
	assert.Equal(t, accepted.Data.ID, patAccepted.Data.ID)
	assert.Zero(t, patAccepted.Data.RequestsUsed)
	assert.Zero(t, patAccepted.Data.TokensUsed)
	assert.Zero(t, upstreamCalls.Load())
	var afterUser model.User
	var afterChannel model.Channel
	require.NoError(t, fixture.database.First(&afterUser, fixture.adminId).Error)
	require.NoError(t, fixture.database.First(&afterChannel, fixture.channelId).Error)
	assert.Equal(t, beforeUser.Quota, afterUser.Quota)
	assert.Equal(t, beforeUser.UsedQuota, afterUser.UsedQuota)
	assert.Equal(t, beforeUser.RequestCount, afterUser.RequestCount)
	assert.Equal(t, beforeChannel.UsedQuota, afterChannel.UsedQuota)
	var logsAfter, eventsAfter int64
	require.NoError(t, fixture.database.Model(&model.Log{}).Where("channel_id = ? AND type = ?", fixture.channelId, model.LogTypeConsume).Count(&logsAfter).Error)
	require.NoError(t, fixture.database.Model(&model.UsageEvent{}).Where("channel_id = ?", fixture.channelId).Count(&eventsAfter).Error)
	assert.Equal(t, logsBefore, logsAfter, "manual scoring never records paid consumption")
	assert.Equal(t, eventsBefore, eventsAfter, "manual text never creates diagnostic usage")

	// Bind a second preview to a real active worker without paid transport. The
	// route must not replace its running or queued evidence under that worker.
	request := service.FingerprintRequest{ChannelID: fixture.channelId, Model: "fixture-model", Count: 3}
	selection := service.FingerprintKeySelection{Index: -1}
	activePreview, err := service.CreateChannelFingerprintPreview(t.Context(), fixture.adminId, request, selection)
	require.NoError(t, err)
	dispatched := make(chan struct{})
	release := make(chan struct{})
	returned := make(chan struct{})
	active, err := service.StartChannelFingerprintPreview(t.Context(), fixture.adminId, activePreview.PreviewID, request, selection,
		func(ctx context.Context, _ lmfp.Challenge, _ uint) (service.FingerprintProbeResult, error) {
			select {
			case <-dispatched:
			default:
				close(dispatched)
			}
			select {
			case <-release:
			case <-ctx.Done():
			}
			select {
			case <-returned:
			default:
				close(returned)
			}
			return service.FingerprintProbeResult{PromptTokens: 1}, fmt.Errorf("fixture stopped")
		})
	require.NoError(t, err)
	t.Cleanup(func() {
		close(release)
		_, _ = service.CancelChannelFingerprint(active.ID)
		<-returned
		require.Eventually(t, func() bool {
			current, readErr := service.GetChannelFingerprint(active.ID)
			return readErr != nil || current.FinishedAt != 0
		}, 5*time.Second, 10*time.Millisecond)
	})
	<-dispatched
	activePath := basePath + "/" + active.ID
	activeBefore := fixture.request(http.MethodGet, activePath, fixture.adminSession, "").Body.String()
	for _, sample := range activePreview.Probes {
		encoded, err := common.Marshal(map[string]any{"preview_id": activePreview.PreviewID, "model": "fixture-model", "count": 3,
			"probe_id": sample.ID, "text": "300 7 298 9", "expected_revision": active.Revision})
		require.NoError(t, err)
		response := fixture.request(http.MethodPost, basePath+"/reply", fixture.adminSession, string(encoded))
		var rejected manualEnvelope
		require.NoError(t, common.Unmarshal(response.Body.Bytes(), &rejected))
		assert.False(t, rejected.Success, "active-sample evidence stays owned by its worker")
		assert.Equal(t, activeBefore, fixture.request(http.MethodGet, activePath, fixture.adminSession, "").Body.String())
	}
	_, err = service.CancelChannelFingerprint(active.ID)
	require.NoError(t, err)
	<-returned
	require.Eventually(t, func() bool {
		current, readErr := service.GetChannelFingerprint(active.ID)
		return readErr == nil && current.FinishedAt != 0
	}, 5*time.Second, 10*time.Millisecond)
	paidBefore, err := service.GetChannelFingerprint(active.ID)
	require.NoError(t, err)
	encoded, err = common.Marshal(map[string]any{"preview_id": activePreview.PreviewID, "model": "fixture-model", "count": 3,
		"probe_id": activePreview.Probes[0].ID, "text": "300 7 298 9", "expected_revision": paidBefore.Revision})
	require.NoError(t, err)
	response := fixture.request(http.MethodPost, basePath+"/reply", fixture.adminSession, string(encoded))
	var replaced manualEnvelope
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &replaced))
	require.True(t, replaced.Success, response.Body.String())
	assert.Equal(t, paidBefore.RequestsUsed, replaced.Data.RequestsUsed)
	assert.Equal(t, paidBefore.TokensUsed, replaced.Data.TokensUsed)
	assert.Equal(t, paidBefore.RequestBudget, replaced.Data.RequestBudget)
	assert.Equal(t, paidBefore.TokenBudget, replaced.Data.TokenBudget)
	assert.Equal(t, paidBefore.Probes[0].Attempt, replaced.Data.Probes[0].Attempt)
	assert.Equal(t, paidBefore.Probes[0].PromptTokens, replaced.Data.Probes[0].PromptTokens)
	assert.Equal(t, paidBefore.Probes[0].OutputTokens, replaced.Data.Probes[0].OutputTokens)

	selectedID := strconv.FormatInt(otherChannel.KeyEntryIDs[0], 10)
	selectedRevision := otherChannel.KeyEntryRevisions[0]
	selectedPayload := map[string]any{"model": "fixture-model", "count": 3,
		"key_entry_id": selectedID, "expected_rev": selectedRevision, "key_index": 0}
	encoded, err = common.Marshal(selectedPayload)
	require.NoError(t, err)
	selectedPath := "/api/channel/" + strconv.Itoa(otherChannel.Id) + "/fingerprint"
	selectedResponse := fixture.request(http.MethodPost, selectedPath+"/preview", fixture.adminSession, string(encoded))
	var selectedPreview struct {
		Success bool                       `json:"success"`
		Data    service.FingerprintPreview `json:"data"`
	}
	require.NoError(t, common.Unmarshal(selectedResponse.Body.Bytes(), &selectedPreview))
	require.True(t, selectedPreview.Success, selectedResponse.Body.String())
	beforeSelectionChange := fixture.request(http.MethodGet, selectedPath+"/preview/"+selectedPreview.Data.PreviewID, fixture.adminSession, "").Body.String()
	_, err = model.UpdateChannelKeyAllocations(otherChannel.Id, otherChannel.ChannelInfo.KeyEntryRevision,
		func(entries []model.ChannelKeyEntry) ([]model.ChannelKeyEntry, []model.ChannelKeyEntry, error) {
			entries[0].ConfigRevision++
			return entries, nil, nil
		})
	require.NoError(t, err)
	selectedPayload["preview_id"], selectedPayload["probe_id"] = selectedPreview.Data.PreviewID, selectedPreview.Data.Probes[0].ID
	selectedPayload["expected_revision"], selectedPayload["text"] = 0, "300 7 298 9"
	encoded, err = common.Marshal(selectedPayload)
	require.NoError(t, err)
	staleSelection := fixture.request(http.MethodPost, selectedPath+"/reply", fixture.adminSession, string(encoded))
	var rejectedSelection manualEnvelope
	require.NoError(t, common.Unmarshal(staleSelection.Body.Bytes(), &rejectedSelection))
	assert.False(t, rejectedSelection.Success, "manual replies retain current stable-Key validation")
	assert.Equal(t, beforeSelectionChange, fixture.request(http.MethodGet, selectedPath+"/preview/"+selectedPreview.Data.PreviewID, fixture.adminSession, "").Body.String())
	assert.Zero(t, upstreamCalls.Load())
}

// TestActiveSubscriptionListRequiresBillingReadAndAdminRole exercises the real
// route guards: a PAT's billing:read grant never replaces the account role.
// ASVS 5.0.0 V8.2.1 / V8.3.1: enforce function access in trusted middleware.
func TestActiveSubscriptionListRequiresBillingReadAndAdminRole(t *testing.T) {
	fixture := setupAdminChannelSurfaceFixture(t)
	const path = "/api/subscription/admin/active-users"
	rule, declared := middleware.AccessTokenRouteRule(http.MethodGet + " " + path)
	require.True(t, declared, "the admin read must declare its PAT scope")
	assert.Equal(t, "scope", rule.Kind())
	assert.Equal(t, "billing:read", rule.Scope())

	require.NoError(t, fixture.database.AutoMigrate(&model.SubscriptionPlan{}, &model.UserSubscription{}))
	plan := &model.SubscriptionPlan{Title: "surface-active-plan", PriceAmount: 1,
		DurationUnit: model.SubscriptionDurationMonth, DurationValue: 1}
	require.NoError(t, fixture.database.Create(plan).Error)
	now := common.GetTimestamp()
	subscription := &model.UserSubscription{UserId: fixture.ordinaryId, PlanId: plan.Id,
		StartTime: now - 60, EndTime: now + 3600, Status: "active"}
	require.NoError(t, fixture.database.Create(subscription).Error)

	billingRead := authz.Permission{Resource: "billing", Action: authz.ActionRead}
	readPAT := createAdminSurfacePAT(t, fixture.adminId, billingRead)
	writePAT := createAdminSurfacePAT(t, fixture.adminId, authz.Permission{Resource: "billing", Action: authz.ActionWrite})
	ordinaryReadPAT := createAdminSurfacePAT(t, fixture.ordinaryId, billingRead)
	for _, test := range []struct {
		name, credential string
		status           int
		code             string
	}{
		{name: "anonymous", status: http.StatusUnauthorized, code: "AUTH_UNAUTHORIZED"},
		{name: "admin session", credential: fixture.adminSession, status: http.StatusOK},
		{name: "admin billing read PAT", credential: readPAT, status: http.StatusOK},
		{name: "admin unrelated PAT", credential: fixture.adminPAT, status: http.StatusForbidden, code: "ACCESS_TOKEN_SCOPE_DENIED"},
		{name: "admin write-only PAT", credential: writePAT, status: http.StatusForbidden, code: "ACCESS_TOKEN_SCOPE_DENIED"},
		{name: "ordinary session", credential: fixture.ordinarySession, status: http.StatusForbidden, code: "AUTH_INSUFFICIENT_PRIVILEGE"},
		{name: "ordinary billing read PAT", credential: ordinaryReadPAT, status: http.StatusForbidden, code: "AUTH_INSUFFICIENT_PRIVILEGE"},
	} {
		t.Run(test.name, func(t *testing.T) {
			response := fixture.request(http.MethodGet, path+"?p=1&page_size=20", test.credential, "")
			require.Equal(t, test.status, response.Code, response.Body.String())
			var body struct {
				Success bool   `json:"success"`
				Code    string `json:"code"`
				Data    struct {
					Total int64                                  `json:"total"`
					Items []model.ActiveUserSubscriptionListItem `json:"items"`
				} `json:"data"`
			}
			require.NoError(t, common.UnmarshalJsonStr(response.Body.String(), &body))
			if test.status != http.StatusOK {
				assert.False(t, body.Success)
				assert.Equal(t, test.code, body.Code)
				assert.Empty(t, body.Data.Items)
				assert.NotContains(t, response.Body.String(), plan.Title)
				return
			}
			assert.True(t, body.Success)
			assert.EqualValues(t, 1, body.Data.Total)
			require.Len(t, body.Data.Items, 1)
			assert.Equal(t, subscription.Id, body.Data.Items[0].SubscriptionId)
			assert.Equal(t, fixture.ordinaryId, body.Data.Items[0].UserId)
			assert.Equal(t, plan.Title, body.Data.Items[0].PlanTitle)
		})
	}
}

func TestPersonalAccessTokenLogStorageScope(t *testing.T) {
	fixture := setupAdminChannelSurfaceFixture(t)
	require.NoError(t, fixture.database.Model(&model.User{}).Where("id = ?", fixture.adminId).Update("role", common.RoleRootUser).Error)
	require.NoError(t, model.PublishUserAuthCache(fixture.adminId))
	readPAT := createAdminSurfacePAT(t, fixture.adminId, authz.Permission{Resource: "option", Action: authz.ActionRead})
	writePAT := createAdminSurfacePAT(t, fixture.adminId, authz.Permission{Resource: "option", Action: authz.ActionWrite})
	for _, credential := range []string{writePAT, fixture.ordinarySession, ""} {
		response := fixture.request(http.MethodGet, "/api/option/log_storage", credential, "")
		if credential == "" {
			assert.Equal(t, http.StatusUnauthorized, response.Code)
		} else {
			assert.Equal(t, http.StatusForbidden, response.Code, response.Body.String())
		}
		assert.NotContains(t, response.Body.String(), "capture_enabled")
	}
	response := fixture.request(http.MethodGet, "/api/option/log_storage", readPAT, "")
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	assert.Contains(t, response.Body.String(), `"capture_enabled"`)
	assert.Contains(t, response.Body.String(), `"bytes":null`, "SQLite reports unknown, not a full scan")
	assert.Contains(t, response.Header().Get("Cache-Control"), "no-store")
	require.NoError(t, fixture.database.Model(&model.User{}).Where("id = ?", fixture.adminId).Update("role", common.RoleAdminUser).Error)
	require.NoError(t, model.PublishUserAuthCache(fixture.adminId))
	response = fixture.request(http.MethodGet, "/api/option/log_storage", readPAT, "")
	assert.Equal(t, http.StatusForbidden, response.Code, "option:read never grants the root role")
}

// TestOptionBatchAccessTokenScopes exercises the real route chain: root role
// and option:write are both required, just like the compatibility single PUT.
func TestOptionBatchAccessTokenScopes(t *testing.T) {
	fixture := setupAdminChannelSurfaceFixture(t)
	require.NoError(t, fixture.database.AutoMigrate(&model.SystemTask{}, &model.AuditEventOutbox{}))
	require.NoError(t, fixture.database.Model(&model.User{}).Where("id = ?", fixture.adminId).Update("role", common.RoleRootUser).Error)
	require.NoError(t, model.PublishUserAuthCache(fixture.adminId))
	writePAT := createAdminSurfacePAT(t, fixture.adminId, authz.Permission{Resource: "option", Action: authz.ActionWrite})
	readPAT := createAdminSurfacePAT(t, fixture.adminId, authz.Permission{Resource: "option", Action: authz.ActionRead})
	const key = "TestBatchPATSetting"
	const body = `{"options":[{"key":"TestBatchPATSetting","value":"committed"},{"key":"TestBatchPATSecond","value":false},{"key":"TestBatchPATSecret","value":"sensitive-value"}]}`

	for _, credential := range []string{readPAT, fixture.ordinarySession, ""} {
		response := fixture.request(http.MethodPut, "/api/option/batch", credential, body)
		if credential == "" {
			assert.Equal(t, http.StatusUnauthorized, response.Code)
		} else {
			assert.Equal(t, http.StatusForbidden, response.Code, response.Body.String())
		}
		if credential == readPAT {
			assert.Contains(t, response.Body.String(), `"code":"ACCESS_TOKEN_SCOPE_DENIED"`)
		}
		var count int64
		require.NoError(t, fixture.database.Model(&model.Option{}).Where(&model.Option{Key: key}).Count(&count).Error)
		assert.Zero(t, count, "authorization failure must occur before any settings write")
	}

	response := fixture.request(http.MethodPut, "/api/option/batch", writePAT, body)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	assert.Contains(t, response.Body.String(), `"success":true`)
	var stored model.Option
	require.NoError(t, fixture.database.Where(&model.Option{Key: key}).First(&stored).Error)
	assert.Equal(t, "committed", stored.Value)
	assert.Equal(t, "false", common.OptionMap["TestBatchPATSecond"])
	var events []model.AuditEventOutbox
	require.NoError(t, fixture.database.Where("action = ?", "option.update").Find(&events).Error)
	require.Len(t, events, 1, "the batch handler must suppress generic duplicate success auditing")
	assert.Contains(t, events[0].ParamsJson, key)
	model.DrainAuditOutbox(t.Context())
	var delivered model.AuditLog
	require.NoError(t, fixture.database.Where("event_id = ?", events[0].EventId).Take(&delivered).Error)
	require.NotNil(t, delivered.Other.Op)
	encodedChanges, err := common.Marshal(delivered.Other.Op.Params["changed_settings"])
	require.NoError(t, err)
	var changes []model.SecurityAuditSettingChange
	require.NoError(t, common.Unmarshal(encodedChanges, &changes))
	require.Len(t, changes, 3)
	changeByKey := make(map[string]model.SecurityAuditSettingChange, len(changes))
	for _, change := range changes {
		changeByKey[change.Key] = change
	}
	ordinary, ok := changeByKey[key]
	require.True(t, ok)
	require.NotNil(t, ordinary.Before)
	require.NotNil(t, ordinary.After)
	assert.Empty(t, *ordinary.Before)
	assert.Equal(t, "committed", *ordinary.After)
	assert.False(t, ordinary.Secret)
	secret, ok := changeByKey["TestBatchPATSecret"]
	require.True(t, ok)
	assert.True(t, secret.Secret)
	assert.Nil(t, secret.Before)
	assert.Nil(t, secret.After)
	assert.NotContains(t, events[0].ParamsJson+events[0].Content, "sensitive-value")

	// Even option:write cannot grant an administrator root-only privileges.
	require.NoError(t, fixture.database.Model(&model.User{}).Where("id = ?", fixture.adminId).Update("role", common.RoleAdminUser).Error)
	require.NoError(t, model.PublishUserAuthCache(fixture.adminId))
	denied := fixture.request(http.MethodPut, "/api/option/batch", writePAT,
		`{"options":[{"key":"TestBatchPATSetting","value":"forbidden"}]}`)
	assert.Equal(t, http.StatusForbidden, denied.Code, denied.Body.String())
	require.NoError(t, fixture.database.Where(&model.Option{Key: key}).First(&stored).Error)
	assert.Equal(t, "committed", stored.Value)
}

// seedDashboardRankingUsage writes one hourly usage row per user for a model in
// the current ranking week, plus the two rows every ranking assertion relies on:
// a second model that must never appear, and a usage row for a deleted account.
func seedDashboardRankingUsage(t *testing.T, database *gorm.DB, adminId, ordinaryId int, modelName string) {
	t.Helper()
	now := common.GetTimestamp()
	rows := []model.QuotaData{
		{UserID: adminId, ModelName: modelName, CreatedAt: now, UseGroup: "default", TokenUsed: 5000, Count: 50, Quota: 500},
		{UserID: ordinaryId, ModelName: modelName, CreatedAt: now, UseGroup: "default", TokenUsed: 2000, Count: 20, Quota: 200},
		// A removed account still has historical usage; its identity must not
		// reappear through the leaderboard.
		{UserID: 987654, ModelName: modelName, CreatedAt: now, UseGroup: "default", TokenUsed: 1000, Count: 10, Quota: 100},
		{UserID: adminId, ModelName: "unrelated-model", CreatedAt: now, UseGroup: "default", TokenUsed: 99, Count: 9, Quota: 9},
	}
	for i := range rows {
		require.NoError(t, database.Create(&rows[i]).Error)
	}
}

// TestRankingModelUsageMasksIdentitiesPerViewer pins the server-side masking of
// the per-model usage drawer (ASVS 5.0.0 V8.2.1 / V8.3.1: authorisation and data
// minimisation are enforced by the trusted layer, not the client) and the
// viewer-scoped caching rule that keeps a masked payload from being replayed to
// another identity.
func TestRankingModelUsageMasksIdentitiesPerViewer(t *testing.T) {
	fixture := setupAdminChannelSurfaceFixture(t)
	const modelName = "fixture-ranking-model"
	seedDashboardRankingUsage(t, fixture.database, fixture.adminId, fixture.ordinaryId, modelName)

	path := "/api/rankings/model-usage?model=" + modelName + "&period=week"

	// Anonymous: nobody is identifiable, and no name is looked up at all.
	anonymous := fixture.request(http.MethodGet, path, "", "")
	require.Equal(t, http.StatusOK, anonymous.Code, anonymous.Body.String())
	anonymousBody := anonymous.Body.String()
	assert.Contains(t, anonymousBody, `"masked":true`)
	assert.NotContains(t, anonymousBody, "surface-admin")
	assert.NotContains(t, anonymousBody, "surface-ordinary")
	// No masked row may carry a user id key at all.
	assert.NotContains(t, anonymousBody, `"user_id"`)
	// Totals cover every user in the period, so they are not truncated by the
	// bounded leaderboard.
	assert.Contains(t, anonymousBody, `"tokens":8000`)
	assert.NotContains(t, anonymousBody, "unrelated-model")
	// A viewer-scoped payload is never stored in a shared cache.
	assert.Equal(t, "no-store", anonymous.Header().Get("Cache-Control"))

	// An ordinary viewer sees their own full name and only partial labels for
	// other current users; deleted accounts remain opaque.
	ordinary := fixture.request(http.MethodGet, path, fixture.ordinarySession, "")
	require.Equal(t, http.StatusOK, ordinary.Code, ordinary.Body.String())
	ordinaryBody := ordinary.Body.String()
	assert.Contains(t, ordinaryBody, "surface-ordinary")
	assert.NotContains(t, ordinaryBody, "surface-admin")
	assert.Contains(t, ordinaryBody, `"display_name":"s***n"`)
	assert.NotContains(t, ordinaryBody, `"user_id":`+strconv.Itoa(fixture.adminId))
	assert.NotContains(t, ordinaryBody, "987654")
	assert.Contains(t, ordinaryBody, `"masked":true`)
	assert.Equal(t, "no-store", ordinary.Header().Get("Cache-Control"))

	// An administrator sees every identity, including the deleted account under
	// its generic label rather than a stale username or a recoverable id.
	admin := fixture.request(http.MethodGet, path, fixture.adminSession, "")
	require.Equal(t, http.StatusOK, admin.Code, admin.Body.String())
	adminBody := admin.Body.String()
	assert.Contains(t, adminBody, "surface-admin")
	assert.Contains(t, adminBody, "surface-ordinary")
	// The deleted account keeps no identity: only the generic label remains.
	assert.Contains(t, adminBody, "Deleted user")
	assert.NotContains(t, adminBody, "987654")
	assert.Equal(t, "no-store", admin.Header().Get("Cache-Control"))

	// The same URL must never serve one viewer's payload to another: the admin
	// response carries names the anonymous one must not contain.
	assert.NotEqual(t, anonymousBody, adminBody)

	// A root and an administrator receive full names. A same-session demotion
	// returns to full-self/partial-other labels immediately.
	require.NoError(t, fixture.database.Model(&model.User{}).Where("id = ?", fixture.adminId).Update("role", common.RoleRootUser).Error)
	require.NoError(t, model.PublishUserAuthCache(fixture.adminId))
	root := fixture.request(http.MethodGet, path, fixture.adminSession, "")
	require.Equal(t, http.StatusOK, root.Code, root.Body.String())
	assert.Contains(t, root.Body.String(), "surface-admin")
	assert.Contains(t, root.Body.String(), "surface-ordinary")

	// A same-session demotion returns to full-self/partial-other labels.
	require.NoError(t, fixture.database.Model(&model.User{}).Where("id = ?", fixture.adminId).Update("role", common.RoleCommonUser).Error)
	require.NoError(t, model.PublishUserAuthCache(fixture.adminId))
	demoted := fixture.request(http.MethodGet, path, fixture.adminSession, "")
	require.Equal(t, http.StatusOK, demoted.Code, demoted.Body.String())
	assert.Contains(t, demoted.Body.String(), "surface-admin")
	assert.Contains(t, demoted.Body.String(), `"display_name":"s***y"`)
	assert.NotContains(t, demoted.Body.String(), "surface-ordinary")
	assert.NotContains(t, demoted.Body.String(), `"user_id":`+strconv.Itoa(fixture.ordinaryId))
	assert.Equal(t, "no-store", demoted.Header().Get("Cache-Control"))
}

// TestRankingModelUsageRequiresModelAndHonoursModulePolicy pins the request
// contract: the parameter is required, and the route is registered with
// HeaderNavModulePublicOrUserAuth, so a disabled rankings module falls back to
// requiring a login instead of a 403. Anonymous viewers are challenged and
// authenticated viewers keep working.
func TestRankingModelUsageRequiresModelAndHonoursModulePolicy(t *testing.T) {
	fixture := setupAdminChannelSurfaceFixture(t)
	const modelName = "fixture-ranking-model"
	seedDashboardRankingUsage(t, fixture.database, fixture.adminId, fixture.ordinaryId, modelName)

	missing := fixture.request(http.MethodGet, "/api/rankings/model-usage?period=week", fixture.adminSession, "")
	require.Equal(t, http.StatusOK, missing.Code, missing.Body.String())
	assert.Contains(t, missing.Body.String(), `"success":false`)

	invalid := fixture.request(http.MethodGet, "/api/rankings/model-usage?model=x&period=never", fixture.adminSession, "")
	require.Equal(t, http.StatusOK, invalid.Code, invalid.Body.String())
	assert.Contains(t, invalid.Body.String(), `"success":false`)

	path := "/api/rankings/model-usage?model=" + modelName + "&period=week"

	// Module enabled (the default): the public branch serves anonymous viewers
	// with masked identities.
	publicView := fixture.request(http.MethodGet, path, "", "")
	require.Equal(t, http.StatusOK, publicView.Code, publicView.Body.String())
	assert.Contains(t, publicView.Body.String(), `"masked":true`)

	common.OptionMapRWMutex.Lock()
	previous, hadPrevious := common.OptionMap["HeaderNavModules"]
	common.OptionMap["HeaderNavModules"] = `{"rankings":{"enabled":false}}`
	common.OptionMapRWMutex.Unlock()
	t.Cleanup(func() {
		common.OptionMapRWMutex.Lock()
		if hadPrevious {
			common.OptionMap["HeaderNavModules"] = previous
		} else {
			delete(common.OptionMap, "HeaderNavModules")
		}
		common.OptionMapRWMutex.Unlock()
	})

	// Module disabled: the public branch is closed, so an anonymous viewer is
	// challenged for a credential rather than told 403.
	anonymous := fixture.request(http.MethodGet, path, "", "")
	require.Equal(t, http.StatusUnauthorized, anonymous.Code, anonymous.Body.String())
	assert.Contains(t, anonymous.Body.String(), "AUTH_UNAUTHORIZED")
	assert.NotContains(t, anonymous.Body.String(), `"masked":true`)

	// Authenticated viewers are unaffected by the module toggle: the fallback
	// only requires a login, it does not deny access.
	ordinary := fixture.request(http.MethodGet, path, fixture.ordinarySession, "")
	require.Equal(t, http.StatusOK, ordinary.Code, ordinary.Body.String())
	assert.Contains(t, ordinary.Body.String(), "surface-ordinary")
	assert.NotContains(t, ordinary.Body.String(), "surface-admin")
	assert.Equal(t, "no-store", ordinary.Header().Get("Cache-Control"))

	admin := fixture.request(http.MethodGet, path, fixture.adminSession, "")
	require.Equal(t, http.StatusOK, admin.Code, admin.Body.String())
	assert.Contains(t, admin.Body.String(), "surface-admin")
	assert.Equal(t, "no-store", admin.Header().Get("Cache-Control"))
}

// TestStatusInstancesIsViewerSafeAndAuthenticated pins the public instance
// resource summary: it needs a dashboard credential, and even then it exposes
// only approved resource fields - never stored node identity.
func TestStatusInstancesIsViewerSafeAndAuthenticated(t *testing.T) {
	fixture := setupAdminChannelSurfaceFixture(t)
	const nodeName = "surface-secret-node"
	require.NoError(t, fixture.database.Create(&model.SystemInstance{
		NodeName:   nodeName,
		Info:       `{"schema_version":1,"host":{"hostname":"surface-secret-host"},"resources":{"monitoring":true,"cpu":{"usage_percent":12,"available":true},"memory":{"usage_percent":34,"available":true},"storage":{"used_percent":56,"available":true}}}`,
		LastSeenAt: common.GetTimestamp(),
	}).Error)

	// Bind a configured API entry to that instance. The binding lives in the
	// console settings and its URL is already public.
	bindings := `[{"id":1,"url":"https://surface-public.example.com","route":"Surface","description":"fixture","color":"blue","node_name":"` + nodeName + `"}]`
	previousBindings := console_setting.GetConsoleSetting().ApiInfo
	require.NoError(t, settingConfig.GlobalConfig.LoadFromDB(map[string]string{"console_setting.api_info": bindings}))
	t.Cleanup(func() {
		require.NoError(t, settingConfig.GlobalConfig.LoadFromDB(map[string]string{"console_setting.api_info": previousBindings}))
	})

	anonymous := fixture.request(http.MethodGet, "/api/status/instances", "", "")
	assert.Equal(t, http.StatusUnauthorized, anonymous.Code, anonymous.Body.String())
	assert.NotContains(t, anonymous.Body.String(), nodeName)

	ordinary := fixture.request(http.MethodGet, "/api/status/instances", fixture.ordinarySession, "")
	require.Equal(t, http.StatusOK, ordinary.Code, ordinary.Body.String())
	body := ordinary.Body.String()
	assert.Equal(t, "no-store", ordinary.Header().Get("Cache-Control"))
	assert.Contains(t, body, "surface-public.example.com")
	assert.Contains(t, body, `"cpu_percent":12`)
	// Stored node identity never leaves the root-only system-info surface.
	assert.NotContains(t, body, nodeName)
	assert.NotContains(t, body, "surface-secret-host")
	assert.NotContains(t, body, "schema_version")
	assert.NotContains(t, body, "hostname")
}

// A group-level AdminAuth on /api/data blocked the ordinary user's own
// dashboard before its UserAuth route handlers ever ran. The two self routes
// must stay reachable for ordinary users while the admin aggregate routes
// remain guarded, with no-store headers on every denial.
func TestUserDashboardSelfRoutesRemainAvailableToOrdinaryUsers(t *testing.T) {
	fixture := setupAdminChannelSurfaceFixture(t)
	require.NoError(t, fixture.database.AutoMigrate(&model.QuotaData{}, &model.Token{}, &model.Log{}))
	testutil.MigrateUsageStatisticsForTestDatabase(t, fixture.database)
	const query = "?start_timestamp=1000&end_timestamp=2000"
	require.NoError(t, fixture.database.Create(&model.QuotaData{
		UserID: fixture.ordinaryId, Username: "surface-ordinary", ModelName: "ordinary-model",
		UseGroup: "default", TokenID: 1, CreatedAt: 1500, Count: 1, Quota: 11, TokenUsed: 13,
	}).Error)
	require.NoError(t, fixture.database.Create(&model.QuotaData{
		UserID: fixture.adminId, Username: "surface-admin", ModelName: "admin-model",
		UseGroup: "default", TokenID: 2, CreatedAt: 1500, Count: 1, Quota: 29, TokenUsed: 31,
	}).Error)

	for _, path := range []string{"/api/data/self", "/api/data/flow/self"} {
		t.Run(path, func(t *testing.T) {
			anonymous := fixture.request(http.MethodGet, path+query, "", "")
			assert.Equal(t, http.StatusUnauthorized, anonymous.Code, anonymous.Body.String())
			assert.Contains(t, anonymous.Header().Get("Cache-Control"), "no-store")

			ordinary := fixture.request(http.MethodGet, path+query, fixture.ordinarySession, "")
			require.Equal(t, http.StatusOK, ordinary.Code, ordinary.Body.String())
			assert.Contains(t, ordinary.Header().Get("Cache-Control"), "no-store")
			assert.Contains(t, ordinary.Body.String(), `"ordinary-model"`)
			assert.NotContains(t, ordinary.Body.String(), "admin-model")
			assert.NotContains(t, ordinary.Body.String(), "surface-admin")

			admin := fixture.request(http.MethodGet, path+query, fixture.adminSession, "")
			require.Equal(t, http.StatusOK, admin.Code, admin.Body.String())
		})
	}

	for _, path := range []string{"/api/data/", "/api/data/users", "/api/data/flow", "/api/data/perf-metrics/summary", "/api/data/site-summary"} {
		t.Run("admin "+path, func(t *testing.T) {
			denied := fixture.request(http.MethodGet, path+query, fixture.ordinarySession, "")
			assert.Equal(t, http.StatusForbidden, denied.Code, denied.Body.String())
			assert.Contains(t, denied.Header().Get("Cache-Control"), "no-store")
		})
	}
}

// Catch any future /self GET route accidentally mounted behind AdminAuth.
func TestOrdinaryUserCanReachEverySelfGetRoute(t *testing.T) {
	fixture := setupAdminChannelSurfaceFixture(t)
	allRoutes := newAccessTokenScopeTestEngine(t).Routes()
	checked := 0
	for _, route := range allRoutes {
		if route.Method != http.MethodGet || !strings.HasPrefix(route.Path, "/api/") {
			continue
		}
		if !strings.Contains(route.Path, "/self/") && !strings.HasSuffix(route.Path, "/self") {
			continue
		}
		path := route.Path
		for strings.Contains(path, ":") {
			start := strings.Index(path, ":")
			end := strings.Index(path[start:], "/")
			if end < 0 {
				path = path[:start] + "1"
			} else {
				path = path[:start] + "1" + path[start+end:]
			}
		}
		checked++
		response := fixture.request(http.MethodGet, path+"?start_timestamp=1000&end_timestamp=2000", fixture.ordinarySession, "")
		assert.NotContains(t, response.Body.String(), "AUTH_INSUFFICIENT_PRIVILEGE",
			"ordinary user rejected from self route %s: HTTP %d", route.Path, response.Code)
	}
	require.Greater(t, checked, 0)
}
