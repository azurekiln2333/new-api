package openai

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The next upstream read stays blocked until the scanner closes its body.
// The channels let the downstream writer force cancellation during the final
// callback without depending on sleeps or goroutine scheduling.
type responsesLifecycleBody struct {
	data      *strings.Reader
	waiting   chan struct{}
	closed    chan struct{}
	readOnce  sync.Once
	closeOnce sync.Once
	readErr   error
	closeErr  error
}

func (b *responsesLifecycleBody) Read(p []byte) (int, error) {
	if b.data.Len() > 0 {
		return b.data.Read(p)
	}
	b.readOnce.Do(func() { close(b.waiting) })
	if b.readErr != nil {
		return 0, b.readErr
	}
	<-b.closed
	return 0, b.closeErr
}

func (b *responsesLifecycleBody) Close() error {
	b.closeOnce.Do(func() { close(b.closed) })
	return nil
}

type responsesLifecycleWriter struct {
	*httptest.ResponseRecorder
	body              *responsesLifecycleBody
	cancel            context.CancelFunc
	cancelBeforeFlush bool
	waitForCleanup    bool
	failWrite         int
	writeErr          error
	flushErr          error
	writes            int
	needle            string
}

func (w *responsesLifecycleWriter) Write(p []byte) (int, error) {
	w.writes++
	if w.writes == w.failWrite {
		return 0, w.writeErr
	}
	n, err := w.ResponseRecorder.Write(p)
	if w.cancelBeforeFlush && strings.Contains(w.Body.String(), w.needle) {
		<-w.body.waiting
		w.cancel()
		<-w.body.closed
	}
	return n, err
}

func (w *responsesLifecycleWriter) Flush() {
	w.ResponseRecorder.Flush()
	if !strings.Contains(w.Body.String(), w.needle) || w.body == nil {
		return
	}
	<-w.body.waiting
	if w.cancel != nil {
		w.cancel()
	}
	if w.waitForCleanup {
		<-w.body.closed
	}
}

func (w *responsesLifecycleWriter) FlushError() error {
	return w.flushErr
}

func TestOaiResponsesStreamHandlerCompletionLifecycle(t *testing.T) {
	oldMode, oldTimeout := gin.Mode(), constant.StreamingTimeout
	gin.SetMode(gin.TestMode)
	constant.StreamingTimeout = 1
	t.Cleanup(func() {
		gin.SetMode(oldMode)
		constant.StreamingTimeout = oldTimeout
	})

	for _, tc := range []struct {
		name              string
		event             string
		responseStatus    string
		cancel            bool
		cancelBeforeFlush bool
		closeEOF          bool
		eof               bool
		scannerError      bool
		priorError        bool
		failWrite         int
		failFlush         bool
		wantEnd           relaycommon.StreamEndReason
		wantError         bool
	}{
		{name: "completed without upstream EOF", event: "response.completed", responseStatus: "completed", wantEnd: relaycommon.StreamEndReasonDone},
		{name: "done alias without upstream EOF", event: "response.done", responseStatus: "completed", wantEnd: relaycommon.StreamEndReasonDone},
		{name: "disconnect during terminal flush", event: "response.completed", responseStatus: "completed", cancel: true, wantEnd: relaycommon.StreamEndReasonDone},
		{name: "completion then cancellation and cleanup EOF", event: "response.completed", responseStatus: "completed", cancel: true, closeEOF: true, wantEnd: relaycommon.StreamEndReasonDone},
		{name: "midstream disconnect", event: "response.output_text.delta", cancel: true, wantEnd: relaycommon.StreamEndReasonClientGone, wantError: true},
		{name: "midstream disconnect followed by cleanup EOF", event: "response.output_text.delta", cancel: true, closeEOF: true, wantEnd: relaycommon.StreamEndReasonClientGone, wantError: true},
		{name: "cancellation before flush", event: "response.completed", responseStatus: "completed", cancel: true, cancelBeforeFlush: true, wantEnd: relaycommon.StreamEndReasonClientGone, wantError: true},
		{name: "event write failure", event: "response.completed", responseStatus: "completed", failWrite: 1, wantEnd: relaycommon.StreamEndReasonHandlerStop, wantError: true},
		{name: "flush failure", event: "response.completed", responseStatus: "completed", failFlush: true, wantEnd: relaycommon.StreamEndReasonHandlerStop, wantError: true},
		{name: "protocol error before completion", event: "response.completed", responseStatus: "completed", priorError: true, cancel: true, wantEnd: relaycommon.StreamEndReasonClientGone, wantError: true},
		{name: "upstream read failure before handler returns", event: "response.completed", responseStatus: "completed", scannerError: true, wantEnd: relaycommon.StreamEndReasonScannerErr, wantError: true},
		{name: "done with failed response", event: "response.done", responseStatus: "failed", eof: true, wantEnd: relaycommon.StreamEndReasonEOF, wantError: true},
		{name: "done with incomplete response", event: "response.done", responseStatus: "incomplete", eof: true, wantEnd: relaycommon.StreamEndReasonEOF},
	} {
		t.Run(tc.name, func(t *testing.T) {
			payload := fmt.Sprintf(`{"type":%q,"response":{"status":%q,"usage":{"input_tokens":7,"output_tokens":5,"total_tokens":12},"output":[{"id":"img_1","type":"image_generation_call","status":"completed","result":"image-data"}]}}`, tc.event, tc.responseStatus)
			if tc.responseStatus == "" {
				payload = `{"type":"response.output_text.delta","delta":"hello"}`
			}
			sse := "data: " + payload + "\n\n"
			if tc.priorError {
				sse = "data: invalid JSON\n\n" + sse
			}
			body := &responsesLifecycleBody{data: strings.NewReader(sse), waiting: make(chan struct{}), closed: make(chan struct{}), closeErr: io.ErrClosedPipe}
			if tc.closeEOF {
				body.closeErr = io.EOF
			}
			if tc.scannerError {
				body.readErr = io.ErrUnexpectedEOF
			}
			t.Cleanup(func() { require.NoError(t, body.Close()) })
			ctx, cancel := context.WithCancel(context.Background())
			t.Cleanup(cancel)
			writer := &responsesLifecycleWriter{
				ResponseRecorder: httptest.NewRecorder(), body: body, needle: payload + "\n\n",
				cancelBeforeFlush: tc.cancelBeforeFlush, waitForCleanup: tc.cancel || tc.scannerError,
				failWrite: tc.failWrite, writeErr: errors.New("downstream write failed"),
			}
			if tc.cancel {
				writer.cancel = cancel
			}
			if tc.failFlush {
				writer.flushErr = writer.writeErr
			}
			var upstream io.ReadCloser = body
			if tc.eof {
				upstream = io.NopCloser(strings.NewReader(sse))
				writer.body = nil
			}
			c, _ := gin.CreateTestContext(writer)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil).WithContext(ctx)
			info := &relaycommon.RelayInfo{
				OriginModelName: "gpt-4o", IsStream: true, DisablePing: true, StartTime: time.Now(),
				RelayFormat: types.RelayFormatOpenAIResponses,
				ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "gpt-4o"},
			}
			info.SetEstimatePromptTokens(7)
			resp := &http.Response{StatusCode: http.StatusOK, Body: upstream, Header: http.Header{"Content-Type": {"text/event-stream"}}}
			usage, apiErr := OaiResponsesStreamHandler(c, info, resp)
			require.Nil(t, apiErr)
			require.NotNil(t, usage)
			require.NotNil(t, info.StreamStatus)
			if tc.responseStatus == "failed" {
				assert.Contains(t, []relaycommon.StreamEndReason{relaycommon.StreamEndReasonEOF, relaycommon.StreamEndReasonHandlerStop}, info.StreamStatus.EndReason)
			} else {
				assert.Equal(t, tc.wantEnd, info.StreamStatus.EndReason)
			}
			assert.Equal(t, tc.responseStatus, info.StreamStatus.ResponseOutcome())
			log := service.GenerateTextOtherInfo(c, info, 1, 1, 1, 0, 1, 0, 1).Snapshot()["stream_status"].(map[string]any)
			assert.Equal(t, tc.wantError, log["status"] == "error")
			if tc.responseStatus != "" {
				assert.Equal(t, 7, usage.PromptTokens)
				assert.Equal(t, 5, usage.CompletionTokens)
				assert.Equal(t, 12, usage.TotalTokens)
				require.NotNil(t, info.ResponsesUsageInfo)
				require.Contains(t, info.ResponsesUsageInfo.BuiltInTools, dto.BuildInToolImageGeneration)
				assert.Equal(t, 1, info.ResponsesUsageInfo.BuiltInTools[dto.BuildInToolImageGeneration].CallCount)
			}
			if tc.responseStatus == "failed" {
				assert.Contains(t, writer.Body.String(), "event: response.failed\n")
			} else if tc.failWrite == 0 {
				assert.Contains(t, writer.Body.String(), payload+"\n\n")
			} else {
				assert.ErrorIs(t, info.StreamStatus.EndError, writer.writeErr)
			}
			if tc.failFlush {
				assert.ErrorIs(t, info.StreamStatus.EndError, writer.flushErr)
			}
			if !tc.eof {
				select {
				case <-body.closed:
				default:
					t.Fatal("upstream body was not closed")
				}
			}
		})
	}
}

func TestOaiResponsesHandlerCountsOutputCallsNotDeclarations(t *testing.T) {
	gin.SetMode(gin.TestMode)
	operation_setting.SetToolPriceForTest("priced_fn", 5.0)
	t.Cleanup(func() {
		operation_setting.DeleteToolPriceForTest("priced_fn")
	})

	body, err := common.Marshal(dto.OpenAIResponsesResponse{
		Tools: []map[string]any{
			{"type": "web_search_preview"},
			{"type": "file_search"},
		},
		Output: []dto.ResponsesOutput{
			{Type: dto.BuildInCallWebSearchCall},
			{Type: dto.BuildInCallWebSearchCall},
			{Type: dto.BuildInCallFunctionCall, Name: "priced_fn"},
			{Type: dto.BuildInCallFunctionCall, Name: "unpriced_fn"},
		},
		Usage: &dto.Usage{InputTokens: 1, OutputTokens: 1, TotalTokens: 2},
	})
	require.NoError(t, err)

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)

	info := &relaycommon.RelayInfo{
		OriginModelName: "gpt-5.1",
		ResponsesUsageInfo: &relaycommon.ResponsesUsageInfo{
			BuiltInTools: map[string]*relaycommon.BuildInToolInfo{
				dto.BuildInToolWebSearchPreview: {ToolName: dto.BuildInToolWebSearchPreview, CallCount: 0},
				dto.BuildInToolFileSearch:       {ToolName: dto.BuildInToolFileSearch, CallCount: 0},
			},
		},
	}
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Body:       io.NopCloser(bytes.NewReader(body)),
		Header:     http.Header{"Content-Type": []string{"application/json"}},
	}

	usage, apiErr := OaiResponsesHandler(c, info, resp)
	require.Nil(t, apiErr)
	require.NotNil(t, usage)
	assert.Equal(t, 2, info.ResponsesUsageInfo.BuiltInTools[dto.BuildInToolWebSearchPreview].CallCount)
	assert.Equal(t, 0, info.ResponsesUsageInfo.BuiltInTools[dto.BuildInToolFileSearch].CallCount)
	require.Contains(t, info.ResponsesUsageInfo.BuiltInTools, "priced_fn")
	assert.Equal(t, 1, info.ResponsesUsageInfo.BuiltInTools["priced_fn"].CallCount)
	assert.NotContains(t, info.ResponsesUsageInfo.BuiltInTools, "unpriced_fn")
}

func TestOaiResponsesHandlerDeclaredToolsWithoutOutputCountZero(t *testing.T) {
	gin.SetMode(gin.TestMode)

	body, err := common.Marshal(dto.OpenAIResponsesResponse{
		Tools: []map[string]any{
			{"type": "web_search_preview"},
			{"type": "file_search"},
		},
		Output: []dto.ResponsesOutput{
			{Type: "message", Role: "assistant"},
		},
		Usage: &dto.Usage{InputTokens: 1, OutputTokens: 1, TotalTokens: 2},
	})
	require.NoError(t, err)

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)

	info := &relaycommon.RelayInfo{
		OriginModelName: "gpt-5.1",
		ResponsesUsageInfo: &relaycommon.ResponsesUsageInfo{
			BuiltInTools: map[string]*relaycommon.BuildInToolInfo{
				dto.BuildInToolWebSearchPreview: {ToolName: dto.BuildInToolWebSearchPreview, CallCount: 0},
				dto.BuildInToolFileSearch:       {ToolName: dto.BuildInToolFileSearch, CallCount: 0},
			},
		},
	}
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Body:       io.NopCloser(bytes.NewReader(body)),
		Header:     http.Header{"Content-Type": []string{"application/json"}},
	}

	_, apiErr := OaiResponsesHandler(c, info, resp)
	require.Nil(t, apiErr)
	assert.Equal(t, 0, info.ResponsesUsageInfo.BuiltInTools[dto.BuildInToolWebSearchPreview].CallCount)
	assert.Equal(t, 0, info.ResponsesUsageInfo.BuiltInTools[dto.BuildInToolFileSearch].CallCount)
}

func TestOaiResponsesHandlerCountsCompletedImageGenerationOutputs(t *testing.T) {
	gin.SetMode(gin.TestMode)

	body, err := common.Marshal(dto.OpenAIResponsesResponse{
		Status: []byte(`"completed"`),
		Output: []dto.ResponsesOutput{
			{
				Type:   dto.ResponsesOutputTypeImageGenerationCall,
				ID:     "img_1",
				Status: "completed",
				Result: "base64-a",
			},
			{
				Type:   dto.ResponsesOutputTypeImageGenerationCall,
				ID:     "img_2",
				Status: "completed",
				Result: "base64-b",
			},
			{
				Type:   dto.ResponsesOutputTypeImageGenerationCall,
				ID:     "img_empty",
				Status: "completed",
				Result: "",
			},
		},
		Usage: &dto.Usage{InputTokens: 1, OutputTokens: 1, TotalTokens: 2},
	})
	require.NoError(t, err)

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	info := &relaycommon.RelayInfo{OriginModelName: "gpt-5.1"}
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Body:       io.NopCloser(bytes.NewReader(body)),
		Header:     http.Header{"Content-Type": []string{"application/json"}},
	}

	_, apiErr := OaiResponsesHandler(c, info, resp)
	require.Nil(t, apiErr)
	require.Contains(t, info.ResponsesUsageInfo.BuiltInTools, dto.BuildInToolImageGeneration)
	assert.Equal(t, 2, info.ResponsesUsageInfo.BuiltInTools[dto.BuildInToolImageGeneration].CallCount)
	assert.False(t, c.GetBool("image_generation_call"))
}

func TestOaiResponsesHandlerCountsImageGenerationOnIncompleteStatus(t *testing.T) {
	gin.SetMode(gin.TestMode)

	body, err := common.Marshal(dto.OpenAIResponsesResponse{
		Status: []byte(`"incomplete"`),
		Output: []dto.ResponsesOutput{
			{
				Type:   dto.ResponsesOutputTypeImageGenerationCall,
				ID:     "img_1",
				Status: "completed",
				Result: "base64-a",
			},
		},
		Usage: &dto.Usage{InputTokens: 1, OutputTokens: 1, TotalTokens: 2},
	})
	require.NoError(t, err)

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	info := &relaycommon.RelayInfo{
		OriginModelName: "gpt-5.1",
		ResponsesUsageInfo: &relaycommon.ResponsesUsageInfo{
			BuiltInTools: map[string]*relaycommon.BuildInToolInfo{
				dto.BuildInToolImageGeneration: {ToolName: dto.BuildInToolImageGeneration, CallCount: 0},
			},
		},
	}
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Body:       io.NopCloser(bytes.NewReader(body)),
		Header:     http.Header{"Content-Type": []string{"application/json"}},
	}

	_, apiErr := OaiResponsesHandler(c, info, resp)
	require.Nil(t, apiErr)
	assert.Equal(t, 1, info.ResponsesUsageInfo.BuiltInTools[dto.BuildInToolImageGeneration].CallCount)
}

func runResponsesImageBillingStream(t *testing.T, events ...string) *relaycommon.RelayInfo {
	t.Helper()
	gin.SetMode(gin.TestMode)
	oldTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() {
		constant.StreamingTimeout = oldTimeout
	})

	var body strings.Builder
	for _, event := range events {
		body.WriteString("data: ")
		body.WriteString(event)
		body.WriteString("\n\n")
	}
	body.WriteString("data: [DONE]\n\n")

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	c.Set(common.RequestIdKey, "responses-image-billing-test")
	info := &relaycommon.RelayInfo{
		OriginModelName: "gpt-5.1",
		DisablePing:     true,
		ChannelMeta: &relaycommon.ChannelMeta{
			UpstreamModelName: "gpt-5.1",
		},
	}
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Body:       io.NopCloser(strings.NewReader(body.String())),
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
	}

	_, apiErr := OaiResponsesStreamHandler(c, info, resp)
	require.Nil(t, apiErr)
	require.NotNil(t, info.ResponsesUsageInfo)
	require.Contains(t, info.ResponsesUsageInfo.BuiltInTools, dto.BuildInToolImageGeneration)
	return info
}

func TestOaiResponsesStreamHandlerDeduplicatesCompletedImageOutput(t *testing.T) {
	item := `{"type":"image_generation_call","id":"img_1","call_id":"call_1","status":"completed","result":"base64-a"}`
	info := runResponsesImageBillingStream(
		t,
		`{"type":"response.output_item.done","output_index":0,"item":`+item+`}`,
		`{"type":"response.completed","response":{"status":"completed","output":[`+item+`],"usage":{"input_tokens":1,"output_tokens":1,"total_tokens":2}}}`,
	)

	assert.Equal(t, 1, info.ResponsesUsageInfo.BuiltInTools[dto.BuildInToolImageGeneration].CallCount)
}

func TestOaiResponsesStreamHandlerCountsImageOutputOnIncomplete(t *testing.T) {
	info := runResponsesImageBillingStream(
		t,
		`{"type":"response.output_item.done","output_index":0,"item":{"type":"image_generation_call","id":"img_1","status":"completed","result":"base64-a"}}`,
		`{"type":"response.incomplete","response":{"status":"incomplete"}}`,
	)

	assert.Equal(t, 1, info.ResponsesUsageInfo.BuiltInTools[dto.BuildInToolImageGeneration].CallCount)
}

func TestOaiResponsesStreamHandlerDoesNotCountPartialImageEvent(t *testing.T) {
	info := runResponsesImageBillingStream(
		t,
		`{"type":"response.image_generation_call.partial_image","output_index":0,"partial_image_b64":"partial-bytes"}`,
		`{"type":"response.completed","response":{"status":"completed","output":[]}}`,
	)

	assert.Equal(t, 0, info.ResponsesUsageInfo.BuiltInTools[dto.BuildInToolImageGeneration].CallCount)
}

// The 12h cache-write split reaches billing from JSON, stream and compaction
// responses. The usage is the OpenAI prompt caching guide example.
func TestOaiResponsesHandlersKeepCacheWriteTTLSplit(t *testing.T) {
	gin.SetMode(gin.TestMode)
	oldTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() {
		constant.StreamingTimeout = oldTimeout
	})

	const usage = `"usage":{"input_tokens":12000,"output_tokens":0,"total_tokens":12000,"input_tokens_details":{"cached_tokens":4000,"cache_write_tokens":7000,"cache_write_tokens_details":{"ttl_30m_tokens":3000,"ttl_12h_tokens":4000}}}`
	const response = `{"id":"resp_1","object":"response","model":"gpt-6-astra","status":"completed","output":[],` + usage + `}`
	for _, tt := range []struct {
		name, contentType, body string
	}{
		{"json", "application/json", response},
		{"stream", "text/event-stream", `data: {"type":"response.completed","response":` + response + "}\n\ndata: [DONE]\n\n"},
		{"compaction", "application/json", `{"id":"cmp_1","object":"response.compaction","output":[],` + usage + `}`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
			info := &relaycommon.RelayInfo{
				RelayFormat:     types.RelayFormatOpenAIResponses,
				OriginModelName: "gpt-6-astra",
				IsStream:        tt.name == "stream",
				DisablePing:     true,
				ChannelMeta:     &relaycommon.ChannelMeta{ChannelType: constant.ChannelTypeOpenAI, UpstreamModelName: "gpt-6-astra"},
			}
			resp := &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(tt.body)),
				Header:     http.Header{"Content-Type": []string{tt.contentType}},
			}
			var usage *dto.Usage
			var apiErr *types.NewAPIError
			switch tt.name {
			case "json":
				usage, apiErr = OaiResponsesHandler(c, info, resp)
			case "stream":
				usage, apiErr = OaiResponsesStreamHandler(c, info, resp)
			default:
				usage, apiErr = OaiResponsesCompactionHandler(c, resp)
			}
			require.Nil(t, apiErr)
			require.NotNil(t, usage)
			assert.Equal(t, 12000, usage.PromptTokens)
			assert.Equal(t, 4000, usage.PromptTokensDetails.CachedTokens)
			assert.Equal(t, 7000, usage.PromptTokensDetails.CacheCreationTokensTotal())
			assert.Equal(t, 4000, usage.PromptTokensDetails.CacheWrite12hTokens())
		})
	}
}

func TestOaiResponsesHandlerRewritesSGLangCreatedAtToInt(t *testing.T) {
	gin.SetMode(gin.TestMode)

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)

	info := &relaycommon.RelayInfo{
		ChannelMeta: &relaycommon.ChannelMeta{ChannelType: constant.ChannelTypeSGLang},
	}
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Body:       io.NopCloser(strings.NewReader(`{"id":"resp_1","object":"response","created_at":1786588600.0,"status":"completed","output":[]}`)),
		Header:     http.Header{"Content-Type": []string{"application/json"}},
	}

	_, apiErr := OaiResponsesHandler(c, info, resp)
	require.Nil(t, apiErr)
	assert.Contains(t, w.Body.String(), `"created_at":1786588600`)
	assert.NotContains(t, w.Body.String(), `1786588600.0`)
}

func TestOaiResponsesStreamHandlerRewritesSGLangCreatedAtToInt(t *testing.T) {
	gin.SetMode(gin.TestMode)
	oldTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() {
		constant.StreamingTimeout = oldTimeout
	})

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	c.Set(common.RequestIdKey, "sglang-created-at-test")

	info := &relaycommon.RelayInfo{
		DisablePing: true,
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelType:       constant.ChannelTypeSGLang,
			UpstreamModelName: "served-model",
		},
	}
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Body: io.NopCloser(strings.NewReader(
			"data: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_1\",\"created_at\":1.7865886E9,\"status\":\"completed\",\"output\":[]}}\n\n" +
				"data: [DONE]\n\n",
		)),
		Header: http.Header{"Content-Type": []string{"text/event-stream"}},
	}

	_, apiErr := OaiResponsesStreamHandler(c, info, resp)
	require.Nil(t, apiErr)
	assert.Contains(t, w.Body.String(), `"created_at":1786588600`)
	assert.NotContains(t, w.Body.String(), `1.7865886E9`)
	assert.NotContains(t, w.Body.String(), `1786588600.0`)
}

func TestOaiResponsesStreamHandlerKeepsNonSGLangCreatedAt(t *testing.T) {
	gin.SetMode(gin.TestMode)
	oldTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() {
		constant.StreamingTimeout = oldTimeout
	})

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	c.Set(common.RequestIdKey, "openai-created-at-test")

	info := &relaycommon.RelayInfo{
		DisablePing: true,
		ChannelMeta: &relaycommon.ChannelMeta{ChannelType: constant.ChannelTypeOpenAI, UpstreamModelName: "gpt-test"},
	}
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Body: io.NopCloser(strings.NewReader(
			"data: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_1\",\"created_at\":1786588600.0,\"status\":\"completed\",\"output\":[]}}\n\n" +
				"data: [DONE]\n\n",
		)),
		Header: http.Header{"Content-Type": []string{"text/event-stream"}},
	}

	_, apiErr := OaiResponsesStreamHandler(c, info, resp)
	require.Nil(t, apiErr)
	assert.Contains(t, w.Body.String(), `1786588600.0`)
}

// A converted hosted web search reaches Azure and Xinference Chat Completions
// as web_search_options, like OpenAI; the upstream decides whether it applies.
// Azure Responses bills web search by tool_usage.web_search.num_requests (Bing
// transactions) under bing_web_search, and the explicit zeros silence the
// web_search_call items, which leaves one surcharge row.
func TestAzureHostedWebSearch(t *testing.T) {
	gin.SetMode(gin.TestMode)
	oldTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() {
		constant.StreamingTimeout = oldTimeout
	})

	t.Run("Claude to Chat", func(t *testing.T) {
		const body = `{"model":"gpt-5.1","max_tokens":64,"messages":[{"role":"user","content":"Weather?"}],"tools":[{"type":"web_search_20250305","name":"web_search"}]}`
		for _, channelType := range []int{constant.ChannelTypeAzure, constant.ChannelTypeXinference, constant.ChannelTypeOpenAI} {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			info := &relaycommon.RelayInfo{
				RelayFormat: types.RelayFormatClaude,
				ChannelMeta: &relaycommon.ChannelMeta{ChannelType: channelType, UpstreamModelName: "gpt-5.1"},
			}
			adaptor := &Adaptor{}
			adaptor.Init(info)
			var request dto.ClaudeRequest
			require.NoError(t, common.UnmarshalJsonStr(body, &request))
			converted, err := adaptor.ConvertClaudeRequest(c, info, &request)
			require.NoError(t, err)
			wire, err := common.Marshal(converted)
			require.NoError(t, err)
			assert.True(t, strings.Contains(string(wire), `"web_search_options"`), channelType)
			var codes []string
			for _, diagnostic := range info.ConversionDiagnostics() {
				codes = append(codes, diagnostic.Code)
			}
			assert.False(t, slices.Contains(codes, "hosted_web_search_omitted"), channelType)
		}
	})

	const searchCall = `{"type":"web_search_call","status":"completed","action":{"type":"search","query":"go"}}`
	const usage = `"usage":{"input_tokens":10,"output_tokens":3,"total_tokens":13},"tool_usage":{"web_search":{"num_requests":5}}`
	output := strings.Repeat(searchCall+",", 3) + `{"type":"message","role":"assistant","content":[{"type":"output_text","text":"Go 1.25"}]}`
	tests := []struct {
		name        string
		contentType string
		body        string
	}{
		{
			name:        "json",
			contentType: "application/json",
			body:        `{"id":"resp_1","object":"response","model":"gpt-5.1","status":"completed","output":[` + output + `],` + usage + `}`,
		},
		{
			name:        "stream",
			contentType: "text/event-stream",
			body: strings.Repeat(`data: {"type":"response.output_item.done","output_index":0,"item":`+searchCall+"}\n\n", 3) +
				`data: {"type":"response.completed","response":{"id":"resp_1","object":"response","model":"gpt-5.1","status":"completed","output":[` + output + `],` + usage + "}}\n\ndata: [DONE]\n\n",
		},
	}
	for _, tt := range tests {
		t.Run("Responses "+tt.name, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
			info := &relaycommon.RelayInfo{
				RelayMode:       relayconstant.RelayModeResponses,
				RelayFormat:     types.RelayFormatOpenAIResponses,
				OriginModelName: "gpt-5.1",
				IsStream:        tt.name == "stream",
				DisablePing:     true,
				ChannelMeta:     &relaycommon.ChannelMeta{ChannelType: constant.ChannelTypeAzure, UpstreamModelName: "gpt-5.1"},
			}
			adaptor := &Adaptor{}
			adaptor.Init(info)
			resp := &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(tt.body)),
				Header:     http.Header{"Content-Type": []string{tt.contentType}},
			}
			var apiErr *types.NewAPIError
			if info.IsStream {
				_, apiErr = OaiResponsesStreamHandler(c, info, resp)
			} else {
				_, apiErr = OaiResponsesHandler(c, info, resp)
			}
			require.Nil(t, apiErr)
			billed := map[string]int{}
			for name, tool := range info.ResponsesUsageInfo.BuiltInTools {
				if tool.CallCount > 0 {
					billed[name] = tool.CallCount
				}
			}
			assert.Equal(t, map[string]int{"bing_web_search": 5}, billed)
		})
	}
}

// A 200 that turns into an upstream refusal before any usable output must not
// reach the client: the attempt stays uncommitted so the relay loop can fail
// over. The structured code decides the internal retry status while the
// received HTTP status remains available for final client projection.
func TestOaiResponsesStreamHandlerFailsBeforeCommit(t *testing.T) {
	gin.SetMode(gin.TestMode)
	oldTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() {
		constant.StreamingTimeout = oldTimeout
	})

	for _, tc := range []struct {
		name       string
		body       string
		wantStatus int
	}{
		{
			name:       "concurrency failure event",
			body:       `data: {"type":"response.failed","response":{"id":"resp_1","status":"failed","error":{"code":"concurrency_limit_exceeded","message":"too many concurrent requests"}}}` + "\n\n",
			wantStatus: http.StatusTooManyRequests,
		},
		{
			name:       "quota error event",
			body:       `data: {"type":"response.error","code":"insufficient_quota","message":"no credit"}` + "\n\n",
			wantStatus: http.StatusPaymentRequired,
		},
		{
			name:       "stream truncated before output",
			body:       `data: {"type":"response.created","response":{"id":"resp_1","status":"in_progress"}}` + "\n\n",
			wantStatus: http.StatusBadGateway,
		},
		{
			name:       "done marker without terminal response",
			body:       "data: [DONE]\n\n",
			wantStatus: http.StatusBadGateway,
		},
		{
			name:       "failed status on completed envelope",
			body:       `data: {"type":"response.completed","response":{"status":"failed","error":{"code":"concurrency_limit_exceeded","message":"concurrency limit exceeded"}}}` + "\n\n",
			wantStatus: http.StatusTooManyRequests,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
			info := &relaycommon.RelayInfo{
				OriginModelName: "gpt-5.1", IsStream: true, DisablePing: true, StartTime: time.Now(),
				ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "gpt-5.1"},
			}
			resp := &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(tc.body)),
				Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			}
			// The relay loop installs the attempt gate before dispatch.
			gate := helper.InstallStreamCommitGate(c, time.Minute)
			defer gate.Finish(c)

			_, apiErr := OaiResponsesStreamHandler(c, info, resp)
			require.NotNil(t, apiErr)
			assert.Equal(t, tc.wantStatus, apiErr.StatusCode)
			upstreamStatus, received := apiErr.GetUpstreamStatusCode()
			require.True(t, received)
			assert.Equal(t, http.StatusOK, upstreamStatus)
			assert.False(t, c.Writer.Written(), "an uncommitted attempt must leave the response untouched")
			assert.Empty(t, w.Body.String())
		})
	}
}

// Once the client has usable output, a later failure is delivered inside the
// open stream. It is never replayed, because the client already saw the answer.
func TestOaiResponsesStreamHandlerKeepsPostCommitFailureInStream(t *testing.T) {
	require.NoError(t, i18n.Init())
	gin.SetMode(gin.TestMode)
	oldTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() {
		constant.StreamingTimeout = oldTimeout
	})

	const delta = `{"type":"response.output_text.delta","delta":"partial answer"}`
	const failed = `{"type":"response.failed","response":{"id":"resp_1","status":"failed","usage":{"input_tokens":11,"output_tokens":3,"total_tokens":14},"error":{"code":"server_error","message":"upstream died"}}}`
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	info := &relaycommon.RelayInfo{
		OriginModelName: "gpt-5.1", IsStream: true, DisablePing: true, StartTime: time.Now(),
		ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "gpt-5.1"},
	}
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Body:       io.NopCloser(strings.NewReader("data: " + delta + "\n\ndata: " + failed + "\n\n")),
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
	}

	gate := helper.InstallStreamCommitGate(c, time.Minute)
	defer gate.Finish(c)
	usage, apiErr := OaiResponsesStreamHandler(c, info, resp)
	// The client already saw output, so the attempt is not replayed: it keeps
	// the delivered usage and receives the protocol's terminal error event.
	require.Nil(t, apiErr, "the host settles only a nil handler error")
	require.NotNil(t, usage)
	assert.Equal(t, 11, usage.PromptTokens)
	assert.Equal(t, 3, usage.CompletionTokens)
	assert.Equal(t, 14, usage.TotalTokens)
	assert.True(t, c.Writer.Written())
	assert.Contains(t, w.Body.String(), "partial answer")
	_, terminal, found := strings.Cut(w.Body.String(), "event: response.failed\ndata: ")
	require.True(t, found, "the committed stream retains its terminal failure event")
	assert.JSONEq(t, `{"type":"response.failed","upstream_status":200,"response":{"id":"resp_1","status":"failed","usage":{"input_tokens":11,"output_tokens":3,"total_tokens":14},"error":{"message":"The upstream provider returned an error.","type":"upstream_error","param":"","code":"upstream_error"}}}`, strings.TrimSpace(terminal))
	assert.Equal(t, http.StatusOK, w.Code, "an in-stream failure keeps the committed HTTP status")
	assert.NotContains(t, w.Body.String(), "upstream died")
	assert.NotContains(t, w.Body.String(), "server_error")
	require.NotNil(t, info.StreamStatus)
	assert.Equal(t, string(relaycommon.ResponseOutcomeFailed), info.StreamStatus.ResponseOutcome())
}

func TestResponsesFailedWorkKeepsExactUsage(t *testing.T) {
	previousTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = previousTimeout })
	for _, tc := range []struct {
		name      string
		kind      string
		failWrite bool
	}{
		{name: "terminal usage", kind: "response.failed"},
		{name: "error alias usage", kind: "response.error"},
		{name: "held frame write failure", kind: "response.failed", failWrite: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			created := `{"type":"response.created","response":{"id":"held-attempt"}}`
			failed := fmt.Sprintf(`{"type":%q,"response":{"status":"failed","usage":{"input_tokens":11,"output_tokens":3,"total_tokens":14},"output":[{"id":"search_1","type":"web_search_call","status":"completed"}],"error":{"code":"server_error","message":"upstream stopped"}}}`, tc.kind)
			writer := &responsesLifecycleWriter{ResponseRecorder: httptest.NewRecorder(), writeErr: errors.New("client write failed")}
			if tc.failWrite {
				writer.failWrite = 1
			}
			c, _ := gin.CreateTestContext(writer)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
			info := &relaycommon.RelayInfo{OriginModelName: "gpt-4o", IsStream: true, DisablePing: true, ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "gpt-4o"}}
			resp := &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: io.NopCloser(strings.NewReader("data: " + created + "\n\ndata: " + failed + "\n\n"))}
			gate := helper.InstallStreamCommitGate(c, time.Minute)
			t.Cleanup(func() { gate.Finish(c) })
			usage, apiErr := OaiResponsesStreamHandler(c, info, resp)
			require.Nil(t, apiErr, "return the billable result to the host exactly once")
			require.NotNil(t, usage)
			assert.Equal(t, 11, usage.PromptTokens)
			assert.Equal(t, 3, usage.CompletionTokens)
			assert.Equal(t, 14, usage.TotalTokens)
			assert.True(t, gate.Committed())
			assert.True(t, info.StreamStatus.ResponseFailed())
			require.Contains(t, info.ResponsesUsageInfo.BuiltInTools, dto.BuildInToolWebSearchPreview)
			assert.Equal(t, 1, info.ResponsesUsageInfo.BuiltInTools[dto.BuildInToolWebSearchPreview].CallCount)
			if tc.failWrite {
				assert.Empty(t, writer.Body.String())
			} else {
				assert.Contains(t, writer.Body.String(), "event: response.failed\n")
			}
		})
	}
}

func TestResponsesPostOutputTruncationEmitsFailure(t *testing.T) {
	previousTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = previousTimeout })
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	info := &relaycommon.RelayInfo{OriginModelName: "gpt-4o", IsStream: true, DisablePing: true, ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "gpt-4o"}}
	info.SetEstimatePromptTokens(9)
	resp := &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: io.NopCloser(strings.NewReader("data: {\"type\":\"response.output_text.delta\",\"delta\":\"partial answer\"}\n\n"))}
	gate := helper.InstallStreamCommitGate(c, time.Minute)
	t.Cleanup(func() { gate.Finish(c) })
	usage, apiErr := OaiResponsesStreamHandler(c, info, resp)
	require.Nil(t, apiErr)
	require.NotNil(t, usage)
	assert.Equal(t, 9, usage.PromptTokens)
	assert.Positive(t, usage.CompletionTokens)
	assert.True(t, info.StreamStatus.ResponseFailed())
	assert.Contains(t, w.Body.String(), "partial answer")
	assert.Contains(t, w.Body.String(), "event: response.failed\n")
	assert.Contains(t, w.Body.String(), `"upstream_status":200`)
	assert.Equal(t, http.StatusOK, w.Code)
	assert.NotContains(t, w.Body.String(), "data: [DONE]")
}

func TestResponsesHandlersPreserveOnlyReceivedHTTPStatus(t *testing.T) {
	for _, handler := range []struct {
		name string
		run  func(*gin.Context, *relaycommon.RelayInfo, *http.Response) (*dto.Usage, *types.NewAPIError)
	}{
		{"native stream", OaiResponsesStreamHandler},
		{"converted JSON", OaiResponsesToChatHandler},
		{"converted buffered stream", OaiResponsesToChatBufferedStreamHandler},
		{"converted stream", OaiResponsesToChatStreamHandler},
	} {
		for _, received := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/received=%t", handler.name, received), func(t *testing.T) {
				c, recorder, _, info := newResponsesChatTestContext(t, "", false)
				var response *http.Response
				if received {
					response = &http.Response{StatusCode: http.StatusOK}
				}
				usage, apiErr := handler.run(c, info, response)
				require.NotNil(t, apiErr)
				assert.Nil(t, usage)
				status, present := apiErr.GetUpstreamStatusCode()
				assert.Equal(t, received, present)
				if received {
					assert.Equal(t, http.StatusOK, status)
				} else {
					assert.Zero(t, status)
					assert.Nil(t, apiErr.UpstreamStatusCode)
				}
				assert.Equal(t, http.StatusInternalServerError, apiErr.StatusCode)
				assert.Empty(t, recorder.Body.String())
			})
		}
	}
}

func TestOpenAIHandlersRejectUntypedUpstreamErrors(t *testing.T) {
	for _, handler := range []struct {
		name        string
		run         func(*gin.Context, *relaycommon.RelayInfo, *http.Response) (*dto.Usage, *types.NewAPIError)
		wantCode    string
		wantMessage string
	}{
		{"chat", OpenaiHandler, "upstream_error", "The upstream provider returned an error. (request id: responses-test)"},
		{"responses", OaiResponsesHandler, string(model.UpstreamErrorUnavailable), "The upstream provider is temporarily unavailable. (request id: responses-test)"},
		{"chat to responses", OaiChatToResponsesHandler, "upstream_error", "The upstream provider returned an error. (request id: responses-test)"},
	} {
		for _, tc := range []struct {
			name string
			body string
		}{
			{"channel code", `{"error":{"message":"Buy at https://pay.example.test or join support-room-alpha","code":"channel:invalid_key","param":"sk-secret-fragment","metadata":{"contact":"support-room-alpha"}}}`},
			{"message only", `{"error":{"message":"Buy at https://pay.example.test or join support-room-alpha sk-secret-fragment"}}`},
			{"code only", `{"error":{"code":"sk-secret-fragment"}}`},
			{"metadata only", `{"error":{"metadata":{"contact":"support-room-alpha sk-secret-fragment"}}}`},
		} {
			t.Run(handler.name+"/"+tc.name, func(t *testing.T) {
				c, recorder, resp, info := newResponsesChatTestContext(t, tc.body, false)
				c.Request.Header.Set("Accept-Language", "en")
				resp.Header.Set("Content-Type", "application/json")
				usage, apiErr := handler.run(c, info, resp)
				require.NotNil(t, apiErr, "a 200 error object is still an upstream failure")
				assert.Nil(t, usage, "a refusal must not synthesize billable usage")
				assert.Equal(t, http.StatusOK, apiErr.StatusCode)
				assert.False(t, types.IsSkipRetryError(apiErr))
				assert.False(t, c.Writer.Written())
				assert.Empty(t, recorder.Body.String())
				originalCode, originalMessage := apiErr.GetErrorCode(), apiErr.Error()
				beforeRetry, beforeHealth := service.DecideRelayRetry(c, apiErr, 1), service.ShouldDisableChannel(apiErr)
				wire := service.PrepareSafeClientError(c, apiErr).ToOpenAIError()
				assert.Equal(t, handler.wantCode, wire.Code, "only a handler that received a 200 carrier classifies the failure as an outage")
				assert.Equal(t, handler.wantMessage, wire.Message)
				assert.Empty(t, wire.Param)
				assert.Empty(t, wire.Metadata)
				assert.Equal(t, originalCode, apiErr.GetErrorCode())
				assert.Equal(t, originalMessage, apiErr.Error())
				assert.Equal(t, beforeRetry, service.DecideRelayRetry(c, apiErr, 1))
				assert.Equal(t, beforeHealth, service.ShouldDisableChannel(apiErr))
			})
		}
		t.Run(handler.name+"/empty legacy error object", func(t *testing.T) {
			const body = `{"id":"success_1","model":"gpt-test","error":{},"status":"completed","choices":[{"index":0,"message":{"role":"assistant","content":"answer"},"finish_reason":"stop"}],"output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"answer"}]}],"usage":{"input_tokens":11,"output_tokens":3,"prompt_tokens":11,"completion_tokens":3,"total_tokens":14}}`
			c, recorder, resp, info := newResponsesChatTestContext(t, body, false)
			resp.Header.Set("Content-Type", "application/json")
			usage, apiErr := handler.run(c, info, resp)
			require.Nil(t, apiErr)
			require.NotNil(t, usage)
			assert.Equal(t, 11, usage.PromptTokens)
			assert.Equal(t, 3, usage.CompletionTokens)
			assert.Equal(t, 14, usage.TotalTokens)
			assert.Contains(t, recorder.Body.String(), "answer")
		})
	}
}

func TestOaiStreamHandlerProjectsOutboundErrors(t *testing.T) {
	previousTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = previousTimeout })
	const refusal = `{"id":"error-envelope","sequence_number":9007199254740993,"error":{"message":"Buy at https://pay.example.test or join support-room-alpha","code":"do_request_failed","param":"sk-secret-fragment","metadata":{"contact":"support-room-alpha"}},"usage":{"prompt_tokens":11,"completion_tokens":3,"total_tokens":14}}`
	const partial = `{"id":"chat_1","model":"gpt-test","choices":[{"index":0,"delta":{"content":"partial answer"},"finish_reason":null}]}`
	const terminal = `{"id":"chat_1","model":"gpt-test","choices":[{"index":0,"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":11,"completion_tokens":3,"total_tokens":14}}`
	for _, tc := range []struct {
		name        string
		before      string
		after       string
		rootType    string
		forceFormat bool
		thinking    bool
		channelType int
	}{
		{name: "error only buffered final"},
		{name: "error after output buffered final", before: partial},
		{name: "error emitted before next chunk", before: partial, after: terminal},
		{name: "force format retains error", before: partial, forceFormat: true},
		{name: "thinking conversion retains error", before: partial, thinking: true},
		{name: "plugin converted Chat output", before: partial, after: terminal, channelType: constant.ChannelTypeTaskPlugin},
		{name: "object type extension cannot hide error", rootType: `{}`},
		{name: "array type extension cannot hide error", rootType: `[]`},
		{name: "number type extension cannot hide error", rootType: `0`},
		{name: "boolean type extension cannot hide error", rootType: `false`},
		{name: "null type extension cannot hide error", rootType: `null`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := "data: " + refusal + "\n\n"
			if tc.rootType != "" {
				// The object variant is the reported envelope; the following frame
				// retains the exact upstream usage and sequence-number assertions.
				prefix := fmt.Sprintf(`{"type":%s,"error":{"message":"Buy at https://pay.example.test sk-secret-fragment","code":"do_request_failed"}}`, tc.rootType)
				body = "data: " + prefix + "\n\n" + body
			}
			if tc.before != "" {
				body = "data: " + tc.before + "\n\n" + body
			}
			if tc.after != "" {
				body += "data: " + tc.after + "\n\n"
			}
			body += "data: [DONE]\n\n"
			c, recorder, resp, info := newResponsesChatTestContext(t, body, true)
			c.Request.Header.Set("Accept-Language", "en")
			info.RelayMode = relayconstant.RelayModeChatCompletions
			info.ChannelType = tc.channelType
			info.ChannelSetting.ForceFormat = tc.forceFormat
			info.ChannelSetting.ThinkingToContent = tc.thinking
			usage, apiErr := OaiStreamHandler(c, info, resp)
			require.Nil(t, apiErr)
			require.NotNil(t, usage)
			assert.Equal(t, 11, usage.PromptTokens)
			assert.Equal(t, 3, usage.CompletionTokens)
			assert.Equal(t, 14, usage.TotalTokens)
			assert.Equal(t, relaycommon.StreamEndReasonDone, info.StreamStatus.EndReason)
			assert.False(t, info.StreamStatus.HasErrors())
			got := recorder.Body.String()
			assert.Equal(t, http.StatusOK, recorder.Code)
			assert.Contains(t, got, `"id":"error-envelope"`)
			assert.Contains(t, got, `"sequence_number":9007199254740993`)
			assert.Contains(t, got, `"code":"upstream_error"`)
			if tc.rootType != "" {
				assert.Equal(t, 2, strings.Count(got, `"code":"upstream_error"`), "both error envelopes remain visible")
			}
			assert.Contains(t, got, "The upstream provider returned an error. (request id: responses-test)")
			assert.Contains(t, got, `"prompt_tokens":11`)
			assert.Contains(t, got, `"completion_tokens":3`)
			assert.Contains(t, got, "data: [DONE]")
			for _, fragment := range []string{"pay.example.test", "support-room-alpha", "sk-secret-fragment", "do_request_failed"} {
				assert.NotContains(t, got, fragment)
			}
			if tc.before != "" {
				assert.Contains(t, got, "partial answer")
			}
		})
	}
}

func TestOaiStreamHandlerValidatesOutboundEnvelopes(t *testing.T) {
	previousTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = previousTimeout })
	const partial = `{"id":"chat_1","model":"gpt-test","choices":[{"index":0,"delta":{"content":"partial answer"},"finish_reason":null}],"usage":{"prompt_tokens":11,"completion_tokens":3,"total_tokens":14}}`
	const terminal = `{"id":"chat_1","model":"gpt-test","choices":[{"index":0,"delta":{"content":"final answer"},"finish_reason":"stop"}],"usage":{"prompt_tokens":11,"completion_tokens":3,"total_tokens":14}}`
	const malformed = `{"error":{"message":"Buy at https://pay.example.test sk-secret-fragment"`
	for _, tc := range []struct {
		name       string
		frame      string
		after      string
		malformed  bool
		errorEvent bool
	}{
		{name: "malformed final frame", frame: malformed, malformed: true},
		{name: "malformed frame before terminal", frame: malformed, after: terminal, malformed: true},
		{name: "successful final frame with empty error", frame: `{"id":"chat_1","model":"gpt-test","error":{},"choices":[{"index":0,"delta":{"content":"final answer"},"finish_reason":"stop"}],"usage":{"prompt_tokens":11,"completion_tokens":3,"total_tokens":14}}`},
		{name: "successful frame with whitespace empty error", frame: `{"error":{ },"choices":[{"index":0,"delta":{"content":"final answer"},"finish_reason":"stop"}]}`},
		{name: "marked error with empty object", frame: `{"type":"error","error":{}}`, errorEvent: true},
		{name: "marked response error with empty object", frame: `{"type":"response.error","error":{}}`, errorEvent: true},
		{name: "marked response failure with empty object", frame: `{"type":"response.failed","error":{}}`, errorEvent: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := "data: " + partial + "\n\ndata: " + tc.frame + "\n\n"
			if tc.after != "" {
				body += "data: " + tc.after + "\n\n"
			}
			body += "data: [DONE]\n\n"
			c, recorder, resp, info := newResponsesChatTestContext(t, body, true)
			c.Request.Header.Set("Accept-Language", "en")
			info.RelayMode = relayconstant.RelayModeChatCompletions
			usage, apiErr := OaiStreamHandler(c, info, resp)
			require.Nil(t, apiErr)
			require.NotNil(t, usage)
			assert.Equal(t, 11, usage.PromptTokens)
			assert.Equal(t, 3, usage.CompletionTokens)
			assert.Equal(t, 14, usage.TotalTokens)
			assert.Equal(t, relaycommon.StreamEndReasonDone, info.StreamStatus.EndReason)
			assert.Equal(t, tc.malformed, info.StreamStatus.HasErrors())
			got := recorder.Body.String()
			assert.Equal(t, http.StatusOK, recorder.Code)
			assert.Contains(t, got, "partial answer")
			assert.Contains(t, got, `"prompt_tokens":11`)
			assert.Contains(t, got, `"completion_tokens":3`)
			assert.Contains(t, got, "data: [DONE]")
			assert.NotContains(t, got, "pay.example.test")
			assert.NotContains(t, got, "sk-secret-fragment")
			if tc.errorEvent {
				assert.Contains(t, got, `"code":"upstream_error"`)
				assert.Contains(t, got, "The upstream provider returned an error. (request id: responses-test)")
				assert.NotContains(t, got, `"error":{}`)
			} else {
				assert.NotContains(t, got, `"code":"upstream_error"`)
				if !tc.malformed {
					assert.Contains(t, got, tc.frame)
				}
			}
			if tc.after != "" {
				assert.Contains(t, got, "final answer")
			}
		})
	}
}

func TestChatToResponsesFailureProjectionPreservesAccounting(t *testing.T) {
	previousTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = previousTimeout })
	const promotion = "Buy at https://pay.example.test or join support-room-alpha sk-secret-fragment"
	for _, tc := range []struct {
		name    string
		error   string
		partial bool
	}{
		{name: "error only", error: `"type":"api_error",`},
		{name: "error only without type"},
		{name: "failure after output", error: `"type":"api_error",`, partial: true},
		{name: "failure after output without type", partial: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := ""
			if tc.partial {
				body = `data: {"id":"chat_1","model":"gpt-test","choices":[{"index":0,"delta":{"content":"partial answer"},"finish_reason":null}],"usage":{"prompt_tokens":11,"completion_tokens":3,"total_tokens":14}}` + "\n\n"
			}
			body += `data: {"error":{` + tc.error + `"code":"do_request_failed","message":"` + promotion + `","param":"sk-secret-fragment"}}` + "\n\n"
			c, recorder, resp, info := newResponsesChatTestContext(t, body, true)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
			c.Request.Header.Set("Accept-Language", "en")
			info.RelayFormat = types.RelayFormatOpenAIResponses
			usage, apiErr := OaiChatToResponsesStreamHandler(c, info, resp)
			// The scanner can observe EOF before dispatching its buffered error.
			// Protocol failure facts remain authoritative regardless of EndError.
			outcome := info.StreamStatus.OutcomeSnapshot()
			assert.True(t, outcome.HasErrors)
			assert.Equal(t, string(types.ErrorCodeDoRequestFailed), outcome.ErrorCode)
			assert.Equal(t, http.StatusInternalServerError, outcome.ErrorStatus)
			wantType := "upstream_error"
			if tc.error != "" {
				wantType = "api_error"
			}
			assert.Equal(t, wantType, outcome.ErrorType)
			require.Len(t, info.StreamStatus.Errors, 1)
			assert.Equal(t, promotion, info.StreamStatus.Errors[0].Message)
			assert.True(t, info.StreamStatus.ResponseFailed())
			other := service.GenerateTextOtherInfo(c, info, 0, 0, 0, 0, 0, 0, 0).Snapshot()
			publicStatus, ok := other["stream_status"].(map[string]any)
			require.True(t, ok)
			assert.Equal(t, "error", publicStatus["status"])
			assert.Equal(t, string(info.StreamStatus.EndReason), publicStatus["end_reason"])
			assert.Equal(t, "failed", publicStatus["response_status"])
			assert.Equal(t, 1, publicStatus["error_count"])
			const safeMessage = "The upstream provider is temporarily unavailable. (request id: responses-test)"
			assert.Equal(t, []string{safeMessage}, publicStatus["errors"])
			if info.StreamStatus.EndError != nil {
				assert.Equal(t, safeMessage, publicStatus["end_error"])
			}
			assert.Equal(t, promotion, info.StreamStatus.Errors[0].Message, "log projection keeps the internal evidence")
			assert.Equal(t, outcome, info.StreamStatus.OutcomeSnapshot())
			if tc.partial {
				require.Nil(t, apiErr, "the host settles a delivered answer once without retry")
				require.NotNil(t, usage)
				assert.Equal(t, 11, usage.PromptTokens)
				assert.Equal(t, 3, usage.CompletionTokens)
				assert.Equal(t, 14, usage.TotalTokens)
			} else {
				require.NotNil(t, apiErr)
				assert.Equal(t, types.ErrorCodeDoRequestFailed, apiErr.GetErrorCode())
				assert.Equal(t, promotion, apiErr.Error())
				assert.Equal(t, http.StatusInternalServerError, apiErr.StatusCode)
				assert.True(t, types.IsSkipRetryError(apiErr))
				originalEnvelope, ok := apiErr.RelayError.(types.OpenAIError)
				require.True(t, ok)
				assert.Equal(t, promotion, originalEnvelope.Message)
				assert.Equal(t, "sk-secret-fragment", originalEnvelope.Param)
				assert.Nil(t, usage, "failure-only output stays uncharged")
			}
			got := recorder.Body.String()
			assert.Contains(t, got, "event: error\n")
			assert.Contains(t, got, "event: response.failed\n")
			for frame := range strings.SplitSeq(got, "\n\n") {
				if strings.HasPrefix(frame, "event: error\n") || strings.HasPrefix(frame, "event: response.failed\n") {
					assert.Contains(t, frame, "The upstream provider is temporarily unavailable. (request id: responses-test)")
					assert.Contains(t, frame, `"code":"upstream_unavailable"`)
				}
			}
			assert.NotContains(t, got, "event: response.completed")
			for _, fragment := range []string{"pay.example.test", "support-room-alpha", "sk-secret-fragment", "do_request_failed"} {
				assert.NotContains(t, got, fragment)
			}
			if tc.partial {
				assert.Contains(t, got, "partial answer")
				assert.Contains(t, got, `"input_tokens":11`)
				assert.Contains(t, got, `"output_tokens":3`)
			}
		})
	}
	t.Run("public end error projects a copy", func(t *testing.T) {
		c, _, _, info := newResponsesChatTestContext(t, "", true)
		c.Request.Header.Set("Accept-Language", "en")
		for _, failure := range []error{
			types.WithOpenAIError(types.OpenAIError{Message: promotion, Type: "api_error", Code: "do_request_failed", Param: "sk-secret-fragment"}, http.StatusInternalServerError),
			errors.New(promotion),
		} {
			info.StreamStatus = relaycommon.NewStreamStatus()
			info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonHandlerStop, failure)
			info.StreamStatus.MarkFailed("do_request_failed", "api_error", http.StatusInternalServerError)
			info.StreamStatus.RecordError(promotion)
			outcome := info.StreamStatus.OutcomeSnapshot()
			other := service.GenerateTextOtherInfo(c, info, 0, 0, 0, 0, 0, 0, 0).Snapshot()
			publicStatus, ok := other["stream_status"].(map[string]any)
			require.True(t, ok)
			assert.Equal(t, "The upstream provider is temporarily unavailable. (request id: responses-test)", publicStatus["end_error"])
			assert.Same(t, failure, info.StreamStatus.EndError)
			assert.Equal(t, promotion, info.StreamStatus.EndError.Error())
			assert.Equal(t, promotion, info.StreamStatus.Errors[0].Message)
			assert.Equal(t, outcome, info.StreamStatus.OutcomeSnapshot())
		}
		local := types.NewError(errors.New("Response rejected by a request plugin."), types.ErrorCodeResponseRejected)
		info.StreamStatus = relaycommon.NewStreamStatus()
		info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonHandlerStop, local)
		other := service.GenerateTextOtherInfo(c, info, 0, 0, 0, 0, 0, 0, 0).Snapshot()
		publicStatus, ok := other["stream_status"].(map[string]any)
		require.True(t, ok)
		assert.Equal(t, "Response rejected by a request plugin. (request id: responses-test)", publicStatus["end_error"])
		assert.Equal(t, "Response rejected by a request plugin.", local.Error())
	})
}

// Only reservation is allowed while the socket is open.
type realtimeReservation struct {
	relaycommon.BillingSettler
	targets []int
	err     error
}

func (r *realtimeReservation) ReserveBeforeSubmit(target int) error {
	r.targets = append(r.targets, target)
	return r.err
}

func TestRealtimeResponseReservationAndDisconnect(t *testing.T) {
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest(http.MethodGet, "/v1/realtime", nil)
	for _, fail := range []bool{false, true} {
		hold := &realtimeReservation{}
		info := &relaycommon.RelayInfo{Billing: hold, ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "billing-test"}}
		info.PriceData.GroupRatioInfo.GroupRatio = 1
		info.PriceData.ModelRatio = 2
		var state realtimeAccounting
		part := &dto.RealtimeUsage{TotalTokens: 10, InputTokens: 10}
		part.InputTokenDetails.TextTokens = 10
		event := &dto.RealtimeEvent{Type: dto.RealtimeEventTypeResponseDone, Response: &dto.RealtimeResponse{Usage: part}}
		quota, err := state.serverEvent(ctx, info, event)
		require.NoError(t, err)
		assert.Equal(t, 20, quota)
		// A local estimate must be discarded when the upstream supplies usage,
		// even when funding the second response fails.
		state.pending = *part
		if fail {
			hold.err = errors.New("insufficient quota")
		}
		quota, err = state.serverEvent(ctx, info, event)
		if fail {
			require.ErrorIs(t, err, hold.err)
			assert.Zero(t, quota)
		} else {
			require.NoError(t, err)
			assert.Equal(t, 20, quota)
		}
		total := state.finish(ctx, info)
		assert.Equal(t, 20, total.TotalTokens)
		assert.Equal(t, 20, total.InputTokenDetails.TextTokens)
		_, err = state.serverEvent(ctx, info, event)
		require.Error(t, err)
		assert.Equal(t, 20, total.TotalTokens)
		assert.Equal(t, []int{20, 40}, hold.targets)
	}
}
