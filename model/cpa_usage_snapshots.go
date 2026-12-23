package model

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/logger"
)

// CPACredentialUsageSnapshot keeps the last successful usage numbers for one
// CPA (source, auth_index) identity so a refresh survives a process restart or
// another node. Only the projected usage JSON is stored: never provider
// tokens, management keys or raw upstream bodies.
type CPACredentialUsageSnapshot struct {
	Id        int    `gorm:"primaryKey" json:"-"`
	SourceID  int    `gorm:"not null;uniqueIndex:idx_cpa_credential_usage_identity,priority:1;index" json:"source_id"`
	AuthIndex string `gorm:"type:varchar(128);not null" json:"auth_index"`
	// Hash the exact bytes so case-insensitive MySQL collations cannot merge
	// distinct auth indices. Identity remains (source_id, auth_index).
	AuthIndexHash string `gorm:"type:varchar(64);not null;uniqueIndex:idx_cpa_credential_usage_identity,priority:2" json:"-"`
	// SourceRevision records which source revision produced this row. Rows from
	// a superseded revision are never served and late writers are rejected.
	SourceRevision string `gorm:"type:varchar(64);index" json:"-"`
	Provider       string `gorm:"type:varchar(64)" json:"provider"`
	UsageJSON      string `gorm:"type:text" json:"-"`
	FetchedAt      int64  `json:"fetched_at"`
	ErrorCode      string `gorm:"type:varchar(64)" json:"error_code"`
	ErrorAt        int64  `json:"error_at"`
	UpdatedAt      int64  `json:"updated_at"`
	// LastAttemptAt is when a refresh cycle last examined this row. It orders
	// the refresh queue so a row whose cycle was skipped or failed rotates to
	// the back instead of blocking the batch head forever. Display fields keep
	// their own meaning: this column never changes usage, fetched_at or errors.
	LastAttemptAt int64 `gorm:"not null;default:0;index" json:"-"`
}

func (CPACredentialUsageSnapshot) TableName() string { return "cpa_credential_usage_snapshot" }

// CPAUsageAuthIndexHash hashes the exact auth index bytes for the identity key.
func CPAUsageAuthIndexHash(authIndex string) string {
	digest := sha256.Sum256([]byte(authIndex))
	return hex.EncodeToString(digest[:])
}

// CPAUsageSnapshotWrite is one refresh outcome: a success carries UsageJSON and
// FetchedAt, a failure carries only ErrorCode and ErrorAt. A failed write keeps
// the previous successful usage untouched.
type CPAUsageSnapshotWrite struct {
	SourceID  int
	AuthIndex string
	Provider  string
	Revision  string
	UsageJSON string
	FetchedAt int64
	ErrorCode string
	ErrorAt   int64
}

type CPAUsageRefreshCandidate struct {
	SourceID  int
	Revision  string
	AuthIndex string
	Provider  string
	ErrorCode string
	ErrorAt   int64
	FetchedAt int64
	// SnapshotID is the snapshot row id, stable within one cycle and used as
	// the cursor so a cycle that stopped at its deadline resumes where it left
	// off instead of re-examining the rows it already touched.
	SnapshotID int
}

// SaveCPAUsageSnapshot writes one snapshot only if the source still carries the
// revision that produced it. It returns false when the revision was superseded.
func SaveCPAUsageSnapshot(ctx context.Context, database *gorm.DB, write CPAUsageSnapshotWrite) (bool, error) {
	if database == nil {
		return false, ErrAccountStorage
	}
	if write.SourceID <= 0 || write.AuthIndex == "" || len(write.AuthIndex) > 128 || !utf8.ValidString(write.AuthIndex) ||
		strings.ContainsAny(write.AuthIndex, "/\\\x00\r\n") {
		return false, ErrAccountInvalid
	}
	if write.ErrorCode == "" && write.UsageJSON == "" {
		return false, ErrAccountInvalid
	}
	written := false
	err := database.WithContext(ctx).Session(&gorm.Session{Logger: logger.Discard}).Transaction(func(tx *gorm.DB) error {
		if tx.Dialector.Name() == "sqlite" {
			// Upgrade a deferred SQLite transaction to a writer before reading so a
			// concurrent revision bump serializes through busy_timeout.
			if err := tx.Model(&CPASource{}).Where("id = ?", write.SourceID).UpdateColumn("updated_time", gorm.Expr("updated_time")).Error; err != nil {
				return ErrAccountStorage
			}
		}
		var source CPASource
		if err := lockForUpdate(tx).Select("id", "revision").First(&source, write.SourceID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrCPASourceNotFound
			}
			return ErrAccountStorage
		}
		if source.Revision != write.Revision {
			return nil
		}
		now := time.Now().Unix()
		row := CPACredentialUsageSnapshot{
			SourceID:       write.SourceID,
			AuthIndex:      write.AuthIndex,
			AuthIndexHash:  CPAUsageAuthIndexHash(write.AuthIndex),
			SourceRevision: write.Revision,
			Provider:       write.Provider,
			UpdatedAt:      now,
		}
		assignments := map[string]any{
			"source_revision": write.Revision,
			"provider":        write.Provider,
			"updated_at":      now,
		}
		if write.ErrorCode != "" {
			row.ErrorCode, row.ErrorAt = write.ErrorCode, write.ErrorAt
			assignments["error_code"] = write.ErrorCode
			assignments["error_at"] = write.ErrorAt
		} else {
			row.UsageJSON, row.FetchedAt = write.UsageJSON, write.FetchedAt
			assignments["usage_json"] = write.UsageJSON
			assignments["fetched_at"] = write.FetchedAt
			assignments["error_code"] = ""
			assignments["error_at"] = int64(0)
		}
		if err := tx.Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "source_id"}, {Name: "auth_index_hash"}},
			DoUpdates: clause.Assignments(assignments),
		}).Create(&row).Error; err != nil {
			return ErrAccountStorage
		}
		written = true
		return nil
	})
	if err != nil {
		return false, err
	}
	return written, nil
}

// GetCPAUsageSnapshots returns the rows produced under the given source
// revision. A different revision returns an empty map: superseded rows are
// never served.
func GetCPAUsageSnapshots(ctx context.Context, database *gorm.DB, sourceID int, revision string) (map[string]*CPACredentialUsageSnapshot, error) {
	result := map[string]*CPACredentialUsageSnapshot{}
	if database == nil {
		return nil, ErrAccountStorage
	}
	if sourceID <= 0 || revision == "" {
		return result, nil
	}
	var rows []CPACredentialUsageSnapshot
	err := database.WithContext(ctx).Session(&gorm.Session{Logger: logger.Discard}).
		Where("source_id = ? AND source_revision = ?", sourceID, revision).
		Order("id ASC").Find(&rows).Error
	if err != nil {
		return nil, ErrAccountStorage
	}
	for index := range rows {
		row := rows[index]
		result[row.AuthIndex] = &row
	}
	return result, nil
}

// GetCPAUsageSnapshotsByRevision returns rows of one revision without a source
// filter. Legacy single-source deployments read the CPA options gate revision,
// which the migrated source copied verbatim, so the gate and its snapshots stay
// one identity. Revisions are per-source UUIDs and never collide across sources.
func GetCPAUsageSnapshotsByRevision(ctx context.Context, database *gorm.DB, revision string) (map[string]*CPACredentialUsageSnapshot, error) {
	result := map[string]*CPACredentialUsageSnapshot{}
	if database == nil {
		return nil, ErrAccountStorage
	}
	if revision == "" {
		return result, nil
	}
	var rows []CPACredentialUsageSnapshot
	err := database.WithContext(ctx).Session(&gorm.Session{Logger: logger.Discard}).
		Where("source_revision = ?", revision).Order("id ASC").Limit(5000).Find(&rows).Error
	if err != nil {
		return nil, ErrAccountStorage
	}
	for index := range rows {
		row := rows[index]
		result[row.AuthIndex] = &row
	}
	return result, nil
}

// GetCPAUsageSnapshotsByRevisions returns every stored snapshot of the given
// sources, keyed by source id then auth index. Used by the legacy list whose
// items carry no source id: each source's current revision is looked up
// separately so no row from a superseded revision can be served.
func GetCPAUsageSnapshotsByRevisions(ctx context.Context, database *gorm.DB, sourceIDs []int) (map[int]map[string]*CPACredentialUsageSnapshot, error) {
	result := map[int]map[string]*CPACredentialUsageSnapshot{}
	if database == nil {
		return nil, ErrAccountStorage
	}
	if len(sourceIDs) == 0 {
		return result, nil
	}
	type sourceRevision struct {
		Id       int
		Revision string
	}
	var sources []sourceRevision
	err := database.WithContext(ctx).Session(&gorm.Session{Logger: logger.Discard}).
		Table("cpa_sources AS sr").Select("sr.id AS id, sr.revision AS revision").
		Where("sr.id IN ?", sourceIDs).Order("sr.id ASC").Find(&sources).Error
	if err != nil {
		return nil, ErrAccountStorage
	}
	for _, source := range sources {
		if source.Revision == "" {
			continue
		}
		var rows []CPACredentialUsageSnapshot
		err := database.WithContext(ctx).Session(&gorm.Session{Logger: logger.Discard}).
			Where("source_id = ? AND source_revision = ?", source.Id, source.Revision).Order("id ASC").Find(&rows).Error
		if err != nil {
			return nil, ErrAccountStorage
		}
		byAuth := map[string]*CPACredentialUsageSnapshot{}
		for index := range rows {
			row := rows[index]
			byAuth[row.AuthIndex] = &row
		}
		result[source.Id] = byAuth
	}
	return result, nil
}

// ListCPAUsageSourcesWithRefreshRows returns the enabled sources that already
// have at least one usage snapshot row. It lets the scheduler enqueue a manual
// refresh right after a source is added instead of waiting for the fixed
// cadence. A source without rows has nothing to refresh yet; the per-source
// init path creates its rows.
func ListCPAUsageSourcesWithRefreshRows(ctx context.Context, database *gorm.DB) ([]int, error) {
	if database == nil {
		return nil, ErrAccountStorage
	}
	var ids []int
	err := database.WithContext(ctx).Session(&gorm.Session{Logger: logger.Discard}).
		Table("cpa_credential_usage_snapshot AS s").
		Select("DISTINCT s.source_id AS source_id").
		Joins("JOIN cpa_sources AS sr ON sr.id = s.source_id").
		Where("sr.enabled = ?", true).
		Order("s.source_id ASC").Pluck("source_id", &ids).Error
	if err != nil {
		return nil, ErrAccountStorage
	}
	return ids, nil
}

// ListCPAUsageRefreshCandidates returns enabled-source rows that are stale,
// errored, or have an older revision than their source. Ordering by
// last_attempt_at keeps a bounded batch moving: rows a cycle already examined
// rotate behind rows nobody looked at yet, even when that cycle skipped them or
// failed before writing anything.
func ListCPAUsageRefreshCandidates(ctx context.Context, database *gorm.DB, cutoff int64, limit int) ([]CPAUsageRefreshCandidate, error) {
	return ListCPAUsageRefreshCandidatesAfter(ctx, database, cutoff, limit, 0)
}

// ListCPAUsageRefreshCandidatesAfter is ListCPAUsageRefreshCandidates starting
// after one snapshot id. A cycle that ran out of time before finishing its
// batch pins the last id it examined as the cursor, and the next cycle resumes
// from there with the cursor row first. The cursor and ordering are stable
// because snapshot rows are only updated in place and never re-keyed.
func ListCPAUsageRefreshCandidatesAfter(ctx context.Context, database *gorm.DB, cutoff int64, limit int, afterSnapshotID int) ([]CPAUsageRefreshCandidate, error) {
	if database == nil {
		return nil, ErrAccountStorage
	}
	limit = max(1, min(limit, 1000))
	type joinedRow struct {
		Id             int
		SourceID       int
		Revision       string
		AuthIndex      string
		Provider       string
		ErrorCode      string
		ErrorAt        int64
		FetchedAt      int64
		SourceRevision string
	}
	query := database.WithContext(ctx).Session(&gorm.Session{Logger: logger.Discard}).
		Table("cpa_credential_usage_snapshot AS s").
		Select("s.id AS id, s.source_id AS source_id, sr.revision AS revision, s.auth_index AS auth_index, s.provider AS provider, s.error_code AS error_code, s.error_at AS error_at, s.fetched_at AS fetched_at, s.source_revision AS source_revision").
		Joins("JOIN cpa_sources AS sr ON sr.id = s.source_id").
		Where("sr.enabled = ? AND (s.fetched_at < ? OR s.error_at >= ? OR s.source_revision <> sr.revision)", true, cutoff, cutoff)
	if afterSnapshotID > 0 {
		query = query.Where("s.id > ?", afterSnapshotID)
	}
	var rows []joinedRow
	if err := query.Order("s.last_attempt_at ASC, s.id ASC").Limit(limit).Scan(&rows).Error; err != nil {
		return nil, ErrAccountStorage
	}
	candidates := make([]CPAUsageRefreshCandidate, 0, len(rows))
	for _, row := range rows {
		candidates = append(candidates, CPAUsageRefreshCandidate{
			SourceID: row.SourceID, Revision: row.Revision, AuthIndex: row.AuthIndex, Provider: row.Provider,
			ErrorCode: row.ErrorCode, ErrorAt: row.ErrorAt, FetchedAt: row.FetchedAt, SnapshotID: row.Id,
		})
	}
	return candidates, nil
}

// ListCPAUsageRefreshCursorRowID returns the snapshot id that follows the last
// examined row within one candidate batch. It is what a cycle pins as its resume
// cursor when it had to stop early. Passing zero candidates or the batch tail
// returns zero so the next cycle starts from the beginning.
func CPAUsageRefreshNextCursor(candidates []CPAUsageRefreshCandidate, examinedThrough int) int {
	if len(candidates) == 0 || examinedThrough <= 0 {
		return 0
	}
	if examinedThrough >= len(candidates) {
		return 0
	}
	return candidates[examinedThrough-1].SnapshotID
}

// DeleteCPAUsageSnapshotsForSourceTx removes every snapshot of one source inside
// the caller's deletion transaction.
func DeleteCPAUsageSnapshotsForSourceTx(tx *gorm.DB, sourceID int) error {
	if sourceID <= 0 {
		return ErrAccountInvalid
	}
	return tx.Where("source_id = ?", sourceID).Delete(&CPACredentialUsageSnapshot{}).Error
}

// TouchCPAUsageRefreshAttempt records that a refresh cycle examined these
// candidates, whatever the outcome was. It touches only the rotation column, so
// a skip or a management failure never disturbs the usage, fetched_at or error
// fields the browser reads.
func TouchCPAUsageRefreshAttempt(ctx context.Context, database *gorm.DB, candidates []CPAUsageRefreshCandidate) error {
	if database == nil {
		return ErrAccountStorage
	}
	if len(candidates) == 0 {
		return nil
	}
	now := time.Now().Unix()
	bySource := make(map[int][]string, len(candidates))
	for _, candidate := range candidates {
		bySource[candidate.SourceID] = append(bySource[candidate.SourceID], CPAUsageAuthIndexHash(candidate.AuthIndex))
	}
	err := database.WithContext(ctx).Session(&gorm.Session{Logger: logger.Discard}).Transaction(func(tx *gorm.DB) error {
		for sourceID, hashes := range bySource {
			if err := tx.Model(&CPACredentialUsageSnapshot{}).
				Where("source_id = ? AND auth_index_hash IN ?", sourceID, hashes).
				UpdateColumn("last_attempt_at", now).Error; err != nil {
				return ErrAccountStorage
			}
		}
		return nil
	})
	if err != nil {
		return ErrAccountStorage
	}
	return nil
}

// AccountPatch is the validated set of fields a batch edit may change. Only
// supplied fields are applied; absent fields leave the account untouched.
type AccountPatch struct {
	Status         *string  `json:"status"`
	Priority       *int     `json:"priority"`
	Weight         *uint    `json:"weight"`
	Concurrency    *int     `json:"concurrency"`
	RateMultiplier *float64 `json:"rate_multiplier"`
	ProxyID        *int     `json:"proxy_id"`
}

// Validate exposes the shared batch patch validation to the controller.
func (patch AccountPatch) Validate() error { return patch.validate() }

func (patch AccountPatch) validate() error {
	if patch.Status == nil && patch.Priority == nil && patch.Weight == nil && patch.Concurrency == nil && patch.RateMultiplier == nil && patch.ProxyID == nil {
		return ErrAccountInvalid
	}
	if patch.Status != nil && !slices.Contains([]string{"active", "disabled", "error"}, *patch.Status) {
		return ErrAccountInvalid
	}
	if patch.Priority != nil && *patch.Priority < 0 {
		return ErrAccountInvalid
	}
	if patch.Weight != nil && *patch.Weight > MaxAccountWeight {
		return ErrAccountInvalid
	}
	if patch.Concurrency != nil && *patch.Concurrency < 0 {
		return ErrAccountInvalid
	}
	if patch.RateMultiplier != nil && (*patch.RateMultiplier < 0 || *patch.RateMultiplier != *patch.RateMultiplier || *patch.RateMultiplier > 1e18) {
		return ErrAccountInvalid
	}
	if patch.ProxyID != nil && *patch.ProxyID < 0 {
		return ErrAccountInvalid
	}
	return nil
}

func (patch AccountPatch) input() AccountInput {
	// A non-zero proxy id is bound by SetAccountProxyTx on the same transaction;
	// AccountInput.applyInput deliberately rejects it. Only an explicit unbind
	// (0) travels through the shared single-edit path.
	var proxyID *int
	if patch.ProxyID != nil && *patch.ProxyID == 0 {
		proxyID = patch.ProxyID
	}
	return AccountInput{
		Status: patch.Status, Priority: patch.Priority, Weight: patch.Weight,
		Concurrency: patch.Concurrency, RateMultiplier: patch.RateMultiplier, ProxyId: proxyID,
	}
}

type AccountPatchResult struct {
	ID      int    `json:"id"`
	Success bool   `json:"success"`
	Message string `json:"message"`
}

// BatchUpdateAccounts applies one validated patch to each account in its own
// transaction using the same single-edit validation and proxy binding path. A
// per-account failure does not stop the remaining accounts. An invalid patch
// fails the whole call before any account is touched.
func BatchUpdateAccounts(ctx context.Context, ids []int, patch AccountPatch, databases ...*gorm.DB) ([]AccountPatchResult, error) {
	if err := patch.validate(); err != nil {
		return nil, err
	}
	database := DB
	if len(databases) > 0 && databases[0] != nil {
		database = databases[0]
	}
	if database == nil {
		return nil, ErrAccountStorage
	}
	if len(ids) == 0 || len(ids) > 100 {
		return nil, ErrAccountInvalid
	}
	results := make([]AccountPatchResult, 0, len(ids))
	for _, id := range ids {
		if id <= 0 {
			results = append(results, AccountPatchResult{ID: id, Success: false, Message: "Account was not found"})
			continue
		}
		result := AccountPatchResult{ID: id, Success: true}
		err := database.WithContext(ctx).Session(&gorm.Session{Logger: logger.Discard}).Transaction(func(tx *gorm.DB) error {
			if _, err := updateAccountTx(tx, id, patch.input()); err != nil {
				return err
			}
			if patch.ProxyID != nil && *patch.ProxyID > 0 {
				if err := SetAccountProxyTx(tx, id, patch.ProxyID); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			result.Success = false
			switch {
			case errors.Is(err, gorm.ErrRecordNotFound), errors.Is(err, ErrAccountMetadataNotFound):
				result.Message = "Account was not found"
			case errors.Is(err, ErrAccountInvalid):
				result.Message = "Invalid account data"
			default:
				result.Message = "Account storage is unavailable"
			}
		}
		results = append(results, result)
	}
	return results, nil
}
