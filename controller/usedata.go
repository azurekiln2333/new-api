package controller

import (
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

var siteUsageSummaryCache struct {
	sync.Mutex
	database  *gorm.DB
	expiresAt time.Time
	summary   model.SiteUsageSummary
}

func GetSiteUsageSummary(c *gin.Context) {
	// Recheck the viewer on every request, including cache hits. The router
	// supplies authentication; this is the single site-summary visibility gate.
	if c.GetInt("role") < common.RoleAdminUser {
		common.ApiErrorStatus(c, http.StatusForbidden, common.NewMessage("Unauthorized, insufficient privileges"))
		return
	}
	start, end, ok := parseFlowQuotaTimeRange(c)
	if !ok {
		return
	}
	if end-start > 24*60*60 {
		common.ApiErrorMsg(c, "invalid time range")
		return
	}
	if err := c.Request.Context().Err(); err != nil {
		common.ApiError(c, err)
		return
	}
	// A single entry bounds memory independently of caller-supplied ranges.
	// Serialize cache misses so concurrent dashboard requests share one read.
	siteUsageSummaryCache.Lock()
	defer siteUsageSummaryCache.Unlock()
	if siteUsageSummaryCache.database == model.DB && time.Now().Before(siteUsageSummaryCache.expiresAt) &&
		siteUsageSummaryCache.summary.StartTimestamp == start && siteUsageSummaryCache.summary.EndTimestamp == end {
		common.ApiSuccess(c, siteUsageSummaryCache.summary)
		return
	}
	summary, err := model.GetSiteUsageSummary(c.Request.Context(), start, end)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	siteUsageSummaryCache.database = model.DB
	siteUsageSummaryCache.summary = summary
	siteUsageSummaryCache.expiresAt = time.Now().Add(time.Minute)
	common.ApiSuccess(c, summary)
}

func parseFlowQuotaTimeRange(c *gin.Context) (int64, int64, bool) {
	startTimestamp, err := strconv.ParseInt(c.Query("start_timestamp"), 10, 64)
	if err != nil || startTimestamp <= 0 {
		common.ApiErrorMsg(c, "invalid start_timestamp")
		return 0, 0, false
	}
	endTimestamp, err := strconv.ParseInt(c.Query("end_timestamp"), 10, 64)
	if err != nil || endTimestamp <= 0 {
		common.ApiErrorMsg(c, "invalid end_timestamp")
		return 0, 0, false
	}
	if endTimestamp < startTimestamp {
		common.ApiErrorMsg(c, "invalid time range")
		return 0, 0, false
	}
	return startTimestamp, endTimestamp, true
}

func usageStatisticsCoverage(c *gin.Context, family model.UsageStatisticsFamily, start, end int64) (model.UsageStatisticsCoverageView, bool) {
	coverage, err := model.GetUsageStatisticsCoverage(c.Request.Context(), family, start, end)
	if err != nil {
		common.ApiError(c, err)
		return model.UsageStatisticsCoverageView{}, false
	}
	return coverage, true
}

func GetAllQuotaDates(c *gin.Context) {
	startTimestamp, _ := strconv.ParseInt(c.Query("start_timestamp"), 10, 64)
	endTimestamp, _ := strconv.ParseInt(c.Query("end_timestamp"), 10, 64)
	username := c.Query("username")
	dates, err := model.GetAllQuotaDates(startTimestamp, endTimestamp, username)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	coverage, ok := usageStatisticsCoverage(c, model.UsageStatisticsDashboard, startTimestamp, endTimestamp)
	if !ok {
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success":  true,
		"message":  "",
		"data":     dates,
		"coverage": coverage,
	})
	return
}

func GetQuotaDatesByUser(c *gin.Context) {
	startTimestamp, _ := strconv.ParseInt(c.Query("start_timestamp"), 10, 64)
	endTimestamp, _ := strconv.ParseInt(c.Query("end_timestamp"), 10, 64)
	dates, err := model.GetQuotaDataGroupByUser(startTimestamp, endTimestamp)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	coverage, ok := usageStatisticsCoverage(c, model.UsageStatisticsDashboard, startTimestamp, endTimestamp)
	if !ok {
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success":  true,
		"message":  "",
		"data":     dates,
		"coverage": coverage,
	})
}

func GetUserQuotaDates(c *gin.Context) {
	userId := c.GetInt("id")
	startTimestamp, _ := strconv.ParseInt(c.Query("start_timestamp"), 10, 64)
	endTimestamp, _ := strconv.ParseInt(c.Query("end_timestamp"), 10, 64)
	startTimestamp, err := limitLogTimeRange(startTimestamp, endTimestamp)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	dates, err := model.GetQuotaDataByUserId(userId, startTimestamp, endTimestamp)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	coverage, ok := usageStatisticsCoverage(c, model.UsageStatisticsDashboard, startTimestamp, endTimestamp)
	if !ok {
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success":  true,
		"message":  "",
		"data":     dates,
		"coverage": coverage,
	})
	return
}

func GetAllFlowQuotaDates(c *gin.Context) {
	startTimestamp, endTimestamp, ok := parseFlowQuotaTimeRange(c)
	if !ok {
		return
	}
	username := c.Query("username")
	dates, err := model.GetFlowQuotaData(startTimestamp, endTimestamp, username, 0, c.GetInt("role"))
	if err != nil {
		common.ApiError(c, err)
		return
	}
	coverage, ok := usageStatisticsCoverage(c, model.UsageStatisticsDashboard, startTimestamp, endTimestamp)
	if !ok {
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success":  true,
		"message":  "",
		"data":     dates,
		"coverage": coverage,
	})
	return
}

func GetUserFlowQuotaDates(c *gin.Context) {
	userId := c.GetInt("id")
	startTimestamp, endTimestamp, ok := parseFlowQuotaTimeRange(c)
	if !ok {
		return
	}
	if _, err := limitLogTimeRange(startTimestamp, endTimestamp); err != nil {
		common.ApiError(c, err)
		return
	}
	dates, err := model.GetFlowQuotaData(startTimestamp, endTimestamp, "", userId, common.RoleCommonUser)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	coverage, ok := usageStatisticsCoverage(c, model.UsageStatisticsDashboard, startTimestamp, endTimestamp)
	if !ok {
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success":  true,
		"message":  "",
		"data":     dates,
		"coverage": coverage,
	})
	return
}
