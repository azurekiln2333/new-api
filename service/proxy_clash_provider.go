package service

import (
	"context"
	"io"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"gopkg.in/yaml.v3"
)

// parseClashProviders normalizes proxy-providers. Remote HTTP providers are
// fetched through the subscription's own outbound restrictions; file providers
// are kept as a hint that the file must be uploaded instead of read from disk.
func parseClashProviders(ctx context.Context, entries []map[string]any, nodeNames, groupNames map[string]bool) ([]storedClashProvider, error) {
	if len(entries) == 0 {
		return nil, nil
	}
	if len(entries) > 100 {
		return nil, ErrClashSubscriptionInvalid
	}
	providers := make([]storedClashProvider, 0, len(entries))
	seen := map[string]bool{}
	for _, entry := range entries {
		name, _ := entry["name"].(string)
		kind, _ := entry["type"].(string)
		if name == "" || (kind != "http" && kind != "file") || utf8.RuneCountInString(name) > 128 || seen[name] || !utf8.ValidString(name+kind) || strings.ContainsFunc(name+kind, unicode.IsControl) {
			return nil, ErrClashSubscriptionInvalid
		}
		seen[name] = true
		provider := storedClashProvider{Name: name, Type: kind}
		if value, ok := entry["url"].(string); ok && len(value) <= 8192 && utf8.ValidString(value) && !strings.ContainsFunc(value, unicode.IsControl) {
			provider.URL = value
		}
		if value, ok := entry["path"].(string); ok && len(value) <= 1024 && utf8.ValidString(value) && !strings.ContainsFunc(value, unicode.IsControl) {
			provider.Path = value
		}
		if value, ok := entry["filter"].(string); ok && len(value) <= 1024 {
			if _, err := regexp.Compile(value); err != nil {
				return nil, ErrClashSubscriptionInvalid
			}
			provider.Filter = value
		}
		if value, ok := entry["exclude-filter"].(string); ok && len(value) <= 1024 {
			if _, err := regexp.Compile(value); err != nil {
				return nil, ErrClashSubscriptionInvalid
			}
			provider.Exclude = value
		}
		if override, ok := entry["override"].(map[string]any); ok {
			if dialer, ok := override["dialer-proxy"].(string); ok && validClashTarget(dialer) {
				provider.Dialer = dialer
			}
		}
		if dialer, ok := entry["dialer-proxy"].(string); ok && validClashTarget(dialer) {
			provider.Dialer = dialer
		}
		// A provider's dialer must be a node or group of this subscription. A
		// provider that depends on itself cannot be placed behind a proxy it
		// would have to start first.
		if provider.Dialer != "" && provider.Dialer == name {
			provider.Dialer = ""
			provider.Skipped = "Proxy chain loops back to the provider"
		}
		if provider.Dialer != "" && !nodeNames[provider.Dialer] && !groupNames[provider.Dialer] {
			provider.Dialer = ""
			provider.Skipped = "Proxy chain target does not exist"
		}
		if kind == "file" || provider.URL == "" {
			provider.NeedUpload = true
			providers = append(providers, provider)
			continue
		}
		lists, fetchErr := fetchClashProvider(ctx, provider.URL)
		if fetchErr != nil {
			provider.Skipped = "Provider could not be fetched"
			providers = append(providers, provider)
			continue
		}
		provider.Nodes = lists
		providers = append(providers, provider)
	}
	return providers, nil
}

// fetchClashProvider downloads one HTTP proxy-provider with the same outbound
// restrictions as a subscription fetch (HTTPS only, no credentials in the URL,
// allowlisted resolution and dialing, no redirects, size capped) and returns
// its decoded node list.
func fetchClashProvider(ctx context.Context, rawURL string) ([]map[string]any, error) {
	if rawURL == "" || len(rawURL) > 8192 {
		return nil, ErrClashSubscriptionInvalid
	}
	body, err := FetchClashSubscription(ctx, rawURL)
	if err != nil {
		return nil, ErrClashSubscriptionInvalid
	}
	defer clear(body)
	list, err := decodeClashProviderBody(body)
	if err != nil {
		return nil, err
	}
	return list, nil
}

// decodeClashProviderBody decodes the YAML node list a proxy-provider serves.
// Aliases and extra documents are rejected like subscription input.
func decodeClashProviderBody(body []byte) ([]map[string]any, error) {
	if len(body) == 0 || len(body) > clashSubscriptionLimit {
		return nil, ErrClashSubscriptionInvalid
	}
	decoder := yaml.NewDecoder(strings.NewReader(string(body)))
	var document yaml.Node
	if decoder.Decode(&document) != nil || len(document.Content) != 1 || document.Content[0].Kind != yaml.MappingNode {
		return nil, ErrClashSubscriptionInvalid
	}
	var extra yaml.Node
	if decoder.Decode(&extra) != io.EOF {
		return nil, ErrClashSubscriptionInvalid
	}
	if clashYAMLHasAlias(document.Content[0], 0) {
		return nil, ErrClashSubscriptionInvalid
	}
	var root struct {
		Proxies []map[string]any `yaml:"proxies"`
	}
	if document.Content[0].Decode(&root) != nil || root.Proxies == nil || len(root.Proxies) > clashProviderMaxNodes {
		return nil, ErrClashSubscriptionInvalid
	}
	return root.Proxies, nil
}

// decodeClashYAMLRoot returns the single mapping document of a Clash YAML
// after rejecting aliases, merge keys, duplicate keys, deep nesting and extra
// documents. Parser errors never leave this function because they can quote
// subscription credentials.
func decodeClashYAMLRoot(data []byte) (*yaml.Node, error) {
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
	if clashYAMLHasAlias(document.Content[0], 0) {
		return nil, ErrClashSubscriptionInvalid
	}
	return document.Content[0], nil
}

// clashYAMLHasAlias reports alias or merge nodes beyond the depth bound.
func clashYAMLHasAlias(node *yaml.Node, depth int) bool {
	if node == nil || depth > 32 || node.Kind == yaml.AliasNode {
		return true
	}
	if node.Kind == yaml.MappingNode {
		keys := map[string]bool{}
		for i := 0; i < len(node.Content); i += 2 {
			key := node.Content[i]
			if key.Kind != yaml.ScalarNode || key.Tag != "!!str" || keys[key.Value] || key.Value == "<<" {
				return true
			}
			keys[key.Value] = true
		}
	}
	for _, child := range node.Content {
		if clashYAMLHasAlias(child, depth+1) {
			return true
		}
	}
	return false
}

func validClashTarget(name string) bool {
	return name != "" && utf8.RuneCountInString(name) <= 255 && utf8.ValidString(name) && !strings.ContainsFunc(name, unicode.IsControl)
}
