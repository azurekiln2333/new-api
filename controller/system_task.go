package controller

import (
	"bytes"
	"io"
	"net/http"
	"net/url"
	"strconv"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"

	"github.com/gin-gonic/gin"
)

func CreateLogCleanupSystemTask(c *gin.Context) {
	targetTimestamp, _ := strconv.ParseInt(c.Query("target_timestamp"), 10, 64)
	if targetTimestamp == 0 {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": "target timestamp is required",
		})
		return
	}

	task, err := service.StartLogCleanupTask(targetTimestamp)
	if err != nil {
		common.ApiError(c, err)
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    task.ToResponse(),
	})
}

func CreateUsageEventArchiveSystemTask(c *gin.Context) {
	targetTimestamp, _ := strconv.ParseInt(c.Query("target_timestamp"), 10, 64)
	var target *int64
	if targetTimestamp > 0 {
		target = &targetTimestamp
	}
	task, err := service.StartUsageEventArchiveTask(target)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    task.ToResponse(),
	})
}

func CreateLegacyAckCleanupSystemTask(c *gin.Context) {
	task, err := model.CreateSystemTask(service.SystemTaskTypeLegacyAckCleanup, service.LegacyAckCleanupPayload{BatchSize: 500}, service.LegacyAckCleanupState{})
	if err != nil {
		common.ApiError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    task.ToResponse(),
	})
}

// GetUsageEventRetentionStats returns retained facts, oldest fact timestamp,
// archive rows, legacy acknowledgement counts and the active retention
// settings for the admin storage view.
func GetUsageEventRetentionStats(c *gin.Context) {
	stats, err := model.GetUsageEventRetentionStats(c.Request.Context())
	if err != nil {
		common.ApiError(c, err)
		return
	}
	days, batch := operation_setting.UsageEventRetention()
	staleAcks, err := model.CountStaleLegacyAcknowledgements(c.Request.Context())
	if err != nil {
		common.ApiError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data": gin.H{
			"retained_events":               stats.RetainedEvents,
			"oldest_occurred_at":            stats.OldestAt,
			"archive_rows":                  stats.ArchiveRows,
			"legacy_acknowledgements":       stats.LegacyAcks,
			"stale_legacy_acknowledgements": staleAcks,
			"retention_days":                days,
			"cleanup_batch":                 batch,
			"archive_boundary":              model.UsageArchiveBoundary(common.GetTimestamp()),
		},
	})
}

func CreateUsageStatisticsVerificationSystemTask(c *gin.Context) {
	query, err := url.ParseQuery(c.Request.URL.RawQuery)
	if err != nil {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid parameters"))
		return
	}
	var target *int64
	if values, present := query["target_timestamp"]; present {
		if len(values) != 1 {
			common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid parameters"))
			return
		}
		value, err := strconv.ParseInt(values[0], 10, 64)
		if err != nil || value <= 0 {
			common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid parameters"))
			return
		}
		target = &value
	}
	if c.Request.Body != nil {
		body, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, 1024))
		if err != nil {
			common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid parameters"))
			return
		}
		if len(bytes.TrimSpace(body)) > 0 {
			var fields map[string]common.RawMessage
			if common.Unmarshal(body, &fields) != nil || fields == nil || len(fields) > 1 {
				common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid parameters"))
				return
			}
			if raw, present := fields["target_timestamp"]; present {
				var value int64
				if target != nil || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) || common.Unmarshal(raw, &value) != nil || value <= 0 {
					common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid parameters"))
					return
				}
				target = &value
			} else if len(fields) != 0 {
				common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid parameters"))
				return
			}
		}
	}
	if c.Request.Context().Err() != nil {
		common.ApiErrorStatus(c, http.StatusRequestTimeout, common.NewMessage("Request cancelled"))
		return
	}
	task, err := service.StartUsageStatisticsVerificationTask(target)
	if err != nil {
		common.ApiErrorT(c, "Failed to create system task")
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    task.ToResponse(),
	})
}

func GetCurrentSystemTask(c *gin.Context) {
	taskType := c.Query("type")
	if taskType == "" {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": "type is required",
		})
		return
	}

	task, err := model.GetActiveSystemTask(taskType)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if task == nil {
		c.JSON(http.StatusOK, gin.H{
			"success": true,
			"message": "",
			"data":    nil,
		})
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    task.ToResponse(),
	})
}

func ListSystemTasks(c *gin.Context) {
	var query struct {
		model.SystemTaskFilter
		Offset int `form:"offset" binding:"gte=0"`
		Limit  int `form:"limit"`
	}
	if err := c.ShouldBindQuery(&query); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "invalid system task filters"})
		return
	}

	tasks, total, err := model.ListSystemTasks(query.SystemTaskFilter, query.Offset, query.Limit)
	if err != nil {
		common.ApiError(c, err)
		return
	}

	responses := make([]model.SystemTaskResponse, 0, len(tasks))
	for _, task := range tasks {
		responses = append(responses, task.ToResponse())
	}

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    responses,
		"total":   total,
	})
}

func DeleteSystemTaskHistory(c *gin.Context) {
	var filter model.SystemTaskFilter
	if err := c.ShouldBindQuery(&filter); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "invalid system task filters"})
		return
	}
	deleted, err := model.DeleteSystemTaskHistory(filter)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    gin.H{"deleted_count": deleted},
	})
}

func GetSystemTask(c *gin.Context) {
	taskID := c.Param("task_id")
	if taskID == "" {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": "task id is required",
		})
		return
	}

	task, err := model.GetSystemTaskByTaskID(taskID)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if task == nil {
		c.JSON(http.StatusNotFound, gin.H{
			"success": false,
			"message": "task not found",
		})
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    task.ToResponse(),
	})
}
