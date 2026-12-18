package controller

import (
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

const opsMonitorMaxBodyBytes = 16 << 10

func writeOpsMonitorError(c *gin.Context, err error) {
	status, message := service.OpsMonitorErrorText(err)
	common.ApiErrorStatus(c, status, common.NewMessage(message))
}

func opsInt64Query(c *gin.Context, key string, fallback int64) int64 {
	raw := strings.TrimSpace(c.Query(key))
	if raw == "" {
		return fallback
	}
	value, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return fallback
	}
	return value
}

// GetOpsDashboard returns the read-only windowed monitoring snapshot. Window
// is clamped to 60..86400 seconds inside the service; nothing here writes.
func GetOpsDashboard(c *gin.Context) {
	window := opsInt64Query(c, "window_seconds", 3600)
	data := service.BuildOpsDashboard(c.Request.Context(), window)
	common.ApiSuccess(c, data)
}

// GetOpsSystemLogs returns one page of the bounded, redacted system log ring,
// newest first, with a cursor for the next page.
func GetOpsSystemLogs(c *gin.Context) {
	level := c.Query("level")
	beforeID := opsInt64Query(c, "before_id", 0)
	pageSize := int(opsInt64Query(c, "page_size", 100))
	page := service.QueryOpsSystemLogPage(level, beforeID, pageSize)
	common.ApiSuccess(c, page)
}

// ClearOpsSystemLogs empties the process ring. Only the local node's ring is
// cleared; the response reports the node name so an operator can target each
// node.
func ClearOpsSystemLogs(c *gin.Context) {
	common.ClearSystemLog()
	recordManageAudit(c, "ops.system_logs.clear", map[string]any{"node": common.NodeName})
	markAuditLogged(c)
	common.ApiSuccess(c, gin.H{"cleared": true, "node": common.NodeName})
}

// GetOpsSystemLogSettings returns the operator-facing retention/capacity and
// digest settings from the option snapshot.
func GetOpsSystemLogSettings(c *gin.Context) {
	setting := operation_setting.GetOpsSetting()
	retained, capacity, dropped := common.SystemLogStats()
	common.ApiSuccess(c, gin.H{
		"event_retention_days":      setting.EventRetentionDays,
		"system_log_retention_days": setting.SystemLogRetentionDays,
		"system_log_capacity":       setting.SystemLogCapacity,
		"report_enabled":            setting.ReportEnabled,
		"report_frequency":          setting.ReportFrequency,
		"report_recipient":          setting.ReportRecipient,
		"ring_retained":             retained,
		"ring_capacity":             capacity,
		"ring_dropped":              dropped,
	})
}

func parseOpsAlertRuleInput(input *model.OpsAlertRule, c *gin.Context) error {
	var body struct {
		Name            string  `json:"name"`
		Kind            string  `json:"kind"`
		Threshold       float64 `json:"threshold"`
		WindowSeconds   int     `json:"window_seconds"`
		CooldownSeconds int     `json:"cooldown_seconds"`
		ChannelID       int64   `json:"channel_id"`
		NotifyChannel   string  `json:"notify_channel"`
		NotifyTarget    string  `json:"notify_target"`
		NotifySecret    string  `json:"notify_secret"`
		Enabled         *bool   `json:"enabled"`
	}
	if err := common.DecodeJson(io.LimitReader(c.Request.Body, opsMonitorMaxBodyBytes), &body); err != nil {
		return model.ErrOpsInput
	}
	input.Name, input.Kind, input.Threshold = body.Name, body.Kind, body.Threshold
	input.WindowSeconds, input.CooldownSeconds, input.ChannelID = body.WindowSeconds, body.CooldownSeconds, body.ChannelID
	input.NotifyChannel, input.NotifyTarget, input.NotifySecret = body.NotifyChannel, body.NotifyTarget, body.NotifySecret
	enabled := true
	if body.Enabled != nil {
		enabled = *body.Enabled
	}
	input.Enabled = enabled
	input.UpdatedBy = c.GetInt("id")
	return nil
}

// ListOpsAlertRules returns rules stripped of secrets and targets.
func ListOpsAlertRules(c *gin.Context) {
	rules, err := model.ListOpsAlertRules(c.Request.Context())
	if err != nil {
		writeOpsMonitorError(c, err)
		return
	}
	views := make([]model.OpsAlertRuleView, 0, len(rules))
	for _, rule := range rules {
		views = append(views, model.AdminOpsAlertRuleView(rule))
	}
	common.ApiSuccess(c, gin.H{"items": views})
}

func GetOpsAlertRule(c *gin.Context) {
	id := opsInt64Query(c, "id", 0)
	if id == 0 {
		parsed, err := strconv.ParseInt(c.Param("id"), 10, 64)
		if err != nil || parsed <= 0 {
			writeOpsMonitorError(c, model.ErrOpsInput)
			return
		}
		id = parsed
	}
	rule, err := model.GetOpsAlertRule(c.Request.Context(), id)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			common.ApiErrorStatus(c, http.StatusNotFound, common.NewMessage("Alert rule not found"))
			return
		}
		writeOpsMonitorError(c, err)
		return
	}
	common.ApiSuccess(c, model.AdminOpsAlertRuleView(rule))
}

// CreateOpsAlertRule creates one alert threshold rule. The secret, when
// supplied, is write-only and is never echoed back.
func CreateOpsAlertRule(c *gin.Context) {
	var input model.OpsAlertRule
	if err := parseOpsAlertRuleInput(&input, c); err != nil {
		writeOpsMonitorError(c, err)
		return
	}
	input.CreatedBy = c.GetInt("id")
	if err := model.CreateOpsAlertRule(c.Request.Context(), &input); err != nil {
		writeOpsMonitorError(c, err)
		return
	}
	recordManageAudit(c, "ops.alert_rule.create", map[string]any{"id": input.ID, "kind": input.Kind})
	markAuditLogged(c)
	common.ApiSuccess(c, model.AdminOpsAlertRuleView(input))
}

// UpdateOpsAlertRule replaces an existing rule. The revision guard rejects a
// concurrent edit. A secret field is replaced only when the request provides
// one; an empty secret keeps the stored value, `clear_secret` removes it.
func UpdateOpsAlertRule(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		writeOpsMonitorError(c, model.ErrOpsInput)
		return
	}
	previous, err := model.GetOpsAlertRule(c.Request.Context(), id)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			common.ApiErrorStatus(c, http.StatusNotFound, common.NewMessage("Alert rule not found"))
			return
		}
		writeOpsMonitorError(c, err)
		return
	}
	var body struct {
		Revision    int64 `json:"revision"`
		ClearSecret bool  `json:"clear_secret"`
	}
	rawBody, readErr := io.ReadAll(io.LimitReader(c.Request.Body, opsMonitorMaxBodyBytes))
	if readErr != nil {
		writeOpsMonitorError(c, model.ErrOpsInput)
		return
	}
	if err := common.Unmarshal(rawBody, &body); err != nil {
		writeOpsMonitorError(c, model.ErrOpsInput)
		return
	}
	if body.Revision < 0 {
		writeOpsMonitorError(c, model.ErrOpsInput)
		return
	}
	var next model.OpsAlertRule
	c.Request.Body = io.NopCloser(strings.NewReader(string(rawBody)))
	if err := parseOpsAlertRuleInput(&next, c); err != nil {
		writeOpsMonitorError(c, err)
		return
	}
	if next.NotifyTarget == "" {
		// The edit form shows the stored target as a placeholder and sends an
		// empty field when the operator leaves it unchanged.
		next.NotifyTarget = previous.NotifyTarget
	}
	if next.NotifySecret == "" && !body.ClearSecret {
		next.NotifySecret = previous.NotifySecret
	}
	if body.Revision > 0 && body.Revision != previous.Revision {
		common.ApiErrorStatus(c, http.StatusConflict, common.NewMessage("The alert rule was changed by another request"))
		return
	}
	if err := model.UpdateOpsAlertRule(c.Request.Context(), &previous, &next); err != nil {
		writeOpsMonitorError(c, err)
		return
	}
	recordManageAudit(c, "ops.alert_rule.update", map[string]any{"id": next.ID, "kind": next.Kind})
	markAuditLogged(c)
	common.ApiSuccess(c, model.AdminOpsAlertRuleView(next))
}

// SetOpsAlertRuleEnabled toggles only the enabled flag without bumping the
// revision that identifies the evaluated definition.
func SetOpsAlertRuleEnabled(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		writeOpsMonitorError(c, model.ErrOpsInput)
		return
	}
	var body struct {
		Enabled *bool `json:"enabled"`
	}
	if err := common.DecodeJson(io.LimitReader(c.Request.Body, opsMonitorMaxBodyBytes), &body); err != nil || body.Enabled == nil {
		writeOpsMonitorError(c, model.ErrOpsInput)
		return
	}
	if err := model.SetOpsAlertRuleEnabled(c.Request.Context(), id, *body.Enabled, c.GetInt("id")); err != nil {
		writeOpsMonitorError(c, err)
		return
	}
	recordManageAudit(c, "ops.alert_rule.enabled", map[string]any{"id": id, "enabled": *body.Enabled})
	markAuditLogged(c)
	common.ApiSuccess(c, gin.H{"id": id, "enabled": *body.Enabled})
}

func DeleteOpsAlertRule(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		writeOpsMonitorError(c, model.ErrOpsInput)
		return
	}
	deleted, err := model.DeleteOpsAlertRule(c.Request.Context(), id)
	if err != nil {
		writeOpsMonitorError(c, err)
		return
	}
	if !deleted {
		common.ApiErrorStatus(c, http.StatusNotFound, common.NewMessage("Alert rule not found"))
		return
	}
	recordManageAudit(c, "ops.alert_rule.delete", map[string]any{"id": id})
	markAuditLogged(c)
	common.ApiSuccess(c, gin.H{"deleted": true, "id": id})
}

func ListOpsAlertEvents(c *gin.Context) {
	page := int(opsInt64Query(c, "page", 1))
	pageSize := int(opsInt64Query(c, "page_size", 20))
	ruleID := opsInt64Query(c, "rule_id", 0)
	status := strings.TrimSpace(c.Query("status"))
	result, err := model.ListOpsAlertEvents(c.Request.Context(), page, pageSize, ruleID, status)
	if err != nil {
		writeOpsMonitorError(c, err)
		return
	}
	common.ApiSuccess(c, result)
}

func ListOpsAlertNotifications(c *gin.Context) {
	eventID := opsInt64Query(c, "event_id", 0)
	rows, err := model.ListOpsAlertNotifications(c.Request.Context(), eventID)
	if err != nil {
		writeOpsMonitorError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{"items": rows})
}

func ListOpsDigests(c *gin.Context) {
	limit := int(opsInt64Query(c, "limit", 20))
	rows, err := model.ListOpsDigests(c.Request.Context(), limit)
	if err != nil {
		writeOpsMonitorError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{"items": rows})
}

// EvaluateOpsAlertRulesNow triggers an immediate evaluation pass and
// notification dispatch so an administrator does not wait for the periodic
// tick after editing a rule.
func EvaluateOpsAlertRulesNow(c *gin.Context) {
	ctx := c.Request.Context()
	now := common.GetTimestamp()
	fired, err := service.EvaluateOpsAlertRules(ctx, now)
	if err != nil {
		writeOpsMonitorError(c, err)
		return
	}
	_, _, _ = service.DispatchDueOpsAlertNotifications(ctx, "manual", common.GetTimestamp())
	common.ApiSuccess(c, gin.H{"fired": fired})
}

// ValidateOpsOptionValue exposes the shared option validator to the ops
// settings PATCH path so it returns the same error as the generic option API.
func ValidateOpsOptionValue(key, value string) error {
	return operation_setting.ValidateOpsOption(key, value)
}
