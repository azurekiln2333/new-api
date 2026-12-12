package common

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"runtime/pprof"
	"strings"
	"sync"
	"time"
)

const (
	ProfileKindCPU    = "cpu"
	ProfileKindHeap   = "heap"
	ProfileKindAllocs = "allocs"

	MaxProfileDurationSeconds = 600
	MaxProfileFileBytes       = 64 << 20

	profileEnabledEnv   = "ENABLE_PPROF_DIAGNOSTICS"
	profileStoreSubdir  = "pprof-diagnostics"
	profileCleanupBatch = 64

	ProfileStatusRunning   = "running"
	ProfileStatusCompleted = "completed"
	ProfileStatusCanceled  = "canceled"
	ProfileStatusFailed    = "failed"
)

var (
	ErrProfileDisabled           = errors.New("profile diagnostics are disabled")
	ErrProfileKindNotAllowed     = errors.New("profile kind is not allowed")
	ErrProfileDurationOutOfRange = errors.New("profile duration is out of range")
	ErrProfileInProgress         = errors.New("a profile is already running")
	ErrProfileNotReady           = errors.New("profile is not ready")
	ErrProfileNotFound           = errors.New("profile not found")
	errProfileSizeLimit          = errors.New("profile file exceeded the size limit")

	// Empty uses the configured body-cache directory. Tests override only this
	// diagnostics subdirectory and restore it after all sampler work has ended.
	profileStoreDir  string
	profileRetention = 30 * time.Minute
)

var profileStartCPU = pprof.StartCPUProfile
var profileStopCPU = pprof.StopCPUProfile
var profileWriteSnapshot = func(kind string, writer io.Writer) error {
	return pprof.Lookup(kind).WriteTo(writer, 0)
}

func ProfileDiagnosticsEnabled() bool {
	if _, present := os.LookupEnv(profileEnabledEnv); present {
		return GetEnvOrDefaultBool(profileEnabledEnv, false)
	}
	return GetEnvOrDefaultBool("ENABLE_PPROF", false)
}

// ProfileJobView contains no filesystem paths or profile content.
type ProfileJobView struct {
	ID              string     `json:"id"`
	Kind            string     `json:"kind"`
	Status          string     `json:"status"`
	StartedAt       time.Time  `json:"started_at"`
	FinishedAt      *time.Time `json:"finished_at,omitempty"`
	ExpiresAt       *time.Time `json:"expires_at,omitempty"`
	DurationSeconds int        `json:"duration_seconds"`
	Size            int64      `json:"size"`
	Error           string     `json:"error,omitempty"`
}

type profileJob struct {
	view      ProfileJobView
	kind      string
	root      *os.Root
	name      string
	stop      func() error
	cancel    chan struct{}
	completed chan struct{}
	retention time.Duration
}

// profileFileWriter bounds disk usage while the sampler is writing. Retain the
// first error because the CPU profiler does not return its writer's errors.
type profileFileWriter struct {
	writer    io.Writer
	remaining int64
	err       error
}

func (w *profileFileWriter) Write(data []byte) (int, error) {
	if w.err != nil {
		return 0, w.err
	}
	overLimit := int64(len(data)) > w.remaining
	if overLimit {
		data = data[:w.remaining]
	}
	n, err := w.writer.Write(data)
	w.remaining -= int64(n)
	if err == nil && n != len(data) {
		err = io.ErrShortWrite
	}
	if err == nil && overLimit {
		err = errProfileSizeLimit
	}
	w.err = err
	return n, err
}

var (
	profileMu      sync.Mutex
	profileCurrent *profileJob
	profileRunning bool
	// Diagnostic jobs, the legacy monitor and Pyroscope share one CPU sampler.
	// Pyroscope owns it for its process-lifetime collection, not just until its
	// next upload; diagnostics then return the existing in-progress conflict.
	// All ownership changes hold profileMu.
	cpuProfileOwner bool

	// Retain a bounded cursor so cleanup advances past fresh/unrelated files.
	profileCleanupPath   string
	profileCleanupRoot   *os.Root
	profileCleanupCursor *os.File
)

func acquireCPUProfile() bool {
	profileMu.Lock()
	defer profileMu.Unlock()
	if cpuProfileOwner {
		return false
	}
	cpuProfileOwner = true
	return true
}

func releaseCPUProfile() {
	profileMu.Lock()
	cpuProfileOwner = false
	profileMu.Unlock()
}

func profileStorePath() string {
	dir := profileStoreDir
	if dir == "" {
		dir = GetDiskCacheDir()
	}
	return filepath.Join(dir, profileStoreSubdir)
}

// StartProfileJob publishes the sampler before returning. Heap and allocation
// collection, including runtime.GC, always run on the job goroutine.
func StartProfileJob(kind string, durationSeconds int) (ProfileJobView, error) {
	if !ProfileDiagnosticsEnabled() {
		return ProfileJobView{}, ErrProfileDisabled
	}
	normalized, ok := normalizeProfileKind(kind)
	if !ok {
		return ProfileJobView{}, ErrProfileKindNotAllowed
	}
	if durationSeconds < 1 || durationSeconds > MaxProfileDurationSeconds {
		return ProfileJobView{}, ErrProfileDurationOutOfRange
	}

	profileMu.Lock()
	defer profileMu.Unlock()
	if profileRunning || normalized == ProfileKindCPU && cpuProfileOwner {
		return ProfileJobView{}, ErrProfileInProgress
	}

	rawID := make([]byte, 16)
	if _, err := rand.Read(rawID); err != nil {
		return ProfileJobView{}, err
	}
	id := hex.EncodeToString(rawID)
	dir, err := filepath.Abs(profileStorePath())
	if err != nil {
		return ProfileJobView{}, err
	}
	// Reuse the anchored-directory walker, which refuses symlinked ancestors.
	// Job reads and deletes continue through this exact directory handle.
	root, err := openDiskCacheRoot(dir, true)
	if err != nil {
		return ProfileJobView{}, fmt.Errorf("open profile directory: %w", err)
	}
	_ = cleanupProfileFilesLocked(time.Now())
	name := id + ".pprof"
	file, err := root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		_ = root.Close()
		return ProfileJobView{}, fmt.Errorf("create profile file: %w", err)
	}

	job := &profileJob{
		view: ProfileJobView{
			ID: id, Kind: normalized, Status: ProfileStatusRunning,
			StartedAt: time.Now(), DurationSeconds: durationSeconds,
		},
		kind: normalized, root: root, name: name,
		cancel: make(chan struct{}), completed: make(chan struct{}),
		retention: profileRetention,
	}
	writer := &profileFileWriter{writer: file, remaining: MaxProfileFileBytes}
	if normalized == ProfileKindCPU {
		cpuProfileOwner = true
		if err := profileStartCPU(writer); err != nil {
			cpuProfileOwner = false
			_ = file.Close()
			_ = root.Remove(name)
			_ = root.Close()
			return ProfileJobView{}, fmt.Errorf("start cpu profile: %w", err)
		}
		job.stop = func() error {
			profileStopCPU()
			releaseCPUProfile()
			return errors.Join(writer.err, file.Close())
		}
	} else {
		job.stop = func() error {
			if normalized == ProfileKindHeap {
				runtime.GC()
			}
			err := profileWriteSnapshot(normalized, writer)
			return errors.Join(err, writer.err, file.Close())
		}
	}

	// A failed file/profile start keeps the last completed sample readable.
	if previous := profileCurrent; previous != nil {
		_ = previous.root.Remove(previous.name)
		_ = previous.root.Close()
	}
	profileCurrent = job
	profileRunning = true
	go job.run(time.Duration(durationSeconds) * time.Second)
	return job.view, nil
}

func (j *profileJob) snapshot() ProfileJobView {
	profileMu.Lock()
	defer profileMu.Unlock()
	return j.view
}

func (j *profileJob) run(duration time.Duration) {
	if j.kind == ProfileKindCPU {
		timer := time.NewTimer(duration)
		defer timer.Stop()
		select {
		case <-timer.C:
		case <-j.cancel:
		}
	}
	stopErr := j.stop()
	finished := time.Now()

	profileMu.Lock()
	defer profileMu.Unlock()
	view := j.view
	view.FinishedAt = &finished
	info, statErr := j.root.Lstat(j.name)
	select {
	case <-j.cancel:
		// Cancellation accepted before completion also drops snapshot output
		// already being written. A running GC itself cannot be interrupted.
		view.Status = ProfileStatusCanceled
		_ = j.root.Remove(j.name)
	default:
		switch {
		case errors.Is(stopErr, errProfileSizeLimit):
			view.Status = ProfileStatusFailed
			view.Error = "profile file exceeded the size limit"
			_ = j.root.Remove(j.name)
		case stopErr != nil:
			view.Status = ProfileStatusFailed
			view.Error = "failed to finish the profile"
			_ = j.root.Remove(j.name)
		case statErr != nil || !info.Mode().IsRegular():
			view.Status = ProfileStatusFailed
			view.Error = "failed to read the profile file"
		case info.Size() > MaxProfileFileBytes:
			view.Status = ProfileStatusFailed
			view.Error = "profile file exceeded the size limit"
			_ = j.root.Remove(j.name)
		default:
			view.Status = ProfileStatusCompleted
			view.Size = info.Size()
			expires := finished.Add(j.retention)
			view.ExpiresAt = &expires
		}
	}
	j.view = view
	profileRunning = false
	close(j.completed)
}

func normalizeProfileKind(kind string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case ProfileKindCPU:
		return ProfileKindCPU, true
	case ProfileKindHeap:
		return ProfileKindHeap, true
	case ProfileKindAllocs:
		return ProfileKindAllocs, true
	}
	return "", false
}

func CurrentProfileJob() (ProfileJobView, bool) {
	profileMu.Lock()
	defer profileMu.Unlock()
	dropExpiredProfileLocked(time.Now())
	_ = cleanupProfileFilesLocked(time.Now())
	if profileCurrent == nil {
		return ProfileJobView{}, false
	}
	return profileCurrent.view, true
}

func dropExpiredProfileLocked(now time.Time) {
	job := profileCurrent
	if job == nil || job.view.Status == ProfileStatusRunning || job.view.ExpiresAt == nil || now.Before(*job.view.ExpiresAt) {
		return
	}
	if err := job.root.Remove(job.name); err != nil && !os.IsNotExist(err) {
		return
	}
	_ = job.root.Close()
	profileCurrent = nil
}

// cleanupProfileFilesLocked visits at most one directory page and never follows
// entries or directory symlinks. After restart, only stale regular files whose
// names match the manager's random IDs are eligible. Current jobs are protected
// regardless of mtime, and a grace window protects recent partial output.
func cleanupProfileFilesLocked(now time.Time) error {
	dir, err := filepath.Abs(profileStorePath())
	if err != nil {
		return err
	}
	if profileCleanupPath != dir || profileCleanupCursor == nil {
		if profileCleanupCursor != nil {
			_ = profileCleanupCursor.Close()
		}
		if profileCleanupRoot != nil {
			_ = profileCleanupRoot.Close()
		}
		profileCleanupCursor, profileCleanupRoot = nil, nil
		profileCleanupPath = dir
		root, err := openDiskCacheRoot(dir, false)
		if err != nil {
			return err
		}
		cursor, err := root.Open(".")
		if err != nil {
			_ = root.Close()
			return err
		}
		profileCleanupRoot, profileCleanupCursor = root, cursor
	}
	entries, readErr := profileCleanupCursor.ReadDir(profileCleanupBatch)
	cutoff := now.Add(-max(profileRetention, (MaxProfileDurationSeconds+60)*time.Second))
	var removeErr error
	for _, entry := range entries {
		name := entry.Name()
		stem, ok := strings.CutSuffix(name, ".pprof")
		if !ok || len(stem) != 32 || strings.Trim(stem, "0123456789abcdef") != "" {
			continue
		}
		if profileCurrent != nil && profileCurrent.name == name {
			continue
		}
		info, err := profileCleanupRoot.Lstat(name)
		if err != nil || !info.Mode().IsRegular() || !info.ModTime().Before(cutoff) {
			continue
		}
		if err := profileCleanupRoot.Remove(name); err != nil && !os.IsNotExist(err) {
			removeErr = err
		}
	}
	if readErr != nil {
		_ = profileCleanupCursor.Close()
		_ = profileCleanupRoot.Close()
		profileCleanupCursor, profileCleanupRoot = nil, nil
		if readErr != io.EOF {
			return readErr
		}
	}
	return removeErr
}

// Opening and retiring samples hold the same lock, so deletion/replacement
// cannot turn a successful lookup into a stale filesystem-path read.
func OpenProfileJob(id string) (*os.File, ProfileJobView, error) {
	if !ProfileDiagnosticsEnabled() {
		return nil, ProfileJobView{}, ErrProfileDisabled
	}
	profileMu.Lock()
	defer profileMu.Unlock()
	dropExpiredProfileLocked(time.Now())
	job := profileCurrent
	if job == nil || job.view.ID != id {
		return nil, ProfileJobView{}, ErrProfileNotFound
	}
	if job.view.Status != ProfileStatusCompleted {
		return nil, job.view, ErrProfileNotReady
	}
	info, err := job.root.Lstat(job.name)
	if err != nil || !info.Mode().IsRegular() {
		return nil, job.view, ErrProfileNotFound
	}
	file, err := job.root.Open(job.name)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, job.view, ErrProfileNotFound
		}
		return nil, job.view, err
	}
	opened, err := file.Stat()
	if err != nil || !os.SameFile(info, opened) {
		_ = file.Close()
		return nil, job.view, ErrProfileNotFound
	}
	return file, job.view, nil
}

func cancelProfileLocked(job *profileJob) {
	if job == nil || job.view.Status != ProfileStatusRunning {
		return
	}
	select {
	case <-job.cancel:
	default:
		close(job.cancel)
	}
}

func CancelProfileJob() (ProfileJobView, error) {
	if !ProfileDiagnosticsEnabled() {
		return ProfileJobView{}, ErrProfileDisabled
	}
	profileMu.Lock()
	job := profileCurrent
	if job == nil || job.view.Status != ProfileStatusRunning {
		profileMu.Unlock()
		return ProfileJobView{}, ErrProfileNotFound
	}
	cancelProfileLocked(job)
	profileMu.Unlock()
	<-job.completed
	return job.snapshot(), nil
}

func DeleteProfileJob(id string) error {
	if !ProfileDiagnosticsEnabled() {
		return ErrProfileDisabled
	}
	profileMu.Lock()
	defer profileMu.Unlock()
	job := profileCurrent
	if job == nil || job.view.ID != id {
		return ErrProfileNotFound
	}
	if job.view.Status == ProfileStatusRunning {
		return ErrProfileInProgress
	}
	if err := job.root.Remove(job.name); err != nil && !os.IsNotExist(err) {
		return err
	}
	_ = job.root.Close()
	profileCurrent = nil
	return nil
}

// ResetProfileManagerForTest waits for sampler work, then releases the manager's
// files and cleanup handles before a test restores its globals.
func ResetProfileManagerForTest() {
	profileMu.Lock()
	job := profileCurrent
	cancelProfileLocked(job)
	wait := job != nil && job.view.Status == ProfileStatusRunning
	profileMu.Unlock()
	if wait {
		<-job.completed
	}
	profileMu.Lock()
	defer profileMu.Unlock()
	if job := profileCurrent; job != nil {
		_ = job.root.Remove(job.name)
		_ = job.root.Close()
	}
	if profileCleanupCursor != nil {
		_ = profileCleanupCursor.Close()
	}
	if profileCleanupRoot != nil {
		_ = profileCleanupRoot.Close()
	}
	profileCleanupPath = ""
	profileCleanupCursor, profileCleanupRoot = nil, nil
	profileCurrent = nil
	profileRunning, cpuProfileOwner = false, false
}
