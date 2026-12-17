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
	"github.com/QuantumNous/new-api/constant"
	taskdto "github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"

	"github.com/gin-gonic/gin"
)

// GatewayErrorResponse records the message actually written to the client.
// Status is absent for WebSocket frames, which have no per-turn HTTP response.
type GatewayErrorResponse struct {
	Message        string `json:"message"`
	Status         int    `json:"status,omitempty"`
	UpstreamStatus int    `json:"-"`
}

// GatewayErrorResponseFromPayload reads only the already projected wire body.
// Callers publish it after a complete write (and, for SSE, a successful flush).
func GatewayErrorResponseFromPayload(payload []byte, status int) *GatewayErrorResponse {
	var envelope struct {
		UpstreamStatus int                `json:"upstream_status"`
		Error          *types.OpenAIError `json:"error"`
		Response       *struct {
			Error         *types.OpenAIError `json:"error"`
			StatusDetails *struct {
				Error *types.OpenAIError `json:"error"`
			} `json:"status_details"`
		} `json:"response"`
	}
	if common.Unmarshal(payload, &envelope) != nil {
		return nil
	}
	wireError := envelope.Error
	if wireError == nil && envelope.Response != nil {
		wireError = envelope.Response.Error
		if wireError == nil && envelope.Response.StatusDetails != nil {
			wireError = envelope.Response.StatusDetails.Error
		}
	}
	if wireError == nil || wireError.Message == "" {
		return nil
	}
	if status < 100 || status > 599 {
		status = 0
	}
	upstreamStatus := envelope.UpstreamStatus
	if upstreamStatus < 100 || upstreamStatus > 599 {
		upstreamStatus = 0
	}
	return &GatewayErrorResponse{Message: wireError.Message, Status: status, UpstreamStatus: upstreamStatus}
}

func RecordGatewayErrorResponse(c *gin.Context, payload []byte, status int) {
	if c == nil {
		return
	}
	if response := GatewayErrorResponseFromPayload(payload, status); response != nil {
		common.SetContextKey(c, constant.ContextKeyGatewayErrorResponse, *response)
	}
}

// WriteGatewayErrorJSON retains the actual writer status when output has
// already started, instead of recording the requested status as delivered.
func WriteGatewayErrorJSON(c *gin.Context, status int, payload map[string]any) {
	body, err := common.Marshal(payload)
	if err != nil {
		return
	}
	c.Header("Content-Type", "application/json; charset=utf-8")
	c.Status(status)
	if n, err := c.Writer.Write(body); err == nil && n == len(body) {
		RecordGatewayErrorResponse(c, body, c.Writer.Status())
	}
}

// PrepareSafeClientError returns an outbound copy. Retry, health and accounting
// must keep using the original error, including its upstream envelope and cause.
func PrepareSafeClientError(c *gin.Context, apiErr *types.NewAPIError, requestIDs ...string) *types.NewAPIError {
	if apiErr == nil {
		return nil
	}
	requestID := ""
	if c != nil {
		requestID = c.GetString(common.RequestIdKey)
	}
	if requestID == "" && len(requestIDs) > 0 {
		requestID = requestIDs[0]
	}
	return prepareSafeClientError(c, apiErr, i18n.StatedLang(c), requestID)
}

// AddOutboundUpstreamStatus reports a received upstream HTTP status on a
// protocol envelope whose HTTP status was already committed. A local error
// without a captured upstream response adds no field.
func AddOutboundUpstreamStatus(payload map[string]any, apiErr *types.NewAPIError) {
	if apiErr == nil {
		return
	}
	if status, ok := apiErr.GetUpstreamStatusCode(); ok {
		payload["upstream_status"] = status
	}
}

// SanitizeUpstreamErrorEvent prepares only error members of a provider event.
// Call it after observing the original event for usage and protocol decisions.
func SanitizeUpstreamErrorEvent(c *gin.Context, payload []byte, status int) ([]byte, error) {
	upstreamHTTPStatus := status
	var event map[string]json.RawMessage
	if err := common.Unmarshal(payload, &event); err != nil {
		return nil, err
	}
	if event == nil {
		return payload, nil
	}
	var eventType string
	_ = common.Unmarshal(event["type"], &eventType)
	eventType = strings.ToLower(strings.TrimSpace(eventType))
	var eventStatus int
	if common.Unmarshal(event["status"], &eventStatus) == nil && eventStatus >= 400 && eventStatus <= 599 {
		status = eventStatus
	}
	var response map[string]json.RawMessage
	_ = common.Unmarshal(event["response"], &response)
	var statusDetails map[string]json.RawMessage
	_ = common.Unmarshal(response["status_details"], &statusDetails)
	var responseStatus string
	_ = common.Unmarshal(response["status"], &responseStatus)
	var clientError types.OpenAIError
	changed := false
	statusDetailsChanged := false
	for index, owner := range []map[string]json.RawMessage{event, response, statusDetails} {
		if owner == nil {
			continue
		}
		errorData := owner["error"]
		// response.failed describes the whole event, not a second root error.
		// Mark its root when it carries a non-null error or direct error details.
		rootFailureDetails := eventType == "response.failed" &&
			((len(errorData) != 0 && string(errorData) != "null") ||
				len(owner["message"]) != 0 || len(owner["code"]) != 0 || len(owner["param"]) != 0 || len(owner["metadata"]) != 0)
		markedError := index == 0 && (eventType == "error" || eventType == "upstream_error" || eventType == "response.error" || rootFailureDetails) ||
			index == 1 && statusDetails == nil && (responseStatus == "failed" || eventType == "response.failed") ||
			index == 2 && responseStatus == "failed"
		if len(errorData) == 0 || string(errorData) == "null" {
			if !markedError {
				continue
			}
			// Error events can put their code/message directly on the envelope.
			errorData, _ = common.Marshal(owner)
		}
		var errorField any
		if err := common.Unmarshal(errorData, &errorField); err != nil {
			return nil, err
		}
		// Successful frames may carry an inert empty error object. Explicit
		// error events and populated unknown objects still require projection.
		if object, ok := errorField.(map[string]any); !markedError && ok && len(object) == 0 {
			continue
		}
		upstreamError := dto.GetOpenAIError(errorField)
		if upstreamError == nil {
			upstreamError = &types.OpenAIError{}
		}
		clientError = PrepareSafeClientError(c, types.WithOpenAIError(*upstreamError, status)).ToOpenAIError()
		body, err := common.Marshal(clientError)
		if err != nil {
			return nil, err
		}
		owner["error"] = body
		if _, exists := owner["message"]; exists {
			owner["message"], _ = common.Marshal(clientError.Message)
		}
		if _, exists := owner["code"]; exists {
			owner["code"], _ = common.Marshal(clientError.Code)
		}
		delete(owner, "param")
		delete(owner, "metadata")
		if index == 2 {
			statusDetailsChanged = true
			owner["type"] = json.RawMessage(`"failed"`)
			delete(owner, "reason")
		}
		changed = true
	}
	if !changed {
		return payload, nil
	}
	// A provider's protocol status cannot establish a received HTTP status.
	// This gateway-owned field comes only from the caller's response carrier.
	delete(event, "upstream_status")
	if upstreamHTTPStatus >= 100 && upstreamHTTPStatus <= 599 {
		event["upstream_status"], _ = common.Marshal(upstreamHTTPStatus)
	}
	// Some providers repeat error prose outside their error object. Keep other
	// members raw so event IDs, sequence numbers and usage retain exact values.
	if _, exists := event["message"]; exists {
		event["message"], _ = common.Marshal(clientError.Message)
	}
	if _, exists := event["code"]; exists {
		event["code"], _ = common.Marshal(clientError.Code)
	}
	delete(event, "param")
	delete(event, "metadata")
	if response != nil {
		if responseStatus == "failed" {
			if _, exists := response["message"]; exists {
				response["message"], _ = common.Marshal(clientError.Message)
			}
			if _, exists := response["code"]; exists {
				response["code"], _ = common.Marshal(clientError.Code)
			}
			delete(response, "param")
			delete(response, "metadata")
		}
		if statusDetailsChanged {
			response["status_details"], _ = common.Marshal(statusDetails)
		} else if responseStatus == "failed" {
			delete(response, "status_details")
		}
		event["response"], _ = common.Marshal(response)
	}
	return common.Marshal(event)
}

// safeUpstreamErrorProjection marks an in-memory outbound copy. Provider codes
// and messages cannot establish that an error was already safely projected.
type safeUpstreamErrorProjection struct {
	message  string
	category model.UpstreamErrorCategory
}

func (e *safeUpstreamErrorProjection) Error() string { return e.message }

// MatchUpstreamErrorCustomRule matches a projected upstream error against the
// administrator-defined rules. The returned rule is nil when disabled, when
// the status or text does not match or when the error was not upstream-shaped.
func MatchUpstreamErrorCustomRule(status int, code, errorType, message string, channelID int) *model.UpstreamErrorCustomRule {
	return model.CurrentRequestPolicy().MatchUpstreamErrorCustomRules(status, code, errorType, message, channelID)
}

func prepareSafeClientError(c *gin.Context, apiErr *types.NewAPIError, language, requestID string) *types.NewAPIError {
	if apiErr == nil {
		return nil
	}
	projected := *apiErr
	message := apiErr.Error()
	upstreamStatus, receivedResponse := apiErr.GetUpstreamStatusCode()
	var category model.UpstreamErrorCategory
	var customRule *model.UpstreamErrorCustomRule
	// Provider envelopes are untrusted even when their code names a local
	// channel, capacity or transport error. A received response also takes
	// this path when a gateway transport wrapper carries its actual status;
	// retry and health continue to use the original error and source policy.
	if receivedResponse || apiErr.GetErrorType() != types.ErrorTypeNewAPIError || RelayErrorSource(apiErr) == "upstream" {
		category = model.UpstreamErrorGeneric
		safeProjection, alreadyProjected := apiErr.Err.(*safeUpstreamErrorProjection)
		if alreadyProjected {
			category = safeProjection.category
			message = safeProjection.message
		} else {
			classificationStatus := apiErr.StatusCode
			if receivedResponse {
				classificationStatus = upstreamStatus
			}
			code, errorType, errorMessage, hasEnvelope := upstreamErrorEnvelope(apiErr)
			if !hasEnvelope {
				code, errorType, errorMessage = string(apiErr.GetErrorCode()), string(apiErr.GetErrorType()), apiErr.Error()
			}
			channelID := 0
			if c != nil {
				channelID = common.GetContextKeyInt(c, constant.ContextKeyChannelId)
			}
			customRule = MatchUpstreamErrorCustomRule(classificationStatus, code, errorType, errorMessage, channelID)
			rejection := ClassifyUpstreamError(code, errorType, errorMessage)
			if classificationStatus == http.StatusPaymentRequired {
				rejection = UpstreamRejectionQuota
			} else if rejection == UpstreamRejectionNone && classificationStatus == http.StatusTooManyRequests {
				rejection = UpstreamRejectionRateLimit
			}
			switch {
			case IsUpstreamFirstByteTimeout(apiErr) || apiErr.GetErrorCode() == types.ErrorCodeUpstreamFirstByteTimeout:
				category = model.UpstreamErrorFirstByteTimeout
			case rejection == UpstreamRejectionQuota:
				category = model.UpstreamErrorQuotaExhausted
			case rejection == UpstreamRejectionRateLimit:
				category = model.UpstreamErrorRateLimit
			case rejection == UpstreamRejectionConcurrency:
				category = model.UpstreamErrorConcurrency
			case receivedResponse && classificationStatus >= http.StatusOK && classificationStatus < http.StatusBadRequest:
				// A successful upstream response can still report a terminal
				// failure inside its protocol envelope. Keep that received status
				// available for diagnostics, but classify the failure as an
				// upstream outage and retain the gateway's failure status.
				category = model.UpstreamErrorUnavailable
			case classificationStatus >= http.StatusInternalServerError:
				category = model.UpstreamErrorUnavailable
			case classificationStatus >= http.StatusBadRequest && classificationStatus < http.StatusInternalServerError:
				category = model.UpstreamErrorRejected
			}
			message = model.CurrentRequestPolicy().UpstreamErrorMessage(category, language)
			if customRule != nil {
				message = customRule.ResponseMessage
			}
		}
		responseStatus := apiErr.StatusCode
		responseCode := string(category)
		if customRule != nil {
			if customRule.ResponseStatus != 0 {
				responseStatus = customRule.ResponseStatus
			}
			responseCode = customRule.ResponseCode
		}
		projected = *types.WithOpenAIError(types.OpenAIError{Message: message, Type: "upstream_error", Code: responseCode}, responseStatus)
		// Only the outbound copy takes the received status. Retry, health and
		// accounting keep reading the original error, including a mapping.
		if receivedResponse {
			projected.UpstreamStatusCode = &upstreamStatus
			if upstreamStatus >= http.StatusBadRequest && customRule == nil {
				projected.StatusCode = upstreamStatus
			}
		}
		if types.IsSkipRetryError(apiErr) || customRule != nil && customRule.SkipRetry {
			types.ErrOptionWithSkipRetry()(&projected)
		}
		if !types.IsRecordErrorLog(apiErr) {
			types.ErrOptionWithNoRecordErrorLog()(&projected)
		}
	}
	if requestID != "" {
		suffix := " (request id: " + requestID + ")"
		if !strings.HasSuffix(message, suffix) {
			message += suffix
		}
	}
	if category == "" {
		projected.SetMessage(message)
	} else {
		projected.Err = &safeUpstreamErrorProjection{message: message, category: category}
	}
	// The typed conversion methods read RelayError for provider-shaped errors.
	// Copy its value too, without modifying the original envelope or metadata.
	switch relayError := projected.RelayError.(type) {
	case types.OpenAIError:
		relayError.Message = message
		projected.RelayError = relayError
	case *types.OpenAIError:
		if relayError != nil {
			value := *relayError
			value.Message = message
			projected.RelayError = value
		}
	case types.ClaudeError:
		relayError.Message = message
		projected.RelayError = relayError
	case *types.ClaudeError:
		if relayError != nil {
			value := *relayError
			value.Message = message
			projected.RelayError = value
		}
	}
	return &projected
}

func MidjourneyErrorWrapper(code int, desc string) *taskdto.MidjourneyResponse {
	return &taskdto.MidjourneyResponse{
		Code:        code,
		Description: desc,
	}
}

// MidjourneyLocalValidationErrorWrapper accepts fixed host validation messages, not raw errors.
func MidjourneyLocalValidationErrorWrapper(code int, desc string) *taskdto.MidjourneyResponse {
	response := MidjourneyErrorWrapper(code, desc)
	response.LocalValidation = true
	return response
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

type upstreamErrorCaptureKey struct{}

// WithUpstreamErrorCapture observes a refusal before status mapping or client
// projection. The callback must only retain sanitized, bounded diagnostics.
func WithUpstreamErrorCapture(ctx context.Context, capture func(int, http.Header, []byte)) context.Context {
	return context.WithValue(ctx, upstreamErrorCaptureKey{}, capture)
}

// CaptureUpstreamError is called only after a handler identifies a refusal.
// A protocol error can arrive in a successful HTTP response or an SSE frame.
func CaptureUpstreamError(ctx context.Context, resp *http.Response, body []byte) {
	if ctx == nil || resp == nil || common.IsSiteReview(ctx) {
		return
	}
	if capture, ok := ctx.Value(upstreamErrorCaptureKey{}).(func(int, http.Header, []byte)); ok && capture != nil {
		capture(resp.StatusCode, resp.Header, body)
	}
}

func RelayErrorHandler(ctx context.Context, resp *http.Response, showBodyWhenFail bool) (newApiErr *types.NewAPIError) {
	if common.IsSiteReview(ctx) {
		if resp.Body != nil {
			_ = resp.Body.Close()
		}
		return types.NewErrorWithStatusCode(errors.New("site model review upstream request failed"), types.ErrorCodeBadResponseStatusCode, resp.StatusCode,
			types.ErrOptionWithSkipRetry(), types.ErrOptionWithUpstreamStatusCode(resp.StatusCode))
	}
	newApiErr = types.InitOpenAIError(types.ErrorCodeBadResponseStatusCode, resp.StatusCode)
	defer func() {
		if newApiErr != nil {
			types.ErrOptionWithUpstreamStatusCode(resp.StatusCode)(newApiErr)
		}
	}()

	responseBody, err := io.ReadAll(resp.Body)
	CloseResponseBodyGracefully(resp)
	// A reset can leave a useful diagnostic prefix even when decoding must stop.
	CaptureUpstreamError(ctx, resp, responseBody)
	if err != nil {
		return
	}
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

type taskLocalResponseError struct {
	cause error
	owner *taskdto.TaskError
}

func (e *taskLocalResponseError) Error() string {
	return e.cause.Error()
}

func (e *taskLocalResponseError) Unwrap() error {
	return e.cause
}

// TaskErrorWrapperForLocalResponse preserves a trusted local message without
// changing the existing retry and channel-health meaning of LocalError.
func TaskErrorWrapperForLocalResponse(err error, code string, statusCode int, upstreamURLs ...string) *taskdto.TaskError {
	taskErr := TaskErrorWrapper(err, code, statusCode, upstreamURLs...)
	taskErr.Error = &taskLocalResponseError{cause: err, owner: taskErr}
	return taskErr
}

// HasLocalTaskResponse accepts only provenance attached to this error by the
// host constructor, never a code string or a marker nested in an upstream cause.
func HasLocalTaskResponse(taskErr *taskdto.TaskError) bool {
	if taskErr == nil {
		return false
	}
	if taskErr.LocalError {
		return true
	}
	marked, ok := taskErr.Error.(*taskLocalResponseError)
	return ok && marked.owner == taskErr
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
	taskErr := &taskdto.TaskError{
		Code:       string(apiErr.GetErrorCode()),
		Message:    apiErr.Err.Error(),
		StatusCode: apiErr.StatusCode,
	}
	taskErr.Error = &taskLocalResponseError{cause: apiErr.Err, owner: taskErr}
	return taskErr
}
