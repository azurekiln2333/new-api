package model

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/logger"
)

// interceptionWriteTimeout bounds one independent evidence-retention write.
const interceptionWriteTimeout = 5 * time.Second

// AuditEvidence is an independent primary-store snapshot. List queries never
// load this body. The JSON wire representation of []byte preserves every byte.
type AuditEvidence struct {
	RequestID     string            `json:"request_id" gorm:"size:64;primaryKey"`
	UserID        int               `json:"user_id"`
	Username      string            `json:"username"`
	TokenID       int               `json:"token_id"`
	TokenName     string            `json:"token_name"`
	IP            string            `json:"ip"`
	ModelName     string            `json:"model_name"`
	ChannelID     int               `json:"channel_id"`
	CreatedAt     int64             `json:"created_at" gorm:"autoCreateTime:false"`
	Method        string            `json:"method"`
	Route         string            `json:"route"`
	Headers       map[string]string `json:"headers" gorm:"serializer:json;type:text"`
	Reason        string            `json:"reason"`
	SHA256        string            `json:"sha256" gorm:"size:64"`
	Body          []byte            `json:"body_base64"`
	BodyAvailable bool              `json:"body_available"`
}

// A completed migration is a permanent fence. A subsequent startup must not
// consult the usage store or restore evidence removed by a root operator.
type InterceptionMigration struct {
	Version int `gorm:"primaryKey;autoIncrement:false"`
}

func MigrateInterceptionStore() error {
	return DB.AutoMigrate(&AuditEvidence{}, &InterceptionRecord{}, &InterceptionCategory{}, &InterceptionMigration{})
}

func GetAuditEvidence(ctx context.Context, requestID string, role int) (*AuditEvidence, error) {
	if role != common.RoleRootUser {
		return nil, ErrSecurityAuditRawForbidden
	}
	var result AuditEvidence
	err := DB.WithContext(ctx).Where("request_id = ?", requestID).Take(&result).Error
	if errors.Is(err, gorm.ErrRecordNotFound) || (err == nil && result.RequestID != requestID) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if result.BodyAvailable && result.SHA256 != fmt.Sprintf("%x", sha256.Sum256(result.Body)) {
		return nil, errors.New("audit evidence digest mismatch")
	}
	if result.Headers == nil {
		result.Headers = map[string]string{}
	}
	if result.Body == nil {
		result.Body = []byte{}
	}
	return &result, nil
}

// RetainInterceptionWithoutLog retains interception evidence and searchable
// records for a request whose ordinary usage log is disabled, so a refusal or
// observation still keeps its original bytes and decisions. The caller passes
// the relay request-plugin steps and routing metadata; nothing is written to
// the usage log store. It is a no-op when the steps hold no interception.
//
// The write uses its own bounded context rather than the request context: a
// client cancellation, a closed WebSocket or an aborted relay turn must not
// abort evidence retention for a decision already made.
func RetainInterceptionWithoutLog(c *gin.Context, logType int, modelName string, channelID int, steps any) {
	if c == nil || DB == nil || steps == nil {
		return
	}
	parent := context.Context(nil)
	if c.Request != nil {
		parent = c.Request.Context()
	}
	requestID := c.GetString(common.RequestIdKey)
	if requestID == "" {
		return
	}
	other := NewLogOther()
	other.SetAdmin("request_plugins", steps)
	row := &Log{
		UserId: c.GetInt("id"), Username: c.GetString("username"), CreatedAt: common.GetTimestamp(),
		Type: logType, ModelName: modelName, ChannelId: channelID, RequestId: requestID,
		TokenId: c.GetInt("token_id"), TokenName: c.GetString("token_name"), Group: c.GetString("group"),
		Ip: c.ClientIP(), Other: other.JSONString(),
	}
	ctx, cancel := interceptionWriteContext(parent)
	defer cancel()
	attemptInterceptionRetention(ctx, c, row, other)
}

// interceptionsAvailable reports whether the interception primary store has
// been migrated. It stays false on a fresh or legacy database until startup
// migrates the store, so callers keep the ordinary log path unchanged there.
func interceptionsAvailable() bool {
	return DB != nil && DB.Migrator().HasTable(&InterceptionRecord{})
}

// interceptionWriteContext bounds an evidence-retention write independently of
// the request's cancellation. The parent value (for example a detached
// WebSocket turn context) is kept; its cancellation and deadline are not.
func interceptionWriteContext(parent context.Context) (context.Context, context.CancelFunc) {
	if parent == nil {
		parent = context.Background()
	}
	return context.WithTimeout(context.WithoutCancel(parent), interceptionWriteTimeout)
}

// attemptInterceptionRetention stores the decision entries for one request
// log before it is written, so a refusal or block is in the primary store
// even on the first startup and independent of the usage store. It returns
// whether a completion snapshot must follow the log write. Storage failures
// are logged and never block the ordinary log.
func attemptInterceptionRetention(ctx context.Context, c *gin.Context, row *Log, other *LogOther) bool {
	if row == nil || row.RequestId == "" || DB == nil || !interceptionsAvailable() {
		return false
	}
	entries := interceptionEntriesOf(row)
	if len(entries) == 0 {
		return false
	}
	var evidence AuditEvidence
	if InterceptionEvidenceRequired(entries) {
		// The original bytes were captured at ingress before any plugin rewrite
		// and independent of usage-log switches or detail capture limits.
		if reader, size := common.EvidenceOriginal(row.RequestId); reader != nil && size > 0 {
			defer reader.Close()
			if body, err := io.ReadAll(io.LimitReader(reader, common.RequestContentMaxMaxBytes+1)); err == nil && len(body) > 0 && len(body) <= common.RequestContentMaxMaxBytes {
				evidence.Body, evidence.BodyAvailable = body, true
			}
		}
		if c != nil {
			if c.Request != nil {
				evidence.Method, evidence.Route = c.Request.Method, c.Request.URL.Path
			}
			evidence.Headers = map[string]string{}
		}
		if other != nil && evidence.Headers == nil {
			evidence.Headers = map[string]string{}
		}
	}
	ctx, cancel := interceptionWriteContext(ctx)
	defer cancel()
	if err := RetainInterceptions(ctx, row, evidence); err != nil {
		common.SysError(common.LogText("interception evidence retention failed: %s", err.Error()))
		return false
	}
	return true
}

// InterceptionEvidenceRequired reports whether a derived decision set holds
// any suspected violation or block that needs an independent retained copy.
// A plain rewrite (plugin_processed without findings or review) is only a
// searchable processing record, so its original bytes are not copied out of
// the usage store.
func InterceptionEvidenceRequired(entries []InterceptionEntry) bool {
	for i := range entries {
		if entries[i].Kind != InterceptionKindProcessed {
			return true
		}
	}
	return false
}

// RetainInterceptions derives the entries of one request and persists them as
// soon as the decision-time log is written, independent of the usage store.
// Plain rewrites (plugin_processed without findings or review) are searchable
// processing records only: they never create an evidence row holding original
// bytes. It is called on the real request-log path and by legacy backfill.
func RetainInterceptions(ctx context.Context, row *Log, evidence AuditEvidence) error {
	entries := interceptionEntriesOf(row)
	if len(entries) == 0 {
		return nil
	}
	if !InterceptionEvidenceRequired(entries) {
		// Record rows only; an evidence row for a plain rewrite is never
		// written, so cleared usage logs cannot be reconstructed from it.
		evidence = AuditEvidence{RequestID: ""}
		return saveInterceptions(ctx, row, entries, evidence, false)
	}
	return SaveInterceptions(ctx, row, entries, evidence)
}

// SaveInterceptions commits one evidence row together with its searchable
// decision records and chain delivery obligations.
func SaveInterceptions(ctx context.Context, row *Log, entries []InterceptionEntry, evidence AuditEvidence) error {
	return saveInterceptions(ctx, row, entries, evidence, true)
}

func saveInterceptions(ctx context.Context, row *Log, entries []InterceptionEntry, evidence AuditEvidence, withEvidence bool) error {
	if len(entries) == 0 {
		return nil
	}
	if row == nil || row.RequestId == "" || DB == nil {
		return ErrSecurityAuditFilterInvalid
	}
	evidence.RequestID = row.RequestId
	evidence.UserID, evidence.Username = row.UserId, row.Username
	evidence.TokenID, evidence.TokenName = row.TokenId, row.TokenName
	evidence.IP, evidence.ModelName, evidence.ChannelID = row.Ip, row.ModelName, row.ChannelId
	evidence.CreatedAt = row.CreatedAt
	if evidence.Reason == "" {
		evidence.Reason = entries[0].Kind
	}
	if evidence.BodyAvailable {
		evidence.SHA256 = fmt.Sprintf("%x", sha256.Sum256(evidence.Body))
	}
	snapshot, err := common.Marshal(row)
	if err != nil {
		return err
	}
	summary, err := interceptionLogSummary(row)
	if err != nil {
		return err
	}
	return DB.WithContext(ctx).Session(&gorm.Session{Logger: logger.Discard}).Transaction(func(tx *gorm.DB) error {
		for i, entry := range entries {
			key := sha256HexString(row.RequestId, "/", strconv.Itoa(row.Id), "/", entry.Instance, "/", entry.Stage, "/", strconv.Itoa(i))
			record := InterceptionRecord{SourceKey: key, InterceptionEntry: entry, UserID: row.UserId, TokenID: row.TokenId, TokenName: row.TokenName, IP: row.Ip, ChannelID: row.ChannelId}
			record.RequestSnapshot, record.Summary = LongText(snapshot), summary
			record.UserGroup, record.LogType = row.Group, row.Type
			if entry.Review != nil {
				review, err := common.Marshal(entry.Review)
				if err != nil {
					return err
				}
				record.ReviewSnapshot = LongText(review)
			}
			record.RequestID = row.RequestId
			record.CreatedAt = row.CreatedAt
			record.ModelName, record.Username = row.ModelName, row.Username
			inserted := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&record)
			if inserted.Error != nil {
				return inserted.Error
			}
			if inserted.RowsAffected == 0 {
				continue
			}
			for _, category := range entry.Categories {
				if err := tx.Create(&InterceptionCategory{RecordID: record.ID, Digest: sha256HexString(category)}).Error; err != nil {
					return err
				}
			}
			if i == 0 && withEvidence {
				if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&evidence).Error; err != nil {
					return err
				}
			}
			params, err := common.Marshal(map[string]any{"sha256": evidence.SHA256, "snapshot_sha256": sha256HexString(key, string(snapshot), string(record.ReviewSnapshot)), "kind": entry.Kind, "judgment": entry.Judgment, "released": entry.Released, "review_failure": entry.ReviewFailure, "review_truncated": entry.ReviewTruncated})
			if err != nil {
				return err
			}
			_, err = EnqueueAuditEventTx(tx, AuditEventDraft{EventId: common.GetUUID(), Category: AuditCategorySecurity, Action: "request.interception", ActorUserId: row.UserId, ActorUsername: row.Username, Ip: row.Ip, Method: evidence.Method, Route: evidence.Route, RequestId: row.RequestId, CreatedAt: row.CreatedAt, Success: true, Content: "Request intercepted", ParamsJson: string(params)})
			if err != nil {
				return err
			}
		}
		return nil
	})
}

// List pages use a small projection. Full diagnostics and selected review text
// are read only when a permitted viewer opens one item.
func interceptionLogSummary(row *Log) (LongText, error) {
	summary := *row
	summary.Other = "{}"
	summary.Content = ""
	encoded, err := common.Marshal(summary)
	return LongText(encoded), err
}

// CompleteInterceptionLog appends one immutable completion per request. The
// conditional update elects a single writer even when log delivery is retried.
func CompleteInterceptionLog(ctx context.Context, row *Log) error {
	if row == nil || row.RequestId == "" || DB == nil {
		return ErrSecurityAuditFilterInvalid
	}
	snapshot, err := common.Marshal(row)
	if err != nil {
		return err
	}
	summary, err := interceptionLogSummary(row)
	if err != nil {
		return err
	}
	return DB.WithContext(ctx).Session(&gorm.Session{Logger: logger.Discard}).Transaction(func(tx *gorm.DB) error {
		result := tx.Model(&InterceptionRecord{}).Where("request_id = ? AND user_id = ? AND completion_snapshot IS NULL", row.RequestId, row.UserId).Updates(map[string]any{
			"completion_snapshot": string(snapshot), "summary": summary, "log_type": row.Type, "channel_id": row.ChannelId,
		})
		if result.Error != nil || result.RowsAffected == 0 {
			return result.Error
		}
		params, err := common.Marshal(map[string]any{"snapshot_sha256": sha256HexString(string(snapshot)), "records": result.RowsAffected})
		if err != nil {
			return err
		}
		_, err = EnqueueAuditEventTx(tx, AuditEventDraft{EventId: common.GetUUID(), Category: AuditCategorySecurity, Action: "request.interception.completed", ActorUserId: row.UserId, ActorUsername: row.Username, RequestId: row.RequestId, Success: true, CreatedAt: common.GetTimestamp(), Content: "Interception log completed", ParamsJson: string(params)})
		return err
	})
}

func GetInterception(ctx context.Context, id int64, role int) (*InterceptionEntry, error) {
	if role < common.RoleAdminUser {
		return nil, ErrSecurityAuditRawForbidden
	}
	var record InterceptionRecord
	if err := DB.WithContext(ctx).Where("id = ?", id).Take(&record).Error; err != nil {
		return nil, err
	}
	var initial Log
	if err := common.UnmarshalJsonStr(string(record.RequestSnapshot), &initial); err != nil {
		return nil, err
	}
	if record.CompletionSnapshot != nil {
		var final Log
		if err := common.UnmarshalJsonStr(string(*record.CompletionSnapshot), &final); err != nil {
			return nil, err
		}
		if final.RequestId != initial.RequestId || final.UserId != initial.UserId {
			return nil, ErrSecurityAuditFilterInvalid
		}
		final.Username, final.TokenName, final.TokenId, final.Ip, final.Group, final.ModelName = initial.Username, initial.TokenName, initial.TokenId, initial.Ip, initial.Group, initial.ModelName
		other, err := mergeInterceptionMetadata(initial.Other, final.Other)
		if err != nil {
			return nil, err
		}
		final.Other = other
		initial = final
	}
	if role == common.RoleRootUser {
		FormatRootLogs([]*Log{&initial})
		if record.ReviewSnapshot != "" {
			if err := common.UnmarshalJsonStr(string(record.ReviewSnapshot), &record.Review); err != nil {
				return nil, err
			}
		}
	} else {
		FormatAdminLogs([]*Log{&initial})
	}
	record.Log = &initial
	return &record.InterceptionEntry, nil
}

// Keep the final attempt timeline and all plugin stages, falling back to the
// decision-time diagnostics when a failed request did not log them again.
func mergeInterceptionMetadata(initial, final string) (string, error) {
	if initial == "" {
		return final, nil
	}
	if final == "" {
		return initial, nil
	}
	var before, after map[string]json.RawMessage
	if err := common.UnmarshalJsonStr(initial, &before); err != nil {
		return "", err
	}
	if err := common.UnmarshalJsonStr(final, &after); err != nil {
		return "", err
	}
	if after == nil {
		return initial, nil
	}
	for key, value := range before {
		if _, ok := after[key]; !ok {
			after[key] = value
			continue
		}
		if key == logOtherAdminInfoKey {
			var admin map[string]json.RawMessage
			if err := common.Unmarshal(value, &admin); err != nil {
				return "", err
			}
			if err := common.Unmarshal(after[key], &admin); err != nil {
				return "", err
			}
			merged, err := common.Marshal(admin)
			if err != nil {
				return "", err
			}
			after[key] = merged
		}
	}
	encoded, err := common.Marshal(after)
	return string(encoded), err
}

func importInterceptionLog(ctx context.Context, row *Log) error {
	entries := interceptionEntriesOf(row)
	if len(entries) == 0 {
		return nil
	}
	var snapshot AuditEvidence
	if row.RequestId == "" {
		row.RequestId = sha256HexString("legacy/", strconv.Itoa(row.Id), "/", strconv.FormatInt(row.CreatedAt, 10), "/", strconv.Itoa(row.UserId), "/", row.Other)
	} else if LOG_DB.Migrator().HasTable(&LogRequestDetail{}) {
		var detail LogRequestDetail
		err := requestContentStore(LOG_DB, ctx).Select("ref, request_id, user_id").Where("request_id = ? AND user_id = ? AND storage_version >= 2", row.RequestId, row.UserId).Order("created_at DESC, ref DESC").Take(&detail).Error
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if err == nil && detail.RequestID == row.RequestId {
			var raw bytes.Buffer
			_, _, err = WriteLogRequestRaw(ctx, detail.Ref, &raw)
			if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
				return err
			}
			if err == nil {
				snapshot.Body, snapshot.BodyAvailable = raw.Bytes(), true
			}
		}
	}
	// Never label a legacy redacted projection as the original request.
	return RetainInterceptions(ctx, row, snapshot)
}

// DeleteAuditEvidence removes one retained evidence row through its own path:
// only a root operator may call it, the deletion is recorded as an audit event
// without the body, and the row is gone before the event commits so a failure
// leaves the evidence intact. The stored primary key is compared byte for
// byte in Go: a case-insensitive MySQL collation must never let "req-a" delete
// "req-A".
func DeleteAuditEvidence(ctx context.Context, requestID string, role int, draft AuditEventDraft) (bool, error) {
	if role != common.RoleRootUser {
		return false, ErrSecurityAuditRawForbidden
	}
	if requestID == "" || DB == nil {
		return false, ErrSecurityAuditFilterInvalid
	}
	deleted := false
	err := DB.WithContext(ctx).Session(&gorm.Session{Logger: logger.Discard}).Transaction(func(tx *gorm.DB) error {
		var rows []AuditEvidence
		if err := tx.Select("request_id").Where("request_id = ?", requestID).Find(&rows).Error; err != nil {
			return err
		}
		matched := ""
		for i := range rows {
			if rows[i].RequestID == requestID {
				matched = rows[i].RequestID
			}
		}
		if matched != "" {
			result := tx.Where("request_id = ?", matched).Delete(&AuditEvidence{})
			if result.Error != nil {
				return result.Error
			}
			deleted = result.RowsAffected > 0
		}
		draft.EventId = common.GetUUID()
		draft.RequestId = requestID
		draft.ParamsJson = `{"request_id":` + strconv.Quote(requestID) + `}`
		_, err := EnqueueAuditEventTx(tx, draft)
		return err
	})
	if err != nil {
		return false, err
	}
	return deleted, nil
}

// interceptionSchemaReady reports whether the primary database has the
// interception store schema. A caller that migrated only the log store (a
// separate log database, or a test fixture) must not query or write the
// primary store's interception tables.
func interceptionSchemaReady() bool {
	return DB != nil && DB.Migrator().HasTable(&InterceptionMigration{}) && DB.Migrator().HasTable(&InterceptionRecord{})
}

func BackfillInterceptions(ctx context.Context) error {
	if DB == nil || LOG_DB == nil {
		return nil
	}
	// The fence table belongs to the primary store. A caller that initialised
	// only the log store (a separate log database, or a test fixture that
	// migrated part of the primary schema) has no interception store to
	// backfill into until the primary schema is migrated.
	if !interceptionSchemaReady() {
		return nil
	}
	var done int64
	if err := DB.WithContext(ctx).Model(&InterceptionMigration{}).Where("version = ?", 1).Count(&done).Error; err != nil || done != 0 {
		return err
	}
	const batch = 128
	var lastID, offset int
	for {
		var rows []Log
		query := LOG_DB.WithContext(ctx).Model(&Log{}).Where("other LIKE ?", "%request_plugins%").Limit(batch)
		if common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
			// ClickHouse usage rows do not have auto-incrementing IDs.
			query = query.Order("created_at, request_id, user_id, other").Offset(offset)
		} else {
			query = query.Where("id > ?", lastID).Order("id")
		}
		if err := query.Find(&rows).Error; err != nil {
			return err
		}
		for i := range rows {
			if err := importInterceptionLog(ctx, &rows[i]); err != nil {
				return err
			}
		}
		if len(rows) < batch {
			break
		}
		lastID = rows[len(rows)-1].Id
		offset += len(rows)
	}
	return DB.WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).Create(&InterceptionMigration{Version: 1}).Error
}
