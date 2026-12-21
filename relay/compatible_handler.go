package relay

import (
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/logger"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relay/requestplugin"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/samber/lo"

	"github.com/gin-gonic/gin"
)

func TextHelper(c *gin.Context, info *relaycommon.RelayInfo) (newAPIError *types.NewAPIError) {
	info.InitChannelMeta(c)

	textReq, ok := info.Request.(*dto.GeneralOpenAIRequest)
	if !ok {
		return types.NewErrorWithStatusCode(fmt.Errorf("invalid request type, expected dto.GeneralOpenAIRequest, got %T", info.Request), types.ErrorCodeInvalidRequest, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
	}

	targetEndpoint, endpointErr := resolveTextUpstreamEndpoint(c, info)
	if endpointErr != nil {
		return endpointErr
	}
	passThrough := passthroughTextRequest(info, targetEndpoint)
	requestCopy := *textReq
	request := &requestCopy
	var err error
	if !passThrough {
		request, err = common.DeepCopy(textReq)
		if err != nil {
			return types.NewError(fmt.Errorf("failed to copy request to GeneralOpenAIRequest: %w", err), types.ErrorCodeInvalidRequest, types.ErrOptionWithSkipRetry())
		}
	}

	if request.WebSearchOptions != nil {
		c.Set("chat_completion_web_search_context_size", request.WebSearchOptions.SearchContextSize)
	}

	if passThrough {
		err = mapPassthroughRequest(c, info, request)
	} else {
		err = helper.ModelMappedHelper(c, info, request)
	}
	if err != nil {
		return types.NewError(err, types.ErrorCodeChannelModelMappedError, types.ErrOptionWithSkipRetry())
	}
	if err := helper.ApplyReasoningModelSuffix(c, info, request); err != nil {
		return newConvertRequestFailedError(c, info, err)
	}

	if common.IsSiteReview(c) {
		switch info.ChannelType {
		case constant.ChannelTypeDeepSeek, constant.ChannelTypeVolcEngine, constant.ChannelTypeZhipu_v4:
			request.THINKING = []byte(`{"type":"disabled"}`)
		case constant.ChannelTypeAli, constant.ChannelTypeSiliconFlow:
			request.EnableThinking = []byte(`false`)
		case constant.ChannelTypeOllama:
			request.Think = []byte(`false`)
		case constant.ChannelTypeOpenRouter:
			request.Reasoning = []byte(`{"enabled":false}`)
		}
		switch info.ChannelType {
		case constant.ChannelTypeOpenAI, constant.ChannelTypeAzure, constant.ChannelTypeDeepSeek,
			constant.ChannelTypeAli, constant.ChannelTypeSiliconFlow, constant.ChannelTypeOpenRouter:
			request.ResponseFormat = &dto.ResponseFormat{Type: "json_object"}
		}
	}
	prepareChatStreamOptions(info, request)

	adaptor := GetAdaptor(info.ApiType)
	if adaptor == nil {
		return types.NewError(fmt.Errorf("invalid api type: %d", info.ApiType), types.ErrorCodeInvalidApiType, types.ErrOptionWithSkipRetry())
	}
	adaptor.Init(info)

	if targetEndpoint == types.RelayFormatOpenAIResponses {
		usage, newApiErr := textRequestViaResponses(c, info, adaptor, request)
		if newApiErr != nil {
			return newApiErr
		}

		var containAudioTokens = usage.CompletionTokenDetails.AudioTokens > 0 || usage.PromptTokensDetails.AudioTokens > 0
		var containsAudioRatios = ratio_setting.ContainsAudioRatio(info.OriginModelName) || ratio_setting.ContainsAudioCompletionRatio(info.OriginModelName)

		if containAudioTokens && containsAudioRatios {
			service.PostAudioConsumeQuota(c, info, usage, nil)
		} else {
			service.PostTextConsumeQuota(c, info, usage, nil)
		}
		return nil
	}

	var requestBody io.Reader

	if !common.IsSiteReview(c) && passThrough {
		storage, owned, apiErr := requestplugin.PreparePassthroughBody(c, info)
		if apiErr != nil {
			return apiErr
		}
		if owned != nil {
			defer owned.Close()
		}
		if info.IsPlayground && textReq.WebSearchOptions != nil {
			body, err := storage.Bytes()
			if err != nil {
				return types.NewError(err, types.ErrorCodeReadRequestBodyFailed, types.ErrOptionWithSkipRetry())
			}
			if newAPIError = validatePlaygroundWebSearch(c, info, body); newAPIError != nil {
				return newAPIError
			}
		}
		if common.DebugEnabled {
			if debugBytes, bErr := storage.Bytes(); bErr == nil {
				logger.LogDebug(c, "requestBody: %s", debugBytes)
			}
		}
		requestBody = common.NewReplayableBodyReader(storage)
	} else {
		if info.UpstreamTextEndpoint == types.RelayFormatClaude || info.UpstreamTextEndpoint == types.RelayFormatGemini {
			// For a Messages or Gemini upstream the configured
			// prompt must be applied to the chat request before the single
			// conversion; the converted request would skip the OpenAI hook.
			applySystemPromptIfNeeded(c, info, request)
		}
		convertedRequest, err := adaptor.ConvertOpenAIRequest(c, info, request)
		if err != nil {
			return newConvertRequestFailedError(c, info, err)
		}
		if req, ok := convertedRequest.(*dto.GeneralOpenAIRequest); ok {
			applySystemPromptIfNeeded(c, info, req)
		}
		body, closer, apiErr := prepareConvertedTextBody(c, info, convertedRequest, true, nil)
		if apiErr != nil {
			return apiErr
		}
		defer closer.Close()
		requestBody = body
	}

	var httpResp *http.Response
	resp, err := adaptor.DoRequest(c, info, requestBody)
	if err != nil {
		return types.NewOpenAIError(err, types.ErrorCodeDoRequestFailed, http.StatusInternalServerError)
	}

	statusCodeMappingStr := c.GetString("status_code_mapping")

	if resp != nil {
		httpResp = resp.(*http.Response)
		contentType := httpResp.Header.Get("Content-Type")
		// Some compatible servers ignore stream=true. Consume their single
		// JSON response on this attempt, without sending another request.
		if httpResp.StatusCode == http.StatusOK && common.IsSiteReview(c) && strings.HasPrefix(contentType, "application/json") && info.GetFinalRequestRelayFormat() == types.RelayFormatOpenAI {
			info.IsStream = false
		} else {
			info.IsStream = info.IsStream || strings.HasPrefix(contentType, "text/event-stream")
		}
		if httpResp.StatusCode != http.StatusOK {
			// Keep the upstream Retry-After with the attempt so the relay loop can
			// hold the channel busy for exactly that long.
			helper.StoreUpstreamRetryAfter(c, httpResp.Header.Get("Retry-After"))
			newApiErr := service.RelayErrorHandler(c.Request.Context(), httpResp, false)
			// reset status code 重置状态码
			service.ResetStatusCode(newApiErr, statusCodeMappingStr)
			return newApiErr
		}
	}

	usage, newApiErr := adaptor.DoResponse(c, httpResp, info)
	if newApiErr != nil {
		// reset status code 重置状态码
		service.ResetStatusCode(newApiErr, statusCodeMappingStr)
		return newApiErr
	}

	if call := common.SiteReviewFrom(c); call != nil && info.IsStream && info.StreamStatus != nil {
		outcome := info.StreamStatus.OutcomeSnapshot()
		terminalMissing := outcome.ExpectsTerminal && outcome.Response == relaycommon.ResponseOutcomeUnknown
		failed := outcome.Response != relaycommon.ResponseOutcomeUnknown && outcome.Response != relaycommon.ResponseOutcomeCompleted
		if outcome.HasErrors || !info.StreamStatus.IsNormalEnd() || terminalMissing || failed {
			call.SetFailure("invalid_verdict")
		}
	}

	var containAudioTokens = usage.(*dto.Usage).CompletionTokenDetails.AudioTokens > 0 || usage.(*dto.Usage).PromptTokensDetails.AudioTokens > 0
	var containsAudioRatios = ratio_setting.ContainsAudioRatio(info.OriginModelName) || ratio_setting.ContainsAudioCompletionRatio(info.OriginModelName)

	if containAudioTokens && containsAudioRatios {
		service.PostAudioConsumeQuota(c, info, usage.(*dto.Usage), nil)
	} else {
		service.PostTextConsumeQuota(c, info, usage.(*dto.Usage), nil)
	}
	return nil
}

func prepareChatStreamOptions(info *relaycommon.RelayInfo, request *dto.GeneralOpenAIRequest) {
	info.ShouldIncludeUsage = request.StreamOptions == nil || request.StreamOptions.IncludeUsage
	if !info.SupportStreamOptions || !lo.FromPtrOr(request.Stream, false) {
		request.StreamOptions = nil
	} else if constant.ForceStreamOption {
		request.StreamOptions = &dto.StreamOptions{IncludeUsage: true}
	}
}
