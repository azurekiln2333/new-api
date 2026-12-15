package controller

import (
	"net/http"
	"net/http/httptest"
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

func TestChannelUsageDetailAttachesOnlyItsOwnModelStatus(t *testing.T) {
	setupFlowControllerTestDB(t)
	require.NoError(t, model.DB.AutoMigrate(&model.PerfMetric{}))
	// The fixture channel declares both models, so every row the drawer shows
	// comes from the configured model list even without consume logs.
	require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", 1).
		Update("models", "gpt-a,gpt-b").Error)
	// Both channels share the model and bucket; the drawer must not merge them.
	hour := time.Now().Unix() - time.Now().Unix()%3600 - 3600
	for _, row := range []model.PerfMetric{
		{ModelName: "gpt-a", Group: "default", ChannelId: 1, BucketTs: hour, RequestCount: 4, SuccessCount: 4},
		{ModelName: "gpt-a", Group: "default", ChannelId: 2, BucketTs: hour, RequestCount: 6, SuccessCount: 0},
		{ModelName: "gpt-a", Group: "default", ChannelId: 0, BucketTs: hour, RequestCount: 100, SuccessCount: 0},
	} {
		require.NoError(t, model.UpsertPerfMetric(&row))
	}

	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodGet, "/api/channel/1/usage", nil)
	ctx.Params = gin.Params{{Key: "id", Value: "1"}}
	GetChannelUsage(ctx)

	var payload struct {
		Success bool `json:"success"`
		Data    struct {
			Models []model.ChannelModelUsage `json:"models"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &payload))
	require.True(t, payload.Success)
	byName := make(map[string]model.ChannelModelUsage, len(payload.Data.Models))
	for _, usage := range payload.Data.Models {
		byName[usage.ModelName] = usage
	}
	assert.Equal(t, map[string]float64{"24h": 100, "12h": 100, "6h": 100}, byName["gpt-a"].SuccessRateWindows,
		"the channel sees its own samples only, never the sibling channel or unattributed rows")

	// A model without a sampled request keeps no window at all instead of zero.
	for name, usage := range byName {
		if name == "gpt-a" {
			continue
		}
		assert.Nil(t, usage.SuccessRateWindows, name)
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
}
