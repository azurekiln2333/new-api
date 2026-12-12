package common

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// useProfileTestDir points the profile store at a temporary directory and
// restores every switched global, so tests never touch a real deploy dir.
func useProfileTestDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	previousDir, previousRetention := profileStoreDir, profileRetention
	ResetProfileManagerForTest()
	profileStoreDir = dir
	t.Cleanup(func() {
		ResetProfileManagerForTest()
		profileStoreDir, profileRetention = previousDir, previousRetention
	})
	return dir
}

// waitProfileStatus waits for the real sampler completion, without guessing how
// long heap collection or compression will take on the hosted runner.
func waitProfileStatus(t *testing.T, want string, timeout time.Duration) ProfileJobView {
	t.Helper()
	profileMu.Lock()
	job := profileCurrent
	profileMu.Unlock()
	require.NotNil(t, job)
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-job.completed:
	case <-timer.C:
		t.Fatalf("profile did not complete within %s", timeout)
	}
	view := job.snapshot()
	require.Equal(t, want, view.Status, "%s", view.Error)
	return view
}

// The new setting overrides the legacy alias even when explicitly disabled.
func TestProfileDiagnosticsDisabledByDefault(t *testing.T) {
	for _, test := range []struct {
		name    string
		present bool
		value   string
		legacy  string
		want    bool
	}{
		{name: "default off"},
		{name: "legacy enabled", legacy: "true", want: true},
		{name: "new enabled", present: true, value: "true", want: true},
		{name: "new false overrides legacy", present: true, value: "false", legacy: "true"},
		{name: "new empty overrides legacy", present: true, legacy: "true"},
		{name: "invalid new value stays off", present: true, value: "YES", legacy: "true"},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Setenv(profileEnabledEnv, test.value)
			if !test.present {
				require.NoError(t, os.Unsetenv(profileEnabledEnv))
			}
			t.Setenv("ENABLE_PPROF", test.legacy)
			require.Equal(t, test.want, ProfileDiagnosticsEnabled())
			if !test.want {
				_, err := StartProfileJob(ProfileKindCPU, 1)
				require.ErrorIs(t, err, ErrProfileDisabled)
			}
		})
	}
}

// TestProfileJobRejectsUnsupportedKindOrDuration keeps the entry limited to the
// CPU/allocation profiles the hot path needs, with a fixed ceiling so a console
// request cannot start an unbounded sampling run.
func TestProfileJobRejectsUnsupportedKindOrDuration(t *testing.T) {
	useProfileTestDir(t)
	t.Setenv(profileEnabledEnv, "true")

	for _, kind := range []string{"", "trace", "goroutine", "mutex", "block", "cpu;rm -rf /", "../cpu"} {
		_, err := StartProfileJob(kind, 1)
		require.ErrorIs(t, err, ErrProfileKindNotAllowed, "kind %q", kind)
	}
	for _, duration := range []int{-1, 0, MaxProfileDurationSeconds + 1, 24 * 60 * 60} {
		_, err := StartProfileJob(ProfileKindCPU, duration)
		require.ErrorIs(t, err, ErrProfileDurationOutOfRange, "duration %d", duration)
	}

	// The upper bound itself is accepted.
	job, err := StartProfileJob(ProfileKindCPU, MaxProfileDurationSeconds)
	require.NoError(t, err)
	assert.Equal(t, MaxProfileDurationSeconds, job.DurationSeconds)
	_, err = CancelProfileJob()
	require.NoError(t, err)
	waitProfileStatus(t, ProfileStatusCanceled, 5*time.Second)

	// Snapshot kinds also complete asynchronously.
	for _, kind := range []string{ProfileKindHeap, ProfileKindAllocs} {
		snapshot, err := StartProfileJob(kind, 1)
		require.NoError(t, err, "kind %s", kind)
		assert.Equal(t, kind, snapshot.Kind)
		finished := waitProfileStatus(t, ProfileStatusCompleted, 15*time.Second)
		assert.Equal(t, snapshot.ID, finished.ID)
		assert.Greater(t, finished.Size, int64(0))
		require.NoError(t, DeleteProfileJob(snapshot.ID))
	}
}

// TestProfileJobSingleFlight proves two concurrent console requests cannot start
// competing process-wide CPU profilers.
func TestProfileJobSingleFlight(t *testing.T) {
	useProfileTestDir(t)
	t.Setenv(profileEnabledEnv, "true")

	first, err := StartProfileJob(ProfileKindCPU, 1)
	require.NoError(t, err)
	require.Equal(t, ProfileStatusRunning, first.Status)
	_, err = StartProfileJob(ProfileKindCPU, 1)
	require.ErrorIs(t, err, ErrProfileInProgress)
	_, err = StartProfileJob(ProfileKindHeap, 1)
	require.ErrorIs(t, err, ErrProfileInProgress)

	running, ok := CurrentProfileJob()
	require.True(t, ok)
	assert.Equal(t, first.ID, running.ID)
	assert.Equal(t, ProfileStatusRunning, running.Status)

	_, err = CancelProfileJob()
	require.NoError(t, err)
	waitProfileStatus(t, ProfileStatusCanceled, 5*time.Second)

	next, err := StartProfileJob(ProfileKindHeap, 1)
	require.NoError(t, err, "the slot is reusable after the run ends")
	assert.NotEqual(t, first.ID, next.ID)
	waitProfileStatus(t, ProfileStatusCompleted, 15*time.Second)
	require.NoError(t, DeleteProfileJob(next.ID))
}

// TestProfileJobProducesBoundedOutput runs a real one-second CPU profile and
// checks the produced file is a compressed pprof document within the size cap.
func TestProfileJobProducesBoundedOutput(t *testing.T) {
	dir := useProfileTestDir(t)
	t.Setenv(profileEnabledEnv, "true")

	job, err := StartProfileJob(ProfileKindCPU, 1)
	require.NoError(t, err)
	require.Equal(t, 1, job.DurationSeconds)
	require.Equal(t, ProfileStatusRunning, job.Status)

	reader, running, err := OpenProfileJob(job.ID)
	require.ErrorIs(t, err, ErrProfileNotReady)
	require.Nil(t, reader)
	require.Equal(t, ProfileStatusRunning, running.Status)

	finished := waitProfileStatus(t, ProfileStatusCompleted, 15*time.Second)
	assert.Greater(t, finished.Size, int64(0))
	assert.LessOrEqual(t, finished.Size, int64(MaxProfileFileBytes))
	require.NotNil(t, finished.FinishedAt)
	require.NotNil(t, finished.ExpiresAt)
	assert.WithinDuration(t, time.Now().Add(profileRetention), *finished.ExpiresAt, 30*time.Second)

	reader, finished, err = OpenProfileJob(job.ID)
	require.NoError(t, err)
	defer reader.Close()
	content, err := io.ReadAll(reader)
	require.NoError(t, err)
	require.NoError(t, reader.Close())
	assert.Len(t, content, int(finished.Size))
	require.GreaterOrEqual(t, len(content), 2)
	assert.Equal(t, byte(0x1f), content[0], "pprof output is gzip compressed")
	assert.Equal(t, byte(0x8b), content[1])

	entries, err := os.ReadDir(filepath.Join(dir, profileStoreSubdir))
	require.NoError(t, err)
	require.Len(t, entries, 1)

	require.NoError(t, DeleteProfileJob(job.ID))
	_, _, err = OpenProfileJob(job.ID)
	require.ErrorIs(t, err, ErrProfileNotFound)
	entries, err = os.ReadDir(filepath.Join(dir, profileStoreSubdir))
	require.NoError(t, err)
	assert.Empty(t, entries, "deleting a job removes its file")
	_, ok := CurrentProfileJob()
	assert.False(t, ok)
}

func TestProfileFileWriterBoundary(t *testing.T) {
	var output bytes.Buffer
	writer := &profileFileWriter{writer: &output, remaining: 4}
	n, err := writer.Write([]byte("1234"))
	require.NoError(t, err, "the exact boundary is allowed")
	assert.Equal(t, 4, n)
	n, err = writer.Write([]byte("5"))
	assert.ErrorIs(t, err, errProfileSizeLimit)
	assert.Zero(t, n)
	assert.Equal(t, "1234", output.String())
}

type profileZeroReader struct{}

func (profileZeroReader) Read(data []byte) (int, error) {
	clear(data)
	return len(data), nil
}

func TestProfileSamplersEnforceOutputLimitDuringWrite(t *testing.T) {
	for _, kind := range []string{ProfileKindCPU, ProfileKindHeap, ProfileKindAllocs} {
		t.Run(kind, func(t *testing.T) {
			dir := useProfileTestDir(t)
			t.Setenv(profileEnabledEnv, "true")
			previousStart, previousStop, previousSnapshot := profileStartCPU, profileStopCPU, profileWriteSnapshot
			t.Cleanup(func() {
				ResetProfileManagerForTest()
				profileStartCPU, profileStopCPU, profileWriteSnapshot = previousStart, previousStop, previousSnapshot
			})
			type writeResult struct {
				copied      int64
				copyErr     error
				overflowN   int
				overflowErr error
				retryN      int
				retryErr    error
				size        int64
				statErr     error
			}
			results := make(chan writeResult, 1)
			sample := func(writer io.Writer) error {
				var result writeResult
				result.copied, result.copyErr = io.CopyN(writer, profileZeroReader{}, MaxProfileFileBytes-1)
				result.overflowN, result.overflowErr = writer.Write([]byte{1, 2})
				result.retryN, result.retryErr = writer.Write([]byte{3})
				// Query the open file handle: Windows directory-entry metadata
				// can retain its pre-write size until the writer is closed.
				info, err := writer.(*profileFileWriter).writer.(*os.File).Stat()
				result.statErr = err
				if err == nil {
					result.size = info.Size()
				}
				results <- result
				// CPU sampling ignores writer errors; the manager must retain them.
				return nil
			}
			profileStartCPU = sample
			profileStopCPU = func() {}
			profileWriteSnapshot = func(_ string, writer io.Writer) error { return sample(writer) }

			job, err := StartProfileJob(kind, 1)
			require.NoError(t, err)
			finished := waitProfileStatus(t, ProfileStatusFailed, 15*time.Second)
			result := <-results
			require.NoError(t, result.copyErr)
			assert.Equal(t, int64(MaxProfileFileBytes-1), result.copied)
			assert.Equal(t, 1, result.overflowN, "only the last permitted byte is written")
			assert.ErrorIs(t, result.overflowErr, errProfileSizeLimit)
			assert.Zero(t, result.retryN)
			assert.ErrorIs(t, result.retryErr, errProfileSizeLimit)
			require.NoError(t, result.statErr)
			assert.Equal(t, int64(MaxProfileFileBytes), result.size, "the on-disk file is capped before cleanup")
			assert.Equal(t, "profile file exceeded the size limit", finished.Error)
			_, _, err = OpenProfileJob(job.ID)
			assert.ErrorIs(t, err, ErrProfileNotReady)
			entries, err := os.ReadDir(filepath.Join(dir, profileStoreSubdir))
			require.NoError(t, err)
			assert.Empty(t, entries, "failed profile output is removed")
			acquired := acquireCPUProfile()
			assert.True(t, acquired, "failed sampling releases CPU ownership")
			if acquired {
				releaseCPUProfile()
			}
		})
	}
}

// TestProfileJobCancelDropsPartialOutput proves a canceled run leaves no
// half-written profile that could be mistaken for a complete one.
func TestProfileJobCancelDropsPartialOutput(t *testing.T) {
	dir := useProfileTestDir(t)
	t.Setenv(profileEnabledEnv, "true")

	job, err := StartProfileJob(ProfileKindCPU, MaxProfileDurationSeconds)
	require.NoError(t, err)
	canceled, err := CancelProfileJob()
	require.NoError(t, err)
	assert.Equal(t, ProfileStatusCanceled, canceled.Status)
	assert.Equal(t, job.ID, canceled.ID)
	assert.Zero(t, canceled.Size)

	_, _, err = OpenProfileJob(job.ID)
	require.ErrorIs(t, err, ErrProfileNotReady)

	_, err = os.Stat(filepath.Join(dir, profileStoreSubdir, job.ID+".pprof"))
	assert.True(t, os.IsNotExist(err), "canceled output is removed")

	_, err = CancelProfileJob()
	require.ErrorIs(t, err, ErrProfileNotFound, "nothing left to cancel")
}

// TestProfileJobReplacesPreviousRun keeps at most one retained sample so the
// 2 GB node cannot accumulate profiles.
func TestProfileJobReplacesPreviousRun(t *testing.T) {
	dir := useProfileTestDir(t)
	t.Setenv(profileEnabledEnv, "true")

	first, err := StartProfileJob(ProfileKindHeap, 1)
	require.NoError(t, err)
	waitProfileStatus(t, ProfileStatusCompleted, 15*time.Second)

	second, err := StartProfileJob(ProfileKindHeap, 1)
	require.NoError(t, err)
	require.NotEqual(t, first.ID, second.ID)
	waitProfileStatus(t, ProfileStatusCompleted, 15*time.Second)

	entries, err := os.ReadDir(filepath.Join(dir, profileStoreSubdir))
	require.NoError(t, err)
	require.Len(t, entries, 1, "the previous sample file is cleaned up")
	assert.Equal(t, second.ID+".pprof", entries[0].Name())
}

// TestProfileJobExpiresStaleOutput drops a sample that outlived its retention so
// repeated debugging sessions do not fill the disk.
func TestProfileJobExpiresStaleOutput(t *testing.T) {
	dir := useProfileTestDir(t)
	t.Setenv(profileEnabledEnv, "true")

	job, err := StartProfileJob(ProfileKindHeap, 1)
	require.NoError(t, err)
	finished := waitProfileStatus(t, ProfileStatusCompleted, 15*time.Second)
	require.NotNil(t, finished.FinishedAt)
	require.NotNil(t, finished.ExpiresAt)
	assert.Equal(t, finished.FinishedAt.Add(profileRetention), *finished.ExpiresAt)
	// Advance the stored deadline without sleeps or retroactively changing the
	// retention configuration captured by an already completed job.
	profileMu.Lock()
	expired := time.Now().Add(-time.Second)
	profileCurrent.view.ExpiresAt = &expired
	profileMu.Unlock()

	_, ok := CurrentProfileJob()
	assert.False(t, ok, "an expired sample is no longer reported")
	_, _, err = OpenProfileJob(job.ID)
	require.ErrorIs(t, err, ErrProfileNotFound)
	entries, err := os.ReadDir(filepath.Join(dir, profileStoreSubdir))
	require.NoError(t, err)
	assert.Empty(t, entries)
}

// TestProfileDiagnosticsCoexistWithLegacyMonitor proves the automatic monitor
// and a console sample share one process-wide CPU profiler instead of racing for
// runtime/pprof's global state.
func TestProfileDiagnosticsCoexistWithLegacyMonitor(t *testing.T) {
	useProfileTestDir(t)
	t.Setenv(profileEnabledEnv, "true")

	job, err := StartProfileJob(ProfileKindCPU, 1)
	require.NoError(t, err)
	assert.Equal(t, ProfileKindCPU, job.Kind)
	assert.False(t, acquireCPUProfile(), "the console job owns the profiler now")

	_, err = CancelProfileJob()
	require.NoError(t, err)
	waitProfileStatus(t, ProfileStatusCanceled, 5*time.Second)
	assert.True(t, acquireCPUProfile(), "ownership is released when the job ends")
	releaseCPUProfile()

	// The automatic monitor always gets the profiler back after a console run.
	assert.True(t, acquireCPUProfile())
	releaseCPUProfile()
}

// StartPyroScope starts a process-lifetime collector and intentionally exposes no
// stop API. Isolate each ownership order in a child test process so its real CPU
// sampler and upload workers cannot outlive the fixture in another test.
func TestProfileDiagnosticsPyroscopeCPUOwnership(t *testing.T) {
	const childEnv = "NEW_API_TEST_PROFILE_PYROSCOPE_OWNER"
	owner := os.Getenv(childEnv)
	if owner == "" {
		for _, first := range []string{"pyroscope", "diagnostics"} {
			t.Run(first+" first", func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
				defer cancel()
				command := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestProfileDiagnosticsPyroscopeCPUOwnership$", "-test.count=1")
				command.Env = append(os.Environ(), childEnv+"="+first)
				output, err := command.CombinedOutput()
				require.NoError(t, err, "%s", output)
			})
		}
		return
	}

	useProfileTestDir(t)
	// The collector can defer its first upload by a second interval. Keep the
	// real upload assertion independent of its production 15-second cadence.
	previousUploadRate := pyroscopeUploadRate
	pyroscopeUploadRate = 500 * time.Millisecond
	t.Cleanup(func() { pyroscopeUploadRate = previousUploadRate })
	t.Setenv(profileEnabledEnv, "true")
	t.Setenv("PYROSCOPE_URL", "%")
	t.Setenv("PYROSCOPE_ADHOC_SERVER_ADDRESS", "")
	require.NoError(t, os.Unsetenv("PYROSCOPE_ADHOC_SERVER_ADDRESS"))
	t.Setenv("PYROSCOPE_APP_NAME", "new-api-profile-test")
	t.Setenv("PYROSCOPE_BASIC_AUTH_USER", "")
	t.Setenv("PYROSCOPE_BASIC_AUTH_PASSWORD", "")
	t.Setenv("PYROSCOPE_MUTEX_RATE", "0")
	t.Setenv("PYROSCOPE_BLOCK_RATE", "0")

	cpuUploaded := make(chan []byte, 1)
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Query().Get("units") != "samples" {
			_, _ = io.Copy(io.Discard, request.Body)
			writer.WriteHeader(http.StatusOK)
			return
		}
		file, _, err := request.FormFile("profile")
		if err != nil {
			writer.WriteHeader(http.StatusBadRequest)
			return
		}
		defer file.Close()
		defer request.MultipartForm.RemoveAll()
		data, err := io.ReadAll(file)
		if err != nil {
			writer.WriteHeader(http.StatusBadRequest)
			return
		}
		select {
		case cpuUploaded <- data:
		default:
		}
		writer.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	// A failed Pyroscope startup must not retain process CPU ownership.
	require.Error(t, StartPyroScope())
	t.Setenv("PYROSCOPE_URL", server.URL)
	if owner == "diagnostics" {
		_, err := StartProfileJob(ProfileKindCPU, MaxProfileDurationSeconds)
		require.NoError(t, err)
		require.ErrorIs(t, StartPyroScope(), ErrProfileInProgress, "continuous profiling must not interrupt a running diagnostic job")
		_, err = CancelProfileJob()
		require.NoError(t, err)
		require.NoError(t, StartPyroScope(), "Pyroscope can start after diagnostics releases the CPU sampler")
		_, err = StartProfileJob(ProfileKindCPU, 1)
		require.ErrorIs(t, err, ErrProfileInProgress)
		return
	}

	require.Equal(t, "pyroscope", owner)
	require.NoError(t, StartPyroScope())
	_, err := StartProfileJob(ProfileKindCPU, 1)
	require.ErrorIs(t, err, ErrProfileInProgress, "continuous CPU profiling returns a conflict instead of racing runtime/pprof")
	for _, kind := range []string{ProfileKindHeap, ProfileKindAllocs} {
		job, err := StartProfileJob(kind, 1)
		require.NoError(t, err, "CPU ownership must not block %s snapshots", kind)
		waitProfileStatus(t, ProfileStatusCompleted, 15*time.Second)
		require.NoError(t, DeleteProfileJob(job.ID))
	}
	select {
	case data := <-cpuUploaded:
		require.Greater(t, len(data), 2)
		assert.Equal(t, []byte{0x1f, 0x8b}, data[:2], "Pyroscope keeps uploading its CPU pprof")
	case <-time.After(30 * time.Second):
		t.Fatal("Pyroscope did not upload its CPU profile")
	}
	_, err = StartProfileJob(ProfileKindCPU, 1)
	assert.ErrorIs(t, err, ErrProfileInProgress, "continuous CPU ownership persists after a snapshot upload")
}

func TestProfileJobUnknownID(t *testing.T) {
	useProfileTestDir(t)
	t.Setenv(profileEnabledEnv, "true")

	_, _, err := OpenProfileJob("does-not-exist")
	require.ErrorIs(t, err, ErrProfileNotFound)
	require.ErrorIs(t, DeleteProfileJob("does-not-exist"), ErrProfileNotFound)
	_, err = CancelProfileJob()
	require.ErrorIs(t, err, ErrProfileNotFound)
}

func TestProfileDiagnosticsDisabledStillReportsNoJob(t *testing.T) {
	useProfileTestDir(t)
	t.Setenv(profileEnabledEnv, "")

	_, ok := CurrentProfileJob()
	assert.False(t, ok)
	require.ErrorIs(t, DeleteProfileJob("anything"), ErrProfileDisabled)
	_, _, err := OpenProfileJob("anything")
	require.ErrorIs(t, err, ErrProfileDisabled)
}

func TestProfileFailedReplacementKeepsPreviousSample(t *testing.T) {
	useProfileTestDir(t)
	t.Setenv(profileEnabledEnv, "true")
	first, err := StartProfileJob(ProfileKindHeap, 1)
	require.NoError(t, err)
	waitProfileStatus(t, ProfileStatusCompleted, 15*time.Second)

	// A legacy monitor already owning the profiler must not destroy the last
	// downloadable sample when the new CPU request is rejected.
	require.True(t, acquireCPUProfile())
	t.Cleanup(releaseCPUProfile)
	_, err = StartProfileJob(ProfileKindCPU, 1)
	require.ErrorIs(t, err, ErrProfileInProgress)
	current, ok := CurrentProfileJob()
	require.True(t, ok)
	assert.Equal(t, first.ID, current.ID)
	reader, _, err := OpenProfileJob(first.ID)
	require.NoError(t, err)
	defer reader.Close()
	content, err := io.ReadAll(reader)
	require.NoError(t, err)
	assert.NotEmpty(t, content)
}

func TestProfileConcurrentStartAndCancel(t *testing.T) {
	dir := useProfileTestDir(t)
	t.Setenv(profileEnabledEnv, "true")
	type result struct {
		view ProfileJobView
		err  error
	}
	started := make(chan result, 2)
	start := make(chan struct{})
	var group sync.WaitGroup
	for range 2 {
		group.Go(func() {
			<-start
			view, err := StartProfileJob(ProfileKindCPU, MaxProfileDurationSeconds)
			started <- result{view: view, err: err}
		})
	}
	close(start)
	group.Wait()
	close(started)
	successes := 0
	for item := range started {
		if item.err == nil {
			successes++
			assert.Equal(t, ProfileStatusRunning, item.view.Status)
		} else {
			assert.ErrorIs(t, item.err, ErrProfileInProgress)
		}
	}
	require.Equal(t, 1, successes, "only one concurrent caller can start a sample")
	entries, err := os.ReadDir(filepath.Join(dir, profileStoreSubdir))
	require.NoError(t, err)
	require.Len(t, entries, 1)

	canceled := make(chan result, 2)
	cancel := make(chan struct{})
	for range 2 {
		group.Go(func() {
			<-cancel
			view, err := CancelProfileJob()
			canceled <- result{view: view, err: err}
		})
	}
	close(cancel)
	group.Wait()
	close(canceled)
	successes = 0
	for item := range canceled {
		if item.err == nil {
			successes++
			assert.Equal(t, ProfileStatusCanceled, item.view.Status)
		} else {
			assert.ErrorIs(t, item.err, ErrProfileNotFound)
		}
	}
	assert.Positive(t, successes)
	entries, err = os.ReadDir(filepath.Join(dir, profileStoreSubdir))
	require.NoError(t, err)
	assert.Empty(t, entries, "concurrent cancels remove partial output once")
}

func TestProfileOrphanCleanupAfterRestart(t *testing.T) {
	dir := useProfileTestDir(t)
	store := filepath.Join(dir, profileStoreSubdir)
	require.NoError(t, os.MkdirAll(store, 0o700))
	old := time.Now().Add(-2 * time.Hour)
	// No in-memory job owns these files, exactly as after a process restart.
	var stalePaths []string
	for index := range profileCleanupBatch + 1 {
		path := filepath.Join(store, fmt.Sprintf("%032x.pprof", index))
		require.NoError(t, os.WriteFile(path, []byte("stale profile"), 0o600))
		require.NoError(t, os.Chtimes(path, old, old))
		stalePaths = append(stalePaths, path)
	}
	fresh := filepath.Join(store, strings.Repeat("f", 32)+".pprof")
	require.NoError(t, os.WriteFile(fresh, []byte("fresh partial"), 0o600))
	unrelated := filepath.Join(store, "operator-notes.txt")
	require.NoError(t, os.WriteFile(unrelated, []byte("retain"), 0o600))
	require.NoError(t, os.Chtimes(unrelated, old, old))
	nested := filepath.Join(store, strings.Repeat("e", 32)+".pprof")
	require.NoError(t, os.Mkdir(nested, 0o700))
	require.NoError(t, os.Chtimes(nested, old, old))

	_, ok := CurrentProfileJob()
	assert.False(t, ok)
	remaining := 0
	for _, path := range stalePaths {
		if _, err := os.Stat(path); err == nil {
			remaining++
		} else {
			require.True(t, os.IsNotExist(err))
		}
	}
	assert.Positive(t, remaining, "one cleanup pass has bounded work")
	CurrentProfileJob()
	for _, path := range stalePaths {
		_, err := os.Stat(path)
		assert.True(t, os.IsNotExist(err), path)
	}
	for _, path := range []string{fresh, unrelated, nested} {
		_, err := os.Lstat(path)
		assert.NoError(t, err, "fresh, unrelated and directory entries survive")
	}
}

func TestProfileCleanupKeepsRunningSample(t *testing.T) {
	dir := useProfileTestDir(t)
	t.Setenv(profileEnabledEnv, "true")
	job, err := StartProfileJob(ProfileKindCPU, MaxProfileDurationSeconds)
	require.NoError(t, err)
	path := filepath.Join(dir, profileStoreSubdir, job.ID+".pprof")
	old := time.Now().Add(-2 * time.Hour)
	require.NoError(t, os.Chtimes(path, old, old))
	current, ok := CurrentProfileJob()
	require.True(t, ok)
	assert.Equal(t, job.ID, current.ID)
	_, err = os.Stat(path)
	require.NoError(t, err, "cleanup must protect the active writer regardless of mtime")
	_, err = CancelProfileJob()
	require.NoError(t, err)
}

func TestProfileStoreDoesNotFollowSymlinks(t *testing.T) {
	dir := useProfileTestDir(t)
	t.Setenv(profileEnabledEnv, "true")
	store := filepath.Join(dir, profileStoreSubdir)
	require.NoError(t, os.MkdirAll(store, 0o700))
	target := filepath.Join(t.TempDir(), "retain.txt")
	require.NoError(t, os.WriteFile(target, []byte("outside profile store"), 0o600))
	old := time.Now().Add(-2 * time.Hour)
	require.NoError(t, os.Chtimes(target, old, old))
	link := filepath.Join(store, strings.Repeat("a", 32)+".pprof")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlink creation is unavailable: %v", err)
	}
	CurrentProfileJob()
	info, err := os.Lstat(link)
	require.NoError(t, err)
	assert.NotZero(t, info.Mode()&os.ModeSymlink)
	content, err := os.ReadFile(target)
	require.NoError(t, err)
	assert.Equal(t, "outside profile store", string(content))

	// A substituted diagnostics directory must not redirect profile writes.
	linkedBase := filepath.Join(t.TempDir(), "linked")
	require.NoError(t, os.Symlink(dir, linkedBase))
	profileStoreDir = linkedBase
	_, err = StartProfileJob(ProfileKindHeap, 1)
	require.Error(t, err)
	_, ok := CurrentProfileJob()
	assert.False(t, ok)
}
