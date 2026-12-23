package controller

import (
	"errors"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

// FingerprintBankStatusResponse is what the console reads before and after an
// update. It carries only the bank identity, never the detector bytes.
type FingerprintBankStatusResponse struct {
	service.FingerprintBankStatus
	Stored int `json:"stored,omitempty"`
}

// FingerprintBankTaskResponse is the queued background update the console polls
// after confirming. A repeated click returns the same task while it runs.
type FingerprintBankTaskResponse struct {
	service.FingerprintBankTaskState
	Created bool `json:"created,omitempty"`
}

// GetFingerprintBankStatus reports the reference bank in use.
func GetFingerprintBankStatus(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	status := service.FingerprintBankStatusSnapshot()
	common.ApiSuccess(c, status)
}

// CheckFingerprintBankUpdate compares the active bank with the published
// release without storing anything.
func CheckFingerprintBankUpdate(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	check, err := service.CheckFingerprintBank(c.Request.Context(), nil)
	if err != nil {
		statusCode := http.StatusInternalServerError
		if errors.Is(err, service.ErrFingerprintBankDirectoryOverride) {
			statusCode = http.StatusConflict
		}
		common.ApiErrorStatus(c, statusCode, err)
		return
	}
	common.ApiSuccess(c, check)
}

// UpdateFingerprintBank queues the adoption of the published release after
// re-verifying the confirmed detector and returns at once. The download,
// checksum and activation run on the system task runner, so closing the page
// does not cancel them and a reload finds the same task.
func UpdateFingerprintBank(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	var request struct {
		DetectorSHA256 string `json:"detector_sha256"`
	}
	if c.Request.Body != nil {
		// The body is optional: an empty request adopts whatever is published.
		if err := common.DecodeJson(c.Request.Body, &request); err != nil {
			common.ApiErrorStatus(c, http.StatusBadRequest, errors.New("Invalid parameters"))
			return
		}
	}
	task, created, err := service.StartFingerprintBankUpdateTask(strings.ToLower(strings.TrimSpace(request.DetectorSHA256)), c.GetInt("id"))
	if err != nil {
		statusCode := http.StatusInternalServerError
		switch {
		case errors.Is(err, service.ErrFingerprintBankDirectoryOverride), errors.Is(err, service.ErrFingerprintBankChanged):
			statusCode = http.StatusConflict
		}
		common.ApiErrorStatus(c, statusCode, err)
		return
	}
	response := FingerprintBankTaskResponse{
		FingerprintBankTaskState: service.FingerprintBankTaskState{
			TaskID: task.TaskID,
			Status: task.Status,
			Active: true,
		},
		Created: created,
	}
	// The queued request itself is audited here; the final outcome is written by
	// the task runner through the same durable audit path the reset uses.
	recordManageAudit(c, "fingerprint_bank.update_started", map[string]any{"task_id": task.TaskID})
	common.ApiSuccess(c, response)
}

// GetFingerprintBankUpdateTask reports the newest bank update task so a
// reloaded page or another instance sees an update already in progress or its
// finished outcome.
func GetFingerprintBankUpdateTask(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	state, err := service.FingerprintBankUpdateTaskSnapshot()
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if state == nil {
		common.ApiSuccess(c, nil)
		return
	}
	common.ApiSuccess(c, FingerprintBankTaskResponse{FingerprintBankTaskState: *state})
}

// ResetFingerprintBank returns every instance to the built-in bank.
func ResetFingerprintBank(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	status, err := service.ResetFingerprintBank(c.Request.Context())
	if err != nil {
		statusCode := http.StatusInternalServerError
		if errors.Is(err, service.ErrFingerprintBankDirectoryOverride) {
			statusCode = http.StatusConflict
		}
		common.ApiErrorStatus(c, statusCode, err)
		return
	}
	recordManageAudit(c, "fingerprint_bank.reset", map[string]any{"built_at": status.BuiltAt})
	common.ApiSuccess(c, status)
}

// GetFingerprintBankStored lists kept releases so an operator can see what was
// adopted before. Detection status only; no payload.
func GetFingerprintBankStored(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	banks, err := service.FingerprintBankStoredList(c.Request.Context(), 10)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{"items": banks})
}
