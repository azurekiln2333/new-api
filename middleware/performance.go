package middleware

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
)

// admissionGiantRequestBytes is the body size at which a request counts as a
// giant long-context request for admission purposes. Under CPU pressure those
// are the requests that can be deferred, while short interactive requests and
// already-running streams keep the node responsive.
const admissionGiantRequestBytes int64 = 256 << 10

// systemOverload is a test seam: production reads the process-wide monitor,
// while tests need to drive a specific overload state without touching cgroup
// files or waiting for three consecutive five-second samples.
var systemOverload = func() *common.SystemOverload {
	return common.CheckSystemOverload(common.GetSystemStatus(), common.GetPerformanceMonitorConfig(), time.Now())
}

// SystemPerformanceCheck 检查系统性能中间件。
//
// 非 CPU 过载（内存、磁盘）保持原有契约：任何请求都被拒绝。
// CPU 过载时按请求体大小准入：短请求与正在运行的流继续服务，只有新的超大
// 请求被拒绝，避免长上下文请求把整个网关在 90% 上锁死。
func SystemPerformanceCheck() gin.HandlerFunc {
	return func(c *gin.Context) {
		overload := systemOverload()
		if overload == nil {
			c.Next()
			return
		}

		if overload.Resource == "cpu" {
			// 只有 CPU 压力才有大小准入；其余资源仍整体熔断。
			decompressed, _ := c.Request.Context().Value(requestDecompressedContextKey{}).(bool)
			giant, err := isGiantRequestBody(c.Request, decompressed)
			if err != nil {
				// 无法确定大小时按超大请求处理：未知 Content-Length 不能成为
				// 绕过准入的通道。
				giant = true
			}
			if !giant {
				c.Next()
				return
			}
			c.Set("performance_admission", "giant_request")
		}

		abortForOverload(c, overload)
	}
}

// SystemPerformanceCheckNoBody protects operations that ignore request bodies.
// They retain priority under CPU pressure, while memory/disk breakers still
// reject them. Never inspect an attached body on these public operations.
func SystemPerformanceCheckNoBody() gin.HandlerFunc {
	return func(c *gin.Context) {
		overload := systemOverload()
		if overload == nil || overload.Resource == "cpu" {
			c.Next()
			return
		}
		abortForOverload(c, overload)
	}
}

// isGiantRequestBody reports whether the request body is at least
// admissionGiantRequestBytes. A known Content-Length is trusted for that
// decision only when the body was not decompressed; after
// DecompressRequestMiddleware replaced the body with a gzip/br/zstd decoder,
// ContentLength still describes the compressed bytes and would let a 2.5 MB
// compressed request slip under the threshold. An unknown, absent or
// decompressed length is measured by reading up to admissionGiantRequestBytes
// bytes, and a short body is then replayed to the relay from the bytes already
// read. Both paths use the same boundary: a body of exactly
// admissionGiantRequestBytes is giant.
func isGiantRequestBody(request *http.Request, decompressed bool) (bool, error) {
	if request == nil || request.Body == nil || request.Body == http.NoBody {
		return false, nil
	}
	if !decompressed && request.ContentLength > 0 {
		return request.ContentLength >= admissionGiantRequestBytes, nil
	}

	// Reading exactly the threshold is enough: io.CopyN returns nil only when it
	// copied the full limit, which means the body is at least that large. A
	// shorter body ends with io.EOF and is replayed unchanged.
	peeked := bytes.NewBuffer(make([]byte, 0, admissionPeekChunkBytes))
	_, err := io.CopyN(peeked, request.Body, admissionGiantRequestBytes)
	switch {
	case err == nil:
		return true, nil
	case errors.Is(err, io.EOF):
		request.Body = &peekedRequestBody{
			reader: io.MultiReader(bytes.NewReader(peeked.Bytes()), request.Body),
			closer: request.Body,
		}
		return false, nil
	default:
		return false, err
	}
}

// admissionPeekChunkBytes is the initial buffer for an unknown-length body.
const admissionPeekChunkBytes = 32 << 10

// peekedRequestBody replays the bytes consumed for the size decision and then
// continues from the original body, closing the original stream once.
type peekedRequestBody struct {
	reader io.Reader
	closer io.Closer
}

func (b *peekedRequestBody) Read(p []byte) (int, error) { return b.reader.Read(p) }

func (b *peekedRequestBody) Close() error { return b.closer.Close() }

// checkSystemPerformance 检查系统性能是否超过阈值
func checkSystemPerformance() *types.NewAPIError {
	// 过载标记在采样侧完成：CPU / 内存按容器 cgroup 配额计算，并要求连续多次
	// 超阈值；判定时再按当前阈值复核，并忽略过期采样。
	overload := systemOverload()
	if overload == nil {
		return nil
	}
	return types.NewErrorWithStatusCode(overload, types.ErrorCode(overload.Code), http.StatusServiceUnavailable)
}

// abortForOverload writes the protocol-appropriate overload error and stops the
// request.
func abortForOverload(c *gin.Context, overload *common.SystemOverload) {
	err := types.NewErrorWithStatusCode(overload, types.ErrorCode(overload.Code), http.StatusServiceUnavailable)
	if strings.HasPrefix(c.Request.URL.Path, "/v1/messages") {
		c.JSON(err.StatusCode, gin.H{
			"error": err.ToClaudeError(),
		})
	} else {
		c.JSON(err.StatusCode, gin.H{
			"error": err.ToOpenAIError(),
		})
	}
	c.Abort()
}
