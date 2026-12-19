package router

import (
	"net/http"

	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/service/authz"

	"github.com/gin-gonic/gin"
)

// registerAuthzRoutes mounts the authorization API under its own /authz
// namespace. GET /authz/catalog returns the permission schema (resources,
// actions, and role baselines) used by the client permission editor. It is
// the root-only role configuration view; the tier matrix for the tier
// selector is GET /api/user/roles.
func registerAuthzRoutes(apiRouter *gin.RouterGroup) {
	authzRoute := apiRouter.Group("/authz", middleware.AdminAuth())
	handlePermissionRoute(authzRoute, http.MethodGet, "/catalog", authz.AdminRoleWrite, controller.GetPermissionCatalog)
}
