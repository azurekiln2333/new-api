package service

import (
	"context"
	"errors"
	"slices"

	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
)

// ChannelDiagnosticAdmission owns the waiting deadline for one trusted console
// or background operation. It never selects a different channel or authorizes
// access: callers revalidate current channel/key/model policy after a grant.
type diagnosticCapacityContextKey struct{}

type ChannelDiagnosticAdmission struct {
	waiter *ChannelWaiter
}

// NewChannelDiagnosticAdmission is for server-side diagnostic and management
// operations only. Background work shares a bounded internal queue bucket, not
// an invented user identity. Ordinary NewChannelWaiter still requires a user.
func NewChannelDiagnosticAdmission(ctx context.Context, userID int) *ChannelDiagnosticAdmission {
	waiter := NewChannelWaiter(ctx, max(0, userID))
	waiter.internal = userID <= 0
	return &ChannelDiagnosticAdmission{waiter: waiter}
}

// Acquire returns an already-counted lease. Keep this owner for all attempts,
// close it when the operation ends, and release each lease after body cleanup.
// Unsaved previews have no shared channel identity and cannot enter the queue.
func (a *ChannelDiagnosticAdmission) Acquire(ctx context.Context, channelID int, settings dto.ChannelSettings) (*ChannelCapacityLease, *types.NewAPIError) {
	if ctx.Err() != nil {
		return nil, channelWaitContextError(ctx)
	}
	if a.waiter.ctx.Err() != nil {
		return nil, channelWaitContextError(a.waiter.ctx)
	}
	if channelID <= 0 {
		return &ChannelCapacityLease{ctx: ctx}, nil
	}
	// Initial diagnostics return the atomic local refusal immediately. Only
	// an explicitly classified upstream-busy retry enters Wait.
	return AcquireChannelCapacity(ctx, channelID, settings)
}

// Wait is for an explicitly recognized upstream concurrency refusal. Unlike
// ordinary unlimited admission it coordinates a bounded recovery probe even
// without a configured local limit. Generic 429 and quota errors are not busy.
func (a *ChannelDiagnosticAdmission) Wait(ctx context.Context, channelID int, settings dto.ChannelSettings) (*ChannelCapacityLease, *types.NewAPIError) {
	grant, apiErr := a.waiter.Wait(ctx, []ChannelWaitCandidate{{ChannelID: channelID, Settings: settings}})
	if apiErr != nil {
		return nil, apiErr
	}
	return grant.Lease, nil
}

// DiagnosticChannelAllocation binds a saved management operation to the actual
// allocation selected before admission. Unsaved previews have no pool identity.
func DiagnosticChannelAllocation(channel *model.Channel, position int, contexts ...context.Context) (model.ChannelAllocation, error) {
	if channel == nil {
		return model.ChannelAllocation{}, errors.New("channel not found")
	}
	if channel.Id <= 0 {
		return model.ChannelAllocation{}, nil
	}
	allocation, ok := channel.ChannelAllocationByPosition(max(0, position))
	if !ok && len(channel.KeyEntryIDs) == 0 {
		ctx := context.Background()
		if len(contexts) > 0 && contexts[0] != nil {
			ctx = contexts[0]
		}
		current, err := model.ReadChannelKeyEntriesSnapshot(ctx, channel.Id)
		if err != nil {
			return model.ChannelAllocation{}, err
		}
		// Hydrate the original projection, not just the returned allocation.
		// Later reload callbacks must retain the same selected IDs and revisions.
		// Never infer a narrowed snapshot's identity from credential text.
		if channel.ChannelInfo.IsMultiKey != current.ChannelInfo.IsMultiKey || !slices.Equal(channel.GetKeys(), current.GetKeys()) {
			return model.ChannelAllocation{}, errors.New("channel key configuration changed during admission")
		}
		channel.KeyEntryIDs = current.KeyEntryIDs
		channel.KeyEntryRevisions = current.KeyEntryRevisions
		channel.KeyEntryIDStrings = current.KeyEntryIDStrings
		channel.KeyEntryConcurrentRequests = current.KeyEntryConcurrentRequests
		channel.ChannelInfo.ConcurrencyGroups = current.ChannelInfo.ConcurrencyGroups
		channel.ChannelInfo.KeyConcurrencyGroups = current.ChannelInfo.KeyConcurrencyGroups
		channel.ChannelInfo.ConcurrencyGroupSequence = current.ChannelInfo.ConcurrencyGroupSequence
		channel.ChannelInfo.KeyEntryRevision = current.ChannelInfo.KeyEntryRevision
		allocation, ok = channel.ChannelAllocationByPosition(max(0, position))
	}
	if !ok || allocation.EntryID <= 0 || allocation.Revision <= 0 {
		return model.ChannelAllocation{}, errors.New("channel key configuration changed during admission")
	}
	return allocation, nil
}

// SameDiagnosticAllocation prevents an admitted operation from switching to a
// sibling pool when its credentials or policy were edited while it waited.
func SameDiagnosticAllocation(before, after model.ChannelAllocation) bool {
	if before.ChannelID != after.ChannelID || before.EntryID != after.EntryID || before.AuthorizationEpoch != after.AuthorizationEpoch || before.Revision != after.Revision || before.Key != after.Key || before.CapacityPoolID() != after.CapacityPoolID() {
		return false
	}
	if before.ConcurrencyGroupID > 0 {
		return before.ConcurrencyGroupLimit != nil && after.ConcurrencyGroupLimit != nil && *before.ConcurrencyGroupLimit == *after.ConcurrencyGroupLimit
	}
	if before.MaxConcurrentRequests == nil || after.MaxConcurrentRequests == nil {
		return before.MaxConcurrentRequests == nil && after.MaxConcurrentRequests == nil
	}
	return *before.MaxConcurrentRequests == *after.MaxConcurrentRequests
}

func (a *ChannelDiagnosticAdmission) AcquireAllocation(ctx context.Context, allocation model.ChannelAllocation, settings dto.ChannelSettings) (*ChannelCapacityLease, *types.NewAPIError) {
	if allocation.EntryID <= 0 {
		return a.Acquire(ctx, allocation.ChannelID, settings)
	}
	if ctx.Err() != nil {
		return nil, channelWaitContextError(ctx)
	}
	if a.waiter.ctx.Err() != nil {
		return nil, channelWaitContextError(a.waiter.ctx)
	}
	return AcquireAllocationChannelCapacity(context.WithValue(ctx, diagnosticCapacityContextKey{}, true), allocation)
}

func (a *ChannelDiagnosticAdmission) WaitAllocation(ctx context.Context, allocation model.ChannelAllocation, settings dto.ChannelSettings) (*ChannelCapacityLease, *types.NewAPIError) {
	if allocation.EntryID <= 0 {
		return a.Wait(ctx, allocation.ChannelID, settings)
	}
	grant, apiErr := a.waiter.Wait(context.WithValue(ctx, diagnosticCapacityContextKey{}, true), []ChannelWaitCandidate{{ChannelID: allocation.ChannelID, Settings: settings, Allocation: allocation}})
	if apiErr != nil {
		return nil, apiErr
	}
	return grant.Lease, nil
}

func (a *ChannelDiagnosticAdmission) Close() {
	if a != nil {
		a.waiter.Close()
	}
}
