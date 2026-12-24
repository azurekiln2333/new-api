package service

// Clash subscription artifacts for the engine: proxy definitions for source
// nodes, expanded HTTP proxy-providers and groups, a group plan rendered into
// the engine configuration, and the egress groups created per source group.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gopkg.in/yaml.v3"
	"gorm.io/gorm"
)

// ClashSubscriptionArtifacts is the engine-ready view of one subscription,
// built from its stored node rows and persisted group/provider JSON.
type ClashSubscriptionArtifacts struct {
	SubscriptionID int
	Proxies        []map[string]any
	GroupPlan      []ClashEngineGroup
	Providers      []ClashProviderArtifacts
}

// ClashProviderArtifacts reports how one proxy-provider was expanded.
type ClashProviderArtifacts struct {
	Name        string
	Type        string
	NeedUpload  bool
	Nodes       int
	Skipped     string
	DialerProxy string
	Names       []string
}

type ClashEngineGroup struct {
	SourceName string
	Name       string
	Type       string
	Members    []string
	Use        []string
	Selected   string
	Direct     bool
}

// storedClashProvider is the persisted provider record of a subscription.
type storedClashProvider struct {
	Name       string           `json:"name"`
	Type       string           `json:"type"`
	URL        string           `json:"url"`
	Path       string           `json:"path"`
	NeedUpload bool             `json:"need_upload"`
	Dialer     string           `json:"override_dialer_proxy"`
	Filter     string           `json:"filter"`
	Exclude    string           `json:"exclude_filter"`
	Nodes      []map[string]any `json:"nodes"`
	Skipped    string           `json:"skipped"`
}

const clashProviderMaxNodes = 2000

func normalizeClashProxyName(name string) string {
	digest := sha256.Sum256([]byte("clash-name\x00" + name))
	return hex.EncodeToString(digest[:])[:16]
}

func engineProxyNameForNode(node model.ProxyNode) string {
	return "engine_proxy_" + strconv.Itoa(node.Id)
}

func clashGroupProxyName(sourceName string) string {
	return "engine_group_" + normalizeClashProxyName(sourceName)
}

// clashMappingDialers reads dialer-proxy targets from a node mapping.
func clashMappingDialers(mapping map[string]any) []string {
	switch value := mapping["dialer-proxy"].(type) {
	case string:
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			return []string{trimmed}
		}
	}
	return nil
}

// buildClashSubscriptionArtifacts assembles the engine plan for one stored
// subscription. It never writes.
func buildClashSubscriptionArtifacts(ctx context.Context, tx *gorm.DB, subscription model.ProxySubscription) (*ClashSubscriptionArtifacts, error) {
	artifacts := &ClashSubscriptionArtifacts{SubscriptionID: subscription.Id}
	var nodes []model.ProxyNode
	if err := tx.WithContext(ctx).Where("subscription_id = ?", subscription.Id).Order("id").Find(&nodes).Error; err != nil {
		return nil, model.ErrProxyStorage
	}
	var groups []model.EgressGroup
	if err := tx.WithContext(ctx).Where("source_subscription_id = ?", subscription.Id).Order("id").Find(&groups).Error; err != nil {
		return nil, model.ErrProxyStorage
	}
	groupEndpointIDs := map[int][]int{}
	if len(groups) > 0 {
		groupIDs := make([]int, 0, len(groups))
		for _, group := range groups {
			groupIDs = append(groupIDs, group.Id)
		}
		var members []model.EgressGroupMember
		if err := tx.WithContext(ctx).Where("group_id IN ?", groupIDs).Order("group_id, endpoint_id").Find(&members).Error; err != nil {
			return nil, model.ErrProxyStorage
		}
		for _, member := range members {
			groupEndpointIDs[member.GroupId] = append(groupEndpointIDs[member.GroupId], member.EndpointId)
		}
	}
	nodeByEndpoint := map[int]model.ProxyNode{}
	nodeIDs := make([]int, 0, len(nodes))
	for _, node := range nodes {
		nodeByEndpoint[node.Id] = node
		nodeIDs = append(nodeIDs, node.Id)
	}
	endpointToNode := map[int]int{}
	if len(nodeIDs) > 0 {
		keys := make([]string, 0, len(nodeIDs))
		for _, id := range nodeIDs {
			keys = append(keys, strconv.Itoa(id))
		}
		var endpoints []model.EgressEndpoint
		if err := tx.WithContext(ctx).Select("id", "source_key").Where("kind = ? AND source_key IN ?", model.EgressEndpointKindMihomoNode, keys).Find(&endpoints).Error; err != nil {
			return nil, model.ErrProxyStorage
		}
		for _, endpoint := range endpoints {
			if id, err := strconv.Atoi(endpoint.SourceKey); err == nil {
				endpointToNode[endpoint.Id] = id
			}
		}
	}

	proxies := map[string]map[string]any{}
	order := make([]string, 0, len(nodes))
	dialers := map[string][]string{}
	nodeByName := map[string]*model.ProxyNode{}
	for i := range nodes {
		node := &nodes[i]
		nodeByName[node.Name] = node
		if !node.Supported {
			continue
		}
		plain, openErr := node.OpenConfig()
		if openErr != nil {
			continue
		}
		var mapping map[string]any
		decodeErr := common.Unmarshal(plain, &mapping)
		clear(plain)
		if decodeErr != nil || mapping == nil || ClashNodeUnsupportedReason(mapping) != "" {
			continue
		}
		name := engineProxyNameForNode(*node)
		mapping["name"] = name
		mapping["server"], mapping["port"], mapping["type"] = node.Server, node.Port, node.Type
		delete(mapping, "udp")
		targets := clashMappingDialers(mapping)
		delete(mapping, "dialer-proxy")
		proxies[name] = mapping
		order = append(order, name)
		if len(targets) > 0 {
			dialers[name] = targets
		}
	}

	providerNames := []string{}
	if subscription.ProvidersJson != "" {
		var stored []storedClashProvider
		if common.UnmarshalJsonStr(subscription.ProvidersJson, &stored) == nil {
			for _, provider := range stored {
				providerNames = append(providerNames, provider.Name)
				artifacts.Providers = append(artifacts.Providers, expandClashProvider(provider, proxies, &order, dialers))
			}
		}
	}

	// Provider names are carried on the stored record but are not needed in the
	// plan: group uses are resolved through the source group list below.
	_ = providerNames

	groupBySource := map[string]model.EgressGroup{}
	for _, group := range groups {
		groupBySource[group.SourceName] = group
	}
	var official []ClashProxyGroup
	if subscription.Groups != "" {
		_ = common.UnmarshalJsonStr(subscription.Groups, &official)
	}
	ordered := make([]model.EgressGroup, 0, len(groups))
	used := map[int]bool{}
	for _, group := range official {
		if synced, ok := groupBySource[group.Name]; ok && !used[synced.Id] {
			ordered = append(ordered, synced)
			used[synced.Id] = true
		}
	}
	for _, group := range groups {
		if !used[group.Id] {
			ordered = append(ordered, group)
		}
	}
	groupProxy := map[string]string{}
	for _, group := range ordered {
		groupProxy[group.SourceName] = clashGroupProxyName(group.SourceName)
	}
	for _, group := range ordered {
		proxyName := groupProxy[group.SourceName]
		memberNames := make([]string, 0, len(groupEndpointIDs[group.Id]))
		for _, endpointID := range groupEndpointIDs[group.Id] {
			node, ok := nodeByEndpoint[endpointToNode[endpointID]]
			if !ok || !node.Supported {
				continue
			}
			memberNames = append(memberNames, engineProxyNameForNode(node))
		}
		plan := ClashEngineGroup{SourceName: group.SourceName, Name: proxyName, Type: group.Kind, Members: memberNames}
		if plan.Type == "" {
			plan.Type = "select"
		}
		for _, provider := range artifacts.Providers {
			if provider.Name == "" {
				continue
			}
			if groupUsesProvider(official, group.SourceName, provider.Name) {
				plan.Use = append(plan.Use, provider.Name)
			}
		}
		if group.Selected != "" && !group.Direct {
			plan.Selected = group.Selected
		}
		plan.Direct = group.Direct
		if plan.Direct && plan.Selected == "DIRECT" {
			// A manually confirmed direct choice is a built-in engine member.
			plan.Members = append([]string{"DIRECT"}, plan.Members...)
		}
		definition := map[string]any{"name": proxyName, "type": plan.Type, "proxies": plan.Members}
		if len(plan.Use) > 0 {
			definition["use"] = plan.Use
		}
		proxies[proxyName] = definition
		order = append(order, proxyName)
		artifacts.GroupPlan = append(artifacts.GroupPlan, plan)
	}

	artifacts.Proxies = make([]map[string]any, 0, len(order))
	for _, name := range order {
		definition := proxies[name]
		if targets := dialers[name]; len(targets) > 0 {
			if resolved := resolveClashDialer(name, targets, groupProxy, nodeByName, proxies); resolved != "" {
				definition["dialer-proxy"] = resolved
			}
		}
		artifacts.Proxies = append(artifacts.Proxies, definition)
	}
	for i := range artifacts.Providers {
		provider := &artifacts.Providers[i]
		if provider.DialerProxy == "" || len(provider.Names) == 0 {
			continue
		}
		definition, ok := proxies[provider.Names[0]]
		if !ok {
			continue
		}
		targets := clashMappingDialers(definition)
		if len(targets) == 0 {
			continue
		}
		provider.DialerProxy = resolveClashDialer(provider.Names[0], targets, groupProxy, nodeByName, proxies)
	}
	return artifacts, nil
}

func groupUsesProvider(official []ClashProxyGroup, groupSource, provider string) bool {
	for _, group := range official {
		if group.Name != groupSource {
			continue
		}
		if group.IncludeAllProviders || group.IncludeAll {
			return true
		}
		return slices.Contains(group.Use, provider)
	}
	return false
}

// expandClashProvider turns persisted provider nodes into engine proxies after
// the provider override, filters and node vocabulary checks.
func expandClashProvider(provider storedClashProvider, proxies map[string]map[string]any, order *[]string, dialers map[string][]string) ClashProviderArtifacts {
	result := ClashProviderArtifacts{Name: provider.Name, Type: provider.Type, NeedUpload: provider.NeedUpload, Skipped: provider.Skipped}
	result.DialerProxy = clashDialerName(provider.Dialer)
	if provider.NeedUpload || len(provider.Nodes) == 0 {
		return result
	}
	var filter, exclude *regexp.Regexp
	if strings.TrimSpace(provider.Filter) != "" {
		filter, _ = regexp.Compile(provider.Filter)
	}
	if strings.TrimSpace(provider.Exclude) != "" {
		exclude, _ = regexp.Compile(provider.Exclude)
	}
	for _, raw := range provider.Nodes {
		name, _ := raw["name"].(string)
		if name == "" || len(result.Names) >= clashProviderMaxNodes {
			continue
		}
		if filter != nil && !filter.MatchString(name) {
			continue
		}
		if exclude != nil && exclude.MatchString(name) {
			continue
		}
		mapping := make(map[string]any, len(raw))
		for key, value := range raw {
			mapping[key] = value
		}
		if provider.Dialer != "" {
			if _, explicit := mapping["dialer-proxy"]; !explicit {
				mapping["dialer-proxy"] = provider.Dialer
			}
		}
		kind, _ := mapping["type"].(string)
		if strings.EqualFold(kind, "direct") || ClashNodeUnsupportedReason(mapping) != "" {
			continue
		}
		server, _ := mapping["server"].(string)
		port := 0
		switch value := mapping["port"].(type) {
		case int:
			port = value
		case float64:
			port = int(value)
		case string:
			port, _ = strconv.Atoi(value)
		}
		if server == "" || port < 1 || port > 65535 {
			continue
		}
		base := "engine_provider_" + normalizeClashProxyName(provider.Name) + "_" + normalizeClashProxyName(name)
		proxyName := base
		for suffix := 2; ; suffix++ {
			if _, exists := proxies[proxyName]; !exists {
				break
			}
			proxyName = base + "_" + strconv.Itoa(suffix)
		}
		mapping["name"] = proxyName
		mapping["server"], mapping["port"], mapping["type"] = server, port, kind
		delete(mapping, "udp")
		targets := clashMappingDialers(mapping)
		delete(mapping, "dialer-proxy")
		proxies[proxyName] = mapping
		*order = append(*order, proxyName)
		if len(targets) > 0 {
			dialers[proxyName] = targets
		}
		result.Names = append(result.Names, proxyName)
		result.Nodes++
	}
	return result
}

func clashDialerName(target string) string {
	trimmed := strings.TrimSpace(target)
	if trimmed == "" || clashBuiltinTargets[trimmed] {
		return ""
	}
	return trimmed
}

// resolveClashDialer maps dialer-proxy targets to engine names. A target that
// resolves to the node itself yields "" so the node never dials directly.
func resolveClashDialer(nodeName string, targets []string, groupProxy map[string]string, nodeByName map[string]*model.ProxyNode, proxies map[string]map[string]any) string {
	for _, target := range targets {
		candidate := ""
		if group, ok := groupProxy[target]; ok {
			candidate = group
		} else if node, ok := nodeByName[target]; ok && node != nil {
			candidate = engineProxyNameForNode(*node)
		} else if _, ok := proxies[target]; ok {
			candidate = target
		}
		if candidate == "" || candidate == nodeName {
			return ""
		}
		return candidate
	}
	return ""
}

// providerUseEntries lists provider names a stored group declares in use.
func providerUseEntries(official []ClashProxyGroup, groupSource string) []string {
	for _, group := range official {
		if group.Name == groupSource {
			return group.Use
		}
	}
	return nil
}

// sortEngineNames orders engine names for deterministic configuration output.
func sortEngineNames(names []string) {
	slices.Sort(names)
}

// renderClashSubscriptionEngineConfig renders the engine proxy-groups and
// proxies of one subscription as YAML for diagnostics and tests. The live
// engine config assembly (proxy_mihomo.go) uses the same artifacts.
func renderClashSubscriptionEngineConfig(artifacts *ClashSubscriptionArtifacts) ([]byte, error) {
	if artifacts == nil {
		return nil, ErrClashSubscriptionInvalid
	}
	groups := make([]map[string]any, 0, len(artifacts.GroupPlan))
	for _, group := range artifacts.GroupPlan {
		definition := map[string]any{"name": group.Name, "type": group.Type, "proxies": group.Members}
		if len(group.Use) > 0 {
			definition["use"] = group.Use
		}
		groups = append(groups, definition)
	}
	return yaml.Marshal(struct {
		Proxies []map[string]any `yaml:"proxies"`
		Groups  []map[string]any `yaml:"proxy-groups"`
	}{Proxies: artifacts.Proxies, Groups: groups})
}

// ClashSubscriptionIds returns the distinct subscription IDs referenced by the
// stored node rows in the current engine snapshot.
func clashNodeSubscriptionIDs(nodes []model.ProxyNode) []int {
	ids := make([]int, 0, len(nodes))
	seen := map[int]bool{}
	for _, node := range nodes {
		if node.SubscriptionId > 0 && !seen[node.SubscriptionId] {
			seen[node.SubscriptionId] = true
			ids = append(ids, node.SubscriptionId)
		}
	}
	slices.Sort(ids)
	return ids
}
