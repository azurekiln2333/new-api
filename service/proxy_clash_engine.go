package service

import (
	"context"
	"errors"
	"strconv"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
)

// errClashExitUnavailable marks an enabled node or group whose chain or members
// cannot run. It is left out of the configuration, never sent out directly.
var errClashExitUnavailable = errors.New("proxy chain is unavailable")

// clashGroupConfig is the sealed configuration of a group row. Members are the
// resolved node and group names, including the ones providers contributed.
type clashGroupConfig struct {
	Members   []string `json:"members"`
	URL       string   `json:"url,omitempty"`
	Interval  int      `json:"interval,omitempty"`
	Tolerance int      `json:"tolerance,omitempty"`
	Strategy  string   `json:"strategy,omitempty"`
}

// ProxyGroupMembers returns the member names of a group row.
func ProxyGroupMembers(node *model.ProxyNode) ([]string, error) {
	config, err := openClashGroupConfig(node)
	if err != nil {
		return nil, err
	}
	return config.Members, nil
}

// DefaultGroupMembers returns the member each manual group of a subscription
// runs until an administrator picks one, keyed like EgressGroup.SourceNameKey.
// It is the first usable member, as in clashGraph.members.
func DefaultGroupMembers(ctx context.Context, subscriptionID int) (map[string]string, error) {
	groups, err := model.ListProxyNodeGroups(ctx, subscriptionID)
	if err != nil {
		return nil, err
	}
	supported, err := model.SupportedProxyNodeNames(ctx, subscriptionID)
	if err != nil {
		return nil, err
	}
	defaults := make(map[string]string, len(groups))
	for i := range groups {
		if groups[i].Type != "select" {
			continue
		}
		// The engine leaves a group it cannot open empty, so it has no default.
		members, _ := ProxyGroupMembers(&groups[i])
		for _, member := range members {
			if supported[member] && !clashGroupTargetBuiltin(member) {
				defaults[model.EgressGroupNameKey(groups[i].Name)] = member
				break
			}
		}
	}
	return defaults, nil
}

func openClashGroupConfig(node *model.ProxyNode) (*clashGroupConfig, error) {
	plain, err := node.OpenConfig()
	if err != nil {
		return nil, err
	}
	defer clear(plain)
	var config clashGroupConfig
	if common.Unmarshal(plain, &config) != nil {
		return nil, model.ErrProxyStorage
	}
	return &config, nil
}

// mihomoPlanBuilder turns enabled nodes and groups into the proxies and
// proxy-groups of one engine configuration. Fronts and group members are added
// without a listener, so they serve the chain and never become an exit of their
// own. Engine names come from row IDs: equal names in two subscriptions never
// meet.
type mihomoPlanBuilder struct {
	ctx           context.Context
	name          func(id int) string
	subscriptions map[int]*clashPlanScope
	proxies       []map[string]any
	groups        []map[string]any
	emitted       map[string]map[string]any
	groupUDP      map[string]bool
}

type clashPlanScope struct {
	graph    *clashGraph
	rows     map[string]*model.ProxyNode
	mappings map[string]map[string]any
	configs  map[string]*clashGroupConfig
}

func newMihomoPlanBuilder(ctx context.Context, name func(id int) string) *mihomoPlanBuilder {
	return &mihomoPlanBuilder{ctx: ctx, name: name, subscriptions: map[int]*clashPlanScope{},
		proxies: []map[string]any{}, emitted: map[string]map[string]any{}, groupUDP: map[string]bool{}}
}

// exit adds one enabled row and everything it depends on, and returns the
// engine target its listener uses.
func (builder *mihomoPlanBuilder) exit(node *model.ProxyNode) (string, error) {
	if node == nil || !node.Supported {
		return "", ErrManagedProxyUnavailable
	}
	if !model.IsProxyNodeGroupType(node.Type) {
		mapping, err := openClashNodeMapping(node)
		if err != nil {
			return "", err
		}
		if clashMappingDialer(mapping) == "" {
			return builder.emitNode(node, mapping, "", false), nil
		}
	}
	scope, err := builder.scope(node.SubscriptionId)
	if err != nil {
		return "", err
	}
	if scope.graph.unavailable(node.Name, false) != "" {
		return "", errClashExitUnavailable
	}
	return builder.target(scope, node.Name, false, false), nil
}

func (builder *mihomoPlanBuilder) scope(subscriptionID int) (*clashPlanScope, error) {
	if scope, ok := builder.subscriptions[subscriptionID]; ok {
		return scope, nil
	}
	rows, choices, err := model.GetProxySubscriptionPlan(builder.ctx, subscriptionID)
	if err != nil {
		return nil, err
	}
	scope := &clashPlanScope{rows: make(map[string]*model.ProxyNode, len(rows)), mappings: map[string]map[string]any{}, configs: map[string]*clashGroupConfig{}}
	entries := make(map[string]*clashGraphEntry, len(rows))
	for i := range rows {
		row := &rows[i]
		entry := &clashGraphEntry{kind: row.Type, group: model.IsProxyNodeGroupType(row.Type)}
		scope.rows[row.Name], entries[row.Name] = row, entry
		if entry.group {
			config, err := openClashGroupConfig(row)
			if err != nil {
				entry.reason = clashReasonGroupEmpty
				continue
			}
			scope.configs[row.Name] = config
			entry.members, entry.choice = config.Members, choices[row.Name]
			continue
		}
		if !row.Supported {
			entry.reason = clashReasonFrontUnusable
			continue
		}
		mapping, err := openClashNodeMapping(row)
		if err != nil {
			entry.reason = clashReasonFrontUnusable
			continue
		}
		scope.mappings[row.Name], entry.dialer = mapping, clashMappingDialer(mapping)
	}
	scope.graph = newClashGraph(entries)
	builder.subscriptions[subscriptionID] = scope
	return scope, nil
}

// target adds a usable node or group and returns its engine name. front picks
// the member set a group uses when another entry dials through it; carriesUDP
// marks everything on the way to a landing node.
func (builder *mihomoPlanBuilder) target(scope *clashPlanScope, name string, front, carriesUDP bool) string {
	if name == clashDirectTarget {
		return clashDirectTarget
	}
	row, entry := scope.rows[name], scope.graph.entries[name]
	if !entry.group {
		dialer := ""
		if entry.dialer != "" {
			dialer = builder.target(scope, entry.dialer, true, true)
		}
		return builder.emitNode(row, scope.mappings[name], dialer, carriesUDP)
	}
	members, _ := scope.graph.members(name, front)
	if entry.kind == "select" {
		// A select group is its one chosen member.
		return builder.target(scope, members[0], false, carriesUDP)
	}
	engineName := builder.name(row.Id)
	if front {
		if all, _ := scope.graph.members(name, false); len(all) != len(members) {
			engineName += "-front"
		}
	}
	if _, ok := builder.emitted[engineName]; ok {
		if carriesUDP && !builder.groupUDP[engineName] {
			builder.groupUDP[engineName] = true
			for _, member := range members {
				builder.target(scope, member, false, true)
			}
		}
		return engineName
	}
	builder.groupUDP[engineName] = carriesUDP
	config := scope.configs[name]
	definition := map[string]any{"name": engineName, "type": entry.kind}
	builder.emitted[engineName] = definition
	targets := make([]string, 0, len(members))
	seen := make(map[string]bool, len(members))
	for _, member := range members {
		if target := builder.target(scope, member, false, carriesUDP); !seen[target] {
			seen[target] = true
			targets = append(targets, target)
		}
	}
	definition["proxies"] = targets
	if config.URL != "" {
		definition["url"] = config.URL
	}
	if config.Interval > 0 {
		definition["interval"] = config.Interval
	}
	if config.Tolerance > 0 && entry.kind == "url-test" {
		definition["tolerance"] = config.Tolerance
	}
	if config.Strategy != "" && entry.kind == "load-balance" {
		definition["strategy"] = config.Strategy
	}
	builder.groups = append(builder.groups, definition)
	return engineName
}

// emitNode adds one proxy. Listeners carry TCP only, so an exit drops the UDP
// flag; a front keeps it because QUIC landing nodes reach their server over it.
func (builder *mihomoPlanBuilder) emitNode(node *model.ProxyNode, mapping map[string]any, dialer string, carriesUDP bool) string {
	name := builder.name(node.Id)
	proxy, ok := builder.emitted[name]
	if !ok {
		proxy = make(map[string]any, len(mapping)+1)
		for key, value := range mapping {
			if key != "udp" && key != "dialer-proxy" {
				proxy[key] = value
			}
		}
		proxy["name"], proxy["server"], proxy["port"], proxy["type"] = name, node.Server, node.Port, node.Type
		if dialer != "" && dialer != clashDirectTarget {
			proxy["dialer-proxy"] = dialer
		}
		builder.emitted[name] = proxy
		builder.proxies = append(builder.proxies, proxy)
	}
	if udp, present := mapping["udp"]; present && carriesUDP {
		proxy["udp"] = udp
	}
	return name
}

func openClashNodeMapping(node *model.ProxyNode) (map[string]any, error) {
	plain, err := node.OpenConfig()
	if err != nil {
		return nil, err
	}
	defer clear(plain)
	var mapping map[string]any
	if common.Unmarshal(plain, &mapping) != nil || mapping == nil || ClashNodeUnsupportedReason(mapping) != "" {
		return nil, ErrManagedProxyUnavailable
	}
	return mapping, nil
}

func localMihomoNodeName(id int) string { return "local-node-" + strconv.Itoa(id) }
