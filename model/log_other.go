package model

import (
	"encoding/json"
	"maps"
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/common"
)

const (
	logOtherAdminInfoKey    = "admin_info"
	logOtherRootInfoKey     = "root_info"
	logOtherAuditInfoKey    = "audit_info"
	logOtherContentPartsKey = "content_parts"
)

// legacySensitiveLogOtherKeys are historical top-level fields that must never
// be written via SetPublic and must be stripped from user-visible projections.
var legacySensitiveLogOtherKeys = []string{
	"channel_id",
	"channel_name",
	"channel_type",
	"reject_reason",
}

type logOtherVisibility int

const (
	logOtherVisibilityUser logOtherVisibility = iota
	logOtherVisibilityAdmin
	logOtherVisibilityRoot
)

// LogOther separates usage-log metadata by the audience allowed to see it.
// Its maps stay private so callers cannot accidentally place privileged fields
// in the user-visible top level.
type LogOther struct {
	public    map[string]any
	adminInfo map[string]any
	rootInfo  map[string]any
	auditInfo map[string]any
}

func NewLogOther() *LogOther {
	return &LogOther{}
}

func isReservedLogOtherKey(key string) bool {
	switch key {
	case logOtherAdminInfoKey, logOtherRootInfoKey, logOtherAuditInfoKey:
		return true
	default:
		return slices.Contains(legacySensitiveLogOtherKeys, key)
	}
}

// SetPublic records metadata that log owners may receive from self/token log APIs.
// It rejects role-scoped and legacy-sensitive keys so new writers cannot recreate
// the historical channel/reject-reason leak.
func (o *LogOther) SetPublic(key string, value any) bool {
	if o == nil || key == "" || isReservedLogOtherKey(key) {
		return false
	}
	if o.public == nil {
		o.public = make(map[string]any)
	}
	o.public[key] = value
	return true
}

func (o *LogOther) MergePublic(values map[string]any) {
	for key, value := range values {
		o.SetPublic(key, value)
	}
}

// setContent stores structured content under content_parts, which the web
// console renders in the viewer's language, and returns the English text kept
// in the content column for exports and API callers.
func (o *LogOther) setContent(parts []*common.Message) string {
	if len(parts) == 0 {
		return ""
	}
	o.SetPublic(logOtherContentPartsKey, parts)
	texts := make([]string, 0, len(parts))
	for _, part := range parts {
		texts = append(texts, part.Error())
	}
	return strings.Join(texts, ", ")
}

func (o *LogOther) SetAdmin(key string, value any) bool {
	if o == nil || key == "" {
		return false
	}
	if o.adminInfo == nil {
		o.adminInfo = make(map[string]any)
	}
	o.adminInfo[key] = value
	return true
}

func (o *LogOther) MergeAdmin(values map[string]any) {
	for key, value := range values {
		o.SetAdmin(key, value)
	}
}

func (o *LogOther) SetRoot(key string, value any) bool {
	if o == nil || key == "" {
		return false
	}
	if o.rootInfo == nil {
		o.rootInfo = make(map[string]any)
	}
	o.rootInfo[key] = value
	return true
}

func (o *LogOther) MergeRoot(values map[string]any) {
	for key, value := range values {
		o.SetRoot(key, value)
	}
}

func (o *LogOther) SetAudit(key string, value any) bool {
	if o == nil || key == "" {
		return false
	}
	if o.auditInfo == nil {
		o.auditInfo = make(map[string]any)
	}
	o.auditInfo[key] = value
	return true
}

func (o *LogOther) MergeAudit(values map[string]any) {
	for key, value := range values {
		o.SetAudit(key, value)
	}
}

func copyLogOtherMap(values map[string]any) map[string]any {
	if len(values) == 0 {
		return nil
	}
	copyValues := make(map[string]any, len(values))
	maps.Copy(copyValues, values)
	return copyValues
}

func (o *LogOther) toMap() map[string]any {
	result := make(map[string]any)
	if o == nil {
		return result
	}

	maps.Copy(result, o.public)
	if adminInfo := copyLogOtherMap(o.adminInfo); len(adminInfo) > 0 {
		result[logOtherAdminInfoKey] = adminInfo
	}
	if auditInfo := copyLogOtherMap(o.auditInfo); len(auditInfo) > 0 {
		result[logOtherAuditInfoKey] = auditInfo
	}
	if rootInfo := copyLogOtherMap(o.rootInfo); len(rootInfo) > 0 {
		result[logOtherRootInfoKey] = rootInfo
	}
	return result
}

func (o *LogOther) jsonString() string {
	if o == nil {
		return ""
	}
	data, err := common.Marshal(o.toMap())
	if err != nil {
		common.SysError(common.LogText("failed to marshal log other: %s", err.Error()))
		return ""
	}
	return string(data)
}

// JSONString returns the complete stored representation, including all
// privileged scopes. API projections must use the role-specific formatter.
func (o *LogOther) JSONString() string {
	return o.jsonString()
}

// Snapshot returns a detached top-level view for tests and read-only
// inspection. Mutating it cannot add or replace fields in LogOther.
func (o *LogOther) Snapshot() map[string]any {
	if o == nil {
		return nil
	}
	return o.toMap()
}

func (o *LogOther) MarshalJSON() ([]byte, error) {
	return common.Marshal(o.toMap())
}

func normalizeLegacyRejectReason(values map[string]json.RawMessage) bool {
	rejectReason, ok := values["reject_reason"]
	if !ok {
		return false
	}

	adminInfo := make(map[string]json.RawMessage)
	if rawAdminInfo, exists := values[logOtherAdminInfoKey]; exists {
		_ = common.Unmarshal(rawAdminInfo, &adminInfo)
	}
	if adminInfo == nil {
		adminInfo = make(map[string]json.RawMessage)
	}
	if _, exists := adminInfo["reject_reason"]; !exists {
		adminInfo["reject_reason"] = rejectReason
	}
	encodedAdminInfo, err := common.Marshal(adminInfo)
	if err != nil {
		return false
	}
	values[logOtherAdminInfoKey] = encodedAdminInfo
	delete(values, "reject_reason")
	return true
}

// sanitizePublicRequestPluginFindings removes historical request-filter
// findings from the user projection. Old rows wrote matched keyword labels and
// private rule ids into public.other.request_plugins; omitting admin_info alone
// does not protect them. Other plugins retain their public fields unchanged.
func sanitizePublicRequestPluginFindings(raw json.RawMessage) (json.RawMessage, error) {
	var entries []json.RawMessage
	if err := common.Unmarshal(raw, &entries); err != nil {
		return nil, err
	}
	changed := false
	for index, entry := range entries {
		var header struct {
			Plugin string `json:"plugin"`
		}
		if err := common.Unmarshal(entry, &header); err != nil {
			return nil, err
		}
		if header.Plugin != "request-filter" {
			continue
		}
		var fields map[string]json.RawMessage
		if err := common.Unmarshal(entry, &fields); err != nil {
			return nil, err
		}
		entryChanged := false
		for _, key := range []string{"findings", "hit_action"} {
			if _, exists := fields[key]; exists {
				delete(fields, key)
				entryChanged = true
			}
		}
		if !entryChanged {
			continue
		}
		changed = true
		encoded, err := common.Marshal(fields)
		if err != nil {
			return nil, err
		}
		entries[index] = encoded
	}
	if !changed {
		return nil, nil
	}
	return common.Marshal(entries)
}

// legacyRejectReasonKey is the historical top-level reject reason. Only a row
// that mentions it can need the legacy normalization, so every other row skips
// it.
const legacyRejectReasonKey = `"reject_reason"`

// containsLegacySensitiveLogOtherKey reports whether a stored payload mentions
// one of the historical private top-level keys. A regular user's projection
// strips them, so a row carrying one is still parsed and cleaned; every other
// row keeps its stored text untouched.
func containsLegacySensitiveLogOtherKey(value string) bool {
	for _, key := range legacySensitiveLogOtherKeys {
		if strings.Contains(value, `"`+key+`"`) {
			return true
		}
	}
	return false
}

// isPlainJSONObject reports whether a stored payload is plausibly a complete
// JSON object that needs no projection: it must open with { and close with }
// after trimming, and it must not contain a \u escape, because a JSON key
// spelled with \u0061dmin_info would otherwise slip past the plain-text
// membership checks. Anything else (a malformed row, a non-object, an escaped
// key) takes the slow path and gets the historical unmatched answer.
func isPlainJSONObject(value string) bool {
	trimmed := strings.TrimSpace(value)
	if len(trimmed) < 2 || trimmed[0] != '{' || trimmed[len(trimmed)-1] != '}' {
		return false
	}
	return !strings.Contains(value, `\u`)
}

// formatLogOtherJSON applies the role projection while keeping untouched JSON
// values as RawMessage. This preserves integers larger than JavaScript's safe
// range instead of round-tripping them through float64.
//
// A row is parsed only when the projection could actually change it: an empty
// payload, a regular user's payload without a privileged scope and without
// the historical private keys, and any row that already lost what the
// projection would remove are returned as stored. A list page therefore does
// not decode and re-encode every row's metadata.
func formatLogOtherJSON(value string, visibility logOtherVisibility) string {
	if value == "" {
		return ""
	}

	switch visibility {
	case logOtherVisibilityUser:
		if !strings.Contains(value, logOtherAdminInfoKey) &&
			!strings.Contains(value, logOtherRootInfoKey) &&
			!strings.Contains(value, logOtherAuditInfoKey) &&
			!strings.Contains(value, "request_plugins") &&
			!containsLegacySensitiveLogOtherKey(value) &&
			isPlainJSONObject(value) {
			return value
		}
	default:
		if isPlainJSONObject(value) && !strings.Contains(value, legacyRejectReasonKey) {
			if visibility == logOtherVisibilityAdmin && !strings.Contains(value, logOtherRootInfoKey) {
				return value
			}
			if visibility == logOtherVisibilityRoot {
				return value
			}
		}
	}

	var values map[string]json.RawMessage
	if err := common.UnmarshalJsonStr(value, &values); err != nil {
		if visibility == logOtherVisibilityRoot {
			return value
		}
		return "{}"
	}

	changed := false
	if visibility == logOtherVisibilityUser {
		for _, key := range []string{logOtherAdminInfoKey, logOtherRootInfoKey, logOtherAuditInfoKey} {
			if _, exists := values[key]; exists {
				delete(values, key)
				changed = true
			}
		}
		for _, key := range legacySensitiveLogOtherKeys {
			if _, exists := values[key]; exists {
				delete(values, key)
				changed = true
			}
		}
		if requestPlugins, exists := values["request_plugins"]; exists {
			sanitized, err := sanitizePublicRequestPluginFindings(requestPlugins)
			if err != nil {
				delete(values, "request_plugins")
				changed = true
			} else if sanitized != nil {
				values["request_plugins"] = sanitized
				changed = true
			}
		}
	} else {
		changed = normalizeLegacyRejectReason(values)
		if visibility == logOtherVisibilityAdmin {
			if _, exists := values[logOtherRootInfoKey]; exists {
				delete(values, logOtherRootInfoKey)
				changed = true
			}
		}
	}

	if !changed {
		return value
	}
	formatted, err := common.Marshal(values)
	if err != nil {
		if visibility == logOtherVisibilityRoot {
			return value
		}
		return "{}"
	}
	return string(formatted)
}
