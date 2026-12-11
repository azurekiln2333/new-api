package model

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/QuantumNous/new-api/common"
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
			assert.Zero(t, auditChainCheckpointCount(t, db), "migration alone must not invent a checkpoint row")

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
			first := AuditLog{EventId: "chain-first", CreatedAt: 100, UserId: 1, ActorRole: common.RoleAdminUser, Category: AuditCategoryOperation, Content: "first"}
			require.NoError(t, WriteAuditLogEntry(context.Background(), first))
			assert.EqualValues(t, 1, auditChainCheckpointCount(t, db))
			var storedFirst AuditLog
			require.NoError(t, db.Where("event_id = ?", "chain-first").Take(&storedFirst).Error)
			assert.EqualValues(t, 1, storedFirst.ChainGeneration)
			assert.EqualValues(t, 1, storedFirst.ChainSeq)
			assert.Empty(t, storedFirst.ChainPrev)
			assert.NotEmpty(t, storedFirst.ChainHash)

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
			verification, err := VerifyAuditChain(context.Background())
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

			// Reinsert the deleted row verbatim with its original chain
			// columns; a fresh append would take a larger sequence and prove
			// nothing about the stored chain.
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
			require.NoError(t, db.Where("event_id = ?", AuditChainCheckpointEventId).Take(&sealed).Error)
			require.NotNil(t, sealed.Other.Chain)
			assert.Equal(t, "clear", sealed.Other.Chain.Reason)
			assert.NotEmpty(t, sealed.Other.Chain.PriorHash, "the sealed generation must retain the prior head as evidence")

			// The internal checkpoint is never a business audit row.
			logs, _, err := GetAuditLogs(AuditLogFilter{}, 0, 100, common.RoleRootUser)
			require.NoError(t, err)
			for _, entry := range logs {
				assert.NotEqual(t, AuditChainCheckpointEventId, entry.EventId, "the internal checkpoint must be excluded from audit listings")
			}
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

func currentAuditChainGeneration(ctx context.Context) (int64, error) {
	var checkpoint AuditLog
	if err := LOG_DB.WithContext(ctx).Where("event_id = ?", AuditChainCheckpointEventId).Take(&checkpoint).Error; err != nil {
		return 0, err
	}
	return checkpoint.ChainGeneration, nil
}
