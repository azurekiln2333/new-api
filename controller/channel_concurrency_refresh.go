package controller

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

// RefreshChannelConcurrency reconciles stale capacity owners through the
// canonical service path. The request has no caller-controlled owner scope.
func RefreshChannelConcurrency(c *gin.Context) {
	result, err := service.ReconcileChannelCapacity(c.Request.Context())
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, result)
}
