package service

import (
	"context"
	"hash/fnv"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/MoeForge/moego/ojson"
	"github.com/MoeForge/moego/regexp"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/cachex"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"
	"github.com/samber/hot"
)

const (
	ginKeyChannelAffinityCacheKey    = "channel_affinity_cache_key"
	ginKeyChannelAffinityTTLSeconds  = "channel_affinity_ttl_seconds"
	ginKeyChannelAffinityMeta        = "channel_affinity_meta"
	ginKeyChannelAffinityLogInfo     = "channel_affinity_log_info"
	ginKeyChannelAffinitySkipRetry   = "channel_affinity_skip_retry_on_failure"
	ginKeyChannelAffinityRetryOffset = "channel_affinity_retry_offset"

	channelAffinityCacheNamespace           = "new-api:channel_affinity:v1"
	channelAffinityKeyEntryCacheNamespace   = "new-api:channel_affinity_key:v1"
	channelAffinityUsageCacheStatsNamespace = "new-api:channel_affinity_usage_cache_stats:v1"
)

var (
	channelAffinityCacheOnce     sync.Once
	channelAffinityCache         *cachex.HybridCache[int]
	channelAffinityKeyEntryCache *cachex.HybridCache[int64]
	channelAffinityFailureCache  *cachex.HybridCache[int]
	channelAffinityFailureLocks  [64]sync.Mutex

	channelAffinityUsageCacheStatsOnce  sync.Once
	channelAffinityUsageCacheStatsCache *cachex.HybridCache[ChannelAffinityUsageCacheCounters]

	channelAffinityRegexCache sync.Map // map[string]*regexp.Regexp
)

type channelAffinityMeta struct {
	CacheKey       string
	TTLSeconds     int
	RuleName       string
	SkipRetry      bool
	ParamTemplate  map[string]any
	KeySourceType  string
	KeySourceKey   string
	KeySourcePath  string
	KeyHint        string
	KeyFingerprint string
	ProducerScope  []string
	UsingGroup     string
	ModelName      string
	RequestPath    string
}

type ChannelAffinityStatsContext struct {
	RuleName       string
	UsingGroup     string
	KeyFingerprint string
	TTLSeconds     int64
}

const (
	cacheTokenRateModeCachedOverPrompt           = "cached_over_prompt"
	cacheTokenRateModeCachedOverPromptPlusCached = "cached_over_prompt_plus_cached"
	cacheTokenRateModeMixed                      = "mixed"
)

type ChannelAffinityCacheStats struct {
	Enabled       bool           `json:"enabled"`
	Total         int            `json:"total"`
	Unknown       int            `json:"unknown"`
	ByRuleName    map[string]int `json:"by_rule_name"`
	CacheCapacity int            `json:"cache_capacity"`
	CacheAlgo     string         `json:"cache_algo"`
}

func getChannelAffinityCache() *cachex.HybridCache[int] {
	channelAffinityCacheOnce.Do(func() {
		setting := operation_setting.GetChannelAffinitySetting()
		capacity := setting.MaxEntries
		if capacity <= 0 {
			capacity = 100_000
		}
		defaultTTLSeconds := setting.DefaultTTLSeconds
		if defaultTTLSeconds <= 0 {
			defaultTTLSeconds = 3600
		}

		channelAffinityCache = cachex.NewHybridCache[int](cachex.HybridCacheConfig[int]{
			Namespace: cachex.Namespace(channelAffinityCacheNamespace),
			Redis:     common.RDB,
			RedisEnabled: func() bool {
				return common.RedisEnabled && common.RDB != nil
			},
			RedisCodec: cachex.IntCodec{},
			Memory: func() *hot.HotCache[string, int] {
				return hot.NewHotCache[string, int](hot.LRU, capacity).
					WithTTL(time.Duration(defaultTTLSeconds) * time.Second).
					WithJanitor().
					Build()
			},
		})
		// The companion Key-entry binding lives under its own namespace so a
		// rolling upgrade keeps the existing channel-only int cache readable.
		channelAffinityKeyEntryCache = cachex.NewHybridCache[int64](cachex.HybridCacheConfig[int64]{
			Namespace: cachex.Namespace(channelAffinityKeyEntryCacheNamespace),
			Redis:     common.RDB,
			RedisEnabled: func() bool {
				return common.RedisEnabled && common.RDB != nil
			},
			RedisCodec: cachex.Int64Codec{},
			Memory: func() *hot.HotCache[string, int64] {
				return hot.NewHotCache[string, int64](hot.LRU, capacity).
					WithTTL(time.Duration(defaultTTLSeconds) * time.Second).
					WithJanitor().
					Build()
			},
		})
		channelAffinityFailureCache = cachex.NewHybridCache[int](cachex.HybridCacheConfig[int]{
			Namespace:    "new-api:channel_affinity_failures:v1",
			Redis:        common.RDB,
			RedisEnabled: func() bool { return common.RedisEnabled && common.RDB != nil },
			RedisCodec:   cachex.IntCodec{},
			Memory: func() *hot.HotCache[string, int] {
				return hot.NewHotCache[string, int](hot.LRU, capacity).
					WithTTL(time.Duration(defaultTTLSeconds) * time.Second).WithJanitor().Build()
			},
		})
	})
	return channelAffinityCache
}

func getChannelAffinityKeyEntryCache() *cachex.HybridCache[int64] {
	getChannelAffinityCache()
	return channelAffinityKeyEntryCache
}

// GetPreferredKeyEntryByAffinity returns the Key entry bound alongside the
// session's channel affinity, if any. Callers validate the entry against the
// current channel state before forcing it.
func GetPreferredKeyEntryByAffinity(c *gin.Context) (int64, bool) {
	if c == nil {
		return 0, false
	}
	meta, ok := getChannelAffinityMeta(c)
	if !ok || meta.CacheKey == "" {
		return 0, false
	}
	entryID, found, err := getChannelAffinityKeyEntryCache().Get(meta.CacheKey)
	if err != nil {
		common.SysError(common.LogText("channel affinity key entry cache get failed: key=%s, err=%v", meta.CacheKey, err))
		return 0, false
	}
	if !found || entryID <= 0 {
		return 0, false
	}
	return entryID, true
}

func GetChannelAffinityCacheStats() ChannelAffinityCacheStats {
	setting := operation_setting.GetChannelAffinitySetting()
	if setting == nil {
		return ChannelAffinityCacheStats{
			Enabled:    false,
			Total:      0,
			Unknown:    0,
			ByRuleName: map[string]int{},
		}
	}

	cache := getChannelAffinityCache()
	mainCap, _ := cache.Capacity()
	mainAlgo, _ := cache.Algorithm()

	rules := setting.Rules
	ruleByName := make(map[string]operation_setting.ChannelAffinityRule, len(rules))
	for _, r := range rules {
		name := strings.TrimSpace(r.Name)
		if name == "" {
			continue
		}
		if !r.IncludeRuleName {
			continue
		}
		ruleByName[name] = r
	}

	byRuleName := make(map[string]int, len(ruleByName))
	for name := range ruleByName {
		byRuleName[name] = 0
	}

	keys, err := cache.Keys()
	if err != nil {
		common.SysError(common.LogText("channel affinity cache list keys failed: err=%v", err))
		keys = nil
	}
	total := len(keys)
	unknown := 0
	for _, k := range keys {
		prefix := channelAffinityCacheNamespace + ":"
		if !strings.HasPrefix(k, prefix) {
			unknown++
			continue
		}
		rest := strings.TrimPrefix(k, prefix)
		parts := strings.Split(rest, ":")
		if len(parts) < 2 {
			unknown++
			continue
		}
		ruleName := parts[0]
		rule, ok := ruleByName[ruleName]
		if !ok {
			unknown++
			continue
		}
		if rule.IncludeModelName {
			if len(parts) < 3 {
				unknown++
				continue
			}
		}
		if rule.IncludeUsingGroup {
			minParts := 3
			if rule.IncludeModelName {
				minParts = 4
			}
			if len(parts) < minParts {
				unknown++
				continue
			}
		}
		byRuleName[ruleName]++
	}

	return ChannelAffinityCacheStats{
		Enabled:       setting.Enabled,
		Total:         total,
		Unknown:       unknown,
		ByRuleName:    byRuleName,
		CacheCapacity: mainCap,
		CacheAlgo:     mainAlgo,
	}
}

func ClearChannelAffinityCacheAll() int {
	cache := getChannelAffinityCache()
	keys, err := cache.Keys()
	if err != nil {
		common.SysError(common.LogText("channel affinity cache list keys failed: err=%v", err))
		keys = nil
	}
	if len(keys) > 0 {
		if _, err := cache.DeleteMany(keys); err != nil {
			common.SysError(common.LogText("channel affinity cache delete many failed: err=%v", err))
		}
	}
	keyEntryCache := getChannelAffinityKeyEntryCache()
	if keyEntryKeys, keyErr := keyEntryCache.Keys(); keyErr != nil {
		common.SysError(common.LogText("channel affinity key entry cache list keys failed: err=%v", keyErr))
	} else if len(keyEntryKeys) > 0 {
		if _, err := keyEntryCache.DeleteMany(keyEntryKeys); err != nil {
			common.SysError(common.LogText("channel affinity key entry cache delete many failed: err=%v", err))
		}
	}
	return len(keys)
}

func ClearChannelAffinityCacheByRuleName(ruleName string) (int, error) {
	ruleName = strings.TrimSpace(ruleName)
	if ruleName == "" {
		return 0, common.NewMessage("rule_name cannot be empty")
	}

	setting := operation_setting.GetChannelAffinitySetting()
	if setting == nil {
		return 0, common.NewMessage("Channel affinity settings are not initialized")
	}

	var matchedRule *operation_setting.ChannelAffinityRule
	for i := range setting.Rules {
		r := &setting.Rules[i]
		if strings.TrimSpace(r.Name) != ruleName {
			continue
		}
		matchedRule = r
		break
	}
	if matchedRule == nil {
		return 0, common.NewMessage("Unknown rule name")
	}
	if !matchedRule.IncludeRuleName {
		return 0, common.NewMessage("This rule does not have include_rule_name enabled, so its cache cannot be cleared by rule")
	}

	cache := getChannelAffinityCache()
	deleted, err := cache.DeleteByPrefix(ruleName)
	if err != nil {
		return 0, err
	}
	if _, keyErr := getChannelAffinityKeyEntryCache().DeleteByPrefix(ruleName); keyErr != nil {
		return deleted, keyErr
	}
	return deleted, nil
}

func matchAnyRegexCached(patterns []string, s string) bool {
	if len(patterns) == 0 || s == "" {
		return false
	}
	for _, pattern := range patterns {
		if pattern == "" {
			continue
		}
		re, ok := channelAffinityRegexCache.Load(pattern)
		if !ok {
			compiled, err := regexp.Compile(pattern)
			if err != nil {
				continue
			}
			re = compiled
			channelAffinityRegexCache.Store(pattern, re)
		}
		if re.(*regexp.Regexp).MatchString(s) {
			return true
		}
	}
	return false
}

func matchAnyIncludeFold(patterns []string, s string) bool {
	if len(patterns) == 0 || s == "" {
		return false
	}
	sLower := strings.ToLower(s)
	for _, p := range patterns {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if strings.Contains(sLower, strings.ToLower(p)) {
			return true
		}
	}
	return false
}

func extractChannelAffinityValue(c *gin.Context, src operation_setting.ChannelAffinityKeySource) string {
	switch src.Type {
	case "context_int":
		if src.Key == "" {
			return ""
		}
		v := c.GetInt(src.Key)
		if v <= 0 {
			return ""
		}
		return strconv.Itoa(v)
	case "context_string":
		if src.Key == "" {
			return ""
		}
		return strings.TrimSpace(c.GetString(src.Key))
	case "request_header":
		if c == nil || c.Request == nil || src.Key == "" {
			return ""
		}
		return strings.TrimSpace(c.Request.Header.Get(src.Key))
	case "gjson":
		if src.Path == "" {
			return ""
		}
		storage, err := common.GetBodyStorage(c)
		if err != nil {
			return ""
		}
		var res ojson.Result
		responsesScope := c != nil && c.Request != nil && c.Request.Method == "POST" &&
			c.Request.URL != nil && c.Request.URL.Path == "/v1/responses"
		if responsesScope && strings.EqualFold(src.Path, "prompt_cache_key") {
			raw, err := storage.Bytes()
			if err != nil {
				return ""
			}
			// OpenAI Responses DTO decoding accepts field-name case variants
			// and applies the final duplicate member. Keep durable affinity
			// scope aligned with that effective value.
			ojson.ParseBytes(raw).ForEach(func(key, value ojson.Result) bool {
				if strings.EqualFold(key.String(), src.Path) {
					res = value
				}
				return true
			})
		} else {
			values, err := common.ReadBodyJSONFields(storage, src.Path)
			if err != nil {
				return ""
			}
			res = values[0]
		}
		if !res.Exists() {
			return ""
		}
		switch res.Type {
		case ojson.String, ojson.Number, ojson.True, ojson.False:
			return strings.TrimSpace(res.String())
		default:
			return strings.TrimSpace(res.Raw)
		}
	default:
		return ""
	}
}

func buildChannelAffinityCacheKeySuffix(rule operation_setting.ChannelAffinityRule, modelName string, usingGroup string, affinityValue string) string {
	parts := make([]string, 0, 4)
	if rule.IncludeRuleName && rule.Name != "" {
		parts = append(parts, rule.Name)
	}
	if rule.IncludeModelName && modelName != "" {
		parts = append(parts, modelName)
	}
	if rule.IncludeUsingGroup && usingGroup != "" {
		parts = append(parts, usingGroup)
	}
	parts = append(parts, affinityValue)
	return strings.Join(parts, ":")
}

func setChannelAffinityContext(c *gin.Context, meta channelAffinityMeta) {
	c.Set(ginKeyChannelAffinityCacheKey, meta.CacheKey)
	c.Set(ginKeyChannelAffinityTTLSeconds, meta.TTLSeconds)
	c.Set(ginKeyChannelAffinityMeta, meta)
}

func getChannelAffinityContext(c *gin.Context) (string, int, bool) {
	keyAny, ok := c.Get(ginKeyChannelAffinityCacheKey)
	if !ok {
		return "", 0, false
	}
	key, ok := keyAny.(string)
	if !ok || key == "" {
		return "", 0, false
	}
	ttlAny, ok := c.Get(ginKeyChannelAffinityTTLSeconds)
	if !ok {
		return key, 0, true
	}
	ttlSeconds, _ := ttlAny.(int)
	return key, ttlSeconds, true
}

func getChannelAffinityMeta(c *gin.Context) (channelAffinityMeta, bool) {
	anyMeta, ok := c.Get(ginKeyChannelAffinityMeta)
	if !ok {
		return channelAffinityMeta{}, false
	}
	meta, ok := anyMeta.(channelAffinityMeta)
	if !ok {
		return channelAffinityMeta{}, false
	}
	return meta, true
}

func GetChannelAffinityStatsContext(c *gin.Context) (ChannelAffinityStatsContext, bool) {
	if c == nil {
		return ChannelAffinityStatsContext{}, false
	}
	meta, ok := getChannelAffinityMeta(c)
	if !ok {
		return ChannelAffinityStatsContext{}, false
	}
	ruleName := strings.TrimSpace(meta.RuleName)
	keyFp := strings.TrimSpace(meta.KeyFingerprint)
	usingGroup := strings.TrimSpace(meta.UsingGroup)
	if ruleName == "" || keyFp == "" {
		return ChannelAffinityStatsContext{}, false
	}
	ttlSeconds := int64(meta.TTLSeconds)
	if ttlSeconds <= 0 {
		return ChannelAffinityStatsContext{}, false
	}
	return ChannelAffinityStatsContext{
		RuleName:       ruleName,
		UsingGroup:     usingGroup,
		KeyFingerprint: keyFp,
		TTLSeconds:     ttlSeconds,
	}, true
}

func affinityFingerprint(s string) string {
	if s == "" {
		return ""
	}
	hex := common.Sha1([]byte(s))
	if len(hex) >= 8 {
		return hex[:8]
	}
	return hex
}

func buildChannelAffinityKeyHint(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "\r", " ")
	if len(s) <= 12 {
		return s
	}
	return s[:4] + "..." + s[len(s)-4:]
}

func cloneStringAnyMap(src map[string]any) map[string]any {
	if len(src) == 0 {
		return map[string]any{}
	}
	dst := make(map[string]any, len(src))
	maps.Copy(dst, src)
	return dst
}

func mergeChannelOverride(base map[string]any, tpl map[string]any) map[string]any {
	if len(base) == 0 && len(tpl) == 0 {
		return map[string]any{}
	}
	if len(tpl) == 0 {
		return base
	}
	out := cloneStringAnyMap(base)
	for k, v := range tpl {
		if strings.EqualFold(strings.TrimSpace(k), "operations") {
			baseOps, hasBaseOps := extractParamOperations(out[k])
			tplOps, hasTplOps := extractParamOperations(v)
			if hasTplOps {
				if hasBaseOps {
					out[k] = append(tplOps, baseOps...)
				} else {
					out[k] = tplOps
				}
				continue
			}
		}
		if _, exists := out[k]; exists {
			continue
		}
		out[k] = v
	}
	return out
}

func extractParamOperations(value any) ([]any, bool) {
	switch ops := value.(type) {
	case []any:
		if len(ops) == 0 {
			return []any{}, true
		}
		cloned := make([]any, 0, len(ops))
		cloned = append(cloned, ops...)
		return cloned, true
	case []map[string]any:
		cloned := make([]any, 0, len(ops))
		for _, op := range ops {
			cloned = append(cloned, op)
		}
		return cloned, true
	default:
		return nil, false
	}
}

func appendChannelAffinityTemplateAdminInfo(c *gin.Context, meta channelAffinityMeta) {
	if c == nil {
		return
	}
	if len(meta.ParamTemplate) == 0 {
		return
	}

	templateInfo := map[string]any{
		"applied":             true,
		"rule_name":           meta.RuleName,
		"param_override_keys": len(meta.ParamTemplate),
	}
	if anyInfo, ok := c.Get(ginKeyChannelAffinityLogInfo); ok {
		if info, ok := anyInfo.(map[string]any); ok {
			info["override_template"] = templateInfo
			c.Set(ginKeyChannelAffinityLogInfo, info)
			return
		}
	}
	c.Set(ginKeyChannelAffinityLogInfo, map[string]any{
		"reason":            meta.RuleName,
		"rule_name":         meta.RuleName,
		"using_group":       meta.UsingGroup,
		"model":             meta.ModelName,
		"request_path":      meta.RequestPath,
		"key_source":        meta.KeySourceType,
		"key_key":           meta.KeySourceKey,
		"key_path":          meta.KeySourcePath,
		"key_hint":          meta.KeyHint,
		"key_fp":            meta.KeyFingerprint,
		"override_template": templateInfo,
	})
}

// ApplyChannelAffinityOverrideTemplate merges per-rule channel override templates onto the selected channel override config.
func ApplyChannelAffinityOverrideTemplate(c *gin.Context, paramOverride map[string]any) (map[string]any, bool) {
	if c == nil {
		return paramOverride, false
	}
	meta, ok := getChannelAffinityMeta(c)
	if !ok {
		return paramOverride, false
	}
	if len(meta.ParamTemplate) == 0 {
		return paramOverride, false
	}

	mergedParam := mergeChannelOverride(paramOverride, meta.ParamTemplate)
	appendChannelAffinityTemplateAdminInfo(c, meta)
	return mergedParam, true
}

// matchChannelAffinityRule resolves the configured scope without consulting the
// channel-only cache. Durable Responses producer affinity uses the same rule.
func matchChannelAffinityRule(c *gin.Context, modelName, usingGroup string) (channelAffinityMeta, string, string, bool) {
	setting := operation_setting.GetChannelAffinitySetting()
	if setting == nil || !setting.Enabled {
		return channelAffinityMeta{}, "", "", false
	}
	path, userAgent := "", ""
	if c != nil && c.Request != nil {
		userAgent = c.Request.UserAgent()
		if c.Request.URL != nil {
			path = c.Request.URL.Path
		}
	}
	for _, rule := range setting.Rules {
		if !matchAnyRegexCached(rule.ModelRegex, modelName) {
			continue
		}
		if len(rule.PathRegex) > 0 && !matchAnyRegexCached(rule.PathRegex, path) {
			continue
		}
		if len(rule.UserAgentInclude) > 0 && !matchAnyIncludeFold(rule.UserAgentInclude, userAgent) {
			continue
		}
		var affinityValue string
		var usedSource operation_setting.ChannelAffinityKeySource
		for _, src := range rule.KeySources {
			affinityValue = extractChannelAffinityValue(c, src)
			if affinityValue != "" {
				usedSource = src
				break
			}
		}
		if affinityValue == "" && c != nil && c.Request != nil && path == "/v1/responses" && c.Request.Method == "POST" &&
			slices.ContainsFunc(rule.KeySources, func(source operation_setting.ChannelAffinityKeySource) bool {
				return source.Type == "gjson" && source.Path == "prompt_cache_key"
			}) {
			// Codex can resume using only its session/thread header. This is a
			// fallback within the same matched rule, never a new implicit rule
			// or an override of an administrator's configured source value.
			for _, header := range []string{"Session_id", "Session-Id", "Thread_id", "Thread-Id"} {
				if affinityValue = strings.TrimSpace(c.GetHeader(header)); affinityValue != "" {
					usedSource = operation_setting.ChannelAffinityKeySource{Type: "request_header", Key: header}
					break
				}
			}
		}
		if affinityValue == "" {
			continue
		}
		if rule.ValueRegex != "" && !matchAnyRegexCached([]string{rule.ValueRegex}, affinityValue) {
			continue
		}

		ttlSeconds := rule.TTLSeconds
		if ttlSeconds <= 0 {
			ttlSeconds = setting.DefaultTTLSeconds
		}
		cacheKeySuffix := buildChannelAffinityCacheKeySuffix(rule, modelName, usingGroup, affinityValue)
		cacheKeyFull := channelAffinityCacheNamespace + ":" + cacheKeySuffix
		mode, source := EffectiveSessionMode(setting, rule)
		scope := []string{"responses-producer-v1"}
		if rule.IncludeRuleName {
			scope = append(scope, "rule", rule.Name)
		}
		if rule.IncludeModelName {
			scope = append(scope, "model", modelName)
		}
		if rule.IncludeUsingGroup {
			scope = append(scope, "group", usingGroup)
		}
		scope = append(scope, "session", affinityValue)
		return channelAffinityMeta{
			CacheKey:       cacheKeyFull,
			TTLSeconds:     ttlSeconds,
			RuleName:       rule.Name,
			SkipRetry:      mode == "strict",
			ParamTemplate:  cloneStringAnyMap(rule.ParamOverrideTemplate),
			KeySourceType:  strings.TrimSpace(usedSource.Type),
			KeySourceKey:   strings.TrimSpace(usedSource.Key),
			KeySourcePath:  strings.TrimSpace(usedSource.Path),
			KeyHint:        buildChannelAffinityKeyHint(affinityValue),
			KeyFingerprint: affinityFingerprint(affinityValue),
			ProducerScope:  scope,
			UsingGroup:     usingGroup,
			ModelName:      modelName,
			RequestPath:    path,
		}, mode, source, true
	}
	return channelAffinityMeta{}, "", "", false
}

func GetPreferredChannelByAffinity(c *gin.Context, modelName string, usingGroup string) (int, bool) {
	meta, mode, source, matched := matchChannelAffinityRule(c, modelName, usingGroup)
	if !matched {
		return 0, false
	}
	state := RequestPolicy(c)
	state.SessionMode, state.SessionModeSource, state.RuleName = mode, source, meta.RuleName
	setChannelAffinityContext(c, meta)
	state.AddEvent(PolicyEvent{Decision: PolicyDecision{Action: "match", Reason: "session_rule_matched", Source: "session_rule"}})
	if mode == "off" {
		return 0, false
	}
	cache := getChannelAffinityCache()
	channelID, found, err := cache.Get(meta.CacheKey)
	if err != nil {
		common.SysError(common.LogText("channel affinity cache get failed: key=%s, err=%v", meta.CacheKey, err))
		return 0, false
	}
	return channelID, found
}

func ShouldSkipRetryAfterChannelAffinityFailure(c *gin.Context) bool {
	if c == nil {
		return false
	}
	v, ok := c.Get(ginKeyChannelAffinitySkipRetry)
	if ok {
		b, ok := v.(bool)
		if ok {
			return b
		}
	}
	meta, ok := getChannelAffinityMeta(c)
	if !ok {
		return false
	}
	return meta.SkipRetry
}

// RecordChannelFailure is shared by HTTP, task submission and WebSocket
// attempts. Counters belong to the current binding, never to a stale channel.
func RecordChannelFailure(c *gin.Context) {
	if c == nil {
		return
	}
	state := RequestPolicy(c)
	if state.FailureRecorded {
		return
	}
	channelID := state.CurrentChannelID
	if channelID <= 0 {
		channelID = c.GetInt("channel_id")
	}
	if channelID <= 0 {
		return
	}
	state.FailureRecorded = true
	if !slices.Contains(state.FailedChannelIDs, channelID) {
		state.FailedChannelIDs = append(state.FailedChannelIDs, channelID)
	}
	setting := operation_setting.GetChannelAffinitySetting()
	cacheKey, ttlSeconds, ok := getChannelAffinityContext(c)
	if !ok || !setting.Enabled || setting.FailureThreshold <= 0 {
		return
	}
	if ttlSeconds <= 0 {
		ttlSeconds = setting.DefaultTTLSeconds
	}
	if ttlSeconds <= 0 {
		ttlSeconds = 3600
	}
	cache := getChannelAffinityCache()
	counterKey := cacheKey + ":" + strconv.Itoa(channelID)
	count := 0
	var err error
	if common.RedisEnabled && common.RDB != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		// Compare, increment, expire and unbind atomically across gateway nodes.
		count, err = channelAffinityFailureScript.Run(ctx, common.RDB,
			[]string{cache.FullKey(cacheKey), channelAffinityFailureCache.FullKey(counterKey), getChannelAffinityKeyEntryCache().FullKey(cacheKey)},
			channelID, ttlSeconds, setting.FailureThreshold).Int()
	} else {
		lock := channelAffinityFailureLock(cacheKey)
		lock.Lock()
		defer lock.Unlock()
		bound, found, readErr := cache.Get(cacheKey)
		if readErr != nil || !found || bound != channelID {
			return
		}
		count, _, err = channelAffinityFailureCache.Get(counterKey)
		if err == nil {
			count++
			err = channelAffinityFailureCache.SetWithTTL(counterKey, count, time.Duration(ttlSeconds)*time.Second)
		}
		if err == nil && count >= setting.FailureThreshold {
			_, err = cache.DeleteMany([]string{cacheKey})
			_, _ = channelAffinityFailureCache.DeleteMany([]string{counterKey})
			_, _ = getChannelAffinityKeyEntryCache().DeleteMany([]string{cacheKey})
		}
	}
	if err != nil {
		common.SysError(common.LogText("channel affinity failure tracking failed: err=%v", err))
		return
	}
	if count >= setting.FailureThreshold {
		state.AffinityReleased = true
		c.Set(ginKeyChannelAffinitySkipRetry, false)
		state.AddEvent(PolicyEvent{ChannelID: channelID, Decision: PolicyDecision{Action: "unbind", Reason: "session_failure_threshold", Source: "global"}})
	}
}

var channelAffinityFailureScript = redis.NewScript(`
if tonumber(redis.call('GET', KEYS[1])) ~= tonumber(ARGV[1]) then return 0 end
local count = redis.call('INCR', KEYS[2])
redis.call('EXPIRE', KEYS[2], ARGV[2])
if count >= tonumber(ARGV[3]) then redis.call('DEL', KEYS[1], KEYS[2], KEYS[3]) end
return count
`)

func channelAffinityFailureLock(key string) *sync.Mutex {
	h := fnv.New32a()
	_, _ = h.Write([]byte(key))
	return &channelAffinityFailureLocks[h.Sum32()%uint32(len(channelAffinityFailureLocks))]
}

func ClearCurrentChannelAffinityCache(c *gin.Context) bool {
	if c == nil {
		return false
	}
	cacheKey, _, ok := getChannelAffinityContext(c)
	if !ok || cacheKey == "" {
		return false
	}

	cache := getChannelAffinityCache()
	deleted, err := cache.DeleteMany([]string{cacheKey})
	if err != nil {
		common.SysError(common.LogText("channel affinity cache delete current failed: err=%v", err))
		return false
	}
	if _, keyErr := getChannelAffinityKeyEntryCache().DeleteMany([]string{cacheKey}); keyErr != nil {
		common.SysError(common.LogText("channel affinity key entry cache delete current failed: err=%v", keyErr))
	}
	c.Set(ginKeyChannelAffinitySkipRetry, false)
	for _, ok := range deleted {
		if ok {
			return true
		}
	}
	return false
}

func ShouldKeepChannelAffinityOnChannelDisabled() bool {
	setting := operation_setting.GetChannelAffinitySetting()
	if setting == nil {
		return false
	}
	return setting.KeepOnChannelDisabled
}

func MarkChannelAffinityUsed(c *gin.Context, selectedGroup string, channelID int) {
	if c == nil || channelID <= 0 {
		return
	}
	meta, ok := getChannelAffinityMeta(c)
	if !ok {
		return
	}
	c.Set(ginKeyChannelAffinitySkipRetry, meta.SkipRetry)
	// Affinity consumes an attempt, but does not visit a normal priority tier.
	c.Set(ginKeyChannelAffinityRetryOffset, 1)
	info := map[string]any{
		"reason":         meta.RuleName,
		"rule_name":      meta.RuleName,
		"using_group":    meta.UsingGroup,
		"selected_group": selectedGroup,
		"model":          meta.ModelName,
		"request_path":   meta.RequestPath,
		"channel_id":     channelID,
		"key_source":     meta.KeySourceType,
		"key_key":        meta.KeySourceKey,
		"key_path":       meta.KeySourcePath,
		"key_hint":       meta.KeyHint,
		"key_fp":         meta.KeyFingerprint,
	}
	c.Set(ginKeyChannelAffinityLogInfo, info)
}

func AppendChannelAffinityAdminInfo(c *gin.Context, other *model.LogOther) {
	if c == nil || other == nil {
		return
	}
	anyInfo, ok := c.Get(ginKeyChannelAffinityLogInfo)
	if !ok || anyInfo == nil {
		return
	}
	// The hint can be the whole session value for short keys; logs keep only
	// the fingerprint.
	if info, ok := anyInfo.(map[string]any); ok {
		sanitized := cloneStringAnyMap(info)
		delete(sanitized, "key_hint")
		anyInfo = sanitized
	}
	other.SetAdmin("channel_affinity", anyInfo)
}

func RecordChannelAffinity(c *gin.Context, channelID int) {
	if c == nil || channelID <= 0 {
		return
	}
	setting := operation_setting.GetChannelAffinitySetting()
	if setting == nil || !setting.Enabled {
		return
	}
	state := RequestPolicy(c)
	if state.OutcomeRecorded && !state.Successful || state.FailureRecorded {
		return
	}
	// A released binding must never be restored to the original failed channel.
	if state.AffinityReleased && !setting.SwitchOnSuccess {
		return
	}
	if state.SessionMode == "off" {
		return
	}
	successChannelID := state.CurrentChannelID
	if successChannelID <= 0 {
		successChannelID = c.GetInt("channel_id")
	}
	if successChannelID <= 0 {
		successChannelID = channelID
	}
	if setting.SwitchOnSuccess {
		channelID = successChannelID
	}
	cacheKey, ttlSeconds, ok := getChannelAffinityContext(c)
	if !ok {
		return
	}
	if ttlSeconds <= 0 {
		ttlSeconds = setting.DefaultTTLSeconds
	}
	if ttlSeconds <= 0 {
		ttlSeconds = 3600
	}
	cache := getChannelAffinityCache()
	ttl := time.Duration(ttlSeconds) * time.Second
	successEntryID := channelAffinityKeyEntryID(c, channelID)
	successEntryArg := ""
	if successEntryID > 0 {
		successEntryArg = strconv.FormatInt(successEntryID, 10)
	}
	lock := channelAffinityFailureLock(cacheKey)
	lock.Lock()
	defer lock.Unlock()
	if common.RedisEnabled && common.RDB != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		err := channelAffinitySuccessScript.Run(ctx, common.RDB,
			[]string{cache.FullKey(cacheKey), channelAffinityFailureCache.FullKey(cacheKey + ":" + strconv.Itoa(channelID)), getChannelAffinityKeyEntryCache().FullKey(cacheKey)},
			channelID, ttlSeconds, successChannelID, successEntryArg).Err()
		if err != nil {
			common.SysError(common.LogText("channel affinity binding failed: err=%v", err))
		}
		return
	}
	// A successful fallback must not reset the original channel's failures
	// when the administrator has disabled switching the session binding.
	if channelID == successChannelID {
		_, _ = channelAffinityFailureCache.DeleteMany([]string{cacheKey + ":" + strconv.Itoa(channelID)})
	}
	if err := cache.SetWithTTL(cacheKey, channelID, ttl); err != nil {
		common.SysError(common.LogText("channel affinity cache set failed: key=%s, err=%v", cacheKey, err))
	}
	keyEntryCache := getChannelAffinityKeyEntryCache()
	if successEntryID > 0 {
		if err := keyEntryCache.SetWithTTL(cacheKey, successEntryID, ttl); err != nil {
			common.SysError(common.LogText("channel affinity key entry cache set failed: key=%s, err=%v", cacheKey, err))
		}
		return
	}
	// Without a recorded allocation the companion binding would point at a Key
	// this request never used, so it is removed instead of guessed.
	_, _ = keyEntryCache.DeleteMany([]string{cacheKey})
}

var channelAffinitySuccessScript = redis.NewScript(`
redis.call('SET', KEYS[1], ARGV[1], 'EX', ARGV[2])
if ARGV[1] == ARGV[3] then redis.call('DEL', KEYS[2]) end
if ARGV[4] ~= '' then
  redis.call('SET', KEYS[3], ARGV[4], 'EX', ARGV[2])
else
  redis.call('DEL', KEYS[3])
end
return 1
`)

// channelAffinityKeyEntryID resolves the allocation the attempt actually used.
// The selected allocation is authoritative; the multi-key index is only a
// fallback for paths that did not record one.
func channelAffinityKeyEntryID(c *gin.Context, channelID int) int64 {
	if c == nil || channelID <= 0 {
		return 0
	}
	allocation, hasAllocation := common.GetContextKeyType[model.ChannelAllocation](c, constant.ContextKeyChannelAllocation)
	if hasAllocation && allocation.ChannelID != 0 && allocation.ChannelID != channelID {
		// The attempt ran on another channel: its allocation must never be
		// recorded as this channel's session Key.
		return 0
	}
	if allocation.EntryID > 0 {
		return allocation.EntryID
	}
	if allocationID, _ := selectedChannelAllocation(c); allocationID > 0 && !hasAllocation {
		return allocationID
	}
	index, ok := common.GetContextKeyType[int](c, constant.ContextKeyChannelMultiKeyIndex)
	if !ok || index < 0 {
		return 0
	}
	channel, err := model.CacheGetChannel(channelID)
	if err != nil || channel == nil {
		return 0
	}
	return channel.ChannelKeyEntryID(index)
}

type ChannelAffinityUsageCacheStats struct {
	RuleName            string `json:"rule_name"`
	UsingGroup          string `json:"using_group"`
	KeyFingerprint      string `json:"key_fp"`
	CachedTokenRateMode string `json:"cached_token_rate_mode"`

	Hit           int64 `json:"hit"`
	Total         int64 `json:"total"`
	WindowSeconds int64 `json:"window_seconds"`

	PromptTokens         int64 `json:"prompt_tokens"`
	CompletionTokens     int64 `json:"completion_tokens"`
	TotalTokens          int64 `json:"total_tokens"`
	CachedTokens         int64 `json:"cached_tokens"`
	PromptCacheHitTokens int64 `json:"prompt_cache_hit_tokens"`
	LastSeenAt           int64 `json:"last_seen_at"`
}

type ChannelAffinityUsageCacheCounters struct {
	CachedTokenRateMode string `json:"cached_token_rate_mode"`

	Hit           int64 `json:"hit"`
	Total         int64 `json:"total"`
	WindowSeconds int64 `json:"window_seconds"`

	PromptTokens         int64 `json:"prompt_tokens"`
	CompletionTokens     int64 `json:"completion_tokens"`
	TotalTokens          int64 `json:"total_tokens"`
	CachedTokens         int64 `json:"cached_tokens"`
	PromptCacheHitTokens int64 `json:"prompt_cache_hit_tokens"`
	LastSeenAt           int64 `json:"last_seen_at"`
}

var channelAffinityUsageCacheStatsLocks [64]sync.Mutex

// ObserveChannelAffinityUsageCacheByRelayFormat records usage cache stats with a stable rate mode derived from relay format.
func ObserveChannelAffinityUsageCacheByRelayFormat(c *gin.Context, usage *dto.Usage, relayFormat types.RelayFormat) {
	ObserveChannelAffinityUsageCacheFromContext(c, usage, cachedTokenRateModeByRelayFormat(relayFormat))
}

func ObserveChannelAffinityUsageCacheFromContext(c *gin.Context, usage *dto.Usage, cachedTokenRateMode string) {
	statsCtx, ok := GetChannelAffinityStatsContext(c)
	if !ok {
		return
	}
	observeChannelAffinityUsageCache(statsCtx, usage, cachedTokenRateMode)
}

func GetChannelAffinityUsageCacheStats(ruleName, usingGroup, keyFp string) ChannelAffinityUsageCacheStats {
	ruleName = strings.TrimSpace(ruleName)
	usingGroup = strings.TrimSpace(usingGroup)
	keyFp = strings.TrimSpace(keyFp)

	entryKey := channelAffinityUsageCacheEntryKey(ruleName, usingGroup, keyFp)
	if entryKey == "" {
		return ChannelAffinityUsageCacheStats{
			RuleName:       ruleName,
			UsingGroup:     usingGroup,
			KeyFingerprint: keyFp,
		}
	}

	cache := getChannelAffinityUsageCacheStatsCache()
	v, found, err := cache.Get(entryKey)
	if err != nil || !found {
		return ChannelAffinityUsageCacheStats{
			RuleName:       ruleName,
			UsingGroup:     usingGroup,
			KeyFingerprint: keyFp,
		}
	}
	return ChannelAffinityUsageCacheStats{
		CachedTokenRateMode:  v.CachedTokenRateMode,
		RuleName:             ruleName,
		UsingGroup:           usingGroup,
		KeyFingerprint:       keyFp,
		Hit:                  v.Hit,
		Total:                v.Total,
		WindowSeconds:        v.WindowSeconds,
		PromptTokens:         v.PromptTokens,
		CompletionTokens:     v.CompletionTokens,
		TotalTokens:          v.TotalTokens,
		CachedTokens:         v.CachedTokens,
		PromptCacheHitTokens: v.PromptCacheHitTokens,
		LastSeenAt:           v.LastSeenAt,
	}
}

func observeChannelAffinityUsageCache(statsCtx ChannelAffinityStatsContext, usage *dto.Usage, cachedTokenRateMode string) {
	entryKey := channelAffinityUsageCacheEntryKey(statsCtx.RuleName, statsCtx.UsingGroup, statsCtx.KeyFingerprint)
	if entryKey == "" {
		return
	}

	windowSeconds := statsCtx.TTLSeconds
	if windowSeconds <= 0 {
		return
	}

	cache := getChannelAffinityUsageCacheStatsCache()
	ttl := time.Duration(windowSeconds) * time.Second

	lock := channelAffinityUsageCacheStatsLock(entryKey)
	lock.Lock()
	defer lock.Unlock()

	prev, found, err := cache.Get(entryKey)
	if err != nil {
		return
	}
	next := prev
	if !found {
		next = ChannelAffinityUsageCacheCounters{}
	}
	currentMode := normalizeCachedTokenRateMode(cachedTokenRateMode)
	if currentMode != "" {
		if next.CachedTokenRateMode == "" {
			next.CachedTokenRateMode = currentMode
		} else if next.CachedTokenRateMode != currentMode && next.CachedTokenRateMode != cacheTokenRateModeMixed {
			next.CachedTokenRateMode = cacheTokenRateModeMixed
		}
	}
	next.Total++
	hit, cachedTokens, promptCacheHitTokens := usageCacheSignals(usage)
	if hit {
		next.Hit++
	}
	next.WindowSeconds = windowSeconds
	next.LastSeenAt = time.Now().Unix()
	next.CachedTokens += cachedTokens
	next.PromptCacheHitTokens += promptCacheHitTokens
	next.PromptTokens += int64(usagePromptTokens(usage))
	next.CompletionTokens += int64(usageCompletionTokens(usage))
	next.TotalTokens += int64(usageTotalTokens(usage))
	_ = cache.SetWithTTL(entryKey, next, ttl)
}

func normalizeCachedTokenRateMode(mode string) string {
	switch mode {
	case cacheTokenRateModeCachedOverPrompt:
		return cacheTokenRateModeCachedOverPrompt
	case cacheTokenRateModeCachedOverPromptPlusCached:
		return cacheTokenRateModeCachedOverPromptPlusCached
	case cacheTokenRateModeMixed:
		return cacheTokenRateModeMixed
	default:
		return ""
	}
}

func cachedTokenRateModeByRelayFormat(relayFormat types.RelayFormat) string {
	switch relayFormat {
	case types.RelayFormatOpenAI, types.RelayFormatOpenAIResponses, types.RelayFormatOpenAIResponsesCompaction:
		return cacheTokenRateModeCachedOverPrompt
	case types.RelayFormatClaude:
		return cacheTokenRateModeCachedOverPromptPlusCached
	default:
		return ""
	}
}

func channelAffinityUsageCacheEntryKey(ruleName, usingGroup, keyFp string) string {
	ruleName = strings.TrimSpace(ruleName)
	usingGroup = strings.TrimSpace(usingGroup)
	keyFp = strings.TrimSpace(keyFp)
	if ruleName == "" || keyFp == "" {
		return ""
	}
	return ruleName + "\n" + usingGroup + "\n" + keyFp
}

func usageCacheSignals(usage *dto.Usage) (hit bool, cachedTokens int64, promptCacheHitTokens int64) {
	if usage == nil {
		return false, 0, 0
	}

	cached := int64(0)
	if usage.PromptTokensDetails.CachedTokens > 0 {
		cached = int64(usage.PromptTokensDetails.CachedTokens)
	} else if usage.InputTokensDetails != nil && usage.InputTokensDetails.CachedTokens > 0 {
		cached = int64(usage.InputTokensDetails.CachedTokens)
	}
	pcht := int64(0)
	if usage.PromptCacheHitTokens > 0 {
		pcht = int64(usage.PromptCacheHitTokens)
	}
	return cached > 0 || pcht > 0, cached, pcht
}

func usagePromptTokens(usage *dto.Usage) int {
	if usage == nil {
		return 0
	}
	if usage.PromptTokens > 0 {
		return usage.PromptTokens
	}
	return usage.InputTokens
}

func usageCompletionTokens(usage *dto.Usage) int {
	if usage == nil {
		return 0
	}
	if usage.CompletionTokens > 0 {
		return usage.CompletionTokens
	}
	return usage.OutputTokens
}

func usageTotalTokens(usage *dto.Usage) int {
	if usage == nil {
		return 0
	}
	if usage.TotalTokens > 0 {
		return usage.TotalTokens
	}
	pt := usagePromptTokens(usage)
	ct := usageCompletionTokens(usage)
	if pt > 0 || ct > 0 {
		return pt + ct
	}
	return 0
}

func getChannelAffinityUsageCacheStatsCache() *cachex.HybridCache[ChannelAffinityUsageCacheCounters] {
	channelAffinityUsageCacheStatsOnce.Do(func() {
		setting := operation_setting.GetChannelAffinitySetting()
		capacity := 100_000
		defaultTTLSeconds := 3600
		if setting != nil {
			if setting.MaxEntries > 0 {
				capacity = setting.MaxEntries
			}
			if setting.DefaultTTLSeconds > 0 {
				defaultTTLSeconds = setting.DefaultTTLSeconds
			}
		}

		channelAffinityUsageCacheStatsCache = cachex.NewHybridCache[ChannelAffinityUsageCacheCounters](cachex.HybridCacheConfig[ChannelAffinityUsageCacheCounters]{
			Namespace: cachex.Namespace(channelAffinityUsageCacheStatsNamespace),
			Redis:     common.RDB,
			RedisEnabled: func() bool {
				return common.RedisEnabled && common.RDB != nil
			},
			RedisCodec: cachex.JSONCodec[ChannelAffinityUsageCacheCounters]{},
			Memory: func() *hot.HotCache[string, ChannelAffinityUsageCacheCounters] {
				return hot.NewHotCache[string, ChannelAffinityUsageCacheCounters](hot.LRU, capacity).
					WithTTL(time.Duration(defaultTTLSeconds) * time.Second).
					WithJanitor().
					Build()
			},
		})
	})
	return channelAffinityUsageCacheStatsCache
}

func channelAffinityUsageCacheStatsLock(key string) *sync.Mutex {
	h := fnv.New32a()
	_, _ = h.Write([]byte(key))
	idx := h.Sum32() % uint32(len(channelAffinityUsageCacheStatsLocks))
	return &channelAffinityUsageCacheStatsLocks[idx]
}
