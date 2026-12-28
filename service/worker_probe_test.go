package service

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/system_setting"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const workerProbeTestKey = "worker-probe-test-key-do-not-log"

// installWorkerProbe routes the probe through the package transport seam to the
// given handler and points the saved worker settings at it. It restores the
// seam and the settings afterwards.
func installWorkerProbe(t *testing.T, handler http.HandlerFunc) {
	t.Helper()
	previousTransport := workerProbeTransport
	previousURL, previousKey := system_setting.WorkerUrl, system_setting.WorkerValidKey
	t.Cleanup(func() {
		workerProbeTransport = previousTransport
		system_setting.WorkerUrl, system_setting.WorkerValidKey = previousURL, previousKey
	})
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	workerProbeTransport = server.Client().Transport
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
		w.WriteHeader(http.StatusOK)
	})

	result := ProbeWorkerConnection(context.Background())
	assert.Equal(t, WorkerProbeStatusSuccess, result.Status)
	assert.GreaterOrEqual(t, result.LatencyMs, int64(0))
	assert.Equal(t, model.DefaultTraceURL, payload.URL, "the probe always fetches the fixed trace target")
	assert.Equal(t, workerProbeTestKey, payload.Key, "the saved key is forwarded to the worker only")
	assert.Empty(t, payload.Method)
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
	transport := server.Client().Transport
	server.Close() // nothing listens any more

	previousTransport := workerProbeTransport
	previousURL, previousKey := system_setting.WorkerUrl, system_setting.WorkerValidKey
	t.Cleanup(func() {
		workerProbeTransport = previousTransport
		system_setting.WorkerUrl, system_setting.WorkerValidKey = previousURL, previousKey
	})
	workerProbeTransport = transport
	system_setting.WorkerUrl = unreachableURL
	system_setting.WorkerValidKey = workerProbeTestKey

	result := ProbeWorkerConnection(context.Background())
	assert.Equal(t, WorkerProbeStatusUnreachable, result.Status)
}

func TestProbeWorkerConnectionTimeout(t *testing.T) {
	release := make(chan struct{})
	installWorkerProbe(t, func(w http.ResponseWriter, r *http.Request) {
		<-release
	})
	t.Cleanup(func() { close(release) })

	start := time.Now()
	result := ProbeWorkerConnection(context.Background())
	assert.Equal(t, WorkerProbeStatusTimeout, result.Status)
	assert.Less(t, time.Since(start), 15*time.Second, "the probe stops at its own timeout")
}

func TestProbeWorkerConnectionNeverLeaksKey(t *testing.T) {
	installWorkerProbe(t, func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "failure mentioning "+workerProbeTestKey, http.StatusBadGateway)
	})

	result := ProbeWorkerConnection(context.Background())
	assert.Equal(t, WorkerProbeStatusTargetFailed, result.Status)
	serialized, err := common.Marshal(result)
	require.NoError(t, err)
	assert.False(t, strings.Contains(string(serialized), workerProbeTestKey), "the result must not carry the key or the worker body")
}
