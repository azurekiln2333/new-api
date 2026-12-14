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
}
