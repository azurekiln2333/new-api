package service

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/go-redis/redis/v8"
	"github.com/google/uuid"
)

func (c ChannelWaitCandidate) poolIdentity() channelCapacityPool {
	return channelCapacityPool{channelID: c.ChannelID, entryID: c.Allocation.CapacityPoolID()}
}

func channelPoolQueueKey(channelID int, poolID int64) string {
	return fmt.Sprintf("new-api:capacity:{leases}:queue:channel:%d:%d", channelID, poolID)
}
func channelAccountQueueKey(accountID int) string {
	if accountID <= 0 {
		return "new-api:capacity:{leases}:queue:no-account"
	}
	return fmt.Sprintf("new-api:capacity:{leases}:queue:account:%d", accountID)
}
func (c ChannelWaitCandidate) queueKey() string {
	identity := c.poolIdentity()
	return channelPoolQueueKey(identity.channelID, identity.entryID)
}
func (c ChannelWaitCandidate) busyKey() string {
	identity := c.poolIdentity()
	return fmt.Sprintf("new-api:capacity:{leases}:busy:%d:%d", identity.channelID, identity.entryID)
}
func (l *ChannelCapacityLease) waitBusyRedisKey() string {
	if l.waitBusyKey != "" {
		return l.waitBusyKey
	}
	return channelWaitBusyKey(l.channelID)
}

type channelPoolWaitReservation struct {
	allocation   model.ChannelAllocation
	pool         channelCapacityPool
	limit        int
	accountID    int
	accountLimit int
	member       string
}
type channelPoolWaitAttempt struct {
	reservations []channelPoolWaitReservation
	owner        string
	started      time.Time
	command      *redis.Cmd
	renewCommand *redis.Cmd
	moveCommand  *redis.Cmd
	err          *types.NewAPIError
}

// All candidates use the same owner layout and Lua transaction, including the
// unselected compatibility default. There is no local queue admission backend.
func (c *channelWaitCoordinator) prepareRedisPoolWait(entry *channelWaitEntry, pipe redis.Pipeliner, ctx context.Context) *channelPoolWaitAttempt {
	attempt := &channelPoolWaitAttempt{owner: uuid.NewString(), started: time.Now()}
	// Refresh all memberships before rotating the bounded admission batch. A
	// later candidate moving pools cannot retain its old FIFO membership. A
	// stale candidate is not fatal here: the batch below rotates past it and
	// only a fully stale rotation reports the precise error.
	channels := make(map[int]*model.Channel)
	var firstErr *types.NewAPIError
	for index := range entry.candidates {
		candidate := &entry.candidates[index]
		if candidate.Allocation.EntryID <= 0 {
			continue
		}
		channel := channels[candidate.ChannelID]
		if channel == nil {
			var err error
			channel, err = model.ReadChannelKeyEntriesSnapshot(entry.ctx, candidate.ChannelID)
			if err != nil {
				if firstErr == nil {
					firstErr = capacityRefusal(entry.ctx, candidate.ChannelID, candidate.Allocation.CapacityPoolID(), 0, nil, "channel_config_unavailable")
				}
				continue
			}
			channels[candidate.ChannelID] = channel
		}
		current, _, apiErr := capacityAllocationFromSnapshot(entry.leaseCtx, channel, candidate.Allocation)
		if apiErr != nil {
			if firstErr == nil {
				firstErr = apiErr
			}
			continue
		}
		candidate.Allocation = current
	}
	start := entry.candidateOffset
	end := min(start+channelWaitCandidateBatch, len(entry.candidates))
	entry.candidateOffset = end % len(entry.candidates)
	wrapped := entry.candidateOffset == 0
	accountID, accountLimit, apiErr := accountCapacityConstraint(entry.leaseCtx, entry.candidates[0].ChannelID)
	if apiErr != nil {
		attempt.err = apiErr
		return attempt
	}
	for index := start; index < end; index++ {
		candidate := entry.candidates[index]
		allocation := candidate.Allocation
		limit := 0
		if candidate.Settings.MaxConcurrentRequests != nil {
			limit = max(0, *candidate.Settings.MaxConcurrentRequests)
		}
		if allocation.EntryID > 0 {
			channel := channels[candidate.ChannelID]
			if channel == nil {
				if firstErr == nil {
					firstErr = capacityRefusal(entry.ctx, candidate.ChannelID, allocation.CapacityPoolID(), 0, nil, "channel_config_unavailable")
				}
				continue
			}
			current, currentLimit, err := capacityAllocationFromSnapshot(entry.leaseCtx, channel, allocation)
			if err != nil {
				// A stale candidate is skipped so the bounded rotation still
				// reaches an eligible tail pool. If the whole rotation is stale,
				// the caller receives the precise error and reselects.
				if firstErr == nil {
					firstErr = err
				}
				continue
			}
			allocation, limit = current, currentLimit
			entry.candidates[index].Allocation = current
		}
		pool := channelCapacityPool{channelID: candidate.ChannelID, entryID: allocation.CapacityPoolID()}
		if slices.ContainsFunc(attempt.reservations, func(reservation channelPoolWaitReservation) bool { return reservation.pool == pool }) {
			continue
		}
		member := fmt.Sprintf("%d:%d:%d:%s|%d", pool.channelID, pool.entryID, accountID, attempt.owner, max(0, allocation.EntryID))
		attempt.reservations = append(attempt.reservations, channelPoolWaitReservation{allocation: allocation, pool: pool, limit: limit, accountID: accountID, accountLimit: accountLimit, member: member})
	}
	if len(attempt.reservations) == 0 {
		// An entirely stale or invalid batch is not terminal yet: park and let
		// the rotation reach an eligible tail pool. Only a full sweep with no
		// live candidate reports the precise stale/configuration error.
		if firstErr != nil && wrapped {
			attempt.err = firstErr
		}
		return attempt
	}
	queueKeys := make([]string, 0, len(entry.candidates)+1)
	for _, candidate := range entry.candidates {
		key := candidate.queueKey()
		if !slices.Contains(queueKeys, key) {
			queueKeys = append(queueKeys, key)
		}
	}
	if accountID > 0 {
		queueKeys = append(queueKeys, channelAccountQueueKey(accountID))
	}
	if !slices.Equal(queueKeys, entry.queueKeys) {
		// Move only a still-live ticket. The original sequence determines FIFO
		// on its new pool; a membership edit cannot reset its waiting age.
		keys := append([]string{channelWaitGlobalKey, channelWaitUserKey(entry.userID), channelWaitTicketKey(entry.id)}, entry.queueKeys...)
		keys = append(keys, queueKeys...)
		for _, key := range entry.queueKeys {
			if !slices.Contains(entry.previousQueueKeys, key) {
				entry.previousQueueKeys = append(entry.previousQueueKeys, key)
			}
		}
		attempt.moveCommand = pipe.Eval(ctx, channelWaitMoveLua, keys, entry.id, entry.sequence, len(entry.queueKeys), channelCapacityLeaseTTL.Milliseconds(), entry.redisDeadline)
		entry.queueKeys = queueKeys
	}
	renewKeys := append([]string{channelWaitGlobalKey, channelWaitUserKey(entry.userID), channelWaitTicketKey(entry.id), channelWaitSequenceKey}, entry.queueKeys...)
	attempt.renewCommand = pipe.Eval(ctx, channelWaitRenewLua, renewKeys, entry.id, entry.sequence, channelCapacityLeaseTTL.Milliseconds(), entry.redisDeadline)
	keys := []string{channelWaitGlobalKey, channelWaitUserKey(entry.userID), channelWaitGrantKey(attempt.owner), channelCapacityOwnersKey, channelCapacityEpochKey, channelAccountQueueKey(accountID), channelWaitTicketKey(entry.id)}
	keys = append(keys, entry.queueKeys...)
	args := []any{entry.id, attempt.owner, channelCapacityLeaseTTL.Milliseconds(), channelWaitNotifications, entry.sequence, entry.redisDeadline, strings.Join(entry.queueKeys, "\n"), len(entry.queueKeys)}
	for _, reserved := range attempt.reservations {
		candidate := ChannelWaitCandidate{ChannelID: reserved.pool.channelID, Allocation: reserved.allocation}
		keys = append(keys, channelPoolQueueKey(reserved.pool.channelID, reserved.pool.entryID), candidate.busyKey())
		args = append(args, reserved.limit, reserved.accountLimit, reserved.member)
	}
	attempt.command = pipe.Eval(ctx, channelPoolWaitAcquireLua, keys, args...)
	return attempt
}

func (c *channelWaitCoordinator) finishRedisPoolWait(entry *channelWaitEntry, attempt *channelPoolWaitAttempt) (*ChannelWaitGrant, *types.NewAPIError) {
	if attempt == nil {
		return nil, nil
	}
	if attempt.err != nil {
		return nil, attempt.err
	}
	if attempt.command == nil {
		return nil, nil
	}
	result, err := attempt.command.Int64Slice()
	if err != nil || len(result) != 2 || result[0] < -1 || result[0] > int64(len(attempt.reservations)) || result[1] < 0 || result[1] > 1 {
		// The dispatcher owns exact-member cleanup, including ambiguous writes.
		// Never perform a second blocking per-candidate cleanup in this phase.
		class := "invalid_response"
		if err != nil {
			class = channelCapacityRedisErrorClass(err)
		}
		return nil, capacityRefusal(entry.ctx, entry.candidates[0].ChannelID, entry.candidates[0].Allocation.CapacityPoolID(), 0, nil, class)
	}
	if result[0] == -1 {
		return nil, channelCapacityError(types.ErrorCodeChannelCapacityWaitTimeout)
	}
	if result[0] == 0 {
		if attempt.moveCommand != nil {
			moved, moveErr := attempt.moveCommand.Int64()
			if moveErr != nil {
				return nil, capacityRefusal(entry.ctx, entry.candidates[0].ChannelID, 0, 0, nil, channelCapacityRedisErrorClass(moveErr))
			}
			if moved != 1 {
				return nil, channelCapacityError(types.ErrorCodeChannelCapacityWaitTimeout)
			}
			entry.previousQueueKeys = nil
		}
		renewed, renewErr := attempt.renewCommand.Int64()
		if renewErr != nil {
			return nil, capacityRefusal(entry.ctx, entry.candidates[0].ChannelID, 0, 0, nil, channelCapacityRedisErrorClass(renewErr))
		}
		if renewed != 1 {
			return nil, channelCapacityError(types.ErrorCodeChannelCapacityWaitTimeout)
		}
		return nil, nil
	}
	// A lost pipeline reply can replay move/renew after its first grant removed
	// the ticket. Only the acquisition's exact live owner/probe receipt can
	// confirm that grant; the absent ticket must never be reconstructed.
	if time.Until(attempt.started.Add(channelCapacityLeaseTTL-channelCapacityRenewalSafetyMargin)) <= 0 {
		return nil, capacityRefusal(entry.ctx, entry.candidates[0].ChannelID, 0, 0, nil, "renewal_budget_exhausted")
	}
	reserved := attempt.reservations[int(result[0])-1]
	lease := newChannelCapacityLease(entry.leaseCtx, reserved.pool.channelID)
	lease.client, lease.key, lease.poolKey, lease.owner = c.client, channelCapacityOwnersKey, channelCapacityOwnersKey, reserved.member
	lease.pool, lease.accountID, lease.limit, lease.accountLimit = &reserved.pool, reserved.accountID, reserved.limit, reserved.accountLimit
	lease.trackKey(reserved.allocation.EntryID)
	lease.markerKey, lease.telemetryRegistered = channelCapacityIncompleteKey, true
	lease.waitCoordinator = c
	lease.waitBusyKey = ChannelWaitCandidate{ChannelID: reserved.pool.channelID, Allocation: reserved.allocation}.busyKey()
	lease.budgetMu.Lock()
	lease.renewalBudget = attempt.started.Add(channelCapacityLeaseTTL - channelCapacityRenewalSafetyMargin)
	lease.budgetMu.Unlock()
	if result[1] == 1 {
		lease.waitProbeOwner = reserved.member
	}
	lease.unlimited = reserved.limit <= 0 && reserved.accountLimit <= 0
	lease.done = make(chan struct{})
	if lease.unlimited {
		go lease.maintainUnlimited()
	} else {
		go lease.maintain()
	}
	return &ChannelWaitGrant{ChannelID: reserved.pool.channelID, Lease: lease, Allocation: reserved.allocation}, nil
}

// A receipt proves only the original live member and probe, never resurrects
// either. The full channel/account resource vector is admitted by one ZADD.
const channelPoolWaitAcquireLua = channelCapacityPoolLua + `
local queueCount=tonumber(ARGV[8])
if not queueCount or queueCount<1 or queueCount>#KEYS-7 then return {-2,0} end
local receipt=redis.call('HMGET',KEYS[3],'owner','index','probe','member')
if receipt[1] then
  local index,probe=tonumber(receipt[2]),tonumber(receipt[3])
  if receipt[1]~=ARGV[2] or not index or index<1 or index>(#KEYS-7-queueCount)/2 or (probe~=0 and probe~=1) then return {-2,0} end
  local member=ARGV[11+(index-1)*3]
  if receipt[4]~=member or tonumber(redis.call('ZSCORE',KEYS[4],member) or '0')<=now then return {-2,0} end
  if probe==1 then
    local gate=redis.call('HMGET',KEYS[9+queueCount+(index-1)*2],'probe','probe_until')
    if gate[1]~=member or (tonumber(gate[2]) or 0)<=now then return {-2,0} end
  end
  return {index,probe}
end
local expiry=tonumber(redis.call('ZSCORE',KEYS[1],ARGV[1]) or '0')
local userExpiry=tonumber(redis.call('ZSCORE',KEYS[2],ARGV[1]) or '0')
local ticket=redis.call('HMGET',KEYS[7],'sequence','deadline','queues')
local sequence,deadline=tonumber(ticket[1]),tonumber(ticket[2])
if expiry<=now or userExpiry~=expiry or not sequence or sequence~=tonumber(ARGV[5]) or not deadline or deadline~=tonumber(ARGV[6]) or deadline<=now or expiry>deadline or ticket[3]~=ARGV[7] then return {-1,0} end
local queues={}
for i=8,7+queueCount do
  queues[#queues+1]=KEYS[i]
  if tonumber(redis.call('ZSCORE',KEYS[i],ARGV[1]) or '0')~=sequence then return {-1,0} end
end
if table.concat(queues,'\n')~=ticket[3] then return {-1,0} end
redis.call('ZREMRANGEBYSCORE',KEYS[4],'-inf',now)
for i=8+queueCount,#KEYS,2 do
  local index=(i-8-queueCount)/2+1
  local a=9+(index-1)*3
  local limit,accountLimit,member=tonumber(ARGV[a]),tonumber(ARGV[a+1]),ARGV[a+2]
  local channel,pool,account=identity(member)
  local accountHead=nil
  if account~='0' then accountHead=head(KEYS[6],KEYS[1]) end
  if tonumber(redis.call('ZSCORE',KEYS[i],ARGV[1]) or '0')==sequence and head(KEYS[i],KEYS[1])==ARGV[1] and (not accountHead or accountHead==ARGV[1]) then
    local gate=redis.call('HMGET',KEYS[i+1],'until','probe_until')
    local current,accountCurrent=counts(KEYS[4],channel,pool,account)
    local ready=true
    if limit>0 or accountLimit>0 then ready=recovered(KEYS[5],tonumber(ARGV[3])) end
    if ready and now>=(tonumber(gate[1]) or 0) and now>=(tonumber(gate[2]) or 0) and (limit<=0 or current<limit) and (accountLimit<=0 or accountCurrent<accountLimit) then
      redis.call('ZADD',KEYS[4],now+tonumber(ARGV[3]),member)
      redis.call('PEXPIRE',KEYS[4],ARGV[3])
      local probe=0
      if gate[1] then
        redis.call('HSET',KEYS[i+1],'probe',member,'probe_until',now+tonumber(ARGV[3]))
        redis.call('PEXPIRE',KEYS[i+1],ARGV[3]); probe=1
      end
      redis.call('HSET',KEYS[3],'owner',ARGV[2],'index',index,'probe',probe,'member',member)
      redis.call('PEXPIRE',KEYS[3],ARGV[3])
      redis.call('ZREM',KEYS[1],ARGV[1]); redis.call('ZREM',KEYS[2],ARGV[1]); redis.call('ZREM',KEYS[6],ARGV[1])
      for j=8,7+queueCount do redis.call('ZREM',KEYS[j],ARGV[1]) end
      redis.call('DEL',KEYS[7])
      redis.call('PUBLISH',ARGV[4],'grant')
      return {index,probe}
    end
  end
end
return {0,0}
`
