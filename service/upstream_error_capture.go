package service

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	relaycommon "github.com/QuantumNous/new-api/relay/common"

	"github.com/gin-gonic/gin"
)

// UpstreamErrorBodyLimit bounds the stored upstream response excerpt. The
// administrator field is a diagnostic, not a body archive.
const UpstreamErrorBodyLimit = 4 << 10

// UpstreamError is the provider's own failure, captured before the gateway
// projects a safe message for the client. It is stored under
// other.admin_info.upstream_error, so ordinary users never receive it while
// clients keep the sanitised error and its original status.
type UpstreamError struct {
	Status  int    `json:"status"`
	Code    string `json:"code,omitempty"`
	Type    string `json:"type,omitempty"`
	Message string `json:"message,omitempty"`
	Body    string `json:"body,omitempty"`
}

var upstreamAuthorizationHeaderPattern = regexp.MustCompile(`(?im)((?:proxy-)?authorization[ \t]*:[ \t]*[A-Za-z][A-Za-z0-9_-]*[ \t]+)[^\r\n]+`)

// upstreamCredentialValuePattern masks a credential written as a key/value
// pair. Over-masking is acceptable here: the field is administrator
// diagnostic data, never a faithful copy of the provider body.
var upstreamCredentialValuePattern = regexp.MustCompile(`(?i)((?:"|')?(?:api[_-]?key|apikey|access[_-]?token|refresh[_-]?token|id[_-]?token|session[_-]?token|client[_-]?secret|private[_-]?key|secret[_-]?key|signing[_-]?key|secret|password|passwd|credential|cookie)(?:"|')?[ \t]*[:=][ \t]*)(?:"[^"]*"|'[^']*'|[^,;\s}\]"']+)`)

// upstreamBareTokenPatterns mask credentials that appear without a field name.
// They stay narrow so a provider's own error code inside a JSON body survives.
var upstreamBareTokenPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)\b(sk|pk|rk|ghp|gho|xox[baprs])[-_][A-Za-z0-9._\-]{8,}`),
	regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{4,}`),
}

// upstreamDerivedSecretMinLength keeps the derived-token masking to values that
// cannot be an ordinary word of the provider's error text. A cookie name or a
// scheme word is never masked, only the credential it introduces.
const upstreamDerivedSecretMinLength = 8

type upstreamErrorCaptureKey struct{}

type upstreamErrorCapture struct {
	baseURL  string
	info     *relaycommon.RelayInfo
	captured *UpstreamError
}

// InstallUpstreamErrorCapture binds one attempt's diagnostic sink to its
// request context. The upstream sender installs it before dispatching, so the
// shared RelayErrorHandler capture point can fill it and the log writer reads
// it from the same request, without a second store.
func InstallUpstreamErrorCapture(c *gin.Context, relayInfo *relaycommon.RelayInfo) {
	if c == nil || c.Request == nil {
		return
	}
	sink := &upstreamErrorCapture{info: relayInfo}
	if relayInfo != nil {
		sink.baseURL = relayInfo.ChannelBaseUrl
	}
	if sink.baseURL == "" {
		sink.baseURL = common.GetContextKeyString(c, constant.ContextKeyChannelBaseUrl)
	}
	c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), upstreamErrorCaptureKey{}, sink))
}

// CaptureUpstreamError records the provider's own failure for administrators.
// RelayErrorHandler is its only caller, which is the path relay requests and
// the channel test share. It never modifies the error returned to the client.
func CaptureUpstreamError(ctx context.Context, status int, headers http.Header, body []byte, code any, errorType, message string) {
	if ctx == nil {
		return
	}
	sink, ok := ctx.Value(upstreamErrorCaptureKey{}).(*upstreamErrorCapture)
	if !ok || sink == nil {
		return
	}
	secrets := make([]string, 0, 8)
	if sink.info != nil {
		secrets = append(secrets, sink.info.ApiKey)
		for _, value := range relaycommon.GetEffectiveHeaderOverride(sink.info) {
			if secret, ok := value.(string); ok {
				secrets = append(secrets, secret)
			}
		}
		for _, effect := range sink.info.RequestPluginHeaders {
			for _, secret := range effect.Set {
				secrets = append(secrets, secret)
			}
		}
	}
	for _, name := range []string{"Authorization", "Proxy-Authorization", "X-Api-Key", "X-Goog-Api-Key", "Cookie", "Set-Cookie"} {
		secrets = append(secrets, headers.Values(name)...)
	}
	// The header value carries syntax, but a provider error often quotes only
	// the credential inside it. Expand every carrier so the bare token is
	// masked, not just the complete "Bearer ..." or "session=..." value.
	expanded := make([]string, 0, len(secrets)*2)
	for _, secret := range secrets {
		expanded = append(expanded, secret)
		expanded = append(expanded, upstreamHeaderTokenValues(secret)...)
	}
	secrets = expanded
	captured := &UpstreamError{
		Status:  status,
		Code:    sanitizeUpstreamText(upstreamErrorCode(code), sink.baseURL, secrets, 256),
		Type:    sanitizeUpstreamText(errorType, sink.baseURL, secrets, 256),
		Message: sanitizeUpstreamText(message, sink.baseURL, secrets, UpstreamErrorBodyLimit),
		Body:    sanitizeUpstreamBody(string(body), sink.baseURL, secrets),
	}
	if captured.Status < 100 || captured.Status > 599 {
		captured.Status = 0
	}
	sink.captured = captured
}

// UpstreamErrorFromContext returns a detached copy of the attempt's captured
// upstream failure, if the attempt reached an upstream response.
func UpstreamErrorFromContext(ctx context.Context) (*UpstreamError, bool) {
	if ctx == nil {
		return nil, false
	}
	sink, ok := ctx.Value(upstreamErrorCaptureKey{}).(*upstreamErrorCapture)
	if !ok || sink == nil || sink.captured == nil {
		return nil, false
	}
	copied := *sink.captured
	return &copied, true
}

// upstreamHeaderTokenValues returns the bare credential a header value
// introduces. A provider that echoes a rejected credential usually quotes only
// the token, not the syntax around it: the token after the scheme of an
// Authorization header and the value of each Cookie pair. Masking the whole
// header value alone leaves the echoed token readable in the body.
func upstreamHeaderTokenValues(headerValue string) []string {
	value := strings.TrimSpace(headerValue)
	if value == "" {
		return nil
	}
	tokens := make([]string, 0, 4)
	// Only an authentication header has a scheme; a cookie string does not.
	if scheme, token, qualified := strings.Cut(value, " "); qualified && !strings.ContainsAny(scheme, "=;") {
		tokens = append(tokens, strings.TrimSpace(token))
	}
	for pair := range strings.SplitSeq(value, ";") {
		_, cookieValue, paired := strings.Cut(pair, "=")
		if !paired {
			continue
		}
		tokens = append(tokens, strings.TrimSpace(cookieValue))
	}
	derived := tokens[:0]
	for _, token := range tokens {
		if len(token) >= upstreamDerivedSecretMinLength && !strings.ContainsAny(token, " \t\r\n") {
			derived = append(derived, token)
		}
	}
	return derived
}

func upstreamErrorCode(code any) string {
	switch value := code.(type) {
	case nil:
		return ""
	case string:
		return value
	case error:
		return value.Error()
	default:
		return fmt.Sprintf("%v", value)
	}
}

// sanitizeUpstreamText removes credentials and bounds a provider prose field,
// which is free text and may quote a credential without any field name.
func sanitizeUpstreamText(text, baseURL string, secrets []string, limit int) string {
	return boundUpstreamDiagnostic(model.RedactInlineSecrets(sanitizeUpstreamBody(text, baseURL, secrets)), limit)
}

// sanitizeUpstreamBody removes credentials from a provider response body and
// bounds it to UpstreamErrorBodyLimit bytes. The body is usually JSON, so the
// redaction keeps the provider's own code and message fields readable.
func sanitizeUpstreamBody(text, baseURL string, secrets []string) string {
	text = strings.ToValidUTF8(text, "\uFFFD")
	if baseURL != "" {
		text = common.MaskSensitiveInfo(text, baseURL)
	}
	for _, secret := range secrets {
		if secret == "" {
			continue
		}
		text = strings.ReplaceAll(text, secret, "***")
		text = strings.ReplaceAll(text, url.QueryEscape(secret), "***")
		text = strings.ReplaceAll(text, url.PathEscape(secret), "***")
		if encoded, err := common.Marshal(secret); err == nil && len(encoded) > 1 {
			text = strings.ReplaceAll(text, string(encoded[1:len(encoded)-1]), "***")
		}
	}
	text = upstreamAuthorizationHeaderPattern.ReplaceAllString(text, `$1***`)
	text = upstreamCredentialValuePattern.ReplaceAllString(text, `$1***`)
	for _, pattern := range upstreamBareTokenPatterns {
		text = pattern.ReplaceAllString(text, "***")
	}
	text = jsplugin.RedactCredentialLines(text)
	return boundUpstreamDiagnostic(text, UpstreamErrorBodyLimit)
}

// boundUpstreamDiagnostic caps a diagnostic string in bytes and drops a split
// trailing rune so the stored value always remains valid UTF-8.
func boundUpstreamDiagnostic(text string, limit int) string {
	if limit <= 0 || len(text) <= limit {
		return text
	}
	text = text[:limit]
	for len(text) > 0 && !utf8.ValidString(text) {
		text = text[:len(text)-1]
	}
	return text
}
