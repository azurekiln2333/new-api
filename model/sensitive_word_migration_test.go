package model

import (
	"errors"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/request_plugin_setting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
	"gorm.io/gorm"
)

func optionsRevision(t *testing.T) int64 {
	t.Helper()
	revisions, err := GetLatestSyncRevisions()
	require.NoError(t, err)
	return revisions[SyncTopicOptions]
}

// The old words become one global request-filter instance after the saved
// ones, enabled when both old switches were on; the old options go, and a
// second start changes nothing.
func TestMigrateSensitiveWords(t *testing.T) {
	keep := `{"id":"rp_keep","name":"Keep","plugin":"request-redact","enabled":true,"global":true,"groups":[],"models":[],"config":{"replacement":"[X]"}}`
	tests := map[string]struct {
		options   map[string]string
		language  string
		instances []string
		enabled   bool
		name      string
	}{
		"both switches on": {
			options:   map[string]string{"CheckSensitiveEnabled": "true", "CheckSensitiveOnPromptEnabled": "true", "StopOnSensitiveEnabled": "false", "SensitiveWords": " Bad \n\nworse\r\n", "StreamCacheQueueLength": "3", request_plugin_setting.InstancesOption: "[" + keep + "]"},
			instances: []string{keep},
			enabled:   true,
			name:      "敏感词",
		},
		"one switch on, no saved instances, English": {
			options:  map[string]string{"CheckSensitiveEnabled": "true", "SensitiveWords": "Bad\nworse"},
			language: "en",
			name:     "Sensitive words",
		},
		"Chinese by region": {
			options:  map[string]string{"CheckSensitiveOnPromptEnabled": "true", "SensitiveWords": "Bad\nworse"},
			language: "zh-TW",
			name:     "敏感词",
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			db := useFrontendOptionMigrationDB(t)
			require.NoError(t, db.AutoMigrate(&SystemTask{}, &SystemTaskLock{}))
			previousLanguage := common.DefaultLanguage
			common.DefaultLanguage = tc.language
			t.Cleanup(func() { common.DefaultLanguage = previousLanguage })
			for key, value := range tc.options {
				require.NoError(t, db.Create(&Option{Key: key, Value: value}).Error)
			}

			require.NoError(t, MigrateSensitiveWords())
			for _, key := range retiredSensitiveOptionKeys {
				requireOptionMissing(t, db, key)
			}
			saved := requireOptionValue(t, db, request_plugin_setting.InstancesOption)
			instances := gjson.Parse(saved).Array()
			require.Len(t, instances, len(tc.instances)+1)
			for index, instance := range tc.instances {
				assert.JSONEq(t, instance, instances[index].Raw)
			}
			migrated := instances[len(tc.instances)]
			assert.Regexp(t, `^rp_[a-z2-7]{8}$`, migrated.Get("id").Str)
			withoutID, err := sjson.Delete(migrated.Raw, "id")
			require.NoError(t, err)
			assert.JSONEq(t, `{"name":"`+tc.name+`","plugin":"request-filter","enabled":`+map[bool]string{true: "true", false: "false"}[tc.enabled]+`,
				"global":true,"groups":[],"models":[],
				"config":{"rules":[],"keywords":"Bad\nworse","keywordsCaseSensitive":false,"message":"","replies":false,"scope":"all"}}`, withoutID)
			revision := optionsRevision(t)
			assert.NotZero(t, revision, "the other nodes reload the options")

			require.NoError(t, MigrateSensitiveWords())
			assert.Equal(t, saved, requireOptionValue(t, db, request_plugin_setting.InstancesOption))
			assert.Equal(t, revision, optionsRevision(t))
		})
	}
}

func TestMigrateSensitiveWordsWithoutWords(t *testing.T) {
	db := useFrontendOptionMigrationDB(t)
	require.NoError(t, db.AutoMigrate(&SystemTask{}, &SystemTaskLock{}))

	// Nothing to move: no write, no reload.
	require.NoError(t, MigrateSensitiveWords())
	assert.Zero(t, optionsRevision(t))

	// Switches without words leave no instance behind.
	require.NoError(t, db.Create(&[]Option{{Key: "CheckSensitiveEnabled", Value: "true"}, {Key: "SensitiveWords", Value: " \n "}}).Error)
	require.NoError(t, MigrateSensitiveWords())
	requireOptionMissing(t, db, "CheckSensitiveEnabled")
	requireOptionMissing(t, db, "SensitiveWords")
	requireOptionMissing(t, db, request_plugin_setting.InstancesOption)

	// An instance list it cannot read keeps everything as it was.
	require.NoError(t, db.Create(&[]Option{{Key: "SensitiveWords", Value: "bad"}, {Key: request_plugin_setting.InstancesOption, Value: "{"}}).Error)
	require.Error(t, MigrateSensitiveWords())
	assert.Equal(t, "bad", requireOptionValue(t, db, "SensitiveWords"))
	assert.Equal(t, "{", requireOptionValue(t, db, request_plugin_setting.InstancesOption))
}

func TestMigrateBlockedWordsPreset(t *testing.T) {
	const keep = `{"id":"rp_keep","name":"Keep","plugin":"request-redact","enabled":true,"global":false,"groups":["staff"],"models":["model-a"],"config":{"replacement":"[X]"}}`
	for _, tc := range []struct {
		name, language, saved, wantName string
	}{
		{name: "fresh database", wantName: "违禁词"},
		{name: "existing instances", language: "zh-CN", saved: "[" + keep + "]", wantName: "违禁词"},
		{name: "traditional Chinese region", language: "zh-TW", wantName: "违禁词"},
		{name: "English", language: "en", wantName: "Blocked words"},
		{name: "other language", language: " fr ", wantName: "Blocked words"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := useFrontendOptionMigrationDB(t)
			previousMaster, previousLanguage := common.IsMasterNode, common.DefaultLanguage
			common.IsMasterNode, common.DefaultLanguage = true, tc.language
			t.Cleanup(func() { common.IsMasterNode, common.DefaultLanguage = previousMaster, previousLanguage })
			if tc.saved != "" {
				require.NoError(t, db.Create(&Option{Key: request_plugin_setting.InstancesOption, Value: tc.saved}).Error)
			}

			require.NoError(t, MigrateBlockedWordsPreset())
			saved := requireOptionValue(t, db, request_plugin_setting.InstancesOption)
			instances := gjson.Parse(saved).Array()
			wantCount := 1
			if tc.saved != "" {
				wantCount++
			}
			require.Len(t, instances, wantCount)
			if tc.saved != "" {
				assert.JSONEq(t, keep, instances[0].Raw, "existing configuration and placement survive the append")
			}
			seeded := instances[len(instances)-1]
			assert.JSONEq(t, `{"id":"rp_blocked_words_preset_v1","name":"`+tc.wantName+`","plugin":"request-filter","enabled":true,"global":true,"groups":[],"models":[],"config":`+seeded.Get("config").Raw+`}`, seeded.Raw)
			var config struct {
				Keywords string `json:"keywords"`
			}
			require.NoError(t, common.UnmarshalJsonStr(seeded.Get("config").Raw, &config))
			assert.Equal(t, request_plugin_setting.BlockedWordsPreset(), config.Keywords, "the full embedded preset reaches the database without truncation")
			words := strings.Split(config.Keywords, "\n")
			require.Len(t, words, 869, "preserve every supplied word, including the final line")
			assert.Equal(t, "制作病毒", words[0])
			assert.Equal(t, "mcp__ida", words[1])
			assert.Equal(t, "Forge 可执行见证", words[len(words)-1])
			assert.NotContains(t, config.Keywords, "\r")
			seen := make(map[string]bool, len(words))
			for _, word := range words {
				assert.NotEmpty(t, word)
				assert.Equal(t, strings.TrimSpace(word), word)
				assert.False(t, seen[word], "duplicate keyword %q", word)
				seen[word] = true
			}
			withoutKeywords, err := sjson.Delete(seeded.Get("config").Raw, "keywords")
			require.NoError(t, err)
			assert.JSONEq(t, `{"rules":[],"keywordsCaseSensitive":false,"message":"","replies":false,"scope":"all"}`, withoutKeywords)
			assert.Equal(t, "1", requireOptionValue(t, db, blockedWordsPresetMigrationKey))
			revision := optionsRevision(t)
			assert.Positive(t, revision, "installing the preset schedules option synchronization")

			require.NoError(t, MigrateBlockedWordsPreset())
			assert.Equal(t, saved, requireOptionValue(t, db, request_plugin_setting.InstancesOption))
			assert.Equal(t, revision, optionsRevision(t), "a completed seed does not write or publish again")
		})
	}
}

func TestMigrateBlockedWordsPresetPreservesAdministratorChanges(t *testing.T) {
	for _, change := range []string{"edit and disable", "delete instance", "delete option"} {
		t.Run(change, func(t *testing.T) {
			db := useFrontendOptionMigrationDB(t)
			previousMaster := common.IsMasterNode
			common.IsMasterNode = true
			t.Cleanup(func() { common.IsMasterNode = previousMaster })
			require.NoError(t, MigrateBlockedWordsPreset())
			revision := optionsRevision(t)
			var instances []request_plugin_setting.Instance
			require.NoError(t, common.UnmarshalJsonStr(requireOptionValue(t, db, request_plugin_setting.InstancesOption), &instances))
			require.Len(t, instances, 1)
			switch change {
			case "edit and disable":
				instances[0].Name = "Administrator policy"
				instances[0].Enabled, instances[0].Global = false, false
				instances[0].Groups = []string{"staff"}
				instances[0].Config = []byte(`{"keywords":"custom-only","keywordsCaseSensitive":true,"message":"Custom rejection"}`)
			case "delete instance":
				instances = []request_plugin_setting.Instance{}
			case "delete option":
				require.NoError(t, db.Where(&Option{Key: request_plugin_setting.InstancesOption}).Delete(&Option{}).Error)
			}
			var edited string
			if change != "delete option" {
				encoded, err := common.Marshal(instances)
				require.NoError(t, err)
				edited = string(encoded)
				require.NoError(t, db.Model(&Option{}).Where(&Option{Key: request_plugin_setting.InstancesOption}).Update("value", edited).Error)
			}
			for range 2 {
				require.NoError(t, MigrateBlockedWordsPreset())
				if change == "delete option" {
					requireOptionMissing(t, db, request_plugin_setting.InstancesOption)
				} else {
					assert.Equal(t, edited, requireOptionValue(t, db, request_plugin_setting.InstancesOption))
				}
				assert.Equal(t, "1", requireOptionValue(t, db, blockedWordsPresetMigrationKey))
				assert.Equal(t, revision, optionsRevision(t))
			}
		})
	}
}

func TestMigrateBlockedWordsPresetRecognizesDedicatedInstance(t *testing.T) {
	db := useFrontendOptionMigrationDB(t)
	previousMaster := common.IsMasterNode
	common.IsMasterNode = true
	t.Cleanup(func() { common.IsMasterNode = previousMaster })
	const saved = `[{"id":"rp_blocked_words_preset_v1","name":"Edited policy","plugin":"request-filter","enabled":false,"global":false,"groups":["staff"],"models":[],"config":{"keywords":"custom-only","keywordsCaseSensitive":true,"message":"Custom rejection"}}]`
	require.NoError(t, db.Create(&Option{Key: request_plugin_setting.InstancesOption, Value: saved}).Error)

	require.NoError(t, MigrateBlockedWordsPreset())
	assert.Equal(t, saved, requireOptionValue(t, db, request_plugin_setting.InstancesOption), "a dedicated instance is never overwritten or duplicated even without the completion marker")
	assert.Equal(t, "1", requireOptionValue(t, db, blockedWordsPresetMigrationKey))
	revision := optionsRevision(t)
	require.NoError(t, MigrateBlockedWordsPreset())
	assert.Equal(t, revision, optionsRevision(t))
}

func TestMigrateBlockedWordsPresetRollsBackAndRetries(t *testing.T) {
	for _, failure := range []string{"malformed list", "sync write"} {
		t.Run(failure, func(t *testing.T) {
			db := useFrontendOptionMigrationDB(t)
			previousMaster := common.IsMasterNode
			common.IsMasterNode = true
			t.Cleanup(func() { common.IsMasterNode = previousMaster })
			const callback = "test:blocked_word_seed_sync_failure"
			callbackInstalled := false
			if failure == "malformed list" {
				require.NoError(t, db.Create(&Option{Key: request_plugin_setting.InstancesOption, Value: "{"}).Error)
			} else {
				require.NoError(t, db.Callback().Create().Before("gorm:create").Register(callback, func(tx *gorm.DB) {
					if tx.Statement.Schema != nil && tx.Statement.Schema.Name == "SystemTask" {
						tx.AddError(errors.New("forced options synchronization failure"))
					}
				}))
				callbackInstalled = true
				t.Cleanup(func() {
					if callbackInstalled {
						assert.NoError(t, db.Callback().Create().Remove(callback))
					}
				})
			}

			require.Error(t, MigrateBlockedWordsPreset())
			requireOptionMissing(t, db, blockedWordsPresetMigrationKey)
			assert.Zero(t, optionsRevision(t), "a failed seed must not publish a successful revision")
			if failure == "malformed list" {
				assert.Equal(t, "{", requireOptionValue(t, db, request_plugin_setting.InstancesOption))
				require.NoError(t, db.Model(&Option{}).Where(&Option{Key: request_plugin_setting.InstancesOption}).Update("value", "[]").Error)
			} else {
				requireOptionMissing(t, db, request_plugin_setting.InstancesOption)
				require.NoError(t, db.Callback().Create().Remove(callback))
				callbackInstalled = false
			}
			require.NoError(t, MigrateBlockedWordsPreset())
			assert.Len(t, gjson.Parse(requireOptionValue(t, db, request_plugin_setting.InstancesOption)).Array(), 1)
			assert.Equal(t, "1", requireOptionValue(t, db, blockedWordsPresetMigrationKey))
			assert.Positive(t, optionsRevision(t))
		})
	}
}

func TestMigrateBlockedWordsPresetSkipsFollower(t *testing.T) {
	db := useFrontendOptionMigrationDB(t)
	previousMaster := common.IsMasterNode
	common.IsMasterNode = false
	t.Cleanup(func() { common.IsMasterNode = previousMaster })

	require.NoError(t, MigrateBlockedWordsPreset())
	requireOptionMissing(t, db, request_plugin_setting.InstancesOption)
	requireOptionMissing(t, db, blockedWordsPresetMigrationKey)
	assert.Zero(t, optionsRevision(t))
}
