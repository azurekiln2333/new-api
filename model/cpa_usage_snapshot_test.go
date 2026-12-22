package model

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// cpaUsageTestDialect resolves the engine selector. TEST_CPA_DIALECT wins so a
// caller that exports only that name (the router fixture convention) never
// silently falls back to SQLite; TEST_TASK_DB_DIALECT stays supported for the
// existing model matrix jobs.
func cpaUsageTestDialect() string {
	if dialect := os.Getenv("TEST_CPA_DIALECT"); dialect != "" {
		return dialect
	}
	if dialect := os.Getenv("TEST_TASK_DB_DIALECT"); dialect != "" {
		return dialect
	}
	return "sqlite"
}

// cpaUsageTestDSN returns the real database DSN for a dialect and reports
// whether a non-SQLite selection has one. A selected dialect without its DSN
// must fail the fixture instead of quietly using SQLite.
func cpaUsageTestDSN(dialect string) (string, bool) {
	switch dialect {
	case "sqlite":
		return "local", true
	case "mysql":
		dsn := os.Getenv("TEST_MYSQL_DSN")
		return dsn, dsn != ""
	case "postgres":
		dsn := os.Getenv("TEST_POSTGRES_DSN")
		return dsn, dsn != ""
	}
	return "", false
}

func cpaUsageTestStore(t *testing.T) *gorm.DB {
	t.Helper()
	dialect := cpaUsageTestDialect()
	t.Setenv("CRYPTO_SECRET", "synthetic-cpa-usage-snapshot-key")
	var driver gorm.Dialector
	switch dialect {
	case "sqlite":
		previousPath := common.SQLitePath
		common.SQLitePath = filepath.Join(t.TempDir(), "cpa-usage.db") + "?_pragma=busy_timeout(30000)&_pragma=journal_mode(WAL)"
		t.Cleanup(func() { common.SQLitePath = previousPath })
		driver = sqlite.Open(common.SQLitePath)
	case "mysql":
		dsn, ok := cpaUsageTestDSN(dialect)
		require.True(t, ok, "TEST_CPA_DIALECT/TEST_TASK_DB_DIALECT requested mysql but TEST_MYSQL_DSN is unset")
		driver = mysql.Open(dsn)
	case "postgres":
		dsn, ok := cpaUsageTestDSN(dialect)
		require.True(t, ok, "TEST_CPA_DIALECT/TEST_TASK_DB_DIALECT requested postgres but TEST_POSTGRES_DSN is unset")
		driver = postgres.New(postgres.Config{DSN: dsn, PreferSimpleProtocol: true})
	default:
		t.Fatalf("unsupported test dialect %q", dialect)
	}
	database, err := gorm.Open(driver, &gorm.Config{Logger: logger.Discard})
	require.NoError(t, err)
	// A dialect that was requested must actually be connected. Otherwise a
	// missing driver or a stale connection could make the matrix pass on the
	// wrong engine.
	require.Equal(t, dialect, database.Dialector.Name(), "the requested test dialect must match the connected engine")
	connection, err := database.DB()
	require.NoError(t, err)
	connection.SetMaxOpenConns(2)
	previousDB, previousType := DB, common.MainDatabaseType()
	DB = database
	common.SetMainDatabaseType(common.DatabaseType(dialect))
	t.Cleanup(func() {
		DB = previousDB
		common.SetMainDatabaseType(previousType)
		assert.NoError(t, connection.Close())
	})
	all := []any{&Account{}, &Proxy{}, &CPASource{}, &CPACredentialUsageSnapshot{}}
	require.NoError(t, database.Migrator().DropTable(all...))
	t.Cleanup(func() {
		assert.NoError(t, database.Migrator().DropTable(all...))
	})
	return database
}

func TestCPAUsageTestStoreRejectsMissingDialectDSN(t *testing.T) {
	// A requested dialect must fail closed when its real database is absent;
	// it must never quietly fall back to SQLite.
	t.Setenv("TEST_MYSQL_DSN", "")
	t.Setenv("TEST_POSTGRES_DSN", "")
	t.Setenv("TEST_CPA_DIALECT", "mysql")
	t.Setenv("TEST_TASK_DB_DIALECT", "postgres")
	assert.Equal(t, "mysql", cpaUsageTestDialect(), "TEST_CPA_DIALECT wins over the older selector")
	dsn, ok := cpaUsageTestDSN("mysql")
	assert.False(t, ok, "a requested mysql dialect without TEST_MYSQL_DSN is not usable")
	assert.Empty(t, dsn)
	dsn, ok = cpaUsageTestDSN("postgres")
	assert.False(t, ok, "a requested postgres dialect without TEST_POSTGRES_DSN is not usable")
	assert.Empty(t, dsn)
	dsn, ok = cpaUsageTestDSN("sqlite")
	assert.True(t, ok, "the SQLite default needs no external DSN")
	assert.Equal(t, "local", dsn)
	t.Setenv("TEST_CPA_DIALECT", "")
	assert.Equal(t, "postgres", cpaUsageTestDialect(), "the older selector is still honoured")
}

func TestCPAUsageSnapshotDatabaseMatrix(t *testing.T) {
	database := cpaUsageTestStore(t)
	recorder := &migrationSQLRecorder{}
	migrator := database.Session(&gorm.Session{Logger: recorder})
	require.NoError(t, migrator.AutoMigrate(&CPASource{}, &CPACredentialUsageSnapshot{}))
	assert.True(t, database.Migrator().HasIndex(&CPACredentialUsageSnapshot{}, "idx_cpa_credential_usage_identity"))
	assert.True(t, database.Migrator().HasColumn(&CPACredentialUsageSnapshot{}, "last_attempt_at"))
	recorder.reset()
	require.NoError(t, migrator.AutoMigrate(&CPASource{}, &CPACredentialUsageSnapshot{}))
	assert.Empty(t, recorder.schemaMutations(), "repeat migration performs no DDL")

	// Upgrade a table created without the rotation column, then run migration
	// again to prove the upgrade keeps data and stays idempotent.
	legacy := CPACredentialUsageSnapshot{Id: 9999, SourceID: 1, AuthIndex: "legacy", AuthIndexHash: CPAUsageAuthIndexHash("legacy"),
		SourceRevision: "rev-legacy", Provider: "kimi", UsageJSON: `{"legacy":true}`, FetchedAt: 42, UpdatedAt: 42}
	require.NoError(t, database.Migrator().DropColumn(&CPACredentialUsageSnapshot{}, "last_attempt_at"))
	require.NoError(t, database.Exec(
		"INSERT INTO cpa_credential_usage_snapshot (id, source_id, auth_index, auth_index_hash, source_revision, provider, usage_json, fetched_at, error_code, error_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)",
		legacy.Id, legacy.SourceID, legacy.AuthIndex, legacy.AuthIndexHash, legacy.SourceRevision, legacy.Provider,
		legacy.UsageJSON, legacy.FetchedAt, "", int64(0), legacy.UpdatedAt,
	).Error)
	require.NoError(t, migrator.AutoMigrate(&CPACredentialUsageSnapshot{}))
	assert.True(t, database.Migrator().HasColumn(&CPACredentialUsageSnapshot{}, "last_attempt_at"))
	var upgraded CPACredentialUsageSnapshot
	require.NoError(t, database.Where("id = ?", legacy.Id).First(&upgraded).Error)
	assert.Equal(t, `{"legacy":true}`, upgraded.UsageJSON)
	assert.Equal(t, int64(42), upgraded.FetchedAt)
	assert.Zero(t, upgraded.LastAttemptAt)
	recorder.reset()
	require.NoError(t, migrator.AutoMigrate(&CPACredentialUsageSnapshot{}))
	assert.Empty(t, recorder.schemaMutations(), "migration after upgrading a legacy row performs no DDL")

	now := time.Now().Unix()
	source := CPASource{Name: "source", BaseURL: "https://cpa.example.test", Enabled: true, Revision: "rev-1", CreatedTime: now, UpdatedTime: now}
	require.NoError(t, database.Create(&source).Error)
	other := CPASource{Name: "other", BaseURL: "https://cpa2.example.test", Enabled: true, Revision: "rev-1", CreatedTime: now, UpdatedTime: now}
	require.NoError(t, database.Create(&other).Error)

	ctx := context.Background()
	usage := `{"quota_buckets":[{"id":"five-hour","kind":"rolling_percent","unit":"percent","state":"known","utilization":12.5}]}`

	written, err := SaveCPAUsageSnapshot(ctx, database, CPAUsageSnapshotWrite{
		SourceID: source.Id, AuthIndex: "index-a", Provider: "kimi", Revision: "rev-1", UsageJSON: usage, FetchedAt: 1000,
	})
	require.NoError(t, err)
	require.True(t, written)

	stored, err := GetCPAUsageSnapshots(ctx, database, source.Id, "rev-1")
	require.NoError(t, err)
	require.NotNil(t, stored["index-a"])
	assert.Equal(t, usage, stored["index-a"].UsageJSON)
	assert.Equal(t, int64(1000), stored["index-a"].FetchedAt)
	assert.Empty(t, stored["index-a"].ErrorCode)

	byRevision, err := GetCPAUsageSnapshotsByRevision(ctx, database, "rev-1")
	require.NoError(t, err)
	require.NotNil(t, byRevision["index-a"])
	assert.Equal(t, usage, byRevision["index-a"].UsageJSON, "legacy lists overlay snapshots by the shared revision")

	// A failure records only the error; the last successful usage survives.
	written, err = SaveCPAUsageSnapshot(ctx, database, CPAUsageSnapshotWrite{
		SourceID: source.Id, AuthIndex: "index-a", Provider: "kimi", Revision: "rev-1", ErrorCode: "rate_limit", ErrorAt: 2000,
	})
	require.NoError(t, err)
	require.True(t, written)
	stored, err = GetCPAUsageSnapshots(ctx, database, source.Id, "rev-1")
	require.NoError(t, err)
	assert.Equal(t, usage, stored["index-a"].UsageJSON)
	assert.Equal(t, int64(1000), stored["index-a"].FetchedAt)
	assert.Equal(t, "rate_limit", stored["index-a"].ErrorCode)
	assert.Equal(t, int64(2000), stored["index-a"].ErrorAt)

	updated := `{"quota_buckets":[{"id":"weekly","kind":"rolling_percent","unit":"percent","state":"known","utilization":40}]}`
	written, err = SaveCPAUsageSnapshot(ctx, database, CPAUsageSnapshotWrite{
		SourceID: source.Id, AuthIndex: "index-a", Provider: "kimi", Revision: "rev-1", UsageJSON: updated, FetchedAt: 3000,
	})
	require.NoError(t, err)
	require.True(t, written)
	stored, err = GetCPAUsageSnapshots(ctx, database, source.Id, "rev-1")
	require.NoError(t, err)
	assert.Equal(t, updated, stored["index-a"].UsageJSON)
	assert.Equal(t, int64(3000), stored["index-a"].FetchedAt)
	assert.Empty(t, stored["index-a"].ErrorCode)
	assert.Zero(t, stored["index-a"].ErrorAt)

	// A superseded revision can no longer write.
	written, err = SaveCPAUsageSnapshot(ctx, database, CPAUsageSnapshotWrite{
		SourceID: source.Id, AuthIndex: "index-a", Provider: "kimi", Revision: "rev-0", UsageJSON: `{"stale":true}`, FetchedAt: 4000,
	})
	require.NoError(t, err)
	assert.False(t, written)
	stored, err = GetCPAUsageSnapshots(ctx, database, source.Id, "rev-1")
	require.NoError(t, err)
	assert.Equal(t, updated, stored["index-a"].UsageJSON, "stale revision must not overwrite")

	// A settings/source revision bump supersedes every older snapshot.
	require.NoError(t, database.Model(&CPASource{}).Where("id = ?", source.Id).Update("revision", "rev-2").Error)
	written, err = SaveCPAUsageSnapshot(ctx, database, CPAUsageSnapshotWrite{
		SourceID: source.Id, AuthIndex: "index-a", Provider: "kimi", Revision: "rev-2", UsageJSON: updated, FetchedAt: 5000,
	})
	require.NoError(t, err)
	require.True(t, written)
	stored, err = GetCPAUsageSnapshots(ctx, database, source.Id, "rev-2")
	require.NoError(t, err)
	assert.Equal(t, int64(5000), stored["index-a"].FetchedAt)
	old, err := GetCPAUsageSnapshots(ctx, database, source.Id, "rev-1")
	require.NoError(t, err)
	assert.Empty(t, old, "snapshots from a superseded revision are not served")

	written, err = SaveCPAUsageSnapshot(ctx, database, CPAUsageSnapshotWrite{
		SourceID: source.Id, AuthIndex: "index-a", Provider: "kimi", Revision: "rev-1", UsageJSON: `{"late":true}`, FetchedAt: 6000,
	})
	require.NoError(t, err)
	assert.False(t, written)

	// One auth index can appear under multiple sources with independent rows.
	written, err = SaveCPAUsageSnapshot(ctx, database, CPAUsageSnapshotWrite{
		SourceID: other.Id, AuthIndex: "index-a", Provider: "kimi", Revision: "rev-1", UsageJSON: usage, FetchedAt: 7000,
	})
	require.NoError(t, err)
	require.True(t, written)
	otherStored, err := GetCPAUsageSnapshots(ctx, database, other.Id, "rev-1")
	require.NoError(t, err)
	require.Len(t, otherStored, 1)

	require.NoError(t, DeleteCPAUsageSnapshotsForSourceTx(database, source.Id))
	var remaining int64
	require.NoError(t, database.Model(&CPACredentialUsageSnapshot{}).Where("source_id = ?", source.Id).Count(&remaining).Error)
	assert.Zero(t, remaining)
	otherStored, err = GetCPAUsageSnapshots(ctx, database, other.Id, "rev-1")
	require.NoError(t, err)
	assert.Len(t, otherStored, 1, "deleting one source must not touch another source's snapshots")

	duplicate := CPACredentialUsageSnapshot{SourceID: other.Id, AuthIndex: "index-a", AuthIndexHash: CPAUsageAuthIndexHash("index-a")}
	assert.Error(t, database.Create(&duplicate).Error, "identity is unique per source")
}

func TestCPAUsageSnapshotRefreshQueue(t *testing.T) {
	database := cpaUsageTestStore(t)
	require.NoError(t, database.AutoMigrate(&CPASource{}, &CPACredentialUsageSnapshot{}))

	now := time.Now().Unix()
	source := CPASource{Name: "source", BaseURL: "https://cpa.example.test", Enabled: true, Revision: "rev-1", CreatedTime: now, UpdatedTime: now}
	require.NoError(t, database.Create(&source).Error)
	ctx := context.Background()

	for _, row := range []struct {
		authIndex string
		fetchedAt int64
		errorAt   int64
	}{
		{"fresh", now, 0},
		{"stale", now - 3600, 0},
		{"errored", 0, now - 60},
	} {
		require.NoError(t, database.Create(&CPACredentialUsageSnapshot{
			SourceID: source.Id, AuthIndex: row.authIndex, AuthIndexHash: CPAUsageAuthIndexHash(row.authIndex),
			SourceRevision: "rev-1", Provider: "kimi", UsageJSON: `{"ok":true}`, FetchedAt: row.fetchedAt, ErrorAt: row.errorAt, UpdatedAt: now,
		}).Error)
	}
	// A row written under an older source revision is not served and is queued
	// for a fresh fetch even when its timestamps look fresh.
	require.NoError(t, database.Create(&CPACredentialUsageSnapshot{
		SourceID: source.Id, AuthIndex: "superseded", AuthIndexHash: CPAUsageAuthIndexHash("superseded"),
		SourceRevision: "rev-0", Provider: "kimi", UsageJSON: `{"stale":true}`, FetchedAt: now, UpdatedAt: now,
	}).Error)

	candidates, err := ListCPAUsageRefreshCandidates(ctx, database, now-1800, 10)
	require.NoError(t, err)
	indexes := make([]string, 0, len(candidates))
	for _, candidate := range candidates {
		indexes = append(indexes, candidate.AuthIndex)
	}
	assert.ElementsMatch(t, []string{"stale", "errored", "superseded"}, indexes)
	stored, err := GetCPAUsageSnapshots(ctx, database, source.Id, "rev-1")
	require.NoError(t, err)
	assert.NotContains(t, stored, "superseded")
	for _, candidate := range candidates {
		assert.Equal(t, source.Id, candidate.SourceID)
		assert.Equal(t, "rev-1", candidate.Revision)
	}
}

func TestCPAUsageRefreshQueueRotatesSkippedCandidates(t *testing.T) {
	database := cpaUsageTestStore(t)
	require.NoError(t, database.AutoMigrate(&CPASource{}, &CPACredentialUsageSnapshot{}))
	ctx := context.Background()
	now := time.Now().Unix()

	// One source holds 201 stale rows that every cycle skips (unsupported
	// provider), and a second source holds one row that must still be reached.
	stuck := CPASource{Name: "stuck", BaseURL: "https://cpa.example.test", Enabled: true, Revision: "rev-stuck", CreatedTime: now, UpdatedTime: now}
	require.NoError(t, database.Create(&stuck).Error)
	rows := make([]CPACredentialUsageSnapshot, 0, 201)
	for index := range 201 {
		authIndex := fmt.Sprintf("stuck-%03d", index)
		rows = append(rows, CPACredentialUsageSnapshot{
			SourceID: stuck.Id, AuthIndex: authIndex, AuthIndexHash: CPAUsageAuthIndexHash(authIndex),
			SourceRevision: "rev-stuck", Provider: "vertex", FetchedAt: now - 7200, UpdatedAt: now - 7200,
		})
	}
	require.NoError(t, database.CreateInBatches(&rows, 50).Error)
	other := CPASource{Name: "other", BaseURL: "https://cpa2.example.test", Enabled: true, Revision: "rev-other", CreatedTime: now, UpdatedTime: now}
	require.NoError(t, database.Create(&other).Error)
	require.NoError(t, database.Create(&CPACredentialUsageSnapshot{
		SourceID: other.Id, AuthIndex: "waiting", AuthIndexHash: CPAUsageAuthIndexHash("waiting"),
		SourceRevision: "rev-other", Provider: "kimi", FetchedAt: now - 7200, UpdatedAt: now - 7200,
	}).Error)

	// A batch smaller than the stuck source must still make progress: after
	// touching the processed rows, their attempt timestamp moves them behind
	// the rows nobody examined yet.
	first, err := ListCPAUsageRefreshCandidates(ctx, database, now-1800, 200)
	require.NoError(t, err)
	require.Len(t, first, 200)
	for _, candidate := range first {
		assert.Equal(t, stuck.Id, candidate.SourceID, "the oldest rows stay first while untouched")
	}
	require.NoError(t, TouchCPAUsageRefreshAttempt(ctx, database, first))

	second, err := ListCPAUsageRefreshCandidates(ctx, database, now-1800, 200)
	require.NoError(t, err)
	require.Len(t, second, 200)
	// The two rows nobody examined yet come first; the rotated rows follow.
	assert.Equal(t, stuck.Id, second[0].SourceID)
	assert.Equal(t, "stuck-200", second[0].AuthIndex)
	assert.Equal(t, other.Id, second[1].SourceID, "the second source is reached once the first is rotated")
	assert.Equal(t, "waiting", second[1].AuthIndex)
	assert.Equal(t, "stuck-000", second[2].AuthIndex, "rotated rows follow the untouched ones")

	// Rotation never changes what the browser displays.
	stored, err := GetCPAUsageSnapshots(ctx, database, other.Id, "rev-other")
	require.NoError(t, err)
	require.NotNil(t, stored["waiting"])
	assert.Equal(t, int64(now-7200), stored["waiting"].FetchedAt)
	assert.Zero(t, stored["waiting"].ErrorAt)
	assert.Empty(t, stored["waiting"].ErrorCode)
	stored, err = GetCPAUsageSnapshots(ctx, database, stuck.Id, "rev-stuck")
	require.NoError(t, err)
	require.Len(t, stored, 201)
	assert.Equal(t, int64(now-7200), stored["stuck-000"].FetchedAt)
}

func TestCPAUsageAuthIndexHash(t *testing.T) {
	digest := CPAUsageAuthIndexHash("index-a")
	assert.Len(t, digest, 64)
	assert.Equal(t, digest, CPAUsageAuthIndexHash("index-a"))
	assert.NotEqual(t, digest, CPAUsageAuthIndexHash("INDEX-A"), "identity hashes exact bytes")
}

func TestBatchUpdateAccounts(t *testing.T) {
	database := cpaUsageTestStore(t)
	require.NoError(t, database.AutoMigrate(&Account{}, &Proxy{}))

	now := time.Now().Unix()
	account := Account{Name: "one", Platform: "anthropic", Type: "oauth", Status: "active", Concurrency: 3, Priority: 50, Weight: 1,
		RateMultiplier: 1, CreatedTime: now, UpdatedTime: now, Extra: "{}"}
	require.NoError(t, database.Create(&account).Error)
	proxy := Proxy{Name: "proxy", Protocol: "http", Host: "127.0.0.1", Port: 8080, Status: "active"}
	require.NoError(t, database.Create(&proxy).Error)

	status, priority, weight, concurrency, rate, proxyID := "disabled", 7, uint(5), 9, 0.5, proxy.Id
	results, err := BatchUpdateAccounts(context.Background(), []int{account.Id, 99999}, AccountPatch{
		Status: &status, Priority: &priority, Weight: &weight, Concurrency: &concurrency, RateMultiplier: &rate, ProxyID: &proxyID,
	})
	require.NoError(t, err)
	require.Len(t, results, 2)
	assert.True(t, results[0].Success)
	assert.False(t, results[1].Success)
	assert.Equal(t, 99999, results[1].ID)

	var stored Account
	require.NoError(t, database.First(&stored, account.Id).Error)
	assert.Equal(t, "disabled", stored.Status)
	assert.Equal(t, 7, stored.Priority)
	assert.Equal(t, uint(5), stored.Weight)
	assert.Equal(t, 9, stored.Concurrency)
	assert.Equal(t, 0.5, stored.RateMultiplier)
	require.NotNil(t, stored.ProxyId)
	assert.Equal(t, proxy.Id, *stored.ProxyId)
	assert.Equal(t, "one", stored.Name, "fields outside the patch are untouched")

	invalid, badWeight := "active", uint(MaxAccountWeight+1)
	results, err = BatchUpdateAccounts(context.Background(), []int{account.Id}, AccountPatch{Status: &invalid, Weight: &badWeight})
	require.Error(t, err)
	assert.Nil(t, results, "an invalid patch fails before touching any account")

	zero := 0
	results, err = BatchUpdateAccounts(context.Background(), []int{account.Id}, AccountPatch{ProxyID: &zero})
	require.NoError(t, err)
	require.Len(t, results, 1)
	assert.True(t, results[0].Success)
	require.NoError(t, database.First(&stored, account.Id).Error)
	assert.Nil(t, stored.ProxyId, "proxy_id 0 unbinds like the single-edit API")

	results, err = BatchUpdateAccounts(context.Background(), []int{99999, account.Id}, AccountPatch{Status: &invalid})
	require.NoError(t, err)
	require.Len(t, results, 2)
	assert.False(t, results[0].Success)
	assert.True(t, results[1].Success)
	require.NoError(t, database.First(&stored, account.Id).Error)
	assert.Equal(t, "active", stored.Status)
}
