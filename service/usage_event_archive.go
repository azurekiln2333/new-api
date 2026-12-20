package service

import (
	"context"
	"errors"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/operation_setting"
)

const (
	SystemTaskTypeUsageEventArchive = "usage_event_archive"
	SystemTaskTypeLegacyAckCleanup  = "legacy_acknowledgement_cleanup"
	usageEventArchiveMaxBatch       = 2000
	usageEventArchiveMaxRounds      = 500
	legacyAckCleanupMaxBatch        = 2000
)

// usageEventArchiveHandler moves applied usage_events facts older than the
// configured retention window into usage_event_archive_hours and deletes only
// those raw rows, one short transaction per batch. Retention is opt-in
// (days > 0); zero keeps every raw fact. A crash or lease loss resumes from
// the oldest remaining rows on the next scheduled pass because the work is
// idempotent and ordered by id.
type usageEventArchiveHandler struct{}

func (usageEventArchiveHandler) Type() string { return SystemTaskTypeUsageEventArchive }
func (usageEventArchiveHandler) Enabled() bool {
	days, _ := operation_setting.UsageEventRetention()
	return common.IsMasterNode && days > 0
}
func (usageEventArchiveHandler) Interval() time.Duration { return 24 * time.Hour }
func (usageEventArchiveHandler) NewPayload() any {
	boundary := model.UsageArchiveBoundary(common.GetTimestamp())
	_, batch := operation_setting.UsageEventRetention()
	if boundary <= 0 {
		return UsageEventArchivePayload{}
	}
	return UsageEventArchivePayload{TargetTimestamp: boundary, BatchSize: batch, Scheduled: true}
}

func (usageEventArchiveHandler) Run(ctx context.Context, task *model.SystemTask, runnerID string) {
	runUsageEventArchiveTask(ctx, task, runnerID)
}

// legacyAckCleanupHandler removes usage_legacy_acknowledgements rows whose
// backing quota_data row is already deleted. Live acknowledgements and the
// covered-hour table usage_legacy_hours are untouched.
type legacyAckCleanupHandler struct{}

func (legacyAckCleanupHandler) Type() string            { return SystemTaskTypeLegacyAckCleanup }
func (legacyAckCleanupHandler) Enabled() bool           { return common.IsMasterNode }
func (legacyAckCleanupHandler) Interval() time.Duration { return 24 * time.Hour }
func (legacyAckCleanupHandler) NewPayload() any {
	return LegacyAckCleanupPayload{BatchSize: 500, Scheduled: true}
}

func (legacyAckCleanupHandler) Run(ctx context.Context, task *model.SystemTask, runnerID string) {
	runLegacyAckCleanupTask(ctx, task, runnerID)
}

type LegacyAckCleanupPayload struct {
	BatchSize int  `json:"batch_size"`
	Scheduled bool `json:"scheduled,omitempty"`
}

type LegacyAckCleanupState struct {
	Deleted int64 `json:"deleted"`
}

type LegacyAckCleanupResult struct {
	Deleted int64 `json:"deleted"`
}

type UsageEventArchivePayload struct {
	// TargetTimestamp is the exclusive hour-aligned boundary: facts older than
	// it are archived into usage_event_archive_hours and removed from
	// usage_events.
	TargetTimestamp int64 `json:"target_timestamp"`
	BatchSize       int   `json:"batch_size"`
	Scheduled       bool  `json:"scheduled,omitempty"`
}

type UsageEventArchiveState struct {
	Processed int64 `json:"processed"`
	Archived  int64 `json:"archived"`
	Boundary  int64 `json:"boundary"`
	Batch     int   `json:"batch"`
}

type UsageEventArchiveResult struct {
	Archived int64 `json:"archived"`
}

func init() {
	RegisterSystemTaskHandler(usageEventArchiveHandler{})
	RegisterSystemTaskHandler(legacyAckCleanupHandler{})
}

// StartUsageEventArchiveTask enqueues an archiving run. A nil target uses the
// configured retention window; a positive target archives facts older than
// that timestamp (hour-aligned). Zero days without an explicit target is
// refused because there is nothing to archive.
func StartUsageEventArchiveTask(targetTimestamp *int64) (*model.SystemTask, error) {
	target := int64(0)
	if targetTimestamp != nil {
		target = *targetTimestamp
	}
	if target <= 0 {
		target = model.UsageArchiveBoundary(common.GetTimestamp())
		if target <= 0 {
			return nil, errors.New("usage event retention is disabled")
		}
	}
	target -= target % 3600
	_, batch := operation_setting.UsageEventRetention()
	if batch <= 0 || batch > usageEventArchiveMaxBatch {
		batch = 500
	}
	return model.CreateSystemTask(SystemTaskTypeUsageEventArchive, UsageEventArchivePayload{TargetTimestamp: target, BatchSize: batch}, UsageEventArchiveState{Batch: batch})
}

func runUsageEventArchiveTask(ctx context.Context, task *model.SystemTask, runnerID string) {
	payload := UsageEventArchivePayload{}
	if err := task.DecodePayload(&payload); err != nil {
		failSystemTask(task, runnerID, err)
		return
	}
	state := UsageEventArchiveState{}
	if err := task.DecodeState(&state); err != nil {
		failSystemTask(task, runnerID, err)
		return
	}
	batch := payload.BatchSize
	if batch <= 0 || batch > usageEventArchiveMaxBatch {
		batch = 500
	}
	state.Batch = batch
	for range usageEventArchiveMaxRounds {
		if err := ctx.Err(); err != nil {
			failSystemTask(task, runnerID, err)
			return
		}
		boundary := payload.TargetTimestamp
		if payload.Scheduled {
			days, configuredBatch := operation_setting.UsageEventRetention()
			if days <= 0 || !common.IsMasterNode {
				break
			}
			// The retention window moves while the task runs; re-read it and
			// never archive newer than the current window allows.
			boundary = min(boundary, model.UsageArchiveBoundary(common.GetTimestamp()))
			if configuredBatch > 0 && configuredBatch <= usageEventArchiveMaxBatch {
				batch = configuredBatch
				state.Batch = batch
			}
		}
		if boundary <= 0 {
			break
		}
		archived, nextBoundary, err := model.ArchiveUsageEventRetentionBatch(ctx, boundary, batch)
		if err != nil {
			failSystemTask(task, runnerID, err)
			return
		}
		state.Boundary = nextBoundary
		if archived == 0 {
			// The boundary can still advance over empty hours (nextBoundary
			// grows) without archiving rows; stop when it did not move.
			break
		}
		state.Processed += archived
		state.Archived += archived
		if err := model.UpdateSystemTaskState(task.TaskID, runnerID, state); err != nil {
			logSystemTaskLockError(ctx, task, err)
			return
		}
		if nextBoundary >= boundary {
			break
		}
	}
	if err := model.FinishSystemTask(task.TaskID, runnerID, model.SystemTaskStatusSucceeded, UsageEventArchiveResult{Archived: state.Archived}, ""); err != nil {
		logSystemTaskLockError(ctx, task, err)
	}
}

func runLegacyAckCleanupTask(ctx context.Context, task *model.SystemTask, runnerID string) {
	payload := LegacyAckCleanupPayload{}
	if err := task.DecodePayload(&payload); err != nil {
		failSystemTask(task, runnerID, err)
		return
	}
	state := LegacyAckCleanupState{}
	if err := task.DecodeState(&state); err != nil {
		failSystemTask(task, runnerID, err)
		return
	}
	batch := payload.BatchSize
	if batch <= 0 || batch > legacyAckCleanupMaxBatch {
		batch = 500
	}
	for range usageEventArchiveMaxRounds {
		if err := ctx.Err(); err != nil {
			failSystemTask(task, runnerID, err)
			return
		}
		deleted, err := model.DeleteStaleLegacyAcknowledgementsBatch(ctx, batch)
		if err != nil {
			failSystemTask(task, runnerID, err)
			return
		}
		if deleted == 0 {
			break
		}
		state.Deleted += deleted
		if err := model.UpdateSystemTaskState(task.TaskID, runnerID, state); err != nil {
			logSystemTaskLockError(ctx, task, err)
			return
		}
	}
	if err := model.FinishSystemTask(task.TaskID, runnerID, model.SystemTaskStatusSucceeded, LegacyAckCleanupResult{Deleted: state.Deleted}, ""); err != nil {
		logSystemTaskLockError(ctx, task, err)
	}
}
