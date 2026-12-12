package controller

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/operation_setting"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// D7: the client IP switch is site-wide. A user profile save must keep working
// when an older console still submits record_ip_log, and the submitted value
// must never decide whether an IP is stored.
func TestUserSettingIgnoresRecordIpLogAndSavesNotifications(t *testing.T) {
	db := setupManageUserTestDB(t)
	settings := operation_setting.GetLogSetting()
	previous := *settings
	t.Cleanup(func() {
		common.OptionMapRWMutex.Lock()
		*settings = previous
		common.OptionMapRWMutex.Unlock()
	})
	common.OptionMapRWMutex.Lock()
	settings.RecordIPEnabled = true
	common.OptionMapRWMutex.Unlock()

	stored := dto.UserSetting{NotifyType: dto.NotifyTypeEmail, QuotaWarningThreshold: 100}
	encoded, err := common.Marshal(stored)
	require.NoError(t, err)
	user := model.User{Username: "ip-switch-owner", Role: common.RoleCommonUser, Status: common.UserStatusEnabled,
		AffCode: "ip-switch-owner-aff", Setting: string(encoded)}
	require.NoError(t, db.Create(&user).Error)

	// An older console still sends record_ip_log:false next to the notification
	// fields it manages. The whole payload must save, and the IP flag must stay
	// at the site-wide value instead of being stored per user.
	body := `{"notify_type":"bark","quota_warning_threshold":2500,"bark_url":"https://api.day.app/key","record_ip_log":false}`
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPut, "/api/user/setting", strings.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set("id", user.Id)
	UpdateUserSetting(c)
	require.Contains(t, recorder.Body.String(), `"success":true`, recorder.Body.String())

	require.NoError(t, db.First(&user, user.Id).Error)
	saved := user.GetSetting()
	assert.Equal(t, dto.NotifyTypeBark, saved.NotifyType, "the notification fields of the same payload still save")
	assert.Equal(t, float64(2500), saved.QuotaWarningThreshold)
	assert.Equal(t, "https://api.day.app/key", saved.BarkUrl)
	assert.True(t, saved.RecordIpLog, "the personal flag mirrors the site-wide value and never disables recording")

	// Turning the site switch off must also apply to this already-saved profile.
	common.OptionMapRWMutex.Lock()
	settings.RecordIPEnabled = false
	common.OptionMapRWMutex.Unlock()
	body = `{"notify_type":"email","quota_warning_threshold":100,"record_ip_log":true}`
	recorder = httptest.NewRecorder()
	c, _ = gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPut, "/api/user/setting", strings.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set("id", user.Id)
	UpdateUserSetting(c)
	require.Contains(t, recorder.Body.String(), `"success":true`, recorder.Body.String())
	require.NoError(t, db.First(&user, user.Id).Error)
	assert.False(t, user.GetSetting().RecordIpLog, "a user cannot opt back in while the site switch is off")
}

// The registered configuration default is on, the switch is the strict boolean
// home of the site-wide decision, and the option projection publishes it.
func TestRecordIPLogRegisteredDefaultAndOptionKey(t *testing.T) {
	// The shipped default is the single source of the assertion, not a literal
	// rebuilt here that could drift from the registered configuration.
	assert.True(t, operation_setting.DefaultLogSetting().RecordIPEnabled,
		"a fresh installation records client IPs")

	settings := operation_setting.GetLogSetting()
	previous := *settings
	t.Cleanup(func() {
		common.OptionMapRWMutex.Lock()
		*settings = previous
		common.OptionMapRWMutex.Unlock()
	})
	// An absent stored override keeps the shipped default.
	common.OptionMapRWMutex.Lock()
	*settings = operation_setting.DefaultLogSetting()
	common.OptionMapRWMutex.Unlock()
	require.NoError(t, config.UpdateConfigFromMap(settings, map[string]string{}))
	assert.True(t, operation_setting.RecordIPEnabled(), "a fresh configuration records client IPs by default")

	// The administrator switch is a strict boolean option.
	require.NoError(t, operation_setting.ValidateLogStorageOption(operation_setting.RecordIPLogOptionKey, "true"))
	require.NoError(t, operation_setting.ValidateLogStorageOption(operation_setting.RecordIPLogOptionKey, "false"))
	assert.Error(t, operation_setting.ValidateLogStorageOption(operation_setting.RecordIPLogOptionKey, "1"))

	// The registered option list exposes that key with the effective value, and an
	// administrator toggle changes both the getter and the listing.
	assert.Equal(t, "log_setting.record_ip_enabled", operation_setting.RecordIPLogOptionKey)
	options := config.GlobalConfig.ExportAllConfigs()
	require.Contains(t, options, operation_setting.RecordIPLogOptionKey)
	assert.Equal(t, "true", options[operation_setting.RecordIPLogOptionKey])

	common.OptionMapRWMutex.Lock()
	settings.RecordIPEnabled = false
	common.OptionMapRWMutex.Unlock()
	assert.False(t, operation_setting.RecordIPEnabled())
	assert.Equal(t, "false", config.GlobalConfig.ExportAllConfigs()[operation_setting.RecordIPLogOptionKey])

	// The audit settings projection reads that same effective value.
	state := model.GetSecurityAuditSettings(t.Context())
	assert.False(t, state.RecordIPEnabled)
	assert.Equal(t, operation_setting.AuditRetentionDays(), state.RetentionDays)
	assert.Equal(t, model.SecurityAuditRetentionMaxDays, state.RetentionMaxDays)
}

// A real usage-log capture records the client IP from the site-wide switch even
// when the same profile stored the legacy personal false.
func TestConsumeLogRecordsIPDespiteLegacyPersonalFalse(t *testing.T) {
	db := setupManageUserTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.Log{}))
	settings := operation_setting.GetLogSetting()
	previous := *settings
	previousConsume := common.LogConsumeEnabled
	t.Cleanup(func() {
		common.OptionMapRWMutex.Lock()
		*settings = previous
		common.OptionMapRWMutex.Unlock()
		common.LogConsumeEnabled = previousConsume
	})
	common.OptionMapRWMutex.Lock()
	settings.RecordIPEnabled = true
	common.OptionMapRWMutex.Unlock()
	common.LogConsumeEnabled = true

	legacySetting, err := common.Marshal(dto.UserSetting{NotifyType: dto.NotifyTypeEmail, RecordIpLog: false})
	require.NoError(t, err)
	user := model.User{Username: "legacy-ip-off", Role: common.RoleCommonUser, Status: common.UserStatusEnabled,
		AffCode: "legacy-ip-off-aff", Setting: string(legacySetting)}
	require.NoError(t, db.Create(&user).Error)

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	c.Request.RemoteAddr = "198.51.100.77:41234"
	c.Set(common.RequestIdKey, "legacy-ip-capture")
	other := model.NewLogOther()
	model.RecordConsumeLog(c, user.Id, model.RecordConsumeLogParams{
		ModelName: "capture-model", PromptTokens: 1, CompletionTokens: 1, Quota: 1, Other: other,
	})

	var stored model.Log
	require.NoError(t, db.Where("request_id = ?", "legacy-ip-capture").Take(&stored).Error)
	assert.Equal(t, "198.51.100.77", stored.Ip, "the site-wide switch decides, not the stored personal false")

	// The administrator switch off stops capture for the same user.
	common.OptionMapRWMutex.Lock()
	settings.RecordIPEnabled = false
	common.OptionMapRWMutex.Unlock()
	c, _ = gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	c.Request.RemoteAddr = "198.51.100.78:41234"
	c.Set(common.RequestIdKey, "legacy-ip-capture-off")
	model.RecordConsumeLog(c, user.Id, model.RecordConsumeLogParams{
		ModelName: "capture-model", PromptTokens: 1, CompletionTokens: 1, Quota: 1, Other: model.NewLogOther(),
	})
	stored = model.Log{}
	require.NoError(t, db.Where("request_id = ?", "legacy-ip-capture-off").Take(&stored).Error)
	assert.Empty(t, stored.Ip, "an administrator turning the switch off applies to every user")

	// Error logs use the same switch.
	common.OptionMapRWMutex.Lock()
	settings.RecordIPEnabled = true
	common.OptionMapRWMutex.Unlock()
	c, _ = gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	c.Request.RemoteAddr = "198.51.100.79:41234"
	c.Set(common.RequestIdKey, "legacy-ip-error-capture")
	model.RecordErrorLog(c, user.Id, 0, "capture-model", "capture-token", "capture failure", 0, 0, false, "default", model.NewLogOther())
	stored = model.Log{}
	require.NoError(t, db.Where("request_id = ?", "legacy-ip-error-capture").Take(&stored).Error)
	assert.Equal(t, "198.51.100.79", stored.Ip)
}
