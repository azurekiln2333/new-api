package dto

import (
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode"

	"github.com/MoeForge/moego/regexp"
	"github.com/QuantumNous/new-api/relaykit/types"
)

type ChannelSettings struct {
	// AccountPool selects root-managed OAuth accounts for an account-pool channel.
	AccountPool *AccountPoolConfig `json:"account_pool,omitempty"`
	// BaseURLs is an ordered upstream pool, independent of the channel's keys.
	// Empty preserves the legacy scalar base_url and provider default.
	BaseURLs []string `json:"base_urls,omitempty"`
	// HomepageURL is navigation metadata only; empty uses the first effective URL.
	HomepageURL string `json:"homepage_url,omitempty"`
	// Nil inherits the site policy; false is an explicit case-sensitive override.
	ModelIDCaseInsensitive *bool `json:"model_id_case_insensitive,omitempty"`
	// SupportedEndpoints declares upstream text API capabilities. Empty preserves
	// legacy routing; it does not restrict the protocols accepted from clients.
	SupportedEndpoints []string `json:"supported_endpoints,omitempty"`
	// EgressNodeMode selects direct, include-only or exclude-node channel egress.
	// Empty is the legacy/default direct mode. EgressNodeRefs are stable endpoint
	// or group references, never relationship-row IDs.
	EgressNodeMode string   `json:"egress_node_mode,omitempty"`
	EgressNodeRefs []string `json:"egress_node_refs,omitempty"`
	// ModelEndpoints pins the upstream text endpoint of individual channel
	// models (model catalog name -> chat|responses|messages|gemini). A model
	// without an entry inherits the key or channel declaration.
	ModelEndpoints map[string]string `json:"model_endpoints,omitempty"`
	// GeminiUpstreamAuth selects the auth header for the Gemini native
	// upstream endpoint. Empty or "x-goog-api-key" sends x-goog-api-key;
	// "bearer" sends Authorization: Bearer.
	GeminiUpstreamAuth string `json:"gemini_upstream_auth,omitempty"`
	// MaxConcurrentRequests limits active attempts across all keys of this channel.
	// Nil and zero leave admission unlimited.
	MaxConcurrentRequests *int `json:"max_concurrent_requests,omitempty"`
	// Only received upstream HTTP 429 responses count, never local admission refusals.
	AvoidAfter429Enabled         bool `json:"avoid_after_429_enabled,omitempty"`
	AvoidAfter429Threshold       *int `json:"avoid_after_429_threshold,omitempty"`
	AvoidAfter429CooldownSeconds *int `json:"avoid_after_429_cooldown_seconds,omitempty"`
	// Nil inherits the global first response-body byte timeout; zero disables it.
	UpstreamFirstByteTimeoutSeconds *int   `json:"upstream_first_byte_timeout_seconds,omitempty"`
	TaskPluginKey                   string `json:"task_plugin_key,omitempty"`
	ForceFormat                     bool   `json:"force_format,omitempty"`
	ThinkingToContent               bool   `json:"thinking_to_content,omitempty"`
	Proxy                           string `json:"proxy"`
	PassThroughBodyEnabled          bool   `json:"pass_through_body_enabled,omitempty"`
	ResponsesWebSocketEnabled       bool   `json:"responses_websocket_enabled,omitempty"`
	SystemPrompt                    string `json:"system_prompt,omitempty"`
	SystemPromptOverride            bool   `json:"system_prompt_override,omitempty"`
	// TaskExtendPluginKeys lists the task plugins a New API channel (type 60)
	// is extended with. The upstream gateway may host many plugins, so the
	// channel serves every listed plugin's models while the request still pins
	// the executing plugin. TaskPluginKey remains the single type-61 binding
	// and stays valid on a New API channel as well.
	TaskExtendPluginKeys []string `json:"task_extend_plugin_keys,omitempty"`
	// HTTPProtocol controls outbound HTTP version negotiation for this channel.
	// Accepted values: "", "auto" (default), "http1".
	HTTPProtocol string `json:"http_protocol,omitempty"`
	// HTTP2ConnectionShards spreads HTTP/2 traffic across N independent transports
	// (1-8). Zero/unset means 1. Ignored when HTTPProtocol is "http1".
	HTTP2ConnectionShards int `json:"http2_connection_shards,omitempty"`
	// TLSInsecureSkipVerify accepts upstream certificates that fail
	// verification, such as self-signed ones, for this channel only.
	TLSInsecureSkipVerify bool `json:"tls_insecure_skip_verify,omitempty"`
	// RequestPlugins lists the request plugin instances the channel binds,
	// by instance id, in run order.
	RequestPlugins []string `json:"request_plugins,omitempty"`
	// NoHealthProbes excludes this channel from automatic and all-channel health tests.
	NoHealthProbes bool `json:"no_health_probes,omitempty"`
	// DenyGoal refuses recognized goal-triggered turns, such as Codex automatic
	// goal continuations. Only a turn that carries the canonical turn_trigger
	// signal is recognized; older clients, manual steering, subagents and
	// stripped metadata stay unattributed, so this is not complete coverage of
	// all goal-associated traffic.
	DenyGoal bool `json:"deny_goal,omitempty"`
}

// BindsTaskPlugin reports whether the channel is bound to the task plugin,
// either through the single binding or the New API extension list.
func (s ChannelSettings) BindsTaskPlugin(key string) bool {
	if key == "" {
		return false
	}
	return s.TaskPluginKey == key || slices.Contains(s.TaskExtendPluginKeys, key)
}

// TaskPluginBindings returns the sorted, de-duplicated set of task plugins the
// channel binds through either field, so callers can compare bindings as a set.
func (s ChannelSettings) TaskPluginBindings() []string {
	bindings := make([]string, 0, len(s.TaskExtendPluginKeys)+1)
	if s.TaskPluginKey != "" {
		bindings = append(bindings, s.TaskPluginKey)
	}
	for _, key := range s.TaskExtendPluginKeys {
		if key != "" && !slices.Contains(bindings, key) {
			bindings = append(bindings, key)
		}
	}
	slices.Sort(bindings)
	return bindings
}

const (
	ChannelEndpointChat      = "chat"
	ChannelEndpointResponses = "responses"
	// ChannelEndpointMessages declares an Anthropic Messages (/v1/messages)
	// text upstream. It is only accepted for channels whose adaptor can serve
	// that protocol.
	ChannelEndpointMessages = "messages"
	// ChannelEndpointGemini declares a native Gemini upstream
	// (/{version}/models/{model}:generateContent).
	ChannelEndpointGemini = "gemini"
	// GeminiUpstreamAuthBearer switches the Gemini native upstream auth from
	// the default x-goog-api-key header to Authorization: Bearer.
	GeminiUpstreamAuthBearer           = "bearer"
	EgressNodeModeDirect               = "direct"
	EgressNodeModeInclude              = "include"
	EgressNodeModeExclude              = "exclude"
	MaxEgressNodeRefs                  = 128
	MaxEgressNodeRefBytes              = 32
	HTTPProtocolAuto                   = "auto"
	HTTPProtocolHTTP1                  = "http1"
	MaxHTTP2ConnectionShards           = 8
	MaxChannelConcurrentRequests       = 1_000_000
	MaxUpstreamFirstByteTimeoutSeconds = 86_400
	MaxChannelBaseURLs                 = 16
	MaxChannelURLBytes                 = 2048
	ChannelUpstreamProtocolInherit     = "inherit"
)

// NormalizeUpstreamURLs validates configuration syntax without making requests.
// It retains pool order and paths and never changes a caller-owned slice.
func (s *ChannelSettings) NormalizeUpstreamURLs() error {
	if s == nil {
		return nil
	}
	if len(s.BaseURLs) > MaxChannelBaseURLs {
		return fmt.Errorf("base_urls must contain at most 16 URLs")
	}
	var normalized []string
	if s.BaseURLs != nil {
		normalized = make([]string, 0, len(s.BaseURLs))
	}
	for _, raw := range s.BaseURLs {
		value, err := normalizeChannelHTTPURL(raw, false)
		if err != nil || value == "" {
			return fmt.Errorf("base_urls must contain valid HTTP(S) URLs without credentials, query, fragment, control characters or backslashes")
		}
		if slices.Contains(normalized, value) {
			return fmt.Errorf("base_urls must not contain duplicate URLs")
		}
		normalized = append(normalized, value)
	}
	homepage, err := normalizeChannelHTTPURL(s.HomepageURL, true)
	if err != nil {
		return fmt.Errorf("homepage_url must be a valid HTTP(S) URL without credentials, control characters or backslashes")
	}
	s.BaseURLs = normalized
	s.HomepageURL = homepage
	return nil
}

func normalizeChannelHTTPURL(raw string, navigation bool) (string, error) {
	if strings.ContainsRune(raw, '\\') || strings.ContainsFunc(raw, unicode.IsControl) {
		return "", fmt.Errorf("invalid channel URL")
	}
	value := strings.TrimSpace(raw)
	if value == "" {
		return "", nil
	}
	if len(value) > MaxChannelURLBytes {
		return "", fmt.Errorf("channel URL exceeds 2048 bytes")
	}
	decoded, err := url.PathUnescape(value)
	if err != nil || strings.ContainsRune(decoded, '\\') || strings.ContainsFunc(decoded, unicode.IsControl) {
		return "", fmt.Errorf("invalid channel URL")
	}
	parsed, err := url.Parse(value)
	if err != nil || parsed.User != nil || parsed.Opaque != "" || parsed.Hostname() == "" ||
		(!strings.EqualFold(parsed.Scheme, "http") && !strings.EqualFold(parsed.Scheme, "https")) {
		return "", fmt.Errorf("invalid channel URL")
	}
	if !navigation && strings.ContainsAny(value, "?#") {
		return "", fmt.Errorf("invalid channel base URL")
	}
	return value, nil
}

// NormalizeChannelUpstreamProtocol keeps legacy empty allocation rows inherited.
func NormalizeChannelUpstreamProtocol(value string) (string, error) {
	switch value {
	case "", ChannelUpstreamProtocolInherit:
		return ChannelUpstreamProtocolInherit, nil
	case ChannelEndpointMessages, ChannelEndpointChat, ChannelEndpointResponses, ChannelEndpointGemini:
		return value, nil
	default:
		return "", fmt.Errorf("invalid channel key upstream protocol")
	}
}

// IsChannelEndpoint reports whether value is one of the declared upstream text
// endpoints.
func IsChannelEndpoint(value string) bool {
	switch value {
	case ChannelEndpointChat, ChannelEndpointResponses, ChannelEndpointMessages, ChannelEndpointGemini:
		return true
	default:
		return false
	}
}

func (s *ChannelSettings) ValidateSupportedEndpoints() error {
	if s == nil {
		return nil
	}
	for i, endpoint := range s.SupportedEndpoints {
		if !IsChannelEndpoint(endpoint) {
			return fmt.Errorf("supported_endpoints must contain only chat, responses, messages or gemini")
		}
		if slices.Contains(s.SupportedEndpoints[:i], endpoint) {
			return fmt.Errorf("supported_endpoints must not contain duplicates")
		}
	}
	if s.PassThroughBodyEnabled && len(s.SupportedEndpoints) > 0 {
		return fmt.Errorf("supported_endpoints cannot be combined with pass_through_body_enabled")
	}
	if s.PassThroughBodyEnabled && len(s.ModelEndpoints) > 0 {
		return fmt.Errorf("model_endpoints cannot be combined with pass_through_body_enabled")
	}
	switch s.GeminiUpstreamAuth {
	case "", "x-goog-api-key", GeminiUpstreamAuthBearer:
	default:
		return fmt.Errorf("gemini_upstream_auth must be x-goog-api-key or bearer")
	}
	for model, endpoint := range s.ModelEndpoints {
		trimmed := strings.TrimSpace(model)
		if trimmed == "" {
			return fmt.Errorf("model_endpoints must not contain an empty model name")
		}
		if endpoint != "" && !IsChannelEndpoint(endpoint) {
			return fmt.Errorf("model_endpoints must contain only chat, responses, messages or gemini")
		}
		if trimmed != model {
			return fmt.Errorf("model_endpoints model names must not have leading or trailing whitespace")
		}
		if strings.ContainsFunc(model, unicode.IsSpace) {
			return fmt.Errorf("model_endpoints model names must not contain whitespace")
		}
		if star := strings.IndexByte(model, '*'); star >= 0 {
			if star != len(model)-1 || star == 0 {
				return fmt.Errorf("model_endpoints wildcard must be a single trailing * after a non-empty prefix: %s", model)
			}
		}
	}
	return nil
}

// NormalizeEgressNodePolicy validates stable endpoint/group references and keeps
// their first-seen order. Direct is the only explicit operation that clears refs.
func (s *ChannelSettings) NormalizeEgressNodePolicy() error {
	if s == nil {
		return nil
	}
	mode := s.EgressNodeMode
	if mode == "" {
		if len(s.EgressNodeRefs) != 0 {
			return fmt.Errorf("egress_node_mode is required with egress_node_refs")
		}
		return nil
	}
	switch mode {
	case EgressNodeModeDirect:
		s.EgressNodeRefs = nil
	case EgressNodeModeInclude, EgressNodeModeExclude:
		if len(s.EgressNodeRefs) == 0 || len(s.EgressNodeRefs) > MaxEgressNodeRefs {
			return fmt.Errorf("egress_node_refs must contain between 1 and %d references", MaxEgressNodeRefs)
		}
		refs := make([]string, 0, len(s.EgressNodeRefs))
		seen := make(map[string]struct{}, len(s.EgressNodeRefs))
		for _, ref := range s.EgressNodeRefs {
			if len(ref) == 0 || len(ref) > MaxEgressNodeRefBytes || strings.TrimSpace(ref) != ref {
				return fmt.Errorf("invalid egress_node_refs entry")
			}
			kind, rawID, ok := strings.Cut(ref, ":")
			if !ok || (kind != "member" && kind != "group") || rawID == "" {
				return fmt.Errorf("invalid egress_node_refs entry")
			}
			id, err := strconv.ParseInt(rawID, 10, 64)
			if err != nil || id <= 0 || strconv.FormatInt(id, 10) != rawID {
				return fmt.Errorf("invalid egress_node_refs entry")
			}
			if _, exists := seen[ref]; exists {
				continue
			}
			seen[ref] = struct{}{}
			refs = append(refs, ref)
		}
		s.EgressNodeRefs = refs
	default:
		return fmt.Errorf("invalid egress_node_mode")
	}
	s.EgressNodeMode = mode
	return nil
}

// ModelEndpoint returns the model-level upstream endpoint declaration, or ""
// when the model inherits the key or channel declaration. Exact model names
// take precedence; otherwise the longest terminal-* prefix wins. The longest
// prefix is deterministic for overlapping rules, so rule order never matters.
func (s ChannelSettings) ModelEndpoint(model string) string {
	if endpoint := s.ModelEndpoints[model]; endpoint != "" {
		return endpoint
	}
	bestPrefix := ""
	bestEndpoint := ""
	for rule, endpoint := range s.ModelEndpoints {
		prefix, isPrefix := strings.CutSuffix(rule, "*")
		if !isPrefix || endpoint == "" || prefix == "" || !strings.HasPrefix(model, prefix) {
			continue
		}
		if len(prefix) > len(bestPrefix) {
			bestPrefix, bestEndpoint = prefix, endpoint
		}
	}
	return bestEndpoint
}

// GeminiUpstreamUsesBearer reports whether the Gemini native upstream call
// authenticates with Authorization: Bearer instead of x-goog-api-key.
func (s ChannelSettings) GeminiUpstreamUsesBearer() bool {
	return s.GeminiUpstreamAuth == GeminiUpstreamAuthBearer
}

// ValidateRequestLimits preserves the distinction between inheritance and zero.
func (s *ChannelSettings) ValidateRequestLimits() error {
	if s == nil {
		return nil
	}
	if err := s.AccountPool.Validate(); err != nil {
		return err
	}
	if s.AvoidAfter429Threshold != nil && (*s.AvoidAfter429Threshold < channel429AvoidLimits.ThresholdMin || *s.AvoidAfter429Threshold > channel429AvoidLimits.ThresholdMax) {
		return fmt.Errorf("avoid_after_429_threshold must be 1 or 2")
	}
	if s.AvoidAfter429CooldownSeconds != nil && (*s.AvoidAfter429CooldownSeconds < channel429AvoidLimits.CooldownMin || *s.AvoidAfter429CooldownSeconds > channel429AvoidLimits.CooldownMax) {
		return fmt.Errorf("avoid_after_429_cooldown_seconds must be an integer between %d and %d", channel429AvoidLimits.CooldownMin, channel429AvoidLimits.CooldownMax)
	}
	if s.MaxConcurrentRequests != nil && (*s.MaxConcurrentRequests < 0 || *s.MaxConcurrentRequests > MaxChannelConcurrentRequests) {
		return fmt.Errorf("max_concurrent_requests must be an integer between 0 and 1000000")
	}
	if s.UpstreamFirstByteTimeoutSeconds != nil && (*s.UpstreamFirstByteTimeoutSeconds < 0 || *s.UpstreamFirstByteTimeoutSeconds > MaxUpstreamFirstByteTimeoutSeconds) {
		return fmt.Errorf("upstream_first_byte_timeout_seconds must be an integer between 0 and 86400")
	}
	return nil
}

// ValidateHTTPTransport validates save-time HTTP transport channel settings.
func (s *ChannelSettings) ValidateHTTPTransport() error {
	if s == nil {
		return nil
	}
	protocol := strings.ToLower(strings.TrimSpace(s.HTTPProtocol))
	switch protocol {
	case "", HTTPProtocolAuto, HTTPProtocolHTTP1:
	default:
		return fmt.Errorf("invalid http_protocol: %s", s.HTTPProtocol)
	}
	if s.HTTP2ConnectionShards < 0 || s.HTTP2ConnectionShards > MaxHTTP2ConnectionShards {
		return fmt.Errorf("invalid http2_connection_shards: %d", s.HTTP2ConnectionShards)
	}
	if protocol == HTTPProtocolHTTP1 && s.HTTP2ConnectionShards > 1 {
		return fmt.Errorf("http2_connection_shards must be 1 when http_protocol is http1")
	}
	return nil
}

type VertexKeyType string

const (
	VertexKeyTypeJSON   VertexKeyType = "json"
	VertexKeyTypeAPIKey VertexKeyType = "api_key"
)

type AwsKeyType string

const (
	AwsKeyTypeAKSK   AwsKeyType = "ak_sk" // 默认
	AwsKeyTypeApiKey AwsKeyType = "api_key"
)

type AwsApiType string

const (
	AwsApiTypeInvokeModel AwsApiType = "invoke_model"
	AwsApiTypeMantle      AwsApiType = "mantle"
)

type ChannelOtherSettings struct {
	AzureResponsesVersion                 string                `json:"azure_responses_version,omitempty"`
	VertexKeyType                         VertexKeyType         `json:"vertex_key_type,omitempty"`    // "json" or "api_key"
	VertexProjectID                       string                `json:"vertex_project_id,omitempty"`  // 仅当 vertex_key_type=api_key 时使用；JSON 模式下从 service account 解析
	VertexAPIVersion                      string                `json:"vertex_api_version,omitempty"` // Google 模型（Gemini、Imagen）请求路径版本："v1"（默认）或 "v1beta1"
	OpenRouterEnterprise                  *bool                 `json:"openrouter_enterprise,omitempty"`
	ClaudeBetaQuery                       bool                  `json:"claude_beta_query,omitempty"`          // Claude 渠道是否强制追加 ?beta=true
	AllowServiceTier                      bool                  `json:"allow_service_tier,omitempty"`         // 是否允许 service_tier 透传（默认过滤以避免额外计费）
	AllowInferenceGeo                     bool                  `json:"allow_inference_geo,omitempty"`        // 是否允许 inference_geo 透传（仅 Claude，默认过滤以满足数据驻留合规
	AllowSpeed                            bool                  `json:"allow_speed,omitempty"`                // 是否允许 speed 透传（仅 Claude，默认过滤以避免意外切换推理速度模式）
	AllowSafetyIdentifier                 bool                  `json:"allow_safety_identifier,omitempty"`    // 是否允许 safety_identifier 透传（默认过滤以保护用户隐私）
	DisableStore                          bool                  `json:"disable_store,omitempty"`              // 是否禁用 store 透传（默认允许透传，禁用后可能导致 Codex 无法使用）
	AllowIncludeObfuscation               bool                  `json:"allow_include_obfuscation,omitempty"`  // 是否允许 stream_options.include_obfuscation 透传（默认过滤以避免关闭流混淆保护）
	DisableTaskPollingSleep               bool                  `json:"disable_task_polling_sleep,omitempty"` // 是否跳过异步任务轮询间隔
	AwsKeyType                            AwsKeyType            `json:"aws_key_type,omitempty"`
	AwsApiType                            AwsApiType            `json:"aws_api_type,omitempty"`
	UpstreamModelUpdateCheckEnabled       bool                  `json:"upstream_model_update_check_enabled,omitempty"`        // 是否检测上游模型更新
	UpstreamModelUpdateAutoSyncEnabled    bool                  `json:"upstream_model_update_auto_sync_enabled,omitempty"`    // 是否自动同步上游模型更新
	UpstreamModelUpdateLastCheckTime      int64                 `json:"upstream_model_update_last_check_time,omitempty"`      // 上次检测时间
	UpstreamModelUpdateLastDetectedModels []string              `json:"upstream_model_update_last_detected_models,omitempty"` // 上次检测到的可加入模型
	UpstreamModelUpdateLastRemovedModels  []string              `json:"upstream_model_update_last_removed_models,omitempty"`  // 上次检测到的可删除模型
	UpstreamModelUpdateIgnoredModels      []string              `json:"upstream_model_update_ignored_models,omitempty"`       // 手动忽略的模型
	AdvancedCustom                        *AdvancedCustomConfig `json:"advanced_custom,omitempty"`
	// OllamaOpenAIChat routes Ollama chat completions to the OpenAI-compatible
	// /v1/chat/completions endpoint. When unset, chat completions keep using
	// the native /api/chat protocol.
	OllamaOpenAIChat bool `json:"ollama_openai_chat,omitempty"`
	// ToolLossPolicy is a channel-level opt-in for request-phase conversion
	// rejection. Empty follows the default allow policy. Accepted values:
	// "", "allow", "safe", "strict".
	ToolLossPolicy string `json:"tool_loss_policy,omitempty"`
	// GroupModels limits the channel models each group can see. A missing or
	// empty entry means every channel model; entries are always intersected
	// with the channel models, so stale names are ignored.
	GroupModels map[string][]string `json:"group_models,omitempty"`
	// PluginConfig is the config a type-61 channel gives its plugin, checked
	// against the plugin's meta.channelConfig when the channel is saved.
	PluginConfig json.RawMessage `json:"plugin_config,omitempty"`
}

func (s *ChannelOtherSettings) IsOpenRouterEnterprise() bool {
	if s == nil || s.OpenRouterEnterprise == nil {
		return false
	}
	return *s.OpenRouterEnterprise
}

// ValidateToolLossPolicy validates the channel-level request-phase tool-loss
// policy. Empty keeps the default allow policy.
func (s *ChannelOtherSettings) ValidateToolLossPolicy() error {
	if s == nil {
		return nil
	}
	switch strings.TrimSpace(s.ToolLossPolicy) {
	case "", string(types.ConversionLossPolicyAllow), string(types.ConversionLossPolicySafe), string(types.ConversionLossPolicyStrict):
		return nil
	default:
		return fmt.Errorf("invalid tool_loss_policy: %s", s.ToolLossPolicy)
	}
}

const (
	AdvancedCustomConverterSGLangRerank                = "jina_rerank_to_sglang"
	advancedCustomConverterNone                        = "none"
	advancedCustomConverterClaudeMessagesToOpenAIChat  = "anthropic_messages_to_openai_chat_completions"
	advancedCustomConverterOpenAIChatToClaudeMessages  = "openai_chat_completions_to_anthropic_messages"
	advancedCustomConverterOpenAIChatToOpenAIResponses = "openai_chat_completions_to_openai_responses"
	advancedCustomConverterOpenAIResponsesToOpenAIChat = "openai_responses_to_openai_chat_completions"
	advancedCustomConverterOpenAIResponsesToGemini     = "openai_responses_to_gemini_generate_content"
	advancedCustomConverterGeminiContentToOpenAIChat   = "gemini_generate_content_to_openai_chat_completions"
	advancedCustomConverterOpenAIChatToGeminiContent   = "openai_chat_completions_to_gemini_generate_content"
	// Same values as relayconvert.ConverterClaudeMessagesToOpenAIResponses and
	// relayconvert.ConverterGeminiContentToOpenAIResponses.
	advancedCustomConverterClaudeMessagesToOpenAIResponses = "claude_messages_to_openai_responses"
	advancedCustomConverterGeminiContentToOpenAIResponses  = "gemini_generate_content_to_openai_responses"
)

const (
	AdvancedCustomAuthTypeNone   = "none"
	AdvancedCustomAuthTypeHeader = "header"
	AdvancedCustomAuthTypeQuery  = "query"
)

type AdvancedCustomConfig struct {
	Routes []AdvancedCustomRoute `json:"advanced_routes,omitempty"`
}

type AdvancedCustomRoute struct {
	IncomingPath           string                   `json:"incoming_path,omitempty"`
	UpstreamPath           string                   `json:"upstream_path,omitempty"`
	Converter              string                   `json:"converter,omitempty"`
	Models                 []string                 `json:"models,omitempty"`
	Auth                   *AdvancedCustomRouteAuth `json:"auth,omitempty"`
	PassThroughBodyEnabled bool                     `json:"pass_through_body_enabled,omitempty"`
}

// SupportsPassThroughBody reports whether the route converter leaves the request body untouched.
func (r AdvancedCustomRoute) SupportsPassThroughBody() bool {
	switch strings.TrimSpace(r.Converter) {
	case "", advancedCustomConverterNone, AdvancedCustomConverterSGLangRerank:
		return true
	default:
		return false
	}
}

type AdvancedCustomRouteAuth struct {
	Type  string `json:"type,omitempty"`
	Name  string `json:"name,omitempty"`
	Value string `json:"value,omitempty"`
}

const (
	advancedCustomModelPlaceholder = "{model}"
	advancedCustomModelRegexPrefix = "re:"
)

const (
	advancedCustomEndpointPathOpenAIChat             = "/v1/chat/completions"
	advancedCustomEndpointPathOpenAIResponses        = "/v1/responses"
	advancedCustomEndpointPathOpenAIResponsesCompact = "/v1/responses/compact"
	advancedCustomEndpointPathOpenAIAlphaSearch      = "/v1/alpha/search"
	advancedCustomEndpointPathDeepSeekToolsSearch    = "/v1/tools/search"
	advancedCustomEndpointPathDeepSeekToolsFetch     = "/v1/tools/fetch"
	advancedCustomEndpointPathClaudeMessages         = "/v1/messages"
	advancedCustomEndpointPathJinaRerank             = "/v1/rerank"
	advancedCustomEndpointPathImageGeneration        = "/v1/images/generations"
	advancedCustomEndpointPathEmbeddings             = "/v1/embeddings"
)

const (
	// AdvancedCustomModelListPath identifies the optional OpenAI Models discovery route.
	AdvancedCustomModelListPath = "/v1/models"
	// AdvancedCustomBalancePath identifies the optional balance lookup route used by channel management.
	AdvancedCustomBalancePath = "/v1/dashboard/billing/credit_grants"
)

// AcceptsModel reports whether the route's Models list admits model, as
// MatchPathForModel matches it; an empty list admits every model.
func (r AdvancedCustomRoute) AcceptsModel(model string) bool {
	return matchAdvancedCustomRouteModel(r.Models, strings.TrimSpace(model))
}

// IsNative reports whether the route forwards requests without protocol
// conversion. Validate normalizes an empty converter to none, but callers may
// see configurations that were never saved.
func (r AdvancedCustomRoute) IsNative() bool {
	converter := strings.TrimSpace(r.Converter)
	return converter == "" || converter == advancedCustomConverterNone
}

// MatchPath returns the first route whose IncomingPath matches requestPath.
// Matching mirrors the relay adaptor: exact match, {model} placeholder, and
// :generateContent <-> :streamGenerateContent equivalence.
func (c *AdvancedCustomConfig) MatchPath(requestPath string) (AdvancedCustomRoute, bool) {
	if c == nil {
		return AdvancedCustomRoute{}, false
	}
	for _, route := range c.Routes {
		if matchAdvancedCustomIncomingPath(strings.TrimSpace(route.IncomingPath), requestPath) {
			return route, true
		}
	}
	return AdvancedCustomRoute{}, false
}

// MatchPathForModel returns the first route whose IncomingPath and Models match.
// An empty Models list is a catch-all fallback for that incoming path.
func (c *AdvancedCustomConfig) MatchPathForModel(requestPath string, model string) (AdvancedCustomRoute, bool) {
	if c == nil {
		return AdvancedCustomRoute{}, false
	}
	model = strings.TrimSpace(model)
	for _, route := range c.Routes {
		if matchAdvancedCustomIncomingPath(strings.TrimSpace(route.IncomingPath), requestPath) &&
			matchAdvancedCustomRouteModel(route.Models, model) {
			return route, true
		}
	}
	return AdvancedCustomRoute{}, false
}

// ModelListRoute returns the explicitly configured OpenAI Models discovery route.
// Template routes that merely happen to match /v1/models are not discovery routes.
func (c *AdvancedCustomConfig) ModelListRoute() (AdvancedCustomRoute, bool) {
	if c == nil {
		return AdvancedCustomRoute{}, false
	}
	for _, route := range c.Routes {
		if strings.TrimSpace(route.IncomingPath) == AdvancedCustomModelListPath {
			return route, true
		}
	}
	return AdvancedCustomRoute{}, false
}

// BalanceRoute returns the explicitly configured channel-management balance route.
func (c *AdvancedCustomConfig) BalanceRoute() (AdvancedCustomRoute, bool) {
	if c == nil {
		return AdvancedCustomRoute{}, false
	}
	for _, route := range c.Routes {
		if strings.TrimSpace(route.IncomingPath) == AdvancedCustomBalancePath {
			return route, true
		}
	}
	return AdvancedCustomRoute{}, false
}

// SupportsPath reports whether any route matches requestPath.
func (c *AdvancedCustomConfig) SupportsPath(requestPath string) bool {
	_, ok := c.MatchPath(requestPath)
	return ok
}

// SupportsPathForModel reports whether any route matches requestPath and model.
func (c *AdvancedCustomConfig) SupportsPathForModel(requestPath string, model string) bool {
	_, ok := c.MatchPathForModel(requestPath, model)
	return ok
}

func (c *AdvancedCustomConfig) SupportedEndpointTypesForModel(model string) []types.EndpointType {
	if c == nil {
		return nil
	}
	model = strings.TrimSpace(model)
	endpoints := make([]types.EndpointType, 0, len(c.Routes))
	seen := make(map[types.EndpointType]struct{}, len(c.Routes))
	for _, route := range c.Routes {
		if !matchAdvancedCustomRouteModel(route.Models, model) {
			continue
		}
		endpointType, ok := advancedCustomEndpointTypeFromIncomingPath(strings.TrimSpace(route.IncomingPath))
		if !ok {
			continue
		}
		if _, exists := seen[endpointType]; exists {
			continue
		}
		seen[endpointType] = struct{}{}
		endpoints = append(endpoints, endpointType)
	}
	return endpoints
}

func advancedCustomEndpointTypeFromIncomingPath(incomingPath string) (types.EndpointType, bool) {
	switch incomingPath {
	case advancedCustomEndpointPathOpenAIChat:
		return types.EndpointTypeOpenAI, true
	case advancedCustomEndpointPathOpenAIResponses:
		return types.EndpointTypeOpenAIResponse, true
	case advancedCustomEndpointPathOpenAIResponsesCompact:
		return types.EndpointTypeOpenAIResponseCompact, true
	case advancedCustomEndpointPathOpenAIAlphaSearch:
		return types.EndpointTypeOpenAIAlphaSearch, true
	case advancedCustomEndpointPathDeepSeekToolsSearch:
		return types.EndpointTypeDeepSeekToolsSearch, true
	case advancedCustomEndpointPathDeepSeekToolsFetch:
		return types.EndpointTypeDeepSeekToolsFetch, true
	case advancedCustomEndpointPathClaudeMessages:
		return types.EndpointTypeAnthropic, true
	case advancedCustomEndpointPathJinaRerank:
		return types.EndpointTypeJinaRerank, true
	case advancedCustomEndpointPathImageGeneration:
		return types.EndpointTypeImageGeneration, true
	case advancedCustomEndpointPathEmbeddings:
		return types.EndpointTypeEmbeddings, true
	default:
		if isAdvancedCustomGeminiIncomingPath(incomingPath) {
			return types.EndpointTypeGemini, true
		}
		return "", false
	}
}

func isAdvancedCustomGeminiIncomingPath(incomingPath string) bool {
	if !strings.HasPrefix(incomingPath, "/v1beta/models/") {
		return false
	}
	return strings.Contains(incomingPath, ":generateContent") || strings.Contains(incomingPath, ":streamGenerateContent")
}

func matchAdvancedCustomRouteModel(models []string, model string) bool {
	normalizedModels := normalizeAdvancedCustomRouteModels(models)
	if len(normalizedModels) == 0 {
		return true
	}
	for _, allowedModel := range normalizedModels {
		if matchAdvancedCustomRouteModelRule(allowedModel, model) {
			return true
		}
	}
	return false
}

// advancedCustomModelRegexCache caches compiled route model patterns. Route model
// matching runs on the request hot path (distributor affinity, ability filtering,
// channel cache filtering, adaptor resolve), so patterns must not be recompiled per
// request. Invalid patterns are cached as nil to avoid recompiling them as well.
var advancedCustomModelRegexCache sync.Map // pattern string -> *regexp.Regexp (nil when invalid)

func compileAdvancedCustomModelRegex(pattern string) *regexp.Regexp {
	if cached, ok := advancedCustomModelRegexCache.Load(pattern); ok {
		re, _ := cached.(*regexp.Regexp)
		return re
	}
	re, err := regexp.Compile(pattern)
	if err != nil {
		re = nil
	}
	advancedCustomModelRegexCache.Store(pattern, re)
	return re
}

func matchAdvancedCustomRouteModelRule(rule string, model string) bool {
	if !strings.HasPrefix(rule, advancedCustomModelRegexPrefix) {
		return rule == model
	}
	pattern := strings.TrimPrefix(rule, advancedCustomModelRegexPrefix)
	if pattern == "" {
		return false
	}
	re := compileAdvancedCustomModelRegex(pattern)
	return re != nil && re.MatchString(model)
}

func matchAdvancedCustomIncomingPath(configuredPath string, requestPath string) bool {
	if matchAdvancedCustomIncomingPathTemplate(configuredPath, requestPath) {
		return true
	}
	if strings.Contains(configuredPath, ":generateContent") {
		streamPath := strings.Replace(configuredPath, ":generateContent", ":streamGenerateContent", 1)
		return matchAdvancedCustomIncomingPathTemplate(streamPath, requestPath)
	}
	return false
}

func matchAdvancedCustomIncomingPathTemplate(configuredPath string, requestPath string) bool {
	if !strings.Contains(configuredPath, advancedCustomModelPlaceholder) {
		return configuredPath == requestPath
	}

	parts := strings.Split(configuredPath, advancedCustomModelPlaceholder)
	if len(parts) != 2 {
		return false
	}
	if !strings.HasPrefix(requestPath, parts[0]) || !strings.HasSuffix(requestPath, parts[1]) {
		return false
	}

	model := strings.TrimSuffix(strings.TrimPrefix(requestPath, parts[0]), parts[1])
	return model != "" && !strings.Contains(model, "/")
}

func IsAdvancedCustomConverterAllowed(converter string) bool {
	switch converter {
	case advancedCustomConverterNone,
		AdvancedCustomConverterSGLangRerank,
		advancedCustomConverterClaudeMessagesToOpenAIChat,
		advancedCustomConverterOpenAIChatToClaudeMessages,
		advancedCustomConverterOpenAIChatToOpenAIResponses,
		advancedCustomConverterOpenAIResponsesToOpenAIChat,
		advancedCustomConverterOpenAIResponsesToGemini,
		advancedCustomConverterGeminiContentToOpenAIChat,
		advancedCustomConverterOpenAIChatToGeminiContent,
		advancedCustomConverterClaudeMessagesToOpenAIResponses,
		advancedCustomConverterGeminiContentToOpenAIResponses:
		return true
	default:
		return false
	}
}

func (c *AdvancedCustomConfig) Validate() error {
	if c == nil {
		return fmt.Errorf("advanced_custom is required")
	}
	if len(c.Routes) == 0 {
		return fmt.Errorf("advanced_custom requires at least one route")
	}

	paths := make(map[string]*advancedCustomPathModelState, len(c.Routes))
	modelListRouteIndex := -1
	balanceRouteIndex := -1
	for i := range c.Routes {
		route := c.Routes[i]
		route.IncomingPath = strings.TrimSpace(route.IncomingPath)
		upstreamPath := strings.TrimSpace(route.UpstreamPath)
		route.Converter = strings.TrimSpace(route.Converter)
		if route.Converter == "" {
			route.Converter = advancedCustomConverterNone
		}

		if route.IncomingPath == "" {
			return fmt.Errorf("advanced_custom.advanced_routes[%d].incoming_path is required", i)
		}
		if !strings.HasPrefix(route.IncomingPath, "/") {
			return fmt.Errorf("advanced_custom.advanced_routes[%d].incoming_path must start with /", i)
		}
		if strings.Contains(route.IncomingPath, "?") {
			return fmt.Errorf("advanced_custom.advanced_routes[%d].incoming_path must not include query", i)
		}
		if route.IncomingPath == AdvancedCustomModelListPath || route.IncomingPath == AdvancedCustomBalancePath {
			managementRouteName := route.IncomingPath
			previousIndex := modelListRouteIndex
			if route.IncomingPath == AdvancedCustomBalancePath {
				previousIndex = balanceRouteIndex
			}
			if previousIndex >= 0 {
				return fmt.Errorf("advanced_custom.advanced_routes[%d] duplicates the %s route at advanced_routes[%d]", i, managementRouteName, previousIndex)
			}
			if route.IncomingPath == AdvancedCustomModelListPath {
				modelListRouteIndex = i
			} else {
				balanceRouteIndex = i
			}
			if len(normalizeAdvancedCustomRouteModels(route.Models)) > 0 {
				return fmt.Errorf("advanced_custom.advanced_routes[%d].models must be empty for %s", i, managementRouteName)
			}
			if route.Converter != advancedCustomConverterNone {
				return fmt.Errorf("advanced_custom.advanced_routes[%d].converter must be none for %s", i, managementRouteName)
			}
			if strings.Contains(upstreamPath, advancedCustomModelPlaceholder) {
				return fmt.Errorf("advanced_custom.advanced_routes[%d].upstream_path must not contain %s for %s", i, advancedCustomModelPlaceholder, managementRouteName)
			}
			if route.PassThroughBodyEnabled {
				return fmt.Errorf("advanced_custom.advanced_routes[%d].pass_through_body_enabled must be false for %s", i, managementRouteName)
			}
		}
		if err := validateAdvancedCustomRouteModels(i, route.IncomingPath, route.Models, paths); err != nil {
			return err
		}

		if upstreamPath == "" {
			return fmt.Errorf("advanced_custom.advanced_routes[%d].upstream_path is required", i)
		}
		if err := validateAdvancedCustomUpstreamTarget(i, upstreamPath); err != nil {
			return err
		}

		if !IsAdvancedCustomConverterAllowed(route.Converter) {
			return fmt.Errorf("advanced_custom.advanced_routes[%d].converter is not registered: %s", i, route.Converter)
		}
		if err := validateAdvancedCustomConverterPath(i, route.IncomingPath, route.Converter); err != nil {
			return err
		}
		if route.PassThroughBodyEnabled && !route.SupportsPassThroughBody() {
			return fmt.Errorf("advanced_custom.advanced_routes[%d].pass_through_body_enabled requires converter none: %s", i, route.Converter)
		}
		if err := validateAdvancedCustomRouteAuth(i, route.Auth); err != nil {
			return err
		}
	}

	return nil
}

type advancedCustomPathModelState struct {
	catchAllIndex int
	modelIndexes  map[string]int
}

func validateAdvancedCustomRouteModels(index int, incomingPath string, models []string, paths map[string]*advancedCustomPathModelState) error {
	state := paths[incomingPath]
	if state == nil {
		state = &advancedCustomPathModelState{
			catchAllIndex: -1,
			modelIndexes:  make(map[string]int),
		}
		paths[incomingPath] = state
	}

	normalizedModels := normalizeAdvancedCustomRouteModels(models)
	if len(normalizedModels) == 0 {
		if state.catchAllIndex >= 0 {
			return fmt.Errorf("advanced_custom.advanced_routes[%d].models catch-all already exists for incoming_path: %s", index, incomingPath)
		}
		state.catchAllIndex = index
		return nil
	}

	if state.catchAllIndex >= 0 {
		return fmt.Errorf("advanced_custom.advanced_routes[%d].models catch-all route must be last for incoming_path: %s", index, incomingPath)
	}

	seenInRoute := make(map[string]struct{}, len(normalizedModels))
	for _, model := range normalizedModels {
		if err := validateAdvancedCustomRouteModelRule(index, incomingPath, model); err != nil {
			return err
		}
		if _, exists := seenInRoute[model]; exists {
			return fmt.Errorf("advanced_custom.advanced_routes[%d].models contains duplicate model for incoming_path %s: %s", index, incomingPath, model)
		}
		seenInRoute[model] = struct{}{}
		if existingIndex, exists := state.modelIndexes[model]; exists {
			return fmt.Errorf("advanced_custom.advanced_routes[%d].models overlaps with advanced_routes[%d] for incoming_path %s: %s", index, existingIndex, incomingPath, model)
		}
		state.modelIndexes[model] = index
	}
	return nil
}

func validateAdvancedCustomRouteModelRule(index int, incomingPath string, model string) error {
	if !strings.HasPrefix(model, advancedCustomModelRegexPrefix) {
		return nil
	}
	pattern := strings.TrimPrefix(model, advancedCustomModelRegexPrefix)
	if pattern == "" {
		return fmt.Errorf("advanced_custom.advanced_routes[%d].models regex is empty for incoming_path %s: %s", index, incomingPath, model)
	}
	if _, err := regexp.Compile(pattern); err != nil {
		return fmt.Errorf("advanced_custom.advanced_routes[%d].models regex is invalid for incoming_path %s: %s", index, incomingPath, model)
	}
	return nil
}

func normalizeAdvancedCustomRouteModels(models []string) []string {
	if len(models) == 0 {
		return nil
	}
	normalized := make([]string, 0, len(models))
	for _, model := range models {
		model = strings.TrimSpace(model)
		if model != "" {
			normalized = append(normalized, model)
		}
	}
	return normalized
}

func validateAdvancedCustomUpstreamTarget(index int, upstreamPath string) error {
	if strings.HasPrefix(upstreamPath, "/") {
		if strings.HasPrefix(upstreamPath, "//") {
			return fmt.Errorf("advanced_custom.advanced_routes[%d].upstream_path must be a full URL or a path starting with /", index)
		}
		return nil
	}

	parsedURL, err := url.Parse(upstreamPath)
	if err != nil || parsedURL.Scheme == "" || parsedURL.Host == "" {
		return fmt.Errorf("advanced_custom.advanced_routes[%d].upstream_path must be a full URL or a path starting with /", index)
	}
	if !strings.EqualFold(parsedURL.Scheme, "http") && !strings.EqualFold(parsedURL.Scheme, "https") {
		return fmt.Errorf("advanced_custom.advanced_routes[%d].upstream_path must use http or https", index)
	}
	return nil
}

func validateAdvancedCustomConverterPath(index int, incomingPath string, converter string) error {
	if converter == AdvancedCustomConverterSGLangRerank && (incomingPath == "/v1/rerank" || incomingPath == "/rerank") {
		return nil
	}
	if incomingPath == advancedCustomEndpointPathOpenAIAlphaSearch {
		if converter == advancedCustomConverterNone {
			return nil
		}
		return fmt.Errorf("advanced_custom.advanced_routes[%d].converter does not match incoming_path: %s", index, converter)
	}
	switch converter {
	case advancedCustomConverterNone:
		return nil
	case advancedCustomConverterClaudeMessagesToOpenAIChat,
		advancedCustomConverterClaudeMessagesToOpenAIResponses:
		if incomingPath == "/v1/messages" {
			return nil
		}
	case advancedCustomConverterOpenAIChatToClaudeMessages,
		advancedCustomConverterOpenAIChatToOpenAIResponses,
		advancedCustomConverterOpenAIChatToGeminiContent:
		if incomingPath == "/v1/chat/completions" {
			return nil
		}
	case advancedCustomConverterOpenAIResponsesToOpenAIChat:
		if incomingPath == "/v1/responses" {
			return nil
		}
	case advancedCustomConverterOpenAIResponsesToGemini:
		if incomingPath == "/v1/responses" {
			return nil
		}
	case advancedCustomConverterGeminiContentToOpenAIChat,
		advancedCustomConverterGeminiContentToOpenAIResponses:
		if strings.Contains(incomingPath, ":generateContent") || strings.Contains(incomingPath, ":streamGenerateContent") {
			return nil
		}
	}
	return fmt.Errorf("advanced_custom.advanced_routes[%d].converter does not match incoming_path: %s", index, converter)
}

func validateAdvancedCustomRouteAuth(index int, auth *AdvancedCustomRouteAuth) error {
	if auth == nil {
		return nil
	}
	authType := strings.TrimSpace(auth.Type)
	switch authType {
	case AdvancedCustomAuthTypeNone:
		return nil
	case AdvancedCustomAuthTypeHeader, AdvancedCustomAuthTypeQuery:
		if strings.TrimSpace(auth.Name) == "" {
			return fmt.Errorf("advanced_custom.advanced_routes[%d].auth.name is required", index)
		}
		if strings.TrimSpace(auth.Value) == "" {
			return fmt.Errorf("advanced_custom.advanced_routes[%d].auth.value is required", index)
		}
		return nil
	default:
		return fmt.Errorf("advanced_custom.advanced_routes[%d].auth.type is invalid: %s", index, auth.Type)
	}
}
