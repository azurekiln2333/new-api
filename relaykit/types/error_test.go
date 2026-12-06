package types

import (
	"errors"
	"net/http"
	"strings"
	"testing"

	kitutil "github.com/QuantumNous/new-api/relaykit/relayconvert/kitutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestUpstreamClientProjectionPreservesInternalError(t *testing.T) {
	const private = "Shared free quota exhausted; buy https://purchase.example/key, contact group 123456, sk-private-fragment"
	provider := OpenAIError{
		Message:  private,
		Type:     "contact-provider.example",
		Param:    "sk-private-param",
		Code:     "buy-provider.example",
		Metadata: []byte(`{"offer":"private-provider-metadata"}`),
	}
	apiErr := WithOpenAIError(provider, http.StatusForbidden, ErrOptionWithSkipRetry(), ErrOptionWithNoRecordErrorLog())
	originalErr, originalRelay := apiErr.Err, apiErr.RelayError
	originalType, originalCode, originalMetadata := apiErr.GetErrorType(), apiErr.GetErrorCode(), string(apiErr.Metadata)
	apiErr.MarkUpstreamResponse()
	apiErr.SetSafeClientMessage("The upstream provider rejected the request. (request id: req-safe)")

	openAI, claude := apiErr.ToOpenAIError(), apiErr.ToClaudeError()
	assert.Equal(t, "The upstream provider rejected the request. (request id: req-safe)", openAI.Message)
	assert.Equal(t, openAI.Message, claude.Message)
	assert.Equal(t, string(ErrorTypeUpstreamError), openAI.Type)
	assert.Equal(t, openAI.Type, claude.Type)
	assert.Equal(t, string(ClientErrorUpstreamRejected), openAI.Code)
	assert.Empty(t, openAI.Param)
	assert.Empty(t, openAI.Metadata)
	for _, projection := range []any{openAI, claude} {
		encoded, err := kitutil.Marshal(projection)
		require.NoError(t, err)
		for _, secret := range []string{"purchase.example", "contact", "123456", "sk-private", "private-provider-metadata", "buy-provider"} {
			assert.NotContains(t, string(encoded), secret)
		}
	}
	assert.Equal(t, openAI.Message, apiErr.MaskSensitiveError())
	assert.Same(t, originalErr, apiErr.Err)
	assert.Same(t, originalErr, errors.Unwrap(apiErr))
	assert.Equal(t, originalRelay, apiErr.RelayError)
	assert.Equal(t, originalType, apiErr.GetErrorType())
	assert.Equal(t, originalCode, apiErr.GetErrorCode())
	assert.Equal(t, originalMetadata, string(apiErr.Metadata))
	assert.Contains(t, apiErr.Error(), private)
	assert.Equal(t, http.StatusForbidden, apiErr.StatusCode)
	assert.True(t, IsSkipRetryError(apiErr))
	assert.False(t, IsRecordErrorLog(apiErr))
	assert.Same(t, apiErr, NewError(apiErr, ErrorCodeBadResponse))
	assert.Same(t, apiErr, NewOpenAIError(apiErr, ErrorCodeBadResponse, http.StatusBadGateway))
	assert.True(t, apiErr.IsUpstreamResponse())
	assert.Equal(t, http.StatusForbidden, apiErr.StatusCode)
}

func TestUpstreamClientCategoriesUseOnlyBoundedEvidence(t *testing.T) {
	for _, tc := range []struct {
		name     string
		status   int
		code     string
		category ClientErrorCategory
		message  string
	}{
		{"rejected", http.StatusForbidden, "private-provider-code", ClientErrorUpstreamRejected, "The upstream provider rejected the request."},
		{"quota code on forbidden", http.StatusForbidden, "insufficient_quota", ClientErrorUpstreamQuotaRestriction, "The upstream provider reported a quota restriction."},
		{"quota status", http.StatusPaymentRequired, "private-provider-code", ClientErrorUpstreamQuotaRestriction, "The upstream provider reported a quota restriction."},
		{"rate limit", http.StatusTooManyRequests, "private-provider-code", ClientErrorUpstreamRateLimit, "The upstream provider is rate limiting requests."},
		{"rate limit code", http.StatusBadRequest, "rate_limit_exceeded", ClientErrorUpstreamRateLimit, "The upstream provider is rate limiting requests."},
		{"unavailable", http.StatusServiceUnavailable, "private-provider-code", ClientErrorUpstreamUnavailable, "The upstream provider is temporarily unavailable."},
		{"unknown", http.StatusOK, "private-provider-code", ClientErrorUpstreamGeneric, "The upstream provider returned an error."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			apiErr := WithOpenAIError(OpenAIError{Message: "buy more quota, rate limit, service unavailable", Code: tc.code}, tc.status, ErrOptionWithUpstreamResponse())
			assert.Equal(t, tc.category, apiErr.SafeClientErrorCategory())
			assert.Equal(t, tc.message, apiErr.ToOpenAIError().Message)
			assert.Equal(t, tc.message, apiErr.ToClaudeError().Message)
			assert.Equal(t, tc.message, tc.category.DefaultMessage())
			assert.Equal(t, ErrorCode(tc.code), apiErr.GetErrorCode())
		})
	}
}

func TestUpstreamClientCategoryUsesStructuredTypeWithoutLeakingIt(t *testing.T) {
	for _, tc := range []struct {
		code     string
		typeName string
		category ClientErrorCategory
	}{
		{"unknown_error", "insufficient_quota", ClientErrorUpstreamQuotaRestriction},
		{"rate_limit_exceeded", "insufficient_quota", ClientErrorUpstreamQuotaRestriction},
		{"insufficient_quota", "rate_limit_error", ClientErrorUpstreamQuotaRestriction},
		{"unknown_error", "rate_limit_error", ClientErrorUpstreamRateLimit},
		{"unknown_error", "private-provider-type", ClientErrorUpstreamRejected},
	} {
		t.Run(tc.code+"/"+tc.typeName, func(t *testing.T) {
			apiErr := WithOpenAIError(OpenAIError{Code: tc.code, Type: tc.typeName, Message: "buy more quota"}, http.StatusForbidden, ErrOptionWithUpstreamResponse())
			assert.Equal(t, tc.category, apiErr.SafeClientErrorCategory())
			assert.Equal(t, string(tc.category), apiErr.ToOpenAIError().Code)
			assert.Equal(t, string(ErrorTypeUpstreamError), apiErr.ToOpenAIError().Type)
			assert.Equal(t, tc.typeName, apiErr.GetInternalErrorType())
			assert.Equal(t, ErrorCode(tc.code), apiErr.GetErrorCode())
		})
	}
}

func TestUpstreamClaudeProjectionAndTrustedMessageBounds(t *testing.T) {
	provider := ClaudeError{Type: "rate_limit_error", Message: "private upstream contact and sk-private"}
	apiErr := WithClaudeError(provider, http.StatusTooManyRequests, ErrOptionWithUpstreamResponse())
	originalErr := apiErr.Err
	assert.Equal(t, ClientErrorUpstreamRateLimit, apiErr.SafeClientErrorCategory())
	apiErr.SetSafeClientMessage(strings.Repeat("x", 513))
	assert.Equal(t, "The upstream provider is rate limiting requests.", apiErr.SafeClientMessage())
	const localized = "上游服务商正在限制请求速率。 (request id: req-localized)"
	apiErr.SetSafeClientMessage("  " + localized + "  ")
	assert.Equal(t, localized, apiErr.ToOpenAIError().Message)
	assert.Equal(t, localized, apiErr.ToClaudeError().Message)
	assert.Same(t, originalErr, apiErr.Err)
	assert.Equal(t, provider, apiErr.RelayError)
	assert.Equal(t, ErrorCode("rate_limit_error"), apiErr.GetErrorCode())
	apiErr.SetSafeClientMessage("")
	assert.Equal(t, "The upstream provider is rate limiting requests.", apiErr.ToClaudeError().Message)
}

func TestInternalClassificationAndNormalizedCopyDoNotUseClientProjection(t *testing.T) {
	for _, tc := range []struct {
		name     string
		apiErr   *NewAPIError
		wantType string
	}{
		{"OpenAI", WithOpenAIError(OpenAIError{Message: "provider cause", Type: "permission_error", Code: "provider_code", Metadata: []byte(`{"private":"provider metadata"}`)}, http.StatusForbidden, ErrOptionWithNoRecordErrorLog()), "permission_error"},
		{"Claude", WithClaudeError(ClaudeError{Message: "provider cause", Type: "rate_limit_error"}, http.StatusTooManyRequests, ErrOptionWithNoRecordErrorLog()), "rate_limit_error"},
		{"local", NewErrorWithStatusCode(errors.New("local cause"), ErrorCodeInvalidRequest, http.StatusBadRequest, ErrOptionWithNoRecordErrorLog()), string(ErrorTypeNewAPIError)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, marked := range []bool{false, true} {
				if marked {
					tc.apiErr.MarkUpstreamResponse()
					tc.apiErr.SetSafeClientMessage("The upstream provider returned an error. (request id: req-copy)")
				}
				originalCode := tc.apiErr.GetErrorCode()
				assert.Equal(t, tc.wantType, tc.apiErr.GetInternalErrorType())
				copied := tc.apiErr.WithInternalErrorCode(ErrorCodeViolationFeeGrokCSAM, ErrOptionWithSkipRetry())
				require.NotSame(t, tc.apiErr, copied)
				assert.Same(t, tc.apiErr.Err, copied.Err)
				assert.Equal(t, tc.apiErr.RelayError, copied.RelayError)
				assert.Equal(t, tc.apiErr.Metadata, copied.Metadata)
				assert.Equal(t, tc.apiErr.StatusCode, copied.StatusCode)
				assert.Equal(t, tc.apiErr.GetErrorType(), copied.GetErrorType())
				assert.Equal(t, tc.wantType, copied.GetInternalErrorType())
				assert.Equal(t, marked, copied.IsUpstreamResponse())
				assert.Equal(t, tc.apiErr.SafeClientMessage(), copied.SafeClientMessage())
				assert.Equal(t, ErrorCodeViolationFeeGrokCSAM, copied.GetErrorCode())
				assert.True(t, IsSkipRetryError(copied))
				assert.False(t, IsSkipRetryError(tc.apiErr))
				assert.False(t, IsRecordErrorLog(copied))
				assert.Equal(t, originalCode, tc.apiErr.GetErrorCode())
			}
		})
	}
}

func TestLocalErrorProjectionIsNotMarkedByEnvelope(t *testing.T) {
	for _, apiErr := range []*NewAPIError{
		NewErrorWithStatusCode(errors.New("User quota is insufficient"), ErrorCodeInsufficientUserQuota, http.StatusForbidden),
		WithOpenAIError(OpenAIError{Message: "Local parameter validation failed", Type: "invalid_request_error", Param: "temperature", Code: "invalid_parameter"}, http.StatusBadRequest),
		WithClaudeError(ClaudeError{Message: "Local Claude validation failed", Type: "invalid_request_error"}, http.StatusBadRequest),
	} {
		beforeOpenAI, beforeClaude := apiErr.ToOpenAIError(), apiErr.ToClaudeError()
		beforeErr := apiErr.Err
		apiErr.SetSafeClientMessage("must not replace local errors")
		assert.False(t, apiErr.IsUpstreamResponse())
		assert.Equal(t, beforeOpenAI, apiErr.ToOpenAIError())
		assert.Equal(t, beforeClaude, apiErr.ToClaudeError())
		assert.Same(t, beforeErr, apiErr.Err)
	}
}
