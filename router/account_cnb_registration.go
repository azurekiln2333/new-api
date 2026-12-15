package router

import (
	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

// Mount on the /api group, not the dashboard-only /account RootAuth group.
// The workspace authenticates with its own registration credential only.
func registerCNBRegistration(api *gin.RouterGroup, registrar *service.CNBRegistrar) {
	if registrar == nil {
		registrar = service.DefaultCNBRegistrar()
	}
	api.POST("/account/cnb/register", middleware.DisableCache(), controller.RegisterCNBWorkspace(registrar))
}
