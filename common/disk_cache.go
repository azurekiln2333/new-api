package common

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
)

// DiskCacheType 磁盘缓存类型
type DiskCacheType string

const (
	DiskCacheTypeBody DiskCacheType = "body" // 请求体缓存
	DiskCacheTypeFile DiskCacheType = "file" // 文件数据缓存
)

// The budget and live-owner registry are process-local. Processes sharing a
// filesystem must configure separate cache paths and allocate their limits
// accordingly; this is not an inter-process quota or liveness protocol.
const (
	diskCacheDir             = "new-api-body-cache"
	diskCacheOrphanMaxAge    = 5 * time.Minute
	diskCacheCleanupInterval = time.Minute
	diskCacheCleanupBatch    = 256
)

var ErrDiskCacheFull = fmt.Errorf("disk cache capacity exceeded")

var diskCacheFilename = regexp.MustCompile(`^(body|file)-[0-9a-f]{8}-[0-9]+\.tmp$`)

var diskCacheState = struct {
	sync.Mutex
	directories     map[string]*diskCacheDirectory
	active          map[string]*diskCacheFile
	lastCleanupPath string
}{
	directories: make(map[string]*diskCacheDirectory),
	active:      make(map[string]*diskCacheFile),
}

var diskCacheCleanupOnce sync.Once

type diskCacheDirectory struct {
	root        *os.Root
	path        string
	info        os.FileInfo
	cursor      *os.File
	orphans     map[string]int64
	orphanBytes int64
	activeFiles int64
	reconciled  bool
}

// diskCacheFile deliberately does not embed os.File: promoted WriteString or
// ReadFrom methods would bypass the reservation made by Write.
type diskCacheFile struct {
	file      *os.File
	directory *diskCacheDirectory
	name      string
	mu        sync.Mutex
	closed    bool
	size      int64 // Reserved bytes, protected by diskCacheState.
}

func (f *diskCacheFile) Write(data []byte) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed {
		return 0, os.ErrClosed
	}

	offset, err := f.file.Seek(0, io.SeekCurrent)
	if err != nil {
		return 0, err
	}
	if offset < 0 || int64(len(data)) > (1<<63-1)-offset {
		return 0, ErrDiskCacheFull
	}
	diskCacheState.Lock()
	// Cleanup may have discovered another configured directory only one
	// page at a time. Include its unseen survivors before any writer spends
	// the shared budget, including writers still using an older cache path.
	for _, directory := range diskCacheState.directories {
		if directory.reconciled {
			continue
		}
		if err := reconcileDiskCacheDirectoryLocked(directory); err != nil {
			// A directory removed by its owner (a per-test cache path, an
			// operator cleanup) must not block writes to a live directory:
			// reconcile retired it, so keep spending the shared budget.
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			diskCacheState.Unlock()
			return 0, err
		}
	}
	previousSize := f.size
	growth := max(0, offset+int64(len(data))-previousSize)
	maxBytes := GetDiskCacheMaxSizeBytes()
	usage := atomic.LoadInt64(&diskCacheStats.CurrentDiskUsageBytes)
	if maxBytes < 0 || usage > maxBytes || growth > maxBytes-usage {
		diskCacheState.Unlock()
		return 0, ErrDiskCacheFull
	}
	f.size += growth
	atomic.AddInt64(&diskCacheStats.CurrentDiskUsageBytes, growth)
	diskCacheState.Unlock()

	n, err := f.file.Write(data)
	diskCacheState.Lock()
	actualGrowth := int64(0)
	if n > 0 {
		actualGrowth = max(0, offset+int64(n)-previousSize)
	}
	unused := growth - actualGrowth
	f.size -= unused
	atomic.AddInt64(&diskCacheStats.CurrentDiskUsageBytes, -unused)
	diskCacheState.Unlock()
	if err == nil && n != len(data) {
		err = io.ErrShortWrite
	}
	return n, err
}

func (f *diskCacheFile) Read(data []byte) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.file.Read(data)
}

func (f *diskCacheFile) Seek(offset int64, whence int) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.file.Seek(offset, whence)
}

// Close closes the writing descriptor, not the owner's lease. The owner calls
// RemoveDiskCacheFile only after all request/replay users have finished.
func (f *diskCacheFile) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed {
		return nil
	}
	f.closed = true
	return f.file.Close()
}

// openDiskCacheDirectoryLocked registers a confined directory without scanning
// it. Startup and admission reconcile separately; periodic cleanup only visits
// its retained page, including the first visit to an unregistered directory.
func openDiskCacheDirectoryLocked(dir string) (*diskCacheDirectory, error) {
	if directory := diskCacheState.directories[dir]; directory != nil {
		// A registered owner whose directory was removed (a per-test cache path,
		// an operator cleanup) can no longer be addressed: its retained
		// descriptor fails every create with ENOENT. Retire it so the caller
		// opens the path the operator may have recreated.
		if current, err := os.Stat(dir); err == nil && os.SameFile(current, directory.info) {
			return directory, nil
		}
		directory.root.Close()
		if directory.cursor != nil {
			directory.cursor.Close()
		}
		delete(diskCacheState.directories, dir)
	}
	root, err := openDiskCacheRoot(dir, false)
	if err != nil {
		return nil, err
	}
	info, err := root.Stat(".")
	if err != nil {
		root.Close()
		return nil, err
	}
	// Case variants or bind-mounted aliases must not create a second owner
	// registry for one directory and expose live files as apparent orphans.
	for _, existing := range diskCacheState.directories {
		if os.SameFile(info, existing.info) {
			root.Close()
			return existing, nil
		}
	}
	directory := &diskCacheDirectory{root: root, path: dir, info: info, orphans: make(map[string]int64)}
	diskCacheState.directories[dir] = directory
	return directory, nil
}

// reconcileDiskCacheDirectoryLocked establishes complete occupancy before
// admission while preserving bytes already reserved by active writers/readers.
// A directory removed after it was registered is retired instead of being
// reported forever: the owner that deleted it cannot be asked to deregister.
func reconcileDiskCacheDirectoryLocked(directory *diskCacheDirectory) error {
	orphans, size, err := scanDiskCacheDirectoryLocked(directory)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			directory.root.Close()
			if directory.cursor != nil {
				directory.cursor.Close()
			}
			if diskCacheState.directories[directory.path] == directory {
				delete(diskCacheState.directories, directory.path)
			}
		}
		return err
	}
	otherUsage := atomic.LoadInt64(&diskCacheStats.CurrentDiskUsageBytes) - directory.orphanBytes
	if size > (1<<63-1)-otherUsage {
		return ErrDiskCacheFull
	}
	atomic.AddInt64(&diskCacheStats.ActiveDiskFiles, int64(len(orphans)-len(directory.orphans)))
	atomic.AddInt64(&diskCacheStats.CurrentDiskUsageBytes, size-directory.orphanBytes)
	directory.orphans = orphans
	directory.orphanBytes = size
	directory.reconciled = true
	return nil
}

func scanDiskCacheDirectoryLocked(directory *diskCacheDirectory) (map[string]int64, int64, error) {
	cursor, err := directory.root.Open(".")
	if err != nil {
		return nil, 0, err
	}
	defer cursor.Close()
	orphans := make(map[string]int64)
	var size int64
	for {
		entries, readErr := cursor.ReadDir(diskCacheCleanupBatch)
		for _, entry := range entries {
			if !diskCacheFilename.MatchString(entry.Name()) {
				continue
			}
			if diskCacheState.active[filepath.Join(directory.path, entry.Name())] != nil {
				continue
			}
			info, err := directory.root.Lstat(entry.Name())
			if os.IsNotExist(err) {
				continue
			}
			if err != nil {
				return nil, 0, err
			}
			if info.Mode().IsRegular() {
				if info.Size() > (1<<63-1)-size {
					return nil, 0, ErrDiskCacheFull
				}
				orphans[entry.Name()] = info.Size()
				size += info.Size()
			}
		}
		if readErr == io.EOF {
			return orphans, size, nil
		}
		if readErr != nil {
			return nil, 0, readErr
		}
	}
}

func retireDiskCacheDirectoryLocked(directory *diskCacheDirectory) {
	if directory.activeFiles != 0 || len(directory.orphans) != 0 || (!directory.reconciled && directory.cursor != nil) {
		return
	}
	if directory.cursor != nil {
		directory.cursor.Close()
	}
	directory.root.Close()
	delete(diskCacheState.directories, directory.path)
}

// GetDiskCacheDir 获取统一的磁盘缓存目录
// 注意：每次调用都会重新计算，以响应配置变化
func GetDiskCacheDir() string {
	cachePath := GetDiskCachePath()
	if cachePath == "" {
		cachePath = os.TempDir()
	}
	return filepath.Join(cachePath, diskCacheDir)
}

// openDiskCacheRoot walks anchored directory handles, rejecting every symbolic
// link. SameFile fences a component replaced between Lstat and OpenRoot; later
// renames cannot redirect operations through an ancestor's replacement link.
func openDiskCacheRoot(dir string, create bool) (*os.Root, error) {
	volumeRoot := filepath.VolumeName(dir) + string(os.PathSeparator)
	root, err := os.OpenRoot(volumeRoot)
	if err != nil {
		return nil, err
	}
	for component := range strings.SplitSeq(strings.TrimPrefix(dir, volumeRoot), string(os.PathSeparator)) {
		if component == "" {
			continue
		}
		info, err := root.Lstat(component)
		if os.IsNotExist(err) && create {
			err = root.Mkdir(component, 0700)
			if err == nil || os.IsExist(err) {
				info, err = root.Lstat(component)
			}
		}
		if err != nil {
			root.Close()
			return nil, err
		}
		if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			root.Close()
			return nil, fmt.Errorf("disk cache path contains a non-directory or symbolic link")
		}
		next, err := root.OpenRoot(component)
		root.Close()
		if err != nil {
			return nil, err
		}
		opened, err := next.Stat(".")
		if err != nil || !os.SameFile(info, opened) {
			next.Close()
			return nil, fmt.Errorf("disk cache directory changed while opening")
		}
		root = next
	}
	return root, nil
}

// EnsureDiskCacheDir 确保缓存目录存在
func EnsureDiskCacheDir() error {
	dir, err := filepath.Abs(GetDiskCacheDir())
	if err != nil {
		return err
	}
	root, err := openDiskCacheRoot(dir, true)
	if err != nil {
		return err
	}
	return root.Close()
}

// CreateDiskCacheFile 创建磁盘缓存文件
// cacheType: 缓存类型（body/file）
// 返回文件路径和文件句柄
func CreateDiskCacheFile(cacheType DiskCacheType) (string, *diskCacheFile, error) {
	if cacheType != DiskCacheTypeBody && cacheType != DiskCacheTypeFile {
		return "", nil, fmt.Errorf("invalid disk cache type")
	}
	if err := EnsureDiskCacheDir(); err != nil {
		return "", nil, fmt.Errorf("failed to create cache directory: %w", err)
	}
	dir, err := filepath.Abs(GetDiskCacheDir())
	if err != nil {
		return "", nil, err
	}
	diskCacheState.Lock()
	defer diskCacheState.Unlock()
	directory, err := openDiskCacheDirectoryLocked(dir)
	if err != nil {
		return "", nil, err
	}
	if !directory.reconciled {
		if err := reconcileDiskCacheDirectoryLocked(directory); err != nil {
			retireDiskCacheDirectoryLocked(directory)
			return "", nil, err
		}
	}
	filename := fmt.Sprintf("%s-%s-%d.tmp", cacheType, uuid.New().String()[:8], time.Now().UnixNano())
	file, err := directory.root.OpenFile(filename, os.O_CREATE|os.O_RDWR|os.O_EXCL, 0600)
	if err != nil {
		return "", nil, fmt.Errorf("failed to create cache file: %w", err)
	}
	filePath := filepath.Join(directory.path, filename)
	cached := &diskCacheFile{file: file, directory: directory, name: filename}
	directory.activeFiles++
	diskCacheState.active[filePath] = cached
	IncrementDiskFiles(0)
	return filePath, cached, nil
}

// WriteDiskCacheFile 写入数据到磁盘缓存文件
// 返回文件路径
func WriteDiskCacheFile(cacheType DiskCacheType, data []byte) (string, error) {
	filePath, file, err := CreateDiskCacheFile(cacheType)
	if err != nil {
		return "", err
	}

	_, err = file.Write(data)
	if err != nil {
		file.Close()
		RemoveDiskCacheFile(filePath)
		return "", fmt.Errorf("failed to write cache file: %w", err)
	}

	if err := file.Close(); err != nil {
		RemoveDiskCacheFile(filePath)
		return "", fmt.Errorf("failed to close cache file: %w", err)
	}

	return filePath, nil
}

// WriteDiskCacheFileString 写入字符串到磁盘缓存文件
func WriteDiskCacheFileString(cacheType DiskCacheType, data string) (string, error) {
	filePath, file, err := CreateDiskCacheFile(cacheType)
	if err != nil {
		return "", err
	}
	// Hide WriterTo so Copy uses a bounded buffer rather than copying the full
	// base64 string into a second byte slice.
	_, err = io.Copy(file, struct{ io.Reader }{strings.NewReader(data)})
	closeErr := file.Close()
	if err != nil || closeErr != nil {
		RemoveDiskCacheFile(filePath)
		if err != nil {
			return "", fmt.Errorf("failed to write cache file: %w", err)
		}
		return "", fmt.Errorf("failed to close cache file: %w", closeErr)
	}
	return filePath, nil
}

// ReadDiskCacheFile 读取磁盘缓存文件
func ReadDiskCacheFile(filePath string) ([]byte, error) {
	return os.ReadFile(filePath)
}

// ReadDiskCacheFileString 读取磁盘缓存文件为字符串
func ReadDiskCacheFileString(filePath string) (string, error) {
	data, err := os.ReadFile(filePath)
	if err != nil {
		return "", err
	}
	return string(data), nil
}

// RemoveDiskCacheFile 删除磁盘缓存文件
func RemoveDiskCacheFile(filePath string) error {
	path, err := filepath.Abs(filePath)
	if err != nil {
		return err
	}
	diskCacheState.Lock()
	cached := diskCacheState.active[path]
	diskCacheState.Unlock()
	if cached == nil {
		// Only the lease owner may remove a live cache file. Orphans are handled
		// by the confined, age-checked cleanup path, never an arbitrary path.
		return nil
	}
	cached.mu.Lock()
	defer cached.mu.Unlock()
	diskCacheState.Lock()
	defer diskCacheState.Unlock()
	if diskCacheState.active[path] != cached {
		return nil
	}
	if !cached.closed {
		cached.closed = true
		cached.file.Close()
	}
	err = cached.directory.root.Remove(cached.name)
	delete(diskCacheState.active, path)
	cached.directory.activeFiles--
	defer retireDiskCacheDirectoryLocked(cached.directory)
	DecrementDiskFiles(cached.size)
	if err != nil && !os.IsNotExist(err) {
		// A failed unlink ends active ownership, but surviving bytes still
		// consume capacity and may be reclaimed by a later orphan sweep.
		info, statErr := cached.directory.root.Lstat(cached.name)
		if statErr != nil || info.Mode().IsRegular() {
			size := cached.size
			if statErr == nil {
				size = info.Size()
			}
			cached.directory.orphans[cached.name] = size
			cached.directory.orphanBytes += size
			IncrementDiskFiles(size)
		}
		return err
	}
	return nil
}

// CleanupOldDiskCacheFiles expires only unowned regular cache files. Each call
// visits at most one directory page; its retained cursor makes later calls
// advance instead of repeatedly inspecting the same prefix.
func CleanupOldDiskCacheFiles(maxAge time.Duration) error {
	if maxAge <= 0 {
		maxAge = diskCacheOrphanMaxAge
	}
	dir, err := filepath.Abs(GetDiskCacheDir())
	if err != nil {
		return err
	}
	diskCacheState.Lock()
	defer diskCacheState.Unlock()
	if _, err := openDiskCacheDirectoryLocked(dir); err != nil && !os.IsNotExist(err) {
		return err
	}
	// Rotate over paths retained by configuration changes, but inspect no
	// more than one page globally in a pass.
	var firstPath, nextPath string
	for path := range diskCacheState.directories {
		if firstPath == "" || path < firstPath {
			firstPath = path
		}
		if path > diskCacheState.lastCleanupPath && (nextPath == "" || path < nextPath) {
			nextPath = path
		}
	}
	if nextPath == "" {
		nextPath = firstPath
	}
	if nextPath == "" {
		return nil
	}
	diskCacheState.lastCleanupPath = nextPath
	directory := diskCacheState.directories[nextPath]
	defer retireDiskCacheDirectoryLocked(directory)
	if directory.cursor == nil {
		directory.cursor, err = directory.root.Open(".")
		if err != nil {
			if os.IsNotExist(err) {
				// The retained directory is gone; drop it rather than returning
				// its ENOENT on every later cleanup pass.
				return nil
			}
			return err
		}
	}
	entries, readErr := directory.cursor.ReadDir(diskCacheCleanupBatch)
	now := time.Now()
	for _, entry := range entries {
		if !diskCacheFilename.MatchString(entry.Name()) || diskCacheState.active[filepath.Join(nextPath, entry.Name())] != nil {
			continue
		}
		info, err := directory.root.Lstat(entry.Name())
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		// A directory first seen by periodic cleanup is only partially known.
		// Account each discovered orphan once, including fresh files and failed
		// deletions; write admission still performs a complete reconciliation.
		previousSize, tracked := directory.orphans[entry.Name()]
		otherUsage := atomic.LoadInt64(&diskCacheStats.CurrentDiskUsageBytes) - previousSize
		if info.Size() > (1<<63-1)-otherUsage {
			return ErrDiskCacheFull
		}
		directory.orphans[entry.Name()] = info.Size()
		directory.orphanBytes += info.Size() - previousSize
		if tracked {
			atomic.AddInt64(&diskCacheStats.CurrentDiskUsageBytes, info.Size()-previousSize)
		} else {
			IncrementDiskFiles(info.Size())
		}
		if now.Sub(info.ModTime()) <= maxAge {
			continue
		}
		if err := directory.root.Remove(entry.Name()); err != nil {
			return err
		}
		delete(directory.orphans, entry.Name())
		directory.orphanBytes -= info.Size()
		DecrementDiskFiles(info.Size())
	}
	if readErr != nil {
		directory.cursor.Close()
		directory.cursor = nil
		if readErr != io.EOF && !os.IsNotExist(readErr) {
			return readErr
		}
	}
	return nil
}

// startDiskCacheCleanup is called by the existing startup cleanup hook. Active
// requests may outlive the orphan age; their leases, not mtime, protect them.
func startDiskCacheCleanup() {
	diskCacheCleanupOnce.Do(func() {
		go func() {
			ticker := time.NewTicker(diskCacheCleanupInterval)
			defer ticker.Stop()
			for range ticker.C {
				// Cleanup errors leave capacity occupied; they must never make a
				// failed deletion appear to have freed disk space.
				if err := CleanupOldDiskCacheFiles(diskCacheOrphanMaxAge); err != nil {
					SysError(LogText("failed to clean disk cache: %v", err))
				}
			}
		}()
	})
}

// GetDiskCacheInfo 获取磁盘缓存目录信息
func GetDiskCacheInfo() (fileCount int, totalSize int64, err error) {
	dir, err := filepath.Abs(GetDiskCacheDir())
	if err != nil {
		return 0, 0, err
	}
	diskCacheState.Lock()
	defer diskCacheState.Unlock()
	directory, err := openDiskCacheDirectoryLocked(dir)
	if os.IsNotExist(err) {
		return 0, 0, nil
	}
	if err != nil {
		return 0, 0, err
	}
	defer retireDiskCacheDirectoryLocked(directory)
	if err := reconcileDiskCacheDirectoryLocked(directory); err != nil {
		if os.IsNotExist(err) {
			return 0, 0, nil
		}
		return 0, 0, err
	}
	count, size := len(directory.orphans), directory.orphanBytes
	for path, active := range diskCacheState.active {
		if filepath.Dir(path) == directory.path {
			count++
			size += active.size
		}
	}
	return count, size, nil
}

func syncDiskCacheUsage() {
	dir, err := filepath.Abs(GetDiskCacheDir())
	if err != nil {
		return
	}
	diskCacheState.Lock()
	defer diskCacheState.Unlock()
	if _, err := openDiskCacheDirectoryLocked(dir); err != nil && !os.IsNotExist(err) {
		return
	}
	for _, directory := range diskCacheState.directories {
		if err := reconcileDiskCacheDirectoryLocked(directory); err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return
		}
		retireDiskCacheDirectoryLocked(directory)
	}
}

// ShouldUseDiskCache 判断是否应该使用磁盘缓存
func ShouldUseDiskCache(dataSize int64) bool {
	if !IsDiskCacheEnabled() {
		return false
	}
	threshold := GetDiskCacheThresholdBytes()
	if dataSize < threshold {
		return false
	}
	return IsDiskCacheAvailable(dataSize)
}
