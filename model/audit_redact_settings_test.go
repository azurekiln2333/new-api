package model

import (
	"encoding/json"
	"testing"

	"github.com/QuantumNous/new-api/common"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// auditSettingsDiffEntry is the typed shape p16/p17 decode from the stored audit
// row. `secret` is a boolean, so masking it as a credential would break every
// consumer of the diff.
type auditSettingsDiffEntry struct {
	Key    string `json:"key"`
	Before string `json:"before"`
	After  string `json:"after"`
	Secret bool   `json:"secret"`
}

// TestAuditSettingsDiffKeepsSecretFlag is the schema regression: a settings diff
// entry stores `secret` as a boolean, the sensitive values stay masked, and the
// row survives a real write and read with the typed shape intact. It uses the
// shared isolated store so the database type and pool are the production ones.
func TestAuditSettingsDiffKeepsSecretFlag(t *testing.T) {
	const secretValue = "sk-live-settings-diff-secret"
	db := useAuditChainStore(t, "sqlite")
	require.NoError(t, MigrateAuditLogs())

	entry := AuditLog{
		EventId: "settings-diff", CreatedAt: 1, Category: AuditCategoryOperation, Action: "option.update",
		Other: AuditOther{Op: &AuditOperation{Action: "option.update", Params: AuditFields{
			"changed_settings": []any{
				map[string]any{"key": "turnstile_secret_key", "before": "", "after": secretValue, "secret": true},
				map[string]any{"key": "site_name", "before": "old name", "after": "new name", "secret": false},
			},
		}}},
	}
	require.NoError(t, WriteAuditLogEntry(t.Context(), entry))

	var stored AuditLog
	require.NoError(t, db.Where("event_id = ?", "settings-diff").Take(&stored).Error)
	require.NotNil(t, stored.Other.Op)
	raw, err := common.Marshal(stored.Other.Op.Params["changed_settings"])
	require.NoError(t, err)
	assert.NotContains(t, string(raw), secretValue, "a secret setting value must be masked before storage")

	var decoded []auditSettingsDiffEntry
	require.NoError(t, common.Unmarshal(raw, &decoded), "the secret flag must still decode as a boolean")
	require.Len(t, decoded, 2)
	assert.Equal(t, "turnstile_secret_key", decoded[0].Key)
	assert.True(t, decoded[0].Secret, "`secret` is typed metadata, not a credential")
	assert.Equal(t, auditSecretMask, decoded[0].After, "the secret value is replaced by the mask")
	assert.Equal(t, "site_name", decoded[1].Key)
	assert.False(t, decoded[1].Secret)
	assert.Equal(t, "old name", decoded[1].Before, "an ordinary setting keeps its diff values")
	assert.Equal(t, "new name", decoded[1].After)
}

// TestAuditRedactDoesNotRelaxArbitrarySecretFields proves the settings-diff
// exemption is narrow: a `secret` field that is not part of that exact shape is
// still masked.
func TestAuditRedactDoesNotRelaxArbitrarySecretFields(t *testing.T) {
	const secretValue = "sk-live-arbitrary-secret"

	entry := AuditLog{EventId: "arbitrary", Category: AuditCategoryOperation, Other: AuditOther{
		Op: &AuditOperation{Action: "channel.update", Params: AuditFields{
			// No before/after: not a settings diff entry.
			"secret":      secretValue,
			"secret_meta": secretValue,
			"nested":      map[string]any{"secret": secretValue},
			"unrelated":   map[string]any{"secret": secretValue, "before": "b", "after": secretValue},
		}},
	}}
	RedactAuditSecrets(&entry)
	encoded, err := common.Marshal(entry.Other.Op.Params)
	require.NoError(t, err)
	assert.NotContains(t, string(encoded), secretValue, "only the typed settings diff shape keeps a boolean `secret`")

	// A settings diff entry whose setting name is not a string cannot be that
	// shape either, so its values are still masked.
	entry = AuditLog{EventId: "arbitrary-2", Category: AuditCategoryOperation, Other: AuditOther{
		Op: &AuditOperation{Action: "option.update", Params: AuditFields{
			"changed_settings": []any{
				map[string]any{"key": 7, "before": "b", "after": secretValue, "secret": true},
			},
		}},
	}}
	RedactAuditSecrets(&entry)
	encoded, err = common.Marshal(entry.Other.Op.Params)
	require.NoError(t, err)
	assert.NotContains(t, string(encoded), secretValue)
}

func TestAuditSettingsDiffSurvivesQueuedMetadata(t *testing.T) {
	const secretValue = "ordinary-looking-sensitive-value"
	for _, versioned := range []bool{false, true} {
		t.Run(map[bool]string{false: "legacy", true: "versioned"}[versioned], func(t *testing.T) {
			params := AuditFields{
				"changed_settings": []any{
					map[string]any{"key": "turnstile_secret_key", "before": "", "after": secretValue, "secret": true},
					map[string]any{"key": "site_name", "before": "site_name", "after": "new name", "secret": false},
				},
				"echo":         secretValue,
				"identity":     "turnstile_secret_key",
				"exact_number": json.RawMessage(`{"id":9007199254740993}`),
			}
			draft := AuditEventDraft{EventId: "queued-settings", Action: "option.update", Content: "changed " + secretValue}
			var err error
			var raw []byte
			if versioned {
				draft.Other = &AuditOther{Op: &AuditOperation{Action: draft.Action, Params: params}}
				err = draft.encodeMetadata()
			} else {
				raw, err = common.Marshal(params)
				draft.ParamsJson = string(raw)
			}
			require.NoError(t, err)
			redactAuditDraftSecrets(&draft)
			assert.NotContains(t, draft.Content, secretValue)
			if versioned {
				require.NoError(t, draft.encodeMetadata())
				var metadata auditOutboxMetadata
				require.NoError(t, common.UnmarshalJsonStr(draft.ParamsJson, &metadata))
				require.NotNil(t, metadata.Other)
				require.NotNil(t, metadata.Other.Op)
				params = metadata.Other.Op.Params
			} else {
				require.NoError(t, common.UnmarshalJsonStr(draft.ParamsJson, &params))
			}
			entry := AuditLog{Other: AuditOther{Op: &AuditOperation{Action: draft.Action, Params: params}}}
			// Delivery and subsequent reads redact already-encoded metadata again.
			RedactAuditSecrets(&entry)
			raw, err = common.Marshal(entry.Other.Op.Params)
			require.NoError(t, err)
			assert.NotContains(t, string(raw), secretValue)
			assert.Contains(t, string(raw), `9007199254740993`)
			var decoded struct {
				Changes  []auditSettingsDiffEntry `json:"changed_settings"`
				Echo     string                   `json:"echo"`
				Identity string                   `json:"identity"`
			}
			require.NoError(t, common.Unmarshal(raw, &decoded))
			require.Len(t, decoded.Changes, 2)
			assert.Equal(t, auditSettingsDiffEntry{Key: "turnstile_secret_key", After: auditSecretMask, Secret: true}, decoded.Changes[0])
			assert.Equal(t, auditSettingsDiffEntry{Key: "site_name", Before: "site_name", After: "new name"}, decoded.Changes[1])
			assert.Equal(t, auditSecretMask, decoded.Echo)
			assert.Equal(t, "turnstile_secret_key", decoded.Identity)
		})
	}
}

func TestAuditSettingsDiffInvalidSchemaMasksValues(t *testing.T) {
	const secretValue = "ordinary-sensitive-setting-value"
	for _, test := range []struct {
		name   string
		fields map[string]any
	}{
		{"invalid-key", map[string]any{"key": 7, "secret": true, "after": secretValue}},
		{"invalid-flag", map[string]any{"key": "site_name", "secret": "false", "after": secretValue}},
		{"missing-flag", map[string]any{"key": "site_name", "before": "", "after": secretValue}},
		{"object-value", map[string]any{"key": "api_key", "secret": true, "after": map[string]any{"value": secretValue}}},
		{"wrong-secret-flag", map[string]any{"key": "api_key", "secret": false, "after": secretValue}},
	} {
		t.Run(test.name, func(t *testing.T) {
			for _, encoded := range []bool{false, true} {
				var value any = test.fields
				if encoded {
					raw, err := common.Marshal(value)
					require.NoError(t, err)
					value = json.RawMessage(raw)
				}
				entry := AuditLog{Content: secretValue, Other: AuditOther{Op: &AuditOperation{Params: AuditFields{"changed_settings": []any{value}, "echo": secretValue}}}}
				RedactAuditSecrets(&entry)
				raw, err := common.Marshal(entry)
				require.NoError(t, err)
				assert.NotContains(t, string(raw), secretValue)
			}
		})
	}
}
