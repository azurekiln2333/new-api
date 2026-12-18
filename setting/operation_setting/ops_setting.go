package operation_setting

import (
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/config"
)

const (
	OpsEventRetentionDaysOptionKey     = "ops_setting.event_retention_days"
	OpsSystemLogRetentionDaysOptionKey = "ops_setting.system_log_retention_days"
	OpsLogCapacityOptionKey            = "ops_setting.system_log_capacity"
	OpsReportEnabledOptionKey          = "ops_setting.report_enabled"
	OpsReportFrequencyOptionKey        = "ops_setting.report_frequency"
	OpsReportRecipientOptionKey        = "ops_setting.report_recipient"

	OpsMinSystemLogCapacity         = 100
	OpsMaxSystemLogCapacity         = 5000
	OpsMinSystemLogRetentionDays    = 1
	OpsMaxSystemLogRetentionDays    = 90
	OpsMaxEventRetentionDays        = 365
	OpsDefaultSystemLogCapacity     = 500
	OpsDefaultSystemLogRetentionDay = 7
	OpsDefaultEventRetentionDays    = 30
	OpsReportFrequencyDaily         = "daily"
	OpsReportFrequencyWeekly        = "weekly"
)

// OpsSetting stores the operator-facing monitoring knobs. The defaults keep a
// bounded system log ring and a short alert history; zero retention in the
// event or system log fields means the admin explicitly disabled purging.
type OpsSetting struct {
	EventRetentionDays     int    `json:"event_retention_days"`
	SystemLogRetentionDays int    `json:"system_log_retention_days"`
	SystemLogCapacity      int    `json:"system_log_capacity"`
	ReportEnabled          bool   `json:"report_enabled"`
	ReportFrequency        string `json:"report_frequency"`
	ReportRecipient        string `json:"report_recipient"`
}

var opsSetting = OpsSetting{
	EventRetentionDays:     OpsDefaultEventRetentionDays,
	SystemLogRetentionDays: OpsDefaultSystemLogRetentionDay,
	SystemLogCapacity:      OpsDefaultSystemLogCapacity,
	ReportFrequency:        OpsReportFrequencyDaily,
}

func init() {
	config.GlobalConfig.Register("ops_setting", &opsSetting)
}

func GetOpsSetting() *OpsSetting {
	return &opsSetting
}

// OpsReportInterval returns the digest schedule period for the configured
// frequency. Unknown values fall back to daily.
func OpsReportInterval() time.Duration {
	if opsSetting.ReportFrequency == OpsReportFrequencyWeekly {
		return 7 * 24 * time.Hour
	}
	return 24 * time.Hour
}

// ValidateOpsOption checks every option value at the shared option writer so a
// negative capacity, oversized history or malformed recipient is rejected
// before it reaches the in-memory snapshot or runtime.
func ValidateOpsOption(key, value string) error {
	key = strings.TrimSpace(key)
	if !strings.HasPrefix(key, "ops_setting.") {
		return nil
	}
	invalid := common.NewMessage("Invalid parameters")
	switch key {
	case OpsLogCapacityOptionKey:
		capacity, err := strconv.Atoi(strings.TrimSpace(value))
		if err != nil || capacity < OpsMinSystemLogCapacity || capacity > OpsMaxSystemLogCapacity {
			return invalid
		}
	case OpsSystemLogRetentionDaysOptionKey:
		days, err := strconv.Atoi(strings.TrimSpace(value))
		if err != nil || days < 0 || days > OpsMaxSystemLogRetentionDays {
			return invalid
		}
	case OpsEventRetentionDaysOptionKey:
		days, err := strconv.Atoi(strings.TrimSpace(value))
		if err != nil || days < 0 || days > OpsMaxEventRetentionDays {
			return invalid
		}
	case OpsReportEnabledOptionKey:
		if value != "true" && value != "false" {
			return invalid
		}
	case OpsReportFrequencyOptionKey:
		if value != OpsReportFrequencyDaily && value != OpsReportFrequencyWeekly {
			return invalid
		}
	case OpsReportRecipientOptionKey:
		if value != "" && (len(value) > 320 || !validOpsRecipient(value)) {
			return invalid
		}
	default:
		return invalid
	}
	return nil
}

func validOpsRecipient(value string) bool {
	parts := strings.Split(value, ",")
	if len(parts) > 10 {
		return false
	}
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" || strings.ContainsAny(part, "\r\n\t ;<>:\"") {
			return false
		}
		local, domain, ok := strings.Cut(part, "@")
		if !ok || local == "" || domain == "" || !strings.Contains(domain, ".") {
			return false
		}
		if strings.HasPrefix(domain, ".") || strings.HasSuffix(domain, ".") {
			return false
		}
	}
	return true
}
