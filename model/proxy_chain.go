package model

// Chain-front expansion for managed mihomo nodes.
//
// A landing node (dialer-proxy) needs its front nodes enabled. Enabling the
// landing node enables those fronts in the same transaction and marks them as
// chain dependencies. A dependency is pushed to the engine like any enabled
// node but is not offered as a bindable egress exit. When a front cannot be
// brought up (missing target, unsupported front, group selecting DIRECT, cycle)
// the landing node fails to enable; it is never applied without its front, so
// it cannot dial out directly. Disabling a front also disables landings that
// dial through it.

import (
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// ErrChainUnavailable is returned when a landing node's front cannot be
// resolved or brought up.
var ErrChainUnavailable = errors.New("proxy chain front is unavailable")

// chainDependencyMarker marks an egress endpoint as a chain-only dependency.
const chainDependencyMarker = "dependency"

type clashChainFront struct {
	NodeId int
}

// markChainDependencyTx records that nodeId was enabled only as a chain front.
// Its egress endpoint (if registered) is disabled so it is not a bindable exit.
func markChainDependencyTx(tx *gorm.DB, nodeId int) {
	if tx == nil || nodeId <= 0 {
		return
	}
	_ = tx.Model(&EgressEndpoint{}).Where("kind = ? AND source_key = ? AND enabled = ?", EgressEndpointKindMihomoNode, strconv.Itoa(nodeId), true).
		Update("enabled", false).Error
	_ = tx.Where("kind = ? AND source_key = ?", EgressEndpointKindMihomoNode, strconv.Itoa(nodeId)).Attrs(EgressEndpoint{
		Kind: EgressEndpointKindMihomoNode, SourceKey: strconv.Itoa(nodeId), IdentityKey: egressIdentityKey(EgressEndpointKindMihomoNode, strconv.Itoa(nodeId)), Enabled: false,
	}).FirstOrCreate(&EgressEndpoint{}).Error
}

// chainFrontsForEnableTx resolves the front nodes a landing node at id needs,
// in dial order (farthest front first). Already-enabled fronts are included so
// the caller can verify them; missing, unsupported, DIRECT or cyclic chains
// return an error wrapping ErrChainUnavailable.
func chainFrontsForEnableTx(tx *gorm.DB, id int) ([]clashChainFront, error) {
	tx = tx.Session(&gorm.Session{Logger: logger.Discard})
	var node ProxyNode
	if err := tx.First(&node, id).Error; err != nil {
		return nil, err
	}
	var allNodes []ProxyNode
	if err := tx.Where("subscription_id = ?", node.SubscriptionId).Order("id").Find(&allNodes).Error; err != nil {
		return nil, ErrProxyStorage
	}
	var allGroups []EgressGroup
	if err := tx.Where("source_subscription_id = ?", node.SubscriptionId).Order("id").Find(&allGroups).Error; err != nil {
		return nil, ErrProxyStorage
	}
	return resolveChainFronts(&node, allNodes, allGroups, func(group EgressGroup) ([]int, error) {
		var members []EgressGroupMember
		if err := tx.Where("group_id = ?", group.Id).Order("endpoint_id").Find(&members).Error; err != nil {
			return nil, ErrProxyStorage
		}
		if len(members) == 0 {
			return nil, nil
		}
		ids := make([]int, 0, len(members))
		for _, member := range members {
			ids = append(ids, member.EndpointId)
		}
		var endpoints []EgressEndpoint
		if err := tx.Where("id IN ? AND kind = ?", ids, EgressEndpointKindMihomoNode).Find(&endpoints).Error; err != nil {
			return nil, ErrProxyStorage
		}
		nodeIDs := make([]int, 0, len(endpoints))
		for _, endpoint := range endpoints {
			if nodeId, err := strconv.Atoi(endpoint.SourceKey); err == nil {
				nodeIDs = append(nodeIDs, nodeId)
			}
		}
		sort.Ints(nodeIDs)
		return nodeIDs, nil
	})
}

// resolveChainFronts is the pure chain walk. groupMembers returns the node IDs
// of a synced group's concrete members.
func resolveChainFronts(start *ProxyNode, allNodes []ProxyNode, allGroups []EgressGroup, groupMembers func(EgressGroup) ([]int, error)) ([]clashChainFront, error) {
	byName := map[string]*ProxyNode{}
	byID := map[int]*ProxyNode{}
	for i := range allNodes {
		byName[allNodes[i].Name] = &allNodes[i]
		byID[allNodes[i].Id] = &allNodes[i]
	}
	groupByName := map[string]EgressGroup{}
	for _, group := range allGroups {
		groupByName[group.SourceName] = group
	}
	state := map[string]int{}
	fronts := make([]clashChainFront, 0)
	var walkNode func(node *ProxyNode) error
	var walkGroup func(group EgressGroup) error
	walkGroup = func(group EgressGroup) error {
		key := "group:" + strconv.Itoa(group.Id)
		switch state[key] {
		case 1:
			return fmt.Errorf("%w: chain loops back to group %q", ErrChainUnavailable, group.SourceName)
		case 2:
			return nil
		}
		state[key] = 1
		if group.Kind == "select" && (group.Direct || strings.EqualFold(group.Selected, "DIRECT")) {
			return fmt.Errorf("%w: chain group %q selects DIRECT", ErrChainUnavailable, group.SourceName)
		}
		if group.Kind == "select" && group.Selected != "" {
			target, ok := byName[group.Selected]
			if !ok {
				return fmt.Errorf("%w: chain group %q selects an unknown node", ErrChainUnavailable, group.SourceName)
			}
			if err := walkNode(target); err != nil {
				return err
			}
			state[key] = 2
			return nil
		}
		members, err := groupMembers(group)
		if err != nil {
			return err
		}
		if len(members) == 0 {
			return fmt.Errorf("%w: chain group %q has no usable members", ErrChainUnavailable, group.SourceName)
		}
		var lastErr error
		for _, memberID := range members {
			member, ok := byID[memberID]
			if !ok {
				continue
			}
			if err := walkNode(member); err == nil {
				state[key] = 2
				return nil
			} else {
				lastErr = err
			}
		}
		if lastErr == nil {
			lastErr = fmt.Errorf("%w: chain group %q has no usable member", ErrChainUnavailable, group.SourceName)
		}
		return lastErr
	}
	walkNode = func(front *ProxyNode) error {
		if !front.Supported {
			return fmt.Errorf("%w: front node %q is not supported", ErrChainUnavailable, front.Name)
		}
		key := "node:" + front.Name
		switch state[key] {
		case 1:
			return fmt.Errorf("%w: chain loops back to node %q", ErrChainUnavailable, front.Name)
		case 2:
			return nil
		}
		state[key] = 1
		targets, err := nodeDialerTargets(front)
		if err != nil {
			return err
		}
		for _, target := range targets {
			if builtinChainTarget(target) {
				return fmt.Errorf("%w: chain target %q is a built-in target", ErrChainUnavailable, target)
			}
			if group, ok := groupByName[target]; ok {
				if err := walkGroup(group); err != nil {
					return err
				}
				continue
			}
			next, ok := byName[target]
			if !ok {
				return fmt.Errorf("%w: chain target %q does not exist", ErrChainUnavailable, target)
			}
			if err := walkNode(next); err != nil {
				return err
			}
		}
		state[key] = 2
		fronts = append(fronts, clashChainFront{NodeId: front.Id})
		return nil
	}
	targets, err := nodeDialerTargets(start)
	if err != nil {
		return nil, err
	}
	for _, target := range targets {
		if builtinChainTarget(target) {
			return nil, fmt.Errorf("%w: chain target %q is a built-in target", ErrChainUnavailable, target)
		}
		if group, ok := groupByName[target]; ok {
			if err := walkGroup(group); err != nil {
				return nil, err
			}
			continue
		}
		next, ok := byName[target]
		if !ok {
			return nil, fmt.Errorf("%w: chain target %q does not exist", ErrChainUnavailable, target)
		}
		if next.Id == start.Id {
			return nil, fmt.Errorf("%w: chain loops back to node %q", ErrChainUnavailable, target)
		}
		if err := walkNode(next); err != nil {
			return nil, err
		}
	}
	// Drop the landing node itself if a group member walked back to it.
	filtered := fronts[:0]
	for _, front := range fronts {
		if front.NodeId != start.Id {
			filtered = append(filtered, front)
		}
	}
	return filtered, nil
}

func builtinChainTarget(target string) bool {
	switch target {
	case "DIRECT", "REJECT", "REJECT-DROP", "PASS", "COMPATIBLE", "GLOBAL":
		return true
	}
	return false
}

// nodeDialerTargets reads dialer-proxy targets from a stored node config.
func nodeDialerTargets(node *ProxyNode) ([]string, error) {
	if node == nil {
		return nil, ErrProxyInvalid
	}
	plain, err := node.OpenConfig()
	if err != nil {
		return nil, fmt.Errorf("%w: node configuration cannot be read", ErrChainUnavailable)
	}
	defer clear(plain)
	var mapping map[string]any
	if common.Unmarshal(plain, &mapping) != nil || mapping == nil {
		return nil, fmt.Errorf("%w: node configuration cannot be read", ErrChainUnavailable)
	}
	if value, ok := mapping["dialer-proxy"].(string); ok && strings.TrimSpace(value) != "" {
		return []string{strings.TrimSpace(value)}, nil
	}
	return nil, nil
}

// disableDependentLandingsTx disables enabled landing nodes that dial through
// node, so a landing never stays applied after its front goes away.
func disableDependentLandingsTx(tx *gorm.DB, state *proxyMihomoState, node *ProxyNode) ([]int, error) {
	if node == nil || node.SubscriptionId == 0 {
		return nil, nil
	}
	tx = tx.Session(&gorm.Session{Logger: logger.Discard})
	var allNodes []ProxyNode
	if err := tx.Where("subscription_id = ? AND enabled = ?", node.SubscriptionId, true).Order("id").Find(&allNodes).Error; err != nil {
		return nil, ErrProxyStorage
	}
	var allGroups []EgressGroup
	if err := tx.Where("source_subscription_id = ?", node.SubscriptionId).Find(&allGroups).Error; err != nil {
		return nil, ErrProxyStorage
	}
	groupHolds := map[string]bool{}
	for _, group := range allGroups {
		var members []EgressGroupMember
		if err := tx.Where("group_id = ?", group.Id).Find(&members).Error; err != nil {
			return nil, ErrProxyStorage
		}
		for _, member := range members {
			var endpoint EgressEndpoint
			if tx.First(&endpoint, member.EndpointId).Error == nil && endpoint.Kind == EgressEndpointKindMihomoNode && endpoint.SourceKey == strconv.Itoa(node.Id) {
				groupHolds[group.SourceName] = true
			}
		}
	}
	disabled := make([]int, 0)
	for i := range allNodes {
		landing := &allNodes[i]
		if landing.Id == node.Id {
			continue
		}
		targets, err := nodeDialerTargets(landing)
		if err != nil || len(targets) == 0 {
			continue
		}
		hit := false
		for _, target := range targets {
			if target == node.Name || groupHolds[target] {
				hit = true
			}
		}
		if !hit {
			continue
		}
		stillNeeded := false
		if _, err := resolveChainFronts(landing, allNodes, allGroups, func(group EgressGroup) ([]int, error) {
			var members []EgressGroupMember
			if err := tx.Where("group_id = ?", group.Id).Order("endpoint_id").Find(&members).Error; err != nil {
				return nil, ErrProxyStorage
			}
			nodeIDs := make([]int, 0, len(members))
			for _, member := range members {
				var endpoint EgressEndpoint
				if tx.First(&endpoint, member.EndpointId).Error == nil {
					if id, err := strconv.Atoi(endpoint.SourceKey); err == nil {
						nodeIDs = append(nodeIDs, id)
					}
				}
			}
			return nodeIDs, nil
		}); err == nil && state != nil {
			stillNeeded = false
			for _, front := range frontsOfLanding(tx, landing, allNodes) {
				if front.Id != node.Id && front.Enabled {
					stillNeeded = true
				}
			}
		}
		if stillNeeded {
			continue
		}
		var guarded ProxyNode
		if err := tx.First(&guarded, landing.Id).Error; err != nil {
			return nil, ErrProxyStorage
		}
		if _, err := setProxyNodeEnabledTx(tx, state, landing.Id, false); err != nil {
			return nil, err
		}
		disabled = append(disabled, landing.Id)
	}
	return disabled, nil
}

// frontsOfLanding returns the front nodes a landing node dials through.
func frontsOfLanding(tx *gorm.DB, landing *ProxyNode, allNodes []ProxyNode) []ProxyNode {
	targets, err := nodeDialerTargets(landing)
	if err != nil {
		return nil
	}
	byName := map[string]ProxyNode{}
	for _, node := range allNodes {
		byName[node.Name] = node
	}
	fronts := make([]ProxyNode, 0)
	queue := append([]string(nil), targets...)
	visited := map[string]bool{}
	for len(queue) > 0 {
		target := queue[len(queue)-1]
		queue = queue[:len(queue)-1]
		if visited[target] {
			continue
		}
		visited[target] = true
		front, ok := byName[target]
		if !ok {
			continue
		}
		fronts = append(fronts, front)
		next, _ := nodeDialerTargets(&front)
		queue = append(queue, next...)
	}
	return fronts
}
