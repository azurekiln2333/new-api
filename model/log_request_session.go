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
)

// Request-content sessions bind every stored request of the same conversation.
// The sequence allocator lives in the primary database: the log database may be
// ClickHouse, which has no transactions, no CAS and no unique constraint, so a
// turn number allocated there could be handed out twice.
const (
	requestSessionMaxIDBytes = 191
	requestSessionPrefixScan = 64

	requestSessionSourceExplicit = "explicit"
	requestSessionSourceResponse = "response"
	requestSessionSourcePrefix   = "prefix"
	requestSessionSourceNew      = "new"
	requestSessionSourceRetry    = "retry"
)

// requestSessionBinding is the internal result of resolving one captured
// request to its stable session turn. It is kept private because callers only
// need the persisted session/turn fields when writing the manifest.
type requestSessionBinding struct {
	SessionID string
	Turn      int
	TurnSeq   int64
	Source    string
}

// LogRequestSession is the only turn-sequence allocator. TurnSeq is advanced by
// an atomic UPDATE on this single row; nothing derives a turn from MAX().
type LogRequestSession struct {
	SessionID string `gorm:"type:varchar(191);primaryKey"`
	UserID    int    `gorm:"index"`
	TokenID   int    `gorm:"index"`
	TurnSeq   int64
	CreatedAt int64
	UpdatedAt int64
}

// LogRequestAttempt binds retries atomically in the primary database. The hash
// key preserves exact request-id equality on case-insensitive database collations.
type LogRequestAttempt struct {
	RequestKey string `gorm:"type:varchar(64);primaryKey"`
	RequestID  string `gorm:"type:varchar(64)"`
	UserID     int
	TokenID    int
	SessionID  string `gorm:"type:varchar(191);index"`
	TurnSeq    int64
	CreatedAt  int64 `gorm:"index"`
}

// LogRequestResponseRef maps an upstream response id to the turn that produced
// it. The composite key keeps one tenant's response id from resolving inside
// another tenant.
type LogRequestResponseRef struct {
	ResponseID string `gorm:"type:varchar(191);primaryKey"`
	UserID     int    `gorm:"primaryKey;autoIncrement:false"`
	TokenID    int    `gorm:"primaryKey;autoIncrement:false"`
	SessionID  string `gorm:"type:varchar(191);index"`
	TurnSeq    int64
	Turn       int
	Ref        string `gorm:"type:varchar(64)"`
	RequestID  string `gorm:"type:varchar(64);index"`
	CreatedAt  int64  `gorm:"index"`
}

// LogRequestPendingResponseRef holds a response id that arrived before its
// request had a manifest. It is keyed by the server-generated capture ref, not
// by a caller-supplied request id, so a client cannot bind an id to somebody
// else's or an uncaptured request. The async writer consumes it, so the
// association is delayed at worst and never lost.
type LogRequestPendingResponseRef struct {
	Ref        string `gorm:"type:varchar(64);primaryKey"`
	RequestID  string `gorm:"type:varchar(64);index"`
	ResponseID string `gorm:"type:varchar(191)"`
	UserID     int    `gorm:"index"`
	TokenID    int
	CreatedAt  int64 `gorm:"index"`
}

// RequestResponseBinding is the verified capture identity of one request: every
// field is server-derived from the capture snapshot and the authenticated token,
// never from the client body or query.
type RequestResponseBinding struct {
	Ref       string
	RequestID string
	UserID    int
	TokenID   int
}

// NewRequestResponseBinding builds the binding from a capture snapshot. It fails
// when the snapshot is absent, unrecorded or has no server-generated ref, which
// is exactly the case where no raw content exists to bind to.
func NewRequestResponseBinding(snapshot *common.RequestContentSnapshot, tokenID int) (RequestResponseBinding, bool) {
	if snapshot == nil || !ValidLogRequestContentRef(snapshot.Ref) || snapshot.RequestID == "" || snapshot.UserID <= 0 {
		return RequestResponseBinding{}, false
	}
	switch snapshot.Status {
	case common.RequestContentStatusRecorded, common.RequestContentStatusTruncated:
	default:
		return RequestResponseBinding{}, false
	}
	return RequestResponseBinding{
		Ref: snapshot.Ref, RequestID: snapshot.RequestID, UserID: snapshot.UserID, TokenID: tokenID,
	}, true
}

// LogRequestReviewCursor is the p14 review position. It lives in the primary
// database (always a relational engine; ClickHouse only ever serves the log
// database), so a claim is a real atomic operation. The claim is taken before a
// review, never after it, so two workers cannot review the same turn at once.
// It stores ids, a stable operation id, an opaque claim token and timestamps:
// no body, prompt, summary, finding or model text.
type LogRequestReviewCursor struct {
	SessionID          string `gorm:"type:varchar(191);primaryKey"`
	Consumer           string `gorm:"type:varchar(191);primaryKey"`
	UserID             int
	TokenID            int
	OperationID        string `gorm:"type:varchar(64);index"`
	TurnSeq            int64
	Turn               int
	MessageIndex       int
	MessageHash        string `gorm:"type:varchar(64)"`
	ClaimToken         string `gorm:"type:varchar(64)"`
	ClaimUntil         int64  `gorm:"index"`
	TargetTurnSeq      int64
	TargetTurn         int
	TargetMessageIndex int
	TargetMessageHash  string `gorm:"type:varchar(64)"`
	UpdatedAt          int64
}

const (
	// requestReviewClaimTTL is how long one claim survives without renewal; a
	// worker renews at requestReviewRenewInterval.
	requestReviewClaimTTL      = 60
	requestReviewRenewInterval = 20
)

func migrateRequestContentBinding() error {
	if DB == nil {
		return errRequestContentNoStore
	}
	// The primary database is a relational one by contract; the log database
	// (which may be ClickHouse) never receives these tables.
	if !common.UsingMainDatabase(common.DatabaseTypeSQLite) &&
		!common.UsingMainDatabase(common.DatabaseTypeMySQL) &&
		!common.UsingMainDatabase(common.DatabaseTypePostgreSQL) {
		return errRequestContentBinding
	}
	return DB.AutoMigrate(&LogRequestSession{}, &LogRequestResponseRef{},
		&LogRequestPendingResponseRef{}, &LogRequestReviewCursor{}, &LogRequestAttempt{},
		&LogRequestRawPending{}, &LogRequestBlobMaintenance{}, &LogRequestBlobWriter{})
}

// scopedRequestSessionID derives a session identity a client cannot forge into
// another tenant. The same explicit key under different tenants yields
// different sessions, and the same text under different keys never merges.
func scopedRequestSessionID(userID, tokenID int, explicit string) string {
	// A fixed, non-translated domain separator: the value must be stable across
	// languages and restarts, so it is not passed through LogText.
	hasher := sha256.New()
	hasher.Write([]byte("request-session:v1\x00"))
	hasher.Write([]byte(strconv.Itoa(userID)))
	hasher.Write([]byte("\x00"))
	hasher.Write([]byte(strconv.Itoa(tokenID)))
	hasher.Write([]byte("\x00"))
	hasher.Write([]byte(explicit))
	return hex.EncodeToString(hasher.Sum(nil))
}

// newRequestSessionID creates an independent session. An unbound, ambiguous or
// forked request still gets a real non-empty id so a later turn of the same
// conversation can be inferred from it.
func newRequestSessionID() string {
	return common.GetUUID()
}

func validRequestSessionExplicit(value string) (string, bool) {
	value = strings.TrimSpace(value)
	if value == "" || len(value) > requestSessionMaxIDBytes {
		return "", false
	}
	for _, char := range value {
		if char < 0x20 || char == 0x7f {
			return "", false
		}
	}
	return value, true
}

// allocateRequestSessionTurn advances the session counter and returns the new
// sequence. One INSERT ... ON CONFLICT DO NOTHING, one UPDATE, one SELECT, in a
// single transaction: never MAX()+1, never a shared read-modify-write window.
func allocateRequestSessionTurn(ctx context.Context, userID, tokenID int, sessionID string) (int64, error) {
	if DB == nil || sessionID == "" {
		return 0, errRequestContentBinding
	}
	now := common.GetTimestamp()
	var allocated int64
	err := DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// The insert creates the row at sequence 0, so the first UPDATE hands out
		// turn 1. Starting at 1 here would make the first turn 2.
		session := LogRequestSession{
			SessionID: sessionID, UserID: userID, TokenID: tokenID,
			TurnSeq: 0, CreatedAt: now, UpdatedAt: now,
		}
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&session).Error; err != nil {
			return err
		}
		result := tx.Model(&LogRequestSession{}).Where("session_id = ? AND user_id = ? AND token_id = ?", sessionID, userID, tokenID).
			Updates(map[string]any{"turn_seq": gorm.Expr("turn_seq + 1"), "updated_at": now})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			// The row disappeared between the insert and the update; recreate it
			// once rather than returning a turn number nobody allocated.
			if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&session).Error; err != nil {
				return err
			}
			if err := tx.Model(&LogRequestSession{}).Where("session_id = ? AND user_id = ? AND token_id = ?", sessionID, userID, tokenID).
				Updates(map[string]any{"turn_seq": gorm.Expr("turn_seq + 1"), "updated_at": now}).Error; err != nil {
				return err
			}
		}
		var current LogRequestSession
		if err := tx.Select("turn_seq").Where("session_id = ? AND user_id = ? AND token_id = ?", sessionID, userID, tokenID).Take(&current).Error; err != nil {
			return err
		}
		allocated = current.TurnSeq
		return nil
	})
	if err != nil || allocated <= 0 {
		return 0, errRequestContentBinding
	}
	return allocated, nil
}

// resolveRequestSession decides the session of one request. Explicit identifiers
// are exclusive; previous_response_id resolves through the response map; only
// then is a prefix inferred, and only when a single longest candidate exists.
func resolveRequestSession(ctx context.Context, raw *common.RequestContentRaw, segmentHashes []string) (requestSessionBinding, error) {
	if raw == nil || raw.UserID <= 0 || raw.RequestID == "" || raw.TokenID < 0 {
		return requestSessionBinding{}, errRequestContentBinding
	}
	var attempt LogRequestAttempt
	requestKey := scopedRequestSessionID(raw.UserID, raw.TokenID, "request:"+raw.RequestID)
	err := DB.WithContext(ctx).Where("request_key = ?", requestKey).Take(&attempt).Error
	if err == nil {
		return requestSessionBinding{SessionID: attempt.SessionID, Turn: int(attempt.TurnSeq), TurnSeq: attempt.TurnSeq, Source: requestSessionSourceRetry}, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return requestSessionBinding{}, errRequestContentBinding
	}
	if explicit, ok := validRequestSessionExplicit(raw.ExplicitSessionKey); ok {
		return bindRequestSession(ctx, raw, scopedRequestSessionID(raw.UserID, raw.TokenID, "key:"+explicit), requestSessionSourceExplicit)
	}
	if responseID, ok := validRequestSessionExplicit(raw.PreviousResponseID); ok {
		var reference LogRequestResponseRef
		err := requestContentStore(DB, ctx).
			Where("response_id = ? AND user_id = ? AND token_id = ?", responseID, raw.UserID, raw.TokenID).
			Take(&reference).Error
		switch {
		case err == nil && reference.SessionID != "":
			detail, lookupErr := getAuthorizedRequestContentRun(ctx, reference.Ref)
			if lookupErr == nil && detail.UserID == raw.UserID && detail.TokenID == raw.TokenID &&
				reference.ResponseID == responseID && detail.SessionID == reference.SessionID {
				return bindRequestSession(ctx, raw, reference.SessionID, requestSessionSourceResponse)
			}
			if lookupErr != nil && !errors.Is(lookupErr, gorm.ErrRecordNotFound) {
				return requestSessionBinding{}, lookupErr
			}
		case err != nil && !errors.Is(err, gorm.ErrRecordNotFound):
			return requestSessionBinding{}, errRequestContentBinding
		}
		// An unknown, expired or foreign response id is not a session name.
	}
	if sessionID, ok, err := inferRequestSessionPrefix(ctx, raw, segmentHashes); err != nil {
		return requestSessionBinding{}, err
	} else if ok {
		return bindRequestSession(ctx, raw, sessionID, requestSessionSourcePrefix)
	}
	return bindRequestSession(ctx, raw, newRequestSessionID(), requestSessionSourceNew)
}

func bindRequestSession(ctx context.Context, raw *common.RequestContentRaw, sessionID, source string) (requestSessionBinding, error) {
	var binding requestSessionBinding
	err := DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		now, err := requestContentDBTimeTx(tx)
		if err != nil {
			return err
		}
		row := LogRequestAttempt{RequestKey: scopedRequestSessionID(raw.UserID, raw.TokenID, "request:"+raw.RequestID),
			RequestID: raw.RequestID, UserID: raw.UserID, TokenID: raw.TokenID, SessionID: sessionID, CreatedAt: now}
		result := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&row)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			if err := tx.Where("request_key = ?", row.RequestKey).Take(&row).Error; err != nil {
				return err
			}
			if row.UserID != raw.UserID || row.TokenID != raw.TokenID || row.RequestID != raw.RequestID || row.TurnSeq <= 0 {
				return errRequestContentBinding
			}
			binding = requestSessionBinding{SessionID: row.SessionID, Turn: int(row.TurnSeq), TurnSeq: row.TurnSeq, Source: requestSessionSourceRetry}
			return nil
		}
		session := LogRequestSession{SessionID: sessionID, UserID: raw.UserID, TokenID: raw.TokenID, CreatedAt: now, UpdatedAt: now}
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&session).Error; err != nil {
			return err
		}
		result = tx.Model(&LogRequestSession{}).Where("session_id = ? AND user_id = ? AND token_id = ?", sessionID, raw.UserID, raw.TokenID).
			Updates(map[string]any{"turn_seq": gorm.Expr("turn_seq + 1"), "updated_at": now})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return errRequestContentBinding
		}
		if err := tx.Where("session_id = ? AND user_id = ? AND token_id = ?", sessionID, raw.UserID, raw.TokenID).Take(&session).Error; err != nil {
			return err
		}
		if err := tx.Model(&row).Update("turn_seq", session.TurnSeq).Error; err != nil {
			return err
		}
		binding = requestSessionBinding{SessionID: sessionID, Turn: int(session.TurnSeq), TurnSeq: session.TurnSeq, Source: source}
		return nil
	})
	return binding, err
}

// inferRequestSessionPrefix returns the only session whose ordered segment
// hashes are a strict proper prefix of this request. Two candidates at the same
// longest length are ambiguous and yield no session: identical beginnings do not
// prove one conversation, and chaining them would merge independent agent runs.
//
// The candidate query is filtered by prefix_digest, an indexed comparison, so the
// result is not an arbitrary recency page. LIMIT only bounds a pathologically
// popular digest; the ambiguity check below still sees every candidate it fetches,
// and a fetch that fills the limit is treated as ambiguous instead of letting a
// truncated page silently pick a winner.
func inferRequestSessionPrefix(ctx context.Context, raw *common.RequestContentRaw, segmentHashes []string) (string, bool, error) {
	if len(segmentHashes) == 0 {
		return "", false, nil
	}
	var candidates []LogRequestManifest
	prefixDigests := make([]string, 0, len(segmentHashes)-1)
	prefixHasher := sha256.New()
	for index, hash := range segmentHashes {
		prefixHasher.Write([]byte(hash))
		prefixHasher.Write([]byte{0})
		if index < len(segmentHashes)-1 {
			prefixDigests = append(prefixDigests, hex.EncodeToString(prefixHasher.Sum(nil)))
		}
	}
	if len(prefixDigests) == 0 {
		return "", false, nil
	}
	if err := requestContentStore(LOG_DB, ctx).
		Select("ref", "session_id", "segment_count", "turn_seq").
		Where("user_id = ? AND token_id = ? AND prefix_digest IN ? AND segment_count > 0 AND segment_count < ?",
			raw.UserID, raw.TokenID, prefixDigests, len(segmentHashes)).
		Order("segment_count desc, turn_seq desc").Limit(requestSessionPrefixScan + 1).
		Find(&candidates).Error; err != nil {
		return "", false, errRequestContentBinding
	}
	if len(candidates) > requestSessionPrefixScan {
		// More matches than one page: a truncated view cannot prove the winner is
		// unique, so the request is treated as a new session rather than chained
		// onto a guess.
		return "", false, nil
	}
	longest := 0
	matched := ""
	ambiguous := false
	for _, candidate := range candidates {
		if candidate.SessionID == "" {
			continue
		}
		hashes, err := manifestSegmentHashes(ctx, candidate.Ref, raw.UserID, raw.TokenID)
		if err != nil {
			continue
		}
		if len(hashes) == 0 || len(hashes) >= len(segmentHashes) {
			continue
		}
		isPrefix := true
		for index, hash := range hashes {
			if hash != segmentHashes[index] {
				isPrefix = false
				break
			}
		}
		if !isPrefix {
			continue
		}
		switch {
		case len(hashes) > longest:
			longest, matched, ambiguous = len(hashes), candidate.SessionID, false
		case len(hashes) == longest && candidate.SessionID != matched:
			ambiguous = true
		}
	}
	if ambiguous || matched == "" {
		return "", false, nil
	}
	return matched, true, nil
}

// manifestSegmentHashes returns the ordered message hashes from the captured
// segment metadata. Chunk refs describe storage and can also contain literals.
func manifestSegmentHashes(ctx context.Context, ref string, userID, tokenID int) ([]string, error) {
	var manifest LogRequestManifest
	if err := requestContentStore(LOG_DB, ctx).Select("user_id", "token_id", "segment_count", "total_bytes", "segments").
		Where("ref = ? AND user_id = ? AND token_id = ?", ref, userID, tokenID).Take(&manifest).Error; err != nil {
		return nil, errRequestContentBinding
	}
	if manifest.UserID != userID || manifest.TokenID != tokenID || manifest.TotalBytes <= 0 || manifest.TotalBytes > common.RequestContentMaxMaxBytes ||
		manifest.SegmentCount <= 0 || len(manifest.Segments) > common.RequestContentMaxMaxBytes {
		return nil, errRequestContentBinding
	}
	var segments []common.RequestContentSegment
	if common.Unmarshal([]byte(manifest.Segments), &segments) != nil || len(segments) != manifest.SegmentCount {
		return nil, errRequestContentBinding
	}
	hashes := make([]string, 0, len(segments))
	last := 0
	for index, segment := range segments {
		if segment.Index != index || segment.Start < last || segment.End <= segment.Start || int64(segment.End) > manifest.TotalBytes ||
			len(segment.RawSHA256) != sha256.Size*2 {
			return nil, errRequestContentBinding
		}
		for _, character := range segment.RawSHA256 {
			if (character < '0' || character > '9') && (character < 'a' || character > 'f') {
				return nil, errRequestContentBinding
			}
		}
		last = segment.End
		hashes = append(hashes, segment.RawSHA256)
	}
	return hashes, nil
}

// BindRequestResponseID records that an upstream response belongs to a captured
// request. p1A calls it once per completed response (JSON, SSE, WebSocket) with
// a binding built by NewRequestResponseBinding, so the scope is the verified
// capture identity and never an arbitrary client-supplied request id.
//
// The bounded async writer may not have stored the manifest yet. In that case
// the id is kept in log_request_pending_response_refs keyed by the capture ref;
// the writer consumes it right after its commit, so the association is delayed
// at worst and never silently dropped.
func BindRequestResponseID(ctx context.Context, binding RequestResponseBinding, responseID string) error {
	responseID, ok := validRequestSessionExplicit(responseID)
	if !ok || !ValidLogRequestContentRef(binding.Ref) || binding.RequestID == "" || binding.UserID <= 0 || DB == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, requestContentWriteTimeout)
	defer cancel()
	if LOG_DB != nil {
		var manifest LogRequestManifest
		err := requestContentStore(LOG_DB, ctx).
			Select("ref", "request_id", "user_id", "token_id", "session_id", "turn", "turn_seq").
			Where("ref = ?", binding.Ref).Take(&manifest).Error
		switch {
		case err == nil:
			if manifest.RequestID != binding.RequestID || manifest.UserID != binding.UserID ||
				manifest.TokenID != binding.TokenID || manifest.SessionID == "" {
				return errRequestContentBinding
			}
			return linkRequestResponseID(ctx, &manifest, responseID)
		case !errors.Is(err, gorm.ErrRecordNotFound):
			return errRequestContentBinding
		}
	}
	pending := LogRequestPendingResponseRef{
		Ref: binding.Ref, RequestID: binding.RequestID, ResponseID: responseID,
		UserID: binding.UserID, TokenID: binding.TokenID, CreatedAt: common.GetTimestamp(),
	}
	return DB.WithContext(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "ref"}},
		DoUpdates: clause.AssignmentColumns([]string{"request_id", "response_id", "user_id", "token_id", "created_at"}),
	}).Create(&pending).Error
}

// consumeRequestPendingResponse attaches a response id that arrived before its
// manifest existed. Called by the writer immediately after the manifest commit.
func consumeRequestPendingResponse(ctx context.Context, manifest *LogRequestManifest) error {
	if DB == nil || manifest == nil || manifest.Ref == "" || manifest.RequestID == "" || manifest.SessionID == "" {
		return nil
	}
	var pending LogRequestPendingResponseRef
	err := DB.WithContext(ctx).Where("ref = ?", manifest.Ref).Take(&pending).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil
	}
	if err != nil {
		return errRequestContentBinding
	}
	if pending.RequestID != manifest.RequestID || pending.UserID != manifest.UserID || pending.TokenID != manifest.TokenID {
		// A mismatched pending row cannot describe this manifest; drop it rather
		// than binding another tenant's response id.
		return DB.WithContext(ctx).Where("ref = ? AND response_id = ?", pending.Ref, pending.ResponseID).
			Delete(&LogRequestPendingResponseRef{}).Error
	}
	if err := linkRequestResponseID(ctx, manifest, pending.ResponseID); err != nil {
		return err
	}
	return DB.WithContext(ctx).Where("ref = ? AND response_id = ?", pending.Ref, pending.ResponseID).
		Delete(&LogRequestPendingResponseRef{}).Error
}

// RecoverPendingRequestResponseIDs attaches pending response ids whose manifest
// has since been written. A pending row for a request that was never captured is
// bounded by retention.
func RecoverPendingRequestResponseIDs(ctx context.Context, limit int) error {
	if DB == nil || LOG_DB == nil {
		return errRequestContentNoStore
	}
	if limit <= 0 || limit > requestBlobSweepBatch {
		limit = requestBlobSweepBatch
	}
	var pending []LogRequestPendingResponseRef
	if err := DB.WithContext(ctx).Order("created_at").Limit(limit).Find(&pending).Error; err != nil {
		return errRequestContentBinding
	}
	for _, row := range pending {
		// The pending row is keyed by the server-generated capture ref, so the
		// manifest must be looked up by that ref. A request_id lookup can return
		// another attempt's manifest, which would bind this response to the wrong
		// turn (or to another tenant's copy of the same request id).
		var manifest LogRequestManifest
		err := requestContentStore(LOG_DB, ctx).Select("ref", "request_id", "user_id", "token_id", "session_id", "turn", "turn_seq").
			Where("ref = ?", row.Ref).Take(&manifest).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			continue
		}
		if err != nil {
			return errRequestContentBinding
		}
		if manifest.RequestID != row.RequestID || manifest.UserID != row.UserID || manifest.TokenID != row.TokenID {
			// A pending row whose identity does not match its own ref cannot be
			// repaired by guessing; drop it instead of binding foreign data.
			if err := DB.WithContext(ctx).Where("ref = ? AND response_id = ?", row.Ref, row.ResponseID).
				Delete(&LogRequestPendingResponseRef{}).Error; err != nil {
				return errRequestContentBinding
			}
			continue
		}
		if err := consumeRequestPendingResponse(ctx, &manifest); err != nil {
			return err
		}
	}
	return nil
}

// RequestReviewClaim is a request to review one position of one session. The
// caller builds it from data it already has; OperationID is derived, not passed,
// so it stays stable across retries, restarts and claim tokens.
type RequestReviewClaim struct {
	SessionID    string
	Consumer     string // stable plugin instance id + policy revision, bounded
	UserID       int
	TokenID      int
	TurnSeq      int64
	Turn         int
	MessageIndex int
	MessageHash  string
	FromTurnSeq  int64 // start of the reviewed new-message range; part of OperationID
}

// RequestReviewLease is what a successful claim grants. Renewing or advancing
// requires the exact token, and an expired token can never be revived.
type RequestReviewLease struct {
	OperationID  string
	SessionID    string
	Consumer     string
	Token        string
	UserID       int
	TokenID      int
	TurnSeq      int64
	Turn         int
	ExpiresAt    int64
	MessageIndex int
	MessageHash  string
}

// RequestReviewPosition is the position a successful advance commits.
type RequestReviewPosition struct {
	TurnSeq      int64
	Turn         int
	MessageIndex int
	MessageHash  string
}

// RequestReviewOperationID is the stable identity of one review operation. The
// claim token is deliberately excluded, so a retry after a crash or a lost claim
// looks up the same operation result instead of scoring a turn twice. Result
// idempotency itself belongs to p15; this package only supplies the fenced
// metadata primitives for a primary-database short transaction.
func RequestReviewOperationID(consumer string, userID, tokenID int, sessionID string, fromTurnSeq, toTurnSeq int64, lastMessageIndex int) string {
	hasher := sha256.New()
	hasher.Write([]byte("review-op:v1\x00"))
	hasher.Write([]byte(consumer))
	hasher.Write([]byte("\x00"))
	hasher.Write([]byte(strconv.Itoa(userID)))
	hasher.Write([]byte("\x00"))
	hasher.Write([]byte(strconv.Itoa(tokenID)))
	hasher.Write([]byte("\x00"))
	hasher.Write([]byte(sessionID))
	hasher.Write([]byte("\x00"))
	hasher.Write([]byte(strconv.FormatInt(fromTurnSeq, 10)))
	hasher.Write([]byte("\x00"))
	hasher.Write([]byte(strconv.FormatInt(toTurnSeq, 10)))
	hasher.Write([]byte("\x00"))
	hasher.Write([]byte(strconv.Itoa(lastMessageIndex)))
	return hex.EncodeToString(hasher.Sum(nil))
}

// requestContentDBTime reads the clock of the database that holds the claim, so
// two nodes with skewed local clocks cannot extend or steal a claim.
func requestContentDBTime(ctx context.Context) (int64, error) {
	if DB == nil {
		return 0, errRequestContentBinding
	}
	query := "SELECT CAST(strftime('%s','now') AS INTEGER)"
	switch {
	case common.UsingMainDatabase(common.DatabaseTypeMySQL):
		query = "SELECT UNIX_TIMESTAMP()"
	case common.UsingMainDatabase(common.DatabaseTypePostgreSQL):
		query = "SELECT FLOOR(EXTRACT(EPOCH FROM clock_timestamp()))::BIGINT"
	}
	var now int64
	if err := DB.WithContext(ctx).Raw(query).Scan(&now).Error; err != nil || now <= 0 {
		return 0, errRequestContentBinding
	}
	return now, nil
}

// RequestReviewFence is one claim's authority to write a review result. It is
// the only value AdvanceRequestReviewTx and RenewRequestReview accept, so a
// worker cannot advance a position it does not currently own.
type RequestReviewFence struct {
	OperationID     string
	UserID, TokenID int
	MessageIndex    int
	MessageHash     string
	SessionID       string
	Consumer        string
	Token           string
	TurnSeq         int64
	Turn            int
	Until           int64
}

// Fence returns the fence described by a lease.
func (l RequestReviewLease) Fence() RequestReviewFence {
	return RequestReviewFence{SessionID: l.SessionID, Consumer: l.Consumer, Token: l.Token,
		TurnSeq: l.TurnSeq, Turn: l.Turn, Until: l.ExpiresAt, OperationID: l.OperationID,
		UserID: l.UserID, TokenID: l.TokenID, MessageIndex: l.MessageIndex, MessageHash: l.MessageHash}
}

type requestContentBindingError struct {
	deadlineExceeded bool
	contextCanceled  bool
}

func (requestContentBindingError) Error() string { return errRequestContentBinding.Error() }

func (err requestContentBindingError) Is(target error) bool {
	return target == errRequestContentBinding ||
		(err.deadlineExceeded && target == context.DeadlineExceeded) ||
		(err.contextCanceled && target == context.Canceled)
}

func requestContentDBTimeTx(tx *gorm.DB) (int64, error) {
	if tx == nil {
		return 0, errRequestContentBinding
	}
	query := "SELECT CAST(strftime('%s','now') AS INTEGER)"
	switch {
	case common.UsingMainDatabase(common.DatabaseTypeMySQL):
		query = "SELECT UNIX_TIMESTAMP()"
	case common.UsingMainDatabase(common.DatabaseTypePostgreSQL):
		query = "SELECT FLOOR(EXTRACT(EPOCH FROM clock_timestamp()))::BIGINT"
	}
	var now int64
	if err := tx.Raw(query).Scan(&now).Error; err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return 0, requestContentBindingError{deadlineExceeded: true}
		}
		if errors.Is(err, context.Canceled) {
			return 0, requestContentBindingError{contextCanceled: true}
		}
		return 0, errRequestContentBinding
	}
	if now <= 0 {
		return 0, errRequestContentBinding
	}
	return now, nil
}

// ClaimRequestReviewTx takes the claim inside the caller's primary-database
// transaction, so the claim and the caller's own rows commit or roll back
// together.
//
// The row distinguishes two things that must never be conflated:
//   - the committed position (TurnSeq/Turn/MessageIndex/MessageHash), written
//     only by AdvanceRequestReviewTx;
//   - the current lease (ClaimToken/ClaimUntil/OperationID), written by a claim.
//
// A first claim therefore inserts a cursor at sequence zero with an empty token,
// and then claims the lease. Claiming never moves the committed position, so a
// released or expired first claim can be retaken for the same target, and the
// stored-position guard compares against what was actually reviewed rather than
// against an in-flight target.
func ClaimRequestReviewTx(tx *gorm.DB, claim RequestReviewClaim) (RequestReviewLease, bool, error) {
	if tx == nil || claim.SessionID == "" || claim.Consumer == "" || claim.UserID <= 0 || claim.TokenID < 0 ||
		len(claim.SessionID) > requestSessionMaxIDBytes || len(claim.Consumer) > requestSessionMaxIDBytes ||
		claim.TurnSeq <= 0 || claim.Turn <= 0 || claim.MessageIndex < 0 || claim.FromTurnSeq < 0 || claim.FromTurnSeq > claim.TurnSeq || len(claim.MessageHash) != sha256.Size*2 {
		return RequestReviewLease{}, false, errRequestContentBinding
	}
	if _, err := hex.DecodeString(claim.MessageHash); err != nil {
		return RequestReviewLease{}, false, errRequestContentBinding
	}
	now, err := requestContentDBTimeTx(tx)
	if err != nil {
		return RequestReviewLease{}, false, err
	}
	var session LogRequestSession
	err = tx.Where("session_id = ?", claim.SessionID).Take(&session).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return RequestReviewLease{}, false, nil
	}
	if err != nil {
		return RequestReviewLease{}, false, errRequestContentBinding
	}
	if session.SessionID != claim.SessionID || session.UserID != claim.UserID || session.TokenID != claim.TokenID {
		// A guessed session id in another tenant's scope is an ordinary miss. Do
		// not distinguish it from a session with no reviewable target.
		return RequestReviewLease{}, false, nil
	}
	if claim.TurnSeq > session.TurnSeq {
		return RequestReviewLease{}, false, nil
	}
	token := common.GetUUID()
	operationID := RequestReviewOperationID(claim.Consumer, claim.UserID, claim.TokenID, claim.SessionID,
		claim.FromTurnSeq, claim.TurnSeq, claim.MessageIndex)
	// A worker cannot seed a later committed position by declaring an arbitrary
	// FromTurnSeq in its first claim.
	if claim.FromTurnSeq != 0 {
		var existing LogRequestReviewCursor
		if err := tx.Where("session_id = ? AND consumer = ? AND user_id = ? AND token_id = ?",
			claim.SessionID, claim.Consumer, claim.UserID, claim.TokenID).Take(&existing).Error; err != nil {
			return RequestReviewLease{}, false, errRequestContentBinding
		}
	}
	row := LogRequestReviewCursor{
		SessionID: claim.SessionID, Consumer: claim.Consumer, UserID: claim.UserID, TokenID: claim.TokenID,
		OperationID: "", TurnSeq: 0, Turn: 0, MessageIndex: -1,
		ClaimToken: "", ClaimUntil: 0, UpdatedAt: now,
	}
	if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&row).Error; err != nil {
		return RequestReviewLease{}, false, errRequestContentBinding
	}
	result := tx.Model(&LogRequestReviewCursor{}).
		Where("session_id = ? AND consumer = ? AND user_id = ? AND token_id = ?", claim.SessionID, claim.Consumer, claim.UserID, claim.TokenID).
		Where("claim_token = '' OR claim_until <= ?", now).
		Where("turn_seq = ?", claim.FromTurnSeq).
		Where("turn_seq < ? OR (turn_seq = ? AND message_index < ?)", claim.TurnSeq, claim.TurnSeq, claim.MessageIndex).
		Updates(map[string]any{
			"user_id": claim.UserID, "token_id": claim.TokenID, "operation_id": operationID,
			"claim_token": token, "claim_until": now + requestReviewClaimTTL, "updated_at": now,
			"target_turn_seq": claim.TurnSeq, "target_turn": claim.Turn,
			"target_message_index": claim.MessageIndex, "target_message_hash": claim.MessageHash,
		})
	if result.Error != nil {
		return RequestReviewLease{}, false, errRequestContentBinding
	}
	if result.RowsAffected == 0 {
		return RequestReviewLease{}, false, nil
	}
	return RequestReviewLease{
		OperationID: operationID, SessionID: claim.SessionID, Consumer: claim.Consumer, Token: token,
		UserID: claim.UserID, TokenID: claim.TokenID, TurnSeq: claim.TurnSeq, Turn: claim.Turn,
		ExpiresAt:    now + requestReviewClaimTTL,
		MessageIndex: claim.MessageIndex, MessageHash: claim.MessageHash,
	}, true, nil
}

// ClaimRequestReview is ClaimRequestReviewTx in its own short transaction.
func ClaimRequestReview(ctx context.Context, claim RequestReviewClaim) (RequestReviewLease, bool, error) {
	if DB == nil {
		return RequestReviewLease{}, false, errRequestContentBinding
	}
	var lease RequestReviewLease
	var claimed bool
	err := DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var err error
		lease, claimed, err = ClaimRequestReviewTx(tx, claim)
		return err
	})
	if err != nil {
		return RequestReviewLease{}, false, errRequestContentBinding
	}
	return lease, claimed, nil
}

// RenewRequestReview extends a live claim. A token that has already expired
// cannot be renewed, so a stalled worker loses the turn instead of resurrecting
// it after another owner claimed it.
func RenewRequestReview(ctx context.Context, lease RequestReviewLease) (bool, error) {
	if DB == nil {
		return false, errRequestContentBinding
	}
	var renewed bool
	err := DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var err error
		renewed, err = RenewRequestReviewTx(tx, lease.Fence())
		return err
	})
	if err != nil {
		return false, errRequestContentBinding
	}
	return renewed, nil
}

// RenewRequestReviewTx extends a live claim inside the caller's transaction.
func RenewRequestReviewTx(tx *gorm.DB, fence RequestReviewFence) (bool, error) {
	if tx == nil || fence.SessionID == "" || fence.Consumer == "" || fence.Token == "" {
		return false, errRequestContentBinding
	}
	now, err := requestContentDBTimeTx(tx)
	if err != nil {
		return false, err
	}
	query := tx.Model(&LogRequestReviewCursor{}).
		Where("session_id = ? AND consumer = ? AND claim_token = ? AND claim_until > ?", fence.SessionID, fence.Consumer, fence.Token, now).
		Where("user_id = ? AND token_id = ? AND operation_id = ?", fence.UserID, fence.TokenID, fence.OperationID).
		Where("target_turn_seq = ? AND target_turn = ? AND target_message_index = ? AND target_message_hash = ?",
			fence.TurnSeq, fence.Turn, fence.MessageIndex, fence.MessageHash)
	result := query.Updates(map[string]any{"claim_until": now + requestReviewClaimTTL, "updated_at": now})
	if result.Error != nil {
		return false, errRequestContentBinding
	}
	if result.RowsAffected > 0 {
		return true, nil
	}
	// MySQL reports changed rows, so a second renewal in the same database
	// second can match the live grant without changing either timestamp.
	var matched int64
	if err := tx.Model(&LogRequestReviewCursor{}).
		Where("session_id = ? AND consumer = ? AND claim_token = ? AND claim_until > ?", fence.SessionID, fence.Consumer, fence.Token, now).
		Where("user_id = ? AND token_id = ? AND operation_id = ?", fence.UserID, fence.TokenID, fence.OperationID).
		Where("target_turn_seq = ? AND target_turn = ? AND target_message_index = ? AND target_message_hash = ?",
			fence.TurnSeq, fence.Turn, fence.MessageIndex, fence.MessageHash).Count(&matched).Error; err != nil {
		return false, errRequestContentBinding
	}
	return matched == 1, nil
}

// AdvanceRequestReview commits the reviewed position in its own short
// transaction. It requires the same unexpired claim token, so a worker that lost
// its claim writes nothing: no cursor movement, no score, no ban.
func AdvanceRequestReview(ctx context.Context, lease RequestReviewLease, next RequestReviewPosition) (bool, error) {
	if DB == nil {
		return false, errRequestContentBinding
	}
	var advanced bool
	err := DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var err error
		advanced, err = AdvanceRequestReviewTx(tx, lease.Fence(), next)
		return err
	})
	if err != nil {
		return false, errRequestContentBinding
	}
	return advanced, nil
}

// AdvanceRequestReviewTx commits the reviewed position inside the caller's
// primary-database transaction. p15 calls it with the same tx that enqueues the
// durable audit result, so the result and the cursor commit or roll back
// together and a lost claim cannot leave a result without progress (or the
// reverse).
func AdvanceRequestReviewTx(tx *gorm.DB, fence RequestReviewFence, next RequestReviewPosition) (bool, error) {
	if tx == nil || fence.SessionID == "" || fence.Consumer == "" || fence.Token == "" {
		return false, errRequestContentBinding
	}
	if next.TurnSeq != fence.TurnSeq || next.Turn != fence.Turn || next.MessageIndex != fence.MessageIndex || next.MessageHash != fence.MessageHash {
		return false, errRequestContentBinding
	}
	now, err := requestContentDBTimeTx(tx)
	if err != nil {
		return false, err
	}
	result := tx.Model(&LogRequestReviewCursor{}).
		Where("session_id = ? AND consumer = ? AND claim_token = ? AND claim_until > ?", fence.SessionID, fence.Consumer, fence.Token, now).
		Where("user_id = ? AND token_id = ? AND operation_id = ?", fence.UserID, fence.TokenID, fence.OperationID).
		Where("target_turn_seq = ? AND target_turn = ? AND target_message_index = ? AND target_message_hash = ?",
			fence.TurnSeq, fence.Turn, fence.MessageIndex, fence.MessageHash).
		Updates(map[string]any{
			"turn_seq": next.TurnSeq, "turn": next.Turn, "message_index": next.MessageIndex,
			"message_hash": next.MessageHash, "claim_token": "", "claim_until": 0,
			"target_turn_seq": 0, "target_turn": 0, "target_message_index": -1, "target_message_hash": "", "updated_at": now,
		})
	if result.Error != nil {
		return false, errRequestContentBinding
	}
	return result.RowsAffected > 0, nil
}

// ReleaseRequestReview gives a claim back without advancing, for a review that
// could not complete. The turn stays available to the next worker.
func ReleaseRequestReview(ctx context.Context, lease RequestReviewLease) error {
	if DB == nil || lease.SessionID == "" || lease.Consumer == "" || lease.Token == "" {
		return nil
	}
	fence := lease.Fence()
	return DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		now, err := requestContentDBTimeTx(tx)
		if err != nil {
			return err
		}
		return tx.Model(&LogRequestReviewCursor{}).
			Where("session_id = ? AND consumer = ? AND claim_token = ? AND claim_until > ?", fence.SessionID, fence.Consumer, fence.Token, now).
			Where("user_id = ? AND token_id = ? AND operation_id = ?", fence.UserID, fence.TokenID, fence.OperationID).
			Where("target_turn_seq = ? AND target_turn = ? AND target_message_index = ? AND target_message_hash = ?",
				fence.TurnSeq, fence.Turn, fence.MessageIndex, fence.MessageHash).
			Updates(map[string]any{"claim_token": "", "claim_until": 0, "operation_id": "",
				"target_turn_seq": 0, "target_turn": 0, "target_message_index": -1, "target_message_hash": ""}).Error
	})
}

// GetRequestReviewCursor returns the stored position and operation id for one
// (session, consumer). Callers compare OperationID with their pending operation
// before claiming, so a completed operation is never reviewed again.
func GetRequestReviewCursor(ctx context.Context, sessionID, consumer string) (*LogRequestReviewCursor, error) {
	if DB == nil || sessionID == "" || consumer == "" {
		return nil, gorm.ErrRecordNotFound
	}
	var row LogRequestReviewCursor
	if err := DB.WithContext(ctx).Where("session_id = ? AND consumer = ?", sessionID, consumer).Take(&row).Error; err != nil {
		return nil, err
	}
	return &row, nil
}

// GetScopedRequestReviewCursor reads a cursor only after proving the requested
// user/token scope matches the binding the session was created with. A caller
// therefore cannot read another tenant's progress by guessing a session id, and
// token_id 0 is an exact scope (the Playground/tokenless path), not a wildcard.
// A missing or non-positive userID is rejected; the only accepted wildcard is
// an explicitly authorized manager scope resolved from a surviving log row.
func GetScopedRequestReviewCursor(ctx context.Context, sessionID, consumer string, userID, tokenID int) (*LogRequestReviewCursor, error) {
	if DB == nil || sessionID == "" || consumer == "" || userID <= 0 || tokenID < 0 {
		return nil, gorm.ErrRecordNotFound
	}
	var row LogRequestReviewCursor
	if err := DB.WithContext(ctx).Where("session_id = ? AND consumer = ? AND user_id = ? AND token_id = ?",
		sessionID, consumer, userID, tokenID).Take(&row).Error; err != nil {
		return nil, err
	}
	if row.UserID != userID || row.TokenID != tokenID {
		return nil, gorm.ErrRecordNotFound
	}
	return &row, nil
}

// RequestSessionScope is the verified tenant of a session, resolved from the
// stored binding rather than from a query parameter.
type RequestSessionScope struct {
	SessionID string
	UserID    int
	TokenID   int
}

// GetRequestSessionScope resolves the tenant a session was created with. A
// manager path uses it to derive the target user/token from the session's own
// rows before applying the existing LogRead scope semantics.
func GetRequestSessionScope(ctx context.Context, sessionID string) (RequestSessionScope, bool, error) {
	if DB == nil || LOG_DB == nil || sessionID == "" {
		return RequestSessionScope{}, false, errRequestContentBinding
	}
	var session LogRequestSession
	if err := DB.WithContext(ctx).Select("session_id", "user_id", "token_id").
		Where("session_id = ?", sessionID).Take(&session).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return RequestSessionScope{}, false, nil
		}
		return RequestSessionScope{}, false, errRequestContentBinding
	}
	if session.SessionID != sessionID || session.UserID <= 0 || session.TokenID < 0 {
		return RequestSessionScope{}, false, nil
	}
	var manifests []LogRequestManifest
	if err := requestContentStore(LOG_DB, ctx).Where("session_id = ? AND user_id = ? AND token_id = ?", sessionID, session.UserID, session.TokenID).
		Order("turn_seq desc").Limit(100).Find(&manifests).Error; err != nil {
		return RequestSessionScope{}, false, errRequestContentBinding
	}
	for _, manifest := range manifests {
		if manifest.SessionID != sessionID || manifest.UserID != session.UserID || manifest.TokenID != session.TokenID {
			continue
		}
		detail, err := getAuthorizedRequestContentRun(ctx, manifest.Ref)
		if err == nil && detail.SessionID == sessionID && detail.UserID == session.UserID && detail.TokenID == session.TokenID {
			return RequestSessionScope{SessionID: sessionID, UserID: session.UserID, TokenID: session.TokenID}, true, nil
		}
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return RequestSessionScope{}, false, errRequestContentBinding
		}
	}
	return RequestSessionScope{}, false, nil
}

// linkRequestResponseID records the response id of one captured request against
// the session and turn its manifest already holds. The manifest row is the
// authority: the session and turn are copied from it, never recomputed, so a
// late or retried bind cannot move a response to a different turn.
//
// The insert is idempotent on (response_id, user_id, token_id), because the same
// response can legitimately be bound again after a retry.
func linkRequestResponseID(ctx context.Context, manifest *LogRequestManifest, responseID string) error {
	if DB == nil || manifest == nil || manifest.Ref == "" || manifest.SessionID == "" || manifest.TurnSeq <= 0 {
		return errRequestContentBinding
	}
	responseID, ok := validRequestSessionExplicit(responseID)
	if !ok {
		return errRequestContentBinding
	}
	reference := LogRequestResponseRef{
		ResponseID: responseID, UserID: manifest.UserID, TokenID: manifest.TokenID,
		SessionID: manifest.SessionID, TurnSeq: manifest.TurnSeq, Turn: manifest.Turn,
		Ref: manifest.Ref, RequestID: manifest.RequestID, CreatedAt: common.GetTimestamp(),
	}
	return DB.WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).Create(&reference).Error
}

var (
	errRequestContentNotClaimed = errors.New("request content review position is already claimed")
	errRequestContentBinding    = errors.New("request content binding is unavailable")
)
