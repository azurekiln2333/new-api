package geminichat

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/relaykit/dto"
	kitutil "github.com/QuantumNous/new-api/relaykit/relayconvert/kitutil"
	"github.com/QuantumNous/new-api/relaykit/types"
)

func UsageFromGeminiMetadata(metadata *dto.GeminiUsageMetadata, fallbackPromptTokens int) *dto.Usage {
	if metadata == nil {
		if fallbackPromptTokens <= 0 {
			return nil
		}
		usage := &dto.Usage{PromptTokens: fallbackPromptTokens}
		usage.PromptTokensDetails.TextTokens = fallbackPromptTokens
		return usage
	}

	promptTokens := metadata.PromptTokenCount + metadata.ToolUsePromptTokenCount
	if promptTokens <= 0 && fallbackPromptTokens > 0 {
		promptTokens = fallbackPromptTokens
	}

	usage := &dto.Usage{
		PromptTokens:     promptTokens,
		CompletionTokens: metadata.CandidatesTokenCount + metadata.ThoughtsTokenCount,
		TotalTokens:      metadata.TotalTokenCount,
		BillingUsage:     dto.CloneBillingUsage(metadata.BillingUsage),
	}
	if usage.BillingUsage == nil {
		usage.BillingUsage = dto.NewGeminiChatBillingUsage(metadata)
	}
	usage.CompletionTokenDetails.ReasoningTokens = metadata.ThoughtsTokenCount
	usage.PromptTokensDetails.CachedTokens = metadata.CachedContentTokenCount

	for _, detail := range metadata.PromptTokensDetails {
		if detail.Modality == "AUDIO" {
			usage.PromptTokensDetails.AudioTokens += detail.TokenCount
		} else if detail.Modality == "IMAGE" {
			usage.PromptTokensDetails.ImageTokens += detail.TokenCount
		} else if detail.Modality == "TEXT" {
			usage.PromptTokensDetails.TextTokens += detail.TokenCount
		}
	}
	for _, detail := range metadata.ToolUsePromptTokensDetails {
		if detail.Modality == "AUDIO" {
			usage.PromptTokensDetails.AudioTokens += detail.TokenCount
		} else if detail.Modality == "IMAGE" {
			usage.PromptTokensDetails.ImageTokens += detail.TokenCount
		} else if detail.Modality == "TEXT" {
			usage.PromptTokensDetails.TextTokens += detail.TokenCount
		}
	}
	for _, detail := range metadata.CandidatesTokensDetails {
		switch detail.Modality {
		case "IMAGE":
			usage.CompletionTokenDetails.ImageTokens += detail.TokenCount
		case "AUDIO":
			usage.CompletionTokenDetails.AudioTokens += detail.TokenCount
		case "TEXT":
			usage.CompletionTokenDetails.TextTokens += detail.TokenCount
		}
	}

	if usage.TotalTokens > 0 && usage.CompletionTokens <= 0 {
		usage.CompletionTokens = usage.TotalTokens - usage.PromptTokens
	}

	if usage.PromptTokens > 0 && usage.PromptTokensDetails.TextTokens == 0 && usage.PromptTokensDetails.AudioTokens == 0 {
		usage.PromptTokensDetails.TextTokens = usage.PromptTokens
	}

	return usage
}

func ResponseGeminiChat2OpenAI(id string, created int64, response *dto.GeminiChatResponse) *dto.OpenAITextResponse {
	fullTextResponse := dto.OpenAITextResponse{
		Id:      id,
		Object:  "chat.completion",
		Created: created,
		Choices: make([]dto.OpenAITextResponseChoice, 0, len(response.Candidates)),
	}
	isToolCall := false
	for _, candidate := range response.Candidates {
		choice := dto.OpenAITextResponseChoice{
			Index: int(candidate.Index),
			Message: dto.Message{
				Role:    "assistant",
				Content: "",
			},
			FinishReason: types.FinishReasonStop,
		}
		textParts := make([]renderedGeminiPart, len(candidate.Content.Parts))
		if len(candidate.Content.Parts) > 0 {
			var content strings.Builder
			var inlineGrow int
			for _, part := range candidate.Content.Parts {
				if part.InlineData != nil {
					inlineGrow += len(part.InlineData.MimeType) + len(part.InlineData.Data) + 32
				}
			}
			if inlineGrow > 0 {
				content.Grow(inlineGrow)
			}
			appended := 0
			lastWasText := false
			writeSep := func(text bool) {
				if appended > 0 && !(text && lastWasText) {
					content.WriteByte('\n')
				}
				appended++
				lastWasText = text
			}
			var toolCalls []dto.ToolCallResponse
			for index, part := range candidate.Content.Parts {
				textParts[index].startByte = -1
				if part.InlineData != nil {
					if strings.HasPrefix(part.InlineData.MimeType, "image") {
						writeSep(false)
						content.WriteString("![image](data:")
						content.WriteString(part.InlineData.MimeType)
						content.WriteString(";base64,")
						content.WriteString(part.InlineData.Data)
						content.WriteByte(')')
					} else {
						writeSep(false)
						content.WriteString("[media](data:")
						content.WriteString(part.InlineData.MimeType)
						content.WriteString(";base64,")
						content.WriteString(part.InlineData.Data)
						content.WriteByte(')')
					}
				} else if part.FunctionCall != nil {
					choice.FinishReason = types.FinishReasonToolCalls
					if call := geminiResponseToolCall(&part); call != nil {
						toolCalls = append(toolCalls, *call)
					}
				} else if part.Thought {
					choice.Message.ReasoningContent = &part.Text
				} else {
					if part.ExecutableCode != nil {
						writeSep(false)
						content.WriteString("```")
						content.WriteString(part.ExecutableCode.Language)
						content.WriteByte('\n')
						content.WriteString(part.ExecutableCode.Code)
						content.WriteString("\n```")
					} else if part.CodeExecutionResult != nil {
						writeSep(false)
						content.WriteString("```output\n")
						content.WriteString(part.CodeExecutionResult.Output)
						content.WriteString("\n```")
					} else if part.Text != "" {
						writeSep(true)
						textParts[index] = renderedGeminiPart{text: part.Text, startByte: content.Len()}
						content.WriteString(part.Text)
					}
				}
			}
			if len(toolCalls) > 0 {
				choice.Message.SetToolCalls(toolCalls)
				isToolCall = true
			}
			choice.Message.SetStringContent(content.String())
		}
		if candidate.FinishReason != nil {
			switch *candidate.FinishReason {
			case "STOP":
				choice.FinishReason = types.FinishReasonStop
			case "MAX_TOKENS", "CONTINUATION":
				choice.FinishReason = types.FinishReasonLength
			case "SAFETY", "RECITATION", "BLOCKLIST", "PROHIBITED_CONTENT", "SPII", "OTHER":
				choice.FinishReason = types.FinishReasonContentFilter
			default:
				choice.FinishReason = types.FinishReasonContentFilter
			}
		}
		if isToolCall {
			choice.FinishReason = types.FinishReasonToolCalls
		}
		choice.Message.Annotations = groundingAnnotationsToChat(candidate.GroundingMetadata, textParts, choice.Message.StringContent())

		fullTextResponse.Choices = append(fullTextResponse.Choices, choice)
	}
	return &fullTextResponse
}

func StreamResponseGeminiChat2OpenAI(geminiResponse *dto.GeminiChatResponse) (*dto.ChatCompletionsStreamResponse, bool) {
	response, isStop, _ := streamResponseGeminiChat2OpenAI(geminiResponse)
	return response, isStop
}

// StreamResponseGeminiChat2OpenAIFrames splits a Gemini stream chunk into an
// optional content chunk and one dedicated terminal chunk per finished
// candidate, so a frame that carries text and a finish reason never emits both
// at once.
func StreamResponseGeminiChat2OpenAIFrames(geminiResponse *dto.GeminiChatResponse) ([]*dto.ChatCompletionsStreamResponse, bool) {
	return streamResponseGeminiChat2OpenAIFrames(geminiResponse, true)
}

func streamResponseGeminiChat2OpenAIFrames(geminiResponse *dto.GeminiChatResponse, splitTerminal bool) ([]*dto.ChatCompletionsStreamResponse, bool) {
	if geminiResponse == nil {
		return nil, false
	}
	response, isStop, _ := streamResponseGeminiChat2OpenAIWithMode(geminiResponse, splitTerminal)
	if response == nil {
		return nil, isStop
	}
	if !splitTerminal {
		return []*dto.ChatCompletionsStreamResponse{response}, isStop
	}
	terminal := make([]dto.ChatCompletionsStreamResponseChoice, 0, len(response.Choices))
	for index := range response.Choices {
		choice := response.Choices[index]
		if choice.FinishReason == nil || *choice.FinishReason == "" {
			continue
		}
		terminal = append(terminal, dto.ChatCompletionsStreamResponseChoice{
			Index:        choice.Index,
			Delta:        dto.ChatCompletionsStreamResponseChoiceDelta{},
			FinishReason: choice.FinishReason,
		})
		response.Choices[index].FinishReason = nil
	}
	if len(terminal) == 0 {
		return []*dto.ChatCompletionsStreamResponse{response}, isStop
	}
	hasContent := false
	for index := range response.Choices {
		choice := &response.Choices[index]
		if choice.Delta.GetContentString() != "" || choice.Delta.GetReasoningContent() != "" || len(choice.Delta.ToolCalls) > 0 || len(choice.Delta.Annotations) > 0 {
			hasContent = true
			break
		}
	}
	frames := make([]*dto.ChatCompletionsStreamResponse, 0, 2)
	if hasContent {
		frames = append(frames, response)
	}
	frames = append(frames, &dto.ChatCompletionsStreamResponse{
		Id: response.Id, Object: response.Object, Created: response.Created, Model: response.Model,
		Choices: terminal, Usage: response.Usage,
	})
	return frames, true
}

func streamResponseGeminiChat2OpenAI(geminiResponse *dto.GeminiChatResponse) (*dto.ChatCompletionsStreamResponse, bool, [][]renderedGeminiPart) {
	return streamResponseGeminiChat2OpenAIWithMode(geminiResponse, false)
}

// includeStopFinishReason keeps STOP on the converted choice finish_reason for
// the stateless single-frame converter; splitTerminal callers get the stop
// reason on a dedicated terminal frame instead.
func streamResponseGeminiChat2OpenAIWithMode(geminiResponse *dto.GeminiChatResponse, includeStopFinishReason bool) (*dto.ChatCompletionsStreamResponse, bool, [][]renderedGeminiPart) {
	choices := make([]dto.ChatCompletionsStreamResponseChoice, 0, len(geminiResponse.Candidates))
	contentParts := make([][]renderedGeminiPart, 0, len(geminiResponse.Candidates))
	isStop := false
	inputReasons := make(map[int64]string, len(geminiResponse.Candidates))
	for candidateIndex := range geminiResponse.Candidates {
		if reason := geminiResponse.Candidates[candidateIndex].FinishReason; reason != nil && *reason != "" && *reason != "FINISH_REASON_UNSPECIFIED" {
			inputReasons[geminiResponse.Candidates[candidateIndex].Index] = *reason
		}
	}
	for _, candidate := range geminiResponse.Candidates {
		choice := dto.ChatCompletionsStreamResponseChoice{
			Index: int(candidate.Index),
			Delta: dto.ChatCompletionsStreamResponseChoiceDelta{},
		}
		var content strings.Builder
		var inlineGrow int
		for _, part := range candidate.Content.Parts {
			if part.InlineData != nil {
				inlineGrow += len(part.InlineData.MimeType) + len(part.InlineData.Data) + 32
			}
		}
		if inlineGrow > 0 {
			content.Grow(inlineGrow)
		}
		appended := 0
		lastWasText := false
		writeSep := func(text bool) {
			if appended > 0 && !(text && lastWasText) {
				content.WriteByte('\n')
			}
			appended++
			lastWasText = text
		}
		isThought := false
		reason, hasReason := inputReasons[candidate.Index]
		if hasReason {
			switch reason {
			case "STOP":
				if includeStopFinishReason {
					choice.FinishReason = &types.FinishReasonStop
				}
			case "MAX_TOKENS", "CONTINUATION":
				choice.FinishReason = &types.FinishReasonLength
			case "SAFETY", "RECITATION", "BLOCKLIST", "PROHIBITED_CONTENT", "SPII", "OTHER":
				choice.FinishReason = &types.FinishReasonContentFilter
			default:
				choice.FinishReason = &types.FinishReasonContentFilter
			}
		}
		textParts := make([]renderedGeminiPart, len(candidate.Content.Parts))
		for index, part := range candidate.Content.Parts {
			textParts[index].startByte = -1
			if part.InlineData != nil {
				if strings.HasPrefix(part.InlineData.MimeType, "image") {
					writeSep(false)
					content.WriteString("![image](data:")
					content.WriteString(part.InlineData.MimeType)
					content.WriteString(";base64,")
					content.WriteString(part.InlineData.Data)
					content.WriteByte(')')
				}
			} else if part.FunctionCall != nil {
				if call := geminiResponseToolCall(&part); call != nil {
					call.SetIndex(len(choice.Delta.ToolCalls))
					choice.Delta.ToolCalls = append(choice.Delta.ToolCalls, *call)
				}
			} else if part.Thought {
				isThought = true
				writeSep(false)
				content.WriteString(part.Text)
			} else {
				if part.ExecutableCode != nil {
					writeSep(false)
					content.WriteString("```")
					content.WriteString(part.ExecutableCode.Language)
					content.WriteByte('\n')
					content.WriteString(part.ExecutableCode.Code)
					content.WriteString("\n```\n")
				} else if part.CodeExecutionResult != nil {
					writeSep(false)
					content.WriteString("```output\n")
					content.WriteString(part.CodeExecutionResult.Output)
					content.WriteString("\n```\n")
				} else if part.Text != "" {
					writeSep(true)
					textParts[index] = renderedGeminiPart{text: part.Text, startByte: content.Len()}
					content.WriteString(part.Text)
				}
			}
		}
		var emittedParts []renderedGeminiPart
		if isThought {
			if content.Len() > 0 {
				choice.Delta.SetReasoningContent(content.String())
			}
		} else if content.Len() > 0 {
			choice.Delta.SetContentString(content.String())
			emittedParts = textParts
		}
		choice.Delta.Annotations = groundingAnnotationsToChat(candidate.GroundingMetadata, textParts, content.String())
		// Tool-call and stop reasons are per candidate and come only from an
		// explicit terminal finish reason: a function-call frame is not a
		// terminal on its own, and an explicit length or content-filter reason
		// is never rewritten. Callers that track tools upgrade a normal stop to
		// tool_calls for the candidates that called one.
		if reason == "STOP" {
			isStop = true
		}
		choices = append(choices, choice)
		contentParts = append(contentParts, emittedParts)
	}

	response := dto.ChatCompletionsStreamResponse{
		Object:  "chat.completion.chunk",
		Choices: choices,
	}
	// Only attach usage the chunk actually reported. Do not fall back to a
	// local prompt estimate — converters treat this as first-frame truth.
	if metadata := geminiResponse.GetUsageMetadata(); dto.HasGeminiUsageMetadataTokens(metadata) {
		response.Usage = UsageFromGeminiMetadata(metadata, 0)
	}
	return &response, isStop, contentParts
}

type GeminiToChatStreamState struct {
	id            string
	created       int64
	finishEmitted bool
	// closedBeforeFinalize records that a candidate reached its terminal chunk
	// before Finalize ran, so Finalize does not add a zero-candidate stop.
	closedBeforeFinalize bool
	// sawToolCallByCandidate records which candidates emitted a tool call, so
	// a tool result finish reason stays scoped to that candidate.
	sawToolCallByCandidate map[int64]bool
	// finishReasons records the finish reason each candidate ended with.
	finishReasons map[int64]string
	// seenCandidates are the candidate indexes the stream has sent so far.
	seenCandidates map[int64]bool
	// finishedCandidates are candidate indexes whose terminal reason was emitted.
	finishedCandidates map[int]bool
	latestUsage        *dto.Usage
	// Gemini generateContent streams complete function calls. Keep their
	// occurrence indexes monotonic because chunk-local indexes restart at zero.
	nextToolIndexByCandidate map[int64]int
	toolIndexByCandidateID   map[int64]map[string]int
	partialToolByCandidate   map[int64]*geminiPartialToolCall
	groundingByCandidate     map[int64]*geminiGroundingStreamCandidate
	sentGroundingAnnotations map[string]struct{}
}

type geminiPartialToolCall struct {
	id        string
	name      string
	arguments map[string]interface{}
}

type geminiPartialArgPathSegment struct {
	member  string
	index   int
	isIndex bool
}

const maxGeminiPartialArgArrayIndex = 4095

func NewGeminiToChatStreamState(id string, created int64) *GeminiToChatStreamState {
	id = strings.TrimSpace(id)
	if id == "" {
		id = fmt.Sprintf("chatcmpl-%s", kitutil.GetUUID())
	}
	if created == 0 {
		created = kitutil.GetTimestamp()
	}
	return &GeminiToChatStreamState{
		id:                       id,
		created:                  created,
		nextToolIndexByCandidate: make(map[int64]int),
		toolIndexByCandidateID:   make(map[int64]map[string]int),
		partialToolByCandidate:   make(map[int64]*geminiPartialToolCall),
		groundingByCandidate:     make(map[int64]*geminiGroundingStreamCandidate),
		sentGroundingAnnotations: make(map[string]struct{}),
	}
}

func (s *GeminiToChatStreamState) ConvertChunk(geminiResponse *dto.GeminiChatResponse, model string, usage *dto.Usage) ([]*dto.ChatCompletionsStreamResponse, error) {
	if s == nil || geminiResponse == nil {
		return nil, nil
	}
	if s.groundingByCandidate == nil {
		s.groundingByCandidate = make(map[int64]*geminiGroundingStreamCandidate)
	}
	if s.sentGroundingAnnotations == nil {
		s.sentGroundingAnnotations = make(map[string]struct{})
	}
	if s.nextToolIndexByCandidate == nil {
		s.nextToolIndexByCandidate = make(map[int64]int)
	}
	if s.toolIndexByCandidateID == nil {
		s.toolIndexByCandidateID = make(map[int64]map[string]int)
	}
	if s.partialToolByCandidate == nil {
		s.partialToolByCandidate = make(map[int64]*geminiPartialToolCall)
	}
	if s.finishReasons == nil {
		s.finishReasons = make(map[int64]string)
	}
	if s.finishedCandidates == nil {
		s.finishedCandidates = make(map[int]bool)
	}
	if s.seenCandidates == nil {
		s.seenCandidates = make(map[int64]bool)
	}
	if s.sawToolCallByCandidate == nil {
		s.sawToolCallByCandidate = make(map[int64]bool)
	}
	var err error
	geminiResponse, err = s.preparePartialFunctionCalls(geminiResponse)
	if err != nil {
		return nil, err
	}
	response, _, contentParts := streamResponseGeminiChat2OpenAI(geminiResponse)
	if response == nil {
		return nil, nil
	}
	response.Id = s.id
	response.Created = s.created
	response.Model = model
	response.Usage = usage

	hasPayload := false
	terminalFrame := false
	for index := range geminiResponse.Candidates {
		if index >= len(response.Choices) {
			break
		}
		candidate := &geminiResponse.Candidates[index]
		choice := &response.Choices[index]
		s.seenCandidates[candidate.Index] = true
		// FINISH_REASON_UNSPECIFIED is not terminal: Gemini may send it while
		// the same candidate keeps producing text in later frames.
		if reason := candidate.FinishReason; reason != nil && *reason != "" && *reason != "FINISH_REASON_UNSPECIFIED" {
			// Record the mapped reason once; every later frame of this
			// candidate is terminal and must not take content with it.
			if s.finishReasons[candidate.Index] == "" {
				s.finishReasons[candidate.Index] = geminiMappedFinishReason(*reason)
			}
			terminalFrame = true
		}
		// A finished candidate keeps no content delta and no finish reason on
		// the content frame; its terminal chunk is emitted separately below.
		choice.FinishReason = nil
		if s.finishedCandidates[int(candidate.Index)] {
			continue
		}
		if len(choice.Delta.ToolCalls) > 0 {
			s.sawToolCallByCandidate[candidate.Index] = true
		}
		for toolIndex := range choice.Delta.ToolCalls {
			callID := strings.TrimSpace(choice.Delta.ToolCalls[toolIndex].ID)
			indexesByID := s.toolIndexByCandidateID[candidate.Index]
			if indexesByID == nil {
				indexesByID = make(map[string]int)
				s.toolIndexByCandidateID[candidate.Index] = indexesByID
			}
			stableIndex, exists := indexesByID[callID]
			if callID == "" || !exists {
				stableIndex = s.nextToolIndexByCandidate[candidate.Index]
				s.nextToolIndexByCandidate[candidate.Index] = stableIndex + 1
				if callID != "" {
					indexesByID[callID] = stableIndex
				}
			}
			choice.Delta.ToolCalls[toolIndex].SetIndex(stableIndex)
		}
		grounding := s.groundingByCandidate[candidate.Index]
		if grounding == nil {
			grounding = newGeminiGroundingStreamCandidate()
			s.groundingByCandidate[candidate.Index] = grounding
		}
		grounding.appendContent(candidate.Content, contentParts[index], response.Choices[index].Delta.GetContentString())
		response.Choices[index].Delta.Annotations = grounding.groundingAnnotations(
			candidate.GroundingMetadata,
			candidate.Index,
			s.sentGroundingAnnotations,
		)
		if choice.Delta.GetContentString() != "" ||
			choice.Delta.GetReasoningContent() != "" ||
			len(choice.Delta.ToolCalls) > 0 ||
			len(choice.Delta.Annotations) > 0 {
			hasPayload = true
		}
	}
	if len(geminiResponse.Candidates) == 0 && usage != nil {
		hasPayload = true
	}

	if usage != nil {
		s.latestUsage = usage
	}

	pending := make([]*dto.ChatCompletionsStreamResponse, 0, 2)
	if hasPayload {
		kept := response.Choices[:0]
		for index := range response.Choices {
			choice := response.Choices[index]
			if s.finishedCandidates[choice.Index] {
				continue
			}
			if choice.Delta.GetContentString() == "" && choice.Delta.GetReasoningContent() == "" && len(choice.Delta.ToolCalls) == 0 && len(choice.Delta.Annotations) == 0 {
				continue
			}
			kept = append(kept, choice)
		}
		response.Choices = kept
		if len(response.Choices) > 0 || len(geminiResponse.Candidates) == 0 {
			pending = append(pending, response)
		}
	}
	// A non-STOP finish reason is terminal immediately: emit the per-candidate
	// terminal chunks now (STOP closes the stream on its own frame) unless a
	// candidate is still streaming.
	if terminalFrame && !s.candidateStillStreaming() {
		pending = append(pending, s.terminalChunks(model)...)
	}
	return pending, nil
}

func geminiMappedFinishReason(reason string) string {
	switch reason {
	case "FINISH_REASON_UNSPECIFIED", "STOP":
		return types.FinishReasonStop
	case "MAX_TOKENS", "CONTINUATION":
		return types.FinishReasonLength
	default:
		return types.FinishReasonContentFilter
	}
}

// candidateStillStreaming reports a candidate at least one more frame is
// expected for, i.e. not every finished candidate is terminal yet.
func (s *GeminiToChatStreamState) candidateStillStreaming() bool {
	for candidateIndex := range s.seenCandidates {
		if s.finishReasons[candidateIndex] == "" && !s.finishedCandidates[int(candidateIndex)] {
			return true
		}
	}
	return false
}

// allSeenCandidatesFinished reports whether every candidate the stream has
// seen so far reached a terminal reason. A candidate still producing output
// holds back the stream terminal so its later frames are not dropped.
func (s *GeminiToChatStreamState) allSeenCandidatesFinished() bool {
	if len(s.finishReasons) == 0 {
		return false
	}
	for candidateIndex := range s.seenCandidates {
		if s.finishReasons[candidateIndex] == "" {
			return false
		}
	}
	return true
}

// terminalChunks emits one terminal chunk per candidate whose finish reason
// is recorded and not yet emitted, each on its own choice index.
func (s *GeminiToChatStreamState) terminalChunks(model string) []*dto.ChatCompletionsStreamResponse {
	indexes := make([]int64, 0, len(s.finishReasons))
	for candidateIndex := range s.finishReasons {
		if !s.finishedCandidates[int(candidateIndex)] {
			indexes = append(indexes, candidateIndex)
		}
	}
	slices.Sort(indexes)
	chunks := make([]*dto.ChatCompletionsStreamResponse, 0, len(indexes))
	for _, candidateIndex := range indexes {
		reason := s.finishReasons[candidateIndex]
		if reason == "" {
			continue
		}
		// Only a normal stop becomes tool_calls for a candidate that called
		// a tool; an explicit length or content filter is kept as reported.
		if s.sawToolCallByCandidate[candidateIndex] && reason == types.FinishReasonStop {
			reason = types.FinishReasonToolCalls
		}
		s.finishedCandidates[int(candidateIndex)] = true
		chunks = append(chunks, terminalChoiceChunk(s.id, s.created, model, int(candidateIndex), reason, s.latestUsage))
	}
	if len(chunks) > 0 {
		s.finishEmitted = true
		s.closedBeforeFinalize = true
	}
	return chunks
}

// terminalChunkForCandidate emits the stop reason of one candidate on its own
// index. A candidate that called a tool ends with tool_calls.
func (s *GeminiToChatStreamState) terminalChunkForCandidate(model string, candidateIndex int64) *dto.ChatCompletionsStreamResponse {
	reason := types.FinishReasonStop
	if s.sawToolCallByCandidate[candidateIndex] {
		reason = types.FinishReasonToolCalls
	}
	s.finishedCandidates[int(candidateIndex)] = true
	s.finishEmitted = true
	s.closedBeforeFinalize = true
	return terminalChoiceChunk(s.id, s.created, model, int(candidateIndex), reason, s.latestUsage)
}

func terminalChoiceChunk(id string, created int64, model string, index int, finishReason string, usage *dto.Usage) *dto.ChatCompletionsStreamResponse {
	return &dto.ChatCompletionsStreamResponse{
		Id:      id,
		Object:  "chat.completion.chunk",
		Created: created,
		Model:   model,
		Choices: []dto.ChatCompletionsStreamResponseChoice{
			{
				Index:        index,
				Delta:        dto.ChatCompletionsStreamResponseChoiceDelta{},
				FinishReason: &finishReason,
			},
		},
		Usage: usage,
	}
}

func (s *GeminiToChatStreamState) Finalize(model string) ([]*dto.ChatCompletionsStreamResponse, error) {
	if s == nil {
		return nil, nil
	}
	// A state built by NewGeminiToChatStreamState, or a zero value finalized
	// before any chunk, has none of the per-chunk maps yet.
	if s.finishedCandidates == nil {
		s.finishedCandidates = make(map[int]bool)
	}
	// A call left pending on an error is not terminal: every later call keeps
	// reporting it, so a caller can never treat the stream as complete.
	if len(s.partialToolByCandidate) > 0 {
		candidateIndexes := make([]int64, 0, len(s.partialToolByCandidate))
		for candidateIndex := range s.partialToolByCandidate {
			candidateIndexes = append(candidateIndexes, candidateIndex)
		}
		slices.Sort(candidateIndexes)
		candidateIndex := candidateIndexes[0]
		partial := s.partialToolByCandidate[candidateIndex]
		return nil, fmt.Errorf("Gemini stream ended with an incomplete function call for candidate %d (id %q, name %q)", candidateIndex, partial.id, partial.name)
	}
	// Emit every recorded terminal reason that has not been sent yet, first,
	// on its own candidate index.
	pending := s.terminalChunks(model)
	// A candidate without a recorded reason was still open when the stream
	// ended. It gets a plain stop on its own index, so it does not borrow
	// another candidate's finish reason; a candidate whose reason was already
	// emitted gets nothing. Every candidate closed here or by terminalChunks
	// is finished, so a repeated Finalize returns nothing.
	open := make([]int64, 0, len(s.seenCandidates))
	for candidateIndex := range s.seenCandidates {
		if !s.finishedCandidates[int(candidateIndex)] && s.finishReasons[candidateIndex] == "" {
			open = append(open, candidateIndex)
		}
	}
	slices.Sort(open)
	for _, candidateIndex := range open {
		pending = append(pending, s.terminalChunkForCandidate(model, candidateIndex))
	}
	if len(pending) == 0 && !s.finishEmitted && !s.closedBeforeFinalize {
		// No candidate ever reported anything: the stream still ends with
		// one stop on candidate zero.
		pending = append(pending, s.terminalChunkForCandidate(model, 0))
	}
	if len(pending) == 0 {
		return nil, nil
	}
	s.finishEmitted = true
	return pending, nil
}

func (s *GeminiToChatStreamState) Usage() *dto.Usage {
	if s == nil {
		return nil
	}
	return s.latestUsage
}

func (s *GeminiToChatStreamState) preparePartialFunctionCalls(response *dto.GeminiChatResponse) (*dto.GeminiChatResponse, error) {
	prepared := *response
	prepared.Candidates = append([]dto.GeminiChatCandidate(nil), response.Candidates...)
	for candidateIndex := range prepared.Candidates {
		candidate := &prepared.Candidates[candidateIndex]
		parts := make([]dto.GeminiPart, 0, len(candidate.Content.Parts))
		for _, part := range candidate.Content.Parts {
			call := part.FunctionCall
			if call == nil || (s.partialToolByCandidate[candidate.Index] == nil && call.WillContinue == nil && len(call.PartialArgs) == 0) {
				parts = append(parts, part)
				continue
			}
			completed, ready, err := s.appendPartialFunctionCall(candidate.Index, call)
			if err != nil {
				return nil, fmt.Errorf("reconstruct Gemini streamed function arguments: %w", err)
			}
			if ready {
				part.FunctionCall = completed
				parts = append(parts, part)
			}
		}
		candidate.Content.Parts = parts
	}
	return &prepared, nil
}

func (s *GeminiToChatStreamState) appendPartialFunctionCall(candidateIndex int64, call *dto.FunctionCall) (*dto.FunctionCall, bool, error) {
	current := s.partialToolByCandidate[candidateIndex]
	if current == nil {
		current = &geminiPartialToolCall{arguments: make(map[string]interface{})}
		s.partialToolByCandidate[candidateIndex] = current
	}
	if id := strings.TrimSpace(call.ID); id != "" {
		if current.id != "" && current.id != id {
			return nil, false, fmt.Errorf("candidate %d function call changed id from %q to %q", candidateIndex, current.id, id)
		}
		current.id = id
	}
	if name := strings.TrimSpace(call.FunctionName); name != "" {
		if current.name != "" && current.name != name {
			return nil, false, fmt.Errorf("candidate %d function call changed name from %q to %q", candidateIndex, current.name, name)
		}
		current.name = name
	}
	for _, partial := range call.PartialArgs {
		path, err := parseGeminiPartialArgPath(partial.JSONPath)
		if err != nil {
			return nil, false, err
		}
		value, present := geminiPartialArgValue(partial)
		if !present {
			continue
		}
		updated, err := setGeminiPartialArgValue(current.arguments, path, value, partial.StringValue != nil)
		if err != nil {
			return nil, false, fmt.Errorf("set partial argument %q: %w", partial.JSONPath, err)
		}
		arguments, ok := updated.(map[string]interface{})
		if !ok {
			return nil, false, fmt.Errorf("partial argument path %q replaced the arguments object", partial.JSONPath)
		}
		current.arguments = arguments
	}
	if call.WillContinue != nil && *call.WillContinue {
		return nil, false, nil
	}
	if current.name == "" {
		return nil, false, fmt.Errorf("candidate %d completed a partial function call without a name", candidateIndex)
	}
	completed := &dto.FunctionCall{ID: current.id, FunctionName: current.name, Arguments: current.arguments}
	delete(s.partialToolByCandidate, candidateIndex)
	return completed, true, nil
}

func parseGeminiPartialArgPath(jsonPath string) ([]geminiPartialArgPathSegment, error) {
	path := strings.TrimSpace(jsonPath)
	if path == "" || path[0] != '$' {
		return nil, fmt.Errorf("unsupported Gemini partial argument path %q", jsonPath)
	}
	segments := make([]geminiPartialArgPathSegment, 0)
	for offset := 1; offset < len(path); {
		switch path[offset] {
		case '.':
			offset++
			start := offset
			for offset < len(path) && path[offset] != '.' && path[offset] != '[' {
				offset++
			}
			if start == offset {
				return nil, fmt.Errorf("empty member in Gemini partial argument path %q", jsonPath)
			}
			member := path[start:offset]
			if strings.ContainsAny(member, "]*?") {
				return nil, fmt.Errorf("unsupported member %q in Gemini partial argument path", member)
			}
			segments = append(segments, geminiPartialArgPathSegment{member: member})
		case '[':
			offset++
			if offset >= len(path) {
				return nil, fmt.Errorf("unterminated selector in Gemini partial argument path %q", jsonPath)
			}
			if path[offset] == '\'' || path[offset] == '"' {
				member, next, err := parseGeminiPartialArgMember(path, offset)
				if err != nil {
					return nil, fmt.Errorf("invalid Gemini partial argument path %q: %w", jsonPath, err)
				}
				offset = next
				if offset >= len(path) || path[offset] != ']' {
					return nil, fmt.Errorf("unterminated member selector in Gemini partial argument path %q", jsonPath)
				}
				offset++
				segments = append(segments, geminiPartialArgPathSegment{member: member})
				continue
			}
			start := offset
			for offset < len(path) && path[offset] >= '0' && path[offset] <= '9' {
				offset++
			}
			if start == offset || offset >= len(path) || path[offset] != ']' {
				return nil, fmt.Errorf("unsupported selector in Gemini partial argument path %q", jsonPath)
			}
			index, err := strconv.Atoi(path[start:offset])
			if err != nil {
				return nil, fmt.Errorf("invalid array index in Gemini partial argument path %q: %w", jsonPath, err)
			}
			if index > maxGeminiPartialArgArrayIndex {
				return nil, fmt.Errorf("array index %d exceeds Gemini partial argument materialization limit %d", index, maxGeminiPartialArgArrayIndex)
			}
			offset++
			segments = append(segments, geminiPartialArgPathSegment{index: index, isIndex: true})
		default:
			return nil, fmt.Errorf("unsupported selector at offset %d in Gemini partial argument path %q", offset, jsonPath)
		}
	}
	if len(segments) == 0 {
		return nil, fmt.Errorf("Gemini partial argument path %q targets the arguments root", jsonPath)
	}
	return segments, nil
}

func geminiPartialArgValue(partial dto.GeminiPartialArg) (any, bool) {
	switch {
	case partial.StringValue != nil:
		return *partial.StringValue, true
	case partial.NumberValue != nil:
		return *partial.NumberValue, true
	case partial.BoolValue != nil:
		return *partial.BoolValue, true
	case partial.NullValue != nil:
		return nil, true
	default:
		return nil, false
	}
}

func parseGeminiPartialArgMember(path string, offset int) (string, int, error) {
	quote := path[offset]
	start := offset
	offset++
	for offset < len(path) {
		if path[offset] == '\\' {
			offset += 2
			continue
		}
		if path[offset] == quote {
			raw := path[start : offset+1]
			if quote == '\'' {
				raw = `"` + strings.ReplaceAll(strings.ReplaceAll(raw[1:len(raw)-1], `"`, `\"`), `\'`, `'`) + `"`
			}
			var member string
			if err := kitutil.Unmarshal([]byte(raw), &member); err != nil {
				return "", 0, err
			}
			return member, offset + 1, nil
		}
		offset++
	}
	return "", 0, fmt.Errorf("unterminated quoted member")
}

func setGeminiPartialArgValue(current any, path []geminiPartialArgPathSegment, value any, appendString bool) (any, error) {
	if len(path) == 0 {
		if appendString {
			if existing, ok := current.(string); ok {
				return existing + value.(string), nil
			}
		}
		return value, nil
	}
	segment := path[0]
	if segment.isIndex {
		var array []interface{}
		switch typed := current.(type) {
		case nil:
			array = make([]interface{}, segment.index+1)
		case []interface{}:
			array = typed
			if len(array) <= segment.index {
				array = append(array, make([]interface{}, segment.index-len(array)+1)...)
			}
		default:
			return nil, fmt.Errorf("array index %d traverses %T", segment.index, current)
		}
		updated, err := setGeminiPartialArgValue(array[segment.index], path[1:], value, appendString)
		if err != nil {
			return nil, err
		}
		array[segment.index] = updated
		return array, nil
	}

	var object map[string]interface{}
	switch typed := current.(type) {
	case nil:
		object = make(map[string]interface{})
	case map[string]interface{}:
		object = typed
	default:
		return nil, fmt.Errorf("member %q traverses %T", segment.member, current)
	}
	updated, err := setGeminiPartialArgValue(object[segment.member], path[1:], value, appendString)
	if err != nil {
		return nil, err
	}
	object[segment.member] = updated
	return object, nil
}

func geminiResponseToolCall(item *dto.GeminiPart) *dto.ToolCallResponse {
	argsBytes, err := kitutil.Marshal(item.FunctionCall.Arguments)
	if err != nil {
		return nil
	}
	callID := strings.TrimSpace(item.FunctionCall.ID)
	if callID == "" {
		callID = fmt.Sprintf("call_%s", kitutil.GetUUID())
	}
	return &dto.ToolCallResponse{
		ID:   callID,
		Type: "function",
		Function: dto.FunctionResponse{
			Arguments: string(argsBytes),
			Name:      item.FunctionCall.FunctionName,
		},
	}
}
