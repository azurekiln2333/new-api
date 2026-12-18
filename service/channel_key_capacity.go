package service

import (
	"context"
	"fmt"
	"slices"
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

// The live Redis TTL ZSET is the single source of truth. Admission never
// depends on durable generation, pending-drain or recorded-count state: a dead
// boot's entries expire from the ZSET on their own. KEYS[3]/KEYS[4] are the
// optional wait queue/global keys that keep a queued request ahead of a fresh
// acquisition.
var channelPoolAcquireScript = redis.NewScript(channelCapacityOwnerLua + `
local clock=redis.call('TIME')
local now=clock[1]*1000+math.floor(clock[2]/1000)
if not capacityAllowed(ARGV[2]) then return -1 end
capacityReap(KEYS[1],now)
capacityReap(KEYS[2],now)
local expiry=redis.call('ZSCORE',KEYS[2],ARGV[2])
if expiry and tonumber(expiry)>now then return 1 end
local current=redis.call('ZCOUNT',KEYS[2],'('..now,'+inf')
if current>=tonumber(ARGV[1]) then return 0 end
if #KEYS>=4 then
  local head=redis.call('ZRANGE',KEYS[3],0,0)[1]
  while head do
    local deadline=redis.call('ZSCORE',KEYS[4],head)
    if deadline and tonumber(deadline)>now then return 0 end
    redis.call('ZREM',KEYS[3],head)
    head=redis.call('ZRANGE',KEYS[3],0,0)[1]
  end
end
local lease=now+tonumber(ARGV[3])
capacityAdd(KEYS[1],ARGV[2],lease,ARGV[3])
capacityAdd(KEYS[2],ARGV[2],lease,ARGV[3])
return 1
`)

var channelPoolRenewScript = redis.NewScript(channelCapacityOwnerLua + `
local clock=redis.call('TIME')
local now=clock[1]*1000+math.floor(clock[2]/1000)
if not capacityAllowed(ARGV[1]) then return 0 end
capacityReap(KEYS[1],now)
capacityReap(KEYS[2],now)
if #KEYS>=3 and redis.call('HGET',KEYS[3],'retired:'..ARGV[3])=='1' then return 0 end
local expiry=redis.call('ZSCORE',KEYS[2],ARGV[1])
if not expiry or tonumber(expiry)<=now then return 0 end
capacityAdd(KEYS[2],ARGV[1],now+tonumber(ARGV[2]),ARGV[2])
capacityAdd(KEYS[1],ARGV[1],now+tonumber(ARGV[2]),ARGV[2])
return 1
`)

var channelPoolReleaseScript = channelCapacityReleaseScript

// channelCapacityPoolReleaseOneKeyScript removes one exact member from the
// channel total key when no pool key was written (a pool-0 candidate).
var channelCapacityPoolReleaseOneKeyScript = redis.NewScript(`
for _,owner in ipairs(ARGV) do
  redis.call('ZREM',KEYS[1],owner)
end
return 1
`)

// channelPoolTelemetryScript records the unlimited-lease marker. It keeps the
// existing KEYS[2]=control key so a retired boot is fenced, but never reads or
// writes durable generation or count fields.
var channelPoolTelemetryScript = redis.NewScript(channelCapacityOwnerLua + `
if not capacityAllowed(ARGV[1]) then return -1 end
if redis.call('HGET',KEYS[2],'retired:'..ARGV[3])=='1' then return -1 end
local clock=redis.call('TIME')
local now=clock[1]*1000+math.floor(clock[2]/1000)
capacityReap(KEYS[1],now)
capacityAdd(KEYS[1],ARGV[1],now+tonumber(ARGV[2]),ARGV[2])
return 1
`)

func FenceRetiredChannelCapacityBoot(ctx context.Context, channelID int, bootID string) error {
	if bootID == channelPoolPolicies.bootID {
		channelPoolPolicies.Lock()
		policy := channelPoolPolicies.entries[channelID]
		channelPoolPolicies.Unlock()
		if policy != nil {
			policy.retire()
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

// retire stops local owners of a fenced boot and wakes them with the existing
// unavailable error. New requests still admit from the live Redis pool.
func (p *channelPoolPolicy) retire() {
	p.mu.Lock()
	p.retired = true
	for lease := range p.leases {
		lease.cancel(channelCapacityError(types.ErrorCodeChannelCapacityUnavailable))
	}
	p.mu.Unlock()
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
		current, err := model.ReadChannelKeyEntriesForAdmission(ctx, allocation.ChannelID)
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
	target, apiErr := policy.resolveTarget(ctx, allocation, false)
	if apiErr != nil {
		releasePolicy()
		return nil, apiErr
	}
	poolEntryID, limit := target.poolEntryID, target.limit
	if limit == 0 {
		lease := acquireUnlimitedChannelCapacity(ctx, allocation.ChannelID, allocation.EntryID, func(lease *ChannelCapacityLease) {
			pool := channelCapacityPool{channelID: allocation.ChannelID, entryID: poolEntryID}
			lease.pool = &pool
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
	started := time.Now()
	commandCtx, cancel := context.WithTimeout(ctx, channelCapacityAdmissionTimeout())
	if err := ensureChannelCapacityNodeClaimed(commandCtx, common.RDB); err != nil {
		cancel()
		releasePolicy()
		if ctx.Err() == nil {
			logChannelCapacityRedisError(ctx, allocation.ChannelID, channelCapacityAdmissionPhase, channelCapacityRedisErrorClass(err))
		}
		return nil, channelCapacityError(types.ErrorCodeChannelCapacityUnavailable)
	}
	queueKey := fmt.Sprintf("new-api:channel-wait:pool:%d:%d", allocation.ChannelID, poolEntryID)
	admitted, err := channelPoolAcquireScript.Run(commandCtx, common.RDB, []string{totalKey, poolKey, queueKey, channelWaitGlobalKey}, limit, owner, channelCapacityLeaseTTL.Milliseconds()).Int()
	cancel()
	if err != nil || admitted != 1 {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), channelCapacityAdmissionCleanupTimeout)
		_, cleanupErr := channelPoolReleaseScript.Run(cleanupCtx, common.RDB, []string{totalKey, poolKey}, owner).Result()
		cleanupCancel()
		if cleanupErr != nil {
			scheduleChannelPoolOwnerCleanup(common.RDB, allocation.ChannelID, poolEntryID, poolKey, owner, started.Add(channelCapacityLeaseTTL), channelCapacityRedisErrorClass(cleanupErr))
		}
		releasePolicy()
		if err != nil || admitted < 0 {
			return nil, channelCapacityError(types.ErrorCodeChannelCapacityUnavailable)
		}
		return nil, channelCapacityError(types.ErrorCodeChannelCapacitySaturated)
	}
	lease := newChannelCapacityLease(ctx, allocation.ChannelID)
	lease.client, lease.key, lease.owner, lease.done = common.RDB, totalKey, owner, make(chan struct{})
	lease.pool, lease.poolKey = &pool, poolKey
	policy.attachLease(lease, releasePolicy)
	lease.leaseExpiry.Store(started.Add(channelCapacityLeaseTTL).UnixNano())
	lease.trackKey(allocation.EntryID)
	go lease.maintain()
	return lease, nil
}

func scheduleChannelPoolOwnerCleanup(client *redis.Client, channelID int, poolEntryID int64, poolKey string, owner string, leaseExpiry time.Time, errorClass string) {
	pool := channelCapacityPool{channelID: channelID, entryID: poolEntryID}
	lease := &ChannelCapacityLease{
		channelID: channelID,
		pool:      &pool,
		client:    client,
		key:       channelCapacityKey(channelID),
		poolKey:   poolKey,
		owner:     owner,
	}
	lease.leaseExpiry.Store(leaseExpiry.UnixNano())
	lease.scheduleReleaseCleanup(false, false, errorClass)
}

func (l *ChannelCapacityLease) releasePool() {
	if l.pool == nil {
		return
	}
	if l.client != nil {
		ctx, cancel := context.WithTimeout(context.Background(), channelCapacityRedisTimeout)
		_, err := channelPoolReleaseScript.Run(ctx, l.client, []string{l.key, l.poolKey}, l.redisOwnerMembers()...).Result()
		cancel()
		if err != nil {
			l.scheduleReleaseCleanup(false, false, channelCapacityRedisErrorClass(err))
		}
		publishCtx, publishCancel := context.WithTimeout(context.Background(), channelCapacityTelemetryTimeout)
		_ = l.client.Publish(publishCtx, channelWaitNotifications, "release").Err()
		publishCancel()
		return
	}
	localChannelPools.Lock()
	localChannelPools.active[*l.pool]--
	if localChannelPools.active[*l.pool] == 0 {
		delete(localChannelPools.active, *l.pool)
	}
	localChannelPools.Unlock()
}
