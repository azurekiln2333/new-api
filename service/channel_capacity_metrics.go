package service

import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
)

const (
	ChannelConcurrencyScopeCluster = "cluster"
	// Retained for response compatibility; v3 never reports process-local counts.
	ChannelConcurrencyScopeInstance = "instance"
)

type ChannelConcurrencySample struct {
	Current    *int
	Scope      string
	SampleTime time.Time
}

// One read-only server-time snapshot aggregates the exact canonical owners
// used by atomic admission. No local counter, policy, SQL participant or mirror
// changes an occupancy reading. Incomplete markers are expiring telemetry only.
const channelCapacitySnapshotLua = channelCapacityPoolLua + `
local channels,accounts={},{}
local split=tonumber(ARGV[1])
for i=2,split+1 do channels[ARGV[i]]=true end
for i=split+2,#ARGV do accounts[ARGV[i]]=true end
local result={now}
local values={}
local function collect(owner,marker)
  local channel,pool,account,entry=identity(owner)
  if not channel then return end
  if channels[channel] then
    if marker then values['X:C:'..channel]=1 else
      local c='C:'..channel
      values[c]=(values[c] or 0)+1
      local p='P:'..channel..':'..pool
      values[p]=(values[p] or 0)+1
      if entry~='0' then
        local k='K:'..channel..':'..entry
        values[k]=(values[k] or 0)+1
      end
    end
  end
  if account~='0' and accounts[account] then
    if marker then values['X:A:'..account]=1 else
      local a='A:'..account
      values[a]=(values[a] or 0)+1
    end
  end
end
for _,owner in ipairs(redis.call('ZRANGEBYSCORE',KEYS[1],'('..now,'+inf')) do collect(owner,false) end
for _,owner in ipairs(redis.call('ZRANGEBYSCORE',KEYS[2],'('..now,'+inf')) do collect(owner,true) end
for field,count in pairs(values) do result[#result+1]=field; result[#result+1]=count end
return result
`

func readCapacitySnapshot(ctx context.Context, channels, accounts []int) (map[string]int, time.Time, bool) {
	if common.RDB == nil {
		return nil, time.Now(), false
	}
	args := []any{len(channels)}
	for _, id := range channels {
		args = append(args, strconv.Itoa(id))
	}
	for _, id := range accounts {
		args = append(args, strconv.Itoa(id))
	}
	commandCtx, cancel := context.WithTimeout(ctx, channelCapacityRedisTimeout)
	defer cancel()
	values, err := common.RDB.Eval(commandCtx, channelCapacitySnapshotLua, []string{channelCapacityOwnersKey, channelCapacityIncompleteKey}, args...).Slice()
	if err != nil || len(values) == 0 || len(values)%2 != 1 {
		return nil, time.Now(), false
	}
	millis, ok := values[0].(int64)
	if !ok || millis <= 0 {
		return nil, time.Now(), false
	}
	counts := make(map[string]int, len(values)/2)
	for index := 1; index < len(values); index += 2 {
		field, fieldOK := values[index].(string)
		count, countOK := values[index+1].(int64)
		if !fieldOK || !countOK || count < 0 {
			return nil, time.UnixMilli(millis), false
		}
		counts[field] = int(count)
	}
	return counts, time.UnixMilli(millis), true
}

func ReadChannelConcurrency(ctx context.Context, channelIDs []int) map[int]ChannelConcurrencySample {
	counts, at, available := readCapacitySnapshot(ctx, channelIDs, nil)
	samples := make(map[int]ChannelConcurrencySample, len(channelIDs))
	for _, id := range channelIDs {
		sample := ChannelConcurrencySample{Scope: ChannelConcurrencyScopeCluster, SampleTime: at}
		identity := strconv.Itoa(id)
		if available && counts["X:C:"+identity] == 0 {
			count := counts["C:"+identity]
			sample.Current = &count
		}
		samples[id] = sample
	}
	return samples
}

func ReadChannelKeyConcurrency(ctx context.Context, channelIDs []int) map[int64]ChannelConcurrencySample {
	counts, at, available := readCapacitySnapshot(ctx, channelIDs, nil)
	samples := make(map[int64]ChannelConcurrencySample)
	if !available {
		return samples
	}
	for field, count := range counts {
		key, ok := strings.CutPrefix(field, "K:")
		if !ok {
			continue
		}
		channel, rawID, ok := strings.Cut(key, ":")
		id, err := strconv.ParseInt(rawID, 10, 64)
		if !ok || err != nil || id <= 0 {
			continue
		}
		sample := ChannelConcurrencySample{Scope: ChannelConcurrencyScopeCluster, SampleTime: at}
		if counts["X:C:"+channel] == 0 {
			current := count
			sample.Current = &current
		}
		samples[id] = sample
	}
	return samples
}

func ReadChannelConcurrencyGroups(ctx context.Context, channelID int, groupIDs []int64) map[int64]ChannelConcurrencySample {
	counts, at, available := readCapacitySnapshot(ctx, []int{channelID}, nil)
	samples := make(map[int64]ChannelConcurrencySample, len(groupIDs))
	channel := strconv.Itoa(channelID)
	for _, id := range groupIDs {
		sample := ChannelConcurrencySample{Scope: ChannelConcurrencyScopeCluster, SampleTime: at}
		if available && counts["X:C:"+channel] == 0 {
			count := counts["P:"+channel+":"+strconv.FormatInt(-id, 10)]
			sample.Current = &count
		}
		samples[id] = sample
	}
	return samples
}

// ReadChannelAndKeyConcurrency projects both views from one atomic Redis
// snapshot. A failed read cannot masquerade as a successfully sampled idle Key.
func ReadChannelAndKeyConcurrency(ctx context.Context, channelIDs []int) (map[int]ChannelConcurrencySample, map[int64]ChannelConcurrencySample) {
	counts, at, available := readCapacitySnapshot(ctx, channelIDs, nil)
	channels := make(map[int]ChannelConcurrencySample, len(channelIDs))
	keys := make(map[int64]ChannelConcurrencySample)
	for _, id := range channelIDs {
		sample := ChannelConcurrencySample{Scope: ChannelConcurrencyScopeCluster, SampleTime: at}
		identity := strconv.Itoa(id)
		if available && counts["X:C:"+identity] == 0 {
			count := counts["C:"+identity]
			sample.Current = &count
		}
		channels[id] = sample
	}
	if !available {
		return channels, keys
	}
	for field, count := range counts {
		key, ok := strings.CutPrefix(field, "K:")
		if !ok {
			continue
		}
		channel, rawID, ok := strings.Cut(key, ":")
		id, err := strconv.ParseInt(rawID, 10, 64)
		if !ok || err != nil || id <= 0 {
			continue
		}
		sample := ChannelConcurrencySample{Scope: ChannelConcurrencyScopeCluster, SampleTime: at}
		if counts["X:C:"+channel] == 0 {
			current := count
			sample.Current = &current
		}
		keys[id] = sample
	}
	return channels, keys
}

// ReadAccountConcurrency counts account:<id> globally, independent of how many
// channels bind that account or which gateway admitted its physical request.
func ReadAccountConcurrency(ctx context.Context, accountIDs []int) map[int]ChannelConcurrencySample {
	counts, at, available := readCapacitySnapshot(ctx, nil, accountIDs)
	samples := make(map[int]ChannelConcurrencySample, len(accountIDs))
	for _, id := range accountIDs {
		sample := ChannelConcurrencySample{Scope: ChannelConcurrencyScopeCluster, SampleTime: at}
		identity := strconv.Itoa(id)
		if available && counts["X:A:"+identity] == 0 {
			count := counts["A:"+identity]
			sample.Current = &count
		}
		samples[id] = sample
	}
	return samples
}
