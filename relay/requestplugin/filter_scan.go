package requestplugin

import (
	"context"
	"crypto/sha256"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/msgscan"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/plugins"
	"github.com/QuantumNous/new-api/setting/request_plugin_setting"
	"github.com/tidwall/gjson"
)

// Only the exact shipped program is replaceable by the host implementation.
// An administrator's same-key upload always retains its own JavaScript hooks.
var factoryFilterSHA = sync.OnceValue(func() [32]byte {
	source, err := plugins.Source("request-filter")
	if err != nil {
		return [32]byte{}
	}
	return sha256.Sum256([]byte(source))
})

type filterRule struct {
	ID            string `json:"id"`
	Pattern       string `json:"pattern"`
	Type          string `json:"type"`
	CaseSensitive bool   `json:"caseSensitive"`
}

type filterConfig struct {
	Rules                 []filterRule `json:"rules"`
	Keywords              string       `json:"keywords"`
	KeywordsCaseSensitive bool         `json:"keywordsCaseSensitive"`
	Message               string       `json:"message"`
	HitAction             string       `json:"hitAction"`
	Scope                 string       `json:"scope"`
	words                 []string
	digest                [32]byte
	context               jsplugin.TransformContext
}

// A verdict contains configuration positions only. Neither message text nor
// matched words are retained in the shared cache.
type filterVerdict struct {
	rule  int
	words []int
}

type cachedFilterVerdict struct {
	verdict filterVerdict
	expires time.Time
}

var filterVerdicts = struct {
	sync.Mutex
	entries map[[32]byte]cachedFilterVerdict
}{entries: make(map[[32]byte]cachedFilterVerdict)}

type filterBodyScan struct {
	storageID uint64
	body      []byte
	scan      msgscan.Scan
}

// filterInstance is deliberately conservative: regex and bodies containing
// attachment or JSON-valued tool surfaces stay on the existing JavaScript
// implementation until their exact semantics can be represented here.
func (p *Plan) filterInstance(ctx context.Context, call Call, instance *request_plugin_setting.Instance, plugin *jsplugin.LoadedPlugin, body []byte) (jsplugin.TransformResult, bool) {
	if instance.Plugin != "request-filter" || call.form != nil || (call.Stage != StageIngress && call.Stage != StageEgress) || plugin.Engine.SourceSHA256() != factoryFilterSHA() {
		return jsplugin.TransformResult{}, false
	}
	if call.Format == "openai_alpha_search" || call.Format == "deepseek_tools" || call.Format == "openai_responses_compaction" {
		return jsplugin.TransformResult{}, false
	}
	var config filterConfig
	if common.Unmarshal(instance.Config, &config) != nil || config.Scope == "all" {
		return jsplugin.TransformResult{}, false
	}
	for index := range config.Rules {
		rule := &config.Rules[index]
		if rule.Type == "regex" || !utf8.ValidString(rule.Pattern) {
			return jsplugin.TransformResult{}, false
		}
		// ECMAScript's Unicode lowercase differs from Go's simple lowercase
		// for a few contextual/expanding mappings. Leave those rules to JS.
		if !rule.CaseSensitive && !filterASCII(rule.Pattern) {
			return jsplugin.TransformResult{}, false
		}
		if rule.ID == "" {
			rule.ID = "rule-" + strconv.Itoa(index+1)
		}
		if !rule.CaseSensitive {
			rule.Pattern = strings.ToLower(rule.Pattern)
		}
	}
	config.digest = sha256.Sum256(instance.Config)
	config.context = jsplugin.TransformContext{Config: instance.Config, Instance: jsplugin.TransformInstance{ID: instance.ID, Name: instance.Name}}
	seenWords := make(map[string]bool)
	for word := range strings.SplitSeq(config.Keywords, "\n") {
		word = strings.TrimSpace(word)
		if word != "" && !seenWords[word] {
			seenWords[word] = true
			config.words = append(config.words, word)
		}
	}
	// The host keyword matcher caps distinct matches to 32 per call. Keep
	// larger lists on JS until segment aggregation preserves that global cap.
	if len(config.words) > 32 {
		return jsplugin.TransformResult{}, false
	}
	for _, word := range config.words {
		if strings.ContainsAny(word, "\r\n") {
			return jsplugin.TransformResult{}, false
		}
	}
	if len(config.Rules) == 0 && len(config.words) == 0 {
		return jsplugin.TransformResult{Action: "continue"}, true
	}
	// Stage bodies are immutable snapshots. The same view is the unchanged
	// egress case. A storage-backed scan can also serve another byte view of
	// that exact immutable snapshot, notably disk storage's bounded copy.
	sameView := p.filterScan != nil && len(p.filterScan.body) == len(body) && len(body) > 0 && &p.filterScan.body[0] == &body[0]
	storageBackedView := call.messageScanStorageID != 0 && len(call.Body) == len(body) && len(body) > 0 && &call.Body[0] == &body[0]
	if !sameView {
		storageID := uint64(0)
		var scan msgscan.Scan
		var err error
		if storageBackedView {
			storageID = call.messageScanStorageID
			if p.filterScan != nil && p.filterScan.storageID == storageID {
				scan = p.filterScan.scan
			} else {
				scan, err = common.GetRequestMessageScan(call.messageScanContext, nil)
			}
		} else {
			scan, err = common.GetRequestMessageScan(call.messageScanContext, body)
		}
		if err != nil {
			return jsplugin.TransformResult{}, false
		}
		p.filterScan = &filterBodyScan{storageID: storageID, body: body, scan: scan}
	}
	scan := p.filterScan.scan
	// Removing the chosen container leaves a small envelope. Read only the
	// actual top-level fields there, avoiding another traversal of the history.
	if scan.ContainerKind == msgscan.ContainerNone || scan.Start < 0 || scan.End > len(body) || len(body)-(scan.End-scan.Start) > 256<<10 {
		return jsplugin.TransformResult{}, false
	}
	envelope := make([]byte, 0, len(body)-(scan.End-scan.Start)+2)
	envelope = append(envelope, body[:scan.Start]...)
	envelope = append(envelope, '[', ']')
	envelope = append(envelope, body[scan.End:]...)
	metadata := gjson.ParseBytes(envelope)
	if filterDuplicateKeys(metadata) {
		return jsplugin.TransformResult{}, false
	}
	for _, key := range []string{"messages", "input", "contents", "prompt"} {
		if key != scan.Container && filterHasText(metadata.Get(key)) {
			return jsplugin.TransformResult{}, false
		}
	}
	for _, key := range []string{"documents", "requests", "instances", "parameters", "content"} {
		if filterHasText(metadata.Get(key)) {
			return jsplugin.TransformResult{}, false
		}
	}
	combined := filterVerdict{rule: len(config.Rules)}
	// This is collectTexts' field order. Keyword-list findings preserve the
	// first occurrence order across the history and non-history surfaces.
	for _, key := range []string{"messages", "system", "instructions", "prompt", "input", "contents", "systemInstruction", "system_instruction", "tools", "metadata", "text", "tool_choice", "query", "negative_prompt", "negativePrompt", "lyrics", "gpt_description_prompt"} {
		if key == scan.Container {
			for _, segment := range scan.Segments {
				if ctx.Err() != nil {
					return jsplugin.TransformResult{}, false
				}
				verdict, ok := p.filterSegment(plugin, instance, &config, call.Format, scan.Container, segment, segment.Bytes(body))
				if !ok {
					return jsplugin.TransformResult{}, false
				}
				combined.merge(verdict)
			}
			continue
		}
		if (key == "metadata" || key == "text" || key == "tool_choice") && call.Format != "openai_responses" {
			continue
		}
		value := metadata.Get(key)
		jsonSurface := key == "tools" || key == "metadata" || key == "text" || key == "tool_choice" || key == "prompt" && value.IsObject()
		if jsonSurface {
			// pushJSON checks empty arrays/objects as "[]"/"{}" too.
			if !value.Exists() || value.Type == gjson.Null {
				continue
			}
		} else if !filterHasText(value) {
			continue
		}
		segment := msgscan.Segment{RawSHA256: sha256.Sum256([]byte(key + "\x00" + value.Raw))}
		verdict, ok := p.filterSegment(plugin, instance, &config, call.Format, "surface:"+key, segment, []byte(value.Raw))
		if !ok {
			return jsplugin.TransformResult{}, false
		}
		combined.merge(verdict)
	}
	if combined.rule < len(config.Rules) {
		result := jsplugin.TransformResult{Action: "reject", RuleID: config.Rules[combined.rule].ID, Code: "request_filtered", Message: config.Message}
		if config.HitAction == "observe" {
			result.Action, result.Code, result.Message = "continue", "", ""
			result.Findings = []jsplugin.TransformFinding{{Rule: result.RuleID, Count: 1}}
			result.RuleID = ""
		}
		return result, true
	}
	if len(combined.words) == 0 {
		return jsplugin.TransformResult{Action: "continue"}, true
	}
	var category []string
	for _, index := range combined.words[:min(len(combined.words), 5)] {
		word := string([]rune(config.words[index])[:min(32, utf8.RuneCountInString(config.words[index]))])
		if strings.TrimSpace(word) != "" && !slices.Contains(category, word) {
			category = append(category, word)
		}
	}
	result := jsplugin.TransformResult{Action: "reject", RuleID: "keywords", Code: "request_filtered", Message: config.Message,
		Findings: []jsplugin.TransformFinding{{Rule: "keywords", Category: strings.Join(category, ", "), Count: len(combined.words)}}}
	if config.HitAction == "observe" {
		result.Action, result.Code, result.Message = "continue", "", ""
		result.RuleID = ""
	}
	return result, true
}

func (v *filterVerdict) merge(next filterVerdict) {
	v.rule = min(v.rule, next.rule)
	for _, index := range next.words {
		if len(v.words) < 32 && !slices.Contains(v.words, index) {
			v.words = append(v.words, index)
		}
	}
}

func filterASCII(text string) bool {
	for index := range len(text) {
		if text[index] >= utf8.RuneSelf {
			return false
		}
	}
	return true
}

func filterHasText(value gjson.Result) bool {
	return value.Exists() && value.Type != gjson.Null && value.Raw != "[]" && value.Raw != "{}" && (value.Type != gjson.String || value.Str != "")
}

func (p *Plan) filterSegment(plugin *jsplugin.LoadedPlugin, instance *request_plugin_setting.Instance, config *filterConfig, format, container string, segment msgscan.Segment, body []byte) (filterVerdict, bool) {
	keyBytes := make([]byte, 0, 160+len(instance.ID)+len(format)+len(container))
	keyBytes = append(keyBytes, plugin.Meta.Key...)
	keyBytes = append(keyBytes, 0)
	keyBytes = append(keyBytes, plugin.Meta.Version...)
	keyBytes = append(keyBytes, 0)
	keyBytes = append(keyBytes, instance.ID...)
	keyBytes = append(keyBytes, 0)
	keyBytes = append(keyBytes, format...)
	keyBytes = append(keyBytes, 0)
	keyBytes = append(keyBytes, container...)
	keyBytes = append(keyBytes, config.digest[:]...)
	keyBytes = append(keyBytes, segment.RawSHA256[:]...)
	key := sha256.Sum256(keyBytes)
	if verdict, exists := p.filterParts[key]; exists {
		return verdict, true
	}
	now := time.Now()
	filterVerdicts.Lock()
	cached, exists := filterVerdicts.entries[key]
	filterVerdicts.Unlock()
	if exists && now.Before(cached.expires) {
		if p.filterParts == nil {
			p.filterParts = make(map[[32]byte]filterVerdict)
		}
		if len(p.filterParts) >= 8192 {
			clear(p.filterParts)
		}
		p.filterParts[key] = cached.verdict
		return cached.verdict, true
	}
	texts, ok := filterTexts(gjson.ParseBytes(body), container, segment.Role)
	if !ok {
		return filterVerdict{}, false
	}
	verdict := filterVerdict{rule: len(config.Rules)}
	for index, rule := range config.Rules {
		for _, text := range texts {
			if !rule.CaseSensitive {
				if !filterASCII(text) {
					return filterVerdict{}, false
				}
				text = strings.ToLower(text)
			}
			if strings.Contains(text, rule.Pattern) {
				verdict.rule = index
				break
			}
		}
		if verdict.rule < len(config.Rules) {
			break
		}
	}
	if len(config.words) > 0 && len(texts) > 0 {
		for _, word := range plugin.MatchKeywords(config.context, "keywords", strings.Join(texts, "\n"), config.KeywordsCaseSensitive) {
			if index := slices.Index(config.words, word); index >= 0 {
				verdict.words = append(verdict.words, index)
			}
		}
	}
	filterVerdicts.Lock()
	if len(filterVerdicts.entries) >= 8192 {
		clear(filterVerdicts.entries)
	}
	filterVerdicts.entries[key] = cachedFilterVerdict{verdict: verdict, expires: now.Add(10 * time.Minute)}
	filterVerdicts.Unlock()
	if p.filterParts == nil {
		p.filterParts = make(map[[32]byte]filterVerdict)
	}
	if len(p.filterParts) >= 8192 {
		clear(p.filterParts)
	}
	p.filterParts[key] = verdict
	return verdict, true
}

// filterTexts supports the ordinary text-only message shapes. A shape needing
// JavaScript JSON.stringify or attachment inspection explicitly falls back.
func filterTexts(value gjson.Result, container, role string) ([]string, bool) {
	if filterDuplicateKeys(value) {
		return nil, false
	}
	if (container == "messages" || container == "contents") && !value.IsObject() {
		return nil, true
	}
	// Segment.Role also falls back to type; filtering follows the real role
	// member only, as the JavaScript predicate does.
	role = value.Get("role").Str
	if container == "messages" && (role == "assistant" || role == "tool") || container == "contents" && role == "model" {
		return nil, true
	}
	if container == "input" && value.IsObject() {
		actualRole := value.Get("role")
		if actualRole.Exists() {
			if actualRole.Type == gjson.String && actualRole.Str == "assistant" {
				return nil, true
			}
		} else if typeValue := value.Get("type"); typeValue.Exists() &&
			(typeValue.Type != gjson.String || !slices.Contains([]string{"input_text", "text", "message"}, typeValue.Str)) {
			return nil, true
		}
	}
	var texts []string
	if value.Type == gjson.String {
		if strings.HasPrefix(value.Str, "data:") {
			return nil, false
		}
		filterPushText(&texts, value.Str)
		return texts, true
	}
	if surface, ok := strings.CutPrefix(container, "surface:"); ok {
		if surface == "prompt" && value.IsObject() {
			text, ok := filterJSONText(value)
			if ok {
				filterPushText(&texts, text)
			}
			return texts, ok
		}
		if surface == "tools" || surface == "metadata" || surface == "text" || surface == "tool_choice" {
			text, ok := filterJSONText(value)
			if ok {
				filterPushText(&texts, text)
			}
			return texts, ok
		}
		if surface == "instructions" && value.IsArray() {
			return nil, false
		}
		if surface == "systemInstruction" || surface == "system_instruction" {
			return filterContent(value.Get("parts"), nil)
		}
		if surface == "query" {
			return nil, true
		}
		return filterContent(value, nil)
	}
	if container == "prompt" {
		if value.IsObject() {
			return nil, false
		}
		return filterContent(value, nil)
	}
	if !value.IsObject() {
		return nil, true
	}
	if filterHasText(value.Get("tool_calls")) {
		return nil, false
	}
	messageTools := value.Get("tools")
	if messageTools.Exists() && messageTools.Type != gjson.Null {
		return nil, false
	}
	content := value.Get("content")
	if container == "contents" {
		content = value.Get("parts")
	}
	if !content.Exists() && (value.Get("type").Str == "input_text" || value.Get("type").Str == "text" || value.Get("type").Str == "output_text") {
		content = value.Get("text")
	}
	if container == "input" && value.Get("name").Type == gjson.String {
		filterPushText(&texts, value.Get("name").Str)
	}
	texts, ok := filterContent(content, texts)
	if !ok {
		return nil, false
	}
	if container == "messages" && value.Get("name").Type == gjson.String {
		filterPushText(&texts, value.Get("name").Str)
	}
	return texts, true
}

// filterJSONText implements the JSON.stringify subset needed by ordinary tool
// declarations without decoding a full request. Floating-point notation,
// numeric object keys and duplicate keys defer to the JavaScript codec.
func filterJSONText(value gjson.Result) (string, bool) {
	if value.Type == gjson.String {
		return value.Str, true
	}
	var out strings.Builder
	if !filterWriteJSON(&out, value) {
		return "", false
	}
	return out.String(), true
}

func filterWriteJSON(out *strings.Builder, value gjson.Result) bool {
	switch {
	case value.IsObject():
		if filterDuplicateKeys(value) {
			return false
		}
		out.WriteByte('{')
		first, ok := true, true
		value.ForEach(func(key, member gjson.Result) bool {
			if _, err := strconv.ParseUint(key.Str, 10, 32); err == nil {
				ok = false
				return false
			}
			if !first {
				out.WriteByte(',')
			}
			first = false
			filterWriteString(out, key.Str)
			out.WriteByte(':')
			ok = filterWriteJSON(out, member)
			return ok
		})
		out.WriteByte('}')
		return ok
	case value.IsArray():
		out.WriteByte('[')
		first, ok := true, true
		value.ForEach(func(_, member gjson.Result) bool {
			if !first {
				out.WriteByte(',')
			}
			first = false
			ok = filterWriteJSON(out, member)
			return ok
		})
		out.WriteByte(']')
		return ok
	case value.Type == gjson.String:
		filterWriteString(out, value.Str)
	case value.Type == gjson.Number:
		if len(value.Raw) > 15 || strings.ContainsAny(value.Raw, ".eE") {
			return false
		}
		if value.Raw == "-0" {
			out.WriteByte('0')
		} else {
			out.WriteString(value.Raw)
		}
	default:
		out.WriteString(value.Raw)
	}
	return true
}

func filterWriteString(out *strings.Builder, text string) {
	out.WriteByte('"')
	for _, char := range text {
		switch char {
		case '"', '\\':
			out.WriteByte('\\')
			out.WriteRune(char)
		case '\b':
			out.WriteString(`\b`)
		case '\f':
			out.WriteString(`\f`)
		case '\n':
			out.WriteString(`\n`)
		case '\r':
			out.WriteString(`\r`)
		case 9:
			out.WriteByte(92)
			out.WriteByte('t')
		default:
			if char < 0x20 {
				const hex = "0123456789abcdef"
				out.WriteString(`\u00`)
				out.WriteByte(hex[byte(char)>>4])
				out.WriteByte(hex[byte(char)&15])
			} else {
				out.WriteRune(char)
			}
		}
	}
	out.WriteByte('"')
}

func filterPushText(texts *[]string, text string) {
	if text == "" {
		return
	}
	if suffix, ok := strings.CutPrefix(text, "[media:"); ok && strings.HasSuffix(suffix, "]") {
		digits := suffix[:len(suffix)-1]
		placeholder := digits != ""
		for index := range len(digits) {
			placeholder = placeholder && digits[index] >= '0' && digits[index] <= '9'
		}
		if placeholder {
			return
		}
	}
	*texts = append(*texts, text)
}

func filterContent(value gjson.Result, texts []string) ([]string, bool) {
	if value.Type == gjson.String {
		if strings.HasPrefix(value.Str, "data:") {
			return nil, false
		}
		filterPushText(&texts, value.Str)
		return texts, true
	}
	if !value.IsArray() {
		return texts, true
	}
	ok := true
	value.ForEach(func(_, part gjson.Result) bool {
		if part.Type == gjson.String {
			if strings.HasPrefix(part.Str, "data:") {
				ok = false
				return false
			}
			filterPushText(&texts, part.Str)
			return true
		}
		if !part.IsObject() || part.Get("thought").Type == gjson.True {
			return true
		}
		if filterDuplicateKeys(part) {
			ok = false
			return false
		}
		// Gemini inline documents require the existing host attachment
		// reader. A text-only verdict must never cache them as clean.
		if part.Get("inlineData").Exists() || part.Get("inline_data").Exists() {
			ok = false
			return false
		}
		switch part.Get("type").Str {
		case "tool_result", "tool_use":
			return true
		case "", "text", "input_text", "output_text":
			typeValue := part.Get("type")
			if typeValue.Exists() && typeValue.Type != gjson.String {
				return true
			}
			if part.Get("text").Type == gjson.String {
				if strings.HasPrefix(part.Get("text").Str, "data:") {
					ok = false
					return false
				}
				filterPushText(&texts, part.Get("text").Str)
			}
		case "image", "image_url", "input_image", "audio", "input_audio", "file":
			ok = false
		default:
			ok = false
		}
		return ok
	})
	return texts, ok
}

func filterDuplicateKeys(value gjson.Result) bool {
	if !value.IsObject() {
		return false
	}
	seen := make(map[string]bool)
	duplicate := false
	value.ForEach(func(key, _ gjson.Result) bool {
		if seen[key.Str] {
			duplicate = true
			return false
		}
		seen[key.Str] = true
		return true
	})
	return duplicate
}
