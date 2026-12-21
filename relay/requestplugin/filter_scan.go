package requestplugin

import (
	"bytes"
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

// filterGoParity pins the exact bundled JavaScript checked by the golden cases.
// A changed program must keep running in JavaScript until parity is verified.
var filterGoParity = [32]byte{
	0x17, 0x33, 0x37, 0x62, 0x9c, 0xa3, 0xb1, 0x60, 0xd1, 0x3e, 0x9c, 0x36, 0x47, 0xa3, 0x74, 0x6b,
	0xb3, 0x0b, 0x53, 0xe5, 0x69, 0x3d, 0x75, 0xaf, 0x0a, 0x0b, 0x18, 0xc8, 0x31, 0xdd, 0x4f, 0xd6,
}

// filterSubsetApplies reports whether source is the embedded program and the
// exact one this subset reproduces.
func filterSubsetApplies(source [32]byte) bool {
	return source == factoryFilterSHA() && source == filterGoParity
}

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
	storageID          uint64
	body               []byte
	scan               msgscan.Scan
	mediaView          []byte
	media              []inlineMedia
	attachmentsChecked bool
	hasAttachments     bool
}

// filterInstance is deliberately conservative: regex and bodies containing
// attachment or JSON-valued tool surfaces stay on the existing JavaScript
// implementation until their exact semantics can be represented here.
func (p *Plan) filterInstance(ctx context.Context, call Call, instance *request_plugin_setting.Instance, plugin *jsplugin.LoadedPlugin, body []byte) (jsplugin.TransformResult, bool) {
	if instance.Plugin != "request-filter" || call.form != nil || (call.Stage != StageIngress && call.Stage != StageEgress) || !filterSubsetApplies(plugin.Engine.SourceSHA256()) {
		return jsplugin.TransformResult{}, false
	}
	if call.Format == "openai_alpha_search" || call.Format == "deepseek_tools" || call.Format == "openai_responses_compaction" {
		return jsplugin.TransformResult{}, false
	}
	// A site-model review belongs to the shipped JavaScript review chain and
	// its host runner, which records the verdict. This subset has no observer,
	// so it declines before a local verdict could answer instead of the review.
	// The shipped hook compares strictly, so only a JSON true does that here.
	if gjson.GetBytes(instance.Config, "reviewEnabled").Type == gjson.True {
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
		// A case-insensitive rule compares lowercased text, so a pattern with a
		// code point JavaScript lowers differently (see filterLower) stays on JS.
		if !rule.CaseSensitive {
			lowered, ok := filterLower(rule.Pattern)
			if !ok {
				return jsplugin.TransformResult{}, false
			}
			rule.Pattern = lowered
		}
		if rule.ID == "" {
			rule.ID = "rule-" + strconv.Itoa(index+1)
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
	// The host keyword matcher caps distinct matches to 32 per call. The
	// segments of one request are searched in order and merged under the same
	// cap, which is the order of first end in the joined text.
	for _, word := range config.words {
		if strings.ContainsAny(word, "\r\n") {
			return jsplugin.TransformResult{}, false
		}
	}
	if len(config.Rules) == 0 && len(config.words) == 0 {
		return jsplugin.TransformResult{Action: "continue"}, true
	}
	// Storage provenance only applies to the original body view of this call,
	// or the last immutable view already read from that snapshot. A preceding
	// plugin's patch must be scanned as its own buffer, never as call.Body.
	sameView := p.filterScan != nil && len(p.filterScan.body) == len(body) && len(body) > 0 && &p.filterScan.body[0] == &body[0]
	storageID := uint64(0)
	if call.messageScanContext != nil {
		if call.messageScanStorageID != 0 && len(call.Body) == len(body) && len(body) > 0 && &call.Body[0] == &body[0] {
			storageID = call.messageScanStorageID
		} else if sameView {
			storageID = p.filterScan.storageID
		}
		installed, _ := call.messageScanContext.Get(common.KeyBodyStorage)
		if identity, ok := installed.(common.BodySnapshotIdentity); !ok || identity.SnapshotID() != storageID {
			storageID = 0
		}
	}
	// Common owns reuse decisions for real requests, including when another
	// consumer selected a different body between stages. The last Plan view
	// only avoids re-reading disk bytes; it is not a second scan cache.
	if call.messageScanContext != nil || !sameView {
		scanBody := body
		if storageID != 0 {
			scanBody = nil
		}
		scan, err := common.GetRequestMessageScan(call.messageScanContext, scanBody)
		if err != nil {
			return jsplugin.TransformResult{}, false
		}
		if sameView {
			p.filterScan.storageID, p.filterScan.scan = storageID, scan
		} else {
			p.filterScan = &filterBodyScan{storageID: storageID, body: body, scan: scan}
		}
	}
	// Media belongs to the whole body, not only the user-authored text. Use
	// the existing host media gate once per exact immutable body. A separate
	// lexical member check avoids walking plain histories that mention files.
	if p.filterScan.mediaView == nil {
		p.filterScan.mediaView, p.filterScan.media = scanMedia(body)
	}
	if len(p.filterScan.media) > 0 {
		return jsplugin.TransformResult{}, false
	}
	if call.Stage == StageIngress {
		if !p.filterScan.attachmentsChecked {
			if filterBodyHasAttachments(body) {
				attachments := newCallMedia(&p.media, p.filterScan.mediaView, p.filterScan.media, nil)
				p.filterScan.hasAttachments = len(attachments.Attachments()) > 0
			}
			p.filterScan.attachmentsChecked = true
		}
		if p.filterScan.hasAttachments {
			return jsplugin.TransformResult{}, false
		}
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
				verdict, ok := p.filterSegment(plugin, instance, &config, call.Format, scan.Container, segment, segment.Bytes(body), config.Scope != "all")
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
		userOnly := config.Scope != "all"
		if key == "system" || key == "systemInstruction" || key == "system_instruction" {
			userOnly = false
		}
		verdict, ok := p.filterSegment(plugin, instance, &config, call.Format, "surface:"+key, segment, []byte(value.Raw), userOnly)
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

var filterAttachmentKeys = [...]string{
	"file", "fileData", "file_data", "file_id", "file_url", "file_uri", "fileUri",
	"image_url", "input_audio", "input_file", "input_image", "inlineData", "inline_data", "source",
}

// filterBodyHasAttachments checks member names once, independent of role,
// thought or text surfaces. The host remains authoritative for actual files.
func filterBodyHasAttachments(body []byte) bool {
	for position := 0; position < len(body); {
		if body[position] != '"' {
			position++
			continue
		}
		start := position + 1
		end := start
		for end < len(body) {
			if body[end] == '\\' {
				end += 2
				continue
			}
			if body[end] == '"' {
				break
			}
			end++
		}
		if end >= len(body) {
			return false
		}
		next := end + 1
		for next < len(body) && (body[next] == ' ' || body[next] == '\t' || body[next] == '\r' || body[next] == '\n') {
			next++
		}
		if next < len(body) && body[next] == ':' {
			token := body[start:end]
			key := string(token)
			if bytes.IndexByte(token, '\\') >= 0 {
				if common.Unmarshal(body[position:end+1], &key) != nil {
					return true
				}
			}
			if slices.Contains(filterAttachmentKeys[:], key) {
				return true
			}
		}
		position = end + 1
	}
	return false
}

// filterLoweredRules reports whether any rule compares an insensitive
// pattern, so the segment's texts need their lowercased forms.
func filterLoweredRules(config *filterConfig) bool {
	for _, rule := range config.Rules {
		if !rule.CaseSensitive {
			return true
		}
	}
	return false
}

// filterLower returns text as JavaScript's toLowerCase writes it. It reports
// false for the two places where Unicode's default full lowercase is not a
// per-code-point simple mapping, which JavaScript applies and Go does not:
// U+0130 expands to "i" plus a combining dot, and a capital sigma at the end
// of a word becomes a final sigma. Those rules and texts stay on JavaScript.
func filterLower(text string) (string, bool) {
	if strings.ContainsAny(text, "\u0130\u03a3") {
		return "", false
	}
	return strings.ToLower(text), true
}

func filterHasText(value gjson.Result) bool {
	return value.Exists() && value.Type != gjson.Null && value.Raw != "[]" && value.Raw != "{}" && (value.Type != gjson.String || value.Str != "")
}

func (p *Plan) filterSegment(plugin *jsplugin.LoadedPlugin, instance *request_plugin_setting.Instance, config *filterConfig, format, container string, segment msgscan.Segment, body []byte, userOnly bool) (filterVerdict, bool) {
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
	texts, ok := filterTexts(gjson.ParseBytes(body), container, segment.Role, userOnly)
	if !ok {
		return filterVerdict{}, false
	}
	// JavaScript compares against the lowercased text for an insensitive rule.
	lowered := texts
	if filterLoweredRules(config) {
		lowered = make([]string, len(texts))
		for index, text := range texts {
			if lowered[index], ok = filterLower(text); !ok {
				return filterVerdict{}, false
			}
		}
	}
	verdict := filterVerdict{rule: len(config.Rules)}
	for index, rule := range config.Rules {
		for textIndex, text := range texts {
			if !rule.CaseSensitive {
				text = lowered[textIndex]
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
		// utils.keywords lowercases on its own, exactly as the hook calls it
		// on the text it collected.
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
func filterTexts(value gjson.Result, container, role string, userOnly bool) ([]string, bool) {
	if filterDuplicateKeys(value) {
		return nil, false
	}
	if (container == "messages" || container == "contents") && !value.IsObject() {
		return nil, true
	}
	// Segment.Role also falls back to type; filtering follows the real role
	// member only, as the JavaScript predicate does.
	role = value.Get("role").Str
	if userOnly && (container == "messages" && (role == "assistant" || role == "tool") || container == "contents" && role == "model") {
		return nil, true
	}
	if userOnly && container == "input" {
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
		if surface == "system" {
			return filterContent(value, nil, false, false)
		}
		if surface == "systemInstruction" || surface == "system_instruction" {
			return filterContent(value.Get("parts"), nil, false, false)
		}
		if surface == "query" {
			return nil, true
		}
		return filterContent(value, nil, userOnly, false)
	}
	if container == "prompt" {
		if value.IsObject() {
			return nil, false
		}
		return filterContent(value, nil, userOnly, false)
	}
	if !value.IsObject() {
		return nil, true
	}
	if container == "contents" {
		return filterContent(value.Get("parts"), nil, userOnly, false)
	}
	if container == "messages" {
		texts, ok := filterContent(value.Get("content"), nil, userOnly, false)
		if !ok {
			return nil, false
		}
		filterPushText(&texts, value.Get("name").Str)
		if !filterPushJSON(&texts, value.Get("tools")) || filterHasText(value.Get("tool_calls")) {
			return nil, false
		}
		return texts, true
	}
	if container != "input" {
		return nil, true
	}
	// collectInputItems reads the name first. A present content member,
	// including explicit null, suppresses all type-specific payloads.
	filterPushText(&texts, value.Get("name").Str)
	if content := value.Get("content"); content.Exists() {
		return filterContent(content, texts, userOnly, false)
	}
	switch value.Get("type").Str {
	case "function_call":
		if !filterPushJSON(&texts, value.Get("arguments")) {
			return nil, false
		}
	case "custom_tool_call":
		if !filterPushJSON(&texts, value.Get("input")) {
			return nil, false
		}
	case "function_call_output", "custom_tool_call_output", "local_shell_call_output":
		return filterContent(value.Get("output"), texts, userOnly, false)
	case "input_text", "text", "output_text":
		filterPushText(&texts, value.Get("text").Str)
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

func filterPushJSON(texts *[]string, value gjson.Result) bool {
	if !value.Exists() || value.Type == gjson.Null {
		return true
	}
	if value.Type == gjson.String {
		filterPushText(texts, value.Str)
		return true
	}
	text, ok := filterJSONText(value)
	if ok {
		filterPushText(texts, text)
	}
	return ok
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

func filterContent(value gjson.Result, texts []string, userOnly, inToolResult bool) ([]string, bool) {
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
		typeValue := part.Get("type")
		textPart := !typeValue.Exists() || slices.Contains([]string{"text", "input_text", "output_text"}, typeValue.Str)
		if textPart && part.Get("text").Type == gjson.String {
			text := part.Get("text").Str
			if strings.HasPrefix(text, "data:") {
				ok = false
				return false
			}
			filterPushText(&texts, text)
			return true
		}
		if typeValue.Str == "tool_use" {
			if userOnly {
				return true
			}
			filterPushText(&texts, part.Get("name").Str)
			if !filterPushJSON(&texts, part.Get("input")) {
				ok = false
				return false
			}
			return true
		}
		if typeValue.Str == "tool_result" {
			if userOnly {
				return true
			}
			texts, ok = filterContent(part.Get("content"), texts, false, true)
			return ok
		}
		if source := part.Get("source"); typeValue.Str == "document" && source.IsObject() {
			if filterDuplicateKeys(source) {
				ok = false
				return false
			}
			switch source.Get("type").Str {
			case "text":
				filterPushText(&texts, source.Get("data").Str)
			case "content":
				texts, ok = filterContent(source.Get("content"), texts, userOnly, false)
			}
			return ok
		}
		call := part.Get("functionCall")
		if !filterTruthy(call) {
			call = part.Get("function_call")
		}
		if call.IsObject() {
			if userOnly {
				return true
			}
			if filterDuplicateKeys(call) {
				ok = false
				return false
			}
			filterPushText(&texts, call.Get("name").Str)
			ok = filterPushJSON(&texts, call.Get("args"))
			return ok
		}
		response := part.Get("functionResponse")
		if !filterTruthy(response) {
			response = part.Get("function_response")
		}
		if response.IsObject() {
			if userOnly {
				return true
			}
			responseBody := response.Get("response")
			if filterDuplicateKeys(response) || filterDuplicateKeys(responseBody) {
				ok = false
				return false
			}
			filterPushText(&texts, response.Get("name").Str)
			if responseBody.IsObject() {
				responseBody.ForEach(func(key, field gjson.Result) bool {
					// Object.values sorts array-index keys before other keys.
					if _, err := strconv.ParseUint(key.Str, 10, 32); err == nil {
						ok = false
						return false
					}
					ok = filterPushJSON(&texts, field)
					return ok
				})
			}
			return ok
		}
		if inToolResult && typeValue.Str != "image" && !userOnly {
			ok = filterPushJSON(&texts, part)
			return ok
		}
		return true
	})
	return texts, ok
}

// filterTruthy is JavaScript truthiness for the parsed JSON values used by
// functionCall || function_call and functionResponse || function_response.
func filterTruthy(value gjson.Result) bool {
	switch value.Type {
	case gjson.Null, gjson.False:
		return false
	case gjson.String:
		return value.Str != ""
	case gjson.Number:
		return value.Num != 0
	default:
		return true
	}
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
