package service

import (
	"context"
	"fmt"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
)

type channelCapacityPool struct {
	channelID int
	entryID   int64
}

type accountCapacitySelectionKey struct{}
type accountCapacitySelection struct {
	id      int
	invalid bool
}

// WithAccountCapacitySelection binds a trusted server-side account selection
// before the host acquires its one channel lease. It neither admits nor counts.
func WithAccountCapacitySelection(ctx context.Context, accountID int) context.Context {
	previous, exists := ctx.Value(accountCapacitySelectionKey{}).(accountCapacitySelection)
	selection := accountCapacitySelection{id: accountID, invalid: accountID <= 0}
	if exists && (previous.invalid || previous.id != accountID) {
		selection.invalid = true
	}
	return context.WithValue(ctx, accountCapacitySelectionKey{}, selection)
}

// AcquireAllocationAccountCapacity is an alternative to the ordinary host
// acquisition, not an additional slot. Every resource is acquired atomically.
func AcquireAllocationAccountCapacity(ctx context.Context, allocation model.ChannelAllocation, accountID int) (*ChannelCapacityLease, *types.NewAPIError) {
	return AcquireAllocationChannelCapacity(WithAccountCapacitySelection(ctx, accountID), allocation)
}

func accountCapacityConstraint(ctx context.Context, channelID int) (int, int, *types.NewAPIError) {
	selection, exists := ctx.Value(accountCapacitySelectionKey{}).(accountCapacitySelection)
	if !exists {
		return 0, 0, nil
	}
	if selection.invalid || selection.id <= 0 {
		return 0, 0, types.NewError(model.ErrChannelKeyEntryRevisionStale, types.ErrorCodeChannelKeyScopeUnsatisfied, types.ErrOptionWithSkipRetry())
	}
	account, err := model.GetAccount(ctx, selection.id)
	if err != nil || account == nil || account.Id != selection.id || account.Concurrency < 0 {
		apiErr := capacityResourceRefusal(ctx, channelID, fmt.Sprintf("account:%d", selection.id), "account", 0, nil, "account_config_unavailable")
		return 0, 0, apiErr
	}
	return account.Id, account.Concurrency, nil
}

// These old key constructors are retained only for legacy inspection/cleanup.
// They are never read or written by v3 admission, renewal or sampling.
func channelCapacityPoolKey(channelID int, entryID int64) string {
	return fmt.Sprintf("new-api:channel-capacity-pool:%d:%d", channelID, entryID)
}
func channelCapacityControlKey(channelID int) string {
	return fmt.Sprintf("new-api:channel-capacity-policy:%d", channelID)
}

// FenceRetiredChannelCapacityBoot is inert for v3. A durable SQL boot row cannot
// revoke a Redis owner or turn an expired lease into a permanent admission gate.
func FenceRetiredChannelCapacityBoot(context.Context, int, string) error { return nil }

// AcquireAllocationChannelCapacity resolves current configuration without SQL
// participant writes, cached policy gates or generation counters. Revision and
// credential validation remain authorization fences, not capacity identities.
func AcquireAllocationChannelCapacity(ctx context.Context, allocation model.ChannelAllocation) (*ChannelCapacityLease, *types.NewAPIError) {
	return acquireAllocationChannelCapacity(ctx, allocation, false)
}

func currentCapacityAllocation(ctx context.Context, allocation model.ChannelAllocation) (model.ChannelAllocation, int, *types.NewAPIError) {
	if allocation.ChannelID <= 0 || allocation.EntryID <= 0 || allocation.Revision <= 0 {
		return model.ChannelAllocation{}, 0, types.NewError(model.ErrChannelKeyEntryRevisionStale, types.ErrorCodeChannelKeyScopeUnsatisfied, types.ErrOptionWithSkipRetry())
	}
	channel, err := model.ReadChannelKeyEntriesSnapshot(ctx, allocation.ChannelID)
	if err != nil {
		return model.ChannelAllocation{}, 0, capacityRefusal(ctx, allocation.ChannelID, allocation.CapacityPoolID(), 0, nil, "channel_config_unavailable")
	}
	return capacityAllocationFromSnapshot(ctx, channel, allocation)
}

// One current channel snapshot can validate every queued alternative on that
// channel without repeating a transaction per Key. It grants no authorization;
// the host still revalidates its request/model/owner policy after a grant.
func capacityAllocationFromSnapshot(ctx context.Context, channel *model.Channel, allocation model.ChannelAllocation) (model.ChannelAllocation, int, *types.NewAPIError) {
	for index, id := range channel.KeyEntryIDs {
		if id != allocation.EntryID {
			continue
		}
		current, exists := channel.ChannelAllocationByPosition(index)
		diagnostic, _ := ctx.Value(diagnosticCapacityContextKey{}).(bool)
		if !exists || current.AuthorizationEpoch != allocation.AuthorizationEpoch || !channel.AcceptsPinCompatibleRevision(current.EntryID, allocation.Revision, current.Revision) || current.Key != allocation.Key ||
			current.UserID != allocation.UserID || current.UpstreamProtocol != allocation.UpstreamProtocol || !diagnostic && channel.Status != common.ChannelStatusEnabled {
			break
		}
		// Trusted management recovery intentionally tests disabled credentials;
		// ordinary relay never receives this package-private capability.
		if status, set := channel.ChannelInfo.MultiKeyStatusList[index]; !diagnostic && set && status != common.ChannelStatusEnabled {
			break
		}
		var settings dto.ChannelSettings
		if channel.Setting != nil && *channel.Setting != "" && common.UnmarshalJsonStr(*channel.Setting, &settings) != nil {
			return model.ChannelAllocation{}, 0, capacityRefusal(ctx, allocation.ChannelID, allocation.CapacityPoolID(), 0, nil, "channel_config_invalid")
		}
		limit := 0
		if configured := current.CapacityLimit(settings.MaxConcurrentRequests); configured != nil {
			limit = max(0, *configured)
		}
		return current, limit, nil
	}
	return model.ChannelAllocation{}, 0, types.NewError(model.ErrChannelKeyEntryRevisionStale, types.ErrorCodeChannelKeyScopeUnsatisfied, types.ErrOptionWithSkipRetry())
}

func acquireAllocationChannelCapacity(ctx context.Context, allocation model.ChannelAllocation, _ bool) (*ChannelCapacityLease, *types.NewAPIError) {
	current, limit, apiErr := currentCapacityAllocation(ctx, allocation)
	if apiErr != nil {
		if IsChannelCapacityError(apiErr) {
			logCapacityRefusal(ctx, apiErr)
		}
		return nil, apiErr
	}
	return acquireCapacityPool(ctx, common.RDB, current.ChannelID, current.EntryID, current.CapacityPoolID(), limit)
}
