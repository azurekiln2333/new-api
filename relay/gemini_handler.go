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

	"github.com/gin-gonic/gin"
)

func GeminiHelper(c *gin.Context, info *relaycommon.RelayInfo) (newAPIError *types.NewAPIError) {
	info.InitChannelMeta(c)
	target, apiErr := resolveTextUpstreamEndpoint(c, info)
	if apiErr != nil {
		return apiErr
	}

	geminiReq, ok := info.Request.(*dto.GeminiChatRequest)
	if !ok {
		return types.NewErrorWithStatusCode(fmt.Errorf("invalid request type, expected *dto.GeminiChatRequest, got %T", info.Request), types.ErrorCodeInvalidRequest, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
	}

	passThrough := passthroughTextRequest(info, target)
	requestCopy := *geminiReq
	request := &requestCopy
	var err error
	if !passThrough {
		request, err = common.DeepCopy(geminiReq)
		if err != nil {
			return types.NewError(fmt.Errorf("failed to copy request to GeminiChatRequest: %w", err), types.ErrorCodeInvalidRequest, types.ErrOptionWithSkipRetry())
		}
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

	adaptor := GetAdaptor(info.ApiType)
	if adaptor == nil {
		return types.NewError(fmt.Errorf("invalid api type: %d", info.ApiType), types.ErrorCodeInvalidApiType, types.ErrOptionWithSkipRetry())
	}

	adaptor.Init(info)

	if passThrough && request.SystemInstructions != nil {
		// The prompt hook edits Parts; history and tool payloads stay shared.
		system := *request.SystemInstructions
		system.Parts = append([]dto.GeminiPart(nil), system.Parts...)
		request.SystemInstructions = &system
	}
	applyGeminiSystemPrompt(c, info, request)
	if target == types.RelayFormatOpenAIResponses {
		usage, apiErr := textRequestViaResponses(c, info, adaptor, request)
		if apiErr != nil {
			return apiErr
		}
		service.PostTextConsumeQuota(c, info, usage, nil)
		return nil
	}

	var requestBody io.Reader
	if passThrough {
		storage, owned, apiErr := requestplugin.PreparePassthroughBody(c, info)
		if apiErr != nil {
			return apiErr
		}
		if owned != nil {
			defer owned.Close()
		}
		requestBody = common.NewReplayableBodyReader(storage)
	} else {
		// 使用 ConvertGeminiRequest 转换请求格式
		convertedRequest, err := adaptor.ConvertGeminiRequest(c, info, request)
		if err != nil {
			return newConvertRequestFailedError(c, info, err)
		}
		body, closer, apiErr := prepareConvertedTextBody(c, info, convertedRequest, false, nil)
		if apiErr != nil {
			return apiErr
		}
		defer closer.Close()
		requestBody = body
	}

	resp, err := adaptor.DoRequest(c, info, requestBody)
	if err != nil {
		logger.LogError(c, common.LogText("Do gemini request failed: %s", err.Error()))
		return types.NewOpenAIError(err, types.ErrorCodeDoRequestFailed, http.StatusInternalServerError)
	}

	statusCodeMappingStr := c.GetString("status_code_mapping")

	var httpResp *http.Response
	if resp != nil {
		httpResp = resp.(*http.Response)
		info.IsStream = info.IsStream || strings.HasPrefix(httpResp.Header.Get("Content-Type"), "text/event-stream")
		if httpResp.StatusCode != http.StatusOK {
			newAPIError = service.RelayErrorHandler(c.Request.Context(), httpResp, false)
			// reset status code 重置状态码
			service.ResetStatusCode(newAPIError, statusCodeMappingStr)
			return newAPIError
		}
	}

	usage, openaiErr := adaptor.DoResponse(c, resp.(*http.Response), info)
	if openaiErr != nil {
		service.ResetStatusCode(openaiErr, statusCodeMappingStr)
		return openaiErr
	}

	service.PostTextConsumeQuota(c, info, usage.(*dto.Usage), nil)
	return nil
}

func applyGeminiSystemPrompt(c *gin.Context, info *relaycommon.RelayInfo, request *dto.GeminiChatRequest) {
	prompt := info.ChannelSetting.SystemPrompt
	if prompt != "" {
		prefix := dto.GeminiPart{Text: prompt}
		switch {
		case request.SystemInstructions == nil:
			request.SystemInstructions = &dto.GeminiChatContent{Parts: []dto.GeminiPart{prefix}}
		case len(request.SystemInstructions.Parts) == 0:
			request.SystemInstructions.Parts = []dto.GeminiPart{prefix}
		case info.ChannelSetting.SystemPromptOverride:
			common.SetContextKey(c, constant.ContextKeySystemPromptOverride, true)
			for i, part := range request.SystemInstructions.Parts {
				if part.Text != "" {
					request.SystemInstructions.Parts[i].Text = prompt + "\n" + part.Text
					return
				}
			}
			request.SystemInstructions.Parts = append([]dto.GeminiPart{prefix}, request.SystemInstructions.Parts...)
		}
	}
	if request.SystemInstructions != nil {
		for _, part := range request.SystemInstructions.Parts {
			if part.Text != "" {
				return
			}
		}
		request.SystemInstructions = nil
	}
}

func GeminiEmbeddingHandler(c *gin.Context, info *relaycommon.RelayInfo) (newAPIError *types.NewAPIError) {
	isBatch := strings.HasSuffix(c.Request.URL.Path, "batchEmbedContents")
	info.IsGeminiBatchEmbedding = isBatch

	// Model mapping is attempt-local. Copy the objects whose Model changes,
	// keeping the validated content and its parts shared across retries.
	var req dto.Request
	if batch, ok := info.Request.(*dto.GeminiBatchEmbeddingRequest); isBatch && ok && batch != nil {
		copyBatch := *batch
		if batch.Requests != nil {
			copyBatch.Requests = make([]*dto.GeminiEmbeddingRequest, len(batch.Requests))
			for i, item := range batch.Requests {
				if item == nil {
					return types.NewError(fmt.Errorf("empty embedding request"), types.ErrorCodeInvalidRequest, types.ErrOptionWithSkipRetry())
				}
				copyItem := *item
				copyBatch.Requests[i] = &copyItem
			}
		}
		req = &copyBatch
	} else if single, ok := info.Request.(*dto.GeminiEmbeddingRequest); !isBatch && ok && single != nil {
		copySingle := *single
		req = &copySingle
	} else {
		// Legacy embedding routes can reach this handler without a typed request.
		req = &dto.GeminiEmbeddingRequest{}
		if isBatch {
			req = &dto.GeminiBatchEmbeddingRequest{}
		}
		if err := common.UnmarshalBodyReusable(c, req); err != nil {
			return types.NewError(err, types.ErrorCodeInvalidRequest, types.ErrOptionWithSkipRetry())
		}
	}

	// InitChannelMeta and reasoning controls also update info.Request. Keep
	// these writes and the runtime overrides from this attempt out of retries.
	original := info.Request
	headers, useHeaders := info.RuntimeHeadersOverride, info.UseRuntimeHeadersOverride
	defer func() {
		info.Request = original
		info.RuntimeHeadersOverride, info.UseRuntimeHeadersOverride = headers, useHeaders
	}()
	info.Request = req
	info.InitChannelMeta(c)
	err := helper.ModelMappedHelper(c, info, req)
	if err != nil {
		return types.NewError(err, types.ErrorCodeChannelModelMappedError, types.ErrOptionWithSkipRetry())
	}
	if err := helper.ApplyReasoningModelSuffix(c, info, req); err != nil {
		return newConvertRequestFailedError(c, info, err)
	}

	req.SetModelName("models/" + info.UpstreamModelName)

	adaptor := GetAdaptor(info.ApiType)
	if adaptor == nil {
		return types.NewError(fmt.Errorf("invalid api type: %d", info.ApiType), types.ErrorCodeInvalidApiType, types.ErrOptionWithSkipRetry())
	}
	adaptor.Init(info)

	var requestBody io.Reader
	jsonData, err := common.Marshal(req)
	if err != nil {
		return types.NewError(err, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
	}

	if jsonData, newAPIError = requestplugin.Outbound(c, info, jsonData); newAPIError != nil {
		return newAPIError
	}
	// apply param override
	if len(info.ParamOverride) > 0 {
		jsonData, err = relaycommon.ApplyParamOverrideWithRelayInfo(jsonData, info)
		if err != nil {
			return newAPIErrorFromParamOverride(err)
		}
	}
	if newAPIError = requestplugin.Egress(c, info, jsonData); newAPIError != nil {
		return newAPIError
	}
	logger.LogDebug(c, "Gemini embedding request body: %s", jsonData)
	body, closer, err := relaycommon.NewOutboundJSONBody(jsonData)
	if err != nil {
		return types.NewError(err, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
	}
	defer closer.Close()
	jsonData = nil
	requestBody = body

	resp, err := adaptor.DoRequest(c, info, requestBody)
	if err != nil {
		logger.LogError(c, common.LogText("Do gemini request failed: %s", err.Error()))
		return types.NewOpenAIError(err, types.ErrorCodeDoRequestFailed, http.StatusInternalServerError)
	}

	statusCodeMappingStr := c.GetString("status_code_mapping")
	var httpResp *http.Response
	if resp != nil {
		httpResp = resp.(*http.Response)
		if httpResp.StatusCode != http.StatusOK {
			newAPIError = service.RelayErrorHandler(c.Request.Context(), httpResp, false)
			service.ResetStatusCode(newAPIError, statusCodeMappingStr)
			return newAPIError
		}
	}

	usage, openaiErr := adaptor.DoResponse(c, resp.(*http.Response), info)
	if openaiErr != nil {
		service.ResetStatusCode(openaiErr, statusCodeMappingStr)
		return openaiErr
	}

	service.PostTextConsumeQuota(c, info, usage.(*dto.Usage), nil)
	return nil
}
