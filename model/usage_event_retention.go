package model

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
)

// UsageStatisticsVerificationReason is a value-free advisory outcome. None of
// these outcomes authorizes deletion, imports facts or installs a lineage.
type UsageStatisticsVerificationReason string

const (
	UsageStatisticsVerificationVerified              UsageStatisticsVerificationReason = "verified"
	UsageStatisticsVerificationLineageNotInstalled   UsageStatisticsVerificationReason = "lineage_not_installed"
	UsageStatisticsVerificationRowProofBlocked       UsageStatisticsVerificationReason = "row_proof_blocked"
	UsageStatisticsVerificationSourceChanged         UsageStatisticsVerificationReason = "source_changed"
	UsageStatisticsVerificationClickHouseUnsupported UsageStatisticsVerificationReason = "clickhouse_cleanup_unsupported"
	UsageStatisticsVerificationQueryFailed           UsageStatisticsVerificationReason = "query_failed"
	UsageStatisticsVerificationCancelled             UsageStatisticsVerificationReason = "cancelled"
	UsageStatisticsVerificationInvalidTarget         UsageStatisticsVerificationReason = "invalid_target_timestamp"
	UsageStatisticsVerificationStateUpdateFailed     UsageStatisticsVerificationReason = "state_update_failed"
)

// UsageStatisticsVerificationState contains only source metadata and physical
// consume/refund row counts. Checked counts attempted proofs, not inferred work.
// A nil target selects all retained numeric rows; a positive target is exclusive.
type UsageStatisticsVerificationState struct {
	SourceKind      string `json:"source_kind"`
	ObservedAt      int64  `json:"observed_at"`
	TargetTimestamp *int64 `json:"target_timestamp"`
	MinTimestamp    *int64 `json:"min_timestamp"`
	MaxTimestamp    *int64 `json:"max_timestamp"`
	Total           int64  `json:"total"`
	Checked         int64  `json:"checked"`
	Verified        int64  `json:"verified"`
	Blocked         int64  `json:"blocked"`
	Progress        int    `json:"progress"`
}

type UsageStatisticsVerificationResult struct {
	UsageStatisticsVerificationState
	ScanComplete        bool                              `json:"scan_complete"`
	SnapshotVerified    bool                              `json:"snapshot_verified"`
	SourceChanged       bool                              `json:"source_changed"`
	CleanupSupported    bool                              `json:"cleanup_supported"`
	ActivationInstalled bool                              `json:"activation_installed"`
	ReasonCode          UsageStatisticsVerificationReason `json:"reason_code"`
	FullHistoryCoverage UsageCoverageStatus               `json:"full_history_coverage"`
}

// The relational watermark is private to this observation and never persisted
// as a reusable cleanup token. Extent/count comparisons detect some mutations,
// not same-extent payload edits or every concurrent delete/insert combination.
type usageRetentionExtent struct {
	Total         int64
	MinTimestamp  sql.NullInt64
	MaxTimestamp  sql.NullInt64
	HighWatermark int64
}

func readUsageRetentionExtent(ctx context.Context, source *gorm.DB, target *int64, relational bool) (usageRetentionExtent, error) {
	var extent usageRetentionExtent
	columns := "COUNT(*) AS total, MIN(created_at) AS min_timestamp, MAX(created_at) AS max_timestamp"
	if relational {
		columns += ", COALESCE(MAX(id), 0) AS high_watermark"
	}
	query := source.WithContext(ctx).Model(&Log{}).Where("type IN ?", []int{LogTypeConsume, LogTypeRefund})
	if target != nil {
		query = query.Where("created_at < ?", *target)
	}
	if err := query.Select(columns).Scan(&extent).Error; err != nil {
		return usageRetentionExtent{}, err
	}
	if extent.Total == 0 {
		// ClickHouse min/max on an empty non-nullable column can return zero.
		extent.MinTimestamp, extent.MaxTimestamp = sql.NullInt64{}, sql.NullInt64{}
	}
	return extent, nil
}

// The exact row verifier can intentionally collapse failed prerequisite reads
// into not-ready. Observe its SQL failures independently so a transient read
// failure cannot become a successful advisory scan of supposedly blocked rows.
// Trace never evaluates the SQL callback or retains SQL/source values.
type usageRetentionProofQueries struct {
	gormlogger.Interface
	err error
}

func (queries *usageRetentionProofQueries) Trace(_ context.Context, _ time.Time, _ func() (string, int64), err error) {
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		queries.err = err
	}
}

// usageRetentionProofBlocked distinguishes missing/conflicting evidence from
// storage failures wrapped together with a not-ready error by the row verifier.
func usageRetentionProofBlocked(err error) bool {
	if joined, ok := err.(interface{ Unwrap() []error }); ok {
		for _, cause := range joined.Unwrap() {
			if !usageRetentionProofBlocked(cause) {
				return false
			}
		}
		return true
	}
	if wrapped, ok := err.(interface{ Unwrap() error }); ok {
		return usageRetentionProofBlocked(wrapped.Unwrap())
	}
	switch err {
	case ErrUsageStatisticsNotReady, ErrUsageBackfillManifestConflict, ErrUsageEventInvalid,
		ErrUsageEventIdentityConflict, ErrUsageEventPayloadConflict, ErrUsageEventStateConflict,
		ErrUsageEventNotReady, ErrUsageEventNotFound, gorm.ErrRecordNotFound:
		return true
	default:
		return false
	}
}

// VerifyRetainedUsageLogs observes one bounded-memory retained numeric set. It
// reuses the exact nonmutating cleanup proof and its installed-lineage gate,
// without holding a transaction across stores or claiming a distributed snapshot.
// Cleanup must still recheck every row under its own locks. The report callback
// is synchronous; its failure aborts the scan rather than publishing success.
func VerifyRetainedUsageLogs(ctx context.Context, targetTimestamp *int64, report func(UsageStatisticsVerificationState) error) (result UsageStatisticsVerificationResult, err error) {
	result.SourceKind = "unknown"
	result.ObservedAt = common.GetTimestamp()
	result.FullHistoryCoverage = UsageCoverageUnknown
	result.ReasonCode = UsageStatisticsVerificationQueryFailed
	if targetTimestamp != nil {
		target := *targetTimestamp
		result.TargetTimestamp = &target
		if target <= 0 {
			result.ReasonCode = UsageStatisticsVerificationInvalidTarget
			return result, ErrUsageEventInvalid
		}
	}
	defer func() {
		if err != nil {
			result.SnapshotVerified = false
			if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				result.ReasonCode = UsageStatisticsVerificationCancelled
			}
		}
	}()
	if ctx == nil || LOG_DB == nil || DB == nil {
		return result, ErrUsageEventInvalid
	}
	if err := ctx.Err(); err != nil {
		return result, err
	}
	source, primary := LOG_DB, DB.WithContext(ctx)
	relational := source.Dialector.Name() != "clickhouse" && !common.UsingLogDatabase(common.DatabaseTypeClickHouse)
	result.SourceKind = "relational"
	if !relational {
		result.SourceKind = "clickhouse"
	}
	result.CleanupSupported = relational
	initial, err := readUsageRetentionExtent(ctx, source, result.TargetTimestamp, relational)
	if err != nil {
		return result, err
	}
	result.Total = initial.Total
	if initial.MinTimestamp.Valid {
		value := initial.MinTimestamp.Int64
		result.MinTimestamp = &value
	}
	if initial.MaxTimestamp.Valid {
		value := initial.MaxTimestamp.Int64
		result.MaxTimestamp = &value
	}
	if report != nil {
		if err := report(result.UsageStatisticsVerificationState); err != nil {
			result.ReasonCode = UsageStatisticsVerificationStateUpdateFailed
			return result, err
		}
	}
	lineage, err := getUsageReadLineage(primary)
	if err != nil {
		return result, err
	}
	result.ActivationInstalled = lineage.IncludeLegacyQuotaData
	if err := ctx.Err(); err != nil {
		return result, err
	}
	if !relational {
		result.Blocked = result.Total
		result.ReasonCode = UsageStatisticsVerificationClickHouseUnsupported
		return result, nil
	}
	if !result.ActivationInstalled {
		result.Blocked = result.Total
		result.ReasonCode = UsageStatisticsVerificationLineageNotInstalled
		return result, nil
	}

	proofQueries := &usageRetentionProofQueries{Interface: gormlogger.Discard}
	proofDB := primary.Session(&gorm.Session{Logger: proofQueries})
	var lastID int
	for result.Checked < result.Total {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		var rows []Log
		query := source.WithContext(ctx).Select("id", "user_id", "created_at", "type", "username", "token_name", "model_name", "quota", "prompt_tokens", "completion_tokens", "channel_id", "token_id", "group", "request_id", "upstream_request_id", "other").
			Where("type IN ? AND id > ? AND id <= ?", []int{LogTypeConsume, LogTypeRefund}, lastID, initial.HighWatermark)
		if result.TargetTimestamp != nil {
			query = query.Where("created_at < ?", *result.TargetTimestamp)
		}
		if err := query.Order("id").Limit(int(min(int64(usageEventBackfillBatchLimit), result.Total-result.Checked))).Find(&rows).Error; err != nil {
			return result, err
		}
		if len(rows) == 0 {
			break
		}
		for _, row := range rows {
			if err := ctx.Err(); err != nil {
				return result, err
			}
			proofQueries.err = nil
			proofErr := verifyUsageLogDeletion(proofDB, row)
			result.Checked++
			if err := ctx.Err(); err != nil {
				return result, err
			}
			if proofQueries.err != nil {
				return result, proofQueries.err
			}
			if proofErr == nil {
				result.Verified++
			} else if usageRetentionProofBlocked(proofErr) {
				result.Blocked++
			} else {
				return result, proofErr
			}
			lastID = row.Id
		}
		result.Progress = min(99, int(float64(result.Checked)/float64(result.Total)*100))
		if report != nil {
			if err := report(result.UsageStatisticsVerificationState); err != nil {
				result.ReasonCode = UsageStatisticsVerificationStateUpdateFailed
				return result, err
			}
		}
	}
	final, err := readUsageRetentionExtent(ctx, source, result.TargetTimestamp, true)
	if err != nil {
		return result, err
	}
	if err := ctx.Err(); err != nil {
		return result, err
	}
	result.ScanComplete = result.Checked == result.Total
	result.SourceChanged = initial != final || !result.ScanComplete
	result.SnapshotVerified = result.ScanComplete && result.Blocked == 0 && !result.SourceChanged
	switch {
	case result.SourceChanged:
		result.ReasonCode = UsageStatisticsVerificationSourceChanged
	case result.Blocked > 0:
		result.ReasonCode = UsageStatisticsVerificationRowProofBlocked
	default:
		result.ReasonCode = UsageStatisticsVerificationVerified
	}
	if result.ScanComplete {
		result.Progress = 100
	}
	return result, nil
}
