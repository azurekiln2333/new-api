// Claude quota endpoint behavior adapted from github.com/Wei-Shaw/sub2api.
// Copyright (c) 2026 Wesley Liddick
// SPDX-License-Identifier: LGPL-3.0-or-later
package service

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"math"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
)

type AccountUsageWindow struct {
	Utilization *float64 `json:"utilization"`
	ResetsAt    string   `json:"resets_at,omitempty"`
}

type AccountCodexWindow struct {
	UsedPercent        *float64 `json:"used_percent"`
	LimitWindowSeconds int64    `json:"limit_window_seconds"`
	ResetAt            int64    `json:"reset_at"`
}

type AccountCodexRateLimit struct {
	PrimaryWindow   *AccountCodexWindow `json:"primary_window,omitempty"`
	SecondaryWindow *AccountCodexWindow `json:"secondary_window,omitempty"`
}

type AccountQuotaSnapshotBucket struct {
	ID          string   `json:"id"`
	Kind        string   `json:"kind"`
	Label       string   `json:"label"`
	Unit        string   `json:"unit"`
	State       string   `json:"state"`
	Total       *float64 `json:"total,omitempty"`
	Used        *float64 `json:"used,omitempty"`
	Remaining   *float64 `json:"remaining,omitempty"`
	Frozen      *float64 `json:"frozen,omitempty"`
	Utilization *float64 `json:"utilization,omitempty"`
	ResetAt     *int64   `json:"reset_at,omitempty"`
	ExpiresAt   *int64   `json:"expires_at,omitempty"`
}

type AccountUsageSnapshot struct {
	FiveHour     *AccountUsageWindow          `json:"five_hour,omitempty"`
	SevenDay     *AccountUsageWindow          `json:"seven_day,omitempty"`
	SevenDayOpus *AccountUsageWindow          `json:"seven_day_opus,omitempty"`
	RateLimit    *AccountCodexRateLimit       `json:"rate_limit,omitempty"`
	QuotaBuckets []AccountQuotaSnapshotBucket `json:"quota_buckets,omitempty"`
	ErrorClass   string                       `json:"error_class,omitempty"`
	Message      string                       `json:"message,omitempty"`
	FetchedAt    int64                        `json:"fetched_at"`
}

var ErrAccountUsageResponse = errors.New("Invalid account usage response")

func validAccountQuotaBuckets(input []AccountQuotaSnapshotBucket) []AccountQuotaSnapshotBucket {
	if len(input) > 128 {
		input = input[:128]
	}
	result := make([]AccountQuotaSnapshotBucket, 0, len(input))
	seen := make(map[string]struct{}, len(input))
	for _, bucket := range input {
		if bucket.ID == "" || bucket.Label == "" || bucket.Unit == "" || len(bucket.ID) > 128 || len(bucket.Label) > 128 || len(bucket.Unit) > 64 ||
			!utf8.ValidString(bucket.ID) || !utf8.ValidString(bucket.Label) || !utf8.ValidString(bucket.Unit) ||
			slices.ContainsFunc([]rune(bucket.ID+bucket.Label+bucket.Unit), unicode.IsControl) ||
			!slices.Contains([]string{"rolling_percent", "credits", "core_hours", "tokens", "tool_usage"}, bucket.Kind) ||
			!slices.Contains([]string{"known", "unknown", "partial", "unlimited"}, bucket.State) {
			continue
		}
		if _, duplicate := seen[bucket.ID]; duplicate {
			continue
		}
		validNumber := func(value *float64) bool {
			return value == nil || !math.IsNaN(*value) && !math.IsInf(*value, 0) && *value >= 0
		}
		if !validNumber(bucket.Total) || !validNumber(bucket.Used) || !validNumber(bucket.Remaining) ||
			!validNumber(bucket.Frozen) || !validNumber(bucket.Utilization) || bucket.ResetAt != nil && *bucket.ResetAt < 0 || bucket.ExpiresAt != nil && *bucket.ExpiresAt < 0 {
			continue
		}
		if bucket.Unit == "percent" && bucket.Utilization != nil && *bucket.Utilization > 100 {
			continue
		}
		candidate := append(slices.Clone(result), bucket)
		encoded, err := common.Marshal(candidate)
		if err != nil || len(encoded) > 16<<10 {
			break
		}
		result = candidate
		seen[bucket.ID] = struct{}{}
	}
	return result
}

func hasUsableAccountQuotaBucket(buckets []AccountQuotaSnapshotBucket) bool {
	return slices.ContainsFunc(buckets, func(bucket AccountQuotaSnapshotBucket) bool {
		return bucket.State == "known" || bucket.State == "partial" || bucket.State == "unlimited"
	})
}

func isTransientAccountUsageError(errorClass string) bool {
	return slices.Contains([]string{"rate_limit", "timeout", "network", "upstream"}, errorClass)
}

func accountUsageSafeMessage(errorClass string) string {
	switch errorClass {
	case "rate_limit":
		return "Account usage is rate limited"
	case "timeout":
		return "Account usage request timed out"
	case "network":
		return "Failed to fetch account usage"
	case "upstream":
		return "Upstream usage service is temporarily unavailable"
	case "auth":
		return "Access token expired"
	case "proxy":
		return "Account proxy is unavailable"
	case "unsupported":
		return "Plan usage is not supported for this account"
	default:
		return ErrAccountUsageResponse.Error()
	}
}

func accountUsageErrorSummary(status int, body []byte) string {
	var envelope struct {
		Type    string `json:"type"`
		Code    string `json:"code"`
		Message string `json:"message"`
		Error   struct {
			Type    string `json:"type"`
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if len(body) <= 1<<20 {
		_ = common.Unmarshal(body, &envelope)
	}
	structured := envelope.Type != "" || envelope.Code != "" || envelope.Message != "" || envelope.Error.Type != "" || envelope.Error.Code != "" || envelope.Error.Message != ""
	classification := strings.ToLower(envelope.Type + " " + envelope.Code + " " + envelope.Error.Type + " " + envelope.Error.Code)
	switch {
	case status == http.StatusTooManyRequests || strings.Contains(classification, "rate_limit") || strings.Contains(classification, "too_many_requests"):
		return accountUsageSafeMessage("rate_limit")
	case status == http.StatusUnauthorized || status == http.StatusForbidden || strings.Contains(classification, "invalid_api_key") || strings.Contains(classification, "authentication_error"):
		return accountUsageSafeMessage("auth")
	case status >= http.StatusInternalServerError || strings.Contains(classification, "overloaded") || strings.Contains(classification, "server_error"):
		return accountUsageSafeMessage("upstream")
	}
	if structured {
		return "Upstream usage request failed (HTTP " + strconv.Itoa(status) + ")"
	}
	candidate := envelope.Error.Message
	if candidate == "" {
		candidate = envelope.Message
	}
	candidate = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, candidate)
	candidate = strings.Join(strings.Fields(candidate), " ")
	if candidate == "" {
		return "Upstream usage request failed (HTTP " + strconv.Itoa(status) + ")"
	}
	if len(candidate) > 160 {
		candidate = candidate[:160]
		for !utf8.ValidString(candidate) {
			candidate = candidate[:len(candidate)-1]
		}
	}
	lower := strings.ToLower(candidate)
	if strings.Contains(lower, "bearer ") || strings.Contains(lower, "token") || strings.Contains(lower, "authorization") ||
		strings.Contains(lower, "api_key") || strings.Contains(lower, "api key") || strings.Contains(lower, "secret") ||
		strings.Contains(candidate, "{") || strings.Contains(candidate, "}") {
		return "Upstream usage request failed (HTTP " + strconv.Itoa(status) + ")"
	}
	return candidate
}

func accountLastSuccessfulUsage(account *model.Account) *AccountUsageSnapshot {
	if account == nil || account.UsageSnapshot == "" || len(account.UsageSnapshot) > 24<<10 {
		return nil
	}
	var stored AccountUsageSnapshot
	if common.UnmarshalJsonStr(account.UsageSnapshot, &stored) != nil || stored.ErrorClass != "" && !isTransientAccountUsageError(stored.ErrorClass) {
		return nil
	}
	fetchedAt := account.UsageFetchedAt
	if fetchedAt <= 0 {
		fetchedAt = stored.FetchedAt
	}
	if fetchedAt <= 0 {
		return nil
	}
	body := []byte(account.UsageSnapshot)
	defer clear(body)
	var parsed *AccountUsageSnapshot
	var err error
	switch account.Platform {
	case "anthropic":
		parsed, err = ParseClaudeAccountUsage(body, fetchedAt)
	case "openai":
		parsed, err = ParseCodexAccountUsage(body, fetchedAt)
	default:
		return nil
	}
	if err != nil || parsed == nil || !accountUsageSnapshotHasData(parsed) {
		return nil
	}
	return parsed
}

func accountUsageSnapshotHasData(snapshot *AccountUsageSnapshot) bool {
	if snapshot == nil {
		return false
	}
	if snapshot.FiveHour != nil || snapshot.SevenDay != nil || snapshot.SevenDayOpus != nil || snapshot.RateLimit != nil {
		return true
	}
	return hasUsableAccountQuotaBucket(snapshot.QuotaBuckets)
}

// ParseClaudeAccountUsage projects untrusted quota JSON without reading the
// clock, network, configuration or account store. Absent/invalid windows are
// omitted rather than preserving unvalidated sibling data in the cache.
func ParseClaudeAccountUsage(body []byte, fetchedAt int64) (*AccountUsageSnapshot, error) {
	if len(body) == 0 || len(body) > 1<<20 || fetchedAt < 0 {
		return nil, ErrAccountUsageResponse
	}
	var parsed struct {
		FiveHour     *AccountUsageWindow          `json:"five_hour"`
		SevenDay     *AccountUsageWindow          `json:"seven_day"`
		SevenDayOpus *AccountUsageWindow          `json:"seven_day_opus"`
		QuotaBuckets []AccountQuotaSnapshotBucket `json:"quota_buckets"`
	}
	if common.Unmarshal(body, &parsed) != nil {
		return nil, ErrAccountUsageResponse
	}
	valid := false
	for _, slot := range []**AccountUsageWindow{&parsed.FiveHour, &parsed.SevenDay, &parsed.SevenDayOpus} {
		window := *slot
		if window == nil || window.Utilization == nil || math.IsNaN(*window.Utilization) || math.IsInf(*window.Utilization, 0) || *window.Utilization < 0 {
			*slot = nil
			continue
		}
		if window.ResetsAt != "" {
			if _, err := time.Parse(time.RFC3339, window.ResetsAt); err != nil {
				window.ResetsAt = ""
			}
		}
		valid = true
	}
	buckets := validAccountQuotaBuckets(parsed.QuotaBuckets)
	if !valid && !hasUsableAccountQuotaBucket(buckets) {
		return nil, ErrAccountUsageResponse
	}
	return &AccountUsageSnapshot{FiveHour: parsed.FiveHour, SevenDay: parsed.SevenDay, SevenDayOpus: parsed.SevenDayOpus, QuotaBuckets: buckets, FetchedAt: fetchedAt}, nil
}

// ParseCodexAccountUsage shares the same bounded, value-free projection with
// direct account usage, CPA callers and future account-pool consumers.
func ParseCodexAccountUsage(body []byte, fetchedAt int64) (*AccountUsageSnapshot, error) {
	if len(body) == 0 || len(body) > 1<<20 || fetchedAt < 0 {
		return nil, ErrAccountUsageResponse
	}
	var parsed struct {
		RateLimit    *AccountCodexRateLimit       `json:"rate_limit"`
		QuotaBuckets []AccountQuotaSnapshotBucket `json:"quota_buckets"`
	}
	if common.Unmarshal(body, &parsed) != nil {
		return nil, ErrAccountUsageResponse
	}
	valid := false
	if parsed.RateLimit != nil {
		for _, slot := range []**AccountCodexWindow{&parsed.RateLimit.PrimaryWindow, &parsed.RateLimit.SecondaryWindow} {
			window := *slot
			if window == nil || window.UsedPercent == nil || math.IsNaN(*window.UsedPercent) || math.IsInf(*window.UsedPercent, 0) || *window.UsedPercent < 0 || window.ResetAt < 0 || window.LimitWindowSeconds < 0 {
				*slot = nil
				continue
			}
			valid = true
		}
	}
	buckets := validAccountQuotaBuckets(parsed.QuotaBuckets)
	if !valid && !hasUsableAccountQuotaBucket(buckets) {
		return nil, ErrAccountUsageResponse
	}
	return &AccountUsageSnapshot{RateLimit: parsed.RateLimit, QuotaBuckets: buckets, FetchedAt: fetchedAt}, nil
}

// Endpoints are server-owned constants in production. Tests inject an httptest
// server here; API inputs can never override a credential's destination.
type AccountUsageFetcher struct {
	Client        *http.Client
	ClaudeBaseURL string
	CodexBaseURL  string
}

var accountUsageHTTPClient = sync.OnceValue(func() *http.Client {
	transport := &http.Transport{
		Proxy:               http.ProxyFromEnvironment,
		DialContext:         (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		TLSClientConfig:     &tls.Config{MinVersion: tls.VersionTLS12},
		TLSHandshakeTimeout: 10 * time.Second, ResponseHeaderTimeout: 15 * time.Second,
		IdleConnTimeout: 90 * time.Second, MaxIdleConns: 16, MaxIdleConnsPerHost: 8, ForceAttemptHTTP2: true,
	}
	return &http.Client{Transport: transport, Timeout: 15 * time.Second}
})

func (fetcher AccountUsageFetcher) Refresh(ctx context.Context, id int) (*AccountUsageSnapshot, error) {
	account, err := model.GetAccount(ctx, id)
	if err != nil {
		return nil, err
	}
	credentials, err := account.OpenCredentials()
	if err != nil {
		return nil, err
	}
	snapshot := &AccountUsageSnapshot{FetchedAt: time.Now().Unix()}
	var accessToken, accountID string
	_ = common.Unmarshal(credentials["access_token"], &accessToken)
	if accessToken == "" && account.Type == "setup-token" {
		_ = common.Unmarshal(credentials["token"], &accessToken)
	}
	_ = common.Unmarshal(credentials["account_id"], &accountID)
	if accountID == "" {
		_ = common.Unmarshal(credentials["chatgpt_account_id"], &accountID)
	}
	if accountID == "" {
		_ = common.Unmarshal(credentials["organization_id"], &accountID)
	}
	supported := account.Platform == "anthropic" && (account.Type == "oauth" || account.Type == "setup-token") || account.Platform == "openai" && account.Type == "oauth"
	switch {
	case !supported:
		snapshot.ErrorClass, snapshot.Message = "unsupported", "Plan usage is not supported for this account"
	case account.ProxyId != nil || accountHasPendingProxy(account):
		// Do not silently send a proxy-bound credential from a direct address.
		snapshot.ErrorClass, snapshot.Message = "proxy", "Account proxy is unavailable"
	case accessToken == "":
		snapshot.ErrorClass, snapshot.Message = "auth", "Access token is required"
	case account.Platform == "openai" && accountID == "":
		snapshot.ErrorClass, snapshot.Message = "auth", "Account ID is required"
	default:
		var expiresAt int64
		if raw := credentials["expires_at"]; len(raw) > 0 {
			var text string
			if common.Unmarshal(raw, &text) == nil {
				expiresAt, _ = strconv.ParseInt(text, 10, 64)
				if expiresAt == 0 {
					if parsed, parseErr := time.Parse(time.RFC3339, text); parseErr == nil {
						expiresAt = parsed.Unix()
					}
				}
			} else {
				_ = common.Unmarshal(raw, &expiresAt)
			}
		}
		if expiresAt > 0 && expiresAt <= snapshot.FetchedAt {
			snapshot.ErrorClass, snapshot.Message = "auth", "Access token expired"
		} else {
			fetcher.fetch(ctx, account, accessToken, accountID, snapshot)
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if isTransientAccountUsageError(snapshot.ErrorClass) {
		if previous := accountLastSuccessfulUsage(account); previous != nil {
			previous.ErrorClass = snapshot.ErrorClass
			previous.Message = snapshot.Message
			snapshot = previous
		}
	}
	encoded, err := common.Marshal(snapshot)
	if err != nil {
		return nil, model.ErrAccountStorage
	}
	if err := model.StoreAccountUsage(ctx, account, string(encoded), snapshot.FetchedAt); err != nil {
		return nil, err
	}
	return snapshot, nil
}

func (fetcher AccountUsageFetcher) fetch(ctx context.Context, account *model.Account, accessToken, accountID string, snapshot *AccountUsageSnapshot) {
	callContext, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	client := fetcher.Client
	if client == nil {
		// A dedicated TLS-validating client does not inherit the relay's
		// operator opt-out from certificate verification or header overrides.
		client = accountUsageHTTPClient()
	}
	clientCopy := *client
	clientCopy.Timeout = 15 * time.Second
	clientCopy.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	var status int
	var body []byte
	var err error
	if account.Platform == "openai" {
		baseURL := fetcher.CodexBaseURL
		if baseURL == "" {
			baseURL = "https://chatgpt.com"
		}
		// Reuse Wham defaults without changing the existing channel caller.
		status, body, err = FetchCodexWhamUsage(callContext, func(request *http.Request) (*http.Response, error) {
			response, sendErr := clientCopy.Do(request)
			if sendErr == nil {
				response.Body = &accountUsageLimitedBody{ReadCloser: response.Body, remaining: 1 << 20}
			}
			return response, sendErr
		}, baseURL, accessToken, accountID)
	} else {
		baseURL := fetcher.ClaudeBaseURL
		if baseURL == "" {
			baseURL = "https://api.anthropic.com"
		}
		request, requestErr := http.NewRequestWithContext(callContext, http.MethodGet, baseURL+"/api/oauth/usage", nil)
		if requestErr != nil {
			snapshot.ErrorClass, snapshot.Message = "network", "Failed to fetch account usage"
			return
		}
		request.Header.Set("Authorization", "Bearer "+accessToken)
		request.Header.Set("anthropic-beta", "oauth-2025-04-20")
		request.Header.Set("Accept", "application/json")
		request.Header.Set("User-Agent", "claude-code/2.1.7")
		response, sendErr := clientCopy.Do(request)
		err = sendErr
		if err == nil {
			defer response.Body.Close()
			status = response.StatusCode
			body, err = io.ReadAll(&accountUsageLimitedBody{ReadCloser: response.Body, remaining: 1 << 20})
		}
	}
	defer clear(body)
	if err != nil {
		var timeout net.Error
		if errors.Is(err, context.DeadlineExceeded) || errors.As(err, &timeout) && timeout.Timeout() {
			snapshot.ErrorClass = "timeout"
		} else {
			snapshot.ErrorClass = "network"
		}
		snapshot.Message = accountUsageSafeMessage(snapshot.ErrorClass)
		return
	}
	if status == 0 {
		// FetchCodexWhamUsage returns status 0 for a transport failure.
		// Never reinterpret it as an upstream HTTP 5xx response.
		snapshot.ErrorClass = "network"
		snapshot.Message = accountUsageSafeMessage("network")
		return
	}
	if status < 200 || status >= 300 {
		snapshot.ErrorClass = "response"
		snapshot.Message = accountUsageErrorSummary(status, body)
		switch {
		case status == http.StatusUnauthorized || status == http.StatusForbidden:
			snapshot.ErrorClass, snapshot.Message = "auth", accountUsageSafeMessage("auth")
		case status == http.StatusTooManyRequests:
			snapshot.ErrorClass, snapshot.Message = "rate_limit", accountUsageSafeMessage("rate_limit")
		case status >= http.StatusInternalServerError, status >= http.StatusMultipleChoices && status < http.StatusBadRequest:
			snapshot.ErrorClass = "upstream"
			snapshot.Message = accountUsageSafeMessage("upstream")
		}
		return
	}
	// Every caller shares the same pure provider projection. In particular,
	// a nil-utilization sibling must not retain arbitrary upstream reset text.
	var parsed *AccountUsageSnapshot
	if account.Platform == "anthropic" {
		parsed, err = ParseClaudeAccountUsage(body, snapshot.FetchedAt)
	} else {
		parsed, err = ParseCodexAccountUsage(body, snapshot.FetchedAt)
	}
	if err != nil {
		snapshot.ErrorClass, snapshot.Message = "response", ErrAccountUsageResponse.Error()
		return
	}
	*snapshot = *parsed
}

func accountHasPendingProxy(account *model.Account) bool {
	if account.ImportData == "" {
		return false
	}
	raw, err := account.OpenImportData()
	if err != nil {
		return true
	}
	defer clear(raw)
	var state AccountImportState
	if common.Unmarshal(raw, &state) != nil {
		return true
	}
	return state.Account.ProxyKey != nil && *state.Account.ProxyKey != ""
}

// Bound the existing Wham client's body read without altering its public API or
// the channel caller's behavior. A body over the limit is a safe fetch failure.
type accountUsageLimitedBody struct {
	io.ReadCloser
	remaining int64
}

func (body *accountUsageLimitedBody) Read(buffer []byte) (int, error) {
	if body.remaining <= 0 {
		var probe [1]byte
		n, err := body.ReadCloser.Read(probe[:])
		if n > 0 {
			return 0, errors.New("Account usage response is too large")
		}
		return 0, err
	}
	n, err := body.ReadCloser.Read(buffer[:min(int64(len(buffer)), body.remaining)])
	body.remaining -= int64(n)
	return n, err
}
