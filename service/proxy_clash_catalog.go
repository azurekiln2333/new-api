package service

import (
	"context"
	"errors"
	"net"
	"net/url"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
)

var (
	ErrClashCatalogInvalid  = errors.New("Invalid Clash node catalog")
	ErrClashNodeNotUsable   = errors.New("Clash node is not usable as a direct proxy")
	ErrClashNodeNotDirect   = errors.New("Clash node is not representable as a direct managed proxy")
	ErrClashNodeNameTooLong = errors.New("Clash node name is too long for a managed proxy")
)

// directProxyNamePrefix is prepended to the Clash node name. model.Proxy
// rejects names beyond 100 runes, so the node name must leave room for it.
const (
	directProxyNamePrefix       = "Clash "
	directProxyNameMaxRunes     = 100
	directProxyUsernameMaxRunes = 100
)

var clashGroupKinds = map[string]bool{
	"select": true, "url-test": true, "fallback": true, "load-balance": true, "relay": true,
}

var clashBuiltinTargets = map[string]bool{"DIRECT": true, "REJECT": true, "REJECT-DROP": true, "PASS": true}

// ClashNodeCatalogEntry is one imported node projected for the console: its
// identity, whether managed mihomo can run it, and its Clash group membership.
// It never carries proxy credentials.
type ClashNodeCatalogEntry struct {
	Name              string   `json:"name"`
	Type              string   `json:"type"`
	Supported         bool     `json:"supported"`
	UnsupportedReason string   `json:"unsupported_reason,omitempty"`
	Groups            []string `json:"groups"`
	MihomoEnabled     bool     `json:"mihomo_enabled"`
	// DialerProxy names the node or group this node chains through; p4K
	// expands it for engine configuration and previews the chain.
	DialerProxy string `json:"dialer_proxy,omitempty"`
	Provider    string `json:"provider,omitempty"`
}

// ClashProviderCatalogEntry describes one proxy-provider to the console.
type ClashProviderCatalogEntry struct {
	Name           string `json:"name"`
	Type           string `json:"type"`
	OverrideDialer string `json:"override_dialer_proxy,omitempty"`
	Filter         string `json:"filter,omitempty"`
	ExcludeFilter  string `json:"exclude_filter,omitempty"`
	// NeedUpload marks file providers: the console shows a file upload prompt.
	NeedUpload bool `json:"need_upload"`
}

// ClashGroupCatalogEntry is one proxy-group with its resolved membership kind:
// member nodes and groups, nested group references, and built-in targets.
type ClashGroupCatalogEntry struct {
	Name     string   `json:"name"`
	Type     string   `json:"type"`
	Kind     string   `json:"kind"`
	Members  []string `json:"members"`
	Groups   []string `json:"groups"`
	Builtins []string `json:"builtins"`
	Use      []string `json:"use,omitempty"`
	// HasCycle marks a group that reaches itself through nested group
	// references. Such a group is reported, never expanded into listeners.
	HasCycle bool `json:"has_cycle"`
}

type ClashSubscriptionCatalog struct {
	Nodes     []ClashNodeCatalogEntry     `json:"nodes"`
	Groups    []ClashGroupCatalogEntry    `json:"groups"`
	Providers []ClashProviderCatalogEntry `json:"providers,omitempty"`
}

// BuildClashSubscriptionCatalog projects a parsed subscription. It is pure: no
// database, settings or sidecar state is read, so it can run on both the import
// response and stored group JSON. MihomoEnabled reports whether a supported node
// can actually be enabled right now; callers pass the current sidecar setting
// through BuildClashSubscriptionCatalogWithMihomo.
func BuildClashSubscriptionCatalog(subscription *ClashSubscription) *ClashSubscriptionCatalog {
	return BuildClashSubscriptionCatalogWithMihomo(subscription, false)
}

// ClashMihomoSettingsEnabled reads the current sidecar configuration at the
// response boundary. A missing option table or storage failure is treated as
// disabled so the catalog never authorizes enabling a node the sidecar cannot run.
func ClashMihomoSettingsEnabled(ctx context.Context) bool {
	settings, err := model.GetProxyMihomoSettings(ctx)
	return err == nil && settings.Enabled()
}

// BuildClashSubscriptionCatalogWithMihomo projects the subscription and marks
// supported nodes as mihomo_enabled only when the sidecar is configured.
func BuildClashSubscriptionCatalogWithMihomo(subscription *ClashSubscription, mihomoEnabled bool) *ClashSubscriptionCatalog {
	catalog := &ClashSubscriptionCatalog{Nodes: make([]ClashNodeCatalogEntry, 0), Groups: make([]ClashGroupCatalogEntry, 0), Providers: make([]ClashProviderCatalogEntry, 0)}
	if subscription == nil {
		return catalog
	}
	groupOf := make(map[string][]string)
	for _, group := range subscription.Groups {
		for _, member := range group.Proxies {
			groupOf[member] = append(groupOf[member], group.Name)
		}
	}
	for _, node := range subscription.Nodes {
		groups := groupOf[node.Name]
		if groups == nil {
			groups = []string{}
		}
		catalog.Nodes = append(catalog.Nodes, ClashNodeCatalogEntry{
			Name: node.Name, Type: node.Type, Supported: node.Supported, UnsupportedReason: node.UnsupportedReason,
			Groups: groups, MihomoEnabled: node.Supported && mihomoEnabled,
			DialerProxy: clashNodeDialer(node.Config), Provider: subscription.NodeProvider[node.Name],
		})
	}
	for _, provider := range subscription.Providers {
		catalog.Providers = append(catalog.Providers, ClashProviderCatalogEntry{Name: provider.Name, Type: provider.Type,
			OverrideDialer: provider.OverrideDialer, Filter: provider.Filter, ExcludeFilter: provider.ExcludeFilter, NeedUpload: provider.NeedUpload})
	}
	groupNames := make(map[string]bool, len(subscription.Groups))
	for _, group := range subscription.Groups {
		groupNames[group.Name] = true
	}
	for _, group := range subscription.Groups {
		entry := ClashGroupCatalogEntry{Name: group.Name, Type: group.Type, Kind: "other",
			Members: []string{}, Groups: []string{}, Builtins: []string{}}
		if len(group.Use) > 0 {
			entry.Use = append([]string{}, group.Use...)
		}
		if clashGroupKinds[strings.ToLower(group.Type)] {
			entry.Kind = strings.ToLower(group.Type)
		}
		for _, member := range group.Proxies {
			switch {
			case clashBuiltinTargets[member]:
				entry.Builtins = append(entry.Builtins, member)
			case groupNames[member]:
				entry.Groups = append(entry.Groups, member)
			default:
				entry.Members = append(entry.Members, member)
			}
		}
		entry.HasCycle = clashGroupReachesSelf(group.Name, subscription.Groups, groupNames)
		catalog.Groups = append(catalog.Groups, entry)
	}
	return catalog
}

// clashNodeDialer reads the dialer-proxy target from a persisted node config.
func clashNodeDialer(config []byte) string {
	var mapping map[string]any
	if len(config) == 0 || common.Unmarshal(config, &mapping) != nil {
		return ""
	}
	dialer, _ := mapping["dialer-proxy"].(string)
	return dialer
}

func clashGroupReachesSelf(start string, groups []ClashProxyGroup, groupNames map[string]bool) bool {
	if len(groups) == 0 {
		return false
	}
	byName := make(map[string]ClashProxyGroup, len(groups))
	for _, group := range groups {
		byName[group.Name] = group
	}
	startEdges, ok := byName[start]
	if !ok {
		return false
	}
	visited := map[string]bool{}
	pending := make([]string, 0, len(startEdges.Proxies))
	for _, member := range startEdges.Proxies {
		if member == start {
			return true
		}
		if groupNames[member] && !visited[member] {
			visited[member] = true
			pending = append(pending, member)
		}
	}
	for len(pending) > 0 {
		current := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		for _, member := range byName[current].Proxies {
			if member == start {
				return true
			}
			if !groupNames[member] || visited[member] {
				continue
			}
			visited[member] = true
			pending = append(pending, member)
		}
	}
	return false
}

// directClashKeys are the only node keys a plain managed HTTP/SOCKS5 proxy
// expresses. Transport options (tls, sni, ws-, grpc-, reality-, udp, ...) are
// validated by ClashNodeUnsupportedReason but have no managed-proxy equivalent,
// so a node that sets any of them is rejected rather than silently downgraded.
var directClashKeys = map[string]bool{
	"name": true, "type": true, "server": true, "port": true,
	"username": true, "password": true,
}

// DirectProxyInput converts a plain Clash HTTP or SOCKS5 node into the managed
// proxy input vocabulary. ss/vmess/vless/trojan/hysteria2 nodes need the mihomo
// sidecar and are rejected here; unsupported or disabled nodes are rejected too.
// A TLS-only HTTP node becomes https. Any other transport option cannot be
// expressed by the managed proxy and returns ErrClashNodeNotDirect. The returned
// name always fits model.Proxy's 100-rune limit.
func DirectProxyInput(node *model.ProxyNode) (*model.ProxyInput, error) {
	if node == nil || !node.Supported || !node.Enabled {
		return nil, ErrClashNodeNotUsable
	}
	kind := strings.ToLower(node.Type)
	if kind != "http" && kind != "socks5" {
		return nil, ErrClashNodeNotUsable
	}
	if node.Server == "" || node.Port < 1 || node.Port > 65535 {
		return nil, ErrClashNodeNotUsable
	}
	plain, err := node.OpenConfig()
	if err != nil {
		return nil, ErrClashNodeNotUsable
	}
	defer clear(plain)
	var mapping map[string]any
	if common.Unmarshal(plain, &mapping) != nil || mapping == nil || ClashNodeUnsupportedReason(mapping) != "" {
		return nil, ErrClashNodeNotUsable
	}
	protocol := kind
	tlsEnabled := false
	for key := range mapping {
		if directClashKeys[key] {
			continue
		}
		if key == "tls" && kind == "http" {
			// Plaintext HTTP key "tls: false" is the same as omitting it.
			flag, _ := mapping[key].(bool)
			tlsEnabled = flag
			continue
		}
		return nil, ErrClashNodeNotDirect
	}
	if kind == "http" && tlsEnabled {
		protocol = "https"
	}
	username, _ := mapping["username"].(string)
	password, _ := mapping["password"].(string)
	name := directProxyNamePrefix + node.Name
	if utf8.RuneCountInString(name) > directProxyNameMaxRunes {
		return nil, ErrClashNodeNameTooLong
	}
	if utf8.RuneCountInString(username) > directProxyUsernameMaxRunes {
		return nil, ErrClashNodeNotDirect
	}
	address := &url.URL{Scheme: protocol, Host: net.JoinHostPort(node.Server, strconv.Itoa(node.Port))}
	if username != "" || password != "" {
		address.User = url.UserPassword(username, password)
	}
	if _, err := common.ParseProxyURLStrict(address.String()); err != nil {
		return nil, ErrClashNodeNotDirect
	}
	return &model.ProxyInput{
		Name: &name, Protocol: &protocol, Host: &node.Server, Port: &node.Port,
		Username: &username, Password: &password,
	}, nil
}
