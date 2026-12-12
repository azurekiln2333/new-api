package controller

import (
	"errors"
	"net/http"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

func GetCPASettings(c *gin.Context) {
	settings, err := model.GetCPASettings(c.Request.Context())
	if err != nil {
		writeCPAError(c, err)
		return
	}
	common.ApiSuccess(c, settings)
}

func UpdateCPASettings(c *gin.Context) {
	var input model.CPASettingsUpdate
	if err := common.DecodeJsonBody(http.MaxBytesReader(c.Writer, c.Request.Body, 16<<10), &input); err != nil || model.ValidateCPASettingsUpdate(input) != nil {
		writeCPAError(c, model.ErrCPASettingsInvalid)
		return
	}
	operation, err := service.CPASettingsOperation(input)
	if err != nil {
		writeCPAError(c, model.ErrCPASettingsInvalid)
		return
	}
	authorization := middleware.RequireSecurityProof(c, operation)
	if authorization == nil {
		return
	}
	keyAction := "keep"
	if input.ManagementKey != "" {
		keyAction = "replace"
	}
	if input.ClearKey {
		keyAction = "clear"
	}
	draft := buildAuditDraft(snapshotAuditActor(c), "option.update", map[string]any{
		"key": "cpa", "key_action": keyAction, "verification_method": authorization.Method,
	})
	settings, err := model.UpdateCPASettings(c.Request.Context(), input, authorization, draft)
	input.ManagementKey = ""
	if err != nil {
		writeCPAError(c, err)
		return
	}
	markAuditLogged(c)
	common.ApiSuccess(c, settings)
}

func TestCPAConnection(c *gin.Context) {
	var input service.CPAProbeContext
	if err := common.DecodeJsonBody(http.MaxBytesReader(c.Writer, c.Request.Body, 1024), &input); err != nil {
		writeCPAError(c, model.ErrCPASettingsInvalid)
		return
	}
	encoded, err := common.Marshal(input)
	if err != nil {
		writeCPAError(c, model.ErrCPASettingsInvalid)
		return
	}
	authorization := middleware.RequireSecurityProof(c, service.VerificationOperation{Scope: service.VerificationScopeCPAProbe, Context: encoded})
	if authorization == nil {
		return
	}
	result, err := service.DefaultCPAClient.TestConnection(c.Request.Context(), input.Revision)
	if err != nil {
		writeCPAError(c, err)
		return
	}
	common.ApiSuccess(c, result)
}

func ListCPACredentials(c *gin.Context) {
	result, err := service.DefaultCPAClient.ListCredentials(c.Request.Context())
	if err != nil {
		writeCPAError(c, err)
		return
	}
	common.ApiSuccess(c, result)
}

func GetCPACredentialUsage(c *gin.Context) {
	result, err := service.DefaultCPAClient.CredentialUsage(c.Request.Context(), c.Param("auth_index"))
	if err != nil {
		writeCPAError(c, err)
		return
	}
	common.ApiSuccess(c, result)
}

// ImportCPACredentials downloads provider credentials only into request-owned
// server memory, then persists through the same encrypted offline importer.
func ImportCPACredentials(c *gin.Context) {
	identity, ok := middleware.GetSessionAuthIdentity(c)
	if !ok || c.GetBool("use_access_token") || c.GetInt("role") != common.RoleRootUser {
		writeCPAError(c, model.ErrUserSessionInactive)
		return
	}
	var fields map[string]common.RawMessage
	var input service.CPAImportContext
	if common.DecodeJsonBody(http.MaxBytesReader(c.Writer, c.Request.Body, 16<<10), &fields) != nil || len(fields) != 2 ||
		common.GetJsonType(fields["revision"]) != "string" || common.GetJsonType(fields["auth_indexes"]) != "array" ||
		common.Unmarshal(fields["revision"], &input.Revision) != nil || common.Unmarshal(fields["auth_indexes"], &input.AuthIndexes) != nil || input.Normalize() != nil {
		writeCPAError(c, model.ErrCPASettingsInvalid)
		return
	}
	operation, err := service.CPAImportOperation(input)
	if err != nil {
		writeCPAError(c, model.ErrCPASettingsInvalid)
		return
	}
	authorization := middleware.RequireSecurityProof(c, operation)
	if authorization == nil {
		return
	}
	ctx := c.Request.Context()
	if ctx.Err() != nil || service.ValidateFlowAuthorization(identity, operation, authorization) != nil {
		writeCPAError(c, model.ErrUserSessionInactive)
		return
	}
	settings, err := model.CheckCPARequest(ctx)
	if err != nil {
		writeCPAError(c, err)
		return
	}
	if settings.Revision != input.Revision {
		writeCPAError(c, model.ErrCPASettingsChanged)
		return
	}
	actor := snapshotAuditActor(c)
	// Durable authorization precedes remote secret disclosure as well as local
	// writes. It records counts/method only, not filenames or credential IDs.
	draft := buildAuditDraft(actor, "cpa.credentials.import.authorization", map[string]any{
		"count": len(input.AuthIndexes), "verification_method": authorization.Method,
	})
	if err := model.WithCPAImportAuthorization(ctx, input.Revision, authorization, draft, func(*gorm.DB) error { return nil }); err != nil {
		writeCPAError(c, err)
		return
	}
	files, err := service.DefaultCPAClient.DownloadCredentialFiles(ctx, input, authorization)
	defer func() {
		for _, file := range files {
			clear(file.Data)
		}
	}()
	if err != nil {
		writeCPAError(c, err)
		return
	}
	if ctx.Err() != nil || service.ValidateFlowAuthorization(identity, operation, authorization) != nil {
		writeCPAError(c, model.ErrUserSessionInactive)
		return
	}
	draft = buildAuditDraft(actor, "cpa.credentials.import", map[string]any{
		"count": len(files), "verification_method": authorization.Method,
	})
	var result service.AccountCredentialImportResult
	err = model.WithCPAImportAuthorization(ctx, input.Revision, authorization, draft, func(tx *gorm.DB) error {
		var importErr error
		result, importErr = service.ImportAccountCredentialFiles(ctx, "cliproxy-auth-files", files, tx)
		return importErr
	})
	if err != nil {
		writeCPAError(c, err)
		return
	}
	markAuditLogged(c)
	common.ApiSuccess(c, result)
}

// Upstream bodies, HTTP errors, database errors and the sealed key never reach
// a browser or process logger. Existing locale keys label stable error classes.
func writeCPAError(c *gin.Context, err error) {
	status, code, class, message := http.StatusBadGateway, "CPA_REQUEST_FAILED", "network", "Upstream request failed"
	switch {
	case errors.Is(err, model.ErrCPASettingsInvalid):
		status, code, class, message = http.StatusBadRequest, "CPA_SETTINGS_INVALID", "settings", "Invalid parameters"
	case errors.Is(err, model.ErrCPASettingsChanged):
		status, code, class, message = http.StatusConflict, "CPA_SETTINGS_CHANGED", "settings", "Please try again later."
	case errors.Is(err, model.ErrCPANotConfigured):
		status, code, class, message = http.StatusServiceUnavailable, "CPA_NOT_CONFIGURED", "settings", "Please try again later."
	case errors.Is(err, model.ErrCPAAuthFailed):
		status, code, class, message = http.StatusBadGateway, "CPA_AUTH_FAILED", "auth", "Upstream request failed"
	case errors.Is(err, model.ErrCPABusy):
		status, code, class, message = http.StatusConflict, "CPA_BUSY", "busy", "Please try again later."
	case errors.Is(err, model.ErrCPAUncertain):
		status, code, class, message = http.StatusServiceUnavailable, "CPA_OUTCOME_UNKNOWN", "uncertain", "Please try again later."
	case errors.Is(err, service.ErrAccountCredentialFileInvalid):
		status, code, class, message = http.StatusBadRequest, "CPA_CREDENTIAL_FILE_INVALID", "credential", "Invalid credential file"
	case errors.Is(err, common.ErrSecretBoxUnconfigured), errors.Is(err, common.ErrSecretBoxInvalid), errors.Is(err, model.ErrCPAStorage), errors.Is(err, model.ErrAccountStorage):
		status, code, class, message = http.StatusServiceUnavailable, "CPA_STORAGE_UNAVAILABLE", "storage", "Please try again later."
	case errors.Is(err, model.ErrUserSessionInactive):
		status, code, class, message = http.StatusForbidden, "SECURITY_PROOF_INVALID", "auth", "Security verification is no longer valid. Please verify again."
	case errors.Is(err, service.ErrCPAResponse):
		code, class, message = "CPA_INVALID_RESPONSE", "response", "Invalid response"
	case errors.Is(err, service.ErrCPACredentialNotFound):
		status, code, class, message = http.StatusNotFound, "CPA_CREDENTIAL_NOT_FOUND", "not_found", "Content not found."
	case errors.Is(err, service.ErrCPAUsageUnsupported):
		status, code, class, message = http.StatusBadRequest, "CPA_USAGE_UNSUPPORTED", "unsupported", "Unsupported operation"
	case errors.Is(err, service.ErrCPAUsageAuth):
		code, class, message = "CPA_CREDENTIAL_AUTH_FAILED", "credential_auth", "Upstream request failed"
	case errors.Is(err, service.ErrCPATimeout):
		status, code, class, message = http.StatusGatewayTimeout, "CPA_TIMEOUT", "timeout", "Request failed"
	case errors.Is(err, service.ErrCPARateLimited):
		code, class, message = "CPA_RATE_LIMITED", "rate_limit", "Too many requests"
	}
	common.ApiErrorStatus(c, status, common.NewMessage(message), gin.H{"code": code, "error_class": class})
}
