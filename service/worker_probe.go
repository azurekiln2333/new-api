package service

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"bytes"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/system_setting"
)

// Worker proxy connection probe. The probe always asks the saved worker to
// fetch workerProbeTargetURL, a fixed public Cloudflare trace endpoint
// addressed by domain name; the target is never taken from the request, so
// this cannot be turned into an SSRF relay. The probe reads and discards a
// bounded prefix of the worker response only to classify the outcome and to
// verify the body really is a trace answer; the body is never returned to the
// caller or logged. The access key travels only inside the worker payload and
// must never appear in results, logs, or messages.

// WorkerProbeStatus identifies each probe outcome for the UI and tests.
type WorkerProbeStatus string

const (
	WorkerProbeStatusNotConfigured WorkerProbeStatus = "not_configured"
	WorkerProbeStatusUnreachable   WorkerProbeStatus = "unreachable"
	WorkerProbeStatusTimeout       WorkerProbeStatus = "timeout"
	WorkerProbeStatusUnauthorized  WorkerProbeStatus = "unauthorized"
	WorkerProbeStatusTargetFailed  WorkerProbeStatus = "target_failed"
	WorkerProbeStatusNotWorker     WorkerProbeStatus = "not_worker"
	WorkerProbeStatusSuccess       WorkerProbeStatus = "success"
)

// workerProbeTargetURL is the fixed public address the probe asks the worker
// to fetch. It uses the Cloudflare trace endpoint by domain name: most
// production workers run on Cloudflare Workers, and a bare-IP target (such as
// model.DefaultTraceURL) can be refused by Cloudflare itself with 403, which
// would misreport a healthy worker as "key rejected". This constant is
// separate from the instance DNS rotation default on purpose.
const workerProbeTargetURL = "https://www.cloudflare.com/cdn-cgi/trace"

// workerProbeTimeout bounds the whole probe. It is a package-level variable so
// tests can shorten the timeout instead of waiting ten seconds.
var workerProbeTimeout = 10 * time.Second

// workerProbeBodyLimit bounds how much of the worker response body the probe
// reads for classification. The bytes are discarded inside this function.
const workerProbeBodyLimit = 4096

// WorkerProbeResult is the outcome of one worker connection test. Latency is
// only meaningful for WorkerProbeStatusSuccess.
type WorkerProbeResult struct {
	Status    WorkerProbeStatus `json:"status"`
	LatencyMs int64             `json:"latency_ms"`
}

// ProbeWorkerConnection tests the saved worker settings by asking the worker
// to fetch workerProbeTargetURL. It never accepts a target URL from callers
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
		URL: workerProbeTargetURL,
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

	// Use the same client DoWorkerRequest uses so proxy and TLS settings match
	// the real download path; the 10s budget comes from the request context.
	client := GetHttpClient()
	if client == nil {
		client = http.DefaultClient
	}

	start := time.Now()
	response, err := client.Do(request)
	if err != nil {
		var urlErr *url.Error
		if errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &urlErr) && urlErr.Timeout()) {
			return WorkerProbeResult{Status: WorkerProbeStatusTimeout}
		}
		return WorkerProbeResult{Status: WorkerProbeStatusUnreachable}
	}
	defer response.Body.Close()
	latencyMs := time.Since(start).Milliseconds()

	// Read and discard a bounded prefix only to classify the outcome; the body
	// never leaves this function.
	body, _ := io.ReadAll(io.LimitReader(response.Body, workerProbeBodyLimit))

	if response.StatusCode == http.StatusUnauthorized || response.StatusCode == http.StatusForbidden {
		return WorkerProbeResult{Status: WorkerProbeStatusUnauthorized}
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return WorkerProbeResult{Status: WorkerProbeStatusTargetFailed}
	}
	// A 200 alone does not prove a working worker: any reachable website saved
	// as the worker URL answers 200. Only a real trace body counts as success.
	if !isTraceResponseBody(body) {
		return WorkerProbeResult{Status: WorkerProbeStatusNotWorker}
	}
	return WorkerProbeResult{Status: WorkerProbeStatusSuccess, LatencyMs: latencyMs}
}

// isTraceResponseBody reports whether the body looks like a Cloudflare trace
// answer: `colo=` and `ip=` each on their own line.
func isTraceResponseBody(body []byte) bool {
	lines := strings.Split(string(body), "\n")
	hasColo, hasIP := false, false
	for _, line := range lines {
		line = strings.TrimRight(line, "\r")
		if strings.HasPrefix(line, "colo=") {
			hasColo = true
		}
		if strings.HasPrefix(line, "ip=") {
			hasIP = true
		}
	}
	return hasColo && hasIP
}
