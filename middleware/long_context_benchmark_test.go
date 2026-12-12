package middleware

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/tokenkit"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The fixtures below are real request bodies: the giant one is a complete JSON
// document that measures at least 2.5 MB, and its prompt text is counted with
// tokenkit.Count in the fixture test so the reported token count comes from a
// measurement instead of a bytes-per-token guess. They exercise the admission
// middleware exactly as a relay request arrives, including the body the handler
// reads, so a measurement cannot be faked by a Content-Length header over an
// empty body.
const (
	longContextGiantBodyTargetBytes = 2_500_000
	longContextGiantMessageCount    = 160
	longContextMessageBytes         = 16 * 1024
	longContextModel                = "gpt-5"
	longContextShortBody            = `{"model":"gpt-5-mini","stream":false,"messages":[{"role":"user","content":"ping"}]}`
)

// longContextGiantBody is built once, outside every timer; benchmark iterations
// only read the returned slice.
var longContextGiantBody = sync.OnceValue(func() []byte {
	var body strings.Builder
	body.Grow(longContextGiantBodyTargetBytes + longContextGiantMessageCount*64)
	body.WriteString(`{"model":"` + longContextModel + `","stream":true,"max_tokens":32000,"messages":[`)
	for index := range longContextGiantMessageCount {
		if index > 0 {
			body.WriteByte(',')
		}
		role := "user"
		if index%2 == 1 {
			role = "assistant"
		}
		body.WriteString(`{"role":"`)
		body.WriteString(role)
		body.WriteString(`","content":`)
		body.WriteString(strconv.Quote(longContextMessageText(index)))
		body.WriteByte('}')
	}
	body.WriteString(`]}`)
	return []byte(body.String())
})

// longContextMessageText is deterministic and distinct per message so the body
// is not one repeated block that a prefix cache could answer for free. The lines
// are shaped like agent tool output (timestamps, hex ids, key=value fields) so the
// token density matches real long-context traffic instead of prose.
func longContextMessageText(index int) string {
	var text strings.Builder
	text.Grow(longContextMessageBytes + 256)
	for line := 0; text.Len() < longContextMessageBytes; line++ {
		fmt.Fprintf(&text, "[%06d] %04d-%02d-%02dT%02d:%02d:%02dZ tool=search ok=1 ms=%d id=%08x q=\"model=gpt-5&n=8&i=%d\" cache=miss tok=%d\n",
			index*1000+line, 2026, 12, line%28+1, line%24, line*7%60, line*11%60, line*13+7, index*7919+line*104729, line, 15000+line*37)
	}
	return text.String()
}

// longContextPromptText is the exact user/assistant text the tokenizer sees for
// the giant fixture, joined the way the relay's text collection joins segments.
func longContextPromptText() string {
	var text strings.Builder
	text.Grow(longContextGiantMessageCount * (longContextMessageBytes + 1))
	for index := range longContextGiantMessageCount {
		text.WriteString(longContextMessageText(index))
		text.WriteByte('\n')
	}
	return text.String()
}

// TestLongContextAdmissionFixtureIsRealistic records the measured fixture facts
// and fails if the fixture stops being a real large request.
func TestLongContextAdmissionFixtureIsRealistic(t *testing.T) {
	giant := longContextGiantBody()
	require.GreaterOrEqual(t, len(giant), longContextGiantBodyTargetBytes)
	require.Less(t, len(giant), longContextGiantBodyTargetBytes+256*1024)

	var decoded struct {
		Model    string `json:"model"`
		Messages []struct {
			Role    string `json:"role"`
			Content string `json:"content"`
		} `json:"messages"`
	}
	require.NoError(t, common.Unmarshal(giant, &decoded))
	require.Len(t, decoded.Messages, longContextGiantMessageCount)
	require.Equal(t, longContextModel, decoded.Model)
	require.GreaterOrEqual(t, len(decoded.Messages[0].Content), longContextMessageBytes)

	promptText := longContextPromptText()
	measuredTokens := tokenkit.Count(longContextModel, promptText)
	t.Logf("giant fixture: body=%d bytes, prompt text=%d bytes, measured prompt tokens=%d, messages=%d",
		len(giant), len(promptText), measuredTokens, len(decoded.Messages))
	// The long-context diagnosis is about 600k-900k-token agent requests.
	// These bounds only guard against the fixture drifting out of that order of
	// magnitude; the logged number above is the measured value.
	assert.GreaterOrEqual(t, measuredTokens, 600_000, "fixture must reach the 600k-token long-context range")
	assert.LessOrEqual(t, measuredTokens, 1_500_000, "fixture must stay in the long-context range")

	short := []byte(longContextShortBody)
	require.Less(t, len(short), 256)
	assert.Less(t, tokenkit.Count("gpt-5-mini", "ping"), 16)
}

// newAdmissionBenchmarkEngine builds the real middleware chain: admission
// followed by a handler that consumes the body, like the relay does. The
// performance-monitor config is saved and restored, and the setup proves the
// request actually reaches the handler with 200, so another test's global state
// cannot silently turn the benchmark into a rejection or a disabled path.
func newAdmissionBenchmarkEngine(b *testing.B) *gin.Engine {
	b.Helper()
	previous := common.GetPerformanceMonitorConfig()
	common.SetPerformanceMonitorConfig(common.PerformanceMonitorConfig{
		Enabled: true, CPUThreshold: 90, MemoryThreshold: 90, DiskThreshold: 95,
	})
	previousOverload := systemOverload
	systemOverload = func() *common.SystemOverload {
		return &common.SystemOverload{Code: "system_cpu_overloaded", Resource: "cpu", Usage: 99, Threshold: 90}
	}
	b.Cleanup(func() {
		systemOverload = previousOverload
		common.SetPerformanceMonitorConfig(previous)
	})

	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.Use(SystemPerformanceCheck())
	engine.POST("/v1/chat/completions", func(c *gin.Context) {
		_, _ = io.Copy(io.Discard, c.Request.Body)
		c.Status(http.StatusOK)
	})

	warmup := serveAdmissionBenchmark(engine, []byte(longContextShortBody), int64(len(longContextShortBody)), nil)
	if warmup.Code != http.StatusOK {
		b.Fatalf("overloaded CPU path must admit a short request: status %d body %s", warmup.Code, warmup.Body.String())
	}
	giant := serveAdmissionBenchmark(engine, longContextGiantBody(), int64(len(longContextGiantBody())), nil)
	if giant.Code != http.StatusServiceUnavailable {
		b.Fatalf("overloaded CPU path must reject a giant request: status %d body %s", giant.Code, giant.Body.String())
	}
	return engine
}

// serveAdmissionBenchmark sends one request. A negative contentLength models a
// client that sent no Content-Length (chunked), where the body still has to be
// read to learn its size.
func serveAdmissionBenchmark(engine *gin.Engine, body []byte, contentLength int64, ctx context.Context) *httptest.ResponseRecorder {
	request := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(body))
	if contentLength >= 0 {
		request.ContentLength = contentLength
	} else {
		request.ContentLength = -1
		request.TransferEncoding = []string{"chunked"}
	}
	if ctx != nil {
		request = request.WithContext(ctx)
	}
	response := httptest.NewRecorder()
	engine.ServeHTTP(response, request)
	return response
}

func BenchmarkLongContextAdmissionShortRequest(b *testing.B) {
	engine := newAdmissionBenchmarkEngine(b)
	body := []byte(longContextShortBody)
	b.ReportAllocs()
	b.SetBytes(int64(len(body)))
	b.ResetTimer()
	for range b.N {
		serveAdmissionBenchmark(engine, body, int64(len(body)), nil)
	}
}

func BenchmarkLongContextAdmissionGiantRequest(b *testing.B) {
	engine := newAdmissionBenchmarkEngine(b)
	body := longContextGiantBody()
	b.ReportAllocs()
	b.SetBytes(int64(len(body)))
	b.ResetTimer()
	for range b.N {
		serveAdmissionBenchmark(engine, body, int64(len(body)), nil)
	}
}

// BenchmarkLongContextAdmissionGiantUnknownLength measures the same giant body
// without a Content-Length, so a size-aware admission change cannot rely on the
// header alone.
func BenchmarkLongContextAdmissionGiantUnknownLength(b *testing.B) {
	engine := newAdmissionBenchmarkEngine(b)
	body := longContextGiantBody()
	b.ReportAllocs()
	b.SetBytes(int64(len(body)))
	b.ResetTimer()
	for range b.N {
		serveAdmissionBenchmark(engine, body, -1, nil)
	}
}

// BenchmarkLongContextAdmissionMixed alternates short and giant requests so a
// size-aware change cannot claim an improvement measured only on short traffic.
func BenchmarkLongContextAdmissionMixed(b *testing.B) {
	engine := newAdmissionBenchmarkEngine(b)
	short := []byte(longContextShortBody)
	giant := longContextGiantBody()
	b.ReportAllocs()
	b.ResetTimer()
	for index := range b.N {
		body := giant
		if index%2 == 0 {
			body = short
		}
		serveAdmissionBenchmark(engine, body, int64(len(body)), nil)
	}
}

// BenchmarkLongContextAdmissionCanceled measures admission for a client that
// disconnected before the middleware ran.
func BenchmarkLongContextAdmissionCanceled(b *testing.B) {
	engine := newAdmissionBenchmarkEngine(b)
	short := []byte(longContextShortBody)
	giant := longContextGiantBody()
	b.ReportAllocs()
	b.ResetTimer()
	for index := range b.N {
		body := short
		if index%2 == 1 {
			body = giant
		}
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		serveAdmissionBenchmark(engine, body, int64(len(body)), ctx)
	}
}
