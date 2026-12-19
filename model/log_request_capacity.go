package model

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// UsedBytes counts retained legacy capture bytes plus each distinct raw chunk
// and manifest's stored bytes. It is not allocated database-file space. A missing
// measurement is null, never zero.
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
	approxDelta int64
	dirty       bool
	lastAttempt int64
	version     uint64
}

// logRequestCapacityPressure wakes the background capacity sweeper promptly
// whenever live raw writes push usage near or above the configured ceiling.
var logRequestCapacityPressure = make(chan struct{}, 1)

// logRequestContentTables lists every table in LOG_DB that holds raw request
// payloads or their chunked metadata so space reclamation covers all of them.
var logRequestContentTables = []string{
	"log_request_details",
	"log_request_manifests",
	"log_request_chunk_refs",
	"log_request_blobs",
}

const (
	// requestContentHardLimitMinBytes avoids triggering write-side backpressure
	// on tiny byte-exact test fixtures while protecting real MiB/GiB ceilings.
	requestContentHardLimitMinBytes int64 = 1 << 20
	requestContentHardLimitMaxExtra int64 = 128 << 20
)

// LogRequestCapacityPressureNotify returns a channel signaled when live writes
// approach or exceed the configured request-content capacity ceiling.
func LogRequestCapacityPressureNotify() <-chan struct{} {
	return logRequestCapacityPressure
}

func notifyLogRequestCapacityPressure() {
	select {
	case logRequestCapacityPressure <- struct{}{}:
	default:
	}
}

func requestContentHardLimit(maxBytes int64) int64 {
	if maxBytes < requestContentHardLimitMinBytes {
		return 0
	}
	extra := min(maxBytes/10, requestContentHardLimitMaxExtra)
	if maxBytes > operation_setting.MaxRequestContentCapacityBytes-extra {
		return operation_setting.MaxRequestContentCapacityBytes
	}
	return maxBytes + extra
}

// requestContentShouldDropForCapacity enforces a hard write-side guard once
// measured physical usage plus in-flight delta crosses the ceiling headroom,
// preventing sudden bursts from filling disk while waking the sweeper.
func requestContentShouldDropForCapacity(incomingBytes int64) bool {
	maxBytes := operation_setting.LogRequestContentCapacityBytes()
	if maxBytes <= 0 {
		return false
	}
	if incomingBytes < 0 {
		incomingBytes = 0
	}
	requestContentCapacity.Lock()
	var measured int64
	hasMeasurement := requestContentCapacity.store == LOG_DB && requestContentCapacity.status.UsedBytes != nil
	if hasMeasurement {
		measured = *requestContentCapacity.status.UsedBytes
	}
	delta := requestContentCapacity.approxDelta
	requestContentCapacity.Unlock()

	estimated := measured + delta + incomingBytes
	if estimated >= maxBytes*9/10 {
		notifyLogRequestCapacityPressure()
	}
	if !hasMeasurement {
		return false
	}
	hardLimit := requestContentHardLimit(maxBytes)
	return hardLimit > 0 && estimated > hardLimit
}

func recordRequestContentWriteBytes(writtenBytes int64) {
	if writtenBytes <= 0 {
		return
	}
	maxBytes := operation_setting.LogRequestContentCapacityBytes()
	requestContentCapacity.Lock()
	if requestContentCapacity.store == LOG_DB {
		requestContentCapacity.approxDelta += writtenBytes
		var measured int64
		if requestContentCapacity.status.UsedBytes != nil {
			measured = *requestContentCapacity.status.UsedBytes
		}
		if maxBytes > 0 && measured+requestContentCapacity.approxDelta >= maxBytes*9/10 {
			notifyLogRequestCapacityPressure()
		}
	}
	requestContentCapacity.Unlock()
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
	status.LimitBytes = operation_setting.LogRequestContentCapacityBytes()
	return status
}

func logRequestCapacityUsage(ctx context.Context) (int64, error) {
	return requestContentPhysicalUsage(ctx)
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
	return maintainLogRequestCapacity(ctx, now, maxBytes, limit, false)
}

// MaintainConfiguredLogRequestCapacity uses the current published policy at
// each destructive boundary. A completed disable fences the next deletion or
// physical maintenance, including a candidate selected before that disable.
func MaintainConfiguredLogRequestCapacity(ctx context.Context, now int64, limit int) error {
	return maintainLogRequestCapacity(ctx, now, operation_setting.LogRequestContentCapacityBytes(), limit, true)
}

func maintainLogRequestCapacity(ctx context.Context, now, maxBytes int64, limit int, configured bool) error {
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
		requestContentCapacity.approxDelta = 0
		// A restart between a committed deletion and maintenance must retry
		// maintenance even when no additional payload is evicted this tick.
		requestContentCapacity.dirty = true
		requestContentCapacity.lastAttempt = 0
	}
	requestContentCapacity.status.LastSweepAt = now
	requestContentCapacity.Unlock()

	used, err := logRequestCapacityUsage(ctx)
	if err != nil {
		return err
	}
	var errs []error
	if maxBytes > 0 && used > maxBytes {
		evictions := requestContentSweepLimit(limit)
		for batch := range evictions + 1 {
			if configured {
				requestContentCapacityPublicationMutex.Lock()
				maxBytes = operation_setting.LogRequestContentCapacityBytes()
			}
			if maxBytes <= 0 || used <= maxBytes || ctx.Err() != nil {
				if configured {
					requestContentCapacityPublicationMutex.Unlock()
				}
				break
			}
			// Reclaim even recent unreferenced chunks under the cross-node writer
			// gate before considering another manifest. Waiting for ordinary GC's
			// 24-hour grace would evict newer history without freeing old payloads.
			complete, collectErr := collectRequestContentBlobs(ctx, now, requestBlobSweepBatch, true)
			if configured {
				requestContentCapacityPublicationMutex.Unlock()
			}
			if collectErr != nil {
				errs = append(errs, collectErr)
				break
			}
			used, err = logRequestCapacityUsage(ctx)
			if err != nil {
				errs = append(errs, err)
				break
			}
			// A busy writer or another orphan page is not evidence that newer
			// requests must go. Resume cleanup next tick without further eviction.
			if !complete || used <= maxBytes || batch == evictions {
				break
			}
			// Re-select before each deletion: an older writer/task can finish
			// after the preceding deletion, not just between scheduler ticks.
			candidates, err := oldestLogRequestCapacityCandidates(ctx, now, 1)
			if err != nil {
				errs = append(errs, err)
				break
			}
			if len(candidates) == 0 {
				break
			}
			// A failed oldest deletion stops the pass instead of evicting
			// newer content. The transaction rechecks all mutable fences.
			if configured {
				// Option saves commit before acquiring this mutex to publish. No
				// option transaction holds a SQL lock while waiting for this fence.
				// Keep it through this deletion's commit: save=0 can finish only
				// before this boundary or after this one already-started operation.
				requestContentCapacityPublicationMutex.Lock()
				maxBytes = operation_setting.LogRequestContentCapacityBytes()
				if maxBytes <= 0 || used <= maxBytes {
					requestContentCapacityPublicationMutex.Unlock()
					break
				}
			}
			err = reclaimRequestContent(ctx, &candidates[0], false, now+1)
			if configured {
				requestContentCapacityPublicationMutex.Unlock()
			}
			if err != nil {
				errs = append(errs, err)
				break
			}
			// Remeasure after the following chunk collection, including after the
			// final bounded eviction. Subtracting only manifest metadata would
			// falsely attribute its still-allocated chunks to surviving history.
		}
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
	requestContentCapacity.approxDelta = 0
	dirty := requestContentCapacity.dirty
	version := requestContentCapacity.version
	lastAttempt := requestContentCapacity.lastAttempt
	requestContentCapacity.Unlock()
	if configured {
		requestContentCapacityPublicationMutex.Lock()
		defer requestContentCapacityPublicationMutex.Unlock()
		maxBytes = operation_setting.LogRequestContentCapacityBytes()
	}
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
	// A successful ClickHouse merge can leave inactive files pending on the
	// server. Keep that status without rebuilding again until another deletion.
	if err == nil && state != "deferred_writer" {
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

// oldestLogRequestCapacityCandidates filters live work in the primary store
// before LIMIT. This avoids a cursor skipping an older ref whose fence expired
// between ticks, without materializing an unbounded list of pinned payloads.
// Retired late writes remain the existing orphan/recovery sweep's obligation.
func oldestLogRequestCapacityCandidates(ctx context.Context, now int64, limit int) ([]LogRequestContentProtection, error) {
	primary := requestContentStore(DB, ctx)
	statement := &gorm.Statement{DB: primary}
	if err := statement.Parse(&LogRequestContentProtection{}); err != nil {
		return nil, errRequestContentStorage
	}
	var ref, requestID, budgetPending, valid string
	status := "COALESCE(status, '')"
	switch {
	case common.UsingMainDatabase(common.DatabaseTypeMySQL):
		ref = "BINARY JSON_UNQUOTE(JSON_EXTRACT(private_data, '$.request_content.ref')) = BINARY capacity_protection.ref"
		requestID = "BINARY JSON_UNQUOTE(JSON_EXTRACT(private_data, '$.request_content.request_id')) = BINARY capacity_protection.request_id"
		budgetPending = "JSON_UNQUOTE(JSON_EXTRACT(private_data, '$.budget_pending')) = 'true'"
		valid = "JSON_VALID(private_data)"
		status = "BINARY COALESCE(status, '')"
	case common.UsingMainDatabase(common.DatabaseTypePostgreSQL):
		ref = "private_data::json -> 'request_content' ->> 'ref' = capacity_protection.ref"
		requestID = "private_data::json -> 'request_content' ->> 'request_id' = capacity_protection.request_id"
		budgetPending = "private_data::json ->> 'budget_pending' = 'true'"
		// The JSON column itself rejects malformed PostgreSQL values.
		valid = "TRUE"
	default:
		ref = "json_extract(private_data, '$.request_content.ref') = capacity_protection.ref"
		requestID = "json_extract(private_data, '$.request_content.request_id') = capacity_protection.request_id"
		budgetPending = "json_extract(private_data, '$.budget_pending') = 1"
		valid = "json_valid(private_data)"
	}
	// Invalid task JSON is never evidence of inactivity. CASE also prevents
	// SQLite/MySQL from evaluating JSON paths against malformed stored text.
	active := "CASE WHEN private_data IS NULL THEN 0 WHEN NOT " + valid + " THEN 1 WHEN " + ref + " AND " + requestID +
		" AND (" + budgetPending + " OR " + status + " NOT IN (?, ?) OR updated_at > ? OR (" + status + " = ? AND quota > 0)) THEN 1 ELSE 0 END = 1"
	tasks := primary.Model(&Task{}).Select("1").
		Where("task_id = capacity_protection.task_id AND platform = capacity_protection.task_platform AND user_id = capacity_protection.user_id").
		Where(active, TaskStatusSuccess, TaskStatusFailure, common.GetTimestamp()-requestContentLeaseSeconds, TaskStatusFailure)
	var candidates []LogRequestContentProtection
	if err := primary.Model(&LogRequestContentProtection{}).
		Table("? AS capacity_protection", clause.Table{Name: statement.Schema.Table}).
		Where("phase = ? AND writer_until <= ? AND created_at <= ?", requestContentPhaseReady, now, now).
		Where("task_id = '' OR NOT EXISTS (?)", tasks).
		Order("created_at, ref").Limit(requestContentSweepLimit(limit)).Find(&candidates).Error; err != nil {
		return nil, errRequestContentStorage
	}
	return candidates, nil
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
			if mode == 2 {
				// This PRAGMA yields after each freed page. Exec stops at its
				// first row with the SQLite driver, so drain it to completion.
				rows, err := db.Raw("PRAGMA incremental_vacuum").Rows()
				if err != nil {
					return "failed", errors.New("request content SQLite maintenance failed")
				}
				for rows.Next() {
				}
				err = rows.Err()
				closeErr := rows.Close()
				if err != nil || closeErr != nil {
					return "failed", errors.New("request content SQLite maintenance failed")
				}
			} else if err := db.Exec("VACUUM").Error; err != nil {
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
		isMySQL57 := logRequestMySQLVersion57(db)
		allPrivate := true
		for _, table := range logRequestContentTables {
			if table != "log_request_details" && !db.Migrator().HasTable(table) {
				continue
			}
			if !logRequestMySQLPrivateTablespace(db, table) {
				// Unknown metadata is not evidence of filesystem reclamation.
				// Do not move a shared/general table out of its configured space.
				allPrivate = false
				continue
			}
			// TABLESPACE=innodb_file_per_table, FORCE works on supported MySQL
			// versions; MySQL 5.7.8 requires the legacy OPTIMIZE TABLE spelling.
			maintenanceSQL := "ALTER TABLE " + table + " TABLESPACE=innodb_file_per_table, FORCE"
			if isMySQL57 {
				maintenanceSQL = "OPTIMIZE TABLE " + table
			}
			if err := db.Exec(maintenanceSQL).Error; err != nil {
				return "failed", errors.New("request content MySQL maintenance failed")
			}
			if !logRequestMySQLPrivateTablespace(db, table) {
				allPrivate = false
			}
		}
		if !allPrivate {
			return "reusable", nil
		}
		return "reclaimed", nil
	case common.UsingLogDatabase(common.DatabaseTypePostgreSQL):
		for _, table := range logRequestContentTables {
			if table != "log_request_details" && !db.Migrator().HasTable(table) {
				continue
			}
			if err := db.Exec(`VACUUM (ANALYZE) "` + table + `"`).Error; err != nil {
				return "failed", errors.New("request content PostgreSQL maintenance failed")
			}
		}
		return "reusable", nil
	case common.UsingLogDatabase(common.DatabaseTypeClickHouse):
		// Never drop a partition based only on age: a late fenced writer can
		// still own a row in that month. Existing ref mutations are synchronous;
		// FINAL merges their replacements without dropping protected rows.
		for _, table := range logRequestContentTables {
			if table != "log_request_details" && !db.Migrator().HasTable(table) {
				continue
			}
			if err := db.Exec("OPTIMIZE TABLE " + table + " FINAL").Error; err != nil {
				return "failed", errors.New("request content ClickHouse maintenance failed")
			}
		}
		// Inactive parts remain until ClickHouse's old_parts_lifetime expires.
		// A completed merge alone is not evidence that disk bytes were freed.
		return "pending_parts", nil
	default:
		return "unsupported", nil
	}
}

// logRequestMySQLVersion57 selects the supported syntax on minimum-server
// installations without executing unsupported DDL as a feature probe.
func logRequestMySQLVersion57(db *gorm.DB) bool {
	var version string
	if db.Raw("SELECT VERSION()").Scan(&version).Error != nil {
		return false
	}
	return strings.HasPrefix(version, "5.7.")
}

// A global creation default says nothing about an existing table. MySQL 8
// renamed the 5.7 metadata view; both expose the actual table's SPACE_TYPE.
func logRequestMySQLPrivateTablespace(db *gorm.DB, tableName string) bool {
	for _, table := range []string{"information_schema.INNODB_TABLES", "information_schema.INNODB_SYS_TABLES"} {
		var row struct{ SpaceType string }
		err := db.Raw("SELECT SPACE_TYPE AS space_type FROM "+table+" WHERE NAME = CONCAT(DATABASE(), '/', ?)", tableName).Scan(&row).Error
		if err == nil && row.SpaceType != "" {
			return row.SpaceType == "Single"
		}
	}
	return false
}
