package controller

import (
	"net/http"
	"net/url"
	"strconv"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"

	"github.com/gin-gonic/gin"
)

// GetLogRequestContent is an administrator-only, uncached lookup. A reference
// must still belong to an existing usage log; a random ref is not
// authorization, and neither the list display id nor a query node is trusted.
func GetLogRequestContent(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if c.GetInt("role") < common.RoleAdminUser {
		c.Status(http.StatusForbidden)
		return
	}
	ref := c.Param("ref")
	if !model.ValidLogRequestContentRef(ref) {
		c.Status(http.StatusNotFound)
		return
	}
	detail, err := model.GetLogRequestDetail(c.Request.Context(), ref)
	if err != nil {
		// Unknown, malformed and cleaned-up refs produce the same empty 404.
		c.Status(http.StatusNotFound)
		return
	}
	common.ApiSuccess(c, detail)
}

// logMatchMode reads the text-match mode shared by the log list, the log
// export and the log statistics. Fuzzy (contains) is the default.
func logMatchMode(c *gin.Context) model.LogMatchMode {
	if c.Query("match_mode") == string(model.LogMatchExact) {
		return model.LogMatchExact
	}
	return model.LogMatchFuzzy
}

// logFilterFromQuery reads common-log filters for lists, statistics and export.
// For administrator endpoints it also validates the row scope and binds its
// user identity exclusively from the authenticated context.
func logFilterFromQuery(c *gin.Context, admin bool) (model.LogFilter, error) {
	logType, _ := strconv.Atoi(c.Query("type"))
	startTimestamp, _ := strconv.ParseInt(c.Query("start_timestamp"), 10, 64)
	endTimestamp, _ := strconv.ParseInt(c.Query("end_timestamp"), 10, 64)
	filter := model.LogFilter{
		Type:              logType,
		StartTimestamp:    startTimestamp,
		EndTimestamp:      endTimestamp,
		ModelName:         c.Query("model_name"),
		TokenName:         c.Query("token_name"),
		Group:             c.Query("group"),
		RequestId:         c.Query("request_id"),
		UpstreamRequestId: c.Query("upstream_request_id"),
		MatchMode:         logMatchMode(c),
	}
	if admin {
		filter.Username = c.Query("username")
		filter.Channel, _ = strconv.Atoi(c.Query("channel"))
		filter.UserScope = model.LogUserScopeAll
		query, err := url.ParseQuery(c.Request.URL.RawQuery)
		if err != nil {
			return model.LogFilter{}, common.NewMessage("Invalid parameters")
		}
		if scopes, provided := query["user_scope"]; provided {
			if len(scopes) != 1 {
				return model.LogFilter{}, common.NewMessage("Invalid parameters")
			}
			rawScope := scopes[0]
			switch model.LogUserScope(rawScope) {
			case model.LogUserScopeAll, model.LogUserScopeSelf, model.LogUserScopeOthers:
				filter.UserScope = model.LogUserScope(rawScope)
			default:
				return model.LogFilter{}, common.NewMessage("Invalid parameters")
			}
		}
		filter.ScopeUserId = c.GetInt("id")
		// Security audit outcome filter: administrator log list and export.
		// It combines with every user_scope (all, self, others); statistics
		// do not accept it.
		auditFilter, err := logAuditFilterQuery(c)
		if err != nil {
			return model.LogFilter{}, err
		}
		filter.AuditFilter = auditFilter
		filter.AuditVisible = auditFilter != model.LogAuditFilterNone
	}
	return filter, nil
}

// logAuditFilterQuery reads the optional audit_filter query parameter. A
// repeated parameter or an unknown value is refused instead of picking one.
func logAuditFilterQuery(c *gin.Context) (model.LogAuditFilter, error) {
	query := c.Request.URL.Query()
	values, provided := query["audit_filter"]
	if !provided || (len(values) == 1 && values[0] == "") {
		return model.LogAuditFilterNone, nil
	}
	if len(values) != 1 || !model.ValidLogAuditFilter(values[0]) || values[0] == "" {
		return model.LogAuditFilterNone, common.NewMessage("Invalid parameters")
	}
	return model.LogAuditFilter(values[0]), nil
}

// limitLogTimeRange returns the start of a log or dashboard search kept within
// the longest log time range. A missing start reaches back the whole range, and
// time after now does not count toward it.
func limitLogTimeRange(startTimestamp int64, endTimestamp int64) (int64, error) {
	maxRange := operation_setting.GetLogSetting().MaxRangeSeconds()
	end := common.GetTimestamp()
	if endTimestamp != 0 {
		end = min(end, endTimestamp)
	}
	if startTimestamp == 0 {
		return end - maxRange, nil
	}
	if end-startTimestamp > maxRange {
		return 0, common.NewMessage("The time range cannot exceed {{days}} days", map[string]any{"days": maxRange / (24 * 60 * 60)})
	}
	return startTimestamp, nil
}

func GetAllLogs(c *gin.Context) {
	pageInfo := common.GetPageQuery(c)
	filter, err := logFilterFromQuery(c, true)
	if err != nil {
		common.ApiErrorStatus(c, http.StatusBadRequest, err)
		return
	}
	logs, total, err := model.GetAllLogs(filter, pageInfo.GetStartIdx(), pageInfo.GetPageSize())
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if c.GetInt("role") < common.RoleRootUser {
		model.FormatAdminLogs(logs)
	} else {
		model.FormatRootLogs(logs)
	}
	pageInfo.SetTotal(int(total))
	pageInfo.SetItems(logs)
	common.ApiSuccess(c, pageInfo)
	return
}

func GetUserLogs(c *gin.Context) {
	pageInfo := common.GetPageQuery(c)
	filter, err := logFilterFromQuery(c, false)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if c.GetInt("role") < common.RoleAdminUser {
		startTimestamp, err := limitLogTimeRange(filter.StartTimestamp, filter.EndTimestamp)
		if err != nil {
			common.ApiError(c, err)
			return
		}
		filter.StartTimestamp = startTimestamp
	}
	logs, total, err := model.GetUserLogs(c.GetInt("id"), filter, pageInfo.GetStartIdx(), pageInfo.GetPageSize())
	if err != nil {
		common.ApiError(c, err)
		return
	}
	pageInfo.SetTotal(int(total))
	pageInfo.SetItems(logs)
	common.ApiSuccess(c, pageInfo)
	return
}

// ExportAllLogs streams every user's logs matching the search.
func ExportAllLogs(c *gin.Context) {
	exportLogs(c, true)
}

// ExportUserLogs streams the caller's own logs matching the search.
func ExportUserLogs(c *gin.Context) {
	if c.GetInt("role") < common.RoleAdminUser && !operation_setting.GetLogSetting().UserExportEnabled {
		common.ApiErrorT(c, "Log export is disabled")
		return
	}
	exportLogs(c, false)
}

// exportLogs writes one JSON log per line, newest first, and ends with an API
// response object: success with the log count, or the failure. Each user runs
// one export at a time, and every export stays within the longest log time
// range.
func exportLogs(c *gin.Context, all bool) {
	filter, err := logFilterFromQuery(c, all)
	if err != nil {
		if all {
			common.ApiErrorStatus(c, http.StatusBadRequest, err)
		} else {
			common.ApiError(c, err)
		}
		return
	}
	startTimestamp, err := limitLogTimeRange(filter.StartTimestamp, filter.EndTimestamp)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	filter.StartTimestamp = startTimestamp

	userId := c.GetInt("id")
	release, ok, err := service.AcquireLogExportLock(userId)
	if err != nil {
		common.SysError(common.LogText("failed to lock log export: %s", err.Error()))
		common.ApiErrorT(c, "Failed to export logs")
		return
	}
	if !ok {
		common.ApiErrorT(c, "Another log export is running. Try again after it finishes.")
		return
	}
	defer release()

	c.Header("Content-Type", "application/x-ndjson; charset=utf-8")
	c.Header("Cache-Control", "no-store")
	c.Header("X-Accel-Buffering", "no")
	c.Status(http.StatusOK)

	count := 0
	writeLog := func(log *model.Log) error {
		line, err := common.Marshal(log)
		if err != nil {
			return err
		}
		if _, err := c.Writer.Write(append(line, '\n')); err != nil {
			return err
		}
		count++
		return nil
	}
	ctx := c.Request.Context()
	if all {
		err = model.StreamAllLogs(ctx, filter, c.GetInt("role"), writeLog)
	} else {
		err = model.StreamUserLogs(ctx, userId, filter, writeLog)
	}
	if ctx.Err() != nil {
		return
	}
	// The status is already sent, so the result object becomes the last line.
	if err != nil {
		common.SysError(common.LogText("failed to export logs: %s", err.Error()))
		common.ApiErrorT(c, "Failed to export logs")
		return
	}
	common.ApiSuccess(c, gin.H{"count": count})
}

// Deprecated: SearchAllLogs 已废弃，前端未使用该接口。
func SearchAllLogs(c *gin.Context) {
	common.ApiErrorT(c, "This API is deprecated")
}

// Deprecated: SearchUserLogs 已废弃，前端未使用该接口。
func SearchUserLogs(c *gin.Context) {
	common.ApiErrorT(c, "This API is deprecated")
}

func GetLogByKey(c *gin.Context) {
	tokenId := c.GetInt("token_id")
	if tokenId == 0 {
		common.ApiErrorI18n(c, i18n.MsgTokenInvalid)
		return
	}
	logs, err := model.GetLogByTokenId(tokenId)
	if err != nil {
		c.JSON(200, gin.H{
			"success": false,
			"message": err.Error(),
		})
		return
	}
	c.JSON(200, gin.H{
		"success": true,
		"message": "",
		"data":    logs,
	})
}

// logRateSeriesRequested requires an explicit finite interval only when the
// caller opts into historical rates. Do not let permissive legacy timestamp
// parsing or the self-range default turn an invalid interval into lifetime bins.
func logRateSeriesRequested(c *gin.Context) (bool, error) {
	query, err := url.ParseQuery(c.Request.URL.RawQuery)
	if err != nil {
		return false, common.NewMessage("Invalid parameters")
	}
	values, present := query["include_rates"]
	if !present {
		return false, nil
	}
	if len(values) != 1 || (values[0] != "true" && values[0] != "false") {
		return false, common.NewMessage("Invalid parameters")
	}
	if values[0] == "false" {
		return false, nil
	}
	var bounds [2]int64
	for i, name := range []string{"start_timestamp", "end_timestamp"} {
		values := query[name]
		if len(values) != 1 {
			return false, common.NewMessage("Invalid parameters")
		}
		bounds[i], err = strconv.ParseInt(values[0], 10, 64)
		if err != nil || bounds[i] <= 0 {
			return false, common.NewMessage("Invalid parameters")
		}
	}
	if bounds[1] < bounds[0] {
		return false, common.NewMessage("Invalid parameters")
	}
	return true, nil
}

func GetLogsStat(c *gin.Context) {
	filter, err := logFilterFromQuery(c, true)
	if err != nil {
		common.ApiErrorStatus(c, http.StatusBadRequest, err)
		return
	}
	if filter.AuditFilter != model.LogAuditFilterNone {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("The audit filter is not available for log statistics"))
		return
	}
	includeRates, err := logRateSeriesRequested(c)
	if err != nil {
		common.ApiErrorStatus(c, http.StatusBadRequest, err)
		return
	}
	stat, err := model.SumUsedQuota(filter)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	data := logStatResponse(stat)
	if includeRates {
		series, err := model.ReadUsageEventRates(c.Request.Context(), filter)
		if err != nil {
			common.ApiError(c, err)
			return
		}
		data["rates"], data["bucket_seconds"] = series.Rates, series.BucketSeconds
	}
	coverage, ok := usageStatisticsCoverage(c, model.UsageStatisticsFacts, filter.StartTimestamp, filter.EndTimestamp)
	if !ok {
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success":  true,
		"message":  "",
		"data":     data,
		"coverage": coverage,
	})
	return
}

func GetLogsSelfStat(c *gin.Context) {
	filter, err := logFilterFromQuery(c, false)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	includeRates, err := logRateSeriesRequested(c)
	if err != nil {
		common.ApiErrorStatus(c, http.StatusBadRequest, err)
		return
	}
	filter.UserId = c.GetInt("id")
	if c.GetInt("role") < common.RoleAdminUser {
		var err error
		if filter.StartTimestamp, err = limitLogTimeRange(filter.StartTimestamp, filter.EndTimestamp); err != nil {
			common.ApiError(c, err)
			return
		}
	}
	stat, err := model.SumUsedQuota(filter)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	data := logStatResponse(stat)
	if includeRates {
		series, err := model.ReadUsageEventRates(c.Request.Context(), filter)
		if err != nil {
			common.ApiError(c, err)
			return
		}
		data["rates"], data["bucket_seconds"] = series.Rates, series.BucketSeconds
	}
	coverage, ok := usageStatisticsCoverage(c, model.UsageStatisticsFacts, filter.StartTimestamp, filter.EndTimestamp)
	if !ok {
		return
	}
	c.JSON(200, gin.H{
		"success":  true,
		"message":  "",
		"data":     data,
		"coverage": coverage,
	})
	return
}

// logStatResponse shapes the usage-log summary cards.
func logStatResponse(stat model.Stat) gin.H {
	data := gin.H{
		"quota":             stat.Quota,
		"rpm":               stat.Rpm,
		"tpm":               stat.Tpm,
		"cache_read_tokens": stat.CacheReadTokens,
		"input_tokens":      stat.InputTokens,
	}
	if stat.CacheUsageUnknown {
		data["cache_read_tokens"], data["input_tokens"] = nil, nil
	}
	return data
}
