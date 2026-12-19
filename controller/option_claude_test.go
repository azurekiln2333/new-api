package controller

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/console_setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestManagedProxyMihomoRestoredAliasesNeverHydrateOrAppearInOrdinarySettings(t *testing.T) {
	setupSecurityEnrollmentTest(t)
	db := model.DB
	common.OptionMapRWMutex.Lock()
	previousOptions := common.OptionMap
	common.OptionMap = map[string]string{}
	common.OptionMapRWMutex.Unlock()
	t.Cleanup(func() {
		common.OptionMapRWMutex.Lock()
		common.OptionMap = previousOptions
		common.OptionMapRWMutex.Unlock()
	})
	const canonical = "proxy.mihomo_controller_url"
	aliases := []string{canonical, "proxy.mihomo_unknown_secret"}
	if common.UsingMainDatabase(common.DatabaseTypeMySQL) {
		require.NoError(t, db.Exec("ALTER TABLE options MODIFY `key` varchar(191) CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci NOT NULL").Error)
		aliases = []string{"próxy.mihomo_controller_url", "proxy.\u200bmihomo_controller_url", "ｐroxy.mihomo_controller_url"}
	}
	for _, alias := range aliases {
		t.Run(alias, func(t *testing.T) {
			require.NoError(t, db.Where("1 = 1").Delete(&model.Option{}).Error)
			if common.UsingMainDatabase(common.DatabaseTypeMySQL) {
				var equivalent int
				require.NoError(t, db.Raw("SELECT CONVERT(? USING utf8mb4) COLLATE utf8mb4_unicode_ci = CONVERT(? USING utf8mb4) COLLATE utf8mb4_unicode_ci", alias, canonical).Scan(&equivalent).Error)
				require.Equal(t, 1, equivalent, "the engine, not a Unicode approximation, establishes the reserved identity")
			}
			const privateURL = "https://synthetic-private-controller.invalid"
			require.NoError(t, db.Create(&model.Option{Key: alias, Value: privateURL}).Error)
			require.NoError(t, db.Create(&model.Option{Key: "TestUnrelatedUnicode代理", Value: "retained"}).Error)
			options, err := model.AllOption()
			require.NoError(t, err)
			encoded, err := common.Marshal(options)
			require.NoError(t, err)
			assert.NotContains(t, string(encoded), privateURL, "stored aliases stay outside hydration input")
			// A running older build or restored process snapshot can already have
			// published the alias. Reload must remove it, not merely omit new writes.
			common.OptionMapRWMutex.Lock()
			common.OptionMap = map[string]string{alias: privateURL}
			common.OptionMapRWMutex.Unlock()
			require.NoError(t, model.LoadOptionsFromDatabase())
			common.OptionMapRWMutex.RLock()
			_, exposed := common.OptionMap[alias]
			ordinary := common.OptionMap["TestUnrelatedUnicode代理"]
			common.OptionMapRWMutex.RUnlock()
			assert.False(t, exposed)
			assert.Equal(t, "retained", ordinary)
			response := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(response)
			c.Request = httptest.NewRequest(http.MethodGet, "/api/option/", nil)
			GetOptions(c)
			assert.NotContains(t, response.Body.String(), privateURL)
			assert.Contains(t, response.Body.String(), "TestUnrelatedUnicode代理")
		})
	}
}

func TestUpdateOptionRejectsNegativeClaudeDefaultMaxTokens(t *testing.T) {
	response := httptest.NewRecorder()
	context, _ := gin.CreateTestContext(response)
	context.Set("role", common.RoleRootUser)
	context.Request = httptest.NewRequest(
		http.MethodPut,
		"/api/option/",
		strings.NewReader(`{"key":"claude.default_max_tokens","value":"{\"default\":-1}"}`),
	)

	UpdateOption(context)

	assert.Equal(t, http.StatusOK, response.Code)
	var payload struct {
		Success bool   `json:"success"`
		Message string `json:"message"`
	}
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &payload))
	assert.False(t, payload.Success)
	assert.Contains(t, payload.Message, "-1")
}

func TestUpdateOptionsBatchRejectsInvalidMemberBeforeAnyWrite(t *testing.T) {
	for _, test := range []struct {
		name, key, value string
	}{
		{"claude validation", "claude.default_max_tokens", `{"default":-1}`},
		{"gemini validation", "gemini.safety_settings", `{"default":"BLOCK_SOME"}`},
		{"per-user login preference", "LoginVerificationUser:1", "true"},
		{"invalid login policy", "LoginVerificationRequiredEnabled", "invalid"},
		{"compliance field", "payment_setting.compliance_confirmed", "true"},
		{"domain special flow", "ServerAddress", "https://example.com"},
		{"pricing special flow", "ImageRatio", `{"draft":2}`},
		{"request policy special flow", "RetryTimes", "2"},
	} {
		t.Run(test.name, func(t *testing.T) {
			before := ratio_setting.ImageRatio2JSONString()
			body, err := common.Marshal(map[string]any{"options": []OptionUpdateRequest{
				{Key: "TestMustNotCommit", Value: "draft"}, {Key: test.key, Value: test.value},
			}})
			require.NoError(t, err)
			response := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(response)
			c.Request = httptest.NewRequest(http.MethodPut, "/api/option/batch", strings.NewReader(string(body)))
			UpdateOptionsBatch(c)
			var payload struct {
				Success bool   `json:"success"`
				Key     string `json:"key"`
				Message string `json:"message"`
			}
			require.NoError(t, common.Unmarshal(response.Body.Bytes(), &payload))
			assert.False(t, payload.Success)
			assert.Equal(t, test.key, payload.Key)
			assert.NotEmpty(t, payload.Message)
			assert.Equal(t, before, ratio_setting.ImageRatio2JSONString(), "rejection must not publish a draft pricing map")
		})
	}
}

func TestUpdateOptionsBatchRequestContentCapacityPreservesCapture(t *testing.T) {
	setupSecurityEnrollmentTest(t)
	common.OptionMapRWMutex.Lock()
	previousMap := common.OptionMap
	settings := operation_setting.GetLogSetting()
	previousSettings := *settings
	common.OptionMap = map[string]string{}
	common.OptionMapRWMutex.Unlock()
	t.Cleanup(func() {
		common.OptionMapRWMutex.Lock()
		common.OptionMap = previousMap
		*settings = previousSettings
		common.OptionMapRWMutex.Unlock()
	})
	for _, key := range []string{"REQUEST_CONTENT_LOG_ENABLED", "REQUEST_CONTENT_LOG_MAX_BYTES"} {
		t.Setenv(key, "")
		require.NoError(t, os.Unsetenv(key))
	}
	const capacityKey = "log_setting.request_content_capacity_bytes"
	const captureKey = "log_setting.request_content_max_bytes"
	require.NoError(t, model.UpdateOption(captureKey, "4096"))
	require.NoError(t, model.UpdateOption(capacityKey, "1000000000"))

	for _, invalid := range []OptionUpdateRequest{
		{Key: capacityKey, Value: -1},
		{Key: capacityKey, Value: 1.5},
		{Key: capacityKey, Value: int64(9007199254740992)},
		{Key: captureKey, Value: 255},
		{Key: captureKey, Value: 134217729},
	} {
		for _, batch := range []bool{false, true} {
			var request any = invalid
			path, handler := "/api/option/", UpdateOption
			if batch {
				path, handler = "/api/option/batch", UpdateOptionsBatch
				request = map[string]any{"options": []OptionUpdateRequest{
					{Key: "TestCapacityMustNotCommit", Value: "draft"}, invalid,
				}}
			}
			body, err := common.Marshal(request)
			require.NoError(t, err)
			response := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(response)
			c.Request = httptest.NewRequest(http.MethodPut, path, strings.NewReader(string(body)))
			handler(c)
			var payload struct {
				Success bool   `json:"success"`
				Key     string `json:"key"`
			}
			require.NoError(t, common.Unmarshal(response.Body.Bytes(), &payload))
			assert.False(t, payload.Success, "key=%s value=%v batch=%t", invalid.Key, invalid.Value, batch)
			if batch {
				assert.Equal(t, invalid.Key, payload.Key)
			}
			assert.EqualValues(t, 1000000000, model.GetLogRequestCapacityStatus().LimitBytes)
			_, capture, _, _ := common.RequestContentCaptureSettings()
			assert.Equal(t, 4096, capture)
			for _, option := range []model.Option{
				{Key: capacityKey, Value: "1000000000"},
				{Key: captureKey, Value: "4096"},
			} {
				var stored model.Option
				require.NoError(t, model.DB.Where(&model.Option{Key: option.Key}).First(&stored).Error)
				assert.Equal(t, option.Value, stored.Value, "invalid input must not change persisted settings")
			}
			var draftCount int64
			require.NoError(t, model.DB.Model(&model.Option{}).Where(&model.Option{Key: "TestCapacityMustNotCommit"}).Count(&draftCount).Error)
			assert.Zero(t, draftCount)
			assert.NotContains(t, common.OptionMap, "TestCapacityMustNotCommit")
		}
	}

	for _, save := range []struct {
		option   OptionUpdateRequest
		capacity int64
		capture  int
	}{
		{OptionUpdateRequest{Key: capacityKey, Value: int64(5250000000)}, 5250000000, 4096},
		{OptionUpdateRequest{Key: captureKey, Value: 8192}, 5250000000, 8192},
		{OptionUpdateRequest{Key: capacityKey, Value: 0}, 0, 8192},
	} {
		body, err := common.Marshal(map[string]any{"options": []OptionUpdateRequest{save.option}})
		require.NoError(t, err)
		response := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(response)
		c.Request = httptest.NewRequest(http.MethodPut, "/api/option/batch", strings.NewReader(string(body)))
		UpdateOptionsBatch(c)
		require.JSONEq(t, `{"success":true,"message":"","data":null}`, response.Body.String())
		for range 2 {
			common.OptionMapRWMutex.Lock()
			*settings = previousSettings
			common.OptionMap = map[string]string{}
			common.OptionMapRWMutex.Unlock()
			require.NoError(t, model.LoadOptionsFromDatabase())
			for _, option := range []model.Option{
				{Key: capacityKey, Value: fmt.Sprint(save.capacity)},
				{Key: captureKey, Value: fmt.Sprint(save.capture)},
			} {
				var stored model.Option
				require.NoError(t, model.DB.Where(&model.Option{Key: option.Key}).First(&stored).Error)
				assert.Equal(t, option.Value, stored.Value)
			}
			response = httptest.NewRecorder()
			c, _ = gin.CreateTestContext(response)
			c.Request = httptest.NewRequest(http.MethodGet, "/api/option/log_storage", nil)
			GetLogStorageSummary(c)
			var summary struct {
				Success bool `json:"success"`
				Data    struct {
					CaptureMaxBytes int                            `json:"capture_max_bytes"`
					Capacity        model.LogRequestCapacityStatus `json:"request_content_capacity"`
				} `json:"data"`
			}
			require.NoError(t, common.Unmarshal(response.Body.Bytes(), &summary))
			assert.True(t, summary.Success)
			assert.Equal(t, save.capacity, summary.Data.Capacity.LimitBytes)
			assert.Equal(t, save.capture, summary.Data.CaptureMaxBytes)
		}
	}
}

func TestUpdateOptionsBatchCommitsSectionWithOneAuditAndSync(t *testing.T) {
	setupSecurityEnrollmentTest(t)
	require.NoError(t, model.DB.AutoMigrate(&model.SystemTask{}, &model.SystemTaskLock{}))
	previousMap := common.OptionMap
	previousSiteKey := common.TurnstileSiteKey
	previousSecret := common.TurnstileSecretKey
	previousEnabled := common.TurnstileCheckEnabled
	common.OptionMap = map[string]string{}
	common.TurnstileSiteKey, common.TurnstileSecretKey, common.TurnstileCheckEnabled = "", "", false
	t.Cleanup(func() {
		common.OptionMap = previousMap
		common.TurnstileSiteKey, common.TurnstileSecretKey, common.TurnstileCheckEnabled = previousSiteKey, previousSecret, previousEnabled
	})

	response := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(response)
	c.Request = httptest.NewRequest(http.MethodPut, "/api/option/batch", strings.NewReader(`{"options":[{"key":"TurnstileCheckEnabled","value":true},{"key":"TurnstileSiteKey","value":"site"},{"key":"TurnstileSecretKey","value":"must-not-be-audited"}]}`))
	UpdateOptionsBatch(c)
	var payload struct {
		Success bool `json:"success"`
	}
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &payload))
	require.True(t, payload.Success, response.Body.String())
	assert.True(t, common.TurnstileCheckEnabled)
	assert.Equal(t, "site", common.TurnstileSiteKey)
	var events []model.AuditEventOutbox
	require.NoError(t, model.DB.Where("action = ?", "option.update").Find(&events).Error)
	require.Len(t, events, 1)
	var audited struct {
		ChangedSettings []model.SecurityAuditSettingChange `json:"changed_settings"`
	}
	require.NoError(t, common.Unmarshal([]byte(events[0].ParamsJson), &audited))
	require.Len(t, audited.ChangedSettings, 3)
	changesByKey := make(map[string]model.SecurityAuditSettingChange, len(audited.ChangedSettings))
	for _, change := range audited.ChangedSettings {
		changesByKey[change.Key] = change
	}
	secretChange, ok := changesByKey["TurnstileSecretKey"]
	require.True(t, ok)
	assert.True(t, secretChange.Secret)
	assert.Nil(t, secretChange.Before)
	assert.Nil(t, secretChange.After)
	assert.NotContains(t, events[0].Content+events[0].ParamsJson, "must-not-be-audited")
	var syncCount int64
	require.NoError(t, model.DB.Model(&model.SystemTask{}).Where("type = ?", model.SyncTaskType(model.SyncTopicOptions)).Count(&syncCount).Error)
	assert.Equal(t, int64(1), syncCount)

	// A later invalid member leaves the first key, live config, audit and sync
	// exactly as they were before this request.
	response = httptest.NewRecorder()
	c, _ = gin.CreateTestContext(response)
	c.Set("role", common.RoleRootUser)
	c.Request = httptest.NewRequest(http.MethodPut, "/api/option/batch", strings.NewReader(`{"options":[{"key":"TurnstileSiteKey","value":"rejected"},{"key":"claude.default_max_tokens","value":"{\"default\":-1}"}]}`))
	UpdateOptionsBatch(c)
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &payload))
	assert.False(t, payload.Success)
	assert.Equal(t, "site", common.TurnstileSiteKey)

	// The compatibility single PUT still takes the same validator and succeeds.
	response = httptest.NewRecorder()
	c, _ = gin.CreateTestContext(response)
	c.Set("role", common.RoleRootUser)
	c.Request = httptest.NewRequest(http.MethodPut, "/api/option/", strings.NewReader(`{"key":"TurnstileSiteKey","value":"single"}`))
	UpdateOption(c)
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &payload))
	assert.True(t, payload.Success)
	assert.Equal(t, "single", common.TurnstileSiteKey)

	const rejectAudit = "test:reject_option_batch_audit"
	require.NoError(t, model.DB.Callback().Create().Before("gorm:create").Register(rejectAudit, func(tx *gorm.DB) {
		if _, ok := tx.Statement.Dest.(*model.AuditEventOutbox); ok {
			tx.AddError(fmt.Errorf("audit storage unavailable"))
		}
	}))
	t.Cleanup(func() { assert.NoError(t, model.DB.Callback().Create().Remove(rejectAudit)) })
	response = httptest.NewRecorder()
	c, _ = gin.CreateTestContext(response)
	c.Request = httptest.NewRequest(http.MethodPut, "/api/option/batch", strings.NewReader(`{"options":[{"key":"TurnstileSiteKey","value":"audit-failure"}]}`))
	UpdateOptionsBatch(c)
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &payload))
	assert.False(t, payload.Success)
	assert.Equal(t, "single", common.TurnstileSiteKey)
	var stored model.Option
	require.NoError(t, model.DB.Where(&model.Option{Key: "TurnstileSiteKey"}).First(&stored).Error)
	assert.Equal(t, "single", stored.Value)
}

func TestUpdateOptionAnnouncementCommitsWithAuditAndSync(t *testing.T) {
	user, _ := setupSecurityEnrollmentTest(t)
	db, logDB := model.DB, model.LOG_DB
	require.NoError(t, db.AutoMigrate(&model.SystemTask{}, &model.SystemTaskLock{}))
	const key = "console_setting.announcements"
	const value = `[{"content":"private draft content","publishDate":"2026-11-27T00:00:00Z","type":"default"}]`
	previousMap := common.OptionMap
	settings := console_setting.GetConsoleSetting()
	previousAnnouncements := settings.Announcements
	common.OptionMap = map[string]string{}
	t.Cleanup(func() {
		common.OptionMap = previousMap
		settings.Announcements = previousAnnouncements
	})
	body, err := common.Marshal(OptionUpdateRequest{Key: key, Value: value})
	require.NoError(t, err)
	response := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(response)
	c.Request = httptest.NewRequest(http.MethodPut, "/api/option/", strings.NewReader(string(body)))
	c.Set("id", user.Id)
	c.Set("username", user.Username)
	c.Set("role", common.RoleRootUser)
	c.Set(common.RequestIdKey, "announcement-save")

	UpdateOption(c)

	assert.Equal(t, http.StatusOK, response.Code)
	assert.JSONEq(t, `{"success":true,"message":""}`, response.Body.String())
	var stored model.Option
	require.NoError(t, db.Where(&model.Option{Key: key}).First(&stored).Error)
	assert.Equal(t, value, stored.Value)
	assert.Equal(t, value, common.OptionMap[key])
	assert.Equal(t, value, settings.Announcements)
	var events []model.AuditEventOutbox
	require.NoError(t, db.Where("action = ?", "option.update").Find(&events).Error)
	require.Len(t, events, 1)
	assert.Equal(t, user.Id, events[0].ActorUserId)
	assert.Equal(t, user.Username, events[0].ActorUsername)
	assert.Equal(t, "announcement-save", events[0].RequestId)
	var announcementDiff struct {
		ChangedSettings []model.SecurityAuditSettingChange `json:"changed_settings"`
	}
	require.NoError(t, common.Unmarshal([]byte(events[0].ParamsJson), &announcementDiff))
	require.Len(t, announcementDiff.ChangedSettings, 1)
	assert.Equal(t, key, announcementDiff.ChangedSettings[0].Key)
	assert.True(t, announcementDiff.ChangedSettings[0].Secret)
	assert.Nil(t, announcementDiff.ChangedSettings[0].Before)
	assert.Nil(t, announcementDiff.ChangedSettings[0].After)
	assert.NotContains(t, events[0].Content+events[0].ParamsJson, "private draft content")
	assert.True(t, common.GetContextKeyBool(c, constant.ContextKeyAuditLogged))
	var syncCount, deliveredCount int64
	require.NoError(t, db.Model(&model.SystemTask{}).Where("type = ?", model.SyncTaskType(model.SyncTopicOptions)).Count(&syncCount).Error)
	assert.Equal(t, int64(1), syncCount)
	require.NoError(t, logDB.Model(&model.AuditLog{}).Where("action = ?", "option.update").Count(&deliveredCount).Error)
	assert.Zero(t, deliveredCount, "saving must not wait for delivery to the log database")
}

func TestUpdateOptionAnnouncementRollsBackFailedObligations(t *testing.T) {
	for _, failurePoint := range []string{"sync", "audit", "canceled request"} {
		t.Run(failurePoint, func(t *testing.T) {
			setupSecurityEnrollmentTest(t)
			db := model.DB
			require.NoError(t, db.AutoMigrate(&model.SystemTask{}, &model.SystemTaskLock{}))
			const key = "console_setting.announcements"
			const previous = `[{"content":"saved announcement","publishDate":"2026-11-27T00:00:00Z","type":"default"}]`
			const draft = `[{"content":"unsaved private content","publishDate":"2026-11-27T00:00:00Z","type":"default"}]`
			require.NoError(t, db.Create(&model.Option{Key: key, Value: previous}).Error)
			previousMap := common.OptionMap
			settings := console_setting.GetConsoleSetting()
			previousAnnouncements := settings.Announcements
			common.OptionMap = map[string]string{key: previous}
			settings.Announcements = previous
			t.Cleanup(func() {
				common.OptionMap = previousMap
				settings.Announcements = previousAnnouncements
			})
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			const callbackName = "test:reject_single_option_obligation"
			require.NoError(t, db.Callback().Create().Before("gorm:create").Register(callbackName, func(tx *gorm.DB) {
				switch tx.Statement.Dest.(type) {
				case *model.SystemTask:
					if failurePoint == "sync" {
						tx.AddError(fmt.Errorf("sync rejected unsaved private content"))
					}
					if failurePoint == "canceled request" {
						cancel()
					}
				case *model.AuditEventOutbox:
					if failurePoint == "audit" {
						tx.AddError(fmt.Errorf("audit rejected unsaved private content"))
					}
				}
			}))
			t.Cleanup(func() { assert.NoError(t, db.Callback().Create().Remove(callbackName)) })
			body, err := common.Marshal(OptionUpdateRequest{Key: key, Value: draft})
			require.NoError(t, err)
			response := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(response)
			c.Set("role", common.RoleRootUser)
			c.Request = httptest.NewRequest(http.MethodPut, "/api/option/", strings.NewReader(string(body))).WithContext(ctx)

			UpdateOption(c)

			assert.Equal(t, http.StatusOK, response.Code)
			var payload struct {
				Success bool   `json:"success"`
				Message string `json:"message"`
			}
			require.NoError(t, common.Unmarshal(response.Body.Bytes(), &payload))
			assert.False(t, payload.Success)
			assert.NotEmpty(t, payload.Message)
			assert.NotContains(t, response.Body.String(), "unsaved private content")
			var stored model.Option
			require.NoError(t, db.Where(&model.Option{Key: key}).First(&stored).Error)
			assert.Equal(t, previous, stored.Value)
			assert.Equal(t, previous, common.OptionMap[key])
			assert.Equal(t, previous, settings.Announcements)
			var syncCount, auditCount int64
			require.NoError(t, db.Model(&model.SystemTask{}).Where("type = ?", model.SyncTaskType(model.SyncTopicOptions)).Count(&syncCount).Error)
			assert.Zero(t, syncCount)
			require.NoError(t, db.Model(&model.AuditEventOutbox{}).Where("action = ?", "option.update").Count(&auditCount).Error)
			assert.Zero(t, auditCount)
			assert.False(t, common.GetContextKeyBool(c, constant.ContextKeyAuditLogged))
		})
	}
}
