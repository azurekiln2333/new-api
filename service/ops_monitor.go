package service

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"net/http"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/operation_setting"
)

// Ops monitoring has two strictly separated halves:
//
//  1. Read-only aggregation for the admin dashboard. Every read is bounded to a
//     finite time window and runs only when an administrator opens the page.
//  2. A master-node periodic pass (opsMonitorPeriodic) that evaluates alert
//     rules, dispatches the durable notification outbox, sends the digest and
//     purges history. It reuses the system task runner loop; it never runs on
//     the relay request path and never locks shared config rows.

const (
	OpsMonitorEvaluateInterval = time.Duration(model.OpsAlertEvaluateIntervalSeconds) * time.Second
	OpsMonitorReportInterval   = time.Hour
	OpsMonitorPurgeInterval    = 6 * time.Hour
	OpsMonitorMaxSamples       = 50000

	// opsNotificationDeliveryTimeout bounds one notification delivery attempt;
	// the attempt is recorded with opsNotificationFinishTimeout on a fresh
	// context so an expired delivery context never blocks the retry counter.
	opsNotificationFinishTimeout = 5 * time.Second
)

// opsNotificationDeliveryTimeout is a variable so tests can shorten it; in
// production it bounds each webhook/SMTP attempt.
var opsNotificationDeliveryTimeout = 20 * time.Second

// OpsSystemLogSettings pushes the retained ring capacity from the option
// snapshot into the in-memory ring. Called at startup and after every option
// reload/update; capacity changes shrink or grow the ring without touching
// request traffic.
func SyncOpsSystemLogCapacity() {
	setting := operation_setting.GetOpsSetting()
	capacity := setting.SystemLogCapacity
	if capacity < operation_setting.OpsMinSystemLogCapacity {
		capacity = operation_setting.OpsDefaultSystemLogCapacity
	}
	if capacity > operation_setting.OpsMaxSystemLogCapacity {
		capacity = operation_setting.OpsMaxSystemLogCapacity
	}
	common.SetSystemLogCapacity(capacity)
}

// OpsSystemLogEntryView is the admin-facing projection of a ring entry. The
// sequence id is monotonic within the process, so paging with `before_id` and
// `after_id` stays stable even while new entries arrive.
type OpsSystemLogEntryView struct {
	ID        int64  `json:"id"`
	Level     string `json:"level"`
	Message   string `json:"message"`
	Timestamp int64  `json:"timestamp"`
}

type OpsSystemLogPage struct {
	Items      []OpsSystemLogEntryView `json:"items"`
	Total      int                     `json:"total"`
	Retained   int                     `json:"retained"`
	Capacity   int                     `json:"capacity"`
	Dropped    int64                   `json:"dropped"`
	Retention  int                     `json:"retention_days"`
	PageSize   int                     `json:"page_size"`
	HasMore    bool                    `json:"has_more"`
	NextBefore int64                   `json:"next_before,omitempty"`
}

// QueryOpsSystemLogPage returns retained entries newest first, filtered by
// level and an optional `before_id` cursor. Page size is capped so a single
// read can never copy the whole ring into JSON.
func QueryOpsSystemLogPage(level string, beforeID int64, pageSize int) OpsSystemLogPage {
	if pageSize <= 0 {
		pageSize = 100
	}
	if pageSize > 200 {
		pageSize = 200
	}
	level = strings.ToLower(strings.TrimSpace(level))
	switch level {
	case "", "info", "error", "fatal":
	default:
		level = ""
	}
	snapshot := common.SystemLogSnapshot(level)
	// Snapshot is oldest first. Walk backwards to collect newest first and
	// honour the cursor and page size without sorting a large slice.
	collected := make([]OpsSystemLogEntryView, 0, min(pageSize, len(snapshot)))
	hasMore := false
	for i := len(snapshot) - 1; i >= 0; i-- {
		entry := snapshot[i]
		if beforeID > 0 && entry.ID >= beforeID {
			continue
		}
		if len(collected) == pageSize {
			hasMore = true
			break
		}
		collected = append(collected, OpsSystemLogEntryView{ID: entry.ID, Level: entry.Level, Message: entry.Message, Timestamp: entry.Timestamp})
	}
	retained, capacity, dropped := common.SystemLogStats()
	page := OpsSystemLogPage{
		Items: collected, Total: len(snapshot), Retained: retained, Capacity: capacity,
		Dropped: dropped, Retention: operation_setting.GetOpsSetting().SystemLogRetentionDays,
		PageSize: pageSize, HasMore: hasMore,
	}
	if len(collected) > 0 {
		page.NextBefore = collected[len(collected)-1].ID
	}
	return page
}

// OpsLatencyDistribution holds percentile statistics computed from actual
// recorded durations. Averages are never used to derive percentiles; when no
// bounded sample size was reached `Samples` reports the real count.
type OpsLatencyDistribution struct {
	Samples int64   `json:"samples"`
	P50Ms   float64 `json:"p50_ms"`
	P95Ms   float64 `json:"p95_ms"`
	P99Ms   float64 `json:"p99_ms"`
	AvgMs   float64 `json:"avg_ms"`
	MaxMs   int64   `json:"max_ms"`
}

// ComputeOpsLatencyDistribution sorts the observed durations and picks the
// nearest-rank percentile. It is deterministic and O(n log n) on the bounded
// sample set.
func ComputeOpsLatencyDistribution(samples []model.OpsLatencySample) OpsLatencyDistribution {
	result := OpsLatencyDistribution{}
	if len(samples) == 0 {
		return result
	}
	durations := make([]int64, 0, len(samples))
	var sum int64
	for _, sample := range samples {
		if sample.DurationMs <= 0 {
			continue
		}
		durations = append(durations, sample.DurationMs)
		sum += sample.DurationMs
	}
	if len(durations) == 0 {
		return result
	}
	sort.Slice(durations, func(i, j int) bool { return durations[i] < durations[j] })
	rank := func(percentile float64) float64 {
		index := int(math.Ceil(percentile*float64(len(durations)))) - 1
		if index < 0 {
			index = 0
		}
		if index >= len(durations) {
			index = len(durations) - 1
		}
		return float64(durations[index])
	}
	result.Samples = int64(len(durations))
	result.P50Ms = rank(0.50)
	result.P95Ms = rank(0.95)
	result.P99Ms = rank(0.99)
	result.AvgMs = float64(sum) / float64(len(durations))
	result.MaxMs = durations[len(durations)-1]
	return result
}

// OpsWindowTotals is the durable-window summary: proven batch totals plus the
// count of unknown measures so the UI never shows an unknown as zero.
type OpsWindowTotals struct {
	StartTimestamp   int64  `json:"start_timestamp"`
	EndTimestamp     int64  `json:"end_timestamp"`
	ConsumeCount     int64  `json:"consume_count"`
	ErrorCount       int64  `json:"error_count"`
	UnknownMeasure   int64  `json:"unknown_measure"`
	PromptTokens     int64  `json:"prompt_tokens"`
	CompletionTokens int64  `json:"completion_tokens"`
	QuotaMagnitude   int64  `json:"quota_magnitude"`
	Coverage         string `json:"coverage"`
	Ready            bool   `json:"ready"`
	Detail           string `json:"detail"`
}

func readOpsWindowTotals(ctx context.Context, start, end int64) OpsWindowTotals {
	totals := OpsWindowTotals{StartTimestamp: start, EndTimestamp: end, Coverage: string(model.UsageCoverageUnknown)}
	if ctx == nil || model.DB == nil {
		totals.Detail = "database unavailable"
		return totals
	}
	coverage, err := model.GetUsageStatisticsCoverage(ctx, model.UsageStatisticsFacts, start, end)
	if err == nil {
		totals.Coverage = string(coverage.Coverage)
	}
	durable, err := model.ReadOpsDurableWindowTotals(ctx, start, end)
	if err != nil {
		totals.Detail = "durable usage facts unavailable"
		return totals
	}
	// Failures are recorded by the request error monitor, not by refunds:
	// a refund is a billing correction and successful requests can have none.
	// The monitor retains only a bounded window, so an ops window longer than
	// the retention is clamped before reading the error count. Counts come from
	// the monitor's own total, not from the first page of groups. A failed
	// monitor read leaves the totals not ready instead of reporting zero
	// failures (which would look like a healthy window).
	now := common.GetTimestamp()
	errorStart := max(start, now-model.RequestErrorMonitorRetentionSeconds)
	if errorStart <= end {
		_, failures, _, monitorErr := readOpsErrorMonitorWindow(ctx, errorStart, end)
		if monitorErr != nil {
			totals.Detail = "request error monitor unavailable"
			return totals
		}
		durable.ErrorCount = failures
	}
	totals.Ready = true
	totals.ConsumeCount = durable.ConsumeCount
	totals.ErrorCount = durable.ErrorCount
	totals.UnknownMeasure = durable.UnknownMeasure
	totals.PromptTokens = durable.PromptTokens
	totals.CompletionTokens = durable.CompletionTokens
	totals.QuotaMagnitude = durable.QuotaMagnitude
	switch {
	case durable.ConsumeCount == 0 && durable.ErrorCount == 0:
		totals.Detail = "no recorded events in window"
	case durable.UnknownMeasure > 0:
		totals.Detail = fmt.Sprintf("%d events carry an unknown measure", durable.UnknownMeasure)
	default:
		totals.Detail = "complete for the requested window"
	}
	return totals
}

func readOpsLatency(ctx context.Context, start, end int64) OpsLatencyDistribution {
	if ctx == nil {
		return OpsLatencyDistribution{}
	}
	samples, err := model.ReadOpsLatencySamples(ctx, start, end, OpsMonitorMaxSamples)
	if err != nil {
		return OpsLatencyDistribution{}
	}
	return ComputeOpsLatencyDistribution(samples)
}

// OpsErrorBreakdownRow is one aggregated error category from the retained
// request error monitor window. It never includes request bodies or secrets.
type OpsErrorBreakdownRow struct {
	Category   string  `json:"category"`
	Code       string  `json:"code"`
	StatusCode int     `json:"status_code"`
	Count      int64   `json:"count"`
	Share      float64 `json:"share"`
}

// OpsWindowSnapshot is the full windowed dashboard payload.
type OpsWindowSnapshot struct {
	WindowSeconds int64                             `json:"window_seconds"`
	Totals        OpsWindowTotals                   `json:"totals"`
	Latency       OpsLatencyDistribution            `json:"latency"`
	Errors        []OpsErrorBreakdownRow            `json:"errors"`
	ErrorCoverage model.RequestErrorMonitorMetadata `json:"error_coverage"`
	ChannelSwitch int64                             `json:"channel_switch_count"`
	SwitchRate    float64                           `json:"switch_rate"`
	HealthScore   float64                           `json:"health_score"`
	HealthGrade   string                            `json:"health_grade"`
	HealthDetail  string                            `json:"health_detail"`
	CPUPercent    float64                           `json:"cpu_percent"`
	CPUSampled    bool                              `json:"cpu_sampled"`
}

// readOpsErrorMonitorWindow reads one page of request error monitor groups
// plus the exact number of retained occurrences in the window. The exact
// count is a single COUNT over the occurrence table (not the first-page sum
// of groups), so a window with more than 20 distinct error groups still
// reports the true failure count and the breakdown shares use that total.
// A read failure returns an error instead of an empty result: callers must
// not treat an unavailable monitor as zero failures.
func readOpsErrorMonitorWindow(ctx context.Context, start, end int64) ([]model.RequestErrorMonitorGroup, int64, model.RequestErrorMonitorMetadata, error) {
	if ctx == nil || model.DB == nil {
		return nil, 0, model.RequestErrorMonitorMetadata{}, fmt.Errorf("request error monitor unavailable")
	}
	now := time.Now().Unix()
	filterStart := max(start, now-model.RequestErrorMonitorRetentionSeconds)
	if filterStart > end {
		return nil, 0, model.RequestErrorMonitorMetadata{ObservedAt: now}, nil
	}
	groups, err := model.GetRequestErrorMonitorGroups(ctx, model.DB, model.RequestErrorMonitorFilter{
		StartTimestamp: filterStart, EndTimestamp: end, Page: 1, PageSize: 20,
	})
	if err != nil {
		return nil, 0, model.RequestErrorMonitorMetadata{ObservedAt: now}, err
	}
	total, countErr := model.ReadOpsRequestErrorMonitorCount(ctx, filterStart, end)
	if countErr != nil {
		return nil, 0, model.RequestErrorMonitorMetadata{ObservedAt: now}, countErr
	}
	return groups.Items, total, groups.RequestErrorMonitorMetadata, nil
}

// readOpsErrorGroups reads the retained request error monitor groups for a
// window. The window is clamped to the monitor's own retention so the filter
// validates even when the dashboard asks for a longer range.
func readOpsErrorGroups(ctx context.Context, start, end int64) ([]model.RequestErrorMonitorGroup, model.RequestErrorMonitorMetadata) {
	items, _, metadata, _ := readOpsErrorMonitorWindow(ctx, start, end)
	return items, metadata
}

// readOpsErrorBreakdown groups retained request error monitor rows for the
// window. Filter validation requires the window inside the monitor retention;
// a longer ops window is clamped so the read stays valid.
func readOpsErrorBreakdown(ctx context.Context, now, start, end int64) ([]OpsErrorBreakdownRow, model.RequestErrorMonitorMetadata) {
	rows := []OpsErrorBreakdownRow{}
	items, total, metadata, _ := readOpsErrorMonitorWindow(ctx, start, end)
	if total <= 0 {
		for _, group := range items {
			total += group.Count
		}
	}
	for _, group := range items {
		row := OpsErrorBreakdownRow{Category: group.Category, Code: group.Code, StatusCode: group.StatusCode, Count: group.Count}
		if total > 0 {
			row.Share = float64(group.Count) * 100 / float64(total)
		}
		rows = append(rows, row)
	}
	return rows, metadata
}

// OpsHealthScore computes a composite 0..100 score from error rate, p95
// latency and CPU pressure. Each component is only applied when observed, so a
// missing sample never silently produces a perfect score.
func OpsHealthScore(errorRate, p95Ms, cpuPercent float64, hasError, hasLatency, hasCPU bool) (float64, string, string) {
	score := 100.0
	var parts []string
	if hasError {
		penalty := min(errorRate*2, 60)
		score -= penalty
		parts = append(parts, fmt.Sprintf("error %.2f%%", errorRate))
	}
	if hasLatency {
		if p95Ms > 2000 {
			score -= min((p95Ms-2000)/100*2, 20)
		}
		parts = append(parts, fmt.Sprintf("p95 %.0fms", p95Ms))
	}
	if hasCPU {
		if cpuPercent > 80 {
			score -= min((cpuPercent-80)*1, 20)
		}
		parts = append(parts, fmt.Sprintf("cpu %.1f%%", cpuPercent))
	}
	if len(parts) == 0 {
		return score, "unknown", "no observed metrics in window"
	}
	score = math.Max(0, math.Min(100, score))
	grade := "healthy"
	switch {
	case score < 50:
		grade = "critical"
	case score < 80:
		grade = "degraded"
	}
	return math.Round(score*10) / 10, grade, strings.Join(parts, " · ")
}

// OpsDashboardData is the admin dashboard payload for one requested window.
type OpsDashboardData struct {
	GeneratedAt   int64                             `json:"generated_at"`
	Windows       []OpsWindowSnapshot               `json:"windows"`
	Totals        OpsWindowTotals                   `json:"totals"`
	Latency       OpsLatencyDistribution            `json:"latency"`
	Errors        []OpsErrorBreakdownRow            `json:"errors"`
	ErrorCoverage model.RequestErrorMonitorMetadata `json:"error_coverage"`
	ChannelSwitch OpsChannelSwitchSummary           `json:"channel_switch"`
	Health        OpsHealthSummary                  `json:"health"`
	System        OpsSystemSnapshot                 `json:"system"`
	Firing        int64                             `json:"firing_rules"`
	AlertEvents   int64                             `json:"recent_alert_events"`
	Channels      []OpsChannelHealth                `json:"channels"`
}

// OpsChannelSwitchSummary reports channel switch pressure over the window.
// Switch events are counted from the real channel trail that the relay writes
// into consume logs as other.admin_info.use_channel: one consume row is a
// switch when that trail names at least two distinct channels.
type OpsChannelSwitchSummary struct {
	WindowSeconds int64   `json:"window_seconds"`
	Switches      int64   `json:"switches"`
	Attempts      int64   `json:"attempts"`
	Rate          float64 `json:"rate"`
	Detail        string  `json:"detail"`
}

// OpsChannelHealth is one channel's observed success/error counts over the
// dashboard window. Channels without any observation are unobserved, not
// healthy.
type OpsChannelHealth struct {
	ChannelID    int64   `json:"channel_id"`
	ChannelName  string  `json:"channel_name"`
	SuccessCount int64   `json:"success_count"`
	ErrorCount   int64   `json:"error_count"`
	ErrorRate    float64 `json:"error_rate"`
	Observed     bool    `json:"observed"`
}

// OpsHealthSummary is the dashboard-level composite health.
type OpsHealthSummary struct {
	Score      float64 `json:"score"`
	Grade      string  `json:"grade"`
	Detail     string  `json:"detail"`
	ErrorRate  float64 `json:"error_rate"`
	P95Ms      float64 `json:"p95_ms"`
	CPUPercent float64 `json:"cpu_percent"`
	Coverage   string  `json:"coverage"`
}

// OpsSystemSnapshot is the current process system monitor state.
type OpsSystemSnapshot struct {
	CPUPercent    float64 `json:"cpu_percent"`
	CPUSampled    bool    `json:"cpu_sampled"`
	MemoryPercent float64 `json:"memory_percent"`
	DiskPercent   float64 `json:"disk_percent"`
	SampledAt     int64   `json:"sampled_at"`
}

func readOpsSystemSnapshot() OpsSystemSnapshot {
	status := common.GetSystemStatus()
	return OpsSystemSnapshot{
		CPUPercent: status.CPUUsage, CPUSampled: status.CPUSampled,
		MemoryPercent: status.MemoryUsage, DiskPercent: status.DiskUsage,
		SampledAt: status.SampledAt.Unix(),
	}
}

// readOpsChannelSwitch reads the retained consume-log window and counts rows
// whose admin_info.use_channel trail names two or more distinct channels. The
// read is bounded and only runs on the dashboard request; rows with only a
// single attempted channel are attempts without a switch.
func readOpsChannelSwitch(ctx context.Context, start, end int64) OpsChannelSwitchSummary {
	summary := OpsChannelSwitchSummary{WindowSeconds: end - start, Detail: "no retry samples in window"}
	if ctx == nil || model.LOG_DB == nil {
		summary.Detail = "log database unavailable"
		return summary
	}
	rows, err := model.ReadOpsChannelSwitchLogs(ctx, start, end, OpsMonitorMaxSamples)
	if err != nil {
		summary.Detail = "retry samples unavailable"
		return summary
	}
	for _, row := range rows {
		_, switched := model.OpsChannelSwitchCountFromOther(row.Other)
		summary.Attempts++
		if switched {
			summary.Switches++
		}
	}
	if summary.Attempts > 0 {
		summary.Rate = float64(summary.Switches) * 100 / float64(summary.Attempts)
		summary.Detail = "retained consume logs in window"
	}
	return summary
}

// OpsDashboardWindows returns the dashboard data for the requested window
// length in seconds (clamped to 60..86400). It is read-only and bounded.
func BuildOpsDashboard(ctx context.Context, windowSeconds int64) OpsDashboardData {
	if windowSeconds < 60 {
		windowSeconds = 60
	}
	if windowSeconds > 86400 {
		windowSeconds = 86400
	}
	now := common.GetTimestamp()
	start := max(now-windowSeconds+1, 1)
	data := OpsDashboardData{GeneratedAt: now}

	totals := readOpsWindowTotals(ctx, start, now)
	latency := readOpsLatency(ctx, start, now)
	errorsRows, errorCoverage := readOpsErrorBreakdown(ctx, now, start, now)
	switches := readOpsChannelSwitch(ctx, start, now)
	system := readOpsSystemSnapshot()

	errorRate := 0.0
	hasError := totals.ConsumeCount > 0 || totals.ErrorCount > 0
	if totals.ConsumeCount+totals.ErrorCount > 0 {
		errorRate = float64(totals.ErrorCount) * 100 / float64(totals.ConsumeCount+totals.ErrorCount)
	}
	score, grade, detail := OpsHealthScore(errorRate, latency.P95Ms, system.CPUPercent, hasError, latency.Samples > 0, system.CPUSampled)

	snapshot := OpsWindowSnapshot{
		WindowSeconds: windowSeconds, Totals: totals, Latency: latency, Errors: errorsRows,
		ErrorCoverage: errorCoverage, ChannelSwitch: switches.Switches, SwitchRate: switches.Rate,
		HealthScore: score, HealthGrade: grade, HealthDetail: detail,
		CPUPercent: system.CPUPercent, CPUSampled: system.CPUSampled,
	}
	data.Windows = []OpsWindowSnapshot{snapshot}
	data.Totals = totals
	data.Latency = latency
	data.Errors = errorsRows
	data.ErrorCoverage = errorCoverage
	data.ChannelSwitch = switches
	data.System = system
	data.Health = OpsHealthSummary{
		Score: score, Grade: grade, Detail: detail, ErrorRate: errorRate, P95Ms: latency.P95Ms,
		CPUPercent: system.CPUPercent, Coverage: totals.Coverage,
	}
	// Counts are best-effort for the dashboard summary; failures degrade to zero.
	var firing, events int64
	if model.DB != nil {
		_ = model.DB.WithContext(ctx).Model(&model.OpsAlertRule{}).Where("status = ?", model.OpsAlertStatusFiring).Count(&firing).Error
		_ = model.DB.WithContext(ctx).Model(&model.OpsAlertEvent{}).Count(&events).Error
	}
	data.Firing = firing
	data.AlertEvents = events
	data.Channels = readOpsChannelHealth(ctx, start, now)
	return data
}

// opsRequestErrorMonitorCounts returns per-channel and total retained request
// error monitor counts for a window, clamped to the monitor retention. A read
// failure returns an error so callers never treat an unavailable table as zero
// failures (which would look like recovery and clear a firing alert).
func opsRequestErrorMonitorCounts(ctx context.Context, start, end int64) (byChannel map[int64]int64, total int64, err error) {
	byChannel = map[int64]int64{}
	if ctx == nil || model.DB == nil {
		return byChannel, 0, fmt.Errorf("request error monitor unavailable")
	}
	now := time.Now().Unix()
	filterStart := max(start, now-model.RequestErrorMonitorRetentionSeconds)
	if filterStart > end || filterStart <= 0 || end > now || end-filterStart > model.RequestErrorMonitorRetentionSeconds {
		return byChannel, 0, nil
	}
	var errorRows []struct {
		ChannelID int
		Count     int64
	}
	if err := model.DB.WithContext(ctx).Model(&model.RequestErrorMonitorOccurrence{}).
		Where("occurred_at >= ? AND occurred_at <= ?", filterStart, end).
		Select("channel_id, COUNT(*) AS count").Group("channel_id").Scan(&errorRows).Error; err != nil {
		return byChannel, 0, err
	}
	for _, row := range errorRows {
		total += row.Count
		if row.ChannelID > 0 {
			byChannel[int64(row.ChannelID)] += row.Count
		}
	}
	return byChannel, total, nil
}

func readOpsChannelHealth(ctx context.Context, start, end int64) []OpsChannelHealth {
	items, _ := readOpsChannelHealthChecked(ctx, start, end)
	return items
}

// readOpsChannelHealthChecked reads channel-level success/error counts from
// retained consume logs and the request error monitor for the window. A read
// failure returns an error so the alert evaluator marks the observation invalid
// instead of treating an unavailable error table as zero failures. Channels
// without any observation are reported as unobserved rather than as healthy.
func readOpsChannelHealthChecked(ctx context.Context, start, end int64) ([]OpsChannelHealth, error) {
	result := []OpsChannelHealth{}
	if ctx == nil || model.LOG_DB == nil {
		return result, fmt.Errorf("log database unavailable")
	}
	success, err := readOpsChannelSuccess(ctx, start, end)
	if err != nil {
		return result, err
	}
	errors, _, err := opsRequestErrorMonitorCounts(ctx, start, end)
	if err != nil {
		return result, err
	}
	ids := make([]int64, 0, len(success)+len(errors))
	seenID := map[int64]struct{}{}
	for _, row := range success {
		if _, ok := seenID[row.ChannelID]; !ok {
			seenID[row.ChannelID] = struct{}{}
			ids = append(ids, row.ChannelID)
		}
	}
	for id := range errors {
		if _, ok := seenID[id]; !ok {
			seenID[id] = struct{}{}
			ids = append(ids, id)
		}
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	names := map[int64]string{}
	if len(ids) > 0 && model.DB != nil {
		var channels []struct {
			ID   int64
			Name string
		}
		_ = model.DB.WithContext(ctx).Table("channels").Select("id, name").Where("id IN ?", ids).Scan(&channels).Error
		for _, channel := range channels {
			names[channel.ID] = channel.Name
		}
	}
	successByID := map[int64]int64{}
	for _, row := range success {
		successByID[row.ChannelID] = row.Success
	}
	for _, id := range ids {
		ok, failed := successByID[id], errors[id]
		total := ok + failed
		item := OpsChannelHealth{ChannelID: id, ChannelName: names[id], SuccessCount: ok, ErrorCount: failed, Observed: total > 0}
		if total > 0 {
			item.ErrorRate = float64(failed) * 100 / float64(total)
		}
		result = append(result, item)
	}
	return result, nil
}

func readOpsChannelSuccess(ctx context.Context, start, end int64) ([]struct {
	ChannelID int64
	Success   int64
}, error) {
	var success []struct {
		ChannelID int64
		Success   int64
	}
	err := model.LOG_DB.WithContext(ctx).Table("logs").
		Where("created_at >= ? AND created_at <= ? AND type = ? AND channel_id > 0", start, end, model.LogTypeConsume).
		Select("channel_id, COUNT(*) AS success").Group("channel_id").Scan(&success).Error
	return success, err
}

// EvaluateOpsAlertRule computes the observed value for one rule against its
// window. It returns observed=false when the window carries no sample that can
// support the kind's threshold, so an alert never fires on absent data.
func EvaluateOpsAlertRule(ctx context.Context, rule model.OpsAlertRule, now int64) (observed float64, valid bool, detail string) {
	start := max(now-int64(rule.WindowSeconds)+1, 1)
	switch rule.Kind {
	case model.OpsAlertRuleKindErrorRate:
		totals, err := model.ReadOpsDurableWindowTotals(ctx, start, now)
		if err != nil {
			return 0, false, "durable usage facts unavailable"
		}
		// The durable totals count consume facts only; failures come from the
		// retained request error monitor, never from refund rows. A failed read
		// makes the observation invalid (not zero) so a firing alert is never
		// resolved on an unavailable error table.
		_, failures, monitorErr := opsRequestErrorMonitorCounts(ctx, start, now)
		if monitorErr != nil {
			return 0, false, "request error monitor unavailable"
		}
		if totals.ConsumeCount == 0 && failures == 0 {
			return 0, false, "no requests in window"
		}
		return float64(failures) * 100 / float64(totals.ConsumeCount+failures), true, fmt.Sprintf("%d errors of %d events", failures, totals.ConsumeCount+failures)
	case model.OpsAlertRuleKindP95Latency:
		samples, err := model.ReadOpsLatencySamples(ctx, start, now, OpsMonitorMaxSamples)
		if err != nil || len(samples) == 0 {
			return 0, false, "no duration samples in window"
		}
		distribution := ComputeOpsLatencyDistribution(samples)
		return distribution.P95Ms, distribution.Samples > 0, fmt.Sprintf("p95 over %d samples", distribution.Samples)
	case model.OpsAlertRuleKindCPUPressure:
		status := common.GetSystemStatus()
		if !status.CPUSampled || status.SampledAt.IsZero() || now-status.SampledAt.Unix() > 60 {
			return 0, false, "cpu sample unavailable or stale"
		}
		return status.CPUUsage, true, "system monitor cpu usage"
	case model.OpsAlertRuleKindChannelDown:
		nowT := time.Now().Unix()
		windowStart := max(nowT-int64(rule.WindowSeconds)+1, 1)
		health, healthErr := readOpsChannelHealthChecked(ctx, windowStart, nowT)
		if healthErr != nil {
			return 0, false, "request error monitor unavailable"
		}
		for _, item := range health {
			if item.ChannelID != rule.ChannelID {
				continue
			}
			if !item.Observed {
				return 0, false, "channel has no observed requests in window"
			}
			// channel_unavailable threshold is the allowed error-rate ceiling
			// (percent); 0 means any error triggers unavailability.
			return item.ErrorRate, true, fmt.Sprintf("%d errors of %d requests", item.ErrorCount, item.SuccessCount+item.ErrorCount)
		}
		return 0, false, "channel has no observed requests in window"
	default:
		return 0, false, "unsupported alert rule kind"
	}
}

// ExceedsOpsAlertThreshold reports whether an observed value crosses the rule
// threshold for its kind.
func ExceedsOpsAlertThreshold(rule model.OpsAlertRule, observed float64) bool {
	if rule.Kind == model.OpsAlertRuleKindChannelDown {
		return observed > rule.Threshold
	}
	return observed >= rule.Threshold
}

// EvaluateOpsAlertRules runs one evaluation pass over every enabled rule. It is
// safe to call on any node: RecordOpsAlertTrigger deduplicates across nodes by
// its unique dedup key and the cooldown window.
func EvaluateOpsAlertRules(ctx context.Context, now int64) (fired int, err error) {
	rules, err := model.ListOpsAlertRules(ctx)
	if err != nil {
		return 0, err
	}
	for _, rule := range rules {
		if !rule.Enabled {
			continue
		}
		observed, valid, detail := EvaluateOpsAlertRule(ctx, rule, now)
		if !valid {
			_ = model.UpdateOpsAlertRuleObservation(ctx, rule.ID, rule.Revision, observed, false, detail, now)
			continue
		}
		if ExceedsOpsAlertThreshold(rule, observed) {
			// The cooldown and "still enabled at the claimed revision" checks
			// are part of the atomic claim in RecordOpsAlertTrigger, so two
			// evaluators racing with different clock seconds (or a rule
			// disabled mid-evaluation) produce at most one queued event.
			event := model.OpsAlertEvent{
				Kind: rule.Kind, ObservedValue: observed, Threshold: rule.Threshold,
				WindowSeconds: rule.WindowSeconds, Detail: detail, TriggeredAt: now,
			}
			created, triggerErr := model.RecordOpsAlertTrigger(ctx, &event, &rule, now)
			if triggerErr != nil {
				return fired, triggerErr
			}
			if created > 0 {
				fired++
			} else {
				_ = model.UpdateOpsAlertRuleObservation(ctx, rule.ID, rule.Revision, observed, true, detail, now)
			}
			continue
		}
		if rule.Status == model.OpsAlertStatusFiring {
			if err := model.ResolveOpsAlertRule(ctx, rule.ID, rule.Revision, observed, true, detail, now); err != nil {
				return fired, err
			}
			continue
		}
		if err := model.UpdateOpsAlertRuleObservation(ctx, rule.ID, rule.Revision, observed, true, detail, now); err != nil {
			return fired, err
		}
	}
	return fired, nil
}

// opsWebhookPayload is the JSON body sent to an alert webhook. It carries no
// recipient secret; the optional HMAC signature travels in a header.
type opsWebhookPayload struct {
	Type      string  `json:"type"`
	Title     string  `json:"title"`
	Content   string  `json:"content"`
	RuleID    int64   `json:"rule_id"`
	EventID   int64   `json:"event_id"`
	Kind      string  `json:"kind"`
	Observed  float64 `json:"observed_value"`
	Threshold float64 `json:"threshold"`
	Timestamp int64   `json:"timestamp"`
}

var opsNotificationHTTPClient = &http.Client{Timeout: 10 * time.Second}

// DeliverOpsAlertNotification performs one outbox delivery attempt. The error
// string returned is a short, stable code (never a raw upstream body) so the
// retry row and API never leak the webhook secret or target body.
func DeliverOpsAlertNotification(ctx context.Context, notification model.OpsAlertNotification, event model.OpsAlertEvent, ruleName string) (ok bool, errCode string) {
	switch notification.Channel {
	case model.OpsAlertChannelWebhook:
		return deliverOpsWebhook(ctx, notification, event, ruleName)
	case model.OpsAlertChannelEmail:
		subject := fmt.Sprintf("[Ops Alert] %s", ruleName)
		body := fmt.Sprintf("Rule: %s\nKind: %s\nObserved: %.2f\nThreshold: %.2f\nWindow: %ds\nDetail: %s\nTime: %s\n",
			ruleName, event.Kind, event.ObservedValue, event.Threshold, event.WindowSeconds, event.Detail, time.Unix(event.TriggeredAt, 0).UTC().Format(time.RFC3339))
		if ctx == nil {
			ctx = context.Background()
		}
		for _, recipient := range normalizeOpsRecipients(notification.Target) {
			if err := sendOpsEmailBounded(ctx, subject, recipient, body); err != nil {
				if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, os.ErrDeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
					return false, "delivery_timeout"
				}
				return false, "email_delivery_failed"
			}
		}
		return true, ""
	default:
		return false, "unsupported_channel"
	}
}

func deliverOpsWebhook(ctx context.Context, notification model.OpsAlertNotification, event model.OpsAlertEvent, ruleName string) (bool, string) {
	if err := ValidateSSRFProtectedFetchURL(notification.Target); err != nil {
		return false, "webhook_url_rejected"
	}
	payload := opsWebhookPayload{
		Type: "ops_alert", Title: fmt.Sprintf("[Ops Alert] %s", ruleName),
		Content: event.Detail, RuleID: event.RuleID, EventID: event.ID, Kind: event.Kind,
		Observed: event.ObservedValue, Threshold: event.Threshold, Timestamp: time.Now().Unix(),
	}
	body, err := common.Marshal(payload)
	if err != nil {
		return false, "payload_encode_failed"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, notification.Target, strings.NewReader(string(body)))
	if err != nil {
		return false, "webhook_request_failed"
	}
	req.Header.Set("Content-Type", "application/json")
	if notification.Secret != "" {
		req.Header.Set("X-Webhook-Signature", generateSignature(notification.Secret, body))
	}
	resp, err := opsNotificationHTTPClient.Do(req)
	if err != nil {
		return false, "webhook_delivery_failed"
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return false, fmt.Sprintf("webhook_status_%d", resp.StatusCode)
	}
	return true, ""
}

// DispatchDueOpsAlertNotifications leases and delivers due outbox rows. Every
// attempt is bounded; failures are retried with backoff until dead. Each
// notification gets its own short delivery deadline and the attempt is
// recorded with a fresh context, so an expired delivery context never prevents
// the attempt count from advancing (which would loop the same row forever).
func DispatchDueOpsAlertNotifications(ctx context.Context, runnerID string, now int64) (delivered, failed int, err error) {
	if ctx == nil {
		ctx = context.Background()
	}
	claimed, err := model.ClaimDueOpsAlertNotifications(ctx, runnerID, now, 20)
	if err != nil {
		return 0, 0, err
	}
	for _, notification := range claimed {
		if ctx.Err() != nil {
			// The parent context expired before this notification was
			// attempted: only this notification and the remaining ones in
			// the claim are released without counting an attempt, so five
			// short rounds cannot mark untried notifications dead.
			if _, releaseErr := model.ReleaseOpsAlertNotificationSending(context.Background(), notification.ID, runnerID); releaseErr != nil {
				return delivered, failed, releaseErr
			}
			continue
		}
		event := model.OpsAlertEvent{}
		if eventErr := model.DB.WithContext(ctx).Where("id = ?", notification.EventID).Take(&event).Error; eventErr != nil {
			if ctx.Err() != nil {
				if _, releaseErr := model.ReleaseOpsAlertNotificationSending(context.Background(), notification.ID, runnerID); releaseErr != nil {
					return delivered, failed, releaseErr
				}
				continue
			}
			// The event row could not be read: never deliver a zero-value
			// event (empty rule name, 0 value, 1970 time) and never mark it
			// delivered. Release it to pending so the next pass retries; do
			// not count an attempt because the delivery was never attempted.
			if _, releaseErr := model.ReleaseOpsAlertNotificationSending(context.Background(), notification.ID, runnerID); releaseErr != nil {
				return delivered, failed, releaseErr
			}
			continue
		}
		ruleName := ""
		if event.RuleID > 0 {
			var rule model.OpsAlertRule
			if err := model.DB.WithContext(ctx).Select("name").Where("id = ?", event.RuleID).Take(&rule).Error; err == nil {
				ruleName = rule.Name
			}
		}
		deliveryCtx, cancel := context.WithTimeout(ctx, opsNotificationDeliveryTimeout)
		ok, errCode := DeliverOpsAlertNotification(deliveryCtx, notification, event, ruleName)
		cancel()
		if !ok && ctx.Err() != nil {
			// The parent context expired while the delivery was in flight, so
			// this notification was not attempted to completion: release it
			// without consuming an attempt. Only an actual failed attempt
			// (where the delivery context, not the parent, expired) counts.
			if _, releaseErr := model.ReleaseOpsAlertNotificationSending(context.Background(), notification.ID, runnerID); releaseErr != nil {
				return delivered, failed, releaseErr
			}
			continue
		}
		// Record the attempt with an independent short context: the delivery
		// context may already be expired (SMTP timeout), and a cancelled
		// context would abort the finish transaction before the attempt is
		// counted.
		finishCtx, finishCancel := context.WithTimeout(context.Background(), opsNotificationFinishTimeout)
		finishErr := model.FinishOpsAlertNotification(finishCtx, notification.ID, runnerID, ok, errCode, common.GetTimestamp())
		finishCancel()
		if finishErr != nil {
			return delivered, failed, finishErr
		}
		if ok {
			delivered++
		} else {
			failed++
		}
	}
	return delivered, failed, nil
}

// OpsDigestContent is the stable digest body built from one window. It is
// stored on the digest row so a failed delivery retries the same content.
type OpsDigestContent struct {
	PeriodStart int64                  `json:"period_start"`
	PeriodEnd   int64                  `json:"period_end"`
	Totals      OpsWindowTotals        `json:"totals"`
	Latency     OpsLatencyDistribution `json:"latency"`
	Health      OpsHealthSummary       `json:"health"`
	Firing      int64                  `json:"firing_rules"`
	FiringRules []string               `json:"firing_rule_names"`
	Errors      []OpsErrorBreakdownRow `json:"errors"`
}

// BuildOpsDigestPeriod builds the content for the closed period that ends at
// periodEnd with length interval. The window is aligned to the period
// boundary: daily runs cover [midnight, next midnight) of the previous UTC
// day, weekly runs cover the previous 7 full days, regardless of when the task
// happens to run.
func BuildOpsDigestPeriod(ctx context.Context, frequency string, periodStart, periodEnd int64) OpsDigestContent {
	if periodEnd <= periodStart {
		interval := int64(24 * 3600)
		if frequency == operation_setting.OpsReportFrequencyWeekly {
			interval = 7 * 24 * 3600
		}
		periodEnd = periodStart + interval
	}
	// periodEnd is the exclusive boundary (next midnight); the second-level
	// queries are inclusive, so query through periodEnd-1. The sample at the
	// boundary second belongs to the next period only, never to both.
	queryEnd := periodEnd - 1
	if queryEnd < periodStart {
		queryEnd = periodStart
	}
	totals := readOpsWindowTotals(ctx, periodStart, queryEnd)
	latency := readOpsLatency(ctx, periodStart, queryEnd)
	errorsRows, _ := readOpsErrorBreakdown(ctx, queryEnd, periodStart, queryEnd)
	system := readOpsSystemSnapshot()
	errorRate := 0.0
	if totals.ConsumeCount+totals.ErrorCount > 0 {
		errorRate = float64(totals.ErrorCount) * 100 / float64(totals.ConsumeCount+totals.ErrorCount)
	}
	score, grade, detail := OpsHealthScore(errorRate, latency.P95Ms, system.CPUPercent, totals.ConsumeCount+totals.ErrorCount > 0, latency.Samples > 0, system.CPUSampled)
	content := OpsDigestContent{
		PeriodStart: periodStart, PeriodEnd: periodEnd, Totals: totals, Latency: latency, Errors: errorsRows,
		Health: OpsHealthSummary{Score: score, Grade: grade, Detail: detail, ErrorRate: errorRate, P95Ms: latency.P95Ms, CPUPercent: system.CPUPercent, Coverage: totals.Coverage},
	}
	if model.DB != nil {
		_ = model.DB.WithContext(ctx).Model(&model.OpsAlertRule{}).Where("status = ?", model.OpsAlertStatusFiring).Count(&content.Firing).Error
		var firing []struct{ Name string }
		if err := model.DB.WithContext(ctx).Model(&model.OpsAlertRule{}).Where("status = ?", model.OpsAlertStatusFiring).Limit(20).Find(&firing).Error; err == nil {
			for _, rule := range firing {
				content.FiringRules = append(content.FiringRules, rule.Name)
			}
		}
	}
	return content
}

// ScheduleOpsDigest creates the digest row for the most recently closed
// natural period when the report is enabled. The window is anchored to the
// period boundary (not to the moment the task runs), so a late first run still
// reports the complete previous day/week. Dedup key is per period start +
// frequency, so restarts never create duplicate reports.
func ScheduleOpsDigest(ctx context.Context, now int64) (bool, error) {
	setting := operation_setting.GetOpsSetting()
	if !setting.ReportEnabled || strings.TrimSpace(setting.ReportRecipient) == "" {
		return false, nil
	}
	interval := int64(operation_setting.OpsReportInterval().Seconds())
	if interval <= 0 {
		return false, nil
	}
	closedPeriodEnd := now - (now % interval)
	closedPeriodStart := closedPeriodEnd - interval
	if closedPeriodStart <= 0 {
		return false, nil
	}
	content := BuildOpsDigestPeriod(ctx, setting.ReportFrequency, closedPeriodStart, closedPeriodEnd)
	body, err := common.Marshal(content)
	if err != nil {
		return false, err
	}
	digest := model.OpsDigest{
		Frequency: setting.ReportFrequency, PeriodStart: content.PeriodStart, PeriodEnd: content.PeriodEnd,
		Target: setting.ReportRecipient, Body: string(body), CreatedAt: now, UpdatedAt: now,
		NextRetryAt: now,
	}
	digest.DedupKey = hex.EncodeToString(common.Sha256Raw([]byte(fmt.Sprintf("digest:%s:%d", setting.ReportFrequency, closedPeriodStart))))
	created, err := model.CreateOpsDigestIfAbsent(ctx, &digest)
	return created, err
}

// normalizeOpsRecipients splits a recipient string on commas and semicolons
// consistently, so both the digest option and rule targets accept either
// separator and SMTP receives each address separately. Duplicate addresses
// (compared after trimming) are collapsed keeping their first occurrence, so a
// repeated address is never sent twice or billed twice against its own retry
// budget in one round.
func normalizeOpsRecipients(value string) []string {
	fields := strings.FieldsFunc(value, func(r rune) bool { return r == ',' || r == ';' })
	out := make([]string, 0, len(fields))
	seen := make(map[string]struct{}, len(fields))
	for _, field := range fields {
		trimmed := strings.TrimSpace(field)
		if trimmed == "" {
			continue
		}
		if _, ok := seen[trimmed]; ok {
			continue
		}
		seen[trimmed] = struct{}{}
		out = append(out, trimmed)
	}
	return out
}

// DispatchDueOpsDigests claims one due digest row and emails it. Failures are
// rescheduled with the shared backoff until dead. Every recipient in the
// comma/semicolon separated list is delivered separately so one SMTP RCPT
// never receives a whole recipient string. Already-delivered recipients are
// skipped, never-tried recipients go first, and recipients that failed in an
// earlier round are retried after them, so one always-hanging address cannot
// permanently hold the queue.
func DispatchDueOpsDigests(ctx context.Context, now int64) (bool, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	leaseID := model.NewOpsLeaseToken()
	digest, found, err := model.ClaimDueOpsDigest(ctx, leaseID, now)
	if err != nil || !found {
		return false, err
	}
	subject := fmt.Sprintf("[Ops Report] %s", digest.Frequency)
	recipients := normalizeOpsRecipients(digest.Target)
	delivered := make(map[string]struct{})
	for _, existing := range model.DeserializeOpsDigestTargets(digest.SucceededTargets) {
		delivered[existing] = struct{}{}
	}
	failedCounts := model.DeserializeOpsDigestFailedTargets(digest.FailedTargets)
	// Order: never-tried recipients first, then recipients that failed before
	// but still have retry budget. Recipients that exhausted their own budget
	// are skipped without blocking the rest of the list or newer digests.
	ordered := make([]string, 0, len(recipients))
	for _, recipient := range recipients {
		if _, ok := delivered[recipient]; ok {
			continue
		}
		if failedCounts[recipient] == 0 {
			ordered = append(ordered, recipient)
		}
	}
	for _, recipient := range recipients {
		if _, ok := delivered[recipient]; ok {
			continue
		}
		if failedCounts[recipient] > 0 && failedCounts[recipient] < model.OpsDigestRecipientMaxAttempts {
			ordered = append(ordered, recipient)
		}
	}

	var sendErr error
	timedOut := false
	attempted := false
	aborted := false
	markFailed := func(recipient string) {
		markCtx, markCancel := context.WithTimeout(context.Background(), opsNotificationFinishTimeout)
		_ = model.MarkOpsDigestRecipientFailed(markCtx, digest.ID, leaseID, recipient, common.GetTimestamp())
		markCancel()
	}
	for _, recipient := range ordered {
		if ctx.Err() != nil {
			// The parent context expired before this recipient was attempted.
			// Keep the progress and failures already observed in this round:
			// if anything was attempted, finish it as a failed attempt (so A's
			// failure is counted and A moves behind the untried recipients);
			// otherwise just release the lease without consuming an attempt.
			aborted = true
			break
		}
		deliveryCtx, cancel := context.WithTimeout(ctx, opsNotificationDeliveryTimeout)
		errSend := sendOpsEmailBounded(deliveryCtx, subject, recipient, digest.Body)
		cancel()
		if errSend != nil {
			if ctx.Err() != nil {
				// The parent context, not the per-recipient deadline, cut this
				// delivery short: the recipient never failed, it was never
				// attempted to completion.
				aborted = true
				break
			}
			attempted = true
			sendErr = errSend
			if errors.Is(errSend, context.DeadlineExceeded) || errors.Is(errSend, os.ErrDeadlineExceeded) {
				timedOut = true
			}
			markFailed(recipient)
			failedCounts[recipient]++
			// Do not break on a per-recipient failure: a rejected recipient B
			// must not permanently skip the later recipient C. Continue with
			// the rest of the list so C still receives the report; the retry
			// then only re-attempts the failed ones.
			continue
		}
		attempted = true
		markCtx, markCancel := context.WithTimeout(context.Background(), opsNotificationFinishTimeout)
		markErr := model.MarkOpsDigestRecipientDelivered(markCtx, digest.ID, leaseID, recipient, common.GetTimestamp())
		markCancel()
		if markErr != nil {
			sendErr = markErr
			break
		}
		delivered[recipient] = struct{}{}
		delete(failedCounts, recipient)
	}
	if sendErr == nil && len(recipients) == 0 {
		sendErr = fmt.Errorf("no recipients")
	}
	allDelivered := len(recipients) > 0
	for _, recipient := range recipients {
		if _, ok := delivered[recipient]; !ok {
			allDelivered = false
			break
		}
	}
	completed := allDelivered && !aborted
	finishCtx, finishCancel := context.WithTimeout(context.Background(), opsNotificationFinishTimeout)
	defer finishCancel()
	errCode := ""
	if sendErr != nil {
		errCode = "email_delivery_failed"
		if timedOut || errors.Is(sendErr, context.DeadlineExceeded) {
			errCode = "delivery_timeout"
		}
	}
	if finishErr := model.FinishOpsDigest(finishCtx, digest.ID, leaseID, completed, attempted && sendErr != nil, errCode, common.GetTimestamp()); finishErr != nil {
		return false, finishErr
	}
	return completed, nil
}

// sendOpsEmailBounded sends one ops email bounded by ctx. It uses
// common.SendEmailContext, which applies the context deadline to both the
// dial and the SMTP socket, so a hung server cannot outlive the attempt.
func sendOpsEmailBounded(ctx context.Context, subject, recipient, body string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	return common.SendEmailContext(ctx, subject, recipient, body)
}

// PurgeOpsMonitorHistory trims alert events, terminal notifications, digests
// and the system log ring according to the configured retention. Zero days
// disables that field's purge. It runs in bounded batches.
func PurgeOpsMonitorHistory(ctx context.Context, now int64) (int64, error) {
	setting := operation_setting.GetOpsSetting()
	var total int64
	if days := setting.EventRetentionDays; days > 0 {
		cutoff := now - int64(days)*86400
		for range 10 {
			deleted, err := model.PurgeOpsMonitorData(ctx, cutoff, 500)
			if err != nil {
				return total, err
			}
			total += deleted
			if deleted < 500 {
				break
			}
		}
	}
	if days := setting.SystemLogRetentionDays; days > 0 {
		cutoff := now - int64(days)*86400
		if trimmed := common.PurgeSystemLogsBefore(cutoff); trimmed > 0 {
			total += int64(trimmed)
		}
	}
	return total, nil
}

var opsRunnerIDMu sync.Mutex
var opsRunnerID string

func opsPeriodicRunnerID() string {
	opsRunnerIDMu.Lock()
	defer opsRunnerIDMu.Unlock()
	if opsRunnerID == "" {
		// Bounded, fixed-length token: the claimed_by column is varchar(64), so
		// the runner id must never embed an arbitrarily long NODE_NAME.
		opsRunnerID = model.NewOpsLeaseToken()
	}
	return opsRunnerID
}

func RegisterOpsMonitorPeriodicTasks() {
	RegisterPeriodicSystemTaskCallback(PeriodicSystemTaskCallback{
		Name: "ops_alert_evaluate", Interval: OpsMonitorEvaluateInterval,
		Enabled: func() bool { return common.IsMasterNode && model.DB != nil },
		Run: func(ctx context.Context) {
			now := common.GetTimestamp()
			if _, err := EvaluateOpsAlertRules(ctx, now); err != nil {
				common.SysError(common.LogText("ops alert evaluation failed: %s", err.Error()))
			}
			if _, _, err := DispatchDueOpsAlertNotifications(ctx, opsPeriodicRunnerID(), common.GetTimestamp()); err != nil {
				common.SysError(common.LogText("ops alert notification dispatch failed: %s", err.Error()))
			}
		},
	})
	RegisterPeriodicSystemTaskCallback(PeriodicSystemTaskCallback{
		Name: "ops_report_digest", Interval: OpsMonitorReportInterval,
		Enabled: func() bool { return common.IsMasterNode && model.DB != nil },
		Run: func(ctx context.Context) {
			now := common.GetTimestamp()
			if _, err := ScheduleOpsDigest(ctx, now); err != nil {
				common.SysError(common.LogText("ops digest schedule failed: %s", err.Error()))
			}
			if _, err := DispatchDueOpsDigests(ctx, common.GetTimestamp()); err != nil {
				common.SysError(common.LogText("ops digest dispatch failed: %s", err.Error()))
			}
		},
	})
	RegisterPeriodicSystemTaskCallback(PeriodicSystemTaskCallback{
		Name: "ops_history_purge", Interval: OpsMonitorPurgeInterval,
		Enabled: func() bool { return common.IsMasterNode && model.DB != nil },
		Run: func(ctx context.Context) {
			if _, err := PurgeOpsMonitorHistory(ctx, common.GetTimestamp()); err != nil {
				common.SysError(common.LogText("ops history purge failed: %s", err.Error()))
			}
		},
	})
}

// OpsMonitorErrorText maps model/service errors into a stable admin message.
func OpsMonitorErrorText(err error) (int, string) {
	switch {
	case err == nil:
		return http.StatusOK, ""
	case errors.Is(err, model.ErrOpsInput):
		return http.StatusBadRequest, "Invalid parameters"
	default:
		return http.StatusInternalServerError, "Ops monitor operation failed"
	}
}
