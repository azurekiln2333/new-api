package service

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"math"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/operation_setting"

	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// withSystemTaskRegistry swaps the package registry for the given handlers for
// the duration of a test and restores the original registry afterward.
func withSystemTaskRegistry(t *testing.T, handlers ...SystemTaskHandler) {
	t.Helper()
	systemTaskHandlersMu.Lock()
	saved := systemTaskHandlers
	systemTaskHandlers = map[string]SystemTaskHandler{}
	for _, h := range handlers {
		systemTaskHandlers[h.Type()] = h
	}
	systemTaskHandlersMu.Unlock()
	t.Cleanup(func() {
		systemTaskHandlersMu.Lock()
		systemTaskHandlers = saved
		systemTaskHandlersMu.Unlock()
	})
}

type stubScheduledHandler struct {
	taskType string
	enabled  bool
	interval time.Duration
	onRun    func(ctx context.Context, task *model.SystemTask, runnerID string)
}

type stubSystemTaskRunResult struct {
	taskID   string
	taskType string
	err      error
}

func (h *stubScheduledHandler) Type() string { return h.taskType }

func (h *stubScheduledHandler) Run(ctx context.Context, task *model.SystemTask, runnerID string) {
	if h.onRun != nil {
		h.onRun(ctx, task, runnerID)
	}
}

func (h *stubScheduledHandler) Enabled() bool           { return h.enabled }
func (h *stubScheduledHandler) Interval() time.Duration { return h.interval }
func (h *stubScheduledHandler) NewPayload() any         { return nil }

func countSystemTasks(t *testing.T, taskType string) int64 {
	t.Helper()
	var count int64
	require.NoError(t, model.DB.Model(&model.SystemTask{}).Where("type = ?", taskType).Count(&count).Error)
	return count
}

func TestSystemTaskSchedulerCreatesWhenDueAndDedups(t *testing.T) {
	truncate(t)

	handler := &stubScheduledHandler{taskType: "test_scheduled", enabled: true, interval: time.Minute}
	withSystemTaskRegistry(t, handler)

	runSystemTaskScheduler()
	require.Equal(t, int64(1), countSystemTasks(t, handler.taskType))

	// An active (pending) row already exists, so a second pass must not create
	// another row.
	runSystemTaskScheduler()
	require.Equal(t, int64(1), countSystemTasks(t, handler.taskType))

	// Finish the run; with a fresh updated_at the next run is not due yet.
	latest, err := model.GetLatestSystemTask(handler.taskType)
	require.NoError(t, err)
	require.NotNil(t, latest)
	_, claimed, err := model.ClaimSystemTask(latest.ID, handler.taskType, "runner-a", common.GetTimestamp()+60)
	require.NoError(t, err)
	require.True(t, claimed)
	require.NoError(t, model.FinishSystemTask(latest.TaskID, "runner-a", model.SystemTaskStatusSucceeded, nil, ""))

	runSystemTaskScheduler()
	require.Equal(t, int64(1), countSystemTasks(t, handler.taskType))

	// Backdate the finished row beyond the interval -> the job becomes due again.
	require.NoError(t, model.DB.Model(&model.SystemTask{}).
		Where("task_id = ?", latest.TaskID).
		Update("updated_at", common.GetTimestamp()-120).Error)

	runSystemTaskScheduler()
	require.Equal(t, int64(2), countSystemTasks(t, handler.taskType))
}

func TestSystemTaskLogRetention(t *testing.T) {
	truncate(t)
	settings := operation_setting.GetLogSetting()
	common.OptionMapRWMutex.Lock()
	previousDays, previousMaster := settings.RetentionDays, common.IsMasterNode
	settings.RetentionDays = 0
	common.IsMasterNode = true
	common.OptionMapRWMutex.Unlock()
	t.Cleanup(func() {
		common.OptionMapRWMutex.Lock()
		settings.RetentionDays, common.IsMasterNode = previousDays, previousMaster
		common.OptionMapRWMutex.Unlock()
	})
	handler := logCleanupHandler{}
	withSystemTaskRegistry(t, handler)
	runSystemTaskScheduler()
	assert.Zero(t, countSystemTasks(t, handler.Type()), "upgrade defaults never delete history")
	common.OptionMapRWMutex.Lock()
	settings.RetentionDays = 7
	common.IsMasterNode = false
	common.OptionMapRWMutex.Unlock()
	runSystemTaskScheduler()
	assert.Zero(t, countSystemTasks(t, handler.Type()), "followers cannot schedule retention")
	common.IsMasterNode = true
	runSystemTaskScheduler()
	runSystemTaskScheduler()
	assert.EqualValues(t, 1, countSystemTasks(t, handler.Type()), "manual and scheduled cleanup share active-task deduplication")
	task, err := model.GetLatestSystemTask(handler.Type())
	require.NoError(t, err)
	require.NotNil(t, task)
	var payload LogCleanupPayload
	require.NoError(t, task.DecodePayload(&payload))
	assert.True(t, payload.Scheduled)
	assert.Equal(t, logCleanupBatchSize, payload.BatchSize)
	assert.InDelta(t, common.GetTimestamp()-7*86400, payload.TargetTimestamp, 2)
	_, claimed, err := model.ClaimSystemTask(task.ID, handler.Type(), "retention-runner", systemTaskLockUntil())
	require.NoError(t, err)
	require.True(t, claimed)
	common.OptionMapRWMutex.Lock()
	settings.RetentionDays = 0
	common.OptionMapRWMutex.Unlock()
	runLogCleanupTask(t.Context(), task, "retention-runner")
	latest, err := model.GetLatestSystemTask(handler.Type())
	require.NoError(t, err)
	assert.Equal(t, model.SystemTaskStatusSucceeded, latest.Status, "disabling retention stops the next batch without deleting logs")
	common.OptionMapRWMutex.Lock()
	settings.RetentionDays = operation_setting.MaxLogRetentionDays
	common.OptionMapRWMutex.Unlock()
	maxRetentionPayload := handler.NewPayload().(LogCleanupPayload)
	assert.Greater(t, maxRetentionPayload.TargetTimestamp, int64(0), "the maximum accepted retention must not create an invalid task cutoff")
}

// Fail only the real audit-retention transaction's Commit, after its tombstone
// INSERT succeeded. Scheduler task claims and terminal writes remain ordinary SQL.
type systemTaskAuditCommitPool struct {
	*sql.DB
	armed    atomic.Bool
	failures atomic.Int32
	err      error
}

type systemTaskAuditCommitTx struct {
	*sql.Tx
	pool *systemTaskAuditCommitPool
}

func (pool *systemTaskAuditCommitPool) BeginTx(ctx context.Context, options *sql.TxOptions) (gorm.ConnPool, error) {
	tx, err := pool.DB.BeginTx(ctx, options)
	if err != nil {
		return nil, err
	}
	return &systemTaskAuditCommitTx{Tx: tx, pool: pool}, nil
}

func (tx *systemTaskAuditCommitTx) Commit() error {
	if !tx.pool.armed.CompareAndSwap(true, false) {
		return tx.Tx.Commit()
	}
	if err := tx.Tx.Rollback(); err != nil {
		return err
	}
	tx.pool.failures.Add(1)
	return tx.pool.err
}

func TestSystemTaskLogRetentionAuditFailureKeepsLogsPrivate(t *testing.T) {
	database := useProviderPluginDatabase(t)
	require.NoError(t, database.AutoMigrate(&model.SystemTaskLock{}, &model.AuditEventOutbox{}, &model.Log{}))
	require.NoError(t, model.MigrateAuditLogs())
	settings := operation_setting.GetLogSetting()
	previousMaster := common.IsMasterNode
	previousSecret, previousStable := common.CryptoSecret, common.CryptoSecretStable
	common.OptionMapRWMutex.Lock()
	previousUsageDays, previousAuditDays := settings.RetentionDays, settings.AuditRetentionDays
	settings.RetentionDays, settings.AuditRetentionDays = 0, 30
	common.OptionMapRWMutex.Unlock()
	common.IsMasterNode = true
	common.CryptoSecret, common.CryptoSecretStable = "audit-scheduler-log-secret", true
	t.Cleanup(func() {
		common.OptionMapRWMutex.Lock()
		settings.RetentionDays, settings.AuditRetentionDays = previousUsageDays, previousAuditDays
		common.OptionMapRWMutex.Unlock()
		common.IsMasterNode = previousMaster
		common.CryptoSecret, common.CryptoSecretStable = previousSecret, previousStable
	})
	old := model.AuditLog{
		EventId: "scheduler-retention-old", ActorRole: common.RoleRootUser, CreatedAt: common.GetTimestamp() - 31*86400,
		Category: model.AuditCategoryOperation, Action: "option.update", Success: true,
	}
	require.NoError(t, database.Transaction(func(tx *gorm.DB) error {
		_, err := model.AppendAuditChainEntry(tx, &old)
		return err
	}))
	usage := model.Log{UserId: 42, CreatedAt: 100, Type: model.LogTypeSystem, Content: "usage history remains"}
	require.NoError(t, database.Create(&usage).Error)
	var before []model.AuditLog
	require.NoError(t, database.Order("id").Find(&before).Error)
	withSystemTaskRegistry(t, logCleanupHandler{})
	runSystemTaskScheduler()
	task, err := model.GetLatestSystemTask(model.SystemTaskTypeLogCleanup)
	require.NoError(t, err)
	require.NotNil(t, task)
	var payload LogCleanupPayload
	require.NoError(t, task.DecodePayload(&payload))
	require.True(t, payload.Scheduled, "the regression must execute the real scheduled cleanup path")
	const runner = "audit-retention-private-error-runner"
	task, claimed, err := model.ClaimSystemTask(task.ID, task.Type, runner, systemTaskLockUntil())
	require.NoError(t, err)
	require.True(t, claimed)
	pool, err := database.DB()
	require.NoError(t, err)
	privateFailure := errors.New("private scheduler database error SELECT secret_column private-db-host secret-storage-value")
	faults := &systemTaskAuditCommitPool{DB: pool, err: privateFailure}
	wrapped := database.Session(&gorm.Session{NewDB: true, Initialized: true})
	wrapped.ConnPool, wrapped.Statement.ConnPool = faults, faults
	model.LOG_DB = wrapped.Session(&gorm.Session{NewDB: true})
	t.Cleanup(func() { model.LOG_DB = database })
	const callback = "system-task:audit-retention-commit-error"
	var insertHits atomic.Int32
	require.NoError(t, database.Callback().Create().After("gorm:create").Register(callback, func(tx *gorm.DB) {
		entry, ok := tx.Statement.Dest.(*model.AuditLog)
		if !ok || entry.Action != model.SecurityAuditActionRetention {
			return
		}
		require.NoError(t, tx.Error)
		require.EqualValues(t, 1, tx.RowsAffected)
		_, injected := tx.Statement.ConnPool.(*systemTaskAuditCommitTx)
		require.True(t, injected)
		insertHits.Add(1)
		faults.armed.Store(true)
	}))
	t.Cleanup(func() { require.NoError(t, database.Callback().Create().Remove(callback)) })
	var output bytes.Buffer
	common.LogWriterMu.Lock()
	previousWriter := gin.DefaultErrorWriter
	gin.DefaultErrorWriter = &output
	common.LogWriterMu.Unlock()
	t.Cleanup(func() {
		common.LogWriterMu.Lock()
		gin.DefaultErrorWriter = previousWriter
		common.LogWriterMu.Unlock()
	})
	ctx := context.WithValue(t.Context(), common.RequestIdKey, task.TaskID)
	logCleanupHandler{}.Run(ctx, task, runner)
	model.LOG_DB = database
	require.EqualValues(t, 1, insertHits.Load())
	require.EqualValues(t, 1, faults.failures.Load(), "the scheduled path must encounter an actual TxCommit error")
	assert.False(t, faults.armed.Load())
	common.LogWriterMu.Lock()
	logOutput := output.String()
	common.LogWriterMu.Unlock()
	assert.Contains(t, logOutput, common.LogText("audit retention failed"))
	assert.Contains(t, logOutput, common.LogText("audit retention trim failed"), "the scheduler retains its own operation diagnostic")
	assert.Contains(t, logOutput, "[WARN]")
	assert.Contains(t, logOutput, task.TaskID)
	for _, secret := range []string{"private scheduler", "SELECT", "secret_column", "private-db-host", "secret-storage-value"} {
		assert.NotContains(t, logOutput, secret, "the caller must not re-log the callee's preserved private storage error")
	}
	stored, err := model.GetSystemTaskByTaskID(task.TaskID)
	require.NoError(t, err)
	require.NotNil(t, stored)
	assert.Equal(t, model.SystemTaskStatusSucceeded, stored.Status, "audit maintenance failure preserves the existing independent cleanup outcome")
	assert.Empty(t, stored.Error)
	assert.Nil(t, stored.ActiveKey)
	var result LogCleanupResult
	require.NoError(t, common.UnmarshalJsonStr(stored.Result, &result))
	assert.Zero(t, result.DeletedCount)
	var held int64
	require.NoError(t, database.Model(&model.SystemTaskLock{}).Where("task_id = ?", task.TaskID).Count(&held).Error)
	assert.Zero(t, held)
	var after []model.AuditLog
	require.NoError(t, database.Order("id").Find(&after).Error)
	assert.Equal(t, before, after, "the failed audit trim leaves its rows and checkpoint intact")
	var retained model.Log
	require.NoError(t, database.First(&retained, usage.Id).Error)
	assert.Equal(t, usage.Content, retained.Content)
	assert.Equal(t, 30, operation_setting.AuditRetentionDays())
	usageDays, _ := operation_setting.LogRetentionDays()
	assert.Zero(t, usageDays)
}

func TestSystemTaskLogRetentionRequestCapacity(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "request-capacity.db")), &gorm.Config{})
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	previousDB, previousLogs := model.DB, model.LOG_DB
	previousMainType, previousLogType := common.MainDatabaseType(), common.LogDatabaseType()
	previousMaster := common.IsMasterNode
	settings := operation_setting.GetLogSetting()
	common.OptionMapRWMutex.Lock()
	previousDays, previousCapacity := settings.RequestContentRetentionDays, settings.RequestContentCapacityBytes
	previousOptions := common.OptionMap
	common.OptionMap = map[string]string{}
	settings.RequestContentRetentionDays = 0
	common.OptionMapRWMutex.Unlock()
	model.DB, model.LOG_DB = db, db
	common.SetDatabaseTypes(common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
	common.IsMasterNode = false
	t.Cleanup(func() {
		common.OptionMapRWMutex.Lock()
		settings.RequestContentRetentionDays, settings.RequestContentCapacityBytes = previousDays, previousCapacity
		common.OptionMap = previousOptions
		common.OptionMapRWMutex.Unlock()
		model.DB, model.LOG_DB = previousDB, previousLogs
		common.SetDatabaseTypes(previousMainType, previousLogType)
		common.IsMasterNode = previousMaster
		assert.NoError(t, pool.Close())
	})
	require.NoError(t, db.AutoMigrate(&model.Task{}, &model.Log{}, &model.Option{}, &model.SystemTask{}, &model.SystemTaskLock{}))
	require.NoError(t, model.UpdateOption(operation_setting.RequestContentCapacityBytesOptionKey, "100"))
	require.EqualValues(t, 100, operation_setting.LogRequestContentCapacityBytes())
	require.NoError(t, model.MigrateLogRequestDetails())
	now := common.GetTimestamp()
	for i, ref := range []string{"00000000000000000000000000000001", "00000000000000000000000000000002"} {
		requestID := "capacity-" + ref
		other := model.NewLogOther()
		other.SetAdmin("request_content", common.RequestContentMetadata{Ref: ref, Status: common.RequestContentStatusRecorded})
		require.NoError(t, db.Create(&model.LogRequestDetail{Ref: ref, RequestID: requestID, UserID: 1,
			CreatedAt: now - 172800 + int64(i), Status: common.RequestContentStatusRecorded, CapturedBytes: 100,
			Payload: model.LogRequestPayload(`{"prompt":"` + strings.Repeat("x", 87) + `"}`)}).Error)
		require.NoError(t, db.Create(&model.LogRequestContentProtection{Ref: ref, RequestID: requestID, UserID: 1,
			CreatedAt: now - 172800 + int64(i), Phase: "ready"}).Error)
		require.NoError(t, db.Create(&model.Log{UserId: 1, RequestId: requestID, Type: model.LogTypeError, CreatedAt: now, Other: other.JSONString()}).Error)
	}
	cleanupLogRequestContent()
	var refs []string
	require.NoError(t, db.Model(&model.LogRequestDetail{}).Order("ref").Pluck("ref", &refs).Error)
	assert.Len(t, refs, 2, "followers must not execute capacity cleanup")
	common.IsMasterNode = true
	cleanupLogRequestContent()
	refs = nil
	require.NoError(t, db.Model(&model.LogRequestDetail{}).Order("ref").Pluck("ref", &refs).Error)
	assert.Equal(t, []string{"00000000000000000000000000000002"}, refs, "capacity runs even when day retention is zero")
	sharedHash, orphanHash := strings.Repeat("a", 64), strings.Repeat("b", 64)
	for _, blob := range []model.LogRequestBlob{
		{Hash: sharedHash, Codec: "raw", RawBytes: 4, StoredBytes: 4, CreatedAt: now - 172800,
			LastSeenAt: now - 86400 - 60, Payload: "data"},
		{Hash: orphanHash, Codec: "raw", RawBytes: 4, StoredBytes: 4, CreatedAt: now - 172800,
			LastSeenAt: now - 86400 - 60, Payload: "gone"},
	} {
		require.NoError(t, db.Create(&blob).Error)
	}
	oldRef := "00000000000000000000000000000002"
	newRef := "00000000000000000000000000000003"
	for index, ref := range []string{oldRef, newRef} {
		createdAt := now - 172800
		if index == 1 {
			createdAt = now
		}
		requestID := "chunk-session-" + ref
		if index == 0 {
			requestID = "capacity-" + ref
		}
		manifest := model.LogRequestManifest{Ref: ref, RequestID: requestID, UserID: 1, TokenID: 0,
			SessionID: "session-gc", Turn: index + 1, TurnSeq: int64(index + 1), BodySHA256: sharedHash,
			TotalBytes: 4, StoredBytes: 1, Status: common.RequestContentStatusRecorded, CreatedAt: createdAt}
		require.NoError(t, db.Create(&manifest).Error)
		require.NoError(t, db.Create(&model.LogRequestChunkRef{Ref: ref, Hash: sharedHash, Seq: 0}).Error)
		if index == 1 {
			require.NoError(t, db.Create(&model.LogRequestDetail{Ref: ref, RequestID: requestID, UserID: 1,
				TokenID: 0, SessionID: manifest.SessionID, Turn: manifest.Turn, CreatedAt: createdAt,
				Status: common.RequestContentStatusRecorded, StorageVersion: 2, CapturedBytes: 4}).Error)
			require.NoError(t, db.Create(&model.LogRequestContentProtection{Ref: ref, RequestID: requestID, UserID: 1,
				CreatedAt: createdAt, Phase: "ready"}).Error)
			other := model.NewLogOther()
			other.SetAdmin("request_content", common.RequestContentMetadata{Ref: ref, Status: common.RequestContentStatusRecorded})
			require.NoError(t, db.Create(&model.Log{UserId: 1, TokenId: 0, RequestId: requestID, Type: model.LogTypeError,
				CreatedAt: now, Other: other.JSONString()}).Error)
		}
	}
	common.OptionMapRWMutex.Lock()
	settings.RequestContentRetentionDays = 1
	common.OptionMapRWMutex.Unlock()
	require.NoError(t, model.UpdateOption(operation_setting.RequestContentCapacityBytesOptionKey, "0"))
	cleanupLogRequestContent()
	var chunks int64
	require.NoError(t, db.Model(&model.LogRequestBlob{}).Count(&chunks).Error)
	assert.EqualValues(t, 1, chunks, "cleanup reclaims unreferenced blobs but keeps chunks used by another turn")
	var manifests int64
	require.NoError(t, db.Model(&model.LogRequestManifest{}).Where("ref = ?", newRef).Count(&manifests).Error)
	assert.EqualValues(t, 1, manifests)
	require.NoError(t, db.Model(&model.LogRequestContentProtection{}).Where("ref = ?", newRef).
		Update("created_at", now-172800).Error)
	cleanupLogRequestContent()
	require.NoError(t, db.Model(&model.LogRequestBlob{}).Count(&chunks).Error)
	assert.Zero(t, chunks, "the final surviving turn releases its shared chunk through cleanup")
	require.NoError(t, db.Model(&model.LogRequestManifest{}).Where("ref = ?", newRef).Count(&manifests).Error)
	assert.Zero(t, manifests)
	var contents, logs int64
	require.NoError(t, db.Model(&model.LogRequestDetail{}).Count(&contents).Error)
	require.NoError(t, db.Model(&model.Log{}).Count(&logs).Error)
	assert.Zero(t, contents, "day retention still runs after disabling capacity")
	assert.EqualValues(t, 3, logs, "both retention triggers preserve the two diagnostic rows and the new-turn log")
}

func TestSystemTaskLogRetentionStopsWhenUsageStatisticsAreNotReady(t *testing.T) {
	truncate(t)
	previousLogDB := model.LOG_DB
	previousType := common.LogDatabaseType()
	model.LOG_DB = model.DB
	common.SetLogDatabaseType(common.MainDatabaseType())
	t.Cleanup(func() { model.LOG_DB = previousLogDB; common.SetLogDatabaseType(previousType) })
	require.NoError(t, model.DB.AutoMigrate(&model.Log{}, &model.UsageEvent{}, &model.UsageHour{}, &model.UsageChannel{}, &model.UsageChannelModel{}))
	require.NoError(t, model.MigrateUsageEventBackfill(model.DB))
	require.NoError(t, model.DB.Create(&model.Log{UserId: 801, CreatedAt: 100, Type: model.LogTypeConsume, ModelName: "m", Quota: 1}).Error)
	_, err := model.DeleteOldLogBatch(t.Context(), 200, 10)
	require.NoError(t, err, "unprovable rows are skipped and counted, never a whole-batch error")
	assert.Greater(t, model.LastSkippedOldLogRows(), int64(0), "the blocked rows are reported")
	var count int64
	require.NoError(t, model.DB.Model(&model.Log{}).Where("user_id = ?", 801).Count(&count).Error)
	assert.EqualValues(t, 1, count)
}

func TestSystemTaskLogRetentionDeletesOnlyAfterLegacyImportAndPreservesUsageTotals(t *testing.T) {
	truncate(t)
	previousLogDB := model.LOG_DB
	previousType := common.LogDatabaseType()
	model.LOG_DB = model.DB
	common.SetLogDatabaseType(common.MainDatabaseType())
	t.Cleanup(func() { model.LOG_DB = previousLogDB; common.SetLogDatabaseType(previousType) })
	require.NoError(t, model.DB.AutoMigrate(&model.Log{}, &model.QuotaData{}))
	require.NoError(t, model.MigrateUsageStatistics(model.DB))
	require.NoError(t, model.MigrateUsageEventBackfill(model.DB))
	const namespace = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	require.NoError(t, model.DB.Where("id = ?", 1).Delete(&model.UsageStatisticsLineage{}).Error)
	require.NoError(t, model.DB.Where("source_namespace = ?", namespace).Delete(&model.UsageEventBackfill{}).Error)
	t.Cleanup(func() {
		require.NoError(t, model.DB.Where("id = ?", 1).Delete(&model.UsageStatisticsLineage{}).Error)
		require.NoError(t, model.DB.Where("source_namespace = ?", namespace).Delete(&model.UsageEventBackfill{}).Error)
	})
	log := model.Log{UserId: 802, CreatedAt: 100, Type: model.LogTypeConsume, Username: "legacy-user", ModelName: "legacy-model", Group: "default", RequestId: "legacy-request", ChannelId: 802, Quota: 17, PromptTokens: 3, CompletionTokens: 4, Other: `{"cache_tokens":0,"cache_write_tokens":0,"usage_semantic":"openai"}`}
	require.NoError(t, model.DB.Create(&log).Error)
	plan := model.UsageEventBackfillPlan{
		SourceNamespace: namespace, SourceKind: model.UsageEventSourceLegacyRelational,
		CollectionEpoch: strings.Repeat("b", 32), StartAt: 100, EndAt: 100, HighWatermark: int64(log.Id),
		ExpectedRows: -1, FenceDigest: strings.Repeat("c", 64),
	}
	page, err := model.InspectUsageEventBackfillBatch(t.Context(), model.DB, plan, model.UsageEventBackfillCursor{}, 100)
	require.NoError(t, err)
	require.True(t, page.Exhausted)
	plan.ExpectedRows, plan.ManifestDigest = page.Next.Rows, page.Next.Digest
	progress, err := model.RunUsageEventBackfillBatch(t.Context(), model.DB, plan, 100)
	require.NoError(t, err)
	require.True(t, progress.RetainedVerified)
	baseline, err := model.InspectUsageLegacyQuotaData(t.Context())
	require.NoError(t, err)
	require.NoError(t, model.ActivateUsageStatisticsLineage(t.Context(), model.UsageReadLineage{
		IncludeLegacyQuotaData: true, LegacyQuotaDataMaxID: baseline.MaxID, LegacyBaselineDigest: baseline.Digest,
		FenceDigest: plan.FenceDigest, LegacySourceNamespace: plan.SourceNamespace, LegacyCollectionEpoch: plan.CollectionEpoch,
		LiveSourceNamespace: model.UsageLiveSourceNamespace(), LiveCollectionEpoch: model.UsageLiveCollectionEpoch(),
		DashboardEligibility: model.UsageEventProjectHours,
	}, baseline))
	before, err := model.SumUsedQuota(model.LogFilter{UserId: 802, StartTimestamp: 100, EndTimestamp: 100})
	require.NoError(t, err)
	channelsBefore, err := model.GetChannelUsages([]int{802})
	require.NoError(t, err)
	deleted, err := model.DeleteOldLogBatch(t.Context(), 200, 10)
	require.NoError(t, err)
	assert.EqualValues(t, 1, deleted)
	var logs, events int64
	require.NoError(t, model.DB.Model(&model.Log{}).Where("user_id = ?", 802).Count(&logs).Error)
	require.NoError(t, model.DB.Model(&model.UsageEvent{}).Count(&events).Error)
	assert.Zero(t, logs)
	assert.EqualValues(t, 1, events)
	after, err := model.SumUsedQuota(model.LogFilter{UserId: 802, StartTimestamp: 100, EndTimestamp: 100})
	require.NoError(t, err)
	assert.Equal(t, before, after)
	channelsAfter, err := model.GetChannelUsages([]int{802})
	require.NoError(t, err)
	assert.Equal(t, channelsBefore, channelsAfter)
}

func TestSystemTaskUsageStatisticsVerificationProgressAndHistory(t *testing.T) {
	truncate(t)
	previousLogDB, previousType := model.LOG_DB, common.LogDatabaseType()
	model.LOG_DB = model.DB
	common.SetLogDatabaseType(common.MainDatabaseType())
	t.Cleanup(func() { model.LOG_DB = previousLogDB; common.SetLogDatabaseType(previousType) })
	require.NoError(t, model.MigrateUsageStatistics(model.DB))
	require.NoError(t, model.MigrateUsageEventBackfill(model.DB))
	require.NoError(t, model.DB.AutoMigrate(&model.Log{}, &model.QuotaData{}))
	const namespace = "abababababababababababababababab"
	transitionTables := []any{&model.UsageEventBackfillTuple{}, &model.UsageEventBackfill{}, &model.UsageStatisticsCoverage{},
		&model.UsageStatisticsLineage{}, &model.UsageLegacyAcknowledgement{}, &model.UsageLegacyHour{}, &model.UsageStatisticsTransition{}, &model.QuotaData{}}
	for _, table := range transitionTables {
		require.NoError(t, model.DB.Session(&gorm.Session{AllowGlobalUpdate: true}).Delete(table).Error)
	}
	t.Cleanup(func() {
		for _, table := range transitionTables {
			require.NoError(t, model.DB.Session(&gorm.Session{AllowGlobalUpdate: true}).Delete(table).Error)
		}
	})
	log := model.Log{UserId: 803, ChannelId: 803, CreatedAt: 1000, Type: model.LogTypeConsume, ModelName: "verification-model",
		Quota: 17, PromptTokens: 3, CompletionTokens: 4, Other: `{"cache_tokens":0,"cache_write_tokens":0,"usage_semantic":"openai"}`}
	require.NoError(t, model.DB.Create(&log).Error)
	plan := model.UsageEventBackfillPlan{SourceNamespace: namespace, SourceKind: model.UsageEventSourceLegacyRelational,
		CollectionEpoch: strings.Repeat("b", 32), StartAt: 1000, EndAt: 1000, HighWatermark: int64(log.Id), FenceDigest: strings.Repeat("c", 64)}
	page, err := model.InspectUsageEventBackfillBatch(t.Context(), model.DB, plan, model.UsageEventBackfillCursor{}, 100)
	require.NoError(t, err)
	require.True(t, page.Exhausted)
	plan.ExpectedRows, plan.ManifestDigest = page.Next.Rows, page.Next.Digest
	progress, err := model.RunUsageEventBackfillBatch(t.Context(), model.DB, plan, 100)
	require.NoError(t, err)
	require.True(t, progress.RetainedVerified)
	baseline, err := model.InspectUsageLegacyQuotaData(t.Context())
	require.NoError(t, err)
	require.NoError(t, model.ActivateUsageStatisticsLineage(t.Context(), model.UsageReadLineage{
		IncludeLegacyQuotaData: true, LegacyQuotaDataMaxID: baseline.MaxID, LegacyBaselineDigest: baseline.Digest,
		FenceDigest: plan.FenceDigest, LegacySourceNamespace: plan.SourceNamespace, LegacyCollectionEpoch: plan.CollectionEpoch,
		LiveSourceNamespace: model.UsageLiveSourceNamespace(), LiveCollectionEpoch: model.UsageLiveCollectionEpoch(),
		DashboardEligibility: model.UsageEventProjectHours,
	}, baseline))
	before, err := model.SumUsedQuota(model.LogFilter{UserId: 803})
	require.NoError(t, err)
	task, err := StartUsageStatisticsVerificationTask(nil)
	require.NoError(t, err)
	require.NotNil(t, task)
	assert.Equal(t, model.SystemTaskStatusPending, task.Status)
	target := int64(1001)
	existing, err := StartUsageStatisticsVerificationTask(&target)
	require.NoError(t, err)
	assert.Equal(t, task.TaskID, existing.TaskID, "an active task is returned without changing its selected set")
	var payload UsageStatisticsVerifyPayload
	require.NoError(t, existing.DecodePayload(&payload))
	assert.Nil(t, payload.TargetTimestamp)
	claimedTask, claimed, err := model.ClaimSystemTask(task.ID, task.Type, "verify-runner", systemTaskLockUntil())
	require.NoError(t, err)
	require.True(t, claimed)
	var states []model.UsageStatisticsVerificationState
	const callback = "usage-statistics-verification:progress"
	require.NoError(t, model.DB.Callback().Update().Before("gorm:update").Register(callback, func(tx *gorm.DB) {
		if tx.Statement.Table != "system_tasks" {
			return
		}
		values, ok := tx.Statement.Dest.(map[string]any)
		if !ok {
			return
		}
		stateJSON, ok := values["state"].(string)
		if !ok {
			return
		}
		var state model.UsageStatisticsVerificationState
		if common.UnmarshalJsonStr(stateJSON, &state) == nil {
			states = append(states, state)
		}
	}))
	usageStatisticsVerifyHandler{}.Run(t.Context(), claimedTask, "verify-runner")
	require.NoError(t, model.DB.Callback().Update().Remove(callback))
	stored, err := model.GetSystemTaskByTaskID(task.TaskID)
	require.NoError(t, err)
	require.NotNil(t, stored)
	assert.Equal(t, model.SystemTaskStatusSucceeded, stored.Status)
	assert.Empty(t, stored.Error)
	assert.Nil(t, stored.ActiveKey)
	var result model.UsageStatisticsVerificationResult
	require.NoError(t, common.UnmarshalJsonStr(stored.Result, &result))
	assert.True(t, result.SnapshotVerified)
	assert.True(t, result.ScanComplete)
	assert.EqualValues(t, 1, result.Verified)
	assert.EqualValues(t, 1, result.Checked)
	assert.Equal(t, model.UsageStatisticsVerificationVerified, result.ReasonCode)
	require.Len(t, states, 3)
	assert.EqualValues(t, 1, states[0].Total)
	assert.Zero(t, states[0].Checked)
	assert.EqualValues(t, 1, states[1].Checked)
	assert.Equal(t, 100, states[2].Progress)
	history, total, err := model.ListSystemTasks(model.SystemTaskFilter{Scope: "history", Type: task.Type}, 0, 20)
	require.NoError(t, err)
	assert.EqualValues(t, 1, total)
	require.Len(t, history, 1)
	assert.Equal(t, task.TaskID, history[0].TaskID)
	after, err := model.SumUsedQuota(model.LogFilter{UserId: 803})
	require.NoError(t, err)
	assert.Equal(t, before, after)
	var retained int64
	require.NoError(t, model.DB.Model(&model.Log{}).Where("id = ?", log.Id).Count(&retained).Error)
	assert.EqualValues(t, 1, retained, "a completed verification never deletes its source")

	cancelTask, err := StartUsageStatisticsVerificationTask(&target)
	require.NoError(t, err)
	assert.NotEqual(t, task.TaskID, cancelTask.TaskID)
	cancelTask, claimed, err = model.ClaimSystemTask(cancelTask.ID, cancelTask.Type, "cancel-runner", systemTaskLockUntil())
	require.NoError(t, err)
	require.True(t, claimed)
	cancelledCtx, cancel := context.WithCancel(t.Context())
	cancel()
	usageStatisticsVerifyHandler{}.Run(cancelledCtx, cancelTask, "cancel-runner")
	stored, err = model.GetSystemTaskByTaskID(cancelTask.TaskID)
	require.NoError(t, err)
	assert.Equal(t, model.SystemTaskStatusFailed, stored.Status)
	require.NoError(t, common.UnmarshalJsonStr(stored.Result, &result))
	assert.False(t, result.SnapshotVerified)
	assert.Equal(t, model.UsageStatisticsVerificationCancelled, result.ReasonCode)
	assert.Equal(t, string(model.UsageStatisticsVerificationCancelled), stored.Error)

	for _, invalid := range []int64{0, -1} {
		_, err := StartUsageStatisticsVerificationTask(&invalid)
		assert.ErrorIs(t, err, model.ErrUsageEventInvalid)
	}

	for _, boundary := range []string{"progress_update", "noop_lease_confirmation"} {
		t.Run("cancel_during_"+boundary, func(t *testing.T) {
			pending, err := StartUsageStatisticsVerificationTask(nil)
			require.NoError(t, err)
			running, claimed, err := model.ClaimSystemTask(pending.ID, pending.Type, "blocked-runner", systemTaskLockUntil())
			require.NoError(t, err)
			require.True(t, claimed)
			guardCtx, cancelGuard := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancelGuard()
			runCtx, cancelRun := context.WithCancel(guardCtx)
			defer cancelRun()
			entered := make(chan context.Context, 1)
			done := make(chan struct{})
			var blocked bool
			var forcedNoop bool
			var terminalContexts []context.Context
			const callback = "usage-statistics-verification:blocked-persistence"
			blockUntilCancelled := func(tx *gorm.DB) {
				if blocked || tx.Statement.Table != "system_tasks" {
					return
				}
				blocked = true
				entered <- tx.Statement.Context
				select {
				case <-tx.Statement.Context.Done():
					tx.AddError(tx.Statement.Context.Err())
				case <-guardCtx.Done():
					tx.AddError(guardCtx.Err())
				}
			}
			if boundary == "progress_update" {
				// Block before transaction acquisition so cancellation cannot
				// retire the fixture's single in-memory SQLite connection.
				require.NoError(t, model.DB.Callback().Update().Before("gorm:begin_transaction").Register(callback, blockUntilCancelled))
			} else {
				// Model MySQL's zero changed-row acknowledgement after a real
				// committed UPDATE, then block the handler's lease-check SQL.
				require.NoError(t, model.DB.Callback().Update().After("gorm:commit_or_rollback_transaction").Register(callback, func(tx *gorm.DB) {
					if !forcedNoop && tx.Statement.Table == "system_tasks" && tx.Error == nil {
						forcedNoop = true
						tx.RowsAffected = 0
					}
				}))
				require.NoError(t, model.DB.Callback().Query().Before("gorm:query").Register(callback, blockUntilCancelled))
			}
			const terminalCallback = "usage-statistics-verification:terminal-context"
			var terminalContextErrors []error
			require.NoError(t, model.DB.Callback().Update().Before("gorm:update").Register(terminalCallback, func(tx *gorm.DB) {
				if blocked && tx.Statement.Table == "system_tasks" && tx.Statement.Context != runCtx {
					terminalContexts = append(terminalContexts, tx.Statement.Context)
					terminalContextErrors = append(terminalContextErrors, tx.Statement.Context.Err())
				}
			}))
			require.NoError(t, model.DB.Callback().Delete().Before("gorm:delete").Register(terminalCallback, func(tx *gorm.DB) {
				if tx.Statement.Table == "system_task_locks" {
					terminalContexts = append(terminalContexts, tx.Statement.Context)
					terminalContextErrors = append(terminalContextErrors, tx.Statement.Context.Err())
				}
			}))
			t.Cleanup(func() {
				cancelRun()
				cancelGuard()
				<-done
				_ = model.DB.Callback().Update().Remove(callback)
				_ = model.DB.Callback().Query().Remove(callback)
				_ = model.DB.Callback().Update().Remove(terminalCallback)
				_ = model.DB.Callback().Delete().Remove(terminalCallback)
			})
			go func() {
				defer close(done)
				usageStatisticsVerifyHandler{}.Run(runCtx, running, "blocked-runner")
			}()
			select {
			case sqlCtx := <-entered:
				assert.Equal(t, runCtx, sqlCtx, "the blocked SQL must use the running verification context")
			case <-guardCtx.Done():
				t.Fatal("verification did not reach the selected persistence boundary")
			}
			cancelRun()
			select {
			case <-done:
			case <-guardCtx.Done():
				t.Fatal("cancelled progress persistence did not release the verification handler")
			}
			finished, err := model.GetSystemTaskByTaskID(running.TaskID)
			require.NoError(t, err)
			require.NotNil(t, finished)
			assert.Equal(t, model.SystemTaskStatusFailed, finished.Status)
			var result model.UsageStatisticsVerificationResult
			require.NoError(t, common.UnmarshalJsonStr(finished.Result, &result))
			assert.False(t, result.SnapshotVerified)
			assert.Equal(t, model.UsageStatisticsVerificationCancelled, result.ReasonCode)
			assert.Equal(t, string(model.UsageStatisticsVerificationCancelled), finished.Error)
			assert.Nil(t, finished.ActiveKey)
			var locks int64
			require.NoError(t, model.DB.Model(&model.SystemTaskLock{}).Where("task_id = ?", running.TaskID).Count(&locks).Error)
			assert.Zero(t, locks, "cancellation can record failure and release only the still-owned lease")
			require.Len(t, terminalContexts, 3, "final state, terminal result and release all carry the bounded cleanup context")
			for i, terminalCtx := range terminalContexts {
				_, bounded := terminalCtx.Deadline()
				assert.True(t, bounded)
				assert.NotSame(t, runCtx, terminalCtx)
				assert.NoError(t, terminalContextErrors[i], "terminal persistence must not inherit scan cancellation")
			}
			assert.Same(t, terminalContexts[0], terminalContexts[1])
			assert.Same(t, terminalContexts[1], terminalContexts[2])
		})
	}

	t.Run("lost_lease_cannot_publish_or_release_another_runner", func(t *testing.T) {
		pending, err := StartUsageStatisticsVerificationTask(nil)
		require.NoError(t, err)
		running, claimed, err := model.ClaimSystemTask(pending.ID, pending.Type, "stale-runner", systemTaskLockUntil())
		require.NoError(t, err)
		require.True(t, claimed)
		const callback = "usage-statistics-verification:lease-handoff"
		var handedOff bool
		var handoffErr error
		require.NoError(t, model.DB.Callback().Update().Before("gorm:begin_transaction").Register(callback, func(tx *gorm.DB) {
			if handedOff || tx.Statement.Table != "system_tasks" {
				return
			}
			handedOff = true
			handoffErr = model.DB.Model(&model.SystemTaskLock{}).Where("task_id = ? AND locked_by = ?", running.TaskID, "stale-runner").
				Update("locked_by", "new-runner").Error
			if handoffErr != nil {
				tx.AddError(handoffErr)
			}
		}))
		usageStatisticsVerifyHandler{}.Run(t.Context(), running, "stale-runner")
		require.NoError(t, model.DB.Callback().Update().Remove(callback))
		require.NoError(t, handoffErr)
		require.True(t, handedOff)
		unchanged, err := model.GetSystemTaskByTaskID(running.TaskID)
		require.NoError(t, err)
		require.NotNil(t, unchanged)
		assert.Equal(t, model.SystemTaskStatusRunning, unchanged.Status)
		assert.Empty(t, unchanged.Result, "a stale owner cannot publish either a successful or failed terminal result")
		assert.Equal(t, running.State, unchanged.State)
		var lock model.SystemTaskLock
		require.NoError(t, model.DB.Where("task_id = ?", running.TaskID).Take(&lock).Error)
		assert.Equal(t, "new-runner", lock.LockedBy, "detached cleanup cannot release the replacement owner's lease")
		require.NoError(t, model.DB.Where("task_id = ?", running.TaskID).Delete(&model.SystemTaskLock{}).Error)
		require.NoError(t, model.MarkSystemTaskLeaseExpired(running.TaskID))
	})
}

func TestSystemTaskSchedulerSkipsDisabled(t *testing.T) {
	truncate(t)

	handler := &stubScheduledHandler{taskType: "test_disabled", enabled: false, interval: time.Minute}
	withSystemTaskRegistry(t, handler)

	runSystemTaskScheduler()
	assert.Equal(t, int64(0), countSystemTasks(t, handler.taskType))
}

func TestSystemTaskClaimPassDispatchesByType(t *testing.T) {
	truncate(t)

	ran := make(chan stubSystemTaskRunResult, 1)
	handler := &stubScheduledHandler{
		taskType: "test_dispatch",
		enabled:  true,
		interval: time.Minute,
		onRun: func(_ context.Context, task *model.SystemTask, runnerID string) {
			ran <- stubSystemTaskRunResult{
				taskType: task.Type,
				err:      model.FinishSystemTask(task.TaskID, runnerID, model.SystemTaskStatusSucceeded, nil, ""),
			}
		},
	}
	withSystemTaskRegistry(t, handler)

	_, err := model.CreateSystemTask(handler.taskType, nil, nil)
	require.NoError(t, err)

	runSystemTaskClaimPass("runner-dispatch")

	select {
	case got := <-ran:
		require.NoError(t, got.err)
		assert.Equal(t, handler.taskType, got.taskType)
	case <-time.After(2 * time.Second):
		t.Fatal("claimed task was not dispatched to its handler")
	}

	require.Eventually(t, func() bool {
		latest, err := model.GetLatestSystemTask(handler.taskType)
		return err == nil && latest != nil && latest.Status == model.SystemTaskStatusSucceeded
	}, 2*time.Second, 20*time.Millisecond)
}

func TestSystemTaskClaimPassDispatchesEarliestPendingByType(t *testing.T) {
	truncate(t)

	ran := make(chan stubSystemTaskRunResult, 2)
	handlerA := &stubScheduledHandler{
		taskType: "test_dispatch_a",
		enabled:  true,
		interval: time.Minute,
		onRun: func(_ context.Context, task *model.SystemTask, runnerID string) {
			ran <- stubSystemTaskRunResult{
				taskID: task.TaskID,
				err:    model.FinishSystemTask(task.TaskID, runnerID, model.SystemTaskStatusSucceeded, nil, ""),
			}
		},
	}
	handlerB := &stubScheduledHandler{
		taskType: "test_dispatch_b",
		enabled:  true,
		interval: time.Minute,
		onRun: func(_ context.Context, task *model.SystemTask, runnerID string) {
			ran <- stubSystemTaskRunResult{
				taskID: task.TaskID,
				err:    model.FinishSystemTask(task.TaskID, runnerID, model.SystemTaskStatusSucceeded, nil, ""),
			}
		},
	}
	withSystemTaskRegistry(t, handlerA, handlerB)

	firstA, err := model.CreateSystemTask(handlerA.taskType, nil, nil)
	require.NoError(t, err)
	secondTaskID, err := model.GenerateSystemTaskID()
	require.NoError(t, err)
	secondA := &model.SystemTask{
		TaskID: secondTaskID,
		Type:   handlerA.taskType,
		Status: model.SystemTaskStatusPending,
	}
	require.NoError(t, model.DB.Create(secondA).Error)
	firstB, err := model.CreateSystemTask(handlerB.taskType, nil, nil)
	require.NoError(t, err)

	runSystemTaskClaimPass("runner-dispatch")

	got := map[string]bool{}
	for range 2 {
		select {
		case result := <-ran:
			require.NoError(t, result.err)
			got[result.taskID] = true
		case <-time.After(2 * time.Second):
			t.Fatal("claimed tasks were not dispatched to their handlers")
		}
	}

	assert.True(t, got[firstA.TaskID])
	assert.True(t, got[firstB.TaskID])
	assert.False(t, got[secondA.TaskID])

	require.Eventually(t, func() bool {
		reloaded, err := model.GetSystemTaskByTaskID(secondA.TaskID)
		return err == nil && reloaded != nil && reloaded.Status == model.SystemTaskStatusPending
	}, 2*time.Second, 20*time.Millisecond)
}

func TestEnqueueSystemTaskReportsCreatedAndExistingActive(t *testing.T) {
	truncate(t)

	first, created, err := EnqueueSystemTask("test_enqueue", map[string]bool{"manual": true})
	require.NoError(t, err)
	require.True(t, created)
	require.NotNil(t, first)

	existing, created, err := EnqueueSystemTask("test_enqueue", nil)
	require.NoError(t, err)
	require.False(t, created)
	require.NotNil(t, existing)
	assert.Equal(t, first.TaskID, existing.TaskID)

	_, claimed, err := model.ClaimSystemTask(first.ID, first.Type, "runner-a", common.GetTimestamp()+60)
	require.NoError(t, err)
	require.True(t, claimed)
	require.NoError(t, model.FinishSystemTask(first.TaskID, "runner-a", model.SystemTaskStatusSucceeded, nil, ""))

	second, created, err := EnqueueSystemTask("test_enqueue", nil)
	require.NoError(t, err)
	require.True(t, created)
	require.NotNil(t, second)
	assert.NotEqual(t, first.TaskID, second.TaskID)
}

func TestNextChannelCheckinRunUsesConfiguredLocalTimeAndJitter(t *testing.T) {
	newYork, err := time.LoadLocation("America/New_York")
	require.NoError(t, err)

	tests := []struct {
		name    string
		state   model.ChannelCheckinState
		now     time.Time
		random  float64
		wantDay string
		wantAt  int64
	}{
		{
			name:    "non-hour timezone offset",
			state:   model.ChannelCheckinState{TimeZone: "Asia/Kathmandu", DailyTime: "08:30"},
			now:     time.Date(2026, time.March, 4, 2, 0, 0, 0, time.UTC),
			wantDay: "2026-03-04", wantAt: time.Date(2026, time.March, 4, 2, 45, 0, 0, time.UTC).Unix(),
		},
		{
			name:  "random minimum delay",
			state: model.ChannelCheckinState{TimeZone: "UTC", DailyTime: "08:00", JitterSeconds: 60},
			now:   time.Date(2026, time.March, 4, 7, 0, 0, 0, time.UTC), random: 0,
			wantDay: "2026-03-04", wantAt: time.Date(2026, time.March, 4, 8, 0, 0, 0, time.UTC).Unix(),
		},
		{
			name:  "random maximum delay",
			state: model.ChannelCheckinState{TimeZone: "UTC", DailyTime: "08:00", JitterSeconds: 60},
			now:   time.Date(2026, time.March, 4, 7, 0, 0, 0, time.UTC), random: math.Nextafter(1, 0),
			wantDay: "2026-03-04", wantAt: time.Date(2026, time.March, 4, 8, 1, 0, 0, time.UTC).Unix(),
		},
		{
			name:  "maximum configured jitter",
			state: model.ChannelCheckinState{TimeZone: "UTC", DailyTime: "08:00", JitterSeconds: 7200},
			now:   time.Date(2026, time.March, 4, 7, 0, 0, 0, time.UTC), random: math.Nextafter(1, 0),
			wantDay: "2026-03-04", wantAt: time.Date(2026, time.March, 4, 10, 0, 0, 0, time.UTC).Unix(),
		},
		{
			name:    "spring gap advances by the clock gap",
			state:   model.ChannelCheckinState{TimeZone: "America/New_York", DailyTime: "02:30"},
			now:     time.Date(2026, time.March, 8, 0, 0, 0, 0, newYork),
			wantDay: "2026-03-08", wantAt: time.Date(2026, time.March, 8, 7, 30, 0, 0, time.UTC).Unix(),
		},
		{
			name:    "fall fold selects the earlier occurrence",
			state:   model.ChannelCheckinState{TimeZone: "America/New_York", DailyTime: "01:30"},
			now:     time.Date(2026, time.November, 1, 0, 0, 0, 0, newYork),
			wantDay: "2026-11-01", wantAt: time.Date(2026, time.November, 1, 5, 30, 0, 0, time.UTC).Unix(),
		},
		{
			name:    "half-hour spring gap advances by its offset change",
			state:   model.ChannelCheckinState{TimeZone: "Australia/Lord_Howe", DailyTime: "02:15"},
			now:     time.Date(2024, time.October, 5, 12, 0, 0, 0, time.UTC),
			wantDay: "2024-10-06", wantAt: time.Date(2024, time.October, 5, 15, 45, 0, 0, time.UTC).Unix(),
		},
		{
			name:    "half-hour fold rolls to tomorrow after its first occurrence",
			state:   model.ChannelCheckinState{TimeZone: "Australia/Lord_Howe", DailyTime: "01:45"},
			now:     time.Date(2024, time.April, 6, 15, 30, 0, 0, time.UTC),
			wantDay: "2024-04-08", wantAt: time.Date(2024, time.April, 7, 15, 15, 0, 0, time.UTC).Unix(),
		},
		{
			name:  "jitter crossing midnight keeps its nominal scheduled day",
			state: model.ChannelCheckinState{TimeZone: "UTC", DailyTime: "23:59", JitterSeconds: 120},
			now:   time.Date(2026, time.March, 4, 22, 0, 0, 0, time.UTC), random: math.Nextafter(1, 0),
			wantDay: "2026-03-04", wantAt: time.Date(2026, time.March, 5, 0, 1, 0, 0, time.UTC).Unix(),
		},
		{
			name:    "run exactly at now moves to the next day",
			state:   model.ChannelCheckinState{TimeZone: "UTC", DailyTime: "08:00"},
			now:     time.Date(2026, time.March, 4, 8, 0, 0, 0, time.UTC),
			wantDay: "2026-03-05", wantAt: time.Date(2026, time.March, 5, 8, 0, 0, 0, time.UTC).Unix(),
		},
		{
			name:    "past time rolls to tomorrow",
			state:   model.ChannelCheckinState{TimeZone: "UTC", DailyTime: "08:00"},
			now:     time.Date(2026, time.March, 4, 8, 0, 1, 0, time.UTC),
			wantDay: "2026-03-05", wantAt: time.Date(2026, time.March, 5, 8, 0, 0, 0, time.UTC).Unix(),
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			day, at, err := NextChannelCheckinRun(test.state, test.now, func() float64 { return test.random })
			require.NoError(t, err)
			assert.Equal(t, test.wantDay, day)
			assert.Equal(t, test.wantAt, at)
		})
	}
}

func TestNextChannelCheckinRunDrawsOneDelayBeforeRollingToTomorrow(t *testing.T) {
	state := model.ChannelCheckinState{TimeZone: "UTC", DailyTime: "08:00", JitterSeconds: 60}
	calls := 0
	day, at, err := NextChannelCheckinRun(state, time.Date(2026, time.March, 4, 9, 0, 0, 0, time.UTC), func() float64 {
		calls++
		return 0.5
	})
	require.NoError(t, err)
	assert.Equal(t, 1, calls, "the random delay is drawn once, not again for a later date")
	assert.Equal(t, "2026-03-05", day)
	assert.Equal(t, time.Date(2026, time.March, 5, 8, 1, 0, 0, time.UTC).Unix(), at)
}

func TestNextChannelCheckinRunExcludesConsumedScheduleDay(t *testing.T) {
	shanghai, err := time.LoadLocation("Asia/Shanghai")
	require.NoError(t, err)
	state := model.ChannelCheckinState{
		TimeZone: "Asia/Shanghai", DailyTime: "08:00", JitterSeconds: 3600,
		LastConfirmedAt: time.Date(2026, time.December, 8, 8, 0, 0, 0, shanghai).Unix(),
	}
	day, at, err := NextChannelCheckinRun(state, time.Date(2026, time.December, 8, 8, 0, 1, 0, shanghai), func() float64 { return 0.5 })
	require.NoError(t, err)
	assert.Equal(t, "2026-12-09", day, "the consumed scheduled day must not be offered again")
	assert.Equal(t, time.Date(2026, time.December, 9, 8, 30, 0, 0, shanghai).Unix(), at)
}

func TestNextChannelCheckinRunRetainsPersistedPlanWithoutRedrawing(t *testing.T) {
	state := model.ChannelCheckinState{
		TimeZone: "UTC", DailyTime: "08:00", ScheduledDay: "2026-03-04", NextRunAt: 1772611200,
	}
	day, at, err := NextChannelCheckinRun(state, time.Date(2030, time.January, 1, 0, 0, 0, 0, time.UTC), nil)
	require.NoError(t, err)
	assert.Equal(t, state.ScheduledDay, day)
	assert.Equal(t, state.NextRunAt, at, "restart must keep the previously drawn timestamp")
}

func TestNextChannelCheckinRunRejectsInvalidConfigurationAndRandomness(t *testing.T) {
	valid := model.ChannelCheckinState{TimeZone: "UTC", DailyTime: "08:00"}
	now := time.Date(2026, time.March, 4, 7, 0, 0, 0, time.UTC)
	validRandom := func() float64 { return 0.5 }
	tests := []struct {
		name   string
		state  model.ChannelCheckinState
		random func() float64
	}{
		{name: "empty timezone", state: model.ChannelCheckinState{DailyTime: "08:00"}, random: validRandom},
		{name: "unknown timezone", state: model.ChannelCheckinState{TimeZone: "Mars/Olympus", DailyTime: "08:00"}, random: validRandom},
		{name: "local machine timezone is not explicit", state: model.ChannelCheckinState{TimeZone: "Local", DailyTime: "08:00"}, random: validRandom},
		{name: "invalid hour", state: model.ChannelCheckinState{TimeZone: "UTC", DailyTime: "24:00"}, random: validRandom},
		{name: "un-padded time", state: model.ChannelCheckinState{TimeZone: "UTC", DailyTime: "8:00"}, random: validRandom},
		{name: "negative jitter", state: model.ChannelCheckinState{TimeZone: "UTC", DailyTime: "08:00", JitterSeconds: -1}, random: validRandom},
		{name: "jitter above configured maximum", state: model.ChannelCheckinState{TimeZone: "UTC", DailyTime: "08:00", JitterSeconds: 7201}, random: validRandom},
		{name: "jitter not measured in whole minutes", state: model.ChannelCheckinState{TimeZone: "UTC", DailyTime: "08:00", JitterSeconds: 59}, random: validRandom},
		{name: "nil random source", state: valid},
		{name: "negative random result", state: valid, random: func() float64 { return -0.1 }},
		{name: "one is outside random range", state: valid, random: func() float64 { return 1 }},
		{name: "NaN random result", state: valid, random: func() float64 { return math.NaN() }},
		{name: "infinite random result", state: valid, random: func() float64 { return math.Inf(1) }},
		{name: "scheduled day without timestamp", state: model.ChannelCheckinState{TimeZone: "UTC", DailyTime: "08:00", ScheduledDay: "2026-03-04"}, random: validRandom},
		{name: "timestamp without scheduled day", state: model.ChannelCheckinState{TimeZone: "UTC", DailyTime: "08:00", NextRunAt: 1772611200}, random: validRandom},
		{name: "invalid persisted scheduled day", state: model.ChannelCheckinState{TimeZone: "UTC", DailyTime: "08:00", ScheduledDay: "2026-02-30", NextRunAt: 1772611200}, random: validRandom},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, _, err := NextChannelCheckinRun(test.state, now, test.random)
			assert.Error(t, err)
		})
	}
}
