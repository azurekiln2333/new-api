package service

import (
	"context"
	"errors"
	"io"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/operation_setting"
)

// A pre-restore safety snapshot is a normal, encrypted, completed backup
// record with TriggeredBy "safety". It sits in the same archive list, is
// subject to the same retention, and can be restored again like any other
// archive: proving the safety snapshot restorable is therefore the same
// operation as restoring the archive it points at.

// OpsBackupSafetyTrigger marks the trigger of a pre-restore safety snapshot.
const OpsBackupSafetyTrigger = "safety"

// OpsBackupSafetySnapshotResult is the created snapshot record.
type OpsBackupSafetySnapshotResult struct {
	Record  *model.OpsBackup
	Archive string
}

// CreateOpsBackupSafetySnapshot exports the current (pre-restore) primary data
// into a completed encrypted archive record triggered by "safety" and links
// it to the restore it protects. It is called while the operator holds the
// global maintenance lock and before any data is modified.
func CreateOpsBackupSafetySnapshot(ctx context.Context, lock *model.OpsBackupLock, restoreID string) (*OpsBackupSafetySnapshotResult, error) {
	if model.DB == nil {
		return nil, model.ErrProxyStorage
	}
	id, err := NewOpsBackupID()
	if err != nil {
		return nil, err
	}
	retention := operation_setting.OpsBackupRetentionDays()
	if retention > model.OpsBackupRetentionMaxDays {
		retention = model.OpsBackupRetentionMaxDays
	}
	now := time.Now().Unix()
	record := &model.OpsBackup{
		Id:            id,
		FileName:      id + ".naibackup",
		Status:        model.OpsBackupStatusRunning,
		SchemaVersion: model.OpsBackupSchemaVersion,
		DatabaseType:  OpsBackupDatabaseType(),
		Encrypted:     true,
		TriggeredBy:   OpsBackupSafetyTrigger,
		RetentionDays: retention,
		StartedAt:     now,
		CreatedAt:     now,
		ExpiresAt:     OpsBackupExpiry(now, retention),
	}
	if err := model.OpsBackupCreateRecord(ctx, record); err != nil {
		return nil, err
	}
	password := OpsBackupPassword()
	dataKey, header, err := OpsBackupPrepareKey(id, password)
	if err != nil {
		_ = model.OpsBackupFinishRecord(ctx, id, model.OpsBackupStatusRunning, model.OpsBackupStatusFailed, map[string]any{
			"error_message": "archive key unavailable", "finished_at": time.Now().Unix(),
		})
		return nil, err
	}
	layoutDir, err := OpsBackupCreateLayout(id)
	if err != nil {
		OpsBackupDiscardKey(id)
		_ = model.OpsBackupFinishRecord(ctx, id, model.OpsBackupStatusRunning, model.OpsBackupStatusFailed, map[string]any{
			"error_message": "working directory unavailable", "finished_at": time.Now().Unix(),
		})
		return nil, err
	}
	var manifest *OpsBackupManifest
	var size int64
	var checksum string
	size, err = model.SaveOpsBackupArchive(id, func(w io.Writer) error {
		var exportErr error
		manifest, _, checksum, exportErr = ExportOpsBackup(ctx, w, OpsBackupExportOptions{
			ArchiveID: id, DataKey: dataKey, Header: header, LayoutDir: layoutDir,
		})
		return exportErr
	})
	if err != nil {
		_ = model.DeleteOpsBackupArchive(id)
		OpsBackupDiscardKey(id)
		_ = model.OpsBackupFinishRecord(ctx, id, model.OpsBackupStatusRunning, model.OpsBackupStatusFailed, map[string]any{
			"error_message": "export failed", "finished_at": time.Now().Unix(),
		})
		return nil, err
	}
	redacted := ""
	if body, err := common.Marshal(manifest.Redacted); err == nil {
		redacted = string(body)
	}
	err = model.OpsBackupUpdate(ctx, lock, id, []string{model.OpsBackupStatusRunning}, map[string]any{
		"status":          model.OpsBackupStatusCompleted,
		"size_bytes":      size,
		"sha256":          checksum,
		"redacted_fields": redacted,
		"finished_at":     time.Now().Unix(),
	})
	if err != nil {
		_ = model.DeleteOpsBackupArchive(id)
		OpsBackupDiscardKey(id)
		return nil, err
	}
	record.Status = model.OpsBackupStatusCompleted
	record.SizeBytes = size
	record.SHA256 = checksum
	record.RedactedFields = redacted
	record.FinishedAt = time.Now().Unix()
	return &OpsBackupSafetySnapshotResult{Record: record, Archive: id}, nil
}

// OpsBackupExpiry returns the expiry instant for a record finished at now:
// zero (keep until deleted) when retention is zero.
func OpsBackupExpiry(now int64, retentionDays int) int64 {
	if retentionDays <= 0 {
		return 0
	}
	return now + int64(retentionDays)*24*60*60
}

// OpsBackupLookupSafetyRecord finds the record of a stored safety snapshot by
// id, verifying it is a completed encrypted archives triggered by safety.
func OpsBackupLookupSafetyRecord(ctx context.Context, id string) (*model.OpsBackup, error) {
	record, err := model.GetOpsBackup(ctx, id)
	if err != nil {
		return nil, err
	}
	if record.TriggeredBy != OpsBackupSafetyTrigger || record.Status != model.OpsBackupStatusCompleted || !record.Encrypted {
		return nil, ErrOpsBackupNotRestorable
	}
	return record, nil
}

// OpsBackupSafetySnapshotComplete verifies a safety record's archive is
// readable again (all chunks authenticate) before the restore relies on it.
func OpsBackupSafetySnapshotComplete(ctx context.Context, record *model.OpsBackup) error {
	if record == nil {
		return ErrOpsBackupNotRestorable
	}
	if state := OpsBackupVerifyReadable(ctx, record.Id, record.SHA256, OpsBackupPassword()); state != "" {
		return errors.New("safety snapshot unreadable: " + state)
	}
	return nil
}
