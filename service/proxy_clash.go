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
}

func clashProviderConfig(mapping map[string]any) ClashProviderConfig {
	provider := ClashProviderConfig{}
	provider.Name, _ = mapping["name"].(string)
	provider.Type, _ = mapping["type"].(string)
	provider.URL, _ = mapping["url"].(string)
	provider.Path, _ = mapping["path"].(string)
	provider.Proxy, _ = mapping["proxy"].(string)
	provider.Filter, _ = mapping["filter"].(string)
	provider.ExcludeFilter, _ = mapping["exclude-filter"].(string)
	if override, ok := mapping["override"].(map[string]any); ok {
		provider.OverrideDialer, _ = override["dialer-proxy"].(string)
	}
	if provider.Type == "file" {
		provider.NeedUpload = true
	}
	return provider
}

type ClashSubscription struct {
	Nodes        []model.ProxyNodeInput
	Groups       []ClashProxyGroup
	Providers    []ClashProviderConfig
	NodeProvider map[string]string
	Skipped      int
	Warnings     []string
}

// clashNodeDialerReason validates dialer-proxy after the subscription's names
// are known: a missing target or self reference makes only that node
// unsupported, never the whole import.
func clashNodeDialerReason(name string, reason string, mapping map[string]any, names map[string]bool) (bool, string) {
	raw, present := mapping["dialer-proxy"]
	if !present {
		return reason == "", reason
	}
	target, ok := raw.(string)
	if !ok || target == "" || len(target) > 255 || !utf8.ValidString(target) || strings.ContainsFunc(target, unicode.IsControl) {
		return false, "Unsupported proxy node configuration"
	}
	if target == name {
		return false, "Node dialer-proxy refers to itself"
	}
	if !names[target] {
		return false, "Node dialer-proxy target was not found"
	}
	return reason == "", reason
}

func clashChainReaches(start, target string, edges map[string][]string) bool {
	visited := map[string]bool{}
	pending := []string{start}
	for len(pending) > 0 {
		current := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		for _, next := range edges[current] {
			if next == target {
				return true
			}
			if !visited[next] {
				visited[next] = true
				pending = append(pending, next)
			}
		}
	}
	return false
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
		Proxies   []map[string]any          `yaml:"proxies"`
		Groups    []map[string]any          `yaml:"proxy-groups"`
		Providers map[string]map[string]any `yaml:"proxy-providers"`
	}
	if document.Content[0].Decode(&root) != nil || root.Proxies == nil || len(root.Proxies) > 2000 || len(root.Groups) > 500 || len(root.Providers) > 500 {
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
		if raw, present := mapping["use"]; present {
			items, ok := raw.([]any)
			if !ok || len(items) > 2000 {
				return nil, ErrClashSubscriptionInvalid
			}
			for _, item := range items {
				provider, ok := item.(string)
				if !ok || provider == "" || utf8.RuneCountInString(provider) > 255 || !utf8.ValidString(provider) || strings.ContainsFunc(provider, unicode.IsControl) {
					return nil, ErrClashSubscriptionInvalid
				}
				group.Use = append(group.Use, provider)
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
	parsed := &ClashSubscription{Nodes: make([]model.ProxyNodeInput, 0, len(root.Proxies)), Groups: groups, Providers: make([]ClashProviderConfig, 0, len(root.Providers)), NodeProvider: map[string]string{}, Warnings: make([]string, 0)}
	providerNames := make(map[string]bool, len(root.Providers))
	providerTypes := make(map[string]string, len(root.Providers))
	for providerName, mapping := range root.Providers {
		kind, _ := mapping["type"].(string)
		if providerName == "" || kind != "http" && kind != "file" || utf8.RuneCountInString(providerName) > 255 || providerNames[providerName] || !utf8.ValidString(providerName) || strings.ContainsFunc(providerName, unicode.IsControl) {
			return nil, ErrClashSubscriptionInvalid
		}
		path, _ := mapping["path"].(string)
		if kind == "file" && path != "" {
			parsed.Warnings = append(parsed.Warnings, providerName+": 需要上传该文件")
		}
		providerNames[providerName] = true
		providerTypes[providerName] = kind
		config := clashProviderConfig(mapping)
		config.Name = providerName
		parsed.Providers = append(parsed.Providers, config)
	}
	groupNames := make(map[string]bool, len(groups))
	names := make(map[string]bool, len(root.Proxies)+len(root.Groups))
	for _, group := range groups {
		groupNames[group.Name] = true
	}
	for _, mapping := range root.Proxies {
		name, nameOK := mapping["name"].(string)
		kind, typeOK := mapping["type"].(string)
		if !nameOK || !typeOK || name == "" || kind == "" || !utf8.ValidString(name+kind) || utf8.RuneCountInString(name) > 255 || len(kind) > 32 || names[name] || groupNames[name] || strings.ContainsFunc(name+kind, unicode.IsControl) {
			return nil, ErrClashSubscriptionInvalid
		}
		names[name] = true
	}
	for _, group := range groups {
		names[group.Name] = true
	}
	providerOf := map[string]string{}
	for _, mapping := range root.Proxies {
		name, _ := mapping["name"].(string)
		if provider, ok := mapping["provider"].(string); ok && providerNames[provider] {
			providerOf[name] = provider
		}
	}
	for _, mapping := range root.Proxies {
		name, _ := mapping["name"].(string)
		kind, _ := mapping["type"].(string)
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
		if kind == "direct" {
			parsed.Skipped++
			continue
		}
		if provider, ok := providerOf[name]; ok {
			validate := mappingWithout(mapping, "provider")
			if providerTypes[provider] == "http" {
				validate["dialer-proxy"] = "__provider__"
			}
			if problem := ClashNodeUnsupportedReason(validate); problem != "" {
				parsed.Warnings = append(parsed.Warnings, provider+": "+problem)
			} else {
				config, err := common.Marshal(mapping)
				if err != nil || len(config) > 40000 {
					return nil, ErrClashSubscriptionInvalid
				}
				parsed.Nodes = append(parsed.Nodes, model.ProxyNodeInput{Name: name, Type: kind, Server: server, Port: port, Config: config, Supported: true})
				parsed.NodeProvider[name] = provider
			}
			continue
		}
		reason := ClashNodeUnsupportedReason(mapping)
		supported, dialerReason := clashNodeDialerReason(name, reason, mapping, names)
		if supported && (server == "" || port == 0) {
			return nil, ErrClashSubscriptionInvalid
		}
		config, err := common.Marshal(mapping)
		if err != nil || len(config) > 40000 {
			return nil, ErrClashSubscriptionInvalid
		}
		node := model.ProxyNodeInput{Name: name, Type: kind, Server: server, Port: port, Config: config, Supported: supported, UnsupportedReason: dialerReason}
		parsed.Nodes = append(parsed.Nodes, node)
	}
	for _, group := range groups {
		if group.Name == "" || utf8.RuneCountInString(group.Name) > 255 || !utf8.ValidString(group.Name) || strings.ContainsFunc(group.Name, unicode.IsControl) {
			return nil, ErrClashSubscriptionInvalid
		}
	}
	for _, group := range groups {
		for _, member := range group.Proxies {
			if !names[member] && !groupNames[member] && member != "DIRECT" && member != "REJECT" && member != "REJECT-DROP" && member != "PASS" {
				return nil, ErrClashSubscriptionInvalid
			}
		}
		for _, provider := range group.Use {
			if !providerNames[provider] {
				return nil, ErrClashSubscriptionInvalid
			}
		}
	}

	// A dialer-proxy chain that reaches its own start through nodes and groups
	// marks every node on the chain unsupported instead of failing the import.
	edges := make(map[string][]string)
	for _, group := range groups {
		for _, member := range group.Proxies {
			if names[member] {
				edges[group.Name] = append(edges[group.Name], member)
			}
		}
	}
	for _, mapping := range root.Proxies {
		name, _ := mapping["name"].(string)
		if _, provider := providerOf[name]; provider {
			continue
		}
		if target, ok := mapping["dialer-proxy"].(string); ok && names[target] {
			edges[name] = append(edges[name], target)
		}
	}
	for _, provider := range parsed.Providers {
		if provider.OverrideDialer == "" {
			continue
		}
		for _, node := range parsed.Nodes {
			if parsed.NodeProvider[node.Name] != provider.Name {
				continue
			}
			if names[provider.OverrideDialer] {
				edges[node.Name] = append(edges[node.Name], provider.OverrideDialer)
			}
		}
	}
	for i := range parsed.Nodes {
		node := &parsed.Nodes[i]
		if !node.Supported {
			continue
		}
		if clashChainReaches(node.Name, node.Name, edges) {
			node.Supported = false
			node.UnsupportedReason = "Node dialer-proxy chain forms a cycle"
		}
	}
	return parsed, nil
}

func mappingWithout(mapping map[string]any, key string) map[string]any {
	copy := make(map[string]any, len(mapping))
	for name, value := range mapping {
		if name != key {
			copy[name] = value
		}
	}
	return copy
}

// ClashNodeUnsupportedReason validates a node mapping before it is handed to
// managed mihomo. Full source mappings remain encrypted for backup; unsupported
// credentials and file access never run. The sync path repeats this check on
// decrypted persisted input. Fields that do not apply to the selected protocol
// are ignored, matching mihomo; skip-cert-verify: true stays unsupported.
func ClashNodeUnsupportedReason(mapping map[string]any) string {
	kind, _ := mapping["type"].(string)
	supported := map[string]bool{
		"ss": true, "vmess": true, "vless": true, "trojan": true, "hysteria2": true,
		"hysteria": true, "tuic": true, "ssr": true, "anytls": true, "http": true, "socks5": true,
	}
	if !supported[kind] {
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
			_, intOK := value.(int)
			if intOK {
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
