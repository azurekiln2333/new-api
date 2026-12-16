package service

import (
	"context"
	"slices"
	"sync"

	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// channelPoolTarget is the effective per-request limit resolved from a current
// configuration snapshot. Admission never depends on durable drain state.
type channelPoolTarget struct {
	allocation model.ChannelAllocation
	// poolEntryID is the Key entry that owns an independent Key pool. It is 0
	// when the selected allocation inherits the shared channel pool.
	poolEntryID int64
	limit       int
}

type channelPoolPolicy struct {
	mu         sync.Mutex
	database   *gorm.DB
	channelID  int
	owners     int
	retired    bool
	registered bool
	leases     map[*ChannelCapacityLease]struct{}
	// targets caches the latest authoritative snapshot for this channel. Every
	// admission re-reads the snapshot; the cache only serves the queue and
	// allocation lookups that follow it.
	targets map[int64]channelPoolTarget
}

var channelPoolPolicies = struct {
	sync.Mutex
	bootID  string
	entries map[int]*channelPoolPolicy
}{bootID: uuid.NewString(), entries: make(map[int]*channelPoolPolicy)}

// beginChannelPoolPolicy binds one request to this node's in-memory policy
// guard for a channel. It never opens a database transaction, never locks a
// channel row and never waits on durable participant or generation state while
// holding the process lock: a dead, partitioned or pending-drained boot cannot
// block new admission.
func beginChannelPoolPolicy(ctx context.Context, channelID int) (*channelPoolPolicy, func(), *types.NewAPIError) {
	if err := ctx.Err(); err != nil {
		return nil, nil, channelWaitContextError(ctx)
	}
	channelPoolPolicies.Lock()
	policy := channelPoolPolicies.entries[channelID]
	if policy == nil || policy.database != model.DB {
		policy = &channelPoolPolicy{channelID: channelID, database: model.DB, leases: make(map[*ChannelCapacityLease]struct{}), targets: make(map[int64]channelPoolTarget)}
		channelPoolPolicies.entries[channelID] = policy
	}
	channelPoolPolicies.Unlock()
	policy.mu.Lock()
	if policy.retired {
		policy.mu.Unlock()
		return nil, nil, channelCapacityError(types.ErrorCodeChannelCapacityUnavailable)
	}
	policy.owners++
	register := !policy.registered && !policy.retired
	policy.registered = true
	policy.mu.Unlock()
	if register {
		// Durable participant metadata is visibility only. It runs once per boot
		// outside the process lock and never gates admission: a timeout or dead
		// peer cannot block or reject this request. The insert never reads or
		// locks the channel row, so an admin edit holding that row cannot stall
		// admission either.
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), channelCapacityAdmissionTimeout())
		_ = model.EnsureChannelCapacityParticipant(ctx, channelID, channelPoolPolicies.bootID, policy.database)
		cancel()
	}
	var once sync.Once
	return policy, func() { once.Do(policy.release) }, nil
}

func (p *channelPoolPolicy) release() {
	p.mu.Lock()
	if p.owners > 0 {
		p.owners--
	}
	p.mu.Unlock()
}

// FlushChannelCapacityDrains is retained for shutdown callers and existing
// fixtures. Durable drain metadata is advisory only, so there is nothing left
// to flush or poll: admission resolves the current configuration snapshot on
// every request.
func FlushChannelCapacityDrains(ctx context.Context) error {
	return ctx.Err()
}

// drain is retained as a no-op: a coordinator mismatch never means this boot
// must write a durable pending drain. The next request resolves a fresh
// snapshot and the Redis pool rebuilds from its live TTL ZSET.
func (p *channelPoolPolicy) drain(context.Context) {}

// target reports the effective limit resolved for one Key entry: the Key's own
// positive pool, otherwise the shared channel pool. Zero means unlimited.
func (p *channelPoolPolicy) target(entryID int64) (poolEntryID int64, limit int, ok bool) {
	p.mu.Lock()
	resolved, found := p.targets[entryID]
	p.mu.Unlock()
	if !found {
		return 0, 0, false
	}
	return resolved.poolEntryID, resolved.limit, true
}

func (p *channelPoolPolicy) attachLease(lease *ChannelCapacityLease, release func()) {
	p.mu.Lock()
	p.leases[lease] = struct{}{}
	if p.retired {
		lease.cancel(channelCapacityError(types.ErrorCodeChannelCapacityUnavailable))
	}
	p.mu.Unlock()
	lease.poolPolicy = p
	lease.policyRelease = func() {
		p.mu.Lock()
		delete(p.leases, lease)
		p.mu.Unlock()
		release()
	}
}

// resolveTarget validates the selected allocation against a current read-only
// snapshot and returns its effective limit. Key independent limits win over
// the shared channel limit; zero or unset means unlimited. Changes to the
// configuration take effect for the next request without waiting for any old
// boot to report drained.
//
// When matchEntryOnly is true (used by queued waiters), an existing entry whose
// credential or revision changed while queued still resolves to the fresh
// snapshot so the waiter can be granted once capacity frees and the caller can
// immediately reject the stale credential/revision instead of hanging in queue.
func (p *channelPoolPolicy) resolveTarget(ctx context.Context, allocation model.ChannelAllocation, matchEntryOnly bool) (channelPoolTarget, *types.NewAPIError) {
	if err := ctx.Err(); err != nil {
		return channelPoolTarget{}, channelWaitContextError(ctx)
	}
	if allocation.ChannelID <= 0 {
		// Unsaved previews have no durable allocation identity.
		return channelPoolTarget{allocation: allocation}, nil
	}
	snapshot, err := model.ReadChannelKeyEntriesSnapshot(ctx, allocation.ChannelID)
	if err != nil {
		return channelPoolTarget{}, types.NewError(err, types.ErrorCodeGetChannelFailed, types.ErrOptionWithSkipRetry())
	}
	position := slices.Index(snapshot.KeyEntryIDs, allocation.EntryID)
	selected, exists := snapshot.ChannelAllocationByPosition(position)
	if !exists || selected.EntryID != allocation.EntryID || (!matchEntryOnly && (selected.Revision != allocation.Revision || selected.Key != allocation.Key)) {
		return channelPoolTarget{}, types.NewError(model.ErrChannelKeyEntryRevisionStale, types.ErrorCodeChannelKeyScopeUnsatisfied, types.ErrOptionWithSkipRetry())
	}
	limit := 0
	if selected.MaxConcurrentRequests != nil {
		if *selected.MaxConcurrentRequests > 0 {
			limit = *selected.MaxConcurrentRequests
		}
	} else if channelLimit := snapshot.GetSetting().MaxConcurrentRequests; channelLimit != nil && *channelLimit > 0 {
		limit = *channelLimit
	}
	poolEntryID := int64(0)
	if limit > 0 && selected.MaxConcurrentRequests != nil {
		poolEntryID = selected.EntryID
	}
	target := channelPoolTarget{allocation: selected, poolEntryID: poolEntryID, limit: limit}
	p.mu.Lock()
	if p.targets == nil {
		p.targets = make(map[int64]channelPoolTarget)
	}
	p.targets[selected.EntryID] = target
	p.mu.Unlock()
	return target, nil
}

// allocation reports the latest snapshot resolved for one Key entry. Queue
// candidates resolve their own snapshot before this lookup; an entry that has
// never been resolved is treated as stale, never guessed.
func (p *channelPoolPolicy) allocation(entryID int64) (model.ChannelAllocation, bool) {
	p.mu.Lock()
	target, ok := p.targets[entryID]
	p.mu.Unlock()
	return target.allocation, ok
}
