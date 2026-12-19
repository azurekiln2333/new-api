package middleware

import (
	"bytes"
	"compress/gzip"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/performance_setting"
	"github.com/andybalholm/brotli"
	"github.com/gin-gonic/gin"
	"github.com/klauspost/compress/zstd"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// useAdmissionOverload drives the admission middleware with a fixed overload
// state and restores the production seam afterwards.
func useAdmissionOverload(t *testing.T, overload *common.SystemOverload) {
	t.Helper()
	previous := systemOverload
	systemOverload = func() *common.SystemOverload { return overload }
	t.Cleanup(func() { systemOverload = previous })
}

func useLegacyCPUAdmission(t *testing.T) {
	t.Helper()
	settings := performance_setting.GetPerformanceSetting()
	previous := *settings
	t.Cleanup(func() { *settings = previous; performance_setting.UpdateAndSync() })
	require.NoError(t, config.UpdateConfigFromMap(settings, map[string]string{"cpu_queue_enabled": "false"}))
	performance_setting.UpdateAndSync()
}

func newAdmissionTestEngine() *gin.Engine {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.Use(SystemPerformanceCheck())
	handler := func(c *gin.Context) {
		body, err := io.ReadAll(c.Request.Body)
		if err != nil {
			c.Status(http.StatusInternalServerError)
			return
		}
		c.JSON(http.StatusOK, gin.H{"received": len(body)})
	}
	engine.POST("/v1/chat/completions", handler)
	engine.POST("/v1/messages", handler)
	return engine
}

// admissionRequest sends body with an explicit Content-Length (>=0) or a chunked
// encoding (-1), matching what a client can actually do.
func admissionRequest(t *testing.T, engine *gin.Engine, path string, body []byte, contentLength int64) *httptest.ResponseRecorder {
	t.Helper()
	request := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(body))
	if contentLength >= 0 {
		request.ContentLength = contentLength
	} else {
		request.ContentLength = -1
		request.TransferEncoding = []string{"chunked"}
	}
	response := httptest.NewRecorder()
	engine.ServeHTTP(response, request)
	return response
}

func overloadBytes(size int) []byte {
	return bytes.Repeat([]byte("a"), size)
}

// TestAdmissionKeepsContractWithoutOverload proves the middleware stays a no-op
// when the node is healthy, including for giant bodies.
func TestAdmissionKeepsContractWithoutOverload(t *testing.T) {
	useAdmissionOverload(t, nil)
	engine := newAdmissionTestEngine()
	giant := overloadBytes(int(admissionGiantRequestBytes) + 1024)

	response := admissionRequest(t, engine, "/v1/chat/completions", giant, int64(len(giant)))
	require.Equal(t, http.StatusOK, response.Code)
	assert.Contains(t, response.Body.String(), `"received":`)

	response = admissionRequest(t, engine, "/v1/chat/completions", giant, -1)
	require.Equal(t, http.StatusOK, response.Code)
	assert.Contains(t, response.Body.String(), `"received":`+strconv.Itoa(len(giant)))
}

// TestAdmissionNonCPUOverloadStillRejectsEverything preserves the memory and
// disk protection contract: those resources have no size-aware bypass.
func TestAdmissionNonCPUOverloadStillRejectsEverything(t *testing.T) {
	for _, resource := range []string{"memory", "disk"} {
		t.Run(resource, func(t *testing.T) {
			useAdmissionOverload(t, &common.SystemOverload{
				Code: "system_" + resource + "_overloaded", Resource: resource, Usage: 97, Threshold: 90,
			})
			engine := newAdmissionTestEngine()
			short := []byte(longContextShortBody)
			response := admissionRequest(t, engine, "/v1/chat/completions", short, int64(len(short)))
			require.Equal(t, http.StatusServiceUnavailable, response.Code)
			assert.Contains(t, response.Body.String(), "system_"+resource+"_overloaded")
			assert.NotContains(t, response.Body.String(), `"received"`)
		})
	}
}

// TestAdmissionCPUOverloadKeepsShortAndRejectsGiant is the R11 contract: under
// CPU pressure a short interactive request is still served while a new giant
// long-context request is refused with the existing overload error.
func TestAdmissionCPUOverloadKeepsShortAndRejectsGiant(t *testing.T) {
	useLegacyCPUAdmission(t)
	useAdmissionOverload(t, &common.SystemOverload{
		Code: "system_cpu_overloaded", Resource: "cpu", Usage: 93.5, Threshold: 90,
	})
	engine := newAdmissionTestEngine()

	short := []byte(longContextShortBody)
	response := admissionRequest(t, engine, "/v1/chat/completions", short, int64(len(short)))
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	assert.Equal(t, `{"received":`+strconv.Itoa(len(short))+`}`, response.Body.String())

	giant := overloadBytes(int(admissionGiantRequestBytes) + 1)
	response = admissionRequest(t, engine, "/v1/chat/completions", giant, int64(len(giant)))
	require.Equal(t, http.StatusServiceUnavailable, response.Code)
	assert.Contains(t, response.Body.String(), "system_cpu_overloaded")
	assert.NotContains(t, response.Body.String(), `"received"`)
}

// TestAdmissionThresholdBoundary pins the size boundary so a request exactly at
// the threshold is already giant and one byte less is not.
func TestAdmissionThresholdBoundary(t *testing.T) {
	useLegacyCPUAdmission(t)
	useAdmissionOverload(t, &common.SystemOverload{
		Code: "system_cpu_overloaded", Resource: "cpu", Usage: 95, Threshold: 90,
	})
	engine := newAdmissionTestEngine()

	atLimit := overloadBytes(int(admissionGiantRequestBytes))
	response := admissionRequest(t, engine, "/v1/chat/completions", atLimit, admissionGiantRequestBytes)
	assert.Equal(t, http.StatusServiceUnavailable, response.Code, "exactly at the threshold counts as giant")

	belowLimit := overloadBytes(int(admissionGiantRequestBytes) - 1)
	response = admissionRequest(t, engine, "/v1/chat/completions", belowLimit, admissionGiantRequestBytes-1)
	assert.Equal(t, http.StatusOK, response.Code, response.Body.String())
}

// TestAdmissionUnknownLengthIsMeasured proves a chunked giant body cannot bypass
// admission by omitting Content-Length, and that a chunked short body still
// reaches the relay with its bytes intact.
func TestAdmissionUnknownLengthIsMeasured(t *testing.T) {
	useLegacyCPUAdmission(t)
	useAdmissionOverload(t, &common.SystemOverload{
		Code: "system_cpu_overloaded", Resource: "cpu", Usage: 96, Threshold: 90,
	})
	engine := newAdmissionTestEngine()

	giant := overloadBytes(int(admissionGiantRequestBytes) + 4096)
	response := admissionRequest(t, engine, "/v1/chat/completions", giant, -1)
	require.Equal(t, http.StatusServiceUnavailable, response.Code)
	assert.Contains(t, response.Body.String(), "system_cpu_overloaded")

	short := []byte(`{"model":"gpt-5-mini","messages":[{"role":"user","content":"chunked ping"}]}`)
	response = admissionRequest(t, engine, "/v1/chat/completions", short, -1)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	assert.Equal(t, `{"received":`+strconv.Itoa(len(short))+`}`, response.Body.String(), "the replayed body must be byte-identical")
}

// TestAdmissionReplayIsStableAcrossReads checks the replayed body reader keeps
// working after several partial reads, which the relay's JSON decoder does.
func TestAdmissionReplayIsStableAcrossReads(t *testing.T) {
	useAdmissionOverload(t, &common.SystemOverload{
		Code: "system_cpu_overloaded", Resource: "cpu", Usage: 96, Threshold: 90,
	})
	body := []byte(`{"model":"gpt-5-mini","stream":true}`)
	request := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(body))
	request.ContentLength = -1

	giant, err := isGiantRequestBody(request, false)
	require.NoError(t, err)
	require.False(t, giant)

	var rebuilt []byte
	buf := make([]byte, 7)
	for {
		read, err := request.Body.Read(buf)
		rebuilt = append(rebuilt, buf[:read]...)
		if err == io.EOF {
			break
		}
		require.NoError(t, err)
	}
	assert.Equal(t, string(body), string(rebuilt))
	require.NoError(t, request.Body.Close())
}

// TestAdmissionClaudeAndOpenAIErrorShapes keeps each protocol's existing error
// envelope for the giant rejection.
func TestAdmissionClaudeAndOpenAIErrorShapes(t *testing.T) {
	useLegacyCPUAdmission(t)
	useAdmissionOverload(t, &common.SystemOverload{
		Code: "system_cpu_overloaded", Resource: "cpu", Usage: 99, Threshold: 90,
	})
	engine := newAdmissionTestEngine()
	giant := overloadBytes(int(admissionGiantRequestBytes) + 1)

	response := admissionRequest(t, engine, "/v1/messages", giant, int64(len(giant)))
	require.Equal(t, http.StatusServiceUnavailable, response.Code)
	// Preserve the existing relay error envelope: Claude errors are nested under
	// "error" and ToClaudeError supplies the protocol error type in that object.
	assert.Contains(t, response.Body.String(), `"error":{"type":"new_api_error"`)

	response = admissionRequest(t, engine, "/v1/chat/completions", giant, int64(len(giant)))
	require.Equal(t, http.StatusServiceUnavailable, response.Code)
	assert.Contains(t, response.Body.String(), `"error":{`)
}

// TestAdmissionEmptyBodyIsNotGiant keeps body-less relay calls on the fast path.
func TestAdmissionEmptyBodyIsNotGiant(t *testing.T) {
	giant, err := isGiantRequestBody(nil, false)
	require.NoError(t, err)
	assert.False(t, giant)

	request := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", http.NoBody)
	request.ContentLength = 0
	giant, err = isGiantRequestBody(request, false)
	require.NoError(t, err)
	assert.False(t, giant)
}

// TestAdmissionExpiredSampleDoesNotReject proves the middleware still ignores a
// stale monitor sample, so a crashed monitor cannot freeze the gateway.
func TestAdmissionExpiredSampleDoesNotReject(t *testing.T) {
	previous := systemOverload
	t.Cleanup(func() { systemOverload = previous })
	config := common.PerformanceMonitorConfig{Enabled: true, CPUThreshold: 90, MemoryThreshold: 90, DiskThreshold: 95}
	now := time.Now()
	stale := common.SystemStatus{CPUUsage: 99, CPUOverloaded: true, SampledAt: now.Add(-2 * time.Minute)}
	systemOverload = func() *common.SystemOverload {
		return common.CheckSystemOverload(stale, config, now)
	}
	engine := newAdmissionTestEngine()
	giant := overloadBytes(int(admissionGiantRequestBytes) + 1)
	response := admissionRequest(t, engine, "/v1/chat/completions", giant, int64(len(giant)))
	assert.Equal(t, http.StatusOK, response.Code, "an expired sample must not reject traffic")
}

// TestAdmissionCombinedOverloadRejectsShort drives the real overload function
// with both CPU and memory over the threshold. Only the CPU breaker has a
// size-aware bypass, so a short request must still be rejected by the memory
// breaker instead of slipping through the CPU branch.
func TestAdmissionCombinedOverloadRejectsShort(t *testing.T) {
	previous := systemOverload
	t.Cleanup(func() { systemOverload = previous })
	config := common.PerformanceMonitorConfig{Enabled: true, CPUThreshold: 90, MemoryThreshold: 90, DiskThreshold: 95}
	now := time.Now()
	combined := common.SystemStatus{CPUUsage: 95, CPUOverloaded: true, MemoryUsage: 96, MemoryOverloaded: true, SampledAt: now}
	systemOverload = func() *common.SystemOverload { return common.CheckSystemOverload(combined, config, now) }

	engine := newAdmissionTestEngine()
	short := []byte(longContextShortBody)
	response := admissionRequest(t, engine, "/v1/chat/completions", short, int64(len(short)))
	require.Equal(t, http.StatusServiceUnavailable, response.Code)
	assert.Contains(t, response.Body.String(), "system_memory_overloaded")
	assert.NotContains(t, response.Body.String(), `"received"`)
}

// compressedAdmissionEngine mirrors decompression followed by CPU admission.
// A native plugin handoff creates a second Gin context over the same request;
// decoder provenance must survive that boundary without copying Gin keys.
func compressedAdmissionEngine(handoff bool) *gin.Engine {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.Use(DecompressRequestMiddleware())
	admission := engine
	if handoff {
		admission = gin.New()
		engine.NoRoute(func(c *gin.Context) {
			admission.ServeHTTP(c.Writer, c.Request.WithContext(c.Request.Context()))
			c.Abort()
		})
	}
	admission.Use(SystemPerformanceCheck())
	admission.POST("/v1/chat/completions", func(c *gin.Context) {
		body, err := io.ReadAll(c.Request.Body)
		if err != nil {
			c.Status(http.StatusInternalServerError)
			return
		}
		c.Data(http.StatusOK, "application/json", body)
	})
	return engine
}

func compressBody(t *testing.T, encoding string, body []byte) []byte {
	t.Helper()
	var buffer bytes.Buffer
	switch encoding {
	case "gzip":
		writer := gzip.NewWriter(&buffer)
		_, err := writer.Write(body)
		require.NoError(t, err)
		require.NoError(t, writer.Close())
	case "br":
		writer := brotli.NewWriter(&buffer)
		_, err := writer.Write(body)
		require.NoError(t, err)
		require.NoError(t, writer.Close())
	case "zstd":
		writer, err := zstd.NewWriter(&buffer)
		require.NoError(t, err)
		_, err = writer.Write(body)
		require.NoError(t, err)
		require.NoError(t, writer.Close())
	default:
		t.Fatalf("unsupported encoding %q", encoding)
	}
	return buffer.Bytes()
}

func encodedAdmissionRequest(t *testing.T, engine *gin.Engine, body []byte, encoding string) *httptest.ResponseRecorder {
	t.Helper()
	request := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(body))
	request.Header.Set("Content-Encoding", encoding)
	request.Header.Set("Content-Type", "application/json")
	t.Cleanup(func() { assert.NoError(t, request.Body.Close()) })
	response := httptest.NewRecorder()
	engine.ServeHTTP(response, request)
	return response
}

// longContextCompressibleBody is a body larger than the admission threshold whose
// wire form stays far below it under every supported encoding. The size decision
// must follow the decompressed stream, so the compressed length is the bypass an
// attacker would use; repetitive text keeps that length deterministic instead of
// depending on how well a realistic fixture happens to compress.
var longContextCompressibleBody = sync.OnceValue(func() []byte {
	var body strings.Builder
	body.Grow(2<<20 + 1024)
	body.WriteString(`{"model":"gpt-5","stream":true,"messages":[{"role":"user","content":"`)
	for body.Len() < 2<<20 {
		body.WriteString("agent tool output line, cache=miss tok=15000\\n")
	}
	body.WriteString(`"}]}`)
	return []byte(body.String())
})

// TestAdmissionCompressedGiantBodyCannotBypass proves the wire Content-Length of
// a compressed request cannot hide a giant decompressed body, and that a short
// compressed body still reaches the relay with its decompressed bytes intact.
func TestAdmissionCompressedGiantBodyCannotBypass(t *testing.T) {
	useLegacyCPUAdmission(t)
	useAdmissionOverload(t, &common.SystemOverload{
		Code: "system_cpu_overloaded", Resource: "cpu", Usage: 95, Threshold: 90,
	})
	giant := longContextCompressibleBody()
	require.Greater(t, int64(len(giant)), admissionGiantRequestBytes)

	for _, route := range []struct {
		name    string
		handoff bool
	}{
		{name: "direct"},
		{name: "native plugin handoff", handoff: true},
	} {
		t.Run(route.name, func(t *testing.T) {
			engine := compressedAdmissionEngine(route.handoff)
			for _, encoding := range []string{"gzip", "br", "zstd"} {
				t.Run(encoding, func(t *testing.T) {
					compressed := compressBody(t, encoding, giant)
					require.Less(t, int64(len(compressed)), admissionGiantRequestBytes, "the wire body must look admissible")

					response := encodedAdmissionRequest(t, engine, compressed, encoding)
					require.Equal(t, http.StatusServiceUnavailable, response.Code, "a compressed giant body must not bypass admission")
					assert.Contains(t, response.Body.String(), "system_cpu_overloaded")

					short := []byte(`{ "model": "gpt-5-mini", "messages": [{"role":"user","content":"compressed ping"}] }`)
					shortCompressed := compressBody(t, encoding, short)
					response = encodedAdmissionRequest(t, engine, shortCompressed, encoding)
					require.Equal(t, http.StatusOK, response.Code, response.Body.String())
					assert.Equal(t, short, response.Body.Bytes(), "the decompressed short body must be byte-identical")
				})
			}
		})
	}
}

func TestAdmissionCPUQueuePriority(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var busy atomic.Bool
		previous := systemOverload
		defer func() { systemOverload = previous }()
		systemOverload = func() *common.SystemOverload {
			if !busy.Load() {
				return nil
			}
			return &common.SystemOverload{Resource: "cpu", Code: "system_cpu_overloaded", Usage: 98, Threshold: 90}
		}
		engine := gin.New()
		resume := make(chan struct{})
		engine.POST("/relay", SystemPerformanceCheck(), func(c *gin.Context) {
			if c.Query("stream") != "" {
				c.String(200, "first")
				c.Writer.Flush()
				<-resume
				c.String(200, "last")
				return
			}
			_, err := io.Copy(c.Writer, c.Request.Body)
			assert.NoError(t, err)
		})
		stream := httptest.NewRecorder()
		streamDone := make(chan struct{})
		go func() {
			defer close(streamDone)
			engine.ServeHTTP(stream, httptest.NewRequest("POST", "/relay?stream=1", nil))
		}()
		synctest.Wait()
		busy.Store(true)
		giant := bytes.Repeat([]byte("0123456789"), 30000)
		req := httptest.NewRequest("POST", "/relay", bytes.NewReader(giant))
		req.ContentLength = -1
		waiting := httptest.NewRecorder()
		waitingDone := make(chan struct{})
		go func() {
			defer close(waitingDone)
			engine.ServeHTTP(waiting, req)
		}()
		synctest.Wait()
		assert.Equal(t, 1, GetAdmissionStats().Depth, "giant request is queued while CPU is overloaded")
		short := admissionRequest(t, engine, "/relay", []byte("ping"), 4)
		assert.Equal(t, "ping", short.Body.String())
		close(resume)
		<-streamDone
		assert.Equal(t, "firstlast", stream.Body.String())
		assert.Equal(t, 1, GetAdmissionStats().Depth)
		busy.Store(false)
		time.Sleep(2 * time.Second) // advance the virtual clock to the next CPU recheck
		<-waitingDone
		require.Equal(t, http.StatusOK, waiting.Code)
		require.Equal(t, len(giant), waiting.Body.Len())
		assert.True(t, bytes.Equal(giant, waiting.Body.Bytes()))
	})
}

func TestAdmissionCPUQueueBounds(t *testing.T) {
	useAdmissionOverload(t, &common.SystemOverload{Resource: "cpu", Code: "system_cpu_overloaded", Usage: 98, Threshold: 90})
	settings := performance_setting.GetPerformanceSetting()
	old := *settings
	defer func() { *settings = old; performance_setting.UpdateAndSync() }()
	require.NoError(t, config.UpdateConfigFromMap(settings, map[string]string{"cpu_queue_enabled": "true", "cpu_queue_max_length": "1", "cpu_queue_max_wait_seconds": "3"}))
	performance_setting.UpdateAndSync()
	synctest.Test(t, func(t *testing.T) {
		engine := newAdmissionTestEngine()
		body := overloadBytes(int(admissionGiantRequestBytes))
		before := GetAdmissionStats()
		first := httptest.NewRecorder()
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		firstDone := make(chan struct{})
		go func() {
			defer close(firstDone)
			engine.ServeHTTP(first, httptest.NewRequestWithContext(ctx, "POST", "/v1/messages", bytes.NewReader(body)))
		}()
		synctest.Wait()
		assert.Equal(t, 1, GetAdmissionStats().Depth)
		full := admissionRequest(t, engine, "/v1/messages", body, int64(len(body)))
		assert.Equal(t, http.StatusTooManyRequests, full.Code)
		assertRetryAfterInRange(t, full.Header().Get("Retry-After"))
		cancel()
		<-firstDone
		assert.Zero(t, first.Body.Len())
		next := httptest.NewRecorder()
		nextDone := make(chan struct{})
		go func() {
			defer close(nextDone)
			engine.ServeHTTP(next, httptest.NewRequest("POST", "/v1/chat/completions", bytes.NewReader(body)))
		}()
		synctest.Wait()
		assert.Equal(t, 1, GetAdmissionStats().Depth, "disconnect frees the only slot")
		time.Sleep(3 * time.Second) // virtual deadline
		<-nextDone
		assert.Equal(t, http.StatusTooManyRequests, next.Code)
		assertRetryAfterInRange(t, next.Header().Get("Retry-After"))
		require.NoError(t, config.UpdateConfigFromMap(settings, map[string]string{"cpu_queue_enabled": "false"}))
		performance_setting.UpdateAndSync()
		legacy := admissionRequest(t, engine, "/v1/messages", body, int64(len(body)))
		assert.Equal(t, http.StatusServiceUnavailable, legacy.Code)
		after := GetAdmissionStats()
		assert.Zero(t, after.Depth)
		assert.EqualValues(t, 3000, after.LastWaitMS)
		for _, cause := range []string{"cpu_queue_full", "cpu_queue_timeout", "system_cpu_overloaded"} {
			assert.Equal(t, before.Rejections[cause]+1, after.Rejections[cause], cause)
		}
	})
}

func TestAdmissionCPUQueueCancelTurn(t *testing.T) {
	var busy atomic.Bool
	busy.Store(true)
	previous := systemOverload
	systemOverload = func() *common.SystemOverload {
		if busy.Load() {
			return &common.SystemOverload{Resource: "cpu", Code: "system_cpu_overloaded"}
		}
		return nil
	}
	t.Cleanup(func() { systemOverload = previous })
	synctest.Test(t, func(t *testing.T) {
		engine := newAdmissionTestEngine()
		body := overloadBytes(int(admissionGiantRequestBytes))
		connection, disconnect := context.WithCancel(t.Context())
		defer disconnect()
		firstCtx, first := WithAdmissionWait(connection)
		secondCtx, second := WithAdmissionWait(connection)
		before := GetAdmissionStats()
		firstResponse, secondResponse := httptest.NewRecorder(), httptest.NewRecorder()
		firstDone, secondDone := make(chan struct{}), make(chan struct{})
		go func() {
			defer close(firstDone)
			engine.ServeHTTP(firstResponse, httptest.NewRequestWithContext(firstCtx, "POST", "/v1/messages", bytes.NewReader(body)))
		}()
		synctest.Wait()
		time.Sleep(750 * time.Millisecond) // virtual time since the first turn queued
		go func() {
			defer close(secondDone)
			engine.ServeHTTP(secondResponse, httptest.NewRequestWithContext(secondCtx, "POST", "/v1/messages", bytes.NewReader(body)))
		}()
		synctest.Wait()
		time.Sleep(500 * time.Millisecond)
		synctest.Wait()
		waiting := GetAdmissionStats()
		assert.Equal(t, 2, waiting.Depth)
		assert.EqualValues(t, 1250, waiting.OldestWaitMS)
		assert.Equal(t, before.LastWaitMS, waiting.LastWaitMS)
		first.Cancel()
		<-firstDone
		assert.True(t, first.Cancelled())
		assert.Empty(t, firstResponse.Body.String())
		remaining := GetAdmissionStats()
		assert.Equal(t, 1, remaining.Depth)
		assert.EqualValues(t, 500, remaining.OldestWaitMS)
		assert.EqualValues(t, 1250, remaining.LastWaitMS)
		assert.NoError(t, connection.Err())
		busy.Store(false)
		time.Sleep(time.Second)
		<-secondDone
		second.Cancel() // An already served turn stays under upstream control.
		assert.False(t, second.Cancelled())
		assert.Contains(t, secondResponse.Body.String(), `"received":`)
		assert.Zero(t, GetAdmissionStats().OldestWaitMS)
		assert.Equal(t, before.Rejections, GetAdmissionStats().Rejections)
		next := admissionRequest(t, engine, "/v1/messages", body, int64(len(body)))
		assert.Equal(t, http.StatusOK, next.Code)
	})
}

func TestAdmissionCPUQueueRecovery(t *testing.T) {
	previousConfig := common.GetPerformanceMonitorConfig()
	defer common.SetPerformanceMonitorConfig(previousConfig)
	cfg := previousConfig
	cfg.CPUQueueEnabled = true
	cfg.CPUQueueMaxLength = 4
	cfg.CPUQueueMaxWaitSeconds = 60
	common.SetPerformanceMonitorConfig(cfg)
	synctest.Test(t, func(t *testing.T) {
		var busy, allowHead atomic.Bool
		busy.Store(true)
		previous := systemOverload
		defer func() { systemOverload = previous }()
		systemOverload = func() *common.SystemOverload {
			if busy.Load() && !allowHead.Swap(false) {
				return &common.SystemOverload{Resource: "cpu", Code: "system_cpu_overloaded"}
			}
			return nil
		}
		engine := gin.New()
		started := make(chan string, 16)
		finish := make(chan struct{})
		var pending sync.WaitGroup
		defer func() {
			busy.Store(false)
			close(finish)
			pending.Wait()
		}()
		engine.POST("/queue", SystemPerformanceCheck(), func(c *gin.Context) {
			started <- c.Query("id")
			<-finish
		})
		body := overloadBytes(int(admissionGiantRequestBytes))
		launch := func(id string) {
			pending.Go(func() {
				engine.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/queue?id="+id, bytes.NewReader(body)))
			})
			synctest.Wait()
		}
		for i := range cfg.CPUQueueMaxLength {
			launch(strconv.Itoa(i))
		}
		require.Equal(t, cfg.CPUQueueMaxLength, GetAdmissionStats().Depth)
		require.Empty(t, started)

		// Renewed pressure after a single admission must pause the remaining FIFO.
		for i := range 2 {
			allowHead.Store(true)
			time.Sleep(cpuQueueOverloadPollInterval)
			synctest.Wait()
			require.Len(t, started, 1)
			assert.Equal(t, strconv.Itoa(i), <-started)
			launch(strconv.Itoa(i + cfg.CPUQueueMaxLength))
			require.Equal(t, cfg.CPUQueueMaxLength, GetAdmissionStats().Depth)
			require.Empty(t, started)
		}

		// The queue is full and the next poll is a second away. A healthy
		// arrival must pass and wake the FIFO without waiting for upstream I/O.
		before := GetGatewayRejections()["cpu_queue_full"]
		busy.Store(false)
		for i := range 11 {
			launch("incoming-" + strconv.Itoa(i))
			time.Sleep(50 * time.Millisecond)
		}
		synctest.Wait()
		assert.Equal(t, before, GetGatewayRejections()["cpu_queue_full"])
		assert.Zero(t, GetAdmissionStats().Depth)
		assert.False(t, cpuQueue.draining.Load())
		assert.Len(t, started, 15, "all requests should have reached the still-blocked upstream")
	})
}

// TestAdmissionLongStreamDoesNotReduceLimit is the R94 contract that an upstream
// response lasting a minute never lowers how many giant requests admission lets
// through. A slow giant request (longer than the old 5s AIMD window) holds the
// gate briefly while CPU pressure starts and clears; the waiting giant and a
// burst of giants arriving right after it must all be admitted promptly, well
// before the queue wait limit, while the first request is still running.
func TestAdmissionLongStreamDoesNotReduceLimit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var busy atomic.Bool
		previous := systemOverload
		defer func() { systemOverload = previous }()
		systemOverload = func() *common.SystemOverload {
			if busy.Load() {
				return &common.SystemOverload{Resource: "cpu", Code: "system_cpu_overloaded", Usage: 98, Threshold: 90}
			}
			return nil
		}
		// A handler that blocks until the test releases it models a giant request
		// whose upstream stream lasts a minute. The first request that arrives
		// while CPU is healthy and the request admitted from the queue each stay
		// upstream until released; all later requests pass straight through.
		giant := overloadBytes(int(admissionGiantRequestBytes))
		releaseRetired := make(chan struct{})
		releaseQueued := make(chan struct{})
		var slowOnce, queuedOnce atomic.Bool
		engine := gin.New()
		engine.POST("/v1/chat/completions", SystemPerformanceCheck(), func(c *gin.Context) {
			_, err := io.Copy(c.Writer, c.Request.Body)
			assert.NoError(t, err)
			if slowOnce.CompareAndSwap(false, true) {
				<-releaseRetired
				return
			}
			if queuedOnce.CompareAndSwap(false, true) {
				<-releaseQueued
			}
		})
		start := time.Now()
		first := httptest.NewRecorder()
		firstDone := make(chan struct{})
		go func() {
			defer close(firstDone)
			engine.ServeHTTP(first, httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(giant)))
		}()
		synctest.Wait()
		require.Equal(t, http.StatusOK, first.Code, "a giant request is admitted while CPU is normal")
		require.Equal(t, 0, GetAdmissionStats().Depth)

		// CPU pressure starts while the first giant is still streaming upstream.
		busy.Store(true)
		queued := httptest.NewRecorder()
		queuedDone := make(chan struct{})
		go func() {
			defer close(queuedDone)
			engine.ServeHTTP(queued, httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(giant)))
		}()
		synctest.Wait()
		require.Equal(t, 1, GetAdmissionStats().Depth, "a giant request waits while CPU is overloaded")
		time.Sleep(5 * time.Second)
		synctest.Wait()
		require.Equal(t, 1, GetAdmissionStats().Depth, "CPU is still overloaded so the giant stays queued")

		// CPU recovers: the queued giant is admitted and starts its long upstream
		// stream while the first request has already been in flight for over 5s.
		busy.Store(false)
		time.Sleep(2 * time.Second)
		synctest.Wait()
		require.Equal(t, 0, GetAdmissionStats().Depth, "the queued giant leaves the queue once CPU recovers")
		assert.Greater(t, time.Since(start), 5*time.Second)

		// Now a burst of giants arrives while both long requests are still
		// streaming. All of them must be admitted promptly, never serialized
		// behind a long request until the queue wait limit.
		followers := make([]*httptest.ResponseRecorder, 6)
		followerDone := make([]chan struct{}, 6)
		for i := range followers {
			followers[i] = httptest.NewRecorder()
			followerDone[i] = make(chan struct{})
			go func() {
				defer close(followerDone[i])
				engine.ServeHTTP(followers[i], httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(giant)))
			}()
			time.Sleep(500 * time.Millisecond)
			synctest.Wait()
		}
		for _, done := range followerDone {
			<-done
		}
		for i, follower := range followers {
			assert.Equal(t, http.StatusOK, follower.Code, "giant request %d must not be rejected while long requests still run", i)
			assert.Equal(t, len(giant), follower.Body.Len())
		}
		assert.Less(t, time.Since(start), 12*time.Second, "followers were admitted long before the 60s queue wait limit")
		assert.Equal(t, 0, GetAdmissionStats().Depth)
		assert.False(t, cpuQueue.draining.Load())

		close(releaseRetired)
		close(releaseQueued)
		<-firstDone
		<-queuedDone
		assert.Equal(t, http.StatusOK, first.Code)
		assert.Equal(t, len(giant), first.Body.Len())
		assert.Equal(t, http.StatusOK, queued.Code)
		assert.Equal(t, len(giant), queued.Body.Len())
		next := httptest.NewRecorder()
		engine.ServeHTTP(next, httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(giant)))
		assert.Equal(t, http.StatusOK, next.Code, "a giant request still passes directly once the slow request finished")
	})
}

// TestAdmissionQueueDrainsUnderSustainedLoad keeps giant requests arriving
// while CPU is overloaded and then every 50ms after it recovers, while the
// first admitted giant is a long upstream stream. The backlog has to empty and
// none of them may be answered with 429 (the R94 livelock: a >5s admitted giant
// must not keep the queue draining with limit=1).
func TestAdmissionQueueDrainsUnderSustainedLoad(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var busy atomic.Bool
		busy.Store(true)
		previous := systemOverload
		defer func() { systemOverload = previous }()
		systemOverload = func() *common.SystemOverload {
			if busy.Load() {
				return &common.SystemOverload{Resource: "cpu", Code: "system_cpu_overloaded"}
			}
			return nil
		}
		gin.SetMode(gin.TestMode)
		var slowOnce atomic.Bool
		releaseSlow := make(chan struct{})
		engine := gin.New()
		engine.POST("/v1/chat/completions", SystemPerformanceCheck(), func(c *gin.Context) {
			_, _ = io.Copy(c.Writer, c.Request.Body)
			if slowOnce.CompareAndSwap(false, true) {
				<-releaseSlow
			}
		})
		giant := overloadBytes(int(admissionGiantRequestBytes))
		var mu sync.Mutex
		var recordings []*httptest.ResponseRecorder
		var pending sync.WaitGroup
		arrive := func() *httptest.ResponseRecorder {
			recorder := httptest.NewRecorder()
			mu.Lock()
			recordings = append(recordings, recorder)
			pending.Add(1)
			mu.Unlock()
			go func() {
				defer pending.Done()
				engine.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(giant)))
			}()
			synctest.Wait()
			return recorder
		}
		for range 8 {
			arrive()
			time.Sleep(50 * time.Millisecond)
			synctest.Wait()
		}
		require.Equal(t, 8, GetAdmissionStats().Depth)

		busy.Store(false)
		drainStart := time.Now()
		drainedAt := time.Time{}
		for i := range 70 {
			// Let the virtual clock run so the queue can pace admissions.
			time.Sleep(time.Second)
			synctest.Wait()
			if i < 10 {
				// Keep giant requests arriving during recovery.
				arrive()
				time.Sleep(50 * time.Millisecond)
				synctest.Wait()
			}
			if drainedAt.IsZero() && GetAdmissionStats().Depth == 0 {
				drainedAt = time.Now()
			}
			if i == 60 {
				// The 60s queue wait limit has passed: every request must have
				// been admitted, while the first admitted giant is still upstream.
				assert.False(t, drainedAt.IsZero(), "the backlog must empty within the queue wait limit")
			}
		}
		close(releaseSlow)
		pending.Wait()
		for i, recorder := range recordings {
			assert.Equal(t, http.StatusOK, recorder.Code, "giant request %d must not be rejected (Retry-After %s)", i, recorder.Header().Get("Retry-After"))
			assert.NotEqual(t, "1", recorder.Header().Get("Retry-After"))
		}
		assert.Equal(t, 0, GetAdmissionStats().Depth)
		assert.False(t, cpuQueue.draining.Load())
		require.False(t, drainedAt.IsZero(), "the backlog must empty")
		assert.Less(t, drainedAt.Sub(drainStart), 60*time.Second, "the backlog drains instead of waiting out the queue timeout")
	})
}

// TestAdmissionHealthyCPUGiantDoesNotQueue shows giant requests never queue
// while CPU is normal, including right after CPU pressure clears: the giant
// that waited during the overload does not push later giants into the queue
// once it is admitted.
func TestAdmissionHealthyCPUGiantDoesNotQueue(t *testing.T) {
	var busy atomic.Bool
	previous := systemOverload
	t.Cleanup(func() { systemOverload = previous })
	systemOverload = func() *common.SystemOverload {
		if busy.Load() {
			return &common.SystemOverload{Resource: "cpu", Code: "system_cpu_overloaded", Usage: 98, Threshold: 90}
		}
		return nil
	}
	synctest.Test(t, func(t *testing.T) {
		gin.SetMode(gin.TestMode)
		engine := gin.New()
		engine.POST("/v1/chat/completions", SystemPerformanceCheck(), func(c *gin.Context) {
			_, _ = io.Copy(c.Writer, c.Request.Body)
		})
		giant := overloadBytes(int(admissionGiantRequestBytes))
		for range 8 {
			start := time.Now()
			response := httptest.NewRecorder()
			engine.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(giant)))
			require.Equal(t, http.StatusOK, response.Code)
			assert.Equal(t, len(giant), response.Body.Len())
			assert.Zero(t, time.Since(start), "a giant request must not queue while CPU is low")
		}
		assert.Zero(t, GetAdmissionStats().Depth)
		assert.False(t, cpuQueue.draining.Load())

		// One overload leaves the gate marked draining until the backlog empties;
		// once the single queued giant is admitted the next giant must pass
		// straight through even while the first is still running upstream.
		busy.Store(true)
		release := make(chan struct{})
		queuedEngine := gin.New()
		queuedEngine.POST("/v1/chat/completions", SystemPerformanceCheck(), func(c *gin.Context) {
			_, _ = io.Copy(c.Writer, c.Request.Body)
			<-release
		})
		queued := httptest.NewRecorder()
		queuedDone := make(chan struct{})
		go func() {
			defer close(queuedDone)
			queuedEngine.ServeHTTP(queued, httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(giant)))
		}()
		synctest.Wait()
		require.Equal(t, 1, GetAdmissionStats().Depth)
		busy.Store(false)
		time.Sleep(2 * time.Second)
		synctest.Wait()
		require.Equal(t, 0, GetAdmissionStats().Depth, "the queued giant is admitted once CPU recovers")
		start := time.Now()
		immediate := httptest.NewRecorder()
		engine.ServeHTTP(immediate, httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(giant)))
		require.Equal(t, http.StatusOK, immediate.Code)
		assert.Zero(t, time.Since(start), "a giant request must not queue once CPU is low again")
		close(release)
		<-queuedDone
		require.Equal(t, http.StatusOK, queued.Code)
	})
}

// TestAdmissionRetryAfterIsNotOne checks both HTTP rejection paths tell clients
// to back off instead of retrying immediately and keeping the queue alive.
func TestAdmissionRetryAfterIsNotOne(t *testing.T) {
	useAdmissionOverload(t, &common.SystemOverload{Resource: "cpu", Code: "system_cpu_overloaded", Usage: 98, Threshold: 90})
	settings := performance_setting.GetPerformanceSetting()
	old := *settings
	defer func() { *settings = old; performance_setting.UpdateAndSync() }()
	require.NoError(t, config.UpdateConfigFromMap(settings, map[string]string{"cpu_queue_enabled": "true", "cpu_queue_max_length": "1", "cpu_queue_max_wait_seconds": "2"}))
	performance_setting.UpdateAndSync()
	synctest.Test(t, func(t *testing.T) {
		engine := newAdmissionTestEngine()
		body := overloadBytes(int(admissionGiantRequestBytes))
		timedOut := httptest.NewRecorder()
		firstDone := make(chan struct{})
		go func() {
			defer close(firstDone)
			engine.ServeHTTP(timedOut, httptest.NewRequest(http.MethodPost, "/v1/messages", bytes.NewReader(body)))
		}()
		synctest.Wait()
		full := admissionRequest(t, engine, "/v1/messages", body, int64(len(body)))
		require.Equal(t, http.StatusTooManyRequests, full.Code)
		assert.Contains(t, full.Body.String(), `"error":{"type":"new_api_error"`)
		assertRetryAfterInRange(t, full.Header().Get("Retry-After"))
		time.Sleep(2 * time.Second)
		<-firstDone
		require.Equal(t, http.StatusTooManyRequests, timedOut.Code)
		assert.Contains(t, timedOut.Body.String(), `"error":{"type":"new_api_error"`)
		assertRetryAfterInRange(t, timedOut.Header().Get("Retry-After"))
	})
}

// TestAdmissionRetryAfterScalesWithQueueDepth checks the HTTP hint's bounds for
// each backlog size, accepting every possible jitter value without sampling.
func TestAdmissionRetryAfterScalesWithQueueDepth(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, tc := range []struct {
		name  string
		depth int
		min   int
		max   int
	}{
		{name: "shallow", depth: 1, min: 5, max: 6},
		{name: "deep", depth: 40, min: 8, max: 10},
		{name: "maximum", depth: 1000, min: 29, max: 30},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var queue admissionQueue
			for range tc.depth {
				queue.waiting.PushBack(&admissionQueueEntry{})
			}
			cfg := common.PerformanceMonitorConfig{CPUQueueMaxLength: tc.depth}
			engine := gin.New()
			engine.POST("/queue", func(c *gin.Context) { queue.serve(c, cfg) })
			response := admissionRequest(t, engine, "/queue", nil, 0)
			require.Equal(t, http.StatusTooManyRequests, response.Code)
			assert.Contains(t, response.Body.String(), `"error":{`)
			seconds, err := strconv.Atoi(response.Header().Get("Retry-After"))
			require.NoError(t, err, "Retry-After must be integer seconds")
			assert.GreaterOrEqual(t, seconds, tc.min)
			assert.LessOrEqual(t, seconds, tc.max)
		})
	}
}

func assertRetryAfterInRange(t *testing.T, header string) {
	t.Helper()
	seconds, err := strconv.Atoi(header)
	require.NoError(t, err, "Retry-After must be an integer number of seconds, got %q", header)
	assert.GreaterOrEqual(t, seconds, 5, "clients must back off instead of retrying every second")
	assert.LessOrEqual(t, seconds, 30)
}
