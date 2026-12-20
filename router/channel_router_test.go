package router

import (
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/authz"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestChannelDefaultBaseURLsRequireReadPermission(t *testing.T) {
	assertChannelRoutePermission(t, http.MethodGet, "/default_base_urls", authz.ChannelRead, controller.GetChannelDefaultBaseURLs)

	gin.SetMode(gin.TestMode)
	engine := gin.New()
	registerChannelRoutes(engine.Group("/api"))
	recorder := httptest.NewRecorder()
	engine.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/api/channel/default_base_urls", nil))
	assert.Equal(t, http.StatusUnauthorized, recorder.Code)
}

func TestChannelStatusRoutesUseExpectedPermissions(t *testing.T) {
	assertChannelRoutePermission(t, http.MethodPost, "/:id/model_unavailable/restore", authz.ChannelOperate, controller.RestoreChannelModelUnavailability)
	assertChannelRoutePermission(t, http.MethodGet, "/concurrency", authz.ChannelRead, controller.GetChannelConcurrency)
	assertChannelRoutePermission(t, http.MethodPost, "/concurrency/refresh", authz.ChannelOperate, controller.RefreshChannelConcurrency)
	assertChannelRoutePermission(t, http.MethodGet, "/priority/order", authz.ChannelRead, controller.GetChannelPriorityOrder)
	assertChannelRoutePermission(t, http.MethodPost, "/priority/reorder", authz.ChannelWrite, controller.ReorderChannelPriority)
	assertChannelRoutePermission(t, http.MethodGet, "/model_priority/models", authz.ChannelRead, controller.GetModelChannelPriorityModels)
	assertChannelRoutePermission(t, http.MethodGet, "/model_priority/order", authz.ChannelRead, controller.GetModelChannelPriorityOrder)
	assertChannelRoutePermission(t, http.MethodPost, "/model_priority/reorder", authz.ChannelWrite, controller.ReorderModelChannelPriority)
	assertChannelRoutePermission(t, http.MethodPost, "/model_priority/reset", authz.ChannelWrite, controller.ResetModelChannelPriority)
	assertChannelRoutePermission(t, http.MethodGet, "/model_key_route/order", authz.ChannelRead, controller.GetModelKeyRouteOrder)
	assertChannelRoutePermission(t, http.MethodPost, "/model_key_route/order", authz.ChannelWrite, controller.SaveModelKeyRouteOrder)
	assertChannelRoutePermission(t, http.MethodPost, "/model_key_route/settings", authz.ChannelWrite, controller.SaveModelKeyRouteSettings)
	assertChannelRoutePermission(t, http.MethodPost, "/model_key_route/settings/batch", authz.ChannelWrite, controller.SaveModelKeyRouteSettingsBatch)
	assertChannelRoutePermission(t, http.MethodPost, "/model_key_route/reset", authz.ChannelWrite, controller.ResetModelKeyRouteOrder)
	assertChannelRoutePermission(t, http.MethodPost, "/model_key_route/apply_global", authz.ChannelWrite, controller.ApplyGlobalModelKeyRoute)
	assertChannelRoutePermission(t, http.MethodGet, "/:id/vllm/status", authz.ChannelRead, controller.GetVLLMChannelStatus)
	assertChannelRoutePermission(t, http.MethodGet, "/:id/sglang/status", authz.ChannelRead, controller.GetSGLangChannelStatus)
	assertChannelRoutePermission(t, http.MethodGet, "/:id/checkin", authz.ChannelRead, controller.GetChannelCheckin)
	assertChannelRoutePermission(t, http.MethodPost, "/:id/checkin/status", authz.ChannelOperate, controller.RequestChannelCheckinStatus)
	assertChannelRoutePermission(t, http.MethodPost, "/:id/checkin", authz.ChannelOperate, controller.RequestChannelCheckin)
	assertChannelRoutePermission(t, http.MethodPost, "/:id/status", authz.ChannelOperate, controller.UpdateChannelStatus)
	assertChannelRoutePermission(t, http.MethodPost, "/:id/hidden", authz.ChannelOperate, controller.UpdateChannelHidden)
	assertChannelRoutePermission(t, http.MethodPost, "/status/batch", authz.ChannelOperate, controller.BatchUpdateChannelStatus)
	assertChannelRoutePermission(t, http.MethodPut, "/", authz.ChannelWrite, controller.UpdateChannel)
	// Fingerprint plaza: reading snapshots is read-only, spending a paid probe
	// needs operate, and a routing correction needs write rights.
	assertChannelRoutePermission(t, http.MethodGet, "/:id/fingerprint/snapshots", authz.ChannelRead, controller.GetChannelFingerprintSnapshots)
	assertChannelRoutePermission(t, http.MethodPost, "/:id/fingerprint/recheck", authz.ChannelOperate, controller.RecheckChannelModelFingerprint)
	assertChannelRoutePermission(t, http.MethodPost, "/:id/fingerprint/mapping/preview", authz.ChannelWrite, controller.PreviewChannelFingerprintMapping)
	assertChannelRoutePermission(t, http.MethodPost, "/:id/fingerprint/mapping", authz.ChannelWrite, controller.ApplyChannelFingerprintMapping)
}

func TestChannelConcurrencyRequiresAuthentication(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	registerChannelRoutes(engine.Group("/api"))

	recorder := httptest.NewRecorder()
	engine.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/api/channel/concurrency?ids=1", nil))
	assert.Equal(t, http.StatusUnauthorized, recorder.Code)

	recorder = httptest.NewRecorder()
	engine.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/api/channel/concurrency/refresh", nil))
	assert.Equal(t, http.StatusUnauthorized, recorder.Code)
}

func TestChannelConcurrencyRefreshRequiresOperate(t *testing.T) {
	fixture := setupAdminChannelSurfaceFixture(t)
	path := "/api/channel/concurrency/refresh"
	require.NoError(t, authz.SetUserPermissions(fixture.ordinaryId, authz.PermissionsMap{
		authz.ResourceChannel: {authz.ActionOperate: true},
	}))
	require.NoError(t, authz.SetUserPermissions(fixture.adminId, authz.PermissionsMap{
		authz.ResourceChannel: {authz.ActionRead: true, authz.ActionOperate: false},
	}))
	operatePAT := createAdminSurfacePAT(t, fixture.adminId, authz.ChannelOperate)
	for _, test := range []struct {
		name, credential string
		status           int
	}{
		{"anonymous", "", http.StatusUnauthorized},
		{"ordinary user with grant", fixture.ordinarySession, http.StatusForbidden},
		{"read-only administrator", fixture.adminSession, http.StatusForbidden},
		{"operate PAT without owner permission", operatePAT, http.StatusForbidden},
		{"read-only PAT", fixture.adminPAT, http.StatusForbidden},
	} {
		t.Run(test.name, func(t *testing.T) {
			response := fixture.request(http.MethodPost, path, test.credential, "")
			assert.Equal(t, test.status, response.Code, response.Body.String())
		})
	}
	read := fixture.request(http.MethodGet, "/api/channel/concurrency?ids="+strconv.Itoa(fixture.channelId), fixture.adminPAT, "")
	assert.Equal(t, http.StatusOK, read.Code, "GET retains ChannelRead")
	require.NoError(t, authz.SetUserPermissions(fixture.adminId, authz.PermissionsMap{
		authz.ResourceChannel: {authz.ActionOperate: true},
	}))
	root := &model.User{Username: "capacity-refresh-root", Role: common.RoleRootUser,
		Status: common.UserStatusEnabled, Group: "default", AffCode: "capacity-refresh-root", AuthVersion: 1}
	require.NoError(t, fixture.database.Create(root).Error)
	bundle, err := service.CreateLoginSession(root.Id, "password", "127.0.0.1", "capacity-refresh-root")
	require.NoError(t, err)
	for _, credential := range []string{fixture.adminSession, operatePAT, bundle.AccessToken} {
		response := fixture.request(http.MethodPost, path, credential, "")
		require.Equal(t, http.StatusOK, response.Code)
		var body map[string]any
		require.NoError(t, common.Unmarshal(response.Body.Bytes(), &body))
		assert.Equal(t, true, body["success"], response.Body.String())
		assert.Equal(t, map[string]any{"expired_owners": float64(0), "retired_boot_owners": float64(0)}, body["data"])
	}
}

func TestChannelCheckinRoutesRequireAuthenticationAndPermissions(t *testing.T) {
	assertChannelRoutePermission(t, http.MethodGet, "/:id/checkin", authz.ChannelRead, controller.GetChannelCheckin)
	assertChannelRoutePermission(t, http.MethodPost, "/:id/checkin/status", authz.ChannelOperate, controller.RequestChannelCheckinStatus)
	assertChannelRoutePermission(t, http.MethodPost, "/:id/checkin", authz.ChannelOperate, controller.RequestChannelCheckin)

	gin.SetMode(gin.TestMode)
	engine := gin.New()
	registerChannelRoutes(engine.Group("/api"))
	for _, method := range []string{http.MethodGet, http.MethodPost} {
		target := "/api/channel/1/checkin"
		if method == http.MethodPost {
			target = "/api/channel/1/checkin/status"
		}
		recorder := httptest.NewRecorder()
		engine.ServeHTTP(recorder, httptest.NewRequest(method, target, nil))
		assert.Equal(t, http.StatusUnauthorized, recorder.Code, "%s %s must reject anonymous callers", method, target)
	}
}

func TestAdminChannelHiddenRequiresOperateAndPreservesConfiguration(t *testing.T) {
	fixture := setupAdminChannelSurfaceFixture(t)
	path := "/api/channel/" + strconv.Itoa(fixture.channelId) + "/hidden"
	operatePAT := createAdminSurfacePAT(t, fixture.adminId, authz.ChannelOperate)
	var baseline model.Channel
	require.NoError(t, fixture.database.First(&baseline, fixture.channelId).Error)
	require.False(t, baseline.Hidden)
	require.NoError(t, authz.SetUserPermissions(fixture.ordinaryId, authz.PermissionsMap{
		authz.ResourceChannel: {authz.ActionOperate: true},
	}))
	require.NoError(t, authz.SetUserPermissions(fixture.adminId, authz.PermissionsMap{
		authz.ResourceChannel: {authz.ActionOperate: false},
	}))
	// Exercise the production AdminAuth, live session validation, Casbin and
	// scoped-PAT guards. An ordinary user's explicit grant cannot replace role.
	for _, test := range []struct {
		name, credential string
		status           int
	}{
		{name: "anonymous", status: http.StatusUnauthorized},
		{name: "ordinary with operate grant", credential: fixture.ordinarySession, status: http.StatusForbidden},
		{name: "admin without operate", credential: fixture.adminSession, status: http.StatusForbidden},
		{name: "operate PAT without owner permission", credential: operatePAT, status: http.StatusForbidden},
		{name: "read-only PAT", credential: fixture.adminPAT, status: http.StatusForbidden},
	} {
		t.Run(test.name, func(t *testing.T) {
			response := fixture.request(http.MethodPost, path, test.credential, `{"hidden":true}`)
			require.Equal(t, test.status, response.Code, response.Body.String())
			var stored model.Channel
			require.NoError(t, fixture.database.First(&stored, fixture.channelId).Error)
			assert.Equal(t, baseline, stored, "rejected visibility updates must not mutate the channel")
		})
	}
	require.NoError(t, authz.SetUserPermissions(fixture.adminId, authz.PermissionsMap{
		authz.ResourceChannel: {authz.ActionOperate: true},
	}))
	baselineInfo := make(map[string]common.RawMessage)
	if baseline.OtherInfo != "" {
		require.NoError(t, common.UnmarshalJsonStr(baseline.OtherInfo, &baselineInfo))
	}
	var previousEpoch string
	for _, test := range []struct {
		name, credential string
		hidden           bool
	}{
		{name: "admin session hides", credential: fixture.adminSession, hidden: true},
		{name: "scoped PAT unhides", credential: operatePAT, hidden: false},
	} {
		t.Run(test.name, func(t *testing.T) {
			body := `{"hidden":` + strconv.FormatBool(test.hidden) + `,"status":2,"name":"forged","key":"forged"}`
			response := fixture.request(http.MethodPost, path, test.credential, body)
			require.Equal(t, http.StatusOK, response.Code, response.Body.String())
			var result struct {
				Success bool `json:"success"`
				Data    bool `json:"data"`
			}
			require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
			require.True(t, result.Success, response.Body.String())
			assert.Equal(t, test.hidden, result.Data)
			var stored model.Channel
			require.NoError(t, fixture.database.First(&stored, fixture.channelId).Error)
			var info map[string]common.RawMessage
			require.NoError(t, common.UnmarshalJsonStr(stored.OtherInfo, &info))
			var epoch string
			require.NoError(t, common.Unmarshal(info["visibility_revision"], &epoch))
			revision, err := strconv.ParseInt(epoch, 10, 64)
			require.NoError(t, err)
			require.Positive(t, revision)
			assert.Equal(t, strconv.FormatInt(revision, 10), epoch)
			assert.NotEqual(t, previousEpoch, epoch, "each toggle gets its own durable revision")
			previousEpoch = epoch
			var syncTask model.SystemTask
			require.NoError(t, fixture.database.First(&syncTask, revision).Error)
			assert.Equal(t, model.SyncTaskType(model.SyncTopicChannels), syncTask.Type)
			delete(info, "visibility_revision")
			assert.Equal(t, baselineInfo, info, "all existing metadata stays unchanged")
			expected := baseline
			expected.Hidden = test.hidden
			stored.OtherInfo = baseline.OtherInfo
			assert.Equal(t, expected, stored, "the dedicated operation writes only visibility and its internal revision")
		})
	}
}

// Deleting a channel is a destructive act, so it keeps its own channel:delete
// permission rather than riding on channel:sensitive_write.
func TestChannelDeleteRoutesUseChannelDeletePermission(t *testing.T) {
	assertChannelRoutePermission(t, http.MethodDelete, "/:id", authz.ChannelDelete, controller.DeleteChannel)
	assertChannelRoutePermission(t, http.MethodPost, "/batch", authz.ChannelDelete, controller.DeleteChannelBatch)
	assertChannelRoutePermission(t, http.MethodDelete, "/disabled", authz.ChannelDelete, controller.DeleteDisabledChannel)
	assertChannelRoutePermission(t, http.MethodPut, "/", authz.ChannelWrite, controller.UpdateChannel)
	assertChannelRoutePermission(t, http.MethodPut, "/tag", authz.ChannelWrite, controller.EditTagChannels)
	assertChannelRoutePermission(t, http.MethodPost, "/batch/tag", authz.ChannelWrite, controller.BatchSetChannelTag)
}

func TestPluginLoginRoutesUseExpectedPermissions(t *testing.T) {
	assertChannelRoutePermission(t, http.MethodPost, "/:id/plugin_login", authz.ChannelSensitiveWrite, controller.StartPluginLogin)
	assertChannelRoutePermission(t, http.MethodPost, "/:id/plugin_login/continue", authz.ChannelSensitiveWrite, controller.ContinuePluginLogin)
	assertChannelRoutePermission(t, http.MethodPost, "/plugin_login/callback", authz.ChannelSensitiveWrite, controller.CompletePluginLoginCallback)
	assertChannelRoutePermission(t, http.MethodGet, "/:id/plugin_credentials", authz.ChannelRead, controller.GetPluginCredentials)
}

// TestChannelFingerprintRoutePermissions drives the production AdminAuth,
// Casbin and scoped-PAT chain for the four fingerprint routes. A rejected call
// must stop before any paid probe; the allowed read and the allowed mapping
// preview prove the grant is what gates the route, not a missing table.
func TestChannelFingerprintRoutePermissions(t *testing.T) {
	fixture := setupAdminChannelSurfaceFixture(t)
	require.NoError(t, fixture.database.AutoMigrate(&model.ChannelModelFingerprint{}))
	base := "/api/channel/" + strconv.Itoa(fixture.channelId) + "/fingerprint"
	readPAT := createAdminSurfacePAT(t, fixture.adminId, authz.ChannelRead)
	operatePAT := createAdminSurfacePAT(t, fixture.adminId, authz.ChannelOperate)
	writePAT := createAdminSurfacePAT(t, fixture.adminId, authz.ChannelWrite)

	// A read-only grant reaches the snapshot listing but never starts work. The
	// admin baseline already allows operate and write, so they must be denied
	// explicitly; a matching entry would be omitted as "no override".
	require.NoError(t, authz.SetUserPermissions(fixture.adminId, authz.PermissionsMap{
		authz.ResourceChannel: {authz.ActionRead: true, authz.ActionOperate: false, authz.ActionWrite: false},
	}))
	snapshots := fixture.request(http.MethodGet, base+"/snapshots", fixture.adminSession, "")
	require.Equal(t, http.StatusOK, snapshots.Code, snapshots.Body.String())
	assert.Contains(t, snapshots.Body.String(), `"items":[]`)
	assert.Equal(t, "no-store", snapshots.Header().Get("Cache-Control"))
	for _, test := range []struct{ name, method, path, credential string }{
		{name: "anonymous snapshot read", method: http.MethodGet, path: base + "/snapshots"},
		{name: "read PAT recheck", method: http.MethodPost, path: base + "/recheck", credential: readPAT},
		{name: "read session recheck", method: http.MethodPost, path: base + "/recheck", credential: fixture.adminSession},
	} {
		t.Run(test.name, func(t *testing.T) {
			response := fixture.request(test.method, test.path, test.credential, `{"model":"fixture-model"}`)
			if test.credential == "" {
				assert.Equal(t, http.StatusUnauthorized, response.Code, response.Body.String())
				return
			}
			assert.Equal(t, http.StatusForbidden, response.Code, response.Body.String())
		})
	}

	// Operate can spend a probe but cannot rewrite routing, and an ordinary user
	// never passes AdminAuth regardless of its grants.
	require.NoError(t, authz.SetUserPermissions(fixture.adminId, authz.PermissionsMap{
		authz.ResourceChannel: {authz.ActionRead: true, authz.ActionOperate: true, authz.ActionWrite: false},
	}))
	for _, test := range []struct{ name, path, credential, body string }{
		{name: "operate session mapping preview", path: base + "/mapping/preview", credential: fixture.adminSession, body: `{"model":"fixture-model"}`},
		{name: "operate PAT mapping apply", path: base + "/mapping", credential: operatePAT, body: `{"model":"fixture-model","revision":"stale"}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			response := fixture.request(http.MethodPost, test.path, test.credential, test.body)
			assert.Equal(t, http.StatusForbidden, response.Code, response.Body.String())
		})
	}
	ordinary := fixture.request(http.MethodGet, base+"/snapshots", fixture.ordinarySession, "")
	assert.Equal(t, http.StatusForbidden, ordinary.Code, ordinary.Body.String())

	require.NoError(t, authz.SetUserPermissions(fixture.adminId, authz.PermissionsMap{
		authz.ResourceChannel: {authz.ActionRead: true, authz.ActionOperate: true, authz.ActionWrite: true},
	}))
	// No snapshot exists yet, so the allowed write preview reports the missing
	// measurement instead of a permission error.
	preview := fixture.request(http.MethodPost, base+"/mapping/preview", writePAT, `{"model":"fixture-model"}`)
	require.Equal(t, http.StatusNotFound, preview.Code, preview.Body.String())
	assert.NotContains(t, preview.Body.String(), "ACCESS_TOKEN_SCOPE_DENIED")
}

func TestChannelStatusRoutesRegisterWithoutConflict(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	api := engine.Group("/api")

	require.NotPanics(t, func() {
		registerChannelRoutes(api)
	})
}

func assertChannelRoutePermission(t *testing.T, method string, path string, permission authz.Permission, handler any) {
	t.Helper()
	for _, route := range channelPermissionRoutes {
		if route.method == method && route.path == path {
			assert.Equal(t, permission, route.permission)
			assert.Equal(t, reflect.ValueOf(handler).Pointer(), reflect.ValueOf(route.handler).Pointer())
			return
		}
	}
	t.Fatalf("route %s %s not found", method, path)
}
