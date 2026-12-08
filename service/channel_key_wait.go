package service

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/google/uuid"
)

func (c ChannelWaitCandidate) poolIdentity() channelCapacityPool {
	entryID := int64(0)
	if c.Allocation.MaxConcurrentRequests != nil {
		entryID = c.Allocation.EntryID
	}
	return channelCapacityPool{channelID: c.ChannelID, entryID: entryID}
}

func (c ChannelWaitCandidate) queueKey() string {
	if c.Allocation.EntryID <= 0 {
		return channelWaitQueueKey(c.ChannelID)
	}
	identity := c.poolIdentity()
	return fmt.Sprintf("new-api:channel-wait:pool:%d:%d", identity.channelID, identity.entryID)
}

func (c ChannelWaitCandidate) busyKey() string {
	if c.Allocation.EntryID <= 0 {
		return channelWaitBusyKey(c.ChannelID)
	}
	identity := c.poolIdentity()
	return fmt.Sprintf("new-api:channel-wait:pool-busy:%d:%d", identity.channelID, identity.entryID)
}

type channelPoolWaitReservation struct {
	allocation model.ChannelAllocation
	pool channelCapacityPool
	limit int
	generation int64
	initialize int
	policy *channelPoolPolicy
	release func()
}

func (l *ChannelCapacityLease) waitBusyRedisKey() string {
	if l.waitBusyKey != "" {
		return l.waitBusyKey
	}
	return channelWaitBusyKey(l.channelID)
}

// Pool candidates retain the exact stable allocation they reserved. The limit
// is resolved by the same policy guard as immediate admission; the queue never
// reserves a channel and redraws a different Key after granting it.
func (c *channelWaitCoordinator) dispatchPoolEntriesLocked(now time.Time) []*channelWaitEntry {
	var pending, legacy []*channelWaitEntry
	blocked := make(map[channelCapacityPool]bool)
	for _, entry := range c.entries {
		if !slices.ContainsFunc(entry.candidates, func(candidate ChannelWaitCandidate) bool { return candidate.Allocation.EntryID > 0 }) {
			legacy = append(legacy, entry)
			continue
		}
		if entry.ctx.Err() != nil {
			entry.result <- channelWaitResult{err: channelWaitContextError(entry.ctx)}
			if c.client != nil {
				c.removeRedis(entry)
			}
			continue
		}
		var grant *ChannelWaitGrant
		var apiErr *types.NewAPIError
		if c.client != nil {
			grant, apiErr = c.tryRedisPools(entry)
		} else {
			for _, candidate := range entry.candidates {
				identity := candidate.poolIdentity()
				if blocked[identity] {
					continue
				}
				gate := c.poolBusy[identity]
				if gate != nil && gate.probe == "" && !now.Before(gate.expires) {
					delete(c.poolBusy, identity)
					gate = nil
				}
				if gate != nil && (gate.probe != "" || now.Before(gate.until)) {
					continue
				}
				lease, err := acquireAllocationChannelCapacity(entry.leaseCtx, candidate.Allocation, true)
				if err != nil {
					if err.GetErrorCode() != types.ErrorCodeChannelCapacitySaturated {
						apiErr = err
					}
					continue
				}
				lease.waitCoordinator = c
				if gate != nil {
					gate.probe = entry.id
					lease.waitProbeOwner = entry.id
				}
				grant = &ChannelWaitGrant{ChannelID: candidate.ChannelID, Lease: lease, Allocation: candidate.Allocation}
				break
			}
		}
		if grant != nil || apiErr != nil {
			if c.client != nil {
				c.removeRedis(entry)
			}
			entry.result <- channelWaitResult{grant: grant, err: apiErr}
			continue
		}
		for _, candidate := range entry.candidates {
			blocked[candidate.poolIdentity()] = true
		}
		pending = append(pending, entry)
	}
	c.entries = legacy
	return pending
}

func (c *channelWaitCoordinator) tryRedisPools(entry *channelWaitEntry) (*ChannelWaitGrant, *types.NewAPIError) {
	reservations := make([]channelPoolWaitReservation, 0, len(entry.candidates))
	for _, candidate := range entry.candidates {
		policy, release, apiErr := beginChannelPoolPolicy(entry.ctx, candidate.ChannelID)
		if apiErr != nil {
			continue
		}
		poolID, limit, generation, initialize := policy.target(candidate.Allocation.EntryID)
		if generation == 0 {
			release()
			continue
		}
		// A policy change that moves this allocation to another pool must be
		// re-queued by the caller under its original waiter/deadline.
		if poolID != candidate.poolIdentity().entryID {
			release()
			for _, reserved := range reservations {
				reserved.release()
			}
			return nil, channelCapacityError(types.ErrorCodeChannelCapacityUnavailable)
		}
		reserved := channelPoolWaitReservation{allocation: candidate.Allocation, pool: candidate.poolIdentity(), limit: limit, generation: generation, policy: policy, release: release}
		if initialize {
			reserved.initialize = 1
		}
		reservations = append(reservations, reserved)
	}
	if len(reservations) == 0 {
		return nil, nil
	}
	owner := uuid.NewString()
	keys := []string{channelWaitGlobalKey, channelWaitUserKey(entry.userID), channelWaitGrantKey(owner)}
	args := []any{entry.id, owner, channelCapacityLeaseTTL.Milliseconds(), channelWaitNotifications, channelPoolPolicies.bootID}
	for _, reserved := range reservations {
		candidate := ChannelWaitCandidate{ChannelID: reserved.allocation.ChannelID, Allocation: reserved.allocation}
		keys = append(keys, candidate.queueKey(), channelCapacityPoolKey(reserved.pool.channelID, reserved.pool.entryID), channelCapacityKey(reserved.pool.channelID), channelCapacityControlKey(reserved.pool.channelID), candidate.busyKey())
		args = append(args, reserved.limit, reserved.generation, reserved.initialize, reserved.pool.entryID, reserved.allocation.EntryID)
	}
	ctx, cancel := context.WithTimeout(entry.ctx, channelCapacityAdmissionTimeout())
	started := time.Now()
	result, err := c.client.Eval(ctx, channelPoolWaitAcquireLua, keys, args...).Int64Slice()
	cancel()
	selected := -1
	if err == nil && len(result) == 2 && result[0] > 0 && result[0] <= int64(len(reservations)) {
		selected = int(result[0])-1
	}
	for index, reserved := range reservations {
		if index == selected {
			continue
		}
		if err != nil {
			cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), channelCapacityAdmissionCleanupTimeout)
			member := fmt.Sprintf("%s|%d", owner, reserved.allocation.EntryID)
			_, _ = channelPoolReleaseScript.Run(cleanupCtx, c.client, []string{channelCapacityKey(reserved.pool.channelID), channelCapacityPoolKey(reserved.pool.channelID, reserved.pool.entryID), channelCapacityControlKey(reserved.pool.channelID)}, member, reserved.generation, reserved.pool.entryID).Result()
			_, _ = channelWaitProbeScript.Run(cleanupCtx, c.client, []string{ChannelWaitCandidate{ChannelID: reserved.pool.channelID, Allocation: reserved.allocation}.busyKey()}, member, "release", channelWaitNotifications).Result()
			cleanupCancel()
		}
		if len(result) == 2 && result[0] == -2 && result[1] == int64(index+1) {
			reserved.policy.drain(entry.ctx)
		}
		reserved.release()
	}
	if err != nil || len(result) != 2 || result[0] < -1 {
		return nil, channelCapacityError(types.ErrorCodeChannelCapacityUnavailable)
	}
	if result[0] == -1 {
		return nil, channelCapacityError(types.ErrorCodeChannelCapacityWaitTimeout)
	}
	if selected < 0 {
		return nil, nil
	}
	reserved := reservations[selected]
	owner = fmt.Sprintf("%s|%d", owner, reserved.allocation.EntryID)
	// Retain the stable entry suffix for the existing batched Key metrics.
	// The random owner itself remains unchanged across replay and release.
	lease := newChannelCapacityLease(entry.leaseCtx, reserved.pool.channelID)
	lease.client, lease.key, lease.owner, lease.done = c.client, channelCapacityKey(reserved.pool.channelID), owner, make(chan struct{})
	lease.pool, lease.poolKey, lease.poolGeneration = &reserved.pool, channelCapacityPoolKey(reserved.pool.channelID, reserved.pool.entryID), reserved.generation
	reserved.policy.attachLease(lease, reserved.release)
	lease.leaseExpiry.Store(started.Add(channelCapacityLeaseTTL).UnixNano())
	lease.waitCoordinator = c
	lease.waitBusyKey = ChannelWaitCandidate{ChannelID: reserved.pool.channelID, Allocation: reserved.allocation}.busyKey()
	if result[1] == 1 {
		lease.waitProbeOwner = owner
		lease.probeExpiry.Store(started.Add(channelCapacityLeaseTTL).UnixNano())
	}
	lease.trackKey(reserved.allocation.EntryID)
	go lease.maintain()
	return &ChannelWaitGrant{ChannelID: reserved.pool.channelID, Lease: lease, Allocation: reserved.allocation}, nil
}

const channelPoolWaitAcquireLua = `
local clock=redis.call('TIME')
local now=clock[1]*1000+math.floor(clock[2]/1000)
local receipt=redis.call('HMGET',KEYS[3],'owner','index','probe')
if receipt[1] then
  local index=tonumber(receipt[2])
  local probe=tonumber(receipt[3])
  if receipt[1]~=ARGV[2] or not index or index<1 or index>(#KEYS-3)/5 or (probe~=0 and probe~=1) then return {-2,0} end
  local i=4+(index-1)*5
  local a=6+(index-1)*5
  local member=ARGV[2]..'|'..ARGV[a+4]
  if redis.call('HGET',KEYS[i+3],'retired:'..ARGV[5])=='1' then return {-3,index} end
  if redis.call('HGET',KEYS[i+3],'generation')~=ARGV[a+1] then return {-2,index} end
  local expiry=redis.call('ZSCORE',KEYS[i+1],member)
  if not expiry or tonumber(expiry)<=now then return {-2,index} end
  if probe==1 then
    local gate=redis.call('HMGET',KEYS[i+4],'probe','probe_until')
    if gate[1]~=member or (tonumber(gate[2]) or 0)<=now then return {-2,index} end
  end
  return {index,probe}
end
local expiry=redis.call('ZSCORE',KEYS[1],ARGV[1])
if not expiry or tonumber(expiry)<=now then return {-1,0} end
for i=4,#KEYS,5 do
  local index=(i-4)/5+1
  local a=6+(index-1)*5
  local member=ARGV[2]..'|'..ARGV[a+4]
  local generation=redis.call('HGET',KEYS[i+3],'generation')
  if redis.call('HGET',KEYS[i+3],'retired:'..ARGV[5])=='1' then return {-3,index} end
  if not generation then
    if ARGV[a+2]~='1' then return {-2,index} end
    redis.call('HSET',KEYS[i+3],'generation',ARGV[a+1])
  elseif tonumber(generation)<tonumber(ARGV[a+1]) then
    redis.call('HSET',KEYS[i+3],'generation',ARGV[a+1])
  elseif generation~=ARGV[a+1] then return {-2,index} end
  local field=ARGV[a+3]
  if redis.call('HGET',KEYS[i+3],field..':generation')~=ARGV[a+1] then
    redis.call('DEL',KEYS[i+1])
    redis.call('HSET',KEYS[i+3],field..':generation',ARGV[a+1],field..':count',0)
  end
  local count=tonumber(redis.call('HGET',KEYS[i+3],field..':count') or '0')
  if redis.call('EXISTS',KEYS[i+1])==0 and count>0 then return {-2,index} end
  count=math.max(0,count-redis.call('ZREMRANGEBYSCORE',KEYS[i+1],'-inf',now))
  redis.call('HSET',KEYS[i+3],field..':count',count)
  if redis.call('ZCARD',KEYS[i+1])~=count then return {-2,index} end
  local head=redis.call('ZRANGE',KEYS[i],0,0)[1]
  while head do
    local alive=redis.call('ZSCORE',KEYS[1],head)
    if alive and tonumber(alive)>now then break end
    redis.call('ZREM',KEYS[i],head)
    head=redis.call('ZRANGE',KEYS[i],0,0)[1]
  end
  if head==ARGV[1] then
    local gate=redis.call('HMGET',KEYS[i+4],'until','probe_until')
    local limit=tonumber(ARGV[a])
    if now>=(tonumber(gate[1]) or 0) and now>=(tonumber(gate[2]) or 0) and (limit<=0 or count<limit) then
      redis.call('ZADD',KEYS[i+1],now+tonumber(ARGV[3]),member)
      redis.call('PEXPIRE',KEYS[i+1],ARGV[3])
      redis.call('ZADD',KEYS[i+2],now+tonumber(ARGV[3]),member)
      redis.call('PEXPIRE',KEYS[i+2],ARGV[3])
      redis.call('HSET',KEYS[i+3],field..':count',count+1)
      local probe=0
      if gate[1] then
        redis.call('HSET',KEYS[i+4],'probe',member,'probe_until',now+tonumber(ARGV[3]))
        redis.call('PEXPIRE',KEYS[i+4],600000)
        probe=1
      end
      redis.call('HSET',KEYS[3],'owner',ARGV[2],'index',index,'probe',probe)
      redis.call('PEXPIRE',KEYS[3],ARGV[3])
      redis.call('ZREM',KEYS[1],ARGV[1]); redis.call('ZREM',KEYS[2],ARGV[1])
      for j=4,#KEYS,5 do redis.call('ZREM',KEYS[j],ARGV[1]) end
      redis.call('PUBLISH',ARGV[4],'grant')
      return {index,probe}
    end
  end
end
return {0,0}
`
