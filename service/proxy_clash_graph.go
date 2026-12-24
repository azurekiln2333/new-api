package service

import (
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/model"
)

// Reasons shown next to a node or group that cannot run. They never quote names
// or values from the subscription.
const (
	clashReasonLoop          = "Proxy chain loops back to the node"
	clashReasonTargetMissing = "Proxy chain target does not exist"
	clashReasonTargetBuiltin = "Proxy chain target is not a supported target"
	clashReasonFrontUnusable = "Proxy chain front is not usable"
	clashReasonGroupLoop     = "Group reference cycle"
	clashReasonGroupEmpty    = "Group has no usable members"
	clashReasonGroupKind     = "Unsupported proxy group type"
	clashReasonGroupChoice   = "The selected group member is not usable"
)

const clashDirectTarget = "DIRECT"

// clashGraphEntry is one node or group of a subscription. Names are unique in a
// subscription across both kinds.
type clashGraphEntry struct {
	kind    string
	group   bool
	reason  string
	dialer  string
	members []string
	// choice is the member an administrator picked for a select group.
	choice string
}

// clashGraph answers which nodes and groups of one subscription can run and
// which members a group may use. A group used as a front leaves out every
// member that itself dials through that group, so a landing node listed in its
// own front group never dials through itself. The remaining graph has no loop.
type clashGraph struct {
	entries map[string]*clashGraphEntry
	reached map[string]map[string]bool
	reverse map[string][]string
	verdict map[string]string
	walking map[string]bool
}

func newClashGraph(entries map[string]*clashGraphEntry) *clashGraph {
	graph := &clashGraph{entries: entries, reached: map[string]map[string]bool{}, reverse: map[string][]string{},
		verdict: map[string]string{}, walking: map[string]bool{}}
	for name, entry := range entries {
		if entry.dialer != "" {
			graph.reverse[entry.dialer] = append(graph.reverse[entry.dialer], name)
		}
		for _, member := range entry.members {
			graph.reverse[member] = append(graph.reverse[member], name)
		}
	}
	for name, entry := range entries {
		if entry.group && entry.reason == "" && graph.groupNestsItself(name) {
			entry.reason = clashReasonGroupLoop
		}
	}
	return graph
}

func (graph *clashGraph) groupNestsItself(name string) bool {
	seen := map[string]bool{}
	pending := []string{name}
	for len(pending) > 0 {
		current := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		for _, member := range graph.entries[current].members {
			next := graph.entries[member]
			if next == nil || !next.group {
				continue
			}
			if member == name {
				return true
			}
			if !seen[member] {
				seen[member] = true
				pending = append(pending, member)
			}
		}
	}
	return false
}

// reaches lists every entry whose traffic can end up passing through name.
func (graph *clashGraph) reaches(name string) map[string]bool {
	if known, ok := graph.reached[name]; ok {
		return known
	}
	seen := map[string]bool{name: true}
	pending := []string{name}
	for len(pending) > 0 {
		current := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		for _, source := range graph.reverse[current] {
			if !seen[source] {
				seen[source] = true
				pending = append(pending, source)
			}
		}
	}
	graph.reached[name] = seen
	return seen
}

// unavailable returns why name cannot run, or "" when it can.
func (graph *clashGraph) unavailable(name string, front bool) string {
	entry := graph.entries[name]
	if entry == nil {
		return clashReasonTargetMissing
	}
	if entry.reason != "" {
		return entry.reason
	}
	key := name
	if front && entry.group {
		key = "\x00" + name
	}
	if reason, ok := graph.verdict[key]; ok {
		return reason
	}
	if graph.walking[key] {
		return clashReasonLoop
	}
	graph.walking[key] = true
	reason := ""
	if entry.group {
		_, reason = graph.members(name, front)
	} else {
		reason = graph.dialerUnavailable(entry.dialer)
	}
	delete(graph.walking, key)
	graph.verdict[key] = reason
	return reason
}

func (graph *clashGraph) dialerUnavailable(dialer string) string {
	if dialer == "" {
		return ""
	}
	if clashGroupTargetBuiltin(dialer) {
		return clashReasonTargetBuiltin
	}
	target := graph.entries[dialer]
	if target == nil {
		return clashReasonTargetMissing
	}
	switch reason := graph.unavailable(dialer, true); {
	case reason == "", reason == clashReasonLoop, reason == clashReasonGroupChoice:
		return reason
	case target.group && slices.ContainsFunc(target.members, func(member string) bool {
		return graph.entries[member] != nil && graph.entries[member].reason == "" && graph.reaches(dialer)[member]
	}):
		// Every otherwise usable member dials through the group it belongs to.
		return clashReasonLoop
	default:
		return clashReasonFrontUnusable
	}
}

// members returns the members a group runs with, in source order. A select
// group runs with exactly one: the picked member, or the first usable one.
// DIRECT is used only when an administrator picked it.
func (graph *clashGraph) members(name string, front bool) ([]string, string) {
	entry := graph.entries[name]
	isSelect := entry.kind == "select"
	if isSelect && entry.choice == clashDirectTarget {
		return []string{clashDirectTarget}, ""
	}
	var looping map[string]bool
	if front {
		looping = graph.reaches(name)
	}
	usable := make([]string, 0, len(entry.members))
	for _, member := range entry.members {
		if looping[member] || clashGroupTargetBuiltin(member) || isSelect && entry.choice != "" && entry.choice != member || graph.unavailable(member, false) != "" {
			continue
		}
		usable = append(usable, member)
		if isSelect {
			break
		}
	}
	if len(usable) == 0 {
		if isSelect && entry.choice != "" {
			return nil, clashReasonGroupChoice
		}
		return nil, clashReasonGroupEmpty
	}
	return usable, ""
}

func clashGroupSupportedKind(kind string) string {
	kind = strings.ToLower(strings.TrimSpace(kind))
	if model.IsProxyNodeGroupType(kind) {
		return kind
	}
	return ""
}

// clashGroupTargetBuiltin reports the built-in targets Clash allows by name.
func clashGroupTargetBuiltin(member string) bool {
	switch member {
	case clashDirectTarget, "REJECT", "REJECT-DROP", "PASS", "COMPATIBLE", "GLOBAL":
		return true
	}
	return false
}
