package controller

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/authz"
	"github.com/QuantumNous/new-api/setting/operation_setting"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// Security audit console API. Reads are guarded by authz.AuditRead in the
// router; the sensitive writes additionally validate a fresh, root-only proof
// here so a wrong body is rejected before the proof is consumed. No handler
// here touches storage outside model.SecurityAudit*.

func securityAuditQueryError(c *gin.Context) {
	common.ApiErrorStatus(c, http.StatusBadRequest, model.ErrSecurityAuditFilterInvalid,
		gin.H{"code": "AUDIT_FILTER_INVALID"})
}

// securityAuditQueryFromRequest reads the list filter. Every parse error is a
// client error; no field silently widens to "no filter".
func securityAuditQueryFromRequest(c *gin.Context) (model.SecurityAuditQuery, error) {
	filter := model.SecurityAuditQuery{}
	if value := strings.TrimSpace(c.Query("actor_user_id")); value != "" {
		parsed, err := strconv.Atoi(value)
		if err != nil || parsed <= 0 {
			return filter, model.ErrSecurityAuditFilterInvalid
		}
		filter.ActorUserId = parsed
	}
	filter.ActorEmail = c.Query("actor_email")
	filter.Username = c.Query("username")
	filter.Query = c.Query("q")
	filter.Action = c.Query("action")
	filter.Method = c.Query("method")
	filter.AuthMethod = c.Query("auth_method")
	filter.ClientIP = c.Query("client_ip")
	filter.Category = c.Query("category")
	filter.TokenRef = c.Query("token_ref")
	filter.RequestId = c.Query("request_id")
	if value := strings.TrimSpace(c.Query("success")); value != "" {
		parsed, err := strconv.ParseBool(value)
		if err != nil {
			return filter, model.ErrSecurityAuditFilterInvalid
		}
		filter.Success = &parsed
	}
	for key, target := range map[string]*int64{
		"start_timestamp": &filter.StartTimestamp,
		"end_timestamp":   &filter.EndTimestamp,
	} {
		if value := strings.TrimSpace(c.Query(key)); value != "" {
			parsed, err := strconv.ParseInt(value, 10, 64)
			if err != nil {
				return filter, model.ErrSecurityAuditFilterInvalid
			}
			*target = parsed
		}
	}
	if err := filter.Validate(); err != nil {
		return filter, err
	}
	return filter, nil
}

// securityAuditBoolQuery parses the strict include_raw/refresh-style flags.
func securityAuditBoolQuery(c *gin.Context, key string) (bool, error) {
	value := strings.TrimSpace(c.Query(key))
	if value == "" {
		return false, nil
	}
	return strconv.ParseBool(value)
}

// securityAuditCanReadRaw mirrors the middleware.RequirePermission(log:read)
// gate on the existing raw request route. Scoped tokens also need log:read even
// when their owner is root.
func securityAuditCanReadRaw(c *gin.Context) bool {
	return authz.Can(c.GetInt("id"), c.GetInt("role"), authz.LogRead)
}

func ListSecurityAuditLogs(c *gin.Context) {
	if _, err := securityAuditBoolQuery(c, "include_raw"); err != nil {
		securityAuditQueryError(c)
		return
	}
	filter, err := securityAuditQueryFromRequest(c)
	if err != nil {
		securityAuditQueryError(c)
		return
	}
	pageInfo := common.GetPageQuery(c)
	result, err := model.QuerySecurityAuditLogs(c.Request.Context(), filter, pageInfo.Page, pageInfo.PageSize, c.GetInt("role"))
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, result)
}

func GetSecurityAuditLogDetail(c *gin.Context) {
	includeRaw, err := securityAuditBoolQuery(c, "include_raw")
	if err != nil {
		securityAuditQueryError(c)
		return
	}
	// The raw snapshot is the same request body the existing log viewer serves
	// only to log:read holders. audit:read alone must not become a way to read
	// request bodies, so the capability is checked here where include_raw is
	// known. The metadata link stays available without it.
	if includeRaw && !securityAuditCanReadRaw(c) {
		common.ApiErrorStatus(c, http.StatusForbidden, model.ErrSecurityAuditRawForbidden,
			gin.H{"code": "AUDIT_RAW_FORBIDDEN"})
		return
	}
	if includeRaw && !middleware.RequireAccessTokenScope(c, authz.LogRead) {
		return
	}
	detail, err := model.GetSecurityAuditDetail(c.Request.Context(), c.Param("event_id"), includeRaw, c.GetInt("role"))
	if err != nil {
		if errors.Is(err, model.ErrSecurityAuditRowNotFound) {
			common.ApiErrorStatus(c, http.StatusNotFound, err, gin.H{"code": "AUDIT_ROW_NOT_FOUND"})
			return
		}
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, detail)
}

func GetSecurityAuditSettingsState(c *gin.Context) {
	common.ApiSuccess(c, model.GetSecurityAuditSettings(c.Request.Context()))
}

func GetSecurityAuditChainStateHandler(c *gin.Context) {
	common.ApiSuccess(c, model.GetSecurityAuditChainState(c.Request.Context()))
}

func GetSecurityAuditSummaryState(c *gin.Context) {
	summary, err := model.GetSecurityAuditSummary(c.Request.Context(), c.GetInt("role"))
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, summary)
}

func StartSecurityAuditSegment(c *gin.Context) {
	var request struct {
		Generation int64 `json:"generation"`
	}
	body, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, 1024))
	operation := service.VerificationOperation{Scope: service.VerificationScopeAuditSegmentStart, Context: body}
	if err != nil || common.Unmarshal(body, &request) != nil || request.Generation <= 0 {
		securityAuditQueryError(c)
		return
	}
	if _, err := service.BindVerificationOperation(operation); err != nil {
		securityAuditQueryError(c)
		return
	}
	proof := middleware.RequireSecurityProof(c, operation)
	if proof == nil {
		return
	}
	result, err := model.StartSecurityAuditSegment(c.Request.Context(), securityAuditActorFromContext(c), request.Generation, proof.AuthSessionIdentity)
	if errors.Is(err, model.ErrUserSessionInactive) {
		common.ApiErrorStatus(c, http.StatusForbidden, common.NewMessage("Unauthorized, insufficient privileges"))
		return
	}
	if errors.Is(err, model.ErrAuditSegmentUnavailable) {
		common.ApiErrorStatus(c, http.StatusConflict, common.NewMessage("Please try again later."), gin.H{"code": "AUDIT_SEGMENT_UNAVAILABLE"})
		return
	}
	if err != nil {
		common.ApiErrorStatus(c, http.StatusInternalServerError, common.NewMessage("Please try again later."))
		return
	}
	markAuditLogged(c)
	common.ApiSuccess(c, result)
}

func ClearSecurityAuditLogsHandler(c *gin.Context) {
	if !authz.Can(c.GetInt("id"), c.GetInt("role"), authz.AuditClear) {
		common.ApiErrorStatus(c, http.StatusForbidden, common.NewMessage("Unauthorized, insufficient privileges"), gin.H{"code": "AUTH_INSUFFICIENT_PRIVILEGE"})
		return
	}
	if middleware.RequireSecurityProof(c, service.VerificationOperation{Scope: service.VerificationScopeAuditClear}) == nil {
		return
	}
	actor := securityAuditActorFromContext(c)
	result, err := model.ClearSecurityAuditLogs(c.Request.Context(), model.SecurityAuditClearRequest{Actor: actor})
	if err != nil {
		if errors.Is(err, model.ErrSecurityAuditChainUnsupported) {
			common.ApiErrorStatus(c, http.StatusConflict, err, gin.H{"code": "AUDIT_CLEAR_UNSUPPORTED"})
			return
		}
		common.ApiErrorStatus(c, http.StatusInternalServerError, common.NewMessage("Please try again later."))
		return
	}
	markAuditLogged(c)
	common.ApiSuccess(c, result)
}

func UpdateSecurityAuditRetention(c *gin.Context) {
	var request struct {
		RetentionDays *int `json:"retention_days"`
	}
	if err := common.DecodeJson(c.Request.Body, &request); err != nil || request.RetentionDays == nil {
		common.ApiErrorStatus(c, http.StatusBadRequest, model.ErrSecurityAuditRetentionInvalid,
			gin.H{"code": "AUDIT_RETENTION_INVALID"})
		return
	}
	if !authz.Can(c.GetInt("id"), c.GetInt("role"), authz.AuditClear) {
		common.ApiErrorStatus(c, http.StatusForbidden, common.NewMessage("Unauthorized, insufficient privileges"), gin.H{"code": "AUTH_INSUFFICIENT_PRIVILEGE"})
		return
	}
	days := *request.RetentionDays
	if days < 0 || days > model.SecurityAuditRetentionMaxDays {
		common.ApiErrorStatus(c, http.StatusBadRequest, model.ErrSecurityAuditRetentionInvalid,
			gin.H{"code": "AUDIT_RETENTION_INVALID"})
		return
	}
	context, err := common.Marshal(service.AuditRetentionContext{RetentionDays: days})
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if middleware.RequireSecurityProof(c, service.VerificationOperation{
		Scope: service.VerificationScopeAuditRetention, Context: context,
	}) == nil {
		return
	}
	value := strconv.Itoa(days)
	params := map[string]any{"key": operation_setting.AuditRetentionDaysOptionKey}
	if changes := auditChangedSettings(map[string]string{operation_setting.AuditRetentionDaysOptionKey: value}); len(changes) > 0 {
		params["changed_settings"] = changes
	}
	draft := buildAuditDraft(snapshotAuditActor(c), "option.update", params)
	if err := model.UpdateAuditRetentionOptions(c.Request.Context(),
		[]model.Option{{Key: operation_setting.AuditRetentionDaysOptionKey, Value: value}}, draft); err != nil {
		common.ApiErrorStatus(c, http.StatusInternalServerError, common.NewMessage("Please try again later."))
		return
	}
	markAuditLogged(c)
	common.ApiSuccess(c, gin.H{"retention_days": days})
}

func ExportSecurityAuditLogs(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	var request struct {
		Format string `json:"format"`
	}
	if err := common.DecodeJson(c.Request.Body, &request); err != nil {
		common.ApiErrorStatus(c, http.StatusBadRequest, model.ErrSecurityAuditExportFormat,
			gin.H{"code": "AUDIT_EXPORT_FORMAT_INVALID"})
		return
	}
	format := strings.ToLower(strings.TrimSpace(request.Format))
	if format != "csv" && format != "json" {
		common.ApiErrorStatus(c, http.StatusBadRequest, model.ErrSecurityAuditExportFormat,
			gin.H{"code": "AUDIT_EXPORT_FORMAT_INVALID"})
		return
	}
	filter, err := securityAuditQueryFromRequest(c)
	if err != nil {
		securityAuditQueryError(c)
		return
	}
	// Exporting is a separate grant (audit.export, L1/L4) from reading. Root
	// holds every permission through the superuser baseline. Browser-only
	// delivery continues to enforce the proof bound to session and version.
	if !authz.Can(c.GetInt("id"), c.GetInt("role"), authz.AuditExport) {
		common.ApiErrorStatus(c, http.StatusForbidden, common.NewMessage("Unauthorized, insufficient privileges"), gin.H{"code": "AUTH_INSUFFICIENT_PRIVILEGE"})
		return
	}
	if middleware.RequireSecurityProof(c, service.VerificationOperation{Scope: service.VerificationScopeAuditExport}) == nil {
		return
	}
	// Stage the filtered export in a private, request-scoped file. No bytes or
	// success envelope reach the client until its primary-store audit obligation
	// commits, including when the remote audit sink is unavailable.
	file, err := os.CreateTemp("", "new-api-audit-export-*")
	if err != nil {
		common.ApiErrorStatus(c, http.StatusInternalServerError, common.NewMessage("Please try again later."))
		return
	}
	defer os.Remove(file.Name())
	defer file.Close()
	count, err := streamSecurityAuditExport(c.Request.Context(), file, filter, c.GetInt("role"), format)
	if err != nil {
		if auditErr := recordSecurityAuditExport(c, count, format, "preparation_failed"); auditErr != nil {
			common.SysError(common.LogText("security audit export failure could not be queued"))
		}
		common.ApiErrorStatus(c, http.StatusInternalServerError, common.NewMessage("Please try again later."))
		return
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		common.ApiErrorStatus(c, http.StatusInternalServerError, common.NewMessage("Please try again later."))
		return
	}
	if err := recordSecurityAuditExport(c, count, format, "prepared"); err != nil {
		common.ApiErrorStatus(c, http.StatusInternalServerError, common.NewMessage("Please try again later."))
		return
	}
	if c.Request.Context().Err() != nil {
		_ = recordSecurityAuditExport(c, count, format, "delivery_failed")
		return
	}
	if format == "csv" {
		c.Header("Content-Type", "text/csv; charset=utf-8")
		c.Header("Content-Disposition", `attachment; filename="security-audit.csv"`)
	} else {
		c.Header("Content-Type", "application/x-ndjson; charset=utf-8")
		c.Header("Content-Disposition", `attachment; filename="security-audit.ndjson"`)
	}
	if _, err := io.Copy(c.Writer, file); err != nil {
		// The prepared event proves authorization and the rows staged, not that
		// a client received them. Preserve a separate failure if delivery aborts.
		if auditErr := recordSecurityAuditExport(c, count, format, "delivery_failed"); auditErr != nil {
			common.SysError(common.LogText("security audit export delivery failure could not be queued"))
		}
	}
}

// streamSecurityAuditExport stages rows without committing an HTTP response.
// Both formats retain their existing wire contracts and bounded-memory reads.
func streamSecurityAuditExport(ctx context.Context, writer io.Writer, filter model.SecurityAuditQuery, viewerRole int, format string) (int, error) {
	if format == "csv" {
		if err := model.WriteSecurityAuditCSVHeader(func(data []byte) error {
			_, err := writer.Write(data)
			return err
		}); err != nil {
			return 0, err
		}
		return model.StreamSecurityAuditLogs(ctx, filter, viewerRole, func(row *model.SecurityAuditExportRow) error {
			return model.WriteSecurityAuditCSVRow(*row, func(data []byte) error {
				_, err := writer.Write(data)
				return err
			})
		})
	}
	count, err := model.StreamSecurityAuditLogs(ctx, filter, viewerRole, func(row *model.SecurityAuditExportRow) error {
		encoded, err := common.Marshal(row)
		if err != nil {
			return err
		}
		_, err = writer.Write(append(encoded, '\n'))
		return err
	})
	if err != nil {
		return count, err
	}
	tail, err := common.Marshal(gin.H{"success": true, "data": gin.H{"count": count}})
	if err != nil {
		return count, err
	}
	_, err = writer.Write(append(tail, '\n'))
	return count, err
}

// recordSecurityAuditExport commits the trusted actor and export outcome through
// the existing primary outbox. Unlike post-commit management saves, an export
// can still be withheld, so an enqueue/commit failure must not fall back to the
// remote sink and permit an unaudited download.
func recordSecurityAuditExport(c *gin.Context, count int, format, outcome string) error {
	success := outcome == "prepared"
	status := http.StatusInternalServerError
	content := "Audit export " + outcome + " after " + strconv.Itoa(count) + " rows (" + format + ")"
	if success {
		status = http.StatusOK
		content = "Prepared " + strconv.Itoa(count) + " audit rows for export (" + format + ")"
	}
	params := map[string]any{"count": count, "format": format, "outcome": outcome}
	draft := buildAuditDraft(snapshotAuditActor(c), model.SecurityAuditActionExport, params)
	draft.Category = model.AuditCategorySecurity
	draft.Content, draft.Status, draft.Success = content, status, success
	ctx, cancel := context.WithTimeout(context.WithoutCancel(c.Request.Context()), model.AuditDeliveryTimeout)
	defer cancel()
	if model.DB == nil {
		return gorm.ErrInvalidDB
	}
	if err := model.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		_, err := model.EnqueueAuditEventTx(tx, draft)
		return err
	}); err != nil {
		return err
	}
	markAuditLogged(c)
	return nil
}

func securityAuditActorFromContext(c *gin.Context) model.SecurityAuditActor {
	snapshot := snapshotAuditActor(c)
	return model.SecurityAuditActor{
		UserId:     snapshot.UserId,
		Username:   snapshot.Username,
		Role:       snapshot.Role,
		Ip:         snapshot.Ip,
		AuthMethod: snapshot.AuthMethod,
		RequestId:  snapshot.RequestId,
		UserAgent:  snapshot.UserAgent,
	}
}
