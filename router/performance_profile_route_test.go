package router

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/internal/testutil"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/authz"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

var profileRouteIPCounter atomic.Uint32

const (
	profileRouteOpsReadScope  = "ops:read"
	profileRouteOpsWriteScope = "ops:write"
)

// profileRouteTestTokens holds the credentials the profile route tests use.
type profileRouteTestTokens struct {
	rootOpsRead   string
	rootOpsWrite  string
	adminOpsRead  string
	adminOpsWrite string
	commonUser    string
}

func newProfileRouteEngine(t *testing.T) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	require.NoError(t, engine.SetTrustedProxies(nil))
	SetApiRouter(engine)
	return engine
}

func setupProfileRouteAuthTest(t *testing.T) profileRouteTestTokens {
	t.Helper()
	_, tokens := setupProfileRouteAuditTest(t)
	return tokens
}

// setupProfileRouteAuditTest installs an isolated on-disk SQLite database plus
// root/admin/common users and the scoped tokens these tests use, and returns the
// database so a test can assert the durable audit obligation a mutation left
// behind. A file database (not :memory:) is required because the router and auth
// fixtures open their own connections.
func setupProfileRouteAuditTest(t *testing.T) (*gorm.DB, profileRouteTestTokens) {
	t.Helper()
	require.NoError(t, i18n.Init())
	previousDB, previousLogDB := model.DB, model.LOG_DB
	previousType, previousRedis, previousSecret := common.MainDatabaseType(), common.RedisEnabled, common.SessionSecret
	previousIsMaster := common.IsMasterNode
	previousPath := common.SQLitePath
	previousCache := common.MemoryCacheEnabled
	// Claim the temp dir and snapshot the option map before registering the
	// cleanup, so every global this fixture mutates is restored. The sampler
	// manager is released first: a running job must not outlive its database.
	taskDir := t.TempDir()
	common.OptionMapRWMutex.Lock()
	previousOptions := common.OptionMap
	common.OptionMap = make(map[string]string)
	common.OptionMapRWMutex.Unlock()

	t.Setenv("SQL_DSN", "local")
	t.Setenv("LOG_SQL_DSN", "")
	t.Setenv("CHANNEL_BUDGET_ENABLED", "false")
	common.SQLitePath = common.SQLiteDSN(filepath.Join(taskDir, "profile-route.db"))
	common.IsMasterNode = true
	common.RedisEnabled = false
	common.MemoryCacheEnabled = false
	common.SessionSecret = "profile-route-test-secret"
	t.Cleanup(func() {
		common.ResetProfileManagerForTest()
		if model.DB != nil && model.DB != previousDB {
			sqlDB, err := model.DB.DB()
			assert.NoError(t, err)
			if err == nil {
				assert.NoError(t, sqlDB.Close())
			}
		}
		model.DB, model.LOG_DB = previousDB, previousLogDB
		common.SetMainDatabaseType(previousType)
		common.RedisEnabled = previousRedis
		common.MemoryCacheEnabled = previousCache
		common.SessionSecret = previousSecret
		common.IsMasterNode = previousIsMaster
		common.SQLitePath = previousPath
		common.OptionMapRWMutex.Lock()
		common.OptionMap = previousOptions
		common.OptionMapRWMutex.Unlock()
	})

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
	model.LOG_DB = database
	testutil.PrepareSessionSigningKey(t, database)
	require.NoError(t, database.AutoMigrate(&model.User{}, &model.UserSession{}, &model.UserAccessToken{}, &model.Option{},
		&model.CasbinRule{}, &model.AuthzRole{}, &model.AuditLog{}, &model.AuditEventOutbox{}))
	require.NoError(t, model.EnsureLegacyAccessTokenRetireAt(time.Now().Unix()))
	require.NoError(t, authz.Init(database))

	root := createProfileRouteUser(t, "profile-root", common.RoleRootUser)
	admin := createProfileRouteUser(t, "profile-admin", common.RoleAdminUser)
	ordinary := createProfileRouteUser(t, "profile-common", common.RoleCommonUser)
	return database, profileRouteTestTokens{
		rootOpsRead:   createProfileRouteToken(t, root.Id, profileRouteOpsReadScope),
		rootOpsWrite:  createProfileRouteToken(t, root.Id, profileRouteOpsWriteScope),
		adminOpsRead:  createProfileRouteToken(t, admin.Id, profileRouteOpsReadScope),
		adminOpsWrite: createProfileRouteToken(t, admin.Id, profileRouteOpsWriteScope),
		commonUser:    createProfileRouteToken(t, ordinary.Id, profileRouteOpsReadScope),
	}
}

func createProfileRouteUser(t *testing.T, username string, role int) *model.User {
	t.Helper()
	accessToken := username + "-legacy"
	user := &model.User{
		Username: username, Password: "placeholder", Role: role,
		Status: common.UserStatusEnabled, Group: "default", AccessToken: &accessToken,
		AuthVersion: 1, AffCode: "profile-aff-" + username,
	}
	require.NoError(t, model.DB.Create(user).Error)
	return user
}

func createProfileRouteToken(t *testing.T, userID int, scopes ...string) string {
	t.Helper()
	suffix, err := common.GenerateRandomCharsKey(43)
	require.NoError(t, err)
	raw := model.AccessTokenPrefix + suffix
	token := &model.UserAccessToken{
		Name:      "profile route token",
		TokenHash: model.AccessTokenFingerprint(raw),
		TokenHint: model.AccessTokenHint(raw),
	}
	require.NoError(t, token.SetScopes(scopes))
	require.NoError(t, model.CreateUserAccessToken(userID, token, service.AccessTokenMaxPerUser))
	return raw
}

func profileRouteRequest(engine http.Handler, method, path, bearer, body string) *httptest.ResponseRecorder {
	var request *http.Request
	if body == "" {
		request = httptest.NewRequest(method, path, nil)
	} else {
		request = httptest.NewRequest(method, path, strings.NewReader(body))
		request.Header.Set("Content-Type", "application/json")
	}
	if bearer != "" {
		request.Header.Set("Authorization", "Bearer "+bearer)
	}
	request.RemoteAddr = fmt.Sprintf("198.18.9.%d:12345", profileRouteIPCounter.Add(1)%250+1)
	response := httptest.NewRecorder()
	engine.ServeHTTP(response, request)
	return response
}

func profileRouteJobID(t *testing.T, body []byte) string {
	t.Helper()
	var payload struct {
		Data struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(body, &payload))
	return payload.Data.ID
}

// waitForProfileRouteStatus polls the status endpoint until the job reports want,
// mimicking the console polling instead of a long-held request.
func waitForProfileRouteStatus(t *testing.T, engine http.Handler, token, id, want string, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		response := profileRouteRequest(engine, http.MethodGet, "/api/performance/profile", token, "")
		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
		if strings.Contains(response.Body.String(), `"status":"`+want+`"`) {
			require.Contains(t, response.Body.String(), `"id":"`+id+`"`)
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("profile job %s did not reach status %q within %s", id, want, timeout)
}

// TestProfileDiagnosticsRoutesRequireRoot proves the sampling endpoint is
// unreachable anonymously, by a common user, or by an admin — only root — and
// that read and write scopes are not interchangeable. Diagnostics are enabled
// for the root-read case so a 200 proves authorization, not the disabled guard.
func TestProfileDiagnosticsRoutesRequireRoot(t *testing.T) {
	tokens := setupProfileRouteAuthTest(t)
	t.Setenv("ENABLE_PPROF_DIAGNOSTICS", "true")
	engine := newProfileRouteEngine(t)

	for _, test := range []struct {
		name   string
		method string
		path   string
		token  string
		body   string
		want   int
	}{
		{name: "anonymous status", method: http.MethodGet, path: "/api/performance/profile", want: http.StatusUnauthorized},
		{name: "anonymous start", method: http.MethodPost, path: "/api/performance/profile", body: `{"kind":"cpu","duration_seconds":1}`, want: http.StatusUnauthorized},
		{name: "anonymous download", method: http.MethodGet, path: "/api/performance/profile/abc/download", want: http.StatusUnauthorized},
		{name: "common user with ops read", method: http.MethodGet, path: "/api/performance/profile", token: tokens.commonUser, want: http.StatusForbidden},
		// RootAuth rejects an administrator even when the scoped token carries the
		// exact scope a root token would need.
		{name: "admin with ops read", method: http.MethodGet, path: "/api/performance/profile", token: tokens.adminOpsRead, want: http.StatusForbidden},
		{name: "admin with ops write cannot start", method: http.MethodPost, path: "/api/performance/profile", token: tokens.adminOpsWrite, body: `{"kind":"cpu","duration_seconds":1}`, want: http.StatusForbidden},
		{name: "admin with ops write cannot delete", method: http.MethodDelete, path: "/api/performance/profile/unknown", token: tokens.adminOpsWrite, want: http.StatusForbidden},
		{name: "root read scope reads status", method: http.MethodGet, path: "/api/performance/profile", token: tokens.rootOpsRead, want: http.StatusOK},
		{name: "root read scope cannot start", method: http.MethodPost, path: "/api/performance/profile", token: tokens.rootOpsRead, body: `{"kind":"cpu","duration_seconds":1}`, want: http.StatusForbidden},
		{name: "root write scope cannot read", method: http.MethodGet, path: "/api/performance/profile", token: tokens.rootOpsWrite, want: http.StatusForbidden},
	} {
		t.Run(test.name, func(t *testing.T) {
			response := profileRouteRequest(engine, test.method, test.path, test.token, test.body)
			assert.Equal(t, test.want, response.Code, response.Body.String())
			// DisableCache is mounted before RootAuth, so a rejection is uncacheable
			// too, not only the controller's success answer.
			assert.Contains(t, response.Header().Get("Cache-Control"), "no-store", "profile responses must never be cached")
			assert.NotContains(t, response.Body.String(), "/tmp/", "no store path may leak")
			assert.NotContains(t, response.Body.String(), "pprof-diagnostics")
		})
	}
}

// TestProfileDiagnosticsDisabledByDefaultOnRoute proves the routes refuse to
// collect until the operator opts in, and mark their answers uncacheable.
func TestProfileDiagnosticsDisabledByDefaultOnRoute(t *testing.T) {
	tokens := setupProfileRouteAuthTest(t)
	t.Setenv("ENABLE_PPROF_DIAGNOSTICS", "")
	t.Setenv("ENABLE_PPROF", "")
	engine := newProfileRouteEngine(t)

	response := profileRouteRequest(engine, http.MethodGet, "/api/performance/profile", tokens.rootOpsRead, "")
	require.Equal(t, http.StatusForbidden, response.Code, response.Body.String())
	assert.Contains(t, response.Body.String(), "profile diagnostics are disabled")
	assert.Equal(t, "no-store", response.Header().Get("Cache-Control"))

	response = profileRouteRequest(engine, http.MethodPost, "/api/performance/profile", tokens.rootOpsWrite, `{"kind":"cpu","duration_seconds":1}`)
	require.Equal(t, http.StatusForbidden, response.Code, response.Body.String())
	assert.Contains(t, response.Body.String(), "profile diagnostics are disabled")
}

// TestProfileDiagnosticsRouteStartPollDownload drives the console workflow: start
// returns immediately, the console polls, then downloads the finished sample.
func TestProfileDiagnosticsRouteStartPollDownload(t *testing.T) {
	tokens := setupProfileRouteAuthTest(t)
	t.Setenv("ENABLE_PPROF_DIAGNOSTICS", "true")
	engine := newProfileRouteEngine(t)

	started := profileRouteRequest(engine, http.MethodPost, "/api/performance/profile", tokens.rootOpsWrite, `{"kind":"cpu","duration_seconds":1}`)
	require.Equal(t, http.StatusOK, started.Code, started.Body.String())
	assert.Equal(t, "no-store", started.Header().Get("Cache-Control"))
	jobID := profileRouteJobID(t, started.Body.Bytes())
	require.NotEmpty(t, jobID)

	conflict := profileRouteRequest(engine, http.MethodPost, "/api/performance/profile", tokens.rootOpsWrite, `{"kind":"cpu","duration_seconds":1}`)
	require.Equal(t, http.StatusConflict, conflict.Code, conflict.Body.String())

	early := profileRouteRequest(engine, http.MethodGet, "/api/performance/profile/"+jobID+"/download", tokens.rootOpsRead, "")
	require.Equal(t, http.StatusConflict, early.Code)

	waitForProfileRouteStatus(t, engine, tokens.rootOpsRead, jobID, "completed", 25*time.Second)

	download := profileRouteRequest(engine, http.MethodGet, "/api/performance/profile/"+jobID+"/download", tokens.rootOpsRead, "")
	require.Equal(t, http.StatusOK, download.Code, download.Body.String())
	assert.Equal(t, "application/octet-stream", download.Header().Get("Content-Type"))
	assert.Contains(t, download.Header().Get("Content-Disposition"), jobID+".pprof")
	assert.Equal(t, "no-store", download.Header().Get("Cache-Control"))
	require.Greater(t, download.Body.Len(), 2)
	assert.Equal(t, byte(0x1f), download.Body.Bytes()[0], "a gzip pprof document")
	assert.Equal(t, byte(0x8b), download.Body.Bytes()[1])

	deleted := profileRouteRequest(engine, http.MethodDelete, "/api/performance/profile/"+jobID, tokens.rootOpsWrite, "")
	require.Equal(t, http.StatusOK, deleted.Code, deleted.Body.String())
	missing := profileRouteRequest(engine, http.MethodGet, "/api/performance/profile/"+jobID+"/download", tokens.rootOpsRead, "")
	require.Equal(t, http.StatusNotFound, missing.Code)
	assert.Contains(t, missing.Body.String(), "profile not found")
}

// TestProfileDiagnosticsRouteRejectsBadInputAndCancels covers every client-reachable
// rejection and the cancel path.
func TestProfileDiagnosticsRouteRejectsBadInputAndCancels(t *testing.T) {
	tokens := setupProfileRouteAuthTest(t)
	t.Setenv("ENABLE_PPROF_DIAGNOSTICS", "true")
	engine := newProfileRouteEngine(t)

	for _, body := range []string{
		`{"kind":"trace","duration_seconds":1}`,
		`{"kind":"goroutine","duration_seconds":1}`,
		`{"kind":"heap","duration_seconds":0}`,
		`{"kind":"cpu","duration_seconds":601}`,
		`{"kind":"cpu","duration_seconds":-5}`,
		`{"kind":"","duration_seconds":1}`,
		`not-json`,
	} {
		response := profileRouteRequest(engine, http.MethodPost, "/api/performance/profile", tokens.rootOpsWrite, body)
		require.Equal(t, http.StatusBadRequest, response.Code, body+" -> "+response.Body.String())
		assert.NotContains(t, response.Body.String(), "/tmp/")
	}

	missing := profileRouteRequest(engine, http.MethodDelete, "/api/performance/profile/unknown", tokens.rootOpsWrite, "")
	require.Equal(t, http.StatusNotFound, missing.Code)
	assert.Contains(t, missing.Body.String(), "profile not found")

	idle := profileRouteRequest(engine, http.MethodPost, "/api/performance/profile/cancel", tokens.rootOpsWrite, "")
	require.Equal(t, http.StatusNotFound, idle.Code, idle.Body.String())

	started := profileRouteRequest(engine, http.MethodPost, "/api/performance/profile", tokens.rootOpsWrite, `{"kind":"cpu","duration_seconds":300}`)
	require.Equal(t, http.StatusOK, started.Code, started.Body.String())
	canceled := profileRouteRequest(engine, http.MethodPost, "/api/performance/profile/cancel", tokens.rootOpsWrite, "")
	require.Equal(t, http.StatusOK, canceled.Code, canceled.Body.String())
	assert.Contains(t, canceled.Body.String(), `"status":"canceled"`)
}

// profileRouteAuditEvent reads the durable outbox obligation a mutation left.
// Outbox rows are never deleted, only stamped delivered_at, so this lookup cannot
// flake on a background drain; the delivered audit_logs row is asserted
// separately by profileRouteDeliveredAudit.
func profileRouteAuditEvent(t *testing.T, database *gorm.DB, action string) *model.AuditEventOutbox {
	t.Helper()
	var events []model.AuditEventOutbox
	require.NoError(t, database.Where("action = ?", action).Find(&events).Error)
	require.Len(t, events, 1, "exactly one audit event for %s", action)
	return &events[0]
}

// profileRouteDeliveredAudit drains the outbox explicitly and returns the
// persisted audit_logs row for the action. Waiting on a background drain would
// race the 15s ticker, so the test drives delivery and then asserts what was
// actually written to the log database.
func profileRouteDeliveredAudit(t *testing.T, database *gorm.DB, event *model.AuditEventOutbox) *model.AuditLog {
	t.Helper()
	model.DrainAuditOutbox(context.Background())

	var delivered model.AuditEventOutbox
	require.NoError(t, database.Where("event_id = ?", event.EventId).First(&delivered).Error)
	assert.NotZero(t, delivered.DeliveredAt, "the outbox row must be marked delivered, not deleted")

	var rows []model.AuditLog
	require.NoError(t, database.Where("event_id = ?", event.EventId).Find(&rows).Error)
	require.Len(t, rows, 1, "exactly one audit_logs row for event %s", event.EventId)
	return &rows[0]
}

// TestProfileDiagnosticsMutationAudit proves every profile mutation is audited and
// the download read is not: the recorded action names the operation, and no
// profile content, path or credential reaches the audit record.
func TestProfileDiagnosticsMutationAudit(t *testing.T) {
	database, tokens := setupProfileRouteAuditTest(t)
	t.Setenv("ENABLE_PPROF_DIAGNOSTICS", "true")
	engine := newProfileRouteEngine(t)

	started := profileRouteRequest(engine, http.MethodPost, "/api/performance/profile", tokens.rootOpsWrite, `{"kind":"heap","duration_seconds":1}`)
	require.Equal(t, http.StatusOK, started.Code, started.Body.String())
	jobID := profileRouteJobID(t, started.Body.Bytes())
	require.NotEmpty(t, jobID)

	event := profileRouteAuditEvent(t, database, "performance.profile_start")
	assert.Equal(t, "POST", event.Method)
	assert.Equal(t, "/api/performance/profile", event.Route)
	assert.True(t, event.Success)
	assert.NotEmpty(t, event.ActorUserId)
	assert.NotContains(t, event.ParamsJson+event.Content, jobID, "a job id is runtime state, not audit metadata")
	assert.NotContains(t, event.ParamsJson+event.Content, "pprof-diagnostics")

	delivered := profileRouteDeliveredAudit(t, database, event)
	assert.Equal(t, "performance.profile_start", delivered.Action)
	assert.Equal(t, "POST", delivered.Method)
	assert.Equal(t, "/api/performance/profile", delivered.Route)
	assert.True(t, delivered.Success)
	assert.NotEmpty(t, delivered.UserId, "the delivered row keeps its actor")
	assert.NotContains(t, delivered.Content, jobID)
	assert.NotContains(t, delivered.Content, "pprof-diagnostics")

	waitForProfileRouteStatus(t, engine, tokens.rootOpsRead, jobID, "completed", 25*time.Second)
	download := profileRouteRequest(engine, http.MethodGet, "/api/performance/profile/"+jobID+"/download", tokens.rootOpsRead, "")
	require.Equal(t, http.StatusOK, download.Code, download.Body.String())

	deleted := profileRouteRequest(engine, http.MethodDelete, "/api/performance/profile/"+jobID, tokens.rootOpsWrite, "")
	require.Equal(t, http.StatusOK, deleted.Code, deleted.Body.String())
	deleteEvent := profileRouteAuditEvent(t, database, "performance.profile_delete")
	assert.Equal(t, "DELETE", deleteEvent.Method)
	assert.Equal(t, "/api/performance/profile/:id", deleteEvent.Route)
	assert.True(t, deleteEvent.Success)

	deleteDelivered := profileRouteDeliveredAudit(t, database, deleteEvent)
	assert.Equal(t, "performance.profile_delete", deleteDelivered.Action)
	assert.Equal(t, "/api/performance/profile/:id", deleteDelivered.Route)
	assert.True(t, deleteDelivered.Success)

	// Every profile mutation carries its own action; the download read is not a
	// management mutation and never produces one of these actions.
	var events []model.AuditEventOutbox
	require.NoError(t, database.Find(&events).Error)
	actions := make([]string, 0, len(events))
	for _, row := range events {
		if strings.HasPrefix(row.Action, "performance.profile") {
			actions = append(actions, row.Action)
		}
	}
	assert.ElementsMatch(t, []string{"performance.profile_start", "performance.profile_delete"}, actions)
}
