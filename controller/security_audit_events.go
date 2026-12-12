package controller

import (
	"net/http"
	"strconv"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"

	"github.com/gin-gonic/gin"
)

// The security audit views share one read surface over the existing
// audit_logs table and the existing request error monitor. Every projection
// excludes the reserved chain checkpoint row by identity, and the actor
// visibility of /api/audit is applied before any aggregate is computed.

func securityAuditQueryInt(c *gin.Context, name string) (int, bool, bool) {
	raw := c.Query(name)
	if raw == "" {
		return 0, false, true
	}
	parsed, err := strconv.Atoi(raw)
	if err != nil || parsed < 0 {
		return 0, true, false
	}
	return parsed, true, true
}

func securityAuditQueryTimestamp(c *gin.Context, name string) (int64, bool) {
	raw := c.Query(name)
	if raw == "" {
		return 0, true
	}
	parsed, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || parsed < 0 {
		return 0, false
	}
	return parsed, true
}

// GetSecurityAuditOverview returns B1: window counts, failed logins, top source
// addresses and the newest high-risk events.
func GetSecurityAuditOverview(c *gin.Context) {
	rangeName := c.DefaultQuery("range", model.SecurityAuditRange24h)
	if rangeName != model.SecurityAuditRange24h && rangeName != model.SecurityAuditRange7d {
		common.ApiErrorMsg(c, "Invalid security audit range")
		return
	}
	now := common.GetTimestamp()
	overview, err := model.GetSecurityAuditOverviewFor(c.Request.Context(), c.GetInt("role"), now, rangeName)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, overview)
}

// GetSecurityAuditAuthentication returns B2: the authentication event list plus
// per-address and per-account failure bursts.
func GetSecurityAuditAuthentication(c *gin.Context) {
	rangeName := c.DefaultQuery("range", model.SecurityAuditRange24h)
	if _, ok := model.SecurityAuditRangeSeconds(rangeName); !ok {
		common.ApiErrorMsg(c, "Invalid security audit range")
		return
	}
	page, _, ok := securityAuditQueryInt(c, "p")
	if !ok {
		common.ApiErrorMsg(c, "Invalid security audit pagination")
		return
	}
	pageSize, _, ok := securityAuditQueryInt(c, "page_size")
	if !ok {
		common.ApiErrorMsg(c, "Invalid security audit pagination")
		return
	}
	result, err := model.GetSecurityAuditAuthentication(c.Request.Context(), common.GetTimestamp(), model.SecurityAuditAuthenticationFilter{
		ViewerRole: c.GetInt("role"),
		Range:      rangeName, Outcome: c.Query("outcome"), IP: c.Query("ip"), Username: c.Query("username"),
		Page: page, PageSize: pageSize,
	})
	if err != nil {
		common.ApiErrorMsg(c, "Invalid security audit query")
		return
	}
	common.ApiSuccess(c, result)
}

// GetSecurityAuditSensitiveChanges returns B3: role, credential and OAuth
// changes, with secret settings reported as changed but never disclosed.
func GetSecurityAuditSensitiveChanges(c *gin.Context) {
	kind := c.Query("kind")
	if !model.ValidSecurityAuditSensitiveKind(kind) {
		common.ApiErrorMsg(c, "Invalid sensitive change kind")
		return
	}
	page, _, ok := securityAuditQueryInt(c, "p")
	if !ok {
		common.ApiErrorMsg(c, "Invalid security audit pagination")
		return
	}
	pageSize, _, ok := securityAuditQueryInt(c, "page_size")
	if !ok {
		common.ApiErrorMsg(c, "Invalid security audit pagination")
		return
	}
	start, ok := securityAuditQueryTimestamp(c, "start_timestamp")
	if !ok {
		common.ApiErrorMsg(c, "Invalid security audit time range")
		return
	}
	end, ok := securityAuditQueryTimestamp(c, "end_timestamp")
	if !ok {
		common.ApiErrorMsg(c, "Invalid security audit time range")
		return
	}
	result, err := model.GetSecurityAuditSensitiveChanges(c.Request.Context(), model.SecurityAuditSensitiveFilter{
		ViewerRole: c.GetInt("role"),
		Kind:       kind, ActorUsername: c.Query("actor_username"), StartTimestamp: start, EndTimestamp: end,
		Page: page, PageSize: pageSize,
	})
	if err != nil {
		common.ApiErrorMsg(c, "Invalid security audit query")
		return
	}
	common.ApiSuccess(c, result)
}

// GetSecurityAuditAnomalies returns B4: access anomalies derived from the stored
// audit rows and the existing request error monitor. The window is fixed; other
// values are accepted without changing it so a client cannot widen the query.
func GetSecurityAuditAnomalies(c *gin.Context) {
	result, err := model.GetSecurityAuditAnomalies(c.Request.Context(), model.SecurityAuditAnomalyOptions{
		ViewerRole: c.GetInt("role"),
		Now:        common.GetTimestamp(),
	})
	if err != nil {
		common.ApiError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "message": "", "data": result})
}
