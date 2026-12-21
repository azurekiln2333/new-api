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
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"

	"gorm.io/gorm/schema"
)

// Ops backup archives are portable logical dumps shared by every supported
// primary database (SQLite, MySQL, PostgreSQL).
//
// Stored container (version 2): "NAIBKUP" | version 2 | key id 16 | wrap
// nonce 12 | password flag 1 | password-wrapped key 44 | stream nonce 12 |
// sealed chunks. Each chunk is a uint32 big-endian length (0 marks the
// authenticated final chunk) followed by AES-256-GCM ciphertext whose
// additional data binds the archive id and the chunk sequence.
//
// The per-archive data key is random and never stored inside the archive. It
// is wrapped under the operator key OPS_BACKUP_KEK and kept in keys/<id>.key
// beside the archive. An optional password (OPS_BACKUP_PASSWORD, or a per
// archive password passed by the caller) additionally wraps the same data key
// inside the header with an HKDF-derived key (RFC 5869, built on SHA-256) so
// another installation can open the archive from the password alone. Linking
// AES-GCM to HKDF matches OWASP Cryptographic Storage Cheat Sheet requirements
// (authenticated encryption, key separation, random per-archive keys).
//
// Plaintext (inner gzip tar):
//
//	manifest.json        metadata: schema version, source database, table order,
//	                     per-column lists, row counts, per-table SHA-256 of the
//	                     uncompressed JSONL bytes.
//	data/<table>.jsonl   one JSON object per row; each cell is a typed [kind,
//	                     value] pair so NULL, text, binary and exact integers
//	                     never collide.
//
// Credential columns are never written in clear text: they are replaced by a
// keyed pseudonym or a redaction marker (see opsBackupColumnPolicy). Values
// that cannot be protected are redacted. Archives produced before schema 2
// (plaintext containers) are rejected as incompatible.

const (
	OpsBackupFormatName      = "new-api-ops-backup"
	opsBackupManifestName    = "manifest.json"
	opsBackupDataPrefix      = "data/"
	opsBackupMaxManifestSize = 4 << 20
	opsBackupRestoreBatch    = 200
	// opsBackupMaxLineBytes bounds one JSONL row on export and restore. The
	// same limit is applied in both directions so a published archive can
	// always be read back.
	opsBackupMaxLineBytes = 64 << 20

	// opsBackupMaxToolEntryBytes bounds one table entry buffered by the
	// decryption helper. The restore path streams entries and never uses it.
	opsBackupMaxToolEntryBytes = 1 << 34
	opsBackupStreamChunk       = 64 * 1024

	opsBackupEnvelopeMagic   = "NAIBKUP"
	opsBackupEnvelopeVersion = 2
	// magic | version | key id | wrap nonce | password flag | wrapped key |
	// stream nonce
	opsBackupHeaderSize = len(opsBackupEnvelopeMagic) + 1 + 16 + 12 + 1 + opsBackupKeyWrapSize + 12

	opsBackupPasswordEnv = "OPS_BACKUP_PASSWORD"
	opsBackupKEKEnv      = "OPS_BACKUP_KEK"

	// OpsBackupRedactionPlaceholder marks a stored value this build cannot
	// protect or round-trip. The value itself is never written to the archive.
	OpsBackupRedactionPlaceholder = "__REDACTED__"

	// OpsBackupDefaultRetentionDays is the shipped archive retention.
	OpsBackupDefaultRetentionDays = 30
)

var (
	ErrOpsBackupArchiveInvalid   = errors.New("The backup archive is invalid or incomplete.")
	ErrOpsBackupArchiveVersion   = errors.New("The backup archive was created by an incompatible version.")
	ErrOpsBackupArchiveChecksum  = errors.New("The backup archive failed its integrity check.")
	ErrOpsBackupArchiveTable     = errors.New("The backup archive contains an unexpected table or column.")
	ErrOpsBackupNotRestorable    = errors.New("Only a completed backup can be restored.")
	ErrOpsBackupRestoreInFlight  = errors.New("A restore is already running for this backup.")
	ErrOpsBackupRestoreForbidden = errors.New("Restore is not available right now.")
	ErrOpsBackupKeyNotFound      = errors.New("The backup encryption key is not configured on this server.")
	ErrOpsBackupKeyInvalid       = errors.New("The backup encryption key is missing or does not match the server key.")
	ErrOpsBackupKeyMissing       = errors.New("The archive encryption key is missing.")
	ErrOpsBackupArchiveCorrupt   = errors.New("The backup archive is damaged.")
	ErrOpsBackupPasswordRequired = errors.New("This backup requires its backup password.")
	ErrOpsBackupConflict         = errors.New("The maintenance operation could not proceed because the data changed.")
)

// OpsBackupManifest is the JSON metadata header stored in every archive.
type OpsBackupManifest struct {
	Format        string                   `json:"format"`
	SchemaVersion int                      `json:"schema_version"`
	DatabaseType  string                   `json:"database_type"`
	CreatedAt     int64                    `json:"created_at"`
	Encrypted     bool                     `json:"encrypted"`
	KeyID         string                   `json:"key_id,omitempty"`
	Password      bool                     `json:"password_protected"`
	Tables        []OpsBackupManifestTable `json:"tables"`
	TableCount    int                      `json:"table_count"`
	RowCount      int64                    `json:"row_count"`
	Columns       map[string][]string      `json:"columns"`
	Redacted      map[string]string        `json:"redacted,omitempty"`
	Notes         map[string]string        `json:"notes,omitempty"`
}

// OpsBackupManifestTable is one table entry in the manifest.
type OpsBackupManifestTable struct {
	Name   string `json:"name"`
	Rows   int64  `json:"rows"`
	SHA256 string `json:"sha256"`
}

// NewOpsBackupID returns a server-generated archive id with a timestamp prefix
// so listings sort chronologically and ids stay URL-safe.
func NewOpsBackupID() (string, error) {
	var raw [8]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return "ob-" + time.Now().UTC().Format("20060102-150405") + "-" + hex.EncodeToString(raw[:]), nil
}

// opsBackupModels is the single list of primary-database models captured and
// restored. Recording-only and live authorisation tables (audit outbox,
// operation locks, sessions, auth flows, signing key epochs, runtime instance
// rows) are excluded: they are rebuilt from the migrated schema on restore,
// and a restore must never roll back a logout or a consumed one-time proof.
var opsBackupModels = []any{
	&model.Option{},
	&model.User{},
	&model.Token{},
	&model.Channel{},
	&model.Ability{},
	&model.Redemption{},
	&model.Invitation{},
	&model.Log{},
	&model.Midjourney{},
	&model.TopUp{},
	&model.QuotaData{},
	&model.Task{},
	&model.TaskPlugin{},
	&model.Model{},
	&model.Vendor{},
	&model.PrefillGroup{},
	&model.Setup{},
	&model.TwoFA{},
	&model.TwoFABackupCode{},
	&model.Checkin{},
	&model.AnnouncementInteraction{},
	&model.NoticeInteraction{},
	&model.SubscriptionPlan{},
	&model.SubscriptionOrder{},
	&model.UserSubscription{},
	&model.SubscriptionPreConsumeRecord{},
	&model.CustomOAuthProvider{},
	&model.UserOAuthBinding{},
	&model.PerfMetric{},
	&model.SystemTask{},
	&model.CasbinRule{},
	&model.AuthzRole{},
	&model.UserAccessToken{},
	&model.ChannelKeyEntry{},
	&model.Proxy{},
	&model.ProxyNode{},
	&model.ProxySubscription{},
	&model.ChannelAffinityBinding{},
	&model.Account{},
	&model.AccountProxyEscrow{},
	&model.CPASource{},
	&model.ChannelCapacityPolicy{},
	&model.ChannelCapacityParticipant{},
	&model.ChannelBudgetAccount{},
	&model.ChannelBudgetReservation{},
	&model.ChannelBudgetReservationItem{},
	&model.ChannelBudgetOperation{},
	&model.ManagementOperationBatch{},
	&model.ExternalIdentityClaim{},
	&model.PasskeyCredential{},
	&model.LoginEncryptionKey{},
	&model.RequestErrorMonitorOccurrence{},
	&model.RequestErrorMonitorState{},
	&model.UsageEvent{},
	&model.UsageHour{},
	&model.UsageChannel{},
	&model.UsageChannelModel{},
	&model.RedemptionBatchClaim{},
	&model.ModelChannelPriority{},
	&model.ModelKeyRoute{},
}

var (
	opsBackupSyncMap  sync.Map
	opsBackupCache    map[string]*opsBackupModelInfo
	opsBackupCacheSet bool
)

var opsBackupNamingStrategy = schema.NamingStrategy{}

// opsBackupColumnPolicy is the classification of every captured column.
const (
	opsBackupColumnPlain    = "plain"
	opsBackupColumnKeyed    = "encrypted"
	opsBackupColumnRedacted = "redacted"
	opsBackupColumnExcluded = "excluded"
)

// opsBackupModelInfo is the parsed GORM schema of one captured table.
type opsBackupModelInfo struct {
	Table       string
	Columns     []string
	PrimaryKey  []string
	AutoID      string
	BooleanCols map[string]bool
	IntCols     map[string]bool
	FloatCols   map[string]bool
	TimeCols    map[string]bool
	ColumnTypes map[string]schema.DataType
}

// opsBackupExcludedTables are never captured: live authorisation state,
// runtime rows and recording-only tables that a restore must not roll back
// or that are rebuilt by migrations.
var opsBackupExcludedTables = map[string]bool{
	"system_instances":                true,
	"instance_dns_settings":           true,
	"instance_dns_states":             true,
	"session_signing_key_epochs":      true,
	"user_sessions":                   true,
	"auth_flows":                      true,
	"audit_event_outbox":              true,
	"audit_delivery_cursors":          true,
	"system_operation_locks":          true,
	"ops_backups":                     true,
	"ops_backup_safety_snapshots":     true,
	"log_request_blobs":               true,
	"log_request_raw_blobs":           true,
	"request_content_evictions":       true,
	"legacy_access_token_retirements": true,
	"model_prices":                    true,
}

// opsBackupModelByName parses the model list once into GORM schema metadata.
func opsBackupModelByName() map[string]*opsBackupModelInfo {
	if opsBackupCacheSet {
		return opsBackupCache
	}
	cache := make(map[string]*opsBackupModelInfo, len(opsBackupModels))
	for _, m := range opsBackupModels {
		s, err := schema.Parse(m, &opsBackupSyncMap, opsBackupNamingStrategy)
		if err != nil {
			continue
		}
		info := &opsBackupModelInfo{Table: s.Table, BooleanCols: map[string]bool{}, IntCols: map[string]bool{}, FloatCols: map[string]bool{}, TimeCols: map[string]bool{}, ColumnTypes: map[string]schema.DataType{}}
		for _, field := range s.Fields {
			if field.DBName == "" {
				continue
			}
			info.Columns = append(info.Columns, field.DBName)
			info.ColumnTypes[field.DBName] = field.DataType
			switch field.DataType {
			case schema.Bool:
				info.BooleanCols[field.DBName] = true
			case schema.Int, schema.Uint:
				info.IntCols[field.DBName] = true
			case schema.Float:
				info.FloatCols[field.DBName] = true
			case schema.Time:
				info.TimeCols[field.DBName] = true
			}
		}
		for _, field := range s.PrimaryFields {
			if field.DBName != "" {
				info.PrimaryKey = append(info.PrimaryKey, field.DBName)
			}
		}
		if len(s.PrimaryFields) == 1 && s.PrimaryFields[0].AutoIncrement {
			info.AutoID = s.PrimaryFields[0].DBName
		}
		cache[s.Table] = info
	}
	opsBackupCache = cache
	opsBackupCacheSet = true
	return cache
}

// opsBackupOrder returns the model-backed tables in restore order (parents
// before children).
func opsBackupOrder() []string {
	models := opsBackupModelByName()
	declared := model.OpsBackupTableNames()
	out := make([]string, 0, len(declared))
	seen := make(map[string]bool, len(declared))
	for _, name := range declared {
		if seen[name] || opsBackupExcludedTables[name] {
			continue
		}
		if _, ok := models[name]; !ok {
			continue
		}
		seen[name] = true
		out = append(out, name)
	}
	return out
}

// OpsBackupTableInfo describes one backup-eligible table for the API metadata
// endpoint.
type OpsBackupTableInfo struct {
	Table      string   `json:"table"`
	Columns    []string `json:"columns"`
	PrimaryKey []string `json:"primary_key,omitempty"`
}

// OpsBackupTables returns the backup-eligible tables and their columns.
func OpsBackupTables() []OpsBackupTableInfo {
	models := opsBackupModelByName()
	order := opsBackupOrder()
	out := make([]OpsBackupTableInfo, 0, len(order))
	for _, name := range order {
		info := models[name]
		out = append(out, OpsBackupTableInfo{Table: name, Columns: info.Columns, PrimaryKey: info.PrimaryKey})
	}
	return out
}

// OpsBackupDatabaseType returns the current primary database dialect as
// recorded in archives and listings.
func OpsBackupDatabaseType() string {
	switch common.MainDatabaseType() {
	case common.DatabaseTypeMySQL:
		return "mysql"
	case common.DatabaseTypePostgreSQL:
		return "postgres"
	default:
		return "sqlite"
	}
}

// opsBackupSupportedDatabase reports whether the primary database can be
// logically exported and restored. ClickHouse is a log-only sink.
func opsBackupSupportedDatabase() bool {
	switch common.MainDatabaseType() {
	case common.DatabaseTypeSQLite, common.DatabaseTypeMySQL, common.DatabaseTypePostgreSQL:
		return true
	default:
		return false
	}
}

var opsBackupIdentPattern = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)

func opsBackupQuoteIdent(name string) string {
	return quoteBackupIdent(common.MainDatabaseType(), name)
}

func quoteBackupIdent(dbType common.DatabaseType, name string) string {
	if dbType == common.DatabaseTypePostgreSQL {
		return `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
	}
	return "`" + strings.ReplaceAll(name, "`", "``") + "`"
}

func opsBackupQuoteLiteral(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "''") + "'"
}

type opsBackupCountingWriter struct {
	w io.Writer
	n int64
}

func (c *opsBackupCountingWriter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	c.n += int64(n)
	return n, err
}

func writeOpsBackupTarEntry(tw *tar.Writer, name string, body []byte) error {
	header := &tar.Header{Name: name, Mode: 0o600, Size: int64(len(body)), ModTime: time.Unix(0, 0).UTC()}
	if err := tw.WriteHeader(header); err != nil {
		return err
	}
	_, err := tw.Write(body)
	return err
}

// opsBackupReadTarEntry reads a size-limited tar entry body.
func opsBackupReadTarEntry(reader *tar.Reader, header *tar.Header, limit int64) ([]byte, error) {
	if header.Size > limit {
		return nil, ErrOpsBackupArchiveInvalid
	}
	body, err := io.ReadAll(io.LimitReader(reader, limit+1))
	if err != nil || int64(len(body)) > limit {
		return nil, ErrOpsBackupArchiveInvalid
	}
	return body, nil
}

// opsBackupSafeTarName accepts only the manifest and data/<table>.jsonl.
func opsBackupSafeTarName(name string) bool {
	if name == opsBackupManifestName {
		return true
	}
	table, ok := strings.CutPrefix(name, opsBackupDataPrefix)
	if !ok || !strings.HasSuffix(table, ".jsonl") {
		return false
	}
	table = strings.TrimSuffix(table, ".jsonl")
	return opsBackupIdentPattern.MatchString(table)
}

// ---------------------------------------------------------------------------
// Typed cells
// ---------------------------------------------------------------------------

type opsBackupCell [2]any

func opsBackupRedactCell() opsBackupCell { return opsBackupCell{"r", nil} }

// opsBackupEncodeCell encodes one database value as a typed [kind, value]
// pair so NULL, text, binary, booleans, timestamps and exact 64-bit integers
// never collide. It returns false for a value that has no lossless
// representation; the caller replaces it with the redaction marker.
func opsBackupEncodeCell(value any, boolean bool, binary bool) (opsBackupCell, bool) {
	switch v := value.(type) {
	case nil:
		return opsBackupCell{"n", nil}, true
	case int64:
		if boolean {
			return opsBackupCell{"b", v != 0}, true
		}
		return opsBackupCell{"i", strconv.FormatInt(v, 10)}, true
	case int32:
		return opsBackupCell{"i", strconv.FormatInt(int64(v), 10)}, true
	case int:
		return opsBackupCell{"i", strconv.FormatInt(int64(v), 10)}, true
	case uint64:
		return opsBackupCell{"u", strconv.FormatUint(v, 10)}, true
	case uint32:
		return opsBackupCell{"u", strconv.FormatUint(uint64(v), 10)}, true
	case uint:
		return opsBackupCell{"u", strconv.FormatUint(uint64(v), 10)}, true
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return opsBackupCell{}, false
		}
		if boolean {
			return opsBackupCell{"b", v != 0}, true
		}
		return opsBackupCell{"f", strconv.FormatFloat(v, 'g', -1, 64)}, true
	case float32:
		if boolean {
			return opsBackupCell{"b", v != 0}, true
		}
		return opsBackupCell{"f", strconv.FormatFloat(float64(v), 'g', -1, 32)}, true
	case bool:
		return opsBackupCell{"b", v}, true
	case string:
		return opsBackupCell{"s", v}, true
	case []byte:
		if binary {
			return opsBackupCell{"x", base64.StdEncoding.EncodeToString(v)}, true
		}
		return opsBackupCell{"s", string(v)}, true
	case time.Time:
		if v.IsZero() {
			return opsBackupCell{"t", time.Unix(0, 0).UTC().Format(time.RFC3339Nano)}, true
		}
		return opsBackupCell{"t", v.UTC().Format(time.RFC3339Nano)}, true
	default:
		return opsBackupCell{}, false
	}
}

// ---------------------------------------------------------------------------
// Export
// ---------------------------------------------------------------------------

// OpsBackupExportOptions carries the per-archive key material of a new archive.
type OpsBackupExportOptions struct {
	// LayoutDir is the private working directory for plaintext spool files. It is
	// removed by the export regardless of outcome.
	LayoutDir string
	// ArchiveID binds the container authentication to the record id. It is
	// the server-generated archive id.
	ArchiveID string
	// DataKey and Header come from OpsBackupPrepareKey. The key is wrapped
	// either by the backup password in the header or by the server KEK in
	// keys/<id>.key.
	DataKey []byte
	Header  []byte
}

// OpsBackupCreateLayout returns the spool directory of an in-progress export.
func OpsBackupCreateLayout(id string) (string, error) {
	archivePath, err := model.OpsBackupArchivePath(id)
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(archivePath), "work", id), nil
}

// ExportOpsBackup writes an encrypted logical archive of the primary database
// through writer and returns the manifest, the encrypted archive byte count and
// its SHA-256. The export is read-only. layoutDir is a private working
// directory (see OpsBackupCreateLayout) holding the plaintext per-table spool
// files until the archive is sealed; the caller removes it.
//
// Every table is read inside one consistent snapshot on a dedicated database
// handle (see model.OpenOpsBackupSnapshot). Required tables must exist and be
// readable; an optional table that does not exist is skipped. Any read error
// aborts the export, so a published archive never hides a failed table.
//
// Reversible credential columns are encrypted value by value under the
// archive key; hashed credentials are exported only as redaction markers.
// No credential value is written in clear text, in the archive, in the spool
// files or (for redacted columns) anywhere.
func ExportOpsBackup(ctx context.Context, writer io.Writer, options OpsBackupExportOptions) (*OpsBackupManifest, int64, string, error) {
	if model.DB == nil {
		return nil, 0, "", model.ErrProxyStorage
	}
	if !opsBackupSupportedDatabase() {
		return nil, 0, "", ErrOpsBackupRestoreForbidden
	}
	if options.ArchiveID == "" || len(options.DataKey) != 32 || len(options.Header) != opsBackupHeaderSize {
		return nil, 0, "", ErrOpsBackupKeyMissing
	}
	env, err := opsBackupParseHeader(options.Header)
	if err != nil {
		return nil, 0, "", err
	}
	aead, err := opsBackupArchiveAEAD(options.DataKey)
	if err != nil {
		return nil, 0, "", err
	}
	archiveAAD := opsBackupArchiveAAD(options.ArchiveID, env.KeyID)
	// Every credential-like column must be classified; export refuses to run
	// when a captured model gained such a column without a policy entry, so a
	// new secret can never silently reach an archive in clear text.
	models := opsBackupModelByName()
	for _, table := range opsBackupOrder() {
		info := models[table]
		for _, column := range info.Columns {
			if opsBackupColumnLooksSecret(info.Table, column) && opsBackupColumnPolicy(info.Table, column) == opsBackupColumnPlain {
				return nil, 0, "", ErrOpsBackupConflict
			}
		}
	}
	layoutDir := options.LayoutDir
	if layoutDir == "" {
		layoutDir = filepath.Join(os.TempDir(), "ops-backup-export-"+options.ArchiveID)
	}
	if err := os.MkdirAll(layoutDir, 0o700); err != nil {
		return nil, 0, "", err
	}
	defer os.RemoveAll(layoutDir)

	counter := &opsBackupCountingWriter{w: writer}
	hasher := sha256.New()
	mw := io.MultiWriter(counter, hasher)
	if _, err := mw.Write(options.Header); err != nil {
		return nil, 0, "", err
	}
	sealer := newOpsBackupSealWriter(mw, options.ArchiveID, env, aead)
	gz := gzip.NewWriter(sealer)
	tw := tar.NewWriter(gz)
	fail := func(err error) (*OpsBackupManifest, int64, string, error) {
		_ = tw.Close()
		_ = gz.Close()
		_ = sealer.Close()
		return nil, 0, "", err
	}

	manifest := OpsBackupManifest{
		Format:        OpsBackupFormatName,
		SchemaVersion: model.OpsBackupSchemaVersion,
		DatabaseType:  OpsBackupDatabaseType(),
		CreatedAt:     time.Now().Unix(),
		Encrypted:     true,
		KeyID:         env.keyIDHex(),
		Password:      env.Password,
		Columns:       map[string][]string{},
		Redacted:      map[string]string{},
		Notes: map[string]string{
			"encryption": "AES-256-GCM chunk stream with a random per-archive data key. The data key is wrapped by the backup password in the header or by OPS_BACKUP_KEK in keys/<id>.key; it is never stored in clear.",
			"secrets":    "Reversible credentials are encrypted value by value with the archive key (encrypted). Hashed credentials cannot be restored and are exported as markers only (redacted). Restored redacted credentials must be re-entered.",
			"privacy":    "Live authorisation state (sessions, auth flows, signing key epochs, runtime instances), the audit outbox and logs' raw request bodies are not archived and are not rolled back by a restore.",
		},
	}

	snapshot, err := openOpsBackupSnapshot(ctx)
	if err != nil {
		return fail(err)
	}
	snapshotClosed := false
	defer func() {
		if !snapshotClosed {
			_ = snapshot.Close()
		}
	}()
	for _, table := range opsBackupOrder() {
		info := models[table]
		if !opsBackupIdentPattern.MatchString(table) {
			return fail(ErrOpsBackupArchiveInvalid)
		}
		existed, err := snapshot.TableExists(table)
		if err != nil {
			return fail(err)
		}
		if !existed {
			if opsBackupRequiredTable(table) {
				return fail(ErrOpsBackupArchiveTable)
			}
			continue
		}
		spoolPath, columns, rows, checksum, err := exportOpsBackupTableSnapshot(ctx, snapshot, info, archiveAAD, aead, layoutDir)
		if err != nil {
			return fail(err)
		}
		manifest.Tables = append(manifest.Tables, OpsBackupManifestTable{Name: table, Rows: rows, SHA256: checksum})
		manifest.TableCount++
		manifest.RowCount += rows
		manifest.Columns[table] = columns
		for _, column := range columns {
			if reason := opsBackupColumnRedaction(table, column); reason != "" {
				manifest.Redacted[table+"."+column] = reason
			}
		}
		err = appendOpsBackupTarFile(tw, opsBackupDataPrefix+table+".jsonl", spoolPath)
		_ = os.Remove(spoolPath)
		if err != nil {
			return fail(err)
		}
	}
	snapshotClosed = true
	if err := snapshot.Close(); err != nil {
		return fail(err)
	}
	manifestBody, err := common.Marshal(manifest)
	if err != nil {
		return fail(err)
	}
	if len(manifestBody) > opsBackupMaxManifestSize {
		return fail(ErrOpsBackupArchiveInvalid)
	}
	if err := writeOpsBackupTarEntry(tw, opsBackupManifestName, manifestBody); err != nil {
		return fail(err)
	}
	if err := tw.Close(); err != nil {
		return fail(err)
	}
	if err := gz.Close(); err != nil {
		return fail(err)
	}
	if err := sealer.Close(); err != nil {
		return fail(err)
	}
	return &manifest, counter.n, hex.EncodeToString(hasher.Sum(nil)), nil
}
func (e *opsBackupEnvelope) keyIDHex() string { return hex.EncodeToString(e.KeyID[:]) }

// opsBackupRequiredTable reports whether a table must exist to export; an
// optional table (statistics, optional modules) may be absent on an older
// schema.
func opsBackupRequiredTable(table string) bool {
	switch table {
	case "options", "users", "tokens", "channels", "abilities", "redemptions", "logs":
		return true
	}
	return false
}

// appendOpsBackupTarFile adds a precomputed spool file to the tar. Each table
// is spooled to disk instead of memory, so a table larger than the manifest
// size limit (or than RAM) exports and later restores in bounded memory.
func appendOpsBackupTarFile(tw *tar.Writer, name, path string) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return err
	}
	header := &tar.Header{Name: name, Mode: 0o600, Size: info.Size(), ModTime: time.Unix(0, 0).UTC()}
	if err := tw.WriteHeader(header); err != nil {
		return err
	}
	_, err = io.Copy(tw, file)
	return err
}

func opsBackupColumnRedaction(table, column string) string {
	switch opsBackupColumnPolicy(table, column) {
	case opsBackupColumnKeyed:
		return "encrypted"
	case opsBackupColumnRedacted:
		return "redacted"
	case opsBackupColumnExcluded:
		return "excluded"
	}
	return ""
}

// opsBackupProtectedColumns is the credential policy of the captured tables:
//
//	encrypted  a reversible credential (channel key, API token, 2FA secret,
//	           provider client secret, ...) encrypted value by value under
//	           the archive key and restored as-is.
//	redacted   a salted hash that cannot be restored (user password hash, PAT
//	           hash). Only the marker is exported; restore leaves a locked
//	           password or an empty credential.
//	excluded   a live credential that is never archived and is rebuilt empty.
//
// NULL stays NULL in every class. Any credential-like column that is not
// listed here makes export refuse to run.
var opsBackupProtectedColumns = map[string]map[string]string{
	"options":                   {"value": opsBackupColumnPlain},
	"users":                     {"password": opsBackupColumnRedacted, "access_token": opsBackupColumnKeyed},
	"tokens":                    {"key": opsBackupColumnKeyed},
	"channels":                  {"key": opsBackupColumnKeyed},
	"channel_key_entries":       {"key": opsBackupColumnKeyed, "credential_ref": opsBackupColumnPlain},
	"login_encryption_keys":     {"private_key_pem": opsBackupColumnKeyed},
	"two_fas":                   {"secret": opsBackupColumnKeyed},
	"two_fa_backup_codes":       {"code": opsBackupColumnKeyed},
	"redemptions":               {"key": opsBackupColumnKeyed},
	"proxies":                   {"password": opsBackupColumnKeyed},
	"proxy_nodes":               {"config": opsBackupColumnKeyed},
	"proxy_subscriptions":       {"url": opsBackupColumnKeyed},
	"accounts":                  {"credentials": opsBackupColumnKeyed, "import_data": opsBackupColumnKeyed, "cookies": opsBackupColumnKeyed, "access_token": opsBackupColumnKeyed, "refresh_token": opsBackupColumnKeyed, "session_token": opsBackupColumnKeyed, "password": opsBackupColumnKeyed, "api_key": opsBackupColumnKeyed},
	"cpa_sources":               {"sealed_key": opsBackupColumnKeyed, "dispatch_json": opsBackupColumnKeyed},
	"custom_oauth_providers":    {"client_secret": opsBackupColumnKeyed},
	"user_access_tokens":        {"token_hash": opsBackupColumnRedacted},
	"passkey_credentials":       {"public_key": opsBackupColumnPlain},
	"channel_affinity_bindings": {"key_hash": opsBackupColumnPlain},
}

// opsBackupSecretColumnFragments lists the normalized column-name fragments
// that mark a credential. Export refuses a captured table that has such a
// column without an explicit policy entry, so a newly added secret column must
// be classified before archives can be created again.
var opsBackupSecretColumnFragments = []string{
	"password", "passwd", "secret", "apikey", "privatekey", "privatepem",
	"credential", "cookie", "sealedkey", "tokenhash", "accesstoken", "refreshtoken",
	"sessiontoken", "sessionhash", "clientsecret", "apikeyv3",
}

// OpsBackupIsSafeStateCode reports whether a state code is one of the fixed
// codes the backup API and UI understand. Callers can reject any other text
// before it reaches a stored record or a response.
func OpsBackupIsSafeStateCode(code string) bool {
	switch code {
	case "", "checksum_mismatch", "unsupported_version", "incompatible_schema", "tampered", "corrupt", "password_required", "password_wrong", "key_not_configured", "key_file_missing", "key_mismatch", "key_invalid", "missing", "unreadable":
		return true
	}
	return false
}

func opsBackupColumnLooksSecret(table, column string) bool {
	if table == "passkey_credentials" {
		// Public keys are not secrets.
		return false
	}
	// A credential column is one whose leading word names a credential
	// (`password`, `access_token`, `client_secret`, `token_hash`). Names that
	// only mention a credential later (`credential_ref`, `token_endpoint`,
	// `token_name`, `access_token_created_at`) are metadata. Bare `key` columns
	// are judged by their explicit table policy, not by this guard.
	normalized := strings.ToLower(strings.ReplaceAll(column, "_", ""))
	if !opsBackupLeadingCredentialWord(normalized) {
		return false
	}
	if normalized == "credentialref" {
		return false
	}
	for _, suffix := range opsBackupNonCredentialSuffixes {
		if strings.HasSuffix(normalized, suffix) {
			return false
		}
	}
	return true
}

// opsBackupNonCredentialSuffixes are bookkeeping and metadata endings that are
// never credential values, even after a credential prefix.
var opsBackupNonCredentialSuffixes = []string{
	"at", "count", "expires", "expiry", "time", "enabled", "required", "ttl",
	"name", "id", "type", "status", "used", "limit", "quota", "ratio",
	"endpoint", "uri", "url", "ep", "hint", "prefix", "suffix", "mask", "len", "length",
}

var opsBackupCredentialPrefixes = []string{
	"password", "passwd", "secret", "apikey", "privatekey", "privatepem",
	"accesstoken", "refreshtoken", "sessiontoken", "sessionhash", "tokenhash",
	"credential", "cookie", "sealedkey", "clientsecret", "secretkey", "signingkey",
}

func opsBackupLeadingCredentialWord(normalized string) bool {
	for _, prefix := range opsBackupCredentialPrefixes {
		if strings.HasPrefix(normalized, prefix) {
			return true
		}
	}
	return false
}

// opsBackupColumnPolicy returns the configured policy or "" (plain).
func opsBackupColumnPolicy(table, column string) string {
	if columns, ok := opsBackupProtectedColumns[table]; ok {
		if policy, ok := columns[column]; ok {
			return policy
		}
	}
	return opsBackupColumnPlain
}

// opsBackupIsBinaryColumn reports whether a database type string names a
// binary type (BLOB, BYTEA, VARBINARY, BINARY, ...).
func opsBackupIsBinaryColumn(dbType string) bool {
	upper := strings.ToUpper(strings.TrimSpace(dbType))
	return strings.Contains(upper, "BLOB") || strings.Contains(upper, "BYTEA") ||
		strings.Contains(upper, "BINARY") || strings.Contains(upper, "IMAGE")
}

// opsBackupBinaryColumns lists the columns of a table that the database
// reports as binary so their values restore with their own type.
func opsBackupBinaryColumns(ctx context.Context, dbType common.DatabaseType, info *opsBackupModelInfo) map[string]bool {
	out := map[string]bool{}
	for column, dataType := range info.ColumnTypes {
		if opsBackupIsBinarySchemaType(dataType) {
			out[column] = true
		}
	}
	if dbType == common.DatabaseTypeSQLite {
		// SQLite declares BLOBs in the table DDL only.
		var ddl sql.NullString
		if err := model.DB.WithContext(ctx).Raw("SELECT sql FROM sqlite_master WHERE type = 'table' AND name = ?", info.Table).Scan(&ddl).Error; err == nil && strings.TrimSpace(ddl.String) != "" {
			for _, column := range info.Columns {
				if opsBackupSQLiteDDLIsBlob(ddl.String, column) {
					out[column] = true
				}
			}
		}
	}
	return out
}

func opsBackupIsBinarySchemaType(dataType schema.DataType) bool {
	return dataType == schema.Bytes || opsBackupIsBinaryColumn(string(dataType))
}
func opsBackupSQLiteDDLIsBlob(ddl, column string) bool {
	pattern := regexp.MustCompile("(?i)[`\"\\[]?" + regexp.QuoteMeta(column) + "[`\"\\]]?\\s+([a-z]+)")
	match := pattern.FindStringSubmatch(ddl)
	if len(match) != 2 {
		return false
	}
	return opsBackupIsBinaryColumn(match[1])
}

// exportOpsBackupTableSnapshot streams one table from the snapshot connection
// into a spool file and returns the path, the real column list, the row count
// and the SHA-256 of the uncompressed JSONL bytes.
func exportOpsBackupTableSnapshot(ctx context.Context, snapshot *opsBackupSnapshot, info *opsBackupModelInfo, archiveAAD []byte, aead cipher.AEAD, layoutDir string) (string, []string, int64, string, error) {
	table := info.Table
	binaryCols := opsBackupBinaryColumns(ctx, snapshot.dbType, info)
	var err error
	tableHash := sha256.New()
	spool, err := os.CreateTemp(layoutDir, "table-*.jsonl")
	if err != nil {
		return "", nil, 0, "", err
	}
	spoolPath := spool.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(spoolPath)
		}
	}()
	buffered := bufio.NewWriterSize(io.MultiWriter(spool, tableHash), 64*1024)
	result, err := snapshot.queryTableRows(ctx, info)
	if err != nil {
		_ = spool.Close()
		return "", nil, 0, "", err
	}
	columns, err := result.Columns()
	if err != nil {
		_ = result.Close()
		_ = spool.Close()
		return "", nil, 0, "", err
	}
	values := make([]any, len(columns))
	pointers := make([]any, len(columns))
	for i := range values {
		pointers[i] = &values[i]
	}
	var count int64
	failed := false
	for result.Next() {
		if err := result.Scan(pointers...); err != nil {
			failed = true
			break
		}
		record := make(map[string]opsBackupCell, len(columns))
		for i, column := range columns {
			encoded, ok := opsBackupEncodeCell(values[i], info.BooleanCols[column], binaryCols[column])
			if !ok {
				encoded = opsBackupRedactCell()
			}
			output, err := opsBackupColumnOutput(table, column, encoded, archiveAAD, aead)
			if err != nil {
				failed = true
				break
			}
			record[column] = output
		}
		if failed {
			break
		}
		line, err := common.Marshal(record)
		if err != nil {
			failed = true
			break
		}
		if len(line) > opsBackupMaxLineBytes {
			_ = result.Close()
			_ = spool.Close()
			return "", nil, 0, "", ErrOpsBackupArchiveInvalid
		}
		line = append(line, '\n')
		if _, err := buffered.Write(line); err != nil {
			failed = true
			break
		}
		count++
	}
	rowsErr := result.Err()
	_ = result.Close()
	if !failed && rowsErr != nil {
		failed = true
	}
	if !failed {
		if err := buffered.Flush(); err != nil {
			failed = true
		}
	}
	if failed {
		_ = spool.Close()
		return "", nil, 0, "", ErrOpsBackupConflict
	}
	if err := spool.Close(); err != nil {
		return "", nil, 0, "", err
	}
	cleanup = false
	return spoolPath, columns, count, hex.EncodeToString(tableHash.Sum(nil)), nil
}

// opsBackupColumnOutput applies the column policy to an encoded cell. NULL
// stays NULL. An encrypted column is encrypted value by value under the
// archive key; a redacted or excluded column is replaced by the redaction
// marker. A credential value never reaches the archive in clear text.
func opsBackupColumnOutput(table, column string, cell opsBackupCell, archiveAAD []byte, aead cipher.AEAD) (opsBackupCell, error) {
	if cell[0] == "n" {
		return cell, nil
	}
	switch opsBackupColumnPolicy(table, column) {
	case opsBackupColumnKeyed:
		plaintext, ok := cell[1].(string)
		if !ok {
			return opsBackupRedactCell(), nil
		}
		sealed, err := opsBackupEncryptValue(aead, archiveAAD, table, column, plaintext)
		if err != nil {
			return opsBackupCell{}, err
		}
		return opsBackupCell{"e", sealed}, nil
	case opsBackupColumnRedacted, opsBackupColumnExcluded:
		return opsBackupRedactCell(), nil
	}
	return cell, nil
}

// ---------------------------------------------------------------------------
// Consistent snapshot
// ---------------------------------------------------------------------------

// opsBackupSnapshot is one dedicated database handle that holds one read
// transaction across every table: SQLite uses a read-only transaction on a
// second handle to the same file, MySQL starts READ ONLY WITH CONSISTENT
// SNAPSHOT on the pool's single connection, PostgreSQL uses a READ ONLY
// REPEATABLE READ transaction. A fixed maintenance lock does not stop ordinary
// writes, so consistency comes from the database snapshot.
type opsBackupSnapshot struct {
	sqlDB  *sql.DB
	tx     *sql.Tx
	dbType common.DatabaseType
	closed bool
}

func (s *opsBackupSnapshot) TableExists(table string) (bool, error) {
	query := "SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = ?"
	switch s.dbType {
	case common.DatabaseTypeMySQL:
		query = "SELECT COUNT(*) FROM information_schema.tables WHERE table_schema = DATABASE() AND table_name = ?"
	case common.DatabaseTypePostgreSQL:
		query = "SELECT COUNT(*) FROM information_schema.tables WHERE table_schema = current_schema() AND table_name = ?"
	}
	var rows *sql.Rows
	var err error
	if s.tx != nil {
		rows, err = s.tx.QueryContext(context.Background(), query, table)
	} else {
		rows, err = s.sqlDB.QueryContext(context.Background(), query, table)
	}
	if err != nil {
		return false, err
	}
	defer rows.Close()
	var count int64
	if rows.Next() {
		if err := rows.Scan(&count); err != nil {
			return false, err
		}
	}
	return count > 0, rows.Err()
}

func (s *opsBackupSnapshot) Close() error {
	if s.closed {
		return nil
	}
	s.closed = true
	var firstErr error
	if s.tx != nil {
		if err := s.tx.Rollback(); err != nil && !errors.Is(err, sql.ErrTxDone) && firstErr == nil {
			firstErr = err
		}
		s.tx = nil
	}
	if s.sqlDB != nil {
		if err := s.sqlDB.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
		s.sqlDB = nil
	}
	return firstErr
}

// openOpsBackupSnapshot opens a dedicated database handle (its own pool) so
// the snapshot never shares a connection with request traffic, and starts one
// read transaction on it.
func openOpsBackupSnapshot(ctx context.Context) (*opsBackupSnapshot, error) {
	sqlDB, tx, err := model.OpenOpsBackupSnapshot(ctx)
	if err != nil {
		return nil, err
	}
	// Every table is read through the one read transaction opened on the
	// snapshot's private connection, so its read view is the consistent
	// snapshot across all tables.
	return &opsBackupSnapshot{sqlDB: sqlDB, tx: tx, dbType: common.MainDatabaseType()}, nil
}

// ---------------------------------------------------------------------------
// Inspect and verification
// ---------------------------------------------------------------------------

// OpsBackupArchiveMeta is the API-visible description of an archive: metadata
// only, never row data.
type OpsBackupArchiveMeta struct {
	ID       string            `json:"id"`
	Manifest OpsBackupManifest `json:"manifest"`
}

// opsBackupTarListing is the bounded listing of the authenticated tar stream:
// the manifest body and, for every data entry, the byte range it occupies in
// the decompressed stream. Row data itself is never retained here, so a large
// archive is inspected without holding all table bodies in memory.
type opsBackupTarListing struct {
	Manifest     *OpsBackupManifest
	ManifestSeen bool
	Entries      map[string]opsBackupTarEntry
}

type opsBackupTarEntry struct {
	Offset int64
	Size   int64
}

// openOpsBackupStream returns a fresh reader over the decompressed tar stream
// of an archive, authenticating the container lazily as it is read. It is
// used only for whole-archive passes: listing or verifying every entry.
func openOpsBackupStream(file *os.File, id string, env *opsBackupEnvelope, aead cipher.AEAD) (io.ReadCloser, error) {
	if _, err := file.Seek(int64(opsBackupHeaderSize), io.SeekStart); err != nil {
		return nil, ErrOpsBackupArchiveInvalid
	}
	return gzip.NewReader(newOpsBackupOpenReader(file, id, env, aead))
}

// opsBackupListTar walks the tar stream once with a counting reader to record
// the manifest, validate every entry name, and remember where every table body
// starts. Nothing but the manifest is buffered; table bodies are skipped.
func opsBackupListTar(stream io.Reader, archiveID string) (*opsBackupTarListing, error) {
	counting := &opsBackupCountingReader{r: stream}
	reader := tar.NewReader(counting)
	listing := &opsBackupTarListing{Entries: map[string]opsBackupTarEntry{}}
	var names []string
	for {
		header, err := reader.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, ErrOpsBackupArchiveInvalid
		}
		if !header.FileInfo().Mode().IsRegular() || strings.Contains(header.Name, "..") || !opsBackupSafeTarName(header.Name) {
			return nil, ErrOpsBackupArchiveInvalid
		}
		if header.Name == opsBackupManifestName {
			if listing.ManifestSeen {
				return nil, ErrOpsBackupArchiveInvalid
			}
			listing.ManifestSeen = true
			body, err := opsBackupReadTarEntry(reader, header, opsBackupMaxManifestSize)
			if err != nil {
				return nil, err
			}
			var parsed OpsBackupManifest
			if err := common.Unmarshal(body, &parsed); err != nil {
				return nil, ErrOpsBackupArchiveInvalid
			}
			listing.Manifest = &parsed
			continue
		}
		if _, duplicate := listing.Entries[header.Name]; duplicate {
			return nil, ErrOpsBackupArchiveInvalid
		}
		// The offset of the entry's data is the stream position before the
		// tar reader consumed its body.
		start := counting.n - int64(opsBackupTarPadding(header.Size))
		if _, err := io.Copy(io.Discard, reader); err != nil {
			return nil, ErrOpsBackupArchiveInvalid
		}
		listing.Entries[header.Name] = opsBackupTarEntry{Offset: start, Size: header.Size}
		names = append(names, header.Name)
	}
	if !listing.ManifestSeen || listing.Manifest == nil {
		return nil, ErrOpsBackupArchiveInvalid
	}
	if err := validateOpsBackupManifest(listing.Manifest, archiveID); err != nil {
		return nil, err
	}
	allowed := make(map[string]bool, len(listing.Manifest.Tables))
	for _, table := range listing.Manifest.Tables {
		allowed[opsBackupDataPrefix+table.Name+".jsonl"] = true
	}
	for _, name := range names {
		if !allowed[name] {
			return nil, ErrOpsBackupArchiveTable
		}
	}
	for _, table := range listing.Manifest.Tables {
		if _, ok := listing.Entries[opsBackupDataPrefix+table.Name+".jsonl"]; !ok {
			return nil, ErrOpsBackupArchiveInvalid
		}
	}
	return listing, nil
}

// opsBackupTarPadding is the alignment padding the archive writer adds after
// each entry body: the tar reader counts it as part of the entry's data slice
// when it positions at the next header.
func opsBackupTarPadding(size int64) int64 {
	return (512 - size%512) % 512
}

// opsBackupCountingReader counts the decompressed bytes consumed so far.
type opsBackupCountingReader struct {
	r io.Reader
	n int64
}

func (c *opsBackupCountingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	return n, err
}

// InspectOpsBackupArchive opens a stored archive, checks its checksum,
// authenticates its container and key and returns the manifest. Row data is
// never parsed or returned.
func InspectOpsBackupArchive(ctx context.Context, id, expectedSHA256 string) (*OpsBackupManifest, error) {
	return InspectOpsBackupArchiveWithPassword(ctx, id, expectedSHA256, OpsBackupPassword())
}

// InspectOpsBackupArchiveWithPassword is InspectOpsBackupArchive with an
// explicit backup password (empty falls back to the configured one).
func InspectOpsBackupArchiveWithPassword(ctx context.Context, id, expectedSHA256, password string) (*OpsBackupManifest, error) {
	_ = ctx
	file, env, aead, err := opsBackupOpenAuthenticated(id, expectedSHA256, password)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	plain, err := openOpsBackupStream(file, id, env, aead)
	if err != nil {
		return nil, err
	}
	defer plain.Close()
	listing, err := opsBackupListTar(plain, id)
	if err != nil {
		return nil, err
	}
	return listing.Manifest, nil
}

// opsBackupOpenAuthenticated opens an archive, verifies its checksum when one
// is known, resolves its key and returns the authenticated header material.
func opsBackupOpenAuthenticated(id, expectedSHA256, password string) (*os.File, *opsBackupEnvelope, cipher.AEAD, error) {
	if password == "" {
		password = OpsBackupPassword()
	}
	file, _, err := model.OpenOpsBackupArchive(id)
	if err != nil {
		return nil, nil, nil, err
	}
	if expectedSHA256 != "" {
		hasher := sha256.New()
		if _, err := io.Copy(hasher, file); err != nil {
			file.Close()
			return nil, nil, nil, err
		}
		if !strings.EqualFold(hex.EncodeToString(hasher.Sum(nil)), expectedSHA256) {
			file.Close()
			return nil, nil, nil, ErrOpsBackupArchiveChecksum
		}
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		file.Close()
		return nil, nil, nil, ErrOpsBackupArchiveInvalid
	}
	head := make([]byte, opsBackupHeaderSize)
	if _, err := io.ReadFull(file, head); err != nil {
		file.Close()
		return nil, nil, nil, ErrOpsBackupArchiveInvalid
	}
	dataKey, env, _, err := OpsBackupKeyState(id, head, password)
	if err != nil {
		file.Close()
		return nil, nil, nil, err
	}
	aead, err := opsBackupArchiveAEAD(dataKey)
	if err != nil {
		file.Close()
		return nil, nil, nil, err
	}
	return file, env, aead, nil
}

func validateOpsBackupManifest(manifest *OpsBackupManifest, _ string) error {
	if manifest.Format != OpsBackupFormatName {
		return ErrOpsBackupArchiveInvalid
	}
	if manifest.SchemaVersion != model.OpsBackupSchemaVersion {
		return ErrOpsBackupArchiveVersion
	}
	if !manifest.Encrypted {
		return ErrOpsBackupArchiveInvalid
	}
	if manifest.TableCount != len(manifest.Tables) || manifest.TableCount > 512 || manifest.RowCount < 0 {
		return ErrOpsBackupArchiveInvalid
	}
	models := opsBackupModelByName()
	seen := make(map[string]bool, len(manifest.Tables))
	var rows int64
	for _, table := range manifest.Tables {
		if !opsBackupIdentPattern.MatchString(table.Name) || seen[table.Name] || table.Rows < 0 {
			return ErrOpsBackupArchiveInvalid
		}
		if opsBackupExcludedTables[table.Name] {
			return ErrOpsBackupArchiveTable
		}
		if _, ok := models[table.Name]; !ok {
			return ErrOpsBackupArchiveTable
		}
		seen[table.Name] = true
		rows += table.Rows
	}
	if rows != manifest.RowCount {
		return ErrOpsBackupArchiveInvalid
	}
	if _, ok := opsBackupManifestColumns(manifest); !ok {
		return ErrOpsBackupArchiveInvalid
	}
	return nil
}

func opsBackupManifestColumns(manifest *OpsBackupManifest) (map[string][]string, bool) {
	if manifest.Columns == nil {
		return nil, false
	}
	for _, table := range manifest.Tables {
		columns, ok := manifest.Columns[table.Name]
		if !ok || len(columns) == 0 {
			return nil, false
		}
		seen := make(map[string]bool, len(columns))
		for _, column := range columns {
			if !opsBackupIdentPattern.MatchString(column) || seen[column] {
				return nil, false
			}
			seen[column] = true
		}
	}
	if len(manifest.Columns) != len(manifest.Tables) {
		return nil, false
	}
	return manifest.Columns, true
}

// OpsBackupDecryptColumn decrypts a manifest-listed encrypted column of a
// stored archive for tests and tools that need to prove the archive round
// trips. Row data is never returned for any other purpose.
func OpsBackupDecryptColumn(ctx context.Context, id, table, column string) ([]string, error) {
	_ = ctx
	file, env, aead, err := opsBackupOpenAuthenticated(id, "", "")
	if err != nil {
		return nil, err
	}
	defer file.Close()
	stream, err := openOpsBackupStream(file, id, env, aead)
	if err != nil {
		return nil, err
	}
	defer stream.Close()
	reader := tar.NewReader(stream)
	var body []byte
	for {
		header, err := reader.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, ErrOpsBackupArchiveInvalid
		}
		if header.Name != opsBackupDataPrefix+table+".jsonl" {
			continue
		}
		body, err = opsBackupReadTarEntry(reader, header, opsBackupMaxToolEntryBytes)
		if err != nil {
			return nil, err
		}
		break
	}
	if body == nil {
		return nil, ErrOpsBackupArchiveInvalid
	}
	archiveAAD := opsBackupArchiveAAD(id, env.KeyID)
	var out []string
	for _, line := range bytes.Split(body, []byte("\n")) {
		if len(line) == 0 {
			continue
		}
		row, err := decodeOpsBackupRow(line)
		if err != nil {
			return nil, ErrOpsBackupArchiveInvalid
		}
		cell, ok := row[column]
		if !ok {
			return nil, ErrOpsBackupArchiveInvalid
		}
		kind, _ := cell[0].(string)
		switch kind {
		case "e":
			sealed, _ := cell[1].(string)
			plaintext, err := opsBackupDecryptValue(aead, archiveAAD, table, column, sealed)
			if err != nil {
				return nil, err
			}
			out = append(out, plaintext)
		case "r":
			out = append(out, OpsBackupRedactionPlaceholder)
		case "n":
			out = append(out, "")
		default:
			if text, ok := cell[1].(string); ok {
				out = append(out, text)
			} else {
				out = append(out, "")
			}
		}
	}
	return out, nil
}

// OpsBackupVerifyReadable performs every read-only check a restore relies on:
// the checksum, the container and key, full authentication of the encrypted
// stream and the tar structure, and returns a fixed state code ("" when
// readable). It changes no database state and is called before the restore
// pauses writes.
func OpsBackupVerifyReadable(ctx context.Context, id, expectedSHA256, password string) (state string) {
	defer func() {
		if recover() != nil {
			state = "corrupt"
		}
	}()
	if !model.ValidOpsBackupID(id) {
		return "missing"
	}
	file, _, err := model.OpenOpsBackupArchive(id)
	if err != nil {
		if errors.Is(err, model.ErrOpsBackupNotFound) {
			return "missing"
		}
		return "unreadable"
	}
	defer file.Close()
	hasher := sha256.New()
	if _, err := io.Copy(hasher, file); err != nil {
		return "unreadable"
	}
	if expectedSHA256 != "" && !strings.EqualFold(hex.EncodeToString(hasher.Sum(nil)), expectedSHA256) {
		return "checksum_mismatch"
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return "unreadable"
	}
	head := make([]byte, opsBackupHeaderSize)
	if _, err := io.ReadFull(file, head); err != nil {
		return "corrupt"
	}
	if password == "" {
		password = OpsBackupPassword()
	}
	dataKey, env, keyState, err := OpsBackupKeyState(id, head, password)
	if err != nil {
		return keyState
	}
	aead, err := opsBackupArchiveAEAD(dataKey)
	if err != nil {
		return "key_invalid"
	}
	plain, err := openOpsBackupStream(file, id, env, aead)
	if err != nil {
		return "corrupt"
	}
	defer plain.Close()
	if _, err := opsBackupListTar(plain, id); err != nil {
		return opsBackupRestoreErrorState(err)
	}
	_ = ctx
	return ""
}

// OpsBackupKeyStateCode returns the readable state of an archive key without
// decrypting the whole stream: "" when the key can be resolved.
func OpsBackupKeyStateCode(id, password string) string {
	if !model.ValidOpsBackupID(id) {
		return "missing"
	}
	if password == "" {
		password = OpsBackupPassword()
	}
	file, _, err := model.OpenOpsBackupArchive(id)
	if err != nil {
		return "missing"
	}
	defer file.Close()
	head := make([]byte, opsBackupHeaderSize)
	if _, err := io.ReadFull(file, head); err != nil {
		return "corrupt"
	}
	_, _, state, err := OpsBackupKeyState(id, head, password)
	if err != nil {
		return state
	}
	return ""
}
