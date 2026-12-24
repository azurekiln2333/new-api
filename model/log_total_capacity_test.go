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

// capacityLinkedUsageLog is a consume log bound to one ready+applied usage
// event exactly the way the live relay binds it. It is the fixture the
// deletion proofs accept: its admin_info carries the usage_event_key, the
// payload digest and the typed facts, while the matching usage_events detail
// row carries the same numbers.
type capacityLinkedUsageLog struct {
	EventKey string
	Log      *Log
}

func createCapacityLinkedUsageLog(t *testing.T, db *gorm.DB, sequence, occurredAt int64) capacityLinkedUsageLog {
	t.Helper()
	report := createCapacityUsageEvent(t, sequence, occurredAt, UsageEventSourceReady)

	log := &Log{
		UserId: int(report.Input.UserID), Username: report.Input.Username, CreatedAt: report.Input.OccurredAt,
		Type: LogTypeConsume, TokenName: report.Input.TokenName, ModelName: report.Input.ModelName,
		PromptTokens: int(report.Input.PromptTokens), CompletionTokens: int(report.Input.CompletionTokens),
		Quota: int(report.Input.QuotaMagnitude), ChannelId: int(report.Input.ChannelID),
		TokenId: int(report.Input.TokenID), Group: report.Input.GroupName, RequestId: report.Input.RequestID,
		UpstreamRequestId: report.Input.UpstreamRequestID,
	}
	other := NewLogOther()
	other.SetPublic("cache_tokens", report.Input.CacheReadTokens)
	other.SetPublic("cache_write_tokens", report.Input.CacheWriteTokens)
	other.SetPublic("usage_semantic", "openai")
	other.SetAdmin("node_name", report.Input.WriterNode)
	other.SetAdmin("submit_node_name", report.Input.ExportNode)
	bound, err := bindUsageSourceReport(log, other, report)
	require.NoError(t, err)
	log.Other = bound.JSONString()
	require.NoError(t, db.Create(log).Error)
	return capacityLinkedUsageLog{EventKey: report.Input.EventKey, Log: log}
}

// createCapacityUsageEvent prepares and applies (or leaves pending) one usage
// event fact with a valid identity and payload digest.
func createCapacityUsageEvent(t *testing.T, sequence, occurredAt int64, state UsageEventSourceState) *UsageSourceReport {
	t.Helper()
	input := usageEventTestInput(sequence)
	input.Identity, input.CollectionEpoch = UsageEventIdentity{}, ""
	input.OccurredAt = occurredAt
	report, err := NewUsageSourceReport(t.Context(), UsageEventSourceRelay, UsageEventKindConsume, input)
	require.NoError(t, err)
	require.NoError(t, PrepareUsageSourceReport(t.Context(), report))
	if state == UsageEventSourceReady {
		require.NoError(t, ConfirmUsageSourceReport(t.Context(), report, UsageEventSourceReady, ""))
	}
	return report
}

// installCapacityLineage installs the usage read lineage marker the deletion
// proofs require, with a synthetic but structurally valid lineage.
func installCapacityLineage(t *testing.T) {
	t.Helper()
	require.NoError(t, MigrateUsageEventBackfill(DB))
	require.NoError(t, installUsageReadLineageTestOnly(t.Context(), UsageReadLineage{
		IncludeLegacyQuotaData: true, LegacyQuotaDataMaxID: 0,
		LegacyBaselineDigest:  strings.Repeat("1", usageEventDigestLength),
		FenceDigest:           strings.Repeat("2", usageEventDigestLength),
		LegacySourceNamespace: strings.Repeat("3", usageEventUIDLength),
		LegacyCollectionEpoch: strings.Repeat("4", usageEventUIDLength),
		LiveSourceNamespace:   UsageLiveSourceNamespace(),
		LiveCollectionEpoch:   UsageLiveCollectionEpoch(),
		DashboardEligibility:  UsageEventProjectHours,
	}))
}

// runTotalCapacityMatrix runs one case on every configured database.
func runTotalCapacityMatrix(t *testing.T, run func(t *testing.T, db *gorm.DB)) {
	t.Helper()
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			if dialect != "sqlite" && os.Getenv(map[string]string{"mysql": "TEST_MYSQL_DSN", "postgres": "TEST_POSTGRES_DSN"}[dialect]) == "" {
				t.Skip("test database DSN is not configured")
			}
			db := openTotalCapacityTestDB(t, dialect)
			resetTotalCapacityTestSettings(t)
			run(t, db)
		})
	}
}

func measureTotalCapacity(t *testing.T) LogTotalCapacityMeasurement {
	t.Helper()
	measurement, err := MeasureLogStorageBytes(t.Context())
	require.NoError(t, err)
	require.True(t, measurement.Measured, measurement.UnmeasuredTable)
	return measurement
}

func totalCapacityLogExists(t *testing.T, id int) bool {
	t.Helper()
	var count int64
	require.NoError(t, LOG_DB.Model(&Log{}).Where("id = ?", id).Count(&count).Error)
	return count > 0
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

func TestLogTotalCapacitySweepRemovesOnlyTheExcess(t *testing.T) {
	runTotalCapacityMatrix(t, func(t *testing.T, db *gorm.DB) {
		require.NoError(t, MigrateAuditLogs())
		evidence := AuditLog{EventId: "capacity-evidence", ActorRole: common.RoleRootUser, Action: "test.action",
			Success: true, RequestId: "req-evidence", Content: `{"evidence":"kept"}`}
		require.NoError(t, db.Create(&evidence).Error)
		seedTotalCapacityLogs(t, db, 40, 1000, 4000)
		used := measureTotalCapacity(t).Bytes
		require.Greater(t, used, int64(40*4000), "the estimate includes the stored payload")

		for _, limit := range []int64{0, used * 10, used * 105 / 100} {
			setLogTotalCapacityBytes(t, limit)
			require.NoError(t, MaintainLogTotalCapacity(t.Context(), 0, 0))
			assert.EqualValues(t, 40, countTotalCapacityLogs(t, db), "nothing goes while usage is within the limit")
		}

		limit := used * 95 / 100
		setLogTotalCapacityBytes(t, limit)
		require.NoError(t, MaintainLogTotalCapacity(t.Context(), 0, 0))
		remaining := countTotalCapacityLogs(t, db)
		assert.InDelta(t, 34, remaining, 1, "the sweep stops at ninety percent of the limit")
		var oldest Log
		require.NoError(t, db.Where("user_id = ?", totalCapacityTestUser).Order("created_at, id").Take(&oldest).Error)
		assert.EqualValues(t, 1000+(40-remaining), oldest.CreatedAt, "only the oldest rows are removed")
		status := GetLogTotalCapacityStatus()
		assert.Equal(t, LogTotalCapacityReasonSwept, status.Reason)
		assert.EqualValues(t, 40-remaining, status.DeletedLogs)
		require.NotNil(t, status.UsedBytes)
		assert.LessOrEqual(t, *status.UsedBytes, limit)

		// A new process measures again; the estimate must not drift upwards.
		resetLogTotalCapacityState()
		require.NoError(t, MaintainLogTotalCapacity(t.Context(), 0, 0))
		assert.Equal(t, remaining, countTotalCapacityLogs(t, db), "repeated sweeps never remove more")

		var kept AuditLog
		require.NoError(t, db.Where("event_id = ?", evidence.EventId).Take(&kept).Error)
		assert.Equal(t, evidence.Content, kept.Content, "audit evidence survives the sweep")
	})
}

func TestLogTotalCapacitySweepResumesBelowTheLimit(t *testing.T) {
	db := openTotalCapacityTestDB(t, "sqlite")
	resetTotalCapacityTestSettings(t)
	seedTotalCapacityLogs(t, db, 40, 1000, 4000)
	setLogTotalCapacityBytes(t, measureTotalCapacity(t).Bytes*99/100)
	require.NoError(t, MaintainLogTotalCapacity(t.Context(), 0, 1))
	assert.EqualValues(t, 39, countTotalCapacityLogs(t, db))
	assert.Equal(t, LogTotalCapacityReasonBatchLimit, GetLogTotalCapacityStatus().Reason)
	require.NoError(t, MaintainLogTotalCapacity(t.Context(), 0, 0))
	assert.Less(t, countTotalCapacityLogs(t, db), int64(38), "an interrupted sweep continues to its target")
	partial := countTotalCapacityLogs(t, db)
	setLogTotalCapacityBytes(t, 0)
	require.NoError(t, MaintainLogTotalCapacity(t.Context(), 0, 0))
	assert.Equal(t, partial, countTotalCapacityLogs(t, db))
	assert.Equal(t, LogTotalCapacityReasonUnlimited, GetLogTotalCapacityStatus().Reason)
}

// TestLogCleanupKeepsUnprovenBillingRows covers both cleanup paths: a billing
// row goes only while its stored usage detail matches it exactly.
func TestLogCleanupKeepsUnprovenBillingRows(t *testing.T) {
	for _, path := range []string{"by age", "by capacity"} {
		t.Run(path, func(t *testing.T) {
			runTotalCapacityMatrix(t, func(t *testing.T, db *gorm.DB) {
				installCapacityLineage(t)
				hour := usageTestHour(common.GetTimestamp()) - 30*86400
				// The archived detail and the detail that was never stored leave
				// identical logs behind, so both must stay.
				archived := createCapacityLinkedUsageLog(t, db, 4101, hour+10)
				count, boundary, err := ArchiveUsageEventRetentionBatch(t.Context(), hour+3600, 2000)
				require.NoError(t, err)
				require.EqualValues(t, 1, count)
				require.Equal(t, hour+3600, boundary)
				neverStored := createCapacityLinkedUsageLog(t, db, 4102, hour+20)
				require.NoError(t, db.Where("event_key = ?", neverStored.EventKey).Delete(&UsageEvent{}).Error)
				unkeyed := Log{UserId: totalCapacityTestUser, CreatedAt: hour + 30, Type: LogTypeRefund, Username: "capacity-user", Quota: 1}
				require.NoError(t, db.Create(&unkeyed).Error)
				mismatched := createCapacityLinkedUsageLog(t, db, 4103, hour+3700)
				require.NoError(t, db.Model(&Log{}).Where("id = ?", mismatched.Log.Id).Update("quota", mismatched.Log.Quota+1).Error)
				proven := createCapacityLinkedUsageLog(t, db, 4104, hour+3800)
				seedTotalCapacityLogs(t, db, 40, hour+7300, 4000)

				if path == "by age" {
					for {
						deleted, err := DeleteOldLogBatch(t.Context(), hour+4000, 1)
						if err != nil {
							require.ErrorIs(t, err, ErrUsageStatisticsNotReady)
							break
						}
						require.Positive(t, deleted)
					}
				} else {
					setLogTotalCapacityBytes(t, measureTotalCapacity(t).Bytes*8/10)
					require.NoError(t, MaintainLogTotalCapacity(t.Context(), 0, 0))
					status := GetLogTotalCapacityStatus()
					assert.EqualValues(t, 4, status.BlockedRows)
					assert.Less(t, countTotalCapacityLogs(t, db), int64(41), "rows behind the blocked ones still go")
				}
				for name, id := range map[string]int{"archived detail": archived.Log.Id, "detail never stored": neverStored.Log.Id,
					"no event key": unkeyed.Id, "changed amount": mismatched.Log.Id} {
					assert.True(t, totalCapacityLogExists(t, id), name)
				}
				assert.False(t, totalCapacityLogExists(t, proven.Log.Id), "a matching row goes")
			})
		})
	}
}

func TestDeleteOldLogBatchWalksPastBlockedPages(t *testing.T) {
	runTotalCapacityMatrix(t, func(t *testing.T, db *gorm.DB) {
		blocked := make([]Log, 0, 100)
		for i := range 100 {
			blocked = append(blocked, Log{UserId: totalCapacityTestUser, CreatedAt: 1000 + int64(i), Type: LogTypeRefund, Quota: 1})
		}
		require.NoError(t, db.Create(&blocked).Error)
		seedTotalCapacityLogs(t, db, 20, 2000, 200)
		deleted, err := DeleteOldLogBatch(t.Context(), 3000, 100)
		require.NoError(t, err)
		assert.EqualValues(t, 20, deleted, "the deletable rows behind a blocked page are removed")
		_, err = DeleteOldLogBatch(t.Context(), 3000, 100)
		require.ErrorIs(t, err, ErrUsageStatisticsNotReady, "only unproven rows remain")
		assert.EqualValues(t, 100, countTotalCapacityLogs(t, db))
	})
}

func TestLogTotalCapacityMovesLogsBeforeTheirUsageDetail(t *testing.T) {
	runTotalCapacityMatrix(t, func(t *testing.T, db *gorm.DB) {
		installCapacityLineage(t)
		now := common.GetTimestamp()
		oldHour := usageTestHour(now) - 30*86400
		recentHour := usageTestHour(now) - 2*86400
		linked := make([]capacityLinkedUsageLog, 0, 6)
		for i := range int64(6) {
			linked = append(linked, createCapacityLinkedUsageLog(t, db, 6000+i, oldHour+i*10))
		}
		recent := createCapacityLinkedUsageLog(t, db, 6100, recentHour+10)
		seedTotalCapacityLogs(t, db, 20, oldHour+3600, 3000)
		filter := LogFilter{StartTimestamp: oldHour, EndTimestamp: now}
		before, err := SumUsageEventQuota(t.Context(), filter)
		require.NoError(t, err)
		require.Positive(t, before.Quota)
		beforeTokens, err := SumUsageEventTokens(t.Context(), filter)
		require.NoError(t, err)

		setLogTotalCapacityBytes(t, measureTotalCapacity(t).Bytes*6/10)
		require.NoError(t, MaintainLogTotalCapacity(t.Context(), now, 0))

		for _, row := range linked {
			assert.False(t, totalCapacityLogExists(t, row.Log.Id), "a proven log goes before its detail is archived")
		}
		var oldDetail, recentDetail int64
		require.NoError(t, db.Model(&UsageEvent{}).Where("occurred_at < ?", oldHour+3600).Count(&oldDetail).Error)
		require.NoError(t, db.Model(&UsageEvent{}).Where("event_key = ?", recent.EventKey).Count(&recentDetail).Error)
		assert.Zero(t, oldDetail, "the detail of the walked hour is archived")
		assert.EqualValues(t, 1, recentDetail, "the last seven days of usage detail stay")
		assert.Zero(t, GetLogTotalCapacityStatus().BlockedRows)
		after, err := SumUsageEventQuota(t.Context(), filter)
		require.NoError(t, err)
		afterTokens, err := SumUsageEventTokens(t.Context(), filter)
		require.NoError(t, err)
		assert.Equal(t, before.Quota, after.Quota, "usage totals are unchanged")
		assert.Equal(t, beforeTokens, afterTokens)
	})
}

func TestLogTotalCapacityStopsWhenProtectedDataExceedsTheLimit(t *testing.T) {
	db := openTotalCapacityTestDB(t, "sqlite")
	resetTotalCapacityTestSettings(t)
	operation_setting.SetUsageEventRetentionDays(0)
	recentHour := usageTestHour(common.GetTimestamp()) - 6*86400
	for i := range int64(20) {
		createCapacityUsageEvent(t, 7000+i, recentHour+i, UsageEventSourceReady)
	}
	seedTotalCapacityLogs(t, db, 5, 1000, 1000)
	measurement := measureTotalCapacity(t)
	require.Positive(t, measurement.ProtectedBytes)
	setLogTotalCapacityBytes(t, measurement.ProtectedBytes/2)
	require.NoError(t, MaintainLogTotalCapacity(t.Context(), 0, 0))
	status := GetLogTotalCapacityStatus()
	assert.Equal(t, LogTotalCapacityReasonProtected, status.Reason)
	assert.Equal(t, measurement.ProtectedBytes, status.ProtectedBytes)
	assert.EqualValues(t, 5, countTotalCapacityLogs(t, db), "logs stay when removing them cannot reach the limit")
	var detail int64
	require.NoError(t, db.Model(&UsageEvent{}).Count(&detail).Error)
	assert.EqualValues(t, 20, detail)

	// Unproven billing rows count as protected once the walk has passed them.
	blocked := make([]Log, 0, 40)
	for i := range 40 {
		blocked = append(blocked, Log{UserId: totalCapacityTestUser, CreatedAt: 500 + int64(i), Type: LogTypeConsume, Quota: 1, Other: strings.Repeat("b", 4000)})
	}
	require.NoError(t, db.Create(&blocked).Error)
	seedTotalCapacityLogs(t, db, 10, 5000, 1000)
	resetLogTotalCapacityState()
	setLogTotalCapacityBytes(t, measureTotalCapacity(t).Bytes/2)
	require.NoError(t, MaintainLogTotalCapacity(t.Context(), 0, 0))
	status = GetLogTotalCapacityStatus()
	assert.Equal(t, LogTotalCapacityReasonProtected, status.Reason)
	assert.Positive(t, status.BlockedRows, "the walk stops as soon as the blocked rows alone exceed the limit")
	assert.LessOrEqual(t, status.BlockedRows, int64(40))
	assert.GreaterOrEqual(t, status.ProtectedBytes, status.LimitBytes)
	assert.EqualValues(t, 55, countTotalCapacityLogs(t, db), "neither the blocked rows nor the newer logs are removed")
}

func TestLogTotalCapacityEvictsRequestContentByItsRealSize(t *testing.T) {
	runTotalCapacityMatrix(t, func(t *testing.T, db *gorm.DB) {
		details := make([]LogRequestDetail, 0, 20)
		protections := make([]LogRequestContentProtection, 0, 20)
		for i := range 20 {
			ref := common.GetUUID()
			payload := LogRequestPayload(`{"prompt":"` + strings.Repeat("x", 20_000) + `"}`)
			details = append(details, LogRequestDetail{Ref: ref, RequestID: "content-" + ref, UserID: totalCapacityTestUser,
				CreatedAt: 1000 + int64(i), Status: common.RequestContentStatusRecorded, CapturedBytes: len(payload), Payload: payload})
			protections = append(protections, LogRequestContentProtection{Ref: ref, RequestID: "content-" + ref, UserID: totalCapacityTestUser,
				CreatedAt: 1000 + int64(i), Phase: requestContentPhaseReady})
		}
		require.NoError(t, requestContentStore(db, t.Context()).Create(&details).Error)
		require.NoError(t, db.Create(&protections).Error)
		seedTotalCapacityLogs(t, db, 10, 500, 100)
		setLogTotalCapacityBytes(t, measureTotalCapacity(t).Bytes*95/100)
		require.NoError(t, MaintainLogTotalCapacity(t.Context(), 0, 0))
		var remaining []LogRequestDetail
		require.NoError(t, db.Select("ref", "created_at").Order("created_at").Find(&remaining).Error)
		assert.InDelta(t, 17, len(remaining), 1, "eviction stops once the freed bytes reach the target")
		require.NotEmpty(t, remaining)
		assert.Equal(t, details[20-len(remaining)].Ref, remaining[0].Ref, "the oldest content goes first")
		assert.EqualValues(t, 10, countTotalCapacityLogs(t, db), "logs stay while request content covers the excess")
		assert.EqualValues(t, 20-len(remaining), GetLogTotalCapacityStatus().DeletedContents)
	})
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

func TestLogTotalCapacityMeasurementIsBounded(t *testing.T) {
	runTotalCapacityMatrix(t, func(t *testing.T, db *gorm.DB) {
		seedTotalCapacityLogs(t, db, 25, 1000, 500)
		recorder := &logTotalCapacitySQLRecorder{}
		recorded := db.Session(&gorm.Session{Logger: recorder})
		DB, LOG_DB = recorded, recorded
		first := measureTotalCapacity(t)
		assert.EqualValues(t, 25, first.rows["logs"])
		for _, statement := range recorder.statements {
			upper := strings.ToUpper(statement)
			if strings.Contains(upper, "LENGTH(") {
				assert.Contains(t, upper, "LIMIT", "a width sample is bounded")
			}
			if strings.Contains(upper, "COUNT(*)") && !strings.Contains(upper, "SCHEMA") && !strings.Contains(upper, "SQLITE_MASTER") {
				assert.Contains(t, upper, "AS BOUNDED", "a row probe is bounded")
			}
		}
		recorder.statements = nil
		assert.Equal(t, first.Bytes, measureTotalCapacity(t).Bytes)
		assert.Empty(t, recorder.statements, "a fresh estimate is reused")
		logTotalCapacity.Lock()
		logTotalCapacity.cache.at = time.Now().Add(-logTotalCapacityCacheTTL)
		logTotalCapacity.Unlock()
		measureTotalCapacity(t)
		assert.NotEmpty(t, recorder.statements, "a stale estimate is measured again")
	})
}

func TestLogTotalCapacityRowEstimateIgnoresDeletedKeyRanges(t *testing.T) {
	runTotalCapacityMatrix(t, func(t *testing.T, db *gorm.DB) {
		require.NoError(t, db.Create(&Log{Id: 1, UserId: totalCapacityTestUser, CreatedAt: 1}).Error)
		rows := make([]Log, 0, 2000)
		for i := range 2000 {
			rows = append(rows, Log{Id: 4_000_001 + i, UserId: totalCapacityTestUser, CreatedAt: 2})
		}
		require.NoError(t, db.CreateInBatches(&rows, 500).Error)
		estimate, err := probeLogTableRows(db, "logs", "id", 1, 4_002_000)
		require.NoError(t, err)
		assert.Less(t, estimate, int64(200_000), "a long deleted range is not counted as rows")
		assert.Positive(t, estimate)
	})
}

func TestLogTotalCapacityMeasurementFailureKeepsLastResultAndBacksOff(t *testing.T) {
	db := openTotalCapacityTestDB(t, "sqlite")
	resetTotalCapacityTestSettings(t)
	seedTotalCapacityLogs(t, db, 5, 3000, 1000)
	measured := measureTotalCapacity(t).Bytes
	measuredAt := GetLogTotalCapacityStatus().MeasuredAt
	require.Positive(t, measuredAt)
	setLogTotalCapacityBytes(t, 1)
	logTotalCapacity.Lock()
	logTotalCapacity.cache.at = time.Now().Add(-logTotalCapacityCacheTTL)
	logTotalCapacity.Unlock()

	previous := logTotalCapacityMeasurementRunner
	t.Cleanup(func() { logTotalCapacityMeasurementRunner = previous })
	attempts := 0
	logTotalCapacityMeasurementRunner = func(ctx context.Context) (LogTotalCapacityMeasurement, error) {
		attempts++
		deadline, ok := ctx.Deadline()
		assert.True(t, ok, "a measurement always has a deadline")
		assert.LessOrEqual(t, time.Until(deadline), logTotalCapacityMeasureTimeout)
		return LogTotalCapacityMeasurement{UnmeasuredTable: "usage_events"}, context.DeadlineExceeded
	}
	for failure, delay := range []time.Duration{5 * time.Minute, 10 * time.Minute, 20 * time.Minute, 20 * time.Minute} {
		require.ErrorIs(t, MaintainLogTotalCapacity(t.Context(), 0, 0), context.DeadlineExceeded)
		require.NoError(t, MaintainLogTotalCapacity(t.Context(), 0, 0), "a sweep during the wait does not measure")
		assert.Equal(t, failure+1, attempts)
		status := GetLogTotalCapacityStatus()
		assert.Equal(t, LogTotalCapacityReasonMeasurementFailed, status.Reason)
		assert.Equal(t, "usage_events", status.UnmeasuredTable)
		assert.Positive(t, status.MeasurementFailedAt)
		assert.Equal(t, measuredAt, status.MeasuredAt)
		require.NotNil(t, status.UsedBytes)
		assert.Equal(t, measured, *status.UsedBytes, "the last successful estimate stays visible")
		logTotalCapacity.Lock()
		assert.WithinDuration(t, time.Now().Add(delay), logTotalCapacity.retryAt, 10*time.Second)
		logTotalCapacity.retryAt = time.Time{}
		logTotalCapacity.Unlock()
	}
	assert.EqualValues(t, 5, countTotalCapacityLogs(t, db), "nothing is removed without a measurement")
}

func TestLogTotalCapacityCountsEachInsertOnce(t *testing.T) {
	db := openTotalCapacityTestDB(t, "sqlite")
	resetTotalCapacityTestSettings(t)
	registerLogTotalCapacityWriteCallbacks()
	seedTotalCapacityLogs(t, db, 10, 1000, 4000)
	first := measureTotalCapacity(t).Bytes
	setLogTotalCapacityBytes(t, first*12/10)
	seedTotalCapacityLogs(t, db, 1, 2000, 4000)
	assert.InDelta(t, first*11/10, measureTotalCapacity(t).Bytes, float64(first)/50)
	assert.Empty(t, LogTotalCapacityPressureNotify())
	seedTotalCapacityLogs(t, db, 2, 3000, 4000)
	assert.Len(t, LogTotalCapacityPressureNotify(), 1, "crossing the limit wakes the sweeper")
}
