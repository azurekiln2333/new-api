package controller

import (
	"errors"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
)

func GetModelChannelPriorityModels(c *gin.Context) {
	models, err := model.GetModelChannelPriorityModels()
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, models)
}

func GetModelChannelPriorityOrder(c *gin.Context) {
	order, err := model.GetModelChannelPriorityOrder(c.Query("model"), c.Query("group"))
	if err != nil {
		writeModelChannelPriorityError(c, err)
		return
	}
	common.ApiSuccess(c, order)
}

func ReorderModelChannelPriority(c *gin.Context) {
	var move model.ModelChannelPriorityMove
	if err := common.DecodeJson(c.Request.Body, &move); err != nil {
		common.ApiErrorT(c, model.ErrModelPriorityInvalid.Error())
		return
	}
	order, err := model.ReorderModelChannelPriority(move)
	if err != nil {
		writeModelChannelPriorityError(c, err)
		return
	}
	common.ApiSuccess(c, order)
}

func ResetModelChannelPriority(c *gin.Context) {
	var request struct {
		Model    string `json:"model"`
		Group    string `json:"group"`
		Revision string `json:"revision"`
	}
	if err := common.DecodeJson(c.Request.Body, &request); err != nil {
		common.ApiErrorT(c, model.ErrModelPriorityInvalid.Error())
		return
	}
	order, err := model.ResetModelChannelPriority(request.Model, request.Group, request.Revision)
	if err != nil {
		writeModelChannelPriorityError(c, err)
		return
	}
	common.ApiSuccess(c, order)
}

func writeModelChannelPriorityError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, model.ErrModelPriorityConflict):
		common.ApiErrorT(c, model.ErrModelPriorityConflict.Error())
	case errors.Is(err, model.ErrModelPriorityInvalid):
		common.ApiErrorT(c, model.ErrModelPriorityInvalid.Error())
	case errors.Is(err, model.ErrChannelPriorityRange):
		common.ApiErrorT(c, model.ErrChannelPriorityRange.Error())
	default:
		common.ApiError(c, err)
	}
}
