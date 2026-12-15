package model

import (
	"bytes"
	"crypto/hmac"
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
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

// isAuditSecretField exempts only non-credential identifiers and fixed public
// error codes. token_ref requires separate source proof at its fixed slot.
func isAuditSecretField(key string, value any) bool {
	if !isAuditSecretKey(key) {
		return false
	}
	if raw, ok := value.(json.RawMessage); ok {
		decoded, err := decodeAuditRaw(raw)
		if err != nil {
			return true
		}
		value = decoded
	}
	switch normalizeAuditSecretKey(key) {
	case "tokenid":
		switch typed := value.(type) {
		case int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64, json.Number:
			_, err := strconv.ParseUint(fmt.Sprint(typed), 10, 64)
			return err != nil
		case string:
			_, err := strconv.ParseUint(typed, 10, 64)
			return err != nil
		}
	case "code", "securityerrorcode":
		text, ok := value.(string)
		if !ok {
			return true
		}
		switch text {
		case "AUTH_INTERNAL_ERROR", "SECURITY_CONTEXT_INVALID", "SECURITY_ACTION_FORBIDDEN",
			"SECURITY_VERIFICATION_FAILED", "SECURITY_VERIFICATION_LOCKED", "SECURITY_METHOD_UNAVAILABLE",
			"SECURITY_VERIFICATION_FLOW_REQUIRED", "SECURITY_PROOF_INVALID", "SECURITY_PROOF_REQUIRED",
			"SECURITY_PROOF_EXPIRED", "SECURITY_PROOF_SCOPE_MISMATCH", "SECURITY_PROOF_METHOD_MISMATCH",
			"SECURITY_PROOF_CONSUMED", "SECURITY_PROOF_CONTEXT_MISMATCH":
			return false
		}
	}
	return true
}

func auditTokenReferenceMAC(slot, eventID, value string) string {
	return common.GenerateHMACWithKey([]byte("audit-reference-v1:"+common.CryptoSecret), slot+"\x00"+eventID+"\x00"+value)
}

// auditReferenceValue recognizes only the server input marker, not a boolean
// supplied alongside a credential. The input domain differs from stored proofs.
func auditReferenceValue(value any) (string, bool) {
	if typed, ok := value.(AuditTokenReference); ok {
		return typed.value, typed.value != "" && ValidTokenFingerprint(typed.value)
	}
	if text, ok := value.(string); ok {
		return text, false
	}
	raw, err := common.Marshal(value)
	if err != nil {
		return "", false
	}
	var text string
	if common.Unmarshal(raw, &text) == nil {
		return text, false
	}
	var marker map[string]string
	if common.Unmarshal(raw, &marker) != nil || len(marker) != 2 {
		return "", false
	}
	text = marker["$audit_token_ref"]
	valid := text != "" && ValidTokenFingerprint(text) && hmac.Equal(
		[]byte(marker["$audit_token_ref_mac"]), []byte(auditTokenReferenceMAC("input", "", text)))
	return text, valid
}

// trustAuditSnapshotReference is called only for prepared server snapshots,
// never by the generic storage redactor or a metadata decoder.
func trustAuditSnapshotReference(entry *AuditLog) {
	if entry.TokenRef == "" || !ValidTokenFingerprint(entry.TokenRef) {
		return
	}
	proof := AuditReferenceProof{}
	if entry.Other.ReferenceProof != nil {
		proof = *entry.Other.ReferenceProof
	}
	proof.Top = auditTokenReferenceMAC("top", entry.EventId, entry.TokenRef)
	entry.Other.ReferenceProof = &proof
}

// MaskCredential masks a bearer credential for display. Anything short enough to
// be brute-forced or replayed is masked whole, so no prefix of a live secret is
// ever stored.
func MaskCredential(credential string) string {
	return common.MaskCredential(credential)
}

// RedactInlineSecrets removes credentials embedded in an otherwise ordinary
// free-text field, such as a provider error message or a rendered audit line.
// The surrounding text is preserved so the field stays diagnosable.
func RedactInlineSecrets(value string) string {
	return maskAuditInlineText(value)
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
				// Gin templates use /:name, not a credential assignment. This
				// also preserves a template rendered into content or metadata.
				if match[index] == ':' && strings.HasSuffix(key, "/") {
					return match
				}
				text := strings.TrimSpace(match[index+1:])
				if strings.HasPrefix(text, "\"") {
					var decoded string
					if err := common.UnmarshalJsonStr(text, &decoded); err == nil {
						text = decoded
					}
				} else if len(text) >= 2 && text[0] == '\'' && text[len(text)-1] == '\'' {
					text = text[1 : len(text)-1]
				}
				if isAuditSecretField(key, text) || normalizeAuditSecretKey(key) == "key" {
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
	// Only the dedicated server snapshot and fixed operation slot may retain
	// fingerprints. Temporarily detach proven slots before generic traversal;
	// nested/raw/inline occurrences still follow the credential rules.
	topRef, operationRef := "", ""
	proof := entry.Other.ReferenceProof
	if proof != nil && entry.TokenRef != "" && ValidTokenFingerprint(entry.TokenRef) &&
		hmac.Equal([]byte(proof.Top), []byte(auditTokenReferenceMAC("top", entry.EventId, entry.TokenRef))) {
		topRef, entry.TokenRef = entry.TokenRef, ""
	}
	if entry.Other.Op != nil {
		value, exists := entry.Other.Op.Params["token_ref"]
		if exists {
			ref, marked := auditReferenceValue(value)
			validProof := proof != nil && ref != "" && ValidTokenFingerprint(ref) &&
				hmac.Equal([]byte(proof.Operation), []byte(auditTokenReferenceMAC("operation", entry.EventId, ref)))
			if marked || validProof {
				operationRef = ref
				op := *entry.Other.Op
				op.Params = maps.Clone(op.Params)
				delete(op.Params, "token_ref")
				entry.Other.Op = &op
			}
		}
	}
	entry.Other.ReferenceProof = nil
	// Collect the credential values the caller put under sensitive keys before any
	// masking runs. A handler that renders one of those values into content, a
	// user agent, or a differently named parameter is a leak channel that key
	// matching alone cannot see, so the same value is removed everywhere.
	knownSecrets := collectAuditSecretValues(entry.Other.Op, entry.Other.RootInfo, entry.Other.AuditInfo, AuditFields{"token_ref": entry.TokenRef})
	// A value explicitly supplied as a credential elsewhere must not be restored
	// through a proven slot after generic redaction removed it.
	if slices.Contains(knownSecrets, topRef) {
		topRef = ""
		entry.TokenRef = auditSecretMask
	}
	if slices.Contains(knownSecrets, operationRef) {
		operationRef = ""
		entry.Other.Op.Params["token_ref"] = auditSecretMask
	}
	if entry.TokenRef != "" {
		entry.TokenRef = auditSecretMask
	}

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
	if topRef != "" || operationRef != "" {
		proof := &AuditReferenceProof{}
		if topRef != "" {
			entry.TokenRef = topRef
			proof.Top = auditTokenReferenceMAC("top", entry.EventId, topRef)
		}
		if operationRef != "" {
			entry.Other.Op.Params["token_ref"] = operationRef
			proof.Operation = auditTokenReferenceMAC("operation", entry.EventId, operationRef)
		}
		entry.Other.ReferenceProof = proof
	}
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
						collect(item, sensitive || isAuditSecretField(key, item), depth+1)
					}
				}
				return
			}
			for key, item := range typed {
				collect(item, sensitive || isAuditSecretField(key, item), depth+1)
			}
		case map[string]string:
			for key, item := range typed {
				if sensitive || isAuditSecretField(key, item) {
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
					content = maskAuditContentSecrets(content, item, sensitive || isAuditSecretField(key, item), depth+1)
				}
			}
			return content
		}
		for key, item := range typed {
			content = maskAuditContentSecrets(content, item, sensitive || isAuditSecretField(key, item), depth+1)
		}
		return content
	case map[string]string:
		for key, item := range typed {
			content = maskAuditContentSecrets(content, item, sensitive || isAuditSecretField(key, item), depth+1)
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
		if isAuditSecretField(key, value) {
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
		if isAuditSecretField(key, value) {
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
	// Legacy option diffs hold setting-name maps under before/after and a
	// changed_fields list, not one typed key/secret/value tuple. Treat their
	// field names as names and redact each map value by its setting name.
	if !hasSecret && fields["changed_fields"] != nil {
		var names []string
		encoded, err := common.Marshal(fields["changed_fields"])
		legacy := err == nil && common.Unmarshal(encoded, &names) == nil
		for _, key := range []string{"before", "after"} {
			if value, exists := fields[key]; exists {
				var values map[string]json.RawMessage
				encoded, err := common.Marshal(value)
				legacy = legacy && err == nil && common.Unmarshal(encoded, &values) == nil && values != nil
			}
		}
		if legacy {
			return nil, false
		}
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
		if value, exists := decoded[key]; exists && value != nil {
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
				if valid && value == nil {
					redacted[key] = nil
				} else if valid && value == "" {
					redacted[key] = ""
				}
				continue
			}
			redacted[key] = redactAuditValue(value, depth+1)
		default:
			if isAuditSecretField(key, value) {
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
func redactAuditDraftSecrets(draft *AuditEventDraft, serverSnapshot ...bool) {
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
	if len(serverSnapshot) > 0 && serverSnapshot[0] {
		trustAuditSnapshotReference(&entry)
	}
	RedactAuditSecrets(&entry)
	draft.TokenRef = entry.TokenRef
	draft.UserAgent = entry.UserAgent
	draft.Route = entry.Route
	draft.Content = entry.Content
	draft.CredentialMasked = entry.CredentialMasked
	draft.ActorEmail = entry.ActorEmail
	if draft.Other != nil || entry.Other.ReferenceProof != nil && entry.Other.ReferenceProof.Operation != "" {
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
