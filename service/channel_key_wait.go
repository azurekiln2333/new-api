package service

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/go-redis/redis/v8"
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
	pool       channelCapacityPool
	limit      int
	generation int64
	initialize int
	policy     *channelPoolPolicy
	release    func()
}

type channelPoolWaitAttempt struct {
	reservations []channelPoolWaitReservation
	owner        string
	started      time.Time
	command      *redis.Cmd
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
	attempts := make(map[*channelWaitEntry]*channelPoolWaitAttempt)
	if c.client != nil {
		pipe := c.client.Pipeline()
		for _, entry := range c.entries {
			if entry.ctx.Err() == nil && slices.ContainsFunc(entry.candidates, func(candidate ChannelWaitCandidate) bool { return candidate.Allocation.EntryID > 0 }) {
				attempts[entry] = c.prepareRedisPoolWait(entry, pipe, context.Background())
			}
		}
		ctx, cancel := context.WithTimeout(context.Background(), channelCapacityAdmissionTimeout())
		_, _ = pipe.Exec(ctx)
		cancel()
	}
	for _, entry := range c.entries {
		if entry.ctx.Err() == nil && len(entry.candidates) == 0 {
			if c.client != nil {
				c.removeRedis(entry)
			}
			entry.result <- channelWaitResult{err: types.NewError(model.ErrChannelKeyEntryRevisionStale, types.ErrorCodeChannelKeyScopeUnsatisfied, types.ErrOptionWithSkipRetry())}
			continue
		}
		if attempts[entry] == nil && !slices.ContainsFunc(entry.candidates, func(candidate ChannelWaitCandidate) bool { return candidate.Allocation.EntryID > 0 }) {
			legacy = append(legacy, entry)
			continue
		}
		if entry.ctx.Err() != nil {
			if attempt := attempts[entry]; attempt != nil {
				grant, _, _ := c.finishRedisPoolWait(entry, attempt)
				if grant != nil {
					grant.Lease.Release()
				}
			}
			entry.result <- channelWaitResult{err: channelWaitContextError(entry.ctx)}
			if c.client != nil {
				c.removeRedis(entry)
			}
			continue
		}
		var grant *ChannelWaitGrant
		var apiErr *types.NewAPIError
		if c.client != nil {
			var retry bool
			grant, apiErr, retry = c.finishRedisPoolWait(entry, attempts[entry])
			if retry && apiErr == nil {
				retryPipe := c.client.Pipeline()
				retryAttempt := c.prepareRedisPoolWait(entry, retryPipe, context.Background())
				retryCtx, retryCancel := context.WithTimeout(context.Background(), channelCapacityAdmissionTimeout())
				_, _ = retryPipe.Exec(retryCtx)
				retryCancel()
				grant, apiErr, _ = c.finishRedisPoolWait(entry, retryAttempt)
			}
		} else {
			start := entry.candidateOffset
			end := min(start+channelWaitCandidateBatch, len(entry.candidates))
			entry.candidateOffset = end % len(entry.candidates)
			deleted := make(map[int]bool)
			for index := start; index < end; index++ {
				candidate := entry.candidates[index]
				if candidate.Allocation.EntryID <= 0 {
					continue
				}
				policy, release, policyErr := beginChannelPoolPolicy(entry.ctx, candidate.ChannelID)
				if policyErr != nil {
					continue
				}
				current, exists := policy.allocation(candidate.Allocation.EntryID)
				release()
				if !exists {
					deleted[index] = true
					continue
				}
				candidate.Allocation = current
				entry.candidates[index] = candidate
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
					if errors.Is(err, model.ErrChannelKeyEntryRevisionStale) {
						// This Key can be removed between the snapshot read above and
						// its guarded re-read. Only a confirmed removal drops the
						// candidate; a revision change keeps it with the fresh identity.
						fresh, releaseFresh, freshErr := beginChannelPoolPolicy(entry.ctx, candidate.ChannelID)
						if freshErr != nil {
							apiErr = freshErr
							break
						}
						current, exists := fresh.allocation(candidate.Allocation.EntryID)
						releaseFresh()
						if !exists {
							deleted[index] = true
							continue
						}
						candidate.Allocation = current
						entry.candidates[index] = candidate
						lease, err = acquireAllocationChannelCapacity(entry.leaseCtx, candidate.Allocation, true)
					}
					if err != nil {
						if err.GetErrorCode() != types.ErrorCodeChannelCapacitySaturated {
							apiErr = err
							break
						}
						continue
					}
					}
					if err.GetErrorCode() != types.ErrorCodeChannelCapacitySaturated {
						apiErr = err
						break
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
			if len(deleted) > 0 {
				kept := make([]ChannelWaitCandidate, 0, len(entry.candidates)-len(deleted))
				for index, candidate := range entry.candidates {
					if !deleted[index] {
						kept = append(kept, candidate)
					}
				}
				// A removed Key must not keep blocking its shared pool for the
				// surviving siblings, and every survivor shifted position.
				entry.candidates = kept
				entry.candidateOffset = 0
			}
		}
		if entry.ctx.Err() == nil && len(entry.candidates) == 0 {
			if c.client != nil {
				c.removeRedis(entry)
			}
			entry.result <- channelWaitResult{err: types.NewError(model.ErrChannelKeyEntryRevisionStale, types.ErrorCodeChannelKeyScopeUnsatisfied, types.ErrOptionWithSkipRetry())}
			continue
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

func (c *channelWaitCoordinator) prepareRedisPoolWait(entry *channelWaitEntry, pipe redis.Pipeliner, ctx context.Context) *channelPoolWaitAttempt {
	// Every pool retains this ticket's FIFO membership. Only admission probes
	// rotate, so a large candidate set cannot starve its tail or lose its place.
	if len(entry.candidates) == 0 {
		return nil
	}
	start := entry.candidateOffset
	end := min(start+channelWaitCandidateBatch, len(entry.candidates))
	entry.candidateOffset = end % len(entry.candidates)
	reservations := make([]channelPoolWaitReservation, 0, end-start)
	oldQueueByIndex := make(map[int]string, end-start)
	oldQueueSet := make(map[string]bool, len(entry.candidates))
	for _, candidate := range entry.candidates {
		oldQueueSet[candidate.queueKey()] = true
	}
	for index := start; index < end; index++ {
		oldQueueByIndex[index] = entry.candidates[index].queueKey()
	}
	deleted := make(map[int]bool)
	addQueueSet := make(map[string]bool)
	seen := make(map[channelCapacityPool]bool)
	for index := start; index < end; index++ {
		candidate := entry.candidates[index]
		if candidate.Allocation.EntryID <= 0 {
			continue
		}
		policy, release, apiErr := beginChannelPoolPolicy(entry.ctx, candidate.ChannelID)
		if apiErr != nil {
			continue
		}
		current, exists := policy.allocation(candidate.Allocation.EntryID)
		if !exists {
			release()
			deleted[index] = true
			continue
		}
		candidate.Allocation = current
		entry.candidates[index] = candidate
		poolID, limit, generation, initialize := policy.target(candidate.Allocation.EntryID)
		if generation == 0 {
			release()
			continue
		}
		if oldQueueByIndex[index] != candidate.queueKey() {
			addQueueSet[candidate.queueKey()] = true
		}
		if seen[candidate.poolIdentity()] {
			release()
			continue
		}
		seen[candidate.poolIdentity()] = true
		if poolID != candidate.poolIdentity().entryID {
			release()
			continue
		}
		reserved := channelPoolWaitReservation{allocation: candidate.Allocation, pool: candidate.poolIdentity(), limit: limit, generation: generation, policy: policy, release: release}
		if initialize {
			reserved.initialize = 1
		}
		reservations = append(reservations, reserved)
	}
	if len(deleted) > 0 {
		kept := make([]ChannelWaitCandidate, 0, len(entry.candidates)-len(deleted))
		for index, candidate := range entry.candidates {
			if !deleted[index] {
				kept = append(kept, candidate)
			}
		}
		entry.candidates = kept
		entry.candidateOffset = 0
	}
	retainedQueueSet := make(map[string]bool, len(entry.candidates))
	for _, candidate := range entry.candidates {
		retainedQueueSet[candidate.queueKey()] = true
	}
	removeQueues := make([]string, 0, len(oldQueueSet))
	for queue := range oldQueueSet {
		if !retainedQueueSet[queue] {
			removeQueues = append(removeQueues, queue)
		}
	}
	newQueues := make([]string, 0, len(addQueueSet))
	for queue := range addQueueSet {
		newQueues = append(newQueues, queue)
	}
	if len(removeQueues) > 0 || len(newQueues) > 0 {
		keys := append([]string{channelWaitGlobalKey}, removeQueues...)
		keys = append(keys, newQueues...)
		pipe.Eval(ctx, channelPoolWaitMoveLua, keys, entry.id, entry.sequence, len(removeQueues))
	}
	if len(reservations) == 0 {
		return nil
	}
	owner := uuid.NewString()
	keys := []string{channelWaitGlobalKey, channelWaitUserKey(entry.userID), channelWaitGrantKey(owner)}
	args := []any{entry.id, owner, channelCapacityLeaseTTL.Milliseconds(), channelWaitNotifications, channelPoolPolicies.bootID}
	for _, reserved := range reservations {
		candidate := ChannelWaitCandidate{ChannelID: reserved.allocation.ChannelID, Allocation: reserved.allocation}
		keys = append(keys, candidate.queueKey(), channelCapacityPoolKey(reserved.pool.channelID, reserved.pool.entryID), channelCapacityKey(reserved.pool.channelID), channelCapacityControlKey(reserved.pool.channelID), candidate.busyKey())
		args = append(args, reserved.limit, reserved.generation, reserved.initialize, reserved.pool.entryID, reserved.allocation.EntryID)
	}
	return &channelPoolWaitAttempt{reservations: reservations, owner: owner, started: time.Now(), command: pipe.Eval(ctx, channelPoolWaitAcquireLua, keys, args...)}
}

func (c *channelWaitCoordinator) finishRedisPoolWait(entry *channelWaitEntry, attempt *channelPoolWaitAttempt) (*ChannelWaitGrant, *types.NewAPIError, bool) {
	if attempt == nil {
		return nil, nil, false
	}
	reservations, owner, started := attempt.reservations, attempt.owner, attempt.started
	result, err := attempt.command.Int64Slice()
	selected := -1
	if err == nil && len(result) == 2 && result[0] > 0 && result[0] <= int64(len(reservations)) {
		selected = int(result[0]) - 1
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
	if len(result) == 2 && result[0] == -2 {
		if result[1] > 0 && result[1] <= int64(len(reservations)) {
			stale := reservations[result[1]-1].allocation
			if index := slices.IndexFunc(entry.candidates, func(candidate ChannelWaitCandidate) bool {
				return candidate.ChannelID == stale.ChannelID && candidate.Allocation.EntryID == stale.EntryID
			}); index >= 0 {
				entry.candidateOffset = index
			}
		} else {
			entry.candidateOffset = 0
		}
		return nil, nil, true
	}
	if err != nil || len(result) != 2 || result[0] < -1 {
		return nil, channelCapacityError(types.ErrorCodeChannelCapacityUnavailable), false
	}
	if result[0] == -1 {
		return nil, channelCapacityError(types.ErrorCodeChannelCapacityWaitTimeout), false
	}
	if selected < 0 {
		return nil, nil, false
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
	if reserved.limit == 0 {
		lease.unlimited, lease.handles = true, 1
		lease.markerKey = channelCapacityMarkerKey(lease.channelID)
		lease.telemetryRegistered = true
		lease.ctx = context.WithValue(lease.ctx, channelCapacityContextKey{}, (*ChannelCapacityLease)(nil))
		lease.ctx = context.WithValue(lease.ctx, channelCapacityUnlimitedKey{}, lease)
		localChannelCapacity.Lock()
		localChannelCapacity.active[lease.channelID]++
		localChannelCapacity.Unlock()
		go lease.maintainUnlimited()
	} else {
		go lease.maintain()
	}
	return &ChannelWaitGrant{ChannelID: reserved.pool.channelID, Lease: lease, Allocation: reserved.allocation}, nil, false
}

// Moving a live ticket between effective pools preserves its original global
// sequence and deadline. It does not register another global/user queue entry.
const channelPoolWaitMoveLua = `
local clock=redis.call('TIME')
local now=clock[1]*1000+math.floor(clock[2]/1000)
local expiry=tonumber(redis.call('ZSCORE',KEYS[1],ARGV[1]) or '0')
if expiry<=now then return 0 end
local old=tonumber(ARGV[3])
for i=2,old+1 do redis.call('ZREM',KEYS[i],ARGV[1]) end
for i=old+2,#KEYS do
  redis.call('ZADD',KEYS[i],ARGV[2],ARGV[1])
  local ttl=expiry-now+60000
  if redis.call('PTTL',KEYS[i])<ttl then redis.call('PEXPIRE',KEYS[i],ttl) end
end
return 1
`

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
  local ownerKey=KEYS[i+1]
  if tonumber(ARGV[a])<=0 then ownerKey=KEYS[i+2] end
  local expiry=redis.call('ZSCORE',ownerKey,member)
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
  if redis.call('EXISTS',KEYS[i+1])==0 and count>0 and ARGV[a+2]~='1' then return {-2,index} end
  local removed=redis.call('ZREMRANGEBYSCORE',KEYS[i+1],'-inf',now)
  local current=redis.call('ZCARD',KEYS[i+1])
  if removed>0 or current~=count then
    if ARGV[a+2]~='1' then return {-2,index} end
    count=current
    redis.call('HSET',KEYS[i+3],field..':count',count)
  end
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
      if limit>0 then
        redis.call('ZADD',KEYS[i+1],now+tonumber(ARGV[3]),member)
        redis.call('PEXPIRE',KEYS[i+1],ARGV[3])
        redis.call('HSET',KEYS[i+3],field..':count',count+1)
      end
      redis.call('ZADD',KEYS[i+2],now+tonumber(ARGV[3]),member)
      redis.call('PEXPIRE',KEYS[i+2],ARGV[3])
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
