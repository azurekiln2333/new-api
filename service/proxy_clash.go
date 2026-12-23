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
	"regexp"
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
}

type ClashSubscription struct {
	Nodes  []model.ProxyNodeInput
	Groups []ClashProxyGroup
	// Providers lists proxy-providers declared by the source; file-based
	// providers are reported but never read from disk.
	Providers []ClashProxyProvider
	// SkippedDirect counts `type: direct` placeholder entries that are not
	// imported as nodes.
	SkippedDirect int
}

// ClashProxyProvider is one proxy-providers entry. Only remote HTTP providers
// can be fetched under the subscription's own transport restrictions.
type ClashProxyProvider struct {
	Name    string   `json:"name"`
	Type    string   `json:"type"`
	URL     string   `json:"url,omitempty"`
	Path    string   `json:"path,omitempty"`
	Dialer  string   `json:"dialer_proxy,omitempty"`
	Use     []string `json:"use"`
	Filter  string   `json:"filter,omitempty"`
	Exclude string   `json:"exclude_filter,omitempty"`
	// NeedsUpload marks a file provider whose file is not present locally.
	NeedsUpload bool `json:"needs_upload"`
}

type ClashSubscriptionImport struct {
	SubscriptionID int
	Name           string
	Source         string
	URL            string
	Data           []byte
}

type ClashUnsupportedNode struct {
	Name string `json:"name"`
	Type string `json:"type"`
}

type ClashImportResult struct {
	SubscriptionID int                       `json:"subscription_id"`
	Created        int                       `json:"created"`
	Updated        int                       `json:"updated"`
	Unsupported    []ClashUnsupportedNode    `json:"unsupported"`
	Catalog        *ClashSubscriptionCatalog `json:"catalog"`
	// GroupPlan describes the egress groups this import creates or syncs and
	// the source groups that were skipped because of cycles.
	GroupPlan []ClashGroupPlanEntry `json:"group_plan"`
	// GroupsCreated, GroupsUpdated and GroupsSkipped summarize GroupPlan.
	GroupsCreated     int                     `json:"groups_created"`
	GroupsUpdated     int                     `json:"groups_updated"`
	GroupsSkipped     int                     `json:"groups_skipped"`
	SkippedDirect     int                     `json:"skipped_direct"`
	Providers         []ClashProxyProvider    `json:"providers"`
	UnsupportedGroups []ClashUnsupportedGroup `json:"unsupported_groups"`
}

// ClashUnsupportedGroup reports a source group skipped during import.
type ClashUnsupportedGroup struct {
	Name   string `json:"name"`
	Reason string `json:"reason"`
}

// ClashGroupPlanEntry is one egress group the import will create or sync.
type ClashGroupPlanEntry struct {
	Name    string `json:"name"`
	Source  string `json:"source_name"`
	Type    string `json:"type"`
	Kind    string `json:"kind"`
	Members int    `json:"members"`
	Exists  bool   `json:"exists"`
	Renamed bool   `json:"renamed"`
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
		Providers []map[string]any `yaml:"proxy-providers"`
	}
	if document.Content[0].Decode(&root) != nil || root.Proxies == nil || len(root.Proxies) > 2000 || len(root.Groups) > 500 {
		return nil, ErrClashSubscriptionInvalid
	}
	groups := make([]ClashProxyGroup, 0, len(root.Groups))
	for _, mapping := range root.Groups {
		name, nameOK := mapping["name"].(string)
		kind, typeOK := mapping["type"].(string)
		if !nameOK || !typeOK || name == "" || kind == "" || len(kind) > 32 || utf8.RuneCountInString(name) > 255 || utf8.RuneCountInString(kind) > 255 || !utf8.ValidString(name+kind) || strings.ContainsFunc(name+kind, unicode.IsControl) {
			return nil, ErrClashSubscriptionInvalid
		}
		group := ClashProxyGroup{Name: name, Type: kind, Proxies: []string{}}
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
	parsed := &ClashSubscription{Nodes: make([]model.ProxyNodeInput, 0, len(root.Proxies)), Groups: groups}
	// A provider whose name is used by a group member earlier must be known
	// before group references are checked; collect them first.
	providers := make([]ClashProxyProvider, 0, len(root.Providers))
	providerNames := make(map[string]bool, len(root.Providers))
	for _, mapping := range root.Providers {
		providerName, nameOK := mapping["name"].(string)
		providerType, typeOK := mapping["type"].(string)
		if !nameOK || !typeOK || providerName == "" || providerType == "" || len(providerType) > 16 || utf8.RuneCountInString(providerName) > 255 || !utf8.ValidString(providerName+providerType) || strings.ContainsFunc(providerName+providerType, unicode.IsControl) || providerNames[providerName] || len(providers) >= 500 {
			return nil, ErrClashSubscriptionInvalid
		}
		providerNames[providerName] = true
		entry := ClashProxyProvider{Name: providerName, Type: providerType, Use: []string{}}
		if value, ok := mapping["url"].(string); ok && len(value) <= 8192 && utf8.ValidString(value) && !strings.ContainsFunc(value, unicode.IsControl) {
			entry.URL = value
		}
		if value, ok := mapping["path"].(string); ok && len(value) <= 1024 && utf8.ValidString(value) && !strings.ContainsFunc(value, unicode.IsControl) {
			entry.Path = value
		}
		if override, ok := mapping["override"].(map[string]any); ok {
			if dialer, ok := override["dialer-proxy"].(string); ok && validClashMemberName(dialer) {
				entry.Dialer = dialer
			}
		}
		// provider-level dialer-proxy is accepted as well as override form.
		if entry.Dialer == "" {
			if dialer, ok := mapping["dialer-proxy"].(string); ok && validClashMemberName(dialer) {
				entry.Dialer = dialer
			}
		}
		for _, key := range []string{"filter", "exclude-filter"} {
			if value, ok := mapping[key].(string); ok && len(value) <= 1024 && utf8.ValidString(value) && !strings.ContainsFunc(value, unicode.IsControl) {
				if key == "filter" {
					entry.Filter = value
				} else {
					entry.Exclude = value
				}
			}
		}
		if !clashRegexValid(entry.Filter) || !clashRegexValid(entry.Exclude) {
			return nil, ErrClashSubscriptionInvalid
		}
		if items, ok := mapping["use"].([]any); ok && len(items) <= 2000 {
			for _, item := range items {
				providerName, ok := item.(string)
				if !ok || !validClashMemberName(providerName) {
					return nil, ErrClashSubscriptionInvalid
				}
				entry.Use = append(entry.Use, providerName)
			}
		}
		entry.NeedsUpload = strings.EqualFold(providerType, "file") || entry.URL == ""
		// A remote provider URL can contain a token just like a subscription
		// URL; it is never rejected with parser detail or echoed.
		if !entry.NeedsUpload {
			if parsedURL, err := url.Parse(entry.URL); err != nil || parsedURL.Scheme != "https" || parsedURL.Hostname() == "" {
				entry.NeedsUpload = false
				entry.URL = ""
			}
		}
		providers = append(providers, entry)
	}
	parsed.Providers = providers
	names := make(map[string]bool, len(root.Proxies)+len(root.Groups)+len(providers))
	for _, mapping := range root.Proxies {
		name, nameOK := mapping["name"].(string)
		kind, typeOK := mapping["type"].(string)
		if !nameOK || !typeOK || name == "" || kind == "" || !utf8.ValidString(name+kind) || utf8.RuneCountInString(name) > 255 || len(kind) > 32 || names[name] || strings.ContainsFunc(name+kind, unicode.IsControl) {
			return nil, ErrClashSubscriptionInvalid
		}
		if strings.EqualFold(kind, "direct") {
			parsed.SkippedDirect++
			continue
		}
		names[name] = true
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
		reason := ClashNodeUnsupportedReason(mapping)
		supported := reason == ""
		if supported && (server == "" || port == 0) || len(server) > 255 || strings.ContainsFunc(server, unicode.IsControl) {
			return nil, ErrClashSubscriptionInvalid
		}
		config, err := common.Marshal(mapping)
		if err != nil || len(config) > 40000 {
			return nil, ErrClashSubscriptionInvalid
		}
		node := model.ProxyNodeInput{Name: name, Type: kind, Server: server, Port: port, Config: config, Supported: supported, UnsupportedReason: reason}
		parsed.Nodes = append(parsed.Nodes, node)
	}
	groupNames := map[string]bool{}
	for _, provider := range providers {
		if names[provider.Name] {
			names[provider.Name] = true
		}
	}
	for _, group := range groups {
		if group.Name == "" || names[group.Name] || groupNames[group.Name] || utf8.RuneCountInString(group.Name) > 255 || len(group.Proxies) > 2000 || !utf8.ValidString(group.Name) || strings.ContainsFunc(group.Name, unicode.IsControl) {
			return nil, ErrClashSubscriptionInvalid
		}
		groupNames[group.Name] = true
	}
	for _, group := range groups {
		for _, member := range group.Proxies {
			if !names[member] && !groupNames[member] && !providerNames[member] && member != "DIRECT" && member != "REJECT" && member != "REJECT-DROP" && member != "PASS" {
				return nil, ErrClashSubscriptionInvalid
			}
		}
	}
	// dialer-proxy chains are validated per node: a cycle or a missing target
	// marks only that node unsupported instead of failing the whole import.
	groupKinds := make(map[string]string, len(groups))
	for _, group := range groups {
		groupKinds[group.Name] = strings.ToLower(group.Type)
	}
	for i := range parsed.Nodes {
		node := &parsed.Nodes[i]
		if !node.Supported {
			continue
		}
		var mapping map[string]any
		if common.Unmarshal(node.Config, &mapping) != nil {
			continue
		}
		dialer, _ := mapping["dialer-proxy"].(string)
		if dialer == "" {
			continue
		}
		reason := clashDialerChainReason(node.Name, dialer, names, groupNames, groupKinds, providerNames)
		if reason != "" {
			node.Supported = false
			node.UnsupportedReason = reason
		}
	}
	return parsed, nil
}

func validClashMemberName(name string) bool {
	return name != "" && utf8.RuneCountInString(name) <= 255 && utf8.ValidString(name) && !strings.ContainsFunc(name, unicode.IsControl)
}

func clashRegexValid(pattern string) bool {
	if pattern == "" {
		return true
	}
	_, err := regexp.Compile(pattern)
	return err == nil
}

// clashDialerChainReason reports why a dialer-proxy chain cannot be built, or
// "" when it resolves to a node without revisiting a group.
func clashDialerChainReason(nodeName, first string, nodeNames, groupNames map[string]bool, groupKinds map[string]string, providerNames map[string]bool) string {
	if clashBuiltinTargets[first] || strings.EqualFold(first, "REJECT-DROP") {
		return "Unsupported proxy chain"
	}
	if nodeNames[first] {
		return ""
	}
	if providerNames[first] && !groupNames[first] {
		return "Unsupported proxy chain"
	}
	if !groupNames[first] {
		return "Proxy chain target does not exist"
	}
	return ""
}

// ClashNodeUnsupportedReason validates the self-contained node vocabulary
// accepted by managed mihomo. Full source mappings remain encrypted for backup;
// unsupported credentials, file access and inter-node references are not run.
// The sync path repeats this check on decrypted persisted input.
func ClashNodeUnsupportedReason(mapping map[string]any) string {
	kind, _ := mapping["type"].(string)
	commonKeys := " name type server port udp tfo mptcp ip-version tls servername sni alpn skip-cert-verify client-fingerprint fingerprint network ws-opts grpc-opts dialer-proxy "
	protocolKeys := ""
	switch kind {
	case "ss":
		protocolKeys = " cipher password udp-over-tcp plugin plugin-opts "
	case "vmess":
		protocolKeys = " uuid alterId cipher packet-encoding global-padding authenticated-length "
	case "vless":
		protocolKeys = " uuid flow packet-encoding reality-opts encryption "
	case "trojan":
		protocolKeys = " password sni alpn "
	case "hysteria2":
		protocolKeys = " password up down obfs obfs-password ports hop-interval "
	case "hysteria":
		protocolKeys = " auth-str auth up down obfs protocol ports hop-interval fast-open "
	case "tuic":
		protocolKeys = " uuid password token congestion-controller udp-relay-mode reduce-rtt heartbeat-interval request-timeout disable-sni "
	case "ssr":
		protocolKeys = " cipher password obfs protocol obfs-param protocol-param "
	case "anytls":
		protocolKeys = " password idle-session-check-interval idle-session-timeout min-idle-session "
	case "http", "socks5":
		protocolKeys = " username password "
	default:
		return "Unsupported proxy node type"
	}
	// Extra fields that are meaningless for a protocol (for example alterId on
	// vless) are ignored rather than rejecting the whole node.
	for _, key := range []string{"udp", "tfo", "mptcp", "tls", "skip-cert-verify", "udp-over-tcp", "global-padding", "authenticated-length", "fast-open", "reduce-rtt", "disable-sni"} {
		if value, present := mapping[key]; present {
			flag, ok := value.(bool)
			if !ok {
				return "Unsupported proxy node configuration"
			}
			if key == "skip-cert-verify" && flag {
				return "The node has disabled certificate verification"
			}
		}
	}
	for _, key := range []string{"password", "username", "uuid", "auth-str", "auth", "token", "cipher", "network", "servername", "sni", "client-fingerprint", "fingerprint", "ip-version", "flow", "encryption", "packet-encoding", "obfs", "obfs-password", "obfs-param", "protocol", "protocol-param", "ports", "plugin", "dialer-proxy", "congestion-controller", "udp-relay-mode"} {
		if value, present := mapping[key]; present {
			text, ok := value.(string)
			if !ok || len(text) > 8192 || strings.ContainsFunc(text, unicode.IsControl) {
				return "Unsupported proxy node configuration"
			}
		}
	}
	password, _ := mapping["password"].(string)
	if (kind == "ss" || kind == "trojan" || kind == "hysteria2" || kind == "hysteria" || kind == "ssr" || kind == "anytls") && password == "" && kind != "hysteria" {
		return "Incomplete proxy node credentials"
	}
	if kind == "ssh" {
		return "Unsupported proxy node type"
	}
	if kind == "hysteria" {
		auth, _ := mapping["auth-str"].(string)
		if password == "" && auth == "" {
			return "Incomplete proxy node credentials"
		}
	}
	if kind == "socks5" {
		username, _ := mapping["username"].(string)
		if len(username) > 255 || len(password) > 255 {
			return "Unsupported proxy node configuration"
		}
	}
	if kind == "vmess" || kind == "vless" || kind == "tuic" {
		identifier, _ := mapping["uuid"].(string)
		if _, err := uuid.Parse(identifier); err != nil {
			return "Incomplete proxy node credentials"
		}
	}
	if kind == "tuic" {
		token, _ := mapping["token"].(string)
		if password == "" && token == "" {
			return "Incomplete proxy node credentials"
		}
	}
	if kind == "ss" {
		cipher, _ := mapping["cipher"].(string)
		switch cipher {
		case "aes-128-gcm", "aes-192-gcm", "aes-256-gcm", "chacha20-ietf-poly1305", "xchacha20-ietf-poly1305", "2022-blake3-aes-128-gcm", "2022-blake3-aes-256-gcm", "2022-blake3-chacha20-poly1305":
		default:
			return "Unsupported proxy node configuration"
		}
	}
	if kind == "ssr" {
		cipher, _ := mapping["cipher"].(string)
		switch cipher {
		case "aes-128-cfb", "aes-192-cfb", "aes-256-cfb", "aes-128-ctr", "aes-192-ctr", "aes-256-ctr", "aes-128-gcm", "aes-256-gcm", "chacha20", "chacha20-ietf", "chacha20-ietf-poly1305", "xchacha20-ietf-poly1305", "none":
		default:
			return "Unsupported proxy node configuration"
		}
		obfs, _ := mapping["obfs"].(string)
		if obfs != "" && obfs != "plain" && obfs != "http_simple" && obfs != "http_post" && obfs != "tls1.2_ticket_auth" && obfs != "tls1.2_ticket_fastauth" {
			return "Unsupported proxy node configuration"
		}
		proto, _ := mapping["protocol"].(string)
		if proto != "" && proto != "origin" && proto != "auth_sha1_v4" && proto != "auth_aes128_md5" && proto != "auth_aes128_sha1" && proto != "auth_chain_a" && proto != "auth_chain_b" {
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
	if network, present := mapping["network"]; present && kind != "ssr" && network != "tcp" && network != "ws" && network != "grpc" && network != "h2" && network != "http" {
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
	for _, key := range []string{"ws-opts", "grpc-opts", "reality-opts", "plugin-opts"} {
		value, present := mapping[key]
		if !present {
			continue
		}
		options, ok := value.(map[string]any)
		if !ok || len(options) > 64 {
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
			if key == "plugin-opts" {
				if len(option) > 128 || !utf8.ValidString(option) || strings.ContainsFunc(option, unicode.IsControl) {
					return "Unsupported proxy node configuration"
				}
				if text, ok := value.(string); ok && (len(text) > 8192 || strings.ContainsFunc(text, unicode.IsControl)) {
					return "Unsupported proxy node configuration"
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
	result := &ClashImportResult{Unsupported: make([]ClashUnsupportedNode, 0), Catalog: BuildClashSubscriptionCatalogWithMihomo(parsed, ClashMihomoSettingsEnabled(ctx))}
	err = model.ProxyTransaction(ctx, func(tx *gorm.DB) error {
		subscription, err := model.SaveProxySubscriptionTx(tx, input.SubscriptionID, model.ProxySubscriptionInput{Name: input.Name, Source: input.Source, URL: input.URL, Groups: string(groups)})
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
