package service

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/go-redis/redis/v8"
)

type channelCapacityPool struct {
	channelID int
	entryID   int64
}

var localChannelPools = struct {
	sync.Mutex
	active map[channelCapacityPool]int
}{active: make(map[channelCapacityPool]int)}

func channelCapacityPoolKey(channelID int, entryID int64) string {
	return fmt.Sprintf("new-api:channel-capacity-pool:%d:%d", channelID, entryID)
}

func channelCapacityControlKey(channelID int) string {
	return fmt.Sprintf("new-api:channel-capacity-policy:%d", channelID)
}

// Pending SQL drain metadata is advisory. Its initialization permission also
// reconciles a stale durable count with the live Redis pool, without removing
// any unexpired owner or changing that pool's current generation.
var channelPoolAcquireScript = redis.NewScript(`
local clock=redis.call('TIME')
local now=clock[1]*1000+math.floor(clock[2]/1000)
local generation=redis.call('HGET',KEYS[3],'generation')
if redis.call('HGET',KEYS[3],'retired:'..ARGV[8])=='1' then return -3 end
if not generation then
  if ARGV[6]~='1' then return -2 end
  redis.call('HSET',KEYS[3],'generation',ARGV[5])
elseif tonumber(generation)<tonumber(ARGV[5]) then
  redis.call('HSET',KEYS[3],'generation',ARGV[5])
elseif generation~=ARGV[5] then return -2 end
local field=ARGV[7]
local poolGeneration=redis.call('HGET',KEYS[3],field..':generation')
if poolGeneration~=ARGV[5] then
  redis.call('DEL',KEYS[2])
  redis.call('HSET',KEYS[3],field..':generation',ARGV[5],field..':count',0)
end
local recorded=tonumber(redis.call('HGET',KEYS[3],field..':count') or '0')
if redis.call('EXISTS',KEYS[2])==0 and recorded>0 and ARGV[6]~='1' then return -2 end
local expiry=redis.call('ZSCORE',KEYS[2],ARGV[2])
if expiry and tonumber(expiry)>now then return 1 end
local removed=redis.call('ZREMRANGEBYSCORE',KEYS[2],'-inf',now)
-- A pending drain must not retain a dead boot's stale recorded cardinality.
-- Every live, unexpired owner still participates in the capacity check.
local current=redis.call('ZCARD',KEYS[2])
if removed>0 or current~=recorded then
  if ARGV[6]~='1' then return -2 end
  recorded=current
  redis.call('HSET',KEYS[3],field..':count',recorded)
end
if recorded>=tonumber(ARGV[1]) then return 0 end
if #KEYS>=5 then
  local head=redis.call('ZRANGE',KEYS[4],0,0)[1]
  while head do
    local deadline=redis.call('ZSCORE',KEYS[5],head)
    if deadline and tonumber(deadline)>now then return 0 end
    redis.call('ZREM',KEYS[4],head)
    head=redis.call('ZRANGE',KEYS[4],0,0)[1]
  end
end
redis.call('ZADD',KEYS[1],now+tonumber(ARGV[3]),ARGV[2])
redis.call('PEXPIRE',KEYS[1],ARGV[3])
redis.call('ZADD',KEYS[2],now+tonumber(ARGV[3]),ARGV[2])
redis.call('PEXPIRE',KEYS[2],ARGV[3])
redis.call('HSET',KEYS[3],field..':count',recorded+1)
return 1
`)

var channelPoolRenewScript = redis.NewScript(`
local clock=redis.call('TIME')
local now=clock[1]*1000+math.floor(clock[2]/1000)
if redis.call('HGET',KEYS[3],'generation')~=ARGV[3] then return 0 end
if redis.call('HGET',KEYS[3],'retired:'..ARGV[4])=='1' then return 0 end
local expiry=redis.call('ZSCORE',KEYS[2],ARGV[1])
if not expiry or tonumber(expiry)<=now then return 0 end
redis.call('ZADD',KEYS[2],now+tonumber(ARGV[2]),ARGV[1])
redis.call('PEXPIRE',KEYS[2],ARGV[2])
redis.call('ZADD',KEYS[1],now+tonumber(ARGV[2]),ARGV[1])
redis.call('PEXPIRE',KEYS[1],ARGV[2])
return 1
`)

var channelPoolReleaseScript = redis.NewScript(`
redis.call('ZREM',KEYS[1],ARGV[1])
if redis.call('HGET',KEYS[3],ARGV[3]..':generation')==ARGV[2] then
  local removed=redis.call('ZREM',KEYS[2],ARGV[1])
  if removed>0 then
    local count=tonumber(redis.call('HGET',KEYS[3],ARGV[3]..':count') or '0')
    redis.call('HSET',KEYS[3],ARGV[3]..':count',math.max(0,count-removed))
  end
end
return 1
`)

var channelPoolTelemetryScript = redis.NewScript(`
if redis.call('HGET',KEYS[2],'retired:'..ARGV[4])=='1' then return -1 end
local generation=redis.call('HGET',KEYS[2],'generation')
if not generation then
  if ARGV[5]~='1' then return 0 end
  redis.call('HSET',KEYS[2],'generation',ARGV[3])
elseif tonumber(generation)<tonumber(ARGV[3]) then
  redis.call('HSET',KEYS[2],'generation',ARGV[3])
elseif generation~=ARGV[3] then return -1 end
local clock=redis.call('TIME')
local now=clock[1]*1000+math.floor(clock[2]/1000)
redis.call('ZREMRANGEBYSCORE',KEYS[1],'-inf',now)
redis.call('ZADD',KEYS[1],now+tonumber(ARGV[2]),ARGV[1])
redis.call('PEXPIRE',KEYS[1],ARGV[2])
return 1
`)

func FenceRetiredChannelCapacityBoot(ctx context.Context, channelID int, bootID string) error {
	if bootID == channelPoolPolicies.bootID {
		channelPoolPolicies.Lock()
		policy := channelPoolPolicies.entries[channelID]
		channelPoolPolicies.Unlock()
		if policy != nil {
			policy.mu.Lock()
			policy.retired, policy.blocked = true, true
			for lease := range policy.leases {
				lease.cancel(channelCapacityError(types.ErrorCodeChannelCapacityUnavailable))
			}
			policy.mu.Unlock()
		}
	}
	if common.RedisEnabled {
		if common.RDB == nil {
			return channelCapacityError(types.ErrorCodeChannelCapacityUnavailable)
		}
		return common.RDB.HSet(ctx, channelCapacityControlKey(channelID), "retired:"+bootID, 1).Err()
	}
	return nil
}

// AcquireAllocationChannelCapacity enforces the selected stable allocation's
// pool. Explicit zero owns an unlimited Key pool; nil alone inherits the shared
// channel pool. A positive Key pool never spends a shared channel slot.
func AcquireAllocationChannelCapacity(ctx context.Context, allocation model.ChannelAllocation) (*ChannelCapacityLease, *types.NewAPIError) {
	return acquireAllocationChannelCapacity(ctx, allocation, false)
}

func acquireAllocationChannelCapacity(ctx context.Context, allocation model.ChannelAllocation, queued bool) (*ChannelCapacityLease, *types.NewAPIError) {
	if !channelCapacityEnforcementEnabled() {
		if ctx.Err() != nil {
			return nil, channelWaitContextError(ctx)
		}
		current, err := model.ReadChannelKeyEntriesSnapshot(ctx, allocation.ChannelID)
		if err != nil {
			return nil, types.NewError(err, types.ErrorCodeGetChannelFailed, types.ErrOptionWithSkipRetry())
		}
		position := slices.Index(current.KeyEntryIDs, allocation.EntryID)
		selected, exists := current.ChannelAllocationByPosition(position)
		if !exists || selected.Revision != allocation.Revision || selected.Key != allocation.Key {
			return nil, types.NewError(model.ErrChannelKeyEntryRevisionStale, types.ErrorCodeChannelKeyScopeUnsatisfied, types.ErrOptionWithSkipRetry())
		}
		return acquireUnlimitedChannelCapacity(ctx, allocation.ChannelID, allocation.EntryID), nil
	}
	policy, releasePolicy, apiErr := beginChannelPoolPolicy(ctx, allocation.ChannelID)
	if apiErr != nil {
		return nil, apiErr
	}
	current, exists := policy.allocation(allocation.EntryID)
	if !exists || current.Revision != allocation.Revision || current.Key != allocation.Key {
		releasePolicy()
		return nil, types.NewError(model.ErrChannelKeyEntryRevisionStale, types.ErrorCodeChannelKeyScopeUnsatisfied, types.ErrOptionWithSkipRetry())
	}
	poolEntryID, limit, generation, mayInitialize := policy.target(allocation.EntryID)
	if generation == 0 {
		releasePolicy()
		return nil, channelCapacityError(types.ErrorCodeChannelCapacitySaturated)
	}
	if limit == 0 {
		lease := acquireUnlimitedChannelCapacity(ctx, allocation.ChannelID, allocation.EntryID, func(lease *ChannelCapacityLease) {
			pool := channelCapacityPool{channelID: allocation.ChannelID, entryID: poolEntryID}
			lease.pool = &pool
			lease.poolGeneration = generation
			lease.initializePoolCoordinator = mayInitialize
			bound, cancelRequest := context.WithCancelCause(lease.ctx)
			cancelControl := lease.cancel
			lease.cancel = func(cause error) { cancelControl(cause); cancelRequest(cause) }
			lease.ctx = bound
			policy.attachLease(lease, releasePolicy)
		})
		if lease.Err() != nil {
			err := lease.Err()
			lease.Release()
			return nil, err
		}
		return lease, nil
	}
	pool := channelCapacityPool{channelID: allocation.ChannelID, entryID: poolEntryID}
	if !common.RedisEnabled {
		if !queued {
			localChannelWait.mu.Lock()
			defer localChannelWait.mu.Unlock()
			for _, pending := range localChannelWait.entries {
				if slices.ContainsFunc(pending.candidates, func(candidate ChannelWaitCandidate) bool { return candidate.poolIdentity() == pool }) {
					releasePolicy()
					return nil, channelCapacityError(types.ErrorCodeChannelCapacitySaturated)
				}
			}
		}
		localChannelPools.Lock()
		if localChannelPools.active[pool] >= limit {
			localChannelPools.Unlock()
			releasePolicy()
			return nil, channelCapacityError(types.ErrorCodeChannelCapacitySaturated)
		}
		localChannelPools.active[pool]++
		localChannelPools.Unlock()
		localChannelCapacity.Lock()
		localChannelCapacity.active[allocation.ChannelID]++
		localChannelCapacity.Unlock()
		lease := newChannelCapacityLease(ctx, allocation.ChannelID)
		lease.pool = &pool
		policy.attachLease(lease, releasePolicy)
		lease.trackKey(allocation.EntryID)
		return lease, nil
	}
	if common.RDB == nil {
		releasePolicy()
		return nil, channelCapacityError(types.ErrorCodeChannelCapacityUnavailable)
	}
	owner := channelCapacityOwner(allocation.EntryID)
	totalKey := channelCapacityKey(allocation.ChannelID)
	poolKey := channelCapacityPoolKey(allocation.ChannelID, poolEntryID)
	controlKey := channelCapacityControlKey(allocation.ChannelID)
	started := time.Now()
	commandCtx, cancel := context.WithTimeout(ctx, channelCapacityAdmissionTimeout())
	initialize := 0
	if mayInitialize {
		initialize = 1
	}
	queueKey := fmt.Sprintf("new-api:channel-wait:pool:%d:%d", allocation.ChannelID, poolEntryID)
	admitted, err := channelPoolAcquireScript.Run(commandCtx, common.RDB, []string{totalKey, poolKey, controlKey, queueKey, channelWaitGlobalKey}, limit, owner, channelCapacityLeaseTTL.Milliseconds(), allocation.EntryID, generation, initialize, poolEntryID, channelPoolPolicies.bootID).Int()
	cancel()
	if err != nil || admitted != 1 {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), channelCapacityAdmissionCleanupTimeout)
		_, _ = channelPoolReleaseScript.Run(cleanupCtx, common.RDB, []string{totalKey, poolKey, controlKey}, owner, generation, poolEntryID).Result()
		cleanupCancel()
		if admitted == -2 {
			policy.drain(ctx)
		}
		releasePolicy()
		if err != nil || admitted < 0 {
			return nil, channelCapacityError(types.ErrorCodeChannelCapacityUnavailable)
		}
		return nil, channelCapacityError(types.ErrorCodeChannelCapacitySaturated)
	}
	lease := newChannelCapacityLease(ctx, allocation.ChannelID)
	lease.client, lease.key, lease.owner, lease.done = common.RDB, totalKey, owner, make(chan struct{})
	lease.pool, lease.poolKey, lease.poolGeneration = &pool, poolKey, generation
	policy.attachLease(lease, releasePolicy)
	lease.leaseExpiry.Store(started.Add(channelCapacityLeaseTTL).UnixNano())
	lease.trackKey(allocation.EntryID)
	go lease.maintain()
	return lease, nil
}

func (l *ChannelCapacityLease) releasePool() {
	if l.pool == nil {
		return
	}
	if l.client != nil {
		ctx, cancel := context.WithTimeout(context.Background(), channelCapacityRedisTimeout)
		defer cancel()
		_, _ = channelPoolReleaseScript.Run(ctx, l.client, []string{l.key, l.poolKey, channelCapacityControlKey(l.channelID)}, l.owner, l.poolGeneration, strconv.FormatInt(l.pool.entryID, 10)).Result()
		_ = l.client.Publish(ctx, channelWaitNotifications, "release").Err()
		return
	}
	localChannelPools.Lock()
	localChannelPools.active[*l.pool]--
	if localChannelPools.active[*l.pool] == 0 {
		delete(localChannelPools.active, *l.pool)
	}
	localChannelPools.Unlock()
}
