package helper

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/logger"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
)

// streamKeepAliveWriter 在业务写入前保活，写入开始时等待心跳退出。
type streamKeepAliveWriter struct {
	gin.ResponseWriter
	mutex       sync.Mutex
	cancel      context.CancelFunc
	done        chan struct{}
	pingContext *gin.Context
}

func (writer *streamKeepAliveWriter) stop() {
	writer.cancel()
	<-writer.done
}

func (writer *streamKeepAliveWriter) Unwrap() http.ResponseWriter {
	return writer.ResponseWriter
}

func (writer *streamKeepAliveWriter) Write(data []byte) (int, error) {
	writer.stop()
	return writer.ResponseWriter.Write(data)
}

func (writer *streamKeepAliveWriter) WriteString(data string) (int, error) {
	writer.stop()
	return writer.ResponseWriter.WriteString(data)
}

func (writer *streamKeepAliveWriter) WriteHeader(status int) {
	writer.stop()
	writer.ResponseWriter.WriteHeader(status)
}

func (writer *streamKeepAliveWriter) WriteHeaderNow() {
	writer.stop()
	writer.ResponseWriter.WriteHeaderNow()
}

func (writer *streamKeepAliveWriter) Flush() {
	writer.stop()
	writer.ResponseWriter.Flush()
}

func (writer *streamKeepAliveWriter) Status() int {
	writer.mutex.Lock()
	defer writer.mutex.Unlock()
	return writer.ResponseWriter.Status()
}

func (writer *streamKeepAliveWriter) Size() int {
	writer.mutex.Lock()
	defer writer.mutex.Unlock()
	return writer.ResponseWriter.Size()
}

func (writer *streamKeepAliveWriter) Written() bool {
	writer.mutex.Lock()
	defer writer.mutex.Unlock()
	return writer.ResponseWriter.Written()
}

func (writer *streamKeepAliveWriter) ping() error {
	writer.mutex.Lock()
	defer writer.mutex.Unlock()
	return PingData(writer.pingContext)
}

// StartStreamKeepAlive 按 interval 发送心跳，覆盖请求准备和重试；业务写入开始后交给流处理器。
// 内层请求复用外层的保活，内层清理不会提前结束它。
func StartStreamKeepAlive(c *gin.Context, interval time.Duration) func() {
	if previous := keepAliveWriter(c); previous != nil {
		select {
		case <-previous.done:
			if c.Writer == gin.ResponseWriter(previous) {
				c.Writer = previous.ResponseWriter
			}
		default:
			return func() {}
		}
	}
	if requestContextDone(c) {
		return func() {}
	}
	if interval <= 0 {
		interval = DefaultPingInterval
	}
	SetEventStreamHeaders(c)
	ctx, cancel := context.WithTimeout(c.Request.Context(), 120*time.Minute)
	pingContext := c.Copy()
	// 心跳使用原 writer，业务写入才会触发交接。
	pingContext.Writer = c.Writer
	writer := &streamKeepAliveWriter{ResponseWriter: c.Writer, cancel: cancel, done: make(chan struct{}), pingContext: pingContext}
	c.Writer = writer
	go writer.keepAlive(ctx, interval)
	return func() {
		writer.stop()
		// This keepalive can wrap an attempt's commit gate. Restore its input
		// before that gate finishes, or a retry would write through a closed
		// gate left in the chain and silently discard the successful response.
		// A nested caller that reused a live keepalive never owns this cleanup.
		if c.Writer == gin.ResponseWriter(writer) {
			c.Writer = writer.ResponseWriter
		}
	}
}

// keepAliveWriter 返回 c.Writer 链上的请求保活，包括被其他 writer（如请求插件的回复检查）包裹的情况。
func keepAliveWriter(c *gin.Context) *streamKeepAliveWriter {
	var writer http.ResponseWriter = c.Writer
	for writer != nil {
		if keepAlive, ok := writer.(*streamKeepAliveWriter); ok {
			return keepAlive
		}
		unwrapper, ok := writer.(interface{ Unwrap() http.ResponseWriter })
		if !ok {
			return nil
		}
		writer = unwrapper.Unwrap()
	}
	return nil
}

func (writer *streamKeepAliveWriter) keepAlive(ctx context.Context, interval time.Duration) {
	defer close(writer.done)
	defer writer.cancel()
	defer func() {
		if recovered := recover(); recovered != nil {
			logger.LogDebug(writer.pingContext, "SSE ping goroutine panic recovered: %v", recovered)
		}
	}()
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if ctx.Err() != nil || writer.ping() != nil {
				return
			}
		}
	}
}

func FlushWriter(c *gin.Context) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("flush panic recovered: %v", r)
		}
	}()

	if c == nil || c.Writer == nil {
		return nil
	}

	if requestContextDone(c) {
		return fmt.Errorf("request context done: %w", c.Request.Context().Err())
	}

	return flushStreamWriter(c.Writer)
}

func requestContextDone(c *gin.Context) bool {
	return c != nil && c.Request != nil && c.Request.Context().Err() != nil
}

func SetEventStreamHeaders(c *gin.Context) {
	// 检查是否已经设置过头部
	if _, exists := c.Get("event_stream_headers_set"); exists {
		return
	}

	// 设置标志，表示头部已经设置过
	c.Set("event_stream_headers_set", true)

	c.Writer.Header().Set("Content-Type", "text/event-stream")
	c.Writer.Header().Set("Cache-Control", "no-cache")
	c.Writer.Header().Set("Connection", "keep-alive")
	c.Writer.Header().Set("Transfer-Encoding", "chunked")
	c.Writer.Header().Set("X-Accel-Buffering", "no")
	c.Writer = &streamResponseWriter{ResponseWriter: c.Writer}
}

func ClaudeData(c *gin.Context, resp dto.ClaudeResponse) error {
	if requestContextDone(c) {
		return nil
	}

	jsonData, err := common.Marshal(resp)
	if err != nil {
		common.SysError(common.LogText("error marshalling stream response: %s", err.Error()))
		return err
	}
	return writeStreamFrame(c, resp.Type, string(jsonData))
}

// ClaudeChunkData writes a native Claude SSE frame. It reports whether the
// frame reached the client, so callers can distinguish a forwarded business
// frame from a filtered or failed one.
func ClaudeChunkData(c *gin.Context, resp dto.ClaudeResponse, data string) bool {
	if requestContextDone(c) {
		return false
	}

	// writeStreamFrame already ends the data line with a single newline; an
	// extra terminator here would make every Claude SSE frame end in three
	// newlines instead of the required blank-line pair.
	return writeStreamFrame(c, resp.Type, strings.TrimRight(data, "\n")) == nil
}

func ResponseChunkData(c *gin.Context, resp dto.ResponsesStreamResponse, data string) error {
	if requestContextDone(c) {
		return fmt.Errorf("request context done: %w", c.Request.Context().Err())
	}

	return writeStreamFrame(c, resp.Type, data)
}

func StringData(c *gin.Context, str string) error {
	if c == nil || c.Writer == nil {
		return errors.New("context or writer is nil")
	}

	if requestContextDone(c) {
		return fmt.Errorf("request context done: %w", c.Request.Context().Err())
	}

	return writeStreamFrame(c, "", str)
}

// writeStreamFrame sends a whole SSE frame through the existing writer chain.
// Header setup happens once, before any timer or keepalive can flush a frame;
// CustomEvent.Render rewrites the shared Header map on every individual write.
func writeStreamFrame(c *gin.Context, event, data string) error {
	SetEventStreamHeaders(c)
	frame := "data: " + strings.ReplaceAll(data, "\r", "\\r") + "\n\n"
	if event != "" {
		event = strings.NewReplacer("\r", "\\r", "\n", "\\n").Replace(event)
		frame = "event: " + event + "\n" + frame
	}
	if n, err := c.Writer.Write([]byte(frame)); err != nil {
		return err
	} else if n != len(frame) {
		return fmt.Errorf("short stream frame write: %d of %d bytes", n, len(frame))
	}
	if err := FlushWriter(c); err != nil {
		return err
	}
	if gate := StreamCommitGateFrom(c); gate == nil || gate.Committed() {
		service.RecordGatewayErrorResponse(c, []byte(data), c.Writer.Status())
	}
	return nil
}

func PingData(c *gin.Context) error {
	if c == nil || c.Writer == nil {
		return errors.New("context or writer is nil")
	}

	if requestContextDone(c) {
		return fmt.Errorf("request context done: %w", c.Request.Context().Err())
	}

	if _, err := c.Writer.Write([]byte(": PING\n\n")); err != nil {
		return fmt.Errorf("write ping data failed: %w", err)
	}
	return FlushWriter(c)
}

func ObjectData(c *gin.Context, object any) error {
	if object == nil {
		return errors.New("object is nil")
	}
	jsonData, err := common.Marshal(object)
	if err != nil {
		return fmt.Errorf("error marshalling object: %w", err)
	}
	return StringData(c, string(jsonData))
}

func Done(c *gin.Context) {
	_ = StringData(c, "[DONE]")
}

func StreamErrorData(c *gin.Context, format types.RelayFormat, apiError *types.NewAPIError) {
	status, _ := common.GetContextKeyType[*relaycommon.StreamStatus](c, constant.ContextKeyResponseStreamStatus)
	if status == nil {
		status = relaycommon.NewStreamStatus()
		common.SetContextKey(c, constant.ContextKeyResponseStreamStatus, status)
	}
	status.MarkFailed(string(apiError.GetErrorCode()), string(apiError.GetErrorType()), apiError.StatusCode)
	clientError := service.PrepareSafeClientError(c, apiError)
	upstreamURLs := common.UpstreamAddresses(c)
	if format == types.RelayFormatClaude {
		payload := gin.H{"type": "error", "error": clientError.ToClaudeError(upstreamURLs...)}
		service.AddOutboundUpstreamStatus(payload, apiError)
		if body, err := common.Marshal(payload); err == nil {
			_ = ResponseChunkData(c, dto.ResponsesStreamResponse{Type: "error"}, string(body))
		}
		return
	}
	if format == types.RelayFormatOpenAIResponses {
		payload := gin.H{"type": "response.failed", "response": gin.H{
			"status": "failed", "error": clientError.ToOpenAIError(upstreamURLs...),
		}}
		service.AddOutboundUpstreamStatus(payload, apiError)
		body, err := common.Marshal(payload)
		if err == nil {
			_ = ResponseChunkData(c, dto.ResponsesStreamResponse{Type: "response.failed"}, string(body))
		}
		return
	}
	payload := gin.H{"error": clientError.ToOpenAIError(upstreamURLs...)}
	service.AddOutboundUpstreamStatus(payload, apiError)
	if err := ObjectData(c, payload); err == nil {
		Done(c)
	}
}

func WssString(c *gin.Context, ws *websocket.Conn, str string) error {
	if ws == nil {
		logger.LogError(c, common.LogText("websocket connection is nil"))
		return errors.New("websocket connection is nil")
	}
	//common.LogInfo(c, fmt.Sprintf("sending message: %s", str))
	return ws.WriteMessage(1, []byte(str))
}

func WssObject(c *gin.Context, ws *websocket.Conn, object any) error {
	jsonData, err := common.Marshal(object)
	if err != nil {
		return fmt.Errorf("error marshalling object: %w", err)
	}
	if ws == nil {
		logger.LogError(c, common.LogText("websocket connection is nil"))
		return errors.New("websocket connection is nil")
	}
	//common.LogInfo(c, fmt.Sprintf("sending message: %s", jsonData))
	return ws.WriteMessage(1, jsonData)
}

func WssError(c *gin.Context, ws *websocket.Conn, openaiError types.OpenAIError, apiErrors ...*types.NewAPIError) {
	if ws == nil {
		return
	}
	errorObj := map[string]any{
		"type":     "error",
		"event_id": GetLocalRealtimeID(c),
		"error":    &openaiError,
	}
	if len(apiErrors) > 0 {
		service.AddOutboundUpstreamStatus(errorObj, apiErrors[0])
	}
	body, err := common.Marshal(errorObj)
	if err == nil && ws.WriteMessage(websocket.TextMessage, body) == nil {
		service.RecordGatewayErrorResponse(c, body, 0)
	}
}

func GetResponseID(c *gin.Context) string {
	logID := c.GetString(common.RequestIdKey)
	return fmt.Sprintf("chatcmpl-%s", logID)
}

func GetLocalRealtimeID(c *gin.Context) string {
	logID := c.GetString(common.RequestIdKey)
	return fmt.Sprintf("evt_%s", logID)
}

func GenerateStartEmptyResponse(id string, createAt int64, model string, systemFingerprint *string) *dto.ChatCompletionsStreamResponse {
	return &dto.ChatCompletionsStreamResponse{
		Id:                id,
		Object:            "chat.completion.chunk",
		Created:           createAt,
		Model:             model,
		SystemFingerprint: systemFingerprint,
		Choices: []dto.ChatCompletionsStreamResponseChoice{
			{
				Delta: dto.ChatCompletionsStreamResponseChoiceDelta{
					Role:    "assistant",
					Content: common.GetPointer(""),
				},
			},
		},
	}
}

func GenerateStopResponse(id string, createAt int64, model string, finishReason string) *dto.ChatCompletionsStreamResponse {
	return &dto.ChatCompletionsStreamResponse{
		Id:                id,
		Object:            "chat.completion.chunk",
		Created:           createAt,
		Model:             model,
		SystemFingerprint: nil,
		Choices: []dto.ChatCompletionsStreamResponseChoice{
			{
				FinishReason: &finishReason,
			},
		},
	}
}

func GenerateFinalUsageResponse(id string, createAt int64, model string, usage dto.Usage) *dto.ChatCompletionsStreamResponse {
	return &dto.ChatCompletionsStreamResponse{
		Id:                id,
		Object:            "chat.completion.chunk",
		Created:           createAt,
		Model:             model,
		SystemFingerprint: nil,
		Choices:           make([]dto.ChatCompletionsStreamResponseChoice, 0),
		Usage:             &usage,
	}
}
