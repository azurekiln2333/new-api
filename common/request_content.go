package common

import (
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/constant"
	"github.com/gin-gonic/gin"
)

const (
	requestContentContextKey  = "request_content_snapshot"
	requestContentEnabledEnv  = "REQUEST_CONTENT_LOG_ENABLED"
	requestContentMaxBytesEnv = "REQUEST_CONTENT_LOG_MAX_BYTES"

	RequestContentDefaultMaxBytes = 262144
	RequestContentMinMaxBytes     = 256
	RequestContentMaxMaxBytes     = 128 << 20

	RequestContentStatusRecorded    = "recorded"
	RequestContentStatusTruncated   = "truncated"
	RequestContentStatusNoContent   = "no_content"
	RequestContentStatusUnsupported = "unsupported"
	RequestContentStatusInvalid     = "invalid"
	RequestContentStatusUnavailable = "unavailable"
	RequestContentStatusDisabled    = "disabled"
	RequestContentStatusStorageFail = "storage_failed"
)

// requestContentFields is the closed whitelist of client prompt fields. Media,
// headers, credentials and every other request member are never captured.
var requestContentFields = []string{"messages", "prompt", "input", "instructions", "system", "contents", "systemInstruction"}

// RequestContentSnapshot owns the selected original input fields. It must never
// be written to consume parameters, Other, audit events or process logs.
type RequestContentSnapshot struct {
	Ref            string             `json:"ref"`
	RequestID      string             `json:"request_id"`
	UserID         int                `json:"-"`
	TokenID        int                `json:"-"`
	SubmitNodeName string             `json:"submit_node_name"`
	CreatedAt      int64              `json:"-"`
	Status         string             `json:"status"`
	CapturedBytes  int                `json:"captured_bytes"`
	Truncated      bool               `json:"truncated"`
	Payload        RawMessage         `json:"-"`
	Raw            *RequestContentRaw `json:"-"`
}

// RequestContentMetadata is the only request-content value allowed in
// privileged log metadata; it never carries the payload.
type RequestContentMetadata struct {
	Ref           string `json:"ref,omitempty"`
	Status        string `json:"status"`
	CapturedBytes int    `json:"captured_bytes"`
	Truncated     bool   `json:"truncated"`
}

// RequestContentRaw is the immutable, Gin-free description of the original body.
// It never carries the payload; Source is the single owned lease to it.
type RequestContentRaw struct {
	Ref                string
	RequestID          string
	UserID             int
	TokenID            int
	CreatedAt          int64
	TotalBytes         int64
	SHA256             string
	PrefixDigest       string
	Container          string
	Kind               uint8
	Segments           []RequestContentSegment
	ExplicitSessionKey string
	PreviousResponseID string
	Source             *RequestContentRawSource
}

// RequestContentSegment is one prompt item addressed by exact byte range.
type RequestContentSegment struct {
	Index       int
	Start, End  int
	Role        string
	RawSHA256   string
	CanonSHA256 string
	Canonical   bool
}

// RequestContentRawSource is the single owned lease to the original body. Take
// transfers it; Release closes a lease nobody took. Both are idempotent.
type RequestContentRawSource struct {
	Size   int64
	Reader io.ReadCloser

	mu   sync.Mutex
	took bool
}

// Take returns the lease once. A second call returns false.
func (s *RequestContentRawSource) Take() (io.ReadCloser, int64, bool) {
	if s == nil {
		return nil, 0, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.took || s.Reader == nil {
		return nil, 0, false
	}
	s.took = true
	return s.Reader, s.Size, true
}

// Release closes a lease that was never taken.
func (s *RequestContentRawSource) Release() {
	if s == nil {
		return
	}
	s.mu.Lock()
	reader := s.Reader
	if s.took {
		reader = nil
	}
	s.took = true
	s.mu.Unlock()
	if reader != nil {
		_ = reader.Close()
	}
}

func requestContentCaptureConfig() (enabled bool, maxBytes int) {
	enabled = true
	maxBytes = RequestContentDefaultMaxBytes
	OptionMapRWMutex.RLock()
	if value, exists := OptionMap["log_setting.request_content_enabled"]; exists {
		if parsed, err := strconv.ParseBool(value); err == nil {
			enabled = parsed
		}
	}
	if value, exists := OptionMap["log_setting.request_content_max_bytes"]; exists {
		if parsed, err := strconv.Atoi(value); err == nil {
			maxBytes = parsed
		}
	}
	OptionMapRWMutex.RUnlock()
	// Explicit process configuration wins over the persisted cluster default.
	if _, exists := os.LookupEnv(requestContentEnabledEnv); exists {
		enabled = GetEnvOrDefaultBool(requestContentEnabledEnv, enabled)
	}
	if _, exists := os.LookupEnv(requestContentMaxBytesEnv); exists {
		maxBytes = GetEnvOrDefault(requestContentMaxBytesEnv, maxBytes)
	}
	if maxBytes < RequestContentMinMaxBytes {
		maxBytes = RequestContentMinMaxBytes
	}
	// Do not permit a capture larger than the server's request-body bound.
	upper := RequestContentMaxMaxBytes
	if mb := constant.MaxRequestBodyMB; mb > 0 && mb < upper>>20 {
		upper = mb << 20
	}
	return enabled, min(maxBytes, upper)
}

// RequestContentCaptureSettings is root-visible operational metadata, not a
// payload. It makes local environment overrides honest in the settings UI.
func RequestContentCaptureSettings() (enabled bool, maxBytes int, enabledOverride bool, maxBytesOverride bool) {
	enabled, maxBytes = requestContentCaptureConfig()
	_, enabledOverride = os.LookupEnv(requestContentEnabledEnv)
	_, maxBytesOverride = os.LookupEnv(requestContentMaxBytesEnv)
	return
}

type requestContentCapture struct {
	mu       sync.Mutex
	snapshot RequestContentSnapshot
	captured bool
	enabled  bool
	maxBytes int
	// original leases the request's first installed body storage for
	// independent interception evidence. It keeps a reopenable descriptor,
	// not a heap copy: the bytes are read only when a decision needs them.
	original *requestContentRawSource
	origin   BodyStorage
}

// BeginRequestContentCapture marks an authenticated inference request before any
// protocol preparation, plugin or parameter override can rewrite its body. It
// returns true only for the middleware that owns this capture's lifetime.
func BeginRequestContentCapture(c *gin.Context) bool {
	if c == nil || c.Request == nil || IsSiteReview(c) || c.Request.Method != http.MethodPost || c.GetInt("id") <= 0 {
		return false
	}
	if _, exists := c.Get(requestContentContextKey); exists {
		return false
	}
	if c.GetString(RequestIdKey) == "" {
		c.Set(RequestIdKey, NewRequestId())
	}
	enabled, maxBytes := requestContentCaptureConfig()
	status := RequestContentStatusUnavailable
	if !enabled {
		status = RequestContentStatusDisabled
	}
	c.Set(requestContentContextKey, &requestContentCapture{
		snapshot: RequestContentSnapshot{
			Ref: GetUUID(), RequestID: c.GetString(RequestIdKey), UserID: c.GetInt("id"),
			// The authenticated token identity is captured here, before any body
			// read, so the raw store never has to recover it later and can never
			// attribute a body to the wrong token.
			TokenID:        c.GetInt("token_id"),
			SubmitNodeName: NodeName, CreatedAt: GetTimestamp(), Status: status,
		},
		enabled: enabled, maxBytes: maxBytes,
		captured: !enabled,
	})
	return true
}

// BeginEvidenceOriginalCapture marks an authenticated inference request so its
// first installed body storage can be re-read for independent interception
// evidence. No copy is made here; the caller reads the retained storage only
// when a decision needs evidence. Usage-log switches and detail limits do not
// govern the lease, and RequestContent reports nothing for the request.
func BeginEvidenceOriginalCapture(c *gin.Context) bool {
	if c == nil || c.Request == nil || IsSiteReview(c) || c.Request.Method != http.MethodPost || c.GetInt("id") <= 0 {
		return false
	}
	if _, exists := c.Get(requestContentContextKey); exists {
		return false
	}
	if c.GetString(RequestIdKey) == "" {
		c.Set(RequestIdKey, NewRequestId())
	}
	c.Set(requestContentContextKey, &requestContentCapture{
		enabled: false, captured: true,
		snapshot: RequestContentSnapshot{RequestID: c.GetString(RequestIdKey)},
	})
	return true
}

// RequestContent returns a detached, immutable snapshot. Payload owns its bytes.
func RequestContent(c *gin.Context) *RequestContentSnapshot {
	if c == nil || IsSiteReview(c) {
		return nil
	}
	state, ok := requestContentState(c)
	if !ok {
		return nil
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	if state.snapshot.Ref == "" {
		// Evidence-only capture has no usage-log snapshot to report.
		return nil
	}
	snapshot := state.snapshot
	snapshot.Payload = slices.Clone(snapshot.Payload)
	return &snapshot
}

// RequestContentRawSnapshot returns capture metadata and a detached raw
// descriptor without cloning the legacy Payload. Segments owns its slice;
// Source remains the same single-use lease, taken only by the raw writer.
func RequestContentRawSnapshot(c *gin.Context) *RequestContentSnapshot {
	if c == nil || IsSiteReview(c) {
		return nil
	}
	state, ok := requestContentState(c)
	if !ok {
		return nil
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	if state.snapshot.Ref == "" {
		return nil
	}
	snapshot := state.snapshot
	snapshot.Payload = nil
	if snapshot.Raw != nil {
		raw := *snapshot.Raw
		raw.Segments = slices.Clone(raw.Segments)
		snapshot.Raw = &raw
	}
	return &snapshot
}

// RestoreRequestContent installs a persisted submission snapshot on a later
// request/task operation. It never changes the executing node's identity.
func RestoreRequestContent(c *gin.Context, snapshot *RequestContentSnapshot) {
	if c == nil || snapshot == nil || snapshot.Ref == "" {
		return
	}
	_, maxBytes := requestContentCaptureConfig()
	restored := *snapshot
	restored.Payload = slices.Clone(snapshot.Payload)
	// Persisted token zero is the exact Playground/tokenless identity, not a
	// missing value to recover from an unrelated completion context.
	c.Set(requestContentContextKey, &requestContentCapture{
		snapshot: restored, enabled: true, maxBytes: maxBytes, captured: true,
	})
}

func requestContentState(c *gin.Context) (*requestContentCapture, bool) {
	value, exists := c.Get(requestContentContextKey)
	if !exists {
		return nil, false
	}
	state, ok := value.(*requestContentCapture)
	return state, ok
}

// captureRequestContent copies the whitelisted original fields out of the first
// body storage of this request. The caller may replace or close that storage;
// the snapshot keeps its own bytes.
func captureRequestContent(c *gin.Context, storage BodyStorage) {
	state, ok := requestContentState(c)
	if !ok {
		return
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	if state.original == nil {
		retainEvidenceOriginalLocked(state, storage)
	}
	if state.captured {
		return
	}
	state.captured = true
	if !state.enabled {
		state.snapshot.Status = RequestContentStatusDisabled
		return
	}
	state.snapshot.Status = RequestContentStatusInvalid
	reader, err := storage.NewReader()
	if err != nil {
		state.snapshot.Status = RequestContentStatusUnavailable
		return
	}
	defer reader.Close()
	mediaType, parameters, err := mime.ParseMediaType(c.GetHeader("Content-Type"))
	if err != nil {
		state.snapshot.Status = RequestContentStatusUnsupported
		return
	}
	if mediaType == "application/json" || strings.HasSuffix(mediaType, "+json") {
		kept := captureJSONRequestContent(reader, state)
		if kept || state.snapshot.Status == RequestContentStatusInvalid {
			// Readable invalid JSON still has raw evidence. The shared scan's
			// failure falls back to one exact body chunk, not partial spans.
			primeRequestMessageScan(c, storage)
			captureRequestContentRaw(c, storage, state.maxBytes, &state.snapshot)
		}
		return
	}
	fields := map[string]any{}
	switch {
	case mediaType == "multipart/form-data":
		parts := multipart.NewReader(reader, parameters["boundary"])
		for {
			part, partErr := parts.NextPart()
			if partErr == io.EOF {
				break
			}
			if partErr != nil {
				return
			}
			name := part.FormName()
			partType := part.Header.Get("Content-Type")
			if part.FileName() != "" || !slices.Contains(requestContentFields, name) || fields[name] != nil ||
				(partType != "" && !strings.EqualFold(strings.TrimSpace(strings.SplitN(partType, ";", 2)[0]), "text/plain")) {
				_ = part.Close()
				continue
			}
			text, readErr := io.ReadAll(io.LimitReader(part, int64(state.maxBytes)+1))
			_ = part.Close()
			if readErr != nil {
				return
			}
			if len(text) > state.maxBytes {
				state.snapshot.Truncated = true
				text = text[:state.maxBytes]
			}
			fields[name] = strings.ToValidUTF8(string(text), "")
		}
	default:
		state.snapshot.Status = RequestContentStatusUnsupported
		return
	}
	if len(fields) == 0 {
		state.snapshot.Status = RequestContentStatusNoContent
		return
	}
	finishRequestContentProjection(fields, state)
}

// requestContentReader distinguishes a storage read failure from a JSON parse
// failure, including when both report io.ErrUnexpectedEOF.
type requestContentReader struct {
	io.Reader
	err error
}

func (r *requestContentReader) Read(p []byte) (int, error) {
	n, err := r.Reader.Read(p)
	if err != nil && err != io.EOF {
		r.err = err
	}
	return n, err
}

// captureJSONRequestContent projects the whitelisted JSON fields into the
// snapshot and reports whether they became the stored projection. Invalid JSON
// keeps its invalid status; its caller separately preserves the original bytes.
func captureJSONRequestContent(reader io.Reader, state *requestContentCapture) bool {
	input := &requestContentReader{Reader: reader}
	var source io.Reader = input
	if seeker, ok := reader.(io.Seeker); ok {
		// Keep the decoder's bounded seekable-file path available.
		source = struct {
			*requestContentReader
			io.Seeker
		}{input, seeker}
	}
	// A typed projection skips unrelated top-level extensions and media without
	// copying them into the diagnostic snapshot.
	var original *struct {
		Messages          RawMessage `json:"messages"`
		Prompt            RawMessage `json:"prompt"`
		Input             RawMessage `json:"input"`
		Instructions      RawMessage `json:"instructions"`
		System            RawMessage `json:"system"`
		Contents          RawMessage `json:"contents"`
		SystemInstruction RawMessage `json:"systemInstruction"`
	}
	if err := DecodeJsonBody(source, &original); err != nil || original == nil {
		if input.err != nil {
			state.snapshot.Status = RequestContentStatusUnavailable
		}
		return false
	}
	fields := map[string]any{}
	selected := [7]RawMessage{original.Messages, original.Prompt, original.Input, original.Instructions, original.System, original.Contents, original.SystemInstruction}
	for i, raw := range selected {
		if len(raw) == 0 || GetJsonType(raw) == "null" {
			continue
		}
		var field any
		if Unmarshal(raw, &field) != nil {
			return false
		}
		fields[requestContentFields[i]] = field
	}
	if len(fields) == 0 {
		state.snapshot.Status = RequestContentStatusNoContent
		return false
	}
	return finishRequestContentProjection(fields, state)
}

// finishRequestContentProjection bounds and marshals the selected fields and
// reports whether they became the stored payload.
func finishRequestContentProjection(fields map[string]any, state *requestContentCapture) bool {
	// The budget includes JSON punctuation, escaped strings and field names. The
	// final check is authoritative even for heavily escaped values.
	budget := state.maxBytes - 2
	bounded := boundRequestContent(fields, &budget, 0, &state.snapshot.Truncated)
	payload, err := Marshal(bounded)
	if err != nil || len(payload) > state.maxBytes || GetJsonType(payload) != "object" {
		state.snapshot.Status = RequestContentStatusUnavailable
		return false
	}
	state.snapshot.Payload = payload
	state.snapshot.CapturedBytes = len(payload)
	state.snapshot.Status = RequestContentStatusRecorded
	if state.snapshot.Truncated {
		state.snapshot.Status = RequestContentStatusTruncated
	}
	return true
}

// ReleaseRequestContentRaw closes the raw content lease when the store never
// took it. The owner calls it at request end, alongside body cleanup, so a
// captured body that is not stored cannot hold a reader lease open.
func ReleaseRequestContentRaw(c *gin.Context) {
	state, ok := requestContentState(c)
	if !ok {
		return
	}
	state.mu.Lock()
	snapshot := state.snapshot.Raw
	state.snapshot.Raw = nil
	state.mu.Unlock()
	if snapshot != nil {
		snapshot.Source.Release()
	}
}

// boundRequestContent keeps prompt structure while removing inline media and
// credentials in structured members. Limits apply before persistence so the
// stored value always stays valid UTF-8 JSON.
func boundRequestContent(value any, budget *int, depth int, truncated *bool) any {
	if depth > 64 || *budget < 4 {
		*truncated = true
		return nil
	}
	switch item := value.(type) {
	case string:
		if prefix := strings.TrimSpace(item); len(prefix) >= 5 && strings.EqualFold(prefix[:5], "data:") {
			item = "[inline media omitted]"
		}
		if len(item) <= *budget {
			encoded, _ := Marshal(item)
			if len(encoded) <= *budget {
				*budget -= len(encoded)
				return item
			}
		}
		*truncated = true
		// Preserve the legacy search for malformed source strings: incomplete
		// byte sequences can become valid only after a later source byte.
		if !utf8.ValidString(item) {
			low, high := 0, min(len(item), *budget)
			for low < high {
				middle := low + (high-low+1)/2
				candidate := strings.ToValidUTF8(item[:middle], "")
				encoded, _ := Marshal(candidate)
				if len(encoded) <= *budget {
					low = middle
				} else {
					high = middle - 1
				}
			}
			item = strings.ToValidUTF8(item[:low], "")
			encoded, _ := Marshal(item)
			*budget -= len(encoded)
			return item
		}
		item = strings.ToValidUTF8(item[:min(len(item), *budget)], "")
		encoded, _ := Marshal(item)
		if len(encoded) <= *budget {
			*budget -= len(encoded)
			return item
		}
		// Read the active codec's encoding once instead of repeatedly encoding
		// large candidate prefixes. Keep whole runes, including escaped UTF-16
		// pairs, and reserve the closing quote in the same byte budget.
		encodedBytes, end := 1, 0
		for offset, character := range item {
			size := utf8.RuneLen(character)
			if encoded[encodedBytes] == '\\' {
				size = 2
				if encoded[encodedBytes+1] == 'u' {
					size = 6
					if character > 0xffff {
						size = 12
					}
				}
			}
			if encodedBytes+size+1 > *budget {
				break
			}
			encodedBytes += size
			end = offset + utf8.RuneLen(character)
		}
		*budget -= encodedBytes + 1
		return item[:end]
	case []any:
		result := make([]any, 0, min(len(item), 1024))
		*budget -= 2
		for index, element := range item {
			if index >= 1024 || *budget < 8 {
				*truncated = true
				break
			}
			*budget--
			result = append(result, boundRequestContent(element, budget, depth+1, truncated))
		}
		return result
	case map[string]any:
		result := make(map[string]any)
		*budget -= 2
		keys := make([]string, 0, len(item))
		for key := range item {
			keys = append(keys, key)
		}
		slices.Sort(keys)
		for index, key := range keys {
			lower := strings.ToLower(key)
			element := item[key]
			if depth > 0 {
				// Allow only text/message structure, never arbitrary nested
				// provider metadata, credential fields, or file contents.
				switch lower {
				case "role", "type", "name", "content", "parts", "text", "input_text", "output_text", "image_url", "audio_url", "source", "mime_type", "mimetype", "format", "detail", "inline_data", "inlinedata", "input_audio", "input_file":
				case "url":
					// A media URL can include a signed access credential. Plain
					// URLs in prompt strings are unaffected.
					if _, ok := element.(string); !ok {
						continue
					}
					url, _ := element.(string)
					if !strings.HasPrefix(strings.ToLower(strings.TrimSpace(url)), "data:") {
						element = "[media omitted]"
					}
				case "data", "b64_json", "base64", "file_data", "filedata", "file_url", "file_uri", "fileuri", "file_id", "filename", "audio", "image", "video", "document", "bytes", "bytesbase64encoded":
					element = "[media omitted]"
				default:
					continue
				}
			}
			keyJSON, _ := Marshal(key)
			if index >= 1024 || len(keyJSON)+8 > *budget {
				*truncated = true
				break
			}
			*budget -= len(keyJSON) + 2
			result[key] = boundRequestContent(element, budget, depth+1, truncated)
		}
		return result
	default:
		encoded, err := Marshal(item)
		if err != nil || len(encoded) > *budget {
			*truncated = true
			return nil
		}
		*budget -= len(encoded)
		return item
	}
}
