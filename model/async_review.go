package model

import (
	"context"
	"crypto/sha256"
	"database/sql/driver"
	"errors"
	"fmt"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/schema"
)

// Async review (C2/D5) durable findings.
//
// The reviewer verdict of a background session review is not a synchronous
// interception: the request already left the gateway long before the model
// answered, so there is no usage log the interception projection could read it
// from, and the source raw-request store is retention-managed (C6). A finding
// therefore copies its own evidence — the reviewed turn's request text/message
// identities and the verdict — into a primary-database table owned by the
// finding itself. Clearing or expiring the usage logs and the raw request store
// never changes a stored finding (R76 evidence independence).
//
// This table is the async review's own record; it is not a second audit store
// and not a second request-content store. It holds only the bytes of the turns
// a verdict actually flagged (and the reviewed excerpt the verdict was made on),
// never a copy of unflagged requests. Delivery to the audit chain is through the
// existing audit outbox in the same primary transaction that writes the row.
const (
	AsyncReviewVerdictViolates = "violates"
	AsyncReviewVerdictAllowed  = "allowed"
	AsyncReviewVerdictError    = "error"
)

// AsyncReviewFinding is one durable async review verdict for a reviewed session
// turn range. OperationID is the stable logical operation identity supplied by
// R10; ResultKey additionally binds the verdict content, so a replayed
// operation with a different verdict (a provider changed its answer) is stored
// once and the first committed verdict wins — retries and lease changes never
// write the same finding twice or flip a score.
type AsyncReviewFinding struct {
	ID           int64  `json:"id" gorm:"primaryKey;autoIncrement"`
	OperationID  string `json:"operation_id" gorm:"type:varchar(64);not null;uniqueIndex:idx_async_review_operation"`
	ResultKey    string `json:"result_key" gorm:"type:varchar(64);not null;uniqueIndex:idx_async_review_operation"`
	EventID      string `json:"event_id" gorm:"type:varchar(64);uniqueIndex:idx_async_review_event"`
	Consumer     string `json:"consumer" gorm:"type:varchar(191);not null"`
	Instance     string `json:"instance" gorm:"type:varchar(191);not null"`
	Name         string `json:"name" gorm:"type:varchar(191)"`
	Plugin       string `json:"plugin" gorm:"type:varchar(64);not null"`
	Stage        string `json:"stage" gorm:"type:varchar(32);not null"`
	Model        string `json:"model" gorm:"type:varchar(128)"`
	UserID       int    `json:"user_id" gorm:"not null;index:idx_async_review_user"`
	TokenID      int    `json:"token_id" gorm:"not null;default:0"`
	Username     string `json:"username" gorm:"type:varchar(191)"`
	TokenName    string `json:"token_name" gorm:"type:varchar(191)"`
	Group        string `json:"group" gorm:"type:varchar(191)"`
	SessionID    string `json:"session_id" gorm:"type:varchar(191);not null;index:idx_async_review_session"`
	RequestID    string `json:"request_id" gorm:"type:varchar(64);not null"`
	Kind         string `json:"kind" gorm:"type:varchar(40);not null;index:idx_async_review_kind"`
	Outcome      string `json:"outcome" gorm:"type:varchar(32);not null"`
	Verdict      string `json:"verdict" gorm:"type:varchar(24);not null"`
	Category     string `json:"category" gorm:"type:varchar(64)"`
	Failure      string `json:"failure" gorm:"type:varchar(64)"`
	Truncated    bool   `json:"truncated"`
	Reused       bool   `json:"reused"`
	FromTurnSeq  int64  `json:"from_turn_seq" gorm:"not null;default:0"`
	ToTurnSeq    int64  `json:"to_turn_seq" gorm:"not null;default:0"`
	FromTurn     int    `json:"from_turn" gorm:"not null;default:0"`
	ToTurn       int    `json:"to_turn" gorm:"not null;default:0"`
	MessageCount int    `json:"message_count"`
	Coverage     string `json:"coverage" gorm:"type:text"`
	// Evidence is the exact reviewed text the verdict was made on, plus the
	// reviewed turns' message identities. It is copied at decision time and
	// never re-read from a retention-managed store.
	Evidence       AsyncReviewEvidenceLog `json:"evidence"`
	EvidenceSHA256 string                 `json:"evidence_sha256" gorm:"type:varchar(64)"`
	CreatedAt      int64                  `json:"created_at" gorm:"index:idx_async_review_time"`
}

func (AsyncReviewFinding) TableName() string { return "async_review_findings" }

// AsyncReviewEvidenceLog stores the evidence JSON. Its size follows the bounded
// review text plus the copied bodies of the flagged turns; MySQL TEXT (64 KiB)
// cannot hold that, so MySQL maps it to LONGTEXT while every other relational
// dialect keeps TEXT. It marshals value and scan like a plain []byte so JSON
// and driver handling stay unchanged.
type AsyncReviewEvidenceLog []byte

func (e AsyncReviewEvidenceLog) GormDataType() string { return "text" }

func (e AsyncReviewEvidenceLog) GormDBDataType(db *gorm.DB, _ *schema.Field) string {
	if db != nil && db.Dialector.Name() == "mysql" {
		return "longtext"
	}
	return "text"
}

func (e AsyncReviewEvidenceLog) MarshalJSON() ([]byte, error) {
	if len(e) == 0 {
		return []byte("null"), nil
	}
	return []byte(e), nil
}

func (e AsyncReviewEvidenceLog) Value() (driver.Value, error) {
	if e == nil {
		return nil, nil
	}
	return []byte(e), nil
}

func (e *AsyncReviewEvidenceLog) Scan(value any) error {
	if e == nil {
		return errors.New("AsyncReviewEvidenceLog.Scan on a nil receiver")
	}
	switch typed := value.(type) {
	case nil:
		*e = nil
	case []byte:
		*e = append((*e)[:0], typed...)
	case string:
		*e = append((*e)[:0], typed...)
	default:
		return fmt.Errorf("AsyncReviewEvidenceLog cannot scan %T", value)
	}
	return nil
}

// AsyncReviewEvidence is the independent proof stored with one finding: the
// bounded review text the model judged, the reviewed turn/message identities
// (hashes from R10, never rebuilt here) and the raw request bodies of the
// reviewed turns the finding covers. Copying it at decision time is what makes
// the finding survive clearing both the usage logs and the raw request store.
type AsyncReviewEvidence struct {
	SessionID     string                       `json:"session_id"`
	UserID        int                          `json:"user_id"`
	TokenID       int                          `json:"token_id"`
	FromTurnSeq   int64                        `json:"from_turn_seq"`
	ToTurnSeq     int64                        `json:"to_turn_seq"`
	RequestID     string                       `json:"request_id"`
	ReviewText    string                       `json:"review_text"`
	Coverage      string                       `json:"coverage,omitempty"`
	Messages      []AsyncReviewEvidenceMessage `json:"messages,omitempty"`
	RequestBodies []AsyncReviewEvidenceBody    `json:"request_bodies,omitempty"`
}

// AsyncReviewEvidenceMessage is one reviewed message's R10 identity.
type AsyncReviewEvidenceMessage struct {
	TurnSeq     int64  `json:"turn_seq"`
	Index       int    `json:"index"`
	Role        string `json:"role"`
	RawSHA256   string `json:"raw_sha256,omitempty"`
	CanonSHA256 string `json:"canon_sha256,omitempty"`
	Bytes       int    `json:"bytes,omitempty"`
	Truncated   bool   `json:"truncated,omitempty"`
}

// AsyncReviewEvidenceBody is the reconstructed original request body of one
// reviewed turn, bound to its R10 ref and digest.
type AsyncReviewEvidenceBody struct {
	TurnSeq   int64  `json:"turn_seq"`
	Turn      int    `json:"turn,omitempty"`
	Ref       string `json:"ref"`
	RequestID string `json:"request_id"`
	Body      []byte `json:"body"`
	SHA256    string `json:"sha256"`
}

// MigrateAsyncReviewFindings creates the async review findings table. It is a
// primary-database table; the log database (which may be ClickHouse) never
// receives it, exactly like the other audit evidence stores. It is an idempotent
// guard for callers that start before the ordinary startup migration has run
// (the worker itself), so it never changes a released schema.
func MigrateAsyncReviewFindings() error {
	if DB == nil {
		return errors.New("async review store unavailable")
	}
	if !common.UsingMainDatabase(common.DatabaseTypeSQLite) &&
		!common.UsingMainDatabase(common.DatabaseTypeMySQL) &&
		!common.UsingMainDatabase(common.DatabaseTypePostgreSQL) {
		return errors.New("async review store requires a relational primary database")
	}
	return DB.AutoMigrate(&AsyncReviewFinding{})
}

// AsyncReviewFindingDraft is the value committed for one review operation.
type AsyncReviewFindingDraft struct {
	OperationID  string
	Consumer     string
	Instance     string
	Name         string
	Plugin       string
	Stage        string
	Model        string
	UserID       int
	TokenID      int
	Username     string
	TokenName    string
	Group        string
	SessionID    string
	RequestID    string
	Kind         string
	Outcome      string
	Verdict      string
	Category     string
	Failure      string
	Truncated    bool
	Reused       bool
	FromTurnSeq  int64
	ToTurnSeq    int64
	FromTurn     int
	ToTurn       int
	MessageCount int
	Coverage     string
	Evidence     AsyncReviewEvidence
	CreatedAt    int64
}

// AsyncReviewFindingKind maps a verdict to the interception category the C5
// list shows for a background review.
func AsyncReviewFindingKind(verdict, failure string) (kind, outcome string) {
	if failure != "" || verdict == AsyncReviewVerdictError {
		return InterceptionKindReviewError, InterceptionOutcomeError
	}
	if verdict == AsyncReviewVerdictViolates {
		return InterceptionKindAsyncFlagged, InterceptionOutcomeObserved
	}
	return "", ""
}

// AsyncReviewResultKey binds the logical operation to its verdict so a retried
// or re-dispatched operation stores exactly one finding and the first committed
// result wins. It is derived, never passed by a caller.
func AsyncReviewResultKey(operationID, verdict, category, failure, evidenceSHA256 string) string {
	return sha256HexString("async-review-result:v1\x00", operationID, "\x00", verdict, "\x00", category, "\x00", failure, "\x00", evidenceSHA256)
}

// AsyncReviewEventID is the stable audit-outbox event id of one finding. A
// retried operation derives the same id, so the unique outbox index keeps a
// lease change or retry from enqueueing a second audit obligation.
func AsyncReviewEventID(operationID, resultKey string) string {
	return sha256HexString("async-review-event:v1\x00", operationID, "\x00", resultKey)[:32]
}

// AsyncReviewFindingEventAction is the audit action of an async finding.
const AsyncReviewFindingEventAction = "request.async_review"

// SaveAsyncReviewFindingTx commits one durable finding inside the caller's
// primary transaction. It is the only writer: the review cursor advance, the
// finding row and its audit-outbox obligation commit or roll back together.
//
// A second commit of the same operation (a retry after a lease change, or a
// crash between dispatch and commit) inserts nothing: the unique operation key
// makes the first committed finding authoritative, and the function reports
// created=false so the caller must not score twice. A finding of the same
// operation with a different result key is also ignored once any finding
// exists for that operation; retries never flip a verdict.
func SaveAsyncReviewFindingTx(tx *gorm.DB, draft AsyncReviewFindingDraft) (created bool, eventID string, err error) {
	if tx == nil || draft.OperationID == "" || draft.SessionID == "" || draft.UserID <= 0 ||
		len(draft.OperationID) > 64 || len(draft.SessionID) > 191 || draft.Consumer == "" || len(draft.Consumer) > 191 {
		return false, "", errors.New("async review finding is incomplete")
	}
	if draft.Kind == "" {
		// Kind is derived from the verdict/failure; no caller can store an
		// unclassified row in the interception list.
		draft.Kind, draft.Outcome = AsyncReviewFindingKind(draft.Verdict, draft.Failure)
	}
	if draft.Kind == "" {
		return false, "", nil
	}
	evidence, err := common.Marshal(draft.Evidence)
	if err != nil {
		return false, "", err
	}
	evidenceSHA256 := fmt.Sprintf("%x", sha256.Sum256(evidence))
	resultKey := AsyncReviewResultKey(draft.OperationID, draft.Verdict, draft.Category, draft.Failure, evidenceSHA256)
	eventID = AsyncReviewEventID(draft.OperationID, resultKey)
	createdAt := draft.CreatedAt
	if createdAt <= 0 {
		createdAt = common.GetTimestamp()
	}
	row := AsyncReviewFinding{
		OperationID: draft.OperationID, ResultKey: resultKey, EventID: eventID,
		Consumer: draft.Consumer, Instance: draft.Instance, Name: draft.Name, Plugin: draft.Plugin, Stage: draft.Stage, Model: draft.Model,
		UserID: draft.UserID, TokenID: draft.TokenID, Username: draft.Username, TokenName: draft.TokenName, Group: draft.Group,
		SessionID: draft.SessionID, RequestID: draft.RequestID,
		Kind: draft.Kind, Outcome: draft.Outcome, Verdict: draft.Verdict, Category: draft.Category, Failure: draft.Failure,
		Truncated: draft.Truncated, Reused: draft.Reused,
		FromTurnSeq: draft.FromTurnSeq, ToTurnSeq: draft.ToTurnSeq, FromTurn: draft.FromTurn, ToTurn: draft.ToTurn,
		MessageCount: draft.MessageCount, Coverage: draft.Coverage,
		Evidence: AsyncReviewEvidenceLog(evidence), EvidenceSHA256: evidenceSHA256, CreatedAt: createdAt,
	}
	inserted := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&row)
	if inserted.Error != nil {
		return false, "", inserted.Error
	}
	if inserted.RowsAffected == 0 {
		return false, eventID, nil
	}
	params, err := common.Marshal(map[string]any{
		"operation_id": draft.OperationID, "source": "async_review", "session_id": draft.SessionID, "request_id": draft.RequestID,
		"turn_seq": draft.ToTurnSeq, "from_turn_seq": draft.FromTurnSeq, "verdict": draft.Verdict, "category": draft.Category,
		"failure": draft.Failure, "kind": draft.Kind, "evidence_sha256": evidenceSHA256,
	})
	if err != nil {
		return false, "", err
	}
	_, err = EnqueueAuditEventTx(tx, AuditEventDraft{
		EventId: eventID, Category: AuditCategorySecurity, Action: AsyncReviewFindingEventAction,
		ActorUserId: draft.UserID, ActorUsername: draft.Username, RequestId: draft.RequestID, CreatedAt: createdAt, Success: true,
		Content: "Async review finding", ParamsJson: string(params),
		Other: &AuditOther{Op: &AuditOperation{Action: AsyncReviewFindingEventAction, Params: map[string]any{
			"operation_id": draft.OperationID, "session_id": draft.SessionID, "verdict": draft.Verdict,
			"category": draft.Category, "kind": draft.Kind, "evidence_sha256": evidenceSHA256,
		}}},
	})
	if err != nil {
		return false, "", err
	}
	return true, eventID, nil
}

// SaveAsyncReviewFinding commits one finding in its own short primary
// transaction. Workers that also advance the R10 review cursor use
// SaveAsyncReviewFindingTx with AdvanceRequestReviewTx in one transaction so
// the cursor and the finding commit together.
func SaveAsyncReviewFinding(ctx context.Context, draft AsyncReviewFindingDraft) (bool, string, error) {
	if DB == nil {
		return false, "", errors.New("async review store unavailable")
	}
	var created bool
	var eventID string
	err := DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var err error
		created, eventID, err = SaveAsyncReviewFindingTx(tx, draft)
		return err
	})
	if err != nil {
		return false, "", err
	}
	return created, eventID, nil
}

// GetAsyncReviewFinding returns one stored finding with its evidence, verifying
// the evidence digest so a corrupt row is never presented as proof.
func GetAsyncReviewFinding(ctx context.Context, operationID string) (*AsyncReviewFinding, error) {
	if DB == nil || operationID == "" {
		return nil, gorm.ErrRecordNotFound
	}
	var row AsyncReviewFinding
	if err := DB.WithContext(ctx).Where("operation_id = ?", operationID).Order("id asc").Take(&row).Error; err != nil {
		return nil, err
	}
	if row.EvidenceSHA256 != fmt.Sprintf("%x", sha256.Sum256(row.Evidence)) {
		return nil, errors.New("async review evidence digest mismatch")
	}
	return &row, nil
}

// QueryAsyncReviewFindings lists stored findings (newest first) for the C5
// interception list. It reads only the finding's own columns and never joins a
// retention-managed store.
func QueryAsyncReviewFindings(ctx context.Context, viewerRole int, kind, category, sessionID, requestID string, userID int, startAt, endAt int64, page, pageSize int) ([]AsyncReviewFinding, int64, error) {
	if viewerRole < common.RoleAdminUser {
		return nil, 0, ErrSecurityAuditRawForbidden
	}
	if DB == nil {
		return nil, 0, ErrSecurityAuditQuery
	}
	if kind != "" && kind != InterceptionKindAsyncFlagged && kind != InterceptionKindReviewError {
		return nil, 0, ErrSecurityAuditFilterInvalid
	}
	if page <= 0 {
		page = 1
	}
	if pageSize <= 0 || pageSize > interceptionPageSizeMax {
		pageSize = 50
	}
	db := DB.WithContext(ctx).Model(&AsyncReviewFinding{})
	if kind != "" {
		db = db.Where("kind = ?", kind)
	}
	if category != "" {
		db = db.Where("category = ?", category)
	}
	if sessionID != "" {
		db = db.Where("session_id = ?", sessionID)
	}
	if requestID != "" {
		db = db.Where("request_id = ?", requestID)
	}
	if userID > 0 {
		db = db.Where("user_id = ?", userID)
	}
	if startAt > 0 {
		db = db.Where("created_at >= ?", startAt)
	}
	if endAt > 0 {
		db = db.Where("created_at <= ?", endAt)
	}
	var total int64
	if err := db.Session(&gorm.Session{}).Count(&total).Error; err != nil {
		return nil, 0, err
	}
	rows := make([]AsyncReviewFinding, 0, pageSize)
	if err := db.Omit("evidence").Order("created_at desc").Order("id desc").
		Limit(pageSize).Offset((page - 1) * pageSize).Find(&rows).Error; err != nil {
		return nil, 0, err
	}
	return rows, total, nil
}

// AsyncReviewFindingEvent is the audit-outbox event body a delivered finding
// carries, so the audit chain entry can be matched to its finding without
// re-reading the evidence.
type AsyncReviewFindingEvent struct {
	OperationID    string `json:"operation_id"`
	Kind           string `json:"kind"`
	Verdict        string `json:"verdict,omitempty"`
	Category       string `json:"category,omitempty"`
	SessionID      string `json:"session_id"`
	RequestID      string `json:"request_id"`
	EvidenceSHA256 string `json:"evidence_sha256"`
}

// ParseAsyncReviewFindingEvent decodes the outbox params of a finding event.
// The outbox stores an AuditOther envelope (format audit_other_v1) whose
// other.op.params carries the finding identity; a legacy/plain params object is
// accepted as well.
func ParseAsyncReviewFindingEvent(params string) (AsyncReviewFindingEvent, error) {
	var envelope auditOutboxMetadata
	if err := common.UnmarshalJsonStr(params, &envelope); err == nil && envelope.Other != nil && envelope.Other.Op != nil {
		raw, err := common.Marshal(envelope.Other.Op.Params)
		if err != nil {
			return AsyncReviewFindingEvent{}, err
		}
		var event AsyncReviewFindingEvent
		err = common.Unmarshal(raw, &event)
		return event, err
	}
	var event AsyncReviewFindingEvent
	err := common.UnmarshalJsonStr(params, &event)
	return event, err
}
