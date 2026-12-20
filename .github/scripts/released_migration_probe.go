package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"maps"
	"os"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/go-sql-driver/mysql"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/logger"
)

const (
	firstLegacyKey  = "00000000000000000000000000000001"
	secondLegacyKey = "00000000000000000000000000000002"

	upstreamProtocolInherit   = "inherit"
	upstreamProtocolMessages  = "messages"
	upstreamProtocolChat      = "chat"
	upstreamProtocolResponses = "responses"
)

var supportedUpstreamProtocols = [...]string{
	upstreamProtocolInherit,
	upstreamProtocolMessages,
	upstreamProtocolChat,
	upstreamProtocolResponses,
}

type redemptionIndex struct {
	name    string
	columns []string
	unique  bool
	known   bool
}

type releasedMigrationManifest struct {
	RedemptionIndexes []string                       `json:"redemption_indexes"`
	UsageLogID        int                            `json:"usage_log_id"`
	QuotaDataID       int                            `json:"quota_data_id"`
	R53Financial      *r53FinancialMigrationManifest `json:"r53_financial,omitempty"`
}

type r53FinancialMigrationManifest struct {
	Version    int                         `json:"version"`
	Database   string                      `json:"database"`
	Stage      string                      `json:"stage"`
	Released   []r53FinancialTableSnapshot `json:"released"`
	AfterFirst []r53FinancialTableSnapshot `json:"after_first,omitempty"`
}

type r53FinancialTableSnapshot struct {
	Table          migrationTableSnapshot                       `json:"table"`
	ColumnMetadata []requestErrorMonitorMigrationColumnSnapshot `json:"column_metadata"`
}

var r53FinancialTables = []string{
	"users",
	"tokens",
	"top_ups",
	"user_subscriptions",
	"subscription_orders",
	"subscription_pre_consume_records",
}

type subscriptionCodeMigrationManifest struct {
	Database string                                                  `json:"database"`
	Stage    string                                                  `json:"stage"`
	Tables   []migrationTableSnapshot                                `json:"tables"`
	Columns  map[string][]requestErrorMonitorMigrationColumnSnapshot `json:"columns"`
}

type proxyStoreMigrationManifest struct {
	Version  int                                                     `json:"version"`
	Database string                                                  `json:"database"`
	Stage    string                                                  `json:"stage"`
	Tables   []migrationTableSnapshot                                `json:"tables"`
	Columns  map[string][]requestErrorMonitorMigrationColumnSnapshot `json:"columns"`
}

type usageMigrationTable struct {
	name    string
	values  map[string]any
	primary []string
	indexes []redemptionIndex
}

type usageMigrationSnapshot struct {
	Columns []string          `json:"columns"`
	Indexes []string          `json:"indexes"`
	Primary []string          `json:"primary"`
	Row     map[string]string `json:"row"`
}

// This file is also compiled inside the actual released source checkout. Keep
// new allocation fields behind table/column inspection, not current Go structs.
type allocationMigrationManifest struct {
	Version        int                      `json:"version"`
	Database       string                   `json:"database"`
	Stage          string                   `json:"stage"`
	ChannelID      int                      `json:"channel_id"`
	MappingEntryID int64                    `json:"mapping_entry_id"`
	Released       []migrationTableSnapshot `json:"released"`
	AfterFirst     []migrationTableSnapshot `json:"after_first"`
}

type migrationTableSnapshot struct {
	Table       string                   `json:"table"`
	Columns     []string                 `json:"columns"`
	PrimaryKeys []string                 `json:"primary_keys"`
	Indexes     []migrationIndexSnapshot `json:"indexes"`
	Rows        []map[string]*string     `json:"rows"`
}

type migrationIndexSnapshot struct {
	Name         string   `json:"name"`
	Columns      []string `json:"columns"`
	Unique       bool     `json:"unique"`
	UniqueKnown  bool     `json:"unique_known"`
	Primary      bool     `json:"primary"`
	PrimaryKnown bool     `json:"primary_known"`
}

type requestErrorMonitorMigrationColumnSnapshot struct {
	Name               string `json:"name"`
	DatabaseType       string `json:"database_type"`
	ColumnType         string `json:"column_type"`
	ColumnTypeKnown    bool   `json:"column_type_known"`
	Length             int64  `json:"length"`
	LengthKnown        bool   `json:"length_known"`
	Nullable           bool   `json:"nullable"`
	NullableKnown      bool   `json:"nullable_known"`
	DefaultValue       string `json:"default_value"`
	DefaultKnown       bool   `json:"default_known"`
	AutoIncrement      bool   `json:"auto_increment"`
	AutoIncrementKnown bool   `json:"auto_increment_known"`
}

type requestErrorMonitorMigrationManifest struct {
	Version        int                                                     `json:"version"`
	Database       string                                                  `json:"database"`
	Stage          string                                                  `json:"stage"`
	Tables         []migrationTableSnapshot                                `json:"tables"`
	ColumnMetadata map[string][]requestErrorMonitorMigrationColumnSnapshot `json:"column_metadata"`
}

type auditLogMigrationManifest struct {
	Version  int                                          `json:"version"`
	Database string                                       `json:"database"`
	Stage    string                                       `json:"stage"`
	Table    migrationTableSnapshot                       `json:"table"`
	Columns  []requestErrorMonitorMigrationColumnSnapshot `json:"columns"`
}

type auditOutboxMigrationManifest struct {
	Version  int                                          `json:"version"`
	Database string                                       `json:"database"`
	Stage    string                                       `json:"stage"`
	Table    *migrationTableSnapshot                      `json:"table"`
	Columns  []requestErrorMonitorMigrationColumnSnapshot `json:"columns"`
}

type responsesAffinityMigrationManifest struct {
	Version  int                                          `json:"version"`
	Database string                                       `json:"database"`
	Stage    string                                       `json:"stage"`
	Table    *migrationTableSnapshot                      `json:"table"`
	Columns  []requestErrorMonitorMigrationColumnSnapshot `json:"columns"`
}

type noticeInteractionMigrationManifest struct {
	Version  int                                          `json:"version"`
	Database string                                       `json:"database"`
	Stage    string                                       `json:"stage"`
	Table    *migrationTableSnapshot                      `json:"table"`
	Columns  []requestErrorMonitorMigrationColumnSnapshot `json:"columns"`
}

// A local interface compiles against the old source without referring to an
// absent model symbol. Only current verification requires the overlay reader.
type allocationMappingReader interface {
	GetModelMappingForKey(int) (string, error)
}

func main() {
	if len(os.Args) != 2 || !slices.Contains([]string{"seed", "fresh-first", "fresh-second", "upgrade-first", "upgrade-second"}, os.Args[1]) {
		fail("usage: released_migration_probe.go seed|fresh-first|fresh-second|upgrade-first|upgrade-second")
	}
	phase := os.Args[1]
	logDir := os.Getenv("MIGRATION_LOG_DIR")
	if logDir == "" {
		fail("MIGRATION_LOG_DIR is required")
	}
	os.Args = []string{os.Args[0], "--log-dir", logDir}

	common.InitEnv()
	if !common.IsMasterNode {
		fail("startup migration probe requires NODE_TYPE=master")
	}
	if err := model.InitDB(); err != nil {
		fail("initialize database: %v", err)
	}
	if err := model.InitLogDB(); err != nil {
		fail("initialize log database: %v", err)
	}
	defer func() {
		if err := model.CloseDB(); err != nil {
			fail("close migration databases: %v", err)
		}
	}()
	var logTables []string
	var tableErr error
	if model.LOG_DB.Dialector.Name() == "clickhouse" {
		tableErr = model.LOG_DB.Raw("SELECT name FROM system.tables WHERE database = currentDatabase() AND is_temporary = 0").Scan(&logTables).Error
	} else {
		logTables, tableErr = model.LOG_DB.Migrator().GetTables()
	}
	if tableErr != nil {
		fail("read log database table inventory: %v", tableErr)
	}
	if !slices.Contains(logTables, "logs") {
		fail("log startup did not create logs")
	}
	expectedLogDialect := os.Getenv("MIGRATION_LOG_DIALECT")
	if expectedLogDialect == "" || model.LOG_DB.Dialector.Name() != expectedLogDialect {
		fail("unexpected log dialect: got %s, want %s", model.LOG_DB.Dialector.Name(), expectedLogDialect)
	}
	shared := os.Getenv("MIGRATION_SHARED_LOG") == "true"
	if (model.LOG_DB == model.DB) != shared {
		fail("unexpected primary/log connection sharing")
	}
	if !shared && model.DB.Dialector.Name() == model.LOG_DB.Dialector.Name() {
		primaryName := model.DB.Migrator().CurrentDatabase()
		logName := model.LOG_DB.Migrator().CurrentDatabase()
		if primaryName == "" || logName == "" || primaryName == logName {
			fail("separate primary/log scenario did not select different databases")
		}
	}

	var version string
	versionQuery := "SELECT sqlite_version()"
	switch common.MainDatabaseType() {
	case common.DatabaseTypeMySQL:
		versionQuery = "SELECT VERSION()"
	case common.DatabaseTypePostgreSQL:
		versionQuery = "SELECT version()"
	}
	if err := model.DB.Raw(versionQuery).Scan(&version).Error; err != nil {
		fail("read database version: %v", err)
	}
	fmt.Printf("database=%s version=%s log_database=%s shared=%t phase=%s\n", common.MainDatabaseType(), version, expectedLogDialect, shared, phase)
	verifyRequestErrorMonitorMigration(phase, shared, logTables)
	verifyChannelCapacityMigration(phase, shared, logTables)
	verifyProxyStoreMigration(phase, shared, logTables)
	verifyRequestContentMigration(phase, shared, logTables)
	verifyResponsesAffinityMigration(phase, shared, logTables)
	verifyAccountStoreMigration(phase, shared, logTables)
	verifyCPASettingsMigration(phase, shared, logTables)
	verifyAccountProxyEscrowMigration(phase, shared, logTables)
	verifyChannelModelFingerprintMigration(phase, shared, logTables)
	verifyInstanceDNSMigration(phase)
	verifySessionSigningKeyMigration(phase)
	verifyNoticeInteractionMigration(phase, shared, logTables)

	if phase == "seed" {
		if _, err := os.Stat(allocationManifestPath()); !os.IsNotExist(err) {
			fail("allocation seed requires a new manifest: %v", err)
		}
		seedReleasedRows()
		verifySubscriptionCodeMigration(phase, shared, logTables)
		if shared {
			seedReleasedAllocations()
		}
		verifyAuditLogMigration(phase, shared, logTables)
		verifyAuditOutboxMigration(phase)
		return
	}
	if strings.HasPrefix(phase, "upgrade-") {
		verifyCurrentMigration(phase)
	}
	verifySubscriptionCodeMigration(phase, shared, logTables)
	verifyUsageMigration(strings.HasSuffix(phase, "-first"), shared, logTables)
	// Allocation/audit preservation uses each shared relational topology.
	// Separate LOG_DB scenarios retain the independent statistics matrix.
	if shared {
		if phase == "fresh-first" {
			seedReleasedAllocations()
		}
		verifyAllocationMigration()
	}
	verifyAuditLogMigration(phase, shared, logTables)
	verifyAuditOutboxMigration(phase)
}

// The probe also runs in the previous release. Avoid new model symbols and
// keep the binding disabled throughout both startups.
func verifyInstanceDNSMigration(phase string) {
	manifest := os.Getenv("REDEMPTION_INDEX_MANIFEST") + ".instance-dns.json"
	var previous map[string]migrationTableSnapshot
	if phase != "seed" && phase != "fresh-first" {
		data, err := os.ReadFile(manifest)
		if err != nil || common.Unmarshal(data, &previous) != nil {
			fail("read instance DNS migration manifest")
		}
	}
	current := make(map[string]migrationTableSnapshot)
	for _, fixture := range []struct {
		table, primary string
		row            map[string]any
	}{
		{"instance_dns_settings", "id", map[string]any{
			"id": 1, "enabled": false, "binding_id": "migration", "record_name": "node.example.org",
			"revision": "before-restart", "sealed_token": "fixture",
		}},
		{"instance_dns_states", "node_name", map[string]any{
			"node_name": "migration-node", "binding_id": "migration", "manual_out": true, "version": 3,
			"pending_id": "retained-intent", "pending_action": "create", "pending_ip": "192.0.2.1",
		}},
	} {
		if phase == "seed" && !model.DB.Migrator().HasTable(fixture.table) {
			continue
		}
		baseline, exists := previous[fixture.table]
		if !exists {
			if strings.HasSuffix(phase, "-second") {
				fail("missing first instance DNS startup snapshot for %s", fixture.table)
			}
			if err := model.DB.Table(fixture.table).Create(fixture.row).Error; err != nil {
				fail("seed %s: %v", fixture.table, err)
			}
		}
		snapshot := readMigrationTable(fixture.table, fixture.primary)
		if exists {
			assertMigrationTable(baseline, snapshot, 0)
			if strings.HasSuffix(phase, "-second") && !reflect.DeepEqual(baseline, snapshot) {
				fail("second startup changed %s", fixture.table)
			}
		}
		assertMigrationConstraints(snapshot)
		current[fixture.table] = snapshot
	}
	if phase == "seed" || strings.HasSuffix(phase, "-first") {
		data, err := common.Marshal(current)
		if err != nil || os.WriteFile(manifest, data, 0o600) != nil {
			fail("write instance DNS migration manifest")
		}
	}
	fmt.Printf("verified instance DNS phase=%s database=%s tables=%d\n", phase, model.DB.Dialector.Name(), len(current))
}

func verifySessionSigningKeyMigration(phase string) {
	// This probe also compiles inside the actual previous release. Inspect
	// physical tables/columns rather than referring to new model symbols.
	manifestPath := os.Getenv("REDEMPTION_INDEX_MANIFEST") + ".session-signing-key.json"
	tables := []string{"user_sessions", "session_signing_key_epochs", "system_instances"}
	var previous []migrationTableSnapshot
	first := phase == "seed" || phase == "fresh-first"
	if !first {
		encoded, err := os.ReadFile(manifestPath)
		if err != nil || common.Unmarshal(encoded, &previous) != nil {
			fail("read session signing-key migration manifest")
		}
	}
	var current []migrationTableSnapshot
	for _, table := range tables {
		if !model.DB.Migrator().HasTable(table) {
			if phase != "seed" {
				fail("session signing-key startup did not create %s", table)
			}
			continue
		}
		// A released schema can predate this table entirely. Seed it once on
		// the first current startup, never when a retained baseline lost rows.
		newTable := phase == "upgrade-first" && !slices.ContainsFunc(previous, func(baseline migrationTableSnapshot) bool {
			return baseline.Table == table
		})
		if first || newTable {
			row := map[string]any{}
			switch table {
			case "user_sessions":
				row = map[string]any{"sid": "released-session-signing", "user_id": 41, "version": 1, "user_auth_version": 1,
					"status": "active", "refresh_hash": strings.Repeat("a", 64), "login_method": "password",
					"created_at": int64(1_700_000_010), "last_active_at": int64(1_700_000_010), "expires_at": int64(4_000_000_000)}
			case "system_instances":
				row = map[string]any{"node_name": "released-session-node", "info": "{\"fixture\":true}", "started_at": int64(1_700_000_010),
					"last_seen_at": int64(1_700_000_010), "created_at": int64(1_700_000_010), "updated_at": int64(1_700_000_010)}
			case "session_signing_key_epochs":
				row = map[string]any{"fingerprint": strings.Repeat("b", 64), "introduced_at": int64(1_700_000_010), "retired_at": 0}
			}
			if err := model.DB.Table(table).Create(&row).Error; err != nil {
				fail("seed session signing-key migration row: %s", table)
			}
		}
		primary := []string{"id"}
		switch table {
		case "user_sessions":
			primary = []string{"sid"}
		case "session_signing_key_epochs":
			primary = []string{"fingerprint"}
		case "system_instances":
			primary = []string{"node_name"}
		}
		snapshot := readMigrationTable(table, primary...)
		for _, baseline := range previous {
			if baseline.Table == table {
				assertMigrationTable(baseline, snapshot, 0)
				if strings.HasSuffix(phase, "-second") && !reflect.DeepEqual(baseline, snapshot) {
					fail("second session signing-key startup changed %s", table)
				}
			}
		}
		if phase != "seed" {
			required := map[string][]string{"user_sessions": {"signing_key"}, "system_instances": {"session_signing_key", "session_signing_key_heartbeat_at"},
				"session_signing_key_epochs": {"fingerprint", "current_fingerprint", "introduced_at", "retired_at", "retired_reason", "epoch", "lease_fingerprint", "lease_node_name", "lease_until"}}
			for _, column := range required[table] {
				if !slices.Contains(snapshot.Columns, column) {
					fail("session signing-key startup missing %s.%s", table, column)
				}
			}
			if table == "session_signing_key_epochs" && !slices.Contains(snapshot.PrimaryKeys, "fingerprint") {
				fail("session signing-key fingerprint primary key is missing")
			}
		}
		assertMigrationConstraints(snapshot)
		current = append(current, snapshot)
	}
	if first || strings.HasSuffix(phase, "-first") {
		encoded, err := common.Marshal(current)
		if err != nil || os.WriteFile(manifestPath, encoded, 0o600) != nil {
			fail("write session signing-key migration manifest")
		}
	}
	fmt.Printf("verified session signing-key phase=%s database=%s rows_schema_indexes_and_constraints=true\n", phase, model.DB.Dialector.Name())
}

// Physical table checks keep this probe compilable against releases before the
// Notice model existed. Every phase verifies exact rows, indexes and metadata.
func verifyNoticeInteractionMigration(phase string, shared bool, logTables []string) {
	const table = "notice_interactions"
	path := os.Getenv("REDEMPTION_INDEX_MANIFEST")
	if path == "" {
		fail("REDEMPTION_INDEX_MANIFEST is required")
	}
	path += ".notice-interactions.json"
	initial := phase == "seed" || phase == "fresh-first"
	first := strings.HasSuffix(phase, "-first")
	var previous noticeInteractionMigrationManifest
	if initial {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			fail("Notice first phase requires a new manifest: %v", err)
		}
	} else {
		data, err := os.ReadFile(path)
		if err != nil {
			fail("read Notice migration manifest: %v", err)
		}
		if err := common.Unmarshal(data, &previous); err != nil {
			fail("decode Notice migration manifest: %v", err)
		}
		stage := "first_verified"
		if phase == "upgrade-first" {
			stage = "released_seeded"
		}
		if previous.Version != 1 || previous.Database != string(common.MainDatabaseType()) || previous.Stage != stage ||
			(stage == "first_verified" && previous.Table == nil) || (previous.Table == nil && len(previous.Columns) != 0) {
			fail("invalid Notice migration identity or stage")
		}
	}
	if !shared && slices.Contains(logTables, table) {
		fail("Notice interactions must remain primary-only")
	}
	current := noticeInteractionMigrationManifest{Version: 1, Database: string(common.MainDatabaseType()), Stage: "first_verified"}
	if phase == "seed" {
		current.Stage = "released_seeded"
	}
	exists := model.DB.Migrator().HasTable(table)
	if !exists && phase != "seed" {
		fail("startup did not create notice_interactions")
	}
	if exists {
		snapshot := readMigrationTable(table, "id")
		columns := readRequestErrorMonitorMigrationColumns(table)
		if !slices.Equal(snapshot.Columns, []string{"id", "liked", "notice_hash", "read_at", "updated_at", "user_id"}) ||
			!slices.Equal(readPrimaryKey(table), []string{"id"}) {
			fail("Notice interaction schema or primary identity differs")
		}
		if !slices.ContainsFunc(snapshot.Indexes, func(index migrationIndexSnapshot) bool {
			return index.UniqueKnown && index.Unique && slices.Equal(index.Columns, []string{"notice_hash", "user_id"})
		}) {
			fail("Notice revision/user unique index is missing")
		}
		for _, column := range columns {
			if column.Name != "id" && (!column.NullableKnown || column.Nullable) {
				fail("Notice interaction %s must be NOT NULL", column.Name)
			}
		}
		if previous.Table != nil {
			if !reflect.DeepEqual(*previous.Table, snapshot) || !slices.Equal(previous.Columns, columns) {
				fail("startup changed Notice interaction rows, schema or indexes")
			}
		} else {
			if len(snapshot.Rows) != 0 {
				fail("first startup invented Notice engagement")
			}
			rows := []map[string]any{
				{"notice_hash": strings.Repeat("a", 64), "user_id": 17, "read_at": int64(1700000001), "liked": true, "updated_at": int64(1700000002)},
				{"notice_hash": strings.Repeat("a", 64), "user_id": 18, "read_at": int64(0), "liked": true, "updated_at": int64(1700000003)},
				{"notice_hash": strings.Repeat("b", 64), "user_id": 17, "read_at": int64(1700000004), "liked": false, "updated_at": int64(1700000004)},
			}
			for _, row := range rows {
				if err := model.DB.Table(table).Create(&row).Error; err != nil {
					fail("seed Notice retained interactions: %v", err)
				}
			}
			snapshot = readMigrationTable(table, "id")
			if len(snapshot.Rows) != 3 {
				fail("Notice migration lost independent revision/user rows")
			}
		}
		assertMigrationConstraints(snapshot)
		if !reflect.DeepEqual(snapshot, readMigrationTable(table, "id")) || !slices.Equal(columns, readRequestErrorMonitorMigrationColumns(table)) {
			fail("Notice constraint checks changed retained state")
		}
		current.Table, current.Columns = &snapshot, columns
	}
	if initial || first {
		data, err := common.Marshal(current)
		if err != nil {
			fail("encode Notice migration manifest: %v", err)
		}
		if err := os.WriteFile(path+".tmp", data, 0o600); err != nil {
			fail("write Notice migration manifest: %v", err)
		}
		if err := os.Rename(path+".tmp", path); err != nil {
			fail("publish Notice migration manifest: %v", err)
		}
	}
	fmt.Printf("verified Notice interactions migration phase=%s table_present=%t primary_only=%t rows_schema_indexes_preserved=true\n", phase, exists, !shared)
}

// Inspect the actual log handle in shared and independent stores. The released
// binary compiles this file, so new fields are checked by stored names, not Go
// model symbols. Shared fixtures are seeded by the allocation probe first.
func verifyAuditLogMigration(phase string, shared bool, logTables []string) {
	if model.LOG_DB.Dialector.Name() == "clickhouse" {
		return
	}
	const table = "audit_logs"
	if !slices.Contains(logTables, table) {
		fail("log startup did not create audit_logs")
	}
	manifestPath := os.Getenv("REDEMPTION_INDEX_MANIFEST")
	if manifestPath == "" {
		fail("REDEMPTION_INDEX_MANIFEST is required")
	}
	manifestPath += ".audit-log.json"
	first := phase == "seed" || phase == "fresh-first"
	previous := auditLogMigrationManifest{}
	encoded, err := os.ReadFile(manifestPath)
	if first {
		if !os.IsNotExist(err) {
			fail("audit log first phase requires a new manifest: %v", err)
		}
	}
	if first && !shared {
		var count int64
		if err := model.LOG_DB.Table(table).Count(&count).Error; err != nil || count != 0 {
			fail("new independent audit log must be empty: rows=%d error=%v", count, err)
		}
		row := map[string]any{
			"event_id": "released-independent-audit", "user_id": 41, "username": "migration-owner",
			"actor_role": 100, "created_at": int64(1_700_000_020),
			"category": "operation", "action": "channel.update", "auth_method": "session",
			"method": "PUT", "route": "/api/channel/", "status": 200, "success": true,
			"request_id": "released-independent-request", "content": "Independent log migration fixture", "other": "{}",
		}
		if err := model.LOG_DB.Table(table).Create(&row).Error; err != nil {
			fail("seed independent audit log: %v", err)
		}
	} else if !first {
		if err != nil {
			fail("read audit log migration manifest: %v", err)
		}
		if err := common.Unmarshal(encoded, &previous); err != nil {
			fail("decode audit log migration manifest: %v", err)
		}
		expectedStage := "first_verified"
		if phase == "upgrade-first" {
			expectedStage = "released_seeded"
		}
		if previous.Version != 1 || previous.Database != model.LOG_DB.Dialector.Name() ||
			previous.Stage != expectedStage || previous.Table.Table != table ||
			len(previous.Table.Rows) != 1 || len(previous.Columns) != len(previous.Table.Columns) {
			fail("invalid audit log migration manifest identity or stage")
		}
	}
	current := readMigrationTableFrom(model.LOG_DB, table)
	metadata := readMigrationColumnMetadata(model.LOG_DB, table)
	expectedEventID := "released-independent-audit"
	if shared {
		expectedEventID = "released-allocation-audit"
	}
	if len(current.Rows) != 1 || current.Rows[0]["event_id"] == nil || *current.Rows[0]["event_id"] != expectedEventID {
		fail("audit log fixture was lost or startup inserted extra business rows")
	}
	if phase != "seed" {
		for _, column := range []string{"latency_ms", "credential_masked", "actor_email", "chain_generation", "chain_seq", "chain_prev", "chain_hash"} {
			if !slices.Contains(current.Columns, column) {
				fail("audit log startup did not add %s", column)
			}
			want := ""
			if column == "latency_ms" || column == "chain_generation" || column == "chain_seq" {
				want = "0"
			}
			if value := current.Rows[0][column]; value == nil || *value != want {
				fail("audit log legacy baseline has incorrect %s", column)
			}
		}
		for _, column := range metadata {
			if slices.Contains([]string{"latency_ms", "credential_masked", "actor_email"}, column.Name) &&
				(!column.NullableKnown || column.Nullable) {
				fail("audit log %s must be NOT NULL", column.Name)
			}
		}
		if !slices.ContainsFunc(current.Indexes, func(index migrationIndexSnapshot) bool {
			return slices.Equal(index.Columns, []string{"actor_email"})
		}) || !slices.ContainsFunc(current.Indexes, func(index migrationIndexSnapshot) bool {
			return index.Name == "idx_audit_chain" && slices.Equal(index.Columns, []string{"chain_generation", "chain_seq"})
		}) {
			fail("audit log email or ordered chain index is missing")
		}
	}
	if !slices.ContainsFunc(current.Indexes, func(index migrationIndexSnapshot) bool {
		return index.UniqueKnown && index.Unique && slices.Equal(index.Columns, []string{"event_id"})
	}) {
		fail("audit log event_id uniqueness is missing")
	}
	if !first {
		assertMigrationTable(previous.Table, current, 0)
		for _, column := range previous.Columns {
			if !slices.Contains(metadata, column) {
				fail("audit log changed released column metadata for %s", column.Name)
			}
		}
		if strings.HasSuffix(phase, "-second") &&
			(!reflect.DeepEqual(previous.Table, current) || !slices.Equal(previous.Columns, metadata)) {
			fail("second startup changed audit log rows, columns or indexes")
		}
	}
	assertMigrationConstraintsOn(model.LOG_DB, current)
	if !reflect.DeepEqual(current, readMigrationTableFrom(model.LOG_DB, table)) {
		fail("audit log constraint probes changed stored rows or schema")
	}
	if phase == "seed" || strings.HasSuffix(phase, "-first") {
		stage := "first_verified"
		if phase == "seed" {
			stage = "released_seeded"
		}
		manifest := auditLogMigrationManifest{
			Version: 1, Database: model.LOG_DB.Dialector.Name(), Stage: stage, Table: current, Columns: metadata,
		}
		encoded, err := common.Marshal(manifest)
		if err != nil {
			fail("encode audit log migration manifest: %v", err)
		}
		if err := os.WriteFile(manifestPath+".tmp", encoded, 0o600); err != nil {
			fail("write audit log migration manifest: %v", err)
		}
		if err := os.Rename(manifestPath+".tmp", manifestPath); err != nil {
			fail("publish audit log migration manifest: %v", err)
		}
	}
	fmt.Printf("verified audit log phase=%s database=%s shared=%t legacy_rows=1 additive_columns=%t rows_schema_indexes_and_constraints=true\n", phase, model.LOG_DB.Dialector.Name(), shared, phase != "seed")
}

// The outbox belongs to the primary store even with an independent LOG_DB. Old
// releases may predate it; record that absence, then require the current schema
// and preserve all existing obligations on both current startups.
func verifyAuditOutboxMigration(phase string) {
	const table = "audit_event_outbox"
	manifestPath := os.Getenv("REDEMPTION_INDEX_MANIFEST") + ".audit-outbox.json"
	first := phase == "seed" || phase == "fresh-first"
	previous := auditOutboxMigrationManifest{}
	encoded, err := os.ReadFile(manifestPath)
	if first {
		if !os.IsNotExist(err) {
			fail("audit outbox first phase requires a new manifest: %v", err)
		}
	} else {
		if err != nil {
			fail("read audit outbox migration manifest: %v", err)
		}
		if err := common.Unmarshal(encoded, &previous); err != nil {
			fail("decode audit outbox migration manifest: %v", err)
		}
		expectedStage := "first_verified"
		if phase == "upgrade-first" {
			expectedStage = "released_seeded"
		}
		if previous.Version != 1 || previous.Database != model.DB.Dialector.Name() || previous.Stage != expectedStage ||
			(previous.Table == nil && len(previous.Columns) != 0) ||
			(previous.Table != nil && (previous.Table.Table != table || len(previous.Table.Rows) == 0 || len(previous.Columns) != len(previous.Table.Columns))) ||
			(expectedStage == "first_verified" && previous.Table == nil) {
			fail("invalid audit outbox migration manifest identity or stage")
		}
	}
	var current *migrationTableSnapshot
	var metadata []requestErrorMonitorMigrationColumnSnapshot
	if model.DB.Migrator().HasTable(table) {
		snapshot := readMigrationTable(table)
		if (first || phase == "upgrade-first" && previous.Table == nil) && len(snapshot.Rows) == 0 {
			row := map[string]any{
				"event_id": "released-primary-outbox", "actor_user_id": 41, "actor_username": "migration-owner",
				"actor_role": 100, "created_at": int64(1_700_000_021),
				"category": "operation", "action": "channel.update", "auth_method": "session",
				"method": "PUT", "route": "/api/channel/", "status": 200, "success": true,
				"request_id": "released-primary-request", "content": "Outbox migration fixture", "params_json": "{}",
			}
			if err := model.DB.Table(table).Create(&row).Error; err != nil {
				fail("seed audit outbox migration obligation: %v", err)
			}
			snapshot = readMigrationTable(table)
		}
		current = &snapshot
		metadata = readMigrationColumnMetadata(model.DB, table)
		if !slices.ContainsFunc(snapshot.Indexes, func(index migrationIndexSnapshot) bool {
			return index.UniqueKnown && index.Unique && slices.Equal(index.Columns, []string{"event_id"})
		}) {
			fail("audit outbox event_id uniqueness is missing")
		}
		if phase != "seed" {
			for _, column := range []string{"latency_ms", "credential_masked", "actor_email"} {
				if !slices.Contains(snapshot.Columns, column) {
					fail("audit outbox startup did not add %s", column)
				}
				if !slices.ContainsFunc(metadata, func(candidate requestErrorMonitorMigrationColumnSnapshot) bool {
					return candidate.Name == column && candidate.NullableKnown && !candidate.Nullable
				}) {
					fail("audit outbox %s must be NOT NULL", column)
				}
				want := ""
				if column == "latency_ms" {
					want = "0"
				}
				for _, row := range snapshot.Rows {
					if value := row[column]; value == nil || *value != want {
						fail("audit outbox legacy obligation has incorrect %s", column)
					}
				}
			}
		}
		if previous.Table != nil {
			assertMigrationTable(*previous.Table, snapshot, 0)
			for _, column := range previous.Columns {
				if !slices.Contains(metadata, column) {
					fail("audit outbox changed released column metadata for %s", column.Name)
				}
			}
			if strings.HasSuffix(phase, "-second") &&
				(!reflect.DeepEqual(*previous.Table, snapshot) || !slices.Equal(previous.Columns, metadata)) {
				fail("second startup changed audit outbox rows, columns or indexes")
			}
		}
		assertMigrationConstraints(snapshot)
		if !reflect.DeepEqual(snapshot, readMigrationTable(table)) {
			fail("audit outbox constraint probes changed stored obligations or schema")
		}
	} else if phase != "seed" || previous.Table != nil {
		fail("audit outbox disappeared or current startup did not create it")
	}
	if phase == "seed" || strings.HasSuffix(phase, "-first") {
		stage := "first_verified"
		if phase == "seed" {
			stage = "released_seeded"
		}
		manifest := auditOutboxMigrationManifest{
			Version: 1, Database: model.DB.Dialector.Name(), Stage: stage, Table: current, Columns: metadata,
		}
		encoded, err := common.Marshal(manifest)
		if err != nil {
			fail("encode audit outbox migration manifest: %v", err)
		}
		if err := os.WriteFile(manifestPath+".tmp", encoded, 0o600); err != nil {
			fail("write audit outbox migration manifest: %v", err)
		}
		if err := os.Rename(manifestPath+".tmp", manifestPath); err != nil {
			fail("publish audit outbox migration manifest: %v", err)
		}
	}
	fmt.Printf("verified audit outbox phase=%s database=%s exists=%t additive_columns=%t rows_schema_indexes_and_constraints=true\n", phase, model.DB.Dialector.Name(), current != nil, phase != "seed")
}

// requestContentMigrationTable records physical values, not candidate-only Go
// types: the same probe must compile and seed the actual latest release.
type requestContentMigrationTable struct {
	Table   string                                       `json:"table"`
	Columns []requestErrorMonitorMigrationColumnSnapshot `json:"columns,omitempty"`
	Primary []string                                     `json:"primary,omitempty"`
	Indexes []string                                     `json:"indexes,omitempty"`
	Engine  string                                       `json:"engine,omitempty"`
	Sorting string                                       `json:"sorting,omitempty"`
	Parts   string                                       `json:"parts,omitempty"`
	CHCols  []string                                     `json:"clickhouse_columns,omitempty"`
	Rows    []map[string]*string                         `json:"rows"`
}

type requestContentMigrationManifest struct {
	Phase   string                         `json:"phase"`
	Primary string                         `json:"primary"`
	Log     string                         `json:"log"`
	Shared  bool                           `json:"shared"`
	Tables  []requestContentMigrationTable `json:"tables"`
}

type requestContentMigrationStore struct {
	db      *gorm.DB
	table   string
	primary []string
}

func verifyRequestContentMigration(phase string, shared bool, logTables []string) {
	path := os.Getenv("REDEMPTION_INDEX_MANIFEST") + ".request-content.json"
	initial := phase == "seed" || phase == "fresh-first"
	first := strings.HasSuffix(phase, "-first")
	previous := requestContentMigrationManifest{}
	if initial {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			fail("request-content initial phase requires a new manifest: %v", err)
		}
	} else {
		data, err := os.ReadFile(path)
		if err != nil {
			fail("read request-content migration manifest: %v", err)
		}
		if err := common.Unmarshal(data, &previous); err != nil {
			fail("decode request-content migration manifest: %v", err)
		}
		expected := "first_verified"
		if phase == "upgrade-first" {
			expected = "released_seeded"
		}
		if previous.Phase != expected || previous.Primary != model.DB.Dialector.Name() ||
			previous.Log != model.LOG_DB.Dialector.Name() || previous.Shared != shared || len(previous.Tables) < 3 {
			fail("invalid request-content migration phase or store identity")
		}
	}
	stores := []requestContentMigrationStore{
		{model.DB, "log_request_content_protections", []string{"ref"}},
		{model.LOG_DB, "log_request_details", []string{"ref"}},
		{model.LOG_DB, "logs", []string{"id"}},
		{model.DB, "log_request_sessions", []string{"session_id"}},
		{model.DB, "log_request_attempts", []string{"request_key"}},
		{model.DB, "log_request_response_refs", []string{"response_id", "user_id", "token_id"}},
		{model.DB, "log_request_pending_response_refs", []string{"ref"}},
		{model.DB, "log_request_review_cursors", []string{"session_id", "consumer"}},
		{model.DB, "log_request_raw_pendings", []string{"ref"}},
		{model.DB, "log_request_blob_maintenances", []string{"id"}},
		{model.DB, "log_request_blob_writers", []string{"token"}},
		{model.LOG_DB, "log_request_blobs", []string{"hash"}},
		{model.LOG_DB, "log_request_manifests", []string{"ref"}},
		{model.LOG_DB, "log_request_chunk_refs", []string{"ref", "hash", "seq"}},
	}
	for i, store := range stores {
		if !shared {
			if store.db == model.DB && slices.Contains(logTables, store.table) {
				fail("primary-only request-content table %s exists in LOG_DB", store.table)
			}
			if store.db == model.LOG_DB && store.table != "logs" && model.DB.Migrator().HasTable(store.table) {
				fail("log-only request-content table %s exists in primary DB", store.table)
			}
		}
		if !store.db.Migrator().HasTable(store.table) && (i < 3 || phase != "seed") {
			fail("request-content startup did not create %s", store.table)
		}
	}
	if initial {
		seedRequestContentLegacyMigration()
	}
	if phase == "seed" || first {
		// Startup must not manufacture turns, captures or claims. Missing
		// tables are allowed only in the actual old release, checked above.
		for _, store := range stores[3:] {
			if !store.db.Migrator().HasTable(store.table) {
				continue
			}
			var count int64
			if err := store.db.Table(store.table).Count(&count).Error; err != nil || count != 0 {
				fail("first request-content startup populated %s: count=%d error=%v", store.table, count, err)
			}
		}
	}
	current := requestContentMigrationManifest{Primary: model.DB.Dialector.Name(), Log: model.LOG_DB.Dialector.Name(), Shared: shared}
	for _, store := range stores {
		if !store.db.Migrator().HasTable(store.table) {
			continue // The actual released binary can predate every R10 table.
		}
		if phase != "seed" {
			assertRequestContentMigrationSchema(store)
		}
		current.Tables = append(current.Tables, readRequestContentMigrationTable(store))
	}
	if !initial {
		for _, old := range previous.Tables {
			at := slices.IndexFunc(current.Tables, func(row requestContentMigrationTable) bool { return row.Table == old.Table })
			if at < 0 {
				fail("request-content migration lost table %s", old.Table)
			}
			got := current.Tables[at]
			if first {
				if !slices.Equal(old.Primary, got.Primary) || old.Engine != got.Engine || old.Sorting != got.Sorting || old.Parts != got.Parts || !reflect.DeepEqual(old.Rows, projectRequestContentMigrationRows(got.Rows, old)) {
					fail("request-content upgrade changed old identity, engine or stored bytes in %s", old.Table)
				}
				for _, column := range old.Columns {
					if !slices.Contains(got.Columns, column) {
						fail("request-content upgrade changed released column metadata: %s.%s", old.Table, column.Name)
					}
				}
				for _, column := range old.CHCols {
					if !slices.Contains(got.CHCols, column) {
						fail("request-content upgrade changed released ClickHouse column: %s", old.Table)
					}
				}
				for _, index := range old.Indexes {
					if !slices.Contains(got.Indexes, index) {
						fail("request-content upgrade lost released index: %s", old.Table)
					}
				}
			} else if !reflect.DeepEqual(old, got) {
				fail("second request-content startup changed schema, indexes, rows or claims in %s", old.Table)
			}
		}
		if !first && len(previous.Tables) != len(current.Tables) {
			fail("second request-content startup changed the table inventory")
		}
	}
	verifyRequestContentLegacyMigration()
	if phase != "seed" {
		if !model.LOG_DB.Migrator().HasColumn("log_request_details", "body_sha256") {
			fail("request-content raw identities were not initialized")
		}
		if first {
			seedRequestContentRawMigration()
		}
		verifyRequestContentRawMigration()
		current.Tables = nil
		for _, store := range stores {
			snapshot := readRequestContentMigrationTable(store)
			assertRequestContentMigrationPrimary(store, snapshot)
			if !reflect.DeepEqual(snapshot, readRequestContentMigrationTable(store)) {
				fail("request-content constraint probe changed %s", store.table)
			}
			current.Tables = append(current.Tables, snapshot)
		}
	}
	if initial || first {
		current.Phase = "first_verified"
		if phase == "seed" {
			current.Phase = "released_seeded"
		}
		data, err := common.Marshal(current)
		if err != nil {
			fail("encode request-content migration manifest: %v", err)
		}
		if err := os.WriteFile(path+".tmp", data, 0o600); err != nil {
			fail("write request-content migration manifest: %v", err)
		}
		if err := os.Rename(path+".tmp", path); err != nil {
			fail("publish request-content migration manifest: %v", err)
		}
	}
	var logVersion string
	versionQuery := "SELECT version()"
	if model.LOG_DB.Dialector.Name() == "sqlite" {
		versionQuery = "SELECT sqlite_version()"
	}
	if err := model.LOG_DB.Raw(versionQuery).Scan(&logVersion).Error; err != nil {
		fail("read request-content log engine version: %v", err)
	}
	fmt.Printf("verified request-content phase=%s primary=%s log=%s log_version=%s shared=%t tables=%d legacy_plain_and_gzip=true surviving_links=true\n", phase, current.Primary, current.Log, logVersion, shared, len(current.Tables))
}

func assertRequestContentMigrationSchema(store requestContentMigrationStore) {
	required := map[string][]string{
		"log_request_content_protections":   {"ref", "request_id", "user_id", "created_at", "holder_id", "generation", "phase", "lease_until", "writer_id", "writer_until", "checked_at", "task_id", "task_platform"},
		"log_request_details":               {"ref", "request_id", "user_id", "submit_node_name", "created_at", "status", "captured_bytes", "truncated", "payload", "token_id", "session_id", "turn", "storage_version", "body_sha256"},
		"logs":                              {"id", "user_id", "token_id", "request_id", "created_at", "type", "other"},
		"log_request_sessions":              {"session_id", "user_id", "token_id", "turn_seq", "created_at", "updated_at"},
		"log_request_attempts":              {"request_key", "request_id", "user_id", "token_id", "session_id", "turn_seq", "created_at"},
		"log_request_response_refs":         {"response_id", "user_id", "token_id", "session_id", "turn_seq", "turn", "ref", "request_id", "created_at"},
		"log_request_pending_response_refs": {"ref", "request_id", "response_id", "user_id", "token_id", "created_at"},
		"log_request_review_cursors":        {"session_id", "consumer", "user_id", "token_id", "operation_id", "turn_seq", "turn", "message_index", "message_hash", "claim_token", "claim_until", "target_turn_seq", "target_turn", "target_message_index", "target_message_hash", "updated_at"},
		"log_request_raw_pendings":          {"ref", "request_id", "user_id", "token_id", "total_bytes", "body_sha256", "explicit_session_key", "previous_response_id", "created_at", "available_at"},
		"log_request_blob_maintenances":     {"id", "token", "lease_until"},
		"log_request_blob_writers":          {"token", "lease_until"},
		"log_request_blobs":                 {"hash", "codec", "raw_bytes", "stored_bytes", "created_at", "last_seen_at", "payload"},
		"log_request_manifests":             {"ref", "request_id", "user_id", "token_id", "session_id", "turn", "turn_seq", "body_sha256", "total_bytes", "stored_bytes", "status", "created_at", "segment_count", "prefix_digest", "literals", "items", "segments"},
		"log_request_chunk_refs":            {"ref", "hash", "seq"},
	}
	columns := required[store.table]
	if len(columns) == 0 {
		fail("request-content schema inventory is missing %s", store.table)
	}
	for _, column := range columns {
		if !store.db.Migrator().HasColumn(store.table, column) {
			fail("request-content schema is missing %s.%s", store.table, column)
		}
	}
	if store.db.Dialector.Name() == "clickhouse" {
		return // MergeTree order keys are inspected separately; they are not unique SQL indexes.
	}
	indexes, err := store.db.Migrator().GetIndexes(store.table)
	if err != nil {
		fail("read request-content indexes for %s: %v", store.table, err)
	}
	indexColumns := make(map[string]bool)
	for _, index := range indexes {
		indexColumns[strings.Join(index.Columns(), ",")] = true
	}
	for _, key := range map[string][][]string{
		"log_request_content_protections":   {{"phase"}, {"lease_until"}, {"checked_at"}},
		"log_request_details":               {{"request_id"}, {"created_at"}, {"session_id"}},
		"log_request_sessions":              {{"user_id"}, {"token_id"}},
		"log_request_attempts":              {{"session_id"}, {"created_at"}},
		"log_request_response_refs":         {{"session_id"}, {"request_id"}, {"created_at"}},
		"log_request_pending_response_refs": {{"request_id"}, {"user_id"}, {"created_at"}},
		"log_request_review_cursors":        {{"operation_id"}, {"claim_until"}},
		"log_request_raw_pendings":          {{"created_at"}, {"available_at"}},
		"log_request_blobs":                 {{"created_at"}, {"last_seen_at"}},
		"log_request_manifests":             {{"request_id"}, {"user_id"}, {"session_id"}, {"turn_seq"}, {"created_at"}, {"prefix_digest"}},
	}[store.table] {
		if !indexColumns[strings.Join(key, ",")] {
			fail("request-content table %s is missing index on %v", store.table, key)
		}
	}
}

func seedRequestContentLegacyMigration() {
	for i, compressed := range []bool{false, true} {
		payload := []byte(`{"messages":[{"role":"user","content":"` + strings.Repeat("legacy 你好 ", 600) + `"}]}`)
		ref := fmt.Sprintf("%032x", 0x710+i)
		requestID := fmt.Sprintf("request-content-migration-legacy-%d", i)
		stored := string(payload)
		if compressed {
			var buffer bytes.Buffer
			writer, err := gzip.NewWriterLevel(&buffer, gzip.BestSpeed)
			if err != nil {
				fail("create legacy gzip migration fixture: %v", err)
			}
			if _, err := writer.Write(payload); err != nil {
				fail("write legacy gzip migration fixture: %v", err)
			}
			if err := writer.Close(); err != nil {
				fail("close legacy gzip migration fixture: %v", err)
			}
			stored = "newapi-request-content:gzip:v1:" + base64.StdEncoding.EncodeToString(buffer.Bytes())
		}
		row := map[string]any{"ref": ref, "request_id": requestID, "user_id": 41, "submit_node_name": "migration-ingress",
			"created_at": int64(1700000300 + i), "status": "recorded", "captured_bytes": len(payload), "truncated": false, "payload": stored}
		createRequestContentMigrationRow(model.LOG_DB, "log_request_details", row)
		createRequestContentMigrationRow(model.DB, "log_request_content_protections", map[string]any{
			"ref": ref, "request_id": requestID, "user_id": 41, "created_at": int64(1700000300 + i),
			"generation": int64(7 + i), "phase": "ready", "lease_until": int64(0), "writer_until": int64(0)})
		createRequestContentMigrationLink(ref, requestID, 29)
	}
	for i, phase := range []string{"link_pending", "retired"} {
		createRequestContentMigrationRow(model.DB, "log_request_content_protections", map[string]any{
			"ref": fmt.Sprintf("%032x", 0x718+i), "request_id": fmt.Sprintf("request-content-migration-fence-%d", i),
			"user_id": 41, "created_at": int64(1700000310 + i), "holder_id": strings.Repeat("a", 32),
			"generation": int64(17 + i), "phase": phase, "lease_until": int64(4102444800),
			"writer_id": strings.Repeat("b", 32), "writer_until": int64(4102444800), "checked_at": int64(1700000312)})
	}
}

func createRequestContentMigrationRow(db *gorm.DB, table string, row map[string]any) {
	if err := db.Session(&gorm.Session{Logger: logger.Discard}).Table(table).Create(&row).Error; err != nil {
		fail("insert request-content migration row in %s: %v", table, err)
	}
}

func createRequestContentMigrationLink(ref, requestID string, tokenID int) {
	other, err := common.Marshal(map[string]any{"admin_info": map[string]any{"request_content": map[string]any{"ref": ref, "status": "recorded"}}})
	if err != nil {
		fail("encode migration request-content link: %v", err)
	}
	createRequestContentMigrationRow(model.LOG_DB, "logs", map[string]any{
		"user_id": 41, "token_id": tokenID, "request_id": requestID, "created_at": int64(1700000320),
		"type": model.LogTypeConsume, "other": string(other)})
}

func verifyRequestContentLegacyMigration() {
	for i, compressed := range []bool{false, true} {
		ref := fmt.Sprintf("%032x", 0x710+i)
		detail, err := model.GetLogRequestDetail(context.Background(), ref)
		if err != nil {
			fail("read surviving legacy request-content migration fixture: %v", err)
		}
		payload := `{"messages":[{"role":"user","content":"` + strings.Repeat("legacy 你好 ", 600) + `"}]}`
		if string(detail.Payload) != payload || detail.CapturedBytes != len(payload) || detail.Truncated || detail.RequestID != fmt.Sprintf("request-content-migration-legacy-%d", i) || detail.UserID != 41 {
			fail("legacy request-content migration changed authorized content or ownership")
		}
		var stored struct{ Payload string }
		if err := model.LOG_DB.Table("log_request_details").Select("payload").Where("ref = ?", ref).Take(&stored).Error; err != nil {
			fail("inspect stored legacy request-content envelope: %v", err)
		}
		if strings.HasPrefix(stored.Payload, "newapi-request-content:gzip:v1:") != compressed || !compressed && stored.Payload != payload {
			fail("request-content migration rewrote the legacy storage format")
		}
		for _, column := range []string{"token_id", "session_id", "turn", "storage_version", "body_sha256"} {
			if !model.LOG_DB.Migrator().HasColumn("log_request_details", column) {
				continue // The same verifier also executes in the old tag.
			}
			var value sql.NullString
			if err := model.LOG_DB.Table("log_request_details").Select(column).Where("ref = ?", ref).Row().Scan(&value); err != nil {
				fail("inspect migrated legacy detail identity: %v", err)
			}
			if value.Valid && value.String != "" && value.String != "0" {
				fail("legacy detail acquired an invented raw identity in %s", column)
			}
		}
	}
}

func seedRequestContentRawMigration() {
	body := `{"messages":[{"role":"user","content":"migration raw history"}]}`
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte(body)))
	blob := base64.StdEncoding.EncodeToString([]byte(body))
	items, err := common.Marshal([]map[string]any{{"k": "c", "h": digest, "n": len(body)}})
	if err != nil {
		fail("encode migration raw manifest: %v", err)
	}
	itemField := "newapi-request-items:v1:r:" + base64.StdEncoding.EncodeToString(items)
	literalField := "newapi-request-literals:v1:r:"
	createRequestContentMigrationRow(model.LOG_DB, "log_request_blobs", map[string]any{
		"hash": digest, "codec": "raw", "raw_bytes": int64(len(body)), "stored_bytes": int64(len(blob)),
		"created_at": int64(1700000400), "last_seen_at": int64(1700000401), "payload": blob})
	for i, tokenID := range []int{0, 29} {
		ref := fmt.Sprintf("%032x", 0x720+i)
		requestID := fmt.Sprintf("request-content-migration-raw-%d", tokenID)
		sessionID := fmt.Sprintf("%x", sha256.Sum256([]byte("migration-session:"+strconv.Itoa(tokenID))))
		operationID := fmt.Sprintf("%x", sha256.Sum256([]byte("migration-review:"+strconv.Itoa(tokenID))))
		createRequestContentMigrationRow(model.DB, "log_request_sessions", map[string]any{
			"session_id": sessionID, "user_id": 41, "token_id": tokenID, "turn_seq": int64(1), "created_at": int64(1700000400), "updated_at": int64(1700000401)})
		createRequestContentMigrationRow(model.DB, "log_request_attempts", map[string]any{
			"request_key": fmt.Sprintf("%x", sha256.Sum256([]byte("migration-attempt:"+requestID))), "request_id": requestID,
			"session_id": sessionID, "user_id": 41, "token_id": tokenID, "turn_seq": int64(1), "created_at": int64(1700000400)})
		createRequestContentMigrationRow(model.DB, "log_request_response_refs", map[string]any{
			"response_id": "migration-shared-response", "user_id": 41, "token_id": tokenID, "session_id": sessionID,
			"turn_seq": int64(1), "turn": 1, "ref": ref, "request_id": requestID, "created_at": int64(1700000400)})
		createRequestContentMigrationRow(model.DB, "log_request_pending_response_refs", map[string]any{
			"ref": ref, "request_id": requestID, "response_id": "migration-pending-response", "user_id": 41,
			"token_id": tokenID, "created_at": int64(1700000400)})
		until := int64(1700000400)
		if tokenID != 0 {
			until = 4102444800
		}
		createRequestContentMigrationRow(model.DB, "log_request_review_cursors", map[string]any{
			"session_id": sessionID, "consumer": "migration-review@1", "user_id": 41, "token_id": tokenID,
			"operation_id": operationID, "turn_seq": int64(0), "turn": 0, "message_index": -1, "message_hash": "",
			"claim_token": fmt.Sprintf("%032x", 0x730+i), "claim_until": until, "target_turn_seq": int64(1), "target_turn": 1,
			"target_message_index": 0, "target_message_hash": digest, "updated_at": int64(1700000400)})
		createRequestContentMigrationRow(model.LOG_DB, "log_request_manifests", map[string]any{
			"ref": ref, "request_id": requestID, "user_id": 41, "token_id": tokenID, "session_id": sessionID,
			"turn": 1, "turn_seq": int64(1), "body_sha256": digest, "total_bytes": int64(len(body)),
			"stored_bytes": int64(len(itemField) + len(literalField) + 2), "status": "recorded", "created_at": int64(1700000400),
			"segment_count": 0, "prefix_digest": "", "literals": literalField, "items": itemField, "segments": "[]"})
		createRequestContentMigrationRow(model.LOG_DB, "log_request_chunk_refs", map[string]any{"ref": ref, "hash": digest, "seq": 0})
		createRequestContentMigrationRow(model.LOG_DB, "log_request_details", map[string]any{
			"ref": ref, "request_id": requestID, "user_id": 41, "token_id": tokenID, "session_id": sessionID, "turn": 1,
			"submit_node_name": "migration-ingress", "created_at": int64(1700000400), "status": "recorded", "captured_bytes": len(body),
			"truncated": false, "storage_version": 2, "body_sha256": digest, "payload": ""})
		createRequestContentMigrationRow(model.DB, "log_request_content_protections", map[string]any{
			"ref": ref, "request_id": requestID, "user_id": 41, "created_at": int64(1700000400), "phase": "ready"})
		createRequestContentMigrationLink(ref, requestID, tokenID)
	}
	createRequestContentMigrationRow(model.DB, "log_request_raw_pendings", map[string]any{
		"ref": fmt.Sprintf("%032x", 0x72f), "request_id": "request-content-migration-dropped", "user_id": 41, "token_id": 29,
		"total_bytes": int64(len(body)), "body_sha256": digest, "explicit_session_key": "migration-session", "previous_response_id": "migration-response",
		"created_at": int64(1700000400), "available_at": int64(4102444800)})
	createRequestContentMigrationRow(model.DB, "log_request_blob_maintenances", map[string]any{"id": 1, "token": strings.Repeat("c", 32), "lease_until": int64(4102444800)})
	createRequestContentMigrationRow(model.DB, "log_request_blob_writers", map[string]any{"token": strings.Repeat("d", 32), "lease_until": int64(4102444800)})
}

func verifyRequestContentRawMigration() {
	body := `{"messages":[{"role":"user","content":"migration raw history"}]}`
	for i := range 2 {
		detail, err := model.GetLogRequestDetail(context.Background(), fmt.Sprintf("%032x", 0x720+i))
		if err != nil || detail == nil || string(detail.Payload) != body {
			fail("request-content raw manifest no longer reconstructs through its surviving link: %v", err)
		}
	}
}

func readRequestContentMigrationTable(store requestContentMigrationStore) requestContentMigrationTable {
	db, table := store.db, store.table
	result := requestContentMigrationTable{Table: table}
	if db.Dialector.Name() == "clickhouse" {
		var definition struct{ Engine, SortingKey, PartitionKey string }
		if err := db.Raw("SELECT engine, sorting_key, partition_key FROM system.tables WHERE database = currentDatabase() AND name = ?", table).Scan(&definition).Error; err != nil {
			fail("inspect ClickHouse request-content engine: %v", err)
		}
		result.Engine, result.Sorting, result.Parts = definition.Engine, definition.SortingKey, definition.PartitionKey
		var columns []struct{ Name, Type, DefaultKind, DefaultExpression string }
		if err := db.Raw("SELECT name, type, default_kind, default_expression FROM system.columns WHERE database = currentDatabase() AND table = ? ORDER BY name", table).Scan(&columns).Error; err != nil {
			fail("inspect ClickHouse request-content columns: %v", err)
		}
		for _, column := range columns {
			result.CHCols = append(result.CHCols, fmt.Sprintf("%s|%s|%s|%s", column.Name, column.Type, column.DefaultKind, column.DefaultExpression))
		}
		wantEngine := "MergeTree"
		if table == "log_request_blobs" || table == "log_request_manifests" {
			wantEngine = "ReplacingMergeTree"
		}
		if result.Engine != wantEngine {
			fail("unexpected ClickHouse request-content engine in %s: %s", table, result.Engine)
		}
		wantSorting := map[string]string{"logs": "created_at,request_id", "log_request_details": "created_at,ref",
			"log_request_blobs": "hash", "log_request_manifests": "ref", "log_request_chunk_refs": "ref,seq"}[table]
		if strings.Trim(strings.ReplaceAll(result.Sorting, " ", ""), "()") != wantSorting {
			fail("unexpected ClickHouse request-content ordering key in %s: %s", table, result.Sorting)
		}
	} else {
		result.Primary = readMigrationPrimaryKey(db, table)
		if !slices.Equal(result.Primary, store.primary) {
			fail("request-content primary key changed in %s: got %v want %v", table, result.Primary, store.primary)
		}
		columns, err := db.Migrator().ColumnTypes(table)
		if err != nil {
			fail("inspect request-content column metadata: %v", err)
		}
		for _, column := range columns {
			kind, kindKnown := column.ColumnType()
			length, lengthKnown := column.Length()
			nullable, nullableKnown := column.Nullable()
			defaultValue, defaultKnown := column.DefaultValue()
			auto, autoKnown := column.AutoIncrement()
			if column.Name() == "seq" && table == "log_request_chunk_refs" && autoKnown && auto {
				fail("chunk seq must preserve explicit zero, not auto-increment")
			}
			if slices.Contains([]string{"payload", "literals", "items", "segments"}, column.Name()) {
				want := "text"
				if db.Dialector.Name() == "mysql" {
					want = "longtext"
				}
				if !strings.EqualFold(column.DatabaseTypeName(), want) {
					fail("request-content storage column %s.%s must be %s", table, column.Name(), want)
				}
			}
			result.Columns = append(result.Columns, requestErrorMonitorMigrationColumnSnapshot{Name: column.Name(), DatabaseType: column.DatabaseTypeName(),
				ColumnType: kind, ColumnTypeKnown: kindKnown, Length: length, LengthKnown: lengthKnown, Nullable: nullable, NullableKnown: nullableKnown,
				DefaultValue: defaultValue, DefaultKnown: defaultKnown, AutoIncrement: auto, AutoIncrementKnown: autoKnown})
		}
		slices.SortFunc(result.Columns, func(a, b requestErrorMonitorMigrationColumnSnapshot) int { return strings.Compare(a.Name, b.Name) })
		for _, index := range readMigrationIndexes(db, table) {
			result.Indexes = append(result.Indexes, index.signature())
		}
		slices.Sort(result.Indexes)
	}
	query := db.Session(&gorm.Session{Logger: logger.Discard}).Table(table)
	if table == "logs" {
		query = query.Where("request_id LIKE ?", "request-content-migration-%")
	}
	for _, column := range store.primary {
		query = query.Order(column)
	}
	if table == "logs" {
		// ClickHouse legacy log ids are all zero; the request id is the
		// deterministic tie-breaker across independent startup processes.
		query = query.Order("request_id")
	}
	rows, err := query.Rows()
	if err != nil {
		fail("read request-content migration rows in %s: %v", table, err)
	}
	defer rows.Close()
	names, err := rows.Columns()
	if err != nil {
		fail("read request-content migration row columns: %v", err)
	}
	for rows.Next() {
		values := make([]sql.NullString, len(names))
		targets := make([]any, len(names))
		for i := range values {
			targets[i] = &values[i]
		}
		if err := rows.Scan(targets...); err != nil {
			fail("scan request-content migration row: %v", err)
		}
		row := make(map[string]*string, len(names))
		for i, value := range values {
			if value.Valid {
				row[names[i]] = &value.String
			} else {
				row[names[i]] = nil
			}
		}
		result.Rows = append(result.Rows, row)
	}
	if err := rows.Err(); err != nil {
		fail("finish request-content migration rows: %v", err)
	}
	return result
}

func projectRequestContentMigrationRows(rows []map[string]*string, old requestContentMigrationTable) []map[string]*string {
	var result []map[string]*string
	for _, row := range rows {
		projected := make(map[string]*string)
		for _, column := range old.Columns {
			projected[column.Name] = row[column.Name]
		}
		for _, column := range old.CHCols {
			name, _, _ := strings.Cut(column, "|")
			projected[name] = row[name]
		}
		result = append(result, projected)
	}
	return result
}

func assertRequestContentMigrationPrimary(store requestContentMigrationStore, snapshot requestContentMigrationTable) {
	if store.db.Dialector.Name() == "clickhouse" {
		return // MergeTree ordering is not a SQL uniqueness guarantee.
	}
	if len(snapshot.Rows) == 0 {
		fail("request-content constraint fixture is empty in %s", store.table)
	}
	duplicate := make(map[string]any, len(snapshot.Rows[0]))
	for name, value := range snapshot.Rows[0] {
		if value == nil {
			duplicate[name] = nil
		} else {
			duplicate[name] = *value
		}
	}
	err := store.db.Session(&gorm.Session{Logger: logger.Discard}).Transaction(func(tx *gorm.DB) error {
		if err := tx.Table(store.table).Create(&duplicate).Error; err != nil {
			return err
		}
		return errors.New("request-content duplicate accepted")
	})
	var mysqlError *mysql.MySQLError
	var sqlState interface{ SQLState() string }
	var sqliteCode interface{ Code() int }
	if !(errors.Is(err, gorm.ErrDuplicatedKey) || errors.As(err, &mysqlError) && mysqlError.Number == 1062 ||
		errors.As(err, &sqlState) && sqlState.SQLState() == "23505" ||
		errors.As(err, &sqliteCode) && (sqliteCode.Code() == 1555 || sqliteCode.Code() == 2067)) {
		fail("request-content duplicate primary identity was not rejected in %s: %v", store.table, err)
	}
}

// This physical-table probe also runs in the actual release, without requiring
// the Responses producer model to exist in that checkout.
func verifyResponsesAffinityMigration(phase string, shared bool, logTables []string) {
	const table = "channel_affinity_bindings"
	path := os.Getenv("REDEMPTION_INDEX_MANIFEST")
	if path == "" {
		fail("REDEMPTION_INDEX_MANIFEST is required")
	}
	path += ".responses-affinity.json"
	initial := phase == "seed" || phase == "fresh-first"
	first := strings.HasSuffix(phase, "-first")
	previous := responsesAffinityMigrationManifest{}
	if initial {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			fail("Responses affinity first phase requires a new manifest: %v", err)
		}
	} else {
		data, err := os.ReadFile(path)
		if err != nil {
			fail("read Responses affinity migration manifest: %v", err)
		}
		if err := common.Unmarshal(data, &previous); err != nil {
			fail("decode Responses affinity migration manifest: %v", err)
		}
		stage := "first_verified"
		if phase == "upgrade-first" {
			stage = "released_seeded"
		}
		if previous.Version != 1 || previous.Database != string(common.MainDatabaseType()) || previous.Stage != stage ||
			(stage == "first_verified" && previous.Table == nil) || (previous.Table == nil && len(previous.Columns) != 0) {
			fail("invalid Responses affinity migration manifest identity or stage")
		}
	}
	if !shared && slices.Contains(logTables, table) {
		fail("primary-only Responses affinity table was created in LOG_DB")
	}
	current := responsesAffinityMigrationManifest{Version: 1, Database: string(common.MainDatabaseType()), Stage: "first_verified"}
	if phase == "seed" {
		current.Stage = "released_seeded"
	}
	exists := model.DB.Migrator().HasTable(table)
	if !exists && phase != "seed" {
		fail("Responses encrypted resume startup did not create channel_affinity_bindings")
	}
	if exists {
		snapshot := readMigrationTable(table, "scope_key")
		columns := readRequestErrorMonitorMigrationColumns(table)
		if !slices.Equal(snapshot.Columns, []string{"channel_id", "expires_at", "key_entry_id", "key_fingerprint", "scope_key"}) ||
			!slices.Equal(readPrimaryKey(table), []string{"scope_key"}) {
			fail("Responses affinity must retain its exact producer fields and scope primary identity")
		}
		if !slices.ContainsFunc(snapshot.Indexes, func(index migrationIndexSnapshot) bool {
			return index.UniqueKnown && !index.Unique && slices.Equal(index.Columns, []string{"expires_at"})
		}) {
			fail("Responses affinity expiry lookup index is missing")
		}
		for _, column := range columns {
			if column.Name != "scope_key" && (!column.NullableKnown || column.Nullable) {
				fail("Responses affinity producer field %s must be NOT NULL", column.Name)
			}
			if column.AutoIncrementKnown && column.AutoIncrement {
				fail("Responses affinity must not generate or replace producer identities")
			}
		}
		if previous.Table != nil {
			if !reflect.DeepEqual(*previous.Table, snapshot) || !slices.Equal(previous.Columns, columns) {
				fail("startup changed Responses producer rows, column metadata, primary key or indexes")
			}
		} else {
			if len(snapshot.Rows) != 0 {
				fail("first Responses affinity startup invented a conversation producer")
			}
			// Large stable allocation IDs and both live/expired TTLs survive a
			// real second startup. These are digests, never sessions or secrets.
			for i, expiry := range []int64{4_102_444_800, 1_700_000_000} {
				row := map[string]any{"scope_key": strings.Repeat(strconv.Itoa(i+1), 64), "channel_id": int64(17 + i),
					"key_entry_id": int64(9_007_199_254_740_993 + i), "key_fingerprint": strings.Repeat(strconv.Itoa(i+3), 32), "expires_at": expiry}
				if err := model.DB.Table(table).Create(&row).Error; err != nil {
					fail("seed Responses producer migration row: %v", err)
				}
			}
			snapshot = readMigrationTable(table, "scope_key")
			if len(snapshot.Rows) != 2 {
				fail("Responses producer fixture lost a live or expired scope")
			}
			for i, row := range snapshot.Rows {
				if row["scope_key"] == nil || *row["scope_key"] != strings.Repeat(strconv.Itoa(i+1), 64) ||
					row["key_entry_id"] == nil || *row["key_entry_id"] != strconv.FormatInt(int64(9_007_199_254_740_993+i), 10) {
					fail("Responses producer scope or 64-bit allocation identity changed on insert")
				}
			}
		}
		assertMigrationConstraints(snapshot)
		// Multiple sessions can share one producer. No accidental uniqueness
		// constraint may bind an allocation to only one conversation.
		rollback := errors.New("rollback distinct Responses scope probe")
		row := map[string]any{}
		for name, value := range snapshot.Rows[0] {
			if value == nil {
				fail("Responses producer fixture contains NULL")
			}
			row[name] = *value
		}
		row["scope_key"] = strings.Repeat("9", 64)
		if err := model.DB.Transaction(func(tx *gorm.DB) error {
			if err := tx.Table(table).Create(&row).Error; err != nil {
				return err
			}
			return rollback
		}); !errors.Is(err, rollback) {
			fail("distinct Responses sessions cannot share a producer: %v", err)
		}
		if !reflect.DeepEqual(snapshot, readMigrationTable(table, "scope_key")) || !slices.Equal(columns, readRequestErrorMonitorMigrationColumns(table)) {
			fail("Responses affinity constraint probes changed schema or producer rows")
		}
		current.Table, current.Columns = &snapshot, columns
	}
	if initial || first {
		data, err := common.Marshal(current)
		if err != nil {
			fail("encode Responses affinity migration manifest: %v", err)
		}
		if err := os.WriteFile(path+".tmp", data, 0o600); err != nil {
			fail("write Responses affinity migration manifest: %v", err)
		}
		if err := os.Rename(path+".tmp", path); err != nil {
			fail("publish Responses affinity migration manifest: %v", err)
		}
	}
	fmt.Printf("verified Responses affinity migration phase=%s table_present=%t primary_only=%t producer_rows_schema_indexes_preserved=true\n", phase, exists, !shared)
}

// Use physical tables so this same probe compiles against releases predating
// durable capacity policies. The seeded boot state must survive both startups.
func verifyChannelCapacityMigration(phase string, shared bool, logTables []string) {
	manifestPath := os.Getenv("REDEMPTION_INDEX_MANIFEST") + ".channel-capacity.json"
	var previous []migrationTableSnapshot
	if phase != "seed" && phase != "fresh-first" {
		encoded, err := os.ReadFile(manifestPath)
		if err != nil {
			fail("read channel capacity migration manifest: %v", err)
		}
		if err := common.Unmarshal(encoded, &previous); err != nil {
			fail("decode channel capacity migration manifest: %v", err)
		}
	}
	tables := []string{"channel_capacity_policies", "channel_capacity_participants"}
	policyExists := model.DB.Migrator().HasTable(tables[0])
	participantExists := model.DB.Migrator().HasTable(tables[1])
	if policyExists != participantExists || phase != "seed" && !policyExists {
		fail("channel capacity startup must create both primary tables")
	}
	current := make([]migrationTableSnapshot, 0, len(tables))
	for i, table := range tables {
		if !shared && slices.Contains(logTables, table) {
			fail("primary-only channel capacity table %s was created in LOG_DB", table)
		}
		if !policyExists {
			continue
		}
		primary := []string{"channel_id"}
		required := []string{"channel_id", "generation", "fingerprint", "pending_fingerprint"}
		if i == 1 {
			primary = []string{"boot_id", "channel_id"}
			required = []string{"channel_id", "boot_id", "active", "retired"}
		}
		snapshot := readMigrationTable(table, primary...)
		if !slices.Equal(snapshot.PrimaryKeys, primary) {
			fail("channel capacity table %s changed primary identity: %v", table, snapshot.PrimaryKeys)
		}
		for _, column := range required {
			if !slices.Contains(snapshot.Columns, column) {
				fail("channel capacity table %s is missing %s", table, column)
			}
		}
		if len(previous) == 0 {
			if len(snapshot.Rows) != 0 {
				fail("first channel capacity startup must not invent active boots or policy rows")
			}
			// No foreign key is imposed: a retained retired boot can outlive its
			// channel. Preserve this durable fence and a distinct active epoch.
			rows := []map[string]any{{"channel_id": 2000000001, "generation": 7, "fingerprint": strings.Repeat("a", 64), "pending_fingerprint": strings.Repeat("b", 64)}}
			if i == 1 {
				rows = []map[string]any{
					{"channel_id": 2000000001, "boot_id": "11111111-1111-4111-8111-111111111111", "active": true, "retired": false},
					{"channel_id": 2000000001, "boot_id": "22222222-2222-4222-8222-222222222222", "active": false, "retired": true},
				}
			}
			for _, row := range rows {
				if err := model.DB.Table(table).Create(&row).Error; err != nil {
					fail("seed durable channel capacity state: %v", err)
				}
			}
			snapshot = readMigrationTable(table, primary...)
		} else {
			if len(previous) != len(tables) || previous[i].Table != table {
				fail("incomplete channel capacity migration manifest")
			}
			if !slices.Equal(previous[i].Columns, snapshot.Columns) || !reflect.DeepEqual(previous[i].Indexes, snapshot.Indexes) {
				fail("channel capacity schema changed across startup: %s", table)
			}
			assertMigrationTable(previous[i], snapshot, 0)
		}
		assertMigrationConstraints(snapshot)
		assertMigrationTable(snapshot, readMigrationTable(table, primary...), 0)
		current = append(current, snapshot)
	}
	encoded, err := common.Marshal(current)
	if err != nil {
		fail("encode channel capacity migration manifest: %v", err)
	}
	if err := os.WriteFile(manifestPath, encoded, 0600); err != nil {
		fail("write channel capacity migration manifest: %v", err)
	}
	fmt.Printf("verified durable channel capacity migration phase=%s tables=%d active_and_retired_preserved=%t\n", phase, len(current), len(current) == 2)
}

// The same probe runs in the actual latest release. Maps/physical columns
// deliberately avoid every newly added Go field so that checkout still builds.
func verifySubscriptionCodeMigration(phase string, shared bool, logTables []string) {
	path := os.Getenv("REDEMPTION_INDEX_MANIFEST") + ".subscription-codes.json"
	previous := subscriptionCodeMigrationManifest{}
	first := strings.HasSuffix(phase, "-first")
	initial := phase == "seed" || phase == "fresh-first"
	if !initial {
		data, err := os.ReadFile(path)
		if err != nil {
			fail("read subscription code migration manifest: %v", err)
		}
		if err := common.Unmarshal(data, &previous); err != nil {
			fail("decode subscription code migration manifest: %v", err)
		}
		expected := "first_verified"
		if phase == "upgrade-first" {
			expected = "released_seeded"
		}
		if previous.Database != string(common.MainDatabaseType()) || previous.Stage != expected || len(previous.Tables) != 2 {
			fail("invalid subscription code migration manifest identity or phase")
		}
	} else {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			fail("subscription code first phase requires a new manifest: %v", err)
		}
		// Use only fields present before this feature, including a real plan
		// whose pre-existing balance policy and duration must survive startup.
		plan := map[string]any{"title": "migration-legacy-plan", "subtitle": "retained plan", "price_amount": 2.5, "currency": "USD", "duration_unit": "day", "duration_value": 7, "enabled": true, "allow_balance_pay": true, "max_purchase_per_user": 2, "total_amount": int64(5000), "upgrade_group": "vip", "quota_reset_period": "daily", "created_at": int64(1700000000), "updated_at": int64(1700000000)}
		if err := model.DB.Table("subscription_plans").Create(&plan).Error; err != nil {
			fail("seed legacy subscription plan: %v", err)
		}
		if phase == "fresh-first" {
			row := map[string]any{"user_id": 41, "key": strings.Repeat("3", 32), "name": "migration-quota-code", "status": 1, "quota": 275, "created_time": int64(1700000001)}
			if err := model.DB.Table("redemptions").Create(&row).Error; err != nil {
				fail("seed fresh quota compatibility row: %v", err)
			}
		}
	}
	current := subscriptionCodeMigrationManifest{Database: string(common.MainDatabaseType()), Stage: "first_verified", Columns: map[string][]requestErrorMonitorMigrationColumnSnapshot{}}
	for i, table := range []string{"redemptions", "subscription_plans"} {
		if !shared && slices.Contains(logTables, table) {
			fail("primary-only subscription code table %s exists in LOG_DB", table)
		}
		snapshot := readMigrationTable(table)
		columns := readRequestErrorMonitorMigrationColumns(table)
		if !initial {
			assertMigrationTable(previous.Tables[i], snapshot, 0)
			for _, old := range previous.Columns[table] {
				if !slices.Contains(columns, old) {
					fail("subscription code migration changed existing column metadata: %s.%s", table, old.Name)
				}
			}
			if !first && (!reflect.DeepEqual(previous.Tables[i], snapshot) || !slices.Equal(previous.Columns[table], columns)) {
				fail("second startup changed subscription code rows, schema, defaults or indexes in %s", table)
			}
		}
		if phase != "seed" {
			required := []string{"redeem_only"}
			if table == "redemptions" {
				required = []string{"kind", "subscription_plan_id"}
			}
			for _, column := range required {
				if !slices.Contains(snapshot.Columns, column) {
					fail("subscription code migration is missing %s.%s", table, column)
				}
			}
			for _, row := range snapshot.Rows {
				if table == "redemptions" {
					kind := row["kind"]
					legacyDefault := phase == "fresh-first" || phase == "upgrade-first" && !slices.Contains(previous.Tables[i].Columns, "kind")
					if legacyDefault && kind != nil && *kind != "" && *kind != "quota" {
						fail("a pre-feature redemption stopped being a quota code")
					}
					if kind != nil && *kind != "" && *kind != "quota" && *kind != "subscription" {
						fail("invalid migrated redemption kind")
					}
					if kind == nil || *kind == "" || *kind == "quota" {
						if plan := row["subscription_plan_id"]; plan != nil && *plan != "0" {
							fail("legacy quota code acquired a plan")
						}
					}
				} else if row["title"] != nil && *row["title"] == "migration-legacy-plan" {
					if value := row["redeem_only"]; value != nil && *value != "0" && *value != "false" {
						fail("legacy plan stopped allowing ordinary purchasing")
					}
				}
			}
		}
		assertMigrationConstraints(snapshot)
		current.Tables = append(current.Tables, snapshot)
		current.Columns[table] = columns
	}
	if first {
		// Exercise new values after the first startup. Their retention and full
		// physical metadata are checked by the second real InitDB/InitLogDB.
		var planID int
		if err := model.DB.Table("subscription_plans").Select("id").Where("title = ?", "migration-legacy-plan").Scan(&planID).Error; err != nil || planID <= 0 {
			fail("read legacy subscription plan identity: %v", err)
		}
		plan := map[string]any{"title": "migration-code-only-plan", "price_amount": 3, "currency": "USD", "duration_unit": "day", "duration_value": 7, "enabled": true, "redeem_only": true, "total_amount": int64(9000)}
		if err := model.DB.Table("subscription_plans").Create(&plan).Error; err != nil {
			fail("seed code-only subscription policy: %v", err)
		}
		if err := model.DB.Table("subscription_plans").Select("id").Where("title = ?", "migration-code-only-plan").Scan(&planID).Error; err != nil || planID <= 0 {
			fail("read code-only subscription plan identity: %v", err)
		}
		row := map[string]any{"user_id": 41, "key": strings.Repeat("4", 32), "name": "migration-subscription", "status": 1, "quota": 0, "kind": "subscription", "subscription_plan_id": planID, "created_time": int64(1700000002)}
		if err := model.DB.Table("redemptions").Create(&row).Error; err != nil {
			fail("seed subscription code: %v", err)
		}
		for i, table := range []string{"redemptions", "subscription_plans"} {
			current.Tables[i] = readMigrationTable(table)
			assertMigrationConstraints(current.Tables[i])
		}
		var stored struct {
			Kind               string
			SubscriptionPlanId int
			Quota              int
		}
		if err := model.DB.Table("redemptions").Where(map[string]any{"key": strings.Repeat("4", 32)}).Take(&stored).Error; err != nil {
			fail("read new subscription code: %v", err)
		}
		if stored.Kind != "subscription" || stored.SubscriptionPlanId != planID || stored.Quota != 0 {
			fail("subscription code fields did not persist exactly")
		}
		var policy struct{ RedeemOnly bool }
		if err := model.DB.Table("subscription_plans").Where("id = ?", planID).Take(&policy).Error; err != nil || !policy.RedeemOnly {
			fail("code-only policy did not persist: %v", err)
		}
		if kind := current.Tables[0].Rows[len(current.Tables[0].Rows)-1]["kind"]; kind == nil || *kind != "subscription" {
			fail("subscription code kind did not survive the first startup write")
		}
	}
	if phase == "seed" {
		current.Stage = "released_seeded"
	}
	if initial || first {
		data, err := common.Marshal(current)
		if err != nil {
			fail("encode subscription code migration manifest: %v", err)
		}
		if err := os.WriteFile(path, data, 0o600); err != nil {
			fail("write subscription code migration manifest: %v", err)
		}
	}
	fmt.Printf("verified subscription codes phase=%s additive_schema=true legacy_quota=true ordinary_purchase_default=true rows_indexes_constraints_preserved=true primary_only=%t\n", phase, !shared)
}

// Maps and physical table names keep this probe buildable in the released
// checkout, including releases that predate the compact monitoring models.
func verifyRequestErrorMonitorMigration(phase string, shared bool, logTables []string) {
	manifestPath := os.Getenv("REDEMPTION_INDEX_MANIFEST")
	if manifestPath == "" {
		fail("REDEMPTION_INDEX_MANIFEST is required")
	}
	manifestPath += ".request-error-monitor.json"
	previous := requestErrorMonitorMigrationManifest{}
	encoded, err := os.ReadFile(manifestPath)
	if phase == "seed" || phase == "fresh-first" {
		if !os.IsNotExist(err) {
			fail("request error monitor first phase requires a new manifest: %v", err)
		}
	} else {
		if err != nil {
			fail("read request error monitor migration manifest: %v", err)
		}
		if err := common.Unmarshal(encoded, &previous); err != nil {
			fail("decode request error monitor migration manifest: %v", err)
		}
		expectedStage := "first_verified"
		if phase == "upgrade-first" {
			expectedStage = "released_seeded"
		}
		if previous.Version != 2 || previous.Database != string(common.MainDatabaseType()) || previous.Stage != expectedStage ||
			(len(previous.Tables) != 0 && len(previous.Tables) != 2) || (expectedStage == "first_verified" && len(previous.Tables) != 2) ||
			len(previous.ColumnMetadata) != len(previous.Tables) {
			fail("invalid request error monitor migration manifest identity or stage")
		}
	}
	tables := []string{"request_error_monitor_occurrences", "request_error_monitor_states"}
	occurrencesExist := model.DB.Migrator().HasTable(tables[0])
	stateExists := model.DB.Migrator().HasTable(tables[1])
	if occurrencesExist != stateExists || (phase != "seed" && !occurrencesExist) {
		fail("request error monitor startup must create both primary tables")
	}
	current := make([]migrationTableSnapshot, 0, len(tables))
	columnMetadata := make(map[string][]requestErrorMonitorMigrationColumnSnapshot, len(tables))
	for _, table := range tables {
		if !shared && slices.Contains(logTables, table) {
			fail("primary-only request error monitor table %s was created in LOG_DB", table)
		}
		if !occurrencesExist {
			continue // The actual release may predate the monitor entirely.
		}
		snapshot := readMigrationTable(table)
		columnMetadata[table] = readRequestErrorMonitorMigrationColumns(table)
		if !slices.Equal(readPrimaryKey(table), []string{"id"}) {
			fail("request error monitor table %s must have only its id primary key", table)
		}
		required := []string{"id", "retained_count", "discarded_total", "discarded_total_saturated", "truncated_until", "coverage_started_at"}
		if table == tables[0] {
			required = []string{"id", "occurrence_key", "fingerprint", "occurred_at", "category", "status_code", "code", "protocol", "phase", "request_id", "channel_id", "model_name", "retry_index", "attempt_sequence"}
			for _, columns := range [][]string{{"occurrence_key"}, {"occurred_at"}, {"fingerprint", "occurred_at"}} {
				if !slices.ContainsFunc(snapshot.Indexes, func(index migrationIndexSnapshot) bool {
					return slices.Equal(index.Columns, columns) &&
						(columns[0] != "occurrence_key" || index.UniqueKnown && index.Unique)
				}) {
					fail("request error monitor occurrence index is missing or changed: %v", columns)
				}
			}
		}
		for _, column := range required {
			if !slices.Contains(snapshot.Columns, column) {
				fail("request error monitor table %s is missing column %s", table, column)
			}
		}
		current = append(current, snapshot)
	}
	first := strings.HasSuffix(phase, "-first")
	if occurrencesExist && (phase == "seed" || first && len(previous.Tables) == 0) {
		if len(current[0].Rows) != 0 || len(current[1].Rows) != 1 {
			fail("new request error monitor requires no occurrences and exactly one singleton")
		}
		state := current[1].Rows[0]
		for _, column := range []string{"id", "retained_count", "discarded_total", "truncated_until"} {
			want := "0"
			if column == "id" {
				want = "1"
			}
			if state[column] == nil || *state[column] != want {
				fail("new request error monitor singleton has incorrect %s", column)
			}
		}
		if state["discarded_total_saturated"] == nil || state["coverage_started_at"] == nil {
			fail("new request error monitor singleton is missing coverage or saturation state")
		}
		saturated, saturationErr := strconv.ParseBool(*state["discarded_total_saturated"])
		coverage, coverageErr := strconv.ParseInt(*state["coverage_started_at"], 10, 64)
		if saturationErr != nil || saturated || coverageErr != nil || coverage <= 0 {
			fail("new request error monitor singleton has invalid initial coverage or saturation")
		}
		occurrence := map[string]any{
			"occurrence_key": strings.Repeat("a", 64), "fingerprint": strings.Repeat("b", 64),
			"occurred_at": common.GetTimestamp(), "category": "upstream", "status_code": 503,
			"code": "upstream", "protocol": "openai", "phase": "attempt", "request_id": "mon-" + strings.Repeat("c", 32),
			"channel_id": 17, "model_name": "migration-model", "retry_index": 2, "attempt_sequence": 3,
		}
		row := maps.Clone(occurrence)
		if err := model.DB.Table(tables[0]).Create(&row).Error; err != nil {
			fail("seed compact request error monitor occurrence: %v", err)
		}
		counters := map[string]any{
			"retained_count": int64(1), "discarded_total": int64(1<<53 - 1),
			"discarded_total_saturated": true, "truncated_until": int64(4_102_444_800),
			// A fixed past value exposes resets even when startups share a second.
			"coverage_started_at": int64(1_700_000_000),
		}
		result := model.DB.Table(tables[1]).Where("id = ?", 1).Updates(counters)
		if result.Error != nil || result.RowsAffected != 1 {
			fail("seed compact request error monitor counters: affected=%d error=%v", result.RowsAffected, result.Error)
		}
		for i, values := range []map[string]any{occurrence, counters} {
			current[i] = readMigrationTable(tables[i])
			if len(current[i].Rows) != 1 {
				fail("request error monitor fixture requires exactly one row in %s", tables[i])
			}
			stored := current[i].Rows[0]
			if stored["id"] == nil {
				fail("request error monitor fixture has no id in %s", tables[i])
			}
			id, err := strconv.ParseInt(*stored["id"], 10, 64)
			if err != nil || id <= 0 || i == 1 && id != 1 {
				fail("request error monitor fixture has an invalid id in %s", tables[i])
			}
			for column, want := range values {
				if stored[column] == nil {
					fail("request error monitor fixture has NULL in %s.%s", tables[i], column)
				}
				got := *stored[column]
				if _, boolean := want.(bool); boolean {
					parsed, err := strconv.ParseBool(got)
					if err != nil {
						fail("request error monitor fixture has an invalid boolean in %s.%s", tables[i], column)
					}
					got = strconv.FormatBool(parsed)
				}
				if got != fmt.Sprint(want) {
					fail("request error monitor fixture value changed in %s.%s", tables[i], column)
				}
			}
		}
	} else if len(previous.Tables) == 2 {
		for i, expected := range previous.Tables {
			expectedMetadata, found := previous.ColumnMetadata[expected.Table]
			if !found || len(expectedMetadata) != len(expected.Columns) {
				fail("request error monitor manifest lacks column metadata for %s", expected.Table)
			}
			if first {
				// Preserve every released column's metadata. New columns may be
				// additive, just as in the unchanged generic table comparison.
				for _, column := range expectedMetadata {
					if !slices.Contains(columnMetadata[expected.Table], column) {
						fail("request error monitor column metadata changed in %s.%s", expected.Table, column.Name)
					}
				}
				assertMigrationTable(expected, current[i], 0)
			} else if !reflect.DeepEqual(expected, current[i]) || !slices.Equal(expectedMetadata, columnMetadata[expected.Table]) {
				fail("second startup changed request error monitor rows, schema or indexes in %s", expected.Table)
			}
		}
	}
	for _, snapshot := range current {
		assertMigrationConstraints(snapshot) // Duplicate probes always roll back.
		if !reflect.DeepEqual(snapshot, readMigrationTable(snapshot.Table)) ||
			!slices.Equal(columnMetadata[snapshot.Table], readRequestErrorMonitorMigrationColumns(snapshot.Table)) {
			fail("request error monitor constraint probe changed %s", snapshot.Table)
		}
	}
	if phase == "seed" || first {
		stage := "first_verified"
		if phase == "seed" {
			stage = "released_seeded"
		}
		manifest := requestErrorMonitorMigrationManifest{
			Version: 2, Database: string(common.MainDatabaseType()), Stage: stage,
			Tables: current, ColumnMetadata: columnMetadata,
		}
		data, err := common.Marshal(manifest)
		if err != nil {
			fail("encode request error monitor migration manifest: %v", err)
		}
		if err := os.WriteFile(manifestPath+".tmp", data, 0o600); err != nil {
			fail("write request error monitor migration manifest: %v", err)
		}
		if err := os.Rename(manifestPath+".tmp", manifestPath); err != nil {
			fail("publish request error monitor migration manifest: %v", err)
		}
	}
	fmt.Printf("verified request error monitor phase=%s tables=%d primary_only=%t rows_and_constraints=true\n", phase, len(current), !shared)
}

// Keep monitor metadata out of the shared allocation snapshots and comparisons.
// All of these ColumnTypes APIs are already used by the released-source probe.
func readRequestErrorMonitorMigrationColumns(table string) []requestErrorMonitorMigrationColumnSnapshot {
	return readMigrationColumnMetadata(model.DB, table)
}

func readMigrationColumnMetadata(db *gorm.DB, table string) []requestErrorMonitorMigrationColumnSnapshot {
	columns, err := db.Migrator().ColumnTypes(table)
	if err != nil {
		fail("inspect migration column metadata for %s: %v", table, err)
	}
	result := make([]requestErrorMonitorMigrationColumnSnapshot, 0, len(columns))
	for _, column := range columns {
		columnType, columnTypeKnown := column.ColumnType()
		length, lengthKnown := column.Length()
		nullable, nullableKnown := column.Nullable()
		defaultValue, defaultKnown := column.DefaultValue()
		autoIncrement, autoIncrementKnown := column.AutoIncrement()
		result = append(result, requestErrorMonitorMigrationColumnSnapshot{
			Name: column.Name(), DatabaseType: column.DatabaseTypeName(),
			ColumnType: columnType, ColumnTypeKnown: columnTypeKnown,
			Length: length, LengthKnown: lengthKnown,
			Nullable: nullable, NullableKnown: nullableKnown,
			DefaultValue: defaultValue, DefaultKnown: defaultKnown,
			AutoIncrement: autoIncrement, AutoIncrementKnown: autoIncrementKnown,
		})
	}
	slices.SortFunc(result, func(a, b requestErrorMonitorMigrationColumnSnapshot) int {
		return strings.Compare(a.Name, b.Name)
	})
	return result
}

func seedReleasedRows() {
	rows := []model.Redemption{
		{
			UserId:      41,
			Key:         firstLegacyKey,
			Name:        "released-migration-row-one",
			Status:      common.RedemptionCodeStatusEnabled,
			Quota:       250,
			CreatedTime: 1_700_000_001,
		},
		{
			UserId:      41,
			Key:         secondLegacyKey,
			Name:        "released-migration-row-two",
			Status:      common.RedemptionCodeStatusEnabled,
			Quota:       300,
			CreatedTime: 1_700_000_002,
		},
	}
	if err := model.DB.Create(&rows).Error; err != nil {
		fail("seed released redemption rows: %v", err)
	}
	logRow, quotaRow := releasedUsageRows()
	if err := model.LOG_DB.Create(&logRow).Error; err != nil {
		fail("seed released usage log: %v", err)
	}
	if err := model.DB.Create(&quotaRow).Error; err != nil {
		fail("seed released dashboard row: %v", err)
	}
	financialRows := seedR53FinancialRows()
	indexes := readRedemptionIndexes()
	if !hasUniqueKeyIndex(indexes) {
		fail("released migration did not create a unique redemption key index")
	}
	manifestPath := os.Getenv("REDEMPTION_INDEX_MANIFEST")
	if manifestPath == "" {
		fail("REDEMPTION_INDEX_MANIFEST is required")
	}
	var lines []string
	for _, index := range indexes {
		lines = append(lines, index.signature())
	}
	slices.Sort(lines)
	manifest, err := common.Marshal(releasedMigrationManifest{
		RedemptionIndexes: lines,
		UsageLogID:        logRow.Id,
		QuotaDataID:       quotaRow.Id,
		R53Financial:      financialRows,
	})
	if err != nil {
		fail("encode released migration manifest: %v", err)
	}
	if err := os.WriteFile(manifestPath, manifest, 0o600); err != nil {
		fail("write released migration manifest: %v", err)
	}
	assertDuplicateKeyRejected()
	fmt.Println("seeded legacy redemption, usage log and dashboard rows and recorded released indexes and usage row IDs")
}

func verifyCurrentMigration(phase string) {
	for _, table := range []string{
		"management_operation_batches", "audit_event_outbox",
		"usage_events", "usage_hours", "usage_channels", "usage_channel_models",
		"usage_statistics_lineages", "usage_statistics_coverages", "usage_event_backfills", "usage_event_backfill_tuples",
		"usage_statistics_transitions", "usage_legacy_acknowledgements", "usage_legacy_hours",
	} {
		if !model.DB.Migrator().HasTable(table) {
			fail("current startup migration did not create %s", table)
		}
	}
	manifestPath := os.Getenv("REDEMPTION_INDEX_MANIFEST")
	if manifestPath == "" {
		fail("REDEMPTION_INDEX_MANIFEST is required")
	}
	manifestData, err := os.ReadFile(manifestPath)
	if err != nil {
		fail("read released migration manifest: %v", err)
	}
	var manifest releasedMigrationManifest
	if err := common.Unmarshal(manifestData, &manifest); err != nil {
		fail("decode released migration manifest: %v", err)
	}
	if (manifest.UsageLogID <= 0 && model.LOG_DB.Dialector.Name() != "clickhouse") || manifest.QuotaDataID <= 0 {
		fail("released migration manifest is missing seeded usage row IDs")
	}
	currentIndexes := readRedemptionIndexes()
	currentSignatures := make(map[string]struct{}, len(currentIndexes))
	for _, index := range currentIndexes {
		currentSignatures[index.signature()] = struct{}{}
	}
	for _, releasedIndex := range manifest.RedemptionIndexes {
		if _, ok := currentSignatures[releasedIndex]; !ok {
			fail("current migration lost released redemption index: %s", releasedIndex)
		}
	}
	if !hasUniqueKeyIndex(currentIndexes) {
		fail("current migration did not preserve unique redemption key index")
	}

	var rows []model.Redemption
	if err := model.DB.Where(map[string]any{"key": []string{firstLegacyKey, secondLegacyKey}}).Find(&rows).Error; err != nil {
		fail("read released redemption rows: %v", err)
	}
	if len(rows) != 2 {
		fail("expected two released redemption rows, got %d", len(rows))
	}
	byKey := make(map[string]model.Redemption, len(rows))
	for _, row := range rows {
		byKey[row.Key] = row
	}
	assertReleasedRow(byKey, firstLegacyKey, "released-migration-row-one", 250, 1_700_000_001)
	assertReleasedRow(byKey, secondLegacyKey, "released-migration-row-two", 300, 1_700_000_002)
	expectedLog, expectedQuota := releasedUsageRows()
	expectedLog.Id = manifest.UsageLogID
	expectedQuota.Id = manifest.QuotaDataID
	var logs []model.Log
	if err := model.LOG_DB.Where("request_id = ?", expectedLog.RequestId).Find(&logs).Error; err != nil {
		fail("read released usage log: %v", err)
	}
	if len(logs) != 1 {
		fail("expected one released usage log, got %d", len(logs))
	}
	if logs[0] != expectedLog {
		fail("released usage log fields changed during migration")
	}
	var quotas []model.QuotaData
	if err := model.DB.Where("username = ?", expectedQuota.Username).Find(&quotas).Error; err != nil {
		fail("read released dashboard row: %v", err)
	}
	if len(quotas) != 1 {
		fail("expected one released dashboard row, got %d", len(quotas))
	}
	if quotas[0] != expectedQuota {
		fail("released dashboard fields changed during migration")
	}
	verifyR53FinancialMigration(phase, &manifest)
	if phase == "upgrade-first" {
		writeReleasedMigrationManifest(manifestPath, manifest)
	}
	assertDuplicateKeyRejected()
	fmt.Printf("verified %d released indexes, redemption rows, retained usage history and six R53 financial rows phase=%s\n", len(manifest.RedemptionIndexes), phase)
}

func releasedUsageRows() (model.Log, model.QuotaData) {
	return model.Log{
			UserId:            41,
			CreatedAt:         1_700_000_005,
			Type:              model.LogTypeConsume,
			Content:           "released migration usage fixture",
			Username:          "released-usage-user",
			TokenName:         "released-token",
			ModelName:         "released-model",
			Quota:             275,
			PromptTokens:      37,
			CompletionTokens:  19,
			UseTime:           2,
			IsStream:          true,
			ChannelId:         17,
			TokenId:           29,
			Group:             "released-group",
			RequestId:         "released-migration-usage",
			UpstreamRequestId: "released-upstream-usage",
			Other:             "{}",
		}, model.QuotaData{
			UserID:              41,
			Username:            "released-usage-user",
			ModelName:           "released-model",
			CreatedAt:           1_699_999_200,
			UseGroup:            "released-group",
			TokenID:             29,
			ChannelID:           17,
			NodeName:            "released-node",
			TokenUsed:           56,
			Count:               1,
			Quota:               275,
			CacheReadTokens:     11,
			CacheCreationTokens: 7,
		}
}

func seedR53FinancialRows() *r53FinancialMigrationManifest {
	user := model.User{
		Username: "r53-history", Password: "r53-released-seed-synthetic-password-hash",
		Role: common.RoleRootUser, Status: common.UserStatusEnabled, Group: "default",
		AffCode: "r53-history", Quota: 9000, UsedQuota: 123, RequestCount: 2, CreatedAt: 1_700_000_000,
	}
	if err := model.DB.Create(&user).Error; err != nil {
		fail("seed released R53 financial owner: %v", err)
	}
	token := model.Token{
		UserId: user.Id, Name: "R53 released fixture", Key: "r53-history-fixture-token",
		Status: common.TokenStatusEnabled, CreatedTime: 1_700_000_000, ExpiredTime: -1,
		RemainQuota: 700, UsedQuota: 30, Group: "default",
	}
	if err := model.DB.Create(&token).Error; err != nil {
		fail("seed released R53 token: %v", err)
	}
	subscription := model.UserSubscription{
		UserId: user.Id, AmountTotal: 1000, AmountUsed: 25,
		StartTime: 1_700_000_000, EndTime: 4_102_444_800, Status: "active", Source: "order",
		AllowWalletOverflow: true,
	}
	if err := model.DB.Create(&subscription).Error; err != nil {
		fail("seed released R53 user subscription: %v", err)
	}
	order := model.SubscriptionOrder{
		UserId: user.Id, TradeNo: "r53-history-order", Money: 2,
		PaymentMethod: model.PaymentMethodBalance, PaymentProvider: model.PaymentProviderBalance,
		Status: common.TopUpStatusSuccess, CreateTime: 1_700_000_000, CompleteTime: 1_700_000_001,
		ProviderPayload: "charged_quota=25",
	}
	if err := model.DB.Create(&order).Error; err != nil {
		fail("seed released R53 subscription order: %v", err)
	}
	charge := model.SubscriptionPreConsumeRecord{
		RequestId: "r53-history-charge", UserId: user.Id, UserSubscriptionId: subscription.Id,
		PreConsumed: 25, Status: "consumed",
	}
	if err := model.DB.Create(&charge).Error; err != nil {
		fail("seed released R53 pre-consume record: %v", err)
	}
	topup := model.TopUp{
		UserId: user.Id, TradeNo: "r53-history-topup", Amount: 50, Money: 1,
		PaymentMethod: model.PaymentMethodBalance, PaymentProvider: model.PaymentProviderBalance,
		CreateTime: 1_700_000_000, CompleteTime: 1_700_000_002, Status: common.TopUpStatusSuccess,
	}
	if err := model.DB.Create(&topup).Error; err != nil {
		fail("seed released R53 top-up: %v", err)
	}

	released := captureR53FinancialTables(true)
	assertR53FinancialFixture(released)
	return &r53FinancialMigrationManifest{
		Version: 1, Database: string(common.MainDatabaseType()), Stage: "released_seeded",
		Released: released,
	}
}

func assertR53FinancialFixture(tables []r53FinancialTableSnapshot) {
	rowFor := func(table string) map[string]*string {
		for _, snapshot := range tables {
			if snapshot.Table.Table == table && len(snapshot.Table.Rows) == 1 {
				return snapshot.Table.Rows[0]
			}
		}
		fail("R53 released financial fixture is missing table %s", table)
		return nil
	}
	assertValue := func(table, column, expected string) {
		value := rowFor(table)[column]
		if value == nil || *value != expected {
			fail("R53 released financial fixture has unexpected %s.%s", table, column)
		}
	}
	assertAnyValue := func(table, column string, expected ...string) {
		value := rowFor(table)[column]
		if value == nil || !slices.Contains(expected, *value) {
			fail("R53 released financial fixture has unexpected %s.%s", table, column)
		}
	}
	assertMoney := func(table, column string, expected float64) {
		value := rowFor(table)[column]
		if value == nil {
			fail("R53 released financial fixture has NULL %s.%s", table, column)
		}
		actual, err := strconv.ParseFloat(*value, 64)
		if err != nil || actual != expected {
			fail("R53 released financial fixture has unexpected %s.%s", table, column)
		}
	}
	userID := rowFor("users")["id"]
	subscriptionID := rowFor("user_subscriptions")["id"]
	if userID == nil || subscriptionID == nil {
		fail("R53 released financial fixture IDs are missing")
	}
	assertValue("users", "username", "r53-history")
	assertValue("users", "role", strconv.Itoa(common.RoleRootUser))
	assertValue("users", "status", strconv.Itoa(common.UserStatusEnabled))
	assertValue("users", "quota", "9000")
	assertValue("users", "used_quota", "123")
	assertValue("users", "request_count", "2")
	assertValue("tokens", "user_id", *userID)
	assertValue("tokens", "name", "R53 released fixture")
	assertValue("tokens", "status", strconv.Itoa(common.TokenStatusEnabled))
	assertValue("tokens", "remain_quota", "700")
	assertValue("tokens", "used_quota", "30")
	assertValue("top_ups", "user_id", *userID)
	assertValue("top_ups", "trade_no", "r53-history-topup")
	assertValue("top_ups", "amount", "50")
	assertMoney("top_ups", "money", 1)
	assertValue("top_ups", "status", common.TopUpStatusSuccess)
	assertValue("user_subscriptions", "user_id", *userID)
	assertValue("user_subscriptions", "amount_total", "1000")
	assertValue("user_subscriptions", "amount_used", "25")
	assertValue("user_subscriptions", "start_time", "1700000000")
	assertValue("user_subscriptions", "end_time", "4102444800")
	assertValue("user_subscriptions", "status", "active")
	assertAnyValue("user_subscriptions", "allow_wallet_overflow", "1", "true")
	assertValue("subscription_orders", "user_id", *userID)
	assertMoney("subscription_orders", "money", 2)
	assertValue("subscription_orders", "trade_no", "r53-history-order")
	assertValue("subscription_orders", "payment_method", model.PaymentMethodBalance)
	assertValue("subscription_orders", "payment_provider", model.PaymentProviderBalance)
	assertValue("subscription_orders", "status", common.TopUpStatusSuccess)
	assertValue("subscription_orders", "provider_payload", "charged_quota=25")
	assertValue("subscription_pre_consume_records", "request_id", "r53-history-charge")
	assertValue("subscription_pre_consume_records", "user_id", *userID)
	assertValue("subscription_pre_consume_records", "user_subscription_id", *subscriptionID)
	assertValue("subscription_pre_consume_records", "pre_consumed", "25")
	assertValue("subscription_pre_consume_records", "status", "consumed")
}

func r53FinancialUserID() string {
	var user struct{ Id int }
	if err := model.DB.Table("users").Select("id").Where("username = ?", "r53-history").Take(&user).Error; err != nil {
		fail("read R53 financial owner ID: %v", err)
	}
	if user.Id <= 0 {
		fail("R53 financial owner ID is missing")
	}
	return strconv.Itoa(user.Id)
}

func captureR53FinancialTables(checkConstraints bool) []r53FinancialTableSnapshot {
	result := make([]r53FinancialTableSnapshot, 0, len(r53FinancialTables))
	userID := r53FinancialUserID()
	for _, table := range r53FinancialTables {
		snapshot := readMigrationTable(table)
		var fixtureRows []map[string]*string
		for _, row := range snapshot.Rows {
			matches := false
			switch table {
			case "users":
				matches = row["username"] != nil && *row["username"] == "r53-history"
			case "tokens", "top_ups", "user_subscriptions", "subscription_orders", "subscription_pre_consume_records":
				matches = row["user_id"] != nil && *row["user_id"] == userID
			}
			if matches {
				fixtureRows = append(fixtureRows, row)
			}
		}
		if len(fixtureRows) != 1 {
			fail("R53 financial table %s must contain exactly one matching fixture row, got %d", table, len(fixtureRows))
		}
		snapshot.Rows = fixtureRows
		if checkConstraints {
			assertMigrationConstraints(snapshot)
		}
		for _, row := range snapshot.Rows {
			for _, column := range []string{"password", "access_token", "key", "verification_code"} {
				if value := row[column]; value != nil {
					digest := fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(*value)))
					row[column] = &digest
				}
			}
		}
		result = append(result, r53FinancialTableSnapshot{
			Table: snapshot, ColumnMetadata: readMigrationColumnMetadata(model.DB, table),
		})
	}
	return result
}

func verifyR53FinancialMigration(phase string, manifest *releasedMigrationManifest) {
	financial := manifest.R53Financial
	if financial == nil || financial.Version != 1 || financial.Database != string(common.MainDatabaseType()) ||
		financial.Stage != "released_seeded" && financial.Stage != "first_verified" ||
		len(financial.Released) != len(r53FinancialTables) {
		fail("released R53 financial manifest is missing, invalid or at the wrong stage")
	}
	if phase == "upgrade-first" && financial.Stage != "released_seeded" {
		fail("first current R53 financial startup requires released-seeded evidence")
	}
	if phase == "upgrade-second" && (financial.Stage != "first_verified" || len(financial.AfterFirst) != len(r53FinancialTables)) {
		fail("second current R53 financial startup requires first-startup evidence")
	}

	checkConstraints := phase != "upgrade-second"
	current := captureR53FinancialTables(checkConstraints)
	assertR53FinancialTables(financial.Released, current)
	if phase == "upgrade-first" {
		financial.AfterFirst = current
		financial.Stage = "first_verified"
		return
	}
	if !reflect.DeepEqual(financial.AfterFirst, current) {
		fail("second current startup changed R53 financial rows, schema, indexes or nullable metadata")
	}
}

func assertR53FinancialTables(expected, actual []r53FinancialTableSnapshot) {
	if len(expected) != len(r53FinancialTables) || len(actual) != len(r53FinancialTables) {
		fail("R53 financial snapshot is missing tables")
	}
	for i, table := range r53FinancialTables {
		want, got := expected[i], actual[i]
		if want.Table.Table != table || got.Table.Table != table {
			fail("R53 financial snapshot order or table identity changed at %s", table)
		}
		assertMigrationTable(want.Table, got.Table, 0)
		metadataByName := make(map[string]requestErrorMonitorMigrationColumnSnapshot, len(got.ColumnMetadata))
		for _, column := range got.ColumnMetadata {
			metadataByName[column.Name] = column
		}
		for _, column := range want.ColumnMetadata {
			actualColumn, ok := metadataByName[column.Name]
			if !ok || !reflect.DeepEqual(column, actualColumn) {
				fail("R53 financial column metadata changed for %s.%s", table, column.Name)
			}
		}
	}
}

func writeReleasedMigrationManifest(path string, manifest releasedMigrationManifest) {
	encoded, err := common.Marshal(manifest)
	if err != nil {
		fail("encode released migration manifest after R53 first startup: %v", err)
	}
	temporaryPath := path + ".r53.tmp"
	if err := os.WriteFile(temporaryPath, encoded, 0o600); err != nil {
		fail("write released migration manifest after R53 first startup: %v", err)
	}
	if err := os.Rename(temporaryPath, path); err != nil {
		fail("publish released migration manifest after R53 first startup: %v", err)
	}
}

// These physical migration fixtures deliberately use maps and existing GORM
// APIs: this entire probe must also compile in the released source tree, where
// the statistics types and functions do not exist. Behavior/recovery is covered
// separately by TestUsageEventFoundationDatabaseMatrix, not by these inserts.
func usageMigrationTables() []usageMigrationTable {
	event := map[string]any{
		"event_key": strings.Repeat("a", 64), "key_version": int64(1),
		"payload_digest": strings.Repeat("b", 64), "source_namespace": strings.Repeat("c", 32),
		"collection_epoch": strings.Repeat("d", 32), "writer_epoch": strings.Repeat("e", 32),
		"activation_generation": int64(1), "source_kind": int64(1),
		"occurrence_uid": strings.Repeat("f", 32), "source_operation_ref": "migration-occurrence",
		"source_row_id": int64(0), "source_tuple_digest": "", "source_ordinal": int64(0),
		"task_primary_id": int64(0), "task_operation_sequence": int64(0),
		"source_state": int64(3), "kind": int64(1), "eligibility": int64(3), "known_mask": int64(262143),
		"occurred_at": int64(1700000123), "prepared_at": int64(1700000124),
		"updated_at": int64(1700000125), "applied_at": int64(1700000125),
		"user_id": int64(41), "token_id": int64(29), "channel_id": int64(17),
		"username": "historical-owner", "token_name": "historical-token", "model_name": "model-甲",
		"group_name": "historical-group", "request_id": "migration-request", "upstream_request_id": "migration-upstream",
		"writer_node": "migration-writer", "export_node": "migration-ingress",
		"request_digest": strings.Repeat("1", 64), "upstream_request_digest": strings.Repeat("2", 64),
		"prompt_tokens": int64(100), "completion_tokens": int64(20),
		"cache_read_tokens": int64(30), "cache_write_tokens": int64(5), "reported_input_tokens": int64(100),
		"quota_magnitude": int64(7), "usage_semantic": int64(1), "applied_version": int64(1),
		"next_attempt_at": int64(0), "attempts": int64(0), "error_code": "", "outcome_evidence_digest": "",
	}
	hour := map[string]any{
		"projection_version": int64(1), "dimension_key": strings.Repeat("3", 64),
		"source_namespace": strings.Repeat("c", 32), "collection_epoch": strings.Repeat("d", 32),
		"hour_start": int64(1699999200), "user_id": int64(41), "username": "historical-owner",
		"model_name": "model-甲", "group_name": "historical-group", "token_id": int64(29), "channel_id": int64(17),
		"export_node": "migration-ingress", "dimension_known_mask": int64(1),
		"consume_count": int64(1), "gross_quota": int64(7), "prompt_tokens": int64(100), "completion_tokens": int64(20),
		"ranking_tokens": int64(120), "cache_read_tokens": int64(30), "cache_write_tokens": int64(5),
		"input_denominator": int64(100), "cache_unknown_count": int64(0), "semantic_unknown_count": int64(0),
	}
	channel := map[string]any{
		"projection_version": int64(1), "channel_id": int64(17), "consume_count": int64(1), "gross_quota": int64(7),
		"prompt_tokens": int64(100), "completion_tokens": int64(20), "last_used_at": int64(1700000123),
	}
	channelModel := maps.Clone(channel)
	channelModel["model_key"], channelModel["model_name"], channelModel["model_known"] = strings.Repeat("4", 64), "model-甲", true
	lineage := map[string]any{
		// This physical-schema fixture must not impersonate the installed
		// operator lineage at ID 1 when the next startup validates membership.
		"id": int64(2), "lineage_digest": strings.Repeat("5", 64), "legacy_quota_data_max_id": int64(3),
		"legacy_baseline_digest": strings.Repeat("6", 64), "fence_digest": strings.Repeat("7", 64),
		"legacy_source_namespace": strings.Repeat("a", 32), "legacy_collection_epoch": strings.Repeat("b", 32),
		"live_source_namespace": strings.Repeat("c", 32), "live_collection_epoch": strings.Repeat("d", 32),
		"installed_at": int64(1700000100),
	}
	coverage := map[string]any{
		"coverage_key": strings.Repeat("8", 64), "family": int64(1),
		"start_at": int64(1699999200), "end_at": int64(1700002800),
		"lineage_digest": strings.Repeat("5", 64), "manifest_digest": strings.Repeat("6", 64),
		"source_seal": strings.Repeat("7", 64), "verified_at": int64(1700002801),
	}
	backfill := map[string]any{
		"source_namespace": strings.Repeat("a", 32), "source_kind": int64(8), "collection_epoch": strings.Repeat("b", 32),
		"start_at": int64(1699999200), "end_at": int64(1700002800), "high_watermark": int64(0), "expected_rows": int64(2),
		"manifest_digest": strings.Repeat("6", 64), "fence_digest": strings.Repeat("7", 64), "revision": int64(2),
		"last_row_id": int64(0), "cursor_tuple": "migration-source-tuple", "cursor_ordinal": int64(2), "imported_rows": int64(2),
		"rolling_digest": strings.Repeat("6", 64), "unknown_field_rows": int64(1),
		"verified_at": int64(1700002801), "updated_at": int64(1700002801),
	}
	backfillTuple := map[string]any{
		"tuple_key": strings.Repeat("a", 64), "source_namespace": strings.Repeat("a", 32),
		"tuple_digest": strings.Repeat("b", 64), "source_tuple": "migration-source-tuple", "multiplicity": int64(2),
	}
	// The transition anchor is lazy in production: startup must leave it absent.
	// Insert ID 1 only after the empty-table proof, without invoking a writer or
	// installing the operational lineage. These are physical-schema fixtures.
	transition := map[string]any{"id": int64(1)}
	acknowledgement := map[string]any{
		"event_key": event["event_key"], "payload_digest": event["payload_digest"], "quota_data_id": int64(3),
	}
	// The owned-hour payload matches UsageHour's typed dimensions/measures, but
	// has no generated ID: dimension_key alone is its primary identity.
	legacyHour := maps.Clone(hour)
	// Keep this additive routing fixture independent of current-only Go models:
	// the same probe is compiled in the released checkout before the upgrade.
	modelPriority := map[string]any{
		"model": "Migration-Model-甲", "group_name": "", "channel_id": int64(17),
		"priority": int64(1<<53 + 1), "updated_at": int64(1700000123),
	}
	var scopeBytes []byte
	for _, column := range []string{"model", "group_name"} {
		value := modelPriority[column].(string)
		scopeBytes = binary.BigEndian.AppendUint64(scopeBytes, uint64(len(value)))
		scopeBytes = append(scopeBytes, value...)
	}
	modelPriority["scope_key"] = fmt.Sprintf("%x", sha256.Sum256(scopeBytes))
	modelKeyRoute := map[string]any{
		"scope_key": modelPriority["scope_key"], "model": modelPriority["model"], "group_name": "",
		"key_entry_id": int64(9007199254740993), "channel_id": int64(17), "position": int64(0),
		"priority": int64(-7), "weight": uint(250), "updated_at": int64(1700000123),
	}
	return []usageMigrationTable{
		{"usage_events", event, []string{"id"}, []redemptionIndex{
			{"ux_usage_event_key", []string{"event_key"}, true, true},
			{"ix_usage_event_drain", []string{"source_state", "applied_version", "next_attempt_at", "id"}, false, true},
			{"ix_usage_event_pending_time", []string{"source_state", "applied_version", "kind", "occurred_at", "id"}, false, true},
			{"ix_usage_event_time", []string{"source_state", "kind", "occurred_at", "id"}, false, true},
			{"ix_usage_event_self", []string{"user_id", "source_state", "kind", "occurred_at", "id"}, false, true},
			{"ix_usage_event_channel", []string{"channel_id", "source_state", "kind", "occurred_at", "id"}, false, true},
			{"ix_usage_event_channel_tail", []string{"channel_id", "source_state", "applied_version", "kind", "id"}, false, true},
			{"ix_usage_event_task", []string{"task_primary_id", "task_operation_sequence"}, false, true},
			{"ix_usage_event_request", []string{"request_digest", "source_state", "kind", "occurred_at"}, false, true},
			{"ix_usage_event_upstream_request", []string{"upstream_request_digest", "source_state", "kind", "occurred_at"}, false, true},
		}},
		{"usage_hours", hour, []string{"id"}, []redemptionIndex{
			{"ux_usage_hour_key", []string{"projection_version", "dimension_key"}, true, true},
			{"ix_usage_hour_time", []string{"projection_version", "hour_start", "id"}, false, true},
			{"ix_usage_hour_self", []string{"user_id", "projection_version", "hour_start", "id"}, false, true},
			{"ix_usage_hour_lineage", []string{"source_namespace", "collection_epoch", "projection_version", "hour_start", "id"}, false, true},
			{"ix_usage_hour_lineage_self", []string{"source_namespace", "collection_epoch", "user_id", "projection_version", "hour_start", "id"}, false, true},
		}},
		{"usage_channels", channel, []string{"projection_version", "channel_id"}, nil},
		{"usage_channel_models", channelModel, []string{"id"}, []redemptionIndex{
			{"ux_usage_channel_model", []string{"projection_version", "channel_id", "model_key"}, true, true},
			{"ix_usage_channel_models", []string{"projection_version", "channel_id", "id"}, false, true},
		}},
		{"usage_statistics_lineages", lineage, []string{"id"}, nil},
		{"usage_statistics_coverages", coverage, []string{"coverage_key"}, []redemptionIndex{
			{"ix_usage_coverage_range", []string{"family", "start_at"}, false, true},
		}},
		{"usage_event_backfills", backfill, []string{"source_namespace"}, nil},
		{"usage_event_backfill_tuples", backfillTuple, []string{"tuple_key"}, nil},
		{"usage_statistics_transitions", transition, []string{"id"}, nil},
		{"usage_legacy_acknowledgements", acknowledgement, []string{"event_key"}, nil},
		{"usage_legacy_hours", legacyHour, []string{"dimension_key"}, nil},
		{"model_channel_priorities", modelPriority, []string{"scope_key", "channel_id"}, nil},
		{"model_key_routes", modelKeyRoute, []string{"scope_key", "key_entry_id"}, nil},
	}
}

func verifyUsageMigration(first, shared bool, logTables []string) {
	manifestPath := os.Getenv("MIGRATION_USAGE_MANIFEST")
	if manifestPath == "" {
		fail("MIGRATION_USAGE_MANIFEST is required")
	}
	previous := map[string]usageMigrationSnapshot{}
	if !first {
		data, err := os.ReadFile(manifestPath)
		if err != nil {
			fail("read first-start usage manifest: %v", err)
		}
		if err := common.Unmarshal(data, &previous); err != nil {
			fail("decode first-start usage manifest: %v", err)
		}
	}
	current := map[string]usageMigrationSnapshot{}
	tables := usageMigrationTables()
	// Prove startup left the entire statistics inventory empty before inserting
	// any fixture. This includes the lazy transition anchor and both ownership
	// tables, on fresh current databases AND actual released-schema upgrades.
	for _, table := range tables {
		if !model.DB.Migrator().HasTable(table.name) {
			fail("primary startup did not create %s", table.name)
		}
		if !shared && slices.Contains(logTables, table.name) {
			fail("primary-only statistics table %s was created in LOG_DB", table.name)
		}
		if first {
			var count int64
			if err := model.DB.Table(table.name).Count(&count).Error; err != nil || count != 0 {
				fail("first-start statistics fixture is not empty: table=%s count=%d error=%v", table.name, count, err)
			}
		}
	}
	for _, table := range tables {
		if first {
			row := maps.Clone(table.values)
			if err := model.DB.Table(table.name).Create(&row).Error; err != nil {
				fail("seed first-start statistics row in %s: %v", table.name, err)
			}
		}
		snapshot := readUsageMigrationSnapshot(table)
		if !first && !reflect.DeepEqual(snapshot, previous[table.name]) {
			fail("second startup changed statistics schema, indexes, primary key or full row in %s", table.name)
		}
		verifyUsageConstraints(table)
		if (table.name == "model_channel_priorities" || table.name == "model_key_routes") && !reflect.DeepEqual(snapshot, readUsageMigrationSnapshot(table)) {
			fail("constraint probes changed %s schema, indexes or full row", table.name)
		}
		current[table.name] = snapshot
	}
	if first {
		data, err := common.Marshal(current)
		if err != nil {
			fail("encode first-start usage manifest: %v", err)
		}
		file, err := os.OpenFile(manifestPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			fail("create first-start usage manifest: %v", err)
		}
		if _, err := file.Write(data); err != nil {
			fail("write first-start usage manifest: %v", err)
		}
		if err := file.Close(); err != nil {
			fail("close first-start usage manifest: %v", err)
		}
	} else if len(previous) != len(current) {
		fail("first-start usage table inventory does not match second startup")
	}
	// Physical schema/row preservation does not execute source capture,
	// coverage attestation, historical import or end-to-end statistics readers.
	fmt.Printf("verified statistics tables=%d first_start=%t primary_only=%t full_rows_and_constraints=true\n", len(current), first, !shared)
}

func readUsageMigrationSnapshot(table usageMigrationTable) usageMigrationSnapshot {
	snapshot := usageMigrationSnapshot{Primary: readPrimaryKey(table.name), Row: map[string]string{}}
	if !slices.Equal(snapshot.Primary, table.primary) {
		fail("incorrect primary key in %s: got %v, want %v", table.name, snapshot.Primary, table.primary)
	}
	columns, err := model.DB.Migrator().ColumnTypes(table.name)
	if err != nil {
		fail("read %s columns: %v", table.name, err)
	}
	expectedColumns := len(table.values)
	if _, explicitID := table.values["id"]; slices.Contains(table.primary, "id") && !explicitID {
		expectedColumns++
	}
	if len(columns) != expectedColumns {
		fail("%s has %d columns, expected %d; update the explicit migration fixture for schema additions", table.name, len(columns), expectedColumns)
	}
	for _, column := range columns {
		name := column.Name()
		value, exists := table.values[name]
		if !exists && name != "id" {
			fail("unexpected migration column %s.%s", table.name, name)
		}
		dataType := strings.ToLower(column.DatabaseTypeName())
		columnType, typeKnown := column.ColumnType()
		length, lengthKnown := column.Length()
		nullable, nullableKnown := column.Nullable()
		autoIncrement, autoKnown := column.AutoIncrement()
		defaultValue, defaultKnown := column.DefaultValue()
		requireNotNull := !slices.Contains(table.primary, name)
		if table.name == "model_channel_priorities" {
			requireNotNull = name == "priority"
			if name == "channel_id" && autoIncrement {
				fail("model_channel_priorities.channel_id must not auto-increment")
			}
		} else if table.name == "model_key_routes" {
			requireNotNull = slices.Contains([]string{"model", "group_name", "channel_id", "position"}, name)
			if name == "key_entry_id" && autoIncrement {
				fail("model_key_routes.key_entry_id must not auto-increment")
			}
		}
		if requireNotNull && (!nullableKnown || nullable) {
			fail("statistics column %s.%s must be NOT NULL", table.name, name)
		}
		switch value.(type) {
		case string:
			expectedLength := int64(0)
			switch name {
			case "source_namespace", "collection_epoch", "writer_epoch", "occurrence_uid", "live_source_namespace", "live_collection_epoch",
				"legacy_source_namespace", "legacy_collection_epoch":
				expectedLength = 32
			case "event_key", "payload_digest", "source_tuple_digest", "request_digest", "upstream_request_digest", "outcome_evidence_digest", "dimension_key", "model_key",
				"lineage_digest", "legacy_baseline_digest", "fence_digest", "coverage_key", "manifest_digest", "source_seal", "rolling_digest", "tuple_key", "tuple_digest":
				expectedLength = 64
			case "error_code":
				expectedLength = 48
			}
			if table.name == "model_channel_priorities" || table.name == "model_key_routes" {
				switch name {
				case "scope_key", "group_name":
					expectedLength = 64
				case "model":
					expectedLength = 255
				}
			}
			if expectedLength != 0 {
				validType := dataType == "char" || dataType == "bpchar"
				if name == "error_code" || (table.name == "model_channel_priorities" || table.name == "model_key_routes") && name != "scope_key" {
					validType = dataType == "varchar" || (table.name == "model_channel_priorities" || table.name == "model_key_routes") && dataType == "character varying"
				}
				if !lengthKnown || length != expectedLength || !validType {
					fail("invalid bounded text type for %s.%s: %s length=%d known=%t", table.name, name, dataType, length, lengthKnown)
				}
			} else if dataType != "text" {
				fail("historical dimension %s.%s is not TEXT: %s", table.name, name, dataType)
			}
		case bool:
			if !slices.Contains([]string{"bool", "boolean", "numeric", "tinyint"}, dataType) {
				fail("unexpected boolean type for %s.%s: %s", table.name, name, dataType)
			}
		default:
			expectedType := "bigint"
			if (name == "id" || table.name == "model_key_routes" && name == "key_entry_id") && model.DB.Dialector.Name() == "sqlite" {
				expectedType = "integer"
			}
			if slices.Contains([]string{"key_version", "source_kind", "source_state", "kind", "usage_semantic", "family"}, name) {
				expectedType = "smallint"
			}
			validType := dataType == expectedType || expectedType == "bigint" && dataType == "int8" || expectedType == "smallint" && dataType == "int2"
			if table.name == "model_channel_priorities" && name == "channel_id" || table.name == "model_key_routes" && (name == "channel_id" || name == "position") {
				expectedType = "integer or bigint"
				validType = slices.Contains([]string{"int", "integer", "int4", "bigint", "int8"}, dataType)
			}
			if !validType {
				fail("unexpected numeric type for %s.%s: %s, want %s", table.name, name, dataType, expectedType)
			}
		}
		snapshot.Columns = append(snapshot.Columns, fmt.Sprintf("%s|%s|%s|%t|%d|%t|%t|%t|%t|%t|%s|%t", name, dataType, columnType, typeKnown, length, lengthKnown, nullable, nullableKnown, autoIncrement, autoKnown, defaultValue, defaultKnown))
	}
	slices.Sort(snapshot.Columns)
	indexes := readMigrationIndexes(model.DB, table.name)
	for _, index := range indexes {
		snapshot.Indexes = append(snapshot.Indexes, index.signature())
	}
	slices.Sort(snapshot.Indexes)
	if table.name == "model_channel_priorities" && !slices.ContainsFunc(indexes, func(index redemptionIndex) bool {
		return index.known && !index.unique && slices.Equal(index.columns, []string{"channel_id"})
	}) {
		fail("model_channel_priorities requires a separate non-unique channel_id index")
	}
	if table.name == "model_key_routes" {
		for _, column := range []string{"channel_id", "key_entry_id"} {
			if !slices.ContainsFunc(indexes, func(index redemptionIndex) bool {
				return index.known && !index.unique && slices.Equal(index.columns, []string{column})
			}) {
				fail("model_key_routes requires a separate non-unique %s index", column)
			}
		}
	}
	for _, expected := range table.indexes {
		if !slices.Contains(snapshot.Indexes, expected.signature()) {
			fail("missing or altered statistics index %s.%s", table.name, expected.name)
		}
	}
	rows, err := model.DB.Table(table.name).Rows()
	if err != nil {
		fail("read full statistics row in %s: %v", table.name, err)
	}
	defer rows.Close()
	names, err := rows.Columns()
	if err != nil {
		fail("read statistics row columns in %s: %v", table.name, err)
	}
	if !rows.Next() {
		fail("statistics row missing in %s: %v", table.name, rows.Err())
	}
	values := make([]any, len(names))
	pointers := make([]any, len(names))
	for i := range values {
		pointers[i] = &values[i]
	}
	if err := rows.Scan(pointers...); err != nil {
		fail("scan statistics row in %s: %v", table.name, err)
	}
	for i, name := range names {
		if values[i] == nil {
			fail("unexpected NULL in %s.%s", table.name, name)
		}
		value := fmt.Sprint(values[i])
		if raw, ok := values[i].([]byte); ok {
			value = string(raw)
		}
		if _, boolean := table.values[name].(bool); boolean {
			parsed, err := strconv.ParseBool(value)
			if err != nil {
				fail("invalid stored boolean in %s.%s: %v", table.name, name, err)
			}
			value = strconv.FormatBool(parsed)
		}
		// PostgreSQL pads CHAR values; preserve the exact stored bytes in the
		// snapshot while checking the intended blank digest value separately.
		if expected, exists := table.values[name]; exists && strings.TrimRight(value, " ") != fmt.Sprint(expected) {
			fail("statistics fixture value changed in %s.%s", table.name, name)
		}
		if name == "id" {
			id, err := strconv.ParseInt(value, 10, 64)
			if err != nil || id <= 0 {
				fail("statistics ID is invalid in %s", table.name)
			}
		}
		snapshot.Row[name] = value
	}
	if rows.Next() || rows.Err() != nil {
		fail("expected exactly one statistics row in %s: %v", table.name, rows.Err())
	}
	return snapshot
}

func readPrimaryKey(table string) []string {
	return readMigrationPrimaryKey(model.DB, table)
}

func readMigrationPrimaryKey(db *gorm.DB, table string) []string {
	var columns []string
	var err error
	switch db.Dialector.Name() {
	case "mysql":
		err = db.Raw(`SELECT COLUMN_NAME FROM information_schema.KEY_COLUMN_USAGE
WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = ? AND CONSTRAINT_NAME = 'PRIMARY'
ORDER BY ORDINAL_POSITION`, table).Scan(&columns).Error
	case "postgres":
		err = db.Raw(`SELECT attribute.attname
FROM pg_catalog.pg_index AS index_meta
CROSS JOIN LATERAL unnest(index_meta.indkey) WITH ORDINALITY AS item(attnum, position)
JOIN pg_catalog.pg_attribute AS attribute ON attribute.attrelid = index_meta.indrelid AND attribute.attnum = item.attnum
WHERE index_meta.indrelid = to_regclass(?) AND index_meta.indisprimary
ORDER BY item.position`, table).Scan(&columns).Error
	case "sqlite":
		type primaryColumn struct {
			Name string
			PK   int
		}
		var info []primaryColumn
		// table comes only from fixed migration inventories.
		err = db.Raw("PRAGMA table_info(" + table + ")").Scan(&info).Error
		slices.SortFunc(info, func(a, b primaryColumn) int { return a.PK - b.PK })
		for _, column := range info {
			if column.PK > 0 {
				columns = append(columns, column.Name)
			}
		}
	default:
		fail("unsupported primary database dialect")
	}
	if err != nil {
		fail("read primary key of %s: %v", table, err)
	}
	return columns
}

func verifyUsageConstraints(table usageMigrationTable) {
	duplicate := maps.Clone(table.values)
	err := model.DB.Transaction(func(tx *gorm.DB) error { return tx.Table(table.name).Create(&duplicate).Error })
	var mysqlError *mysql.MySQLError
	var sqlState interface{ SQLState() string }
	var sqliteCode interface{ Code() int }
	duplicateRejected := errors.Is(err, gorm.ErrDuplicatedKey) ||
		(errors.As(err, &mysqlError) && mysqlError.Number == 1062) ||
		(errors.As(err, &sqlState) && sqlState.SQLState() == "23505") ||
		(errors.As(err, &sqliteCode) && (sqliteCode.Code() == 1555 || sqliteCode.Code() == 2067))
	if !duplicateRejected {
		fail("%s did not reject duplicate natural identity with a unique/primary-key error: %v", table.name, err)
	}
	keys := table.primary
	for _, index := range table.indexes {
		if index.unique {
			keys = index.columns
		}
	}
	rollback := errors.New("rollback distinct migration fixture")
	for _, key := range keys {
		row := maps.Clone(table.values)
		switch value := row[key].(type) {
		case int64:
			row[key] = value + 1
		case string:
			row[key] = strings.Repeat("9", len(value))
		default:
			fail("unsupported natural-key fixture column %s.%s", table.name, key)
		}
		err := model.DB.Transaction(func(tx *gorm.DB) error {
			if err := tx.Table(table.name).Create(&row).Error; err != nil {
				return err
			}
			return rollback
		})
		if !errors.Is(err, rollback) {
			fail("changing one identity component must permit a distinct %s row (%s): %v", table.name, key, err)
		}
	}
}

func readRedemptionIndexes() []redemptionIndex {
	return readMigrationIndexes(model.DB, "redemptions")
}

func readMigrationIndexes(db *gorm.DB, table string) []redemptionIndex {
	if db.Dialector.Name() == "postgres" {
		// Include primary/unique constraints, which GetIndexes filters out,
		// and retain key order and schema identity from PostgreSQL's catalog.
		var rows []struct {
			Name    string
			Unique  bool
			Valid   bool
			Partial bool
			Column  string
		}
		if err := db.Raw(`SELECT index_class.relname AS name, index_meta.indisunique AS "unique",
index_meta.indisvalid AS valid, index_meta.indpred IS NOT NULL AS partial, attribute.attname AS "column"
FROM pg_catalog.pg_index AS index_meta
JOIN pg_catalog.pg_class AS index_class ON index_class.oid = index_meta.indexrelid
CROSS JOIN LATERAL unnest(index_meta.indkey) WITH ORDINALITY AS item(attnum, position)
LEFT JOIN pg_catalog.pg_attribute AS attribute ON attribute.attrelid = index_meta.indrelid AND attribute.attnum = item.attnum
WHERE index_meta.indrelid = to_regclass(?)
ORDER BY index_class.relname, item.position`, table).Scan(&rows).Error; err != nil {
			fail("read all ordered %s indexes: %v", table, err)
		}
		var result []redemptionIndex
		for _, row := range rows {
			if !row.Valid || row.Partial || row.Column == "" {
				fail("invalid, partial or expression index is outside the migration contract: %s.%s", table, row.Name)
			}
			if len(result) == 0 || result[len(result)-1].name != row.Name {
				result = append(result, redemptionIndex{name: row.Name, unique: row.Unique, known: true})
			}
			result[len(result)-1].columns = append(result[len(result)-1].columns, row.Column)
		}
		return result
	}
	if db.Dialector.Name() == "sqlite" {
		var indexes []struct {
			Name    string
			Unique  bool
			Partial bool
		}
		if err := db.Raw(`SELECT name, "unique", partial FROM pragma_index_list(?) ORDER BY name`, table).Scan(&indexes).Error; err != nil {
			fail("read all %s SQLite indexes: %v", table, err)
		}
		result := make([]redemptionIndex, 0, len(indexes))
		for _, index := range indexes {
			var columns []string
			if err := db.Raw("SELECT name FROM pragma_index_info(?) ORDER BY seqno", index.Name).Scan(&columns).Error; err != nil {
				fail("read ordered %s.%s SQLite index columns: %v", table, index.Name, err)
			}
			if index.Partial || len(columns) == 0 || slices.Contains(columns, "") {
				fail("partial, empty or expression SQLite index is outside the migration contract: %s.%s", table, index.Name)
			}
			result = append(result, redemptionIndex{name: index.Name, columns: columns, unique: index.Unique, known: true})
		}
		return result
	}
	if db.Dialector.Name() != "mysql" {
		fail("unsupported migration index dialect: %s", db.Dialector.Name())
	}
	var rows []struct {
		Name       string
		NonUnique  bool
		ColumnName string
		Prefix     int
	}
	if err := db.Raw(`SELECT INDEX_NAME AS name, NON_UNIQUE AS non_unique,
COLUMN_NAME AS column_name, COALESCE(SUB_PART, 0) AS prefix
FROM information_schema.STATISTICS
WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = ?
ORDER BY INDEX_NAME, SEQ_IN_INDEX`, table).Scan(&rows).Error; err != nil {
		fail("read all ordered %s MySQL indexes: %v", table, err)
	}
	var result []redemptionIndex
	for _, row := range rows {
		if row.Prefix != 0 || row.ColumnName == "" {
			fail("prefix or expression MySQL index is outside the migration contract: %s.%s", table, row.Name)
		}
		if len(result) == 0 || result[len(result)-1].name != row.Name {
			result = append(result, redemptionIndex{name: row.Name, unique: !row.NonUnique, known: true})
		}
		result[len(result)-1].columns = append(result[len(result)-1].columns, row.ColumnName)
	}
	return result
}

func (index redemptionIndex) signature() string {
	columns := append([]string(nil), index.columns...)
	return fmt.Sprintf("%s|%t|%t|%s", index.name, index.unique, index.known, strings.Join(columns, ","))
}

func hasUniqueKeyIndex(indexes []redemptionIndex) bool {
	for _, index := range indexes {
		if index.unique && index.known && slices.Contains(index.columns, "key") {
			return true
		}
	}
	return false
}

func assertReleasedRow(rows map[string]model.Redemption, key, name string, quota int, createdTime int64) {
	row, ok := rows[key]
	if !ok {
		fail("released redemption %s is missing", key)
	}
	if row.UserId != 41 || row.Name != name || row.Status != common.RedemptionCodeStatusEnabled || row.Quota != quota || row.CreatedTime != createdTime {
		fail("released redemption %s changed: user=%d name=%q status=%d quota=%d created=%d", key, row.UserId, row.Name, row.Status, row.Quota, row.CreatedTime)
	}
}

func assertDuplicateKeyRejected() {
	duplicate := model.Redemption{
		UserId:      42,
		Key:         firstLegacyKey,
		Name:        "duplicate-key-check",
		Status:      common.RedemptionCodeStatusEnabled,
		Quota:       100,
		CreatedTime: 1_700_000_003,
	}
	if err := model.DB.Create(&duplicate).Error; err == nil {
		fail("duplicate redemption key was accepted")
	}
}

func seedReleasedAllocations() {
	owner := model.User{
		Username:    "migration-owner",
		DisplayName: "Migration owner",
		Password:    "disabled-fixture-not-a-password-hash",
		Role:        common.RoleCommonUser,
		Status:      common.UserStatusDisabled,
		AffCode:     "released-migration-owner",
		Quota:       1000,
		UsedQuota:   77,
		CreatedAt:   1_700_000_009,
	}
	if err := model.DB.Create(&owner).Error; err != nil {
		fail("seed disabled allocation owner: %v", err)
	}
	mapping := `{"alias":"Channel-Upstream","shared":"Shared-Upstream"}`
	channel := model.Channel{
		Type:         1,
		Status:       common.ChannelStatusEnabled,
		Name:         "released-allocation-migration",
		Key:          "migration-public-key\nmigration-bound-key\nmigration-empty-scope-key\nmigration-retired-key",
		Models:       "alias,shared,DeepSeek-R1",
		Group:        "default",
		UsedQuota:    77,
		CreatedTime:  1_700_000_010,
		ModelMapping: &mapping,
		ChannelInfo: model.ChannelInfo{
			IsMultiKey:             true,
			MultiKeySize:           4,
			MultiKeyUsers:          map[int]int{1: owner.Id},
			MultiKeyModels:         map[int][]string{1: {"DeepSeek-R1"}},
			MultiKeyScopeModes:     map[int]string{1: "allowlist", 2: "allowlist"},
			MultiKeyStatusList:     map[int]int{1: common.ChannelStatusManuallyDisabled, 2: common.ChannelStatusAutoDisabled},
			MultiKeyDisabledReason: map[int]string{1: "manual fixture", 2: "upstream fixture"},
			MultiKeyDisabledTime:   map[int]int64{1: 1_700_000_011, 2: 1_700_000_012},
		},
	}
	// Both APIs exist in the released source: this creates real allocations,
	// then retires one through the production transaction rather than inventing
	// a reconstructed allocation schema or assigning our own primary keys.
	if err := channel.Insert(); err != nil {
		fail("seed released channel allocations: %v", err)
	}
	updated, err := model.MutateChannelKeyEntries(context.Background(), channel.Id, channel.ChannelInfo.KeyEntryRevision,
		func(_ *gorm.DB, _ *model.Channel, entries []model.ChannelKeyEntry) ([]model.ChannelKeyEntry, []model.ChannelKeyEntry, error) {
			if len(entries) != 4 {
				return nil, nil, fmt.Errorf("expected four released allocations, got %d", len(entries))
			}
			entries[0].ConfigRevision = 3
			entries[1].ConfigRevision = 7
			entries[2].ConfigRevision = 9
			entries[3].MergedIntoId = entries[0].Id
			return entries[:3], entries[3:], nil
		})
	if err != nil {
		fail("seed released allocation revisions and retirement: %v", err)
	}
	var entries []model.ChannelKeyEntry
	if err := model.DB.Where("channel_id = ? AND retired_at = 0", channel.Id).Order("position, id").Find(&entries).Error; err != nil || len(entries) != 3 {
		fail("read seeded stable allocations: count=%d error=%v", len(entries), err)
	}
	if entries[0].ScopeMode != "all" || entries[0].ConfigRevision != 3 || entries[0].Status != common.ChannelStatusEnabled ||
		entries[1].BoundUserId != owner.Id || entries[1].ScopeMode != "allowlist" || entries[1].Models != `["DeepSeek-R1"]` ||
		entries[1].ConfigRevision != 7 || entries[1].Status != common.ChannelStatusManuallyDisabled ||
		entries[2].ScopeMode != "allowlist" || entries[2].Models != "[]" || entries[2].ConfigRevision != 9 || entries[2].Status != common.ChannelStatusAutoDisabled {
		fail("released APIs did not create the representative allocation state")
	}
	// Current-source fresh seeding exercises SQL NULL and explicit empty
	// inheritance too. Released sources without the column never name a new
	// struct field. Preserve a future protocol column only when it exists.
	columns, err := model.DB.Migrator().ColumnTypes("channel_key_entries")
	if err != nil {
		fail("inspect released allocation columns: %v", err)
	}
	for _, column := range columns {
		switch column.Name() {
		case "model_mapping":
			for i, entry := range entries {
				var value any = ""
				if i == 0 {
					value = nil
				}
				if err := model.DB.Table("channel_key_entries").Where("id = ?", entry.Id).Updates(map[string]any{"model_mapping": value}).Error; err != nil {
					fail("seed allocation inheritance: %v", err)
				}
			}
		case "name", "remark":
			// A current/future release can already store this text column. Keep
			// SQL NULL, explicit empty and a 255-rune Unicode value distinct.
			for i, entry := range entries {
				var value any = ""
				if i == 0 {
					value = nil
				} else if i == 1 {
					value = allocationUnicodeRemark()
					if column.Name() == "name" {
						value = allocationUnicodeName()
					}
				}
				result := model.DB.Table("channel_key_entries").Where("id = ? AND channel_id = ?", entry.Id, channel.Id).
					Updates(map[string]any{column.Name(): value})
				if result.Error != nil {
					fail("seed allocation %s: %v", column.Name(), result.Error)
				}
			}
		case "max_concurrent_requests":
			for i, entry := range entries {
				var value any
				if i == 1 {
					value = 0
				} else if i == 2 {
					value = 3
				}
				if err := model.DB.Table("channel_key_entries").Where("id = ?", entry.Id).Update("max_concurrent_requests", value).Error; err != nil {
					fail("seed allocation concurrency: %v", err)
				}
			}
		case "upstream_protocol":
			assertSeededUpstreamProtocolValues(channel.Id)
		}
	}

	// The released ledger APIs keep these fixtures coherent without activating
	// accounting or charging a wallet: historical usage, a reset, current-period
	// usage and a live hold all remain linked to the same stable allocation.
	scopes := []struct {
		kind model.ChannelBudgetScopeType
		id   int64
	}{
		{model.BudgetScopeChannel, int64(channel.Id)},
		{model.BudgetScopeKey, entries[0].Id},
	}
	for _, scope := range scopes {
		if _, err := model.SetChannelBudgetLimit(context.Background(), scope.kind, scope.id, 0, true, 1000); err != nil {
			fail("seed released budget limit: %v", err)
		}
	}
	selection := model.BudgetSelection{
		ChannelID: updated.Id, AllocationID: entries[0].Id, AllocationRevision: entries[0].ConfigRevision,
		UserID: owner.Id, Group: "default", ModelName: "alias",
	}
	for _, fixture := range []struct {
		attempt string
		reserve int64
		actual  int64
		settle  bool
	}{
		{"released-allocation-historical", 60, 45, true},
		{"released-allocation-current", 30, 17, true},
		{"released-allocation-live", 23, 0, false},
	} {
		reservation, err := model.ReserveChannelBudgets(context.Background(), model.BudgetReserveRequest{
			AttemptKey: fixture.attempt, Selection: selection, ReserveQuota: fixture.reserve,
			OwnerNode: "released-migration", ExpiresAt: 4_102_444_800,
		})
		if err != nil {
			fail("seed released budget reservation %s: %v", fixture.attempt, err)
		}
		if fixture.settle {
			if err := model.SettleChannelBudgets(context.Background(), model.BudgetSettleRequest{
				ReservationID: reservation.Id, Revision: 1, TotalActualQuota: fixture.actual, Final: true,
			}); err != nil {
				fail("seed released budget usage: %v", err)
			}
		}
		if fixture.attempt == "released-allocation-historical" {
			for _, scope := range scopes {
				if _, err := model.ResetChannelBudgetUsage(context.Background(), model.BudgetResetRequest{
					Scope: scope.kind, ScopeID: scope.id, ExpectedVersion: 1, OperationID: "released-reset-" + string(scope.kind),
				}); err != nil {
					fail("seed released budget reset history: %v", err)
				}
			}
		}
	}
	var accounts []model.ChannelBudgetAccount
	if err := model.DB.Where("channel_id = ?", channel.Id).Find(&accounts).Error; err != nil || len(accounts) != 2 {
		fail("read seeded budget accounts: count=%d error=%v", len(accounts), err)
	}
	for _, account := range accounts {
		if !account.Enabled || account.LimitQuota != 1000 || account.PeriodUsedQuota != 17 || account.LifetimeUsedQuota != 62 ||
			account.ReservedQuota != 23 || account.ResetEpoch != 1 || account.ConfigVersion != 2 {
			fail("released APIs did not create representative usage, reset and hold counters")
		}
	}

	// Released startup supports the shared relational audit log, but the
	// currently pinned release predates the outbox. Inspect optional storage
	// instead of referring to an AuditEventOutbox symbol absent in that source.
	audit := map[string]any{
		"event_id": "released-allocation-audit", "user_id": owner.Id, "username": owner.Username,
		"actor_role": owner.Role, "created_at": int64(1_700_000_020),
		"category": "operation", "action": "channel.multi_key_manage", "auth_method": "session",
		"method": "POST", "route": "/api/channel/multi_key/manage", "status": 200, "success": true,
		"request_id": "released-allocation-request", "content": "Allocation migration fixture", "other": "{}",
	}
	if err := model.DB.Table("audit_logs").Create(&audit).Error; err != nil {
		fail("seed released allocation audit: %v", err)
	}
	tables := []string{"users", "channels", "channel_key_entries", "channel_budget_accounts", "channel_budget_reservations", "channel_budget_reservation_items", "channel_budget_operations", "audit_logs"}
	if model.DB.Migrator().HasTable("audit_event_outbox") {
		outbox := map[string]any{
			"event_id": "released-allocation-outbox", "actor_user_id": owner.Id, "actor_username": owner.Username,
			"actor_role": owner.Role, "created_at": int64(1_700_000_021),
			"category": "operation", "action": "channel.multi_key_manage", "auth_method": "session",
			"method": "POST", "route": "/api/channel/multi_key/manage", "status": 200, "success": true,
			"request_id": "released-allocation-request", "content": "Allocation migration fixture", "params_json": "{}",
		}
		if err := model.DB.Table("audit_event_outbox").Create(&outbox).Error; err != nil {
			fail("seed supported allocation audit outbox: %v", err)
		}
		tables = append(tables, "audit_event_outbox")
	} else {
		fmt.Println("released source has no audit_event_outbox; retained audit coverage uses audit_logs")
	}
	manifest := allocationMigrationManifest{
		Version: 1, Database: string(common.MainDatabaseType()), Stage: "seeded",
		ChannelID: channel.Id, MappingEntryID: entries[0].Id,
	}
	for _, table := range tables {
		snapshot := readMigrationTable(table)
		assertMigrationConstraints(snapshot)
		assertMigrationTable(snapshot, readMigrationTable(table), 0)
		manifest.Released = append(manifest.Released, snapshot)
	}
	writeAllocationManifest(manifest)
	fmt.Printf("seeded stable allocations, ledger history/holds and audit; tables=%d mapping_entry=%d\n", len(tables), manifest.MappingEntryID)
}

func allocationManifestPath() string {
	path := os.Getenv("REDEMPTION_INDEX_MANIFEST")
	if path == "" {
		fail("REDEMPTION_INDEX_MANIFEST is required")
	}
	return path + ".allocations.json"
}

func writeAllocationManifest(manifest allocationMigrationManifest) {
	encoded, err := common.Marshal(manifest)
	if err != nil {
		fail("encode allocation migration manifest: %v", err)
	}
	path := allocationManifestPath()
	// A partial write cannot masquerade as a completed first verification.
	if err := os.WriteFile(path+".tmp", encoded, 0o600); err != nil {
		fail("write allocation migration manifest: %v", err)
	}
	if err := os.Rename(path+".tmp", path); err != nil {
		fail("publish allocation migration manifest: %v", err)
	}
}

func readMigrationTable(table string, expectedPrimary ...string) migrationTableSnapshot {
	return readMigrationTableFrom(model.DB, table, expectedPrimary...)
}

func readMigrationTableFrom(db *gorm.DB, table string, expectedPrimary ...string) migrationTableSnapshot {
	if len(expectedPrimary) == 0 {
		expectedPrimary = []string{"id"}
	}
	columns, err := db.Migrator().ColumnTypes(table)
	if err != nil {
		fail("inspect %s columns: %v", table, err)
	}
	result := migrationTableSnapshot{Table: table}
	for _, column := range columns {
		result.Columns = append(result.Columns, column.Name())
		if primary, known := column.PrimaryKey(); known && primary {
			result.PrimaryKeys = append(result.PrimaryKeys, column.Name())
		}
	}
	slices.Sort(result.Columns)
	slices.Sort(result.PrimaryKeys)
	if !slices.Equal(result.PrimaryKeys, expectedPrimary) {
		fail("%s must retain primary key %v; got %v", table, expectedPrimary, result.PrimaryKeys)
	}
	indexes, err := db.Migrator().GetIndexes(table)
	if err != nil {
		fail("inspect %s indexes: %v", table, err)
	}
	for _, index := range indexes {
		unique, uniqueKnown := index.Unique()
		primary, primaryKnown := index.PrimaryKey()
		result.Indexes = append(result.Indexes, migrationIndexSnapshot{
			Name: index.Name(), Columns: index.Columns(), Unique: unique, UniqueKnown: uniqueKnown,
			Primary: primary, PrimaryKnown: primaryKnown,
		})
	}
	if db.Dialector.Name() == "sqlite" {
		// GetIndexes omits UNIQUE-constraint autoindexes on this SQLite driver.
		// PRAGMA table functions retain those real constraints as well.
		var catalog []struct {
			Name     string
			IsUnique bool
			Origin   string
		}
		if err := db.Raw(`SELECT name, "unique" AS is_unique, origin FROM pragma_index_list(?) ORDER BY name`, table).Scan(&catalog).Error; err != nil {
			fail("inspect SQLite %s constraint/index catalog: %v", table, err)
		}
		result.Indexes = nil
		for _, index := range catalog {
			var columns []string
			if err := db.Raw("SELECT name FROM pragma_index_info(?) ORDER BY seqno", index.Name).Scan(&columns).Error; err != nil {
				fail("inspect SQLite %s index %s: %v", table, index.Name, err)
			}
			result.Indexes = append(result.Indexes, migrationIndexSnapshot{
				Name: index.Name, Columns: columns, Unique: index.IsUnique, UniqueKnown: true,
				Primary: index.Origin == "pk", PrimaryKnown: true,
			})
		}
	}
	if db.Dialector.Name() == "postgres" {
		// This pinned PostgreSQL driver's GetIndexes excludes constraint-backed
		// indexes and does not order composite columns. Read the real catalog
		// with ordinality so PK/UNIQUE constraints cannot disappear unnoticed.
		var catalog []struct {
			Name      string
			Columns   string
			IsUnique  bool
			IsPrimary bool
		}
		if err := db.Raw(`
SELECT index_class.relname AS name, index_meta.indisunique AS is_unique,
       index_meta.indisprimary AS is_primary,
       string_agg(attribute_meta.attname, ',' ORDER BY key_column.ordinality) AS columns
FROM pg_catalog.pg_index AS index_meta
JOIN pg_catalog.pg_class AS table_class ON table_class.oid = index_meta.indrelid
JOIN pg_catalog.pg_namespace AS namespace_meta ON namespace_meta.oid = table_class.relnamespace
JOIN pg_catalog.pg_class AS index_class ON index_class.oid = index_meta.indexrelid
CROSS JOIN LATERAL unnest(index_meta.indkey) WITH ORDINALITY AS key_column(attnum, ordinality)
JOIN pg_catalog.pg_attribute AS attribute_meta
  ON attribute_meta.attrelid = table_class.oid AND attribute_meta.attnum = key_column.attnum
WHERE namespace_meta.nspname = current_schema() AND table_class.relname = ?
GROUP BY index_class.relname, index_meta.indisunique, index_meta.indisprimary
ORDER BY index_class.relname`, table).Scan(&catalog).Error; err != nil {
			fail("inspect PostgreSQL %s constraint/index catalog: %v", table, err)
		}
		result.Indexes = nil
		for _, index := range catalog {
			result.Indexes = append(result.Indexes, migrationIndexSnapshot{
				Name: index.Name, Columns: strings.Split(index.Columns, ","), Unique: index.IsUnique, UniqueKnown: true,
				Primary: index.IsPrimary, PrimaryKnown: true,
			})
		}
	}
	slices.SortFunc(result.Indexes, func(a, b migrationIndexSnapshot) int { return strings.Compare(a.Name, b.Name) })

	// Read raw stored columns, including optional future fields. String/NULL
	// cells avoid float64 ID/quota loss when a JSON manifest crosses binaries.
	query := db.Table(table)
	if table == "audit_logs" {
		// The chain's single internal head is not a business event. Preserve
		// every business row exactly while allowing the lazy checkpoint.
		query = query.Where("event_id <> ?", "audit.chain.checkpoint")
	}
	for _, column := range expectedPrimary {
		query = query.Order(clause.OrderByColumn{Column: clause.Column{Name: column}})
	}
	rows, err := query.Rows()
	if err != nil {
		fail("read %s rows: %v", table, err)
	}
	defer rows.Close()
	names, err := rows.Columns()
	if err != nil {
		fail("read %s row columns: %v", table, err)
	}
	for rows.Next() {
		values := make([]sql.NullString, len(names))
		targets := make([]any, len(names))
		for i := range values {
			targets[i] = &values[i]
		}
		if err := rows.Scan(targets...); err != nil {
			fail("scan %s row: %v", table, err)
		}
		row := make(map[string]*string, len(names))
		for i, value := range values {
			if value.Valid {
				row[names[i]] = &value.String
			} else {
				row[names[i]] = nil
			}
		}
		result.Rows = append(result.Rows, row)
	}
	if err := rows.Err(); err != nil {
		fail("finish reading %s: %v", table, err)
	}
	if err := rows.Close(); err != nil {
		fail("close %s snapshot rows: %v", table, err)
	}
	return result
}

func assertMigrationTable(expected, actual migrationTableSnapshot, mappingID int64) {
	if expected.Table != actual.Table || !slices.Equal(expected.PrimaryKeys, actual.PrimaryKeys) || len(expected.Rows) != len(actual.Rows) {
		fail("%s rows or primary key changed across startup", expected.Table)
	}
	for _, index := range expected.Indexes {
		if !slices.ContainsFunc(actual.Indexes, func(candidate migrationIndexSnapshot) bool { return reflect.DeepEqual(index, candidate) }) {
			fail("%s lost or changed index %s", expected.Table, index.Name)
		}
	}
	for _, column := range expected.Columns {
		if !slices.Contains(actual.Columns, column) {
			fail("%s lost column %s", expected.Table, column)
		}
	}
	for i, row := range expected.Rows {
		for _, column := range expected.Columns {
			want := row[column]
			if expected.Table == "channel_key_entries" && column == "model_mapping" && mappingID > 0 &&
				row["id"] != nil && *row["id"] == strconv.FormatInt(mappingID, 10) {
				mapping := allocationLongMapping()
				want = &mapping
			}
			actualValue := actual.Rows[i][column]
			if expected.Table == "channel_key_entries" && column == "upstream_protocol" && (want == nil || *want == "") {
				if actualValue == nil || !slices.Contains(supportedUpstreamProtocols[:], *actualValue) {
					fail("channel_key_entries row %d has invalid normalized upstream_protocol", i)
				}
				continue
			}
			if !reflect.DeepEqual(want, actualValue) {
				fail("%s row %d column %s changed across startup", expected.Table, i, column)
			}
		}
	}
}

func allocationLongMapping() string {
	// Both names stay within the production 256-byte limit. Their exact case
	// and the complete object deliberately require more than VARCHAR(255).
	return `{"alias":"Key-Upstream","` + strings.Repeat("s", 200) + `":"` + strings.Repeat("T", 200) + `"}`
}

func allocationUnicodeRemark() string {
	// Exactly 255 Unicode characters, including a supplementary-plane rune
	// and intentional surrounding spaces. The UTF-8 payload exceeds 255 bytes.
	return " 备注: " + strings.Repeat("密钥🌟", 83) + " "
}

func allocationUnicodeName() string {
	return " 名称: " + strings.Repeat("密钥🌟", 83) + " "
}

func assertAndExerciseAllocationText(manifest allocationMigrationManifest, column, unicodeText string) {
	var released migrationTableSnapshot
	for _, table := range manifest.Released {
		if table.Table == "channel_key_entries" {
			released = table
			break
		}
	}
	if released.Table == "" {
		fail("released migration manifest has no channel_key_entries snapshot for %s", column)
	}
	if utf8.RuneCountInString(unicodeText) != 255 || len(unicodeText) <= 255 {
		fail("allocation %s fixture must exercise 255 Unicode characters beyond 255 bytes", column)
	}
	before := readMigrationTable("channel_key_entries")
	if !slices.Contains(before.Columns, column) {
		fail("current startup did not add channel_key_entries.%s", column)
	}
	// Copy every cell, then change only the two deliberately seeded text
	// cells. Unlike a generic column exception, this still checks all other
	// names/remarks and every ID, revision, mapping, protocol and history column.
	expected := before
	expected.Rows = make([]map[string]*string, len(before.Rows))
	seedNewColumn := manifest.Stage == "seeded" && !slices.Contains(released.Columns, column)
	updates := 0
	for i, row := range before.Rows {
		expected.Rows[i] = maps.Clone(row)
		if row["channel_id"] == nil || *row["channel_id"] != strconv.Itoa(manifest.ChannelID) {
			continue
		}
		if !seedNewColumn {
			continue
		}
		if row[column] != nil {
			fail("new %s column must preserve legacy allocation %v as SQL NULL", column, row["id"])
		}
		if row["retired_at"] == nil || *row["retired_at"] != "0" || row["position"] == nil {
			continue
		}
		var value string
		switch *row["position"] {
		case "1":
			value = unicodeText
		case "2":
			value = ""
		default:
			continue // The first allocation retains its actual legacy SQL NULL.
		}
		if row["id"] == nil {
			fail("allocation %s fixture has no stable ID", column)
		}
		result := model.DB.Table("channel_key_entries").Where("id = ? AND channel_id = ?", *row["id"], manifest.ChannelID).
			Updates(map[string]any{column: value})
		if result.Error != nil || result.RowsAffected != 1 {
			fail("write representative allocation %s: rows=%d error=%v", column, result.RowsAffected, result.Error)
		}
		expected.Rows[i][column] = &value
		updates++
	}
	if seedNewColumn && updates != 2 {
		fail("expected exactly two representative %s writes, got %d", column, updates)
	}
	current := readMigrationTable("channel_key_entries")
	assertMigrationTable(expected, current, 0)
	byID := make(map[string]*string)
	var nulls, empty, unicode int
	for _, row := range current.Rows {
		if row["channel_id"] == nil || *row["channel_id"] != strconv.Itoa(manifest.ChannelID) {
			continue
		}
		if row["id"] == nil {
			fail("allocation %s fixture lost its stable ID", column)
		}
		value := row[column]
		byID[*row["id"]] = value
		switch {
		case value == nil:
			nulls++
		case *value == "":
			empty++
		case *value == unicodeText:
			unicode++
		default:
			fail("allocation %s %s changed", *row["id"], column)
		}
	}
	if len(byID) != 4 || nulls == 0 || empty == 0 || unicode != 1 {
		fail("%s fixture lost NULL/empty/Unicode coverage: rows=%d null=%d empty=%d unicode=%d", column, len(byID), nulls, empty, unicode)
	}
	// Current JSON must expose legacy SQL NULL as the empty public string.
	// These symbols already exist in the release; never name .Name or .Remark.
	var entries []model.ChannelKeyEntry
	if err := model.DB.Where("channel_id = ?", manifest.ChannelID).Find(&entries).Error; err != nil || len(entries) != len(byID) {
		fail("read allocation %s projection: count=%d error=%v", column, len(entries), err)
	}
	for _, entry := range entries {
		raw, found := byID[strconv.FormatInt(entry.Id, 10)]
		if !found {
			fail("allocation %s projection changed stable ID %d", column, entry.Id)
		}
		want := ""
		if raw != nil {
			want = *raw
		}
		encoded, err := common.Marshal(entry)
		if err != nil {
			fail("encode allocation %s projection: %v", column, err)
		}
		var projection map[string]any
		if err := common.Unmarshal(encoded, &projection); err != nil {
			fail("decode allocation %s projection: %v", column, err)
		}
		got, present := projection[column].(string)
		if !present || got != want {
			fail("allocation %d %s JSON must retain the exact public string", entry.Id, column)
		}
	}
	fmt.Printf("verified allocation %s: nullable_TEXT=true unicode_characters=%d unicode_bytes=%d representative_updates=%d\n", column, utf8.RuneCountInString(unicodeText), len(unicodeText), updates)
}

func assertAndExerciseAllocationConcurrency(manifest allocationMigrationManifest) {
	var released migrationTableSnapshot
	for _, table := range manifest.Released {
		if table.Table == "channel_key_entries" {
			released = table
			break
		}
	}
	before := readMigrationTable("channel_key_entries")
	if !slices.Contains(before.Columns, "max_concurrent_requests") {
		fail("current startup did not add allocation concurrency")
	}
	columns, err := model.DB.Migrator().ColumnTypes("channel_key_entries")
	if err != nil {
		fail("inspect concurrency schema: %v", err)
	}
	for _, column := range columns {
		if column.Name() == "max_concurrent_requests" {
			nullable, known := column.Nullable()
			if !known || !nullable {
				fail("allocation concurrency must be nullable")
			}
		}
	}
	expected := before
	expected.Rows = make([]map[string]*string, len(before.Rows))
	seed := manifest.Stage == "seeded" && !slices.Contains(released.Columns, "max_concurrent_requests")
	updates := 0
	for i, row := range before.Rows {
		expected.Rows[i] = maps.Clone(row)
		if !seed || row["channel_id"] == nil || *row["channel_id"] != strconv.Itoa(manifest.ChannelID) {
			continue
		}
		if row["max_concurrent_requests"] != nil {
			fail("legacy allocation concurrency must start as SQL NULL")
		}
		if row["retired_at"] == nil || *row["retired_at"] != "0" || row["position"] == nil {
			continue
		}
		value := ""
		switch *row["position"] {
		case "1":
			value = "0"
		case "2":
			value = "3"
		default:
			continue
		}
		if row["id"] == nil {
			fail("concurrency fixture lost stable allocation ID")
		}
		result := model.DB.Table("channel_key_entries").Where("id = ? AND channel_id = ?", *row["id"], manifest.ChannelID).Update("max_concurrent_requests", value)
		if result.Error != nil || result.RowsAffected != 1 {
			fail("save allocation concurrency: rows=%d error=%v", result.RowsAffected, result.Error)
		}
		expected.Rows[i]["max_concurrent_requests"] = &value
		updates++
	}
	if seed && updates != 2 {
		fail("expected exactly two current concurrency writes, got %d", updates)
	}
	current := readMigrationTable("channel_key_entries")
	assertMigrationTable(expected, current, 0)
	var nulls, zero, positive int
	for _, row := range current.Rows {
		if row["channel_id"] == nil || *row["channel_id"] != strconv.Itoa(manifest.ChannelID) {
			continue
		}
		value := row["max_concurrent_requests"]
		switch {
		case value == nil:
			nulls++
		case *value == "0":
			zero++
		case *value == "3":
			positive++
		default:
			fail("unexpected allocation concurrency %s", *value)
		}
	}
	if nulls == 0 || zero != 1 || positive != 1 {
		fail("concurrency fixture lost inheritance/zero/positive: null=%d zero=%d positive=%d", nulls, zero, positive)
	}
	fmt.Printf("verified allocation concurrency: nullable=true inherited=%d unlimited=%d finite=%d writes=%d\n", nulls, zero, positive, updates)
}

func assertSeededUpstreamProtocolValues(channelID int) {
	columns, err := model.DB.Migrator().ColumnTypes("channel_key_entries")
	if err != nil {
		fail("inspect seeded upstream protocol column: %v", err)
	}
	hasProtocolColumn := false
	for _, column := range columns {
		if column.Name() == "upstream_protocol" {
			hasProtocolColumn = true
			break
		}
	}
	if !hasProtocolColumn {
		return
	}
	var entries []struct {
		ID               int64
		UpstreamProtocol sql.NullString
	}
	if err := model.DB.Table("channel_key_entries").Select("id, upstream_protocol").Where("channel_id = ?", channelID).Find(&entries).Error; err != nil {
		fail("read seeded upstream protocols: %v", err)
	}
	for _, entry := range entries {
		if !entry.UpstreamProtocol.Valid || entry.UpstreamProtocol.String == "" {
			continue
		}
		if !slices.Contains(supportedUpstreamProtocols[:], entry.UpstreamProtocol.String) {
			fail("released allocation %d has unsupported upstream protocol %q", entry.ID, entry.UpstreamProtocol.String)
		}
	}
}

func assertUpstreamProtocolSchema() {
	columns, err := model.DB.Migrator().ColumnTypes("channel_key_entries")
	if err != nil {
		fail("inspect current upstream protocol schema: %v", err)
	}
	for _, column := range columns {
		if column.Name() != "upstream_protocol" {
			continue
		}
		databaseType := strings.ToLower(strings.TrimSpace(column.DatabaseTypeName()))
		isVarchar := databaseType == "varchar" || databaseType == "character varying" ||
			strings.HasPrefix(databaseType, "varchar(") || strings.HasPrefix(databaseType, "character varying(")
		if !isVarchar {
			fail("upstream_protocol must be varchar(16); got %s", column.DatabaseTypeName())
		}
		length, lengthKnown := column.Length()
		if lengthKnown && length != 16 {
			fail("upstream_protocol must have length 16; got %d", length)
		}
		if !lengthKnown && !strings.HasSuffix(databaseType, "(16)") {
			fail("upstream_protocol length is not inspectable as 16; type=%s", column.DatabaseTypeName())
		}
		nullable, nullableKnown := column.Nullable()
		if !nullableKnown || nullable {
			fail("upstream_protocol must be NOT NULL; nullable=%t known=%t", nullable, nullableKnown)
		}
		defaultValue, defaultKnown := column.DefaultValue()
		if !defaultKnown || normalizeProtocolDefault(defaultValue) != upstreamProtocolInherit {
			fail("upstream_protocol must default to inherit; default=%q known=%t", defaultValue, defaultKnown)
		}
		return
	}
	fail("current startup did not add channel_key_entries.upstream_protocol")
}

func normalizeProtocolDefault(value string) string {
	value = strings.ToLower(strings.TrimSpace(value))
	if uncast, _, ok := strings.Cut(value, "::"); ok {
		value = uncast
	}
	return strings.TrimSpace(strings.Trim(value, " ()'\""))
}

type allocationProtocolRow struct {
	ID               int64
	Position         int
	RetiredAt        int64
	UpstreamProtocol sql.NullString
}

func releasedAllocationProtocol(table migrationTableSnapshot, id int64) (string, bool, bool) {
	if !slices.Contains(table.Columns, "upstream_protocol") {
		return "", false, false
	}
	for _, row := range table.Rows {
		if row["id"] == nil || *row["id"] != strconv.FormatInt(id, 10) {
			continue
		}
		value := row["upstream_protocol"]
		if value == nil || *value == "" {
			return "", true, false
		}
		if !slices.Contains(supportedUpstreamProtocols[:], *value) {
			fail("released allocation %d has unsupported upstream protocol %q", id, *value)
		}
		return *value, true, true
	}
	fail("released allocation %d is missing from its migration snapshot", id)
	return "", false, false
}

func assertAndExerciseUpstreamProtocols(manifest allocationMigrationManifest) {
	var releasedTable migrationTableSnapshot
	found := false
	for _, table := range manifest.Released {
		if table.Table == "channel_key_entries" {
			releasedTable = table
			found = true
			break
		}
	}
	if !found {
		fail("released migration manifest has no channel_key_entries snapshot")
	}
	var entries []allocationProtocolRow
	if err := model.DB.Table("channel_key_entries").Select("id, position, retired_at, upstream_protocol").
		Where("channel_id = ?", manifest.ChannelID).Order("position, id").Find(&entries).Error; err != nil || len(entries) != 4 {
		fail("read migrated upstream protocols: count=%d error=%v", len(entries), err)
	}

	legacy := make([]allocationProtocolRow, 0, len(entries))
	preserved := make(map[int64]string, len(entries))
	seen := make(map[string]bool, len(supportedUpstreamProtocols))
	for _, entry := range entries {
		previous, hadColumn, hadValue := releasedAllocationProtocol(releasedTable, entry.ID)
		want := upstreamProtocolInherit
		if hadColumn && hadValue {
			want = previous
			preserved[entry.ID] = previous
			seen[previous] = true
		} else {
			legacy = append(legacy, entry)
		}
		if !entry.UpstreamProtocol.Valid || entry.UpstreamProtocol.String != want {
			fail("allocation %d protocol normalization changed: got=%q valid=%t want=%q", entry.ID, entry.UpstreamProtocol.String, entry.UpstreamProtocol.Valid, want)
		}
	}

	written := make(map[int64]string, len(legacy))
	updates := 0
	for _, entry := range legacy {
		protocol := upstreamProtocolInherit
		for _, candidate := range supportedUpstreamProtocols {
			if !seen[candidate] {
				protocol = candidate
				break
			}
		}
		written[entry.ID] = protocol
		seen[protocol] = true
		if entry.UpstreamProtocol.Valid && entry.UpstreamProtocol.String == protocol {
			continue
		}
		result := model.DB.Table("channel_key_entries").Where("id = ? AND channel_id = ?", entry.ID, manifest.ChannelID).
			Updates(map[string]any{"upstream_protocol": protocol})
		if result.Error != nil || result.RowsAffected != 1 {
			fail("write representative allocation protocol: rows=%d error=%v", result.RowsAffected, result.Error)
		}
		updates++
	}

	if err := model.DB.Table("channel_key_entries").Select("id, upstream_protocol").
		Where("channel_id = ?", manifest.ChannelID).Find(&entries).Error; err != nil || len(entries) != 4 {
		fail("verify representative upstream protocols: count=%d error=%v", len(entries), err)
	}
	for _, entry := range entries {
		want, ok := written[entry.ID]
		if !ok {
			want = preserved[entry.ID]
		}
		if want == "" {
			want = upstreamProtocolInherit
		}
		if !entry.UpstreamProtocol.Valid || entry.UpstreamProtocol.String != want {
			fail("allocation %d protocol was not preserved after representative writes: got=%q valid=%t want=%q", entry.ID, entry.UpstreamProtocol.String, entry.UpstreamProtocol.Valid, want)
		}
	}
	fmt.Printf("verified upstream_protocol normalization and preserved protocols; representative_updates=%d\n", updates)
}

func verifyAllocationMigration() {
	encoded, err := os.ReadFile(allocationManifestPath())
	if err != nil {
		fail("read released allocation manifest: %v", err)
	}
	var manifest allocationMigrationManifest
	if err := common.Unmarshal(encoded, &manifest); err != nil {
		fail("decode released allocation manifest: %v", err)
	}
	if manifest.Version != 1 || manifest.Database != string(common.MainDatabaseType()) || manifest.ChannelID <= 0 || manifest.MappingEntryID <= 0 || len(manifest.Released) < 8 {
		fail("invalid allocation migration manifest identity")
	}
	if manifest.Stage != "seeded" && manifest.Stage != "first_verified" && manifest.Stage != "second_verified" {
		fail("invalid allocation migration stage %q", manifest.Stage)
	}
	if manifest.Stage == "seeded" {
		for _, released := range manifest.Released {
			assertMigrationTable(released, readMigrationTable(released.Table), 0)
		}
	}
	mappingID := int64(0)
	if manifest.Stage != "seeded" {
		mappingID = manifest.MappingEntryID
		if len(manifest.AfterFirst) != len(manifest.Released) {
			fail("first verification snapshot is incomplete")
		}
	}
	assertUpstreamProtocolSchema()
	verifyChannelHiddenMigration(manifest)
	columns, err := model.DB.Migrator().ColumnTypes("channel_key_entries")
	if err != nil {
		fail("inspect current allocation mapping: %v", err)
	}
	found := make(map[string]bool, 3)
	for _, column := range columns {
		name := column.Name()
		if name != "model_mapping" && name != "name" && name != "remark" {
			continue
		}
		found[name] = true
		nullable, known := column.Nullable()
		if !known || !nullable || !strings.EqualFold(column.DatabaseTypeName(), "text") {
			fail("allocation %s must be nullable TEXT; type=%s nullable=%t known=%t", name, column.DatabaseTypeName(), nullable, known)
		}
	}
	for _, name := range []string{"model_mapping", "name", "remark"} {
		if !found[name] {
			fail("current startup did not add allocation %s", name)
		}
	}
	assertAllocationMappings(manifest, mappingID != 0)
	if manifest.Stage == "seeded" {
		// Only the seeded -> first-current transition may seed representative
		// protocol values. The next startup must verify the saved first-current
		// snapshot without modifying those values.
		assertAndExerciseUpstreamProtocols(manifest)
		assertAndExerciseAllocationText(manifest, "name", allocationUnicodeName())
		assertAndExerciseAllocationText(manifest, "remark", allocationUnicodeRemark())
		assertAndExerciseAllocationConcurrency(manifest)
		beforeMapping := readMigrationTable("channel_key_entries")
		// Table maps update exactly one column and cannot accidentally rewrite
		// a current struct's default fields, protocol, revision or timestamps.
		result := model.DB.Table("channel_key_entries").Where("id = ? AND channel_id = ?", manifest.MappingEntryID, manifest.ChannelID).
			Updates(map[string]any{"model_mapping": allocationLongMapping()})
		if result.Error != nil || result.RowsAffected != 1 {
			fail("write long allocation mapping: rows=%d error=%v", result.RowsAffected, result.Error)
		}
		assertMigrationTable(beforeMapping, readMigrationTable("channel_key_entries"), manifest.MappingEntryID)
		assertAllocationMappings(manifest, true)
		for _, released := range manifest.Released {
			current := readMigrationTable(released.Table)
			assertMigrationTable(released, current, manifest.MappingEntryID)
			assertMigrationConstraints(current)
			assertMigrationTable(current, readMigrationTable(current.Table), 0)
			manifest.AfterFirst = append(manifest.AfterFirst, current)
		}
		manifest.Stage = "first_verified"
	} else {
		// No writes after first-current verification.
		assertAndExerciseAllocationText(manifest, "name", allocationUnicodeName())
		assertAndExerciseAllocationText(manifest, "remark", allocationUnicodeRemark())
		assertAndExerciseAllocationConcurrency(manifest)
		for _, first := range manifest.AfterFirst {
			current := readMigrationTable(first.Table)
			if first.Table == "channel_key_entries" {
				// Compare the persisted protocol values exactly before the generic
				// legacy-normalization comparison, which intentionally tolerates
				// empty values in the released snapshot.
				assertMigrationUpstreamProtocols(first, current)
			}
			if !slices.Equal(first.Columns, current.Columns) || !reflect.DeepEqual(first.Indexes, current.Indexes) {
				fail("%s schema changed on the second current startup", first.Table)
			}
			assertMigrationTable(first, current, 0)
			assertMigrationConstraints(current)
			assertMigrationTable(current, readMigrationTable(current.Table), 0)
		}
		manifest.Stage = "second_verified"
	}
	writeAllocationManifest(manifest)
	fmt.Printf("verified allocation migration stage=%s nullable_TEXT=true mapping_bytes=%d tables=%d\n", manifest.Stage, len(allocationLongMapping()), len(manifest.Released))
}

func verifyChannelHiddenMigration(manifest allocationMigrationManifest) {
	columns, err := model.DB.Migrator().ColumnTypes("channels")
	if err != nil {
		fail("inspect channel visibility schema: %v", err)
	}
	found := false
	for _, column := range columns {
		if column.Name() != "hidden" {
			continue
		}
		found = true
		nullable, known := column.Nullable()
		if !known || !nullable {
			fail("channels.hidden must support legacy NULL: nullable=%t known=%t", nullable, known)
		}
		if value, known := column.DefaultValue(); known && value != "" && !strings.EqualFold(value, "NULL") {
			fail("channels.hidden must not have a boolean database default: %q", value)
		}
	}
	if !found {
		fail("current startup did not add channels.hidden")
	}
	before := readMigrationTable("channels")
	var stored struct {
		Hidden sql.NullBool
	}
	if err := model.DB.Table("channels").Select("hidden").Where("id = ?", manifest.ChannelID).Take(&stored).Error; err != nil {
		fail("read migrated channel visibility: %v", err)
	}
	if stored.Hidden.Valid && stored.Hidden.Bool {
		fail("existing channel became hidden across startup")
	}
	// Filter numbers are the management query's stable wire-independent values.
	// This probe also compiles in the released checkout, where the additive
	// constants and Channel.Hidden field do not exist. Only current phases run it.
	for _, test := range []struct {
		name   string
		value  any
		hidden bool
	}{
		{name: "NULL", value: nil},
		{name: "false", value: false},
		{name: "true", value: true, hidden: true},
	} {
		// First startup exercises both legacy NULL and explicit boolean storage;
		// the second startup validates the persisted original without any writes.
		if manifest.Stage != "seeded" {
			break
		}
		if err := model.DB.Table("channels").Where("id = ?", manifest.ChannelID).Update("hidden", test.value).Error; err != nil {
			fail("write %s channel visibility: %v", test.name, err)
		}
		for _, filter := range []int{-1, -2, -3} {
			var count int64
			if err := model.ChannelSearchQueryFiltered(context.Background(), "", "", "", filter, -1).
				Where("id = ?", manifest.ChannelID).Count(&count).Error; err != nil {
				fail("query %s channel visibility filter %d: %v", test.name, filter, err)
			}
			want := int64(0)
			// All and the retired Not hidden selector exclude hidden channels.
			if filter == -2 && test.hidden || filter != -2 && !test.hidden {
				want = 1
			}
			if count != want {
				fail("%s channel visibility filter %d: got %d want %d", test.name, filter, count, want)
			}
		}
	}
	if manifest.Stage == "seeded" {
		var original any
		if stored.Hidden.Valid {
			original = stored.Hidden.Bool
		}
		if err := model.DB.Table("channels").Where("id = ?", manifest.ChannelID).Update("hidden", original).Error; err != nil {
			fail("restore original channel visibility: %v", err)
		}
	}
	var visible int64
	if err := model.ChannelSearchQueryFiltered(context.Background(), "", "", "", -3, -1).
		Where("id = ?", manifest.ChannelID).Count(&visible).Error; err != nil || visible != 1 {
		fail("existing channel is absent from Not hidden after startup: count=%d error=%v", visible, err)
	}
	assertMigrationTable(before, readMigrationTable("channels"), 0)
	fmt.Printf("verified channel visibility stage=%s nullable=true legacy_visible=true\n", manifest.Stage)
}

func assertMigrationUpstreamProtocols(expected, actual migrationTableSnapshot) {
	if expected.Table != "channel_key_entries" || actual.Table != "channel_key_entries" ||
		!slices.Contains(expected.Columns, "upstream_protocol") || !slices.Contains(actual.Columns, "upstream_protocol") {
		fail("first-current channel_key_entries snapshot lacks upstream_protocol")
	}
	if len(expected.Rows) != len(actual.Rows) {
		fail("channel_key_entries row count changed while checking upstream_protocol")
	}
	for i, expectedRow := range expected.Rows {
		id := expectedRow["id"]
		if id == nil {
			fail("first-current channel_key_entries row %d has no ID", i)
		}
		var actualRow map[string]*string
		for _, candidate := range actual.Rows {
			if candidate["id"] != nil && *candidate["id"] == *id {
				actualRow = candidate
				break
			}
		}
		if actualRow == nil || expectedRow["upstream_protocol"] == nil || actualRow["upstream_protocol"] == nil ||
			*expectedRow["upstream_protocol"] == "" || *actualRow["upstream_protocol"] != *expectedRow["upstream_protocol"] {
			var got *string
			if actualRow != nil {
				got = actualRow["upstream_protocol"]
			}
			fail("allocation %s upstream_protocol changed after first-current verification: got=%v want=%v", *id, got, expectedRow["upstream_protocol"])
		}
	}
}

func assertAllocationMappings(manifest allocationMigrationManifest, saved bool) {
	channel, err := model.GetChannelById(manifest.ChannelID, true)
	if err != nil {
		fail("read current allocation projection: %v", err)
	}
	reader, ok := any(channel).(allocationMappingReader)
	if !ok {
		fail("current source does not implement per-Key mapping inheritance")
	}
	var inherited map[string]string
	if err := common.UnmarshalJsonStr(channel.GetModelMapping(), &inherited); err != nil || len(inherited) != 2 {
		fail("channel mapping baseline is invalid: %v", err)
	}
	var entries []struct {
		ID           int64
		Position     int
		RetiredAt    int64
		ModelMapping sql.NullString
	}
	if err := model.DB.Table("channel_key_entries").Where("channel_id = ?", manifest.ChannelID).Order("position, id").Find(&entries).Error; err != nil || len(entries) != 4 {
		fail("read inherited allocation mappings: count=%d error=%v", len(entries), err)
	}
	seenTarget := false
	for _, entry := range entries {
		want := ""
		if entry.ID == manifest.MappingEntryID {
			seenTarget = true
			if saved {
				want = allocationLongMapping()
			}
		}
		if entry.ModelMapping.String != want || (want != "" && !entry.ModelMapping.Valid) {
			fail("allocation %d mapping did not preserve exact inheritance/override", entry.ID)
		}
		if entry.RetiredAt != 0 {
			continue
		}
		expected := maps.Clone(inherited)
		if want != "" {
			var override map[string]string
			if err := common.UnmarshalJsonStr(want, &override); err != nil {
				fail("decode expected allocation mapping: %v", err)
			}
			maps.Copy(expected, override)
		}
		effective, err := reader.GetModelMappingForKey(entry.Position)
		if err != nil {
			fail("resolve allocation %d inheritance: %v", entry.ID, err)
		}
		var actual map[string]string
		if err := common.UnmarshalJsonStr(effective, &actual); err != nil || !maps.Equal(expected, actual) {
			fail("allocation %d did not inherit unaffected channel rules: %v", entry.ID, err)
		}
	}
	if !seenTarget {
		fail("stable mapping allocation disappeared")
	}
}

func assertMigrationConstraints(snapshot migrationTableSnapshot) {
	assertMigrationConstraintsOn(model.DB, snapshot)
}

func assertMigrationConstraintsOn(db *gorm.DB, snapshot migrationTableSnapshot) {
	if len(snapshot.Rows) == 0 {
		fail("%s has no seeded migration rows", snapshot.Table)
	}
	constraints := []migrationIndexSnapshot{{Columns: snapshot.PrimaryKeys, Primary: true, Unique: true, UniqueKnown: true}}
	for _, index := range snapshot.Indexes {
		if index.PrimaryKnown && index.Primary {
			constraints[0] = index
		} else if index.UniqueKnown && index.Unique && !slices.ContainsFunc(constraints, func(existing migrationIndexSnapshot) bool {
			return slices.Equal(existing.Columns, index.Columns)
		}) {
			constraints = append(constraints, index)
		}
	}
	for i, constraint := range constraints {
		var source map[string]*string
		for _, row := range snapshot.Rows {
			if !slices.ContainsFunc(constraint.Columns, func(column string) bool { return row[column] == nil }) {
				source = row
				break
			}
		}
		if source == nil {
			// SQL unique indexes permit multiple NULLs. The schema snapshot
			// still checks such indexes; there is no non-NULL identity to copy.
			continue
		}
		duplicate := make(map[string]any, len(source))
		for column, value := range source {
			if value == nil {
				duplicate[column] = nil
			} else {
				duplicate[column] = *value
			}
		}
		if !constraint.Primary {
			for _, column := range snapshot.PrimaryKeys {
				delete(duplicate, column)
			}
		}
		// Isolate this constraint from other unique fields, so rejection by
		// a different index cannot hide a lost uniqueness guarantee.
		for j, other := range constraints {
			if i == j || other.Primary {
				continue
			}
			for _, column := range other.Columns {
				if slices.Contains(constraint.Columns, column) {
					continue
				}
				value := source[column]
				if value != nil {
					if number, err := strconv.ParseInt(*value, 10, 64); err == nil && number >= 0 && number < 1_000_000 {
						duplicate[column] = number + 1_000_000
					} else {
						duplicate[column] = fmt.Sprintf("probe_%d_%d", i, j)
					}
				}
				break
			}
		}
		accepted := fmt.Errorf("unexpected duplicate accepted")
		err := db.Session(&gorm.Session{Logger: logger.Discard}).Transaction(func(tx *gorm.DB) error {
			if err := tx.Table(snapshot.Table).Create(&duplicate).Error; err != nil {
				return err
			}
			return accepted // Roll back even a broken uniqueness constraint.
		})
		if err == nil || err == accepted {
			fail("%s accepted duplicate constraint %s (%v)", snapshot.Table, constraint.Name, constraint.Columns)
		}
		message := strings.ToLower(err.Error())
		if !strings.Contains(message, "unique constraint failed") && !strings.Contains(message, "duplicate entry") && !strings.Contains(message, "duplicate key value") {
			fail("%s duplicate check failed for a non-uniqueness reason: %v", snapshot.Table, err)
		}
		if db.Dialector.Name() == "sqlite" {
			for _, column := range constraint.Columns {
				if !strings.Contains(message, strings.ToLower(snapshot.Table+"."+column)) {
					fail("%s duplicate was rejected by a different constraint: %v", snapshot.Table, err)
				}
			}
		} else if !slices.ContainsFunc(snapshot.Indexes, func(index migrationIndexSnapshot) bool {
			// Equivalent unique indexes may coexist in an imported baseline;
			// engines may report either name for the same protected identity.
			return index.UniqueKnown && index.Unique && slices.Equal(index.Columns, constraint.Columns) &&
				index.Name != "" && strings.Contains(message, strings.ToLower(index.Name))
		}) {
			fail("%s duplicate did not exercise constraint %s: %v", snapshot.Table, constraint.Name, err)
		}
	}
}

// This probe also builds against the previous released checkout. Use physical
// names/maps only; encryption behavior is verified separately by the real
// ProxyStore matrix. These opaque synthetic v1 cells assert exact preservation,
// not that a schema probe itself has authenticated or decrypted their contents.
func verifyProxyStoreMigration(phase string, shared bool, logTables []string) {
	path := os.Getenv("REDEMPTION_INDEX_MANIFEST") + ".proxy-store.json"
	tables := []string{"proxies", "proxy_subscriptions", "proxy_nodes"}
	previous := proxyStoreMigrationManifest{}
	first := strings.HasSuffix(phase, "-first")
	initial := phase == "seed" || phase == "fresh-first"
	if initial {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			fail("proxy first phase requires a new manifest")
		}
	} else {
		encoded, err := os.ReadFile(path)
		if err != nil || common.Unmarshal(encoded, &previous) != nil {
			fail("read previous proxy store manifest")
		}
		expectedStage := "first_verified"
		if phase == "upgrade-first" {
			expectedStage = "released_seeded"
		}
		if previous.Version != 1 || previous.Database != string(common.MainDatabaseType()) || previous.Stage != expectedStage ||
			(len(previous.Tables) != 0 && len(previous.Tables) != len(tables)) || len(previous.Columns) != len(previous.Tables) ||
			!first && len(previous.Tables) != len(tables) {
			fail("invalid proxy store manifest identity or phase")
		}
	}
	current := proxyStoreMigrationManifest{Version: 1, Database: string(common.MainDatabaseType()), Stage: "first_verified", Columns: map[string][]requestErrorMonitorMigrationColumnSnapshot{}}
	for i, table := range tables {
		if !shared && slices.Contains(logTables, table) {
			fail("proxy store table must exist only in primary database: %s", table)
		}
		if !model.DB.Migrator().HasTable(table) {
			if phase != "seed" {
				fail("current startup did not create %s", table)
			}
			continue
		}
		snapshot := readMigrationTable(table)
		columns := readRequestErrorMonitorMigrationColumns(table)
		if len(previous.Tables) != 0 {
			before := previous.Tables[i]
			if before.Table != table || len(previous.Columns[table]) != len(before.Columns) {
				fail("incomplete proxy store manifest")
			}
			assertMigrationTable(before, snapshot, 0)
			for _, column := range previous.Columns[table] {
				if !slices.Contains(columns, column) {
					fail("proxy migration changed existing column metadata: %s.%s", table, column.Name)
				}
			}
			if !first && (!reflect.DeepEqual(before, snapshot) || !slices.Equal(previous.Columns[table], columns)) {
				fail("second proxy startup changed rows, schema, defaults or indexes in %s", table)
			}
		}
		if phase != "seed" {
			required := []string{"name", "name_key", "protocol", "host", "port", "username", "password", "status", "expires_at", "fallback_mode", "backup_proxy_id", "expiry_warn_days", "node_id", "deleted_at"}
			secretColumn := "password"
			if table == "proxy_subscriptions" {
				required = []string{"name", "source", "url", "groups", "node_count", "last_fetched_at", "deleted_at"}
				secretColumn = "url"
			} else if table == "proxy_nodes" {
				required = []string{"subscription_id", "name", "name_key", "type", "server", "port", "config", "supported", "listener_port", "enabled", "sync_status", "sync_error", "deleted_at"}
				secretColumn = "config"
			}
			for _, name := range required {
				if !slices.Contains(snapshot.Columns, name) {
					fail("proxy migration is missing %s.%s", table, name)
				}
			}
			for _, column := range columns {
				if column.Name == secretColumn && !strings.EqualFold(column.DatabaseType, "text") {
					fail("proxy secret column must retain TEXT storage: %s.%s", table, column.Name)
				}
				if table == "proxies" && column.Name == "name_key" && (!column.NullableKnown || !column.Nullable) {
					fail("deleted proxy names must release nullable exact-name identity")
				}
			}
			uniqueColumns := []string{"name_key"}
			if table == "proxy_nodes" {
				uniqueColumns = []string{"subscription_id", "name_key"}
			}
			if table != "proxy_subscriptions" && !slices.ContainsFunc(snapshot.Indexes, func(index migrationIndexSnapshot) bool {
				return index.UniqueKnown && index.Unique && slices.Equal(index.Columns, uniqueColumns)
			}) {
				fail("proxy exact-name identity must retain its unique index: %s", table)
			}
		}
		current.Tables = append(current.Tables, snapshot)
		current.Columns[table] = columns
	}
	if len(current.Tables) != 0 && len(current.Tables) != len(tables) {
		fail("proxy startup must create the complete three-table store")
	}
	seed := len(current.Tables) == len(tables) && (phase == "seed" || first && len(previous.Tables) == 0)
	if seed {
		for _, snapshot := range current.Tables {
			if len(snapshot.Rows) != 0 {
				fail("first proxy startup must not invent proxy inventory")
			}
		}
		// GORM allocates every primary ID before its cross-table references are
		// stored. Opaque synthetic envelopes exercise byte preservation only.
		subscription := map[string]any{"name": "migration subscription", "source": "url", "url": "v1:c3ludGhldGljLXNvdXJjZS1lbnZlbG9wZQ==", "node_count": 1, "groups": `[{"name":"select","proxies":["migration node"]}]`, "created_time": int64(1700000000), "updated_time": int64(1700000000)}
		if model.DB.Table("proxy_subscriptions").Create(&subscription).Error != nil {
			fail("seed proxy subscription migration state")
		}
		var subscriptionID int
		if model.DB.Table("proxy_subscriptions").Select("id").Where("name = ?", "migration subscription").Scan(&subscriptionID).Error != nil || subscriptionID <= 0 {
			fail("read generated proxy subscription identity")
		}
		nodeNameKey := fmt.Sprintf("%x", sha256.Sum256([]byte("migration node")))
		node := map[string]any{"subscription_id": subscriptionID, "name": "migration node", "name_key": nodeNameKey, "type": "vmess", "server": "synthetic.invalid", "port": 443, "config": "v1:c3ludGhldGljLW5vZGUtZW52ZWxvcGU=", "supported": true, "enabled": false, "sync_status": "disabled", "created_time": int64(1700000000), "updated_time": int64(1700000001)}
		if model.DB.Table("proxy_nodes").Create(&node).Error != nil {
			fail("seed proxy node migration state")
		}
		var nodeID int
		if model.DB.Table("proxy_nodes").Select("id").Where("subscription_id = ? AND name_key = ?", subscriptionID, nodeNameKey).Scan(&nodeID).Error != nil || nodeID <= 0 {
			fail("read generated proxy node identity")
		}
		for _, name := range []string{"migration backup", "migration primary"} {
			row := map[string]any{"name": name, "name_key": fmt.Sprintf("%x", sha256.Sum256([]byte(name))), "protocol": "socks5", "host": "synthetic.invalid", "port": 1080, "username": "synthetic-user", "password": "v1:c3ludGhldGljLXBhc3N3b3JkLWVudmVsb3Bl", "status": "disabled", "expires_at": int64(1900000000), "fallback_mode": "none", "expiry_warn_days": 0, "created_time": int64(1700000000), "updated_time": int64(1700000001)}
			if name == "migration primary" {
				var backupID int
				if model.DB.Table("proxies").Select("id").Where("name = ?", "migration backup").Scan(&backupID).Error != nil || backupID <= 0 {
					fail("read generated backup proxy identity")
				}
				row["backup_proxy_id"], row["fallback_mode"], row["node_id"] = backupID, "proxy", nodeID
			}
			if model.DB.Table("proxies").Create(&row).Error != nil {
				fail("seed proxy migration state")
			}
		}
		for i, table := range tables {
			current.Tables[i] = readMigrationTable(table)
		}
	}
	for _, snapshot := range current.Tables {
		assertMigrationConstraints(snapshot)
		if !reflect.DeepEqual(snapshot, readMigrationTable(snapshot.Table)) || !slices.Equal(current.Columns[snapshot.Table], readRequestErrorMonitorMigrationColumns(snapshot.Table)) {
			fail("proxy constraint probe changed rows or schema: %s", snapshot.Table)
		}
	}
	if phase == "seed" {
		current.Stage = "released_seeded"
	}
	if initial || first {
		encoded, err := common.Marshal(current)
		if err != nil || os.WriteFile(path+".tmp", encoded, 0o600) != nil || os.Rename(path+".tmp", path) != nil {
			fail("write proxy migration manifest")
		}
	}
	fmt.Printf("verified proxy store phase=%s tables=%d primary_only=true exact_envelopes_references_indexes_preserved=true\n", phase, len(current.Tables))

}

// Physical names/maps keep this probe buildable in the actual previous release.
// Old binaries ignore the new table; current startup must create it exactly once
// and preserve complete synthetic rows, ciphertext, indexes and nullable fields.
func verifyAccountStoreMigration(phase string, shared bool, logTables []string) {
	const table = "accounts"
	path := os.Getenv("REDEMPTION_INDEX_MANIFEST") + ".accounts.json"
	if !shared && slices.Contains(logTables, table) {
		fail("account store must exist only in the primary database")
	}
	exists := model.DB.Migrator().HasTable(table)
	if phase == "seed" {
		var snapshot *migrationTableSnapshot
		if exists {
			current := readMigrationTable(table)
			snapshot = &current
		}
		encoded, err := common.Marshal(snapshot)
		if err != nil || os.WriteFile(path, encoded, 0o600) != nil {
			fail("write released account store manifest")
		}
		return
	}
	if !exists {
		fail("current startup did not create accounts")
	}
	first := strings.HasSuffix(phase, "-first")
	before := readMigrationTable(table)
	var previous *migrationTableSnapshot
	if phase != "fresh-first" {
		encoded, err := os.ReadFile(path)
		if err != nil || common.Unmarshal(encoded, &previous) != nil {
			fail("read prior account store manifest")
		}
	}
	if previous != nil {
		assertMigrationTable(*previous, before, 0)
		if !first && !reflect.DeepEqual(*previous, before) {
			fail("second account startup changed rows, schema or indexes")
		}
	}
	for _, column := range []string{"credentials", "extra", "import_data", "usage_snapshot"} {
		if !slices.Contains(before.Columns, column) {
			fail("account store is missing %s", column)
		}
	}
	for _, column := range readRequestErrorMonitorMigrationColumns(table) {
		if slices.Contains([]string{"schedulable", "auto_pause_on_expired"}, column.Name) && column.DefaultKnown && column.DefaultValue != "" && !strings.EqualFold(column.DefaultValue, "NULL") {
			fail("account business booleans must not have database defaults")
		}
	}
	if first {
		row := map[string]any{
			"name": "migration-synthetic-account", "notes": "retained", "platform": "anthropic", "type": "oauth",
			"credentials": "v1:c3ludGhldGljLW1pZ3JhdGlvbi1jaXBoZXJ0ZXh0", "extra": "{\"large\":9007199254740993}",
			"import_data": "v1:c3ludGhldGljLWltcG9ydA==", "concurrency": 0, "priority": 0, "rate_multiplier": 0,
			"status": "disabled", "schedulable": false, "auto_pause_on_expired": false, "expires_at": int64(1900000000),
			"usage_snapshot":   "{\"error_class\":\"auth\",\"message\":\"Access token expired\"}",
			"usage_fetched_at": int64(1700000000), "created_time": int64(1700000000), "updated_time": int64(1700000001),
		}
		if err := model.DB.Table(table).Create(&row).Error; err != nil {
			fail("seed synthetic account migration row: %v", err)
		}
		current := readMigrationTable(table)
		assertMigrationConstraints(current)
		encoded, err := common.Marshal(current)
		if err != nil || os.WriteFile(path, encoded, 0o600) != nil {
			fail("write first account store manifest")
		}
	}
	fmt.Printf("verified account store phase=%s primary_only=true row_ciphertext_indexes_preserved=true\n", phase)
}

// The probe also builds inside the released checkout. Use physical options and
// a local fixture codec rather than importing newly introduced CPA/secret-box
// symbols. The fixture never contacts CPA and contains only synthetic values.
func verifyCPASettingsMigration(phase string, shared bool, logTables []string) {
	manifestPath := os.Getenv("REDEMPTION_INDEX_MANIFEST") + ".cpa.json"
	const purpose = "options/cpa.management_key"
	const syntheticKey = "synthetic-released-cpa-key-only"
	const baseURL = "https://cpa-migration.example.test"
	const stateJSON = `{"revision":"11111111-1111-4111-8111-111111111111","auth_failed_at":1700000000,"lease_id":"22222222-2222-4222-8222-222222222222","lease_until":1700000001000,"probe_after":1700000060000}`
	initial := phase == "seed" || phase == "fresh-first"
	if initial {
		if _, err := os.Stat(manifestPath); !os.IsNotExist(err) {
			fail("CPA first migration phase requires an unused manifest")
		}
	}
	before := readMigrationTable("options", "key")
	var previous migrationTableSnapshot
	if !initial {
		encoded, err := os.ReadFile(manifestPath)
		if err != nil || common.Unmarshal(encoded, &previous) != nil {
			fail("read CPA settings migration manifest")
		}
		// Other migrations own other option rows. Compare the whole schema and
		// each exact CPA row without permitting their values to drift.
		if !slices.Equal(previous.Columns, before.Columns) || !reflect.DeepEqual(previous.Indexes, before.Indexes) || !slices.Equal(previous.PrimaryKeys, before.PrimaryKeys) {
			fail("CPA options schema/index identity changed across startup")
		}
		currentRows := make([]map[string]*string, 0, 4)
		for _, row := range before.Rows {
			if row["key"] != nil && strings.HasPrefix(*row["key"], "cpa.") {
				currentRows = append(currentRows, row)
			}
		}
		if !reflect.DeepEqual(previous.Rows, currentRows) {
			fail("CPA sealed settings or pending/rejected gate changed across startup")
		}
	} else {
		for _, row := range before.Rows {
			if row["key"] != nil && strings.HasPrefix(*row["key"], "cpa.") {
				fail("fresh CPA fixture unexpectedly exists")
			}
		}
		secret := []byte("synthetic-cpa-migration-master-key")
		defer clear(secret)
		// HKDF-SHA256 extract + one 32-byte expand block, matching the stable
		// v1 envelope; the standard HMAC/cipher primitives exist in old Go too.
		extract := hmac.New(sha256.New, make([]byte, sha256.Size))
		_, _ = extract.Write(secret)
		prk := extract.Sum(nil)
		defer clear(prk)
		expand := hmac.New(sha256.New, prk)
		_, _ = expand.Write([]byte("new-api/secret-box/v1/" + purpose))
		_, _ = expand.Write([]byte{1})
		key := expand.Sum(nil)
		defer clear(key)
		block, err := aes.NewCipher(key)
		if err != nil {
			fail("construct synthetic CPA migration cipher")
		}
		box, err := cipher.NewGCM(block)
		if err != nil {
			fail("construct synthetic CPA migration AEAD")
		}
		nonce := make([]byte, box.NonceSize())
		if _, err := rand.Read(nonce); err != nil {
			fail("generate synthetic CPA migration nonce")
		}
		sealed := "v1:" + base64.StdEncoding.EncodeToString(box.Seal(nonce, nonce, []byte(syntheticKey), []byte(purpose)))
		for _, option := range []model.Option{{Key: "cpa.base_url", Value: baseURL}, {Key: "cpa.management_key", Value: sealed}, {Key: "cpa.auth_failed_at", Value: "1700000000"}, {Key: "cpa.dispatch_state", Value: stateJSON}} {
			if model.DB.Session(&gorm.Session{Logger: logger.Discard}).Create(&option).Error != nil {
				fail("persist synthetic CPA migration option")
			}
		}
		before = readMigrationTable("options", "key")
		previous = before
		previous.Rows = make([]map[string]*string, 0, 4)
		for _, row := range before.Rows {
			if row["key"] != nil && strings.HasPrefix(*row["key"], "cpa.") {
				previous.Rows = append(previous.Rows, row)
			}
		}
		encoded, err := common.Marshal(previous)
		if err != nil || os.WriteFile(manifestPath, encoded, 0o600) != nil {
			fail("write CPA migration manifest")
		}
	}
	if !shared && slices.Contains(logTables, "options") {
		var count int64
		if err := model.LOG_DB.Table("options").Where(map[string]any{"key": []string{"cpa.base_url", "cpa.management_key", "cpa.auth_failed_at", "cpa.dispatch_state"}}).Count(&count).Error; err != nil || count != 0 {
			fail("CPA settings must never be copied to separate LOG_DB")
		}
	}
	fmt.Printf("verified CPA settings phase=%s sealed_value_and_pending_rejected_gate_preserved=true primary_only=true\n", phase)
}

// Keep this additive inventory probe buildable in releases before account
// imports existed. All secret-bearing rows are synthetic physical fixtures.
func verifyAccountProxyEscrowMigration(phase string, shared bool, logTables []string) {
	const table = "account_proxy_escrows"
	path := os.Getenv("REDEMPTION_INDEX_MANIFEST") + ".account-proxy-escrows.json"
	if !shared && slices.Contains(logTables, table) {
		fail("account proxy escrow must exist only in the primary database")
	}
	exists := model.DB.Migrator().HasTable(table)
	if phase == "seed" {
		var snapshot *migrationTableSnapshot
		if exists {
			current := readMigrationTable(table)
			snapshot = &current
		}
		encoded, err := common.Marshal(snapshot)
		if err != nil || os.WriteFile(path, encoded, 0o600) != nil {
			fail("write released account proxy escrow manifest")
		}
		return
	}
	if !exists {
		fail("current startup did not create account proxy escrow")
	}
	first := strings.HasSuffix(phase, "-first")
	before := readMigrationTable(table)
	var previous *migrationTableSnapshot
	if phase != "fresh-first" {
		encoded, err := os.ReadFile(path)
		if err != nil || common.Unmarshal(encoded, &previous) != nil {
			fail("read prior account proxy escrow manifest")
		}
	}
	if previous != nil {
		assertMigrationTable(*previous, before, 0)
		if !first && !reflect.DeepEqual(*previous, before) {
			fail("second startup changed account proxy escrow rows, schema or indexes")
		}
	}
	for _, name := range []string{"key_fingerprint", "payload", "created_time"} {
		if !slices.Contains(before.Columns, name) {
			fail("account proxy escrow is missing %s", name)
		}
	}
	for _, column := range readRequestErrorMonitorMigrationColumns(table) {
		if column.Name == "payload" && !strings.EqualFold(column.DatabaseType, "text") {
			fail("account proxy escrow payload must use TEXT")
		}
	}
	if !slices.ContainsFunc(before.Indexes, func(index migrationIndexSnapshot) bool {
		return index.UniqueKnown && index.Unique && slices.Equal(index.Columns, []string{"key_fingerprint"})
	}) {
		fail("account proxy escrow must retain unique keyed identity")
	}
	if first {
		row := map[string]any{"key_fingerprint": strings.Repeat("a", 64), "payload": "v1:" + strings.Repeat("b", 60000), "created_time": int64(1700000000)}
		if model.DB.Table(table).Create(&row).Error != nil {
			fail("seed synthetic account proxy escrow migration row")
		}
		current := readMigrationTable(table)
		assertMigrationConstraints(current)
		if !reflect.DeepEqual(current, readMigrationTable(table)) {
			fail("account proxy escrow constraint probe changed the stored row")
		}
		encoded, err := common.Marshal(current)
		if err != nil || os.WriteFile(path, encoded, 0o600) != nil {
			fail("write first account proxy escrow manifest")
		}
	}
	fmt.Printf("verified account proxy escrow phase=%s primary_only=true ciphertext_identity_preserved=true\n", phase)
}

// The probe also runs in the actual previous release, so this verifier names
// only the physical table and columns and reuses the generic snapshot helpers.
// `channel_model_fingerprints` is a primary-only table with a digest primary key,
// no foreign key and no credential, prompt or reply text.
func verifyChannelModelFingerprintMigration(phase string, shared bool, logTables []string) {
	const table = "channel_model_fingerprints"
	path := os.Getenv("REDEMPTION_INDEX_MANIFEST") + ".channel-model-fingerprints.json"
	if !shared && slices.Contains(logTables, table) {
		fail("channel model fingerprints must exist only in the primary database")
	}
	exists := model.DB.Migrator().HasTable(table)
	if phase == "seed" {
		// A released binary predates the table: record its absence so the first
		// current startup is checked as a real upgrade rather than a fresh create.
		var snapshot *migrationTableSnapshot
		if exists {
			current := readMigrationTable(table, "pair_key")
			snapshot = &current
		}
		encoded, err := common.Marshal(snapshot)
		if err != nil || os.WriteFile(path, encoded, 0o600) != nil {
			fail("write released channel model fingerprint manifest")
		}
		return
	}
	if !exists {
		fail("current startup did not create channel_model_fingerprints")
	}
	first := strings.HasSuffix(phase, "-first")
	before := readMigrationTable(table, "pair_key")
	var previous *migrationTableSnapshot
	if phase != "fresh-first" {
		encoded, err := os.ReadFile(path)
		if err != nil || common.Unmarshal(encoded, &previous) != nil {
			fail("read prior channel model fingerprint manifest")
		}
	}
	if previous != nil {
		// An upgraded database must keep every sample the released binary stored.
		assertMigrationTable(*previous, before, 0)
		if !first && !reflect.DeepEqual(*previous, before) {
			fail("second startup changed channel model fingerprint rows, schema or indexes")
		}
	}
	for _, column := range []string{
		"pair_key", "channel_id", "model_name", "run_id", "job_id", "configuration_digest",
		"key_entry_id", "key_revision", "source", "effective_upstream_model",
		"requested_probability", "requested_match_percent", "top_matched_model",
		"top_probability", "top_match_percent", "is_routed_mismatch",
		"sampled_at", "status", "error_code", "created_at", "updated_at",
	} {
		if !slices.Contains(before.Columns, column) {
			fail("channel model fingerprints is missing %s", column)
		}
	}
	for _, index := range []struct {
		name    string
		columns []string
	}{
		{name: "ix_channel_fingerprint_channel_model", columns: []string{"channel_id"}},
		{name: "ix_channel_fingerprint_fresh", columns: []string{"sampled_at", "status"}},
	} {
		if !slices.ContainsFunc(before.Indexes, func(candidate migrationIndexSnapshot) bool {
			return candidate.Name == index.name && slices.Equal(candidate.Columns, index.columns)
		}) {
			fail("channel model fingerprints lost index %s", index.name)
		}
	}
	for _, column := range readRequestErrorMonitorMigrationColumns(table) {
		if column.Name == "pair_key" && column.AutoIncrementKnown && column.AutoIncrement {
			// The digest identity is supplied by the writer, never generated.
			fail("channel model fingerprints pair_key must not auto-increment")
		}
	}
	if first {
		// One bounded synthetic row proves the declared bounds insert on every
		// dialect and that the digest primary key rejects a duplicate. The row is
		// secret-free: no channel credential, prompt, reply or upstream URL.
		pairKey := strings.Repeat("0", 64)
		var existing []map[string]any
		if err := model.DB.Table(table).Where("pair_key = ?", pairKey).Find(&existing).Error; err != nil || len(existing) != 0 {
			fail("synthetic channel model fingerprint identity is not free")
		}
		row := map[string]any{
			"pair_key": pairKey, "channel_id": 2000000001, "model_name": "migration-synthetic-model",
			"run_id": strings.Repeat("a", 64), "job_id": "migration-synthetic-job",
			"configuration_digest": strings.Repeat("b", 64), "key_entry_id": int64(1), "key_revision": int64(1),
			"source": "upstream", "effective_upstream_model": "migration-synthetic-model",
			"requested_probability": 0.5, "requested_match_percent": 50,
			"top_matched_model": "migration-synthetic-model", "top_probability": 0.5, "top_match_percent": 50,
			"is_routed_mismatch": false, "sampled_at": int64(1900000000), "status": "completed",
			"error_code": "", "created_at": int64(1700000000), "updated_at": int64(1700000001),
		}
		if err := model.DB.Table(table).Create(&row).Error; err != nil {
			fail("seed synthetic channel model fingerprint migration row: %v", err)
		}
		current := readMigrationTable(table, "pair_key")
		assertMigrationConstraints(current)
		encoded, err := common.Marshal(current)
		if err != nil || os.WriteFile(path, encoded, 0o600) != nil {
			fail("write first channel model fingerprint manifest")
		}
	}
	fmt.Printf("verified channel model fingerprint phase=%s primary_only=true digest_primary_key_preserved=true\n", phase)
}

func fail(format string, args ...any) {
	fmt.Fprintf(os.Stderr, format+"\n", args...)
	os.Exit(1)
}
