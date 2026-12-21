package channel

import (
	"bytes"
	"errors"
	"io"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/reasoning"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
)

// PrepareSiteReviewBody is the final generation-policy boundary, after model
// suffixes, protocol conversion and channel parameter overrides. Ordinary
// requests retain their original reader and bytes. Unknown vendor bodies fail
// before dispatch rather than silently losing the fixed output/cost bound.
func PrepareSiteReviewBody(c *gin.Context, info *relaycommon.RelayInfo, body io.Reader) (io.Reader, error) {
	if !common.IsSiteReview(c) {
		return body, nil
	}
	invalid := errors.New("site review upstream format cannot enforce generation bounds")
	if info == nil || info.ChannelMeta == nil || body == nil || info.ChannelType == constant.ChannelTypeCodex {
		return nil, invalid
	}
	data, err := io.ReadAll(io.LimitReader(body, (1<<20)+1))
	if err != nil || len(data) > 1<<20 {
		return nil, invalid
	}
	var fields map[string]common.RawMessage
	if common.Unmarshal(data, &fields) != nil || fields == nil {
		return nil, invalid
	}
	// Decode only host-owned synthetic bodies. Messages/content remain raw,
	// including their selected-text bytes; no user request takes this path.
	remove := []string{"stream_options", "n", "tools", "tool_choice", "functions", "function_call", "web_search_options", "search_parameters", "enable_search", "thinking", "reasoning", "reasoning_effort", "thinking_budget", "enable_thinking", "think", "chat_template_kwargs", "max_tokens", "max_completion_tokens", "max_output_tokens", "min_tokens", "temperature", "top_p", "top_k"}
	for _, name := range remove {
		delete(fields, name)
	}
	model := info.UpstreamModelName
	intent := reasoning.Intent{Mode: reasoning.ModeDisabled, Effort: reasoning.EffortNone, IncludeThoughts: common.GetPointer(false)}
	format := info.GetFinalRequestRelayFormat()
	switch {
	case fields["schemaVersion"] != nil && fields["inferenceConfig"] != nil && info.ChannelType == constant.ChannelTypeAws:
		fields["inferenceConfig"] = common.RawMessage(`{"maxTokens":32,"temperature":0}`)
		delete(fields, "stream")
	case fields["contents"] != nil && format == types.RelayFormatGemini:
		generation := dto.GeminiChatGenerationConfig{MaxOutputTokens: common.GetPointer(uint(32)), Temperature: common.GetPointer(float64(0)), CandidateCount: common.GetPointer(1), ResponseMimeType: "application/json"}
		rendered, renderErr := reasoning.RenderGemini(model, intent, generation.MaxOutputTokens, 0)
		if renderErr != nil {
			return nil, invalid
		}
		generation.ThinkingConfig = rendered.Config
		fields["generationConfig"], err = common.Marshal(generation)
		delete(fields, "generation_config")
		delete(fields, "stream")
	case fields["messages"] != nil && format == types.RelayFormatClaude:
		// Bedrock/Vertex machine IDs wrap the same Claude family name.
		if index := strings.Index(model, "claude-"); index >= 0 {
			model = model[index:]
		}
		rendered, renderErr := reasoning.RenderClaude(model, intent, common.GetPointer(uint(32)), 0)
		if renderErr != nil {
			return nil, invalid
		}
		fields["max_tokens"], fields["stream"] = common.RawMessage(`32`), common.RawMessage(`true`)
		delete(fields, "output_config")
		if reasoning.IsKnownClaudeModel(model) && rendered.Thinking != nil {
			fields["thinking"], err = common.Marshal(rendered.Thinking)
		}
		if rendered.OutputEffort != "" {
			fields["output_config"], err = common.Marshal(map[string]string{"effort": string(rendered.OutputEffort)})
		}
		if !rendered.ClearSampling {
			fields["temperature"] = common.RawMessage(`0`)
		}
		delete(fields, "response_format")
	case fields["input"] != nil && format == types.RelayFormatOpenAIResponses:
		fields["max_output_tokens"], fields["stream"], fields["background"] = common.RawMessage(`32`), common.RawMessage(`true`), common.RawMessage(`false`)
		delete(fields, "response_format")
		if dto.GetOpenAIChatCapabilities(model, "none").SupportsTemperature {
			fields["temperature"] = common.RawMessage(`0`)
		}
		fields["text"] = common.RawMessage(`{"format":{"type":"json_object"}}`)
		if dto.GetOpenAIChatCapabilities(model, "none").UseMaxCompletionTokens && dto.GetOpenAIChatCapabilities(model, "none").SupportsTemperature {
			fields["reasoning"] = common.RawMessage(`{"effort":"none"}`)
		}
	case fields["messages"] != nil && info.ChannelType == constant.ChannelTypeOllama && !info.ChannelOtherSettings.OllamaOpenAIChat:
		fields["options"] = common.RawMessage(`{"num_predict":32,"temperature":0}`)
		fields["stream"], fields["think"], fields["format"] = common.RawMessage(`true`), common.RawMessage(`false`), common.RawMessage(`"json"`)
		delete(fields, "response_format")
	case fields["messages"] != nil && (format == "" || format == types.RelayFormatOpenAI):
		capabilities := dto.GetOpenAIChatCapabilities(model, "none")
		capField := "max_tokens"
		if capabilities.UseMaxCompletionTokens {
			capField = "max_completion_tokens"
		}
		fields[capField], fields["stream"] = common.RawMessage(`32`), common.RawMessage(`true`)
		if info.SupportStreamOptions {
			fields["stream_options"] = common.RawMessage(`{"include_usage":true}`)
		}
		if capabilities.SupportsTemperature {
			fields["temperature"] = common.RawMessage(`0`)
		}
		switch info.ChannelType {
		case constant.ChannelTypeDeepSeek, constant.ChannelTypeVolcEngine, constant.ChannelTypeZhipu_v4:
			fields["thinking"] = common.RawMessage(`{"type":"disabled"}`)
		case constant.ChannelTypeAli, constant.ChannelTypeSiliconFlow:
			fields["enable_thinking"] = common.RawMessage(`false`)
		case constant.ChannelTypeOllama:
			fields["think"] = common.RawMessage(`false`)
		case constant.ChannelTypeOpenRouter:
			fields["reasoning"] = common.RawMessage(`{"enabled":false}`)
		case constant.ChannelTypeOpenAI, constant.ChannelTypeAzure:
			if capabilities.UseMaxCompletionTokens && capabilities.SupportsTemperature {
				fields["reasoning_effort"] = common.RawMessage(`"none"`)
			}
		}
		switch info.ChannelType {
		case constant.ChannelTypeOpenAI, constant.ChannelTypeAzure, constant.ChannelTypeDeepSeek, constant.ChannelTypeAli, constant.ChannelTypeSiliconFlow, constant.ChannelTypeOpenRouter, constant.ChannelTypeOllama:
			fields["response_format"] = common.RawMessage(`{"type":"json_object"}`)
		}
	default:
		return nil, invalid
	}
	if err != nil {
		return nil, invalid
	}
	data, err = common.Marshal(fields)
	if err != nil || len(data) > 1<<20 {
		return nil, invalid
	}
	info.IsStream = true
	return bytes.NewReader(data), nil
}
