package service

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
)

const backupMaxSealedBytes = 60 << 20

// Only Linux currently has a verified no-follow/private-mode implementation in
// this slice. Other platforms fail closed rather than treating mode bits as ACLs.
// The codec, inventory and operation journal remain platform-independent.
type BackupFileStore struct {
	root *os.Root
	inventory *model.BackupArchiveInventory
}

func OpenBackupFileStore(directory string, inventory *model.BackupArchiveInventory) (*BackupFileStore, error) {
	if runtime.GOOS != "linux" || inventory == nil || !filepath.IsAbs(directory) || filepath.Clean(directory) != directory { return nil, ErrBackupUnavailable }
	root, err := os.OpenRoot(string(os.PathSeparator))
	if err != nil { return nil, ErrBackupUnavailable }
	components := strings.Split(strings.TrimPrefix(directory, string(os.PathSeparator)), string(os.PathSeparator))
	if len(components) == 0 || components[0] == "" { root.Close(); return nil, ErrBackupUnavailable }
	for index, component := range components {
		if component == "" || component == "." || component == ".." { root.Close(); return nil, ErrBackupUnavailable }
		info, err := root.Lstat(component)
		if errors.Is(err, os.ErrNotExist) && index == len(components)-1 {
			err = root.Mkdir(component, 0700)
			if err == nil || errors.Is(err, os.ErrExist) { info, err = root.Lstat(component) }
		}
		if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 { root.Close(); return nil, ErrBackupUnavailable }
		next, err := root.OpenRoot(component)
		if err != nil { root.Close(); return nil, ErrBackupUnavailable }
		opened, openErr := next.Stat(".")
		current, currentErr := root.Lstat(component)
		root.Close()
		if openErr != nil || currentErr != nil || current.Mode()&os.ModeSymlink != 0 || !os.SameFile(info, opened) || !os.SameFile(info, current) {
			next.Close()
			return nil, ErrBackupUnavailable
		}
		root = next
	}
	info, err := root.Stat(".")
	if err != nil || info.Mode().Perm() != 0700 { root.Close(); return nil, ErrBackupUnavailable }
	return &BackupFileStore{root: root, inventory: inventory}, nil
}

func (s *BackupFileStore) Close() error {
	if s == nil || s.root == nil { return nil }
	return s.root.Close()
}

func backupSecretPurpose(ownerID int64, archiveID string) string {
	return "backup_archives/payload/v1/" + strconv.FormatInt(ownerID, 10) + "/" + archiveID
}

// Save accepts bytes, not client filesystem paths or URLs. It validates before
// reserving an immutable record and creating one exclusive, private file.
func (s *BackupFileStore) Save(ctx context.Context, ownerID int64, archiveID string, raw []byte, schema BackupSchema, safety *model.SystemOperationExpectation) (*model.BackupArchiveRecord, error) {
	if s == nil || s.root == nil || ownerID <= 0 || !backupHexID.MatchString(archiveID) { return nil, ErrBackupUnavailable }
	if err := ctx.Err(); err != nil { return nil, err }
	inspection, err := InspectBackupArchive(bytes.NewReader(raw), schema)
	if err != nil { return nil, err }
	sealed, err := common.SealSecret(raw, backupSecretPurpose(ownerID, archiveID))
	if err != nil { return nil, err }
	if len(sealed) > backupMaxSealedBytes { return nil, ErrBackupArchive }
	topologyRaw, err := common.Marshal(inspection.manifest.Source.Topology)
	if err != nil { return nil, ErrBackupArchive }
	row := model.BackupArchiveRecord{ArchiveID: archiveID, OwnerID: ownerID, FileName: archiveID+".sealed", Digest: inspection.digest,
		TopologyDigest: backupSHA256(topologyRaw), SchemaDigest: inspection.schemaDigest, CipherSHA256: backupSHA256([]byte(sealed)), CipherBytes: int64(len(sealed))}
	if err := s.inventory.Reserve(ctx, row, safety); err != nil { return nil, err }
	// Linux O_NOFOLLOW + O_NONBLOCK: a raced symlink/FIFO is not followed or
	// allowed to block a secret-bearing operation. O_EXCL prevents overwrite.
	file, err := s.root.OpenFile(row.FileName, os.O_WRONLY|os.O_CREATE|os.O_EXCL|0x20000|0x800, 0600)
	if err != nil { return nil, ErrBackupUnavailable }
	written, writeErr := io.WriteString(file, sealed)
	syncErr := file.Sync()
	closeErr := file.Close()
	if writeErr != nil || written != len(sealed) || syncErr != nil || closeErr != nil { return nil, ErrBackupUnavailable }
	dir, err := s.root.Open(".")
	if err != nil { return nil, ErrBackupUnavailable }
	syncErr, closeErr = dir.Sync(), dir.Close()
	if syncErr != nil || closeErr != nil { return nil, ErrBackupUnavailable }
	// Read/decrypt/inspect the persisted file before publishing ready. Failed or
	// unknown completion keeps the writing record retention-protected.
	opened, _, err := s.readRecord(ctx, &row, schema)
	clear(opened)
	if err != nil { return nil, err }
	if err := s.inventory.Complete(ctx, ownerID, archiveID, inspection.digest); err != nil { return nil, err }
	return s.inventory.Read(ctx, ownerID, archiveID)
}

func (s *BackupFileStore) Read(ctx context.Context, ownerID int64, archiveID string, schema BackupSchema) ([]byte, *BackupInspection, error) {
	if s == nil || s.root == nil { return nil, nil, ErrBackupUnavailable }
	row, err := s.inventory.Read(ctx, ownerID, archiveID)
	if err != nil { return nil, nil, err }
	if row.State != model.BackupArchiveReady { return nil, nil, ErrBackupArchive }
	return s.readRecord(ctx, row, schema)
}

func (s *BackupFileStore) readRecord(ctx context.Context, row *model.BackupArchiveRecord, schema BackupSchema) ([]byte, *BackupInspection, error) {
	if err := ctx.Err(); err != nil { return nil, nil, err }
	if row.OwnerID <= 0 || !backupHexID.MatchString(row.ArchiveID) || row.FileName != row.ArchiveID+".sealed" ||
		!backupDigest.MatchString(row.CipherSHA256) || row.CipherBytes <= 0 || row.CipherBytes > backupMaxSealedBytes { return nil, nil, ErrBackupArchive }
	info, err := s.root.Lstat(row.FileName)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0600 || info.Size() != row.CipherBytes { return nil, nil, ErrBackupArchive }
	file, err := s.root.OpenFile(row.FileName, os.O_RDONLY|0x20000|0x800, 0)
	if err != nil { return nil, nil, ErrBackupArchive }
	defer file.Close()
	openedInfo, err := file.Stat()
	if err != nil || !openedInfo.Mode().IsRegular() || openedInfo.Mode().Perm() != 0600 || !os.SameFile(info, openedInfo) { return nil, nil, ErrBackupArchive }
	ciphertext, err := io.ReadAll(io.LimitReader(file, row.CipherBytes+1))
	if err != nil || int64(len(ciphertext)) != row.CipherBytes || backupSHA256(ciphertext) != row.CipherSHA256 { return nil, nil, ErrBackupArchive }
	raw, err := common.OpenSecret(string(ciphertext), backupSecretPurpose(row.OwnerID, row.ArchiveID))
	clear(ciphertext)
	if err != nil { return nil, nil, err }
	inspection, err := InspectBackupArchive(bytes.NewReader(raw), schema)
	if err != nil || inspection.digest != row.Digest || inspection.schemaDigest != row.SchemaDigest {
		clear(raw)
		return nil, nil, ErrBackupArchive
	}
	topologyRaw, err := common.Marshal(inspection.manifest.Source.Topology)
	if err != nil || backupSHA256(topologyRaw) != row.TopologyDigest { clear(raw); return nil, nil, ErrBackupArchive }
	if err := ctx.Err(); err != nil { clear(raw); return nil, nil, err }
	return raw, inspection, nil
}

// Delete never accepts a file/path list. Only a durable claimed inventory record
// can name its one sealed member. Safety/writing/active/uncertain records cannot
// be claimed, and a crash after claim can only retry that same unlink.
func (s *BackupFileStore) Delete(ctx context.Context, ownerID int64, archiveID string, schema BackupSchema) error {
	if s == nil || s.root == nil { return ErrBackupUnavailable }
	row, err := s.inventory.ClaimDeletion(ctx, ownerID, archiveID)
	if err != nil { return err }
	if row.FileName != row.ArchiveID+".sealed" || !backupHexID.MatchString(row.ArchiveID) { return ErrBackupArchive }
	_, statErr := s.root.Lstat(row.FileName)
	if !errors.Is(statErr, os.ErrNotExist) {
		if statErr != nil { return ErrBackupUnavailable }
		raw, _, err := s.readRecord(ctx, row, schema)
		clear(raw)
		if err != nil { return err }
		if err := s.root.Remove(row.FileName); err != nil && !errors.Is(err, os.ErrNotExist) { return ErrBackupUnavailable }
	}
	directory, err := s.root.Open(".")
	if err != nil { return ErrBackupUnavailable }
	syncErr, closeErr := directory.Sync(), directory.Close()
	if syncErr != nil || closeErr != nil { return ErrBackupUnavailable }
	return s.inventory.CompleteDeletion(ctx, *row)
}

func (s *BackupFileStore) Retain(ctx context.Context, ownerID, before int64, limit int, schema BackupSchema) (int, error) {
	if s == nil { return 0, ErrBackupUnavailable }
	rows, err := s.inventory.RetentionCandidates(ctx, ownerID, before, limit)
	if err != nil { return 0, err }
	deleted := 0
	for _, row := range rows {
		if err := s.Delete(ctx, ownerID, row.ArchiveID, schema); err != nil { return deleted, err }
		deleted++
	}
	return deleted, nil
}
