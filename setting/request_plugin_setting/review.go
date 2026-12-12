package request_plugin_setting

import (
	"encoding/json"
	"strings"

	"github.com/QuantumNous/new-api/common"
)

const ReviewSecretField = "_review_secret"

func ReviewSecretPurpose(instanceID string) string {
	return "options/" + InstancesOption + "/reviewApiKey/" + instanceID
}

// PublicInstance creates a detached write-only projection even for a disabled
// or unavailable plugin. Never return the persisted envelope to any viewer.
func PublicInstance(instance Instance, root bool) Instance {
	instance.ReviewKeyConfigured, instance.ClearReviewKey = false, false
	if !root {
		instance.Config = nil
		return instance
	}
	var fields map[string]json.RawMessage
	if common.Unmarshal(instance.Config, &fields) != nil || fields == nil {
		instance.Config = json.RawMessage("{}")
		return instance
	}
	if instance.Plugin == "request-filter" {
		var envelope string
		_ = common.Unmarshal(fields[ReviewSecretField], &envelope)
		instance.ReviewKeyConfigured = envelope != ""
		delete(fields, ReviewSecretField)
		fields["reviewApiKey"] = json.RawMessage(`""`)
	}
	instance.Config, _ = common.Marshal(fields)
	return instance
}

// NormalizeReviewSecret removes the browser input before plugin validation.
// Blank or omitted input preserves only the same saved instance/plugin secret.
// A submitted envelope is always refused; it cannot be copied between owners.
func NormalizeReviewSecret(instance Instance, saved *Instance, dryRun bool) (Instance, error) {
	instance.ReviewKeyConfigured = false
	if instance.Plugin != "request-filter" {
		if instance.ClearReviewKey {
			return Instance{}, common.NewMessage("Invalid parameters")
		}
		return instance, nil
	}
	var fields map[string]json.RawMessage
	if common.Unmarshal(instance.Config, &fields) != nil || fields == nil {
		return Instance{}, common.NewMessage("Invalid parameters")
	}
	if _, supplied := fields[ReviewSecretField]; supplied {
		return Instance{}, common.NewMessage("Invalid parameters")
	}
	var key string
	if raw, supplied := fields["reviewApiKey"]; supplied && (strings.TrimSpace(string(raw)) == "null" || common.Unmarshal(raw, &key) != nil) {
		return Instance{}, common.NewMessage("Invalid parameters")
	}
	delete(fields, "reviewApiKey")
	var envelope string
	if saved != nil && saved.ID == instance.ID && saved.Plugin == instance.Plugin {
		var previous map[string]json.RawMessage
		if common.Unmarshal(saved.Config, &previous) == nil {
			_ = common.Unmarshal(previous[ReviewSecretField], &envelope)
		}
	}
	if instance.ClearReviewKey {
		if key != "" {
			return Instance{}, common.NewMessage("Invalid parameters")
		}
		envelope = ""
	}
	if key != "" && !dryRun {
		// Relay tokens accept only an optional sk- prefix and ASCII token
		// material here; routing suffixes are never stored as credentials.
		material := strings.TrimPrefix(key, "sk-")
		if len(material) < 16 || len(material) > 128 || strings.IndexFunc(material, func(r rune) bool {
			return r < '0' || r > '9' && r < 'A' || r > 'Z' && r < 'a' || r > 'z'
		}) >= 0 {
			return Instance{}, common.NewMessage("Invalid review API key")
		}
		secret := []byte(key)
		var err error
		envelope, err = common.SealSecret(secret, ReviewSecretPurpose(instance.ID))
		clear(secret)
		if err != nil {
			return Instance{}, common.NewMessage("Configure a stable server secret before saving a review key")
		}
	}
	var enabled bool
	_ = common.Unmarshal(fields["reviewEnabled"], &enabled)
	if enabled && !dryRun {
		if envelope == "" {
			return Instance{}, common.NewMessage("A review API key is required when review is enabled")
		}
		secret, err := common.OpenSecret(envelope, ReviewSecretPurpose(instance.ID))
		clear(secret)
		if err != nil {
			return Instance{}, common.NewMessage("The saved review key could not be opened")
		}
	}
	// The validation input is secret-free; the controller reattaches this
	// envelope only after validation succeeded.
	instance.Config, _ = common.Marshal(fields)
	instance.ReviewSecret = envelope
	instance.ClearReviewKey = false
	return instance, nil
}
