package controller

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	perfmetrics "github.com/QuantumNous/new-api/pkg/perf_metrics"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

const maxChannelUsageIds = 200

// GetChannelUsages returns the consume-log usage of the channels listed in the
// ids query. Channels without usage are omitted.
func GetChannelUsages(c *gin.Context) {
	channelIds := make([]int, 0, maxChannelUsageIds)
	seen := make(map[int]struct{}, maxChannelUsageIds)
	for part := range strings.SplitSeq(c.Query("ids"), ",") {
		id, err := strconv.Atoi(strings.TrimSpace(part))
		if err != nil || id <= 0 {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		channelIds = append(channelIds, id)
		if len(channelIds) == maxChannelUsageIds {
			break
		}
	}
	items, err := model.GetChannelUsages(channelIds)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	coverage, ok := usageStatisticsCoverage(c, model.UsageStatisticsChannels, 0, 0)
	if !ok {
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "message": "", "data": gin.H{"items": items}, "coverage": coverage})
}

// GetChannelUsage returns the usage of one channel with its per-model status.
func GetChannelUsage(c *gin.Context) {
	channelId, err := strconv.Atoi(c.Param("id"))
	if err != nil || channelId <= 0 {
		common.ApiErrorT(c, "Invalid channel ID")
		return
	}
	channel, err := model.GetChannelById(channelId, false)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		common.ApiErrorT(c, "Channel does not exist")
		return
	}
	if err != nil {
		common.ApiError(c, err)
		return
	}
	detail, err := model.GetChannelUsageDetail(channelId, channel.GetModels())
	if err != nil {
		common.ApiError(c, err)
		return
	}
	// The five status bars reuse the model square's sampling and window rules,
	// restricted to this channel's own requests for each model. A missing or
	// unreadable status table degrades to unknown rates instead of failing the
	// usage detail the drawer needs, exactly as the model square keeps cards
	// usable when its metrics request fails.
	windows, err := perfmetrics.ChannelModelWindows(channelId)
	if err != nil {
		common.SysError(common.LogText("failed to read channel model status channel=%d: %s", channelId, err.Error()))
		windows = nil
	}
	for i := range detail.Models {
		detail.Models[i].SuccessRateWindows = windows[detail.Models[i].ModelName]
	}
	coverage, ok := usageStatisticsCoverage(c, model.UsageStatisticsChannels, 0, 0)
	if !ok {
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "message": "", "data": detail, "coverage": coverage})
}
