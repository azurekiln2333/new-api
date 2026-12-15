package router

import (
	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/gin-gonic/gin"
)

// Root mounts this independently beside registerChannelRoutes. It intentionally
// declares no PAT permission route; the controller also rejects legacy tokens.
func registerAccountPoolRoutes(api *gin.RouterGroup) {
	pool := api.Group("/channel", middleware.DisableCache(), middleware.RootAuth())
	pool.GET("/:id/account_pool", controller.GetChannelAccountPool)
	pool.PUT("/:id/account_pool", middleware.CriticalRateLimit(), controller.SetChannelAccountPool)
}
