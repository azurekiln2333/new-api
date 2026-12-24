package model

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"gorm.io/gorm"
)

// LogTotalCapacityMeasurement estimates the live bytes held by the log-storage
// tables the admin storage view lists. Row counts come from database statistics
// or bounded key probes and the row width from a bounded sample, so measuring
// never scans a whole table. Measured is false when any table has no estimate;
// callers then leave every row alone.
type LogTotalCapacityMeasurement struct {
	Bytes    int64
	Measured bool
	Tables   map[string]int64
	// ProtectedBytes is the part of Bytes no sweep may free: hourly totals,
	// legacy acknowledgements, content protections and recent usage detail.
	ProtectedBytes  int64
	UnmeasuredTable string
	rows            map[string]int64
	rowBytes        map[string]float64
}

// LogTotalCapacityStatus is the admin-facing result of the last capacity
// sweep. Reason is a fixed code the console turns into a specific sentence.
// UsedBytes estimates live rows; DiskBytes is the space the database has
// allocated, which does not shrink after deletes. A failed measurement keeps
// the last successful UsedBytes and MeasuredAt and fills the failure fields.
type LogTotalCapacityStatus struct {
	UsedBytes           *int64 `json:"used_bytes"`
	DiskBytes           *int64 `json:"disk_bytes"`
	LimitBytes          int64  `json:"limit_bytes"`
	ProtectedBytes      int64  `json:"protected_bytes"`
	MeasuredAt          int64  `json:"measured_at"`
	MeasurementFailedAt int64  `json:"measurement_failed_at"`
	UnmeasuredTable     string `json:"unmeasured_table,omitempty"`
	LastSweepAt         int64  `json:"last_sweep_at"`
	Reason              string `json:"reason"`
	BlockedRows         int64  `json:"blocked_rows"`
	DeletedLogs         int64  `json:"deleted_logs"`
	DeletedEvents       int64  `json:"deleted_events"`
	DeletedContents     int64  `json:"deleted_contents"`
	Engine              string `json:"engine"`
	TargetPercent       int    `json:"target_percent"`
}

const (
	LogTotalCapacityReasonNotRun            = "not_run"
	LogTotalCapacityReasonUnlimited         = "unlimited"
	LogTotalCapacityReasonBelowLimit        = "below_limit"
	LogTotalCapacityReasonSwept             = "swept"
	LogTotalCapacityReasonUnmeasurable      = "unmeasurable"
	LogTotalCapacityReasonBlocked           = "blocked"
	LogTotalCapacityReasonProtected         = "protected_over_limit"
	LogTotalCapacityReasonMeasurementFailed = "measurement_failed"
	LogTotalCapacityReasonBatchLimit        = "batch_limit"
	LogTotalCapacityReasonContextDone       = "context_done"
)

const (
	// A sweep starts above the limit and stops at this share of it.
	logTotalCapacityTargetPercent = 90
	// logTotalCapacityMeasureTimeout bounds one whole measurement.
	logTotalCapacityMeasureTimeout = 5 * time.Second
	logTotalCapacityCacheTTL       = 10 * time.Minute
	// Half of the width sample is read from each end of the key order.
	logTotalCapacitySampleRows = 1000
	// logTotalCapacityProbeRows caps how many keys one row estimate reads.
	logTotalCapacityProbeRows = 100_000
	logTotalCapacityProbes    = 100

	logTotalCapacityMaxDeletes = 50_000
	logTotalCapacityPageRows   = 100
	logTotalCapacityEventBatch = 1000
	// logTotalCapacityContentBatch bounds one eviction step between two usage
	// measurements of the original request content.
	logTotalCapacityContentBatch = 50
	// logTotalCapacitySweepTimeBudget bounds one whole sweep.
	logTotalCapacitySweepTimeBudget = 2 * time.Minute
	// logTotalCapacityEventFloorDays is the usage detail no capacity limit may
	// archive. A longer configured detail retention raises the floor.
	logTotalCapacityEventFloorDays = 7
	// logTotalCapacityRescanInterval restarts the walk from the oldest log so
	// rows that became provable since they were passed are reconsidered.
	logTotalCapacityRescanInterval = 6 * time.Hour
)

const (
	logTotalCapacityTableLogs        = "logs"
	logTotalCapacityTableUsageEvents = "usage_events"
)

// logTotalCapacityTable describes one counted table. key orders bounded
// probes; integerKey marks an auto-increment key whose range bounds the row
// count. appendOnly tables are counted but never shrink during a sweep.
type logTotalCapacityTable struct {
	name       string
	model      any
	key        string
	integerKey bool
	appendOnly bool
}

// logTotalCapacityTables lists the tables GetLogStorageTables shows. A sweep
// frees request content, usage logs and archived usage detail only.
var logTotalCapacityTables = []logTotalCapacityTable{
	{name: logTotalCapacityTableLogs, model: &Log{}, key: "id", integerKey: true},
	{name: "log_request_details", model: &LogRequestDetail{}, key: "ref"},
	{name: "log_request_manifests", model: &LogRequestManifest{}, key: "ref"},
	{name: "log_request_chunk_refs", model: &LogRequestChunkRef{}, key: "ref"},
	{name: "log_request_blobs", model: &LogRequestBlob{}, key: "hash"},
	{name: "log_request_content_protections", model: &LogRequestContentProtection{}, key: "ref", appendOnly: true},
	{name: logTotalCapacityTableUsageEvents, model: &UsageEvent{}, key: "id", integerKey: true},
	{name: "usage_event_archive_hours", model: &UsageEventArchiveHour{}, key: "id", integerKey: true, appendOnly: true},
	{name: "usage_legacy_acknowledgements", model: &UsageLegacyAcknowledgement{}, key: "event_key", appendOnly: true},
}

type logTotalCapacityCachedMeasurement struct {
	measurement LogTotalCapacityMeasurement
	at          time.Time
}

// logTotalCapacityScan is the position of the log walk. Every row behind the
// cursor was either deleted or is one of the blocked rows.
type logTotalCapacityScan struct {
	cursor    logDeletionCursor
	blocked   int64
	startedAt time.Time
	lineage   bool
}

var logTotalCapacity = struct {
	sync.Mutex
	status LogTotalCapacityStatus
	cache  *logTotalCapacityCachedMeasurement
	// rowDelta and byteDelta correct the cached measurement for rows written
	// and removed since it was taken.
	rowDelta  map[string]int64
	byteDelta int64
	failures  int
	retryAt   time.Time
	failure   string
	sweeping  bool
	scan      logTotalCapacityScan
}{}

// logTotalCapacityMeasurementRunner lets tests inject a slow or failing
// measurement.
var logTotalCapacityMeasurementRunner = measureLogTotalCapacityEstimate

// logTotalCapacityYield pauses between batches so forwarding keeps its share
// of the database.
var logTotalCapacityYield = 50 * time.Millisecond

// logTotalCapacityPressure wakes the sweeper when live writes cross the limit.
// The buffer of one keeps a signal raised while a sweep is running.
var logTotalCapacityPressure = make(chan struct{}, 1)

func LogTotalCapacityPressureNotify() <-chan struct{} {
	return logTotalCapacityPressure
}

func resetLogTotalCapacityState() {
	logTotalCapacity.Lock()
	logTotalCapacity.status = LogTotalCapacityStatus{}
	logTotalCapacity.cache = nil
	logTotalCapacity.rowDelta = nil
	logTotalCapacity.byteDelta = 0
	logTotalCapacity.failures = 0
	logTotalCapacity.retryAt = time.Time{}
	logTotalCapacity.failure = ""
	logTotalCapacity.sweeping = false
	logTotalCapacity.scan = logTotalCapacityScan{}
	logTotalCapacity.Unlock()
	select {
	case <-logTotalCapacityPressure:
	default:
	}
}

// registerLogTotalCapacityWriteCallbacks counts log and usage detail inserts
// between measurements. It runs no SQL. Both stores are registered once, and a
// shared handle is registered only once so an insert never counts twice.
func registerLogTotalCapacityWriteCallbacks() {
	track := func(tx *gorm.DB) {
		if tx.Error != nil || tx.Statement == nil || tx.Statement.Schema == nil || tx.RowsAffected <= 0 {
			return
		}
		switch tx.Statement.Schema.Name {
		case "Log":
			adjustLogTotalCapacityRows(logTotalCapacityTableLogs, tx.RowsAffected)
		case "UsageEvent":
			adjustLogTotalCapacityRows(logTotalCapacityTableUsageEvents, tx.RowsAffected)
		}
	}
	stores := []*gorm.DB{DB}
	if LOG_DB != DB {
		stores = append(stores, LOG_DB)
	}
	for _, store := range stores {
		if store == nil {
			continue
		}
		if err := store.Callback().Create().After("gorm:create").Register("log_total_capacity", track); err != nil {
			common.SysError(common.LogText("failed to track log writes: %s", err.Error()))
		}
	}
}

// adjustLogTotalCapacityRows applies a signed row count to one table and wakes
// the sweeper when inserts push the estimate over the limit.
func adjustLogTotalCapacityRows(table string, rows int64) {
	ceiling := operation_setting.LogTotalCapacityBytes()
	logTotalCapacity.Lock()
	if logTotalCapacity.cache == nil {
		logTotalCapacity.Unlock()
		return
	}
	if logTotalCapacity.rowDelta == nil {
		logTotalCapacity.rowDelta = map[string]int64{}
	}
	logTotalCapacity.rowDelta[table] += rows
	over := rows > 0 && ceiling > 0 && logTotalCapacityEstimateLocked() > ceiling
	logTotalCapacity.Unlock()
	if !over {
		return
	}
	select {
	case logTotalCapacityPressure <- struct{}{}:
	default:
	}
}

// logTotalCapacityEstimateLocked is the cached measurement corrected by the
// rows written and removed since. The caller holds the state lock.
func logTotalCapacityEstimateLocked() int64 {
	if logTotalCapacity.cache == nil {
		return 0
	}
	measured := logTotalCapacity.cache.measurement
	estimate := measured.Bytes + logTotalCapacity.byteDelta
	for table, delta := range logTotalCapacity.rowDelta {
		delta = max(delta, -measured.rows[table])
		estimate += int64(float64(delta) * measured.rowBytes[table])
	}
	return max(estimate, 0)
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
		status.Reason = LogTotalCapacityReasonNotRun
	}
	return status
}

var errLogTotalCapacityMeasurementDeferred = errors.New("log capacity measurement is waiting to retry")

// MeasureLogStorageBytes returns the corrected estimate, taking a new bounded
// measurement when the cached one is older than ten minutes. After a failure
// the next attempt waits 5, 10, then 20 minutes; the last successful numbers
// stay visible meanwhile.
func MeasureLogStorageBytes(ctx context.Context) (LogTotalCapacityMeasurement, error) {
	logTotalCapacity.Lock()
	if cached := logTotalCapacity.cache; cached != nil && time.Since(cached.at) < logTotalCapacityCacheTTL {
		measurement := cached.measurement
		measurement.Bytes = logTotalCapacityEstimateLocked()
		logTotalCapacity.Unlock()
		return measurement, nil
	}
	if time.Now().Before(logTotalCapacity.retryAt) {
		logTotalCapacity.Unlock()
		return LogTotalCapacityMeasurement{}, errLogTotalCapacityMeasurementDeferred
	}
	logTotalCapacity.Unlock()

	measureCtx, cancel := context.WithTimeout(ctx, logTotalCapacityMeasureTimeout)
	defer cancel()
	measurement, err := logTotalCapacityMeasurementRunner(measureCtx)

	logTotalCapacity.Lock()
	defer logTotalCapacity.Unlock()
	if err != nil || !measurement.Measured {
		logTotalCapacity.failure = LogTotalCapacityReasonUnmeasurable
		if err != nil {
			logTotalCapacity.failure = LogTotalCapacityReasonMeasurementFailed
		}
		delay := 5 * time.Minute << min(logTotalCapacity.failures, 2)
		logTotalCapacity.failures++
		logTotalCapacity.retryAt = time.Now().Add(delay)
		logTotalCapacity.status.MeasurementFailedAt = common.GetTimestamp()
		logTotalCapacity.status.UnmeasuredTable = measurement.UnmeasuredTable
		return measurement, err
	}
	logTotalCapacity.cache = &logTotalCapacityCachedMeasurement{measurement: measurement, at: time.Now()}
	logTotalCapacity.rowDelta = nil
	logTotalCapacity.byteDelta = 0
	logTotalCapacity.failures = 0
	logTotalCapacity.retryAt = time.Time{}
	logTotalCapacity.failure = ""
	used := measurement.Bytes
	logTotalCapacity.status.UsedBytes = &used
	logTotalCapacity.status.ProtectedBytes = measurement.ProtectedBytes
	logTotalCapacity.status.MeasuredAt = common.GetTimestamp()
	logTotalCapacity.status.MeasurementFailedAt = 0
	logTotalCapacity.status.UnmeasuredTable = ""
	return measurement, nil
}

func measureLogTotalCapacityEstimate(ctx context.Context) (LogTotalCapacityMeasurement, error) {
	measurement := LogTotalCapacityMeasurement{
		Tables: map[string]int64{}, rows: map[string]int64{}, rowBytes: map[string]float64{},
	}
	for _, table := range logTotalCapacityTables {
		rows, rowBytes, ok, err := estimateLogTable(ctx, table)
		if err != nil || !ok {
			measurement.UnmeasuredTable = table.name
			return measurement, err
		}
		bytes := int64(float64(rows) * rowBytes)
		measurement.Tables[table.name] = bytes
		measurement.rows[table.name] = rows
		measurement.rowBytes[table.name] = rowBytes
		measurement.Bytes += bytes
		if table.appendOnly {
			measurement.ProtectedBytes += bytes
		}
	}
	recent, err := recentUsageEventRows(ctx, common.GetTimestamp())
	if err != nil {
		measurement.UnmeasuredTable = logTotalCapacityTableUsageEvents
		return measurement, err
	}
	recent = min(recent, measurement.rows[logTotalCapacityTableUsageEvents])
	measurement.ProtectedBytes += int64(float64(recent) * measurement.rowBytes[logTotalCapacityTableUsageEvents])
	measurement.Measured = true
	return measurement, nil
}

// estimateLogTable returns the estimated row count and average row width.
// An auto-increment key range is an upper bound, so statistics left high by an
// earlier bulk delete are cut down to it.
func estimateLogTable(ctx context.Context, table logTotalCapacityTable) (rows int64, rowBytes float64, ok bool, err error) {
	store, using := logStorageTableStore(table.name)
	if store == nil || using(common.DatabaseTypeClickHouse) {
		// Application deletion of ClickHouse logs stays closed, see DeleteOldLogBatch.
		return 0, 0, false, nil
	}
	db := store.WithContext(ctx)
	if !db.Migrator().HasTable(table.model) {
		return 0, 0, ctx.Err() == nil, ctx.Err()
	}
	rowBytes, sampled, err := sampleLogTableRowBytes(db, table)
	if err != nil || sampled == 0 {
		return 0, 0, err == nil, err
	}

	key, integerKey := table.key, table.integerKey
	switch {
	case using(common.DatabaseTypeSQLite):
		key, integerKey = "rowid", true
	case using(common.DatabaseTypeMySQL):
		err = db.Raw("SELECT COALESCE(MAX(table_rows), 0) FROM information_schema.tables WHERE table_schema = DATABASE() AND table_name = ?", table.name).Scan(&rows).Error
	default:
		err = db.Raw("SELECT CAST(COALESCE(MAX(reltuples), 0) AS BIGINT) FROM pg_class WHERE oid = to_regclass(?)", table.name).Scan(&rows).Error
	}
	if err != nil {
		return 0, 0, false, err
	}
	if !integerKey {
		if rows > 0 {
			return rows, rowBytes, true, nil
		}
		// Statistics are missing on a table that holds rows. Counting stops at
		// the probe budget, so a large table is reported low, never high.
		err = db.Raw("SELECT COUNT(*) FROM (?) AS bounded", db.Table(table.name).Select("1").Limit(logTotalCapacityProbeRows)).Scan(&rows).Error
		return rows, rowBytes, err == nil, err
	}

	var first, last int64
	if err = db.Table(table.name).Select("MIN(" + key + ")").Scan(&first).Error; err != nil {
		return 0, 0, false, err
	}
	if err = db.Table(table.name).Select("MAX(" + key + ")").Scan(&last).Error; err != nil {
		return 0, 0, false, err
	}
	span := last - first + 1
	if rows > 0 {
		return min(rows, span), rowBytes, true, nil
	}
	rows, err = probeLogTableRows(db, table.name, key, first, span)
	return rows, rowBytes, err == nil, err
}

// probeLogTableRows counts evenly spread key windows and scales the density to
// the whole key range, so holes left by deleted rows are not counted as data.
func probeLogTableRows(db *gorm.DB, table, key string, first, span int64) (int64, error) {
	windows, width := int64(1), span
	if span > logTotalCapacityProbeRows {
		windows, width = logTotalCapacityProbes, logTotalCapacityProbeRows/logTotalCapacityProbes
	}
	var counted int64
	for window := range windows {
		start := first + int64(float64(span-width)*float64(window)/float64(max(windows-1, 1)))
		var rows int64
		bounded := db.Table(table).Select("1").Where(key+" >= ? AND "+key+" < ?", start, start+width)
		if err := db.Raw("SELECT COUNT(*) FROM (?) AS bounded", bounded).Scan(&rows).Error; err != nil {
			return 0, err
		}
		counted += rows
	}
	return int64(float64(counted) / float64(windows*width) * float64(span)), nil
}

// sampleLogTableRowBytes averages the stored width of rows read from both ends
// of the key order, since old and new rows differ in size.
func sampleLogTableRowBytes(db *gorm.DB, table logTotalCapacityTable) (float64, int64, error) {
	statement := &gorm.Statement{DB: db}
	if err := statement.Parse(table.model); err != nil {
		return 0, 0, err
	}
	parts := make([]string, 0, len(statement.Schema.DBNames))
	for _, column := range statement.Schema.DBNames {
		quoted := statement.Quote(column)
		switch db.Dialector.Name() {
		case "sqlite":
			parts = append(parts, "COALESCE(LENGTH(CAST("+quoted+" AS BLOB)), 0)")
		case "postgres":
			parts = append(parts, "COALESCE(OCTET_LENGTH("+quoted+"::text), 0)")
		default:
			parts = append(parts, "COALESCE(OCTET_LENGTH("+quoted+"), 0)")
		}
	}
	var total, sampled int64
	for _, order := range []string{table.key, table.key + " DESC"} {
		var widths []int64
		if err := db.Table(table.name).Select(strings.Join(parts, " + ")).Order(order).
			Limit(logTotalCapacitySampleRows / 2).Scan(&widths).Error; err != nil {
			return 0, 0, err
		}
		for _, width := range widths {
			total += width
		}
		sampled += int64(len(widths))
	}
	if sampled == 0 {
		return 0, 0, nil
	}
	return float64(total) / float64(sampled), sampled, nil
}

// logTotalCapacityEventFloor is the hour-aligned time from which usage detail
// must stay, whatever the capacity limit is.
func logTotalCapacityEventFloor(now int64) int64 {
	days, _ := operation_setting.UsageEventRetention()
	floor := now - int64(max(days, logTotalCapacityEventFloorDays))*86400
	return floor - floor%3600
}

// recentUsageEventRows bounds the usage detail inside the protected window by
// the key distance between its first row and the newest row.
func recentUsageEventRows(ctx context.Context, now int64) (int64, error) {
	db := DB.WithContext(ctx)
	if !db.Migrator().HasTable(&UsageEvent{}) {
		return 0, ctx.Err()
	}
	var first []int64
	if err := db.Model(&UsageEvent{}).Where("occurred_at >= ?", logTotalCapacityEventFloor(now)).
		Order("occurred_at").Limit(1).Pluck("id", &first).Error; err != nil || len(first) == 0 {
		return 0, err
	}
	var last int64
	if err := db.Model(&UsageEvent{}).Select("MAX(id)").Scan(&last).Error; err != nil {
		return 0, err
	}
	return max(last-first[0]+1, 1), nil
}

// MaintainLogTotalCapacity runs one bounded sweep on the master node. It
// starts once the estimate is above the limit and removes the oldest data until
// the estimate reaches 90% of it: original request content first, then usage
// logs whose usage detail proves them, then the usage detail of the hours those
// logs left behind. An interrupted sweep resumes on the next call. limit caps
// the deleted rows; zero uses the default. The configured limit is read again
// before every batch, so raising or disabling it stops the sweep.
func MaintainLogTotalCapacity(ctx context.Context, now int64, limit int) error {
	if !common.IsMasterNode {
		return nil
	}
	if DB == nil || LOG_DB == nil {
		return errRequestContentNoStore
	}
	if limit <= 0 || limit > logTotalCapacityMaxDeletes {
		limit = logTotalCapacityMaxDeletes
	}
	if now <= 0 {
		now = common.GetTimestamp()
	}
	var deletedLogs, deletedEvents, deletedContents int64
	diskBytes := logTotalCapacityDiskBytes(ctx)
	finish := func(reason string, err error) error {
		logTotalCapacity.Lock()
		defer logTotalCapacity.Unlock()
		status := &logTotalCapacity.status
		status.LastSweepAt = now
		status.Reason = reason
		status.DiskBytes = diskBytes
		status.BlockedRows = logTotalCapacity.scan.blocked
		status.DeletedLogs, status.DeletedEvents, status.DeletedContents = deletedLogs, deletedEvents, deletedContents
		if logTotalCapacity.cache != nil {
			used := logTotalCapacityEstimateLocked()
			status.UsedBytes = &used
		}
		switch reason {
		case LogTotalCapacityReasonSwept, LogTotalCapacityReasonBelowLimit, LogTotalCapacityReasonUnlimited:
			logTotalCapacity.sweeping = false
		}
		return err
	}
	if operation_setting.LogTotalCapacityBytes() <= 0 {
		return finish(LogTotalCapacityReasonUnlimited, nil)
	}
	lineage, err := UsageReadLineageInstalled(ctx)
	if err != nil {
		return finish(LogTotalCapacityReasonMeasurementFailed, err)
	}
	logTotalCapacity.Lock()
	if scan := logTotalCapacity.scan; scan.lineage != lineage || time.Since(scan.startedAt) > logTotalCapacityRescanInterval {
		logTotalCapacity.scan = logTotalCapacityScan{startedAt: time.Now(), lineage: lineage}
	}
	logTotalCapacity.Unlock()

	deadline := time.Now().Add(logTotalCapacitySweepTimeBudget)
	contentDone := false
	for {
		if err := ctx.Err(); err != nil {
			return finish(LogTotalCapacityReasonContextDone, err)
		}
		if time.Now().After(deadline) {
			return finish(LogTotalCapacityReasonContextDone, nil)
		}
		ceiling := operation_setting.LogTotalCapacityBytes()
		if ceiling <= 0 {
			return finish(LogTotalCapacityReasonUnlimited, nil)
		}
		measurement, err := MeasureLogStorageBytes(ctx)
		if err != nil || !measurement.Measured {
			logTotalCapacity.Lock()
			reason := logTotalCapacity.failure
			logTotalCapacity.Unlock()
			if errors.Is(err, errLogTotalCapacityMeasurementDeferred) {
				err = nil
			}
			return finish(reason, err)
		}

		logTotalCapacity.Lock()
		// Blocked rows already passed cannot be freed either.
		protected := measurement.ProtectedBytes + int64(float64(logTotalCapacity.scan.blocked)*measurement.rowBytes[logTotalCapacityTableLogs])
		protected = min(protected, measurement.Bytes)
		logTotalCapacity.status.ProtectedBytes = protected
		sweeping := logTotalCapacity.sweeping
		logTotalCapacity.Unlock()
		target := ceiling / 100 * logTotalCapacityTargetPercent
		if ceiling < 100 {
			target = ceiling
		}
		if protected >= target {
			target = ceiling
		}
		deleted := deletedLogs + deletedEvents + deletedContents
		if measurement.Bytes <= target || !sweeping && measurement.Bytes <= ceiling {
			if deleted > 0 {
				return finish(LogTotalCapacityReasonSwept, nil)
			}
			return finish(LogTotalCapacityReasonBelowLimit, nil)
		}
		logTotalCapacity.Lock()
		logTotalCapacity.sweeping = true
		logTotalCapacity.Unlock()
		if protected >= target {
			// Removing the rest would still miss the limit, so keep it.
			return finish(LogTotalCapacityReasonProtected, nil)
		}
		remaining := int64(limit) - deleted
		if remaining <= 0 {
			return finish(LogTotalCapacityReasonBatchLimit, nil)
		}

		excess := measurement.Bytes - target
		if !contentDone {
			contents, freed, err := evictOldestRequestContent(ctx, now, excess, int(min(remaining, logTotalCapacityContentBatch)))
			deletedContents += contents
			logTotalCapacity.Lock()
			logTotalCapacity.byteDelta -= freed
			logTotalCapacity.Unlock()
			if err != nil {
				return finish(LogTotalCapacityReasonBatchLimit, err)
			}
			contentDone = contents == 0
			if !contentDone {
				time.Sleep(logTotalCapacityYield)
				continue
			}
		}

		pageRows := min(remaining, logTotalCapacityPageRows)
		if rowBytes := measurement.rowBytes[logTotalCapacityTableLogs]; rowBytes > 0 {
			pageRows = min(pageRows, int64(float64(excess)/rowBytes)+1)
		}
		logTotalCapacity.Lock()
		cursor := logTotalCapacity.scan.cursor
		logTotalCapacity.Unlock()
		page, err := deleteProvenLogPage(ctx, cursor, now, int(pageRows), lineage)
		if err != nil {
			return finish(LogTotalCapacityReasonBatchLimit, err)
		}
		deletedLogs += page.deleted
		logTotalCapacity.Lock()
		logTotalCapacity.scan.cursor = page.last
		logTotalCapacity.scan.blocked += page.blocked
		logTotalCapacity.Unlock()
		adjustLogTotalCapacityRows(logTotalCapacityTableLogs, -page.deleted)

		// Detail goes only after the logs of its hour were walked: once it is
		// archived, those logs have nothing left to prove them.
		walked := now
		if page.walked > 0 {
			walked = page.last.createdAt
		}
		events, err := archiveUsageEventsBefore(ctx, min(walked, logTotalCapacityEventFloor(now)))
		if err != nil {
			return finish(LogTotalCapacityReasonBatchLimit, err)
		}
		deletedEvents += events
		adjustLogTotalCapacityRows(logTotalCapacityTableUsageEvents, -events)

		if page.walked == 0 && events == 0 {
			logTotalCapacity.Lock()
			blocked := logTotalCapacity.scan.blocked
			if blocked == 0 {
				logTotalCapacity.status.ProtectedBytes = logTotalCapacityEstimateLocked()
			}
			logTotalCapacity.Unlock()
			if blocked > 0 {
				return finish(LogTotalCapacityReasonBlocked, nil)
			}
			return finish(LogTotalCapacityReasonProtected, nil)
		}
		time.Sleep(logTotalCapacityYield)
	}
}

// archiveUsageEventsBefore folds complete usage hours before cutoff into the
// hourly totals and removes their detail in the same transaction.
func archiveUsageEventsBefore(ctx context.Context, cutoff int64) (int64, error) {
	cutoff -= cutoff % 3600
	if cutoff <= 0 || !DB.WithContext(ctx).Migrator().HasTable(&UsageEventArchiveHour{}) {
		return 0, ctx.Err()
	}
	boundary, err := GetUsageArchiveRawBoundary(ctx)
	if err != nil || cutoff <= boundary {
		return 0, err
	}
	archived, _, err := ArchiveUsageEventRetentionBatch(ctx, cutoff, logTotalCapacityEventBatch)
	return archived, err
}

// evictOldestRequestContent removes the oldest unpinned request content worth
// roughly excess bytes and returns the bytes actually released, measured after
// unreferenced chunks are collected. Shared chunks stay until their last turn.
func evictOldestRequestContent(ctx context.Context, now, excess int64, limit int) (removed, freed int64, err error) {
	if !requestContentStore(DB, ctx).Migrator().HasTable(&LogRequestContentProtection{}) ||
		!requestContentStore(LOG_DB, ctx).Migrator().HasTable(&LogRequestBlob{}) {
		return 0, 0, ctx.Err()
	}
	if !requestContentCapacitySweep.TryLock() {
		return 0, 0, nil
	}
	defer requestContentCapacitySweep.Unlock()
	before, err := logRequestCapacityUsage(ctx)
	if err != nil || before <= 0 {
		return 0, 0, err
	}
	candidates, err := oldestLogRequestCapacityCandidates(ctx, now, limit)
	if err != nil || len(candidates) == 0 {
		return 0, 0, err
	}
	refs := make([]string, 0, len(candidates))
	for i := range candidates {
		refs = append(refs, candidates[i].Ref)
	}
	// Content is stored inline on the detail row or as chunks of a manifest.
	bytesByRef := make(map[string]int64, len(refs))
	logs := requestContentStore(LOG_DB, ctx)
	for _, query := range []*gorm.DB{
		logs.Model(&LogRequestDetail{}).Select("ref, captured_bytes AS bytes"),
		logs.Model(&LogRequestManifest{}).Select("ref, total_bytes AS bytes"),
	} {
		var sizes []struct {
			Ref   string
			Bytes int64
		}
		if err := query.Where("ref IN ?", refs).Scan(&sizes).Error; err != nil {
			return 0, 0, err
		}
		for _, size := range sizes {
			bytesByRef[size.Ref] = max(bytesByRef[size.Ref], size.Bytes)
		}
	}
	var selected int64
	for i := range candidates {
		if err := reclaimRequestContent(ctx, &candidates[i], false, now+1); err != nil {
			return removed, freed, fmt.Errorf("evict request content: %w", err)
		}
		removed++
		selected += bytesByRef[candidates[i].Ref]
		if selected >= excess {
			break
		}
	}
	if _, err := collectRequestContentBlobs(ctx, now, requestBlobSweepBatch, true); err != nil {
		return removed, 0, err
	}
	after, err := logRequestCapacityUsage(ctx)
	if err != nil {
		return removed, 0, err
	}
	return removed, max(before-after, 0), nil
}

// logTotalCapacityDiskBytes is the space the database has allocated, shown
// next to the estimate. It never drives a deletion.
func logTotalCapacityDiskBytes(ctx context.Context) *int64 {
	var total int64
	for _, table := range GetLogStorageTables(ctx) {
		if table.Bytes != nil {
			total += *table.Bytes
		}
	}
	if total == 0 && common.UsingLogDatabase(common.DatabaseTypeSQLite) {
		// SQLite allocates one file for every table.
		var pages, pageSize int64
		db := LOG_DB.WithContext(ctx)
		if db.Raw("PRAGMA page_count").Scan(&pages).Error == nil && db.Raw("PRAGMA page_size").Scan(&pageSize).Error == nil {
			total = pages * pageSize
		}
	}
	if total == 0 {
		return nil
	}
	return &total
}
