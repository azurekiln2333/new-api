package service

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/operation_setting"

	"github.com/bytedance/gopkg/util/gopool"
)

const (
	// systemTaskRunnerIdleInterval is the fallback poll interval used to pick up
	// tasks created on other nodes and mark expired leases failed.
	systemTaskRunnerIdleInterval = 15 * time.Second
	systemTaskLockTTL            = 60 * time.Second
	logCleanupBatchSize          = 100

	// systemTaskSchedulerInterval throttles how often the scheduler/stale-lock
	// pass runs, independent of how often the runner wakes to claim tasks.
	systemTaskSchedulerInterval = 15 * time.Second
	systemTaskStaleLockInterval = 30 * time.Second
)

// SystemTaskHandler executes a claimed task of a specific type. Run owns the
// task lifecycle from claim to terminal state: it MUST call
// model.FinishSystemTask (succeeded/failed) before returning and MUST honor
// ctx cancellation, which the runner triggers if the per-type lock is lost.
type SystemTaskHandler interface {
	Type() string
	Run(ctx context.Context, task *model.SystemTask, runnerID string)
}

// ScheduledSystemTaskHandler is a SystemTaskHandler that the scheduler also
// creates periodically when enabled and the configured interval has elapsed
// since the last run.
type ScheduledSystemTaskHandler interface {
	SystemTaskHandler
	Enabled() bool
	Interval() time.Duration
	NewPayload() any
}

var (
	systemTaskHandlersMu sync.RWMutex
	systemTaskHandlers   = map[string]SystemTaskHandler{}
)

// RegisterSystemTaskHandler registers a handler keyed by its Type(). It must be
// called before StartSystemTaskRunner (or any time, since the runner snapshots
// the registry every pass). Re-registering a type replaces the previous handler.
func RegisterSystemTaskHandler(h SystemTaskHandler) {
	if h == nil {
		return
	}
	systemTaskHandlersMu.Lock()
	defer systemTaskHandlersMu.Unlock()
	systemTaskHandlers[h.Type()] = h
}

func registeredSystemTaskHandlers() []SystemTaskHandler {
	systemTaskHandlersMu.RLock()
	defer systemTaskHandlersMu.RUnlock()
	handlers := make([]SystemTaskHandler, 0, len(systemTaskHandlers))
	for _, h := range systemTaskHandlers {
		handlers = append(handlers, h)
	}
	return handlers
}

// logCleanupHandler shares one leased task type for manual and scheduled
// cleanup. Retention is opt-in; zero never schedules historical deletion.
type logCleanupHandler struct{}

func (logCleanupHandler) Type() string { return model.SystemTaskTypeLogCleanup }
func (logCleanupHandler) Enabled() bool {
	days, _ := operation_setting.LogRetentionDays()
	return common.IsMasterNode && (days > 0 || operation_setting.AuditRetentionDays() > 0)
}
func (logCleanupHandler) Interval() time.Duration { return 24 * time.Hour }
func (logCleanupHandler) NewPayload() any {
	days, _ := operation_setting.LogRetentionDays()
	return LogCleanupPayload{TargetTimestamp: logRetentionCutoff(days), BatchSize: logCleanupBatchSize, Scheduled: true}
}

func logRetentionCutoff(days int) int64 {
	return max(common.GetTimestamp()-int64(days)*86400, 1)
}

func (logCleanupHandler) Run(ctx context.Context, task *model.SystemTask, runnerID string) {
	runLogCleanupTask(ctx, task, runnerID)
}

const usageStatisticsVerificationFinishTimeout = 5 * time.Second

type usageStatisticsVerifyHandler struct{}

func (usageStatisticsVerifyHandler) Type() string { return model.SystemTaskTypeUsageStatisticsVerify }

func (usageStatisticsVerifyHandler) Run(ctx context.Context, task *model.SystemTask, runnerID string) {
	payload := UsageStatisticsVerifyPayload{}
	result := model.UsageStatisticsVerificationResult{
		UsageStatisticsVerificationState: model.UsageStatisticsVerificationState{SourceKind: "unknown"},
		FullHistoryCoverage:              model.UsageCoverageUnknown,
	}
	decodeErr := task.DecodePayload(&payload)
	if decodeErr != nil || (payload.TargetTimestamp != nil && *payload.TargetTimestamp <= 0) {
		result.ReasonCode = model.UsageStatisticsVerificationInvalidTarget
	} else {
		var verifyErr error
		result, verifyErr = model.VerifyRetainedUsageLogs(ctx, payload.TargetTimestamp, func(state model.UsageStatisticsVerificationState) error {
			return model.UpdateSystemTaskStateWithContext(ctx, task.TaskID, runnerID, state)
		})
		if verifyErr != nil {
			// Never retain raw database errors, SQL or source metadata in task
			// history. The fixed reason is enough to report an unsuccessful run.
			logger.LogWarn(ctx, common.LogText("system task %s failed: %v", task.TaskID, result.ReasonCode))
		}
	}
	status, message := model.SystemTaskStatusSucceeded, ""
	switch result.ReasonCode {
	case model.UsageStatisticsVerificationInvalidTarget, model.UsageStatisticsVerificationQueryFailed,
		model.UsageStatisticsVerificationCancelled, model.UsageStatisticsVerificationStateUpdateFailed:
		status, message = model.SystemTaskStatusFailed, string(result.ReasonCode)
	}
	// A cancelled scan may still record failure while it owns the lease. One
	// detached, bounded context covers the final state, finish and lock release;
	// it does not bypass the existing ownership or lease-expiration predicates.
	finishCtx, cancelFinish := context.WithTimeout(context.WithoutCancel(ctx), usageStatisticsVerificationFinishTimeout)
	defer cancelFinish()
	if err := model.UpdateSystemTaskStateWithContext(finishCtx, task.TaskID, runnerID, result.UsageStatisticsVerificationState); err != nil {
		logSystemTaskLockError(ctx, task, err)
		result.SnapshotVerified = false
		result.ReasonCode = model.UsageStatisticsVerificationStateUpdateFailed
		status, message = model.SystemTaskStatusFailed, string(result.ReasonCode)
	}
	if ctx.Err() != nil {
		result.SnapshotVerified = false
		result.ReasonCode = model.UsageStatisticsVerificationCancelled
		status, message = model.SystemTaskStatusFailed, string(result.ReasonCode)
	}
	if err := model.FinishSystemTaskWithContext(finishCtx, task.TaskID, runnerID, status, result, message); err != nil {
		logSystemTaskLockError(ctx, task, err)
	}
}

func init() {
	RegisterSystemTaskHandler(instanceDNSHandler{})
	RegisterSystemTaskHandler(logCleanupHandler{})
	RegisterSystemTaskHandler(usageStatisticsVerifyHandler{})
	RegisterSystemTaskHandler(fingerprintBankUpdateHandler{})
}

type UsageStatisticsVerifyPayload struct {
	TargetTimestamp *int64 `json:"target_timestamp,omitempty"`
}

// StartUsageStatisticsVerificationTask only enqueues persisted work. It never
// counts or scans retained logs on the HTTP request's critical path.
func StartUsageStatisticsVerificationTask(targetTimestamp *int64) (*model.SystemTask, error) {
	payload := UsageStatisticsVerifyPayload{}
	if targetTimestamp != nil {
		target := *targetTimestamp
		if target <= 0 {
			return nil, model.ErrUsageEventInvalid
		}
		payload.TargetTimestamp = &target
	}
	active, err := model.GetActiveSystemTask(model.SystemTaskTypeUsageStatisticsVerify)
	if err != nil || active != nil {
		return active, err
	}
	state := model.UsageStatisticsVerificationState{SourceKind: "unknown", TargetTimestamp: payload.TargetTimestamp}
	task, err := model.CreateSystemTask(model.SystemTaskTypeUsageStatisticsVerify, payload, state)
	if err != nil {
		active, activeErr := model.GetActiveSystemTask(model.SystemTaskTypeUsageStatisticsVerify)
		if activeErr == nil && active != nil {
			return active, nil
		}
		return nil, err
	}
	notifySystemTaskRunner()
	return task, nil
}

type LogCleanupPayload struct {
	TargetTimestamp int64 `json:"target_timestamp"`
	BatchSize       int   `json:"batch_size"`
	Scheduled       bool  `json:"scheduled,omitempty"`
}

type LogCleanupState struct {
	Total     int64 `json:"total"`
	Processed int64 `json:"processed"`
	Progress  int   `json:"progress"`
	Remaining int64 `json:"remaining"`
}

type LogCleanupResult struct {
	DeletedCount int64 `json:"deleted_count"`
}

var (
	systemTaskRunnerOnce sync.Once
	// systemTaskWakeup signals the runner to check for runnable tasks
	// immediately instead of waiting for the idle poll. Buffered so a signal
	// raised while the runner is busy is not lost and is handled on the next loop.
	systemTaskWakeup = make(chan struct{}, 1)
)

// notifySystemTaskRunner wakes the runner without blocking. If a wakeup is
// already pending it is a no-op, which is fine since one pass drains all work.
func notifySystemTaskRunner() {
	select {
	case systemTaskWakeup <- struct{}{}:
	default:
	}
}

// StartSystemTaskRunner starts the periodic system task loop. Callers on a
// slave node get the cheap ring-purge loop only, so per-process system logs
// still expire by retention even without master-only tasks.
func StartSystemTaskRunner() {
	systemTaskRunnerOnce.Do(func() {
		if !common.IsMasterNode {
			gopool.Go(func() {
				ticker := time.NewTicker(10 * time.Minute)
				defer ticker.Stop()
				for range ticker.C {
					runBackgroundRingPurge()
				}
			})
			return
		}

		runnerID := fmt.Sprintf("%s-%s", common.NodeName, common.GetRandomString(8))
		gopool.Go(func() {
			logger.LogInfo(context.Background(), common.LogText("system task runner started: runner=%s idle_interval=%s", runnerID, systemTaskRunnerIdleInterval))

			ticker := time.NewTicker(systemTaskRunnerIdleInterval)
			defer ticker.Stop()

			var lastScheduler time.Time
			var lastStaleLockCleanup time.Time
			runPass := func() {
				// The scheduler/stale-lock pass is throttled independently of the
				// claim pass: wakeups (e.g. a manual log cleanup) should claim
				// immediately without re-running the scheduler every time.
				now := time.Now()
				if now.Sub(lastStaleLockCleanup) >= systemTaskStaleLockInterval {
					lastStaleLockCleanup = now
					if err := model.ExpireStaleSystemTaskLocks(common.GetTimestamp()); err != nil {
						logger.LogWarn(context.Background(), common.LogText("system task stale lock cleanup failed: %v", err))
					}
				}
				if now.Sub(lastScheduler) >= systemTaskSchedulerInterval {
					lastScheduler = now
					runSystemTaskScheduler()
				}
				runSystemTaskClaimPass(runnerID)
				runPeriodicSystemTaskCallbacks()
				finishAppliedSyncTasks()
			}

			runPass()
			for {
				select {
				case <-ticker.C:
				case <-systemTaskWakeup:
				}
				runPass()
			}
		})
	})
}

func StartLogCleanupTask(targetTimestamp int64) (*model.SystemTask, error) {
	if targetTimestamp <= 0 {
		return nil, errors.New("target timestamp is required")
	}

	activeTask, err := model.GetActiveSystemTask(model.SystemTaskTypeLogCleanup)
	if err != nil {
		return nil, err
	}
	if activeTask != nil {
		return activeTask, nil
	}

	payload := LogCleanupPayload{
		TargetTimestamp: targetTimestamp,
		BatchSize:       logCleanupBatchSize,
	}
	state := LogCleanupState{}
	task, err := model.CreateSystemTask(model.SystemTaskTypeLogCleanup, payload, state)
	if err != nil {
		activeTask, activeErr := model.GetActiveSystemTask(model.SystemTaskTypeLogCleanup)
		if activeErr == nil && activeTask != nil {
			return activeTask, nil
		}
		return nil, err
	}
	notifySystemTaskRunner()
	return task, nil
}

// EnqueueSystemTask creates an on-demand task of the given type. The returned
// bool is true only when a new pending row was created; false means an active
// task of the same type already exists and was returned.
func EnqueueSystemTask(taskType string, payload any) (*model.SystemTask, bool, error) {
	activeTask, err := model.GetActiveSystemTask(taskType)
	if err != nil {
		return nil, false, err
	}
	if activeTask != nil {
		return activeTask, false, nil
	}

	task, err := model.CreateSystemTask(taskType, payload, nil)
	if err != nil {
		activeTask, activeErr := model.GetActiveSystemTask(taskType)
		if activeErr == nil && activeTask != nil {
			return activeTask, false, nil
		}
		return nil, false, err
	}
	notifySystemTaskRunner()
	return task, true, nil
}

// runSystemTaskClaimPass tries to claim one pending task per registered type
// and dispatches each claimed task in its own goroutine so a long-running
// handler (e.g. channel test) never blocks another type (e.g. log cleanup).
func runSystemTaskClaimPass(runnerID string) {
	handlers := registeredSystemTaskHandlers()
	taskTypes := make([]string, 0, len(handlers))
	for _, handler := range handlers {
		taskTypes = append(taskTypes, handler.Type())
	}
	pendingTasks, err := model.FindEarliestPendingSystemTasks(taskTypes)
	if err != nil {
		logger.LogWarn(context.Background(), common.LogText("system task runner query failed: %v", err))
		return
	}
	for _, handler := range handlers {
		task := pendingTasks[handler.Type()]
		if task == nil {
			continue
		}
		claimedTask, claimed, err := model.ClaimSystemTask(task.ID, handler.Type(), runnerID, systemTaskLockUntil())
		if err != nil {
			logger.LogWarn(context.Background(), common.LogText("system task claim failed: %v", err))
			continue
		}
		if !claimed {
			continue
		}
		dispatchHandler := handler
		dispatchTask := claimedTask
		gopool.Go(func() {
			runWithLeaseHeartbeat(dispatchTask, runnerID, func(ctx context.Context) {
				dispatchHandler.Run(ctx, dispatchTask, runnerID)
			})
		})
	}
}

// runSystemTaskScheduler creates a new task row for each enabled scheduled
// handler whose interval has elapsed since its last run and that has no active
// row. The task active_key unique index deduplicates concurrent creation while
// the per-type lock guarantees only one runner executes the task.
func runSystemTaskScheduler() {
	now := common.GetTimestamp()
	handlers := registeredSystemTaskHandlers()
	scheduledHandlers := make([]ScheduledSystemTaskHandler, 0, len(handlers))
	taskTypes := make([]string, 0, len(handlers))
	for _, handler := range handlers {
		scheduled, ok := handler.(ScheduledSystemTaskHandler)
		if !ok || !scheduled.Enabled() {
			continue
		}
		scheduledHandlers = append(scheduledHandlers, scheduled)
		taskTypes = append(taskTypes, scheduled.Type())
	}
	latestTasks, err := model.GetLatestSystemTasks(taskTypes)
	if err != nil {
		logger.LogWarn(context.Background(), common.LogText("system task scheduler query failed: %v", err))
		return
	}
	for _, scheduled := range scheduledHandlers {
		latest := latestTasks[scheduled.Type()]
		if latest != nil {
			if latest.Status == model.SystemTaskStatusPending || latest.Status == model.SystemTaskStatusRunning {
				continue // an active row already exists
			}
			if now-latest.UpdatedAt < int64(scheduled.Interval().Seconds()) {
				continue // not due yet
			}
		}
		if _, err := model.CreateSystemTask(scheduled.Type(), scheduled.NewPayload(), nil); err != nil {
			activeTask, activeErr := model.GetActiveSystemTask(scheduled.Type())
			if activeErr == nil && activeTask != nil {
				continue
			}
			if activeErr != nil {
				logger.LogWarn(context.Background(), common.LogText("system task scheduler active lookup failed: type=%s err=%v", scheduled.Type(), activeErr))
			}
			logger.LogWarn(context.Background(), common.LogText("system task scheduler create failed: type=%s err=%v", scheduled.Type(), err))
			continue
		}
	}
}

// PeriodicSystemTaskCallback is a lightweight master-node pass that shares the
// system task runner loop instead of creating a task row per run. Ops alert
// evaluation and notification dispatch use it so they fire every scheduler
// tick without touching the relay request path or piling up task history.
type PeriodicSystemTaskCallback struct {
	Name     string
	Enabled  func() bool
	Interval time.Duration
	Run      func(ctx context.Context)
}

var (
	periodicSystemTaskCallbacksMu sync.Mutex
	periodicSystemTaskCallbacks   []PeriodicSystemTaskCallback
	periodicSystemTaskLastRun     = map[string]time.Time{}
	// periodicSystemTaskInFlight tracks callbacks currently running in their
	// own goroutine so at most one instance per callback name is in flight.
	periodicSystemTaskInFlight = map[string]bool{}
)

// periodicSystemTaskMaxInFlight bounds concurrent periodic callbacks across
// all names so a stuck callback set cannot grow without limit.
const periodicSystemTaskMaxInFlight = 8

// RegisterPeriodicSystemTaskCallback registers one master-node periodic pass.
func RegisterPeriodicSystemTaskCallback(callback PeriodicSystemTaskCallback) {
	if callback.Name == "" || callback.Run == nil || callback.Interval <= 0 {
		return
	}
	periodicSystemTaskCallbacksMu.Lock()
	defer periodicSystemTaskCallbacksMu.Unlock()
	periodicSystemTaskCallbacks = append(periodicSystemTaskCallbacks, callback)
}

func runPeriodicSystemTaskCallbacks() {
	if !common.IsMasterNode {
		return
	}
	periodicSystemTaskCallbacksMu.Lock()
	callbacks := append([]PeriodicSystemTaskCallback(nil), periodicSystemTaskCallbacks...)
	periodicSystemTaskCallbacksMu.Unlock()
	now := time.Now()
	for _, callback := range callbacks {
		if callback.Enabled != nil && !callback.Enabled() {
			continue
		}
		periodicSystemTaskCallbacksMu.Lock()
		if periodicSystemTaskInFlight[callback.Name] {
			periodicSystemTaskCallbacksMu.Unlock()
			continue
		}
		inflight := 0
		for _, running := range periodicSystemTaskInFlight {
			if running {
				inflight++
			}
		}
		if inflight >= periodicSystemTaskMaxInFlight {
			periodicSystemTaskCallbacksMu.Unlock()
			continue
		}
		last := periodicSystemTaskLastRun[callback.Name]
		if !last.IsZero() && now.Sub(last) < callback.Interval {
			periodicSystemTaskCallbacksMu.Unlock()
			continue
		}
		periodicSystemTaskLastRun[callback.Name] = now
		periodicSystemTaskInFlight[callback.Name] = true
		periodicSystemTaskCallbacksMu.Unlock()
		go func(callback PeriodicSystemTaskCallback) {
			defer func() {
				periodicSystemTaskCallbacksMu.Lock()
				delete(periodicSystemTaskInFlight, callback.Name)
				periodicSystemTaskCallbacksMu.Unlock()
			}()
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			callback.Run(ctx)
		}(callback)
	}
}

// runBackgroundRingPurge trims the per-process system log ring even on nodes
// that do not run the master-only system task loop, so a low-traffic slave
// does not retain logs past their configured retention.
func runBackgroundRingPurge() {
	days := operation_setting.GetOpsSetting().SystemLogRetentionDays
	if days <= 0 || !common.SystemLogEnabled() {
		return
	}
	now := time.Now().Unix()
	common.PurgeSystemLogsBefore(now - int64(days)*86400)
}

// runWithLeaseHeartbeat renews the per-type lock on a background ticker while
// fn runs. The TTL is a crash-detection window, not a task time limit: an
// arbitrarily long handler stays alive as long as the heartbeat succeeds.
func runWithLeaseHeartbeat(task *model.SystemTask, runnerID string, fn func(ctx context.Context)) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	interval := systemTaskLockTTL / 3
	if interval <= 0 {
		interval = systemTaskLockTTL
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	done := make(chan struct{})

	go func() {
		for {
			select {
			case <-done:
				return
			case <-ticker.C:
				if err := model.RenewSystemTaskLock(task.TaskID, runnerID, systemTaskLockUntil()); err != nil {
					cancel()
					return
				}
			}
		}
	}()

	fn(ctx)
	close(done)
}

func runLogCleanupTask(ctx context.Context, task *model.SystemTask, runnerID string) {
	payload := LogCleanupPayload{}
	if err := task.DecodePayload(&payload); err != nil {
		failSystemTask(task, runnerID, err)
		return
	}
	if payload.TargetTimestamp <= 0 {
		failSystemTask(task, runnerID, errors.New("target timestamp is required"))
		return
	}
	if payload.BatchSize <= 0 || payload.BatchSize > logCleanupBatchSize {
		payload.BatchSize = logCleanupBatchSize
	}

	// The security audit chain trims its own verifiable prefix under the same
	// scheduled maintenance window. It is idempotent and records its own audit
	// row, so it runs even when usage-log retention is disabled.
	if payload.Scheduled && common.IsMasterNode {
		if days := operation_setting.AuditRetentionDays(); days > 0 {
			if _, err := model.TrimSecurityAuditRetention(ctx, days, model.SecurityAuditActor{
				Username: "system", AuthMethod: "system", RequestId: task.TaskID,
			}); err != nil {
				// TrimSecurityAuditRetention keeps the internal storage cause for its
				// caller and already logged its own fixed diagnostic. Re-logging the
				// returned error here would republish the raw driver text, so the
				// scheduler records the operation and its task correlation only.
				logger.LogWarn(ctx, common.LogText("audit retention trim failed"))
			}
		}
	}

	state := LogCleanupState{}
	if err := task.DecodeState(&state); err != nil {
		failSystemTask(task, runnerID, err)
		return
	}

cleanupPasses:
	for {
		if payload.Scheduled {
			days, _ := operation_setting.LogRetentionDays()
			if !common.IsMasterNode || days <= 0 {
				if err := model.FinishSystemTask(task.TaskID, runnerID, model.SystemTaskStatusSucceeded, LogCleanupResult{DeletedCount: state.Processed}, ""); err != nil {
					logSystemTaskLockError(ctx, task, err)
				}
				return
			}
			// A more conservative policy takes effect before the next batch.
			payload.TargetTimestamp = min(payload.TargetTimestamp, logRetentionCutoff(days))
		}
		remaining, err := model.CountOldLog(ctx, payload.TargetTimestamp)
		if err != nil {
			failSystemTask(task, runnerID, err)
			return
		}
		syncLogCleanupStateFromRemaining(&state, remaining)
		if err := model.UpdateSystemTaskState(task.TaskID, runnerID, state); err != nil {
			logSystemTaskLockError(ctx, task, err)
			return
		}
		if state.Remaining == 0 {
			break
		}

		// Track whether this pass deleted anything so a fresh recount that still
		// reports remaining rows resumes immediately instead of waiting for the
		// lock to expire. If a whole pass deletes nothing while rows remain, the
		// rows cannot be removed and we fail instead of busy-looping.
		progressed := false
		for state.Remaining > 0 {
			if payload.Scheduled {
				days, _ := operation_setting.LogRetentionDays()
				if !common.IsMasterNode || days <= 0 {
					continue cleanupPasses
				}
				cutoff := min(payload.TargetTimestamp, logRetentionCutoff(days))
				if cutoff != payload.TargetTimestamp {
					payload.TargetTimestamp = cutoff
					continue cleanupPasses // recount against the newly conservative policy
				}
			}
			rowsAffected, err := model.DeleteOldLogBatch(ctx, payload.TargetTimestamp, payload.BatchSize)
			if err != nil {
				failSystemTask(task, runnerID, err)
				return
			}
			if rowsAffected == 0 {
				break
			}
			progressed = true

			state.Processed += rowsAffected
			if state.Total < state.Processed {
				state.Total = state.Processed
			}
			if state.Remaining > rowsAffected {
				state.Remaining -= rowsAffected
			} else {
				state.Remaining = 0
			}
			state.Progress = logCleanupProgress(state.Processed, state.Total)

			if err := model.UpdateSystemTaskState(task.TaskID, runnerID, state); err != nil {
				logSystemTaskLockError(ctx, task, err)
				return
			}
		}

		if !progressed {
			failSystemTask(task, runnerID, errors.New("no log rows were deleted"))
			return
		}
	}

	state.Remaining = 0
	state.Progress = 100
	if state.Total < state.Processed {
		state.Total = state.Processed
	}
	if err := model.UpdateSystemTaskState(task.TaskID, runnerID, state); err != nil {
		logSystemTaskLockError(ctx, task, err)
		return
	}

	result := LogCleanupResult{DeletedCount: state.Processed}
	if err := model.FinishSystemTask(task.TaskID, runnerID, model.SystemTaskStatusSucceeded, result, ""); err != nil {
		logSystemTaskLockError(ctx, task, err)
	}
}

func syncLogCleanupStateFromRemaining(state *LogCleanupState, remaining int64) {
	if state.Total <= 0 {
		state.Total = remaining
		state.Processed = 0
	} else {
		processedFromRemaining := state.Total - remaining
		if processedFromRemaining > state.Processed {
			state.Processed = processedFromRemaining
		}
	}
	if state.Processed < 0 {
		state.Processed = 0
	}
	state.Remaining = remaining
	state.Progress = logCleanupProgress(state.Processed, state.Total)
}

func logCleanupProgress(processed int64, total int64) int {
	if total <= 0 {
		return 100
	}
	if processed <= 0 {
		return 0
	}
	if processed >= total {
		return 100
	}
	return int(processed * 100 / total)
}

func systemTaskLockUntil() int64 {
	return common.GetTimestamp() + int64(systemTaskLockTTL.Seconds())
}

// SystemTaskProgress is the state shape used by handlers that report percentage
// progress (channel test, model update). The frontend reads the progress field
// (0-100) to render a per-task progress indicator.
type SystemTaskProgress struct {
	Total     int `json:"total"`
	Processed int `json:"processed"`
	Progress  int `json:"progress"`
}

// NewSystemTaskProgressReporter returns a throttled progress callback bound to a
// running task. Handlers call it with (processed, total) as they iterate work;
// it persists a {processed,total,progress} state at most once every ~2s, always
// emitting the first update and the final 100%.
// Lock-loss errors are ignored: the lease heartbeat cancels the handler ctx on
// loss, so progress writes are best-effort and never abort the run themselves.
// The returned func is single-goroutine only (call it from the handler loop).
func NewSystemTaskProgressReporter(task *model.SystemTask, runnerID string) func(processed, total int) {
	const minWriteInterval = 2 * time.Second
	var (
		lastWriteAt  time.Time
		lastProgress = -1
	)
	return func(processed, total int) {
		progress := 100
		if total > 0 {
			progress = processed * 100 / total
		}
		if progress < 0 {
			progress = 0
		} else if progress > 100 {
			progress = 100
		}

		if progress < 100 {
			if progress == lastProgress {
				return
			}
			if !lastWriteAt.IsZero() && time.Since(lastWriteAt) < minWriteInterval {
				return
			}
		}
		lastProgress = progress
		lastWriteAt = time.Now()

		state := SystemTaskProgress{Total: total, Processed: processed, Progress: progress}
		_ = model.UpdateSystemTaskState(task.TaskID, runnerID, state)
	}
}

func failSystemTask(task *model.SystemTask, runnerID string, err error) {
	logger.LogWarn(context.Background(), common.LogText("system task %s failed: %v", task.TaskID, err))
	if finishErr := model.FinishSystemTask(task.TaskID, runnerID, model.SystemTaskStatusFailed, nil, err.Error()); finishErr != nil {
		logger.LogWarn(context.Background(), common.LogText("system task %s failed to save failure state: %v", task.TaskID, finishErr))
	}
}

func logSystemTaskLockError(ctx context.Context, task *model.SystemTask, err error) {
	if errors.Is(err, model.ErrSystemTaskLockLost) {
		logger.LogWarn(ctx, common.LogText("system task %s lock lost", task.TaskID))
		return
	}
	logger.LogWarn(ctx, common.LogText("system task %s update failed: %v", task.TaskID, err))
}
