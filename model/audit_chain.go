package model

import (
	"bytes"
	"context"
	"crypto/hmac"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	// AuditChainCheckpointEventId identifies the single internal chain checkpoint
	// row stored inside audit_logs. Consumers must exclude this constant instead of
	// matching an action or category alone, so no business row can ever collide.
	AuditChainCheckpointEventId = "audit.chain.checkpoint"
	// AuditChainCheckpointCategory marks the checkpoint row as internal.
	AuditChainCheckpointCategory = "internal"
)

// AuditChainStatus values reported by verification. A caller must never infer
// "verified" from row counts.
const (
	AuditChainStatusVerified        = "verified"
	AuditChainStatusUnavailable     = "unavailable"
	AuditChainStatusUnstableSecret  = "unstable_secret"
	AuditChainStatusSecretChanged   = "secret_changed"
	AuditChainStatusBroken          = "broken"
	AuditChainStatusPartial         = "partial"
	AuditChainStatusLegacy          = "legacy"
	AuditChainStatusPendingDelivery = "pending_delivery"
	// AuditChainStatusMissingAnchor reports signed rows whose checkpoint row is
	// gone. The anchor is the only evidence for what the server signed, so the
	// chain is unusable instead of silently re-bootstrapped.
	AuditChainStatusMissingAnchor = "missing_anchor"
	// AuditChainStatusAnchorBehind reports a checkpoint whose head is older than
	// rows that still exist, which means the anchor itself was rewritten.
	AuditChainStatusAnchorBehind = "anchor_behind"
	// AuditChainStatusCheckpointInvalid reports a self-inconsistent checkpoint
	// (bad generation, sequence/hash mismatch, missing sealed evidence).
	AuditChainStatusCheckpointInvalid = "checkpoint_invalid"
)

// AuditChainHead is the mutable head of the chain: the most recent sequence and
// hash the server itself signed, plus the evidence of the last sealed generation.
type AuditChainHead struct {
	Generation        int64
	Seq               int64
	Hash              string
	SecretFingerprint string
	SealedHash        string
	SealedSeq         int64
	SealedAt          int64
	SealReason        string
	CheckpointId      int
	CheckpointMAC     string
	MetadataValid     bool
	MACFingerprint    string
	KeyChanged        bool
	// OutboxFenceSeq excludes outbox entries at or below a completed clear.
	// It is monotonic across chain generations and authenticated by the MAC.
	OutboxFenceSeq   int64
	PreviousSegments []AuditSealedSegment
}

// AuditSealedSegment records the retained extent at recovery. Its checkpoint
// signature attests to the boundary, never to the contents of the old rows.
type AuditSealedSegment struct {
	Generation int64  `json:"generation"`
	Rows       int64  `json:"rows"`
	Seq        int64  `json:"seq"`
	Hash       string `json:"hash"`
}

// AuditChainVerification is the honest result of one verification pass. Every
// field is derived from stored data; nothing is inferred from counts alone.
type AuditChainVerification struct {
	Supported  bool
	Verifiable bool
	// Partial reports that the scan stopped before the end of the retained
	// range. RetainedFromSeq/RetainedToSeq still describe the real range, and a
	// partial result is never presented as a verified end-to-end chain.
	Partial     bool
	Reason      string
	Generation  int64
	AnchorSeq   int64
	AnchorHash  string
	SecretMatch bool

	RetainedFromSeq int64
	RetainedToSeq   int64
	VerifiedRows    int64
	TotalRows       int64
	LegacyRows      int64
	PreviousKeyRows int64

	FirstBrokenSeq int64
	FirstBrokenId  string
	MissingFromSeq int64
	MissingToSeq   int64
}

// AuditChainMetadata is stored in the checkpoint row's Other.Chain.
type AuditChainMetadata struct {
	Generation       int64                `json:"generation"`
	Seq              int64                `json:"seq"`
	Hash             string               `json:"hash"`
	Fingerprint      string               `json:"fingerprint,omitempty"`
	PriorHash        string               `json:"prior_hash,omitempty"`
	PriorSeq         int64                `json:"prior_seq,omitempty"`
	SealedAt         int64                `json:"sealed_at,omitempty"`
	Reason           string               `json:"reason,omitempty"`
	MAC              string               `json:"mac,omitempty"`
	MACFingerprint   string               `json:"mac_fingerprint,omitempty"`
	KeyChanged       bool                 `json:"key_changed,omitempty"`
	OutboxFenceSeq   int64                `json:"outbox_fence_seq,omitempty"`
	PreviousSegments []AuditSealedSegment `json:"previous_segments,omitempty"`
}

// AuditChainStatusSnapshot is the compact result overview readers consume. It is
// registered as a provider so no reader can infer chain health from counts.
type AuditChainStatusSnapshot struct {
	Verifiable        bool
	Status            string
	VerifiedRows      int64
	TotalRows         int64
	BrokenAtEventId   string
	CoverageStartedAt int64
}

// AuditChainStatusProvider returns the current verification state.
var AuditChainStatusProvider func(ctx context.Context) AuditChainStatusSnapshot

// RegisterAuditChainStatusProvider installs the provider used by readers.
func RegisterAuditChainStatusProvider(fn func(context.Context) AuditChainStatusSnapshot) {
	AuditChainStatusProvider = fn
}

// AuditChainSecretFingerprint identifies the signing key without revealing it, so
// a rotated key is reported as a key change rather than as forged rows.
func AuditChainSecretFingerprint() string {
	digest := common.GenerateHMACWithKey([]byte("audit.chain.fingerprint"), common.CryptoSecret)
	return digest[:32]
}

func auditChainSigningKey() []byte {
	return []byte("audit.chain.v1:" + common.CryptoSecret)
}

// auditChainEntryHash signs one row. Fields are length-prefixed so boundaries are
// unambiguous, and metadata is recursively normalized first so a MySQL JSON
// re-encode cannot change the digest.
func auditChainEntryHash(entry *AuditLog) string {
	var builder strings.Builder
	builder.WriteString("audit.chain.v1\n")
	for _, field := range []string{
		fmt.Sprintf("%d", entry.ChainGeneration),
		fmt.Sprintf("%d", entry.ChainSeq),
		entry.ChainPrev,
		entry.EventId,
		fmt.Sprintf("%d", entry.UserId),
		entry.Username,
		fmt.Sprintf("%d", entry.ActorRole),
		entry.ActorEmail,
		fmt.Sprintf("%d", entry.CreatedAt),
		entry.Category,
		entry.Action,
		entry.TokenRef,
		entry.AuthMethod,
		entry.CredentialMasked,
		fmt.Sprintf("%d", entry.LatencyMs),
		entry.Ip,
		entry.UserAgent,
		entry.Method,
		entry.Route,
		fmt.Sprintf("%d", entry.Status),
		fmt.Sprintf("%t", entry.Success),
		entry.RequestId,
		entry.Content,
		normalizeAuditChainJSON(encodeAuditOtherForHash(entry.Other)),
	} {
		builder.WriteString(fmt.Sprintf("%d:", len(field)))
		builder.WriteString(field)
		builder.WriteString("\n")
	}
	return common.GenerateHMACWithKey(auditChainSigningKey(), builder.String())
}

func encodeAuditOtherForHash(other AuditOther) string {
	encoded, err := common.Marshal(other)
	if err != nil {
		return ""
	}
	return string(encoded)
}

// normalizeAuditChainJSON re-encodes JSON with sorted keys and no insignificant
// whitespace, so the same logical metadata yields the same text on every
// supported database. Numbers keep their original textual precision (a uint64
// above 2^53 must not round-trip through float64), and a value that cannot be
// decoded is returned unchanged, so signing still covers it verbatim.
func normalizeAuditChainJSON(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	var builder strings.Builder
	if err := writeCanonicalAuditChainJSON(&builder, common.RawMessage(trimmed)); err != nil {
		return raw
	}
	return builder.String()
}

// writeCanonicalAuditChainJSON writes one JSON value with object keys sorted and
// insignificant whitespace removed, decoding every node through the common
// wrappers. Numbers are re-rendered in canonical numeric form (see
// writeCanonicalAuditChainNumber), so an engine that stores 5.0 as 5 produces the
// same digest while a value above 2^53 keeps its exact integer precision.
func writeCanonicalAuditChainJSON(builder *strings.Builder, raw common.RawMessage) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return fmt.Errorf("empty JSON value")
	}
	switch trimmed[0] {
	case '{':
		var members map[string]common.RawMessage
		if err := common.Unmarshal(trimmed, &members); err != nil {
			return err
		}
		keys := make([]string, 0, len(members))
		for key := range members {
			keys = append(keys, key)
		}
		slices.Sort(keys)
		builder.WriteByte('{')
		for index, key := range keys {
			if index > 0 {
				builder.WriteByte(',')
			}
			encodedKey, err := common.Marshal(key)
			if err != nil {
				return err
			}
			builder.Write(encodedKey)
			builder.WriteByte(':')
			if err := writeCanonicalAuditChainJSON(builder, members[key]); err != nil {
				return err
			}
		}
		builder.WriteByte('}')
		return nil
	case '[':
		var items []common.RawMessage
		if err := common.Unmarshal(trimmed, &items); err != nil {
			return err
		}
		builder.WriteByte('[')
		for index, item := range items {
			if index > 0 {
				builder.WriteByte(',')
			}
			if err := writeCanonicalAuditChainJSON(builder, item); err != nil {
				return err
			}
		}
		builder.WriteByte(']')
		return nil
	case '"':
		var text string
		if err := common.Unmarshal(trimmed, &text); err != nil {
			return err
		}
		encoded, err := common.Marshal(text)
		if err != nil {
			return err
		}
		builder.Write(encoded)
		return nil
	case 't', 'f':
		var flag bool
		if err := common.Unmarshal(trimmed, &flag); err != nil {
			return err
		}
		if flag {
			builder.WriteString("true")
		} else {
			builder.WriteString("false")
		}
		return nil
	case 'n':
		builder.WriteString("null")
		return nil
	default:
		return writeCanonicalAuditChainNumber(builder, trimmed)
	}
}

// writeCanonicalAuditChainNumber renders a JSON number independently of how a
// storage engine printed it. MySQL 5.7 JSON stores 5.0 as 5, so signing the raw
// token would make an untouched row fail verification. Integral values are
// written from exact decimal digits, including integral decimal/exponent forms.
// No floating-point conversion can round an audit parameter before signing.
func writeCanonicalAuditChainNumber(builder *strings.Builder, raw common.RawMessage) error {
	var number json.Number
	if err := common.Unmarshal(raw, &number); err != nil {
		return err
	}
	text := number.String()
	negative := strings.HasPrefix(text, "-")
	text = strings.TrimPrefix(text, "-")
	exponent := 0
	if index := strings.IndexAny(text, "eE"); index >= 0 {
		var err error
		exponent, err = strconv.Atoi(text[index+1:])
		if err != nil || exponent < -100000 || exponent > 100000 {
			return fmt.Errorf("audit number exponent is out of range")
		}
		text = text[:index]
	}
	if integer, fraction, found := strings.Cut(text, "."); found {
		exponent -= len(fraction)
		text = integer + fraction
	}
	text = strings.TrimLeft(text, "0")
	if text == "" {
		builder.WriteString("0")
		return nil
	}
	trimmed := strings.TrimRight(text, "0")
	exponent += len(text) - len(trimmed)
	text = trimmed
	if negative {
		builder.WriteByte('-')
	}
	point := len(text) + exponent
	switch {
	case point > 21 || point <= -6:
		builder.WriteByte(text[0])
		if len(text) > 1 {
			builder.WriteByte('.')
			builder.WriteString(text[1:])
		}
		builder.WriteByte('e')
		builder.WriteString(strconv.Itoa(point - 1))
	case point <= 0:
		builder.WriteString("0.")
		builder.WriteString(strings.Repeat("0", -point))
		builder.WriteString(text)
	case point >= len(text):
		builder.WriteString(text)
		builder.WriteString(strings.Repeat("0", point-len(text)))
	default:
		builder.WriteString(text[:point])
		builder.WriteByte('.')
		builder.WriteString(text[point:])
	}
	return nil
}

func auditChainCheckpointMAC(metadata AuditChainMetadata) string {
	metadata.MAC = ""
	payload, err := common.Marshal(metadata)
	if err != nil {
		return ""
	}
	return common.GenerateHMACWithKey(auditChainSigningKey(), "audit.checkpoint.v1\x00"+string(payload))
}

func loadAuditChainHead(tx *gorm.DB, lock bool) (*AuditChainHead, error) {
	query := tx.Model(&AuditLog{}).Where("event_id = ?", AuditChainCheckpointEventId)
	if lock {
		query = lockForUpdateLogDB(query)
	}
	var checkpoint AuditLog
	if err := query.Limit(1).Find(&checkpoint).Error; err != nil {
		return nil, err
	}
	if checkpoint.Id == 0 {
		return nil, nil
	}
	head := &AuditChainHead{
		Generation:   checkpoint.ChainGeneration,
		Seq:          checkpoint.ChainSeq,
		Hash:         checkpoint.ChainHash,
		CheckpointId: checkpoint.Id,
	}
	if checkpoint.Other.Chain != nil {
		metadata := *checkpoint.Other.Chain
		head.MetadataValid = metadata.Generation == head.Generation && metadata.Seq == head.Seq && metadata.Hash == head.Hash
		head.CheckpointMAC = metadata.MAC
		head.MACFingerprint = metadata.MACFingerprint
		head.KeyChanged = metadata.KeyChanged
		head.OutboxFenceSeq = metadata.OutboxFenceSeq
		head.PreviousSegments = metadata.PreviousSegments
		head.SecretFingerprint = checkpoint.Other.Chain.Fingerprint
		head.SealedHash = checkpoint.Other.Chain.PriorHash
		head.SealedSeq = checkpoint.Other.Chain.PriorSeq
		head.SealedAt = checkpoint.Other.Chain.SealedAt
		head.SealReason = checkpoint.Other.Chain.Reason
	}
	return head, nil
}

// ErrAuditChainAnchorMissing blocks a chained append when signed rows still
// exist but the checkpoint row is gone. Bootstrapping a fresh generation-1
// checkpoint would reuse sequence 1 over rows that were already signed, so the
// write fails loudly and the operator restores the checkpoint instead.
var ErrAuditChainAnchorMissing = errors.New("audit chain checkpoint is missing while signed rows exist")

// LockAuditChain locks and returns the checkpoint row inside tx, bootstrapping it
// on first use. A conflict-safe insert is the serialization point when no row
// exists yet: locking an empty range first can deadlock concurrent InnoDB
// transactions, while a duplicate statement aborts PostgreSQL transactions.
func LockAuditChain(tx *gorm.DB) (*AuditChainHead, error) {
	checkpoint := AuditLog{
		EventId:         AuditChainCheckpointEventId,
		Category:        AuditChainCheckpointCategory,
		CreatedAt:       common.GetTimestamp(),
		ChainGeneration: 1,
		Other:           AuditOther{Chain: &AuditChainMetadata{Generation: 1, Fingerprint: AuditChainSecretFingerprint(), MACFingerprint: AuditChainSecretFingerprint()}},
	}
	checkpoint.Other.Chain.MAC = auditChainCheckpointMAC(*checkpoint.Other.Chain)
	if err := tx.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "event_id"}},
		DoNothing: true,
	}).Create(&checkpoint).Error; err != nil {
		return nil, err
	}
	head, err := loadAuditChainHead(tx, true)
	if err != nil {
		return nil, err
	}
	if head == nil {
		return nil, ErrAuditChainAnchorMissing
	}
	if reason := auditChainCheckpointFault(head); reason != "" {
		return nil, fmt.Errorf("audit chain checkpoint is invalid: %s", reason)
	}
	// A missing checkpoint with signed rows is a lost trust anchor. The
	// provisional genesis insert is in the caller's transaction and rolls back
	// with this error. Use a current locking read, not an earlier MySQL snapshot.
	if head.Generation == 1 && head.Seq == 0 && head.SealedSeq == 0 {
		var signed AuditLog
		if err := lockForUpdateLogDB(tx.Model(&AuditLog{})).Select("id").
			Where("chain_seq > 0 AND event_id <> ?", AuditChainCheckpointEventId).
			Limit(1).Find(&signed).Error; err != nil {
			return nil, err
		}
		if signed.Id != 0 {
			return nil, ErrAuditChainAnchorMissing
		}
	}
	return head, nil
}

// RaiseAuditChainOutboxFence raises the authenticated delivery boundary in the
// caller's transaction. head must be the checkpoint returned by LockAuditChain
// in that transaction. Reuse this same head for a following seal or advance.
// Older/equal boundaries are no-ops; a negative sequence is invalid. A head from
// a rolled-back transaction must be discarded and loaded again.
func RaiseAuditChainOutboxFence(tx *gorm.DB, head *AuditChainHead, seq int64) error {
	if head == nil || head.CheckpointId == 0 {
		return fmt.Errorf("audit chain checkpoint is missing")
	}
	if seq < 0 {
		return fmt.Errorf("audit chain outbox fence is negative")
	}
	if seq <= head.OutboxFenceSeq {
		return nil
	}
	updated := *head
	updated.OutboxFenceSeq = seq
	if err := AdvanceAuditChainHead(tx, &updated, updated.Seq, updated.Hash); err != nil {
		return err
	}
	*head = updated
	return nil
}

// AdvanceAuditChainHead moves the head to seq/hash on the caller's transaction.
func AdvanceAuditChainHead(tx *gorm.DB, head *AuditChainHead, seq int64, hash string) error {
	metadata := AuditChainMetadata{
		Generation:       head.Generation,
		Seq:              seq,
		Hash:             hash,
		Fingerprint:      head.SecretFingerprint,
		PriorHash:        head.SealedHash,
		PriorSeq:         head.SealedSeq,
		SealedAt:         head.SealedAt,
		Reason:           head.SealReason,
		MACFingerprint:   AuditChainSecretFingerprint(),
		KeyChanged:       head.KeyChanged || head.SecretFingerprint != AuditChainSecretFingerprint() || head.MACFingerprint != AuditChainSecretFingerprint(),
		OutboxFenceSeq:   head.OutboxFenceSeq,
		PreviousSegments: head.PreviousSegments,
	}
	metadata.MAC = auditChainCheckpointMAC(metadata)
	if err := tx.Model(&AuditLog{}).Where("id = ?", head.CheckpointId).Updates(map[string]any{
		"chain_generation": head.Generation,
		"chain_seq":        seq,
		"chain_prev":       "",
		"chain_hash":       hash,
		"other":            AuditOther{Chain: &metadata},
	}).Error; err != nil {
		return err
	}
	head.Seq = seq
	head.Hash = hash
	head.CheckpointMAC = metadata.MAC
	head.MetadataValid = true
	head.MACFingerprint = metadata.MACFingerprint
	head.KeyChanged = metadata.KeyChanged
	return nil
}

// SealAuditChainGeneration closes the current generation. The new generation
// starts at sequence 0 with an empty hash, and the sealed head stays on the
// checkpoint row as evidence that the previous range existed.
func SealAuditChainGeneration(tx *gorm.DB, head *AuditChainHead, reason string) error {
	sealedAt := common.GetTimestamp()
	metadata := AuditChainMetadata{
		Generation:     head.Generation + 1,
		Fingerprint:    AuditChainSecretFingerprint(),
		PriorHash:      head.Hash,
		PriorSeq:       head.Seq,
		SealedAt:       sealedAt,
		Reason:         reason,
		MACFingerprint: AuditChainSecretFingerprint(),
		OutboxFenceSeq: head.OutboxFenceSeq,
	}
	if reason == SecurityAuditActionStartSegment {
		metadata.PreviousSegments = head.PreviousSegments
	}
	metadata.MAC = auditChainCheckpointMAC(metadata)
	if err := tx.Model(&AuditLog{}).Where("id = ?", head.CheckpointId).Updates(map[string]any{
		"chain_generation": head.Generation + 1,
		"chain_seq":        int64(0),
		"chain_prev":       head.Hash,
		"chain_hash":       "",
		"other":            AuditOther{Chain: &metadata},
	}).Error; err != nil {
		return err
	}
	head.Generation++
	head.Seq = 0
	head.Hash = ""
	head.SealedHash = metadata.PriorHash
	head.SealedSeq = metadata.PriorSeq
	head.SealedAt = sealedAt
	head.SealReason = reason
	head.PreviousSegments = metadata.PreviousSegments
	head.SecretFingerprint = metadata.Fingerprint
	head.CheckpointMAC = metadata.MAC
	head.MetadataValid = true
	head.MACFingerprint = metadata.MACFingerprint
	head.KeyChanged = false
	return nil
}

// AppendAuditChainEntry redacts the entry, takes the checkpoint row lock on tx
// and inserts the row as the next chain position. It reports whether the row was
// inserted: a redelivered event_id returns false without moving the head. The
// checkpoint row is the single serialization point, so two masters cannot take
// the same sequence. It is the public append for callers that need to write a
// chained row inside their own transaction (for example the clear tombstone).
func AppendAuditChainEntry(tx *gorm.DB, entry *AuditLog) (bool, error) {
	if entry == nil {
		return false, fmt.Errorf("audit chain entry is nil")
	}
	if entry.EventId == "" {
		return false, fmt.Errorf("audit chain entry has no event id")
	}
	// The public append is a storage boundary: a caller that passes a credential
	// must not persist it, so redaction happens here as well as on the request
	// path. Redaction is idempotent.
	RedactAuditSecrets(entry)
	// Persist the canonical numeric representation that is signed, so integral
	// decimal/exponent inputs reach MySQL as exact integers rather than DOUBLE.
	encodedOther, err := common.Marshal(entry.Other)
	if err != nil {
		return false, err
	}
	if err := common.UnmarshalJsonStr(normalizeAuditChainJSON(string(encodedOther)), &entry.Other); err != nil {
		return false, err
	}
	head, err := LockAuditChain(tx)
	if err != nil {
		return false, err
	}
	// Lock first, then probe for the event inside the same transaction, so a
	// redelivered event is a no-op that does not advance the head.
	var existing int64
	if err := tx.Model(&AuditLog{}).Where("event_id = ?", entry.EventId).Count(&existing).Error; err != nil {
		return false, err
	}
	if existing > 0 {
		return false, nil
	}
	entry.ChainGeneration = head.Generation
	entry.ChainSeq = head.Seq + 1
	entry.ChainPrev = head.Hash
	entry.ChainHash = ""
	entry.ChainHash = auditChainEntryHash(entry)
	if err := tx.Create(entry).Error; err != nil {
		return false, err
	}
	// Native JSON engines normalize fractional numbers on storage. Sign the
	// exact persisted projection while this insert is still uncommitted, so a
	// legitimate database normalization cannot look like later tampering.
	var persisted AuditLog
	if err := tx.Where("event_id = ?", entry.EventId).Take(&persisted).Error; err != nil {
		return false, err
	}
	persistedHash := auditChainEntryHash(&persisted)
	if persistedHash != entry.ChainHash {
		if err := tx.Model(&AuditLog{}).Where("id = ?", persisted.Id).Update("chain_hash", persistedHash).Error; err != nil {
			return false, err
		}
		entry.ChainHash = persistedHash
	}
	if err := AdvanceAuditChainHead(tx, head, entry.ChainSeq, entry.ChainHash); err != nil {
		return false, err
	}
	return true, nil
}

// auditChainVerifyMaxRows bounds one verification pass so a very large history
// cannot exhaust memory. RetainedFromSeq/RetainedToSeq still come from the table,
// and exceeding this cap marks the result Partial instead of claiming a full
// verification. It is a var so a regression test can exercise the partial branch
// without inserting twenty thousand chained rows.
var auditChainVerifyMaxRows int64 = 20000

// VerifyAuditChain walks the retained chain in append order and never mixes two
// points in time. The head, the retained range and the rows are read inside one
// transaction that first takes the checkpoint row lock, so an append that commits
// during verification cannot make a newer tail look like a removed one. The lock
// is released at the end of the read-only transaction.
func VerifyAuditChain(ctx context.Context) (AuditChainVerification, error) {
	result := AuditChainVerification{Reason: AuditChainStatusUnavailable}
	if LOG_DB == nil || common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
		// ClickHouse stores audit rows but has no verified chain in this slice.
		return result, nil
	}
	if !LOG_DB.Migrator().HasColumn(&AuditLog{}, "chain_hash") {
		return result, nil
	}
	result.Supported = true

	// The checkpoint is the anchor: its stored generation/sequence/hash must be
	// internally consistent, otherwise the head cannot justify anything and a
	// rewritten checkpoint could hide a broken chain.
	var options []*sql.TxOptions
	if !common.UsingLogDatabase(common.DatabaseTypeSQLite) {
		// A missing checkpoint has no row to lock. Repeatable-read also freezes
		// this empty-anchor case while another instance performs its first append.
		options = append(options, &sql.TxOptions{Isolation: sql.LevelRepeatableRead})
	}
	verifyErr := LOG_DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var err error
		result, err = verifyAuditChainSnapshot(ctx, tx, result)
		return err
	}, options...)
	if verifyErr != nil {
		return result, verifyErr
	}
	return result, nil
}

func verifyAuditChainSnapshot(ctx context.Context, tx *gorm.DB, result AuditChainVerification) (AuditChainVerification, error) {
	tx = tx.WithContext(ctx)
	head, err := loadAuditChainHead(tx, true)
	if err != nil {
		return result, err
	}
	// Counted inside the same snapshot, so a signed row cannot disappear between
	// the checkpoint read and this count.
	var signedRows int64
	if err := tx.Model(&AuditLog{}).
		Where("chain_seq > 0 AND event_id <> ?", AuditChainCheckpointEventId).
		Count(&signedRows).Error; err != nil {
		return result, err
	}
	if err := tx.Model(&AuditLog{}).Where("event_id <> ?", AuditChainCheckpointEventId).Count(&result.TotalRows).Error; err != nil {
		return result, err
	}
	if err := tx.Model(&AuditLog{}).
		Where("chain_generation = 0 AND chain_seq = 0 AND event_id <> ?", AuditChainCheckpointEventId).
		Count(&result.LegacyRows).Error; err != nil {
		return result, err
	}
	if head == nil {
		// Signed rows without a checkpoint cannot be verified: the anchor that
		// proves what the server signed is gone. Report it as a broken chain, never
		// as an empty verified one.
		if signedRows > 0 {
			result.Verifiable = false
			result.Reason = AuditChainStatusMissingAnchor
			return result, nil
		}
		// An empty chain has nothing to break, but it is still not verifiable when
		// the signing key is process-local: nothing signed by it can be checked
		// after a restart, so reporting verified would be false assurance.
		if !common.CryptoSecretStable {
			result.Reason = AuditChainStatusUnstableSecret
			return result, nil
		}
		if result.LegacyRows > 0 {
			result.Reason = AuditChainStatusLegacy
			return result, nil
		}
		result.Verifiable = true
		result.Reason = "ok"
		return result, nil
	}

	result.Generation = head.Generation
	result.AnchorSeq = head.Seq
	result.AnchorHash = head.Hash
	result.SecretMatch = !head.KeyChanged && head.SecretFingerprint == AuditChainSecretFingerprint() && head.MACFingerprint == AuditChainSecretFingerprint()
	if reason := auditChainCheckpointFault(head); reason != "" {
		result.Verifiable = false
		result.Reason = reason
		return result, nil
	}
	// Only the active generation and explicitly sealed ranges are admissible.
	if reason, err := auditChainForeignGeneration(tx, head); err != nil {
		return result, err
	} else if reason != "" {
		result.Verifiable = false
		result.Reason = reason
		result.FirstBrokenSeq = 1
		return result, nil
	}

	for _, segment := range head.PreviousSegments {
		result.PreviousKeyRows += segment.Rows
	}
	var retained struct {
		FromSeq  int64
		ToSeq    int64
		RowCount int64
	}
	if err := tx.Model(&AuditLog{}).
		Select("COALESCE(MIN(chain_seq), 0) AS from_seq, COALESCE(MAX(chain_seq), 0) AS to_seq, COUNT(*) AS row_count").
		Where("chain_generation = ? AND chain_seq > 0 AND event_id <> ?", head.Generation, AuditChainCheckpointEventId).
		Scan(&retained).Error; err != nil {
		return result, err
	}
	result.RetainedFromSeq = retained.FromSeq
	result.RetainedToSeq = retained.ToSeq
	if retained.ToSeq > head.Seq {
		// Rows exist beyond the head the checkpoint claims, so the checkpoint was
		// moved backwards to hide them.
		result.Verifiable = false
		result.Reason = AuditChainStatusAnchorBehind
		result.FirstBrokenSeq = head.Seq + 1
		return result, nil
	}

	if !common.CryptoSecretStable {
		result.Reason = AuditChainStatusUnstableSecret
		return result, nil
	}
	if !result.SecretMatch {
		result.Reason = AuditChainStatusSecretChanged
		return result, nil
	}

	// The buffer is sized by the scan cap, never by the full retained row count:
	// allocating the table size would defeat the bound this limit exists for.
	capacity := retained.RowCount
	if capacity > auditChainVerifyMaxRows {
		capacity = auditChainVerifyMaxRows
	}
	rows := make([]AuditLog, 0, capacity)
	if err := tx.Model(&AuditLog{}).
		Where("chain_generation = ? AND chain_seq > 0 AND event_id <> ?", head.Generation, AuditChainCheckpointEventId).
		Order("chain_seq ASC").Limit(int(auditChainVerifyMaxRows)).Find(&rows).Error; err != nil {
		return result, err
	}
	result.Partial = retained.RowCount > int64(len(rows))
	result.Verifiable = true
	previousHash := ""
	expectedSeq := int64(1)
	if len(rows) > 0 {
		// A retention prefix delete leaves a suffix. That is a retention fact, so
		// the walk starts at the first retained row using its stored previous hash.
		expectedSeq = rows[0].ChainSeq
		if expectedSeq > 1 {
			previousHash = rows[0].ChainPrev
		}
	}
	for _, row := range rows {
		if row.ChainSeq != expectedSeq {
			return auditChainBroken(result, "sequence_gap", expectedSeq, ""), nil
		}
		if row.ChainPrev != previousHash {
			return auditChainBroken(result, "link_mismatch", row.ChainSeq, row.EventId), nil
		}
		recomputed := row
		recomputed.ChainHash = ""
		if auditChainEntryHash(&recomputed) != row.ChainHash {
			return auditChainBroken(result, "hash_mismatch", row.ChainSeq, row.EventId), nil
		}
		previousHash = row.ChainHash
		expectedSeq = row.ChainSeq + 1
		result.VerifiedRows++
	}
	if result.Partial {
		// The tail was not read, so neither completeness nor a missing tail can be
		// asserted. A partial pass is never reported as verified.
		result.Verifiable = false
		result.Reason = AuditChainStatusPartial
		return result, nil
	}
	if head.Seq > 0 && previousHash != head.Hash {
		// The anchor is the head the server signed. A retained tail that does not
		// reach it means rows were removed, not rewritten.
		result.Verifiable = false
		result.Reason = "missing_tail"
		result.MissingFromSeq = retained.ToSeq + 1
		result.MissingToSeq = head.Seq
		result.FirstBrokenSeq = head.Seq
		return result, nil
	}
	result.Reason = "ok"
	return result, nil
}

// Old signing keys can be lost. Check the retained range and tail committed
// at each recovery without counting these rows as cryptographically verified.
func auditChainForeignGeneration(tx *gorm.DB, head *AuditChainHead) (string, error) {
	query := tx.Model(&AuditLog{}).
		Where("chain_seq > 0 AND chain_generation <> ? AND event_id <> ?", head.Generation, AuditChainCheckpointEventId)
	if len(head.PreviousSegments) > 0 {
		if head.SealReason != SecurityAuditActionStartSegment {
			return AuditChainStatusCheckpointInvalid, nil
		}
		var ranges []struct {
			Generation, RowsRetained, LastSeq int64
		}
		if err := query.Select("chain_generation AS generation, COUNT(*) AS rows_retained, MAX(chain_seq) AS last_seq").
			Group("chain_generation").Order("chain_generation").Scan(&ranges).Error; err != nil {
			return "", err
		}
		if len(ranges) != len(head.PreviousSegments) {
			return AuditChainStatusAnchorBehind, nil
		}
		for i, segment := range head.PreviousSegments {
			if segment.Generation != head.Generation-int64(len(ranges)-i) || segment.Generation <= 0 ||
				ranges[i].Generation != segment.Generation || ranges[i].RowsRetained != segment.Rows || ranges[i].LastSeq != segment.Seq {
				return AuditChainStatusAnchorBehind, nil
			}
			var tail AuditLog
			if err := tx.Select("chain_hash").Where("chain_generation = ? AND chain_seq = ? AND event_id <> ?", segment.Generation, segment.Seq, AuditChainCheckpointEventId).Limit(1).Find(&tail).Error; err != nil {
				return "", err
			}
			if tail.ChainHash != segment.Hash || segment.Hash == "" {
				return AuditChainStatusAnchorBehind, nil
			}
		}
		return "", nil
	}
	if head.Generation > 1 && head.SealReason != SecurityAuditActionStartSegment {
		// A sealed generation is expected to still hold the rows that were sealed,
		// so only that generation is exempt.
		query = query.Where("chain_generation <> ?", head.Generation-1)
	}
	var foreign int64
	if err := query.Count(&foreign).Error; err != nil {
		return "", err
	}
	if foreign > 0 {
		return AuditChainStatusAnchorBehind, nil
	}
	return "", nil
}

func auditChainBroken(result AuditChainVerification, reason string, seq int64, eventId string) AuditChainVerification {
	result.Verifiable = false
	result.Reason = reason
	result.FirstBrokenSeq = seq
	result.FirstBrokenId = eventId
	return result
}

// auditChainCheckpointFault reports a checkpoint row that cannot anchor a chain.
// The checkpoint lives in the same table it protects, so its own columns must be
// self-consistent: a rewritten generation/sequence/hash pair must not be accepted
// as an anchor that justifies skipping the rows it no longer matches.
func auditChainCheckpointFault(head *AuditChainHead) string {
	switch {
	case !head.MetadataValid || head.SecretFingerprint == "" || head.CheckpointMAC == "" || head.MACFingerprint == "":
		return AuditChainStatusCheckpointInvalid
	case head.Generation < 1:
		return AuditChainStatusCheckpointInvalid
	case head.Seq < 0 || head.OutboxFenceSeq < 0:
		return AuditChainStatusCheckpointInvalid
	case head.Seq == 0 && head.Hash != "":
		// A generation with no chained rows has no head hash.
		return AuditChainStatusCheckpointInvalid
	case head.Seq > 0 && head.Hash == "":
		// A head sequence always carries the hash that proves it.
		return AuditChainStatusCheckpointInvalid
	}
	if head.MACFingerprint == AuditChainSecretFingerprint() {
		metadata := AuditChainMetadata{Generation: head.Generation, Seq: head.Seq, Hash: head.Hash,
			Fingerprint: head.SecretFingerprint, PriorHash: head.SealedHash, PriorSeq: head.SealedSeq,
			SealedAt: head.SealedAt, Reason: head.SealReason, MACFingerprint: head.MACFingerprint, KeyChanged: head.KeyChanged, OutboxFenceSeq: head.OutboxFenceSeq,
			PreviousSegments: head.PreviousSegments}
		if !hmac.Equal([]byte(auditChainCheckpointMAC(metadata)), []byte(head.CheckpointMAC)) {
			return AuditChainStatusCheckpointInvalid
		}
	}
	return ""
}

func init() {
	RegisterAuditChainStatusProvider(func(ctx context.Context) AuditChainStatusSnapshot {
		verification, err := VerifyAuditChain(ctx)
		status := verification.Reason
		verifiable := verification.Verifiable
		if err != nil {
			verifiable = false
			status = AuditChainStatusUnavailable
		} else if verifiable {
			status = AuditChainStatusVerified
		}
		snapshot := AuditChainStatusSnapshot{
			Verifiable:      verifiable,
			Status:          status,
			VerifiedRows:    verification.VerifiedRows,
			TotalRows:       verification.TotalRows,
			BrokenAtEventId: verification.FirstBrokenId,
		}
		if snapshot.Status == "" {
			snapshot.Status = AuditChainStatusVerified
			snapshot.Verifiable = true
		}
		if snapshot.Status == AuditChainStatusLegacy {
			snapshot.Verifiable = false
		}
		if LOG_DB != nil && verification.Supported {
			var earliest int64
			if err := LOG_DB.WithContext(ctx).Model(&AuditLog{}).
				Where("chain_seq > 0 AND event_id <> ?", AuditChainCheckpointEventId).
				Select("COALESCE(MIN(created_at), 0)").Scan(&earliest).Error; err == nil {
				snapshot.CoverageStartedAt = earliest
			}
		}
		return snapshot
	})
}
