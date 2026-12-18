package model

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// C3 suspicion/auto-ban and C4 global pre-hash list. Both tables live in the
// primary database: a ban must reach every node on the next request, and a
// pre-hash hit must be decided without consulting a possibly stale cache.
//
// Nothing here stores request content. The pre-hash table keeps a
// domain-separated digest and bounded metadata only; the interception evidence
// for a blocked request stays in the usage-log administrator steps that the
// security audit center already reads.

const (
	// PrehashSourceAutomatic admits a hash from a confirmed self-contained
	// violation. PrehashSourceRoot admits one an operator confirmed by hand.
	PrehashSourceAutomatic = "auto"
	PrehashSourceRoot      = "root"

	// PrehashMaxHashLength bounds the digest column. SHA-256 hex is 64.
	PrehashMaxHashLength = 64
	// PrehashMaxCategoryLength bounds the stored verdict category.
	PrehashMaxCategoryLength = 64
	// PrehashMaxListPageSize bounds one page of the console list.
	PrehashMaxListPageSize = 200
	// PrehashDefaultListPageSize is the console page size when none is asked.
	PrehashDefaultListPageSize = 50
	// PrehashPreviewRunes is the number of runes the console sees of a stored
	// sample. The sample itself is never the full message.
	PrehashPreviewRunes = 64
)

// SecurityAuditSuspicion is the running C3 suspicion state for one user. Score
// accumulates over a sliding window of the configured length; the window
// restarts when more than that length passed since the last finding.
type SecurityAuditSuspicion struct {
	UserID              int    `gorm:"primaryKey;autoIncrement:false"`
	Username            string `gorm:"type:varchar(191)"`
	Score               int64
	ConfirmedViolations int
	WindowStartedAt     int64 `gorm:"index"`
	LastSeen            int64 `gorm:"index"`
}

// SecurityAuditBan is the durable record of one automatic ban. user_id is the
// primary key so a ban is written at most once per user; UnbannedAt records
// the root's decision without deleting the evidence.
type SecurityAuditBan struct {
	UserID       int    `gorm:"primaryKey;autoIncrement:false"`
	Username     string `gorm:"type:varchar(191)"`
	Violations   int
	Score        int64
	Reason       string `gorm:"type:varchar(255)"`
	BannedAt     int64  `gorm:"index"`
	UnbannedAt   int64
	UnbannedByID int
}

// SecurityAuditPrehash is one globally blocked message digest. It stores no
// message body: Preview is a bounded, operator-facing excerpt kept only so a
// list row is recognizable, and it is never used for matching.
type SecurityAuditPrehash struct {
	Hash      string `gorm:"type:varchar(64);primaryKey"`
	UserID    int    `gorm:"index"`
	Category  string `gorm:"type:varchar(64)"`
	Source    string `gorm:"type:varchar(16)"`
	RuneLen   int
	Preview   string `gorm:"type:varchar(255)"`
	CreatedAt int64  `gorm:"index"`
}

// SecurityAuditRiskTables holds the three tables so one call migrates them and
// the startup path stays explicit.
func SecurityAuditRiskTables() []any {
	return []any{&SecurityAuditSuspicion{}, &SecurityAuditBan{}, &SecurityAuditPrehash{}}
}

// MigrateSecurityAuditRisk installs the C3/C4 tables. Each migration is
// additive: existing rows, indexes and constraints of other tables are
// untouched, so running it twice is the normal restart path.
func MigrateSecurityAuditRisk(db *gorm.DB) error {
	if db == nil {
		return nil
	}
	return db.AutoMigrate(SecurityAuditRiskTables()...)
}

// PrehashMinRunes snapshots the configured admission floor. The value is a
// rune count, never a byte count, so a short Chinese acknowledgment cannot
// pass a byte-based floor that assumes Latin text.
func PrehashMinRunes() int {
	return operation_setting.AuditRisk().PrehashMinLength
}

// PrehashDigest is the domain-separated digest of one canonical message. The
// canonical form trims the ends and collapses every internal whitespace run to
// one space, so reformatting the same message cannot evade the list while two
// different messages cannot collide on layout alone.
func PrehashDigest(text string) (string, string) {
	canonical := CanonicalPrehashText(text)
	if canonical == "" {
		return "", ""
	}
	hasher := sha256.New()
	hasher.Write([]byte("prehash:v1\x00"))
	hasher.Write([]byte(canonical))
	return hex.EncodeToString(hasher.Sum(nil)), canonical
}

// CanonicalPrehashText normalizes one message for hashing. It returns an empty
// string for text with no non-space rune.
func CanonicalPrehashText(text string) string {
	text = strings.TrimSpace(text)
	if text == "" || !utf8.ValidString(text) {
		return ""
	}
	var builder strings.Builder
	builder.Grow(len(text))
	space := false
	for _, char := range text {
		if char == ' ' || char == '\t' || char == '\n' || char == '\r' || char == '\f' || char == '\v' {
			space = true
			continue
		}
		if space && builder.Len() > 0 {
			builder.WriteByte(' ')
		}
		space = false
		builder.WriteRune(char)
	}
	return builder.String()
}

// PrehashLanguageNeutralRunes counts characters as an operator perceives them.
// The admission floor is a rune count, never a byte count, so a short Chinese
// acknowledgment cannot pass a byte-based floor.
func PrehashLanguageNeutralRunes(text string) int {
	return utf8.RuneCountInString(CanonicalPrehashText(text))
}

// IsPrehashBlocked reports whether text is already on the global list. The
// lookup is a primary-key read: no cache can hide an entry another node added
// or kept after a delete. A database error is returned so callers can decide;
// the relay treats it as a miss, exactly like an unreadable filter list.
func IsPrehashBlocked(ctx context.Context, text string) (bool, error) {
	hash, _ := PrehashDigest(text)
	if hash == "" {
		return false, nil
	}
	return IsPrehashHashBlocked(ctx, hash)
}

// IsPrehashHashBlocked checks a digest that a caller already computed.
func IsPrehashHashBlocked(ctx context.Context, hash string) (bool, error) {
	if DB == nil || len(hash) != PrehashMaxHashLength {
		return false, nil
	}
	var count int64
	err := DB.WithContext(ctx).Model(&SecurityAuditPrehash{}).Where("hash = ?", hash).Count(&count).Error
	if err != nil {
		return false, err
	}
	return count > 0, nil
}

// PrehashAdmission is the evaluation of one confirmed message against the
// automatic-admission rule. It is separate from the write so the caller can
// report why a message was not added instead of silently dropping it.
type PrehashAdmission struct {
	Digest   string
	Preview  string
	RuneLen  int
	Admitted bool
	Reason   string
}

const (
	PrehashRejectEmpty            = "empty"
	PrehashRejectTooShort         = "too_short"
	PrehashRejectNotSelfContained = "not_self_contained"
	PrehashAdmitAutomatic         = "self_contained"
	PrehashAdmitRoot              = "root_confirmed"
)

// ParseRootPrehashAdmission evaluates operator-confirmed text. Root
// confirmation is the explicit exception the guardrail allows, so it admits any
// non-empty message regardless of the automatic minimum length; the rune count
// is still recorded for the list row.
func ParseRootPrehashAdmission(text string) PrehashAdmission {
	digest, canonical := PrehashDigest(text)
	if digest == "" {
		return PrehashAdmission{Reason: PrehashRejectEmpty}
	}
	return PrehashAdmission{Digest: digest, RuneLen: utf8.RuneCountInString(canonical), Preview: prehashPreview(canonical),
		Admitted: true, Reason: PrehashAdmitRoot}
}

// EvaluatePrehashAdmission decides whether a confirmed violation may enter the
// global list automatically. The guardrail is explicit: only a self-contained
// message above the configured floor qualifies, so a benign acknowledgment in
// a multi-turn abuse conversation can never become a global block.
func EvaluatePrehashAdmission(text string, selfContained bool, minLength int) PrehashAdmission {
	digest, canonical := PrehashDigest(text)
	if digest == "" {
		return PrehashAdmission{Reason: PrehashRejectEmpty}
	}
	result := PrehashAdmission{Digest: digest, RuneLen: utf8.RuneCountInString(canonical), Preview: prehashPreview(canonical)}
	if !selfContained {
		result.Reason = PrehashRejectNotSelfContained
		return result
	}
	if minLength < operation_setting.AuditRiskMinPrehashMinLength {
		minLength = operation_setting.AuditRiskDefaultPrehashMinLength
	}
	if result.RuneLen < minLength {
		result.Reason = PrehashRejectTooShort
		return result
	}
	result.Admitted = true
	result.Reason = PrehashAdmitAutomatic
	return result
}

func prehashPreview(canonical string) string {
	runes := []rune(canonical)
	if len(runes) <= PrehashPreviewRunes {
		return string(runes)
	}
	return string(runes[:PrehashPreviewRunes]) + "…"
}

// AddPrehash stores one digest. Duplicate admission is a no-op so a repeated
// verdict never rewrites the original evidence. source distinguishes an
// operator decision from an automatic one.
func AddPrehash(ctx context.Context, admission PrehashAdmission, source, category string, userID int) error {
	if DB == nil || !admission.Admitted && source != PrehashSourceRoot {
		return nil
	}
	if admission.Digest == "" {
		return nil
	}
	if len(category) > PrehashMaxCategoryLength {
		category = category[:PrehashMaxCategoryLength]
	}
	row := SecurityAuditPrehash{
		Hash: admission.Digest, UserID: userID, Category: category, Source: source,
		RuneLen: admission.RuneLen, Preview: admission.Preview, CreatedAt: common.GetTimestamp(),
	}
	return DB.WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).Create(&row).Error
}

// PrehashQuery selects one page of the console list.
type PrehashQuery struct {
	Source   string
	Category string
	Page     int
	PageSize int
}

// PrehashPage is one page of stored digests plus the total row count.
type PrehashPage struct {
	Items    []SecurityAuditPrehash `json:"items"`
	Total    int64                  `json:"total"`
	Page     int                    `json:"page"`
	PageSize int                    `json:"page_size"`
}

// ListPrehash returns one page of the global list, newest first.
func ListPrehash(ctx context.Context, query PrehashQuery) (PrehashPage, error) {
	page := PrehashPage{Items: []SecurityAuditPrehash{}, Page: max(query.Page, 1), PageSize: query.PageSize}
	if page.PageSize <= 0 || page.PageSize > PrehashMaxListPageSize {
		page.PageSize = PrehashDefaultListPageSize
	}
	if DB == nil {
		return page, ErrSecurityAuditQuery
	}
	db := DB.WithContext(ctx).Model(&SecurityAuditPrehash{})
	if query.Source != "" {
		db = db.Where("source = ?", query.Source)
	}
	if query.Category != "" {
		db = db.Where("category = ?", query.Category)
	}
	if err := db.Count(&page.Total).Error; err != nil {
		return page, err
	}
	err := db.Order("created_at DESC").Order("hash ASC").
		Offset((page.Page - 1) * page.PageSize).Limit(page.PageSize).
		Find(&page.Items).Error
	return page, err
}

// DeletePrehash removes one digest. It reports whether a row existed so the
// caller can audit a real deletion instead of a no-op.
func DeletePrehash(ctx context.Context, hash string) (bool, error) {
	if DB == nil {
		return false, ErrSecurityAuditQuery
	}
	if len(hash) != PrehashMaxHashLength {
		return false, nil
	}
	result := DB.WithContext(ctx).Where("hash = ?", hash).Delete(&SecurityAuditPrehash{})
	return result.RowsAffected > 0, result.Error
}

// ClearPrehash removes every digest and reports how many rows it deleted. The
// caller must have completed the step-up proof before invoking it.
func ClearPrehash(ctx context.Context) (int64, error) {
	if DB == nil {
		return 0, ErrSecurityAuditQuery
	}
	result := DB.WithContext(ctx).Where("1 = 1").Delete(&SecurityAuditPrehash{})
	return result.RowsAffected, result.Error
}

// SuspicionObservation is one confirmed violation reported by the request
// pipeline. It carries no request content: the evidence stays in the usage log
// administrator step this finding came from.
type SuspicionObservation struct {
	UserID   int
	Username string
	Category string
	// SelfContained says the reviewed message stood on its own in the request,
	// which is what C4 requires before a digest may become a global block.
	SelfContained bool
	// Message is the reviewed text. It is used only to compute a digest, and is
	// never stored by this package.
	Message string
}

// SuspicionOutcome is what one observation changed.
type SuspicionOutcome struct {
	Score         int64
	Violations    int
	Banned        bool
	BanCreated    bool
	PrehashAdded  bool
	PrehashReason string
}

// ObserveSuspicion applies one confirmed violation to a user's suspicion state
// and, when the policy allows, bans the user. It is idempotent per observation
// only insofar as it never bans an already banned user; duplicate delivery of
// the same finding would otherwise raise the score twice, so the caller is
// responsible for identifying a finding once (see service.AuditRisk).
func ObserveSuspicion(ctx context.Context, observation SuspicionObservation) (SuspicionOutcome, error) {
	var outcome SuspicionOutcome
	if DB == nil || observation.UserID <= 0 {
		return outcome, nil
	}
	policy := operation_setting.AuditRisk()
	now := common.GetTimestamp()
	err := DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var state SecurityAuditSuspicion
		err := lockForUpdate(tx).Where("user_id = ?", observation.UserID).First(&state).Error
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if errors.Is(err, gorm.ErrRecordNotFound) || now-state.WindowStartedAt >= int64(policy.AutoBanWindowSeconds) {
			state = SecurityAuditSuspicion{UserID: observation.UserID, WindowStartedAt: now}
		}
		state.Username = observation.Username
		state.Score++
		state.ConfirmedViolations++
		state.LastSeen = now
		if err := tx.Clauses(clause.OnConflict{UpdateAll: true}).Create(&state).Error; err != nil {
			return err
		}
		outcome.Score, outcome.Violations = state.Score, state.ConfirmedViolations
		if !policy.AutoBanEnabled || state.ConfirmedViolations < policy.AutoBanThreshold {
			return nil
		}
		var user User
		if err := tx.Select("id", "username", "role", "status").First(&user, observation.UserID).Error; err != nil {
			return err
		}
		// An administrator or root account is never banned by a model verdict;
		// only an enabled account can transition into the banned state.
		if user.Role >= common.RoleAdminUser || user.Status != common.UserStatusEnabled {
			return nil
		}
		ban := SecurityAuditBan{UserID: user.Id, Username: user.Username, Violations: state.ConfirmedViolations,
			Score: state.Score, Reason: observation.Category, BannedAt: now}
		created := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&ban)
		if created.Error != nil {
			return created.Error
		}
		outcome.Banned = true
		outcome.BanCreated = created.RowsAffected > 0
		if !outcome.BanCreated {
			return nil
		}
		if _, err := IncrementUserAuthVersionWithTx(tx, user.Id); err != nil {
			return err
		}
		return tx.Model(&User{}).Where("id = ? AND status = ?", user.Id, common.UserStatusEnabled).
			Update("status", common.UserStatusBanned).Error
	})
	if err != nil {
		return outcome, err
	}
	if outcome.BanCreated {
		if err := PublishUserAuthCache(observation.UserID); err != nil {
			common.SysLog(common.LogText("failed to publish banned user auth cache: %s", err.Error()))
		}
	}
	// C4 admission runs after the suspicion transaction commits. The guardrail
	// is the same for every caller: only a self-contained confirmed message
	// above the configured floor enters the global list, and a digest that is
	// already listed is a no-op rather than a rewrite.
	if admission := EvaluatePrehashAdmission(observation.Message, observation.SelfContained, policy.PrehashMinLength); admission.Digest != "" {
		outcome.PrehashReason = admission.Reason
		if admission.Admitted {
			if addErr := AddPrehash(ctx, admission, PrehashSourceAutomatic, observation.Category, observation.UserID); addErr != nil {
				common.SysLog(common.LogText("failed to add a confirmed message to the pre-hash list: %s", addErr.Error()))
			} else {
				outcome.PrehashAdded = true
			}
		}
	}
	return outcome, nil
}

// SuspicionAccount is one row of the console runtime projection.
type SuspicionAccount struct {
	UserID              int    `json:"user_id"`
	Username            string `json:"username"`
	Score               int64  `json:"score"`
	ConfirmedViolations int    `json:"confirmed_violations"`
	LastSeen            int64  `json:"last_seen"`
}

// BannedAccount is one banned account in the console runtime projection.
type BannedAccount struct {
	UserID     int    `json:"user_id"`
	Username   string `json:"username"`
	BannedAt   int64  `json:"banned_at"`
	Violations int    `json:"violations"`
}

// SuspicionWindowActive returns the accounts whose score is still inside the
// configured window. An expired window contributes nothing to the console: its
// score would otherwise look like current suspicion forever.
func ActiveSuspicionAccounts(ctx context.Context, limit int) ([]SuspicionAccount, error) {
	if DB == nil {
		return []SuspicionAccount{}, nil
	}
	policy := operation_setting.AuditRisk()
	cutoff := common.GetTimestamp() - int64(policy.AutoBanWindowSeconds)
	accounts := []SuspicionAccount{}
	err := DB.WithContext(ctx).Model(&SecurityAuditSuspicion{}).
		Where("last_seen >= ? AND score > 0", cutoff).
		Order("score DESC").Order("last_seen DESC").Limit(limit).
		Find(&accounts).Error
	return accounts, err
}

// ActiveBans lists the accounts a root can unban, newest first.
func ActiveBans(ctx context.Context, limit int) ([]BannedAccount, error) {
	if DB == nil {
		return []BannedAccount{}, nil
	}
	bans := []BannedAccount{}
	err := DB.WithContext(ctx).Model(&SecurityAuditBan{}).
		Where("unbanned_at = 0").
		Order("banned_at DESC").Limit(limit).
		Find(&bans).Error
	return bans, err
}

// activeBanUserIDs returns the ids currently banned by this feature.
func activeBanUserIDs(ctx context.Context) ([]int, error) {
	if DB == nil {
		return nil, nil
	}
	var ids []int
	err := DB.WithContext(ctx).Model(&SecurityAuditBan{}).Where("unbanned_at = 0").Pluck("user_id", &ids).Error
	return ids, err
}

// UnbanUserByRoot restores an automatically banned account. It returns the
// account it unbanned so the caller can write a complete audit record, and
// reports false when the account is not currently banned by this feature.
func UnbanUserByRoot(ctx context.Context, userID, actorID int) (User, bool, error) {
	var user User
	if DB == nil || userID <= 0 {
		return user, false, nil
	}
	now := common.GetTimestamp()
	unbanned := false
	err := DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		result := tx.Model(&SecurityAuditBan{}).
			Where("user_id = ? AND unbanned_at = 0", userID).
			Updates(map[string]any{"unbanned_at": now, "unbanned_by_id": actorID})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			return nil
		}
		if err := tx.Select("id", "username", "role", "status").First(&user, userID).Error; err != nil {
			return err
		}
		if user.Role >= common.RoleAdminUser || user.Status != common.UserStatusBanned {
			// The ban record is kept, but a missing banned status is not this
			// feature's decision to reverse; leave the account untouched.
			return nil
		}
		if _, err := IncrementUserAuthVersionWithTx(tx, userID); err != nil {
			return err
		}
		if err := tx.Model(&User{}).Where("id = ?", userID).Update("status", common.UserStatusEnabled).Error; err != nil {
			return err
		}
		user.Status = common.UserStatusEnabled
		unbanned = true
		return nil
	})
	if err != nil {
		return user, false, err
	}
	if unbanned {
		if err := PublishUserAuthCache(userID); err != nil {
			common.SysLog(common.LogText("failed to publish unbanned user auth cache: %s", err.Error()))
		}
	}
	return user, unbanned, nil
}

// BanExpiredSuspicion is a retention helper: suspicion rows outside the window
// carry no signal. Keeping them would leak "who was ever suspected" forever, so
// a maintenance pass removes them once they are twice the window old.
func PruneExpiredSuspicion(ctx context.Context) (int64, error) {
	if DB == nil {
		return 0, nil
	}
	policy := operation_setting.AuditRisk()
	cutoff := common.GetTimestamp() - 2*int64(policy.AutoBanWindowSeconds)
	result := DB.WithContext(ctx).Where("last_seen < ?", cutoff).Delete(&SecurityAuditSuspicion{})
	return result.RowsAffected, result.Error
}

// ensure time import is used by helpers below
// ReviewSelfContained describes the reviewed message's place in its request.
// Only a request whose user-authored text is that single message qualifies:
// the reviewer then saw the whole user intent, not a fragment of a longer
// conversation whose context changed the meaning.
func ReviewSelfContained(userMessageCount int) bool {
	return userMessageCount == 1
}

// RecordAuditRiskEvent durably records one C3/C4 decision. It is a thin alias
// over the existing management audit path so the controller and the background
// worker share the same guarantee: an event that returns nil is in the
// primary outbox.
func RecordAuditRiskEvent(ctx context.Context, draft AuditEventDraft) error {
	if DB == nil {
		return nil
	}
	_, err := RecordManagementAuditDurable(ctx, draft)
	return err
}

// BanReasonText renders a bounded, secret-free reason for the ban row.
func BanReasonText(category string) string {
	category = strings.TrimSpace(category)
	if category == "" {
		return "confirmed_violation"
	}
	if len(category) > 64 {
		category = category[:64]
	}
	return fmt.Sprintf("confirmed_violation:%s", category)
}
