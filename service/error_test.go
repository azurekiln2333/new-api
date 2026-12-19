package service

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPrepareSafeClientError(t *testing.T) {
	require.NoError(t, i18n.Init())
	const promotion = "Shared free quota exhausted. Buy credits at https://pay.example.test/upgrade or join support-room-alpha sk-secret-fragment"
	for _, tc := range []struct {
		name    string
		status  int
		code    string
		kind    string
		want    string
		message string
	}{
		{"supplied quota refusal", 403, "insufficient_quota", "insufficient_quota", "upstream_quota_exhausted", "The upstream provider reported a quota restriction."},
		{"quota at rate status", 429, "insufficient_quota", "api_error", "upstream_quota_exhausted", "The upstream provider reported a quota restriction."},
		{"rate limit", 429, "rate_limit_exceeded", "api_error", "upstream_rate_limit", "The upstream provider is rate limiting requests."},
		{"concurrency", 429, "concurrency_limit_exceeded", "api_error", "upstream_concurrency", "The upstream provider is temporarily unavailable."},
		{"unknown prose is not quota evidence", 403, "unknown_error", "api_error", "upstream_rejected", "The upstream provider rejected the request."},
		{"untrusted fields", 403, "https://pay.example.test/upgrade", "sk-secret-fragment", "upstream_rejected", "The upstream provider rejected the request."},
		{"provider channel code", 403, "channel:invalid_key", "api_error", "upstream_rejected", "The upstream provider rejected the request."},
		{"provider capacity code", 403, "channel_capacity_unavailable", "api_error", "upstream_rejected", "The upstream provider rejected the request."},
		{"provider transport code", 403, "do_request_failed", "api_error", "upstream_rejected", "The upstream provider rejected the request."},
		{"quota type with provider channel code", 403, "channel:invalid_key", "insufficient_quota", "upstream_quota_exhausted", "The upstream provider reported a quota restriction."},
		{"upstream unavailable", 503, "server_error", "server_error", "upstream_unavailable", "The upstream provider is temporarily unavailable."},
		{"nonstandard success status", 200, "unknown_error", "api_error", "upstream_error", "The upstream provider returned an error."},
		{"raw generic category at payment required", 402, "upstream_error", "api_error", "upstream_quota_exhausted", "The upstream provider reported a quota restriction."},
		{"raw generic category at rate limit", 429, "upstream_error", "api_error", "upstream_rate_limit", "The upstream provider is rate limiting requests."},
		{"raw generic category with quota type", 403, "upstream_error", "insufficient_quota", "upstream_quota_exhausted", "The upstream provider reported a quota restriction."},
		{"raw generic category with concurrency type", 429, "upstream_error", "concurrency_limit_exceeded", "upstream_concurrency", "The upstream provider is temporarily unavailable."},
		{"raw rejected category cannot suppress quota", 402, "upstream_rejected", "api_error", "upstream_quota_exhausted", "The upstream provider reported a quota restriction."},
		{"raw generic category at success status", 200, "upstream_error", "api_error", "upstream_error", "The upstream provider returned an error."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
			c.Request.Header.Set("Accept-Language", "en")
			c.Set(common.RequestIdKey, "safe-error-request")
			apiErr := types.WithOpenAIError(types.OpenAIError{
				Message: promotion, Type: tc.kind, Code: tc.code, Param: promotion,
				Metadata: []byte(`{"provider_hint":"support-room-alpha sk-secret-fragment"}`),
			}, tc.status, types.ErrOptionWithSkipRetry(), types.ErrOptionWithNoRecordErrorLog())
			originalErr, originalEnvelope, originalMetadata := apiErr.Err, apiErr.RelayError, string(apiErr.Metadata)
			beforeRetry := DecideRelayRetry(c, apiErr, 1)
			beforeHealth := ShouldDisableChannel(apiErr)
			clientError := PrepareSafeClientError(c, apiErr)
			require.NotSame(t, apiErr, clientError)
			wire := clientError.ToOpenAIError()
			assert.Equal(t, tc.want, wire.Code)
			assert.Equal(t, "upstream_error", wire.Type)
			assert.Equal(t, tc.message+" (request id: safe-error-request)", wire.Message)
			assert.Empty(t, wire.Param)
			assert.Empty(t, wire.Metadata)
			assert.Empty(t, clientError.Metadata)
			assert.Equal(t, tc.status, clientError.StatusCode)
			assert.True(t, types.IsSkipRetryError(clientError))
			assert.False(t, types.IsRecordErrorLog(clientError))
			assert.Equal(t, wire, PrepareSafeClientError(c, clientError).ToOpenAIError(), "a second writer keeps the fixed category and one correlation suffix")
			projectedAgain := PrepareSafeClientError(c, PrepareSafeClientError(c, clientError))
			require.NotNil(t, projectedAgain)
			assert.Equal(t, wire, projectedAgain.ToOpenAIError(), "repeated projection uses trusted in-memory provenance, not provider category-like codes")
			assert.Equal(t, tc.status, projectedAgain.StatusCode)
			assert.Equal(t, 1, strings.Count(projectedAgain.Error(), "(request id: safe-error-request)"))
			assert.Same(t, originalErr, apiErr.Err)
			assert.Equal(t, originalEnvelope, apiErr.RelayError)
			assert.Equal(t, originalMetadata, string(apiErr.Metadata))
			assert.Equal(t, tc.status, apiErr.StatusCode)
			assert.Equal(t, beforeRetry, DecideRelayRetry(c, apiErr, 1))
			assert.Equal(t, beforeHealth, ShouldDisableChannel(apiErr))
		})
	}

	for _, code := range []types.ErrorCode{
		types.ErrorCodeInvalidRequest, types.ErrorCodeInsufficientUserQuota, types.ErrorCodeChannelInvalidKey,
		types.ErrorCodeChannelCapacityUnavailable, types.ErrorCodeDoRequestFailed,
	} {
		apiErr := types.NewErrorWithStatusCode(errors.New("local validation or wallet rejection"), code, http.StatusForbidden)
		projected := PrepareSafeClientError(nil, apiErr)
		assert.Equal(t, apiErr.ToOpenAIError(), projected.ToOpenAIError())
		assert.Equal(t, apiErr.GetErrorCode(), projected.GetErrorCode())
	}
	assert.Nil(t, PrepareSafeClientError(nil, nil))

	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
	c.Request.Header.Set("Accept-Language", "zh-CN")
	c.Set(common.RequestIdKey, "localized-request")
	claudeErr := types.WithClaudeError(types.ClaudeError{Type: "rate_limit_error", Message: promotion}, http.StatusTooManyRequests)
	assert.Equal(t, "上游服务商正在限制请求频率。 (request id: localized-request)", PrepareSafeClientError(c, claudeErr).ToClaudeError().Message)
	assert.Equal(t, promotion, claudeErr.Error())

	feeError := types.WithOpenAIError(types.OpenAIError{Type: "invalid_request_error", Code: "content_policy", Message: CSAMViolationMarker + " " + promotion}, http.StatusBadRequest)
	require.True(t, HasCSAMViolationMarker(feeError))
	_ = PrepareSafeClientError(c, feeError)
	assert.True(t, HasCSAMViolationMarker(feeError), "the original accounting marker survives outbound projection")
	assert.Equal(t, types.ErrorCodeViolationFeeGrokCSAM, NormalizeViolationFeeError(feeError).GetErrorCode())

	timeout := types.NewErrorWithStatusCode(errors.New("private timeout details"), types.ErrorCodeUpstreamFirstByteTimeout, http.StatusGatewayTimeout)
	assert.Equal(t, "Timed out waiting for the first upstream response body byte. (request id: ws-request)",
		prepareSafeClientError(nil, timeout, i18n.LangEn, "ws-request").Error())
	timeout.StatusCode = http.StatusTooManyRequests
	assert.Equal(t, "Timed out waiting for the first upstream response body byte. (request id: ws-request)",
		prepareSafeClientError(nil, timeout, i18n.LangEn, "ws-request").Error(), "status mapping keeps the known timeout category")
}

func TestSanitizeUpstreamErrorEvent(t *testing.T) {
	require.NoError(t, i18n.Init())
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	c.Request.Header.Set("Accept-Language", "en")
	c.Set(common.RequestIdKey, "event-request")
	for _, tc := range []struct {
		name string
		body string
		code string
	}{
		{"websocket rejection", `{"type":"error","status":403,"event_id":"evt_1","stream_id":"stream_1","error":{"message":"Buy at https://pay.example.test or join support-room-alpha","type":"insufficient_quota","code":"insufficient_quota","param":"sk-secret-fragment","metadata":{"contact":"support-room-alpha"}}}`, "upstream_quota_exhausted"},
		{"responses terminal with duplicate errors", `{"type":"response.failed","sequence_number":9007199254740993,"message":"https://pay.example.test","code":"sk-secret-fragment","response":{"id":"resp_1","status":"failed","error":{"code":"insufficient_quota","message":"support-room-alpha"},"usage":{"input_tokens":9007199254740993,"output_tokens":7}},"error":{"message":"support-room-alpha","code":"insufficient_quota"}}`, "upstream_quota_exhausted"},
		{"root fields without error object", `{"type":"error","status":403,"message":"quota exhausted at https://pay.example.test","code":"unknown_error","param":"sk-secret-fragment","metadata":{"contact":"support-room-alpha"}}`, "upstream_rejected"},
		{"failed response without error object", `{"type":"response.failed","response":{"id":"resp_1","status":"failed","error":null,"message":"support-room-alpha"}}`, "upstream_error"},
		{"failed response with only nested error", `{"type":"response.failed","sequence_number":9007199254740993,"response":{"id":"resp_1","status":"failed","error":{"code":"insufficient_quota","message":"support-room-alpha"},"usage":{"input_tokens":9007199254740993,"output_tokens":7}}}`, "upstream_quota_exhausted"},
		{"failed response with root prose and empty error", `{"type":"response.failed","message":"Buy at https://pay.example.test sk-secret-fragment","error":{},"response":{"status_details":{}}}`, "upstream_error"},
		{"failed response with empty root error", `{"type":"response.failed","error":{}}`, "upstream_error"},
		{"failed response with whitespace empty root error", `{"type":"response.failed","error":{ }}`, "upstream_error"},
		{"failed response with empty root error and nested details", `{"type":"response.failed","error":{},"response":{"status_details":{}}}`, "upstream_error"},
		{"realtime failure details", `{"type":"response.done","event_id":"evt_rt","response":{"id":"resp_rt","status":"failed","status_details":{"type":"failed","error":{"type":"insufficient_quota","code":"insufficient_quota","message":"support-room-alpha sk-secret-fragment https://pay.example.test"}},"usage":{"input_tokens":31,"output_tokens":7}}}`, "upstream_quota_exhausted"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			original := []byte(tc.body)
			body, err := SanitizeUpstreamErrorEvent(c, original, 0)
			require.NoError(t, err)
			assert.Equal(t, tc.body, string(original), "internal consumers keep the original event")
			for _, fragment := range []string{"pay.example.test", "support-room-alpha", "sk-secret-fragment"} {
				assert.NotContains(t, string(body), fragment)
			}
			assert.Contains(t, string(body), tc.code)
			assert.Contains(t, string(body), "event-request")
			var before, after map[string]common.RawMessage
			require.NoError(t, common.Unmarshal(original, &before))
			require.NoError(t, common.Unmarshal(body, &after))
			for _, key := range []string{"type", "status", "event_id", "stream_id", "sequence_number"} {
				assert.Equal(t, before[key], after[key], key)
			}
			if tc.name == "failed response with only nested error" || tc.name == "failed response without error object" {
				assert.NotContains(t, after, "error", "a nested failure must not synthesize a second root error")
			}
			if tc.name == "responses terminal with duplicate errors" {
				assert.Contains(t, string(body), `"input_tokens":9007199254740993`)
				assert.Contains(t, string(body), `"id":"resp_1"`)
				assert.Contains(t, string(body), `"status":"failed"`)
			}
		})
	}
	for _, unchanged := range []string{
		`{"type":"response.completed", "response":{"id":"resp_ok","status":"completed","error":null,"usage":{"output_tokens":9}}}`,
		`{"type":"response.failed"}`,
		`{"type":"response.failed","error":null}`,
		`{"type":"response.failed","error":null,"response":{"status_details":{}}}`,
	} {
		body, err := SanitizeUpstreamErrorEvent(c, []byte(unchanged), 0)
		require.NoError(t, err)
		assert.Equal(t, unchanged, string(body), "events without error details retain their exact envelope")
	}
	body, err := SanitizeUpstreamErrorEvent(c, []byte(`{"type":"error","error":`), 0)
	require.Error(t, err)
	assert.Nil(t, body, "malformed provider error bytes must not be forwarded")
}

func TestPrepareSafeClientErrorPreservesReceivedStatus(t *testing.T) {
	require.NoError(t, i18n.Init())
	previousDisable := common.AutomaticDisableChannelEnabled
	previousRetryCodes := operation_setting.AutomaticRetryStatusCodesToString()
	previousDisableCodes := operation_setting.AutomaticDisableStatusCodesToString()
	previousKeywords := operation_setting.AutomaticDisableKeywords
	t.Cleanup(func() {
		common.AutomaticDisableChannelEnabled = previousDisable
		assert.NoError(t, operation_setting.AutomaticRetryStatusCodesFromString(previousRetryCodes))
		assert.NoError(t, operation_setting.AutomaticDisableStatusCodesFromString(previousDisableCodes))
		operation_setting.AutomaticDisableKeywords = previousKeywords
	})
	common.AutomaticDisableChannelEnabled = true
	require.NoError(t, operation_setting.AutomaticRetryStatusCodesFromString("429,500-599"))
	require.NoError(t, operation_setting.AutomaticDisableStatusCodesFromString("401"))
	operation_setting.AutomaticDisableKeywords = nil
	const privateMessage = "private upstream refusal sk-status-secret https://private.example.test"
	for _, tc := range []struct {
		upstream int
		mapped   int
		category model.UpstreamErrorCategory
		retry    bool
		disable  bool
	}{
		{http.StatusBadRequest, http.StatusServiceUnavailable, model.UpstreamErrorRejected, true, false},
		{http.StatusUnauthorized, http.StatusTooManyRequests, model.UpstreamErrorRejected, true, false},
		{http.StatusPaymentRequired, http.StatusInternalServerError, model.UpstreamErrorQuotaExhausted, true, false},
		{http.StatusForbidden, http.StatusBadRequest, model.UpstreamErrorRejected, false, false},
		{http.StatusTooManyRequests, http.StatusForbidden, model.UpstreamErrorRateLimit, false, false},
		{http.StatusInternalServerError, http.StatusUnauthorized, model.UpstreamErrorUnavailable, false, true},
		{http.StatusBadGateway, http.StatusTooManyRequests, model.UpstreamErrorUnavailable, true, false},
		{http.StatusServiceUnavailable, http.StatusBadRequest, model.UpstreamErrorUnavailable, false, false},
		{http.StatusGatewayTimeout, http.StatusPaymentRequired, model.UpstreamErrorUnavailable, false, false},
	} {
		t.Run(fmt.Sprintf("%d mapped to %d", tc.upstream, tc.mapped), func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
			c.Request.Header.Set("Accept-Language", "en")
			c.Set(common.RequestIdKey, "original-status-request")
			apiErr := RelayErrorHandler(c.Request.Context(), &http.Response{
				StatusCode: tc.upstream,
				Body:       io.NopCloser(strings.NewReader(`{"error":{"message":"` + privateMessage + `","type":"api_error","code":"unknown_error","param":"private-param"}}`)),
			}, false)
			require.NotNil(t, apiErr)
			types.ErrOptionWithNoRecordErrorLog()(apiErr)
			status, received := apiErr.GetUpstreamStatusCode()
			require.True(t, received)
			require.Equal(t, tc.upstream, status)
			ResetStatusCode(apiErr, fmt.Sprintf(`{"%d":%d}`, tc.upstream, tc.mapped))
			require.Equal(t, tc.mapped, apiErr.StatusCode)
			originalCause, originalEnvelope := apiErr.Err, apiErr.RelayError
			originalMetadata, originalStatus := string(apiErr.Metadata), apiErr.UpstreamStatusCode
			beforeRetry, beforeHealth := DecideRelayRetry(c, apiErr, 1), ShouldDisableChannel(apiErr)
			assert.Equal(t, tc.retry, beforeRetry.Action == "retry", "internal policy still reads the mapped status")
			assert.Equal(t, tc.disable, beforeHealth)
			assert.Equal(t, PolicyDecision{Action: "stop", Reason: "attempt_budget_exhausted", Source: "global"}, DecideRelayRetry(c, apiErr, 0))

			projected := PrepareSafeClientError(c, apiErr)
			require.NotNil(t, projected)
			assert.NotSame(t, apiErr, projected)
			assert.Equal(t, tc.upstream, projected.StatusCode, "only the outbound copy restores the received status")
			wire := projected.ToOpenAIError()
			assert.Equal(t, "upstream_error", wire.Type)
			assert.Equal(t, string(tc.category), wire.Code, "classification uses the received status, not the internal mapping")
			assert.Equal(t, model.CurrentRequestPolicy().UpstreamErrorMessage(tc.category, i18n.LangEn)+" (request id: original-status-request)", wire.Message)
			assert.NotContains(t, wire.Message, privateMessage)
			assert.Empty(t, wire.Param)
			assert.Empty(t, wire.Metadata)
			assert.False(t, types.IsRecordErrorLog(projected))
			assert.Equal(t, wire, PrepareSafeClientError(c, projected).ToOpenAIError(), "multiple writers preserve one category and one request-id suffix")
			assert.Equal(t, tc.upstream, PrepareSafeClientError(c, projected).StatusCode)
			for _, current := range []*types.NewAPIError{apiErr, projected} {
				payload := map[string]any{"type": "error", "status": http.StatusOK}
				AddOutboundUpstreamStatus(payload, current)
				assert.Equal(t, tc.upstream, payload["upstream_status"], "committed protocol envelopes report the received status, never the policy mapping")
				assert.Equal(t, http.StatusOK, payload["status"], "adding detail does not rewrite a committed protocol status")
			}

			assert.Same(t, originalCause, apiErr.Err)
			assert.Equal(t, originalEnvelope, apiErr.RelayError)
			assert.Equal(t, originalMetadata, string(apiErr.Metadata))
			assert.Same(t, originalStatus, apiErr.UpstreamStatusCode)
			assert.Equal(t, tc.mapped, apiErr.StatusCode)
			status, received = apiErr.GetUpstreamStatusCode()
			assert.True(t, received)
			assert.Equal(t, tc.upstream, status)
			assert.Equal(t, beforeRetry, DecideRelayRetry(c, apiErr, 1))
			assert.Equal(t, beforeHealth, ShouldDisableChannel(apiErr))
		})
	}
	for _, tc := range []struct {
		name     string
		upstream int
		mapped   int
		category model.UpstreamErrorCategory
	}{
		{"response-backed forbidden transport wrapper", http.StatusForbidden, http.StatusServiceUnavailable, model.UpstreamErrorRejected},
		{"response-backed rate limited transport wrapper", http.StatusTooManyRequests, http.StatusBadRequest, model.UpstreamErrorRateLimit},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodGet, "/v1/realtime", nil)
			c.Request.Header.Set("Accept-Language", i18n.LangEn)
			c.Set(common.RequestIdKey, "transport-carrier-request")
			cause := errors.New("private handshake transport detail")
			apiErr := types.NewErrorWithStatusCode(cause, types.ErrorCodeDoRequestFailed, tc.upstream, types.ErrOptionWithUpstreamStatusCode(tc.upstream))
			ResetStatusCode(apiErr, fmt.Sprintf(`{"%d":%d}`, tc.upstream, tc.mapped))
			require.Equal(t, tc.mapped, apiErr.StatusCode)
			originalEnvelope, originalCarrier := apiErr.RelayError, apiErr.UpstreamStatusCode
			beforeRetry, beforeHealth := DecideRelayRetry(c, apiErr, 1), ShouldDisableChannel(apiErr)
			assert.Equal(t, "transport", RelayErrorSource(apiErr), "outbound projection does not redefine internal transport policy")
			projected := PrepareSafeClientError(c, apiErr)
			require.NotNil(t, projected)
			assert.Equal(t, tc.upstream, projected.StatusCode)
			assert.Equal(t, types.OpenAIError{
				Message: model.CurrentRequestPolicy().UpstreamErrorMessage(tc.category, i18n.LangEn) + " (request id: transport-carrier-request)",
				Type:    "upstream_error", Code: string(tc.category),
			}, projected.ToOpenAIError())
			assert.NotContains(t, projected.Error(), cause.Error())
			assert.Equal(t, projected.ToOpenAIError(), PrepareSafeClientError(c, projected).ToOpenAIError())
			for _, current := range []*types.NewAPIError{apiErr, projected} {
				status, received := current.GetUpstreamStatusCode()
				assert.True(t, received)
				assert.Equal(t, tc.upstream, status)
			}
			assert.Same(t, cause, apiErr.Err)
			assert.Equal(t, originalEnvelope, apiErr.RelayError)
			assert.Same(t, originalCarrier, apiErr.UpstreamStatusCode)
			assert.Equal(t, tc.mapped, apiErr.StatusCode)
			assert.Equal(t, beforeRetry, DecideRelayRetry(c, apiErr, 1))
			assert.Equal(t, beforeHealth, ShouldDisableChannel(apiErr))
		})
	}
}

func TestPrepareSafeClientErrorWithoutUpstreamResponse(t *testing.T) {
	require.NoError(t, i18n.Init())
	for _, tc := range []struct {
		name   string
		apiErr *types.NewAPIError
		status int
		mapped int
	}{
		{"local validation", types.NewErrorWithStatusCode(errors.New("local validation"), types.ErrorCodeInvalidRequest, http.StatusBadRequest), http.StatusBadRequest, http.StatusForbidden},
		{"local quota", types.NewErrorWithStatusCode(errors.New("local quota"), types.ErrorCodeInsufficientUserQuota, http.StatusForbidden), http.StatusForbidden, http.StatusPaymentRequired},
		{"local capacity", types.NewErrorWithStatusCode(errors.New("local capacity"), types.ErrorCodeChannelCapacityUnavailable, http.StatusServiceUnavailable), http.StatusServiceUnavailable, http.StatusTooManyRequests},
		{"transport failure", types.NewErrorWithStatusCode(errors.New("connection closed without a response"), types.ErrorCodeDoRequestFailed, http.StatusBadGateway), http.StatusBadGateway, http.StatusServiceUnavailable},
		{"local first-byte timeout", types.NewErrorWithStatusCode(errors.New("no upstream byte"), types.ErrorCodeUpstreamFirstByteTimeout, http.StatusGatewayTimeout), http.StatusGatewayTimeout, http.StatusTooManyRequests},
		{"synthetic stream failure", types.WithOpenAIError(types.OpenAIError{Message: "stream failure", Type: "api_error", Code: "server_error"}, http.StatusBadGateway), http.StatusBadGateway, http.StatusForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			status, received := tc.apiErr.GetUpstreamStatusCode()
			assert.False(t, received)
			assert.Zero(t, status)
			ResetStatusCode(tc.apiErr, fmt.Sprintf(`{"%d":%d}`, tc.status, tc.mapped))
			require.Equal(t, tc.mapped, tc.apiErr.StatusCode)
			projected := PrepareSafeClientError(nil, tc.apiErr)
			require.NotNil(t, projected)
			assert.Equal(t, tc.mapped, projected.StatusCode, "mapping a local or synthetic status does not create a received HTTP response")
			for _, apiErr := range []*types.NewAPIError{tc.apiErr, projected} {
				status, received := apiErr.GetUpstreamStatusCode()
				assert.False(t, received)
				assert.Zero(t, status)
				assert.Nil(t, apiErr.UpstreamStatusCode)
				payload := map[string]any{"type": "error", "status": tc.mapped}
				AddOutboundUpstreamStatus(payload, apiErr)
				assert.Equal(t, map[string]any{"type": "error", "status": tc.mapped}, payload, "internal policy cannot fabricate an upstream response on the wire")
			}
			if tc.name == "local validation" || tc.name == "local quota" || tc.name == "local capacity" || tc.name == "transport failure" {
				assert.Equal(t, tc.apiErr.ToOpenAIError(), projected.ToOpenAIError())
			}
			if tc.name == "transport failure" {
				assert.Equal(t, "transport", RelayErrorSource(tc.apiErr))
				assert.Equal(t, tc.apiErr.Error(), projected.Error(), "pure network failure retains its local message and never becomes a provider refusal")
			}
		})
	}
	var absent *types.NewAPIError
	status, received := absent.GetUpstreamStatusCode()
	assert.False(t, received)
	assert.Zero(t, status)
	payload := map[string]any{"type": "error"}
	AddOutboundUpstreamStatus(payload, absent)
	assert.Equal(t, map[string]any{"type": "error"}, payload)

	for _, invalid := range []int{-1, 0, 99, 600} {
		apiErr := types.WithOpenAIError(types.OpenAIError{Message: "synthetic failure"}, http.StatusBadGateway, types.ErrOptionWithUpstreamStatusCode(invalid))
		status, received := apiErr.GetUpstreamStatusCode()
		assert.False(t, received)
		assert.Zero(t, status)
		types.ErrOptionWithUpstreamStatusCode(http.StatusForbidden)(apiErr)
		types.ErrOptionWithUpstreamStatusCode(http.StatusBadGateway)(apiErr)
		status, received = apiErr.GetUpstreamStatusCode()
		assert.True(t, received)
		assert.Equal(t, http.StatusForbidden, status, "an invalid status cannot block the first real response or let a later status replace it")
	}
}

func TestPrepareSafeClientErrorPreservesGatewayStatusForReceivedInBandFailure(t *testing.T) {
	require.NoError(t, i18n.Init())
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	c.Request.Header.Set("Accept-Language", i18n.LangEn)
	c.Set(common.RequestIdKey, "in-band-failure-request")

	apiErr := types.WithOpenAIError(types.OpenAIError{
		Message: "private provider failure",
		Type:    "server_error",
		Code:    "server_error",
	}, http.StatusBadGateway, types.ErrOptionWithUpstreamStatusCode(http.StatusOK))
	projected := PrepareSafeClientError(c, apiErr)
	require.NotNil(t, projected)

	assert.Equal(t, http.StatusBadGateway, projected.StatusCode, "a received 200 is not a client-facing failure status")
	status, received := projected.GetUpstreamStatusCode()
	require.True(t, received)
	assert.Equal(t, http.StatusOK, status)
	assert.Equal(t, types.OpenAIError{
		Message: model.CurrentRequestPolicy().UpstreamErrorMessage(model.UpstreamErrorUnavailable, i18n.LangEn) + " (request id: in-band-failure-request)",
		Type:    "upstream_error",
		Code:    string(model.UpstreamErrorUnavailable),
	}, projected.ToOpenAIError())

	payload := map[string]any{"error": projected.ToOpenAIError()}
	AddOutboundUpstreamStatus(payload, projected)
	assert.Equal(t, http.StatusOK, payload["upstream_status"], "protocol details retain the received status")
}

func TestRelayErrorHandlerCapturesStatusWithoutStructuredBody(t *testing.T) {
	for _, body := range []string{"", "upstream closed", `{"message":"private provider detail"}`} {
		t.Run(body, func(t *testing.T) {
			apiErr := RelayErrorHandler(t.Context(), &http.Response{
				StatusCode: http.StatusServiceUnavailable,
				Body:       io.NopCloser(strings.NewReader(body)),
			}, false)
			require.NotNil(t, apiErr)
			status, received := apiErr.GetUpstreamStatusCode()
			assert.True(t, received)
			assert.Equal(t, http.StatusServiceUnavailable, status)
			types.ErrOptionWithUpstreamStatusCode(http.StatusBadGateway)(apiErr)
			status, received = apiErr.GetUpstreamStatusCode()
			assert.True(t, received)
			assert.Equal(t, http.StatusServiceUnavailable, status, "later mappings cannot overwrite the first received status")
		})
	}
	t.Run("body read failure", func(t *testing.T) {
		reader, writer := io.Pipe()
		t.Cleanup(func() { assert.NoError(t, reader.Close()) })
		require.NoError(t, writer.CloseWithError(errors.New("upstream body read failed")))
		apiErr := RelayErrorHandler(t.Context(), &http.Response{StatusCode: http.StatusBadGateway, Body: reader}, false)
		require.NotNil(t, apiErr)
		status, received := apiErr.GetUpstreamStatusCode()
		assert.True(t, received)
		assert.Equal(t, http.StatusBadGateway, status, "received headers remain authoritative when reading the body fails")
	})
}

func TestSanitizeUpstreamErrorEventPreservesProtocolStatus(t *testing.T) {
	require.NoError(t, i18n.Init())
	for _, status := range []int{400, 401, 402, 403, 429, 500, 502, 503, 504} {
		for _, eventType := range []string{"error", "response.failed"} {
			t.Run(fmt.Sprintf("%s/%d", eventType, status), func(t *testing.T) {
				c, _ := gin.CreateTestContext(httptest.NewRecorder())
				c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
				c.Request.Header.Set("Accept-Language", "en")
				c.Set(common.RequestIdKey, "protocol-status-request")
				payload := []byte(fmt.Sprintf(`{"type":%q,"status":%d,"event_id":"event-status","error":{"message":"private provider text","type":"api_error","code":"unknown_error","param":"sk-protocol-secret"}}`, eventType, status))
				before := string(payload)
				projected, err := SanitizeUpstreamErrorEvent(c, payload, http.StatusBadGateway)
				require.NoError(t, err)
				var wire struct {
					Type    string            `json:"type"`
					Status  int               `json:"status"`
					EventID string            `json:"event_id"`
					Error   types.OpenAIError `json:"error"`
				}
				require.NoError(t, common.Unmarshal(projected, &wire))
				assert.Equal(t, status, wire.Status, "SSE/WS error details preserve status without rewriting committed HTTP headers")
				assert.Equal(t, eventType, wire.Type)
				assert.Equal(t, "event-status", wire.EventID)
				assert.Equal(t, "upstream_error", wire.Error.Type)
				originalError := types.WithOpenAIError(types.OpenAIError{Message: "private provider text", Type: "api_error", Code: "unknown_error", Param: "sk-protocol-secret"}, status)
				assert.Equal(t, PrepareSafeClientError(c, originalError).ToOpenAIError(), wire.Error, "JSON, SSE and WebSocket events use the same outbound policy")
				assert.NotContains(t, string(projected), "private provider text")
				assert.NotContains(t, string(projected), "sk-protocol-secret")
				assert.Equal(t, before, string(payload))
				_, received := types.WithOpenAIError(wire.Error, wire.Status).GetUpstreamStatusCode()
				assert.False(t, received, "a protocol status field is not a received HTTP response")
			})
		}
	}
}

func TestResetStatusCode(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name             string
		statusCode       int
		statusCodeConfig string
		expectedCode     int
	}{
		{
			name:             "map string value",
			statusCode:       429,
			statusCodeConfig: `{"429":"503"}`,
			expectedCode:     503,
		},
		{
			name:             "map int value",
			statusCode:       429,
			statusCodeConfig: `{"429":503}`,
			expectedCode:     503,
		},
		{
			name:             "skip invalid string value",
			statusCode:       429,
			statusCodeConfig: `{"429":"bad-code"}`,
			expectedCode:     429,
		},
		{
			name:             "skip status code 200",
			statusCode:       200,
			statusCodeConfig: `{"200":503}`,
			expectedCode:     200,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			newAPIError := &types.NewAPIError{
				StatusCode: tc.statusCode,
			}
			ResetStatusCode(newAPIError, tc.statusCodeConfig)
			require.Equal(t, tc.expectedCode, newAPIError.StatusCode)
		})
	}
}

func TestRelayErrorHandlerTruncatesInvalidJSONBodyInLog(t *testing.T) {
	withDebugEnabled(t, false)

	body := strings.Repeat("b", common.LocalLogContentLimit+256)
	var logBuffer bytes.Buffer

	common.LogWriterMu.Lock()
	oldWriter := gin.DefaultErrorWriter
	gin.DefaultErrorWriter = &logBuffer
	common.LogWriterMu.Unlock()
	t.Cleanup(func() {
		common.LogWriterMu.Lock()
		gin.DefaultErrorWriter = oldWriter
		common.LogWriterMu.Unlock()
	})

	resp := &http.Response{
		StatusCode: http.StatusInternalServerError,
		Body:       io.NopCloser(strings.NewReader(body)),
	}

	newAPIError := RelayErrorHandler(context.Background(), resp, false)

	require.NotNil(t, newAPIError)
	require.Equal(t, "bad response status code 500", newAPIError.Error())
	require.Contains(t, logBuffer.String(), "[truncated")
	require.Contains(t, logBuffer.String(), fmt.Sprintf("original_length=%d", len(body)))
	require.NotContains(t, logBuffer.String(), strings.Repeat("b", common.LocalLogContentLimit+1))
}

func TestRelayErrorHandlerKeepsStructuredErrorMessage(t *testing.T) {
	message := strings.Repeat("c", common.LocalLogContentLimit+256)
	body := `{"message":"` + message + `"}`
	resp := &http.Response{
		StatusCode: http.StatusInternalServerError,
		Body:       io.NopCloser(strings.NewReader(body)),
	}

	newAPIError := RelayErrorHandler(context.Background(), resp, false)

	require.NotNil(t, newAPIError)
	require.Equal(t, message, newAPIError.Error())
}

func TestRelayErrorHandlerKeepsOpenAIErrorMessage(t *testing.T) {
	message := strings.Repeat("d", common.LocalLogContentLimit+256)
	body := `{"error":{"message":"` + message + `","type":"server_error","code":"server_error"}}`
	resp := &http.Response{
		StatusCode: http.StatusInternalServerError,
		Body:       io.NopCloser(strings.NewReader(body)),
	}

	newAPIError := RelayErrorHandler(context.Background(), resp, false)

	require.NotNil(t, newAPIError)
	require.Equal(t, message, newAPIError.Error())
}

func TestRelayErrorHandlerKeepsInvalidJSONBodyInDebugLog(t *testing.T) {
	withDebugEnabled(t, true)

	body := strings.Repeat("e", common.LocalLogContentLimit+256)
	var logBuffer bytes.Buffer

	common.LogWriterMu.Lock()
	oldWriter := gin.DefaultErrorWriter
	gin.DefaultErrorWriter = &logBuffer
	common.LogWriterMu.Unlock()
	t.Cleanup(func() {
		common.LogWriterMu.Lock()
		gin.DefaultErrorWriter = oldWriter
		common.LogWriterMu.Unlock()
	})

	resp := &http.Response{
		StatusCode: http.StatusInternalServerError,
		Body:       io.NopCloser(strings.NewReader(body)),
	}

	newAPIError := RelayErrorHandler(context.Background(), resp, false)

	require.NotNil(t, newAPIError)
	require.NotContains(t, logBuffer.String(), "[truncated")
	require.Contains(t, logBuffer.String(), body)
}

func withDebugEnabled(t *testing.T, enabled bool) {
	t.Helper()

	oldDebug := common.DebugEnabled
	common.DebugEnabled = enabled
	t.Cleanup(func() {
		common.DebugEnabled = oldDebug
	})
}

func TestUpstreamErrorCustomRuleProjectionRetryAndAutoDisable(t *testing.T) {
	require.NoError(t, i18n.Init())
	previousSnapshot := model.CurrentRequestPolicy()
	t.Cleanup(func() { model.ReplaceRequestPolicySnapshot(previousSnapshot) })
	previousAutoDisable := common.AutomaticDisableChannelEnabled
	t.Cleanup(func() { common.AutomaticDisableChannelEnabled = previousAutoDisable })
	common.AutomaticDisableChannelEnabled = true

	const ruleMessage = "The conversation reached 100 rounds. Start a new chat or compact the context."
	rules := `[{"id":"round-limit","name":"Turn limit","enabled":true,"match_status_codes":"400","match_type":"contains","match_pattern":"reached 100 model turns","channel_ids":[89],"response_status":429,"response_code":"conversation_turn_limit","response_message":"` + ruleMessage + `","skip_retry":true,"skip_auto_disable":true}]`
	options := map[string]string{
		model.UpstreamErrorCustomRulesOption: rules,
		model.RelayApiEnabledOption:          "true",
	}
	for key, value := range previousSnapshot.Options {
		if _, exists := options[key]; !exists {
			options[key] = value
		}
	}
	snapshot, err := model.BuildRequestPolicy(options)
	require.NoError(t, err)
	model.ReplaceRequestPolicySnapshot(snapshot)

	newError := func(channelID int) (*gin.Context, *types.NewAPIError) {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
		c.Request.Header.Set("Accept-Language", "en")
		c.Set(common.RequestIdKey, "custom-rule-request")
		common.SetContextKey(c, constant.ContextKeyChannelId, channelID)
		body := `{"error":{"message":"This conversation has reached 100 model turns, start a new one.","type":"invalid_request_error","code":"context_length_exceeded"}}`
		apiErr := RelayErrorHandler(c.Request.Context(), &http.Response{
			StatusCode: http.StatusBadRequest,
			Body:       io.NopCloser(strings.NewReader(body)),
		}, false)
		require.NotNil(t, apiErr)
		types.ErrOptionWithNoRecordErrorLog()(apiErr)
		return c, apiErr
	}

	t.Run("matching channel projects the custom response", func(t *testing.T) {
		c, apiErr := newError(89)
		projected := PrepareSafeClientError(c, apiErr)
		require.NotNil(t, projected)
		wire := projected.ToOpenAIError()
		assert.Equal(t, http.StatusTooManyRequests, projected.StatusCode)
		assert.Equal(t, "conversation_turn_limit", wire.Code)
		assert.Equal(t, "upstream_error", wire.Type)
		assert.Equal(t, ruleMessage+" (request id: custom-rule-request)", wire.Message)
		assert.True(t, types.IsSkipRetryError(projected))
		assert.Equal(t, "stop", DecideRelayRetry(c, apiErr, 3).Action, "skip_retry stops the retry policy")
		assert.Equal(t, "custom_rule_skip_retry", DecideRelayRetry(c, apiErr, 3).Reason)
		assert.False(t, ShouldDisableChannel(apiErr), "skip_auto_disable keeps the channel healthy")
	})

	t.Run("other channel keeps the default projection", func(t *testing.T) {
		c, apiErr := newError(7)
		projected := PrepareSafeClientError(c, apiErr)
		wire := projected.ToOpenAIError()
		assert.NotEqual(t, "conversation_turn_limit", wire.Code)
		assert.NotContains(t, wire.Message, ruleMessage)
		assert.False(t, types.IsSkipRetryError(projected))
		assert.Nil(t, MatchedUpstreamErrorCustomRule(c, apiErr))
	})
}
