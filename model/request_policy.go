package model

import (
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"slices"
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

// UpstreamErrorMessagesOption stores per-category overrides; the custom rules
// below store administrator-defined matching. Neither forwards upstream text.
const UpstreamErrorCustomRulesOption = "UpstreamErrorCustomRules"

const (
	RelayApiEnabledOption          = "RelayApiEnabled"
	RelayApiDisabledMessageOption  = "RelayApiDisabledMessage"
	DefaultRelayApiDisabledMessage = "API service is temporarily unavailable for maintenance"
	maxUpstreamErrorCustomRules    = 50
)

// UpstreamErrorCustomRule matches a structured upstream error and chooses the
// safe response shown to the client. It never overrides retry/health unless
// skip_retry or skip_auto_disable is set.
type UpstreamErrorCustomRule struct {
	ID               string `json:"id"`
	Name             string `json:"name"`
	Enabled          bool   `json:"enabled"`
	MatchStatusCodes string `json:"match_status_codes"`
	MatchType        string `json:"match_type"`
	MatchPattern     string `json:"match_pattern"`
	ChannelIDs       []int  `json:"channel_ids,omitempty"`
	ResponseStatus   int    `json:"response_status"`
	ResponseCode     string `json:"response_code"`
	ResponseMessage  string `json:"response_message"`
	SkipRetry        bool   `json:"skip_retry"`
	SkipAutoDisable  bool   `json:"skip_auto_disable"`

	expression   *regexp.Regexp
	statusCodes  map[int]struct{}
	channelIDSet map[int]struct{}
}

func (rule *UpstreamErrorCustomRule) matchesChannel(channelID int) bool {
	if rule == nil {
		return false
	}
	if len(rule.channelIDSet) == 0 {
		return true
	}
	if channelID <= 0 {
		return false
	}
	_, ok := rule.channelIDSet[channelID]
	return ok
}

// MatchUpstreamErrorCustomRules returns the first enabled rule (in configured
// order) whose status and text match. It ignores whether the status was a real
// HTTP response so SSE/WS events and HTTP errors classify identically.
func (snapshot *RequestPolicySnapshot) MatchUpstreamErrorCustomRules(status int, code, errorType, message string, channelID int) *UpstreamErrorCustomRule {
	if snapshot == nil || len(snapshot.UpstreamErrorCustomRules) == 0 {
		return nil
	}
	texts := []string{message, code, errorType}
	for index := range snapshot.UpstreamErrorCustomRules {
		rule := &snapshot.UpstreamErrorCustomRules[index]
		if !rule.Enabled || !rule.matchesChannel(channelID) {
			continue
		}
		if len(rule.statusCodes) > 0 {
			if _, ok := rule.statusCodes[status]; !ok {
				continue
			}
		}
		matched := false
		if rule.expression != nil {
			for _, text := range texts {
				if text != "" && rule.expression.MatchString(text) {
					matched = true
					break
				}
			}
		} else {
			pattern := strings.ToLower(rule.MatchPattern)
			for _, text := range texts {
				if text != "" && strings.Contains(strings.ToLower(text), pattern) {
					matched = true
					break
				}
			}
		}
		if matched {
			return rule
		}
	}
	return nil
}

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
	UpstreamErrorCustomRules        []UpstreamErrorCustomRule
	RelayApiEnabled                 bool
	RelayApiDisabledMessage         string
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

// parseUpstreamErrorCustomRules validates every rule and compiles its matcher
// once per snapshot. Unknown JSON fields, oversized values and unsafe patterns
// reject the entire option so a bad save never reaches the runtime snapshot.
func parseUpstreamErrorCustomRules(value string) ([]UpstreamErrorCustomRule, error) {
	invalid := common.NewMessage("Invalid parameters")
	if len(value) > 128*1024 || !utf8.ValidString(value) {
		return nil, invalid
	}
	if strings.TrimSpace(value) == "" {
		value = "[]"
	}
	var rawRules []map[string]json.RawMessage
	if err := common.UnmarshalJsonStr(value, &rawRules); err != nil {
		return nil, invalid
	}
	if len(rawRules) > maxUpstreamErrorCustomRules {
		return nil, invalid
	}
	rules := make([]UpstreamErrorCustomRule, 0, len(rawRules))
	seenIDs := make(map[string]struct{}, len(rawRules))
	for _, raw := range rawRules {
		if raw == nil {
			return nil, invalid
		}
		rule, err := parseUpstreamErrorCustomRule(raw)
		if err != nil {
			return nil, err
		}
		if _, duplicate := seenIDs[rule.ID]; duplicate {
			return nil, invalid
		}
		seenIDs[rule.ID] = struct{}{}
		rules = append(rules, rule)
	}
	encoded, err := common.Marshal(rules)
	if err != nil || len(encoded) > 128*1024 {
		return nil, invalid
	}
	return rules, nil
}

func parseUpstreamErrorCustomRule(raw map[string]json.RawMessage) (UpstreamErrorCustomRule, error) {
	invalid := common.NewMessage("Invalid parameters")
	rule := UpstreamErrorCustomRule{Enabled: true}
	for key := range raw {
		switch key {
		case "id", "name", "enabled", "match_status_codes", "match_type", "match_pattern", "channel_ids", "response_status", "response_code", "response_message", "skip_retry", "skip_auto_disable":
		default:
			return rule, invalid
		}
	}
	decode := func(key string, target any) error {
		value, exists := raw[key]
		if !exists {
			return nil
		}
		if err := common.Unmarshal(value, target); err != nil {
			return invalid
		}
		return nil
	}
	for _, field := range []struct {
		key    string
		target any
	}{
		{"id", &rule.ID}, {"name", &rule.Name}, {"enabled", &rule.Enabled},
		{"match_type", &rule.MatchType}, {"match_pattern", &rule.MatchPattern},
		{"response_status", &rule.ResponseStatus}, {"response_code", &rule.ResponseCode},
		{"response_message", &rule.ResponseMessage}, {"skip_retry", &rule.SkipRetry},
		{"skip_auto_disable", &rule.SkipAutoDisable},
	} {
		if err := decode(field.key, field.target); err != nil {
			return rule, err
		}
	}
	if !validCustomRuleIdentifier(rule.ID) {
		return rule, invalid
	}
	if strings.TrimSpace(rule.Name) == "" || len(rule.Name) > 128 || !validCustomRuleText(rule.Name) {
		return rule, invalid
	}
	switch rule.MatchType {
	case "", "contains":
		rule.MatchType = "contains"
	case "regex":
	default:
		return rule, invalid
	}
	if strings.TrimSpace(rule.MatchPattern) == "" || len(rule.MatchPattern) > 512 || !utf8.ValidString(rule.MatchPattern) {
		return rule, invalid
	}
	for _, character := range rule.MatchPattern {
		if unicode.IsControl(character) {
			return rule, invalid
		}
	}
	if rule.MatchType == "regex" {
		if !safeRegexPattern(rule.MatchPattern) {
			return rule, invalid
		}
		expression, err := regexp.Compile(rule.MatchPattern)
		if err != nil {
			return rule, invalid
		}
		rule.expression = expression
	}
	if strings.TrimSpace(rule.ResponseCode) == "" {
		rule.ResponseCode = "upstream_custom_error"
	}
	if !validCustomRuleIdentifier(rule.ResponseCode) {
		return rule, invalid
	}
	if strings.TrimSpace(rule.ResponseMessage) == "" || utf8.RuneCountInString(rule.ResponseMessage) > 1024 || !validCustomRuleText(rule.ResponseMessage) {
		return rule, invalid
	}
	if rule.ResponseStatus != 0 && (rule.ResponseStatus < 400 || rule.ResponseStatus > 599) {
		return rule, invalid
	}
	if value, exists := raw["match_status_codes"]; exists {
		codes, err := parseCustomRuleStatusCodes(value)
		if err != nil {
			return rule, err
		}
		if len(codes) > 0 {
			rule.MatchStatusCodes = formatCustomRuleStatusCodes(codes)
			rule.statusCodes = codes
		}
	}
	if value, exists := raw["channel_ids"]; exists && string(value) != "null" {
		var ids []int
		if err := common.Unmarshal(value, &ids); err != nil || len(ids) > 500 {
			return rule, invalid
		}
		rule.channelIDSet = make(map[int]struct{}, len(ids))
		for _, id := range ids {
			if id <= 0 {
				return rule, invalid
			}
			if _, exists := rule.channelIDSet[id]; !exists {
				rule.channelIDSet[id] = struct{}{}
				rule.ChannelIDs = append(rule.ChannelIDs, id)
			}
		}
	}
	return rule, nil
}

func validCustomRuleIdentifier(value string) bool {
	if len(value) == 0 || len(value) > 64 {
		return false
	}
	for _, character := range value {
		if character >= 'a' && character <= 'z' || character >= '0' && character <= '9' || character == '_' || character == ':' || character == '-' {
			continue
		}
		return false
	}
	return true
}

func validCustomRuleText(value string) bool {
	if !utf8.ValidString(value) {
		return false
	}
	for _, character := range value {
		if unicode.IsControl(character) || unicode.In(character, unicode.Cf) {
			return false
		}
	}
	return true
}

// safeRegexPattern rejects backreferences and nested quantifiers (a group that
// already repeats being repeated again), the classic catastrophic-backtracking
// constructs. The project regexp engine is linear for ordinary patterns; this
// lexical guard refuses stacked repetition regardless.
func safeRegexPattern(pattern string) bool {
	if strings.Count(pattern, "(") > 64 {
		return false
	}
	inClass := false
	groupHasQuantifier := []bool{false}
	previousQuantified := false
	previousLazy := false
	closedGroupHasQuantifier := false
	for index := 0; index < len(pattern); index++ {
		character := pattern[index]
		if character == '\\' {
			if index+1 < len(pattern) && strings.ContainsRune("123456789", rune(pattern[index+1])) {
				return false
			}
			index++
			previousQuantified = false
			previousLazy = false
			closedGroupHasQuantifier = false
			continue
		}
		if inClass {
			if character == ']' {
				inClass = false
			}
			continue
		}
		switch character {
		case '[':
			inClass = true
			previousQuantified = false
			previousLazy = false
			closedGroupHasQuantifier = false
		case '(':
			groupHasQuantifier = append(groupHasQuantifier, false)
			previousQuantified = false
			previousLazy = false
			closedGroupHasQuantifier = false
			if index+1 < len(pattern) && pattern[index+1] == '?' {
				index++
				for index+1 < len(pattern) {
					next := pattern[index+1]
					if next == ':' || next == '>' {
						index++
						break
					}
					if next == ')' {
						break
					}
					index++
				}
			}
		case ')':
			nested := false
			if len(groupHasQuantifier) > 1 {
				nested = groupHasQuantifier[len(groupHasQuantifier)-1]
				groupHasQuantifier = groupHasQuantifier[:len(groupHasQuantifier)-1]
				if nested {
					groupHasQuantifier[len(groupHasQuantifier)-1] = true
				}
			}
			previousQuantified = false
			previousLazy = false
			closedGroupHasQuantifier = nested
		case '*', '+', '?':
			if character == '?' && previousQuantified && !previousLazy {
				previousLazy = true
				continue
			}
			if previousQuantified || closedGroupHasQuantifier {
				return false
			}
			groupHasQuantifier[len(groupHasQuantifier)-1] = true
			previousQuantified = true
			previousLazy = false
			closedGroupHasQuantifier = false
		case '{':
			if !validRegexRepeatPattern(pattern, index) || previousQuantified || closedGroupHasQuantifier {
				return false
			}
			if closeOffset := strings.IndexByte(pattern[index:], '}'); closeOffset > 0 {
				index += closeOffset
			}
			groupHasQuantifier[len(groupHasQuantifier)-1] = true
			previousQuantified = true
			previousLazy = false
			closedGroupHasQuantifier = false
		default:
			previousQuantified = false
			previousLazy = false
			closedGroupHasQuantifier = false
		}
	}
	return true
}

func validRegexRepeatPattern(pattern string, start int) bool {
	for index := start + 1; index < len(pattern); index++ {
		character := pattern[index]
		if character == '}' {
			return index > start+1
		}
		if (character >= '0' && character <= '9') || character == ',' {
			continue
		}
		return false
	}
	return false
}

func parseCustomRuleStatusCodes(value json.RawMessage) (map[int]struct{}, error) {
	invalid := common.NewMessage("Invalid parameters")
	var text string
	if err := common.Unmarshal(value, &text); err != nil {
		var list []int
		if err := common.Unmarshal(value, &list); err != nil {
			return nil, invalid
		}
		parts := make([]string, 0, len(list))
		for _, code := range list {
			parts = append(parts, strconv.Itoa(code))
		}
		text = strings.Join(parts, ",")
	}
	if strings.TrimSpace(text) == "" {
		return nil, nil
	}
	codes := make(map[int]struct{})
	for part := range strings.SplitSeq(text, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			return nil, invalid
		}
		lowText, highText, hasRange := strings.Cut(part, "-")
		low, err := strconv.Atoi(strings.TrimSpace(lowText))
		if err != nil || low < 100 || low > 599 {
			return nil, invalid
		}
		high := low
		if hasRange {
			high, err = strconv.Atoi(strings.TrimSpace(highText))
			if err != nil || high < low || high > 599 {
				return nil, invalid
			}
		}
		for code := low; code <= high; code++ {
			codes[code] = struct{}{}
		}
	}
	if len(codes) == 0 {
		return nil, invalid
	}
	return codes, nil
}

func formatCustomRuleStatusCodes(codes map[int]struct{}) string {
	ordered := make([]int, 0, len(codes))
	for code := range codes {
		ordered = append(ordered, code)
	}
	slices.Sort(ordered)
	parts := make([]string, 0, len(ordered))
	for index := 0; index < len(ordered); {
		start := ordered[index]
		end := start
		for index+1 < len(ordered) && ordered[index+1] == end+1 {
			index++
			end = ordered[index]
		}
		if start == end {
			parts = append(parts, strconv.Itoa(start))
		} else {
			parts = append(parts, strconv.Itoa(start)+"-"+strconv.Itoa(end))
		}
		index++
	}
	return strings.Join(parts, ",")
}

func parseRelayApiDisabledMessage(value string) (string, error) {
	if len(value) > 8*1024 || !utf8.ValidString(value) {
		return "", common.NewMessage("Invalid parameters")
	}
	if utf8.RuneCountInString(value) > 1024 || !validCustomRuleText(value) {
		return "", common.NewMessage("Invalid parameters")
	}
	return strings.TrimSpace(value), nil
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

// ReplaceRequestPolicySnapshot swaps the live policy snapshot and returns the
// previous one so tests can restore it.
func ReplaceRequestPolicySnapshot(snapshot *RequestPolicySnapshot) *RequestPolicySnapshot {
	return requestPolicySnapshot.Swap(snapshot)
}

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
	defaults[UpstreamErrorCustomRulesOption] = "[]"
	defaults[RelayApiEnabledOption] = "true"
	defaults[RelayApiDisabledMessageOption] = ""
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
	case "UpstreamFirstByteTimeoutSeconds", UpstreamErrorMessagesOption, UpstreamErrorCustomRulesOption:
		return true
	}
	return false
}

// IsRelayApiSwitchOption reports the external API master switch options. They
// are published through the same option map and sync topic as the policy.
func IsRelayApiSwitchOption(key string) bool {
	return key == RelayApiEnabledOption || key == RelayApiDisabledMessageOption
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
		if IsRequestPolicyOption(key) || IsRelayApiSwitchOption(key) {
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
	customRules, err := parseUpstreamErrorCustomRules(raw[UpstreamErrorCustomRulesOption])
	if err != nil {
		return nil, err
	}
	snapshot.UpstreamErrorCustomRules = customRules
	customJSON, err := common.Marshal(customRules)
	if err != nil {
		return nil, err
	}
	raw[UpstreamErrorCustomRulesOption] = string(customJSON)
	relayEnabled, err := strconv.ParseBool(raw[RelayApiEnabledOption])
	if err != nil {
		return nil, fmt.Errorf("invalid boolean: %s", RelayApiEnabledOption)
	}
	snapshot.RelayApiEnabled = relayEnabled
	disabledMessage, err := parseRelayApiDisabledMessage(raw[RelayApiDisabledMessageOption])
	if err != nil {
		return nil, err
	}
	snapshot.RelayApiDisabledMessage = disabledMessage
	raw[RelayApiDisabledMessageOption] = disabledMessage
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
		if IsRequestPolicyOption(key) || IsRelayApiSwitchOption(key) {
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
		if !IsRequestPolicyOption(key) && !IsRelayApiSwitchOption(key) {
			return fmt.Errorf("not a request policy option: %s", key)
		}
		options[key] = value
	}
	snapshot, err := BuildRequestPolicy(options)
	if err != nil {
		return err
	}
	for _, normalizedKey := range []string{UpstreamErrorCustomRulesOption, RelayApiEnabledOption, RelayApiDisabledMessageOption} {
		if _, exists := values[normalizedKey]; exists {
			values[normalizedKey] = snapshot.Options[normalizedKey]
		}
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
