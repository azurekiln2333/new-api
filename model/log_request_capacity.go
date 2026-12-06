package model

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const requestContentCapacityMigrationKey = "internal.log_request_capacity.options_v1"

// The requested capacity name was previously the per-request capture budget.
// Move that saved value once, atomically, before any node publishes options.
// Upgrade all serving nodes before enabling capacity: old binaries interpret
// the old key as a per-request budget and cannot participate in this contract.
func migrateRequestContentCapacityOptions(db *gorm.DB) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return requestContentStore(db, ctx).Transaction(func(tx *gorm.DB) error {
		marker := Option{Key: requestContentCapacityMigrationKey, Value: "pending"}
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&marker).Error; err != nil {
			return err
		}
		if err := lockForUpdate(tx).Where(&Option{Key: marker.Key}).Take(&marker).Error; err != nil {
			return err
		}
		if marker.Value == "done" {
			return nil
		}
		var legacy Option
		err := tx.Where(&Option{Key: operation_setting.RequestContentMaxBytesOptionKey}).Take(&legacy).Error
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if err == nil {
			if err := operation_setting.ValidateLogStorageOption(operation_setting.RequestContentCaptureMaxBytesOptionKey, legacy.Value); err != nil {
				return err
			}
			capture := Option{Key: operation_setting.RequestContentCaptureMaxBytesOptionKey, Value: legacy.Value}
			if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&capture).Error; err != nil {
				return err
			}
		}
		capacity := Option{Key: operation_setting.RequestContentMaxBytesOptionKey, Value: "0"}
		if err := tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "key"}}, DoUpdates: clause.AssignmentColumns([]string{"value"})}).Create(&capacity).Error; err != nil {
			return err
		}
		return tx.Model(&Option{}).Where(&Option{Key: marker.Key}).Update("value", "done").Error
	})
}

// UsedBytes counts original captured JSON bytes, not compressed payload bytes
// or physical database allocation. A missing measurement is null, never zero.
type LogRequestCapacityStatus struct {
	UsedBytes       *int64 `json:"used_bytes"`
	LimitBytes      int64  `json:"limit_bytes"`
	MeasuredAt      int64  `json:"measured_at"`
	LastSweepAt     int64  `json:"last_sweep_at"`
	LastReclaimedAt int64  `json:"last_reclaimed_at"`
	Engine          string `json:"engine"`
	ReclaimState    string `json:"reclaim_state"`
}

var requestContentCapacity struct {
	sync.Mutex
	store       *gorm.DB
	status      LogRequestCapacityStatus
	dirty       bool
	lastAttempt int64
	cursorAt    int64
	cursorRef   string
	version     uint64
}

// The scheduler and physical maintenance share this lock. API reads take only
// the short snapshot lock and never wait for a table rebuild or run SUM.
var requestContentCapacitySweep sync.Mutex

func GetLogRequestCapacityStatus() LogRequestCapacityStatus {
	requestContentCapacity.Lock()
	status := requestContentCapacity.status
	if requestContentCapacity.store != LOG_DB {
		status = LogRequestCapacityStatus{ReclaimState: "pending"}
	}
	if status.UsedBytes != nil {
		value := *status.UsedBytes
		status.UsedBytes = &value
	}
	requestContentCapacity.Unlock()
	status.Engine = string(common.LogDatabaseType())
	status.LimitBytes = operation_setting.LogRequestContentMaxBytes()
	return status
}

func logRequestCapacityUsage(ctx context.Context) (int64, error) {
	if LOG_DB == nil {
		return 0, errRequestContentNoStore
	}
	var used int64
	if err := requestContentStore(LOG_DB, ctx).Model(&LogRequestDetail{}).
		Select("COALESCE(SUM(captured_bytes), 0)").Scan(&used).Error; err != nil || used < 0 {
		return 0, errRequestContentStorage
	}
	return used, nil
}

func markLogRequestCapacityDirty() {
	requestContentCapacity.Lock()
	defer requestContentCapacity.Unlock()
	if requestContentCapacity.store == LOG_DB {
		requestContentCapacity.dirty = true
		if requestContentCapacity.status.ReclaimState == "reclaimed" || requestContentCapacity.status.ReclaimState == "reusable" {
			requestContentCapacity.status.ReclaimState = "pending"
		}
		requestContentCapacity.version++
	}
}

// MaintainLogRequestCapacity inspects at most limit oldest payloads per tick.
// Day/orphan cleanup runs first; capacity then removes only the remaining
// excess. Rechecking live usage on every tick/batch makes the union of the two
// triggers resumable without rounding a ref tie into a timestamp-only cutoff.
func MaintainLogRequestCapacity(ctx context.Context, now, maxBytes int64, limit int) error {
	if DB == nil || LOG_DB == nil {
		return errRequestContentNoStore
	}
	if !requestContentCapacitySweep.TryLock() {
		return nil
	}
	defer requestContentCapacitySweep.Unlock()
	requestContentCapacity.Lock()
	if requestContentCapacity.store != LOG_DB {
		requestContentCapacity.store = LOG_DB
		requestContentCapacity.status = LogRequestCapacityStatus{ReclaimState: "pending"}
		// A restart between a committed deletion and maintenance must retry
		// maintenance even when no additional payload is evicted this tick.
		requestContentCapacity.dirty = true
		requestContentCapacity.lastAttempt = 0
		requestContentCapacity.cursorAt, requestContentCapacity.cursorRef = 0, ""
	}
	requestContentCapacity.status.LastSweepAt = now
	cursorAt, cursorRef := requestContentCapacity.cursorAt, requestContentCapacity.cursorRef
	requestContentCapacity.Unlock()

	used, err := logRequestCapacityUsage(ctx)
	if err != nil {
		return err
	}
	var errs []error
	if maxBytes > 0 && used > maxBytes {
		var details []LogRequestDetail
		query := requestContentStore(LOG_DB, ctx).Select("ref", "created_at").Where("created_at <= ?", now)
		if cursorRef != "" {
			query = query.Where("created_at > ? OR (created_at = ? AND ref > ?)", cursorAt, cursorAt, cursorRef)
		}
		if err := query.Order("created_at, ref").Limit(requestContentSweepLimit(limit)).Find(&details).Error; err != nil {
			return errRequestContentStorage
		}
		for _, detail := range details {
			if used <= maxBytes || ctx.Err() != nil {
				break
			}
			cursorAt, cursorRef = detail.CreatedAt, detail.Ref
			var candidate LogRequestContentProtection
			err := requestContentStore(DB, ctx).Where("ref = ? AND phase IN ? AND writer_until <= ?", detail.Ref,
				[]string{requestContentPhaseReady, requestContentPhaseRetired}, now).Take(&candidate).Error
			if errors.Is(err, gorm.ErrRecordNotFound) {
				continue
			}
			if err != nil {
				errs = append(errs, errRequestContentStorage)
				break
			}
			// Existing locks recheck generation, writer fence and active task
			// state. Retire even still-linked content, preserving usage logs.
			if err := reclaimRequestContent(ctx, &candidate, false, now+1); err != nil {
				errs = append(errs, err)
				continue
			}
			// A log-store ref can have physical duplicates (ClickHouse). Read
			// actual usage instead of subtracting one candidate's byte count;
			// concurrent inserts also participate in the next eviction decision.
			used, err = logRequestCapacityUsage(ctx)
			if err != nil {
				errs = append(errs, err)
				break
			}
		}
		// An in-memory scan cursor advances past pinned prefixes. It is not
		// a deletion cutoff: every ref is locked and revalidated, each page
		// is oldest-first, and a crash or completed scan restarts at the oldest.
		if len(details) < requestContentSweepLimit(limit) || used <= maxBytes {
			cursorAt, cursorRef = 0, ""
		}
	} else {
		cursorAt, cursorRef = 0, ""
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	used, err = logRequestCapacityUsage(ctx)
	if err != nil {
		return errors.Join(append(errs, err)...)
	}
	requestContentCapacity.Lock()
	requestContentCapacity.status.UsedBytes = &used
	requestContentCapacity.status.MeasuredAt = now
	requestContentCapacity.cursorAt, requestContentCapacity.cursorRef = cursorAt, cursorRef
	dirty := requestContentCapacity.dirty
	version := requestContentCapacity.version
	lastAttempt := requestContentCapacity.lastAttempt
	requestContentCapacity.Unlock()
	if maxBytes <= 0 || !dirty {
		return errors.Join(errs...)
	}
	// Rebuilds are expensive: at most once per hour, including failed or
	// writer-deferred attempts. They run outside deletion transactions.
	if lastAttempt != 0 && now-lastAttempt < int64(time.Hour/time.Second) {
		return errors.Join(errs...)
	}
	requestContentCapacity.Lock()
	requestContentCapacity.lastAttempt = now
	requestContentCapacity.Unlock()
	state, err := reclaimLogRequestStore(ctx, now)
	requestContentCapacity.Lock()
	requestContentCapacity.status.ReclaimState = state
	if err == nil && state != "deferred_writer" && state != "pending_parts" {
		requestContentCapacity.dirty = requestContentCapacity.version != version
		if requestContentCapacity.dirty {
			requestContentCapacity.status.ReclaimState = "pending"
		}
		if state == "reclaimed" {
			requestContentCapacity.status.LastReclaimedAt = now
		}
	}
	requestContentCapacity.Unlock()
	if err != nil {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// Engine maintenance is deliberately separate from logical capacity. In
// particular plain PostgreSQL VACUUM makes space reusable, NOT smaller on disk.
func reclaimLogRequestStore(ctx context.Context, now int64) (string, error) {
	db := requestContentStore(LOG_DB, ctx)
	switch {
	case common.UsingLogDatabase(common.DatabaseTypeSQLite):
		if requestContentSameStore() {
			var live []LogRequestContentProtection
			if err := requestContentStore(DB, ctx).Select("ref").Where("writer_until > ? OR phase IN ?", now,
				[]string{requestContentPhaseWritePending, requestContentPhaseLinkPending}).Limit(1).Find(&live).Error; err != nil {
				return "failed", errRequestContentStorage
			}
			pool, err := LOG_DB.DB()
			if err != nil {
				return "failed", errRequestContentStorage
			}
			if len(live) > 0 || pool.Stats().InUse > 0 {
				return "deferred_writer", nil
			}
		}
		var freePages int64
		if err := db.Raw("PRAGMA freelist_count").Scan(&freePages).Error; err != nil {
			return "failed", errRequestContentStorage
		}
		if freePages > 0 {
			var mode int
			if err := db.Raw("PRAGMA auto_vacuum").Scan(&mode).Error; err != nil {
				return "failed", errRequestContentStorage
			}
			statement := "VACUUM"
			if mode == 2 {
				statement = "PRAGMA incremental_vacuum"
			}
			if err := db.Exec(statement).Error; err != nil {
				return "failed", errors.New("request content SQLite maintenance failed")
			}
		}
		// Checkpoint WAL pages as well; a busy checkpoint is deferred, never
		// represented as a successful return of filesystem space.
		var checkpoint struct{ Busy, Log, Checkpointed int }
		if err := db.Raw("PRAGMA wal_checkpoint(TRUNCATE)").Scan(&checkpoint).Error; err != nil {
			return "failed", errors.New("request content SQLite maintenance failed")
		}
		if checkpoint.Busy != 0 {
			return "deferred_writer", nil
		}
		return "reclaimed", nil
	case common.UsingLogDatabase(common.DatabaseTypeMySQL):
		var filePerTable int
		if err := db.Raw("SELECT @@innodb_file_per_table").Scan(&filePerTable).Error; err != nil {
			return "failed", errRequestContentStorage
		}
		if filePerTable == 0 {
			return "reusable", nil
		}
		// OPTIMIZE returns a result set, including engine errors as rows.
		var result []struct {
			MsgType string `gorm:"column:Msg_type"`
			MsgText string `gorm:"column:Msg_text"`
		}
		if err := db.Raw("OPTIMIZE TABLE log_request_details").Scan(&result).Error; err != nil {
			return "failed", errors.New("request content MySQL maintenance failed")
		}
		for _, row := range result {
			if row.MsgType == "status" && row.MsgText == "OK" {
				return "reclaimed", nil
			}
		}
		return "failed", errors.New("request content MySQL maintenance failed")
	case common.UsingLogDatabase(common.DatabaseTypePostgreSQL):
		if err := db.Exec(`VACUUM (ANALYZE) "log_request_details"`).Error; err != nil {
			return "failed", errors.New("request content PostgreSQL maintenance failed")
		}
		return "reusable", nil
	case common.UsingLogDatabase(common.DatabaseTypeClickHouse):
		// Never drop a partition based only on age: a late fenced writer can
		// still own a row in that month. Existing ref mutations are synchronous;
		// FINAL merges their replacements without dropping protected rows.
		if err := db.Exec("OPTIMIZE TABLE log_request_details FINAL").Error; err != nil {
			return "failed", errors.New("request content ClickHouse maintenance failed")
		}
		// Inactive parts remain until ClickHouse's old_parts_lifetime expires.
		// A completed merge alone is not evidence that disk bytes were freed.
		return "pending_parts", nil
	default:
		return "unsupported", nil
	}
}
