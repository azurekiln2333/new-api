package controller

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/internal/testutil"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type flowQuotaResponse struct {
	Success  bool                              `json:"success"`
	Message  string                            `json:"message"`
	Data     []model.FlowQuotaData             `json:"data"`
	Coverage model.UsageStatisticsCoverageView `json:"coverage"`
}

type siteUsageSummaryResponse struct {
	Success bool   `json:"success"`
	Message string `json:"message"`
	Data    struct {
		GeneratedAt int64 `json:"generated_at"`
		Start       int64 `json:"start_timestamp"`
		End         int64 `json:"end_timestamp"`
		Last24h     struct {
			Quota     int64 `json:"quota"`
			TokenUsed int64 `json:"token_used"`
			Count     int64 `json:"count"`
		} `json:"last_24h"`
		Historical struct {
			Quota int64 `json:"quota"`
			Count int64 `json:"count"`
		} `json:"historical"`
		Trend              []model.QuotaData                 `json:"trend"`
		RecentCoverage     model.UsageStatisticsCoverageView `json:"recent_coverage"`
		HistoricalCoverage model.UsageStatisticsCoverageView `json:"historical_coverage"`
	} `json:"data"`
}

func setupFlowControllerTestDB(t *testing.T) {
	t.Helper()
	db := setupModelListControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.Token{}, &model.QuotaData{}, &model.Log{}))
	testutil.MigrateUsageStatisticsForTestDatabase(t, db)
	require.NoError(t, model.DB.Create(&model.Channel{Id: 1, Name: "east"}).Error)
	require.NoError(t, model.DB.Create(&model.Token{Id: 11, UserId: 1, Key: "sk-primary", Name: "primary"}).Error)
	require.NoError(t, model.DB.Create(&model.Token{Id: 22, UserId: 2, Key: "sk-backup", Name: "backup"}).Error)
	require.NoError(t, model.DB.Create(&model.QuotaData{
		UserID:    1,
		Username:  "alice",
		NodeName:  "node-a",
		TokenID:   11,
		UseGroup:  "default",
		ChannelID: 1,
		ModelName: "gpt-a",
		CreatedAt: 1100,
		Count:     2,
		Quota:     100,
		TokenUsed: 40,
	}).Error)
	require.NoError(t, model.DB.Create(&model.QuotaData{
		UserID:    2,
		Username:  "bob",
		NodeName:  "node-b",
		TokenID:   22,
		UseGroup:  "vip",
		ChannelID: 1,
		ModelName: "gpt-b",
		CreatedAt: 1200,
		Count:     1,
		Quota:     70,
		TokenUsed: 30,
	}).Error)
	activateUsageStatisticsForEmptyRetainedSource(t, db, 1000, 2000)
}

// activateUsageStatisticsForEmptyRetainedSource cuts over an isolated fixture
// through the retained-set proof. It never discards another fixture's pending
// legacy reports or bypasses the production activation checks.
func activateUsageStatisticsForEmptyRetainedSource(t *testing.T, db *gorm.DB, start, end int64) {
	t.Helper()
	baseline, err := model.InspectUsageLegacyQuotaData(t.Context())
	require.NoError(t, err)
	lineage := model.UsageReadLineage{
		IncludeLegacyQuotaData: true, LegacyQuotaDataMaxID: baseline.MaxID, LegacyBaselineDigest: baseline.Digest,
		FenceDigest: strings.Repeat("d", 64), LegacySourceNamespace: strings.Repeat("a", 32),
		LegacyCollectionEpoch: strings.Repeat("b", 32), LiveSourceNamespace: model.UsageLiveSourceNamespace(),
		LiveCollectionEpoch: model.UsageLiveCollectionEpoch(), DashboardEligibility: model.UsageEventProjectHours,
	}
	// The fixture owns a genuinely empty retained numeric source. Use the
	// production manifest/import path rather than fabricating a checkpoint.
	sourceKind := model.UsageEventSourceLegacyRelational
	if db.Dialector.Name() == "clickhouse" {
		sourceKind = model.UsageEventSourceLegacyClickHouse
	}
	plan := model.UsageEventBackfillPlan{
		SourceNamespace: lineage.LegacySourceNamespace, CollectionEpoch: lineage.LegacyCollectionEpoch,
		SourceKind: sourceKind, StartAt: start, EndAt: end, FenceDigest: lineage.FenceDigest,
	}
	page, err := model.InspectUsageEventBackfillBatch(t.Context(), db, plan, model.UsageEventBackfillCursor{}, 100)
	require.NoError(t, err)
	require.True(t, page.Exhausted)
	require.Zero(t, page.Next.Rows, "the fixture must own an empty retained numeric source")
	plan.ExpectedRows, plan.ManifestDigest = page.Next.Rows, page.Next.Digest
	progress, err := model.RunUsageEventBackfillBatch(t.Context(), db, plan, 100)
	require.NoError(t, err)
	require.True(t, progress.RetainedVerified)
	require.NoError(t, model.ActivateUsageStatisticsLineage(t.Context(), lineage, baseline),
		"fixture activation requires drained legacy buffers; repair the owning writer fixture instead of clearing pending evidence")
}

func decodeFlowQuotaResponse(t *testing.T, recorder *httptest.ResponseRecorder) flowQuotaResponse {
	t.Helper()
	require.Equal(t, http.StatusOK, recorder.Code)
	var payload flowQuotaResponse
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &payload))
	require.True(t, payload.Success, payload.Message)
	return payload
}

func TestGetAllFlowQuotaDatesUsesAdminDimensions(t *testing.T) {
	setupFlowControllerTestDB(t)

	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Set("role", common.RoleAdminUser)
	ctx.Request = httptest.NewRequest(http.MethodGet, "/api/data/flow?start_timestamp=1000&end_timestamp=2000&username=bob", nil)

	GetAllFlowQuotaDates(ctx)

	payload := decodeFlowQuotaResponse(t, recorder)
	require.Len(t, payload.Data, 1)
	assertUsageResponseCoverage(t, payload.Coverage, 1000, 2000)
	require.Equal(t, "bob", payload.Data[0].Username)
	require.Equal(t, "vip", payload.Data[0].UseGroup)
	require.Equal(t, "east", payload.Data[0].ChannelName)
	require.Empty(t, payload.Data[0].TokenName)
	require.Empty(t, payload.Data[0].NodeName)
}

func TestGetSiteUsageSummaryRequiresAdminAndReturnsDurableTotals(t *testing.T) {
	setupFlowControllerTestDB(t)
	path := "/api/data/site-summary?start_timestamp=1000&end_timestamp=2000"

	for _, role := range []int{common.RoleCommonUser, common.RoleAdminUser, common.RoleRootUser} {
		t.Run(strconv.Itoa(role), func(t *testing.T) {
			recorder := httptest.NewRecorder()
			ctx, _ := gin.CreateTestContext(recorder)
			ctx.Set("id", 1)
			ctx.Set("role", role)
			ctx.Request = httptest.NewRequest(http.MethodGet, path, nil)

			GetSiteUsageSummary(ctx)

			var payload siteUsageSummaryResponse
			require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &payload))
			if role == common.RoleCommonUser {
				require.NotEqual(t, http.StatusOK, recorder.Code)
				require.False(t, payload.Success)
				return
			}
			require.Equal(t, http.StatusOK, recorder.Code)
			require.True(t, payload.Success, payload.Message)
			require.Equal(t, int64(1000), payload.Data.Start)
			require.Equal(t, int64(2000), payload.Data.End)
			require.Greater(t, payload.Data.GeneratedAt, int64(0))
			require.Equal(t, int64(170), payload.Data.Last24h.Quota)
			require.Equal(t, int64(70), payload.Data.Last24h.TokenUsed)
			require.Equal(t, int64(3), payload.Data.Last24h.Count)
			require.Equal(t, int64(170), payload.Data.Historical.Quota)
			require.Equal(t, int64(3), payload.Data.Historical.Count)
			require.Len(t, payload.Data.Trend, 2)
			require.Equal(t, int64(1000), payload.Data.RecentCoverage.StartTimestamp)
			require.Equal(t, int64(2000), payload.Data.RecentCoverage.EndTimestamp)
		})
	}
}

func TestGetSiteUsageSummaryCachesOnlySuccessfulAuthorizedReads(t *testing.T) {
	setupFlowControllerTestDB(t)
	path := "/api/data/site-summary?start_timestamp=1100&end_timestamp=2000"
	request := func(role int, query string) siteUsageSummaryResponse {
		recorder := httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(recorder)
		ctx.Set("role", role)
		ctx.Request = httptest.NewRequest(http.MethodGet, query, nil)
		GetSiteUsageSummary(ctx)
		var payload siteUsageSummaryResponse
		require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &payload))
		return payload
	}
	first := request(common.RoleAdminUser, path)
	require.True(t, first.Success)
	require.Equal(t, int64(170), first.Data.Last24h.Quota)
	// A failed database read after the first response proves the cached
	// response remains usable without allowing authorization to be cached.
	const callback = "site_summary_cached_read"
	require.NoError(t, model.DB.Callback().Query().Before("gorm:query").Register(callback, func(tx *gorm.DB) {
		tx.AddError(errors.New("database unavailable after summary cached"))
	}))
	t.Cleanup(func() { require.NoError(t, model.DB.Callback().Query().Remove(callback)) })
	second := request(common.RoleRootUser, path)
	require.True(t, second.Success, second.Message)
	require.Equal(t, first.Data, second.Data)
	require.False(t, request(common.RoleCommonUser, path).Success)
	require.False(t, request(common.RoleAdminUser, "/api/data/site-summary?start_timestamp=2001&end_timestamp=2000").Success)
	siteUsageSummaryCache.Lock()
	siteUsageSummaryCache.expiresAt = time.Now().Add(-time.Second)
	siteUsageSummaryCache.Unlock()
	require.False(t, request(common.RoleAdminUser, path).Success, "expired cache entries must perform a fresh read and surface its error")
}

func TestGetSiteUsageSummaryDatabaseMatrix(t *testing.T) {
	for _, engine := range []struct {
		kind, env string
		typ       common.DatabaseType
	}{
		{"sqlite", "", common.DatabaseTypeSQLite},
		{"mysql", "TEST_MYSQL_DSN", common.DatabaseTypeMySQL},
		{"postgres", "TEST_POSTGRES_DSN", common.DatabaseTypePostgreSQL},
	} {
		t.Run(engine.kind, func(t *testing.T) {
			dsn := os.Getenv(engine.env)
			if engine.env != "" && dsn == "" {
				t.Skip(engine.env + " is not configured")
			}
			db, _ := newAuditTestDatabase(t, engine.kind, dsn)
			logs, _ := newAuditTestDatabase(t, "sqlite", "")
			useLogExportDatabases(t, db, logs, engine.typ, common.DatabaseTypeSQLite)
			require.NoError(t, db.AutoMigrate(&model.QuotaData{}))
			require.NoError(t, logs.AutoMigrate(&model.Log{}))
			testutil.MigrateUsageStatisticsForTestDatabase(t, db)
			require.NoError(t, db.Create(&model.QuotaData{CreatedAt: 1100, Count: 2, Quota: 10, TokenUsed: 100}).Error)
			activateUsageStatisticsForEmptyRetainedSource(t, logs, 1000, 2000)
			known := model.UsageEventKnownPromptTokens | model.UsageEventKnownCompletionTokens | model.UsageEventKnownQuota |
				model.UsageEventKnownCacheReadTokens | model.UsageEventKnownCacheWriteTokens | model.UsageEventKnownUsageSemantic
			for i := range 2 {
				report, err := model.NewUsageSourceReport(t.Context(), model.UsageEventSourceRelay, model.UsageEventKindConsume, model.UsageEventInput{
					KnownMask: known, OccurredAt: 7200, PromptTokens: 20, CompletionTokens: 5, QuotaMagnitude: 7, UsageSemantic: model.UsageSemanticOpenAI,
				})
				require.NoError(t, err)
				require.NoError(t, model.PrepareUsageSourceReport(t.Context(), report))
				require.NoError(t, model.ConfirmUsageEvent(t.Context(), report.Receipt, model.UsageEventOutcome{State: model.UsageEventSourceReady, EvidenceRef: "site-summary-fixture"}))
				if i == 0 {
					require.NoError(t, model.ApplyUsageEvent(t.Context(), report.Receipt))
				}
			}
			model.LOG_DB = nil
			recorder := httptest.NewRecorder()
			ctx, _ := gin.CreateTestContext(recorder)
			ctx.Set("role", common.RoleAdminUser)
			ctx.Request = httptest.NewRequest(http.MethodGet, "/api/data/site-summary?start_timestamp=7000&end_timestamp=8000", nil)
			GetSiteUsageSummary(ctx)
			var payload siteUsageSummaryResponse
			require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &payload))
			require.True(t, payload.Success, payload.Message)
			assert.EqualValues(t, 14, payload.Data.Last24h.Quota)
			assert.EqualValues(t, 50, payload.Data.Last24h.TokenUsed)
			assert.EqualValues(t, 2, payload.Data.Last24h.Count)
			assert.EqualValues(t, 24, payload.Data.Historical.Quota)
			assert.EqualValues(t, 4, payload.Data.Historical.Count)
			require.Len(t, payload.Data.Trend, 1)
			assert.EqualValues(t, 7200, payload.Data.Trend[0].CreatedAt)
			assert.False(t, payload.Data.RecentCoverage.Complete)
			assert.False(t, payload.Data.HistoricalCoverage.Complete)
			var version string
			query := "SELECT version()"
			if engine.kind == "sqlite" {
				query = "SELECT sqlite_version()"
			}
			require.NoError(t, db.Raw(query).Scan(&version).Error)
			t.Logf("site summary engine=%s version=%s totals=%v", engine.kind, version, payload.Data.Last24h)
		})
	}
}

func TestGetAllFlowQuotaDatesUsesRootDimensions(t *testing.T) {
	setupFlowControllerTestDB(t)

	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Set("role", common.RoleRootUser)
	ctx.Request = httptest.NewRequest(http.MethodGet, "/api/data/flow?start_timestamp=1000&end_timestamp=2000&username=alice", nil)

	GetAllFlowQuotaDates(ctx)

	payload := decodeFlowQuotaResponse(t, recorder)
	require.Len(t, payload.Data, 1)
	assertUsageResponseCoverage(t, payload.Coverage, 1000, 2000)
	require.Equal(t, "alice", payload.Data[0].Username)
	require.Equal(t, "node-a", payload.Data[0].NodeName)
	require.Equal(t, "primary", payload.Data[0].TokenName)
	require.Equal(t, "default", payload.Data[0].UseGroup)
	require.Equal(t, "east", payload.Data[0].ChannelName)
}

func TestGetUserFlowQuotaDatesRestrictsToAuthenticatedUser(t *testing.T) {
	setupFlowControllerTestDB(t)

	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Set("id", 1)
	ctx.Request = httptest.NewRequest(http.MethodGet, "/api/data/flow/self?start_timestamp=1000&end_timestamp=2000", nil)

	GetUserFlowQuotaDates(ctx)

	payload := decodeFlowQuotaResponse(t, recorder)
	require.Len(t, payload.Data, 1)
	assertUsageResponseCoverage(t, payload.Coverage, 1000, 2000)
	require.Empty(t, payload.Data[0].Username)
	require.Equal(t, "primary", payload.Data[0].TokenName)
	require.Equal(t, "default", payload.Data[0].UseGroup)
	require.Empty(t, payload.Data[0].ChannelName)
}

func assertUsageResponseCoverage(t *testing.T, coverage model.UsageStatisticsCoverageView, start, end int64) {
	t.Helper()
	require.False(t, coverage.Complete)
	require.Equal(t, model.UsageCoveragePartial, coverage.Coverage)
	require.Equal(t, model.UsageCoveragePartial, coverage.HistoricalCoverage)
	require.Equal(t, model.UsageCoveragePartial, coverage.LiveCoverage)
	require.Equal(t, start, coverage.StartTimestamp)
	require.Equal(t, end, coverage.EndTimestamp)
	require.True(t, coverage.LegacyBaselineIncluded)
}

func assertChannelUsageCoverage(t *testing.T, coverage model.UsageStatisticsCoverageView) {
	t.Helper()
	require.False(t, coverage.Complete)
	require.Equal(t, model.UsageCoveragePartial, coverage.Coverage)
	require.Equal(t, model.UsageCoverageUnknown, coverage.HistoricalCoverage)
	require.Equal(t, model.UsageCoveragePartial, coverage.LiveCoverage)
	require.Equal(t, int64(0), coverage.StartTimestamp)
	require.Equal(t, int64(0), coverage.EndTimestamp)
	require.False(t, coverage.LegacyBaselineIncluded)
}

func TestGetUserFlowQuotaDatesRejectsInvalidTimeRange(t *testing.T) {
	setupFlowControllerTestDB(t)

	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Set("id", 1)
	ctx.Request = httptest.NewRequest(http.MethodGet, "/api/data/flow/self?start_timestamp=bad&end_timestamp=2000", nil)

	GetUserFlowQuotaDates(ctx)

	require.Equal(t, http.StatusOK, recorder.Code)
	var payload flowQuotaResponse
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &payload))
	require.False(t, payload.Success)
	require.Equal(t, "invalid start_timestamp", payload.Message)
}

func TestQuotaDateHandlersReturnDashboardCoverageForEmptyTotals(t *testing.T) {
	setupFlowControllerTestDB(t)
	for _, tc := range []struct {
		name    string
		handler gin.HandlerFunc
		userID  int
	}{
		{name: "all", handler: GetAllQuotaDates},
		{name: "grouped users", handler: GetQuotaDatesByUser},
		{name: "authenticated user", handler: GetUserQuotaDates, userID: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			ctx, _ := gin.CreateTestContext(recorder)
			ctx.Set("id", tc.userID)
			ctx.Request = httptest.NewRequest(http.MethodGet, "/api/data?start_timestamp=1000&end_timestamp=2000", nil)
			tc.handler(ctx)

			var payload struct {
				Success  bool                              `json:"success"`
				Coverage model.UsageStatisticsCoverageView `json:"coverage"`
			}
			require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &payload))
			require.True(t, payload.Success)
			assertUsageResponseCoverage(t, payload.Coverage, 1000, 2000)
		})
	}
}

func TestChannelUsageEndpointsReturnLifetimeCoverageForEmptyTotals(t *testing.T) {
	setupFlowControllerTestDB(t)
	for _, tc := range []struct {
		name    string
		handler gin.HandlerFunc
		path    string
	}{
		{name: "list", handler: GetChannelUsages, path: "/api/channel/usage?ids=1"},
		{name: "detail", handler: GetChannelUsage, path: "/api/channel/1/usage"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			ctx, _ := gin.CreateTestContext(recorder)
			ctx.Request = httptest.NewRequest(http.MethodGet, tc.path, nil)
			if tc.name == "detail" {
				ctx.Params = gin.Params{{Key: "id", Value: "1"}}
			}
			tc.handler(ctx)
			var payload struct {
				Success  bool                              `json:"success"`
				Coverage model.UsageStatisticsCoverageView `json:"coverage"`
			}
			require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &payload))
			require.True(t, payload.Success)
			assertChannelUsageCoverage(t, payload.Coverage)
		})
	}
}

func TestRankingsReturnsCoverageBesideNumericData(t *testing.T) {
	setupFlowControllerTestDB(t)
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodGet, "/api/rankings?period=today", nil)
	GetRankings(ctx)

	var payload struct {
		Success          bool                              `json:"success"`
		Data             service.RankingsResponse          `json:"data"`
		Coverage         model.UsageStatisticsCoverageView `json:"coverage"`
		PreviousCoverage model.UsageStatisticsCoverageView `json:"previous_coverage"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &payload))
	require.True(t, payload.Success)
	require.Empty(t, payload.Data.Models)
	require.Equal(t, model.UsageStatisticsCoverageView{}, payload.Data.Coverage, "coverage is exposed beside data")
	require.Equal(t, model.UsageCoveragePartial, payload.Coverage.Coverage)
	require.Equal(t, model.UsageCoveragePartial, payload.PreviousCoverage.Coverage)
	require.Equal(t, model.UsageCoveragePartial, payload.Coverage.HistoricalCoverage)
	require.True(t, payload.Coverage.LegacyBaselineIncluded)
	require.Greater(t, payload.Coverage.EndTimestamp, payload.Coverage.StartTimestamp)
	require.Equal(t, payload.Coverage.StartTimestamp-1, payload.PreviousCoverage.EndTimestamp)
	require.Equal(t, "private, no-cache", recorder.Header().Get("Cache-Control"))
	etag := recorder.Header().Get("ETag")
	require.NotEmpty(t, etag)

	// Revalidating with exact or strong-form ETag returns 304 Not Modified with no body.
	for _, ifNoneMatch := range []string{etag, strings.TrimPrefix(etag, "W/")} {
		reval := httptest.NewRecorder()
		revalCtx, _ := gin.CreateTestContext(reval)
		revalCtx.Request = httptest.NewRequest(http.MethodGet, "/api/rankings?period=today", nil)
		revalCtx.Request.Header.Set("If-None-Match", ifNoneMatch)
		GetRankings(revalCtx)
		require.Equal(t, http.StatusNotModified, reval.Code)
		require.Empty(t, reval.Body.Bytes())
		require.Equal(t, etag, reval.Header().Get("ETag"))
	}
}

func TestRankingAndModelUsageEndpointsShareCalendarWindow(t *testing.T) {
	setupFlowControllerTestDB(t)
	location, err := time.LoadLocation("Asia/Kathmandu")
	require.NoError(t, err)
	oldLocal := time.Local
	time.Local = location
	t.Cleanup(func() { time.Local = oldLocal })

	rankRecorder := httptest.NewRecorder()
	rankContext, _ := gin.CreateTestContext(rankRecorder)
	rankContext.Request = httptest.NewRequest(http.MethodGet, "/api/rankings?period=calendar_week", nil)
	GetRankings(rankContext)
	require.Equal(t, http.StatusOK, rankRecorder.Code)
	var rankingPayload struct {
		Coverage model.UsageStatisticsCoverageView `json:"coverage"`
	}
	require.NoError(t, common.Unmarshal(rankRecorder.Body.Bytes(), &rankingPayload))

	drawerRecorder := httptest.NewRecorder()
	drawerContext, _ := gin.CreateTestContext(drawerRecorder)
	drawerContext.Request = httptest.NewRequest(http.MethodGet, "/api/rankings/model-usage?model=gpt-a&period=calendar_week", nil)
	GetRankingModelUsage(drawerContext)
	require.Equal(t, http.StatusOK, drawerRecorder.Code)
	var drawerPayload struct {
		Data struct {
			StartTime int64 `json:"start_time"`
			EndTime   int64 `json:"end_time"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(drawerRecorder.Body.Bytes(), &drawerPayload))
	assert.Equal(t, rankingPayload.Coverage.StartTimestamp, drawerPayload.Data.StartTime)
	assert.LessOrEqual(t, drawerPayload.Data.EndTime-rankingPayload.Coverage.EndTimestamp, int64(1))
	assert.Equal(t, time.Monday, time.Unix(drawerPayload.Data.StartTime, 0).In(location).Weekday(), "calendar week begins Monday in site timezone")
	assert.Zero(t, time.Unix(drawerPayload.Data.StartTime, 0).In(location).Hour())
	assert.Zero(t, time.Unix(drawerPayload.Data.StartTime, 0).In(location).Minute())
}
