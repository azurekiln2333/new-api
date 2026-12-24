package service

import (
	"context"
	"io"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/dlclark/regexp2/v2"
	"gopkg.in/yaml.v3"
)

const (
	clashProviderMaxNodes = 2000
	clashFilterMaxLength  = 8192
	clashFilterTimeout    = 50 * time.Millisecond
)

// Reasons a proxy-provider added no nodes.
const (
	clashProviderNeedsFile     = "The provider is a local file; import that file as its own subscription"
	clashProviderFetchFailed   = "The provider could not be downloaded"
	clashProviderBadContent    = "The provider did not return a node list"
	clashProviderBadFilter     = "The provider filter is not valid"
	clashProviderNoMatch       = "No provider node passed the filters"
	clashProviderTooManyNodes  = "The subscription has too many nodes"
	clashGroupReasonBadFilter  = "The group filter is not valid"
	clashGroupReasonTooLarge   = "The group has too many members"
	clashSubscriptionMaxNodes  = 4000
	clashSubscriptionMaxGroups = 500
)

// ClashProviderUnavailableError stops a re-import whose provider answered on the
// last import and does not now, so the stored nodes and groups stay as they are.
type ClashProviderUnavailableError struct{ Name string }

func (failure *ClashProviderUnavailableError) Error() string {
	return "The proxy provider " + failure.Name + " could not be loaded; nothing was changed"
}

func (failure *ClashProviderUnavailableError) Unwrap() error { return ErrClashSubscriptionInvalid }

// fetchClashProviderBody downloads a provider under the same restrictions as a
// subscription. Tests replace it.
var fetchClashProviderBody = FetchClashSubscription

// clashNameFilter applies filter, exclude-filter and exclude-type the way mihomo
// does: several expressions are separated by a backtick, and look-around is
// allowed, which Go's own regexp package rejects.
type clashNameFilter struct {
	include, exclude []*regexp2.Regexp
	excludedTypes    []string
}

func newClashNameFilter(include, exclude, excludeType string) (*clashNameFilter, error) {
	filter := &clashNameFilter{}
	for _, part := range []struct {
		source string
		target *[]*regexp2.Regexp
	}{{include, &filter.include}, {exclude, &filter.exclude}} {
		if part.source == "" {
			continue
		}
		if len(part.source) > clashFilterMaxLength {
			return nil, ErrClashSubscriptionInvalid
		}
		for _, expression := range strings.Split(part.source, "`") {
			compiled, err := regexp2.Compile(expression)
			if err != nil {
				return nil, ErrClashSubscriptionInvalid
			}
			compiled.MatchTimeout = clashFilterTimeout
			*part.target = append(*part.target, compiled)
		}
	}
	for _, kind := range strings.Split(excludeType, "|") {
		if kind = strings.TrimSpace(kind); kind != "" {
			filter.excludedTypes = append(filter.excludedTypes, kind)
		}
	}
	return filter, nil
}

func (filter *clashNameFilter) keeps(name, kind string) bool {
	for _, excluded := range filter.excludedTypes {
		if strings.EqualFold(excluded, kind) || kind == "ss" && strings.EqualFold(excluded, "Shadowsocks") || kind == "ssr" && strings.EqualFold(excluded, "ShadowsocksR") {
			return false
		}
	}
	for _, expression := range filter.exclude {
		// An expression that runs out of time cannot prove the node is allowed.
		if matched, err := expression.MatchString(name); err != nil || matched {
			return false
		}
	}
	if len(filter.include) == 0 {
		return true
	}
	for _, expression := range filter.include {
		if matched, err := expression.MatchString(name); err == nil && matched {
			return true
		}
	}
	return false
}

// addProviderNodes downloads every proxy-provider and adds the nodes that pass
// its filters as ordinary nodes, with the provider overrides applied. A provider
// that cannot be used only loses its own nodes and says why.
func (parsed *ClashSubscription) addProviderNodes(ctx context.Context) error {
	for i := range parsed.Providers {
		provider := &parsed.Providers[i]
		if provider.NeedUpload {
			provider.Skipped = clashProviderNeedsFile
			continue
		}
		filter, err := newClashNameFilter(provider.Filter, provider.ExcludeFilter, provider.excludeType)
		if err != nil {
			provider.Skipped = clashProviderBadFilter
			continue
		}
		list := provider.payload
		if provider.Type == "http" {
			body, err := fetchClashProviderBody(ctx, provider.URL)
			if err != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				provider.Skipped, provider.unreachable = clashProviderFetchFailed, true
				continue
			}
			list, err = decodeClashProviderBody(body)
			clear(body)
			if err != nil {
				provider.Skipped, provider.unreachable = clashProviderBadContent, true
				continue
			}
		}
		for _, mapping := range list {
			name, _ := mapping["name"].(string)
			kind, _ := mapping["type"].(string)
			if !validClashTarget(name) || strings.EqualFold(kind, "direct") || !filter.keeps(name, kind) {
				continue
			}
			if len(parsed.Nodes) >= clashSubscriptionMaxNodes {
				provider.Skipped = clashProviderTooManyNodes
				break
			}
			name = provider.prefix + name + provider.suffix
			unique := name
			for suffix := 2; parsed.taken[unique]; suffix++ {
				unique = name + " " + strconv.Itoa(suffix)
			}
			mapping["name"] = unique
			if provider.OverrideDialer != "" {
				mapping["dialer-proxy"] = provider.OverrideDialer
			}
			if provider.skipCertVerify != nil {
				mapping["skip-cert-verify"] = *provider.skipCertVerify
			}
			if parsed.addNode(mapping) != nil {
				// One malformed entry does not discard the provider.
				continue
			}
			parsed.NodeProvider[unique] = provider.Name
			provider.names = append(provider.names, unique)
		}
		provider.Nodes = len(provider.names)
		if provider.Nodes == 0 && provider.Skipped == "" {
			provider.Skipped = clashProviderNoMatch
		}
	}
	return nil
}

// decodeClashProviderBody decodes the YAML node list a proxy-provider serves.
// Aliases and extra documents are rejected like subscription input.
func decodeClashProviderBody(body []byte) ([]map[string]any, error) {
	document, err := decodeClashYAMLRoot(body)
	if err != nil {
		return nil, err
	}
	var root struct {
		Proxies []map[string]any `yaml:"proxies"`
	}
	if document.Decode(&root) != nil || root.Proxies == nil || len(root.Proxies) > clashProviderMaxNodes {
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
	pending := []struct {
		node  *yaml.Node
		depth int
	}{{document.Content[0], 0}}
	for count := 1; len(pending) > 0; count++ {
		entry := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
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
	return document.Content[0], nil
}

func validClashTarget(name string) bool {
	return name != "" && utf8.RuneCountInString(name) <= 255 && utf8.ValidString(name) && !strings.ContainsFunc(name, unicode.IsControl)
}
