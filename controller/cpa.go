package controller

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// All CPA management endpoints require a live root browser session (never PATs,
// legacy tokens, or revoked sessions) with no-store responses.
func cpaSession(c *gin.Context) (model.AuthSessionIdentity, bool) {
	c.Header("Cache-Control", "no-store")
	identity, session := middleware.GetSessionAuthIdentity(c)
	if !session || c.GetInt("role") != common.RoleRootUser {
		common.ApiErrorStatus(c, http.StatusForbidden, common.NewMessage("Unauthorized, insufficient privileges"))
		return model.AuthSessionIdentity{}, false
	}
	_, user, err := service.ValidateLoginSession(identity)
	if err != nil || user.Role != common.RoleRootUser {
		common.ApiErrorStatus(c, http.StatusForbidden, common.NewMessage("Unauthorized, insufficient privileges"))
		return model.AuthSessionIdentity{}, false
	}
	return identity, true
}

func cpaSourceID(c *gin.Context) (int, bool) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		writeCPAError(c, model.ErrCPASettingsInvalid)
		return 0, false
	}
	return id, true
}

func GetCPASettings(c *gin.Context) {
	if _, ok := cpaSession(c); !ok {
		return
	}
	settings, err := model.GetCPASettings(c.Request.Context())
	if err != nil {
		writeCPAError(c, err)
		return
	}
	common.ApiSuccess(c, settings)
}

func UpdateCPASettings(c *gin.Context) {
	identity, ok := cpaSession(c)
	if !ok {
		return
	}
	var input model.CPASettingsUpdate
	if err := common.DecodeJsonBody(http.MaxBytesReader(c.Writer, c.Request.Body, 16<<10), &input); err != nil || model.ValidateCPASettingsUpdate(input) != nil {
		writeCPAError(c, model.ErrCPASettingsInvalid)
		return
	}
	keyAction := "keep"
	if input.ManagementKey != "" {
		keyAction = "replace"
	}
	if input.ClearKey {
		keyAction = "clear"
	}
	verificationMethod := "session"
	if keyAction != "keep" {
		operation, err := service.CPASettingsOperation(input)
		if err != nil {
			writeCPAError(c, model.ErrCPASettingsInvalid)
			return
		}
		authorization := middleware.RequireSecurityProof(c, operation)
		if authorization == nil {
			return
		}
		verificationMethod = authorization.Method
	}
	draft := buildAuditDraft(snapshotAuditActor(c), "option.update", map[string]any{
		"key": "cpa", "key_action": keyAction, "verification_method": verificationMethod,
	})
	settings, err := model.UpdateCPASettings(c.Request.Context(), input, identity, draft)
	input.ManagementKey = ""
	if err != nil {
		writeCPAError(c, err)
		return
	}
	markAuditLogged(c)
	common.ApiSuccess(c, settings)
}

type cpaConnectionTestRequest struct {
	Revision      string `json:"revision,omitempty"`
	BaseURL       string `json:"base_url,omitempty"`
	ManagementKey string `json:"management_key,omitempty"`
}

func TestCPAConnection(c *gin.Context) {
	if _, ok := cpaSession(c); !ok {
		return
	}
	var input cpaConnectionTestRequest
	if err := common.DecodeJsonBody(http.MaxBytesReader(c.Writer, c.Request.Body, 16<<10), &input); err != nil {
		writeCPAError(c, model.ErrCPASettingsInvalid)
		return
	}
	var (
		result *service.CPACredentialsResult
		err    error
	)
	if input.BaseURL != "" || input.ManagementKey != "" {
		result, err = service.DefaultCPAClient.TestDraftConnection(c.Request.Context(), input.BaseURL, input.ManagementKey)
	} else {
		result, err = service.DefaultCPAClient.TestConnection(c.Request.Context(), input.Revision)
	}
	input.ManagementKey = ""
	if err != nil {
		writeCPAError(c, err)
		return
	}
	common.ApiSuccess(c, result)
}

func ListCPACredentials(c *gin.Context) {
	if _, ok := cpaSession(c); !ok {
		return
	}
	result, err := service.DefaultCPAClient.ListCredentials(c.Request.Context())
	if err != nil {
		writeCPAError(c, err)
		return
	}
	common.ApiSuccess(c, result)
}

func GetCPACredentialUsage(c *gin.Context) {
	if _, ok := cpaSession(c); !ok {
		return
	}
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
	ctx := c.Request.Context()
	if ctx.Err() != nil {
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
		"count": len(input.AuthIndexes), "verification_method": "session",
	})
	if err := model.WithCPAImportAuthorization(ctx, input.Revision, identity, draft, func(*gorm.DB) error { return nil }); err != nil {
		writeCPAError(c, err)
		return
	}
	files, err := service.DefaultCPAClient.DownloadCredentialFiles(ctx, input, identity)
	defer func() {
		for _, file := range files {
			clear(file.Data)
		}
	}()
	if err != nil {
		writeCPAError(c, err)
		return
	}
	if ctx.Err() != nil {
		writeCPAError(c, model.ErrUserSessionInactive)
		return
	}
	draft = buildAuditDraft(actor, "cpa.credentials.import", map[string]any{
		"count": len(files), "verification_method": "session",
	})
	var result service.AccountCredentialImportResult
	err = model.WithCPAImportAuthorization(ctx, input.Revision, identity, draft, func(tx *gorm.DB) error {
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

func ListCPASources(c *gin.Context) {
	if _, ok := cpaSession(c); !ok {
		return
	}
	sources, err := model.ListCPASources(c.Request.Context())
	if err != nil {
		writeCPAError(c, err)
		return
	}
	common.ApiSuccess(c, sources)
}

func CreateCPASource(c *gin.Context) {
	identity, ok := cpaSession(c)
	if !ok {
		return
	}
	var input model.CPASourceInput
	if err := common.DecodeJsonBody(http.MaxBytesReader(c.Writer, c.Request.Body, 16<<10), &input); err != nil {
		writeCPAError(c, model.ErrCPASettingsInvalid)
		return
	}
	_, baseURL, err := model.ValidateCPASourceInput(input, true)
	if err != nil {
		writeCPAError(c, err)
		return
	}
	operation, err := service.CPASettingsOperation(model.CPASettingsUpdate{
		BaseURL: baseURL, Revision: "source:create", ManagementKey: input.ManagementKey,
	})
	if err != nil {
		writeCPAError(c, model.ErrCPASettingsInvalid)
		return
	}
	authorization := middleware.RequireSecurityProof(c, operation)
	if authorization == nil {
		return
	}
	draft := buildAuditDraft(snapshotAuditActor(c), "cpa_source.create", map[string]any{
		"key_action": "replace", "verification_method": authorization.Method,
	})
	created, err := model.CreateCPASource(c.Request.Context(), input, identity, draft)
	input.ManagementKey = ""
	if err != nil {
		writeCPAError(c, err)
		return
	}
	// Pull usage once right away, without waiting for the schedule.
	if created.Enabled {
		service.RequestCPAUsageRefresh(c.Request.Context())
	}
	markAuditLogged(c)
	common.ApiSuccess(c, created)
}

func UpdateCPASource(c *gin.Context) {
	identity, ok := cpaSession(c)
	if !ok {
		return
	}
	id, ok := cpaSourceID(c)
	if !ok {
		return
	}
	var input model.CPASourceInput
	if err := common.DecodeJsonBody(http.MaxBytesReader(c.Writer, c.Request.Body, 16<<10), &input); err != nil {
		writeCPAError(c, model.ErrCPASettingsInvalid)
		return
	}
	keyAction := "keep"
	if input.ManagementKey != "" {
		keyAction = "replace"
	}
	if input.ClearKey {
		keyAction = "clear"
	}
	verificationMethod := "session"
	if keyAction != "keep" {
		if _, _, err := model.ValidateCPASourceInput(input, false); err != nil {
			writeCPAError(c, err)
			return
		}
		source, err := model.GetCPASource(c.Request.Context(), id)
		if err != nil {
			writeCPAError(c, err)
			return
		}
		// Bind the existing settings proof to both the source and its current
		// revision, keeping legacy settings and other sources distinct.
		if input.Revision == "" || input.Revision != source.Revision {
			writeCPAError(c, model.ErrCPASettingsChanged)
			return
		}
		operation, err := service.CPASettingsOperation(model.CPASettingsUpdate{
			BaseURL: input.BaseURL, Revision: "source:" + strconv.Itoa(id) + ":" + input.Revision, ManagementKey: input.ManagementKey, ClearKey: input.ClearKey,
		})
		if err != nil {
			writeCPAError(c, model.ErrCPASettingsInvalid)
			return
		}
		authorization := middleware.RequireSecurityProof(c, operation)
		if authorization == nil {
			return
		}
		verificationMethod = authorization.Method
	}
	draft := buildAuditDraft(snapshotAuditActor(c), "cpa_source.update", map[string]any{
		"source_id": id, "key_action": keyAction, "verification_method": verificationMethod,
	})
	saved, err := model.UpdateCPASource(c.Request.Context(), id, input, identity, draft)
	input.ManagementKey = ""
	if err != nil {
		writeCPAError(c, err)
		return
	}
	service.DefaultCPAClient.InvalidateSourceCache(id)
	// Saving starts a new revision that hides the stored usage, so pull it again
	// instead of leaving the page empty until the next scheduled run.
	if saved.Enabled {
		service.RequestCPAUsageRefresh(c.Request.Context())
	}
	markAuditLogged(c)
	common.ApiSuccess(c, saved)
}

func DeleteCPASource(c *gin.Context) {
	identity, ok := cpaSession(c)
	if !ok {
		return
	}
	id, ok := cpaSourceID(c)
	if !ok {
		return
	}
	draft := buildAuditDraft(snapshotAuditActor(c), "cpa_source.delete", map[string]any{
		"source_id": id, "verification_method": "session",
	})
	if err := model.DeleteCPASource(c.Request.Context(), id, identity, draft); err != nil {
		writeCPAError(c, err)
		return
	}
	service.DefaultCPAClient.InvalidateSourceCache(id)
	markAuditLogged(c)
	common.ApiSuccess(c, gin.H{"id": id})
}

type cpaSourceTestRequest struct {
	ID            int    `json:"id,omitempty"`
	BaseURL       string `json:"base_url,omitempty"`
	ManagementKey string `json:"management_key,omitempty"`
}

func TestCPASourceConnection(c *gin.Context) {
	if _, ok := cpaSession(c); !ok {
		return
	}
	var input cpaSourceTestRequest
	if err := common.DecodeJsonBody(http.MaxBytesReader(c.Writer, c.Request.Body, 16<<10), &input); err != nil {
		writeCPAError(c, model.ErrCPASettingsInvalid)
		return
	}
	result, err := service.DefaultCPAClient.TestSourceConnection(c.Request.Context(), input.ID, input.BaseURL, input.ManagementKey)
	input.ManagementKey = ""
	if err != nil {
		writeCPAError(c, err)
		return
	}
	common.ApiSuccess(c, result)
}

type cpaSourceErrorView struct {
	SourceID   int    `json:"source_id"`
	SourceName string `json:"source_name"`
	Code       string `json:"code"`
	ErrorClass string `json:"error_class"`
	Message    string `json:"message"`
}

func ListAllCPACredentials(c *gin.Context) {
	if _, ok := cpaSession(c); !ok {
		return
	}
	sourceID := 0
	if raw, present := c.GetQuery("source_id"); present && raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed <= 0 {
			writeCPAError(c, model.ErrCPASettingsInvalid)
			return
		}
		sourceID = parsed
	}
	items, failures, fetchedAt, err := service.DefaultCPAClient.ListAllSourceCredentials(c.Request.Context(), sourceID)
	if err != nil {
		writeCPAError(c, err)
		return
	}
	errorViews := make([]cpaSourceErrorView, 0, len(failures))
	for _, failure := range failures {
		_, code, class, message := cpaErrorInfo(failure.Err)
		errorViews = append(errorViews, cpaSourceErrorView{
			SourceID:   failure.SourceID,
			SourceName: failure.SourceName,
			Code:       code,
			ErrorClass: class,
			Message:    message,
		})
	}
	common.ApiSuccess(c, gin.H{
		"items":      items,
		"errors":     errorViews,
		"fetched_at": fetchedAt,
	})
}

func GetCPASourceCredentialUsage(c *gin.Context) {
	if _, ok := cpaSession(c); !ok {
		return
	}
	id, ok := cpaSourceID(c)
	if !ok {
		return
	}
	result, err := service.DefaultCPAClient.SourceCredentialUsage(c.Request.Context(), id, c.Param("auth_index"))
	if err != nil {
		// A provider refusal still has last-good numbers in the database; send
		// them with the error instead of dropping the snapshot the list shows.
		if snapshot, snapshotErr := service.DefaultCPAClient.SourceCredentialUsageSnapshot(c.Request.Context(), id, c.Param("auth_index")); snapshotErr == nil && snapshot != nil {
			status, code, class, message := cpaErrorInfo(err)
			common.ApiErrorStatus(c, status, common.NewMessage(message), gin.H{
				"code": code, "error_class": class, "usage_snapshot": snapshot,
			})
			return
		}
		writeCPAError(c, err)
		return
	}
	common.ApiSuccess(c, result)
}

type cpaCredentialStatusItem struct {
	AuthIndex string `json:"auth_index"`
	Disabled  *bool  `json:"disabled"`
}

// PatchCPACredentialStatus enables or disables CPA credentials through CPA's
// own /auth-files/status management API. Each item reports its own outcome.
func PatchCPACredentialStatus(c *gin.Context) {
	if _, ok := cpaSession(c); !ok {
		return
	}
	sourceID, ok := cpaSourceID(c)
	if !ok {
		return
	}
	var input struct {
		Items []cpaCredentialStatusItem `json:"items"`
	}
	if err := common.DecodeJsonBody(http.MaxBytesReader(c.Writer, c.Request.Body, 1<<20), &input); err != nil ||
		len(input.Items) == 0 || len(input.Items) > 100 {
		writeCPAError(c, model.ErrCPASettingsInvalid)
		return
	}
	for _, item := range input.Items {
		if item.AuthIndex == "" || len(item.AuthIndex) > 128 || strings.ContainsAny(item.AuthIndex, "/\\\x00\r\n") || item.Disabled == nil {
			writeCPAError(c, model.ErrCPASettingsInvalid)
			return
		}
	}
	items := make([]gin.H, 0, len(input.Items))
	for _, item := range input.Items {
		result := gin.H{"auth_index": item.AuthIndex, "success": true, "message": ""}
		if err := service.DefaultCPAClient.PatchCPACredentialStatus(c.Request.Context(), sourceID, item.AuthIndex, *item.Disabled); err != nil {
			_, code, class, message := cpaErrorInfo(err)
			result["success"], result["code"], result["error_class"], result["message"] = false, code, class, message
		}
		items = append(items, result)
	}
	// The credential lists are cached for a minute; drop them so the next list
	// shows the new state.
	service.DefaultCPAClient.InvalidateSourceCache(sourceID)
	service.DefaultCPAClient.InvalidateSourceCache(0)
	// The toggle changes upstream credential state, so it carries the same
	// durable audit obligation as the other CPA credential mutations. Only the
	// source id, auth indices, requested state and per-item outcome are recorded.
	auditItems := make([]map[string]any, 0, len(input.Items))
	for index, item := range input.Items {
		auditItems = append(auditItems, map[string]any{
			"auth_index": item.AuthIndex, "disabled": *item.Disabled, "success": items[index]["success"],
		})
	}
	if _, err := model.RecordManagementAuditDurable(c.Request.Context(), buildAuditDraft(snapshotAuditActor(c), "cpa.credentials.status", map[string]any{
		"source_id": sourceID, "items": auditItems, "verification_method": "session",
	})); err != nil {
		writeCPAError(c, err)
		return
	}
	markAuditLogged(c)
	common.ApiSuccess(c, gin.H{"items": items})
}

func cpaErrorInfo(err error) (status int, code, class, message string) {
	status, code, class, message = http.StatusBadGateway, "CPA_REQUEST_FAILED", "network", "Upstream request failed"
	switch {
	case errors.Is(err, model.ErrCPASettingsInvalid):
		status, code, class, message = http.StatusBadRequest, "CPA_SETTINGS_INVALID", "settings", "Invalid parameters"
	case errors.Is(err, model.ErrCPASourceNotFound):
		status, code, class, message = http.StatusNotFound, "CPA_SOURCE_NOT_FOUND", "not_found", "Content not found."
	case errors.Is(err, model.ErrCPASourceDisabled):
		status, code, class, message = http.StatusConflict, "CPA_SOURCE_DISABLED", "settings", "Please try again later."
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
	return status, code, class, message
}

// Upstream bodies, HTTP errors, database errors and the sealed key never reach
// a browser or process logger. Existing locale keys label stable error classes.
func writeCPAError(c *gin.Context, err error) {
	status, code, class, message := cpaErrorInfo(err)
	common.ApiErrorStatus(c, status, common.NewMessage(message), gin.H{"code": code, "error_class": class})
}
