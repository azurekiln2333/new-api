package channel

import (
	"bufio"
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/internal/testutil"
	"github.com/QuantumNous/new-api/pkg/requestpatch"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

type contextRequestAdaptor struct{ Adaptor }

func (contextRequestAdaptor) GetRequestURL(*relaycommon.RelayInfo) (string, error) {
	return "http://upstream.example/relay", nil
}

func (contextRequestAdaptor) SetupRequestHeader(*gin.Context, *http.Header, *relaycommon.RelayInfo) error {
	return nil
}

type contextRequestTransport func(*http.Request) (*http.Response, error)

func (f contextRequestTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestSiteReviewFinalOutboundControlsAndOrdinaryIsolation(t *testing.T) {
	testutil.UseInactiveChannelBudget(t)
	for _, tc := range []struct {
		name        string
		channelType int
		format      types.RelayFormat
		model, body string
		want        map[string]any
		absent      []string
		refused     bool
	}{
		{name: "DeepSeek after thinking suffix and overrides", channelType: constant.ChannelTypeDeepSeek, model: "deepseek-v4-flash", body: `{"model":"deepseek-v4-flash","messages":[],"max_tokens":8192,"max_completion_tokens":4096,"temperature":1,"stream":true,"n":8,"thinking":{"type":"enabled"},"reasoning_effort":"max","tools":[{"type":"web_search"}]}`, want: map[string]any{"max_tokens": float64(32), "temperature": float64(0), "stream": true, "thinking.type": "disabled", "response_format.type": "json_object"}, absent: []string{"max_completion_tokens", "reasoning_effort", "tools", "n"}},
		{name: "Volcengine final thinking override", channelType: constant.ChannelTypeVolcEngine, model: "deepseek-v4-flash", body: `{"model":"deepseek-v4-flash","messages":[],"max_tokens":4096,"thinking":{"type":"enabled"}}`, want: map[string]any{"max_tokens": float64(32), "temperature": float64(0), "thinking.type": "disabled", "stream": true}},
		{name: "OpenAI reasoning cap respects model sampling", channelType: constant.ChannelTypeOpenAI, model: "o3", body: `{"model":"o3","messages":[],"max_tokens":4096,"max_completion_tokens":8192,"temperature":1}`, want: map[string]any{"max_completion_tokens": float64(32), "stream": true}, absent: []string{"max_tokens", "temperature", "reasoning_effort"}},
		{name: "Responses has its own cap and format", channelType: constant.ChannelTypeOpenAI, format: types.RelayFormatOpenAIResponses, model: "gpt-4.1-mini", body: `{"model":"gpt-4.1-mini","input":[],"max_output_tokens":8192,"stream":true,"background":true,"text":{"format":{"type":"text"}}}`, want: map[string]any{"max_output_tokens": float64(32), "temperature": float64(0), "stream": true, "background": false, "text.format.type": "json_object"}, absent: []string{"max_tokens", "response_format"}},
		{name: "Claude uses provider disable capability", channelType: constant.ChannelTypeAnthropic, format: types.RelayFormatClaude, model: "claude-sonnet-4-6", body: `{"model":"claude-sonnet-4-6","messages":[],"max_tokens":8192,"thinking":{"type":"enabled","budget_tokens":4096}}`, want: map[string]any{"max_tokens": float64(32), "temperature": float64(0), "thinking.type": "disabled", "stream": true}, absent: []string{"thinking.budget_tokens", "response_format"}},
		{name: "mandatory-thinking Claude receives supported lowest mode", channelType: constant.ChannelTypeAnthropic, format: types.RelayFormatClaude, model: "claude-opus-5-5", body: `{"model":"claude-opus-5-5","messages":[],"max_tokens":8192,"temperature":1,"thinking":{"type":"enabled","budget_tokens":4096}}`, want: map[string]any{"max_tokens": float64(32), "thinking.type": "adaptive", "thinking.display": "omitted", "output_config.effort": "low", "stream": true}, absent: []string{"thinking.budget_tokens", "temperature"}},
		{name: "Gemini budget form", channelType: constant.ChannelTypeGemini, format: types.RelayFormatGemini, model: "gemini-2.5-flash", body: `{"contents":[],"generationConfig":{"maxOutputTokens":8192,"temperature":1,"candidateCount":8,"thinkingConfig":{"thinkingBudget":4096}}}`, want: map[string]any{"generationConfig.maxOutputTokens": float64(32), "generationConfig.temperature": float64(0), "generationConfig.candidateCount": float64(1), "generationConfig.responseMimeType": "application/json", "generationConfig.thinkingConfig.thinkingBudget": float64(0)}, absent: []string{"stream", "temperature", "max_tokens"}},
		{name: "Gemini mandatory thinking uses level not budget", channelType: constant.ChannelTypeGemini, format: types.RelayFormatGemini, model: "gemini-3.1-pro-preview", body: `{"contents":[],"generationConfig":{"thinkingConfig":{"thinkingBudget":8192}}}`, want: map[string]any{"generationConfig.maxOutputTokens": float64(32), "generationConfig.thinkingConfig.thinkingLevel": "low"}, absent: []string{"generationConfig.thinkingConfig.thinkingBudget", "thinking"}},
		{name: "native Ollama options", channelType: constant.ChannelTypeOllama, model: "qwen3", body: `{"model":"qwen3","messages":[],"options":{"num_predict":8192,"temperature":1},"think":true,"stream":true}`, want: map[string]any{"options.num_predict": float64(32), "options.temperature": float64(0), "stream": true, "think": false, "format": "json"}, absent: []string{"max_tokens", "temperature", "response_format"}},
		{name: "Bedrock Nova inference config", channelType: constant.ChannelTypeAws, model: "amazon.nova-pro-v1:0", body: `{"schemaVersion":"messages-v1","messages":[],"inferenceConfig":{"maxTokens":8192,"temperature":1}}`, want: map[string]any{"inferenceConfig.maxTokens": float64(32), "inferenceConfig.temperature": float64(0)}, absent: []string{"max_tokens", "stream", "thinking"}},
		{name: "Codex cannot honor a fixed output cap", channelType: constant.ChannelTypeCodex, format: types.RelayFormatOpenAIResponses, model: "gpt-5.1-codex", body: `{"model":"gpt-5.1-codex","input":[],"stream":true}`, refused: true},
		{name: "unrecognized vendor schema fails before charging", channelType: constant.ChannelTypeCohere, model: "command", body: `{"model":"command","message":"policy"}`, refused: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			zero := 0
			settings := dto.ChannelSettings{HTTPProtocol: dto.HTTPProtocolHTTP1, UpstreamFirstByteTimeoutSeconds: &zero}
			client, err := service.GetRelayHttpClientWithProxySettings("", settings)
			require.NoError(t, err)
			previous := client.Transport
			t.Cleanup(func() { client.Transport = previous })
			calls := 0
			var sent []byte
			client.Transport = contextRequestTransport(func(req *http.Request) (*http.Response, error) {
				calls++
				sent, err = io.ReadAll(req.Body)
				return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{}`))}, err
			})
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil).WithContext(common.WithSiteReviewCall(t.Context(), "review-source", tc.model))
			info := &relaycommon.RelayInfo{IsStream: true, RelayFormat: types.RelayFormatOpenAI, FinalRequestRelayFormat: tc.format,
				ChannelMeta: &relaycommon.ChannelMeta{ChannelType: tc.channelType, UpstreamModelName: tc.model, ChannelSetting: settings}}
			response, err := DoApiRequest(contextRequestAdaptor{}, c, info, strings.NewReader(tc.body))
			if tc.refused {
				require.Error(t, err)
				assert.Zero(t, calls)
				return
			}
			require.NoError(t, err)
			require.NoError(t, response.Body.Close())
			assert.Equal(t, 1, calls)
			assert.True(t, info.IsStream)
			for path, expected := range tc.want {
				assert.Equal(t, expected, gjson.GetBytes(sent, path).Value(), path)
			}
			for _, path := range tc.absent {
				assert.False(t, gjson.GetBytes(sent, path).Exists(), path)
			}
			// The same ordinary request keeps its exact body and transport behavior.
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
			info.FinalRequestRelayFormat = ""
			response, err = DoApiRequest(contextRequestAdaptor{}, c, info, strings.NewReader(tc.body))
			require.NoError(t, err)
			require.NoError(t, response.Body.Close())
			assert.Equal(t, tc.body, string(sent))
		})
	}
}

func TestAPIAndFormRequestsInheritClientCancellation(t *testing.T) {
	for name, request := range map[string]func(Adaptor, *gin.Context, *relaycommon.RelayInfo, io.Reader) (*http.Response, error){
		"json": DoApiRequest,
		"form": DoFormRequest,
	} {
		t.Run(name, func(t *testing.T) {
			zero := 0
			settings := dto.ChannelSettings{UpstreamFirstByteTimeoutSeconds: &zero}
			client, err := service.GetRelayHttpClientWithProxySettings("", settings)
			require.NoError(t, err)
			previousTransport := client.Transport
			t.Cleanup(func() { client.Transport = previousTransport })
			parent, cancel := context.WithCancel(context.Background())
			defer cancel()
			client.Transport = contextRequestTransport(func(req *http.Request) (*http.Response, error) {
				cancel()
				assert.ErrorIs(t, req.Context().Err(), context.Canceled)
				return nil, context.Canceled
			})
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader("{}")).WithContext(parent)
			info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{ChannelSetting: settings}}
			_, err = request(contextRequestAdaptor{}, c, info, strings.NewReader("{}"))
			require.Error(t, err)
		})
	}
}

func TestFirstByteTimeoutDoesNotCommitEarlySSEKeepAlive(t *testing.T) {
	testutil.UseInactiveChannelBudget(t)
	synctest.Test(t, func(t *testing.T) {
		clientConn, upstreamConn := net.Pipe()
		t.Cleanup(func() { _ = clientConn.Close(); _ = upstreamConn.Close() })
		upstreamClosed := make(chan error, 1)
		go func() {
			defer upstreamConn.Close()
			req, err := http.ReadRequest(bufio.NewReader(upstreamConn))
			if err == nil {
				_, err = io.Copy(io.Discard, req.Body)
				_ = req.Body.Close()
			}
			if err == nil {
				_, err = io.WriteString(upstreamConn, "HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\n\r\n")
			}
			if err == nil {
				var b [1]byte
				_, err = upstreamConn.Read(b[:])
			}
			upstreamClosed <- err
		}()
		previousTransport := http.DefaultTransport
		http.DefaultTransport = &http.Transport{DialContext: func(context.Context, string, string) (net.Conn, error) { return clientConn, nil }}
		service.ResetProxyClientCache()
		general := operation_setting.GetGeneralSetting()
		previousGeneral := *general
		general.PingIntervalEnabled, general.PingIntervalSeconds = true, 1
		t.Cleanup(func() {
			*general = previousGeneral
			http.DefaultTransport = previousTransport
			service.ResetProxyClientCache()
		})
		timeout := 3
		info := &relaycommon.RelayInfo{IsStream: true, ChannelMeta: &relaycommon.ChannelMeta{ChannelSetting: dto.ChannelSettings{
			HTTPProtocol: dto.HTTPProtocolHTTP1, UpstreamFirstByteTimeoutSeconds: &timeout,
		}}}
		recorder := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(recorder)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader("{}"))
		resp, err := DoApiRequest(contextRequestAdaptor{}, c, info, strings.NewReader("{}"))
		require.Error(t, err)
		assert.Nil(t, resp)
		assert.True(t, service.IsUpstreamFirstByteTimeout(err), "safe masking must preserve the typed cause")
		var gatewayErr *types.NewAPIError
		require.ErrorAs(t, err, &gatewayErr)
		assert.Equal(t, http.StatusGatewayTimeout, gatewayErr.StatusCode)
		assert.False(t, types.IsSkipRetryError(gatewayErr))
		assert.False(t, c.Writer.Written(), "a keepalive must not prohibit channel failover")
		assert.Empty(t, recorder.Body.String())
		assert.NoError(t, c.Request.Context().Err())
		assert.ErrorIs(t, <-upstreamClosed, io.EOF, "upstream is closed before another attempt can run")
	})
}

func TestNewTaskAPIRequestInheritsClientCancellation(t *testing.T) {
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	requestContext, cancel := context.WithCancel(context.Background())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil).WithContext(requestContext)

	upstream, err := newTaskAPIRequest(c, "https://provider.example/tasks", nil)
	require.NoError(t, err)
	cancel()

	require.ErrorIs(t, upstream.Context().Err(), context.Canceled)
}

// TestAPIRequestRefusesBoundChannelWithoutEgressPath proves the relay entry
// point resolves its client through the channel egress entry point and never
// falls back to a direct dial when the bound policy cannot be honored. Before
// this wiring, doRequest dialed directly and this test's transport call was the
// only hit.
func TestAPIRequestRefusesBoundChannelWithoutEgressPath(t *testing.T) {
	zero := 0
	settings := dto.ChannelSettings{UpstreamFirstByteTimeoutSeconds: &zero, EgressNodeMode: dto.EgressNodeModeInclude, EgressNodeRefs: []string{"member:1"}}
	client, err := service.GetRelayHttpClientWithProxySettings("", dto.ChannelSettings{UpstreamFirstByteTimeoutSeconds: &zero})
	require.NoError(t, err)
	previousTransport := client.Transport
	t.Cleanup(func() { client.Transport = previousTransport })
	var directCalls int
	client.Transport = contextRequestTransport(func(*http.Request) (*http.Response, error) {
		directCalls++
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{}`))}, nil
	})
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"gpt-4o"}`))
	info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{ChannelId: 4242, ChannelSetting: settings,
		ChannelBaseUrl: "https://api.openai.com", UpstreamModelName: "gpt-4o"}}

	_, err = DoApiRequest(contextRequestAdaptor{}, c, info, strings.NewReader(`{"model":"gpt-4o"}`))
	require.Error(t, err, "a bound channel with no resolvable egress path must fail instead of dialing directly")
	var gatewayErr *types.NewAPIError
	if assert.ErrorAs(t, err, &gatewayErr) {
		assert.Equal(t, "node_egress_unavailable", string(gatewayErr.GetErrorCode()))
		assert.Equal(t, http.StatusServiceUnavailable, gatewayErr.StatusCode)
	}
	assert.Zero(t, directCalls, "the relay must never fall back to the direct client of a bound channel")
}

func TestProcessHeaderOverride_ChannelTestSkipsPassthroughRules(t *testing.T) {
	t.Parallel()

	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	ctx.Request.Header.Set("X-Trace-Id", "trace-123")

	info := &relaycommon.RelayInfo{
		IsChannelTest: true,
		ChannelMeta: &relaycommon.ChannelMeta{
			HeadersOverride: map[string]any{
				"*": "",
			},
		},
	}

	headers, err := processHeaderOverride(info, ctx)
	require.NoError(t, err)
	require.Empty(t, headers)
}

func TestProcessHeaderOverride_InvalidPassthroughPatternIsChannelLocal(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	ctx.Request.Header.Set("X-Trace-Id", "trace-123")
	info := &relaycommon.RelayInfo{
		ChannelMeta: &relaycommon.ChannelMeta{
			HeadersOverride: map[string]any{"re:[": ""},
		},
	}
	_, err := processHeaderOverride(info, ctx)
	require.Error(t, err)
	var apiErr *types.NewAPIError
	require.ErrorAs(t, err, &apiErr)
	assert.Equal(t, types.ErrorCodeChannelHeaderOverrideInvalid, apiErr.GetErrorCode())
	assert.Equal(t, "channel", service.RelayErrorSource(apiErr))
}

func TestProcessHeaderOverride_ChannelTestSkipsClientHeaderPlaceholder(t *testing.T) {
	t.Parallel()

	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	ctx.Request.Header.Set("X-Trace-Id", "trace-123")

	info := &relaycommon.RelayInfo{
		IsChannelTest: true,
		ChannelMeta: &relaycommon.ChannelMeta{
			HeadersOverride: map[string]any{
				"X-Upstream-Trace": "{client_header:X-Trace-Id}",
			},
		},
	}

	headers, err := processHeaderOverride(info, ctx)
	require.NoError(t, err)
	_, ok := headers["x-upstream-trace"]
	require.False(t, ok)
}

func TestProcessHeaderOverride_NonTestKeepsClientHeaderPlaceholder(t *testing.T) {
	t.Parallel()

	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	ctx.Request.Header.Set("X-Trace-Id", "trace-123")

	info := &relaycommon.RelayInfo{
		IsChannelTest: false,
		ChannelMeta: &relaycommon.ChannelMeta{
			HeadersOverride: map[string]any{
				"X-Upstream-Trace": "{client_header:X-Trace-Id}",
			},
		},
	}

	headers, err := processHeaderOverride(info, ctx)
	require.NoError(t, err)
	require.Equal(t, "trace-123", headers["x-upstream-trace"])
}

func TestProcessHeaderOverride_RuntimeOverrideIsFinalHeaderMap(t *testing.T) {
	t.Parallel()

	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)

	info := &relaycommon.RelayInfo{
		IsChannelTest:             false,
		UseRuntimeHeadersOverride: true,
		RuntimeHeadersOverride: map[string]any{
			"x-static":  "runtime-value",
			"x-runtime": "runtime-only",
		},
		ChannelMeta: &relaycommon.ChannelMeta{
			HeadersOverride: map[string]any{
				"X-Static": "legacy-value",
				"X-Legacy": "legacy-only",
			},
		},
	}

	headers, err := processHeaderOverride(info, ctx)
	require.NoError(t, err)
	require.Equal(t, "runtime-value", headers["x-static"])
	require.Equal(t, "runtime-only", headers["x-runtime"])
	_, exists := headers["x-legacy"]
	require.False(t, exists)
}

func TestProcessHeaderOverride_PassthroughSkipsAcceptEncoding(t *testing.T) {
	t.Parallel()

	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	ctx.Request.Header.Set("X-Trace-Id", "trace-123")
	ctx.Request.Header.Set("Accept-Encoding", "gzip")

	info := &relaycommon.RelayInfo{
		IsChannelTest: false,
		ChannelMeta: &relaycommon.ChannelMeta{
			HeadersOverride: map[string]any{
				"*": "",
			},
		},
	}

	headers, err := processHeaderOverride(info, ctx)
	require.NoError(t, err)
	require.Equal(t, "trace-123", headers["x-trace-id"])

	_, hasAcceptEncoding := headers["accept-encoding"]
	require.False(t, hasAcceptEncoding)
}

func TestProcessHeaderOverride_PassHeadersTemplateSetsRuntimeHeaders(t *testing.T) {
	t.Parallel()

	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	ctx.Request.Header.Set("Originator", "Codex CLI")
	ctx.Request.Header.Set("Session_id", "sess-123")

	info := &relaycommon.RelayInfo{
		IsChannelTest: false,
		RequestHeaders: map[string]string{
			"Originator": "Codex CLI",
			"Session_id": "sess-123",
		},
		ChannelMeta: &relaycommon.ChannelMeta{
			ParamOverride: map[string]any{
				"operations": []any{
					map[string]any{
						"mode":  "pass_headers",
						"value": []any{"Originator", "Session_id", "X-Codex-Beta-Features"},
					},
				},
			},
			HeadersOverride: map[string]any{
				"X-Static": "legacy-value",
			},
		},
	}

	_, err := relaycommon.ApplyParamOverrideWithRelayInfo([]byte(`{"model":"gpt-4.1"}`), info)
	require.NoError(t, err)
	require.True(t, info.UseRuntimeHeadersOverride)
	require.Equal(t, "Codex CLI", info.RuntimeHeadersOverride["originator"])
	require.Equal(t, "sess-123", info.RuntimeHeadersOverride["session_id"])
	_, exists := info.RuntimeHeadersOverride["x-codex-beta-features"]
	require.False(t, exists)
	require.Equal(t, "legacy-value", info.RuntimeHeadersOverride["x-static"])

	headers, err := processHeaderOverride(info, ctx)
	require.NoError(t, err)
	require.Equal(t, "Codex CLI", headers["originator"])
	require.Equal(t, "sess-123", headers["session_id"])
	_, exists = headers["x-codex-beta-features"]
	require.False(t, exists)

	upstreamReq := httptest.NewRequest(http.MethodPost, "https://example.com/v1/responses", nil)
	applyHeaderOverrideToRequest(upstreamReq, headers)
	require.Equal(t, "Codex CLI", upstreamReq.Header.Get("Originator"))
	require.Equal(t, "sess-123", upstreamReq.Header.Get("Session_id"))
	require.Empty(t, upstreamReq.Header.Get("X-Codex-Beta-Features"))
}

func TestProcessHeaderOverride_OverridesUserAgentOnUpstreamRequest(t *testing.T) {
	t.Parallel()

	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)

	info := &relaycommon.RelayInfo{
		ChannelMeta: &relaycommon.ChannelMeta{
			HeadersOverride: map[string]any{
				"User-Agent": "codex_cli_rs/0.164.0 (Windows 10.0.19045; x86_64)",
				"originator": "codex_cli_rs",
			},
		},
	}

	headers, err := processHeaderOverride(info, ctx)
	require.NoError(t, err)

	upstreamReq := httptest.NewRequest(http.MethodPost, "https://example.com/v1/responses", nil)
	// Simulate the adaptor's default before the override is applied.
	upstreamReq.Header.Set("User-Agent", "Go-http-client/1.1")
	applyHeaderOverrideToRequest(upstreamReq, headers)

	require.Equal(t, "codex_cli_rs/0.164.0 (Windows 10.0.19045; x86_64)", upstreamReq.Header.Get("User-Agent"))
	require.Equal(t, "codex_cli_rs", upstreamReq.Header.Get("Originator"))
}

func TestApplyHeaderOverrideKeepsPluginHeaderReplacementAudit(t *testing.T) {
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	info := &relaycommon.RelayInfo{
		RequestPluginHeaders: []requestpatch.Effect{{Set: map[string]string{"X-Vendor": "plugin-value"}}},
		RequestPluginRecord: []relaycommon.RequestPluginRecord{{
			Stage:   "outbound",
			Headers: &relaycommon.RequestPluginHeaderChange{Set: []string{"x-vendor"}},
		}},
		ChannelMeta: &relaycommon.ChannelMeta{
			HeadersOverride: map[string]any{"X-Vendor": "channel-value"},
		},
	}
	upstreamReq := httptest.NewRequest(http.MethodPost, "https://example.com/v1/chat/completions", nil)

	require.NoError(t, ApplyHeaderOverride(info, ctx, upstreamReq))

	assert.Equal(t, "channel-value", upstreamReq.Header.Get("X-Vendor"))
	assert.Equal(t, []string{"x-vendor"}, info.RequestPluginRecord[0].Headers.Overridden)
}

func TestToWebSocketURL(t *testing.T) {
	for input, want := range map[string]string{
		"https://api.openai.com/v1/responses":             "wss://api.openai.com/v1/responses",
		"http://127.0.0.1:3000/v1/responses":              "ws://127.0.0.1:3000/v1/responses",
		"wss://chatgpt.com/backend-api/codex/responses":   "wss://chatgpt.com/backend-api/codex/responses",
		"ws://127.0.0.1:3000/backend-api/codex/responses": "ws://127.0.0.1:3000/backend-api/codex/responses",
	} {
		assert.Equal(t, want, toWebSocketURL(input), input)
	}
}
