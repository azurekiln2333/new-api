package common

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/iotest"
	"time"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/msgscan"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// diskCacheTestFixture isolates the configured directory, not the shared
// counters: tests must return every live lease and orphan to the baseline.
func diskCacheTestFixture(t *testing.T) DiskCacheStats {
	t.Helper()
	previous := GetDiskCacheConfig()
	path := t.TempDir()
	SetDiskCacheConfig(DiskCacheConfig{Enabled: true, ThresholdMB: 0, MaxSizeMB: 1, Path: path})
	baseline := GetDiskCacheStats()
	t.Cleanup(func() {
		defer SetDiskCacheConfig(previous)
		SyncDiskCacheStats()
		stats := GetDiskCacheStats()
		assert.Equal(t, baseline.ActiveDiskFiles, stats.ActiveDiskFiles)
		assert.Equal(t, baseline.CurrentDiskUsageBytes, stats.CurrentDiskUsageBytes)
	})
	return baseline
}

// diskCacheBarrierReader pauses only after Copy has written the first part.
// It makes in-progress capacity contention deterministic without timing sleeps.
type diskCacheBarrierReader struct {
	first   io.Reader
	reached chan struct{}
	resume  chan struct{}
	once    sync.Once
}

func (r *diskCacheBarrierReader) Read(data []byte) (int, error) {
	n, err := r.first.Read(data)
	if err != io.EOF {
		return n, err
	}
	r.once.Do(func() {
		close(r.reached)
		<-r.resume
	})
	return 0, io.EOF
}

func TestSiteReviewBodyNeverSpoolsSelectedTextToDisk(t *testing.T) {
	baseline := diskCacheTestFixture(t)
	payload := []byte(`{"model":"review-model","messages":[{"role":"user","content":"private selected review text"}]}`)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(payload)).WithContext(WithSiteReviewCall(t.Context(), "origin", "review-model"))
	c.Request.Header.Set("Content-Type", "application/json")
	t.Cleanup(func() { CleanupBodyStorage(c) })
	storage, err := GetBodyStorage(c)
	require.NoError(t, err)
	assert.False(t, storage.IsDisk(), "operator disk caching must not persist internal review text")
	data, err := storage.Bytes()
	require.NoError(t, err)
	assert.Equal(t, payload, data)
	assert.Equal(t, baseline.CurrentDiskUsageBytes, GetDiskCacheStats().CurrentDiskUsageBytes)
}

func TestDiskCacheReservationsCoverBodyAndFileWriters(t *testing.T) {
	baseline := diskCacheTestFixture(t)
	payload := bytes.Repeat([]byte("x"), 1<<19)
	reader := &diskCacheBarrierReader{
		first: bytes.NewReader(payload), reached: make(chan struct{}), resume: make(chan struct{}),
	}
	type storageResult struct {
		storage BodyStorage
		err     error
	}
	done := make(chan storageResult, 1)
	go func() {
		storage, err := CreateBodyStorageFromReader(reader, 1, 2<<20)
		done <- storageResult{storage, err}
	}()
	resume := sync.OnceFunc(func() { close(reader.resume) })
	result := sync.OnceValue(func() storageResult { return <-done })
	t.Cleanup(func() {
		resume()
		if storage := result().storage; storage != nil {
			require.NoError(t, storage.Close())
		}
	})
	select {
	case <-reader.reached:
	case early := <-done:
		done <- early
		require.NoError(t, early.err)
		require.FailNow(t, "body writer finished before the controlled contention point")
	}
	assert.Equal(t, baseline.CurrentDiskUsageBytes+int64(len(payload)), GetDiskCacheStats().CurrentDiskUsageBytes)
	SyncDiskCacheStats()
	ResetDiskCacheUsage()
	assert.Equal(t, baseline.CurrentDiskUsageBytes+int64(len(payload)), GetDiskCacheStats().CurrentDiskUsageBytes)

	// The body has already reserved half the capacity while its reader is
	// blocked. A second file writer cannot spend those same bytes.
	attemptedPath, err := WriteDiskCacheFile(DiskCacheTypeFile, bytes.Repeat([]byte("y"), len(payload)+1))
	if attemptedPath != "" {
		t.Cleanup(func() { require.NoError(t, RemoveDiskCacheFile(attemptedPath)) })
	}
	require.ErrorIs(t, err, ErrDiskCacheFull)
	assert.Equal(t, baseline.CurrentDiskUsageBytes+int64(len(payload)), GetDiskCacheStats().CurrentDiskUsageBytes)

	path, err := WriteDiskCacheFileString(DiskCacheTypeFile, string(payload))
	require.NoError(t, err)
	cached := types.NewDiskCachedData(path, "text/plain", int64(len(payload)))
	cached.DiskSize = int64(len(payload))
	cached.RemoveFile = RemoveDiskCacheFile
	t.Cleanup(func() { require.NoError(t, cached.Close()) })
	assert.Equal(t, baseline.CurrentDiskUsageBytes+1<<20, GetDiskCacheStats().CurrentDiskUsageBytes)
	old := time.Now().Add(-time.Hour)
	require.NoError(t, os.Chtimes(path, old, old))
	require.NoError(t, CleanupOldDiskCacheFiles(time.Minute))
	fileData, err := cached.GetBase64Data()
	require.NoError(t, err)
	assert.Equal(t, string(payload), fileData, "a live cached-file lease survives age-based cleanup")

	resume()
	finished := result()
	require.NoError(t, finished.err)
	require.NotNil(t, finished.storage)
	assert.True(t, finished.storage.IsDisk())
	assert.Equal(t, int64(len(payload)), finished.storage.Size())
	require.NoError(t, cached.Close())
	require.NoError(t, cached.Close())
	require.NoError(t, finished.storage.Close())
	require.NoError(t, finished.storage.Close())
	assert.Equal(t, baseline.CurrentDiskUsageBytes, GetDiskCacheStats().CurrentDiskUsageBytes)
}

func TestDiskCacheStreamBoundsAndFailureRelease(t *testing.T) {
	readFailure := errors.New("source read failed")
	for _, tc := range []struct {
		name          string
		reader        io.Reader
		contentLength int64
		maxBytes      int64
		wantErr       error
	}{
		{"understated body limit", strings.NewReader("123456789"), 1, 8, ErrRequestBodyTooLarge},
		{"body limit at disk capacity", bytes.NewReader(bytes.Repeat([]byte("x"), 1<<20+1)), 1, 1 << 20, ErrRequestBodyTooLarge},
		{"understated disk limit", bytes.NewReader(bytes.Repeat([]byte("x"), 1<<20+1)), 1, 2 << 20, ErrDiskCacheFull},
		{"unknown length disk limit", bytes.NewReader(bytes.Repeat([]byte("x"), 1<<20+1)), -1, 2 << 20, ErrDiskCacheFull},
		{"read error after partial write", io.MultiReader(strings.NewReader("partial"), iotest.ErrReader(readFailure)), 1, 32, readFailure},
	} {
		t.Run(tc.name, func(t *testing.T) {
			baseline := diskCacheTestFixture(t)
			storage, err := CreateBodyStorageFromReader(tc.reader, tc.contentLength, tc.maxBytes)
			if storage != nil {
				t.Cleanup(func() { require.NoError(t, storage.Close()) })
			}
			require.ErrorIs(t, err, tc.wantErr)
			assert.Nil(t, storage)
			assert.Equal(t, baseline.CurrentDiskUsageBytes, GetDiskCacheStats().CurrentDiskUsageBytes)
			entries, err := os.ReadDir(GetDiskCacheDir())
			require.NoError(t, err)
			assert.Empty(t, entries)
		})
	}

	t.Run("failed file write releases its reservation", func(t *testing.T) {
		baseline := diskCacheTestFixture(t)
		path, file, err := CreateDiskCacheFile(DiskCacheTypeFile)
		require.NoError(t, err)
		t.Cleanup(func() { require.NoError(t, RemoveDiskCacheFile(path)) })
		// A read-only descriptor can seek but deterministically fails the
		// actual write, after the shared wrapper has reserved bytes.
		require.NoError(t, file.file.Close())
		file.file, err = file.directory.root.Open(file.name)
		require.NoError(t, err)
		_, err = file.Write([]byte("not written"))
		require.Error(t, err)
		assert.Equal(t, baseline.CurrentDiskUsageBytes, GetDiskCacheStats().CurrentDiskUsageBytes)
		require.NoError(t, RemoveDiskCacheFile(path))
		require.NoError(t, RemoveDiskCacheFile(path))
		assert.Equal(t, baseline.ActiveDiskFiles, GetDiskCacheStats().ActiveDiskFiles)
	})
}

func TestDiskCacheUnknownAndUnderstatedLengthsSpillAtThreshold(t *testing.T) {
	for _, tc := range []struct {
		name          string
		size          int
		contentLength int64
		disk          bool
	}{
		{"empty", 0, -1, false},
		{"small unknown", 32, -1, false},
		{"threshold unknown", 1 << 20, -1, true},
		{"large understated", 1<<20 + 1, 1, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			diskCacheTestFixture(t)
			config := GetDiskCacheConfig()
			config.ThresholdMB = 1
			config.MaxSizeMB = 2
			SetDiskCacheConfig(config)
			payload := bytes.Repeat([]byte("x"), tc.size)
			storage, err := CreateBodyStorageFromReader(bytes.NewReader(payload), tc.contentLength, 2<<20)
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, storage.Close()) })
			assert.Equal(t, tc.disk, storage.IsDisk())
			assert.Equal(t, int64(tc.size), storage.Size())
			actual, err := io.ReadAll(storage)
			require.NoError(t, err)
			assert.Equal(t, payload, actual)
		})
	}
}

func TestDiskCacheFailedRemovalRetainsOccupancyUntilSweep(t *testing.T) {
	baseline := diskCacheTestFixture(t)
	path, err := WriteDiskCacheFileString(DiskCacheTypeFile, "still occupies disk")
	require.NoError(t, err)
	cached := types.NewDiskCachedData(path, "text/plain", 19)
	calls := 0
	cached.RemoveFile = func(path string) error {
		calls++
		return RemoveDiskCacheFile(path)
	}
	t.Cleanup(func() { _ = cached.Close() })
	diskCacheState.Lock()
	directory := diskCacheState.directories[filepath.Dir(path)]
	diskCacheState.Unlock()
	// Closing the root deterministically fails unlink without depending on
	// permissions, OS timing or whether the hosted runner is privileged.
	require.NoError(t, directory.root.Close())
	reopen := sync.OnceFunc(func() {
		root, err := openDiskCacheRoot(filepath.Dir(path), false)
		require.NoError(t, err)
		diskCacheState.Lock()
		directory.root = root
		diskCacheState.Unlock()
	})
	t.Cleanup(reopen)
	require.Error(t, cached.Close())
	require.NoError(t, cached.Close())
	assert.Equal(t, 1, calls)
	assert.Equal(t, baseline.CurrentDiskUsageBytes+19, GetDiskCacheStats().CurrentDiskUsageBytes)
	reopen()
	old := time.Now().Add(-time.Hour)
	require.NoError(t, os.Chtimes(path, old, old))
	require.NoError(t, CleanupOldDiskCacheFiles(time.Minute))
	_, err = os.Stat(path)
	assert.True(t, os.IsNotExist(err))
	assert.Equal(t, baseline.CurrentDiskUsageBytes, GetDiskCacheStats().CurrentDiskUsageBytes)
}

func TestDiskCacheCleanupKeepsActiveReplayLease(t *testing.T) {
	baseline := diskCacheTestFixture(t)
	payload := []byte("a long-running request still owns these bytes")
	storage, err := CreateBodyStorage(payload)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, storage.Close()) })
	disk, ok := storage.(*diskStorage)
	require.True(t, ok)
	replay, err := storage.NewReader()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, replay.Close()) })
	old := time.Now().Add(-time.Hour)
	require.NoError(t, os.Chtimes(disk.filePath, old, old))
	require.NoError(t, CleanupOldDiskCacheFiles(time.Minute))
	_, err = os.Stat(disk.filePath)
	require.NoError(t, err, "mtime expiry must not delete a live owner")
	require.NoError(t, storage.Close())
	require.NoError(t, storage.Close())
	require.NoError(t, CleanupOldDiskCacheFiles(time.Minute))
	assert.Equal(t, baseline.CurrentDiskUsageBytes+int64(len(payload)), GetDiskCacheStats().CurrentDiskUsageBytes)
	_, err = storage.NewReader()
	assert.ErrorIs(t, err, ErrStorageClosed)
	actual, err := io.ReadAll(replay)
	require.NoError(t, err)
	assert.Equal(t, payload, actual)
	require.NoError(t, replay.Close())
	require.NoError(t, replay.Close())
	_, err = os.Stat(disk.filePath)
	assert.True(t, os.IsNotExist(err))
	assert.Equal(t, baseline.CurrentDiskUsageBytes, GetDiskCacheStats().CurrentDiskUsageBytes)
}

func TestDiskCacheSurvivingFilesConsumeCapacity(t *testing.T) {
	baseline := diskCacheTestFixture(t)
	require.NoError(t, EnsureDiskCacheDir())
	orphan := filepath.Join(GetDiskCacheDir(), "body-0123abcd-123.tmp")
	require.NoError(t, os.WriteFile(orphan, bytes.Repeat([]byte("x"), 1<<20), 0600))
	t.Cleanup(func() { _ = os.Remove(orphan) })
	attemptedPath, err := WriteDiskCacheFile(DiskCacheTypeFile, []byte("x"))
	if attemptedPath != "" {
		t.Cleanup(func() { require.NoError(t, RemoveDiskCacheFile(attemptedPath)) })
	}
	require.ErrorIs(t, err, ErrDiskCacheFull, "startup files must count before the first write")
	assert.Equal(t, baseline.CurrentDiskUsageBytes+1<<20, GetDiskCacheStats().CurrentDiskUsageBytes)
	SyncDiskCacheStats()
	ResetDiskCacheUsage()
	assert.Equal(t, baseline.CurrentDiskUsageBytes+1<<20, GetDiskCacheStats().CurrentDiskUsageBytes)
	old := time.Now().Add(-time.Hour)
	require.NoError(t, os.Chtimes(orphan, old, old))
	require.NoError(t, CleanupOldDiskCacheFiles(time.Minute))
	_, err = os.Stat(orphan)
	assert.True(t, os.IsNotExist(err))
	path, err := WriteDiskCacheFile(DiskCacheTypeFile, []byte("admitted after expiry"))
	require.NoError(t, err)
	require.NoError(t, RemoveDiskCacheFile(path))
}

func TestDiskCacheOrphanCleanupIsPagedAndConfined(t *testing.T) {
	baseline := diskCacheTestFixture(t)
	require.NoError(t, EnsureDiskCacheDir())
	dir := GetDiskCacheDir()
	old := time.Now().Add(-time.Hour)
	orphans := make([]string, diskCacheCleanupBatch+3)
	for i := range orphans {
		path := filepath.Join(dir, fmt.Sprintf("body-%08x-%d.tmp", i, i+1))
		require.NoError(t, os.WriteFile(path, []byte("x"), 0600))
		require.NoError(t, os.Chtimes(path, old, old))
		orphans[i] = path
	}
	fresh := filepath.Join(dir, "file-0123abcd-456.tmp")
	require.NoError(t, os.WriteFile(fresh, []byte("fresh"), 0600))
	nested := filepath.Join(dir, "body-abcdef02-790.tmp")
	require.NoError(t, os.Mkdir(nested, 0700))
	nestedFile := filepath.Join(nested, "file-0123abcd-123.tmp")
	require.NoError(t, os.WriteFile(nestedFile, []byte("not a top-level cache file"), 0600))
	require.NoError(t, os.Chtimes(nestedFile, old, old))
	unrelated := filepath.Join(dir, "unrelated.tmp")
	require.NoError(t, os.WriteFile(unrelated, []byte("keep"), 0600))
	require.NoError(t, os.Chtimes(unrelated, old, old))
	outside := filepath.Join(t.TempDir(), "outside.txt")
	require.NoError(t, os.WriteFile(outside, []byte("outside"), 0600))
	link := filepath.Join(dir, "body-abcdef01-789.tmp")
	require.NoError(t, os.Symlink(outside, link))
	t.Cleanup(func() {
		for _, path := range append(orphans, fresh, unrelated, link) {
			_ = os.Remove(path)
		}
	})
	SyncDiskCacheStats()
	assert.Equal(t, baseline.CurrentDiskUsageBytes+int64(len(orphans))+5, GetDiskCacheStats().CurrentDiskUsageBytes)
	require.NoError(t, CleanupOldDiskCacheFiles(time.Minute))
	count, _, err := GetDiskCacheInfo()
	require.NoError(t, err)
	assert.Greater(t, count, 1, "one pass must not drain a directory larger than one page")
	assert.Less(t, count, len(orphans)+1)
	// Complete the remaining page, EOF and one wrap; no timing dependency.
	for range 3 {
		require.NoError(t, CleanupOldDiskCacheFiles(time.Minute))
	}
	for _, path := range orphans {
		_, err := os.Stat(path)
		assert.True(t, os.IsNotExist(err))
	}
	for _, path := range []string{fresh, unrelated, outside, link, nestedFile} {
		_, err := os.Lstat(path)
		assert.NoError(t, err)
	}
	assert.Equal(t, baseline.CurrentDiskUsageBytes+5, GetDiskCacheStats().CurrentDiskUsageBytes)
}

func TestDiskCacheCleanupOpensDirectoriesWithoutFullScan(t *testing.T) {
	for _, retired := range []bool{false, true} {
		t.Run(map[bool]string{false: "unregistered", true: "retired before partial admission"}[retired], func(t *testing.T) {
			baseline := diskCacheTestFixture(t)
			require.NoError(t, EnsureDiskCacheDir())
			if retired {
				path, err := WriteDiskCacheFile(DiskCacheTypeFile, []byte("previous owner"))
				require.NoError(t, err)
				require.NoError(t, RemoveDiskCacheFile(path))
			}
			paths := make([]string, diskCacheCleanupBatch+1)
			t.Cleanup(func() {
				for _, path := range paths {
					_ = os.Remove(path)
				}
			})
			for i := range paths {
				paths[i] = filepath.Join(GetDiskCacheDir(), fmt.Sprintf("body-%08x-%d.tmp", i, i+1))
				require.NoError(t, os.WriteFile(paths[i], []byte("x"), 0600))
			}

			// Fresh files remain present, so newly discovered occupancy makes
			// every visit observable. Registration must not scan the extra file
			// before the periodic cleanup's one 256-entry page.
			require.NoError(t, CleanupOldDiskCacheFiles(time.Hour))
			stats := GetDiskCacheStats()
			assert.Equal(t, baseline.ActiveDiskFiles+diskCacheCleanupBatch, stats.ActiveDiskFiles)
			assert.Equal(t, baseline.CurrentDiskUsageBytes+diskCacheCleanupBatch, stats.CurrentDiskUsageBytes)
			if retired {
				// Only one page has been visited. Admission must still discover
				// the final byte before allowing a writer to spend the balance.
				path, err := WriteDiskCacheFile(DiskCacheTypeFile, bytes.Repeat([]byte("y"), 1<<20-diskCacheCleanupBatch))
				if path != "" {
					t.Cleanup(func() { require.NoError(t, RemoveDiskCacheFile(path)) })
				}
				require.ErrorIs(t, err, ErrDiskCacheFull)
			} else {
				require.NoError(t, CleanupOldDiskCacheFiles(time.Hour))
			}
			stats = GetDiskCacheStats()
			assert.Equal(t, baseline.ActiveDiskFiles+int64(len(paths)), stats.ActiveDiskFiles)
			assert.Equal(t, baseline.CurrentDiskUsageBytes+int64(len(paths)), stats.CurrentDiskUsageBytes)
		})
	}
	t.Run("active writer after cache path change", func(t *testing.T) {
		baseline := diskCacheTestFixture(t)
		activePath, active, err := CreateDiskCacheFile(DiskCacheTypeFile)
		require.NoError(t, err)
		t.Cleanup(func() { require.NoError(t, RemoveDiskCacheFile(activePath)) })
		config := GetDiskCacheConfig()
		config.Path = filepath.Join(config.Path, "next")
		SetDiskCacheConfig(config)
		require.NoError(t, EnsureDiskCacheDir())
		paths := make([]string, diskCacheCleanupBatch+1)
		t.Cleanup(func() {
			for _, path := range paths {
				_ = os.Remove(path)
			}
		})
		for i := range paths {
			paths[i] = filepath.Join(GetDiskCacheDir(), fmt.Sprintf("body-%08x-%d.tmp", i, i+1))
			require.NoError(t, os.WriteFile(paths[i], []byte("x"), 0600))
		}
		// Two passes rotate over both directories exactly once. The current
		// directory remains partially visited while the old writer is live.
		for range 2 {
			require.NoError(t, CleanupOldDiskCacheFiles(time.Hour))
		}
		assert.Equal(t, baseline.CurrentDiskUsageBytes+diskCacheCleanupBatch, GetDiskCacheStats().CurrentDiskUsageBytes)
		n, err := active.Write(bytes.Repeat([]byte("y"), 1<<20-diskCacheCleanupBatch))
		require.ErrorIs(t, err, ErrDiskCacheFull)
		assert.Zero(t, n)
		assert.Equal(t, baseline.CurrentDiskUsageBytes+int64(len(paths)), GetDiskCacheStats().CurrentDiskUsageBytes)
		require.NoError(t, RemoveDiskCacheFile(activePath))
	})
}

func TestDiskCacheRejectsLinkedCacheDirectory(t *testing.T) {
	diskCacheTestFixture(t)
	outside := t.TempDir()
	path := filepath.Join(outside, "body-0123abcd-123.tmp")
	require.NoError(t, os.WriteFile(path, []byte("outside"), 0600))
	old := time.Now().Add(-time.Hour)
	require.NoError(t, os.Chtimes(path, old, old))
	require.NoError(t, os.Symlink(outside, GetDiskCacheDir()))
	require.Error(t, CleanupOldDiskCacheFiles(time.Minute))
	_, err := WriteDiskCacheFile(DiskCacheTypeBody, []byte("not written"))
	require.Error(t, err)
	contents, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, "outside", string(contents))
}

func TestReplayableBodiesOverOneStorageKeepOwnCursors(t *testing.T) {
	previous := GetDiskCacheConfig()
	t.Cleanup(func() { SetDiskCacheConfig(previous) })
	payload := []byte(`{"model":"test-model","input":"` + strings.Repeat("x", 4<<10) + `"}`)
	for _, disk := range []bool{false, true} {
		t.Run(map[bool]string{false: "memory", true: "file"}[disk], func(t *testing.T) {
			SetDiskCacheConfig(DiskCacheConfig{Enabled: disk, ThresholdMB: 0, MaxSizeMB: 16, Path: t.TempDir()})
			storage, err := CreateBodyStorage(payload)
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, storage.Close()) })
			require.Equal(t, disk, storage.IsDisk())

			// The transport may still be writing attempt 1 when the retry loop
			// seeks the shared cursor and attempt 2 forwards the same body.
			first, err := http.NewRequest(http.MethodPost, "https://example.com", NewReplayableBodyReader(storage))
			require.NoError(t, err)
			head := make([]byte, len(payload)/2)
			_, err = io.ReadFull(first.Body, head)
			require.NoError(t, err)
			_, err = storage.Seek(0, io.SeekStart)
			require.NoError(t, err)
			secondBody := NewReplayableBodyReader(storage)
			second, err := http.NewRequest(http.MethodPost, "https://example.com", secondBody)
			require.NoError(t, err)
			sent, err := io.ReadAll(second.Body)
			require.NoError(t, err)
			assert.Equal(t, payload, sent)
			rest, err := io.ReadAll(first.Body)
			require.NoError(t, err)
			assert.Equal(t, payload, append(head, rest...))

			// Closing request bodies, as net/http does, keeps the storage for
			// GetBody replays and later attempts.
			require.NoError(t, first.Body.Close())
			require.NoError(t, second.Body.Close())
			_, err = first.Body.Read(make([]byte, 1))
			assert.ErrorIs(t, err, http.ErrBodyReadAfterClose)
			replay, err := secondBody.NewReader()
			require.NoError(t, err)
			replayed, err := io.ReadAll(replay)
			require.NoError(t, err)
			require.NoError(t, replay.Close())
			assert.Equal(t, payload, replayed)

			require.NoError(t, storage.Close())
			_, err = io.ReadAll(NewReplayableBodyReader(storage))
			assert.ErrorIs(t, err, ErrStorageClosed)
		})
	}
}

func TestUnmarshalBodyReusableNoCopySurvivesBodyReplacement(t *testing.T) {
	previous := GetDiskCacheConfig()
	t.Cleanup(func() { SetDiskCacheConfig(previous) })
	input := strings.Repeat("image-data", 32<<10)
	payload := []byte(`{"model":"first","input":"` + input + `","metadata":{"count":0,"enabled":false}}`)
	for _, disk := range []bool{false, true} {
		name := "memory"
		if disk {
			name = "file"
		}
		t.Run(name, func(t *testing.T) {
			SetDiskCacheConfig(DiskCacheConfig{Enabled: disk, ThresholdMB: 0, MaxSizeMB: 16, Path: t.TempDir()})
			storage, err := CreateBodyStorage(payload)
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, storage.Close()) })
			require.Equal(t, disk, storage.IsDisk())
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader(payload))
			c.Request.Header.Set("Content-Type", "application/json")
			c.Set(KeyBodyStorage, storage)
			var decoded struct {
				Model    string          `json:"model"`
				Input    string          `json:"input"`
				Metadata json.RawMessage `json:"metadata"`
			}
			require.NoError(t, UnmarshalBodyReusableNoCopy(c, &decoded))
			assert.Equal(t, "first", decoded.Model)
			assert.Equal(t, input, decoded.Input)
			assert.Equal(t, `{"count":0,"enabled":false}`, string(decoded.Metadata))
			replayed, err := io.ReadAll(c.Request.Body)
			require.NoError(t, err)
			assert.Equal(t, payload, replayed)
			replacement, err := CreateBodyStorage([]byte(`{"model":"second"}`))
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, replacement.Close()) })
			c.Set(KeyBodyStorage, replacement)
			require.NoError(t, storage.Close())
			var next map[string]any
			require.NoError(t, UnmarshalBodyReusableNoCopy(c, &next))
			assert.Equal(t, "second", next["model"])
			assert.Equal(t, "first", decoded.Model)
			assert.Equal(t, input, decoded.Input)
			assert.Equal(t, `{"count":0,"enabled":false}`, string(decoded.Metadata))
		})
	}
}

func TestMultipartBodyStorageReplaysFilesAndFields(t *testing.T) {
	previous := GetDiskCacheConfig()
	previousLimit := constant.MaxFileDownloadMB
	t.Cleanup(func() { SetDiskCacheConfig(previous); constant.MaxFileDownloadMB = previousLimit })
	constant.MaxFileDownloadMB = 1
	fileContents := bytes.Repeat([]byte("image"), 300000)
	var payload bytes.Buffer
	writer := multipart.NewWriter(&payload)
	require.NoError(t, writer.WriteField("tag", "one"))
	require.NoError(t, writer.WriteField("tag", "two"))
	part, err := writer.CreateFormFile("image", "image.png")
	require.NoError(t, err)
	_, err = part.Write(fileContents)
	require.NoError(t, err)
	require.NoError(t, writer.Close())
	for _, disk := range []bool{false, true} {
		t.Run(map[bool]string{false: "memory", true: "file"}[disk], func(t *testing.T) {
			SetDiskCacheConfig(DiskCacheConfig{Enabled: disk, ThresholdMB: 0, MaxSizeMB: 16, Path: t.TempDir()})
			storage, err := CreateBodyStorage(payload.Bytes())
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, storage.Close()) })
			require.Equal(t, disk, storage.IsDisk())
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/edits", bytes.NewReader(payload.Bytes()))
			c.Request.Header.Set("Content-Type", writer.FormDataContentType())
			c.Set(KeyBodyStorage, storage)
			form, err := ParseMultipartFormReusable(c)
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, form.RemoveAll()) })
			assert.Equal(t, []string{"one", "two"}, form.Value["tag"])
			require.Len(t, form.File["image"], 1)
			file, err := form.File["image"][0].Open()
			require.NoError(t, err)
			actual, err := io.ReadAll(file)
			require.NoError(t, err)
			require.NoError(t, file.Close())
			assert.Equal(t, fileContents, actual)
			// Upstream rebuilding may have replaced the multipart boundary.
			c.Request.Header.Set("Content-Type", "multipart/form-data; boundary=outbound")
			var fields map[string]any
			require.NoError(t, UnmarshalBodyReusableNoCopy(c, &fields))
			assert.Equal(t, map[string]any{"tag": []any{"one", "two"}}, fields)
			replay, err := io.ReadAll(c.Request.Body)
			require.NoError(t, err)
			assert.Equal(t, payload.Bytes(), replay)
		})
	}
}

func TestReusableJSONBodyRequiresOneCompleteValue(t *testing.T) {
	previous := GetDiskCacheConfig()
	t.Cleanup(func() { SetDiskCacheConfig(previous) })
	for _, contentType := range []string{"application/json", "multipart/form-data"} {
		for _, disk := range []bool{false, true} {
			for _, suffix := range []string{" \n\t", " {}", " null", " garbage"} {
				t.Run(contentType+"/"+map[bool]string{false: "memory", true: "file"}[disk]+"/"+suffix, func(t *testing.T) {
					SetDiskCacheConfig(DiskCacheConfig{Enabled: disk, ThresholdMB: 0, MaxSizeMB: 16, Path: t.TempDir()})
					body := `{"ignored":"` + strings.Repeat("a", 256<<10) + `","n":0}` + suffix
					c, _ := gin.CreateTestContext(httptest.NewRecorder())
					c.Request = httptest.NewRequest(http.MethodPost, "/body", strings.NewReader(body))
					c.Request.Header.Set("Content-Type", contentType)
					t.Cleanup(func() { CleanupBodyStorage(c) })
					var decoded struct {
						N *uint `json:"n"`
					}
					err := UnmarshalBodyReusableNoCopy(c, &decoded)
					if strings.TrimSpace(suffix) != "" {
						require.Error(t, err)
						return
					}
					require.NoError(t, err)
					require.NotNil(t, decoded.N)
					assert.Zero(t, *decoded.N)
				})
			}
		}
	}
}

func BenchmarkUnmarshalBodyReusableImageRequest(b *testing.B) {
	previous := GetDiskCacheConfig()
	SetDiskCacheConfig(DiskCacheConfig{MaxSizeMB: 16, Path: b.TempDir()})
	b.Cleanup(func() { SetDiskCacheConfig(previous) })
	payload := []byte(`{"model":"image-model","messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"data:image/png;base64,` + strings.Repeat("A", 1<<20) + `"}}]}]}`)
	for _, mode := range []string{"memory_copy", "memory_no_copy", "file_read_all", "file_stream"} {
		b.Run(mode, func(b *testing.B) {
			var storage BodyStorage
			if strings.HasPrefix(mode, "file") {
				var err error
				storage, err = newDiskStorage(payload, GetDiskCachePath())
				require.NoError(b, err)
			} else {
				storage = newMemoryStorage(payload)
			}
			b.Cleanup(func() { require.NoError(b, storage.Close()) })
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(payload))
			c.Request.Header.Set("Content-Type", "application/json")
			c.Set(KeyBodyStorage, storage)
			b.SetBytes(int64(len(payload)))
			b.ReportAllocs()
			for b.Loop() {
				var request dto.GeneralOpenAIRequest
				var err error
				switch mode {
				case "memory_no_copy":
					err = UnmarshalBodyReusableNoCopy(c, &request)
				case "file_read_all":
					var data []byte
					data, err = storage.Bytes()
					if err == nil {
						err = Unmarshal(data, &request)
					}
				default:
					err = UnmarshalBodyReusable(c, &request)
				}
				require.NoError(b, err)
			}
		})
	}
}

func BenchmarkMultipartBodyStorage(b *testing.B) {
	previous := GetDiskCacheConfig()
	previousLimit := constant.MaxFileDownloadMB
	SetDiskCacheConfig(DiskCacheConfig{MaxSizeMB: 16, Path: b.TempDir()})
	constant.MaxFileDownloadMB = 1
	b.Cleanup(func() { SetDiskCacheConfig(previous); constant.MaxFileDownloadMB = previousLimit })
	var payload bytes.Buffer
	writer := multipart.NewWriter(&payload)
	require.NoError(b, writer.WriteField("model", "image-model"))
	part, err := writer.CreateFormFile("image", "image.png")
	require.NoError(b, err)
	_, err = io.Copy(part, strings.NewReader(strings.Repeat("A", 8<<20)))
	require.NoError(b, err)
	require.NoError(b, writer.Close())
	storage, err := newDiskStorage(payload.Bytes(), GetDiskCachePath())
	require.NoError(b, err)
	b.Cleanup(func() { require.NoError(b, storage.Close()) })
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/edits", nil)
	c.Request.Header.Set("Content-Type", writer.FormDataContentType())
	c.Set(KeyBodyStorage, storage)
	for _, mode := range []string{"file_read_all", "file_stream"} {
		b.Run(mode, func(b *testing.B) {
			b.SetBytes(storage.Size())
			b.ReportAllocs()
			for b.Loop() {
				var form *multipart.Form
				if mode == "file_read_all" {
					body, err := storage.Bytes()
					require.NoError(b, err)
					form, err = multipart.NewReader(bytes.NewReader(body), writer.Boundary()).ReadForm(multipartMemoryLimit())
					require.NoError(b, err)
				} else {
					var err error
					form, err = ParseMultipartFormReusable(c)
					require.NoError(b, err)
				}
				require.NoError(b, form.RemoveAll())
			}
		})
	}
}

// requestContentTestContext builds an authenticated relay context whose body is
// stored exactly like the real ingress path.
func requestContentTestContext(t *testing.T, contentType string, payload []byte) *gin.Context {
	t.Helper()
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(payload))
	c.Request.Header.Set("Content-Type", contentType)
	c.Set("id", 7)
	storage, err := CreateBodyStorage(payload)
	require.NoError(t, err)
	c.Set(KeyBodyStorage, storage)
	t.Cleanup(func() { CleanupBodyStorage(c) })
	BeginRequestContentCapture(c)
	return c
}

func TestRequestContentCapturePersistedSettingsAndEnvironment(t *testing.T) {
	OptionMapRWMutex.Lock()
	previous := OptionMap
	OptionMap = map[string]string{
		"log_setting.request_content_enabled":        "false",
		"log_setting.request_content_max_bytes":      "4096",
		"log_setting.request_content_capacity_bytes": "5000000000",
	}
	OptionMapRWMutex.Unlock()
	t.Cleanup(func() {
		OptionMapRWMutex.Lock()
		OptionMap = previous
		OptionMapRWMutex.Unlock()
	})
	for _, key := range []string{requestContentEnabledEnv, requestContentMaxBytesEnv} {
		// Setenv registers restoration; Unsetenv exercises the persisted path.
		t.Setenv(key, "")
		require.NoError(t, os.Unsetenv(key))
	}
	enabled, maxBytes, enabledOverride, maxOverride := RequestContentCaptureSettings()
	assert.False(t, enabled)
	assert.Equal(t, 4096, maxBytes, "the global capacity limit must not change the per-request capture budget")
	assert.False(t, enabledOverride)
	assert.False(t, maxOverride)
	t.Setenv(requestContentEnabledEnv, "true")
	t.Setenv(requestContentMaxBytesEnv, "8192")
	enabled, maxBytes, enabledOverride, maxOverride = RequestContentCaptureSettings()
	assert.True(t, enabled)
	assert.Equal(t, 8192, maxBytes)
	assert.True(t, enabledOverride)
	assert.True(t, maxOverride)
}

func TestRequestContentCaptureKeepsOriginalPromptBeforeRewrite(t *testing.T) {
	previous := GetDiskCacheConfig()
	t.Cleanup(func() { SetDiskCacheConfig(previous) })

	payload := []byte(`{"model":"gpt-4o","messages":[{"role":"system","content":"be brief"},{"role":"user","content":[{"type":"text","text":"original prompt"},{"type":"image_url","image_url":{"url":"data:image/png;base64,AAAA"}}]}],"api_key":"must-not-appear","prompt":"legacy prompt"}`)
	SetDiskCacheConfig(DiskCacheConfig{Enabled: false})
	for _, disk := range []bool{false, true} {
		t.Run(map[bool]string{false: "memory", true: "file"}[disk], func(t *testing.T) {
			SetDiskCacheConfig(DiskCacheConfig{Enabled: disk, ThresholdMB: 0, MaxSizeMB: 16, Path: t.TempDir()})
			c := requestContentTestContext(t, "application/json", payload)
			// The protocol/plugin layer reads the body first; capture happens there.
			_, err := GetRequestBody(c)
			require.NoError(t, err)

			snapshot := RequestContent(c)
			require.NotNil(t, snapshot)
			assert.Equal(t, RequestContentStatusRecorded, snapshot.Status)
			assert.Equal(t, NodeName, snapshot.SubmitNodeName)
			assert.NotEmpty(t, snapshot.Ref)
			assert.NotContains(t, string(snapshot.Payload), "must-not-appear")
			assert.Contains(t, string(snapshot.Payload), "original prompt")
			assert.Contains(t, string(snapshot.Payload), "[inline media omitted]")
			assert.NotContains(t, string(snapshot.Payload), "data:image/png;base64")
			assert.Contains(t, string(snapshot.Payload), "legacy prompt")
			serialized, err := Marshal(snapshot)
			require.NoError(t, err)
			assert.NotContains(t, string(serialized), "original prompt", "snapshots must not serialize prompt text into diagnostic parameters")

			// A later rewrite of the storage must not retroactively change the
			// original snapshot, and closing the storage keeps it readable.
			replacement, err := CreateBodyStorage([]byte(`{"messages":[{"role":"user","content":"rewritten"}]}`))
			require.NoError(t, err)
			CleanupBodyStorage(c)
			c.Set(KeyBodyStorage, replacement)
			_, err = GetRequestBody(c)
			require.NoError(t, err, "captured snapshot must not depend on the closed storage")
			again := RequestContent(c)
			require.NotNil(t, again)
			assert.Equal(t, string(snapshot.Payload), string(again.Payload))
		})
	}
}

func TestRequestContentCaptureStatusesAndBudget(t *testing.T) {
	previous := GetDiskCacheConfig()
	t.Cleanup(func() { SetDiskCacheConfig(previous) })
	SetDiskCacheConfig(DiskCacheConfig{Enabled: false})

	t.Run("no_content", func(t *testing.T) {
		c := requestContentTestContext(t, "application/json", []byte(`{"model":"gpt-4o","stream":true}`))
		_, err := GetRequestBody(c)
		require.NoError(t, err)
		snapshot := RequestContent(c)
		require.NotNil(t, snapshot)
		assert.Equal(t, RequestContentStatusNoContent, snapshot.Status)
		assert.Empty(t, snapshot.Payload)
	})

	t.Run("invalid", func(t *testing.T) {
		c := requestContentTestContext(t, "application/json", []byte(`{"messages":[`))
		_, err := GetRequestBody(c)
		require.NoError(t, err)
		snapshot := RequestContent(c)
		require.NotNil(t, snapshot)
		assert.Equal(t, RequestContentStatusInvalid, snapshot.Status)
		assert.Empty(t, snapshot.Payload)
	})

	t.Run("unsupported", func(t *testing.T) {
		c := requestContentTestContext(t, "application/octet-stream", []byte{0x00, 0x01})
		_, err := GetRequestBody(c)
		require.NoError(t, err)
		snapshot := RequestContent(c)
		require.NotNil(t, snapshot)
		assert.Equal(t, RequestContentStatusUnsupported, snapshot.Status)
	})

	t.Run("bounded_valid_json", func(t *testing.T) {
		t.Setenv(requestContentMaxBytesEnv, "2048")
		long := strings.Repeat("😀\"\\\n", 4000)
		body, err := Marshal(map[string]any{"messages": []any{map[string]any{"role": "user", "content": long}}})
		require.NoError(t, err)
		c := requestContentTestContext(t, "application/json", body)
		_, err = GetRequestBody(c)
		require.NoError(t, err)
		snapshot := RequestContent(c)
		require.NotNil(t, snapshot)
		assert.Equal(t, RequestContentStatusTruncated, snapshot.Status)
		assert.True(t, snapshot.Truncated)
		assert.LessOrEqual(t, len(snapshot.Payload), 2048)
		assert.Equal(t, "object", GetJsonType(snapshot.Payload), "captured payload must stay valid JSON")
		var decoded map[string]any
		require.NoError(t, Unmarshal(snapshot.Payload, &decoded))
		assert.Equal(t, len(snapshot.Payload), snapshot.CapturedBytes)
	})

	t.Run("structured_media_and_credentials", func(t *testing.T) {
		c := requestContentTestContext(t, "application/json", []byte(`{"messages":[{"role":"user","content":[{"type":"text","text":"keep https://example.test/reference"},{"type":"image_url","image_url":{"url":"https://cdn.test/image?token=signed-secret"}},{"type":"input_audio","input_audio":{"data":"encoded-secret","format":"wav"}}],"api_key":"nested-secret","metadata":{"access_token":"metadata-secret"}}]}`))
		_, err := GetRequestBody(c)
		require.NoError(t, err)
		snapshot := RequestContent(c)
		require.NotNil(t, snapshot)
		assert.Equal(t, RequestContentStatusRecorded, snapshot.Status)
		assert.Contains(t, string(snapshot.Payload), "keep https://example.test/reference")
		assert.Contains(t, string(snapshot.Payload), `"role":"user"`)
		assert.Contains(t, string(snapshot.Payload), "[media omitted]")
		for _, secret := range []string{"signed-secret", "encoded-secret", "nested-secret", "metadata-secret"} {
			assert.NotContains(t, string(snapshot.Payload), secret)
		}
	})

	t.Run("disabled", func(t *testing.T) {
		t.Setenv(requestContentEnabledEnv, "false")
		c := requestContentTestContext(t, "application/json", []byte(`{"messages":[{"role":"user","content":"secret"}]}`))
		_, err := GetRequestBody(c)
		require.NoError(t, err)
		snapshot := RequestContent(c)
		require.NotNil(t, snapshot)
		assert.Equal(t, RequestContentStatusDisabled, snapshot.Status)
		assert.Empty(t, snapshot.Payload)
	})
}

func TestRequestContentCaptureMultipartTextFieldsOnly(t *testing.T) {
	previous := GetDiskCacheConfig()
	t.Cleanup(func() { SetDiskCacheConfig(previous) })
	SetDiskCacheConfig(DiskCacheConfig{Enabled: false})
	var payload bytes.Buffer
	writer := multipart.NewWriter(&payload)
	require.NoError(t, writer.WriteField("prompt", "draw a lighthouse"))
	require.NoError(t, writer.WriteField("authorization", "Bearer secret"))
	part, err := writer.CreateFormFile("image", "secret.png")
	require.NoError(t, err)
	_, err = part.Write(bytes.Repeat([]byte("binary"), 1000))
	require.NoError(t, err)
	require.NoError(t, writer.Close())

	c := requestContentTestContext(t, writer.FormDataContentType(), payload.Bytes())
	_, err = GetRequestBody(c)
	require.NoError(t, err)
	snapshot := RequestContent(c)
	require.NotNil(t, snapshot)
	assert.Equal(t, RequestContentStatusRecorded, snapshot.Status)
	assert.JSONEq(t, `{"prompt":"draw a lighthouse"}`, string(snapshot.Payload))
}

func TestRequestContentStringBudget(t *testing.T) {
	for _, tc := range []struct {
		name  string
		input string
	}{
		{name: "ascii", input: strings.Repeat("plain input ", 30)},
		{name: "utf8", input: strings.Repeat("简体中文😀é", 30)},
		{name: "escapes", input: strings.Repeat("<>&\"\\/\b\f\n\r\t\x00\x1f\u2028\u2029😀", 20)},
		{name: "invalid utf8", input: "A\xff\xfe😀B\xe3\x81C\xff\u2029<" + strings.Repeat("語\xfd", 30)},
		{name: "empty string", input: ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, limit := range []int{4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 15, 17, 31, 64, 127, 257, 4096} {
				want, wantTruncated := legacyBoundRequestContentString(tc.input, limit)
				wantJSON, err := Marshal(want)
				require.NoError(t, err)

				budget := limit
				truncated := false
				got := boundRequestContent(tc.input, &budget, 0, &truncated)
				gotJSON, err := Marshal(got)
				require.NoError(t, err)
				assert.Equal(t, want, got, "budget %d", limit)
				assert.Equal(t, string(wantJSON), string(gotJSON), "budget %d", limit)
				assert.Equal(t, limit-len(wantJSON), budget, "budget %d", limit)
				assert.Equal(t, wantTruncated, truncated, "budget %d", limit)
			}
		})
	}
}

// Match the previous prefix selection, including its raw byte upper bound and
// its different treatment of invalid UTF-8 on the untruncated path.
func legacyBoundRequestContentString(value string, limit int) (string, bool) {
	if len(value) <= limit {
		encoded, _ := Marshal(value)
		if len(encoded) <= limit {
			return value, false
		}
	}
	low, high := 0, min(len(value), limit)
	for low < high {
		middle := low + (high-low+1)/2
		candidate := strings.ToValidUTF8(value[:middle], "")
		encoded, _ := Marshal(candidate)
		if len(encoded) <= limit {
			low = middle
		} else {
			high = middle - 1
		}
	}
	return strings.ToValidUTF8(value[:low], ""), true
}

// requestMessageScanMemoryContext installs an immutable memory body without
// enabling raw capture or depending on process-wide disk-cache settings.
func requestMessageScanMemoryContext(t *testing.T, payload []byte) (*gin.Context, BodyStorage) {
	t.Helper()
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	storage := newMemoryStorage(payload)
	c.Set(KeyBodyStorage, storage)
	t.Cleanup(func() { require.NoError(t, storage.Close()) })
	t.Cleanup(func() { CleanupBodyStorage(c) })
	return c, storage
}

// countedMessageScanStorage mimics disk-backed storage while making whole-body
// reads and scanner window sizes observable without allocating a disk fixture.
type countedMessageScanStorage struct {
	BodyStorage
	data         []byte
	snapshotID   uint64
	readerCalls  int
	readerCloses int
	bytesCalls   int
	maxWindow    int
	totalRead    int
}

func (s *countedMessageScanStorage) SnapshotID() uint64 { return s.snapshotID }
func (s *countedMessageScanStorage) Size() int64        { return int64(len(s.data)) }
func (s *countedMessageScanStorage) IsDisk() bool       { return true }

func (s *countedMessageScanStorage) Bytes() ([]byte, error) {
	s.bytesCalls++
	return nil, errors.New("whole-body Bytes must not be called")
}

func (s *countedMessageScanStorage) NewReader() (io.ReadCloser, error) {
	s.readerCalls++
	return &countedMessageScanReader{storage: s, Reader: bytes.NewReader(s.data)}, nil
}

type countedMessageScanReader struct {
	storage *countedMessageScanStorage
	next    int64
	*bytes.Reader
}

func (r *countedMessageScanReader) ReadAt(p []byte, offset int64) (int, error) {
	r.storage.maxWindow = max(r.storage.maxWindow, len(p))
	if offset != r.next {
		return 0, errors.New("message scan repeated or skipped body bytes")
	}
	n, err := r.Reader.ReadAt(p, offset)
	r.next += int64(n)
	r.storage.totalRead += n
	return n, err
}

func (r *countedMessageScanReader) Close() error {
	r.storage.readerCloses++
	return nil
}

func TestGetRequestMessageScanReusesStorageAndMemoryBacking(t *testing.T) {
	payload := []byte(`{"messages":[{"role":"user","content":"memory body"}]}`)
	c, storage := requestMessageScanMemoryContext(t, payload)

	fromStorage, err := GetRequestMessageScan(c, nil)
	require.NoError(t, err)
	require.Len(t, fromStorage.Segments, 1)
	fromNilAgain, err := GetRequestMessageScan(c, nil)
	require.NoError(t, err)
	require.Len(t, fromNilAgain.Segments, 1)
	assert.Same(t, &fromStorage.Segments[0], &fromNilAgain.Segments[0], "repeated storage lookups reuse the cached segment slice")

	backing, err := storage.Bytes()
	require.NoError(t, err)
	fromBacking, err := GetRequestMessageScan(c, backing)
	require.NoError(t, err)
	require.Len(t, fromBacking.Segments, 1)
	assert.Same(t, &fromStorage.Segments[0], &fromBacking.Segments[0], "memory storage's own backing bytes share the nil-body scan")

	anotherContext, _ := requestMessageScanMemoryContext(t, payload)
	another, err := GetRequestMessageScan(anotherContext, nil)
	require.NoError(t, err)
	require.Len(t, another.Segments, 1)
	assert.NotSame(t, &fromStorage.Segments[0], &another.Segments[0], "each request owns its cache even when it shares immutable input bytes")
}

func TestGetRequestMessageScanDiskUsesBoundedReaderAtOnce(t *testing.T) {
	message := `{"role":"user","content":"` + strings.Repeat("bounded scan ", 6000) + `"}`
	payload := []byte(`{"messages":[` + message + `]}`)
	require.Greater(t, len(payload), 32<<10)
	for _, identified := range []bool{true, false} {
		t.Run(map[bool]string{true: "snapshot identity", false: "custom BodyStorage without identity"}[identified], func(t *testing.T) {
			base := newMemoryStorage(payload)
			storage := &countedMessageScanStorage{BodyStorage: base, data: payload, snapshotID: base.SnapshotID()}
			var installed BodyStorage = storage
			wantReads := 1
			if !identified {
				// Embedding only the public BodyStorage interface hides the
				// optional SnapshotID extension, as external implementations do.
				installed = struct{ BodyStorage }{storage}
				wantReads = 2
			}
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Set(KeyBodyStorage, installed)
			t.Cleanup(func() { CleanupBodyStorage(c) })

			first, err := GetRequestMessageScan(c, nil)
			require.NoError(t, err)
			require.Equal(t, "messages", first.Container)
			require.Len(t, first.Segments, 1)
			assert.Equal(t, message, string(first.Segments[0].Bytes(payload)))
			assert.Equal(t, sha256.Sum256([]byte(message)), first.Segments[0].RawSHA256)
			second, err := GetRequestMessageScan(c, nil)
			require.NoError(t, err)
			require.Len(t, second.Segments, 1)
			if identified {
				assert.Same(t, &first.Segments[0], &second.Segments[0], "the cached storage identity avoids a second ReaderAt scan")
			} else {
				assert.Equal(t, first, second)
			}
			assert.Equal(t, wantReads, storage.readerCalls)
			assert.Equal(t, wantReads, storage.readerCloses, "each ReaderAt view is closed after scanning")
			assert.Zero(t, storage.bytesCalls, "disk scanning must not allocate the whole body through Bytes")
			assert.Equal(t, wantReads*len(payload), storage.totalRead, "each scan reads every body byte exactly once")
			assert.Positive(t, storage.maxWindow)
			assert.LessOrEqual(t, storage.maxWindow, 32<<10, "disk scanning uses bounded ReaderAt windows")
		})
	}
}

func TestGetRequestMessageScanConcurrentConsumersShareOneScan(t *testing.T) {
	payload := []byte(`{"messages":[{"role":"user","content":"shared"}]}`)
	base := newMemoryStorage(payload)
	storage := &countedMessageScanStorage{BodyStorage: base, data: payload, snapshotID: base.SnapshotID()}
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Set(KeyBodyStorage, storage)
	t.Cleanup(func() { CleanupBodyStorage(c) })

	var results [2]struct {
		scan msgscan.Scan
		err  error
	}
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range results {
		wg.Go(func() {
			<-start
			results[i].scan, results[i].err = GetRequestMessageScan(c, nil)
		})
	}
	close(start)
	wg.Wait()
	for _, result := range results {
		require.NoError(t, result.err)
		require.Len(t, result.scan.Segments, 1)
	}
	assert.Same(t, &results[0].scan.Segments[0], &results[1].scan.Segments[0])
	assert.Equal(t, 1, storage.readerCalls)
	assert.Equal(t, len(payload), storage.totalRead)
}

func TestGetRequestMessageScanSeparatesForeignBuffersAndReplacement(t *testing.T) {
	c, original := requestMessageScanMemoryContext(t, []byte(`{"messages":[{"role":"user","content":"original"}]}`))
	fromStorage, err := GetRequestMessageScan(c, nil)
	require.NoError(t, err)
	require.Len(t, fromStorage.Segments, 1)

	foreign := []byte(`{"input":[{"role":"assistant","content":"override"}]}`)
	fromForeign, err := GetRequestMessageScan(c, foreign)
	require.NoError(t, err)
	require.Equal(t, "input", fromForeign.Container)
	require.Len(t, fromForeign.Segments, 1)
	require.Equal(t, "assistant", fromForeign.Segments[0].Role)
	foreignAgain, err := GetRequestMessageScan(c, foreign)
	require.NoError(t, err)
	require.Len(t, foreignAgain.Segments, 1)
	assert.Same(t, &fromForeign.Segments[0], &foreignAgain.Segments[0], "the same foreign buffer reuses its scan")

	foreignCopy := append([]byte(nil), foreign...)
	copyScan, err := GetRequestMessageScan(c, foreignCopy)
	require.NoError(t, err)
	require.Len(t, copyScan.Segments, 1)
	assert.Equal(t, fromForeign.Segments, copyScan.Segments)
	assert.NotSame(t, &fromForeign.Segments[0], &copyScan.Segments[0], "equal bytes in another backing buffer have a distinct identity")

	_, err = GetRequestMessageScan(c, []byte{})
	require.Error(t, err, "an explicit empty buffer is invalid JSON, not the installed body or an absent body")

	backToStorage, err := GetRequestMessageScan(c, nil)
	require.NoError(t, err)
	assert.Equal(t, "messages", backToStorage.Container)
	assert.Equal(t, fromStorage.Segments, backToStorage.Segments)

	replacement := newMemoryStorage([]byte(`{"prompt":"replacement"}`))
	SetBodyStorage(c, replacement)
	oldReader, err := original.NewReader()
	require.NoError(t, err, "replacement leaves the previous storage open for its owner")
	require.NoError(t, oldReader.Close())
	require.NoError(t, original.Close())
	afterReplacement, err := GetRequestMessageScan(c, nil)
	require.NoError(t, err)
	require.Len(t, afterReplacement.Segments, 1)
	assert.Equal(t, "prompt", afterReplacement.Container)
	assert.NotSame(t, &fromStorage.Segments[0], &afterReplacement.Segments[0])
	CleanupBodyStorage(c)
	afterCleanup, err := GetRequestMessageScan(c, nil)
	require.NoError(t, err)
	assert.Empty(t, afterCleanup.Segments, "cleanup no longer names the replaced storage")
	_, err = replacement.NewReader()
	assert.ErrorIs(t, err, ErrStorageClosed)
}

func TestGetRequestMessageScanReplacementTracksStorageIdentity(t *testing.T) {
	for _, kind := range []string{"memory", "disk bytes", "disk reader"} {
		t.Run(kind, func(t *testing.T) {
			diskCacheTestFixture(t)
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			t.Cleanup(func() { CleanupBodyStorage(c) })
			var previousHash [32]byte
			var previousID uint64
			for _, content := range []string{"first", "other"} {
				message := `{"role":"user","content":"` + content + `"}`
				payload := []byte(`{"messages":[` + message + `]}`)
				var storage BodyStorage
				var err error
				switch kind {
				case "memory":
					storage = newMemoryStorage(payload)
				case "disk bytes":
					storage, err = newDiskStorage(payload, GetDiskCachePath())
				case "disk reader":
					storage, err = newDiskStorageFromReader(bytes.NewReader(payload), int64(len(payload)), GetDiskCachePath())
				}
				require.NoError(t, err)
				t.Cleanup(func() { require.NoError(t, storage.Close()) })
				identity, ok := storage.(BodySnapshotIdentity)
				require.True(t, ok)
				require.NotZero(t, identity.SnapshotID())
				assert.NotEqual(t, previousID, identity.SnapshotID())
				previousID = identity.SnapshotID()
				// Legacy direct installation must invalidate by snapshot identity
				// even when no explicit scan-drop helper was called.
				c.Set(KeyBodyStorage, storage)
				scan, err := GetRequestMessageScan(c, nil)
				require.NoError(t, err)
				require.Len(t, scan.Segments, 1)
				assert.Equal(t, message, string(scan.Segments[0].Bytes(payload)))
				assert.Equal(t, sha256.Sum256([]byte(message)), scan.Segments[0].RawSHA256)
				assert.NotEqual(t, previousHash, scan.Segments[0].RawSHA256, "equal-length replacement bytes must not reuse the old snapshot's hashes")
				previousHash = scan.Segments[0].RawSHA256
			}
			closed := requestBodyStorage(c)
			require.NoError(t, closed.Close())
			SetBodyStorage(c, closed)
			_, err := GetRequestMessageScan(c, nil)
			require.ErrorIs(t, err, ErrStorageClosed, "a fresh scan respects the installed storage's lifecycle")
		})
	}
}

// streamMessageScanStorage has only the original BodyStorage methods; its
// NewReader deliberately hides ReaderAt to exercise the custom-storage boundary.
type streamMessageScanStorage struct {
	BodyStorage
	readerCalls  int
	readerCloses int
	bytesCalls   int
}

func (s *streamMessageScanStorage) Bytes() ([]byte, error) {
	s.bytesCalls++
	return s.BodyStorage.Bytes()
}

func (s *streamMessageScanStorage) NewReader() (io.ReadCloser, error) {
	s.readerCalls++
	reader, err := s.BodyStorage.NewReader()
	if err != nil {
		return nil, err
	}
	return &streamMessageScanReader{ReadCloser: reader, storage: s}, nil
}

type streamMessageScanReader struct {
	io.ReadCloser
	storage *streamMessageScanStorage
}

func (r *streamMessageScanReader) Close() error {
	r.storage.readerCloses++
	return r.ReadCloser.Close()
}

func TestGetRequestMessageScanStreamOnlyStorageKeepsExplicitBytesUsable(t *testing.T) {
	payload := []byte(`{"messages":[{"role":"user","content":"stream only"}]}`)
	storage := &streamMessageScanStorage{BodyStorage: newMemoryStorage(payload)}
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Set(KeyBodyStorage, storage)
	t.Cleanup(func() { CleanupBodyStorage(c) })

	_, err := GetRequestMessageScan(c, nil)
	require.ErrorIs(t, err, errMessageScanSource)
	assert.Equal(t, 1, storage.readerCalls)
	assert.Equal(t, 1, storage.readerCloses)
	assert.Zero(t, storage.bytesCalls, "unsupported random access must not fall back to materializing the whole storage")
	scan, err := GetRequestMessageScan(c, payload)
	require.NoError(t, err)
	require.Len(t, scan.Segments, 1)
	assert.Equal(t, `{"role":"user","content":"stream only"}`, string(scan.Segments[0].Bytes(payload)))
}

func TestGetRequestMessageScanCleanupDropsExplicitBufferIdentity(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	body := []byte(`{"messages":[{"role":"user","content":"first"}]}`)
	first, err := GetRequestMessageScan(c, body)
	require.NoError(t, err)
	require.Len(t, first.Segments, 1)
	require.Equal(t, `{"role":"user","content":"first"}`, string(first.Segments[0].Bytes(body)))

	CleanupBodyStorage(c)
	copy(body[bytes.Index(body, []byte("first")):], "other")
	afterCleanup, err := GetRequestMessageScan(c, body)
	require.NoError(t, err)
	require.Len(t, afterCleanup.Segments, 1)
	assert.Equal(t, `{"role":"user","content":"other"}`, string(afterCleanup.Segments[0].Bytes(body)))
	assert.NotEqual(t, first.Segments[0].RawSHA256, afterCleanup.Segments[0].RawSHA256)
	assert.NotSame(t, &first.Segments[0], &afterCleanup.Segments[0])
}

func TestBindRequestMessageScanFollowsReplacementStorage(t *testing.T) {
	for _, tc := range []struct {
		name       string
		storedBody string
		bindBody   string
		shared     bool
	}{
		{name: "same body", storedBody: "{\"messages\":[{\"role\":\"user\",\"content\":\"shared\"}]}", bindBody: "{\"messages\":[{\"role\":\"user\",\"content\":\"shared\"}]}", shared: true},
		{name: "different equal length body", storedBody: "{\"messages\":[{\"role\":\"user\",\"content\":\"changed\"}]}", bindBody: "{\"messages\":[{\"role\":\"user\",\"content\":\"initial\"}]}"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			diskCacheTestFixture(t)
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			originalBody := []byte(tc.bindBody)
			original, err := GetRequestMessageScan(c, originalBody)
			require.NoError(t, err)
			require.Len(t, original.Segments, 1)

			replacementBody := []byte(tc.storedBody)
			replacement, err := newDiskStorage(replacementBody, GetDiskCachePath())
			require.NoError(t, err)
			SetBodyStorage(c, replacement)
			bindBody := originalBody
			if !tc.shared {
				bindBody = []byte(tc.bindBody)
			}
			BindRequestMessageScan(c, replacement, bindBody)
			t.Cleanup(func() { CleanupBodyStorage(c) })

			got, err := GetRequestMessageScan(c, nil)
			require.NoError(t, err)
			require.Len(t, got.Segments, 1)
			if tc.shared {
				assert.Same(t, &original.Segments[0], &got.Segments[0], "the scan transfers to the replacement snapshot only for the exact source slice")
			} else {
				assert.NotSame(t, &original.Segments[0], &got.Segments[0])
				assert.Equal(t, sha256.Sum256([]byte("{\"role\":\"user\",\"content\":\"changed\"}")), got.Segments[0].RawSHA256)
			}
		})
	}
}
