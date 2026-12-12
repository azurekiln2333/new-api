package model

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// sealSecurityAuditFixture uses one real transaction for the lock and seal.
func sealSecurityAuditFixture(t *testing.T) {
	t.Helper()
	require.NoError(t, DB.Transaction(func(tx *gorm.DB) error {
		head, err := LockAuditChain(tx)
		if err != nil {
			return err
		}
		return SealAuditChainGeneration(tx, head, "test")
	}))
}

// The clear boundary is the committed checkpoint waterline: an obligation at or
// below it can never be delivered afterwards, an obligation above it must be
// delivered, and a failed clear leaves the boundary uncommitted so pending work
// still reaches the sink.
func TestAuditClearWatermarkAcrossDialects(t *testing.T) {
	for _, dialect := range securityAuditDialects() {
		t.Run(dialect, func(t *testing.T) {
			db := securityAuditFixture(t, dialect)
			require.NoError(t, db.AutoMigrate(&AuditEventOutbox{}))
			sealSecurityAuditFixture(t)

			watermark, err := AuditClearWatermark(t.Context())
			require.NoError(t, err)
			assert.Zero(t, watermark, "no clear has run, so nothing is fenced")

			enqueue := func(action string) *AuditEventOutbox {
				event := &AuditEventOutbox{
					EventId: common.NewRequestId(), Category: AuditCategoryOperation, Action: action,
					CreatedAt: common.GetTimestamp(), Success: true, Content: action,
				}
				require.NoError(t, DB.Create(event).Error)
				return event
			}
			old := enqueue("option.update")
			appendSecurityAuditRow(t, AuditLog{
				EventId: "cleared-row", CreatedAt: common.GetTimestamp(),
				Category: AuditCategoryOperation, Action: "option.update", Success: true,
			})

			// A clear that fails after it read the boundary must not commit it:
			// the pending obligation stays deliverable.
			require.ErrorIs(t, DB.Transaction(func(tx *gorm.DB) error {
				if _, err := LockAuditChain(tx); err != nil {
					return err
				}
				require.NoError(t, raiseAuditClearWatermark(tx, old.Id))
				return errForcedClearFailure
			}), errForcedClearFailure)
			watermark, err = AuditClearWatermark(t.Context())
			require.NoError(t, err)
			assert.Zero(t, watermark, "a rolled-back clear publishes nothing")
			require.NoError(t, WriteAuditLogEntry(WithAuditOutboxId(t.Context(), old.Id), AuditLog{
				EventId: old.EventId, Category: old.Category, Action: old.Action,
				CreatedAt: old.CreatedAt, Success: true, Content: old.Content,
			}))

			// A committed clear fences it and removes the cleared row.
			cleared, err := ClearSecurityAuditLogs(t.Context(), SecurityAuditClearRequest{
				Actor: SecurityAuditActor{UserId: 1, Username: "clear-operator", Role: common.RoleRootUser},
			})
			require.NoError(t, err)
			assert.GreaterOrEqual(t, cleared.Deleted, int64(1))
			watermark, err = AuditClearWatermark(t.Context())
			require.NoError(t, err)
			assert.Equal(t, old.Id, watermark, "the boundary is the highest obligation the clear fenced")

			err = WriteAuditLogEntry(WithAuditOutboxId(t.Context(), old.Id), AuditLog{
				EventId: "cleared-redelivery", Category: AuditCategoryOperation, Action: "option.update",
				CreatedAt: common.GetTimestamp(), Success: true,
			})
			require.ErrorIs(t, err, ErrAuditEventCleared)

			// An obligation enqueued after the clear is still delivered.
			fresh := enqueue("option.update")
			require.NoError(t, WriteAuditLogEntry(WithAuditOutboxId(t.Context(), fresh.Id), AuditLog{
				EventId: fresh.EventId, Category: fresh.Category, Action: fresh.Action,
				CreatedAt: fresh.CreatedAt, Success: true, Content: fresh.Content,
			}))

			// A second clear advances the boundary monotonically.
			again, err := ClearSecurityAuditLogs(t.Context(), SecurityAuditClearRequest{
				Actor: SecurityAuditActor{UserId: 1, Username: "clear-operator", Role: common.RoleRootUser},
			})
			require.NoError(t, err)
			assert.GreaterOrEqual(t, again.Deleted, int64(2))
			watermark, err = AuditClearWatermark(t.Context())
			require.NoError(t, err)
			assert.Equal(t, fresh.Id, watermark)
			verification, err := VerifyAuditChain(t.Context())
			require.NoError(t, err)
			assert.True(t, verification.Verifiable, "reason: %s", verification.Reason)
		})
	}
}

var errForcedClearFailure = errors.New("forced clear failure")

// A clear over a shared primary/log database with one connection must not
// deadlock on its own boundary read.
func TestAuditClearOnSharedSingleConnectionStore(t *testing.T) {
	db := securityAuditFixture(t, "sqlite")
	require.NoError(t, db.AutoMigrate(&AuditEventOutbox{}))
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	sealSecurityAuditFixture(t)

	require.NoError(t, DB.Create(&AuditEventOutbox{
		EventId: common.NewRequestId(), Category: AuditCategoryOperation, Action: "option.update",
		CreatedAt: common.GetTimestamp(), Success: true, Content: "pending",
	}).Error)
	appendSecurityAuditRow(t, AuditLog{
		EventId: "shared-store-row", CreatedAt: common.GetTimestamp(),
		Category: AuditCategoryOperation, Action: "option.update", Success: true,
	})

	done := make(chan error, 1)
	go func() {
		_, err := ClearSecurityAuditLogs(t.Context(), SecurityAuditClearRequest{
			Actor: SecurityAuditActor{UserId: 1, Username: "clear-operator", Role: common.RoleRootUser},
		})
		done <- err
	}()
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(10 * time.Second):
		t.Fatal("the clear did not finish on a shared single-connection store")
	}
}

// With a separate log database the boundary still lives in the log store's
// checkpoint, so the sink refuses a fenced obligation without reading the
// primary database from inside the log transaction.
func TestAuditClearWatermarkWithSeparateLogStore(t *testing.T) {
	main := securityAuditFixture(t, "sqlite")
	logDB := newSecurityAuditDatabase(t, "sqlite")
	previousLog := LOG_DB
	LOG_DB = logDB
	t.Cleanup(func() { LOG_DB = previousLog })
	require.NoError(t, logDB.AutoMigrate(&AuditLog{}))
	require.NoError(t, MigrateAuditLogs())
	require.NoError(t, main.AutoMigrate(&AuditEventOutbox{}))

	// The chain lives in the log store, so the seal runs on that database.
	require.NoError(t, logDB.Transaction(func(tx *gorm.DB) error {
		head, err := LockAuditChain(tx)
		if err != nil {
			return err
		}
		return SealAuditChainGeneration(tx, head, "test")
	}))

	event := &AuditEventOutbox{EventId: common.NewRequestId(), Category: AuditCategoryOperation,
		Action: "option.update", CreatedAt: common.GetTimestamp(), Success: true, Content: "pending"}
	require.NoError(t, DB.Create(event).Error)

	cleared, err := ClearSecurityAuditLogs(t.Context(), SecurityAuditClearRequest{
		Actor: SecurityAuditActor{UserId: 1, Username: "clear-operator", Role: common.RoleRootUser},
	})
	require.NoError(t, err)
	assert.Zero(t, cleared.Deleted)

	err = WriteAuditLogEntry(WithAuditOutboxId(t.Context(), event.Id), AuditLog{
		EventId: event.EventId, Category: event.Category, Action: event.Action,
		CreatedAt: event.CreatedAt, Success: true, Content: event.Content,
	})
	require.ErrorIs(t, err, ErrAuditEventCleared, "the waterline is read from the log store, not the primary store")
}

// An obligation enqueued after clear enters its checkpoint locking path must be
// covered by its boundary. Channels enforce the interleaving without sleep or a
// synchronous delivery that deadlocks against the checkpoint being held.
func TestAuditClearCoversObligationEnqueuedWhileWaiting(t *testing.T) {
	for _, dialect := range securityAuditDialects() {
		t.Run(dialect, func(t *testing.T) {
			db := securityAuditFixture(t, dialect)
			require.NoError(t, db.AutoMigrate(&AuditEventOutbox{}))
			// Separate stores let SQLite enqueue while a log transaction is held.
			logDialect := dialect
			if selected := strings.TrimSpace(os.Getenv("TEST_SECURITY_DIALECT")); selected != "" {
				logDialect = selected
			}
			logDB := newSecurityAuditDatabase(t, logDialect)
			LOG_DB = logDB
			common.SetDatabaseTypes(common.MainDatabaseType(), databaseTypeForAuditTest(logDialect))
			require.NoError(t, MigrateAuditLogs())
			require.NoError(t, logDB.Transaction(func(tx *gorm.DB) error {
				head, err := LockAuditChain(tx)
				if err != nil {
					return err
				}
				return SealAuditChainGeneration(tx, head, "test")
			}))
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			entered, proceed := make(chan struct{}), make(chan struct{})
			var once sync.Once
			callbackName := fmt.Sprintf("audit_fence:clear_checkpoint_query_%p", t)
			require.NoError(t, logDB.Callback().Query().Before("gorm:query").Register(callbackName, func(tx *gorm.DB) {
				if tx.Statement.Context.Value(auditFenceClearTestKey{}) != true || tx.Statement.Table != "audit_logs" {
					return
				}
				if _, ok := tx.Statement.Dest.(*AuditLog); !ok {
					return
				}
				once.Do(func() {
					close(entered)
					select {
					case <-proceed:
					case <-ctx.Done():
						tx.AddError(ctx.Err())
					}
				})
			}))
			t.Cleanup(func() { assert.NoError(t, logDB.Callback().Query().Remove(callbackName)) })
			finished := make(chan error, 1)
			go func() {
				_, err := ClearSecurityAuditLogs(context.WithValue(ctx, auditFenceClearTestKey{}, true), SecurityAuditClearRequest{
					Actor: SecurityAuditActor{UserId: 1, Username: "clear-operator", Role: common.RoleRootUser},
				})
				finished <- err
			}()
			select {
			case <-entered:
			case err := <-finished:
				t.Fatalf("clear finished before checkpoint query: %v", err)
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}

			// Enqueue after clear entered the locking path, before its boundary read.
			event := &AuditEventOutbox{EventId: common.NewRequestId(), Category: AuditCategoryOperation,
				Action: "option.update", CreatedAt: common.GetTimestamp(), Success: true, Content: "while waiting"}
			require.NoError(t, db.WithContext(ctx).Create(event).Error)
			close(proceed)
			select {
			case err := <-finished:
				require.NoError(t, err)
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			watermark, err := AuditClearWatermark(ctx)
			require.NoError(t, err)
			assert.GreaterOrEqual(t, watermark, event.Id, "the boundary covers the obligation enqueued while waiting")

			// A redelivery of that obligation stays refused instead of resurrecting it.
			err = WriteAuditLogEntry(WithAuditOutboxId(ctx, event.Id), AuditLog{
				EventId: event.EventId, Category: event.Category, Action: event.Action,
				CreatedAt: event.CreatedAt, Success: true, Content: event.Content,
			})
			require.ErrorIs(t, err, ErrAuditEventCleared)
		})
	}
}

type auditFenceClearTestKey struct{}

func databaseTypeForAuditTest(dialect string) common.DatabaseType {
	switch dialect {
	case "mysql":
		return common.DatabaseTypeMySQL
	case "postgres":
		return common.DatabaseTypePostgreSQL
	default:
		return common.DatabaseTypeSQLite
	}
}

// A clear that fails after it read the boundary must not commit it: the pending
// obligation stays deliverable.
func TestAuditClearRollbackKeepsPendingDeliverable(t *testing.T) {
	db := securityAuditFixture(t, "sqlite")
	require.NoError(t, db.AutoMigrate(&AuditEventOutbox{}))
	sealSecurityAuditFixture(t)

	event := &AuditEventOutbox{EventId: common.NewRequestId(), Category: AuditCategoryOperation,
		Action: "option.update", CreatedAt: common.GetTimestamp(), Success: true, Content: "pending"}
	require.NoError(t, DB.Create(event).Error)

	// Simulate the clear's own transaction: read the boundary, write it, then
	// fail before commit.
	require.ErrorIs(t, DB.Transaction(func(tx *gorm.DB) error {
		if _, err := LockAuditChain(tx); err != nil {
			return err
		}
		require.NoError(t, raiseAuditClearWatermark(tx, event.Id))
		return errForcedClearFailure
	}), errForcedClearFailure)
	watermark, err := AuditClearWatermark(t.Context())
	require.NoError(t, err)
	assert.Zero(t, watermark, "a rolled-back clear publishes nothing")
	require.NoError(t, WriteAuditLogEntry(WithAuditOutboxId(t.Context(), event.Id), AuditLog{
		EventId: event.EventId, Category: event.Category, Action: event.Action,
		CreatedAt: event.CreatedAt, Success: true, Content: event.Content,
	}), "a pending obligation is still deliverable")
}

// A failure while appending the clear tombstone rolls back the actual clear,
// including the checkpoint waterline and the business-row deletion.
func TestSecurityAuditClearFailureRollsBackRowsAndFence(t *testing.T) {
	db := securityAuditFixture(t, "sqlite")
	require.NoError(t, db.AutoMigrate(&AuditEventOutbox{}))
	sealSecurityAuditFixture(t)

	event := &AuditEventOutbox{
		EventId: common.NewRequestId(), Category: AuditCategoryOperation,
		Action: "option.update", CreatedAt: common.GetTimestamp(), Success: true, Content: "pending",
	}
	require.NoError(t, DB.Create(event).Error)
	appendSecurityAuditRow(t, AuditLog{
		EventId: "clear-rollback-business-row", Category: AuditCategoryOperation,
		Action: "channel.update", CreatedAt: common.GetTimestamp(), Success: true,
	})

	const callbackName = "audit_clear:fail_tombstone_create"
	require.NoError(t, LOG_DB.Callback().Create().Before("gorm:create").Register(callbackName, func(tx *gorm.DB) {
		entry, ok := tx.Statement.Dest.(*AuditLog)
		if ok && entry.Action == SecurityAuditActionClear {
			tx.AddError(errForcedClearFailure)
		}
	}))
	t.Cleanup(func() { assert.NoError(t, LOG_DB.Callback().Create().Remove(callbackName)) })

	_, err := ClearSecurityAuditLogs(t.Context(), SecurityAuditClearRequest{
		Actor: SecurityAuditActor{UserId: 1, Username: "clear-operator", Role: common.RoleRootUser},
	})
	require.ErrorIs(t, err, errForcedClearFailure)

	watermark, err := AuditClearWatermark(t.Context())
	require.NoError(t, err)
	assert.Zero(t, watermark, "the failed clear must not publish its boundary")
	var rowCount int64
	require.NoError(t, LOG_DB.Model(&AuditLog{}).Where("event_id = ?", "clear-rollback-business-row").Count(&rowCount).Error)
	assert.EqualValues(t, 1, rowCount, "the failed tombstone write rolls the deletion back")
	var outbox AuditEventOutbox
	require.NoError(t, DB.Where("id = ?", event.Id).Take(&outbox).Error)
	assert.Zero(t, outbox.DeliveredAt, "the failed clear leaves its obligation pending")
	require.NoError(t, WriteAuditLogEntry(WithAuditOutboxId(t.Context(), event.Id), AuditLog{
		EventId: event.EventId, Category: event.Category, Action: event.Action,
		CreatedAt: event.CreatedAt, Success: true, Content: event.Content,
	}), "the pending obligation remains deliverable after the failed clear")
}

// A delivery that already passed the drain pre-check and holds the chain lock is
// ordered before a clear: the clear waits for it, then deletes what it wrote, so
// the cleared event cannot survive. SQLite has no row lock, so this ordering only
// exists on MySQL and PostgreSQL.
func TestSecurityAuditClearDeletesRowCommittedByConcurrentDelivery(t *testing.T) {
	for _, dialect := range []string{"mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			db := securityAuditFixture(t, dialect)
			require.NoError(t, db.AutoMigrate(&AuditEventOutbox{}))
			sqlDB, err := db.DB()
			require.NoError(t, err)
			// The interleaving needs two live connections: one held by the
			// in-flight delivery, one for the clear that waits behind it.
			sqlDB.SetMaxOpenConns(4)
			sealSecurityAuditFixture(t)

			require.NotNil(t, appendSecurityAuditRow(t, AuditLog{
				EventId: "pre-clear-row", CreatedAt: common.GetTimestamp(),
				Category: AuditCategoryOperation, Action: "option.update", Success: true,
			}))

			locked := make(chan struct{})
			release := make(chan struct{})
			var releaseOnce sync.Once
			defer releaseOnce.Do(func() { close(release) })
			deliveryErr := make(chan error, 1)
			go func() {
				deliveryErr <- db.Transaction(func(tx *gorm.DB) error {
					if _, err := LockAuditChain(tx); err != nil {
						return err
					}
					close(locked)
					<-release
					entry := AuditLog{
						EventId: "in-flight-delivery", CreatedAt: common.GetTimestamp(),
						Category: AuditCategoryOperation, Action: "option.update", Success: true,
					}
					_, err := AppendAuditChainEntry(tx, &entry)
					return err
				})
			}()
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			select {
			case <-locked:
			case err := <-deliveryErr:
				t.Fatalf("delivery failed before holding checkpoint: %v", err)
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			entered := make(chan struct{})
			var once sync.Once
			callbackName := "audit_fence:inflight_clear_checkpoint_create"
			// Checkpoint bootstrap acquires the existing row lock through its
			// conflict-safe insert before querying. Observe that entry so this
			// fixture releases delivery before waiting for the held row lock.
			require.NoError(t, db.Callback().Create().Before("gorm:create").Register(callbackName, func(tx *gorm.DB) {
				if tx.Statement.Context.Value(auditFenceClearTestKey{}) == true && tx.Statement.Table == "audit_logs" {
					if entry, ok := tx.Statement.Dest.(*AuditLog); ok && entry.EventId == AuditChainCheckpointEventId {
						once.Do(func() { close(entered) })
					}
				}
			}))
			t.Cleanup(func() { assert.NoError(t, db.Callback().Create().Remove(callbackName)) })

			type clearOutcome struct {
				result SecurityAuditClearResult
				err    error
			}
			finished := make(chan clearOutcome, 1)
			go func() {
				result, err := ClearSecurityAuditLogs(context.WithValue(ctx, auditFenceClearTestKey{}, true), SecurityAuditClearRequest{
					Actor: SecurityAuditActor{UserId: 1, Username: "clear-operator", Role: common.RoleRootUser},
				})
				finished <- clearOutcome{result: result, err: err}
			}()

			select {
			case <-entered:
			case outcome := <-finished:
				t.Fatalf("the clear returned before acquiring its checkpoint: %v", outcome.err)
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			releaseOnce.Do(func() { close(release) })
			select {
			case err := <-deliveryErr:
				require.NoError(t, err)
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			var outcome clearOutcome
			select {
			case outcome = <-finished:
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			require.NoError(t, outcome.err)

			assert.GreaterOrEqual(t, outcome.result.Deleted, int64(2), "the row committed by the delivery is cleared too")
			var remaining int64
			require.NoError(t, LOG_DB.Model(&AuditLog{}).
				Where("event_id IN ?", []string{"pre-clear-row", "in-flight-delivery"}).Count(&remaining).Error)
			assert.Zero(t, remaining, "no cleared history survives the clear")
			verification, err := VerifyAuditChain(context.Background())
			require.NoError(t, err)
			assert.True(t, verification.Verifiable, "reason: %s", verification.Reason)
		})
	}
}

// The drain retires a fenced obligation instead of retrying a delivery the
// waterline will refuse forever.
func TestAuditOutboxDrainRetiresClearedObligation(t *testing.T) {
	db := securityAuditFixture(t, "sqlite")
	require.NoError(t, db.AutoMigrate(&AuditEventOutbox{}))
	sealSecurityAuditFixture(t)

	event := &AuditEventOutbox{EventId: common.NewRequestId(), Category: AuditCategoryOperation,
		Action: "option.update", CreatedAt: common.GetTimestamp(), Success: true, Content: "cleared history"}
	require.NoError(t, DB.Create(event).Error)
	_, err := ClearSecurityAuditLogs(t.Context(), SecurityAuditClearRequest{
		Actor: SecurityAuditActor{UserId: 1, Username: "clear-operator", Role: common.RoleRootUser},
	})
	require.NoError(t, err)
	// Put the obligation back in the queue to prove the drain itself retires it.
	require.NoError(t, DB.Model(&AuditEventOutbox{}).Where("id = ?", event.Id).
		Updates(map[string]any{"delivered_at": 0, "last_error": "", "next_attempt_at": 0, "lease_until": 0}).Error)

	delivered := DrainAuditOutbox(t.Context())
	assert.Zero(t, delivered)

	var row AuditEventOutbox
	require.NoError(t, DB.First(&row, event.Id).Error)
	assert.NotZero(t, row.DeliveredAt, "the cleared obligation is retired, not retried")
	assert.Equal(t, SecurityAuditOutboxCleared, row.LastError)
	var stored int64
	require.NoError(t, LOG_DB.Model(&AuditLog{}).Where("event_id = ?", event.EventId).Count(&stored).Error)
	assert.Zero(t, stored)
}
