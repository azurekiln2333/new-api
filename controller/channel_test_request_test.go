package controller

import (
	"context"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/pkg/lmfp"
	"github.com/QuantumNous/new-api/relay/channel"
	"github.com/QuantumNous/new-api/relay/channel/ali"
	"github.com/QuantumNous/new-api/relay/channel/cloudflare"
	"github.com/QuantumNous/new-api/relay/channel/openai"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/setting/request_plugin_setting"
	hosttypes "github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"gorm.io/gorm"
)

func convertChatCompatibilityRequest(t *testing.T, request *dto.GeneralOpenAIRequest, channelType int, mapping map[string]string) []byte {
	t.Helper()
	oldMode := gin.Mode()
	gin.SetMode(gin.TestMode)
	t.Cleanup(func() { gin.SetMode(oldMode) })
	settings := model_setting.GetGlobalSettings()
	oldPassThrough, oldBlacklist := settings.PassThroughRequestEnabled, settings.ThinkingModelBlacklist
	oldEffortTailModels := settings.EffortTailModelIDs
	settings.PassThroughRequestEnabled = false
	settings.ThinkingModelBlacklist = nil
	settings.EffortTailModelIDs = []string{"gpt-5.1-codex-max"}
	t.Cleanup(func() {
		settings.PassThroughRequestEnabled = oldPassThrough
		settings.ThinkingModelBlacklist = oldBlacklist
		settings.EffortTailModelIDs = oldEffortTailModels
	})

	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/v1/chat/completions", nil)
	if mapping != nil {
		encoded, err := common.Marshal(mapping)
		require.NoError(t, err)
		c.Set("model_mapping", string(encoded))
	}
	info := &relaycommon.RelayInfo{
		OriginModelName: request.Model,
		Request:         request,
		RelayFormat:     types.RelayFormatOpenAI,
		IsStream:        request.IsStream(nil),
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelType:          channelType,
			UpstreamModelName:    request.Model,
			SupportStreamOptions: true,
		},
	}
	require.NoError(t, helper.ModelMappedHelper(c, info, request))
	require.NoError(t, helper.ApplyReasoningModelSuffix(c, info, request))
	var converted any
	var err error
	if channelType == constant.ChannelTypeAli {
		converted, err = (&ali.Adaptor{}).ConvertOpenAIRequest(c, info, request)
	} else {
		converted, err = (&openai.Adaptor{}).ConvertOpenAIRequest(c, info, request)
	}
	require.NoError(t, err)
	encoded, err := common.Marshal(converted)
	require.NoError(t, err)
	return encoded
}

func TestChannelTestOpenAIChatCompatibility(t *testing.T) {
	for _, tt := range []struct {
		name        string
		model       string
		upstream    string
		endpoint    string
		channelType int
		stream      bool
		wantLimit   string
	}{
		{name: "GPT6 automatic", model: "gpt-6-astra", upstream: "gpt-6-astra", channelType: constant.ChannelTypeOpenAI, wantLimit: "max_completion_tokens"},
		{name: "GPT6 explicit Azure stream", model: "gpt-6-astra", upstream: "gpt-6-astra", endpoint: string(constant.EndpointTypeOpenAI), channelType: constant.ChannelTypeAzure, stream: true, wantLimit: "max_completion_tokens"},
		{name: "GPT6 sol", model: "gpt-6-sol", upstream: "gpt-6-sol", channelType: constant.ChannelTypeOpenAI, wantLimit: "max_completion_tokens"},
		{name: "GPT6 luna", model: "gpt-6-luna", upstream: "gpt-6-luna", channelType: constant.ChannelTypeOpenAI, wantLimit: "max_completion_tokens"},
		{name: "GPT6.1 sol", model: "gpt-6.1-sol", upstream: "gpt-6.1-sol", channelType: constant.ChannelTypeOpenAI, wantLimit: "max_completion_tokens"},
		{name: "GPT6.1 terra", model: "gpt-6.1-terra", upstream: "gpt-6.1-terra", channelType: constant.ChannelTypeOpenAI, wantLimit: "max_completion_tokens"},
		{name: "alias maps to GPT6", model: "customer-model", upstream: "gpt-6-astra", channelType: constant.ChannelTypeOpenAI, wantLimit: "max_completion_tokens"},
		{name: "GPT5 alias maps to Qwen", model: "gpt-5.6-luna", upstream: "qwen-turbo", channelType: constant.ChannelTypeAli, wantLimit: "max_tokens"},
		{name: "GPT5 stream", model: "gpt-5.6-luna", upstream: "gpt-5.6-luna", channelType: constant.ChannelTypeOpenAI, stream: true, wantLimit: "max_completion_tokens"},
		{name: "GPT4 explicit", model: "gpt-4.1", upstream: "gpt-4.1", endpoint: string(constant.EndpointTypeOpenAI), channelType: constant.ChannelTypeOpenAI, wantLimit: "max_tokens"},
		{name: "o series", model: "o3-mini", upstream: "o3-mini", channelType: constant.ChannelTypeAzure, wantLimit: "max_completion_tokens"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			endpoint := constant.EndpointType(tt.endpoint)
			if endpoint == "" {
				endpoint = constant.EndpointTypeOpenAI
			}
			request, ok := buildTestRequest(tt.model, endpoint, tt.endpoint == "", tt.stream, nil).(*dto.GeneralOpenAIRequest)
			require.True(t, ok)
			encoded := convertChatCompatibilityRequest(t, request, tt.channelType, map[string]string{tt.model: tt.upstream})
			want := map[string]any{
				"model":      tt.upstream,
				"messages":   []dto.Message{{Role: "user", Content: "hi"}},
				"stream":     tt.stream,
				tt.wantLimit: 16,
			}
			if tt.stream {
				want["stream_options"] = map[string]any{"include_usage": true}
			}
			wantJSON, err := common.Marshal(want)
			require.NoError(t, err)
			assert.JSONEq(t, string(wantJSON), string(encoded))
		})
	}
}

func TestOpenAIChatSamplingCompatibility(t *testing.T) {
	const sampling = `{"temperature":0.2,"top_p":0.8,"logprobs":true,"top_logprobs":5}`
	for _, tt := range []struct {
		name       string
		model      string
		effort     string
		reasoning  string
		mapping    map[string]string
		zeroValues bool
		wantModel  string
		wantEffort string
		wantRole   string
		wantParams string
	}{
		{name: "GPT5.1 explicit none", model: "gpt-5.1", effort: "none", wantEffort: "none", wantRole: "developer", wantParams: sampling},
		{name: "GPT5.2 default none", model: "gpt-5.2", wantRole: "developer", wantParams: sampling},
		{name: "GPT5.2 dated snapshot", model: "gpt-5.2-2025-12-11", wantRole: "developer", wantParams: sampling},
		{name: "GPT5.4 reasoning", model: "gpt-5.4", effort: "high", wantEffort: "high", wantRole: "developer", wantParams: `{}`},
		{name: "GPT5.4 snapshot none", model: "gpt-5.4-2026-03-05", effort: "none", wantEffort: "none", wantRole: "developer", wantParams: sampling},
		{name: "explicit zero values", model: "gpt-5.4", effort: "none", zeroValues: true, wantEffort: "none", wantRole: "developer", wantParams: `{"temperature":0,"top_p":0,"logprobs":false}`},
		{name: "GPT5 original", model: "gpt-5", wantRole: "developer", wantParams: `{}`},
		{name: "GPT5.6 existing policy", model: "gpt-5.6-luna", wantRole: "developer", wantParams: `{}`},
		{name: "pro variant", model: "gpt-5.2-pro-2025-12-11", wantRole: "developer", wantParams: `{}`},
		{name: "chat variant", model: "gpt-5.2-chat-latest", wantRole: "developer", wantParams: `{}`},
		{name: "codex model name keeps max", model: "gpt-5.1-codex-max", wantRole: "developer", wantParams: `{}`},
		{name: "GPT6", model: "gpt-6-astra", wantRole: "developer", wantParams: `{}`},
		{name: "GPT6 snapshot", model: "gpt-6-astra-2026-09-03", wantRole: "developer", wantParams: `{}`},
		{name: "GPT6 effort suffix", model: "gpt-6-astra-high", wantModel: "gpt-6-astra", wantEffort: "high", wantRole: "developer", wantParams: `{}`},
		{name: "GPT6 sol none keeps sampling", model: "gpt-6-sol", wantRole: "developer", wantParams: sampling},
		{name: "GPT6 luna effort drops sampling", model: "gpt-6-luna-high", wantModel: "gpt-6-luna", wantEffort: "high", wantRole: "developer", wantParams: `{}`},
		{name: "GPT6.1 sol drops sampling", model: "gpt-6.1-sol", wantRole: "developer", wantParams: `{}`},
		{name: "GPT6.1 terra default drops sampling", model: "gpt-6.1-terra", wantRole: "developer", wantParams: `{}`},
		{name: "GPT6.1 terra none keeps sampling", model: "gpt-6.1-terra", effort: "none", wantEffort: "none", wantRole: "developer", wantParams: sampling},
		{name: "none effort suffix", model: "gpt-5.2-none", wantModel: "gpt-5.2", wantEffort: "none", wantRole: "developer", wantParams: sampling},
		{name: "modifier overrides explicit effort", model: "gpt-5.2@thinking:off", effort: "high", wantModel: "gpt-5.2", wantEffort: "none", wantRole: "developer", wantParams: sampling},
		{name: "mapped modifier wins", model: "customer-model@thinking:off", mapping: map[string]string{"customer-model": "gpt-5.2@effort:high"}, wantModel: "gpt-5.2", wantEffort: "high", wantRole: "developer", wantParams: `{}`},
		{name: "nested reasoning disabled", model: "gpt-5.2", reasoning: `{"enabled":false}`, wantEffort: "none", wantRole: "developer", wantParams: sampling},
		{name: "o1 mini role exception", model: "o1-mini", wantRole: "system", wantParams: `{"top_p":0.8,"logprobs":true,"top_logprobs":5}`},
		{name: "GPT4 unchanged", model: "gpt-4.1", wantRole: "system", wantParams: sampling},
		{name: "future model unchanged", model: "gpt-7", wantRole: "system", wantParams: sampling},
	} {
		t.Run(tt.name, func(t *testing.T) {
			request := &dto.GeneralOpenAIRequest{
				Model: tt.model,
				Messages: []dto.Message{
					{Role: "system", Content: "first instruction"},
					{Role: "system", Content: "second instruction"},
					{Role: "user", Content: "hi"},
				},
				ReasoningEffort: tt.effort,
			}
			require.NoError(t, common.UnmarshalJsonStr(sampling, request))
			if tt.reasoning != "" {
				request.Reasoning = []byte(tt.reasoning)
			}
			if tt.zeroValues {
				request.Temperature = lo.ToPtr(0.0)
				request.TopP = lo.ToPtr(0.0)
				request.LogProbs = lo.ToPtr(false)
				request.TopLogProbs = nil
			}
			encoded := convertChatCompatibilityRequest(t, request, constant.ChannelTypeOpenAI, tt.mapping)
			var want map[string]any
			require.NoError(t, common.UnmarshalJsonStr(tt.wantParams, &want))
			want["model"] = tt.model
			if tt.wantModel != "" {
				want["model"] = tt.wantModel
			}
			want["messages"] = []dto.Message{
				{Role: tt.wantRole, Content: "first instruction"},
				{Role: "system", Content: "second instruction"},
				{Role: "user", Content: "hi"},
			}
			if tt.wantEffort != "" {
				want["reasoning_effort"] = tt.wantEffort
			}
			wantJSON, err := common.Marshal(want)
			require.NoError(t, err)
			assert.JSONEq(t, string(wantJSON), string(encoded))
		})
	}
}

func TestOpenAIChatTokenLimitCompatibility(t *testing.T) {
	for _, modelName := range []string{"gpt-5", "o3-mini", "gpt-6-astra"} {
		for _, tt := range []struct {
			name  string
			input string
			want  string
		}{
			{name: "omitted", input: `{}`, want: `{}`},
			{name: "legacy only", input: `{"max_tokens":100}`, want: `{"max_completion_tokens":100}`},
			{name: "completion only", input: `{"max_completion_tokens":50}`, want: `{"max_completion_tokens":50}`},
			{name: "both positive stay present", input: `{"max_tokens":100,"max_completion_tokens":50}`, want: `{"max_tokens":100,"max_completion_tokens":50}`},
			{name: "zero completion falls back", input: `{"max_tokens":100,"max_completion_tokens":0}`, want: `{"max_completion_tokens":100}`},
			{name: "legacy zero stays present", input: `{"max_tokens":0}`, want: `{"max_tokens":0}`},
			{name: "completion zero stays present", input: `{"max_completion_tokens":0}`, want: `{"max_completion_tokens":0}`},
			{name: "both zero stay present", input: `{"max_tokens":0,"max_completion_tokens":0}`, want: `{"max_tokens":0,"max_completion_tokens":0}`},
		} {
			t.Run(modelName+"/"+tt.name, func(t *testing.T) {
				request := &dto.GeneralOpenAIRequest{Model: modelName, Messages: []dto.Message{{Role: "user", Content: "hi"}}}
				require.NoError(t, common.UnmarshalJsonStr(tt.input, request))
				encoded := convertChatCompatibilityRequest(t, request, constant.ChannelTypeOpenAI, nil)
				want := dto.GeneralOpenAIRequest{Model: modelName, Messages: []dto.Message{{Role: "user", Content: "hi"}}}
				require.NoError(t, common.UnmarshalJsonStr(tt.want, &want))
				wantJSON, err := common.Marshal(want)
				require.NoError(t, err)
				assert.JSONEq(t, string(wantJSON), string(encoded))
			})
		}
	}
}

func TestDirectOpenAIResponsesKeepsExistingParameters(t *testing.T) {
	const body = `{"model":"gpt-6-astra","input":"hi","max_output_tokens":100,"temperature":0.2,"top_p":0.8,"top_logprobs":5,"include":["message.output_text.logprobs"],"reasoning":{"effort":"high"}}`
	var request dto.OpenAIResponsesRequest
	require.NoError(t, common.UnmarshalJsonStr(body, &request))
	info := &relaycommon.RelayInfo{
		OriginModelName: "gpt-6-astra",
		RelayFormat:     types.RelayFormatOpenAIResponses,
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelType:       constant.ChannelTypeOpenAI,
			UpstreamModelName: "gpt-6-astra",
		},
	}
	converted, err := (&openai.Adaptor{}).ConvertOpenAIResponsesRequest(nil, info, request)
	require.NoError(t, err)
	encoded, err := common.Marshal(converted)
	require.NoError(t, err)
	assert.JSONEq(t, body, string(encoded))
}

func TestCloudflareEmbeddingResponseCompatibility(t *testing.T) {
	tests := []struct {
		name        string
		body        string
		forceFormat bool
		wantTokens  int
	}{
		{
			name:       "single embedding preserves upstream usage",
			body:       `{"object":"list","data":[{"object":"embedding","index":0,"embedding":[0.1,-0.2]}],"model":"@cf/baai/bge-large-en-v1.5","usage":{"prompt_tokens":8,"total_tokens":8}}`,
			wantTokens: 8,
		},
		{
			name:        "batch embeddings survive force format",
			body:        `{"object":"list","data":[{"object":"embedding","index":0,"embedding":[0.1,-0.2]},{"object":"embedding","index":1,"embedding":[0.3,0.4]}],"model":"@cf/baai/bge-large-en-v1.5","usage":{"prompt_tokens":16,"total_tokens":16},"extra":"preserved"}`,
			forceFormat: true,
			wantTokens:  16,
		},
		{
			name:       "base64 embedding is forwarded unchanged",
			body:       `{"object":"list","data":[{"object":"embedding","index":0,"embedding":"zczMPc3MTL4="}],"model":"@cf/baai/bge-large-en-v1.5","usage":{"prompt_tokens":5,"total_tokens":5}}`,
			wantTokens: 5,
		},
		{
			name:        "missing usage falls back to input estimate",
			body:        `{"object":"list","data":[{"object":"embedding","index":0,"embedding":[0.1,-0.2]}],"model":"@cf/baai/bge-large-en-v1.5"}`,
			forceFormat: true,
			wantTokens:  99,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/embeddings", nil)
			info := &relaycommon.RelayInfo{
				RelayMode:   relayconstant.RelayModeEmbeddings,
				RelayFormat: types.RelayFormatEmbedding,
				ChannelMeta: &relaycommon.ChannelMeta{
					ChannelType:       constant.ChannelCloudflare,
					UpstreamModelName: "@cf/baai/bge-large-en-v1.5",
					ChannelSetting:    dto.ChannelSettings{ForceFormat: tt.forceFormat},
				},
			}
			info.SetEstimatePromptTokens(99)
			resp := &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(tt.body)),
			}

			usage, apiErr := (&cloudflare.Adaptor{}).DoResponse(c, resp, info)
			require.Nil(t, apiErr)
			require.IsType(t, &dto.Usage{}, usage)
			assert.Equal(t, &dto.Usage{PromptTokens: tt.wantTokens, TotalTokens: tt.wantTokens}, usage)
			assert.Equal(t, http.StatusOK, w.Code)
			assert.Equal(t, "application/json", w.Header().Get("Content-Type"))
			assert.JSONEq(t, tt.body, w.Body.String())
		})
	}
}

func TestFingerprintReplyText(t *testing.T) {
	for _, tt := range []struct {
		name     string
		endpoint string
		body     string
		want     string
		wantErr  bool
	}{
		{
			name:     "chat completions",
			endpoint: "openai",
			body:     `{"choices":[{"message":{"role":"assistant","content":" 12 34 56 "}}]}`,
			want:     "12 34 56",
		},
		{
			name:     "responses output text",
			endpoint: "openai-response",
			body:     `{"output_text":"12 34"}`,
			want:     "12 34",
		},
		{
			name:     "responses output parts",
			endpoint: "openai-response",
			body:     `{"output":[{"content":[{"type":"output_text","text":"12"},{"type":"output_text","text":"34"}]}]}`,
			want:     "12\n34",
		},
		{
			name:     "anthropic text block",
			endpoint: "anthropic",
			body:     `{"content":[{"type":"thinking","thinking":"hmm"},{"type":"text","text":"12 34"}]}`,
			want:     "12 34",
		},
		{
			name:     "gemini parts",
			endpoint: "gemini",
			body:     `{"candidates":[{"content":{"parts":[{"text":"12 "},{"text":"34"}]}}]}`,
			want:     "12 \n34",
		},
		{
			name: "anthropic all text blocks only", endpoint: "anthropic",
			body: `{"content":[{"type":"thinking","text":"999"},{"type":"text","text":"12"},{"type":"text","text":"34"}]}`,
			want: "12\n34",
		},
		{
			name: "gemini excludes thoughts", endpoint: "gemini",
			body: `{"candidates":[{"content":{"parts":[{"thought":true,"text":"999"},{"text":"12"},{"text":"34"}]}}]}`,
			want: "12\n34",
		},
		{
			name: "chat text blocks", endpoint: "openai",
			body: `{"choices":[{"message":{"content":[{"type":"text","text":"12"},{"type":"image_url","text":"999"},{"type":"text","text":"34"}]}}]}`,
			want: "12\n34",
		},
		{
			name:     "empty reply is an error",
			endpoint: "openai",
			body:     `{"choices":[{"message":{"role":"assistant","content":""}}]}`,
			wantErr:  true,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			text, err := fingerprintReplyText([]byte(tt.body), tt.endpoint)
			if tt.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, text)
		})
	}
}

// The recorder sits immediately below the probe's final wire guard; it observes
// the exact bytes an adaptor would send after channel parameter overrides.
type fingerprintRequestRecorder struct {
	channel.Adaptor
	body []byte
}

func (recorder *fingerprintRequestRecorder) DoRequest(_ *gin.Context, _ *relaycommon.RelayInfo, body io.Reader) (any, error) {
	var err error
	recorder.body, err = io.ReadAll(body)
	return nil, err
}

func TestFingerprintWireOutputBudget(t *testing.T) {
	for _, tc := range []struct {
		name                  string
		apiType               int
		format                types.RelayFormat
		body, path, countPath string
		want                  uint64
		wantErr               bool
	}{
		{name: "chat override", apiType: constant.APITypeOpenAI, format: types.RelayFormatOpenAI, body: `{"max_tokens":9000,"n":8}`, path: "max_tokens", countPath: "n", want: 300},
		{name: "reasoning override", apiType: constant.APITypeOpenAI, format: types.RelayFormatOpenAI, body: `{"max_tokens":9000,"max_completion_tokens":8000}`, path: "max_completion_tokens", countPath: "n", want: 300},
		{name: "responses override", apiType: constant.APITypeOpenAI, format: types.RelayFormatOpenAIResponses, body: `{"max_output_tokens":9000}`, path: "max_output_tokens", want: 300},
		{name: "anthropic smaller limit", apiType: constant.APITypeAnthropic, format: types.RelayFormatClaude, body: `{"max_tokens":100}`, path: "max_tokens", want: 100},
		{name: "gemini override", apiType: constant.APITypeGemini, format: types.RelayFormatGemini, body: `{"generationConfig":{"maxOutputTokens":9000,"candidateCount":8}}`, path: "generationConfig.maxOutputTokens", countPath: "generationConfig.candidateCount", want: 300},
		{name: "gemini null config", apiType: constant.APITypeGemini, format: types.RelayFormatGemini, body: `{"generationConfig":null}`, path: "generationConfig.maxOutputTokens", countPath: "generationConfig.candidateCount", want: 300},
		{name: "missing output limit", apiType: constant.APITypeNewAPI, format: types.RelayFormatOpenAIResponses, body: `{}`, path: "max_output_tokens", want: 300},
		{name: "codex cannot enforce", apiType: constant.APITypeCodex, format: types.RelayFormatOpenAIResponses, body: `{}`, wantErr: true},
		{name: "malformed limit", apiType: constant.APITypeOpenAI, format: types.RelayFormatOpenAI, body: `{"max_tokens":-1}`, wantErr: true},
		{name: "hosted tools forbidden", apiType: constant.APITypeOpenAI, format: types.RelayFormatOpenAIResponses, body: `{"tools":[{"type":"web_search"}]}`, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			recorder := &fingerprintRequestRecorder{}
			adaptor := &fingerprintBoundedAdaptor{Adaptor: recorder, maxOutputTokens: 300}
			info := &relaycommon.RelayInfo{RelayFormat: tc.format, ChannelMeta: &relaycommon.ChannelMeta{ApiType: tc.apiType}}
			var body map[string]any
			require.NoError(t, common.UnmarshalJsonStr(tc.body, &body))
			switch tc.format {
			case types.RelayFormatOpenAIResponses:
				body["input"] = "bounded challenge"
			case types.RelayFormatGemini:
				body["contents"] = []any{map[string]any{"role": "user", "parts": []any{map[string]any{"text": "bounded challenge"}}}}
			default:
				body["messages"] = []any{map[string]any{"role": "user", "content": "bounded challenge"}}
			}
			encoded, err := common.Marshal(body)
			require.NoError(t, err)
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			ctx := context.WithValue(t.Context(), channelTestPromptKey, testPrompt{Prompt: "bounded challenge", MaxTokens: 300})
			c.Request = httptest.NewRequestWithContext(ctx, http.MethodPost, "/", nil)
			_, err = adaptor.DoRequest(c, info, strings.NewReader(string(encoded)))
			if tc.wantErr {
				require.Error(t, err)
				assert.Empty(t, recorder.body, "unsupported requests never reach the upstream")
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, gjson.GetBytes(recorder.body, tc.path).Uint())
			if tc.countPath != "" {
				assert.EqualValues(t, 1, gjson.GetBytes(recorder.body, tc.countPath).Int())
			}
			if tc.path == "max_completion_tokens" {
				assert.False(t, gjson.GetBytes(recorder.body, "max_tokens").Exists())
			}
		})
	}
}

func TestFingerprintWirePromptIdentity(t *testing.T) {
	for _, tc := range []struct {
		name    string
		format  types.RelayFormat
		body    string
		wantErr bool
	}{
		{name: "Chat plain text", format: types.RelayFormatOpenAI, body: `{"messages":[{"role":"user","content":"exact challenge"}],"temperature":0.2}`},
		{name: "Chat one text block", format: types.RelayFormatOpenAI, body: `{"messages":[{"role":"user","content":[{"type":"text","text":"exact challenge"}]}]}`},
		{name: "Responses string", format: types.RelayFormatOpenAIResponses, body: `{"input":"exact challenge"}`},
		{name: "Responses converted user", format: types.RelayFormatOpenAIResponses, body: `{"input":[{"role":"user","content":"exact challenge"}]}`},
		{name: "Responses input text block", format: types.RelayFormatOpenAIResponses, body: `{"input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"exact challenge"}]}]}`},
		{name: "Messages plain text", format: types.RelayFormatClaude, body: `{"messages":[{"role":"user","content":"exact challenge"}]}`},
		{name: "Messages converted text block", format: types.RelayFormatClaude, body: `{"messages":[{"role":"user","content":[{"type":"text","text":"exact challenge"}]}]}`},
		{name: "Messages adaptive effort", format: types.RelayFormatClaude, body: `{"messages":[{"role":"user","content":"exact challenge"}],"thinking":{"type":"adaptive"},"output_config":{"effort":"high"}}`},
		{name: "Gemini text part", format: types.RelayFormatGemini, body: `{"contents":[{"role":"user","parts":[{"text":"exact challenge"}]}],"generationConfig":{"maxOutputTokens":9000,"thinkingConfig":{"thinkingBudget":128}}}`},
		{name: "Gemini safety controls", format: types.RelayFormatGemini, body: `{"contents":[{"role":"user","parts":[{"text":"exact challenge"}]}],"safetySettings":[{"category":"HARM_CATEGORY_HARASSMENT","threshold":"OFF"}]}`},
		{name: "changed text", format: types.RelayFormatOpenAI, body: `{"messages":[{"role":"user","content":"different challenge"}]}`, wantErr: true},
		{name: "removed text", format: types.RelayFormatOpenAI, body: `{}`, wantErr: true},
		{name: "prepended system", format: types.RelayFormatOpenAI, body: `{"messages":[{"role":"system","content":"hidden instruction"},{"role":"user","content":"exact challenge"}]}`, wantErr: true},
		{name: "additional user message", format: types.RelayFormatClaude, body: `{"messages":[{"role":"user","content":"exact challenge"},{"role":"user","content":"extra text"}]}`, wantErr: true},
		{name: "message extension", format: types.RelayFormatOpenAI, body: `{"messages":[{"role":"user","content":"exact challenge","reasoning_content":"hidden instruction"}]}`, wantErr: true},
		{name: "content extension", format: types.RelayFormatClaude, body: `{"messages":[{"role":"user","content":[{"type":"text","text":"exact challenge","content":"hidden instruction"}]}]}`, wantErr: true},
		{name: "Responses instructions", format: types.RelayFormatOpenAIResponses, body: `{"input":"exact challenge","instructions":"hidden instruction"}`, wantErr: true},
		{name: "Responses history", format: types.RelayFormatOpenAIResponses, body: `{"input":"exact challenge","previous_response_id":"previous-response"}`, wantErr: true},
		{name: "Responses template", format: types.RelayFormatOpenAIResponses, body: `{"input":"exact challenge","prompt":{"id":"template"}}`, wantErr: true},
		{name: "Responses context in reasoning", format: types.RelayFormatOpenAIResponses, body: `{"input":"exact challenge","reasoning":{"effort":"high","context":"hidden instruction"}}`, wantErr: true},
		{name: "Messages system", format: types.RelayFormatClaude, body: `{"messages":[{"role":"user","content":"exact challenge"}],"system":"hidden instruction"}`, wantErr: true},
		{name: "Messages output schema instruction", format: types.RelayFormatClaude, body: `{"messages":[{"role":"user","content":"exact challenge"}],"output_config":{"effort":"high","format":{"description":"hidden instruction"}}}`, wantErr: true},
		{name: "provider extension", format: types.RelayFormatOpenAI, body: `{"messages":[{"role":"user","content":"exact challenge"}],"extra_body":{"system":"hidden instruction"}}`, wantErr: true},
		{name: "Gemini system", format: types.RelayFormatGemini, body: `{"contents":[{"role":"user","parts":[{"text":"exact challenge"}]}],"systemInstruction":{"parts":[{"text":"hidden instruction"}]}}`, wantErr: true},
		{name: "Gemini system alias", format: types.RelayFormatGemini, body: `{"contents":[{"role":"user","parts":[{"text":"exact challenge"}]}],"system_instruction":{"parts":[{"text":"hidden instruction"}]}}`, wantErr: true},
		{name: "Gemini cached history", format: types.RelayFormatGemini, body: `{"contents":[{"role":"user","parts":[{"text":"exact challenge"}]}],"cachedContent":"prior-context"}`, wantErr: true},
		{name: "Gemini schema instruction", format: types.RelayFormatGemini, body: `{"contents":[{"role":"user","parts":[{"text":"exact challenge"}]}],"generationConfig":{"responseSchema":{"description":"hidden instruction"}}}`, wantErr: true},
		{name: "Gemini safety text", format: types.RelayFormatGemini, body: `{"contents":[{"role":"user","parts":[{"text":"exact challenge"}]}],"safetySettings":[{"category":"HARM_CATEGORY_HARASSMENT","threshold":"hidden instruction"}]}`, wantErr: true},
		{name: "Gemini safety extension", format: types.RelayFormatGemini, body: `{"contents":[{"role":"user","parts":[{"text":"exact challenge"}]}],"safetySettings":[{"category":"HARM_CATEGORY_HARASSMENT","threshold":"OFF","instructions":"hidden instruction"}]}`, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			recorder := &fingerprintRequestRecorder{}
			adaptor := &fingerprintBoundedAdaptor{Adaptor: recorder, maxOutputTokens: 300}
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			ctx := context.WithValue(t.Context(), channelTestPromptKey, testPrompt{Prompt: "exact challenge", MaxTokens: 300})
			c.Request = httptest.NewRequestWithContext(ctx, http.MethodPost, "/", nil)
			info := &relaycommon.RelayInfo{RelayFormat: tc.format, ChannelMeta: &relaycommon.ChannelMeta{ApiType: constant.APITypeNewAPI}}
			_, err := adaptor.DoRequest(c, info, strings.NewReader(tc.body))
			if tc.wantErr {
				require.ErrorIs(t, err, errFingerprintWirePromptChanged)
				var apiErr *types.NewAPIError
				require.ErrorAs(t, err, &apiErr)
				assert.Equal(t, http.StatusBadRequest, apiErr.StatusCode)
				assert.True(t, types.IsSkipRetryError(apiErr))
				assert.Empty(t, recorder.body, "a misleading prompt never reaches the transport")
				return
			}
			require.NoError(t, err)
			assert.Contains(t, string(recorder.body), "exact challenge")
		})
	}
}

func TestFingerprintSelectedChannelValidation(t *testing.T) {
	selected := &model.Channel{Type: constant.ChannelTypeOpenAI, Models: "gpt-4.1, gpt-4o"}
	require.NoError(t, validateFingerprintChannel(selected, "gpt-4o"))
	require.ErrorContains(t, validateFingerprintChannel(selected, "another-model"), "not available")
	selected.Type = constant.ChannelTypeCodex
	require.ErrorContains(t, validateFingerprintChannel(selected, "gpt-4o"), "enforceable output token limit")
}

func TestFingerprintResponsesOnlyChannelProbe(t *testing.T) {
	require.NoError(t, i18n.Init())
	rootID := setupChannelCreateTest(t)
	service.InitHttpClient()
	oldLogs := common.LogConsumeEnabled
	oldRatios, oldGroups := ratio_setting.ModelRatio2JSONString(), ratio_setting.GroupRatio2JSONString()
	geminiSettings := model_setting.GetGeminiSettings()
	oldGeminiSafetySettings := geminiSettings.SafetySettings
	oldGeminiVersionSettings := geminiSettings.VersionSettings
	geminiSettings.SafetySettings = map[string]string{"default": "OFF"}
	geminiSettings.VersionSettings = map[string]string{"default": "v1beta"}
	require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(`{"gpt-4.1":1}`))
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1}`))
	common.LogConsumeEnabled = true
	t.Cleanup(func() {
		common.LogConsumeEnabled = oldLogs
		geminiSettings.SafetySettings = oldGeminiSafetySettings
		geminiSettings.VersionSettings = oldGeminiVersionSettings
		require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(oldRatios))
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(oldGroups))
	})
	for _, tc := range []struct {
		name, endpoint, reply string
		messagesUpstream      bool
		geminiUpstream        bool
		wantErr               bool
	}{
		{name: "chat", endpoint: "openai", reply: "12 34 56"},
		{name: "messages", endpoint: "anthropic", reply: "12 34 56"},
		{name: "empty answer retains usage", endpoint: "openai", wantErr: true},
		{name: "messages upstream chat client", endpoint: "openai", reply: "12 34 56", messagesUpstream: true},
		{name: "messages upstream native client", endpoint: "anthropic", reply: "12 34 56", messagesUpstream: true},
		{name: "messages upstream responses client", endpoint: "openai-response", reply: "12 34 56", messagesUpstream: true},
		{name: "gemini upstream chat client", endpoint: "openai", reply: "12 34 56", geminiUpstream: true},
		{name: "gemini upstream responses client", endpoint: "openai-response", reply: "12 34 56", geminiUpstream: true},
		{name: "gemini upstream native client", endpoint: "gemini", reply: "12 34 56", geminiUpstream: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			requests := make(chan channelDiagnosticWire, 1)
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests <- captureChannelDiagnostic(r)
				w.Header().Set("Content-Type", "application/json")
				if tc.geminiUpstream {
					_, _ = fmt.Fprintf(w, `{"candidates":[{"content":{"role":"model","parts":[{"text":%q}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":5,"totalTokenCount":15}}`, tc.reply)
					return
				}
				if tc.messagesUpstream {
					_, _ = fmt.Fprintf(w, `{"id":"msg-fingerprint","type":"message","role":"assistant","model":"gpt-4.1","content":[{"type":"text","text":%q}],"stop_reason":"end_turn","usage":{"input_tokens":10,"output_tokens":5}}`, tc.reply)
					return
				}
				_, _ = fmt.Fprintf(w, `{"id":"resp-fingerprint","object":"response","status":"completed","model":"gpt-4.1","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":%q}]}],"usage":{"input_tokens":10,"output_tokens":5,"total_tokens":15}}`, tc.reply)
			}))
			defer upstream.Close()
			setting := `{"supported_endpoints":["responses"]}`
			if tc.messagesUpstream {
				setting = `{"supported_endpoints":["messages"]}`
			}
			override := `{"max_output_tokens":9000}`
			if tc.messagesUpstream || tc.endpoint == "openai" {
				override = `{"max_tokens":9000}`
			}
			selected := &model.Channel{Type: constant.ChannelTypeOpenAI, Name: "fingerprint-responses-" + tc.name, Key: "test-fingerprint-key", Models: "gpt-4.1", Group: "default", Status: common.ChannelStatusEnabled, BaseURL: &upstream.URL, Setting: &setting, ParamOverride: &override}
			if tc.geminiUpstream {
				selected.Type = constant.ChannelTypeGemini
				setting = ""
				override = `{"generationConfig":{"maxOutputTokens":9000}}`
			}
			require.NoError(t, selected.Insert())
			t.Cleanup(func() { require.NoError(t, selected.Delete()) })
			result, err := runFingerprintProbe(t.Context(), selected, rootID, "gpt-4.1", tc.endpoint, lmfp.Challenge{Prompt: "fingerprint challenge", ExpectedCount: 3}, 300, service.FingerprintKeySelection{})
			if tc.wantErr {
				require.ErrorContains(t, err, "no text to score")
			} else {
				require.NoError(t, err)
			}
			wire := takeChannelDiagnostic(t, requests)
			limitField := "max_output_tokens"
			if tc.geminiUpstream {
				assert.Equal(t, "/v1beta/models/gpt-4.1:generateContent", wire.path)
				assert.Equal(t, "test-fingerprint-key", wire.headers.Get("x-goog-api-key"))
				assert.Equal(t, "fingerprint challenge", gjson.GetBytes(wire.body, "contents.0.parts.0.text").String())
				if tc.endpoint != "gemini" {
					assert.Len(t, gjson.GetBytes(wire.body, "safetySettings").Array(), 4, "converted requests retain configured closed-enum safety controls")
					assert.Equal(t, "OFF", gjson.GetBytes(wire.body, "safetySettings.0.threshold").String())
				}
				limitField = "generationConfig.maxOutputTokens"
			} else if tc.messagesUpstream {
				assert.Equal(t, "/v1/messages", wire.path)
				assert.Equal(t, "2023-06-01", wire.headers.Get("anthropic-version"))
				assert.True(t, gjson.GetBytes(wire.body, "messages").IsArray(), "Messages upstream receives a Claude body")
				assert.False(t, gjson.GetBytes(wire.body, "input").Exists())
				limitField = "max_tokens"
			} else {
				assert.Equal(t, "/v1/responses", wire.path)
			}
			if !tc.geminiUpstream {
				assert.Equal(t, "Bearer test-fingerprint-key", wire.headers.Get("Authorization"))
				assert.Empty(t, wire.headers.Get("x-api-key"), "the OpenAI channel retains its own authentication shape")
			}
			assert.Contains(t, string(wire.body), "fingerprint challenge")
			assert.NotContains(t, string(wire.body), "diagnostic system prompt", "unpreviewed system text is not part of a fingerprint probe")
			assert.EqualValues(t, 300, gjson.GetBytes(wire.body, limitField).Uint())
			assert.Equal(t, tc.reply, result.Text)
			assert.Equal(t, 10, result.PromptTokens)
			assert.Equal(t, 5, result.OutputTokens)
			var logs []model.Log
			require.NoError(t, model.LOG_DB.Where("channel_id = ?", selected.Id).Find(&logs).Error)
			require.Len(t, logs, 1, "the conversion reuses one test settlement")
			assert.Equal(t, 10, logs[0].PromptTokens)
			assert.Equal(t, 5, logs[0].CompletionTokens)
			assert.Positive(t, logs[0].Quota)
		})
	}
	t.Run("cancellation releases selected channel capacity", func(t *testing.T) {
		dispatched := make(chan struct{})
		upstreamCancelled := make(chan struct{})
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.ReadAll(r.Body)
			close(dispatched)
			<-r.Context().Done()
			close(upstreamCancelled)
		}))
		defer upstream.Close()
		setting := `{"supported_endpoints":["responses"],"max_concurrent_requests":1}`
		selected := &model.Channel{Type: constant.ChannelTypeOpenAI, Name: "fingerprint-cancel", Key: "test-fingerprint-key", Models: "gpt-4.1", Group: "default", Status: common.ChannelStatusEnabled, BaseURL: &upstream.URL, Setting: &setting}
		require.NoError(t, selected.Insert())
		t.Cleanup(func() { require.NoError(t, selected.Delete()) })
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		done := make(chan error, 1)
		go func() {
			_, err := runFingerprintProbe(ctx, selected, rootID, "gpt-4.1", "openai", lmfp.Challenge{Prompt: "fingerprint challenge", ExpectedCount: 3}, 300, service.FingerprintKeySelection{})
			done <- err
		}()
		select {
		case <-dispatched:
		case <-time.After(3 * time.Second):
			t.Fatal("probe did not reach the selected upstream")
		}
		sample := service.ReadChannelConcurrency(t.Context(), []int{selected.Id})[selected.Id]
		require.NotNil(t, sample.Current)
		assert.Equal(t, 1, *sample.Current)
		cancel()
		select {
		case err := <-done:
			require.Error(t, err)
			assert.NotContains(t, err.Error(), selected.Key)
		case <-time.After(3 * time.Second):
			t.Fatal("probe did not stop after cancellation")
		}
		select {
		case <-upstreamCancelled:
		case <-time.After(3 * time.Second):
			t.Fatal("upstream request context was not cancelled")
		}
		sample = service.ReadChannelConcurrency(t.Context(), []int{selected.Id})[selected.Id]
		require.NotNil(t, sample.Current)
		assert.Zero(t, *sample.Current, "the aborted probe releases its concurrency slot")
		var logs int64
		require.NoError(t, model.LOG_DB.Model(&model.Log{}).Where("channel_id = ?", selected.Id).Count(&logs).Error)
		assert.Zero(t, logs, "a request aborted without usage does not record a successful test settlement")
	})
}

func setupChannelDiagnosticRequests(t *testing.T) int {
	t.Helper()
	require.NoError(t, i18n.Init())
	userID := setupChannelCreateTest(t)
	service.InitHttpClient()
	const modelRatios = `{"gpt-4.1":1,"gpt-5.1":1,"codex-fixture":1}`
	oldRatios, oldGroups := ratio_setting.ModelRatio2JSONString(), ratio_setting.GroupRatio2JSONString()
	oldLogs := common.LogConsumeEnabled
	settings := model_setting.GetGlobalSettings()
	previous := *settings
	t.Cleanup(func() {
		*settings = previous
		common.LogConsumeEnabled = oldLogs
		require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(oldRatios))
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(oldGroups))
	})
	settings.PassThroughRequestEnabled = false
	settings.ChatCompletionsToResponsesPolicy = model_setting.ChatCompletionsToResponsesPolicy{}
	common.LogConsumeEnabled = true
	require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(modelRatios))
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1}`))
	return userID
}

func TestRecordChannelTestUsagePersistsCanonicalCacheUsage(t *testing.T) {
	userID := setupChannelDiagnosticRequests(t)
	for _, tc := range []struct {
		name            string
		usage           dto.Usage
		finalFormat     types.RelayFormat
		wantSemantic    model.UsageSemantic
		wantLogSemantic string
		wantCacheRead   int64
		wantCacheWrite  int64
		logs            bool
	}{
		{
			name: "explicit anthropic usage wins over final format",
			usage: dto.Usage{
				PromptTokens: 13, CompletionTokens: 5, UsageSemantic: "anthropic",
				PromptTokensDetails: dto.InputTokenDetails{CachedTokens: 7, CachedCreationTokens: 11},
			},
			finalFormat: types.RelayFormatOpenAI, wantSemantic: model.UsageSemanticAnthropic,
			wantLogSemantic: "anthropic", wantCacheRead: 7, wantCacheWrite: 11, logs: true,
		},
		{
			name: "explicit openai cache write wins over final format",
			usage: dto.Usage{
				PromptTokens: 17, CompletionTokens: 4, UsageSemantic: "openai",
				PromptTokensDetails: dto.InputTokenDetails{CachedTokens: 3, CacheWriteTokens: 13},
			},
			finalFormat: types.RelayFormatClaude, wantSemantic: model.UsageSemanticOpenAI,
			wantLogSemantic: "openai", wantCacheRead: 3, wantCacheWrite: 13, logs: true,
		},
		{
			name:        "legacy claude format fallback",
			usage:       dto.Usage{PromptTokens: 8, CompletionTokens: 2},
			finalFormat: types.RelayFormatClaude, wantSemantic: model.UsageSemanticAnthropic,
			wantLogSemantic: "anthropic", logs: true,
		},
		{
			name:        "legacy zero cache usage keeps openai default",
			usage:       dto.Usage{PromptTokens: 9, CompletionTokens: 2},
			finalFormat: types.RelayFormatOpenAI, wantSemantic: model.UsageSemanticOpenAI,
			wantLogSemantic: "openai", logs: false,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			channel := &model.Channel{
				Name: "diagnostic-usage-" + strings.ReplaceAll(tc.name, " ", "-"), Type: constant.ChannelTypeOpenAI,
				Status: common.ChannelStatusEnabled, Models: "gpt-4.1", Group: "default", Key: "diagnostic-key",
			}
			require.NoError(t, model.DB.Create(channel).Error)
			t.Cleanup(func() { require.NoError(t, model.DB.Delete(channel).Error) })

			previousLogs := common.LogConsumeEnabled
			common.LogConsumeEnabled = tc.logs
			t.Cleanup(func() { common.LogConsumeEnabled = previousLogs })

			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/api/channel/test", nil)
			c.Set("id", userID)
			c.Set("username", "diagnostic-usage-user")
			c.Set("token_name", "diagnostic-token")
			c.Set(common.RequestIdKey, fmt.Sprintf("diagnostic-usage-%d", channel.Id))
			info := &relaycommon.RelayInfo{
				UserId: userID, UsingGroup: "default", OriginModelName: "gpt-4.1",
				FinalRequestRelayFormat: tc.finalFormat,
				ChannelMeta:             &relaycommon.ChannelMeta{ChannelId: channel.Id},
			}
			priceData := hosttypes.PriceData{ModelRatio: 1, CompletionRatio: 1,
				GroupRatioInfo: hosttypes.GroupRatioInfo{GroupRatio: 1}}
			recordChannelTestUsage(c, channel.Id, userID, info, priceData, &tc.usage, time.Unix(1000, 0))

			var events []model.UsageEvent
			require.NoError(t, model.DB.Where("channel_id = ? AND source_kind = ?", channel.Id, model.UsageEventSourceDiagnostic).Find(&events).Error)
			require.Len(t, events, 1)
			event := events[0]
			assert.Equal(t, model.UsageEventSourceReady, event.SourceState)
			assert.Equal(t, model.UsageEventProjectionVersion, event.AppliedVersion)
			assert.Equal(t, tc.wantSemantic, event.UsageSemantic)
			assert.Equal(t, tc.wantCacheRead, event.CacheReadTokens)
			assert.Equal(t, tc.wantCacheWrite, event.CacheWriteTokens)
			assert.NotZero(t, event.KnownMask&model.UsageEventKnownUsageSemantic)
			assert.NotZero(t, event.KnownMask&model.UsageEventKnownCacheWriteTokens)

			var logs []model.Log
			require.NoError(t, model.LOG_DB.Where("channel_id = ?", channel.Id).Find(&logs).Error)
			if !tc.logs {
				assert.Empty(t, logs)
				return
			}
			require.Len(t, logs, 1)
			var other map[string]any
			require.NoError(t, common.UnmarshalJsonStr(logs[0].Other, &other))
			assert.Equal(t, tc.wantLogSemantic, other["usage_semantic"])
			assert.Equal(t, float64(tc.wantCacheWrite), other["cache_write_tokens"])
		})
	}
}

func TestChannelDiagnosticUpstreamErrorPolicySaveReloadReset(t *testing.T) {
	setupChannelDiagnosticRequests(t)
	previousPolicy := maps.Clone(model.CurrentRequestPolicy().Options)
	common.OptionMapRWMutex.Lock()
	previousOptions := common.OptionMap
	common.OptionMap = maps.Clone(previousOptions)
	if common.OptionMap == nil {
		common.OptionMap = make(map[string]string)
	}
	maps.Copy(common.OptionMap, previousPolicy)
	common.OptionMapRWMutex.Unlock()
	t.Cleanup(func() {
		assert.NoError(t, model.UpdateRequestPolicyOptions(previousPolicy, i18n.LangEn))
		common.OptionMapRWMutex.Lock()
		common.OptionMap = previousOptions
		common.OptionMapRWMutex.Unlock()
	})

	type policyResponse struct {
		Success bool `json:"success"`
		Data    struct {
			Options  map[string]string                      `json:"options"`
			Messages []model.UpstreamErrorMessageDescriptor `json:"upstream_error_messages"`
		} `json:"data"`
	}
	invoke := func(method, language string, overrides map[model.UpstreamErrorCategory]string) policyResponse {
		var body io.Reader
		if method == http.MethodPatch {
			messages, err := common.Marshal(overrides)
			require.NoError(t, err)
			encoded, err := common.Marshal(map[string]any{"options": map[string]string{model.UpstreamErrorMessagesOption: string(messages)}})
			require.NoError(t, err)
			body = strings.NewReader(string(encoded))
		}
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequestWithContext(t.Context(), method, "/api/option/request_policy", body)
		c.Request.Header.Set("Content-Type", "application/json")
		c.Request.Header.Set("Accept-Language", language)
		if method == http.MethodPatch {
			UpdateRequestPolicy(c)
		} else {
			GetRequestPolicy(c)
		}
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		var response policyResponse
		require.NoError(t, common.Unmarshal(w.Body.Bytes(), &response))
		require.True(t, response.Success, w.Body.String())
		return response
	}
	const customMessage = "Try a different request."
	for _, tc := range []struct {
		name, language, readLanguage, action string
		initialCustom, wantCustom            bool
	}{
		{name: "initial translated defaults", language: i18n.LangEn},
		{name: "saving populated defaults does not pin English", language: i18n.LangEn, readLanguage: i18n.LangZhTW, action: "defaults"},
		{name: "explicit override survives reload and language change", language: i18n.LangEn, readLanguage: i18n.LangZhCN, action: "custom", wantCustom: true},
		{name: "existing override in another language", language: i18n.LangZhCN, initialCustom: true, wantCustom: true},
		{name: "restore populated translated defaults", language: i18n.LangZhCN, readLanguage: i18n.LangZhTW, action: "defaults", initialCustom: true},
		{name: "empty map restores defaults", language: i18n.LangZhCN, readLanguage: i18n.LangEn, action: "clear", initialCustom: true},
		{name: "empty category restores defaults", language: i18n.LangEn, readLanguage: i18n.LangZhTW, action: "empty", initialCustom: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			initial := "{}"
			if tc.initialCustom {
				initial = `{"upstream_rejected":"Try a different request."}`
			}
			require.NoError(t, model.UpdateRequestPolicyOptions(map[string]string{model.UpstreamErrorMessagesOption: initial}, tc.language))
			require.NoError(t, model.LoadOptionsFromDatabase())
			response := invoke(http.MethodGet, tc.language, nil)
			if tc.action != "" {
				draft := make(map[model.UpstreamErrorCategory]string)
				switch tc.action {
				case "defaults":
					for _, descriptor := range response.Data.Messages {
						draft[descriptor.Category] = descriptor.DefaultMessage
					}
				case "custom":
					draft[model.UpstreamErrorRejected] = customMessage
				case "empty":
					draft[model.UpstreamErrorRejected] = ""
				}
				saved := invoke(http.MethodPatch, tc.language, draft)
				require.NoError(t, model.LoadOptionsFromDatabase())
				response = invoke(http.MethodGet, tc.language, nil)
				assert.Equal(t, saved.Data, response.Data, "PATCH and rehydrated GET expose the same policy")
			}
			language := tc.language
			if tc.readLanguage != "" {
				language = tc.readLanguage
				response = invoke(http.MethodGet, language, nil)
			}
			var stored model.Option
			require.NoError(t, model.DB.Where(&model.Option{Key: model.UpstreamErrorMessagesOption}).First(&stored).Error)
			assert.Equal(t, stored.Value, response.Data.Options[model.UpstreamErrorMessagesOption])
			assert.Contains(t, response.Data.Options, "RetryTimes", "the additive descriptors retain the existing options contract")
			require.Len(t, response.Data.Messages, 7)
			categories := make([]model.UpstreamErrorCategory, 0, len(response.Data.Messages))
			var rejected model.UpstreamErrorMessageDescriptor
			for _, descriptor := range response.Data.Messages {
				categories = append(categories, descriptor.Category)
				assert.NotEmpty(t, descriptor.DefaultMessage)
				if descriptor.Category == model.UpstreamErrorRejected && tc.wantCustom {
					assert.True(t, descriptor.Overridden)
					assert.Equal(t, customMessage, descriptor.EffectiveMessage)
				} else {
					assert.False(t, descriptor.Overridden)
					assert.Equal(t, descriptor.DefaultMessage, descriptor.EffectiveMessage)
				}
				if descriptor.Category == model.UpstreamErrorRejected {
					rejected = descriptor
				}
			}
			assert.Equal(t, []model.UpstreamErrorCategory{
				model.UpstreamErrorGeneric, model.UpstreamErrorRejected, model.UpstreamErrorQuotaExhausted,
				model.UpstreamErrorRateLimit, model.UpstreamErrorConcurrency, model.UpstreamErrorUnavailable, model.UpstreamErrorFirstByteTimeout,
			}, categories)
			assert.Equal(t, i18n.Translate(language, i18n.MsgRelayUpstreamRejected), rejected.DefaultMessage)
			var overrides map[model.UpstreamErrorCategory]string
			require.NoError(t, common.UnmarshalJsonStr(response.Data.Options[model.UpstreamErrorMessagesOption], &overrides))
			if !tc.wantCustom {
				assert.Empty(t, overrides, "defaults stay dynamic after save, reload and reset")
			} else {
				assert.Equal(t, map[model.UpstreamErrorCategory]string{model.UpstreamErrorRejected: customMessage}, overrides)
			}

			for _, format := range []types.RelayFormat{types.RelayFormatOpenAI, types.RelayFormatClaude, types.RelayFormatOpenAIResponses} {
				w := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(w)
				c.Request = httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/stream", nil)
				c.Request.Header.Set("Accept-Language", language)
				c.Set(common.RequestIdKey, "policy-response-request")
				apiErr := service.RelayErrorHandler(c.Request.Context(), &http.Response{
					StatusCode: http.StatusForbidden,
					Body:       io.NopCloser(strings.NewReader(`{"error":{"message":"private provider sk-policy-secret","type":"api_error","code":"provider_refusal"}}`)),
				}, false)
				require.NotNil(t, apiErr)
				service.ResetStatusCode(apiErr, `{"403":503}`)
				originalCause, originalEnvelope := apiErr.Err, apiErr.RelayError
				projected := service.PrepareSafeClientError(c, apiErr)
				require.NotNil(t, projected)
				assert.Equal(t, http.StatusForbidden, projected.StatusCode)
				assert.Equal(t, rejected.EffectiveMessage+" (request id: policy-response-request)", projected.ToOpenAIError().Message)
				if format == types.RelayFormatOpenAIResponses {
					event, err := service.SanitizeUpstreamErrorEvent(c, []byte(`{"type":"error","status":403,"error":{"type":"api_error","code":"provider_refusal","message":"private provider sk-policy-secret"}}`), http.StatusServiceUnavailable)
					require.NoError(t, err)
					var wire struct {
						Status int               `json:"status"`
						Error  types.OpenAIError `json:"error"`
					}
					require.NoError(t, common.Unmarshal(event, &wire))
					assert.Equal(t, http.StatusForbidden, wire.Status)
					assert.Equal(t, projected.ToOpenAIError(), wire.Error, "WebSocket events use the saved policy and original status too")
				}
				helper.SetEventStreamHeaders(c)
				require.NoError(t, helper.PingData(c))
				committedHeaders := w.Result().Header.Clone()
				writeRelayStreamError(c, format, apiErr)
				snapshot, recorded := common.GetContextKeyType[service.GatewayErrorResponse](c, constant.ContextKeyGatewayErrorResponse)
				require.True(t, recorded)
				assert.Equal(t, projected.ToOpenAIError().Message, snapshot.Message, "the saved policy is the exact delivered snapshot")
				assert.Equal(t, http.StatusOK, snapshot.Status)
				assert.Equal(t, http.StatusForbidden, snapshot.UpstreamStatus)
				assert.Equal(t, http.StatusOK, w.Code, "an error after keepalive cannot change committed HTTP status")
				assert.Equal(t, committedHeaders, w.Result().Header)
				assert.Equal(t, committedHeaders, w.Header())
				assert.Equal(t, "text/event-stream", w.Result().Header.Get("Content-Type"))
				assert.Contains(t, w.Body.String(), rejected.EffectiveMessage)
				assert.NotContains(t, w.Body.String(), "private provider")
				assert.NotContains(t, w.Body.String(), "sk-policy-secret")
				assert.Same(t, originalCause, apiErr.Err)
				assert.Equal(t, originalEnvelope, apiErr.RelayError)
				assert.Equal(t, http.StatusServiceUnavailable, apiErr.StatusCode)
				stream, ok := common.GetContextKeyType[*relaycommon.StreamStatus](c, constant.ContextKeyResponseStreamStatus)
				require.True(t, ok)
				require.NotNil(t, stream)
				assert.Equal(t, http.StatusServiceUnavailable, stream.OutcomeSnapshot().ErrorStatus, "outbound text/status does not change internal stream accounting")
			}
		})
	}
}

func TestChannelDiagnosticResponseDetails(t *testing.T) {
	userID := setupChannelDiagnosticRequests(t)
	// The stream cases open a real SSE scanner, which needs a positive idle
	// timeout from the shared process configuration.
	previousStreamTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 15
	t.Cleanup(func() { constant.StreamingTimeout = previousStreamTimeout })
	const selectedKey = "diagnostic-selected-credential"
	const otherKey = "diagnostic-other-credential"
	const authorization = "diagnostic-bearer-secret"
	const cookie = "diagnostic-cookie-secret"
	const apiKey = "diagnostic-api-key-secret"
	const staticSecret = `diag"credential`
	const unknownAccessToken = "fresh-quoted-access-token"
	const unknownRefreshToken = "fresh-quoted-refresh-token"
	const unknownAuthorization = "fresh-quoted-authorization"
	const unknownCookie = "fresh-quoted-cookie"
	const unknownAPIKey = "fresh-quoted-api-key"
	const unknownArrayTail = "fresh-array-credential-tail"
	const unknownObjectTail = "fresh-object-credential-tail"
	const unknownCookieTail = "fresh-cookie-credential-tail"
	const visible = "diagnostic-visible-marker"
	escapedStaticSecretBytes, err := common.Marshal(staticSecret)
	require.NoError(t, err)
	escapedStaticSecret := string(escapedStaticSecretBytes[1 : len(escapedStaticSecretBytes)-1])
	for _, tc := range []struct {
		name          string
		upstream      int
		mapped        int
		stream        bool
		large         bool
		empty         bool
		incomplete    bool
		local         bool
		disconnect    bool
		wantSuccess   bool
		wantTruncated bool
	}{
		{name: "successful response", upstream: http.StatusOK, wantSuccess: true},
		{name: "400 mapped to 503", upstream: http.StatusBadRequest, mapped: http.StatusServiceUnavailable},
		{name: "401 mapped to 429", upstream: http.StatusUnauthorized, mapped: http.StatusTooManyRequests},
		{name: "402 mapped to 500", upstream: http.StatusPaymentRequired, mapped: http.StatusInternalServerError},
		{name: "403 mapped to 400", upstream: http.StatusForbidden, mapped: http.StatusBadRequest},
		{name: "429 mapped to 403", upstream: http.StatusTooManyRequests, mapped: http.StatusForbidden},
		{name: "500 mapped to 401", upstream: http.StatusInternalServerError, mapped: http.StatusUnauthorized},
		{name: "503 with no body", upstream: http.StatusServiceUnavailable, empty: true},
		{name: "incomplete nested JSON refusal", upstream: http.StatusForbidden, incomplete: true},
		{name: "successful oversized response", upstream: http.StatusOK, large: true, wantSuccess: true, wantTruncated: true},
		{name: "oversized upstream refusal", upstream: http.StatusForbidden, large: true, wantTruncated: true},
		{name: "SSE failure after real HTTP 200", upstream: http.StatusOK, stream: true},
		{name: "no response on local endpoint refusal", upstream: http.StatusOK, local: true},
		{name: "connection closes before response headers", disconnect: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			text := visible
			if tc.large {
				text += strings.Repeat("界", 6000) + "diagnostic-tail-marker"
			}
			unknownCredentials := map[string]any{
				"access_token": unknownAccessToken,
				"api_key":      []any{unknownAPIKey, unknownArrayTail},
				"credential":   map[string]any{"first": unknownAccessToken, "last": unknownObjectTail},
				"nested": []any{map[string]any{
					"refresh_token": unknownRefreshToken, "Authorization": "Bearer " + unknownAuthorization,
					"Cookie": "session=" + unknownCookie + "; other=" + unknownCookieTail, "api_key": unknownAPIKey, "client_secret": staticSecret,
				}},
			}
			quotedCredentials, err := common.Marshal(unknownCredentials)
			require.NoError(t, err)
			quotedStaticSecretJSON, err := common.Marshal(map[string]any{"provider_note": staticSecret})
			require.NoError(t, err)
			secrets := map[string]any{
				"Authorization": "Bearer " + authorization, "Cookie": "session=" + cookie, "api_key": apiKey,
				"selected_key": selectedKey, "other_key": otherKey, "static_header": staticSecret,
				"nested": unknownCredentials, "quoted_json": string(quotedCredentials), "quoted_static_secret": string(quotedStaticSecretJSON),
			}
			payload := map[string]any{
				"id":         "diagnostic-upstream",
				"object":     "chat.completion",
				"model":      "gpt-4.1",
				"choices":    []any{map[string]any{"index": 0, "message": map[string]any{"role": "assistant", "content": text}, "finish_reason": "stop"}},
				"usage":      map[string]any{"prompt_tokens": 10, "completion_tokens": 5, "total_tokens": 15},
				"diagnostic": secrets,
			}
			refusal := text + "; Authorization: Bearer " + authorization + "\r\nCookie: session=" + cookie + "; other=" + unknownCookieTail + "\r\napi_key: " + apiKey + "; selected=" + selectedKey + "; other=" + otherKey + "; static=" + staticSecret + "; provider JSON: " + string(quotedCredentials)
			if !tc.wantSuccess {
				payload = map[string]any{
					"error": map[string]any{"message": refusal, "code": "provider_refusal", "type": "api_error"}, "diagnostic": secrets,
				}
			}
			if tc.stream {
				payload = map[string]any{
					"type": "response.failed", "diagnostic": secrets,
					"response": map[string]any{"id": "diagnostic-upstream", "status": "failed", "error": map[string]any{"code": "provider_refusal", "message": refusal}},
				}
			}
			body, err := common.Marshal(payload)
			require.NoError(t, err)
			for _, secret := range []string{unknownAccessToken, unknownRefreshToken, unknownAuthorization, unknownCookie, unknownAPIKey, unknownArrayTail, unknownObjectTail, unknownCookieTail} {
				require.Contains(t, string(body), secret, "novel credentials must actually enter the upstream fixture")
			}
			if tc.incomplete {
				body = body[:len(body)-1]
			}
			if tc.stream {
				body = []byte("event: response.failed\ndata: " + string(body) + "\n\n")
			}
			if tc.empty {
				body = nil
			}
			var calls atomic.Int32
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.ReadAll(r.Body)
				calls.Add(1)
				if tc.disconnect {
					connection, _, err := w.(http.Hijacker).Hijack()
					if assert.NoError(t, err) {
						assert.NoError(t, connection.Close())
					}
					return
				}
				contentType := "application/json"
				if tc.stream {
					contentType = "text/event-stream"
				}
				w.Header().Set("Content-Type", contentType)
				w.Header().Set("Content-Length", fmt.Sprint(len(body)))
				w.Header().Set("Set-Cookie", "session="+cookie)
				w.WriteHeader(tc.upstream)
				_, _ = w.Write(body)
			}))
			t.Cleanup(upstream.Close)
			setting := `{"supported_endpoints":["chat"]}`
			endpoint := "openai"
			if tc.stream {
				setting = `{"supported_endpoints":["responses"]}`
				endpoint = "openai-response"
			}
			if tc.local {
				setting = `{"supported_endpoints":["responses"]}`
				endpoint = "gemini"
			}
			mapping := "{}"
			if tc.mapped != 0 {
				mapping = fmt.Sprintf(`{"%d":%d}`, tc.upstream, tc.mapped)
			}
			selected := &model.Channel{
				Type: constant.ChannelTypeOpenAI, Name: "diagnostic-response-details", Key: selectedKey + "\n" + otherKey,
				Models: "gpt-4.1", Group: "default", Status: common.ChannelStatusEnabled, BaseURL: &upstream.URL,
				Setting: &setting, StatusCodeMapping: &mapping, HeaderOverride: lo.ToPtr(`{"X-Diagnostic-Secret":"diag\"credential"}`),
				ChannelInfo: model.ChannelInfo{IsMultiKey: true, MultiKeySize: 2, MultiKeyMode: constant.MultiKeyModePolling},
			}
			require.NoError(t, selected.Insert())
			t.Cleanup(func() { require.NoError(t, selected.Delete()) })
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequestWithContext(t.Context(), http.MethodGet, fmt.Sprintf("/api/channel/test/%d?model=gpt-4.1&key_index=0&endpoint_type=%s&stream=%t", selected.Id, endpoint, tc.stream), nil)
			c.Params = gin.Params{{Key: "id", Value: fmt.Sprint(selected.Id)}}
			c.Set("id", userID)
			TestChannel(c)
			require.Equal(t, http.StatusOK, w.Code, "the management envelope is not the upstream HTTP status")
			var fields map[string]common.RawMessage
			require.NoError(t, common.Unmarshal(w.Body.Bytes(), &fields))
			for _, field := range []string{"success", "message", "time", "upstream_status", "response_body", "response_body_truncated"} {
				require.Contains(t, fields, field, "diagnostic fields belong at the existing response top level")
			}
			var response struct {
				Success       bool            `json:"success"`
				Message       string          `json:"message"`
				Time          float64         `json:"time"`
				ErrorCode     types.ErrorCode `json:"error_code"`
				Upstream      *int            `json:"upstream_status"`
				Body          string          `json:"response_body"`
				BodyTruncated bool            `json:"response_body_truncated"`
			}
			require.NoError(t, common.Unmarshal(w.Body.Bytes(), &response))
			assert.Equal(t, tc.wantSuccess, response.Success, w.Body.String())
			assert.GreaterOrEqual(t, response.Time, 0.0)
			assert.Equal(t, tc.wantTruncated, response.BodyTruncated)
			assert.Equal(t, fmt.Sprint(tc.wantTruncated), string(fields["response_body_truncated"]))
			assert.NotEqual(t, "null", string(fields["response_body"]), "absent bytes are an empty string, not JSON null")
			assert.LessOrEqual(t, len(response.Body), 16<<10, "the sanitized detail has a byte bound, not a rune bound")
			assert.True(t, utf8.ValidString(response.Body))
			assert.LessOrEqual(t, len(response.Message), 16<<10, "the legacy message has the same byte bound")
			assert.True(t, utf8.ValidString(response.Message))
			for _, secret := range []string{selectedKey, otherKey, authorization, cookie, apiKey, staticSecret, unknownAccessToken, unknownRefreshToken, unknownAuthorization, unknownCookie, unknownAPIKey, unknownArrayTail, unknownObjectTail, unknownCookieTail} {
				assert.NotContains(t, response.Body, secret, "decoded details cannot hide credentials behind JSON escaping")
				assert.NotContains(t, response.Message, secret, "legacy diagnostics use the same redaction contract")
				assert.NotContains(t, w.Body.String(), secret, "neither the detail nor legacy message may return a usable credential")
			}
			for _, diagnostic := range []string{response.Body, response.Message, w.Body.String()} {
				assert.NotContains(t, diagnostic, escapedStaticSecret, "configured secrets are removed even in JSON-escaped nested JSON strings")
			}
			assert.Empty(t, w.Result().Header.Get("Set-Cookie"), "upstream cookies never become console cookies")
			if tc.wantSuccess {
				assert.Empty(t, response.Message)
				assert.Empty(t, response.ErrorCode)
			} else {
				assert.NotEmpty(t, response.Message)
				assert.NotEmpty(t, response.ErrorCode)
				if !tc.empty && !tc.incomplete && !tc.stream && !tc.local && !tc.disconnect {
					assert.Contains(t, response.Message, visible, "redacting the legacy message preserves safe provider detail")
					if !tc.large {
						assert.Contains(t, response.Message, "***", "legacy messages show redaction rather than leaking or dropping the diagnostic")
					}
				}
			}
			if tc.local || tc.disconnect {
				assert.Nil(t, response.Upstream)
				assert.JSONEq(t, "null", string(fields["upstream_status"]))
				assert.Empty(t, response.Body, "without response bytes there are no recorder-generated details")
			} else {
				require.NotNil(t, response.Upstream)
				assert.Equal(t, tc.upstream, *response.Upstream, "capture occurs before mapping and protocol conversion")
				if tc.empty {
					assert.Empty(t, response.Body)
				} else {
					assert.Contains(t, response.Body, visible, "safe upstream detail remains useful on both success and failure")
					// The capture keeps a 16 KiB prefix, so only a response whose
					// captured prefix reaches the credentials can show redaction. A
					// safe body longer than the bound fills the prefix before any
					// credential and is still a complete, useful detail.
					if !tc.wantSuccess {
						assert.Contains(t, response.Body, "***", "the detail shows redaction instead of discarding the whole response")
					}
				}
			}
			if tc.large {
				assert.NotContains(t, response.Body, "diagnostic-tail-marker", "the bounded detail cannot include the discarded suffix")
			}
			if tc.local {
				assert.Zero(t, calls.Load(), "local endpoint admission makes no upstream call")
			} else {
				assert.EqualValues(t, 1, calls.Load(), "diagnostics do not add retries for ordinary refusals")
			}
		})
	}
}

func TestChannelDiagnosticResponseBodyRedactsUnknownJSONCredentials(t *testing.T) {
	const nested = `{"marker":"safe-body-marker","access_token":"novel-access-437","nested":[{"refresh_token":"novel-refresh-582","Authorization":"Basic novel-auth-693","Cookie":"session=novel-cookie-724; other=novel-cookie-tail-835","api_key":"novel-api-946","client_secret":"novel-client-1057"}]}`
	const redacted = `{"marker":"safe-body-marker","access_token":"***","nested":[{"refresh_token":"***","Authorization":"***","Cookie":"***","api_key":"***","client_secret":"***"}]}`
	quoted, err := common.Marshal(map[string]any{"marker": "safe-body-marker", "details": nested})
	require.NoError(t, err)
	for _, tc := range []struct {
		name       string
		body       string
		truncated  bool
		quotedJSON bool
		wantJSON   string
	}{
		{name: "nested objects and arrays", body: nested, wantJSON: redacted},
		{name: "quoted nested JSON", body: string(quoted), quotedJSON: true},
		{
			name:      "truncated JSON with an unterminated credential",
			body:      `{"marker":"safe-body-marker","access_token":"novel-access-437","nested":[{"refresh_token":"novel-refresh-582","Authorization":"Basic novel-auth-693","Cookie":"session=novel-cookie-724; other=novel-cookie-tail-835","client_secret":"novel-client-1057","api_key":"novel-api-946`,
			truncated: true,
		},
		{
			name:      "truncated quoted JSON with an unterminated credential",
			body:      `{"marker":"safe-body-marker","details":"{\"access_token\":\"novel-access-437\",\"nested\":[{\"refresh_token\":\"novel-refresh-582\",\"Authorization\":\"Basic novel-auth-693\",\"Cookie\":\"session=novel-cookie-724; other=novel-cookie-tail-835\",\"client_secret\":\"novel-client-1057\",\"api_key\":\"novel-api-946`,
			truncated: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := []byte(tc.body)
			var parsed any
			err := common.Unmarshal(body, &parsed)
			if tc.truncated {
				require.Error(t, err, "the truncated fixture must exercise redaction without a complete JSON document")
			} else {
				require.NoError(t, err)
			}
			// No channel, selected key or response headers can pre-register these values.
			got, truncated := sanitizeChannelTestResponseBody(body, tc.truncated, nil, nil, nil)
			assert.Equal(t, tc.body, string(body), "diagnostic redaction does not mutate the upstream bytes")
			assert.Equal(t, tc.truncated, truncated, "redaction never clears an upstream truncation flag")
			assert.True(t, utf8.ValidString(got))
			assert.LessOrEqual(t, len(got), 16<<10)
			assert.Contains(t, got, "safe-body-marker")
			assert.Contains(t, got, "***")
			for _, secret := range []string{"novel-access-437", "novel-refresh-582", "novel-auth-693", "novel-cookie-724", "novel-cookie-tail-835", "novel-api-946", "novel-client-1057"} {
				require.Contains(t, tc.body, secret, "each regression fixture must contain every novel credential")
				assert.NotContains(t, got, secret, "quoted delimiters and incomplete JSON cannot expose credential values")
			}
			if tc.wantJSON != "" {
				assert.JSONEq(t, tc.wantJSON, got, "safe JSON structure remains useful")
			}
			if tc.quotedJSON {
				var result struct {
					Marker  string `json:"marker"`
					Details string `json:"details"`
				}
				require.NoError(t, common.Unmarshal([]byte(got), &result))
				assert.Equal(t, "safe-body-marker", result.Marker)
				assert.JSONEq(t, redacted, result.Details, "quoted JSON is compared structurally, independently of object key order")
			}
		})
	}

	const safeFields = `"model":"gpt-4.1","prompt_tokens":11,"completion_tokens":3,"total_tokens":14,"max_tokens":16,"usage":{"input_tokens":11,"output_tokens":3}`
	const safeLine = "model=gpt-4.1; max_tokens=16; prompt_tokens=11; completion_tokens=3; token_count=14"
	const prefix = `{"marker":"safe-body-marker",`
	const array = `["novel-boundary-head",{"opaque":"quoted \"] } novel-boundary-tail","nested":[1,2]}]`
	const object = `{"first":"novel-boundary-head","opaque":["novel-boundary-tail","[ }"],"nested":{"value":"\\","more":2}}`
	for _, tc := range []struct {
		name, body, want   string
		truncated, escaped bool
	}{
		{
			name: "malformed JSON credential array retains safe siblings",
			body: prefix + `"api_key":` + array + `,` + safeFields + `,}`,
			want: prefix + `"api_key":***,` + safeFields + `,}`,
		},
		{
			name:      "truncated outer JSON credential object retains safe siblings",
			body:      prefix + `"client_secret":` + object + `,` + safeFields,
			want:      prefix + `"client_secret":***,` + safeFields,
			truncated: true,
		},
		{
			name:      "capture ends inside credential array",
			body:      prefix + safeFields + `,"api_key":["novel-boundary-head",{"opaque":"novel-boundary-tail`,
			want:      prefix + safeFields + `,"api_key":***`,
			truncated: true,
		},
		{
			name:      "capture ends inside credential object",
			body:      prefix + safeFields + `,"client_secret":{"first":"novel-boundary-head","opaque":["novel-boundary-tail`,
			want:      prefix + safeFields + `,"client_secret":***`,
			truncated: true,
		},
		{
			name: "mismatched credential container has no safe suffix boundary",
			body: prefix + safeFields + `,"credential":{"first":"novel-boundary-head","opaque":["novel-boundary-tail"},"after":"unknown-boundary"}`,
			want: prefix + safeFields + `,"credential":***`,
		},
		{
			name:      "quoted malformed JSON credential array",
			body:      prefix + `"api_key":` + array + `,` + safeFields + `,}`,
			want:      prefix + `"api_key":***,` + safeFields + `,}`,
			truncated: true,
			escaped:   true,
		},
		{
			name:      "quoted truncated JSON credential object",
			body:      prefix + `"client_secret":` + object + `,` + safeFields,
			want:      prefix + `"client_secret":***,` + safeFields,
			truncated: true,
			escaped:   true,
		},
		{
			name: "Cookie line redacts all semicolon-separated pairs",
			body: "safe-body-marker\r\nCookie: session=novel-boundary-head; other=novel-boundary-tail\r\n" + safeFields + "\n" + safeLine,
			want: "safe-body-marker\r\nCookie: ***\r\n" + safeFields + "\n" + safeLine,
		},
		{
			name: "Cookie line inside malformed JSON retains the next line and fields",
			body: prefix + `"note":"Cookie: session=novel-boundary-head; other=novel-boundary-tail\nX-Next: safe-next-line",` + safeFields + `,}`,
			want: prefix + `"note":"Cookie: ***\nX-Next: safe-next-line",` + safeFields + `,}`,
		},
		{
			name: "literal cookie backslashes are not encoded line breaks",
			body: prefix + `"note":"Cookie: session=novel-boundary-head\\n; other=novel-boundary-tail",` + safeFields + `,}`,
			want: prefix + `"note":"Cookie: ***",` + safeFields + `,}`,
		},
		{
			name: "quoted Cookie pair does not end the header",
			body: "safe-body-marker\ncOoKiE: \"novel-boundary-head\"; other=novel-boundary-tail\n" + safeFields,
			want: "safe-body-marker\ncOoKiE: ***\n" + safeFields,
		},
		{
			name:    "escaped JSON Authorization bound keeps the following Cookie member",
			body:    `{"marker":"safe-body-marker","nested":[{"Authorization":"Bearer novel-boundary-head","Cookie":"session=novel-boundary-head; other=novel-boundary-tail",` + safeFields + `}]}`,
			want:    `{"marker":"safe-body-marker","nested":[{"Authorization":"***","Cookie":"***",` + safeFields + `}]}`,
			escaped: true,
		},
		{
			name:      "escaped JSON Authorization bound survives truncation",
			body:      `{"marker":"safe-body-marker","nested":[{"Authorization":"Bearer novel-boundary-head","Cookie":"session=novel-boundary-head; other=novel-boundary-tail",` + safeFields,
			want:      `{"marker":"safe-body-marker","nested":[{"Authorization":"***","Cookie":"***",` + safeFields,
			escaped:   true,
			truncated: true,
		},
		{
			name: "empty Cookie line does not consume the next diagnostic line",
			body: "safe-body-marker\nCookie: \t\nX-Next: safe-next-line\n" + safeFields + "\nCookie: session=novel-boundary-head; other=novel-boundary-tail",
			want: "safe-body-marker\nCookie: \t***\nX-Next: safe-next-line\n" + safeFields + "\nCookie: ***",
		},
		{
			name: "Set-Cookie line redacts combined values and expiry commas",
			body: "safe-body-marker\nSet-Cookie: session=novel-boundary-head; Expires=Wed, 21 Oct 2030 07:28:00 GMT; HttpOnly, other=novel-boundary-tail\n" + safeFields,
			want: "safe-body-marker\nSet-Cookie: ***\n" + safeFields,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body, want := []byte(tc.body), tc.want
			if tc.escaped {
				encodedBody, err := common.Marshal(tc.body)
				require.NoError(t, err)
				encodedWant, err := common.Marshal(tc.want)
				require.NoError(t, err)
				body = append([]byte(`{"details":`), encodedBody...)
				want = `{"details":` + string(encodedWant)
			}
			original := string(body)
			var parsed any
			require.Error(t, common.Unmarshal(body, &parsed), "the incomplete or malformed fixture must exercise fallback redaction")
			got, truncated := sanitizeChannelTestResponseBody(body, tc.truncated, nil, nil, nil)
			assert.Equal(t, original, string(body), "redaction must not mutate captured bytes")
			assert.Equal(t, want, got, "preserve safe prefixes, siblings and following lines around the complete credential value")
			assert.Equal(t, tc.truncated, truncated)
			assert.True(t, utf8.ValidString(got))
			assert.LessOrEqual(t, len(got), 16<<10)
			for _, secret := range []string{"novel-boundary-head", "novel-boundary-tail"} {
				require.Contains(t, original, secret)
				assert.NotContains(t, got, secret, "credential container and Cookie tails must be redacted")
			}
		})
	}

	const basicPayload = "dXNlcjpwYXNzd29yZA=="
	const boundary = "Authorization: Basic " + basicPayload + " extra-credential-fragment\r\nX-Next: safe-header-boundary-marker"
	got, _ := sanitizeChannelTestResponseBody([]byte(boundary), false, nil, nil, nil)
	assert.NotContains(t, got, "Basic", "diagnostic headers must not retain the Authorization scheme")
	assert.NotContains(t, got, basicPayload, "the complete Basic credential ends at the header boundary")
	assert.NotContains(t, got, "extra-credential-fragment", "spaces cannot expose a Basic payload suffix")
	assert.Contains(t, got, "safe-header-boundary-marker", "redaction stops at the next header")
}

func TestChannelDiagnosticResponseBodyUTF8ByteBound(t *testing.T) {
	const marker = "safe-byte-bound-marker:"
	const limit = 16 << 10
	multibyte := []byte(marker + strings.Repeat("界", 6000) + "discarded-body-tail")
	for _, tc := range []struct {
		name      string
		body      []byte
		captured  bool
		truncated bool
		want      string
	}{
		{name: "exact limit is not truncated", body: []byte(marker + strings.Repeat("a", limit-len(marker))), want: marker + strings.Repeat("a", limit-len(marker))},
		{name: "one byte beyond limit", body: []byte(marker + strings.Repeat("a", limit-len(marker)) + "z"), truncated: true, want: marker + strings.Repeat("a", limit-len(marker))},
		{name: "oversized multibyte body", body: multibyte, truncated: true, want: marker + strings.Repeat("界", (limit-len(marker))/len("界"))},
		{name: "capture ends inside a UTF8 rune", body: multibyte[:limit], captured: true, truncated: true, want: marker + strings.Repeat("界", (limit-len(marker))/len("界"))},
		{name: "capture ends inside credential array", body: []byte(marker + `"api_key":["novel-capture-head","` + strings.Repeat("a", limit))[:limit], captured: true, truncated: true, want: marker + `"api_key":***`},
		{name: "UTF8 repair expands past the byte bound", body: []byte(marker + strings.Repeat("\xffa", 6000) + "discarded-body-tail"), truncated: true, want: marker + strings.Repeat("�a", (limit-len(marker))/len("�a"))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, truncated := sanitizeChannelTestResponseBody(tc.body, tc.captured, nil, nil, nil)
			assert.Equal(t, tc.truncated, truncated)
			assert.Equal(t, tc.want, got)
			assert.True(t, utf8.ValidString(got), "the 16 KiB byte cut cannot split a rune")
			assert.LessOrEqual(t, len(got), limit)
			assert.NotContains(t, got, "discarded-body-tail")
		})
	}
}

func TestChannelDiagnosticWebSocketHandshakeStatusCarrier(t *testing.T) {
	require.NoError(t, i18n.Init())
	for _, tc := range []struct {
		name      string
		upstream  int
		internal  int
		mapped    int
		local     bool
		cancelled bool
	}{
		{name: "real forbidden handshake", upstream: http.StatusForbidden, internal: http.StatusForbidden, mapped: http.StatusServiceUnavailable},
		{name: "real rate limited handshake", upstream: http.StatusTooManyRequests, internal: http.StatusTooManyRequests, mapped: http.StatusBadRequest},
		{name: "local protocol refusal without a response", internal: http.StatusBadRequest, mapped: http.StatusServiceUnavailable, local: true},
		{name: "cancelled dial without a response", internal: http.StatusInternalServerError, mapped: http.StatusForbidden, cancelled: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			requests := make(chan channelDiagnosticWire, 1)
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests <- captureChannelDiagnostic(r)
				if tc.upstream == 0 {
					w.WriteHeader(http.StatusTeapot)
					return
				}
				w.WriteHeader(tc.upstream)
				_, _ = io.WriteString(w, `{"error":{"message":"handshake refused"}}`)
			}))
			t.Cleanup(upstream.Close)
			requestContext, cancel := context.WithCancel(t.Context())
			t.Cleanup(cancel)
			if tc.cancelled {
				cancel()
			}
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequestWithContext(requestContext, http.MethodGet, "/v1/responses", nil)
			c.Request.Header.Set("Accept-Language", i18n.LangEn)
			info := &relaycommon.RelayInfo{
				RelayFormat: types.RelayFormatOpenAIResponses, RelayMode: relayconstant.RelayModeResponses,
				RequestURLPath: "/v1/responses", IsChannelTest: true,
				ChannelMeta: &relaycommon.ChannelMeta{
					ChannelType: constant.ChannelTypeOpenAI, ApiType: constant.APITypeOpenAI,
					ChannelBaseUrl: upstream.URL, ApiKey: "handshake-channel-key",
					ChannelKeyProtocol: dto.ChannelEndpointResponses,
				},
			}
			if tc.local {
				info.ChannelKeyProtocol = dto.ChannelEndpointChat
			}
			conn, err := channel.DoWssRequest(&openai.Adaptor{}, c, info, nil)
			if conn != nil {
				t.Cleanup(func() { assert.NoError(t, conn.Close()) })
			}
			require.Error(t, err)
			assert.Nil(t, conn)
			var apiErr *types.NewAPIError
			require.ErrorAs(t, err, &apiErr)
			assert.Equal(t, tc.internal, apiErr.StatusCode)
			if tc.upstream != 0 {
				wire := takeChannelDiagnostic(t, requests)
				assert.Equal(t, "/v1/responses", wire.path)
				assert.Equal(t, "websocket", strings.ToLower(wire.headers.Get("Upgrade")), "the status originates from a real WebSocket handshake")
			} else {
				assert.Empty(t, requests, "a local failure does not dispatch a handshake")
			}
			wrapped := types.NewError(fmt.Errorf("relay dispatch: %w", err), types.ErrorCodeDoRequestFailed)
			assert.Same(t, apiErr, wrapped, "relay wrapping preserves the original carrier")
			service.ResetStatusCode(wrapped, fmt.Sprintf(`{"%d":%d}`, tc.internal, tc.mapped))
			assert.Equal(t, tc.mapped, wrapped.StatusCode, "internal policy retains its mapped status")
			projected := service.PrepareSafeClientError(c, wrapped)
			require.NotNil(t, projected)
			wantStatus := tc.mapped
			if tc.upstream != 0 {
				wantStatus = tc.upstream
			}
			assert.Equal(t, wantStatus, projected.StatusCode, "only a received handshake response restores its true outbound status")
			for _, current := range []*types.NewAPIError{wrapped, projected} {
				status, received := current.GetUpstreamStatusCode()
				assert.Equal(t, tc.upstream != 0, received)
				assert.Equal(t, tc.upstream, status)
				payload := map[string]any{"type": "error"}
				service.AddOutboundUpstreamStatus(payload, current)
				if tc.upstream == 0 {
					assert.Nil(t, current.UpstreamStatusCode, "local policy status is not evidence of an upstream response")
					assert.Equal(t, map[string]any{"type": "error"}, payload)
				} else {
					require.NotNil(t, current.UpstreamStatusCode)
					assert.Equal(t, tc.upstream, *current.UpstreamStatusCode)
					assert.Equal(t, map[string]any{"type": "error", "upstream_status": tc.upstream}, payload)
				}
			}
			assert.Equal(t, tc.mapped, wrapped.StatusCode, "outbound projection does not mutate the policy error")
		})
	}
}

const channelDiagnosticChatReply = `{"id":"chatcmpl-test","object":"chat.completion","model":"gpt-4.1","choices":[{"index":0,"message":{"role":"assistant","content":"12 34 56"},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15}}`
const channelDiagnosticResponsesReply = `{"id":"resp-test","object":"response","status":"completed","model":"gpt-4.1","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"12 34 56"}]}],"usage":{"input_tokens":10,"output_tokens":5,"total_tokens":15}}`

type channelDiagnosticWire struct {
	path    string
	headers http.Header
	body    []byte
}

func captureChannelDiagnostic(r *http.Request) channelDiagnosticWire {
	body, _ := io.ReadAll(r.Body)
	return channelDiagnosticWire{path: r.URL.Path, headers: r.Header.Clone(), body: body}
}

func takeChannelDiagnostic(t *testing.T, requests <-chan channelDiagnosticWire) channelDiagnosticWire {
	t.Helper()
	select {
	case wire := <-requests:
		return wire
	default:
		t.Fatal("no request reached the selected upstream")
		return channelDiagnosticWire{}
	}
}

func TestChannelTestPromptOverridesOnlyTheUserMessage(t *testing.T) {
	userID := setupChannelDiagnosticRequests(t)
	requests := make(chan channelDiagnosticWire, 1)
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		requests <- captureChannelDiagnostic(r)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, channelDiagnosticChatReply)
	}))
	t.Cleanup(upstream.Close)
	selected := &model.Channel{
		Type: constant.ChannelTypeOpenAI, Name: "diagnostic-test-prompt", Key: "unselected-prompt-key\nselected-prompt-key",
		Models: "gpt-4.1", Group: "default", Status: common.ChannelStatusEnabled, BaseURL: &upstream.URL,
		ChannelInfo: model.ChannelInfo{IsMultiKey: true, MultiKeySize: 2, MultiKeyMode: constant.MultiKeyModePolling},
	}
	require.NoError(t, selected.Insert())
	t.Cleanup(func() { require.NoError(t, selected.Delete()) })
	for _, tc := range []struct {
		name        string
		prompt      *string
		wantMessage string
		rejected    bool
	}{
		{name: "custom prompt reaches the upstream body", prompt: lo.ToPtr(" \n reply with 42 \t "), wantMessage: "reply with 42"},
		{name: "prompt preserves quotes newlines reserved characters and Unicode", prompt: lo.ToPtr("Say \"hello\"\n测试 👋 + & = # ?"), wantMessage: "Say \"hello\"\n测试 👋 + & = # ?"},
		{name: "absent prompt keeps the built-in message", wantMessage: "hi"},
		{name: "empty prompt keeps the built-in message", prompt: lo.ToPtr(""), wantMessage: "hi"},
		{name: "blank prompt keeps the built-in message", prompt: lo.ToPtr(" \n\t "), wantMessage: "hi"},
		{name: "unchanged prompt keeps the built-in message", prompt: lo.ToPtr(" \n hi \t "), wantMessage: "hi"},
		{name: "prompt at the length limit is accepted", prompt: lo.ToPtr(strings.Repeat("a", 4000)), wantMessage: strings.Repeat("a", 4000)},
		{name: "length limit counts characters not bytes", prompt: lo.ToPtr(strings.Repeat("测", 4000)), wantMessage: strings.Repeat("测", 4000)},
		{name: "length limit counts astral characters once after trimming", prompt: lo.ToPtr(" \n" + strings.Repeat("😀", 4000) + "\t "), wantMessage: strings.Repeat("😀", 4000)},
		{name: "too long ASCII prompt is rejected before dispatch", prompt: lo.ToPtr(strings.Repeat("a", 4001)), rejected: true},
		{name: "too long Unicode prompt is rejected before dispatch", prompt: lo.ToPtr(strings.Repeat("😀", 4001)), rejected: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before := calls.Load()
			query := url.Values{"model": {"gpt-4.1"}, "endpoint_type": {"openai"}, "key_index": {"1"}}
			if tc.prompt != nil {
				query.Set("prompt", *tc.prompt)
			}
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequestWithContext(t.Context(), http.MethodGet,
				fmt.Sprintf("/api/channel/test/%d?%s", selected.Id, query.Encode()), nil)
			c.Request.Header.Set("Accept-Language", i18n.LangZhCN)
			c.Params = gin.Params{{Key: "id", Value: fmt.Sprint(selected.Id)}}
			c.Set("id", userID)
			TestChannel(c)
			require.Equal(t, http.StatusOK, w.Code)
			var response struct {
				Success       bool           `json:"success"`
				Message       string         `json:"message"`
				MessageKey    string         `json:"message_key"`
				MessageParams map[string]int `json:"message_params"`
			}
			require.NoError(t, common.Unmarshal(w.Body.Bytes(), &response))
			if tc.rejected {
				assert.False(t, response.Success)
				assert.Equal(t, "The test prompt must be at most 4000 characters", response.Message)
				assert.Equal(t, "The test prompt must be at most {{max}} characters", response.MessageKey)
				assert.Equal(t, map[string]int{"max": 4000}, response.MessageParams)
				assert.Equal(t, before, calls.Load(), "a rejected prompt must not dispatch")
				assert.Empty(t, requests)
				// Drain baseline's unexpected request too, so later named cases do
				// not hang behind the behavior that this assertion identifies.
				select {
				case <-requests:
				default:
				}
				return
			}
			require.True(t, response.Success, w.Body.String())
			assert.Equal(t, before+1, calls.Load())
			wire := takeChannelDiagnostic(t, requests)
			assert.Equal(t, "/v1/chat/completions", wire.path)
			assert.Equal(t, "Bearer selected-prompt-key", wire.headers.Get("Authorization"))
			want, err := common.Marshal(map[string]any{
				"model": "gpt-4.1", "messages": []dto.Message{{Role: "user", Content: tc.wantMessage}},
				"stream": false, "max_tokens": 16,
			})
			require.NoError(t, err)
			assert.JSONEq(t, string(want), string(wire.body), "only the user message may differ")
			assert.Empty(t, requests)
		})
	}
}

func TestChannelTestPromptPreservesEndpointDefaults(t *testing.T) {
	const custom = "Custom diagnostic instruction 👋"
	customJSON, err := common.Marshal(custom)
	require.NoError(t, err)
	for _, tc := range []struct {
		name        string
		model       string
		endpoint    constant.EndpointType
		automatic   bool
		stream      bool
		defaultText string
		defaultJSON string
	}{
		{name: "Chat", model: "gpt-4.1", endpoint: constant.EndpointTypeOpenAI, automatic: true, defaultText: "hi", defaultJSON: `{"model":"gpt-4.1","messages":[{"role":"user","content":"hi"}],"stream":false,"max_tokens":16}`},
		{name: "stream Chat", model: "gpt-4.1", endpoint: constant.EndpointTypeOpenAI, stream: true, defaultText: "hi", defaultJSON: `{"model":"gpt-4.1","messages":[{"role":"user","content":"hi"}],"stream":true,"max_tokens":16,"stream_options":{"include_usage":true}}`},
		{name: "automatic reasoning", model: "o3-mini", endpoint: constant.EndpointTypeOpenAI, automatic: true, defaultText: "hi", defaultJSON: `{"model":"o3-mini","messages":[{"role":"user","content":"hi"}],"stream":false,"max_completion_tokens":16}`},
		{name: "automatic thinking Claude", model: "claude-thinking", endpoint: constant.EndpointTypeOpenAI, automatic: true, defaultText: "hi", defaultJSON: `{"model":"claude-thinking","messages":[{"role":"user","content":"hi"}],"stream":false}`},
		{name: "automatic thinking", model: "model-thinking", endpoint: constant.EndpointTypeOpenAI, automatic: true, defaultText: "hi", defaultJSON: `{"model":"model-thinking","messages":[{"role":"user","content":"hi"}],"stream":false,"max_tokens":50}`},
		{name: "automatic Gemini chat", model: "gemini-model", endpoint: constant.EndpointTypeOpenAI, automatic: true, defaultText: "hi", defaultJSON: `{"model":"gemini-model","messages":[{"role":"user","content":"hi"}],"stream":false,"max_tokens":3000}`},
		{name: "Responses", model: "gpt-4.1", endpoint: constant.EndpointTypeOpenAIResponse, defaultText: "hi", defaultJSON: `{"model":"gpt-4.1","input":[{"role":"user","content":"hi"}],"stream":false}`},
		{name: "stream Responses", model: "gpt-4.1", endpoint: constant.EndpointTypeOpenAIResponse, stream: true, defaultText: "hi", defaultJSON: `{"model":"gpt-4.1","input":[{"role":"user","content":"hi"}],"stream":true}`},
		{name: "Responses compaction", model: "gpt-4.1", endpoint: constant.EndpointTypeOpenAIResponseCompact, defaultText: "hi", defaultJSON: `{"model":"gpt-4.1","input":[{"role":"user","content":"hi"}]}`},
		{name: "Messages", model: "test-model", endpoint: constant.EndpointTypeAnthropic, defaultText: "hi", defaultJSON: `{"model":"test-model","messages":[{"role":"user","content":"hi"}],"stream":false,"max_tokens":16}`},
		{name: "Gemini", model: "test-model", endpoint: constant.EndpointTypeGemini, defaultText: "hi", defaultJSON: `{"contents":[{"role":"user","parts":[{"text":"hi"}]}],"generationConfig":{"maxOutputTokens":3000}}`},
		{name: "embeddings", model: "test-model", endpoint: constant.EndpointTypeEmbeddings, defaultText: "hello world", defaultJSON: `{"model":"test-model","input":["hello world"]}`},
		{name: "image generation", model: "test-model", endpoint: constant.EndpointTypeImageGeneration, defaultText: "a cute cat", defaultJSON: `{"model":"test-model","prompt":"a cute cat","n":1,"size":"1024x1024"}`},
		{name: "rerank", model: "test-model", endpoint: constant.EndpointTypeJinaRerank, defaultText: "What is Deep Learning?", defaultJSON: `{"model":"test-model","query":"What is Deep Learning?","documents":["Deep Learning is a subset of machine learning.","Machine learning is a field of artificial intelligence."],"top_n":2}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// These use the existing builder signature; no new feature symbol
			// is required to compile and observe the baseline's behavior.
			for _, prompt := range []*testPrompt{nil, {Prompt: custom}} {
				request := buildTestRequest(tc.model, tc.endpoint, tc.automatic, tc.stream, prompt)
				require.NotNil(t, request)
				encoded, err := common.Marshal(request)
				require.NoError(t, err)
				want := tc.defaultJSON
				if prompt != nil {
					defaultJSON, err := common.Marshal(tc.defaultText)
					require.NoError(t, err)
					want = strings.Replace(tc.defaultJSON, string(defaultJSON), string(customJSON), 1)
				}
				assert.JSONEq(t, want, string(encoded), "compare the entire envelope, including every role, message, part and sibling field")
			}
		})
	}
}

func TestChannelTestPromptDefaultEquivalentsKeepEndpointInput(t *testing.T) {
	userID := setupChannelDiagnosticRequests(t)
	requests := make(chan channelDiagnosticWire, 1)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests <- captureChannelDiagnostic(r)
		// The dispatch envelope is the subject here; stop before response
		// conversion or settlement on every endpoint, with the same refusal.
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusForbidden)
		_, _ = io.WriteString(w, `{"error":{"message":"prompt envelope reached","type":"fixture_refusal","code":"fixture_refusal"}}`)
	}))
	t.Cleanup(upstream.Close)
	selected := &model.Channel{
		Type: constant.ChannelTypeOpenAI, Name: "prompt-endpoint-defaults", Key: "prompt-first\nprompt-selected",
		Models: "gpt-4.1", Group: "default", Status: common.ChannelStatusEnabled, BaseURL: &upstream.URL,
		ChannelInfo: model.ChannelInfo{IsMultiKey: true, MultiKeySize: 2},
	}
	require.NoError(t, selected.Insert())
	t.Cleanup(func() { require.NoError(t, selected.Delete()) })
	for _, tc := range []struct {
		endpoint, path, body string
	}{
		{endpoint: "openai", path: "/v1/chat/completions", body: `{"model":"gpt-4.1","messages":[{"role":"user","content":"hi"}],"stream":false,"max_tokens":16}`},
		{endpoint: "openai-response", path: "/v1/responses", body: `{"model":"gpt-4.1","input":[{"role":"user","content":"hi"}],"stream":false}`},
		{endpoint: "openai-response-compact", path: "/v1/responses/compact", body: `{"model":"gpt-4.1","input":[{"role":"user","content":"hi"}]}`},
		{endpoint: "embeddings", path: "/v1/embeddings", body: `{"model":"gpt-4.1","input":["hello world"]}`},
		{endpoint: "image-generation", path: "/v1/images/generations", body: `{"model":"gpt-4.1","prompt":"a cute cat","n":1,"size":"1024x1024"}`},
		{endpoint: "jina-rerank", path: "/v1/rerank", body: `{"model":"gpt-4.1","query":"What is Deep Learning?","documents":["Deep Learning is a subset of machine learning.","Machine learning is a field of artificial intelligence."],"top_n":2}`},
	} {
		for _, value := range []*string{nil, lo.ToPtr(""), lo.ToPtr(" \n\t "), lo.ToPtr(" \n hi \t "), lo.ToPtr("Replacement input 👋")} {
			name := "omitted"
			if value != nil {
				name = fmt.Sprintf("%q", *value)
			}
			t.Run(tc.endpoint+"/"+name, func(t *testing.T) {
				query := url.Values{"model": {"gpt-4.1"}, "endpoint_type": {tc.endpoint}, "key_index": {"1"}}
				if value != nil {
					query.Set("prompt", *value)
				}
				w := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(w)
				c.Request = httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/channel/test/"+fmt.Sprint(selected.Id)+"?"+query.Encode(), nil)
				c.Params = gin.Params{{Key: "id", Value: fmt.Sprint(selected.Id)}}
				c.Set("id", userID)
				TestChannel(c)
				require.Equal(t, http.StatusOK, w.Code)
				assert.False(t, gjson.Get(w.Body.String(), "success").Bool(), "the upstream refusal remains a failed diagnostic")
				wire := takeChannelDiagnostic(t, requests)
				assert.Equal(t, tc.path, wire.path)
				assert.Equal(t, "Bearer prompt-selected", wire.headers.Get("Authorization"))
				want := tc.body
				if value != nil && *value == "Replacement input 👋" {
					for _, original := range []string{`"hi"`, `"hello world"`, `"a cute cat"`, `"What is Deep Learning?"`} {
						if strings.Contains(want, original) {
							want = strings.Replace(want, original, `"Replacement input 👋"`, 1)
							break
						}
					}
				}
				assert.JSONEq(t, want, string(wire.body))
				assert.Empty(t, requests, "prompt input adds no retries")
			})
		}
	}
}

func TestChannelTestPromptResponsesRetainsManualPolicy(t *testing.T) {
	userID := setupChannelDiagnosticRequests(t)
	const custom = "Reply with \"OK\"\n测试 👋 + & = # ?"
	// A successful manual reply just beyond the fingerprint-only 64 KiB
	// envelope bound must retain the existing manual diagnostic behavior.
	largeReply := strings.Replace(channelDiagnosticResponsesReply, "12 34 56", strings.Repeat("x", (64<<10)+1), 1)
	for _, tc := range []struct {
		name, endpoint, override, wantLimit string
	}{
		{name: "native manual Responses has no new cap", endpoint: "openai-response"},
		{name: "native manual Responses keeps an administrator cap", endpoint: "openai-response", override: `{"max_output_tokens":9000}`, wantLimit: `,"max_output_tokens":9000`},
		{name: "automatic Chat converts to declared Responses with its existing cap", wantLimit: `,"max_output_tokens":16`},
		{name: "automatic Chat keeps the pre-conversion override", override: `{"max_tokens":37}`, wantLimit: `,"max_output_tokens":37`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			requests := make(chan channelDiagnosticWire, 1)
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests <- captureChannelDiagnostic(r)
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, largeReply)
			}))
			t.Cleanup(upstream.Close)
			selected := &model.Channel{
				Type: constant.ChannelTypeOpenAI, Name: "prompt-responses-policy", Key: "unselected-prompt-key\nselected-prompt-key",
				Models: "gpt-4.1", Group: "default", Status: common.ChannelStatusEnabled, BaseURL: &upstream.URL,
				Setting:      lo.ToPtr(`{"supported_endpoints":["responses"],"system_prompt":"retained channel instruction"}`),
				ModelMapping: lo.ToPtr(`{"gpt-4.1":"gpt-5.1"}`), ParamOverride: &tc.override,
				HeaderOverride: lo.ToPtr(`{"X-Prompt-Policy":"retained:{api_key}"}`),
				ChannelInfo:    model.ChannelInfo{IsMultiKey: true, MultiKeySize: 2},
			}
			require.NoError(t, selected.Insert())
			t.Cleanup(func() { require.NoError(t, selected.Delete()) })
			for _, value := range []*string{nil, lo.ToPtr(" \n " + custom + " \t ")} {
				query := url.Values{"model": {"gpt-4.1"}, "key_index": {"1"}}
				if tc.endpoint != "" {
					query.Set("endpoint_type", tc.endpoint)
				}
				message := "hi"
				if value != nil {
					query.Set("prompt", *value)
					message = custom
				}
				w := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(w)
				c.Request = httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/channel/test/"+fmt.Sprint(selected.Id)+"?"+query.Encode(), nil)
				c.Params = gin.Params{{Key: "id", Value: fmt.Sprint(selected.Id)}}
				c.Set("id", userID)
				TestChannel(c)
				require.Equal(t, http.StatusOK, w.Code)
				require.True(t, gjson.Get(w.Body.String(), "success").Bool(), w.Body.String())
				assert.True(t, gjson.Get(w.Body.String(), "response_body_truncated").Bool(), "only the retained 16 KiB detail is bounded; the manual request still succeeds")
				wire := takeChannelDiagnostic(t, requests)
				assert.Equal(t, "/v1/responses", wire.path)
				assert.Equal(t, "Bearer selected-prompt-key", wire.headers.Get("Authorization"))
				assert.Equal(t, "retained:selected-prompt-key", wire.headers.Get("X-Prompt-Policy"))
				messageJSON, err := common.Marshal(message)
				require.NoError(t, err)
				want := `{"model":"gpt-5.1","input":[{"role":"user","content":` + string(messageJSON) + `}],"instructions":"retained channel instruction","stream":false` + tc.wantLimit + `}`
				assert.JSONEq(t, want, string(wire.body), "manual text is not a trusted fingerprint instruction or output-budget marker")
				assert.Empty(t, requests)
			}
			var logs []model.Log
			require.NoError(t, model.LOG_DB.Where("channel_id = ? AND type = ?", selected.Id, model.LogTypeConsume).Find(&logs).Error)
			require.Len(t, logs, 2, "each completed manual run retains exactly one diagnostic usage record")
			for _, log := range logs {
				assert.Equal(t, "gpt-4.1", log.ModelName)
				assert.Equal(t, 10, log.PromptTokens)
				assert.Equal(t, 5, log.CompletionTokens)
			}
		})
	}
}

func TestChannelTestPromptStableKeyScope(t *testing.T) {
	userID := setupChannelDiagnosticRequests(t)
	require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(`{"gpt-4.1":1,"gpt-5.1":1,"key-only":1}`))
	const custom = "Use only the selected allocation 👋"
	requests := make(chan channelDiagnosticWire, 1)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests <- captureChannelDiagnostic(r)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, channelDiagnosticChatReply)
	}))
	t.Cleanup(upstream.Close)
	selected := &model.Channel{
		Type: constant.ChannelTypeOpenAI, Name: "prompt-stable-Key", Key: "prompt-sibling\nprompt-selected",
		Models: "gpt-4.1", Group: "default", Status: common.ChannelStatusEnabled, BaseURL: &upstream.URL,
		Setting: lo.ToPtr(`{"supported_endpoints":["chat"]}`),
		ChannelInfo: model.ChannelInfo{IsMultiKey: true, MultiKeySize: 2,
			MultiKeyScopeModes: map[int]string{1: "allowlist"}, MultiKeyModels: map[int][]string{1: {"key-only"}},
			MultiKeyModelMappings: map[int]string{1: `{"key-only":"gpt-5.1"}`}},
	}
	require.NoError(t, selected.Insert())
	t.Cleanup(func() { require.NoError(t, selected.Delete()) })
	allocation, ok := selected.ChannelAllocationByPosition(1)
	require.True(t, ok)
	for _, tc := range []struct {
		name, model, scope string
		index              int
		revision           int64
		wantSuccess        bool
	}{
		{name: "Key-only saved model", model: "key-only", scope: "key", index: 1, revision: allocation.Revision, wantSuccess: true},
		{name: "stale revision", model: "key-only", scope: "key", index: 1, revision: allocation.Revision + 1},
		{name: "wrong index", model: "key-only", scope: "key", index: 0, revision: allocation.Revision},
		{name: "custom prompt cannot bypass Key scope", model: "gpt-4.1", scope: "key", index: 1, revision: allocation.Revision},
		{name: "explicit all-channel scope retains the named allocation", model: "gpt-4.1", scope: "all", index: 1, revision: allocation.Revision, wantSuccess: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			query := url.Values{"model": {tc.model}, "endpoint_type": {"openai"}, "model_scope": {tc.scope},
				"key_index": {fmt.Sprint(tc.index)}, "key_entry_id": {fmt.Sprint(allocation.EntryID)}, "expected_rev": {fmt.Sprint(tc.revision)}, "prompt": {" \n " + custom + " \t "}}
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/channel/test/"+fmt.Sprint(selected.Id)+"?"+query.Encode(), nil)
			c.Params = gin.Params{{Key: "id", Value: fmt.Sprint(selected.Id)}}
			c.Set("id", userID)
			c.Set("role", common.RoleRootUser)
			TestChannel(c)
			require.Equal(t, http.StatusOK, w.Code)
			require.Equal(t, tc.wantSuccess, gjson.Get(w.Body.String(), "success").Bool(), w.Body.String())
			if tc.wantSuccess {
				wire := takeChannelDiagnostic(t, requests)
				assert.Equal(t, "/v1/chat/completions", wire.path)
				assert.Equal(t, "Bearer prompt-selected", wire.headers.Get("Authorization"))
				upstreamModel := "gpt-5.1"
				if tc.scope == "all" {
					upstreamModel = "gpt-4.1"
				}
				wantLimit := "max_completion_tokens"
				if tc.scope == "all" {
					wantLimit = "max_tokens"
				}
				want, err := common.Marshal(map[string]any{"model": upstreamModel, "messages": []dto.Message{{Role: "user", Content: custom}}, "stream": false, wantLimit: 16})
				require.NoError(t, err)
				assert.JSONEq(t, string(want), string(wire.body))
			}
			assert.Empty(t, requests, "rejected/stale selections cannot dispatch or fall back")
			stored, err := model.GetChannelById(selected.Id, true)
			require.NoError(t, err)
			assert.Equal(t, selected.Models, stored.Models)
			assert.Equal(t, selected.KeyEntryIDs, stored.KeyEntryIDs)
			assert.Equal(t, selected.KeyEntryRevisions, stored.KeyEntryRevisions)
			assert.Equal(t, selected.ChannelInfo, stored.ChannelInfo, "a per-run prompt never saves model scope or health")
		})
	}
}

func TestChannelTestPromptQueuedSelectionRetainsIdentity(t *testing.T) {
	userID := setupChannelDiagnosticRequests(t)
	type queuedPromptRequest struct{}
	const custom = "Queued instruction 👋"
	const callback = "test:channel_prompt_queued_identity"
	for _, mutation := range []string{"none", "credential", "revision"} {
		t.Run(mutation, func(t *testing.T) {
			requests := make(chan channelDiagnosticWire, 2)
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests <- captureChannelDiagnostic(r)
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, channelDiagnosticChatReply)
			}))
			t.Cleanup(upstream.Close)
			selected := &model.Channel{
				Type: constant.ChannelTypeOpenAI, Name: "queued-prompt-" + mutation, Key: "queued-sibling\nqueued-selected",
				Models: "gpt-4.1", Group: "default", Status: common.ChannelStatusEnabled, BaseURL: &upstream.URL,
				Setting:     lo.ToPtr(`{"max_concurrent_requests":1,"supported_endpoints":["chat"]}`),
				ChannelInfo: model.ChannelInfo{IsMultiKey: true, MultiKeySize: 2},
			}
			require.NoError(t, selected.Insert())
			t.Cleanup(func() { require.NoError(t, selected.Delete()) })
			allocation, ok := selected.ChannelAllocationByPosition(1)
			require.True(t, ok)
			held, apiErr := service.AcquireAllocationChannelCapacity(t.Context(), allocation)
			require.Nil(t, apiErr)
			t.Cleanup(held.Release)
			read := make(chan struct{}, 1)
			queries := model.DB.Callback().Query()
			require.NoError(t, queries.After("gorm:query").Register(callback, func(tx *gorm.DB) {
				if row, ok := tx.Statement.Dest.(*model.Channel); ok && row.Id == selected.Id && tx.Statement.Context.Value(queuedPromptRequest{}) != nil {
					select {
					case read <- struct{}{}:
					default:
					}
				}
			}))
			t.Cleanup(func() { require.NoError(t, queries.Remove(callback)) })
			ctx, cancel := context.WithTimeout(context.WithValue(t.Context(), queuedPromptRequest{}, true), 10*time.Second)
			query := url.Values{"model": {"gpt-4.1"}, "endpoint_type": {"openai"}, "key_index": {"1"},
				"key_entry_id": {fmt.Sprint(allocation.EntryID)}, "expected_rev": {fmt.Sprint(allocation.Revision)}, "prompt": {" \n " + custom + " \t "}}
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequestWithContext(ctx, http.MethodGet, "/api/channel/test/"+fmt.Sprint(selected.Id)+"?"+query.Encode(), nil)
			c.Params = gin.Params{{Key: "id", Value: fmt.Sprint(selected.Id)}}
			c.Set("id", userID)
			finished := make(chan struct{})
			t.Cleanup(func() { cancel(); <-finished })
			go func() {
				defer close(finished)
				TestChannel(c)
			}()
			select {
			case <-read:
			case <-ctx.Done():
				t.Fatal("custom-prompt diagnostic did not attempt admission into the held pool")
			}
			if mutation != "none" {
				_, err := model.UpdateChannelKeyAllocations(selected.Id, 0, func(entries []model.ChannelKeyEntry) ([]model.ChannelKeyEntry, []model.ChannelKeyEntry, error) {
					if mutation == "credential" {
						entries[1].Key = "queued-replacement"
					}
					entries[1].ConfigRevision++
					return entries, nil, nil
				})
				require.NoError(t, err)
			}
			assert.Empty(t, requests, "a full selected pool dispatches nothing before release")
			held.Release()
			select {
			case <-finished:
			case <-ctx.Done():
				t.Fatal("custom-prompt diagnostic did not finish after the held pool released")
			}
			require.Equal(t, http.StatusOK, w.Code)
			var response struct {
				Success   bool            `json:"success"`
				ErrorCode types.ErrorCode `json:"error_code"`
			}
			require.NoError(t, common.Unmarshal(w.Body.Bytes(), &response))
			assert.Equal(t, mutation == "none", response.Success, w.Body.String())
			if mutation == "none" {
				wire := takeChannelDiagnostic(t, requests)
				assert.Equal(t, "/v1/chat/completions", wire.path)
				assert.Equal(t, "Bearer queued-selected", wire.headers.Get("Authorization"))
				assert.JSONEq(t, `{"model":"gpt-4.1","messages":[{"role":"user","content":"Queued instruction 👋"}],"stream":false,"max_tokens":16}`, string(wire.body))
			} else {
				assert.Equal(t, types.ErrorCodeChannelKeyScopeUnsatisfied, response.ErrorCode)
			}
			assert.Empty(t, requests, "queued credential/revision changes never select a sibling or replacement")
			sample := service.ReadChannelConcurrency(t.Context(), []int{selected.Id})[selected.Id]
			require.NotNil(t, sample.Current)
			assert.Zero(t, *sample.Current)
		})
	}
}

func TestChannelTestStableKeyIdentityAdmissionFence(t *testing.T) {
	userID := setupChannelDiagnosticRequests(t)
	const firstKey, secondKey = "test-identity-first", "test-identity-second"
	requests := make(chan channelDiagnosticWire, 4)
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		requests <- captureChannelDiagnostic(r)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, channelDiagnosticChatReply)
	}))
	t.Cleanup(upstream.Close)
	selected := &model.Channel{
		Type: constant.ChannelTypeOpenAI, Name: "diagnostic-stable-key", Key: firstKey + "\n" + secondKey,
		Models: "gpt-4.1", Group: "default", Status: common.ChannelStatusEnabled, BaseURL: &upstream.URL,
		Setting:     lo.ToPtr(`{"max_concurrent_requests":1,"supported_endpoints":["chat"]}`),
		ChannelInfo: model.ChannelInfo{IsMultiKey: true, MultiKeySize: 2, MultiKeyMode: constant.MultiKeyModePolling},
	}
	require.NoError(t, selected.Insert())
	t.Cleanup(func() { require.NoError(t, selected.Delete()) })
	selected, err := model.GetChannelById(selected.Id, true)
	require.NoError(t, err)
	allocation, ok := selected.ChannelAllocationByPosition(1)
	require.True(t, ok)
	require.Positive(t, allocation.EntryID)
	require.Positive(t, allocation.Revision)
	id, revision := fmt.Sprint(allocation.EntryID), fmt.Sprint(allocation.Revision)
	pair := "key_entry_id=" + id + "&expected_rev=" + revision
	const staleMessage = "Channel key configuration changed, reload and retry"
	for _, tc := range []struct {
		name, query, wantKey, wantMessage string
	}{
		{name: "selected identity and index", query: "key_index=1&" + pair, wantKey: secondKey},
		{name: "identity without index", query: pair, wantKey: secondKey},
		{name: "legacy index only", query: "key_index=1", wantKey: secondKey},
		{name: "missing revision", query: "key_entry_id=" + id, wantMessage: "Invalid parameters"},
		{name: "missing identity", query: "expected_rev=" + revision, wantMessage: "Invalid parameters"},
		{name: "empty identity", query: "key_entry_id=&expected_rev=" + revision, wantMessage: "Invalid parameters"},
		{name: "empty revision", query: "key_entry_id=" + id + "&expected_rev=", wantMessage: "Invalid parameters"},
		{name: "repeated identity", query: pair + "&key_entry_id=" + id, wantMessage: "Invalid parameters"},
		{name: "repeated revision", query: pair + "&expected_rev=" + revision, wantMessage: "Invalid parameters"},
		{name: "invalid escapes must not become automatic selection", query: "key_entry_id=%ZZ&expected_rev=%ZZ", wantMessage: "Invalid parameters"},
		{name: "semicolon must not discard the identity pair", query: "key_entry_id=" + id + ";expected_rev=" + revision, wantMessage: "Invalid parameters"},
		{name: "malformed identity", query: "key_entry_id=invalid&expected_rev=" + revision, wantMessage: "Invalid parameters"},
		{name: "malformed revision", query: "key_entry_id=" + id + "&expected_rev=1.0", wantMessage: "Invalid parameters"},
		{name: "noncanonical identity", query: "key_entry_id=0" + id + "&expected_rev=" + revision, wantMessage: "Invalid parameters"},
		{name: "noncanonical revision", query: "key_entry_id=" + id + "&expected_rev=0" + revision, wantMessage: "Invalid parameters"},
		{name: "signed identity", query: "key_entry_id=%2B" + id + "&expected_rev=" + revision, wantMessage: "Invalid parameters"},
		{name: "whitespace revision", query: "key_entry_id=" + id + "&expected_rev=%20" + revision, wantMessage: "Invalid parameters"},
		{name: "zero identity", query: "key_entry_id=0&expected_rev=" + revision, wantMessage: "Invalid parameters"},
		{name: "zero revision", query: "key_entry_id=" + id + "&expected_rev=0", wantMessage: "Invalid parameters"},
		{name: "negative identity", query: "key_entry_id=-1&expected_rev=" + revision, wantMessage: "Invalid parameters"},
		{name: "negative revision", query: "key_entry_id=" + id + "&expected_rev=-1", wantMessage: "Invalid parameters"},
		{name: "identity overflow", query: "key_entry_id=9223372036854775808&expected_rev=" + revision, wantMessage: "Invalid parameters"},
		{name: "revision overflow", query: "key_entry_id=" + id + "&expected_rev=9223372036854775808", wantMessage: "Invalid parameters"},
		{name: "stale revision", query: "key_entry_id=" + id + "&expected_rev=" + fmt.Sprint(allocation.Revision+1), wantMessage: staleMessage},
		{name: "missing allocation", query: "key_entry_id=9223372036854775807&expected_rev=" + revision, wantMessage: staleMessage},
		{name: "index belongs to another allocation", query: "key_index=0&" + pair, wantMessage: staleMessage},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before := calls.Load()
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/channel/test/"+fmt.Sprint(selected.Id)+"?model=gpt-4.1&endpoint_type=openai&"+tc.query, nil)
			c.Params = gin.Params{{Key: "id", Value: fmt.Sprint(selected.Id)}}
			c.Set("id", userID)
			TestChannel(c)
			require.Equal(t, http.StatusOK, w.Code)
			var response struct {
				Success   bool            `json:"success"`
				Message   string          `json:"message"`
				ErrorCode types.ErrorCode `json:"error_code"`
			}
			require.NoError(t, common.Unmarshal(w.Body.Bytes(), &response))
			assert.Equal(t, tc.wantKey != "", response.Success, w.Body.String())
			assert.Equal(t, tc.wantMessage, response.Message)
			if tc.wantKey == "" {
				assert.Equal(t, before, calls.Load(), "invalid selections must not fall back to another credential")
				assert.Empty(t, requests)
				if tc.wantMessage == staleMessage {
					assert.Equal(t, types.ErrorCodeInvalidRequest, response.ErrorCode)
				}
				return
			}
			assert.Equal(t, before+1, calls.Load())
			wire := takeChannelDiagnostic(t, requests)
			assert.Equal(t, "/v1/chat/completions", wire.path)
			assert.Equal(t, "Bearer "+tc.wantKey, wire.headers.Get("Authorization"))
			assert.Equal(t, "gpt-4.1", gjson.GetBytes(wire.body, "model").String())
			assert.Empty(t, requests, "a selected-key test dispatches only once")
		})
	}

	t.Run("automatic selection remains unchanged", func(t *testing.T) {
		before := calls.Load()
		// Use the existing automatic caller, without the handler's asynchronous
		// channel-latency write, so teardown cannot race a detached DB update.
		result := testChannel(t.Context(), selected, userID, "gpt-4.1", "openai", false, -1)
		require.NoError(t, result.localErr)
		require.Nil(t, result.newAPIError)
		assert.Equal(t, before+1, calls.Load())
		wire := takeChannelDiagnostic(t, requests)
		assert.Equal(t, "Bearer "+firstKey, wire.headers.Get("Authorization"))
		assert.Empty(t, requests)
	})

	for _, tc := range []struct {
		name           string
		legacy, revise bool
	}{
		{name: "identity reorder after admission"},
		{name: "legacy index reorder after admission", legacy: true},
		{name: "configuration revision after admission", revise: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			snapshot, err := model.GetChannelById(selected.Id, true)
			require.NoError(t, err)
			allocation, ok := snapshot.ChannelAllocationByPosition(1)
			require.True(t, ok)
			spec := channelTestSpec{
				userID: userID, model: "gpt-4.1", endpoint: "openai", keyIndex: 1,
				keyEntryID: allocation.EntryID, keyEntryRevision: allocation.Revision,
			}
			if tc.legacy {
				spec.keyEntryID, spec.keyEntryRevision = 0, 0
			}
			pinned, err := pinChannelTestKey(snapshot, spec.keyIndex, spec.keyEntryID, spec.keyEntryRevision, spec.model)
			require.NoError(t, err)
			require.NotNil(t, pinned)
			lease, apiErr := service.AcquireChannelCapacity(t.Context(), snapshot.Id, snapshot.GetSetting())
			require.Nil(t, apiErr)
			t.Cleanup(lease.Release)
			_, err = model.UpdateChannelKeyAllocations(snapshot.Id, snapshot.ChannelInfo.KeyEntryRevision, func(entries []model.ChannelKeyEntry) ([]model.ChannelKeyEntry, []model.ChannelKeyEntry, error) {
				if tc.revise {
					// Keep the same credential, index and permitted model. Only the
					// selected allocation's configuration revision becomes stale.
					entries[1].ScopeMode = "allowlist"
					if err := entries[1].SetKeyModels([]string{"gpt-4.1"}); err != nil {
						return nil, nil, err
					}
					entries[1].ConfigRevision++
				} else {
					entries[0], entries[1] = entries[1], entries[0]
				}
				return entries, nil, nil
			})
			require.NoError(t, err)
			current, err := model.GetChannelById(snapshot.Id, true)
			require.NoError(t, err)
			if tc.revise {
				require.Equal(t, allocation.EntryID, current.ChannelKeyEntryID(1))
				require.Equal(t, allocation.Key, current.GetKeys()[1])
				require.Greater(t, current.KeyEntryRevisions[1], allocation.Revision)
			} else {
				require.Equal(t, allocation.EntryID, current.ChannelKeyEntryID(0))
				require.Equal(t, allocation.Revision, current.KeyEntryRevisions[0])
				require.NotEqual(t, allocation.Key, current.GetKeys()[1])
			}
			before := calls.Load()
			result := runAdmittedChannelTest(t.Context(), lease, current, spec, pinned, true)
			require.EqualError(t, result.localErr, staleMessage)
			var keyErr *channelTestKeyError
			require.ErrorAs(t, result.localErr, &keyErr)
			assert.Equal(t, types.ErrorCodeInvalidRequest, keyErr.code)
			assert.Equal(t, before, calls.Load(), "the admitted request must not use the moved key or its replacement")
			assert.Empty(t, requests)
			sample := service.ReadChannelConcurrency(t.Context(), []int{selected.Id})[selected.Id]
			require.NotNil(t, sample.Current)
			assert.Zero(t, *sample.Current, "stale selection rejection releases the admitted capacity")
		})
	}
}

func TestChannelDiagnosticEndpointPolicy(t *testing.T) {
	userID := setupChannelDiagnosticRequests(t)
	for _, tc := range []struct {
		name, setting, endpoint, wantPath       string
		scheduled, passthrough, preferResponses bool
	}{
		{name: "manual auto", setting: `{"supported_endpoints":["responses"]}`, wantPath: "/v1/responses"},
		{name: "scheduled auto", setting: `{"supported_endpoints":["responses"]}`, scheduled: true, wantPath: "/v1/responses"},
		{name: "no declaration retains chat", setting: `{}`, wantPath: "/v1/chat/completions"},
		{name: "both follow global preference", setting: `{"supported_endpoints":["chat","responses"]}`, preferResponses: true, wantPath: "/v1/responses"},
		{name: "chat only overrides global preference", setting: `{"supported_endpoints":["chat"]}`, preferResponses: true, wantPath: "/v1/chat/completions"},
		{name: "explicit Responses cannot fall back to chat", setting: `{"supported_endpoints":["chat"]}`, endpoint: "openai-response"},
		{name: "explicit Gemini cannot upgrade to Responses", setting: `{"supported_endpoints":["responses"]}`, endpoint: "gemini"},
		{name: "automatic conversion conflicts with global passthrough", setting: `{"supported_endpoints":["responses"]}`, passthrough: true},
		{name: "invalid per-channel passthrough combination", setting: `{"supported_endpoints":["responses"],"pass_through_body_enabled":true}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			settings := model_setting.GetGlobalSettings()
			previous := *settings
			t.Cleanup(func() { *settings = previous })
			settings.PassThroughRequestEnabled = tc.passthrough
			settings.ChatCompletionsToResponsesPolicy = model_setting.ChatCompletionsToResponsesPolicy{
				Enabled: tc.preferResponses, AllChannels: true, ModelPatterns: []string{"^gpt-4.1$"},
			}
			requests := make(chan channelDiagnosticWire, 4)
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests <- captureChannelDiagnostic(r)
				w.Header().Set("Content-Type", "application/json")
				if r.URL.Path == "/v1/responses" {
					_, _ = io.WriteString(w, channelDiagnosticResponsesReply)
				} else {
					_, _ = io.WriteString(w, channelDiagnosticChatReply)
				}
			}))
			defer upstream.Close()
			selected := &model.Channel{Type: constant.ChannelTypeOpenAI, Name: "diagnostic-endpoint-policy", Key: "test-policy-key", Models: "gpt-4.1", Group: "default", Status: common.ChannelStatusEnabled, BaseURL: &upstream.URL, Setting: &tc.setting}
			require.NoError(t, selected.Insert())
			t.Cleanup(func() { require.NoError(t, selected.Delete()) })

			if tc.scheduled {
				summary := testChannelForHealthCheck(t.Context(), selected, userID, true, 10000)
				assert.Equal(t, channelTestSummary{Tested: 1, Succeeded: 1}, summary)
			} else {
				result := testChannel(t.Context(), selected, userID, "gpt-4.1", tc.endpoint, false, -1)
				if tc.wantPath == "" {
					require.NotNil(t, result.newAPIError)
					assert.Equal(t, http.StatusBadRequest, result.newAPIError.StatusCode)
				} else {
					require.NoError(t, result.localErr)
				}
			}
			var logs []model.Log
			require.NoError(t, model.LOG_DB.Where("channel_id = ? AND type = ?", selected.Id, model.LogTypeConsume).Find(&logs).Error)
			if tc.wantPath == "" {
				assert.Empty(t, requests, "unsupported requests are rejected before dispatch")
				assert.Empty(t, logs)
				return
			}
			wire := takeChannelDiagnostic(t, requests)
			assert.Equal(t, tc.wantPath, wire.path)
			assert.Contains(t, string(wire.body), `"hi"`)
			assert.Empty(t, requests)
			require.Len(t, logs, 1)
			assert.Equal(t, 10, logs[0].PromptTokens)
			assert.Equal(t, 5, logs[0].CompletionTokens)
		})
	}
}

const channelDiagnosticPlugins = `export const meta = {apiVersion: 1, key: "rp-diagnostic-wire", name: "Diagnostic wire", version: "1.0.0", author: {name: "Test"}};
export function request() {
  return {action: "continue", effects: [{type: "reasoning.set", effort: "high"}]};
}
export function outbound() {
  return {action: "continue", effects: [
    {type: "json.patch", ops: [{op: "add", path: "/metadata", value: {source: "plugin"}}]},
    {type: "header.patch", set: {"X-Plugin": "outbound", "X-Policy": "plugin"}}
  ]};
}
export function egress(ctx, req) {
  if (req.body.metadata && req.body.metadata.source === "override" && req.body.instructions === "channel prompt") {
    return {action: "continue"};
  }
  return {action: "reject", code: "policy.order", message: "Expected effective upstream body"};
}`

func TestChannelDiagnosticRequestPolicy(t *testing.T) {
	userID := setupChannelDiagnosticRequests(t)
	plugin, err := jsplugin.DefaultRegistry.Register(channelDiagnosticPlugins, jsplugin.Options{})
	require.NoError(t, err)
	t.Cleanup(func() { _ = jsplugin.DefaultRegistry.Unregister(plugin.Meta.Key) })
	previousInstances, err := common.Marshal(request_plugin_setting.GetInstances())
	require.NoError(t, err)
	setInstances := func(value string) {
		require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{request_plugin_setting.InstancesOption: value}))
	}
	t.Cleanup(func() { setInstances(string(previousInstances)) })
	setInstances(`[{"id":"diagnostic-wire","name":"Diagnostic wire","plugin":"rp-diagnostic-wire","enabled":true}]`)
	requests := make(chan channelDiagnosticWire, 2)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests <- captureChannelDiagnostic(r)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, channelDiagnosticResponsesReply)
	}))
	defer upstream.Close()
	selected := &model.Channel{
		Type: constant.ChannelTypeOpenAI, Name: "diagnostic-wire-policy", Key: "test-policy-key", Models: "gpt-4.1", Group: "default",
		Status: common.ChannelStatusEnabled, BaseURL: &upstream.URL,
		Setting:        lo.ToPtr(`{"system_prompt":"channel prompt","request_plugins":["diagnostic-wire"]}`),
		ModelMapping:   lo.ToPtr(`{"gpt-4.1":"gpt-5.1"}`),
		ParamOverride:  lo.ToPtr(`{"metadata":{"source":"override"}}`),
		HeaderOverride: lo.ToPtr(`{"X-Policy":"static:{api_key}","X-Browser":"{client_header:Content-Type}"}`),
	}
	require.NoError(t, selected.Insert())
	t.Cleanup(func() { require.NoError(t, selected.Delete()) })
	result := testChannel(t.Context(), selected, userID, "gpt-4.1", "openai-response", false, -1)
	require.NoError(t, result.localErr)
	wire := takeChannelDiagnostic(t, requests)
	assert.Equal(t, "/v1/responses", wire.path)
	assert.Equal(t, "gpt-5.1", gjson.GetBytes(wire.body, "model").String())
	assert.Equal(t, "high", gjson.GetBytes(wire.body, "reasoning.effort").String())
	assert.Equal(t, "channel prompt", gjson.GetBytes(wire.body, "instructions").String())
	assert.Equal(t, "override", gjson.GetBytes(wire.body, "metadata.source").String())
	assert.Equal(t, "outbound", wire.headers.Get("X-Plugin"))
	assert.Equal(t, "static:test-policy-key", wire.headers.Get("X-Policy"))
	assert.Empty(t, wire.headers.Get("X-Browser"))
}

func TestChannelDiagnosticBusyRetryAndProductiveFailure(t *testing.T) {
	userID := setupChannelDiagnosticRequests(t)
	previousStreamTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 15
	t.Cleanup(func() { constant.StreamingTimeout = previousStreamTimeout })
	const busy = `{"error":{"code":"concurrency_limit_exceeded","message":"Concurrency limit exceeded"}}`
	const partialAnswer = "data: {\"type\":\"response.output_text.delta\",\"delta\":\"partial answer\"}\n\n"
	const productive = partialAnswer + "data: {\"type\":\"response.failed\",\"response\":{\"id\":\"partial\",\"status\":\"failed\",\"error\":{\"code\":\"concurrency_limit_exceeded\",\"message\":\"Concurrency limit exceeded\"},\"usage\":{\"input_tokens\":10,\"output_tokens\":5,\"total_tokens\":15}}}\n\n"
	const truncated = "data: {\"type\":\"response.in_progress\",\"response\":{\"id\":\"partial\",\"status\":\"in_progress\",\"usage\":{\"input_tokens\":10,\"output_tokens\":5,\"total_tokens\":15}}}\n\n" + partialAnswer
	for _, tc := range []struct {
		name, endpoint, failure           string
		prompt                            string
		stream, upstreamSSE, retry, usage bool
	}{
		{name: "Chat converted to Responses retries an HTTP refusal", failure: busy, retry: true, usage: true},
		{name: "native Responses retries an HTTP refusal", endpoint: "openai-response", failure: busy, retry: true, usage: true},
		{name: "custom prompt survives the single converted busy replay", failure: busy, prompt: "Replay this instruction 👋", retry: true, usage: true},
		{name: "custom prompt survives the single native Responses busy replay", endpoint: "openai-response", failure: busy, prompt: "Replay this instruction 👋", retry: true, usage: true},
		{name: "generic 429 is not retried", failure: `{"error":{"message":"Too many requests"}}`},
		{name: "quota refusal is not retried", failure: `{"error":{"code":"insufficient_quota","message":"Out of quota"}}`},
		// Raw non-2xx envelope usage blocks replay but is not trusted for settlement.
		{name: "HTTP refusal carrying usage is not retried or settled", failure: `{"error":{"code":"concurrency_limit_exceeded","message":"Concurrency limit exceeded"},"usage":{"input_tokens":10}}`},
		{name: "productive native failure reports failure and settles once", endpoint: "openai-response", failure: productive, stream: true, upstreamSSE: true, usage: true},
		{name: "productive converted failure reports failure and settles once", failure: productive, stream: true, upstreamSSE: true, usage: true},
		{name: "truncated stream settles reported usage once", endpoint: "openai-response", failure: truncated, stream: true, upstreamSSE: true, usage: true},
		{name: "non-stream Chat settles reported usage on unsolicited SSE failure", endpoint: "openai", failure: productive, upstreamSSE: true, usage: true},
		{name: "non-stream Chat settles reported usage on unsolicited SSE truncation", endpoint: "openai", failure: truncated, upstreamSSE: true, usage: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			requests := make(chan channelDiagnosticWire, 4)
			var calls atomic.Int32
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests <- captureChannelDiagnostic(r)
				attempt := calls.Add(1)
				if tc.upstreamSSE {
					w.Header().Set("Content-Type", "text/event-stream")
					_, _ = io.WriteString(w, tc.failure)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				if attempt == 1 {
					w.Header().Set("Retry-After", "1")
					w.WriteHeader(http.StatusTooManyRequests)
					_, _ = io.WriteString(w, tc.failure)
					return
				}
				_, _ = io.WriteString(w, channelDiagnosticResponsesReply)
			}))
			defer upstream.Close()
			selected := &model.Channel{
				Type: constant.ChannelTypeOpenAI, Name: "diagnostic-busy-retry", Key: "test-key-one\ntest-key-two", Models: "gpt-4.1", Group: "default",
				Status: common.ChannelStatusEnabled, BaseURL: &upstream.URL, Setting: lo.ToPtr(`{"supported_endpoints":["responses"]}`),
				ChannelInfo: model.ChannelInfo{IsMultiKey: true, MultiKeySize: 2, MultiKeyMode: constant.MultiKeyModePolling},
			}
			require.NoError(t, selected.Insert())
			t.Cleanup(func() { require.NoError(t, selected.Delete()) })
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			var result testResult
			if tc.prompt == "" {
				result = testChannel(ctx, selected, userID, "gpt-4.1", tc.endpoint, tc.stream, -1)
			} else {
				allocation, ok := selected.ChannelAllocationByPosition(0)
				require.True(t, ok)
				query := url.Values{"model": {"gpt-4.1"}, "key_index": {"0"}, "key_entry_id": {fmt.Sprint(allocation.EntryID)},
					"expected_rev": {fmt.Sprint(allocation.Revision)}, "prompt": {" \n " + tc.prompt + " \t "}}
				if tc.endpoint != "" {
					query.Set("endpoint_type", tc.endpoint)
				}
				w := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(w)
				c.Request = httptest.NewRequestWithContext(ctx, http.MethodGet, "/api/channel/test/"+fmt.Sprint(selected.Id)+"?"+query.Encode(), nil)
				c.Params = gin.Params{{Key: "id", Value: fmt.Sprint(selected.Id)}}
				c.Set("id", userID)
				TestChannel(c)
				require.Equal(t, http.StatusOK, w.Code)
				require.True(t, gjson.Get(w.Body.String(), "success").Bool(), w.Body.String())
			}
			if tc.retry {
				require.NoError(t, result.localErr)
				assert.Equal(t, int32(2), calls.Load())
				first := takeChannelDiagnostic(t, requests)
				second := takeChannelDiagnostic(t, requests)
				assert.Equal(t, "/v1/responses", first.path)
				assert.Equal(t, first.path, second.path)
				assert.Equal(t, first.headers.Get("Authorization"), second.headers.Get("Authorization"), "the retry stays on its original key")
				if tc.prompt != "" {
					promptJSON, err := common.Marshal(tc.prompt)
					require.NoError(t, err)
					limit := ""
					if tc.endpoint == "" {
						limit = `,"max_output_tokens":16`
					}
					want := `{"model":"gpt-4.1","input":[{"role":"user","content":` + string(promptJSON) + `}],"stream":false` + limit + `}`
					assert.Equal(t, "Bearer test-key-one", first.headers.Get("Authorization"))
					assert.JSONEq(t, want, string(first.body))
					assert.JSONEq(t, want, string(second.body), "the one safe replay retains its exact prompt and budget")
					assert.Empty(t, requests)
				}
			} else {
				require.Error(t, result.localErr)
				assert.Equal(t, int32(1), calls.Load(), "never replay a productive or unclassified refusal")
				if tc.upstreamSSE && !tc.stream {
					wire := takeChannelDiagnostic(t, requests)
					assert.Equal(t, "/v1/responses", wire.path)
					assert.Equal(t, gjson.False, gjson.GetBytes(wire.body, "stream").Type)
				}
			}
			var logs []model.Log
			require.NoError(t, model.LOG_DB.Where("channel_id = ? AND type = ?", selected.Id, model.LogTypeConsume).Find(&logs).Error)
			if tc.usage {
				if tc.prompt == "" {
					assert.Equal(t, 10, result.promptTokens)
					assert.Equal(t, 5, result.completionTokens)
				}
				require.Len(t, logs, 1)
				assert.Equal(t, 10, logs[0].PromptTokens)
				assert.Equal(t, 5, logs[0].CompletionTokens)
				assert.Positive(t, logs[0].Quota)
			} else {
				assert.Empty(t, logs)
			}
		})
	}
}

func TestChannelDiagnosticReadmissionUsesCurrentCapAndPolicy(t *testing.T) {
	userID := setupChannelDiagnosticRequests(t)
	type diagnosticRequest struct{}
	const callback = "test:channel_diagnostic_after_grant"
	for _, cancelQueued := range []bool{false, true} {
		name := "resume with current policy"
		if cancelQueued {
			name = "cancel instead of dispatching over the reduced cap"
		}
		t.Run(name, func(t *testing.T) {
			requests := make(chan channelDiagnosticWire, 4)
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests <- captureChannelDiagnostic(r)
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, channelDiagnosticResponsesReply)
			}))
			t.Cleanup(upstream.Close)
			selected := &model.Channel{
				Type: constant.ChannelTypeOpenAI, Name: "diagnostic-current-cap", Key: "old-key", Models: "gpt-4.1", Group: "default",
				Status: common.ChannelStatusEnabled, BaseURL: &upstream.URL, Setting: lo.ToPtr(`{"max_concurrent_requests":2,"supported_endpoints":["chat"]}`),
			}
			require.NoError(t, selected.Insert())
			t.Cleanup(func() { require.NoError(t, selected.Delete()) })
			allocation, ok := selected.ChannelAllocationByPosition(0)
			require.True(t, ok)
			first, apiErr := service.AcquireAllocationChannelCapacity(t.Context(), allocation)
			require.Nil(t, apiErr)
			t.Cleanup(first.Release)
			second, apiErr := service.AcquireAllocationChannelCapacity(t.Context(), allocation)
			require.Nil(t, apiErr)
			t.Cleanup(second.Release)

			// Observe the real post-grant DB read. The attempt must release that
			// lease before reaching upstream, even while the second holder stays active.
			reads := make(chan context.Context, 2)
			continueReload := make(chan struct{})
			ctx, cancel := context.WithTimeout(context.WithValue(t.Context(), diagnosticRequest{}, true), 10*time.Second)
			queries := model.DB.Callback().Query()
			var reloads atomic.Int32
			require.NoError(t, queries.Before("gorm:query").Register(callback, func(tx *gorm.DB) {
				// Participant policy reads run inside a transaction before admission.
				// Only the post-grant reload uses the ordinary pool and lease context.
				if _, ok := tx.Statement.Dest.(*model.Channel); ok && tx.Statement.ConnPool == model.DB.Statement.ConnPool && tx.Statement.Context.Value(diagnosticRequest{}) != nil && tx.Statement.Context != ctx && reloads.Add(1) == 1 {
					select {
					case reads <- tx.Statement.Context:
					case <-tx.Statement.Context.Done():
					}
					select {
					case <-continueReload:
					case <-tx.Statement.Context.Done():
					}
				}
			}))
			t.Cleanup(func() { require.NoError(t, queries.Remove(callback)) })
			done := make(chan testResult, 1)
			finished := make(chan struct{})
			t.Cleanup(func() { cancel(); <-finished })
			go func() {
				defer close(finished)
				done <- testChannel(ctx, selected, userID, "gpt-4.1", "", false, -1)
			}()

			first.Release() // grant under the original cap before its policy reload
			var staleLease context.Context
			select {
			case staleLease = <-reads:
			case <-ctx.Done():
				t.Fatal("no reload after the first grant")
			}
			// The grant is real but its DB reload has not read policy yet. Change
			// only channel policy; credential/revision changes are rejected below.
			require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", selected.Id).Updates(map[string]any{
				"setting": `{"max_concurrent_requests":1,"supported_endpoints":["responses"]}`, "header_override": `{"X-Policy":"new:{api_key}"}`,
			}).Error)
			close(continueReload)
			select {
			case <-staleLease.Done():
			case <-ctx.Done():
				t.Fatal("the stale lease was not released")
			}
			require.NoError(t, ctx.Err())
			assert.Empty(t, requests, "the stale grant must not send a request")
			if cancelQueued {
				cancel()
			} else {
				second.Release()
			}
			select {
			case result := <-done:
				if cancelQueued {
					require.ErrorIs(t, result.localErr, context.Canceled)
					assert.Empty(t, requests)
					second.Release()
				} else {
					require.NoError(t, result.localErr)
					wire := takeChannelDiagnostic(t, requests)
					assert.Equal(t, "/v1/responses", wire.path)
					assert.Equal(t, "Bearer old-key", wire.headers.Get("Authorization"))
					assert.Equal(t, "new:old-key", wire.headers.Get("X-Policy"))
				}
			case <-time.After(10 * time.Second):
				t.Fatal("the diagnostic did not finish after release or cancellation")
			}
			sample := service.ReadChannelConcurrency(t.Context(), []int{selected.Id})[selected.Id]
			require.NotNil(t, sample.Current)
			assert.Zero(t, *sample.Current)
		})
	}
	for _, mutation := range []string{"credential", "revision"} {
		t.Run("reject queued "+mutation+" change", func(t *testing.T) {
			requests := make(chan channelDiagnosticWire, 1)
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests <- captureChannelDiagnostic(r)
				_, _ = io.WriteString(w, channelDiagnosticChatReply)
			}))
			t.Cleanup(upstream.Close)
			selected := &model.Channel{
				Type: constant.ChannelTypeOpenAI, Name: "diagnostic-queued-" + mutation, Key: "original-key", Models: "gpt-4.1", Group: "default",
				Status: common.ChannelStatusEnabled, BaseURL: &upstream.URL, Setting: lo.ToPtr(`{"max_concurrent_requests":1}`),
			}
			require.NoError(t, selected.Insert())
			t.Cleanup(func() { require.NoError(t, selected.Delete()) })
			allocation, ok := selected.ChannelAllocationByPosition(0)
			require.True(t, ok)
			held, apiErr := service.AcquireAllocationChannelCapacity(t.Context(), allocation)
			require.Nil(t, apiErr)
			t.Cleanup(held.Release)
			read := make(chan struct{}, 1)
			queries := model.DB.Callback().Query()
			require.NoError(t, queries.After("gorm:query").Register(callback, func(tx *gorm.DB) {
				if row, ok := tx.Statement.Dest.(*model.Channel); ok && row.Id == selected.Id && tx.Statement.Context.Value(diagnosticRequest{}) != nil {
					select {
					case read <- struct{}{}:
					default:
					}
				}
			}))
			t.Cleanup(func() { require.NoError(t, queries.Remove(callback)) })
			ctx, cancel := context.WithTimeout(context.WithValue(t.Context(), diagnosticRequest{}, true), 10*time.Second)
			done := make(chan testResult, 1)
			finished := make(chan struct{})
			t.Cleanup(func() { cancel(); <-finished })
			go func() {
				defer close(finished)
				done <- testChannel(ctx, selected, userID, "gpt-4.1", "", false, -1)
			}()
			select {
			case <-read:
			case <-ctx.Done():
				t.Fatal("diagnostic did not attempt admission into the held pool")
			}
			_, err := model.UpdateChannelKeyAllocations(selected.Id, 0, func(entries []model.ChannelKeyEntry) ([]model.ChannelKeyEntry, []model.ChannelKeyEntry, error) {
				if mutation == "credential" {
					entries[0].Key = "replacement-key"
				}
				entries[0].ConfigRevision++
				return entries, nil, nil
			})
			require.NoError(t, err)
			assert.Empty(t, requests, "a full selected pool cannot dispatch before its holder releases")
			held.Release()
			select {
			case result := <-done:
				require.ErrorIs(t, result.localErr, model.ErrChannelKeyEntryRevisionStale)
				assert.Empty(t, requests, "a queued diagnostic must not send the old or replacement credential")
			case <-ctx.Done():
				t.Fatal("changed allocation was not rejected after re-admission")
			}
			sample := service.ReadChannelConcurrency(t.Context(), []int{selected.Id})[selected.Id]
			require.NotNil(t, sample.Current)
			assert.Zero(t, *sample.Current)
		})
	}
}

func TestFingerprintDiagnosticReloadsPolicyBetweenProbes(t *testing.T) {
	userID := setupChannelDiagnosticRequests(t)
	requests := make(chan channelDiagnosticWire, 8)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests <- captureChannelDiagnostic(r)
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/v1/responses" {
			_, _ = io.WriteString(w, channelDiagnosticResponsesReply)
		} else {
			_, _ = io.WriteString(w, channelDiagnosticChatReply)
		}
	}))
	defer upstream.Close()
	selected := &model.Channel{
		Type: constant.ChannelTypeOpenAI, Name: "diagnostic-fingerprint-policy", Key: "test-key-one", Models: "gpt-4.1", Group: "default",
		Status: common.ChannelStatusManuallyDisabled, BaseURL: &upstream.URL, Setting: lo.ToPtr(`{"supported_endpoints":["chat"]}`),
		HeaderOverride: lo.ToPtr(`{"X-Policy":"one:{api_key}"}`),
	}
	require.NoError(t, selected.Insert())
	t.Cleanup(func() { require.NoError(t, selected.Delete()) })
	probe := func() (service.FingerprintProbeResult, error) {
		return runFingerprintProbe(t.Context(), selected, userID, "gpt-4.1", "", lmfp.Challenge{Prompt: "current-policy challenge", ExpectedCount: 3}, 300, service.FingerprintKeySelection{})
	}
	first, err := probe()
	require.NoError(t, err)
	assert.Equal(t, "12 34 56", first.Text)
	wire := takeChannelDiagnostic(t, requests)
	assert.Equal(t, "/v1/chat/completions", wire.path)
	assert.Equal(t, "Bearer test-key-one", wire.headers.Get("Authorization"))
	assert.Equal(t, "one:test-key-one", wire.headers.Get("X-Policy"))

	stored := model.DB.Model(&model.Channel{}).Where("id = ?", selected.Id)
	// Rotation goes through the authoritative path; the setting, header
	// override, and model list are ordinary fields and keep the direct update.
	_, err = model.UpdateChannelLocked(selected.Id, func(current *model.Channel) error {
		current.Key = "test-key-two"
		return nil
	})
	require.NoError(t, err)
	require.NoError(t, stored.Updates(map[string]any{
		"setting": `{"supported_endpoints":["responses"]}`, "header_override": `{"X-Policy":"two:{api_key}"}`,
	}).Error)
	second, err := probe()
	require.NoError(t, err)
	assert.Equal(t, "12 34 56", second.Text)
	wire = takeChannelDiagnostic(t, requests)
	assert.Equal(t, "/v1/responses", wire.path)
	assert.Equal(t, "Bearer test-key-two", wire.headers.Get("Authorization"))
	assert.Equal(t, "two:test-key-two", wire.headers.Get("X-Policy"))
	assert.Contains(t, string(wire.body), "current-policy challenge")

	require.NoError(t, stored.Update("models", "another-model").Error)
	_, err = probe()
	require.ErrorContains(t, err, "not available on this channel")
	require.NoError(t, selected.Delete())
	_, err = probe()
	require.Error(t, err)
	assert.Empty(t, requests, "a removed model or channel prevents any upstream request")
}

func TestFingerprintOptionsReflectEligibleKeyModels(t *testing.T) {
	userID := setupChannelDiagnosticRequests(t)
	keys := []string{"sk-fingerprint-key-b", "sk-fingerprint-key-a", "sk-fingerprint-disabled", "sk-fingerprint-deny-all"}
	selected := &model.Channel{
		Type: constant.ChannelTypeOpenAI, Name: "fingerprint-options", Key: strings.Join(keys, "\n"),
		Models: "gpt-4.1,gpt-5.1,codex-fixture,unserved-model", Group: "default", Status: common.ChannelStatusEnabled,
		ModelMapping: lo.ToPtr(`{"gpt-4.1":"DeepSeek-R1"}`),
		ChannelInfo: model.ChannelInfo{
			IsMultiKey: true, MultiKeySize: len(keys), MultiKeyMode: constant.MultiKeyModePolling,
			MultiKeyScopeModes: map[int]string{0: "allowlist", 1: "allowlist", 2: "allowlist", 3: "allowlist"},
			MultiKeyModels:     map[int][]string{0: {"gpt-5.1"}, 1: {"DeepSeek-R1"}, 2: {"codex-fixture"}, 3: {}},
			MultiKeyStatusList: map[int]int{2: common.ChannelStatusManuallyDisabled},
		},
	}
	require.NoError(t, selected.Insert())
	t.Cleanup(func() { require.NoError(t, selected.Delete()) })
	selected, err := model.GetChannelById(selected.Id, true)
	require.NoError(t, err)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/?page_size=50", nil)
	c.Params = gin.Params{{Key: "id", Value: fmt.Sprint(selected.Id)}}
	c.Set("id", userID)
	GetChannelFingerprintOptions(c)
	require.Equal(t, http.StatusOK, w.Code)
	var response struct {
		Success bool `json:"success"`
		Data    struct {
			Models     []string    `json:"models"`
			AutoModels []string    `json:"auto_models"`
			Keys       []KeyStatus `json:"keys"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(w.Body.Bytes(), &response))
	require.True(t, response.Success, w.Body.String())
	assert.Equal(t, []string{"gpt-4.1", "gpt-5.1", "codex-fixture", "unserved-model"}, response.Data.Models)
	assert.Equal(t, []string{"gpt-4.1", "gpt-5.1"}, response.Data.AutoModels, "disabled and deny-all Keys must not advertise an automatic candidate")
	require.Len(t, response.Data.Keys, len(keys))
	wantModels := [][]string{{"gpt-5.1"}, {"gpt-4.1"}, {"codex-fixture"}, nil}
	for index, item := range response.Data.Keys {
		allocation, ok := selected.ChannelAllocationByPosition(index)
		require.True(t, ok)
		assert.Equal(t, fmt.Sprint(allocation.EntryID), item.Id)
		assert.Equal(t, allocation.Revision, item.Rev)
		assert.Equal(t, index, item.Index)
		assert.Equal(t, wantModels[index], item.Models, "Key models use the channel's request aliases")
		assert.Equal(t, "allowlist", item.ScopeMode)
		assert.NotEmpty(t, item.KeyPreview)
		assert.NotContains(t, w.Body.String(), keys[index])
	}
	assert.Equal(t, common.ChannelStatusManuallyDisabled, response.Data.Keys[2].Status)
}

func TestFingerprintAutomaticPreviewDispatchesOnlyModelEligibleKey(t *testing.T) {
	for _, tc := range []struct {
		name, mapping, keyModel, upstreamModel string
	}{
		{name: "direct model scope", keyModel: "gpt-4.1", upstreamModel: "gpt-4.1"},
		{name: "mapped upstream scope", mapping: `{"gpt-4.1":"DeepSeek-R1"}`, keyModel: "DeepSeek-R1", upstreamModel: "DeepSeek-R1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			userID := setupChannelDiagnosticRequests(t)
			requests := make(chan channelDiagnosticWire, 4)
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests <- captureChannelDiagnostic(r)
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, channelDiagnosticChatReply)
			}))
			t.Cleanup(upstream.Close)
			selected := &model.Channel{
				Type: constant.ChannelTypeOpenAI, Name: "fingerprint-auto-key", Key: "auto-key-b\nauto-key-a",
				Models: "gpt-4.1,gpt-5.1", Group: "default", Status: common.ChannelStatusEnabled, BaseURL: &upstream.URL,
				ModelMapping: lo.ToPtr(tc.mapping), Setting: lo.ToPtr(`{"supported_endpoints":["chat"]}`),
				ChannelInfo: model.ChannelInfo{
					IsMultiKey: true, MultiKeySize: 2, MultiKeyMode: constant.MultiKeyModePolling,
					MultiKeyScopeModes: map[int]string{0: "allowlist", 1: "allowlist"},
					MultiKeyModels:     map[int][]string{0: {"gpt-5.1"}, 1: {tc.keyModel}},
				},
			}
			require.NoError(t, selected.Insert())
			t.Cleanup(func() { require.NoError(t, selected.Delete()) })
			payload := fingerprintProbeRequest{Model: "gpt-4.1", EndpointType: "anthropic", Count: 1}
			invoke := func(handler gin.HandlerFunc) *httptest.ResponseRecorder {
				encoded, err := common.Marshal(payload)
				require.NoError(t, err)
				w := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(w)
				c.Request = httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/", strings.NewReader(string(encoded)))
				c.Params = gin.Params{{Key: "id", Value: fmt.Sprint(selected.Id)}}
				c.Set("id", userID)
				handler(c)
				return w
			}
			previewResponse := invoke(PreviewChannelFingerprint)
			require.True(t, gjson.Get(previewResponse.Body.String(), "success").Bool(), previewResponse.Body.String())
			var envelope struct {
				Data service.FingerprintPreview `json:"data"`
			}
			require.NoError(t, common.Unmarshal(previewResponse.Body.Bytes(), &envelope))
			require.Len(t, envelope.Data.Probes, 1)
			assert.Empty(t, requests, "preview must not test any Key")
			payload.PreviewID = envelope.Data.PreviewID
			payload.EndpointType = "openai-response"
			started := invoke(StartChannelFingerprint)
			require.True(t, gjson.Get(started.Body.String(), "success").Bool(), started.Body.String())
			jobID := gjson.Get(started.Body.String(), "data.id").String()
			require.NotEmpty(t, jobID)
			t.Cleanup(func() {
				_, _ = service.CancelChannelFingerprint(jobID)
				require.Eventually(t, func() bool {
					job, err := service.GetChannelFingerprint(jobID)
					return err != nil || job.FinishedAt != 0
				}, 5*time.Second, 10*time.Millisecond, "stop diagnostic work before fixture DB/global teardown")
			})
			require.Eventually(t, func() bool {
				job, err := service.GetChannelFingerprint(jobID)
				return err == nil && job.FinishedAt != 0
			}, 5*time.Second, 10*time.Millisecond)
			job, err := service.GetChannelFingerprint(jobID)
			require.NoError(t, err)
			require.Len(t, job.Probes, 1)
			require.Equal(t, "complete", job.Probes[0].State, job.Probes[0].Error)
			assert.Equal(t, 1, job.RequestsUsed)
			wire := takeChannelDiagnostic(t, requests)
			assert.Equal(t, "Bearer auto-key-a", wire.headers.Get("Authorization"), "polling must skip the first Key when it cannot serve this model")
			assert.Equal(t, "/v1/chat/completions", wire.path, "saved channel endpoints override legacy request fields")
			assert.Equal(t, tc.upstreamModel, gjson.GetBytes(wire.body, "model").String())
			assert.Equal(t, envelope.Data.Probes[0].Prompt, gjson.GetBytes(wire.body, "messages.0.content").String())
			assert.Empty(t, requests, "automatic routing dispatches only the eligible Key")
		})
	}
}

func TestFingerprintPreviewHTTPRequiredContextAndExactDispatch(t *testing.T) {
	userID := setupChannelDiagnosticRequests(t)
	requests := make(chan channelDiagnosticWire, 4)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests <- captureChannelDiagnostic(r)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, channelDiagnosticChatReply)
	}))
	t.Cleanup(upstream.Close)
	selected := &model.Channel{
		Type: constant.ChannelTypeOpenAI, Name: "fingerprint-preview-http", Key: "preview-first\npreview-selected",
		Models: "gpt-4.1", Group: "default", Status: common.ChannelStatusEnabled, BaseURL: &upstream.URL,
		Setting:     lo.ToPtr(`{"supported_endpoints":["chat"]}`),
		ChannelInfo: model.ChannelInfo{IsMultiKey: true, MultiKeySize: 2, MultiKeyMode: constant.MultiKeyModePolling},
	}
	require.NoError(t, selected.Insert())
	t.Cleanup(func() { require.NoError(t, selected.Delete()) })
	selected, err := model.GetChannelById(selected.Id, true)
	require.NoError(t, err)
	allocation, ok := selected.ChannelAllocationByPosition(1)
	require.True(t, ok)
	payload := fingerprintProbeRequest{
		Model: "gpt-4.1", EndpointType: "openai", Count: 1,
		KeyEntryID: lo.ToPtr(fmt.Sprint(allocation.EntryID)), ExpectedRev: lo.ToPtr(allocation.Revision), KeyIndex: lo.ToPtr(1),
	}
	invoke := func(handler gin.HandlerFunc, owner int, input fingerprintProbeRequest) *httptest.ResponseRecorder {
		encoded, err := common.Marshal(struct {
			fingerprintProbeRequest
			TokenBudget int    `json:"token_budget"`
			Prompt      string `json:"prompt"`
		}{fingerprintProbeRequest: input, TokenBudget: 1, Prompt: "client prompt must not replace the preview"})
		require.NoError(t, err)
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/", strings.NewReader(string(encoded)))
		c.Params = gin.Params{{Key: "id", Value: fmt.Sprint(selected.Id)}}
		c.Set("id", owner)
		handler(c)
		return w
	}
	missing := invoke(StartChannelFingerprint, userID, payload)
	assert.False(t, gjson.Get(missing.Body.String(), "success").Bool())
	assert.Equal(t, "a fingerprint preview is required", gjson.Get(missing.Body.String(), "message").String())
	assert.Empty(t, requests)

	response := invoke(PreviewChannelFingerprint, userID, payload)
	require.True(t, gjson.Get(response.Body.String(), "success").Bool(), response.Body.String())
	var envelope struct {
		Data service.FingerprintPreview `json:"data"`
	}
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &envelope))
	preview := envelope.Data
	require.Len(t, preview.Probes, 1)
	assert.Empty(t, requests, "preview never sends an upstream request")
	assert.NotEmpty(t, preview.Probes[0].Prompt)
	assert.NotContains(t, response.Body.String(), "preview-selected")
	payload.PreviewID = preview.PreviewID
	for _, changed := range []fingerprintProbeRequest{
		{PreviewID: preview.PreviewID, Model: payload.Model, EndpointType: payload.EndpointType, Count: 2, KeyEntryID: payload.KeyEntryID, ExpectedRev: payload.ExpectedRev, KeyIndex: payload.KeyIndex},
		{PreviewID: preview.PreviewID, Model: payload.Model, EndpointType: payload.EndpointType, Count: 1},
	} {
		mismatched := invoke(StartChannelFingerprint, userID, changed)
		assert.False(t, gjson.Get(mismatched.Body.String(), "success").Bool())
		assert.Empty(t, requests, "a changed selection must not start this preview")
	}
	wrongOwner := invoke(StartChannelFingerprint, userID+1, payload)
	assert.False(t, gjson.Get(wrongOwner.Body.String(), "success").Bool())
	assert.Equal(t, "fingerprint preview is unavailable or expired", gjson.Get(wrongOwner.Body.String(), "message").String())
	assert.Empty(t, requests)

	started := invoke(StartChannelFingerprint, userID, payload)
	require.True(t, gjson.Get(started.Body.String(), "success").Bool(), started.Body.String())
	jobID := gjson.Get(started.Body.String(), "data.id").String()
	require.NotEmpty(t, jobID)
	t.Cleanup(func() {
		_, _ = service.CancelChannelFingerprint(jobID)
		require.Eventually(t, func() bool {
			job, err := service.GetChannelFingerprint(jobID)
			return err != nil || job.FinishedAt != 0
		}, 5*time.Second, 10*time.Millisecond, "stop diagnostic work before fixture DB/global teardown")
	})
	var wire channelDiagnosticWire
	select {
	case wire = <-requests:
	case <-time.After(5 * time.Second):
		t.Fatal("preview job did not dispatch")
	}
	assert.Equal(t, "Bearer preview-selected", wire.headers.Get("Authorization"))
	assert.Equal(t, "/v1/chat/completions", wire.path)
	assert.Equal(t, preview.Probes[0].Prompt, gjson.GetBytes(wire.body, "messages.0.content").String())
	assert.EqualValues(t, 4096, gjson.GetBytes(wire.body, "max_tokens").Uint())
	assert.EqualValues(t, 24000, gjson.Get(started.Body.String(), "data.token_budget").Int(), "legacy client budget fields cannot override the server budget")
	assert.Equal(t, preview.Probes[0].ID, gjson.Get(started.Body.String(), "data.probes.0.id").String())
	require.Eventually(t, func() bool {
		job, err := service.GetChannelFingerprint(jobID)
		return err == nil && job.FinishedAt != 0
	}, 5*time.Second, 10*time.Millisecond)
	// Endpoint selection is server-owned; legacy request fields cannot change
	// the accepted run or authorize a second dispatch on a different endpoint.
	payload.EndpointType = "openai-response"
	replayed := invoke(StartChannelFingerprint, userID, payload)
	require.True(t, gjson.Get(replayed.Body.String(), "success").Bool(), replayed.Body.String())
	assert.Equal(t, jobID, gjson.Get(replayed.Body.String(), "data.id").String())
	assert.Empty(t, requests, "repeated HTTP Start never reruns a paid sample")
	var logs []model.Log
	require.NoError(t, model.LOG_DB.Where("channel_id = ?", selected.Id).Find(&logs).Error)
	assert.Len(t, logs, 1, "preview/start/retry uses one existing diagnostic settlement")

	// A fresh preview must also reject a Key that becomes stale before Start.
	fresh := invoke(PreviewChannelFingerprint, userID, fingerprintProbeRequest{
		Model: payload.Model, EndpointType: payload.EndpointType, Count: 1,
		KeyEntryID: payload.KeyEntryID, ExpectedRev: payload.ExpectedRev, KeyIndex: payload.KeyIndex,
	})
	require.True(t, gjson.Get(fresh.Body.String(), "success").Bool(), fresh.Body.String())
	payload.PreviewID = gjson.Get(fresh.Body.String(), "data.preview_id").String()
	_, err = model.UpdateChannelKeyAllocations(selected.Id, selected.ChannelInfo.KeyEntryRevision, func(entries []model.ChannelKeyEntry) ([]model.ChannelKeyEntry, []model.ChannelKeyEntry, error) {
		entries[1].ScopeMode = "allowlist"
		entries[1].Models = "[]"
		entries[1].ConfigRevision++
		return entries, nil, nil
	})
	require.NoError(t, err)
	stale := invoke(StartChannelFingerprint, userID, payload)
	assert.False(t, gjson.Get(stale.Body.String(), "success").Bool())
	assert.Equal(t, "the selected key is unavailable for this model", gjson.Get(stale.Body.String(), "message").String())
	assert.Empty(t, requests, "a stale selected Key cannot be replaced by the automatic pool")
}

func TestFingerprintRetryHTTPPreservesSuccessfulSamplesAndSelection(t *testing.T) {
	userID := setupChannelDiagnosticRequests(t)
	requests := make(chan channelDiagnosticWire, 8)
	var calls atomic.Int32
	retryRunning := make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests <- captureChannelDiagnostic(r)
		attempt := calls.Add(1)
		if attempt == 5 {
			close(retryRunning)
			<-r.Context().Done()
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if attempt == 2 || attempt == 3 {
			w.WriteHeader(http.StatusForbidden)
			_, _ = io.WriteString(w, `{"error":{"message":"untrusted secret-do-not-reflect","code":"secret-do-not-reflect"}}`)
			return
		}
		_, _ = io.WriteString(w, channelDiagnosticChatReply)
	}))
	t.Cleanup(upstream.Close)
	selected := &model.Channel{
		Type: constant.ChannelTypeOpenAI, Name: "fingerprint-retry-http", Key: "retry-first\nretry-selected",
		Models: "gpt-4.1", Group: "default", Status: common.ChannelStatusEnabled, BaseURL: &upstream.URL,
		ChannelInfo: model.ChannelInfo{IsMultiKey: true, MultiKeySize: 2, MultiKeyMode: constant.MultiKeyModePolling},
	}
	require.NoError(t, selected.Insert())
	t.Cleanup(func() { require.NoError(t, selected.Delete()) })
	selected, err := model.GetChannelById(selected.Id, true)
	require.NoError(t, err)
	allocation, ok := selected.ChannelAllocationByPosition(1)
	require.True(t, ok)
	payload := fingerprintProbeRequest{
		Model: "gpt-4.1", EndpointType: "openai", Count: 3,
		KeyEntryID: lo.ToPtr(fmt.Sprint(allocation.EntryID)), ExpectedRev: lo.ToPtr(allocation.Revision), KeyIndex: lo.ToPtr(1),
	}
	invoke := func(handler gin.HandlerFunc, owner int, channelID int, jobID string, input any) *httptest.ResponseRecorder {
		encoded, err := common.Marshal(input)
		require.NoError(t, err)
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/", strings.NewReader(string(encoded)))
		c.Params = gin.Params{{Key: "id", Value: fmt.Sprint(channelID)}, {Key: "job_id", Value: jobID}}
		c.Set("id", owner)
		handler(c)
		assert.NotContains(t, w.Body.String(), "secret-do-not-reflect")
		return w
	}
	previewResponse := invoke(PreviewChannelFingerprint, userID, selected.Id, "", payload)
	require.True(t, gjson.Get(previewResponse.Body.String(), "success").Bool(), previewResponse.Body.String())
	var envelope struct {
		Data service.FingerprintPreview `json:"data"`
	}
	require.NoError(t, common.Unmarshal(previewResponse.Body.Bytes(), &envelope))
	preview := envelope.Data
	require.Len(t, preview.Probes, 3)
	payload.PreviewID = preview.PreviewID
	started := invoke(StartChannelFingerprint, userID, selected.Id, "", payload)
	require.True(t, gjson.Get(started.Body.String(), "success").Bool(), started.Body.String())
	jobID := gjson.Get(started.Body.String(), "data.id").String()
	require.NotEmpty(t, jobID)
	t.Cleanup(func() {
		_, _ = service.CancelChannelFingerprint(jobID)
		require.Eventually(t, func() bool {
			job, err := service.GetChannelFingerprint(jobID)
			return err != nil || job.FinishedAt != 0
		}, 5*time.Second, 10*time.Millisecond)
	})
	require.Eventually(t, func() bool {
		job, err := service.GetChannelFingerprint(jobID)
		return err == nil && job.FinishedAt != 0
	}, 5*time.Second, 10*time.Millisecond)
	before, err := service.GetChannelFingerprint(jobID)
	require.NoError(t, err)
	require.Equal(t, "complete", before.Probes[0].State)
	require.True(t, before.Probes[1].RetryAllowed)
	for _, sample := range preview.Probes {
		wire := takeChannelDiagnostic(t, requests)
		assert.Equal(t, sample.Prompt, gjson.GetBytes(wire.body, "messages.0.content").String())
		assert.Equal(t, "Bearer retry-selected", wire.headers.Get("Authorization"))
	}
	payload.ProbeID, payload.ExpectedAttempt = preview.Probes[1].ID, 1
	for _, tc := range []struct {
		name    string
		owner   int
		channel int
		job     string
		input   fingerprintProbeRequest
	}{
		{name: "wrong owner", owner: userID + 1, channel: selected.Id, job: jobID, input: payload},
		{name: "wrong channel", owner: userID, channel: selected.Id + 1, job: jobID, input: payload},
		{name: "wrong job", owner: userID, channel: selected.Id, job: "other-job", input: payload},
		{name: "successful sample", owner: userID, channel: selected.Id, job: jobID, input: fingerprintProbeRequest{
			PreviewID: payload.PreviewID, Model: payload.Model, EndpointType: payload.EndpointType, Count: payload.Count,
			KeyEntryID: payload.KeyEntryID, ExpectedRev: payload.ExpectedRev, KeyIndex: payload.KeyIndex, ProbeID: preview.Probes[0].ID, ExpectedAttempt: 1,
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			response := invoke(RetryChannelFingerprintProbe, tc.owner, tc.channel, tc.job, tc.input)
			assert.False(t, gjson.Get(response.Body.String(), "success").Bool())
			assert.EqualValues(t, 3, calls.Load())
			assert.Empty(t, requests)
		})
	}
	retried := invoke(RetryChannelFingerprintProbe, userID, selected.Id, jobID, payload)
	require.True(t, gjson.Get(retried.Body.String(), "success").Bool(), retried.Body.String())
	require.Eventually(t, func() bool {
		job, err := service.GetChannelFingerprint(jobID)
		return err == nil && job.FinishedAt != 0
	}, 5*time.Second, 10*time.Millisecond)
	wire := takeChannelDiagnostic(t, requests)
	assert.Equal(t, preview.Probes[1].Prompt, gjson.GetBytes(wire.body, "messages.0.content").String())
	assert.Equal(t, "Bearer retry-selected", wire.headers.Get("Authorization"))
	assert.EqualValues(t, 4096, gjson.GetBytes(wire.body, "max_tokens").Uint())
	final, err := service.GetChannelFingerprint(jobID)
	require.NoError(t, err)
	assert.Equal(t, before.Probes[0], final.Probes[0], "the successful paid sample is untouched")
	assert.Equal(t, "complete", final.Probes[1].State)
	assert.Equal(t, 2, final.Probes[1].Attempt)
	assert.Equal(t, before.Revision+1, final.Revision)
	assert.Equal(t, 24000, final.TokenBudget)
	assert.Greater(t, final.TokensUsed, before.TokensUsed)
	assert.Equal(t, 4, final.RequestsUsed)
	replay := invoke(RetryChannelFingerprintProbe, userID, selected.Id, jobID, payload)
	require.True(t, gjson.Get(replay.Body.String(), "success").Bool(), replay.Body.String())
	assert.EqualValues(t, final.Revision, gjson.Get(replay.Body.String(), "data.revision").Int())
	assert.EqualValues(t, 4, calls.Load(), "lost response retries dispatch no additional work")
	assert.Empty(t, requests)
	var logs []model.Log
	require.NoError(t, model.LOG_DB.Where("channel_id = ? AND type = ?", selected.Id, model.LogTypeConsume).Find(&logs).Error)
	assert.Len(t, logs, 2, "only the two successful attempts settle once each")

	// A stale row revision is rejected before a new attempt is admitted. The
	// current revision remains available for the explicit cancellation case.
	payload.ProbeID = preview.Probes[2].ID
	payload.ExpectedRev = lo.ToPtr(allocation.Revision + 1)
	staleRevision := invoke(RetryChannelFingerprintProbe, userID, selected.Id, jobID, payload)
	assert.False(t, gjson.Get(staleRevision.Body.String(), "success").Bool())
	assert.Equal(t, "the selected key is unavailable for this model", gjson.Get(staleRevision.Body.String(), "message").String())
	assert.EqualValues(t, 4, calls.Load())
	payload.ExpectedRev = lo.ToPtr(allocation.Revision)

	inFlight := invoke(RetryChannelFingerprintProbe, userID, selected.Id, jobID, payload)
	require.True(t, gjson.Get(inFlight.Body.String(), "success").Bool(), inFlight.Body.String())
	select {
	case <-retryRunning:
	case <-time.After(5 * time.Second):
		t.Fatal("second sample retry did not start")
	}
	for _, fence := range []any{map[string]int{"expected_revision": 1}, map[string]int{}} {
		staleCancel := invoke(CancelChannelFingerprint, userID, selected.Id, jobID, fence)
		assert.Equal(t, http.StatusConflict, staleCancel.Code)
		current, err := service.GetChannelFingerprint(jobID)
		require.NoError(t, err)
		assert.Equal(t, "running", current.State, "stale/unfenced cancellation cannot stop a newer retry")
	}
	cancelled := invoke(CancelChannelFingerprint, userID, selected.Id, jobID, map[string]int{"expected_revision": final.Revision + 1})
	require.True(t, gjson.Get(cancelled.Body.String(), "success").Bool(), cancelled.Body.String())
	require.Eventually(t, func() bool {
		job, err := service.GetChannelFingerprint(jobID)
		return err == nil && job.State == "cancelled" && job.FinishedAt != 0
	}, 5*time.Second, 10*time.Millisecond)
	wire = takeChannelDiagnostic(t, requests)
	assert.Equal(t, preview.Probes[2].Prompt, gjson.GetBytes(wire.body, "messages.0.content").String())
	assert.Equal(t, "Bearer retry-selected", wire.headers.Get("Authorization"))

	// A retry request cannot fall back after its selected Key changes.
	_, err = model.UpdateChannelKeyAllocations(selected.Id, selected.ChannelInfo.KeyEntryRevision, func(entries []model.ChannelKeyEntry) ([]model.ChannelKeyEntry, []model.ChannelKeyEntry, error) {
		entries[1].ConfigRevision++
		return entries, nil, nil
	})
	require.NoError(t, err)
	payload.ProbeID = preview.Probes[2].ID
	stale := invoke(RetryChannelFingerprintProbe, userID, selected.Id, jobID, payload)
	assert.False(t, gjson.Get(stale.Body.String(), "success").Bool())
	assert.Equal(t, "the selected key is unavailable for this model", gjson.Get(stale.Body.String(), "message").String())
	assert.EqualValues(t, 5, calls.Load())
	assert.Empty(t, requests)
}

func TestFingerprintPreviewPromptMutationRejectedBeforeDispatch(t *testing.T) {
	userID := setupChannelDiagnosticRequests(t)
	for _, tc := range []struct {
		name, endpoint, setting, override string
	}{
		{name: "Chat replaces user text", endpoint: "openai", override: `{"messages":[{"role":"user","content":"replacement prompt"}]}`},
		{name: "Chat removes user text", endpoint: "openai", override: `{"messages":[]}`},
		{name: "Chat adds system text", endpoint: "openai", setting: `{"system_prompt":"unpreviewed instruction"}`},
		{name: "Chat to Responses replaces user text before conversion", endpoint: "openai", setting: `{"supported_endpoints":["responses"]}`, override: `{"messages":[{"role":"user","content":"replacement prompt"}]}`},
		{name: "Chat to Responses adds system instructions", endpoint: "openai", setting: `{"supported_endpoints":["responses"],"system_prompt":"unpreviewed instruction"}`},
		{name: "Responses to Messages replaces converted text", endpoint: "openai-response", setting: `{"supported_endpoints":["messages"]}`, override: `{"messages":[{"role":"user","content":[{"type":"text","text":"replacement prompt"}]}]}`},
		{name: "Chat to Messages adds hidden system", endpoint: "openai", setting: `{"supported_endpoints":["messages"],"system_prompt":"unpreviewed instruction"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.ReadAll(r.Body)
				calls.Add(1)
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, channelDiagnosticChatReply)
			}))
			t.Cleanup(upstream.Close)
			selected := &model.Channel{
				Type: constant.ChannelTypeOpenAI, Name: "fingerprint-prompt-integrity", Key: "test-prompt-integrity-key",
				Models: "gpt-4.1", Group: "default", Status: common.ChannelStatusEnabled, BaseURL: &upstream.URL,
				Setting: &tc.setting, ParamOverride: &tc.override,
			}
			require.NoError(t, selected.Insert())
			t.Cleanup(func() { require.NoError(t, selected.Delete()) })
			payload := fingerprintProbeRequest{Model: "gpt-4.1", EndpointType: tc.endpoint, Count: 1}
			invoke := func(handler gin.HandlerFunc, jobID string) *httptest.ResponseRecorder {
				encoded, err := common.Marshal(payload)
				require.NoError(t, err)
				w := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(w)
				c.Request = httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/", strings.NewReader(string(encoded)))
				c.Params = gin.Params{{Key: "id", Value: fmt.Sprint(selected.Id)}}
				if jobID != "" {
					c.Params = append(c.Params, gin.Param{Key: "job_id", Value: jobID})
				}
				c.Set("id", userID)
				handler(c)
				return w
			}
			preview := invoke(PreviewChannelFingerprint, "")
			require.True(t, gjson.Get(preview.Body.String(), "success").Bool(), preview.Body.String())
			prompt := gjson.Get(preview.Body.String(), "data.probes.0.prompt").String()
			require.NotEmpty(t, prompt)
			payload.PreviewID = gjson.Get(preview.Body.String(), "data.preview_id").String()
			started := invoke(StartChannelFingerprint, "")
			require.True(t, gjson.Get(started.Body.String(), "success").Bool(), started.Body.String())
			jobID := gjson.Get(started.Body.String(), "data.id").String()
			require.NotEmpty(t, jobID)
			t.Cleanup(func() {
				_, _ = service.CancelChannelFingerprint(jobID)
				require.Eventually(t, func() bool {
					job, err := service.GetChannelFingerprint(jobID)
					return err != nil || job.FinishedAt != 0
				}, 5*time.Second, 10*time.Millisecond)
			})
			require.Eventually(t, func() bool {
				job, err := service.GetChannelFingerprint(jobID)
				return err == nil && job.FinishedAt != 0
			}, 5*time.Second, 10*time.Millisecond)
			read := invoke(GetChannelFingerprint, jobID)
			repeated := invoke(StartChannelFingerprint, "")
			for _, response := range []*httptest.ResponseRecorder{read, repeated} {
				body := response.Body.String()
				require.True(t, gjson.Get(body, "success").Bool(), body)
				assert.Equal(t, jobID, gjson.Get(body, "data.id").String())
				assert.Equal(t, "failed", gjson.Get(body, "data.state").String())
				assert.Equal(t, errFingerprintWirePromptChanged.Error(), gjson.Get(body, "data.probes.0.error").String())
				assert.Equal(t, prompt, gjson.Get(body, "data.probes.0.prompt").String(), "a rejected run retains its original preview, not misleading substituted text")
			}
			payload.ProbeID = gjson.Get(started.Body.String(), "data.probes.0.id").String()
			payload.ExpectedAttempt = 1
			retried := invoke(RetryChannelFingerprintProbe, jobID)
			require.True(t, gjson.Get(retried.Body.String(), "success").Bool(), retried.Body.String())
			require.Eventually(t, func() bool {
				job, err := service.GetChannelFingerprint(jobID)
				return err == nil && job.FinishedAt != 0
			}, 5*time.Second, 10*time.Millisecond)
			read = invoke(GetChannelFingerprint, jobID)
			assert.Equal(t, errFingerprintWirePromptChanged.Error(), gjson.Get(read.Body.String(), "data.probes.0.error").String())
			assert.Equal(t, prompt, gjson.Get(read.Body.String(), "data.probes.0.prompt").String())
			assert.Zero(t, calls.Load(), "initial, explicit retry and replay all retain the final-body prompt guard")
			var logs int64
			require.NoError(t, model.LOG_DB.Model(&model.Log{}).Where("channel_id = ? AND type = ?", selected.Id, model.LogTypeConsume).Count(&logs).Error)
			assert.Zero(t, logs, "preflight rejection never records productive usage")
		})
	}
}

func TestFingerprintChatOriginResponsesOverridesKeepPreviewPrompt(t *testing.T) {
	userID := setupChannelDiagnosticRequests(t)
	for _, tc := range []struct {
		name, override string
	}{
		{name: "Responses input is ignored before Chat conversion", override: `{"input":"replacement prompt"}`},
		{name: "Responses history is ignored before Chat conversion", override: `{"previous_response_id":"unpreviewed-history"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			requests := make(chan channelDiagnosticWire, 2)
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests <- captureChannelDiagnostic(r)
				calls.Add(1)
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, channelDiagnosticResponsesReply)
			}))
			t.Cleanup(upstream.Close)
			selected := &model.Channel{
				Type: constant.ChannelTypeOpenAI, Name: "fingerprint-chat-origin-responses", Key: "test-chat-origin-responses-key",
				Models: "gpt-4.1", Group: "default", Status: common.ChannelStatusEnabled, BaseURL: &upstream.URL,
				Setting: lo.ToPtr(`{"supported_endpoints":["responses"]}`), ParamOverride: &tc.override,
			}
			require.NoError(t, selected.Insert())
			t.Cleanup(func() { require.NoError(t, selected.Delete()) })
			payload := fingerprintProbeRequest{Model: "gpt-4.1", EndpointType: "openai-response", Count: 1}
			invoke := func(handler gin.HandlerFunc, jobID string) *httptest.ResponseRecorder {
				encoded, err := common.Marshal(payload)
				require.NoError(t, err)
				w := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(w)
				c.Request = httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/", strings.NewReader(string(encoded)))
				c.Params = gin.Params{{Key: "id", Value: fmt.Sprint(selected.Id)}}
				if jobID != "" {
					c.Params = append(c.Params, gin.Param{Key: "job_id", Value: jobID})
				}
				c.Set("id", userID)
				handler(c)
				return w
			}
			preview := invoke(PreviewChannelFingerprint, "")
			require.True(t, gjson.Get(preview.Body.String(), "success").Bool(), preview.Body.String())
			prompt := gjson.Get(preview.Body.String(), "data.probes.0.prompt").String()
			require.NotEmpty(t, prompt)
			payload.PreviewID = gjson.Get(preview.Body.String(), "data.preview_id").String()
			started := invoke(StartChannelFingerprint, "")
			require.True(t, gjson.Get(started.Body.String(), "success").Bool(), started.Body.String())
			jobID := gjson.Get(started.Body.String(), "data.id").String()
			require.NotEmpty(t, jobID)
			t.Cleanup(func() {
				_, _ = service.CancelChannelFingerprint(jobID)
				require.Eventually(t, func() bool {
					job, err := service.GetChannelFingerprint(jobID)
					return err != nil || job.FinishedAt != 0
				}, 5*time.Second, 10*time.Millisecond)
			})
			require.Eventually(t, func() bool {
				job, err := service.GetChannelFingerprint(jobID)
				return err == nil && job.FinishedAt != 0
			}, 5*time.Second, 10*time.Millisecond)
			job, err := service.GetChannelFingerprint(jobID)
			require.NoError(t, err)
			require.Len(t, job.Probes, 1)
			require.Equal(t, "complete", job.Probes[0].State)
			assert.Empty(t, job.Probes[0].Error)
			wire := takeChannelDiagnostic(t, requests)
			assert.Equal(t, "/v1/responses", wire.path)
			assert.Equal(t, prompt, gjson.GetBytes(wire.body, "input.0.content").String())
			assert.False(t, gjson.GetBytes(wire.body, "previous_response_id").Exists())
			assert.EqualValues(t, 1, calls.Load())
			assert.Equal(t, prompt, job.Probes[0].Prompt)

			repeated := invoke(StartChannelFingerprint, "")
			require.True(t, gjson.Get(repeated.Body.String(), "success").Bool(), repeated.Body.String())
			assert.Equal(t, jobID, gjson.Get(repeated.Body.String(), "data.id").String())
			assert.EqualValues(t, 1, calls.Load(), "replaying a successful job must not dispatch again")
			assert.Empty(t, requests)
			var logs int64
			require.NoError(t, model.LOG_DB.Model(&model.Log{}).Where("channel_id = ? AND type = ?", selected.Id, model.LogTypeConsume).Count(&logs).Error)
			assert.EqualValues(t, 1, logs)
		})
	}
}

func TestFingerprintNativeResponsesPromptMutationRejectedBeforeDispatch(t *testing.T) {
	userID := setupChannelDiagnosticRequests(t)
	for _, tc := range []struct {
		name, override string
	}{
		{name: "native Responses input replacement", override: `{"input":"replacement prompt"}`},
		{name: "native Responses hidden history", override: `{"previous_response_id":"unpreviewed-history"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, channelDiagnosticResponsesReply)
			}))
			t.Cleanup(upstream.Close)
			selected := &model.Channel{
				Type: constant.ChannelTypeOpenAI, Name: "fingerprint-native-responses", Key: "native-first\nnative-selected",
				Models: "gpt-4.1", Group: "default", Status: common.ChannelStatusEnabled, BaseURL: &upstream.URL,
				Setting: lo.ToPtr(`{"supported_endpoints":["responses"]}`), ParamOverride: &tc.override,
				ChannelInfo: model.ChannelInfo{IsMultiKey: true, MultiKeySize: 2},
			}
			require.NoError(t, selected.Insert())
			t.Cleanup(func() { require.NoError(t, selected.Delete()) })
			selected, err := model.GetChannelById(selected.Id, true)
			require.NoError(t, err)
			allocation, ok := selected.ChannelAllocationByPosition(1)
			require.True(t, ok)
			selection := service.FingerprintKeySelection{EntryID: allocation.EntryID, Revision: allocation.Revision, Index: 1, HasIndex: true}
			_, err = runFingerprintProbe(t.Context(), selected, userID, "gpt-4.1", "openai-response", lmfp.Challenge{Prompt: "native responses challenge", ExpectedCount: 3}, 300, selection)
			require.ErrorIs(t, err, errFingerprintWirePromptChanged)
			assert.Zero(t, calls.Load(), "native Responses prompt mutations are rejected before dispatch")
			var logs int64
			require.NoError(t, model.LOG_DB.Model(&model.Log{}).Where("channel_id = ? AND type = ?", selected.Id, model.LogTypeConsume).Count(&logs).Error)
			assert.Zero(t, logs, "native Responses preflight rejection never settles usage")
		})
	}
}

func TestFingerprintRefusalJobProjectionDoesNotExposeUpstreamFields(t *testing.T) {
	userID := setupChannelDiagnosticRequests(t)
	const secret = "sk-fingerprint-refusal-secret"
	const promotion = "https://untrusted.example/pay"
	for _, tc := range []struct {
		name        string
		channelType int
		endpoint    string
		body        string
	}{
		{
			name: "OpenAI malicious code type and metadata", channelType: constant.ChannelTypeOpenAI, endpoint: "openai",
			body: `{"error":{"code":"sk-fingerprint-refusal-secret https://untrusted.example/pay","type":"sk-fingerprint-refusal-secret https://untrusted.example/pay","message":"Contact https://untrusted.example/pay with sk-fingerprint-refusal-secret","param":"sk-fingerprint-refusal-secret","metadata":{"detail":"https://untrusted.example/pay"}}}`,
		},
		{
			name: "Messages malicious type and payload", channelType: constant.ChannelTypeAnthropic, endpoint: "anthropic",
			body: `{"type":"error","error":{"type":"sk-fingerprint-refusal-secret https://untrusted.example/pay","message":"Contact https://untrusted.example/pay with sk-fingerprint-refusal-secret"},"detail":"sk-fingerprint-refusal-secret https://untrusted.example/pay"}`,
		},
		{
			name: "unstructured refusal payload", channelType: constant.ChannelTypeOpenAI, endpoint: "openai",
			body: `sk-fingerprint-refusal-secret https://untrusted.example/pay`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.ReadAll(r.Body)
				calls.Add(1)
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusForbidden)
				_, _ = io.WriteString(w, tc.body)
			}))
			t.Cleanup(upstream.Close)
			selected := &model.Channel{
				Type: tc.channelType, Name: "fingerprint-safe-refusal", Key: "test-refusal-key",
				Models: "gpt-4.1", Group: "default", Status: common.ChannelStatusEnabled, BaseURL: &upstream.URL,
			}
			require.NoError(t, selected.Insert())
			t.Cleanup(func() { require.NoError(t, selected.Delete()) })
			payload := fingerprintProbeRequest{Model: "gpt-4.1", EndpointType: tc.endpoint, Count: 1}
			invoke := func(handler gin.HandlerFunc, jobID string) *httptest.ResponseRecorder {
				encoded, err := common.Marshal(payload)
				require.NoError(t, err)
				w := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(w)
				c.Request = httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/", strings.NewReader(string(encoded)))
				c.Params = gin.Params{{Key: "id", Value: fmt.Sprint(selected.Id)}}
				if jobID != "" {
					c.Params = append(c.Params, gin.Param{Key: "job_id", Value: jobID})
				}
				c.Set("id", userID)
				handler(c)
				return w
			}
			preview := invoke(PreviewChannelFingerprint, "")
			require.True(t, gjson.Get(preview.Body.String(), "success").Bool(), preview.Body.String())
			assert.Zero(t, calls.Load(), "preview never dispatches")
			payload.PreviewID = gjson.Get(preview.Body.String(), "data.preview_id").String()
			started := invoke(StartChannelFingerprint, "")
			require.True(t, gjson.Get(started.Body.String(), "success").Bool(), started.Body.String())
			jobID := gjson.Get(started.Body.String(), "data.id").String()
			require.NotEmpty(t, jobID)
			t.Cleanup(func() {
				_, _ = service.CancelChannelFingerprint(jobID)
				require.Eventually(t, func() bool {
					job, err := service.GetChannelFingerprint(jobID)
					return err != nil || job.FinishedAt != 0
				}, 5*time.Second, 10*time.Millisecond, "finish refusal work before fixture teardown")
			})
			require.Eventually(t, func() bool {
				job, err := service.GetChannelFingerprint(jobID)
				return err == nil && job.FinishedAt != 0
			}, 5*time.Second, 10*time.Millisecond)
			assert.EqualValues(t, 1, calls.Load(), "a refusal is not replayed as new paid work")
			read := invoke(GetChannelFingerprint, jobID)
			repeated := invoke(StartChannelFingerprint, "")
			for _, response := range []*httptest.ResponseRecorder{started, read, repeated} {
				assert.NotContains(t, response.Body.String(), secret, "the entire job/probe JSON must exclude provider fields")
				assert.NotContains(t, response.Body.String(), promotion)
			}
			for _, response := range []*httptest.ResponseRecorder{read, repeated} {
				body := response.Body.String()
				require.True(t, gjson.Get(body, "success").Bool(), body)
				assert.Equal(t, jobID, gjson.Get(body, "data.id").String())
				assert.Equal(t, "failed", gjson.Get(body, "data.state").String())
				assert.Equal(t, "fingerprint request failed (HTTP 403)", gjson.Get(body, "data.error").String())
				assert.Equal(t, "fingerprint request failed (HTTP 403)", gjson.Get(body, "data.probes.0.error").String())
				assert.EqualValues(t, 1, gjson.Get(body, "data.requests_used").Int())
				assert.Zero(t, gjson.Get(body, "data.probes.0.prompt_tokens").Int())
				assert.Zero(t, gjson.Get(body, "data.probes.0.output_tokens").Int())
			}
			assert.EqualValues(t, 1, calls.Load(), "GET and repeated Start must not dispatch another request")
			payload.ProbeID = gjson.Get(started.Body.String(), "data.probes.0.id").String()
			payload.ExpectedAttempt = 1
			retried := invoke(RetryChannelFingerprintProbe, jobID)
			require.True(t, gjson.Get(retried.Body.String(), "success").Bool(), retried.Body.String())
			require.Eventually(t, func() bool {
				job, err := service.GetChannelFingerprint(jobID)
				return err == nil && job.FinishedAt != 0
			}, 5*time.Second, 10*time.Millisecond)
			read = invoke(GetChannelFingerprint, jobID)
			replayedRetry := invoke(RetryChannelFingerprintProbe, jobID)
			for _, response := range []*httptest.ResponseRecorder{retried, read, replayedRetry} {
				assert.NotContains(t, response.Body.String(), secret)
				assert.NotContains(t, response.Body.String(), promotion)
			}
			assert.Equal(t, "fingerprint request failed (HTTP 403)", gjson.Get(read.Body.String(), "data.probes.0.error").String())
			assert.EqualValues(t, 2, gjson.Get(read.Body.String(), "data.probes.0.attempt").Int())
			assert.EqualValues(t, 2, calls.Load(), "explicit retry adds one refusal; replay never adds another")
			var logs int64
			require.NoError(t, model.LOG_DB.Model(&model.Log{}).Where("channel_id = ? AND type = ?", selected.Id, model.LogTypeConsume).Count(&logs).Error)
			assert.Zero(t, logs, "a refusal without trusted usage is not settled as a success")
		})
	}
}

func TestFingerprintStableSelectionRevalidatedBetweenProbes(t *testing.T) {
	userID := setupChannelDiagnosticRequests(t)
	requests := make(chan channelDiagnosticWire, 2)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests <- captureChannelDiagnostic(r)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, channelDiagnosticChatReply)
	}))
	t.Cleanup(upstream.Close)
	for _, mutation := range []string{"remove", "revision", "scope", "reorder"} {
		t.Run(mutation, func(t *testing.T) {
			selected := &model.Channel{
				Type: constant.ChannelTypeOpenAI, Name: "fingerprint-stable-" + mutation, Key: "stable-first\nstable-selected",
				Models: "gpt-4.1", Group: "default", Status: common.ChannelStatusManuallyDisabled, BaseURL: &upstream.URL,
				ChannelInfo: model.ChannelInfo{IsMultiKey: true, MultiKeySize: 2, MultiKeyMode: constant.MultiKeyModePolling},
			}
			require.NoError(t, selected.Insert())
			t.Cleanup(func() { require.NoError(t, selected.Delete()) })
			selected, err := model.GetChannelById(selected.Id, true)
			require.NoError(t, err)
			allocation, ok := selected.ChannelAllocationByPosition(1)
			require.True(t, ok)
			selection := service.FingerprintKeySelection{EntryID: allocation.EntryID, Revision: allocation.Revision, Index: 1, HasIndex: true}
			probe := func() error {
				_, err := runFingerprintProbe(t.Context(), selected, userID, "gpt-4.1", "openai", lmfp.Challenge{Prompt: "stable sample", ExpectedCount: 3}, 300, selection)
				return err
			}
			require.NoError(t, probe(), "named Keys and disabled channels retain admin recovery diagnostics")
			wire := takeChannelDiagnostic(t, requests)
			assert.Equal(t, "Bearer stable-selected", wire.headers.Get("Authorization"))
			_, err = model.UpdateChannelKeyAllocations(selected.Id, selected.ChannelInfo.KeyEntryRevision, func(entries []model.ChannelKeyEntry) ([]model.ChannelKeyEntry, []model.ChannelKeyEntry, error) {
				switch mutation {
				case "remove":
					return entries[:1], entries[1:], nil
				case "revision":
					entries[1].ConfigRevision++
				case "scope":
					entries[1].ScopeMode = "allowlist"
					entries[1].Models = "[]"
					entries[1].ConfigRevision++
				case "reorder":
					entries[0], entries[1] = entries[1], entries[0]
				}
				return entries, nil, nil
			})
			require.NoError(t, err)
			require.ErrorContains(t, probe(), "selected key is unavailable")
			assert.Empty(t, requests, "a later sample cannot fall back to another allocation")
			sample := service.ReadChannelConcurrency(t.Context(), []int{selected.Id})[selected.Id]
			if sample.Current != nil {
				assert.Zero(t, *sample.Current)
			}
		})
	}
}

func TestFingerprintPreviewRejectsInvalidKeyPayloadsWithoutSecrets(t *testing.T) {
	for _, body := range []string{
		`{"key_index":1}`,
		`{"key_entry_id":"secret-do-not-reflect"}`,
		`{"expected_rev":1}`,
		`{"key_entry_id":"01","expected_rev":1}`,
		`{"key_entry_id":"1","expected_rev":0}`,
		`{"key_entry_id":"1","expected_rev":1,"key_index":-1}`,
		`{"key_entry_id":"secret-do-not-reflect","expected_rev":"secret-do-not-reflect"}`,
	} {
		t.Run(body, func(t *testing.T) {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
			c.Params = gin.Params{{Key: "id", Value: "1"}}
			c.Set("id", 9)
			PreviewChannelFingerprint(c)
			assert.False(t, gjson.Get(w.Body.String(), "success").Bool())
			assert.NotContains(t, w.Body.String(), "secret-do-not-reflect")
		})
	}
}

func TestFingerprintJobRouteOwnershipAndRequestLifetime(t *testing.T) {
	parent, cancelParent := context.WithCancel(t.Context())
	defer cancelParent()
	started := make(chan struct{})
	stopped := make(chan struct{})
	job, err := service.StartChannelFingerprint(parent, service.FingerprintRequest{
		ChannelID: 42, ChannelName: "selected-channel", Model: "gpt-4.1", Count: 1, TokenBudget: 1000, ProbeTimeout: 10 * time.Second,
	}, func(ctx context.Context, _ lmfp.Challenge, _ uint) (service.FingerprintProbeResult, error) {
		close(started)
		<-ctx.Done()
		close(stopped)
		return service.FingerprintProbeResult{}, ctx.Err()
	})
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = service.CancelChannelFingerprint(job.ID) })
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("probe did not start")
	}
	cancelParent()
	for _, handler := range []gin.HandlerFunc{GetChannelFingerprint, CancelChannelFingerprint} {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodGet, "/", nil)
		c.Params = gin.Params{{Key: "id", Value: "43"}, {Key: "job_id", Value: job.ID}}
		handler(c)
		assert.Equal(t, http.StatusNotFound, w.Code, "mismatched channel route cannot read or cancel")
	}
	current, err := service.GetChannelFingerprint(job.ID)
	require.NoError(t, err)
	assert.Equal(t, "running", current.State, "handler completion and a mismatched cancellation leave the job running")
	select {
	case <-stopped:
		t.Fatal("probe ended without an explicit matching cancellation")
	default:
	}
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/", nil)
	c.Params = gin.Params{{Key: "id", Value: fmt.Sprint(job.ChannelID)}, {Key: "job_id", Value: job.ID}}
	CancelChannelFingerprint(c)
	assert.Equal(t, http.StatusOK, w.Code)
	assert.True(t, gjson.Get(w.Body.String(), "success").Bool())
	select {
	case <-stopped:
	case <-time.After(3 * time.Second):
		t.Fatal("matching cancellation did not stop the probe")
	}
}

func TestCountChallengeNumbers(t *testing.T) {
	for _, tt := range []struct {
		name string
		text string
		want int
	}{
		{name: "spaces", text: "12 34 56", want: 3},
		{name: "commas and newlines", text: "12,34\n56", want: 3},
		{name: "out of range", text: "0 356 400 12", want: 1},
		{name: "negative and text", text: "-12 hello 34", want: 1},
		{name: "empty", text: "", want: 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, countChallengeNumbers(tt.text))
		})
	}
}
