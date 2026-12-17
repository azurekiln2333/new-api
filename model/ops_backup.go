package model

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"gorm.io/gorm"
)

// SystemOperationLock is a single cross-database row used to serialize
// long-running global maintenance operations (backup restore, retention
// cleanup). It is only read by the root-only ops backup path, never by the
// relay hot path.
type SystemOperationLock struct {
	Id        string    `json:"id" gorm:"primaryKey;type:varchar(64)"`
	Owner     string    `json:"owner" gorm:"type:varchar(128);not null;default:''"`
	Reason    string    `json:"reason" gorm:"type:varchar(64);not null;default:''"`
	ExpiresAt int64     `json:"expires_at" gorm:"bigint;not null;default:0"`
	UpdatedAt time.Time `json:"updated_at"`
}

// OpsBackup is the metadata record of one logical backup archive. Archive
// contents live on disk under the ops backup directory, addressed only by the
// server-generated Id (never by a client supplied file name).
type OpsBackup struct {
	Id             string `json:"id" gorm:"primaryKey;type:varchar(64)"`
	FileName       string `json:"file_name" gorm:"type:varchar(128);not null;default:''"`
	Status         string `json:"status" gorm:"type:varchar(16);not null;default:''"`
	SizeBytes      int64  `json:"size_bytes" gorm:"bigint;not null;default:0"`
	SHA256         string `json:"sha256" gorm:"type:varchar(64);not null;default:''"`
	SchemaVersion  int    `json:"schema_version" gorm:"not null;default:0"`
	DatabaseType   string `json:"database_type" gorm:"type:varchar(32);not null;default:''"`
	Encrypted      bool   `json:"encrypted" gorm:"not null;default:false"`
	RedactedFields string `json:"-" gorm:"column:redacted_fields;type:text"`
	TriggeredBy    string `json:"triggered_by" gorm:"type:varchar(16);not null;default:''"`
	ErrorMsg       string `json:"error_message" gorm:"type:text"`
	RetentionDays  int    `json:"retention_days" gorm:"not null;default:0"`
	StartedAt      int64  `json:"started_at" gorm:"bigint;not null;default:0"`
	FinishedAt     int64  `json:"finished_at" gorm:"bigint;not null;default:0"`
	ExpiresAt      int64  `json:"expires_at" gorm:"bigint;not null;default:0"`
	RestoreStatus  string `json:"restore_status" gorm:"type:varchar(16);not null;default:''"`
	RestoreError   string `json:"restore_error" gorm:"type:text"`
	// RestoreStartedAt is stored in restore_started_at on every dialect. The
	// explicit column tag keeps the GORM column name equal to the map keys the
	// controller writes.
	RestoreStartedAt int64 `json:"restore_started_at" gorm:"column:restore_started_at;bigint;not null;default:0"`
	RestoredAt       int64 `json:"restored_at" gorm:"bigint;not null;default:0"`
	CreatedAt        int64 `json:"created_at" gorm:"bigint;not null;default:0"`
	// PurgeStartedAt marks a record whose files are being (or had to be)
	// removed by expired cleanup; a non-zero value means cleanup owns it.
	PurgeStartedAt int64 `json:"-" gorm:"column:purge_started_at;bigint;not null;default:0"`
}

func (*OpsBackup) TableName() string               { return "ops_backups" }
func (*SystemOperationLock) TableName() string     { return "system_operation_locks" }
func (*OpsBackupSafetySnapshot) TableName() string { return "ops_backup_safety_snapshots" }

const (
	OpsBackupStatusRunning   = "running"
	OpsBackupStatusCompleted = "completed"
	OpsBackupStatusFailed    = "failed"

	OpsBackupRestoreRunning   = "running"
	OpsBackupRestoreCompleted = "completed"
	OpsBackupRestoreFailed    = "failed"

	SystemOperationLockBackupRestore = "backup_restore"
)

const (
	// OpsBackupRetentionMaxDays bounds both the configured archive retention
	// and the per-request retention override. Zero means keep until deleted.
	OpsBackupRetentionMaxDays = 3650
	// OpsBackupSchemaVersion is the archive metadata schema version. Readers
	// reject archives from a different major schema version.
	OpsBackupSchemaVersion = 2
	// OpsBackupRetentionOptionKey is the option row that stores the configured
	// archive retention.
	OpsBackupRetentionOptionKey = "log_setting.ops_backup_retention_days"
)

var (
	ErrOpsBackupNotFound     = errors.New("backup record not found")
	ErrSystemOperationLocked = errors.New("another global operation is running")
	ErrOpsBackupLockLost     = errors.New("the maintenance operation lease was lost")
)

// OpsBackupArchiveDir returns the only directory archives are read from or
// written to. It can be relocated with OPS_BACKUP_DIR.
func OpsBackupArchiveDir() string {
	if dir := strings.TrimSpace(os.Getenv("OPS_BACKUP_DIR")); dir != "" {
		return filepath.Clean(dir)
	}
	return filepath.Join("data", "ops-backups")
}

// OpsBackupArchivePath maps a server-generated record id to its archive path.
// Ids are validated so a tampered id can never escape the archive directory.
func OpsBackupArchivePath(id string) (string, error) {
	if !validOpsBackupID(id) {
		return "", ErrOpsBackupNotFound
	}
	dir, err := filepath.Abs(OpsBackupArchiveDir())
	if err != nil {
		return "", err
	}
	path := filepath.Join(dir, id+".naibackup")
	if filepath.Dir(path) != dir {
		return "", ErrOpsBackupNotFound
	}
	return path, nil
}

func validOpsBackupID(id string) bool {
	return ValidOpsBackupID(id)
}

// ValidOpsBackupID accepts only server-generated archive ids, so a client can
// never steer a filesystem path or an archive lookup.
func ValidOpsBackupID(id string) bool {
	if len(id) < 8 || len(id) > 48 {
		return false
	}
	for _, r := range id {
		if (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '-' {
			return false
		}
	}
	return true
}

// SaveOpsBackupArchive writes the archive atomically into the archive
// directory under the record id and returns the written byte count.
func SaveOpsBackupArchive(id string, write func(w io.Writer) error) (int64, error) {
	path, err := OpsBackupArchivePath(id)
	if err != nil {
		return 0, err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return 0, err
	}
	tmp, err := os.CreateTemp(dir, ".backup-*.tmp")
	if err != nil {
		return 0, err
	}
	tmpName := tmp.Name()
	defer func() {
		_ = os.Remove(tmpName)
	}()
	counter := &countingWriter{w: tmp}
	if err := write(counter); err != nil {
		_ = tmp.Close()
		return 0, err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return 0, err
	}
	if err := tmp.Close(); err != nil {
		return 0, err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return 0, err
	}
	return counter.n, nil
}

type countingWriter struct {
	w io.Writer
	n int64
}

func (c *countingWriter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	c.n += int64(n)
	return n, err
}

// OpenOpsBackupArchive opens an archive for reading without following the
// final path outside the archive directory.
func OpenOpsBackupArchive(id string) (*os.File, int64, error) {
	path, err := OpsBackupArchivePath(id)
	if err != nil {
		return nil, 0, err
	}
	info, err := os.Lstat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, 0, ErrOpsBackupNotFound
		}
		return nil, 0, err
	}
	if !info.Mode().IsRegular() {
		return nil, 0, ErrOpsBackupNotFound
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, 0, err
	}
	return file, info.Size(), nil
}

// DeleteOpsBackupArchive removes the archive of a record id. Missing files
// are ignored so record deletion stays idempotent.
func DeleteOpsBackupArchive(id string) error {
	path, err := OpsBackupArchivePath(id)
	if err != nil {
		return err
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// OpsBackupArchiveExists reports whether the archive file of a record id is
// present in the archive directory.
func OpsBackupArchiveExists(id string) bool {
	path, err := OpsBackupArchivePath(id)
	if err != nil {
		return false
	}
	info, err := os.Lstat(path)
	return err == nil && info.Mode().IsRegular()
}

// OpsBackupDependentPaths returns the derived files that belong to a record id
// (its data key and pending purges). They are removed together with the archive
// so a deleted archive never leaves key material behind.
func OpsBackupDependentPaths(id string) ([]string, error) {
	path, err := OpsBackupArchivePath(id)
	if err != nil {
		return nil, err
	}
	dir := filepath.Dir(path)
	return []string{path, filepath.Join(dir, "keys", id+".key")}, nil
}

// DeleteOpsBackupFiles removes the archive file, its wrapped key file, and any
// staged key-material temp files. A filesystem error is returned so the caller
// keeps the record indexed for a retry.
func DeleteOpsBackupFiles(id string) error {
	path, err := OpsBackupArchivePath(id)
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	keyPath := filepath.Join(dir, "keys", id+".key")
	for _, target := range []string{path, keyPath} {
		if err := os.Remove(target); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

// OpsBackupLock is the held global maintenance lock. The owner token is
// unique per acquisition; every long operation renews the lease in the
// background and verifies ownership in the same statement as its critical
// writes, so a lease that expired on one node can never be used by another
// node's expired holder to overwrite a newer owner's work.
type OpsBackupLock struct {
	owner  string
	reason string
	ttl    time.Duration
	stop   chan struct{}
	done   chan struct{}
	once   func()
}

// LockTxn runs fn inside a transaction that first proves the lock row is still
// owned by this holder. On MySQL and PostgreSQL the ownership row is locked
// FOR UPDATE for the duration of the transaction; a lost lease aborts fn with
// ErrOpsBackupLockLost before any change is made.
type OpsBackupLockTxn struct {
	tx     *gorm.DB
	lock   *OpsBackupLock
	lost   bool
	now    int64
	reason string
}

// Touch extends the lease inside the transaction that already proved
// ownership, keeping one expiry for the whole unit of work.
func (t *OpsBackupLockTxn) Touch(tx *gorm.DB) error {
	now := GetDBTimestamp(tx)
	if now == 0 {
		now = t.now
	}
	result := tx.Model(&SystemOperationLock{}).
		Where("id = ? AND owner = ? AND expires_at > ?", SystemOperationLockBackupRestore, t.lock.owner, now).
		Updates(map[string]any{"expires_at": now + int64(t.lock.ttl/time.Second), "updated_at": time.Unix(now, 0)})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		t.lost = true
		return ErrOpsBackupLockLost
	}
	t.now = now
	return nil
}

// Tx is the transaction handle. It is only valid until the callback returns.
func (t *OpsBackupLockTxn) Tx() *gorm.DB { return t.tx }

// Lost reports whether the lease was observed to be lost.
func (t *OpsBackupLockTxn) Lost() bool { return t.lost }

// Owner returns the holder token of the current lease.
func (l *OpsBackupLock) Owner() string {
	if l == nil {
		return ""
	}
	return l.owner
}

// Renew extends the lease before it expires. A lease that has expired or was
// taken over is not renewed; the next verify step reports loss.
func (l *OpsBackupLock) Renew(ctx context.Context) error {
	if l == nil {
		return ErrOpsBackupLockLost
	}
	if DB == nil {
		return ErrProxyStorage
	}
	now := GetDBTimestamp(DB)
	result := DB.WithContext(ctx).Model(&SystemOperationLock{}).
		Where("id = ? AND owner = ? AND expires_at > ?", SystemOperationLockBackupRestore, l.owner, now).
		Updates(map[string]any{"expires_at": now + int64(l.ttl/time.Second), "updated_at": time.Unix(now, 0)})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return ErrOpsBackupLockLost
	}
	return nil
}

// VerifyOwnership reports ErrOpsBackupLockLost unless this holder still owns a
// live lease.
func (l *OpsBackupLock) VerifyOwnership(ctx context.Context) error {
	if l == nil {
		return ErrOpsBackupLockLost
	}
	if DB == nil {
		return ErrProxyStorage
	}
	var count int64
	now := GetDBTimestamp(DB)
	if err := DB.WithContext(ctx).Model(&SystemOperationLock{}).
		Where("id = ? AND owner = ? AND expires_at > ?", SystemOperationLockBackupRestore, l.owner, now).
		Count(&count).Error; err != nil {
		return err
	}
	if count != 1 {
		return ErrOpsBackupLockLost
	}
	return nil
}

// Guard runs fn in a transaction that verifies ownership before fn starts.
func (l *OpsBackupLock) Guard(ctx context.Context, fn func(tx *OpsBackupLockTxn) error) error {
	if l == nil {
		return ErrOpsBackupLockLost
	}
	lost := false
	err := DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var row SystemOperationLock
		query := lockForUpdate(tx).Where("id = ?", SystemOperationLockBackupRestore).Take(&row)
		if query.Error != nil {
			if errors.Is(query.Error, gorm.ErrRecordNotFound) {
				lost = true
				return ErrOpsBackupLockLost
			}
			return query.Error
		}
		now := GetDBTimestamp(tx)
		if now == 0 {
			now = GetDBTimestamp(DB)
		}
		if row.Owner != l.owner || row.ExpiresAt <= now {
			lost = true
			return ErrOpsBackupLockLost
		}
		helper := &OpsBackupLockTxn{tx: tx, lock: l, now: now, reason: l.reason}
		if err := fn(helper); err != nil {
			if errors.Is(err, ErrOpsBackupLockLost) {
				lost = true
			}
			return err
		}
		if helper.lost {
			return ErrOpsBackupLockLost
		}
		return nil
	})
	if lost {
		return ErrOpsBackupLockLost
	}
	return err
}

// MarkLost stops background renewal immediately (used when a critical write
// observed that the lease is no longer ours).
func (l *OpsBackupLock) MarkLost() {
	if l == nil {
		return
	}
	l.stopOnce()
}

func (l *OpsBackupLock) stopOnce() {
	if l.once != nil {
		l.once()
	}
}

func (l *OpsBackupLock) close() {
	// Wait for the renewer to stop before the final release. The renewer is
	// self-sufficient (it never calls back into the lock's stop), so closing
	// from the owning goroutine or the renewer's own exit path is safe.
	l.stopOnce()
	<-l.done
}

// Release stops renewal and clears the row only while this holder still owns
// it. A row taken over by another owner is untouched.
func (l *OpsBackupLock) Release() {
	if l == nil {
		return
	}
	l.stopOnce()
	<-l.done
	if DB == nil {
		return
	}
	releaseCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = DB.WithContext(releaseCtx).Model(&SystemOperationLock{}).
		Where("id = ? AND owner = ?", SystemOperationLockBackupRestore, l.owner).
		Updates(map[string]any{"owner": "", "expires_at": 0, "updated_at": time.Now()}).Error
}

func (l *OpsBackupLock) startRenewer() {
	l.done = make(chan struct{})
	go func() {
		defer close(l.done)
		// Renew at a third of the lease so two missed ticks still leave time
		// before the expiry instant.
		interval := l.ttl / 3
		if interval < 5*time.Second {
			interval = 5 * time.Second
		}
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-l.stop:
				return
			case <-ticker.C:
				ctx, cancel := context.WithTimeout(context.Background(), interval)
				err := l.Renew(ctx)
				cancel()
				if err != nil {
					// The lease is lost or the database is unreachable; the next
					// critical write reports the loss and aborts.
					return
				}
			}
		}
	}()
}

// AcquireSystemOperationLock takes the global lock row when it is free or its
// lease has expired and starts background renewal. The returned lock must be
// released by the caller.
func AcquireSystemOperationLock(ctx context.Context, owner, reason string, ttl time.Duration) (*OpsBackupLock, error) {
	if DB == nil {
		return nil, ErrProxyStorage
	}
	if ttl <= 0 || strings.TrimSpace(owner) == "" {
		return nil, ErrSystemOperationLocked
	}
	// A restore starts from an emptied primary database, so the lock table
	// itself can be missing on the first operation after it.
	if !DB.Migrator().HasTable(&SystemOperationLock{}) {
		if err := DB.AutoMigrate(&SystemOperationLock{}); err != nil {
			return nil, err
		}
	}
	db := DB.WithContext(ctx)
	now := GetDBTimestamp(db)
	row := SystemOperationLock{
		Id:        SystemOperationLockBackupRestore,
		Owner:     owner,
		Reason:    reason,
		ExpiresAt: now + int64(ttl/time.Second),
		UpdatedAt: time.Unix(now, 0),
	}
	// The first INSERT of the singleton row is itself the acquisition: the
	// primary key decides the winner, never a row-count comparison of a
	// no-change UPDATE (MySQL reports changed rows, not matched rows).
	inserted := false
	if result := db.Create(&row); result.Error == nil && result.RowsAffected == 1 {
		inserted = true
	} else if result.Error != nil && !opsBackupIsDuplicateKeyError(result.Error) {
		// A concurrent creator may win the insert; the conditional UPDATE
		// below decides ownership in that case.
		exists, checkErr := opsBackupLockRowExists(db)
		if checkErr != nil {
			return nil, result.Error
		}
		if !exists {
			return nil, result.Error
		}
	}
	if !inserted {
		result := db.Model(&SystemOperationLock{}).
			Where("id = ? AND (expires_at <= ? OR owner = ?)", SystemOperationLockBackupRestore, now, owner).
			Updates(map[string]any{"owner": owner, "reason": reason, "expires_at": now + int64(ttl/time.Second), "updated_at": time.Unix(now, 0)})
		if result.Error != nil {
			return nil, result.Error
		}
		if result.RowsAffected != 1 {
			return nil, ErrSystemOperationLocked
		}
	}
	lock := &OpsBackupLock{owner: owner, reason: reason, ttl: ttl, stop: make(chan struct{})}
	lock.once = sync.OnceFunc(func() { close(lock.stop) })
	lock.startRenewer()
	return lock, nil
}

func opsBackupIsDuplicateKeyError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, gorm.ErrDuplicatedKey) {
		return true
	}
	message := strings.ToLower(err.Error())
	return strings.Contains(message, "unique constraint") || strings.Contains(message, "duplicate entry") ||
		strings.Contains(message, "duplicate key") || strings.Contains(message, "constraint failed")
}

func opsBackupLockRowExists(db *gorm.DB) (bool, error) {
	var count int64
	err := db.Model(&SystemOperationLock{}).Where("id = ?", SystemOperationLockBackupRestore).Count(&count).Error
	return count > 0, err
}

// DescribeSystemOperationLock returns the current lock holder, if any.
func DescribeSystemOperationLock(ctx context.Context) (*SystemOperationLock, error) {
	if DB == nil {
		return nil, ErrProxyStorage
	}
	var lock SystemOperationLock
	err := DB.WithContext(ctx).Where("id = ?", SystemOperationLockBackupRestore).Take(&lock).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if lock.ExpiresAt <= GetDBTimestamp(DB) || lock.Owner == "" {
		return nil, nil
	}
	return &lock, nil
}

// CleanupExpiredOpsBackups removes expired records. A record is purged in two
// steps: while the global lock is held its archive files are deleted, and only
// once the files are gone is the metadata row removed. If a file cannot be
// removed the row stays with a purge marker so the next cleanup retries it;
// a run that had to skip a record because its files could not be removed
// returns an error after processing the remaining records.
func CleanupExpiredOpsBackups(ctx context.Context, now int64) ([]string, error) {
	if DB == nil {
		return nil, ErrProxyStorage
	}
	var expired []OpsBackup
	if err := DB.WithContext(ctx).
		Where("expires_at > 0 AND expires_at <= ? AND (restore_status IS NULL OR restore_status <> ?)", now, OpsBackupRestoreRunning).
		Find(&expired).Error; err != nil {
		return nil, err
	}
	removed := make([]string, 0, len(expired))
	var firstErr error
	for i := range expired {
		done, err := purgeOpsBackupRecord(ctx, expired[i].Id, now)
		if err != nil {
			if errors.Is(err, ErrOpsBackupNotFound) || errors.Is(err, ErrSystemOperationLocked) {
				continue
			}
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		if done {
			removed = append(removed, expired[i].Id)
		}
	}
	return removed, firstErr
}

// purgeOpsBackupRecord deletes the files of one record and then its row. A
// row that is running, or a restore in flight for it, is never touched.
func purgeOpsBackupRecord(ctx context.Context, id string, now int64) (bool, error) {
	// Claim the record by moving it to the purging state with a conditional
	// UPDATE so a concurrent create of the same id (impossible for generated
	// ids) or a restore start is observed before any file is removed.
	claim := DB.WithContext(ctx).Model(&OpsBackup{}).
		Where("id = ? AND status = ? AND (restore_status IS NULL OR restore_status <> ?)", id, OpsBackupStatusCompleted, OpsBackupRestoreRunning).
		Updates(map[string]any{"purge_started_at": now})
	if claim.Error != nil {
		return false, claim.Error
	}
	if claim.RowsAffected == 0 {
		var count int64
		if err := DB.WithContext(ctx).Model(&OpsBackup{}).Where("id = ?", id).Count(&count).Error; err != nil {
			return false, err
		}
		if count == 0 {
			return false, ErrOpsBackupNotFound
		}
		return false, ErrSystemOperationLocked
	}
	// File removal runs before metadata removal: a filesystem error leaves
	// the record indexed (with purge_started_at set) so a retry finds it.
	if err := DeleteOpsBackupFiles(id); err != nil {
		return false, err
	}
	result := DB.WithContext(ctx).
		Where("id = ? AND purge_started_at = ? AND (restore_status IS NULL OR restore_status <> ?)", id, now, OpsBackupRestoreRunning).
		Delete(&OpsBackup{})
	if result.Error != nil {
		return false, result.Error
	}
	return result.RowsAffected == 1, nil
}

// ListOpsBackups returns every record, newest first.
func ListOpsBackups(ctx context.Context) ([]OpsBackup, error) {
	if DB == nil {
		return nil, ErrProxyStorage
	}
	var records []OpsBackup
	err := DB.WithContext(ctx).Order("started_at DESC, id DESC").Find(&records).Error
	return records, err
}

// GetOpsBackup returns one record.
func GetOpsBackup(ctx context.Context, id string) (*OpsBackup, error) {
	if DB == nil {
		return nil, ErrProxyStorage
	}
	if !validOpsBackupID(id) {
		return nil, ErrOpsBackupNotFound
	}
	var record OpsBackup
	err := DB.WithContext(ctx).Where("id = ?", id).Take(&record).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrOpsBackupNotFound
	}
	if err != nil {
		return nil, err
	}
	return &record, nil
}

// OpsBackupCreateRecord inserts a new running record. It fails with
// ErrSystemOperationLocked when a record with the same id already exists.
func OpsBackupCreateRecord(ctx context.Context, record *OpsBackup) error {
	if DB == nil {
		return ErrProxyStorage
	}
	if record == nil {
		return ErrOpsBackupNotFound
	}
	result := DB.WithContext(ctx).Create(record)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return ErrSystemOperationLocked
	}
	return nil
}

// OpsBackupFinishRecord writes the terminal state of a create or snapshot.
// Only a record still in status (and not purged) is updated; a zero-row
// update is an error, never a silent success.
func OpsBackupFinishRecord(ctx context.Context, id, fromStatus, toStatus string, updates map[string]any) error {
	if DB == nil {
		return ErrProxyStorage
	}
	updates["status"] = toStatus
	result := DB.WithContext(ctx).Model(&OpsBackup{}).
		Where("id = ? AND status = ? AND purge_started_at = 0", id, fromStatus).
		Updates(updates)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return ErrOpsBackupNotFound
	}
	return nil
}

// OpsBackupUpdate takes the global maintenance lock's transaction and
// verifies ownership before applying updates to one record; it is the
// preferred write for restore progress because a lost lease aborts it.
func OpsBackupUpdate(ctx context.Context, lock *OpsBackupLock, id string, fromStatuses []string, updates map[string]any) error {
	if DB == nil {
		return ErrProxyStorage
	}
	apply := func(tx *gorm.DB) error {
		query := tx.Model(&OpsBackup{}).Where("id = ?", id)
		if len(fromStatuses) > 0 {
			query = query.Where("status IN ?", fromStatuses)
		}
		result := query.Updates(updates)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			return ErrOpsBackupNotFound
		}
		return nil
	}
	if lock == nil {
		return apply(DB.WithContext(ctx))
	}
	return lock.Guard(ctx, func(t *OpsBackupLockTxn) error {
		return apply(t.Tx().WithContext(ctx))
	})
}

// DeleteOpsBackupRecord deletes one record after its files were removed. The
// controller calls it only after DeleteOpsBackupFiles succeeded.
func DeleteOpsBackupRecord(ctx context.Context, lock *OpsBackupLock, id string) error {
	if DB == nil {
		return ErrProxyStorage
	}
	if !ValidOpsBackupID(id) {
		return ErrOpsBackupNotFound
	}
	deleteRow := func(tx *gorm.DB) error {
		result := tx.Where("id = ? AND (restore_status IS NULL OR restore_status <> ?)", id, OpsBackupRestoreRunning).Delete(&OpsBackup{})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 1 {
			return nil
		}
		var count int64
		if err := tx.Model(&OpsBackup{}).Where("id = ?", id).Count(&count).Error; err != nil {
			return err
		}
		if count == 0 {
			return ErrOpsBackupNotFound
		}
		return ErrSystemOperationLocked
	}
	if lock == nil {
		return deleteRow(DB.WithContext(ctx))
	}
	return lock.Guard(ctx, func(t *OpsBackupLockTxn) error {
		return deleteRow(t.Tx().WithContext(ctx))
	})
}

// OpsBackupDeleteOne removes one record row (only when no restore is running
// for it) and then its files. The row is deleted first so the archive can
// never reappear after the file is gone.
func DeleteOpsBackup(ctx context.Context, lock *OpsBackupLock, id string) error {
	if !ValidOpsBackupID(id) {
		return ErrOpsBackupNotFound
	}
	if lock != nil {
		if err := lock.VerifyOwnership(ctx); err != nil {
			return err
		}
	}
	if err := DeleteOpsBackupRecord(ctx, nil, id); err != nil {
		return err
	}
	if err := DeleteOpsBackupFiles(id); err != nil {
		// The row is already gone; a leftover file carries no index entry and
		// holds no key material for a valid record. Report so the caller can
		// alert.
		return err
	}
	return nil
}

// OpsBackupArchive describes one archive file resolved from a server-generated
// record id. The path never derives from client input.
type OpsBackupArchive struct {
	Path string
	Size int64
}

// OpenOpsBackupArchiveInfo opens the archive of a record id with its size.
// It exists for the controller streaming download path.
func OpenOpsBackupArchiveInfo(id string) (*os.File, int64, error) {
	return OpenOpsBackupArchive(id)
}

// OpsBackupLockAcquire is AcquireSystemOperationLock under the name the
// maintenance operations use.
func AcquireBackupOperationLock(ctx context.Context, owner, reason string, ttl time.Duration) (*OpsBackupLock, error) {
	return AcquireSystemOperationLock(ctx, owner, reason, ttl)
}

// OpsBackupSafetySnapshot stores the encrypted safety archive that
// OpsBackupCreateSafetySnapshot wrote before a restore replaced the primary
// data. It is keyed to a normal OpsBackup record (the snapshot archive itself
// is listed and downloadable like any other archive) so the operator can
// restore it again from the archive list.
type OpsBackupSafetySnapshot struct {
	Id        uint   `json:"id" gorm:"primaryKey"`
	BackupId  string `json:"backup_id" gorm:"type:varchar(64);not null;uniqueIndex"`
	ArchiveId string `json:"archive_id" gorm:"type:varchar(64);not null;default:''"`
	RestoreId string `json:"restore_id" gorm:"type:varchar(64);not null;default:''"`
	CreatedAt int64  `json:"created_at" gorm:"bigint;not null;default:0"`
}

// OpsBackupKnownTableNames lists the tables present in a fresh schema.

// OpsBackupTableNames lists the tables captured by an archive in restore order
// (parents before children). It is derived from the same model list the
// service exports, so an archive can never carry a table the restore does not
// know about.
func OpsBackupTableNames() []string {
	return slices.Clone(opsBackupRestoreOrder)
}

var opsBackupRestoreOrder = []string{
	"options", "users", "tokens", "channels", "abilities", "redemptions",
	"invitations", "logs", "midjourneys", "top_ups", "quota_data", "tasks",
	"task_plugins", "models", "vendors", "prefill_groups", "setups", "two_fas",
	"two_fa_backup_codes", "checkins", "announcement_interactions", "notice_interactions",
	"subscription_plans", "subscription_orders", "user_subscriptions",
	"subscription_pre_consume_records", "custom_oauth_providers", "user_oauth_bindings",
	"perf_metrics", "system_tasks", "casbin_rule", "authz_roles",
	"user_access_tokens", "channel_key_entries", "proxies", "proxy_nodes",
	"proxy_subscriptions", "channel_affinity_bindings", "accounts", "account_proxy_escrows",
	"cpa_sources", "channel_capacity_policies", "channel_capacity_participants",
	"channel_budget_accounts", "channel_budget_reservations", "channel_budget_reservation_items",
	"channel_budget_operations", "management_operation_batches", "external_identity_claims",
	"passkey_credentials", "login_encryption_keys",
	"request_error_monitor_occurrences", "request_error_monitor_states", "usage_events",
	"usage_hours", "usage_channels", "usage_channel_models", "redemption_batch_claims",
	"model_channel_priorities", "model_key_routes",
}
