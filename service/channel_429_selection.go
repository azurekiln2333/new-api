package service

import (
	"context"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	kitdto "github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/gin-gonic/gin"
)

// One snapshot covers saved routes, affinity, ordinary candidates and fallback.
// Model callbacks only inspect this snapshot; Redis is never read under its lock.
type channel429Selection struct {
	ctx            *gin.Context
	snapshot       *channel429AvoidSnapshot
	seen           map[int]bool
	earliest       int64
	probe          bool
	probeChannelID int
}

func newChannel429Selection(c *gin.Context) *channel429Selection {
	ctx := context.Background()
	if c != nil && c.Request != nil {
		ctx = c.Request.Context()
	}
	return &channel429Selection{ctx: c, snapshot: readChannel429Avoid(ctx), seen: make(map[int]bool)}
}

func (selection *channel429Selection) unavailableUntil(channel *model.Channel) int64 {
	if channel == nil || selection.snapshot.until[channel.Id] == 0 || channel.Setting == nil {
		return 0
	}
	// Invalid configuration must not trigger GetSetting's legacy repair/write
	// while the model holds channelSyncLock.
	var settings kitdto.ChannelSettings
	if common.UnmarshalJsonStr(*channel.Setting, &settings) != nil {
		return 0
	}
	if _, _, enabled := settings.AvoidAfter429Policy(); !enabled {
		return 0
	}
	return selection.snapshot.until[channel.Id]
}

func (selection *channel429Selection) event(channel *model.Channel, reason string) {
	until := selection.unavailableUntil(channel)
	if until == 0 {
		return
	}
	var settings kitdto.ChannelSettings
	_ = common.UnmarshalJsonStr(*channel.Setting, &settings)
	threshold, seconds, _ := settings.AvoidAfter429Policy()
	RequestPolicy(selection.ctx).AddEvent(PolicyEvent{ChannelID: channel.Id, Health: "unchanged",
		Decision: PolicyDecision{Action: "select", Reason: reason, Source: "routing"},
		Channel429Avoid: &Channel429AvoidEvent{ChannelID: channel.Id, Action: reason, Threshold: threshold,
			CooldownSeconds: seconds, CooldownUntil: until, SharedStore: selection.snapshot.store}})
}

func (selection *channel429Selection) accepts(channel *model.Channel) bool {
	until := selection.unavailableUntil(channel)
	if selection.probe {
		return until > 0 && until == selection.earliest
	}
	if until == 0 {
		return true
	}
	if !selection.seen[channel.Id] {
		selection.seen[channel.Id] = true
		selection.event(channel, "channel_429_cooldown")
	}
	return false
}

func (selection *channel429Selection) policy() []model.ChannelSelectionPolicy {
	if len(selection.snapshot.until) == 0 {
		return nil
	}
	return []model.ChannelSelectionPolicy{selection.candidates}
}

func (selection *channel429Selection) candidates(channels []*model.Channel) []*model.Channel {
	kept := make([]*model.Channel, 0, len(channels))
	for _, channel := range channels {
		if until := selection.unavailableUntil(channel); !selection.probe && until > 0 && (selection.earliest == 0 || until < selection.earliest) {
			selection.earliest = until
		}
		if selection.accepts(channel) {
			kept = append(kept, channel)
		}
	}
	return kept
}

// An exhausted ordinary pass can advance auto-group state. Restore that pass
// before the immediate earliest-expiry probe, never spend retries on a read.
func selectChannelWith429Policy(param *RetryParam, selection *channel429Selection) (*model.Channel, string, error) {
	retry, reset := param.Retry, param.resetNextTry
	groupIndex, hasGroupIndex := common.GetContextKey(param.Ctx, constant.ContextKeyAutoGroupIndex)
	retryIndex, hasRetryIndex := common.GetContextKey(param.Ctx, constant.ContextKeyAutoGroupRetryIndex)
	offset, hasOffset := param.Ctx.Get(ginKeyChannelAffinityRetryOffset)
	channel, group, err := selectSatisfiedChannel(param, false, selection)
	if err != nil || channel != nil || selection.earliest == 0 {
		return channel, group, err
	}
	param.Retry, param.resetNextTry = retry, reset
	if hasGroupIndex {
		common.SetContextKey(param.Ctx, constant.ContextKeyAutoGroupIndex, groupIndex)
	} else {
		common.SetContextKey(param.Ctx, constant.ContextKeyAutoGroupIndex, 0)
	}
	if hasRetryIndex {
		common.SetContextKey(param.Ctx, constant.ContextKeyAutoGroupRetryIndex, retryIndex)
	}
	if hasOffset {
		param.Ctx.Set(ginKeyChannelAffinityRetryOffset, offset)
	} else {
		param.Ctx.Set(ginKeyChannelAffinityRetryOffset, 0)
	}
	selection.probe = true
	// Saved Key order cannot precede expiry ordering or effective model priority
	// in the cold-pool fallback. Keys are selected normally after the channel.
	channel, group, err = selectSatisfiedChannel(param, false, selection)
	if channel != nil {
		selection.probeChannelID = channel.Id
		// Expiry chooses the channel; the selected channel still retains its
		// eligible saved allocation order instead of redrawing a saved Key.
		selectModelKeyRoute(param.Ctx, group, param.ModelName, GetChannelConstraints(param.Ctx).Filters, selection)
		selection.event(channel, "channel_429_cooldown_probe")
	}
	return channel, group, err
}
