package controller

import (
	"errors"
	"net/http"
	"net/url"
	"strconv"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
)

// These handlers require administrator, session-only routes with log.read.
// Recheck the authenticated session boundary here; no PAT or model token may
// use an administrator's compact correlation evidence through another mount.
func GetRequestErrorMonitorGroups(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if _, ok := middleware.GetSessionAuthIdentity(c); !ok || c.GetInt("role") < common.RoleAdminUser || c.GetBool("use_access_token") {
		c.AbortWithStatus(http.StatusForbidden)
		return
	}
	filter, err := requestErrorMonitorFilter(c)
	if err != nil {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid parameters"))
		return
	}
	result, err := model.GetRequestErrorMonitorGroups(c.Request.Context(), model.DB, filter)
	if err != nil {
		if errors.Is(err, model.ErrRequestErrorMonitorInput) {
			common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid parameters"))
			return
		}
		common.ApiErrorStatus(c, http.StatusServiceUnavailable, common.NewMessage("Operation failed"))
		return
	}
	result.CaptureEnabled = constant.ErrorLogEnabled
	result.Incomplete = result.Incomplete || !result.CaptureEnabled
	common.ApiSuccess(c, result)
}

func GetRequestErrorMonitorSamples(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if _, ok := middleware.GetSessionAuthIdentity(c); !ok || c.GetInt("role") < common.RoleAdminUser || c.GetBool("use_access_token") {
		c.AbortWithStatus(http.StatusForbidden)
		return
	}
	fingerprint := c.Param("fingerprint")
	if !model.ValidRequestErrorMonitorFingerprint(fingerprint) {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid parameters"))
		return
	}
	filter, err := requestErrorMonitorFilter(c)
	if err != nil {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid parameters"))
		return
	}
	result, err := model.GetRequestErrorMonitorSamples(c.Request.Context(), model.DB, fingerprint, filter)
	if err != nil {
		if errors.Is(err, model.ErrRequestErrorMonitorInput) {
			common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid parameters"))
			return
		}
		common.ApiErrorStatus(c, http.StatusServiceUnavailable, common.NewMessage("Operation failed"))
		return
	}
	result.CaptureEnabled = constant.ErrorLogEnabled
	result.Incomplete = result.Incomplete || !result.CaptureEnabled
	common.ApiSuccess(c, result)
}

func requestErrorMonitorFilter(c *gin.Context) (model.RequestErrorMonitorFilter, error) {
	filter := model.RequestErrorMonitorFilter{}
	query, err := url.ParseQuery(c.Request.URL.RawQuery)
	if err != nil {
		return filter, model.ErrRequestErrorMonitorInput
	}
	for key, values := range query {
		if len(values) != 1 || values[0] == "" {
			return filter, model.ErrRequestErrorMonitorInput
		}
		value := values[0]
		switch key {
		case "category":
			filter.Category = value
		case "model_name":
			filter.ModelName = value
		case "start_timestamp", "end_timestamp", "status_code", "channel_id", "page", "page_size":
			// Require canonical positive decimal integers; no sign, whitespace,
			// fractional or overflowing inputs are silently defaulted/clamped.
			number, parseErr := strconv.ParseInt(value, 10, 64)
			if parseErr != nil || number <= 0 || strconv.FormatInt(number, 10) != value {
				return filter, model.ErrRequestErrorMonitorInput
			}
			switch key {
			case "start_timestamp":
				filter.StartTimestamp = number
			case "end_timestamp":
				filter.EndTimestamp = number
			case "status_code", "channel_id", "page", "page_size":
				if number > 2147483647 {
					return filter, model.ErrRequestErrorMonitorInput
				}
				switch key {
				case "status_code":
					filter.StatusCode = int(number)
				case "channel_id":
					id := int(number)
					filter.ChannelID = &id
				case "page":
					filter.Page = int(number)
				case "page_size":
					filter.PageSize = int(number)
				}
			}
		default:
			return filter, model.ErrRequestErrorMonitorInput
		}
	}
	// Default the rolling window once in the model query. Defaulting here and
	// validating again there can reject an otherwise valid request when the
	// clock crosses a second between those calls.
	return filter, nil
}
