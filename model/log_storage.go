package model

import (
	"context"
	"database/sql"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// LogStorageTable reports metadata only. Nil means unavailable, not an empty
// table. In particular SQLite without dbstat must not scan payload rows.
type LogStorageTable struct {
	Name      string `json:"name"`
	Database  string `json:"database"`
	Bytes     *int64 `json:"bytes"`
	Estimated bool   `json:"estimated"`
}

// IsMainDatabaseLogStorageTable reports which log-storage tables are queried
// on the primary database. It keys off the table name because the two stores
// may share a dialect: in an independent log-database deployment every log
// table has the same Database value as the primary, so comparing Database
// would route the payload tables to the wrong instance.
func IsMainDatabaseLogStorageTable(name string) bool {
	switch name {
	case "log_request_content_protections",
		"usage_events",
		"usage_event_archive_hours",
		"usage_legacy_acknowledgements":
		return true
	}
	return false
}

// logStorageTableStore selects the connection that owns a log-storage table's
// metadata query, together with the dialect predicate matching it. The pair
// stays together so a table can never be measured on a store of the other
// database while its dialect flags still describe the primary.
func logStorageTableStore(name string) (*gorm.DB, func(common.DatabaseType) bool) {
	if IsMainDatabaseLogStorageTable(name) {
		return DB, common.UsingMainDatabase
	}
	return LOG_DB, common.UsingLogDatabase
}

func GetLogStorageTables(ctx context.Context) []LogStorageTable {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	tables := []LogStorageTable{
		{Name: "logs", Database: string(common.LogDatabaseType())},
		{Name: "log_request_details", Database: string(common.LogDatabaseType())},
		{Name: "log_request_manifests", Database: string(common.LogDatabaseType())},
		{Name: "log_request_chunk_refs", Database: string(common.LogDatabaseType())},
		{Name: "log_request_blobs", Database: string(common.LogDatabaseType())},
		{Name: "log_request_content_protections", Database: string(common.MainDatabaseType())},
		// R92: the usage fact tables live in the primary database and are the
		// largest unbounded growth measured in production.
		{Name: "usage_events", Database: string(common.MainDatabaseType())},
		{Name: "usage_event_archive_hours", Database: string(common.MainDatabaseType())},
		{Name: "usage_legacy_acknowledgements", Database: string(common.MainDatabaseType())},
	}
	for i := range tables {
		db, using := logStorageTableStore(tables[i].Name)
		if db == nil || ctx.Err() != nil {
			continue
		}
		var query string
		switch {
		case using(common.DatabaseTypePostgreSQL):
			query = "SELECT pg_total_relation_size(to_regclass(?)) AS bytes"
		case using(common.DatabaseTypeMySQL):
			query = "SELECT data_length + index_length AS bytes FROM information_schema.tables WHERE table_schema = DATABASE() AND table_name = ?"
			tables[i].Estimated = true
		case using(common.DatabaseTypeClickHouse):
			query = "SELECT COALESCE(sum(bytes_on_disk), 0) AS bytes FROM system.parts WHERE database = currentDatabase() AND table = ? AND active"
		default:
			// SQLite page_count measures the whole file, not either table.
			continue
		}
		var row struct{ Bytes sql.NullInt64 }
		if err := db.Session(&gorm.Session{Logger: logger.Discard}).WithContext(ctx).Raw(query, tables[i].Name).Scan(&row).Error; err == nil && row.Bytes.Valid && row.Bytes.Int64 >= 0 {
			value := row.Bytes.Int64
			tables[i].Bytes = &value
		}
	}
	return tables
}
