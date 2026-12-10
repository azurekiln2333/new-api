package service

import (
	"context"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	kitdto "github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
)

const (
	channel429AvoidPrefix  = "new-api:{channel-429-avoid:v1}:"
	channel429AvoidIndex   = channel429AvoidPrefix + "cooling"
	channel429AvoidLimit   = 8192
	channel429AvoidTimeout = 200 * time.Millisecond
)

// Channel429AvoidEvent contains fixed, non-secret decision evidence. It is
// serialized only through request_policy under other.admin_info.
type Channel429AvoidEvent struct {
	ChannelID       int    `json:"channel_id"`
	Action          string `json:"action"`
	Count           int    `json:"count,omitempty"`
	Threshold       int    `json:"threshold"`
	CooldownSeconds int    `json:"cooldown_seconds"`
	CooldownUntil   int64  `json:"cooldown_until,omitempty"` // Unix milliseconds, coordinator clock
	SharedStore     string `json:"shared_store"`
}

type channel429AvoidEntry struct {
	count         int
	windowUntil   int64
	cooldownUntil int64
}

var localChannel429Avoid = struct {
	sync.Mutex
	entries map[int]channel429AvoidEntry
}{entries: make(map[int]channel429AvoidEntry)}

var channel429AvoidWarnings = struct {
	sync.Mutex
	last [3]time.Time
}{}

// Coordination errors are fail-open and never include a raw Redis error, URL,
// response or request. Three fixed stages keep diagnostic cardinality bounded.
func channel429AvoidWarning(stage int) {
	channel429AvoidWarnings.Lock()
	now := time.Now()
	log := now.Sub(channel429AvoidWarnings.last[stage]) >= time.Minute
	if log {
		channel429AvoidWarnings.last[stage] = now
	}
	channel429AvoidWarnings.Unlock()
	if log {
		common.SysLog(common.LogText("channel 429 avoidance coordination unavailable; routing unchanged (stage %d)", stage))
	}
}

// TIME and transition happen together. An observation nonce makes client
// command replay idempotent. Threshold is at most two, so the previous sample
// suffices for the rolling window. Active probes never extend a cooldown.
const channel429AvoidRecordLua = `
local clock = redis.call('TIME')
local now = clock[1] * 1000 + math.floor(clock[2] / 1000)
local threshold, duration = tonumber(ARGV[2]), tonumber(ARGV[3]) * 1000
local cooldown = tonumber(redis.call('HGET', KEYS[1], 'cooldown_until') or '0')
local count = tonumber(redis.call('HGET', KEYS[1], 'count') or '0')
if cooldown > now then return {count, cooldown} end
if redis.call('HGET', KEYS[1], 'observation') == ARGV[4] then return {count, cooldown} end
local window = tonumber(redis.call('HGET', KEYS[1], 'window_until') or '0')
if window <= now then count = 0 end
count = math.min(count + 1, threshold)
cooldown = 0
if count >= threshold then
  redis.call('ZREMRANGEBYSCORE', KEYS[2], '-inf', now)
  if redis.call('ZSCORE', KEYS[2], ARGV[1]) == false and redis.call('ZCARD', KEYS[2]) >= tonumber(ARGV[5]) then return {0, 0} end
  cooldown = now + duration
  redis.call('ZADD', KEYS[2], cooldown, ARGV[1])
  local latest = redis.call('ZREVRANGE', KEYS[2], 0, 0, 'WITHSCORES')
  redis.call('PEXPIREAT', KEYS[2], tonumber(latest[2]))
end
redis.call('HSET', KEYS[1], 'count', count, 'window_until', now + duration, 'cooldown_until', cooldown, 'observation', ARGV[4])
redis.call('PEXPIRE', KEYS[1], duration)
return {count, cooldown}
`

const channel429AvoidReadLua = `
local clock = redis.call('TIME')
local now = clock[1] * 1000 + math.floor(clock[2] / 1000)
redis.call('ZREMRANGEBYSCORE', KEYS[1], '-inf', now)
if redis.call('ZCARD', KEYS[1]) > tonumber(ARGV[1]) then return {} end
return redis.call('ZRANGE', KEYS[1], 0, tonumber(ARGV[1]) - 1, 'WITHSCORES')
`

const channel429AvoidClearLua = `
redis.call('DEL', KEYS[1])
redis.call('ZREM', KEYS[2], ARGV[1])
return 1
`

func recordChannel429Avoid(ctx context.Context, channelID, threshold, seconds int) (channel429AvoidEntry, string, bool) {
	if common.RedisEnabled {
		client := common.RDB
		if client == nil {
			channel429AvoidWarning(0)
			return channel429AvoidEntry{}, "redis", false
		}
		commandCtx, cancel := context.WithTimeout(ctx, channel429AvoidTimeout)
		defer cancel()
		id := strconv.Itoa(channelID)
		values, err := client.Eval(commandCtx, channel429AvoidRecordLua,
			[]string{channel429AvoidPrefix + "state:" + id, channel429AvoidIndex}, id, threshold, seconds, common.GetUUID(), channel429AvoidLimit).Slice()
		if err == nil && len(values) == 2 {
			count, countOK := values[0].(int64)
			until, untilOK := values[1].(int64)
			if countOK && untilOK && count > 0 && count <= int64(threshold) && until >= 0 {
				return channel429AvoidEntry{count: int(count), cooldownUntil: until}, "redis", true
			}
		}
		channel429AvoidWarning(0)
		return channel429AvoidEntry{}, "redis", false
	}
	now := time.Now().UnixMilli()
	duration := int64(seconds) * 1000
	localChannel429Avoid.Lock()
	defer localChannel429Avoid.Unlock()
	for id, entry := range localChannel429Avoid.entries {
		if max(entry.windowUntil, entry.cooldownUntil) <= now {
			delete(localChannel429Avoid.entries, id)
		}
	}
	entry, exists := localChannel429Avoid.entries[channelID]
	if !exists && len(localChannel429Avoid.entries) >= channel429AvoidLimit {
		channel429AvoidWarning(0)
		return channel429AvoidEntry{}, "local", false
	}
	if entry.cooldownUntil > now {
		return entry, "local", true
	}
	if entry.windowUntil <= now {
		entry.count = 0
	}
	entry.count = min(entry.count+1, threshold)
	entry.windowUntil = now + duration
	entry.cooldownUntil = 0
	if entry.count >= threshold {
		entry.cooldownUntil = now + duration
	}
	localChannel429Avoid.entries[channelID] = entry
	return entry, "local", true
}

// ClearChannel429Avoid is best-effort after a committed setting-off save.
// Selection also checks the opt-in, so an unavailable store never blocks traffic.
func ClearChannel429Avoid(ctx context.Context, channelID int) {
	localChannel429Avoid.Lock()
	delete(localChannel429Avoid.entries, channelID)
	localChannel429Avoid.Unlock()
	if !common.RedisEnabled {
		return
	}
	client := common.RDB
	if client == nil {
		channel429AvoidWarning(2)
		return
	}
	commandCtx, cancel := context.WithTimeout(ctx, channel429AvoidTimeout)
	defer cancel()
	id := strconv.Itoa(channelID)
	if client.Eval(commandCtx, channel429AvoidClearLua, []string{channel429AvoidPrefix + "state:" + id, channel429AvoidIndex}, id).Err() != nil {
		channel429AvoidWarning(2)
	}
}

type channel429AvoidSnapshot struct {
	until map[int]int64
	store string
}

func readChannel429Avoid(ctx context.Context) *channel429AvoidSnapshot {
	snapshot := &channel429AvoidSnapshot{until: make(map[int]int64), store: "local"}
	if !common.RedisEnabled {
		now := time.Now().UnixMilli()
		localChannel429Avoid.Lock()
		for id, entry := range localChannel429Avoid.entries {
			if max(entry.windowUntil, entry.cooldownUntil) <= now {
				delete(localChannel429Avoid.entries, id)
			} else if entry.cooldownUntil > now {
				snapshot.until[id] = entry.cooldownUntil
			}
		}
		localChannel429Avoid.Unlock()
		return snapshot
	}
	snapshot.store = "redis"
	client := common.RDB
	if client == nil {
		channel429AvoidWarning(1)
		return snapshot
	}
	commandCtx, cancel := context.WithTimeout(ctx, channel429AvoidTimeout)
	defer cancel()
	values, err := client.Eval(commandCtx, channel429AvoidReadLua, []string{channel429AvoidIndex}, channel429AvoidLimit).StringSlice()
	if err != nil || len(values)%2 != 0 || len(values) > channel429AvoidLimit*2 {
		channel429AvoidWarning(1)
		return snapshot
	}
	for index := 0; index < len(values); index += 2 {
		id, idErr := strconv.Atoi(values[index])
		until, untilErr := strconv.ParseInt(values[index+1], 10, 64)
		if idErr != nil || untilErr != nil || id <= 0 || until <= 0 {
			channel429AvoidWarning(1)
			clear(snapshot.until)
			return snapshot
		}
		snapshot.until[id] = until
	}
	return snapshot
}

// RecordChannel429Avoid must precede ordinary retry and the recognized
// concurrency early-continue path. Repeated error processing counts once per
// actual attempt; a mapped or protocol-only status is not HTTP evidence.
func RecordChannel429Avoid(c *gin.Context, channelID int, apiErr *types.NewAPIError, info *relaycommon.RelayInfo) {
	if c == nil || apiErr == nil || channelID <= 0 || IsChannelCapacityError(apiErr) || RelayErrorSource(apiErr) != "upstream" ||
		c.Writer != nil && c.Writer.Written() || c.Request == nil || c.Request.Context().Err() != nil {
		return
	}
	status, received := apiErr.GetUpstreamStatusCode()
	if !received || status != http.StatusTooManyRequests {
		return
	}
	settings, _ := common.GetContextKeyType[kitdto.ChannelSettings](c, constant.ContextKeyChannelSetting)
	if info != nil && info.ChannelMeta != nil && info.ChannelId == channelID {
		settings = info.ChannelSetting
	}
	threshold, seconds, enabled := settings.AvoidAfter429Policy()
	if !enabled {
		return
	}
	state := RequestPolicy(c)
	if state.Attempts <= 0 || state.CurrentChannelID != channelID || state.channel429Recorded {
		return
	}
	state.channel429Recorded = true
	// Recheck current configuration so a late response cannot re-enable a
	// disabled policy. No database write or allocation mutation occurs here.
	current, err := model.CacheGetChannel(channelID)
	if err != nil || current == nil {
		return
	}
	var currentSettings kitdto.ChannelSettings
	if current.Setting == nil || common.UnmarshalJsonStr(*current.Setting, &currentSettings) != nil {
		return
	}
	if _, _, enabled := currentSettings.AvoidAfter429Policy(); !enabled {
		return
	}
	entry, store, recorded := recordChannel429Avoid(c.Request.Context(), channelID, threshold, seconds)
	if !recorded {
		return
	}
	state.AddEvent(PolicyEvent{ChannelID: channelID, ErrorSource: "upstream", Health: "unchanged",
		Decision: PolicyDecision{Action: "record", Reason: "channel_429_recorded", Source: "upstream"},
		Channel429Avoid: &Channel429AvoidEvent{ChannelID: channelID, Action: "record", Count: entry.count, Threshold: threshold,
			CooldownSeconds: seconds, CooldownUntil: entry.cooldownUntil, SharedStore: store}})
}
