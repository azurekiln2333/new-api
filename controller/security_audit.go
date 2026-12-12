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
	"github.com/QuantumNous/new-api/service/authz"
	"github.com/QuantumNous/new-api/setting/operation_setting"

	"github.com/gin-gonic/gin"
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

func ClearSecurityAuditLogsHandler(c *gin.Context) {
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
		common.ApiError(c, err)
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
	if err := model.UpdateOrdinaryOptionsBatch(c.Request.Context(),
		[]model.Option{{Key: operation_setting.AuditRetentionDaysOptionKey, Value: value}}, draft); err != nil {
		common.ApiError(c, err)
		return
	}
	markAuditLogged(c)
	common.ApiSuccess(c, gin.H{"retention_days": days})
}

func ExportSecurityAuditLogs(c *gin.Context) {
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
	if middleware.RequireSecurityProof(c, service.VerificationOperation{Scope: service.VerificationScopeAuditExport}) == nil {
		return
	}
	c.Header("Cache-Control", "no-store")
	if format == "csv" {
		c.Header("Content-Type", "text/csv; charset=utf-8")
		c.Header("Content-Disposition", `attachment; filename="security-audit.csv"`)
	} else {
		c.Header("Content-Type", "application/x-ndjson; charset=utf-8")
		c.Header("Content-Disposition", `attachment; filename="security-audit.ndjson"`)
	}
	count, err := streamSecurityAuditExport(c, filter, format)
	if err != nil {
		// The stream may already be committed; the export audit below still
		// records the attempt and the real failure, so a partial delivery is
		// traceable instead of being logged as a success.
		common.SysError(common.LogText("security audit export failed: %v", err))
	}
	recordSecurityAuditExport(c, count, format, err)
}

// streamSecurityAuditExport writes rows as they are read. CSV writes header and
// data lines; JSON uses newline-delimited objects with a final envelope that
// carries the count the console shows after a download.
func streamSecurityAuditExport(c *gin.Context, filter model.SecurityAuditQuery, format string) (int, error) {
	writer := c.Writer
	flush := func() {
		c.Writer.Flush()
	}
	if format == "csv" {
		count := 0
		if err := model.WriteSecurityAuditCSVHeader(func(data []byte) error {
			_, err := writer.Write(data)
			return err
		}); err != nil {
			return 0, err
		}
		count, err := model.StreamSecurityAuditLogs(c.Request.Context(), filter, c.GetInt("role"), func(row *model.SecurityAuditExportRow) error {
			return model.WriteSecurityAuditCSVRow(*row, func(data []byte) error {
				_, err := writer.Write(data)
				return err
			})
		})
		if err != nil {
			return count, err
		}
		flush()
		return count, nil
	}
	count, err := model.StreamSecurityAuditLogs(c.Request.Context(), filter, c.GetInt("role"), func(row *model.SecurityAuditExportRow) error {
		encoded, err := common.Marshal(row)
		if err != nil {
			return err
		}
		if _, err := writer.Write(append(encoded, '\n')); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return count, err
	}
	tail, err := common.Marshal(gin.H{"success": true, "data": gin.H{"count": count}})
	if err != nil {
		return count, err
	}
	if _, err := writer.Write(append(tail, '\n')); err != nil {
		return count, err
	}
	flush()
	return count, nil
}

// recordSecurityAuditExport audits the export attempt. A failed or truncated
// stream is recorded with the real status and success=false, so the audit proves
// what was actually delivered instead of always reporting success.
func recordSecurityAuditExport(c *gin.Context, count int, format string, streamErr error) {
	status, success := http.StatusOK, true
	content := "Exported " + strconv.Itoa(count) + " audit rows (" + format + ")"
	if streamErr != nil {
		status, success = http.StatusInternalServerError, false
		content = "Audit export failed after " + strconv.Itoa(count) + " rows (" + format + ")"
	}
	params := model.AuditFields{"count": count, "format": format, "success": success}
	if streamErr != nil {
		params["error"] = "export stream failure"
	}
	model.RecordAuditLog(c, model.AuditLog{
		Category: model.AuditCategorySecurity,
		Action:   model.SecurityAuditActionExport,
		Status:   status,
		Success:  success,
		Content:  content,
		Other: model.AuditOther{Op: &model.AuditOperation{
			Action: model.SecurityAuditActionExport,
			Params: params,
		}},
	})
	markAuditLogged(c)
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
