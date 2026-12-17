package service

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"io"
	"math"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"

	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// RestoreOpsBackup replaces the primary database contents with an encrypted,
// authenticated archive. The caller holds the global maintenance lock and has
// created the pre-restore safety snapshot. Pausing request traffic is the
// controller's job and happens only after the read-only precheck succeeds.
//
// The restore is organised so a failure never leaves half a restore:
//
//	precheck (no database writes): checksum, container and key, full chunk
//	  authentication, manifest and column compatibility, and the database
//	  capabilities a committed restore needs (MySQL ALTER privilege to move
//	  AUTO_INCREMENT). A failure leaves the database untouched and the process
//	  state (options, caches, request raw writer) intact.
//	transaction: all tables are emptied (children first) and rows inserted
//	  (parents first) in bounded batches inside one transaction on a pinned
//	  connection. SQLite disables foreign keys on that connection and restores
//	  the original session setting in a non-cancelled context afterwards;
//	  MySQL does the same with SESSION foreign_key_checks; PostgreSQL uses
//	  SET LOCAL session_replication_role inside the transaction. When the
//	  session state cannot be restored the connection is discarded by
//	  replacing the pool (ReopenMainDB) so a connection with checks disabled
//	  can never be reused.
//	post-commit: sequences advance to MAX(id)+1 using the real owning
//	  sequence (pg_get_serial_sequence), sqlite_sequence, or ALTER TABLE for
//	  MySQL.
//
// Sessions, auth flows, signing key epochs and runtime instance rows are not
// in archives, so a restore never re-enables a logged-out session or a
// consumed one-time proof.

type opsBackupRestorePlan struct {
	Manifest  OpsBackupManifest
	Tables    []opsBackupTablePlan
	ArchiveID string
	KeyID     string
}

type opsBackupTablePlan struct {
	Table   string
	Rows    int64
	Columns []string
}

// OpsBackupRestorePrecheck validates an archive against the current server
// without modifying any data. It returns a fixed state code ("" when the
// archive can be restored): checksum_mismatch, corrupt, tampered, key states
// or a compatibility code.
func OpsBackupRestorePrecheck(ctx context.Context, archiveID, expectedSHA256, password string) (*opsBackupRestorePlan, string) {
	if model.DB == nil {
		return nil, "storage_unavailable"
	}
	if !opsBackupSupportedDatabase() {
		return nil, "dialect_unsupported"
	}
	if state := OpsBackupVerifyReadable(ctx, archiveID, expectedSHA256, password); state != "" {
		return nil, state
	}
	file, _, err := model.OpenOpsBackupArchive(archiveID)
	if err != nil {
		return nil, "missing"
	}
	defer file.Close()
	plan, err := readOpsBackupPlan(ctx, file, archiveID, password)
	if err != nil {
		return nil, opsBackupRestoreErrorState(err)
	}
	if err := precheckOpsBackupRestoreCapabilities(ctx, model.DB, common.MainDatabaseType(), plan); err != nil {
		switch {
		case errors.Is(err, ErrOpsBackupRestoreForbidden):
			return nil, "permission_denied"
		case errors.Is(err, ErrOpsBackupArchiveTable):
			return nil, "incompatible_schema"
		default:
			return nil, "database_unavailable"
		}
	}
	return plan, ""
}

func opsBackupRestoreErrorState(err error) string {
	switch {
	case errors.Is(err, ErrOpsBackupArchiveChecksum):
		return "checksum_mismatch"
	case errors.Is(err, ErrOpsBackupArchiveVersion):
		return "unsupported_version"
	case errors.Is(err, ErrOpsBackupArchiveTable):
		return "incompatible_schema"
	case errors.Is(err, ErrOpsBackupArchiveCorrupt):
		return "tampered"
	case errors.Is(err, ErrOpsBackupPasswordRequired):
		return "password_wrong"
	case errors.Is(err, ErrOpsBackupKeyMissing):
		return "key_file_missing"
	case errors.Is(err, ErrOpsBackupKeyInvalid):
		return "key_mismatch"
	case errors.Is(err, ErrOpsBackupKeyNotFound):
		return "key_not_configured"
	case errors.Is(err, model.ErrOpsBackupNotFound):
		return "missing"
	default:
		return "corrupt"
	}
}

// RestoreOpsBackup replaces the primary database contents. It runs the full
// precheck first; nothing is written when the precheck fails.
func RestoreOpsBackup(ctx context.Context, id, expectedSHA256 string) error {
	return RestoreOpsBackupWithPassword(ctx, id, expectedSHA256, OpsBackupPassword())
}

// RestoreOpsBackupWithPassword is RestoreOpsBackup with an explicit password.
func RestoreOpsBackupWithPassword(ctx context.Context, id, expectedSHA256, password string) error {
	plan, state := OpsBackupRestorePrecheck(ctx, id, expectedSHA256, password)
	if state != "" {
		return ErrOpsBackupArchiveInvalid
	}
	return restoreOpsBackupPlan(ctx, id, password, plan)
}

// RestoreOpsBackupPrechecked runs the restore for a plan produced by
// OpsBackupRestorePrecheck earlier in the same maintenance window.
func RestoreOpsBackupPrechecked(ctx context.Context, id, password string, plan *opsBackupRestorePlan) error {
	if plan == nil {
		return ErrOpsBackupArchiveInvalid
	}
	return restoreOpsBackupPlan(ctx, id, password, plan)
}

func restoreOpsBackupPlan(ctx context.Context, id, password string, plan *opsBackupRestorePlan) error {
	file, _, err := model.OpenOpsBackupArchive(id)
	if err != nil {
		return err
	}
	defer file.Close()
	return restoreOpsBackupFromFile(ctx, model.DB, common.MainDatabaseType(), id, file, password, plan)
}

// OpsBackupRestorePlan is the validated, read-only plan of one archive.\ntype OpsBackupRestorePlan = opsBackupRestorePlan\n\n// restoreOpsBackupFromFile replaces the data of database from an authenticated
// archive file that was already prechecked.
func restoreOpsBackupFromFile(ctx context.Context, database *gorm.DB, dbType common.DatabaseType, archiveID string, file *os.File, password string, plan *opsBackupRestorePlan) error {
	if file == nil || plan == nil {
		return ErrOpsBackupArchiveInvalid
	}
	head := make([]byte, opsBackupHeaderSize)
	if _, err := io.ReadFull(file, head); err != nil {
		return ErrOpsBackupArchiveInvalid
	}
	if password == "" {
		password = OpsBackupPassword()
	}
	dataKey, env, _, err := OpsBackupKeyState(archiveID, head, password)
	if err != nil {
		return ErrOpsBackupArchiveInvalid
	}
	aead, err := opsBackupArchiveAEAD(dataKey)
	if err != nil {
		return ErrOpsBackupArchiveInvalid
	}
	if _, err := file.Seek(int64(opsBackupHeaderSize), io.SeekStart); err != nil {
		return ErrOpsBackupArchiveInvalid
	}
	stream, err := openOpsBackupArchiveStream(newOpsBackupOpenReader(file, archiveID, env, aead))
	if err != nil {
		return ErrOpsBackupArchiveInvalid
	}
	defer stream.Close()
	return replaceOpsBackupData(ctx, database, dbType, plan, stream, password)
}

// opsBackupArchiveStream exposes the inner gzip tar of an authenticated
// stream.
type opsBackupArchiveStream struct {
	tr *tar.Reader
	gz *gzip.Reader
}

func (a *opsBackupArchiveStream) Close() {
	if a.gz != nil {
		_ = a.gz.Close()
	}
}

func openOpsBackupArchiveStream(plain io.Reader) (*opsBackupArchiveStream, error) {
	gz, err := gzip.NewReader(bufio.NewReaderSize(plain, 64*1024))
	if err != nil {
		return nil, ErrOpsBackupArchiveInvalid
	}
	return &opsBackupArchiveStream{gz: gz, tr: tar.NewReader(gz)}, nil
}

// readOpsBackupPlan authenticates the whole stream, reads the manifest and
// validates every table's column set against the live schema.
func readOpsBackupPlan(ctx context.Context, file *os.File, archiveID, password string) (*opsBackupRestorePlan, error) {
	_ = ctx
	head := make([]byte, opsBackupHeaderSize)
	if _, err := io.ReadFull(file, head); err != nil {
		return nil, ErrOpsBackupArchiveInvalid
	}
	dataKey, env, _, err := OpsBackupKeyState(archiveID, head, password)
	if err != nil {
		return nil, err
	}
	aead, err := opsBackupArchiveAEAD(dataKey)
	if err != nil {
		return nil, err
	}
	seekData := func() error {
		_, err := file.Seek(int64(opsBackupHeaderSize), io.SeekStart)
		return err
	}
	if err := seekData(); err != nil {
		return nil, ErrOpsBackupArchiveInvalid
	}
	// Authentication pass: every chunk must verify before the plan is built.
	if _, err := io.Copy(io.Discard, newOpsBackupOpenReader(file, archiveID, env, aead)); err != nil {
		return nil, ErrOpsBackupArchiveCorrupt
	}
	if err := seekData(); err != nil {
		return nil, ErrOpsBackupArchiveInvalid
	}
	stream, err := openOpsBackupArchiveStream(newOpsBackupOpenReader(file, archiveID, env, aead))
	if err != nil {
		return nil, err
	}
	defer stream.Close()
	var manifest *OpsBackupManifest
	entries := map[string]int{}
	sizes := map[string]int64{}
	for {
		header, err := stream.tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, ErrOpsBackupArchiveInvalid
		}
		if !header.FileInfo().Mode().IsRegular() || strings.Contains(header.Name, "..") {
			return nil, ErrOpsBackupArchiveInvalid
		}
		switch {
		case header.Name == opsBackupManifestName:
			if header.Size > opsBackupMaxManifestSize {
				return nil, ErrOpsBackupArchiveInvalid
			}
			body, err := io.ReadAll(io.LimitReader(stream.tr, opsBackupMaxManifestSize+1))
			if err != nil || len(body) > opsBackupMaxManifestSize {
				return nil, ErrOpsBackupArchiveInvalid
			}
			var parsed OpsBackupManifest
			if err := common.Unmarshal(body, &parsed); err != nil {
				return nil, ErrOpsBackupArchiveInvalid
			}
			manifest = &parsed
		case strings.HasPrefix(header.Name, opsBackupDataPrefix) && strings.HasSuffix(header.Name, ".jsonl"):
			name := strings.TrimSuffix(strings.TrimPrefix(header.Name, opsBackupDataPrefix), ".jsonl")
			entries[name]++
			sizes[name] = header.Size
		default:
			return nil, ErrOpsBackupArchiveInvalid
		}
	}
	if manifest == nil {
		return nil, ErrOpsBackupArchiveInvalid
	}
	if err := validateOpsBackupManifest(manifest, archiveID); err != nil {
		return nil, err
	}
	models := opsBackupModelByName()
	order := opsBackupOrder()
	position := make(map[string]int, len(order))
	for i, name := range order {
		position[name] = i
	}
	plan := &opsBackupRestorePlan{Manifest: *manifest}
	for _, table := range manifest.Tables {
		if entries[table.Name] != 1 {
			return nil, ErrOpsBackupArchiveInvalid
		}
		index, ok := position[table.Name]
		if !ok {
			return nil, ErrOpsBackupArchiveTable
		}
		_ = index
		info := models[table.Name]
		columns := manifest.Columns[table.Name]
		if len(columns) == 0 {
			return nil, ErrOpsBackupArchiveInvalid
		}
		if err := validateOpsBackupColumns(columns, info); err != nil {
			return nil, err
		}
		plan.Tables = append(plan.Tables, opsBackupTablePlan{Table: table.Name, Rows: table.Rows, Columns: columns})
	}
	// Restore order: parents first in declared order.
	for i := 1; i < len(plan.Tables); i++ {
		for j := i; j > 0 && position[plan.Tables[j-1].Table] > position[plan.Tables[j].Table]; j-- {
			plan.Tables[j-1], plan.Tables[j] = plan.Tables[j], plan.Tables[j-1]
		}
	}
	// Second pass: every encrypted value must authenticate under the archive
	// key before the restore touches the database. A value that was copied
	// between columns, tables or archives fails here.
	if err := seekData(); err != nil {
		return nil, ErrOpsBackupArchiveInvalid
	}
	verifyStream, err := openOpsBackupArchiveStream(newOpsBackupOpenReader(file, archiveID, env, aead))
	if err != nil {
		return nil, err
	}
	defer verifyStream.Close()
	archiveAAD := opsBackupArchiveAAD(archiveID, env.KeyID)
	for {
		header, err := verifyStream.tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, ErrOpsBackupArchiveInvalid
		}
		if !strings.HasPrefix(header.Name, opsBackupDataPrefix) || !strings.HasSuffix(header.Name, ".jsonl") {
			continue
		}
		table := strings.TrimSuffix(strings.TrimPrefix(header.Name, opsBackupDataPrefix), ".jsonl")
		columns, ok := manifest.Columns[table]
		if !ok {
			return nil, ErrOpsBackupArchiveInvalid
		}
		scanner := bufio.NewScanner(verifyStream.tr)
		scanner.Buffer(make([]byte, 64*1024), opsBackupMaxLineBytes)
		var count int64
		for scanner.Scan() {
			line := bytes.TrimSpace(scanner.Bytes())
			if len(line) == 0 {
				continue
			}
			row, err := decodeOpsBackupRow(line)
			if err != nil {
				return nil, ErrOpsBackupArchiveInvalid
			}
			if len(row) != len(columns) {
				return nil, ErrOpsBackupArchiveInvalid
			}
			for _, column := range columns {
				cell, ok := row[column]
				if !ok {
					return nil, ErrOpsBackupArchiveInvalid
				}
				if cell[0] != "e" {
					continue
				}
				sealed, ok := cell[1].(string)
				if !ok {
					return nil, ErrOpsBackupArchiveInvalid
				}
				if _, err := opsBackupDecryptValue(aead, archiveAAD, table, column, sealed); err != nil {
					return nil, err
				}
			}
			count++
		}
		if err := scanner.Err(); err != nil {
			return nil, ErrOpsBackupArchiveInvalid
		}
		entry, _ := manifestTableEntry(manifest, table)
		if count != entry.Rows {
			return nil, ErrOpsBackupArchiveInvalid
		}
	}
	plan.ArchiveID = archiveID
	plan.KeyID = manifest.KeyID
	return plan, nil
}

// validateOpsBackupColumns accepts every column the model declares plus every
// column the live table still has (an upgraded table may keep older columns;
// the export copies what the database reports, so the restore must accept the
// same set).
func validateOpsBackupColumns(columns []string, info *opsBackupModelInfo) error {
	if info == nil {
		return ErrOpsBackupArchiveTable
	}
	known := make(map[string]bool, len(info.Columns))
	for _, column := range info.Columns {
		known[column] = true
	}
	for _, column := range opsBackupLiveColumns(info.Table) {
		known[column] = true
	}
	seen := make(map[string]bool, len(columns))
	for _, column := range columns {
		if !known[column] || seen[column] || !opsBackupIdentPattern.MatchString(column) {
			return ErrOpsBackupArchiveTable
		}
		seen[column] = true
	}
	return nil
}

// opsBackupLiveColumns reports the columns the live database exposes for a
// table, or nil when the table or the database is not available.
func opsBackupLiveColumns(table string) []string {
	if model.DB == nil || !model.DB.Migrator().HasTable(table) {
		return nil
	}
	columnTypes, err := model.DB.Migrator().ColumnTypes(table)
	if err != nil {
		return nil
	}
	out := make([]string, 0, len(columnTypes))
	for _, columnType := range columnTypes {
		name := strings.Trim(strings.ToLower(columnType.Name()), "`\"")
		if name != "" && opsBackupIdentPattern.MatchString(name) {
			out = append(out, name)
		}
	}
	return out
}

// precheckOpsBackupRestoreCapabilities verifies, before data is touched, the
// database capabilities a committed restore relies on. MySQL reports a
// missing ALTER privilege here instead of failing after the transaction
// committed. PostgreSQL sequence ownership is resolved after commit through
// pg_get_serial_sequence, so a missing sequence is simply absent, not an
// error.
func precheckOpsBackupRestoreCapabilities(ctx context.Context, database *gorm.DB, dbType common.DatabaseType, plan *opsBackupRestorePlan) error {
	if database == nil {
		return model.ErrProxyStorage
	}
	if dbType != common.DatabaseTypeMySQL {
		return nil
	}
	models := opsBackupModelByName()
	needsAlter := false
	for _, table := range plan.Tables {
		if models[table.Table].AutoID != "" && table.Rows > 0 {
			needsAlter = true
			break
		}
	}
	if !needsAlter {
		return nil
	}
	rows, err := database.WithContext(ctx).Raw("SHOW GRANTS FOR CURRENT_USER()").Rows()
	if err != nil {
		return err
	}
	defer rows.Close()
	canAlter := false
	columns, err := rows.Columns()
	if err != nil {
		return err
	}
	for rows.Next() {
		values := make([]any, len(columns))
		pointers := make([]any, len(columns))
		for i := range values {
			pointers[i] = &values[i]
		}
		if err := rows.Scan(pointers...); err != nil {
			return err
		}
		for _, value := range values {
			grant := ""
			switch typed := value.(type) {
			case string:
				grant = typed
			case []byte:
				grant = string(typed)
			}
			upper := strings.ToUpper(grant)
			if strings.Contains(upper, "ALL PRIVILEGES") || strings.Contains(upper, "ALTER") {
				canAlter = true
			}
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if !canAlter {
		return ErrOpsBackupRestoreForbidden
	}
	return nil
}

// ---------------------------------------------------------------------------
// Data replacement
// ---------------------------------------------------------------------------

// replaceOpsBackupData streams the archive into per-table spool files after
// verifying each table's row count and SHA-256, then replaces the data in one
// transaction on one pinned connection.
func replaceOpsBackupData(ctx context.Context, database *gorm.DB, dbType common.DatabaseType, plan *opsBackupRestorePlan, stream *opsBackupArchiveStream, password string) error {
	if database == nil {
		return model.ErrProxyStorage
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	models := opsBackupModelByName()
	spoolDir, err := os.MkdirTemp("", "ops-backup-restore-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(spoolDir) }()

	spools := make(map[string]string, len(plan.Tables))
	checksums := make(map[string]string, len(plan.Tables))
	wanted := make(map[string]opsBackupTablePlan, len(plan.Tables))
	for _, table := range plan.Tables {
		entry, ok := manifestTableEntry(&plan.Manifest, table.Table)
		if !ok {
			return ErrOpsBackupArchiveInvalid
		}
		wanted[table.Table] = table
		checksums[table.Table] = entry.SHA256
	}
	for {
		header, nextErr := stream.tr.Next()
		if errors.Is(nextErr, io.EOF) {
			break
		}
		if nextErr != nil {
			return ErrOpsBackupArchiveInvalid
		}
		if !header.FileInfo().Mode().IsRegular() || strings.Contains(header.Name, "..") {
			return ErrOpsBackupArchiveInvalid
		}
		if !strings.HasPrefix(header.Name, opsBackupDataPrefix) || !strings.HasSuffix(header.Name, ".jsonl") {
			if _, err := io.Copy(io.Discard, stream.tr); err != nil {
				return ErrOpsBackupArchiveInvalid
			}
			continue
		}
		name := strings.TrimSuffix(strings.TrimPrefix(header.Name, opsBackupDataPrefix), ".jsonl")
		table, ok := wanted[name]
		if !ok || spools[name] != "" {
			return ErrOpsBackupArchiveInvalid
		}
		path, err := spoolOpsBackupTable(stream.tr, spoolDir, table, header.Size)
		if err != nil {
			return err
		}
		spools[table.Table] = path
	}
	for _, table := range plan.Tables {
		if spools[table.Table] == "" {
			return ErrOpsBackupArchiveInvalid
		}
		if err := verifyOpsBackupSpool(spools[table.Table], checksums[table.Table]); err != nil {
			return err
		}
	}

	// The archive key is derived again for the restore transaction so every
	// encrypted value is decrypted value by value as it is inserted. The
	// precheck already proved the whole archive authenticates; this is the
	// second, authoritative read.
	restoreAEAD, restoreAAD, err := resolveRestoreAEAD(plan, password)
	if err != nil {
		return err
	}
	return database.WithContext(ctx).Connection(func(conn *gorm.DB) error {
		restoreFK, err := disableOpsBackupForeignKeys(ctx, conn, dbType)
		if err != nil {
			return err
		}
		restoreState := func() error {
			// The session state is restored in a context that the request
			// cannot cancel. The controller reopens the pool after a restore,
			// which discards every connection regardless.
			releaseCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
			defer cancel()
			return restoreFK(releaseCtx, conn)
		}
		txErr := conn.Transaction(func(tx *gorm.DB) error {
			if dbType == common.DatabaseTypePostgreSQL {
				if err := tx.Exec("SET LOCAL session_replication_role = replica").Error; err != nil {
					return err
				}
			}
			for i := len(plan.Tables) - 1; i >= 0; i-- {
				table := plan.Tables[i].Table
				if err := tx.Session(&gorm.Session{Logger: logger.Discard}).Exec("DELETE FROM " + quoteBackupIdent(dbType, table)).Error; err != nil {
					return err
				}
				var remaining int64
				_ = tx.Session(&gorm.Session{Logger: logger.Discard}).Raw("SELECT COUNT(*) FROM " + quoteBackupIdent(dbType, table)).Scan(&remaining).Error
				if remaining != 0 {
				}
			}
			for _, table := range plan.Tables {
				if err := insertOpsBackupSpool(tx, dbType, table, models[table.Table], spools[table.Table], restoreAEAD, restoreAAD); err != nil {
					return err
				}
			}
			return nil
		})
		if txErr != nil {
			if restoreErr := restoreState(); restoreErr != nil {
				return ErrOpsBackupConflict
			}
			return txErr
		}
		seqErr := advanceOpsBackupSequences(ctx, conn, dbType, plan, models)
		stateErr := restoreState()
		if stateErr != nil {
			return ErrOpsBackupConflict
		}
		if seqErr != nil {
			// The data is committed; only the sequence advance failed. Report it
			// as a post-commit conflict so the caller does not claim failure of
			// the restore itself.
			return ErrOpsBackupConflict
		}
		return nil
	})
}

func manifestTableEntry(manifest *OpsBackupManifest, table string) (OpsBackupManifestTable, bool) {
	for _, entry := range manifest.Tables {
		if entry.Name == table {
			return entry, true
		}
	}
	return OpsBackupManifestTable{}, false
}

// disableOpsBackupForeignKeys turns foreign-key checks off on the pinned
// connection for the restore transaction and returns a function that restores
// the original session setting. PostgreSQL relies on SET LOCAL inside the
// transaction, so its restore function is a no-op.
func disableOpsBackupForeignKeys(ctx context.Context, conn *gorm.DB, dbType common.DatabaseType) (func(context.Context, *gorm.DB) error, error) {
	switch dbType {
	case common.DatabaseTypeSQLite:
		var original int
		if err := conn.WithContext(ctx).Raw("PRAGMA foreign_keys").Scan(&original).Error; err != nil {
			return nil, err
		}
		if err := conn.WithContext(ctx).Exec("PRAGMA foreign_keys = OFF").Error; err != nil {
			return nil, err
		}
		return func(restoreCtx context.Context, c *gorm.DB) error {
			value := "OFF"
			if original != 0 {
				value = "ON"
			}
			if err := c.WithContext(restoreCtx).Exec("PRAGMA foreign_keys = " + value).Error; err != nil {
				return err
			}
			var after int
			if err := c.WithContext(restoreCtx).Raw("PRAGMA foreign_keys").Scan(&after).Error; err != nil {
				return err
			}
			if after != original {
				return ErrOpsBackupConflict
			}
			return nil
		}, nil
	case common.DatabaseTypeMySQL:
		var original int
		if err := conn.WithContext(ctx).Raw("SELECT @@SESSION.foreign_key_checks").Scan(&original).Error; err != nil {
			return nil, err
		}
		if err := conn.WithContext(ctx).Exec("SET SESSION FOREIGN_KEY_CHECKS = 0").Error; err != nil {
			return nil, err
		}
		return func(restoreCtx context.Context, c *gorm.DB) error {
			value := "0"
			if original != 0 {
				value = "1"
			}
			if err := c.WithContext(restoreCtx).Exec("SET SESSION FOREIGN_KEY_CHECKS = " + value).Error; err != nil {
				return err
			}
			var after int
			if err := c.WithContext(restoreCtx).Raw("SELECT @@SESSION.foreign_key_checks").Scan(&after).Error; err != nil {
				return err
			}
			if after != original {
				return ErrOpsBackupConflict
			}
			return nil
		}, nil
	default:
		return func(context.Context, *gorm.DB) error { return nil }, nil
	}
}

// advanceOpsBackupSequences moves every auto-increment / serial sequence to
// MAX(id)+1 so the next insert cannot collide with a restored row.
func advanceOpsBackupSequences(ctx context.Context, conn *gorm.DB, dbType common.DatabaseType, plan *opsBackupRestorePlan, models map[string]*opsBackupModelInfo) error {
	for _, table := range plan.Tables {
		info := models[table.Table]
		if info.AutoID == "" || table.Rows == 0 {
			continue
		}
		quotedTable := quoteBackupIdent(dbType, table.Table)
		quotedColumn := quoteBackupIdent(dbType, info.AutoID)
		var maxID *int64
		if err := conn.WithContext(ctx).Raw("SELECT MAX(" + quotedColumn + ") FROM " + quotedTable).Scan(&maxID).Error; err != nil {
			return err
		}
		if maxID == nil {
			continue
		}
		next := *maxID + 1
		switch dbType {
		case common.DatabaseTypeMySQL:
			if err := conn.WithContext(ctx).Exec("ALTER TABLE " + quotedTable + " AUTO_INCREMENT = " + strconv.FormatInt(next, 10)).Error; err != nil {
				return err
			}
		case common.DatabaseTypePostgreSQL:
			// The owning sequence is resolved from the catalog, so a renamed
			// sequence is found and a column without one returns NULL.
			var sequence sql.NullString
			if err := conn.WithContext(ctx).Raw("SELECT pg_get_serial_sequence(?, ?)", table.Table, info.AutoID).Scan(&sequence).Error; err != nil {
				return err
			}
			if !sequence.Valid || sequence.String == "" {
				continue
			}
			if err := conn.WithContext(ctx).Exec("SELECT setval(?::regclass, ?, false)", sequence.String, max(next, 1)).Error; err != nil {
				return err
			}
		default:
			var exists int64
			if err := conn.WithContext(ctx).Raw("SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = 'sqlite_sequence'").Scan(&exists).Error; err != nil {
				return err
			}
			if exists == 0 {
				continue
			}
			result := conn.WithContext(ctx).Exec("UPDATE sqlite_sequence SET seq = " + strconv.FormatInt(*maxID, 10) + " WHERE name = " + opsBackupQuoteLiteral(table.Table))
			if result.Error != nil {
				return result.Error
			}
		}
	}
	return nil
}

// spoolOpsBackupTable copies one table JSONL entry to a spool file, enforcing
// the shared per-line limit and the entry's exact byte size.
func spoolOpsBackupTable(reader *tar.Reader, dir string, plan opsBackupTablePlan, size int64) (string, error) {
	file, err := os.CreateTemp(dir, "table-*.jsonl")
	if err != nil {
		return "", err
	}
	path := file.Name()
	fail := func(e error) (string, error) {
		_ = file.Close()
		_ = os.Remove(path)
		return "", e
	}
	buffered := bufio.NewWriterSize(file, 64*1024)
	scanner := bufio.NewScanner(reader)
	scanner.Buffer(make([]byte, 64*1024), opsBackupMaxLineBytes)
	var count int64
	var readBytes int64
	for scanner.Scan() {
		raw := scanner.Bytes()
		readBytes += int64(len(raw)) + 1
		line := bytes.TrimSpace(raw)
		if len(line) == 0 {
			continue
		}
		if _, err := buffered.Write(append(append([]byte{}, line...), '\n')); err != nil {
			return fail(err)
		}
		count++
	}
	if err := scanner.Err(); err != nil {
		return fail(ErrOpsBackupArchiveInvalid)
	}
	if count != plan.Rows || readBytes != size {
		return fail(ErrOpsBackupArchiveInvalid)
	}
	if err := buffered.Flush(); err != nil {
		return fail(err)
	}
	if err := file.Close(); err != nil {
		return "", err
	}
	return path, nil
}

func verifyOpsBackupSpool(path, expectedSHA256 string) error {
	if expectedSHA256 == "" {
		return nil
	}
	file, err := os.Open(path)
	if err != nil {
		return ErrOpsBackupArchiveInvalid
	}
	defer file.Close()
	hasher := sha256.New()
	if _, err := io.Copy(hasher, file); err != nil {
		return ErrOpsBackupArchiveInvalid
	}
	if !strings.EqualFold(hex.EncodeToString(hasher.Sum(nil)), expectedSHA256) {
		return ErrOpsBackupArchiveCorrupt
	}
	return nil
}

// insertOpsBackupSpool re-reads one table spool as typed cells and inserts it
// in bounded batches. Every statement uses a discarded GORM logger so debug
// mode never prints bound values.
func insertOpsBackupSpool(tx *gorm.DB, dbType common.DatabaseType, table opsBackupTablePlan, info *opsBackupModelInfo, path string, aead cipher.AEAD, archiveAAD []byte) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	quiet := tx.Session(&gorm.Session{Logger: logger.Discard})
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 64*1024), opsBackupMaxLineBytes)
	batchArgs := make([]any, 0, opsBackupRestoreBatch*len(table.Columns))
	placeholders := make([]string, 0, opsBackupRestoreBatch)
	perRow := "(" + strings.TrimSuffix(strings.Repeat("?, ", len(table.Columns)), ", ") + ")"
	columnList := strings.Join(quoteBackupColumns(dbType, table.Columns), ", ")
	flush := func() error {
		if len(placeholders) == 0 {
			return nil
		}
		statement := "INSERT INTO " + quoteBackupIdent(dbType, table.Table) + " (" + columnList + ") VALUES " + strings.Join(placeholders, ", ")
		if err := quiet.Exec(statement, batchArgs...).Error; err != nil {
			return ErrOpsBackupConflict
		}
		batchArgs = make([]any, 0, opsBackupRestoreBatch*len(table.Columns))
		placeholders = placeholders[:0]
		return nil
	}
	sealed := make([]any, 0, len(table.Columns))
	for scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			continue
		}
		rawRow, err := decodeOpsBackupRow(line)
		if err != nil {
			return ErrOpsBackupArchiveInvalid
		}
		sealed = sealed[:0]
		for _, column := range table.Columns {
			cell, ok := rawRow[column]
			if !ok {
				return ErrOpsBackupArchiveInvalid
			}
			value, err := opsBackupRestoreValue(dbType, cell, info, column, table.Table, aead, archiveAAD)
			if err != nil {
				return ErrOpsBackupArchiveInvalid
			}
			sealed = append(sealed, value)
		}
		placeholders = append(placeholders, perRow)
		for _, value := range sealed {
			batchArgs = append(batchArgs, value)
		}
		if len(placeholders) == opsBackupRestoreBatch {
			if err := flush(); err != nil {
				return err
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return ErrOpsBackupArchiveInvalid
	}
	return flush()
}

// decodeOpsBackupRow splits one JSONL row into typed cells without converting
// numbers through float64: each cell is a raw JSON array.
func decodeOpsBackupRow(line []byte) (map[string]opsBackupCell, error) {
	var raw map[string]common.RawMessage
	if err := common.Unmarshal(line, &raw); err != nil {
		return nil, err
	}
	out := make(map[string]opsBackupCell, len(raw))
	for column, message := range raw {
		var parts [2]common.RawMessage
		if err := common.Unmarshal(message, &parts); err != nil || parts[0] == nil {
			return nil, ErrOpsBackupArchiveInvalid
		}
		var kind string
		if err := common.Unmarshal(parts[0], &kind); err != nil {
			return nil, ErrOpsBackupArchiveInvalid
		}
		var value any
		if parts[1] != nil {
			if err := common.Unmarshal(parts[1], &value); err != nil {
				return nil, ErrOpsBackupArchiveInvalid
			}
		}
		out[column] = opsBackupCell{kind, value}
	}
	return out, nil
}

func quoteBackupColumns(dbType common.DatabaseType, columns []string) []string {
	out := make([]string, 0, len(columns))
	for _, column := range columns {
		out = append(out, quoteBackupIdent(dbType, column))
	}
	return out
}

// opsBackupRestoreValue decodes a typed cell into the Go value the dialect
// binds for the column. Integers keep full 64-bit precision because they
// travel as decimal text, text keeps any content (including the literal
// redaction placeholder), binary restores as []byte, and redacted cells
// restore to a safe placeholder.
func opsBackupRestoreValue(dbType common.DatabaseType, cell opsBackupCell, info *opsBackupModelInfo, column, table string, aead cipher.AEAD, archiveAAD []byte) (any, error) {
	kind, _ := cell[0].(string)
	raw := cell[1]
	switch kind {
	case "n":
		return nil, nil
	case "r":
		return opsBackupRedactedValue(info, column), nil
	case "e":
		sealed, ok := raw.(string)
		if !ok || aead == nil {
			return nil, ErrOpsBackupArchiveInvalid
		}
		plaintext, err := opsBackupDecryptValue(aead, archiveAAD, table, column, sealed)
		if err != nil {
			return nil, err
		}
		return plaintext, nil
	case "i":
		text, ok := raw.(string)
		if !ok {
			return nil, ErrOpsBackupArchiveInvalid
		}
		value, err := strconv.ParseInt(text, 10, 64)
		if err != nil {
			return nil, ErrOpsBackupArchiveInvalid
		}
		if info.BooleanCols[column] {
			return opsBackupBoolValue(dbType, value != 0), nil
		}
		return value, nil
	case "u":
		text, ok := raw.(string)
		if !ok {
			return nil, ErrOpsBackupArchiveInvalid
		}
		value, err := strconv.ParseUint(text, 10, 64)
		if err != nil {
			return nil, ErrOpsBackupArchiveInvalid
		}
		return value, nil
	case "f":
		text, ok := raw.(string)
		if !ok {
			return nil, ErrOpsBackupArchiveInvalid
		}
		value, err := strconv.ParseFloat(text, 64)
		if err != nil || math.IsNaN(value) || math.IsInf(value, 0) {
			return nil, ErrOpsBackupArchiveInvalid
		}
		if info.BooleanCols[column] {
			return opsBackupBoolValue(dbType, value != 0), nil
		}
		return value, nil
	case "b":
		flag, ok := raw.(bool)
		if !ok {
			return nil, ErrOpsBackupArchiveInvalid
		}
		return opsBackupBoolValue(dbType, flag), nil
	case "s":
		text, ok := raw.(string)
		if !ok {
			return nil, ErrOpsBackupArchiveInvalid
		}
		return text, nil
	case "t":
		text, ok := raw.(string)
		if !ok {
			return nil, ErrOpsBackupArchiveInvalid
		}
		parsed, err := time.Parse(time.RFC3339Nano, text)
		if err != nil {
			return nil, ErrOpsBackupArchiveInvalid
		}
		if info.TimeCols[column] {
			if dbType == common.DatabaseTypeMySQL {
				return parsed.UTC().Format("2006-01-02 15:04:05.999999"), nil
			}
			return parsed.UTC(), nil
		}
		return parsed.UTC().Format(time.RFC3339Nano), nil
	case "x":
		text, ok := raw.(string)
		if !ok {
			return nil, ErrOpsBackupArchiveInvalid
		}
		decoded, err := base64.StdEncoding.DecodeString(text)
		if err != nil {
			return nil, ErrOpsBackupArchiveInvalid
		}
		return decoded, nil
	default:
		return nil, ErrOpsBackupArchiveInvalid
	}
}

func opsBackupBoolValue(dbType common.DatabaseType, value bool) any {
	if dbType == common.DatabaseTypeMySQL {
		if value {
			return int64(1)
		}
		return int64(0)
	}
	return value
}

// opsBackupRedactedValue is what a redacted credential cell becomes on
// restore. NULL stays NULL; a user password becomes a bcrypt hash of a random
// secret that is discarded, so no password can log the account in until an
// administrator resets it; other credentials become the empty value of their
// type and must be re-entered.
func opsBackupRedactedValue(info *opsBackupModelInfo, column string) any {
	if info.Table == "users" && column == "password" {
		return opsBackupUnknownPasswordHash()
	}
	if info.IntCols[column] {
		return int64(0)
	}
	if info.FloatCols[column] {
		return float64(0)
	}
	if info.BooleanCols[column] {
		return false
	}
	if info.TimeCols[column] {
		return time.Unix(0, 0).UTC()
	}
	return ""
}

// opsBackupUnknownPasswordHash returns a bcrypt hash of a random secret that
// is never retained, so a restored user account is locked until an
// administrator resets its password.
func opsBackupUnknownPasswordHash() string {
	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		return opsBackupLockedPasswordHash
	}
	digest, err := bcrypt.GenerateFromPassword(secret, bcrypt.DefaultCost)
	if err != nil {
		return opsBackupLockedPasswordHash
	}
	return string(digest)
}

// opsBackupLockedPasswordHash is a syntactically valid bcrypt hash that cannot
// match any password: used when random generation is unavailable.
const opsBackupLockedPasswordHash = "$2a$10$0000000000000000000000000000000000000000000000000000."

// resolveRestoreAEAD re-derives the archive value-encryption key from the
// stored archive header (the restore plan only carries non-secret ids). The
// archive was already authenticated by the precheck; a failure here means the
// key material changed between precheck and restore and aborts the restore
// before the transaction starts.
func resolveRestoreAEAD(plan *opsBackupRestorePlan, password string) (cipher.AEAD, []byte, error) {
	file, _, err := model.OpenOpsBackupArchive(plan.ArchiveID)
	if err != nil {
		return nil, nil, ErrOpsBackupArchiveInvalid
	}
	defer file.Close()
	head := make([]byte, opsBackupHeaderSize)
	if _, err := io.ReadFull(file, head); err != nil {
		return nil, nil, ErrOpsBackupArchiveInvalid
	}
	if password == "" {
		password = OpsBackupPassword()
	}
	dataKey, env, _, err := OpsBackupKeyState(plan.ArchiveID, head, password)
	if err != nil {
		return nil, nil, ErrOpsBackupArchiveInvalid
	}
	if plan.KeyID != "" && env.keyIDHex() != plan.KeyID {
		return nil, nil, ErrOpsBackupArchiveInvalid
	}
	aead, err := opsBackupArchiveAEAD(dataKey)
	if err != nil {
		return nil, nil, ErrOpsBackupArchiveInvalid
	}
	return aead, opsBackupArchiveAAD(plan.ArchiveID, env.KeyID), nil
}
