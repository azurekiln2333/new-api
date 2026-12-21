package service

import (
	"context"
	"fmt"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func TestRankingTodayDistinguishesRepeatedHours(t *testing.T) {
	config, err := rankingConfig("calendar_today")
	require.NoError(t, err)
	config.location, err = time.LoadLocation("America/New_York")
	require.NoError(t, err)
	first := time.Date(2026, time.November, 1, 5, 0, 0, 0, time.UTC)
	buckets := []model.RankingQuotaBucket{
		{ModelName: "a", Bucket: first.Unix(), Tokens: 2},
		{ModelName: "b", Bucket: first.Add(time.Hour).Unix(), Tokens: 3},
	}
	meta := map[string]rankingModelMeta{"a": {vendor: "A"}, "b": {vendor: "B"}}
	models := buildModelHistory(buckets, []model.RankingQuotaTotal{{ModelName: "a", TotalTokens: 2}, {ModelName: "b", TotalTokens: 3}}, meta, config)
	vendors := buildVendorShareHistory(buckets, []RankedVendor{{Vendor: "A", TotalTokens: 2}, {Vendor: "B", TotalTokens: 3}}, 5, meta, config)
	require.Len(t, models.Points, 2)
	require.Len(t, vendors.Points, 2)
	for i, label := range []string{"01:00 -04:00", "01:00 -05:00"} {
		assert.Equal(t, label, models.Points[i].Label)
		assert.Equal(t, label, vendors.Points[i].Label)
		assert.Equal(t, 1.0, vendors.Points[i].Share)
	}
}

func TestRankingPeriodsResolveCalendarAndRollingWindows(t *testing.T) {
	location, err := time.LoadLocation("America/New_York")
	require.NoError(t, err)
	oldLocal := time.Local
	time.Local = location
	t.Cleanup(func() { time.Local = oldLocal })

	tests := []struct {
		period string
		now    time.Time
		start  time.Time
	}{
		{
			period: "calendar_today",
			now:    time.Date(2025, time.March, 9, 12, 0, 0, 0, location),
			start:  time.Date(2025, time.March, 9, 0, 0, 0, 0, location),
		},
		{
			period: "calendar_week",
			now:    time.Date(2025, time.July, 6, 12, 0, 0, 0, location),
			start:  time.Date(2025, time.June, 30, 0, 0, 0, 0, location),
		},
		{
			period: "calendar_week",
			now:    time.Date(2025, time.July, 7, 0, 0, 0, 0, location),
			start:  time.Date(2025, time.July, 7, 0, 0, 0, 0, location),
		},
		{
			period: "calendar_month",
			now:    time.Date(2024, time.March, 15, 12, 0, 0, 0, location),
			start:  time.Date(2024, time.March, 1, 0, 0, 0, 0, location),
		},
		{
			period: "calendar_year",
			now:    time.Date(2024, time.February, 29, 12, 0, 0, 0, location),
			start:  time.Date(2024, time.January, 1, 0, 0, 0, 0, location),
		},
		{
			period: "calendar_today",
			now:    time.Date(2024, time.November, 3, 12, 0, 0, 0, location),
			start:  time.Date(2024, time.November, 3, 0, 0, 0, 0, location),
		},
	}
	for _, test := range tests {
		t.Run(test.period+"/"+test.now.Format(time.RFC3339), func(t *testing.T) {
			config, err := rankingConfig(test.period)
			require.NoError(t, err)
			start, end := rankingTimeRange(config, test.now)
			assert.Equal(t, test.start.Unix(), start)
			assert.Equal(t, test.now.Unix(), end)
		})
	}

	// Kathmandu's +05:45 offset must remain an exact calendar boundary rather
	// than being rounded to a UTC hour.
	kathmandu, err := time.LoadLocation("Asia/Kathmandu")
	require.NoError(t, err)
	time.Local = kathmandu
	now := time.Date(2025, time.January, 2, 0, 15, 0, 0, kathmandu)
	config, err := rankingConfig("calendar_today")
	require.NoError(t, err)
	start, end := rankingTimeRange(config, now)
	assert.Equal(t, time.Date(2025, time.January, 2, 0, 0, 0, 0, kathmandu).Unix(), start)
	assert.Equal(t, now.Unix(), end)
	assert.NotZero(t, start%3600, "site-local midnight is not rounded to a UTC hour")

	for _, test := range []struct {
		name, zone, period, now, start, previous string
	}{
		{"spring_day", "America/New_York", "calendar_today", "2025-03-10T12:00:00-04:00", "2025-03-10T04:00:00Z", "2025-03-09T05:00:00Z"},
		{"fall_day", "America/New_York", "calendar_today", "2024-11-04T12:00:00-05:00", "2024-11-04T05:00:00Z", "2024-11-03T04:00:00Z"},
		{"skipped_midnight", "America/Sao_Paulo", "calendar_today", "2018-11-04T12:00:00-02:00", "2018-11-04T03:00:00Z", "2018-11-03T03:00:00Z"},
		{"week_with_skipped_Sunday_midnight", "America/Sao_Paulo", "calendar_week", "2018-11-04T12:00:00-02:00", "2018-10-29T03:00:00Z", "2018-10-22T03:00:00Z"},
		{"repeated_midnight", "America/Havana", "calendar_today", "2024-11-03T12:00:00-05:00", "2024-11-03T04:00:00Z", "2024-11-02T04:00:00Z"},
		{"February_28", "UTC", "calendar_month", "2025-03-01T00:00:00Z", "2025-03-01T00:00:00Z", "2025-02-01T00:00:00Z"},
		{"February_29", "UTC", "calendar_month", "2024-03-01T00:00:00Z", "2024-03-01T00:00:00Z", "2024-02-01T00:00:00Z"},
		{"April_30", "UTC", "calendar_month", "2025-05-01T00:00:00Z", "2025-05-01T00:00:00Z", "2025-04-01T00:00:00Z"},
		{"May_31", "UTC", "calendar_month", "2025-06-01T00:00:00Z", "2025-06-01T00:00:00Z", "2025-05-01T00:00:00Z"},
		{"leap_year", "UTC", "calendar_year", "2025-01-01T00:00:00Z", "2025-01-01T00:00:00Z", "2024-01-01T00:00:00Z"},
	} {
		t.Run(test.name, func(t *testing.T) {
			zone, err := time.LoadLocation(test.zone)
			require.NoError(t, err)
			config, err := rankingConfig(test.period)
			require.NoError(t, err)
			config.location = zone
			now, err := time.Parse(time.RFC3339, test.now)
			require.NoError(t, err)
			wantStart, err := time.Parse(time.RFC3339, test.start)
			require.NoError(t, err)
			wantPrevious, err := time.Parse(time.RFC3339, test.previous)
			require.NoError(t, err)
			start, end := rankingTimeRange(config, now)
			assert.Equal(t, wantStart.Unix(), start)
			assert.Equal(t, now.Unix(), end)
			previousStart, previousEnd := previousRankingTimeRange(config, start)
			assert.Equal(t, wantPrevious.Unix(), previousStart)
			assert.Equal(t, wantStart.Unix()-1, previousEnd)
		})
	}
}

func TestRankingLegacyPeriodsAndDefaultsRemainRolling(t *testing.T) {
	now := time.Date(2026, time.December, 12, 12, 34, 56, 0, time.UTC)
	for _, test := range []struct {
		legacy    string
		canonical string
		duration  time.Duration
	}{
		{legacy: "today", canonical: "rolling_24h", duration: 24 * time.Hour},
		{legacy: "week", canonical: "rolling_7d", duration: 7 * 24 * time.Hour},
		{legacy: "month", canonical: "rolling_30d", duration: 30 * 24 * time.Hour},
		{legacy: "year", canonical: "rolling_365d", duration: 365 * 24 * time.Hour},
	} {
		t.Run(test.legacy, func(t *testing.T) {
			legacy, err := rankingConfig(test.legacy)
			require.NoError(t, err)
			canonical, err := rankingConfig(test.canonical)
			require.NoError(t, err)
			assert.Equal(t, test.canonical, legacy.id)
			assert.Equal(t, test.duration, canonical.duration)
			canonicalStart, canonicalEnd := rankingTimeRange(canonical, now)
			assert.Equal(t, now.Add(-test.duration).Unix(), canonicalStart)
			assert.Equal(t, now.Unix(), canonicalEnd)
			legacyStart, legacyEnd := rankingTimeRange(legacy, now)
			assert.Equal(t, canonicalStart, legacyStart)
			assert.Equal(t, canonicalEnd, legacyEnd)
		})
	}
	for _, period := range []string{"", "unknown"} {
		config, err := rankingConfig(period)
		if period == "" {
			require.NoError(t, err)
			assert.Equal(t, "rolling_7d", config.id)
			assert.Equal(t, 7*24*time.Hour, config.duration)
			continue
		}
		assert.Error(t, err)
	}
	all, err := rankingConfig("all")
	require.NoError(t, err)
	assert.False(t, all.hasPrevious)
	start, end := rankingTimeRange(all, now)
	assert.Zero(t, start)
	assert.Equal(t, now.Unix(), end)

	t.Run("all_history_distinguishes_years", func(t *testing.T) {
		all.location = time.UTC
		buckets := []model.RankingQuotaBucket{
			{ModelName: "history-model", Bucket: time.Date(2024, time.January, 4, 0, 0, 0, 0, time.UTC).Unix(), Tokens: 2},
			{ModelName: "history-model", Bucket: time.Date(2029, time.January, 4, 0, 0, 0, 0, time.UTC).Unix(), Tokens: 3},
		}
		meta := map[string]rankingModelMeta{"history-model": {vendor: "history-vendor"}}
		models := buildModelHistory(buckets, []model.RankingQuotaTotal{{ModelName: "history-model", TotalTokens: 5}}, meta, all)
		require.Len(t, models.Points, 2)
		assert.Equal(t, "Jan 4, 2024", models.Points[0].Label)
		assert.Equal(t, "Jan 4, 2029", models.Points[1].Label)
		vendors := buildVendorShareHistory(buckets, []RankedVendor{{Vendor: "history-vendor", TotalTokens: 5, Share: 1}}, 5, meta, all)
		require.Len(t, vendors.Points, 2)
		assert.Equal(t, models.Points[0].Label, vendors.Points[0].Label)
		assert.Equal(t, models.Points[1].Label, vendors.Points[1].Label)
	})
}

// DSNs must point to isolated test databases. Logs use a separate SQLite
// database so the ranking path cannot accidentally depend on joining logs.
func TestRankingCacheTokensDatabaseMatrix(t *testing.T) {
	for _, dialect := range []common.DatabaseType{common.DatabaseTypeSQLite, common.DatabaseTypeMySQL, common.DatabaseTypePostgreSQL} {
		t.Run(string(dialect), func(t *testing.T) {
			rankingCacheMu.Lock()
			previousRankingCache := rankingCache
			rankingCache = make(map[string]rankingCacheItem)
			rankingCacheMu.Unlock()
			t.Cleanup(func() {
				rankingCacheMu.Lock()
				rankingCache = previousRankingCache
				rankingCacheMu.Unlock()
			})

			var driver gorm.Dialector = sqlite.Open(":memory:")
			if dialect == common.DatabaseTypeMySQL {
				dsn := os.Getenv("TEST_MYSQL_DSN")
				if dsn == "" {
					t.Skip("TEST_MYSQL_DSN is not configured")
				}
				driver = mysql.Open(dsn)
			} else if dialect == common.DatabaseTypePostgreSQL {
				dsn := os.Getenv("TEST_POSTGRES_DSN")
				if dsn == "" {
					t.Skip("TEST_POSTGRES_DSN is not configured")
				}
				driver = postgres.New(postgres.Config{DSN: dsn, PreferSimpleProtocol: true})
			}
			db, err := gorm.Open(driver, &gorm.Config{})
			require.NoError(t, err)
			sqlDB, err := db.DB()
			require.NoError(t, err)
			sqlDB.SetMaxOpenConns(1)
			t.Cleanup(func() { assert.NoError(t, sqlDB.Close()) })
			logDB, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
			require.NoError(t, err)
			logSQL, err := logDB.DB()
			require.NoError(t, err)
			logSQL.SetMaxOpenConns(1)
			t.Cleanup(func() { assert.NoError(t, logSQL.Close()) })
			oldDB, oldLogDB := model.DB, model.LOG_DB
			oldMainType, oldLogType := common.MainDatabaseType(), common.LogDatabaseType()
			oldExport, oldConsume, oldRedis := common.DataExportEnabled, common.LogConsumeEnabled, common.RedisEnabled
			oldCache := model.CacheQuotaData
			model.DB, model.LOG_DB = db, logDB
			common.SetDatabaseTypes(dialect, common.DatabaseTypeSQLite)
			common.DataExportEnabled, common.LogConsumeEnabled, common.RedisEnabled = true, true, false
			model.CacheQuotaData = make(map[string]*model.QuotaData)
			t.Cleanup(func() {
				model.DB, model.LOG_DB = oldDB, oldLogDB
				common.SetDatabaseTypes(oldMainType, oldLogType)
				common.DataExportEnabled, common.LogConsumeEnabled, common.RedisEnabled = oldExport, oldConsume, oldRedis
				model.CacheQuotaData = oldCache
			})
			require.NoError(t, db.AutoMigrate(&model.QuotaData{}, &model.User{}))
			require.NoError(t, model.MigrateUsageStatistics(db))
			require.NoError(t, model.MigrateUsageEventBackfill(db))
			for _, table := range []any{&model.UsageStatisticsCoverage{}, &model.UsageStatisticsLineage{}, &model.UsageEventBackfill{}, &model.UsageEventBackfillTuple{}, &model.UsageLegacyAcknowledgement{}, &model.UsageLegacyHour{}, &model.UsageStatisticsTransition{}, &model.UsageEvent{}, &model.UsageHour{}, &model.UsageChannel{}, &model.UsageChannelModel{}} {
				require.NoError(t, db.Session(&gorm.Session{AllowGlobalUpdate: true}).Delete(table).Error)
			}
			t.Cleanup(func() {
				for _, table := range []any{&model.UsageStatisticsCoverage{}, &model.UsageStatisticsLineage{}, &model.UsageEventBackfill{}, &model.UsageEventBackfillTuple{}, &model.UsageLegacyAcknowledgement{}, &model.UsageLegacyHour{}, &model.UsageStatisticsTransition{}, &model.UsageEvent{}, &model.UsageHour{}, &model.UsageChannel{}, &model.UsageChannelModel{}} {
					require.NoError(t, db.Session(&gorm.Session{AllowGlobalUpdate: true}).Delete(table).Error)
				}
			})
			ctx := context.Background()
			coverageEnd := time.Now().Unix() + 3600
			require.NoError(t, logDB.AutoMigrate(&model.Log{}))
			baseline, err := model.InspectUsageLegacyQuotaData(ctx)
			require.NoError(t, err)
			lineage := model.UsageReadLineage{
				IncludeLegacyQuotaData: true, LegacyQuotaDataMaxID: baseline.MaxID,
				LegacyBaselineDigest: baseline.Digest, FenceDigest: strings.Repeat("d", 64),
				LegacySourceNamespace: strings.Repeat("a", 32), LegacyCollectionEpoch: strings.Repeat("b", 32),
				LiveSourceNamespace: model.UsageLiveSourceNamespace(), LiveCollectionEpoch: model.UsageLiveCollectionEpoch(),
				DashboardEligibility: model.UsageEventProjectHours,
			}
			plan := model.UsageEventBackfillPlan{
				SourceNamespace: lineage.LegacySourceNamespace, SourceKind: model.UsageEventSourceLegacyRelational,
				CollectionEpoch: lineage.LegacyCollectionEpoch, StartAt: 1, EndAt: coverageEnd,
				HighWatermark: 0, FenceDigest: lineage.FenceDigest,
			}
			page, err := model.InspectUsageEventBackfillBatch(ctx, logDB, plan, model.UsageEventBackfillCursor{}, 100)
			require.NoError(t, err)
			plan.ExpectedRows, plan.ManifestDigest = page.Next.Rows, page.Next.Digest
			progress, err := model.RunUsageEventBackfillBatch(ctx, logDB, plan, 100)
			require.NoError(t, err)
			require.True(t, progress.RetainedVerified)
			require.NoError(t, model.InstallUsageReadLineage(ctx, lineage, model.UsageStatisticsLineageProof{ExpectedBaseline: baseline}))
			lineage, err = model.GetUsageReadLineage(ctx)
			require.NoError(t, err)
			require.NoError(t, model.AttestUsageStatisticsCoverage(ctx, model.UsageStatisticsCoverage{
				Family: model.UsageStatisticsDashboard, StartAt: 1, EndAt: coverageEnd, LineageDigest: lineage.LineageDigest,
				ManifestDigest: strings.Repeat("e", 64), SourceSeal: strings.Repeat("f", 64),
			}))
			query := "SELECT version()"
			if dialect == common.DatabaseTypeSQLite {
				query = "SELECT sqlite_version()"
			}
			var version string
			require.NoError(t, db.Raw(query).Scan(&version).Error)
			t.Logf("database version: %s", version)
			for _, tc := range []struct {
				name, semantic                   string
				input, output, read, write, want int
			}{
				{"anthropic", "anthropic", 4, 4198, 200000, 1000, 205202},
				{"openai", "", 212586, 321, 201344, 0, 212907},
				{"openai-write", "openai", 10000, 100, 8000, 1000, 10100},
				{"cache-only", "anthropic", 0, 0, 500, 100, 600},
				{"uncached", "", 50, 10, 0, 0, 60},
			} {
				t.Run(tc.name, func(t *testing.T) {
					modelName := "ranking-cache-" + tc.name
					require.NoError(t, db.Where("model_name = ?", modelName).Delete(&model.QuotaData{}).Error)
					t.Cleanup(func() { assert.NoError(t, db.Where("model_name = ?", modelName).Delete(&model.QuotaData{}).Error) })
					t.Cleanup(func() {
						assert.NoError(t, db.Where("model_name = ?", modelName).Delete(&model.UsageEvent{}).Error)
						assert.NoError(t, db.Where("model_name = ?", modelName).Delete(&model.UsageHour{}).Error)
					})
					other := model.NewLogOther()
					other.SetPublic("usage_semantic", tc.semantic)
					other.SetPublic("cache_tokens", tc.read)
					other.SetPublic("cache_write_tokens", tc.write)
					// The breakdown must never be added on top of the normalized total.
					other.SetPublic("cache_creation_tokens", tc.write)
					other.SetPublic("cache_creation_tokens_5m", tc.write)
					ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
					ctx.Request = httptest.NewRequest("POST", "/v1/chat/completions", nil)
					ctx.Set("username", "ranking-cache-test")
					for i := range 2 {
						semantic := model.UsageSemanticOpenAI
						if tc.semantic == "anthropic" {
							semantic = model.UsageSemanticAnthropic
						}
						report, err := model.NewUsageSourceReport(ctx.Request.Context(), model.UsageEventSourceRelay, model.UsageEventKindConsume, model.UsageEventInput{
							KnownMask:  model.UsageEventKnownUserID | model.UsageEventKnownUsername | model.UsageEventKnownModelName | model.UsageEventKnownPromptTokens | model.UsageEventKnownCompletionTokens | model.UsageEventKnownQuota | model.UsageEventKnownCacheReadTokens | model.UsageEventKnownCacheWriteTokens | model.UsageEventKnownUsageSemantic,
							OccurredAt: coverageEnd - 3600, Username: "ranking-cache-test", ModelName: modelName, PromptTokens: int64(tc.input), CompletionTokens: int64(tc.output),
							CacheReadTokens: int64(tc.read), CacheWriteTokens: int64(tc.write), UsageSemantic: semantic,
						})
						require.NoError(t, err)
						require.NoError(t, model.PrepareUsageSourceReport(ctx.Request.Context(), report))
						require.NoError(t, model.ConfirmUsageSourceReport(ctx.Request.Context(), report, model.UsageEventSourceReady, fmt.Sprintf("ranking-fixture-%d", i)))
						model.RecordConsumeLog(ctx, 0, model.RecordConsumeLogParams{UsageReport: report, ModelName: modelName, PromptTokens: tc.input, CompletionTokens: tc.output, Other: other})
					}
					rows, err := model.GetRankingQuotaTotals(1, coverageEnd)
					require.NoError(t, err)
					require.Len(t, rows, 1)
					assert.Equal(t, int64(tc.want*2), rows[0].TotalTokens)
					assert.Equal(t, int64(tc.read*2), rows[0].CacheReadTokens)
					assert.Equal(t, int64(tc.write*2), rows[0].CacheCreationTokens)
					meta := map[string]rankingModelMeta{modelName: {vendor: "test-vendor"}}
					models := buildRankedModels(rows, int64(tc.want*2), nil, nil, meta, false)
					require.Len(t, models, 1)
					assert.Equal(t, rows[0].CacheReadTokens, models[0].CacheReadTokens)
					assert.Equal(t, rows[0].CacheCreationTokens, models[0].CacheCreationTokens)
					vendors := buildRankedVendors(rows, nil, int64(tc.want*2), meta, false)
					require.Len(t, vendors, 1)
					assert.Equal(t, int64(tc.want*2), vendors[0].TotalTokens)
					assert.Equal(t, rows[0].CacheReadTokens, vendors[0].CacheReadTokens)
					assert.Equal(t, rows[0].CacheCreationTokens, vendors[0].CacheCreationTokens)
					buckets, err := model.GetRankingQuotaBuckets(1, coverageEnd, 3600)
					require.NoError(t, err)
					var bucketTotal int64
					for _, bucket := range buckets {
						bucketTotal += bucket.Tokens
					}
					assert.Equal(t, int64(tc.want*2), bucketTotal)
					var aggregate model.UsageHour
					require.NoError(t, db.Where("model_name = ?", modelName).First(&aggregate).Error)
					assert.Equal(t, int64(tc.read*2), aggregate.CacheReadTokens)
					assert.Equal(t, int64(tc.write*2), aggregate.CacheWriteTokens)
					var logs []model.Log
					require.NoError(t, logDB.Where("model_name = ?", modelName).Find(&logs).Error)
					require.Len(t, logs, 2)
					assert.Equal(t, tc.input, logs[0].PromptTokens)
					assert.Equal(t, tc.output, logs[0].CompletionTokens)
					require.NoError(t, logDB.Where("model_name = ?", modelName).Delete(&model.Log{}).Error)
					after, err := model.GetRankingQuotaTotals(1, coverageEnd)
					require.NoError(t, err)
					assert.Equal(t, rows, after)
				})
			}
			t.Run("calendar_partial_hours", func(t *testing.T) {
				require.NoError(t, db.AutoMigrate(&model.Ability{}, &model.Channel{}, &model.Model{}, &model.Vendor{}))
				model.InvalidatePricingCache()
				t.Cleanup(model.InvalidatePricingCache)
				location, err := time.LoadLocation("Asia/Kathmandu")
				require.NoError(t, err)
				for _, test := range []struct {
					period string
					day    time.Time
				}{
					{"calendar_today", time.Date(2025, time.January, 2, 0, 0, 0, 0, location)},
					{"calendar_week", time.Date(2025, time.January, 6, 0, 0, 0, 0, location)},
					{"calendar_month", time.Date(2025, time.February, 1, 0, 0, 0, 0, location)},
					{"calendar_year", time.Date(2025, time.January, 1, 0, 0, 0, 0, location)},
				} {
					t.Run(test.period, func(t *testing.T) {
						const name = "ranking-kathmandu-boundary"
						config, err := rankingConfig(test.period)
						require.NoError(t, err)
						config.location = location
						now := test.day.Add(150*time.Minute + 987654321*time.Nanosecond)
						start, end := rankingTimeRange(config, now)
						require.Equal(t, test.day.Unix(), start)
						require.NotZero(t, start%3600)
						var receipts []model.UsageEventReceipt
						for _, fact := range []struct {
							at, prompt, quota, read, write int64
						}{
							{start - 1, 40, 3, 0, 0},
							{start, 2, 1, 0, 0},
							{start + 600, 120, 7, 3, 1},
							{start + 3600, 16, 4, 0, 0},
							{end, 4, 2, 0, 0},
							{end + 1, 8, 5, 0, 0},
						} {
							report := prepareRankingBoundaryFact(t, model.UsageEventInput{
								OccurredAt: fact.at, ModelName: name, UserID: 98260, Username: "boundary-owner",
								PromptTokens: fact.prompt, QuotaMagnitude: fact.quota,
								CacheReadTokens: fact.read, CacheWriteTokens: fact.write, UsageSemantic: model.UsageSemanticOpenAI,
							})
							receipts = append(receipts, report.Receipt)
						}
						t.Cleanup(func() {
							assert.NoError(t, db.Where("model_name = ?", name).Delete(&model.UsageEvent{}).Error)
							assert.NoError(t, db.Where("model_name = ?", name).Delete(&model.UsageHour{}).Error)
						})
						for _, stage := range []string{"ready_unapplied", "applied", "replayed"} {
							t.Run(stage, func(t *testing.T) {
								if stage != "ready_unapplied" {
									for _, receipt := range receipts {
										require.NoError(t, model.ApplyUsageEvent(ctx, receipt))
									}
								}
								snapshot, err := buildRankingsSnapshot(ctx, config, now)
								require.NoError(t, err)
								assert.Equal(t, RankingTokenTotals{TotalTokens: 142, CacheReadTokens: 3, CacheCreationTokens: 1}, snapshot.Totals)
								require.Len(t, snapshot.Models, 1)
								assert.Equal(t, name, snapshot.Models[0].ModelName)
								assert.Equal(t, float64(255), snapshot.Models[0].GrowthPct)
								var history int64
								for _, point := range snapshot.ModelsHistory.Points {
									history += point.Tokens
								}
								assert.EqualValues(t, 142, history)
								totals, err := model.GetModelUsageTotals(ctx, name, start, end)
								require.NoError(t, err)
								assert.Equal(t, model.ModelUsageTotals{Requests: 4, Tokens: 142, Quota: 14}, totals)
								users, err := model.GetModelUserUsageRanking(ctx, name, start, end, 20)
								require.NoError(t, err)
								assert.Equal(t, []model.UserRankingRow{{UserID: 98260, Requests: 4, Tokens: 142, Quota: 14}}, users)
								previousStart, previousEnd := previousRankingTimeRange(config, start)
								previous, err := model.GetModelUsageTotals(ctx, name, previousStart, previousEnd)
								require.NoError(t, err)
								assert.Equal(t, model.ModelUsageTotals{Requests: 1, Tokens: 40, Quota: 3}, previous, "the previous period excludes every fact at or after B")
								single, err := model.GetModelUsageTotals(ctx, name, start+600, start+600)
								require.NoError(t, err)
								assert.Equal(t, model.ModelUsageTotals{Requests: 1, Tokens: 120, Quota: 7}, single, "one partial hour is not added twice as both range edges")
							})
						}
					})
				}
			})
			t.Run("calendar_chart_days", func(t *testing.T) {
				require.NoError(t, db.AutoMigrate(&model.Ability{}, &model.Channel{}, &model.Model{}, &model.Vendor{}))
				model.InvalidatePricingCache()
				t.Cleanup(model.InvalidatePricingCache)
				location, err := time.LoadLocation("Asia/Kathmandu")
				require.NoError(t, err)
				midnight := time.Date(2025, time.January, 2, 0, 0, 0, 0, location)
				const name = "ranking-civil-day"
				t.Cleanup(func() {
					assert.NoError(t, db.Where("model_name = ?", name).Delete(&model.UsageEvent{}).Error)
					assert.NoError(t, db.Where("model_name = ?", name).Delete(&model.UsageHour{}).Error)
				})
				var receipts []model.UsageEventReceipt
				// The first two requests share a UTC hour but cross local midnight.
				// The last two share a local day but cross UTC midnight.
				for _, fact := range []struct {
					at     time.Time
					tokens int64
				}{
					{midnight.Add(-time.Second), 2},
					{midnight.Add(30 * time.Minute), 5},
					{midnight.Add(390 * time.Minute), 7},
				} {
					report := prepareRankingBoundaryFact(t, model.UsageEventInput{
						OccurredAt: fact.at.Unix(), ModelName: name, UserID: 98261, Username: "day-owner",
						PromptTokens: fact.tokens, QuotaMagnitude: 1, UsageSemantic: model.UsageSemanticOpenAI,
					})
					receipts = append(receipts, report.Receipt)
				}
				for _, stage := range []string{"ready_unapplied", "applied"} {
					if stage == "applied" {
						for _, receipt := range receipts {
							require.NoError(t, model.ApplyUsageEvent(ctx, receipt))
						}
					}
					t.Run(stage+"/calendar_today", func(t *testing.T) {
						config, err := rankingConfig("calendar_today")
						require.NoError(t, err)
						config.location = location
						snapshot, err := buildRankingsSnapshot(ctx, config, midnight.Add(12*time.Hour))
						require.NoError(t, err)
						assert.EqualValues(t, 12, snapshot.Totals.TotalTokens)
						require.Len(t, snapshot.ModelsHistory.Points, 2)
						require.Len(t, snapshot.VendorShareHistory.Points, 2)
						for i, tokens := range []int64{5, 7} {
							hour := midnight.Add(time.Duration(i) * 6 * time.Hour)
							m := snapshot.ModelsHistory.Points[i]
							v := snapshot.VendorShareHistory.Points[i]
							assert.Equal(t, tokens, m.Tokens)
							assert.Equal(t, tokens, v.Tokens)
							assert.Equal(t, hour.UTC().Format(time.RFC3339), m.Ts)
							assert.Equal(t, m.Ts, v.Ts)
							assert.Equal(t, hour.Format("15:04"), m.Label)
							assert.Equal(t, m.Label, v.Label)
						}
					})
					t.Run(stage+"/calendar_year", func(t *testing.T) {
						config, err := rankingConfig("calendar_year")
						require.NoError(t, err)
						config.location = location
						snapshot, err := buildRankingsSnapshot(ctx, config, midnight.Add(12*time.Hour))
						require.NoError(t, err)
						require.Len(t, snapshot.ModelsHistory.Points, 1)
						require.Len(t, snapshot.VendorShareHistory.Points, 1)
						m := snapshot.ModelsHistory.Points[0]
						v := snapshot.VendorShareHistory.Points[0]
						assert.EqualValues(t, 14, m.Tokens)
						assert.Equal(t, m.Tokens, v.Tokens)
						assert.Equal(t, "2024-12-31T18:15:00Z", m.Ts)
						assert.Equal(t, m.Ts, v.Ts)
						assert.Equal(t, "Jan 1", m.Label)
						assert.Equal(t, m.Label, v.Label)
					})
					for _, period := range []string{"calendar_week", "calendar_month"} {
						t.Run(stage+"/"+period, func(t *testing.T) {
							config, err := rankingConfig(period)
							require.NoError(t, err)
							config.location = location
							snapshot, err := buildRankingsSnapshot(ctx, config, midnight.Add(12*time.Hour))
							require.NoError(t, err)
							assert.EqualValues(t, 14, snapshot.Totals.TotalTokens)
							require.Len(t, snapshot.ModelsHistory.Points, 2)
							require.Len(t, snapshot.VendorShareHistory.Points, 2)
							for i, tokens := range []int64{2, 12} {
								day := midnight.AddDate(0, 0, i-1)
								m := snapshot.ModelsHistory.Points[i]
								v := snapshot.VendorShareHistory.Points[i]
								assert.Equal(t, tokens, m.Tokens)
								assert.Equal(t, tokens, v.Tokens)
								assert.Equal(t, day.UTC().Format(time.RFC3339), m.Ts)
								assert.Equal(t, m.Ts, v.Ts)
								assert.Equal(t, day.Format("Jan 2"), m.Label)
								assert.Equal(t, m.Label, v.Label)
							}
						})
					}
				}
			})
			t.Run("calendar and rolling totals", func(t *testing.T) {
				require.NoError(t, db.AutoMigrate(&model.Ability{}, &model.Channel{}, &model.Model{}, &model.Vendor{}))
				model.InvalidatePricingCache()
				t.Cleanup(model.InvalidatePricingCache)
				location, err := time.LoadLocation("America/New_York")
				require.NoError(t, err)
				oldLocal := time.Local
				time.Local = location
				t.Cleanup(func() { time.Local = oldLocal })
				now := time.Date(2025, time.March, 9, 12, 0, 0, 0, location)
				const modelName = "ranking-period-windows"
				// Each power of two identifies a specific inclusion boundary. All
				// source times are UTC-hour aligned, as are the existing projections.
				for _, fact := range []struct {
					at     string
					tokens int64
				}{
					{"2025-03-09T06:00:00Z", 1},
					{"2025-03-08T18:00:00Z", 2},
					{"2025-03-03T06:00:00Z", 4},
					{"2025-03-02T18:00:00Z", 8},
					{"2025-03-01T06:00:00Z", 16},
					{"2025-02-10T18:00:00Z", 32},
					{"2025-01-15T18:00:00Z", 64},
					{"2024-12-15T18:00:00Z", 128},
					{"2024-01-15T18:00:00Z", 256},
				} {
					at, err := time.Parse(time.RFC3339, fact.at)
					require.NoError(t, err)
					report, err := model.NewUsageSourceReport(ctx, model.UsageEventSourceRelay, model.UsageEventKindConsume, model.UsageEventInput{
						KnownMask: model.UsageEventKnownModelName | model.UsageEventKnownPromptTokens | model.UsageEventKnownCompletionTokens |
							model.UsageEventKnownQuota | model.UsageEventKnownCacheReadTokens | model.UsageEventKnownCacheWriteTokens | model.UsageEventKnownUsageSemantic,
						OccurredAt: at.Unix(), ModelName: modelName, PromptTokens: fact.tokens, UsageSemantic: model.UsageSemanticOpenAI,
					})
					require.NoError(t, err)
					require.NoError(t, model.PrepareUsageSourceReport(ctx, report))
					require.NoError(t, model.ConfirmUsageSourceReport(ctx, report, model.UsageEventSourceReady, "ranking-period-fixture"))
				}
				t.Cleanup(func() {
					assert.NoError(t, db.Where("model_name = ?", modelName).Delete(&model.UsageEvent{}).Error)
					assert.NoError(t, db.Where("model_name = ?", modelName).Delete(&model.UsageHour{}).Error)
				})
				for _, test := range []struct {
					period string
					tokens int64
				}{
					{"calendar_today", 1}, {"rolling_24h", 3},
					{"calendar_week", 7}, {"rolling_7d", 15},
					{"calendar_month", 31}, {"rolling_30d", 63},
					{"calendar_year", 127}, {"rolling_365d", 255}, {"all", 511},
				} {
					t.Run(test.period, func(t *testing.T) {
						config, err := rankingConfig(test.period)
						require.NoError(t, err)
						snapshot, err := buildRankingsSnapshot(ctx, config, now)
						require.NoError(t, err)
						require.Len(t, snapshot.Models, 1)
						assert.Equal(t, modelName, snapshot.Models[0].ModelName)
						assert.Equal(t, test.tokens, snapshot.Models[0].TotalTokens)
						assert.Equal(t, test.tokens, snapshot.Totals.TotalTokens)
						var historyTotal int64
						for _, point := range snapshot.ModelsHistory.Points {
							historyTotal += point.Tokens
						}
						assert.Equal(t, test.tokens, historyTotal)
						start, end := rankingTimeRange(config, now)
						usage, err := model.GetModelUsageTotals(ctx, modelName, start, end)
						require.NoError(t, err)
						assert.Equal(t, test.tokens, usage.Tokens, "model drawer and ranking totals select the same facts")
						if test.period == "all" {
							assert.Equal(t, model.UsageStatisticsCoverageView{}, snapshot.PreviousCoverage)
							assert.Nil(t, snapshot.Models[0].PreviousRank)
							assert.Zero(t, snapshot.Models[0].GrowthPct)
							assert.Empty(t, snapshot.TopMovers)
							assert.Empty(t, snapshot.TopDroppers)
						}
					})
				}
			})
			t.Run("all-model totals", func(t *testing.T) {
				require.NoError(t, db.AutoMigrate(&model.Ability{}, &model.Channel{}, &model.Model{}, &model.Vendor{}))
				model.InvalidatePricingCache()
				t.Cleanup(model.InvalidatePricingCache)
				now := time.Date(2026, time.November, 10, 12, 0, 0, 0, time.UTC)
				// Twenty-one distinct models exercise the public response's top-20
				// cutoff while keeping the header and cache totals complete.
				var names []string
				for index := range 21 {
					name := fmt.Sprintf("ranking-limit-%02d", index)
					names = append(names, name)
					report, err := model.NewUsageSourceReport(ctx, model.UsageEventSourceRelay, model.UsageEventKindConsume, model.UsageEventInput{
						KnownMask:  model.UsageEventKnownModelName | model.UsageEventKnownPromptTokens | model.UsageEventKnownCompletionTokens | model.UsageEventKnownQuota | model.UsageEventKnownCacheReadTokens | model.UsageEventKnownCacheWriteTokens | model.UsageEventKnownUsageSemantic,
						OccurredAt: now.Unix() - 3600, ModelName: name, PromptTokens: int64(100 + index), CacheReadTokens: 20, CacheWriteTokens: 10, UsageSemantic: model.UsageSemanticOpenAI,
					})
					require.NoError(t, err)
					require.NoError(t, model.PrepareUsageSourceReport(ctx, report))
					require.NoError(t, model.ConfirmUsageSourceReport(ctx, report, model.UsageEventSourceReady, "ranking-limit-fixture"))
				}
				t.Cleanup(func() {
					assert.NoError(t, db.Where("model_name IN ?", names).Delete(&model.UsageEvent{}).Error)
					assert.NoError(t, db.Where("model_name IN ?", names).Delete(&model.UsageHour{}).Error)
				})
				config, err := rankingConfig("today")
				require.NoError(t, err)
				snapshot, err := buildRankingsSnapshot(ctx, config, now)
				require.NoError(t, err)
				start, end := rankingTimeRange(config, now)
				assert.Equal(t, model.UsageStatisticsCoverageView{
					Complete: true, Coverage: model.UsageCoverageComplete,
					HistoricalCoverage: model.UsageCoverageComplete, LiveCoverage: model.UsageCoverageComplete,
					LegacyBaselineIncluded: true, StartTimestamp: start, EndTimestamp: end,
				}, snapshot.Coverage)
				previousStart, previousEnd := previousRankingTimeRange(config, start)
				assert.Equal(t, previousStart, snapshot.PreviousCoverage.StartTimestamp)
				assert.Equal(t, previousEnd, snapshot.PreviousCoverage.EndTimestamp)
				assert.True(t, snapshot.PreviousCoverage.Complete, "cached ranking payload must carry coverage for its comparison period")
				require.Len(t, snapshot.Models, 20)
				assert.Equal(t, RankingTokenTotals{TotalTokens: 2310, CacheReadTokens: 420, CacheCreationTokens: 210}, snapshot.Totals)
				require.Len(t, snapshot.Vendors, 1)
				assert.Equal(t, int64(2310), snapshot.Vendors[0].TotalTokens)
				assert.Equal(t, int64(420), snapshot.Vendors[0].CacheReadTokens)
				assert.Equal(t, int64(210), snapshot.Vendors[0].CacheCreationTokens)

				cachedSnapshot, err := GetRankingsSnapshot(ctx, "today")
				require.NoError(t, err)
				cachedReplay, err := GetRankingsSnapshot(ctx, "today")
				require.NoError(t, err)
				assert.Same(t, cachedSnapshot, cachedReplay)
				assert.Equal(t, cachedSnapshot.Coverage, cachedReplay.Coverage)
				assert.Equal(t, cachedSnapshot.PreviousCoverage, cachedReplay.PreviousCoverage)
			})
			t.Run("partial_hours_preserve_legacy_residue", func(t *testing.T) {
				require.NoError(t, db.AutoMigrate(&model.Ability{}, &model.Channel{}, &model.Model{}, &model.Vendor{}, &model.LogRequestContentProtection{}))
				require.NoError(t, logDB.AutoMigrate(&model.LogRequestDetail{}))
				model.InvalidatePricingCache()
				t.Cleanup(model.InvalidatePricingCache)
				const name = "ranking-legacy-boundary"
				const start int64 = 1735755300
				const hour int64 = start - start%3600
				end := start + 9000
				// This last matrix branch owns a fresh transition, not a marker-only
				// shortcut. Preserve aggregate-only history alongside real mirrors.
				for _, table := range []any{&model.UsageStatisticsCoverage{}, &model.UsageStatisticsLineage{}, &model.UsageEventBackfill{}, &model.UsageEventBackfillTuple{}} {
					require.NoError(t, db.Session(&gorm.Session{AllowGlobalUpdate: true}).Delete(table).Error)
				}
				t.Cleanup(func() { assert.NoError(t, db.Where("model_name = ?", name).Delete(&model.QuotaData{}).Error) })
				require.NoError(t, db.Create(&[]model.QuotaData{
					{UserID: 98260, Username: "boundary-owner", ModelName: name, CreatedAt: hour, NodeName: common.NodeName, Count: 2, Quota: 50, TokenUsed: 100, CacheReadTokens: 10, CacheCreationTokens: 2},
					{UserID: 98260, Username: "boundary-owner", ModelName: name, CreatedAt: hour + 3600, NodeName: common.NodeName, Count: 1, Quota: 4, TokenUsed: 64},
				}).Error)
				for _, fact := range []struct {
					at, prompt, completion, quota, read, write int64
					semantic                                   model.UsageSemantic
				}{
					{start - 1, 40, 0, 3, 0, 0, model.UsageSemanticOpenAI},
					{start + 600, 100, 20, 7, 30, 5, model.UsageSemanticAnthropic},
				} {
					report := prepareRankingBoundaryFact(t, model.UsageEventInput{
						OccurredAt: fact.at, UserID: 98260, Username: "boundary-owner", ModelName: name,
						ExportNode: common.NodeName, PromptTokens: fact.prompt, CompletionTokens: fact.completion,
						QuotaMagnitude: fact.quota, CacheReadTokens: fact.read, CacheWriteTokens: fact.write, UsageSemantic: fact.semantic,
					})
					require.NoError(t, model.ApplyUsageEvent(ctx, report.Receipt))
					request, _ := gin.CreateTestContext(httptest.NewRecorder())
					request.Request = httptest.NewRequest("POST", "/v1/chat/completions", nil)
					request.Set("username", "boundary-owner")
					model.RecordConsumeLog(request, 98260, model.RecordConsumeLogParams{
						UsageReport: report, ModelName: name, PromptTokens: int(fact.prompt), CompletionTokens: int(fact.completion), Quota: int(fact.quota),
					})
				}
				var acks int64
				require.NoError(t, db.Model(&model.UsageLegacyAcknowledgement{}).Count(&acks).Error)
				require.EqualValues(t, 2, acks, "both source-ready occurrences really belong to quota_data")
				unowned := prepareRankingBoundaryFact(t, model.UsageEventInput{
					OccurredAt: start + 3600, UserID: 98260, Username: "boundary-owner", ModelName: name,
					PromptTokens: 16, QuotaMagnitude: 2, UsageSemantic: model.UsageSemanticOpenAI,
				})
				for _, stage := range []string{"before_activation", "activated_unapplied", "applied", "replayed", "logs_cleared"} {
					t.Run(stage, func(t *testing.T) {
						if stage == "activated_unapplied" {
							baseline, err := model.InspectUsageLegacyQuotaData(ctx)
							require.NoError(t, err)
							lineage := model.UsageReadLineage{
								IncludeLegacyQuotaData: true, LegacyQuotaDataMaxID: baseline.MaxID, LegacyBaselineDigest: baseline.Digest,
								FenceDigest: strings.Repeat("d", 64), LegacySourceNamespace: strings.Repeat("c", 32), LegacyCollectionEpoch: strings.Repeat("d", 32),
								LiveSourceNamespace: model.UsageLiveSourceNamespace(), LiveCollectionEpoch: model.UsageLiveCollectionEpoch(), DashboardEligibility: model.UsageEventProjectHours,
							}
							var high int64
							require.NoError(t, logDB.Model(&model.Log{}).Select("COALESCE(MAX(id), 0)").Scan(&high).Error)
							plan := model.UsageEventBackfillPlan{
								SourceNamespace: lineage.LegacySourceNamespace, CollectionEpoch: lineage.LegacyCollectionEpoch, SourceKind: model.UsageEventSourceLegacyRelational,
								StartAt: 1, EndAt: end, HighWatermark: high, FenceDigest: lineage.FenceDigest,
							}
							page, err := model.InspectUsageEventBackfillBatch(ctx, logDB, plan, model.UsageEventBackfillCursor{}, 100)
							require.NoError(t, err)
							require.True(t, page.Exhausted)
							require.EqualValues(t, 2, page.Next.Rows)
							plan.ExpectedRows, plan.ManifestDigest = page.Next.Rows, page.Next.Digest
							progress, err := model.RunUsageEventBackfillBatch(ctx, logDB, plan, 100)
							require.NoError(t, err)
							require.True(t, progress.RetainedVerified)
							require.NoError(t, model.ActivateUsageStatisticsLineage(ctx, lineage, baseline))
						}
						if stage == "applied" || stage == "replayed" {
							require.NoError(t, model.ApplyUsageEvent(ctx, unowned.Receipt))
						}
						if stage == "logs_cleared" {
							deleted, err := model.DeleteOldLogBatch(ctx, end+1, 100)
							require.NoError(t, err)
							assert.EqualValues(t, 2, deleted)
							var retained int64
							require.NoError(t, logDB.Model(&model.Log{}).Count(&retained).Error)
							assert.Zero(t, retained)
						}
						lineage, err := model.GetUsageReadLineage(ctx)
						require.NoError(t, err)
						require.NoError(t, model.AttestUsageStatisticsCoverage(ctx, model.UsageStatisticsCoverage{
							Family: model.UsageStatisticsDashboard, StartAt: 1, EndAt: end, LineageDigest: lineage.LineageDigest,
							ManifestDigest: strings.Repeat("e", 64), SourceSeal: strings.Repeat("f", 64),
						}))
						current, err := model.GetModelUsageTotals(ctx, name, start, end)
						require.NoError(t, err)
						wantCurrent := model.ModelUsageTotals{Requests: 3, Tokens: 235, Quota: 13}
						wantAll := model.ModelUsageTotals{Requests: 6, Tokens: 375, Quota: 66}
						if stage == "before_activation" {
							// Preserve the independent legacy source until cutover; only
							// its acknowledged boundary occurrences have event seconds.
							wantCurrent = model.ModelUsageTotals{Requests: 2, Tokens: 219, Quota: 11}
							wantAll = model.ModelUsageTotals{Requests: 5, Tokens: 359, Quota: 64}
						}
						assert.Equal(t, wantCurrent, current, "known boundary facts and complete interior aggregates coexist")
						previous, err := model.GetModelUsageTotals(ctx, name, hour-86400, start-1)
						require.NoError(t, err)
						assert.Equal(t, model.ModelUsageTotals{Requests: 3, Tokens: 140, Quota: 53}, previous, "legacy residue remains visible at its old hour, without including today's owned fact")
						all, err := model.GetModelUsageTotals(ctx, name, 0, end)
						require.NoError(t, err)
						assert.Equal(t, wantAll, all, "aggregate-only history is not discarded or counted twice")
						snapshot, err := buildRankingsSnapshot(ctx, rankingPeriodConfig{duration: time.Duration(end-start) * time.Second, bucketSize: 3600, location: time.UTC}, time.Unix(end, 0))
						require.NoError(t, err)
						assert.False(t, snapshot.Coverage.Complete, "an all-source certificate cannot recover event seconds inside an aggregate-only hour")
						assert.Equal(t, model.UsageCoveragePartial, snapshot.Coverage.Coverage)
						assert.Equal(t, model.UsageCoveragePartial, snapshot.Coverage.HistoricalCoverage)
						assert.Equal(t, lineage.IncludeLegacyQuotaData, snapshot.Coverage.LegacyBaselineIncluded)
						interior, err := buildRankingsSnapshot(ctx, rankingPeriodConfig{duration: 3599 * time.Second, bucketSize: 3600, location: time.UTC}, time.Unix(hour+7199, 0))
						require.NoError(t, err)
						assert.True(t, interior.Coverage.Complete, "complete hours retain their existing coverage contract")
						dashboard, err := model.GetAllQuotaDates(start, end, "")
						require.NoError(t, err)
						var dashboardTokens int
						for _, row := range dashboard {
							dashboardTokens += row.TokenUsed
						}
						wantDashboard := 80
						if stage == "before_activation" {
							wantDashboard = 64
						}
						assert.Equal(t, wantDashboard, dashboardTokens, "the shared dashboard still uses its old hourly boundary and cutover policy")
					})
				}
			})
		})
	}
}

// prepareRankingBoundaryFact retains a ready, unapplied occurrence. The source
// wrapper's ConfirmUsageSourceReport applies immediately, so use the explicit
// source confirmation API to exercise both projection states with one payload.
func prepareRankingBoundaryFact(t *testing.T, input model.UsageEventInput) *model.UsageSourceReport {
	t.Helper()
	input.KnownMask = model.UsageEventKnownUserID | model.UsageEventKnownUsername | model.UsageEventKnownModelName |
		model.UsageEventKnownGroupName | model.UsageEventKnownTokenID | model.UsageEventKnownChannelID | model.UsageEventKnownExportNode | model.UsageEventKnownWriterNode | model.UsageEventKnownRequestID |
		model.UsageEventKnownPromptTokens | model.UsageEventKnownCompletionTokens | model.UsageEventKnownQuota |
		model.UsageEventKnownCacheReadTokens | model.UsageEventKnownCacheWriteTokens | model.UsageEventKnownUsageSemantic
	input.WriterNode = common.NodeName
	input.RequestID = fmt.Sprintf("ranking-boundary-%d", input.OccurredAt)
	report, err := model.NewUsageSourceReport(t.Context(), model.UsageEventSourceRelay, model.UsageEventKindConsume, input)
	require.NoError(t, err)
	require.NoError(t, model.PrepareUsageSourceReport(t.Context(), report))
	require.NoError(t, model.ConfirmUsageEvent(t.Context(), report.Receipt, model.UsageEventOutcome{State: model.UsageEventSourceReady, EvidenceRef: "ranking-boundary-fixture"}))
	return report
}

func TestGetRankingsSnapshotSingleflightAndSWR(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.UsageStatisticsLineage{}))
	oldDB := model.DB
	model.DB = db
	t.Cleanup(func() { model.DB = oldDB })

	resetCache := func() {
		rankingCacheMu.Lock()
		clear(rankingCache)
		clear(rankingWarmPeriods)
		rankingCacheMu.Unlock()
		rankingRefreshMu.Lock()
		clear(rankingRefreshFlight)
		rankingRefreshMu.Unlock()
	}
	resetCache()
	oldBuilder := rankingSnapshotBuilder
	oldRDB := common.RDB
	oldRedisEnabled := common.RedisEnabled
	common.RDB = nil
	common.RedisEnabled = false
	t.Cleanup(func() {
		rankingSnapshotBuilder = oldBuilder
		common.RDB = oldRDB
		common.RedisEnabled = oldRedisEnabled
		resetCache()
	})

	// 1. Concurrent cold callers share one detached rebuild; cancelling the
	// first caller must not abort the build for the second caller.
	var builds atomic.Int32
	started := make(chan struct{})
	release := make(chan struct{})
	rankingSnapshotBuilder = func(ctx context.Context, config rankingPeriodConfig, now time.Time) (*RankingsResponse, error) {
		n := builds.Add(1)
		if n == 1 {
			close(started)
			<-release
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		return &RankingsResponse{Totals: RankingTokenTotals{TotalTokens: int64(n * 100)}}, nil
	}

	ctx1, cancel1 := context.WithCancel(context.Background())
	var (
		res1, res2 *RankingsResponse
		err1, err2 error
	)
	caller1Done := make(chan struct{})
	go func() {
		defer close(caller1Done)
		res1, err1 = GetRankingsSnapshot(ctx1, "rolling_7d")
	}()
	<-started
	// Cancel caller 1 while the build is still blocked on release; caller 1
	// returns immediately while the detached build stays alive for caller 2.
	cancel1()
	<-caller1Done

	caller2Done := make(chan struct{})
	go func() {
		defer close(caller2Done)
		res2, err2 = GetRankingsSnapshot(context.Background(), "rolling_7d")
	}()
	close(release)
	<-caller2Done

	require.ErrorIs(t, err1, context.Canceled)
	assert.Nil(t, res1)
	require.NoError(t, err2)
	require.NotNil(t, res2)
	assert.EqualValues(t, 100, res2.Totals.TotalTokens)
	assert.EqualValues(t, 1, builds.Load())

	// 2. Expired snapshot serves stale data immediately and refreshes once in
	// the background (stale-while-revalidate).
	refreshed := make(chan struct{})
	rankingSnapshotBuilder = func(ctx context.Context, config rankingPeriodConfig, now time.Time) (*RankingsResponse, error) {
		n := builds.Add(1)
		defer close(refreshed)
		return &RankingsResponse{Totals: RankingTokenTotals{TotalTokens: int64(n * 100)}}, nil
	}
	rankingCacheMu.Lock()
	for k, v := range rankingCache {
		v.ExpiresAt = time.Now().Add(-time.Minute).Unix()
		rankingCache[k] = v
	}
	rankingCacheMu.Unlock()

	stale, err := GetRankingsSnapshot(context.Background(), "rolling_7d")
	require.NoError(t, err)
	assert.EqualValues(t, 100, stale.Totals.TotalTokens)
	<-refreshed
	require.Eventually(t, func() bool {
		fresh, getErr := GetRankingsSnapshot(context.Background(), "rolling_7d")
		return getErr == nil && fresh.Totals.TotalTokens == 200
	}, 2*time.Second, 10*time.Millisecond)
	assert.EqualValues(t, 2, builds.Load())

	// 3. Startup prewarm must not cache an empty snapshot, and a periodic tick
	// must not pre-populate an unread period on a brand-new server before the
	// first visit; once a period has been warmed/visited, periodic prewarm keeps
	// it fresh even across key rollovers.
	resetCache()
	rankingSnapshotBuilder = func(ctx context.Context, config rankingPeriodConfig, now time.Time) (*RankingsResponse, error) {
		return &RankingsResponse{}, nil
	}
	prewarmRankingsSnapshot("rolling_7d", false)
	rankingCacheMu.Lock()
	assert.Empty(t, rankingCache, "startup prewarm skips caching an empty snapshot")
	rankingCacheMu.Unlock()

	var tickBuilds atomic.Int32
	rankingSnapshotBuilder = func(ctx context.Context, config rankingPeriodConfig, now time.Time) (*RankingsResponse, error) {
		tickBuilds.Add(1)
		return &RankingsResponse{Totals: RankingTokenTotals{TotalTokens: 42}}, nil
	}
	prewarmRankingsSnapshot("rolling_7d", true)
	assert.Zero(t, tickBuilds.Load(), "periodic prewarm skips unread periods on a brand-new server")
	rankingCacheMu.Lock()
	assert.Empty(t, rankingCache)
	rankingCacheMu.Unlock()

	// Once a visitor reads the period, periodic prewarm refreshes it when nearing
	// expiry and rebuilds it if the calendar key rolls over.
	first, err := GetRankingsSnapshot(context.Background(), "rolling_7d")
	require.NoError(t, err)
	assert.EqualValues(t, 42, first.Totals.TotalTokens)
	rankingCacheMu.Lock()
	for k, v := range rankingCache {
		v.ExpiresAt = time.Now().Add(30 * time.Second).Unix()
		rankingCache[k] = v
	}
	rankingCacheMu.Unlock()
	rankingSnapshotBuilder = func(ctx context.Context, config rankingPeriodConfig, now time.Time) (*RankingsResponse, error) {
		return &RankingsResponse{Totals: RankingTokenTotals{TotalTokens: 84}}, nil
	}
	prewarmRankingsSnapshot("rolling_7d", true)
	refreshedSnap, err := GetRankingsSnapshot(context.Background(), "rolling_7d")
	require.NoError(t, err)
	assert.EqualValues(t, 84, refreshedSnap.Totals.TotalTokens)

	// Simulate midnight calendar key rollover: cache entry for the new key is
	// absent, yet the period is warm so periodic prewarm builds it immediately.
	rankingCacheMu.Lock()
	clear(rankingCache)
	rankingCacheMu.Unlock()
	rankingSnapshotBuilder = func(ctx context.Context, config rankingPeriodConfig, now time.Time) (*RankingsResponse, error) {
		return &RankingsResponse{Totals: RankingTokenTotals{TotalTokens: 126}}, nil
	}
	prewarmRankingsSnapshot("rolling_7d", true)
	rolledSnap, err := GetRankingsSnapshot(context.Background(), "rolling_7d")
	require.NoError(t, err)
	assert.EqualValues(t, 126, rolledSnap.Totals.TotalTokens)
}

// installRankingTestDB gives a ranking test a SQLite snapshot source, since the
// cache identity includes the installed reader lineage.
func installRankingTestDB(t *testing.T) {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.UsageStatisticsLineage{}))
	oldDB := model.DB
	model.DB = db
	t.Cleanup(func() { model.DB = oldDB })
}

// rankingRedisFixture installs an isolated Redis client for one test and resets
// both cache layers, so the cross-node path is exercised without a real server.
func rankingRedisFixture(t *testing.T) *miniredis.Miniredis {
	t.Helper()
	installRankingTestDB(t)
	oldRDB, oldRedisEnabled := common.RDB, common.RedisEnabled
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr(), MaxRetries: -1})
	common.RDB, common.RedisEnabled = client, true
	resetRankingCacheForTest()
	t.Cleanup(func() {
		common.RDB, common.RedisEnabled = oldRDB, oldRedisEnabled
		assert.NoError(t, client.Close())
		resetRankingCacheForTest()
	})
	return server
}

func resetRankingCacheForTest() {
	rankingCacheMu.Lock()
	clear(rankingCache)
	clear(rankingWarmPeriods)
	rankingCacheMu.Unlock()
	rankingRefreshMu.Lock()
	clear(rankingRefreshFlight)
	rankingRefreshMu.Unlock()
}

// Every period the page can request must be warmed, and each warm entry must be
// reachable through the alias the request layer accepts.
func TestRankingsPrewarmCoversEveryPeriod(t *testing.T) {
	rankingRedisFixture(t)
	oldBuilder := rankingSnapshotBuilder
	t.Cleanup(func() { rankingSnapshotBuilder = oldBuilder })

	built := make(map[string]int)
	rankingSnapshotBuilder = func(ctx context.Context, config rankingPeriodConfig, now time.Time) (*RankingsResponse, error) {
		built[config.id]++
		return &RankingsResponse{Totals: RankingTokenTotals{TotalTokens: 64}}, nil
	}

	prewarmRankingsSnapshots(false)

	require.Len(t, built, len(rankingPrewarmPeriods), "startup prewarm builds every canonical period once")
	for _, period := range rankingPrewarmPeriods {
		assert.Equal(t, 1, built[period], "period %s is warmed exactly once", period)
	}

	// A warm, fresh cache is served without another build, through every alias.
	for _, period := range []string{"calendar_today", "calendar_week", "calendar_month", "calendar_year", "rolling_24h", "rolling_7d", "rolling_30d", "rolling_365d", "all"} {
		snapshot, err := GetRankingsSnapshot(context.Background(), period)
		require.NoError(t, err, "period %s", period)
		assert.EqualValues(t, 64, snapshot.Totals.TotalTokens, "period %s", period)
	}
	for period, alias := range map[string]string{"today": "rolling_24h", "week": "rolling_7d", "month": "rolling_30d", "year": "rolling_365d"} {
		snapshot, err := GetRankingsSnapshot(context.Background(), period)
		require.NoError(t, err, "alias %s", period)
		assert.EqualValues(t, 64, snapshot.Totals.TotalTokens, "alias %s shares %s", period, alias)
	}
	assert.Len(t, built, len(rankingPrewarmPeriods), "serving warmed periods must not rebuild")
}

// A node that never built a period reads the snapshot another node published.
func TestRankingsSharedRedisSnapshotServesColdNode(t *testing.T) {
	rankingRedisFixture(t)
	oldBuilder := rankingSnapshotBuilder
	t.Cleanup(func() { rankingSnapshotBuilder = oldBuilder })

	now := time.Now()
	config, err := rankingConfig("rolling_7d")
	require.NoError(t, err)
	cacheKey, err := rankingRefreshKey(context.Background(), config, now)
	require.NoError(t, err)

	// Publish exactly what the other node would have written, including coverage
	// metadata, then forget it locally to model a fresh process.
	publishRankingSnapshot("rolling_7d", cacheKey, &RankingsResponse{
		Totals: RankingTokenTotals{TotalTokens: 777},
		Coverage: model.UsageStatisticsCoverageView{
			StartTimestamp: 1000,
			EndTimestamp:   2000,
		},
		PreviousCoverage: model.UsageStatisticsCoverageView{
			StartTimestamp: 1,
			EndTimestamp:   999,
		},
	})
	resetRankingCacheForTest()

	var builds atomic.Int32
	rankingSnapshotBuilder = func(ctx context.Context, config rankingPeriodConfig, now time.Time) (*RankingsResponse, error) {
		builds.Add(1)
		return &RankingsResponse{Totals: RankingTokenTotals{TotalTokens: 1}}, nil
	}

	snapshot, err := GetRankingsSnapshot(context.Background(), "week")
	require.NoError(t, err)
	assert.EqualValues(t, 777, snapshot.Totals.TotalTokens, "cold node serves the shared snapshot")
	assert.Equal(t, int64(1000), snapshot.Coverage.StartTimestamp, "coverage metadata survives Redis round-trip")
	assert.Equal(t, int64(2000), snapshot.Coverage.EndTimestamp)
	assert.Equal(t, int64(999), snapshot.PreviousCoverage.EndTimestamp)
	assert.Zero(t, builds.Load(), "a shared snapshot hit must not reach the database")

	// The promoted local entry now answers without touching Redis again.
	require.NoError(t, common.RDB.FlushDB(context.Background()).Err())
	cached, err := GetRankingsSnapshot(context.Background(), "week")
	require.NoError(t, err)
	assert.EqualValues(t, 777, cached.Totals.TotalTokens)
	assert.Zero(t, builds.Load())
}

// A snapshot past its logical expiry but inside the Redis retention window is
// served immediately while a single rebuild runs in the background.
func TestRankingsStaleRedisSnapshotServesAndRekeys(t *testing.T) {
	rankingRedisFixture(t)
	oldBuilder := rankingSnapshotBuilder
	t.Cleanup(func() { rankingSnapshotBuilder = oldBuilder })

	now := time.Now()
	config, err := rankingConfig("rolling_30d")
	require.NoError(t, err)
	cacheKey, err := rankingRefreshKey(context.Background(), config, now)
	require.NoError(t, err)
	stale := rankingCacheItem{ExpiresAt: now.Add(-time.Minute).Unix(), Data: &RankingsResponse{Totals: RankingTokenTotals{TotalTokens: 500}}}
	payload, err := common.Marshal(stale)
	require.NoError(t, err)
	require.NoError(t, common.RDB.Set(context.Background(), rankingRedisCacheKey(cacheKey), payload, rankingRedisRetention).Err())

	rebuilt := make(chan struct{})
	var builds atomic.Int32
	rankingSnapshotBuilder = func(ctx context.Context, config rankingPeriodConfig, now time.Time) (*RankingsResponse, error) {
		if builds.Add(1) == 1 {
			defer close(rebuilt)
		}
		return &RankingsResponse{Totals: RankingTokenTotals{TotalTokens: 900}}, nil
	}

	started := time.Now()
	served, err := GetRankingsSnapshot(context.Background(), "month")
	require.NoError(t, err)
	assert.EqualValues(t, 500, served.Totals.TotalTokens, "stale shared snapshot is served immediately")
	assert.Less(t, time.Since(started), time.Second, "serving a stale snapshot must not wait on the rebuild")
	<-rebuilt

	require.Eventually(t, func() bool {
		fresh, getErr := GetRankingsSnapshot(context.Background(), "month")
		return getErr == nil && fresh.Totals.TotalTokens == 900
	}, 2*time.Second, 10*time.Millisecond)
	assert.EqualValues(t, 1, builds.Load(), "only one background rebuild runs for the stale key")
}

// A local entry inside the prewarm lead is near expiry, so the prewarm must
// consult the shared cache before rebuilding: when another node already
// published a newer snapshot, adopting it is enough and no aggregation runs.
func TestRankingsPrewarmAdoptsSharedSnapshotNearExpiry(t *testing.T) {
	rankingRedisFixture(t)
	oldBuilder := rankingSnapshotBuilder
	t.Cleanup(func() { rankingSnapshotBuilder = oldBuilder })

	now := time.Now()
	config, err := rankingConfig("rolling_24h")
	require.NoError(t, err)
	cacheKey, err := rankingRefreshKey(context.Background(), config, now)
	require.NoError(t, err)

	// Local copy still valid but inside the 90s lead window.
	rankingCacheMu.Lock()
	rankingCache[cacheKey] = rankingCacheItem{
		ExpiresAt: now.Add(40 * time.Second).Unix(),
		Data:      &RankingsResponse{Totals: RankingTokenTotals{TotalTokens: 200}},
	}
	rankingCacheMu.Unlock()

	// Another node has already published a fresh snapshot.
	shared := rankingCacheItem{
		ExpiresAt: now.Add(rankingCacheTTL).Unix(),
		Data:      &RankingsResponse{Totals: RankingTokenTotals{TotalTokens: 640}},
	}
	payload, err := common.Marshal(shared)
	require.NoError(t, err)
	require.NoError(t, common.RDB.Set(context.Background(), rankingRedisCacheKey(cacheKey), payload, rankingRedisRetention).Err())

	var builds atomic.Int32
	rankingSnapshotBuilder = func(ctx context.Context, config rankingPeriodConfig, now time.Time) (*RankingsResponse, error) {
		builds.Add(1)
		return &RankingsResponse{Totals: RankingTokenTotals{TotalTokens: 1}}, nil
	}

	prewarmRankingsSnapshot("rolling_24h", false)
	assert.Zero(t, builds.Load(), "a newer shared snapshot near expiry must skip the rebuild")

	rankingCacheMu.Lock()
	local := rankingCache[cacheKey]
	rankingCacheMu.Unlock()
	require.NotNil(t, local.Data)
	assert.EqualValues(t, 640, local.Data.Totals.TotalTokens, "the shared snapshot replaced the near-expiry copy")
}

// A node whose local snapshot expired must adopt the newer shared snapshot
// another node published, instead of serving the old copy and re-running the
// whole aggregation itself.
func TestRankingsExpiredLocalSnapshotAdoptsNewerSharedSnapshot(t *testing.T) {
	rankingRedisFixture(t)
	oldBuilder := rankingSnapshotBuilder
	t.Cleanup(func() { rankingSnapshotBuilder = oldBuilder })

	now := time.Now()
	config, err := rankingConfig("rolling_7d")
	require.NoError(t, err)
	cacheKey, err := rankingRefreshKey(context.Background(), config, now)
	require.NoError(t, err)

	// Node B holds an expired copy built before node A refreshed the period.
	rankingCacheMu.Lock()
	rankingCache[cacheKey] = rankingCacheItem{
		ExpiresAt: now.Add(-2 * time.Minute).Unix(),
		Data:      &RankingsResponse{Totals: RankingTokenTotals{TotalTokens: 100}},
	}
	rankingCacheMu.Unlock()

	// Node A has since published a newer snapshot to the shared cache.
	freshItem := rankingCacheItem{
		ExpiresAt: now.Add(rankingCacheTTL).Unix(),
		Data:      &RankingsResponse{Totals: RankingTokenTotals{TotalTokens: 888}},
	}
	payload, err := common.Marshal(freshItem)
	require.NoError(t, err)
	require.NoError(t, common.RDB.Set(context.Background(), rankingRedisCacheKey(cacheKey), payload, rankingRedisRetention).Err())

	var builds atomic.Int32
	rankingSnapshotBuilder = func(ctx context.Context, config rankingPeriodConfig, now time.Time) (*RankingsResponse, error) {
		builds.Add(1)
		return &RankingsResponse{Totals: RankingTokenTotals{TotalTokens: 1}}, nil
	}

	snapshot, err := GetRankingsSnapshot(context.Background(), "week")
	require.NoError(t, err)
	assert.EqualValues(t, 888, snapshot.Totals.TotalTokens, "the newer shared snapshot is served")
	assert.Zero(t, builds.Load(), "adopting a newer shared snapshot must not rebuild")

	// The adopted snapshot is promoted back into local memory.
	rankingCacheMu.Lock()
	local := rankingCache[cacheKey]
	rankingCacheMu.Unlock()
	require.NotNil(t, local.Data)
	assert.EqualValues(t, 888, local.Data.Totals.TotalTokens)
	assert.Equal(t, freshItem.ExpiresAt, local.ExpiresAt)
}

// Without Redis every node must keep the previous single-node behavior: warm
// memory serves, and a cold read builds once instead of failing.
func TestRankingsWithoutRedisFallsBackToLocalCache(t *testing.T) {
	installRankingTestDB(t)
	oldRDB, oldRedisEnabled, oldBuilder := common.RDB, common.RedisEnabled, rankingSnapshotBuilder
	common.RDB, common.RedisEnabled = nil, false
	resetRankingCacheForTest()
	t.Cleanup(func() {
		common.RDB, common.RedisEnabled = oldRDB, oldRedisEnabled
		rankingSnapshotBuilder = oldBuilder
		resetRankingCacheForTest()
	})

	assert.Nil(t, rankingRedisClient())
	var builds atomic.Int32
	rankingSnapshotBuilder = func(ctx context.Context, config rankingPeriodConfig, now time.Time) (*RankingsResponse, error) {
		builds.Add(1)
		return &RankingsResponse{Totals: RankingTokenTotals{TotalTokens: 33}}, nil
	}

	cold, err := GetRankingsSnapshot(context.Background(), "week")
	require.NoError(t, err)
	assert.EqualValues(t, 33, cold.Totals.TotalTokens)
	assert.EqualValues(t, 1, builds.Load())

	warm, err := GetRankingsSnapshot(context.Background(), "rolling_7d")
	require.NoError(t, err)
	assert.EqualValues(t, 33, warm.Totals.TotalTokens)
	assert.EqualValues(t, 1, builds.Load(), "local memory serves the alias without another build")
}

// The prewarm lease is what keeps four nodes from rebuilding the same period at
// once, and it must never be released by a node that does not own it.
func TestRankingsPrewarmTakesSingleNodeLease(t *testing.T) {
	rankingRedisFixture(t)
	oldBuilder := rankingSnapshotBuilder
	t.Cleanup(func() { rankingSnapshotBuilder = oldBuilder })

	now := time.Now()
	config, err := rankingConfig("rolling_24h")
	require.NoError(t, err)
	cacheKey, err := rankingRefreshKey(context.Background(), config, now)
	require.NoError(t, err)

	// Another node already owns the lease: this node must not build the period.
	require.NoError(t, common.RDB.Set(context.Background(), rankingRedisLockKey(cacheKey), "other-node", time.Minute).Err())
	var blockedBuilds atomic.Int32
	rankingSnapshotBuilder = func(ctx context.Context, config rankingPeriodConfig, now time.Time) (*RankingsResponse, error) {
		blockedBuilds.Add(1)
		return &RankingsResponse{Totals: RankingTokenTotals{TotalTokens: 12}}, nil
	}
	prewarmRankingsSnapshot("rolling_24h", false)
	assert.Zero(t, blockedBuilds.Load(), "a held lease keeps this node out of the rebuild")
	remaining, err := common.RDB.Get(context.Background(), rankingRedisLockKey(cacheKey)).Result()
	require.NoError(t, err)
	assert.Equal(t, "other-node", remaining, "a non-owner must not release the lease")

	// With the lease free this node builds and releases it afterwards.
	require.NoError(t, common.RDB.Del(context.Background(), rankingRedisLockKey(cacheKey)).Err())
	prewarmRankingsSnapshot("rolling_24h", false)
	assert.EqualValues(t, 1, blockedBuilds.Load(), "the lease holder rebuilds the period")
	_, err = common.RDB.Get(context.Background(), rankingRedisLockKey(cacheKey)).Result()
	require.ErrorIs(t, err, redis.Nil, "the owner releases its lease when the rebuild ends")
	snapshot, err := GetRankingsSnapshot(context.Background(), "rolling_24h")
	require.NoError(t, err)
	assert.EqualValues(t, 12, snapshot.Totals.TotalTokens)
}
