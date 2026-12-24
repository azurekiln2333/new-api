package model

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/logger"
	"gorm.io/gorm/schema"
)

// Stored reference banks let an administrator adopt a published fingerprint
// bank without a redeploy. The bundle and its detector are kept in this
// database, so every instance loads the same verified content after a restart
// and no node has to reach the network at startup.
const (
	// FingerprintBankSourceOfficial marks a bundle downloaded from a published
	// source and verified before storage.
	FingerprintBankSourceOfficial = "official"

	// FingerprintBankActiveOptionKey selects the reference bank every instance
	// loads. The value is a stored bank id, or empty for the built-in bank.
	// It stays an ordinary option so the write keeps the existing audit and node
	// sync obligation.
	FingerprintBankActiveOptionKey = "fingerprint_bank_active"

	// fingerprintBankChunkSize keeps every row far below MySQL's
	// max_allowed_packet, which is 64 MiB even on the minimum supported 5.7.8.
	fingerprintBankChunkSize = 512 * 1024
)

// ErrFingerprintBankNotFound reports a selection that points at no stored bank.
var ErrFingerprintBankNotFound = errors.New("fingerprint bank does not exist")

// FingerprintBank is one verified published reference bank. The detector bytes
// live in FingerprintBankChunk rows, never in this row, so a write stays small
// on MySQL.
type FingerprintBank struct {
	ID             int64  `json:"id" gorm:"primaryKey;autoIncrement"`
	BuiltAt        string `json:"built_at" gorm:"type:varchar(64);not null"`
	ModelCount     int    `json:"model_count" gorm:"not null"`
	BankSHA256     string `json:"bank_sha256" gorm:"type:varchar(64);not null;uniqueIndex:idx_fingerprint_banks_bank_sha256"`
	DetectorSHA256 string `json:"detector_sha256" gorm:"type:varchar(64);not null"`
	BankJSON       string `json:"-" gorm:"type:text;not null"`
	DetectorSize   int64  `json:"detector_size" gorm:"not null"`
	Source         string `json:"source" gorm:"type:varchar(16);not null"`
	CreatedAt      int64  `json:"created_at" gorm:"type:bigint;not null"`
	CreatedBy      int    `json:"created_by" gorm:"not null"`
}

func (FingerprintBank) TableName() string { return "fingerprint_banks" }

// FingerprintBankChunk is one ordered slice of a stored detector.
type FingerprintBankChunk struct {
	BankID  int64  `gorm:"primaryKey;autoIncrement:false"`
	Seq     int    `gorm:"primaryKey;autoIncrement:false"`
	Payload []byte `gorm:"not null"`
}

func (FingerprintBankChunk) TableName() string { return "fingerprint_bank_chunks" }

// GormDBDataType keeps the chunk column binary on every supported engine: the
// detector is compressed opaque bytes, not text.
func (FingerprintBankChunk) GormDBDataType(db *gorm.DB, _ *schema.Field) string {
	switch db.Dialector.Name() {
	case "mysql":
		return "longblob"
	case "postgres":
		return "bytea"
	default:
		return "blob"
	}
}

// fingerprintBankChunkCount reports how many rows one detector needs.
func fingerprintBankChunkCount(size int) int {
	if size <= 0 {
		return 0
	}
	return (size + fingerprintBankChunkSize - 1) / fingerprintBankChunkSize
}

// FingerprintBankChunkPayloads splits a verified detector into stored rows.
func FingerprintBankChunkPayloads(detector []byte) [][]byte {
	chunks := make([][]byte, 0, fingerprintBankChunkCount(len(detector)))
	for start := 0; start < len(detector); start += fingerprintBankChunkSize {
		end := min(start+fingerprintBankChunkSize, len(detector))
		chunks = append(chunks, []byte(detector[start:end]))
	}
	return chunks
}

// CreateFingerprintBank stores one already verified bundle and detector. The
// same bundle digest yields the same row, so re-adopting a published release is
// idempotent instead of duplicating several megabytes.
func CreateFingerprintBank(ctx context.Context, bank *FingerprintBank, detector []byte, chunkSize int) error {
	if bank == nil || len(detector) == 0 {
		return errors.New("a fingerprint bank requires a detector payload")
	}
	if chunkSize <= 0 {
		chunkSize = fingerprintBankChunkSize
	}
	bank.DetectorSize = int64(len(detector))
	if fingerprintDigest(detector) != bank.DetectorSHA256 {
		return errors.New("the detector checksum does not match its content")
	}
	if fingerprintDigest([]byte(bank.BankJSON)) != bank.BankSHA256 {
		return errors.New("the bundle checksum does not match its content")
	}
	return DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var existing FingerprintBank
		err := tx.Where("bank_sha256 = ?", bank.BankSHA256).Take(&existing).Error
		if err == nil {
			*bank = existing
			return nil
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if bank.CreatedAt == 0 {
			bank.CreatedAt = common.GetTimestamp()
		}
		if err := tx.Create(bank).Error; err != nil {
			return err
		}
		chunks := make([]FingerprintBankChunk, 0, fingerprintBankChunkCount(len(detector)))
		for seq, start := 0, 0; start < len(detector); seq, start = seq+1, start+chunkSize {
			end := min(start+chunkSize, len(detector))
			chunks = append(chunks, FingerprintBankChunk{BankID: bank.ID, Seq: seq, Payload: detector[start:end]})
		}
		return tx.CreateInBatches(chunks, 64).Error
	})
}

// DeleteFingerprintBank removes a stored bank and its chunks. Only the stored
// copy is affected; the built-in bank is compiled in.
func DeleteFingerprintBank(ctx context.Context, id int64) error {
	return DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("bank_id = ?", id).Delete(&FingerprintBankChunk{}).Error; err != nil {
			return err
		}
		return tx.Where("id = ?", id).Delete(&FingerprintBank{}).Error
	})
}

// ReadFingerprintBank returns one stored bank and its verified detector bytes.
func ReadFingerprintBank(ctx context.Context, id int64) (*FingerprintBank, []byte, error) {
	if id <= 0 {
		return nil, nil, ErrFingerprintBankNotFound
	}
	var bank FingerprintBank
	if err := DB.WithContext(ctx).Where("id = ?", id).Take(&bank).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil, ErrFingerprintBankNotFound
		}
		return nil, nil, err
	}
	content, err := fingerprintBankDetector(ctx, &bank)
	if err != nil {
		return nil, nil, err
	}
	return &bank, content, nil
}

// ReadFingerprintBankByDigest resolves a stored bank by its bundle digest, which
// is what another instance sees in the shared selection.
func ReadFingerprintBankByDigest(ctx context.Context, digest string) (*FingerprintBank, []byte, error) {
	digest = strings.ToLower(strings.TrimSpace(digest))
	if len(digest) != 64 {
		return nil, nil, ErrFingerprintBankNotFound
	}
	var bank FingerprintBank
	if err := DB.WithContext(ctx).Where("bank_sha256 = ?", digest).Take(&bank).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil, ErrFingerprintBankNotFound
		}
		return nil, nil, err
	}
	content, err := fingerprintBankDetector(ctx, &bank)
	if err != nil {
		return nil, nil, err
	}
	return &bank, content, nil
}

// ReadFingerprintBankBySelection resolves the stored bank an option selection
// names, returning the row and its verified detector bytes.
func ReadFingerprintBankBySelection(ctx context.Context, selection string) (*FingerprintBank, []byte, error) {
	id, err := strconv.ParseInt(strings.TrimSpace(selection), 10, 64)
	if err != nil || id <= 0 {
		return nil, nil, ErrFingerprintBankNotFound
	}
	return ReadFingerprintBank(ctx, id)
}

// ListFingerprintBanks returns the most recent stored releases for re-adoption.
func ListFingerprintBanks(ctx context.Context, limit int) ([]FingerprintBank, error) {
	if limit <= 0 || limit > 50 {
		limit = 20
	}
	banks := []FingerprintBank{}
	err := DB.WithContext(ctx).Order("id desc").Limit(limit).Find(&banks).Error
	return banks, err
}

// fingerprintBankDetector joins the chunks in order and re-verifies the digest.
// A damaged or missing chunk fails closed instead of feeding the SDK partial
// data.
func fingerprintBankDetector(ctx context.Context, bank *FingerprintBank) ([]byte, error) {
	var chunks []FingerprintBankChunk
	if err := DB.WithContext(ctx).Where("bank_id = ?", bank.ID).Order("seq").Find(&chunks).Error; err != nil {
		return nil, err
	}
	content := make([]byte, 0, bank.DetectorSize)
	for index, chunk := range chunks {
		if chunk.Seq != index {
			return nil, errors.New("the stored fingerprint detector has a missing chunk")
		}
		if int64(len(chunk.Payload)) > fingerprintBankChunkSize {
			return nil, errors.New("the stored fingerprint detector has a damaged chunk")
		}
		content = append(content, chunk.Payload...)
	}
	if int64(len(content)) != bank.DetectorSize {
		return nil, errors.New("the stored fingerprint detector has an unexpected size")
	}
	if fingerprintDigest(content) != bank.DetectorSHA256 {
		return nil, errors.New("the stored fingerprint detector checksum does not match its content")
	}
	return content, nil
}

// ActiveFingerprintBankSelection returns the authoritative stored-bank id
// selected for every instance. The database is the source of truth: a node may
// apply the fingerprint sync topic before its options topic has reloaded.
func ActiveFingerprintBankSelection(ctx context.Context) (int64, error) {
	var option Option
	err := DB.WithContext(ctx).Where(&Option{Key: FingerprintBankActiveOptionKey}).Take(&option).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	value := strings.TrimSpace(option.Value)
	if value == "" || value == "0" {
		return 0, nil
	}
	id, err := strconv.ParseInt(value, 10, 64)
	if err != nil || id <= 0 {
		return 0, ErrFingerprintBankNotFound
	}
	return id, nil
}

// ActiveFingerprintBank returns the stored bank the selection points at, or nil
// for the built-in bank. A selection that names a removed bank reports
// ErrFingerprintBankNotFound, so the caller keeps the built-in bank and can
// show the reason instead of silently scoring with different data.
func ActiveFingerprintBank(ctx context.Context) (*FingerprintBank, error) {
	id, err := ActiveFingerprintBankSelection(ctx)
	if err != nil || id == 0 {
		return nil, err
	}
	bank, _, err := ReadFingerprintBank(ctx, id)
	return bank, err
}

// SetActiveFingerprintBank writes the instance-wide selection as an ordinary
// option, so the change carries the same audit event and node sync bump as any
// other administrator setting. An id of 0 selects the built-in bank.
func SetActiveFingerprintBank(ctx context.Context, id int64) error {
	value := ""
	if id > 0 {
		value = strconv.FormatInt(id, 10)
	}
	return SetFingerprintBankSelection(ctx, value)
}

// SetFingerprintBankSelection stores one selection value verbatim; the
// controller uses it to reuse a single audited write for update and reset.
func SetFingerprintBankSelection(ctx context.Context, value string) error {
	value = strings.TrimSpace(value)
	if value != "" {
		id, err := strconv.ParseInt(value, 10, 64)
		if err != nil || id <= 0 {
			return ErrFingerprintBankNotFound
		}
	}
	if err := DB.WithContext(ctx).Session(&gorm.Session{Logger: logger.Discard}).Transaction(func(tx *gorm.DB) error {
		option := Option{Key: FingerprintBankActiveOptionKey, Value: value}
		if err := tx.Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "key"}},
			DoUpdates: clause.AssignmentColumns([]string{"value"}),
		}).Create(&option).Error; err != nil {
			return err
		}
		if err := bumpSyncTopic(tx, SyncTopicOptions); err != nil {
			return err
		}
		return bumpSyncTopic(tx, SyncTopicFingerprintBank)
	}); err != nil {
		return err
	}
	// Publish the committed selection, so this instance reads the same value the
	// database now holds instead of waiting for its next full option reload.
	common.OptionMapRWMutex.Lock()
	if common.OptionMap == nil {
		common.OptionMap = map[string]string{}
	}
	common.OptionMap[FingerprintBankActiveOptionKey] = value
	common.OptionMapRWMutex.Unlock()
	return nil
}

func fingerprintDigest(content []byte) string {
	sum := sha256.Sum256(content)
	return hex.EncodeToString(sum[:])
}
