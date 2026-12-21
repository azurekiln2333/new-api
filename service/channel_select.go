package service

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"net/http"
	"slices"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
)

func GetChannelConstraints(c *gin.Context) *dto.ChannelConstraints {
	if c == nil {
		return &dto.ChannelConstraints{}
	}
	if existing, ok := common.GetContextKeyType[*dto.ChannelConstraints](c, constant.ContextKeyChannelConstraints); ok && existing != nil {
		return existing
	}
	constraints := &dto.ChannelConstraints{}
	common.SetContextKey(c, constant.ContextKeyChannelConstraints, constraints)
	return constraints
}

func AppendTaskPluginIdentityFilter(c *gin.Context, pluginKey string) {
	if c == nil {
		return
	}
	channelTypes, pluginKeys := pinnedTaskPluginIdentities(c, pluginKey)
	filter := dto.ChannelFilter{
		Kind:                   dto.FilterTaskPluginIdentity,
		TaskPluginKey:          pluginKey,
		TaskPluginChannelTypes: channelTypes,
		TaskPluginKeys:         pluginKeys,
	}
	if c.Request != nil && c.Request.URL != nil {
		// An ordinary request may run on a plugin channel whose relay routes serve its path.
		filter.RequestPath = common.NormalizeRelayPath(c.Request.URL.Path)
	}
	GetChannelConstraints(c).AddFilter(filter)
}

type RetryParam struct {
	Ctx          *gin.Context
	TokenGroup   string
	ModelName    string
	RequestPath  string
	Retry        *int
	resetNextTry bool
}

// Selecting an auto-group candidate prepares routing for its next upstream
// retry. Capacity rejection must restore this candidate's unused attempt.
type autoGroupAdmissionRetry struct {
	channelID           int
	groupIndex          int
	retry               int
	resetNextTry        bool
	affinityRetryOffset int
}

func (p *RetryParam) GetRetry() int {
	if p.Retry == nil {
		return 0
	}
	return *p.Retry
}

func (p *RetryParam) SetRetry(retry int) {
	p.Retry = &retry
}

func (p *RetryParam) IncreaseRetry() {
	if p.resetNextTry {
		p.resetNextTry = false
		return
	}
	if p.Retry == nil {
		p.Retry = new(int)
	}
	*p.Retry++
}

func (p *RetryParam) ResetRetryNextTry() {
	p.resetNextTry = true
}

// restoreUnusedAutoGroupAttempt reverses the next-group preparation when a
// selected candidate was rejected before consuming an upstream attempt.
func (p *RetryParam) restoreUnusedAutoGroupAttempt(c *gin.Context, channelID int, snapshot *autoGroupAdmissionRetry) {
	if p == nil || p.TokenGroup != "auto" || snapshot == nil || snapshot.channelID != channelID {
		return
	}
	common.SetContextKey(c, constant.ContextKeyAutoGroupIndex, snapshot.groupIndex)
	p.SetRetry(snapshot.retry)
	p.resetNextTry = snapshot.resetNextTry
	c.Set(ginKeyChannelAffinityRetryOffset, snapshot.affinityRetryOffset)
}

// IsChannelBudgetCandidateRejection identifies a local budget refusal, not an
// upstream status or a credential failure. The existing ledger sets this marker
// when it translates its exhaustion sentinel into a safe public error.
func IsChannelBudgetCandidateRejection(c *gin.Context, err *types.NewAPIError) bool {
	return err != nil && (errors.Is(err, model.ErrBudgetExhausted) ||
		(err.GetErrorCode() == types.ErrorCodeChannelKeyScopeUnsatisfied && c.GetBool("channel_budget_candidate_rejected")))
}

// RetryChannelBudgetAdmission excludes this channel for the current request
// only. In particular, exhausting a budget is not a health failure or a reason
// to park in the upstream capacity queue.
func RetryChannelBudgetAdmission(c *gin.Context, channelID int, err *types.NewAPIError, retry *RetryParam) bool {
	if !IsChannelBudgetCandidateRejection(c, err) || channelID <= 0 || c.Request.Context().Err() != nil || c.Writer.Written() {
		return false
	}
	state := RequestPolicy(c)
	_, pinned, _ := GetChannelConstraints(c).ResolvedPin()
	if pinned || state.SessionMode == "strict" || ShouldSkipRetryAfterChannelAffinityFailure(c) || slices.Contains(state.BudgetRejectedChannelIDs, channelID) {
		return false
	}
	state.BudgetRejectedChannelIDs = append(state.BudgetRejectedChannelIDs, channelID)
	retry.restoreUnusedAutoGroupAttempt(c, channelID, state.selectedAutoGroupRetry)
	state.AddEvent(PolicyEvent{ChannelID: channelID, Status: err.StatusCode,
		ErrorCode: string(err.GetErrorCode()), ErrorSource: "local", Health: "unchanged",
		Decision: PolicyDecision{Action: "select", Reason: "channel_budget_exhausted", Source: "routing"}})
	return true
}

// CacheGetRandomSatisfiedChannel first applies a saved Key route, then falls
// back to a random channel that satisfies the requirements.
// 尝试获取一个满足要求的随机渠道。
//
// For "auto" tokenGroup with cross-group Retry enabled:
// 对于启用了跨分组重试的 "auto" tokenGroup：
//
//   - Each group will exhaust all its priorities before moving to the next group.
//     每个分组会用完所有优先级后才会切换到下一个分组。
//
//   - Uses ContextKeyAutoGroupIndex to track current group index.
//     使用 ContextKeyAutoGroupIndex 跟踪当前分组索引。
//
//   - Uses ContextKeyAutoGroupRetryIndex to track the global Retry count when current group started.
//     使用 ContextKeyAutoGroupRetryIndex 跟踪当前分组开始时的全局重试次数。
//
//   - priorityRetry = Retry - startRetryIndex, represents the priority level within current group.
//     priorityRetry = Retry - startRetryIndex，表示当前分组内的优先级级别。
//
//   - When GetRandomSatisfiedChannel returns nil (priorities exhausted), moves to next group.
//     当 GetRandomSatisfiedChannel 返回 nil（优先级用完）时，切换到下一个分组。
//
// Example flow (2 groups, each with 2 priorities, RetryTimes=3):
// 示例流程（2个分组，每个有2个优先级，RetryTimes=3）：
//
//	Retry=0: GroupA, priority0 (startRetryIndex=0, priorityRetry=0)
//	         分组A, 优先级0
//
//	Retry=1: GroupA, priority1 (startRetryIndex=0, priorityRetry=1)
//	         分组A, 优先级1
//
//	Retry=2: GroupA exhausted → GroupB, priority0 (startRetryIndex=2, priorityRetry=0)
//	         分组A用完 → 分组B, 优先级0
//
//	Retry=3: GroupB, priority1 (startRetryIndex=2, priorityRetry=1)
//	         分组B, 优先级1
func CacheGetRandomSatisfiedChannel(param *RetryParam) (*model.Channel, string, error) {
	state := responsesAffinity(param.Ctx)
	if state != nil && state.encrypted && !state.dropped && !state.unavailable && state.producer != nil {
		channel, group := PreferredResponsesEncryptedProducer(param.Ctx, param.ModelName, param.TokenGroup)
		if channel != nil {
			if pin, pinned, _ := GetChannelConstraints(param.Ctx).ResolvedPin(); pinned && pin.ChannelId != channel.Id {
				return nil, "", errors.New("encrypted Responses producer conflicts with fixed channel")
			}
			return channel, group, nil
		}
		if state.ordinaryRefusal {
			return nil, "", errors.New("Responses producer is unavailable after an ordinary input refusal")
		}
	}
	return selectChannelWith429Policy(param, newChannel429Selection(param.Ctx))
}

// selectSatisfiedChannel can probe only saved routes before affinity without
// changing their Auto-group state transitions or using ordinary routing on a miss.
func selectSatisfiedChannel(param *RetryParam, savedRouteOnly bool, selection *channel429Selection) (*model.Channel, string, error) {
	state := RequestPolicy(param.Ctx)
	state.KeyRouteEntryID = 0
	var channel *model.Channel
	var err error
	selectGroup := param.TokenGroup
	userGroup := common.GetContextKeyString(param.Ctx, constant.ContextKeyUserGroup)
	filters := GetChannelConstraints(param.Ctx).Filters
	affinityRetryOffset := param.Ctx.GetInt(ginKeyChannelAffinityRetryOffset)

	if param.TokenGroup == "auto" {
		autoGroups := GetRequestAutoGroups(param.Ctx, userGroup)
		if len(autoGroups) == 0 {
			return nil, selectGroup, errors.New("auto groups is not enabled")
		}

		// startGroupIndex: the group index to start searching from
		// startGroupIndex: 开始搜索的分组索引
		startGroupIndex := 0
		crossGroupRetry := common.GetContextKeyBool(param.Ctx, constant.ContextKeyTokenCrossGroupRetry)

		if lastGroupIndex, exists := common.GetContextKey(param.Ctx, constant.ContextKeyAutoGroupIndex); exists {
			if idx, ok := lastGroupIndex.(int); ok {
				startGroupIndex = idx
			}
		}
		// Saved Key orders are resolved across the permitted groups before
		// ordinary routing, keeping the token's group order for route matches.
		for i := startGroupIndex; i < len(autoGroups); i++ {
			channel = selectModelKeyRoute(param.Ctx, autoGroups[i], param.ModelName, filters, selection)
			if channel == nil {
				continue
			}
			if i > startGroupIndex {
				param.SetRetry(0)
				affinityRetryOffset = 0
				param.Ctx.Set(ginKeyChannelAffinityRetryOffset, 0)
			}
			startGroupIndex = i
			break
		}
		if channel == nil && savedRouteOnly {
			return nil, selectGroup, nil
		}
		// Cross-group retries also prefer an untried channel in a later group
		// over repeating a failed channel in the current group.
		excluded := state.ChannelSelectionExclusions()
		if channel == nil && crossGroupRetry && len(excluded) > 0 {
			for i := startGroupIndex; i < len(autoGroups); i++ {
				candidate, candidateErr := model.GetUntriedSatisfiedChannel(autoGroups[i], param.ModelName, excluded, filters, selection.policy()...)
				if candidateErr != nil {
					return nil, autoGroups[i], candidateErr
				}
				if candidate == nil {
					continue
				}
				channel = candidate
				if i > startGroupIndex {
					param.SetRetry(0)
					affinityRetryOffset = 0
					param.Ctx.Set(ginKeyChannelAffinityRetryOffset, 0)
				}
				startGroupIndex = i
				state.AddEvent(PolicyEvent{ChannelID: channel.Id, Group: autoGroups[i], Decision: PolicyDecision{Action: "select", Reason: "avoid_failed_channels", Source: "routing"}})
				break
			}
			if channel == nil {
				return nil, selectGroup, nil
			}
		}

		// A later group can still serve the model after an earlier lookup fails.
		var lookupErr error
		for i := startGroupIndex; i < len(autoGroups); i++ {
			autoGroup := autoGroups[i]
			// Calculate priorityRetry for current group
			// 计算当前分组的 priorityRetry
			groupRetry := param.GetRetry()
			// A new group starts from its highest priority without the affinity offset.
			if i > startGroupIndex {
				groupRetry = 0
			}
			priorityRetry := max(groupRetry-affinityRetryOffset, 0)
			logger.LogDebug(param.Ctx, "Auto selecting group: %s, priorityRetry: %d", autoGroup, priorityRetry)

			var candidate *model.Channel
			if channel == nil {
				candidate, err = selectRetryChannel(param.Ctx,
					autoGroup,
					param.ModelName,
					priorityRetry,
					filters,
					selection,
				)
			} else {
				candidate = channel
			}
			if err != nil {
				lookupErr = err
			}
			if err != nil || candidate == nil {
				// Current group has no available channel for this model, try next group
				// 当前分组没有该模型的可用渠道，尝试下一个分组
				logger.LogDebug(param.Ctx, "No available channel in group %s for model %s at priorityRetry %d, trying next group", autoGroup, param.ModelName, priorityRetry)
				// 重置状态以尝试下一个分组
				common.SetContextKey(param.Ctx, constant.ContextKeyAutoGroupIndex, i+1)
				common.SetContextKey(param.Ctx, constant.ContextKeyAutoGroupRetryIndex, 0)
				// Reset retry counter so outer loop can continue for next group
				// 重置重试计数器，以便外层循环可以为下一个分组继续
				param.SetRetry(0)
				affinityRetryOffset = 0
				param.Ctx.Set(ginKeyChannelAffinityRetryOffset, 0)
				continue
			}
			channel = candidate
			common.SetContextKey(param.Ctx, constant.ContextKeyAutoGroup, autoGroup)
			selectGroup = autoGroup
			RequestPolicy(param.Ctx).RoutedGroup = autoGroup
			logger.LogDebug(param.Ctx, "Auto selected group: %s", autoGroup)
			state.selectedAutoGroupRetry = &autoGroupAdmissionRetry{
				channelID: channel.Id, groupIndex: i, retry: groupRetry,
				resetNextTry: param.resetNextTry, affinityRetryOffset: affinityRetryOffset,
			}

			// Prepare state for next retry
			// 为下一次重试准备状态
			if crossGroupRetry && groupRetry >= common.RetryTimes {
				// Current group has exhausted all retries, prepare to switch to next group
				// This request still uses current group, but next retry will use next group
				// 当前分组已用完所有重试次数，准备切换到下一个分组
				// 本次请求仍使用当前分组，但下次重试将使用下一个分组
				logger.LogDebug(param.Ctx, "Current group %s retries exhausted (groupRetry=%d >= RetryTimes=%d), preparing switch to next group for next retry", autoGroup, groupRetry, common.RetryTimes)
				common.SetContextKey(param.Ctx, constant.ContextKeyAutoGroupIndex, i+1)
				// Reset retry counter so outer loop can continue for next group
				// 重置重试计数器，以便外层循环可以为下一个分组继续
				param.SetRetry(0)
				param.ResetRetryNextTry()
				param.Ctx.Set(ginKeyChannelAffinityRetryOffset, 0)
			} else {
				// Stay in current group, save current state
				// 保持在当前分组，保存当前状态
				common.SetContextKey(param.Ctx, constant.ContextKeyAutoGroupIndex, i)
			}
			break
		}
		if channel == nil && lookupErr != nil {
			return nil, param.TokenGroup, lookupErr
		}
	} else {
		channel = selectModelKeyRoute(param.Ctx, param.TokenGroup, param.ModelName, filters, selection)
		if channel == nil && !savedRouteOnly {
			channel, err = selectRetryChannel(param.Ctx,
				param.TokenGroup,
				param.ModelName,
				max(param.GetRetry()-affinityRetryOffset, 0),
				filters,
				selection,
			)
		}
		if err != nil {
			return nil, param.TokenGroup, err
		}
	}
	return channel, selectGroup, nil
}

// FixedChannelKeyOrder keeps a channel-only constraint while letting the
// model's order choose among that channel's eligible Keys. A producer binding
// already carries an exact allocation and takes precedence at setup.
//
// The order runs as saved allocations followed by the model's appended New
// Keys (ModelKeyRouteRemainderFor), then the ordinary polling fallback, so a
// pinned or strict channel picks a freshly added Key in console order instead
// of skipping it through the polling cursor. The result is filtered to the
// constrained channel and to untried entries; an empty result keeps the
// ordinary fallback.
func FixedChannelKeyOrder(c *gin.Context, channel *model.Channel, modelName string) []model.KeyRouteRef {
	if channel == nil {
		return nil
	}
	state := RequestPolicy(c)
	pin, pinned, _ := GetChannelConstraints(c).ResolvedPin()
	if pinned && pin.ChannelId != channel.Id || !pinned && !UserBoundChannelRouted(c) && state.SessionMode != "strict" {
		return nil
	}
	group := common.GetContextKeyString(c, constant.ContextKeyUsingGroup)
	if group == "auto" {
		group = state.RoutedGroup
		if group == "" {
			group = common.GetContextKeyString(c, constant.ContextKeyAutoGroup)
		}
		if group == "" {
			for _, candidate := range GetRequestAutoGroups(c, common.GetContextKeyString(c, constant.ContextKeyUserGroup)) {
				if model.IsChannelEnabledForGroupModel(candidate, modelName, channel.Id) {
					group = candidate
					break
				}
			}
		}
	}
	if group == "" {
		return nil
	}
	saved := model.ModelKeyRouteFor(group, modelName)
	if len(saved) == 0 {
		// Without a saved order the channel's ordinary polling, random or
		// first-key mode stays in charge, including for new Keys.
		return nil
	}
	refs := make([]model.KeyRouteRef, 0, len(saved))
	for _, ref := range saved {
		if ref.ChannelID == channel.Id && !slices.Contains(state.TriedKeyEntryIDs, ref.EntryID) {
			refs = append(refs, ref)
		}
	}
	for _, ref := range model.ModelKeyRouteRemainderFor(group, modelName) {
		if ref.ChannelID == channel.Id && !slices.Contains(state.TriedKeyEntryIDs, ref.EntryID) {
			refs = append(refs, ref)
		}
	}
	return refs
}

// selectModelKeyRoute resolves a saved allocation order without redrawing a Key
// or mutating polling state. Setup still rechecks the selected allocation.
//
// A custom plan is ordered by effective Priority descending. Within the highest
// Priority tier, all eligible positive-weight Keys across all eligible channels
// participate in a single weighted draw by each Key's effective weight (even
// when every Key shares the same weight, such as default weight 1). Explicit
// zero-weight Keys stay out of the weighted draw and are only selected in saved
// position order once all positive-weight Keys in that tier are exhausted.
// Tried or ineligible entries are removed before each draw.
type keyRouteCandidate struct {
	ref      model.KeyRouteRef
	channel  *model.Channel
	priority int64
	weight   uint
	order    int
}

// pickKeyRouteCandidate sorts candidates by effective Priority descending and
// draws one Key from the highest Priority tier by effective weight across all
// positive-weight Keys in that tier. Zero-weight Keys are only used in saved
// order when no positive-weight Key remains in the tier.
func pickKeyRouteCandidate(candidates []keyRouteCandidate) keyRouteCandidate {
	slices.SortStableFunc(candidates, func(a, b keyRouteCandidate) int {
		if a.priority != b.priority {
			if a.priority > b.priority {
				return -1
			}
			return 1
		}
		return a.order - b.order
	})
	chosen := candidates[0]
	tierSize := 1
	for tierSize < len(candidates) && candidates[tierSize].priority == candidates[0].priority {
		tierSize++
	}
	if tierSize <= 1 {
		return chosen
	}
	var total uint64
	for _, member := range candidates[:tierSize] {
		if member.weight > 0 && member.weight <= maxKeyRoutingWeights {
			total += uint64(member.weight)
		}
	}
	if total == 0 {
		return chosen
	}
	draw := keyRouteDraw(total)
	var running uint64
	for _, member := range candidates[:tierSize] {
		if member.weight == 0 || member.weight > maxKeyRoutingWeights {
			continue
		}
		running += uint64(member.weight)
		if draw < running {
			return member
		}
	}
	return chosen
}

func selectModelKeyRoute(c *gin.Context, group, modelName string, filters []dto.ChannelFilter, selection *channel429Selection) *model.Channel {
	if selection.probe && selection.probeChannelID == 0 {
		return nil
	}
	state := RequestPolicy(c)
	state.KeyRouteEntryID = 0
	if _, pinned, _ := GetChannelConstraints(c).ResolvedPin(); pinned {
		return nil
	}
	affinityBound := state.CurrentChannelID > 0 || c.GetInt("channel_id") > 0
	if affinityBound && (state.SessionMode == "strict" || ShouldSkipRetryAfterChannelAffinityFailure(c)) {
		return nil
	}
	excluded := state.KeyRouteChannelExclusions()
	userID := c.GetInt("id")
	// Saved allocations come first, then Keys that started serving the model
	// after the order was saved (the console's appended New Keys), then the
	// ordinary priority fallback below.
	routeRefs := model.ModelKeyRouteFor(group, modelName)
	if len(routeRefs) > 0 {
		routeRefs = append(routeRefs, model.ModelKeyRouteRemainderFor(group, modelName)...)
	}
	candidates := make([]keyRouteCandidate, 0, len(routeRefs))
	for order, ref := range routeRefs {
		if selection.probe && ref.ChannelID != selection.probeChannelID {
			continue
		}
		if ref.EntryID <= 0 || slices.Contains(state.TriedKeyEntryIDs, ref.EntryID) || slices.Contains(excluded, ref.ChannelID) {
			continue
		}
		channel, err := model.CacheGetChannel(ref.ChannelID)
		if err != nil || channel == nil || channel.Status != common.ChannelStatusEnabled || !model.IsChannelEnabledForGroupModel(group, modelName, channel.Id) {
			continue
		}
		if ok, _ := model.ChannelSatisfiesFilters(channel, modelName, filters, userID); !ok {
			continue
		}
		index := slices.Index(channel.KeyEntryIDs, ref.EntryID)
		if index < 0 || index >= len(channel.GetKeys()) || !channel.KeyServesModel(index, modelName) {
			continue
		}
		if status, found := channel.ChannelInfo.MultiKeyStatusList[index]; found && status != common.ChannelStatusEnabled {
			continue
		}
		if owner := channel.ChannelInfo.MultiKeyUsers[index]; owner != 0 && owner != userID {
			continue
		}
		if userID > 0 && channel.ChannelInfo.MultiKeyUsers[index] == 0 {
			// Query bound-Key eligibility for the requested identity, including
			// routing modifiers, without changing the cached channel catalog.
			boundCandidate := *channel
			boundCandidate.Models = modelName
			if len(boundCandidate.UserBoundModels(userID)) > 0 {
				continue
			}
		}
		if model.ChannelBudgetsEnabled() {
			ctx := context.Background()
			if c.Request != nil {
				ctx = c.Request.Context()
			}
			allowed, err := model.ChannelBudgetAllows(ctx, channel.Id, []int64{ref.EntryID})
			if err != nil || !allowed[ref.EntryID] {
				continue
			}
		}
		if len(channel.ChannelInfo.ModelUnavailable) > 0 {
			// Reuse the model's mapped-credential availability rule, restricted
			// to this allocation, without changing the cached channel's maps.
			candidate := *channel
			candidate.ChannelInfo.IsMultiKey = true
			candidate.ChannelInfo.MultiKeyStatusList = make(map[int]int, len(channel.KeyEntryIDs))
			for i := range channel.KeyEntryIDs {
				if i != index {
					candidate.ChannelInfo.MultiKeyStatusList[i] = common.ChannelStatusManuallyDisabled
				}
			}
			if candidate.ModelUnavailableForServingKeys(modelName, userID) {
				continue
			}
		}
		if !selection.accepts(channel) {
			continue
		}
		priority, weight := modelKeyRouteEffective(channel, ref, ref.EntryID)
		candidates = append(candidates, keyRouteCandidate{ref: ref, channel: channel, priority: priority, weight: weight, order: order})
	}
	if len(candidates) == 0 {
		return nil
	}
	chosen := pickKeyRouteCandidate(candidates)
	state.KeyRouteEntryID = chosen.ref.EntryID
	state.RoutedGroup = group
	state.AddEvent(PolicyEvent{ChannelID: chosen.channel.Id, Group: group, Decision: PolicyDecision{Action: "select", Reason: "model_key_route", Source: "routing"}})
	return chosen.channel
}

// maxKeyRoutingWeights is the largest weight the API accepts; an out-of-range
// stored value is ignored by the draw instead of overflowing its sum.
const maxKeyRoutingWeights = uint(model.MaxKeyRoutingWeight)

// keyRouteDraw is the single random boundary for model-route tier and Key
// draws; tests replace it to exercise exact boundaries without probability
// thresholds.
var keyRouteDraw = rand.Uint64N

// fixedChannelKeyRouteAllocation returns the eligible allocation of a fixed
// channel (pin, strict session binding or user-bound channel) that its saved
// model route ranks first, resolved with the same effective Priority and
// Key-weight tier draw as selectModelKeyRoute. It never changes the pin or
// marks the affinity used. The saved plan's appended New allocations follow
// the saved items; without a saved plan the channel's own mode stays in charge.
func fixedChannelKeyRouteAllocation(c *gin.Context, channel *model.Channel, group, modelName string) (model.KeyRouteRef, bool) {
	if channel == nil {
		return model.KeyRouteRef{}, false
	}
	state := RequestPolicy(c)
	userID := c.GetInt("id")
	excluded := state.KeyRouteChannelExclusions()
	saved := model.ModelKeyRouteFor(group, modelName)
	if len(saved) == 0 {
		return model.KeyRouteRef{}, false
	}
	routeRefs := append(slices.Clone(saved), model.ModelKeyRouteRemainderFor(group, modelName)...)
	candidates := make([]keyRouteCandidate, 0, len(routeRefs))
	boundCandidates := make([]keyRouteCandidate, 0, len(routeRefs))
	for order, ref := range routeRefs {
		if ref.ChannelID != channel.Id || ref.EntryID <= 0 || slices.Contains(state.TriedKeyEntryIDs, ref.EntryID) || slices.Contains(excluded, ref.ChannelID) {
			continue
		}
		index := slices.Index(channel.KeyEntryIDs, ref.EntryID)
		if index < 0 || index >= len(channel.GetKeys()) || !channel.KeyServesModel(index, modelName) {
			continue
		}
		if status, exists := channel.ChannelInfo.MultiKeyStatusList[index]; exists && status != common.ChannelStatusEnabled {
			continue
		}
		if owner := channel.ChannelInfo.MultiKeyUsers[index]; owner != 0 && owner != userID {
			continue
		}
		priority, weight := modelKeyRouteEffective(channel, ref, ref.EntryID)
		candidate := keyRouteCandidate{ref: ref, channel: channel, priority: priority, weight: weight, order: order}
		candidates = append(candidates, candidate)
		if owner := channel.ChannelInfo.MultiKeyUsers[index]; userID > 0 && owner == userID {
			boundCandidates = append(boundCandidates, candidate)
		}
	}
	if len(boundCandidates) > 0 {
		// A Key bound to the requesting user is exclusive to that user, so a
		// channel with such a Key only draws from its bound allocations.
		candidates = boundCandidates
	}
	if len(candidates) == 0 {
		return model.KeyRouteRef{}, false
	}
	return pickKeyRouteCandidate(candidates).ref, true
}

// modelKeyRouteEffective resolves a Key's within-channel priority and weight:
// the saved scope override wins, then the Key's own default, then priority 0
// and weight 1.
func modelKeyRouteEffective(channel *model.Channel, ref model.KeyRouteRef, entryID int64) (int64, uint) {
	priority, weight := int64(0), uint(1)
	if ref.Priority != nil {
		priority = *ref.Priority
	}
	if ref.Weight != nil {
		weight = *ref.Weight
	}
	if channel == nil {
		return priority, weight
	}
	if entryPriority := channel.KeyEntryPriorities[entryID]; entryPriority != nil && ref.Priority == nil {
		priority = *entryPriority
	}
	if entryWeight := channel.KeyEntryWeights[entryID]; entryWeight != nil && ref.Weight == nil {
		weight = *entryWeight
	}
	return priority, weight
}

// ResolvedRoutedGroup returns the concrete group the selected channel was
// routed from. RoutedGroup is set by pin, strict binding, auto traversal or a
// saved Key route, so waiting, budget admission and fixed-channel Key order
// use the real group instead of the literal auto token group.
func ResolvedRoutedGroup(c *gin.Context) string {
	state := RequestPolicy(c)
	if state.RoutedGroup != "" {
		return state.RoutedGroup
	}
	return common.GetContextKeyString(c, constant.ContextKeyAutoGroup)
}

// ApplyRoutedGroup keeps relay pricing, waiting and budget admission on the
// concrete group the channel was selected from; a literal "auto" token group
// is replaced by state.RoutedGroup and mirrored into auto_group.
func ApplyRoutedGroup(c *gin.Context, info *relaycommon.RelayInfo) {
	if info == nil || c == nil || info.TokenGroup != "auto" {
		return
	}
	if group := ResolvedRoutedGroup(c); group != "" {
		info.UsingGroup = group
		common.SetContextKey(c, constant.ContextKeyAutoGroup, group)
	}
}

// affinityChannelGroup resolves the routing group the bound channel was
// selected from: the request's group, or the first auto group that still
// serves the model on that channel.
func affinityChannelGroup(c *gin.Context, channel *model.Channel, usingGroup, modelName string) (string, bool) {
	if channel == nil {
		return "", false
	}
	if usingGroup != "auto" {
		if !model.IsChannelEnabledForGroupModel(usingGroup, modelName, channel.Id) {
			return "", false
		}
		return usingGroup, true
	}
	for _, group := range GetRequestAutoGroups(c, common.GetContextKeyString(c, constant.ContextKeyUserGroup)) {
		if model.IsChannelEnabledForGroupModel(group, modelName, channel.Id) {
			return group, true
		}
	}
	return "", false
}

// hasModelKeyRoute reports whether the model/group carries a saved or appended
// Key route. Without one the channel's own policy decides the Key unless a
// session binding supplies it.
func hasModelKeyRoute(group, modelName string) bool {
	return len(model.ModelKeyRouteFor(group, modelName)) > 0
}

// preferredKeyEntryByAffinity resolves the Key bound to the session's
// preferred channel when that exact allocation is still eligible for this
// attempt. It never mutates the channel or polling state.
func preferredKeyEntryByAffinity(c *gin.Context, channel *model.Channel, modelName string) (int64, bool) {
	if c == nil || channel == nil {
		return 0, false
	}
	entryID, found := GetPreferredKeyEntryByAffinity(c)
	if !found {
		return 0, false
	}
	state := RequestPolicy(c)
	if slices.Contains(state.TriedKeyEntryIDs, entryID) {
		return 0, false
	}
	index := slices.Index(channel.KeyEntryIDs, entryID)
	if index < 0 || index >= len(channel.GetKeys()) || !channel.KeyServesModel(index, modelName) {
		return 0, false
	}
	if status, exists := channel.ChannelInfo.MultiKeyStatusList[index]; exists && status != common.ChannelStatusEnabled {
		return 0, false
	}
	if owner := channel.ChannelInfo.MultiKeyUsers[index]; owner != 0 && owner != c.GetInt("id") {
		return 0, false
	}
	if model.ChannelBudgetsEnabled() {
		ctx := context.Background()
		if c.Request != nil {
			ctx = c.Request.Context()
		}
		allowed, err := model.ChannelBudgetAllows(ctx, channel.Id, []int64{entryID})
		if err != nil || !allowed[entryID] {
			return 0, false
		}
	}
	return entryID, true
}

// affinityKeyStaysOnTopTier reports whether the session's bound allocation is
// still inside the highest effective Priority tier of the saved Key route. A
// Key that an administrator demoted (or that became ineligible) must yield to
// the current top tier instead of pinning the session to an older plan.
func affinityKeyStaysOnTopTier(c *gin.Context, channel *model.Channel, entryID int64, group, modelName string) bool {
	if channel == nil || entryID <= 0 {
		return false
	}
	routeRefs := model.ModelKeyRouteFor(group, modelName)
	if len(routeRefs) == 0 {
		return false
	}
	routeRefs = append(routeRefs, model.ModelKeyRouteRemainderFor(group, modelName)...)
	boundPriority, boundFound := int64(0), false
	var topPriority int64
	tierFound := false
	for _, ref := range routeRefs {
		if ref.EntryID <= 0 || ref.ChannelID != channel.Id {
			continue
		}
		priority, _ := modelKeyRouteEffective(channel, ref, ref.EntryID)
		if ref.EntryID == entryID {
			boundPriority, boundFound = priority, true
		}
		if !tierFound || priority > topPriority {
			topPriority, tierFound = priority, true
		}
	}
	return boundFound && tierFound && boundPriority == topPriority
}

func selectRetryChannel(c *gin.Context, group, modelName string, retry int, filters []dto.ChannelFilter, selection *channel429Selection) (*model.Channel, error) {
	state := RequestPolicy(c)
	if excluded := state.ChannelSelectionExclusions(); len(excluded) > 0 {
		channel, err := model.GetUntriedSatisfiedChannel(group, modelName, excluded, filters, selection.policy()...)
		if err != nil {
			return nil, err
		}
		if channel != nil {
			state.AddEvent(PolicyEvent{ChannelID: channel.Id, Group: group, Decision: PolicyDecision{Action: "select", Reason: "avoid_failed_channels", Source: "routing"}})
			return channel, nil
		}
		return nil, nil
	}
	if selection.probe {
		retry = 0
	}
	return model.GetRandomSatisfiedChannel(group, modelName, retry, filters, selection.policy()...)
}

func pinnedTaskPluginIdentities(c *gin.Context, expected string) ([]int, []string) {
	if c == nil || expected == "" {
		return nil, nil
	}
	// A shared host endpoint and a native route several plugins declare both
	// admit a channel of any candidate.
	var generation *jsplugin.RoutingGeneration
	var candidates []*jsplugin.LoadedPlugin
	if value, exists := c.Get(jsplugin.ContextKeyPinnedEndpoint); exists {
		if pinned, ok := value.(jsplugin.PinnedEndpoint); ok && len(pinned.Candidates) > 1 {
			generation = pinned.Generation
			for _, candidate := range pinned.Candidates {
				candidates = append(candidates, candidate.Plugin)
			}
		}
	} else if value, exists := c.Get(jsplugin.ContextKeyPinnedRoute); exists {
		if pinned, ok := value.(jsplugin.PinnedRoute); ok && len(pinned.Candidates) > 1 {
			generation = pinned.Generation
			for _, candidate := range pinned.Candidates {
				candidates = append(candidates, candidate.Plugin)
			}
		}
	}
	if generation != nil {
		expectedFound := false
		channelTypes := make([]int, 0, len(candidates))
		pluginKeys := make([]string, 0, len(candidates))
		seen := make(map[int]struct{}, len(candidates))
		for _, candidate := range candidates {
			if candidate == nil {
				continue
			}
			if candidate.Meta.Key == expected {
				expectedFound = true
			}
			pluginKeys = append(pluginKeys, candidate.Meta.Key)
			for _, channelType := range candidate.Meta.ChannelTypes {
				if _, duplicate := seen[channelType]; duplicate {
					continue
				}
				seen[channelType] = struct{}{}
				channelTypes = append(channelTypes, channelType)
			}
		}
		if expectedFound {
			return channelTypes, pluginKeys
		}
	}
	value, exists := c.Get(jsplugin.ContextKeyPinnedPlugin)
	pinned, ok := value.(jsplugin.PinnedPlugin)
	if !exists || !ok || pinned.Generation == nil || pinned.Plugin == nil || pinned.Plugin.Meta.Key != expected {
		return nil, nil
	}
	channelTypes := make([]int, 0, len(pinned.Plugin.Meta.ChannelTypes))
	for _, channelType := range pinned.Plugin.Meta.ChannelTypes {
		if channelType == 0 || channelType == constant.ChannelTypeTaskPlugin {
			continue
		}
		channelTypes = append(channelTypes, channelType)
	}
	return channelTypes, []string{expected}
}

// ChannelSelectError explains why SelectChannelForRequest found no channel.
// Callers render it for their transport: the HTTP distributor localizes
// MessageID with its own helpers and the Responses WebSocket relay wraps it in
// a NewAPIError. Message is set instead of MessageID when the text is a fixed
// error code that clients match on.
type ChannelSelectError struct {
	StatusCode int
	Code       types.ErrorCode
	MessageID  string
	Params     map[string]any
	Message    string
	// FilterKind and Channel identify a candidate rejected by request filters.
	FilterKind dto.ChannelFilterKind
	Channel    *model.Channel
	// NoAvailableChannel marks the "no channel for this group and model"
	// outcome so the distributor can name the claiming task plugin.
	NoAvailableChannel bool
}

// SelectChannelForRequest resolves the channel for one attempt with the rules
// shared by the HTTP distributor and the Responses WebSocket relay: a pinned
// channel wins, then user-bound Keys (first attempt only). A saved Key order
// precedes preferred session affinity, but strict sessions keep their binding.
// Retries use the saved order or a random eligible channel; every candidate must
// satisfy the request's channel filters. The group the channel was chosen from
// is returned for auto-group callers. The caller still applies
// SetupContextForSelectedChannel.
func SelectChannelForRequest(c *gin.Context, modelName string, retry *RetryParam) (*model.Channel, string, *ChannelSelectError) {
	selection := newChannel429Selection(c)
	state := RequestPolicy(c)
	state.KeyRouteEntryID = 0
	common.SetContextKey(c, constant.ContextKeyOriginalModel, modelName)
	prepareResponsesAffinity(c, modelName, retry.TokenGroup)
	constraints := GetChannelConstraints(c)
	if pin, found, overridden := constraints.ResolvedPin(); found {
		for _, lost := range overridden {
			logger.LogWarn(c, common.LogText(
				"channel pin overridden: winning_source=%s winning_channel_id=%d overridden_source=%s overridden_channel_id=%d",
				pin.Source, pin.ChannelId, lost.Source, lost.ChannelId,
			))
		}
		channel, err := model.CacheGetChannel(pin.ChannelId)
		if err != nil {
			return nil, "", pinnedChannelUnavailable(pin, http.StatusBadRequest, i18n.MsgDistributorInvalidChannelId)
		}
		if channel.Status != common.ChannelStatusEnabled {
			return nil, "", pinnedChannelUnavailable(pin, http.StatusForbidden, i18n.MsgDistributorChannelDisabled)
		}
		if ok, kind := model.ChannelSatisfiesFilters(channel, modelName, constraints.Filters, c.GetInt("id")); !ok {
			return nil, "", &ChannelSelectError{
				StatusCode: http.StatusBadRequest, Code: types.ErrorCode(kind), MessageID: i18n.MsgDistributorNoAvailableChannel,
				Params:     map[string]any{"Group": common.GetContextKeyString(c, constant.ContextKeyUsingGroup), "Model": modelName},
				FilterKind: kind, Channel: channel,
			}
		}
		selection.event(channel, "channel_429_cooldown_pinned")
		// A pinned channel still belongs to one concrete group when the token
		// asks for auto. Record the group it actually resolves to so waiting,
		// budget admission and the fixed-channel Key order do not receive the
		// literal auto token group.
		selectGroup := ""
		if usingGroup := retry.TokenGroup; usingGroup == "auto" {
			userGroup := common.GetContextKeyString(c, constant.ContextKeyUserGroup)
			for _, g := range GetRequestAutoGroups(c, userGroup) {
				if model.IsChannelEnabledForGroupModel(g, modelName, channel.Id) {
					selectGroup = g
					common.SetContextKey(c, constant.ContextKeyAutoGroup, g)
					break
				}
			}
		} else {
			selectGroup = usingGroup
		}
		state.RoutedGroup = selectGroup
		if ref, ok := fixedChannelKeyRouteAllocation(c, channel, selectGroup, modelName); ok {
			state.KeyRouteEntryID = ref.EntryID
			state.AddEvent(PolicyEvent{ChannelID: channel.Id, Group: selectGroup, Decision: PolicyDecision{Action: "select", Reason: "model_key_route", Source: "routing"}})
		}
		return channel, selectGroup, nil
	}
	// A re-selection may keep the previously selected group in the context.
	// Clear it first so an early return only reports the group it re-resolves.
	state.RoutedGroup = ""

	usingGroup := retry.TokenGroup
	var channel *model.Channel
	var selectGroup string
	preferredChannelID, affinityFound := 0, false
	if affinity := responsesAffinity(c); affinity != nil && affinity.encrypted && !affinity.dropped && !affinity.unavailable && affinity.producer != nil {
		if producer, producerGroup := PreferredResponsesEncryptedProducer(c, modelName, usingGroup); producer != nil {
			MarkChannelAffinityUsed(c, producerGroup, producer.Id)
			RequestPolicy(c).RoutedGroup = producerGroup
			return producer, producerGroup, nil
		}
	}
	if retry.GetRetry() == 0 && len(state.FailedChannelIDs) == 0 && len(state.SaturatedChannelIDs) == 0 && len(state.CapacityRejectedChannelIDs) == 0 && len(state.BudgetRejectedChannelIDs) == 0 {
		// A key bound to the requesting user routes the first attempt to the
		// channel carrying it, before session affinity. Retries keep the
		// ordinary group routing so a failing bound channel can fail over.
		if ResponsesEncryptedProducerUnavailable(c) && common.RetryTimes <= 0 {
			return nil, "", &ChannelSelectError{StatusCode: http.StatusServiceUnavailable, Message: "encrypted_responses_producer_unavailable"}
		}
		if bound := model.GetUserBoundChannel(c.GetInt("id"), modelName, constraints.Filters...); bound != nil && !slices.Contains(state.EncryptedContextChannelIDs, bound.Id) {
			if ok, _ := model.ChannelSatisfiesFilters(bound, modelName, constraints.Filters, c.GetInt("id")); ok {
				c.Set(ginKeyUserBoundChannel, true)
				selection.event(bound, "channel_429_cooldown_pinned")
				boundGroup := usingGroup
				if boundGroup == "auto" {
					boundGroup = ""
					for _, g := range GetRequestAutoGroups(c, common.GetContextKeyString(c, constant.ContextKeyUserGroup)) {
						if model.IsChannelEnabledForGroupModel(g, modelName, bound.Id) {
							boundGroup = g
							common.SetContextKey(c, constant.ContextKeyAutoGroup, g)
							break
						}
					}
				}
				state.RoutedGroup = boundGroup
				// The bound channel may sit outside the token's group, but the group
				// it actually routed from still owns its pricing, waiting and saved
				// Key route. Its first attempt also starts on the saved model route's
				// first eligible allocation when the channel has one.
				if ref, ok := fixedChannelKeyRouteAllocation(c, bound, boundGroup, modelName); ok {
					state.KeyRouteEntryID = ref.EntryID
					state.AddEvent(PolicyEvent{ChannelID: bound.Id, Group: boundGroup, Decision: PolicyDecision{Action: "select", Reason: "model_key_route", Source: "routing"}})
				}
				// A fixed-channel selection still resolves the group its saved Key
				// route is declared in, so report that group back to the caller.
				return bound, boundGroup, nil
			}
		}
		if ResponsesEncryptedProducerUnavailable(c) {
			// Only the authorized plaintext recovery may leave a known producer.
			// Neither a channel-only cache nor a zero retry budget revives it.
			state.SessionMode = "prefer"
			c.Set(ginKeyChannelAffinitySkipRetry, false)
		} else {
			preferredChannelID, affinityFound = GetPreferredChannelByAffinity(c, modelName, usingGroup)
		}
		// A preferred session keeps the exact (channel, Key) it already bound
		// while that allocation still holds the highest effective Priority tier
		// of the saved Key route. Ten windows that were drawn onto ten Keys then
		// keep their own Key, and only a real demotion, an unavailable Key or a
		// 429 cooldown hands the session back to the route below.
		keepBoundKey := false
		if affinityFound && state.SessionMode != "strict" {
			if preferred, err := model.CacheGetChannel(preferredChannelID); err == nil && preferred != nil &&
				preferred.Status == common.ChannelStatusEnabled && selection.unavailableUntil(preferred) == 0 {
				if boundGroup, ok := affinityChannelGroup(c, preferred, usingGroup, modelName); ok {
					if boundEntryID, ok := preferredKeyEntryByAffinity(c, preferred, modelName); ok &&
						affinityKeyStaysOnTopTier(c, preferred, boundEntryID, boundGroup, modelName) {
						keepBoundKey = true
					}
				}
			}
		}
		// Lookup resolves the effective session mode and recording metadata;
		// it does not select the affinity channel. Strict sessions must retain
		// their binding, while a preferred binding yields to a saved Key order
		// that no longer holds it in its top Priority tier.
		if affinityFound && state.SessionMode != "strict" && !keepBoundKey {
			channel, selectGroup, _ = selectSatisfiedChannel(retry, true, selection)
			if channel != nil {
				state.AddEvent(PolicyEvent{
					ChannelID: channel.Id, Group: selectGroup, SkippedAffinityChannelID: preferredChannelID,
					Decision: PolicyDecision{Action: "skip_affinity", Reason: "model_key_route", Source: "routing"},
				})
			}
		}
		if channel == nil && affinityFound {
			affinityUsable := false
			preferred, err := model.CacheGetChannel(preferredChannelID)
			affinitySatisfied := false
			if err == nil && preferred != nil && preferred.Status == common.ChannelStatusEnabled {
				affinitySatisfied, _ = model.ChannelSatisfiesFilters(preferred, modelName, constraints.Filters, c.GetInt("id"))
			}
			affinityEligible := affinitySatisfied
			if affinityEligible && usingGroup == "auto" {
				userGroup := common.GetContextKeyString(c, constant.ContextKeyUserGroup)
				affinityEligible = slices.ContainsFunc(GetRequestAutoGroups(c, userGroup), func(group string) bool {
					return model.IsChannelEnabledForGroupModel(group, modelName, preferred.Id)
				})
			} else if affinityEligible {
				affinityEligible = model.IsChannelEnabledForGroupModel(usingGroup, modelName, preferred.Id)
			}
			coolingPreferred := false
			if affinityEligible && selection.unavailableUntil(preferred) > 0 {
				if state.SessionMode == "strict" || ShouldSkipRetryAfterChannelAffinityFailure(c) {
					selection.event(preferred, "channel_429_cooldown_pinned")
				} else {
					coolingPreferred = true
					selection.accepts(preferred)
				}
			}
			if affinitySatisfied && !coolingPreferred {
				if usingGroup == "auto" {
					userGroup := common.GetContextKeyString(c, constant.ContextKeyUserGroup)
					for _, g := range GetRequestAutoGroups(c, userGroup) {
						if model.IsChannelEnabledForGroupModel(g, modelName, preferred.Id) {
							selectGroup = g
							common.SetContextKey(c, constant.ContextKeyAutoGroup, g)
							channel = preferred
							state.RoutedGroup = g
							affinityUsable = true
							MarkChannelAffinityUsed(c, g, preferred.Id)
							break
						}
					}
				} else if model.IsChannelEnabledForGroupModel(usingGroup, modelName, preferred.Id) {
					channel = preferred
					selectGroup = usingGroup
					state.RoutedGroup = usingGroup
					affinityUsable = true
					MarkChannelAffinityUsed(c, usingGroup, preferred.Id)
				}
			}
			if !affinityUsable && !coolingPreferred {
				markResponsesEncryptedProducerUnavailable(c, preferredChannelID)
			}
			if !affinityUsable && !coolingPreferred && !ShouldKeepChannelAffinityOnChannelDisabled() {
				ClearCurrentChannelAffinityCache(c)
			}
			if !affinityUsable && ResponsesEncryptedProducerUnavailable(c) {
				state.SessionMode = "prefer"
				c.Set(ginKeyChannelAffinitySkipRetry, false)
			}
			if !affinityUsable && RequestPolicy(c).SessionMode == "strict" && !ResponsesEncryptedProducerUnavailable(c) {
				return nil, "", &ChannelSelectError{StatusCode: http.StatusServiceUnavailable, Message: "strict_session_binding_unavailable"}
			}
		}
	}
	if channel != nil && affinityFound && channel.Id == preferredChannelID && state.SessionMode != "strict" {
		// A preferred session that kept its turn keeps the same Key, so a
		// multi-Key channel without a saved route also stops redrawing Keys
		// between turns. A route that still holds the Key in its top tier
		// reaches this point too; a demoted Key does not.
		boundGroup := selectGroup
		if boundGroup == "" || boundGroup == "auto" {
			boundGroup = usingGroup
		}
		if boundEntryID, ok := preferredKeyEntryByAffinity(c, channel, modelName); ok {
			if !hasModelKeyRoute(boundGroup, modelName) || affinityKeyStaysOnTopTier(c, channel, boundEntryID, boundGroup, modelName) {
				state.KeyRouteEntryID = boundEntryID
				state.AddEvent(PolicyEvent{ChannelID: channel.Id, Group: boundGroup, Decision: PolicyDecision{Action: "select", Reason: "session_key_affinity", Source: "routing"}})
			}
		}
	}
	if channel != nil && state.SessionMode == "strict" {
		// A strict session keeps its bound channel and its bound Key while the
		// Key still serves the request; only then does the channel's saved
		// model route choose the first eligible allocation inside it.
		fixedGroup := selectGroup
		if fixedGroup == "" || fixedGroup == "auto" {
			fixedGroup = usingGroup
		}
		boundKeyUsed := false
		if boundEntryID, ok := preferredKeyEntryByAffinity(c, channel, modelName); ok {
			state.KeyRouteEntryID = boundEntryID
			boundKeyUsed = true
			state.AddEvent(PolicyEvent{ChannelID: channel.Id, Group: fixedGroup, Decision: PolicyDecision{Action: "select", Reason: "session_key_affinity", Source: "routing"}})
		}
		if !boundKeyUsed {
			if ref, ok := fixedChannelKeyRouteAllocation(c, channel, fixedGroup, modelName); ok {
				state.KeyRouteEntryID = ref.EntryID
				state.AddEvent(PolicyEvent{ChannelID: channel.Id, Group: fixedGroup, Decision: PolicyDecision{Action: "select", Reason: "model_key_route", Source: "routing"}})
			}
		}
	}

	if channel == nil {
		var err error
		channel, selectGroup, err = selectChannelWith429Policy(retry, selection)
		if err != nil {
			showGroup := usingGroup
			if usingGroup == "auto" {
				showGroup = fmt.Sprintf("auto(%s)", selectGroup)
			}
			return nil, selectGroup, &ChannelSelectError{
				StatusCode: http.StatusServiceUnavailable, Code: types.ErrorCodeModelNotFound, MessageID: i18n.MsgDistributorGetChannelFailed,
				Params: map[string]any{"Group": showGroup, "Model": modelName, "Error": err.Error()},
			}
		}
		if channel == nil {
			var configured bool
			groups := []string{usingGroup}
			if usingGroup == "auto" {
				groups = GetRequestAutoGroups(c, common.GetContextKeyString(c, constant.ContextKeyUserGroup))
			}
			configured, err = model.IsModelConfiguredForGroups(groups, modelName)
			if err != nil {
				// The lookup cannot prove the model is unconfigured, so keep the
				// pre-existing no-available-channel refusal instead of reporting
				// a model-not-found for an unavailable database.
				return nil, selectGroup, &ChannelSelectError{
					StatusCode: http.StatusServiceUnavailable, Code: types.ErrorCodeModelNotFound, MessageID: i18n.MsgDistributorNoAvailableChannel,
					Params: map[string]any{"Group": usingGroup, "Model": modelName}, NoAvailableChannel: true,
				}
			}
			status, messageID := http.StatusNotFound, i18n.MsgDistributorModelNotFound
			if configured {
				status, messageID = http.StatusServiceUnavailable, i18n.MsgDistributorNoAvailableChannel
			}
			return nil, selectGroup, &ChannelSelectError{
				StatusCode: status, Code: types.ErrorCodeModelNotFound, MessageID: messageID,
				Params: map[string]any{"Group": usingGroup, "Model": modelName}, NoAvailableChannel: true,
			}
		}
	}
	if ok, kind := model.ChannelSatisfiesFilters(channel, modelName, constraints.Filters, c.GetInt("id")); !ok {
		return nil, selectGroup, &ChannelSelectError{
			StatusCode: http.StatusServiceUnavailable, Code: types.ErrorCodeModelNotFound, MessageID: i18n.MsgDistributorNoAvailableChannel,
			Params:     map[string]any{"Group": common.GetContextKeyString(c, constant.ContextKeyUsingGroup), "Model": modelName},
			FilterKind: kind, Channel: channel, NoAvailableChannel: true,
		}
	}
	if selectGroup != "" {
		state.RoutedGroup = selectGroup
	}
	return channel, selectGroup, nil
}

// Origin-task pins report a fixed code so task polling can tell a retired
// channel from a malformed request.
func pinnedChannelUnavailable(pin dto.ChannelPin, statusCode int, messageID string) *ChannelSelectError {
	if pin.Source == dto.PinSourceOriginTask {
		return &ChannelSelectError{StatusCode: http.StatusBadRequest, Code: "origin_task_channel_disabled", Message: "origin_task_channel_disabled"}
	}
	return &ChannelSelectError{StatusCode: statusCode, MessageID: messageID}
}

// ginKeyUserBoundChannel marks the request as routed by a key bound to the
// requesting user. Such a channel is exclusive to that user, so it must not be
// written into session affinity that another user could hit.
const ginKeyUserBoundChannel = "user_bound_channel"

// UserBoundChannelRouted reports whether the current attempt was routed to a
// channel through a key bound to the requesting user.
func UserBoundChannelRouted(c *gin.Context) bool {
	if c == nil {
		return false
	}
	return c.GetBool(ginKeyUserBoundChannel)
}

// AppendUsedChannel records an attempted channel in the request's channel
// trail, which the retry log and the consume log's admin_info both read.
func AppendUsedChannel(c *gin.Context, channelID int) {
	c.Set("use_channel", append(c.GetStringSlice("use_channel"), fmt.Sprintf("%d", channelID)))
}
