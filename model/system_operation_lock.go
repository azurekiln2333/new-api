package model

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"math"
	"regexp"
	"slices"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/logger"
)

const (
	SystemOperationIdle = "idle"
	SystemOperationAcquired = "acquired"
	SystemOperationMaintenance = "maintenance"
	SystemOperationReady = "ready"
	SystemOperationRestoring = "restoring"
	SystemOperationRecoveryRequired = "recovery_required"
)

var (
	ErrSystemOperationConflict = errors.New("System operation ownership or phase changed")
	ErrSystemOperationStorage = errors.New("System operation storage is unavailable")
	operationIDPattern = regexp.MustCompile(`^[0-9a-f]{32}$`)
	operationDigestPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// This singleton is a recovery journal, not a lease. HeartbeatAt is diagnostic
// only. No clock, restart or migration can release a non-idle owner.
type SystemOperationLock struct {
	ID int `gorm:"primaryKey;autoIncrement:false;check:chk_system_operation_singleton,id = 1"`
	Owner string `gorm:"type:varchar(32);not null"`
	ActorID int64 `gorm:"not null"`
	Generation int64 `gorm:"not null"`
	Phase string `gorm:"type:varchar(32);not null"`
	ArchiveID string `gorm:"type:varchar(32);not null"`
	ArchiveDigest string `gorm:"type:varchar(64);not null"`
	TopologyDigest string `gorm:"type:varchar(64);not null"`
	FenceDigest string `gorm:"type:varchar(64);not null"`
	SafetyArchiveID string `gorm:"type:varchar(32);not null"`
	SafetyDigest string `gorm:"type:varchar(64);not null"`
	StartedAt int64 `gorm:"not null"`
	HeartbeatAt int64 `gorm:"not null"`
}

func (SystemOperationLock) TableName() string { return "system_operation_lock" }

type SystemOperationExpectation struct {
	Owner string
	Generation int64
	Phase string
}

func (s SystemOperationLock) Expectation() SystemOperationExpectation {
	return SystemOperationExpectation{Owner: s.Owner, Generation: s.Generation, Phase: s.Phase}
}

type MaintenanceFenceExpectation struct {
	Owner string
	ActorID int64
	Generation int64
	ArchiveID string
	ArchiveDigest string
	TopologyDigest string
}

// Implemented only by the deployment's external all-node maintenance authority.
// A digest, local boolean or node-local health result is not proof.
type MaintenanceFenceVerifier interface {
	VerifyAllNodesDrained(context.Context, []byte, MaintenanceFenceExpectation) error
}

type SystemOperationStore struct {
	db *gorm.DB
	maintenance MaintenanceFenceVerifier
}

// No startup integration is implicit. Until the coordinator installs the
// migration AND all-node maintenance checks, consumers fail closed on a missing
// singleton. Dialect/global mismatch is rejected before shared lockForUpdate.
func NewSystemOperationStore(db *gorm.DB, maintenance MaintenanceFenceVerifier) (*SystemOperationStore, error) {
	if !systemOperationDatabase(db) || maintenance == nil { return nil, ErrSystemOperationStorage }
	return &SystemOperationStore{db: db, maintenance: maintenance}, nil
}

func systemOperationDatabase(db *gorm.DB) bool {
	if db == nil { return false }
	name := db.Dialector.Name()
	return (name == "sqlite" || name == "mysql" || name == "postgres") && name == string(common.MainDatabaseType())
}

func MigrateBackupOperations(ctx context.Context, db *gorm.DB) error {
	if !systemOperationDatabase(db) { return ErrSystemOperationStorage }
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	database := db.WithContext(ctx).Session(&gorm.Session{Logger: logger.Discard})
	if database.AutoMigrate(&SystemOperationLock{}, &BackupArchiveRecord{}).Error != nil { return ErrSystemOperationStorage }
	if database.Clauses(clause.OnConflict{DoNothing: true}).Create(&SystemOperationLock{ID: 1, Phase: SystemOperationIdle}).Error != nil { return ErrSystemOperationStorage }
	return nil
}

func systemOperationTransaction(ctx context.Context, db *gorm.DB, action func(*gorm.DB, *SystemOperationLock) error) error {
	if !systemOperationDatabase(db) { return ErrSystemOperationStorage }
	if err := ctx.Err(); err != nil { return err }
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	err := db.WithContext(ctx).Session(&gorm.Session{Logger: logger.Discard}).Transaction(func(tx *gorm.DB) error {
		if common.UsingMainDatabase(common.DatabaseTypeSQLite) {
			// Reserve the writer before establishing any deferred read snapshot.
			if tx.Model(&SystemOperationLock{}).Where("id = ?", 1).UpdateColumn("id", gorm.Expr("id")).Error != nil { return ErrSystemOperationStorage }
		}
		var current SystemOperationLock
		if lockForUpdate(tx).Where("id = ?", 1).Take(&current).Error != nil { return ErrSystemOperationStorage }
		if current.Generation < 0 || current.ID != 1 { return ErrSystemOperationStorage }
		return action(tx, &current)
	})
	if err == nil || errors.Is(err, ErrSystemOperationConflict) || errors.Is(err, ErrBackupArchiveProtected) || errors.Is(err, ErrBackupArchiveState) {
		return err
	}
	if ctx.Err() != nil { return ctx.Err() }
	// Unknown transaction/commit outcomes never imply rollback or permission to
	// release/retry. The durable current phase remains the recovery authority.
	return ErrSystemOperationStorage
}

func systemOperationMatches(current *SystemOperationLock, expected SystemOperationExpectation) bool {
	return operationIDPattern.MatchString(expected.Owner) && expected.Generation > 0 &&
		current.Owner == expected.Owner && current.Generation == expected.Generation && current.Phase == expected.Phase
}

func systemOperationCAS(tx *gorm.DB, current *SystemOperationLock, changes map[string]any) error {
	result := tx.Model(&SystemOperationLock{}).Where("id = ? AND owner = ? AND generation = ? AND phase = ?", 1, current.Owner, current.Generation, current.Phase).Updates(changes)
	if result.Error != nil { return ErrSystemOperationStorage }
	if result.RowsAffected != 1 { return ErrSystemOperationConflict }
	return nil
}

func (s *SystemOperationStore) Read(ctx context.Context) (*SystemOperationLock, error) {
	if s == nil || !systemOperationDatabase(s.db) { return nil, ErrSystemOperationStorage }
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var current SystemOperationLock
	if s.db.WithContext(ctx).Session(&gorm.Session{Logger: logger.Discard}).Where("id = ?", 1).Take(&current).Error != nil { return nil, ErrSystemOperationStorage }
	return &current, nil
}

func (s *SystemOperationStore) Acquire(ctx context.Context, owner string, actorID int64, archiveID, digest, topologyDigest string) (*SystemOperationLock, error) {
	if s == nil || !operationIDPattern.MatchString(owner) || actorID <= 0 || !operationIDPattern.MatchString(archiveID) ||
		!operationDigestPattern.MatchString(digest) || !operationDigestPattern.MatchString(topologyDigest) { return nil, ErrSystemOperationConflict }
	var acquired SystemOperationLock
	err := systemOperationTransaction(ctx, s.db, func(tx *gorm.DB, current *SystemOperationLock) error {
		if current.Phase != SystemOperationIdle || current.Owner != "" || current.Generation == math.MaxInt64 { return ErrSystemOperationConflict }
		var archive BackupArchiveRecord
		if lockForUpdate(tx).Where("archive_id = ? AND owner_id = ?", archiveID, actorID).Take(&archive).Error != nil { return ErrBackupArchiveState }
		if archive.State != BackupArchiveReady || archive.Digest != digest || archive.TopologyDigest != topologyDigest || archive.OperationGeneration != 0 || archive.SafetyGeneration != 0 { return ErrSystemOperationConflict }
		now := time.Now().Unix()
		acquired = SystemOperationLock{ID: 1, Owner: owner, ActorID: actorID, Generation: current.Generation+1, Phase: SystemOperationAcquired,
			ArchiveID: archiveID, ArchiveDigest: digest, TopologyDigest: topologyDigest, StartedAt: now, HeartbeatAt: now}
		if err := systemOperationCAS(tx, current, map[string]any{"owner": owner, "actor_id": actorID, "generation": acquired.Generation, "phase": acquired.Phase,
			"archive_id": archiveID, "archive_digest": digest, "topology_digest": topologyDigest, "fence_digest": "", "safety_archive_id": "", "safety_digest": "", "started_at": now, "heartbeat_at": now}); err != nil { return err }
		result := tx.Model(&BackupArchiveRecord{}).Where("archive_id = ? AND revision = ? AND state = ?", archiveID, archive.Revision, BackupArchiveReady).
			Updates(map[string]any{"operation_generation": acquired.Generation, "revision": archive.Revision+1})
		if result.Error != nil || result.RowsAffected != 1 { return ErrSystemOperationConflict }
		return nil
	})
	if err != nil { return nil, err }
	return &acquired, nil
}

func (s *SystemOperationStore) EnterMaintenance(ctx context.Context, expected SystemOperationExpectation, proof []byte) error {
	if s == nil || s.maintenance == nil || expected.Phase != SystemOperationAcquired || len(proof) == 0 || len(proof) > 64<<10 { return ErrSystemOperationConflict }
	current, err := s.Read(ctx)
	if err != nil { return err }
	if !systemOperationMatches(current, expected) { return ErrSystemOperationConflict }
	proofExpectation := MaintenanceFenceExpectation{Owner: current.Owner, ActorID: current.ActorID, Generation: current.Generation,
		ArchiveID: current.ArchiveID, ArchiveDigest: current.ArchiveDigest, TopologyDigest: current.TopologyDigest}
	if err := s.maintenance.VerifyAllNodesDrained(ctx, slices.Clone(proof), proofExpectation); err != nil { return ErrSystemOperationConflict }
	proofDigest := sha256.Sum256(proof)
	fenceDigest := hex.EncodeToString(proofDigest[:])
	return systemOperationTransaction(ctx, s.db, func(tx *gorm.DB, locked *SystemOperationLock) error {
		if !systemOperationMatches(locked, expected) || locked.ArchiveDigest != current.ArchiveDigest || locked.TopologyDigest != current.TopologyDigest { return ErrSystemOperationConflict }
		return systemOperationCAS(tx, locked, map[string]any{"phase": SystemOperationMaintenance, "fence_digest": fenceDigest, "heartbeat_at": time.Now().Unix()})
	})
}

func (s *SystemOperationStore) RecordSafetySnapshot(ctx context.Context, expected SystemOperationExpectation, archiveID, digest string) error {
	if s == nil || expected.Phase != SystemOperationMaintenance || !operationIDPattern.MatchString(archiveID) || !operationDigestPattern.MatchString(digest) { return ErrSystemOperationConflict }
	return systemOperationTransaction(ctx, s.db, func(tx *gorm.DB, current *SystemOperationLock) error {
		if !systemOperationMatches(current, expected) || !operationDigestPattern.MatchString(current.FenceDigest) || current.ArchiveID == archiveID { return ErrSystemOperationConflict }
		var safety BackupArchiveRecord
		if lockForUpdate(tx).Where("archive_id = ? AND owner_id = ?", archiveID, current.ActorID).Take(&safety).Error != nil { return ErrBackupArchiveState }
		if safety.State != BackupArchiveReady || safety.Digest != digest || safety.SafetyGeneration != current.Generation ||
			safety.TopologyDigest != current.TopologyDigest || safety.FenceDigest != current.FenceDigest || safety.CreatedAt < current.StartedAt { return ErrBackupArchiveProtected }
		return systemOperationCAS(tx, current, map[string]any{"phase": SystemOperationReady, "safety_archive_id": archiveID, "safety_digest": digest, "heartbeat_at": time.Now().Unix()})
	})
}

func (s *SystemOperationStore) BeginRestore(ctx context.Context, expected SystemOperationExpectation) error {
	if s == nil || expected.Phase != SystemOperationReady { return ErrSystemOperationConflict }
	return systemOperationTransaction(ctx, s.db, func(tx *gorm.DB, current *SystemOperationLock) error {
		if !systemOperationMatches(current, expected) || !operationDigestPattern.MatchString(current.FenceDigest) ||
			!operationIDPattern.MatchString(current.SafetyArchiveID) || !operationDigestPattern.MatchString(current.SafetyDigest) { return ErrSystemOperationConflict }
		var target, safety BackupArchiveRecord
		if lockForUpdate(tx).Where("archive_id = ? AND owner_id = ?", current.ArchiveID, current.ActorID).Take(&target).Error != nil ||
			target.State != BackupArchiveReady || target.OperationGeneration != current.Generation || target.Digest != current.ArchiveDigest || target.TopologyDigest != current.TopologyDigest { return ErrBackupArchiveProtected }
		if lockForUpdate(tx).Where("archive_id = ? AND owner_id = ?", current.SafetyArchiveID, current.ActorID).Take(&safety).Error != nil ||
			safety.State != BackupArchiveReady || safety.SafetyGeneration != current.Generation || safety.Digest != current.SafetyDigest ||
			safety.TopologyDigest != current.TopologyDigest || safety.FenceDigest != current.FenceDigest || safety.CreatedAt < current.StartedAt { return ErrBackupArchiveProtected }
		return systemOperationCAS(tx, current, map[string]any{"phase": SystemOperationRestoring, "heartbeat_at": time.Now().Unix()})
	})
}

func (s *SystemOperationStore) MarkRecoveryRequired(ctx context.Context, expected SystemOperationExpectation) error {
	if s == nil || expected.Phase == SystemOperationIdle || expected.Phase == SystemOperationRecoveryRequired { return ErrSystemOperationConflict }
	return systemOperationTransaction(ctx, s.db, func(tx *gorm.DB, current *SystemOperationLock) error {
		if !systemOperationMatches(current, expected) { return ErrSystemOperationConflict }
		return systemOperationCAS(tx, current, map[string]any{"phase": SystemOperationRecoveryRequired, "heartbeat_at": time.Now().Unix()})
	})
}

// CancelBeforeRestore only cancels phases which have not authorized data
// replacement. There is no public reset/finish/lease-expiry escape for restoring
// or recovery_required; a reviewed reconciliation protocol is still required.
func (s *SystemOperationStore) CancelBeforeRestore(ctx context.Context, expected SystemOperationExpectation) error {
	if s == nil || (expected.Phase != SystemOperationAcquired && expected.Phase != SystemOperationMaintenance && expected.Phase != SystemOperationReady) { return ErrSystemOperationConflict }
	return systemOperationTransaction(ctx, s.db, func(tx *gorm.DB, current *SystemOperationLock) error {
		if !systemOperationMatches(current, expected) { return ErrSystemOperationConflict }
		result := tx.Model(&BackupArchiveRecord{}).Where("archive_id = ? AND operation_generation = ?", current.ArchiveID, current.Generation).
			Updates(map[string]any{"operation_generation": 0, "revision": gorm.Expr("revision + 1")})
		if result.Error != nil || result.RowsAffected != 1 { return ErrSystemOperationConflict }
		return systemOperationCAS(tx, current, map[string]any{"owner": "", "actor_id": 0, "phase": SystemOperationIdle, "archive_id": "", "archive_digest": "", "topology_digest": "",
			"fence_digest": "", "safety_archive_id": "", "safety_digest": "", "started_at": 0, "heartbeat_at": time.Now().Unix()})
	})
}
