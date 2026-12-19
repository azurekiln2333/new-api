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
	"strconv"
	"sync"
	"time"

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

type AccountUsageSnapshot struct {
	QuotaBuckets []AccountQuotaBucket   `json:"quota_buckets,omitempty"`
	FiveHour     *AccountUsageWindow    `json:"five_hour,omitempty"`
	SevenDay     *AccountUsageWindow    `json:"seven_day,omitempty"`
	SevenDayOpus *AccountUsageWindow    `json:"seven_day_opus,omitempty"`
	RateLimit    *AccountCodexRateLimit `json:"rate_limit,omitempty"`
	ErrorClass   string                 `json:"error_class,omitempty"`
	Message      string                 `json:"message,omitempty"`
	FetchedAt    int64                  `json:"fetched_at"`
}

// AccountQuotaBucket is display-only native quota, never gateway billing. A
// missing quantity is unknown; pointer zero is a measured zero. Units never mix.
type AccountQuotaBucket struct {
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

var ErrAccountUsageResponse = errors.New("Invalid account usage response")

// ParseClaudeAccountUsage projects untrusted quota JSON without reading the
// clock, network, configuration or account store. Absent/invalid windows are
// omitted rather than preserving unvalidated sibling data in the cache.
func ParseClaudeAccountUsage(body []byte, fetchedAt int64) (*AccountUsageSnapshot, error) {
	if len(body) == 0 || len(body) > 1<<20 || fetchedAt < 0 {
		return nil, ErrAccountUsageResponse
	}
	var parsed struct {
		FiveHour     *AccountUsageWindow `json:"five_hour"`
		SevenDay     *AccountUsageWindow `json:"seven_day"`
		SevenDayOpus *AccountUsageWindow `json:"seven_day_opus"`
		ErrorClass   string              `json:"error_class"`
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
	if !valid {
		return nil, ErrAccountUsageResponse
	}
	snapshot := &AccountUsageSnapshot{FiveHour: parsed.FiveHour, SevenDay: parsed.SevenDay, SevenDayOpus: parsed.SevenDayOpus, FetchedAt: fetchedAt}
	applyAccountUsageWarning(snapshot, parsed.ErrorClass)
	return snapshot, nil
}

// ParseCodexAccountUsage shares the same bounded, value-free projection with
// direct account usage, CPA callers and future account-pool consumers.
func ParseCodexAccountUsage(body []byte, fetchedAt int64) (*AccountUsageSnapshot, error) {
	if len(body) == 0 || len(body) > 1<<20 || fetchedAt < 0 {
		return nil, ErrAccountUsageResponse
	}
	var parsed struct {
		RateLimit  *AccountCodexRateLimit `json:"rate_limit"`
		ErrorClass string                 `json:"error_class"`
	}
	if common.Unmarshal(body, &parsed) != nil || parsed.RateLimit == nil {
		return nil, ErrAccountUsageResponse
	}
	valid := false
	for _, slot := range []**AccountCodexWindow{&parsed.RateLimit.PrimaryWindow, &parsed.RateLimit.SecondaryWindow} {
		window := *slot
		if window == nil || window.UsedPercent == nil || math.IsNaN(*window.UsedPercent) || math.IsInf(*window.UsedPercent, 0) || *window.UsedPercent < 0 || window.ResetAt < 0 || window.LimitWindowSeconds < 0 {
			*slot = nil
			continue
		}
		valid = true
	}
	if !valid {
		return nil, ErrAccountUsageResponse
	}
	snapshot := &AccountUsageSnapshot{RateLimit: parsed.RateLimit, FetchedAt: fetchedAt}
	applyAccountUsageWarning(snapshot, parsed.ErrorClass)
	return snapshot, nil
}

// applyAccountUsageWarning re-attaches the latest refresh failure to a stored
// snapshot that kept its last successful windows. Only known classes survive,
// so a stale cache can never reflect arbitrary upstream text.
func applyAccountUsageWarning(snapshot *AccountUsageSnapshot, class string) {
	message := accountUsageErrorMessage(class)
	if message == "" {
		return
	}
	snapshot.ErrorClass, snapshot.Message = class, message
}

func accountUsageErrorMessage(class string) string {
	switch class {
	case "auth":
		return "Access token expired"
	case "proxy":
		return "Account proxy is unavailable"
	case "timeout":
		return "Account usage request timed out"
	case "network", "upstream":
		return "Failed to fetch account usage"
	case "rate_limit":
		return "Account usage is rate limited"
	case "response":
		return ErrAccountUsageResponse.Error()
	case "unsupported":
		return "Plan usage is not supported for this account"
	}
	return ""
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
	if account.Platform == "cnb" {
		return RefreshCNBAccountQuota(ctx, account)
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
	// A transient failure (rate limit, timeout, network, upstream 5xx, bad
	// body) must not erase the last successful windows: keep them and attach
	// the short warning so the UI still shows the previous quota alongside it.
	if keepPreviousUsageWindows(snapshot.ErrorClass) {
		if previous := previousAccountUsage(account); previous != nil {
			previous.ErrorClass, previous.Message = snapshot.ErrorClass, snapshot.Message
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

func keepPreviousUsageWindows(class string) bool {
	switch class {
	case "rate_limit", "timeout", "network", "upstream", "response":
		return true
	}
	return false
}

// previousAccountUsage decodes the stored snapshot only when it still holds at
// least one valid window; its original fetched_at is preserved.
func previousAccountUsage(account *model.Account) *AccountUsageSnapshot {
	if account.UsageSnapshot == "" {
		return nil
	}
	body := []byte(account.UsageSnapshot)
	defer clear(body)
	fetchedAt := max(int64(0), account.UsageFetchedAt)
	var previous *AccountUsageSnapshot
	if account.Platform == "openai" {
		previous, _ = ParseCodexAccountUsage(body, fetchedAt)
	} else {
		previous, _ = ParseClaudeAccountUsage(body, fetchedAt)
	}
	return previous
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
			snapshot.ErrorClass, snapshot.Message = "timeout", "Account usage request timed out"
		} else {
			snapshot.ErrorClass, snapshot.Message = "network", "Failed to fetch account usage"
		}
		return
	}
	if status < 200 || status >= 300 {
		snapshot.ErrorClass, snapshot.Message = "upstream", "Failed to fetch account usage"
		if status == http.StatusUnauthorized || status == http.StatusForbidden {
			snapshot.ErrorClass, snapshot.Message = "auth", "Access token expired"
		}
		if status == http.StatusTooManyRequests {
			snapshot.ErrorClass, snapshot.Message = "rate_limit", "Account usage is rate limited"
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
	if account == nil || account.ProxyId != nil || model.AccountProxyUnbound(account) || account.ImportData == "" {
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
