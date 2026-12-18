package relay

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/MoeForge/moego/ojson"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/internal/testutil"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/dto"
	kitreasoning "github.com/QuantumNous/new-api/relaykit/relayconvert/reasoning"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/QuantumNous/new-api/tokenkit"
	hosttypes "github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type imageReservation struct {
	held, limit int
}

func (s *imageReservation) Reserve(quota int) error {
	if quota > s.limit {
		return errors.New("insufficient image quota")
	}
	s.held = max(s.held, quota)
	return nil
}
func (s *imageReservation) GetPreConsumedQuota() int { return s.held }
func (*imageReservation) Settle(int) error           { return nil }
func (*imageReservation) Refund(*gin.Context)        {}
func (*imageReservation) NeedsRefund() bool          { return false }

func (s *imageReservation) ReserveBeforeSubmit(quota int) error { return s.Reserve(quota) }

func TestImageRequestReservesFinalQuantityBeforeUpstream(t *testing.T) {
	service.InitHttpClient()
	testutil.UseInactiveChannelBudget(t)
	previous := common.GetDiskCacheConfig()
	common.SetDiskCacheConfig(common.DiskCacheConfig{Enabled: true, ThresholdMB: 0, MaxSizeMB: 16, Path: t.TempDir()})
	t.Cleanup(func() { common.SetDiskCacheConfig(previous) })
	for _, tc := range []struct {
		name, body, storedBody                        string
		tiered, passThrough, insufficient, retryReset bool
		// deleted makes the channel override delete the count member.
		deleted       bool
		override      any
		count, status int
		// channelType, model and member are the channel's, the model the
		// request names and the upstream member that carries the count;
		// OpenAI, gpt-image-2 and n when empty.
		channelType   int
		model, member string
	}{
		{name: "top-level count", body: `{"model":"gpt-image-2","n":2,"parameters":{}}`, count: 2},
		{name: "vendor count from the client body", body: `{"model":"flux","prompt":"cat","batch_size":4}`, count: 4,
			channelType: constant.ChannelTypeSiliconFlow, model: "flux", member: "batch_size"},
		{name: "vendor count channel override", body: `{"model":"flux","prompt":"cat","n":1}`, override: 3, count: 3,
			channelType: constant.ChannelTypeSiliconFlow, model: "flux", member: "batch_size"},
		{name: "nested vendor count channel override", body: `{"model":"imagen-4.0-generate-001","prompt":"cat","n":1}`, override: 3, count: 3,
			channelType: constant.ChannelTypeGemini, model: "imagen-4.0-generate-001", member: "parameters.sampleCount"},
		{name: "vendor default when the count member is deleted", body: `{"model":"imagen-4.0-generate-001","prompt":"cat","n":1}`, deleted: true, count: 4,
			channelType: constant.ChannelTypeGemini, model: "imagen-4.0-generate-001", member: "parameters.sampleCount"},
		{name: "vendor count in a nested client member", body: `{"model":"flux","prompt":"cat","input":{"num_outputs":3}}`, count: 3,
			channelType: constant.ChannelTypeReplicate, model: "flux", member: "input.num_outputs"},
		{name: "oversized vendor count rejected", body: `{"model":"flux","prompt":"cat","batch_size":129}`, status: http.StatusBadRequest,
			channelType: constant.ChannelTypeSiliconFlow, model: "flux", member: "batch_size"},
		{name: "legacy channel quantity override", body: `{"model":"gpt-image-2","n":1}`, override: 4, count: 4},
		{name: "expression channel quantity override", body: `{"model":"gpt-image-2","n":1}`, override: 4, count: 4, tiered: true},
		{name: "pass-through quantity", body: `{"model":"gpt-image-2","n":2,"parameters":{}}`, count: 2, passThrough: true},
		{name: "large pass-through file", body: `{"model":"gpt-image-2","image":"` + strings.Repeat("A", 1<<20) + `","n":2}`, count: 2, passThrough: true},
		{name: "pass-through duplicate quantity uses last value", body: `{"model":"gpt-image-2","n":1,"n":2}`, count: 2, passThrough: true},
		{name: "pass-through zero quantity", body: `{"model":"gpt-image-2","n":0}`, count: 1, passThrough: true},
		{name: "pass-through file quantity revalidated", body: `{"model":"gpt-image-2","n":1}`, storedBody: `{"model":"gpt-image-2","n":129}`, passThrough: true, status: http.StatusBadRequest},
		{name: "pass-through vendor count", body: `{"model":"flux","prompt":"cat","batch_size":3}`, count: 3, passThrough: true,
			channelType: constant.ChannelTypeSiliconFlow, model: "flux", member: "batch_size"},
		{name: "pass-through file vendor count revalidated", body: `{"model":"flux","prompt":"cat","batch_size":1}`, storedBody: `{"model":"flux","prompt":"cat","batch_size":129}`, passThrough: true, status: http.StatusBadRequest,
			channelType: constant.ChannelTypeSiliconFlow, model: "flux", member: "batch_size"},
		{name: "oversized override rejected", body: `{"model":"gpt-image-2","n":1}`, override: 129, status: http.StatusBadRequest},
		{name: "insufficient reservation blocks upstream", body: `{"model":"gpt-image-2","n":1}`, override: 4, count: 4, insufficient: true, status: http.StatusForbidden},
		{name: "retry drops the previous attempt's quantity", body: `{"model":"gpt-image-2","n":1}`, count: 1, retryReset: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			received := make(chan []byte, 1)
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, err := io.ReadAll(r.Body)
				if err == nil {
					received <- body
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusBadGateway)
				_, _ = io.WriteString(w, `{"error":{"message":"fixture upstream failure","type":"upstream_error"}}`)
			}))
			t.Cleanup(upstream.Close)
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			t.Cleanup(func() { common.CleanupBodyStorage(c) })
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", strings.NewReader(tc.body))
			c.Request.Header.Set("Content-Type", "application/json")
			channelType, model, member := cmp.Or(tc.channelType, constant.ChannelTypeOpenAI), cmp.Or(tc.model, "gpt-image-2"), cmp.Or(tc.member, "n")
			common.SetContextKey(c, constant.ContextKeyChannelType, channelType)
			common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, upstream.URL)
			common.SetContextKey(c, constant.ContextKeyChannelKey, "fixture-key")
			common.SetContextKey(c, constant.ContextKeyOriginalModel, model)
			common.SetContextKey(c, constant.ContextKeyChannelSetting, dto.ChannelSettings{PassThroughBodyEnabled: tc.passThrough})
			if tc.override != nil {
				common.SetContextKey(c, constant.ContextKeyChannelParamOverride, map[string]any{"operations": []any{map[string]any{"path": member, "mode": "set", "value": tc.override}}})
			}
			if tc.deleted {
				common.SetContextKey(c, constant.ContextKeyChannelParamOverride, map[string]any{"operations": []any{map[string]any{"path": member, "mode": "delete"}}})
			}
			request, err := helper.GetAndValidOpenAIImageRequest(c, relayconstant.RelayModeImagesGenerations)
			require.NoError(t, err)
			if tc.storedBody != "" {
				common.CleanupBodyStorage(c)
				storage, err := common.CreateBodyStorage([]byte(tc.storedBody))
				require.NoError(t, err)
				c.Set(common.KeyBodyStorage, storage)
			}
			reservation := &imageReservation{held: 20000, limit: 500000}
			if tc.insufficient {
				reservation.limit = reservation.held
			}
			info := &relaycommon.RelayInfo{Request: request, OriginModelName: model, RelayMode: relayconstant.RelayModeImagesGenerations,
				RequestURLPath: c.Request.URL.Path, Billing: reservation,
				PriceData: hosttypes.PriceData{UsePrice: true, ModelPrice: 0.04, GroupRatioInfo: hosttypes.GroupRatioInfo{GroupRatio: 1}},
			}
			if tc.tiered {
				expr := `tier("image", fixed(0.04)) * image_count`
				info.TieredBillingSnapshot = &billingexpr.BillingSnapshot{BillingMode: "tiered_expr", ExprString: expr, ExprHash: billingexpr.ExprHashString(expr), GroupRatio: 1, QuotaPerUnit: common.QuotaPerUnit, EstimatedImageCount: common.GetPointer(1)}
				info.BillingRequestInput = &billingexpr.RequestInput{Body: []byte(tc.body), ImageCount: common.GetPointer(1)}
				info.PriceData.UsePrice = false
			}
			if tc.retryReset {
				reservation.held = 80000
				info.PriceData.AddOtherRatio("n", 4)
				info.BillingImageCount = common.GetPointer(3)
			}
			apiErr := ImageHelper(c, info)
			require.NotNil(t, apiErr)
			if tc.status != 0 {
				assert.Equal(t, tc.status, apiErr.StatusCode)
				assert.Empty(t, received, "no upstream submission before quantity validation and reservation")
				return
			}
			assert.Equal(t, http.StatusBadGateway, apiErr.StatusCode)
			require.Len(t, received, 1)
			body := <-received
			switch {
			case tc.deleted:
				assert.False(t, ojson.GetBytes(body, member).Exists(), string(body))
			case tc.passThrough:
				assert.Equal(t, tc.body, string(body))
			default:
				assert.Equal(t, int64(tc.count), ojson.GetBytes(body, member).Int())
			}
			assert.Equal(t, tc.count*20000, info.PriceData.QuotaToPreConsume)
			assert.GreaterOrEqual(t, reservation.held, info.PriceData.QuotaToPreConsume)
			assert.Nil(t, info.BillingImageCount)
			if tc.tiered {
				assert.Equal(t, tc.body, string(info.BillingRequestInput.Body))
				assert.Equal(t, 1, *info.BillingRequestInput.ImageCount)
			}
		})
	}
}

func TestOptInSafeToolLossRejectedAsBadRequestWithAdminDiagnostics(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)

	info := &relaycommon.RelayInfo{
		OriginModelName: "gpt-4o",
		ChannelMeta: &relaycommon.ChannelMeta{
			UpstreamModelName: "gpt-4o",
			ChannelOtherSettings: dto.ChannelOtherSettings{
				ToolLossPolicy: string(types.ConversionLossPolicySafe),
			},
		},
	}

	tools, err := common.Marshal([]map[string]any{{"codeExecution": map[string]any{}}})
	require.NoError(t, err)
	req := &dto.GeminiChatRequest{
		Contents: []dto.GeminiChatContent{
			{Role: "user", Parts: []dto.GeminiPart{{Text: "run this"}}},
		},
		Tools: tools,
	}

	result, convErr := service.ConvertRequest(c, info, types.RelayFormatOpenAI, req)
	require.Error(t, convErr)
	var loss *types.ConversionLossError
	require.ErrorAs(t, convErr, &loss)
	require.NotEmpty(t, loss.Diagnostics)
	require.NotNil(t, result)

	apiErr := newConvertRequestFailedError(c, info, convErr)
	require.NotNil(t, apiErr)
	assert.Equal(t, http.StatusBadRequest, apiErr.StatusCode)
	assert.Equal(t, types.ErrorCodeConvertRequestFailed, apiErr.GetErrorCode())
	assert.True(t, types.IsSkipRetryError(apiErr))

	diagnostics := info.ConversionDiagnostics()
	require.NotEmpty(t, diagnostics)
	assert.True(t, hasHostDiagnosticCode(diagnostics, "unsupported_hosted_tool"))

	other := service.GenerateTextOtherInfo(c, info, 1, 1, 1, 0, 0, 0, 1)
	adminInfo, ok := other.Snapshot()["admin_info"].(map[string]any)
	require.True(t, ok)
	require.Contains(t, adminInfo, "conversion_diagnostics")
}

func TestUnknownModelModifierIsBadRequestWithoutRetry(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)

	info := &relaycommon.RelayInfo{
		OriginModelName: "m@thinkin:on",
		ChannelMeta: &relaycommon.ChannelMeta{
			UpstreamModelName: "m@thinkin:on",
		},
	}
	err := helper.ApplyReasoningModelSuffix(c, info)
	require.Error(t, err)
	require.True(t, kitreasoning.IsClientError(err))
	assert.Contains(t, err.Error(), `unsupported model modifier "thinkin"`)
	assert.Contains(t, err.Error(), "re:")

	apiErr := newConvertRequestFailedError(c, info, err)
	require.NotNil(t, apiErr)
	assert.Equal(t, http.StatusBadRequest, apiErr.StatusCode)
	assert.Equal(t, types.ErrorCodeConvertRequestFailed, apiErr.GetErrorCode())
	assert.True(t, types.IsSkipRetryError(apiErr))
}

func hasHostDiagnosticCode(diagnostics []types.ConversionDiagnostic, code string) bool {
	for _, diagnostic := range diagnostics {
		if diagnostic.Code == code {
			return true
		}
	}
	return false
}

func TestGeminiThinkingControlsConvertBestEffort(t *testing.T) {
	gin.SetMode(gin.TestMode)
	settings := model_setting.GetGeminiSettings()
	originalAdapter := settings.ThinkingAdapterEnabled
	t.Cleanup(func() { settings.ThinkingAdapterEnabled = originalAdapter })

	t.Run("openai thinking_budget on gemini 3 becomes thinkingLevel", func(t *testing.T) {
		settings.ThinkingAdapterEnabled = false
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
		req := &dto.GeneralOpenAIRequest{
			Model:     "gemini-3.1-pro-preview-thinking",
			Messages:  []dto.Message{{Role: "user", Content: "hello"}},
			ExtraBody: []byte(`{"google":{"thinking_config":{"thinking_budget":8192}}}`),
		}
		info := &relaycommon.RelayInfo{
			RelayFormat:     types.RelayFormatOpenAI,
			OriginModelName: "gemini-3.1-pro-preview-thinking",
			Request:         req,
			ChannelMeta:     &relaycommon.ChannelMeta{UpstreamModelName: "gemini-3.1-pro-preview"},
		}
		require.NoError(t, helper.ApplyReasoningModelSuffix(c, info, req))

		result, err := service.ConvertRequest(c, info, types.RelayFormatGemini, req)
		require.NoError(t, err)
		converted, ok := result.Value.(*dto.GeminiChatRequest)
		require.True(t, ok)
		require.NotNil(t, converted.GenerationConfig.ThinkingConfig)
		assert.Equal(t, "medium", converted.GenerationConfig.ThinkingConfig.ThinkingLevel)
		assert.Nil(t, converted.GenerationConfig.ThinkingConfig.ThinkingBudget)
		assert.True(t, hasHostDiagnosticCode(info.ConversionDiagnostics(), "gemini_budget_to_level"))
	})

	t.Run("thinking alias with native thinking_level keeps the level", func(t *testing.T) {
		settings.ThinkingAdapterEnabled = true
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
		req := &dto.GeneralOpenAIRequest{
			Model:     "gemini-3.1-pro-preview-thinking",
			Messages:  []dto.Message{{Role: "user", Content: "hello"}},
			ExtraBody: []byte(`{"google":{"thinking_config":{"thinking_level":"low"}}}`),
		}
		info := &relaycommon.RelayInfo{
			RelayFormat:     types.RelayFormatOpenAI,
			OriginModelName: "gemini-3.1-pro-preview-thinking",
			Request:         req,
			ChannelMeta:     &relaycommon.ChannelMeta{UpstreamModelName: "gemini-3.1-pro-preview-thinking"},
		}
		require.NoError(t, helper.ApplyReasoningModelSuffix(c, info, req))
		assert.Equal(t, "gemini-3.1-pro-preview", info.UpstreamModelName)

		result, err := service.ConvertRequest(c, info, types.RelayFormatGemini, req)
		require.NoError(t, err)
		converted, ok := result.Value.(*dto.GeminiChatRequest)
		require.True(t, ok)
		require.NotNil(t, converted.GenerationConfig.ThinkingConfig)
		assert.Equal(t, "low", converted.GenerationConfig.ThinkingConfig.ThinkingLevel)
		assert.Nil(t, converted.GenerationConfig.ThinkingConfig.ThinkingBudget)
	})

	t.Run("gemini thinkingBudget converts to openai reasoning_effort", func(t *testing.T) {
		settings.ThinkingAdapterEnabled = false
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1beta/models/gemini-3.1-pro-preview:generateContent", nil)
		budget := 8192
		req := &dto.GeminiChatRequest{
			Contents: []dto.GeminiChatContent{{Role: "user", Parts: []dto.GeminiPart{{Text: "hello"}}}},
			GenerationConfig: dto.GeminiChatGenerationConfig{
				ThinkingConfig: &dto.GeminiThinkingConfig{ThinkingBudget: &budget},
			},
		}
		info := &relaycommon.RelayInfo{
			RelayFormat:     types.RelayFormatGemini,
			OriginModelName: "gemini-3.1-pro-preview",
			Request:         req,
			ChannelMeta:     &relaycommon.ChannelMeta{UpstreamModelName: "gpt-5"},
		}

		result, err := service.ConvertRequest(c, info, types.RelayFormatOpenAI, req)
		require.NoError(t, err)
		converted, ok := result.Value.(*dto.GeneralOpenAIRequest)
		require.True(t, ok)
		assert.Equal(t, "medium", converted.ReasoningEffort)
		assert.True(t, hasHostDiagnosticCode(info.ConversionDiagnostics(), "gemini_budget_to_level"))
	})
}

// An Ali image model the alibaba task plugin does not claim is rejected by the
// adaptor with a classified 400 that skips retries. ImageHelper must surface
// that classification unchanged instead of wrapping it into a retryable
// conversion failure that other channels would then be asked to serve.
func TestImageHelperKeepsAdaptorClassifiedConvertError(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", strings.NewReader(`{"model":"wanx-style-repaint-v1","prompt":"a cat"}`))
	c.Request.Header.Set("Content-Type", "application/json")
	common.SetContextKey(c, constant.ContextKeyChannelType, constant.ChannelTypeAli)
	common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, "https://dashscope.invalid")
	request, err := helper.GetAndValidOpenAIImageRequest(c, relayconstant.RelayModeImagesGenerations)
	require.NoError(t, err)
	info := &relaycommon.RelayInfo{Request: request, OriginModelName: "wanx-style-repaint-v1", RelayMode: relayconstant.RelayModeImagesGenerations,
		RequestURLPath: c.Request.URL.Path, Billing: &imageReservation{limit: 500000},
		PriceData: hosttypes.PriceData{UsePrice: true, ModelPrice: 0.04, GroupRatioInfo: hosttypes.GroupRatioInfo{GroupRatio: 1}},
	}

	apiErr := ImageHelper(c, info)

	require.NotNil(t, apiErr)
	assert.Equal(t, http.StatusBadRequest, apiErr.StatusCode)
	assert.Equal(t, types.ErrorCodeInvalidRequest, apiErr.GetErrorCode())
	assert.True(t, types.IsSkipRetryError(apiErr), "other channels must not be asked to serve the same name")
	assert.Contains(t, apiErr.Error(), "not served by the alibaba task plugin")
}

// Image request failures the gateway raises before contacting the upstream are
// request errors: a conversion the adaptor rejects, and a channel override
// condition that meets a request value of another type. Neither may be retried
// on other channels nor count as a channel error that could disable the
// channel.
func TestImageHelperLocalFailuresAreRequestErrors(t *testing.T) {
	for _, tc := range []struct {
		name        string
		channelType int
		override    map[string]any
		code        types.ErrorCode
		status      int
	}{
		{name: "adaptor conversion failure", channelType: constant.ChannelTypeAnthropic, code: types.ErrorCodeConvertRequestFailed, status: http.StatusInternalServerError},
		{
			name:        "override condition meets a request value of another type",
			channelType: constant.ChannelTypeOpenAI,
			override: map[string]any{"operations": []any{map[string]any{
				"path": "size", "mode": "set", "value": "1024x1024",
				"conditions": []any{map[string]any{"path": "quality", "mode": "gt", "value": 1}},
			}}},
			code:   types.ErrorCodeInvalidRequest,
			status: http.StatusBadRequest,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", strings.NewReader(`{"model":"gpt-image-2","prompt":"a cat","quality":"high"}`))
			c.Request.Header.Set("Content-Type", "application/json")
			common.SetContextKey(c, constant.ContextKeyChannelType, tc.channelType)
			common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, "https://upstream.invalid")
			common.SetContextKey(c, constant.ContextKeyChannelKey, "fixture-key")
			common.SetContextKey(c, constant.ContextKeyOriginalModel, "gpt-image-2")
			if tc.override != nil {
				common.SetContextKey(c, constant.ContextKeyChannelParamOverride, tc.override)
			}
			request, err := helper.GetAndValidOpenAIImageRequest(c, relayconstant.RelayModeImagesGenerations)
			require.NoError(t, err)
			info := &relaycommon.RelayInfo{Request: request, OriginModelName: "gpt-image-2", RelayMode: relayconstant.RelayModeImagesGenerations,
				RequestURLPath: c.Request.URL.Path, Billing: &imageReservation{limit: 500000},
				PriceData: hosttypes.PriceData{UsePrice: true, ModelPrice: 0.04, GroupRatioInfo: hosttypes.GroupRatioInfo{GroupRatio: 1}},
			}

			apiErr := ImageHelper(c, info)

			require.NotNil(t, apiErr)
			assert.Equal(t, tc.code, apiErr.GetErrorCode())
			assert.Equal(t, tc.status, apiErr.StatusCode)
			assert.False(t, types.IsChannelError(apiErr))
			assert.True(t, types.IsSkipRetryError(apiErr), "the same request fails the same way on every channel")
			assert.Equal(t, "local", service.RelayErrorSource(apiErr))
		})
	}
}

func TestPrepareRequestBillingProtocolFallbackPreservesExactUsage(t *testing.T) {
	previousCount, previousMedia := constant.CountToken, constant.GetMediaToken
	constant.CountToken, constant.GetMediaToken = true, false
	t.Cleanup(func() { constant.CountToken, constant.GetMediaToken = previousCount, previousMedia })
	for _, tc := range []struct {
		name    string
		body    string
		request dto.Request
		format  types.RelayFormat
	}{
		{"chat tools unicode", `{"model":"gpt-4o","messages":[{"role":"user","content":"你好\nhello"},{"role":"assistant","tool_calls":[{"type":"function","function":{"name":"shell","arguments":"{}"}}]}],"tools":[{"type":"function","function":{"name":"shell","parameters":{"type":"object"}}}]}`, &dto.GeneralOpenAIRequest{}, types.RelayFormatOpenAI},
		{"chat media", `{"model":"gpt-4o","messages":[{"role":"user","content":[{"type":"text","text":"inspect"},{"type":"image_url","image_url":{"url":"data:image/png;base64,aGVsbG8=","detail":"low"}},{"type":"input_audio","input_audio":{"data":"aGVsbG8=","format":"wav"}}]}]}`, &dto.GeneralOpenAIRequest{}, types.RelayFormatOpenAI},
		{"responses", `{"model":"gpt-4o","input":[{"role":"user","content":[{"type":"input_text","text":"inspect"},{"type":"input_image","image_url":"data:image/png;base64,aGVsbG8="}]}],"instructions":"read carefully","tools":[{"type":"web_search"}]}`, &dto.OpenAIResponsesRequest{}, types.RelayFormatOpenAIResponses},
		{"claude tool history", `{"model":"claude-sonnet-4","max_tokens":1024,"system":"inspect","messages":[{"role":"user","content":[{"type":"tool_result","tool_use_id":"tool1","content":[{"type":"text","text":"tool output"},{"type":"image","source":{"type":"base64","media_type":"image/png","data":"aGVsbG8="}}]}]}],"tools":[{"name":"shell","input_schema":{"type":"object"}}]}`, &dto.ClaudeRequest{}, types.RelayFormatClaude},
		{"gemini multimodal tool", `{"contents":[{"role":"user","parts":[{"text":"inspect"},{"inlineData":{"mimeType":"image/png","data":"aGVsbG8="}},{"functionResponse":{"name":"shell","response":{"output":"hello"}}}]}],"generationConfig":{"maxOutputTokens":1024}}`, &dto.GeminiChatRequest{}, types.RelayFormatGemini},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.NoError(t, common.UnmarshalJsonStr(tc.body, tc.request))
			c, info := promptBillingFixture(t, []byte(tc.body), tc.request)
			info.RelayFormat = tc.format
			exactMeta := tc.request.GetTokenCountMeta()
			exact, err := service.CountRequestToken(c, exactMeta, info)
			require.NoError(t, err)
			reservation, meta, err := service.PrepareRequestTokenEstimate(c, info)
			require.NoError(t, err)
			assert.GreaterOrEqual(t, reservation, exact)
			assert.Equal(t, exactMeta.MaxTokens, meta.MaxTokens)
			assert.Equal(t, exactMeta.ToolsCount, meta.ToolsCount)
			assert.Len(t, meta.Files, len(exactMeta.Files))
			for i := range meta.Files {
				assert.Equal(t, exactMeta.Files[i].FileType, meta.Files[i].FileType)
				assert.Equal(t, exactMeta.Files[i].Detail, meta.Files[i].Detail)
			}
			assert.Empty(t, meta.CombineText)
			assert.Equal(t, exact, info.GetEstimatePromptTokens())
			assert.Equal(t, exact, info.GetEstimatePromptTokens())
		})
	}
}

type sizedPromptStorage struct {
	common.BodyStorage
	size int64
}

func (storage sizedPromptStorage) Size() int64 { return storage.size }

type invalidPromptMetadata struct {
	dto.BaseRequest
	meta *types.TokenCountMeta
}

func (request invalidPromptMetadata) GetTokenCountMetaForEstimation() *types.TokenCountMeta {
	return request.meta
}

func TestPromptReservationBoundsInlineMediaWithoutDroppingText(t *testing.T) {
	previousCount, previousMedia := constant.CountToken, constant.GetMediaToken
	constant.CountToken, constant.GetMediaToken = true, false
	t.Cleanup(func() { constant.CountToken, constant.GetMediaToken = previousCount, previousMedia })
	for _, tc := range []struct {
		name, body string
		request    dto.Request
		format     types.RelayFormat
		inline     bool
	}{
		{"chat text resembling media", `{"messages":[{"role":"user","content":"data:image/png;base64,%s"}]}`, &dto.GeneralOpenAIRequest{}, types.RelayFormatOpenAI, false},
		{"responses text", `{"input":"%s"}`, &dto.OpenAIResponsesRequest{}, types.RelayFormatOpenAIResponses, false},
		{"chat image URL", `{"messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"https://example.test/%s","detail":"low"}}]}]}`, &dto.GeneralOpenAIRequest{}, types.RelayFormatOpenAI, false},
		{"chat inline image", `{"messages":[{"role":"user","content":[{"type":"text","text":"inspect"},{"type":"image_url","image_url":{"url":"data:image/png;base64,%s","detail":"low"}}]}]}`, &dto.GeneralOpenAIRequest{}, types.RelayFormatOpenAI, true},
		{"responses inline image", `{"input":[{"role":"user","content":[{"type":"input_text","text":"inspect"},{"type":"input_image","image_url":"data:image/png;base64,%s"}]}]}`, &dto.OpenAIResponsesRequest{}, types.RelayFormatOpenAIResponses, true},
		{"chat inline audio", `{"messages":[{"role":"user","content":[{"type":"input_audio","input_audio":{"data":"%s","format":"wav"}}]}]}`, &dto.GeneralOpenAIRequest{}, types.RelayFormatOpenAI, true},
		{"Claude inline image", `{"messages":[{"role":"user","content":[{"type":"image","source":{"type":"base64","media_type":"image/png","data":"%s"}}]}]}`, &dto.ClaudeRequest{}, types.RelayFormatClaude, true},
		{"Gemini inline image", `{"contents":[{"parts":[{"text":"inspect"},{"inlineData":{"mimeType":"image/png","data":"%s"}}]}]}`, &dto.GeminiChatRequest{}, types.RelayFormatGemini, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var smallReservation int
			for _, size := range []int{64, 32_768} {
				body := []byte(fmt.Sprintf(tc.body, strings.Repeat("a1B2", size/4)))
				require.NoError(t, common.Unmarshal(body, tc.request))
				c, info := promptBillingFixture(t, body, tc.request)
				info.RelayFormat = tc.format
				common.SetContextKey(c, constant.ContextKeyOriginalModel, "gpt-4o")
				exactMeta := tc.request.GetTokenCountMeta()
				inlineBytes := 0
				for _, file := range exactMeta.Files {
					if file == nil || file.Source == nil || file.Source.IsURL() {
						continue
					}
					rawData := file.Source.GetRawData()
					if _, payload, ok := strings.Cut(rawData, ";base64,"); ok {
						rawData = payload
					}
					inlineBytes += len(rawData)
				}
				reservation, meta, err := service.PrepareRequestTokenEstimate(c, info)
				require.NoError(t, err)
				exact, err := service.CountRequestToken(c, exactMeta, info)
				require.NoError(t, err)
				textMeta := *exactMeta
				textMeta.Files = nil
				textTokens, err := service.CountRequestToken(c, &textMeta, info)
				require.NoError(t, err)
				assert.Equal(t, len(body)-inlineBytes+3+exact-textTokens, reservation, "OpenAI BPE reserves one token per non-media byte")
				assert.GreaterOrEqual(t, reservation, exact)
				assert.Equal(t, exact, info.GetEstimatePromptTokens())
				assert.Empty(t, meta.CombineText)
				if size == 64 {
					smallReservation = reservation
				} else if tc.inline {
					assert.Equal(t, smallReservation, reservation, "inline bytes never grow the text hold")
				} else {
					assert.Greater(t, reservation, smallReservation, "text and URLs remain in the hold")
				}
			}
		})
	}

	t.Run("weighted estimator retains fourfold text bound", func(t *testing.T) {
		const modelName = "claude-sonnet-4-6"
		assert.NotEqual(t, tokenkit.FamilyOpenAI, tokenkit.ModelFamily(modelName))
		text := strings.Repeat("@", 128)
		weightedTextTokens := tokenkit.Count(modelName, text)
		assert.Greater(t, weightedTextTokens, len(text), "the weighted estimator can exceed one token per text byte")
		assert.LessOrEqual(t, weightedTextTokens, 4*len(text), "the fourfold text bound covers this weighted input")
		var firstReservation int
		for _, size := range []int{64, 32_768} {
			payload := strings.Repeat("a1B2", size/4)
			body := []byte(fmt.Sprintf(`{"messages":[{"role":"user","content":[{"type":"text","text":%q},{"type":"image_url","image_url":{"url":"data:image/png;base64,%s","detail":"low"}}]}]}`, text, payload))
			request := &dto.GeneralOpenAIRequest{}
			require.NoError(t, common.Unmarshal(body, request))
			inlineMediaBytes := 0
			for _, file := range request.GetTokenCountMeta().Files {
				if file == nil || file.Source == nil || file.Source.IsURL() {
					continue
				}
				rawData := file.Source.GetRawData()
				if _, payload, ok := strings.Cut(rawData, ";base64,"); ok {
					rawData = payload
				}
				inlineMediaBytes += len(rawData)
			}
			c, info := promptBillingFixture(t, body, request)
			common.SetContextKey(c, constant.ContextKeyOriginalModel, modelName)
			reservation, meta, err := service.PrepareRequestTokenEstimate(c, info)
			require.NoError(t, err)
			textMeta := *request.GetTokenCountMeta()
			textMeta.Files = nil
			textTokens, err := service.CountRequestToken(c, &textMeta, info)
			require.NoError(t, err)
			exact := info.GetEstimatePromptTokens()
			assert.GreaterOrEqual(t, textTokens, weightedTextTokens)
			assert.Equal(t, 4*(len(body)-inlineMediaBytes)+3+exact-textTokens, reservation,
				"weighted text keeps a four-token-per-byte hold while inline media is priced separately")
			assert.GreaterOrEqual(t, reservation, exact)
			assert.Empty(t, meta.CombineText)
			if firstReservation == 0 {
				firstReservation = reservation
			} else {
				assert.Equal(t, firstReservation, reservation, "the weighted bound excludes only inline media")
			}
		}
	})
}

func TestPrepareRequestTokenEstimateBoundsMalformedUTF8AndRepeatedText(t *testing.T) {
	previousCount, previousMedia := constant.CountToken, constant.GetMediaToken
	constant.CountToken, constant.GetMediaToken = true, false
	t.Cleanup(func() { constant.CountToken, constant.GetMediaToken = previousCount, previousMedia })
	invalidText := string([]byte{0xff, 0xfe, 0x80})
	for _, tc := range []struct {
		name    string
		body    []byte
		request *dto.GeneralOpenAIRequest
	}{
		{
			name:    "invalid UTF-8",
			body:    []byte(`{"model":"gpt-4o","messages":[{"role":"user","content":"` + invalidText + `"}]}`),
			request: &dto.GeneralOpenAIRequest{Messages: []dto.Message{{Role: "user", Content: invalidText}}},
		},
		{
			name: "repeated message fields",
			body: []byte(`{"model":"gpt-4o","messages":[{"role":"user","content":"first repeated prompt field"},{"role":"assistant","content":"second repeated prompt field"},{"role":"user","content":"third repeated prompt field"}]}`),
			request: &dto.GeneralOpenAIRequest{Messages: []dto.Message{
				{Role: "user", Content: "first repeated prompt field"},
				{Role: "assistant", Content: "second repeated prompt field"},
				{Role: "user", Content: "third repeated prompt field"},
			}},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, info := promptBillingFixture(t, tc.body, tc.request)
			common.SetContextKey(c, constant.ContextKeyOriginalModel, "")
			reservation, _, err := service.PrepareRequestTokenEstimate(c, info)
			require.NoError(t, err)
			exact, err := service.CountRequestToken(c, tc.request.GetTokenCountMeta(), info)
			require.NoError(t, err)
			assert.Equal(t, 4*len(tc.body)+3, reservation, "invalid UTF-8 replacement and every repeated message field keep the safety margin")
			assert.GreaterOrEqual(t, reservation, exact)
		})
	}
}

func TestPrepareRequestBillingRejectsInvalidPromptBounds(t *testing.T) {
	previous := constant.CountToken
	constant.CountToken = true
	t.Cleanup(func() { constant.CountToken = previous })
	for _, size := range []int64{-1, math.MaxInt64} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			c, info := promptBillingFixture(t, []byte(`{"messages":[]}`), &dto.GeneralOpenAIRequest{})
			storage, err := common.GetBodyStorage(c)
			require.NoError(t, err)
			c.Set(common.KeyBodyStorage, sizedPromptStorage{BodyStorage: storage, size: size})
			_, _, err = service.PrepareRequestTokenEstimate(c, info)
			require.Error(t, err)
			assert.Zero(t, info.GetEstimatePromptTokens())
		})
	}
	for _, meta := range []*types.TokenCountMeta{{MaxTokens: -1}, {MessagesCount: -1}, {ToolsCount: -1}, {NameCount: -1}} {
		c, info := promptBillingFixture(t, []byte(`{"messages":[]}`), &invalidPromptMetadata{meta: meta})
		_, _, err := service.PrepareRequestTokenEstimate(c, info)
		require.Error(t, err)
		assert.Zero(t, info.GetEstimatePromptTokens())
	}
}

func TestPrepareRequestBillingStreamUsageAvoidsPromptFallback(t *testing.T) {
	configurePromptBillingFixture(t)
	previous := constant.CountToken
	constant.CountToken = true
	t.Cleanup(func() { constant.CountToken = previous })
	body := []byte(`{"model":"gpt-4o","messages":[{"role":"user","content":"inspect the repository"}]}`)
	for _, target := range []types.RelayFormat{types.RelayFormatClaude, types.RelayFormatGemini} {
		t.Run(string(target), func(t *testing.T) {
			request := &countedPromptRequest{}
			require.NoError(t, common.Unmarshal(body, &request.GeneralOpenAIRequest))
			c, info := promptBillingFixture(t, body, request)
			require.Nil(t, PrepareRequestBilling(c, info))
			info.IsStream = true
			info.RelayFormat = target
			info.FinalRequestRelayFormat = types.RelayFormatOpenAI
			info.SendResponseCount = 1
			chunk := &dto.ChatCompletionsStreamResponse{Id: "chat-lazy", Model: "gpt-4o"}
			require.NoError(t, common.UnmarshalJsonStr(`{"id":"chat-lazy","model":"gpt-4o","choices":[{"index":0,"delta":{"role":"assistant","content":"hello"}}]}`, chunk))
			converted, err := service.ConvertStreamResponse(c, info, target, chunk)
			require.NoError(t, err)
			require.NotNil(t, converted)
			assert.Zero(t, request.counts, "initial framing cannot count a long prompt")
			chunk.Usage = &dto.Usage{PromptTokens: 20, CompletionTokens: 2, TotalTokens: 22}
			_, err = service.ConvertStreamResponse(c, info, target, chunk)
			require.NoError(t, err)
			assert.Zero(t, request.counts, "native usage keeps the prompt counter unused")
		})
	}
}

type validatedEmbeddingBody struct{ common.BodyStorage }

func (validatedEmbeddingBody) Bytes() ([]byte, error)            { return nil, common.ErrStorageClosed }
func (validatedEmbeddingBody) NewReader() (io.ReadCloser, error) { return nil, common.ErrStorageClosed }

func TestGeminiEmbeddingRetryWithoutReopeningBody(t *testing.T) {
	service.InitHttpClient()
	testutil.UseInactiveChannelBudget(t)
	const item = `{"model":"embedding-client","content":{"parts":[{"text":"first"}]},"outputDimensionality":128}`
	for _, tc := range []struct{ action, body string }{
		{"embedContent", item},
		{"batchEmbedContents", `{"requests":[` + item + `,{"model":"embedding-client","content":{"parts":[{"text":"second"}]}}]}`},
	} {
		t.Run(tc.action, func(t *testing.T) {
			type attempt struct{ path, header, body string }
			received := make(chan attempt, 2)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				data, err := io.ReadAll(r.Body)
				assert.NoError(t, err)
				received <- attempt{r.URL.Path, r.Header.Get("X-Fixture"), string(data)}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusTeapot)
				_, _ = io.WriteString(w, `{"error":{"message":"fixture failure"}}`)
			}))
			t.Cleanup(server.Close)
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1beta/models/embedding-client:"+tc.action, strings.NewReader(tc.body))
			c.Request.Header.Set("Content-Type", "application/json")
			t.Cleanup(func() { common.CleanupBodyStorage(c) })
			common.SetContextKey(c, constant.ContextKeyOriginalModel, "embedding-client")
			common.SetContextKey(c, constant.ContextKeyChannelType, constant.ChannelTypeGemini)
			common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, server.URL)
			common.SetContextKey(c, constant.ContextKeyChannelKey, "fixture-key")
			request, err := helper.GetAndValidateRequest(c, types.RelayFormatGemini)
			require.NoError(t, err)
			info := relaycommon.GenRelayInfoGemini(c, request)
			storage, err := common.GetBodyStorage(c)
			require.NoError(t, err)
			c.Set(common.KeyBodyStorage, validatedEmbeddingBody{storage})
			for _, model := range []string{"embedding-one", "embedding-two"} {
				c.Set("model_mapping", `{"embedding-client":"`+model+`"}`)
				common.SetContextKey(c, constant.ContextKeyChannelHeaderOverride, map[string]any{"X-Fixture": model})
				common.SetContextKey(c, constant.ContextKeyChannelParamOverride, map[string]any{"operations": []any{map[string]any{"path": "fixture", "mode": "set", "value": model}}})
				apiErr := GeminiEmbeddingHandler(c, info)
				require.NotNil(t, apiErr)
				require.Equal(t, http.StatusTeapot, apiErr.StatusCode, apiErr.Error())
				require.Len(t, received, 1)
				got := <-received
				assert.True(t, strings.HasSuffix(got.path, "/models/"+model+":"+tc.action), got.path)
				assert.Equal(t, model, got.header)
				want := strings.ReplaceAll(tc.body, "embedding-client", "models/"+model)
				assert.JSONEq(t, `{"fixture":"`+model+`",`+want[1:], got.body)
				original, err := common.Marshal(request)
				require.NoError(t, err)
				assert.JSONEq(t, tc.body, string(original))
			}
		})
	}
}
