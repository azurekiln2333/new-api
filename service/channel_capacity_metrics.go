package service

import (
	"context"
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
