package controller

import (
	"errors"
	"slices"
	"strconv"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

type modelKeyRouteRequest struct {
	Model    string   `json:"model"`
	Group    string   `json:"group"`
	Revision string   `json:"revision"`
	EntryIDs []string `json:"entry_ids"`
}

type modelKeyRouteResponseItem struct {
	model.ModelKeyRouteItem
	ConcurrencyCurrent *int   `json:"concurrency_current"`
	ConcurrencyLimit   int    `json:"concurrency_limit"`
	ConcurrencyScope   string `json:"concurrency_scope"`
}

func GetModelKeyRouteOrder(c *gin.Context) {
	order, err := model.GetModelKeyRouteOrder(c.Query("model"), c.Query("group"))
	if err != nil {
		writeModelKeyRouteError(c, err)
		return
	}
	writeModelKeyRouteOrder(c, order)
}

func SaveModelKeyRouteOrder(c *gin.Context) {
	var request modelKeyRouteRequest
	if err := common.DecodeJson(c.Request.Body, &request); err != nil || request.EntryIDs == nil {
		common.ApiErrorT(c, model.ErrModelKeyRouteInvalid.Error())
		return
	}
	entryIDs := make([]int64, 0, len(request.EntryIDs))
	for _, value := range request.EntryIDs {
		entryID, err := strconv.ParseInt(value, 10, 64)
		if err != nil || entryID <= 0 || strconv.FormatInt(entryID, 10) != value {
			common.ApiErrorT(c, model.ErrModelKeyRouteInvalid.Error())
			return
		}
		entryIDs = append(entryIDs, entryID)
	}
	order, err := model.SaveModelKeyRouteOrder(request.Model, request.Group, request.Revision, entryIDs)
	if err != nil {
		writeModelKeyRouteError(c, err)
		return
	}
	writeModelKeyRouteOrder(c, order)
}

func ResetModelKeyRouteOrder(c *gin.Context) {
	var request modelKeyRouteRequest
	if err := common.DecodeJson(c.Request.Body, &request); err != nil {
		common.ApiErrorT(c, model.ErrModelKeyRouteInvalid.Error())
		return
	}
	order, err := model.ResetModelKeyRouteOrder(request.Model, request.Group, request.Revision)
	if err != nil {
		writeModelKeyRouteError(c, err)
		return
	}
	writeModelKeyRouteOrder(c, order)
}

func writeModelKeyRouteOrder(c *gin.Context, order model.ModelKeyRouteOrder) {
	channelIDs := make([]int, 0)
	seen := make(map[int]struct{})
	for _, item := range order.Items {
		if _, exists := seen[item.ChannelID]; exists {
			continue
		}
		seen[item.ChannelID] = struct{}{}
		channelIDs = append(channelIDs, item.ChannelID)
	}
	limits := make(map[int]int, len(channelIDs))
	for chunk := range slices.Chunk(channelIDs, maxChannelConcurrencyIds) {
		channels, err := model.GetChannelConcurrencySettings(chunk)
		if err != nil {
			common.ApiError(c, err)
			return
		}
		for _, channel := range channels {
			var settings dto.ChannelSettings
			if channel.Setting != nil && *channel.Setting != "" {
				// A console read must not invoke GetSetting's repair writes.
				if err := common.UnmarshalJsonStr(*channel.Setting, &settings); err != nil {
					common.ApiErrorT(c, "Invalid channel settings format: {{error}}", map[string]any{"error": err.Error()})
					return
				}
			}
			if settings.MaxConcurrentRequests != nil {
				limits[channel.Id] = max(0, *settings.MaxConcurrentRequests)
			}
		}
	}
	channelSamples := service.ReadChannelConcurrency(c.Request.Context(), channelIDs)
	keySamples := service.ReadChannelKeyConcurrency(c.Request.Context(), channelIDs)
	items := make([]modelKeyRouteResponseItem, 0, len(order.Items))
	for _, item := range order.Items {
		channelSample := channelSamples[item.ChannelID]
		var current *int
		if channelSample.Current != nil {
			if sample, exists := keySamples[item.EntryID]; exists {
				current = sample.Current
			} else {
				zero := 0
				current = &zero
			}
		}
		limit := limits[item.ChannelID]
		if item.ConcurrencyOverride != nil {
			limit = max(0, *item.ConcurrencyOverride)
		}
		items = append(items, modelKeyRouteResponseItem{
			ModelKeyRouteItem: item, ConcurrencyCurrent: current,
			ConcurrencyLimit: limit, ConcurrencyScope: channelSample.Scope,
		})
	}
	common.ApiSuccess(c, struct {
		model.ModelKeyRouteOrder
		Items []modelKeyRouteResponseItem `json:"items"`
	}{ModelKeyRouteOrder: order, Items: items})
}

func writeModelKeyRouteError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, model.ErrModelKeyRouteInvalid):
		common.ApiErrorT(c, model.ErrModelKeyRouteInvalid.Error())
	case errors.Is(err, model.ErrModelKeyRouteConflict):
		common.ApiErrorT(c, model.ErrModelKeyRouteConflict.Error())
	case errors.Is(err, model.ErrChannelPriorityRange):
		common.ApiErrorT(c, model.ErrChannelPriorityRange.Error())
	default:
		common.ApiError(c, err)
	}
}
