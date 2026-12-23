package model

import (
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestDeleteOldLogBatchDeletesArchivedUsageLogAfterArchive proves 卡点 b: once
// a usage_events detail row is archived into usage_event_archive_hours and the
// raw row deleted, the logs row that only had that detail row as proof must
// still be deletable instead of being stranded forever.
//
// The archive deliberately runs first here, matching the order the total
// capacity sweeper uses (archive, then delete logs on the same boundary).
func TestDeleteOldLogBatchDeletesArchivedUsageLogAfterArchive(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			if dialect != "sqlite" && os.Getenv(map[string]string{"mysql": "TEST_MYSQL_DSN", "postgres": "TEST_POSTGRES_DSN"}[dialect]) == "" {
				t.Skip("test database DSN is not configured")
			}
			db := openTotalCapacityTestDB(t, dialect)
			resetTotalCapacityTestSettings(t)
			installCapacityLineage(t)

			// Prove the row is deletable while its detail row still exists, then
			// archive the next hour's pair before deleting, matching the sweeper's
			// archive-first order.
			const hour int64 = 1_800_000_000
			linked := createCapacityLinkedUsageLog(t, db, 4101, hour+120)
			first, err := DeleteOldLogBatch(t.Context(), hour+3600, 1)
			require.NoError(t, err)
			require.EqualValues(t, 1, first, "the linked row is provable before archiving")
			var firstRow int64
			require.NoError(t, db.Model(&Log{}).Where("id = ?", linked.Log.Id).Count(&firstRow).Error)
			assert.Zero(t, firstRow, "the row proved before archiving is already gone")

			second := createCapacityLinkedUsageLog(t, db, 4102, hour+180)
			completeCapacityArchiveHour(t, hour)
			var rawLeft int64
			require.NoError(t, db.Model(&UsageEvent{}).Where("occurred_at >= ? AND occurred_at < ?", hour, hour+3600).Count(&rawLeft).Error)
			require.Zero(t, rawLeft, "the hour's raw detail rows are gone")
			var archiveRows int64
			require.NoError(t, db.Model(&UsageEventArchiveHour{}).Where("hour_start = ?", hour).Count(&archiveRows).Error)
			require.GreaterOrEqual(t, archiveRows, int64(1), "the hour is represented by archived buckets")

			deleted, err := DeleteOldLogBatch(t.Context(), hour+3600, 10)
			require.NoError(t, err, "an archived hour must not strand its usage log row")
			assert.EqualValues(t, 1, deleted, "the archived usage log row is reclaimed")
			var left int64
			require.NoError(t, db.Model(&Log{}).Where("id = ?", second.Log.Id).Count(&left).Error)
			assert.Zero(t, left)
		})
	}
}

// TestMaintainedUsageLogNeedsArchivedTotalsBeforeDeletion is the negative half
// of the archive proof: a consume row whose usage_events detail is gone (for
// example archived by retention) must NOT be deleted until the durable
// archive boundary covers its hour.
func TestMaintainedUsageLogNeedsArchivedTotalsBeforeDeletion(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			if dialect != "sqlite" && os.Getenv(map[string]string{"mysql": "TEST_MYSQL_DSN", "postgres": "TEST_POSTGRES_DSN"}[dialect]) == "" {
				t.Skip("test database DSN is not configured")
			}
			db := openTotalCapacityTestDB(t, dialect)
			resetTotalCapacityTestSettings(t)
			installCapacityLineage(t)

			const hour int64 = 1_800_100_000
			_ = createCapacityLinkedUsageLog(t, db, 4201, hour+60)

			// No archive has run yet, so the boundary is zero.
			boundary, err := GetUsageArchiveRawBoundary(t.Context())
			require.NoError(t, err)
			assert.Zero(t, boundary)
			first, err := DeleteOldLogBatch(t.Context(), hour+3600, 10)
			require.NoError(t, err)
			assert.EqualValues(t, 1, first, "a still-linked usage log stays deletable through its detail proof")

			// A second row whose detail is removed without archiving must be kept.
			stranded := createCapacityLinkedUsageLog(t, db, 4202, hour+120)
			require.NoError(t, db.Where("event_key = ?", stranded.EventKey).Delete(&UsageEvent{}).Error)
			blocked, err := DeleteOldLogBatch(t.Context(), hour+3600, 10)
			require.NoError(t, err)
			assert.Zero(t, blocked, "a row without detail or archived totals is unprovable and kept")
			var left int64
			require.NoError(t, db.Model(&Log{}).Where("id = ?", stranded.Log.Id).Count(&left).Error)
			assert.EqualValues(t, 1, left, "the unprovable row stays")
		})
	}
}

// TestLogRowDeletableForCapacityProof pins the shared predicate so the
// total-capacity sweeper and DeleteOldLogBatch agree about provability.
func TestLogRowDeletableForCapacityProof(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			if dialect != "sqlite" && os.Getenv(map[string]string{"mysql": "TEST_MYSQL_DSN", "postgres": "TEST_POSTGRES_DSN"}[dialect]) == "" {
				t.Skip("test database DSN is not configured")
			}
			db := openTotalCapacityTestDB(t, dialect)
			resetTotalCapacityTestSettings(t)
			installCapacityLineage(t)

			const hour int64 = 1_800_200_000
			linked := createCapacityLinkedUsageLog(t, db, 4301, hour+60)
			stranded := createCapacityLinkedUsageLog(t, db, 4302, hour+120)
			require.NoError(t, db.Where("event_key = ?", stranded.EventKey).Delete(&UsageEvent{}).Error)
			nonBilling := Log{UserId: totalCapacityTestUser, CreatedAt: hour + 30, Type: LogTypeError}
			require.NoError(t, db.Create(&nonBilling).Error)

			ctx := t.Context()
			withoutLineage := Log{Id: 1, CreatedAt: hour + 10, Type: LogTypeConsume}
			assert.False(t, LogRowDeletableForCapacityProof(ctx, &withoutLineage, hour+3600, false, DB), "lineage is required for billing rows")
			assert.False(t, LogRowDeletableForCapacityProof(ctx, &withoutLineage, 0, true, DB), "no detail, no archive coverage -> kept")
			assert.True(t, LogRowDeletableForCapacityProof(ctx, linked.Log, 0, true, DB), "the still-linked detail row proves the log")
			assert.False(t, LogRowDeletableForCapacityProof(ctx, stranded.Log, 0, true, DB), "a stranded row without archive coverage is unprovable")
			assert.True(t, LogRowDeletableForCapacityProof(ctx, stranded.Log, hour+3600, true, DB), "archive coverage past its hour proves it")
			assert.True(t, LogRowDeletableForCapacityProof(ctx, &nonBilling, 0, false, DB), "non-billing rows are always removable")
			assert.False(t, LogRowDeletableForCapacityProof(ctx, nil, hour+3600, true, DB))
		})
	}
}
