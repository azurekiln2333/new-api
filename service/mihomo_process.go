package service

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gopkg.in/yaml.v3"
)

// ManagedMihomoProcess runs the kernel that is baked into this image as a child
// process of the current container. Nothing is downloaded or executed from an
// external source: the binary is a fixed path inside the image, the controller
// listens on loopback only, and every container runs its own kernel. No docker
// socket, extra capability, host mount or arbitrary command is involved.
const (
	managedMihomoDefaultDir   = "/var/lib/new-api/mihomo"
	managedMihomoDefaultAddr  = "127.0.0.1:19090"
	managedMihomoDefaultStart = 20 * time.Second
	managedMihomoStopWait     = 10 * time.Second
	managedMihomoConfigLimit  = 4 << 10
	managedMihomoBodyLimit    = 2 << 10
	managedMihomoSecretLength = 48
)

var (
	ErrManagedMihomoUnavailable = errors.New("managed mihomo process is unavailable")
	ErrManagedMihomoExited      = errors.New("managed mihomo process exited during startup")
)

// ManagedMihomoProcess owns exactly one kernel child process per node. Ensure is
// idempotent and safe to call concurrently; Stop is safe to call repeatedly.
type ManagedMihomoProcess struct {
	// These fields exist for tests only. Production leaves them empty, so
	// defaults apply and request JSON can never choose a binary, directory,
	// controller address or environment.
	BinaryPath string
	WorkDir    string
	Controller string
	Startup    time.Duration

	mu       sync.Mutex
	cmd      *exec.Cmd
	secret   string
	exited   chan struct{}
	cancel   context.CancelFunc
	lastExit string
}

// NewManagedMihomoProcess returns an idle handle. Nothing starts until Ensure is
// called, so an installation that never enables the panel keeps no kernel.
func NewManagedMihomoProcess() *ManagedMihomoProcess {
	return &ManagedMihomoProcess{}
}

func (process *ManagedMihomoProcess) binary() string {
	if process.BinaryPath != "" {
		return process.BinaryPath
	}
	// Fixed path baked into the image. Never resolved through PATH: an
	// inherited environment must not be able to substitute the kernel.
	return "/usr/local/bin/mihomo"
}

func (process *ManagedMihomoProcess) workDir() string {
	if process.WorkDir != "" {
		return process.WorkDir
	}
	return managedMihomoDefaultDir
}

func (process *ManagedMihomoProcess) controller() string {
	if process.Controller != "" {
		return process.Controller
	}
	return managedMihomoDefaultAddr
}

func (process *ManagedMihomoProcess) startupWait() time.Duration {
	if process.Startup > 0 {
		return process.Startup
	}
	return managedMihomoDefaultStart
}

// Ensure starts the kernel when ctx is live and returns the bearer secret its
// controller now requires. restarted reports that a new child replaced the
// previous one, including the crash-recovery case. ctx owns the lifetime: when
// it ends the child is killed and reaped.
func (process *ManagedMihomoProcess) Ensure(ctx context.Context) (string, bool, error) {
	if process == nil || ctx == nil || ctx.Err() != nil {
		return "", false, ErrManagedMihomoUnavailable
	}
	process.mu.Lock()
	defer process.mu.Unlock()
	if process.runningLocked() {
		return process.secret, false, nil
	}
	if err := process.startLocked(ctx); err != nil {
		return "", false, err
	}
	return process.secret, true, nil
}

// Stop terminates the child and waits for it to be reaped. It never deletes
// files or directories.
func (process *ManagedMihomoProcess) Stop() {
	if process == nil {
		return
	}
	process.mu.Lock()
	cancel, exited := process.cancel, process.exited
	process.cancel, process.cmd = nil, nil
	process.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if exited != nil {
		select {
		case <-exited:
		case <-time.After(managedMihomoStopWait):
		}
	}
}

// Running reports whether a live kernel child is currently owned by this
// handle. It is safe to call concurrently.
func (process *ManagedMihomoProcess) Running() bool {
	if process == nil {
		return false
	}
	process.mu.Lock()
	defer process.mu.Unlock()
	return process.runningLocked()
}

func (process *ManagedMihomoProcess) runningLocked() bool {
	if process.cmd == nil || process.exited == nil {
		return false
	}
	select {
	case <-process.exited:
		return false
	default:
		return true
	}
}

// startLocked validates the fixed runtime inputs, writes the controller-only
// configuration, launches the child and waits for an authenticated readiness
// reply. The caller holds process.mu.
func (process *ManagedMihomoProcess) startLocked(ctx context.Context) error {
	if err := managedMihomoPlatformSupported(); err != nil {
		return err
	}
	binary := process.binary()
	if !filepath.IsAbs(binary) {
		return ErrManagedMihomoUnavailable
	}
	info, err := os.Stat(binary)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o111 == 0 {
		return ErrManagedMihomoUnavailable
	}
	workDir := process.workDir()
	if !filepath.IsAbs(workDir) {
		return ErrManagedMihomoUnavailable
	}
	dirInfo, err := os.Lstat(workDir)
	if err != nil || !dirInfo.IsDir() || dirInfo.Mode()&os.ModeSymlink != 0 || dirInfo.Mode().Perm()&0o077 != 0 {
		return ErrManagedMihomoUnavailable
	}
	controller := process.controller()
	host, port, err := net.SplitHostPort(controller)
	if err != nil || host != "127.0.0.1" {
		return ErrManagedMihomoUnavailable
	}
	if value, err := strconv.Atoi(port); err != nil || value < 1024 || value > 65535 || strconv.Itoa(value) != port {
		return ErrManagedMihomoUnavailable
	}

	secret, err := common.GenerateRandomCharsKey(managedMihomoSecretLength)
	if err != nil || len(secret) != managedMihomoSecretLength {
		return ErrManagedMihomoUnavailable
	}

	// Only the controller is configured. There are no providers, subscriptions,
	// rule sources, listeners or LAN bindings; the host pushes every proxy
	// through the authenticated controller afterwards. The document is
	// marshaled so values such as the secret and the matcher rule survive YAML
	// quoting rules exactly.
	configDoc, err := yaml.Marshal(struct {
		LogLevel        string         `yaml:"log-level"`
		Mode            string         `yaml:"mode"`
		AllowLAN        bool           `yaml:"allow-lan"`
		FindProcessMode string         `yaml:"find-process-mode"`
		Controller      string         `yaml:"external-controller"`
		Secret          string         `yaml:"secret"`
		Profile         map[string]any `yaml:"profile"`
		Rules           []string       `yaml:"rules"`
	}{LogLevel: "error", Mode: "rule", AllowLAN: false, FindProcessMode: "off",
		Controller: controller, Secret: secret,
		Profile: map[string]any{"store-selected": false, "store-fake-ip": false},
		Rules:   []string{"MATCH,REJECT"}})
	if err != nil {
		clear([]byte(secret))
		return ErrManagedMihomoUnavailable
	}
	content := configDoc
	if len(content) > managedMihomoConfigLimit {
		clear(content)
		return ErrManagedMihomoUnavailable
	}
	// The generated config is the only file written into the restricted
	// directory. A symlink or a non-regular file there is refused so the write
	// cannot be redirected outside the managed directory.
	configPath := filepath.Join(workDir, "config.yaml")
	if existing, err := os.Lstat(configPath); err == nil {
		if existing.Mode()&os.ModeSymlink != 0 || !existing.Mode().IsRegular() {
			return ErrManagedMihomoUnavailable
		}
	} else if !os.IsNotExist(err) {
		return ErrManagedMihomoUnavailable
	}
	if err := os.WriteFile(configPath, content, 0o600); err != nil {
		clear(content)
		return ErrManagedMihomoUnavailable
	}
	clear(content)
	// WriteFile only applies its mode on creation; an existing file keeps its
	// old permissions, so the owner-only mode is enforced explicitly.
	if err := os.Chmod(configPath, 0o600); err != nil {
		return ErrManagedMihomoUnavailable
	}

	// The child gets a closed environment: no inherited secrets and no network
	// source it could fetch from.
	childContext, cancel := context.WithCancel(context.WithoutCancel(ctx))
	cmd := exec.CommandContext(childContext, binary, "-d", workDir, "-f", configPath)
	cmd.Dir = workDir
	cmd.Env = []string{"HOME=" + workDir, "TZ=UTC"}
	// Leaving Stdout/Stderr nil connects them directly to os.DevNull without
	// allocating pipes or waiting on inherited pipe descriptors during reap.
	cmd.Stdout, cmd.Stderr = nil, nil
	cmd.Cancel = func() error { return cmd.Process.Kill() }
	cmd.WaitDelay = managedMihomoStopWait
	if err := cmd.Start(); err != nil {
		cancel()
		return ErrManagedMihomoUnavailable
	}
	exited := make(chan struct{})
	process.cmd, process.secret, process.cancel, process.exited, process.lastExit = cmd, secret, cancel, exited, ""

	go func() {
		waitErr := cmd.Wait()
		// Publish the exit before touching the lifecycle lock. Callers holding
		// process.mu wait on <-exited, so this goroutine must never queue for
		// that same lock first or the wait deadlocks.
		close(exited)
		cancel()
		process.mu.Lock()
		if process.exited == exited {
			process.cmd, process.cancel = nil, nil
			process.lastExit = managedMihomoExitClass(waitErr)
		}
		process.mu.Unlock()
	}()
	// Parent lifetime owns the child. This watcher is the shutdown and cleanup
	// path: cancellation kills and reaps the process, and it disappears with
	// the child otherwise.
	go func() {
		select {
		case <-ctx.Done():
			cancel()
		case <-exited:
		}
	}()

	deadline := time.Now().Add(process.startupWait())
	for {
		if !time.Now().Before(deadline) {
			process.stopChildLocked()
			return ErrManagedMihomoUnavailable
		}
		probeCtx, probeCancel := context.WithTimeout(ctx, min(time.Until(deadline), 2*time.Second))
		readyErr := process.waitControllerReady(probeCtx, secret)
		probeCancel()
		if readyErr == nil {
			return nil
		}
		if ctx.Err() != nil {
			process.stopChildLocked()
			return ErrManagedMihomoUnavailable
		}
		select {
		case <-exited:
			return ErrManagedMihomoExited
		default:
		}
		select {
		case <-exited:
			return ErrManagedMihomoExited
		case <-time.After(min(200*time.Millisecond, max(time.Until(deadline), time.Millisecond))):
		}
	}
}

// stopChildLocked kills the current child and waits for it to be reaped. It
// never deletes the work directory or the generated config.
func (process *ManagedMihomoProcess) stopChildLocked() {
	cancel, cmd, exited := process.cancel, process.cmd, process.exited
	process.cancel = nil
	if cancel != nil {
		cancel()
	}
	if cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
	if exited != nil {
		select {
		case <-exited:
		case <-time.After(managedMihomoStopWait):
		}
	}
	process.cmd = nil
}

// waitControllerReady proves the controller accepts the generated secret. A
// listener that answers anything else is not ready.
func (process *ManagedMihomoProcess) waitControllerReady(ctx context.Context, secret string) error {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+process.controller()+"/version", nil)
	if err != nil {
		return ErrManagedMihomoUnavailable
	}
	request.Header.Set("Authorization", "Bearer "+secret)
	client := &http.Client{
		Transport: &http.Transport{
			Proxy:                 nil,
			DialContext:           (&net.Dialer{Timeout: 2 * time.Second}).DialContext,
			TLSClientConfig:       &tls.Config{MinVersion: tls.VersionTLS12},
			DisableKeepAlives:     true,
			ResponseHeaderTimeout: 2 * time.Second,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		Timeout:       2 * time.Second,
	}
	defer client.CloseIdleConnections()
	response, err := client.Do(request)
	if err != nil {
		return ErrManagedMihomoUnavailable
	}
	body, readErr := io.ReadAll(io.LimitReader(response.Body, managedMihomoBodyLimit))
	_ = response.Body.Close()
	clear(body)
	if readErr != nil || response.StatusCode != http.StatusOK {
		return ErrManagedMihomoUnavailable
	}
	return nil
}

// managedMihomoPlatformSupported restricts the kernel to the images this
// repository actually publishes, so an unsupported platform fails closed
// instead of running an incompatible binary.
func managedMihomoPlatformSupported() error {
	if runtime.GOOS != "linux" {
		return ErrManagedMihomoUnavailable
	}
	switch runtime.GOARCH {
	case "amd64", "arm64", "arm", "386":
		return nil
	default:
		return ErrManagedMihomoUnavailable
	}
}

// managedMihomoExitClass reduces a child exit to a bounded, secret-free label.
func managedMihomoExitClass(err error) string {
	if err == nil {
		return "exit0"
	}
	var exitError *exec.ExitError
	if errors.As(err, &exitError) {
		if code := exitError.ExitCode(); code >= 0 {
			return fmt.Sprintf("exit%d", code)
		}
		return "signaled"
	}
	return "wait"
}
