package service

import (
	"context"
	"fmt"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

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
		})
	}
}
