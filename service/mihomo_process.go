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
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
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

// managedMihomoStartError keeps a bounded reason code next to the sentinel
// errors so every caller keeps errors.Is while the instance heartbeat names
// the failing stage. No stderr text, secret or absolute path is stored here.
type managedMihomoStartError struct {
	sentinel error
	code     string
	detail   string
	exitCode int
}

func (err *managedMihomoStartError) Error() string { return err.sentinel.Error() }
func (err *managedMihomoStartError) Unwrap() error { return err.sentinel }

func newManagedMihomoStartError(code, detail string, cause error) error {
	return &managedMihomoStartError{sentinel: cause, code: code, detail: detail, exitCode: -1}
}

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
	// externalController lets a test answer readiness from its own server, so
	// the port is legitimately taken before the child starts.
	externalController bool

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
		return newManagedMihomoStartError(LocalMihomoReasonBinaryMissing, "", ErrManagedMihomoUnavailable)
	}
	binary := process.binary()
	if !filepath.IsAbs(binary) {
		return newManagedMihomoStartError(LocalMihomoReasonBinaryMissing, "", ErrManagedMihomoUnavailable)
	}
	info, err := os.Stat(binary)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o111 == 0 {
		return newManagedMihomoStartError(LocalMihomoReasonBinaryMissing, "", ErrManagedMihomoUnavailable)
	}
	workDir := process.workDir()
	if !filepath.IsAbs(workDir) {
		return newManagedMihomoStartError(LocalMihomoReasonWorkDirUnwritable, "", ErrManagedMihomoUnavailable)
	}
	dirInfo, err := os.Lstat(workDir)
	if err != nil || !dirInfo.IsDir() || dirInfo.Mode()&os.ModeSymlink != 0 || dirInfo.Mode().Perm()&0o077 != 0 {
		return newManagedMihomoStartError(LocalMihomoReasonWorkDirUnwritable, "", ErrManagedMihomoUnavailable)
	}
	controller := process.controller()
	host, port, err := net.SplitHostPort(controller)
	if err != nil || host != "127.0.0.1" {
		return newManagedMihomoStartError(LocalMihomoReasonConfigRejected, "", ErrManagedMihomoUnavailable)
	}
	if value, err := strconv.Atoi(port); err != nil || value < 1024 || value > 65535 || strconv.Itoa(value) != port {
		return newManagedMihomoStartError(LocalMihomoReasonConfigRejected, "", ErrManagedMihomoUnavailable)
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
		return newManagedMihomoStartError(LocalMihomoReasonWorkDirUnwritable, "", ErrManagedMihomoUnavailable)
	}
	clear(content)
	// WriteFile only applies its mode on creation; an existing file keeps its
	// old permissions, so the owner-only mode is enforced explicitly.
	if err := os.Chmod(configPath, 0o600); err != nil {
		return newManagedMihomoStartError(LocalMihomoReasonWorkDirUnwritable, "", ErrManagedMihomoUnavailable)
	}
	if !process.externalController && managedMihomoPortInUse(controller) {
		return newManagedMihomoStartError(LocalMihomoReasonPortInUse, "", ErrManagedMihomoUnavailable)
	}

	// The child gets a closed environment: no inherited secrets and no network
	// source it could fetch from.
	childContext, cancel := context.WithCancel(context.WithoutCancel(ctx))
	cmd := exec.CommandContext(childContext, binary, "-d", workDir, "-f", configPath)
	cmd.Dir = workDir
	cmd.Env = []string{"HOME=" + workDir, "TZ=UTC"}
	stderr := &boundedMihomoStderr{limit: 2048}
	cmd.Stdout = nil
	cmd.Stderr = stderr
	cmd.Cancel = func() error { return cmd.Process.Kill() }
	cmd.WaitDelay = managedMihomoStopWait
	if err := cmd.Start(); err != nil {
		cancel()
		return newManagedMihomoStartError(LocalMihomoReasonBinaryMissing, "", ErrManagedMihomoUnavailable)
	}
	exited := make(chan struct{})
	// Written before exited is closed and read only after it, so the startup
	// loop can name the exit without taking process.mu, which it already holds.
	var childErr error
	process.cmd, process.secret, process.cancel, process.exited, process.lastExit = cmd, secret, cancel, exited, ""

	go func() {
		waitErr := cmd.Wait()
		childErr = waitErr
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
		managedMihomoLogStderr(waitErr, stderr.String(), secret)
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
			return newManagedMihomoStartError(LocalMihomoReasonStartTimeout, "", ErrManagedMihomoUnavailable)
		}
		probeCtx, probeCancel := context.WithTimeout(ctx, min(time.Until(deadline), 2*time.Second))
		readyErr := process.waitControllerReady(probeCtx, secret)
		probeCancel()
		if readyErr == nil {
			return nil
		}
		if ctx.Err() != nil {
			process.stopChildLocked()
			return newManagedMihomoStartError(LocalMihomoReasonStartTimeout, "", ErrManagedMihomoUnavailable)
		}
		select {
		case <-exited:
			return managedMihomoExitFailure(childErr, stderr.String())
		case <-time.After(min(200*time.Millisecond, max(time.Until(deadline), time.Millisecond))):
		}
		// A child can exit between two probes; without this check the loop
		// would spin until the full startup deadline on a dead process.
		select {
		case <-exited:
			return managedMihomoExitFailure(childErr, stderr.String())
		default:
		}
	}
}

// managedMihomoExitFailure turns a child exit into a bounded reason. A non-zero exit
// normally means the generated configuration was rejected; a zero exit before
// the controller answered is still reported as a process exit with code 0.
func managedMihomoExitFailure(waitErr error, stderrText string) error {
	failure := &managedMihomoStartError{sentinel: ErrManagedMihomoExited, code: LocalMihomoReasonProcessExited, exitCode: -1}
	if code, ok := managedMihomoExitCode(managedMihomoExitClass(waitErr)); ok {
		failure.exitCode = code
	}
	if stderrIndicatesInvalidConfig(stderrText) {
		failure.code = LocalMihomoReasonConfigRejected
	} else if stderrIndicatesPortInUse(stderrText) {
		failure.code = LocalMihomoReasonPortInUse
	}
	return failure
}

// boundedMihomoStderr keeps at most the head of the child's stderr for
// classification and a sanitized server log line. It never blocks.
type boundedMihomoStderr struct {
	limit int
	mu    sync.Mutex
	buf   []byte
}

func (buffer *boundedMihomoStderr) Write(data []byte) (int, error) {
	buffer.mu.Lock()
	remaining := buffer.limit - len(buffer.buf)
	if remaining > 0 {
		buffer.buf = append(buffer.buf, data[:min(len(data), remaining)]...)
	}
	buffer.mu.Unlock()
	return len(data), nil
}

func (buffer *boundedMihomoStderr) String() string {
	buffer.mu.Lock()
	defer buffer.mu.Unlock()
	return string(append([]byte(nil), buffer.buf...))
}

// stderrIndicatesInvalidConfig recognizes the kernel's own config rejection
// wording only; the text never leaves the process classification.
func stderrIndicatesInvalidConfig(stderrText string) bool {
	lower := strings.ToLower(stderrText)
	return strings.Contains(lower, "config") && (strings.Contains(lower, "error") ||
		strings.Contains(lower, "invalid") || strings.Contains(lower, "yaml") || strings.Contains(lower, "unmarshal"))
}

// stderrIndicatesPortInUse catches the bind race between the pre-flight port
// probe and the kernel's own bind, so a controller-port conflict still reports
// port_in_use instead of an opaque process exit.
func stderrIndicatesPortInUse(stderrText string) bool {
	lower := strings.ToLower(stderrText)
	return strings.Contains(lower, "address already in use") ||
		(strings.Contains(lower, "bind") && strings.Contains(lower, "permission denied"))
}

// managedMihomoLogStderr writes a bounded, sanitized diagnostic to the server
// log. Tokens, passwords, URLs and long opaque runs are replaced before the
// line is emitted; instance heartbeats never carry this text.
func managedMihomoLogStderr(waitErr error, stderrText, secret string) {
	cleaned := sanitizeMihomoStderr(stderrText, secret)
	if cleaned == "" {
		return
	}
	logger.LogWarn(context.Background(), "managed mihomo exited (%s): %s", managedMihomoExitClass(waitErr), cleaned)
}

func sanitizeMihomoStderr(stderrText, secret string) string {
	text := strings.TrimSpace(stderrText)
	if text == "" {
		return ""
	}
	if secret != "" {
		text = strings.ReplaceAll(text, secret, "[redacted]")
	}
	if len(text) > 1024 {
		text = text[:1024]
	}
	text = strings.ReplaceAll(text, "\r", " ")
	text = strings.ReplaceAll(text, "\n", " | ")
	replacements := []struct {
		prefix string
		label  string
	}{
		{"http://", "[url]"}, {"https://", "[url]"}, {"://", "[url]"},
		{"password=", "password=[redacted]"}, {"password:", "password: [redacted]"},
		{"secret=", "secret=[redacted]"}, {"secret:", "secret: [redacted]"},
		{"token=", "token=[redacted]"}, {"token:", "token: [redacted]"},
		{"authorization:", "authorization: [redacted]"},
	}
	for _, item := range replacements {
		text = redactMihomoStderrValue(text, item.prefix, item.label)
	}
	words := strings.Fields(text)
	for i, word := range words {
		if len(word) >= 32 && !strings.ContainsAny(word, ". |:") {
			words[i] = "[redacted]"
		}
	}
	return strings.Join(words, " ")
}

func redactMihomoStderrValue(text, key, label string) string {
	lower := strings.ToLower(text)
	needle := strings.ToLower(key)
	for {
		index := strings.Index(lower, needle)
		if index < 0 {
			return text
		}
		start := index + len(needle)
		end := start
		for end < len(text) && !strings.ContainsRune(" \t\r\n|\"'", rune(text[end])) {
			end++
		}
		text = label + text[end:]
		lower = strings.ToLower(text)
	}
}

// managedMihomoPortInUse reports whether the fixed controller port already
// refuses a new loopback listener. A port owned by another process is the
// common single-host conflict and is reported separately from config errors.
func managedMihomoPortInUse(controller string) bool {
	listener, err := net.Listen("tcp", controller)
	if err != nil {
		return strings.Contains(err.Error(), "address already in use") || strings.Contains(err.Error(), "bind:")
	}
	_ = listener.Close()
	return false
}

// managedMihomoExitCode decodes the bounded exit class produced by
// managedMihomoExitClass without keeping raw stderr.
func managedMihomoExitCode(class string) (int, bool) {
	if !strings.HasPrefix(class, "exit") {
		return 0, false
	}
	code, err := strconv.Atoi(strings.TrimPrefix(class, "exit"))
	if err != nil {
		return 0, false
	}
	return code, true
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
