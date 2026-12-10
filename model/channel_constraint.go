package model

import (
	"slices"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
)

var filterEvalOrder = []dto.ChannelFilterKind{
	dto.FilterModelIdentity,
	dto.FilterRequestPath,
	dto.FilterTaskPluginEndpoint,
	dto.FilterTaskPluginIdentity,
	dto.FilterResponsesWebSocket,
	dto.FilterGoalTurn,
}

// ChannelSelectionPolicy narrows already eligible candidates before priority and
// weight selection. It must not perform I/O: cached callers hold the routing lock.
type ChannelSelectionPolicy func([]*Channel) []*Channel

// GetUntriedSatisfiedChannel applies the ordinary request filters before
// excluding failed channels. Retry priority is the highest remaining tier,
// so peers are exhausted before a lower priority is considered.
func GetUntriedSatisfiedChannel(group, modelName string, failed []int, filters []dto.ChannelFilter, policies ...ChannelSelectionPolicy) (*Channel, error) {
	var candidates []*Channel
	routedModel := modelName
	var overrides map[int]int64
	if common.MemoryCacheEnabled {
		channelSyncLock.RLock()
		defer channelSyncLock.RUnlock()
		ids, _ := filterCandidateIDs(group2model2channels[group][routedModel], modelName, filters)
		if len(ids) == 0 {
			routedModel = ratio_setting.RoutingMatchModelName(modelName)
			ids, _ = filterCandidateIDs(group2model2channels[group][routedModel], modelName, filters)
		}
		for _, id := range ids {
			if !slices.Contains(failed, id) && channelsIDM[id] != nil {
				candidates = append(candidates, channelsIDM[id])
			}
		}
	} else {
		// The database path uses exactly the same eligibility predicate as
		// GetChannel, including path, plugin identity and WebSocket filters.
		var overrideErr error
		for _, name := range []string{modelName, ratio_setting.RoutingMatchModelName(modelName)} {
			routedModel = name
			var abilities []Ability
			if err := DB.Where(commonGroupCol+" = ? and model = ? and enabled = ?", group, name, true).Find(&abilities).Error; err != nil {
				return nil, err
			}
			ids := make([]int, 0, len(abilities))
			for _, ability := range abilities {
				ids = append(ids, ability.ChannelId)
			}
			var channels []*Channel
			if len(ids) > 0 {
				if err := DB.Where("id IN ?", ids).Find(&channels).Error; err != nil {
					return nil, err
				}
			}
			eligible := false
			for _, channel := range channels {
				if ok, _ := ChannelSatisfiesFilters(channel, modelName, filters, 0); ok && channel.Status == common.ChannelStatusEnabled {
					eligible = true
					if !slices.Contains(failed, channel.Id) {
						candidates = append(candidates, channel)
					}
				}
			}
			if eligible || ratio_setting.RoutingMatchModelName(modelName) == modelName {
				break
			}
		}
		overrides, overrideErr = loadModelChannelPriorityOverrides(routedModel, group)
		if overrideErr != nil {
			common.SysLog(common.LogText("failed to load model channel priorities for routing: %s", overrideErr.Error()))
			overrides = nil
		}
	}
	for _, policy := range policies {
		candidates = policy(candidates)
	}
	if len(candidates) == 0 {
		return nil, nil
	}

	priorityOf := func(channel *Channel) int64 {
		if common.MemoryCacheEnabled {
			return effectiveChannelPriorityLocked(group, routedModel, channel)
		}
		if priority, ok := overrides[channel.Id]; ok {
			return priority
		}
		return channel.GetPriority()
	}
	priority := priorityOf(candidates[0])
	for _, channel := range candidates {
		priority = max(priority, priorityOf(channel))
	}
	targets := make([]*Channel, 0, len(candidates))
	weight := 0
	for _, channel := range candidates {
		if priorityOf(channel) == priority {
			targets = append(targets, channel)
			weight += channel.GetWeight()
		}
	}
	return chooseWeightedChannel(targets, weight)
}

// ChannelSatisfiesFilters reports whether ch passes every filter.
// On false, it returns the first violated filter in filterEvalOrder for error
// attribution. A channel recorded as unable to serve the model upstream for
// every serving credential does not satisfy the request either: pinned,
// affinity and queued candidates all re-check it here.
func ChannelSatisfiesFilters(ch *Channel, modelName string, filters []dto.ChannelFilter, userIDs ...int) (bool, dto.ChannelFilterKind) {
	if ch == nil {
		return false, ""
	}
	if !ch.HasAvailableAllocationBudget(userIDs...) {
		return false, ""
	}
	if ch.ModelUnavailableForServingKeys(modelName, userIDs...) {
		return false, ""
	}
	for _, kind := range filterEvalOrder {
		for _, filter := range filters {
			if filter.Kind != kind {
				continue
			}
			if !channelMatchesFilter(ch, modelName, filter) {
				return false, kind
			}
		}
	}
	return true, ""
}

// filterCandidateIDs applies filters to a cached candidate id list.
// Caller must hold channelSyncLock (read lock). The input slice is never mutated.
// A missing id in channelsIDM is kept for request_path (downstream consistency
// error) and dropped for the other filters.
func filterCandidateIDs(ids []int, modelName string, filters []dto.ChannelFilter) (kept []int, emptiedBy dto.ChannelFilterKind) {
	if len(ids) == 0 {
		return ids, ""
	}
	kept = ids
	for _, kind := range filterEvalOrder {
		kindFilters := filtersByKind(filters, kind)
		if len(kindFilters) == 0 {
			continue
		}
		next := make([]int, 0, len(kept))
		for _, id := range kept {
			channel, exists := channelsIDM[id]
			if candidatePassesKindFilters(channel, exists, modelName, kind, kindFilters) {
				next = append(next, id)
			}
		}
		if len(kept) > 0 && len(next) == 0 {
			return next, kind
		}
		kept = next
	}
	// A channel whose every serving credential is recorded as unable to serve
	// the model upstream is not a candidate, so retries reach another channel.
	// The input slice belongs to the channel cache and is never mutated.
	filtered := make([]int, 0, len(kept))
	for _, id := range kept {
		if channel := channelsIDM[id]; channel != nil && (!channel.HasAvailableAllocationBudget(0) || channel.ModelUnavailableForServingKeys(modelName, 0)) {
			continue
		}
		filtered = append(filtered, id)
	}
	if len(filtered) == len(kept) {
		return kept, ""
	}
	return filtered, ""
}

func filtersByKind(filters []dto.ChannelFilter, kind dto.ChannelFilterKind) []dto.ChannelFilter {
	var matched []dto.ChannelFilter
	for _, filter := range filters {
		if filter.Kind == kind {
			matched = append(matched, filter)
		}
	}
	return matched
}

func candidatePassesKindFilters(ch *Channel, exists bool, modelName string, kind dto.ChannelFilterKind, filters []dto.ChannelFilter) bool {
	if kind == dto.FilterRequestPath && !exists {
		return true
	}
	if !exists || ch == nil {
		return false
	}
	for _, filter := range filters {
		if !channelMatchesFilter(ch, modelName, filter) {
			return false
		}
	}
	return true
}

func channelMatchesFilter(ch *Channel, modelName string, filter dto.ChannelFilter) bool {
	switch filter.Kind {
	case dto.FilterModelIdentity:
		if modelName != filter.CanonicalModel || !ch.AdmitsModelIdentity(filter.RequestedModel, filter.CanonicalModel, filter.CatalogModel) {
			return false
		}
		scopeModel := modelName
		if filter.CatalogModel != "" {
			scopeModel = filter.CatalogModel
		}
		// A pin/affinity hit cannot turn a private or another group's model
		// into a public grant. Compare scopes exactly after resolution.
		if filter.ModelUserID > 0 && ch.ChannelInfo.IsMultiKey {
			for index := range ch.GetKeys() {
				if ch.ChannelInfo.MultiKeyUsers[index] == filter.ModelUserID && ch.KeyServesModel(index, scopeModel) {
					return true
				}
			}
		}
		public := ch.PublicModels()
		groupModels := ch.GetOtherSettings().GroupModels
		for _, group := range ch.GetGroups() {
			if !slices.Contains(filter.ModelGroups, group) {
				continue
			}
			models := filterGroupModels(public, groupModels[group])
			if slices.Contains(models, scopeModel) || filter.CatalogModel == "" && slices.Contains(models, ratio_setting.RoutingMatchModelName(modelName)) {
				return true
			}
		}
		return false
	case dto.FilterRequestPath:
		if filter.RequestPath == "" {
			return true
		}
		if !constant.IsAdvancedCustomChannel(ch.Type) {
			return true
		}
		config := ch.GetOtherSettings().AdvancedCustom
		return config != nil && config.SupportsPathForModel(filter.RequestPath, modelName)
	case dto.FilterTaskPluginIdentity:
		if filter.TaskPluginKey == "" {
			return ch.Type != constant.ChannelTypeTaskPlugin || providerChannelServes(ch, filter.RequestPath, modelName)
		}
		if ch.Type == constant.ChannelTypeTaskPlugin || ch.Type == constant.ChannelTypeNewAPI {
			// A New API channel serves every plugin it is extended with; the
			// pinned plugin or any shared-model candidate may execute there.
			setting := ch.GetSetting()
			return setting.BindsTaskPlugin(filter.TaskPluginKey) || slices.ContainsFunc(filter.TaskPluginKeys, setting.BindsTaskPlugin)
		}
		return slices.Contains(filter.TaskPluginChannelTypes, ch.Type)
	case dto.FilterTaskPluginEndpoint:
		pluginChannel := slices.Contains(filter.TaskPluginChannelTypes, ch.Type)
		if ch.Type == constant.ChannelTypeTaskPlugin || ch.Type == constant.ChannelTypeNewAPI {
			pluginChannel = slices.ContainsFunc(filter.TaskPluginKeys, ch.GetSetting().BindsTaskPlugin)
		}
		relayChannel := ch.Type != constant.ChannelTypeTaskPlugin || providerChannelServes(ch, filter.RequestPath, modelName)
		if filter.TaskPluginRelayOnly {
			return relayChannel && !pluginChannel
		}
		// Ordinary channels and matching plugin channels compete using the same
		// group, priority, weight, affinity, and pin rules. Unrelated type-61
		// plugins cannot execute this endpoint unless their relay routes do.
		return relayChannel || pluginChannel
	case dto.FilterResponsesWebSocket:
		if !ch.GetSetting().ResponsesWebSocketEnabled {
			return false
		}
		switch ch.Type {
		case constant.ChannelTypeOpenAI, constant.ChannelTypeAzure, constant.ChannelTypeCodex, constant.ChannelTypeSub2API, constant.ChannelTypeNewAPI:
			return true
		case constant.ChannelTypeAdvancedCustom:
			// The session forwards native Responses events without protocol
			// conversion, so only a converter-free /v1/responses route qualifies.
			route, ok := ch.GetOtherSettings().AdvancedCustom.MatchPathForModel("/v1/responses", modelName)
			return ok && route.IsNative()
		case constant.ChannelTypeTaskPlugin:
			// The same rule on the relay routes of the channel's plugin.
			plugin, ok := jsplugin.DefaultRegistry.Get(ch.GetSetting().TaskPluginKey)
			return ok && plugin.Meta.ServesResponsesWebSocket(modelName)
		default:
			return false
		}
	case dto.FilterGoalTurn:
		return !ch.GetSetting().DenyGoal
	default:
		return true
	}
}

// providerChannelServes reports a task plugin channel whose plugin relays
// requestPath for modelName through its relay routes, as an Advanced Custom
// channel with those routes would.
func providerChannelServes(ch *Channel, requestPath, modelName string) bool {
	if ch.Type != constant.ChannelTypeTaskPlugin || requestPath == "" {
		return false
	}
	plugin, ok := jsplugin.DefaultRegistry.Get(ch.GetSetting().TaskPluginKey)
	if !ok || !plugin.Meta.HasProviderPart() {
		return false
	}
	_, ok = plugin.Meta.RelayRoute(requestPath, modelName)
	return ok
}
