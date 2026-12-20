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

// channelCapacityPools is the process-local pool accounting table guarded by
// localChannelPools. `active` holds the named pools: pool 0 (`entryID` 0) is
// the channel's shared pool as spent by inherited Keys, and every other pool
// is a positive-override Key's own numbered pool `<channel, entry>`.
// `directActive` holds channel-path attempts (AcquireChannelCapacity), which
// also spend the channel's shared limit. The two are kept apart so a reader
// can verify that pool 0 equals the inherited Key attributions and
// directActive equals the unattributed channel totals. Pass it by pointer
// only, because it holds a Mutex.
type channelCapacityPools struct {
	sync.Mutex
	active       map[channelCapacityPool]int
	directActive map[int]int
}

func (p *channelCapacityPools) poolLimitReachedLocked(channelID int, pool *channelCapacityPool, limit int) bool {
	if pool != nil && pool.entryID > 0 {
		return p.active[*pool] >= limit
	}
	return p.directActive[channelID]+p.active[sharedPool(channelID)] >= limit
}

// sharedPool is the pool-0 identity of a channel's shared pool.
func sharedPool(channelID int) channelCapacityPool {
	return channelCapacityPool{channelID: channelID}
}

// admitLocked publishes one admitted local attempt in the pool that holds its
// slot: directActive when pool is nil (a channel-path attempt), the named
// pool otherwise (pool 0 for an inherited Key, the numbered pool for a
// positive Key). A pooled lease records its pool identity for releasePool.
// The caller holds localChannelCapacity and localChannelPools.
func (p *channelCapacityPools) admitLocked(channelID int, pool *channelCapacityPool, poolKey *string) {
	if pool == nil {
		p.directActive[channelID]++
		return
	}
	p.active[*pool]++
	if pool.entryID > 0 && poolKey != nil {
		*poolKey = channelCapacityPoolKey(pool.channelID, pool.entryID)
	}
}

// releaseLocked drops one admitted local attempt from its pool.
func (p *channelCapacityPools) releaseLocked(pool *channelCapacityPool, channelID int) {
	if pool == nil {
		if p.directActive[channelID]--; p.directActive[channelID] == 0 {
			delete(p.directActive, channelID)
		}
		return
	}
	if p.active[*pool]--; p.active[*pool] == 0 {
		delete(p.active, *pool)
	}
}

var localChannelPools = &channelCapacityPools{active: make(map[channelCapacityPool]int), directActive: make(map[int]int)}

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
var channelPoolAcquireScript = redis.NewScript(`
local clock=redis.call('TIME')
local now=clock[1]*1000+math.floor(clock[2]/1000)
redis.call('ZREMRANGEBYSCORE',KEYS[2],'-inf',now)
local expiry=redis.call('ZSCORE',KEYS[2],ARGV[2])
if expiry and tonumber(expiry)>now then return 1 end
local current=redis.call('ZCARD',KEYS[2])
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
redis.call('ZADD',KEYS[1],lease,ARGV[2])
redis.call('PEXPIRE',KEYS[1],ARGV[3])
redis.call('ZADD',KEYS[2],lease,ARGV[2])
redis.call('PEXPIRE',KEYS[2],ARGV[3])
return 1
`)

var channelPoolRenewScript = redis.NewScript(`
local clock=redis.call('TIME')
local now=clock[1]*1000+math.floor(clock[2]/1000)
if #KEYS>=3 and redis.call('HGET',KEYS[3],'retired:'..ARGV[3])=='1' then return 0 end
local expiry=redis.call('ZSCORE',KEYS[2],ARGV[1])
if not expiry or tonumber(expiry)<=now then return 0 end
redis.call('ZADD',KEYS[2],now+tonumber(ARGV[2]),ARGV[1])
redis.call('PEXPIRE',KEYS[2],ARGV[2])
redis.call('ZADD',KEYS[1],now+tonumber(ARGV[2]),ARGV[1])
redis.call('PEXPIRE',KEYS[1],ARGV[2])
return 1
`)

// Pool releases go through the shared owner protocol so the node owner index,
// not only the ZSET, drops the exact member. A raw ZREM would leave an index
// entry the manual concurrency refresh cannot resolve.
var channelPoolReleaseScript = redis.NewScript(channelCapacityOwnerLua + `
for _,owner in ipairs(ARGV) do
  capacityRemove(KEYS[1],owner)
  capacityRemove(KEYS[2],owner)
end
if redis.call('ZCARD',KEYS[2])==0 then
  redis.call('DEL',KEYS[2])
end
return 1
`)

// channelCapacityPoolReleaseOneKeyScript removes one exact member from the
// channel total key when no pool key was written (a pool-0 candidate).
var channelCapacityPoolReleaseOneKeyScript = redis.NewScript(channelCapacityOwnerLua + `
for _,owner in ipairs(ARGV) do
  capacityRemove(KEYS[1],owner)
end
return 1
`)

// channelPoolTelemetryScript records the unlimited-lease marker. It keeps the
// existing KEYS[2]=control key so a retired boot is fenced, but never reads or
// writes durable generation or count fields.
var channelPoolTelemetryScript = redis.NewScript(`
if redis.call('HGET',KEYS[2],'retired:'..ARGV[3])=='1' then return -1 end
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

// queueHasLocalWaiter reports whether a live local waiter holds this pool as
// a candidate. The caller holds localChannelIdle, which guards the local
// coordinator's entries and their candidate lists against concurrent remove.
func queueHasLocalWaiter(pool channelCapacityPool) bool {
	localChannelWait.mu.Lock()
	defer localChannelWait.mu.Unlock()
	for _, pending := range localChannelWait.entries {
		if pending.ctx.Err() != nil {
			continue
		}
		if slices.ContainsFunc(pending.candidates, func(candidate ChannelWaitCandidate) bool { return candidate.poolIdentity() == pool }) {
			return true
		}
	}
	return false
}

// AcquireAllocationChannelCapacity enforces the selected stable allocation's
// pool. Explicit zero owns an unlimited Key pool; nil alone inherits the shared
// channel pool. A positive Key pool never spends a shared channel slot.
func AcquireAllocationChannelCapacity(ctx context.Context, allocation model.ChannelAllocation) (*ChannelCapacityLease, *types.NewAPIError) {
	return acquireAllocationChannelCapacity(ctx, allocation, false, false)
}

// acquireAllocationChannelCapacity admits one attempt in the resolved pool.
// waiterSerialized is true only for a queue probe that already holds
// localChannelIdle; queued is true when the caller is the wait queue itself.
func acquireAllocationChannelCapacity(ctx context.Context, allocation model.ChannelAllocation, queued, waiterSerialized bool) (*ChannelCapacityLease, *types.NewAPIError) {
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
			// An inherited Key (no override) on an unlimited channel still
			// spends the shared channel pool; an explicit-zero Key holds no
			// pool slot.
			lease.inheritedUnlimited = allocation.MaxConcurrentRequests == nil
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
		if !waiterSerialized {
			// Same lock order as the legacy channel path: localChannelIdle, then
			// the capacity locks. A waiter inside a lease's final cleanup or a
			// concurrent admission on another channel holds this lock briefly;
			// wait for it instead of reporting saturated, then decide from the
			// real occupancy of this pool.
			localChannelIdle.Lock()
			defer localChannelIdle.Unlock()
		}
		if !queued && queueHasLocalWaiter(pool) {
			releasePolicy()
			return nil, channelCapacityError(types.ErrorCodeChannelCapacitySaturated)
		} // One critical section under the outer capacity lock publishes the pool,
		// the channel total and the Key attribution together, so a local reader
		// never sees a half-admitted lease. Exactly what is taken is recorded
		// on the lease: its numbered pool slot, the channel total and its Key.
		localChannelCapacity.Lock()
		localChannelPools.Lock()
		if localChannelPools.active[pool] >= limit {
			localChannelPools.Unlock()
			localChannelCapacity.Unlock()
			releasePolicy()
			return nil, channelCapacityError(types.ErrorCodeChannelCapacitySaturated)
		}
		lease := newChannelCapacityLease(ctx, allocation.ChannelID)
		lease.pool, lease.entryID, lease.memoryAdmitted = &pool, allocation.EntryID, true
		localChannelPools.admitLocked(allocation.ChannelID, lease.pool, &lease.poolKey)
		lease.localPool = lease.pool
		localChannelCapacity.active[allocation.ChannelID]++
		lease.localTotal = true
		trackKeyLocked(allocation.ChannelID, allocation.EntryID)
		lease.localKey = true
		localChannelPools.Unlock()
		localChannelCapacity.Unlock()
		policy.attachLease(lease, releasePolicy)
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
	// Redis admission registers exactly the local shadow slots it takes: one
	// channel total, one Key attribution and one named pool slot, pool 0 for
	// an inherited Key or the Key's own numbered pool `pool:ch:entry` for a
	// positive override. An explicit-zero Key never reaches here (it is the
	// unlimited path, holding no pool slot).
	localChannelCapacity.Lock()
	localChannelPools.Lock()
	localChannelCapacity.active[allocation.ChannelID]++
	lease.localTotal = true
	localChannelPools.admitLocked(allocation.ChannelID, lease.pool, &lease.poolKey)
	lease.localPool = lease.pool
	trackKeyLocked(allocation.ChannelID, allocation.EntryID)
	lease.localKey = true
	localChannelPools.Unlock()
	localChannelCapacity.Unlock()
	lease.entryID = allocation.EntryID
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
		// The shared owner is gone; the local shadow slots this lease published
		// for this process must go with it, or a later local sample reports a
		// holder that no longer exists.
		l.releaseLocalMemory()
	} else {
		l.releaseLocalMemory()
	}
	localChannelWait.notify()
}
