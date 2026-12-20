package model

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/klauspost/compress/zstd"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// The request-content store keeps one physical copy of every distinct byte
// string. A manifest splices literal bytes and chunk references back into the
// exact original body, so reconstruction never depends on a decode, a canonical
// form, key order, whitespace or escape spelling.
const (
	requestBlobCodecRaw    = "raw"
	requestBlobCodecZstd   = "zstd:v1"
	requestBlobZstdPrefix  = "newapi-request-blob:zstd:v1:"
	requestBlobCompressMin = 1024

	requestManifestLiteralsPrefix = "newapi-request-literals:v1:"
	requestManifestItemsPrefix    = "newapi-request-items:v1:"
	requestManifestLiteralChunk   = 64 << 10

	// requestManifestLiteralsMax bounds the interstitial bytes a manifest keeps
	// inline. Larger literals use bounded chunks while message chunks retain
	// their identities, so a manifest never holds a multi-megabyte literal copy.
	requestManifestLiteralsMax = 256 << 10

	// requestBlobOrphanGrace keeps ordinary orphan cleanup conservative. Capacity
	// pressure may collect recent orphans only while the shared gate excludes raw
	// writers; a surviving chunk reference always protects its payload.
	requestBlobOrphanGrace = 86400
	requestBlobSweepBatch  = 200
)

// LogRequestBlob is one physical chunk, keyed by the SHA-256 of its raw bytes.
// LastSeenAt is refreshed on a dedup hit; nothing locks a reference counter on
// the write path, so a shared chunk is never contended across requests.
//
// ClickHouse has no unique constraint, so a dedup hit does not insert a second
// physical row: the writer looks the hash up first and only inserts when it is
// absent (ReplacingMergeTree collapses the rare concurrent duplicate).
type LogRequestBlob struct {
	Hash        string `gorm:"type:varchar(64);primaryKey"`
	Codec       string `gorm:"type:varchar(16)"`
	RawBytes    int64
	StoredBytes int64
	CreatedAt   int64 `gorm:"index"`
	LastSeenAt  int64 `gorm:"index"`
	Payload     LogRequestPayload
}

// LogRequestManifest is the ordered byte-splice description of one request.
// LogRequestDetail keeps the ref/metadata/link contract; this row owns the bytes.
type LogRequestManifest struct {
	Ref         string `gorm:"type:varchar(64);primaryKey"`
	RequestID   string `gorm:"type:varchar(64);index"`
	UserID      int    `gorm:"index"`
	TokenID     int
	SessionID   string `gorm:"type:varchar(191);index"`
	Turn        int
	TurnSeq     int64  `gorm:"index"`
	BodySHA256  string `gorm:"type:varchar(64)"`
	TotalBytes  int64
	StoredBytes int64
	Status      string `gorm:"type:varchar(32)"`
	CreatedAt   int64  `gorm:"index"`
	// SegmentCount and PrefixDigest let a later request look up prefix
	// candidates without reading any body: PrefixDigest is the SHA-256 of the
	// concatenated raw segment hashes of this manifest.
	SegmentCount int
	PrefixDigest string `gorm:"type:varchar(64);index"`
	Literals     LogRequestPayload
	Items        LogRequestPayload
	Segments     LogRequestPayload
}

// LogRequestChunkRef links a manifest to a chunk. Append-only, deleted with its
// manifest; a chunk is collectable only when no row references it.
type LogRequestChunkRef struct {
	Ref  string `gorm:"type:varchar(64);primaryKey"`
	Hash string `gorm:"type:varchar(64);primaryKey"`
	Seq  int    `gorm:"primaryKey;autoIncrement:false"`
}

// LogRequestRawPending is the durable loss marker, written with the ordinary
// log link before enqueueing. A restart or full marker queue cannot erase it.
// It contains identities only, never raw bytes. A dropped raw capture may still
// have the previously recorded redacted legacy projection in its detail row.
type LogRequestRawPending struct {
	Ref                string `gorm:"type:varchar(64);primaryKey"`
	RequestID          string `gorm:"type:varchar(64)"`
	UserID, TokenID    int
	TotalBytes         int64
	BodySHA256         string `gorm:"type:varchar(64)"`
	ExplicitSessionKey string `gorm:"type:varchar(191)"`
	PreviousResponseID string `gorm:"type:varchar(191)"`
	CreatedAt          int64  `gorm:"index"`
	AvailableAt        int64  `gorm:"index"`
}

// The short primary-db gate coordinates writer registration with GC across
// nodes. Writers hold independent expiring rows, never a chunk refcount lock.
type LogRequestBlobMaintenance struct {
	ID         int    `gorm:"primaryKey;autoIncrement:false"`
	Token      string `gorm:"type:varchar(64)"`
	LeaseUntil int64
}

type LogRequestBlobWriter struct {
	Token      string `gorm:"type:varchar(64);primaryKey"`
	LeaseUntil int64  `gorm:"index"`
}

func acquireRequestBlobGate(ctx context.Context, collecting bool) (string, error) {
	if DB == nil {
		return "", errRequestContentNoStore
	}
	token := common.GetUUID()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		acquired := false
		err := DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			gate := LogRequestBlobMaintenance{ID: 1}
			if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&gate).Error; err != nil {
				return err
			}
			if common.UsingMainDatabase(common.DatabaseTypeSQLite) {
				if err := tx.Model(&gate).UpdateColumn("token", gorm.Expr("token")).Error; err != nil {
					return err
				}
			}
			if err := lockForUpdate(tx).Where("id = ?", 1).Take(&gate).Error; err != nil {
				return err
			}
			now, err := requestContentDBTimeTx(tx)
			if err != nil {
				return err
			}
			if gate.LeaseUntil > now {
				return nil
			}
			if collecting {
				var writers int64
				if err := tx.Model(&LogRequestBlobWriter{}).Where("lease_until > ?", now).Count(&writers).Error; err != nil {
					return err
				}
				if writers > 0 {
					return nil
				}
				if err := tx.Model(&gate).Updates(map[string]any{"token": token, "lease_until": now + 60}).Error; err != nil {
					return err
				}
			} else if err := tx.Create(&LogRequestBlobWriter{Token: token, LeaseUntil: now + 60}).Error; err != nil {
				return err
			}
			acquired = true
			return nil
		})
		if err != nil {
			return "", err
		}
		if acquired {
			return token, nil
		}
		if collecting {
			return "", nil
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-ticker.C:
		}
	}
}

func releaseRequestBlobGate(token string, collecting bool) {
	ctx, cancel := context.WithTimeout(context.Background(), requestContentWriteTimeout)
	defer cancel()
	if collecting {
		_ = DB.WithContext(ctx).Model(&LogRequestBlobMaintenance{}).Where("id = ? AND token = ?", 1, token).
			Updates(map[string]any{"token": "", "lease_until": 0}).Error
	} else {
		_ = DB.WithContext(ctx).Where("token = ?", token).Delete(&LogRequestBlobWriter{}).Error
	}
}

// ManifestItem is one slice of the body. Kind "l" reads Len bytes from the
// manifest's literal buffer at Off; kind "c" is the chunk Hash whose raw length
// must equal Len.
type ManifestItem struct {
	Kind string `json:"k"`
	Hash string `json:"h,omitempty"`
	Src  string `json:"s,omitempty"`
	Off  int64  `json:"o,omitempty"`
	Len  int    `json:"n"`
}

var (
	requestBlobEncoder = sync.OnceValue(func() *zstd.Encoder {
		encoder, _ := zstd.NewWriter(nil, zstd.WithEncoderLevel(zstd.SpeedFastest), zstd.WithEncoderConcurrency(1))
		return encoder
	})
	requestBlobDecoder = sync.OnceValue(func() *zstd.Decoder {
		decoder, _ := zstd.NewReader(nil, zstd.WithDecoderConcurrency(1), zstd.WithDecoderMaxMemory(uint64(common.RequestContentMaxMaxBytes)*4))
		return decoder
	})
)

func compressRequestContentBytes(data []byte) ([]byte, bool) {
	if len(data) < requestBlobCompressMin {
		return nil, false
	}
	packed := requestBlobEncoder().EncodeAll(data, nil)
	if len(packed) >= len(data)-len(data)/8 {
		return nil, false
	}
	return packed, true
}

func decompressRequestContentBytes(packed []byte, limit int64) ([]byte, error) {
	if limit <= 0 || limit > common.RequestContentMaxMaxBytes {
		return nil, errRequestContentStorage
	}
	decoded, err := requestBlobDecoder().DecodeAll(packed, make([]byte, 0, min(limit, 4<<10)))
	if err != nil || int64(len(decoded)) > limit {
		return nil, errRequestContentStorage
	}
	return decoded, nil
}

// encodeRequestBlobPayload returns the stored text and its physical byte count.
func encodeRequestBlobPayload(data []byte) (LogRequestPayload, string, int64) {
	if packed, ok := compressRequestContentBytes(data); ok {
		encoded := requestBlobZstdPrefix + base64.StdEncoding.EncodeToString(packed)
		return LogRequestPayload(encoded), requestBlobCodecZstd, int64(len(encoded))
	}
	return LogRequestPayload(base64.StdEncoding.EncodeToString(data)), requestBlobCodecRaw, int64(base64.StdEncoding.EncodedLen(len(data)))
}

func decodeRequestBlobPayload(blob *LogRequestBlob) ([]byte, error) {
	if blob.RawBytes <= 0 || blob.RawBytes > common.RequestContentMaxMaxBytes || blob.StoredBytes <= 0 {
		return nil, errRequestContentStorage
	}
	encoded, compressed := strings.CutPrefix(string(blob.Payload), requestBlobZstdPrefix)
	packed, err := base64.StdEncoding.Strict().DecodeString(encoded)
	if err != nil {
		return nil, errRequestContentStorage
	}
	if blob.Codec == requestBlobCodecZstd && compressed {
		decoded, err := decompressRequestContentBytes(packed, blob.RawBytes)
		if err != nil || int64(len(decoded)) != blob.RawBytes {
			return nil, errRequestContentStorage
		}
		return decoded, nil
	}
	if blob.Codec != requestBlobCodecRaw || compressed || int64(len(packed)) != blob.RawBytes {
		return nil, errRequestContentStorage
	}
	return packed, nil
}

// encodeRequestContentField stores a binary field in a TEXT column. It is always
// base64 so the column stays text on MySQL, PostgreSQL, SQLite and ClickHouse.
func encodeRequestContentField(prefix string, data []byte) (LogRequestPayload, int64) {
	if packed, ok := compressRequestContentBytes(data); ok && len(packed)+len(prefix) < base64.StdEncoding.EncodedLen(len(data)) {
		return LogRequestPayload(prefix + "z:" + base64.StdEncoding.EncodeToString(packed)), int64(len(prefix) + 2 + base64.StdEncoding.EncodedLen(len(packed)))
	}
	return LogRequestPayload(prefix + "r:" + base64.StdEncoding.EncodeToString(data)), int64(len(prefix) + 2 + base64.StdEncoding.EncodedLen(len(data)))
}

func decodeRequestContentField(prefix string, payload LogRequestPayload, limit int64) ([]byte, error) {
	if limit < 0 || limit > common.RequestContentMaxMaxBytes {
		return nil, errRequestContentStorage
	}
	rest, ok := strings.CutPrefix(string(payload), prefix)
	if !ok || len(rest) < 2 || rest[1] != ':' {
		return nil, errRequestContentStorage
	}
	packed, err := base64.StdEncoding.Strict().DecodeString(rest[2:])
	if err != nil {
		return nil, errRequestContentStorage
	}
	switch rest[0] {
	case 'r':
		if int64(len(packed)) > limit {
			return nil, errRequestContentStorage
		}
		return packed, nil
	case 'z':
		decoded, err := decompressRequestContentBytes(packed, limit)
		if err != nil {
			return nil, err
		}
		return decoded, nil
	default:
		return nil, errRequestContentStorage
	}
}

// requestManifestItems decodes and validates the ordered item list.
func requestManifestItems(manifest *LogRequestManifest) ([]ManifestItem, error) {
	raw, err := decodeRequestContentField(requestManifestItemsPrefix, manifest.Items, int64(common.RequestContentMaxMaxBytes))
	if err != nil {
		return nil, err
	}
	var items []ManifestItem
	if err := common.Unmarshal(raw, &items); err != nil || len(items) == 0 {
		return nil, errRequestContentStorage
	}
	return items, nil
}

func requestManifestLiterals(manifest *LogRequestManifest) ([]byte, error) {
	return decodeRequestContentField(requestManifestLiteralsPrefix, manifest.Literals, requestManifestLiteralsMax)
}

// buildRequestContentManifest reads the owned body once and produces the
// manifest, the distinct chunks it needs, ordered message hashes for session
// inference and ordered storage hashes for chunk refs. Bytes are hashed while
// they are read, so a body that no longer matches the capture-time digest fails
// instead of storing a wrong reconstruction.
//
// Capture budget: the shared extractor already enforces
// log_setting.request_content_max_bytes on the request body, so the manifest
// never stores more than the administrator's per-request cap. Because a
// manifest is byte-spliced from the captured body, that same cap bounds its
// logical body; it is not a per-store physical-byte budget.
// log_setting.request_content_capacity_bytes is the physical ceiling and counts
// each distinct chunk once plus each manifest's own literals/items, so history
// shared between turns is not charged again.
func buildRequestContentManifest(ctx context.Context, raw *common.RequestContentRaw, body io.Reader) (*LogRequestManifest, []*LogRequestBlob, []string, []string, error) {
	if raw == nil || raw.TotalBytes <= 0 || raw.TotalBytes > common.RequestContentMaxMaxBytes || body == nil {
		return nil, nil, nil, nil, errRequestContentStorage
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, nil, nil, err
	}
	var segmentBytes int64
	last := 0
	lengths := make(map[string]int64, len(raw.Segments))
	hashes := make([]string, 0, len(raw.Segments))
	prefixHasher := sha256.New()
	for _, segment := range raw.Segments {
		if segment.Start < last || segment.End <= segment.Start || int64(segment.End) > raw.TotalBytes || len(segment.RawSHA256) != sha256.Size*2 {
			return nil, nil, nil, nil, errRequestContentStorage
		}
		for _, char := range segment.RawSHA256 {
			if (char < '0' || char > '9') && (char < 'a' || char > 'f') {
				return nil, nil, nil, nil, errRequestContentStorage
			}
		}
		last = segment.End
		size := int64(segment.End - segment.Start)
		segmentBytes += size
		if previous, exists := lengths[segment.RawSHA256]; exists && previous != size {
			return nil, nil, nil, nil, errRequestContentStorage
		}
		lengths[segment.RawSHA256] = size
		hashes = append(hashes, segment.RawSHA256)
		prefixHasher.Write([]byte(segment.RawSHA256))
		prefixHasher.Write([]byte{0})
	}
	manifest := &LogRequestManifest{
		Ref: raw.Ref, RequestID: raw.RequestID, UserID: raw.UserID, TokenID: raw.TokenID,
		BodySHA256: raw.SHA256, TotalBytes: raw.TotalBytes, Status: common.RequestContentStatusRecorded,
		CreatedAt: raw.CreatedAt, SegmentCount: len(raw.Segments),
		PrefixDigest: hex.EncodeToString(prefixHasher.Sum(nil)),
	}
	literalBytes := raw.TotalBytes - segmentBytes
	// The caller holds the writer registration from this lookup through log
	// publication. GC therefore cannot remove a hit before its new refs commit.
	chunks, err := probeRequestContentBlobs(requestContentStore(LOG_DB, ctx), lengths)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	if literalBytes > requestManifestLiteralsMax {
		return buildChunkedLiteralManifest(ctx, manifest, raw, body, chunks, hashes)
	}

	// Hits and in-body repeats share one bounded read window. In particular a
	// disk lease must not perform a file read for every literal and message.
	var buffered *bufio.Reader
	if len(chunks) > 0 || len(lengths) < len(hashes) {
		buffered = bufio.NewReaderSize(body, int(min(raw.TotalBytes+1, 64<<10)))
		body = buffered
	}
	digest := sha256.New()
	literals := make([]byte, 0, literalBytes)
	items := make([]ManifestItem, 0, len(raw.Segments)*2+1)
	blobs := make([]*LogRequestBlob, 0, len(lengths))
	emitted := make(map[string]bool, len(lengths))
	storageHashes := make([]string, 0, len(hashes))
	position := int64(0)
	for _, segment := range raw.Segments {
		if err := ctx.Err(); err != nil {
			return nil, nil, nil, nil, err
		}
		if gap := int64(segment.Start) - position; gap > 0 {
			gapStart := len(literals)
			literals = append(literals, make([]byte, gap)...)
			if _, err := io.ReadFull(body, literals[gapStart:]); err != nil {
				return nil, nil, nil, nil, errRequestContentStorage
			}
			digest.Write(literals[gapStart:])
			items = append(items, ManifestItem{Kind: "l", Src: "literals", Off: int64(gapStart), Len: int(gap)})
			position += gap
		}
		size := int64(segment.End - segment.Start)
		hash := segment.RawSHA256
		blob := chunks[hash]
		if blob != nil {
			// Borrowed hit bytes are hashed before Discard/refill, never copied
			// into a chunk-sized buffer or retained past this source window.
			if err := verifyRequestContentSpan(ctx, buffered, size, hash, digest); err != nil {
				return nil, nil, nil, nil, err
			}
		} else {
			data := make([]byte, size)
			if _, err := io.ReadFull(body, data); err != nil {
				return nil, nil, nil, nil, errRequestContentStorage
			}
			digest.Write(data)
			sum := sha256.Sum256(data)
			if hex.EncodeToString(sum[:]) != hash {
				return nil, nil, nil, nil, errRequestContentStorage
			}
			payload, codec, stored := encodeRequestBlobPayload(data)
			blob = &LogRequestBlob{Hash: hash, Codec: codec, RawBytes: size, StoredBytes: stored, Payload: payload}
			chunks[hash] = blob
		}
		if !emitted[hash] {
			blobs = append(blobs, blob)
			emitted[hash] = true
		}
		items = append(items, ManifestItem{Kind: "c", Hash: hash, Len: int(size)})
		storageHashes = append(storageHashes, hash)
		position += size
	}
	if tail := raw.TotalBytes - position; tail > 0 {
		tailStart := len(literals)
		literals = append(literals, make([]byte, tail)...)
		if _, err := io.ReadFull(body, literals[tailStart:]); err != nil {
			return nil, nil, nil, nil, errRequestContentStorage
		}
		digest.Write(literals[tailStart:])
		items = append(items, ManifestItem{Kind: "l", Src: "literals", Off: int64(tailStart), Len: int(tail)})
	}
	var extra [1]byte
	if _, err := io.ReadFull(body, extra[:]); err != io.EOF || hex.EncodeToString(digest.Sum(nil)) != raw.SHA256 {
		return nil, nil, nil, nil, errRequestContentStorage
	}
	itemsPayload, itemsStored := encodeRequestContentField(requestManifestItemsPrefix, mustMarshalManifestItems(items))
	literalsPayload, literalsStored := encodeRequestContentField(requestManifestLiteralsPrefix, literals)
	manifest.Items, manifest.Literals = itemsPayload, literalsPayload
	segmentJSON, err := common.Marshal(raw.Segments)
	if err != nil {
		return nil, nil, nil, nil, errRequestContentStorage
	}
	manifest.Segments = LogRequestPayload(segmentJSON)
	manifest.StoredBytes = itemsStored + literalsStored + int64(len(segmentJSON))
	return manifest, blobs, hashes, storageHashes, nil
}

func buildChunkedLiteralManifest(ctx context.Context, manifest *LogRequestManifest, raw *common.RequestContentRaw, body io.Reader, chunks map[string]*LogRequestBlob, messageHashes []string) (*LogRequestManifest, []*LogRequestBlob, []string, []string, error) {
	buffered := bufio.NewReaderSize(body, 64<<10)
	digest := sha256.New()
	items := make([]ManifestItem, 0, len(raw.Segments)*2+int((raw.TotalBytes+requestManifestLiteralChunk-1)/requestManifestLiteralChunk))
	blobs := make([]*LogRequestBlob, 0, len(chunks))
	emitted := make(map[string]bool, len(chunks))
	storageHashes := make([]string, 0, len(raw.Segments)+int((raw.TotalBytes+requestManifestLiteralChunk-1)/requestManifestLiteralChunk))
	literalLengths := make(map[string]int64)
	position := int64(0)
	for index := 0; index <= len(raw.Segments); index++ {
		end := raw.TotalBytes
		if index < len(raw.Segments) {
			end = int64(raw.Segments[index].Start)
		}
		for gap := end - position; gap > 0; {
			if err := ctx.Err(); err != nil {
				return nil, nil, nil, nil, err
			}
			size := min(gap, int64(requestManifestLiteralChunk))
			data := make([]byte, int(size))
			if _, err := io.ReadFull(buffered, data); err != nil {
				return nil, nil, nil, nil, errRequestContentStorage
			}
			digest.Write(data)
			sum := sha256.Sum256(data)
			hash := hex.EncodeToString(sum[:])
			blob := chunks[hash]
			if blob == nil {
				payload, codec, stored := encodeRequestBlobPayload(data)
				blob = &LogRequestBlob{Hash: hash, Codec: codec, RawBytes: size, StoredBytes: stored, Payload: payload}
				chunks[hash] = blob
				literalLengths[hash] = size
			}
			if !emitted[hash] {
				blobs = append(blobs, blob)
				emitted[hash] = true
			}
			items = append(items, ManifestItem{Kind: "c", Hash: hash, Len: int(size)})
			storageHashes = append(storageHashes, hash)
			position += size
			gap -= size
		}
		if index < len(raw.Segments) {
			segment := raw.Segments[index]
			if err := ctx.Err(); err != nil {
				return nil, nil, nil, nil, err
			}
			size := int64(segment.End - segment.Start)
			hash := segment.RawSHA256
			blob := chunks[hash]
			if blob != nil {
				if err := verifyRequestContentSpan(ctx, buffered, size, hash, digest); err != nil {
					return nil, nil, nil, nil, err
				}
			} else {
				data := make([]byte, int(size))
				if _, err := io.ReadFull(buffered, data); err != nil {
					return nil, nil, nil, nil, errRequestContentStorage
				}
				digest.Write(data)
				sum := sha256.Sum256(data)
				if hex.EncodeToString(sum[:]) != hash {
					return nil, nil, nil, nil, errRequestContentStorage
				}
				payload, codec, stored := encodeRequestBlobPayload(data)
				blob = &LogRequestBlob{Hash: hash, Codec: codec, RawBytes: size, StoredBytes: stored, Payload: payload}
				chunks[hash] = blob
			}
			if !emitted[hash] {
				blobs = append(blobs, blob)
				emitted[hash] = true
			}
			items = append(items, ManifestItem{Kind: "c", Hash: hash, Len: int(size)})
			storageHashes = append(storageHashes, hash)
			position += size
		}
	}
	var extra [1]byte
	if _, err := io.ReadFull(buffered, extra[:]); err != io.EOF || hex.EncodeToString(digest.Sum(nil)) != raw.SHA256 {
		return nil, nil, nil, nil, errRequestContentStorage
	}
	if len(literalLengths) > 0 {
		found, err := probeRequestContentBlobs(requestContentStore(LOG_DB, ctx), literalLengths)
		if err != nil {
			return nil, nil, nil, nil, err
		}
		for hash, existing := range found {
			*chunks[hash] = *existing
		}
	}
	segmentJSON, err := common.Marshal(raw.Segments)
	if err != nil {
		return nil, nil, nil, nil, errRequestContentStorage
	}
	itemsPayload, itemsStored := encodeRequestContentField(requestManifestItemsPrefix, mustMarshalManifestItems(items))
	manifest.Items = itemsPayload
	manifest.Literals = ""
	manifest.Segments = LogRequestPayload(segmentJSON)
	manifest.StoredBytes = itemsStored + int64(len(segmentJSON))
	return manifest, blobs, messageHashes, storageHashes, nil
}

// probeRequestContentBlobs returns metadata only. Grouped min/max lengths reject
// inconsistent physical duplicates without materializing ClickHouse payloads.
func probeRequestContentBlobs(db *gorm.DB, lengths map[string]int64) (map[string]*LogRequestBlob, error) {
	const batchSize = 128
	hashes := make([]string, 0, len(lengths))
	for hash, size := range lengths {
		if len(hash) != sha256.Size*2 || size <= 0 || size > common.RequestContentMaxMaxBytes {
			return nil, errRequestContentStorage
		}
		for _, char := range hash {
			if (char < '0' || char > '9') && (char < 'a' || char > 'f') {
				return nil, errRequestContentStorage
			}
		}
		hashes = append(hashes, hash)
	}
	found := make(map[string]*LogRequestBlob, len(lengths))
	for start := 0; start < len(hashes); start += batchSize {
		batch := hashes[start:min(start+batchSize, len(hashes))]
		var rows []struct {
			Hash                         string
			MinRawBytes, MaxRawBytes     int64
			MinLastSeenAt, MaxLastSeenAt int64
		}
		if err := db.Model(&LogRequestBlob{}).
			Select("hash, MIN(raw_bytes) AS min_raw_bytes, MAX(raw_bytes) AS max_raw_bytes, MIN(last_seen_at) AS min_last_seen_at, MAX(last_seen_at) AS max_last_seen_at").
			Where("hash IN ?", batch).Group("hash").Limit(len(batch) + 1).Find(&rows).Error; err != nil {
			return nil, errRequestContentStorage
		}
		if len(rows) > len(batch) {
			return nil, errRequestContentStorage
		}
		for _, row := range rows {
			size, requested := lengths[row.Hash]
			if !requested || !slices.Contains(batch, row.Hash) || found[row.Hash] != nil || row.MinRawBytes != size || row.MaxRawBytes != size || row.MinLastSeenAt > row.MaxLastSeenAt {
				return nil, errRequestContentStorage
			}
			// A hot duplicate must not hide an older physical row from the
			// refresh. GC selects hashes by any expired row before deleting all
			// unreferenced copies; carry the oldest timestamp into touch planning.
			found[row.Hash] = &LogRequestBlob{Hash: row.Hash, RawBytes: size, LastSeenAt: row.MinLastSeenAt}
		}
	}
	return found, nil
}

// verifyRequestContentSpan hashes a known chunk (or a literal whole-body span)
// directly from a borrowed bounded source window, consumed before any refill.
func verifyRequestContentSpan(ctx context.Context, body *bufio.Reader, size int64, expected string, digest io.Writer) error {
	segment := sha256.New()
	for size > 0 {
		if err := ctx.Err(); err != nil {
			return err
		}
		available := body.Buffered()
		if available == 0 {
			available = body.Size()
		}
		data, err := body.Peek(int(min(size, int64(available))))
		if err != nil {
			return errRequestContentStorage
		}
		digest.Write(data)
		if expected != "" {
			segment.Write(data)
		}
		_, _ = body.Discard(len(data))
		size -= int64(len(data))
	}
	if expected != "" && hex.EncodeToString(segment.Sum(nil)) != expected {
		return errRequestContentStorage
	}
	return nil
}

func mustMarshalManifestItems(items []ManifestItem) []byte {
	encoded, err := common.Marshal(items)
	if err != nil {
		return []byte("[]")
	}
	return encoded
}

func sha256HexString(values ...string) string {
	hasher := sha256.New()
	for _, value := range values {
		hasher.Write([]byte(value))
	}
	return hex.EncodeToString(hasher.Sum(nil))
}

// writeRequestContentManifest stores the chunks, their references and the
// manifest. A chunk insert is idempotent; a dedup hit only refreshes the lazy
// last-seen timestamp, so concurrent writers never contend on a counter row.
func writeRequestContentManifest(db *gorm.DB, manifest *LogRequestManifest, blobs []*LogRequestBlob, hashes []string) error {
	const batchRows = 128
	const batchPayload = 512 << 10
	now := common.GetTimestamp()
	missing := make([]*LogRequestBlob, 0, len(blobs))
	touch := make([]string, 0, len(blobs))
	for _, blob := range blobs {
		if blob.Payload == "" {
			if blob.LastSeenAt < now-600 {
				touch = append(touch, blob.Hash)
			}
			continue
		}
		blob.CreatedAt, blob.LastSeenAt = manifest.CreatedAt, now
		missing = append(missing, blob)
	}
	for start := 0; start < len(missing); {
		end, payloadBytes := start, 0
		for end < len(missing) && end-start < batchRows {
			size := len(missing[end].Payload)
			if end > start && size > batchPayload-payloadBytes {
				break
			}
			payloadBytes += size
			end++
		}
		// A chunk larger than the packet budget stays a singleton, as before;
		// several normal chunks can never combine into an unbounded packet.
		batch := missing[start:end]
		insertion := db
		if !common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
			insertion = db.Clauses(clause.OnConflict{DoNothing: true})
		}
		if err := insertion.CreateInBatches(batch, batchRows).Error; err != nil {
			return errRequestContentStorage
		}
		for _, blob := range batch {
			blob.Payload = ""
		}
		start = end
	}
	for start := 0; start < len(touch); start += batchRows {
		batch := touch[start:min(start+batchRows, len(touch))]
		if common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
			if err := db.Exec(`ALTER TABLE log_request_blobs UPDATE last_seen_at = ?
				WHERE hash IN ? AND last_seen_at < ? SETTINGS mutations_sync = 1`, now, batch, now-600).Error; err != nil {
				return errRequestContentStorage
			}
		} else if err := db.Model(&LogRequestBlob{}).Where("hash IN ? AND last_seen_at < ?", batch, now-600).
			Update("last_seen_at", now).Error; err != nil {
			return errRequestContentStorage
		}
	}
	refs := make([]LogRequestChunkRef, 0, min(batchRows, len(hashes)))
	for start := 0; start < len(hashes); start += batchRows {
		refs = refs[:0]
		for index := start; index < min(start+batchRows, len(hashes)); index++ {
			refs = append(refs, LogRequestChunkRef{Ref: manifest.Ref, Hash: hashes[index], Seq: index})
		}
		if err := db.CreateInBatches(refs, batchRows).Error; err != nil {
			return errRequestContentStorage
		}
	}
	if err := db.Create(manifest).Error; err != nil {
		return errRequestContentStorage
	}
	return nil
}

func loadRequestContentManifest(db *gorm.DB, ref string) (*LogRequestManifest, error) {
	var manifest LogRequestManifest
	if err := db.Where("ref = ?", ref).Take(&manifest).Error; err != nil {
		return nil, err
	}
	return &manifest, nil
}

// reconstructRequestContent streams the manifest into w and verifies the body
// digest, so a damaged or partially deleted manifest fails instead of returning
// plausible bytes.
func reconstructRequestContent(ctx context.Context, db *gorm.DB, manifest *LogRequestManifest, w io.Writer) (int64, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if manifest == nil || manifest.TotalBytes <= 0 || manifest.TotalBytes > common.RequestContentMaxMaxBytes {
		return 0, errRequestContentStorage
	}
	items, err := requestManifestItems(manifest)
	if err != nil {
		return 0, err
	}
	literals, err := requestManifestLiterals(manifest)
	if manifest.Literals != "" {
		if err != nil {
			return 0, err
		}
	}
	var total int64
	for _, item := range items {
		if item.Len <= 0 || int64(item.Len) > manifest.TotalBytes-total {
			return 0, errRequestContentStorage
		}
		switch item.Kind {
		case "l":
			if item.Off < 0 || item.Off > int64(len(literals)) || int64(item.Len) > int64(len(literals))-item.Off {
				return 0, errRequestContentStorage
			}
		case "c":
			if len(item.Hash) != sha256.Size*2 {
				return 0, errRequestContentStorage
			}
		default:
			return 0, errRequestContentStorage
		}
		total += int64(item.Len)
	}
	if total != manifest.TotalBytes {
		return 0, errRequestContentStorage
	}
	// Windows bound both decoded bytes and hash count. The maximum chunk size
	// times the distinct count also bounds rows fetched when storage is corrupt.
	const windowBytes = 4 << 20
	const windowHashes = 128
	windowEnd := 0
	var chunks map[string][]byte
	var decoder *zstd.Decoder
	defer func() {
		if decoder != nil {
			decoder.Close()
		}
	}()
	digest := sha256.New()
	target := io.MultiWriter(w, digest)
	var written int64
	for index, item := range items {
		if err := ctx.Err(); err != nil {
			return written, err
		}
		switch item.Kind {
		case "l":
			if item.Off < 0 || item.Len <= 0 || item.Off+int64(item.Len) > int64(len(literals)) {
				return written, errRequestContentStorage
			}
			n, err := target.Write(literals[item.Off : item.Off+int64(item.Len)])
			written += int64(n)
			if err != nil {
				return written, err
			}
		case "c":
			if index >= windowEnd {
				chunks = nil
				lengths := make(map[string]int)
				maxLength := 0
				windowEnd = index
				for windowEnd < len(items) {
					next := items[windowEnd]
					if next.Kind == "c" {
						if length, exists := lengths[next.Hash]; exists {
							if length != next.Len {
								return written, errRequestContentStorage
							}
						} else {
							maximum := max(maxLength, next.Len)
							if len(lengths) > 0 && (len(lengths) == windowHashes || maximum > windowBytes/(len(lengths)+1)) {
								break
							}
							lengths[next.Hash] = next.Len
							maxLength = maximum
						}
					}
					windowEnd++
				}
				chunks, err = loadRequestContentChunkWindow(ctx, db, lengths, &decoder)
				if err != nil {
					return written, err
				}
			}
			data := chunks[item.Hash]
			if len(data) != item.Len {
				return written, errRequestContentStorage
			}
			n, err := target.Write(data)
			written += int64(n)
			if err != nil {
				return written, err
			}
		default:
			return written, errRequestContentStorage
		}
	}
	if written != manifest.TotalBytes || hex.EncodeToString(digest.Sum(nil)) != manifest.BodySHA256 {
		return written, errRequestContentStorage
	}
	return written, nil
}

// loadRequestContentChunkWindow fetches and validates one bounded group of raw chunks.
func loadRequestContentChunkWindow(ctx context.Context, db *gorm.DB, lengths map[string]int, decoder **zstd.Decoder) (map[string][]byte, error) {
	// Filter actual encoded length in SQL before materializing rows;
	// claimed raw/stored lengths alone cannot bound a damaged payload.
	lengthFunction := "LENGTH(?) <= ?"
	if db.Dialector.Name() == "sqlite" {
		lengthFunction = "LENGTH(CAST(? AS BLOB)) <= ?"
	} else if db.Dialector.Name() == "postgres" {
		lengthFunction = "OCTET_LENGTH(?) <= ?"
	}
	groups := make(map[int][]string)
	for hash, length := range lengths {
		groups[length] = append(groups[length], hash)
	}
	predicate := db.Session(&gorm.Session{NewDB: true})
	for length, hashes := range groups {
		maxEncoded := int64(base64.StdEncoding.EncodedLen(length) + len(requestBlobZstdPrefix))
		group := db.Session(&gorm.Session{NewDB: true}).
			Where("? IN ? AND ? = ? AND ? > 0 AND ? <= ?",
				clause.Column{Table: clause.CurrentTable, Name: "hash"}, hashes,
				clause.Column{Table: clause.CurrentTable, Name: "raw_bytes"}, length,
				clause.Column{Table: clause.CurrentTable, Name: "stored_bytes"},
				clause.Column{Table: clause.CurrentTable, Name: "stored_bytes"}, maxEncoded).
			Where(lengthFunction, clause.Column{Table: clause.CurrentTable, Name: "payload"}, maxEncoded)
		predicate = predicate.Or(group)
	}
	var blobs []LogRequestBlob
	query := db.WithContext(ctx).Model(&LogRequestBlob{}).Where(predicate)
	if common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
		// Qualify input columns so ClickHouse cannot substitute the output
		// aliases into HAVING and create nested aggregate expressions.
		codec := clause.Column{Table: clause.CurrentTable, Name: "codec"}
		rawBytes := clause.Column{Table: clause.CurrentTable, Name: "raw_bytes"}
		storedBytes := clause.Column{Table: clause.CurrentTable, Name: "stored_bytes"}
		payload := clause.Column{Table: clause.CurrentTable, Name: "payload"}
		query = query.Select("hash, any(?) AS codec, any(?) AS raw_bytes, any(?) AS stored_bytes, any(?) AS payload",
			codec, rawBytes, storedBytes, payload).Group("hash").
			Having("uniqExact(tuple(?, ?, ?, ?)) = 1", codec, rawBytes, storedBytes, payload)
	} else {
		query = query.Select("hash", "codec", "raw_bytes", "stored_bytes", "payload")
	}
	query = query.Limit(len(lengths) + 1).Find(&blobs)
	if query.Error != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return nil, errRequestContentStorage
	}
	if len(blobs) != len(lengths) {
		return nil, errRequestContentStorage
	}
	chunks := make(map[string][]byte, len(lengths))
	var packed []byte
	for i := range blobs {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		blob := &blobs[i]
		length, exists := lengths[blob.Hash]
		if !exists || chunks[blob.Hash] != nil || blob.RawBytes != int64(length) {
			return nil, errRequestContentStorage
		}
		encoded, compressed := strings.CutPrefix(string(blob.Payload), requestBlobZstdPrefix)
		var data []byte
		var err error
		if blob.Codec == requestBlobCodecZstd && compressed {
			packed, err = base64.StdEncoding.Strict().AppendDecode(packed[:0], []byte(encoded))
			if err != nil {
				return nil, errRequestContentStorage
			}
			if *decoder == nil {
				*decoder, err = zstd.NewReader(nil, zstd.WithDecoderConcurrency(1),
					zstd.WithDecoderMaxMemory(uint64(common.RequestContentMaxMaxBytes)*4), zstd.WithDecodeAllCapLimit(true))
				if err != nil {
					return nil, errRequestContentStorage
				}
			}
			data, err = (*decoder).DecodeAll(packed, make([]byte, 0, length))
		} else if blob.Codec == requestBlobCodecRaw && !compressed {
			data, err = base64.StdEncoding.Strict().DecodeString(encoded)
		} else {
			return nil, errRequestContentStorage
		}
		blob.Payload = ""
		if err != nil || len(data) != length {
			return nil, errRequestContentStorage
		}
		chunks[blob.Hash] = data
	}
	return chunks, nil
}

// loadRequestContentBody materializes the exact original bytes as one string.
// The destination is a function-local strings.Builder: String hands over its
// buffer without a second []byte-to-string copy, and the caller owns the
// result because the builder is neither reset nor reused. TotalBytes is
// validated before Grow, which reserves capacity and is not a bounds check.
func loadRequestContentBody(ctx context.Context, db *gorm.DB, manifest *LogRequestManifest) (LogRequestPayload, error) {
	if manifest.TotalBytes <= 0 || manifest.TotalBytes > common.RequestContentMaxMaxBytes {
		return "", errRequestContentStorage
	}
	var body strings.Builder
	body.Grow(int(manifest.TotalBytes))
	if _, err := reconstructRequestContent(ctx, db, manifest, &body); err != nil {
		return "", err
	}
	return LogRequestPayload(body.String()), nil
}

// deleteRequestContentManifest removes the manifest and its chunk references.
// Chunk payload rows are collected later by CollectOrphanRequestContentBlobs,
// so deleting an old turn never removes a chunk a newer turn still uses.
func deleteRequestContentManifest(db *gorm.DB, ref string) (bool, error) {
	if common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
		var count int64
		if err := db.Model(&LogRequestManifest{}).Where("ref = ?", ref).Count(&count).Error; err != nil {
			return false, err
		}
		if err := db.Exec("ALTER TABLE log_request_chunk_refs DELETE WHERE ref = ? SETTINGS mutations_sync = 1", ref).Error; err != nil {
			return false, err
		}
		if err := db.Exec("ALTER TABLE log_request_manifests DELETE WHERE ref = ? SETTINGS mutations_sync = 1", ref).Error; err != nil {
			return false, err
		}
		return count > 0, nil
	}
	if err := db.Where("ref = ?", ref).Delete(&LogRequestChunkRef{}).Error; err != nil {
		return false, err
	}
	result := db.Where("ref = ?", ref).Delete(&LogRequestManifest{})
	return result.RowsAffected > 0, result.Error
}

// CollectOrphanRequestContentBlobs deletes unreferenced chunks outside the
// ordinary grace window. Capacity uses the same writer exclusion and reference
// checks but can reclaim recent orphans before evicting another manifest.
func CollectOrphanRequestContentBlobs(ctx context.Context, now int64, limit int) error {
	_, err := collectRequestContentBlobs(ctx, now, limit, false)
	return err
}

// collectRequestContentBlobs reports whether its bounded orphan page finished.
// A busy gate or another page defers further capacity eviction: deleting newer
// history cannot reclaim bytes still waiting for this pass to collect them.
func collectRequestContentBlobs(ctx context.Context, now int64, limit int, capacity bool) (bool, error) {
	if LOG_DB == nil {
		return false, errRequestContentNoStore
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	token, err := acquireRequestBlobGate(ctx, true)
	if err != nil {
		return false, err
	}
	if token == "" {
		return false, nil
	}
	defer releaseRequestBlobGate(token, true)
	if limit <= 0 || limit > requestBlobSweepBatch {
		limit = requestBlobSweepBatch
	}
	db := requestContentStore(LOG_DB, ctx)
	statement := &gorm.Statement{DB: db}
	if err := statement.Parse(&LogRequestBlob{}); err != nil {
		return false, errRequestContentStorage
	}
	// Derive both sides through GORM so prefixed stores and dialect quoting
	// use the same tables as migrations, writes and the outer DELETE.
	references := db.Model(&LogRequestChunkRef{}).Select("1").Where(clause.Eq{
		Column: clause.Column{Table: clause.CurrentTable, Name: "hash"},
		Value:  clause.Column{Table: statement.Schema.Table, Name: "hash"},
	})
	query := db.Model(&LogRequestBlob{}).Where("NOT EXISTS (?)", references)
	if !capacity {
		query = query.Where("last_seen_at < ?", now-requestBlobOrphanGrace)
	}
	var orphans []LogRequestBlob
	if err := query.Select("hash").Order("last_seen_at, hash").Limit(limit + 1).Find(&orphans).Error; err != nil {
		return false, errRequestContentStorage
	}
	complete := len(orphans) <= limit
	if !complete {
		orphans = orphans[:limit]
	}
	if len(orphans) == 0 {
		return true, nil
	}
	hashes := make([]string, 0, len(orphans))
	for _, orphan := range orphans {
		hashes = append(hashes, orphan.Hash)
	}
	if common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
		// The gate excludes raw writers through the synchronous mutation, so a
		// new reference cannot land between this check and the actual deletion.
		for _, hash := range hashes {
			var referencedNow int64
			if err := db.Model(&LogRequestChunkRef{}).Where("hash = ?", hash).Count(&referencedNow).Error; err != nil {
				return false, errRequestContentStorage
			}
			if referencedNow > 0 {
				continue
			}
			if err := db.Exec("ALTER TABLE log_request_blobs DELETE WHERE hash = ? SETTINGS mutations_sync = 1", hash).Error; err != nil {
				return false, errRequestContentStorage
			}
		}
		markLogRequestCapacityDirty()
		return complete, nil
	}
	// Preserve the reference check at the destructive SQL boundary as well as
	// writer exclusion; an old manifest deletion never authorizes a live chunk.
	deletion := db.Where("NOT EXISTS (?)", references).Where("hash IN ?", hashes)
	if !capacity {
		deletion = deletion.Where("last_seen_at < ?", now-requestBlobOrphanGrace)
	}
	result := deletion.Delete(&LogRequestBlob{})
	if result.Error != nil {
		return false, errRequestContentStorage
	}
	if result.RowsAffected > 0 {
		markLogRequestCapacityDirty()
	}
	return complete, nil
}

// requestContentPhysicalUsage counts every physical byte the store holds:
// legacy detail rows keep their capture-bytes meaning, each distinct chunk is
// charged once, and each manifest's own literals/items are charged once. A chunk
// in its orphan grace window still occupies space, so it is counted; a chunk
// referenced by any manifest is counted once regardless of how many manifests
// share it.
func requestContentPhysicalUsage(ctx context.Context) (int64, error) {
	if LOG_DB == nil {
		return 0, errRequestContentNoStore
	}
	db := requestContentStore(LOG_DB, ctx)
	var legacy int64
	if err := db.Model(&LogRequestDetail{}).
		Select("COALESCE(SUM(CASE WHEN COALESCE(storage_version, 0) <> 2 THEN captured_bytes ELSE 0 END), 0)").
		Scan(&legacy).Error; err != nil || legacy < 0 {
		return 0, errRequestContentStorage
	}
	var manifestBytes int64
	if err := db.Model(&LogRequestManifest{}).Select("COALESCE(SUM(stored_bytes), 0)").Scan(&manifestBytes).Error; err != nil || manifestBytes < 0 {
		return 0, errRequestContentStorage
	}
	// Chunks are the deduplicated physical payload and are not part of a
	// manifest's stored_bytes, so they must be summed here or capacity would
	// report only the small splice metadata and never see the real payload.
	var chunkBytes int64
	if err := db.Model(&LogRequestBlob{}).Select("COALESCE(SUM(stored_bytes), 0)").Scan(&chunkBytes).Error; err != nil || chunkBytes < 0 {
		return 0, errRequestContentStorage
	}
	return legacy + manifestBytes + chunkBytes, nil
}

var errRequestContentNotLinked = errors.New("request content is not linked to a surviving log")
var errRequestContentCapacityExceeded = errors.New("request content capacity ceiling exceeded")

// logRequestRawReader streams a reconstruction and verifies the digest before
// reporting a clean EOF. The completion channel is closed exactly once and the
// final error is cached, so any number of EOF reads and a deferred Close never
// block waiting for a second value.
type logRequestRawReader struct {
	reader    *io.PipeReader
	done      chan struct{}
	err       error
	finalOnce sync.Once
	eofOnce   sync.Once
	closeOnce sync.Once
}

func (r *logRequestRawReader) finish() {
	<-r.done
}

func (r *logRequestRawReader) Read(p []byte) (int, error) {
	n, err := r.reader.Read(p)
	if errors.Is(err, io.EOF) {
		r.finish()
		if r.err != nil {
			// The producer could not verify the body, so a clean EOF would
			// claim success for possibly truncated content.
			r.eofOnce.Do(func() {})
			return n, r.err
		}
	}
	return n, err
}

func (r *logRequestRawReader) Close() error {
	r.closeOnce.Do(func() {
		_ = r.reader.Close()
		r.finish()
	})
	return nil
}

// OpenLogRequestRaw returns the exact original bytes of a captured request.
// Route-level admin authorization and the surviving-link check still apply.
func OpenLogRequestRaw(ctx context.Context, ref string) (io.ReadCloser, int64, string, error) {
	manifest, err := authorizedRequestContentManifest(ctx, ref)
	if err != nil {
		return nil, 0, "", err
	}
	reader, writer := io.Pipe()
	stream := &logRequestRawReader{reader: reader, done: make(chan struct{})}
	go func() {
		defer close(stream.done)
		_, writeErr := reconstructRequestContent(ctx, requestContentStore(LOG_DB, ctx), manifest, writer)
		stream.finalOnce.Do(func() { stream.err = writeErr })
		_ = writer.CloseWithError(writeErr)
	}()
	return stream, manifest.TotalBytes, manifest.BodySHA256, nil
}

// WriteLogRequestRaw writes the exact original bytes and returns the verified
// digest. It is the same reconstruction check as OpenLogRequestRaw.
func WriteLogRequestRaw(ctx context.Context, ref string, w io.Writer) (int64, string, error) {
	manifest, err := authorizedRequestContentManifest(ctx, ref)
	if err != nil {
		return 0, "", err
	}
	written, err := reconstructRequestContent(ctx, requestContentStore(LOG_DB, ctx), manifest, w)
	if err != nil {
		return written, "", err
	}
	return written, manifest.BodySHA256, nil
}

// authorizedRequestContentManifest authorizes a raw read from metadata only. It
// deliberately does not call GetLogRequestDetail: that would reconstruct the
// entire payload, and the caller would then reconstruct it a second time to
// stream it out.
func authorizedRequestContentManifest(ctx context.Context, ref string) (*LogRequestManifest, error) {
	if _, err := getAuthorizedRequestContentRun(ctx, ref); err != nil {
		return nil, err
	}
	if LOG_DB == nil {
		return nil, errRequestContentNoStore
	}
	manifest, err := loadRequestContentManifest(requestContentStore(LOG_DB, ctx), ref)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, gorm.ErrRecordNotFound
		}
		return nil, errRequestContentStorage
	}
	if manifest.Status == "dropped" {
		return nil, gorm.ErrRecordNotFound
	}
	return manifest, nil
}

// GetLogRequestDetailByRequestID is the request_id lookup the audit centre
// needs: its rows carry request_id, not a ref. userID comes from the
// authenticated context and is required, so an unscoped query cannot exist.
func GetLogRequestDetailByRequestID(ctx context.Context, requestID string, userID int) (*LogRequestDetail, error) {
	if LOG_DB == nil || requestID == "" || userID <= 0 {
		return nil, gorm.ErrRecordNotFound
	}
	ctx, cancel := context.WithTimeout(ctx, requestContentReadTimeout)
	defer cancel()
	var rows []LogRequestDetail
	if err := requestContentStore(LOG_DB, ctx).Where("request_id = ? AND user_id = ?", requestID, userID).
		Order("created_at desc, ref desc").Limit(100).Find(&rows).Error; err != nil {
		return nil, err
	}
	for _, row := range rows {
		if row.RequestID != requestID {
			continue
		}
		if detail, err := GetLogRequestDetail(ctx, row.Ref); err == nil {
			return detail, nil
		}
	}
	return nil, gorm.ErrRecordNotFound
}

// ResolveLogRequestScope derives ownership from a surviving log link; it never
// trusts a query-supplied user or token.
func ResolveLogRequestScope(ctx context.Context, ref string) (*LogRequestDetail, error) {
	return getAuthorizedRequestContentRun(ctx, ref)
}

func ResolveLogRequestIDScope(ctx context.Context, requestID string, scope LogUserScope, operator int) (*LogRequestDetail, error) {
	if LOG_DB == nil || requestID == "" || operator <= 0 {
		return nil, gorm.ErrRecordNotFound
	}
	query := requestContentStore(LOG_DB, ctx).Where("request_id = ?", requestID)
	switch scope {
	case LogUserScopeSelf:
		query = query.Where("user_id = ?", operator)
	case LogUserScopeOthers:
		query = query.Where("user_id <> ?", operator)
	case LogUserScopeAll:
	default:
		return nil, gorm.ErrRecordNotFound
	}
	var rows []LogRequestDetail
	if err := query.Order("created_at desc, ref desc").Limit(100).Find(&rows).Error; err != nil {
		return nil, errRequestContentStorage
	}
	for _, row := range rows {
		if row.RequestID != requestID {
			continue
		}
		if detail, err := getAuthorizedRequestContentRun(ctx, row.Ref); err == nil {
			return detail, nil
		}
	}
	return nil, gorm.ErrRecordNotFound
}

func GetRequestTurn(ctx context.Context, sessionID string, turn, userID, tokenID int) (*LogRequestDetail, error) {
	if LOG_DB == nil || sessionID == "" || turn <= 0 || userID <= 0 || tokenID < 0 {
		return nil, gorm.ErrRecordNotFound
	}
	var manifest LogRequestManifest
	if err := requestContentStore(LOG_DB, ctx).Where("session_id = ? AND turn = ? AND user_id = ? AND token_id = ?", sessionID, turn, userID, tokenID).Order("created_at desc, ref desc").Take(&manifest).Error; err != nil {
		return nil, err
	}
	if manifest.Status == "dropped" {
		return nil, gorm.ErrRecordNotFound
	}
	return GetLogRequestDetail(ctx, manifest.Ref)
}

// GetRequestSessionTurn returns the same metadata object as the window reader.
// Body access remains a separate, explicitly authorized GetRequestTurn call.
func GetRequestSessionTurn(ctx context.Context, sessionID string, turn, userID, tokenID int) (*RequestSessionTurn, error) {
	window, err := ReadRequestSession(ctx, sessionID, SessionReadOptions{UserID: userID, TokenID: tokenID, Direction: "forward",
		AfterTurnSeq: int64(turn) - 1, BeforeTurnSeq: int64(turn) + 1, Limit: 1})
	if err != nil {
		return nil, err
	}
	if len(window.Turns) != 1 || window.Turns[0].Turn != turn {
		return nil, gorm.ErrRecordNotFound
	}
	return &window.Turns[0], nil
}

// SessionReadOptions is always populated from the authorized session row by the
// HTTP layer; its tenant fields are mandatory on every query.
type SessionReadOptions struct {
	UserID, TokenID             int
	Direction                   string
	AfterTurnSeq, BeforeTurnSeq int64
	Limit, ContextTurns         int
}

type RequestSessionMessage struct {
	Index       int    `json:"index"`
	Role        string `json:"role"`
	RawSHA256   string `json:"raw_sha256"`
	CanonSHA256 string `json:"canon_sha256"`
	Bytes       int    `json:"bytes"`
	Reused      bool   `json:"reused"`
}

type RequestSessionTurn struct {
	Turn       int                     `json:"turn"`
	TurnSeq    int64                   `json:"turn_seq"`
	RequestID  string                  `json:"request_id"`
	Ref        string                  `json:"ref"`
	CreatedAt  int64                   `json:"created_at"`
	Status     string                  `json:"status"`
	TotalBytes int64                   `json:"total_bytes"`
	BodySHA256 string                  `json:"body_sha256"`
	Messages   []RequestSessionMessage `json:"messages"`
	Findings   []any                   `json:"findings"`
}

type SessionWindow struct {
	Turns      []RequestSessionTurn `json:"turns"`
	NextCursor string               `json:"next_cursor"`
	HasMore    bool                 `json:"has_more"`
	Context    struct {
		Turns []RequestSessionTurn `json:"turns"`
	} `json:"context"`
}

func encodeRequestSessionCursor(sessionID string, seq int64, turn int) string {
	data := make([]byte, 16+len(sessionID))
	binary.BigEndian.PutUint32(data[:4], uint32(len(sessionID)))
	copy(data[4:], sessionID)
	binary.BigEndian.PutUint64(data[4+len(sessionID):12+len(sessionID)], uint64(seq))
	binary.BigEndian.PutUint32(data[12+len(sessionID):], uint32(turn))
	return base64.RawURLEncoding.EncodeToString(data)
}

func DecodeRequestSessionCursor(cursor, sessionID string) (int64, int, error) {
	data, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil || len(data) < 16 {
		return 0, 0, gorm.ErrRecordNotFound
	}
	sessionLength := int(binary.BigEndian.Uint32(data[:4]))
	if sessionLength <= 0 || sessionLength != len(data)-16 || string(data[4:4+sessionLength]) != sessionID {
		return 0, 0, gorm.ErrRecordNotFound
	}
	seq := int64(binary.BigEndian.Uint64(data[4+sessionLength : 12+sessionLength]))
	turn := int(binary.BigEndian.Uint32(data[12+sessionLength:]))
	if seq <= 0 || turn <= 0 {
		return 0, 0, gorm.ErrRecordNotFound
	}
	return seq, turn, nil
}

func ReadRequestSession(ctx context.Context, sessionID string, opts SessionReadOptions) (*SessionWindow, error) {
	if LOG_DB == nil || sessionID == "" || opts.UserID <= 0 || opts.TokenID < 0 {
		return nil, gorm.ErrRecordNotFound
	}
	if opts.Limit < 1 || opts.Limit > 100 {
		opts.Limit = 50
	}
	if opts.ContextTurns < 0 || opts.ContextTurns > 50 {
		opts.ContextTurns = 0
	}
	if opts.Direction != "forward" {
		opts.Direction = "back"
	}
	query := requestContentStore(LOG_DB, ctx).Model(&LogRequestManifest{}).
		Where("session_id = ? AND user_id = ? AND token_id = ?", sessionID, opts.UserID, opts.TokenID)
	// Several capture refs may be retries of one request/turn. Return its newest
	// manifest once, with deterministic ordering across the opaque cursor.
	query = query.Where(`NOT EXISTS (SELECT 1 FROM log_request_manifests newer WHERE
		newer.session_id = log_request_manifests.session_id AND newer.user_id = log_request_manifests.user_id
		AND newer.token_id = log_request_manifests.token_id AND newer.turn_seq = log_request_manifests.turn_seq
		AND (newer.created_at > log_request_manifests.created_at OR
		(newer.created_at = log_request_manifests.created_at AND newer.ref > log_request_manifests.ref)))`)
	if opts.AfterTurnSeq > 0 {
		query = query.Where("turn_seq > ?", opts.AfterTurnSeq)
	}
	if opts.BeforeTurnSeq > 0 {
		query = query.Where("turn_seq < ?", opts.BeforeTurnSeq)
	}
	order := "turn_seq desc"
	if opts.Direction == "forward" {
		order = "turn_seq asc"
	}
	var rows []LogRequestManifest
	if err := query.Order(order).Limit(opts.Limit + 1).Find(&rows).Error; err != nil {
		return nil, errRequestContentStorage
	}
	window := &SessionWindow{Turns: make([]RequestSessionTurn, 0, min(len(rows), opts.Limit))}
	window.Context.Turns = []RequestSessionTurn{}
	window.HasMore = len(rows) > opts.Limit
	if window.HasMore {
		rows = rows[:opts.Limit]
	}
	for _, manifest := range rows {
		if manifest.SessionID != sessionID || manifest.UserID != opts.UserID || manifest.TokenID != opts.TokenID {
			continue
		}
		detail, err := getAuthorizedRequestContentRun(ctx, manifest.Ref)
		if err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				continue
			}
			return nil, err
		}
		if detail.SessionID != sessionID || detail.UserID != opts.UserID || detail.TokenID != opts.TokenID {
			continue
		}
		turn := RequestSessionTurn{Turn: manifest.Turn, TurnSeq: manifest.TurnSeq, RequestID: manifest.RequestID, Ref: manifest.Ref,
			CreatedAt: manifest.CreatedAt, Status: manifest.Status, TotalBytes: manifest.TotalBytes, BodySHA256: manifest.BodySHA256,
			Messages: []RequestSessionMessage{}, Findings: []any{}}
		if manifest.Status != "dropped" && detail.Status == common.RequestContentStatusInvalid {
			turn.Status = common.RequestContentStatusInvalid
		}
		var segments []common.RequestContentSegment
		if manifest.Status != "dropped" {
			if len(manifest.Segments) != 0 && common.Unmarshal([]byte(manifest.Segments), &segments) != nil {
				return nil, errRequestContentStorage
			}
			for _, segment := range segments {
				if segment.End <= segment.Start || segment.Start < 0 || int64(segment.End) > manifest.TotalBytes {
					return nil, errRequestContentStorage
				}
				message := RequestSessionMessage{Index: segment.Index, Role: segment.Role, RawSHA256: segment.RawSHA256,
					CanonSHA256: segment.CanonSHA256, Bytes: segment.End - segment.Start}
				message.Reused = requestContentChunkSeen(ctx, sessionID, opts.UserID, opts.TokenID, manifest.TurnSeq, segment.RawSHA256)
				turn.Messages = append(turn.Messages, message)
			}
		}
		window.Turns = append(window.Turns, turn)
	}
	if len(rows) > 0 {
		last := rows[len(rows)-1]
		window.NextCursor = encodeRequestSessionCursor(sessionID, last.TurnSeq, last.Turn)
	}
	if opts.Direction == "forward" && opts.ContextTurns > 0 && len(rows) > 0 {
		contextOpts := opts
		contextOpts.ContextTurns = 0
		contextOpts.Direction = "back"
		contextOpts.AfterTurnSeq = 0
		contextOpts.BeforeTurnSeq = rows[0].TurnSeq
		contextOpts.Limit = opts.ContextTurns
		contextWindow, err := ReadRequestSession(ctx, sessionID, contextOpts)
		if err != nil {
			return nil, err
		}
		window.Context.Turns = contextWindow.Turns
		slices.Reverse(window.Context.Turns)
	}
	return window, nil
}

func requestContentChunkSeen(ctx context.Context, sessionID string, userID, tokenID int, beforeSeq int64, hash string) bool {
	var count int64
	err := requestContentStore(LOG_DB, ctx).Table("log_request_chunk_refs AS refs").
		Joins("JOIN log_request_manifests AS manifests ON manifests.ref = refs.ref").
		Where("refs.hash = ? AND manifests.session_id = ? AND manifests.user_id = ? AND manifests.token_id = ? AND manifests.turn_seq < ?",
			hash, sessionID, userID, tokenID, beforeSeq).Limit(1).Count(&count).Error
	return err == nil && count > 0
}

func migrateRequestContentBlobs() error {
	if common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
		for _, statement := range []string{
			`CREATE TABLE IF NOT EXISTS log_request_blobs (
				hash String, codec String, raw_bytes Int64, stored_bytes Int64,
				created_at Int64, last_seen_at Int64, payload String
			) ENGINE = ReplacingMergeTree(created_at)
			PARTITION BY toYYYYMM(toDateTime(created_at))
			ORDER BY (hash)`,
			`CREATE TABLE IF NOT EXISTS log_request_manifests (
				ref String, request_id String, user_id Int64, token_id Int64,
				session_id String, turn Int64, turn_seq Int64, body_sha256 String,
				total_bytes Int64, stored_bytes Int64, status String, created_at Int64,
				segment_count Int64, prefix_digest String, literals String, items String, segments String
			) ENGINE = ReplacingMergeTree(created_at)
			PARTITION BY toYYYYMM(toDateTime(created_at))
			ORDER BY (ref)`,
			`CREATE TABLE IF NOT EXISTS log_request_chunk_refs (
				ref String, hash String, seq Int64
			) ENGINE = MergeTree()
			ORDER BY (ref, seq)`,
		} {
			if err := LOG_DB.Exec(statement).Error; err != nil {
				return err
			}
		}
		// A released node may already have these tables from an earlier build.
		// CREATE IF NOT EXISTS does not add columns, so an upgrade needs an
		// explicit idempotent ADD COLUMN IF NOT EXISTS for every column added
		// since: running this twice must be a no-op, not an error.
		if err := addClickHouseRequestContentColumns(); err != nil {
			return err
		}
		return nil
	}
	if err := LOG_DB.AutoMigrate(&LogRequestBlob{}, &LogRequestManifest{}, &LogRequestChunkRef{}); err != nil {
		return err
	}
	return nil
}

// addClickHouseRequestContentColumns upgrades a table created by an earlier build.
// ADD COLUMN IF NOT EXISTS is idempotent, so a fresh install and a repeated
// upgrade both end in the same schema.
func addClickHouseRequestContentColumns() error {
	for _, statement := range []string{
		`ALTER TABLE log_request_blobs ADD COLUMN IF NOT EXISTS codec String`,
		`ALTER TABLE log_request_blobs ADD COLUMN IF NOT EXISTS raw_bytes Int64`,
		`ALTER TABLE log_request_blobs ADD COLUMN IF NOT EXISTS stored_bytes Int64`,
		`ALTER TABLE log_request_blobs ADD COLUMN IF NOT EXISTS created_at Int64`,
		`ALTER TABLE log_request_blobs ADD COLUMN IF NOT EXISTS last_seen_at Int64`,
		`ALTER TABLE log_request_blobs ADD COLUMN IF NOT EXISTS payload String`,
		`ALTER TABLE log_request_manifests ADD COLUMN IF NOT EXISTS request_id String`,
		`ALTER TABLE log_request_manifests ADD COLUMN IF NOT EXISTS user_id Int64`,
		`ALTER TABLE log_request_manifests ADD COLUMN IF NOT EXISTS token_id Int64`,
		`ALTER TABLE log_request_manifests ADD COLUMN IF NOT EXISTS session_id String`,
		`ALTER TABLE log_request_manifests ADD COLUMN IF NOT EXISTS turn Int64`,
		`ALTER TABLE log_request_manifests ADD COLUMN IF NOT EXISTS turn_seq Int64`,
		`ALTER TABLE log_request_manifests ADD COLUMN IF NOT EXISTS body_sha256 String`,
		`ALTER TABLE log_request_manifests ADD COLUMN IF NOT EXISTS total_bytes Int64`,
		`ALTER TABLE log_request_manifests ADD COLUMN IF NOT EXISTS stored_bytes Int64`,
		`ALTER TABLE log_request_manifests ADD COLUMN IF NOT EXISTS status String`,
		`ALTER TABLE log_request_manifests ADD COLUMN IF NOT EXISTS created_at Int64`,
		`ALTER TABLE log_request_manifests ADD COLUMN IF NOT EXISTS segment_count Int64`,
		`ALTER TABLE log_request_manifests ADD COLUMN IF NOT EXISTS prefix_digest String`,
		`ALTER TABLE log_request_manifests ADD COLUMN IF NOT EXISTS literals String`,
		`ALTER TABLE log_request_manifests ADD COLUMN IF NOT EXISTS items String`,
		`ALTER TABLE log_request_manifests ADD COLUMN IF NOT EXISTS segments String`,
	} {
		if err := LOG_DB.Exec(statement).Error; err != nil {
			return err
		}
	}
	return nil
}

// compactRequestContentManifest is used by tests and diagnostics to render a
// manifest without touching the chunk store.
func compactRequestContentManifest(manifest *LogRequestManifest) (string, error) {
	items, err := requestManifestItems(manifest)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("items=%d bytes=%d digest=%s", len(items), manifest.TotalBytes, manifest.BodySHA256), nil
}

const requestRawQueueBytes = 32 << 20

// requestRawQueueBudget is the byte ceiling for accepted raw writes. The
// configured per-request capture limit wins when an administrator raises it
// above the default budget.
func requestRawQueueBudget() int64 {
	limit := operation_setting.GetLogSetting().RequestContentMaxBytes
	if limit <= 0 {
		return requestRawQueueBytes
	}
	return max(int64(requestRawQueueBytes), int64(limit))
}

// requestContentDropTimeout bounds the drop-marker write on a slow database.
const requestContentDropTimeout = 10 * time.Second

type requestRawWrite struct {
	raw   common.RequestContentRaw
	body  io.ReadCloser
	bytes int64
}

var requestRawWriter = struct {
	sync.Mutex
	queue    chan requestRawWrite
	bytes    int64
	active   int
	pending  int
	changed  chan struct{}
	closing  bool
	done     chan struct{}
	dropDone chan struct{}
}{queue: make(chan requestRawWrite, 32), changed: make(chan struct{}), done: make(chan struct{}), dropDone: make(chan struct{})}

var requestRawDropQueue = make(chan common.RequestContentRaw, 256)
var requestRawDropOverflow atomic.Uint64
var requestRawDropBytes atomic.Int64

var startRequestRawWriter = sync.OnceFunc(func() {
	go runRequestRawWriter()
	go runRequestRawDropWriter()
})

// enqueueRequestRaw never waits for the writer. Ownership is transferred once
// through Source.Take; both rejection and worker completion close that lease.
func enqueueRequestRaw(snapshot *common.RequestContentSnapshot) {
	if snapshot == nil || snapshot.Raw == nil || snapshot.Raw.Source == nil {
		return
	}
	raw := *snapshot.Raw
	if raw.TokenID < 0 {
		return
	}
	body, size, ok := raw.Source.Take()
	if !ok {
		return
	}
	startRequestRawWriter()
	budget := requestRawQueueBudget()
	requestRawWriter.Lock()
	charge := size + int64(len(raw.Segments))*256 + 512
	accepted := !requestRawWriter.closing && size == raw.TotalBytes && size > 0 && charge <= budget-requestRawWriter.bytes
	if accepted {
		select {
		case requestRawWriter.queue <- requestRawWrite{raw: raw, body: body, bytes: charge}:
			requestRawWriter.bytes += charge
			requestRawWriter.pending++
		default:
			accepted = false
		}
	}
	requestRawWriter.Unlock()
	if accepted {
		return
	}
	_ = body.Close()
	raw.Source = nil
	raw.Segments = nil
	requestRawWriter.Lock()
	defer requestRawWriter.Unlock()
	if requestRawWriter.closing {
		return
	}
	dropBytes := int64(512)
	if dropBytes > budget {
		requestRawDropOverflow.Add(1)
		return
	}
	for {
		current := requestRawDropBytes.Load()
		if current+dropBytes > budget {
			requestRawDropOverflow.Add(1)
			return
		}
		if requestRawDropBytes.CompareAndSwap(current, current+dropBytes) {
			break
		}
	}
	select {
	case requestRawDropQueue <- raw:
		requestRawWriter.pending++
	default:
		requestRawDropBytes.Add(-dropBytes)
		requestRawDropOverflow.Add(1)
	}
}

func markRequestRawDropped(ctx context.Context, raw *common.RequestContentRaw) error {
	// A slow database must not turn the durable drop marker into a deferred
	// recovery; give the write a deadline of its own.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), requestContentDropTimeout)
	defer cancel()
	return markRequestRawDroppedWithContext(ctx, raw)
}

func markRequestRawDroppedWithContext(ctx context.Context, raw *common.RequestContentRaw) error {
	if raw == nil || DB == nil || LOG_DB == nil || !ValidLogRequestContentRef(raw.Ref) || raw.RequestID == "" || raw.UserID <= 0 || raw.TokenID < 0 {
		return errRequestContentStorage
	}
	store := requestContentStore(LOG_DB, ctx)
	var detail LogRequestDetail
	if err := findRequestContentDetail(store, raw.Ref).Take(&detail).Error; err != nil {
		return err
	}
	if detail.RequestID != raw.RequestID || detail.UserID != raw.UserID || detail.TokenID != raw.TokenID {
		return errRequestContentStorage
	}
	var manifest LogRequestManifest
	err := store.Where("ref = ?", raw.Ref).Take(&manifest).Error
	switch {
	case err == nil:
		if manifest.RequestID != raw.RequestID || manifest.UserID != raw.UserID || manifest.TokenID != raw.TokenID {
			return errRequestContentStorage
		}
		if manifest.Status != "dropped" {
			// A completed raw write wins over a delayed loss-marker retry.
			return DB.WithContext(ctx).Where("ref = ?", raw.Ref).Delete(&LogRequestRawPending{}).Error
		}
	case errors.Is(err, gorm.ErrRecordNotFound):
		segmentHashes := make([]string, 0, len(raw.Segments))
		for _, segment := range raw.Segments {
			segmentHashes = append(segmentHashes, segment.RawSHA256)
		}
		binding, err := resolveRequestSession(ctx, raw, segmentHashes)
		if err != nil {
			return err
		}
		manifest = LogRequestManifest{Ref: raw.Ref, RequestID: raw.RequestID, UserID: raw.UserID, TokenID: raw.TokenID,
			SessionID: binding.SessionID, Turn: binding.Turn, TurnSeq: binding.TurnSeq, BodySHA256: raw.SHA256,
			TotalBytes: raw.TotalBytes, Status: "dropped", CreatedAt: raw.CreatedAt,
			Segments: "[]", StoredBytes: 2}
	default:
		return err
	}
	// A ClickHouse mutation can fail after the manifest insert has committed.
	// Reuse that manifest's allocated identity on recovery and republish the
	// detail before removing the durable pending marker. Relational stores
	// publish both rows in one transaction.
	write := func(logs *gorm.DB) error {
		if common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
			var count int64
			if err := logs.Model(&LogRequestManifest{}).Where("ref = ?", raw.Ref).Count(&count).Error; err != nil {
				return err
			}
			if count == 0 {
				if err := logs.Create(&manifest).Error; err != nil {
					return err
				}
			}
		} else if err := logs.Clauses(clause.OnConflict{DoNothing: true}).Create(&manifest).Error; err != nil {
			return err
		}
		var stored LogRequestManifest
		if err := logs.Where("ref = ?", raw.Ref).Take(&stored).Error; err != nil {
			return err
		}
		if stored.RequestID != raw.RequestID || stored.UserID != raw.UserID || stored.TokenID != raw.TokenID {
			return errRequestContentStorage
		}
		if stored.Status != "dropped" {
			return nil
		}
		if stored.SessionID == "" || stored.Turn <= 0 || stored.TurnSeq <= 0 {
			return errRequestContentStorage
		}
		if common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
			return logs.Exec(`ALTER TABLE log_request_details UPDATE storage_version = 3, session_id = ?, turn = ?, body_sha256 = ?
				WHERE ref = ? AND request_id = ? AND user_id = ? AND token_id = ? SETTINGS mutations_sync = 1`,
				stored.SessionID, stored.Turn, stored.BodySHA256, raw.Ref, raw.RequestID, raw.UserID, raw.TokenID).Error
		}
		return logs.Model(&LogRequestDetail{}).Where("ref = ? AND request_id = ? AND user_id = ? AND token_id = ?", raw.Ref, raw.RequestID, raw.UserID, raw.TokenID).
			Updates(map[string]any{"storage_version": 3, "session_id": stored.SessionID, "turn": stored.Turn, "body_sha256": stored.BodySHA256}).Error
	}
	if common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
		err = write(store)
	} else {
		err = store.Transaction(write)
	}
	if err != nil {
		return err
	}
	markLogRequestCapacityDirty()
	return DB.WithContext(ctx).Where("ref = ?", raw.Ref).Delete(&LogRequestRawPending{}).Error
}

func runRequestRawWriter() {
	for job := range requestRawWriter.queue {
		requestRawWriter.Lock()
		requestRawWriter.active++
		requestRawWriter.Unlock()
		writeRequestRawJob(job)
		requestRawWriter.Lock()
		requestRawWriter.active--
		requestRawWriter.pending--
		if requestRawWriter.pending == 0 {
			close(requestRawWriter.changed)
			requestRawWriter.changed = make(chan struct{})
		}
		requestRawWriter.Unlock()
	}
	close(requestRawWriter.done)
}

// FlushLogRequestRawWriter waits for accepted raw writes and dropped markers,
// including their lease closes and final SQL, without stopping either worker.
// Callers that replace database handles must first stop issuing requests.
func FlushLogRequestRawWriter(ctx context.Context) error {
	for {
		requestRawWriter.Lock()
		pending, changed := requestRawWriter.pending, requestRawWriter.changed
		requestRawWriter.Unlock()
		if pending == 0 {
			return nil
		}
		select {
		case <-changed:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// RequestRawWriterClosed reports whether the raw request writer has been shut
// down and cannot accept new raw bodies in this process.
func RequestRawWriterClosed() bool {
	requestRawWriter.Lock()
	defer requestRawWriter.Unlock()
	return requestRawWriter.closing
}

// ShutdownLogRequestRawWriter drains accepted leases before database handles
// close. Enqueueers racing shutdown are rejected through the durable marker.
func ShutdownLogRequestRawWriter(ctx context.Context) error {
	startRequestRawWriter()
	requestRawWriter.Lock()
	if !requestRawWriter.closing {
		requestRawWriter.closing = true
		close(requestRawWriter.queue)
		close(requestRawDropQueue)
	}
	requestRawWriter.Unlock()
	select {
	case <-requestRawWriter.done:
	case <-ctx.Done():
		return ctx.Err()
	}
	select {
	case <-requestRawWriter.dropDone:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func runRequestRawDropWriter() {
	defer close(requestRawWriter.dropDone)
	for raw := range requestRawDropQueue {
		requestRawDropBytes.Add(-512)
		ctx, cancel := context.WithTimeout(context.Background(), requestContentDropTimeout)
		if err := markRequestRawDropped(ctx, &raw); err != nil {
			common.SysLog(common.LogText("request raw drop marker deferred: ref=%s err=%v", raw.Ref, err))
		}
		cancel()
		requestRawWriter.Lock()
		requestRawWriter.pending--
		if requestRawWriter.pending == 0 {
			close(requestRawWriter.changed)
			requestRawWriter.changed = make(chan struct{})
		}
		requestRawWriter.Unlock()
	}
}

// RecoverPendingRequestRaw turns durable pre-enqueue markers into metadata-only
// dropped turns. The marker's capture ref and identities survive process restarts.
func RecoverPendingRequestRaw(ctx context.Context, limit int) error {
	if DB == nil || LOG_DB == nil {
		return errRequestContentNoStore
	}
	if limit <= 0 || limit > requestBlobSweepBatch {
		limit = requestBlobSweepBatch
	}
	var pending []LogRequestRawPending
	now, err := requestContentDBTime(ctx)
	if err != nil {
		return err
	}
	if err := DB.WithContext(ctx).Where("available_at < ?", now).Order("created_at").Limit(limit).Find(&pending).Error; err != nil {
		return errRequestContentStorage
	}
	for _, row := range pending {
		var protection LogRequestContentProtection
		if err := DB.WithContext(ctx).Where("ref = ?", row.Ref).Take(&protection).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				continue
			}
			return errRequestContentStorage
		}
		if protection.WriterUntil > now {
			continue
		}
		var manifest LogRequestManifest
		err := requestContentStore(LOG_DB, ctx).Select("ref", "status").Where("ref = ?", row.Ref).Take(&manifest).Error
		if err == nil && manifest.Status != "dropped" {
			if err := DB.WithContext(ctx).Where("ref = ?", row.Ref).Delete(&LogRequestRawPending{}).Error; err != nil {
				return errRequestContentStorage
			}
			continue
		}
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return errRequestContentStorage
		}
		raw := common.RequestContentRaw{Ref: row.Ref, RequestID: row.RequestID, UserID: row.UserID, TokenID: row.TokenID,
			CreatedAt: row.CreatedAt, TotalBytes: row.TotalBytes, SHA256: row.BodySHA256,
			ExplicitSessionKey: row.ExplicitSessionKey, PreviousResponseID: row.PreviousResponseID}
		if err := markRequestRawDropped(ctx, &raw); err != nil {
			return err
		}
	}
	return nil
}

func writeRequestRawJob(job requestRawWrite) {
	defer func() {
		_ = job.body.Close()
		requestRawWriter.Lock()
		requestRawWriter.bytes -= job.bytes
		requestRawWriter.Unlock()
		if recover() != nil {
			ctx, cancel := context.WithTimeout(context.Background(), requestContentDropTimeout)
			_ = markRequestRawDropped(ctx, &job.raw)
			cancel()
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := storeRequestRaw(ctx, &job.raw, job.body); err != nil {
		dropCtx, dropCancel := context.WithTimeout(context.Background(), requestContentDropTimeout)
		defer dropCancel()
		if dropErr := markRequestRawDropped(dropCtx, &job.raw); dropErr != nil {
			common.SysLog(common.LogText("request raw drop marker deferred: ref=%s err=%v", job.raw.Ref, dropErr))
		}
	}
}

func storeRequestRaw(ctx context.Context, raw *common.RequestContentRaw, body io.Reader) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if LOG_DB == nil {
		return errRequestContentNoStore
	}
	if requestContentShouldDropForCapacity(raw.TotalBytes) {
		return errRequestContentCapacityExceeded
	}
	// Keep the registration live across metadata probes, verification and the
	// unchanged publication transaction; no payload presence cache outlives it.
	writerToken, err := acquireRequestBlobGate(ctx, false)
	if err != nil {
		return err
	}
	defer releaseRequestBlobGate(writerToken, false)
	manifest, blobs, messageHashes, storageHashes, err := buildRequestContentManifest(ctx, raw, body)
	if err != nil {
		return err
	}
	binding, err := resolveRequestSession(ctx, raw, messageHashes)
	if err != nil {
		return err
	}
	manifest.SessionID, manifest.Turn, manifest.TurnSeq = binding.SessionID, binding.Turn, binding.TurnSeq
	store := requestContentStore(LOG_DB, ctx)
	var detail LogRequestDetail
	if err := findRequestContentDetail(store, raw.Ref).
		Select("request_id", "user_id", "token_id", "status").Take(&detail).Error; err != nil {
		return err
	}
	if detail.RequestID != raw.RequestID || detail.UserID != raw.UserID || detail.TokenID != raw.TokenID {
		return errRequestContentStorage
	}
	status := common.RequestContentStatusRecorded
	if detail.Status == common.RequestContentStatusInvalid {
		// Readable invalid JSON still has an exact raw capture, while its legacy
		// JSON-object projection retains its original invalid status.
		status = common.RequestContentStatusInvalid
	}
	write := func(tx *gorm.DB) error {
		if err := writeRequestContentManifest(tx, manifest, blobs, storageHashes); err != nil {
			return err
		}
		return tx.Model(&LogRequestDetail{}).Where("ref = ? AND request_id = ? AND user_id = ?", raw.Ref, raw.RequestID, raw.UserID).
			Updates(map[string]any{"session_id": binding.SessionID, "turn": binding.Turn, "token_id": raw.TokenID, "truncated": false,
				"body_sha256": raw.SHA256, "captured_bytes": raw.TotalBytes, "storage_version": 2, "payload": "", "status": status}).Error
	}
	if common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
		err = writeRequestContentManifest(store, manifest, blobs, storageHashes)
		if err == nil {
			err = store.Exec(`ALTER TABLE log_request_details UPDATE token_id = ?, session_id = ?, turn = ?,
				body_sha256 = ?, captured_bytes = ?, truncated = 0, storage_version = 2, payload = '', status = ?
				WHERE ref = ? AND request_id = ? AND user_id = ? SETTINGS mutations_sync = 1`,
				raw.TokenID, binding.SessionID, binding.Turn, raw.SHA256, raw.TotalBytes,
				status, raw.Ref, raw.RequestID, raw.UserID).Error
		}
	} else {
		err = store.Transaction(write)
	}
	if err != nil {
		return err
	}
	if err := DB.WithContext(ctx).Where("ref = ?", raw.Ref).Delete(&LogRequestRawPending{}).Error; err != nil {
		return errRequestContentStorage
	}
	writtenBytes := manifest.StoredBytes
	for _, blob := range blobs {
		writtenBytes += blob.StoredBytes
	}
	recordRequestContentWriteBytes(writtenBytes)
	markLogRequestCapacityDirty()
	return consumeRequestPendingResponse(ctx, manifest)
}
