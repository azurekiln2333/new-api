package model

import (
	"errors"
	"maps"
	"math"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/schema"
)

func TestRequestPolicyDatabaseMatrix(t *testing.T) {
	require.NoError(t, i18n.Init())
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			var driver gorm.Dialector
			switch dialect {
			case "sqlite":
				driver = sqlite.Open(":memory:")
			case "mysql":
				dsn := os.Getenv("TEST_MYSQL_DSN")
				if dsn == "" {
					t.Skip("TEST_MYSQL_DSN not configured")
				}
				driver = mysql.Open(dsn)
			case "postgres":
				dsn := os.Getenv("TEST_POSTGRES_DSN")
				if dsn == "" {
					t.Skip("TEST_POSTGRES_DSN not configured")
				}
				driver = postgres.Open(dsn)
			}
			db, err := gorm.Open(driver, &gorm.Config{NamingStrategy: schema.NamingStrategy{TablePrefix: "policy_test_"}})
			require.NoError(t, err)
			sqlDB, err := db.DB()
			require.NoError(t, err)
			sqlDB.SetMaxOpenConns(1)
			previousDB, previousType, previousSnapshot := DB, common.MainDatabaseType(), CurrentRequestPolicy()
			previousLevels := setting.GroupLevels2JSONString()
			common.OptionMapRWMutex.Lock()
			previousOptions := maps.Clone(common.OptionMap)
			common.OptionMap = maps.Clone(previousSnapshot.Options)
			common.OptionMapRWMutex.Unlock()
			DB = db
			common.SetMainDatabaseType(common.DatabaseType(dialect))
			initCol()
			t.Cleanup(func() {
				require.NoError(t, setting.UpdateGroupLevelsByJSONString(previousLevels))
				require.NoError(t, db.Migrator().DropTable(&Option{}, &SystemTask{}, &SystemTaskLock{}))
				for k, v := range previousSnapshot.Options {
					require.NoError(t, updateOptionMap(k, v))
				}
				requestPolicySnapshot.Store(previousSnapshot)
				common.OptionMapRWMutex.Lock()
				common.OptionMap = previousOptions
				common.OptionMapRWMutex.Unlock()
				DB = previousDB
				common.SetMainDatabaseType(previousType)
				initCol()
				require.NoError(t, sqlDB.Close())
			})
			require.NoError(t, db.AutoMigrate(&Option{}, &SystemTask{}, &SystemTaskLock{}))
			var version string
			query := "SELECT version()"
			if dialect == "sqlite" {
				query = "SELECT sqlite_version()"
			}
			require.NoError(t, db.Raw(query).Scan(&version).Error)
			t.Logf("database version: %s", version)
			const legacyRetryRange = "100-199,300-399,401-407,409-499,500-503,505-523,525-599"
			const currentRetryRange = "100-199,300-399,401-407,409-499,500-599"
			require.NoError(t, db.Create(&Option{Key: "AutomaticRetryStatusCodes", Value: legacyRetryRange}).Error)
			require.NoError(t, db.Callback().Update().Before("gorm:update").Register("reject_retry_migration", func(tx *gorm.DB) {
				tx.AddError(errors.New("migration write rejected"))
			}))
			assert.Error(t, migrateRequestPolicyRetryDefaults(db))
			require.NoError(t, db.Callback().Update().Remove("reject_retry_migration"))
			var markerCount int64
			require.NoError(t, db.Model(&Option{}).Where(&Option{Key: requestPolicyRetryDefaultsMigrationKey}).Count(&markerCount).Error)
			assert.Zero(t, markerCount, "failed migration must not leave a completed marker")
			var unchanged Option
			require.NoError(t, db.Where(&Option{Key: "AutomaticRetryStatusCodes"}).First(&unchanged).Error)
			assert.Equal(t, legacyRetryRange, unchanged.Value)
			for _, tc := range []struct {
				name        string
				saved       map[string]string
				wantRange   string
				wantRetries int
			}{
				{"fresh", nil, currentRetryRange, 2},
				{"legacy", map[string]string{"AutomaticRetryStatusCodes": legacyRetryRange}, currentRetryRange, 2},
				{"custom", map[string]string{"AutomaticRetryStatusCodes": "403-404,429"}, "403-404,429", 2},
				{"saved zero", map[string]string{"AutomaticRetryStatusCodes": legacyRetryRange, "RetryTimes": "0"}, currentRetryRange, 0},
			} {
				t.Run(tc.name, func(t *testing.T) {
					keys := []string{"AutomaticRetryStatusCodes", "RetryTimes", requestPolicyRetryDefaultsMigrationKey}
					require.NoError(t, db.Where(map[string]any{"key": keys}).Delete(&Option{}).Error)
					for key, value := range tc.saved {
						require.NoError(t, db.Create(&Option{Key: key, Value: value}).Error)
					}
					for range 2 {
						require.NoError(t, db.AutoMigrate(&Option{}))
						InitOptionMap()
						assert.Equal(t, tc.wantRange, CurrentRequestPolicy().Options["AutomaticRetryStatusCodes"])
						assert.Equal(t, tc.wantRetries, CurrentRequestPolicy().RetryTimes)
						assert.Equal(t, tc.wantRetries, common.RetryTimes)
						assert.Equal(t, CurrentRequestPolicy().RetryCodes, operation_setting.AutomaticRetryStatusCodeRanges)
						assert.NotContains(t, common.OptionMap, requestPolicyRetryDefaultsMigrationKey)
					}
					// An administrator can deliberately restore the old range later.
					require.NoError(t, UpdateOption("AutomaticRetryStatusCodes", legacyRetryRange))
					for range 2 {
						InitOptionMap()
						assert.Equal(t, legacyRetryRange, CurrentRequestPolicy().Options["AutomaticRetryStatusCodes"])
					}
				})
			}
			for _, seconds := range []string{"12", "0", "86400"} {
				require.NoError(t, UpdateRequestPolicyOptions(map[string]string{"UpstreamFirstByteTimeoutSeconds": seconds}))
				for range 2 {
					InitOptionMap()
				}
				value, err := strconv.Atoi(seconds)
				require.NoError(t, err)
				assert.Equal(t, value, CurrentRequestPolicy().UpstreamFirstByteTimeoutSeconds)
			}
			for _, invalid := range []string{"-1", "1.5", "86401", "invalid"} {
				snapshot := CurrentRequestPolicy()
				assert.Error(t, UpdateRequestPolicyOptions(map[string]string{"UpstreamFirstByteTimeoutSeconds": invalid}))
				assert.Same(t, snapshot, CurrentRequestPolicy())
			}
			t.Run("upstream error messages", func(t *testing.T) {
				const custom = `{"upstream_error":"Contact the gateway administrator.","upstream_rate_limit":"Please retry later."}`
				values := map[string]string{UpstreamErrorMessagesOption: custom, "RetryTimes": "4"}
				require.NoError(t, UpdateRequestPolicyOptions(values, i18n.LangEn))
				assert.Equal(t, custom, values[UpstreamErrorMessagesOption], "normalization must not mutate the caller's draft")
				for range 2 {
					InitOptionMap()
					assert.Equal(t, map[UpstreamErrorCategory]string{
						UpstreamErrorGeneric:   "Contact the gateway administrator.",
						UpstreamErrorRateLimit: "Please retry later.",
					}, CurrentRequestPolicy().UpstreamErrorMessages)
					assert.Equal(t, 4, CurrentRequestPolicy().RetryTimes)
					assert.Equal(t, "Contact the gateway administrator.", CurrentRequestPolicy().UpstreamErrorMessage(UpstreamErrorGeneric, i18n.LangZhTW))
				}
				for _, invalid := range []string{
					`{"unknown":"Do not persist."}`,
					`{"upstream_error":null}`,
					`{"upstream_error":123}`,
					`{"upstream_error":"line\nbreak"}`,
					`{"upstream_error":"` + strings.Repeat("界", 1025) + `"}`,
				} {
					snapshot := CurrentRequestPolicy()
					assert.Error(t, UpdateRequestPolicyOptions(map[string]string{UpstreamErrorMessagesOption: invalid, "RetryTimes": "8"}, i18n.LangEn))
					assert.Same(t, snapshot, CurrentRequestPolicy())
					assert.Error(t, UpdateOption(UpstreamErrorMessagesOption, invalid))
					assert.Same(t, snapshot, CurrentRequestPolicy())
				}
				var stored Option
				require.NoError(t, db.Where(&Option{Key: UpstreamErrorMessagesOption}).First(&stored).Error)
				assert.JSONEq(t, custom, stored.Value)
				stored = Option{}
				require.NoError(t, db.Where(&Option{Key: "RetryTimes"}).First(&stored).Error)
				assert.Equal(t, "4", stored.Value)

				// The submitted map replaces the message map, not the other policy
				// options. Missing categories become localized defaults immediately.
				require.NoError(t, UpdateRequestPolicyOptions(map[string]string{UpstreamErrorMessagesOption: `{"upstream_rate_limit":"Try again shortly."}`}, i18n.LangEn))
				assert.Equal(t, map[UpstreamErrorCategory]string{UpstreamErrorRateLimit: "Try again shortly."}, CurrentRequestPolicy().UpstreamErrorMessages)
				assert.Equal(t, "上游服务商返回了错误。", CurrentRequestPolicy().UpstreamErrorMessage(UpstreamErrorGeneric, i18n.LangZhCN))
				assert.Equal(t, 4, CurrentRequestPolicy().RetryTimes)
				require.NoError(t, UpdateRequestPolicyOptions(map[string]string{"RetryTimes": "3"}))
				assert.Equal(t, "Try again shortly.", CurrentRequestPolicy().UpstreamErrorMessages[UpstreamErrorRateLimit], "omitting the option preserves its overrides")

				for _, language := range []string{i18n.LangEn, i18n.LangZhCN, i18n.LangZhTW} {
					defaults := make(map[UpstreamErrorCategory]string)
					for _, descriptor := range CurrentRequestPolicy().UpstreamErrorMessageDescriptors(language) {
						defaults[descriptor.Category] = descriptor.DefaultMessage
					}
					encoded, err := common.Marshal(defaults)
					require.NoError(t, err)
					require.NoError(t, UpdateRequestPolicyOptions(map[string]string{UpstreamErrorMessagesOption: string(encoded)}, language))
					stored = Option{}
					require.NoError(t, db.Where(&Option{Key: UpstreamErrorMessagesOption}).First(&stored).Error)
					assert.Equal(t, "{}", stored.Value, "saving populated defaults must not pin their language")
					for range 2 {
						require.NoError(t, LoadOptionsFromDatabase())
						assert.Empty(t, CurrentRequestPolicy().UpstreamErrorMessages)
						assert.Equal(t, "{}", CurrentRequestPolicy().Options[UpstreamErrorMessagesOption])
						assert.Equal(t, "上游服務商回傳了錯誤。", CurrentRequestPolicy().UpstreamErrorMessage(UpstreamErrorGeneric, i18n.LangZhTW))
					}
				}
				require.NoError(t, UpdateOption(UpstreamErrorMessagesOption, `{"upstream_error":"Custom message."}`))
				require.NoError(t, UpdateOption(UpstreamErrorMessagesOption, `{"upstream_error":""}`))
				require.NoError(t, LoadOptionsFromDatabase())
				assert.Empty(t, CurrentRequestPolicy().UpstreamErrorMessages)
				require.NoError(t, UpdateRequestPolicyOptions(map[string]string{"RetryTimes": "2"}))
			})
			rules := `[{"name":"session","model_regex":[".*"],"key_sources":[{"type":"request_header","key":"X-Session"}],"ttl_seconds":0,"skip_retry_on_failure":false,"include_using_group":false,"param_override_template":{"temperature":0},"future_field":{"enabled":false}}]`
			require.NoError(t, UpdateRequestPolicyOptions(map[string]string{"RetryTimes": "2", "channel_affinity_setting.rules": rules, "channel_affinity_setting.failure_threshold": "3", "channel_affinity_setting.retry_avoid_failed_channels": "false"}))
			require.NoError(t, UpdateOption("GroupLevels", `{"default":0,"vip":1}`))
			assert.Equal(t, 2, CurrentRequestPolicy().RetryTimes)
			assert.Equal(t, 2, common.RetryTimes, "the runtime global follows the same write")
			require.NoError(t, UpdateOption("AutomaticRetryStatusCodes", "429,500-503"))
			assert.Equal(t, "429,500-503", CurrentRequestPolicy().Options["AutomaticRetryStatusCodes"])
			assert.Equal(t, "429,500-503", operation_setting.AutomaticRetryStatusCodesToString())
			assert.Error(t, UpdateRequestPolicyOptions(map[string]string{"request_policy_setting.mode": "off"}), "the removed mode switch is not a policy option")
			assert.False(t, CurrentRequestPolicy().Affinity.Rules[0].SkipRetryOnFailure)
			assert.Equal(t, rules, CurrentRequestPolicy().Options["channel_affinity_setting.rules"])
			require.NoError(t, LoadOptionsFromDatabase())
			require.NoError(t, LoadOptionsFromDatabase())
			assert.Equal(t, 3, CurrentRequestPolicy().Affinity.FailureThreshold)
			assert.False(t, CurrentRequestPolicy().Affinity.RetryAvoidFailedChannels)
			assert.Equal(t, map[string]int{"default": 0, "vip": 1}, setting.GetGroupLevelsCopy())
			assert.Error(t, UpdateOption("GroupLevels", `{"vip":1.5}`))
			assert.Equal(t, map[string]int{"default": 0, "vip": 1}, setting.GetGroupLevelsCopy())
			assert.Equal(t, rules, CurrentRequestPolicy().Options["channel_affinity_setting.rules"], "legacy rule JSON survives reloads without dropping extension fields")
			require.NoError(t, UpdateRequestPolicyOptions(map[string]string{"channel_affinity_setting.session_mode": "strict"}))
			require.NoError(t, LoadOptionsFromDatabase())
			require.NoError(t, LoadOptionsFromDatabase())
			assert.Equal(t, "strict", CurrentRequestPolicy().Affinity.SessionMode)
			assert.Equal(t, rules, CurrentRequestPolicy().Options["channel_affinity_setting.rules"], "a global mode never rewrites rule fields")
			snapshot := CurrentRequestPolicy()
			assert.Error(t, UpdateRequestPolicyOptions(map[string]string{"channel_affinity_setting.session_mode": "unknown"}))
			assert.Same(t, snapshot, CurrentRequestPolicy())
			for _, value := range []string{"-1", "1.5", "bad", strconv.Itoa(math.MaxInt)} {
				assert.Error(t, UpdateRequestPolicyOptions(map[string]string{"RetryTimes": value}))
				assert.Same(t, snapshot, CurrentRequestPolicy())
			}
			assert.Error(t, UpdateRequestPolicyOptions(map[string]string{"channel_affinity_setting.rules": "[", "RetryTimes": "8"}))
			assert.Same(t, snapshot, CurrentRequestPolicy())
			var option Option
			require.NoError(t, db.Where(map[string]any{"key": "RetryTimes"}).First(&option).Error)
			assert.Equal(t, "2", option.Value)
			// Policy writes use UPDATE; the ordinary GroupLevels save now uses
			// Create with ON CONFLICT. Reject both real write paths so the fixture
			// still verifies that a failed save cannot publish draft permissions.
			require.NoError(t, db.Callback().Create().Before("gorm:create").Register("policy_fail", func(tx *gorm.DB) {
				if tx.Statement.Table == "policy_test_options" {
					tx.AddError(errors.New("save rejected"))
				}
			}))
			require.NoError(t, db.Callback().Update().Before("gorm:update").Register("policy_fail", func(tx *gorm.DB) {
				if tx.Statement.Table == "policy_test_options" {
					tx.AddError(errors.New("save rejected"))
				}
			}))
			assert.Error(t, UpdateRequestPolicyOptions(map[string]string{"RetryTimes": "8", "channel_affinity_setting.session_mode": "off", UpstreamErrorMessagesOption: `{"upstream_error":"Unsaved draft."}`}, i18n.LangEn))
			assert.Error(t, UpdateOption("GroupLevels", `{"default":0,"vip":99}`))
			assert.Equal(t, map[string]int{"default": 0, "vip": 1}, setting.GetGroupLevelsCopy(), "a failed save cannot change permissions")
			assert.Same(t, snapshot, CurrentRequestPolicy())
			require.NoError(t, db.Callback().Create().Remove("policy_fail"))
			require.NoError(t, db.Callback().Update().Remove("policy_fail"))
			option = Option{}
			require.NoError(t, db.Where(map[string]any{"key": "RetryTimes"}).First(&option).Error)
			assert.Equal(t, "2", option.Value)
			option = Option{}
			require.NoError(t, db.Where(&Option{Key: UpstreamErrorMessagesOption}).First(&option).Error)
			assert.Equal(t, "{}", option.Value, "a failed batch cannot persist the draft error message")
			require.NoError(t, LoadOptionsFromDatabase())
			assert.Empty(t, CurrentRequestPolicy().UpstreamErrorMessages)
			assert.Equal(t, "strict", CurrentRequestPolicy().Affinity.SessionMode, "a failed save keeps the persisted global mode")
			assert.Equal(t, map[string]int{"default": 0, "vip": 1}, setting.GetGroupLevelsCopy())
		})
	}
}

func TestRequestPolicyUpstreamErrorMessages(t *testing.T) {
	require.NoError(t, i18n.Init())
	snapshot, err := BuildRequestPolicy(nil)
	require.NoError(t, err)
	assert.Empty(t, snapshot.UpstreamErrorMessages)
	assert.Equal(t, "{}", snapshot.Options[UpstreamErrorMessagesOption])
	assert.Equal(t, []UpstreamErrorMessageDescriptor{
		{Category: "upstream_error", DefaultMessage: "The upstream provider returned an error.", EffectiveMessage: "The upstream provider returned an error."},
		{Category: "upstream_rejected", DefaultMessage: "The upstream provider rejected the request.", EffectiveMessage: "The upstream provider rejected the request."},
		{Category: "upstream_quota_exhausted", DefaultMessage: "The upstream provider reported a quota restriction.", EffectiveMessage: "The upstream provider reported a quota restriction."},
		{Category: "upstream_rate_limit", DefaultMessage: "The upstream provider is rate limiting requests.", EffectiveMessage: "The upstream provider is rate limiting requests."},
		{Category: "upstream_concurrency", DefaultMessage: "The upstream provider is temporarily unavailable.", EffectiveMessage: "The upstream provider is temporarily unavailable."},
		{Category: "upstream_unavailable", DefaultMessage: "The upstream provider is temporarily unavailable.", EffectiveMessage: "The upstream provider is temporarily unavailable."},
		{Category: "upstream_first_byte_timeout", DefaultMessage: "Timed out waiting for the first upstream response body byte.", EffectiveMessage: "Timed out waiting for the first upstream response body byte."},
	}, snapshot.UpstreamErrorMessageDescriptors(i18n.LangEn))

	custom, err := BuildRequestPolicy(map[string]string{UpstreamErrorMessagesOption: `{"upstream_concurrency":"Wait for an available slot.","upstream_error":"Please contact support.","upstream_rate_limit":""}`})
	require.NoError(t, err)
	assert.Equal(t, map[UpstreamErrorCategory]string{
		UpstreamErrorConcurrency: "Wait for an available slot.",
		UpstreamErrorGeneric:     "Please contact support.",
	}, custom.UpstreamErrorMessages)
	for _, language := range []string{i18n.LangEn, i18n.LangZhCN, i18n.LangZhTW} {
		assert.Equal(t, "Wait for an available slot.", custom.UpstreamErrorMessage(UpstreamErrorConcurrency, language))
		assert.Equal(t, i18n.Translate(language, i18n.MsgRelayUpstreamUnavailable), custom.UpstreamErrorMessage(UpstreamErrorUnavailable, language), "concurrency and unavailable have independent overrides")
		assert.Equal(t, i18n.Translate(language, i18n.MsgRelayUpstreamError), custom.UpstreamErrorMessage("unknown", language))
		defaults := make(map[UpstreamErrorCategory]string)
		for _, descriptor := range custom.UpstreamErrorMessageDescriptors(language) {
			defaults[descriptor.Category] = descriptor.DefaultMessage
			assert.Equal(t, custom.UpstreamErrorMessage(descriptor.Category, language), descriptor.EffectiveMessage)
			assert.Equal(t, custom.UpstreamErrorMessages[descriptor.Category] != "", descriptor.Overridden)
		}
		encoded, err := common.Marshal(defaults)
		require.NoError(t, err)
		normalized, err := NormalizeUpstreamErrorMessages(string(encoded), language)
		require.NoError(t, err)
		assert.Equal(t, "{}", normalized)
		defaults[UpstreamErrorRejected] = "Use another request."
		encoded, err = common.Marshal(defaults)
		require.NoError(t, err)
		normalized, err = NormalizeUpstreamErrorMessages(string(encoded), language)
		require.NoError(t, err)
		assert.Equal(t, `{"upstream_rejected":"Use another request."}`, normalized)
	}
	assert.Equal(t, "上游服务商返回了错误。", snapshot.UpstreamErrorMessage(UpstreamErrorGeneric, i18n.LangZhCN))
	assert.Equal(t, "上游服務商回傳了錯誤。", snapshot.UpstreamErrorMessage(UpstreamErrorGeneric, i18n.LangZhTW))
}

func TestRequestPolicyUpstreamErrorMessageValidation(t *testing.T) {
	for _, tc := range []struct {
		name  string
		value string
		valid bool
	}{
		{name: "empty option", value: "", valid: true},
		{name: "empty object", value: "{}", valid: true},
		{name: "empty category resets", value: `{"upstream_error":""}`, valid: true},
		{name: "unicode character boundary", value: `{"upstream_error":"` + strings.Repeat("界", 1024) + `"}`, valid: true},
		{name: "supplementary character boundary", value: `{"upstream_error":"` + strings.Repeat("😀", 1024) + `"}`, valid: true},
		{name: "total byte boundary", value: strings.Repeat(" ", 32*1024-2) + "{}", valid: true},
		{name: "unknown category", value: `{"upstream_secret":"Message."}`},
		{name: "empty category key", value: `{"":"Message."}`},
		{name: "null object", value: "null"},
		{name: "array", value: "[]"},
		{name: "null message", value: `{"upstream_error":null}`},
		{name: "number message", value: `{"upstream_error":42}`},
		{name: "boolean message", value: `{"upstream_error":true}`},
		{name: "nested message", value: `{"upstream_error":{}}`},
		{name: "trailing JSON", value: `{} {}`},
		{name: "malformed JSON", value: `{"upstream_error":`},
		{name: "unicode character overflow", value: `{"upstream_error":"` + strings.Repeat("界", 1025) + `"}`},
		{name: "total byte overflow", value: strings.Repeat(" ", 32*1024-1) + "{}"},
		{name: "NUL control", value: `{"upstream_error":"bad\u0000message"}`},
		{name: "line control", value: `{"upstream_error":"bad\nmessage"}`},
		{name: "tab control", value: `{"upstream_error":"bad\tmessage"}`},
		{name: "DEL control", value: `{"upstream_error":"bad\u007fmessage"}`},
		{name: "C1 control", value: `{"upstream_error":"bad\u0085message"}`},
		{name: "direction override", value: `{"upstream_error":"bad\u202emessage"}`},
		{name: "invalid UTF-8", value: "{\"upstream_error\":\"" + string([]byte{0xff}) + "\"}"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			snapshot, err := BuildRequestPolicy(map[string]string{UpstreamErrorMessagesOption: tc.value})
			if !tc.valid {
				require.Error(t, err)
				assert.Nil(t, snapshot)
				return
			}
			require.NoError(t, err)
			require.NotNil(t, snapshot)
		})
	}
}

func TestRequestPolicyFailoverSettings(t *testing.T) {
	defaults, err := BuildRequestPolicy(nil)
	require.NoError(t, err)
	assert.True(t, defaults.Affinity.RetryAvoidFailedChannels)
	assert.Equal(t, 1, defaults.Affinity.FailureThreshold)
	for _, rule := range defaults.Affinity.Rules {
		assert.Equal(t, "inherit", rule.SessionMode)
	}
	for _, value := range []string{"-1", "1.5", "1000001", "true"} {
		_, err := BuildRequestPolicy(map[string]string{"channel_affinity_setting.failure_threshold": value})
		assert.Error(t, err)
	}
	snapshot, err := BuildRequestPolicy(map[string]string{"channel_affinity_setting.failure_threshold": "0", "channel_affinity_setting.retry_avoid_failed_channels": "false", "channel_affinity_setting.rules": `[{"name":"legacy","skip_retry_on_failure":true}]`})
	require.NoError(t, err)
	assert.Zero(t, snapshot.Affinity.FailureThreshold)
	assert.False(t, snapshot.Affinity.RetryAvoidFailedChannels)
	assert.Empty(t, snapshot.Affinity.Rules[0].SessionMode)
}
