package claude

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/logger"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

func ClaudeResponsesStreamHandler(c *gin.Context, resp *http.Response, info *relaycommon.RelayInfo) (_ *dto.Usage, responseErr *types.NewAPIError) {
	defer func() {
		if responseErr != nil && resp != nil {
			types.ErrOptionWithUpstreamStatusCode(resp.StatusCode)(responseErr)
		}
	}()
	responseID := helper.GetResponseID(c)
	created := common.GetTimestamp()
	state, err := relayconvert.NewResponseStreamState(types.RelayFormatClaude, types.RelayFormatOpenAIResponses, relayconvert.ResponseStreamOptions{
		ID:                 responseID,
		Model:              info.UpstreamModelName,
		Created:            created,
		EmitSequenceNumber: true,
	})
	if err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponse, http.StatusInternalServerError)
	}
	hostedBridge := relayconvert.NewClaudeHostedStreamBridge()

	claudeInfo := &ClaudeResponseInfo{
		ResponseId:   responseID,
		Created:      created,
		Model:        info.UpstreamModelName,
		ResponseText: strings.Builder{},
		Usage:        &dto.Usage{},
	}
	var streamErr *types.NewAPIError
	// streamFailed means a Responses-native terminal error was sent successfully.
	// In that case the scanner stops without a transport error and the partial
	// upstream usage remains billable.
	streamFailed := false

	sendResponsesEvent := func(eventType string, payload dto.ResponsesStreamResponse) bool {
		payload.Type = eventType
		data, err := common.Marshal(payload)
		if err != nil {
			streamErr = types.NewOpenAIError(err, types.ErrorCodeJsonMarshalFailed, http.StatusInternalServerError)
			return false
		}
		if err := helper.ResponseChunkData(c, dto.ResponsesStreamResponse{Type: eventType}, string(data)); err != nil {
			streamErr = types.NewOpenAIError(err, types.ErrorCodeBadResponse, http.StatusInternalServerError)
			return false
		}
		return true
	}
	sendResult := func(result relayconvert.ResponseResult) bool {
		event, ok := result.Value.(relayconvert.ChatToResponsesStreamEvent)
		if !ok {
			streamErr = types.NewOpenAIError(
				fmt.Errorf("expected OpenAI Responses stream event, got %T", result.Value),
				types.ErrorCodeBadResponse,
				http.StatusInternalServerError,
			)
			return false
		}
		return sendResponsesEvent(event.Type, event.Payload)
	}
	failResponsesStream := func(err error) bool {
		// A failure before any client-visible output is refunded by the relay:
		// the error event is written once from the shared error path (which also
		// releases the pre-consumed hold and the channel budget) instead of
		// being sent here and then settled as a successful zero-token request.
		if claudeInfo.ResponseText.Len() == 0 {
			if !c.Writer.Written() {
				return false
			}
			// The stream already started (response.created / in_progress were
			// delivered), so a retry would splice a second response into the
			// same stream: the error stays final and the shared error path
			// emits response.failed once.
			apiErr := types.NewError(err, types.ErrorCodeBadResponse)
			if resp != nil {
				types.ErrOptionWithUpstreamStatusCode(resp.StatusCode)(apiErr)
			}
			types.ErrOptionWithSkipRetry()(apiErr)
			info.StreamStatus.MarkFailed(string(apiErr.GetErrorCode()), string(apiErr.GetErrorType()), apiErr.StatusCode)
			common.SetContextKey(c, constant.ContextKeyResponseStreamStatus, info.StreamStatus)
			streamErr = apiErr
			return true
		}
		apiErr := types.NewError(err, types.ErrorCodeBadResponse)
		if resp != nil {
			types.ErrOptionWithUpstreamStatusCode(resp.StatusCode)(apiErr)
		}
		clientError := service.PrepareSafeClientError(c, apiErr).ToOpenAIError()
		failureResults, handled := state.FailResponsesStream(clientError.Type, clientError.Message, fmt.Sprint(clientError.Code))
		if !handled {
			return false
		}
		// Only a received HTTP response supplies the carrier, never the
		// synthetic status used for internal conversion and retry decisions.
		upstreamStatus, hasUpstreamStatus := apiErr.GetUpstreamStatusCode()
		for index, result := range failureResults {
			// Only the protocol terminal event reports the received upstream HTTP
			// status. relaykit's converter keeps its provider-neutral payload, and
			// a failure without a captured response adds no field.
			if index < len(failureResults)-1 || !hasUpstreamStatus {
				if !sendResult(result) {
					return true
				}
				continue
			}
			event, ok := result.Value.(relayconvert.ChatToResponsesStreamEvent)
			if !ok {
				streamErr = types.NewOpenAIError(
					fmt.Errorf("expected OpenAI Responses stream event, got %T", result.Value),
					types.ErrorCodeBadResponse,
					http.StatusInternalServerError,
				)
				return true
			}
			event.Payload.Type = event.Type
			data, marshalErr := common.Marshal(struct {
				dto.ResponsesStreamResponse
				UpstreamStatus int `json:"upstream_status"`
			}{ResponsesStreamResponse: event.Payload, UpstreamStatus: upstreamStatus})
			if marshalErr != nil {
				streamErr = types.NewOpenAIError(marshalErr, types.ErrorCodeJsonMarshalFailed, http.StatusInternalServerError)
				return true
			}
			if writeErr := helper.ResponseChunkData(c, dto.ResponsesStreamResponse{Type: event.Type}, string(data)); writeErr != nil {
				streamErr = types.NewOpenAIError(writeErr, types.ErrorCodeBadResponse, http.StatusInternalServerError)
				return true
			}
		}
		streamFailed = true
		info.StreamStatus.MarkFailed("server_error", "", 0)
		common.SetContextKey(c, constant.ContextKeyResponseStreamStatus, info.StreamStatus)
		return true
	}

	helper.StreamScannerHandler(c, resp, info, func(data string, sr *helper.StreamResult) {
		var claudeResponse dto.ClaudeResponse
		if err := common.UnmarshalJsonStr(data, &claudeResponse); err != nil {
			logger.LogError(c, common.LogText("failed to unmarshal Claude stream event: %s", err.Error()))
			if failResponsesStream(err) {
				// A nil streamErr here is intentional: the protocol-level failure
				// event was delivered, so only the scanner needs to stop.
				sr.Stop(streamErr)
				return
			}
			streamErr = types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
			sr.Stop(streamErr)
			return
		}
		if claudeError := claudeResponse.GetClaudeError(); claudeError != nil && claudeError.Type != "" {
			service.CaptureUpstreamError(c.Request.Context(), resp, common.StringToByteSlice(data))
			providerErr := types.WithClaudeError(*claudeError, http.StatusInternalServerError)
			if failResponsesStream(providerErr) {
				if streamErr != nil {
					sr.Stop(streamErr)
					return
				}
				// The client received the terminal event. Mark the upstream
				// failure but keep partial usage and a nil handler error.
				info.StreamStatus.MarkFailed(string(providerErr.GetErrorCode()), claudeError.Type, providerErr.StatusCode)
				sr.Stop(nil)
				return
			}
			streamErr = providerErr
			sr.Stop(streamErr)
			return
		}

		if claudeResponse.StopReason != "" {
			maybeMarkClaudeRefusal(c, info, claudeResponse.StopReason)
		}
		if claudeResponse.Delta != nil && claudeResponse.Delta.StopReason != nil {
			maybeMarkClaudeRefusal(c, info, *claudeResponse.Delta.StopReason)
		}
		if claudeResponse.Type == "message_stop" {
			info.StreamStatus.MarkCompleted()
		}
		if claudeResponse.Type == "message_start" && claudeResponse.Message != nil {
			info.ObserveResponseModel(claudeResponse.Message.Model)
			info.UpstreamModelName = claudeResponse.Message.Model
		}
		FormatClaudeResponseInfo(&claudeResponse, nil, claudeInfo)
		countClaudeStreamBillableTools(info, &claudeResponse)
		hostedEvents, consumed, err := hostedBridge.Convert(&claudeResponse, state)
		if err != nil {
			if failResponsesStream(err) {
				sr.Stop(streamErr)
				return
			}
			streamErr = types.NewOpenAIError(err, types.ErrorCodeBadResponse, http.StatusInternalServerError)
			sr.Stop(streamErr)
			return
		}
		for _, event := range hostedEvents {
			if !sendResponsesEvent(event.Type, event.Payload) {
				sr.Stop(streamErr)
				return
			}
		}
		if consumed {
			return
		}

		results, err := service.ConvertStreamResponseChunk(c, info, state, &claudeResponse)
		if err != nil {
			if failResponsesStream(err) {
				sr.Stop(streamErr)
				return
			}
			streamErr = types.NewOpenAIError(err, types.ErrorCodeBadResponse, http.StatusInternalServerError)
			sr.Stop(streamErr)
			return
		}
		for _, result := range results {
			if !sendResult(result) {
				sr.Stop(streamErr)
				return
			}
		}
	})
	if streamErr != nil {
		return nil, streamErr
	}
	if streamFailed {
		// The client received response.failed after output had been delivered:
		// that output is billed.
		completeClaudeStreamUsage(c, info, claudeInfo)
		return claudeInfo.Usage, nil
	}

	HandleStreamFinalResponse(c, info, claudeInfo)
	openAIUsage := buildOpenAIStyleUsageFromClaudeUsage(claudeInfo.Usage)
	state.SetUsage(&openAIUsage)
	finalResults, err := service.FinalizeStreamResponse(c, info, state)
	if err != nil {
		if failResponsesStream(err) {
			return claudeInfo.Usage, streamErr
		}
		return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponse, http.StatusInternalServerError)
	}
	for _, result := range finalResults {
		if !sendResult(result) {
			return nil, streamErr
		}
	}
	return claudeInfo.Usage, nil
}
