package model

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/common"
)

// auditSecretMask replaces every sensitive value. It is the only mask written to
// storage; callers never keep the original value.
const auditSecretMask = "***"

// auditRedactMaxDepth bounds recursive redaction of stored metadata. A value
// nested deeper cannot be proven secret-free, so it is replaced instead.
const auditRedactMaxDepth = 24

// auditSecretKeyFragments matches sensitive keys after normalization. Keys are
// lowercased and stripped of separators, so "API_KEY", "api-key", "api key" and
// "Api_Key" all reduce to the same fragment.
var auditSecretKeyFragments = []string{
	"password", "passwd", "passphrase", "pwd",
	"secret", "credential", "privatekey", "apiv3key",
	"token", "bearer", "authorization", "cookie", "sessionid", "session",
	"apikey", "accesskey", "secretkey", "customkey", "proxykey", "serviceaccount",
	"code", "otp", "totp", "captcha", "verificationcode", "recoverycode", "backupcode",
	"signature", "webhooksecret", "clientsecret", "refreshtoken",
}

// auditInlineSecretPatterns matches credentials embedded in otherwise ordinary
// strings, such as a rendered content line or a user agent.
var auditInlineSecretPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)\b(bearer|basic|digest|token|apikey|api-key)\s+[^\s,;&"'<>:=][^\s,;&"'<>]*`),
	regexp.MustCompile(`(?i)\b(sk|pk|rk|ghp|gho|xox[baprs])[-_][A-Za-z0-9._\-]{8,}`),
	regexp.MustCompile(`(?i)\b[a-z0-9_.|/\\-]*(?:password|passwd|passphrase|pwd|secret|credential|private[_.-]?key|api[_.-]?v3[_.-]?key|token|bearer|authorization|cookie|session|key|service[_.-]?account|code|otp|captcha|signature)[a-z0-9_.|/\\-]*["']?\s*[:=]\s*("(?:[^"\\]|\\.)*"|'(?:[^'\\]|\\.)*'|[^\s,;&"'<>:=]+)`),
	regexp.MustCompile(`(?i)\beyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{4,}`),
}

// normalizeAuditSecretKey reduces a metadata key to its comparable form.
func normalizeAuditSecretKey(key string) string {
	lowered := strings.ToLower(key)
	var builder strings.Builder
	builder.Grow(len(lowered))
	for _, r := range lowered {
		switch r {
		case '_', '-', '.', ' ', '\t', '\n', '\r', '/', '\\', ':', '|':
			continue
		default:
			builder.WriteRune(r)
		}
	}
	return builder.String()
}

// isAuditSecretKey reports whether a metadata key names a credential.
func isAuditSecretKey(key string) bool {
	normalized := normalizeAuditSecretKey(key)
	if normalized == "" {
		return false
	}
	for _, fragment := range auditSecretKeyFragments {
		if strings.Contains(normalized, fragment) {
			return true
		}
	}
	return false
}

// MaskCredential masks a bearer credential for display. Anything short enough to
// be brute-forced or replayed is masked whole, so no prefix of a live secret is
// ever stored.
func MaskCredential(credential string) string {
	return common.MaskCredential(credential)
}

// maskAuditInlineText removes credentials embedded in a free-text field such as
// content or a user agent, keeping the surrounding text intact.
func maskAuditInlineText(value string) string {
	if value == "" {
		return value
	}
	masked := value
	for _, pattern := range auditInlineSecretPatterns {
		masked = pattern.ReplaceAllStringFunc(masked, func(match string) string {
			parts := strings.Fields(match)
			switch strings.ToLower(parts[0]) {
			case "bearer", "basic", "token", "digest", "apikey", "api-key":
				if len(parts) > 1 && !strings.ContainsAny(parts[0], "=:") && !strings.HasPrefix(parts[1], "=") && !strings.HasPrefix(parts[1], ":") {
					return parts[0] + " " + auditSecretMask
				}
			}
			if index := strings.IndexAny(match, "=:"); index >= 0 {
				key := strings.Trim(match[:index], " \t\r\n\"'")
				if isAuditSecretKey(key) || normalizeAuditSecretKey(key) == "key" {
					return match[:index+1] + auditSecretMask
				}
				return match
			}
			return auditSecretMask
		})
	}
	return masked
}

// RedactAuditSecrets removes every credential from an audit row before it is
// stored. It runs on the write path for all sinks, so a handler that passes a
// secret by mistake cannot persist it.
//
// The redaction is closed under recursion: metadata maps and slices are walked,
// embedded raw JSON is decoded and walked, values nested deeper than the depth
// budget are replaced (they cannot be proven secret-free), and unusable raw
// values are replaced rather than passed through.
func RedactAuditSecrets(entry *AuditLog) {
	if entry == nil {
		return
	}
	// Collect the credential values the caller put under sensitive keys before any
	// masking runs. A handler that renders one of those values into content, a
	// user agent, or a differently named parameter is a leak channel that key
	// matching alone cannot see, so the same value is removed everywhere.
	knownSecrets := collectAuditSecretValues(entry.Other.Op, entry.Other.RootInfo, entry.Other.AuditInfo)

	entry.CredentialMasked = MaskCredential(entry.CredentialMasked)
	entry.UserAgent = maskAuditInlineText(entry.UserAgent)
	if entry.Route != "" {
		entry.Route = maskAuditRoute(entry.Route)
	}
	if entry.Other.Op != nil {
		entry.Content = maskAuditContentSecrets(entry.Content, entry.Other.Op.Params, false, 0)
		op := *entry.Other.Op
		op.Params = redactAuditFields(op.Params, 0)
		entry.Other.Op = &op
	}
	if entry.Other.RootInfo != nil {
		entry.Content = maskAuditContentSecrets(entry.Content, entry.Other.RootInfo, false, 0)
		entry.Other.RootInfo = redactAuditFields(entry.Other.RootInfo, 0)
	}
	if entry.Other.AuditInfo != nil {
		entry.Content = maskAuditContentSecrets(entry.Content, entry.Other.AuditInfo.Params, false, 0)
		info := *entry.Other.AuditInfo
		info.Params = redactAuditStringMap(info.Params)
		info.Route = maskAuditRoute(info.Route)
		info.Path = maskAuditRoute(info.Path)
		entry.Other.AuditInfo = &info
	}
	if entry.Other.LoginMethod != "" {
		entry.Other.LoginMethod = maskAuditInlineText(entry.Other.LoginMethod)
	}
	if entry.Other.UserAgent != "" {
		entry.Other.UserAgent = maskAuditInlineText(entry.Other.UserAgent)
	}
	entry.Content = maskAuditInlineText(entry.Content)
	// Inline patterns only see recognizable credentials. A value the caller marked
	// as sensitive through its key is removed everywhere else as well, including
	// ordinary-looking fields and bare occurrences in rendered text.
	for _, secret := range knownSecrets {
		entry.Content = strings.ReplaceAll(entry.Content, secret, auditSecretMask)
		entry.UserAgent = strings.ReplaceAll(entry.UserAgent, secret, auditSecretMask)
	}
	maskAuditKnownSecretValues(entry, knownSecrets)
}

// auditSecretPlaceholderValues are metadata values that appear throughout an
// audit row and are never credentials. Excluding them keeps masking a known
// secret from rewriting ordinary fields such as counts and flags.
var auditSecretPlaceholderValues = map[string]struct{}{
	"": {}, auditSecretMask: {}, "null": {}, "true": {}, "false": {},
	"0": {}, "1": {}, "yes": {}, "no": {}, "on": {}, "off": {}, "none": {},
}

// collectAuditSecretValues returns the scalar values stored under sensitive keys,
// longest first so a value that contains another is replaced whole.
func collectAuditSecretValues(sources ...any) []string {
	seen := make(map[string]struct{})
	var collect func(value any, sensitive bool, depth int)
	collect = func(value any, sensitive bool, depth int) {
		if value == nil || depth > auditRedactMaxDepth {
			return
		}
		switch typed := value.(type) {
		case *AuditOperation:
			if typed != nil {
				collect(typed.Params, sensitive, depth)
			}
		case *AuditRequestInfo:
			if typed != nil {
				collect(typed.Params, sensitive, depth)
			}
		case AuditFields:
			collect(map[string]any(typed), sensitive, depth)
		case map[string]any:
			if fields, valid := auditSettingsDiffFields(AuditFields(typed)); fields != nil {
				secret, _ := fields["secret"].(bool)
				for key, item := range fields {
					switch key {
					case "key", "secret":
						if !valid {
							collect(item, true, depth+1)
						}
					case "before", "after":
						collect(item, sensitive || !valid || secret, depth+1)
					default:
						collect(item, sensitive || isAuditSecretKey(key), depth+1)
					}
				}
				return
			}
			for key, item := range typed {
				collect(item, sensitive || isAuditSecretKey(key), depth+1)
			}
		case map[string]string:
			for key, item := range typed {
				if sensitive || isAuditSecretKey(key) {
					collect(item, true, depth+1)
				}
			}
		case []any:
			for _, item := range typed {
				collect(item, sensitive, depth+1)
			}
		case []string:
			for _, item := range typed {
				collect(item, sensitive, depth+1)
			}
		case json.RawMessage:
			if decoded, err := decodeAuditRaw(typed); err == nil {
				collect(decoded, sensitive, depth+1)
			}
		case []byte:
			collect(json.RawMessage(typed), sensitive, depth)
		case string:
			if !sensitive {
				return
			}
			if _, placeholder := auditSecretPlaceholderValues[strings.TrimSpace(typed)]; placeholder {
				return
			}
			if trimmed := strings.TrimSpace(typed); trimmed != "" {
				seen[trimmed] = struct{}{}
			}
		case bool, int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64, float32, float64, json.Number:
			if !sensitive {
				return
			}
			text := fmt.Sprint(typed)
			if _, placeholder := auditSecretPlaceholderValues[text]; placeholder {
				return
			}
			seen[text] = struct{}{}
		}
	}
	for _, source := range sources {
		collect(source, false, 0)
	}
	values := make([]string, 0, len(seen))
	for value := range seen {
		values = append(values, value)
	}
	slices.SortFunc(values, func(a, b string) int {
		switch {
		case len(a) > len(b):
			return -1
		case len(a) < len(b):
			return 1
		}
		return 0
	})
	return values
}

// maskAuditKnownSecretValues removes the collected credential values from every
// remaining text field, including fields whose key does not name a credential.
func maskAuditKnownSecretValues(entry *AuditLog, knownSecrets []string) {
	if len(knownSecrets) == 0 {
		return
	}
	maskText := func(text string) string {
		for _, secret := range knownSecrets {
			text = strings.ReplaceAll(text, secret, auditSecretMask)
		}
		return text
	}
	entry.Content = maskText(entry.Content)
	entry.UserAgent = maskText(entry.UserAgent)
	entry.Other.LoginMethod = maskText(entry.Other.LoginMethod)
	entry.Other.UserAgent = maskText(entry.Other.UserAgent)
	if entry.Other.Op != nil {
		op := *entry.Other.Op
		op.Params = maskAuditFieldValues(op.Params, knownSecrets)
		entry.Other.Op = &op
	}
	if entry.Other.RootInfo != nil {
		entry.Other.RootInfo = maskAuditFieldValues(entry.Other.RootInfo, knownSecrets)
	}
	if entry.Other.AuditInfo != nil {
		info := *entry.Other.AuditInfo
		info.Params = maskAuditStringMapValues(info.Params, knownSecrets)
		info.Route = maskText(info.Route)
		info.Path = maskText(info.Path)
		entry.Other.AuditInfo = &info
	}
}

func maskAuditFieldValues(fields AuditFields, knownSecrets []string) AuditFields {
	if fields == nil {
		return nil
	}
	masked := make(AuditFields, len(fields))
	for key, value := range fields {
		masked[key] = maskAuditValueSecrets(value, knownSecrets)
	}
	return masked
}

func maskAuditStringMapValues(values map[string]string, knownSecrets []string) map[string]string {
	if values == nil {
		return nil
	}
	masked := make(map[string]string, len(values))
	for key, value := range values {
		for _, secret := range knownSecrets {
			value = strings.ReplaceAll(value, secret, auditSecretMask)
		}
		masked[key] = value
	}
	return masked
}

// maskAuditValueSecrets rebuilds a metadata value with known credentials removed.
// It copies maps and slices so a caller sharing the metadata is never rewritten.
func maskAuditValueSecrets(value any, knownSecrets []string) any {
	maskText := func(text string) string {
		for _, secret := range knownSecrets {
			text = strings.ReplaceAll(text, secret, auditSecretMask)
		}
		return text
	}
	switch typed := value.(type) {
	case string:
		return maskText(typed)
	case json.RawMessage:
		decoded, err := decodeAuditRaw(typed)
		if err != nil {
			return auditSecretMask
		}
		encoded, err := common.Marshal(maskAuditValueSecrets(decoded, knownSecrets))
		if err != nil {
			return auditSecretMask
		}
		return json.RawMessage(encoded)
	case []any:
		masked := make([]any, len(typed))
		for index, item := range typed {
			masked[index] = maskAuditValueSecrets(item, knownSecrets)
		}
		return masked
	case []string:
		masked := make([]any, len(typed))
		for index, item := range typed {
			masked[index] = maskText(item)
		}
		return masked
	case map[string]any:
		return maskAuditFieldValues(AuditFields(typed), knownSecrets)
	case AuditFields:
		return maskAuditFieldValues(typed, knownSecrets)
	case map[string]string:
		return maskAuditStringMapValues(typed, knownSecrets)
	default:
		return value
	}
}

// maskAuditRoute drops the query string of a stored route, because query
// parameters are a leak channel and the route template never needs them.
func maskAuditRoute(route string) string {
	if index := strings.IndexAny(route, "?#"); index >= 0 {
		route = route[:index]
	}
	return maskAuditInlineText(route)
}

// maskAuditContentSecrets removes the original values used to render content.
// Inline credential patterns alone cannot recognize a bare secret substituted
// into a sentence. Read the original metadata without changing the caller's data.
func maskAuditContentSecrets(content string, value any, sensitive bool, depth int) string {
	if content == "" || value == nil {
		return content
	}
	if depth > auditRedactMaxDepth {
		return auditSecretMask
	}
	switch typed := value.(type) {
	case string:
		if sensitive && typed != "" && typed != auditSecretMask {
			content = strings.ReplaceAll(content, typed, auditSecretMask)
			// Content may contain a JSON-escaped rendering of the same value.
			if encoded, err := common.Marshal(typed); err == nil && len(encoded) > 2 {
				content = strings.ReplaceAll(content, string(encoded[1:len(encoded)-1]), auditSecretMask)
			}
		}
		return content
	case json.RawMessage:
		decoded, err := decodeAuditRaw(typed)
		if err != nil {
			return auditSecretMask
		}
		return maskAuditContentSecrets(content, decoded, sensitive, depth+1)
	case []byte:
		return maskAuditContentSecrets(content, json.RawMessage(typed), sensitive, depth)
	case AuditFields:
		return maskAuditContentSecrets(content, map[string]any(typed), sensitive, depth)
	case map[string]any:
		if fields, valid := auditSettingsDiffFields(AuditFields(typed)); fields != nil {
			secret, _ := fields["secret"].(bool)
			for key, item := range fields {
				switch key {
				case "key", "secret":
					if !valid {
						content = maskAuditContentSecrets(content, item, true, depth+1)
					}
				case "before", "after":
					content = maskAuditContentSecrets(content, item, sensitive || !valid || secret, depth+1)
				default:
					content = maskAuditContentSecrets(content, item, sensitive || isAuditSecretKey(key), depth+1)
				}
			}
			return content
		}
		for key, item := range typed {
			content = maskAuditContentSecrets(content, item, sensitive || isAuditSecretKey(key), depth+1)
		}
		return content
	case map[string]string:
		for key, item := range typed {
			content = maskAuditContentSecrets(content, item, sensitive || isAuditSecretKey(key), depth+1)
		}
		return content
	case []any:
		for _, item := range typed {
			content = maskAuditContentSecrets(content, item, sensitive, depth+1)
		}
		return content
	case []string:
		for _, item := range typed {
			content = maskAuditContentSecrets(content, item, sensitive, depth+1)
		}
		return content
	case bool, int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64, float32, float64, json.Number:
		if sensitive {
			return strings.ReplaceAll(content, fmt.Sprint(typed), auditSecretMask)
		}
		return content
	default:
		encoded, err := common.Marshal(value)
		if err != nil {
			return auditSecretMask
		}
		return maskAuditContentSecrets(content, json.RawMessage(encoded), sensitive, depth)
	}
}

func redactAuditStringMap(values map[string]string) map[string]string {
	if values == nil {
		return nil
	}
	redacted := make(map[string]string, len(values))
	for key, value := range values {
		if isAuditSecretKey(key) {
			redacted[key] = auditSecretMask
			continue
		}
		redacted[key] = maskAuditInlineText(value)
	}
	return redacted
}

func redactAuditFields(fields AuditFields, depth int) AuditFields {
	if fields == nil {
		return nil
	}
	if redacted, ok := redactAuditSettingsDiffEntry(fields, depth); ok {
		return redacted
	}
	redacted := make(AuditFields, len(fields))
	for key, value := range fields {
		if isAuditSecretKey(key) {
			redacted[key] = auditSecretMask
			continue
		}
		redacted[key] = redactAuditValue(value, depth+1)
	}
	return redacted
}

// auditSettingsDiffFields validates the typed settings-diff contract in memory
// and after a queue/database decode. A non-nil result with false validity is a
// malformed diff whose values must be treated as credentials. A nil result is
// ordinary metadata and follows the generic redaction rules.
func auditSettingsDiffFields(fields AuditFields) (AuditFields, bool) {
	_, hasBefore := fields["before"]
	_, hasAfter := fields["after"]
	_, hasKey := fields["key"]
	_, hasSecret := fields["secret"]
	if (!hasBefore && !hasAfter) || (!hasKey && !hasSecret) {
		return nil, false
	}
	decoded := make(AuditFields, len(fields))
	valid := true
	for key, value := range fields {
		switch key {
		case "key", "secret", "before", "after":
			if raw, ok := value.(json.RawMessage); ok {
				var err error
				value, err = decodeAuditRaw(raw)
				valid = valid && err == nil
			}
		}
		decoded[key] = value
	}
	settingName, nameOK := decoded["key"].(string)
	secret, secretOK := decoded["secret"].(bool)
	valid = valid && nameOK && strings.TrimSpace(settingName) != "" && secretOK
	for _, key := range []string{"before", "after"} {
		if value, exists := decoded[key]; exists {
			_, textOK := value.(string)
			valid = valid && textOK
		}
	}
	if valid {
		// A false caller-supplied flag cannot expose a known credential setting.
		decoded["secret"] = secret || isAuditSecretKey(settingName)
	}
	return decoded, valid
}

func redactAuditSettingsDiffEntry(fields AuditFields, depth int) (AuditFields, bool) {
	fields, valid := auditSettingsDiffFields(fields)
	if fields == nil {
		return nil, false
	}
	secret, _ := fields["secret"].(bool)
	redacted := make(AuditFields, len(fields))
	for key, value := range fields {
		switch key {
		case "key", "secret":
			if valid {
				redacted[key] = value
			} else {
				redacted[key] = auditSecretMask
			}
		case "before", "after":
			if !valid || secret {
				redacted[key] = auditSecretMask
				if valid && value == "" {
					redacted[key] = ""
				}
				continue
			}
			redacted[key] = redactAuditValue(value, depth+1)
		default:
			if isAuditSecretKey(key) {
				redacted[key] = auditSecretMask
				continue
			}
			redacted[key] = redactAuditValue(value, depth+1)
		}
	}
	return redacted, true
}

// redactAuditValue walks one metadata value. An unknown or over-deep value is
// replaced instead of returned, because it cannot be proven secret-free.
func redactAuditValue(value any, depth int) any {
	if value == nil {
		return nil
	}
	if depth > auditRedactMaxDepth {
		return auditSecretMask
	}
	switch typed := value.(type) {
	case string:
		return maskAuditInlineText(typed)
	case bool, int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64, float32, float64, json.Number:
		return value
	case json.RawMessage:
		return redactAuditRaw(typed, depth)
	case []byte:
		return redactAuditRaw(typed, depth)
	case []any:
		redacted := make([]any, len(typed))
		for index, item := range typed {
			redacted[index] = redactAuditValue(item, depth+1)
		}
		return redacted
	case []string:
		redacted := make([]any, len(typed))
		for index, item := range typed {
			redacted[index] = maskAuditInlineText(item)
		}
		return redacted
	case map[string]any:
		return redactAuditFields(AuditFields(typed), depth)
	case AuditFields:
		return redactAuditFields(typed, depth)
	case map[string]string:
		return redactAuditStringMap(typed)
	default:
		// Structs and other shapes cannot be inspected generically. Encode,
		// redact the decoded form, and fall back to a mask if that fails.
		encoded, err := common.Marshal(value)
		if err != nil {
			return auditSecretMask
		}
		return redactAuditRaw(encoded, depth)
	}
}

func redactAuditRaw(raw []byte, depth int) any {
	decoded, err := decodeAuditRaw(raw)
	if err != nil {
		// Invalid JSON cannot be inspected, so it is never passed through.
		return auditSecretMask
	}
	return redactAuditValue(decoded, depth+1)
}

// decodeAuditRaw keeps nested values encoded until their own redaction step,
// preserving integer precision in stored metadata and rendered secret values.
func decodeAuditRaw(raw []byte) (any, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return nil, nil
	}
	switch raw[0] {
	case '{':
		var fields AuditFields
		err := common.Unmarshal(raw, &fields)
		return fields, err
	case '[':
		var items []json.RawMessage
		if err := common.Unmarshal(raw, &items); err != nil {
			return nil, err
		}
		values := make([]any, len(items))
		for index, item := range items {
			values[index] = item
		}
		return values, nil
	case '-', '0', '1', '2', '3', '4', '5', '6', '7', '8', '9':
		var number json.Number
		err := common.Unmarshal(raw, &number)
		return number, err
	default:
		var decoded any
		err := common.Unmarshal(raw, &decoded)
		return decoded, err
	}
}

// redactAuditDraftSecrets applies the same field-level redaction to a queued
// audit draft. The outbox row is durable storage, so a credential that reached a
// draft must be masked before the row is written, not only on delivery.
func redactAuditDraftSecrets(draft *AuditEventDraft) {
	if draft == nil {
		return
	}
	entry := AuditLog{
		EventId:          draft.EventId,
		Category:         draft.Category,
		Action:           draft.Action,
		UserId:           draft.ActorUserId,
		Username:         draft.ActorUsername,
		ActorRole:        draft.ActorRole,
		AuthMethod:       draft.AuthMethod,
		TokenRef:         draft.TokenRef,
		Ip:               draft.Ip,
		UserAgent:        draft.UserAgent,
		Method:           draft.Method,
		Route:            draft.Route,
		Status:           draft.Status,
		Success:          draft.Success,
		RequestId:        draft.RequestId,
		Content:          draft.Content,
		CredentialMasked: draft.CredentialMasked,
		ActorEmail:       draft.ActorEmail,
		LatencyMs:        draft.LatencyMs,
	}
	if draft.Other != nil {
		entry.Other = *draft.Other
	} else if draft.ParamsJson != "" {
		var payload map[string]json.RawMessage
		if err := common.UnmarshalJsonStr(draft.ParamsJson, &payload); err != nil {
			draft.ParamsJson = `"***"`
			entry.Content = auditSecretMask
		} else if _, versioned := payload["_audit_outbox_format"]; versioned {
			var metadata auditOutboxMetadata
			if err := common.UnmarshalJsonStr(draft.ParamsJson, &metadata); err != nil || metadata.Format != auditOutboxMetadataFormat || metadata.Other == nil {
				draft.ParamsJson = `"***"`
				entry.Content = auditSecretMask
			} else {
				entry.Other = *metadata.Other
				draft.Other = metadata.Other
			}
		} else {
			params := make(AuditFields, len(payload))
			for key, value := range payload {
				params[key] = value
			}
			entry.Other.Op = &AuditOperation{Action: draft.Action, Params: params}
		}
	}
	RedactAuditSecrets(&entry)
	draft.UserAgent = entry.UserAgent
	draft.Route = entry.Route
	draft.Content = entry.Content
	draft.CredentialMasked = entry.CredentialMasked
	draft.ActorEmail = entry.ActorEmail
	if draft.Other != nil {
		draft.Other = &entry.Other
		// The next encodeMetadata call overwrites ParamsJson with the safe
		// envelope. Discard any previous encoded copy in the meantime.
		draft.ParamsJson = ""
	} else if entry.Other.Op != nil {
		encoded, err := common.Marshal(entry.Other.Op.Params)
		if err != nil {
			draft.ParamsJson = `"***"`
		} else {
			draft.ParamsJson = string(encoded)
		}
	}
}
