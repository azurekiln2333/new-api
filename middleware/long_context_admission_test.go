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
		assert.Equal(t, cpuQueueRetryAfterSeconds, full.Header().Get("Retry-After"))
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
		assert.Equal(t, cpuQueueRetryAfterSeconds, next.Header().Get("Retry-After"))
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
		engine := gin.New()
		started := make(chan string, 5)
		finish := make(chan struct{})
		defer func() { close(finish); synctest.Wait() }()
		engine.POST("/queue", SystemPerformanceCheck(), func(c *gin.Context) {
			started <- c.Query("id")
			<-finish
		})
		body := overloadBytes(int(admissionGiantRequestBytes))
		for i := range 4 {
			go engine.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("POST", "/queue?id="+strconv.Itoa(i), bytes.NewReader(body)))
			synctest.Wait()
		}
		require.Empty(t, started)

		// Once CPU recovers, the head enters immediately and the next request is
		// paced out even while earlier long-running LLM requests stay in flight.
		busy.Store(false)
		time.Sleep(cpuQueueOverloadPollInterval)
		synctest.Wait()
		require.Len(t, started, 1)
		assert.Equal(t, "0", <-started)

		time.Sleep(cpuQueueDrainInterval)
		synctest.Wait()
		require.Len(t, started, 1)
		assert.Equal(t, "1", <-started)

		// Renewed CPU pressure pauses draining for remaining queued requests.
		busy.Store(true)
		time.Sleep(cpuQueueDrainInterval)
		synctest.Wait()
		require.Empty(t, started)

		// After CPU clears again, the remaining backlog drains at the pacing
		// interval without waiting for long in-flight requests to finish.
		busy.Store(false)
		time.Sleep(cpuQueueOverloadPollInterval)
		synctest.Wait()
		require.Len(t, started, 1)
		assert.Equal(t, "2", <-started)

		time.Sleep(cpuQueueDrainInterval)
		synctest.Wait()
		require.Len(t, started, 1)
		assert.Equal(t, "3", <-started)

		// Draining exits immediately once the queue is empty, even while all 4
		// long-running requests are still open (>5s upstream I/O).
		assert.False(t, cpuQueue.draining.Load())
		time.Sleep(15 * time.Second)
		go engine.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("POST", "/queue?id=4", bytes.NewReader(body)))
		synctest.Wait()
		require.Len(t, started, 1)
		assert.Equal(t, "4", <-started)
	})
}
