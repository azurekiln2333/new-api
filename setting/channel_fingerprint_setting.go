package setting

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/common"
)

// ChannelFingerprintOptionKey stores the root-only scheduled fingerprint
// settings as one validated JSON document.
const ChannelFingerprintOptionKey = "channel_fingerprints"

const (
	ChannelFingerprintMaxWhitelist = 100
	ChannelFingerprintDefaultHours = 24
	ChannelFingerprintDefaultConc  = 1
)

// ChannelFingerprintWhitelistPair is one exact (channel, model) probe target.
type ChannelFingerprintWhitelistPair struct {
	ChannelID int    `json:"channel_id"`
	ModelName string `json:"model_name"`
}

// ChannelFingerprintSettings is the frozen root scheduling DTO. It is disabled
// by default so a new deployment never spends upstream quota unasked.
type ChannelFingerprintSettings struct {
	Enabled       bool                              `json:"enabled"`
	IntervalHours int                               `json:"interval_hours"`
	Concurrency   int                               `json:"concurrency"`
	Whitelist     []ChannelFingerprintWhitelistPair `json:"whitelist"`
}

// ChannelFingerprintDefaultJSON is the startup document: scheduling off, 24h,
// one worker, empty whitelist. It is seeded only when the row is absent, so an
// operator's saved choice is never overwritten.
func ChannelFingerprintDefaultJSON() string {
	encoded, err := common.Marshal(NormalizeChannelFingerprintSettings(ChannelFingerprintSettings{}))
	if err != nil {
		return `{"enabled":false,"interval_hours":24,"concurrency":1,"whitelist":[]}`
	}
	return string(encoded)
}

// NormalizeChannelFingerprintSettings applies the documented defaults to zero
// values without widening an explicit choice.
func NormalizeChannelFingerprintSettings(settings ChannelFingerprintSettings) ChannelFingerprintSettings {
	if settings.IntervalHours == 0 {
		settings.IntervalHours = ChannelFingerprintDefaultHours
	}
	if settings.Concurrency == 0 {
		settings.Concurrency = ChannelFingerprintDefaultConc
	}
	if settings.Whitelist == nil {
		settings.Whitelist = []ChannelFingerprintWhitelistPair{}
	}
	return settings
}

// ValidateChannelFingerprintSettings enforces the closed option sets: 12 or 24
// hours, 1 or 2 concurrent probes, at most 100 exact unique pairs.
func ValidateChannelFingerprintSettings(settings ChannelFingerprintSettings) error {
	if settings.IntervalHours != 12 && settings.IntervalHours != 24 {
		return errors.New("interval_hours must be 12 or 24")
	}
	if settings.Concurrency != 1 && settings.Concurrency != 2 {
		return errors.New("concurrency must be 1 or 2")
	}
	if len(settings.Whitelist) > ChannelFingerprintMaxWhitelist {
		return fmt.Errorf("whitelist cannot exceed %d pairs", ChannelFingerprintMaxWhitelist)
	}
	seen := make(map[string]struct{}, len(settings.Whitelist))
	for _, pair := range settings.Whitelist {
		if pair.ChannelID <= 0 || strings.TrimSpace(pair.ModelName) == "" || strings.TrimSpace(pair.ModelName) != pair.ModelName ||
			len(pair.ModelName) > 1024 || strings.ContainsRune(pair.ModelName, '\x00') {
			return errors.New("whitelist contains an invalid pair")
		}
		key := fmt.Sprintf("%d:%s", pair.ChannelID, pair.ModelName)
		if _, duplicate := seen[key]; duplicate {
			return errors.New("whitelist contains a duplicate pair")
		}
		seen[key] = struct{}{}
	}
	return nil
}

// ValidateChannelFingerprintSettingsJSON is the option-write gate, so a
// malformed document is rejected before it is stored.
func ValidateChannelFingerprintSettingsJSON(value string) error {
	var settings ChannelFingerprintSettings
	if err := common.UnmarshalJsonStr(value, &settings); err != nil {
		return errors.New("Invalid parameters")
	}
	return ValidateChannelFingerprintSettings(settings)
}

// ParseChannelFingerprintSettings reads the stored document with defaults. An
// absent or unreadable document keeps scheduling off.
func ParseChannelFingerprintSettings(raw string) (ChannelFingerprintSettings, error) {
	settings := ChannelFingerprintSettings{}
	if strings.TrimSpace(raw) == "" {
		return NormalizeChannelFingerprintSettings(settings), nil
	}
	if err := common.UnmarshalJsonStr(raw, &settings); err != nil {
		return NormalizeChannelFingerprintSettings(ChannelFingerprintSettings{}), err
	}
	settings = NormalizeChannelFingerprintSettings(settings)
	if err := ValidateChannelFingerprintSettings(settings); err != nil {
		return NormalizeChannelFingerprintSettings(ChannelFingerprintSettings{}), err
	}
	return settings, nil
}

// ChannelFingerprintWhitelisted reports whether one exact pair is scheduled.
func ChannelFingerprintWhitelisted(settings ChannelFingerprintSettings, channelID int, modelName string) bool {
	return slices.ContainsFunc(settings.Whitelist, func(pair ChannelFingerprintWhitelistPair) bool {
		return pair.ChannelID == channelID && pair.ModelName == modelName
	})
}
