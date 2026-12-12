package model

import (
	"context"
	"errors"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// Audit clear fence.
//
// The audit sink and the audit outbox can live in different databases, so a
// clear cannot make an already-queued event disappear by deleting rows: the
// delivery worker would write it back into the fresh generation. Timestamps
// cannot express that boundary either, because next_attempt_at moves and
// created_at is a wall clock that jumps.
//
// The boundary is the outbox primary key, assigned when the obligation is
// enqueued and never changed. The clear stores the highest such id in the chain
// checkpoint metadata, so it is committed by the same transaction that deletes
// the rows, advances the head and writes the tombstone. A failed clear rolls the
// boundary back with everything else, which keeps pending obligations
// deliverable. The value is part of the checkpoint MAC, so it cannot be lowered
// after the fact.
//
// The authoritative check runs inside the delivery transaction after the chain
// lock is taken: an event at or below the waterline belongs to cleared history
// and is refused. No second table and no second read path exists.

// AuditClearWatermark reads the committed boundary from the chain checkpoint.
// Zero means no clear has ever run, so every queued event is still deliverable.
func AuditClearWatermark(ctx context.Context) (int64, error) {
	if LOG_DB == nil {
		return 0, errors.New("log database unavailable")
	}
	return auditClearWatermarkTx(LOG_DB.WithContext(ctx))
}

// auditClearWatermarkTx reads the boundary through the caller's transaction, so
// it sees exactly the committed checkpoint.
func auditClearWatermarkTx(tx *gorm.DB) (int64, error) {
	var checkpoint AuditLog
	err := tx.Select("other").Where("event_id = ?", AuditChainCheckpointEventId).Take(&checkpoint).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	if checkpoint.Other.Chain == nil {
		return 0, nil
	}
	return checkpoint.Other.Chain.OutboxFenceSeq, nil
}

// raiseAuditClearWatermark is the transaction-scoped convenience form used by
// rollback tests. Clear itself passes its already-locked head directly to
// RaiseAuditChainOutboxFence, then seals that same updated head.
func raiseAuditClearWatermark(tx *gorm.DB, boundary int64) error {
	head, err := LockAuditChain(tx)
	if err != nil {
		return err
	}
	return RaiseAuditChainOutboxFence(tx, head, boundary)
}

// auditOutboxBoundaryLocked reads the outbox high-water mark for a clear that
// already holds the checkpoint lock.
//
// Shared store (DB == LOG_DB): the read runs on the caller's log transaction. A
// separate connection would deadlock a single-connection store, and reading on
// the log transaction is also what makes the boundary cover an obligation that
// was enqueued while this clear waited for the lock.
//
// Separate stores: the outbox lives only in the primary database, so this is a
// read-only query there. It cannot join the log transaction, but a primary
// outage must not silently widen the boundary, so a failure aborts the clear.
func auditOutboxBoundaryLocked(tx *gorm.DB) (int64, error) {
	query := tx
	if !auditOutboxSharesLogStore() {
		if DB == nil {
			return 0, errors.New("database unavailable")
		}
		query = DB.WithContext(tx.Statement.Context)
	}
	var highest []int64
	if err := query.Model(&AuditEventOutbox{}).
		Select("COALESCE(MAX(id), 0)").Scan(&highest).Error; err != nil {
		return 0, err
	}
	if len(highest) == 0 {
		return 0, nil
	}
	return highest[0], nil
}

// auditOutboxSharesLogStore reports whether the outbox and the audit sink are the
// same database handle, which decides whether the boundary read can join the
// clear transaction.
func auditOutboxSharesLogStore() bool {
	if DB == nil || LOG_DB == nil {
		return false
	}
	if DB == LOG_DB {
		return true
	}
	mainSQL, mainErr := DB.DB()
	logSQL, logErr := LOG_DB.DB()
	return mainErr == nil && logErr == nil && mainSQL == logSQL
}

// retireAuditOutboxUpToFence marks the fenced obligations delivered. They are
// never deleted, so the outbox keeps one row per audited action, and the
// checkpoint waterline stays authoritative if this bookkeeping never runs.
func retireAuditOutboxUpToFence(tx *gorm.DB, fenceSeq int64) (int64, error) {
	if fenceSeq <= 0 {
		return 0, nil
	}
	result := tx.Model(&AuditEventOutbox{}).
		Where("delivered_at = 0 AND id <= ?", fenceSeq).
		Updates(map[string]any{
			"delivered_at": common.GetTimestamp(), "last_error": SecurityAuditOutboxCleared,
			"lease_token": "", "lease_until": 0,
		})
	return result.RowsAffected, result.Error
}

// RetireAuditOutboxUpToFence is the post-commit bookkeeping form. The boundary
// is already committed, so a failure here only leaves rows for the lazy path.
func RetireAuditOutboxUpToFence(ctx context.Context, fenceSeq int64) (int64, error) {
	if DB == nil || fenceSeq <= 0 {
		return 0, nil
	}
	var retired int64
	err := DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		count, err := retireAuditOutboxUpToFence(tx, fenceSeq)
		retired = count
		return err
	})
	return retired, err
}

// WithAuditOutboxId binds the obligation a delivery is writing, so the sink gate
// can refuse an event the clear already fenced.
func WithAuditOutboxId(ctx context.Context, outboxId int64) context.Context {
	return context.WithValue(ctx, auditOutboxIdKey{}, outboxId)
}

// AuditOutboxIdFromContext reports the bound obligation.
func AuditOutboxIdFromContext(ctx context.Context) (int64, bool) {
	id, ok := ctx.Value(auditOutboxIdKey{}).(int64)
	return id, ok && id > 0
}

// auditOutboxIdKey carries the current outbox obligation into the sink write.
type auditOutboxIdKey struct{}

// ErrAuditEventCleared reports a delivery refused by the clear boundary. The
// worker retires the obligation instead of retrying it.
var ErrAuditEventCleared = errors.New("audit event belongs to cleared history")
