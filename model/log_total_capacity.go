package model

import (
	"context"
	"database/sql"
	"errors"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"gorm.io/gorm"
)

// LogTotalCapacityMeasurement estimates the live bytes held by the nine
// log-storage tables the admin storage view lists. It is deliberately NOT a
// full-table SUM(LENGTH(...)) scan: on a 1.9 GB logs / 1.2 GB usage_events
// production table a periodic full scan would saturate the database. Row
// counts come from database statistics (or a primary-key range count) and the
// average row width from a bounded primary-key sample (at most 1000 rows).
// Measured is false when any counted table cannot be estimated; callers then
// leave every row alone.
type LogTotalCapacityMeasurement struct {
	Bytes         int64
	Measured      bool
	Sampled       int
	Tables        map[string]int64
	avgRowBytes   map[string]float64
	tableRows     map[string]int64
	tableRowBytes map[string]float64
	// ReclaimableBytes is the part of Bytes the sweeper can actually lower:
	// append-only tables (archived hourly totals, legacy acknowledgements,
	// content protections) are shown in Bytes but never drive a delete.
	ReclaimableBytes int64
}

// LogTotalCapacityStatus is the admin-facing result of the last capacity
// sweep. Reason is a fixed code so the console can show a specific sentence
// instead of a generic success/failure. UsedBytes is the estimate measured on
// live rows; DiskBytes is the database-allocated size (which does not shrink
// after deletes and is shown separately only for the operator's information).
type LogTotalCapacityStatus struct {
	UsedBytes       *int64 `json:"used_bytes"`
	DiskBytes       *int64 `json:"disk_bytes"`
	LimitBytes      int64  `json:"limit_bytes"`
	MeasuredAt      int64  `json:"measured_at"`
	LastSweepAt     int64  `json:"last_sweep_at"`
	Reason          string `json:"reason"`
	BlockedRows     int64  `json:"blocked_rows"`
	DeletedLogs     int64  `json:"deleted_logs"`
	DeletedEvents   int64  `json:"deleted_events"`
	DeletedContents int64  `json:"deleted_contents"`
	Engine          string `json:"engine"`
	TargetPercent   int    `json:"target_percent"`
	UnmeasuredTable string `json:"unmeasured_table,omitempty"`
}

const (
	LogTotalCapacityReasonNotRun            = "not_run"
	LogTotalCapacityReasonUnlimited         = "unlimited"
	LogTotalCapacityReasonBelowLimit        = "below_limit"
	LogTotalCapacityReasonSwept             = "swept"
	LogTotalCapacityReasonUnmeasurable      = "unmeasurable"
	LogTotalCapacityReasonBlocked           = "blocked"
	LogTotalCapacityReasonMeasurementFailed = "measurement_failed"
	LogTotalCapacityReasonBatchLimit        = "batch_limit"
	LogTotalCapacityReasonContextDone       = "context_done"

	// logTotalCapacityTargetPercent is the live-data target a sweep stops at:
	// below ninety percent of the configured ceiling.
	logTotalCapacityTargetPercent = 90
)

const (
	// logTotalCapacityMeasureTimeout bounds one whole measurement so a slow
	// database never stalls the sweeper or the console request.
	logTotalCapacityMeasureTimeout = 5 * time.Second
	// logTotalCapacitySampleRows is the maximum primary-key sample used to
	// estimate the average row width; it never grows above 1000.
	logTotalCapacitySampleRows = 1000
	// logTotalCapacityCacheTTL keeps a measurement for at least ten minutes.
	logTotalCapacityCacheTTL = 10 * time.Minute
	// logTotalCapacityCountPageRows caps one primary-key page of a SQLite
	// row count; the walk never issues a whole-table COUNT(*).
	logTotalCapacityCountPageRows = 1000
	// logTotalCapacityCountMaxPages bounds that walk so a huge table reports
	// unknown instead of being scanned.
	logTotalCapacityCountMaxPages = 256
)

// Table names used by the per-table row correction keys.
const (
	logTotalCapacityTableLogs          = "logs"
	logTotalCapacityTableUsageEvents   = "usage_events"
	logTotalCapacityTableContentDetail = "log_request_details"
)

var logTotalCapacity = struct {
	sync.Mutex
	status     LogTotalCapacityStatus
	cache      *logTotalCapacityCachedMeasurement
	correction logTotalCapacityDelta
	// cursor is the last (created_at, id) position a deletion pass reached when
	// every walked row was blocked. It resets whenever the archive boundary
	// changes, since a newly archived hour may admit earlier rows.
	cursorCreatAt  int64
	cursorID       int
	cursorBoundary int64
}{}

// logTotalCapacityCachedMeasurement is the last full estimate plus the per
// table row counts corrected since it was taken. Each table is priced with its
// own sampled average row width.
type logTotalCapacityCachedMeasurement struct {
	measurement LogTotalCapacityMeasurement
	at          time.Time
	rowBytes    map[string]float64
	addedRows   map[string]int64
	deletedRows map[string]int64
}

type logTotalCapacityDelta struct {
	addedRows   map[string]int64
	deletedRows map[string]int64
	avgRowBytes map[string]float64
	// untouched keeps the historical scalar pair for callers that do not name
	// a table (the archive and request-content paths).
	added   int64
	deleted int64
	avg     float64
}

// logTotalCapacityMeasurementRunner is the swappable measurement seam so tests
// can inject a slow or failing measurement without touching the real query.
var logTotalCapacityMeasurementRunner = measureLogTotalCapacityEstimate

// logTotalCapacityPressure wakes the background swapper when live writes push
// the log tables toward the ceiling. Buffered one so a signal raised while the
// sweeper is busy is not lost.
var logTotalCapacityPressure = make(chan struct{}, 1)

const (
	logTotalCapacityBatch          = 1000
	logTotalCapacityEventBatch     = 1000
	logTotalCapacityRequestContent = 200
	logTotalCapacityMaxPasses      = 64
	// logTotalCapacitySweepTimeBudget bounds one whole sweep so the master
	// loop yields between batches and never holds the database for minutes.
	logTotalCapacitySweepTimeBudget = 2 * time.Minute
)

// LogTotalCapacityPressureNotify returns the channel a live write signals when
// log volume approaches or crosses the configured ceiling.
func LogTotalCapacityPressureNotify() <-chan struct{} {
	return logTotalCapacityPressure
}

func recordLogTotalCapacityPressure() {
	select {
	case logTotalCapacityPressure <- struct{}{}:
	default:
	}
}

func drainLogTotalCapacityPressure() {
	for {
		select {
		case <-logTotalCapacityPressure:
		default:
			return
		}
	}
}

func resetLogTotalCapacityState() {
	logTotalCapacity.Lock()
	logTotalCapacity.status = LogTotalCapacityStatus{}
	logTotalCapacity.cache = nil
	logTotalCapacity.correction = logTotalCapacityDelta{}
	logTotalCapacity.cursorCreatAt = 0
	logTotalCapacity.cursorID = 0
	logTotalCapacity.cursorBoundary = 0
	logTotalCapacity.Unlock()
	drainLogTotalCapacityPressure()
}

// notifyLogTotalCapacityWrite adjusts the cached estimate for live row
// insertions/deletions between measurements. The three-argument form is kept
// for callers that only have the raw row delta; production callbacks go
// through notifyLogTotalCapacityTableWrite so each table prices its own rows.
func notifyLogTotalCapacityWrite(addedRows, deletedRows int64, avgRowBytes float64) {
	if addedRows == 0 && deletedRows == 0 {
		return
	}
	logTotalCapacity.Lock()
	if avgRowBytes > 0 {
		logTotalCapacity.correction.avg = avgRowBytes
	}
	if addedRows > 0 {
		logTotalCapacity.correction.added += addedRows
	}
	if deletedRows > 0 {
		logTotalCapacity.correction.deleted += deletedRows
	}
	cached := logTotalCapacity.cache
	logTotalCapacity.Unlock()
	if cached == nil || cached.measurement.Bytes <= 0 {
		return
	}
	estimate := cachedEstimateLocked()
	ceiling := operation_setting.LogTotalCapacityBytes()
	if ceiling > 0 && estimate >= ceiling*logTotalCapacityTargetPercent/100 {
		recordLogTotalCapacityPressure()
	}
}

// notifyLogTotalCapacityTableWrite adjusts the cached estimate for one table's
// live rows. addedRows and deletedRows are signed deltas for that table only.
func notifyLogTotalCapacityTableWrite(table string, addedRows, deletedRows int64) {
	if table == "" || (addedRows == 0 && deletedRows == 0) {
		return
	}
	logTotalCapacity.Lock()
	ensureLogTotalCapacityDeltaMapsLocked()
	if addedRows > 0 {
		logTotalCapacity.correction.addedRows[table] += addedRows
	} else if addedRows < 0 {
		logTotalCapacity.correction.deletedRows[table] += -addedRows
	}
	if deletedRows > 0 {
		logTotalCapacity.correction.deletedRows[table] += deletedRows
	}
	cached := logTotalCapacity.cache
	logTotalCapacity.Unlock()
	if cached == nil || cached.measurement.Bytes <= 0 {
		return
	}
	estimate := cachedEstimateLocked()
	ceiling := operation_setting.LogTotalCapacityBytes()
	if ceiling > 0 && estimate >= ceiling*logTotalCapacityTargetPercent/100 {
		recordLogTotalCapacityPressure()
	}
}

func ensureLogTotalCapacityDeltaMapsLocked() {
	if logTotalCapacity.correction.addedRows == nil {
		logTotalCapacity.correction.addedRows = map[string]int64{}
	}
	if logTotalCapacity.correction.deletedRows == nil {
		logTotalCapacity.correction.deletedRows = map[string]int64{}
	}
	if logTotalCapacity.correction.avgRowBytes == nil {
		logTotalCapacity.correction.avgRowBytes = map[string]float64{}
	}
}

// recordLogTotalCapacityDeleteCounts feeds the live correction for rows the
// sweeper itself just deleted (untyped archive and request-content paths).
func recordLogTotalCapacityDeleteCounts(deletedRows int64) {
	if deletedRows <= 0 {
		return
	}
	logTotalCapacity.Lock()
	logTotalCapacity.correction.deleted += deletedRows
	logTotalCapacity.Unlock()
}

func cachedEstimateLocked() int64 {
	logTotalCapacity.Lock()
	defer logTotalCapacity.Unlock()
	return cachedEstimateUnlocked()
}

func cachedEstimateUnlocked() int64 {
	if logTotalCapacity.cache == nil {
		return 0
	}
	cached := logTotalCapacity.cache
	estimate := cached.measurement.Bytes
	for table, rows := range cached.measurement.tableRows {
		rowBytes := cached.rowBytes[table]
		if rowBytes <= 0 {
			continue
		}
		current := rows + logTotalCapacity.correction.addedRows[table] - logTotalCapacity.correction.deletedRows[table]
		if current < 0 {
			current = 0
		}
		estimate += int64(float64(current-rows) * rowBytes)
	}
	untyped := logTotalCapacity.correction.added - logTotalCapacity.correction.deleted
	if untyped != 0 {
		avg := logTotalCapacity.correction.avg
		if avg <= 0 && len(cached.rowBytes) > 0 {
			for _, value := range cached.rowBytes {
				avg += value
			}
			avg /= float64(len(cached.rowBytes))
		}
		if avg > 0 {
			estimate += int64(float64(untyped) * avg)
		}
	}
	if estimate < 0 {
		return 0
	}
	return estimate
}

// cachedReclaimableEstimateUnlocked mirrors cachedEstimateUnlocked over the
// reclaimable part only: append-only tables are counted in the displayed total
// but never drive a delete decision.
func cachedReclaimableEstimateUnlocked() int64 {
	if logTotalCapacity.cache == nil {
		return 0
	}
	cached := logTotalCapacity.cache
	estimate := cached.measurement.ReclaimableBytes
	for table, rows := range cached.measurement.tableRows {
		if appendOnlyLogStorageTables[table] {
			continue
		}
		rowBytes := cached.rowBytes[table]
		if rowBytes <= 0 {
			continue
		}
		current := rows + logTotalCapacity.correction.addedRows[table] - logTotalCapacity.correction.deletedRows[table]
		if current < 0 {
			current = 0
		}
		estimate += int64(float64(current-rows) * rowBytes)
	}
	if estimate < 0 {
		return 0
	}
	return estimate
}

// GetLogTotalCapacityStatus returns the last sweep result with the current
// configured limit. UsedBytes is nil until a measurement succeeds.
func GetLogTotalCapacityStatus() LogTotalCapacityStatus {
	logTotalCapacity.Lock()
	status := logTotalCapacity.status
	if status.UsedBytes != nil {
		value := *status.UsedBytes
		status.UsedBytes = &value
	}
	logTotalCapacity.Unlock()
	status.Engine = string(common.LogDatabaseType())
	status.LimitBytes = operation_setting.LogTotalCapacityBytes()
	status.TargetPercent = logTotalCapacityTargetPercent
	if status.Reason == "" {
		if status.LastSweepAt == 0 {
			status.Reason = LogTotalCapacityReasonNotRun
		} else if status.LimitBytes <= 0 {
			status.Reason = LogTotalCapacityReasonUnlimited
		}
	}
	return status
}

// MeasureLogStorageBytes estimates the live bytes of every counted log table.
// It uses database statistics for row counts and at most a 1000-row primary
// key sample for the average row width; it never issues an unconditional
// full-table aggregate. A whole measurement is bounded by a 5 second timeout
// and results are cached for at least ten minutes, with live row deltas
// applied in between.
func MeasureLogStorageBytes(ctx context.Context) (LogTotalCapacityMeasurement, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	measureCtx, cancel := context.WithTimeout(ctx, logTotalCapacityMeasureTimeout)
	defer cancel()
	measurement, err := measureLogStorageBytesCached(measureCtx, false)
	if err == nil {
		logTotalCapacity.Lock()
		if measurement.Measured {
			value := measurement.Bytes
			logTotalCapacity.status.UsedBytes = &value
			logTotalCapacity.status.MeasuredAt = common.GetTimestamp()
			logTotalCapacity.status.UnmeasuredTable = ""
		} else {
			logTotalCapacity.status.UsedBytes = nil
			logTotalCapacity.status.UnmeasuredTable = firstUnmeasuredLogTable(measurement)
		}
		logTotalCapacity.Unlock()
	}
	return measurement, err
}

// measureLogStorageBytesCached returns the cached estimate when it is fresh
// and not forced, otherwise it takes a new bounded sample.
func measureLogStorageBytesCached(ctx context.Context, force bool) (LogTotalCapacityMeasurement, error) {
	logTotalCapacity.Lock()
	cached := logTotalCapacity.cache
	if !force && cached != nil && time.Since(cached.at) < logTotalCapacityCacheTTL {
		estimate := cachedEstimateUnlocked()
		reclaimable := cachedReclaimableEstimateUnlocked()
		measurement := cached.measurement
		measurement.Bytes = estimate
		measurement.ReclaimableBytes = reclaimable
		logTotalCapacity.Unlock()
		return measurement, nil
	}
	logTotalCapacity.Unlock()

	measureCtx, cancel := context.WithTimeout(ctx, logTotalCapacityMeasureTimeout)
	defer cancel()
	measurement, err := logTotalCapacityMeasurementRunner(measureCtx)
	if err != nil {
		return LogTotalCapacityMeasurement{Tables: measurement.Tables}, err
	}
	rowBytes := map[string]float64{}
	if len(measurement.tableRowBytes) > 0 {
		for table, value := range measurement.tableRowBytes {
			rowBytes[table] = value
		}
	} else if len(measurement.avgRowBytes) > 0 {
		for table, value := range measurement.avgRowBytes {
			rowBytes[table] = value
		}
	}
	logTotalCapacity.Lock()
	logTotalCapacity.cache = &logTotalCapacityCachedMeasurement{
		measurement: measurement, at: time.Now(), rowBytes: rowBytes,
		addedRows: map[string]int64{}, deletedRows: map[string]int64{},
	}
	logTotalCapacity.correction = logTotalCapacityDelta{
		addedRows: map[string]int64{}, deletedRows: map[string]int64{}, avgRowBytes: map[string]float64{},
	}
	for table, value := range rowBytes {
		logTotalCapacity.correction.avgRowBytes[table] = value
	}
	logTotalCapacity.Unlock()
	return measurement, nil
}

// appendOnlyLogStorageTables are counted in the displayed total but never
// shrink during a sweep. They are excluded from the reclaimable ceiling
// decision so the sweeper can never keep deleting logs to compensate for bytes
// that cannot be freed.
var appendOnlyLogStorageTables = map[string]bool{
	"usage_event_archive_hours":       true,
	"usage_legacy_acknowledgements":   true,
	"log_request_content_protections": true,
}

// countedLogStorageTables lists the tables GetLogStorageTables shows. The
// sweeper must never delete from audit_logs, quota_data,
// usage_event_archive_hours or usage_legacy_acknowledgements even though the
// last two are counted.
func countedLogStorageTables() []string {
	return []string{
		"logs",
		"log_request_details",
		"log_request_manifests",
		"log_request_chunk_refs",
		"log_request_blobs",
		"log_request_content_protections",
		"usage_events",
		"usage_event_archive_hours",
		"usage_legacy_acknowledgements",
	}
}

// measureLogTotalCapacityEstimate estimates every counted table from statistics
// plus a bounded primary-key sample. Any table that cannot be estimated marks
// the whole measurement unmeasured so nothing is deleted. A table whose row
// count cannot be established without a whole-table scan is unmeasured too:
// a missing estimate must never be mistaken for an empty table.
func measureLogTotalCapacityEstimate(ctx context.Context) (LogTotalCapacityMeasurement, error) {
	measurement := LogTotalCapacityMeasurement{
		Tables: map[string]int64{}, avgRowBytes: map[string]float64{},
		tableRows: map[string]int64{}, tableRowBytes: map[string]float64{},
	}
	for _, name := range countedLogStorageTables() {
		bytes, rows, avg, ok, err := estimateLogTableLiveBytes(ctx, name)
		if err != nil {
			return LogTotalCapacityMeasurement{Tables: measurement.Tables}, err
		}
		if !ok {
			measurement.Measured = false
			return measurement, nil
		}
		measurement.Tables[name] = bytes
		measurement.Bytes += bytes
		if !appendOnlyLogStorageTables[name] {
			measurement.ReclaimableBytes += bytes
		}
		measurement.tableRows[name] = rows
		if rows > 0 {
			measurement.avgRowBytes[name] = avg
			measurement.tableRowBytes[name] = avg
		}
	}
	measurement.Measured = true
	return measurement, nil
}

// estimateLogTableLiveBytes returns (estimatedBytes, estimatedRows,
// avgRowBytes, measured, error) for one table. Rows come from database
// statistics when present (reltuples / TABLE_ROWS) or from a primary-key
// range count; average row width comes from sampling at most 1000 rows by
// primary key, never a full-table SUM over all columns.
func estimateLogTableLiveBytes(ctx context.Context, table string) (int64, int64, float64, bool, error) {
	db, using := logStorageTableStore(table)
	if db == nil {
		return 0, 0, 0, false, nil
	}
	if table != "logs" && !db.Migrator().HasTable(table) {
		return 0, 0, 0, true, nil
	}
	db = db.WithContext(ctx)
	var (
		rows int64
		ok   bool
		err  error
	)
	switch {
	case using(common.DatabaseTypeSQLite):
		rows, ok, err = sqliteTableRowEstimate(ctx, db, table)
	case using(common.DatabaseTypeMySQL):
		rows, ok, err = mysqlTableRowEstimate(ctx, db, table)
	case using(common.DatabaseTypePostgreSQL):
		rows, ok, err = postgresTableRowEstimate(ctx, db, table)
	case using(common.DatabaseTypeClickHouse):
		rows, ok, err = clickhouseTableRowEstimate(ctx, db, table)
	default:
		ok = false
	}
	if err != nil || !ok {
		return 0, 0, 0, false, err
	}
	if rows <= 0 {
		return 0, 0, 0, true, nil
	}
	avg, sampled, err := sampleLogTableAverageRowBytes(ctx, db, table)
	if err != nil || sampled == 0 {
		return 0, 0, 0, false, err
	}
	return int64(float64(rows) * avg), rows, avg, true, nil
}

// sqliteTableRowEstimate counts rows without an unconditional COUNT(*) scan.
// SQLite has no table statistics, so the count is obtained by probing the
// primary key in bounded pages: each page asks for at most
// logTotalCapacityCountPageRows ids. If the table is larger than
// logTotalCapacityCountMaxPages pages the count is reported as unknown
// (ok=false) rather than scanned.
func sqliteTableRowEstimate(ctx context.Context, db *gorm.DB, table string) (int64, bool, error) {
	quoted := logSQLQuote(db, table)
	primary := primaryKeyColumn(db, table)
	if primary == "" {
		return 0, false, nil
	}
	quotedPrimary := logSQLQuote(db, primary)
	var total, lastID int64
	for page := 0; page < logTotalCapacityCountMaxPages; page++ {
		var count int64
		query := "SELECT COUNT(*) AS rows FROM (SELECT " + quotedPrimary + " FROM " + quoted
		if page > 0 {
			query += " WHERE " + quotedPrimary + " > ?"
		}
		query += " ORDER BY " + quotedPrimary + " LIMIT " + itoa(logTotalCapacityCountPageRows) + ") AS bounded"
		var err error
		if page > 0 {
			err = db.WithContext(ctx).Raw(query, lastID).Scan(&count).Error
		} else {
			err = db.WithContext(ctx).Raw(query).Scan(&count).Error
		}
		if err != nil {
			return 0, false, nil
		}
		total += count
		if count < logTotalCapacityCountPageRows {
			return total, true, nil
		}
		var next int64
		nextQuery := "SELECT COALESCE(MAX(" + quotedPrimary + "), 0) AS next FROM (SELECT " + quotedPrimary + " FROM " + quoted
		if page > 0 {
			nextQuery += " WHERE " + quotedPrimary + " > ?"
		}
		nextQuery += " ORDER BY " + quotedPrimary + " LIMIT " + itoa(logTotalCapacityCountPageRows) + ") AS bounded"
		if page > 0 {
			err = db.WithContext(ctx).Raw(nextQuery, lastID).Scan(&next).Error
		} else {
			err = db.WithContext(ctx).Raw(nextQuery).Scan(&next).Error
		}
		if err != nil || next <= lastID {
			return 0, false, nil
		}
		lastID = next
	}
	return 0, false, nil
}

func mysqlTableRowEstimate(ctx context.Context, db *gorm.DB, table string) (int64, bool, error) {
	var row struct {
		TableRows sql.NullInt64
	}
	if err := db.WithContext(ctx).Raw("SELECT TABLE_ROWS AS table_rows FROM information_schema.tables WHERE table_schema = DATABASE() AND table_name = ?", table).Scan(&row).Error; err != nil {
		return 0, false, nil
	}
	if row.TableRows.Valid && row.TableRows.Int64 > 0 {
		return row.TableRows.Int64, true, nil
	}
	// InnoDB statistics can be zero right after table creation or stale after a
	// bulk load. A zero statistic is not proof the table is empty, and a
	// COUNT(*) fallback would scan the whole table; report unknown instead so
	// the measurement refuses to delete on a possibly non-empty table.
	var exists int64
	if err := db.WithContext(ctx).Raw("SELECT COUNT(*) AS rows FROM (SELECT 1 FROM " + logSQLQuote(db, table) + " LIMIT 1) AS probe").Scan(&exists).Error; err != nil {
		return 0, false, nil
	}
	if exists == 0 {
		return 0, true, nil
	}
	return 0, false, nil
}

func postgresTableRowEstimate(ctx context.Context, db *gorm.DB, table string) (int64, bool, error) {
	var row struct {
		RelTuples sql.NullFloat64
	}
	if err := db.WithContext(ctx).Raw("SELECT reltuples AS rel_tuples FROM pg_class WHERE oid = to_regclass(?)", table).Scan(&row).Error; err != nil {
		return 0, false, nil
	}
	if row.RelTuples.Valid && row.RelTuples.Float64 > 0 {
		return int64(row.RelTuples.Float64), true, nil
	}
	// reltuples is -1, 0, or NaN for a freshly created or never analyzed
	// table. Only a bounded existence probe is allowed here; a zero/unknown
	// statistic must never be reported as an empty table.
	var exists int64
	if err := db.WithContext(ctx).Raw("SELECT COUNT(*) AS rows FROM (SELECT 1 FROM " + logSQLQuote(db, table) + " LIMIT 1) AS probe").Scan(&exists).Error; err != nil {
		return 0, false, nil
	}
	if exists == 0 {
		return 0, true, nil
	}
	return 0, false, nil
}

func clickhouseTableRowEstimate(ctx context.Context, db *gorm.DB, table string) (int64, bool, error) {
	var row struct {
		Rows sql.NullInt64
	}
	if err := db.WithContext(ctx).Raw("SELECT COALESCE(sum(rows), 0) AS rows FROM system.parts WHERE database = currentDatabase() AND table = ? AND active", table).Scan(&row).Error; err != nil {
		return 0, false, nil
	}
	if row.Rows.Valid {
		return row.Rows.Int64, true, nil
	}
	return 0, false, nil
}

// sampleLogTableAverageRowBytes samples at most 1000 rows ordered by primary
// key and averages their stored width. The query always carries LIMIT so it
// can never become an unconditional full-table aggregate.
func sampleLogTableAverageRowBytes(ctx context.Context, db *gorm.DB, table string) (float64, int64, error) {
	columns, err := liveLogTableColumns(ctx, db, table)
	if err != nil || len(columns) == 0 {
		return 0, 0, err
	}
	parts := make([]string, 0, len(columns))
	for _, column := range columns {
		parts = append(parts, logColumnWidthExpression(db, column))
	}
	expr := joinNonEmpty(parts, " + ")
	if expr == "" {
		return 0, 0, nil
	}
	order := "ORDER BY "
	if primary := primaryKeyColumn(db, table); primary != "" {
		order += logSQLQuote(db, primary)
	} else {
		order += "1"
	}
	query := "SELECT " + expr + " AS width FROM " + logSQLQuote(db, table) + " " + order + " LIMIT " + itoa(logTotalCapacitySampleRows)
	rows, err := db.WithContext(ctx).Raw(query).Rows()
	if err != nil {
		return 0, 0, err
	}
	defer rows.Close()
	var (
		total   int64
		sampled int64
	)
	for rows.Next() {
		var width sql.NullInt64
		if err := rows.Scan(&width); err != nil {
			return 0, 0, err
		}
		if width.Valid && width.Int64 > 0 {
			total += width.Int64
		}
		sampled++
	}
	if err := rows.Err(); err != nil {
		return 0, 0, err
	}
	if sampled == 0 {
		return 0, 0, nil
	}
	return float64(total) / float64(sampled), sampled, nil
}

func primaryKeyColumn(db *gorm.DB, table string) string {
	switch db.Dialector.Name() {
	case "sqlite":
		rows, err := db.Raw("PRAGMA table_info(" + logSQLQuote(db, table) + ")").Rows()
		if err != nil {
			return ""
		}
		defer rows.Close()
		for rows.Next() {
			var cid, notnull, pk int
			var name, dataType string
			var defaultValue any
			if rows.Scan(&cid, &name, &dataType, &notnull, &defaultValue, &pk) == nil && pk == 1 {
				return name
			}
		}
		return ""
	case "mysql":
		var column string
		_ = db.Raw("SELECT COLUMN_NAME AS column_name FROM information_schema.key_column_usage WHERE table_schema = DATABASE() AND table_name = ? AND constraint_name = 'PRIMARY' ORDER BY ORDINAL_POSITION LIMIT 1", table).Scan(&column).Error
		return column
	case "postgres":
		var column string
		_ = db.Raw("SELECT a.attname AS column_name FROM pg_index i JOIN pg_attribute a ON a.attrelid = i.indrelid AND a.attnum = i.indkey[0] WHERE i.indrelid = to_regclass(?) AND i.indisprimary", table).Scan(&column).Error
		return column
	default:
		return ""
	}
}

func logSQLQuote(db *gorm.DB, identifier string) string {
	if db.Dialector.Name() == "postgres" {
		return `"` + identifier + `"`
	}
	return "`" + identifier + "`"
}

func itoa(value int) string {
	if value == 0 {
		return "0"
	}
	negative := value < 0
	if negative {
		value = -value
	}
	var digits [20]byte
	index := len(digits)
	for value > 0 {
		index--
		digits[index] = byte('0' + value%10)
		value /= 10
	}
	if negative {
		index--
		digits[index] = '-'
	}
	return string(digits[index:])
}

type logLiveColumn struct {
	Name     string
	DataType string
}

func joinNonEmpty(parts []string, separator string) string {
	out := ""
	for _, part := range parts {
		if part == "" {
			continue
		}
		if out != "" {
			out += separator
		}
		out += part
	}
	return out
}

func liveLogTableColumns(ctx context.Context, db *gorm.DB, table string) ([]logLiveColumn, error) {
	db = db.WithContext(ctx)
	switch db.Dialector.Name() {
	case "sqlite":
		rows, err := db.Raw("PRAGMA table_info(" + logSQLQuote(db, table) + ")").Rows()
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		var columns []logLiveColumn
		for rows.Next() {
			var cid, notnull, pk int
			var name, dataType string
			var defaultValue any
			if err := rows.Scan(&cid, &name, &dataType, &notnull, &defaultValue, &pk); err != nil {
				return nil, err
			}
			columns = append(columns, logLiveColumn{Name: name, DataType: dataType})
		}
		return columns, rows.Err()
	case "mysql":
		var rows []struct {
			ColumnName string
			DataType   string
		}
		err := db.Raw("SELECT COLUMN_NAME AS column_name, DATA_TYPE AS data_type FROM information_schema.columns WHERE table_schema = DATABASE() AND table_name = ? ORDER BY ORDINAL_POSITION", table).Scan(&rows).Error
		if err != nil {
			return nil, err
		}
		columns := make([]logLiveColumn, 0, len(rows))
		for _, row := range rows {
			columns = append(columns, logLiveColumn{Name: row.ColumnName, DataType: row.DataType})
		}
		return columns, nil
	case "postgres":
		var rows []struct {
			ColumnName string
			DataType   string
		}
		err := db.Raw("SELECT column_name AS column_name, data_type AS data_type FROM information_schema.columns WHERE table_schema = current_schema() AND table_name = ? ORDER BY ordinal_position", table).Scan(&rows).Error
		if err != nil {
			return nil, err
		}
		columns := make([]logLiveColumn, 0, len(rows))
		for _, row := range rows {
			columns = append(columns, logLiveColumn{Name: row.ColumnName, DataType: row.DataType})
		}
		return columns, nil
	default:
		return nil, nil
	}
}

func logColumnWidthExpression(db *gorm.DB, column logLiveColumn) string {
	quoted := logSQLQuote(db, column.Name)
	switch db.Dialector.Name() {
	case "sqlite":
		return "COALESCE(LENGTH(CAST(" + quoted + " AS BLOB)), 0)"
	case "mysql":
		return "COALESCE(OCTET_LENGTH(" + quoted + "), 0)"
	case "postgres":
		return "COALESCE(OCTET_LENGTH(" + quoted + "::text), 0)"
	default:
		return "0"
	}
}

// MaintainLogTotalCapacity runs one bounded sweep against the configured
// ceiling. It only runs on the master node, takes at most limit batches (0
// means the default bound), yields between batches, and stops once live
// estimate is at or below 90% of the limit. The ceiling is re-read at each
// batch boundary so a raised or disabled limit stops immediately.
func MaintainLogTotalCapacity(ctx context.Context, now int64, limit int) error {
	if !common.IsMasterNode {
		return nil
	}
	if DB == nil || LOG_DB == nil {
		return errRequestContentNoStore
	}
	if limit <= 0 {
		limit = logTotalCapacityBatch
	}
	if limit > logTotalCapacityBatch {
		limit = logTotalCapacityBatch
	}
	if now <= 0 {
		now = common.GetTimestamp()
	}
	logTotalCapacity.Lock()
	logTotalCapacity.status.LastSweepAt = now
	logTotalCapacity.status.Reason = ""
	logTotalCapacity.status.BlockedRows = 0
	logTotalCapacity.status.DeletedLogs = 0
	logTotalCapacity.status.DeletedEvents = 0
	logTotalCapacity.status.DeletedContents = 0
	logTotalCapacity.status.UnmeasuredTable = ""
	logTotalCapacity.Unlock()

	ceiling := operation_setting.LogTotalCapacityBytes()
	if ceiling <= 0 {
		setLogTotalCapacityReason(now, LogTotalCapacityReasonUnlimited, 0, 0, 0, 0)
		return nil
	}
	if err := ctx.Err(); err != nil {
		setLogTotalCapacityReason(now, LogTotalCapacityReasonContextDone, 0, 0, 0, 0)
		return err
	}

	sweepDeadline := time.Now().Add(logTotalCapacitySweepTimeBudget)
	// Honour the measurement cache: live row deltas keep the estimate fresh
	// between samples, so the whole sweep never re-measures the tables every
	// minute. A stale cache (older than logTotalCapacityCacheTTL) refreshes here.
	measurement, err := measureLogStorageBytesCached(ctx, false)
	if err != nil {
		recordLogTotalCapacityMeasurement(now, measurement, false)
		recordLogTotalCapacityDiskBytes(ctx)
		setLogTotalCapacityReason(now, LogTotalCapacityReasonMeasurementFailed, 0, 0, 0, 0)
		return err
	}
	recordLogTotalCapacityMeasurement(now, measurement, measurement.Measured)
	recordLogTotalCapacityDiskBytes(ctx)
	if !measurement.Measured {
		setLogTotalCapacityReason(now, LogTotalCapacityReasonUnmeasurable, 0, 0, 0, 0)
		return nil
	}
	if measurement.ReclaimableBytes <= ceiling*logTotalCapacityTargetPercent/100 {
		setLogTotalCapacityReason(now, LogTotalCapacityReasonBelowLimit, 0, 0, 0, 0)
		return nil
	}

	var (
		deletedLogs     int64
		deletedEvents   int64
		deletedContents int64
		blockedRows     int64
		errs            []error
	)
	timedOut := false
	for {
		if ctx.Err() != nil || time.Now().After(sweepDeadline) {
			timedOut = true
			break
		}
		ceiling = operation_setting.LogTotalCapacityBytes()
		if ceiling <= 0 {
			break
		}
		remaining := int64(limit) - deletedLogs - deletedEvents - deletedContents
		if remaining <= 0 {
			break
		}
		measurement, err = measureLogStorageBytesCached(ctx, false)
		if err != nil {
			errs = append(errs, err)
			break
		}
		recordLogTotalCapacityMeasurement(now, measurement, measurement.Measured)
		if !measurement.Measured || measurement.ReclaimableBytes <= ceiling*logTotalCapacityTargetPercent/100 {
			break
		}
		// 1) Original request content first: the oldest unlinked payloads are
		// reclaimed through the existing fenced path (active tasks and live
		// writers stay pinned).
		reclaimed, err := reclaimOldestLogRequestContentForTotalCapacity(ctx, now, int(min(remaining, logTotalCapacityRequestContent)))
		if err != nil {
			errs = append(errs, err)
		}
		deletedContents += reclaimed
		if reclaimed > 0 {
			notifyLogTotalCapacityTableWrite(logTotalCapacityTableContentDetail, 0, reclaimed)
			continue
		}
		// 2) Usage logs and usage_events detail move together on one time
		// boundary: archive the oldest complete hour into the hourly totals
		// before removing any raw detail row, then delete proven usage logs
		// in the same pass so both sides advance on one boundary.
		events, err := archiveOldestUsageEventsForTotalCapacity(ctx, now)
		if err != nil {
			errs = append(errs, err)
		}
		deletedEvents += events
		if events > 0 {
			notifyLogTotalCapacityTableWrite(logTotalCapacityTableUsageEvents, 0, events)
		}
		logs, blockedLogs, err := deleteOldLogsForTotalCapacity(ctx, now, int(remaining))
		if err != nil {
			errs = append(errs, err)
		}
		deletedLogs += logs
		blockedRows += blockedLogs
		// Yield between batches so relay forwarding is not starved.
		select {
		case <-ctx.Done():
		case <-timeAfterYield():
		}
		if events > 0 && logs == 0 {
			// The archive moved the boundary; keep looping so the next pass
			// deletes the logs the new boundary now proves.
			continue
		}
		if logs == 0 {
			// Nothing was deleted this pass (blocked rows only or lineage not
			// installed): stop instead of spinning on the same rows.
			break
		}
		if int64(limit)-deletedLogs-deletedEvents-deletedContents <= 0 {
			break
		}
	}

	final, err := measureLogStorageBytesCached(ctx, false)
	if err != nil {
		setLogTotalCapacityReason(now, LogTotalCapacityReasonMeasurementFailed, blockedRows, deletedLogs, deletedEvents, deletedContents)
		return errors.Join(append(errs, err)...)
	}
	recordLogTotalCapacityMeasurement(now, final, final.Measured)
	ceiling = operation_setting.LogTotalCapacityBytes()
	reason := LogTotalCapacityReasonSwept
	switch {
	case deletedLogs+deletedEvents+deletedContents > 0:
		// A sweep that reclaimed rows reports swept, regardless of whether the
		// estimate is now below target or some rows remain blocked.
		if !final.Measured {
			reason = LogTotalCapacityReasonUnmeasurable
		} else if ceiling <= 0 {
			reason = LogTotalCapacityReasonUnlimited
		} else if timedOut {
			reason = LogTotalCapacityReasonContextDone
		} else {
			reason = LogTotalCapacityReasonSwept
		}
	case !final.Measured:
		reason = LogTotalCapacityReasonUnmeasurable
	case ceiling <= 0:
		reason = LogTotalCapacityReasonUnlimited
	case final.ReclaimableBytes <= ceiling*logTotalCapacityTargetPercent/100:
		if blockedRows > 0 {
			reason = LogTotalCapacityReasonBlocked
		} else {
			reason = LogTotalCapacityReasonBelowLimit
		}
	case blockedRows > 0:
		reason = LogTotalCapacityReasonBlocked
	case timedOut:
		reason = LogTotalCapacityReasonContextDone
	default:
		reason = LogTotalCapacityReasonBatchLimit
	}
	setLogTotalCapacityReason(now, reason, blockedRows, deletedLogs, deletedEvents, deletedContents)
	return errors.Join(errs...)
}

// recordLogTotalCapacityDiskBytes records the database-allocated size shown
// next to the estimate. It never drives a delete decision.
func recordLogTotalCapacityDiskBytes(ctx context.Context) {
	var total int64
	seen := false
	for _, table := range GetLogStorageTables(ctx) {
		if table.Bytes != nil && *table.Bytes > 0 {
			total += *table.Bytes
			seen = true
		}
	}
	if !seen && LOG_DB != nil && common.UsingLogDatabase(common.DatabaseTypeSQLite) {
		// SQLite reports the whole database file through page_count*
		// page_size instead of per-table allocation.
		var pageCount, pageSize int64
		if LOG_DB.WithContext(ctx).Raw("PRAGMA page_count").Scan(&pageCount).Error == nil &&
			LOG_DB.WithContext(ctx).Raw("PRAGMA page_size").Scan(&pageSize).Error == nil && pageCount > 0 && pageSize > 0 {
			total = pageCount * pageSize
			seen = true
		}
	}
	logTotalCapacity.Lock()
	if seen {
		value := total
		logTotalCapacity.status.DiskBytes = &value
	} else {
		logTotalCapacity.status.DiskBytes = nil
	}
	logTotalCapacity.Unlock()
}

// timeAfterYield yields briefly between batches so a long sweep never starves
// relay forwarding. It is a package variable so tests can make it instant.
var logTotalCapacityYield = 50 * time.Millisecond

func timeAfterYield() <-chan time.Time {
	return time.After(logTotalCapacityYield)
}

func recordLogTotalCapacityMeasurement(now int64, measurement LogTotalCapacityMeasurement, measured bool) {
	logTotalCapacity.Lock()
	defer logTotalCapacity.Unlock()
	if !measured {
		logTotalCapacity.status.UsedBytes = nil
		logTotalCapacity.status.MeasuredAt = 0
		logTotalCapacity.status.UnmeasuredTable = firstUnmeasuredLogTable(measurement)
		return
	}
	value := measurement.Bytes
	logTotalCapacity.status.UsedBytes = &value
	logTotalCapacity.status.MeasuredAt = now
	logTotalCapacity.status.UnmeasuredTable = ""
}

func firstUnmeasuredLogTable(measurement LogTotalCapacityMeasurement) string {
	for _, table := range countedLogStorageTables() {
		if _, ok := measurement.Tables[table]; !ok {
			return table
		}
	}
	return ""
}

func setLogTotalCapacityReason(now int64, reason string, blocked, logs, events, contents int64) {
	logTotalCapacity.Lock()
	defer logTotalCapacity.Unlock()
	logTotalCapacity.status.LastSweepAt = now
	logTotalCapacity.status.Reason = reason
	logTotalCapacity.status.BlockedRows += blocked
	logTotalCapacity.status.DeletedLogs += logs
	logTotalCapacity.status.DeletedEvents += events
	logTotalCapacity.status.DeletedContents += contents
}

// reclaimOldestLogRequestContentForTotalCapacity reclaims up to limit ready
// request-content protections, oldest first. It reuses the existing fenced
// reclaim path so an active task or live writer keeps its payload pinned.
func reclaimOldestLogRequestContentForTotalCapacity(ctx context.Context, now int64, limit int) (int64, error) {
	if limit <= 0 {
		limit = logTotalCapacityRequestContent
	}
	if !requestContentStore(DB, ctx).Migrator().HasTable(&LogRequestContentProtection{}) {
		return 0, nil
	}
	candidates, err := oldestLogRequestCapacityCandidates(ctx, now, limit)
	if err != nil {
		return 0, err
	}
	var reclaimed int64
	var errs []error
	for i := range candidates {
		if ctx.Err() != nil {
			errs = append(errs, ctx.Err())
			break
		}
		// The candidate list may skip concurrent deletions; reclaimRequestContent
		// is a no-op when the row vanished or the fence changed.
		before, _ := logRequestContentCountReady(ctx)
		if err := reclaimRequestContent(ctx, &candidates[i], false, now+1); err != nil {
			errs = append(errs, err)
			continue
		}
		after, _ := logRequestContentCountReady(ctx)
		if after < before {
			reclaimed += before - after
		}
	}
	return reclaimed, errors.Join(errs...)
}

func logRequestContentCountReady(ctx context.Context) (int64, error) {
	db := requestContentStore(DB, ctx)
	var count int64
	err := db.Model(&LogRequestContentProtection{}).Where("phase = ?", requestContentPhaseReady).Count(&count).Error
	return count, err
}

// archiveOldestUsageEventsForTotalCapacity folds the oldest complete usage hour
// into the archive before any usage_events raw detail is deleted (the archive
// transaction removes the detail rows of the archived hours itself). Log rows
// are removed afterwards by the shared proof predicate, which treats the
// durable raw boundary as archived-hour proof. Returns the number of archived
// rows; zero when there is no complete hour left to fold.
func archiveOldestUsageEventsForTotalCapacity(ctx context.Context, now int64) (int64, error) {
	if LOG_DB == nil {
		return 0, nil
	}
	target, err := nextUsageArchiveTarget(ctx, now)
	if err != nil {
		return 0, err
	}
	if target <= 0 {
		return 0, nil
	}
	archived, _, err := ArchiveUsageEventRetentionBatch(ctx, target, logTotalCapacityEventBatch)
	if err != nil {
		return 0, err
	}
	return archived, nil
}

// nextUsageArchiveTarget returns the end of the oldest complete hour after the
// durable raw boundary so the total-capacity sweep can roll old usage detail
// into the hourly archive regardless of the retention window. Zero means there
// is no complete hour to archive.
func nextUsageArchiveTarget(ctx context.Context, now int64) (int64, error) {
	if now <= 0 {
		return 0, nil
	}
	completeHour := now - now%3600
	if completeHour <= 3600 {
		return 0, nil
	}
	boundary, err := GetUsageArchiveRawBoundary(ctx)
	if err != nil {
		return 0, err
	}
	target := completeHour
	if boundary > 0 {
		if boundary+3600 < target {
			target = boundary + 3600
		}
	} else {
		// Nothing archived yet: fold the earliest complete hour that still
		// holds rows, one hour at a time.
		db := LOG_DB.WithContext(ctx)
		if !db.Migrator().HasTable(&UsageEventArchiveHour{}) {
			return 0, nil
		}
		var oldest struct{ Value int64 }
		if err := db.Model(&UsageEvent{}).
			Select("COALESCE(MIN(occurred_at), 0) AS value").
			Where("occurred_at < ?", completeHour).
			Scan(&oldest).Error; err != nil {
			return 0, err
		}
		if oldest.Value <= 0 {
			return 0, nil
		}
		start := oldest.Value - oldest.Value%3600
		target = min(completeHour, start+3600)
	}
	if target <= 0 {
		return 0, nil
	}
	return target, nil
}

func deleteOldLogsForTotalCapacity(ctx context.Context, _ int64, limit int) (int64, int64, error) {
	boundary, err := GetUsageArchiveRawBoundary(ctx)
	if err != nil {
		return 0, 0, err
	}
	lineage, err := UsageReadLineageInstalled(ctx)
	if err != nil {
		return 0, 0, err
	}
	if limit <= 0 || limit > logTotalCapacityBatch {
		limit = logTotalCapacityBatch
	}
	if !lineage {
		// Without the attested lineage only non-billing rows may be removed; the
		// rest are counted as blocked rather than deleted.
		return deleteLogsBatchForCapacityWithLineage(ctx, 0, limit, false)
	}
	return deleteLogsBatchForCapacityWithLineage(ctx, boundary, limit, lineage)
}

// logTotalCapacityReachedTarget reports whether the cached live estimate (the
// last measurement plus row deltas) has reached the 90% target of the current
// ceiling. Deletion stops mid-batch once it has.
func logTotalCapacityReachedTarget() bool {
	ceiling := operation_setting.LogTotalCapacityBytes()
	if ceiling <= 0 {
		return true
	}
	logTotalCapacity.Lock()
	if logTotalCapacity.cache == nil {
		logTotalCapacity.Unlock()
		return false
	}
	estimate := cachedReclaimableEstimateUnlocked()
	logTotalCapacity.Unlock()
	return estimate <= ceiling*logTotalCapacityTargetPercent/100
}

// deleteLogsBatchForCapacityWithLineage removes non-billing rows regardless of
// lineage and billing rows only when lineage is installed and the shared proof
// admits them (verified detail row, or durable archive coverage of the hour).
// When a whole pass removes nothing because the oldest rows are unprovable, the
// cursor stays at the last walked row so the next sweep continues behind the
// blocked prefix instead of rescanning it. The cursor is bound to the archive
// boundary it was taken under: once the boundary advances, earlier rows may
// have become provable and the scan restarts from the oldest row.
func deleteLogsBatchForCapacityWithLineage(ctx context.Context, boundary int64, limit int, lineage bool) (int64, int64, error) {
	if limit <= 0 {
		limit = logTotalCapacityBatch
	}
	db := LOG_DB.WithContext(ctx)
	var deleted, blocked int64
	logTotalCapacity.Lock()
	if logTotalCapacity.cursorBoundary != boundary {
		logTotalCapacity.cursorCreatAt, logTotalCapacity.cursorID = 0, 0
	}
	startCreatedAt, startID := logTotalCapacity.cursorCreatAt, logTotalCapacity.cursorID
	logTotalCapacity.Unlock()
	lastCreatedAt, lastID := startCreatedAt, startID
	for page := 0; page < logTotalCapacityDeletePages; page++ {
		if ctx.Err() != nil {
			return deleted, blocked, ctx.Err()
		}
		if logTotalCapacityReachedTarget() {
			break
		}
		query := db.Model(&Log{}).Order("created_at, id")
		if lastCreatedAt > 0 || lastID > 0 {
			query = query.Where("created_at > ? OR (created_at = ? AND id > ?)", lastCreatedAt, lastCreatedAt, lastID)
		}
		var rows []Log
		if err := query.Limit(limit * 2).Find(&rows).Error; err != nil {
			return deleted, blocked, err
		}
		if len(rows) == 0 {
			break
		}
		for i := range rows {
			if ctx.Err() != nil {
				return deleted, blocked, ctx.Err()
			}
			if logTotalCapacityReachedTarget() {
				break
			}
			lastCreatedAt, lastID = rows[i].CreatedAt, rows[i].Id
			if !logRowDeletableForCapacityWithLineage(ctx, &rows[i], boundary, lineage) {
				blocked++
				continue
			}
			result := db.Where("id = ?", rows[i].Id).Delete(&Log{})
			if result.Error != nil {
				return deleted, blocked, result.Error
			}
			if result.RowsAffected > 0 {
				deleted += result.RowsAffected
				notifyLogTotalCapacityTableWrite(logTotalCapacityTableLogs, 0, result.RowsAffected)
			}
			if deleted >= int64(limit) {
				logTotalCapacitySetCursor(lastCreatedAt, lastID, boundary)
				return deleted, blocked, nil
			}
		}
		if len(rows) < limit*2 {
			break
		}
	}
	if deleted == 0 && blocked > 0 && lastCreatedAt > 0 {
		// Everything walked was unprovable: keep the cursor so the next sweep
		// resumes behind the blocked prefix.
		logTotalCapacitySetCursor(lastCreatedAt, lastID, boundary)
	} else {
		logTotalCapacitySetCursor(0, 0, boundary)
	}
	return deleted, blocked, nil
}

func logTotalCapacitySetCursor(createdAt int64, id int, boundary int64) {
	logTotalCapacity.Lock()
	logTotalCapacity.cursorCreatAt, logTotalCapacity.cursorID = createdAt, id
	logTotalCapacity.cursorBoundary = boundary
	logTotalCapacity.Unlock()
}

// logTotalCapacityDeletePages bounds how many pages of skipped rows one batch
// walks forward so a pile of blocked oldest rows never stalls or scans a whole
// table. Each page holds up to twice the delete budget.
const logTotalCapacityDeletePages = 5

func logRowDeletableForCapacityWithLineage(ctx context.Context, log *Log, boundary int64, lineage bool) bool {
	return LogRowDeletableForCapacityProof(ctx, log, boundary, lineage, DB)
}
