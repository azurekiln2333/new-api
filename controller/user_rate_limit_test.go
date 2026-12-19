package controller

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/internal/testutil"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// setupUserRateLimitTestDB gives the rate limit handlers a disposable database
// holding users, the option table, and the audit log table.
func setupUserRateLimitTestDB(t *testing.T) {
	t.Helper()
	require.NoError(t, i18n.Init())
	previousDB, previousLogDB := model.DB, model.LOG_DB
	previousUserRateLimits := setting.ModelRequestRateLimitUser
	previousOptions := common.OptionMap
	previousRedisEnabled := common.RedisEnabled
	db, _ := newAuditTestDatabase(t, "sqlite", "")

	model.DB, model.LOG_DB = db, db
	setting.ModelRequestRateLimitUser = map[string][2]int{}
	common.OptionMap = map[string]string{}
	common.RedisEnabled = false
	t.Cleanup(func() {
		model.DB, model.LOG_DB = previousDB, previousLogDB
		setting.ModelRequestRateLimitUser = previousUserRateLimits
		common.OptionMap = previousOptions
		common.RedisEnabled = previousRedisEnabled
		sqlDB, err := db.DB()
		if err == nil {
			_ = sqlDB.Close()
		}
	})

	require.NoError(t, db.AutoMigrate(&model.User{}, &model.Option{}, &model.Log{}, &model.AuditLog{}, &model.SystemTask{}, &model.SystemTaskLock{}))
}

func createUserRateLimitTestUser(t *testing.T, id int, group string) {
	t.Helper()
	require.NoError(t, model.DB.Create(&model.User{
		Id:       id,
		Username: fmt.Sprintf("user%d", id),
		Group:    group,
		Role:     common.RoleCommonUser,
		Status:   common.UserStatusEnabled,
		AffCode:  fmt.Sprintf("aff%06d", id),
	}).Error)
}

func performAdminUserRateLimitRequest(t *testing.T, handler gin.HandlerFunc, method, path, body string, params gin.Params) *httptest.ResponseRecorder {
	t.Helper()
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(method, path, strings.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Params = params
	c.Set("id", 1)
	c.Set("role", common.RoleRootUser)
	handler(c)
	return recorder
}

func TestUpdateUserRateLimitOverridesGroupForOneUser(t *testing.T) {
	setupUserRateLimitTestDB(t)
	createUserRateLimitTestUser(t, 101, "vip")
	createUserRateLimitTestUser(t, 102, "vip")

	params := gin.Params{{Key: "id", Value: "101"}}
	response := performAdminUserRateLimitRequest(t, UpdateUserRateLimit, http.MethodPut, "/api/user/101/rate_limit",
		`{"total_count":0,"success_count":7}`, params)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())

	total, success, found := setting.GetUserRateLimit(101)
	assert.True(t, found)
	assert.Equal(t, 0, total)
	assert.Equal(t, 7, success)
	_, _, found = setting.GetUserRateLimit(102)
	assert.False(t, found, "a sibling in the same group must keep following the group limit")

	// The override is persisted as an option so other nodes pick it up on sync.
	var option model.Option
	require.NoError(t, model.DB.First(&option, "key = ?", "ModelRequestRateLimitUser").Error)
	assert.JSONEq(t, `{"101":[0,7]}`, option.Value)

	response = performAdminUserRateLimitRequest(t, DeleteUserRateLimit, http.MethodDelete, "/api/user/101/rate_limit", "", params)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	_, _, found = setting.GetUserRateLimit(101)
	assert.False(t, found, "clearing the override returns the user to the group limit")
}

func TestUpdateUserRateLimitRejectsInvalidValues(t *testing.T) {
	setupUserRateLimitTestDB(t)
	createUserRateLimitTestUser(t, 111, "vip")

	response := performAdminUserRateLimitRequest(t, UpdateUserRateLimit, http.MethodPut, "/api/user/111/rate_limit",
		`{"total_count":5,"success_count":0}`, gin.Params{{Key: "id", Value: "111"}})
	assert.Equal(t, http.StatusOK, response.Code)
	assert.Contains(t, response.Body.String(), `"success":false`)
	_, _, found := setting.GetUserRateLimit(111)
	assert.False(t, found)
}

func TestClearGroupUserRateLimitsOnlyClearsTargetGroup(t *testing.T) {
	setupUserRateLimitTestDB(t)
	createUserRateLimitTestUser(t, 121, "vip")
	createUserRateLimitTestUser(t, 122, "vip")
	createUserRateLimitTestUser(t, 123, "default")
	require.NoError(t, setting.UpdateModelRequestRateLimitUserByJSONString(
		`{"121":[0,5],"122":[0,6],"123":[0,7]}`))

	response := performAdminUserRateLimitRequest(t, ClearGroupUserRateLimits, http.MethodPost, "/api/user/rate_limit/clear_group",
		`{"group":"vip"}`, nil)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	assert.Contains(t, response.Body.String(), `"cleared":2`)

	_, _, found := setting.GetUserRateLimit(121)
	assert.False(t, found)
	_, _, found = setting.GetUserRateLimit(122)
	assert.False(t, found)
	_, success, found := setting.GetUserRateLimit(123)
	assert.True(t, found, "users outside the target group keep their manual settings")
	assert.Equal(t, 7, success)
}

// TestLoginRateLimitCountsOnlyFailedCredentials drives the real login handler
// behind LoginAttemptRateLimit: successful sign-ins never spend the IP login
// allowance, while wrong passwords are limited per account+IP and per IP.
func TestLoginRateLimitCountsOnlyFailedCredentials(t *testing.T) {
	gin.SetMode(gin.TestMode)
	require.NoError(t, i18n.Init())
	previousDB, previousLogDB := model.DB, model.LOG_DB
	previousSessionSecret := common.SessionSecret
	previousPasswordLogin := common.PasswordLoginEnabled
	previousTurnstile := common.TurnstileCheckEnabled
	previousCritical, previousNum, previousDuration := common.CriticalRateLimitEnable, common.CriticalRateLimitNum, common.CriticalRateLimitDuration
	common.RedisEnabled = false
	common.TurnstileCheckEnabled = false
	common.PasswordLoginEnabled = true
	common.CriticalRateLimitEnable, common.CriticalRateLimitNum, common.CriticalRateLimitDuration = true, 3, 60
	db, _ := newAuditTestDatabase(t, "sqlite", "")
	model.DB, model.LOG_DB = db, db
	common.SessionSecret = "login-rate-limit-test-secret"
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.UserSession{}, &model.SessionSigningKeyEpoch{}, &model.AuditLog{}, &model.AuthFlow{}, &model.TwoFA{}, &model.PasskeyCredential{}))
	testutil.PrepareSessionSigningKey(t, db)
	users := []model.User{
		{Username: "loginhash-alice", Password: "placeholder", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, Group: "default", AffCode: "login-rate-limit-alice", AuthVersion: 1},
		{Username: "loginhash-bob", Password: "placeholder", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, Group: "default", AffCode: "login-rate-limit-bob", AuthVersion: 1},
	}
	for i := range users {
		hashed, hashErr := common.Password2Hash("Login-Rate-Limit-Passw0rd!")
		require.NoError(t, hashErr)
		users[i].Password = hashed
		require.NoError(t, db.Create(&users[i]).Error)
	}
	t.Cleanup(func() {
		model.DB, model.LOG_DB = previousDB, previousLogDB
		common.SessionSecret = previousSessionSecret
		common.PasswordLoginEnabled = previousPasswordLogin
		common.TurnstileCheckEnabled = previousTurnstile
		common.CriticalRateLimitEnable, common.CriticalRateLimitNum, common.CriticalRateLimitDuration = previousCritical, previousNum, previousDuration
		common.RedisEnabled = false
		sqlDB, err := db.DB()
		if err == nil {
			_ = sqlDB.Close()
		}
	})
	engine := gin.New()
	require.NoError(t, engine.SetTrustedProxies(nil))
	engine.POST("/api/user/login", middleware.LoginAttemptRateLimit(), Login)
	login := func(ip, username, password string) *httptest.ResponseRecorder {
		body, err := common.Marshal(map[string]string{"username": username, "password": password})
		require.NoError(t, err)
		request := httptest.NewRequest(http.MethodPost, "/api/user/login", strings.NewReader(string(body)))
		request.RemoteAddr = ip + ":12345"
		request.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		engine.ServeHTTP(response, request)
		return response
	}

	const ok = "Login-Rate-Limit-Passw0rd!"
	for attempt := range 20 {
		response := login("192.0.2.20", "loginhash-alice", ok)
		require.Equal(t, http.StatusOK, response.Code, "login %d: %s", attempt+1, response.Body.String())
		var payload struct {
			Success bool   `json:"success"`
			Message string `json:"message"`
		}
		require.NoError(t, common.Unmarshal(response.Body.Bytes(), &payload))
		require.True(t, payload.Success, "successful login %d: %s", attempt+1, response.Body.String())
	}

	// Wrong passwords for two different accounts behind the same NAT address
	// share the IP login bucket and are limited after its allowance.
	for attempt := range 3 {
		response := login("192.0.2.21", fmt.Sprintf("login-unknown-%d", attempt), "wrong-password")
		require.Equal(t, http.StatusOK, response.Code, "failed attempt %d reaches the handler: %s", attempt+1, response.Body.String())
		assert.Contains(t, response.Body.String(), "incorrect", "failed attempt %d is rejected as a credential", attempt+1)
	}
	limited := login("192.0.2.21", "login-unknown-next", "wrong-password")
	require.Equal(t, http.StatusTooManyRequests, limited.Code, "the IP bucket rejects the next attempt: %s", limited.Body.String())

	// A successful login from another address is unaffected by the exhausted
	// bucket, and its own address is not charged by the failure above.
	response := login("192.0.2.22", "loginhash-bob", ok)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	assert.Contains(t, response.Body.String(), `"success":true`)
	user, err := model.GetUserById(users[1].Id, false)
	require.NoError(t, err)
	assert.Greater(t, user.LastLoginAt, int64(0), "the successful login reached the real handler")
}

// TestLoginAttemptRateLimitFlows checks the server-side login flows beyond
// password login: OAuth redirects, session refresh/logout, registration and
// the authorization-required answers never spend the IP login, registration or
// session-maintenance buckets.
func TestLoginAttemptRateLimitFlows(t *testing.T) {
	gin.SetMode(gin.TestMode)
	require.NoError(t, i18n.Init())
	previousDB, previousLogDB := model.DB, model.LOG_DB
	previousSessionSecret := common.SessionSecret
	previousPasswordLogin, previousRegister := common.PasswordLoginEnabled, common.RegisterEnabled
	previousPasswordRegister := common.PasswordRegisterEnabled
	previousTurnstile := common.TurnstileCheckEnabled
	previousCritical, previousNum, previousDuration := common.CriticalRateLimitEnable, common.CriticalRateLimitNum, common.CriticalRateLimitDuration
	previousOAuthGitHub := common.GitHubOAuthEnabled
	common.RedisEnabled = false
	common.TurnstileCheckEnabled = false
	common.PasswordLoginEnabled, common.RegisterEnabled, common.PasswordRegisterEnabled = true, true, true
	common.GitHubOAuthEnabled = true
	common.CriticalRateLimitEnable, common.CriticalRateLimitNum, common.CriticalRateLimitDuration = true, 3, 60
	db, _ := newAuditTestDatabase(t, "sqlite", "")
	model.DB, model.LOG_DB = db, db
	common.SessionSecret = "login-flow-rate-limit-test-secret"
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.UserSession{}, &model.SessionSigningKeyEpoch{}, &model.AuditLog{}, &model.AuthFlow{}, &model.TwoFA{}, &model.PasskeyCredential{}, &model.Invitation{}))
	testutil.PrepareSessionSigningKey(t, db)
	hashed, err := common.Password2Hash("Login-Flow-Rate-Limit-Passw0rd!")
	require.NoError(t, err)
	user := model.User{Username: "loginflow-alice", Password: hashed, Role: common.RoleCommonUser, Status: common.UserStatusEnabled, Group: "default", AffCode: "login-flow-alice", AuthVersion: 1}
	require.NoError(t, db.Create(&user).Error)
	t.Cleanup(func() {
		model.DB, model.LOG_DB = previousDB, previousLogDB
		common.SessionSecret = previousSessionSecret
		common.PasswordLoginEnabled, common.RegisterEnabled, common.PasswordRegisterEnabled = previousPasswordLogin, previousRegister, previousPasswordRegister
		common.TurnstileCheckEnabled = previousTurnstile
		common.CriticalRateLimitEnable, common.CriticalRateLimitNum, common.CriticalRateLimitDuration = previousCritical, previousNum, previousDuration
		common.GitHubOAuthEnabled = previousOAuthGitHub
		common.RedisEnabled = false
		sqlDB, dbErr := db.DB()
		if dbErr == nil {
			_ = sqlDB.Close()
		}
	})
	engine := gin.New()
	require.NoError(t, engine.SetTrustedProxies(nil))
	engine.POST("/api/user/login", middleware.LoginAttemptRateLimit(), Login)
	engine.POST("/api/user/login/2fa", middleware.LoginAttemptRateLimit(), Verify2FALogin)
	engine.POST("/api/user/login/verify", middleware.LoginAttemptRateLimit(), VerifyLogin)
	engine.POST("/api/user/auth/refresh", middleware.CriticalRateLimitFor(middleware.CriticalScopeRefresh), RefreshAuth)
	engine.POST("/api/user/auth/logout", middleware.CriticalRateLimitFor(middleware.CriticalScopeLogout), AuthLogout)
	engine.POST("/api/user/register", middleware.CriticalRateLimitFor(middleware.CriticalScopeRegistration), Register)
	engine.POST("/api/oauth/state", middleware.LoginAttemptRateLimit(), GenerateOAuthCode)
	engine.GET("/api/oauth/:provider", middleware.LoginAttemptRateLimit(), HandleOAuth)
	send := func(method, path, ip, body string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(method, path, strings.NewReader(body))
		request.RemoteAddr = ip + ":12345"
		request.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		engine.ServeHTTP(response, request)
		return response
	}

	// Invalid / unauthorized answers from the authorization-required login
	// endpoints are not credential guesses: they must not spend the IP bucket.
	for attempt := range 10 {
		for _, endpoint := range []struct{ method, path, body string }{
			{http.MethodPost, "/api/user/login/2fa", `{}`},
			{http.MethodPost, "/api/user/login/verify", `{}`},
			{http.MethodPost, "/api/oauth/state", `{}`},
			{http.MethodGet, "/api/oauth/github", ``},
		} {
			response := send(endpoint.method, endpoint.path, "192.0.2.30", endpoint.body)
			require.NotEqual(t, http.StatusTooManyRequests, response.Code, "%s attempt %d: %s", endpoint.path, attempt+1, response.Body.String())
			require.NotEqual(t, http.StatusNotFound, response.Code, "%s is registered", endpoint.path)
			assert.NotContains(t, response.Body.String(), "RATE_LIMIT_EXCEEDED", "%s must not be treated as a failed credential", endpoint.path)
		}
	}
	// The bucket is still empty: one wrong password is evaluated, not limited.
	wrong := send(http.MethodPost, "/api/user/login", "192.0.2.30", `{"username":"loginflow-alice","password":"wrong"}`)
	require.Equal(t, http.StatusOK, wrong.Code, wrong.Body.String())
	assert.Contains(t, wrong.Body.String(), "incorrect")

	// Session refresh and logout are per-IP buckets: 20+10 requests from both a
	// signed-in administrator and an ordinary browser keep working.
	for attempt := range 25 {
		response := send(http.MethodPost, "/api/user/auth/refresh", "192.0.2.31", `{}`)
		require.Equal(t, http.StatusUnauthorized, response.Code, "refresh %d: %s", attempt+1, response.Body.String())
		response = send(http.MethodPost, "/api/user/auth/logout", "192.0.2.31", `{}`)
		require.Equal(t, http.StatusOK, response.Code, "logout %d: %s", attempt+1, response.Body.String())
	}

	// Registration stays IP-limited like every anonymous public endpoint: a
	// flood of registration attempts (including invalid invitations) is an
	// abuse signal, so the registration bucket does count them.
	var lastRegistration *httptest.ResponseRecorder
	for range 10 {
		lastRegistration = send(http.MethodPost, "/api/user/register", "192.0.2.32", `{"username":"newuser","password":"Login-Flow-Rate-Limit-Passw0rd!","invitation_code":"private-invitation"`)
	}
	require.Equal(t, http.StatusTooManyRequests, lastRegistration.Code, lastRegistration.Body.String())
	assert.Contains(t, lastRegistration.Body.String(), "RATE_LIMIT_EXCEEDED")
}
