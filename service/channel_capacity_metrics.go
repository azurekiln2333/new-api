package service

import (
	"context"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/go-redis/redis/v8"
)

// Channel cards and details read live concurrency through these samples. Redis
// mode reports every gateway's owners in the shared coordinator; memory mode
// reports this process only, which the scope field makes explicit.
const (
	ChannelConcurrencyScopeCluster  = "cluster"
	ChannelConcurrencyScopeInstance = "instance"
)

// ChannelConcurrencySample is one channel's or Key entry's live attempt count.
// A nil Current means the sample is unavailable, never zero: an idle channel
// reports 0.
type ChannelConcurrencySample struct {
	Current    *int
	Scope      string
	SampleTime time.Time
}

// ReadChannelConcurrency returns one sample per requested channel ID. It never
// writes: Redis mode counts unexpired lease scores at Redis server time, and
// memory mode takes one map snapshot. A coordinator error leaves those channels
// unavailable instead of reporting a false zero.
//
// Redis-mode samples are a best-effort cluster view. A live owner is missing
// from the count if its gateway cannot reach the coordinator at all; when that
// gateway can still publish the shared incomplete marker, every sampler reports
// nil instead. A gateway cannot discover another gateway's one-sided partition,
// so the count may briefly undercount and is never an exact capacity statement.
func ReadChannelConcurrency(ctx context.Context, channelIDs []int) map[int]ChannelConcurrencySample {
	samples := make(map[int]ChannelConcurrencySample, len(channelIDs))
	if !common.RedisEnabled {
		now := time.Now()
		localChannelCapacity.Lock()
		for _, channelID := range channelIDs {
			current := localChannelCapacity.active[channelID]
			samples[channelID] = ChannelConcurrencySample{Current: &current, Scope: ChannelConcurrencyScopeInstance, SampleTime: now}
		}
		localChannelCapacity.Unlock()
		return samples
	}
	unavailable := ChannelConcurrencySample{Scope: ChannelConcurrencyScopeCluster, SampleTime: time.Now()}
	for _, channelID := range channelIDs {
		samples[channelID] = unavailable
	}
	client := common.RDB
	if client == nil || len(channelIDs) == 0 {
		return samples
	}
	// This gateway has a live unlimited attempt whose owner entry is missing and
	// whose shared marker may also be unwritable; its count omits that attempt,
	// so the sample is incomplete rather than merely stale. Those channels are
	// reported as unavailable even when the shared count itself succeeds.
	localIncomplete := make(map[int]struct{}, len(samples))
	for channelID := range samples {
		if hasLostChannelCapacityOwner(channelID) {
			localIncomplete[channelID] = struct{}{}
		}
	}
	commandCtx, cancel := context.WithTimeout(ctx, channelCapacityRedisTimeout)
	defer cancel()
	return readRedisChannelConcurrency(commandCtx, client, channelIDs, samples, localIncomplete)
}

// readRedisChannelConcurrency pipelines one non-mutating count script per key.
// A live owner missing from the shared count publishes an incomplete marker
// there, so a sampler on any gateway sees the marker and reports unavailable
// rather than a plausible-looking low cluster count.
func readRedisChannelConcurrency(ctx context.Context, client *redis.Client, channelIDs []int, samples map[int]ChannelConcurrencySample, localIncomplete map[int]struct{}) map[int]ChannelConcurrencySample {
	for attempt := range 2 {
		pipe := client.Pipeline()
		commands := make(map[int]*redis.Cmd, len(channelIDs))
		for _, channelID := range channelIDs {
			commands[channelID] = channelCapacityCountScript.Run(ctx, pipe, []string{channelCapacityKey(channelID), channelCapacityMarkerKey(channelID)})
		}
		_, _ = pipe.Exec(ctx)
		missingScript := false
		for channelID, command := range commands {
			values, err := command.Slice()
			if err != nil {
				if strings.HasPrefix(err.Error(), "NOSCRIPT ") {
					missingScript = true
				}
				continue
			}
			if len(values) != 3 {
				continue
			}
			serverMillis, serverOK := values[0].(int64)
			current, currentOK := values[1].(int64)
			incomplete, incompleteOK := values[2].(int64)
			if !serverOK || !currentOK || !incompleteOK {
				continue
			}
			// Each script reads its own server TIME, so a pipelined batch is not
			// one atomic instant; report the time this channel's count belongs to.
			sampleTime := time.UnixMilli(serverMillis)
			_, locallyLost := localIncomplete[channelID]
			if serverMillis <= 0 || incomplete > 0 || locallyLost {
				samples[channelID] = ChannelConcurrencySample{Scope: ChannelConcurrencyScopeCluster, SampleTime: sampleTime}
				continue
			}
			count := int(current)
			samples[channelID] = ChannelConcurrencySample{Current: &count, Scope: ChannelConcurrencyScopeCluster, SampleTime: sampleTime}
		}
		if !missingScript || attempt == 1 {
			return samples
		}
		// Refill the coordinator cache and retry the whole batch once.
		loadCtx, cancel := context.WithTimeout(ctx, channelCapacityTelemetryTimeout)
		_ = channelCapacityCountScript.Load(loadCtx, client).Err()
		cancel()
	}
	return samples
}

// redisInt64 accepts an integer reply as int64 or as a decimal string (a
// client configured with a string reply decoder returns the latter).
func redisInt64(value any) (int64, bool) {
	switch v := value.(type) {
	case int64:
		return v, true
	case string:
		parsed, err := strconv.ParseInt(v, 10, 64)
		return parsed, err == nil && len(v) > 0 && len(v) < 19
	default:
		return 0, false
	}
}

// ChannelConcurrencyKeyAllocation is one active Key allocation of a channel:
// its stable ID and the configured concurrency override (nil inherits the
// shared channel pool, a positive value owns an independent pool, explicit
// zero is an unlimited pool that is still counted).
type ChannelConcurrencyKeyAllocation struct {
	EntryID               int64
	MaxConcurrentRequests *int
}

// ChannelConcurrencyKey is one allocation's configured pool and live count.
type ChannelConcurrencyKey struct {
	EntryID               int64
	MaxConcurrentRequests *int
	Current               *int
}

// ChannelConcurrencySnapshotEntry is one channel's live reading. Every field
// of one entry comes from the same instant over the same allocation list:
// Total and Shared carry a count only when the reading succeeded (coordinator
// error, incomplete marker, or local sets that disagree leave them nil);
// Keys lists one row per active allocation in allocation order, with Current
// nil when the reading is unavailable and a real zero for an idle Key when it
// succeeded. A reading is never partially zero-filled.
type ChannelConcurrencySnapshotEntry struct {
	Total      *int
	Shared     *int
	Keys       []ChannelConcurrencyKey
	Scope      string
	SampleTime time.Time
}

// ReadChannelConcurrencySnapshot reads the channel total, shared pool and
// per-Key counts from one observation. allocations lists the active
// allocations of each channel and is read once for this observation, so the
// response never mixes allocation lists or instants. Memory mode takes one
// snapshot under both capacity locks; Redis mode evaluates one non-mutating
// script per channel at one Redis TIME. It never renews, reaps or registers
// owners or markers.
func ReadChannelConcurrencySnapshot(ctx context.Context, channelIDs []int, allocations map[int][]ChannelConcurrencyKeyAllocation) map[int]ChannelConcurrencySnapshotEntry {
	result := make(map[int]ChannelConcurrencySnapshotEntry, len(channelIDs))
	if len(channelIDs) == 0 {
		return result
	}
	// keyLimits holds, per channel and Key: 0 for an inherited Key (nil
	// override), -1 for an explicit-zero Key, or the positive override cap.
	keyLimits := make(map[int]map[int64]int, len(channelIDs))
	for _, channelID := range channelIDs {
		keys := make(map[int64]int, len(allocations[channelID]))
		for _, allocation := range allocations[channelID] {
			limit := 0
			if allocation.MaxConcurrentRequests != nil {
				if *allocation.MaxConcurrentRequests <= 0 {
					limit = -1
				} else {
					limit = *allocation.MaxConcurrentRequests
				}
			}
			keys[allocation.EntryID] = limit
		}
		keyLimits[channelID] = keys
	}
	// Every reading, available or not, lists one row per active allocation in
	// allocation order, so an unavailable sample keeps the configured rows
	// visible with Current nil (unknown) instead of dropping them or
	// fabricating zero. A negative total/shared means that value is unknown.
	snapshot := func(channelID int, scope string, sampleTime time.Time, total, shared int, counts map[int64]int) ChannelConcurrencySnapshotEntry {
		entry := ChannelConcurrencySnapshotEntry{Scope: scope, SampleTime: sampleTime}
		if total >= 0 {
			totalValue := total
			entry.Total = &totalValue
		}
		if shared >= 0 {
			sharedValue := shared
			entry.Shared = &sharedValue
		}
		if len(allocations[channelID]) == 0 {
			return entry
		}
		entry.Keys = make([]ChannelConcurrencyKey, 0, len(allocations[channelID]))
		for _, allocation := range allocations[channelID] {
			key := ChannelConcurrencyKey{EntryID: allocation.EntryID, MaxConcurrentRequests: allocation.MaxConcurrentRequests}
			if counts != nil {
				value := counts[allocation.EntryID]
				key.Current = &value
			}
			entry.Keys = append(entry.Keys, key)
		}
		return entry
	}
	if !common.RedisEnabled {
		now := time.Now()
		localChannelCapacity.Lock()
		localChannelPools.Lock()
		for _, channelID := range channelIDs {
			// Local accounting holds, per admitted attempt, exactly one channel
			// total (`active`) and one Key attribution (`activeEntries`) when
			// the attempt carries a stable Key. Pool 0 (`active[{ch,0}]`) holds
			// inherited Key attempts and equals their attribution count;
			// `directActive` holds channel-path attempts without a Key;
			// every positive-override Key holds one slot in its own numbered
			// pool equal to its attribution count; an explicit-zero Key holds
			// no pool slot. The reading is published only when every identity
			// matches exactly; a partial write anywhere is reported as unknown,
			// never as zero.
			total := localChannelCapacity.active[channelID]
			attributed := 0
			inheritedAttributed := 0
			for entryID, count := range localChannelCapacity.activeEntries[channelID] {
				attributed += count
				if limit, listed := keyLimits[channelID][entryID]; listed && limit == 0 {
					// An inherited Key (nil override) spends pool 0.
					inheritedAttributed += count
				}
			}
			pool0 := localChannelPools.active[sharedPool(channelID)]
			direct := localChannelPools.directActive[channelID]
			poolSum := 0
			consistent := total >= 0 && attributed >= 0 && pool0 >= 0 && direct >= 0 && attributed <= total
			if consistent {
				for entryID, limit := range keyLimits[channelID] {
					count := localChannelCapacity.activeEntries[channelID][entryID]
					pooled := localChannelPools.active[channelCapacityPool{channelID: channelID, entryID: entryID}]
					if limit <= 0 {
						// A Key without a positive override never owns a
						// numbered pool.
						if pooled != 0 {
							consistent = false
							break
						}
						continue
					}
					// Every attempt of a positive Key holds its numbered pool slot.
					if pooled != count {
						consistent = false
						break
					}
					poolSum += pooled
				}
			}
			if consistent {
				for pool, count := range localChannelPools.active {
					if pool.channelID != channelID || pool.entryID <= 0 || count <= 0 {
						continue
					}
					if limit, listed := keyLimits[channelID][pool.entryID]; !listed || limit <= 0 {
						consistent = false
						break
					}
				}
			}
			if consistent {
				for entryID := range localChannelCapacity.activeEntries[channelID] {
					if _, listed := keyLimits[channelID][entryID]; !listed {
						consistent = false
						break
					}
				}
			}
			// The channel-path attempts without a Key are the channel total
			// that is not attributed to any Key; they hold one directActive
			// slot each. Pool 0 holds exactly the inherited Key attempts.
			if consistent && (direct != total-attributed || pool0 != inheritedAttributed) {
				consistent = false
			}
			if !consistent || total != attributed+direct {
				result[channelID] = snapshot(channelID, ChannelConcurrencyScopeInstance, now, -1, -1, nil)
				continue
			}
			// Shared reading: the shared channel pool limits the channel:
			// pool-0 inherited Keys and channel-path attempts spend it.
			shared := pool0 + direct
			counts := localChannelCapacity.activeEntries[channelID]
			if counts == nil {
				counts = map[int64]int{}
			}
			result[channelID] = snapshot(channelID, ChannelConcurrencyScopeInstance, now, total, shared, counts)
		}
		localChannelPools.Unlock()
		localChannelCapacity.Unlock()
		return result
	}
	now := time.Now()
	client := common.RDB
	if client == nil {
		for _, channelID := range channelIDs {
			result[channelID] = snapshot(channelID, ChannelConcurrencyScopeCluster, now, -1, -1, nil)
		}
		return result
	}
	commandCtx, cancel := context.WithTimeout(ctx, channelCapacityRedisTimeout)
	defer cancel()
	for _, channelID := range channelIDs {
		keys := []string{channelCapacityKey(channelID), channelCapacityMarkerKey(channelID), channelCapacityPoolKey(channelID, 0)}
		listed := allocations[channelID]
		poolIDs := make([]int64, 0, len(listed))
		for _, allocation := range listed {
			// An explicit-zero Key keeps a counted pool without a limit; a
			// positive Key owns its own pool; an inherited Key (nil override)
			// spends pool 0 already in KEYS[3].
			if allocation.MaxConcurrentRequests != nil {
				poolIDs = append(poolIDs, allocation.EntryID)
				keys = append(keys, channelCapacityPoolKey(channelID, allocation.EntryID))
			}
		}
		slices.Sort(poolIDs)
		values, evalErr := client.Eval(commandCtx, channelCapacityObservationLua, keys).Slice()
		if evalErr != nil || len(values) < 5 || (len(values)-5)%2 != 0 {
			// A successful read always yields the five header values and its
			// tag/count pairs; an error, a short reply or a malformed reply is
			// unknown, never a zero-filled reading.
			result[channelID] = snapshot(channelID, ChannelConcurrencyScopeCluster, now, -1, -1, nil)
			continue
		}
		// Redis integer replies arrive as int64, or as decimal strings when the
		// client is configured with a string reply decoder. A reply that cannot
		// be read is unknown; it is never interpreted as zero.
		serverMillis, serverOK := redisInt64(values[0])
		total, totalOK := redisInt64(values[1])
		incomplete, incompleteOK := redisInt64(values[2])
		shared, sharedOK := redisInt64(values[3])
		unlimited, unlimitedOK := redisInt64(values[4])
		if !serverOK || !totalOK || !incompleteOK || !sharedOK || !unlimitedOK || serverMillis <= 0 || incomplete < 0 || total < 0 || shared < 0 || unlimited < math.MinInt32 || unlimited > math.MaxInt32 || total > math.MaxInt32 {
			result[channelID] = snapshot(channelID, ChannelConcurrencyScopeCluster, now, -1, -1, nil)
			continue
		}
		sampleTime := time.UnixMilli(serverMillis)
		if incomplete > 0 || hasLostChannelCapacityOwner(channelID) {
			result[channelID] = snapshot(channelID, ChannelConcurrencyScopeCluster, sampleTime, -1, -1, nil)
			continue
		}
		counts := make(map[int64]int, (len(values)-5)/2)
		pools := make(map[int64]int, len(poolIDs))
		valid := true
		for index := 0; index < len(values)-5; index += 2 {
			tag, tagOK := values[5+index].(string)
			count, countOK := redisInt64(values[6+index])
			if !tagOK || !countOK || count < 0 || len(tag) < 3 || tag[1] != ':' || count > math.MaxInt32 {
				valid = false
				break
			}
			entryID, parseErr := strconv.ParseInt(tag[2:], 10, 64)
			if parseErr != nil || entryID <= 0 {
				valid = false
				break
			}
			switch tag[0] {
			case 'i':
				pools[entryID] = int(count)
			case 'k':
				counts[entryID] = int(count)
			default:
				valid = false
			}
			if !valid {
				break
			}
		}
		// Every pool was asked for and must be reported with a value; a
		// positive Key's numbered pool never exceeds that Key's attributed
		// attempts; no pool or attribution may name a Key outside the
		// observed allocations.
		poolSum := 0
		for _, entryID := range poolIDs {
			count, exists := pools[entryID]
			if !exists || count > counts[entryID] {
				valid = false
				break
			}
			limit := keyLimits[channelID][entryID]
			if limit <= 0 {
				// An explicit-zero Key keeps no pool set: its numbered pool
				// must read zero, and its holders are counted by attribution.
				if count != 0 {
					valid = false
					break
				}
				continue
			}
			// Every holder of a positive Key holds its numbered pool.
			if count != counts[entryID] {
				valid = false
				break
			}
			poolSum += count
		}
		attributed := 0
		for _, count := range counts {
			attributed += count
		}
		if len(pools) != len(poolIDs) {
			valid = false
		}
		for entryID := range pools {
			if _, listed := keyLimits[channelID][entryID]; !listed {
				valid = false
				break
			}
		}
		for entryID := range counts {
			if _, listed := keyLimits[channelID][entryID]; !listed {
				valid = false
				break
			}
		}
		if attributed > int(total) {
			valid = false
		}
		// unlimited completes the sets: total = shared + unlimited + numbered
		// pools, and the attributed attempts not in numbered pools (inherited
		// Keys, explicit-zero Keys and channel-path holders) fit inside shared
		// + unlimited. A negative unlimited, or any sum that disagrees, is
		// reported as unknown, never as a partial entry.
		if valid && (unlimited < 0 || int(total) != int(shared)+int(unlimited)+poolSum || int(shared) > attributed-poolSum+int(unlimited)) {
			valid = false
		}
		if !valid {
			result[channelID] = snapshot(channelID, ChannelConcurrencyScopeCluster, sampleTime, -1, -1, nil)
			continue
		}
		// An inherited Key and an explicit-zero Key read their attributed
		// channel holders (the same count the legacy per-Key read returns);
		// a positive Key reads its own counted pool.
		keyCounts := make(map[int64]int, len(listed))
		for _, allocation := range listed {
			if allocation.MaxConcurrentRequests == nil || *allocation.MaxConcurrentRequests <= 0 {
				keyCounts[allocation.EntryID] = counts[allocation.EntryID]
				continue
			}
			keyCounts[allocation.EntryID] = pools[allocation.EntryID]
		}
		result[channelID] = snapshot(channelID, ChannelConcurrencyScopeCluster, sampleTime, int(total), int(shared), keyCounts)
	}
	return result
}

// channelCapacityObservationLua counts one channel's leases and its real pools
// at a single Redis TIME. KEYS[1] is the channel lease set, KEYS[2] the shared
// incomplete marker, KEYS[3] the shared pool (pool id 0), and KEYS[4..] the
// independent Key pools. The channel set holds one member per admitted lease;
// independent pool sets hold a second copy of their own members; the shared
// pool set holds shared-pool holders when the channel has a positive shared
// limit; an explicit-zero Key keeps a counted pool but no limit. Pool counts
// are real counts (a missing key never admitted = 0).
// unlimited = total - shared - sum(independent pools) places every remaining
// channel-set holder (shared-pooled holders above pool 0, explicit-zero Keys,
// and legacy channel holders in independent pools). A negative value means the
// sets disagree, so the caller reports the channel as unknown. Attributed
// owner suffixes are returned per Key as "k:<entry>"; independent pool counts
// as "i:<entry>". Return: {now, total, incomplete, shared, unlimited, tag, count, ...}.
const channelCapacityObservationLua = `
local clock = redis.call('TIME')
local now = clock[1] * 1000 + math.floor(clock[2] / 1000)
local incomplete = redis.call('ZCOUNT', KEYS[2], '(' .. now, '+inf')
local members = redis.call('ZRANGEBYSCORE', KEYS[1], '(' .. now, '+inf')
local total = #members
local shared = redis.call('ZCOUNT', KEYS[3], '(' .. now, '+inf')
local counts = {}
for _, owner in ipairs(members) do
  local entry = string.match(owner, '^[^|]+|([1-9]%d*)$')
  if entry then counts[entry] = (counts[entry] or 0) + 1 end
end
local independent = 0
local result = {now, total, incomplete, shared, 0}
for i = 4, #KEYS do
  local entry = string.match(KEYS[i], ':([0-9]+)$')
  if not entry then return {now, 0, -1, 0, 0} end
  -- A ZSET whose key exists but whose members all expired still reports a
  -- real zero; a key of another type fails the whole reading, so a present
  -- pool that cannot be counted never reads as a missing pool.
  local kind = redis.call('TYPE', KEYS[i]).ok
  if kind ~= 'none' and kind ~= 'zset' then return {now, 0, -1, 0, 0} end
  local count = 0
  if kind == 'zset' then count = redis.call('ZCOUNT', KEYS[i], '(' .. now, '+inf') end
  independent = independent + count
  result[#result + 1] = 'i:' .. entry
  result[#result + 1] = count
end
-- unlimited = total - shared - sum(independent pools) places every remaining
-- channel-set holder (shared-pooled holders above pool 0, explicit-zero Keys
-- and legacy holders in independent pools). A negative value means the sets
-- disagree; report it so the caller answers unknown.
local unlimited = total - shared - independent
result[5] = unlimited
for entry, count in pairs(counts) do
  result[#result + 1] = 'k:' .. entry
  result[#result + 1] = count
end
return result
`

// The per-Key read uses the same owners and server-time boundary as the channel
// count. Keep entry IDs as strings: Lua numbers cannot represent every int64.
// Unknown legacy owners still contribute to channel totals, not a guessed Key.
const channelCapacityKeyCountLua = `
local clock = redis.call('TIME')
local now = clock[1] * 1000 + math.floor(clock[2] / 1000)
local incomplete = redis.call('ZCOUNT', KEYS[2], '(' .. now, '+inf')
local counts = {}
for _, owner in ipairs(redis.call('ZRANGEBYSCORE', KEYS[1], '(' .. now, '+inf')) do
  local entry = string.match(owner, '^[^|]+|([1-9]%d*)$')
  if entry then counts[entry] = (counts[entry] or 0) + 1 end
end
local result = {now, incomplete}
for entry, count in pairs(counts) do
  result[#result + 1] = entry
  result[#result + 1] = count
end
return result
`

// ReadChannelKeyConcurrency returns live attempt counts per stable Key entry ID
// for the requested channels. Like ReadChannelConcurrency, a nil Current means
// unavailable, never zero. Entries with no live owner are absent; callers must
// check the channel sample's availability before treating an absent entry as 0.
// Redis scope is the same best-effort cluster view as the channel sampler.
// This read never renews, reaps or registers owners or incomplete markers.
func ReadChannelKeyConcurrency(ctx context.Context, channelIDs []int) map[int64]ChannelConcurrencySample {
	samples := make(map[int64]ChannelConcurrencySample)
	if len(channelIDs) == 0 {
		return samples
	}
	redisEnabled := common.RedisEnabled
	scope := ChannelConcurrencyScopeInstance
	if redisEnabled {
		scope = ChannelConcurrencyScopeCluster
	}
	now := time.Now()
	localEntries := make(map[int][]int64, len(channelIDs))
	localChannelCapacity.Lock()
	for _, channelID := range channelIDs {
		for entryID, current := range localChannelCapacity.activeEntries[channelID] {
			sample := ChannelConcurrencySample{Scope: scope, SampleTime: now}
			if !redisEnabled {
				count := current
				sample.Current = &count
			}
			samples[entryID] = sample
			localEntries[channelID] = append(localEntries[channelID], entryID)
		}
	}
	localChannelCapacity.Unlock()
	client := common.RDB
	if !redisEnabled || client == nil {
		return samples
	}
	localIncomplete := make(map[int]bool, len(channelIDs))
	for _, channelID := range channelIDs {
		localIncomplete[channelID] = hasLostChannelCapacityOwner(channelID)
	}
	commandCtx, cancel := context.WithTimeout(ctx, channelCapacityRedisTimeout)
	defer cancel()
	pipe := client.Pipeline()
	commands := make(map[int]*redis.Cmd, len(channelIDs))
	for _, channelID := range channelIDs {
		// EVAL avoids a NOSCRIPT recovery round trip after coordinator restart;
		// the script itself performs only TIME, ZCOUNT and ZRANGEBYSCORE.
		commands[channelID] = pipe.Eval(commandCtx, channelCapacityKeyCountLua, []string{channelCapacityKey(channelID), channelCapacityMarkerKey(channelID)})
	}
	_, _ = pipe.Exec(commandCtx)
	for channelID, command := range commands {
		values, err := command.Slice()
		if err != nil || len(values) < 2 || len(values)%2 != 0 {
			continue
		}
		serverMillis, serverOK := values[0].(int64)
		incomplete, incompleteOK := values[1].(int64)
		if !serverOK || !incompleteOK || serverMillis <= 0 || incomplete < 0 {
			continue
		}
		counts := make(map[int64]int, (len(values)-2)/2)
		valid := true
		for i := 2; i < len(values); i += 2 {
			entry, entryOK := values[i].(string)
			current, currentOK := values[i+1].(int64)
			entryID, parseErr := strconv.ParseInt(entry, 10, 64)
			if !entryOK || !currentOK || parseErr != nil || entryID <= 0 || current <= 0 {
				valid = false
				break
			}
			counts[entryID] = int(current)
		}
		if !valid {
			continue
		}
		available := incomplete == 0 && !localIncomplete[channelID]
		sampleTime := time.UnixMilli(serverMillis)
		for _, entryID := range localEntries[channelID] {
			if available {
				delete(samples, entryID)
			} else {
				samples[entryID] = ChannelConcurrencySample{Scope: ChannelConcurrencyScopeCluster, SampleTime: sampleTime}
			}
		}
		for entryID, current := range counts {
			sample := ChannelConcurrencySample{Scope: ChannelConcurrencyScopeCluster, SampleTime: sampleTime}
			if available {
				count := current
				sample.Current = &count
			}
			samples[entryID] = sample
		}
	}
	return samples
}

// channelCapacityKeyCountLua also attributes owners to their Key entry via the
// stable "|entryID" suffix. The same read serves group samples: a group pool
// is keyed by -groupID and shares one Redis ZSET, while each owner keeps its
// Key entry attribution, so grouping live owners by the channel snapshot's
// membership is exact without listing pool keys.

// ReadChannelConcurrencyGroups returns live attempt counts for named shared
// concurrency groups of one channel. members maps each group ID to the Key
// entry IDs currently assigned to it; the count is the number of live owners
// in the channel total whose attributed Key entry belongs to the group. A nil
// Current means the coordinator sample was unavailable, never zero. In memory
// mode the count comes from localChannelPools under the negated group pool ID.
func ReadChannelConcurrencyGroups(ctx context.Context, channelID int, groupIDs []int64, members map[int64][]int64) map[int64]ChannelConcurrencySample {
	samples := make(map[int64]ChannelConcurrencySample, len(groupIDs))
	if len(groupIDs) == 0 {
		return samples
	}
	now := time.Now()
	if !common.RedisEnabled {
		localChannelPools.Lock()
		active := make(map[int64]int, len(groupIDs))
		for _, id := range groupIDs {
			active[id] = localChannelPools.active[channelCapacityPool{channelID: channelID, entryID: -id}]
		}
		localChannelPools.Unlock()
		for _, id := range groupIDs {
			count := active[id]
			samples[id] = ChannelConcurrencySample{Current: &count, Scope: ChannelConcurrencyScopeInstance, SampleTime: now}
		}
		return samples
	}
	unavailable := ChannelConcurrencySample{Scope: ChannelConcurrencyScopeCluster, SampleTime: now}
	for _, id := range groupIDs {
		samples[id] = unavailable
	}
	client := common.RDB
	if client == nil {
		return samples
	}
	// The same non-mutating count script ReadChannelKeyConcurrency runs returns
	// every attributed Key entry's live owner count. Summing the entries of a
	// group gives the group's live total.
	commandCtx, cancel := context.WithTimeout(ctx, channelCapacityRedisTimeout)
	defer cancel()
	values, err := client.Eval(commandCtx, channelCapacityKeyCountLua, []string{channelCapacityKey(channelID), channelCapacityMarkerKey(channelID)}).Slice()
	if err != nil || len(values) < 2 || len(values)%2 != 0 {
		return samples
	}
	serverMillis, serverOK := values[0].(int64)
	incomplete, incompleteOK := values[1].(int64)
	if !serverOK || !incompleteOK || serverMillis <= 0 || incomplete != 0 || hasLostChannelCapacityOwner(channelID) {
		return samples
	}
	entryCounts := make(map[int64]int, (len(values)-2)/2)
	for i := 2; i < len(values); i += 2 {
		entry, entryOK := values[i].(string)
		current, currentOK := values[i+1].(int64)
		entryID, parseErr := strconv.ParseInt(entry, 10, 64)
		if !entryOK || !currentOK || parseErr != nil || entryID <= 0 || current <= 0 {
			return samples
		}
		entryCounts[entryID] = int(current)
	}
	sampleTime := time.UnixMilli(serverMillis)
	for _, id := range groupIDs {
		count := 0
		for _, entryID := range members[id] {
			count += entryCounts[entryID]
		}
		samples[id] = ChannelConcurrencySample{Current: &count, Scope: ChannelConcurrencyScopeCluster, SampleTime: sampleTime}
	}
	return samples
}
