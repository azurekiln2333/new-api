package model

import (
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"unicode"
	"unicode/utf8"

	"github.com/MoeForge/moego/regexp"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// UpstreamErrorCategory names the seven existing safe outbound projections.
// It does not participate in upstream retry, health or billing classification.
type UpstreamErrorCategory string

const (
	UpstreamErrorGeneric          UpstreamErrorCategory = "upstream_error"
	UpstreamErrorRejected         UpstreamErrorCategory = "upstream_rejected"
	UpstreamErrorQuotaExhausted   UpstreamErrorCategory = "upstream_quota_exhausted"
	UpstreamErrorRateLimit        UpstreamErrorCategory = "upstream_rate_limit"
	UpstreamErrorConcurrency      UpstreamErrorCategory = "upstream_concurrency"
	UpstreamErrorUnavailable      UpstreamErrorCategory = "upstream_unavailable"
	UpstreamErrorFirstByteTimeout UpstreamErrorCategory = "upstream_first_byte_timeout"

	UpstreamErrorMessagesOption = "UpstreamErrorMessages"
)

var upstreamErrorMessageDefinitions = [...]struct {
	category   UpstreamErrorCategory
	messageKey string
}{
	{UpstreamErrorGeneric, i18n.MsgRelayUpstreamError},
	{UpstreamErrorRejected, i18n.MsgRelayUpstreamRejected},
	{UpstreamErrorQuotaExhausted, i18n.MsgRelayUpstreamQuotaRestriction},
	{UpstreamErrorRateLimit, i18n.MsgRelayUpstreamRateLimit},
	{UpstreamErrorConcurrency, i18n.MsgRelayUpstreamUnavailable},
	{UpstreamErrorUnavailable, i18n.MsgRelayUpstreamUnavailable},
	{UpstreamErrorFirstByteTimeout, i18n.MsgRelayUpstreamFirstByteTimeout},
}

type UpstreamErrorMessageDescriptor struct {
	Category         UpstreamErrorCategory `json:"category"`
	DefaultMessage   string                `json:"default_message"`
	EffectiveMessage string                `json:"effective_message"`
	Overridden       bool                  `json:"overridden"`
}

// RequestPolicySnapshot is the validated read model behind the request policy
// settings API. It is rebuilt from the option map on every option write, so
// the runtime globals updated by the same write never disagree with it.
type RequestPolicySnapshot struct {
	Affinity                        operation_setting.ChannelAffinitySetting
	RetryTimes                      int
	UpstreamFirstByteTimeoutSeconds int
	RetryCodes                      []operation_setting.StatusCodeRange
	DisableCodes                    []operation_setting.StatusCodeRange
	DisableKeywords                 []string
	AutoDisable                     bool
	UpstreamErrorMessages           map[UpstreamErrorCategory]string
	Options                         map[string]string
}

// UpstreamErrorMessage resolves an override or the reader's translated default.
// Unknown categories never provide an escape hatch for untrusted upstream text.
func (snapshot *RequestPolicySnapshot) UpstreamErrorMessage(category UpstreamErrorCategory, language string) string {
	for _, definition := range upstreamErrorMessageDefinitions {
		if definition.category != category {
			continue
		}
		if snapshot != nil {
			if message := snapshot.UpstreamErrorMessages[category]; message != "" {
				return message
			}
		}
		return i18n.Translate(language, definition.messageKey)
	}
	return i18n.Translate(language, i18n.MsgRelayUpstreamError)
}

func (snapshot *RequestPolicySnapshot) UpstreamErrorMessageDescriptors(language string) []UpstreamErrorMessageDescriptor {
	descriptors := make([]UpstreamErrorMessageDescriptor, 0, len(upstreamErrorMessageDefinitions))
	for _, definition := range upstreamErrorMessageDefinitions {
		defaultMessage := i18n.Translate(language, definition.messageKey)
		message := ""
		if snapshot != nil {
			message = snapshot.UpstreamErrorMessages[definition.category]
		}
		overridden := message != ""
		if !overridden {
			message = defaultMessage
		}
		descriptors = append(descriptors, UpstreamErrorMessageDescriptor{
			Category:         definition.category,
			DefaultMessage:   defaultMessage,
			EffectiveMessage: message,
			Overridden:       overridden,
		})
	}
	return descriptors
}

func parseUpstreamErrorMessages(value string) (map[UpstreamErrorCategory]string, error) {
	if len(value) > 32*1024 || !utf8.ValidString(value) {
		return nil, common.NewMessage("Invalid parameters")
	}
	if strings.TrimSpace(value) == "" {
		value = "{}"
	}
	var fields map[UpstreamErrorCategory]json.RawMessage
	if err := common.UnmarshalJsonStr(value, &fields); err != nil || fields == nil {
		return nil, common.NewMessage("Invalid parameters")
	}
	overrides := make(map[UpstreamErrorCategory]string, len(fields))
	for category, raw := range fields {
		known := false
		for _, definition := range upstreamErrorMessageDefinitions {
			if definition.category == category {
				known = true
				break
			}
		}
		if !known {
			return nil, common.NewMessage("Invalid parameters")
		}
		var message *string
		if err := common.Unmarshal(raw, &message); err != nil || message == nil {
			return nil, common.NewMessage("Invalid parameters")
		}
		if !utf8.ValidString(*message) || utf8.RuneCountInString(*message) > 1024 {
			return nil, common.NewMessage("Invalid parameters")
		}
		for _, character := range *message {
			if unicode.IsControl(character) || unicode.In(character, unicode.Cf) {
				return nil, common.NewMessage("Invalid parameters")
			}
		}
		if *message != "" {
			overrides[category] = *message
		}
	}
	encoded, err := common.Marshal(overrides)
	if err != nil || len(encoded) > 32*1024 {
		return nil, common.NewMessage("Invalid parameters")
	}
	return overrides, nil
}

// NormalizeUpstreamErrorMessages keeps populated default controls from pinning
// the UI language. Startup parsing stays translation-free because options load
// before the i18n bundle is initialized.
func NormalizeUpstreamErrorMessages(value, language string) (string, error) {
	overrides, err := parseUpstreamErrorMessages(value)
	if err != nil {
		return "", err
	}
	for _, definition := range upstreamErrorMessageDefinitions {
		message, exists := overrides[definition.category]
		if exists && message == i18n.Translate(language, definition.messageKey) {
			delete(overrides, definition.category)
		}
	}
	encoded, err := common.Marshal(overrides)
	return string(encoded), err
}

var requestPolicySnapshot atomic.Pointer[RequestPolicySnapshot]
var requestPolicyOptionMutex sync.Mutex
var requestPolicyDefaults = requestPolicyDefaultOptions()

const requestPolicyRetryDefaultsMigrationKey = "internal.request_policy.retry_timeouts_v1"

// migrateRequestPolicyRetryDefaults upgrades only the old built-in range, once.
// Claiming the marker and changing the value share a transaction, so an error
// cannot leave a completed marker with the old configuration still installed.
func migrateRequestPolicyRetryDefaults(db *gorm.DB) error {
	return db.Transaction(func(tx *gorm.DB) error {
		marker := Option{Key: requestPolicyRetryDefaultsMigrationKey, Value: "0"}
		result := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&marker)
		if result.Error != nil {
			return result.Error
		}
		if err := lockForUpdate(tx).Where(&Option{Key: marker.Key}).First(&marker).Error; err != nil {
			return err
		}
		if marker.Value == "1" {
			return nil
		}
		if err := tx.Model(&Option{}).Where(map[string]any{
			"key":   "AutomaticRetryStatusCodes",
			"value": "100-199,300-399,401-407,409-499,500-503,505-523,525-599",
		}).Update("value", "100-199,300-399,401-407,409-499,500-599").Error; err != nil {
			return err
		}
		return tx.Model(&marker).Update("value", "1").Error
	})
}

func requestPolicyDefaultOptions() map[string]string {
	defaults := make(map[string]string)
	for prefix, value := range map[string]any{
		"channel_affinity_setting.": operation_setting.GetChannelAffinitySetting(),
		"monitor_setting.":          operation_setting.GetMonitorSetting(),
	} {
		fields, err := config.ConfigToMap(value)
		if err != nil {
			panic(err)
		}
		for field, value := range fields {
			defaults[prefix+field] = value
		}
	}
	defaults[UpstreamErrorMessagesOption] = "{}"
	defaults["RetryTimes"] = strconv.Itoa(common.RetryTimes)
	defaults["UpstreamFirstByteTimeoutSeconds"] = "0"
	defaults["AutomaticRetryStatusCodes"] = operation_setting.AutomaticRetryStatusCodesToString()
	defaults["AutomaticDisableStatusCodes"] = operation_setting.AutomaticDisableStatusCodesToString()
	defaults["AutomaticDisableKeywords"] = operation_setting.AutomaticDisableKeywordsToString()
	defaults["AutomaticDisableChannelEnabled"] = strconv.FormatBool(common.AutomaticDisableChannelEnabled)
	defaults["AutomaticEnableChannelEnabled"] = strconv.FormatBool(common.AutomaticEnableChannelEnabled)
	defaults["ChannelDisableThreshold"] = strconv.FormatFloat(common.ChannelDisableThreshold, 'f', -1, 64)
	return defaults
}

func IsRequestPolicyOption(key string) bool {
	if strings.HasPrefix(key, "channel_affinity_setting.") {
		return true
	}
	switch key {
	case "AutomaticEnableChannelEnabled", "ChannelDisableThreshold", "monitor_setting.auto_test_channel_enabled", "monitor_setting.auto_test_channel_minutes", "monitor_setting.channel_test_concurrency", "monitor_setting.channel_test_mode", "RetryTimes", "AutomaticRetryStatusCodes", "AutomaticDisableChannelEnabled", "AutomaticDisableStatusCodes", "AutomaticDisableKeywords":
		return true
	case "UpstreamFirstByteTimeoutSeconds", UpstreamErrorMessagesOption:
		return true
	}
	return false
}

func CurrentRequestPolicy() *RequestPolicySnapshot {
	if snapshot := requestPolicySnapshot.Load(); snapshot != nil {
		return snapshot
	}
	// Startup and test fixtures may not have loaded options yet.
	snapshot, err := BuildRequestPolicy(nil)
	if err != nil {
		return &RequestPolicySnapshot{Options: map[string]string{}}
	}
	return snapshot
}

func BuildRequestPolicy(options map[string]string) (*RequestPolicySnapshot, error) {
	defaults := requestPolicyDefaults

	raw := make(map[string]string)
	for key, value := range defaults {
		if IsRequestPolicyOption(key) {
			raw[key] = value
		}
	}
	maps.Copy(raw, options)
	snapshot := &RequestPolicySnapshot{Options: raw}
	messages, err := parseUpstreamErrorMessages(raw[UpstreamErrorMessagesOption])
	if err != nil {
		return nil, err
	}
	snapshot.UpstreamErrorMessages = messages
	messageJSON, err := common.Marshal(messages)
	if err != nil {
		return nil, err
	}
	raw[UpstreamErrorMessagesOption] = string(messageJSON)
	affinityFields := map[string]string{}
	for key, value := range raw {
		if field, ok := strings.CutPrefix(key, "channel_affinity_setting."); ok {
			switch field {
			case "enabled", "session_mode", "retry_avoid_failed_channels", "failure_threshold", "switch_on_success", "keep_on_channel_disabled", "max_entries", "default_ttl_seconds", "rules":
			default:
				return nil, fmt.Errorf("unknown affinity option: %s", key)
			}
			affinityFields[field] = value
		}
	}
	threshold, err := strconv.Atoi(raw["channel_affinity_setting.failure_threshold"])
	if err != nil {
		return nil, common.NewMessage("invalid affinity failure threshold")
	}
	if threshold < 0 || threshold > 1_000_000 {
		return nil, common.NewMessage("affinity failure threshold must be an integer between 0 and 1000000")
	}
	if value := raw["channel_affinity_setting.retry_avoid_failed_channels"]; value != "true" && value != "false" {
		return nil, common.NewMessage("invalid failed-channel retry switch")
	}
	// Decode through JSON so malformed scalar/array values cannot be silently ignored.
	affinityJSON := map[string]json.RawMessage{}
	for key, value := range affinityFields {
		if key == "session_mode" {
			encoded, _ := common.Marshal(value)
			affinityJSON[key] = encoded
		} else {
			affinityJSON[key] = json.RawMessage(value)
		}
	}
	encoded, err := common.Marshal(affinityJSON)
	if err != nil {
		return nil, err
	}
	if err := common.Unmarshal(encoded, &snapshot.Affinity); err != nil {
		return nil, err
	}
	snapshot.RetryTimes, err = strconv.Atoi(raw["RetryTimes"])
	if err != nil || snapshot.RetryTimes < 0 || snapshot.RetryTimes == math.MaxInt {
		return nil, fmt.Errorf("retry times must be a non-negative integer with room for the initial attempt")
	}
	snapshot.UpstreamFirstByteTimeoutSeconds, err = strconv.Atoi(raw["UpstreamFirstByteTimeoutSeconds"])
	if err != nil || snapshot.UpstreamFirstByteTimeoutSeconds < 0 || snapshot.UpstreamFirstByteTimeoutSeconds > dto.MaxUpstreamFirstByteTimeoutSeconds {
		return nil, common.NewMessage("Upstream first-byte timeout must be an integer between 0 and 86400")
	}
	snapshot.AutoDisable, err = strconv.ParseBool(raw["AutomaticDisableChannelEnabled"])
	if err != nil {
		return nil, err
	}
	snapshot.RetryCodes, err = operation_setting.ParseHTTPStatusCodeRanges(raw["AutomaticRetryStatusCodes"])
	if err != nil {
		return nil, err
	}
	snapshot.DisableCodes, err = operation_setting.ParseHTTPStatusCodeRanges(raw["AutomaticDisableStatusCodes"])
	if err != nil {
		return nil, err
	}
	snapshot.DisableKeywords = strings.Split(raw["AutomaticDisableKeywords"], "\n")
	for _, key := range []string{"AutomaticEnableChannelEnabled", "monitor_setting.auto_test_channel_enabled"} {
		if _, err := strconv.ParseBool(raw[key]); err != nil {
			return nil, fmt.Errorf("invalid boolean: %s", key)
		}
	}
	if err := operation_setting.ValidateChannelTestConcurrency(raw["monitor_setting.channel_test_concurrency"]); err != nil {
		return nil, err
	}
	for _, key := range []string{"ChannelDisableThreshold", "monitor_setting.auto_test_channel_minutes"} {
		if raw[key] == "" && key == "ChannelDisableThreshold" {
			continue
		}
		value, err := strconv.ParseFloat(raw[key], 64)
		if err != nil || value < 0 || math.IsNaN(value) || math.IsInf(value, 0) {
			return nil, fmt.Errorf("invalid numeric value: %s", key)
		}
	}
	switch raw["monitor_setting.channel_test_mode"] {
	case "scheduled_all", "auto_ban_only", "passive_recovery":
	default:
		return nil, fmt.Errorf("invalid channel test mode")
	}

	if snapshot.Affinity.MaxEntries < 0 || snapshot.Affinity.DefaultTTLSeconds < 0 {
		return nil, fmt.Errorf("invalid affinity cache limits")
	}
	switch snapshot.Affinity.SessionMode {
	case "", "off", "prefer", "strict":
	default:
		return nil, fmt.Errorf("invalid global session mode")
	}
	for _, rule := range snapshot.Affinity.Rules {
		switch rule.SessionMode {
		case "", "inherit", "off", "prefer", "strict":
		default:
			return nil, fmt.Errorf("invalid session mode for rule %q", rule.Name)
		}
		patterns := append(append([]string{}, rule.ModelRegex...), rule.PathRegex...)
		if rule.ValueRegex != "" {
			patterns = append(patterns, rule.ValueRegex)
		}
		for _, pattern := range patterns {
			if _, err := regexp.Compile(pattern); err != nil {
				return nil, fmt.Errorf("rule %q: %w", rule.Name, err)
			}
		}
		if rule.TTLSeconds < 0 {
			return nil, fmt.Errorf("negative affinity TTL")
		}
	}
	return snapshot, nil
}

func refreshRequestPolicySnapshot() error {
	common.OptionMapRWMutex.RLock()
	options := make(map[string]string)
	for key, value := range common.OptionMap {
		if IsRequestPolicyOption(key) {
			options[key] = value
		}
	}
	common.OptionMapRWMutex.RUnlock()
	snapshot, err := BuildRequestPolicy(options)
	if err == nil {
		requestPolicySnapshot.Store(snapshot)
	}
	return err
}

// UpdateRequestPolicyOptions validates the entire resulting policy before any
// write. Unknown JSON rule fields stay in the original option string.
func UpdateRequestPolicyOptions(values map[string]string, languages ...string) error {
	requestPolicyOptionMutex.Lock()
	defer requestPolicyOptionMutex.Unlock()
	values = maps.Clone(values)
	if value, exists := values[UpstreamErrorMessagesOption]; exists {
		language := ""
		if len(languages) > 0 {
			language = languages[0]
		}
		normalized, err := NormalizeUpstreamErrorMessages(value, language)
		if err != nil {
			return err
		}
		values[UpstreamErrorMessagesOption] = normalized
	}
	options := maps.Clone(CurrentRequestPolicy().Options)
	for key, value := range values {
		if !IsRequestPolicyOption(key) {
			return fmt.Errorf("not a request policy option: %s", key)
		}
		options[key] = value
	}
	snapshot, err := BuildRequestPolicy(options)
	if err != nil {
		return err
	}
	if err := DB.Transaction(func(tx *gorm.DB) error {
		for key, value := range values {
			option := Option{Key: key}
			if err := tx.FirstOrCreate(&option, Option{Key: key}).Error; err != nil {
				return err
			}
			if err := tx.Model(&option).Update("value", value).Error; err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return err
	}
	BumpSyncTopic(SyncTopicOptions)
	for key, value := range values {
		if err := updateOptionMap(key, value); err != nil {
			return err
		}
	}
	requestPolicySnapshot.Store(snapshot)
	return nil
}
