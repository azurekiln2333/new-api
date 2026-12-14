package model

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/logger"
)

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

// SaveInterceptions commits the original request, searchable decisions and
// chain delivery obligations together. No body, headers or findings are sent
// to the outbox or SQL logger, even on a driver error.
func SaveInterceptions(ctx context.Context, row *Log, entries []InterceptionEntry, evidence AuditEvidence) error {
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
			if i == 0 {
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
	return SaveInterceptions(ctx, row, entries, snapshot)
}

func BackfillInterceptions(ctx context.Context) error {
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
