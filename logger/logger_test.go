package logger

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// writeLogFile creates a rotated log file whose modification time encodes its
// age, so retention rules can be expressed as a day offset instead of sleeping.
func writeLogFile(t *testing.T, dir string, stamp string, age time.Duration) {
	t.Helper()
	path := filepath.Join(dir, "oneapi-"+stamp+".log")
	require.NoError(t, os.WriteFile(path, []byte("line\n"), 0o644))
	modTime := time.Now().Add(-age)
	require.NoError(t, os.Chtimes(path, modTime, modTime))
}

func TestCleanupLogFiles(t *testing.T) {
	const (
		activeName = "oneapi-20991231000000.log"
		unrelated  = "keep-me.txt"
		nestedName = "oneapi-20301231000000.log"
	)
	recentStamps := []string{
		"20260106000000", "20260107000000", "20260108000000", "20260109000000",
		"20260110000000", "20260111000000", "20260112000000", "20260113000000",
		"20260114000000", "20260115000000",
	}
	oldStamps := []string{"20200101000000", "20200102000000", "20200103000000"}

	// Both rules stay quiet until a limit is crossed, so each case lists only
	// the files it expects to be removed while the shared files stay implied.
	tests := []struct {
		name       string
		ageDays    string
		backups    string
		wantAbsent []string
	}{
		{
			name:       "defaults keep the ten newest files",
			ageDays:    "",
			backups:    "",
			wantAbsent: oldStamps,
		},
		{
			name:       "age window removes old files and keeps recent ones",
			ageDays:    "1",
			backups:    "0",
			wantAbsent: oldStamps,
		},
		{
			name:       "nonpositive limits disable both rules",
			ageDays:    "0",
			backups:    "-1",
			wantAbsent: nil,
		},
		{
			name:    "backup count keeps only the newest file",
			ageDays: "3650",
			backups: "1",
			wantAbsent: append(append([]string{}, oldStamps...),
				recentStamps[1:]...),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(logFileMaxAgeEnv, tc.ageDays)
			t.Setenv(logFileMaxBackupsEnv, tc.backups)
			dir := t.TempDir()
			for i, stamp := range oldStamps {
				writeLogFile(t, dir, stamp, time.Duration(400+i)*24*time.Hour)
			}
			for _, stamp := range recentStamps {
				writeLogFile(t, dir, stamp, time.Hour)
			}
			require.NoError(t, os.WriteFile(filepath.Join(dir, unrelated), []byte("data"), 0o644))
			require.NoError(t, os.MkdirAll(filepath.Join(dir, nestedName), 0o755))
			active := filepath.Join(dir, activeName)
			writeLogFile(t, dir, "20991231000000", 0)

			cleanupLogFiles(dir, active)

			removed := map[string]bool{}
			for _, name := range tc.wantAbsent {
				removed[name+".log"] = true
			}
			entries, err := os.ReadDir(dir)
			require.NoError(t, err)
			for _, entry := range entries {
				name := entry.Name()
				if name == activeName || name == unrelated || name == nestedName {
					assert.False(t, removed[name], "%s must never be deleted", name)
					continue
				}
				_, err := os.Stat(filepath.Join(dir, name))
				assert.NoError(t, err, "%s should survive", name)
			}
			for name := range removed {
				_, err := os.Stat(filepath.Join(dir, name))
				assert.True(t, os.IsNotExist(err), "%s should be deleted", name)
			}
			_, err = os.Stat(active)
			assert.NoError(t, err, "the active log file must never be deleted")
			_, err = os.Stat(filepath.Join(dir, unrelated))
			assert.NoError(t, err, "unrelated files in LOG_DIR must survive")
			_, err = os.Stat(filepath.Join(dir, nestedName))
			assert.NoError(t, err, "directories matching the name shape must survive")
		})
	}
}

func TestSetupLoggerCleansOldFilesAndKeepsCurrent(t *testing.T) {
	t.Setenv(logFileMaxAgeEnv, "0")
	t.Setenv(logFileMaxBackupsEnv, "1")
	dir := t.TempDir()
	writeLogFile(t, dir, "20200101000000", 400*24*time.Hour)
	writeLogFile(t, dir, "20200102000000", 399*24*time.Hour)

	previousDir := *common.LogDir
	*common.LogDir = dir
	t.Cleanup(func() {
		*common.LogDir = previousDir
		currentLogPathMu.Lock()
		if currentLogFile != nil {
			_ = currentLogFile.Close()
			currentLogFile = nil
		}
		currentLogPath = ""
		currentLogPathMu.Unlock()
	})
	SetupLogger()

	active := GetCurrentLogPath()
	require.NotEmpty(t, active)
	assert.Equal(t, dir, filepath.Dir(active))
	_, err := os.Stat(active)
	assert.NoError(t, err, "the newly created log file must exist")
	_, err = os.Stat(filepath.Join(dir, "oneapi-20200101000000.log"))
	assert.True(t, os.IsNotExist(err), "the older rotation file must be deleted")
	_, err = os.Stat(filepath.Join(dir, "oneapi-20200102000000.log"))
	assert.NoError(t, err, "the single retained backup must survive")
}

func TestCleanupLogFilesEnforcesMaxTotalBytesAndSameSecondRotation(t *testing.T) {
	t.Setenv(logFileMaxAgeEnv, "0")
	t.Setenv(logFileMaxBackupsEnv, "0")
	dir := t.TempDir()

	writeSized := func(name string, size int, age time.Duration) string {
		path := filepath.Join(dir, name)
		require.NoError(t, os.WriteFile(path, make([]byte, size), 0o644))
		modTime := time.Now().Add(-age)
		require.NoError(t, os.Chtimes(path, modTime, modTime))
		return path
	}

	active := writeSized("oneapi-20261219120000-1.log", 40, 0)
	newest := writeSized("oneapi-20261219120000.log", 40, time.Minute)
	middle := writeSized("oneapi-20261219110000.log", 40, 2*time.Minute)
	oldest := writeSized("oneapi-20261219100000.log", 40, 3*time.Minute)

	assert.True(t, isRotatedLogFileName("oneapi-20261219120000-1.log"))
	assert.False(t, isRotatedLogFileName("oneapi-20261219120000-0.log"))
	assert.False(t, isRotatedLogFileName("oneapi-20261219120000-bad.log"))

	// Total cap of 100 bytes keeps active (40) + newest (40) = 80 and evicts
	// middle and oldest so combined size never exceeds the cap.
	cleanupLogFilesWithTotalLimit(dir, active, 100)

	_, err := os.Stat(active)
	assert.NoError(t, err, "active file survives")
	_, err = os.Stat(newest)
	assert.NoError(t, err, "newest rotated file fits within total cap")
	_, err = os.Stat(middle)
	assert.True(t, os.IsNotExist(err), "middle rotated file exceeding total cap is deleted")
	_, err = os.Stat(oldest)
	assert.True(t, os.IsNotExist(err), "oldest rotated file exceeding total cap is deleted")

	// Same-second rotation generates a distinct sequence filename.
	fixed := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	nextPath := nextRotatedLogPath(dir, fixed, active)
	assert.Equal(t, filepath.Join(dir, "oneapi-20261219120000-2.log"), nextPath)
}
