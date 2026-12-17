package model

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"

	"github.com/glebarez/sqlite"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

// Ops backup restore support: process-local maintenance mode that pauses
// ordinary request and background database use while the primary data is
// replaced, a dedicated snapshot handle for consistent reads, and a safe
// reopen path.
//
// Maintenance mode is entered by the root restore handler only after the
// read-only archive precheck succeeded. While it is active new gateway
// requests are rejected and background writers skip their work; accepted work
// finishes before the restore starts counting down (WaitOpsBackupMaintenanceDrain).

var opsBackupMaintenance struct {
	active    atomic.Bool
	reason    atomic.Value // string
	inFlight  atomic.Int64
	startedAt atomic.Int64
	changed   chan struct{}
	mu        sync.Mutex
}

func init() {
	opsBackupMaintenance.changed = make(chan struct{})
	opsBackupMaintenance.reason.Store("")
}

// ErrOpsBackupMaintenance is returned by callers that observed maintenance.
var ErrOpsBackupMaintenance = errors.New("service maintenance in progress")

// OpsBackupMaintenanceActive reports whether a restore maintenance window is
// active on this process.
func OpsBackupMaintenanceActive() bool {
	return opsBackupMaintenance.active.Load()
}

// OpsBackupMaintenanceReason returns the active maintenance reason, or "".
func OpsBackupMaintenanceReason() string {
	if !opsBackupMaintenance.active.Load() {
		return ""
	}
	if reason, ok := opsBackupMaintenance.reason.Load().(string); ok {
		return reason
	}
	return ""
}

// EnterOpsBackupMaintenance pauses ordinary database use and returns the
// function that resumes it. It must be called only after the read-only
// precheck succeeded; the release function must always be called.
func EnterOpsBackupMaintenance(reason string) func() {
	opsBackupMaintenance.reason.Store(reason)
	opsBackupMaintenance.startedAt.Store(time.Now().Unix())
	opsBackupMaintenance.active.Store(true)
	var once sync.Once
	return func() {
		once.Do(func() {
			opsBackupMaintenance.active.Store(false)
			opsBackupMaintenance.reason.Store("")
			opsBackupMaintenance.startedAt.Store(0)
		})
	}
}

// BeginOpsBackupMaintenanceRequest marks one operation that may touch the
// primary database. It returns false while maintenance is active and the
// caller must not proceed. When it returns true the release function must be
// called when the operation completes.
func BeginOpsBackupMaintenanceRequest() (release func(), ok bool) {
	opsBackupMaintenance.mu.Lock()
	if opsBackupMaintenance.active.Load() {
		opsBackupMaintenance.mu.Unlock()
		return nil, false
	}
	opsBackupMaintenance.inFlight.Add(1)
	opsBackupMaintenance.mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			opsBackupMaintenance.mu.Lock()
			if opsBackupMaintenance.inFlight.Add(-1) == 0 {
				close(opsBackupMaintenance.changed)
				opsBackupMaintenance.changed = make(chan struct{})
			}
			opsBackupMaintenance.mu.Unlock()
		})
	}, true
}

// WaitOpsBackupMaintenanceDrain waits until every operation accepted before
// maintenance began has completed, or ctx is done. New operations are already
// rejected, so the count can only fall.
func WaitOpsBackupMaintenanceDrain(ctx context.Context) error {
	for {
		opsBackupMaintenance.mu.Lock()
		if opsBackupMaintenance.inFlight.Load() <= 0 {
			opsBackupMaintenance.mu.Unlock()
			return nil
		}
		changed := opsBackupMaintenance.changed
		opsBackupMaintenance.mu.Unlock()
		select {
		case <-changed:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// ReopenLogDBAfterRestore reconnects a separately configured log database if
// the restore closed it (the primary pool is already reopened). The log
// database is never restored; only its connection is re-established.
func ReopenLogDBAfterRestore() error {
	if os.Getenv("LOG_SQL_DSN") == "" {
		if DB != nil && LOG_DB == nil {
			common.SetLogDatabaseType(common.MainDatabaseType())
			LOG_DB = DB
		}
		return nil
	}
	if LOG_DB != nil {
		return nil
	}
	db, dbType, err := chooseDB("LOG_SQL_DSN", true)
	if err != nil {
		return err
	}
	common.SetLogDatabaseType(dbType)
	sqlDB, err := db.DB()
	if err != nil {
		return err
	}
	sqlDB.SetMaxIdleConns(common.GetEnvOrDefault("SQL_MAX_IDLE_CONNS", 100))
	sqlDB.SetMaxOpenConns(common.GetEnvOrDefault("SQL_MAX_OPEN_CONNS", 1000))
	sqlDB.SetConnMaxLifetime(time.Second * time.Duration(common.GetEnvOrDefault("SQL_MAX_LIFETIME", 60)))
	LOG_DB = db
	initCol()
	return nil
}

// OpenOpsBackupSnapshot opens a dedicated, independent database handle for one
// consistent read snapshot and starts a read transaction on it:
//
//	SQLite      a second pool on the same database file; WAL readers see one
//	            committed state
//	MySQL       START TRANSACTION WITH CONSISTENT SNAPSHOT, READ ONLY on the
//	            pool's single connection (tx is nil; close sqlDB to end it)
//	PostgreSQL  READ ONLY transaction set to REPEATABLE READ
//
// The returned *sql.DB is private to the snapshot: roll the transaction back
// (when non-nil) and close the handle when the snapshot is done.
func OpenOpsBackupSnapshot(ctx context.Context) (*sql.DB, *sql.Tx, error) {
	switch common.MainDatabaseType() {
	case common.DatabaseTypeSQLite, common.DatabaseTypeMySQL, common.DatabaseTypePostgreSQL:
	default:
		return nil, nil, ErrProxyStorage
	}
	snapshotDB, err := openOpsBackupSnapshotDB()
	if err != nil {
		return nil, nil, err
	}
	sqlDB, err := snapshotDB.DB()
	if err != nil {
		return nil, nil, err
	}
	dbType := common.MainDatabaseType()
	if dbType == common.DatabaseTypeMySQL {
		// START TRANSACTION WITH CONSISTENT SNAPSHOT pins the MySQL read view;
		// database/sql's BeginTx does not issue it, so the transaction is
		// started explicitly on the pool's single connection.
		sqlDB.SetMaxOpenConns(1)
		if _, err := sqlDB.ExecContext(ctx, "START TRANSACTION WITH CONSISTENT SNAPSHOT, READ ONLY"); err != nil {
			_ = sqlDB.Close()
			return nil, nil, err
		}
		return sqlDB, nil, nil
	}
	// SQLite and PostgreSQL run the snapshot inside one read transaction
	// bound to one connection of the private pool.
	tx, err := sqlDB.BeginTx(ctx, OpsBackupSnapshotOptions())
	if err != nil {
		if dbType == common.DatabaseTypeSQLite {
			tx, err = sqlDB.BeginTx(ctx, nil)
		}
		if err != nil {
			_ = sqlDB.Close()
			return nil, nil, err
		}
	}
	return sqlDB, tx, nil
}

// OpsBackupSnapshotOptions is the SQL transaction configuration of a snapshot
// on one dedicated connection: READ ONLY REPEATABLE READ for both SQLite and
// PostgreSQL.
func OpsBackupSnapshotOptions() *sql.TxOptions {
	return &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: common.MainDatabaseType() != common.DatabaseTypeSQLite}
}

// openOpsBackupSnapshotDB opens a second, independent gorm handle to the
// primary database using the same DSN as the running process. It never shares
// a connection with the primary pool and is closed by the caller.
// sqlitePathFromMainDB returns the DSN the primary handle was opened with so
// the snapshot reads the same file even when tests or an embedder pointed the
// handle at a private database instead of common.SQLitePath.
func sqlitePathFromMainDB() string {
	if DB == nil {
		return ""
	}
	conn, err := DB.DB()
	if err != nil || conn == nil {
		return ""
	}
	var seq int
	var name, file string
	if err := conn.QueryRowContext(context.Background(), "PRAGMA database_list").Scan(&seq, &name, &file); err != nil || name != "main" {
		return ""
	}
	if file == "" {
		return ""
	}
	if strings.Contains(file, "?") {
		return file
	}
	_, params, ok := strings.Cut(common.SQLitePath, "?")
	if !ok {
		return file
	}
	return file + "?" + params
}

func openOpsBackupSnapshotDB() (*gorm.DB, error) {
	config := newGormConfig(false)
	dsn := os.Getenv("SQL_DSN")
	if dsn == "" || strings.HasPrefix(dsn, "local") || strings.HasPrefix(dsn, "postgres://") || strings.HasPrefix(dsn, "postgresql://") {
		switch common.MainDatabaseType() {
		case common.DatabaseTypeSQLite:
			if path := sqlitePathFromMainDB(); path != "" {
				return gorm.Open(sqlite.Open(path), config)
			}
			return gorm.Open(sqlite.Open(common.SQLitePath), config)
		case common.DatabaseTypePostgreSQL:
			return gorm.Open(postgres.Open(withPostgresLockTimeouts(dsn)), config)
		}
	}
	if !strings.Contains(dsn, "parseTime") {
		if strings.Contains(dsn, "?") {
			dsn += "&parseTime=true"
		} else {
			dsn += "?parseTime=true"
		}
	}
	return gorm.Open(mysql.Open(dsn), config)
}

// OpsBackupMigrationStage identifies how far ReopenMainDBAfterRestore got when
// it failed, so a caller can report a fixed stage code without driver text.
type OpsBackupMigrationStage string

const (
	OpsBackupStageNone      OpsBackupMigrationStage = ""
	OpsBackupStageConnect   OpsBackupMigrationStage = "connect"
	OpsBackupStageMigrate   OpsBackupMigrationStage = "migrate"
	OpsBackupStageOptions   OpsBackupMigrationStage = "options"
	OpsBackupStagePostCheck OpsBackupMigrationStage = "health"
)

// ReopenMainDBAfterRestore replaces the primary pool inside a running restore:
// it connects a new pool with the same DSN and assigns it. The old pool must
// already be closed by CloseMainDBForRestore. Migrations, option loading,
// cache publication and the health check run after the restore committed
// (FinalizeMainDBAfterRestore).
func ReopenMainDBAfterRestore() (OpsBackupMigrationStage, error) {
	ResetUserSessionSigningKeyState()
	db, dbType, err := chooseDB("SQL_DSN", false)
	if err != nil {
		return OpsBackupStageConnect, err
	}
	if common.DebugEnabled {
		db = db.Debug()
	}
	sqlDB, err := db.DB()
	if err != nil {
		return OpsBackupStageConnect, err
	}
	sqlDB.SetMaxIdleConns(common.GetEnvOrDefault("SQL_MAX_IDLE_CONNS", 100))
	sqlDB.SetMaxOpenConns(common.GetEnvOrDefault("SQL_MAX_OPEN_CONNS", 1000))
	sqlDB.SetConnMaxLifetime(time.Second * time.Duration(common.GetEnvOrDefault("SQL_MAX_LIFETIME", 60)))
	common.SetMainDatabaseType(dbType)
	if os.Getenv("LOG_SQL_DSN") == "" {
		common.SetLogDatabaseType(dbType)
		LOG_DB = db
	}
	DB = db
	initCol()
	return OpsBackupStageNone, nil
}

// FinalizeMainDBAfterRestore makes the restored primary data usable on the
// reopened pool: migrations for a restored schema that predates newer tables,
// every stored option, the channel cache, user groups and a health check. The
// caller must hold maintenance mode.
func FinalizeMainDBAfterRestore() (OpsBackupMigrationStage, error) {
	if DB == nil {
		return OpsBackupStageConnect, ErrProxyStorage
	}
	dbType := common.MainDatabaseType()
	if dbType == common.DatabaseTypeMySQL {
		if err := checkMySQLChineseSupport(DB); err != nil {
			return OpsBackupStageConnect, err
		}
	}
	if err := ensureUserQuotaColumns(DB, dbType); err != nil {
		return OpsBackupStageMigrate, err
	}
	if err := migrateDB(); err != nil {
		return OpsBackupStageMigrate, err
	}
	if err := LoadOptionsFromDatabase(); err != nil {
		return OpsBackupStageOptions, err
	}
	if err := verifyRestoredPrimaryDatabase(); err != nil {
		return OpsBackupStagePostCheck, err
	}
	InitChannelCache()
	RefreshUserGroupCache(0)
	return OpsBackupStageNone, nil
}

// verifyRestoredPrimaryDatabase proves the reopened pool can serve a query.
func verifyRestoredPrimaryDatabase() error {
	if DB == nil {
		return ErrProxyStorage
	}
	sqlDB, err := DB.DB()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := sqlDB.PingContext(ctx); err != nil {
		return err
	}
	var one int
	return DB.WithContext(ctx).Raw("SELECT 1").Scan(&one).Error
}

// CloseMainDBForRestore closes the primary pool after accepted work drained.
// The raw request writer is flushed but not shut down: maintenance mode stops
// new raw writes while the pool is down, and its queues stay usable after the
// restore reopens the pool. A separately configured log database is left open.
func CloseMainDBForRestore(ctx context.Context) error {
	ResetUserSessionSigningKeyState()
	if err := FlushLogRequestRawWriter(ctx); err != nil {
		return err
	}
	if DB == nil {
		return nil
	}
	primary := DB
	if LOG_DB == primary {
		LOG_DB = nil
	}
	DB = nil
	return closeDB(primary)
}
