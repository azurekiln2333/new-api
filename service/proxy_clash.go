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
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/google/uuid"
	"gopkg.in/yaml.v3"
	"gorm.io/gorm"
)

var ErrClashSubscriptionInvalid = errors.New("Invalid Clash subscription")

const clashSubscriptionLimit = 5 << 20

type ClashProxyGroup struct {
	Name    string   `json:"name"`
	Type    string   `json:"type"`
	Proxies []string `json:"proxies"`
	Use     []string `json:"use,omitempty"`
	// IncludeAll pulls in every node and provider node of the subscription;
	// the other two flags pull in one of those halves.
	IncludeAll          bool `json:"include_all,omitempty"`
	IncludeAllProviders bool `json:"include_all_providers,omitempty"`
	IncludeAllProxies   bool `json:"include_all_proxies,omitempty"`

	filter, excludeFilter, excludeType string
	config                             clashGroupConfig
	// reason explains why the group cannot run. config.Members is only final
	// after resolve.
	reason string
}

// ClashProviderConfig describes one proxy-provider and what it added. Its URL
// can carry a token, so it never leaves the import.
type ClashProviderConfig struct {
	Name           string `json:"name"`
	Type           string `json:"type"`
	URL            string `json:"-"`
	OverrideDialer string `json:"override_dialer_proxy,omitempty"`
	Filter         string `json:"filter,omitempty"`
	ExcludeFilter  string `json:"exclude_filter,omitempty"`
	NeedUpload     bool   `json:"need_upload,omitempty"`
	Nodes          int    `json:"nodes"`
	Skipped        string `json:"skipped,omitempty"`

	excludeType, prefix, suffix string
	skipCertVerify              *bool
	payload                     []map[string]any
	names                       []string
	unreachable                 bool
}

type ClashSubscription struct {
	Nodes        []model.ProxyNodeInput
	Groups       []ClashProxyGroup
	Providers    []ClashProviderConfig
	NodeProvider map[string]string
	// Skipped counts placeholder entries such as type: direct.
	Skipped int

	taken   map[string]bool
	dialers map[string]string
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

// ClashSourceError says why a subscription could not be downloaded. It never
// carries the address, which usually holds a token.
type ClashSourceError struct{ Class string }

func (failure *ClashSourceError) Error() string {
	return "subscription download failed: " + failure.Class
}

// ParseClashSubscription retains the entire per-node mapping but only the
// display-safe group vocabulary. It never returns YAML parser errors: those
// include snippets of subscription credentials. Providers are listed but not
// downloaded; loadClashSubscription does that.
func ParseClashSubscription(data []byte) (*ClashSubscription, error) {
	parsed, err := parseClashDocument(data)
	if err != nil {
		return nil, err
	}
	parsed.resolve()
	return parsed, nil
}

// loadClashSubscription reads the source of an import or preview once,
// including its providers.
func loadClashSubscription(ctx context.Context, input ClashSubscriptionImport) (*ClashSubscription, error) {
	if input.SubscriptionID < 0 || input.Source != "file" && input.Source != "url" {
		return nil, ErrClashSubscriptionInvalid
	}
	data := input.Data
	if input.Source == "url" {
		if len(data) > 0 {
			return nil, ErrClashSubscriptionInvalid
		}
		var err error
		data, err = fetchClashSource(ctx, input.URL)
		if err != nil {
			return nil, err
		}
		defer clear(data)
	}
	parsed, err := parseClashDocument(data)
	if err != nil {
		return nil, err
	}
	if err := parsed.addProviderNodes(ctx); err != nil {
		parsed.clear()
		return nil, err
	}
	parsed.resolve()
	return parsed, nil
}

func (parsed *ClashSubscription) clear() {
	for _, node := range parsed.Nodes {
		clear(node.Config)
	}
}

func parseClashDocument(data []byte) (*ClashSubscription, error) {
	document, err := decodeClashYAMLRoot(data)
	if err != nil {
		return nil, err
	}
	var root struct {
		Proxies   []map[string]any `yaml:"proxies"`
		Groups    []map[string]any `yaml:"proxy-groups"`
		Providers yaml.Node        `yaml:"proxy-providers"`
	}
	if document.Decode(&root) != nil || len(root.Proxies) > 2000 || len(root.Groups) > clashSubscriptionMaxGroups {
		return nil, ErrClashSubscriptionInvalid
	}
	parsed := &ClashSubscription{Nodes: make([]model.ProxyNodeInput, 0, len(root.Proxies)), NodeProvider: map[string]string{},
		taken: map[string]bool{}, dialers: map[string]string{}}
	// Providers keep the declaration order of the source so the catalog and the
	// import preview are the same on every run.
	providerNames, err := parsed.readProviders(&root.Providers)
	if err != nil {
		return nil, err
	}
	if root.Proxies == nil && len(providerNames) == 0 {
		return nil, ErrClashSubscriptionInvalid
	}
	if err := parsed.readGroups(root.Groups, providerNames); err != nil {
		return nil, err
	}
	for _, mapping := range root.Proxies {
		name, _ := mapping["name"].(string)
		if parsed.taken[name] {
			return nil, ErrClashSubscriptionInvalid
		}
		if err := parsed.addNode(mapping); err != nil {
			return nil, err
		}
	}
	for _, group := range parsed.Groups {
		for _, member := range group.Proxies {
			if !parsed.taken[member] && !clashGroupTargetBuiltin(member) {
				return nil, ErrClashSubscriptionInvalid
			}
		}
	}
	return parsed, nil
}

func (parsed *ClashSubscription) readProviders(node *yaml.Node) (map[string]bool, error) {
	names := map[string]bool{}
	if node.Kind == 0 || node.Kind == yaml.ScalarNode && node.Tag == "!!null" {
		return names, nil
	}
	if node.Kind != yaml.MappingNode || len(node.Content)/2 > 100 {
		return nil, ErrClashSubscriptionInvalid
	}
	for i := 0; i+1 < len(node.Content); i += 2 {
		name := node.Content[i].Value
		var source struct {
			Type          string           `yaml:"type"`
			URL           string           `yaml:"url"`
			Filter        string           `yaml:"filter"`
			ExcludeFilter string           `yaml:"exclude-filter"`
			ExcludeType   string           `yaml:"exclude-type"`
			Dialer        string           `yaml:"dialer-proxy"`
			Payload       []map[string]any `yaml:"payload"`
			Override      struct {
				Dialer         string `yaml:"dialer-proxy"`
				Prefix         string `yaml:"additional-prefix"`
				Suffix         string `yaml:"additional-suffix"`
				SkipCertVerify *bool  `yaml:"skip-cert-verify"`
			} `yaml:"override"`
		}
		if !validClashTarget(name) || node.Content[i+1].Decode(&source) != nil || len(source.Payload) > clashProviderMaxNodes ||
			source.Type != "http" && source.Type != "file" && source.Type != "inline" {
			return nil, ErrClashSubscriptionInvalid
		}
		provider := ClashProviderConfig{Name: name, Type: source.Type, URL: source.URL, NeedUpload: source.Type == "file",
			OverrideDialer: source.Dialer, Filter: source.Filter, ExcludeFilter: source.ExcludeFilter, excludeType: source.ExcludeType,
			prefix: source.Override.Prefix, suffix: source.Override.Suffix, skipCertVerify: source.Override.SkipCertVerify, payload: source.Payload}
		if source.Override.Dialer != "" {
			provider.OverrideDialer = source.Override.Dialer
		}
		if provider.OverrideDialer != "" && !validClashTarget(provider.OverrideDialer) {
			return nil, ErrClashSubscriptionInvalid
		}
		names[name] = true
		parsed.Providers = append(parsed.Providers, provider)
	}
	return names, nil
}

func (parsed *ClashSubscription) readGroups(mappings []map[string]any, providerNames map[string]bool) error {
	names := func(raw any, limit int) ([]string, error) {
		if raw == nil {
			return nil, nil
		}
		items, ok := raw.([]any)
		if !ok || len(items) > limit {
			return nil, ErrClashSubscriptionInvalid
		}
		result := make([]string, 0, len(items))
		for _, item := range items {
			name, ok := item.(string)
			if !ok || !validClashTarget(name) {
				return nil, ErrClashSubscriptionInvalid
			}
			result = append(result, name)
		}
		return result, nil
	}
	text := func(raw any) string {
		value, _ := raw.(string)
		return value
	}
	parsed.Groups = make([]ClashProxyGroup, 0, len(mappings))
	for _, mapping := range mappings {
		name, kind := text(mapping["name"]), text(mapping["type"])
		if !validClashTarget(name) || !validClashTarget(kind) || len(kind) > 32 || parsed.taken[name] {
			return ErrClashSubscriptionInvalid
		}
		members, err := names(mapping["proxies"], 2000)
		if err != nil {
			return err
		}
		use, err := names(mapping["use"], 200)
		if err != nil {
			return err
		}
		for _, provider := range use {
			if !providerNames[provider] {
				return ErrClashSubscriptionInvalid
			}
		}
		if members == nil {
			members = []string{}
		}
		group := ClashProxyGroup{Name: name, Type: kind, Proxies: members, Use: use,
			filter: text(mapping["filter"]), excludeFilter: text(mapping["exclude-filter"]), excludeType: text(mapping["exclude-type"])}
		group.IncludeAll, _ = mapping["include-all"].(bool)
		group.IncludeAllProviders, _ = mapping["include-all-providers"].(bool)
		group.IncludeAllProxies, _ = mapping["include-all-proxies"].(bool)
		if address, err := url.Parse(text(mapping["url"])); err == nil && (address.Scheme == "http" || address.Scheme == "https") && address.Host != "" && len(address.String()) <= 2048 {
			group.config.URL = address.String()
		}
		if interval, ok := mapping["interval"].(int); ok && interval > 0 && interval <= 86400 {
			group.config.Interval = interval
		}
		if tolerance, ok := mapping["tolerance"].(int); ok && tolerance > 0 && tolerance <= 65535 {
			group.config.Tolerance = tolerance
		}
		switch strategy := text(mapping["strategy"]); strategy {
		case "consistent-hashing", "round-robin", "sticky-sessions":
			group.config.Strategy = strategy
		}
		if clashGroupSupportedKind(kind) == "" {
			group.reason = clashReasonGroupKind
		}
		parsed.taken[name] = true
		parsed.Groups = append(parsed.Groups, group)
	}
	return nil
}

// addNode validates one proxy mapping and keeps it whole. Placeholder entries
// of type direct are counted, not stored.
func (parsed *ClashSubscription) addNode(mapping map[string]any) error {
	name, _ := mapping["name"].(string)
	kind, _ := mapping["type"].(string)
	if !validClashTarget(name) || !validClashTarget(kind) || len(kind) > 32 || model.IsProxyNodeGroupType(kind) {
		return ErrClashSubscriptionInvalid
	}
	if strings.EqualFold(kind, "direct") {
		parsed.taken[name] = true
		parsed.Skipped++
		return nil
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
				return ErrClashSubscriptionInvalid
			}
		default:
			return ErrClashSubscriptionInvalid
		}
		if port < 1 || port > 65535 {
			return ErrClashSubscriptionInvalid
		}
	}
	if len(server) > 255 || strings.ContainsFunc(server, unicode.IsControl) {
		return ErrClashSubscriptionInvalid
	}
	reason := ClashNodeUnsupportedReason(mapping)
	if reason == "" && (server == "" || port == 0) {
		return ErrClashSubscriptionInvalid
	}
	config, err := common.Marshal(mapping)
	if err != nil || len(config) > 40000 {
		return ErrClashSubscriptionInvalid
	}
	parsed.taken[name] = true
	parsed.dialers[name] = clashMappingDialer(mapping)
	parsed.Nodes = append(parsed.Nodes, model.ProxyNodeInput{Name: name, Type: kind, Server: server, Port: port, Config: config, Supported: reason == "", UnsupportedReason: reason})
	return nil
}

func clashMappingDialer(mapping map[string]any) string {
	dialer, _ := mapping["dialer-proxy"].(string)
	return strings.TrimSpace(dialer)
}

// resolve fills every group's members and marks the nodes and groups whose
// chain cannot run. One bad chain never fails the import.
func (parsed *ClashSubscription) resolve() {
	entries := make(map[string]*clashGraphEntry, len(parsed.Nodes)+len(parsed.Groups))
	for _, node := range parsed.Nodes {
		entries[node.Name] = &clashGraphEntry{kind: node.Type, reason: node.UnsupportedReason, dialer: parsed.dialers[node.Name]}
	}
	for i := range parsed.Groups {
		group := &parsed.Groups[i]
		parsed.resolveGroupMembers(group)
		entries[group.Name] = &clashGraphEntry{kind: clashGroupSupportedKind(group.Type), group: true, reason: group.reason, members: group.config.Members}
	}
	graph := newClashGraph(entries)
	for i := range parsed.Nodes {
		node := &parsed.Nodes[i]
		if reason := graph.unavailable(node.Name, false); reason != "" {
			node.Supported, node.UnsupportedReason = false, reason
		}
	}
	for i := range parsed.Groups {
		parsed.Groups[i].reason = graph.unavailable(parsed.Groups[i].Name, false)
	}
}

// resolveGroupMembers follows mihomo: named members stay as written, and the
// filters apply only to what use and the include-all flags pull in.
func (parsed *ClashSubscription) resolveGroupMembers(group *ClashProxyGroup) {
	members := make([]string, 0, len(group.Proxies))
	seen := map[string]bool{}
	add := func(name string) {
		if !seen[name] {
			seen[name] = true
			members = append(members, name)
		}
	}
	for _, name := range group.Proxies {
		add(name)
	}
	filter, err := newClashNameFilter(group.filter, group.excludeFilter, group.excludeType)
	if err != nil {
		if group.reason == "" {
			group.reason = clashGroupReasonBadFilter
		}
		group.config.Members = members
		return
	}
	for _, node := range parsed.Nodes {
		provider := parsed.NodeProvider[node.Name]
		pulled := provider == "" && (group.IncludeAll || group.IncludeAllProxies) ||
			provider != "" && (group.IncludeAll || group.IncludeAllProviders || slices.Contains(group.Use, provider))
		if pulled && filter.keeps(node.Name, node.Type) {
			add(node.Name)
		}
	}
	group.config.Members = members
}

// groupRow stores a group next to its nodes, so enabling and binding it work the
// same way. Unsupported kinds have no row.
func (group *ClashProxyGroup) groupRow() (model.ProxyNodeInput, bool, error) {
	kind := clashGroupSupportedKind(group.Type)
	if kind == "" {
		return model.ProxyNodeInput{}, false, nil
	}
	config, err := common.Marshal(group.config)
	if err != nil {
		return model.ProxyNodeInput{}, false, ErrClashSubscriptionInvalid
	}
	if len(config) > 40000 {
		group.reason = clashGroupReasonTooLarge
		config = []byte(`{"members":[]}`)
	}
	return model.ProxyNodeInput{Name: group.Name, Type: kind, Config: config, Supported: group.reason == "", UnsupportedReason: group.reason}, true, nil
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
	parsed, err := loadClashSubscription(ctx, input)
	if err != nil {
		return nil, err
	}
	defer parsed.clear()
	return storeClashSubscription(ctx, input, parsed)
}

// RefreshClashSubscription downloads the stored link of a subscription again.
// Groups the source had before without an exit group were left out by the
// administrator and stay out; groups new to the source are added.
func RefreshClashSubscription(ctx context.Context, id int) (*ClashImportResult, error) {
	subscription, err := model.GetProxySubscription(ctx, id)
	if err != nil {
		return nil, err
	}
	known, err := clashGroupNames(subscription)
	if err != nil {
		return nil, err
	}
	link, err := subscription.OpenURL()
	if err != nil {
		return nil, err
	}
	defer clear(link)
	if subscription.Source != "url" || len(link) == 0 {
		return nil, ErrClashSubscriptionInvalid
	}
	input := ClashSubscriptionImport{SubscriptionID: id, Name: subscription.Name, Source: "url", URL: string(link), GroupSelection: []string{}}
	parsed, err := loadClashSubscription(ctx, input)
	if err != nil {
		return nil, err
	}
	defer parsed.clear()
	for _, group := range parsed.Groups {
		if !known[group.Name] {
			input.GroupSelection = append(input.GroupSelection, group.Name)
		}
	}
	return storeClashSubscription(ctx, input, parsed)
}

// clashGroupNames lists the source groups a subscription had when it was last
// imported, including the ones left out.
func clashGroupNames(subscription *model.ProxySubscription) (map[string]bool, error) {
	var groups []ClashProxyGroup
	if subscription.Groups != "" && common.UnmarshalJsonStr(subscription.Groups, &groups) != nil {
		return nil, model.ErrProxyStorage
	}
	names := make(map[string]bool, len(groups))
	for _, group := range groups {
		names[group.Name] = true
	}
	return names, nil
}

func storeClashSubscription(ctx context.Context, input ClashSubscriptionImport, parsed *ClashSubscription) (*ClashImportResult, error) {
	if err := checkClashProvidersStillAnswer(ctx, input.SubscriptionID, parsed); err != nil {
		return nil, err
	}
	rows := make([]model.ProxyNodeInput, 0, len(parsed.Nodes)+len(parsed.Groups))
	rows = append(rows, parsed.Nodes...)
	for i := range parsed.Groups {
		row, ok, err := parsed.Groups[i].groupRow()
		if err != nil {
			return nil, err
		}
		if ok {
			rows = append(rows, row)
		}
	}
	groups, err := clashGroupsForDisplay(parsed.Groups)
	if err != nil {
		return nil, err
	}
	providers, err := common.Marshal(parsed.Providers)
	if err != nil {
		return nil, ErrClashSubscriptionInvalid
	}
	result := &ClashImportResult{Unsupported: make([]ClashUnsupportedNode, 0), Catalog: BuildClashSubscriptionCatalogWithMihomo(parsed, ClashMihomoSettingsEnabled(ctx))}
	err = model.ProxyPlanTransaction(ctx, func(tx *gorm.DB) error {
		subscription, err := model.SaveProxySubscriptionTx(tx, input.SubscriptionID, model.ProxySubscriptionInput{Name: input.Name, Source: input.Source, URL: input.URL, Groups: groups, Providers: string(providers)})
		if err != nil {
			return err
		}
		result.SubscriptionID = subscription.Id
		for i, row := range rows {
			if err := ctx.Err(); err != nil {
				return err
			}
			row.SubscriptionId = subscription.Id
			_, created, err := model.UpsertProxyNodeTx(tx, row)
			if err != nil {
				return err
			}
			if i >= len(parsed.Nodes) {
				continue
			}
			if created {
				result.Created++
			} else {
				result.Updated++
			}
			if !row.Supported {
				result.Unsupported = append(result.Unsupported, ClashUnsupportedNode{Name: row.Name, Type: row.Type, Reason: row.UnsupportedReason})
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

// checkClashProvidersStillAnswer keeps a re-import from emptying groups because
// a provider that used to work is briefly down.
func checkClashProvidersStillAnswer(ctx context.Context, subscriptionID int, parsed *ClashSubscription) error {
	if subscriptionID <= 0 || !slices.ContainsFunc(parsed.Providers, func(provider ClashProviderConfig) bool { return provider.unreachable }) {
		return nil
	}
	subscription, err := model.GetProxySubscription(ctx, subscriptionID)
	if err != nil {
		return err
	}
	var before []ClashProviderConfig
	if subscription.Providers != "" && common.UnmarshalJsonStr(subscription.Providers, &before) != nil {
		return model.ErrProxyStorage
	}
	for _, provider := range parsed.Providers {
		if provider.unreachable && slices.ContainsFunc(before, func(known ClashProviderConfig) bool { return known.Name == provider.Name && known.Nodes > 0 }) {
			return &ClashProviderUnavailableError{Name: provider.Name}
		}
	}
	return nil
}

// clashGroupsForDisplay renders the subscription's group list. The members that
// matter are in the group rows, so a list too long for its column drops them.
func clashGroupsForDisplay(groups []ClashProxyGroup) (string, error) {
	encoded, err := common.Marshal(groups)
	if err != nil {
		return "", ErrClashSubscriptionInvalid
	}
	if len(encoded) > 40000 {
		short := make([]ClashProxyGroup, len(groups))
		for i, group := range groups {
			short[i] = ClashProxyGroup{Name: group.Name, Type: group.Type, Proxies: []string{}}
		}
		if encoded, err = common.Marshal(short); err != nil {
			return "", ErrClashSubscriptionInvalid
		}
	}
	return string(encoded), nil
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
		return nil, &ClashSourceError{Class: proxyProbeFailureClass(err)}
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, &ClashSourceError{Class: "response"}
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, clashSubscriptionLimit+1))
	if err != nil {
		clear(data)
		return nil, &ClashSourceError{Class: proxyProbeFailureClass(err)}
	}
	if len(data) > clashSubscriptionLimit {
		clear(data)
		return nil, &ClashSourceError{Class: "size"}
	}
	return data, nil
}
