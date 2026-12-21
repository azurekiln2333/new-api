package model

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/logger"
)

// A pre-restore safety snapshot is a completed backup record. When the restore
// replaces the ops_backups metadata table itself, the snapshot's row from the
// archive could disappear or be replaced by an older row of the same id. This
// file makes sure the snapshot record survives the restore as a normal,
// completed, encrypted record, so the operator can restore it again from the
// archive list.

// OpsBackupSafetyTrigger marks the trigger of a pre-restore safety snapshot.
const OpsBackupSafetyTrigger = "safety"

// EnsureOpsBackupSafetyRecord re-inserts (or repairs) the completed record of a
// safety snapshot after a restore replaced the primary data. The archive file
// and key file are already on disk; only the metadata row may have been
// replaced by the restored archive's ops_backups snapshot.
func EnsureOpsBackupSafetyRecord(ctx context.Context, snapshot *OpsBackup) error {
	if DB == nil {
		return ErrProxyStorage
	}
	if snapshot == nil || !ValidOpsBackupID(snapshot.Id) {
		return ErrOpsBackupNotFound
	}
	row := *snapshot
	row.TriggeredBy = OpsBackupSafetyTrigger
	row.Status = OpsBackupStatusCompleted
	row.Encrypted = true
	row.RestoreStatus = ""
	row.RestoreError = ""
	row.RestoreStartedAt = 0
	row.RestoredAt = 0
	row.PurgeStartedAt = 0
	if row.CreatedAt == 0 {
		row.CreatedAt = time.Now().Unix()
	}
	if row.StartedAt == 0 {
		row.StartedAt = row.CreatedAt
	}
	if row.FinishedAt == 0 {
		row.FinishedAt = row.StartedAt
	}
	return DB.WithContext(ctx).Session(&gorm.Session{Logger: auditDirectLogger()}).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "id"}},
		DoUpdates: clause.AssignmentColumns([]string{"status", "size_bytes", "sha256", "schema_version", "database_type", "encrypted", "redacted_fields", "triggered_by", "retention_days", "finished_at", "expires_at", "error_msg", "restore_status", "restore_error", "restore_started_at", "restored_at", "purge_started_at"}),
	}).Create(&row).Error
}

// RecordOpsBackupAuditDirect writes one ops backup audit event on the current
// primary database immediately, without the outbox: the event must be in the
// database a later restore leaves behind, and the outbox worker must not be
// needed while maintenance holds request traffic. The draft goes through the
// same secret redaction as every other audit event.
func RecordOpsBackupAuditDirect(ctx context.Context, draft AuditEventDraft) error {
	if DB == nil {
		return ErrProxyStorage
	}
	redactAuditDraftSecrets(&draft, true)
	var entry AuditLog
	if draft.Other != nil {
		entry.Other = *draft.Other
		entry.Other.ReferenceProof = nil
	}
	if draft.ParamsJson != "" {
		var params AuditFields
		if err := common.UnmarshalJsonStr(draft.ParamsJson, &params); err == nil {
			entry.Other.Op = &AuditOperation{Action: draft.Action, Params: params}
		}
	}
	eventTime := draft.CreatedAt
	if eventTime <= 0 {
		eventTime = GetDBTimestamp(DB)
	}
	entry.EventId = draft.EventId
	entry.CreatedAt = eventTime
	entry.AuthMethod = draft.AuthMethod
	entry.TokenRef = draft.TokenRef
	entry.UserId = draft.ActorUserId
	entry.Username = draft.ActorUsername
	entry.ActorRole = draft.ActorRole
	entry.ActorEmail = draft.ActorEmail
	entry.CredentialMasked = draft.CredentialMasked
	entry.LatencyMs = draft.LatencyMs
	entry.Category = draft.Category
	entry.Action = draft.Action
	entry.Content = draft.Content
	entry.Ip = draft.Ip
	entry.UserAgent = draft.UserAgent
	entry.Method = draft.Method
	entry.Route = draft.Route
	entry.Status = draft.Status
	entry.Success = draft.Success
	entry.RequestId = draft.RequestId
	if entry.EventId == "" {
		entry.EventId = common.NewRequestId()
	}
	if entry.Category == "" {
		entry.Category = AuditCategoryOperation
	}
	RedactAuditSecrets(&entry)
	return DB.WithContext(ctx).Session(&gorm.Session{Logger: auditDirectLogger()}).Create(&entry).Error
}

// auditDirectLogger returns a discard logger for metadata writes that may run
// while the primary pool is being swapped.
func auditDirectLogger() logger.Interface { return newGormConfig(false).Logger }

// migrateOpsBackupRestoreStateColumns upgrades an ops_backups table created
// by an earlier build that named the restore start column restore_started: the
// controller and the model map write restore_started_at, so the column must
// exist under that name before the first restore progress update on MySQL and
// PostgreSQL (SQLite AutoMigrate adds it the same way).
func migrateOpsBackupRestoreStateColumns(db *gorm.DB) error {
	if db == nil || !db.Migrator().HasTable(&OpsBackup{}) {
		return nil
	}
	if db.Migrator().HasColumn(&OpsBackup{}, "restore_started_at") {
		return nil
	}
	if !db.Migrator().HasColumn(&OpsBackup{}, "restore_started") {
		return nil
	}
	switch common.MainDatabaseType() {
	case common.DatabaseTypePostgreSQL:
		return db.Exec(`ALTER TABLE ops_backups RENAME COLUMN restore_started TO restore_started_at`).Error
	case common.DatabaseTypeMySQL:
		return db.Exec(`ALTER TABLE ops_backups CHANGE COLUMN restore_started restore_started_at bigint NOT NULL DEFAULT 0`).Error
	default:
		return db.Exec(`ALTER TABLE ops_backups RENAME COLUMN restore_started TO restore_started_at`).Error
	}
}

// OpsBackupIsDuplicate reports whether err is a duplicate-key style conflict
// from any supported dialect or an operation-lock conflict.
func OpsBackupIsDuplicate(err error) bool {
	if err == nil {
		return false
	}
	message := strings.ToLower(err.Error())
	return errors.Is(err, ErrSystemOperationLocked) || strings.Contains(message, "duplicate") || strings.Contains(message, "unique")
}
