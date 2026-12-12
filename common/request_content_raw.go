package common

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"strings"

	"github.com/MoeForge/moego/ojson"
	"github.com/gin-gonic/gin"
)

// rawCaptureSessionFields are the client-supplied top-level identifiers that
// name a conversation. They are read as scalars from the exact body bytes; they
// are never derived from a decoded prompt or from a client-provided ref.
var rawCaptureSessionFields = []string{"previous_response_id", "prompt_cache_key", "session_id", "conversation_id"}

// rawCaptureTokenID returns the authenticated token id of this request. The
// value is written by TokenAuth before RequestLogDiagnostics runs and before any
// body is read, so it is available at capture time. It is server-derived identity,
// never a client-supplied field.
func rawCaptureTokenID(c *gin.Context) int {
	if c == nil {
		return 0
	}
	return c.GetInt("token_id")
}

// captureRequestContentRaw describes the exact original body for the R10 store.
//
// The description is built from the shared message scan, so it costs no second
// pass: every segment address, per-message digest, role, canonical flag and span
// is already part of the scan R9 conversion consumes. It does not decode the
// prompt into `any` and re-marshal it, because a re-marshal would not be the
// client's bytes and the store's contract is byte-exact reconstruction.
func captureRequestContentRaw(c *gin.Context, storage BodyStorage, snapshot *RequestContentSnapshot) {
	if c == nil || storage == nil || snapshot == nil || snapshot.UserID <= 0 {
		return
	}
	size := storage.Size()
	if size <= 0 || size > RequestContentMaxMaxBytes {
		return
	}
	scan, err := GetRequestMessageScan(c, nil)
	if err != nil {
		// A body this package cannot describe is left without raw metadata;
		// the projection capture still reports its own status.
		return
	}
	digest, err := bodySHA256(storage)
	if err != nil {
		return
	}
	// Role, canonical flag and the exact span are carried per segment so the
	// store can rebuild the ordered message list without re-scanning the body and
	// without guessing which messages were canonicalized.
	segments := make([]RequestContentSegment, 0, len(scan.Segments))
	for _, segment := range scan.Segments {
		segments = append(segments, RequestContentSegment{
			Index:       segment.Index,
			Start:       segment.Start,
			End:         segment.End,
			Role:        segment.Role,
			RawSHA256:   hex.EncodeToString(segment.RawSHA256[:]),
			CanonSHA256: hex.EncodeToString(segment.CanonSHA256[:]),
			Canonical:   segment.Canonical,
		})
	}
	raw := &RequestContentRaw{
		Ref:          snapshot.Ref,
		RequestID:    snapshot.RequestID,
		UserID:       snapshot.UserID,
		TokenID:      rawCaptureTokenID(c),
		CreatedAt:    snapshot.CreatedAt,
		TotalBytes:   size,
		SHA256:       digest,
		Container:    scan.Container,
		Kind:         uint8(scan.ContainerKind),
		Segments:     segments,
		PrefixDigest: rawPrefixDigest(segments),
	}
	applyRawCaptureSessionFields(c, storage, raw)
	lease, err := storage.NewReader()
	if err != nil {
		return
	}
	raw.Source = &RequestContentRawSource{Size: size, Reader: lease}
	snapshot.Raw = raw
}

// bodySHA256 hashes the exact stored bytes. A memory body is hashed in place
// with no copy; a disk body streams through its own lease, so a multi-megabyte
// body never has to be allocated whole.
func bodySHA256(storage BodyStorage) (string, error) {
	if memory, ok := storage.(*memoryStorage); ok {
		sum := sha256.Sum256(memory.data)
		return hex.EncodeToString(sum[:]), nil
	}
	reader, err := storage.NewReader()
	if err != nil {
		return "", err
	}
	defer reader.Close()
	hasher := sha256.New()
	if _, err := io.Copy(hasher, reader); err != nil {
		return "", err
	}
	return hex.EncodeToString(hasher.Sum(nil)), nil
}

// applyRawCaptureSessionFields reads the conversation identifiers from the body
// as bounded scalar fields. A disk body is read through a window by
// ReadBodyJSONFields, never through a whole-body copy. The prompt cache key wins
// over transport headers, followed by the legacy body session identifiers.
func applyRawCaptureSessionFields(c *gin.Context, storage BodyStorage, raw *RequestContentRaw) {
	var values [4]string
	fields, err := ReadBodyJSONFields(storage, rawCaptureSessionFields...)
	if err == nil {
		for index, field := range fields {
			if !field.Exists() || field.Type != ojson.String {
				continue
			}
			if value, valid := validRawCaptureSessionID(field.Str); valid {
				values[index] = value
			}
		}
	}
	raw.PreviousResponseID = values[0]
	raw.ExplicitSessionKey = values[1]
	if raw.ExplicitSessionKey == "" && c != nil {
		// HTTP field names are case-insensitive: X-Session-ID and X-Session-Id
		// name the same header and need no separate lookup.
		for _, header := range []string{"X-Session-Id", "Session-Id"} {
			if value, valid := validRawCaptureSessionID(c.GetHeader(header)); valid {
				raw.ExplicitSessionKey = value
				break
			}
		}
	}
	for _, value := range values[2:] {
		if raw.ExplicitSessionKey == "" && value != "" {
			raw.ExplicitSessionKey = value
		}
	}
}

// validRawCaptureSessionID matches the relational session binding's input
// contract without a common -> model dependency. Reject oversized identifiers
// instead of truncating them into a different session; model revalidates them.
func validRawCaptureSessionID(value string) (string, bool) {
	value = strings.TrimSpace(value)
	if value == "" || len(value) > 191 {
		return "", false
	}
	for _, character := range value {
		if character < 0x20 || character == 0x7f {
			return "", false
		}
	}
	return value, true
}

// rawPrefixDigest hashes the ordered segment digests. It is the index R10 uses
// to select prefix candidates without reading any stored body.
func rawPrefixDigest(segments []RequestContentSegment) string {
	if len(segments) == 0 {
		return ""
	}
	hasher := sha256.New()
	for _, segment := range segments {
		hasher.Write([]byte(segment.RawSHA256))
		hasher.Write([]byte{0})
	}
	return hex.EncodeToString(hasher.Sum(nil))
}
