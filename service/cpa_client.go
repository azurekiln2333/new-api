package service

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"golang.org/x/sync/singleflight"
	"gorm.io/gorm"
)

var (
	ErrCPAResponse           = errors.New("invalid CPA response")
	ErrCPANetwork            = errors.New("CPA request failed")
	ErrCPATimeout            = errors.New("CPA request timed out")
	ErrCPARateLimited        = errors.New("CPA request is rate limited")
	ErrCPACredentialNotFound = errors.New("CPA credential not found")
	ErrCPAUsageUnsupported   = errors.New("CPA credential usage is unsupported")
	ErrCPAUsageAuth          = errors.New("CPA credential authentication failed")
)

type CPAQuotaObservation struct {
	ObservedAt string            `json:"observed_at,omitempty"`
	Signals    map[string]string `json:"signals"`
}

type CPACredential struct {
	AuthIndex      string                         `json:"auth_index"`
	Name           string                         `json:"name"`
	Provider       string                         `json:"provider"`
	Type           string                         `json:"type,omitempty"`
	Label          string                         `json:"label,omitempty"`
	Status         string                         `json:"status"`
	StatusMessage  string                         `json:"status_message,omitempty"`
	Disabled       bool                           `json:"disabled"`
	Unavailable    bool                           `json:"unavailable"`
	Email          string                         `json:"email,omitempty"`
	AccountType    string                         `json:"account_type,omitempty"`
	Account        string                         `json:"account,omitempty"`
	AccountID      string                         `json:"account_id,omitempty"`
	PlanType       string                         `json:"plan_type,omitempty"`
	Prefix         string                         `json:"prefix,omitempty"`
	LastRefresh    string                         `json:"last_refresh,omitempty"`
	NextRetryAfter string                         `json:"next_retry_after,omitempty"`
	Quota          CPAQuotaObservation            `json:"quota"`
	ModelQuotas    map[string]CPAQuotaObservation `json:"model_quotas,omitempty"`
	Success        int64                          `json:"success"`
	Failed         int64                          `json:"failed"`
}

type CPACredentialsResult struct {
	Items     []CPACredential `json:"items"`
	FetchedAt int64           `json:"fetched_at"`
}

type CPACredentialUsage struct {
	AuthIndex string                `json:"auth_index"`
	Usage     *AccountUsageSnapshot `json:"usage"`
}

type cpaCacheEntry struct {
	encoded   []byte
	err       error
	expiresAt time.Time
}

// A client owns only bounded, non-secret display caches. Database state gates
// every hit and send. Database/HTTPClient/Now are constructor-time dependencies,
// never browser inputs; zero values use the serving node's primary database and
// the dedicated TLS-validating client. Now controls display cache TTLs only.
type CPAClient struct {
	Database   *gorm.DB
	HTTPClient *http.Client
	Now        func() time.Time

	mutex      sync.Mutex
	generation string
	epoch      uint64
	cache      map[string]cpaCacheEntry
	flight     singleflight.Group
}

var DefaultCPAClient = &CPAClient{}

var cpaHTTPClient = sync.OnceValue(func() *http.Client {
	return &http.Client{Timeout: 15 * time.Second, Transport: &http.Transport{
		Proxy: http.ProxyFromEnvironment,
		DialContext: (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12},
		TLSHandshakeTimeout: 10 * time.Second, ResponseHeaderTimeout: 15 * time.Second,
		IdleConnTimeout: 60 * time.Second, MaxIdleConns: 8, MaxIdleConnsPerHost: 2, ForceAttemptHTTP2: true,
	}}
})

func (client *CPAClient) database() *gorm.DB {
	if client.Database != nil {
		return client.Database
	}
	return model.DB
}

func (client *CPAClient) now() time.Time {
	if client.Now != nil {
		return client.Now()
	}
	return time.Now()
}

// ListCredentials and CredentialUsage have no polling timer or implicit retry.
// Owner lifetime is independent of a single waiter's cancellation, bounded to
// 50 seconds including list discovery, a bounded wait behind another usage
// refresh, HTTP and final cache validation.
func (client *CPAClient) ListCredentials(ctx context.Context) (*CPACredentialsResult, error) {
	var result CPACredentialsResult
	if err := client.cached(ctx, "list", time.Minute, &result, func(owner context.Context, revision string) (any, error) {
		return client.fetchList(owner, revision, false)
	}); err != nil {
		return nil, err
	}
	return &result, nil
}

func (client *CPAClient) CredentialUsage(ctx context.Context, authIndex string) (*CPACredentialUsage, error) {
	if authIndex == "" || len(authIndex) > 128 || strings.ContainsAny(authIndex, "/\\\x00\r\n") {
		return nil, ErrCPACredentialNotFound
	}
	var result CPACredentialUsage
	if err := client.cached(ctx, "usage/"+authIndex, 5*time.Minute, &result, func(owner context.Context, revision string) (any, error) {
		list, err := client.ListCredentials(owner)
		if err != nil {
			return nil, err
		}
		for _, credential := range list.Items {
			if credential.AuthIndex == authIndex {
				return client.fetchUsage(owner, revision, credential)
			}
		}
		return nil, ErrCPACredentialNotFound
	}); err != nil {
		return nil, err
	}
	return &result, nil
}

func (client *CPAClient) cached(ctx context.Context, key string, ttl time.Duration, output any, fetch func(context.Context, string) (any, error)) (resultErr error) {
	settings, err := model.CheckCPARequest(ctx, client.database())
	if err != nil {
		return err
	}
	client.mutex.Lock()
	epoch := client.epoch
	client.mutex.Unlock()
	generation := fmt.Sprintf("%p/%s/%d", client.database(), settings.Revision, epoch)
	// Recheck at the delivery boundary too: an existing cache hit or a
	// single-flight waiter can be delayed across a different node's rejection
	// or root's settings replacement after its initial admission read.
	defer func() {
		if beforePublication := ctx.Err(); beforePublication != nil {
			resultErr = beforePublication
			return
		}
		current, err := model.CheckCPARequest(ctx, client.database())
		if err != nil {
			resultErr = err
			return
		}
		if current.Revision != settings.Revision {
			resultErr = model.ErrCPASettingsChanged
			return
		}
		client.mutex.Lock()
		changed := client.epoch != epoch
		client.mutex.Unlock()
		if changed {
			resultErr = model.ErrCPASettingsChanged
		}
	}()
	if entry, ok := client.cacheEntry(generation, key, epoch); ok {
		if entry.err != nil {
			return entry.err
		}
		return common.Unmarshal(entry.encoded, output)
	}
	completed := client.flight.DoChan(generation+"/"+key, func() (any, error) {
		owner, cancel := context.WithTimeout(context.WithoutCancel(ctx), 50*time.Second)
		defer cancel()
		if entry, ok := client.cacheEntry(generation, key, epoch); ok {
			return entry.encoded, entry.err
		}
		current, err := model.CheckCPARequest(owner, client.database())
		if err != nil {
			return nil, err
		}
		if current.Revision != settings.Revision {
			return nil, model.ErrCPASettingsChanged
		}
		value, fetchErr := fetch(owner, settings.Revision)
		var encoded []byte
		if fetchErr == nil {
			encoded, fetchErr = common.Marshal(value)
		}
		// Auth rejection and missing finalization always win over local data,
		// even if another process filled a display cache earlier.
		current, err = model.CheckCPARequest(owner, client.database())
		if err != nil {
			return nil, err
		}
		if current.Revision != settings.Revision {
			return nil, model.ErrCPASettingsChanged
		}
		cacheTTL := ttl
		if fetchErr != nil {
			cacheTTL = 30 * time.Second
		}
		client.mutex.Lock()
		if client.epoch != epoch {
			client.mutex.Unlock()
			return nil, model.ErrCPASettingsChanged
		}
		cacheable := !errors.Is(fetchErr, model.ErrCPABusy) && !errors.Is(fetchErr, context.Canceled) && !errors.Is(fetchErr, context.DeadlineExceeded)
		if client.generation == generation && cacheable {
			for cacheKey, entry := range client.cache {
				if !client.now().Before(entry.expiresAt) {
					delete(client.cache, cacheKey)
				}
			}
			if len(client.cache) < 257 || key == "list" {
				client.cache[key] = cpaCacheEntry{encoded: encoded, err: fetchErr, expiresAt: client.now().Add(cacheTTL)}
			}
		}
		client.mutex.Unlock()
		return encoded, fetchErr
	})
	select {
	case <-ctx.Done():
		return ctx.Err()
	case result := <-completed:
		if result.Err != nil {
			return result.Err
		}
		encoded, ok := result.Val.([]byte)
		if !ok || common.Unmarshal(encoded, output) != nil {
			return ErrCPAResponse
		}
		return nil
	}
}

func (client *CPAClient) cacheEntry(generation, key string, epoch uint64) (cpaCacheEntry, bool) {
	client.mutex.Lock()
	defer client.mutex.Unlock()
	if client.epoch != epoch {
		return cpaCacheEntry{}, false
	}
	if client.generation != generation {
		client.generation, client.cache = generation, make(map[string]cpaCacheEntry)
	}
	entry, ok := client.cache[key]
	return entry, ok && client.now().Before(entry.expiresAt)
}

func (client *CPAClient) TestConnection(ctx context.Context, revision string) (*CPACredentialsResult, error) {
	result, err := client.fetchList(ctx, revision, true)
	if err != nil {
		return nil, err
	}
	// A verified explicit probe also invalidates old status/usage projections.
	client.mutex.Lock()
	client.epoch++
	client.generation, client.cache = "", nil
	client.mutex.Unlock()
	return result, nil
}

func (client *CPAClient) fetchList(ctx context.Context, revision string, probe bool) (*CPACredentialsResult, error) {
	var result *CPACredentialsResult
	err := client.dispatch(ctx, revision, probe, "/auth-files", nil, func(body []byte, managementKey string) error {
		var payload struct {
			Files []struct {
				CPACredential
				Claims struct {
					AccountID string `json:"chatgpt_account_id"`
					PlanType  string `json:"plan_type"`
				} `json:"id_token"`
			} `json:"files"`
		}
		if common.Unmarshal(body, &payload) != nil || payload.Files == nil || len(payload.Files) > 2000 {
			return ErrCPAResponse
		}
		result = &CPACredentialsResult{Items: make([]CPACredential, 0, len(payload.Files)), FetchedAt: client.now().Unix()}
		seen := map[string]bool{}
		for _, file := range payload.Files {
			credential := file.CPACredential
			if credential.AuthIndex == "" || len(credential.AuthIndex) > 128 || seen[credential.AuthIndex] ||
				strings.Contains(credential.AuthIndex, managementKey) || strings.ContainsAny(credential.AuthIndex, "/\\\x00\r\n") {
				return ErrCPAResponse
			}
			seen[credential.AuthIndex] = true
			if credential.Provider == "" {
				credential.Provider = credential.Type
			}
			if credential.PlanType == "" {
				credential.PlanType = file.Claims.PlanType
			}
			credential.AccountID = cpaDisplayText(file.Claims.AccountID, managementKey, 128)
			// CPA's account field is the usable API key for api_key records.
			// Only OAuth records have a non-secret account/email projection.
			if credential.AccountType != "oauth" {
				credential.Account = ""
			}
			for _, field := range []*string{&credential.Name, &credential.Provider, &credential.Type, &credential.Label,
				&credential.Status, &credential.StatusMessage, &credential.Email, &credential.AccountType, &credential.Account,
				&credential.PlanType, &credential.Prefix} {
				*field = cpaDisplayText(*field, managementKey, 512)
			}
			for _, timestamp := range []*string{&credential.LastRefresh, &credential.NextRetryAfter} {
				if _, err := time.Parse(time.RFC3339, *timestamp); err != nil || strings.Contains(*timestamp, managementKey) {
					*timestamp = ""
				}
			}
			credential.Quota = sanitizeCPAQuota(credential.Quota, managementKey)
			quotas := make(map[string]CPAQuotaObservation)
			for _, name := range slices.Sorted(maps.Keys(credential.ModelQuotas)) {
				if len(quotas) == 64 {
					break
				}
				quotas[cpaDisplayText(name, managementKey, 128)] = sanitizeCPAQuota(credential.ModelQuotas[name], managementKey)
			}
			credential.ModelQuotas = quotas
			result.Items = append(result.Items, credential)
		}
		return nil
	})
	return result, err
}

func cpaDisplayText(value, managementKey string, limit int) string {
	if managementKey != "" {
		value = strings.ReplaceAll(value, managementKey, "[redacted]")
	}
	var result strings.Builder
	for _, character := range value {
		if unicode.IsControl(character) {
			continue
		}
		if result.Len()+len(string(character)) > limit {
			break
		}
		result.WriteRune(character)
	}
	return result.String()
}

func sanitizeCPAQuota(input CPAQuotaObservation, managementKey string) CPAQuotaObservation {
	result := CPAQuotaObservation{Signals: make(map[string]string)}
	if _, err := time.Parse(time.RFC3339, input.ObservedAt); err == nil && !strings.Contains(input.ObservedAt, managementKey) {
		result.ObservedAt = input.ObservedAt
	}
	// Preserve only known quota watermarks, never arbitrary header values.
	for _, name := range slices.Sorted(maps.Keys(input.Signals)) {
		if len(result.Signals) == 64 {
			break
		}
		lower := strings.ToLower(name)
		if !strings.HasPrefix(lower, "anthropic-ratelimit-unified-") && !strings.HasPrefix(lower, "x-codex-") && lower != "retry-after" {
			continue
		}
		value := input.Signals[name]
		if len(name) > 128 || len(value) > 128 || strings.Contains(name, managementKey) || strings.Contains(value, managementKey) {
			continue
		}
		if number, err := strconv.ParseFloat(value, 64); err == nil && number >= 0 && number <= 1e15 {
			result.Signals[name] = value
			continue
		}
		if _, err := time.Parse(time.RFC3339, value); err == nil {
			result.Signals[name] = value
			continue
		}
		if slices.Contains([]string{"true", "false", "allowed", "rejected", "free", "plus", "pro", "team", "business", "enterprise"}, value) {
			result.Signals[name] = value
		}
	}
	return result
}

func (client *CPAClient) fetchUsage(ctx context.Context, revision string, credential CPACredential) (*CPACredentialUsage, error) {
	headers := map[string]string{"Authorization": "Bearer $TOKEN$"}
	target := ""
	switch strings.ToLower(credential.Provider) {
	case "claude":
		target = "https://api.anthropic.com/api/oauth/usage"
		headers["anthropic-beta"] = "oauth-2025-04-20"
	case "codex":
		target = "https://chatgpt.com/backend-api/wham/usage"
		headers["Accept"], headers["originator"] = "application/json", "codex_cli_rs"
		if credential.AccountID != "" {
			headers["ChatGPT-Account-Id"] = credential.AccountID
		}
	default:
		return nil, ErrCPAUsageUnsupported
	}
	request := struct {
		AuthIndex string            `json:"auth_index"`
		Method    string            `json:"method"`
		URL       string            `json:"url"`
		Header    map[string]string `json:"header"`
	}{AuthIndex: credential.AuthIndex, Method: http.MethodGet, URL: target, Header: headers}
	result := &CPACredentialUsage{AuthIndex: credential.AuthIndex}
	err := client.dispatch(ctx, revision, false, "/api-call", request, func(body []byte, _ string) error {
		var payload struct {
			StatusCode int    `json:"status_code"`
			Body       string `json:"body"`
		}
		if common.Unmarshal(body, &payload) != nil {
			return ErrCPAResponse
		}
		switch payload.StatusCode {
		case http.StatusUnauthorized, http.StatusForbidden:
			// A credential-level refusal is not a management-key refusal.
			return ErrCPAUsageAuth
		case http.StatusTooManyRequests:
			return ErrCPARateLimited
		}
		if payload.StatusCode < 200 || payload.StatusCode >= 300 {
			return ErrCPAResponse
		}
		var err error
		if strings.EqualFold(credential.Provider, "claude") {
			result.Usage, err = ParseClaudeAccountUsage([]byte(payload.Body), client.now().Unix())
		} else {
			result.Usage, err = ParseCodexAccountUsage([]byte(payload.Body), client.now().Unix())
		}
		if err != nil {
			return ErrCPAResponse
		}
		return nil
	})
	return result, err
}

func (client *CPAClient) dispatch(ctx context.Context, revision string, probe bool, endpoint string, payload any, consume func([]byte, string) error) (resultErr error) {
	// Requests for distinct rows may arrive together from Refresh all. Keep
	// one management request in flight across the cluster, but queue ordinary
	// work while that admitted request finishes. Retry only local admission,
	// never an HTTP send or an authentication refusal. Manual probes retain
	// their immediate durable cooldown response.
	admissionContext, cancelAdmission := context.WithTimeout(ctx, 35*time.Second)
	defer cancelAdmission()
	var lease *model.CPARequestLease
	for {
		var err error
		lease, err = model.AcquireCPARequest(admissionContext, revision, probe, client.database())
		if err == nil {
			break
		}
		if probe || !errors.Is(err, model.ErrCPABusy) {
			return err
		}
		if err := model.WaitForCPARequest(admissionContext, revision, client.database()); err != nil {
			return err
		}
	}
	authFailed, succeeded := false, false
	defer func() {
		// Persist rejection even after caller cancellation; failure keeps the
		// pending lease and therefore fails closed across nodes and restarts.
		if err := model.FinishCPARequest(context.WithoutCancel(ctx), lease, authFailed, succeeded, client.database()); err != nil {
			resultErr = err
		}
	}()
	key, err := common.OpenSecret(lease.SealedKey, "options/cpa.management_key")
	if err != nil {
		return err
	}
	defer clear(key)
	if len(key) == 0 {
		return model.ErrCPASettingsInvalid
	}
	var encoded []byte
	method := http.MethodGet
	if payload != nil {
		encoded, err = common.Marshal(payload)
		if err != nil {
			return ErrCPAResponse
		}
		method = http.MethodPost
	}
	deadline := min(time.Now().Add(15*time.Second).UnixMilli(), lease.Deadline-5000)
	callContext, cancel := context.WithDeadline(ctx, time.UnixMilli(deadline))
	defer cancel()
	if callContext.Err() != nil {
		return ErrCPATimeout
	}
	baseURL, err := model.NormalizeCPABaseURL(lease.BaseURL)
	if err != nil || baseURL == "" {
		return model.ErrCPASettingsInvalid
	}
	request, err := http.NewRequestWithContext(callContext, method, baseURL+"/v0/management"+endpoint, bytes.NewReader(encoded))
	if err != nil {
		return ErrCPANetwork
	}
	request.Header.Set("Authorization", "Bearer "+string(key))
	request.Header.Set("Accept", "application/json")
	if payload != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	httpClient := client.HTTPClient
	if httpClient == nil {
		httpClient = cpaHTTPClient()
	}
	isolated := *httpClient
	isolated.Timeout = 15 * time.Second
	isolated.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	response, err := isolated.Do(request)
	if err != nil {
		var timeout net.Error
		if errors.Is(err, context.DeadlineExceeded) || errors.As(err, &timeout) && timeout.Timeout() {
			return ErrCPATimeout
		}
		return ErrCPANetwork
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusUnauthorized || response.StatusCode == http.StatusForbidden {
		authFailed = true
		return model.ErrCPAAuthFailed
	}
	if response.StatusCode == http.StatusTooManyRequests {
		return ErrCPARateLimited
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return ErrCPAResponse
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, (4<<20)+1))
	defer clear(body)
	if err != nil {
		if callContext.Err() != nil {
			return ErrCPATimeout
		}
		return ErrCPANetwork
	}
	if len(body) > 4<<20 {
		return ErrCPAResponse
	}
	if err := consume(body, string(key)); err != nil {
		return err
	}
	if callContext.Err() != nil {
		return ErrCPATimeout
	}
	succeeded = true
	return nil
}
