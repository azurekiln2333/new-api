package service

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

// fakeMihomoBinary writes a stand-in child process for tests. It never
// downloads anything; the real kernel is baked into the image.
func fakeMihomoBinary(t *testing.T, script string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the managed kernel runs in the Linux container")
	}
	path := filepath.Join(t.TempDir(), "mihomo")
	require.NoError(t, os.WriteFile(path, []byte(script), 0o700))
	return path
}

// stubMihomoController stands in for the kernel controller so readiness is
// exercised without a real binary. The accessor is safe for -race.
func stubMihomoController(t *testing.T) (*httptest.Server, func() string) {
	t.Helper()
	var mu sync.Mutex
	var auth string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		mu.Lock()
		auth = request.Header.Get("Authorization")
		mu.Unlock()
		if request.URL.Path != "/version" || !strings.HasPrefix(request.Header.Get("Authorization"), "Bearer ") {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"version":"stub"}`))
	}))
	t.Cleanup(server.Close)
	return server, func() string {
		mu.Lock()
		defer mu.Unlock()
		return auth
	}
}

func stubControllerAddress(t *testing.T, server *httptest.Server) string {
	t.Helper()
	parsed, err := url.Parse(server.URL)
	require.NoError(t, err)
	return "127.0.0.1:" + parsed.Port()
}

func unusedLocalControllerAddress(t *testing.T) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	address := listener.Addr().String()
	require.NoError(t, listener.Close())
	return address
}

func restrictedWorkDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	require.NoError(t, os.Chmod(dir, 0o700))
	return dir
}

func TestManagedMihomoProcessNeverStartsByDefaultOrWithoutABinary(t *testing.T) {
	process := NewManagedMihomoProcess()
	assert.False(t, process.Running(), "a new handle must not launch a kernel before Ensure")

	_, restarted, err := process.Ensure(context.Background())
	assert.False(t, restarted)
	assert.ErrorIs(t, err, ErrManagedMihomoUnavailable)
	process.Stop()

	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	_, _, err = NewManagedMihomoProcess().Ensure(cancelled)
	assert.ErrorIs(t, err, ErrManagedMihomoUnavailable, "a dead lifecycle context never starts a kernel")
}

func TestManagedMihomoProcessRejectsNonLoopbackControllerAndLooseDirectory(t *testing.T) {
	sleeper := fakeMihomoBinary(t, "#!/bin/sh\nexec sleep 60\n")

	process := &ManagedMihomoProcess{BinaryPath: sleeper, WorkDir: restrictedWorkDir(t), Controller: "0.0.0.0:19090"}
	_, _, err := process.Ensure(context.Background())
	assert.ErrorIs(t, err, ErrManagedMihomoUnavailable, "the controller must stay on loopback")

	// A symlinked work directory is refused before any config is written.
	linked := filepath.Join(t.TempDir(), "linked")
	require.NoError(t, os.Symlink(restrictedWorkDir(t), linked))
	symlink := &ManagedMihomoProcess{BinaryPath: sleeper, WorkDir: linked, Controller: "127.0.0.1:19090"}
	_, _, err = symlink.Ensure(context.Background())
	assert.ErrorIs(t, err, ErrManagedMihomoUnavailable, "a symlinked work directory is rejected")

	// A symlinked config target is refused so the write cannot leave the directory.
	workDir := restrictedWorkDir(t)
	target := filepath.Join(t.TempDir(), "outside")
	require.NoError(t, os.WriteFile(target, []byte("x"), 0o600))
	require.NoError(t, os.Symlink(target, filepath.Join(workDir, "config.yaml")))
	redirected := &ManagedMihomoProcess{BinaryPath: sleeper, WorkDir: workDir, Controller: "127.0.0.1:19090"}
	_, _, err = redirected.Ensure(context.Background())
	assert.ErrorIs(t, err, ErrManagedMihomoUnavailable, "a symlinked config file is rejected")
	outside, err := os.ReadFile(target)
	require.NoError(t, err)
	assert.Equal(t, "x", string(outside), "no config is written through a symlink")

	loose := t.TempDir()
	require.NoError(t, os.Chmod(loose, 0o755))
	process = &ManagedMihomoProcess{BinaryPath: sleeper, WorkDir: loose, Controller: "127.0.0.1:19090"}
	_, _, err = process.Ensure(context.Background())
	assert.ErrorIs(t, err, ErrManagedMihomoUnavailable, "world-accessible work directories are rejected")
}

func TestManagedMihomoProcessGeneratedConfigMatchesTheEngineSchema(t *testing.T) {
	sleeper := fakeMihomoBinary(t, "#!/bin/sh\nexec sleep 60\n")
	controller, _ := stubMihomoController(t)
	workDir := restrictedWorkDir(t)
	process := &ManagedMihomoProcess{BinaryPath: sleeper, WorkDir: workDir, Controller: stubControllerAddress(t, controller), externalController: true, Startup: 5 * time.Second}
	t.Cleanup(process.Stop)

	_, _, err := process.Ensure(context.Background())
	require.NoError(t, err)

	raw, err := os.ReadFile(filepath.Join(workDir, "config.yaml"))
	require.NoError(t, err)
	var doc struct {
		LogLevel        string         `yaml:"log-level"`
		Mode            string         `yaml:"mode"`
		AllowLAN        bool           `yaml:"allow-lan"`
		FindProcessMode string         `yaml:"find-process-mode"`
		Controller      string         `yaml:"external-controller"`
		Secret          string         `yaml:"secret"`
		Profile         map[string]any `yaml:"profile"`
		Rules           []string       `yaml:"rules"`
	}
	require.NoError(t, yaml.Unmarshal(raw, &doc))
	assert.Equal(t, []string{"MATCH,REJECT"}, doc.Rules, "the matcher must stay one complete rule")
	assert.Equal(t, process.controller(), doc.Controller)
	assert.Len(t, doc.Secret, 48)
	assert.Equal(t, "error", doc.LogLevel)
	assert.Equal(t, "rule", doc.Mode)
	assert.False(t, doc.AllowLAN)
	assert.Equal(t, "off", doc.FindProcessMode)
	assert.Equal(t, map[string]any{"store-selected": false, "store-fake-ip": false}, doc.Profile)
}

func TestManagedMihomoProcessStartsOnceAnswersItsSecretAndStopsWithTheLifecycle(t *testing.T) {
	sleeper := fakeMihomoBinary(t, "#!/bin/sh\nexec sleep 60\n")
	controller, auth := stubMihomoController(t)
	workDir := restrictedWorkDir(t)
	process := &ManagedMihomoProcess{BinaryPath: sleeper, WorkDir: workDir, Controller: stubControllerAddress(t, controller), externalController: true, Startup: 5 * time.Second}
	lifecycle, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	secret, restarted, err := process.Ensure(lifecycle)
	require.NoError(t, err)
	assert.True(t, restarted)
	require.Len(t, secret, 48)
	assert.Equal(t, "Bearer "+secret, auth(), "only the generated secret reaches the controller")

	again, restartedAgain, err := process.Ensure(lifecycle)
	require.NoError(t, err)
	assert.False(t, restartedAgain, "a live kernel is reused rather than replaced")
	assert.Equal(t, secret, again)

	configPath := filepath.Join(workDir, "config.yaml")
	info, err := os.Stat(configPath)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
	config, err := os.ReadFile(configPath)
	require.NoError(t, err)
	assert.Contains(t, string(config), "external-controller: "+process.controller())
	assert.Contains(t, string(config), "allow-lan: false")
	assert.NotContains(t, string(config), "proxy-providers")
	assert.NotContains(t, string(config), "rule-providers")

	// Stop reaps the child and never deletes the retained config or directory.
	process.Stop()
	assert.False(t, process.Running())
	_, err = os.Stat(configPath)
	assert.NoError(t, err, "Stop must not delete the managed config")
	_, err = os.Stat(workDir)
	assert.NoError(t, err, "Stop must not delete the managed directory")

	// The same handle recovers after a stop, which is the crash-recovery path.
	recovered, restarted, err := process.Ensure(lifecycle)
	require.NoError(t, err)
	assert.True(t, restarted)
	assert.NotEmpty(t, recovered)
	process.Stop()
}

func TestManagedMihomoProcessCleansUpWhenTheParentContextEnds(t *testing.T) {
	sleeper := fakeMihomoBinary(t, "#!/bin/sh\nexec sleep 60\n")
	controller, _ := stubMihomoController(t)
	process := &ManagedMihomoProcess{BinaryPath: sleeper, WorkDir: restrictedWorkDir(t), Controller: stubControllerAddress(t, controller), externalController: true, Startup: 5 * time.Second}
	lifecycle, cancel := context.WithCancel(context.Background())

	_, _, err := process.Ensure(lifecycle)
	require.NoError(t, err)
	require.True(t, process.Running())
	cancel()

	deadline := time.Now().Add(5 * time.Second)
	for process.Running() && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	assert.False(t, process.Running(), "parent context exit must reap the kernel")
	process.Stop()
}

func TestManagedMihomoProcessReportsAnExitedChild(t *testing.T) {
	exiting := fakeMihomoBinary(t, "#!/bin/sh\nexit 3\n")
	process := &ManagedMihomoProcess{BinaryPath: exiting, WorkDir: restrictedWorkDir(t), Controller: unusedLocalControllerAddress(t), Startup: 2 * time.Second}
	t.Cleanup(process.Stop)

	_, _, err := process.Ensure(context.Background())
	assert.ErrorIs(t, err, ErrManagedMihomoExited)
	info := managedMihomoFailureInfo(err)
	require.NotNil(t, info.Reason)
	assert.Equal(t, LocalMihomoReasonProcessExited, info.Reason.Code)
	assert.Equal(t, "3", info.Reason.Exit)
	assert.False(t, process.Running())
}

func TestManagedMihomoProcessTimesOutAndKillsAnUnreadyChild(t *testing.T) {
	sleeper := fakeMihomoBinary(t, "#!/bin/sh\nexec sleep 60\n")
	process := &ManagedMihomoProcess{BinaryPath: sleeper, WorkDir: restrictedWorkDir(t), Controller: unusedLocalControllerAddress(t), Startup: 300 * time.Millisecond}
	t.Cleanup(process.Stop)

	_, _, err := process.Ensure(context.Background())
	assert.ErrorIs(t, err, ErrManagedMihomoUnavailable)
	assert.False(t, process.Running(), "a kernel that never answers readiness is killed")
}

func TestManagedMihomoProcessConcurrentEnsureStartsOneChild(t *testing.T) {
	sleeper := fakeMihomoBinary(t, "#!/bin/sh\nexec sleep 60\n")
	controller, _ := stubMihomoController(t)
	process := &ManagedMihomoProcess{BinaryPath: sleeper, WorkDir: restrictedWorkDir(t), Controller: stubControllerAddress(t, controller), externalController: true, Startup: 5 * time.Second}
	t.Cleanup(process.Stop)

	var mu sync.Mutex
	secrets := make(map[string]bool)
	restarts := 0
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			secret, restarted, err := process.Ensure(context.Background())
			require.NoError(t, err)
			mu.Lock()
			if restarted {
				restarts++
			}
			secrets[secret] = true
			mu.Unlock()
		})
	}
	wg.Wait()
	assert.Equal(t, 1, restarts)
	assert.Len(t, secrets, 1)
}
