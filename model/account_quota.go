package model

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
)

var ErrAccountQuotaProtection = fmt.Errorf("%w: quota protection", ErrAccountInvalid)

// AccountQuotaProtection configures one provider-native quota bucket. Extra may
// hold one object or an array under quota_protection for multi-window plans.
type AccountQuotaProtection struct {
	BucketID    string   `json:"bucket_id"`
	Unit        string   `json:"unit"`
	PauseBelow  float64  `json:"pause_below"`
	ResumeAbove *float64 `json:"resume_above,omitempty"`
}

// AccountQuotaBucket preserves unknown versus a known zero, native units and
// reset time. It is scheduler/presentation data, never gateway billing usage.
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
	ResetAt     int64    `json:"reset_at,omitempty"`
	ExpiresAt   int64    `json:"expires_at,omitempty"`
}

// AccountQuotaSample is constructed by the host parser. Policy identity is not
// provider input and is never read from an untrusted upstream JSON property.
type AccountQuotaSample struct {
	FetchedAt         int64
	PolicyFingerprint string
	ErrorClass        string
	Buckets           []AccountQuotaBucket
	PreviousFetchedAt int64
	PreviousBuckets   []AccountQuotaBucket
}

type AccountQuotaAction string

const (
	AccountQuotaNoChange     AccountQuotaAction = ""
	AccountQuotaPause        AccountQuotaAction = "pause"
	AccountQuotaResume       AccountQuotaAction = "resume"
	MaxAccountQuotaLimit                        = 1_000_000_000_000
	AccountQuotaSampleMaxAge                    = 5 * time.Minute
)

// AccountQuotaProtectionsFor validates a single object or multi-window list.
// Missing or [] disables protection; null or missing thresholds are invalid.
func AccountQuotaProtectionsFor(account *Account) ([]AccountQuotaProtection, error) {
	if account == nil || account.Extra == "" {
		return nil, nil
	}
	var extra map[string]common.RawMessage
	if common.UnmarshalJsonStr(account.Extra, &extra) != nil || extra == nil {
		return nil, ErrAccountInvalid
	}
	raw, exists := extra["quota_protection"]
	if !exists {
		return nil, nil
	}
	values := []common.RawMessage{raw}
	if common.GetJsonType(raw) == "array" {
		if common.Unmarshal(raw, &values) != nil || values == nil {
			return nil, ErrAccountQuotaProtection
		}
	} else if common.GetJsonType(raw) != "object" {
		return nil, ErrAccountQuotaProtection
	}
	if len(values) > 16 {
		return nil, ErrAccountQuotaProtection
	}
	policies := make([]AccountQuotaProtection, 0, len(values))
	for _, encoded := range values {
		var fields map[string]common.RawMessage
		var policy AccountQuotaProtection
		if common.Unmarshal(encoded, &fields) != nil || fields == nil || common.Unmarshal(encoded, &policy) != nil ||
			common.GetJsonType(fields["pause_below"]) != "number" {
			return nil, ErrAccountQuotaProtection
		}
		for field := range fields {
			if !slices.Contains([]string{"bucket_id", "unit", "pause_below", "resume_above"}, field) {
				return nil, ErrAccountQuotaProtection
			}
		}
		if resume, present := fields["resume_above"]; present && common.GetJsonType(resume) != "number" {
			return nil, ErrAccountQuotaProtection
		}
		if policy.BucketID == "" || len(policy.BucketID) > 128 || strings.TrimSpace(policy.BucketID) != policy.BucketID ||
			policy.Unit == "" || len(policy.Unit) > 32 || strings.TrimSpace(policy.Unit) != policy.Unit ||
			!utf8.ValidString(policy.BucketID) || !utf8.ValidString(policy.Unit) ||
			strings.ContainsFunc(policy.BucketID, unicode.IsControl) || strings.ContainsFunc(policy.Unit, unicode.IsControl) ||
			math.IsNaN(policy.PauseBelow) || math.IsInf(policy.PauseBelow, 0) || policy.PauseBelow < 0 || policy.PauseBelow > MaxAccountQuotaLimit ||
			policy.ResumeAbove != nil && (math.IsNaN(*policy.ResumeAbove) || math.IsInf(*policy.ResumeAbove, 0) || *policy.ResumeAbove < policy.PauseBelow || *policy.ResumeAbove > MaxAccountQuotaLimit) ||
			policy.Unit == "percent" && (policy.PauseBelow > 100 || policy.ResumeAbove != nil && *policy.ResumeAbove > 100) {
			return nil, ErrAccountQuotaProtection
		}
		if slices.ContainsFunc(policies, func(previous AccountQuotaProtection) bool { return previous.BucketID == policy.BucketID }) {
			return nil, ErrAccountQuotaProtection
		}
		policies = append(policies, policy)
	}
	slices.SortFunc(policies, func(left, right AccountQuotaProtection) int { return strings.Compare(left.BucketID, right.BucketID) })
	return policies, nil
}

// AccountQuotaPolicyFingerprint includes a revision to fence an A -> B -> A
// policy change, while canonical JSON avoids invalidating whitespace-only edits.
func AccountQuotaPolicyFingerprint(account *Account) string {
	policies, err := AccountQuotaProtectionsFor(account)
	if err != nil || len(policies) == 0 {
		return ""
	}
	encoded, err := common.Marshal(policies)
	if err != nil {
		return ""
	}
	hash := sha256.Sum256(encoded)
	return strconv.FormatInt(account.QuotaPolicyRevision, 10) + ":" + hex.EncodeToString(hash[:])
}

// EvaluateAccountQuotaProtection pauses on any configured low bucket. Recovery
// requires every configured bucket to be known and recovered. A failed/stale
// sample or a pre-reset balance cannot fabricate a zero or authorize resume.
func EvaluateAccountQuotaProtection(account *Account, sample AccountQuotaSample, now time.Time) (AccountQuotaAction, error) {
	policies, err := AccountQuotaProtectionsFor(account)
	if err != nil {
		return AccountQuotaNoChange, err
	}
	paused := account != nil && account.QuotaPaused
	if len(policies) == 0 {
		if paused {
			return AccountQuotaResume, nil
		}
		return AccountQuotaNoChange, nil
	}
	if sample.ErrorClass != "" || sample.PolicyFingerprint == "" || sample.PolicyFingerprint != AccountQuotaPolicyFingerprint(account) ||
		sample.FetchedAt <= 0 || sample.FetchedAt > now.Unix() || now.Unix()-sample.FetchedAt > int64(AccountQuotaSampleMaxAge/time.Second) {
		return AccountQuotaNoChange, nil
	}
	resetBuckets := map[string]bool(nil)
	expiredEvidence := map[string]bool(nil)
	if paused && sample.PreviousFetchedAt > 0 && sample.PreviousFetchedAt == account.UsageFetchedAt {
		resetBuckets = accountQuotaWindowResets(
			policies, sample.PreviousBuckets, sample.PreviousFetchedAt, sample.Buckets, sample.FetchedAt,
		)
		expiredEvidence = accountQuotaExpiredEvidence(sample.PreviousBuckets, sample.FetchedAt)
	}
	allRecovered := true
	for _, policy := range policies {
		var bucket *AccountQuotaBucket
		for i := range sample.Buckets {
			if sample.Buckets[i].ID == policy.BucketID {
				if bucket != nil {
					bucket = nil
					break
				}
				bucket = &sample.Buckets[i]
			}
		}
		if bucket == nil || bucket.Unit != policy.Unit || bucket.ResetAt < 0 || bucket.ExpiresAt < 0 ||
			bucket.ExpiresAt > 0 && bucket.ExpiresAt <= now.Unix() {
			allRecovered = false
			continue
		}
		if bucket.State == "unlimited" {
			continue
		}
		if bucket.State != "known" {
			allRecovered = false
			continue
		}
		remaining := bucket.Remaining
		if bucket.Kind == "rolling_percent" {
			if policy.Unit != "percent" || bucket.Utilization == nil || math.IsNaN(*bucket.Utilization) || math.IsInf(*bucket.Utilization, 0) || *bucket.Utilization < 0 || *bucket.Utilization > 100 {
				allRecovered = false
				continue
			}
			value := max(0.0, 100-*bucket.Utilization)
			remaining = &value
		}
		if remaining == nil || math.IsNaN(*remaining) || math.IsInf(*remaining, 0) || *remaining < 0 || *remaining > MaxAccountQuotaLimit {
			allRecovered = false
			continue
		}
		if resetBuckets[policy.BucketID] {
			if *remaining <= 0 {
				allRecovered = false
			}
			continue
		}
		// A prior observation whose reported expiry has already passed cannot
		// authorize resume on its own; the next fresh sample resumes normally.
		if expiredEvidence[policy.BucketID] {
			allRecovered = false
			continue
		}
		if !paused && *remaining < policy.PauseBelow {
			return AccountQuotaPause, nil
		}
		resumeAbove := policy.PauseBelow
		if policy.ResumeAbove != nil {
			resumeAbove = *policy.ResumeAbove
		}
		if *remaining <= resumeAbove {
			allRecovered = false
		}
	}
	if paused && allRecovered {
		return AccountQuotaResume, nil
	}
	return AccountQuotaNoChange, nil
}

// ListQuotaPausedAccountIDs returns one bounded page of active, schedulable
// accounts awaiting a quota observation. The background task uses an ID cursor
// so an early account with a persistent upstream failure cannot starve later rows.
func ListQuotaPausedAccountIDs(ctx context.Context, afterID, limit int) ([]int, error) {
	ids := make([]int, 0, min(max(limit, 1), 100))
	err := DB.WithContext(ctx).Model(&Account{}).
		Where("id > ? AND quota_paused = ? AND status = ? AND schedulable = ? AND ((platform = ? AND type IN ?) OR (platform = ? AND type = ?))",
			max(afterID, 0), true, "active", true, "anthropic", []string{"oauth", "setup-token"}, "openai", "oauth").
		Order("id asc").Limit(min(max(limit, 1), 100)).Pluck("id", &ids).Error
	if err != nil {
		return nil, ErrAccountStorage
	}
	return ids, nil
}

// AccountStaleUsageCursor is one row of the stale-usage queue: its id and the
// usage time that ordered it, so the background task pages with a
// (usage_fetched_at, id) cursor instead of re-reading the whole table.
type AccountStaleUsageCursor struct {
	Id             int
	UsageFetchedAt int64
}

// ListStaleUsageAccountIDs returns one bounded page of active accounts whose
// usage was last read before the given time, the longest unread first, so a
// new account leads. Rows strictly after the (afterFetchedAt, afterID) cursor
// are returned, plus rows never read at all (usage_fetched_at = 0): a brand
// new account sorts before any cursor, and a failed first read keeps a zero
// usage time only when even the error could not be stored, which the next
// page retries. Accounts behind a proxy stay out: their usage is never read
// around the proxy.
func ListStaleUsageAccountIDs(ctx context.Context, before, afterFetchedAt int64, afterID, limit int) ([]AccountStaleUsageCursor, error) {
	rows := make([]AccountStaleUsageCursor, 0, min(max(limit, 1), 1000))
	err := DB.WithContext(ctx).Model(&Account{}).
		Select("id", "usage_fetched_at").
		Where("status = ? AND proxy_id IS NULL AND usage_fetched_at < ? AND (usage_fetched_at = 0 OR usage_fetched_at > ? OR (usage_fetched_at = ? AND id > ?)) AND ((platform = ? AND type IN ?) OR (platform = ? AND type = ?) OR platform = ?)",
			"active", before, max(afterFetchedAt, 0), max(afterFetchedAt, 0), max(afterID, 0), "anthropic", []string{"oauth", "setup-token"}, "openai", "oauth", "cnb").
		Order("usage_fetched_at asc, id asc").Limit(min(max(limit, 1), 1000)).Find(&rows).Error
	if err != nil {
		return nil, ErrAccountStorage
	}
	return rows, nil
}

// HasStaleUsageAccount reports whether any active account has never had its
// usage read. It is the existence check behind queueing a refresh run now; a
// full list would read ids it never uses.
func HasStaleUsageAccount(ctx context.Context) (bool, error) {
	rows, err := ListStaleUsageAccountIDs(ctx, 1, 0, 0, 1)
	if err != nil {
		return false, err
	}
	return len(rows) > 0, nil
}

// accountQuotaExpiredEvidence lists buckets whose stored observation reported an
// expiry that the current observation has already passed. Such a bucket cannot
// prove that the remaining balance belongs to the window being resumed.
func accountQuotaExpiredEvidence(previousBuckets []AccountQuotaBucket, currentFetchedAt int64) map[string]bool {
	expired := make(map[string]bool, len(previousBuckets))
	for _, bucket := range previousBuckets {
		if bucket.ExpiresAt > 0 && bucket.ExpiresAt <= currentFetchedAt {
			expired[bucket.ID] = true
		}
	}
	return expired
}

// accountQuotaWindowResets only trusts a previously stored known sample which
// observed a future reset time. A failed or stale new fetch cannot fabricate
// recovery, and one window reset does not erase another window's low balance.
func accountQuotaWindowResets(
	policies []AccountQuotaProtection,
	previousBuckets []AccountQuotaBucket,
	previousFetchedAt int64,
	currentBuckets []AccountQuotaBucket,
	currentFetchedAt int64,
) map[string]bool {
	resetBuckets := make(map[string]bool)
	if len(policies) == 0 || len(previousBuckets) == 0 || len(currentBuckets) == 0 || previousFetchedAt <= 0 || previousFetchedAt >= currentFetchedAt {
		return resetBuckets
	}
	for _, policy := range policies {
		var previous, current *AccountQuotaBucket
		for i := range previousBuckets {
			if previousBuckets[i].ID == policy.BucketID {
				if previous != nil {
					previous = nil
					break
				}
				previous = &previousBuckets[i]
			}
		}
		for i := range currentBuckets {
			if currentBuckets[i].ID == policy.BucketID {
				if current != nil {
					current = nil
					break
				}
				current = &currentBuckets[i]
			}
		}
		if previous == nil || current == nil || previous.Unit != policy.Unit || current.Unit != policy.Unit ||
			previous.State != "known" || current.State != "known" || previous.ResetAt <= previousFetchedAt ||
			previous.ResetAt > currentFetchedAt || current.ResetAt <= currentFetchedAt || current.ResetAt <= previous.ResetAt {
			continue
		}
		// Zero means the provider does not expose an expiry. A reported expiry
		// that has passed by the current observation cannot prove that this
		// bucket crossed into a newer window.
		if previous.ExpiresAt > 0 && previous.ExpiresAt <= currentFetchedAt ||
			current.ExpiresAt > 0 && current.ExpiresAt <= currentFetchedAt {
			continue
		}
		resetBuckets[policy.BucketID] = true
	}
	return resetBuckets
}
