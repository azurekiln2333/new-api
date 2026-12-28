package controller

import (
	"net/http"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/service"

	"github.com/gin-gonic/gin"
)

// TestWorkerConnection runs the saved worker settings against the fixed trace
// target (service.ProbeWorkerConnection). The request carries no target URL,
// and the response never includes the worker access key or the worker
// response body.
func TestWorkerConnection(c *gin.Context) {
	result := service.ProbeWorkerConnection(c.Request.Context())
	if result.Status == service.WorkerProbeStatusNotConfigured {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Worker URL is not configured"), gin.H{"status": string(result.Status)})
		return
	}
	if result.Status != service.WorkerProbeStatusSuccess {
		common.ApiErrorMsg(c, workerProbeFailureMessage(result.Status))
		common.SysLog(common.LogText("worker connection test failed: status=%s", string(result.Status)))
		return
	}
	common.ApiSuccess(c, gin.H{
		"status":     string(result.Status),
		"latency_ms": result.LatencyMs,
	})
}

// workerProbeFailureMessage maps a probe failure to the fixed English message
// that is also a key in the frontend locale files.
func workerProbeFailureMessage(status service.WorkerProbeStatus) string {
	switch status {
	case service.WorkerProbeStatusUnreachable:
		return "Cannot connect to the worker"
	case service.WorkerProbeStatusTimeout:
		return "Worker connection test timed out"
	case service.WorkerProbeStatusUnauthorized:
		return "Worker rejected the access key"
	case service.WorkerProbeStatusTargetFailed:
		return "Worker is reachable but failed to fetch the target URL"
	case service.WorkerProbeStatusNotWorker:
		return "The address is reachable but it is not a worker"
	default:
		return "Worker connection test failed"
	}
}
