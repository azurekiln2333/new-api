package common

import (
	"errors"
	"io"
	"sync"
	"unsafe"

	"github.com/QuantumNous/new-api/msgscan"
	"github.com/gin-gonic/gin"
)

// GetRequestMessageScan returns the exact message spans of this request's body.
//
// R9 (request filtering) and R10 (raw request log) both need these spans. They
// share the scan of the current immutable body instead of scanning it separately.
// Callers must not mutate body or the returned Segments; replace the body instead.
//
// body is optional. Pass nil to scan the request body storage directly: a memory
// body is scanned in place and a disk body through a bounded ReaderAt window, so
// no whole-body copy is made. Pass the bytes a caller already holds (for example
// the marshaled upstream body) to scan exactly those bytes.
//
// The cache is keyed by an identity the storage itself provides, never by a
// digest. Hashing the body to decide whether to reuse a scan would cost the full
// pass the cache exists to avoid.
func GetRequestMessageScan(c *gin.Context, body []byte) (msgscan.Scan, error) {
	if c == nil {
		return msgscan.ScanMessages(body)
	}
	state := requestMessageScanState(c)
	state.mu.Lock()
	defer state.mu.Unlock()
	storage := requestBodyStorage(c)
	if state.matches(body, storage) {
		return state.scan, state.err
	}
	state.fill(body, storage)
	return state.scan, state.err
}

// BindRequestMessageScan transfers an already-scanned immutable body to the
// storage just created from those same bytes. It is called after SetBodyStorage;
// the installed snapshot and size must match before its spans can be reused.
func BindRequestMessageScan(c *gin.Context, storage BodyStorage, body []byte) {
	if c == nil || storage == nil || body == nil || storage.Size() != int64(len(body)) {
		return
	}
	storageID := snapshotID(storage)
	if storageID == 0 || snapshotID(requestBodyStorage(c)) != storageID {
		return
	}
	state := requestMessageScanState(c)
	state.mu.Lock()
	defer state.mu.Unlock()
	if state.valid && state.storage && state.snapshotID == storageID {
		return
	}
	if !state.pendingBinding || len(state.body) != len(body) || unsafe.SliceData(state.body) != unsafe.SliceData(body) {
		return
	}
	state.storage, state.snapshotID = true, storageID
	state.pendingBinding, state.valid = false, true
	state.body = nil
}

// BodySnapshotIdentity is implemented by body storages that can name the
// immutable buffer they hold. Callers do not read or hash the bytes to prove two
// references describe the same body.
//
// The contract is: equal nonzero SnapshotID values describe the same immutable
// bytes across storages. Zero means no identity is available. A store whose
// contents are replaced must report a different id, invalidating a cached scan.
type BodySnapshotIdentity interface {
	SnapshotID() uint64
}

// bodyStorageIdentity is the internal form. It can additionally prove that a
// caller-provided slice is the storage's own backing array, so the same bytes
// are not scanned twice under two identities.
type bodyStorageIdentity interface {
	BodySnapshotIdentity
	ownsBody(b []byte) bool
}

func (m *memoryStorage) SnapshotID() uint64 { return m.snapshotID }

func (m *memoryStorage) ownsBody(b []byte) bool {
	if len(b) == 0 || len(b) != len(m.data) {
		return false
	}
	return unsafe.SliceData(b) == unsafe.SliceData(m.data)
}

func (d *diskStorage) SnapshotID() uint64 { return d.snapshotID }

// A disk storage cannot prove ownership of a caller-provided slice without
// reading it, so it never claims one.
func (d *diskStorage) ownsBody([]byte) bool { return false }

const requestMessageScanContextKey = "request_message_scan"

// requestMessageScanCache holds one scan per request body identity.
//
// body keeps a caller-supplied slice referenced for the life of the cache. That
// reference is what makes pointer identity sound: the backing array cannot be
// freed and reused by a different buffer while the cached entry still names it.
// The cache lives in the gin context, so it is dropped with the request.
type requestMessageScanCache struct {
	mu             sync.Mutex
	storage        bool
	snapshotID     uint64
	body           []byte
	scan           msgscan.Scan
	err            error
	valid          bool
	pendingBinding bool
}

var requestMessageScanInitMu sync.Mutex

func requestMessageScanState(c *gin.Context) *requestMessageScanCache {
	if value, exists := c.Get(requestMessageScanContextKey); exists {
		if state, ok := value.(*requestMessageScanCache); ok {
			return state
		}
	}
	// Gin protects individual key accesses, but not a get-then-set sequence.
	// Serialize only the first initialization so concurrent consumers of one
	// request cannot create two independent caches and scan the same body twice.
	requestMessageScanInitMu.Lock()
	defer requestMessageScanInitMu.Unlock()
	if value, exists := c.Get(requestMessageScanContextKey); exists {
		if state, ok := value.(*requestMessageScanCache); ok {
			return state
		}
	}
	state := &requestMessageScanCache{}
	c.Set(requestMessageScanContextKey, state)
	return state
}

// dropRequestMessageScan invalidates the cached scan after the request body was
// replaced or released. A later caller scans the bytes it actually receives
// instead of receiving spans of a body that no longer exists.
func dropRequestMessageScan(c *gin.Context) {
	if c == nil {
		return
	}
	if value, exists := c.Get(requestMessageScanContextKey); exists {
		if state, ok := value.(*requestMessageScanCache); ok {
			state.mu.Lock()
			if requestBodyStorage(c) != nil && state.valid && !state.storage && state.body != nil {
				state.valid, state.pendingBinding = false, true
				state.mu.Unlock()
				return
			}
			state.valid, state.storage, state.snapshotID = false, false, 0
			state.pendingBinding = false
			state.body, state.scan, state.err = nil, msgscan.Scan{}, nil
			state.mu.Unlock()
		}
	}
}

// matches reports whether the cached scan already describes the bytes the caller
// named. It runs under the cache lock.
//
// A nil body names whatever storage is installed *now*, so it must compare that
// storage's identity: a cached scan of a different storage is stale even though
// both are storage-backed. A non-nil body that is the installed storage's own
// backing array names the same bytes as a nil body, so it reuses the same entry
// instead of scanning the identical buffer again.
func (s *requestMessageScanCache) matches(body []byte, storage BodyStorage) bool {
	if !s.valid {
		return false
	}
	// A storage with no identity cannot prove two references describe the same
	// bytes, so nothing may be reused against it.
	if storageID := snapshotID(storage); storageID != 0 && (body == nil || ownsBody(storage, body)) {
		return s.storage && s.snapshotID == storageID
	}
	if body == nil || s.storage || len(body) == 0 || len(body) != len(s.body) {
		return false
	}
	return unsafe.SliceData(body) == unsafe.SliceData(s.body)
}

// fill scans and stores the result. It runs under the cache lock.
func (s *requestMessageScanCache) fill(body []byte, storage BodyStorage) {
	s.valid = false
	s.pendingBinding = false
	s.body, s.scan, s.err = nil, msgscan.Scan{}, nil
	s.storage, s.snapshotID = false, 0
	switch {
	case storage != nil && (body == nil || ownsBody(storage, body)):
		s.storage, s.snapshotID = true, snapshotID(storage)
		s.scan, s.err = scanBodyStorage(storage)
	case body != nil:
		s.body = body
		s.scan, s.err = msgscan.ScanMessages(body)
	default:
		// No storage and no bytes: nothing to cache, and a zero Scan is the
		// honest answer rather than a stale hit.
		return
	}
	s.valid = true
}

// primeRequestMessageScan scans a storage for raw capture and leaves its result
// available to request filtering. An identical immutable snapshot reuses the
// existing scan; a different snapshot replaces the previous cache entry.
func primeRequestMessageScan(c *gin.Context, storage BodyStorage) {
	if c == nil || storage == nil {
		return
	}
	state := requestMessageScanState(c)
	state.mu.Lock()
	defer state.mu.Unlock()
	storageID := snapshotID(storage)
	if storageID != 0 && state.valid && state.storage && state.snapshotID == storageID {
		return
	}
	state.fill(nil, storage)
}

func snapshotID(storage BodyStorage) uint64 {
	if identity, ok := storage.(BodySnapshotIdentity); ok {
		return identity.SnapshotID()
	}
	return 0
}

func ownsBody(storage BodyStorage, body []byte) bool {
	identity, ok := storage.(bodyStorageIdentity)
	return ok && identity.ownsBody(body)
}

// errMessageScanSource is returned when a body can only be read as a stream. Such
// a body cannot be scanned without materializing it, and materializing a
// multi-megabyte body to answer a span query is exactly the cost this path
// exists to avoid, so the caller is told the source is unsupported instead.
var errMessageScanSource = errors.New("message scan requires a random-access body")

// scanBodyStorage scans a request body without copying it into memory. A memory
// body is scanned in place; a disk body scans through a bounded window of its own
// ReaderAt reader.
func scanBodyStorage(storage BodyStorage) (msgscan.Scan, error) {
	if memory, ok := storage.(*memoryStorage); ok {
		body, err := memory.Bytes()
		if err != nil {
			return msgscan.Scan{}, err
		}
		return msgscan.ScanMessages(body)
	}
	reader, err := storage.NewReader()
	if err != nil {
		return msgscan.Scan{}, err
	}
	defer reader.Close()
	readerAt, ok := reader.(io.ReaderAt)
	if !ok {
		return msgscan.Scan{}, errMessageScanSource
	}
	return msgscan.ScanMessagesReaderAt(readerAt, storage.Size())
}

// requestBodyStorage returns the body storage currently installed on the
// context. A replacement storage is a different storage and therefore a
// different identity, so a cached scan of the previous body never matches.
func requestBodyStorage(c *gin.Context) BodyStorage {
	if c == nil {
		return nil
	}
	value, exists := c.Get(KeyBodyStorage)
	if !exists || value == nil {
		return nil
	}
	storage, _ := value.(BodyStorage)
	return storage
}
