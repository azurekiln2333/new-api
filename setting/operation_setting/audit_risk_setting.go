package operation_setting

import (
	"strconv"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/config"
)

// C3/C4 risk-control options. They live in the same registered option group as
// the other settings, so an administrator edit is audited by the ordinary
// settings diff and replicated to every node by the option sync.
const (
	AutoBanEnabledOptionKey       = "security_audit.auto_ban_enabled"
	AutoBanThresholdOptionKey     = "security_audit.auto_ban_threshold"
	AutoBanWindowSecondsOptionKey = "security_audit.auto_ban_window_seconds"
	PrehashMinLengthOptionKey     = "security_audit.prehash_min_length"

	AuditRiskDefaultAutoBanThreshold     = 3
	AuditRiskMinAutoBanThreshold         = 1
	AuditRiskMaxAutoBanThreshold         = 1000
	AuditRiskDefaultAutoBanWindowSeconds = 3600
	AuditRiskMinAutoBanWindowSeconds     = 60
	AuditRiskMaxAutoBanWindowSeconds     = 30 * 24 * 3600
	AuditRiskDefaultPrehashMinLength     = 24
	AuditRiskMinPrehashMinLength         = 8
	AuditRiskMaxPrehashMinLength         = 4096
)

// AuditRiskSetting holds the C3 auto-ban policy and the C4 global pre-hash
// admission floor. Auto-ban is off by default: an operator opts in explicitly.
type AuditRiskSetting struct {
	AutoBanEnabled       bool `json:"auto_ban_enabled"`
	AutoBanThreshold     int  `json:"auto_ban_threshold"`
	AutoBanWindowSeconds int  `json:"auto_ban_window_seconds"`
	PrehashMinLength     int  `json:"prehash_min_length"`
}

func DefaultAuditRiskSetting() AuditRiskSetting {
	return AuditRiskSetting{
		AutoBanEnabled:       false,
		AutoBanThreshold:     AuditRiskDefaultAutoBanThreshold,
		AutoBanWindowSeconds: AuditRiskDefaultAutoBanWindowSeconds,
		PrehashMinLength:     AuditRiskDefaultPrehashMinLength,
	}
}

var auditRiskSetting = DefaultAuditRiskSetting()

func init() {
	config.GlobalConfig.Register("security_audit", &auditRiskSetting)
}

// AuditRisk snapshots the risk-control policy under the same lock as option
// writes. Out-of-range values fall back to the shipped defaults so a corrupted
// option can never disable the window or admit a one-character message.
func AuditRisk() AuditRiskSetting {
	common.OptionMapRWMutex.RLock()
	defer common.OptionMapRWMutex.RUnlock()
	return normalizeAuditRiskSetting(auditRiskSetting)
}

// SetAuditRiskForTest replaces the in-memory policy for one test. It exists so
// a test can drive the shipped default without a database; production code only
// ever changes the policy through the registered option map.
func SetAuditRiskForTest(value AuditRiskSetting) {
	common.OptionMapRWMutex.Lock()
	defer common.OptionMapRWMutex.Unlock()
	auditRiskSetting = normalizeAuditRiskSetting(value)
}

// normalizeAuditRiskSetting folds an out-of-range value back to the default,
// the same rule AuditRisk applies on every read.
func normalizeAuditRiskSetting(value AuditRiskSetting) AuditRiskSetting {
	if value.AutoBanThreshold < AuditRiskMinAutoBanThreshold || value.AutoBanThreshold > AuditRiskMaxAutoBanThreshold {
		value.AutoBanThreshold = AuditRiskDefaultAutoBanThreshold
	}
	if value.AutoBanWindowSeconds < AuditRiskMinAutoBanWindowSeconds || value.AutoBanWindowSeconds > AuditRiskMaxAutoBanWindowSeconds {
		value.AutoBanWindowSeconds = AuditRiskDefaultAutoBanWindowSeconds
	}
	if value.PrehashMinLength < AuditRiskMinPrehashMinLength || value.PrehashMinLength > AuditRiskMaxPrehashMinLength {
		value.PrehashMinLength = AuditRiskDefaultPrehashMinLength
	}
	return value
}

// ValidateAuditRiskOption checks a submitted option value before it is stored.
func ValidateAuditRiskOption(key, value string) error {
	switch key {
	case AutoBanEnabledOptionKey:
		if value != "true" && value != "false" {
			return common.NewMessage("Invalid parameters")
		}
	case AutoBanThresholdOptionKey:
		threshold, err := strconv.Atoi(value)
		if err != nil || threshold < AuditRiskMinAutoBanThreshold || threshold > AuditRiskMaxAutoBanThreshold {
			return common.NewMessage("Auto-ban threshold must be a whole number between 1 and 1000")
		}
	case AutoBanWindowSecondsOptionKey:
		seconds, err := strconv.Atoi(value)
		if err != nil || seconds < AuditRiskMinAutoBanWindowSeconds || seconds > AuditRiskMaxAutoBanWindowSeconds {
			return common.NewMessage("Auto-ban window must be a whole number of seconds between 60 and 2592000")
		}
	case PrehashMinLengthOptionKey:
		runes, err := strconv.Atoi(value)
		if err != nil || runes < AuditRiskMinPrehashMinLength || runes > AuditRiskMaxPrehashMinLength {
			return common.NewMessage("Minimum flagged message length must be a whole number between 8 and 4096")
		}
	}
	return nil
}
