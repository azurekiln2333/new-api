package router

import (
	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/middleware"

	"github.com/gin-gonic/gin"
)

// registerManagedProxyRoutes mounts the root-only proxy management API.
//
// Order matters for the wire contract: DisableCache runs before RootAuth so a
// 401/403 answer is also uncacheable, and RootAuth runs before the shared
// critical/user rate limits so those never spend an allowance for an anonymous
// or lower-privileged caller. Access tokens are declared as session routes in
// middleware/access_token_routes.go, so a personal token is rejected here.
func registerManagedProxyRoutes(apiRouter *gin.RouterGroup) {
	group := apiRouter.Group("/proxy")
	group.Use(middleware.DisableCache())
	group.Use(middleware.RootAuth())

	// Static segments are registered before the :id forms they neighbour.
	group.GET("/", controller.GetManagedProxies)
	group.GET("/subscriptions", controller.GetManagedProxySubscriptions)
	group.GET("/subscriptions/:id/nodes", controller.GetManagedProxyNodes)
	group.GET("/mihomo", controller.GetManagedMihomoSettings)
	group.GET("/:id", controller.GetManagedProxy)
	group.GET("/:id/stats", controller.GetManagedProxyStats)
	group.GET("/:id/accounts", controller.GetManagedProxyAccounts)

	write := group.Group("")
	write.Use(middleware.CriticalRateLimit(), middleware.UserCriticalRateLimit("managed-proxies"))
	write.POST("/", controller.CreateManagedProxy)
	write.PUT("/:id", controller.UpdateManagedProxy)
	write.DELETE("/:id", controller.DeleteManagedProxy)
	write.POST("/batch/create", controller.BatchCreateManagedProxies)
	write.POST("/batch/delete", controller.DeleteManagedProxies)
	write.POST("/:id/test", controller.TestManagedProxy)
	write.POST("/:id/quality", controller.CheckManagedProxyQuality)
	write.POST("/import", controller.ImportManagedProxies)
	write.POST("/export", controller.ExportManagedProxies)
	write.POST("/subscriptions/import", controller.ImportManagedClash)
	write.POST("/nodes/:id/enable", controller.SetManagedProxyNodeEnabled)
	write.PUT("/mihomo", controller.UpdateManagedMihomoSettings)
	write.POST("/mihomo/sync", controller.SyncManagedMihomo)
}
