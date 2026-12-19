package common

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"sync"
	"sync/atomic"

	"github.com/MoeForge/moego/ojson"
)

// BodyStorage 请求体存储接口
type BodyStorage interface {
	io.ReadSeeker
	io.Closer
	// Bytes returns read-only contents. Store edits in a new BodyStorage;
	// decoded strings and raw JSON may still refer to these bytes.
	Bytes() ([]byte, error)
	// Size 获取数据大小
	Size() int64
	// IsDisk 是否是磁盘存储
	IsDisk() bool
	// NewReader returns an independent reader positioned at the start of the
	// stored payload. Each call returns a reader with its own cursor, so
	// callers (e.g. http.Request.GetBody) can replay the body concurrently
	// with, or after, other readers without sharing seek state. Closing the
	// returned reader releases only that reader, never the storage itself;
	// after the storage has been closed, NewReader returns ErrStorageClosed.
	NewReader() (io.ReadCloser, error)
}

// ReplayableBody is an outbound request body that can report its byte size and
// create independent readers for transport-level retries.
type ReplayableBody interface {
	io.Reader
	Size() int64
	NewReader() (io.ReadCloser, error)
}

// ReadBodyJSONFields returns owned copies of the requested values. For valid JSON,
// simple member and array-index paths read disk storage through a bounded window.
func ReadBodyJSONFields(storage BodyStorage, paths ...string) ([]ojson.Result, error) {
	if storage.IsDisk() {
		reader, err := storage.NewReader()
		if err != nil {
			return nil, err
		}
		defer reader.Close()
		if readerAt, ok := reader.(io.ReaderAt); ok {
			return ojson.GetManyReaderAt(readerAt, storage.Size(), paths...)
		}
	}
	data, err := storage.Bytes()
	if err != nil {
		return nil, err
	}
	return ojson.GetManyBytes(data, paths...), nil
}

// ErrStorageClosed 存储已关闭错误
var ErrStorageClosed = fmt.Errorf("body storage is closed")

// bodySnapshotIDs issues the process-local identity of each immutable body
// buffer. Two storages never share an identity, so a cached scan can never be
// attributed to different bytes, and no hashing is needed to prove it.
var bodySnapshotIDs atomic.Uint64

func nextBodySnapshotID() uint64 {
	return bodySnapshotIDs.Add(1)
}

// memoryStorage 内存存储实现
type memoryStorage struct {
	data   []byte
	reader *bytes.Reader
	size   int64
	closed int32
	mu     sync.Mutex
	// snapshotID names this immutable buffer. It is assigned at construction,
	// so a cached scan can be reused without reading or hashing the bytes, and
	// a replacement buffer is automatically a different identity.
	snapshotID uint64
}

func newMemoryStorage(data []byte) *memoryStorage {
	size := int64(len(data))
	IncrementMemoryBuffers(size)
	return &memoryStorage{
		data:       data,
		reader:     bytes.NewReader(data),
		size:       size,
		snapshotID: nextBodySnapshotID(),
	}
}

func (m *memoryStorage) Read(p []byte) (n int, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if atomic.LoadInt32(&m.closed) == 1 {
		return 0, ErrStorageClosed
	}
	return m.reader.Read(p)
}

func (m *memoryStorage) Seek(offset int64, whence int) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if atomic.LoadInt32(&m.closed) == 1 {
		return 0, ErrStorageClosed
	}
	return m.reader.Seek(offset, whence)
}

func (m *memoryStorage) Close() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if atomic.CompareAndSwapInt32(&m.closed, 0, 1) {
		DecrementMemoryBuffers(m.size)
	}
	return nil
}

func (m *memoryStorage) Bytes() ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if atomic.LoadInt32(&m.closed) == 1 {
		return nil, ErrStorageClosed
	}
	// Without spare capacity an append by one reader cannot write where
	// another reader's append landed.
	return m.data[:len(m.data):len(m.data)], nil
}

func (m *memoryStorage) NewReader() (io.ReadCloser, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if atomic.LoadInt32(&m.closed) == 1 {
		return nil, ErrStorageClosed
	}
	// A fresh bytes.Reader over the shared immutable backing array: an
	// independent cursor at zero copy cost. NopCloser keeps Close a no-op, so
	// the storage lifecycle stays owned by whoever holds the storage itself.
	return io.NopCloser(bytes.NewReader(m.data)), nil
}

func (m *memoryStorage) Size() int64 {
	return m.size
}
func (m *memoryStorage) IsDisk() bool {
	return false
}

// diskStorage 磁盘存储实现
type diskStorage struct {
	file     *diskCacheFile
	filePath string
	size     int64
	closed   int32
	readers  int
	mu       sync.Mutex
	// snapshotID names this immutable file, assigned at construction so a
	// cached scan is reused without re-reading the file and a new storage is
	// automatically a different identity.
	snapshotID uint64
}

func newDiskStorage(data []byte, cachePath string) (*diskStorage, error) {
	// 使用统一的缓存目录管理
	filePath, file, err := CreateDiskCacheFile(DiskCacheTypeBody)
	if err != nil {
		return nil, err
	}

	// Write reserves the bytes atomically before touching the file.
	n, err := file.Write(data)
	if err != nil {
		file.Close()
		RemoveDiskCacheFile(filePath)
		return nil, fmt.Errorf("failed to write to temp file: %w", err)
	}

	if _, err := file.Seek(0, io.SeekStart); err != nil {
		file.Close()
		RemoveDiskCacheFile(filePath)
		return nil, fmt.Errorf("failed to seek temp file: %w", err)
	}

	size := int64(n)

	return &diskStorage{
		file:       file,
		filePath:   filePath,
		size:       size,
		snapshotID: nextBodySnapshotID(),
	}, nil
}

func newDiskStorageFromReader(reader io.Reader, maxBytes int64, cachePath string) (*diskStorage, error) {
	// 使用统一的缓存目录管理
	filePath, file, err := CreateDiskCacheFile(DiskCacheTypeBody)
	if err != nil {
		return nil, err
	}

	// Copy is bounded independently of Content-Length. Probe the extra byte
	// without writing it so body-limit errors remain distinguishable from
	// disk saturation when both limits are reached together.
	written, err := io.Copy(file, io.LimitReader(reader, maxBytes))
	if err == nil && written == maxBytes {
		var extra [1]byte
		var n int
		n, err = io.ReadFull(reader, extra[:])
		if n > 0 {
			err = ErrRequestBodyTooLarge
		} else if err == io.EOF {
			err = nil
		}
	}
	if err != nil {
		file.Close()
		RemoveDiskCacheFile(filePath)
		return nil, fmt.Errorf("failed to write to temp file: %w", err)
	}

	if _, err := file.Seek(0, io.SeekStart); err != nil {
		file.Close()
		RemoveDiskCacheFile(filePath)
		return nil, fmt.Errorf("failed to seek temp file: %w", err)
	}

	return &diskStorage{
		file:       file,
		filePath:   filePath,
		size:       written,
		snapshotID: nextBodySnapshotID(),
	}, nil
}

func (d *diskStorage) Read(p []byte) (n int, err error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if atomic.LoadInt32(&d.closed) == 1 {
		return 0, ErrStorageClosed
	}
	return d.file.Read(p)
}

func (d *diskStorage) Seek(offset int64, whence int) (int64, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if atomic.LoadInt32(&d.closed) == 1 {
		return 0, ErrStorageClosed
	}
	return d.file.Seek(offset, whence)
}

func (d *diskStorage) Close() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if atomic.CompareAndSwapInt32(&d.closed, 0, 1) {
		d.file.Close()
		if d.readers == 0 {
			return RemoveDiskCacheFile(d.filePath)
		}
	}
	return nil
}

func (d *diskStorage) Bytes() ([]byte, error) {
	d.mu.Lock()
	defer d.mu.Unlock()

	if atomic.LoadInt32(&d.closed) == 1 {
		return nil, ErrStorageClosed
	}

	// 保存当前位置
	currentPos, err := d.file.Seek(0, io.SeekCurrent)
	if err != nil {
		return nil, err
	}

	// 移动到开头
	if _, err := d.file.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}

	// 读取全部内容
	data := make([]byte, d.size)
	_, err = io.ReadFull(d.file, data)
	if err != nil {
		return nil, err
	}

	// 恢复位置
	if _, err := d.file.Seek(currentPos, io.SeekStart); err != nil {
		return nil, err
	}

	return data, nil
}

func (d *diskStorage) NewReader() (io.ReadCloser, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if atomic.LoadInt32(&d.closed) == 1 {
		return nil, ErrStorageClosed
	}
	// Every independent descriptor retains the same lease. Closing the owner
	// forbids new readers but cannot free capacity while a replay still uses
	// the file, including on platforms that cannot unlink an open file.
	file, err := d.file.directory.root.Open(d.file.name)
	if err != nil {
		return nil, fmt.Errorf("failed to open body cache file for replay: %w", err)
	}
	d.readers++
	return &diskStorageReader{File: file, storage: d}, nil
}

// PinReader takes one counted read-only descriptor over the cached body file
// and returns it together with a release function. It is the same lease a
// NewReader holds, so the file survives the storage's own Close until the
// caller releases the pin. It exists for leases that outlive the request and
// must not create a sequential replay reader.
func (d *diskStorage) PinReader() (io.ReaderAt, func(), error) {
	reader, err := d.NewReader()
	if err != nil {
		return nil, nil, err
	}
	readerAt, ok := reader.(io.ReaderAt)
	if !ok {
		_ = reader.Close()
		return nil, nil, errors.New("disk body reader is not seekable")
	}
	return readerAt, func() { _ = reader.Close() }, nil
}

type diskStorageReader struct {
	*os.File
	storage *diskStorage
	once    sync.Once
	err     error
}

func (r *diskStorageReader) Close() error {
	r.once.Do(func() {
		r.err = r.File.Close()
		r.storage.mu.Lock()
		defer r.storage.mu.Unlock()
		r.storage.readers--
		if r.storage.readers == 0 && atomic.LoadInt32(&r.storage.closed) == 1 {
			r.err = errors.Join(r.err, RemoveDiskCacheFile(r.storage.filePath))
		}
	})
	return r.err
}

func (d *diskStorage) Size() int64 {
	return d.size
}

func (d *diskStorage) IsDisk() bool {
	return true
}

// CreateBodyStorageForContext keeps host-created review material exclusively in
// memory even when the operator enables disk spooling for ordinary requests.
func CreateBodyStorageForContext(ctx context.Context, data []byte) (BodyStorage, error) {
	if IsSiteReview(ctx) {
		return newMemoryStorage(data), nil
	}
	return CreateBodyStorage(data)
}

// CreateBodyStorage stores data in memory or on disk according to cache settings.
// It takes ownership of data; callers must keep its backing array immutable.
func CreateBodyStorage(data []byte) (BodyStorage, error) {
	size := int64(len(data))
	threshold := GetDiskCacheThresholdBytes()

	if IsDiskCacheEnabled() && size >= threshold {
		storage, err := newDiskStorage(data, GetDiskCachePath())
		if err != nil {
			// 如果磁盘存储失败，回退到内存存储
			SysError(LogText("failed to create disk storage, falling back to memory: %v", err))
			return newMemoryStorage(data), nil
		}
		return storage, nil
	}

	return newMemoryStorage(data), nil
}

// CreateBodyStorageFromReader 从 Reader 创建存储（用于大请求的流式处理）
func CreateBodyStorageFromReader(reader io.Reader, contentLength int64, maxBytes int64) (BodyStorage, error) {
	if maxBytes < 0 || maxBytes == 1<<63-1 {
		return nil, fmt.Errorf("invalid request body limit")
	}
	if contentLength > maxBytes {
		return nil, ErrRequestBodyTooLarge
	}

	if !IsDiskCacheEnabled() {
		data, err := io.ReadAll(io.LimitReader(reader, maxBytes+1))
		if err != nil {
			return nil, err
		}
		if int64(len(data)) > maxBytes {
			return nil, ErrRequestBodyTooLarge
		}
		IncrementMemoryCacheHits()
		return newMemoryStorage(data), nil
	}

	// A false or absent Content-Length must not force the entire body into
	// memory. Buffer only through the configured threshold, then spill using
	// a bounded copy buffer. Saturation after consumption is an error, never
	// a retry/fallback that loses bytes or allocates the rest in memory.
	threshold := max(0, GetDiskCacheThresholdBytes())
	var prefix []byte
	if contentLength <= 0 || contentLength < threshold {
		var err error
		prefix, err = io.ReadAll(io.LimitReader(reader, min(threshold, maxBytes)+1))
		if err != nil {
			return nil, err
		}
		if int64(len(prefix)) > maxBytes {
			return nil, ErrRequestBodyTooLarge
		}
		if len(prefix) == 0 || int64(len(prefix)) < threshold {
			IncrementMemoryCacheHits()
			return newMemoryStorage(prefix), nil
		}
	}
	storage, err := newDiskStorageFromReader(io.MultiReader(bytes.NewReader(prefix), reader), maxBytes, GetDiskCachePath())
	if err != nil {
		return nil, fmt.Errorf("disk storage creation failed: %w", err)
	}
	IncrementDiskCacheHits()
	return storage, nil
}

// replayableBodyReader is the body of one outbound request. It reads through a
// cursor of its own, opened on the first Read: the shared storage cursor would
// let a transport still writing an earlier attempt, or any GetBodyStorage seek,
// move the position of this one. EOF and Close release only that cursor.
type replayableBodyReader struct {
	storage BodyStorage
	mu      sync.Mutex
	cursor  io.ReadCloser
	ended   bool
	closed  bool
}

func (r *replayableBodyReader) Read(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return 0, http.ErrBodyReadAfterClose
	}
	if r.ended {
		return 0, io.EOF
	}
	if r.cursor == nil {
		cursor, err := r.storage.NewReader()
		if err != nil {
			return 0, err
		}
		r.cursor = cursor
	}
	n, err := r.cursor.Read(p)
	if err == io.EOF {
		r.ended = true
		_ = r.cursor.Close()
		r.cursor = nil
	}
	return n, err
}

// Close releases this request's cursor. The storage stays open for GetBody
// replays and is closed by its owner.
func (r *replayableBodyReader) Close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.closed = true
	if r.cursor == nil {
		return nil
	}
	err := r.cursor.Close()
	r.cursor = nil
	return err
}

func (r *replayableBodyReader) Size() int64 {
	return r.storage.Size()
}

func (r *replayableBodyReader) NewReader() (io.ReadCloser, error) {
	return r.storage.NewReader()
}

// NewReplayableBodyReader returns a request body over storage with its own
// cursor. Closing the body, as net/http does, never closes the storage.
func NewReplayableBodyReader(storage BodyStorage) ReplayableBody {
	return &replayableBodyReader{storage: storage}
}

// CleanupOldCacheFiles reconciles startup occupancy, starts periodic orphan
// expiry and visits the first bounded cleanup page before requests are served.
func CleanupOldCacheFiles() {
	SyncDiskCacheStats()
	_ = CleanupOldDiskCacheFiles(diskCacheOrphanMaxAge)
	startDiskCacheCleanup()
}
