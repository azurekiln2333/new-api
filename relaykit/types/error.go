package types

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	kitutil "github.com/QuantumNous/new-api/relaykit/relayconvert/kitutil"
)

type OpenAIError struct {
	Message  string          `json:"message"`
	Type     string          `json:"type"`
	Param    string          `json:"param"`
	Code     any             `json:"code"`
	Metadata json.RawMessage `json:"metadata,omitempty"`
}

type ClaudeError struct {
	Type    string `json:"type,omitempty"`
	Message string `json:"message,omitempty"`
}

type ErrorType string

const (
	ErrorTypeNewAPIError     ErrorType = "new_api_error"
	ErrorTypeOpenAIError     ErrorType = "openai_error"
	ErrorTypeClaudeError     ErrorType = "claude_error"
	ErrorTypeMidjourneyError ErrorType = "midjourney_error"
	ErrorTypeGeminiError     ErrorType = "gemini_error"
	ErrorTypeRerankError     ErrorType = "rerank_error"
	ErrorTypeUpstreamError   ErrorType = "upstream_error"
)

type ErrorCode string

type ClientErrorCategory string

const (
	ClientErrorUpstreamRejected         ClientErrorCategory = "relay.upstream_rejected"
	ClientErrorUpstreamQuotaRestriction ClientErrorCategory = "relay.upstream_quota_restriction"
	ClientErrorUpstreamRateLimit        ClientErrorCategory = "relay.upstream_rate_limit"
	ClientErrorUpstreamUnavailable      ClientErrorCategory = "relay.upstream_unavailable"
	ClientErrorUpstreamGeneric          ClientErrorCategory = "relay.upstream_error"
)

const (
	ErrorCodeInvalidRequest         ErrorCode = "invalid_request"
	ErrorCodeSensitiveWordsDetected ErrorCode = "sensitive_words_detected"
	ErrorCodeRequestRejected        ErrorCode = "request_rejected"
	ErrorCodeRequestPluginFailed    ErrorCode = "request_plugin_failed"
	ErrorCodeResponseRejected       ErrorCode = "response_rejected"
	ErrorCodeViolationFeeGrokCSAM   ErrorCode = "violation_fee.grok.csam"

	// new api error
	ErrorCodeCountTokenFailed   ErrorCode = "count_token_failed"
	ErrorCodeModelPriceError    ErrorCode = "model_price_error"
	ErrorCodeInvalidApiType     ErrorCode = "invalid_api_type"
	ErrorCodeJsonMarshalFailed  ErrorCode = "json_marshal_failed"
	ErrorCodeDoRequestFailed    ErrorCode = "do_request_failed"
	ErrorCodeGetChannelFailed   ErrorCode = "get_channel_failed"
	ErrorCodeGenRelayInfoFailed ErrorCode = "gen_relay_info_failed"

	// channel error
	ErrorCodeChannelNoAvailableKey ErrorCode = "channel:no_available_key"
	// ErrorCodeChannelKeyScopeUnsatisfied marks a channel whose enabled keys all
	// fail the per-key model scope or the user binding of this request. The
	// channel itself is healthy, so the code deliberately avoids the "channel:"
	// prefix that IsChannelError turns into automatic disabling.
	ErrorCodeChannelKeyScopeUnsatisfied   ErrorCode = "channel_key_scope_unsatisfied"
	ErrorCodeChannelCapacitySaturated     ErrorCode = "channel_capacity_saturated"
	ErrorCodeChannelCapacityUnavailable   ErrorCode = "channel_capacity_unavailable"
	ErrorCodeChannelCapacityQueueFull     ErrorCode = "channel_capacity_queue_full"
	ErrorCodeChannelCapacityWaitTimeout   ErrorCode = "channel_capacity_wait_timeout"
	ErrorCodeUpstreamFirstByteTimeout     ErrorCode = "upstream_first_byte_timeout"
	ErrorCodeChannelParamOverrideInvalid  ErrorCode = "channel:param_override_invalid"
	ErrorCodeChannelHeaderOverrideInvalid ErrorCode = "channel:header_override_invalid"
	ErrorCodeChannelModelMappedError      ErrorCode = "channel:model_mapped_error"
	ErrorCodeChannelAwsClientError        ErrorCode = "channel:aws_client_error"
	ErrorCodeChannelInvalidKey            ErrorCode = "channel:invalid_key"
	ErrorCodeChannelResponseTimeExceeded  ErrorCode = "channel:response_time_exceeded"

	// client request error
	ErrorCodeReadRequestBodyFailed ErrorCode = "read_request_body_failed"
	ErrorCodeConvertRequestFailed  ErrorCode = "convert_request_failed"
	ErrorCodeAccessDenied          ErrorCode = "access_denied"

	// request error
	ErrorCodeBadRequestBody ErrorCode = "bad_request_body"

	// response error
	ErrorCodeReadResponseBodyFailed ErrorCode = "read_response_body_failed"
	ErrorCodeBadResponseStatusCode  ErrorCode = "bad_response_status_code"
	ErrorCodeBadResponse            ErrorCode = "bad_response"
	ErrorCodeBadResponseBody        ErrorCode = "bad_response_body"
	ErrorCodeEmptyResponse          ErrorCode = "empty_response"
	ErrorCodeAwsInvokeError         ErrorCode = "aws_invoke_error"
	ErrorCodeModelNotFound          ErrorCode = "model_not_found"
	ErrorCodePromptBlocked          ErrorCode = "prompt_blocked"

	// sql error
	ErrorCodeQueryDataError  ErrorCode = "query_data_error"
	ErrorCodeUpdateDataError ErrorCode = "update_data_error"

	// quota error
	ErrorCodeInsufficientUserQuota      ErrorCode = "insufficient_user_quota"
	ErrorCodePreConsumeTokenQuotaFailed ErrorCode = "pre_consume_token_quota_failed"
)

type NewAPIError struct {
	Err               error
	RelayError        any
	skipRetry         bool
	recordErrorLog    *bool
	errorType         ErrorType
	errorCode         ErrorCode
	StatusCode        int
	Metadata          json.RawMessage
	upstreamResponse  bool
	safeClientMessage string
}

// Unwrap enables errors.Is / errors.As to work with NewAPIError by exposing the underlying error.
func (e *NewAPIError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

func (e *NewAPIError) GetErrorCode() ErrorCode {
	if e == nil {
		return ""
	}
	return e.errorCode
}

func (e *NewAPIError) GetErrorType() ErrorType {
	if e == nil {
		return ""
	}
	return e.errorType
}

// GetInternalErrorType exposes the original protocol type for host-only
// classification. It must not be serialized as a client error projection.
func (e *NewAPIError) GetInternalErrorType() string {
	if e == nil {
		return ""
	}
	switch provider := e.RelayError.(type) {
	case OpenAIError:
		if e.errorType == ErrorTypeOpenAIError {
			return provider.Type
		}
	case ClaudeError:
		if e.errorType == ErrorTypeClaudeError {
			return provider.Type
		}
	}
	return string(e.errorType)
}

// WithInternalErrorCode copies an error for intentional host normalization,
// preserving its original cause, provider envelope, provenance and log policy.
// Unlike client DTO round-tripping, this cannot replace internal provider data.
func (e *NewAPIError) WithInternalErrorCode(code ErrorCode, ops ...NewAPIErrorOptions) *NewAPIError {
	if e == nil {
		return nil
	}
	result := *e
	result.errorCode = code
	for _, op := range ops {
		op(&result)
	}
	return &result
}

// MarkUpstreamResponse records provenance without changing the error used by
// retry, channel health, usage settlement or billing decisions.
func (e *NewAPIError) MarkUpstreamResponse() {
	if e != nil {
		e.upstreamResponse = true
	}
}

func (e *NewAPIError) IsUpstreamResponse() bool {
	return e != nil && e.upstreamResponse
}

// SafeClientErrorCategory is a bounded, language-independent category for
// client projections. The original provider code remains available internally.
func (e *NewAPIError) SafeClientErrorCategory() ClientErrorCategory {
	if e == nil {
		return ClientErrorUpstreamGeneric
	}
	rateLimited := false
	for _, field := range []string{string(e.errorCode), e.GetInternalErrorType()} {
		switch strings.ToLower(strings.TrimSpace(field)) {
		case "insufficient_quota", "quota_exceeded", "billing_hard_limit_reached", "billing_not_active",
			"insufficient_balance", "credit_balance_too_low", "exceeded_current_quota_error",
			"organization_quota_exceeded", "monthly_quota_exceeded":
			return ClientErrorUpstreamQuotaRestriction
		case "rate_limit_exceeded", "rate_limit_error", "requests_per_minute_exceeded",
			"tokens_per_minute_exceeded", "too_many_requests", "rate_limited":
			rateLimited = true
		}
	}
	switch {
	case e.StatusCode == http.StatusPaymentRequired:
		return ClientErrorUpstreamQuotaRestriction
	case e.StatusCode == http.StatusTooManyRequests || rateLimited:
		return ClientErrorUpstreamRateLimit
	case e.StatusCode >= http.StatusInternalServerError:
		return ClientErrorUpstreamUnavailable
	case e.StatusCode >= http.StatusBadRequest && e.StatusCode < http.StatusInternalServerError:
		return ClientErrorUpstreamRejected
	default:
		return ClientErrorUpstreamGeneric
	}
}

// SetSafeClientMessage stores a host-localized fixed category message. It is
// ignored for local errors and never replaces Err or RelayError.
func (e *NewAPIError) SetSafeClientMessage(message string) {
	if e == nil || !e.upstreamResponse {
		return
	}
	message = strings.TrimSpace(message)
	if len(message) > 512 {
		return
	}
	e.safeClientMessage = message
}

func (e *NewAPIError) SafeClientMessage() string {
	if e == nil {
		return ""
	}
	if e.safeClientMessage != "" {
		return e.safeClientMessage
	}
	return e.SafeClientErrorCategory().DefaultMessage()
}

// DefaultMessage is the fixed English fallback and stored-log translation key.
// It never contains provider-supplied text or request-specific values.
func (category ClientErrorCategory) DefaultMessage() string {
	switch category {
	case ClientErrorUpstreamRejected:
		return "The upstream provider rejected the request."
	case ClientErrorUpstreamQuotaRestriction:
		return "The upstream provider reported a quota restriction."
	case ClientErrorUpstreamRateLimit:
		return "The upstream provider is rate limiting requests."
	case ClientErrorUpstreamUnavailable:
		return "The upstream provider is temporarily unavailable."
	default:
		return "The upstream provider returned an error."
	}
}

func (e *NewAPIError) Error() string {
	if e == nil {
		return ""
	}
	if e.Err == nil {
		// fallback message when underlying error is missing
		return string(e.errorCode)
	}
	return e.Err.Error()
}

func (e *NewAPIError) ErrorWithStatusCode() string {
	if e == nil {
		return ""
	}
	msg := e.Error()
	if e.StatusCode == 0 {
		return msg
	}
	if msg == "" {
		return fmt.Sprintf("status_code=%d", e.StatusCode)
	}
	return fmt.Sprintf("status_code=%d, %s", e.StatusCode, msg)
}

// MaskSensitiveError masks the upstream addresses of the channel that produced
// the error in the error text; see kitutil.MaskSensitiveInfo.
func (e *NewAPIError) MaskSensitiveError(upstreamURLs ...string) string {
	if e == nil {
		return ""
	}
	if e.upstreamResponse {
		return e.SafeClientMessage()
	}
	if e.Err == nil {
		return string(e.errorCode)
	}
	errStr := e.Err.Error()
	if e.errorCode == ErrorCodeCountTokenFailed {
		return errStr
	}
	return kitutil.MaskSensitiveInfo(errStr, upstreamURLs...)
}

func (e *NewAPIError) MaskSensitiveErrorWithStatusCode(upstreamURLs ...string) string {
	if e == nil {
		return ""
	}
	msg := e.MaskSensitiveError(upstreamURLs...)
	if e.StatusCode == 0 {
		return msg
	}
	if msg == "" {
		return fmt.Sprintf("status_code=%d", e.StatusCode)
	}
	return fmt.Sprintf("status_code=%d, %s", e.StatusCode, msg)
}

func (e *NewAPIError) SetMessage(message string) {
	e.Err = errors.New(message)
}

// ToOpenAIError masks the upstream addresses in the message; pass those of the
// channel that produced the error, or none when no channel did.
func (e *NewAPIError) ToOpenAIError(upstreamURLs ...string) OpenAIError {
	if e != nil && e.upstreamResponse {
		return OpenAIError{
			Message: e.SafeClientMessage(),
			Type:    string(ErrorTypeUpstreamError),
			Param:   "",
			Code:    string(e.SafeClientErrorCategory()),
		}
	}
	var result OpenAIError
	switch e.errorType {
	case ErrorTypeOpenAIError:
		if openAIError, ok := e.RelayError.(OpenAIError); ok {
			result = openAIError
		}
	case ErrorTypeClaudeError:
		if claudeError, ok := e.RelayError.(ClaudeError); ok {
			result = OpenAIError{
				Message: e.Error(),
				Type:    claudeError.Type,
				Param:   "",
				Code:    e.errorCode,
			}
		}
	default:
		result = OpenAIError{
			Message: e.Error(),
			Type:    string(e.errorType),
			Param:   "",
			Code:    e.errorCode,
		}
	}
	if e.errorCode != ErrorCodeCountTokenFailed {
		result.Message = kitutil.MaskSensitiveInfo(result.Message, upstreamURLs...)
	}
	if result.Message == "" {
		result.Message = string(e.errorType)
	}
	return result
}

// ToClaudeError masks the upstream addresses like ToOpenAIError.
func (e *NewAPIError) ToClaudeError(upstreamURLs ...string) ClaudeError {
	if e != nil && e.upstreamResponse {
		return ClaudeError{
			Type:    string(ErrorTypeUpstreamError),
			Message: e.SafeClientMessage(),
		}
	}
	var result ClaudeError
	switch e.errorType {
	case ErrorTypeOpenAIError:
		if openAIError, ok := e.RelayError.(OpenAIError); ok {
			result = ClaudeError{
				Message: e.Error(),
				Type:    fmt.Sprintf("%v", openAIError.Code),
			}
		}
	case ErrorTypeClaudeError:
		if claudeError, ok := e.RelayError.(ClaudeError); ok {
			result = claudeError
		}
	default:
		result = ClaudeError{
			Message: e.Error(),
			Type:    string(e.errorType),
		}
	}
	if e.errorCode != ErrorCodeCountTokenFailed {
		result.Message = kitutil.MaskSensitiveInfo(result.Message, upstreamURLs...)
	}
	if result.Message == "" {
		result.Message = string(e.errorType)
	}
	return result
}

type NewAPIErrorOptions func(*NewAPIError)

func NewError(err error, errorCode ErrorCode, ops ...NewAPIErrorOptions) *NewAPIError {
	var newErr *NewAPIError
	// 保留深层传递的 new err
	if errors.As(err, &newErr) {
		for _, op := range ops {
			op(newErr)
		}
		return newErr
	}
	e := &NewAPIError{
		Err:        err,
		RelayError: nil,
		errorType:  ErrorTypeNewAPIError,
		StatusCode: http.StatusInternalServerError,
		errorCode:  errorCode,
	}
	for _, op := range ops {
		op(e)
	}
	return e
}

func NewOpenAIError(err error, errorCode ErrorCode, statusCode int, ops ...NewAPIErrorOptions) *NewAPIError {
	var newErr *NewAPIError
	// 保留深层传递的 new err
	if errors.As(err, &newErr) {
		if newErr.RelayError == nil {
			openaiError := OpenAIError{
				Message: newErr.Error(),
				Type:    string(errorCode),
				Code:    errorCode,
			}
			newErr.RelayError = openaiError
		}
		for _, op := range ops {
			op(newErr)
		}
		return newErr
	}
	openaiError := OpenAIError{
		Message: err.Error(),
		Type:    string(errorCode),
		Code:    errorCode,
	}
	return WithOpenAIError(openaiError, statusCode, ops...)
}

func InitOpenAIError(errorCode ErrorCode, statusCode int, ops ...NewAPIErrorOptions) *NewAPIError {
	openaiError := OpenAIError{
		Type: string(errorCode),
		Code: errorCode,
	}
	return WithOpenAIError(openaiError, statusCode, ops...)
}

func NewErrorWithStatusCode(err error, errorCode ErrorCode, statusCode int, ops ...NewAPIErrorOptions) *NewAPIError {
	e := &NewAPIError{
		Err: err,
		RelayError: OpenAIError{
			Message: err.Error(),
			Type:    string(errorCode),
		},
		errorType:  ErrorTypeNewAPIError,
		StatusCode: statusCode,
		errorCode:  errorCode,
	}
	for _, op := range ops {
		op(e)
	}

	return e
}

func WithOpenAIError(openAIError OpenAIError, statusCode int, ops ...NewAPIErrorOptions) *NewAPIError {
	code, ok := openAIError.Code.(string)
	if !ok {
		if openAIError.Code != nil {
			code = fmt.Sprintf("%v", openAIError.Code)
		} else {
			code = "unknown_error"
		}
	}
	if openAIError.Type == "" {
		openAIError.Type = "upstream_error"
	}
	e := &NewAPIError{
		RelayError: openAIError,
		errorType:  ErrorTypeOpenAIError,
		StatusCode: statusCode,
		Err:        errors.New(openAIError.Message),
		errorCode:  ErrorCode(code),
	}
	// OpenRouter
	if len(openAIError.Metadata) > 0 {
		openAIError.Message = fmt.Sprintf("%s (%s)", openAIError.Message, openAIError.Metadata)
		e.Metadata = openAIError.Metadata
		e.RelayError = openAIError
		e.Err = errors.New(openAIError.Message)
	}
	for _, op := range ops {
		op(e)
	}
	return e
}

func WithClaudeError(claudeError ClaudeError, statusCode int, ops ...NewAPIErrorOptions) *NewAPIError {
	if claudeError.Type == "" {
		claudeError.Type = "upstream_error"
	}
	e := &NewAPIError{
		RelayError: claudeError,
		errorType:  ErrorTypeClaudeError,
		StatusCode: statusCode,
		Err:        errors.New(claudeError.Message),
		errorCode:  ErrorCode(claudeError.Type),
	}
	for _, op := range ops {
		op(e)
	}
	return e
}

func IsChannelError(err *NewAPIError) bool {
	if err == nil {
		return false
	}
	return strings.HasPrefix(string(err.errorCode), "channel:")
}

func IsSkipRetryError(err *NewAPIError) bool {
	if err == nil {
		return false
	}

	return err.skipRetry
}

// ErrOptionWithUpstreamResponse is only for errors parsed from an upstream
// response, never for local validation using an upstream-compatible envelope.
func ErrOptionWithUpstreamResponse() NewAPIErrorOptions {
	return func(e *NewAPIError) {
		e.MarkUpstreamResponse()
	}
}

func ErrOptionWithSkipRetry() NewAPIErrorOptions {
	return func(e *NewAPIError) {
		e.skipRetry = true
	}
}

func ErrOptionWithNoRecordErrorLog() NewAPIErrorOptions {
	return func(e *NewAPIError) {
		e.recordErrorLog = kitutil.GetPointer(false)
	}
}

func ErrOptionWithStatusCode(statusCode int) NewAPIErrorOptions {
	return func(e *NewAPIError) {
		e.StatusCode = statusCode
	}
}

func ErrOptionWithHideErrMsg(replaceStr string) NewAPIErrorOptions {
	return func(e *NewAPIError) {
		if kitutil.Debug.Load() {
			fmt.Printf("ErrOptionWithHideErrMsg: %s, origin error: %s", replaceStr, e.Err)
		}
		e.Err = errors.New(replaceStr)
	}
}

func IsRecordErrorLog(e *NewAPIError) bool {
	if e == nil {
		return false
	}
	if e.recordErrorLog == nil {
		// default to true if not set
		return true
	}
	return *e.recordErrorLog
}
