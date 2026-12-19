package relay

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/internal/testutil"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/dto"
	relaytypes "github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	anyEndpointGeminiReply  = `{"modelVersion":"gemini-upstream","candidates":[{"content":{"role":"model","parts":[{"text":"hello from gemini"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":11,"candidatesTokenCount":7,"totalTokenCount":18}}`
	anyEndpointGeminiStream = "data: " + `{"modelVersion":"gemini-upstream","candidates":[{"content":{"role":"model","parts":[{"text":"hello from gemini"}]}}]}` + "\n\n" +
		"data: " + `{"modelVersion":"gemini-upstream","candidates":[{"content":{"role":"model","parts":[{"text":""}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":11,"candidatesTokenCount":7,"totalTokenCount":18}}` + "\n\n"
)

// TestAnyEndpointGeminiUpstreamMatrix covers every text client format served
// by an OpenAI channel that declares only the native Gemini endpoint: the
// outbound call is a Gemini generateContent request with the configured
// native auth, and the client receives its own protocol.
func TestAnyEndpointGeminiUpstreamMatrix(t *testing.T) {
	require.NoError(t, i18n.Init())
	service.InitHttpClient()
	testutil.UseInactiveChannelBudget(t)
	settings := model_setting.GetGlobalSettings()
	previous := *settings
	settings.PassThroughRequestEnabled = false
	settings.ChatCompletionsToResponsesPolicy.Enabled = false
	previousTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() {
		*settings = previous
		constant.StreamingTimeout = previousTimeout
	})

	clientRequest := func(client string, stream bool) (path, body string) {
		switch client {
		case "gemini":
			action := "generateContent"
			if stream {
				action = "streamGenerateContent?alt=sse"
			}
			return "/v1beta/models/model-alias:" + action, `{"contents":[{"role":"user","parts":[{"text":"hi"}]}],"generationConfig":{"maxOutputTokens":32}}`
		case "messages":
			return "/v1/messages", `{"model":"model-alias","max_tokens":32,"stream":` + strconv.FormatBool(stream) + `,"messages":[{"role":"user","content":"hi"}]}`
		case "responses":
			return "/v1/responses", `{"model":"model-alias","input":"hi","max_output_tokens":32,"stream":` + strconv.FormatBool(stream) + `}`
		default:
			return "/v1/chat/completions", `{"model":"model-alias","messages":[{"role":"user","content":"hi"}],"max_tokens":32,"stream":` + strconv.FormatBool(stream) + `}`
		}
	}
	assertClientPayload := func(t *testing.T, client string, stream bool, recorder *httptest.ResponseRecorder) {
		t.Helper()
		body := recorder.Body.String()
		assert.Contains(t, body, "hello from gemini")
		if stream {
			switch client {
			case "chat":
				assert.Equal(t, 1, strings.Count(body, "data: [DONE]"))
			case "messages":
				assert.Equal(t, 1, strings.Count(body, "event: message_stop"))
			case "responses":
				assert.Equal(t, 1, strings.Count(body, "event: response.completed"))
			case "gemini":
				assert.Contains(t, body, `"finishReason":"STOP"`)
			}
			return
		}
		switch client {
		case "gemini":
			assert.Contains(t, body, `"candidates"`)
		case "chat":
			assert.Contains(t, body, `"chat.completion`)
		case "messages":
			assert.Contains(t, body, `"type":"message"`)
		case "responses":
			assert.Contains(t, body, `"object":"response"`)
		}
	}

	for _, client := range []string{"chat", "responses", "messages", "gemini"} {
		for _, stream := range []bool{false, true} {
			t.Run(client+"/stream="+strconv.FormatBool(stream), func(t *testing.T) {

				type outbound struct {
					path, rawQuery string
					body           []byte
					header         http.Header
				}
				captured := make(chan outbound, 1)
				upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					body, err := io.ReadAll(r.Body)
					if !assert.NoError(t, err) {
						return
					}
					captured <- outbound{path: r.URL.Path, rawQuery: r.URL.RawQuery, body: body, header: r.Header.Clone()}
					if strings.Contains(r.URL.Path, ":streamGenerateContent") {
						w.Header().Set("Content-Type", "text/event-stream")
						_, _ = io.WriteString(w, anyEndpointGeminiStream)
						return
					}
					w.Header().Set("Content-Type", "application/json")
					_, _ = io.WriteString(w, anyEndpointGeminiReply)
				}))
				defer upstream.Close()

				channel := &model.Channel{
					Id: 91, Type: constant.ChannelTypeOpenAI, Key: "pool-key", Models: "model-alias", Group: "default",
					BaseURL:      common.GetPointer(upstream.URL),
					ModelMapping: common.GetPointer(`{"model-alias":"gemini-upstream"}`),
				}
				channelSettings := dto.ChannelSettings{SupportedEndpoints: []string{dto.ChannelEndpointGemini}}
				if stream {
					channelSettings.GeminiUpstreamAuth = dto.GeminiUpstreamAuthBearer
				}
				channel.SetSetting(channelSettings)

				recorder := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(recorder)
				path, body := clientRequest(client, stream)
				c.Request = httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
				c.Request.Header.Set("Content-Type", "application/json")
				t.Cleanup(func() { common.CleanupBodyStorage(c) })
				require.Nil(t, middleware.SetupChannelTestContext(c, channel, "model-alias", channel.Key, 0))

				var req dto.Request = &dto.GeneralOpenAIRequest{}
				format := relaytypes.RelayFormatOpenAI
				switch client {
				case "messages":
					req, format = &dto.ClaudeRequest{}, relaytypes.RelayFormatClaude
				case "responses":
					req, format = &dto.OpenAIResponsesRequest{}, relaytypes.RelayFormatOpenAIResponses
				case "gemini":
					req, format = &dto.GeminiChatRequest{}, relaytypes.RelayFormatGemini
				}
				require.NoError(t, common.UnmarshalJsonStr(body, req))
				info, err := relaycommon.GenRelayInfo(c, format, req, nil)
				require.NoError(t, err)
				info.InitChannelMeta(c)
				info.IsChannelTest, info.IsStream, info.DisablePing = true, stream, true
				require.NoError(t, helper.ModelMappedHelper(c, info, req))
				adaptor := GetAdaptor(info.ApiType)
				require.NotNil(t, adaptor)
				adaptor.Init(info)
				value, apiErr := RunChannelDiagnostic(c, info, adaptor, req)
				require.Nil(t, apiErr, "helper error: %v", apiErr)
				usage, ok := value.(*dto.Usage)
				require.True(t, ok)
				require.NotNil(t, usage)
				assert.Equal(t, 11, usage.PromptTokens)
				assert.Equal(t, 7, usage.CompletionTokens)
				assert.Equal(t, 18, usage.TotalTokens)
				require.Len(t, captured, 1)
				sent := <-captured
				wantAction := ":generateContent"
				if stream {
					wantAction = ":streamGenerateContent"
					assert.Equal(t, "alt=sse", sent.rawQuery)
				}
				assert.Equal(t, "/"+model_setting.GetGeminiVersionSetting("gemini-upstream")+"/models/gemini-upstream"+wantAction, sent.path)
				var sentReq dto.GeminiChatRequest
				require.NoError(t, common.Unmarshal(sent.body, &sentReq))
				require.NotEmpty(t, sentReq.Contents)
				require.NotEmpty(t, sentReq.Contents[0].Parts)
				assert.Equal(t, "hi", sentReq.Contents[0].Parts[0].Text)
				if stream {
					assert.Equal(t, "Bearer pool-key", sent.header.Get("Authorization"))
					assert.Empty(t, sent.header.Get("x-goog-api-key"))
				} else {
					assert.Equal(t, "pool-key", sent.header.Get("x-goog-api-key"))
					assert.Empty(t, sent.header.Get("Authorization"))
				}
				assertClientPayload(t, client, stream, recorder)
			})
		}
	}
}

func TestAnyEndpointModelOverridesKey(t *testing.T) {
	require.NoError(t, i18n.Init())
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1beta/models/A:generateContent", nil)
	settings := dto.ChannelSettings{
		SupportedEndpoints: []string{"chat"},
		ModelEndpoints:     map[string]string{"A": "gemini", "gemini-*": "gemini", "claude-*": "messages", "gpt-5*": "responses"},
	}
	for _, tc := range []struct {
		name, key, model string
		want             relaytypes.RelayFormat
	}{
		{name: "explicit key overrides exact model pin", key: "responses", model: "A", want: relaytypes.RelayFormatOpenAIResponses},
		{name: "inherit uses exact model pin", key: "inherit", model: "A", want: relaytypes.RelayFormatGemini},
		{name: "inherit gemini wildcard", key: "inherit", model: "gemini-3-pro", want: relaytypes.RelayFormatGemini},
		{name: "inherit claude wildcard", key: "inherit", model: "claude-sonnet-4", want: relaytypes.RelayFormatClaude},
		{name: "inherit gpt-5 wildcard", key: "inherit", model: "gpt-5-codex", want: relaytypes.RelayFormatOpenAIResponses},
		{name: "inherit unmapped chat", key: "inherit", model: "other", want: relaytypes.RelayFormatOpenAI},
		{name: "explicit key bypasses claude wildcard", key: "gemini", model: "claude-sonnet-4", want: relaytypes.RelayFormatGemini},
	} {
		t.Run(tc.name, func(t *testing.T) {
			info := &relaycommon.RelayInfo{RelayFormat: relaytypes.RelayFormatGemini, ChannelMeta: &relaycommon.ChannelMeta{
				ChannelType: constant.ChannelTypeOpenAI, ChannelKeyProtocol: tc.key, ChannelSetting: settings,
			}}
			info.OriginModelName = tc.model
			target, apiErr := resolveTextUpstreamEndpoint(c, info)
			require.Nil(t, apiErr)
			assert.Equal(t, tc.want, target)
		})
	}
	info := &relaycommon.RelayInfo{RelayFormat: relaytypes.RelayFormatGemini, ChannelMeta: &relaycommon.ChannelMeta{
		ChannelType: constant.ChannelTypeOpenAI, ChannelKeyProtocol: "responses", ChannelSetting: settings,
	}}
	info.OriginModelName = "A"
	// An explicit responses Key supports compaction; chat and gemini Keys
	// cannot convert it.
	info.RelayFormat = relaytypes.RelayFormatOpenAIResponsesCompaction
	compactionTarget, apiErr := resolveTextUpstreamEndpoint(c, info)
	require.Nil(t, apiErr)
	assert.Equal(t, relaytypes.RelayFormat(relaytypes.RelayFormatOpenAIResponsesCompaction), compactionTarget)
	for _, protocol := range []string{"chat", "gemini"} {
		info.ChannelKeyProtocol = protocol
		_, apiErr = resolveTextUpstreamEndpoint(c, info)
		require.NotNil(t, apiErr, protocol)
		assert.Equal(t, http.StatusBadRequest, apiErr.StatusCode)
		assert.True(t, relaytypes.IsSkipRetryError(apiErr))
	}
}
