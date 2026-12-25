package controller

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
)

// GetLogStorageSummary is registered only in the root settings route group.
// Environment flags describe this serving node, not another node's process.
func GetLogStorageSummary(c *gin.Context) {
	enabled, maxBytes, enabledOverride, maxBytesOverride := common.RequestContentCaptureSettings()
	retentionDays, cleanupBatch := operation_setting.UsageEventRetention()
	retention := gin.H{
		"retention_days":                retentionDays,
		"cleanup_batch":                 cleanupBatch,
		"stale_legacy_acknowledgements": int64(0),
		"archive_boundary":              model.UsageArchiveBoundary(common.GetTimestamp()),
	}
	if stats, err := model.GetUsageEventRetentionStats(c.Request.Context()); err == nil {
		retention["retained_events"] = stats.RetainedEvents
		retention["oldest_occurred_at"] = stats.OldestAt
		retention["archive_rows"] = stats.ArchiveRows
		retention["legacy_acknowledgements"] = stats.LegacyAcks
		retention["raw_boundary"] = stats.RawBoundary
		if stale, staleErr := model.CountStaleLegacyAcknowledgements(c.Request.Context()); staleErr == nil {
			retention["stale_legacy_acknowledgements"] = stale
		}
	}
	common.ApiSuccess(c, gin.H{
		"tables":                     model.GetLogStorageTables(c.Request.Context()),
		"capture_enabled":            enabled,
		"capture_max_bytes":          maxBytes,
		"capture_enabled_override":   enabledOverride,
		"capture_max_bytes_override": maxBytesOverride,
		"request_content_capacity":   model.GetLogRequestCapacityStatus(),
		"total_capacity":             model.GetLogTotalCapacityStatus(),
		"usage_event_retention":      retention,
	})
}
