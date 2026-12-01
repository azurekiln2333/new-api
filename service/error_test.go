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
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/relaykit/types"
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
		prepareSafeClientError(timeout, i18n.LangEn, "ws-request").Error())
	timeout.StatusCode = http.StatusTooManyRequests
	assert.Equal(t, "Timed out waiting for the first upstream response body byte. (request id: ws-request)",
		prepareSafeClientError(timeout, i18n.LangEn, "ws-request").Error(), "status mapping keeps the known timeout category")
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
