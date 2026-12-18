package router

import (
	"net/http"

	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/service/authz"

	"github.com/gin-gonic/gin"
)

// registerOpsMonitorRoutes mounts the M1 ops monitoring API. The route group
// reuses the console AdminAuth gate and never touches the /performance group
// (router/api-router.go), whose Root-only boundary stays unchanged.
//
// Each capability is its own Casbin permission (authz.ResourceOps actions), so
// a role or user can be granted or denied the dashboard, the system log
// viewer, alert rule writes and report settings independently. Reads use
// handlePermissionRoute; writes additionally require a browser session so a
// scoped personal access token cannot change alert delivery or clear the log
// ring even when the caller holds the resource permission.
func registerOpsMonitorRoutes(apiRouter *gin.RouterGroup) {
	opsRoute := apiRouter.Group("/ops", middleware.DisableCache(), middleware.AdminAuth())

	handlePermissionRoute(opsRoute, http.MethodGet, "/dashboard", authz.OpsDashboard, controller.GetOpsDashboard)
	handlePermissionRoute(opsRoute, http.MethodGet, "/system-logs", authz.OpsLogs, controller.GetOpsSystemLogs)
	handlePermissionRoute(opsRoute, http.MethodGet, "/settings", authz.OpsDashboard, controller.GetOpsSystemLogSettings)

	handleSessionPermissionRoute(opsRoute, http.MethodDelete, "/system-logs", authz.OpsLogs, middleware.CriticalRateLimit(), controller.ClearOpsSystemLogs)

	handlePermissionRoute(opsRoute, http.MethodGet, "/alert-rules", authz.OpsRules, controller.ListOpsAlertRules)
	handlePermissionRoute(opsRoute, http.MethodGet, "/alert-rules/:id", authz.OpsRules, controller.GetOpsAlertRule)
	handlePermissionRoute(opsRoute, http.MethodGet, "/alert-events", authz.OpsRules, controller.ListOpsAlertEvents)
	handlePermissionRoute(opsRoute, http.MethodGet, "/alert-notifications", authz.OpsRules, controller.ListOpsAlertNotifications)
	handlePermissionRoute(opsRoute, http.MethodGet, "/digests", authz.OpsReports, controller.ListOpsDigests)

	// Write routes: session-only and rate limited.
	handleSessionPermissionRoute(opsRoute, http.MethodPost, "/alert-rules", authz.OpsRules, middleware.CriticalRateLimit(), controller.CreateOpsAlertRule)
	handleSessionPermissionRoute(opsRoute, http.MethodPut, "/alert-rules/:id", authz.OpsRules, middleware.CriticalRateLimit(), controller.UpdateOpsAlertRule)
	handleSessionPermissionRoute(opsRoute, http.MethodPost, "/alert-rules/:id/enabled", authz.OpsRules, middleware.CriticalRateLimit(), controller.SetOpsAlertRuleEnabled)
	handleSessionPermissionRoute(opsRoute, http.MethodDelete, "/alert-rules/:id", authz.OpsRules, middleware.CriticalRateLimit(), controller.DeleteOpsAlertRule)
	handleSessionPermissionRoute(opsRoute, http.MethodPost, "/alert-rules/evaluate", authz.OpsRules, middleware.CriticalRateLimit(), controller.EvaluateOpsAlertRulesNow)
}
