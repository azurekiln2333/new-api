package controller

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"

	"github.com/gin-gonic/gin"
)

// GetSecurityAuditInterceptions returns C5: one list over the administrator
// request-plugin steps already stored on usage logs, classified as hard blocks,
// observations, review rejections, pre-hash blocks, background flags,
// auto-bans and review errors.
//
// It reads the same source the usage-log detail renders and adds no store, so the
// detail view stays the single place a full request is inspected. Entries carry
// the request id that links there.
func GetSecurityAuditInterceptions(c *gin.Context) {
	review := c.Query("review")
	if values, provided := c.GetQueryArray("review"); provided && (len(values) != 1 || !model.ValidLogReviewFilter(review)) {
		common.ApiErrorMsg(c, "Invalid security audit query")
		return
	}
	kind := c.Query("kind")
	if kind != "" && !model.ValidInterceptionKind(kind) {
		common.ApiErrorMsg(c, "Invalid interception kind")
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
	result, err := model.QueryInterceptionLog(c.Request.Context(), model.InterceptionQuery{
		Review:     review,
		ViewerRole: c.GetInt("role"),
		Now:        common.GetTimestamp(),
		Kind:       kind,
		Category:   c.Query("category"),
		Source:     c.Query("source"),
		Username:   c.Query("username"),
		ModelName:  c.Query("model_name"),
		RequestID:  c.Query("request_id"),
		StartAt:    start,
		EndAt:      end,
		Page:       page,
		PageSize:   pageSize,
	})
	if err != nil {
		common.ApiErrorMsg(c, "Invalid security audit query")
		return
	}
	common.ApiSuccess(c, result)
}
