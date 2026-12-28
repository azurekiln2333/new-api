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
	parsed, err := loadClashSubscription(ctx, input)
	if err != nil {
		return nil, err
	}
	defer parsed.clear()
	preview := &ClashGroupPreview{Nodes: len(parsed.Nodes),
		Unsupported: make([]ClashUnsupportedNode, 0), UnsupportedGroups: make([]ClashUnsupportedGroup, 0),
		Catalog: BuildClashSubscriptionCatalogWithMihomo(parsed, ClashMihomoSettingsEnabled(ctx))}
	for _, node := range parsed.Nodes {
		if !node.Supported {
			preview.Unsupported = append(preview.Unsupported, ClashUnsupportedNode{Name: node.Name, Type: node.Type, Reason: node.UnsupportedReason})
		}
	}
	known := map[string]bool{}
	if input.SubscriptionID > 0 {
		subscription, err := model.GetProxySubscription(ctx, input.SubscriptionID)
		if err != nil {
			return nil, err
		}
		if known, err = clashGroupNames(subscription); err != nil {
			return nil, err
		}
	}
	// Existing groups only decide collisions and updates; nothing is written.
	existingNames := map[string]bool{}
	ownedNames := map[string]string{}
	if model.DB != nil {
		var groups []model.EgressGroup
		if model.DB.WithContext(ctx).Session(&gorm.Session{Logger: logger.Discard}).
			Select("id", "name", "name_key", "source_subscription_id", "source_name_key").Find(&groups).Error == nil {
			for _, group := range groups {
				existingNames[group.NameKey] = true
				if input.SubscriptionID > 0 && group.SourceSubscriptionId == input.SubscriptionID && group.SourceNameKey != "" {
					ownedNames[group.SourceNameKey] = group.Name
				}
			}
		}
	}
	results := flattenClashGroups(parsed, input.Name, existingNames)
	for _, result := range results {
		if result.reason != "" {
			preview.UnsupportedGroups = append(preview.UnsupportedGroups, ClashUnsupportedGroup{Name: result.entry.Source, Reason: result.reason})
			continue
		}
		entry := result.entry
		entry.Members = len(result.endpointIDs)
		if name, owned := ownedNames[exportedEgressGroupKey(entry.Source)]; owned {
			entry.Name, entry.Exists, entry.Renamed = name, true, false
		}
		// A group the subscription had before without an exit group was left
		// out by the administrator, so an update does not offer it ticked.
		entry.Selected = entry.Exists || !known[entry.Source]
		preview.GroupPlan = append(preview.GroupPlan, entry)
	}
	return preview, nil
}

type egressGroupFromSource struct {
	entry       ClashGroupPlanEntry
	endpointIDs []string
	reason      string
}

// flattenClashGroups lists the nodes each group can end up using, following
// nested groups. Built-in targets are not endpoints. A group that cannot run
// keeps its reason. A name that collides with an existing group gets the
// subscription name as a prefix instead of overwriting the manual group.
func flattenClashGroups(parsed *ClashSubscription, subscriptionName string, existingNames map[string]bool) []egressGroupFromSource {
	byName := make(map[string]*ClashProxyGroup, len(parsed.Groups))
	for i := range parsed.Groups {
		byName[parsed.Groups[i].Name] = &parsed.Groups[i]
	}
	supported := make(map[string]bool, len(parsed.Nodes))
	for _, node := range parsed.Nodes {
		supported[node.Name] = node.Supported
	}
	used := make(map[string]bool, len(existingNames))
	for name := range existingNames {
		used[name] = true
	}
	results := make([]egressGroupFromSource, 0, len(parsed.Groups))
	for i := range parsed.Groups {
		group := &parsed.Groups[i]
		entry := ClashGroupPlanEntry{Source: group.Name, Name: group.Name, Type: group.Type, Kind: normalizedGroupKind(group.Type)}
		if group.reason != "" {
			results = append(results, egressGroupFromSource{entry: entry, reason: group.reason})
			continue
		}
		collected := make([]string, 0, len(group.config.Members))
		// Several nested groups may share a member; each name counts once.
		seen := map[string]bool{group.Name: true}
		var walk func(current *ClashProxyGroup)
		walk = func(current *ClashProxyGroup) {
			for _, member := range current.config.Members {
				if seen[member] {
					continue
				}
				seen[member] = true
				if nested := byName[member]; nested != nil {
					walk(nested)
				} else if supported[member] {
					collected = append(collected, member)
				}
			}
		}
		walk(group)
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
	results := flattenClashGroups(parsed, subscription.Name, existingNames)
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
		if resultEntry.reason != "" {
			result.UnsupportedGroups = append(result.UnsupportedGroups, ClashUnsupportedGroup{Name: resultEntry.entry.Source, Reason: resultEntry.reason})
			result.GroupsSkipped++
			continue
		}
		ids := make([]int, 0, len(resultEntry.endpointIDs))
		for _, member := range resultEntry.endpointIDs {
			if nodeID, ok := nodeIDByName[member]; ok {
				ids = append(ids, nodeID)
			}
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
		group := model.EgressGroup{
			Name: entry.Name, NameKey: nameKey, Enabled: true, Revision: 1,
			CreatedAt: now, UpdatedAt: now, SourceSubscriptionId: subscription.Id,
			SourceName: truncateRunes(entry.Source, 100), SourceNameKey: sourceKey, Kind: entry.Kind,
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
	return plan, nil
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
