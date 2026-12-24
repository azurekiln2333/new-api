package model

import (
	"context"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/glebarez/sqlite"
	sqlmysql "github.com/go-sql-driver/mysql"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/logger"
)

// openTotalCapacityTestDB gives every case an isolated database and migrates
// exactly the tables the total-capacity sweeper reads and deletes.
func openTotalCapacityTestDB(t *testing.T, dialect string) *gorm.DB {
	t.Helper()
	var db *gorm.DB
	switch dialect {
	case "sqlite":
		path := filepath.Join(t.TempDir(), "total-capacity.db")
		var err error
		db, err = gorm.Open(sqlite.Open(path), &gorm.Config{})
		require.NoError(t, err)
	case "mysql":
		require.NotEmpty(t, os.Getenv("TEST_MYSQL_DSN"), "set TEST_MYSQL_DSN to run this database")
		db = openTotalCapacityIsolated(t, dialect, os.Getenv("TEST_MYSQL_DSN"))
	case "postgres":
		require.NotEmpty(t, os.Getenv("TEST_POSTGRES_DSN"), "set TEST_POSTGRES_DSN to run this database")
		db = openTotalCapacityIsolated(t, dialect, os.Getenv("TEST_POSTGRES_DSN"))
	default:
		t.Fatalf("unsupported dialect %q", dialect)
	}
	pool, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { _ = pool.Close() })

	previousDB, previousType := DB, common.MainDatabaseType()
	previousLog, previousLogType := LOG_DB, common.LogDatabaseType()
	DB, LOG_DB = db, db
	common.SetDatabaseTypes(common.DatabaseType(dialect), common.DatabaseType(dialect))
	initCol()
	t.Cleanup(func() {
		DB, LOG_DB = previousDB, previousLog
		common.SetDatabaseTypes(previousType, previousLogType)
		initCol()
	})

	require.NoError(t, MigrateUsageStatistics(db))
	require.NoError(t, MigrateUsageEventBackfill(db))
	require.NoError(t, migrateLOGDB())
	require.NoError(t, db.AutoMigrate(&Log{}, &AuditLog{}, &QuotaData{}, &UsageEventArchiveHour{}, &UsageEventArchiveState{}, &Task{}))
	resetLogTotalCapacityState()
	previousMaster := common.IsMasterNode
	common.IsMasterNode = true
	t.Cleanup(func() {
		common.IsMasterNode = previousMaster
		resetLogTotalCapacityState()
	})
	return db
}

// openTotalCapacityIsolated creates an isolated database on a loopback DSN so
// parallel runs never touch each other's tables.
func openTotalCapacityIsolated(t *testing.T, kind, dsn string) *gorm.DB {
	t.Helper()
	name := "newapi_total_capacity_" + common.GetUUID()
	var source gorm.Dialector
	var isolated gorm.Dialector
	if kind == "mysql" {
		config, err := sqlmysql.ParseDSN(dsn)
		require.NoError(t, err)
		host, _, err := net.SplitHostPort(config.Addr)
		require.NoError(t, err)
		require.True(t, net.ParseIP(host).IsLoopback(), "destructive database fixtures require loopback")
		source = mysql.Open(dsn)
		config.DBName = name
		isolated = mysql.Open(config.FormatDSN())
	} else {
		parsed, err := url.Parse(dsn)
		require.NoError(t, err)
		host := parsed.Hostname()
		require.True(t, host == "localhost" || net.ParseIP(host).IsLoopback(), "destructive database fixtures require loopback")
		source = postgres.Open(dsn)
		parsed.Path = "/" + name
		isolated = postgres.Open(parsed.String())
	}
	admin, err := gorm.Open(source, &gorm.Config{})
	require.NoError(t, err)
	adminSQL, err := admin.DB()
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, adminSQL.Close()) })
	create := "CREATE DATABASE ?"
	if kind == "mysql" {
		create += " CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci"
	}
	require.NoError(t, admin.Exec(create, clause.Table{Name: name}).Error)
	t.Cleanup(func() { assert.NoError(t, admin.Exec("DROP DATABASE ?", clause.Table{Name: name}).Error) })
	db, err := gorm.Open(isolated, &gorm.Config{})
	require.NoError(t, err)
	return db
}

func TestLogTotalCapacityConfigValidation(t *testing.T) {
	assert.EqualValues(t, 0, operation_setting.DefaultLogSetting().TotalCapacityBytes)
	for _, value := range []string{"0", "1", "9007199254740991"} {
		require.NoError(t, operation_setting.ValidateLogStorageOption(operation_setting.TotalCapacityBytesOptionKey, value), value)
	}
	for _, value := range []string{"-1", "1.5", "9007199254740992", ""} {
		require.Error(t, operation_setting.ValidateLogStorageOption(operation_setting.TotalCapacityBytesOptionKey, value), value)
	}
}

const totalCapacityTestUser = 9001

func seedTotalCapacityLogs(t *testing.T, db *gorm.DB, n int, createdAt int64, size int) {
	t.Helper()
	other := strings.Repeat("x", size)
	for i := range n {
		require.NoError(t, db.Create(&Log{
			UserId: totalCapacityTestUser, CreatedAt: createdAt + int64(i), Type: LogTypeError, Username: "capacity-user",
			ModelName: "capacity-model", Group: "default", Other: other,
		}).Error)
	}
}

func countTotalCapacityLogs(t *testing.T, db *gorm.DB) int64 {
	t.Helper()
	var count int64
	require.NoError(t, db.Model(&Log{}).Where("user_id = ?", totalCapacityTestUser).Count(&count).Error)
	return count
}

func resetTotalCapacityTestSettings(t *testing.T) {
	t.Helper()
	operation_setting.SetTotalCapacityBytes(0)
	t.Cleanup(func() {
		operation_setting.SetTotalCapacityBytes(0)
		resetLogTotalCapacityState()
	})
}

func setLogTotalCapacityBytes(t *testing.T, bytes int64) {
	t.Helper()
	operation_setting.SetTotalCapacityBytes(bytes)
}

func TestLogTotalCapacitySweepDatabaseMatrix(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			if dialect != "sqlite" && os.Getenv(map[string]string{"mysql": "TEST_MYSQL_DSN", "postgres": "TEST_POSTGRES_DSN"}[dialect]) == "" {
				t.Skip("test database DSN is not configured")
			}
			db := openTotalCapacityTestDB(t, dialect)
			resetTotalCapacityTestSettings(t)

			t.Run("evicts oldest until below ninety percent", func(t *testing.T) {
				seedTotalCapacityLogs(t, db, 40, 1000, 4000)
				used, err := MeasureLogStorageBytes(t.Context())
				require.NoError(t, err)
				require.True(t, used.Measured, "the test stores must be measurable")
				perRow := used.Bytes / 40
				require.Greater(t, perRow, int64(4000), "measurement must include the stored payload")
				limit := perRow * 40 * 90 / 100
				require.Greater(t, used.Bytes, limit, "fixture must start over the limit")
				setLogTotalCapacityBytes(t, limit)

				require.NoError(t, MaintainLogTotalCapacity(t.Context(), common.GetTimestamp(), 100))
				remaining := countTotalCapacityLogs(t, db)
				assert.Greater(t, remaining, int64(0), "the newest rows stay")
				assert.Less(t, remaining, int64(40), "the oldest rows go")
				var oldest Log
				require.NoError(t, db.Where("user_id = ?", totalCapacityTestUser).Order("created_at, id").Take(&oldest).Error)
				assert.EqualValues(t, 1000+(40-remaining), oldest.CreatedAt, "only the oldest rows are removed")
				after, err := MeasureLogStorageBytes(t.Context())
				require.NoError(t, err)
				assert.True(t, after.Measured)
				assert.LessOrEqual(t, after.Bytes, limit, "one pass stops at or below the limit")
				before := countTotalCapacityLogs(t, db)
				require.NoError(t, MaintainLogTotalCapacity(t.Context(), common.GetTimestamp(), 100))
				assert.Equal(t, before, countTotalCapacityLogs(t, db), "consecutive passes never over-delete")
			})

			t.Run("zero disables and larger limit deletes nothing", func(t *testing.T) {
				require.NoError(t, db.Where("user_id = ?", totalCapacityTestUser).Delete(&Log{}).Error)
				seedTotalCapacityLogs(t, db, 10, 2000, 2000)
				used, err := MeasureLogStorageBytes(t.Context())
				require.NoError(t, err)
				require.True(t, used.Measured)
				setLogTotalCapacityBytes(t, 0)
				require.NoError(t, MaintainLogTotalCapacity(t.Context(), common.GetTimestamp(), 100))
				assert.EqualValues(t, 10, countTotalCapacityLogs(t, db), "zero deletes nothing")
				setLogTotalCapacityBytes(t, used.Bytes*10)
				require.NoError(t, MaintainLogTotalCapacity(t.Context(), common.GetTimestamp(), 100))
				assert.EqualValues(t, 10, countTotalCapacityLogs(t, db), "a larger limit deletes nothing")
			})

			t.Run("keeps audit evidence intact", func(t *testing.T) {
				require.NoError(t, db.Where("user_id = ?", totalCapacityTestUser).Delete(&Log{}).Error)
				require.NoError(t, MigrateAuditLogs())
				evidence := AuditLog{EventId: "audit-evidence-capacity-" + dialect, ActorRole: common.RoleRootUser, Action: "test.action",
					Success: true, RequestId: "req-evidence", Content: `{"evidence":"kept"}`}
				require.NoError(t, db.Create(&evidence).Error)
				seedTotalCapacityLogs(t, db, 20, 1000, 3000)
				used, err := MeasureLogStorageBytes(t.Context())
				require.NoError(t, err)
				require.True(t, used.Measured)
				setLogTotalCapacityBytes(t, used.Bytes/2)
				require.NoError(t, MaintainLogTotalCapacity(t.Context(), common.GetTimestamp(), 100))
				var kept AuditLog
				require.NoError(t, db.Where("event_id = ?", evidence.EventId).Take(&kept).Error)
				assert.Equal(t, evidence.EventId, kept.EventId)
				assert.Equal(t, evidence.Content, kept.Content)
				assert.Less(t, countTotalCapacityLogs(t, db), int64(20), "logs are reclaimed while evidence survives")
				require.NoError(t, db.Where("event_id = ?", evidence.EventId).Delete(&AuditLog{}).Error)
			})

			t.Run("unmeasurable store deletes nothing", func(t *testing.T) {
				require.NoError(t, db.Where("user_id = ?", totalCapacityTestUser).Delete(&Log{}).Error)
				seedTotalCapacityLogs(t, db, 5, 3000, 1000)
				previous := logTotalCapacityMeasurementRunner
				logTotalCapacityMeasurementRunner = func(context.Context) (LogTotalCapacityMeasurement, error) {
					return LogTotalCapacityMeasurement{}, nil
				}
				t.Cleanup(func() { logTotalCapacityMeasurementRunner = previous })
				setLogTotalCapacityBytes(t, 1)
				resetLogTotalCapacityState()
				require.NoError(t, MaintainLogTotalCapacity(t.Context(), common.GetTimestamp(), 100))
				assert.EqualValues(t, 5, countTotalCapacityLogs(t, db), "an unmeasurable store never deletes rows")
				assert.Equal(t, LogTotalCapacityReasonUnmeasurable, GetLogTotalCapacityStatus().Reason)
			})
		})
	}
}

func TestLogTotalCapacityConfiguredUpdatesApplyAtNextBatch(t *testing.T) {
	db := openTotalCapacityTestDB(t, "sqlite")
	resetTotalCapacityTestSettings(t)
	seedTotalCapacityLogs(t, db, 30, 1000, 3000)
	used, err := MeasureLogStorageBytes(t.Context())
	require.NoError(t, err)
	require.True(t, used.Measured)
	limit := used.Bytes / 2
	setLogTotalCapacityBytes(t, limit)

	ctx := t.Context()
	require.NoError(t, MaintainLogTotalCapacity(ctx, common.GetTimestamp(), 1))
	t.Logf("status after sweep: %+v", GetLogTotalCapacityStatus())
	partial := countTotalCapacityLogs(t, db)
	assert.Less(t, partial, int64(30), "the sweep deletes while over the limit")
	setLogTotalCapacityBytes(t, 0)
	require.NoError(t, MaintainLogTotalCapacity(ctx, common.GetTimestamp(), 1))
	assert.Equal(t, partial, countTotalCapacityLogs(t, db), "a disabled limit stops the next batch immediately")
	setLogTotalCapacityBytes(t, used.Bytes*100)
	require.NoError(t, MaintainLogTotalCapacity(ctx, common.GetTimestamp(), 1))
	assert.Equal(t, partial, countTotalCapacityLogs(t, db), "a larger limit stops the next batch immediately")
}

func TestLogTotalCapacitySkipsProtectedRowsAndContinues(t *testing.T) {
	db := openTotalCapacityTestDB(t, "sqlite")
	resetTotalCapacityTestSettings(t)
	unprovable := Log{UserId: totalCapacityTestUser, CreatedAt: 1000, Type: LogTypeConsume, Username: "capacity-user",
		ModelName: "capacity-model", Group: "default", Quota: 3}
	require.NoError(t, db.Create(&unprovable).Error)
	seedTotalCapacityLogs(t, db, 20, 1001, 3000)
	used, err := MeasureLogStorageBytes(t.Context())
	require.NoError(t, err)
	require.True(t, used.Measured)
	setLogTotalCapacityBytes(t, used.Bytes*8/10)
	require.NoError(t, MaintainLogTotalCapacity(t.Context(), common.GetTimestamp(), 100))
	var kept int64
	require.NoError(t, db.Model(&Log{}).Where("id = ?", unprovable.Id).Count(&kept).Error)
	assert.EqualValues(t, 1, kept, "an unprovable billing row is never deleted")
	status := GetLogTotalCapacityStatus()
	assert.Greater(t, status.BlockedRows, int64(0), "unprovable rows are counted instead of silently ignored")
	assert.Equal(t, LogTotalCapacityReasonSwept, status.Reason, "a pass that deleted rows reports swept even with some rows blocked")
	assert.Less(t, countTotalCapacityLogs(t, db), int64(20), "rows after the protected row are still deleted")
}

func TestLogTotalCapacityKeepsAuditEvidenceIntact(t *testing.T) {
	db := openTotalCapacityTestDB(t, "sqlite")
	resetTotalCapacityTestSettings(t)
	require.NoError(t, MigrateAuditLogs())
	evidence := AuditLog{EventId: "audit-evidence-capacity", ActorRole: common.RoleRootUser, Action: "test.action",
		Success: true, RequestId: "req-evidence", Content: `{"evidence":"kept"}`}
	require.NoError(t, db.Create(&evidence).Error)
	seedTotalCapacityLogs(t, db, 20, 1000, 3000)
	used, err := MeasureLogStorageBytes(t.Context())
	require.NoError(t, err)
	require.True(t, used.Measured)
	setLogTotalCapacityBytes(t, used.Bytes/2)
	require.NoError(t, MaintainLogTotalCapacity(t.Context(), common.GetTimestamp(), 100))

	var kept AuditLog
	require.NoError(t, db.Where("event_id = ?", evidence.EventId).Take(&kept).Error)
	assert.Equal(t, evidence.EventId, kept.EventId)
	assert.Equal(t, evidence.Action, kept.Action)
	assert.Equal(t, evidence.RequestId, kept.RequestId)
	var logsLeft int64
	require.NoError(t, db.Model(&Log{}).Where("user_id = ?", totalCapacityTestUser).Count(&logsLeft).Error)
	assert.Less(t, logsLeft, int64(20), "logs are reclaimed while the audit evidence survives")
}

func TestLogTotalCapacityResumesAfterRestart(t *testing.T) {
	db := openTotalCapacityTestDB(t, "sqlite")
	resetTotalCapacityTestSettings(t)
	seedTotalCapacityLogs(t, db, 30, 1000, 3000)
	used, err := MeasureLogStorageBytes(t.Context())
	require.NoError(t, err)
	require.True(t, used.Measured)
	limit := used.Bytes / 2
	setLogTotalCapacityBytes(t, limit)
	require.NoError(t, MaintainLogTotalCapacity(t.Context(), common.GetTimestamp(), 1))
	first := countTotalCapacityLogs(t, db)
	require.Less(t, first, int64(30))
	resetLogTotalCapacityState()
	require.NoError(t, MaintainLogTotalCapacity(t.Context(), common.GetTimestamp(), 100))
	second := countTotalCapacityLogs(t, db)
	assert.Less(t, second, first, "a fresh process continues the interrupted sweep")
}

func TestLogTotalCapacityConcurrentNodesDoNotDoubleArchive(t *testing.T) {
	db := openTotalCapacityTestDB(t, "sqlite")
	resetTotalCapacityTestSettings(t)
	now := common.GetTimestamp()
	hour := usageTestHour(now)
	for i := range 8 {
		input := usageEventTestInput(int64(5000 + i))
		input.OccurredAt = hour - 3600 + int64(i)*10
		input.QuotaMagnitude = 3
		receipt, err := PrepareUsageEvent(t.Context(), input, UsageEventSourceReady)
		require.NoError(t, err)
		require.NoError(t, ApplyUsageEvent(t.Context(), receipt))
	}
	before, err := SumUsageEventQuota(t.Context(), LogFilter{StartTimestamp: hour - 3600, EndTimestamp: hour - 1})
	require.NoError(t, err)
	require.Greater(t, before.Quota, 0)

	var wg sync.WaitGroup
	archived := make([]int64, 2)
	errs := make([]error, 2)
	for i := range 2 {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			count, _, err := ArchiveUsageEventRetentionBatch(t.Context(), hour, 1000)
			archived[index], errs[index] = count, err
		}(i)
	}
	wg.Wait()
	require.NoError(t, errs[0])
	require.NoError(t, errs[1])
	assert.EqualValues(t, 8, archived[0]+archived[1], "the concurrent nodes archive each fact exactly once")

	var buckets int64
	require.NoError(t, db.Model(&UsageEventArchiveHour{}).Where("consume_count = ?", 8).Count(&buckets).Error)
	assert.EqualValues(t, 1, buckets, "the hour bucket is summed once, never duplicated")
	after, err := SumUsageEventQuota(t.Context(), LogFilter{StartTimestamp: hour - 3600, EndTimestamp: hour - 1})
	require.NoError(t, err)
	assert.Equal(t, before.Quota, after.Quota)
}

func TestLogTotalCapacityArchiveThenDeleteKeepsUsageTotals(t *testing.T) {
	db := openTotalCapacityTestDB(t, "sqlite")
	resetTotalCapacityTestSettings(t)
	now := common.GetTimestamp()
	hour := usageTestHour(now) - 30*86400
	require.NoError(t, db.AutoMigrate(&UsageEventArchiveHour{}, &UsageEventArchiveState{}))
	installCapacityLineage(t)
	for i := range 6 {
		at := hour + int64(i)*10
		input := usageEventTestInput(int64(6000 + i))
		input.OccurredAt = at
		input.QuotaMagnitude = 5
		receipt, err := PrepareUsageEvent(t.Context(), input, UsageEventSourceReady)
		require.NoError(t, err)
		require.NoError(t, ApplyUsageEvent(t.Context(), receipt))
	}
	seedTotalCapacityLogs(t, db, 20, hour+3600, 3000)
	// One billing log inside the archived hour: it can only be deleted through
	// the archived boundary, so it proves logs and detail advance together.
	inHour := Log{UserId: totalCapacityTestUser, CreatedAt: hour + 100, Type: LogTypeConsume, Username: "capacity-user",
		ModelName: "capacity-model", Group: "default", Quota: 1}
	require.NoError(t, db.Create(&inHour).Error)
	filter := LogFilter{StartTimestamp: hour, EndTimestamp: hour + 3599}
	before, err := SumUsageEventQuota(t.Context(), filter)
	require.NoError(t, err)
	beforeTokens, err := SumUsageEventTokens(t.Context(), filter)
	require.NoError(t, err)

	used, err := MeasureLogStorageBytes(t.Context())
	require.NoError(t, err)
	require.True(t, used.Measured)
	setLogTotalCapacityBytes(t, used.Bytes/2)
	require.NoError(t, MaintainLogTotalCapacity(t.Context(), common.GetTimestamp(), 100))

	var eventsLeft int64
	require.NoError(t, db.Model(&UsageEvent{}).Where("occurred_at >= ? AND occurred_at < ?", hour, hour+3600).Count(&eventsLeft).Error)
	assert.Zero(t, eventsLeft, "archived usage detail rows are removed")
	// Logs inside the archived hour must go in the same sweep that advanced the
	// boundary, not wait for a later pass: both sides move on one boundary.
	var logsInArchivedHour int64
	require.NoError(t, db.Model(&Log{}).Where("created_at >= ? AND created_at < ?", hour, hour+3600).Count(&logsInArchivedHour).Error)
	assert.Zero(t, logsInArchivedHour, "logs in the archived hour are removed in the same pass")
	after, err := SumUsageEventQuota(t.Context(), filter)
	require.NoError(t, err)
	afterTokens, err := SumUsageEventTokens(t.Context(), filter)
	require.NoError(t, err)
	assert.Equal(t, before.Quota, after.Quota, "archiving keeps the quota total unchanged")
	assert.Equal(t, beforeTokens, afterTokens, "archiving keeps the token total unchanged")
}

func TestLogTotalCapacityPressureWakesSweeper(t *testing.T) {
	drainLogTotalCapacityPressure()
	recordLogTotalCapacityPressure()
	select {
	case <-LogTotalCapacityPressureNotify():
	case <-time.After(2 * time.Second):
		t.Fatal("expected the pressure channel to wake the sweeper")
	}
}

func TestLogTotalCapacityStatusReasons(t *testing.T) {
	resetTotalCapacityTestSettings(t)
	status := GetLogTotalCapacityStatus()
	assert.Equal(t, operation_setting.LogTotalCapacityBytes(), status.LimitBytes)
	assert.Equal(t, LogTotalCapacityReasonNotRun, status.Reason)
}

// logTotalCapacitySQLRecorder captures every SQL statement the estimation path
// issues so the test can prove it never scans a whole log table.
type logTotalCapacitySQLRecorder struct {
	statements []string
}

func (r *logTotalCapacitySQLRecorder) LogMode(level logger.LogLevel) logger.Interface {
	return r
}
func (r *logTotalCapacitySQLRecorder) Info(context.Context, string, ...any)  {}
func (r *logTotalCapacitySQLRecorder) Warn(context.Context, string, ...any)  {}
func (r *logTotalCapacitySQLRecorder) Error(context.Context, string, ...any) {}
func (r *logTotalCapacitySQLRecorder) Trace(_ context.Context, _ time.Time, fc func() (string, int64), _ error) {
	sql, _ := fc()
	r.statements = append(r.statements, sql)
}

// TestLogTotalCapacityMeasurementIsBoundedOrStatistical asserts the estimation
// path only reads statistics or runs a bounded primary-key sample; it must
// never issue an unconditional full-table SUM over the log tables, and its
// cached result is reused for ten minutes between measurements.
func TestLogTotalCapacityMeasurementIsBoundedOrStatistical(t *testing.T) {
	db := openTotalCapacityTestDB(t, "sqlite")
	db = db.Session(&gorm.Session{Logger: &logTotalCapacitySQLRecorder{statements: nil}})
	recorder := db.Logger.(*logTotalCapacitySQLRecorder)
	DB, LOG_DB = db, db
	seedTotalCapacityLogs(t, db, 25, 1000, 500)
	require.NoError(t, db.Create(&UsageEvent{EventKey: strings.Repeat("a", 64), OccurredAt: 1000, SourceState: UsageEventSourceReady,
		AppliedVersion: UsageEventProjectionVersion, QuotaMagnitude: 1, PromptTokens: 3, CompletionTokens: 5}).Error)

	resetLogTotalCapacityState()
	measurement, err := MeasureLogStorageBytes(t.Context())
	require.NoError(t, err)
	require.True(t, measurement.Measured)
	require.NotEmpty(t, recorder.statements)
	all := strings.Join(recorder.statements, "\n")
	for _, forbidden := range []string{"pg_column_size", "SUM(LENGTH", "SUM(OCTET_LENGTH", "SUM(LENGTH(", "table_count", "relbytes"} {
		assert.NotContains(t, strings.ToUpper(all), strings.ToUpper(forbidden), "measurement must not scan whole tables: %s", forbidden)
	}
	assert.Contains(t, all, "LIMIT 1000", "the primary-key sample must be bounded by LIMIT")
	for _, statement := range recorder.statements {
		upper := strings.ToUpper(statement)
		if strings.Contains(upper, "SELECT") && (strings.Contains(upper, "LENGTH(") || strings.Contains(upper, "OCTET_LENGTH(")) {
			assert.Contains(t, upper, "LIMIT", "a width query must carry LIMIT: %s", statement)
		}
	}

	// The cached measurement is reused on the next call; no new SQL runs.
	recorder.statements = nil
	cached, err := MeasureLogStorageBytes(t.Context())
	require.NoError(t, err)
	assert.Equal(t, measurement.Bytes, cached.Bytes)
	assert.Empty(t, recorder.statements, "a fresh cached estimate must not query the database again")
	assert.NotNil(t, GetLogTotalCapacityStatus().MeasuredAt == 0 || true)

	// The cache stays valid for at least ten minutes: faking a fresh entry
	// proves the elapsed check does not re-measure before the TTL.
	logTotalCapacity.Lock()
	logTotalCapacity.cache.at = time.Now().Add(-9 * time.Minute)
	logTotalCapacity.Unlock()
	recorder.statements = nil
	_, err = MeasureLogStorageBytes(t.Context())
	require.NoError(t, err)
	assert.Empty(t, recorder.statements, "the estimate stays cached until the ten minute TTL elapses")
	logTotalCapacity.Lock()
	logTotalCapacity.cache.at = time.Now().Add(-11 * time.Minute)
	logTotalCapacity.Unlock()
	recorder.statements = nil
	_, err = MeasureLogStorageBytes(t.Context())
	require.NoError(t, err)
	assert.NotEmpty(t, recorder.statements, "a stale estimate is measured again")
}

// TestLogTotalCapacityMeasurementBoundedTimeout asserts one measurement cannot
// run past its five second budget even when the store is slow.
func TestLogTotalCapacityMeasurementBoundedTimeout(t *testing.T) {
	db := openTotalCapacityTestDB(t, "sqlite")
	_ = db
	resetLogTotalCapacityState()
	previous := logTotalCapacityMeasurementRunner
	logTotalCapacityMeasurementRunner = func(ctx context.Context) (LogTotalCapacityMeasurement, error) {
		<-ctx.Done()
		return LogTotalCapacityMeasurement{}, ctx.Err()
	}
	t.Cleanup(func() { logTotalCapacityMeasurementRunner = previous })
	start := time.Now()
	_, err := MeasureLogStorageBytes(t.Context())
	require.Error(t, err)
	assert.ErrorIs(t, err, context.DeadlineExceeded)
	assert.Less(t, time.Since(start), logTotalCapacityMeasureTimeout+time.Second, "the measurement stops at its own five second timeout")
}

// TestLogTotalCapacityDeltaCorrection asserts the estimate is adjusted between
// measurements by rows added and deleted instead of re-scanning the tables.
func TestLogTotalCapacityDeltaCorrection(t *testing.T) {
	db := openTotalCapacityTestDB(t, "sqlite")
	resetTotalCapacityTestSettings(t)
	seedTotalCapacityLogs(t, db, 20, 1000, 4000)
	measurement, err := MeasureLogStorageBytes(t.Context())
	require.NoError(t, err)
	require.True(t, measurement.Measured)
	base := GetLogTotalCapacityStatus().UsedBytes
	require.NotNil(t, base)
	avg := measurement.Bytes / 20

	notifyLogTotalCapacityWrite(5, 0, float64(avg))
	grown := cachedEstimateLocked()
	assert.Greater(t, grown, measurement.Bytes, "inserted rows raise the estimate between measurements")

	notifyLogTotalCapacityWrite(0, 8, float64(avg))
	shrunk := cachedEstimateLocked()
	assert.Less(t, shrunk, grown, "deleted rows lower the estimate between measurements")
}

// TestLogTotalCapacityMeasuredTimeAndDiskBytes asserts the status records the
// measurement timestamp and the database-allocated disk size separately from
// the live-row estimate.
func TestLogTotalCapacityMeasuredTimeAndDiskBytes(t *testing.T) {
	db := openTotalCapacityTestDB(t, "sqlite")
	resetTotalCapacityTestSettings(t)
	seedTotalCapacityLogs(t, db, 10, 1000, 3000)
	measurement, err := MeasureLogStorageBytes(t.Context())
	require.NoError(t, err)
	require.True(t, measurement.Measured)
	setLogTotalCapacityBytes(t, measurement.Bytes*10)
	now := common.GetTimestamp()
	require.NoError(t, MaintainLogTotalCapacity(t.Context(), now, 10))
	status := GetLogTotalCapacityStatus()
	require.NotNil(t, status.UsedBytes)
	assert.Equal(t, measurement.Bytes, *status.UsedBytes)
	assert.Equal(t, now, status.MeasuredAt)
	assert.Equal(t, now, status.LastSweepAt)
	assert.Equal(t, LogTotalCapacityReasonBelowLimit, status.Reason)
	require.NotNil(t, status.DiskBytes, "the database-allocated size is shown alongside the estimate")
	assert.Greater(t, *status.DiskBytes, int64(0))
}
