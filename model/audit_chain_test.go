package model

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	sqlmysql "github.com/go-sql-driver/mysql"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	gormmysql "gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// legacyAuditChainLog is the pre-B7 audit_logs shape. It exists only so the
// additive migration can be exercised against a table created by an older
// release on every supported relational database.
type legacyAuditChainLog struct {
	Id         int        `json:"id"`
	EventId    string     `json:"event_id" gorm:"type:varchar(64);uniqueIndex"`
	UserId     int        `json:"user_id"`
	Username   string     `json:"username" gorm:"type:varchar(64)"`
	ActorRole  int        `json:"actor_role"`
	CreatedAt  int64      `json:"created_at" gorm:"type:bigint"`
	Category   string     `json:"category" gorm:"type:varchar(24)"`
	Action     string     `json:"action" gorm:"type:varchar(128)"`
	TokenRef   string     `json:"token_ref" gorm:"type:varchar(64)"`
	AuthMethod string     `json:"auth_method" gorm:"type:varchar(24)"`
	Ip         string     `json:"ip" gorm:"type:varchar(64)"`
	UserAgent  string     `json:"user_agent" gorm:"type:varchar(512)"`
	Method     string     `json:"method" gorm:"type:varchar(16)"`
	Route      string     `json:"route" gorm:"type:varchar(255)"`
	Status     int        `json:"status"`
	Success    bool       `json:"success"`
	RequestId  string     `json:"request_id" gorm:"type:varchar(64)"`
	Content    string     `json:"content" gorm:"type:text"`
	Other      AuditOther `json:"other" gorm:"type:json"`
}

func (legacyAuditChainLog) TableName() string { return "audit_logs" }

// auditChainDSN resolves the admin DSN for a dialect. CI provisions the
// AUDIT_* aliases, which take precedence; TEST_* remains supported for local
// runs. An empty result means the dialect genuinely is not configured.
func auditChainDSN(t *testing.T, kind string) string {
	t.Helper()
	upper := strings.ToUpper(kind)
	if dsn := os.Getenv("AUDIT_" + upper + "_DSN"); dsn != "" {
		return dsn
	}
	return os.Getenv("TEST_" + upper + "_DSN")
}

// openAuditChainStore returns a store that no other test shares. MySQL and
// PostgreSQL each get a fresh database on the loopback instance; SQLite gets a
// WAL file database opened with the production concurrency parameters and a
// multi-connection pool, so concurrent appends are real concurrency.
func openAuditChainStore(t *testing.T, kind, dsn string) *gorm.DB {
	t.Helper()
	if kind == "sqlite" {
		path := filepath.Join(t.TempDir(), "audit-chain.db") +
			"?_pragma=busy_timeout(30000)&_pragma=journal_mode(WAL)&_txlock=immediate"
		db, err := gorm.Open(sqlite.Open(path), &gorm.Config{})
		require.NoError(t, err)
		pool, err := db.DB()
		require.NoError(t, err)
		pool.SetMaxOpenConns(8)
		t.Cleanup(func() { assert.NoError(t, pool.Close()) })
		return db
	}
	name := "newapi_audit_chain_" + common.GetUUID()[:12]
	var source, isolated gorm.Dialector
	if kind == "mysql" {
		config, err := sqlmysql.ParseDSN(dsn)
		require.NoError(t, err)
		host, _, err := net.SplitHostPort(config.Addr)
		require.NoError(t, err)
		require.True(t, net.ParseIP(host).IsLoopback(), "destructive database fixtures require loopback")
		source = gormmysql.Open(dsn)
		config.DBName = name
		isolated = gormmysql.Open(config.FormatDSN())
	} else {
		parsed, err := url.Parse(dsn)
		require.NoError(t, err)
		require.True(t, net.ParseIP(parsed.Hostname()).IsLoopback(), "destructive database fixtures require loopback")
		parsed.Path = "/" + name
		source, isolated = postgres.Open(dsn), postgres.Open(parsed.String())
	}
	admin, err := gorm.Open(source, &gorm.Config{})
	require.NoError(t, err)
	adminSQL, err := admin.DB()
	require.NoError(t, err)
	create := "CREATE DATABASE ?"
	if kind == "mysql" {
		create += " CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci"
	}
	require.NoError(t, admin.Exec(create, clause.Table{Name: name}).Error)
	t.Logf("isolated %s database: %s", kind, name)
	t.Cleanup(func() {
		assert.NoError(t, admin.Exec("DROP DATABASE ?", clause.Table{Name: name}).Error)
		assert.NoError(t, adminSQL.Close())
	})
	db, err := gorm.Open(isolated, &gorm.Config{})
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(8)
	t.Cleanup(func() { assert.NoError(t, pool.Close()) })
	return db
}

func useAuditChainStore(t *testing.T, kind string) *gorm.DB {
	t.Helper()
	dsn := auditChainDSN(t, kind)
	store := openAuditChainStore(t, kind, dsn)
	previousType := common.LogDatabaseType()
	previousLogDB := LOG_DB
	previousStable, previousSecret := common.CryptoSecretStable, common.CryptoSecret
	common.SetLogDatabaseType(common.DatabaseType(kind))
	LOG_DB = store
	common.CryptoSecret = "audit-chain-matrix-secret"
	common.CryptoSecretStable = true
	t.Cleanup(func() {
		common.SetLogDatabaseType(previousType)
		LOG_DB = previousLogDB
		common.CryptoSecretStable = previousStable
		common.CryptoSecret = previousSecret
	})
	return store
}

func assertAuditChainColumns(t *testing.T, db *gorm.DB) {
	t.Helper()
	for _, column := range []string{"latency_ms", "credential_masked", "actor_email", "chain_generation", "chain_seq", "chain_prev", "chain_hash"} {
		assert.True(t, db.Migrator().HasColumn(&AuditLog{}, column), "audit_logs must have the %s column", column)
	}
}

func auditChainCheckpointCount(t *testing.T, db *gorm.DB) int64 {
	t.Helper()
	var count int64
	require.NoError(t, db.Model(&AuditLog{}).Where("event_id = ?", AuditChainCheckpointEventId).Count(&count).Error)
	return count
}

// chainSeqOf returns the chain sequence recorded for one business event.
func chainSeqOf(t *testing.T, db *gorm.DB, eventId string) int64 {
	t.Helper()
	var row AuditLog
	require.NoError(t, db.Where("event_id = ?", eventId).Take(&row).Error)
	return row.ChainSeq
}

// TestAuditChainDatabaseMatrix exercises the additive migration and the chain
// append/verify contract on SQLite, MySQL and PostgreSQL. Each case owns a
// disposable store, so concurrent appends are genuine concurrency.
func TestAuditChainDatabaseMatrix(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			if dialect != "sqlite" && auditChainDSN(t, dialect) == "" {
				t.Skipf("neither AUDIT_%s_DSN nor TEST_%s_DSN is configured", strings.ToUpper(dialect), strings.ToUpper(dialect))
			}
			db := useAuditChainStore(t, dialect)

			// Fresh store: migrate twice, the columns exist, and no checkpoint
			// row is invented before the first chained write.
			require.NoError(t, MigrateAuditLogs())
			require.NoError(t, MigrateAuditLogs())
			assertAuditChainColumns(t, db)
			assert.True(t, db.Migrator().HasIndex(&AuditLog{}, "ActorEmail"))
			assert.Zero(t, auditChainCheckpointCount(t, db), "migration alone must not invent a checkpoint row")
			email := strings.Repeat("😀", 243) + "@example.org"
			require.NoError(t, WriteAuditLogEntry(t.Context(), AuditLog{
				EventId: "fresh-long-email", ActorEmail: email, Category: AuditCategoryOperation,
			}))
			var fresh AuditLog
			require.NoError(t, db.Where("event_id = ?", "fresh-long-email").Take(&fresh).Error)
			assert.Equal(t, email, fresh.ActorEmail, "the index must not truncate the 255-character display snapshot")
			for range 2 {
				require.NoError(t, MigrateAuditLogs())
			}
			var restarted AuditLog
			require.NoError(t, db.Where("event_id = ?", fresh.EventId).Take(&restarted).Error)
			assert.Equal(t, fresh, restarted, "repeated startup must preserve the signed row and its full email")
			verification, err := VerifyAuditChain(t.Context())
			require.NoError(t, err)
			assert.True(t, verification.Verifiable, verification.Reason)

			// Upgrade: create the released shape, seed a legacy row, migrate
			// twice and keep that row outside the chain. The store is
			// disposable, so dropping the table cannot touch shared data.
			require.NoError(t, db.Migrator().DropTable("audit_logs"))
			require.NoError(t, db.AutoMigrate(&legacyAuditChainLog{}))
			require.NoError(t, db.Create(&legacyAuditChainLog{
				EventId: "legacy-chain-row", UserId: 1, Username: "legacy", ActorRole: common.RoleAdminUser,
				CreatedAt: 10, Category: AuditCategoryOperation, Action: "channel.update", Content: "legacy",
			}).Error)
			require.NoError(t, MigrateAuditLogs())
			require.NoError(t, MigrateAuditLogs())
			assertAuditChainColumns(t, db)
			var legacy AuditLog
			require.NoError(t, db.Where("event_id = ?", "legacy-chain-row").Take(&legacy).Error)
			assert.Equal(t, "legacy", legacy.Content)
			assert.Zero(t, legacy.ChainSeq, "pre-B7 rows stay outside the chain as the legacy baseline")

			// The first chained write bootstraps the checkpoint lazily and
			// starts generation 1 at sequence 1 with an empty previous hash.
			first := AuditLog{EventId: "chain-first", CreatedAt: 100, UserId: 1, ActorRole: common.RoleAdminUser, ActorEmail: email, Category: AuditCategoryOperation, Content: "first",
				Other: AuditOther{Op: &AuditOperation{Action: "change", Params: AuditFields{
					"decimal": json.RawMessage(`5.0`), "exponent": json.RawMessage(`5e0`),
					"negative_zero": json.RawMessage(`-0.0`), "large_integral": json.RawMessage(`9007199254740993.0`),
				}}}}
			require.NoError(t, WriteAuditLogEntry(context.Background(), first))
			assert.EqualValues(t, 1, auditChainCheckpointCount(t, db))
			var storedFirst AuditLog
			require.NoError(t, db.Where("event_id = ?", "chain-first").Take(&storedFirst).Error)
			assert.EqualValues(t, 1, storedFirst.ChainGeneration)
			assert.EqualValues(t, 1, storedFirst.ChainSeq)
			assert.Empty(t, storedFirst.ChainPrev)
			assert.NotEmpty(t, storedFirst.ChainHash)
			assert.Equal(t, email, storedFirst.ActorEmail)
			for range 2 {
				require.NoError(t, MigrateAuditLogs())
			}
			restarted = AuditLog{}
			require.NoError(t, db.Where("event_id = ?", first.EventId).Take(&restarted).Error)
			assert.Equal(t, storedFirst, restarted, "upgrade restarts must preserve the email, chain and metadata")

			// Multi-instance append: concurrent writers on separate pool
			// connections must still produce one gapless order, because every
			// append serializes on the checkpoint row.
			const writers = 8
			errs := make([]error, writers)
			var wg sync.WaitGroup
			for i := range writers {
				wg.Add(1)
				go func(i int) {
					defer wg.Done()
					errs[i] = WriteAuditLogEntry(context.Background(), AuditLog{
						EventId: fmt.Sprintf("chain-concurrent-%d", i), CreatedAt: 200 + int64(i),
						UserId: 1, ActorRole: common.RoleAdminUser, Category: AuditCategoryOperation, Content: "concurrent",
					})
				}(i)
			}
			wg.Wait()
			for i, err := range errs {
				require.NoErrorf(t, err, "concurrent append %d", i)
			}
			var chained []AuditLog
			require.NoError(t, db.Where("event_id LIKE ? AND event_id <> ?", "chain-%", AuditChainCheckpointEventId).Order("chain_seq ASC").Find(&chained).Error)
			require.Len(t, chained, writers+1)
			previousHash := ""
			for index, row := range chained {
				assert.EqualValues(t, index+1, row.ChainSeq, "chain sequence must be gapless")
				assert.Equal(t, previousHash, row.ChainPrev, "each row links to the previous hash")
				previousHash = row.ChainHash
			}
			verification, err = VerifyAuditChain(context.Background())
			require.NoError(t, err)
			require.True(t, verification.Supported)
			assert.True(t, verification.Verifiable, verification.Reason)
			assert.False(t, verification.Partial, "an unlimited verification must cover the whole retained range")
			assert.EqualValues(t, writers+1, verification.VerifiedRows)
			assert.EqualValues(t, 1, verification.LegacyRows)
			assert.EqualValues(t, 1, verification.RetainedFromSeq)
			assert.EqualValues(t, writers+1, verification.RetainedToSeq)
			assert.Zero(t, verification.MissingToSeq)

			// A redelivered event is idempotent and must not advance the head.
			require.NoError(t, WriteAuditLogEntry(context.Background(), first))
			var duplicateCount int64
			require.NoError(t, db.Model(&AuditLog{}).Where("event_id = ?", "chain-first").Count(&duplicateCount).Error)
			assert.EqualValues(t, 1, duplicateCount, "duplicate delivery must not create a second chain row")
			afterDuplicate, err := VerifyAuditChain(context.Background())
			require.NoError(t, err)
			assert.EqualValues(t, writers+1, afterDuplicate.VerifiedRows, "duplicate delivery must not advance the chain")

			// A rewritten middle row breaks verification at its own sequence.
			const tamperedEvent = "chain-concurrent-2"
			tamperedSeq := chainSeqOf(t, db, tamperedEvent)
			require.NoError(t, db.Model(&AuditLog{}).Where("event_id = ?", tamperedEvent).Update("content", "tampered").Error)
			tampered, err := VerifyAuditChain(context.Background())
			require.NoError(t, err)
			assert.False(t, tampered.Verifiable)
			assert.EqualValues(t, tamperedSeq, tampered.FirstBrokenSeq)

			// Restore the row verbatim from the fixture, confirm the chain
			// verifies again, then remove the whole tail. The anchor still holds
			// the head, so the missing suffix is detectable.
			require.NoError(t, db.Model(&AuditLog{}).Where("event_id = ?", tamperedEvent).Update("content", "concurrent").Error)
			restoredChain, err := VerifyAuditChain(context.Background())
			require.NoError(t, err)
			assert.True(t, restoredChain.Verifiable, restoredChain.Reason)
			head := chained[len(chained)-1]
			require.NoError(t, db.Where("event_id = ?", head.EventId).Delete(&AuditLog{}).Error)
			missing, err := VerifyAuditChain(context.Background())
			require.NoError(t, err)
			assert.False(t, missing.Verifiable)
			assert.EqualValues(t, head.ChainSeq, missing.MissingToSeq)

			// Reinsert the deleted row verbatim with its original chain columns; a
			// fresh append would take a larger sequence and prove nothing about the
			// stored chain. The primary key is cleared so every supported dialect
			// accepts the reinsert without a conflicting explicit identity.
			head.Id = 0
			require.NoError(t, db.Create(&head).Error)
			restoredTail, err := VerifyAuditChain(context.Background())
			require.NoError(t, err)
			assert.True(t, restoredTail.Verifiable, restoredTail.Reason)
			assert.Zero(t, restoredTail.MissingToSeq)

			// Sealing starts a new generation: the checkpoint keeps the prior
			// head as evidence and the next append is sequence 1 again.
			previousGeneration, err := currentAuditChainGeneration(context.Background())
			require.NoError(t, err)
			require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
				chainHead, lockErr := LockAuditChain(tx)
				if lockErr != nil {
					return lockErr
				}
				return SealAuditChainGeneration(tx, chainHead, "clear")
			}))
			afterSeal := AuditLog{EventId: "chain-after-seal", CreatedAt: 950, UserId: 1, ActorRole: common.RoleAdminUser, Category: AuditCategoryOperation, Content: "sealed"}
			require.NoError(t, WriteAuditLogEntry(context.Background(), afterSeal))
			var sealed AuditLog
			require.NoError(t, db.Where("event_id = ?", "chain-after-seal").Take(&sealed).Error)
			assert.EqualValues(t, previousGeneration+1, sealed.ChainGeneration)
			assert.EqualValues(t, 1, sealed.ChainSeq)
			assert.Empty(t, sealed.ChainPrev)
			var checkpoint AuditLog
			require.NoError(t, db.Where("event_id = ?", AuditChainCheckpointEventId).Take(&checkpoint).Error)
			require.NotNil(t, checkpoint.Other.Chain)
			assert.Equal(t, "clear", checkpoint.Other.Chain.Reason)
			assert.NotEmpty(t, checkpoint.Other.Chain.PriorHash, "the sealed generation must retain the prior head as evidence")

			// The internal checkpoint is never a business audit row.
			logs, _, err := GetAuditLogs(AuditLogFilter{}, 0, 100, common.RoleRootUser)
			require.NoError(t, err)
			for _, entry := range logs {
				assert.NotEqual(t, AuditChainCheckpointEventId, entry.EventId, "the internal checkpoint must be excluded from audit listings")
			}
		})
	}
}

// TestAuditChainConcurrentFirstWrite proves several processes appending to an
// empty chain bootstrap exactly one checkpoint row and still produce a gapless
// sequence. Each relational writer first observes the empty table in its own
// transaction, then the barrier releases all first appends together. A read after
// the append proves a losing bootstrap did not leave that transaction aborted.
func TestEnqueueAuditEventRejectsMissingEventID(t *testing.T) {
	useAuditChainStore(t, "sqlite")
	require.NoError(t, MigrateAuditLogs())
	require.NoError(t, DB.AutoMigrate(&AuditEventOutbox{}))
	eventID, err := EnqueueAuditEventTx(DB, AuditEventDraft{Action: "test.missing_id"})
	require.ErrorIs(t, err, ErrAuditEventIDRequired)
	assert.Empty(t, eventID)
	var count int64
	require.NoError(t, DB.Model(&AuditEventOutbox{}).Count(&count).Error)
	assert.Zero(t, count, "a draft without an event id is rejected, never stored")
}

func TestAuditChainConcurrentFirstWrite(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			if dialect != "sqlite" && auditChainDSN(t, dialect) == "" {
				t.Skipf("neither AUDIT_%s_DSN nor TEST_%s_DSN is configured", strings.ToUpper(dialect), strings.ToUpper(dialect))
			}
			db := useAuditChainStore(t, dialect)
			require.NoError(t, MigrateAuditLogs())
			assert.Zero(t, auditChainCheckpointCount(t, db), "an empty chain has no checkpoint yet")

			const writers = 6
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			ready := make(chan struct{}, writers)
			start := make(chan struct{})
			errs := make([]error, writers)
			var wg sync.WaitGroup
			for i := range writers {
				wg.Go(func() {
					// SQLite immediate transactions already serialize at BEGIN,
					// so its barrier is before the transaction, not inside it.
					if dialect == "sqlite" {
						ready <- struct{}{}
						select {
						case <-start:
						case <-ctx.Done():
							errs[i] = ctx.Err()
							return
						}
					}
					errs[i] = db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
						if dialect != "sqlite" {
							var before int64
							readErr := tx.Model(&AuditLog{}).Count(&before).Error
							ready <- struct{}{}
							if readErr != nil {
								return readErr
							}
							if before != 0 {
								return fmt.Errorf("first writer observed %d rows before release", before)
							}
							select {
							case <-start:
							case <-ctx.Done():
								return ctx.Err()
							}
						}
						entry := AuditLog{
							EventId: fmt.Sprintf("chain-bootstrap-%d", i), CreatedAt: 300 + int64(i),
							UserId: 1, ActorRole: common.RoleAdminUser, Category: AuditCategoryOperation, Content: "bootstrap",
						}
						inserted, err := AppendAuditChainEntry(tx, &entry)
						if err != nil {
							return err
						}
						if !inserted {
							return fmt.Errorf("first delivery was not inserted")
						}
						var persisted AuditLog
						if err := tx.Where("event_id = ?", entry.EventId).Take(&persisted).Error; err != nil {
							return err
						}
						if persisted.ChainSeq != entry.ChainSeq || persisted.ChainHash != entry.ChainHash {
							return fmt.Errorf("transaction did not retain its appended row")
						}
						return nil
					})
				})
			}
			for range writers {
				select {
				case <-ready:
				case <-ctx.Done():
					cancel()
					wg.Wait()
					t.Fatal(ctx.Err())
				}
			}
			close(start)
			wg.Wait()
			for i, err := range errs {
				require.NoErrorf(t, err, "concurrent first write %d", i)
			}
			assert.EqualValues(t, 1, auditChainCheckpointCount(t, db), "concurrent bootstrap must create exactly one checkpoint row")

			var chained []AuditLog
			require.NoError(t, db.Where("event_id LIKE ? AND event_id <> ?", "chain-bootstrap-%", AuditChainCheckpointEventId).
				Order("chain_seq ASC").Find(&chained).Error)
			require.Len(t, chained, writers)
			for index, row := range chained {
				assert.EqualValues(t, index+1, row.ChainSeq, "the first generation starts at sequence 1 with no gap")
				assert.EqualValues(t, 1, row.ChainGeneration)
			}
			verification, err := VerifyAuditChain(context.Background())
			require.NoError(t, err)
			assert.True(t, verification.Verifiable, verification.Reason)
			assert.EqualValues(t, writers, verification.VerifiedRows)
			previousHash := ""
			for _, row := range chained {
				assert.Equal(t, previousHash, row.ChainPrev)
				previousHash = row.ChainHash
			}
			for i := range writers {
				require.NoError(t, WriteAuditLogEntry(t.Context(), AuditLog{
					EventId: fmt.Sprintf("chain-bootstrap-%d", i), Category: AuditCategoryOperation,
				}))
			}
			verification, err = VerifyAuditChain(t.Context())
			require.NoError(t, err)
			assert.True(t, verification.Verifiable, verification.Reason)
			assert.EqualValues(t, writers, verification.VerifiedRows, "replays cannot advance the bootstrap head")
		})
	}
}

func TestAuditChainBootstrapRollbackAndMissingAnchor(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			if dialect != "sqlite" && auditChainDSN(t, dialect) == "" {
				t.Skipf("no %s audit database configured", dialect)
			}
			db := useAuditChainStore(t, dialect)
			require.NoError(t, MigrateAuditLogs())
			rollback := errors.New("rollback first audit append")
			err := db.WithContext(t.Context()).Transaction(func(tx *gorm.DB) error {
				inserted, err := AppendAuditChainEntry(tx, &AuditLog{EventId: "bootstrap-rolled-back", Category: AuditCategoryOperation})
				if err != nil {
					return err
				}
				assert.True(t, inserted)
				return rollback
			})
			require.ErrorIs(t, err, rollback)
			var rows int64
			require.NoError(t, db.Model(&AuditLog{}).Count(&rows).Error)
			assert.Zero(t, rows, "the checkpoint and business row roll back together")
			require.NoError(t, WriteAuditLogEntry(t.Context(), AuditLog{EventId: "bootstrap-committed", Category: AuditCategoryOperation}))
			assert.EqualValues(t, 1, chainSeqOf(t, db, "bootstrap-committed"))
			require.NoError(t, db.Where("event_id = ?", AuditChainCheckpointEventId).Delete(&AuditLog{}).Error)
			err = WriteAuditLogEntry(t.Context(), AuditLog{EventId: "after-missing-anchor", Category: AuditCategoryOperation})
			require.ErrorIs(t, err, ErrAuditChainAnchorMissing)
			assert.Zero(t, auditChainCheckpointCount(t, db), "a missing anchor must not be silently replaced")
			require.NoError(t, db.Model(&AuditLog{}).Count(&rows).Error)
			assert.EqualValues(t, 1, rows, "the signed evidence is preserved without an extra event")
			verification, err := VerifyAuditChain(t.Context())
			require.NoError(t, err)
			assert.False(t, verification.Verifiable)
			assert.Equal(t, AuditChainStatusMissingAnchor, verification.Reason)
		})
	}
}

// TestAuditChainUnstableSecret proves the chain never claims verification while
// the key source is process-local, matching root's requirement that an
// unconfigured secret reports unverifiable instead of a silent key swap.
func TestAuditChainUnstableSecret(t *testing.T) {
	db := useAuditChainStore(t, "sqlite")
	common.CryptoSecretStable = true
	require.NoError(t, MigrateAuditLogs())
	require.NoError(t, WriteAuditLogEntry(context.Background(), AuditLog{EventId: "volatile", CreatedAt: 1, Category: AuditCategoryOperation, Content: "v"}))
	common.CryptoSecretStable = false
	verification, err := VerifyAuditChain(context.Background())
	require.NoError(t, err)
	require.True(t, verification.Supported)
	assert.False(t, verification.Verifiable)
	assert.Equal(t, "unstable_secret", verification.Reason)
	var stored int64
	require.NoError(t, db.Model(&AuditLog{}).Where("event_id = ?", "volatile").Count(&stored).Error)
	assert.EqualValues(t, 1, stored)
}

// TestAuditChainEmptyStoreHonorsUnstableSecret proves an empty chain with an
// unconfigured secret is still not reported as verified: a key that cannot be
// checked after a restart must not produce false assurance even with no rows.
func TestAuditChainEmptyStoreHonorsUnstableSecret(t *testing.T) {
	useAuditChainStore(t, "sqlite")
	require.NoError(t, MigrateAuditLogs())
	common.CryptoSecretStable = false
	verification, err := VerifyAuditChain(context.Background())
	require.NoError(t, err)
	require.True(t, verification.Supported)
	assert.False(t, verification.Verifiable)
	assert.Equal(t, AuditChainStatusUnstableSecret, verification.Reason)
}

// TestAppendAuditChainEntryContract proves the public append redacts the row,
// inserts a new event, and reports a redelivered event_id as a no-op without
// moving the head.
func TestAppendAuditChainEntryContract(t *testing.T) {
	db := useAuditChainStore(t, "sqlite")
	require.NoError(t, MigrateAuditLogs())
	secret := "sup3r-s3cret-value"
	entry := AuditLog{EventId: "append-public", CreatedAt: 1, Category: AuditCategoryOperation, Content: "set password=" + secret,
		Other: AuditOther{Op: &AuditOperation{Action: "channel.update", Params: AuditFields{"api_key": secret}}}}

	var inserted bool
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		var err error
		inserted, err = AppendAuditChainEntry(tx, &entry)
		return err
	}))
	assert.True(t, inserted, "a new event must report insertion")

	var stored AuditLog
	require.NoError(t, db.Where("event_id = ?", "append-public").Take(&stored).Error)
	assert.EqualValues(t, 1, stored.ChainSeq)
	assert.NotContains(t, stored.Content, secret, "the public append must redact the row")
	require.NotNil(t, stored.Other.Op)
	encodedParams, err := common.Marshal(stored.Other.Op.Params)
	require.NoError(t, err)
	assert.JSONEq(t, `{"api_key":"***"}`, string(encodedParams))

	duplicate := AuditLog{EventId: "append-public", CreatedAt: 2, Category: AuditCategoryOperation, Content: "again"}
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		var err error
		inserted, err = AppendAuditChainEntry(tx, &duplicate)
		return err
	}))
	assert.False(t, inserted, "a redelivered event must report a no-op")

	head, err := loadAuditChainHead(LOG_DB, false)
	require.NoError(t, err)
	require.NotNil(t, head)
	assert.EqualValues(t, 1, head.Seq, "a duplicate must not advance the head")
}

// TestAuditChainPartialScanAtCap proves the verification scan cap is reported as
// Partial and never as a verified end-to-end result, while the retained range
// still comes from the table. The cap is lowered for this test only.
func TestAuditChainPartialScanAtCap(t *testing.T) {
	db := useAuditChainStore(t, "sqlite")
	require.NoError(t, MigrateAuditLogs())
	previousCap := auditChainVerifyMaxRows
	auditChainVerifyMaxRows = 1
	t.Cleanup(func() { auditChainVerifyMaxRows = previousCap })

	for i := range 2 {
		require.NoError(t, WriteAuditLogEntry(context.Background(), AuditLog{
			EventId: fmt.Sprintf("cap-%d", i), CreatedAt: int64(i + 1), Category: AuditCategoryOperation, Content: "c"}))
	}
	verification, err := VerifyAuditChain(context.Background())
	require.NoError(t, err)
	assert.True(t, verification.Supported)
	assert.True(t, verification.Partial, "a bounded scan must be marked partial")
	assert.False(t, verification.Verifiable, "a partial scan must never be reported as verified")
	assert.Equal(t, AuditChainStatusPartial, verification.Reason)
	assert.EqualValues(t, 1, verification.RetainedFromSeq)
	assert.EqualValues(t, 2, verification.RetainedToSeq, "the retained range comes from the table, not the scan")
	assert.EqualValues(t, 1, verification.VerifiedRows, "only scanned valid rows were verified")
	assert.EqualValues(t, 2, verification.TotalRows, "the total includes the unscanned tail")
	var stored int64
	require.NoError(t, db.Model(&AuditLog{}).Where("chain_seq > 0 AND event_id <> ?", AuditChainCheckpointEventId).Count(&stored).Error)
	assert.EqualValues(t, 2, stored)
}

// TestNormalizeAuditChainJSONPrecision proves canonical signing output sorts keys
// and keeps a uint64 above 2^53 at full precision.
func TestNormalizeAuditChainJSONPrecision(t *testing.T) {
	canonical := normalizeAuditChainJSON(`{"z":1,"a":9007199254740993,"nested":{"b":2,"a":1}}`)
	assert.Equal(t, `{"a":9007199254740993,"nested":{"a":1,"b":2},"z":1}`, canonical)
	assert.Contains(t, canonical, "9007199254740993", "a value above 2^53 must not be rounded through float64")
	assert.Equal(t, `"not json`, normalizeAuditChainJSON(`"not json`), "undecodable input is returned verbatim for signing")
	assert.Equal(t, "", normalizeAuditChainJSON("   "))
	for _, tc := range []struct{ input, expected string }{
		{`5.0`, `5`}, {`5e0`, `5`}, {`-0.0`, `0`}, {`0e100`, `0`},
		{`9007199254740993.0`, `9007199254740993`},
		{`9007199254740993e0`, `9007199254740993`},
		{`123.4500e-2`, `1.2345`}, {`1e30`, `1e30`},
		{`0.0000001`, `1e-7`}, {`1.2300e30`, `1.23e30`},
	} {
		assert.Equal(t, tc.expected, normalizeAuditChainJSON(tc.input), tc.input)
	}
}

func TestAuditChainCheckpointAndVerificationCounts(t *testing.T) {
	for _, scenario := range []string{"healthy", "missing", "forged generation", "forged metadata", "broken second row", "legacy and signed", "secret changed"} {
		t.Run(scenario, func(t *testing.T) {
			db := useAuditChainStore(t, "sqlite")
			require.NoError(t, MigrateAuditLogs())
			for i := range 3 {
				require.NoError(t, WriteAuditLogEntry(context.Background(), AuditLog{EventId: fmt.Sprintf("verified-%d", i), CreatedAt: int64(i + 1), Category: AuditCategoryOperation, Content: "original"}))
			}
			switch scenario {
			case "missing":
				require.NoError(t, db.Where("event_id = ?", AuditChainCheckpointEventId).Delete(&AuditLog{}).Error)
			case "forged generation":
				require.NoError(t, db.Model(&AuditLog{}).Where("event_id = ?", AuditChainCheckpointEventId).Updates(map[string]any{"chain_generation": 999, "chain_seq": 0, "chain_hash": ""}).Error)
			case "forged metadata":
				var checkpoint AuditLog
				require.NoError(t, db.Where("event_id = ?", AuditChainCheckpointEventId).Take(&checkpoint).Error)
				checkpoint.Other.Chain.Generation = 999
				checkpoint.Other.Chain.Seq = 0
				checkpoint.Other.Chain.Hash = ""
				require.NoError(t, db.Model(&checkpoint).Updates(map[string]any{"chain_generation": 999, "chain_seq": 0, "chain_hash": "", "other": checkpoint.Other}).Error)
			case "broken second row":
				require.NoError(t, db.Model(&AuditLog{}).Where("event_id = ?", "verified-1").Update("content", "tampered").Error)
			case "legacy and signed":
				require.NoError(t, db.Create(&AuditLog{EventId: "legacy-unsigned", Category: AuditCategoryOperation, Content: "historical"}).Error)
			case "secret changed":
				common.CryptoSecret = "replacement-audit-secret"
				require.NoError(t, WriteAuditLogEntry(context.Background(), AuditLog{EventId: "rotated-key-event", Category: AuditCategoryOperation}))
			}
			verification, err := VerifyAuditChain(context.Background())
			require.NoError(t, err)
			if scenario == "healthy" || scenario == "legacy and signed" {
				assert.True(t, verification.Verifiable, verification.Reason)
				assert.Equal(t, "ok", verification.Reason)
				assert.EqualValues(t, 3, verification.VerifiedRows)
			} else {
				assert.False(t, verification.Verifiable, scenario)
				if scenario == "broken second row" {
					assert.EqualValues(t, 1, verification.VerifiedRows)
					assert.EqualValues(t, 2, verification.FirstBrokenSeq)
				} else {
					assert.Zero(t, verification.VerifiedRows)
				}
			}
			expectedTotal := 3
			if scenario == "legacy and signed" {
				expectedTotal++
				assert.EqualValues(t, 1, verification.LegacyRows)
			}
			if scenario == "secret changed" {
				expectedTotal++
				assert.Equal(t, AuditChainStatusSecretChanged, verification.Reason)
			}
			assert.EqualValues(t, expectedTotal, verification.TotalRows)
			if scenario == "missing" || scenario == "forged generation" || scenario == "forged metadata" {
				assert.Error(t, WriteAuditLogEntry(context.Background(), AuditLog{EventId: "after-damaged-anchor", Category: AuditCategoryOperation}))
			}
		})
	}
}

func TestAuditChainVerificationUsesOneSnapshot(t *testing.T) {
	db := useAuditChainStore(t, "sqlite")
	require.NoError(t, MigrateAuditLogs())
	require.NoError(t, WriteAuditLogEntry(context.Background(), AuditLog{EventId: "snapshot-first", Category: AuditCategoryOperation, Content: "first"}))
	entered := make(chan struct{})
	release := make(chan struct{})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var once sync.Once
	const callback = "test:audit-chain-verification-snapshot"
	require.NoError(t, db.Callback().Query().After("gorm:query").Register(callback, func(tx *gorm.DB) {
		if tx.Statement.Table != "audit_logs" {
			return
		}
		if _, ok := tx.Statement.Dest.(*AuditLog); !ok {
			return
		}
		once.Do(func() {
			close(entered)
			select {
			case <-release:
			case <-ctx.Done():
			}
		})
	}))
	t.Cleanup(func() { assert.NoError(t, db.Callback().Query().Remove(callback)) })
	type outcome struct {
		value AuditChainVerification
		err   error
	}
	verified := make(chan outcome, 1)
	go func() { value, err := VerifyAuditChain(ctx); verified <- outcome{value, err} }()
	select {
	case <-entered:
	case result := <-verified:
		t.Fatalf("verification returned before the checkpoint read: %v", result.err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	appended := make(chan error, 1)
	go func() {
		appended <- WriteAuditLogEntry(ctx, AuditLog{EventId: "snapshot-second", Category: AuditCategoryOperation, Content: "second"})
	}()
	close(release)
	result := <-verified
	require.NoError(t, result.err)
	assert.True(t, result.value.Verifiable, result.value.Reason)
	assert.Equal(t, "ok", result.value.Reason)
	assert.EqualValues(t, 1, result.value.TotalRows, "the verification keeps its locked snapshot")
	require.NoError(t, <-appended)
	final, err := VerifyAuditChain(context.Background())
	require.NoError(t, err)
	assert.EqualValues(t, 2, final.TotalRows)
	assert.True(t, final.Verifiable, final.Reason)
}

// TestAuditSecretMasking is the A6 contract: no password, code, token, key or
// cookie survives in any audit field, including nested raw JSON and the
// already-rendered content, user agent and route.
func TestAuditSecretMasking(t *testing.T) {
	const secret = "sup3r-s3cret-value"
	entry := AuditLog{
		EventId:          "mask-event",
		Category:         AuditCategoryOperation,
		Action:           "channel.update",
		Content:          fmt.Sprintf("changed password=%s via Bearer %s", secret, secret),
		UserAgent:        "Mozilla Bearer " + secret,
		Route:            "/api/channel/?token=" + secret,
		CredentialMasked: "Bearer sk-live-abcdefghijklmnop",
		Other: AuditOther{
			Op: &AuditOperation{Action: "channel.update", Params: AuditFields{
				"password":        secret,
				"PASSWORD_2":      secret,
				"service account": secret,
				"private.key":     secret,
				"API_KEY":         secret,
				"custom-key":      secret,
				"proxy_key":       secret,
				"apiv3key":        secret,
				"ordinary":        "kept",
				"meta":            map[string]any{"codes": secret, "nested": []any{map[string]any{"session": secret}}},
				"raw_invalid":     json.RawMessage("{not-json"),
				"deep":            deepSecret(40),
			}},
			RootInfo:  AuditFields{"secret": secret},
			AuditInfo: &AuditRequestInfo{Method: "PUT", Route: "/api/channel/", Path: "/api/channel/", Params: map[string]string{"proxy_key": secret}},
		},
	}
	RedactAuditSecrets(&entry)
	encoded, err := common.Marshal(entry)
	require.NoError(t, err)
	text := string(encoded)
	assert.NotContains(t, text, secret, "no secret value may survive in any audit field")
	assert.NotContains(t, text, "sk-live-", "the raw credential must only be stored masked")
	assert.Contains(t, text, "***", "sensitive fields must be replaced with a mask")
	assert.Contains(t, text, "kept", "ordinary values must be preserved")

	require.NotNil(t, entry.Other.Op)
	assert.Equal(t, "***", entry.Other.Op.Params["password"])
	assert.Equal(t, "***", entry.Other.Op.Params["raw_invalid"], "invalid JSON must never be emitted verbatim")
	assert.Equal(t, "kept", entry.Other.Op.Params["ordinary"])
	assert.Equal(t, common.MaskCredential("Bearer sk-live-abcdefghijklmnop"), entry.CredentialMasked)
	assert.NotContains(t, entry.Content, secret)
	assert.NotContains(t, entry.UserAgent, secret)
	assert.NotContains(t, entry.Route, secret)

	// Short credentials are masked whole; no partial secret is emitted.
	assert.Equal(t, "***", common.MaskCredential("abc"))
	assert.Equal(t, "***", common.MaskCredential("12345678"))
	long := common.MaskCredential("sk-live-abcdefghijklmnop")
	assert.Contains(t, long, "***")
	assert.LessOrEqual(t, len(long), 128)
}

// deepSecret builds a nesting that exceeds the redactor's depth budget so the
// hidden value can never be emitted verbatim. The wrapper levels are not
// sensitive keys, forcing the redactor to recurse until the depth cap.
func deepSecret(depth int) any {
	var value any = "sup3r-s3cret-value"
	for range depth {
		value = map[string]any{"wrapper": value}
	}
	return value
}

// TestAuditSecretMaskingInline covers the leak channels that an exact key match
// alone misses: `key=value` with no spaces, a value rendered bare into content,
// a credential embedded in the route query, and typed map/slice metadata.
func TestAuditSecretMaskingInline(t *testing.T) {
	const secret = "sup3r-s3cret-value"
	entry := AuditLog{
		EventId:   "mask-inline",
		Category:  AuditCategoryOperation,
		Content:   fmt.Sprintf("changed password=%s and access-key=%s", secret, secret),
		Route:     "/api/channel/?api-key=" + secret + "&access-key=" + secret,
		UserAgent: "curl/8 api-key=" + secret,
		Other: AuditOther{Op: &AuditOperation{Action: "channel.update", Params: AuditFields{
			"credential":      secret,
			"typed_map":       map[string]string{"api_key": secret, "kept": "plain"},
			"typed_slice":     []string{secret, "plain"},
			"any_slice":       []any{map[string]any{"password": secret}},
			"bare_in_content": secret,
		}}},
	}
	RedactAuditSecrets(&entry)
	encoded, err := common.Marshal(entry)
	require.NoError(t, err)
	assert.NotContains(t, string(encoded), secret, "no inline or typed channel may leak the secret")
	// The route keeps the path template and drops the query entirely.
	assert.Equal(t, "/api/channel/", entry.Route)
	assert.NotContains(t, entry.Content, secret)
	assert.NotContains(t, entry.UserAgent, secret)
	assert.Equal(t, "***", entry.Other.Op.Params["credential"])
	assert.Equal(t, map[string]string{"api_key": "***", "kept": "plain"}, entry.Other.Op.Params["typed_map"])
	assert.Equal(t, []any{"***", "plain"}, entry.Other.Op.Params["typed_slice"])
}

func TestAuditSecretMaskingPreservesReferencesAndRoutes(t *testing.T) {
	const secret = "ordinary-looking-live-credential"
	const rawToken = "pat_live_abcdefghijklmnopqrstuvwxyz0123456789"
	const rawHexKey = "ac4d79ef820a6b15d367c8f0e5b9412adc6f8731e09ba5c2f468d07e3ab5916c"
	const errorCode = "SECURITY_PROOF_REQUIRED"
	for _, test := range []struct {
		name, ref, wantRef, route string
		trusted                   bool
	}{
		{"fingerprint", AccessTokenFingerprint(rawToken), AccessTokenFingerprint(rawToken), "/api/token/:id", true},
		{"rotation route", AccessTokenFingerprint(rawToken), AccessTokenFingerprint(rawToken), "/api/token/:id/key/rotate", true},
		{"plugin route", AccessTokenFingerprint(rawToken), AccessTokenFingerprint(rawToken), "/api/task-plugins/:key/versions/:version", true},
		{"usable reference", rawToken, auditSecretMask, "/api/token/:id", false},
		{"bare reference", secret, auditSecretMask, "/api/token/:id", false},
		{"64hex credential", rawHexKey, auditSecretMask, "/api/token/:id", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			for _, encoded := range []bool{false, true} {
				var reference any = test.ref
				if test.trusted {
					reference = NewAuditTokenReference(test.ref)
				}
				params := AuditFields{
					"token_ref":           reference,
					"token_id":            37,
					"code":                errorCode,
					"security_error_code": errorCode,
					"failure_reason":      "scope_denied",
					"route":               test.route,
					"password":            secret,
					"verification_code":   "739251",
					"nested":              map[string]string{"token_ref": rawHexKey},
					"nested_raw":          json.RawMessage(fmt.Sprintf(`{"token_ref":%q}`, rawHexKey)),
					"echo":                rawHexKey,
				}
				if encoded {
					raw, err := common.Marshal(params)
					require.NoError(t, err)
					require.NoError(t, common.Unmarshal(raw, &params))
				}
				entry := AuditLog{
					EventId: "reference-masking", TokenRef: test.ref, Route: test.route + "?token=" + secret,
					Content: "token_ref=" + test.ref + " code=" + errorCode + " " + test.route,
					Other: AuditOther{
						Op:        &AuditOperation{Params: params},
						AuditInfo: &AuditRequestInfo{Route: test.route, Path: test.route},
					},
				}
				if test.trusted {
					trustAuditSnapshotReference(&entry)
				}
				draft := AuditEventDraft{EventId: entry.EventId, TokenRef: entry.TokenRef, Route: entry.Route, Content: entry.Content, Other: &entry.Other}
				redactAuditDraftSecrets(&draft)
				require.NoError(t, draft.encodeMetadata())
				var envelope auditOutboxMetadata
				require.NoError(t, common.UnmarshalJsonStr(draft.ParamsJson, &envelope))
				require.NotNil(t, envelope.Other)
				entry = AuditLog{EventId: draft.EventId, TokenRef: draft.TokenRef, Route: draft.Route, Content: draft.Content, Other: *envelope.Other}
				RedactAuditSecrets(&entry)
				RedactAuditSecrets(&entry)
				assert.Equal(t, test.wantRef, entry.TokenRef)
				assert.Equal(t, test.route, entry.Route)
				require.NotNil(t, entry.Other.AuditInfo)
				assert.Equal(t, test.route, entry.Other.AuditInfo.Route)
				assert.Equal(t, test.route, entry.Other.AuditInfo.Path)
				assert.Equal(t, "token_ref=*** code="+errorCode+" "+test.route, entry.Content, "free text is not a trusted reference slot")
				require.NotNil(t, entry.Other.Op)
				raw, err := common.Marshal(entry.Other.Op.Params)
				require.NoError(t, err)
				assert.JSONEq(t, fmt.Sprintf(`{"token_ref":%q,"token_id":37,"code":%q,"security_error_code":%q,"failure_reason":"scope_denied","route":%q,"password":"***","verification_code":"***","nested":{"token_ref":"***"},"nested_raw":{"token_ref":"***"},"echo":"***"}`, test.wantRef, errorCode, errorCode, test.route), string(raw))
				stored, err := common.Marshal(entry)
				require.NoError(t, err)
				assert.NotContains(t, string(stored), secret)
				assert.NotContains(t, string(stored), rawToken)
				assert.NotContains(t, string(stored), rawHexKey)
				assert.NotContains(t, string(stored), "739251")
			}
		})
	}
}

func TestAuditOutboxSnapshotKeepsLegacyParamsShape(t *testing.T) {
	db := useAuditChainStore(t, "sqlite")
	previousDB := DB
	DB = db
	t.Cleanup(func() { DB = previousDB })
	require.NoError(t, MigrateAuditLogs())
	require.NoError(t, db.AutoMigrate(&AuditEventOutbox{}))
	ref := AccessTokenFingerprint("legacy-shape-PAT")
	draft := AuditEventDraft{EventId: "legacy-shape-with-ref", TokenRef: ref, Category: AuditCategoryOperation,
		Action: "channel.update", ParamsJson: `{"id":7,"changed_fields":[]}`}
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		_, err := EnqueueAuditEventTx(tx, draft)
		return err
	}))
	var queued AuditEventOutbox
	require.NoError(t, db.Where("event_id = ?", draft.EventId).Take(&queued).Error)
	assert.JSONEq(t, draft.ParamsJson, queued.ParamsJson, "a top-level server ref does not change the legacy params format")
	assert.Equal(t, ref, queued.TokenRef)
	require.NoError(t, deliverAuditEvent(t.Context(), &queued))
	var stored AuditLog
	require.NoError(t, db.Where("event_id = ?", draft.EventId).Take(&stored).Error)
	assert.Equal(t, ref, stored.TokenRef)
	RedactAuditSecrets(&stored)
	assert.Equal(t, ref, stored.TokenRef, "the delivered proof survives projection redaction")
}

func TestAuditTokenReferenceProofCannotAuthorizeOtherFields(t *testing.T) {
	const rawHexKey = "ac4d79ef820a6b15d367c8f0e5b9412adc6f8731e09ba5c2f468d07e3ab5916c"
	ref := AccessTokenFingerprint("source-PAT")
	original := AuditLog{EventId: "proof-source", TokenRef: ref, Other: AuditOther{Op: &AuditOperation{Params: AuditFields{"token_ref": NewAuditTokenReference(ref)}}}}
	trustAuditSnapshotReference(&original)
	RedactAuditSecrets(&original)
	require.NotNil(t, original.Other.ReferenceProof)
	for _, test := range []struct {
		name, event, value string
	}{
		{"other event", "proof-other", ref},
		{"substituted credential", "proof-source", rawHexKey},
	} {
		t.Run(test.name, func(t *testing.T) {
			entry := AuditLog{EventId: test.event, TokenRef: test.value, Content: test.value, Other: AuditOther{
				ReferenceProof: original.Other.ReferenceProof,
				Op: &AuditOperation{Params: AuditFields{
					"token_ref": test.value,
					"nested":    map[string]any{"token_ref": test.value, "trusted": true},
				}},
			}}
			RedactAuditSecrets(&entry)
			raw, err := common.Marshal(entry)
			require.NoError(t, err)
			assert.NotContains(t, string(raw), test.value)
			assert.Nil(t, entry.Other.ReferenceProof)
		})
	}
	conflicting := original
	conflicting.Other.Op = &AuditOperation{Params: AuditFields{"token_ref": ref, "api_key": ref}}
	RedactAuditSecrets(&conflicting)
	assert.Equal(t, auditSecretMask, conflicting.TokenRef, "a known credential cannot be restored through a proof")
	assert.Equal(t, auditSecretMask, conflicting.Other.Op.Params["token_ref"])
}

// TestAuditSecretMaskingDoesNotMutateCaller guards the shared-metadata contract:
// redaction writes a masked copy and never rewrites the caller's maps in place.
func TestAuditSecretMaskingDoesNotMutateCaller(t *testing.T) {
	const secret = "sup3r-s3cret-value"
	shared := AuditFields{"api_key": secret, "ordinary": "kept"}
	op := &AuditOperation{Action: "channel.update", Params: shared}
	entry := AuditLog{EventId: "mask-share", Category: AuditCategoryOperation, Other: AuditOther{Op: op}}

	RedactAuditSecrets(&entry)

	require.NotSame(t, op, entry.Other.Op, "redaction must not rewrite the shared operation")
	assert.Equal(t, secret, shared["api_key"], "the caller's shared map must stay untouched")
	assert.Equal(t, "***", entry.Other.Op.Params["api_key"])
	assert.Equal(t, "kept", entry.Other.Op.Params["ordinary"])

	// Repeated redaction is idempotent and never re-expands a mask.
	RedactAuditSecrets(&entry)
	assert.Equal(t, "***", entry.Other.Op.Params["api_key"])
	assert.Equal(t, "kept", entry.Other.Op.Params["ordinary"])
}

// TestAuditSecretDraftMasking proves a credential that reached a queued draft is
// masked in both the legacy params-only JSON and the versioned envelope form,
// because the outbox row itself is durable storage.
func TestAuditSecretDraftMasking(t *testing.T) {
	const secret = "sup3r-s3cret-value"

	t.Run("legacy-params", func(t *testing.T) {
		draft := AuditEventDraft{EventId: "draft-legacy", Category: AuditCategoryOperation, Action: "channel.update",
			ParamsJson: fmt.Sprintf(`{"password":%q}`, secret)}
		redactAuditDraftSecrets(&draft)
		assert.NotContains(t, draft.ParamsJson, secret)
		assert.Contains(t, draft.ParamsJson, auditSecretMask)
	})

	t.Run("versioned-envelope", func(t *testing.T) {
		metadata, err := common.Marshal(auditOutboxMetadata{Format: auditOutboxMetadataFormat, Other: &AuditOther{
			Op: &AuditOperation{Action: "channel.update", Params: AuditFields{"api_key": secret}},
		}})
		require.NoError(t, err)
		draft := AuditEventDraft{EventId: "draft-versioned", Category: AuditCategoryOperation, Action: "channel.update", ParamsJson: string(metadata)}
		redactAuditDraftSecrets(&draft)
		require.NotNil(t, draft.Other)
		assert.NotContains(t, draft.ParamsJson, secret)
		require.NotNil(t, draft.Other.Op)
		assert.Equal(t, auditSecretMask, draft.Other.Op.Params["api_key"])
	})

	t.Run("invalid-json", func(t *testing.T) {
		draft := AuditEventDraft{EventId: "draft-invalid", Category: AuditCategoryOperation, ParamsJson: `{"password":` + secret}
		redactAuditDraftSecrets(&draft)
		assert.NotContains(t, draft.ParamsJson, secret, "undecodable metadata must be replaced, never passed through")
	})
}

// TestMaskCredentialUnifiedMask proves a scheme-qualified credential keeps only
// its scheme and is masked whole, and that an already-masked header is accepted
// unchanged (idempotent) so a repeated pass cannot resurrect a partial secret.
func TestMaskCredentialUnifiedMask(t *testing.T) {
	assert.Equal(t, "Bearer ***", common.MaskCredential("Bearer sk-live-abcdefghijklmnop"))
	assert.Equal(t, "Bearer ***", common.MaskCredential("Bearer ***"))
	assert.Equal(t, "Basic ***", common.MaskCredential("Basic dXNlcjpwYXNz"))
	assert.Equal(t, "", common.MaskCredential(""))
	assert.Equal(t, "***", common.MaskCredential("x"))
	assert.LessOrEqual(t, len(common.MaskCredential("Bearer sk-live-abcdefghijklmnop")), 128)
}

func currentAuditChainGeneration(ctx context.Context) (int64, error) {
	var checkpoint AuditLog
	if err := LOG_DB.WithContext(ctx).Where("event_id = ?", AuditChainCheckpointEventId).Take(&checkpoint).Error; err != nil {
		return 0, err
	}
	return checkpoint.ChainGeneration, nil
}

func TestAuditChainKeyRotationKeepsWriting(t *testing.T) {
	db := useAuditChainStore(t, "sqlite")
	require.NoError(t, MigrateAuditLogs())
	originalKey := common.CryptoSecret
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		head, err := LockAuditChain(tx)
		if err != nil {
			return err
		}
		return RaiseAuditChainOutboxFence(tx, head, 17)
	}))
	for index, key := range []string{originalKey, "rotation-key-b", originalKey} {
		common.CryptoSecret = key
		require.NoError(t, WriteAuditLogEntry(context.Background(), AuditLog{EventId: fmt.Sprintf("rotation-%d", index), Category: AuditCategoryOperation}))
		head, err := loadAuditChainHead(db, false)
		require.NoError(t, err)
		require.NotNil(t, head)
		assert.EqualValues(t, 17, head.OutboxFenceSeq)
		assert.Empty(t, auditChainCheckpointFault(head))
		verification, err := VerifyAuditChain(context.Background())
		require.NoError(t, err)
		assert.EqualValues(t, index+1, verification.TotalRows)
		if index > 0 {
			assert.False(t, verification.Verifiable)
			assert.Equal(t, AuditChainStatusSecretChanged, verification.Reason)
		}
	}
	var checkpoint AuditLog
	require.NoError(t, db.Where("event_id = ?", AuditChainCheckpointEventId).Take(&checkpoint).Error)
	checkpoint.Other.Chain.KeyChanged = false
	require.NoError(t, db.Model(&checkpoint).Update("other", checkpoint.Other).Error)
	verification, err := VerifyAuditChain(context.Background())
	require.NoError(t, err)
	assert.False(t, verification.Verifiable, "changing an authenticated flag cannot restore trust")
	assert.Equal(t, AuditChainStatusCheckpointInvalid, verification.Reason)
}

func TestAuditChainOutboxFenceDatabaseMatrix(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			if dialect != "sqlite" && auditChainDSN(t, dialect) == "" {
				t.Skipf("no %s audit database configured", dialect)
			}
			db := useAuditChainStore(t, dialect)
			require.NoError(t, MigrateAuditLogs())
			// Fence the primary outbox before the first business append, without
			// introducing a second checkpoint or audit store.
			require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
				head, err := LockAuditChain(tx)
				if err != nil {
					return err
				}
				if err := RaiseAuditChainOutboxFence(tx, head, 41); err != nil {
					return err
				}
				assert.EqualValues(t, 41, head.OutboxFenceSeq)
				_, err = AppendAuditChainEntry(tx, &AuditLog{EventId: "fence-first", Category: AuditCategoryOperation})
				return err
			}))
			head, err := loadAuditChainHead(db, false)
			require.NoError(t, err)
			require.NotNil(t, head)
			assert.EqualValues(t, 41, head.OutboxFenceSeq)
			assert.EqualValues(t, 1, head.Seq)
			assert.Empty(t, auditChainCheckpointFault(head))

			// Raising, sealing and appending in one transaction must all see the
			// latest fence; stale deliveries cannot return after a clear.
			require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
				head, err := LockAuditChain(tx)
				if err != nil {
					return err
				}
				for _, seq := range []int64{55, 12, 55} {
					if err := RaiseAuditChainOutboxFence(tx, head, seq); err != nil {
						return err
					}
					assert.EqualValues(t, 55, head.OutboxFenceSeq)
				}
				require.Error(t, RaiseAuditChainOutboxFence(tx, head, -1))
				if err := SealAuditChainGeneration(tx, head, "audit_clear"); err != nil {
					return err
				}
				assert.EqualValues(t, 55, head.OutboxFenceSeq)
				if err := tx.Where("event_id = ?", "fence-first").Delete(&AuditLog{}).Error; err != nil {
					return err
				}
				_, err = AppendAuditChainEntry(tx, &AuditLog{EventId: "fence-tombstone", Category: AuditCategoryOperation})
				return err
			}))
			head, err = loadAuditChainHead(db, false)
			require.NoError(t, err)
			require.NotNil(t, head)
			assert.EqualValues(t, 55, head.OutboxFenceSeq)
			assert.EqualValues(t, 2, head.Generation)
			assert.EqualValues(t, 1, head.Seq)
			assert.Empty(t, auditChainCheckpointFault(head))

			rollback := errors.New("rollback fence")
			err = db.Transaction(func(tx *gorm.DB) error {
				head, err := LockAuditChain(tx)
				if err != nil {
					return err
				}
				if err := RaiseAuditChainOutboxFence(tx, head, 99); err != nil {
					return err
				}
				return rollback
			})
			require.ErrorIs(t, err, rollback)
			head, err = loadAuditChainHead(db, false)
			require.NoError(t, err)
			require.NotNil(t, head)
			assert.EqualValues(t, 55, head.OutboxFenceSeq, "rollback preserves the committed fence")
			verification, err := VerifyAuditChain(t.Context())
			require.NoError(t, err)
			assert.True(t, verification.Verifiable, verification.Reason)

			// The fence is authenticated metadata, not an unsigned JSON hint.
			var checkpoint AuditLog
			require.NoError(t, db.Where("event_id = ?", AuditChainCheckpointEventId).Take(&checkpoint).Error)
			require.NotNil(t, checkpoint.Other.Chain)
			checkpoint.Other.Chain.OutboxFenceSeq--
			require.NoError(t, db.Model(&checkpoint).Update("other", checkpoint.Other).Error)
			verification, err = VerifyAuditChain(t.Context())
			require.NoError(t, err)
			assert.False(t, verification.Verifiable)
			assert.Equal(t, AuditChainStatusCheckpointInvalid, verification.Reason)
			err = db.Transaction(func(tx *gorm.DB) error {
				_, err := LockAuditChain(tx)
				return err
			})
			assert.Error(t, err, "a forged fence cannot be re-signed by the next writer")
		})
	}
}

// A malformed outbox payload must still deliver the event, but the decode failure
// is a durable-storage log boundary too: the private bytes of the stored params
// (and the driver detail of a failed decode) must not reach application logs.
func TestAuditOutboxUnreadableParamsLogStaysPrivate(t *testing.T) {
	db := useAuditChainStore(t, "sqlite")
	previousDB := DB
	DB = db
	t.Cleanup(func() { DB = previousDB })
	require.NoError(t, MigrateAuditLogs())
	require.NoError(t, db.AutoMigrate(&AuditEventOutbox{}))

	// Syntactically invalid JSON that embeds private-looking material. A real
	// producer can reach this row when a historical encoder was interrupted or a
	// released release stored a truncated payload.
	privateParams := `{"password":"secret-storage-value","port":5432,"host":"private-db-host"`
	queued := AuditEventOutbox{
		EventId: "outbox-unreadable-params", Category: AuditCategoryOperation,
		Action: "channel.update", CreatedAt: common.GetTimestamp(), Success: true,
		Route: "/api/channel/", Content: "channel update", ParamsJson: privateParams,
	}
	require.NoError(t, db.Create(&queued).Error)

	var output bytes.Buffer
	common.LogWriterMu.Lock()
	previousWriter := gin.DefaultErrorWriter
	gin.DefaultErrorWriter = &output
	common.LogWriterMu.Unlock()
	t.Cleanup(func() {
		common.LogWriterMu.Lock()
		gin.DefaultErrorWriter = previousWriter
		common.LogWriterMu.Unlock()
	})

	require.NoError(t, deliverAuditEvent(t.Context(), &queued))

	common.LogWriterMu.Lock()
	logOutput := output.String()
	common.LogWriterMu.Unlock()
	assert.Contains(t, logOutput, queued.EventId, "the correlation of the malformed row is retained")
	assert.Contains(t, logOutput, "[ERR]")
	assert.Contains(t, logOutput, common.LogText("audit outbox %s parameters unreadable, delivering without them", queued.EventId),
		"a decode failure keeps a fixed operation diagnostic")
	assert.NotContains(t, logOutput, "unexpected end of JSON input",
		"the raw decoder cause is not a process-log field")
	for _, secret := range []string{"secret-storage-value", "private-db-host"} {
		assert.NotContains(t, logOutput, secret, "stored payload bytes must not be echoed into the process log")
	}

	// The event is still delivered without operation params rather than staying
	// permanently undeliverable.
	var stored AuditLog
	require.NoError(t, db.Where("event_id = ?", queued.EventId).Take(&stored).Error)
	assert.Equal(t, queued.Action, stored.Action)
}
