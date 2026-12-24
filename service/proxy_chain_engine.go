package service

import (
	"context"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
)

// Engine configuration for synced groups and proxy chains.
//
// Group definitions are emitted from the persisted synced group rows: the
// member endpoints map to engine node names, providers expand into their own
// engine proxies, and the group keeps its source type (select, url-test,
// fallback, load-balance). A select group's current choice is read from the
// persisted row, so every replica applies the same selection and it survives
// a restart. A group that selects DIRECT stays recorded as 直连 and is never
// used to silently direct a landing chain.

// engineNodeName returns the proxy name of an enabled node in the engine
// configuration.
func engineNodeName(nodeId int) string {
	return "engine_proxy_" + strconv.Itoa(nodeId)
}

// engineGroupName returns the proxy name of a synced group in the engine
// configuration.
func engineGroupName(sourceName string) string {
	return "engine_group_" + normalizeClashProxyName(sourceName)
}

// clashEngineGroupPlan is one synced group's engine definition plus the
// chain metadata needed to keep a landing node behind its front.
type clashEngineGroupPlan struct {
	Definition map[string]any
	Direct     bool
}

// buildClashEngineGroupDefinitions renders the proxy-groups for a snapshot of
// synced groups. groups are the synced group rows, members the group endpoint
// node IDs, nodes every enabled node row, providerMembers the engine proxy
// names per source group in subscription order, nestedGroups the source names
// of groups that include nested groups and groupUses the source members of each
// source group name (to resolve a selected member name to its engine name).
func buildClashEngineGroupDefinitions(groups []model.EgressGroup, members map[int][]int, nodes map[int]model.ProxyNode, providerMembers map[string][]string, nested map[string]bool) []map[string]any {
	definitions := make([]map[string]any, 0, len(groups))
	for _, group := range groups {
		kind := strings.ToLower(strings.TrimSpace(group.Kind))
		if kind != "select" && kind != "url-test" && kind != "fallback" && kind != "load-balance" {
			continue
		}
		names := make([]string, 0)
		seen := map[string]bool{}
		for _, nodeId := range members[group.Id] {
			node, ok := nodes[nodeId]
			if !ok || !node.Supported || !node.Enabled || node.ListenerPort == nil {
				continue
			}
			name := engineNodeName(node.Id)
			if !seen[name] {
				seen[name] = true
				names = append(names, name)
			}
		}
		for _, sourceName := range []string{group.SourceName} {
			for _, name := range providerMembers[sourceName] {
				if name != "" && !seen[name] {
					seen[name] = true
					names = append(names, name)
				}
			}
		}
		if len(names) == 0 {
			continue
		}
		definition := map[string]any{"name": engineGroupName(group.SourceName), "type": kind, "proxies": names}
		if kind == "select" {
			switch {
			case group.Direct || strings.EqualFold(group.Selected, "DIRECT"):
				definition["selected"] = "DIRECT"
			case group.Selected != "":
				if selected := clashGroupMemberName(group.Selected, nodes, nested); selected != "" && seen[selected] {
					definition["selected"] = selected
				}
			}
		}
		definitions = append(definitions, definition)
	}
	return definitions
}

// clashGroupMemberName maps a stored member name to the engine member name of
// a group: an enabled node's engine name, a nested group's engine name, a
// provider proxy name kept as is, or DIRECT.
func clashGroupMemberName(member string, nodes map[int]model.ProxyNode, nested map[string]bool) string {
	if strings.EqualFold(member, "DIRECT") {
		return "DIRECT"
	}
	for _, node := range nodes {
		if node.Name == member {
			return engineNodeName(node.Id)
		}
	}
	if nested[member] {
		return engineGroupName(member)
	}
	return ""
}

// clashChainFronts computes, for each enabled node, the enabled front node
// IDs its dialer-proxy chain walks through. A landing node whose front is not
// enabled is reported by waitingFor so the caller can refuse to apply it (it
// must never be emitted without its front, which would let it dial directly).
func clashChainFronts(ctx context.Context, snapshot *model.ProxyMihomoSnapshot) (fronts map[int][]int, waitingFor map[int]string, err error) {
	fronts = map[int][]int{}
	waitingFor = map[int]string{}
	if snapshot == nil || len(snapshot.Nodes) == 0 {
		return fronts, waitingFor, nil
	}
	enabledByName := map[string]int{}
	enabledByID := map[int]*model.ProxyNode{}
	for i := range snapshot.Nodes {
		node := &snapshot.Nodes[i]
		if !node.Enabled || !node.Supported {
			continue
		}
		enabledByName[node.Name] = node.Id
		enabledByID[node.Id] = node
	}
	if model.DB == nil {
		return fronts, waitingFor, nil
	}
	var groups []model.EgressGroup
	if err := model.DB.WithContext(ctx).Where("enabled = ? AND kind IN ?", true, []string{"select", "url-test", "fallback", "load-balance"}).Find(&groups).Error; err != nil {
		return nil, nil, ErrMihomoSync
	}
	groupByName := map[string]model.EgressGroup{}
	for _, group := range groups {
		groupByName[group.SourceName] = group
	}
	var groupNodes = map[int][]string{}
	if len(groups) > 0 {
		groupIDs := make([]int, 0, len(groups))
		for _, group := range groups {
			groupIDs = append(groupIDs, group.Id)
		}
		var endpoints []model.EgressEndpoint
		if err := model.DB.WithContext(ctx).Where("kind = ? AND enabled = ?", model.EgressEndpointKindMihomoNode, true).Find(&endpoints).Error; err != nil {
			return nil, nil, ErrMihomoSync
		}
		endpointNode := map[int]string{}
		for _, endpoint := range endpoints {
			endpointNode[endpoint.Id] = endpoint.SourceKey
		}
		var members []model.EgressGroupMember
		if err := model.DB.WithContext(ctx).Where("group_id IN ?", groupIDs).Order("group_id, endpoint_id").Find(&members).Error; err != nil {
			return nil, nil, ErrMihomoSync
		}
		for _, member := range members {
			sourceKey, ok := endpointNode[member.EndpointId]
			if !ok {
				continue
			}
			id, err := strconv.Atoi(sourceKey)
			if err != nil {
				continue
			}
			if _, enabled := enabledByID[id]; enabled {
				groupNodes[member.GroupId] = append(groupNodes[member.GroupId], strconv.Itoa(id))
			}
		}
	}
	for i := range snapshot.Nodes {
		node := &snapshot.Nodes[i]
		if !node.Enabled || !node.Supported {
			continue
		}
		visited := map[string]bool{}
		queue := []string{}
		if target := node.ChainNext(); target != "" {
			queue = append(queue, target)
		}
		found := make([]int, 0)
		missing := ""
		for len(queue) > 0 {
			target := queue[len(queue)-1]
			queue = queue[:len(queue)-1]
			if visited[target] {
				continue
			}
			visited[target] = true
			if frontId, ok := enabledByName[target]; ok && frontId != node.Id {
				if !slices.Contains(found, frontId) {
					found = append(found, frontId)
				}
				if next := enabledByID[frontId].ChainNext(); next != "" {
					queue = append(queue, next)
				}
				continue
			}
			if group, ok := groupByName[target]; ok {
				if group.Kind == "select" && (group.Direct || strings.EqualFold(group.Selected, "DIRECT")) {
					missing = "DIRECT"
					break
				}
				for _, member := range groupNodes[group.Id] {
					queue = append(queue, member)
				}
				if group.Kind == "select" && group.Selected != "" {
					for member := range enabledByID {
						if enabledByID[member].Name == group.Selected {
							queue = append(queue, strconv.Itoa(member))
						}
					}
				}
				continue
			}
			if missing == "" {
				missing = target
			}
		}
		if missing != "" {
			waitingFor[node.Id] = missing
			continue
		}
		if len(found) > 0 {
			fronts[node.Id] = found
		}
	}
	return fronts, waitingFor, nil
}

// clashProviderGroupMembers returns, per source group name, the engine proxy
// names of the provider nodes a group pulls in through use, include-all or
// include-all-providers. It reads the stored provider records of the
// subscription that owns the group.
func clashProviderGroupMembers(snapshot *model.ProxyMihomoSnapshot, groups []model.EgressGroup) map[string][]string {
	result := map[string][]string{}
	if model.DB == nil {
		return result
	}
	subscriptionByID := map[int]model.ProxySubscription{}
	for _, group := range groups {
		if group.SourceSubscriptionId <= 0 {
			continue
		}
		if _, loaded := subscriptionByID[group.SourceSubscriptionId]; loaded {
			continue
		}
		var subscription model.ProxySubscription
		if model.DB.Select("id", "providers_json", "groups").First(&subscription, group.SourceSubscriptionId).Error == nil {
			subscriptionByID[subscription.Id] = subscription
		}
	}
	providerNamesBySub := map[int]map[string][]string{}
	for id, subscription := range subscriptionByID {
		names := map[string][]string{}
		if subscription.ProvidersJson != "" {
			var providers []struct {
				Name       string           `json:"name"`
				Filter     string           `json:"filter"`
				Exclude    string           `json:"exclude_filter"`
				NeedUpload bool             `json:"need_upload"`
				Nodes      []map[string]any `json:"nodes"`
			}
			if common.UnmarshalJsonStr(subscription.ProvidersJson, &providers) == nil {
				for _, provider := range providers {
					if provider.NeedUpload || len(provider.Nodes) == 0 {
						continue
					}
					var filter, exclude *regexp.Regexp
					if strings.TrimSpace(provider.Filter) != "" {
						filter, _ = regexp.Compile(provider.Filter)
					}
					if strings.TrimSpace(provider.Exclude) != "" {
						exclude, _ = regexp.Compile(provider.Exclude)
					}
					for _, node := range provider.Nodes {
						name, _ := node["name"].(string)
						if name == "" || len(names[provider.Name]) >= clashProviderMaxNodes {
							continue
						}
						if filter != nil && !filter.MatchString(name) {
							continue
						}
						if exclude != nil && exclude.MatchString(name) {
							continue
						}
						kind, _ := node["type"].(string)
						if strings.EqualFold(kind, "direct") || ClashNodeUnsupportedReason(node) != "" {
							continue
						}
						names[provider.Name] = append(names[provider.Name], "engine_provider_"+normalizeClashProxyName(provider.Name)+"_"+normalizeClashProxyName(name))
					}
				}
			}
		}
		providerNamesBySub[id] = names
	}
	for _, group := range groups {
		subscription, ok := subscriptionByID[group.SourceSubscriptionId]
		if !ok || subscription.Groups == "" {
			continue
		}
		var official []ClashProxyGroup
		if common.UnmarshalJsonStr(subscription.Groups, &official) != nil {
			continue
		}
		names := providerNamesBySub[subscription.Id]
		for _, source := range official {
			if source.Name != group.SourceName {
				continue
			}
			if source.IncludeAll || source.IncludeAllProviders {
				for _, providerNodes := range names {
					result[group.SourceName] = append(result[group.SourceName], providerNodes...)
				}
				continue
			}
			for _, providerName := range source.Use {
				result[group.SourceName] = append(result[group.SourceName], names[providerName]...)
			}
		}
	}
	return result
}

// attachClashEngineGroups loads the enabled synced groups of the snapshot's
// enabled subscriptions and fills the proxy-groups of the engine config.
func attachClashEngineGroups(ctx context.Context, snapshot *model.ProxyMihomoSnapshot, target *[]map[string]any) error {
	if snapshot == nil || model.DB == nil {
		return nil
	}
	var enabled []model.EgressGroup
	if err := model.DB.WithContext(ctx).Where("enabled = ?", true).Limit(500).Find(&enabled).Error; err != nil {
		return ErrMihomoSync
	}
	enabled = slices.DeleteFunc(enabled, func(group model.EgressGroup) bool {
		switch group.Kind {
		case "select", "url-test", "fallback", "load-balance":
			return false
		}
		return true
	})
	if len(enabled) == 0 {
		return nil
	}
	groupIDs := make([]int, 0, len(enabled))
	for _, group := range enabled {
		groupIDs = append(groupIDs, group.Id)
	}
	var endpoints []model.EgressEndpoint
	if err := model.DB.WithContext(ctx).Where("kind = ?", model.EgressEndpointKindMihomoNode).Find(&endpoints).Error; err != nil {
		return ErrMihomoSync
	}
	endpointNode := map[int]int{}
	for _, endpoint := range endpoints {
		if id, err := strconv.Atoi(endpoint.SourceKey); err == nil {
			endpointNode[endpoint.Id] = id
		}
	}
	var members []model.EgressGroupMember
	if err := model.DB.WithContext(ctx).Where("group_id IN ?", groupIDs).Order("group_id, endpoint_id").Find(&members).Error; err != nil {
		return ErrMihomoSync
	}
	groupMembers := map[int][]int{}
	for _, member := range members {
		if id, ok := endpointNode[member.EndpointId]; ok {
			groupMembers[member.GroupId] = append(groupMembers[member.GroupId], id)
		}
	}
	allNodes := make(map[int]model.ProxyNode, len(snapshot.Nodes))
	for i := range snapshot.Nodes {
		allNodes[snapshot.Nodes[i].Id] = snapshot.Nodes[i]
	}
	nested := map[string]bool{}
	for _, group := range enabled {
		nested[group.SourceName] = true
	}
	*target = buildClashEngineGroupDefinitions(enabled, groupMembers, allNodes, clashProviderGroupMembers(snapshot, enabled), nested)
	return nil
}

// rewriteDialerProxy maps a node's dialer-proxy target to the engine name of
// the enabled node or group it points at. The second result is false when the
// target cannot be applied (missing, disabled, or DIRECT), so the caller
// refuses to emit the node instead of letting mihomo dial directly.
func rewriteDialerProxy(target string, enabledNodes map[string]int, groups map[string]bool) (string, bool) {
	if target == "" {
		return "", true
	}
	if id, ok := enabledNodes[target]; ok {
		return engineNodeName(id), true
	}
	if groups[target] {
		return engineGroupName(target), true
	}
	return "", false
}
