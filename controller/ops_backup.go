package controller

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"

	"github.com/gin-gonic/gin"
)

// Ops backup maintenance API. Every route is root-only and browser-session
// only (the router declares them as session routes); every mutation consumes
// a fresh root security proof bound to the exact archive id, cleanup marker or
// day value. Download and restore use different verification scopes, so a
// proof minted for one can never be replayed against the other. No JSON
// endpoint returns archive bytes; only the download route streams them, after
// its own proof was consumed.

const (
	opsBackupLockTTL             = 30 * time.Minute
	opsBackupCreateReason        = "backup_create"
	opsBackupCleanupReason       = "backup_cleanup"
	opsBackupRestoreReason       = "backup_restore"
	opsBackupTriggeredManual     = "manual"
	opsBackupTriggeredPreRestore = model.OpsBackupSafetyTrigger

	opsBackupActionCreate    = "ops.backup.create"
	opsBackupActionRestore   = "ops.backup.restore"
	opsBackupActionDownload  = "ops.backup.download"
	opsBackupActionDelete    = "ops.backup.delete"
	opsBackupActionRetention = "ops.backup.retention"
	opsBackupActionCleanup   = "ops.backup.cleanup"

	opsBackupStageProof         = "proof"
	opsBackupStageLock          = "lock"
	opsBackupStagePrecheck      = "precheck"
	opsBackupStageMaintenance   = "maintenance"
	opsBackupStageSnapshot      = "snapshot"
	opsBackupStageRestore       = "restore"
	opsBackupStageReopen        = "reopen"
	opsBackupStageCompleted     = "completed"
	opsBackupStateStorageDown   = "storage_unavailable"
	opsBackupStateDialectUnused = "dialect_unsupported"
)

// opsBackupSession requires a live root browser session. Dashboard bearer
// sessions are explicit Authorization headers, so cookie-only CSRF cannot
// authorize them.
func opsBackupSession(c *gin.Context) bool {
	c.Header("Cache-Control", "no-store")
	identity, session := middleware.GetSessionAuthIdentity(c)
	if !session || c.GetInt("role") != common.RoleRootUser {
		common.ApiErrorStatus(c, http.StatusForbidden, common.NewMessage("Unauthorized, insufficient privileges"))
		return false
	}
	_, user, err := service.ValidateLoginSession(identity)
	if err != nil || user.Role != common.RoleRootUser {
		common.ApiErrorStatus(c, http.StatusForbidden, common.NewMessage("Unauthorized, insufficient privileges"))
		return false
	}
	return true
}

func opsBackupRetentionDays() int {
	return operation_setting.OpsBackupRetentionDays()
}

func opsBackupTrimmedError(err error) string {
	if err == nil {
		return ""
	}
	// Stored error messages carry only the fixed state code. Driver, directory
	// and archive text never reach the record, the API or the UI.
	if code := opsBackupStateCode(err); service.OpsBackupIsSafeStateCode(code) && code != "missing" {
		return code
	}
	return "corrupt"
}

func opsBackupExpiry(now int64, retentionDays int) int64 {
	return service.OpsBackupExpiry(now, retentionDays)
}

// opsBackupFailure writes a fixed error code and message. Internal error
// text (driver errors, filesystem paths) is never sent to the client.
func opsBackupFailure(c *gin.Context, status int, code string) {
	common.ApiErrorStatus(c, status, common.NewMessage("The operation could not be completed."), gin.H{"code": code})
}

func opsBackupRecord(c *gin.Context) (*model.OpsBackup, bool) {
	id := c.Param("id")
	if !model.ValidOpsBackupID(id) {
		opsBackupFailure(c, http.StatusNotFound, "OPS_BACKUP_NOT_FOUND")
		return nil, false
	}
	record, err := model.GetOpsBackup(c.Request.Context(), id)
	if err != nil {
		if errors.Is(err, model.ErrOpsBackupNotFound) {
			opsBackupFailure(c, http.StatusNotFound, "OPS_BACKUP_NOT_FOUND")
			return nil, false
		}
		opsBackupFailure(c, http.StatusInternalServerError, "OPS_BACKUP_STORAGE")
		return nil, false
	}
	return record, true
}

// opsBackupArchiveProof verifies a root security proof bound to one archive
// id (or the cleanup marker) under the given scope. On failure it already
// wrote the response and returns false.
func opsBackupArchiveProof(c *gin.Context, scope, id string) bool {
	proofContext, err := common.Marshal(service.OpsBackupArchiveContext{BackupID: id})
	if err != nil {
		opsBackupFailure(c, http.StatusInternalServerError, "OPS_BACKUP_STORAGE")
		return false
	}
	if middleware.RequireSecurityProof(c, service.VerificationOperation{Scope: scope, Context: proofContext}) == nil {
		return false
	}
	return true
}

// opsBackupCreateProof verifies the creation proof: it binds the retention
// day value the server will actually apply, so a proof confirmed for one
// retention cannot create a backup with another.
func opsBackupCreateProof(c *gin.Context, retentionDays int) bool {
	proofContext, err := common.Marshal(service.OpsBackupCreateContext{RetentionDays: retentionDays})
	if err != nil {
		opsBackupFailure(c, http.StatusInternalServerError, "OPS_BACKUP_STORAGE")
		return false
	}
	if middleware.RequireSecurityProof(c, service.VerificationOperation{Scope: service.VerificationScopeOpsBackupCreate, Context: proofContext}) == nil {
		return false
	}
	return true
}

// opsBackupView is the API view of one backup record. It never carries the
// archive body; RedactedFields is not serialized on the model at all.
type opsBackupView struct {
	model.OpsBackup
	ExpiresAtTime string `json:"expires_at_time,omitempty"`
	FinishedTime  string `json:"finished_at_time,omitempty"`
}

func opsBackupViewOf(record model.OpsBackup) opsBackupView {
	view := opsBackupView{OpsBackup: record}
	if record.ExpiresAt > 0 {
		view.ExpiresAtTime = time.Unix(record.ExpiresAt, 0).UTC().Format(time.RFC3339)
	}
	if record.FinishedAt > 0 {
		view.FinishedTime = time.Unix(record.FinishedAt, 0).UTC().Format(time.RFC3339)
	}
	return view
}

func ListOpsBackups(c *gin.Context) {
	if !opsBackupSession(c) {
		return
	}
	records, err := model.ListOpsBackups(c.Request.Context())
	if err != nil {
		opsBackupFailure(c, http.StatusInternalServerError, "OPS_BACKUP_STORAGE")
		return
	}
	views := make([]opsBackupView, 0, len(records))
	for i := range records {
		views = append(views, opsBackupViewOf(records[i]))
	}
	lock, _ := model.DescribeSystemOperationLock(c.Request.Context())
	common.ApiSuccess(c, gin.H{
		"items":                  views,
		"retention_days":         opsBackupRetentionDays(),
		"default_retention_days": service.OpsBackupDefaultRetentionDays,
		"retention_max_days":     model.OpsBackupRetentionMaxDays,
		"active_operation":       lock,
		"key_configured":         service.OpsBackupKeyConfigured(),
	})
}

func GetOpsBackup(c *gin.Context) {
	if !opsBackupSession(c) {
		return
	}
	record, ok := opsBackupRecord(c)
	if !ok {
		return
	}
	view := opsBackupViewOf(*record)
	meta, err := service.InspectOpsBackupArchive(c.Request.Context(), record.Id, record.SHA256)
	if err != nil {
		if record.Status == model.OpsBackupStatusCompleted {
			view.ErrorMsg = opsBackupStateCode(err)
		}
		common.ApiSuccess(c, gin.H{"backup": view})
		return
	}
	common.ApiSuccess(c, gin.H{"backup": view, "manifest": meta})
}

// opsBackupStateCode maps an archive error to the fixed state code the UI
// shows; raw error text never leaves the server or a stored record.
func opsBackupStateCode(err error) string {
	switch {
	case errors.Is(err, service.ErrOpsBackupArchiveChecksum):
		return "checksum_mismatch"
	case errors.Is(err, service.ErrOpsBackupArchiveVersion):
		return "unsupported_version"
	case errors.Is(err, service.ErrOpsBackupArchiveCorrupt):
		return "tampered"
	case errors.Is(err, service.ErrOpsBackupPasswordRequired):
		return "password_required"
	case errors.Is(err, service.ErrOpsBackupKeyNotFound):
		return "key_not_configured"
	case errors.Is(err, service.ErrOpsBackupKeyMissing):
		return "key_file_missing"
	case errors.Is(err, service.ErrOpsBackupKeyInvalid):
		return "key_mismatch"
	case errors.Is(err, model.ErrOpsBackupNotFound):
		return "missing"
	default:
		return "corrupt"
	}
}

// decodeOpsBackupRetention parses an optional retention override. nil means
// no override.
func decodeOpsBackupRetention(c *gin.Context) (*int, bool) {
	var request struct {
		RetentionDays *int `json:"retention_days"`
	}
	if c.Request.Body == nil {
		return nil, true
	}
	if err := common.DecodeJson(c.Request.Body, &request); err != nil {
		opsBackupFailure(c, http.StatusBadRequest, "OPS_BACKUP_INVALID")
		return nil, false
	}
	if request.RetentionDays == nil {
		return nil, true
	}
	if *request.RetentionDays < 0 || *request.RetentionDays > model.OpsBackupRetentionMaxDays {
		opsBackupFailure(c, http.StatusBadRequest, "OPS_BACKUP_INVALID")
		return nil, false
	}
	return request.RetentionDays, true
}

func CreateOpsBackup(c *gin.Context) {
	if !opsBackupSession(c) {
		return
	}
	override, ok := decodeOpsBackupRetention(c)
	if !ok {
		return
	}
	retentionDays := opsBackupRetentionDays()
	if override != nil {
		retentionDays = *override
	}
	if !opsBackupCreateProof(c, retentionDays) {
		return
	}
	if !service.OpsBackupKeyConfigured() {
		opsBackupFailure(c, http.StatusConflict, "OPS_BACKUP_KEY_NOT_CONFIGURED")
		return
	}
	id, err := service.NewOpsBackupID()
	if err != nil {
		opsBackupFailure(c, http.StatusInternalServerError, "OPS_BACKUP_STORAGE")
		return
	}
	ctx := c.Request.Context()
	owner := common.NewRequestId()
	lock, err := model.AcquireSystemOperationLock(ctx, owner, opsBackupCreateReason, opsBackupLockTTL)
	if err != nil {
		opsBackupFailure(c, http.StatusConflict, "OPS_BACKUP_LOCKED")
		return
	}
	defer lock.Release()
	now := common.GetTimestamp()
	record := &model.OpsBackup{
		Id:            id,
		FileName:      id + ".naibackup",
		Status:        model.OpsBackupStatusRunning,
		SchemaVersion: model.OpsBackupSchemaVersion,
		DatabaseType:  service.OpsBackupDatabaseType(),
		Encrypted:     true,
		TriggeredBy:   opsBackupTriggeredManual,
		RetentionDays: retentionDays,
		StartedAt:     now,
		CreatedAt:     now,
	}
	if err := model.OpsBackupCreateRecord(ctx, record); err != nil {
		opsBackupFailure(c, http.StatusInternalServerError, "OPS_BACKUP_STORAGE")
		return
	}
	password := service.OpsBackupPassword()
	dataKey, header, keyErr := service.OpsBackupPrepareKey(id, password)
	if keyErr != nil {
		_ = model.OpsBackupFinishRecord(ctx, id, model.OpsBackupStatusRunning, model.OpsBackupStatusFailed, map[string]any{
			"error_message": "archive key unavailable", "finished_at": common.GetTimestamp(),
		})
		code := "OPS_BACKUP_KEY_NOT_CONFIGURED"
		if errors.Is(keyErr, service.ErrOpsBackupKeyInvalid) {
			code = "OPS_BACKUP_KEY_INVALID"
		}
		opsBackupFailure(c, http.StatusConflict, code)
		return
	}
	layoutDir, layoutErr := service.OpsBackupCreateLayout(id)
	var manifest *service.OpsBackupManifest
	var sha256 string
	var size int64
	if layoutErr == nil {
		size, err = model.SaveOpsBackupArchive(id, func(writer io.Writer) error {
			var exportErr error
			manifest, _, sha256, exportErr = service.ExportOpsBackup(ctx, writer, service.OpsBackupExportOptions{
				ArchiveID: id, DataKey: dataKey, Header: header, LayoutDir: layoutDir,
			})
			return exportErr
		})
	} else {
		err = layoutErr
	}
	finished := common.GetTimestamp()
	if err != nil {
		trimmed := opsBackupTrimmedError(err)
		_ = model.DeleteOpsBackupArchive(id)
		service.OpsBackupDiscardKey(id)
		_ = model.OpsBackupFinishRecord(ctx, id, model.OpsBackupStatusRunning, model.OpsBackupStatusFailed, map[string]any{
			"error_message": trimmed, "finished_at": finished,
		})
		record.Status = model.OpsBackupStatusFailed
		record.ErrorMsg = trimmed
		record.FinishedAt = finished
		recordOpsBackupAudit(c, opsBackupActionCreate, map[string]any{
			"backup_id": id, "success": false, "stage": "export",
		})
		opsBackupFailure(c, http.StatusInternalServerError, "OPS_BACKUP_EXPORT_FAILED")
		return
	}
	expiresAt := opsBackupExpiry(finished, retentionDays)
	schemaVersion := model.OpsBackupSchemaVersion
	redacted := ""
	if manifest != nil {
		if manifest.SchemaVersion > 0 {
			schemaVersion = manifest.SchemaVersion
		}
		if body, err := common.Marshal(manifest.Redacted); err == nil {
			redacted = string(body)
		}
	}
	if err := model.OpsBackupFinishRecord(ctx, id, model.OpsBackupStatusRunning, model.OpsBackupStatusCompleted, map[string]any{
		"status":          model.OpsBackupStatusCompleted,
		"size_bytes":      size,
		"sha256":          sha256,
		"schema_version":  schemaVersion,
		"redacted_fields": redacted,
		"finished_at":     finished,
		"expires_at":      expiresAt,
	}); err != nil {
		_ = model.DeleteOpsBackupArchive(id)
		service.OpsBackupDiscardKey(id)
		opsBackupFailure(c, http.StatusInternalServerError, "OPS_BACKUP_STORAGE")
		return
	}
	record.Status = model.OpsBackupStatusCompleted
	record.SizeBytes = size
	record.SHA256 = sha256
	record.SchemaVersion = schemaVersion
	record.RedactedFields = redacted
	record.FinishedAt = finished
	record.ExpiresAt = expiresAt
	params := map[string]any{
		"backup_id":      id,
		"size_bytes":     size,
		"retention_days": retentionDays,
		"success":        true,
	}
	if manifest != nil {
		params["table_count"] = manifest.TableCount
		params["row_count"] = manifest.RowCount
	}
	recordOpsBackupAudit(c, opsBackupActionCreate, params)
	common.ApiSuccess(c, opsBackupViewOf(*record))
}

func DownloadOpsBackup(c *gin.Context) {
	if !opsBackupSession(c) {
		return
	}
	record, ok := opsBackupRecord(c)
	if !ok {
		return
	}
	if record.Status != model.OpsBackupStatusCompleted {
		opsBackupFailure(c, http.StatusConflict, "OPS_BACKUP_NOT_READY")
		return
	}
	// Download has its own scope: a restore proof cannot be replayed here and
	// a download proof cannot authorize a restore.
	if !opsBackupArchiveProof(c, service.VerificationScopeOpsBackupDownload, record.Id) {
		return
	}
	file, size, err := model.OpenOpsBackupArchiveInfo(record.Id)
	if err != nil {
		if errors.Is(err, model.ErrOpsBackupNotFound) {
			opsBackupFailure(c, http.StatusNotFound, "OPS_BACKUP_NOT_FOUND")
			return
		}
		opsBackupFailure(c, http.StatusInternalServerError, "OPS_BACKUP_STORAGE")
		return
	}
	defer file.Close()
	c.Header("Content-Type", "application/octet-stream")
	c.Header("Content-Disposition", `attachment; filename="`+record.Id+`.naibackup"`)
	c.Header("Content-Length", strconv.FormatInt(size, 10))
	c.Header("X-Content-Type-Options", "nosniff")
	c.Status(http.StatusOK)
	written, err := io.Copy(c.Writer, file)
	if err != nil {
		common.SysLog(common.LogText("ops backup download interrupted: %s", err.Error()))
		recordOpsBackupAuditOutcome(c, opsBackupActionDownload, map[string]any{"backup_id": record.Id, "size_bytes": written, "success": false}, false)
		return
	}
	recordOpsBackupAudit(c, opsBackupActionDownload, map[string]any{"backup_id": record.Id, "size_bytes": size})
}

// RestoreOpsBackup restores one archive:
//
//  1. proof (restore scope, bound to the archive id), global maintenance lock
//  2. read-only precheck: checksum, key, full chunk authentication, manifest,
//     schema compatibility and database capabilities. A failure leaves the
//     database, process caches and request traffic untouched.
//  3. maintenance mode pauses new requests; accepted work drains
//  4. pre-restore safety snapshot (a normal encrypted archive) is created and
//     verified readable
//  5. the primary pool is closed and reopened with the restored rows inside
//     one transaction; sequences advance and session state is restored
//  6. the pool reopens, migrates, loads options and caches and is health
//     checked; the safety snapshot record and the outcome are written and the
//     outcome is verified to be the terminal state of both the restore and
//     the safety snapshot.
func RestoreOpsBackup(c *gin.Context) {
	if !opsBackupSession(c) {
		return
	}
	record, ok := opsBackupRecord(c)
	if !ok {
		return
	}
	if record.RestoreStatus == model.OpsBackupRestoreRunning {
		opsBackupFailure(c, http.StatusConflict, "OPS_BACKUP_RESTORE_RUNNING")
		return
	}
	if !opsBackupArchiveProof(c, service.VerificationScopeOpsBackupRestore, record.Id) {
		return
	}
	ctx := c.Request.Context()
	lock, err := model.AcquireSystemOperationLock(ctx, common.NewRequestId(), opsBackupRestoreReason, opsBackupLockTTL)
	if err != nil {
		opsBackupFailure(c, http.StatusConflict, "OPS_BACKUP_LOCKED")
		return
	}
	defer lock.Release()

	if state := opsBackupRestoreHTTPState(record); state != "" {
		opsBackupFailure(c, opsBackupRestoreHTTPStatus(state), state)
		return
	}
	password := service.OpsBackupPassword()
	plan, state := service.OpsBackupRestorePrecheck(ctx, record.Id, record.SHA256, password)
	if state != "" {
		recordOpsBackupAudit(c, opsBackupActionRestore, map[string]any{
			"backup_id": record.Id, "success": false, "stage": opsBackupStagePrecheck, "state": state,
		})
		opsBackupFailure(c, opsBackupRestoreHTTPStatus(state), state)
		return
	}

	started := common.GetTimestamp()
	if err := model.OpsBackupUpdate(ctx, lock, record.Id, []string{model.OpsBackupStatusCompleted}, map[string]any{
		"restore_status":     model.OpsBackupRestoreRunning,
		"restore_started_at": started,
		"restore_error":      "",
	}); err != nil {
		code := "OPS_BACKUP_STORAGE"
		if errors.Is(err, model.ErrOpsBackupLockLost) || errors.Is(err, model.ErrSystemOperationLocked) {
			code = "OPS_BACKUP_LOCKED"
		}
		opsBackupFailure(c, http.StatusConflict, code)
		return
	}

	finishFailed := func(stage, code string) {
		// Best effort: the record row may have been replaced by the restored
		// archive's own metadata. The audit event is written on the current
		// primary database so it survives the restored state.
		_ = model.OpsBackupUpdate(ctx, nil, record.Id, nil, map[string]any{
			"restore_status": model.OpsBackupRestoreFailed,
			"restore_error":  code,
			"restored_at":    common.GetTimestamp(),
		})
		recordOpsBackupAudit(c, opsBackupActionRestore, map[string]any{
			"backup_id": record.Id, "success": false, "stage": stage, "state": code,
		})
		opsBackupFailure(c, http.StatusInternalServerError, code)
	}

	leave := model.EnterOpsBackupMaintenance(model.SystemOperationLockBackupRestore)
	maintained := true
	defer func() {
		if maintained {
			leave()
		}
	}()
	drainCtx, cancelDrain := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	drainErr := model.WaitOpsBackupMaintenanceDrain(drainCtx)
	cancelDrain()
	if drainErr != nil {
		leave()
		maintained = false
		finishFailed(opsBackupStageMaintenance, "OPS_BACKUP_RESTORE_BUSY")
		return
	}

	safety, err := service.CreateOpsBackupSafetySnapshot(ctx, lock, record.Id)
	if err != nil {
		leave()
		maintained = false
		finishFailed(opsBackupStageSnapshot, "OPS_BACKUP_SNAPSHOT_FAILED")
		return
	}
	if err := service.OpsBackupSafetySnapshotComplete(ctx, safety.Record); err != nil {
		leave()
		maintained = false
		finishFailed(opsBackupStageSnapshot, "OPS_BACKUP_SNAPSHOT_UNREADABLE")
		return
	}

	// Closing the primary pool ends the process-local caches; the raw request
	// writer is flushed first so no accepted body is written mid-restore.
	closeCtx, cancelClose := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	closeErr := model.CloseMainDBForRestore(closeCtx)
	cancelClose()
	if closeErr != nil {
		leave()
		maintained = false
		finishFailed(opsBackupStageMaintenance, "OPS_BACKUP_RESTORE_BUSY")
		return
	}
	restoreErr := func() error {
		if _, err := model.ReopenMainDBAfterRestore(); err != nil {
			return err
		}
		return service.RestoreOpsBackupPrechecked(ctx, record.Id, password, plan)
	}()
	if restoreErr != nil {
		// The primary pool must be usable again before the failure is reported.
		_, _ = model.ReopenMainDBAfterRestore()
		_ = model.ReopenLogDBAfterRestore()
		leave()
		maintained = false
		finishFailed(opsBackupStageRestore, "OPS_BACKUP_RESTORE_FAILED")
		return
	}
	if stage, err := model.FinalizeMainDBAfterRestore(); err != nil {
		leave()
		maintained = false
		finishFailed(opsBackupStageReopen, "OPS_BACKUP_REOPEN_FAILED_"+string(stage))
		return
	}
	_ = model.ReopenLogDBAfterRestore()
	finished := common.GetTimestamp()

	// The restored archive's ops_backups table may not contain (or may hold an
	// older version of) this restore's records. Write the terminal state of
	// the restored record and the safety snapshot explicitly, then verify both
	// rows to prove the restore reached its terminal state.
	_ = model.OpsBackupUpdate(ctx, nil, record.Id, nil, map[string]any{
		"restore_status":     model.OpsBackupRestoreCompleted,
		"restore_error":      "",
		"restored_at":        finished,
		"restore_started_at": started,
		"status":             model.OpsBackupStatusCompleted,
	})
	safetyRecord := *safety.Record
	safetyRecord.RestoreStatus = model.OpsBackupRestoreCompleted
	safetyRecord.RestoredAt = 0
	safetyRecord.RestoreError = ""
	if err := model.EnsureOpsBackupSafetyRecord(ctx, &safetyRecord); err != nil {
		common.SysError(common.LogText("failed to persist safety snapshot record %s: %s", safety.Record.Id, opsBackupTrimmedError(err)))
	}
	restored, verifyErr := model.GetOpsBackup(ctx, record.Id)
	restoredOK := verifyErr == nil && restored.RestoreStatus == model.OpsBackupRestoreCompleted && restored.RestoredAt == finished
	safetyRow, safetyErr := model.GetOpsBackup(ctx, safety.Record.Id)
	safetyOK := safetyErr == nil && safetyRow.Status == model.OpsBackupStatusCompleted && safetyRow.TriggeredBy == opsBackupTriggeredPreRestore
	leave()
	maintained = false
	if !restoredOK || !safetyOK {
		recordOpsBackupAudit(c, opsBackupActionRestore, map[string]any{
			"backup_id": record.Id, "snapshot_id": safety.Record.Id, "success": false, "stage": opsBackupStageReopen, "state": "OPS_BACKUP_STATE_UNVERIFIED",
		})
		opsBackupFailure(c, http.StatusInternalServerError, "OPS_BACKUP_STATE_UNVERIFIED")
		return
	}
	recordOpsBackupAudit(c, opsBackupActionRestore, map[string]any{
		"backup_id":   record.Id,
		"snapshot_id": safety.Record.Id,
		"success":     true,
		"stage":       opsBackupStageCompleted,
	})
	common.ApiSuccess(c, gin.H{
		"backup_id":   record.Id,
		"snapshot_id": safety.Record.Id,
		"restored_at": finished,
	})
}

// opsBackupRestoreHTTPState returns a conflict state when the record cannot
// be restored, or "".
func opsBackupRestoreHTTPState(record *model.OpsBackup) string {
	if record.Status != model.OpsBackupStatusCompleted {
		return "OPS_BACKUP_NOT_READY"
	}
	if !record.Encrypted {
		return "OPS_BACKUP_UNSUPPORTED_VERSION"
	}
	return ""
}

func opsBackupRestoreHTTPStatus(state string) int {
	switch state {
	case "missing":
		return http.StatusNotFound
	case "checksum_mismatch", "corrupt", "tampered", "key_invalid", "key_mismatch", "key_file_missing", "key_file_invalid",
		"password_required", "password_wrong", "key_not_configured", "incompatible_schema", "unsupported_version",
		"permission_denied", "database_unavailable", "storage_unavailable", "dialect_unsupported", "unreadable":
		return http.StatusConflict
	default:
		return http.StatusConflict
	}
}

func DeleteOpsBackup(c *gin.Context) {
	if !opsBackupSession(c) {
		return
	}
	record, ok := opsBackupRecord(c)
	if !ok {
		return
	}
	// A record that is still being written or restored is never deletable:
	// the writer would otherwise finish against a vanished row.
	if record.Status == model.OpsBackupStatusRunning {
		opsBackupFailure(c, http.StatusConflict, "OPS_BACKUP_RESTORE_RUNNING")
		return
	}
	if record.RestoreStatus == model.OpsBackupRestoreRunning {
		opsBackupFailure(c, http.StatusConflict, "OPS_BACKUP_RESTORE_RUNNING")
		return
	}
	if !opsBackupArchiveProof(c, service.VerificationScopeOpsBackupDelete, record.Id) {
		return
	}
	ctx := c.Request.Context()
	lock, err := model.AcquireSystemOperationLock(ctx, common.NewRequestId(), opsBackupCleanupReason, opsBackupLockTTL)
	if err != nil {
		opsBackupFailure(c, http.StatusConflict, "OPS_BACKUP_LOCKED")
		return
	}
	defer lock.Release()
	if err := model.DeleteOpsBackup(ctx, lock, record.Id); err != nil {
		switch {
		case errors.Is(err, model.ErrOpsBackupNotFound):
			opsBackupFailure(c, http.StatusNotFound, "OPS_BACKUP_NOT_FOUND")
		case errors.Is(err, model.ErrSystemOperationLocked):
			opsBackupFailure(c, http.StatusConflict, "OPS_BACKUP_RESTORE_RUNNING")
		default:
			opsBackupFailure(c, http.StatusInternalServerError, "OPS_BACKUP_STORAGE")
		}
		return
	}
	recordOpsBackupAudit(c, opsBackupActionDelete, map[string]any{"backup_id": record.Id})
	common.ApiSuccess(c, gin.H{"id": record.Id})
}

func CleanupOpsBackups(c *gin.Context) {
	if !opsBackupSession(c) {
		return
	}
	if !opsBackupArchiveProof(c, service.VerificationScopeOpsBackupDelete, service.OpsBackupCleanupProofID) {
		return
	}
	ctx := c.Request.Context()
	lock, err := model.AcquireSystemOperationLock(ctx, common.NewRequestId(), opsBackupCleanupReason, opsBackupLockTTL)
	if err != nil {
		opsBackupFailure(c, http.StatusConflict, "OPS_BACKUP_LOCKED")
		return
	}
	defer lock.Release()
	removed, err := model.CleanupExpiredOpsBackups(ctx, common.GetTimestamp())
	if err != nil {
		recordOpsBackupAudit(c, opsBackupActionCleanup, map[string]any{"removed_count": len(removed), "success": false})
		opsBackupFailure(c, http.StatusInternalServerError, "OPS_BACKUP_CLEANUP_INCOMPLETE")
		return
	}
	recordOpsBackupAudit(c, opsBackupActionCleanup, map[string]any{"removed_count": len(removed), "removed_ids": removed, "success": true})
	common.ApiSuccess(c, gin.H{"removed_count": len(removed), "removed_ids": removed})
}

func UpdateOpsBackupRetention(c *gin.Context) {
	if !opsBackupSession(c) {
		return
	}
	var request struct {
		RetentionDays *int `json:"retention_days"`
	}
	if err := common.DecodeJson(c.Request.Body, &request); err != nil || request.RetentionDays == nil {
		opsBackupFailure(c, http.StatusBadRequest, "OPS_BACKUP_INVALID")
		return
	}
	days := *request.RetentionDays
	if days < 0 || days > model.OpsBackupRetentionMaxDays {
		opsBackupFailure(c, http.StatusBadRequest, "OPS_BACKUP_INVALID")
		return
	}
	proofContext, err := common.Marshal(service.OpsBackupRetentionContext{RetentionDays: days})
	if err != nil {
		opsBackupFailure(c, http.StatusInternalServerError, "OPS_BACKUP_STORAGE")
		return
	}
	if middleware.RequireSecurityProof(c, service.VerificationOperation{Scope: service.VerificationScopeOpsBackupRetention, Context: proofContext}) == nil {
		return
	}
	value := strconv.Itoa(days)
	params := map[string]any{"key": operation_setting.OpsBackupRetentionDaysOptionKey, "retention_days": days}
	if changes := auditChangedSettings(map[string]string{operation_setting.OpsBackupRetentionDaysOptionKey: value}); len(changes) > 0 {
		params["changed_settings"] = changes
	}
	draft := buildAuditDraft(snapshotAuditActor(c), opsBackupActionRetention, params)
	if err := model.UpdateOpsBackupRetentionOptions(c.Request.Context(),
		[]model.Option{{Key: operation_setting.OpsBackupRetentionDaysOptionKey, Value: value}}, draft); err != nil {
		opsBackupFailure(c, http.StatusInternalServerError, "OPS_BACKUP_STORAGE")
		return
	}
	// The option write already enqueued the retention audit event with its
	// real outcome; recording a second one here would double count the change.
	common.ApiSuccess(c, gin.H{"retention_days": days})
}

// recordOpsBackupAudit writes one ops backup audit event directly on the
// current primary connection. Params carry only ids, counts, stages and fixed
// state codes, never archive content or secret material. A failure is logged
// but never turns a completed operation into an error response.
func recordOpsBackupAudit(c *gin.Context, action string, params map[string]any) {
	success := true
	if value, ok := params["success"].(bool); ok {
		success = value
	}
	recordOpsBackupAuditOutcome(c, action, params, success)
}

// recordOpsBackupAuditOutcome writes one ops backup audit event with the real
// outcome. A failed stage is recorded as a failed event, never as a success.
func recordOpsBackupAuditOutcome(c *gin.Context, action string, params map[string]any, success bool) {
	if model.DB == nil {
		return
	}
	draft := buildAuditDraft(snapshotAuditActor(c), action, params)
	draft.Success = success
	if !success {
		draft.Status = http.StatusServiceUnavailable
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(c.Request.Context()), model.AuditDeliveryTimeout)
	defer cancel()
	if err := model.RecordOpsBackupAuditDirect(ctx, draft); err != nil {
		common.SysError(common.LogText("failed to write audit event for action %s", action))
		return
	}
	markAuditLogged(c)
}
