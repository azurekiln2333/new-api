package service

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// PreviewClashSubscription returns the import dialog's dry-run preview: node
// count, unsupported nodes with reasons, and the egress groups the import would
// create with member counts. It performs no database write and never returns
// credentials.
func PreviewClashSubscription(ctx context.Context, input ClashSubscriptionImport) (*ClashGroupPreview, error) {
	data := input.Data
	if input.Source == "url" {
		if len(data) > 0 {
			return nil, ErrClashSubscriptionInvalid
		}
		var err error
		data, err = FetchClashSubscription(ctx, input.URL)
		if err != nil {
			return nil, err
		}
		defer clear(data)
	}
	parsed, err := ParseClashSubscription(data)
	if err != nil {
		return nil, err
	}
	defer func() {
		for _, node := range parsed.Nodes {
			clear(node.Config)
		}
	}()
	preview := &ClashGroupPreview{Nodes: len(parsed.Nodes),
		Unsupported: make([]ClashUnsupportedNode, 0), UnsupportedGroups: make([]ClashUnsupportedGroup, 0),
		Catalog: BuildClashSubscriptionCatalogWithMihomo(parsed, ClashMihomoSettingsEnabled(ctx))}
	for _, node := range parsed.Nodes {
		if !node.Supported {
			preview.Unsupported = append(preview.Unsupported, ClashUnsupportedNode{Name: node.Name, Type: node.Type, Reason: node.UnsupportedReason})
		}
	}
	// Existing group names only decide collisions; nothing is written.
	existingNames := map[string]bool{}
	if model.DB != nil {
		var groups []model.EgressGroup
		if model.DB.WithContext(ctx).Session(&gorm.Session{Logger: logger.Discard}).Select("id", "name", "name_key").Find(&groups).Error == nil {
			for _, group := range groups {
				existingNames[group.NameKey] = true
			}
		}
	}
	results := flattenClashGroups(parsed.Groups, input.Name, existingNames)
	for _, result := range results {
		if result.cycle {
			preview.UnsupportedGroups = append(preview.UnsupportedGroups, ClashUnsupportedGroup{Name: result.entry.Source, Reason: "Group reference cycle"})
			continue
		}
		if len(result.endpointIDs) == 0 {
			preview.UnsupportedGroups = append(preview.UnsupportedGroups, ClashUnsupportedGroup{Name: result.entry.Source, Reason: "Group has no usable members"})
			continue
		}
		result.entry.Members = len(result.endpointIDs)
		preview.GroupPlan = append(preview.GroupPlan, result.entry)
	}
	return preview, nil
}

type egressGroupFromSource struct {
	entry       ClashGroupPlanEntry
	endpointIDs []string
	cycle       bool
}

// flattenClashGroups resolves nested groups into the source node names they
// contain. Built-in targets (DIRECT, REJECT, ...) are ignored as endpoints; a
// group that reaches itself through nesting is reported as a cycle and skipped.
// A name that collides with an existing group gets the subscription name as a
// prefix instead of overwriting the manual group.
func flattenClashGroups(groups []ClashProxyGroup, subscriptionName string, existingNames map[string]bool) []egressGroupFromSource {
	byName := make(map[string]ClashProxyGroup, len(groups))
	for _, group := range groups {
		byName[group.Name] = group
	}
	used := make(map[string]bool, len(existingNames))
	for name := range existingNames {
		used[name] = true
	}
	results := make([]egressGroupFromSource, 0, len(groups))
	for _, group := range groups {
		kind := normalizedGroupKind(group.Type)
		entry := ClashGroupPlanEntry{Source: group.Name, Name: group.Name, Type: group.Type, Kind: kind}
		collected := make([]string, 0)
		usesProvider := len(group.Use) > 0 || group.IncludeAllProviders || group.IncludeAll
		visited := map[string]bool{group.Name: true}
		cycle := false
		var walk func(name string)
		walk = func(name string) {
			current, ok := byName[name]
			if !ok || cycle {
				return
			}
			for _, member := range current.Proxies {
				if clashBuiltinTargets[member] {
					continue
				}
				if _, isGroup := byName[member]; isGroup {
					if visited[member] {
						cycle = true
						return
					}
					visited[member] = true
					walk(member)
					continue
				}
				if !slices.Contains(collected, member) {
					collected = append(collected, member)
				}
			}
		}
		walk(group.Name)
		if cycle {
			results = append(results, egressGroupFromSource{entry: entry, cycle: true})
			continue
		}
		if usesProvider && len(collected) == 0 {
			// A provider-only group has no literal members; it is still a group.
			results = append(results, egressGroupFromSource{entry: entry})
			continue
		}
		entry.MemberNames = collected
		entry.Members = len(collected)
		name := truncateRunes(group.Name, 100)
		candidateKey := exportedEgressGroupKey(name)
		if used[candidateKey] {
			entry.Renamed = true
			name = prefixedGroupName(subscriptionName, truncateRunes(group.Name, 100))
			for suffix := 2; used[exportedEgressGroupKey(name)]; suffix++ {
				name = prefixedGroupNameWithSuffix(subscriptionName, truncateRunes(group.Name, 100), suffix)
			}
		}
		used[exportedEgressGroupKey(name)] = true
		entry.Name = name
		results = append(results, egressGroupFromSource{entry: entry, endpointIDs: collected})
	}
	return results
}

func truncateRunes(value string, limit int) string {
	if utf8.RuneCountInString(value) <= limit {
		return value
	}
	return string([]rune(value)[:limit])
}

func prefixedGroupName(subscriptionName, groupName string) string {
	return prefixedGroupNameWithSuffix(subscriptionName, groupName, 0)
}

func prefixedGroupNameWithSuffix(subscriptionName, groupName string, suffix int) string {
	prefix := strings.TrimSpace(subscriptionName)
	if prefix == "" {
		prefix = "Subscription"
	}
	extra := ""
	if suffix > 1 {
		extra = " " + strconv.Itoa(suffix)
	}
	room := 100 - utf8.RuneCountInString(prefix) - 1 - utf8.RuneCountInString(extra)
	if room < 1 {
		prefix = truncateRunes(prefix, 40)
		room = 100 - utf8.RuneCountInString(prefix) - 1 - utf8.RuneCountInString(extra)
		if room < 1 {
			room = 1
		}
	}
	return prefix + " " + truncateRunes(groupName, room) + extra
}

func normalizedGroupKind(kind string) string {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "select", "url-test", "fallback", "load-balance":
		return strings.ToLower(strings.TrimSpace(kind))
	default:
		return ""
	}
}

// exportedEgressGroupKey mirrors the database group name identity. The model
// exposes the same rule through EgressGroupNameKey.
func exportedEgressGroupKey(name string) string { return model.EgressGroupNameKey(name) }

// syncSubscriptionEgressGroupsTx creates or updates the egress groups owned by
// one subscription inside the import transaction. Only groups whose
// SourceSubscriptionId matches the subscription are updated, so manual groups
// stay untouched. A group the source no longer contains is removed unless a
// channel binds it, in which case it is kept and reported.
func syncSubscriptionEgressGroupsTx(tx *gorm.DB, subscription *model.ProxySubscription, parsed *ClashSubscription, selection []string, result *ClashImportResult) ([]ClashGroupPlanEntry, error) {
	if tx == nil || subscription == nil || parsed == nil {
		return nil, model.ErrProxyStorage
	}
	tx = tx.Session(&gorm.Session{Logger: logger.Discard})
	var existing []model.EgressGroup
	if tx.Find(&existing).Error != nil {
		return nil, model.ErrProxyStorage
	}
	existingNames := map[string]bool{}
	existingBySource := map[string]model.EgressGroup{}
	for _, group := range existing {
		existingNames[group.NameKey] = true
		if group.SourceSubscriptionId == subscription.Id && group.SourceNameKey != "" {
			existingBySource[group.SourceNameKey] = group
		}
	}
	results := flattenClashGroups(parsed.Groups, subscription.Name, existingNames)
	var nodes []model.ProxyNode
	if tx.Where("subscription_id = ?", subscription.Id).Find(&nodes).Error != nil {
		return nil, model.ErrProxyStorage
	}
	nodeIDByName := make(map[string]int, len(nodes))
	for _, node := range nodes {
		if node.Supported {
			nodeIDByName[node.Name] = node.Id
		}
	}
	// Register one mihomo_node endpoint per supported node so groups can hold
	// nodes before they are enabled; the endpoint is only eligible once the
	// node is enabled and ready.
	for _, node := range nodes {
		if !node.Supported {
			continue
		}
		if _, _, regErr := model.RegisterEgressEndpointTx(tx, model.EgressEndpointKindMihomoNode, strconv.Itoa(node.Id)); regErr != nil {
			return nil, regErr
		}
	}
	selected := map[string]bool{}
	for _, name := range selection {
		selected[name] = true
	}
	selectAll := selection == nil
	now := time.Now().Unix()
	plan := make([]ClashGroupPlanEntry, 0, len(results))
	seenSource := map[string]bool{}
	for _, resultEntry := range results {
		if resultEntry.cycle {
			result.UnsupportedGroups = append(result.UnsupportedGroups, ClashUnsupportedGroup{Name: resultEntry.entry.Source, Reason: "Group reference cycle"})
			result.GroupsSkipped++
			continue
		}
		ids := make([]int, 0, len(resultEntry.endpointIDs))
		for _, member := range resultEntry.endpointIDs {
			if nodeID, ok := nodeIDByName[member]; ok {
				ids = append(ids, nodeID)
			}
		}
		if len(ids) == 0 && len(parsedProviderUse(parsed.Groups, resultEntry.entry.Source)) == 0 {
			result.UnsupportedGroups = append(result.UnsupportedGroups, ClashUnsupportedGroup{Name: resultEntry.entry.Source, Reason: "Group has no usable members"})
			result.GroupsSkipped++
			continue
		}
		entry := resultEntry.entry
		entry.MemberNames = nil
		entry.Members = len(ids)
		sourceKey := exportedEgressGroupKey(entry.Source)
		existingGroup, exists := existingBySource[sourceKey]
		entry.Exists = exists
		// A group that already exists keeps being synced unless the caller
		// names a selection that excludes it: omitting a group from an explicit
		// list does not mean "drop it".
		entry.Selected = selectAll || selected[entry.Source]
		if exists && !entry.Selected {
			entry.Selected = true
		}
		if !entry.Selected {
			plan = append(plan, entry)
			continue
		}
		seenSource[sourceKey] = true
		endpointIDs, err := mihomoEndpointIDsTx(tx, ids)
		if err != nil {
			return nil, err
		}
		if exists {
			// Keep the current group row (and its name) so a channel binding
			// never breaks; only membership and kind follow the source.
			existingGroup.Kind = entry.Kind
			existingGroup.Revision++
			existingGroup.UpdatedAt = now
			if tx.Save(&existingGroup).Error != nil {
				return nil, model.ErrProxyStorage
			}
			if err := replaceSourceGroupMembersTx(tx, existingGroup.Id, endpointIDs, now); err != nil {
				return nil, err
			}
			if use := parsedProviderUse(parsed.Groups, entry.Source); len(use) > 0 {
				existingGroup.Use = strings.Join(use, ",")
				if tx.Save(&existingGroup).Error != nil {
					return nil, model.ErrProxyStorage
				}
			}
			entry.Name = existingGroup.Name
			entry.Renamed = false
			result.GroupsUpdated++
			plan = append(plan, entry)
			continue
		}
		nameKey := model.EgressGroupNameKey(entry.Name)
		for count := 2; existingNames[nameKey]; count++ {
			entry.Name = prefixedGroupNameWithSuffix(subscription.Name, truncateRunes(entry.Source, 100), count)
			nameKey = model.EgressGroupNameKey(entry.Name)
			entry.Renamed = true
		}
		existingNames[nameKey] = true
		use := parsedProviderUse(parsed.Groups, entry.Source)
		group := model.EgressGroup{
			Name: entry.Name, NameKey: nameKey, Enabled: true, Revision: 1,
			CreatedAt: now, UpdatedAt: now, SourceSubscriptionId: subscription.Id,
			SourceName: entry.Source, SourceNameKey: sourceKey, Kind: entry.Kind,
			Use: strings.Join(use, ","),
		}
		if tx.Create(&group).Error != nil {
			return nil, model.ErrProxyStorage
		}
		if err := replaceSourceGroupMembersTx(tx, group.Id, endpointIDs, now); err != nil {
			return nil, err
		}
		result.GroupsCreated++
		plan = append(plan, entry)
	}
	// Groups this subscription owned that the source no longer has: delete
	// unbound ones, keep bound ones and say why.
	for sourceKey, group := range existingBySource {
		if seenSource[sourceKey] {
			continue
		}
		bound, err := channelReferencesEgressGroupAnyTx(tx, group.Id)
		if err != nil {
			return nil, err
		}
		if bound {
			result.GroupsBound++
			result.UnsupportedGroups = append(result.UnsupportedGroups, ClashUnsupportedGroup{Name: group.Name, Reason: "Group is bound by a channel and was kept"})
			continue
		}
		if tx.Where("group_id = ?", group.Id).Delete(&model.EgressGroupMember{}).Error != nil || tx.Delete(&group).Error != nil {
			return nil, model.ErrProxyStorage
		}
	}
	if result.GroupsCreated > 0 || result.GroupsUpdated > 0 || result.GroupsBound > 0 {
		if model.BumpEgressSyncTopicTx(tx) != nil {
			return nil, model.ErrProxyStorage
		}
	}
	return plan, nil
}

// parsedProviderUse lists the providers a parsed group draws members from.
func parsedProviderUse(groups []ClashProxyGroup, source string) []string {
	for _, group := range groups {
		if group.Name == source {
			return group.Use
		}
	}
	return nil
}

func replaceSourceGroupMembersTx(tx *gorm.DB, groupID int, endpointIDs []int, now int64) error {
	if tx.Where("group_id = ?", groupID).Delete(&model.EgressGroupMember{}).Error != nil {
		return model.ErrProxyStorage
	}
	for _, endpointID := range endpointIDs {
		if tx.Create(&model.EgressGroupMember{GroupId: groupID, EndpointId: endpointID, CreatedAt: now}).Error != nil {
			return model.ErrProxyStorage
		}
	}
	return nil
}

// mihomoEndpointIDsTx maps node IDs to their registered mihomo_node endpoints.
func mihomoEndpointIDsTx(tx *gorm.DB, nodeIDs []int) ([]int, error) {
	if len(nodeIDs) == 0 {
		return []int{}, nil
	}
	keys := make([]string, 0, len(nodeIDs))
	for _, id := range nodeIDs {
		keys = append(keys, strconv.Itoa(id))
	}
	var endpoints []model.EgressEndpoint
	if tx.Select("id", "kind", "source_key", "enabled").Where("kind = ? AND source_key IN ?", model.EgressEndpointKindMihomoNode, keys).Find(&endpoints).Error != nil {
		return nil, model.ErrProxyStorage
	}
	ids := make([]int, 0, len(endpoints))
	for _, endpoint := range endpoints {
		if endpoint.Enabled {
			ids = append(ids, endpoint.Id)
		}
	}
	slices.Sort(ids)
	return ids, nil
}

// channelReferencesEgressGroupAnyTx reports whether any channel refers to the
// group by ref.
func channelReferencesEgressGroupAnyTx(tx *gorm.DB, groupID int) (bool, error) {
	var channels []model.Channel
	if err := tx.Select("id", "setting").Where("setting IS NOT NULL AND setting <> ''").Find(&channels).Error; err != nil {
		return false, model.ErrProxyStorage
	}
	reference := "group:" + strconv.Itoa(groupID)
	for i := range channels {
		if channels[i].Setting == nil {
			continue
		}
		var settings struct {
			Refs []string `json:"egress_node_refs"`
		}
		if common.UnmarshalJsonStr(*channels[i].Setting, &settings) != nil {
			continue
		}
		if slices.Contains(settings.Refs, reference) {
			return true, nil
		}
	}
	return false, nil
}
