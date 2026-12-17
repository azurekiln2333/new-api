package model

import (
	"path/filepath"
	"testing"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// TestOpsBackupRestoreStartedColumnMigration proves an ops_backups table from
// the earlier build (column restore_started) is upgraded in place to
// restore_started_at on a fresh model instance, keeping existing restore state.
func TestOpsBackupRestoreStartedColumnMigration(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy-ops-backup.db")
	db, err := gorm.Open(sqlite.Open(path), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() })
	require.NoError(t, db.Exec(`CREATE TABLE ops_backups (id TEXT PRIMARY KEY, restore_status TEXT, restore_started INTEGER, restored_at INTEGER)`).Error)
	require.NoError(t, db.Exec(`INSERT INTO ops_backups (id, restore_status, restore_started, restored_at) VALUES ('legacy-1', 'completed', 1700000000, 1700000100)`).Error)
	require.NoError(t, migrateOpsBackupRestoreStateColumns(db))
	assert.True(t, db.Migrator().HasColumn(&OpsBackup{}, "restore_started_at"))
	var row struct {
		Id             string
		RestoreStatus  string
		RestoreStarted int64 `gorm:"column:restore_started_at"`
		RestoredAt     int64
	}
	require.NoError(t, db.Raw("SELECT id, restore_status, restore_started_at, restored_at FROM ops_backups WHERE id = ?", "legacy-1").Scan(&row).Error)
	assert.Equal(t, "completed", row.RestoreStatus)
	assert.Equal(t, int64(1700000000), row.RestoreStarted)
	assert.Equal(t, int64(1700000100), row.RestoredAt)
	// The migration is idempotent: a second startup changes nothing.
	require.NoError(t, migrateOpsBackupRestoreStateColumns(db))
}
