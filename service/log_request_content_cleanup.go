package service

import (
	"context"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/operation_setting"
)

const (
	logRequestContentCleanupInterval = 10 * time.Minute
	logRequestContentCleanupTimeout  = 5 * time.Minute
	logRequestContentCleanupBatch    = 100
)

// StartLogRequestContentCleanup reclaims original request bodies whose usage
// logs and active asynchronous tasks are all gone. It also covers bodies
// orphaned by a failed cross-store write and the native ClickHouse log TTL,
// which cannot delete the payload table on its own. Only the master instance
// sweeps; every other node still triggers a bounded sweep when it deletes logs.
func StartLogRequestContentCleanup() {
	if !common.IsMasterNode {
		return
	}
	go func() {
		cleanupLogRequestContent()
		ticker := time.NewTicker(logRequestContentCleanupInterval)
		defer ticker.Stop()
		for range ticker.C {
			cleanupLogRequestContent()
		}
	}()
}

func cleanupLogRequestContent() {
	if !common.IsMasterNode {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), logRequestContentCleanupTimeout)
	defer cancel()
	// Resolve abandoned cross-store operations before reclaiming anything; an
	// uncertain operation stays protected instead of being guessed complete.
	if err := model.RecoverLogRequestContentOperations(ctx, logRequestContentCleanupBatch); err != nil {
		common.SysError(common.LogText("failed to recover original request content operations: %s", err.Error()))
	}
	_, contentDays := operation_setting.LogRetentionDays()
	if common.IsMasterNode && contentDays > 0 {
		cutoff := common.GetTimestamp() - int64(contentDays)*86400
		if err := model.ExpireLogRequestDetails(ctx, cutoff, logRequestContentCleanupBatch); err != nil {
			common.SysError(common.LogText("failed to reclaim original request content: %s", err.Error()))
		}
	}
	if err := model.CleanupLogRequestDetails(ctx, common.GetTimestamp(), logRequestContentCleanupBatch); err != nil {
		common.SysError(common.LogText("failed to reclaim original request content: %s", err.Error()))
	}
	if err := model.MaintainConfiguredLogRequestCapacity(ctx, common.GetTimestamp(), logRequestContentCleanupBatch); err != nil {
		common.SysError(common.LogText("failed to maintain original request content capacity: %s", err.Error()))
	}
	if err := model.CollectOrphanRequestContentBlobs(ctx, common.GetTimestamp(), logRequestContentCleanupBatch); err != nil {
		common.SysError(common.LogText("failed to reclaim orphan original request chunks: %s", err.Error()))
	}
}
