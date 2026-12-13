package service

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

type channelPoolPolicy struct {
	mu            sync.Mutex
	database      *gorm.DB
	channelID     int
	owners        int
	registered    bool
	retired       bool
	leases        map[*ChannelCapacityLease]struct{}
	blocked       bool
	pendingLogged bool
	dirty         bool
	state         model.ChannelCapacityPolicyState
}

var channelPoolPolicies = struct {
	sync.Mutex
	bootID  string
	entries map[int]*channelPoolPolicy
	once    sync.Once
}{bootID: uuid.NewString(), entries: make(map[int]*channelPoolPolicy)}

// Admission revalidates the authoritative configuration under the channel lock.
// Pending drain metadata is advisory: dead boots cannot block new requests.
func beginChannelPoolPolicy(ctx context.Context, channelID int) (*channelPoolPolicy, func(), *types.NewAPIError) {
	channelPoolPolicies.Lock()
	policy := channelPoolPolicies.entries[channelID]
	if policy == nil || policy.database != model.DB {
		policy = &channelPoolPolicy{channelID: channelID, database: model.DB, leases: make(map[*ChannelCapacityLease]struct{})}
		channelPoolPolicies.entries[channelID] = policy
	}
	channelPoolPolicies.Unlock()
	channelPoolPolicies.once.Do(func() { go maintainChannelPoolPolicies() })
	policy.mu.Lock()
	defer policy.mu.Unlock()
	if policy.retired {
		return nil, nil, channelCapacityError(types.ErrorCodeChannelCapacityUnavailable)
	}
	state, err := model.UpdateChannelCapacityParticipant(ctx, channelID, channelPoolPolicies.bootID, true, false, policy.database)
	if err != nil {
		return nil, nil, channelCapacityError(types.ErrorCodeChannelCapacityUnavailable)
	}
	policy.state = state
	policy.blocked = false
	policy.dirty = true
	policy.registered = !state.Pending
	if state.Pending && !policy.pendingLogged {
		logger.LogWarn(channelCapacityDiagnosticContext(ctx), common.LogText("channel capacity drain pending; continuing admission: channel_id=%d", channelID))
		policy.pendingLogged = true
	} else if !state.Pending {
		policy.pendingLogged = false
	}
	policy.owners++
	var once sync.Once
	return policy, func() { once.Do(policy.release) }, nil
}

func (p *channelPoolPolicy) release() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.owners--
	// Retain the conservative active epoch until the shared maintenance sweep.
	// Sequential fast requests therefore do not each write two SQL transactions.
	p.dirty = true
}

func (p *channelPoolPolicy) drain(ctx context.Context) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.blocked = false
	p.dirty = true
	state, err := model.UpdateChannelCapacityParticipant(ctx, p.channelID, channelPoolPolicies.bootID, p.owners > 0, true, p.database)
	if err == nil {
		p.state = state
	}
}

func maintainChannelPoolPolicies() {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for range ticker.C {
		channelPoolPolicies.Lock()
		entries := make([]*channelPoolPolicy, 0, len(channelPoolPolicies.entries))
		for _, entry := range channelPoolPolicies.entries {
			entries = append(entries, entry)
		}
		channelPoolPolicies.Unlock()
		for _, entry := range entries {
			entry.mu.Lock()
			if entry.owners == 0 && !entry.dirty {
				entry.mu.Unlock()
				continue
			}
			ctx, cancel := context.WithTimeout(context.Background(), channelCapacityRedisTimeout)
			state, err := model.UpdateChannelCapacityParticipant(ctx, entry.channelID, channelPoolPolicies.bootID, entry.owners > 0, false, entry.database)
			cancel()
			if entry.owners == 0 && errors.Is(err, gorm.ErrRecordNotFound) {
				// A deleted channel cannot admit another owner. Its actual local
				// drain is complete, so stop querying the retired channel row.
				entry.dirty, entry.registered, entry.blocked = false, false, true
			} else if err == nil {
				state.MayInitializeCoordinator = false
				entry.state = state
				entry.blocked = false
				entry.dirty = entry.owners > 0
				entry.registered = entry.owners > 0 && !state.Pending
			} else {
				// Finite requests already fail closed on lost Redis ownership;
				// stopping new local admission also prevents stale-policy starts.
				entry.blocked = true
				if errors.Is(err, model.ErrChannelCapacityBootRetired) {
					entry.retired = true
					for lease := range entry.leases {
						lease.cancel(channelCapacityError(types.ErrorCodeChannelCapacityUnavailable))
					}
				}
			}
			entry.mu.Unlock()
		}
	}
}

// FlushChannelCapacityDrains publishes only proven-idle local epochs. Shutdown
// cannot mark a still-running stream or detached provider continuation drained.
func FlushChannelCapacityDrains(ctx context.Context) error {
	channelPoolPolicies.Lock()
	entries := make([]*channelPoolPolicy, 0, len(channelPoolPolicies.entries))
	for _, entry := range channelPoolPolicies.entries {
		entries = append(entries, entry)
	}
	channelPoolPolicies.Unlock()
	var failures []error
	for _, entry := range entries {
		entry.mu.Lock()
		if entry.owners != 0 || !entry.dirty || entry.retired {
			entry.mu.Unlock()
			continue
		}
		state, err := model.UpdateChannelCapacityParticipant(ctx, entry.channelID, channelPoolPolicies.bootID, false, false, entry.database)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			// No allocation on a deleted channel can admit new work. The local
			// epoch is already proven idle; do not keep polling a removed row.
			entry.dirty, entry.registered, entry.blocked = false, false, true
			err = nil
		} else if err == nil {
			entry.state, entry.dirty, entry.registered = state, false, false
			entry.blocked = false
		}
		entry.mu.Unlock()
		if err != nil {
			failures = append(failures, err)
		}
	}
	return errors.Join(failures...)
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

func (p *channelPoolPolicy) target(entryID int64) (int64, int, int64, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.blocked || !p.state.EntryIDs[entryID] {
		return 0, 0, 0, false
	}
	initialize := p.state.Pending || (p.state.MayInitializeCoordinator && p.owners == 1)
	p.state.MayInitializeCoordinator = false
	if limit := p.state.EntryLimits[entryID]; limit != nil {
		return entryID, *limit, p.state.Generation, initialize
	}
	return 0, p.state.ChannelLimit, p.state.Generation, initialize
}

func (p *channelPoolPolicy) allocation(entryID int64) (model.ChannelAllocation, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	allocation, ok := p.state.Allocations[entryID]
	return allocation, ok
}
