package service

import (
	"context"
	"fmt"
	"math"
	"slices"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/model"
)

const (
	rankingCacheTTL         = 5 * time.Minute
	rankingLeaderboardLimit = 20
	rankingHistoryLimit     = 10
	rankingVendorLimit      = 5
	rankingMoverLimit       = 6
	rankingOthersLabel      = "Others"
	rankingUnknownVendor    = "Unknown"
	rankingRefreshTimeout   = 20 * time.Second
)

type RankingsResponse struct {
	Totals             RankingTokenTotals                `json:"totals"`
	Models             []RankedModel                     `json:"models"`
	Vendors            []RankedVendor                    `json:"vendors"`
	TopMovers          []RankingMover                    `json:"top_movers"`
	TopDroppers        []RankingMover                    `json:"top_droppers"`
	ModelsHistory      ModelHistorySeries                `json:"models_history"`
	VendorShareHistory VendorShareSeries                 `json:"vendor_share_history"`
	Coverage           model.UsageStatisticsCoverageView `json:"-"`
	PreviousCoverage   model.UsageStatisticsCoverageView `json:"-"`
}

type RankingTokenTotals struct {
	TotalTokens         int64 `json:"total_tokens"`
	CacheReadTokens     int64 `json:"cache_read_tokens"`
	CacheCreationTokens int64 `json:"cache_creation_tokens"`
}

type RankedModel struct {
	Rank                int     `json:"rank"`
	PreviousRank        *int    `json:"previous_rank,omitempty"`
	ModelName           string  `json:"model_name"`
	Vendor              string  `json:"vendor"`
	VendorIcon          string  `json:"vendor_icon,omitempty"`
	Category            string  `json:"category"`
	TotalTokens         int64   `json:"total_tokens"`
	CacheReadTokens     int64   `json:"cache_read_tokens"`
	CacheCreationTokens int64   `json:"cache_creation_tokens"`
	Share               float64 `json:"share"`
	GrowthPct           float64 `json:"growth_pct"`
}

type RankedVendor struct {
	Rank                int     `json:"rank"`
	Vendor              string  `json:"vendor"`
	VendorIcon          string  `json:"vendor_icon,omitempty"`
	TotalTokens         int64   `json:"total_tokens"`
	CacheReadTokens     int64   `json:"cache_read_tokens"`
	CacheCreationTokens int64   `json:"cache_creation_tokens"`
	Share               float64 `json:"share"`
	GrowthPct           float64 `json:"growth_pct"`
	ModelsCount         int     `json:"models_count"`
	TopModel            string  `json:"top_model"`
}

type RankingMover struct {
	ModelName   string  `json:"model_name"`
	Vendor      string  `json:"vendor"`
	VendorIcon  string  `json:"vendor_icon,omitempty"`
	RankDelta   int     `json:"rank_delta"`
	CurrentRank int     `json:"current_rank"`
	GrowthPct   float64 `json:"growth_pct"`
}

type ModelHistoryPoint struct {
	Ts     string `json:"ts"`
	Label  string `json:"label"`
	Model  string `json:"model"`
	Vendor string `json:"vendor"`
	Tokens int64  `json:"tokens"`
}

type ModelHistoryModel struct {
	Name   string `json:"name"`
	Vendor string `json:"vendor"`
	Total  int64  `json:"total"`
}

type ModelHistorySeries struct {
	Points  []ModelHistoryPoint `json:"points"`
	Models  []ModelHistoryModel `json:"models"`
	Buckets int                 `json:"buckets"`
}

type VendorSharePoint struct {
	Ts     string  `json:"ts"`
	Label  string  `json:"label"`
	Vendor string  `json:"vendor"`
	Share  float64 `json:"share"`
	Tokens int64   `json:"tokens"`
}

type VendorShareVendor struct {
	Name  string  `json:"name"`
	Total int64   `json:"total"`
	Share float64 `json:"share"`
}

type VendorShareSeries struct {
	Points  []VendorSharePoint  `json:"points"`
	Vendors []VendorShareVendor `json:"vendors"`
	Buckets int                 `json:"buckets"`
}

type rankingPeriodConfig struct {
	id          string
	duration    time.Duration
	bucketSize  int64
	labelLayout string
	hasPrevious bool
	calendar    bool
	location    *time.Location
}

type rankingCacheItem struct {
	expiresAt time.Time
	data      *RankingsResponse
}

type rankingModelMeta struct {
	vendor     string
	vendorIcon string
}

type vendorAggregate struct {
	name                string
	icon                string
	totalTokens         int64
	cacheReadTokens     int64
	cacheCreationTokens int64
	previousTokens      int64
	models              map[string]struct{}
	topModel            string
	topModelTokens      int64
}

var (
	rankingCacheMu sync.Mutex
	rankingCache   = map[string]rankingCacheItem{}
	// rankingRefreshFlight holds the background rebuild of an expired entry
	// (stale-while-revalidate), so foreground readers and the prewarm tick
	// never stack duplicate rebuilds for one key.
	rankingRefreshMu     sync.Mutex
	rankingRefreshFlight = map[string]*rankingRefresh{}
)

type rankingRefresh struct {
	done chan struct{}
}

// acquireRankingRefresh reports whether the caller must build the snapshot. A
// caller that finds no flight registers one and becomes the owner; a caller
// that finds a running flight waits for its result, so two simultaneous
// builds cannot publish different snapshots and let the slower loser win.
func acquireRankingRefresh(ctx context.Context, cacheKey string) (data *RankingsResponse, owned bool, err error) {
	for {
		rankingRefreshMu.Lock()
		flight, running := rankingRefreshFlight[cacheKey]
		if !running {
			rankingRefreshFlight[cacheKey] = &rankingRefresh{done: make(chan struct{})}
			rankingRefreshMu.Unlock()
			return nil, true, nil
		}
		rankingRefreshMu.Unlock()
		select {
		case <-flight.done:
			rankingCacheMu.Lock()
			item, ok := rankingCache[cacheKey]
			rankingCacheMu.Unlock()
			if ok {
				return item.data, false, nil
			}
			// The owner's build failed and published nothing: this caller
			// retries it as the new owner.
		case <-ctx.Done():
			return nil, false, ctx.Err()
		}
	}
}

// releaseRankingRefresh ends the owner's flight and wakes its waiters.
func releaseRankingRefresh(cacheKey string) {
	rankingRefreshMu.Lock()
	flight := rankingRefreshFlight[cacheKey]
	delete(rankingRefreshFlight, cacheKey)
	rankingRefreshMu.Unlock()
	if flight != nil {
		close(flight.done)
	}
}

// rankingRefreshKey builds the cache identity for one period. The installed
// reader lineage digest is part of the key so a verified cutover cannot serve
// the pre-cutover quota_data snapshot for the full TTL.
func rankingRefreshKey(ctx context.Context, config rankingPeriodConfig, now time.Time) (string, error) {
	lineage, err := model.GetUsageReadLineage(ctx)
	if err != nil {
		return "", err
	}
	startTime, _ := rankingTimeRange(config, now)
	location := config.location
	if location == nil {
		location = time.Local
	}
	cacheRange := ""
	if config.calendar {
		cacheRange = fmt.Sprintf(":%d", startTime)
	}
	return fmt.Sprintf("%s:%s%s:%s", config.id, location.String(), cacheRange, lineage.LineageDigest), nil
}

// refreshRankingsSnapshotAsync runs one background rebuild per cache key. The
// flight marker is shared with concurrent readers, so a slow refresh cannot
// trigger duplicate rebuilds. A failed rebuild leaves the stale snapshot in
// place for the next reader to retry.
func refreshRankingsSnapshotAsync(config rankingPeriodConfig, cacheKey string, now time.Time) {
	rankingRefreshMu.Lock()
	if _, running := rankingRefreshFlight[cacheKey]; running {
		rankingRefreshMu.Unlock()
		return
	}
	flight := &rankingRefresh{done: make(chan struct{})}
	rankingRefreshFlight[cacheKey] = flight
	rankingRefreshMu.Unlock()

	go func() {
		defer func() {
			releaseRankingRefresh(cacheKey)
		}()
		// Background refreshes are bounded; a stuck query cannot hold the
		// flight forever and block later requests from rebuilding.
		ctx, cancel := context.WithTimeout(context.Background(), rankingRefreshTimeout)
		defer cancel()
		data, err := rankingSnapshotBuilder(ctx, config, now)
		if err != nil {
			return
		}
		publishRankingSnapshot(config, cacheKey, data)
	}()
}

// publishRankingSnapshot stores one finished snapshot and bumps the version of
// the default period, so a fingerprint changes only when its payload changes.
func publishRankingSnapshot(config rankingPeriodConfig, cacheKey string, data *RankingsResponse) {
	rankingCacheMu.Lock()
	rankingCache[cacheKey] = rankingCacheItem{expiresAt: time.Now().Add(rankingCacheTTL), data: data}
	rankingCacheMu.Unlock()
	if config.id == rankingPrewarmPeriod {
		rankingSnapshotVersion.Add(1)
	}
}

// rankingSnapshotBuilder is the data loader behind one snapshot. Tests replace
// it to control latency without a database; production reads the model.
var rankingSnapshotBuilder = buildRankingsSnapshot

// The default period is refreshed ahead of demand. It is a cache warmer, not
// a database poller: one tick refreshes at most that single period, and a
// still-fresh snapshot skips the rebuild entirely.
const (
	rankingPrewarmPeriod   = "rolling_7d"
	rankingPrewarmInterval = 4 * time.Minute
	rankingPrewarmDelay    = 3 * time.Second
)

var (
	rankingPrewarmOnce     sync.Once
	rankingSnapshotVersion atomic.Uint64
)

// StartRankingsPrewarm warms the default rolling_7d snapshot shortly after
// startup and then on one low-frequency tick, so the first visitor never pays
// for the full aggregation. Failures leave the previous snapshot in place.
func StartRankingsPrewarm() {
	rankingPrewarmOnce.Do(func() {
		go func() {
			timer := time.NewTimer(rankingPrewarmDelay)
			defer timer.Stop()
			for {
				<-timer.C
				prewarmRankingsSnapshot()
				timer.Reset(rankingPrewarmInterval)
			}
		}()
	})
}

func prewarmRankingsSnapshot() {
	config, err := rankingConfig(rankingPrewarmPeriod)
	if err != nil {
		return
	}
	now := time.Now()
	cacheKey, err := rankingRefreshKey(context.Background(), config, now)
	if err != nil {
		return
	}
	rankingCacheMu.Lock()
	item, cached := rankingCache[cacheKey]
	rankingCacheMu.Unlock()
	if cached && now.Before(item.expiresAt) {
		return
	}
	_, _ = GetRankingsSnapshot(context.Background(), rankingPrewarmPeriod)
}

// GetRankingsSnapshot returns the cached snapshot for a period. A warm entry
// is served directly; an expired entry is served immediately while one
// background rebuild runs; a cold entry is built once per key and shared by
// concurrent callers, so a slow refresh never causes duplicate work.
func GetRankingsSnapshot(ctx context.Context, period string) (*RankingsResponse, error) {
	config, err := rankingConfig(period)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	cacheKey, err := rankingRefreshKey(ctx, config, now)
	if err != nil {
		return nil, err
	}

	rankingCacheMu.Lock()
	item, cached := rankingCache[cacheKey]
	rankingCacheMu.Unlock()
	if cached {
		if now.Before(item.expiresAt) {
			return item.data, nil
		}
		// Stale-while-revalidate: return the previous snapshot immediately and
		// rebuild it in the background, so a TTL boundary never blocks the page.
		refreshRankingsSnapshotAsync(config, cacheKey, now)
		return item.data, nil
	}

	// A concurrent cold caller shares one build; the owner publishes, waiters
	// reuse the published snapshot and never start a second build.
	data, owned, waitErr := acquireRankingRefresh(ctx, cacheKey)
	if waitErr != nil || !owned {
		return data, waitErr
	}

	data, buildErr := rankingSnapshotBuilder(ctx, config, now)
	if buildErr == nil {
		publishRankingSnapshot(config, cacheKey, data)
	}
	releaseRankingRefresh(cacheKey)
	return data, buildErr
}

// RankingTimeRange is the resolved [start, end] window for a ranking period.
// Invalid is true when the period is not a supported value; callers then reject
// the request instead of silently falling back.
type RankingTimeRange struct {
	Start   int64
	End     int64
	Invalid bool
}

// RankingPeriodRange resolves the time window for a ranking period using the
// same period definitions as the rankings snapshot, so the model usage drawer
// and the rankings page agree on what "week" means.
func RankingPeriodRange(period string) RankingTimeRange {
	config, err := rankingConfig(period)
	if err != nil {
		return RankingTimeRange{Invalid: true}
	}
	start, end := rankingTimeRange(config, time.Now())
	return RankingTimeRange{Start: start, End: end}
}

func rankingConfig(period string) (rankingPeriodConfig, error) {
	location := time.Local
	switch period {
	case "", "rolling_7d", "week":
		return rankingPeriodConfig{id: "rolling_7d", duration: 7 * 24 * time.Hour, bucketSize: 24 * 3600, labelLayout: "Jan 2", hasPrevious: true, location: location}, nil
	case "rolling_24h", "today":
		return rankingPeriodConfig{id: "rolling_24h", duration: 24 * time.Hour, bucketSize: 3600, labelLayout: "15:04", hasPrevious: true, location: location}, nil
	case "rolling_30d", "month":
		return rankingPeriodConfig{id: "rolling_30d", duration: 30 * 24 * time.Hour, bucketSize: 24 * 3600, labelLayout: "Jan 2", hasPrevious: true, location: location}, nil
	case "rolling_365d", "year":
		return rankingPeriodConfig{id: "rolling_365d", duration: 365 * 24 * time.Hour, bucketSize: 7 * 24 * 3600, labelLayout: "Jan 2", hasPrevious: true, location: location}, nil
	case "calendar_today":
		return rankingPeriodConfig{id: "calendar_today", bucketSize: 3600, labelLayout: "15:04", hasPrevious: true, calendar: true, location: location}, nil
	case "calendar_week":
		return rankingPeriodConfig{id: "calendar_week", bucketSize: 24 * 3600, labelLayout: "Jan 2", hasPrevious: true, calendar: true, location: location}, nil
	case "calendar_month":
		return rankingPeriodConfig{id: "calendar_month", bucketSize: 24 * 3600, labelLayout: "Jan 2", hasPrevious: true, calendar: true, location: location}, nil
	case "calendar_year":
		return rankingPeriodConfig{id: "calendar_year", bucketSize: 7 * 24 * 3600, labelLayout: "Jan 2", hasPrevious: true, calendar: true, location: location}, nil
	case "all":
		return rankingPeriodConfig{id: "all", bucketSize: 7 * 24 * 3600, labelLayout: "Jan 2, 2006", hasPrevious: false, location: location}, nil
	default:
		return rankingPeriodConfig{}, fmt.Errorf("invalid ranking period: %s", period)
	}
}

func buildRankingsSnapshot(ctx context.Context, config rankingPeriodConfig, now time.Time) (*RankingsResponse, error) {
	startTime, endTime := rankingTimeRange(config, now)
	coverage, err := model.GetRankingUsageCoverage(ctx, startTime, endTime)
	if err != nil {
		return nil, err
	}
	var bucketStarts []int64
	switch config.id {
	case "calendar_today":
		// Count elapsed hours from local midnight, including repeated hours.
		for start := startTime; start <= endTime; start += config.bucketSize {
			bucketStarts = append(bucketStarts, start)
		}
	case "calendar_week", "calendar_month", "calendar_year":
		location := config.location
		if location == nil {
			location = time.Local
		}
		// Walk civil dates, since local days can be shorter or longer than 24h.
		year, month, date := time.Unix(startTime, 0).In(location).Date()
		day := time.Date(year, month, date, 0, 0, 0, 0, time.UTC)
		bucketStarts = append(bucketStarts, startTime)
		step := 1
		if config.id == "calendar_year" {
			// Keep the partial first week in this year. Later weeks start on Monday.
			daysSinceMonday := (int(day.Weekday()) + 6) % 7
			day = day.AddDate(0, 0, -daysSinceMonday)
			step = 7
		}
		for day = day.AddDate(0, 0, step); ; day = day.AddDate(0, 0, step) {
			start := rankingCalendarDayStart(day, location).Unix()
			if start > endTime {
				break
			}
			if start > bucketStarts[len(bucketStarts)-1] {
				bucketStarts = append(bucketStarts, start)
			}
		}
	}

	// Every part below reads the same immutable period window independently, so
	// they run together: one request costs the slowest query instead of the sum.
	// Errors are collected in a fixed order, so the reported failure never
	// depends on goroutine scheduling.
	var (
		currentTotals    []model.RankingQuotaTotal
		currentBuckets   []model.RankingQuotaBucket
		previousTotals   []model.RankingQuotaTotal
		previousCoverage model.UsageStatisticsCoverageView
		errs             [4]error
	)
	previousCoverage = model.UsageStatisticsCoverageView{
		Coverage: model.UsageCoveragePartial, HistoricalCoverage: model.UsageCoverageUnknown,
		LiveCoverage: model.UsageCoveragePartial,
	}
	previousStart, previousEnd := previousRankingTimeRange(config, startTime)
	var wg sync.WaitGroup
	wg.Go(func() { currentTotals, errs[0] = model.GetRankingQuotaTotals(startTime, endTime) })
	wg.Go(func() {
		currentBuckets, errs[1] = model.GetRankingQuotaBuckets(startTime, endTime, config.bucketSize, bucketStarts...)
	})
	if config.hasPrevious {
		wg.Go(func() { previousCoverage, errs[2] = model.GetRankingUsageCoverage(ctx, previousStart, previousEnd) })
		wg.Go(func() { previousTotals, errs[3] = model.GetRankingQuotaTotals(previousStart, previousEnd) })
	}
	wg.Wait()
	for _, partErr := range errs {
		if partErr != nil {
			return nil, partErr
		}
	}

	meta := buildRankingModelMeta()
	totals := sumRankingTokens(currentTotals)
	totalTokens := totals.TotalTokens
	previousRankByModel := rankingRankMap(previousTotals)
	previousTokensByModel := rankingTokenMap(previousTotals)

	rankedModels := buildRankedModels(currentTotals, totalTokens, previousRankByModel, previousTokensByModel, meta, config.hasPrevious)
	vendors := buildRankedVendors(currentTotals, previousTotals, totalTokens, meta, config.hasPrevious)
	modelHistory := buildModelHistory(currentBuckets, currentTotals, meta, config)
	vendorHistory := buildVendorShareHistory(currentBuckets, vendors, totalTokens, meta, config)
	movers, droppers := buildRankingMovers(rankedModels)

	return &RankingsResponse{
		Totals:             totals,
		Models:             limitRankedModels(rankedModels, rankingLeaderboardLimit),
		Vendors:            vendors,
		TopMovers:          movers,
		TopDroppers:        droppers,
		ModelsHistory:      modelHistory,
		VendorShareHistory: vendorHistory,
		Coverage:           coverage,
		PreviousCoverage:   previousCoverage,
	}, nil
}

func rankingTimeRange(config rankingPeriodConfig, now time.Time) (int64, int64) {
	endTime := now.Unix()
	if config.calendar {
		location := config.location
		if location == nil {
			location = time.Local
		}
		localNow := now.In(location)
		// Select the civil date before resolving its first valid instant. A
		// skipped midnight must not change the weekday used to find Monday.
		day := time.Date(localNow.Year(), localNow.Month(), localNow.Day(), 0, 0, 0, 0, time.UTC)
		switch config.id {
		case "calendar_week":
			daysSinceMonday := (int(localNow.Weekday()) + 6) % 7
			day = day.AddDate(0, 0, -daysSinceMonday)
		case "calendar_month":
			day = time.Date(localNow.Year(), localNow.Month(), 1, 0, 0, 0, 0, time.UTC)
		case "calendar_year":
			day = time.Date(localNow.Year(), time.January, 1, 0, 0, 0, 0, time.UTC)
		}
		return rankingCalendarDayStart(day, location).Unix(), endTime
	}
	if config.duration <= 0 {
		return 0, endTime
	}
	return now.Add(-config.duration).Unix(), endTime
}

// rankingCalendarDayStart chooses the first valid instant of a civil date,
// including a skipped or repeated midnight. time.Date alone can choose either
// side of an offset transition. ZoneBounds lets both offsets be considered
// without assuming that every local day starts at an unambiguous 00:00.
func rankingCalendarDayStart(day time.Time, location *time.Location) time.Time {
	year, month, date := day.Date()
	midnight := time.Date(year, month, date, 0, 0, 0, 0, time.UTC)
	var first time.Time
	for instant := midnight.Add(-24 * time.Hour).In(location); !instant.After(midnight.Add(24 * time.Hour)); {
		_, offset := instant.Zone()
		zoneStart, zoneEnd := instant.ZoneBounds()
		candidate := midnight.Add(-time.Duration(offset) * time.Second)
		if candidate.Before(zoneStart) {
			candidate = zoneStart
		}
		local := candidate.In(location)
		if local.Year() == year && local.Month() == month && local.Day() == date &&
			(zoneEnd.IsZero() || candidate.Before(zoneEnd)) && (first.IsZero() || candidate.Before(first)) {
			first = candidate
		}
		if zoneEnd.IsZero() {
			break
		}
		instant = zoneEnd.In(location)
	}
	if first.IsZero() {
		return time.Date(year, month, date, 0, 0, 0, 0, location)
	}
	return first
}

func previousRankingTimeRange(config rankingPeriodConfig, currentStart int64) (int64, int64) {
	if config.calendar {
		location := config.location
		if location == nil {
			location = time.Local
		}
		current := time.Unix(currentStart, 0).In(location)
		day := time.Date(current.Year(), current.Month(), current.Day(), 0, 0, 0, 0, time.UTC)
		switch config.id {
		case "calendar_today":
			day = day.AddDate(0, 0, -1)
		case "calendar_week":
			day = day.AddDate(0, 0, -7)
		case "calendar_month":
			day = day.AddDate(0, -1, 0)
		case "calendar_year":
			day = day.AddDate(-1, 0, 0)
		}
		return rankingCalendarDayStart(day, location).Unix(), currentStart - 1
	}
	previousEnd := currentStart - 1
	previousStart := time.Unix(currentStart, 0).Add(-config.duration).Unix()
	return previousStart, previousEnd
}

func buildRankingModelMeta() map[string]rankingModelMeta {
	vendorByID := make(map[int]model.PricingVendor)
	for _, vendor := range model.GetVendors() {
		vendorByID[vendor.ID] = vendor
	}

	meta := make(map[string]rankingModelMeta)
	for _, pricing := range model.GetPricing() {
		item := rankingModelMeta{vendor: rankingUnknownVendor}
		if vendor, ok := vendorByID[pricing.VendorID]; ok {
			item.vendor = vendor.Name
			item.vendorIcon = vendor.Icon
		} else if pricing.OwnerBy != "" {
			item.vendor = pricing.OwnerBy
		}
		meta[pricing.ModelName] = item
	}
	return meta
}

func modelMeta(modelName string, meta map[string]rankingModelMeta) rankingModelMeta {
	if item, ok := meta[modelName]; ok && item.vendor != "" {
		return item
	}
	return rankingModelMeta{vendor: rankingUnknownVendor}
}

func buildRankedModels(totals []model.RankingQuotaTotal, totalTokens int64, previousRanks map[string]int, previousTokens map[string]int64, meta map[string]rankingModelMeta, showGrowth bool) []RankedModel {
	rows := make([]RankedModel, 0, len(totals))
	for idx, item := range totals {
		modelMeta := modelMeta(item.ModelName, meta)
		var previousRank *int
		if rank, ok := previousRanks[item.ModelName]; ok {
			rankCopy := rank
			previousRank = &rankCopy
		}
		growth := 0.0
		if showGrowth {
			growth = rankingGrowthPct(item.TotalTokens, previousTokens[item.ModelName])
		}
		rows = append(rows, RankedModel{
			Rank:                idx + 1,
			PreviousRank:        previousRank,
			ModelName:           item.ModelName,
			Vendor:              modelMeta.vendor,
			VendorIcon:          modelMeta.vendorIcon,
			Category:            "all",
			TotalTokens:         item.TotalTokens,
			CacheReadTokens:     item.CacheReadTokens,
			CacheCreationTokens: item.CacheCreationTokens,
			Share:               rankingShare(item.TotalTokens, totalTokens),
			GrowthPct:           growth,
		})
	}
	return rows
}

func buildRankedVendors(currentTotals []model.RankingQuotaTotal, previousTotals []model.RankingQuotaTotal, totalTokens int64, meta map[string]rankingModelMeta, showGrowth bool) []RankedVendor {
	aggregates := make(map[string]*vendorAggregate)
	for _, item := range currentTotals {
		modelMeta := modelMeta(item.ModelName, meta)
		agg := ensureVendorAggregate(aggregates, modelMeta)
		agg.totalTokens += item.TotalTokens
		agg.cacheReadTokens += item.CacheReadTokens
		agg.cacheCreationTokens += item.CacheCreationTokens
		agg.models[item.ModelName] = struct{}{}
		if item.TotalTokens > agg.topModelTokens {
			agg.topModel = item.ModelName
			agg.topModelTokens = item.TotalTokens
		}
	}
	for _, item := range previousTotals {
		modelMeta := modelMeta(item.ModelName, meta)
		agg := ensureVendorAggregate(aggregates, modelMeta)
		agg.previousTokens += item.TotalTokens
	}

	rows := make([]RankedVendor, 0, len(aggregates))
	for _, agg := range aggregates {
		if agg.totalTokens <= 0 {
			continue
		}
		growth := 0.0
		if showGrowth {
			growth = rankingGrowthPct(agg.totalTokens, agg.previousTokens)
		}
		rows = append(rows, RankedVendor{
			Vendor:              agg.name,
			VendorIcon:          agg.icon,
			TotalTokens:         agg.totalTokens,
			CacheReadTokens:     agg.cacheReadTokens,
			CacheCreationTokens: agg.cacheCreationTokens,
			Share:               rankingShare(agg.totalTokens, totalTokens),
			GrowthPct:           growth,
			ModelsCount:         len(agg.models),
			TopModel:            agg.topModel,
		})
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].TotalTokens == rows[j].TotalTokens {
			return rows[i].Vendor < rows[j].Vendor
		}
		return rows[i].TotalTokens > rows[j].TotalTokens
	})
	for idx := range rows {
		rows[idx].Rank = idx + 1
	}
	return rows
}

func ensureVendorAggregate(aggregates map[string]*vendorAggregate, meta rankingModelMeta) *vendorAggregate {
	name := meta.vendor
	if name == "" {
		name = rankingUnknownVendor
	}
	agg, ok := aggregates[name]
	if !ok {
		agg = &vendorAggregate{
			name:   name,
			icon:   meta.vendorIcon,
			models: make(map[string]struct{}),
		}
		aggregates[name] = agg
	}
	if agg.icon == "" && meta.vendorIcon != "" {
		agg.icon = meta.vendorIcon
	}
	return agg
}

func buildModelHistory(buckets []model.RankingQuotaBucket, totals []model.RankingQuotaTotal, meta map[string]rankingModelMeta, config rankingPeriodConfig) ModelHistorySeries {
	topModels := make(map[string]struct{})
	models := make([]ModelHistoryModel, 0, minInt(len(totals), rankingHistoryLimit)+1)
	otherTotal := int64(0)
	for idx, item := range totals {
		if idx < rankingHistoryLimit {
			topModels[item.ModelName] = struct{}{}
			modelMeta := modelMeta(item.ModelName, meta)
			models = append(models, ModelHistoryModel{Name: item.ModelName, Vendor: modelMeta.vendor, Total: item.TotalTokens})
			continue
		}
		otherTotal += item.TotalTokens
	}
	if otherTotal > 0 {
		models = append(models, ModelHistoryModel{Name: rankingOthersLabel, Vendor: "Various", Total: otherTotal})
	}

	bucketSet := make(map[int64]struct{})
	tokensByBucketAndModel := make(map[int64]map[string]int64)
	for _, item := range buckets {
		modelName := item.ModelName
		if _, ok := topModels[modelName]; !ok {
			modelName = rankingOthersLabel
		}
		bucketSet[item.Bucket] = struct{}{}
		if _, ok := tokensByBucketAndModel[item.Bucket]; !ok {
			tokensByBucketAndModel[item.Bucket] = make(map[string]int64)
		}
		tokensByBucketAndModel[item.Bucket][modelName] += item.Tokens
	}

	sortedBuckets := sortedRankingBuckets(bucketSet)
	points := make([]ModelHistoryPoint, 0, len(sortedBuckets)*len(models))
	for _, bucket := range sortedBuckets {
		for _, historyModel := range models {
			tokens := tokensByBucketAndModel[bucket][historyModel.Name]
			if tokens <= 0 {
				continue
			}
			points = append(points, ModelHistoryPoint{
				Ts:     rankingBucketTs(bucket),
				Label:  rankingBucketLabel(bucket, config),
				Model:  historyModel.Name,
				Vendor: historyModel.Vendor,
				Tokens: tokens,
			})
		}
	}

	return ModelHistorySeries{
		Points:  points,
		Models:  models,
		Buckets: len(sortedBuckets),
	}
}

func buildVendorShareHistory(buckets []model.RankingQuotaBucket, vendors []RankedVendor, totalTokens int64, meta map[string]rankingModelMeta, config rankingPeriodConfig) VendorShareSeries {
	topVendors := make(map[string]struct{})
	vendorRows := make([]VendorShareVendor, 0, minInt(len(vendors), rankingVendorLimit)+1)
	otherTotal := int64(0)
	for idx, vendor := range vendors {
		if idx < rankingVendorLimit {
			topVendors[vendor.Vendor] = struct{}{}
			vendorRows = append(vendorRows, VendorShareVendor{Name: vendor.Vendor, Total: vendor.TotalTokens, Share: vendor.Share})
			continue
		}
		otherTotal += vendor.TotalTokens
	}
	if otherTotal > 0 {
		vendorRows = append(vendorRows, VendorShareVendor{Name: rankingOthersLabel, Total: otherTotal, Share: rankingShare(otherTotal, totalTokens)})
	}

	bucketSet := make(map[int64]struct{})
	tokensByBucketAndVendor := make(map[int64]map[string]int64)
	totalsByBucket := make(map[int64]int64)
	for _, item := range buckets {
		modelMeta := modelMeta(item.ModelName, meta)
		vendorName := modelMeta.vendor
		if _, ok := topVendors[vendorName]; !ok {
			vendorName = rankingOthersLabel
		}
		bucketSet[item.Bucket] = struct{}{}
		if _, ok := tokensByBucketAndVendor[item.Bucket]; !ok {
			tokensByBucketAndVendor[item.Bucket] = make(map[string]int64)
		}
		tokensByBucketAndVendor[item.Bucket][vendorName] += item.Tokens
		totalsByBucket[item.Bucket] += item.Tokens
	}

	sortedBuckets := sortedRankingBuckets(bucketSet)
	points := make([]VendorSharePoint, 0, len(sortedBuckets)*len(vendorRows))
	for _, bucket := range sortedBuckets {
		for _, vendor := range vendorRows {
			tokens := tokensByBucketAndVendor[bucket][vendor.Name]
			if tokens <= 0 {
				continue
			}
			points = append(points, VendorSharePoint{
				Ts:     rankingBucketTs(bucket),
				Label:  rankingBucketLabel(bucket, config),
				Vendor: vendor.Name,
				Share:  rankingShare(tokens, totalsByBucket[bucket]),
				Tokens: tokens,
			})
		}
	}

	return VendorShareSeries{
		Points:  points,
		Vendors: vendorRows,
		Buckets: len(sortedBuckets),
	}
}

func buildRankingMovers(models []RankedModel) ([]RankingMover, []RankingMover) {
	movers := make([]RankingMover, 0)
	droppers := make([]RankingMover, 0)
	for _, item := range models {
		if item.PreviousRank == nil {
			continue
		}
		delta := *item.PreviousRank - item.Rank
		if delta == 0 {
			continue
		}
		row := RankingMover{
			ModelName:   item.ModelName,
			Vendor:      item.Vendor,
			VendorIcon:  item.VendorIcon,
			RankDelta:   delta,
			CurrentRank: item.Rank,
			GrowthPct:   item.GrowthPct,
		}
		if delta > 0 {
			movers = append(movers, row)
		} else {
			droppers = append(droppers, row)
		}
	}
	sort.Slice(movers, func(i, j int) bool {
		if movers[i].RankDelta == movers[j].RankDelta {
			return movers[i].GrowthPct > movers[j].GrowthPct
		}
		return movers[i].RankDelta > movers[j].RankDelta
	})
	sort.Slice(droppers, func(i, j int) bool {
		if droppers[i].RankDelta == droppers[j].RankDelta {
			return droppers[i].GrowthPct < droppers[j].GrowthPct
		}
		return droppers[i].RankDelta < droppers[j].RankDelta
	})
	return limitRankingMovers(movers, rankingMoverLimit), limitRankingMovers(droppers, rankingMoverLimit)
}

func sortedRankingBuckets(bucketSet map[int64]struct{}) []int64 {
	buckets := make([]int64, 0, len(bucketSet))
	for bucket := range bucketSet {
		buckets = append(buckets, bucket)
	}
	slices.Sort(buckets)
	return buckets
}

func rankingBucketTs(bucket int64) string {
	return time.Unix(bucket, 0).UTC().Format(time.RFC3339)
}

func rankingBucketLabel(bucket int64, config rankingPeriodConfig) string {
	location := config.location
	if location == nil {
		location = time.Local
	}
	local := time.Unix(bucket, 0).In(location)
	if config.id == "calendar_today" {
		// The chart uses the label as its category. Distinguish both instances
		// of a repeated hour without changing labels on ordinary days.
		for _, adjacent := range []time.Time{local.Add(-time.Hour), local.Add(time.Hour)} {
			if adjacent.Hour() == local.Hour() && adjacent.Minute() == local.Minute() {
				return local.Format("15:04 -07:00")
			}
		}
	}
	return local.Format(config.labelLayout)
}

func rankingRankMap(totals []model.RankingQuotaTotal) map[string]int {
	ranks := make(map[string]int, len(totals))
	for idx, item := range totals {
		ranks[item.ModelName] = idx + 1
	}
	return ranks
}

func rankingTokenMap(totals []model.RankingQuotaTotal) map[string]int64 {
	tokens := make(map[string]int64, len(totals))
	for _, item := range totals {
		tokens[item.ModelName] = item.TotalTokens
	}
	return tokens
}

func sumRankingTokens(totals []model.RankingQuotaTotal) RankingTokenTotals {
	var total RankingTokenTotals
	for _, item := range totals {
		total.TotalTokens += item.TotalTokens
		total.CacheReadTokens += item.CacheReadTokens
		total.CacheCreationTokens += item.CacheCreationTokens
	}
	return total
}

func rankingShare(value int64, total int64) float64 {
	if total <= 0 || value <= 0 {
		return 0
	}
	return roundRankingFloat(float64(value) / float64(total))
}

func rankingGrowthPct(current int64, previous int64) float64 {
	if previous <= 0 {
		if current > 0 {
			return 100
		}
		return 0
	}
	return roundRankingFloat((float64(current-previous) / float64(previous)) * 100)
}

func roundRankingFloat(value float64) float64 {
	return math.Round(value*10000) / 10000
}

func limitRankedModels(rows []RankedModel, limit int) []RankedModel {
	if limit <= 0 || len(rows) <= limit {
		return rows
	}
	return rows[:limit]
}

func limitRankingMovers(rows []RankingMover, limit int) []RankingMover {
	if limit <= 0 || len(rows) <= limit {
		return rows
	}
	return rows[:limit]
}

func minInt(a int, b int) int {
	if a < b {
		return a
	}
	return b
}
