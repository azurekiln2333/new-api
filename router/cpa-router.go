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
	cpa.PUT("/settings", controller.UpdateCPASettings)
	cpa.POST("/test", controller.TestCPAConnection)
	cpa.GET("/credentials", controller.ListCPACredentials)
	cpa.POST("/credentials/import", controller.ImportCPACredentials)
	cpa.POST("/credentials/:auth_index/usage", controller.GetCPACredentialUsage)

	// Multi-source CPA management & aggregated credential endpoints
	cpa.GET("/sources", controller.ListCPASources)
	cpa.POST("/sources", controller.CreateCPASource)
	cpa.PUT("/sources/:id", controller.UpdateCPASource)
	cpa.DELETE("/sources/:id", middleware.CriticalRateLimit(), middleware.UserCriticalRateLimit("cpa-settings"), controller.DeleteCPASource)
	cpa.POST("/sources/test", controller.TestCPASourceConnection)
	cpa.GET("/sources/credentials", controller.ListAllCPACredentials)
	cpa.POST("/sources/:id/credentials/:auth_index/usage", controller.GetCPASourceCredentialUsage)
}
