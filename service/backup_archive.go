package service

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"io"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
)

const (
	BackupArchiveVersion = 1
	BackupMaxManifestBytes = 64 << 10
	BackupMaxPayloadBytes = 32 << 20
	BackupMaxCompressedBytes = 40 << 20
	BackupMaxRowBytes = 256 << 10
	BackupMaxRows = 100000
	backupMaxTables = 128
	backupMaxColumns = 128
)

var (
	ErrBackupArchive = errors.New("Backup archive is invalid or incompatible")
	ErrBackupUnavailable = errors.New("Backup operation is unavailable")
	backupIdentifier = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)
	backupInteger = regexp.MustCompile(`^(0|-?[1-9][0-9]*)$`)
	backupDecimal = regexp.MustCompile(`^-?(0|[1-9][0-9]*)(\.[0-9]*[1-9])?$`)
	backupHexID = regexp.MustCompile(`^[0-9a-f]{32}$`)
	backupDigest = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// Store IDs are deployment-issued opaque identities, never DSNs. Two independent
// stores remain independent even when their dialects happen to be the same.
type BackupTopology struct {
	PrimaryDialect string `json:"primary_dialect"`
	LogDialect string `json:"log_dialect"`
	LogMode string `json:"log_mode"`
	PrimaryStoreID string `json:"primary_store_id"`
	LogStoreID string `json:"log_store_id"`
}

func (t BackupTopology) Validate() error {
	if !slices.Contains([]string{"sqlite", "mysql", "postgres"}, t.PrimaryDialect) ||
		!slices.Contains([]string{"sqlite", "mysql", "postgres", "clickhouse"}, t.LogDialect) ||
		!backupHexID.MatchString(t.PrimaryStoreID) || !backupHexID.MatchString(t.LogStoreID) {
		return ErrBackupArchive
	}
	switch t.LogMode {
	case "shared":
		if t.PrimaryStoreID != t.LogStoreID || t.PrimaryDialect != t.LogDialect {
			return ErrBackupArchive
		}
	case "independent":
		if t.PrimaryStoreID == t.LogStoreID {
			return ErrBackupArchive
		}
	default:
		return ErrBackupArchive
	}
	return nil
}

func (t BackupTopology) ValidateRestore() error {
	if t.Validate() != nil || t.LogDialect == "clickhouse" {
		return ErrBackupUnavailable
	}
	return nil
}

type BackupColumn struct {
	Name string `json:"name"`
	Kind string `json:"kind"`
	Nullable bool `json:"nullable"`
	Unsigned bool `json:"unsigned"`
	Identity bool `json:"identity"`
}

type BackupTableSchema struct {
	Store string `json:"store"`
	Table string `json:"table"`
	Columns []BackupColumn `json:"columns"`
}

func (t BackupTableSchema) Member() string { return t.Store + "/" + t.Table + ".jsonl" }

// Schema is supplied by the trusted exporter/reader, never learned from an
// uploaded manifest. There is deliberately no default all-tables schema.
type BackupSchema struct {
	Version uint32 `json:"version"`
	Tables []BackupTableSchema `json:"tables"`
}

func (s BackupSchema) Validate() error {
	if s.Version == 0 || len(s.Tables) == 0 || len(s.Tables) > backupMaxTables {
		return ErrBackupArchive
	}
	previous := ""
	for _, table := range s.Tables {
		member := table.Member()
		if !slices.Contains([]string{"primary", "log"}, table.Store) || !backupIdentifier.MatchString(table.Table) ||
			member <= previous || len(table.Columns) == 0 || len(table.Columns) > backupMaxColumns {
			return ErrBackupArchive
		}
		// Live capabilities and the recovery journal must not be rolled back by
		// a data restore, even if a future caller accidentally includes them.
		if slices.Contains([]string{"user_sessions", "security_proofs", "security_verifications", "system_operation_lock", "backup_archives"}, table.Table) {
			return ErrBackupArchive
		}
		seen := make(map[string]bool, len(table.Columns))
		for _, column := range table.Columns {
			if !backupIdentifier.MatchString(column.Name) || seen[column.Name] ||
				!slices.Contains([]string{"text", "bool", "integer", "decimal", "binary"}, column.Kind) ||
				(column.Identity && (column.Kind != "integer" || column.Nullable)) || (column.Unsigned && column.Kind != "integer") {
				return ErrBackupArchive
			}
			seen[column.Name] = true
		}
		previous = member
	}
	return nil
}

type BackupValue struct {
	Type string `json:"type"`
	Value common.RawMessage `json:"value"`
}

type BackupRow struct {
	Values []BackupValue `json:"values"`
}

type BackupSource struct {
	Build string `json:"build"`
	CreatedAt string `json:"created_at"`
	Topology BackupTopology `json:"topology"`
}

type BackupTableManifest struct {
	Schema BackupTableSchema `json:"schema"`
	Member string `json:"member"`
	Rows int64 `json:"rows"`
	Bytes int64 `json:"bytes"`
	SHA256 string `json:"sha256"`
}

type BackupManifest struct {
	Product string `json:"product"`
	FormatVersion uint32 `json:"format_version"`
	SchemaVersion uint32 `json:"schema_version"`
	Source BackupSource `json:"source"`
	Tables []BackupTableManifest `json:"tables"`
	PayloadSHA256 string `json:"payload_sha256"`
}

type BackupEnvelope struct {
	Manifest BackupManifest `json:"manifest"`
	ManifestSHA256 string `json:"manifest_sha256"`
}

// Only the complete bounded decoder creates an inspection. The underlying
// manifest is not exported as mutable state or accepted as proof from a caller.
type BackupInspection struct {
	manifest BackupManifest
	digest string
	schemaDigest string
}

func (i *BackupInspection) Digest() string {
	if i == nil { return "" }
	return i.digest
}

func (i *BackupInspection) SchemaDigest() string {
	if i == nil { return "" }
	return i.schemaDigest
}

func (i *BackupInspection) Metadata() (BackupManifest, error) {
	if i == nil { return BackupManifest{}, ErrBackupArchive }
	raw, err := common.Marshal(i.manifest)
	if err != nil { return BackupManifest{}, ErrBackupArchive }
	var result BackupManifest
	if common.Unmarshal(raw, &result) != nil { return BackupManifest{}, ErrBackupArchive }
	return result, nil
}

func backupSHA256(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// Canonical JSON is the exact common.Marshal encoding of these typed structs.
// Re-encoding rejects unknown/duplicate fields, missing fields, alternative
// number spellings and trailing JSON without relying on permissive decoders.
func backupCanonicalJSON(raw []byte, value any) error {
	if common.Unmarshal(raw, value) != nil { return ErrBackupArchive }
	canonical, err := common.Marshal(value)
	if err != nil || !bytes.Equal(raw, canonical) { return ErrBackupArchive }
	return nil
}

func backupRowJSON(row BackupRow, schema BackupTableSchema) ([]byte, error) {
	if len(row.Values) != len(schema.Columns) { return nil, ErrBackupArchive }
	// Work on a copy: normalization must not change the caller's row buffers.
	row.Values = slices.Clone(row.Values)
	for index, column := range schema.Columns {
		value := &row.Values[index]
		if len(value.Value) > BackupMaxRowBytes/2 { return nil, ErrBackupArchive }
		if value.Type == "null" {
			if !column.Nullable || string(value.Value) != "null" { return nil, ErrBackupArchive }
			continue
		}
		if value.Type != column.Kind { return nil, ErrBackupArchive }
		switch value.Type {
		case "text", "binary":
			var text string
			if common.Unmarshal(value.Value, &text) != nil || !utf8.ValidString(text) { return nil, ErrBackupArchive }
			if value.Type == "binary" {
				decoded, err := base64.StdEncoding.Strict().DecodeString(text)
				if err != nil || base64.StdEncoding.EncodeToString(decoded) != text { return nil, ErrBackupArchive }
			} else if strings.ContainsRune(text, '\x00') {
				return nil, ErrBackupArchive // PostgreSQL TEXT cannot contain NUL.
			}
			canonical, err := common.Marshal(text)
			if err != nil { return nil, ErrBackupArchive }
			value.Value = canonical
		case "bool":
			if string(value.Value) != "true" && string(value.Value) != "false" { return nil, ErrBackupArchive }
		case "integer":
			text := string(value.Value)
			if len(text) > 20 || !backupInteger.MatchString(text) { return nil, ErrBackupArchive }
			if column.Unsigned {
				if _, err := strconv.ParseUint(text, 10, 64); err != nil { return nil, ErrBackupArchive }
			} else if _, err := strconv.ParseInt(text, 10, 64); err != nil { return nil, ErrBackupArchive }
		case "decimal":
			text := string(value.Value)
			if len(text) > 128 || !backupDecimal.MatchString(text) || text == "-0" { return nil, ErrBackupArchive }
		default:
			return nil, ErrBackupArchive
		}
	}
	raw, err := common.Marshal(row)
	if err != nil || len(raw) > BackupMaxRowBytes { return nil, ErrBackupArchive }
	return raw, nil
}

func backupValidateRows(raw []byte, table BackupTableManifest) error {
	if len(raw) == 0 {
		if table.Rows != 0 { return ErrBackupArchive }
		return nil
	}
	if raw[len(raw)-1] != '\n' { return ErrBackupArchive }
	scanner := bufio.NewScanner(bytes.NewReader(raw))
	scanner.Buffer(make([]byte, 4096), BackupMaxRowBytes+2)
	var count int64
	for scanner.Scan() {
		line := scanner.Bytes()
		if len(line) == 0 || len(line) > BackupMaxRowBytes { return ErrBackupArchive }
		var row BackupRow
		if common.Unmarshal(line, &row) != nil { return ErrBackupArchive }
		canonical, err := backupRowJSON(row, table.Schema)
		if err != nil || !bytes.Equal(line, canonical) { return ErrBackupArchive }
		count++
		if count > table.Rows || count > BackupMaxRows { return ErrBackupArchive }
	}
	if scanner.Err() != nil || count != table.Rows { return ErrBackupArchive }
	return nil
}

func backupValidateManifest(envelope BackupEnvelope, schema BackupSchema) error {
	manifest := envelope.Manifest
	if schema.Validate() != nil || manifest.Product != "new-api" || manifest.FormatVersion != BackupArchiveVersion ||
		manifest.SchemaVersion != schema.Version || len(manifest.Tables) != len(schema.Tables) ||
		manifest.Source.Topology.Validate() != nil || len(manifest.Source.Build) == 0 || len(manifest.Source.Build) > 128 ||
		strings.ContainsAny(manifest.Source.Build, "\r\n\x00") || !utf8.ValidString(manifest.Source.Build) ||
		!backupDigest.MatchString(manifest.PayloadSHA256) || !backupDigest.MatchString(envelope.ManifestSHA256) {
		return ErrBackupArchive
	}
	created, err := time.Parse(time.RFC3339, manifest.Source.CreatedAt)
	if err != nil || created.Format(time.RFC3339) != manifest.Source.CreatedAt || !strings.HasSuffix(manifest.Source.CreatedAt, "Z") || created.Unix() <= 0 {
		return ErrBackupArchive
	}
	raw, err := common.Marshal(manifest)
	if err != nil || backupSHA256(raw) != envelope.ManifestSHA256 { return ErrBackupArchive }
	var totalRows, totalBytes int64
	for index, table := range manifest.Tables {
		trusted, err := common.Marshal(schema.Tables[index])
		actual, encodeErr := common.Marshal(table.Schema)
		if err != nil || encodeErr != nil || !bytes.Equal(trusted, actual) || table.Member != schema.Tables[index].Member() ||
			table.Rows < 0 || table.Rows > BackupMaxRows || table.Bytes < 0 || table.Bytes > BackupMaxPayloadBytes || !backupDigest.MatchString(table.SHA256) {
			return ErrBackupArchive
		}
		totalRows += table.Rows
		totalBytes += table.Bytes
		if totalRows > BackupMaxRows || totalBytes > BackupMaxPayloadBytes { return ErrBackupArchive }
	}
	return nil
}

// EncodeBackupArchive encodes already-exported typed rows; it never queries a
// database and is not a claim of a complete/cross-dialect row exporter.
func EncodeBackupArchive(schema BackupSchema, source BackupSource, sections map[string][]BackupRow) ([]byte, error) {
	if schema.Validate() != nil || len(sections) != len(schema.Tables) { return nil, ErrBackupArchive }
	manifest := BackupManifest{Product: "new-api", FormatVersion: BackupArchiveVersion, SchemaVersion: schema.Version, Source: source}
	payloads := make([][]byte, 0, len(schema.Tables))
	payloadHash := sha256.New()
	var totalRows, totalBytes int64
	for _, table := range schema.Tables {
		rows, exists := sections[table.Member()]
		if !exists || len(rows) > BackupMaxRows { return nil, ErrBackupArchive }
		totalRows += int64(len(rows))
		if totalRows > BackupMaxRows { return nil, ErrBackupArchive }
		var payload bytes.Buffer
		for _, row := range rows {
			raw, err := backupRowJSON(row, table)
			if err != nil || totalBytes+int64(len(raw))+1 > BackupMaxPayloadBytes { return nil, ErrBackupArchive }
			payload.Write(raw)
			payload.WriteByte('\n')
			totalBytes += int64(len(raw))+1
		}
		raw := payload.Bytes()
		manifest.Tables = append(manifest.Tables, BackupTableManifest{Schema: table, Member: table.Member(), Rows: int64(len(rows)), Bytes: int64(len(raw)), SHA256: backupSHA256(raw)})
		payloadHash.Write(raw)
		payloads = append(payloads, raw)
	}
	manifest.PayloadSHA256 = hex.EncodeToString(payloadHash.Sum(nil))
	rawManifest, err := common.Marshal(manifest)
	if err != nil { return nil, ErrBackupArchive }
	envelope := BackupEnvelope{Manifest: manifest, ManifestSHA256: backupSHA256(rawManifest)}
	if backupValidateManifest(envelope, schema) != nil { return nil, ErrBackupArchive }
	rawEnvelope, err := common.Marshal(envelope)
	if err != nil || len(rawEnvelope) > BackupMaxManifestBytes { return nil, ErrBackupArchive }
	var output bytes.Buffer
	compressed := gzip.NewWriter(&output)
	archive := tar.NewWriter(compressed)
	members := append([][]byte{rawEnvelope}, payloads...)
	for index, member := range members {
		name := "manifest.json"
		if index > 0 { name = manifest.Tables[index-1].Member }
		if archive.WriteHeader(&tar.Header{Name: name, Mode: 0600, Size: int64(len(member)), Typeflag: tar.TypeReg, Format: tar.FormatUSTAR}) != nil {
			return nil, ErrBackupArchive
		}
		if _, err := archive.Write(member); err != nil { return nil, ErrBackupArchive }
	}
	if archive.Close() != nil || compressed.Close() != nil || output.Len() > BackupMaxCompressedBytes { return nil, ErrBackupArchive }
	return output.Bytes(), nil
}

func InspectBackupArchive(input io.Reader, schema BackupSchema) (*BackupInspection, error) {
	if input == nil || schema.Validate() != nil { return nil, ErrBackupArchive }
	raw, err := io.ReadAll(io.LimitReader(input, BackupMaxCompressedBytes+1))
	if err != nil || len(raw) == 0 || len(raw) > BackupMaxCompressedBytes { return nil, ErrBackupArchive }
	stream := bytes.NewReader(raw) // ByteReader prevents gzip from reading a trailing member ahead.
	compressed, err := gzip.NewReader(stream)
	if err != nil { return nil, ErrBackupArchive }
	defer compressed.Close()
	compressed.Multistream(false)
	// Includes bounded USTAR headers/padding and exactly two end blocks.
	bounded := &io.LimitedReader{R: compressed, N: BackupMaxPayloadBytes + BackupMaxManifestBytes + (backupMaxTables+1)*1024 + 1024 + 1}
	archive := tar.NewReader(bounded)
	header, err := archive.Next()
	if err != nil || !backupRegularMember(header, "manifest.json", BackupMaxManifestBytes) { return nil, ErrBackupArchive }
	rawEnvelope, err := io.ReadAll(io.LimitReader(archive, BackupMaxManifestBytes+1))
	if err != nil || len(rawEnvelope) != int(header.Size) { return nil, ErrBackupArchive }
	var envelope BackupEnvelope
	if backupCanonicalJSON(rawEnvelope, &envelope) != nil || backupValidateManifest(envelope, schema) != nil { return nil, ErrBackupArchive }
	payloadHash := sha256.New()
	for _, table := range envelope.Manifest.Tables {
		header, err := archive.Next()
		if err != nil || !backupRegularMember(header, table.Member, table.Bytes) || header.Size != table.Bytes { return nil, ErrBackupArchive }
		payload, err := io.ReadAll(io.LimitReader(archive, table.Bytes+1))
		if err != nil || int64(len(payload)) != table.Bytes || backupSHA256(payload) != table.SHA256 || backupValidateRows(payload, table) != nil { return nil, ErrBackupArchive }
		payloadHash.Write(payload)
		clear(payload)
	}
	if _, err := archive.Next(); err != io.EOF { return nil, ErrBackupArchive }
	// Force gzip CRC/length verification; reject tar suffixes, concatenated gzip
	// members and even whitespace/zero padding outside the single tar stream.
	trailing, err := io.ReadAll(io.LimitReader(bounded, 1))
	if err != nil || len(trailing) != 0 || bounded.N <= 0 || stream.Len() != 0 ||
		hex.EncodeToString(payloadHash.Sum(nil)) != envelope.Manifest.PayloadSHA256 { return nil, ErrBackupArchive }
	schemaRaw, err := common.Marshal(schema)
	if err != nil { return nil, ErrBackupArchive }
	return &BackupInspection{manifest: envelope.Manifest, digest: backupSHA256(raw), schemaDigest: backupSHA256(schemaRaw)}, nil
}

func backupRegularMember(header *tar.Header, name string, maximum int64) bool {
	return header != nil && header.Name == name && header.Typeflag == tar.TypeReg && header.Format == tar.FormatUSTAR &&
		header.Mode == 0600 && header.Linkname == "" && len(header.PAXRecords) == 0 && len(header.Xattrs) == 0 &&
		header.Size >= 0 && header.Size <= maximum
}
