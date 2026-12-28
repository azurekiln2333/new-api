package service

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/system_setting"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const workerProbeTestKey = "worker-probe-test-key-do-not-log"

const workerProbeTraceBody = "fl=1f1\nh=www.cloudflare.com\nip=203.0.113.10\nts=1700000000.1\ncolo=SJC\n"

// installWorkerProbe routes the probe's shared HTTP client (the same one
// DoWorkerRequest uses) to the given handler and points the saved worker
// settings at it. It restores the client and the settings afterwards.
func installWorkerProbe(t *testing.T, handler http.HandlerFunc) {
	t.Helper()
	InitHttpClient()
	server := httptest.NewServer(handler)
	previousClient := httpClient
	previousURL, previousKey := system_setting.WorkerUrl, system_setting.WorkerValidKey
	t.Cleanup(func() {
		server.Close()
		httpClient = previousClient
		system_setting.WorkerUrl, system_setting.WorkerValidKey = previousURL, previousKey
	})
	httpClient = server.Client()
	system_setting.WorkerUrl = server.URL
	system_setting.WorkerValidKey = workerProbeTestKey
}

func TestProbeWorkerConnectionNotConfigured(t *testing.T) {
	previousURL, previousKey := system_setting.WorkerUrl, system_setting.WorkerValidKey
	system_setting.WorkerUrl, system_setting.WorkerValidKey = "", workerProbeTestKey
	t.Cleanup(func() { system_setting.WorkerUrl, system_setting.WorkerValidKey = previousURL, previousKey })

	result := ProbeWorkerConnection(context.Background())
	assert.Equal(t, WorkerProbeStatusNotConfigured, result.Status)
	assert.Zero(t, result.LatencyMs)
}

func TestProbeWorkerConnectionSuccess(t *testing.T) {
	var payload WorkerRequest
	installWorkerProbe(t, func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		require.NoError(t, common.Unmarshal(body, &payload))
		_, _ = w.Write([]byte(workerProbeTraceBody))
	})

	result := ProbeWorkerConnection(context.Background())
	assert.Equal(t, WorkerProbeStatusSuccess, result.Status)
	assert.GreaterOrEqual(t, result.LatencyMs, int64(0))
	assert.Equal(t, workerProbeTargetURL, payload.URL, "the probe always fetches the fixed trace target")
	assert.Equal(t, workerProbeTestKey, payload.Key, "the saved key is forwarded to the worker only")
	assert.Empty(t, payload.Method)
}

func TestProbeWorkerConnectionNotWorker(t *testing.T) {
	installWorkerProbe(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<html><body>welcome to example.com</body></html>"))
	})

	result := ProbeWorkerConnection(context.Background())
	assert.Equal(t, WorkerProbeStatusNotWorker, result.Status, "a plain 200 website is not a working worker")
	assert.Zero(t, result.LatencyMs)
}

func TestProbeWorkerConnectionUnauthorized(t *testing.T) {
	for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden} {
		installWorkerProbe(t, func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "bad key", status)
		})

		result := ProbeWorkerConnection(context.Background())
		assert.Equal(t, WorkerProbeStatusUnauthorized, result.Status, "status %d means the worker rejected the key", status)
	}
}

func TestProbeWorkerConnectionTargetFailed(t *testing.T) {
	installWorkerProbe(t, func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "upstream fetch failed", http.StatusBadGateway)
	})

	result := ProbeWorkerConnection(context.Background())
	assert.Equal(t, WorkerProbeStatusTargetFailed, result.Status)
}

func TestProbeWorkerConnectionUnreachable(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	unreachableURL := server.URL
	client := server.Client()
	server.Close() // nothing listens any more

	previousClient := httpClient
	previousURL, previousKey := system_setting.WorkerUrl, system_setting.WorkerValidKey
	t.Cleanup(func() {
		httpClient = previousClient
		system_setting.WorkerUrl, system_setting.WorkerValidKey = previousURL, previousKey
	})
	httpClient = client
	system_setting.WorkerUrl = unreachableURL
	system_setting.WorkerValidKey = workerProbeTestKey

	result := ProbeWorkerConnection(context.Background())
	assert.Equal(t, WorkerProbeStatusUnreachable, result.Status)
}

func TestProbeWorkerConnectionTimeout(t *testing.T) {
	previousTimeout := workerProbeTimeout
	workerProbeTimeout = 50 * time.Millisecond
	t.Cleanup(func() { workerProbeTimeout = previousTimeout })

	release := make(chan struct{})
	installWorkerProbe(t, func(w http.ResponseWriter, r *http.Request) {
		<-release
	})
	t.Cleanup(func() { close(release) })

	start := time.Now()
	result := ProbeWorkerConnection(context.Background())
	assert.Equal(t, WorkerProbeStatusTimeout, result.Status)
	assert.Less(t, time.Since(start), 10*time.Second, "the probe stops at its own timeout")
}

func TestProbeWorkerConnectionNeverLeaksKey(t *testing.T) {
	installWorkerProbe(t, func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "failure mentioning "+workerProbeTestKey, http.StatusBadGateway)
	})

	result := ProbeWorkerConnection(context.Background())
	assert.Equal(t, WorkerProbeStatusTargetFailed, result.Status)
	assert.NotContains(t, string(result.Status), workerProbeTestKey)
}

func TestIsTraceResponseBody(t *testing.T) {
	assert.True(t, isTraceResponseBody([]byte(workerProbeTraceBody)))
	assert.True(t, isTraceResponseBody([]byte("ip=1.2.3.4\ncolo=LAX\n")))
	assert.False(t, isTraceResponseBody([]byte("ip=1.2.3.4\n")), "missing colo")
	assert.False(t, isTraceResponseBody([]byte("colo=SJC\n")), "missing ip")
	assert.False(t, isTraceResponseBody([]byte("<html>ip=1 colo=x</html>")), "markers must start their own line")
	assert.False(t, isTraceResponseBody(nil))
}
