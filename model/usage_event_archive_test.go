package model

import (
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// usageEventArchiveTestDatabase extends the shared foundation fixture with the
// retention tables (archive buckets, archive boundary state, legacy ack and
// quota_data) and migrates them on the requested dialect.
func usageEventArchiveTestDatabase(t *testing.T, dialect string) *gorm.DB {
	t.Helper()
	db := openUsageEventTestDatabase(t, dialect)
	drop := func() {
		_ = db.Migrator().DropTable(&UsageEventArchiveHour{}, &UsageEventArchiveState{}, &UsageLegacyAcknowledgement{},
			&UsageLegacyHour{}, &UsageStatisticsLineage{}, &UsageStatisticsCoverage{}, &UsageStatisticsTransition{},
			&UsageEventBackfill{}, &UsageEventBackfillTuple{}, &QuotaData{})
	}
	drop()
	require.NoError(t, db.AutoMigrate(&UsageEventArchiveHour{}, &UsageEventArchiveState{}, &QuotaData{}))
	require.NoError(t, MigrateUsageEventBackfill(db))
	t.Cleanup(drop)
	return db
}

func usageTestHour(timestamp int64) int64 { return timestamp - timestamp%3600 }

// seedUsageEvent writes one ready+applied fact at occurredAt for user/name.
func seedUsageEvent(t *testing.T, sequence, occurredAt, userID int64, username string, quota, prompt, completion, cache int64) {
	t.Helper()
	input := usageEventTestInput(sequence)
	input.OccurredAt = occurredAt
	input.UserID = userID
	input.Username = username
	input.QuotaMagnitude = quota
	input.PromptTokens = prompt
	input.CompletionTokens = completion
	input.CacheReadTokens = cache
	receipt, err := PrepareUsageEvent(t.Context(), input, UsageEventSourceReady)
	require.NoError(t, err)
	require.NoError(t, ApplyUsageEvent(t.Context(), receipt))
}

func TestUsageEventArchiveMovesWholeHoursAndKeepsTotals(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			db := usageEventArchiveTestDatabase(t, dialect)
			clearUsageEventTestRows(t, db)
			now := common.GetTimestamp()
			oldest := usageTestHour(now) - 40*86400
			// Two complete old hours (2 + 1 facts) and two recent hours (1 + 1).
			seedUsageEvent(t, 9001, oldest+120, 101, "alice", 7, 100, 20, 30)
			seedUsageEvent(t, 9002, oldest+180, 102, "bob", 3, 50, 10, 5)
			seedUsageEvent(t, 9003, oldest+3600+300, 101, "alice", 4, 60, 15, 8)
			recent := usageTestHour(now) - 3600
			seedUsageEvent(t, 9004, recent+600, 101, "alice", 2, 30, 5, 1)
			seedUsageEvent(t, 9005, recent+1200, 102, "bob", 9, 90, 18, 17)

			filter := LogFilter{StartTimestamp: oldest - 86400, EndTimestamp: now}
			before, err := SumUsageEventQuota(t.Context(), filter)
			require.NoError(t, err)
			tokensBefore, err := SumUsageEventTokens(t.Context(), filter)
			require.NoError(t, err)

			target := oldest + 2*3600
			archived, boundary, err := ArchiveUsageEventRetentionBatch(t.Context(), target, 1000)
			require.NoError(t, err)
			assert.EqualValues(t, 3, archived, "only the two complete old hours move")
			assert.Equal(t, oldest+2*3600, boundary, "boundary advances hour by hour")

			var rawLeft int64
			require.NoError(t, db.Model(&UsageEvent{}).Count(&rawLeft).Error)
			assert.EqualValues(t, 2, rawLeft, "recent facts stay raw")

			after, err := SumUsageEventQuota(t.Context(), filter)
			require.NoError(t, err)
			tokensAfter, err := SumUsageEventTokens(t.Context(), filter)
			require.NoError(t, err)
			assert.Equal(t, before.Quota, after.Quota)
			assert.Equal(t, before.InputTokens, after.InputTokens)
			assert.Equal(t, before.CacheReadTokens, after.CacheReadTokens)
			assert.Equal(t, before.CacheUsageUnknown, after.CacheUsageUnknown)
			assert.Equal(t, tokensBefore, tokensAfter)

			// A per-user filter mixing archived and raw hours keeps its total.
			alice, err := SumUsageEventQuota(t.Context(), LogFilter{StartTimestamp: oldest - 86400, EndTimestamp: now, UserId: 101})
			require.NoError(t, err)
			assert.EqualValues(t, 7+4+2, alice.Quota)
			assert.EqualValues(t, 100+60+30, alice.InputTokens)

			// A filter covering exactly one archived hour is still answered.
			wholeHour, err := SumUsageEventQuota(t.Context(), LogFilter{StartTimestamp: oldest, EndTimestamp: oldest + 3599})
			require.NoError(t, err)
			assert.EqualValues(t, 10, wholeHour.Quota)

			// Rate series over an archived hour keeps the same count and tokens.
			rates, err := ReadUsageEventRates(t.Context(), LogFilter{StartTimestamp: oldest, EndTimestamp: oldest + 3599})
			require.NoError(t, err)
			require.NotEmpty(t, rates.Rates)
			var totalTPM float64
			for _, point := range rates.Rates {
				totalTPM += point.TPM
			}
			assert.Greater(t, totalTPM, 0.0)

			stats, err := GetUsageEventRetentionStats(t.Context())
			require.NoError(t, err)
			assert.EqualValues(t, 2, stats.RetainedEvents)
			assert.Equal(t, boundary, stats.RawBoundary)
			assert.EqualValues(t, 3, stats.ArchiveRows)
		})
	}
}

func TestUsageEventArchiveStopsAtIncompleteHour(t *testing.T) {
	db := openUsageEventTestDatabase(t, "sqlite")
	clearUsageEventTestRows(t, db)
	now := common.GetTimestamp()
	start := usageTestHour(now) - 40*86400
	// A complete first hour, then a prepared-but-not-applied row in the next
	// hour: its projection is outstanding, so the boundary must stop before it.
	seedUsageEvent(t, 9201, start+60, 101, "alice", 5, 10, 5, 0)
	input := usageEventTestInput(9202)
	input.OccurredAt = start + 3600 + 60
	_, err := PrepareUsageEvent(t.Context(), input, UsageEventSourceReady)
	require.NoError(t, err)

	archived, boundary, err := ArchiveUsageEventRetentionBatch(t.Context(), start+3*3600, 1000)
	require.NoError(t, err)
	assert.EqualValues(t, 1, archived, "the complete hour is archived")
	assert.Equal(t, start+3600, boundary, "the boundary stops before the incomplete hour")

	var count int64
	require.NoError(t, db.Model(&UsageEvent{}).Count(&count).Error)
	assert.EqualValues(t, 1, count)
}

func TestUsageEventArchiveLeavesPendingHourRaw(t *testing.T) {
	db := openUsageEventTestDatabase(t, "sqlite")
	clearUsageEventTestRows(t, db)
	now := common.GetTimestamp()
	start := usageTestHour(now) - 40*86400
	seedUsageEvent(t, 9210, start+60, 101, "alice", 5, 10, 5, 0)
	// A pending fact in the same hour keeps the whole hour raw.
	input := usageEventTestInput(9211)
	input.OccurredAt = start + 120
	_, err := PrepareUsageEvent(t.Context(), input, UsageEventSourcePending)
	require.NoError(t, err)

	archived, boundary, err := ArchiveUsageEventRetentionBatch(t.Context(), start+3*3600, 1000)
	require.NoError(t, err)
	assert.Zero(t, archived)
	assert.Zero(t, boundary)
	var count int64
	require.NoError(t, db.Model(&UsageEvent{}).Count(&count).Error)
	assert.EqualValues(t, 2, count)
}

func TestUsageEventArchiveIsIdempotentAndResumable(t *testing.T) {
	db := openUsageEventTestDatabase(t, "sqlite")
	clearUsageEventTestRows(t, db)
	now := common.GetTimestamp()
	start := usageTestHour(now) - 40*86400
	for i := range 3 {
		seedUsageEvent(t, 9300+int64(i), start+int64(i)*60, 101, "alice", 5, 10, 5, 0)
	}
	target := start + 3600
	archived, boundary, err := ArchiveUsageEventRetentionBatch(t.Context(), target, 1000)
	require.NoError(t, err)
	assert.EqualValues(t, 3, archived)

	// A second run with the same inputs is a no-op and does not double count.
	archived, second, err := ArchiveUsageEventRetentionBatch(t.Context(), target, 1000)
	require.NoError(t, err)
	assert.Zero(t, archived)
	assert.Equal(t, boundary, second)

	var bucket UsageEventArchiveHour
	require.NoError(t, db.Take(&bucket).Error)
	assert.EqualValues(t, 3, bucket.ConsumeCount)
	assert.EqualValues(t, 15, bucket.QuotaMagnitude)
}

func TestUsageEventRetentionStatsAndStaleLegacyAcknowledgements(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			db := usageEventArchiveTestDatabase(t, dialect)
			clearUsageEventTestRows(t, db)
			liveKey := strings.Repeat("a", 64)
			staleKey := strings.Repeat("b", 64)
			require.NoError(t, db.Where("event_key IN ?", []string{liveKey, staleKey}).Delete(&UsageLegacyAcknowledgement{}).Error)
			// live ack: the backing quota_data row still exists
			require.NoError(t, db.Create(&QuotaData{Id: 501, ModelName: "m", Username: "u"}).Error)
			t.Cleanup(func() { _ = db.Where("id = ?", 501).Delete(&QuotaData{}).Error })
			require.NoError(t, db.Create(&UsageLegacyAcknowledgement{EventKey: liveKey, QuotaDataID: 501}).Error)
			// stale ack: the backing row is gone
			require.NoError(t, db.Create(&UsageLegacyAcknowledgement{EventKey: staleKey, QuotaDataID: 999_999}).Error)
			t.Cleanup(func() {
				_ = db.Where("event_key IN ?", []string{liveKey, staleKey}).Delete(&UsageLegacyAcknowledgement{}).Error
			})

			stats, err := GetUsageEventRetentionStats(t.Context())
			require.NoError(t, err)
			assert.GreaterOrEqual(t, stats.LegacyAcks, int64(2))

			stale, err := CountStaleLegacyAcknowledgements(t.Context())
			require.NoError(t, err)
			assert.GreaterOrEqual(t, stale, int64(1))
			deleted, err := DeleteStaleLegacyAcknowledgementsBatch(t.Context(), 10)
			require.NoError(t, err)
			assert.GreaterOrEqual(t, deleted, int64(1))

			var left []UsageLegacyAcknowledgement
			require.NoError(t, db.Where("event_key IN ?", []string{liveKey, staleKey}).Find(&left).Error)
			require.Len(t, left, 1)
			assert.Equal(t, liveKey, left[0].EventKey)
		})
	}
}

func TestUsageArchiveBoundaryIsHourAlignedAndOptIn(t *testing.T) {
	now := int64(1_700_000_123)
	operation_setting.SetUsageEventRetentionDays(0)
	assert.Zero(t, UsageArchiveBoundary(now), "retention 0 keeps every raw fact")

	operation_setting.SetUsageEventRetentionDays(30)
	t.Cleanup(func() { operation_setting.SetUsageEventRetentionDays(0) })
	boundary := UsageArchiveBoundary(now)
	want := now - 30*86400
	want -= want % 3600
	assert.Equal(t, want, boundary)
	assert.Zero(t, boundary%3600)
	assert.Less(t, boundary, now)
}
