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

// UpdateFingerprintBank adopts the published release after re-verifying it.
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
	status, err := service.UpdateFingerprintBank(c.Request.Context(), strings.ToLower(strings.TrimSpace(request.DetectorSHA256)), c.GetInt("id"))
	if err != nil {
		statusCode := http.StatusInternalServerError
		switch {
		case errors.Is(err, service.ErrFingerprintBankDirectoryOverride), errors.Is(err, service.ErrFingerprintBankChanged):
			statusCode = http.StatusConflict
		}
		common.ApiErrorStatus(c, statusCode, err)
		return
	}
	params := map[string]any{"built_at": status.BuiltAt, "model_count": status.ModelCount}
	if status.LastError != "" {
		// The selection is committed and every instance will use it; this text is
		// the reason this process has not loaded it yet.
		params["local_activation_warning"] = status.LastError
	}
	recordManageAudit(c, "fingerprint_bank.update", params)
	common.ApiSuccess(c, status)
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
