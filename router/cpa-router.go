package router

import (
	"net/http"

	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/service/authz"
	"github.com/gin-gonic/gin"
)

// registerCPARoutes mounts the CPA upstream-account management surface. Every
// route is a browser-session-only permission route: the account pool
// permissions (upstream_account.*) decide the role baseline, and the access
// token rules are session-only so a personal token cannot reach the CPA
// admin key or its credentials. The handlers keep their own root re-checks
// for the CPA admin key and credential mutations.
func registerCPARoutes(api *gin.RouterGroup) {
	cpa := api.Group("/cpa", middleware.DisableCache(), middleware.RootAuth())
	// Legacy single-source CPA endpoints (kept for backward compatibility)
	handleSessionPermissionRoute(cpa, http.MethodGet, "/settings", authz.UpstreamAccountRead, controller.GetCPASettings)
	handleSessionPermissionRoute(cpa, http.MethodPut, "/settings", authz.UpstreamAccountWrite, middleware.CriticalRateLimit(), middleware.UserCriticalRateLimit("cpa-settings"), controller.UpdateCPASettings)
	handleSessionPermissionRoute(cpa, http.MethodPost, "/test", authz.UpstreamAccountOperate, middleware.CriticalRateLimit(), middleware.UserCriticalRateLimit("cpa-probe"), controller.TestCPAConnection)
	handleSessionPermissionRoute(cpa, http.MethodGet, "/credentials", authz.UpstreamAccountRead, controller.ListCPACredentials)
	handleSessionPermissionRoute(cpa, http.MethodPost, "/credentials/import", authz.UpstreamAccountSensitiveWrite, middleware.CriticalRateLimit(), middleware.UserCriticalRateLimit("cpa-import"), controller.ImportCPACredentials)
	handleSessionPermissionRoute(cpa, http.MethodPost, "/credentials/:auth_index/usage", authz.UpstreamAccountOperate, middleware.UserCriticalRateLimit("cpa-usage"), controller.GetCPACredentialUsage)

	// Multi-source CPA management & aggregated credential endpoints
	handleSessionPermissionRoute(cpa, http.MethodGet, "/sources", authz.UpstreamAccountRead, controller.ListCPASources)
	handleSessionPermissionRoute(cpa, http.MethodPost, "/sources", authz.UpstreamAccountWrite, middleware.CriticalRateLimit(), middleware.UserCriticalRateLimit("cpa-settings"), controller.CreateCPASource)
	handleSessionPermissionRoute(cpa, http.MethodPut, "/sources/:id", authz.UpstreamAccountWrite, middleware.CriticalRateLimit(), middleware.UserCriticalRateLimit("cpa-settings"), controller.UpdateCPASource)
	handleSessionPermissionRoute(cpa, http.MethodDelete, "/sources/:id", authz.UpstreamAccountDelete, middleware.CriticalRateLimit(), middleware.UserCriticalRateLimit("cpa-settings"), controller.DeleteCPASource)
	handleSessionPermissionRoute(cpa, http.MethodPost, "/sources/test", authz.UpstreamAccountOperate, middleware.CriticalRateLimit(), middleware.UserCriticalRateLimit("cpa-probe"), controller.TestCPASourceConnection)
	handleSessionPermissionRoute(cpa, http.MethodGet, "/sources/credentials", authz.UpstreamAccountRead, controller.ListAllCPACredentials)
	handleSessionPermissionRoute(cpa, http.MethodPost, "/sources/:id/credentials/:auth_index/usage", authz.UpstreamAccountOperate, middleware.UserCriticalRateLimit("cpa-usage"), controller.GetCPASourceCredentialUsage)
	handleSessionPermissionRoute(cpa, http.MethodPatch, "/sources/:id/credentials/status", authz.UpstreamAccountOperate, middleware.UserCriticalRateLimit("cpa-usage"), controller.PatchCPACredentialStatus)
}
