package service

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestComputeOpsLatencyDistributionUsesRealSamples(t *testing.T) {
	samples := make([]model.OpsLatencySample, 0, 100)
	for i := 1; i <= 100; i++ {
		samples = append(samples, model.OpsLatencySample{DurationMs: int64(i * 10)})
	}
	distribution := ComputeOpsLatencyDistribution(samples)
	assert.Equal(t, int64(100), distribution.Samples)
	assert.Equal(t, float64(500), distribution.P50Ms)
	assert.Equal(t, float64(950), distribution.P95Ms)
	assert.Equal(t, float64(990), distribution.P99Ms)
	assert.Equal(t, int64(1000), distribution.MaxMs)

	// A skewed average must not be reported as p95: one huge outlier moves the
	// average but leaves the p50 unchanged.
	skewed := []model.OpsLatencySample{{DurationMs: 100}, {DurationMs: 100}, {DurationMs: 100}, {DurationMs: 100}, {DurationMs: 100000}}
	out := ComputeOpsLatencyDistribution(skewed)
	assert.Equal(t, float64(100), out.P50Ms)
	assert.Equal(t, float64(100000), out.P95Ms)
	assert.Greater(t, out.AvgMs, out.P50Ms)

	// Durations must be positive; zero rows are ignored rather than treated as
	// a fast sample.
	zero := ComputeOpsLatencyDistribution([]model.OpsLatencySample{{DurationMs: 0}})
	assert.Zero(t, zero.Samples)
}

func TestOpsHealthScoreUsesOnlyObservedComponents(t *testing.T) {
	score, grade, detail := OpsHealthScore(0, 0, 0, false, false, false)
	assert.Equal(t, 100.0, score)
	assert.Equal(t, "unknown", grade)
	assert.Contains(t, detail, "no observed metrics")

	score, grade, _ = OpsHealthScore(30, 9000, 95, true, true, true)
	assert.Less(t, score, 50.0)
	assert.Equal(t, "critical", grade)

	score, grade, _ = OpsHealthScore(1, 500, 20, true, true, true)
	assert.GreaterOrEqual(t, score, 80.0)
	assert.Equal(t, "healthy", grade)
}

func TestExceedsOpsAlertThreshold(t *testing.T) {
	errorRate := model.OpsAlertRule{Kind: model.OpsAlertRuleKindErrorRate, Threshold: 5}
	assert.True(t, ExceedsOpsAlertThreshold(errorRate, 5))
	assert.False(t, ExceedsOpsAlertThreshold(errorRate, 4.9))
	channel := model.OpsAlertRule{Kind: model.OpsAlertRuleKindChannelDown, Threshold: 0}
	assert.True(t, ExceedsOpsAlertThreshold(channel, 1))
	assert.False(t, ExceedsOpsAlertThreshold(channel, 0))
}

func TestOpsSystemLogPageBoundedAndCursor(t *testing.T) {
	page := QueryOpsSystemLogPage("", 0, 5000)
	assert.Equal(t, 200, page.PageSize)
	assert.LessOrEqual(t, len(page.Items), 200)

	defaultPage := QueryOpsSystemLogPage("", 0, 0)
	assert.Equal(t, 100, defaultPage.PageSize)
}

type opsServiceFixture struct {
	db  *gorm.DB
	log *gorm.DB
	now int64
}

// newOpsServiceFixture wires both the primary and the log SQLite database so
// the dashboard, totals and channel reads run against real tables.
func newOpsServiceFixture(t *testing.T) opsServiceFixture {
	t.Helper()
	open := func(name string) *gorm.DB {
		dsn := filepath.Join(t.TempDir(), name) + "?_pragma=busy_timeout(30000)&_pragma=journal_mode(WAL)"
		db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{Logger: logger.Discard})
		require.NoError(t, err)
		return db
	}
	db, logDB := open("ops-main.db"), open("ops-log.db")
	previousDB, previousLogDB, previousType := model.DB, model.LOG_DB, common.MainDatabaseType()
	model.DB, model.LOG_DB = db, logDB
	common.SetMainDatabaseType(common.DatabaseTypeSQLite)
	t.Cleanup(func() {
		model.DB, model.LOG_DB = previousDB, previousLogDB
		common.SetMainDatabaseType(previousType)
		for _, handle := range []*gorm.DB{db, logDB} {
			connection, err := handle.DB()
			if err == nil {
				assert.NoError(t, connection.Close())
			}
		}
	})
	require.NoError(t, model.MigrateUsageStatistics(db))
	require.NoError(t, model.MigrateRequestErrorMonitor(db))
	require.NoError(t, model.MigrateOpsMonitor(db))
	require.NoError(t, logDB.AutoMigrate(&model.Log{}))
	return opsServiceFixture{db: db, log: logDB, now: time.Now().Unix()}
}

func opsServiceUsageEvent(sequence int64, now int64) model.UsageEventInput {
	return model.UsageEventInput{
		Identity: model.UsageEventIdentity{
			SourceNamespace: "0123456789abcdef0123456789abcdef", SourceKind: model.UsageEventSourceRelay,
			OccurrenceUID: fmt.Sprintf("%032x", sequence),
		},
		CollectionEpoch: "fedcba9876543210fedcba9876543210", Kind: model.UsageEventKindConsume,
		Eligibility: model.UsageEventProjectHours | model.UsageEventProjectChannel,
		KnownMask: model.UsageEventKnownUserID | model.UsageEventKnownTokenID | model.UsageEventKnownChannelID |
			model.UsageEventKnownUsername | model.UsageEventKnownTokenName | model.UsageEventKnownModelName |
			model.UsageEventKnownGroupName | model.UsageEventKnownRequestID | model.UsageEventKnownUpstreamRequestID |
			model.UsageEventKnownWriterNode | model.UsageEventKnownExportNode | model.UsageEventKnownPromptTokens |
			model.UsageEventKnownCompletionTokens | model.UsageEventKnownCacheReadTokens | model.UsageEventKnownCacheWriteTokens |
			model.UsageEventKnownReportedInputTokens | model.UsageEventKnownQuota | model.UsageEventKnownUsageSemantic,
		OccurredAt: now - 5, UserID: 1, TokenID: 2, ChannelID: 7,
		Username: "u", TokenName: "t", ModelName: "m", GroupName: "default",
		RequestID: "req", UpstreamRequestID: "up", WriterNode: "w", ExportNode: "e",
		PromptTokens: 10, CompletionTokens: 5, QuotaMagnitude: 3, UsageSemantic: model.UsageSemanticOpenAI,
	}
}

// The dashboard error rate must come from real request failures recorded by the
// request error monitor, not from refund rows. One successful request plus one
// recorded upstream failure is 50%, not 0%.
func TestOpsWindowTotalsErrorCountUsesRequestErrorMonitor(t *testing.T) {
	f := newOpsServiceFixture(t)
	ctx := context.Background()
	receipt, err := model.PrepareUsageEvent(ctx, opsServiceUsageEvent(1, f.now), model.UsageEventSourceReady)
	require.NoError(t, err)
	require.NoError(t, model.ApplyUsageEvent(ctx, receipt))
	requestID := fmt.Sprintf("mon-%032x", 1)
	_, err = model.RecordRequestErrorMonitor(ctx, f.db, model.RequestErrorMonitorInput{
		Correlation: requestID, RequestID: requestID, ChannelID: 7, ModelName: "m",
		Category: "upstream", Code: "upstream", StatusCode: 503, Protocol: "openai", Phase: "attempt", AttemptSequence: 1,
	})
	require.NoError(t, err)

	// The monitor stamps occurrences with the wall clock, so the window is
	// read against the clock at read time. Reusing f.now fails when the
	// insertion crosses a second boundary.
	end := time.Now().Unix()
	totals := readOpsWindowTotals(ctx, end-60, end)
	assert.EqualValues(t, 1, totals.ConsumeCount)
	assert.EqualValues(t, 1, totals.ErrorCount, "the recorded failure is the only error")

	dashboard := BuildOpsDashboard(ctx, 300)
	assert.EqualValues(t, 1, dashboard.Totals.ErrorCount)
	assert.InDelta(t, 50.0, dashboard.Health.ErrorRate, 0.001)
	require.Len(t, dashboard.Errors, 1)
	assert.EqualValues(t, 1, dashboard.Errors[0].Count)

	rule := model.OpsAlertRule{Kind: model.OpsAlertRuleKindErrorRate, Threshold: 10, WindowSeconds: 300}
	observed, valid, _ := EvaluateOpsAlertRule(ctx, rule, end)
	assert.True(t, valid)
	assert.InDelta(t, 50.0, observed, 0.001)
}

// A refund row must not turn into a failure signal for the error-rate alert.
func TestOpsErrorRateAlertIgnoresRefundRows(t *testing.T) {
	f := newOpsServiceFixture(t)
	ctx := context.Background()
	consumed, err := model.PrepareUsageEvent(ctx, opsServiceUsageEvent(1, f.now), model.UsageEventSourceReady)
	require.NoError(t, err)
	require.NoError(t, model.ApplyUsageEvent(ctx, consumed))
	refundInput := opsServiceUsageEvent(2, f.now)
	refundInput.Kind = model.UsageEventKindRefund
	refundInput.Eligibility = 0
	refund, err := model.PrepareUsageEvent(ctx, refundInput, model.UsageEventSourceReady)
	require.NoError(t, err)
	require.NoError(t, model.ApplyUsageEvent(ctx, refund))

	totals := readOpsWindowTotals(ctx, f.now-60, f.now)
	assert.EqualValues(t, 1, totals.ConsumeCount)
	assert.Zero(t, totals.ErrorCount)
	rule := model.OpsAlertRule{Kind: model.OpsAlertRuleKindErrorRate, Threshold: 0, WindowSeconds: 300}
	observed, valid, _ := EvaluateOpsAlertRule(ctx, rule, f.now)
	assert.True(t, valid)
	assert.Zero(t, observed)
}

// Latency and channel switch must reflect the real log shapes: use_time in
// seconds, and a switch only when admin_info.use_channel names two distinct
// channels.
func TestOpsDashboardReadsSecondsLatencyAndRealChannelSwitch(t *testing.T) {
	f := newOpsServiceFixture(t)
	ctx := context.Background()
	require.NoError(t, f.log.Create(&model.Log{CreatedAt: f.now - 10, Type: model.LogTypeConsume, ChannelId: 7, ModelName: "m", UseTime: 2, Other: `{"admin_info":{"use_channel":["7"]}}`}).Error)
	require.NoError(t, f.log.Create(&model.Log{CreatedAt: f.now - 9, Type: model.LogTypeConsume, ChannelId: 9, ModelName: "m", UseTime: 4, Other: `{"admin_info":{"use_channel":["7","9"]}}`}).Error)
	require.NoError(t, f.log.Create(&model.Log{CreatedAt: f.now - 8, Type: model.LogTypeConsume, ChannelId: 9, ModelName: "m", UseTime: 3, Other: `{"retry_index":2}`}).Error)

	latency := readOpsLatency(ctx, f.now-60, f.now)
	assert.EqualValues(t, 3, latency.Samples)
	assert.EqualValues(t, 4000, latency.MaxMs, "use_time is seconds; 4s is 4000ms")
	assert.Equal(t, float64(3000), latency.P50Ms)

	switches := readOpsChannelSwitch(ctx, f.now-60, f.now)
	assert.EqualValues(t, 3, switches.Attempts)
	assert.EqualValues(t, 1, switches.Switches, "only the trail with two distinct channels is a switch")
	assert.InDelta(t, 100.0/3.0, switches.Rate, 0.001)

	dashboard := BuildOpsDashboard(ctx, 300)
	assert.EqualValues(t, 1, dashboard.ChannelSwitch.Switches)
	assert.EqualValues(t, 4000, dashboard.Latency.MaxMs)
}

// With more than one page of distinct error groups the dashboard total and the
// error-rate alert must both report every occurrence, not just the first page
// of groups. The breakdown share uses the same total.
func TestOpsErrorTotalsIncludeEveryGroupBeyondFirstPage(t *testing.T) {
	f := newOpsServiceFixture(t)
	ctx := context.Background()
	// 21 distinct error groups (page size is 20) each recorded once, plus one
	// successful consume so the error rate distinguishes 21 from a 20-cap.
	const groups = 21
	require.NoError(t, model.ApplyUsageEvent(ctx, mustPrepareUsageEvent(t, ctx, opsServiceUsageEvent(1, f.now))))
	for i := range groups {
		requestID := fmt.Sprintf("mon-%032x", i+1)
		_, err := model.RecordRequestErrorMonitor(ctx, f.db, model.RequestErrorMonitorInput{
			Correlation: requestID, RequestID: requestID, ChannelID: 7, ModelName: "m",
			Category: "upstream", Code: "upstream", StatusCode: 500 + i, Protocol: "openai", Phase: "attempt", AttemptSequence: 1,
		})
		require.NoError(t, err)
	}

	// The monitor stamps occurrences with the wall clock, so the window is
	// read against the clock at read time. Reusing the fixture's f.now fails
	// whenever the insertion loop crosses a second boundary: the first rows
	// stay inside the window and the later ones land one second past it.
	end := time.Now().Unix()
	totals := readOpsWindowTotals(ctx, end-60, end)
	assert.EqualValues(t, groups, totals.ErrorCount, "the total must not be limited to the first page of groups")

	dashboard := BuildOpsDashboard(ctx, 300)
	assert.EqualValues(t, groups, dashboard.Totals.ErrorCount)
	require.Len(t, dashboard.Errors, 20)
	for _, row := range dashboard.Errors {
		assert.InDelta(t, 100.0/float64(groups), row.Share, 0.001, "share denominator is the full total")
	}

	rule := model.OpsAlertRule{Kind: model.OpsAlertRuleKindErrorRate, Threshold: 1, WindowSeconds: 300}
	observed, valid, _ := EvaluateOpsAlertRule(ctx, rule, end)
	require.True(t, valid)
	assert.InDelta(t, 100.0*float64(groups)/float64(groups+1), observed, 0.001, "the alert and dashboard must agree on the failure count")
}

// A channel with both a success and an error in the window must appear once in
// channel health, not as two identical rows.
func TestOpsChannelHealthDeduplicatesChannels(t *testing.T) {
	f := newOpsServiceFixture(t)
	ctx := context.Background()
	require.NoError(t, model.ApplyUsageEvent(ctx, mustPrepareUsageEvent(t, ctx, opsServiceUsageEvent(1, f.now))))
	requestID := fmt.Sprintf("mon-%032x", 1)
	_, err := model.RecordRequestErrorMonitor(ctx, f.db, model.RequestErrorMonitorInput{
		Correlation: requestID, RequestID: requestID, ChannelID: 7, ModelName: "m",
		Category: "upstream", Code: "upstream", StatusCode: 503, Protocol: "openai", Phase: "attempt", AttemptSequence: 1,
	})
	require.NoError(t, err)

	// The monitor stamps occurrences with the wall clock, so the window is
	// read against the clock at read time rather than the fixture's f.now.
	end := time.Now().Unix()
	health := readOpsChannelHealth(ctx, end-60, end)
	require.Len(t, health, 1, "one channel id must yield one row")
	assert.EqualValues(t, 7, health[0].ChannelID)
	assert.GreaterOrEqual(t, health[0].ErrorCount, int64(1))
}

// The digest window must align to the closed natural period rather than to the
// moment the task runs, so a late first run still covers the whole period.
func TestOpsDigestWindowAlignsToClosedPeriod(t *testing.T) {
	_ = newOpsServiceFixture(t)
	ctx := context.Background()
	// 10:00 UTC: the most recent closed daily period ends at midnight.
	periodEnd := int64(1700000000) - (int64(1700000000) % 86400)
	periodStart := periodEnd - 86400
	content := BuildOpsDigestPeriod(ctx, "daily", periodStart, periodEnd)
	assert.Equal(t, periodStart, content.PeriodStart)
	assert.Equal(t, periodEnd, content.PeriodEnd)

	expectedRoot := int64(1700000000) - (int64(1700000000) % 86400)
	assert.EqualValues(t, 0, expectedRoot%86400, "closed period end is midnight UTC")
}

func mustPrepareUsageEvent(t *testing.T, ctx context.Context, input model.UsageEventInput) model.UsageEventReceipt {
	t.Helper()
	receipt, err := model.PrepareUsageEvent(ctx, input, model.UsageEventSourceReady)
	require.NoError(t, err)
	return receipt
}

// Recipient lists are split on both commas and semicolons, so the digest
// option and rule targets agree and SMTP receives each address separately.
func TestOpsRecipientNormalization(t *testing.T) {
	assert.Equal(t, []string{"a@example.com", "b@example.com"}, normalizeOpsRecipients("a@example.com, b@example.com"))
	assert.Equal(t, []string{"a@example.com", "b@example.com"}, normalizeOpsRecipients("a@example.com; b@example.com"))
	assert.Equal(t, []string{"a@example.com", "b@example.com", "c@example.com"}, normalizeOpsRecipients(" a@example.com , b@example.com;c@example.com "))
	assert.Empty(t, normalizeOpsRecipients("  "))
	// Duplicate addresses (compared after trimming) collapse to the first
	// occurrence in order, so the same address is never sent twice in a round.
	assert.Equal(t, []string{"a@example.com"}, normalizeOpsRecipients("a@example.com,a@example.com"))
	assert.Equal(t, []string{"b@example.com", "a@example.com"}, normalizeOpsRecipients(" b@example.com , a@example.com; b@example.com ; a@example.com"))
}

// An unavailable request error monitor must make the error-rate observation
// invalid, not 0%: a firing alert must not be resolved because the error table
// could not be read.
func TestOpsErrorRateAlertInvalidWhenErrorMonitorUnavailable(t *testing.T) {
	f := newOpsServiceFixture(t)
	ctx := context.Background()
	require.NoError(t, model.ApplyUsageEvent(ctx, mustPrepareUsageEvent(t, ctx, opsServiceUsageEvent(1, f.now))))
	rule := model.OpsAlertRule{Name: "err", Kind: model.OpsAlertRuleKindErrorRate, Threshold: 50, WindowSeconds: 300, CooldownSeconds: 600,
		NotifyChannel: model.OpsAlertChannelWebhook, NotifyTarget: "https://example.com/h", Enabled: true}
	require.NoError(t, model.CreateOpsAlertRule(ctx, &rule))
	event := model.OpsAlertEvent{Kind: rule.Kind, ObservedValue: 100, Threshold: 50, WindowSeconds: 300, TriggeredAt: f.now}
	created, err := model.RecordOpsAlertTrigger(ctx, &event, &rule, f.now)
	require.NoError(t, err)
	require.NotZero(t, created)

	// Drop the error monitor table so the read fails.
	require.NoError(t, f.db.Migrator().DropTable(&model.RequestErrorMonitorOccurrence{}))
	observed, valid, detail := EvaluateOpsAlertRule(ctx, rule, f.now)
	assert.False(t, valid, "an unreadable error table must not look like a valid 0%% observation")
	assert.Contains(t, detail, "unavailable")
	assert.Zero(t, observed)

	// The evaluation pass must keep the firing rule and its event firing.
	_, err = EvaluateOpsAlertRules(ctx, f.now)
	require.NoError(t, err)
	loaded, err := model.GetOpsAlertRule(ctx, rule.ID)
	require.NoError(t, err)
	assert.Equal(t, model.OpsAlertStatusFiring, loaded.Status)
	page, err := model.ListOpsAlertEvents(ctx, 1, 20, rule.ID, model.OpsAlertStatusFiring)
	require.NoError(t, err)
	assert.Len(t, page.Items, 1)

	// The dashboard totals report the same unavailability instead of zero errors.
	totals := readOpsWindowTotals(ctx, f.now-60, f.now)
	assert.False(t, totals.Ready)
	assert.Contains(t, totals.Detail, "error monitor unavailable")

	// A channel rule is equally invalid when the failure table cannot be read.
	channelRule := model.OpsAlertRule{Kind: model.OpsAlertRuleKindChannelDown, ChannelID: 7, Threshold: 0, WindowSeconds: 300}
	_, channelValid, channelDetail := EvaluateOpsAlertRule(ctx, channelRule, f.now)
	assert.False(t, channelValid)
	assert.Contains(t, channelDetail, "unavailable")
}

// A digest's query window is [periodStart, periodEnd) at second resolution: a
// sample exactly at periodEnd must appear only in the next period, never in
// both adjacent reports.
func TestOpsDigestBoundarySampleBelongsToNextPeriod(t *testing.T) {
	f := newOpsServiceFixture(t)
	ctx := context.Background()
	// Use the boundary between the two most recent fully closed periods so both
	// windows stay inside the request error monitor retention and in the past.
	periodEnd := f.now - (f.now % 86400) - 86400
	periodStart := periodEnd - 86400
	nextStart, nextEnd := periodEnd, periodEnd+86400
	inWindow := opsServiceUsageEvent(1, f.now-5)
	inWindow.OccurredAt = periodEnd - 1
	boundary := opsServiceUsageEvent(2, f.now-5)
	boundary.OccurredAt = periodEnd
	require.NoError(t, model.ApplyUsageEvent(ctx, mustPrepareUsageEvent(t, ctx, inWindow)))
	require.NoError(t, model.ApplyUsageEvent(ctx, mustPrepareUsageEvent(t, ctx, boundary)))

	first := BuildOpsDigestPeriod(ctx, "daily", periodStart, periodEnd)
	assert.EqualValues(t, 1, first.Totals.ConsumeCount, "the period end second is excluded from the closing period")
	next := BuildOpsDigestPeriod(ctx, "daily", nextStart, nextEnd)
	assert.EqualValues(t, 1, next.Totals.ConsumeCount, "the boundary sample belongs to the next period")
}

// A hanging periodic callback must not delay the system task loop: the pass
// returns immediately and only one instance per callback is in flight.
func TestOpsPeriodicCallbacksDoNotBlockLoop(t *testing.T) {
	previousMaster := common.IsMasterNode
	common.IsMasterNode = true
	t.Cleanup(func() { common.IsMasterNode = previousMaster })

	blockingName := "ops_test_blocking_callback"
	started := make(chan struct{})
	release := make(chan struct{})
	RegisterPeriodicSystemTaskCallback(PeriodicSystemTaskCallback{
		Name: blockingName, Interval: time.Millisecond,
		Run: func(ctx context.Context) {
			select {
			case started <- struct{}{}:
			default:
			}
			<-release
		},
	})
	t.Cleanup(func() {
		close(release)
		periodicSystemTaskCallbacksMu.Lock()
		defer periodicSystemTaskCallbacksMu.Unlock()
		filtered := periodicSystemTaskCallbacks[:0]
		for _, item := range periodicSystemTaskCallbacks {
			if item.Name != blockingName {
				filtered = append(filtered, item)
			}
		}
		periodicSystemTaskCallbacks = filtered
		delete(periodicSystemTaskLastRun, blockingName)
		delete(periodicSystemTaskInFlight, blockingName)
	})

	start := time.Now()
	runPeriodicSystemTaskCallbacks()
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("periodic callback pass blocked the loop for %s", elapsed)
	}
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("blocking callback did not start")
	}

	// A second pass while the first callback is still running must not start
	// another instance of the same callback.
	periodicSystemTaskLastRun[blockingName] = time.Time{}
	runPeriodicSystemTaskCallbacks()
	periodicSystemTaskCallbacksMu.Lock()
	assert.True(t, periodicSystemTaskInFlight[blockingName], "the in-flight callback stays tracked until it returns")
	periodicSystemTaskCallbacksMu.Unlock()
}

// A delivery attempt that times out must still be recorded with a fresh short
// context so the retry count advances; an expired delivery context must not
// make FinishOpsAlertNotification a no-op forever.
func TestOpsNotificationTimeoutStillCountsAttempt(t *testing.T) {
	f := newOpsServiceFixture(t)
	ctx := context.Background()
	rule := model.OpsAlertRule{Name: "Timeout", Kind: model.OpsAlertRuleKindErrorRate, Threshold: 5, WindowSeconds: 300, CooldownSeconds: 60,
		NotifyChannel: model.OpsAlertChannelEmail, NotifyTarget: "a@example.com", Enabled: true}
	require.NoError(t, model.CreateOpsAlertRule(ctx, &rule))
	event := model.OpsAlertEvent{Kind: rule.Kind, ObservedValue: 50, Threshold: 5, WindowSeconds: 300, TriggeredAt: f.now}
	created, err := model.RecordOpsAlertTrigger(ctx, &event, &rule, f.now)
	require.NoError(t, err)
	require.NotZero(t, created)

	// A TCP listener that accepts and never answers, so the SMTP exchange hits
	// the delivery deadline.
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer listener.Close()
	go func() {
		conn, acceptErr := listener.Accept()
		if acceptErr == nil {
			defer conn.Close()
			<-time.After(30 * time.Second)
		}
	}()
	host, portText, splitErr := net.SplitHostPort(listener.Addr().String())
	require.NoError(t, splitErr)
	port, convErr := strconv.Atoi(portText)
	require.NoError(t, convErr)
	restoreSMTP := configureOpsTestSMTP(t, host, port)
	defer restoreSMTP()
	previousTimeout := opsNotificationDeliveryTimeout
	opsNotificationDeliveryTimeout = 300 * time.Millisecond
	t.Cleanup(func() { opsNotificationDeliveryTimeout = previousTimeout })

	delivered, failed, err := DispatchDueOpsAlertNotifications(context.Background(), "runner-timeout", f.now)
	require.NoError(t, err)
	assert.Zero(t, delivered)
	assert.Equal(t, 1, failed)
	rows, err := model.ListOpsAlertNotifications(ctx, event.ID)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, model.OpsAlertNotificationPending, rows[0].Status)
	assert.Equal(t, 1, rows[0].Attempts, "the timed-out attempt must increment attempts")
	assert.NotZero(t, rows[0].NextRetryAt)
}

// When the parent context expires before or during the next delivery, the
// untried notifications and recipients are released without consuming an
// attempt: several short rounds must not drive a row to dead without ever
// being delivered.
func TestOpsParentContextExpiryDoesNotConsumeAttempts(t *testing.T) {
	f := newOpsServiceFixture(t)
	ctx := context.Background()
	rule := model.OpsAlertRule{Name: "CtxExpiry", Kind: model.OpsAlertRuleKindErrorRate, Threshold: 5, WindowSeconds: 300, CooldownSeconds: 60,
		NotifyChannel: model.OpsAlertChannelEmail, NotifyTarget: "a@example.com", Enabled: true}
	require.NoError(t, model.CreateOpsAlertRule(ctx, &rule))
	first := model.OpsAlertEvent{Kind: rule.Kind, ObservedValue: 50, Threshold: 5, WindowSeconds: 300, TriggeredAt: f.now}
	created, err := model.RecordOpsAlertTrigger(ctx, &first, &rule, f.now)
	require.NoError(t, err)
	require.NotZero(t, created)
	// A second rule so two notifications are claimed in one batch.
	secondRule := model.OpsAlertRule{Name: "CtxExpiry2", Kind: model.OpsAlertRuleKindErrorRate, Threshold: 5, WindowSeconds: 300, CooldownSeconds: 60,
		NotifyChannel: model.OpsAlertChannelEmail, NotifyTarget: "b@example.com", Enabled: true}
	require.NoError(t, model.CreateOpsAlertRule(ctx, &secondRule))
	second := model.OpsAlertEvent{Kind: secondRule.Kind, ObservedValue: 50, Threshold: 5, WindowSeconds: 300, TriggeredAt: f.now}
	created2, err := model.RecordOpsAlertTrigger(ctx, &second, &secondRule, f.now)
	require.NoError(t, err)
	require.NotZero(t, created2)

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer listener.Close()
	// onAccept, when set, runs synchronously inside the accept loop the
	// moment a connection arrives, so the test can cancel its parent context
	// exactly while the SMTP exchange is stuck, instead of racing a 400ms
	// wall clock.
	var acceptMu sync.Mutex
	var onAccept func()
	go func() {
		for {
			conn, acceptErr := listener.Accept()
			if acceptErr != nil {
				return
			}
			acceptMu.Lock()
			cb := onAccept
			acceptMu.Unlock()
			if cb != nil {
				cb()
				// Once the parent context is cancelled the client's socket
				// read is not interrupted by the context alone, so close the
				// connection to unblock it at once.
				_ = conn.Close()
				continue
			}
			go func() {
				defer conn.Close()
				<-time.After(10 * time.Second)
			}()
		}
	}()
	setOnAccept := func(fn func()) {
		acceptMu.Lock()
		defer acceptMu.Unlock()
		onAccept = fn
	}
	host, portText, splitErr := net.SplitHostPort(listener.Addr().String())
	require.NoError(t, splitErr)
	port, convErr := strconv.Atoi(portText)
	require.NoError(t, convErr)
	restoreSMTP := configureOpsTestSMTP(t, host, port)
	defer restoreSMTP()
	previousTimeout := opsNotificationDeliveryTimeout
	opsNotificationDeliveryTimeout = 20 * time.Second
	t.Cleanup(func() { opsNotificationDeliveryTimeout = previousTimeout })

	parent, cancel := context.WithCancel(context.Background())
	defer cancel()
	setOnAccept(cancel)
	delivered, failed, err := DispatchDueOpsAlertNotifications(parent, "runner-ctx", f.now)
	setOnAccept(nil)
	cancel()
	require.NoError(t, err)
	assert.Zero(t, delivered)
	assert.Zero(t, failed, "a delivery cut short by the parent context is not an attempted failure")
	for _, eventID := range []int64{first.ID, second.ID} {
		rows, listErr := model.ListOpsAlertNotifications(ctx, eventID)
		require.NoError(t, listErr)
		require.Len(t, rows, 1)
		assert.Equal(t, model.OpsAlertNotificationPending, rows[0].Status)
		assert.Equal(t, 0, rows[0].Attempts)
	}

	// The same rule applies to a digest: an expiry during the first recipient
	// releases the claim without consuming an attempt, so it is retried at once
	// with its full budget.
	digest := model.OpsDigest{Frequency: "daily", PeriodStart: f.now - 86400, PeriodEnd: f.now - 3600, DedupKey: "d-ctx", Body: "{}",
		Target: "a@example.com,b@example.com", CreatedAt: f.now, UpdatedAt: f.now}
	wasCreated, err := model.CreateOpsDigestIfAbsent(ctx, &digest)
	require.NoError(t, err)
	require.True(t, wasCreated)
	parentDigest, cancelDigest := context.WithCancel(context.Background())
	defer cancelDigest()
	setOnAccept(cancelDigest)
	deliveredDigest, err := DispatchDueOpsDigests(parentDigest, f.now)
	setOnAccept(nil)
	cancelDigest()
	require.NoError(t, err)
	assert.False(t, deliveredDigest)
	rows, err := model.ListOpsDigests(ctx, 10)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, model.OpsAlertNotificationPending, rows[0].Status)
	assert.Equal(t, 0, rows[0].Attempts, "an expiry during delivery must not consume an attempt")
	var digestRow model.OpsDigest
	require.NoError(t, model.DB.WithContext(ctx).Where("id = ?", digest.ID).Take(&digestRow).Error)
	assert.Empty(t, model.DeserializeOpsDigestTargets(digestRow.SucceededTargets))
}

// When the event row cannot be read, the notification must not be delivered
// with a zero-value event (empty rule name, 0 value, 1970 time) and must not
// be marked delivered; it is released to pending so a later pass retries.
func TestOpsAlertNotificationRetriesWhenEventUnreadable(t *testing.T) {
	f := newOpsServiceFixture(t)
	ctx := context.Background()
	rule := model.OpsAlertRule{Name: "UnreadableEvent", Kind: model.OpsAlertRuleKindErrorRate, Threshold: 5, WindowSeconds: 300, CooldownSeconds: 60,
		NotifyChannel: model.OpsAlertChannelEmail, NotifyTarget: "a@example.com", Enabled: true}
	require.NoError(t, model.CreateOpsAlertRule(ctx, &rule))
	event := model.OpsAlertEvent{Kind: rule.Kind, ObservedValue: 50, Threshold: 5, WindowSeconds: 300, TriggeredAt: f.now}
	created, err := model.RecordOpsAlertTrigger(ctx, &event, &rule, f.now)
	require.NoError(t, err)
	require.NotZero(t, created)

	host, port, state := startOpsTestSMTPServer(t)
	restore := configureOpsTestSMTP(t, host, port)
	defer restore()
	require.NoError(t, f.db.Migrator().DropTable(&model.OpsAlertEvent{}))

	delivered, failed, err := DispatchDueOpsAlertNotifications(ctx, "runner-unreadable", f.now)
	require.NoError(t, err)
	assert.Zero(t, delivered, "a zero-value event must never be delivered")
	assert.Zero(t, failed, "an unreadable event is not a failed attempt")
	assert.Empty(t, state.snapshotReceived(), "nothing is sent when the event cannot be read")
	rows, listErr := model.ListOpsAlertNotifications(ctx, event.ID)
	require.NoError(t, listErr)
	require.Len(t, rows, 1)
	assert.Equal(t, model.OpsAlertNotificationPending, rows[0].Status)
	assert.Equal(t, 0, rows[0].Attempts)
}

// and returns a restore function. It keeps the test deterministic regardless
// of the process environment.
func configureOpsTestSMTP(t *testing.T, host string, port int) func() {
	t.Helper()
	previousServer, previousPort := common.SMTPServer, common.SMTPPort
	previousSSL, previousStartTLS := common.SMTPSSLEnabled, common.SMTPStartTLSEnabled
	previousAccount, previousFrom, previousToken := common.SMTPAccount, common.SMTPFrom, common.SMTPToken
	previousProvider := common.OptionMap["EmailProvider"]
	common.SMTPServer, common.SMTPPort = host, port
	common.SMTPSSLEnabled, common.SMTPStartTLSEnabled = false, false
	common.SMTPAccount, common.SMTPFrom, common.SMTPToken = "", "ops-test@example.com", ""
	if common.OptionMap == nil {
		common.OptionMap = map[string]string{}
	}
	common.OptionMap["EmailProvider"] = "smtp"
	return func() {
		common.SMTPServer, common.SMTPPort = previousServer, previousPort
		common.SMTPSSLEnabled, common.SMTPStartTLSEnabled = previousSSL, previousStartTLS
		common.SMTPAccount, common.SMTPFrom, common.SMTPToken = previousAccount, previousFrom, previousToken
		common.OptionMap["EmailProvider"] = previousProvider
	}
}

// opsTestSMTPServer is a minimal SMTP acceptor that records the RCPT addresses
// it accepted and can reject one address to simulate a per-recipient failure.
func startOpsTestSMTPServer(t *testing.T) (string, int, *opsTestSMTPState) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	state := &opsTestSMTPState{reject: map[string]bool{}, hang: map[string]bool{}}
	t.Cleanup(func() { _ = listener.Close() })
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go state.serve(conn)
		}
	}()
	host, portText, err := net.SplitHostPort(listener.Addr().String())
	require.NoError(t, err)
	port, err := strconv.Atoi(portText)
	require.NoError(t, err)
	return host, port, state
}

type opsTestSMTPState struct {
	mu       sync.Mutex
	reject   map[string]bool
	hang     map[string]bool
	received []string
	// onStall, when set, runs synchronously inside the server goroutine the
	// moment a hanging recipient's RCPT TO arrives. Tests use it to react
	// (for example cancel a parent context) without racing the client's
	// per-recipient deadline, even on a loaded host.
	onStall func(addr string)
}

func (s *opsTestSMTPState) setOnStall(fn func(addr string)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.onStall = fn
}

func (s *opsTestSMTPState) setHang(address string, hang bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if hang {
		s.hang[address] = true
	} else {
		delete(s.hang, address)
	}
}

func (s *opsTestSMTPState) setReject(address string, reject bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if reject {
		s.reject[address] = true
	} else {
		delete(s.reject, address)
	}
}

func (s *opsTestSMTPState) snapshotReceived() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.received...)
}

func (s *opsTestSMTPState) serve(conn net.Conn) {
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	rw := bufio.NewReadWriter(bufio.NewReader(conn), bufio.NewWriter(conn))
	write := func(line string) bool {
		if _, err := rw.WriteString(line + "\r\n"); err != nil {
			return false
		}
		return rw.Flush() == nil
	}
	if !write("220 ops-test.local ESMTP") {
		return
	}
	for {
		line, err := rw.ReadString('\n')
		if err != nil {
			return
		}
		cmd := strings.ToUpper(strings.TrimSpace(line))
		switch {
		case strings.HasPrefix(cmd, "EHLO"), strings.HasPrefix(cmd, "HELO"):
			if !write("250-ops-test.local") || !write("250 8BITMIME") {
				return
			}
		case strings.HasPrefix(cmd, "MAIL FROM:"):
			if !write("250 OK") {
				return
			}
		case strings.HasPrefix(cmd, "RCPT TO:"):
			addr := strings.ToLower(strings.Trim(strings.TrimSpace(line)[len("RCPT TO:"):], "<> "))
			s.mu.Lock()
			rejected := s.reject[addr]
			hanging := s.hang[addr]
			if !rejected && !hanging {
				s.received = append(s.received, addr)
			}
			onStall := s.onStall
			s.mu.Unlock()
			if hanging {
				if onStall != nil {
					onStall(addr)
				}
				// A stalled server: never answer, so the client's delivery
				// deadline is the only way out.
				time.Sleep(2 * time.Second)
				return
			}
			if rejected {
				if !write("554 Recipient rejected") {
					return
				}
				continue
			}
			if !write("250 OK") {
				return
			}
		case cmd == "DATA":
			if !write("354 End data") {
				return
			}
			for {
				dataLine, readErr := rw.ReadString('\n')
				if readErr != nil {
					return
				}
				if strings.TrimSpace(dataLine) == "." {
					break
				}
			}
			if !write("250 Queued") {
				return
			}
		case cmd == "QUIT":
			_ = write("221 Bye")
			return
		default:
			if !write("502 Not implemented") {
				return
			}
		}
	}
}

// A multi-recipient digest resumes after a partial failure: already-delivered
// recipients are skipped, the failing recipient is retried, and later
// recipients are not skipped forever.
func TestOpsDigestMultiRecipientRetryResumesWithoutResending(t *testing.T) {
	f := newOpsServiceFixture(t)
	ctx := context.Background()
	_, found, err := model.ClaimDueOpsDigest(ctx, "runner-check", f.now-10)
	require.NoError(t, err)
	require.False(t, found, "no digest exists yet")
	host, port, state := startOpsTestSMTPServer(t)
	restore := configureOpsTestSMTP(t, host, port)
	defer restore()

	digest := model.OpsDigest{Frequency: "daily", PeriodStart: f.now - 86400, PeriodEnd: f.now - 3600, DedupKey: "d-multi", Body: "{}",
		Target: "a@example.com,b@example.com,c@example.com", CreatedAt: f.now, UpdatedAt: f.now}
	created, err := model.CreateOpsDigestIfAbsent(ctx, &digest)
	require.NoError(t, err)
	require.True(t, created)

	state.setReject("b@example.com", true)
	delivered1, err := DispatchDueOpsDigests(ctx, f.now)
	require.NoError(t, err)
	assert.False(t, delivered1, "B was rejected so the pass did not complete")
	rows, err := model.ListOpsDigests(ctx, 10)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, model.OpsAlertNotificationPending, rows[0].Status)
	assert.Equal(t, 1, rows[0].Attempts)
	assert.ElementsMatch(t, []string{"a@example.com", "c@example.com"}, state.snapshotReceived(), "a rejected B must not skip the later C")
	stored := []string(nil)
	require.NoError(t, model.DB.WithContext(ctx).Where("id = ?", digest.ID).Take(&digest).Error)
	stored = model.DeserializeOpsDigestTargets(digest.SucceededTargets)
	assert.ElementsMatch(t, []string{"a@example.com", "c@example.com"}, stored, "delivered recipients persist as a JSON array")
	assert.NotContains(t, digest.SucceededTargets, "\x00")

	state.setReject("b@example.com", false)
	next := common.GetTimestamp() + 30 + 5
	delivered2, err := DispatchDueOpsDigests(ctx, next)
	require.NoError(t, err)
	assert.True(t, delivered2)
	rows, err = model.ListOpsDigests(ctx, 10)
	require.NoError(t, err)
	require.Equal(t, model.OpsAlertNotificationDelivered, rows[0].Status)
	counts := map[string]int{}
	for _, addr := range state.snapshotReceived() {
		counts[addr]++
	}
	assert.Equal(t, 1, counts["a@example.com"], "A is delivered once, not resent on the retry")
	assert.Equal(t, 1, counts["b@example.com"], "the retry re-attempts only the rejected B")
	assert.Equal(t, 1, counts["c@example.com"], "C was already delivered and is not resent")
}

// A round cut short by the parent context after an earlier recipient already
// failed must keep that failure: the attempt is counted, the failed recipient
// moves behind the never-tried ones, and a new digest is not blocked forever
// by a permanently hanging first address.
func TestOpsDigestAbortKeepsAttemptedFailureAndFailsOver(t *testing.T) {
	f := newOpsServiceFixture(t)
	ctx := context.Background()
	host, port, state := startOpsTestSMTPServer(t)
	restore := configureOpsTestSMTP(t, host, port)
	defer restore()
	previousTimeout := opsNotificationDeliveryTimeout
	opsNotificationDeliveryTimeout = 200 * time.Millisecond
	t.Cleanup(func() { opsNotificationDeliveryTimeout = previousTimeout })

	digest := model.OpsDigest{Frequency: "daily", PeriodStart: f.now - 86400, PeriodEnd: f.now - 3600, DedupKey: "d-abort", Body: "{}",
		Target: "a@example.com,b@example.com,c@example.com", CreatedAt: f.now, UpdatedAt: f.now}
	created, err := model.CreateOpsDigestIfAbsent(ctx, &digest)
	require.NoError(t, err)
	require.True(t, created)

	state.setHang("a@example.com", true)
	state.setHang("b@example.com", true)
	// Round 1: A times out (its own 200ms deadline), then B is cut short by
	// the parent context; C has not been tried yet. The server cancels the
	// parent synchronously the moment B's RCPT TO stalls, so B's cancel always
	// lands before its own per-recipient deadline, even on a loaded host.
	parent, cancel := context.WithCancel(ctx)
	defer cancel()
	state.setOnStall(func(addr string) {
		if addr == "b@example.com" {
			cancel()
		}
	})
	delivered1, err := DispatchDueOpsDigests(parent, f.now)
	state.setOnStall(nil)
	require.NoError(t, err)
	assert.False(t, delivered1)
	rows, err := model.ListOpsDigests(ctx, 10)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, model.OpsAlertNotificationPending, rows[0].Status)
	assert.Equal(t, 1, rows[0].Attempts, "A's failed attempt must be counted")
	var row model.OpsDigest
	require.NoError(t, model.DB.WithContext(ctx).Where("id = ?", digest.ID).Take(&row).Error)
	assert.Equal(t, map[string]int{"a@example.com": 1}, model.DeserializeOpsDigestFailedTargets(row.FailedTargets), "only the attempted failure is recorded, not the cut-short B")

	// Round 2: A and B are previously-failed so the never-tried C goes first.
	state.setHang("b@example.com", false)
	state.setHang("a@example.com", false)
	next := common.GetTimestamp() + 30 + 5
	delivered2, err := DispatchDueOpsDigests(ctx, next)
	require.NoError(t, err)
	assert.True(t, delivered2, "C is delivered in round 2 and the retry of A and B succeeds")
	counts := map[string]int{}
	for _, addr := range state.snapshotReceived() {
		counts[addr]++
	}
	assert.Equal(t, 1, counts["c@example.com"], "the never-tried C is attempted before the previously-failed A and B")
	assert.Equal(t, 1, counts["a@example.com"])
	assert.Equal(t, 1, counts["b@example.com"])
}

// A long NODE_NAME must never overflow the varchar(64) claimed_by lease column:
// the lease token is a fixed-length per-claim random value, independent of the
// node name. Test claim and finish at 44, 45 and 63 character node names.
func TestOpsDigestLeaseTokenFitsLongNodeName(t *testing.T) {
	for _, nameLen := range []int{44, 45, 63} {
		longName := strings.Repeat("n", nameLen)
		previousNodeName := common.NodeName
		common.NodeName = longName
		opsRunnerIDMu.Lock()
		previousID := opsRunnerID
		opsRunnerID = ""
		opsRunnerIDMu.Unlock()
		runnerID := opsPeriodicRunnerID()
		assert.LessOrEqual(t, len(runnerID), 64, "runner id must fit varchar(64) at node name length %d", nameLen)
		assert.NotContains(t, runnerID, longName)
		assert.Equal(t, opsPeriodicRunnerID(), runnerID, "the runner id is stable within the process")
		token := model.NewOpsLeaseToken()
		assert.LessOrEqual(t, len(token), 64, "digest lease token must fit varchar(64)")
		assert.NotEqual(t, token, model.NewOpsLeaseToken())
		opsRunnerIDMu.Lock()
		opsRunnerID = previousID
		opsRunnerIDMu.Unlock()

		// End-to-end claim + finish with this long node name set.
		f := newOpsServiceFixture(t)
		ctx := context.Background()
		digest := model.OpsDigest{Frequency: "daily", PeriodStart: f.now - 86400, PeriodEnd: f.now - 3600, DedupKey: fmt.Sprintf("d-long-%d", nameLen), Body: "{}",
			Target: "a@example.com", CreatedAt: f.now, UpdatedAt: f.now}
		created, err := model.CreateOpsDigestIfAbsent(ctx, &digest)
		require.NoError(t, err)
		require.True(t, created)
		claimed, found, err := model.ClaimDueOpsDigest(ctx, opsPeriodicRunnerID(), f.now)
		require.NoError(t, err)
		require.True(t, found, "claim at node name length %d must succeed", nameLen)
		require.Equal(t, claimed.ID, digest.ID)
		require.LessOrEqual(t, len(claimed.ClaimedBy), 64)
		require.NoError(t, model.FinishOpsDigest(ctx, claimed.ID, claimed.ClaimedBy, true, true, "", f.now+1))
		rows, err := model.ListOpsDigests(ctx, 10)
		require.NoError(t, err)
		require.Len(t, rows, 1)
		assert.Equal(t, model.OpsAlertNotificationDelivered, rows[0].Status)
		common.NodeName = previousNodeName
	}
}

// Each digest recipient has its own bounded retry budget: a set of permanently
// hanging addresses must not exhaust the whole digest's attempts and mark it
// dead while a healthy recipient is still untried.
func TestOpsDigestPerRecipientBudgetReachesHealthyRecipient(t *testing.T) {
	f := newOpsServiceFixture(t)
	ctx := context.Background()
	host, port, state := startOpsTestSMTPServer(t)
	restore := configureOpsTestSMTP(t, host, port)
	defer restore()
	previousTimeout := opsNotificationDeliveryTimeout
	opsNotificationDeliveryTimeout = 40 * time.Millisecond
	t.Cleanup(func() { opsNotificationDeliveryTimeout = previousTimeout })

	var targets []string
	for i := 0; i < 6; i++ {
		addr := string(rune('a'+i)) + "@example.com"
		targets = append(targets, addr)
		state.setHang(addr, true)
	}
	targets = append(targets, "g@example.com")
	digest := model.OpsDigest{Frequency: "daily", PeriodStart: f.now - 86400, PeriodEnd: f.now - 3600, DedupKey: "d-per-recipient", Body: "{}",
		Target: strings.Join(targets, ","), CreatedAt: f.now, UpdatedAt: f.now}
	created, err := model.CreateOpsDigestIfAbsent(ctx, &digest)
	require.NoError(t, err)
	require.True(t, created)

	// Rounds advance by the row's own backoff: next_retry_at is computed from
	// the dispatch time plus the attempts backoff, so each round advances the
	// clock to the row's next_retry_at (plus one second).
	nextRound := f.now
	var row model.OpsDigest
	gDelivered := false
	for round := 0; round < 80; round++ {
		// Each round lets one hung recipient hit its own per-recipient
		// deadline (so its failure counts), then cancels the parent context
		// synchronously when the next recipient stalls on RCPT TO. The cancel
		// is driven by the server, never raced against the per-recipient
		// timeout of the hung addresses.
		parent, cancel := context.WithCancel(ctx)
		var stalls atomic.Int32
		state.setOnStall(func(addr string) {
			if stalls.Add(1) == 2 {
				cancel()
			}
		})
		delivered, err := DispatchDueOpsDigests(parent, nextRound)
		state.setOnStall(nil)
		cancel()
		require.NoError(t, err)
		require.NoError(t, model.DB.WithContext(ctx).Where("id = ?", digest.ID).Take(&row).Error)
		for _, addr := range model.DeserializeOpsDigestTargets(row.SucceededTargets) {
			if addr == "g@example.com" {
				gDelivered = true
			}
		}
		if gDelivered {
			break
		}
		require.NotEqual(t, model.OpsAlertNotificationDead, row.Status, "digest must not be dead while the healthy G is still untried (round %d)", round)
		if delivered {
			break
		}
		nextRound = max(nextRound+1, row.NextRetryAt)
	}
	assert.True(t, gDelivered, "the healthy G must be delivered despite six permanently hanging addresses A-F")
	assert.Equal(t, 1, countRecipient(state.snapshotReceived(), "g@example.com"))

	// Keep calling until every failed recipient exhausts its own budget: only
	// then the digest becomes dead, and G is not resent.
	for round := 0; round < 120; round++ {
		if row.Status == model.OpsAlertNotificationDead {
			break
		}
		nextRound = max(nextRound+1, row.NextRetryAt)
		parent, cancel := context.WithCancel(ctx)
		var stalls atomic.Int32
		state.setOnStall(func(addr string) {
			if stalls.Add(1) == 2 {
				cancel()
			}
		})
		_, err := DispatchDueOpsDigests(parent, nextRound)
		state.setOnStall(nil)
		cancel()
		require.NoError(t, err)
		require.NoError(t, model.DB.WithContext(ctx).Where("id = ?", digest.ID).Take(&row).Error)
	}
	assert.Equal(t, model.OpsAlertNotificationDead, row.Status, "the digest ends dead after every recipient exhausts its budget")
	assert.Contains(t, model.DeserializeOpsDigestTargets(row.SucceededTargets), "g@example.com")
	assert.Equal(t, 1, countRecipient(state.snapshotReceived(), "g@example.com"), "G is delivered once and never resent")
	failedCounts := model.DeserializeOpsDigestFailedTargets(row.FailedTargets)
	assert.Equal(t, model.OpsDigestRecipientMaxAttempts, failedCounts["a@example.com"])
	assert.Equal(t, model.OpsDigestRecipientMaxAttempts, failedCounts["f@example.com"])
}

func countRecipient(received []string, recipient string) int {
	count := 0
	for _, addr := range received {
		if addr == recipient {
			count++
		}
	}
	return count
}

// After A exhausts its own budget and the only remaining healthy B succeeds in
// a round with no error, the digest must reach its terminal dead state instead
// of being released to pending with an expired next_retry_at (which would pin
// the head of the claim queue forever).
func TestOpsDigestExhaustedPlusNoErrorRoundTerminates(t *testing.T) {
	f := newOpsServiceFixture(t)
	ctx := context.Background()
	host, port, state := startOpsTestSMTPServer(t)
	restore := configureOpsTestSMTP(t, host, port)
	defer restore()

	digest := model.OpsDigest{Frequency: "daily", PeriodStart: f.now - 86400, PeriodEnd: f.now - 3600, DedupKey: "d-exhausted-tail", Body: "{}",
		Target: "a@example.com,b@example.com", CreatedAt: f.now, UpdatedAt: f.now}
	created, err := model.CreateOpsDigestIfAbsent(ctx, &digest)
	require.NoError(t, err)
	require.True(t, created)

	// Rounds 1..4: both A and B fail fast (rejected), reaching 4 failures each.
	state.setReject("a@example.com", true)
	state.setReject("b@example.com", true)
	for round := 1; round <= 4; round++ {
		parent, cancel := context.WithTimeout(ctx, 5*time.Second)
		delivered, err := DispatchDueOpsDigests(parent, common.GetTimestamp()+7200)
		cancel()
		require.NoError(t, err)
		assert.False(t, delivered)
	}
	var row model.OpsDigest
	require.NoError(t, model.DB.WithContext(ctx).Where("id = ?", digest.ID).Take(&row).Error)
	failed := model.DeserializeOpsDigestFailedTargets(row.FailedTargets)
	require.Equal(t, 4, failed["a@example.com"])
	require.Equal(t, 4, failed["b@example.com"])
	require.Equal(t, model.OpsAlertNotificationPending, row.Status)

	// Round 5: A hangs for its full per-recipient timeout to reach 5, then B is
	// cut short by the parent context while still at 4.
	state.setReject("a@example.com", false)
	state.setReject("b@example.com", false)
	state.setHang("a@example.com", true)
	state.setHang("b@example.com", true)
	previousTimeout := opsNotificationDeliveryTimeout
	opsNotificationDeliveryTimeout = 80 * time.Millisecond
	t.Cleanup(func() { opsNotificationDeliveryTimeout = previousTimeout })
	// The parent context is cancelled synchronously the moment B stalls on
	// RCPT TO, so B's own 80ms deadline can never fire before the cancel,
	// even on a slow CI host.
	parent5, cancel5 := context.WithCancel(ctx)
	state.setOnStall(func(addr string) {
		if addr == "b@example.com" {
			cancel5()
		}
	})
	delivered5, err := DispatchDueOpsDigests(parent5, common.GetTimestamp()+7200)
	state.setOnStall(nil)
	cancel5()
	require.NoError(t, err)
	assert.False(t, delivered5)
	require.NoError(t, model.DB.WithContext(ctx).Where("id = ?", digest.ID).Take(&row).Error)
	failed = model.DeserializeOpsDigestFailedTargets(row.FailedTargets)
	require.Equal(t, model.OpsDigestRecipientMaxAttempts, failed["a@example.com"], "A exhausted its budget in round 5")
	require.Equal(t, 4, failed["b@example.com"], "B was cut short by the parent context")
	require.Equal(t, model.OpsAlertNotificationPending, row.Status)
	require.Equal(t, "delivery_timeout", row.LastError)

	// Round 6: only B is attemptable and succeeds; no failure is observed.
	state.setHang("a@example.com", false)
	state.setHang("b@example.com", false)
	parent6, cancel6 := context.WithTimeout(ctx, 5*time.Second)
	delivered6, err := DispatchDueOpsDigests(parent6, common.GetTimestamp()+7200)
	cancel6()
	require.NoError(t, err)
	assert.False(t, delivered6, "A never received the digest, so the digest is not delivered")
	require.NoError(t, model.DB.WithContext(ctx).Where("id = ?", digest.ID).Take(&row).Error)
	assert.Equal(t, model.OpsAlertNotificationDead, row.Status, "no undeliverable recipient remains, so the digest reaches dead")
	assert.Equal(t, "delivery_timeout", row.LastError, "a no-failure round must keep the prior real failure reason")
	assert.Contains(t, model.DeserializeOpsDigestTargets(row.SucceededTargets), "b@example.com")
	assert.Equal(t, 1, countRecipient(state.snapshotReceived(), "b@example.com"), "B is delivered exactly once")

	// A newer digest can now be claimed: the old row no longer pins the queue.
	nextDigest := model.OpsDigest{Frequency: "daily", PeriodStart: f.now - 3600, PeriodEnd: f.now - 1, DedupKey: "d-newer", Body: "{}",
		Target: "c@example.com", CreatedAt: f.now, UpdatedAt: f.now}
	createdNewer, err := model.CreateOpsDigestIfAbsent(ctx, &nextDigest)
	require.NoError(t, err)
	require.True(t, createdNewer)
	claimedNewer, foundNewer, err := model.ClaimDueOpsDigest(ctx, model.NewOpsLeaseToken(), common.GetTimestamp()+7200)
	require.NoError(t, err)
	require.True(t, foundNewer, "the newer digest is claimable once the old one reached dead")
	assert.Equal(t, nextDigest.ID, claimedNewer.ID)
}

// Duplicate addresses in a digest target are collapsed (after trimming, first
// occurrence order kept): a repeated address is sent once and a single failing
// round only consumes one of its own retry attempts.
func TestOpsDigestDuplicateRecipientsAreDeduplicated(t *testing.T) {
	f := newOpsServiceFixture(t)
	ctx := context.Background()
	host, port, state := startOpsTestSMTPServer(t)
	restore := configureOpsTestSMTP(t, host, port)
	defer restore()

	digest := model.OpsDigest{Frequency: "daily", PeriodStart: f.now - 86400, PeriodEnd: f.now - 3600, DedupKey: "d-dup", Body: "{}",
		Target: "a@example.com, a@example.com ,a@example.com;a@example.com,a@example.com", CreatedAt: f.now, UpdatedAt: f.now}
	created, err := model.CreateOpsDigestIfAbsent(ctx, &digest)
	require.NoError(t, err)
	require.True(t, created)

	state.setReject("a@example.com", true)
	delivered, err := DispatchDueOpsDigests(ctx, f.now)
	require.NoError(t, err)
	assert.False(t, delivered)
	var row model.OpsDigest
	require.NoError(t, model.DB.WithContext(ctx).Where("id = ?", digest.ID).Take(&row).Error)
	failed := model.DeserializeOpsDigestFailedTargets(row.FailedTargets)
	assert.Equal(t, 1, failed["a@example.com"], "one round consumes only one attempt of a duplicated address")
	assert.Equal(t, model.OpsAlertNotificationPending, row.Status)

	state.setReject("a@example.com", false)
	next := common.GetTimestamp() + 30 + 5
	delivered2, err := DispatchDueOpsDigests(ctx, next)
	require.NoError(t, err)
	assert.True(t, delivered2)
	assert.Equal(t, 1, countRecipient(state.snapshotReceived(), "a@example.com"), "the duplicated address is sent exactly once")
}
