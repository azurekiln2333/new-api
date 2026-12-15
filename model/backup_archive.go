package model

import (
	"context"
	"errors"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

const (
	BackupArchiveWriting = "writing"
	BackupArchiveReady = "ready"
	BackupArchiveDeleting = "deleting"
	BackupArchiveDeleted = "deleted"
)

var (
	ErrBackupArchiveState = errors.New("Backup archive record is unavailable")
	ErrBackupArchiveProtected = errors.New("Backup archive is protected by a safety or in-flight operation")
)

// Inventory is authoritative for file ownership. It contains no dump bytes,
// credentials, paths, encryption keys, inspection or authentication tokens.
// Records remain tombstones after unlink so a late writer cannot resurrect one.
type BackupArchiveRecord struct {
	ArchiveID string `gorm:"type:varchar(32);primaryKey"`
	OwnerID int64 `gorm:"not null;index:idx_backup_archive_owner"`
	Digest string `gorm:"type:varchar(64);not null"`
	TopologyDigest string `gorm:"type:varchar(64);not null"`
	SchemaDigest string `gorm:"type:varchar(64);not null"`
	FileName string `gorm:"type:varchar(48);not null"`
	CipherSHA256 string `gorm:"type:varchar(64);not null"`
	CipherBytes int64 `gorm:"not null"`
	State string `gorm:"type:varchar(16);not null;index:idx_backup_archive_retention,priority:1"`
	Revision int64 `gorm:"not null"`
	CreatedAt int64 `gorm:"not null;index:idx_backup_archive_retention,priority:2"`
	VerifiedAt int64 `gorm:"not null"`
	OperationGeneration int64 `gorm:"not null"`
	SafetyGeneration int64 `gorm:"not null"`
	FenceDigest string `gorm:"type:varchar(64);not null"`
}

func (BackupArchiveRecord) TableName() string { return "backup_archives" }

type BackupArchiveInventory struct { db *gorm.DB }

func NewBackupArchiveInventory(db *gorm.DB) (*BackupArchiveInventory, error) {
	if !systemOperationDatabase(db) { return nil, ErrSystemOperationStorage }
	return &BackupArchiveInventory{db: db}, nil
}

// Reserve precedes exclusive file creation. A failed or unknown file/commit
// outcome leaves a protected writing row instead of an age-deletable orphan.
func (s *BackupArchiveInventory) Reserve(ctx context.Context, row BackupArchiveRecord, safety *SystemOperationExpectation) error {
	if s == nil || !operationIDPattern.MatchString(row.ArchiveID) || row.OwnerID <= 0 ||
		!operationDigestPattern.MatchString(row.Digest) || !operationDigestPattern.MatchString(row.TopologyDigest) ||
		!operationDigestPattern.MatchString(row.SchemaDigest) || !operationDigestPattern.MatchString(row.CipherSHA256) ||
		row.FileName != row.ArchiveID+".sealed" || row.CipherBytes <= 0 || row.CipherBytes > 60<<20 {
		return ErrBackupArchiveState
	}
	return systemOperationTransaction(ctx, s.db, func(tx *gorm.DB, current *SystemOperationLock) error {
		row.State, row.Revision = BackupArchiveWriting, 1
		row.CreatedAt, row.VerifiedAt = time.Now().Unix(), 0
		row.OperationGeneration, row.SafetyGeneration, row.FenceDigest = 0, 0, ""
		if safety != nil {
			if safety.Phase != SystemOperationMaintenance || !systemOperationMatches(current, *safety) || current.ActorID != row.OwnerID ||
				current.TopologyDigest != row.TopologyDigest || !operationDigestPattern.MatchString(current.FenceDigest) { return ErrBackupArchiveProtected }
			row.SafetyGeneration, row.FenceDigest = current.Generation, current.FenceDigest
		} else if current.Phase != SystemOperationIdle {
			return ErrBackupArchiveProtected
		}
		if tx.Create(&row).Error != nil { return ErrBackupArchiveState }
		return nil
	})
}

func (s *BackupArchiveInventory) Read(ctx context.Context, ownerID int64, archiveID string) (*BackupArchiveRecord, error) {
	if s == nil || !systemOperationDatabase(s.db) || ownerID <= 0 || !operationIDPattern.MatchString(archiveID) { return nil, ErrBackupArchiveState }
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var row BackupArchiveRecord
	if s.db.WithContext(ctx).Session(&gorm.Session{Logger: logger.Discard}).Where("archive_id = ? AND owner_id = ?", archiveID, ownerID).Take(&row).Error != nil { return nil, ErrBackupArchiveState }
	return &row, nil
}

func (s *BackupArchiveInventory) Complete(ctx context.Context, ownerID int64, archiveID, digest string) error {
	if s == nil || ownerID <= 0 || !operationIDPattern.MatchString(archiveID) || !operationDigestPattern.MatchString(digest) { return ErrBackupArchiveState }
	return systemOperationTransaction(ctx, s.db, func(tx *gorm.DB, current *SystemOperationLock) error {
		var row BackupArchiveRecord
		if lockForUpdate(tx).Where("archive_id = ? AND owner_id = ?", archiveID, ownerID).Take(&row).Error != nil { return ErrBackupArchiveState }
		if row.State != BackupArchiveWriting || row.Digest != digest { return ErrBackupArchiveState }
		if row.SafetyGeneration != 0 && (current.Phase != SystemOperationMaintenance || current.Generation != row.SafetyGeneration || current.FenceDigest != row.FenceDigest) {
			return ErrBackupArchiveProtected
		}
		result := tx.Model(&BackupArchiveRecord{}).Where("archive_id = ? AND revision = ? AND state = ?", row.ArchiveID, row.Revision, BackupArchiveWriting).
			Updates(map[string]any{"state": BackupArchiveReady, "revision": row.Revision+1, "verified_at": time.Now().Unix()})
		if result.Error != nil || result.RowsAffected != 1 { return ErrBackupArchiveState }
		return nil
	})
}

func (s *BackupArchiveInventory) ClaimDeletion(ctx context.Context, ownerID int64, archiveID string) (*BackupArchiveRecord, error) {
	if s == nil || ownerID <= 0 || !operationIDPattern.MatchString(archiveID) { return nil, ErrBackupArchiveState }
	var selected BackupArchiveRecord
	err := systemOperationTransaction(ctx, s.db, func(tx *gorm.DB, current *SystemOperationLock) error {
		if current.Phase != SystemOperationIdle { return ErrBackupArchiveProtected }
		if lockForUpdate(tx).Where("archive_id = ? AND owner_id = ?", archiveID, ownerID).Take(&selected).Error != nil { return ErrBackupArchiveState }
		if selected.SafetyGeneration != 0 || selected.OperationGeneration != 0 ||
			(selected.State != BackupArchiveReady && selected.State != BackupArchiveDeleting) { return ErrBackupArchiveProtected }
		if selected.State == BackupArchiveDeleting { return nil }
		result := tx.Model(&BackupArchiveRecord{}).Where("archive_id = ? AND revision = ? AND state = ?", archiveID, selected.Revision, BackupArchiveReady).
			Updates(map[string]any{"state": BackupArchiveDeleting, "revision": selected.Revision+1})
		if result.Error != nil || result.RowsAffected != 1 { return ErrBackupArchiveState }
		selected.State, selected.Revision = BackupArchiveDeleting, selected.Revision+1
		return nil
	})
	if err != nil { return nil, err }
	return &selected, nil
}

func (s *BackupArchiveInventory) CompleteDeletion(ctx context.Context, expected BackupArchiveRecord) error {
	if s == nil || expected.OwnerID <= 0 || !operationIDPattern.MatchString(expected.ArchiveID) || expected.State != BackupArchiveDeleting { return ErrBackupArchiveState }
	return systemOperationTransaction(ctx, s.db, func(tx *gorm.DB, current *SystemOperationLock) error {
		if current.Phase != SystemOperationIdle { return ErrBackupArchiveProtected }
		result := tx.Model(&BackupArchiveRecord{}).Where("archive_id = ? AND owner_id = ? AND revision = ? AND state = ? AND operation_generation = ? AND safety_generation = ?",
			expected.ArchiveID, expected.OwnerID, expected.Revision, BackupArchiveDeleting, 0, 0).
			Updates(map[string]any{"state": BackupArchiveDeleted, "revision": expected.Revision+1})
		if result.Error != nil || result.RowsAffected != 1 { return ErrBackupArchiveState }
		return nil
	})
}

// This is candidate selection only. Every unlink still needs ClaimDeletion's
// current singleton/owner/generation checks. Never scan or recursively clean disk.
func (s *BackupArchiveInventory) RetentionCandidates(ctx context.Context, ownerID, before int64, limit int) ([]BackupArchiveRecord, error) {
	if s == nil || !systemOperationDatabase(s.db) || ownerID <= 0 || before <= 0 || limit < 1 || limit > 100 { return nil, ErrBackupArchiveState }
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var rows []BackupArchiveRecord
	err := s.db.WithContext(ctx).Session(&gorm.Session{Logger: logger.Discard}).Where("owner_id = ? AND state = ? AND created_at < ? AND operation_generation = ? AND safety_generation = ?",
		ownerID, BackupArchiveReady, before, 0, 0).Order("created_at ASC").Order("archive_id ASC").Limit(limit).Find(&rows).Error
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) { return nil, err }
		return nil, ErrBackupArchiveState
	}
	return rows, nil
}
