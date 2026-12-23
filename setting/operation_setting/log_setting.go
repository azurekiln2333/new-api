package operation_setting

import (
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/config"
)

const (
	LogMaxRangeDaysOptionKey             = "log_setting.max_range_days"
	LogRetentionDaysOptionKey            = "log_setting.retention_days"
	AuditRetentionDaysOptionKey          = "log_setting.audit_retention_days"
	OpsBackupRetentionDaysOptionKey      = "log_setting.ops_backup_retention_days"
	RecordIPLogOptionKey                 = "log_setting.record_ip_enabled"
	RequestContentRetentionDaysOptionKey = "log_setting.request_content_retention_days"
	RequestContentEnabledOptionKey       = "log_setting.request_content_enabled"
	RequestContentMaxBytesOptionKey      = "log_setting.request_content_max_bytes"
	RequestContentCapacityBytesOptionKey = "log_setting.request_content_capacity_bytes"
	TotalCapacityBytesOptionKey           = "log_setting.total_capacity_bytes"
	UsageEventRetentionDaysOptionKey     = "log_setting.usage_event_retention_days"
	UsageEventCleanupBatchOptionKey      = "log_setting.usage_event_cleanup_batch"

	// Keep byte values exact in the web console as well as in Go.
	MaxRequestContentCapacityBytes int64 = 9007199254740991
	// DefaultRequestContentCapacityBytes caps retained raw request payloads at
	// 2 GB (2,000,000,000 decimal bytes, matching the console GB unit) out of
	// the box so high-volume gateways roll over oldest payloads automatically
	// instead of filling disk. Setting 0 disables capacity eviction.
	DefaultRequestContentCapacityBytes int64 = 2_000_000_000
	MaxLogRetentionDays                      = 36500
)

// LogSetting limits how far regular users can reach into usage logs.
type LogSetting struct {
	// UserExportEnabled lets regular users export their own usage logs.
	// Administrators can always export.
	UserExportEnabled bool `json:"user_export_enabled"`
	// MaxRangeDays is the longest time range a user can search in their logs
	// and dashboard, and the longest range any export can cover.
	MaxRangeDays int `json:"max_range_days"`
	// Zero preserves existing history until a root administrator opts in.
	RetentionDays int `json:"retention_days"`
	// AuditRetentionDays trims the oldest audit chain rows only. Zero keeps the
	// whole chain; the trimmed prefix stays a verifiable retention fact.
	AuditRetentionDays int `json:"audit_retention_days"`
	// OpsBackupRetentionDays trims completed ops backup archives. Nil means the
	// shipped default applies; an explicit 0 keeps archives until an operator
	// deletes them.
	OpsBackupRetentionDays *int `json:"ops_backup_retention_days,omitempty"`
	// RecordIPEnabled is the single switch for writing client IP addresses into
	// usage and error logs. Users cannot override it; their own setting field is
	// retained for compatibility but no longer decides whether an IP is stored.
	RecordIPEnabled             bool  `json:"record_ip_enabled"`
	RequestContentRetentionDays int   `json:"request_content_retention_days"`
	RequestContentEnabled       bool  `json:"request_content_enabled"`
	RequestContentMaxBytes      int   `json:"request_content_max_bytes"`
	RequestContentCapacityBytes int64 `json:"request_content_capacity_bytes"`
	// TotalCapacityBytes is the rolling ceiling for every table counted by the
	// log storage summary. Zero disables the total: cleanup falls back to the
	// per-table day and request-content limits without changing them.
	TotalCapacityBytes int64 `json:"total_capacity_bytes"`
	// UsageEventRetentionDays rolls applied usage_events detail older than this
	// many days into usage_event_archive_hours. Zero keeps every detail row.
	UsageEventRetentionDays int `json:"usage_event_retention_days"`
	// UsageEventCleanupBatch bounds rows per short cleanup transaction.
	UsageEventCleanupBatch int `json:"usage_event_cleanup_batch"`
}

// DefaultLogSetting returns the shipped configuration. The startup path and the
// tests both read it, so the default is asserted once instead of being rebuilt
// by hand in several places.
func DefaultLogSetting() LogSetting {
	return LogSetting{
		UserExportEnabled:           true,
		MaxRangeDays:                365,
		RecordIPEnabled:             true,
		RequestContentRetentionDays: 3,
		OpsBackupRetentionDays:      new(int(30)),
		RequestContentEnabled:       true,
		RequestContentMaxBytes:      common.RequestContentDefaultMaxBytes,
		RequestContentCapacityBytes: DefaultRequestContentCapacityBytes,
		UsageEventCleanupBatch:      500,
	}
}

var logSetting = DefaultLogSetting()

func init() {
	config.GlobalConfig.Register("log_setting", &logSetting)
}

func GetLogSetting() *LogSetting {
	return &logSetting
}

// SetTotalCapacityBytes updates the in-memory total log capacity ceiling.
// Production writes the option through the option store; tests use this.
func SetTotalCapacityBytes(bytes int64) {
	common.OptionMapRWMutex.Lock()
	defer common.OptionMapRWMutex.Unlock()
	logSetting.TotalCapacityBytes = bytes
}

func (s *LogSetting) MaxRangeSeconds() int64 {
	return int64(max(s.MaxRangeDays, 1)) * 24 * 60 * 60
}

// LogRetentionDays snapshots the settings under the same lock as option writes.
func LogRetentionDays() (usage, content int) {
	common.OptionMapRWMutex.RLock()
	defer common.OptionMapRWMutex.RUnlock()
	return logSetting.RetentionDays, logSetting.RequestContentRetentionDays
}

// AuditRetentionDays snapshots the audit-chain retention setting under the same
// lock as option writes. Zero keeps every audit row.
func AuditRetentionDays() int {
	common.OptionMapRWMutex.RLock()
	defer common.OptionMapRWMutex.RUnlock()
	return logSetting.AuditRetentionDays
}

// OpsBackupRetentionDays snapshots the ops backup archive retention. A missing
// setting uses the shipped default; an explicit 0 keeps archives until an
// operator deletes them. Out-of-range stored values fall back to the default
// instead of deleting archives unexpectedly.
func OpsBackupRetentionDays() int {
	common.OptionMapRWMutex.RLock()
	defer common.OptionMapRWMutex.RUnlock()
	if logSetting.OpsBackupRetentionDays == nil {
		return 30
	}
	days := *logSetting.OpsBackupRetentionDays
	if days < 0 || days > logMaxBackupRetentionDays {
		return 30
	}
	return days
}

const logMaxBackupRetentionDays = 3650

// RecordIPEnabled reports whether client IPs may be stored in usage and error
// logs. The default is on, including for users who previously stored an off
// preference: the personal flag never overrides this site-wide decision.
func RecordIPEnabled() bool {
	common.OptionMapRWMutex.RLock()
	defer common.OptionMapRWMutex.RUnlock()
	return logSetting.RecordIPEnabled
}

// LogRequestContentCapacityBytes snapshots the rolling capacity ceiling. Zero
// disables capacity eviction without changing capture or day retention.
func LogRequestContentCapacityBytes() int64 {
	common.OptionMapRWMutex.RLock()
	defer common.OptionMapRWMutex.RUnlock()
	return logSetting.RequestContentCapacityBytes
}

// LogTotalCapacityBytes snapshots the all-log storage ceiling. Zero disables
// capacity eviction for the combined log tables.
func LogTotalCapacityBytes() int64 {
	common.OptionMapRWMutex.RLock()
	defer common.OptionMapRWMutex.RUnlock()
	return logSetting.TotalCapacityBytes
}

// UsageEventRetention snapshots the usage-event detail window and per-batch
// row limit under the same lock as option writes. Days of zero keeps every raw
// fact; the batch is clamped to a small bound so one transaction never holds a
// long table lock.
func UsageEventRetention() (days, batch int) {
	common.OptionMapRWMutex.RLock()
	defer common.OptionMapRWMutex.RUnlock()
	batch = logSetting.UsageEventCleanupBatch
	if batch <= 0 || batch > 2000 {
		batch = 500
	}
	return logSetting.UsageEventRetentionDays, batch
}

// SetUsageEventRetentionDays updates the in-memory setting. Tests use it;
// production writes the option through the option store, which fills the same
// struct through config.GlobalConfig.
func SetUsageEventRetentionDays(days int) {
	common.OptionMapRWMutex.Lock()
	defer common.OptionMapRWMutex.Unlock()
	logSetting.UsageEventRetentionDays = days
}

func ValidateLogStorageOption(key, value string) error {
	switch key {
	case LogRetentionDaysOptionKey, RequestContentRetentionDaysOptionKey, AuditRetentionDaysOptionKey:
		days, err := strconv.Atoi(value)
		if err != nil || days < 0 || days > MaxLogRetentionDays {
			return common.NewMessage("Retention must be a whole number of days between 0 and 36500")
		}
	case OpsBackupRetentionDaysOptionKey:
		days, err := strconv.Atoi(strings.TrimSpace(value))
		if err != nil || days < 0 || days > logMaxBackupRetentionDays {
			return common.NewMessage("Retention must be a whole number of days between 0 and 3650")
		}
	case RequestContentEnabledOptionKey:
		if value != "true" && value != "false" {
			return common.NewMessage("Invalid parameters")
		}
	case UsageEventRetentionDaysOptionKey:
		days, err := strconv.Atoi(value)
		if err != nil || days < 0 || days > MaxLogRetentionDays {
			return common.NewMessage("Usage event retention must be a whole number of days between 0 and 36500")
		}
	case UsageEventCleanupBatchOptionKey:
		batch, err := strconv.Atoi(value)
		if err != nil || batch < 1 || batch > 2000 {
			return common.NewMessage("Usage event cleanup batch must be a whole number between 1 and 2000")
		}
	case RecordIPLogOptionKey:
		if value != "true" && value != "false" {
			return common.NewMessage("Invalid parameters")
		}
	case RequestContentCapacityBytesOptionKey:
		bytes, err := strconv.ParseInt(value, 10, 64)
		if err != nil || bytes < 0 || bytes > MaxRequestContentCapacityBytes {
			return common.NewMessage("Request content capacity must be a whole number of bytes between 0 and 9007199254740991")
		}
	case TotalCapacityBytesOptionKey:
		bytes, err := strconv.ParseInt(value, 10, 64)
		if err != nil || bytes < 0 || bytes > MaxRequestContentCapacityBytes {
			return common.NewMessage("Total log capacity must be a whole number of bytes between 0 and 9007199254740991")
		}
	case RequestContentMaxBytesOptionKey:
		bytes, err := strconv.Atoi(value)
		if err != nil || bytes < common.RequestContentMinMaxBytes || bytes > common.RequestContentMaxMaxBytes {
			return common.NewMessage("Request content limit must be between 256 and 134217728 bytes")
		}
	}
	return nil
}

func ValidateLogMaxRangeDays(value string) error {
	days, err := strconv.Atoi(value)
	if err != nil || days < 1 {
		return common.NewMessage("The longest log time range must be at least 1 day")
	}
	return nil
}
