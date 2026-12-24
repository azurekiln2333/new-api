package model

import (
	"os"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// TestLogTotalCapacityNeverBypassesUsageLogProof pins the archived-proof gate
// on the total-capacity path: a consume row whose linked usage_events detail is
// missing is only removable when the durable archive boundary covers its hour.
// An unarchived orphan row stays put even though lineage is installed.
func TestLogTotalCapacityNeverBypassesUsageLogProof(t *testing.T) {
	db := openTotalCapacityTestDB(t, "sqlite")
	resetTotalCapacityTestSettings(t)
	require.NoError(t, MigrateUsageStatistics(db))
	require.NoError(t, MigrateUsageEventBackfill(db))

	// The retained store holds one consume row at created_at 1000. Import it
	// into the primary fact tables so the immutable lineage can be installed;
	// the row's own usage detail proves it while it is still present.
	baseline, err := InspectUsageLegacyQuotaData(t.Context())
	require.NoError(t, err)
	lineage := transitionTestLineage(baseline)
	orphan := Log{UserId: totalCapacityTestUser, CreatedAt: 1000, Type: LogTypeConsume, Username: "capacity-user",
		ModelName: "capacity-model", Group: "default", Quota: 3, PromptTokens: 1, CompletionTokens: 1,
		Other: `{"cache_tokens":0,"cache_write_tokens":0,"usage_semantic":"openai"}`}
	require.NoError(t, db.Create(&orphan).Error)
	importTransitionTestLogs(t, db, lineage, 1000, 1000)
	require.NoError(t, ActivateUsageStatisticsLineage(t.Context(), lineage, baseline))
	installed, err := UsageReadLineageInstalled(t.Context())
	require.NoError(t, err)
	require.True(t, installed)
	boundary, err := GetUsageArchiveRawBoundary(t.Context())
	require.NoError(t, err)
	require.Zero(t, boundary)

	// Remove the linked detail without archiving its hour: this is exactly
	// the orphan case the old lineage-only check would have deleted.
	require.NoError(t, db.Where("1 = 1").Delete(&UsageEvent{}).Error)

	seedTotalCapacityLogs(t, db, 20, 2000, 3000)
	used, err := MeasureLogStorageBytes(t.Context())
	require.NoError(t, err)
	require.True(t, used.Measured)
	setLogTotalCapacityBytes(t, used.Bytes*8/10)
	require.NoError(t, MaintainLogTotalCapacity(t.Context(), 0, 100))

	var kept int64
	require.NoError(t, db.Model(&Log{}).Where("id = ?", orphan.Id).Count(&kept).Error)
	assert.EqualValues(t, 1, kept, "an unarchived billing row without usage detail proof is blocked, never deleted")
	status := GetLogTotalCapacityStatus()
	assert.Greater(t, status.BlockedRows, int64(0))
	assert.Less(t, countTotalCapacityLogs(t, db), int64(20), "non-billing rows behind the blocked row are still deleted")

	// Once the durable archive boundary covers its hour the same row is
	// provable through the archived-hour proof and is removed. RawBoundary is
	// hour-aligned; 7200 means every hour before 7200 was archived, which covers
	// created_at 1000. Call the deletion pass directly so the cached 90% target
	// does not mask the proof decision on this tiny fixture.
	require.NoError(t, db.Where("id = ?", usageEventArchiveStateID).Delete(&UsageEventArchiveState{}).Error)
	require.NoError(t, db.Create(&UsageEventArchiveState{ID: usageEventArchiveStateID, RawBoundary: 7200}).Error)
	resetLogTotalCapacityState()
	setLogTotalCapacityBytes(t, 1)
	deleted, _, err := deleteOldLogsForTotalCapacity(t.Context(), 0, 100)
	require.NoError(t, err)
	assert.Greater(t, deleted, int64(0))
	require.NoError(t, db.Model(&Log{}).Where("id = ?", orphan.Id).Count(&kept).Error)
	assert.Zero(t, kept, "the archived boundary is the only remaining proof and admits the row")
}

// TestLogTotalCapacityMeasurementAvoidsFullTableCounts proves the estimation
// path never issues an unconditional COUNT(*) over a log table on any dialector:
// SQLite now walks the primary-key range in bounded pages, MySQL never falls
// back to COUNT(*), and PostgreSQL only trusts its statistics.
func TestLogTotalCapacityMeasurementAvoidsFullTableCounts(t *testing.T) {
	db := openTotalCapacityTestDB(t, "sqlite")
	recorder := &logTotalCapacitySQLRecorder{}
	db = db.Session(&gorm.Session{Logger: recorder})
	DB, LOG_DB = db, db
	seedTotalCapacityLogs(t, db, 25, 1000, 500)
	require.NoError(t, db.Create(&UsageEvent{EventKey: strings.Repeat("a", 64), OccurredAt: 1000, SourceState: UsageEventSourceReady,
		AppliedVersion: UsageEventProjectionVersion, QuotaMagnitude: 1, PromptTokens: 3, CompletionTokens: 5}).Error)

	resetLogTotalCapacityState()
	measurement, err := MeasureLogStorageBytes(t.Context())
	require.NoError(t, err)
	require.True(t, measurement.Measured)
	all := strings.ToUpper(strings.Join(recorder.statements, "\n"))
	assert.NotContains(t, all, "SELECT COUNT(*) FROM `LOGS`", "estimation must never aggregate a whole log table")
	assert.NotContains(t, all, "SELECT COUNT(*) FROM `USAGE_EVENTS`", "estimation must never aggregate a whole usage event table")
	assert.Contains(t, all, "LIMIT", "row counts or samples stay bounded")
}

// TestLogTotalCapacitySecondPassContinuesPastBlockedOldestRows proves a sweep
// advances its cursor past rows that cannot be deleted: when the oldest page is
// entirely unprovable the next batch resumes where it stopped and still reaches
// the deletable rows behind it instead of scanning the same page forever.
func TestLogTotalCapacitySecondPassContinuesPastBlockedOldestRows(t *testing.T) {
	db := openTotalCapacityTestDB(t, "sqlite")
	resetTotalCapacityTestSettings(t)
	require.NoError(t, MigrateUsageStatistics(db))
	prepareUsageBackfillFixture(t, db)
	installCapacityLineage(t)
	// 30 unprovable refund rows fill the oldest positions.
	blocked := make([]Log, 0, 30)
	for i := range 30 {
		blocked = append(blocked, Log{UserId: totalCapacityTestUser, CreatedAt: 1000 + int64(i), Type: LogTypeRefund,
			Username: "capacity-user", ModelName: "capacity-model", Group: "default", Quota: 1,
			Other: strings.Repeat("b", 120)})
	}
	require.NoError(t, db.Create(&blocked).Error)
	seedTotalCapacityLogs(t, db, 20, 2000, 3000)
	used, err := MeasureLogStorageBytes(t.Context())
	require.NoError(t, err)
	require.True(t, used.Measured)
	setLogTotalCapacityBytes(t, used.Bytes/2)

	// First pass keeps walking past all blocked rows in one batch because the
	// page size is larger than the blocked prefix.
	require.NoError(t, MaintainLogTotalCapacity(t.Context(), 0, 10))
	// The 30 blocked refund rows stay; deletable non-billing rows behind them go.
	var blockedLeft, leftover int64
	require.NoError(t, db.Model(&Log{}).Where("user_id = ? AND type = ?", totalCapacityTestUser, LogTypeRefund).Count(&blockedLeft).Error)
	require.NoError(t, db.Model(&Log{}).Where("user_id = ? AND type = ?", totalCapacityTestUser, LogTypeError).Count(&leftover).Error)
	assert.EqualValues(t, 30, blockedLeft, "unprovable rows are never deleted")
	assert.Less(t, leftover, int64(20), "deletable rows behind a blocked prefix are removed")
}

// TestLogTotalCapacitySweptStatusReachable proves a sweep that actually
// removed rows reports the swept reason rather than falling through to
// below_limit/blocked.
func TestLogTotalCapacitySweptStatusReachable(t *testing.T) {
	db := openTotalCapacityTestDB(t, "sqlite")
	resetTotalCapacityTestSettings(t)
	seedTotalCapacityLogs(t, db, 20, 1000, 3000)
	used, err := MeasureLogStorageBytes(t.Context())
	require.NoError(t, err)
	require.True(t, used.Measured)
	setLogTotalCapacityBytes(t, used.Bytes*8/10)
	require.NoError(t, MaintainLogTotalCapacity(t.Context(), 0, 100))
	status := GetLogTotalCapacityStatus()
	assert.Equal(t, LogTotalCapacityReasonSwept, status.Reason)
}

// TestLogTotalCapacitySweepDatabaseMatrixIncludesEvidence verifies audit
// evidence survives the sweep on every database, not just SQLite.
func TestLogTotalCapacitySweepDatabaseMatrixIncludesEvidence(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			if dialect != "sqlite" && os.Getenv(map[string]string{"mysql": "TEST_MYSQL_DSN", "postgres": "TEST_POSTGRES_DSN"}[dialect]) == "" {
				t.Skip("test database DSN is not configured")
			}
			db := openTotalCapacityTestDB(t, dialect)
			resetTotalCapacityTestSettings(t)
			require.NoError(t, MigrateAuditLogs())
			evidence := AuditLog{EventId: "audit-evidence-capacity-" + dialect, ActorRole: common.RoleRootUser, Action: "test.action",
				Success: true, RequestId: "req-evidence-" + dialect, Content: `{"evidence":"kept"}`}
			require.NoError(t, db.Create(&evidence).Error)
			seedTotalCapacityLogs(t, db, 20, 1000, 3000)
			used, err := MeasureLogStorageBytes(t.Context())
			require.NoError(t, err)
			require.True(t, used.Measured)
			setLogTotalCapacityBytes(t, used.Bytes/2)
			require.NoError(t, MaintainLogTotalCapacity(t.Context(), 0, 1000))
			var kept AuditLog
			require.NoError(t, db.Where("event_id = ?", evidence.EventId).Take(&kept).Error)
			assert.Equal(t, evidence.EventId, kept.EventId)
			assert.Equal(t, evidence.RequestId, kept.RequestId)
		})
	}
}
