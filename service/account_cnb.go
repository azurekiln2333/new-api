package service

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"io"
	"math"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
)

// AccountQuotaBucket carries native quantities, not gateway billing amounts.
// Pointer quantities preserve the difference between missing facts and zero.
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

func GenerateCNBRegistrationToken() (string, error) {
	var random [32]byte
	if _, err := rand.Read(random[:]); err != nil {
		return "", model.ErrAccountStorage
	}
	defer clear(random[:])
	return hex.EncodeToString(random[:]), nil
}

type cnbRequestWindow struct {
	count   int
	resetAt int64
}

var cnbRequestLimits = struct {
	sync.Mutex
	windows map[string]cnbRequestWindow
}{windows: make(map[string]cnbRequestWindow)}

// Machine callbacks never inherit dashboard-admin rate-limit exemptions. IP and
// verifier buckets are independent and bounded; Redis errors fail closed.
func CNBRegistrationRateLimit(ctx context.Context, subject string, limit int) (bool, error) {
	secret, err := model.CNBRegistrationSecretKey()
	if err != nil {
		return false, err
	}
	fingerprint := common.GenerateHMACWithKey(secret, "new-api/cnb-registration/rate/v1/"+subject)
	key := "rateLimit:cnb-register:" + fingerprint
	if common.RedisEnabled {
		if common.RDB == nil {
			return false, model.ErrAccountStorage
		}
		callCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		count, err := common.RDB.Eval(callCtx, `local n=redis.call('INCR',KEYS[1]); if n==1 or redis.call('TTL',KEYS[1])<0 then redis.call('EXPIRE',KEYS[1],60) end; return n`, []string{key}).Int64()
		if err != nil {
			return false, model.ErrAccountStorage
		}
		return count <= int64(limit), nil
	}
	cnbRequestLimits.Lock()
	defer cnbRequestLimits.Unlock()
	now := time.Now().Unix()
	window, exists := cnbRequestLimits.windows[key]
	if !exists && len(cnbRequestLimits.windows) >= 4096 {
		for identity, entry := range cnbRequestLimits.windows {
			if entry.resetAt <= now {
				delete(cnbRequestLimits.windows, identity)
			}
		}
		if len(cnbRequestLimits.windows) >= 4096 {
			return false, nil
		}
	}
	if window.resetAt <= now {
		window = cnbRequestWindow{resetAt: now + 60}
	}
	allowed := window.count < limit
	if allowed {
		window.count++
	}
	cnbRequestLimits.windows[key] = window
	return allowed, nil
}

// A fixed protection policy is independent of operator-controlled fetch/relay
// settings. The shared dialer validates all DNS answers and dials the checked IP
// literal, preserving HTTP Host and TLS server-name verification.
var cnbHTTPClient = sync.OnceValue(func() *http.Client {
	protection := &common.SSRFProtection{DomainFilterMode: true, DomainList: []string{"*.cnb.run", "api.cnb.cool"}, IpFilterMode: false, AllowedPorts: []int{443}, ApplyIPFilterForDomain: true}
	dialer := &protectedFetchDialer{
		resolver:      net.DefaultResolver,
		dialContext:   (&net.Dialer{Timeout: 5 * time.Second}).DialContext,
		getProtection: func() (*common.SSRFProtection, bool, error) { return protection, true, nil },
	}
	return &http.Client{
		Timeout: 10 * time.Second,
		Transport: &http.Transport{Proxy: nil, DialContext: dialer.DialContext,
			TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12}, TLSHandshakeTimeout: 5 * time.Second,
			ResponseHeaderTimeout: 5 * time.Second, IdleConnTimeout: 30 * time.Second, MaxIdleConns: 8, MaxIdleConnsPerHost: 2},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
})

var cnbProbes = struct {
	sync.Mutex
	active map[int]bool
}{active: make(map[int]bool)}

func ProbeCNBWorkspaceAsync(accountID int, endpoint, revision string) bool {
	if accountID <= 0 || !model.ValidCNBWorkspaceEndpoint(endpoint) {
		return false
	}
	cnbProbes.Lock()
	if cnbProbes.active[accountID] || len(cnbProbes.active) >= 8 {
		cnbProbes.Unlock()
		return false
	}
	cnbProbes.active[accountID] = true
	cnbProbes.Unlock()
	go func() {
		defer func() {
			cnbProbes.Lock()
			delete(cnbProbes.active, accountID)
			cnbProbes.Unlock()
		}()
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		class := probeCNBWorkspace(ctx, endpoint)
		cancel()
		writeCtx, stop := context.WithTimeout(context.Background(), 3*time.Second)
		defer stop()
		if model.DB == nil {
			return
		}
		defer func() { _ = recover() }()
		_ = model.RecordAccountCNBProbe(writeCtx, accountID, endpoint, revision, class, time.Now().Unix())
	}()
	return true
}

func probeCNBWorkspace(ctx context.Context, endpoint string) string {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil || !model.ValidCNBWorkspaceEndpoint(endpoint) {
		return "response"
	}
	request.Header.Set("Accept", "application/json")
	response, err := cnbHTTPClient().Do(request)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) || ctx.Err() != nil {
			return "timeout"
		}
		return "network"
	}
	defer response.Body.Close()
	if _, err := io.Copy(io.Discard, io.LimitReader(response.Body, (64<<10)+1)); err != nil {
		return "network"
	}
	switch {
	case response.StatusCode >= 200 && response.StatusCode < 300:
		return "ok"
	case response.StatusCode == 401 || response.StatusCode == 403:
		return "auth"
	default:
		return "upstream"
	}
}

// ParseCNBChargeQuota implements CNB's native charge quota/volume contract.
// Missing resources remain unknown; only the documented omitted frozen-credit
// field defaults to zero. Credits and dev/CI core-hours are distinct buckets.
func ParseCNBChargeQuota(quotaBody, volumeBody []byte, fetchedAt int64) (*AccountUsageSnapshot, error) {
	if len(quotaBody) > 1<<20 || len(volumeBody) > 1<<20 || fetchedAt < 0 {
		return nil, ErrAccountUsageResponse
	}
	var quota, volume map[string]common.RawMessage
	if common.Unmarshal(quotaBody, &quota) != nil || common.Unmarshal(volumeBody, &volume) != nil || quota == nil || volume == nil {
		return nil, ErrAccountUsageResponse
	}
	result := &AccountUsageSnapshot{FetchedAt: fetchedAt}
	for _, source := range []struct {
		field, label, kind, unit string
		divisor                  float64
	}{
		{"credit_in_milli", "CNB credits", "credits", "credits", 1000},
		{"dev_in_sec", "Development core hours", "core_hours", "core_hours", 3600},
		{"ci_in_sec", "CI core hours", "core_hours", "core_hours", 3600},
	} {
		bucket := AccountQuotaBucket{ID: source.field, Label: source.label, Kind: source.kind, Unit: source.unit, State: "unknown"}
		var allowance map[string]common.RawMessage
		if quota[source.field] != nil && common.Unmarshal(quota[source.field], &allowance) != nil {
			return nil, ErrAccountUsageResponse
		}
		var err error
		bucket.Total, err = cnbQuantity(allowance["total"], source.divisor)
		if err != nil {
			return nil, err
		}
		bucket.Used, err = cnbQuantity(volume[source.field], source.divisor)
		if err != nil {
			return nil, err
		}
		bucket.Frozen, err = cnbQuantity(volume["freeze_"+source.field], source.divisor)
		if err != nil {
			return nil, err
		}
		if source.kind == "credits" && volume["freeze_"+source.field] == nil {
			zero := 0.0
			bucket.Frozen = &zero
		}
		if bucket.Total != nil && bucket.Used != nil {
			remaining := max(0, *bucket.Total-*bucket.Used)
			if bucket.Frozen != nil {
				remaining = max(0, remaining-*bucket.Frozen)
			}
			bucket.Remaining, bucket.State = &remaining, "known"
		} else if bucket.Total != nil || bucket.Used != nil {
			bucket.State = "partial"
		}
		if source.kind == "credits" && (bucket.Total == nil || bucket.Used == nil) {
			return nil, ErrAccountUsageResponse
		}
		result.QuotaBuckets = append(result.QuotaBuckets, bucket)
	}
	return result, nil
}

func cnbQuantity(raw common.RawMessage, divisor float64) (*float64, error) {
	if raw == nil {
		return nil, nil
	}
	text := string(raw)
	if common.GetJsonType(raw) == "string" {
		if common.Unmarshal(raw, &text) != nil || strings.TrimSpace(text) == "" {
			return nil, ErrAccountUsageResponse
		}
	} else if common.GetJsonType(raw) != "number" {
		return nil, ErrAccountUsageResponse
	}
	value, err := strconv.ParseFloat(text, 64)
	if err != nil || math.IsNaN(value) || math.IsInf(value, 0) || value < 0 {
		return nil, ErrAccountUsageResponse
	}
	value /= divisor
	return &value, nil
}

// ParseCNBQuotaSnapshot accepts only the native, fixed-label bucket projection.
// It does not render arbitrary cached text or permit secret-bearing labels.
func ParseCNBQuotaSnapshot(body []byte, fetchedAt int64) (*AccountUsageSnapshot, error) {
	if len(body) == 0 || len(body) > 24000 || fetchedAt < 0 {
		return nil, ErrAccountUsageResponse
	}
	var snapshot AccountUsageSnapshot
	if common.Unmarshal(body, &snapshot) != nil || snapshot.ErrorClass != "" || len(snapshot.QuotaBuckets) != 3 {
		return nil, ErrAccountUsageResponse
	}
	for i, expected := range []struct{ id, label, kind, unit string }{
		{"credit_in_milli", "CNB credits", "credits", "credits"},
		{"dev_in_sec", "Development core hours", "core_hours", "core_hours"},
		{"ci_in_sec", "CI core hours", "core_hours", "core_hours"},
	} {
		bucket := &snapshot.QuotaBuckets[i]
		if bucket.ID != expected.id || bucket.Label != expected.label || bucket.Kind != expected.kind || bucket.Unit != expected.unit ||
			(bucket.State != "known" && bucket.State != "partial" && bucket.State != "unknown") {
			return nil, ErrAccountUsageResponse
		}
		for _, value := range []*float64{bucket.Total, bucket.Used, bucket.Remaining, bucket.Frozen} {
			if value != nil && (math.IsNaN(*value) || math.IsInf(*value, 0) || *value < 0) {
				return nil, ErrAccountUsageResponse
			}
		}
		if bucket.State == "unknown" {
			bucket.Total, bucket.Used, bucket.Remaining, bucket.Frozen = nil, nil, nil, nil
		}
		bucket.Utilization, bucket.ResetAt, bucket.ExpiresAt = nil, nil, nil
	}
	return &AccountUsageSnapshot{FetchedAt: fetchedAt, QuotaBuckets: snapshot.QuotaBuckets}, nil
}

func RefreshCNBAccountQuota(ctx context.Context, account *model.Account) (*AccountUsageSnapshot, error) {
	info, err := account.CNBOrganizationInfo()
	if err != nil {
		return nil, err
	}
	values, err := account.OpenCredentials()
	if err != nil {
		return nil, err
	}
	token := accountCredentialText(values, "cnbToken")
	if token == "" {
		var nested map[string]common.RawMessage
		_ = common.Unmarshal(values["secrets"], &nested)
		token = accountCredentialText(nested, "pat")
	}
	snapshot := &AccountUsageSnapshot{FetchedAt: time.Now().Unix()}
	if account.ProxyId != nil || accountHasPendingProxy(account) {
		snapshot.ErrorClass, snapshot.Message = "proxy", "Account proxy is unavailable"
	} else if token == "" || strings.ContainsAny(token, "\r\n") {
		snapshot.ErrorClass, snapshot.Message = "auth", "Access token is required"
	} else {
		var bodies [][]byte
		defer func() {
			for _, body := range bodies {
				clear(body)
			}
		}()
		for _, resource := range []string{"quota", "volume"} {
			request, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.cnb.cool/"+info.Org+"/-/charge/"+resource, nil)
			if err != nil {
				return nil, model.ErrAccountCNBQuotaUnavailable
			}
			request.Header.Set("Authorization", "Bearer "+token)
			request.Header.Set("Accept", "application/json")
			response, err := cnbHTTPClient().Do(request)
			if err != nil {
				snapshot.ErrorClass, snapshot.Message = "network", "Failed to fetch account usage"
				break
			}
			body, readErr := io.ReadAll(io.LimitReader(response.Body, (1<<20)+1))
			_ = response.Body.Close()
			bodies = append(bodies, body)
			if readErr != nil || len(body) > 1<<20 || response.StatusCode < 200 || response.StatusCode >= 300 {
				snapshot.ErrorClass, snapshot.Message = "upstream", "Failed to fetch account usage"
				break
			}
		}
		if snapshot.ErrorClass == "" && len(bodies) == 2 {
			parsed, parseErr := ParseCNBChargeQuota(bodies[0], bodies[1], snapshot.FetchedAt)
			if parseErr != nil {
				snapshot.ErrorClass, snapshot.Message = "response", ErrAccountUsageResponse.Error()
			} else {
				snapshot = parsed
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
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
