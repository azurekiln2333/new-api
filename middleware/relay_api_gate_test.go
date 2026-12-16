package middleware

import (
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// setupRelayApiGateTest creates a private SQLite database, a Root user, an
// enabled admin key, an enabled ordinary key and a disabled admin key.
func setupRelayApiGateTest(t *testing.T) (adminKey, userKey, disabledAdminKey string) {
	t.Helper()
	require.NoError(t, i18n.Init())
	previousDB := model.DB
	previousEnabled := common.RedisEnabled
	db, err := gorm.Open(sqlite.Open("file:relaygate-"+t.Name()+"?mode=memory&cache=shared"), &gorm.Config{Logger: logger.Discard})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.Token{}))
	model.DB = db
	common.RedisEnabled = false
	t.Cleanup(func() {
		model.DB = previousDB
		common.RedisEnabled = previousEnabled
		ResetRelayApiGateCache()
	})
	adminKey = "relaygateadminkey0123456789abcdefghijklmnopqrstuvwxyz"
	userKey = "relaygateuserkey0123456789abcdefghijklmnopqrstuvwxyz"
	disabledAdminKey = "relaygatedisabledadminkey0123456789abcdefghijklmnop"
	makeUser := func(name string, role int, status int, key string) {
		user := model.User{Username: name, Password: "x", Role: role, Status: status, Group: "default", AffCode: name + "-aff"}
		require.NoError(t, db.Create(&user).Error)
		require.NoError(t, db.Create(&model.Token{
			UserId: user.Id, Key: key, Name: name, Status: common.TokenStatusEnabled,
			ExpiredTime: -1, UnlimitedQuota: true,
		}).Error)
	}
	makeUser("gate-root", common.RoleRootUser, common.UserStatusEnabled, adminKey)
	makeUser("gate-user", common.RoleCommonUser, common.UserStatusEnabled, userKey)
	makeUser("gate-disabled-admin", common.RoleAdminUser, common.UserStatusDisabled, disabledAdminKey)
	return adminKey, userKey, disabledAdminKey
}

func setRelayApiGateEnabled(t *testing.T, enabled bool) {
	t.Helper()
	previous := model.CurrentRequestPolicy()
	relayApiSwitchWasEnabled.Store(true)
	ResetRelayApiGateCache()
	options := make(map[string]string, len(previous.Options)+1)
	for key, value := range previous.Options {
		options[key] = value
	}
	options[model.RelayApiEnabledOption] = "false"
	if enabled {
		options[model.RelayApiEnabledOption] = "true"
	}
	snapshot, err := model.BuildRequestPolicy(options)
	require.NoError(t, err)
	model.ReplaceRequestPolicySnapshot(snapshot)
	t.Cleanup(func() { model.ReplaceRequestPolicySnapshot(previous) })
}

func newRelayApiGateRouter() *gin.Engine {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	reached := func(c *gin.Context) { c.String(http.StatusOK, "reached") }
	engine.GET("/v1/chat/completions", RelayApiGate(), reached)
	engine.GET("/v1beta/models/gemini:generateContent", RelayApiGate(), reached)
	engine.GET("/api/status", reached)
	engine.GET("/pg/chat/completions", reached)
	return engine
}

func TestRelayApiGateDisabledRejectsBeforeAuthAndExemptsAdmin(t *testing.T) {
	adminKey, userKey, disabledAdminKey := setupRelayApiGateTest(t)
	setRelayApiGateEnabled(t, false)
	engine := newRelayApiGateRouter()
	cases := []struct {
		name       string
		path       string
		headerKey  string
		headerVal  string
		query      string
		wantStatus int
		wantBody   string
	}{
		{"no key", "/v1/chat/completions", "", "", "", http.StatusServiceUnavailable, ""},
		{"ordinary key denied", "/v1/chat/completions", "Authorization", "Bearer " + userKey, "", http.StatusServiceUnavailable, ""},
		{"invalid key denied", "/v1/chat/completions", "Authorization", "Bearer not-a-real-key", "", http.StatusServiceUnavailable, ""},
		{"disabled admin denied", "/v1/chat/completions", "Authorization", "Bearer " + disabledAdminKey, "", http.StatusServiceUnavailable, ""},
		{"admin bearer allowed", "/v1/chat/completions", "Authorization", "Bearer " + adminKey, "", http.StatusOK, "reached"},
		{"admin sk-prefixed bearer allowed", "/v1/chat/completions", "Authorization", "Bearer sk-" + adminKey, "", http.StatusOK, "reached"},
		{"admin sk-prefixed channel-pinned bearer allowed", "/v1/chat/completions", "Authorization", "Bearer sk-" + adminKey + "-42", "", http.StatusOK, "reached"},
		{"admin mj-api-secret allowed", "/v1/chat/completions", "mj-api-secret", "sk-" + adminKey, "", http.StatusOK, "reached"},
		{"admin ws subprotocol allowed", "/v1/chat/completions", "Sec-WebSocket-Protocol", "realtime, openai-insecure-api-key.sk-" + adminKey, "", http.StatusOK, "reached"},
		{"admin x-api-key allowed", "/v1beta/models/gemini:generateContent", "x-api-key", "sk-" + adminKey, "", http.StatusOK, "reached"},
		{"admin query key allowed", "/v1/chat/completions", "", "", "sk-" + adminKey, http.StatusOK, "reached"},
		{"api route untouched", "/api/status", "", "", "", http.StatusOK, "reached"},
		{"playground route untouched", "/pg/chat/completions", "", "", "", http.StatusOK, "reached"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ResetRelayApiGateCache()
			request := httptest.NewRequest(http.MethodGet, tc.path, nil)
			if tc.headerKey != "" {
				request.Header.Set(tc.headerKey, tc.headerVal)
			}
			if tc.query != "" {
				request.URL.RawQuery = "key=" + tc.query
			}
			response := httptest.NewRecorder()
			engine.ServeHTTP(response, request)
			assert.Equal(t, tc.wantStatus, response.Code)
			if tc.wantBody != "" {
				assert.Equal(t, tc.wantBody, response.Body.String())
			} else {
				assert.Contains(t, response.Body.String(), model.DefaultRelayApiDisabledMessage)
			}
		})
	}
}

func TestRelayApiGateDenyCacheSkipsRepeatedLookupForFiveSeconds(t *testing.T) {
	_, userKey, _ := setupRelayApiGateTest(t)
	setRelayApiGateEnabled(t, false)
	engine := newRelayApiGateRouter()

	var lookups atomic.Int64
	require.NoError(t, model.DB.Callback().Query().After("gorm:query").Register("count_gate_lookups", func(*gorm.DB) { lookups.Add(1) }))
	request := func() *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, "/v1/chat/completions", nil)
		r.Header.Set("Authorization", "Bearer "+userKey)
		response := httptest.NewRecorder()
		engine.ServeHTTP(response, r)
		return response
	}
	first := request()
	require.Equal(t, http.StatusServiceUnavailable, first.Code)
	assert.Contains(t, first.Body.String(), `"code":"relay_api_disabled"`)
	assert.Contains(t, first.Body.String(), `"type":"new_api_error"`)
	afterFirst := lookups.Load()
	require.Greater(t, afterFirst, int64(0), "first denied request resolves the credential")
	for range 5 {
		assert.Equal(t, http.StatusServiceUnavailable, request().Code)
	}
	assert.Equal(t, afterFirst, lookups.Load(), "repeated denied requests within 5s never hit the database again")
	// The cache stores only a digest: the plaintext key must not appear in it.
	digest := relayApiDenyDigest(userKey)
	relayApiDeny.mu.Lock()
	_, cached := relayApiDeny.entries[digest]
	relayApiDeny.mu.Unlock()
	assert.True(t, cached)
}

func TestRelayApiGateReEnableClearsCacheAndGrantsImmediateRecovery(t *testing.T) {
	_, userKey, _ := setupRelayApiGateTest(t)
	setRelayApiGateEnabled(t, false)
	engine := newRelayApiGateRouter()
	request := func() *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, "/v1/chat/completions", nil)
		r.Header.Set("Authorization", "Bearer "+userKey)
		response := httptest.NewRecorder()
		engine.ServeHTTP(response, r)
		return response
	}
	require.Equal(t, http.StatusServiceUnavailable, request().Code)
	require.True(t, relayApiDenyCached(relayApiDenyDigest(userKey)))

	setRelayApiGateEnabled(t, true)
	assert.Equal(t, http.StatusOK, request().Code, "switching the master switch on recovers immediately")

	setRelayApiGateEnabled(t, false)
	ResetRelayApiGateCache()
	require.Equal(t, http.StatusServiceUnavailable, request().Code)
	setRelayApiGateEnabled(t, true)
	assert.False(t, relayApiDenyCached(relayApiDenyDigest(userKey)), "enable transition clears the deny cache")
	assert.Equal(t, http.StatusOK, request().Code)
}

func TestRelayApiGateEnabledIsSingleAtomicReadWithoutLookups(t *testing.T) {
	_, userKey, _ := setupRelayApiGateTest(t)
	setRelayApiGateEnabled(t, true)
	engine := newRelayApiGateRouter()
	var lookups atomic.Int64
	require.NoError(t, model.DB.Callback().Query().After("gorm:query").Register("count_enabled_lookups", func(*gorm.DB) { lookups.Add(1) }))
	r := httptest.NewRequest(http.MethodGet, "/v1/chat/completions", nil)
	r.Header.Set("Authorization", "Bearer "+userKey)
	response := httptest.NewRecorder()
	engine.ServeHTTP(response, r)
	assert.Equal(t, http.StatusOK, response.Code)
	assert.Zero(t, lookups.Load(), "enabled switch performs no database lookup before reaching the downstream handler")
}
