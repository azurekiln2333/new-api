package service

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/google/uuid"
	"gopkg.in/yaml.v3"
	"gorm.io/gorm"
)

var ErrClashSubscriptionInvalid = errors.New("Invalid Clash subscription")

const clashSubscriptionLimit = 5 << 20

type ClashProxyGroup struct {
	Name    string   `json:"name" yaml:"name"`
	Type    string   `json:"type" yaml:"type"`
	Proxies []string `json:"proxies" yaml:"proxies"`
	Use     []string `json:"use,omitempty" yaml:"use,omitempty"`
	// IncludeAllProviders and IncludeAll pull every provider node into the group.
	IncludeAllProviders bool `json:"include_all_providers,omitempty" yaml:"include-all-providers,omitempty"`
	IncludeAll          bool `json:"include_all,omitempty" yaml:"include-all,omitempty"`
}

// ClashProviderConfig keeps the provider fields needed to expand its nodes.
// Credentials stay in the encrypted node rows, not here.
type ClashProviderConfig struct {
	Name           string `json:"name" yaml:"name"`
	Type           string `json:"type" yaml:"type"`
	URL            string `json:"url,omitempty" yaml:"url,omitempty"`
	Path           string `json:"path,omitempty" yaml:"path,omitempty"`
	Proxy          string `json:"proxy,omitempty" yaml:"proxy,omitempty"`
	OverrideDialer string `json:"override_dialer_proxy,omitempty" yaml:"override_dialer_proxy,omitempty"`
	NeedUpload     bool   `json:"need_upload,omitempty" yaml:"need_upload,omitempty"`
	Filter         string `json:"filter,omitempty" yaml:"filter,omitempty"`
	ExcludeFilter  string `json:"exclude_filter,omitempty" yaml:"exclude_filter,omitempty"`
	Skipped        string `json:"skipped,omitempty" yaml:"skipped,omitempty"`
}

type ClashSubscription struct {
	Nodes  []model.ProxyNodeInput
	Groups []ClashProxyGroup
	// Providers are the parsed provider declarations (for the catalog); the
	// fetched node lists live in ImportClashSubscription's provider records.
	Providers    []ClashProviderConfig
	NodeProvider map[string]string
	// Skipped counts placeholder entries such as type: direct.
	Skipped int
}

type ClashSubscriptionImport struct {
	SubscriptionID int
	Name           string
	Source         string
	URL            string
	Data           []byte
	// GroupSelection limits syncing to the chosen source group names; nil
	// selects every group.
	GroupSelection []string
}

type ClashUnsupportedNode struct {
	Name   string `json:"name"`
	Type   string `json:"type"`
	Reason string `json:"reason,omitempty"`
}

type ClashImportResult struct {
	SubscriptionID int                       `json:"subscription_id"`
	Created        int                       `json:"created"`
	Updated        int                       `json:"updated"`
	Unsupported    []ClashUnsupportedNode    `json:"unsupported"`
	Catalog        *ClashSubscriptionCatalog `json:"catalog"`
	// GroupPlan describes the egress groups this import creates or syncs; it is
	// also the preview the import dialog shows before committing.
	GroupPlan []ClashGroupPlanEntry `json:"group_plan"`
	// GroupsCreated, GroupsUpdated and GroupsSkipped summarize GroupPlan.
	GroupsCreated     int                     `json:"groups_created"`
	GroupsUpdated     int                     `json:"groups_updated"`
	GroupsSkipped     int                     `json:"groups_skipped"`
	GroupsBound       int                     `json:"groups_bound"`
	UnsupportedGroups []ClashUnsupportedGroup `json:"unsupported_groups"`
}

// ClashUnsupportedGroup reports a source group skipped during import.
type ClashUnsupportedGroup struct {
	Name   string `json:"name"`
	Reason string `json:"reason"`
}

// ClashGroupPlanEntry is one egress group the import will create or sync.
type ClashGroupPlanEntry struct {
	Name        string   `json:"name"`
	Source      string   `json:"source_name"`
	Type        string   `json:"type"`
	Kind        string   `json:"kind"`
	Members     int      `json:"members"`
	MemberNames []string `json:"-"`
	Exists      bool     `json:"exists"`
	Renamed     bool     `json:"renamed"`
	Selected    bool     `json:"selected"`
	Bound       bool     `json:"bound"`
}

// ClashGroupPreview is the dry-run response of an import preview. It never
// carries node credentials or the full YAML.
type ClashGroupPreview struct {
	Nodes             int                       `json:"nodes"`
	Unsupported       []ClashUnsupportedNode    `json:"unsupported"`
	GroupPlan         []ClashGroupPlanEntry     `json:"group_plan"`
	UnsupportedGroups []ClashUnsupportedGroup   `json:"unsupported_groups"`
	Catalog           *ClashSubscriptionCatalog `json:"catalog"`
}

// ParseClashSubscription retains the entire per-node mapping but only the
// display-safe group vocabulary. It never returns YAML parser errors: those
// include snippets of subscription credentials. Aliases/merge keys and extra
// documents are rejected before map decoding to bound expansion and ambiguity.
func ParseClashSubscription(data []byte) (*ClashSubscription, error) {
	if len(data) == 0 || len(data) > clashSubscriptionLimit {
		return nil, ErrClashSubscriptionInvalid
	}
	decoder := yaml.NewDecoder(strings.NewReader(string(data)))
	var document yaml.Node
	if decoder.Decode(&document) != nil || len(document.Content) != 1 || document.Content[0].Kind != yaml.MappingNode {
		return nil, ErrClashSubscriptionInvalid
	}
	var extra yaml.Node
	if decoder.Decode(&extra) != io.EOF {
		return nil, ErrClashSubscriptionInvalid
	}
	pending := []struct {
		node  *yaml.Node
		depth int
	}{{document.Content[0], 0}}
	count := 0
	for len(pending) > 0 {
		entry := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		count++
		if count > 100000 || entry.depth > 32 || entry.node.Kind == yaml.AliasNode {
			return nil, ErrClashSubscriptionInvalid
		}
		if entry.node.Kind == yaml.MappingNode {
			keys := map[string]bool{}
			for i := 0; i < len(entry.node.Content); i += 2 {
				key := entry.node.Content[i]
				if key.Kind != yaml.ScalarNode || key.Tag != "!!str" || keys[key.Value] || key.Value == "<<" {
					return nil, ErrClashSubscriptionInvalid
				}
				keys[key.Value] = true
			}
		}
		for _, child := range entry.node.Content {
			pending = append(pending, struct {
				node  *yaml.Node
				depth int
			}{child, entry.depth + 1})
		}
	}
	var root struct {
		Proxies   []map[string]any `yaml:"proxies"`
		Groups    []map[string]any `yaml:"proxy-groups"`
		Providers yaml.Node       `yaml:"proxy-providers"`
	}
	if document.Content[0].Decode(&root) != nil || root.Proxies == nil || len(root.Proxies) > 2000 || len(root.Groups) > 500 {
		return nil, ErrClashSubscriptionInvalid
	}
	providersNode := &root.Providers
	if providersNode.Kind == yaml.DocumentNode && len(providersNode.Content) == 1 {
		providersNode = providersNode.Content[0]
	}
	if providersNode.Kind != 0 && providersNode.Kind != yaml.MappingNode || len(providersNode.Content)/2 > 500 {
		return nil, ErrClashSubscriptionInvalid
	}
	providerEntries := make([]map[string]any, 0)
	rootProviders := map[string]map[string]any{}
	providerOrder := make([]string, 0)
	if providersNode.Kind == yaml.MappingNode {
		for i := 0; i+1 < len(providersNode.Content); i += 2 {
			providerName := providersNode.Content[i].Value
			var mapping map[string]any
			if providersNode.Content[i+1].Decode(&mapping) != nil {
				return nil, ErrClashSubscriptionInvalid
			}
			if mapping == nil {
				mapping = map[string]any{}
			}
			entry := make(map[string]any, len(mapping)+1)
			for key, value := range mapping {
				entry[key] = value
			}
			entry["name"] = providerName
			providerEntries = append(providerEntries, entry)
			rootProviders[providerName] = mapping
			providerOrder = append(providerOrder, providerName)
		}
	}
	groups := make([]ClashProxyGroup, 0, len(root.Groups))
	for _, mapping := range root.Groups {
		name, nameOK := mapping["name"].(string)
		kind, typeOK := mapping["type"].(string)
		if !nameOK || !typeOK || name == "" || kind == "" || len(kind) > 32 || utf8.RuneCountInString(name) > 255 || utf8.RuneCountInString(kind) > 255 || !utf8.ValidString(name+kind) || strings.ContainsFunc(name+kind, unicode.IsControl) {
			return nil, ErrClashSubscriptionInvalid
		}
		group := ClashProxyGroup{Name: name, Type: kind, Proxies: []string{}}
		if flag, ok := mapping["include-all-providers"].(bool); ok {
			group.IncludeAllProviders = flag
		}
		if flag, ok := mapping["include-all"].(bool); ok {
			group.IncludeAll = flag
		}
		if raw, present := mapping["use"]; present {
			items, ok := raw.([]any)
			if !ok || len(items) > 200 {
				return nil, ErrClashSubscriptionInvalid
			}
			for _, item := range items {
				providerName, ok := item.(string)
				if !ok || !utf8.ValidString(providerName) || len(providerName) > 128 || strings.ContainsFunc(providerName, unicode.IsControl) {
					return nil, ErrClashSubscriptionInvalid
				}
				group.Use = append(group.Use, providerName)
			}
		}
		if raw, present := mapping["proxies"]; present {
			items, ok := raw.([]any)
			if !ok || len(items) > 2000 {
				return nil, ErrClashSubscriptionInvalid
			}
			for _, item := range items {
				member, ok := item.(string)
				if !ok || member == "" || utf8.RuneCountInString(member) > 255 || !utf8.ValidString(member) || strings.ContainsFunc(member, unicode.IsControl) {
					return nil, ErrClashSubscriptionInvalid
				}
				group.Proxies = append(group.Proxies, member)
			}
		}
		groups = append(groups, group)
	}
	parsed := &ClashSubscription{Nodes: make([]model.ProxyNodeInput, 0, len(root.Proxies)), Groups: groups, Providers: make([]ClashProviderConfig, 0, len(rootProviders)), NodeProvider: map[string]string{}}
	if root.Proxies == nil {
		root.Proxies = []map[string]any{}
	}
	providerNames := make(map[string]bool, len(rootProviders))
	providerTypes := make(map[string]string, len(rootProviders))
	for _, providerName := range providerOrder {
		mapping := rootProviders[providerName]
		kind, _ := mapping["type"].(string)
		if providerName == "" || kind != "http" && kind != "file" || utf8.RuneCountInString(providerName) > 254 || providerNames[providerName] || !utf8.ValidString(providerName) || strings.ContainsFunc(providerName, unicode.IsControl) {
			return nil, ErrClashSubscriptionInvalid
		}
		providerNames[providerName] = true
		providerTypes[providerName] = kind
	}
	groupNames := make(map[string]bool, len(groups))
	names := make(map[string]bool, len(root.Proxies)+len(root.Groups))
	for _, group := range groups {
		groupNames[group.Name] = true
	}
	dialerTargets := map[string][]string{}
	for _, mapping := range root.Proxies {
		name, nameOK := mapping["name"].(string)
		kind, typeOK := mapping["type"].(string)
		if !nameOK || !typeOK || name == "" || kind == "" || !utf8.ValidString(name+kind) || utf8.RuneCountInString(name) > 255 || len(kind) > 32 || names[name] || groupNames[name] || strings.ContainsFunc(name+kind, unicode.IsControl) {
			return nil, ErrClashSubscriptionInvalid
		}
		names[name] = true
		if strings.EqualFold(kind, "direct") {
			parsed.Skipped++
			continue
		}
		server, _ := mapping["server"].(string)
		port := 0
		if raw, present := mapping["port"]; present {
			switch value := raw.(type) {
			case int:
				port = value
			case string:
				var err error
				port, err = strconv.Atoi(value)
				if err != nil {
					return nil, ErrClashSubscriptionInvalid
				}
			default:
				return nil, ErrClashSubscriptionInvalid
			}
			if port < 1 || port > 65535 {
				return nil, ErrClashSubscriptionInvalid
			}
		}
		if len(server) > 255 || strings.ContainsFunc(server, unicode.IsControl) {
			return nil, ErrClashSubscriptionInvalid
		}
		reason := ClashNodeUnsupportedReason(mapping)
		supported := reason == ""
		providerOf := ""
		if providerName, ok := mapping["provider"].(string); ok && providerNames[providerName] {
			providerOf = providerName
			if providerTypes[providerName] == "http" {
				supported, reason = true, ""
			}
		}
		if supported && providerOf == "" && (server == "" || port == 0) {
			return nil, ErrClashSubscriptionInvalid
		}
		config, err := common.Marshal(mapping)
		if err != nil || len(config) > 40000 {
			return nil, ErrClashSubscriptionInvalid
		}
		node := model.ProxyNodeInput{Name: name, Type: kind, Server: server, Port: port, Config: config, Supported: supported, UnsupportedReason: reason}
		parsed.Nodes = append(parsed.Nodes, node)
		dialerTargets[name] = clashMappingDialers(mapping)
	}
	for _, group := range groups {
		for _, member := range group.Proxies {
			if !names[member] && !groupNames[member] && !clashGroupTargetBuiltin(member) {
				return nil, ErrClashSubscriptionInvalid
			}
		}
		for _, provider := range group.Use {
			if !providerNames[provider] {
				return nil, ErrClashSubscriptionInvalid
			}
		}
	}

	// A dialer-proxy target that does not exist or a chain that loops back
	// marks only that node unsupported, with the reason, instead of failing the
	// import.
	// A provider override dialer-proxy becomes the node's chain target so
	// provider nodes take part in the same cycle check.
	providerOf := map[string]string{}
	for _, node := range parsed.Nodes {
		if providerName := clashesProviderOf(node.Config); providerName != "" {
			providerOf[node.Name] = providerName
		}
	}
	providerOverride := map[string]bool{}
	for _, mapping := range root.Proxies {
		name, _ := mapping["name"].(string)
		if providerName, ok := providerOf[name]; ok {
			if dialer := providerDialerOf(rootProviders[providerName]); dialer != "" {
				dialerTargets[name] = append([]string{dialer}, dialerTargets[name]...)
				providerOverride[name] = true
			}
		}
	}
	// A dialer-proxy target that does not exist or a chain that loops back
	// marks only that node unsupported, with the reason, instead of failing the
	// import. The chain walk also treats a group's member node as reachable.
	groupMembers := map[string][]string{}
	for _, group := range groups {
		groupMembers[group.Name] = append(groupMembers[group.Name], group.Proxies...)
	}
	// A chain through a group whose selected member is unknown takes the
	// group's first literal node member as its front, matching mihomo's
	// default selection.
	groupSelected := map[string]string{}
	for _, mapping := range root.Groups {
		name, _ := mapping["name"].(string)
		selected, _ := mapping["selected"].(string)
		groupSelected[name] = selected
	}
	for i := range parsed.Nodes {
		node := &parsed.Nodes[i]
		if !node.Supported {
			continue
		}
		if reason := clashNodeDialerFailure(node.Name, dialerTargets, names, groupNames, groupMembers, groupSelected, providerOverride[node.Name]); reason != "" {
			node.Supported, node.UnsupportedReason = false, reason
		}
	}
	if _, err := parseClashProviders(context.Background(), providerEntries, names, groupNames); err != nil {
		return nil, err
	}
	parsed.NodeProvider = map[string]string{}
	// Providers keep the declaration order of the source YAML so the
	// catalog and import preview are deterministic across runs.
	for _, providerName := range providerOrder {
		mapping := rootProviders[providerName]
		config := ClashProviderConfig{Name: providerName, Type: providerTypes[providerName], NeedUpload: providerTypes[providerName] == "file"}
		config.URL, _ = mapping["url"].(string)
		config.Path, _ = mapping["path"].(string)
		config.Proxy, _ = mapping["proxy"].(string)
		config.Filter, _ = mapping["filter"].(string)
		config.ExcludeFilter, _ = mapping["exclude-filter"].(string)
		if override, ok := mapping["override"].(map[string]any); ok {
			config.OverrideDialer, _ = override["dialer-proxy"].(string)
		}
		if storedDialer, ok := mapping["dialer-proxy"].(string); ok && config.OverrideDialer == "" {
			config.OverrideDialer = storedDialer
		}
		parsed.Providers = append(parsed.Providers, config)
	}
	for _, node := range parsed.Nodes {
		if providerOf := clashesProviderOf(node.Config); providerOf != "" {
			parsed.NodeProvider[node.Name] = providerOf
		}
	}
	return parsed, nil
}

// clashesProviderOf is the local name of the stored-provider lookup.
func clashesProviderOf(config []byte) string {
	var mapping map[string]any
	if len(config) == 0 || common.Unmarshal(config, &mapping) != nil {
		return ""
	}
	provider, _ := mapping["provider"].(string)
	return provider
}

// clashGroupTargetBuiltin reports the built-in group members Clash allows.
func clashGroupTargetBuiltin(member string) bool {
	switch member {
	case "DIRECT", "REJECT", "REJECT-DROP", "PASS", "COMPATIBLE", "GLOBAL":
		return true
	}
	return false
}

// providerDialerOf reads a provider declaration's override dialer-proxy.
func providerDialerOf(mapping map[string]any) string {
	if override, ok := mapping["override"].(map[string]any); ok {
		if dialer, ok := override["dialer-proxy"].(string); ok && validClashTarget(dialer) {
			return dialer
		}
	}
	if dialer, ok := mapping["dialer-proxy"].(string); ok && validClashTarget(dialer) {
		return dialer
	}
	return ""
}

// clashNodeDialerFailure validates a node's dialer-proxy chain after the
// subscription's names are known. A missing target or self reference marks
// only that node unsupported; the import still succeeds. A chain that walks
// through nodes and loops back to the node, or into a group whose members
// reach the node again, is a cycle on every node of that cycle.
// clashNodeDialerFailure validates a node's dialer-proxy chain after the
// subscription's names are known. A chain that walks through nodes and groups
// and returns to the node is a cycle on every node of that cycle.
func clashNodeDialerFailure(nodeName string, dialerTargets map[string][]string, nodeNames, groupNames map[string]bool, groupMembers map[string][]string, groupSelected map[string]string, providerOverride bool) string {
	targets := dialerTargets[nodeName]
	if len(targets) == 0 {
		return ""
	}
	for _, target := range targets {
		if target == nodeName {
			return "Proxy chain loops back to the node"
		}
		if clashBuiltinTargets[target] {
			return "Proxy chain target is not a supported target"
		}
		if !nodeNames[target] && !groupNames[target] {
			return "Proxy chain target does not exist"
		}
	}
	// A provider override whose own group contains the provider node is a
	// cycle: the provider node would have to start behind itself.
	if providerOverride {
		for _, target := range targets {
			for _, member := range groupMembers[target] {
				if member == nodeName {
					return "Proxy chain loops back to the node"
				}
			}
		}
	}
	directGroup := map[string]bool{}
	for _, target := range targets {
		if groupNames[target] {
			directGroup[target] = true
		}
	}
	visited := map[string]bool{}
	pending := append([]string{}, targets...)
	for len(pending) > 0 {
		current := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		if current == nodeName {
			return "Proxy chain loops back to the node"
		}
		if visited[current] {
			continue
		}
		visited[current] = true
		for _, next := range dialerTargets[current] {
			pending = append(pending, next)
		}
		if groupNames[current] {
			fronts := groupMembers[current]
			if selected := groupSelected[current]; selected != "" && nodeNames[selected] {
				fronts = []string{selected}
			}
			for _, member := range fronts {
				if clashBuiltinTargets[member] {
					// DIRECT never becomes a dialer.
					continue
				}
				if member == nodeName {
					// A chain that walks back through a nested group to the
					// landing node is a cycle. The direct group a node names
					// as its dialer may list the node itself as a sibling
					// member; that sibling is not the chain.
					if providerOverride || !directGroup[current] {
						return "Proxy chain loops back to the node"
					}
					continue
				}
				if nodeNames[member] || groupNames[member] {
					pending = append(pending, member)
				}
			}
		}
	}
	return ""
}

// ClashNodeUnsupportedReason validates a node mapping before it is handed to
// managed mihomo. Full source mappings remain encrypted for backup; unsupported
// credentials and file access never run. The sync path repeats this check on
// decrypted persisted input. Fields that do not apply to the selected protocol
// are ignored, matching mihomo; skip-cert-verify: true stays unsupported.
func ClashNodeUnsupportedReason(mapping map[string]any) string {
	kind, _ := mapping["type"].(string)
	switch kind {
	case "ss", "vmess", "vless", "trojan", "hysteria2", "hysteria", "tuic", "ssr", "anytls", "http", "socks5":
	default:
		return "Unsupported proxy node type"
	}
	for key, value := range mapping {
		if key == "ca" || key == "ca-str" || strings.Contains(strings.ToLower(key), "file") || strings.Contains(strings.ToLower(key), "path") || strings.Contains(strings.ToLower(key), "cert") && key != "skip-cert-verify" {
			if text, ok := value.(string); ok && text != "" {
				return "Unsupported proxy node configuration"
			}
		}
	}
	// Recognized fields still get their value checks below; unknown or
	// inapplicable fields are ignored.
	for _, key := range []string{"udp", "tfo", "mptcp", "tls", "skip-cert-verify", "udp-over-tcp", "global-padding", "authenticated-length", "disable-sni", "reduce-rtt", "fast-open", "disable-mtu-discovery"} {
		if value, present := mapping[key]; present {
			flag, ok := value.(bool)
			if !ok {
				return "Unsupported proxy node configuration"
			}
			if key == "skip-cert-verify" && flag {
				return "该节点关闭了证书校验"
			}
		}
	}
	for _, key := range []string{"password", "username", "uuid", "cipher", "network", "servername", "sni", "client-fingerprint", "fingerprint", "ip-version", "flow", "packet-encoding", "obfs", "obfs-password", "ports", "auth-str", "obfs-param", "protocol", "protocol-param", "token", "ip", "ec", "handshake-mode", "congestion-controller", "dialer-proxy", "ca", "ca-str", "up-speed", "down-speed", "idle-session-check-interval", "idle-session-timeout", "min-idle-session", "heartbeat-interval", "request-timeout", "max-udp-relay-packet-size"} {
		if value, present := mapping[key]; present {
			text, ok := value.(string)
			if !ok || len(text) > 8192 || strings.ContainsFunc(text, unicode.IsControl) {
				return "Unsupported proxy node configuration"
			}
		}
	}
	for _, key := range []string{"recv-window-conn", "recv-window", "up", "down", "hop-interval"} {
		if value, present := mapping[key]; present {
			if _, intOK := value.(int); intOK {
				continue
			}
			if number, floatOK := value.(float64); floatOK && number == math.Trunc(number) {
				continue
			}
			return "Unsupported proxy node configuration"
		}
	}
	password, _ := mapping["password"].(string)
	if (kind == "ss" || kind == "trojan" || kind == "hysteria2" || kind == "ssr" || kind == "anytls") && password == "" {
		return "Incomplete proxy node credentials"
	}
	if kind == "hysteria" {
		auth, _ := mapping["auth-str"].(string)
		if auth == "" && password == "" {
			return "Incomplete proxy node credentials"
		}
	}
	if kind == "socks5" {
		username, _ := mapping["username"].(string)
		if len(username) > 255 || len(password) > 255 {
			return "Unsupported proxy node configuration"
		}
	}
	if kind == "vmess" || kind == "vless" {
		identifier, _ := mapping["uuid"].(string)
		if _, err := uuid.Parse(identifier); err != nil {
			return "Incomplete proxy node credentials"
		}
	}
	if kind == "tuic" {
		identifier, _ := mapping["uuid"].(string)
		token, _ := mapping["token"].(string)
		if (identifier == "" && token == "") || identifier != "" && uuid.Validate(identifier) != nil {
			return "Incomplete proxy node credentials"
		}
	}
	if kind == "ss" || kind == "ssr" {
		cipher, _ := mapping["cipher"].(string)
		switch cipher {
		case "aes-128-gcm", "aes-192-gcm", "aes-256-gcm", "chacha20-ietf-poly1305", "xchacha20-ietf-poly1305":
		case "aes-128-cfb", "aes-192-cfb", "aes-256-cfb", "aes-128-ctr", "aes-192-ctr", "aes-256-ctr", "rc4-md5", "chacha20-ietf", "xchacha20", "chacha20", "none", "table", "dummy", "aes-128-gcm-siv", "aes-256-gcm-siv":
			if kind == "ss" {
				return "Unsupported proxy node configuration"
			}
		default:
			return "Unsupported proxy node configuration"
		}
	}
	if kind == "ssr" {
		protocol, _ := mapping["protocol"].(string)
		obfs, _ := mapping["obfs"].(string)
		switch protocol {
		case "", "origin", "auth_aes128_md5", "auth_aes128_sha1", "auth_chain_a", "auth_chain_b", "auth_chain_c", "auth_chain_d", "auth_chain_e", "auth_chain_f":
		default:
			return "Unsupported proxy node configuration"
		}
		switch obfs {
		case "", "plain", "http_simple", "http_post", "random_head", "tls1.2_ticket_auth", "tls1.2_ticket_fastauth":
		default:
			return "Unsupported proxy node configuration"
		}
	}
	if kind == "vmess" {
		if value, present := mapping["alterId"]; present {
			var number int
			switch value := value.(type) {
			case int:
				number = value
			case float64:
				// Persisted node JSON is decoded again at sync time.
				if math.IsNaN(value) || math.IsInf(value, 0) || value != math.Trunc(value) || value < 0 || value > 65535 {
					return "Unsupported proxy node configuration"
				}
				number = int(value)
			default:
				return "Unsupported proxy node configuration"
			}
			if number < 0 || number > 65535 {
				return "Unsupported proxy node configuration"
			}
		}
	}
	if network, present := mapping["network"]; present && (kind == "vmess" || kind == "vless" || kind == "trojan") && network != "tcp" && network != "ws" && network != "grpc" {
		return "Unsupported proxy node configuration"
	}
	if value, present := mapping["alpn"]; present {
		items, ok := value.([]any)
		if !ok || len(items) > 16 {
			return "Unsupported proxy node configuration"
		}
		for _, item := range items {
			text, ok := item.(string)
			if !ok || text == "" || len(text) > 255 || strings.ContainsFunc(text, unicode.IsControl) {
				return "Unsupported proxy node configuration"
			}
		}
	}
	for _, key := range []string{"ws-opts", "grpc-opts", "reality-opts"} {
		value, present := mapping[key]
		if !present {
			continue
		}
		options, ok := value.(map[string]any)
		if !ok {
			return "Unsupported proxy node configuration"
		}
		for option, value := range options {
			if key == "ws-opts" && option == "headers" {
				headers, ok := value.(map[string]any)
				if !ok || len(headers) > 64 {
					return "Unsupported proxy node configuration"
				}
				for name, header := range headers {
					text, ok := header.(string)
					if !ok || len(text) > 8192 || len(name) > 128 || strings.ContainsFunc(name+text, unicode.IsControl) {
						return "Unsupported proxy node configuration"
					}
				}
				continue
			}
			allowed := key == "ws-opts" && (option == "path" || option == "early-data-header-name") ||
				key == "grpc-opts" && option == "grpc-service-name" ||
				key == "reality-opts" && (option == "public-key" || option == "short-id")
			text, ok := value.(string)
			if !allowed || !ok || len(text) > 8192 || strings.ContainsFunc(text, unicode.IsControl) {
				return "Unsupported proxy node configuration"
			}
		}
	}
	return ""
}

// ImportClashSubscription parses/fetches before acquiring any database lock.
// Every node and the source metadata commit together; failed imports do not
// publish a partial group inventory or invalidate an earlier valid source.
func ImportClashSubscription(ctx context.Context, input ClashSubscriptionImport) (*ClashImportResult, error) {
	if input.SubscriptionID < 0 || input.Source != "file" && input.Source != "url" {
		return nil, ErrClashSubscriptionInvalid
	}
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
	groups, err := common.Marshal(parsed.Groups)
	if err != nil {
		return nil, ErrClashSubscriptionInvalid
	}
	if parsed.Groups == nil {
		groups = []byte("[]")
	}
	groupSource, err := common.Marshal(struct {
		Groups []ClashProxyGroup `json:"groups"`
	}{Groups: parsed.Groups})
	if err != nil {
		return nil, ErrClashSubscriptionInvalid
	}
	providers, err := clashProvidersForImport(ctx, data, parsed)
	if err != nil {
		return nil, err
	}
	providersJSON, err := common.Marshal(providers)
	if err != nil {
		return nil, ErrClashSubscriptionInvalid
	}
	if providers == nil {
		providersJSON = []byte("[]")
	}
	result := &ClashImportResult{Unsupported: make([]ClashUnsupportedNode, 0), Catalog: BuildClashSubscriptionCatalogWithMihomo(parsed, ClashMihomoSettingsEnabled(ctx))}
	err = model.ProxyTransaction(ctx, func(tx *gorm.DB) error {
		subscription, err := model.SaveProxySubscriptionTx(tx, input.SubscriptionID, model.ProxySubscriptionInput{Name: input.Name, Source: input.Source, URL: input.URL, Groups: string(groups), GroupSource: string(groupSource), ProvidersJson: string(providersJSON)})
		if err != nil {
			return err
		}
		result.SubscriptionID = subscription.Id
		for _, node := range parsed.Nodes {
			if err := ctx.Err(); err != nil {
				return err
			}
			node.SubscriptionId = subscription.Id
			_, created, err := model.UpsertProxyNodeTx(tx, node)
			if err != nil {
				return err
			}
			if created {
				result.Created++
			} else {
				result.Updated++
			}
			if !node.Supported {
				result.Unsupported = append(result.Unsupported, ClashUnsupportedNode{Name: node.Name, Type: node.Type})
			}
		}
		if tx.Model(subscription).Update("last_fetched_at", time.Now().Unix()).Error != nil {
			return model.ErrProxyStorage
		}
		plan, syncErr := syncSubscriptionEgressGroupsTx(tx, subscription, parsed, input.GroupSelection, result)
		if syncErr != nil {
			return syncErr
		}
		result.GroupPlan = plan
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// FetchClashSubscription uses a direct TLS-validating transport. The existing
// outbound allowlist applies at DNS resolution/dial, including rebound IPs;
// neither environment proxies nor redirects receive the token-bearing URL.
func FetchClashSubscription(ctx context.Context, sourceURL string) ([]byte, error) {
	parsed, err := url.Parse(sourceURL)
	if err != nil || parsed.Scheme != "https" || parsed.Hostname() == "" || parsed.User != nil || parsed.Fragment != "" || parsed.Opaque != "" || len(sourceURL) > 8192 || strings.ContainsRune(sourceURL, '\\') || strings.ContainsFunc(sourceURL, unicode.IsControl) {
		return nil, ErrClashSubscriptionInvalid
	}
	if port := parsed.Port(); port != "" {
		value, err := strconv.Atoi(port)
		if err != nil || value < 1 || value > 65535 {
			return nil, ErrClashSubscriptionInvalid
		}
	}
	callContext, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	dialer := &protectedFetchDialer{resolver: net.DefaultResolver, dialContext: (&net.Dialer{Timeout: 10 * time.Second}).DialContext, getProtection: currentFetchProtection}
	transport := &http.Transport{Proxy: nil, DialContext: dialer.DialContext, TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12}, TLSHandshakeTimeout: 10 * time.Second, ResponseHeaderTimeout: 10 * time.Second, DisableKeepAlives: true}
	client := &http.Client{Transport: transport, Timeout: 20 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	defer client.CloseIdleConnections()
	request, err := http.NewRequestWithContext(callContext, http.MethodGet, sourceURL, nil)
	if err != nil {
		return nil, ErrClashSubscriptionInvalid
	}
	response, err := client.Do(request)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, &ProxyProbeError{Class: proxyProbeFailureClass(err)}
	}
	defer response.Body.Close()
	data, err := io.ReadAll(io.LimitReader(response.Body, clashSubscriptionLimit+1))
	if err != nil || response.StatusCode != 200 || len(data) > clashSubscriptionLimit {
		clear(data)
		return nil, ErrClashSubscriptionInvalid
	}
	return data, nil
}

// clashProvidersForImport re-reads the provider declarations of the raw
// subscription and fetches HTTP providers with the subscription outbound
// restrictions. It runs before the database transaction.
func clashProvidersForImport(ctx context.Context, data []byte, parsed *ClashSubscription) ([]storedClashProvider, error) {
	if len(parsed.Providers) == 0 {
		return nil, nil
	}
	root, err := decodeClashYAMLRoot(data)
	if err != nil {
		return nil, err
	}
	var content struct {
		Providers map[string]map[string]any `yaml:"proxy-providers"`
	}
	if root.Decode(&content) != nil {
		return nil, ErrClashSubscriptionInvalid
	}
	entries := make([]map[string]any, 0, len(content.Providers))
	names := map[string]bool{}
	groupNames := map[string]bool{}
	for _, node := range parsed.Nodes {
		names[node.Name] = true
	}
	for _, group := range parsed.Groups {
		groupNames[group.Name] = true
	}
	for providerName, mapping := range content.Providers {
		entry := make(map[string]any, len(mapping)+1)
		for key, value := range mapping {
			entry[key] = value
		}
		entry["name"] = providerName
		entries = append(entries, entry)
	}
	return parseClashProviders(ctx, entries, names, groupNames)
}
