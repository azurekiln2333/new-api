package controller

import (
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"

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

type modelKeyRoutePriorityChange struct {
	EntryID  string          `json:"entry_id"`
	Priority json.RawMessage `json:"priority"`
}

type modelKeyRouteResponseItem struct {
	model.ModelKeyRouteItem
	ConcurrencyCurrent *int `json:"concurrency_current"`
	// ConcurrencyLimit is the cap of the pool that admits this Key: the Key's
	// own positive limit, or the shared channel limit for an inherited Key.
	// It is 0 for an unlimited pool (explicit-zero Key, inherited Key on an
	// unlimited channel, or unconfigured) and for an unknown sample; check
	// ConcurrencyLimitKnown to tell the two apart. A previous response shape
	// kept it as a plain int, so the value stays numeric for old readers.
	ConcurrencyLimit      int    `json:"concurrency_limit"`
	ConcurrencyLimitKnown bool   `json:"concurrency_limit_known"`
	ConcurrencyScope      string `json:"concurrency_scope"`
	// ConcurrencyPool is "key" for an independent Key pool, "unlimited" for
	// an explicit-zero Key, and "shared" for an inherited Key that consumes
	// the channel's shared pool.
	ConcurrencyPool string `json:"concurrency_pool"`
}

func GetModelKeyRouteOrder(c *gin.Context) {
	read := model.GetModelKeyRouteOrder
	if c.Query("global_preview") == "true" {
		read = model.PreviewGlobalModelKeyRoute
	}
	order, err := read(c.Query("model"), c.Query("group"))
	if err != nil {
		writeModelKeyRouteError(c, err)
		return
	}
	writeModelKeyRouteOrder(c, order)
}

func ApplyGlobalModelKeyRoute(c *gin.Context) {
	var request struct {
		Model          string  `json:"model"`
		Group          *string `json:"group"`
		Revision       string  `json:"revision"`
		GlobalRevision string  `json:"global_revision"`
	}
	if err := common.DecodeJson(c.Request.Body, &request); err != nil || request.Group == nil || request.Revision == "" || request.GlobalRevision == "" {
		common.ApiErrorT(c, model.ErrModelKeyRouteInvalid.Error())
		return
	}
	order, err := model.ApplyGlobalModelKeyRoute(request.Model, *request.Group, request.Revision, request.GlobalRevision)
	if err != nil {
		writeModelKeyRouteError(c, err)
		return
	}
	writeModelKeyRouteOrder(c, order)
}

func SaveModelKeyRouteOrder(c *gin.Context) {
	var request struct {
		modelKeyRouteRequest
		PriorityChanges []modelKeyRoutePriorityChange `json:"priority_changes"`
	}
	if err := common.DecodeJson(c.Request.Body, &request); err != nil || request.EntryIDs == nil || len(request.PriorityChanges) > len(request.EntryIDs) {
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
	priorities := make(map[int64]*int64, len(request.PriorityChanges))
	for _, change := range request.PriorityChanges {
		entryID, err := strconv.ParseInt(change.EntryID, 10, 64)
		_, duplicate := priorities[entryID]
		if err != nil || entryID <= 0 || strconv.FormatInt(entryID, 10) != change.EntryID || duplicate {
			common.ApiErrorT(c, model.ErrModelKeyRouteInvalid.Error())
			return
		}
		// An explicit null restores the inherited priority, so undo can remove
		// an override the renumber wrote instead of freezing its value.
		raw, ok := decodeModelKeyRouteSetting(change.Priority)
		if !ok {
			common.ApiErrorT(c, model.ErrModelKeyRouteInvalid.Error())
			return
		}
		if raw == nil {
			priorities[entryID] = nil
			continue
		}
		value, ok := decodeKeyRoutingInt(raw)
		if !ok || value < -model.MaxKeyRoutingPriority || value > model.MaxKeyRoutingPriority {
			common.ApiErrorT(c, model.ErrModelKeyRouteInvalid.Error())
			return
		}
		priorities[entryID] = &value
	}
	order, err := model.SaveModelKeyRouteOrderWithPriorities(request.Model, request.Group, request.Revision, entryIDs, priorities)
	if err != nil {
		writeModelKeyRouteError(c, err)
		return
	}
	writeModelKeyRouteOrder(c, order)
}

type modelKeyRouteSettingsRequest struct {
	Model    string          `json:"model"`
	Group    string          `json:"group"`
	Revision string          `json:"revision"`
	EntryID  string          `json:"entry_id"`
	Priority json.RawMessage `json:"priority"`
	Weight   json.RawMessage `json:"weight"`
}

// decodeModelKeyRouteSetting accepts an absent or null field as inherit and any
// exact integral number as a saved value.
func decodeModelKeyRouteSetting(raw json.RawMessage) (any, bool) {
	if strings.TrimSpace(string(raw)) == "null" {
		return nil, true
	}
	var value any
	decoder := json.NewDecoder(strings.NewReader(string(raw)))
	decoder.UseNumber()
	if err := decoder.Decode(&value); err != nil {
		return nil, false
	}
	switch value.(type) {
	case json.Number:
		return value, true
	default:
		return nil, false
	}
}

func SaveModelKeyRouteSettings(c *gin.Context) {
	var request modelKeyRouteSettingsRequest
	decoder := json.NewDecoder(c.Request.Body)
	decoder.UseNumber()
	var payload struct {
		Model    string          `json:"model"`
		Group    string          `json:"group"`
		Revision string          `json:"revision"`
		EntryID  string          `json:"entry_id"`
		Priority json.RawMessage `json:"priority"`
		Weight   json.RawMessage `json:"weight"`
	}
	if err := decoder.Decode(&payload); err != nil {
		common.ApiErrorT(c, model.ErrModelKeyRouteInvalid.Error())
		return
	}
	request.Model, request.Group, request.Revision, request.EntryID = payload.Model, payload.Group, payload.Revision, payload.EntryID
	request.Priority, request.Weight = payload.Priority, payload.Weight
	entryID, err := strconv.ParseInt(request.EntryID, 10, 64)
	if err != nil || entryID <= 0 || strconv.FormatInt(entryID, 10) != request.EntryID {
		common.ApiErrorT(c, model.ErrModelKeyRouteInvalid.Error())
		return
	}
	if len(request.Priority) == 0 || len(request.Weight) == 0 {
		common.ApiErrorT(c, model.ErrModelKeyRouteInvalid.Error())
		return
	}
	priorityRaw, priorityOK := decodeModelKeyRouteSetting(request.Priority)
	weightRaw, weightOK := decodeModelKeyRouteSetting(request.Weight)
	if !priorityOK || !weightOK {
		common.ApiErrorT(c, model.ErrModelKeyRouteInvalid.Error())
		return
	}
	var priority *int64
	if priorityRaw != nil {
		value, ok := decodeKeyRoutingInt(priorityRaw)
		if !ok || value < -model.MaxKeyRoutingPriority || value > model.MaxKeyRoutingPriority {
			common.ApiErrorT(c, model.ErrModelKeyRouteInvalid.Error())
			return
		}
		priority = &value
	}
	var weight *uint
	if weightRaw != nil {
		value, ok := decodeKeyRoutingInt(weightRaw)
		if !ok || value < 0 || value > model.MaxKeyRoutingWeight {
			common.ApiErrorT(c, model.ErrModelKeyRouteInvalid.Error())
			return
		}
		converted := uint(value)
		weight = &converted
	}
	order, err := model.SaveModelKeyRouteSettings(request.Model, request.Group, request.Revision, entryID, priority, weight)
	if err != nil {
		writeModelKeyRouteError(c, err)
		return
	}
	writeModelKeyRouteOrder(c, order)
}

type modelKeyRouteSettingsBatchRequest struct {
	Model    string          `json:"model"`
	Group    string          `json:"group"`
	Revision string          `json:"revision"`
	EntryIDs []string        `json:"entry_ids"`
	Priority json.RawMessage `json:"priority"`
	Weight   json.RawMessage `json:"weight"`
}

func SaveModelKeyRouteSettingsBatch(c *gin.Context) {
	decoder := json.NewDecoder(c.Request.Body)
	decoder.UseNumber()
	var request modelKeyRouteSettingsBatchRequest
	if err := decoder.Decode(&request); err != nil {
		common.ApiErrorT(c, model.ErrModelKeyRouteInvalid.Error())
		return
	}
	if len(request.EntryIDs) == 0 || len(request.Priority) == 0 || len(request.Weight) == 0 {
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
	priorityRaw, priorityOK := decodeModelKeyRouteSetting(request.Priority)
	weightRaw, weightOK := decodeModelKeyRouteSetting(request.Weight)
	if !priorityOK || !weightOK {
		common.ApiErrorT(c, model.ErrModelKeyRouteInvalid.Error())
		return
	}
	var priority *int64
	if priorityRaw != nil {
		value, ok := decodeKeyRoutingInt(priorityRaw)
		if !ok || value < -model.MaxKeyRoutingPriority || value > model.MaxKeyRoutingPriority {
			common.ApiErrorT(c, model.ErrModelKeyRouteInvalid.Error())
			return
		}
		priority = &value
	}
	var weight *uint
	if weightRaw != nil {
		value, ok := decodeKeyRoutingInt(weightRaw)
		if !ok || value < 0 || value > model.MaxKeyRoutingWeight {
			common.ApiErrorT(c, model.ErrModelKeyRouteInvalid.Error())
			return
		}
		converted := uint(value)
		weight = &converted
	}
	order, err := model.SaveModelKeyRouteSettingsBatch(request.Model, request.Group, request.Revision, entryIDs, priority, weight)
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
	// One allocation read feeds one observation, so every routing card reads
	// the same instant's total, pool and Key counts; an unavailable observation
	// keeps Current nil instead of a fabricated zero.
	entriesByChannel, err := model.GetChannelKeyAllocationsForConcurrency(channelIDs)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	concurrencyAllocations := make(map[int][]service.ChannelConcurrencyKeyAllocation, len(channelIDs))
	for _, channelID := range channelIDs {
		list := make([]service.ChannelConcurrencyKeyAllocation, 0, len(entriesByChannel[channelID]))
		for _, entry := range entriesByChannel[channelID] {
			list = append(list, service.ChannelConcurrencyKeyAllocation{EntryID: entry.Id, MaxConcurrentRequests: entry.MaxConcurrentRequests})
		}
		concurrencyAllocations[channelID] = list
	}
	snapshots := service.ReadChannelConcurrencySnapshot(c.Request.Context(), channelIDs, concurrencyAllocations)
	items := make([]modelKeyRouteResponseItem, 0, len(order.Items))
	for _, item := range order.Items {
		snapshot := snapshots[item.ChannelID]
		// Current is known only when this Key's own pool was observed; an
		// unavailable observation, or a Key outside the observed allocations,
		// stays nil instead of a fabricated zero.
		var current *int
		channelLimit, hasChannel := limits[item.ChannelID]
		if !hasChannel {
			channelLimit = 0
		}
		pool := "shared"
		effective := channelLimit
		// An inherited Key (nil override) consumes the shared channel pool. On
		// a channel with no positive shared limit (0 or absent) there is no
		// shared pool to consume, so the Key is unlimited and reports limit 0,
		// never a limit-0 shared pool. The pool type and its denominator come
		// from the same allocation batch the observation sampled, matched by
		// stable EntryID, so an override changed between the route read and
		// this sample cannot mix two configurations.
		if channelLimit <= 0 {
			pool = "unlimited"
		}
		for _, allocation := range concurrencyAllocations[item.ChannelID] {
			if allocation.EntryID != item.EntryID {
				continue
			}
			if allocation.MaxConcurrentRequests != nil {
				effective = max(0, *allocation.MaxConcurrentRequests)
				switch {
				case effective > 0:
					pool = "key"
				default:
					pool = "unlimited"
				}
			}
			break
		}
		for _, key := range snapshot.Keys {
			if key.EntryID == item.EntryID {
				// An unlimited pool has an open denominator (∞) and still
				// shows its observed count when one is available; an absent
				// count stays nil (Unknown), never a fabricated zero.
				current = key.Current
				break
			}
		}
		items = append(items, modelKeyRouteResponseItem{
			ModelKeyRouteItem: item, ConcurrencyCurrent: current,
			ConcurrencyLimit: effective, ConcurrencyLimitKnown: true,
			ConcurrencyScope: snapshot.Scope, ConcurrencyPool: pool,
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
