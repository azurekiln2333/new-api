package controller

import (
	"slices"
	"strconv"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"

	"github.com/gin-gonic/gin"
)

// GetSecurityAuditInterceptions pages the primary-store decision index.
func GetSecurityAuditInterceptions(c *gin.Context) {
	for _, values := range c.Request.URL.Query() {
		if len(values) != 1 {
			common.ApiErrorMsg(c, "Invalid security audit query")
			return
		}
	}
	judgment, review := c.Query("judgment"), c.Query("review")
	if !slices.Contains([]string{"", "confirmed", "review_failed", "invalid_verdict", "review_passed", "unreviewed"}, judgment) || !slices.Contains([]string{"", "reviewed", "flagged"}, review) {
		common.ApiErrorMsg(c, "Invalid security audit query")
		return
	}
	var released *bool
	if value, present := c.GetQuery("released"); present {
		if value != "true" && value != "false" {
			common.ApiErrorMsg(c, "Invalid security audit query")
			return
		}
		released = common.GetPointer(value == "true")
	}
	channel, _, validChannel := securityAuditQueryInt(c, "channel")
	user, _, validUser := securityAuditQueryInt(c, "user_id")
	logType, _, validType := securityAuditQueryInt(c, "type")
	if !validChannel || !validUser || !validType {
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
		Judgment: judgment, Released: released, Review: review,
		ChannelID: channel, UserID: user, LogType: logType,
		Group: c.Query("group"), TokenName: c.Query("token_name"), IP: c.Query("ip"),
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

func GetSecurityAuditInterception(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id < 1 {
		common.ApiErrorMsg(c, "Invalid security audit query")
		return
	}
	entry, err := model.GetInterception(c.Request.Context(), id, c.GetInt("role"))
	if err != nil {
		common.ApiErrorMsg(c, "Invalid security audit query")
		return
	}
	common.ApiSuccess(c, entry)
}
