package middleware

import (
	"bytes"
	"net/http"
	"strconv"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"

	"github.com/gin-gonic/gin"
)

// auditResponseWriter 包装 gin.ResponseWriter，捕获响应状态码并将响应体复制一份到
// 有限大小的缓冲区，用于判断业务是否成功（解析响应 JSON 的 success 字段）。
// 缓冲区有上限，避免大响应（如密钥导出）占用过多内存；超出上限则不再缓存，
// 此时仅依据 HTTP 状态码判断成败。
type auditResponseWriter struct {
	gin.ResponseWriter
	body    *bytes.Buffer
	maxSize int
	// Set only by beginAdminAudit, before the handler can change request identity.
	adminEntry model.AuditLog
}

func (w *auditResponseWriter) Write(b []byte) (int, error) {
	if w.body.Len() < w.maxSize {
		remain := w.maxSize - w.body.Len()
		if remain >= len(b) {
			w.body.Write(b)
		} else {
			w.body.Write(b[:remain])
		}
	}
	return w.ResponseWriter.Write(b)
}

func (w *auditResponseWriter) WriteString(s string) (int, error) {
	return w.Write([]byte(s))
}

// auditRouteActions 将「METHOD + 路由模板」映射为语言无关的操作标识 action。
// 这些是未被 handler 手动埋点的写操作，由中间件兜底记录；前端依据 action 用 i18n 本地化展示。
// 未命中的写操作回退为 action="generic"，前端展示 "METHOD route"。
var auditRouteActions = map[string]string{
	// 用户管理
	"POST /api/user/topup/complete":                    "user.topup_complete",
	"DELETE /api/user/:id/reset_passkey":               "user.reset_passkey",
	"DELETE /api/user/:id/oauth/bindings/:provider_id": "user.oauth_unbind",

	// 系统设置（root）
	"POST /api/option/payment_compliance":       "option.payment_compliance",
	"POST /api/option/rest_model_ratio":         "option.reset_ratio",
	"DELETE /api/option/channel_affinity_cache": "option.clear_affinity_cache",

	// 自定义 OAuth（root）
	"POST /api/custom-oauth-provider/":      "custom_oauth.create",
	"PUT /api/custom-oauth-provider/:id":    "custom_oauth.update",
	"DELETE /api/custom-oauth-provider/:id": "custom_oauth.delete",

	// CPU/缓存（root）
	"DELETE /api/performance/disk_cache": "performance.clear_disk_cache",
	"POST /api/performance/gc":           "performance.gc",
	"DELETE /api/performance/logs":       "performance.clear_logs",
	// 诊断采样：启动、取消、删除都留痕；下载是只读，不在此列。
	"POST /api/performance/profile":        "performance.profile_start",
	"POST /api/performance/profile/cancel": "performance.profile_cancel",
	"DELETE /api/performance/profile/:id":  "performance.profile_delete",

	// Ops backup handlers record their own event with the archive id or counts;
	// the middleware fallback only maps the route when a handler returned early
	// without reaching its own audit call (for example a proof error).
	"POST /api/ops-backup/":             "ops.backup.create",
	"POST /api/ops-backup/:id/download": "ops.backup.download",
	"POST /api/ops-backup/:id/restore":  "ops.backup.restore",
	"DELETE /api/ops-backup/:id":        "ops.backup.delete",
	"POST /api/ops-backup/cleanup":      "ops.backup.cleanup",
	"PUT /api/ops-backup/retention":     "ops.backup.retention",

	// 兑换码
	"PUT /api/redemption/":           "redemption.update",
	"POST /api/redemption/batch":     "redemption.delete_batch",
	"DELETE /api/redemption/:id":     "redemption.delete",
	"DELETE /api/redemption/invalid": "redemption.delete_invalid",

	// 预填组
	"POST /api/prefill_group/":      "prefill_group.create",
	"PUT /api/prefill_group/":       "prefill_group.update",
	"DELETE /api/prefill_group/:id": "prefill_group.delete",

	// 供应商
	"POST /api/vendors/":      "vendor.create",
	"PUT /api/vendors/":       "vendor.update",
	"DELETE /api/vendors/:id": "vendor.delete",

	// 模型元数据
	"POST /api/models/":              "model.create",
	"PUT /api/models/":               "model.update",
	"DELETE /api/models/:id":         "model.delete",
	"POST /api/models/sync_upstream": "model.sync_upstream",

	// 部署
	"POST /api/deployments/":      "deployment.create",
	"PUT /api/deployments/:id":    "deployment.update",
	"DELETE /api/deployments/:id": "deployment.delete",

	// 订阅（管理员）
	"POST /api/subscription/admin/plans":    "subscription.plan_create",
	"PUT /api/subscription/admin/plans/:id": "subscription.plan_update",
	"POST /api/subscription/admin/bind":     "subscription.bind",

	// 日志
	"POST /api/system-task/log-cleanup": "log.cleanup_start",
	// Root upstream account management. Parameters are restricted to counts and
	// target IDs by the handlers; credentials are never copied into audit data.
	"POST /api/account/":                         "account.create",
	"PUT /api/account/:id":                       "account.update",
	"DELETE /api/account/:id":                    "account.delete",
	"POST /api/account/import":                   "account.import",
	"POST /api/account/batch/delete":             "account.delete_batch",
	"POST /api/account/batch/clear-error":        "account.clear_error",
	"POST /api/account/batch/update-credentials": "account.update_credentials",
	"POST /api/account/batch/refresh-usage":      "account.refresh_usage_batch",
	"POST /api/account/:id/usage":                "account.refresh_usage",
	"POST /api/account/:id/test":                 "account.test",
	"GET /api/account/export":                    "account.export",
	"POST /api/account/import/credentials":       "account.import_credentials",
	"GET /api/account/export/credentials":        "account.export_credentials",
	"POST /api/cpa/credentials/import":           "cpa.credentials.import",
}

// beginAdminAudit 在管理/root 写操作进入 handler 前包装 ResponseWriter，
// 以便事后解析响应判断业务是否成功。仅对写方法（POST/PUT/PATCH/DELETE）生效；
// 只读请求返回 nil，调用方据此跳过事后兜底记录。
//
// 该函数由 authHelper 在鉴权通过、c.Next() 之前调用：因为任何管理/root 接口都
// 必然经过 AdminAuth/RootAuth，将审计兜底内聚到鉴权链路即可保证「新增接口自动留痕」，
// 无需在路由上再单独挂一层审计中间件（避免漏挂）。
func beginAdminAudit(c *gin.Context) *auditResponseWriter {
	method := c.Request.Method
	if method != "POST" && method != "PUT" && method != "PATCH" && method != "DELETE" {
		return nil
	}
	// A nested privileged group (AdminAuth then RootAuth) would otherwise start a
	// second writer and record the same mutation twice. The outermost middleware
	// owns the single row for the request.
	if _, started := c.Get(auditAdminWriterKey); started {
		return nil
	}
	writer := &auditResponseWriter{
		ResponseWriter: c.Writer,
		body:           bytes.NewBuffer(nil),
		maxSize:        64 * 1024,
		adminEntry: model.AuditLog{
			EventId: common.NewRequestId(), CreatedAt: common.GetTimestamp(),
			UserId: c.GetInt("id"), Username: c.GetString("username"), ActorRole: c.GetInt("role"),
			AuthMethod: auditAuthMethod(c), TokenRef: c.GetString("access_token_ref"),
			// Snapshot the display email and the masked credential while the
			// authenticated context is still available; the handler may change
			// identity or the writer may be replaced downstream.
			ActorEmail:       common.GetContextKeyString(c, constant.ContextKeyUserEmail),
			CredentialMasked: common.MaskCredential(c.GetHeader("Authorization")),
		},
	}
	c.Set(auditAdminStartKey, time.Now())
	c.Set(auditAdminWriterKey, writer)
	c.Writer = writer
	return writer
}

// finishAdminAudit 在 c.Next() 之后对管理/高危写操作做兜底审计记录。
// 若 handler 内已手动埋点（设置 ContextKeyAuditLogged），则跳过，避免重复。
func finishAdminAudit(c *gin.Context, writer *auditResponseWriter) {
	if writer == nil {
		return
	}
	method := c.Request.Method

	// handler 已手动记录更精细的审计日志，跳过兜底。
	if common.GetContextKeyBool(c, constant.ContextKeyAuditLogged) {
		return
	}

	operatorId := writer.adminEntry.UserId
	operatorName := writer.adminEntry.Username
	operatorRole := writer.adminEntry.ActorRole
	ip := c.ClientIP()
	status := writer.Status()
	success := auditResponseSuccess(status, writer.body.Bytes())

	route := c.FullPath()
	action := auditRouteActions[method+" "+route]
	if action == "" {
		action = "generic"
	}

	routeParams := map[string]string{}
	for _, p := range c.Params {
		routeParams[p.Key] = p.Value
	}

	// op.params 为语言无关参数，供前端 i18n 渲染；generic 时携带 method/route。
	opParams := map[string]any{}
	if action == "generic" {
		opParams["method"] = method
		opParams["route"] = route
	}

	// content 为英文兜底文本（供导出等非本地化消费者使用）。
	content := method + " " + route

	adminInfo := &model.AuditAdminInfo{
		AdminID:       operatorId,
		AdminUsername: operatorName,
		AdminRole:     operatorRole,
		AuthMethod:    writer.adminEntry.AuthMethod,
	}
	auditInfo := &model.AuditRequestInfo{
		Method:  method,
		Route:   route,
		Path:    route,
		Status:  status,
		Success: success,
		Params:  routeParams,
	}

	if err := model.RecordAuditLogDurable(c, model.AuditLog{
		EventId: writer.adminEntry.EventId, CreatedAt: writer.adminEntry.CreatedAt,
		AuthMethod: writer.adminEntry.AuthMethod, TokenRef: writer.adminEntry.TokenRef,
		UserId: operatorId, Username: operatorName, ActorRole: operatorRole,
		ActorEmail: writer.adminEntry.ActorEmail, CredentialMasked: writer.adminEntry.CredentialMasked,
		LatencyMs: auditLatencyMillis(c),
		Category:  model.AuditCategoryOperation, Action: action, Content: content,
		Ip: ip, Status: status, Success: success,
		Other: model.AuditOther{
			Op:        &model.AuditOperation{Action: action, Params: opParams},
			AdminInfo: adminInfo,
			AuditInfo: auditInfo,
		},
	}); err != nil {
		common.SysError(common.LogText("failed to persist audit event for action %s", action))
	}
}

func auditAuthMethod(c *gin.Context) string {
	if c.GetBool("use_access_token") {
		return "access_token"
	}
	return "session"
}

// auditAdminStartKey stores the request start time so the audited latency is the
// handler time, not the queue time.
const auditAdminStartKey = "audit_admin_start"

// auditAdminWriterKey marks that this request already began its fallback audit,
// so a nested privileged group cannot start a second one.
const auditAdminWriterKey = "audit_admin_writer"

// auditLatencyMillis reports how long the request spent before the audit row was
// written. A missing start marker yields zero instead of a misleading value.
func auditLatencyMillis(c *gin.Context) int64 {
	stored, exists := c.Get(auditAdminStartKey)
	if !exists {
		return 0
	}
	started, ok := stored.(time.Time)
	if !ok {
		return 0
	}
	elapsed := time.Since(started).Milliseconds()
	if elapsed < 0 {
		return 0
	}
	return elapsed
}

// auditResponseSuccess 依据 HTTP 状态码与响应体推断操作是否成功。
// 优先解析响应 JSON 中的 success 字段；无法解析时退回到状态码判断。
func auditResponseSuccess(status int, body []byte) bool {
	if status >= 400 {
		return false
	}
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) > 0 && trimmed[0] == '{' {
		var resp struct {
			Success *bool `json:"success"`
		}
		if err := common.Unmarshal(trimmed, &resp); err == nil && resp.Success != nil {
			return *resp.Success
		}
	}
	return status < 400
}

const accessTokenAuditContextKey = "access_token_request_audit"

// TokenOperationAudit runs after UserAuth and before endpoint rate limits.
// Handlers add only allowlisted metadata; neither bodies nor raw errors are persisted.
func TokenOperationAudit() gin.HandlerFunc {
	return func(c *gin.Context) {
		var action, content string
		switch c.Request.Method + " " + c.FullPath() {
		case "POST /api/token/":
			action, content = "token.create", "API token creation"
		case "PUT /api/token/":
			action, content = "token.update", "API token configuration update"
			if c.Query("status_only") != "" {
				action, content = "token.status_update", "API token status update"
			}
		case "DELETE /api/token/:id":
			action, content = "token.delete", "API token deletion"
		case "POST /api/token/batch":
			action, content = "token.delete_batch", "API token batch deletion"
		case "POST /api/token/:id/key":
			action, content = "token.key_view", "API token key access"
		case "POST /api/token/:id/key/rotate":
			action, content = "token.key_rotate", "API token key rotation"
		case "POST /api/token/batch/keys":
			action, content = "token.key_view_batch", "API token batch key access"
		default:
			c.Next()
			return
		}

		params := model.AuditFields{}
		if id, err := strconv.Atoi(c.Param("id")); err == nil && id > 0 {
			params["id"] = id
		}
		common.SetContextKey(c, constant.ContextKeyTokenAuditParams, params)
		entry := model.AuditLog{
			EventId: common.NewRequestId(), CreatedAt: common.GetTimestamp(),
			AuthMethod: auditAuthMethod(c),
			UserId:     c.GetInt("id"), Username: c.GetString("username"), ActorRole: c.GetInt("role"),
			Category: model.AuditCategorySecurity, Action: action, Content: content,
			Other: model.AuditOther{Op: &model.AuditOperation{Action: action, Params: params}},
		}
		writer := &auditResponseWriter{ResponseWriter: c.Writer, body: bytes.NewBuffer(nil), maxSize: 64 * 1024}
		c.Writer = writer
		c.Next()
		entry.Status = writer.Status()
		entry.Success = auditResponseSuccess(entry.Status, writer.body.Bytes())
		if writer.body.Len() == writer.maxSize {
			// JSON may be truncated before its success field. A completed handler
			// supplies the result without retaining an unbounded response body.
			entry.Success = entry.Status < 400 && common.GetContextKeyBool(c, constant.ContextKeyTokenAuditSucceeded)
		}
		// Carry the request metadata explicitly: the outbox now stores the prepared
		// event verbatim, so an omitted AuditInfo would be delivered as an empty
		// request record instead of the route, method, and final outcome.
		entry.Other.AuditInfo = &model.AuditRequestInfo{
			Method:  c.Request.Method,
			Route:   c.FullPath(),
			Path:    c.FullPath(),
			Status:  entry.Status,
			Success: entry.Success,
		}
		if err := model.RecordAuditLogDurable(c, entry); err != nil {
			common.SysError(common.LogText("failed to persist audit event for action %s", action))
		}
	}
}

type accessTokenRequestAudit struct {
	entry  model.AuditLog
	writer *auditResponseWriter
}

// AccessTokenAudit also captures public reads and rejections before route-level
// authentication (for example, rate limiting). It does not grant authentication.
func AccessTokenAudit() gin.HandlerFunc {
	return func(c *gin.Context) {
		// This endpoint authenticates only an API key in its JSON body. Do not
		// interpret a supplied bearer as a dashboard PAT before its own limits.
		if c.Request.Method == http.MethodPost && c.FullPath() == "/api/key-usage/lookup" {
			c.Next()
			return
		}
		raw, present := authorizationToken(c.GetHeader("Authorization"))
		if present {
			_, internal, _ := service.ParseDashboardAccessToken(raw)
			if !internal {
				if lookup := lookupAccessToken(c, raw); lookup.user != nil {
					beginAccessTokenAudit(c, lookup.user, lookup.ref)
					defer finishAccessTokenAudit(c)
				}
			}
		}
		c.Next()
	}
}

func beginAccessTokenAudit(c *gin.Context, user *model.UserBase, tokenRef string) {
	if _, exists := c.Get(accessTokenAuditContextKey); exists {
		return
	}
	writer := &auditResponseWriter{ResponseWriter: c.Writer, body: bytes.NewBuffer(nil), maxSize: 64 * 1024}
	c.Writer = writer
	c.Set(accessTokenAuditContextKey, &accessTokenRequestAudit{
		entry:  model.AuditLog{UserId: user.Id, Username: user.Username, ActorRole: user.Role, Category: model.AuditCategoryAccessToken, AuthMethod: "access_token", TokenRef: tokenRef, CreatedAt: common.GetTimestamp(), EventId: common.NewRequestId()},
		writer: writer,
	})
}

// setAccessTokenAuditParam adds non-secret context, such as why a token was
// rejected, to the current request's access audit entry.
func setAccessTokenAuditParam(c *gin.Context, key string, value any) {
	stored, _ := c.Get(accessTokenAuditContextKey)
	audit, ok := stored.(*accessTokenRequestAudit)
	if !ok {
		return
	}
	if audit.entry.Other.Op == nil {
		audit.entry.Other.Op = &model.AuditOperation{Params: model.AuditFields{}}
	}
	audit.entry.Other.Op.Params[key] = value
}

func finishAccessTokenAudit(c *gin.Context) {
	value, exists := c.Get(accessTokenAuditContextKey)
	if !exists {
		return
	}
	audit, ok := value.(*accessTokenRequestAudit)
	if !ok {
		return
	}
	audit.entry.Status = audit.writer.Status()
	audit.entry.Success = auditResponseSuccess(audit.entry.Status, audit.writer.body.Bytes())
	// Preserve the request record for the deferred write. Without this the outbox
	// row would deliver an empty audit_info, losing the route and outcome that the
	// synchronous path used to include.
	audit.entry.Other.AuditInfo = &model.AuditRequestInfo{
		Method:  c.Request.Method,
		Route:   c.FullPath(),
		Path:    c.FullPath(),
		Status:  audit.entry.Status,
		Success: audit.entry.Success,
	}
	switch c.Request.Method {
	case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		if err := model.RecordAuditLogDurable(c, audit.entry); err != nil {
			common.SysError(common.LogText("failed to persist access token request audit for action %s", audit.entry.Action))
		}
	default:
		model.RecordAuditLog(c, audit.entry)
	}
}
