package common

import (
	"bytes"
	"io"
	"sync"

	"github.com/gin-gonic/gin"
)

// RequestContentRawSource is the single owned lease to the original body used by
// the usage-store raw writer. Its Take closes that lease exactly once.

// EvidenceOriginalHandle is the opaque borrow of a request's evidence lease
// handed to callers outside the common package. A caller that outlives the
// request publishes it with PublishEvidenceOriginal.
type EvidenceOriginalHandle struct {
	source *requestContentRawSource
}

// requestContentRawSource is the independently readable lease over one
// immutable original body. It is captured once, on the first request body
// read, and outlives the request storage: for an in-memory body it keeps the
// shared immutable slice (zero copy), and for a disk body it pins one counted
// storage reader so the backing file survives request cleanup. Every open
// serves an independent cursor over that held copy with no further copy.
//
// The lease is reference counted: the request's capture holds one reference
// and each published table key holds another; the last release closes the
// pinned disk reader and lets cleanup remove the file.
type requestContentRawSource struct {
	mu       sync.Mutex
	data     []byte // in-memory body, zero-copy shared immutable slice
	disk     io.ReaderAt
	unpin    func()
	size     int64
	refs     int
	released bool
}

func newRequestContentRawSource(storage BodyStorage) *requestContentRawSource {
	if storage == nil {
		return nil
	}
	size := storage.Size()
	if size <= 0 {
		return nil
	}
	source := &requestContentRawSource{size: size, refs: 1}
	if storage.IsDisk() {
		pinner, ok := storage.(interface {
			PinReader() (io.ReaderAt, func(), error)
		})
		if !ok {
			return nil
		}
		readerAt, unpin, err := pinner.PinReader()
		if err != nil {
			return nil
		}
		source.disk = readerAt
		source.unpin = unpin
		return source
	}
	data, err := storage.Bytes()
	if err != nil {
		return nil
	}
	source.data = data[:len(data):len(data)]
	return source
}

func (s *requestContentRawSource) retain() {
	if s == nil {
		return
	}
	s.mu.Lock()
	if !s.released {
		s.refs++
	}
	s.mu.Unlock()
}

// open returns a fresh independent reader over the retained body, or nil when
// the lease was released.
func (s *requestContentRawSource) open() io.ReadCloser {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.released {
		return nil
	}
	if s.data != nil {
		return io.NopCloser(bytes.NewReader(s.data))
	}
	if s.disk != nil {
		return io.NopCloser(io.NewSectionReader(s.disk, 0, s.size))
	}
	return nil
}

// release drops one reference. The last reference closes the pinned disk
// reader and lets cleanup remove the file.
func (s *requestContentRawSource) release() {
	if s == nil {
		return
	}
	s.mu.Lock()
	if s.released {
		s.mu.Unlock()
		return
	}
	s.refs--
	if s.refs > 0 {
		s.mu.Unlock()
		return
	}
	s.released = true
	unpin := s.unpin
	s.unpin = nil
	s.disk = nil
	s.data = nil
	s.mu.Unlock()
	if unpin != nil {
		unpin()
	}
}

// evidenceOriginal is the table entry of one retained original body lease.
type evidenceOriginal struct {
	source *requestContentRawSource
	size   int64
}

// evidenceOriginals holds the original-body leases of requests currently in
// flight, keyed by request ID. A lease is retained on the first body read
// (before any plugin or override rewrites the body) and released when the
// request ends, after any detached draft has either run or handed off.
var evidenceOriginals sync.Map

// StoreEvidenceOriginal publishes a lease for one request ID. The table takes
// its own reference; a previous lease under the same ID is released.
func StoreEvidenceOriginal(requestID string, source *requestContentRawSource) {
	if requestID == "" || source == nil {
		return
	}
	source.retain()
	if previous, loaded := evidenceOriginals.Swap(requestID, &evidenceOriginal{source: source, size: source.size}); loaded {
		if old, ok := previous.(*evidenceOriginal); ok && old != nil && old.source != nil {
			old.source.release()
		}
	}
}

// StoreEvidenceOriginalBytes stores an in-memory copy of one request's
// original body for independent interception evidence. It is a test and
// backfill helper; live requests retain a storage lease instead.
func StoreEvidenceOriginalBytes(requestID string, body []byte) {
	if requestID == "" || len(body) == 0 {
		return
	}
	StoreEvidenceOriginal(requestID, newRequestContentRawSource(memoryStorageForEvidence(body)))
}

// memoryStorageForEvidence builds an in-memory body storage without counting
// it against the live request body budget.
func memoryStorageForEvidence(data []byte) BodyStorage {
	return &memoryStorage{data: data, reader: bytes.NewReader(data), size: int64(len(data))}
}

// EvidenceOriginal returns a fresh reader over the retained original body and
// its length, or nil when no original is retained for the request. Each call
// opens an independent descriptor; bytes are read only now.
func EvidenceOriginal(requestID string) (io.ReadCloser, int64) {
	if requestID == "" {
		return nil, 0
	}
	value, ok := evidenceOriginals.Load(requestID)
	if !ok {
		return nil, 0
	}
	original, ok := value.(*evidenceOriginal)
	if !ok || original == nil || original.source == nil {
		return nil, 0
	}
	reader := original.source.open()
	if reader == nil {
		return nil, 0
	}
	return reader, original.size
}

// DropEvidenceOriginal releases the table's reference for one request ID.
func DropEvidenceOriginal(requestID string) {
	if requestID == "" {
		return
	}
	value, ok := evidenceOriginals.LoadAndDelete(requestID)
	if !ok {
		return
	}
	if original, ok := value.(*evidenceOriginal); ok && original != nil && original.source != nil {
		original.source.release()
	}
}

func retainEvidenceOriginalLocked(state *requestContentCapture, storage BodyStorage) {
	if state == nil || storage == nil || state.original != nil {
		return
	}
	size := storage.Size()
	if size <= 0 || size > RequestContentMaxMaxBytes {
		return
	}
	source := newRequestContentRawSource(storage)
	if source == nil {
		return
	}
	state.original = source
	state.origin = storage
	StoreEvidenceOriginal(state.snapshot.RequestID, state.original)
}

// RetainEvidenceOriginal keeps a lease over the original body storage for the
// request's evidence reader. It is idempotent: only the first installed
// storage is retained. No bytes are copied.
func RetainEvidenceOriginal(c *gin.Context, storage BodyStorage) {
	state, ok := requestContentState(c)
	if !ok || storage == nil {
		return
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	retainEvidenceOriginalLocked(state, storage)
}

// EvidenceOriginalSource returns the request's evidence lease, or nil when no
// original body is retained for it. The returned lease is borrowed; callers
// that outlive the request must publish it (for example PublishEvidenceOriginal).
func EvidenceOriginalSource(c *gin.Context) *requestContentRawSource {
	state, ok := requestContentState(c)
	if !ok {
		return nil
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	return state.original
}

// EvidenceOriginalLease exposes the request's evidence lease as an opaque
// handle. The handle borrows the request's reference; a caller that outlives
// the request publishes it with PublishEvidenceOriginal, which takes its own
// table reference.
func EvidenceOriginalLease(c *gin.Context) *EvidenceOriginalHandle {
	source := EvidenceOriginalSource(c)
	if source == nil {
		return nil
	}
	return &EvidenceOriginalHandle{source: source}
}

// ReleaseEvidenceOriginal releases the request's own evidence lease when the
// request ends. A lease that was published under another key keeps living
// until that key is dropped.
func ReleaseEvidenceOriginal(c *gin.Context) {
	state, ok := requestContentState(c)
	if !ok {
		return
	}
	state.mu.Lock()
	original := state.original
	state.original = nil
	state.origin = nil
	state.mu.Unlock()
	if original != nil {
		original.release()
	}
}

// RetainEvidenceOriginalHandle takes one independent reference for a caller
// that outlives the request, for example a WebSocket turn holder.
func (h *EvidenceOriginalHandle) Retain() {
	if h == nil || h.source == nil {
		return
	}
	h.source.retain()
}

// Release drops the caller's own reference taken by Retain.
func (h *EvidenceOriginalHandle) Release() {
	if h == nil || h.source == nil {
		return
	}
	h.source.release()
}

// PublishEvidenceOriginal shares the request's own evidence lease under a new
// key (for example a WebSocket turn's request ID) so a caller that outlives
// the request can read the original bytes under that key. Each published key
// holds its own reference and releases it through DropEvidenceOriginal.
func PublishEvidenceOriginal(requestID string, handle *EvidenceOriginalHandle) {
	if requestID == "" || handle == nil || handle.source == nil {
		return
	}
	StoreEvidenceOriginal(requestID, handle.source)
}
