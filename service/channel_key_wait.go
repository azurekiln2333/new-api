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
	"gorm.io/gorm"
)

func (c ChannelWaitCandidate) poolIdentity() channelCapacityPool {
	return channelCapacityPool{channelID: c.ChannelID, entryID: c.Allocation.CapacityPoolID()}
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
	policy     *channelPoolPolicy
	release    func()
}

type channelPoolWaitAttempt struct {
	reservations []channelPoolWaitReservation
	owner        string
	started      time.Time
	command      *redis.Cmd
	claimErr     error
	move         *redis.Cmd
	queues       []string
	apiErr       *types.NewAPIError
	// Captured before the admission script is sent: the exact member, pool
	// key and busy key each candidate was written under. Cleanup uses these
	// originals and never reconstructs them from the effective pool.
	cleanup poolWaitOwnerCleanup
	// Set when a confirmed queue move should immediately re-dispatch the head.
	reschedule bool
}

type poolWaitOwnerMember struct {
	channelID int
	entryID   int64
	poolKey   string
	busyKey   string
}

// poolWaitOwnerCleanup remembers the exact identities written into a pool
// admission batch. A grant whose reply was lost may have committed the pool,
// total, probe and receipt, so removal is retried under its original names
// without ever replaying admission.
type poolWaitOwnerCleanup struct {
	owner       string
	receiptKeys []string
	members     []poolWaitOwnerMember
}

// capturePoolWaitOwner records what the admission script actually writes for a
// candidate: the total key carries owner|entryID, the pool key carries that
// member only when the limit is positive, and the probe key is the candidate's
// own busy key. Shared-pool members keep their real entryID even when the
// effective pool is 0; the pool key is the one actually used at grant time.
func capturePoolWaitOwner(owner string, allocation model.ChannelAllocation, pool channelCapacityPool, limit int) poolWaitOwnerMember {
	candidate := ChannelWaitCandidate{ChannelID: allocation.ChannelID, Allocation: allocation}
	captured := poolWaitOwnerMember{
		channelID: allocation.ChannelID,
		entryID:   allocation.EntryID,
		poolKey:   channelCapacityPoolKey(pool.channelID, pool.entryID),
		busyKey:   candidate.busyKey(),
	}
	if limit <= 0 {
		captured.poolKey = ""
	}
	return captured
}
func (cleanup poolWaitOwnerCleanup) memberID(entryID int64) string {
	if entryID > 0 {
		return fmt.Sprintf("%s|%d", cleanup.owner, entryID)
	}
	return cleanup.owner
}

// schedulePoolWaitCleanup retries removal of this pool batch's exact owner,
// pool, total, probe and receipt identities, plus the original waiting ticket
// (when the admission never confirmed its removal). A lost reply can have
// committed all of them, so the cleanup must not be dropped and admission must
// never be replayed. The bounded worker stops at the lease's confirmed expiry.
func (c *channelWaitCoordinator) schedulePoolWaitCleanup(entry *channelWaitEntry, cleanup poolWaitOwnerCleanup, started time.Time) bool {
	if c.client == nil || cleanup.owner == "" {
		return false
	}
	cleanup.receiptKeys = []string{channelWaitGrantKey(cleanup.owner)}
	deadline := started.Add(channelCapacityLeaseTTL)
	if deadline.Before(time.Now()) {
		return false
	}
	failure := channelWaitDispatchFailure{cleanup: &cleanup, deadline: deadline}
	if entry != nil {
		failure.ticketKeys = channelWaitEntryKeys(entry)
		failure.ticketID = entry.id
	}
	return c.scheduleDispatchCleanup(failure)
}

func (cleanup *poolWaitOwnerCleanup) clear(ctx context.Context, client *redis.Client) error {
	return cleanup.clearWithTicket(ctx, client, nil, "")
}

// clearWithTicket retries removal of this batch's exact owner, pool, total,
// probe and receipt identities, plus the original queue-ticket keys when the
// admission did not confirm the ticket was consumed. Admission is never
// replayed; a failed removal keeps every identity for the next bounded attempt.
func (cleanup *poolWaitOwnerCleanup) clearWithTicket(ctx context.Context, client *redis.Client, ticketKeys []string, ticketID string) error {
	var firstErr error
	// The receipt is a HASH, never a ZSET: delete it directly instead of
	// handing it to a ZREM script, which would fail with WRONGTYPE and leave
	// the receipt alive.
	for _, key := range cleanup.receiptKeys {
		if err := client.Del(ctx, key).Err(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	for _, captured := range cleanup.members {
		if captured.channelID <= 0 {
			continue
		}
		member := cleanup.memberID(captured.entryID)
		var err error
		if captured.poolKey != "" {
			// Use the exact pool key the admission script wrote (shared pool 0
			// included), never a key rebuilt from allocation.EntryID.
			_, err = channelPoolReleaseScript.Run(ctx, client, []string{channelCapacityKey(captured.channelID), captured.poolKey}, member).Result()
		} else {
			// Limit 0 only writes the channel total member; a one-key release
			// must never touch a second key.
			_, err = channelCapacityPoolReleaseOneKeyScript.Run(ctx, client, []string{channelCapacityKey(captured.channelID)}, member).Result()
		}
		if err != nil && firstErr == nil {
			firstErr = err
		}
		busyKeys := []string{captured.busyKey}
		if captured.entryID > 0 {
			busyKeys = append(busyKeys, fmt.Sprintf("new-api:channel-wait:pool-busy:%d:%d", captured.channelID, captured.entryID))
		}
		busyKeys = append(busyKeys, channelWaitBusyKey(captured.channelID))
		for _, busyKey := range busyKeys {
			if busyKey == "" {
				continue
			}
			if _, err := channelWaitProbeScript.Run(ctx, client, []string{busyKey}, member, "release", channelWaitNotifications).Result(); err != nil && firstErr == nil {
				firstErr = err
			}
		}
	}
	if ticketID != "" && len(ticketKeys) > 0 {
		if _, err := channelWaitRemoveScript.Run(ctx, client, ticketKeys, ticketID, channelWaitNotifications).Result(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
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
func (c *channelWaitCoordinator) dispatchPoolEntriesLocked(now time.Time, admitReady bool) []*channelWaitEntry {
	var pending, legacy []*channelWaitEntry
	blocked := make(map[channelCapacityPool]bool)
	attempts := make(map[*channelWaitEntry]*channelPoolWaitAttempt)
	var claimErr error
	if c.client != nil {
		claimCtx, claimCancel := context.WithTimeout(context.Background(), channelCapacityAdmissionTimeout())
		if err := ensureChannelCapacityNodeClaimed(claimCtx, c.client); err != nil {
			// A superseded boot fence fails the whole pass closed. Any other
			// coordinator error (for example a transient script failure) still
			// sends the pipeline: the acquire script's own capacityAllowed check
			// rejects a superseded member and every other outcome is a normal
			// admission result.
			if errors.Is(err, errChannelCapacityBootSuperseded) {
				claimErr = err
			}
		}
		claimCancel()
		if claimErr == nil {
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
		if c.client == nil && !admitReady {
			// The dispatch loop could not take localChannelIdle; keep every
			// candidate list untouched and retry on the next dispatch.
			pending = append(pending, entry)
			continue
		}
		if claimErr != nil && entry.ctx.Err() == nil {
			attempts[entry] = &channelPoolWaitAttempt{claimErr: claimErr}
		}
		if entry.ctx.Err() != nil {
			if attempt := attempts[entry]; attempt != nil {
				grant, _ := c.finishRedisPoolWait(entry, attempt)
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
			// Candidate revisions were refreshed before the atomic acquisition.
			// A Redis ownership mismatch must fail this attempt, even after draining.
			grant, apiErr = c.finishRedisPoolWait(entry, attempts[entry])
		} else {
			if len(entry.candidates) == 0 {
				pending = append(pending, entry)
				continue
			}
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
				target, apiErr := policy.resolveTarget(entry.ctx, candidate.Allocation, true)
				release()
				if apiErr != nil {
					// resolveTarget confirms the Key's identity and its current state, so
					// a failed resolution reports a removed Key instead of a storage error.
					if errors.Is(apiErr, model.ErrChannelKeyEntryRevisionStale) {
						deleted[index] = true
					}
					continue
				}
				candidate.Allocation = target.allocation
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
				if !admitReady {
					// No localChannelIdle: do not touch candidates or admit.
					apiErr = nil
					break
				}
				// A probe here runs under c.mu; it may take localChannelIdle only
				// when the queue loop already holds it for this dispatch.
				lease, err := acquireAllocationChannelCapacity(entry.leaseCtx, candidate.Allocation, true, admitReady)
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
						lease, err = acquireAllocationChannelCapacity(entry.leaseCtx, candidate.Allocation, true, admitReady)
					}
					if err != nil {
						if err.GetErrorCode() != types.ErrorCodeChannelCapacitySaturated {
							apiErr = err
							break
						}
						continue
					}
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
	entry.queueMu.Lock()
	queuesByCandidate := slices.Clone(entry.candidateQueues)
	entry.queueMu.Unlock()
	oldQueueSet := make(map[string]bool, len(entry.candidates))
	for _, candidate := range entry.candidates {
		oldQueueSet[candidate.queueKey()] = true
	}
	deleted := make(map[int]bool)
	seen := make(map[channelCapacityPool]bool)
	for index := start; index < end; index++ {
		candidate := entry.candidates[index]
		queuesByCandidate[index] = ""
		if candidate.Allocation.EntryID <= 0 {
			continue
		}
		policy, release, apiErr := beginChannelPoolPolicy(entry.ctx, candidate.ChannelID)
		if apiErr != nil {
			queuesByCandidate[index] = candidate.queueKey()
			continue
		}
		target, apiErr := policy.resolveTarget(entry.ctx, candidate.Allocation, true)
		if apiErr != nil {
			release()
			// A storage error is not evidence that this candidate disappeared.
			if !errors.Is(apiErr, model.ErrChannelKeyEntryRevisionStale) && !errors.Is(apiErr, gorm.ErrRecordNotFound) {
				queuesByCandidate[index] = candidate.queueKey()
			}
			if errors.Is(apiErr, model.ErrChannelKeyEntryRevisionStale) || errors.Is(apiErr, gorm.ErrRecordNotFound) {
				deleted[index] = true
			}
			continue
		}
		candidate.Allocation = target.allocation
		entry.candidates[index] = candidate
		queuesByCandidate[index] = candidate.queueKey()
		if seen[candidate.poolIdentity()] {
			release()
			continue
		}
		seen[candidate.poolIdentity()] = true
		// Stale or deleted entries that fail to resolve are skipped without
		// releasing the valid reservation ahead of them; they never occupy a
		// pool identity, so the FIFO order of the remaining candidates holds.
		resolved := ChannelWaitCandidate{ChannelID: target.allocation.ChannelID, Allocation: target.allocation}
		reservations = append(reservations, channelPoolWaitReservation{allocation: target.allocation, pool: resolved.poolIdentity(), limit: target.limit, policy: policy, release: release})
	}
	if len(deleted) > 0 {
		kept := make([]ChannelWaitCandidate, 0, len(entry.candidates)-len(deleted))
		keptQueues := make([]string, 0, len(entry.candidates)-len(deleted))
		for index, candidate := range entry.candidates {
			if deleted[index] {
				continue
			}
			kept = append(kept, candidate)
			keptQueues = append(keptQueues, queuesByCandidate[index])
		}
		// A removed Key must not keep blocking its shared pool for the surviving
		// siblings, and every survivor shifted position.
		entry.candidates = kept
		entry.candidateOffset = 0
		queuesByCandidate = keptQueues
	}
	newQueues := make([]string, 0, len(queuesByCandidate))
	for _, key := range queuesByCandidate {
		if key != "" && !slices.Contains(newQueues, key) {
			newQueues = append(newQueues, key)
		}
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
	attempt := &channelPoolWaitAttempt{reservations: reservations, queues: newQueues}
	entry.queueMu.Lock()
	entry.candidateQueues = queuesByCandidate
	entry.queueMu.Unlock()
	if len(removeQueues) > 0 {
		// Queues that only held removed Keys are dropped by the same acknowledged
		// move that keeps the surviving FIFO membership in place.
		keys := append([]string{channelWaitGlobalKey}, removeQueues...)
		keys = append(keys, newQueues...)
		attempt.move = pipe.Eval(ctx, channelPoolWaitMoveLua, keys, entry.id, entry.sequence, len(removeQueues))
	} else {
		attempt.move = entry.prepareRedisQueueMove(ctx, pipe, newQueues)
	}
	if len(reservations) == 0 && len(newQueues) == 0 {
		attempt.apiErr = types.NewError(model.ErrChannelKeyEntryRevisionStale, types.ErrorCodeChannelKeyScopeUnsatisfied, types.ErrOptionWithSkipRetry())
	}
	if attempt.move != nil || len(reservations) == 0 {
		return attempt
	}
	owner := channelCapacityOwner(0)
	keys := []string{channelWaitGlobalKey, channelWaitUserKey(entry.userID), channelWaitGrantKey(owner)}
	args := []any{entry.id, owner, channelCapacityLeaseTTL.Milliseconds(), channelWaitNotifications, channelPoolPolicies.bootID}
	cleanup := poolWaitOwnerCleanup{owner: owner, receiptKeys: []string{channelWaitGrantKey(owner)}}
	for _, reserved := range reservations {
		candidate := ChannelWaitCandidate{ChannelID: reserved.allocation.ChannelID, Allocation: reserved.allocation}
		keys = append(keys, candidate.queueKey(), channelCapacityPoolKey(reserved.pool.channelID, reserved.pool.entryID), channelCapacityKey(reserved.pool.channelID), candidate.busyKey())
		args = append(args, reserved.limit, reserved.allocation.EntryID)
		cleanup.members = append(cleanup.members, capturePoolWaitOwner(owner, reserved.allocation, reserved.pool, reserved.limit))
	}
	attempt.owner, attempt.started = owner, time.Now()
	attempt.cleanup = cleanup
	attempt.command = pipe.Eval(ctx, channelPoolWaitAcquireLua, keys, args...)
	return attempt
}

// prepareRedisQueueMove retains the acknowledged and possible memberships until
// Redis confirms the desired set. Pending work is independent of set equality:
// a failed expansion can already make the retained union equal the desired set.
func (entry *channelWaitEntry) prepareRedisQueueMove(ctx context.Context, pipe redis.Pipeliner, queues []string) *redis.Cmd {
	entry.queueMu.Lock()
	defer entry.queueMu.Unlock()
	if !entry.movePending && slices.Equal(entry.redisQueues, queues) {
		return nil
	}
	entry.movePending = true
	oldQueues := slices.Clone(entry.redisQueues)
	keys := append([]string{channelWaitGlobalKey}, oldQueues...)
	keys = append(keys, queues...)
	for _, key := range queues {
		if !slices.Contains(entry.redisQueues, key) {
			entry.redisQueues = append(entry.redisQueues, key)
		}
	}
	return pipe.Eval(ctx, channelPoolWaitMoveLua, keys, entry.id, entry.sequence, len(oldQueues))
}

func (c *channelWaitCoordinator) finishRedisPoolWait(entry *channelWaitEntry, attempt *channelPoolWaitAttempt) (*ChannelWaitGrant, *types.NewAPIError) {
	return c.finishRedisPoolWaitReschedule(entry, attempt, true)
}

// finishRedisPoolWaitReschedule confirms a queue migration and wakes the
// coordinator so the just-confirmed queue head is attempted in the same
// scheduling cycle. A failed or ambiguous move retains the queue union and the
// ordinary recovery interval drives the retry.
func (c *channelWaitCoordinator) finishRedisPoolWaitReschedule(entry *channelWaitEntry, attempt *channelPoolWaitAttempt, reschedule bool) (*ChannelWaitGrant, *types.NewAPIError) {
	if attempt == nil {
		return nil, nil
	}
	if attempt.claimErr != nil {
		return nil, channelCapacityError(types.ErrorCodeChannelCapacityUnavailable)
	}
	if attempt.move != nil {
		for _, reserved := range attempt.reservations {
			reserved.release()
		}
		moved, moveErr := attempt.move.Int()
		if moveErr != nil {
			return nil, nil
		}
		entry.queueMu.Lock()
		entry.redisQueues = append([]string{}, attempt.queues...)
		entry.movePending = false
		entry.queueMu.Unlock()
		if moved != 1 {
			return nil, channelCapacityError(types.ErrorCodeChannelCapacityWaitTimeout)
		}
		if reschedule && attempt.apiErr == nil {
			// The migration was confirmed. Signal the caller to run one more
			// pool dispatch pass now, not after the 1s recovery tick, so a
			// waiter with less remaining budget than the tick can still gain
			// the pool. Only the entries whose move was acknowledged take part
			// in that immediate re-dispatch.
			c.poolMoveConfirmed = true
			c.poolMoveEntries = append(c.poolMoveEntries, entry)
		}
		return nil, attempt.apiErr
	}
	if attempt.command == nil {
		return nil, attempt.apiErr
	}
	reservations, owner, started := attempt.reservations, attempt.owner, attempt.started
	cleanup := attempt.cleanup
	if cleanup.owner == "" {
		cleanup = poolWaitOwnerCleanup{owner: owner, receiptKeys: []string{channelWaitGrantKey(owner)}}
		for _, reserved := range reservations {
			cleanup.members = append(cleanup.members, capturePoolWaitOwner(owner, reserved.allocation, reserved.pool, reserved.limit))
		}
	}
	result, err := attempt.command.Int64Slice()
	selected := -1
	if err == nil && len(result) == 2 && result[0] > 0 && result[0] <= int64(len(reservations)) {
		selected = int(result[0]) - 1
	}
	for index, reserved := range reservations {
		if index == selected {
			continue
		}
		reserved.release()
	}
	// The admission batch is a single atomic script; an ambiguous reply may
	// have committed any one candidate, so the batch cleanup (captured before
	// the script was sent) retries every member under its original identity.
	// Remove nothing synchronously while the coordinator lock is held: the
	// bounded cleanup worker runs it off-lock within the lease deadline, so
	// ticket renewal keeps its 10s budget even for a 48-candidate failure.
	if err != nil || len(result) != 2 || result[0] < -1 {
		if !c.schedulePoolWaitCleanup(entry, cleanup, started) {
			// No worker slot was free. The request gave up its exact
			// identities when it returned, so retain the bounded retry
			// request in coordinator state instead of dropping the cleanup.
			failure := channelWaitDispatchFailure{cleanup: &cleanup, deadline: started.Add(channelCapacityLeaseTTL)}
			if entry != nil {
				failure.ticketKeys = channelWaitEntryKeys(entry)
				failure.ticketID = entry.id
			}
			c.retainDispatchCleanup(failure)
		}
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
	lease.pool, lease.poolKey = &reserved.pool, channelCapacityPoolKey(reserved.pool.channelID, reserved.pool.entryID)
	reserved.policy.attachLease(lease, reserved.release)
	lease.leaseExpiry.Store(started.Add(channelCapacityLeaseTTL).UnixNano())
	lease.waitCoordinator = c
	// Use the exact busy key captured when the admission script was sent: the
	// grant names a real entryID, and the effective pool 0 must not turn the
	// probe handle into the legacy channel busy key.
	if selected < len(cleanup.members) && cleanup.members[selected].busyKey != "" {
		lease.waitBusyKey = cleanup.members[selected].busyKey
	} else {
		lease.waitBusyKey = ChannelWaitCandidate{ChannelID: reserved.pool.channelID, Allocation: reserved.allocation}.busyKey()
	}
	if result[1] == 1 {
		lease.waitProbeOwner = owner
		lease.probeExpiry.Store(started.Add(channelCapacityLeaseTTL).UnixNano())
	}
	lease.entryID = reserved.allocation.EntryID
	// Local shadow slots are registered for both limited and unlimited queued
	// Redis grants, exactly the ones releaseLocalMemory returns: a channel
	// total, the Key attribution and the pool slot that holds this attempt:
	// the numbered pool for a positive Key, pool 0 for an inherited Key
	// (limited or unlimited channel), and none for an explicit-zero Key.
	localChannelCapacity.Lock()
	localChannelPools.Lock()
	localChannelCapacity.active[lease.channelID]++
	lease.localTotal = true
	switch {
	case reserved.limit > 0 && reserved.pool.entryID > 0:
		localChannelPools.admitLocked(lease.channelID, lease.pool, &lease.poolKey)
		lease.localPool = lease.pool
	case reserved.limit > 0 || reserved.allocation.MaxConcurrentRequests == nil:
		pool0 := sharedPool(lease.channelID)
		localChannelPools.admitLocked(lease.channelID, &pool0, &lease.poolKey)
		lease.localPool = &pool0
	}
	trackKeyLocked(lease.channelID, lease.entryID)
	lease.localKey = true
	localChannelPools.Unlock()
	localChannelCapacity.Unlock()
	if reserved.limit == 0 {
		lease.unlimited, lease.handles = true, 1
		lease.markerKey = channelCapacityMarkerKey(lease.channelID)
		lease.telemetryRegistered = true
		lease.ctx = context.WithValue(lease.ctx, channelCapacityContextKey{}, (*ChannelCapacityLease)(nil))
		lease.ctx = context.WithValue(lease.ctx, channelCapacityUnlimitedKey{}, lease)
		go lease.maintainUnlimited()
		return &ChannelWaitGrant{ChannelID: reserved.pool.channelID, Lease: lease, Allocation: reserved.allocation}, nil
	}
	go lease.maintain()
	return &ChannelWaitGrant{ChannelID: reserved.pool.channelID, Lease: lease, Allocation: reserved.allocation}, nil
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

// Candidate blocks: KEYS[4+(index-1)*4 .. +3] are queue, pool owner ZSET,
// member ZSET (channelCapacityKey), busy gate; ARGV[6+(index-1)*2 .. +1] are
// limit and entryID. The live ZSETs are authoritative: no generation or
// recorded count is consulted, and a stale gate or dead boot never blocks the
// head ticket.
const channelPoolWaitAcquireLua = channelCapacityOwnerLua + `
local clock=redis.call('TIME')
local now=clock[1]*1000+math.floor(clock[2]/1000)
if not capacityAllowed(ARGV[2]) then return {-2,0} end
local receipt=redis.call('HMGET',KEYS[3],'owner','index','probe')
if receipt[1] then
  local index=tonumber(receipt[2])
  local probe=tonumber(receipt[3])
  if receipt[1]~=ARGV[2] or not index or index<1 or index>(#KEYS-3)/4 or (probe~=0 and probe~=1) then return {-2,0} end
  local i=4+(index-1)*4
  local a=6+(index-1)*2
  local member=ARGV[2]..'|'..ARGV[a+1]
  local ownerKey=KEYS[i+1]
  if tonumber(ARGV[a])<=0 then ownerKey=KEYS[i+2] end
  local expiry=redis.call('ZSCORE',ownerKey,member)
  if not expiry or tonumber(expiry)<=now then return {-2,index} end
  if probe==1 then
    local gate=redis.call('HMGET',KEYS[i+3],'probe','probe_until')
    if gate[1]~=member or (tonumber(gate[2]) or 0)<=now then return {-2,index} end
  end
  return {index,probe}
end
local expiry=redis.call('ZSCORE',KEYS[1],ARGV[1])
if not expiry or tonumber(expiry)<=now then return {-1,0} end
for i=4,#KEYS,4 do
  local index=(i-4)/4+1
  local a=6+(index-1)*2
  local limit=tonumber(ARGV[a])
  local member=ARGV[2]..'|'..ARGV[a+1]
  capacityReap(KEYS[i+1],now)
  capacityReap(KEYS[i+2],now)
  local head=redis.call('ZRANGE',KEYS[i],0,0)[1]
  while head do
    local alive=redis.call('ZSCORE',KEYS[1],head)
    if alive and tonumber(alive)>now then break end
    redis.call('ZREM',KEYS[i],head)
    head=redis.call('ZRANGE',KEYS[i],0,0)[1]
  end
  if head==ARGV[1] then
    local gate=redis.call('HMGET',KEYS[i+3],'until','probe_until')
    local count=redis.call('ZCOUNT',KEYS[i+1],'('..now,'+inf')
    if now>=(tonumber(gate[1]) or 0) and now>=(tonumber(gate[2]) or 0) and (limit<=0 or count<limit) then
      if limit>0 then
        capacityAdd(KEYS[i+1],member,now+tonumber(ARGV[3]),ARGV[3])
      end
      capacityAdd(KEYS[i+2],member,now+tonumber(ARGV[3]),ARGV[3])
      local probe=0
      if gate[1] then
        redis.call('HSET',KEYS[i+3],'probe',member,'probe_until',now+tonumber(ARGV[3]))
        redis.call('PEXPIRE',KEYS[i+3],600000)
        probe=1
      end
      redis.call('HSET',KEYS[3],'owner',ARGV[2],'index',index,'probe',probe)
      redis.call('PEXPIRE',KEYS[3],ARGV[3])
      redis.call('ZREM',KEYS[1],ARGV[1]); redis.call('ZREM',KEYS[2],ARGV[1])
      for j=4,#KEYS,4 do redis.call('ZREM',KEYS[j],ARGV[1]) end
      redis.call('PUBLISH',ARGV[4],'grant')
      return {index,probe}
    end
  end
end
return {0,0}
`
