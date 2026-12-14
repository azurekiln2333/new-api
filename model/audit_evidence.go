package model

import (
	"bytes"
	"context"
	"crypto/sha256"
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
	return DB.WithContext(ctx).Session(&gorm.Session{Logger: logger.Discard}).Transaction(func(tx *gorm.DB) error {
		for i, entry := range entries {
			key := sha256HexString(row.RequestId, "/", strconv.Itoa(row.Id), "/", entry.Instance, "/", entry.Stage, "/", strconv.Itoa(i))
			record := InterceptionRecord{SourceKey: key, InterceptionEntry: entry, UserID: row.UserId, TokenID: row.TokenId, TokenName: row.TokenName, IP: row.Ip, ChannelID: row.ChannelId}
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
			params, err := common.Marshal(map[string]any{"sha256": evidence.SHA256, "kind": entry.Kind, "judgment": entry.Judgment, "released": entry.Released, "review_failure": entry.ReviewFailure, "review_truncated": entry.ReviewTruncated})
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
		query := LOG_DB.WithContext(ctx).Model(&Log{}).Select("id, request_id, created_at, user_id, username, token_id, token_name, ip, model_name, channel_id, other").Where("other LIKE ?", "%request_plugins%").Limit(batch)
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
