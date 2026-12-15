package perfmetrics

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/internal/testutil"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/glebarez/sqlite"
	"github.com/go-redis/redis/v8"
	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func TestClassifyRelayOutcome(t *testing.T) {
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	for _, tc := range []struct {
		name string
		ctx  context.Context
		err  *types.NewAPIError
		want Outcome
	}{
		{"success", context.Background(), nil, OutcomeSuccess},
		{"upstream bad request", context.Background(), types.InitOpenAIError("unknown", 400), OutcomeIgnored},
		{"upstream credentials returned as 400", context.Background(), types.InitOpenAIError("invalid_api_key", 400), OutcomeFailure},
		{"wrapped credentials keep their cause", context.Background(), types.NewErrorWithStatusCode(types.InitOpenAIError("invalid_api_key", 400), types.ErrorCodeInvalidRequest, 400), OutcomeFailure},
		{"upstream context limit returned as 500", context.Background(), types.InitOpenAIError("context_length_exceeded", 500), OutcomeIgnored},
		{"local rate limit", context.Background(), types.NewErrorWithStatusCode(errors.New("limited"), types.ErrorCodeInvalidRequest, 429), OutcomeIgnored},
		{"upstream rate limit", context.Background(), types.InitOpenAIError("rate_limit_exceeded", 429), OutcomeFailure},
		{"local quota", context.Background(), types.NewError(errors.New("quota"), types.ErrorCodeInsufficientUserQuota), OutcomeIgnored},
		{"local violation fee", context.Background(), types.NewError(errors.New("csam"), types.ErrorCodeViolationFeeGrokCSAM), OutcomeIgnored},
		{"upstream quota", context.Background(), types.InitOpenAIError("insufficient_quota", 429), OutcomeFailure},
		{"upstream gateway quota", context.Background(), types.InitOpenAIError(types.ErrorCodeInsufficientUserQuota, 403), OutcomeFailure},
		{"unavailable channel", context.Background(), types.NewErrorWithStatusCode(errors.New("disabled"), types.ErrorCodeGetChannelFailed, 403), OutcomeFailure},
		{"empty upstream response", context.Background(), types.NewError(errors.New("empty"), types.ErrorCodeEmptyResponse), OutcomeFailure},
		{"network failure", context.Background(), types.NewOpenAIError(errors.New("connection refused"), types.ErrorCodeDoRequestFailed, 500), OutcomeFailure},
		{"connection closed after non-stream response", canceled, nil, OutcomeSuccess},
		{"client cancellation", canceled, types.NewOpenAIError(errors.New("context canceled"), types.ErrorCodeDoRequestFailed, 500), OutcomeIgnored},
		{"upstream deadline", context.Background(), types.NewOpenAIError(context.DeadlineExceeded, types.ErrorCodeDoRequestFailed, 504), OutcomeFailure},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, ClassifyRelayOutcome(tc.ctx, &relaycommon.RelayInfo{}, tc.err))
		})
	}
	assert.Equal(t, OutcomeIgnored, ClassifyRelayOutcome(context.Background(), &relaycommon.RelayInfo{PerformanceBusinessRejection: true}, nil))
}

func TestStreamOutcomeClassification(t *testing.T) {
	for _, tc := range []struct {
		name string
		mark func(*relaycommon.StreamStatus)
		end  relaycommon.StreamEndReason
		want Outcome
	}{
		{"completed", (*relaycommon.StreamStatus).MarkCompleted, relaycommon.StreamEndReasonEOF, OutcomeSuccess},
		{"business rejection", func(s *relaycommon.StreamStatus) { s.MarkFailed("context_length_exceeded", "", 0) }, relaycommon.StreamEndReasonEOF, OutcomeIgnored},
		{"service error", func(s *relaycommon.StreamStatus) { s.MarkFailed("server_error", "", 0) }, relaycommon.StreamEndReasonEOF, OutcomeFailure},
		{"error after completion", func(s *relaycommon.StreamStatus) { s.MarkCompleted(); s.MarkFailed("", "server_error", 0) }, relaycommon.StreamEndReasonEOF, OutcomeFailure},
		{"output limit", func(s *relaycommon.StreamStatus) { s.MarkIncomplete("max_output_tokens") }, relaycommon.StreamEndReasonEOF, OutcomeSuccess},
		{"content filter", func(s *relaycommon.StreamStatus) { s.MarkIncomplete("content_filter") }, relaycommon.StreamEndReasonEOF, OutcomeIgnored},
		{"client cancel", (*relaycommon.StreamStatus).MarkCancelled, relaycommon.StreamEndReasonEOF, OutcomeIgnored},
		{"client gone", nil, relaycommon.StreamEndReasonClientGone, OutcomeIgnored},
		{"timeout", nil, relaycommon.StreamEndReasonTimeout, OutcomeFailure},
		{"missing terminal", nil, relaycommon.StreamEndReasonEOF, OutcomeFailure},
		{"done marker without terminal", nil, relaycommon.StreamEndReasonDone, OutcomeSuccess},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stream := relaycommon.NewStreamStatus()
			stream.RequireTerminal()
			if tc.mark != nil {
				tc.mark(stream)
			}
			stream.SetEndReason(tc.end, nil)
			assert.Equal(t, tc.want, ClassifyRelayOutcome(context.Background(), &relaycommon.RelayInfo{StreamStatus: stream}, nil))
		})
	}
}

func TestClientCancellationDuringUpstreamRead(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	stream := relaycommon.NewStreamStatus()
	stream.RequireTerminal()
	stream.SetEndReason(relaycommon.StreamEndReasonScannerErr, errors.New("reader closed"))
	assert.Equal(t, OutcomeIgnored, ClassifyRelayOutcome(ctx, &relaycommon.RelayInfo{StreamStatus: stream}, nil))

	deadline := relaycommon.NewStreamStatus()
	deadline.SetEndReason(relaycommon.StreamEndReasonClientGone, context.DeadlineExceeded)
	assert.Equal(t, OutcomeFailure, ClassifyRelayOutcome(context.Background(), &relaycommon.RelayInfo{StreamStatus: deadline}, nil))
}

func TestPerformanceWindowIncludesCurrentHour(t *testing.T) {
	now := time.Date(2026, 9, 14, 12, 37, 0, 0, time.UTC)
	start, end := queryWindow(now, 24)
	assert.Equal(t, time.Date(2026, 9, 13, 13, 0, 0, 0, time.UTC).Unix(), start)
	assert.Equal(t, now.Unix(), end)
}

func TestHourlySuccessSeriesWeightsSmallerBuckets(t *testing.T) {
	points := recentSuccessSeries(map[int64]counters{
		3600: {requestCount: 100, successCount: 100},
		3900: {requestCount: 1},
		7200: {requestCount: 1, successCount: 1},
	})
	assert.Equal(t, []SuccessRatePoint{{Ts: 3600, SuccessRate: 99.01}, {Ts: 7200, SuccessRate: 100}}, points)
}

func TestModelSuccessRateWindowsUseWeightedCountersAndSupportedResolution(t *testing.T) {
	end := time.Date(2026, 12, 7, 12, 37, 0, 0, time.UTC).Unix()
	hour := end - end%3600
	buckets := map[int64]counters{
		hour - 24*3600: {requestCount: 1000, successCount: 1000},
		hour - 23*3600: {requestCount: 100, successCount: 100},
		hour - 11*3600: {requestCount: 100},
		hour - 5*3600:  {requestCount: 2, successCount: 1},
		hour:           {requestCount: 1},
		end + 3600:     {requestCount: 1000, successCount: 1000},
	}
	assert.Equal(t, map[string]float64{
		"24h": 49.75, "12h": 0.97, "6h": 33.33, "1h": 0,
	}, modelSuccessRateWindows(buckets, hour-23*3600, end, 3600))
	assert.Empty(t, modelSuccessRateWindows(nil, hour-23*3600, end, 3600))
	assert.Equal(t, map[string]float64{"1h": 0}, modelSuccessRateWindows(buckets, hour, end, 3600))

	minuteBuckets := map[int64]counters{
		hour + 26*60: {requestCount: 100, successCount: 100},
		hour + 27*60: {requestCount: 1, successCount: 1},
		hour + 36*60: {requestCount: 9},
	}
	windows := modelSuccessRateWindows(minuteBuckets, hour-23*3600, end, 60)
	assert.Equal(t, 10.0, windows["10min"], "use request counts, not an average of bucket percentages")
	assert.Equal(t, 91.82, windows["1h"])
	assert.Equal(t, counters{requestCount: 9}, minuteBuckets[hour+36*60], "window calculation must not mutate stored counters")
}

func TestRecentHistoryRejectsOversizedModelLists(t *testing.T) {
	_, err := QuerySummaryAll(24, nil, make([]string, 51)...)
	require.EqualError(t, err, "Invalid parameters")
}

func TestRecordRedisUsesBackendSnapshotBeforeScheduling(t *testing.T) {
	previousEnabled, previousClient := common.RedisEnabled, common.RDB
	previousSchedule := scheduleRedisRecord
	hotBuckets.Clear()
	t.Cleanup(func() {
		common.RedisEnabled, common.RDB = previousEnabled, previousClient
		scheduleRedisRecord = previousSchedule
		hotBuckets.Clear()
	})
	// Hold submitted work until after Record returns and the backend globals
	// change. No sleeps, pool saturation or network service are needed.
	var pending []func()
	scheduleRedisRecord = func(work func()) { pending = append(pending, work) }
	capturedCalls, replacementCalls := 0, 0
	captured := redis.NewClient(&redis.Options{
		MaxRetries: -1,
		Dialer: func(context.Context, string, string) (net.Conn, error) {
			capturedCalls++
			return nil, errors.New("test Redis connection is unavailable")
		},
	})
	t.Cleanup(func() { require.NoError(t, captured.Close()) })
	replacement := redis.NewClient(&redis.Options{
		MaxRetries: -1,
		Dialer: func(context.Context, string, string) (net.Conn, error) {
			replacementCalls++
			return nil, errors.New("replacement Redis must not receive the old sample")
		},
	})
	t.Cleanup(func() { require.NoError(t, replacement.Close()) })

	common.RedisEnabled, common.RDB = false, captured
	Record(Sample{Model: "redis-disabled", Success: true})
	assert.Empty(t, pending, "disabled Redis must not schedule background work")
	common.RedisEnabled, common.RDB = true, nil
	Record(Sample{Model: "redis-unconfigured", Success: true})
	assert.Empty(t, pending, "a missing client must not schedule background work")

	common.RedisEnabled, common.RDB = true, captured
	Record(Sample{Model: "redis-snapshot", Success: true})
	require.Len(t, pending, 1)
	common.RedisEnabled, common.RDB = false, replacement
	pending[0]()
	assert.Equal(t, 1, capturedCalls, "queued work must retain its original client even after Redis is disabled")
	assert.Zero(t, replacementCalls)
	assert.Equal(t, map[bucketKey]counters{
		{model: "redis-disabled", group: "default"}:     {requestCount: 1, successCount: 1},
		{model: "redis-unconfigured", group: "default"}: {requestCount: 1, successCount: 1},
		{model: "redis-snapshot", group: "default"}:     {requestCount: 1, successCount: 1},
	}, mergedHotBuckets(), "Redis configuration does not change local sampling")
}

// Terminal task sampling: success/failure counts, end-to-end latency, and
// token throughput only for successful tasks that report tokens.
func TestRecordTaskResultSamplesTerminalTasks(t *testing.T) {
	hotBuckets.Clear()
	t.Cleanup(func() { hotBuckets.Clear() })
	now := time.Now().Unix()
	RecordTaskResult(&model.Task{
		Status:     model.TaskStatusSuccess,
		Group:      "a",
		SubmitTime: now - 120,
		StartTime:  now - 100,
		FinishTime: now,
		Properties: model.Properties{OriginModelName: "video-model"},
	}, &relaycommon.TaskInfo{TotalTokens: 5000})
	RecordTaskResult(&model.Task{
		Status:     model.TaskStatusFailure,
		Group:      "a",
		SubmitTime: now - 60,
		FinishTime: now,
		Properties: model.Properties{OriginModelName: "video-model"},
	}, relaycommon.FailTaskInfo("boom"))
	RecordTaskResult(&model.Task{Status: model.TaskStatusSuccess, FinishTime: now}, nil)

	assert.Equal(t, map[bucketKey]counters{
		{model: "video-model", group: "a"}: {
			requestCount:   2,
			successCount:   1,
			totalLatencyMs: 180000,
			outputTokens:   5000,
			generationMs:   100000,
		},
	}, mergedHotBuckets())
}

// Immediate submit results: only successes are sampled, timed from relay start.
func TestRecordImmediateTaskResultSamplesSuccessOnly(t *testing.T) {
	hotBuckets.Clear()
	t.Cleanup(func() { hotBuckets.Clear() })
	info := &relaycommon.RelayInfo{OriginModelName: "image-model", UsingGroup: "a", StartTime: time.Now().Add(-2 * time.Second)}
	RecordImmediateTaskResult(info, &relaycommon.TaskInfo{Status: model.TaskStatusSuccess, TotalTokens: 4096})
	RecordImmediateTaskResult(info, relaycommon.FailTaskInfo("boom"))
	RecordImmediateTaskResult(info, &relaycommon.TaskInfo{Status: model.TaskStatusInProgress})
	RecordImmediateTaskResult(info, nil)

	merged := mergedHotBuckets()
	require.Len(t, merged, 1)
	got := merged[bucketKey{model: "image-model", group: "a"}]
	assert.GreaterOrEqual(t, got.totalLatencyMs, int64(2000))
	assert.Equal(t, counters{
		requestCount:   1,
		successCount:   1,
		totalLatencyMs: got.totalLatencyMs,
		outputTokens:   4096,
		generationMs:   got.totalLatencyMs,
	}, got)
}

// A channel's status windows read the same samples as the model square, but
// only the rows attributed to that channel. Another channel's requests and the
// pre-channel rows must never leak into them.
func TestChannelModelWindowsIsolateChannels(t *testing.T) {
	testutil.UseInactiveChannelBudget(t)
	db := model.DB
	require.NoError(t, db.AutoMigrate(&model.PerfMetric{}))
	hotBuckets.Clear()
	t.Cleanup(func() { hotBuckets.Clear() })

	// Hourly buckets cannot describe a ten minute window, so it stays absent for
	// both the model square and the channel, exactly as before.
	hourlyWindows := func(rate float64) map[string]float64 {
		return map[string]float64{"24h": rate, "12h": rate, "6h": rate, "1h": rate}
	}

	for _, sample := range []Sample{
		{Model: "shared-model", Group: "default", ChannelId: 11, Success: true},
		{Model: "shared-model", Group: "default", ChannelId: 11, Success: true},
		{Model: "shared-model", Group: "default", ChannelId: 12, Success: false},
		{Model: "shared-model", Group: "default", Success: true},
	} {
		Record(sample)
	}

	windows, err := ChannelModelWindows(11)
	require.NoError(t, err)
	assert.Equal(t, map[string]map[string]float64{"shared-model": hourlyWindows(100)}, windows, "only the samples recorded against channel 11 count")

	windows, err = ChannelModelWindows(12)
	require.NoError(t, err)
	assert.Equal(t, map[string]map[string]float64{"shared-model": hourlyWindows(0)}, windows, "a zero success rate stays reported instead of becoming absent")

	windows, err = ChannelModelWindows(13)
	require.NoError(t, err)
	assert.Empty(t, windows, "a channel without samples has no windows")

	windows, err = ChannelModelWindows(0)
	require.NoError(t, err)
	assert.Empty(t, windows, "unattributed rows never become channel status")

	// The model-square aggregate is unchanged by the channel dimension: every
	// finished request still contributes exactly one sample.
	summary, err := QuerySummaryAll(24, nil)
	require.NoError(t, err)
	require.Len(t, summary.Models, 1)
	assert.Equal(t, 75.0, summary.Models[0].SuccessRate)
	assert.Equal(t, hourlyWindows(75), summary.Models[0].SuccessRateWindows)
	assert.Equal(t, int64(4), summary.Models[0].RequestCount)

	// Persisted rows keep the same attribution, and the flush keeps channels apart.
	hotBuckets.Clear()
	now := time.Now()
	start, _ := queryWindow(now, 24)
	hour := now.Unix() - now.Unix()%3600 - 3600
	for _, row := range []model.PerfMetric{
		{ModelName: "channel-scoped-model", Group: "a", ChannelId: 21, BucketTs: hour, RequestCount: 10, SuccessCount: 10},
		{ModelName: "channel-scoped-model", Group: "a", ChannelId: 22, BucketTs: hour, RequestCount: 10, SuccessCount: 5},
		{ModelName: "channel-scoped-model", Group: "a", ChannelId: 0, BucketTs: hour, RequestCount: 100, SuccessCount: 0},
	} {
		require.NoError(t, model.UpsertPerfMetric(&row))
	}

	channelRows, err := model.GetPerfMetricChannelBuckets(21, start, now.Unix())
	require.NoError(t, err)
	require.Len(t, channelRows, 1)
	assert.Equal(t, model.PerfMetricSummaryBucket{ModelName: "channel-scoped-model", BucketTs: hour, RequestCount: 10, SuccessCount: 10}, channelRows[0])

	// Only whole buckets at or after each window's start count, so a row in the
	// previous complete hour cannot describe the current one-hour window. That is
	// the model square's existing rule and the channel reuses it unchanged.
	channelWindows, err := ChannelModelWindows(22)
	require.NoError(t, err)
	assert.Equal(t, map[string]map[string]float64{
		"channel-scoped-model": {"24h": 50, "12h": 50, "6h": 50},
	}, channelWindows, "channel 22 reports its own rows, never channel 21's or the unattributed ones")

	siblingWindows, err := ChannelModelWindows(21)
	require.NoError(t, err)
	assert.Equal(t, map[string]map[string]float64{
		"channel-scoped-model": {"24h": 100, "12h": 100, "6h": 100},
	}, siblingWindows)

	unattributed, err := model.GetPerfMetricChannelBuckets(0, start, now.Unix())
	require.NoError(t, err)
	assert.Empty(t, unattributed, "rows without a channel never become channel status")

	// A live sample joins its own channel only, never a sibling's bucket. The
	// ten minute and hourly windows follow the model-square rule: only buckets at
	// or after the window start count, so the live current-hour bucket wins.
	Record(Sample{Model: "channel-scoped-model", Group: "a", ChannelId: 22, Success: true})
	liveWindows, err := ChannelModelWindows(22)
	require.NoError(t, err)
	assert.Equal(t, map[string]map[string]float64{
		"channel-scoped-model": {"24h": 54.55, "12h": 54.55, "6h": 54.55, "1h": 100},
	}, liveWindows)
	siblingWindows, err = ChannelModelWindows(21)
	require.NoError(t, err)
	assert.Equal(t, map[string]map[string]float64{
		"channel-scoped-model": {"24h": 100, "12h": 100, "6h": 100},
	}, siblingWindows, "live work never moves into another channel's status")
	// A flush drains only completed buckets. The current one stays hot and keeps
	// its own channel, so a sibling still sees nothing of it.
	flushCompletedBuckets()
	persisted, err := model.GetPerfMetricChannelBuckets(22, start, now.Unix())
	require.NoError(t, err)
	var total model.PerfMetricSummaryBucket
	for _, row := range persisted {
		total.RequestCount += row.RequestCount
		total.SuccessCount += row.SuccessCount
	}
	assert.Equal(t, int64(10), total.RequestCount)
	assert.Equal(t, int64(5), total.SuccessCount)
	unattributed, err = model.GetPerfMetricChannelBuckets(0, start, now.Unix())
	require.NoError(t, err)
	assert.Empty(t, unattributed)
	liveSibling, err := ChannelModelWindows(21)
	require.NoError(t, err)
	assert.Equal(t, siblingWindows, liveSibling, "a flush changes no other channel's status")
	liveChannel, err := ChannelModelWindows(22)
	require.NoError(t, err)
	assert.Equal(t, map[string]map[string]float64{
		"channel-scoped-model": {"24h": 54.55, "12h": 54.55, "6h": 54.55, "1h": 100},
	}, liveChannel)

	// The model-square aggregate still sums every channel's rows.
	summary, err = QuerySummaryAll(24, nil, "channel-scoped-model")
	require.NoError(t, err)
	byName := lo.KeyBy(summary.Models, func(m ModelSummary) string { return m.ModelName })
	assert.Equal(t, int64(121), byName["channel-scoped-model"].RequestCount)
}

func mergedHotBuckets() map[bucketKey]counters {
	merged := map[bucketKey]counters{}
	hotBuckets.Range(func(key, value any) bool {
		k := key.(bucketKey)
		k.bucketTs = 0
		mergeCounters(merged, k, value.(*atomicBucket).snapshot())
		return true
	})
	return merged
}

// TEST_PERF_MYSQL_DSN / TEST_PERF_POSTGRES_DSN optionally run the aggregation
// against isolated real MySQL/PostgreSQL databases.
func TestPerformanceAggregationAndFlush(t *testing.T) {
	for _, dialect := range []struct{ name, env string }{
		{"sqlite", ""}, {"mysql", "TEST_PERF_MYSQL_DSN"}, {"postgres", "TEST_PERF_POSTGRES_DSN"},
	} {
		t.Run(dialect.name, func(t *testing.T) {
			dsn := ""
			if dialect.env != "" {
				dsn = os.Getenv(dialect.env)
				if dsn == "" {
					t.Skip("isolated test database DSN is not configured")
				}
			}
			t.Setenv("SQL_DSN", dsn)
			t.Setenv("CHANNEL_BUDGET_ENABLED", "false")
			oldDB, oldPath, oldMaster, oldRedis := model.DB, common.SQLitePath, common.IsMasterNode, common.RedisEnabled
			oldType, oldLogType := common.MainDatabaseType(), common.LogDatabaseType()
			common.SQLitePath, common.IsMasterNode, common.RedisEnabled = filepath.Join(t.TempDir(), "perf.db"), false, false
			hotBuckets.Clear()
			t.Cleanup(func() {
				if model.DB != nil && model.DB != oldDB {
					pool, err := model.DB.DB()
					if assert.NoError(t, err) {
						assert.NoError(t, pool.Close())
					}
				}
				model.DB, common.SQLitePath, common.IsMasterNode, common.RedisEnabled = oldDB, oldPath, oldMaster, oldRedis
				common.SetDatabaseTypes(oldType, oldLogType)
				hotBuckets.Clear()
			})
			// Seed the schema required by follower startup before opening it.
			var driver gorm.Dialector
			switch dialect.name {
			case "mysql":
				driver = mysql.Open(dsn)
			case "postgres":
				driver = postgres.Open(dsn)
			default:
				driver = sqlite.Open(common.SQLitePath)
			}
			seed, err := gorm.Open(driver, &gorm.Config{})
			require.NoError(t, err)
			seedSQL, err := seed.DB()
			require.NoError(t, err)
			t.Cleanup(func() { assert.NoError(t, seedSQL.Close()) })
			seedErr := seed.AutoMigrate(&model.Option{})
			require.NoError(t, seedErr)
			testutil.MigrateUsageStatisticsForTestDatabase(t, seed)
			require.NoError(t, seedSQL.Close())
			require.NoError(t, model.InitDB())
			db := model.DB
			require.NoError(t, db.Migrator().DropTable(&model.PerfMetric{}))
			require.NoError(t, db.AutoMigrate(&model.PerfMetric{}))
			versionQuery := "SELECT version()"
			if dialect.name == "sqlite" {
				versionQuery = "SELECT sqlite_version()"
			}
			var version string
			require.NoError(t, db.Raw(versionQuery).Scan(&version).Error)
			t.Logf("database version: %s", version)

			now := time.Now()
			start, _ := queryWindow(now, 24)
			hour := now.Unix() - now.Unix()%3600 - 3600
			// Historical counters remain usable without reclassification or migration.
			for _, row := range []model.PerfMetric{
				{ModelName: "test-model", Group: "a", BucketTs: hour, RequestCount: 100, SuccessCount: 100, TotalLatencyMs: 100000, TtftCount: 100, TtftSumMs: 10000, OutputTokens: 200, GenerationMs: 40000},
				{ModelName: "test-model", Group: "inactive", BucketTs: hour, RequestCount: 100},
				{ModelName: "test-model", Group: "a", BucketTs: start - 3600, RequestCount: 100},
			} {
				require.NoError(t, model.UpsertPerfMetric(&row))
			}
			groups := []string{"a", "b"}

			RecordRelayResult(context.Background(), &relaycommon.RelayInfo{OriginModelName: "test-model", UsingGroup: "b", StartTime: now}, types.InitOpenAIError("unknown", 400))
			businessRejected, err := QuerySummaryAll(24, groups)
			require.NoError(t, err)
			require.NotNil(t, businessRejected.Summary)
			assert.Equal(t, 100.0, businessRejected.Summary.SuccessRate)

			failure := &atomicBucket{}
			failure.add(Sample{LatencyMs: 2000})
			hotBuckets.Store(bucketKey{model: "test-model", group: "b", bucketTs: hour}, failure)
			before, err := Query(QueryParams{Model: "test-model", Hours: 24, AllowedGroups: groups})
			require.NoError(t, err)
			require.NotNil(t, before.Summary)
			assert.Equal(t, Summary{SuccessRate: 99.01, AvgLatencyMs: 1009, AvgTps: 5}, *before.Summary)
			assert.Equal(t, start, before.WindowStart)
			require.Len(t, before.Series, 1)
			assert.Equal(t, hour, before.Series[0].Ts)
			assert.InDelta(t, 99.01, before.Series[0].SuccessRate, 0.01)
			require.Len(t, before.Groups, 2)

			summary, err := QuerySummaryAll(24, groups)
			require.NoError(t, err)
			assert.Equal(t, before.Summary, summary.Summary)
			require.Len(t, summary.Models, 1)
			assert.Equal(t, 99.01, summary.Models[0].SuccessRate)
			assert.Equal(t, map[string]float64{"24h": 99.01, "12h": 99.01, "6h": 99.01}, summary.Models[0].SuccessRateWindows)
			assert.Equal(t, 99.01, summary.Models[0].RecentSuccessSeries[0].SuccessRate)
			encoded, err := common.Marshal(summary)
			require.NoError(t, err)
			assert.NotContains(t, string(encoded), "request_count")
			assert.NotContains(t, string(encoded), "success_count")

			flushCompletedBuckets()
			flushCompletedBuckets()
			after, err := Query(QueryParams{Model: "test-model", Hours: 24, AllowedGroups: groups})
			require.NoError(t, err)
			assert.Equal(t, before.Summary, after.Summary)
			assert.Equal(t, before.Series, after.Series)

			RecordRelayResult(context.Background(), &relaycommon.RelayInfo{OriginModelName: "test-model", UsingGroup: "a", StartTime: now}, types.InitOpenAIError("context_length_exceeded", 400))
			after, err = Query(QueryParams{Model: "test-model", Hours: 24, AllowedGroups: groups})
			require.NoError(t, err)
			assert.Equal(t, before.Summary, after.Summary)
			onlyA, err := Query(QueryParams{Model: "test-model", Group: "a", Hours: 24, AllowedGroups: groups})
			require.NoError(t, err)
			assert.Equal(t, 100.0, onlyA.Summary.SuccessRate)
			empty, err := Query(QueryParams{Model: "missing", Hours: 24, AllowedGroups: groups})
			require.NoError(t, err)
			assert.Nil(t, empty.Summary)
			assert.Empty(t, empty.Series)

			require.NoError(t, model.UpsertPerfMetric(&model.PerfMetric{ModelName: "second-model", Group: "a", BucketTs: hour, RequestCount: 1}))
			combined, err := QuerySummaryAll(24, groups)
			require.NoError(t, err)
			assert.Equal(t, 98.04, combined.Summary.SuccessRate)
			assert.Equal(t, 99.01, combined.Models[0].SuccessRate)

			t.Run("recent models are summarized over their status sample hours", func(t *testing.T) {
				for i := range 26 {
					require.NoError(t, model.UpsertPerfMetric(&model.PerfMetric{
						ModelName: "history-model", Group: "a", BucketTs: hour - int64(i+1)*6*3600,
						RequestCount: 1, SuccessCount: 1,
					}))
				}
				for _, row := range []model.PerfMetric{
					{ModelName: "history-model", Group: "a", BucketTs: hour + 60, RequestCount: 100, SuccessCount: 100},
					{ModelName: "history-model", Group: "inactive", BucketTs: hour + 120, RequestCount: 100},
					{ModelName: "history-model", Group: "a", BucketTs: hour + 2*3600, RequestCount: 1},
					{ModelName: "history-idle", Group: "a", BucketTs: hour - 3*24*3600, RequestCount: 1},
					{ModelName: "history-hidden", Group: "inactive", BucketTs: hour - 3*24*3600, RequestCount: 1},
				} {
					require.NoError(t, model.UpsertPerfMetric(&row))
				}
				require.NoError(t, db.Create(&model.PerfMetric{ModelName: "history-model", Group: "a", BucketTs: hour - 3600}).Error)
				hotFailure := &atomicBucket{}
				hotFailure.add(Sample{})
				hotBuckets.Store(bucketKey{model: "history-model", group: "b", bucketTs: hour + 120}, hotFailure)
				hotSuccess := &atomicBucket{}
				hotSuccess.add(Sample{Success: true})
				hotBuckets.Store(bucketKey{model: "history-hot", group: "a", bucketTs: hour}, hotSuccess)
				hiddenFailure := &atomicBucket{}
				hiddenFailure.add(Sample{})
				hotBuckets.Store(bucketKey{model: "history-hidden", group: "inactive", bucketTs: hour}, hiddenFailure)

				window, err := QuerySummaryAll(24, groups)
				require.NoError(t, err)
				history, err := QuerySummaryAll(24, groups, "history-model", "history-idle", "history-hidden", "history-hot", "missing")
				require.NoError(t, err)
				assert.Equal(t, window.WindowStart, history.WindowStart)
				summaries := lo.KeyBy(history.Models, func(m ModelSummary) string { return m.ModelName })
				assert.Equal(t, int64(124), summaries["history-model"].RequestCount)
				assert.Equal(t, 99.19, summaries["history-model"].SuccessRate)
				assert.Equal(t, int64(1), summaries["history-idle"].RequestCount)
				assert.Equal(t, 0.0, summaries["history-idle"].SuccessRate)
				assert.NotContains(t, summaries, "history-hidden")
				points := history.RecentSuccessSeries["history-model"]
				require.Len(t, points, 24)
				expected := make([]SuccessRatePoint, 0, 24)
				for i := 23; i > 0; i-- {
					expected = append(expected, SuccessRatePoint{Ts: hour - int64(i)*6*3600, SuccessRate: 100})
				}
				expected = append(expected, SuccessRatePoint{Ts: hour, SuccessRate: 99.01})
				assert.Equal(t, expected, points)
				assert.Equal(t, []SuccessRatePoint{{Ts: hour - 3*24*3600, SuccessRate: 0}}, history.RecentSuccessSeries["history-idle"])
				assert.Equal(t, []SuccessRatePoint{{Ts: hour, SuccessRate: 100}}, history.RecentSuccessSeries["history-hot"])
				assert.Empty(t, history.RecentSuccessSeries["history-hidden"])
				assert.Empty(t, history.RecentSuccessSeries["missing"])

				denied, err := QuerySummaryAll(24, []string{}, "history-model", "history-hidden")
				require.NoError(t, err)
				assert.Empty(t, denied.RecentSuccessSeries)
				flushCompletedBuckets()
				persisted, err := QuerySummaryAll(24, groups, "history-model", "history-hot")
				require.NoError(t, err)
				assert.Equal(t, points, persisted.RecentSuccessSeries["history-model"])
				assert.Equal(t, history.RecentSuccessSeries["history-hot"], persisted.RecentSuccessSeries["history-hot"])
			})

			t.Run("recent history stops at the 7 day boundary even with fewer than 24 samples", func(t *testing.T) {
				historyStart, _ := queryWindow(now, 7*24)
				for _, row := range []model.PerfMetric{
					{ModelName: "history-boundary", Group: "a", BucketTs: historyStart, RequestCount: 1, SuccessCount: 1},
					{ModelName: "history-boundary", Group: "a", BucketTs: historyStart - 3600, RequestCount: 1},
					{ModelName: "history-expired", Group: "a", BucketTs: historyStart - 3600, RequestCount: 1},
				} {
					require.NoError(t, model.UpsertPerfMetric(&row))
				}
				hotExpired := &atomicBucket{}
				hotExpired.add(Sample{Success: true})
				hotBuckets.Store(bucketKey{model: "history-hot-expired", group: "a", bucketTs: historyStart - 3600}, hotExpired)
				hotBoundary := &atomicBucket{}
				hotBoundary.add(Sample{Success: true})
				hotBuckets.Store(bucketKey{model: "history-hot-boundary", group: "a", bucketTs: historyStart}, hotBoundary)

				history, err := QuerySummaryAll(24, groups, "history-boundary", "history-expired", "history-hot-expired", "history-hot-boundary")
				require.NoError(t, err)
				assert.Equal(t, []SuccessRatePoint{{Ts: historyStart, SuccessRate: 100}}, history.RecentSuccessSeries["history-boundary"])
				assert.Equal(t, []SuccessRatePoint{{Ts: historyStart, SuccessRate: 100}}, history.RecentSuccessSeries["history-hot-boundary"])
				assert.Empty(t, history.RecentSuccessSeries["history-expired"])
				assert.Empty(t, history.RecentSuccessSeries["history-hot-expired"])
			})

			t.Run("channel windows read only that channel's rows", func(t *testing.T) {
				hotBuckets.Clear()
				// Two channels in the same model/group/bucket stay separate rows, and
				// their counters still sum into the unchanged model aggregate.
				for _, row := range []model.PerfMetric{
					{ModelName: "channel-scoped-model", Group: "a", ChannelId: 21, BucketTs: hour, RequestCount: 10, SuccessCount: 10},
					{ModelName: "channel-scoped-model", Group: "a", ChannelId: 22, BucketTs: hour, RequestCount: 10, SuccessCount: 5},
					{ModelName: "channel-scoped-model", Group: "a", ChannelId: 0, BucketTs: hour, RequestCount: 100, SuccessCount: 0},
				} {
					require.NoError(t, model.UpsertPerfMetric(&row))
				}

				channelRows, err := model.GetPerfMetricChannelBuckets(21, start, now.Unix())
				require.NoError(t, err)
				require.Len(t, channelRows, 1)
				assert.Equal(t, model.PerfMetricSummaryBucket{ModelName: "channel-scoped-model", BucketTs: hour, RequestCount: 10, SuccessCount: 10}, channelRows[0])

				channelWindows, err := ChannelModelWindows(22)
				require.NoError(t, err)
				assert.Equal(t, map[string]map[string]float64{
					"channel-scoped-model": {"24h": 50, "12h": 50, "6h": 50},
				}, channelWindows, "channel 22 reports its own rows, never channel 21's or the unattributed ones")

				unattributed, err := ChannelModelWindows(0)
				require.NoError(t, err)
				assert.Empty(t, unattributed, "rows without a channel never become channel status")

				// Flushing keeps the channel rows separate and the model aggregate sums them.
				flushCompletedBuckets()
				persisted, err := ChannelModelWindows(21)
				require.NoError(t, err)
				assert.Equal(t, map[string]map[string]float64{
					"channel-scoped-model": {"24h": 100, "12h": 100, "6h": 100},
				}, persisted)
			})
		})
	}
}
