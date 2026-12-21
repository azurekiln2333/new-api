package service

import (
	"context"
	"fmt"
	"math"
	"slices"
	"sort"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/go-redis/redis/v8"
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

// rankingCacheItem is one snapshot held by this node. ExpiresAt is the logical
// refresh boundary: past it the entry is stale but still serveable, while the
// data stays resident until Redis' retention bound drops it. The same item
// travels through Redis, so its JSON fields are the cross-node wire format;
// Coverage and PreviousCoverage are carried explicitly because RankingsResponse
// excludes them from its nested HTTP data payload.
type rankingCacheItem struct {
	ExpiresAt        int64                             `json:"expires_at"`
	Data             *RankingsResponse                 `json:"data"`
	Coverage         model.UsageStatisticsCoverageView `json:"coverage"`
	PreviousCoverage model.UsageStatisticsCoverageView `json:"previous_coverage"`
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
	rankingCacheMu     sync.Mutex
	rankingCache       = map[string]rankingCacheItem{}
	rankingWarmPeriods = map[string]bool{}
	// rankingRefreshFlight holds the background rebuild of an expired entry
	// (stale-while-revalidate), so foreground readers and the prewarm tick
	// never stack duplicate rebuilds for one key.
	rankingRefreshMu     sync.Mutex
	rankingRefreshFlight = map[string]*rankingRefresh{}
)

// rankingRedisKeyPrefix namespaces the shared snapshot and lock keys. The
// logical expiry travels inside the payload so a snapshot Redis returns without
// waiting on Redis' own eviction.
const rankingRedisKeyPrefix = "new-api:rankings"

// rankingRedisLockReleaseScript only deletes the lock this node owns, so a
// lease that expired and was retaken by another node is never released by us.
const rankingRedisLockReleaseScript = `
if redis.call('GET', KEYS[1]) == ARGV[1] then
  return redis.call('DEL', KEYS[1])
end
return 0`

// rankingRedisClient returns the shared client for one operation. Callers keep
// the pointer locally so a concurrent shutdown that clears common.RDB cannot
// turn a checked client into a nil dereference mid-command.
func rankingRedisClient() *redis.Client {
	return common.RDB
}

func rankingRedisCacheKey(cacheKey string) string {
	return rankingRedisKeyPrefix + ":snapshot:" + cacheKey
}

func rankingRedisLockKey(cacheKey string) string {
	return rankingRedisKeyPrefix + ":lock:" + cacheKey
}

// loadRankingSnapshotFromRedis reads and revives a cross-node snapshot. A
// missing key, a disabled Redis, or an undecodable payload all report absence so
// the caller rebuilds instead of failing the page.
func loadRankingSnapshotFromRedis(ctx context.Context, cacheKey string) (rankingCacheItem, bool) {
	client := rankingRedisClient()
	if client == nil {
		return rankingCacheItem{}, false
	}
	readCtx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	raw, err := client.Get(readCtx, rankingRedisCacheKey(cacheKey)).Bytes()
	if err != nil {
		return rankingCacheItem{}, false
	}
	var item rankingCacheItem
	if common.Unmarshal(raw, &item) != nil || item.Data == nil || item.ExpiresAt <= 0 {
		return rankingCacheItem{}, false
	}
	item.Data.Coverage = item.Coverage
	item.Data.PreviousCoverage = item.PreviousCoverage
	return item, true
}

// storeRankingSnapshotInRedis publishes one snapshot for every node. The
// retention window is longer than the logical refresh window so another node
// can serve a stale copy while this node rebuilds. Failures are not propagated:
// Redis is an accelerator, never a dependency of the rankings page.
func storeRankingSnapshotInRedis(cacheKey string, item rankingCacheItem) {
	client := rankingRedisClient()
	if client == nil {
		return
	}
	payload, err := common.Marshal(item)
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	_ = client.Set(ctx, rankingRedisCacheKey(cacheKey), payload, rankingRedisRetention).Err()
}

// acquireRankingRefreshLock lets exactly one node run a period's prewarm. The
// lease is short and self-expiring (no untimed drain barrier), so a node that
// dies mid-build never blocks the other nodes. A held lease and an unavailable
// Redis are different outcomes: the caller skips the rebuild only when another
// node owns the lease, and keeps working locally when Redis errored.
func acquireRankingRefreshLock(cacheKey string) (release func(), ok bool, err error) {
	client := rankingRedisClient()
	if client == nil {
		return nil, false, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	owner := common.GetRandomString(16)
	key := rankingRedisLockKey(cacheKey)
	acquired, err := client.SetNX(ctx, key, owner, rankingPrewarmLockTTL).Result()
	if err != nil {
		return nil, false, err
	}
	if !acquired {
		return nil, false, nil
	}
	return func() {
		releaseCtx, releaseCancel := context.WithTimeout(context.Background(), time.Second)
		defer releaseCancel()
		_ = client.Eval(releaseCtx, rankingRedisLockReleaseScript, []string{key}, owner).Err()
	}, true, nil
}

type rankingRefresh struct {
	done chan struct{}
	data *RankingsResponse
	err  error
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

// startRankingRefresh joins an active build for cacheKey or launches a single
// detached rebuild with a bounded timeout. Detaching from the first caller's
// request context prevents one cancelled browser navigation from aborting the
// shared rebuild for concurrent visitors and the cache itself. When
// skipEmptyCache is true (background startup prewarm), an empty snapshot is not
// cached so a brand-new server shows its first recorded usage immediately.
// When useSharedLease is true the rebuild claims the short Redis lease first, so
// the node that already refreshed the period elsewhere is not duplicated by the
// other nodes' stale-while-revalidate. A held lease skips the work; a Redis
// error falls back to a local rebuild.
func startRankingRefresh(config rankingPeriodConfig, cacheKey string, now time.Time, skipEmptyCache bool, useSharedLease bool) *rankingRefresh {
	rankingRefreshMu.Lock()
	if flight, running := rankingRefreshFlight[cacheKey]; running {
		rankingRefreshMu.Unlock()
		return flight
	}
	flight := &rankingRefresh{done: make(chan struct{})}
	rankingRefreshFlight[cacheKey] = flight
	rankingRefreshMu.Unlock()

	go func() {
		defer func() {
			rankingRefreshMu.Lock()
			if rankingRefreshFlight[cacheKey] == flight {
				delete(rankingRefreshFlight, cacheKey)
			}
			rankingRefreshMu.Unlock()
			close(flight.done)
		}()
		if useSharedLease {
			release, locked, lockErr := acquireRankingRefreshLock(cacheKey)
			if lockErr == nil && rankingRedisClient() != nil && !locked {
				return
			}
			if release != nil {
				defer release()
			}
		}
		refreshCtx, cancel := context.WithTimeout(context.Background(), rankingRefreshTimeout)
		defer cancel()
		data, err := rankingSnapshotBuilder(refreshCtx, config, now)
		flight.data = data
		flight.err = err
		if err == nil && (!skipEmptyCache || data.Totals.TotalTokens > 0 || len(data.Models) > 0) {
			publishRankingSnapshot(config.id, cacheKey, data)
		}
	}()

	return flight
}

// publishRankingSnapshot stores one finished snapshot in this node's memory and
// in the shared Redis cache, so the other nodes serve it immediately.
func publishRankingSnapshot(period, cacheKey string, data *RankingsResponse) {
	item := rankingCacheItem{
		ExpiresAt:        time.Now().Add(rankingCacheTTL).Unix(),
		Data:             data,
		Coverage:         data.Coverage,
		PreviousCoverage: data.PreviousCoverage,
	}
	rankingCacheMu.Lock()
	rankingCache[cacheKey] = item
	if period != "" {
		rankingWarmPeriods[period] = true
	}
	rankingCacheMu.Unlock()
	storeRankingSnapshotInRedis(cacheKey, item)
}

// rankingSnapshotBuilder is the data loader behind one snapshot. Tests replace
// it to control latency without a database; production reads the model.
var rankingSnapshotBuilder = buildRankingsSnapshot

// rankingPrewarmPeriods lists every period the page can request, in the order
// the prewarm walks them. They are the canonical ids, so each warm entry is
// addressable by every alias the request layer accepts.
var rankingPrewarmPeriods = []string{
	"calendar_today",
	"calendar_week",
	"calendar_month",
	"calendar_year",
	"rolling_24h",
	"rolling_7d",
	"rolling_30d",
	"rolling_365d",
	"all",
}

// The prewarm is a cache warmer, not a database poller: it never runs on the
// request path, it walks periods one at a time on a short-lived lease held by a
// single node, and a snapshot that is still fresh skips the rebuild entirely.
const (
	rankingPrewarmInterval = 5 * time.Minute
	rankingPrewarmLead     = 90 * time.Second
	rankingPrewarmDelay    = time.Second
	rankingPrewarmLockTTL  = 3 * time.Minute
	// rankingRedisRetention keeps a shared snapshot readable for cross-node
	// stale-while-revalidate long after its 5 minute logical refresh point.
	rankingRedisRetention = 2 * time.Hour
)

var rankingPrewarmOnce sync.Once

// StartRankingsPrewarm warms all ranking periods shortly after startup when
// historical data already exists, and then keeps warmed periods fresh every
// 5 minutes without pre-populating an unread cache on a brand-new server. Each
// tick claims a short Redis lease, so in a multi-node deployment one node
// rebuilds while the others keep serving the shared snapshot.
func StartRankingsPrewarm() {
	rankingPrewarmOnce.Do(func() {
		go func() {
			timer := time.NewTimer(rankingPrewarmDelay)
			defer timer.Stop()
			<-timer.C
			prewarmRankingsSnapshots(false)

			ticker := time.NewTicker(rankingPrewarmInterval)
			defer ticker.Stop()
			for range ticker.C {
				prewarmRankingsSnapshots(true)
			}
		}()
	})
}

// prewarmRankingsSnapshots refreshes canonical periods serially. Startup runs
// with onlyIfWarm=false so every period with existing data is warmed immediately;
// periodic ticks run with onlyIfWarm=true so previously warmed or visited
// periods stay fresh (including across midnight calendar rollovers) without
// caching unread periods on a brand-new server before the first visit.
func prewarmRankingsSnapshots(onlyIfWarm bool) {
	if model.DB == nil {
		return
	}
	for _, period := range rankingPrewarmPeriods {
		prewarmRankingsSnapshot(period, onlyIfWarm)
	}
}

func prewarmRankingsSnapshot(period string, onlyIfWarm bool) {
	config, err := rankingConfig(period)
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), rankingRefreshTimeout)
	defer cancel()
	now := time.Now()
	cacheKey, err := rankingRefreshKey(ctx, config, now)
	if err != nil {
		return
	}

	// Treat an entry within the prewarm lead as stale here: another node may have
	// already refreshed the period into Redis, and consulting it keeps this node
	// from rebuilding the same aggregation a second time.
	item, cached := cachedRankingSnapshot(ctx, config.id, cacheKey, now, rankingPrewarmLead)
	if onlyIfWarm && !cached && !isRankingPeriodWarm(config.id) {
		return
	}
	if cached && item.ExpiresAt-now.Unix() > int64(rankingPrewarmLead/time.Second) {
		return
	}

	// A shared lease keeps the rebuild on one node; a node without Redis falls
	// back to its own memory flight below. A lease miss is not an error: the
	// holder of that lease is already refreshing this period. A Redis error is a
	// different case: this node still rebuilds so a Redis blip cannot freeze the
	// prewarm everywhere.
	release, locked, lockErr := acquireRankingRefreshLock(cacheKey)
	if lockErr == nil && rankingRedisClient() != nil && !locked {
		return
	}
	if release != nil {
		defer release()
	}
	flight := startRankingRefresh(config, cacheKey, now, true, false)
	select {
	case <-flight.done:
	case <-ctx.Done():
	}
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

	item, cached := cachedRankingSnapshot(ctx, config.id, cacheKey, now, 0)
	if cached {
		if now.Unix() < item.ExpiresAt {
			return item.Data, nil
		}
		// Stale-while-revalidate: return the previous snapshot immediately and
		// rebuild it in the background, so a TTL boundary never blocks the page.
		// The rebuild takes the shared lease first, so four nodes that all hold the
		// expired snapshot do not each run the same full-table aggregation.
		startRankingRefresh(config, cacheKey, now, false, true)
		return item.Data, nil
	}

	if err := ctx.Err(); err != nil {
		return nil, err
	}

	// Concurrent cold callers share one detached build so one cancelled
	// browser request cannot abort the rebuild for other waiting visitors. A
	// cold node builds locally instead of waiting on a lease: the first visitor
	// must never be served an error while another node happens to be rebuilding.
	flight := startRankingRefresh(config, cacheKey, now, false, false)
	select {
	case <-flight.done:
		return flight.data, flight.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// cachedRankingSnapshot resolves one snapshot, preferring this node's memory so
// a warm node never waits on Redis. A local entry is only served without a
// round trip while it is fresher than freshFor; once it is stale or nearing
// expiry the shared cache is consulted, because another node may have rebuilt
// the period already. Any newer shared snapshot replaces the local one, so a
// node that did not run the rebuild still switches to fresh data without SQL.
// A local entry that is merely stale is returned when Redis has nothing newer,
// and the caller then rebuilds it in the background.
func isRankingPeriodWarm(period string) bool {
	rankingCacheMu.Lock()
	warm := rankingWarmPeriods[period]
	rankingCacheMu.Unlock()
	return warm
}

func cachedRankingSnapshot(ctx context.Context, period, cacheKey string, now time.Time, freshFor time.Duration) (rankingCacheItem, bool) {
	rankingCacheMu.Lock()
	local, hasLocal := rankingCache[cacheKey]
	rankingCacheMu.Unlock()
	if hasLocal && local.ExpiresAt-now.Unix() > int64(freshFor/time.Second) {
		return local, true
	}

	shared, hasShared := loadRankingSnapshotFromRedis(ctx, cacheKey)
	if hasShared && (!hasLocal || shared.ExpiresAt > local.ExpiresAt) {
		rankingCacheMu.Lock()
		rankingCache[cacheKey] = shared
		if period != "" {
			rankingWarmPeriods[period] = true
		}
		rankingCacheMu.Unlock()
		return shared, true
	}
	if hasLocal {
		return local, true
	}
	return rankingCacheItem{}, false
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
		coverage         model.UsageStatisticsCoverageView
		currentTotals    []model.RankingQuotaTotal
		currentBuckets   []model.RankingQuotaBucket
		previousTotals   []model.RankingQuotaTotal
		previousCoverage model.UsageStatisticsCoverageView
		errs             [5]error
	)
	previousStart, previousEnd := previousRankingTimeRange(config, startTime)
	var wg sync.WaitGroup
	wg.Go(func() { coverage, errs[0] = model.GetRankingUsageCoverage(ctx, startTime, endTime) })
	wg.Go(func() { currentTotals, errs[1] = model.GetRankingQuotaTotals(startTime, endTime) })
	wg.Go(func() {
		currentBuckets, errs[2] = model.GetRankingQuotaBuckets(startTime, endTime, config.bucketSize, bucketStarts...)
	})
	if config.hasPrevious {
		wg.Go(func() { previousCoverage, errs[3] = model.GetRankingUsageCoverage(ctx, previousStart, previousEnd) })
		wg.Go(func() { previousTotals, errs[4] = model.GetRankingQuotaTotals(previousStart, previousEnd) })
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
