package service

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/system_setting"
)

// Worker proxy connection probe. The probe always asks the saved worker to
// fetch the fixed public trace URL (model.DefaultTraceURL, the same endpoint
// instance DNS rotation uses by default); the target is never taken from the
// request, so this cannot be turned into an SSRF relay. The probe reads and
// discards a bounded prefix of the worker response only to distinguish "key
// rejected" from "worker reachable but target fetch failed"; the body is
// never returned to the caller or logged. The access key travels only inside
// the worker payload and must never appear in results, logs, or messages.

// WorkerProbeStatus identifies each probe outcome for the UI and tests.
type WorkerProbeStatus string

const (
	WorkerProbeStatusNotConfigured WorkerProbeStatus = "not_configured"
	WorkerProbeStatusUnreachable   WorkerProbeStatus = "unreachable"
	WorkerProbeStatusTimeout       WorkerProbeStatus = "timeout"
	WorkerProbeStatusUnauthorized  WorkerProbeStatus = "unauthorized"
	WorkerProbeStatusTargetFailed  WorkerProbeStatus = "target_failed"
	WorkerProbeStatusSuccess       WorkerProbeStatus = "success"
)

const workerProbeTimeout = 10 * time.Second

// WorkerProbeResult is the outcome of one worker connection test. Latency is
// only meaningful for WorkerProbeStatusSuccess.
type WorkerProbeResult struct {
	Status    WorkerProbeStatus `json:"status"`
	LatencyMs int64             `json:"latency_ms"`
}

// workerProbeTransport is a package-level test seam; production leaves it nil
// and the probe dials through a fresh default transport with the probe timeout.
var workerProbeTransport http.RoundTripper

func workerProbeHTTPClient() *http.Client {
	transport := workerProbeTransport
	if transport == nil {
		transport = http.DefaultTransport
	}
	return &http.Client{Transport: transport, Timeout: workerProbeTimeout}
}

// ProbeWorkerConnection tests the saved worker settings by asking the worker
// to fetch model.DefaultTraceURL. It never accepts a target URL from callers
// and never returns or logs the worker response body or the access key.
func ProbeWorkerConnection(ctx context.Context) WorkerProbeResult {
	workerURL := strings.TrimSpace(system_setting.WorkerUrl)
	if workerURL == "" {
		return WorkerProbeResult{Status: WorkerProbeStatusNotConfigured}
	}
	if !strings.HasSuffix(workerURL, "/") {
		workerURL += "/"
	}

	workerPayload, err := common.Marshal(&WorkerRequest{
		URL: model.DefaultTraceURL,
		Key: system_setting.WorkerValidKey,
	})
	if err != nil {
		return WorkerProbeResult{Status: WorkerProbeStatusUnreachable}
	}

	probeCtx, cancel := context.WithTimeout(ctx, workerProbeTimeout)
	defer cancel()
	request, err := http.NewRequestWithContext(probeCtx, http.MethodPost, workerURL, bytes.NewBuffer(workerPayload))
	if err != nil {
		return WorkerProbeResult{Status: WorkerProbeStatusUnreachable}
	}
	request.Header.Set("Content-Type", "application/json")

	start := time.Now()
	response, err := workerProbeHTTPClient().Do(request)
	if err != nil {
		var urlErr *url.Error
		if errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &urlErr) && urlErr.Timeout()) {
			return WorkerProbeResult{Status: WorkerProbeStatusTimeout}
		}
		return WorkerProbeResult{Status: WorkerProbeStatusUnreachable}
	}
	defer response.Body.Close()
	latencyMs := time.Since(start).Milliseconds()

	// Read and discard a bounded prefix only to confirm the worker produced a
	// terminal answer; the body never leaves this function.
	_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 4096))

	if response.StatusCode == http.StatusUnauthorized || response.StatusCode == http.StatusForbidden {
		return WorkerProbeResult{Status: WorkerProbeStatusUnauthorized}
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return WorkerProbeResult{Status: WorkerProbeStatusTargetFailed}
	}
	return WorkerProbeResult{Status: WorkerProbeStatusSuccess, LatencyMs: latencyMs}
}
