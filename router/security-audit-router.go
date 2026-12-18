package router

import (
	"net/http"

	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/service/authz"

	"github.com/gin-gonic/gin"
)

// registerSecurityAuditRoutes mounts the read-only security audit views. They
// read the existing audit_logs table and the existing request error monitor;
// no route here writes audit data. All four share one permission, so a role that
// may read the audit log may read its views, and nothing more.
func registerSecurityAuditRoutes(apiRouter *gin.RouterGroup) {
	route := apiRouter.Group("/security-audit", middleware.DisableCache(), middleware.AdminAuth())
	handlePermissionRoute(route, http.MethodGet, "/overview", authz.AuditRead, controller.GetSecurityAuditOverview)
	handlePermissionRoute(route, http.MethodGet, "/authentication", authz.AuditRead, controller.GetSecurityAuditAuthentication)
	handlePermissionRoute(route, http.MethodGet, "/sensitive-changes", authz.AuditRead, controller.GetSecurityAuditSensitiveChanges)
	handlePermissionRoute(route, http.MethodGet, "/anomalies", authz.AuditRead, controller.GetSecurityAuditAnomalies)
	// The interception log shares the security-audit read permission and the
	// existing access-token scope rule; it is not a separate export.
	handlePermissionRoute(route, http.MethodGet, "/interceptions", authz.AuditRead, controller.GetSecurityAuditInterceptions)
	handlePermissionRoute(route, http.MethodGet, "/interceptions/:id", authz.AuditRead, controller.GetSecurityAuditInterception)
	// Retained evidence is root-only: it is read and deleted only through a
	// browser session, and deletion requires a request-bound step-up proof.
	evidence := route.Group("", middleware.RootAuth())
	handleSessionPermissionRoute(evidence, http.MethodGet, "/evidence/:request_id", authz.AuditRead, controller.GetSecurityAuditEvidence)
	handleSessionPermissionRoute(evidence, http.MethodDelete, "/evidence/:request_id", authz.AuditRead, controller.DeleteSecurityAuditEvidence)
}
