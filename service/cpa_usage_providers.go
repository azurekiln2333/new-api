package service

import (
	"math"
	"net/http"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
)

// CPA usage probing is server-owned: every provider endpoint is a constant
// whitelist entry. Management keys, tokens and raw upstream bodies never enter
// the returned snapshot or the stored usage JSON.

const (
	cpaUsageAuthFailure   = "auth"
	cpaUsageRateLimited   = "rate_limit"
	cpaUsageResponseError = "response"
)

// cpaXaiCLIVersion mirrors the pinned Grok CLI version the reference billing
// client advertises. The version and the user agent must agree.
const cpaXaiCLIVersion = "1.0.46"

// cpaXaiCLIUserAgent renders the reference CLI identity: the official
// interactive client reports both its pager and shell components plus the
// Rust-style platform/arch pair (macos/x86_64/aarch64/x86).
func cpaXaiCLIUserAgent() string {
	platform, arch := runtime.GOOS, runtime.GOARCH
	if platform == "darwin" {
		platform = "macos"
	}
	switch arch {
	case "amd64":
		arch = "x86_64"
	case "arm64":
		arch = "aarch64"
	case "386":
		arch = "x86"
	}
	return "grok-pager/" + cpaXaiCLIVersion + " grok-shell/" + cpaXaiCLIVersion + " (" + platform + "; " + arch + ")"
}

// cpaUsageProvider normalizes CPA's provider spelling. CPA auth files use
// "xai"; older records may say "grok". They share one provider.
func cpaUsageProvider(provider string) string {
	normalized := strings.ToLower(strings.TrimSpace(provider))
	if normalized == "grok" {
		return "xai"
	}
	return normalized
}

// CPAUsageSupported reports whether a provider has a real, whitelisted usage
// endpoint reachable through CPA's /api-call. Unsupported providers must not
// be probed.
func CPAUsageSupported(provider string) bool {
	switch cpaUsageProvider(provider) {
	case "claude", "codex", "kimi", "xai", "antigravity":
		return true
	}
	return false
}

// cpaUsageRequest builds the exact /api-call request for one provider. Method,
// URL and headers are fixed per provider; only the credential identity and the
// antigravity project id vary.
func cpaUsageRequest(credential CPACredential) (cpaUsageRequestPayload, error) {
	provider := cpaUsageProvider(credential.Provider)
	headers := map[string]string{"Authorization": "Bearer $TOKEN$"}
	request := cpaUsageRequestPayload{Method: http.MethodGet, Header: headers}
	switch provider {
	case "claude":
		request.URL = "https://api.anthropic.com/api/oauth/usage"
		headers["anthropic-beta"] = "oauth-2025-04-20"
	case "codex":
		request.URL = "https://chatgpt.com/backend-api/wham/usage"
		headers["Accept"], headers["originator"] = "application/json", "codex_cli_rs"
		if credential.AccountID != "" {
			headers["ChatGPT-Account-Id"] = credential.AccountID
		}
	case "kimi":
		// Kimi For Coding probes /coding/v1/usages. CPA's /api-call does not
		// refresh Kimi tokens; it resolves the stored access token.
		request.URL = "https://api.kimi.com/coding/v1/usages"
		headers["Accept"] = "application/json"
	case "xai":
		request.URL = "https://cli-chat-proxy.grok.com/v1/billing?format=credits"
		headers["Accept"] = "application/json"
		headers["Content-Type"] = "application/json"
		headers["x-xai-token-auth"] = "xai-grok-cli"
		headers["x-grok-client-version"] = cpaXaiCLIVersion
		// The reference implementation advertises the interactive Grok CLI
		// identity; a bare product/version string is not the same client.
		headers["User-Agent"] = cpaXaiCLIUserAgent()
		headers["x-grok-client-mode"] = "interactive"
	case "antigravity":
		if credential.ProjectID == "" {
			return cpaUsageRequestPayload{}, ErrCPAUsageUnsupported
		}
		request.Method = http.MethodPost
		request.URL = "https://cloudcode-pa.googleapis.com/v1internal:fetchAvailableModels"
		encoded, err := common.Marshal(map[string]string{"project": credential.ProjectID})
		if err != nil {
			return cpaUsageRequestPayload{}, ErrCPAUsageUnsupported
		}
		request.Data = string(encoded)
		headers["Content-Type"] = "application/json"
		headers["Accept"] = "application/json"
	default:
		return cpaUsageRequestPayload{}, ErrCPAUsageUnsupported
	}
	return request, nil
}

// cpaUsageRequestPayload is the exact /api-call body. It is separate from the
// provider descriptor so only this shape is marshalled to CPA.
type cpaUsageRequestPayload struct {
	AuthIndex string            `json:"auth_index"`
	Method    string            `json:"method"`
	URL       string            `json:"url"`
	Header    map[string]string `json:"header"`
	Data      string            `json:"data,omitempty"`
}

// ParseCPAProviderUsage projects one provider response into the shared usage
// snapshot. Claude and Codex keep their existing projections; Kimi, xAI and
// Antigravity report provider-qualified quota buckets.
func ParseCPAProviderUsage(provider string, body []byte, fetchedAt int64) (*AccountUsageSnapshot, error) {
	switch cpaUsageProvider(provider) {
	case "claude":
		return ParseClaudeAccountUsage(body, fetchedAt)
	case "codex":
		return ParseCodexAccountUsage(body, fetchedAt)
	case "kimi":
		return parseKimiUsage(body, fetchedAt)
	case "xai":
		return parseXAIUsage(body, fetchedAt)
	case "antigravity":
		return parseAntigravityUsage(body, fetchedAt)
	default:
		return nil, ErrCPAUsageUnsupported
	}
}

// parseKimiUsage reads Kimi For Coding's /usages tiers: the first limits[].detail
// is the 5h window and usage is the weekly window. Utilization is used percent.
func parseKimiUsage(body []byte, fetchedAt int64) (*AccountUsageSnapshot, error) {
	if len(body) == 0 || len(body) > 1<<20 || fetchedAt < 0 {
		return nil, ErrAccountUsageResponse
	}
	var window struct {
		Limit     *float64 `json:"limit"`
		Remaining *float64 `json:"remaining"`
		ResetTime string   `json:"resetTime"`
	}
	var payload struct {
		Limits []struct {
			Detail *struct {
				Limit     *float64 `json:"limit"`
				Remaining *float64 `json:"remaining"`
				ResetTime string   `json:"resetTime"`
			} `json:"detail"`
		} `json:"limits"`
		Usage *struct {
			Limit     *float64 `json:"limit"`
			Remaining *float64 `json:"remaining"`
			ResetTime string   `json:"resetTime"`
		} `json:"usage"`
	}
	if common.Unmarshal(body, &payload) != nil {
		return nil, ErrAccountUsageResponse
	}
	snapshot := &AccountUsageSnapshot{FetchedAt: fetchedAt}
	for _, limit := range payload.Limits {
		if limit.Detail == nil {
			continue
		}
		window = struct {
			Limit     *float64 `json:"limit"`
			Remaining *float64 `json:"remaining"`
			ResetTime string   `json:"resetTime"`
		}{Limit: limit.Detail.Limit, Remaining: limit.Detail.Remaining, ResetTime: limit.Detail.ResetTime}
		if bucket, ok := kimiQuotaBucket("kimi-5h", window.Limit, window.Remaining, window.ResetTime); ok {
			snapshot.QuotaBuckets = append(snapshot.QuotaBuckets, bucket)
		}
		break
	}
	if payload.Usage != nil {
		window.Limit, window.Remaining, window.ResetTime = payload.Usage.Limit, payload.Usage.Remaining, payload.Usage.ResetTime
		if bucket, ok := kimiQuotaBucket("kimi-weekly", window.Limit, window.Remaining, window.ResetTime); ok {
			snapshot.QuotaBuckets = append(snapshot.QuotaBuckets, bucket)
		}
	}
	if len(snapshot.QuotaBuckets) == 0 {
		return nil, ErrAccountUsageResponse
	}
	return snapshot, nil
}

func kimiQuotaBucket(id string, limit, remaining *float64, resetTime string) (model.AccountQuotaBucket, bool) {
	if limit == nil || remaining == nil || math.IsNaN(*limit) || math.IsInf(*limit, 0) || *limit <= 0 ||
		math.IsNaN(*remaining) || math.IsInf(*remaining, 0) || *remaining < 0 || *remaining > *limit {
		return model.AccountQuotaBucket{}, false
	}
	total, used, left := *limit, *limit-*remaining, *remaining
	utilization := used / total * 100
	bucket := model.AccountQuotaBucket{
		ID: id, Kind: "rolling_percent", Unit: "percent", State: "known",
		Total: &total, Used: &used, Remaining: &left, Utilization: &utilization,
	}
	if reset, err := time.Parse(time.RFC3339, strings.TrimSpace(resetTime)); err == nil {
		bucket.ResetAt = reset.Unix()
	}
	return bucket, true
}

// parseXAIUsage reads the Grok CLI billing response /v1/billing?format=credits.
// The weekly window is creditUsagePercent/currentPeriod; the monthly window,
// when the response carries absolute money, is used/limit.
func parseXAIUsage(body []byte, fetchedAt int64) (*AccountUsageSnapshot, error) {
	if len(body) == 0 || len(body) > 1<<20 || fetchedAt < 0 {
		return nil, ErrAccountUsageResponse
	}
	var payload struct {
		Config *struct {
			CurrentPeriod *struct {
				Type string `json:"type"`
				End  string `json:"end"`
			} `json:"currentPeriod"`
			CreditUsagePercent *float64          `json:"creditUsagePercent"`
			MonthlyLimit       common.RawMessage `json:"monthlyLimit"`
			Used               common.RawMessage `json:"used"`
			BillingPeriodEnd   string            `json:"billingPeriodEnd"`
		} `json:"config"`
	}
	if common.Unmarshal(body, &payload) != nil || payload.Config == nil {
		return nil, ErrAccountUsageResponse
	}
	snapshot := &AccountUsageSnapshot{FetchedAt: fetchedAt}
	config := payload.Config
	if config.CreditUsagePercent != nil {
		percent := *config.CreditUsagePercent
		if !math.IsNaN(percent) && !math.IsInf(percent, 0) && percent >= 0 {
			bucket := model.AccountQuotaBucket{
				ID: "xai-weekly", Kind: "rolling_percent", Unit: "percent", State: "known", Utilization: &percent,
			}
			if config.CurrentPeriod != nil {
				if reset, err := time.Parse(time.RFC3339, strings.TrimSpace(config.CurrentPeriod.End)); err == nil {
					bucket.ResetAt = reset.Unix()
				}
			}
			snapshot.QuotaBuckets = append(snapshot.QuotaBuckets, bucket)
		}
	}
	if monthlyLimit, okLimit := cpaXAIAmount(config.MonthlyLimit); okLimit && monthlyLimit > 0 {
		if used, okUsed := cpaXAIAmount(config.Used); okUsed && used >= 0 {
			percent := used / monthlyLimit * 100
			if math.IsNaN(percent) || math.IsInf(percent, 0) || percent < 0 {
				percent = 0
			}
			total, spent := monthlyLimit, used
			bucket := model.AccountQuotaBucket{
				ID: "xai-monthly", Kind: "rolling_percent", Unit: "percent", State: "known",
				Total: &total, Used: &spent, Utilization: &percent,
			}
			if reset, err := time.Parse(time.RFC3339, strings.TrimSpace(config.BillingPeriodEnd)); err == nil {
				bucket.ResetAt = reset.Unix()
			}
			snapshot.QuotaBuckets = append(snapshot.QuotaBuckets, bucket)
		}
	}
	if len(snapshot.QuotaBuckets) == 0 {
		return nil, ErrAccountUsageResponse
	}
	return snapshot, nil
}

// cpaXAIAmount accepts the billing API's two money spellings: a bare number or
// a {"val": number} object. Anything else is ignored.
func cpaXAIAmount(raw common.RawMessage) (float64, bool) {
	if len(raw) == 0 || string(raw) == "null" {
		return 0, false
	}
	var number float64
	if common.Unmarshal(raw, &number) == nil && !math.IsNaN(number) && !math.IsInf(number, 0) {
		return number, true
	}
	var object struct {
		Val *float64 `json:"val"`
	}
	if common.Unmarshal(raw, &object) != nil || object.Val == nil || math.IsNaN(*object.Val) || math.IsInf(*object.Val, 0) {
		return 0, false
	}
	return *object.Val, true
}

// parseAntigravityUsage reads Antigravity's fetchAvailableModels response. Each
// model's remainingFraction (0..1) becomes a used-percent bucket with a
// model-qualified ID.
func parseAntigravityUsage(body []byte, fetchedAt int64) (*AccountUsageSnapshot, error) {
	if len(body) == 0 || len(body) > 1<<20 || fetchedAt < 0 {
		return nil, ErrAccountUsageResponse
	}
	var payload struct {
		Models map[string]struct {
			DisplayName string `json:"displayName"`
			QuotaInfo   *struct {
				RemainingFraction *float64 `json:"remainingFraction"`
				ResetTime         string   `json:"resetTime"`
			} `json:"quotaInfo"`
		} `json:"models"`
	}
	if common.Unmarshal(body, &payload) != nil || len(payload.Models) == 0 {
		return nil, ErrAccountUsageResponse
	}
	names := make([]string, 0, len(payload.Models))
	for name := range payload.Models {
		names = append(names, name)
	}
	slices.Sort(names)
	snapshot := &AccountUsageSnapshot{FetchedAt: fetchedAt}
	for _, name := range names {
		if len(snapshot.QuotaBuckets) == 64 {
			break
		}
		if len(name) == 0 || len(name) > 128 {
			continue
		}
		modelInfo := payload.Models[name]
		if modelInfo.QuotaInfo == nil {
			continue
		}
		fraction := 1.0
		if modelInfo.QuotaInfo.RemainingFraction != nil {
			fraction = *modelInfo.QuotaInfo.RemainingFraction
		}
		if math.IsNaN(fraction) || math.IsInf(fraction, 0) || fraction < 0 || fraction > 1 {
			continue
		}
		utilization, remaining := (1-fraction)*100, fraction
		bucket := model.AccountQuotaBucket{
			ID: "antigravity-" + name, Kind: "rolling_percent", Label: name, Unit: "percent",
			State: "known", Remaining: &remaining, Utilization: &utilization,
		}
		if reset, err := time.Parse(time.RFC3339, strings.TrimSpace(modelInfo.QuotaInfo.ResetTime)); err == nil {
			bucket.ResetAt = reset.Unix()
		}
		snapshot.QuotaBuckets = append(snapshot.QuotaBuckets, bucket)
	}
	if len(snapshot.QuotaBuckets) == 0 {
		return nil, ErrAccountUsageResponse
	}
	return snapshot, nil
}

// cpaUsageErrorCode maps a /api-call provider status into the snapshot error
// class. An empty result is a successful HTTP 2xx response.
func cpaUsageErrorCode(status int) string {
	switch {
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return cpaUsageAuthFailure
	case status == http.StatusTooManyRequests:
		return cpaUsageRateLimited
	case status < 200 || status >= 300:
		return cpaUsageResponseError
	}
	return ""
}
