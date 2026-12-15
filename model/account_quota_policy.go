package model

import (
	"context"
	"errors"
	"math"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

const (
	AccountQuotaStateActive = "active"
	AccountQuotaStatePaused = "quota_paused"

	maxAccountQuotaRules = 32
	// Keep fully escaped rule labels within MySQL TEXT's byte capacity.
	maxAccountQuotaRulesJSON = 48000
	maxAccountQuotaValue     = 1e15
)

// AccountQuotaRule compares remaining quota in the bucket's native unit. The
// canonical percent unit uses 0..100, not a fraction or a billing multiplier.
type AccountQuotaRule struct {
	BucketID    string   `json:"bucket_id"`
	Unit        string   `json:"unit"`
	PauseBelow  float64  `json:"pause_below"`
	ResumeAbove *float64 `json:"resume_above,omitempty"`
}

// AccountQuotaObservation is an internal, server-projected usage fact. Only a
// known remaining value can prove recovery; missing values never mean zero.
type AccountQuotaObservation struct {
	BucketID  string   `json:"bucket_id"`
	Unit      string   `json:"unit"`
	State     string   `json:"state"`
	Remaining *float64 `json:"remaining,omitempty"`
	ResetAt   *int64   `json:"reset_at,omitempty"`
}

// AccountQuotaPolicy is orthogonal to Account.Status and Account.Schedulable.
// Active means only that quota protection is not paused, never that the account
// is eligible. Revision fences every committed edit and observation, not time.
type AccountQuotaPolicy struct {
	AccountID      int    `gorm:"primaryKey;autoIncrement:false" json:"account_id"`
	Rules          string `gorm:"type:text;not null" json:"rules"`
	Revision       string `gorm:"type:varchar(64);not null" json:"revision"`
	State          string `gorm:"type:varchar(20);not null" json:"state"`
	UsageFetchedAt int64  `gorm:"not null" json:"usage_fetched_at"`
	PausedAt       int64  `gorm:"not null" json:"paused_at"`
	UpdatedAt      int64  `gorm:"not null;autoUpdateTime:false" json:"updated_at"`
}

func validAccountQuotaLabel(value string, maxBytes int) bool {
	if len(value) == 0 || len(value) > maxBytes || !utf8.ValidString(value) || strings.TrimSpace(value) == "" {
		return false
	}
	for _, character := range value {
		if unicode.IsControl(character) {
			return false
		}
	}
	return true
}

func validAccountQuotaQuantity(value float64, unit string) bool {
	limit := float64(maxAccountQuotaValue)
	if unit == "percent" {
		limit = 100
	}
	return !math.IsNaN(value) && !math.IsInf(value, 0) && value >= 0 && value <= limit
}

func validateAccountQuotaRules(rules []AccountQuotaRule) error {
	if len(rules) > maxAccountQuotaRules {
		return ErrAccountInvalid
	}
	seen := make(map[string]struct{}, len(rules))
	for _, rule := range rules {
		if !validAccountQuotaLabel(rule.BucketID, 128) || !validAccountQuotaLabel(rule.Unit, 32) ||
			!validAccountQuotaQuantity(rule.PauseBelow, rule.Unit) {
			return ErrAccountInvalid
		}
		if _, duplicate := seen[rule.BucketID]; duplicate {
			return ErrAccountInvalid
		}
		seen[rule.BucketID] = struct{}{}
		if rule.ResumeAbove != nil && (!validAccountQuotaQuantity(*rule.ResumeAbove, rule.Unit) || *rule.ResumeAbove < rule.PauseBelow) {
			return ErrAccountInvalid
		}
	}
	return nil
}

// EvaluateAccountQuotaPolicy is the shared pure domain evaluator used by both
// persistence and the service facade. Invalid input returns the prior state.
// A reset in the past requests a fresh observation, never timer-based recovery.
func EvaluateAccountQuotaPolicy(rules []AccountQuotaRule, observations []AccountQuotaObservation, paused bool, now time.Time) (state string, err error) {
	state = AccountQuotaStateActive
	if paused {
		state = AccountQuotaStatePaused
	}
	if err := validateAccountQuotaRules(rules); err != nil {
		return state, err
	}
	buckets := make(map[string]AccountQuotaObservation, len(observations))
	for _, observation := range observations {
		if !validAccountQuotaLabel(observation.BucketID, 128) || !validAccountQuotaLabel(observation.Unit, 32) ||
			observation.Remaining != nil && !validAccountQuotaQuantity(*observation.Remaining, observation.Unit) ||
			observation.ResetAt != nil && *observation.ResetAt < 0 {
			return state, ErrAccountInvalid
		}
		switch observation.State {
		case "known", "unknown", "partial", "error", "missing":
		default:
			return state, ErrAccountInvalid
		}
		if _, duplicate := buckets[observation.BucketID]; duplicate {
			return state, ErrAccountInvalid
		}
		buckets[observation.BucketID] = observation
	}

	pause := false
	// No rules is not evidence that an already paused account has recovered.
	allAbove := len(rules) > 0
	for _, rule := range rules {
		observation, found := buckets[rule.BucketID]
		if !found || observation.Unit != rule.Unit || observation.State != "known" || observation.Remaining == nil {
			allAbove = false
			continue
		}
		if *observation.Remaining < rule.PauseBelow {
			pause = true
		}
		resumeAbove := rule.PauseBelow
		if rule.ResumeAbove != nil {
			resumeAbove = *rule.ResumeAbove
		}
		if *observation.Remaining <= resumeAbove || observation.ResetAt != nil && *observation.ResetAt <= now.Unix() {
			allAbove = false
		}
	}
	if pause {
		return AccountQuotaStatePaused, nil
	}
	if allAbove {
		return AccountQuotaStateActive, nil
	}
	return state, nil
}

// readAccountQuotaPolicy uses the caller's connection and lock scope. A missing
// table or invalid stored policy is an error, not an unconfigured healthy policy.
func readAccountQuotaPolicy(store *gorm.DB, accountID int) (*AccountQuotaPolicy, []AccountQuotaRule, error) {
	var policy AccountQuotaPolicy
	err := store.Where("account_id = ?", accountID).Take(&policy).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return &AccountQuotaPolicy{AccountID: accountID, Rules: "[]", State: AccountQuotaStateActive}, []AccountQuotaRule{}, nil
	}
	if err != nil {
		return nil, nil, ErrAccountStorage
	}
	if policy.AccountID != accountID || policy.Revision == "" || len(policy.Revision) > 64 ||
		policy.State != AccountQuotaStateActive && policy.State != AccountQuotaStatePaused ||
		policy.UsageFetchedAt < 0 || policy.PausedAt < 0 || policy.UpdatedAt < 0 ||
		len(policy.Rules) == 0 || len(policy.Rules) > maxAccountQuotaRulesJSON || common.GetJsonType(common.RawMessage(policy.Rules)) != "array" {
		return nil, nil, ErrAccountStorage
	}
	var rules []AccountQuotaRule
	if common.UnmarshalJsonStr(policy.Rules, &rules) != nil || validateAccountQuotaRules(rules) != nil {
		return nil, nil, ErrAccountStorage
	}
	return &policy, rules, nil
}

// lockAccountQuotaOwner serializes even the first policy insert with all other
// account mutations. SQLite obtains its writer before any snapshot read, without
// changing any Account row, including with deferred-transaction DSNs.
func lockAccountQuotaOwner(tx *gorm.DB, accountID int) (*Account, error) {
	if common.UsingMainDatabase(common.DatabaseTypeSQLite) {
		if tx.Model(&Account{}).Where("1 = 0").UpdateColumn("id", gorm.Expr("id")).Error != nil {
			return nil, ErrAccountStorage
		}
	}
	var account Account
	if err := lockForUpdate(tx).First(&account, accountID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrAccountConflict
		}
		return nil, ErrAccountStorage
	}
	return &account, nil
}

// GetAccountQuotaPolicy returns an unpersisted empty-revision default when the
// policy is absent. It does not establish existence or eligibility of an account.
func GetAccountQuotaPolicy(ctx context.Context, accountID int) (*AccountQuotaPolicy, error) {
	if accountID <= 0 {
		return nil, ErrAccountInvalid
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if DB == nil {
		return nil, ErrAccountStorage
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	policy, _, err := readAccountQuotaPolicy(DB.WithContext(ctx).Session(&gorm.Session{Logger: logger.Discard}), accountID)
	if err != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return nil, err
	}
	return policy, nil
}

// SetAccountQuotaPolicy creates only with a blank expected revision, otherwise
// compares the exact nonce under the owning account lock. Editing rules preserves
// quota pause state; neither old usage nor removing a rule proves recovery.
func SetAccountQuotaPolicy(ctx context.Context, accountID int, expectedRevision string, rules []AccountQuotaRule, audit AuditEventDraft) (*AccountQuotaPolicy, error) {
	if accountID <= 0 || len(expectedRevision) > 64 {
		return nil, ErrAccountInvalid
	}
	if err := validateAccountQuotaRules(rules); err != nil {
		return nil, err
	}
	if rules == nil {
		rules = []AccountQuotaRule{}
	}
	encoded, err := common.Marshal(rules)
	if err != nil || len(encoded) > maxAccountQuotaRulesJSON {
		return nil, ErrAccountInvalid
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if DB == nil {
		return nil, ErrAccountStorage
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var saved *AccountQuotaPolicy
	err = DB.WithContext(ctx).Session(&gorm.Session{Logger: logger.Discard}).Transaction(func(tx *gorm.DB) error {
		if _, err := lockAccountQuotaOwner(tx, accountID); err != nil {
			return err
		}
		policy, _, err := readAccountQuotaPolicy(lockForUpdate(tx), accountID)
		if err != nil {
			return err
		}
		if policy.Revision != expectedRevision {
			return ErrAccountConflict
		}
		creating := policy.Revision == ""
		revision, err := common.GenerateRandomCharsKey(32)
		if err != nil {
			return ErrAccountStorage
		}
		policy.Rules, policy.Revision, policy.UpdatedAt = string(encoded), revision, time.Now().Unix()
		if creating {
			if tx.Create(policy).Error != nil {
				return ErrAccountStorage
			}
		} else {
			result := tx.Model(&AccountQuotaPolicy{}).Where("account_id = ?", accountID).Updates(map[string]any{
				"rules": policy.Rules, "revision": policy.Revision, "updated_at": policy.UpdatedAt,
			})
			if result.Error != nil {
				return ErrAccountStorage
			}
			if result.RowsAffected != 1 {
				return ErrAccountConflict
			}
		}
		// The draft is already a secret-free actor/target snapshot. Never add
		// source credentials, arbitrary rule labels or upstream data to it.
		if _, err := EnqueueAuditEventTx(tx, audit, policy.UpdatedAt); err != nil {
			return ErrAccountStorage
		}
		saved = policy
		return nil
	})
	if err != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if errors.Is(err, ErrAccountConflict) {
			return nil, ErrAccountConflict
		}
		return nil, ErrAccountStorage
	}
	return saved, nil
}

// ApplyAccountQuotaObservation accepts only the exact source account and policy
// snapshot. Every accepted observation advances the nonce, even in the same Unix
// second or without a state transition, so a competing old fetch cannot recover a
// newer pause. It never writes the Account usage cache or manual eligibility.
func ApplyAccountQuotaObservation(ctx context.Context, expected *Account, policyRevision string, observations []AccountQuotaObservation, fetchedAt int64) (*AccountQuotaPolicy, error) {
	if expected == nil || expected.Id <= 0 || expected.Credentials == "" || len(policyRevision) > 64 || fetchedAt < 0 {
		return nil, ErrAccountInvalid
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if DB == nil {
		return nil, ErrAccountStorage
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var saved *AccountQuotaPolicy
	err := DB.WithContext(ctx).Session(&gorm.Session{Logger: logger.Discard}).Transaction(func(tx *gorm.DB) error {
		account, err := lockAccountQuotaOwner(tx, expected.Id)
		if err != nil {
			return err
		}
		// Compare source bytes in Go, not MySQL's collated TEXT equality.
		if account.Credentials != expected.Credentials || account.Platform != expected.Platform || account.Type != expected.Type ||
			account.ImportData != expected.ImportData || (account.ProxyId == nil) != (expected.ProxyId == nil) ||
			account.ProxyId != nil && *account.ProxyId != *expected.ProxyId ||
			account.UsageSnapshot != expected.UsageSnapshot || account.UsageFetchedAt != expected.UsageFetchedAt || fetchedAt < account.UsageFetchedAt {
			return ErrAccountConflict
		}
		policy, rules, err := readAccountQuotaPolicy(lockForUpdate(tx), expected.Id)
		if err != nil {
			return err
		}
		if policy.Revision == "" || policy.Revision != policyRevision || fetchedAt < policy.UsageFetchedAt {
			return ErrAccountConflict
		}
		now := time.Now()
		state, err := EvaluateAccountQuotaPolicy(rules, observations, policy.State == AccountQuotaStatePaused, now)
		if err != nil {
			return err
		}
		revision, err := common.GenerateRandomCharsKey(32)
		if err != nil {
			return ErrAccountStorage
		}
		if state == AccountQuotaStatePaused && policy.State != AccountQuotaStatePaused {
			policy.PausedAt = now.Unix()
		} else if state == AccountQuotaStateActive {
			policy.PausedAt = 0
		}
		policy.State, policy.Revision = state, revision
		policy.UsageFetchedAt, policy.UpdatedAt = fetchedAt, now.Unix()
		result := tx.Model(&AccountQuotaPolicy{}).Where("account_id = ?", expected.Id).Updates(map[string]any{
			"state": policy.State, "revision": policy.Revision, "usage_fetched_at": policy.UsageFetchedAt,
			"paused_at": policy.PausedAt, "updated_at": policy.UpdatedAt,
		})
		if result.Error != nil {
			return ErrAccountStorage
		}
		if result.RowsAffected != 1 {
			return ErrAccountConflict
		}
		saved = policy
		return nil
	})
	if err != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		switch {
		case errors.Is(err, ErrAccountConflict):
			return nil, ErrAccountConflict
		case errors.Is(err, ErrAccountInvalid):
			return nil, ErrAccountInvalid
		default:
			return nil, ErrAccountStorage
		}
	}
	return saved, nil
}
