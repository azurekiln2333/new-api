package gemini

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/MoeForge/moego/base64"
	"github.com/MoeForge/moego/ojson"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/relay/channel/openai"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

func buildUsageFromGeminiMetadata(metadata *dto.GeminiUsageMetadata, fallbackPromptTokens int) dto.Usage {
	usage := relayconvert.UsageFromGeminiMetadata(metadata, fallbackPromptTokens)
	if usage == nil {
		return dto.Usage{}
	}
	return *usage
}

func attachEstimatedGeminiBillingUsage(usage *dto.Usage) *dto.Usage {
	if usage != nil && usage.BillingUsage == nil {
		usage.BillingUsage = dto.NewEstimatedGeminiChatBillingUsage(usage)
	}
	return usage
}

// patchGeminiZeroCompletionUsage estimates completion tokens locally when upstream
// usageMetadata was billable but reported zero completion tokens even though output
// content was actually received. Typical case: the client aborts a stream before the
// final chunk that carries candidatesTokenCount, leaving prompt-only metadata; without
// this patch the output side would settle at zero quota. Text and inline media are
// estimated together: the text estimate alone must not hide countable PCM audio or
// images in the same response.
func patchGeminiZeroCompletionUsage(c *gin.Context, info *relaycommon.RelayInfo, usage *dto.Usage, responseText string, inlineOutput geminiInlineOutput) {
	if usage == nil || usage.CompletionTokens > 0 {
		return
	}
	inlineTokens, _ := inlineOutput.estimate()
	if responseText == "" && inlineTokens == 0 {
		return
	}
	estimated := service.ResponseText2Usage(c, responseText, info.UpstreamModelName, usage.PromptTokens)
	usage.CompletionTokens = estimated.CompletionTokens
	usedInline := inlineOutput.fillMissingCompletion(usage)
	usage.TotalTokens = usage.PromptTokens + usage.CompletionTokens
	// Settlement prefers BillingUsage, so fill the missing completion in the
	// original upstream dialect without discarding cache or modality details.
	if usage.BillingUsage != nil {
		usage.BillingUsage = dto.CloneBillingUsageWithEstimatedCompletion(usage.BillingUsage, usage.CompletionTokens)
		if usedInline && usage.BillingUsage.GeminiUsageMetadata != nil {
			// Settlement sums every AUDIO entry, so the inline estimate replaces
			// any upstream AUDIO entry (or clears it when only images were estimated).
			metadata := usage.BillingUsage.GeminiUsageMetadata
			metadata.CandidatesTokensDetails = slices.DeleteFunc(metadata.CandidatesTokensDetails, func(detail dto.GeminiPromptTokensDetails) bool {
				return strings.EqualFold(strings.TrimSpace(detail.Modality), "AUDIO")
			})
			if audioTokens := usage.CompletionTokenDetails.AudioTokens; audioTokens > 0 {
				metadata.CandidatesTokensDetails = append(metadata.CandidatesTokensDetails, dto.GeminiPromptTokensDetails{Modality: "AUDIO", TokenCount: audioTokens})
			}
		}
	} else {
		usage.BillingUsage = dto.NewEstimatedGeminiChatBillingUsage(usage)
	}
}

func geminiResponseUsageText(response *dto.GeminiChatResponse) string {
	if response == nil {
		return ""
	}
	var text strings.Builder
	for _, candidate := range response.Candidates {
		for _, part := range candidate.Content.Parts {
			if part.Text != "" {
				text.WriteString(part.Text)
			}
			// Function calls are most of an agent turn's output.
			if part.FunctionCall != nil {
				text.WriteString(part.FunctionCall.FunctionName)
				args, _ := common.Marshal(part.FunctionCall.Arguments)
				text.Write(args)
			}
		}
	}
	return text.String()
}

// geminiGroundingCounter accumulates Google Search grounding across one
// upstream response (every stream frame and candidate). Gemini 3 bills each
// unique non-empty search query ("we ignore the empty web search queries when
// counting unique queries", ai.google.dev/gemini-api/docs/google-search);
// Gemini 2.5 and older bill once per grounded prompt, counted here when the
// response carries any search query. Both quantities are recorded and the
// tool price table decides which one costs money for a model. Image-search
// queries count like web-search queries; Google documents no separate rule.
// Google documents no response field holding the billed count, so the unique
// query set is the best available evidence, not a guaranteed match.
type geminiGroundingCounter struct {
	queries map[string]struct{}
}

func (g *geminiGroundingCounter) observe(response *dto.GeminiChatResponse) {
	for _, candidate := range response.Candidates {
		metadata := candidate.GroundingMetadata
		if metadata == nil {
			continue
		}
		for _, query := range slices.Concat(metadata.WebSearchQueries, metadata.ImageSearchQueries) {
			query = strings.TrimSpace(query)
			if query == "" {
				continue
			}
			if g.queries == nil {
				g.queries = make(map[string]struct{})
			}
			g.queries[query] = struct{}{}
		}
	}
}

func (g *geminiGroundingCounter) commit(info *relaycommon.RelayInfo) {
	if len(g.queries) == 0 {
		return
	}
	info.SetBillableToolCount(dto.BuildInToolGoogleSearch, len(g.queries))
	info.SetBillableToolCount(relaycommon.GoogleSearchGroundedPromptTool, 1)
}

func countGeminiBillableFunctionCalls(info *relaycommon.RelayInfo, response *dto.GeminiChatResponse) {
	if info == nil || response == nil {
		return
	}
	for _, candidate := range response.Candidates {
		for _, part := range candidate.Content.Parts {
			if part.FunctionCall == nil {
				continue
			}
			if part.FunctionCall.WillContinue != nil && *part.FunctionCall.WillContinue {
				continue
			}
			info.CountBillableToolCall(dto.BuildInCallFunctionCall, part.FunctionCall.FunctionName)
		}
	}
}

func buildUsageFromGeminiResponse(c *gin.Context, info *relaycommon.RelayInfo, response *dto.GeminiChatResponse) dto.Usage {
	metadata := response.GetUsageMetadata()
	if dto.HasGeminiUsageMetadataTokens(metadata) {
		promptTokens := info.GetKnownPromptTokens()
		if metadata.PromptTokenCount+metadata.ToolUsePromptTokenCount <= 0 {
			promptTokens = info.GetEstimatePromptTokens()
		}
		usage := buildUsageFromGeminiMetadata(metadata, promptTokens)
		if usage.CompletionTokens == 0 {
			var inlineOutput geminiInlineOutput
			inlineOutput.observe(response)
			patchGeminiZeroCompletionUsage(c, info, &usage, geminiResponseUsageText(response), inlineOutput)
		}
		return usage
	}
	var inlineOutput geminiInlineOutput
	inlineOutput.observe(response)
	usage := service.ResponseText2Usage(c, geminiResponseUsageText(response), info.UpstreamModelName, info.GetEstimatePromptTokens())
	if inlineOutput.fillMissingCompletion(usage) {
		usage.TotalTokens = usage.PromptTokens + usage.CompletionTokens
	}
	attachEstimatedGeminiBillingUsage(usage)
	return *usage
}

const (
	// geminiInlineImageCompletionTokens is the completion estimate for one
	// inline image when upstream reports no completion tokens.
	geminiInlineImageCompletionTokens = 1400
	// geminiAudioTokensPerSecond is Gemini's audio token rate: "Audio tokens
	// correspond to 25 tokens per second of audio"
	// (ai.google.dev/gemini-api/docs/pricing).
	geminiAudioTokensPerSecond = 25
)

// geminiInlineOutput estimates the completion tokens of inline media when
// upstream usageMetadata does not report them. Each non-empty image/* part
// counts geminiInlineImageCompletionTokens. PCM audio (audio/l16 or audio/pcm
// with a rate, as Gemini TTS returns) counts geminiAudioTokensPerSecond, with
// its length taken from the 16-bit sample count. Other audio has no measurable
// length here and other media is not image output, so both add nothing.
type geminiInlineOutput struct {
	images int
	audio  time.Duration
}

func (o *geminiInlineOutput) observe(response *dto.GeminiChatResponse) {
	if response == nil {
		return
	}
	for _, candidate := range response.Candidates {
		for _, part := range candidate.Content.Parts {
			if part.InlineData == nil {
				continue
			}
			mediaType, params, err := mime.ParseMediaType(part.InlineData.MimeType)
			if err != nil {
				continue
			}
			if strings.HasPrefix(mediaType, "image/") {
				if strings.TrimSpace(part.InlineData.Data) != "" {
					o.images++
				}
				continue
			}
			o.audio += geminiPCMDuration(mediaType, params, part.InlineData.Data)
		}
	}
}

func (o geminiInlineOutput) audioTokens() int {
	if o.audio <= 0 {
		return 0
	}
	secs := int64(o.audio / time.Second)
	rem := int64(o.audio % time.Second)
	remTokens := (rem*geminiAudioTokensPerSecond + int64(time.Second) - 1) / int64(time.Second)
	return common.QuotaFromFloat(float64(secs)*geminiAudioTokensPerSecond + float64(remTokens))
}

func (o geminiInlineOutput) estimate() (completionTokens int, audioTokens int) {
	audioTokens = o.audioTokens()
	completionTokens = common.QuotaFromFloat(float64(o.images)*geminiInlineImageCompletionTokens + float64(audioTokens))
	audioTokens = min(audioTokens, completionTokens)
	return completionTokens, audioTokens
}

// fillMissingCompletion adds the inline media estimate when upstream reported
// no output total. The text estimate is already in usage when the caller had
// text, so the inline tokens are added on top of it instead of being skipped,
// and the audio part is recorded as audio output so tiered expressions price
// it with ao. It reports whether an inline estimate was applied.
func (o geminiInlineOutput) fillMissingCompletion(usage *dto.Usage) bool {
	completionTokens, audioTokens := o.estimate()
	if completionTokens == 0 {
		return false
	}
	usage.CompletionTokens += completionTokens
	usage.CompletionTokenDetails.AudioTokens = audioTokens
	return true
}

// geminiPCMDuration returns the length of base64 16-bit PCM audio, or 0 when
// the mediaType is not PCM, its rate or channel count is implausible, or the
// data is not valid base64 holding whole 16-bit samples.
func geminiPCMDuration(mediaType string, params map[string]string, data string) time.Duration {
	if mediaType != "audio/l16" && mediaType != "audio/pcm" {
		return 0
	}
	rate, err := strconv.Atoi(params["rate"])
	if err != nil || rate < 8000 || rate > 192000 {
		return 0
	}
	channels := 1
	if value, ok := params["channels"]; ok {
		channels, err = strconv.Atoi(value)
		if err != nil || channels < 1 || channels > 8 {
			return 0
		}
	}
	decodedLen, err := base64.StdEncoding.ValidateString(data)
	if err != nil || decodedLen == 0 {
		return 0
	}
	pcmBytes := int64(decodedLen)
	bytesPerSecond := int64(rate * channels * 2)
	if pcmBytes%int64(channels*2) != 0 {
		return 0
	}
	return time.Duration(pcmBytes/bytesPerSecond)*time.Second +
		time.Duration(pcmBytes%bytesPerSecond)*time.Second/time.Duration(bytesPerSecond)
}

func responseGeminiChat2OpenAI(c *gin.Context, response *dto.GeminiChatResponse) *dto.OpenAITextResponse {
	return relayconvert.ResponseGeminiChat2OpenAI(helper.GetResponseID(c), common.GetTimestamp(), response)
}

func streamResponseGeminiChat2OpenAI(geminiResponse *dto.GeminiChatResponse) (*dto.ChatCompletionsStreamResponse, bool) {
	return relayconvert.StreamResponseGeminiChat2OpenAI(geminiResponse)
}

func handleStream(c *gin.Context, info *relaycommon.RelayInfo, resp *dto.ChatCompletionsStreamResponse) error {
	streamData, err := common.Marshal(resp)
	if err != nil {
		return fmt.Errorf("failed to marshal stream response: %w", err)
	}
	err = openai.HandleStreamFormat(c, info, string(streamData), info.ChannelSetting.ForceFormat, info.ChannelSetting.ThinkingToContent)
	if err != nil {
		return fmt.Errorf("failed to handle stream format: %w", err)
	}
	return nil
}

func handleFinalStream(c *gin.Context, info *relaycommon.RelayInfo, resp *dto.ChatCompletionsStreamResponse) error {
	streamData, err := common.Marshal(resp)
	if err != nil {
		return fmt.Errorf("failed to marshal stream response: %w", err)
	}
	openai.HandleFinalResponse(c, info, string(streamData), resp.Id, resp.Created, resp.Model, resp.GetSystemFingerprint(), resp.Usage, false)
	return nil
}

func geminiStreamHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response, callback func(data string, geminiResponse *dto.GeminiChatResponse) bool) (_ *dto.Usage, responseErr *types.NewAPIError) {
	defer func() {
		if responseErr != nil && resp != nil {
			types.ErrOptionWithUpstreamStatusCode(resp.StatusCode)(responseErr)
		}
	}()
	var usage = &dto.Usage{}
	var inlineOutput geminiInlineOutput
	var hasBillableUsageMetadata bool
	var streamErr error
	var accumulatedUsageMetadata *dto.GeminiUsageMetadata
	var grounding geminiGroundingCounter
	responseText := strings.Builder{}

	helper.StreamScannerHandler(c, resp, info, func(data string, sr *helper.StreamResult) {
		var geminiResponse dto.GeminiChatResponse
		if err := common.UnmarshalJsonStr(data, &geminiResponse); err != nil {
			streamErr = fmt.Errorf("unmarshal Gemini stream response: %w", err)
			sr.Stop(streamErr)
			return
		}

		if len(geminiResponse.Candidates) == 0 && geminiResponse.PromptFeedback != nil && geminiResponse.PromptFeedback.BlockReason != nil {
			service.CaptureUpstreamError(c.Request.Context(), resp, common.StringToByteSlice(data))
			info.PerformanceBusinessRejection = true
			common.SetContextKey(c, constant.ContextKeyAdminRejectReason, fmt.Sprintf("gemini_block_reason=%s", *geminiResponse.PromptFeedback.BlockReason))
		}
		info.ObserveResponseModel(ojson.Get(data, "modelVersion").Str)
		for _, candidate := range geminiResponse.Candidates {
			if candidate.FinishReason == nil || *candidate.FinishReason == "" || *candidate.FinishReason == "FINISH_REASON_UNSPECIFIED" {
				continue
			}
			switch *candidate.FinishReason {
			case "SAFETY", "RECITATION", "BLOCKLIST", "PROHIBITED_CONTENT", "SPII", "IMAGE_SAFETY", "IMAGE_PROHIBITED_CONTENT", "IMAGE_RECITATION":
				info.PerformanceBusinessRejection = true
			}
			info.StreamStatus.MarkCompleted()
		}

		// Commit on every frame so a client abort keeps the queries seen so far.
		grounding.observe(&geminiResponse)
		grounding.commit(info)
		countGeminiBillableFunctionCalls(info, &geminiResponse)

		// 统计图片和音频输出
		inlineOutput.observe(&geminiResponse)
		responseText.WriteString(geminiResponseUsageText(&geminiResponse))

		// 更新使用量统计
		if metadata := geminiResponse.GetUsageMetadata(); dto.HasGeminiUsageMetadataTokens(metadata) {
			accumulatedUsageMetadata = dto.MergeGeminiUsageMetadataNonZero(accumulatedUsageMetadata, metadata)
			mappedUsage := buildUsageFromGeminiMetadata(accumulatedUsageMetadata, info.GetKnownPromptTokens())
			*usage = mappedUsage
			hasBillableUsageMetadata = true
		}

		if !callback(data, &geminiResponse) {
			if isGeminiDownstreamStop(c, info) {
				sr.Stop(nil)
				return
			}
			streamErr = errors.New("Gemini stream callback stopped")
			sr.Stop(streamErr)
		}
	})
	info.StreamStatus.RequireTerminal()

	if !hasBillableUsageMetadata {
		if info.ReceivedResponseCount > 0 {
			usage = service.ResponseText2Usage(c, responseText.String(), info.UpstreamModelName, info.GetEstimatePromptTokens())
		} else {
			usage = &dto.Usage{}
		}
		if inlineOutput.fillMissingCompletion(usage) {
			usage.TotalTokens = usage.PromptTokens + usage.CompletionTokens
			common.SetContextKey(c, constant.ContextKeyLocalCountTokens, true)
		}
		attachEstimatedGeminiBillingUsage(usage)
	} else {
		if usage.PromptTokens == 0 {
			*usage = buildUsageFromGeminiMetadata(accumulatedUsageMetadata, info.GetEstimatePromptTokens())
		}
		patchGeminiZeroCompletionUsage(c, info, usage, responseText.String(), inlineOutput)
	}

	if streamErr != nil {
		return usage, types.NewOpenAIError(streamErr, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
	}
	if info.StreamStatus != nil && !info.StreamStatus.IsNormalEnd() {
		logger.LogWarn(c, common.LogText("Gemini stream ended unexpectedly: %s", info.StreamStatus.Summary()))
	}

	return usage, nil
}

func isGeminiDownstreamStop(c *gin.Context, info *relaycommon.RelayInfo) bool {
	if c != nil && c.Request != nil && c.Request.Context().Err() != nil {
		return true
	}
	return info != nil && info.StreamStatus != nil &&
		info.StreamStatus.EndReason == relaycommon.StreamEndReasonClientGone
}

func GeminiChatStreamHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*dto.Usage, *types.NewAPIError) {
	id := helper.GetResponseID(c)
	createAt := common.GetTimestamp()
	finishReason := constant.FinishReasonStop
	toolCallIndexByChoice := make(map[int]map[string]int)
	nextToolCallIndexByChoice := make(map[int]int)
	finishedCandidates := make(map[int]bool)
	toolCallCandidates := make(map[int]bool)

	usage, err := geminiStreamHandler(c, info, resp, func(data string, geminiResponse *dto.GeminiChatResponse) bool {
		response, _ := streamResponseGeminiChat2OpenAI(geminiResponse)
		response.Id = id
		response.Created = createAt
		response.Model = info.UpstreamModelName
		// STOP is not placed on the content choice (stateless callers read
		// isStop); record the per-candidate stop reason here.
		stopCandidates := make(map[int]bool)
		for candidateIdx := range geminiResponse.Candidates {
			candidate := &geminiResponse.Candidates[candidateIdx]
			if candidate.FinishReason != nil && *candidate.FinishReason == "STOP" {
				stopCandidates[int(candidate.Index)] = true
			}
		}
		for choiceIdx := range response.Choices {
			choiceKey := response.Choices[choiceIdx].Index
			if len(response.Choices[choiceIdx].Delta.ToolCalls) > 0 {
				toolCallCandidates[choiceKey] = true
			}
			for toolIdx := range response.Choices[choiceIdx].Delta.ToolCalls {
				tool := &response.Choices[choiceIdx].Delta.ToolCalls[toolIdx]
				if tool.ID == "" {
					continue
				}
				m := toolCallIndexByChoice[choiceKey]
				if m == nil {
					m = make(map[string]int)
					toolCallIndexByChoice[choiceKey] = m
				}
				if idx, ok := m[tool.ID]; ok {
					tool.SetIndex(idx)
					continue
				}
				idx := nextToolCallIndexByChoice[choiceKey]
				nextToolCallIndexByChoice[choiceKey] = idx + 1
				m[tool.ID] = idx
				tool.SetIndex(idx)
			}
		}

		// A finished candidate never carries another content delta; its later
		// frames are dropped here so a stale finish reason cannot take text.
		// Finish reasons are per candidate: a tool call in one candidate never
		// rewrites another candidate's stop.
		terminalReasons := make(map[int]string)
		kept := make([]dto.ChatCompletionsStreamResponseChoice, 0, len(response.Choices))
		for choiceIdx := range response.Choices {
			choice := response.Choices[choiceIdx]
			if finishedCandidates[choice.Index] {
				continue
			}
			if choice.FinishReason != nil && *choice.FinishReason != "" {
				terminalReasons[choice.Index] = *choice.FinishReason
				choice.FinishReason = nil
			}
			if stopCandidates[choice.Index] {
				terminalReasons[choice.Index] = constant.FinishReasonStop
			}
			if choice.Delta.GetContentString() == "" && choice.Delta.GetReasoningContent() == "" && len(choice.Delta.ToolCalls) == 0 && len(choice.Delta.Annotations) == 0 {
				continue
			}
			kept = append(kept, choice)
		}
		// Keep the choice indexes in stream order: later processing reads the
		// first choice as the first response's leading chunk.
		slices.SortFunc(kept, func(a, b dto.ChatCompletionsStreamResponseChoice) int { return a.Index - b.Index })
		response.Choices = kept

		logger.LogDebug(c, "info.SendResponseCount = %d", info.SendResponseCount)
		firstResponse := info.SendResponseCount == 0
		// send first response
		if firstResponse {
			emptyResponse := helper.GenerateStartEmptyResponse(id, createAt, info.UpstreamModelName, nil)
			// Claude message_start is emitted from this first OpenAI chunk.
			// Carry upstream usage when the current Gemini frame provided it.
			emptyResponse.Usage = response.Usage
			// Tool headers travel once, on the start frame, at each candidate's
			// own choice index so later delta frames (which only carry
			// arguments) still line up with their identity.
			startChoices := make([]dto.ChatCompletionsStreamResponseChoice, 0, len(response.Choices))
			for choiceIdx := range response.Choices {
				choice := response.Choices[choiceIdx]
				if choice.Delta.GetContentString() == "" && choice.Delta.GetReasoningContent() == "" && len(choice.Delta.ToolCalls) == 0 && len(choice.Delta.Annotations) == 0 {
					continue
				}
				startChoice := dto.ChatCompletionsStreamResponseChoice{
					Index: choice.Index,
					Delta: dto.ChatCompletionsStreamResponseChoiceDelta{Role: "assistant", Content: common.GetPointer("")},
				}
				if len(choice.Delta.ToolCalls) > 0 {
					headers := make([]dto.ToolCallResponse, len(choice.Delta.ToolCalls))
					for toolIdx := range choice.Delta.ToolCalls {
						headers[toolIdx] = choice.Delta.ToolCalls[toolIdx]
						headers[toolIdx].Function.Arguments = ""
					}
					startChoice.Delta.ToolCalls = headers
				}
				startChoices = append(startChoices, startChoice)
			}
			if len(startChoices) > 0 {
				emptyResponse.Choices = startChoices
			}
			if err := handleStream(c, info, emptyResponse); err != nil {
				logger.LogError(c, err.Error())
			}
			// Headers were already delivered on the start frame; drop them
			// from the delta so arguments are not re-announced with identity.
			// Candidates without tool calls are untouched.
			for choiceIdx := range response.Choices {
				for callIdx := range response.Choices[choiceIdx].Delta.ToolCalls {
					response.Choices[choiceIdx].Delta.ToolCalls[callIdx].ID = ""
					response.Choices[choiceIdx].Delta.ToolCalls[callIdx].Type = nil
					response.Choices[choiceIdx].Delta.ToolCalls[callIdx].Function.Name = ""
				}
			}
		}

		if info.RelayFormat == types.RelayFormatClaude {
			// Claude streams carry the length or tool_calls reason in the final
			// message_delta.
			for choiceIdx := range response.Choices {
				response.Choices[choiceIdx].FinishReason = nil
			}
			if len(response.Choices) > 0 {
				if err := handleStream(c, info, response); err != nil {
					logger.LogError(c, err.Error())
				}
			}
			sawToolCalls := false
			for candidateIndex, reason := range terminalReasons {
				finishedCandidates[candidateIndex] = true
				if reason == types.FinishReasonLength {
					finishReason = constant.FinishReasonLength
				}
				if reason == types.FinishReasonToolCalls {
					sawToolCalls = true
				}
			}
			if finishReason == constant.FinishReasonStop && (sawToolCalls || len(toolCallCandidates) > 0) {
				finishReason = constant.FinishReasonToolCalls
			}
			return true
		}
		if len(response.Choices) > 0 {
			if err := handleStream(c, info, response); err != nil {
				logger.LogError(c, err.Error())
			}
		}
		for candidateIndex, reason := range terminalReasons {
			finishedCandidates[candidateIndex] = true
			if toolCallCandidates[candidateIndex] && (reason == types.FinishReasonStop || reason == types.FinishReasonToolCalls) {
				reason = types.FinishReasonToolCalls
			}
			stop := helper.GenerateStopResponse(id, createAt, info.UpstreamModelName, reason)
			if len(stop.Choices) > 0 {
				stop.Choices[0].Index = candidateIndex
			}
			if err := handleStream(c, info, stop); err != nil {
				logger.LogError(c, err.Error())
			}
		}
		return true
	})

	if err != nil {
		return usage, err
	}

	response := helper.GenerateFinalUsageResponse(id, createAt, info.UpstreamModelName, *usage)
	if info.RelayFormat == types.RelayFormatClaude && info.ClaudeConvertInfo != nil && !info.ClaudeConvertInfo.Done {
		response = helper.GenerateStopResponse(id, createAt, info.UpstreamModelName, finishReason)
		response.Usage = usage
	}
	handleErr := handleFinalStream(c, info, response)
	if handleErr != nil {
		common.SysLog(common.LogText("send final response failed: %s", handleErr.Error()))
	}
	return usage, nil
}
func GeminiChatHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (_ *dto.Usage, responseErr *types.NewAPIError) {
	defer func() {
		if responseErr != nil && resp != nil {
			types.ErrOptionWithUpstreamStatusCode(resp.StatusCode)(responseErr)
		}
	}()
	responseBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
	}
	service.CloseResponseBodyGracefully(resp)
	logger.LogDebug(c, "Gemini response body: %s", responseBody)
	var geminiResponse dto.GeminiChatResponse
	err = common.Unmarshal(responseBody, &geminiResponse)
	if err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
	}
	info.ObserveResponseModel(ojson.GetBytes(responseBody, "modelVersion").Str)
	var grounding geminiGroundingCounter
	grounding.observe(&geminiResponse)
	grounding.commit(info)
	countGeminiBillableFunctionCalls(info, &geminiResponse)
	if len(geminiResponse.Candidates) == 0 {
		usage := buildUsageFromGeminiResponse(c, info, &geminiResponse)

		var newAPIError *types.NewAPIError
		if geminiResponse.PromptFeedback != nil && geminiResponse.PromptFeedback.BlockReason != nil {
			service.CaptureUpstreamError(c.Request.Context(), resp, responseBody)
			info.PerformanceBusinessRejection = true
			common.SetContextKey(c, constant.ContextKeyAdminRejectReason, fmt.Sprintf("gemini_block_reason=%s", *geminiResponse.PromptFeedback.BlockReason))
			newAPIError = types.NewOpenAIError(
				errors.New("request blocked by Gemini API: "+*geminiResponse.PromptFeedback.BlockReason),
				types.ErrorCodePromptBlocked,
				http.StatusBadRequest,
			)
		} else {
			common.SetContextKey(c, constant.ContextKeyAdminRejectReason, "gemini_empty_candidates")
			newAPIError = types.NewOpenAIError(
				errors.New("empty response from Gemini API"),
				types.ErrorCodeEmptyResponse,
				http.StatusInternalServerError,
			)
		}

		types.ErrOptionWithUpstreamStatusCode(resp.StatusCode)(newAPIError)
		service.ResetStatusCode(newAPIError, c.GetString("status_code_mapping"))
		clientError := service.PrepareSafeClientError(c, newAPIError)

		switch info.RelayFormat {
		case types.RelayFormatClaude:
			payload := gin.H{
				"type":  "error",
				"error": clientError.ToClaudeError(common.UpstreamAddresses(c)...),
			}
			service.AddOutboundUpstreamStatus(payload, newAPIError)
			c.JSON(clientError.StatusCode, payload)
		default:
			payload := gin.H{"error": clientError.ToOpenAIError(common.UpstreamAddresses(c)...)}
			service.AddOutboundUpstreamStatus(payload, newAPIError)
			c.JSON(clientError.StatusCode, payload)
		}
		return &usage, nil
	}
	fullTextResponse := responseGeminiChat2OpenAI(c, &geminiResponse)
	fullTextResponse.Model = info.UpstreamModelName
	usage := buildUsageFromGeminiResponse(c, info, &geminiResponse)

	fullTextResponse.Usage = usage

	switch info.RelayFormat {
	case types.RelayFormatOpenAI:
		responseBody, err = common.Marshal(fullTextResponse)
		if err != nil {
			return nil, types.NewError(err, types.ErrorCodeBadResponseBody)
		}
	case types.RelayFormatClaude:
		convertResult, err := service.ConvertResponse(c, info, types.RelayFormatClaude, fullTextResponse)
		if err != nil {
			return nil, types.NewError(err, types.ErrorCodeBadResponseBody)
		}
		claudeRespStr, err := common.Marshal(convertResult.Value)
		if err != nil {
			return nil, types.NewError(err, types.ErrorCodeBadResponseBody)
		}
		responseBody = claudeRespStr
	case types.RelayFormatGemini:
		break
	}

	service.IOCopyBytesGracefully(c, resp, responseBody)

	return &usage, nil
}

func GeminiEmbeddingHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (_ *dto.Usage, responseErr *types.NewAPIError) {
	defer func() {
		if responseErr != nil && resp != nil {
			types.ErrOptionWithUpstreamStatusCode(resp.StatusCode)(responseErr)
		}
	}()
	defer service.CloseResponseBodyGracefully(resp)

	responseBody, readErr := io.ReadAll(resp.Body)
	if readErr != nil {
		return nil, types.NewOpenAIError(readErr, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
	}

	var geminiResponse dto.GeminiBatchEmbeddingResponse
	if jsonErr := common.Unmarshal(responseBody, &geminiResponse); jsonErr != nil {
		return nil, types.NewOpenAIError(jsonErr, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
	}

	// convert to openai format response
	openAIResponse := dto.OpenAIEmbeddingResponse{
		Object: "list",
		Data:   make([]dto.OpenAIEmbeddingResponseItem, 0, len(geminiResponse.Embeddings)),
		Model:  info.UpstreamModelName,
	}

	for i, embedding := range geminiResponse.Embeddings {
		openAIResponse.Data = append(openAIResponse.Data, dto.OpenAIEmbeddingResponseItem{
			Object:    "embedding",
			Embedding: embedding.Values,
			Index:     i,
		})
	}

	// calculate usage
	// https://ai.google.dev/gemini-api/docs/pricing?hl=zh-cn#text-embedding-004
	// Google has not yet clarified how embedding models will be billed
	// refer to openai billing method to use input tokens billing
	// https://platform.openai.com/docs/guides/embeddings#what-are-embeddings
	var usage *dto.Usage
	if upstream := geminiResponse.UsageMetadata.GeminiUsageMetadata(); upstream != nil {
		promptTokens := info.GetKnownPromptTokens()
		if upstream.PromptTokenCount+upstream.ToolUsePromptTokenCount <= 0 {
			promptTokens = info.GetEstimatePromptTokens()
		}
		upstreamUsage := buildUsageFromGeminiMetadata(upstream, promptTokens)
		usage = &upstreamUsage
	} else {
		usage = service.ResponseText2Usage(c, "", info.UpstreamModelName, info.GetEstimatePromptTokens())
	}
	openAIResponse.Usage = *usage

	jsonResponse, jsonErr := common.Marshal(openAIResponse)
	if jsonErr != nil {
		return nil, types.NewOpenAIError(jsonErr, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
	}

	service.IOCopyBytesGracefully(c, resp, jsonResponse)
	return usage, nil
}

func GeminiImageHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (_ *dto.Usage, responseErr *types.NewAPIError) {
	defer func() {
		if responseErr != nil && resp != nil {
			types.ErrOptionWithUpstreamStatusCode(resp.StatusCode)(responseErr)
		}
	}()
	responseBody, readErr := io.ReadAll(resp.Body)
	if readErr != nil {
		return nil, types.NewOpenAIError(readErr, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
	}
	_ = resp.Body.Close()

	var geminiResponse dto.GeminiImageResponse
	if jsonErr := common.Unmarshal(responseBody, &geminiResponse); jsonErr != nil {
		return nil, types.NewOpenAIError(jsonErr, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
	}

	if len(geminiResponse.Predictions) == 0 {
		return nil, types.NewOpenAIError(errors.New("no images generated"), types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
	}

	// convert to openai format response
	openAIResponse := dto.ImageResponse{
		Created: common.GetTimestamp(),
		Data:    make([]dto.ImageData, 0, len(geminiResponse.Predictions)),
	}

	for _, prediction := range geminiResponse.Predictions {
		if prediction.RaiFilteredReason != "" {
			continue // skip filtered image
		}
		openAIResponse.Data = append(openAIResponse.Data, dto.ImageData{
			B64Json: prediction.BytesBase64Encoded,
		})
	}

	jsonResponse, jsonErr := common.Marshal(openAIResponse)
	if jsonErr != nil {
		return nil, types.NewError(jsonErr, types.ErrorCodeBadResponseBody)
	}

	c.Writer.Header().Set("Content-Type", "application/json")
	c.Writer.WriteHeader(resp.StatusCode)
	_, _ = c.Writer.Write(jsonResponse)

	// https://github.com/google-gemini/cookbook/blob/719a27d752aac33f39de18a8d3cb42a70874917e/quickstarts/Counting_Tokens.ipynb
	// each image has fixed 258 tokens
	const imageTokens = 258
	generatedImages := len(openAIResponse.Data)

	usage := &dto.Usage{
		PromptTokens:     imageTokens * generatedImages, // each generated image has fixed 258 tokens
		CompletionTokens: 0,                             // image generation does not calculate completion tokens
		TotalTokens:      imageTokens * generatedImages,
	}

	return usage, nil
}

type GeminiModelsResponse struct {
	Models        []dto.GeminiModel `json:"models"`
	NextPageToken string            `json:"nextPageToken"`
}

func FetchGeminiModels(ctx context.Context, baseURL, apiKey string, setting dto.ChannelSettings, headers http.Header) ([]string, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	// The caller holds one discovery lease across every page.
	allModels := make([]string, 0)
	nextPageToken := ""
	seenPageTokens := make(map[string]struct{})
	const maxPages = 100

	for range maxPages {
		requestURL := strings.TrimRight(baseURL, "/") + "/v1beta/models"
		if nextPageToken != "" {
			requestURL += "?pageToken=" + url.QueryEscape(nextPageToken)
		}

		request, err := http.NewRequestWithContext(ctx, http.MethodGet, requestURL, nil)
		if err != nil {
			return nil, fmt.Errorf("failed to create request: %w", err)
		}

		request.Header.Set("x-goog-api-key", apiKey)
		for name, values := range headers {
			request.Header.Del(name)
			for _, value := range values {
				request.Header.Add(name, value)
			}
		}

		response, err := service.DoChannelManagementRequest(service.ChannelManagementCall{
			Request: request, Settings: setting,
		})
		if err != nil {
			return nil, fmt.Errorf("request failed: %w", err)
		}

		body, err := io.ReadAll(response.Body)
		_ = response.Body.Close()
		if err != nil {
			return nil, fmt.Errorf("failed to read response: %w", err)
		}
		if response.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("server returned error %d: %s", response.StatusCode, string(body))
		}

		var modelsResponse struct {
			GeminiModelsResponse
			Error any `json:"error"`
		}
		if err = common.Unmarshal(body, &modelsResponse); err != nil {
			return nil, fmt.Errorf("failed to parse response: %w", err)
		}
		if modelsResponse.Error != nil || modelsResponse.Models == nil {
			return nil, errors.New("invalid Gemini models response")
		}

		for _, model := range modelsResponse.Models {
			modelNameValue, ok := model.Name.(string)
			if !ok {
				return nil, errors.New("invalid Gemini model name")
			}
			modelName := strings.TrimPrefix(modelNameValue, "models/")
			if strings.TrimSpace(modelName) == "" {
				return nil, errors.New("invalid Gemini model name")
			}
			allModels = append(allModels, modelName)
		}

		nextPageToken = modelsResponse.NextPageToken
		if nextPageToken == "" {
			return allModels, nil
		}
		if _, repeated := seenPageTokens[nextPageToken]; repeated {
			return nil, errors.New("repeated Gemini model page token")
		}
		seenPageTokens[nextPageToken] = struct{}{}
	}

	return nil, errors.New("Gemini model pagination limit exceeded")
}
