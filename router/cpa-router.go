package router

import (
	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/gin-gonic/gin"
)

func registerCPARoutes(api *gin.RouterGroup) {
	cpa := api.Group("/cpa", middleware.DisableCache(), middleware.RootAuth())
	// Legacy single-source CPA endpoints (kept for backward compatibility)
	cpa.GET("/settings", controller.GetCPASettings)
	cpa.PUT("/settings", middleware.CriticalRateLimit(), middleware.UserCriticalRateLimit("cpa-settings"), controller.UpdateCPASettings)
	cpa.POST("/test", middleware.CriticalRateLimit(), middleware.UserCriticalRateLimit("cpa-probe"), controller.TestCPAConnection)
	cpa.GET("/credentials", controller.ListCPACredentials)
	cpa.POST("/credentials/import", middleware.CriticalRateLimit(), middleware.UserCriticalRateLimit("cpa-import"), controller.ImportCPACredentials)
	cpa.POST("/credentials/:auth_index/usage", middleware.UserCriticalRateLimit("cpa-usage"), controller.GetCPACredentialUsage)

	// Multi-source CPA management & aggregated credential endpoints
	cpa.GET("/sources", controller.ListCPASources)
	cpa.POST("/sources", middleware.CriticalRateLimit(), middleware.UserCriticalRateLimit("cpa-settings"), controller.CreateCPASource)
	cpa.PUT("/sources/:id", middleware.CriticalRateLimit(), middleware.UserCriticalRateLimit("cpa-settings"), controller.UpdateCPASource)
	cpa.DELETE("/sources/:id", middleware.CriticalRateLimit(), middleware.UserCriticalRateLimit("cpa-settings"), controller.DeleteCPASource)
	cpa.POST("/sources/test", middleware.CriticalRateLimit(), middleware.UserCriticalRateLimit("cpa-probe"), controller.TestCPASourceConnection)
	cpa.GET("/sources/credentials", controller.ListAllCPACredentials)
	cpa.POST("/sources/:id/credentials/:auth_index/usage", middleware.UserCriticalRateLimit("cpa-usage"), controller.GetCPASourceCredentialUsage)
}
