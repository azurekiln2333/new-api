package accountpool

import (
	"bufio"
	"bytes"
	"errors"
	"io"
	"net/http"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/types"
)

var errResponseBody = errors.New("account pool response could not be sanitized")

// sanitizeResponse keeps the native response/usage handlers behind one body
// boundary, before their raw debug and error paths. The immutable source
// credential sanitizes replies even after a manual Account change; response
// processing must not revalidate authorization or acquire another lease.
func sanitizeResponse(resp *http.Response, info *relaycommon.RelayInfo, provider relaycommon.AccountPoolCredential) (*http.Response, *sanitizedResponseBody, error) {
	if resp == nil || resp.Body == nil || info == nil || provider == nil ||
		reflect.ValueOf(provider).Kind() == reflect.Pointer && reflect.ValueOf(provider).IsNil() {
		if resp != nil && resp.Body != nil {
			_ = resp.Body.Close()
		}
		return nil, nil, errResponseBody
	}

	body := &sanitizedResponseBody{upstream: resp.Body, provider: provider}
	contentType, _, _ := strings.Cut(resp.Header.Get("Content-Type"), ";")
	if info.IsStream || strings.EqualFold(strings.TrimSpace(contentType), "text/event-stream") {
		info.IsStream = true
		body.stream = bufio.NewReaderSize(resp.Body, helper.InitialScannerBufferSize)
		body.maxLineBytes = helper.DefaultMaxScannerBufferSize
		if constant.StreamScannerMaxBufferMB > 0 {
			body.maxLineBytes = constant.StreamScannerMaxBufferMB << 20
		}
	}

	response := *resp
	response.Body = body
	response.ContentLength = -1
	response.Header = resp.Header.Clone()
	for name := range response.Header {
		if strings.EqualFold(name, "Content-Length") {
			delete(response.Header, name)
		}
	}
	return &response, body, nil
}

type sanitizedResponseBody struct {
	upstream     io.ReadCloser
	provider     relaycommon.AccountPoolCredential
	stream       *bufio.Reader
	maxLineBytes int
	pending      []byte
	terminal     error
	failed       atomic.Bool
	closed       atomic.Bool
	closeOnce    sync.Once
	closeErr     error
}

func (b *sanitizedResponseBody) responseError(info *relaycommon.RelayInfo, apiErr *types.NewAPIError) *types.NewAPIError {
	if !b.failed.Load() {
		return apiErr
	}
	// Native scanners retain read errors without always returning them. Never
	// let a sanitizer failure become a successful zero-usage response.
	failure := types.NewError(errResponseBody, types.ErrorCodeBadResponseBody, types.ErrOptionWithSkipRetry())
	if info.StreamStatus != nil {
		info.StreamStatus.MarkFailed(string(failure.GetErrorCode()), string(failure.GetErrorType()), failure.StatusCode)
	}
	return failure
}

func (b *sanitizedResponseBody) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if len(b.pending) == 0 {
		if b.terminal != nil {
			return 0, b.terminal
		}
		var err error
		if b.stream != nil {
			b.pending, err = b.readStreamLine()
		} else {
			// Read and sanitize the complete JSON exactly once, on first use.
			b.terminal = io.EOF
			var raw []byte
			raw, err = io.ReadAll(b.upstream)
			if err == nil {
				b.pending, err = b.sanitizedJSON(raw)
			}
		}
		if err != nil {
			b.pending = nil
			b.terminal = io.EOF
			if err != io.EOF {
				if !b.closed.Load() {
					b.failed.Store(true)
				}
				b.terminal = errResponseBody
			}
			return 0, b.terminal
		}
	}
	n := copy(p, b.pending)
	b.pending = b.pending[n:]
	if len(b.pending) == 0 {
		b.pending = nil
		return n, b.terminal
	}
	return n, nil
}

func (b *sanitizedResponseBody) sanitizedJSON(raw []byte) ([]byte, error) {
	// RawMessage validates syntax without converting numeric usage facts.
	// Never let malformed input or sanitizer output reach legacy error logs.
	var document common.RawMessage
	if common.UnmarshalNoCopy(raw, &document) != nil {
		b.failed.Store(true)
		return nil, errResponseBody
	}
	clean, err := b.provider.SanitizeResponseJSON(raw)
	if err != nil || common.UnmarshalNoCopy(clean, &document) != nil {
		b.failed.Store(true)
		return nil, errResponseBody
	}
	return clean, nil
}

func (b *sanitizedResponseBody) readStreamLine() ([]byte, error) {
	var line []byte
	for {
		fragment, err := b.stream.ReadSlice('\n')
		if len(fragment) > b.maxLineBytes-len(line) {
			b.failed.Store(true)
			return nil, errResponseBody
		}
		line = append(line, fragment...)
		if err == bufio.ErrBufferFull {
			continue
		}
		if err != nil && err != io.EOF {
			return nil, errResponseBody
		}
		if len(line) == 0 {
			return nil, io.EOF
		}
		if err == io.EOF {
			b.terminal = io.EOF
		}
		break
	}

	content := bytes.TrimSuffix(line, []byte("\n"))
	content = bytes.TrimSuffix(content, []byte("\r"))
	data, ok := bytes.CutPrefix(content, []byte("data:"))
	if !ok {
		// Preserve native event/comment/blank framing, but never pass an
		// unexpected JSON/plaintext line to the scanner's raw debug logging.
		if len(content) == 0 || content[0] == ':' || bytes.Equal(bytes.TrimSpace(content), []byte("[DONE]")) ||
			bytes.HasPrefix(content, []byte("event:")) || bytes.HasPrefix(content, []byte("id:")) || bytes.HasPrefix(content, []byte("retry:")) {
			return line, nil
		}
		b.failed.Store(true)
		return nil, errResponseBody
	}
	payload := bytes.TrimSpace(data)
	if len(payload) == 0 || bytes.Equal(payload, []byte("[DONE]")) {
		return line, nil
	}
	clean, err := b.sanitizedJSON(payload)
	if err != nil || bytes.ContainsAny(clean, "\r\n") {
		b.failed.Store(true)
		return nil, errResponseBody
	}
	if len(clean) > b.maxLineBytes-(len(line)-len(payload)) {
		b.failed.Store(true)
		return nil, errResponseBody
	}
	if bytes.Equal(clean, payload) {
		return line, nil
	}
	start := len("data:") + bytes.Index(data, payload)
	result := make([]byte, 0, len(line)-len(payload)+len(clean))
	result = append(result, line[:start]...)
	result = append(result, clean...)
	result = append(result, line[start+len(payload):]...)
	return result, nil
}

func (b *sanitizedResponseBody) Close() error {
	b.closeOnce.Do(func() {
		b.closed.Store(true)
		if b.upstream.Close() != nil {
			b.closeErr = errResponseBody
		}
	})
	return b.closeErr
}
