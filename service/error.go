package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	taskdto "github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"

	"github.com/gin-gonic/gin"
)

func MidjourneyErrorWrapper(code int, desc string) *taskdto.MidjourneyResponse {
	return &taskdto.MidjourneyResponse{
		Code:        code,
		Description: desc,
	}
}

func MidjourneyErrorWithStatusCodeWrapper(code int, desc string, statusCode int) *taskdto.MidjourneyResponseWithStatusCode {
	return &taskdto.MidjourneyResponseWithStatusCode{
		StatusCode: statusCode,
		Response:   *MidjourneyErrorWrapper(code, desc),
	}
}

//// OpenAIErrorWrapper wraps an error into an OpenAIErrorWithStatusCode
//func OpenAIErrorWrapper(err error, code string, statusCode int) *dto.OpenAIErrorWithStatusCode {
//	text := err.Error()
//	lowerText := strings.ToLower(text)
//	if !strings.HasPrefix(lowerText, "get file base64 from url") && !strings.HasPrefix(lowerText, "mime type is not supported") {
//		if strings.Contains(lowerText, "post") || strings.Contains(lowerText, "dial") || strings.Contains(lowerText, "http") {
//			common.SysLog(fmt.Sprintf("error: %s", text))
//			text = "请求上游地址失败"
//		}
//	}
//	openAIError := dto.OpenAIError{
//		Message: text,
//		Type:    "new_api_error",
//		Code:    code,
//	}
//	return &dto.OpenAIErrorWithStatusCode{
//		Error:      openAIError,
//		StatusCode: statusCode,
//	}
//}
//
//func OpenAIErrorWrapperLocal(err error, code string, statusCode int) *dto.OpenAIErrorWithStatusCode {
//	openaiErr := OpenAIErrorWrapper(err, code, statusCode)
//	openaiErr.LocalError = true
//	return openaiErr
//}

func ClaudeErrorWrapper(err error, code string, statusCode int) *dto.ClaudeErrorWithStatusCode {
	text := err.Error()
	lowerText := strings.ToLower(text)
	if !strings.HasPrefix(lowerText, "get file base64 from url") {
		if strings.Contains(lowerText, "post") || strings.Contains(lowerText, "dial") || strings.Contains(lowerText, "http") {
			common.SysLog(common.LogText("error: %s", text))
			text = "request to the upstream address failed"
		}
	}
	claudeError := types.ClaudeError{
		Message: text,
		Type:    "new_api_error",
	}
	return &dto.ClaudeErrorWithStatusCode{
		Error:      claudeError,
		StatusCode: statusCode,
	}
}

func ClaudeErrorWrapperLocal(err error, code string, statusCode int) *dto.ClaudeErrorWithStatusCode {
	claudeErr := ClaudeErrorWrapper(err, code, statusCode)
	claudeErr.LocalError = true
	return claudeErr
}

// PrepareSafeClientError localizes only the fixed upstream projection at a
// client sink. Retry, channel health and accounting retain the original error.
// Local errors keep their existing DTO and request-correlation behavior.
func PrepareSafeClientError(c *gin.Context, apiErr *types.NewAPIError) {
	if apiErr == nil || !apiErr.IsUpstreamResponse() {
		return
	}
	category := apiErr.SafeClientErrorCategory()
	key := i18n.MsgRelayUpstreamError
	switch category {
	case types.ClientErrorUpstreamRejected:
		key = i18n.MsgRelayUpstreamRejected
	case types.ClientErrorUpstreamQuotaRestriction:
		key = i18n.MsgRelayUpstreamQuotaRestriction
	case types.ClientErrorUpstreamRateLimit:
		key = i18n.MsgRelayUpstreamRateLimit
	case types.ClientErrorUpstreamUnavailable:
		key = i18n.MsgRelayUpstreamUnavailable
	}
	message := category.DefaultMessage()
	if err := i18n.Init(); err == nil {
		if translated := i18n.T(c, key); translated != "" && translated != key {
			message = translated
		}
	}
	if c != nil {
		message = common.MessageWithRequestId(message, c.GetString(common.RequestIdKey))
	}
	apiErr.SetSafeClientMessage(message)
}

// ParseUpstreamError reads the standard error member without projecting or
// discarding its provider metadata. Callers decide provenance at the response
// boundary, rather than marking every locally constructed OpenAI envelope.
func ParseUpstreamError(data []byte) *types.OpenAIError {
	var envelope struct {
		Error json.RawMessage `json:"error"`
	}
	if common.Unmarshal(data, &envelope) != nil || len(envelope.Error) == 0 || string(envelope.Error) == "null" {
		return nil
	}
	var provider types.OpenAIError
	if common.Unmarshal(envelope.Error, &provider) == nil {
		if provider.Type == "" && provider.Message == "" && provider.Code == nil {
			return nil
		}
		return &provider
	}
	var value any
	if common.Unmarshal(envelope.Error, &value) != nil {
		return nil
	}
	return dto.GetOpenAIError(value)
}

// SafeUpstreamErrorEvent projects only recognized protocol error frames. Call
// after reading accounting and attribution from the original bytes, and before
// client output or report capture. Successful and unrecognized frames are not
// rewritten; this is not a privacy guarantee for arbitrary passthrough data.
func SafeUpstreamErrorEvent(c *gin.Context, data []byte) []byte {
	var event struct {
		Type       json.RawMessage `json:"type"`
		Status     json.RawMessage `json:"status"`
		EventID    json.RawMessage `json:"event_id"`
		StreamID   json.RawMessage `json:"stream_id"`
		ResponseID json.RawMessage `json:"response_id"`
		Error      json.RawMessage `json:"error"`
		Code       any             `json:"code"`
		Message    json.RawMessage `json:"message"`
		Response   json.RawMessage `json:"response"`
	}
	if common.Unmarshal(data, &event) != nil {
		return data
	}
	var eventType string
	_ = common.Unmarshal(event.Type, &eventType)
	var response struct {
		ID            string          `json:"id"`
		Status        string          `json:"status"`
		Error         json.RawMessage `json:"error"`
		StatusDetails json.RawMessage `json:"status_details"`
	}
	_ = common.Unmarshal(event.Response, &response)
	hasError := ParseUpstreamError(data) != nil
	failed := hasError || eventType == "error" || eventType == "upstream_error" || eventType == "response.error" || eventType == "response.failed"
	switch eventType {
	case "response.completed", "response.done", "response.incomplete":
		failed = failed || response.Status == "failed" || ParseUpstreamError(event.Response) != nil
	}
	if !failed {
		return data
	}

	rawError := event.Error
	if len(response.Error) > 0 && string(response.Error) != "null" {
		rawError = response.Error
	} else if len(response.StatusDetails) > 0 {
		var details struct {
			Error json.RawMessage `json:"error"`
		}
		if common.Unmarshal(response.StatusDetails, &details) == nil {
			rawError = details.Error
		}
	}
	provider := types.OpenAIError{Code: event.Code}
	_ = common.Unmarshal(event.Message, &provider.Message)
	var errorEventID struct {
		EventID string `json:"event_id"`
	}
	if len(rawError) > 0 && string(rawError) != "null" {
		if common.Unmarshal(rawError, &provider) != nil {
			var value any
			if common.Unmarshal(rawError, &value) == nil {
				if parsed := dto.GetOpenAIError(value); parsed != nil {
					provider = *parsed
				}
			}
		}
		_ = common.Unmarshal(rawError, &errorEventID)
	}
	var status int
	_ = common.Unmarshal(event.Status, &status)
	if status < http.StatusBadRequest || status > 599 {
		status = http.StatusInternalServerError
	}
	failure := types.WithOpenAIError(provider, status, types.ErrOptionWithUpstreamResponse())
	PrepareSafeClientError(c, failure)
	projection := failure.ToOpenAIError()
	safeError := map[string]any{"type": projection.Type, "code": projection.Code, "message": projection.Message, "param": ""}
	if errorEventID.EventID != "" {
		safeError["event_id"] = errorEventID.EventID
	}
	payload := map[string]any{}
	switch eventType {
	case "error", "upstream_error", "response.error", "response.failed", "response.completed", "response.done", "response.incomplete":
		payload["type"] = eventType
	case "":
	default:
		payload["type"] = "error"
	}
	var originalStatus int
	if common.Unmarshal(event.Status, &originalStatus) == nil && originalStatus != 0 {
		payload["status"] = originalStatus
	}
	for key, raw := range map[string]json.RawMessage{"event_id": event.EventID, "stream_id": event.StreamID, "response_id": event.ResponseID} {
		var value string
		if common.Unmarshal(raw, &value) == nil && value != "" {
			payload[key] = value
		}
	}
	if len(event.Response) > 0 && string(event.Response) != "null" && eventType != "error" {
		safeResponse := map[string]any{"status": "failed"}
		if response.ID != "" {
			safeResponse["id"] = response.ID
		}
		if len(response.StatusDetails) > 0 && string(response.StatusDetails) != "null" {
			safeResponse["status_details"] = map[string]any{"type": "failed", "error": safeError}
		} else {
			safeResponse["error"] = safeError
		}
		payload["response"] = safeResponse
	} else {
		payload["error"] = safeError
	}
	body, err := common.Marshal(payload)
	if err != nil {
		// Never fall back to an already recognized unsafe error frame.
		return []byte(`{"type":"error","error":{"type":"upstream_error","code":"relay.upstream_error","message":"The upstream provider returned an error."}}`)
	}
	return body
}

func RelayErrorHandler(ctx context.Context, resp *http.Response, showBodyWhenFail bool) (newApiErr *types.NewAPIError) {
	newApiErr = types.InitOpenAIError(types.ErrorCodeBadResponseStatusCode, resp.StatusCode)
	// Every return here describes this actual upstream HTTP response, even
	// when its body could not be read or parsed. Constructors also serve local
	// errors elsewhere, so provenance must not be inferred in those helpers.
	defer func() { newApiErr.MarkUpstreamResponse() }()

	responseBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return
	}
	CloseResponseBodyGracefully(resp)
	var errResponse dto.GeneralErrorResponse
	responseBodyText := string(responseBody)
	responseBodyPreview := common.LocalLogPreview(responseBodyText)
	buildErrWithBody := func(message string) error {
		if message == "" {
			return fmt.Errorf("bad response status code %d, body: %s", resp.StatusCode, responseBodyText)
		}
		return fmt.Errorf("bad response status code %d, message: %s, body: %s", resp.StatusCode, message, responseBodyText)
	}

	err = common.Unmarshal(responseBody, &errResponse)
	if err != nil {
		if showBodyWhenFail {
			newApiErr.Err = buildErrWithBody("")
		} else {
			logger.LogError(ctx, common.LogText("bad response status code %d, body: %s", resp.StatusCode, responseBodyPreview))
			newApiErr.Err = fmt.Errorf("bad response status code %d", resp.StatusCode)
		}
		return
	}

	if common.GetJsonType(errResponse.Error) == "object" {
		// General format error (OpenAI, Anthropic, Gemini, etc.)
		oaiError := errResponse.TryToOpenAIError()
		if oaiError != nil {
			newApiErr = types.WithOpenAIError(*oaiError, resp.StatusCode)
			if showBodyWhenFail {
				newApiErr.Err = buildErrWithBody(newApiErr.Error())
			}
			return
		}
	}
	message := errResponse.ToMessage()
	if message == "" {
		// The body parsed as JSON but carried no usable error message; log the
		// raw body so the upstream failure remains diagnosable.
		logger.LogError(ctx, common.LogText("bad response status code %d with empty error message, body: %s", resp.StatusCode, responseBodyPreview))
	}
	newApiErr = types.NewOpenAIError(errors.New(message), types.ErrorCodeBadResponseStatusCode, resp.StatusCode)
	if showBodyWhenFail {
		newApiErr.Err = buildErrWithBody(newApiErr.Error())
	}
	return
}

func ResetStatusCode(newApiErr *types.NewAPIError, statusCodeMappingStr string) {
	if newApiErr == nil {
		return
	}
	if statusCodeMappingStr == "" || statusCodeMappingStr == "{}" {
		return
	}
	statusCodeMapping := make(map[string]any)
	err := common.Unmarshal([]byte(statusCodeMappingStr), &statusCodeMapping)
	if err != nil {
		return
	}
	if newApiErr.StatusCode == http.StatusOK {
		return
	}
	codeStr := strconv.Itoa(newApiErr.StatusCode)
	if value, ok := statusCodeMapping[codeStr]; ok {
		intCode, ok := parseStatusCodeMappingValue(value)
		if !ok {
			return
		}
		newApiErr.StatusCode = intCode
	}
}

func parseStatusCodeMappingValue(value any) (int, bool) {
	switch v := value.(type) {
	case string:
		if v == "" {
			return 0, false
		}
		statusCode, err := strconv.Atoi(v)
		if err != nil {
			return 0, false
		}
		return statusCode, true
	case float64:
		if v != math.Trunc(v) {
			return 0, false
		}
		return int(v), true
	case int:
		return v, true
	case json.Number:
		statusCode, err := strconv.Atoi(v.String())
		if err != nil {
			return 0, false
		}
		return statusCode, true
	default:
		return 0, false
	}
}

func TaskErrorWrapperLocal(err error, code string, statusCode int) *taskdto.TaskError {
	openaiErr := TaskErrorWrapper(err, code, statusCode)
	openaiErr.LocalError = true
	return openaiErr
}

// TaskErrorWrapper masks the upstream addresses of the task channel in network
// errors; see common.MaskSensitiveInfo.
func TaskErrorWrapper(err error, code string, statusCode int, upstreamURLs ...string) *taskdto.TaskError {
	text := err.Error()
	lowerText := strings.ToLower(text)
	if strings.Contains(lowerText, "post") || strings.Contains(lowerText, "dial") || strings.Contains(lowerText, "http") {
		common.SysLog(common.LogText("error: %s", text))
		//text = "请求上游地址失败"
		text = common.MaskSensitiveInfo(text, upstreamURLs...)
	}
	//避免暴露内部错误
	taskError := &taskdto.TaskError{
		Code:       code,
		Message:    text,
		StatusCode: statusCode,
		Error:      err,
	}

	return taskError
}

// TaskErrorFromAPIError 将 PreConsumeBilling 返回的 NewAPIError 转换为 TaskError。
func TaskErrorFromAPIError(apiErr *types.NewAPIError) *taskdto.TaskError {
	if apiErr == nil {
		return nil
	}
	return &taskdto.TaskError{
		Code:       string(apiErr.GetErrorCode()),
		Message:    apiErr.Err.Error(),
		StatusCode: apiErr.StatusCode,
		Error:      apiErr.Err,
	}
}
