package service

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"maps"
	"mime"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"golang.org/x/sync/singleflight"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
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
	SourceID       int                            `json:"source_id,omitempty"`
	SourceName     string                         `json:"source_name,omitempty"`
	AuthIndex      string                         `json:"auth_index"`
	Name           string                         `json:"name"`
	Provider       string                         `json:"provider"`
	ProjectID      string                         `json:"project_id,omitempty"`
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
	// UsageSnapshot is the persisted last-good usage read from the database on
	// every list. A process restart or another node therefore serves the same
	// numbers as the node that fetched them. UsageSupported states whether the
	// provider has a whitelisted usage endpoint at all.
	UsageSnapshot  *CPACredentialUsageSnapshotView `json:"usage_snapshot"`
	UsageSupported bool                            `json:"usage_supported"`
}

// CPACredentialUsageSnapshotView is the browser projection of one stored
// snapshot. Usage holds only the projected quota numbers, never a token or an
// upstream body.
type CPACredentialUsageSnapshotView struct {
	Usage     common.RawMessage `json:"usage,omitempty"`
	FetchedAt int64             `json:"fetched_at"`
	ErrorCode string            `json:"error_code"`
	ErrorAt   int64             `json:"error_at"`
}

type CPACredentialsResult struct {
	Items     []CPACredential `json:"items"`
	FetchedAt int64           `json:"fetched_at"`
}

type CPASourceFailure struct {
	SourceID   int
	SourceName string
	Err        error
}

type CPACredentialUsage struct {
	SourceID  int                   `json:"source_id,omitempty"`
	AuthIndex string                `json:"auth_index"`
	Usage     *AccountUsageSnapshot `json:"usage"`
	// Snapshot carries the persisted view so the caller sees the same numbers a
	// later list would serve, including the last error class.
	Snapshot *CPACredentialUsageSnapshotView `json:"usage_snapshot,omitempty"`
}

type cpaCacheEntry struct {
	encoded   []byte
	err       error
	expiresAt time.Time
}

type cpaSourceCache struct {
	generation string
	epoch      uint64
	cache      map[string]cpaCacheEntry
}

// A client owns only bounded, non-secret display caches. Database state gates
// every hit and send. Database/HTTPClient/Now are constructor-time dependencies,
// never browser inputs; zero values use the serving node's primary database and
// the dedicated TLS-validating client. Now controls display cache TTLs only.
type CPAClient struct {
	Database   *gorm.DB
	HTTPClient *http.Client
	Now        func() time.Time

	mutex        sync.Mutex
	sourceCaches map[int]*cpaSourceCache
	flight       singleflight.Group
}

var DefaultCPAClient = &CPAClient{}

var cpaHTTPClient = sync.OnceValue(func() *http.Client {
	return &http.Client{Timeout: 15 * time.Second, Transport: &http.Transport{
		Proxy:               http.ProxyFromEnvironment,
		DialContext:         (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		TLSClientConfig:     &tls.Config{MinVersion: tls.VersionTLS12},
		TLSHandshakeTimeout: 10 * time.Second, ResponseHeaderTimeout: 15 * time.Second,
		IdleConnTimeout: 60 * time.Second, MaxIdleConns: 8, MaxIdleConnsPerHost: 2,
		// A management GET is not idempotent for CPA's failed-key counter.
		// Fresh HTTP/1 connections prevent net/http's reused-connection retry
		// and HTTP/2 stream replay from adding strikes inside a single Do.
		DisableKeepAlives: true, ForceAttemptHTTP2: false,
		TLSNextProto: map[string]func(string, *tls.Conn) http.RoundTripper{},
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

func (client *CPAClient) cacheBucketLocked(sourceID int) *cpaSourceCache {
	if client.sourceCaches == nil {
		client.sourceCaches = make(map[int]*cpaSourceCache)
	}
	bucket, ok := client.sourceCaches[sourceID]
	if !ok {
		bucket = &cpaSourceCache{}
		client.sourceCaches[sourceID] = bucket
	}
	return bucket
}

func (client *CPAClient) InvalidateSourceCache(sourceID int) {
	client.mutex.Lock()
	bucket := client.cacheBucketLocked(sourceID)
	bucket.epoch++
	bucket.generation, bucket.cache = "", nil
	client.mutex.Unlock()
}

// ListCredentials and CredentialUsage have no polling timer or implicit retry.
// Owner lifetime is independent of a single waiter's cancellation, bounded to
// 50 seconds including list discovery, a bounded wait behind another usage
// refresh, HTTP and final cache validation.
func (client *CPAClient) ListCredentials(ctx context.Context) (*CPACredentialsResult, error) {
	var result CPACredentialsResult
	if err := client.cached(ctx, 0, "list", time.Minute, &result, func(owner context.Context, revision, _ string) (any, error) {
		return client.fetchList(owner, 0, "", revision, false)
	}); err != nil {
		return nil, err
	}
	// Overlay persisted usage outside the display cache so a refresh on this or
	// another node shows on the very next list. The legacy list has no source
	// id on its rows, so every enabled source's current revision is looked up
	// and matched by auth index; with multiple sources settings.Revision is no
	// longer one source's revision, so a revision-only lookup would be empty.
	sources, err := model.ListCPASources(ctx, client.database())
	if err != nil {
		common.SysError(common.LogText("failed to load CPA usage snapshots: %s", err.Error()))
		return &result, nil
	}
	sourceIDs := make([]int, 0, len(sources))
	for _, source := range sources {
		if source.Enabled {
			sourceIDs = append(sourceIDs, source.Id)
		}
	}
	if len(sourceIDs) == 0 {
		return &result, nil
	}
	// One lookup per enabled source's current revision. The legacy response has
	// no source id on its items, so when two enabled sources both hold the same
	// auth_index the earlier source in id order wins; rows from a superseded
	// revision are never returned.
	byRevision, err := model.GetCPAUsageSnapshotsByRevisions(ctx, client.database(), sourceIDs)
	if err != nil {
		common.SysError(common.LogText("failed to load CPA usage snapshots: %s", err.Error()))
		return &result, nil
	}
	for index := range result.Items {
		result.Items[index].UsageSupported = CPAUsageSupported(result.Items[index].Provider)
		for _, sourceID := range sourceIDs {
			if row := byRevision[sourceID][result.Items[index].AuthIndex]; row != nil {
				result.Items[index].UsageSnapshot = cpaUsageSnapshotView(row)
				break
			}
		}
	}
	return &result, nil
}

func (client *CPAClient) CredentialUsage(ctx context.Context, authIndex string) (*CPACredentialUsage, error) {
	if authIndex == "" || len(authIndex) > 128 || strings.ContainsAny(authIndex, "/\\\x00\r\n") {
		return nil, ErrCPACredentialNotFound
	}
	var result CPACredentialUsage
	if err := client.cached(ctx, 0, "usage/"+authIndex, 5*time.Minute, &result, func(owner context.Context, revision, _ string) (any, error) {
		list, err := client.ListCredentials(owner)
		if err != nil {
			return nil, err
		}
		for _, credential := range list.Items {
			if credential.AuthIndex == authIndex {
				return client.fetchCredentialUsage(owner, 0, revision, credential)
			}
		}
		return nil, ErrCPACredentialNotFound
	}); err != nil {
		return nil, err
	}
	return &result, nil
}

func (client *CPAClient) ListSourceCredentials(ctx context.Context, sourceID int) (*CPACredentialsResult, error) {
	var result CPACredentialsResult
	if err := client.cached(ctx, sourceID, "list", time.Minute, &result, func(owner context.Context, revision, sourceName string) (any, error) {
		return client.fetchList(owner, sourceID, sourceName, revision, false)
	}); err != nil {
		return nil, err
	}
	view, err := model.GetCPASource(ctx, sourceID, client.database())
	if err != nil {
		return nil, err
	}
	client.attachUsageSnapshots(ctx, sourceID, view.Revision, result.Items)
	return &result, nil
}

func (client *CPAClient) SourceCredentialUsage(ctx context.Context, sourceID int, authIndex string) (*CPACredentialUsage, error) {
	if sourceID <= 0 || authIndex == "" || len(authIndex) > 128 || strings.ContainsAny(authIndex, "/\\\x00\r\n") {
		return nil, ErrCPACredentialNotFound
	}
	var result CPACredentialUsage
	if err := client.cached(ctx, sourceID, "usage/"+authIndex, 5*time.Minute, &result, func(owner context.Context, revision, _ string) (any, error) {
		list, err := client.ListSourceCredentials(owner, sourceID)
		if err != nil {
			return nil, err
		}
		for _, credential := range list.Items {
			if credential.AuthIndex == authIndex {
				return client.fetchCredentialUsage(owner, sourceID, revision, credential)
			}
		}
		return nil, ErrCPACredentialNotFound
	}); err != nil {
		return nil, err
	}
	return &result, nil
}

// SourceCredentialUsageSnapshot reads the persisted last-good usage for one
// credential. The usage endpoint attaches it to provider failures so a 429
// still shows the numbers the list would show.
func (client *CPAClient) SourceCredentialUsageSnapshot(ctx context.Context, sourceID int, authIndex string) (*CPACredentialUsageSnapshotView, error) {
	if sourceID <= 0 || authIndex == "" || len(authIndex) > 128 || strings.ContainsAny(authIndex, "/\\\x00\r\n") {
		return nil, ErrCPACredentialNotFound
	}
	view, err := model.GetCPASource(ctx, sourceID, client.database())
	if err != nil {
		return nil, err
	}
	rows, err := client.UsageSnapshots(ctx, sourceID, view.Revision)
	if err != nil {
		return nil, err
	}
	return rows[authIndex], nil
}

func (client *CPAClient) ListAllSourceCredentials(ctx context.Context, filterSourceID int) ([]CPACredential, []CPASourceFailure, int64, error) {
	sources, err := model.ListCPASources(ctx, client.database())
	if err != nil {
		return nil, nil, 0, err
	}
	targets := make([]model.CPASourceView, 0, len(sources))
	if filterSourceID > 0 {
		found := false
		for _, source := range sources {
			if source.Id == filterSourceID {
				found = true
				if !source.Enabled {
					return nil, nil, 0, model.ErrCPASourceDisabled
				}
				targets = append(targets, source)
				break
			}
		}
		if !found {
			return nil, nil, 0, model.ErrCPASourceNotFound
		}
	} else {
		for _, source := range sources {
			if source.Enabled && source.BaseURL != "" && source.KeyConfigured {
				targets = append(targets, source)
			}
		}
	}
	fetchedAt := client.now().Unix()
	if len(targets) == 0 {
		return []CPACredential{}, []CPASourceFailure{}, fetchedAt, nil
	}
	type sourceResult struct {
		items []CPACredential
		err   error
	}
	results := make([]sourceResult, len(targets))
	semaphore := make(chan struct{}, 4)
	var workers sync.WaitGroup
	for index, source := range targets {
		workers.Go(func() {
			select {
			case semaphore <- struct{}{}:
				defer func() { <-semaphore }()
			case <-ctx.Done():
				results[index] = sourceResult{err: ctx.Err()}
				return
			}
			listed, fetchErr := client.ListSourceCredentials(ctx, source.Id)
			if fetchErr != nil {
				results[index] = sourceResult{err: fetchErr}
				return
			}
			results[index] = sourceResult{items: listed.Items}
		})
	}
	workers.Wait()
	items := make([]CPACredential, 0)
	failures := make([]CPASourceFailure, 0)
	for index, source := range targets {
		if results[index].err != nil {
			failures = append(failures, CPASourceFailure{
				SourceID:   source.Id,
				SourceName: source.Name,
				Err:        results[index].err,
			})
			continue
		}
		items = append(items, results[index].items...)
	}
	// One bulk query per source, appended after the cached lists so persisted
	// refreshes from any node are visible without stale display cache hits.
	for _, source := range targets {
		client.attachUsageSnapshots(ctx, source.Id, source.Revision, items)
	}
	return items, failures, fetchedAt, nil
}

func (client *CPAClient) checkGate(ctx context.Context, sourceID int) (revision, cacheGen, sourceName string, err error) {
	if sourceID > 0 {
		view, err := model.CheckCPASourceRequest(ctx, sourceID, client.database())
		if err != nil {
			return "", "", "", err
		}
		return view.Revision, view.CacheGeneration, view.Name, nil
	}
	settings, err := model.CheckCPARequest(ctx, client.database())
	if err != nil {
		return "", "", "", err
	}
	return settings.Revision, settings.CacheGeneration, "", nil
}

func (client *CPAClient) cached(ctx context.Context, sourceID int, key string, ttl time.Duration, output any, fetch func(context.Context, string, string) (any, error)) (resultErr error) {
	revision, cacheGen, sourceName, err := client.checkGate(ctx, sourceID)
	if err != nil {
		return err
	}
	client.mutex.Lock()
	epoch := client.cacheBucketLocked(sourceID).epoch
	client.mutex.Unlock()
	generation := fmt.Sprintf("%p/%d/%s/%s/%d", client.database(), sourceID, revision, cacheGen, epoch)
	// Recheck at the delivery boundary too: an existing cache hit or a
	// single-flight waiter can be delayed across a different node's rejection
	// or root's settings replacement after its initial admission read.
	defer func() {
		if beforePublication := ctx.Err(); beforePublication != nil {
			resultErr = beforePublication
			return
		}
		curRev, curGen, _, err := client.checkGate(ctx, sourceID)
		if err != nil {
			resultErr = err
			return
		}
		if curRev != revision || curGen != cacheGen {
			resultErr = model.ErrCPASettingsChanged
			return
		}
		client.mutex.Lock()
		changed := client.cacheBucketLocked(sourceID).epoch != epoch
		client.mutex.Unlock()
		if changed {
			resultErr = model.ErrCPASettingsChanged
		}
	}()
	if entry, ok := client.cacheEntry(sourceID, generation, key, epoch); ok {
		if entry.err != nil {
			return entry.err
		}
		return common.Unmarshal(entry.encoded, output)
	}
	completed := client.flight.DoChan(generation+"/"+key, func() (any, error) {
		owner, cancel := context.WithTimeout(context.WithoutCancel(ctx), 50*time.Second)
		defer cancel()
		if entry, ok := client.cacheEntry(sourceID, generation, key, epoch); ok {
			return entry.encoded, entry.err
		}
		curRev, curGen, curName, err := client.checkGate(owner, sourceID)
		if err != nil {
			return nil, err
		}
		if curRev != revision || curGen != cacheGen {
			return nil, model.ErrCPASettingsChanged
		}
		if curName != "" {
			sourceName = curName
		}
		value, fetchErr := fetch(owner, revision, sourceName)
		var encoded []byte
		if fetchErr == nil {
			encoded, fetchErr = common.Marshal(value)
		}
		// Auth rejection and missing finalization always win over local data,
		// even if another process filled a display cache earlier.
		curRev, curGen, _, err = client.checkGate(owner, sourceID)
		if err != nil {
			return nil, err
		}
		if curRev != revision || curGen != cacheGen {
			return nil, model.ErrCPASettingsChanged
		}
		cacheTTL := ttl
		if fetchErr != nil {
			cacheTTL = 30 * time.Second
		}
		client.mutex.Lock()
		bucket := client.cacheBucketLocked(sourceID)
		if bucket.epoch != epoch {
			client.mutex.Unlock()
			return nil, model.ErrCPASettingsChanged
		}
		cacheable := !errors.Is(fetchErr, model.ErrCPABusy) && !errors.Is(fetchErr, context.Canceled) && !errors.Is(fetchErr, context.DeadlineExceeded)
		if bucket.generation == generation && cacheable {
			for cacheKey, entry := range bucket.cache {
				if !client.now().Before(entry.expiresAt) {
					delete(bucket.cache, cacheKey)
				}
			}
			if len(bucket.cache) < 257 || key == "list" {
				bucket.cache[key] = cpaCacheEntry{encoded: encoded, err: fetchErr, expiresAt: client.now().Add(cacheTTL)}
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

func (client *CPAClient) cacheEntry(sourceID int, generation, key string, epoch uint64) (cpaCacheEntry, bool) {
	client.mutex.Lock()
	defer client.mutex.Unlock()
	bucket := client.cacheBucketLocked(sourceID)
	if bucket.epoch != epoch {
		return cpaCacheEntry{}, false
	}
	if bucket.generation != generation {
		bucket.generation, bucket.cache = generation, make(map[string]cpaCacheEntry)
	}
	entry, ok := bucket.cache[key]
	return entry, ok && client.now().Before(entry.expiresAt)
}

func (client *CPAClient) TestConnection(ctx context.Context, revision string) (*CPACredentialsResult, error) {
	result, err := client.fetchList(ctx, 0, "", revision, true)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	current, err := model.CheckCPARequest(ctx, client.database())
	if err != nil {
		return nil, err
	}
	if current.Revision != revision {
		return nil, model.ErrCPASettingsChanged
	}
	client.InvalidateSourceCache(0)
	return result, nil
}

// TestDraftConnection probes a candidate CPA base URL and management key
// directly before persisting a source, using the exact same isolated transport
// and response redaction rules.
func (client *CPAClient) TestDraftConnection(ctx context.Context, rawBaseURL, managementKey string) (*CPACredentialsResult, error) {
	baseURL, err := model.NormalizeCPABaseURL(rawBaseURL)
	if err != nil || baseURL == "" || managementKey == "" || model.ValidateCPAManagementKey(managementKey) != nil {
		return nil, model.ErrCPASettingsInvalid
	}
	callContext, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	var result *CPACredentialsResult
	_, err = client.executeHTTP(callContext, baseURL, managementKey, "/auth-files", "", nil, func(body []byte, key string, _ http.Header) (bool, error) {
		parsed, parseErr := client.parseListBody(body, key, 0, "")
		if parseErr != nil {
			return false, parseErr
		}
		result = parsed
		return true, nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

func (client *CPAClient) TestSourceConnection(ctx context.Context, sourceID int, rawBaseURL, managementKey string) (*CPACredentialsResult, error) {
	if sourceID <= 0 {
		return client.TestDraftConnection(ctx, rawBaseURL, managementKey)
	}
	savedURL, sealedKey, err := model.GetCPASourceDraftTarget(ctx, sourceID, client.database())
	if err != nil {
		return nil, err
	}
	overrideURL := ""
	if strings.TrimSpace(rawBaseURL) != "" {
		overrideURL, err = model.NormalizeCPABaseURL(rawBaseURL)
		if err != nil || overrideURL == "" {
			return nil, model.ErrCPASettingsInvalid
		}
	}
	hasOverride := managementKey != "" || (overrideURL != "" && overrideURL != savedURL)
	if hasOverride {
		targetURL := savedURL
		if overrideURL != "" {
			targetURL = overrideURL
		}
		if managementKey != "" {
			return client.TestDraftConnection(ctx, targetURL, managementKey)
		}
		if sealedKey == "" {
			return nil, model.ErrCPANotConfigured
		}
		opened, openErr := model.OpenCPASourceKey(sealedKey)
		if openErr != nil {
			return nil, openErr
		}
		defer clear(opened)
		return client.TestDraftConnection(ctx, targetURL, string(opened))
	}
	source, err := model.GetCPASource(ctx, sourceID, client.database())
	if err != nil {
		return nil, err
	}
	result, err := client.fetchList(ctx, source.Id, source.Name, source.Revision, true)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	current, err := model.GetCPASource(ctx, source.Id, client.database())
	if err != nil {
		return nil, err
	}
	if current.Revision != source.Revision {
		return nil, model.ErrCPASettingsChanged
	}
	if current.AuthFailedAt > 0 {
		return nil, model.ErrCPAAuthFailed
	}
	client.InvalidateSourceCache(source.Id)
	return result, nil
}

func (client *CPAClient) parseListBody(body []byte, managementKey string, sourceID int, sourceName string) (*CPACredentialsResult, error) {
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
		return nil, ErrCPAResponse
	}
	result := &CPACredentialsResult{Items: make([]CPACredential, 0, len(payload.Files)), FetchedAt: client.now().Unix()}
	seen := map[string]bool{}
	for _, file := range payload.Files {
		credential := file.CPACredential
		if credential.AuthIndex == "" || len(credential.AuthIndex) > 128 || seen[credential.AuthIndex] ||
			strings.Contains(credential.AuthIndex, managementKey) || strings.ContainsAny(credential.AuthIndex, "/\\\x00\r\n") {
			return nil, ErrCPAResponse
		}
		seen[credential.AuthIndex] = true
		credential.SourceID = sourceID
		credential.SourceName = sourceName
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
		// The antigravity usage probe needs the auth file's project id. It is a
		// non-secret identifier echoed in a request body, bounded like the rest.
		credential.ProjectID = cpaDisplayText(credential.ProjectID, managementKey, 128)
		credential.UsageSupported = CPAUsageSupported(credential.Provider)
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
	return result, nil
}

func (client *CPAClient) fetchList(ctx context.Context, sourceID int, sourceName, revision string, probe bool) (*CPACredentialsResult, error) {
	var result *CPACredentialsResult
	err := client.dispatch(ctx, sourceID, revision, probe, "/auth-files", "", nil, func(body []byte, managementKey string, _ http.Header) (bool, error) {
		parsed, parseErr := client.parseListBody(body, managementKey, sourceID, sourceName)
		if parseErr != nil {
			return false, parseErr
		}
		result = parsed
		return true, nil
	})
	return result, err
}

func cpaDisplayText(value, managementKey string, limit int) string {
	// Clean before redaction: deleting controls after replacing a secret can
	// rejoin its obfuscated pieces. Only truncate the final redacted text.
	value = strings.Map(func(character rune) rune {
		if unicode.IsControl(character) {
			return -1
		}
		return character
	}, value)
	if managementKey != "" {
		value = strings.ReplaceAll(value, managementKey, "[redacted]")
	}
	var result strings.Builder
	for _, character := range value {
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

// fetchCredentialUsage is the cached read path used by the usage endpoints.
// It serves the persisted snapshot when one exists and falls back to a live
// probe otherwise, so a successful manual refresh is visible on another node.
func (client *CPAClient) fetchCredentialUsage(ctx context.Context, sourceID int, revision string, credential CPACredential) (*CPACredentialUsage, error) {
	result := &CPACredentialUsage{SourceID: sourceID, AuthIndex: credential.AuthIndex}
	if sourceID > 0 && revision != "" {
		stored, err := model.GetCPAUsageSnapshots(ctx, client.database(), sourceID, revision)
		if err != nil {
			return nil, err
		}
		if row, ok := stored[credential.AuthIndex]; ok {
			result.Snapshot = cpaUsageSnapshotView(row)
		}
	}
	usage, class, err := client.fetchUsage(ctx, sourceID, revision, credential)
	if class != "" {
		// The single-credential endpoint still reports the provider class while
		// the persisted snapshot keeps the last good usage for display.
		switch class {
		case cpaUsageAuthFailure:
			return nil, ErrCPAUsageAuth
		case cpaUsageRateLimited:
			return nil, ErrCPARateLimited
		}
		return nil, ErrCPAResponse
	}
	if err != nil {
		return nil, err
	}
	result.Usage = usage
	return result, nil
}

// fetchUsage issues the provider's whitelisted /api-call request. The provider
// status is returned as its own error class (auth, rate_limit, response) so a
// non-2xx quota response is persisted without failing the caller; a management
// transport or gate failure is returned as err and is not persisted.
func (client *CPAClient) fetchUsage(ctx context.Context, sourceID int, revision string, credential CPACredential) (*AccountUsageSnapshot, string, error) {
	descriptor, err := cpaUsageRequest(credential)
	if err != nil {
		return nil, "", err
	}
	request := cpaUsageRequestPayload{
		AuthIndex: credential.AuthIndex,
		Method:    descriptor.Method,
		URL:       descriptor.URL,
		Header:    descriptor.Header,
		Data:      descriptor.Data,
	}
	var usage *AccountUsageSnapshot
	var providerCode string
	err = client.dispatch(ctx, sourceID, revision, false, "/api-call", "", request, func(body []byte, _ string, _ http.Header) (bool, error) {
		var payload struct {
			StatusCode *int    `json:"status_code"`
			Body       *string `json:"body"`
		}
		if common.Unmarshal(body, &payload) != nil || payload.StatusCode == nil || *payload.StatusCode < 100 || *payload.StatusCode > 599 || payload.Body == nil {
			return false, ErrCPAResponse
		}
		// A recognized management envelope proves authentication independently
		// of the provider's status and whether its quota payload is usable.
		if class := cpaUsageErrorCode(*payload.StatusCode); class != "" {
			providerCode = class
			return true, ErrCPAResponse
		}
		parsed, parseErr := ParseCPAProviderUsage(credential.Provider, []byte(*payload.Body), client.now().Unix())
		if parseErr != nil {
			providerCode = cpaUsageResponseError
			return true, ErrCPAResponse
		}
		usage = parsed
		return true, nil
	})
	if providerCode != "" {
		return nil, providerCode, nil
	}
	if err != nil {
		return nil, "", err
	}
	return usage, "", nil
}

// DownloadCredentialFiles is an explicit mutation acquisition, not a coalesced
// read. Exact file identities and raw JSON live only for this request; neither
// enters the display cache or a browser response.
func (client *CPAClient) DownloadCredentialFiles(ctx context.Context, input CPAImportContext, identity AuthIdentity) (files []AccountCredentialFile, resultErr error) {
	if err := input.Normalize(); err != nil {
		return nil, model.ErrCPASettingsInvalid
	}
	if client.database() == nil {
		return nil, model.ErrCPAStorage
	}
	if identity.UserID <= 0 || identity.SessionID == "" || strings.HasPrefix(identity.SessionID, model.AccessTokenSessionPrefix) {
		return nil, model.ErrUserSessionInactive
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	validateOwner := func() error {
		if err := ctx.Err(); err != nil {
			return err
		}
		// Read authoritative session/user state rather than trusting the
		// login-session cache after a slow network or admission boundary.
		identityContext, cancelIdentity := context.WithTimeout(ctx, 5*time.Second)
		err := client.database().WithContext(identityContext).Session(&gorm.Session{Logger: logger.Discard}).Transaction(func(tx *gorm.DB) error {
			if err := model.ValidateAuthSessionWithTx(tx, identity); err != nil {
				return err
			}
			var actor model.User
			if err := tx.Select("id", "role").First(&actor, identity.UserID).Error; err != nil || actor.Role != common.RoleRootUser {
				return model.ErrUserSessionInactive
			}
			return nil
		})
		cancelIdentity()
		if err != nil {
			return model.ErrUserSessionInactive
		}
		settings, err := model.CheckCPARequest(ctx, client.database())
		if err != nil {
			return err
		}
		if settings.Revision != input.Revision {
			return model.ErrCPASettingsChanged
		}
		return nil
	}
	if err := validateOwner(); err != nil {
		return nil, err
	}
	defer func() {
		if resultErr != nil {
			for _, file := range files {
				clear(file.Data)
			}
			files = nil
		}
	}()
	type fileIdentity struct {
		AuthIndex   string `json:"auth_index"`
		Name        string `json:"name"`
		Source      string `json:"source"`
		RuntimeOnly *bool  `json:"runtime_only"`
		Size        *int64 `json:"size"`
	}
	selected := make([]fileIdentity, 0, len(input.AuthIndexes))
	err := client.dispatch(ctx, 0, input.Revision, false, "/auth-files", "", nil, func(body []byte, managementKey string, _ http.Header) (bool, error) {
		var listing struct {
			Files []fileIdentity `json:"files"`
		}
		if common.DecodeJsonBody(bytes.NewReader(body), &listing) != nil || listing.Files == nil || len(listing.Files) > 2000 {
			return false, ErrCPAResponse
		}
		identities := make(map[string]fileIdentity, len(listing.Files))
		for _, identity := range listing.Files {
			if identity.AuthIndex == "" || len(identity.AuthIndex) > 128 || strings.Contains(identity.AuthIndex, managementKey) {
				return false, ErrCPAResponse
			}
			if _, duplicate := identities[identity.AuthIndex]; duplicate {
				return false, ErrCPAResponse
			}
			identities[identity.AuthIndex] = identity
		}
		fileSizes := make(map[string]int64)
		var total int64
		for _, index := range input.AuthIndexes {
			identity, found := identities[index]
			if !found {
				return true, ErrCPACredentialNotFound
			}
			if identity.Source != "file" || identity.RuntimeOnly == nil || *identity.RuntimeOnly || identity.Size == nil || *identity.Size <= 0 || *identity.Size > 1<<20 ||
				!accountCredentialFileName("cliproxy-auth-files", identity.Name) || !utf8.ValidString(identity.Name) || strings.TrimSpace(identity.Name) != identity.Name || strings.Contains(identity.Name, "%") {
				return true, ErrAccountCredentialFileInvalid
			}
			for _, character := range identity.Name {
				if unicode.IsControl(character) {
					return true, ErrAccountCredentialFileInvalid
				}
			}
			if previousSize, duplicate := fileSizes[identity.Name]; duplicate {
				if previousSize != *identity.Size {
					return true, ErrAccountCredentialFileInvalid
				}
				continue
			}
			fileSizes[identity.Name] = *identity.Size
			total += *identity.Size
			if total > 32<<20 {
				return true, ErrAccountCredentialFileInvalid
			}
			selected = append(selected, identity)
		}
		return true, nil
	}, cpaDispatchPolicy{beforeSend: validateOwner, requireOK: true})
	if err != nil {
		return files, err
	}
	var total int
	for _, identity := range selected {
		if err := validateOwner(); err != nil {
			return files, err
		}
		endpoint := "/auth-files/download?" + url.Values{"name": {identity.Name}}.Encode()
		err := client.dispatch(ctx, 0, input.Revision, false, endpoint, "", nil, func(body []byte, _ string, headers http.Header) (bool, error) {
			mediaType, _, contentErr := mime.ParseMediaType(headers.Get("Content-Type"))
			disposition, parameters, attachmentErr := mime.ParseMediaType(headers.Get("Content-Disposition"))
			if contentErr != nil || mediaType != "application/json" || attachmentErr != nil || disposition != "attachment" || parameters["filename"] != identity.Name {
				return false, ErrCPAResponse
			}
			// The exact attachment contract proves a management response even
			// when a source record is invalid; the offline importer owns that
			// record's fixed partial-result error, not the management gate.
			if int64(len(body)) != *identity.Size {
				return true, ErrAccountCredentialFileInvalid
			}
			total += len(body)
			if len(body) == 0 || total > 32<<20 {
				return true, ErrAccountCredentialFileInvalid
			}
			// Account names derive from these neutral local basenames, never
			// secret-bearing upstream filenames or the display-sanitized name.
			files = append(files, AccountCredentialFile{Name: "cpa-" + strconv.Itoa(len(files)+1) + ".json", Data: bytes.Clone(body)})
			return true, nil
		}, cpaDispatchPolicy{beforeSend: validateOwner, maxBytes: 1 << 20, requireOK: true})
		if err != nil {
			return files, err
		}
	}
	if err := validateOwner(); err != nil {
		return files, err
	}
	return files, nil
}

type cpaDispatchPolicy struct {
	beforeSend func() error
	maxBytes   int64
	requireOK  bool
	// notFound is the item error a 404 stands for on an endpoint that already
	// accepted this management key. The answer is definite, so the source stays
	// usable. Without it a 404 leaves the request outcome unknown.
	notFound error
}

// executeHTTP sends one admitted management request through the isolated,
// non-retrying transport. It reports the transport outcome for lease
// finalization separately from the validated business error.
func (client *CPAClient) executeHTTP(callContext context.Context, baseURL, managementKey, endpoint, method string, payload any, consume func([]byte, string, http.Header) (authenticated bool, err error), policies ...cpaDispatchPolicy) (outcome model.CPARequestOutcome, err error) {
	policy := cpaDispatchPolicy{maxBytes: 4 << 20}
	if len(policies) > 0 {
		policy.beforeSend = policies[0].beforeSend
		policy.requireOK = policies[0].requireOK
		policy.notFound = policies[0].notFound
		if policies[0].maxBytes > 0 && policies[0].maxBytes < policy.maxBytes {
			policy.maxBytes = policies[0].maxBytes
		}
	}
	if method == "" {
		method = http.MethodGet
		if payload != nil {
			method = http.MethodPost
		}
	}
	var encoded []byte
	if payload != nil {
		var marshalErr error
		encoded, marshalErr = common.Marshal(payload)
		if marshalErr != nil {
			return model.CPARequestNotSent, ErrCPAResponse
		}
	}
	if callContext.Err() != nil {
		return model.CPARequestNotSent, ErrCPATimeout
	}
	request, err := http.NewRequestWithContext(callContext, method, baseURL+"/v0/management"+endpoint, bytes.NewReader(encoded))
	if err != nil {
		return model.CPARequestNotSent, ErrCPANetwork
	}
	request.Header.Set("Authorization", "Bearer "+managementKey)
	request.Header.Set("Accept", "application/json")
	if payload != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	httpClient := client.HTTPClient
	if httpClient == nil {
		httpClient = cpaHTTPClient()
	}
	request.Close, request.GetBody = true, nil
	isolated := *httpClient
	isolated.Timeout = 15 * time.Second
	isolated.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	if isolated.Transport == nil {
		isolated.Transport = cpaHTTPClient().Transport
	}
	if transport, ok := isolated.Transport.(*http.Transport); ok && client.HTTPClient != nil {
		// Constructor-time injected standard transports retain TLS/dial test
		// settings, but cannot re-enable credential-bearing implicit retries.
		transport = transport.Clone()
		transport.DisableKeepAlives, transport.ForceAttemptHTTP2 = true, false
		transport.TLSNextProto = map[string]func(string, *tls.Conn) http.RoundTripper{}
		isolated.Transport = transport
		defer transport.CloseIdleConnections()
	}
	_, standardTransport := isolated.Transport.(*http.Transport)
	var gotConnection atomic.Bool
	request = request.WithContext(httptrace.WithClientTrace(request.Context(), &httptrace.ClientTrace{
		GotConn: func(httptrace.GotConnInfo) { gotConnection.Store(true) },
	}))
	if policy.beforeSend != nil {
		if beforeSendErr := policy.beforeSend(); beforeSendErr != nil {
			return model.CPARequestNotSent, beforeSendErr
		}
	}
	outcome = model.CPARequestUnknown
	response, err := isolated.Do(request)
	if err != nil {
		// With the standard transport, no GotConn means dialing/TLS failed
		// before request headers could be sent. Opaque transports, EOF after
		// connection assignment and response-read timeouts stay uncertain.
		if standardTransport && !gotConnection.Load() {
			outcome = model.CPARequestNotSent
		}
		var timeout net.Error
		if errors.Is(err, context.DeadlineExceeded) || errors.As(err, &timeout) && timeout.Timeout() {
			return outcome, ErrCPATimeout
		}
		return outcome, ErrCPANetwork
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusUnauthorized || response.StatusCode == http.StatusForbidden {
		return model.CPARequestRejected, model.ErrCPAAuthFailed
	}
	if response.StatusCode == http.StatusTooManyRequests {
		return outcome, ErrCPARateLimited
	}
	if response.StatusCode == http.StatusNotFound && policy.notFound != nil {
		return model.CPARequestAuthenticated, policy.notFound
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 || (endpoint == "/api-call" || policy.requireOK) && response.StatusCode != http.StatusOK {
		return outcome, ErrCPAResponse
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, policy.maxBytes+1))
	defer clear(body)
	if err != nil {
		if callContext.Err() != nil {
			return outcome, ErrCPATimeout
		}
		return outcome, ErrCPANetwork
	}
	if int64(len(body)) > policy.maxBytes {
		return outcome, ErrCPAResponse
	}
	authenticated, consumeErr := consume(body, managementKey, response.Header)
	if authenticated {
		outcome = model.CPARequestAuthenticated
	}
	if consumeErr != nil {
		return outcome, consumeErr
	}
	if !authenticated {
		return outcome, ErrCPAResponse
	}
	if callContext.Err() != nil {
		return outcome, ErrCPATimeout
	}
	return model.CPARequestSucceeded, nil
}

// consume reports a validated management response separately from any provider
// business error. Unrecognized envelopes and incomplete responses stay unknown.
func (client *CPAClient) dispatch(ctx context.Context, sourceID int, revision string, probe bool, endpoint, method string, payload any, consume func([]byte, string, http.Header) (authenticated bool, err error), policies ...cpaDispatchPolicy) (resultErr error) {
	// Requests for distinct rows may arrive together from Refresh all. Keep
	// one management request in flight per source across the cluster, but queue
	// ordinary work while that admitted request finishes. Retry only local
	// admission, never an HTTP send or an authentication refusal.
	admissionContext, cancelAdmission := context.WithTimeout(ctx, 35*time.Second)
	defer cancelAdmission()
	var lease *model.CPARequestLease
	for {
		var err error
		if sourceID > 0 {
			lease, err = model.AcquireCPASourceRequest(admissionContext, sourceID, revision, probe, client.database())
		} else {
			lease, err = model.AcquireCPARequest(admissionContext, revision, probe, client.database())
		}
		if err == nil {
			break
		}
		if probe || !errors.Is(err, model.ErrCPABusy) {
			return err
		}
		if sourceID > 0 {
			err = model.WaitForCPASourceRequest(admissionContext, sourceID, revision, client.database())
		} else {
			err = model.WaitForCPARequest(admissionContext, revision, client.database())
		}
		if err != nil {
			return err
		}
	}
	outcome := model.CPARequestNotSent
	defer func() {
		// Unknown sends and finalization failures stay closed across nodes,
		// browser cancellation and restarts; absence of 401 is not zero-send.
		var completeErr error
		if sourceID > 0 {
			completeErr = model.CompleteCPASourceRequest(context.WithoutCancel(ctx), lease, outcome, client.database())
		} else {
			completeErr = model.CompleteCPARequest(context.WithoutCancel(ctx), lease, outcome, client.database())
		}
		if completeErr != nil {
			resultErr = completeErr
		} else if outcome == model.CPARequestUnknown {
			resultErr = model.ErrCPAUncertain
		}
	}()
	var key []byte
	var err error
	if sourceID > 0 {
		key, err = model.OpenCPASourceKey(lease.SealedKey)
	} else {
		key, err = common.OpenSecret(lease.SealedKey, "options/cpa.management_key")
	}
	if err != nil {
		return err
	}
	defer clear(key)
	if len(key) == 0 {
		return model.ErrCPASettingsInvalid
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
	outcome, err = client.executeHTTP(callContext, baseURL, string(key), endpoint, method, payload, consume, policies...)
	return err
}
