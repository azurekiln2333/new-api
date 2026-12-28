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
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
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
	QuotaBuckets []model.AccountQuotaBucket `json:"quota_buckets,omitempty"`
	FiveHour     *AccountUsageWindow        `json:"five_hour,omitempty"`
	SevenDay     *AccountUsageWindow        `json:"seven_day,omitempty"`
	SevenDayOpus *AccountUsageWindow        `json:"seven_day_opus,omitempty"`
	RateLimit    *AccountCodexRateLimit     `json:"rate_limit,omitempty"`
	ErrorClass   string                     `json:"error_class,omitempty"`
	Message      string                     `json:"message,omitempty"`
	FetchedAt    int64                      `json:"fetched_at"`
}

// QuotaSample adapts the existing provider presentation into scheduler facts.
// Legacy Claude/Codex output stays byte-compatible; the scheduler does not add
// duplicate rolling buckets to the UI response. Native generic buckets retain
// the quantities actually collected by their provider adapter.
func (snapshot *AccountUsageSnapshot) QuotaSample(account *model.Account) model.AccountQuotaSample {
	if snapshot == nil {
		return model.AccountQuotaSample{}
	}
	sample := model.AccountQuotaSample{
		FetchedAt: snapshot.FetchedAt, PolicyFingerprint: model.AccountQuotaPolicyFingerprint(account),
		ErrorClass: snapshot.ErrorClass, Buckets: slices.Clone(snapshot.QuotaBuckets),
	}
	if snapshot.ErrorClass != "" {
		return sample
	}
	for _, item := range []struct {
		id     string
		window *AccountUsageWindow
	}{{"five-hour", snapshot.FiveHour}, {"seven-day", snapshot.SevenDay}, {"seven-day-opus", snapshot.SevenDayOpus}} {
		if item.window == nil || item.window.Utilization == nil {
			continue
		}
		bucket := model.AccountQuotaBucket{ID: item.id, Kind: "rolling_percent", Unit: "percent", State: "known", Utilization: item.window.Utilization}
		if reset, err := time.Parse(time.RFC3339, item.window.ResetsAt); err == nil {
			bucket.ResetAt = reset.Unix()
		}
		sample.Buckets = append(sample.Buckets, bucket)
	}
	if snapshot.RateLimit != nil {
		for _, item := range []struct {
			id     string
			window *AccountCodexWindow
		}{{"primary", snapshot.RateLimit.PrimaryWindow}, {"secondary", snapshot.RateLimit.SecondaryWindow}} {
			if item.window == nil || item.window.UsedPercent == nil {
				continue
			}
			sample.Buckets = append(sample.Buckets, model.AccountQuotaBucket{
				ID: item.id, Kind: "rolling_percent", Unit: "percent", State: "known", Utilization: item.window.UsedPercent, ResetAt: item.window.ResetAt,
			})
		}
	}
	return sample
}

var ErrAccountUsageResponse = errors.New("Invalid account usage response")

const (
	accountQuotaRefreshTaskType  = "account_quota_refresh"
	accountQuotaRefreshBatchSize = 20
)

type accountQuotaRefreshPayload struct {
	AfterID int `json:"after_id,omitempty"`
}

type accountQuotaRefreshResult struct {
	AfterID   int `json:"after_id"`
	Refreshed int `json:"refreshed"`
	Failed    int `json:"failed"`
}

type accountQuotaRefreshHandler struct {
	fetcher AccountUsageFetcher
}

func (accountQuotaRefreshHandler) Type() string            { return accountQuotaRefreshTaskType }
func (accountQuotaRefreshHandler) Enabled() bool           { return true }
func (accountQuotaRefreshHandler) Interval() time.Duration { return time.Minute }

func (accountQuotaRefreshHandler) NewPayload() any {
	payload := accountQuotaRefreshPayload{}
	latest, err := model.GetLatestSystemTask(accountQuotaRefreshTaskType)
	if err != nil || latest == nil || latest.Result == "" {
		return payload
	}
	var result accountQuotaRefreshResult
	if common.UnmarshalJsonStr(latest.Result, &result) == nil && result.AfterID > 0 {
		payload.AfterID = result.AfterID
	}
	return payload
}

func (handler accountQuotaRefreshHandler) Run(ctx context.Context, task *model.SystemTask, runnerID string) {
	payload := accountQuotaRefreshPayload{}
	if task.DecodePayload(&payload) != nil || payload.AfterID < 0 {
		finishAccountQuotaRefreshTask(task, runnerID, model.SystemTaskStatusFailed, nil, "invalid account quota refresh payload")
		return
	}
	ids, err := model.ListQuotaPausedAccountIDs(ctx, payload.AfterID, accountQuotaRefreshBatchSize+1)
	if err != nil {
		finishAccountQuotaRefreshTask(task, runnerID, model.SystemTaskStatusFailed, nil, "account quota refresh query failed")
		return
	}
	result := accountQuotaRefreshResult{AfterID: payload.AfterID}
	if len(ids) > accountQuotaRefreshBatchSize {
		ids = ids[:accountQuotaRefreshBatchSize]
	}
	for _, id := range ids {
		if ctx.Err() != nil {
			finishAccountQuotaRefreshTask(task, runnerID, model.SystemTaskStatusFailed, result, "account quota refresh canceled")
			return
		}
		snapshot, err := handler.fetcher.Refresh(ctx, id)
		if err != nil || snapshot == nil || snapshot.ErrorClass != "" {
			result.Failed++
			continue
		}
		result.Refreshed++
	}
	if len(ids) == accountQuotaRefreshBatchSize {
		result.AfterID = ids[len(ids)-1]
	} else {
		result.AfterID = 0
	}
	finishAccountQuotaRefreshTask(task, runnerID, model.SystemTaskStatusSucceeded, result, "")
}

func finishAccountQuotaRefreshTask(task *model.SystemTask, runnerID string, status model.SystemTaskStatus, result any, message string) {
	if err := model.FinishSystemTask(task.TaskID, runnerID, status, result, message); err != nil {
		common.SysError(common.LogText("account quota refresh task result could not be saved"))
	}
}

// Local accounts are read on the same schedule as CPA credentials
// (service/cpa_usage_refresh.go). The cutoff is shorter than the interval so an
// account read during one run is due again in the next.
const (
	accountUsageRefreshTaskType = "account_usage_refresh"
	accountUsageRefreshInterval = 30 * time.Minute
	accountUsageRefreshCutoff   = 25 * time.Minute
)

// accountUsageRefreshBatchSize bounds one page of the stale-usage queue. A
// run pages with a (usage_fetched_at, id) cursor instead of re-reading the
// whole table, so a page of persistent failures never blocks later rows. It
// is a variable so tests can page through a small queue.
var accountUsageRefreshBatchSize = 500

type accountUsageRefreshResult struct {
	Refreshed int `json:"refreshed"`
	Failed    int `json:"failed"`
}

type accountUsageRefreshHandler struct {
	fetcher AccountUsageFetcher
}

func (accountUsageRefreshHandler) Type() string            { return accountUsageRefreshTaskType }
func (accountUsageRefreshHandler) Enabled() bool           { return true }
func (accountUsageRefreshHandler) Interval() time.Duration { return accountUsageRefreshInterval }
func (accountUsageRefreshHandler) NewPayload() any         { return nil }

// Run reads each due account once, one at a time, paging the stale queue with
// a (usage_fetched_at, id) cursor until none is left, so an account added
// meanwhile does not wait for the next run and a page of failures never
// reappears. It stops before the next run is due; accounts it did not reach
// lead that one.
func (handler accountUsageRefreshHandler) Run(ctx context.Context, task *model.SystemTask, runnerID string) {
	runCtx, cancel := context.WithTimeout(ctx, accountUsageRefreshCutoff)
	defer cancel()
	cutoff := time.Now().Add(-accountUsageRefreshCutoff).Unix()
	result := accountUsageRefreshResult{}
	var cursorFetchedAt int64
	var cursorID int
	// A row that is still unread after its visit (only possible when even the
	// failure could not be stored) keeps usage_fetched_at = 0 and would join
	// every later page; it is visited once per run.
	unreadVisited := map[int]bool{}
	for {
		rows, err := model.ListStaleUsageAccountIDs(runCtx, cutoff, cursorFetchedAt, cursorID, accountUsageRefreshBatchSize)
		if err != nil {
			if runCtx.Err() == nil {
				failSystemTask(task, runnerID, err)
			}
			return
		}
		if len(rows) == 0 {
			break
		}
		processed := 0
		for _, row := range rows {
			// The cursor advances past every examined row, failed ones included:
			// a refusal keeps its own usage_fetched_at, and the cursor moves by
			// the value the row had when the page was read. Never-read rows
			// (usage_fetched_at = 0) sort before any cursor and join every page,
			// so the cursor only moves forward.
			if row.UsageFetchedAt > cursorFetchedAt || row.UsageFetchedAt == cursorFetchedAt && row.Id > cursorID {
				cursorFetchedAt, cursorID = row.UsageFetchedAt, row.Id
			}
			if row.UsageFetchedAt == 0 {
				if unreadVisited[row.Id] {
					continue
				}
				unreadVisited[row.Id] = true
			}
			processed++
			snapshot, err := handler.fetcher.Refresh(runCtx, row.Id)
			if runCtx.Err() != nil {
				break
			}
			if err != nil || snapshot.ErrorClass != "" {
				result.Failed++
				continue
			}
			result.Refreshed++
		}
		// A page that only repeated unread rows already visited makes no
		// progress; the run is done.
		if processed == 0 || runCtx.Err() != nil {
			break
		}
	}
	if err := model.FinishSystemTask(task.TaskID, runnerID, model.SystemTaskStatusSucceeded, result, ""); err != nil {
		logSystemTaskLockError(ctx, task, err)
	}
}

// RequestAccountUsageRefresh asks for a run now when an account has never been
// read, so a new account or new credentials show usage without waiting for the
// schedule. A run already under way finds the account itself.
func RequestAccountUsageRefresh(ctx context.Context) {
	stale, err := model.HasStaleUsageAccount(ctx)
	if err == nil && stale {
		_, _, err = EnqueueSystemTask(accountUsageRefreshTaskType, nil)
	}
	if err != nil {
		logger.LogWarn(ctx, common.LogText("account usage refresh could not be queued: %v", err))
	}
}

func init() {
	RegisterSystemTaskHandler(accountQuotaRefreshHandler{})
	RegisterSystemTaskHandler(accountUsageRefreshHandler{})
}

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
	defer clearAccountCredentialValues(credentials)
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
	return storeAccountUsage(ctx, account, snapshot)
}

// storeAccountUsage saves what one read produced. A failed read must not erase
// the last successful numbers: they stay with their own time and the failure is
// attached to them, so the UI shows both.
func storeAccountUsage(ctx context.Context, account *model.Account, snapshot *AccountUsageSnapshot) (*AccountUsageSnapshot, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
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
	quotaSample := snapshot.QuotaSample(account)
	quotaSample.PreviousFetchedAt = account.UsageFetchedAt
	quotaSample.PreviousBuckets = accountQuotaBucketsFromSnapshot(account, account.UsageSnapshot)
	if err := model.StoreAccountUsage(ctx, account, string(encoded), snapshot.FetchedAt, quotaSample); err != nil {
		return nil, err
	}
	return snapshot, nil
}

func accountQuotaBucketsFromSnapshot(account *model.Account, encoded string) []model.AccountQuotaBucket {
	if encoded == "" || account == nil || account.UsageFetchedAt <= 0 {
		return nil
	}
	var snapshot AccountUsageSnapshot
	if common.UnmarshalJsonStr(encoded, &snapshot) != nil || snapshot.ErrorClass != "" || snapshot.FetchedAt != account.UsageFetchedAt {
		return nil
	}
	return snapshot.QuotaSample(account).Buckets
}

func keepPreviousUsageWindows(class string) bool {
	switch class {
	case "auth", "rate_limit", "timeout", "network", "upstream", "response":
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
	switch account.Platform {
	case "openai":
		previous, _ = ParseCodexAccountUsage(body, fetchedAt)
	case "cnb":
		previous, _ = ParseCNBQuotaSnapshot(body, fetchedAt)
	default:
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
