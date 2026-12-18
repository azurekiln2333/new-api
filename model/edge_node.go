package model

import (
	"errors"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Edge-node entity names for the snapshot sync cursor.
const (
	EdgeNodeEntityToken   = "token"
	EdgeNodeEntityUser    = "user"
	EdgeNodeEntityChannel = "channel"
)

var (
	ErrEdgeNodeInstanceBlocked  = errors.New("edge node instance is disabled")
	ErrEdgeNodeInstanceMissing  = errors.New("edge node instance is not listed")
	ErrEdgeNodeIngestInvalid    = errors.New("edge node ingest record is invalid")
	ErrEdgeNodeRemoveNotAllowed = errors.New("edge node instance can only be removed when disabled or offline")
)

// EdgeNodeSyncState is the monotonically advancing cursor of one node's
// snapshot. Every published change to that node's entity rows carries the next
// revision, so a worker that sends back the revision it applied receives only
// rows with a later revision.
type EdgeNodeSyncState struct {
	NodeName  string `json:"node_name" gorm:"type:varchar(128);primaryKey"`
	Revision  int64  `json:"revision" gorm:"type:bigint;not null;default:0"`
	UpdatedAt int64  `json:"updated_at" gorm:"bigint;not null;default:0"`
}

// EdgeNodeSyncItem is the content hash last published to one node for one
// entity row. A row whose current hash differs is re-published on the next
// sync; a stored row that no longer exists is published as a deletion.
type EdgeNodeSyncItem struct {
	NodeName string `gorm:"type:varchar(128);primaryKey"`
	Entity   string `gorm:"type:varchar(16);primaryKey"`
	ItemID   string `gorm:"type:varchar(64);primaryKey"`
	Hash     string `gorm:"type:varchar(64);not null;default:''"`
	Revision int64  `gorm:"type:bigint;not null;default:0"`
}

func (EdgeNodeSyncItem) TableName() string { return "edge_node_sync_items" }

// EdgeNodeIngestRecord is the idempotency ledger of edge usage records. The
// request_id is the primary key: a replayed batch (for example after a link
// outage or a connection reset whose reply was lost) inserts nothing for a row
// that already exists, so a charge is applied exactly once.
type EdgeNodeIngestRecord struct {
	RequestId string `gorm:"type:varchar(64);primaryKey"`
	NodeName  string `gorm:"type:varchar(128);index"`
	UserId    int
	TokenId   int
	Quota     int
	AppliedAt int64 `gorm:"type:bigint;not null;default:0"`
}

func (EdgeNodeIngestRecord) TableName() string { return "edge_node_ingest_records" }

// ReadSystemInstanceDisabled reports whether the named instance exists and is
// disabled. A missing instance is reported as not listed.
func ReadSystemInstanceDisabled(nodeName string) (exists bool, disabled bool, err error) {
	var instance SystemInstance
	err = DB.Select("node_name", "disabled").Where("node_name = ?", nodeName).Take(&instance).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return false, false, nil
	}
	if err != nil {
		return false, false, err
	}
	return true, instance.Disabled, nil
}

// SetSystemInstanceDisabled blocks or restores every edge-node call under the
// instance name. Disabling is immediate: the next node API call reads this row.
func SetSystemInstanceDisabled(nodeName string, disabled bool) (bool, error) {
	nodeName = strings.TrimSpace(nodeName)
	if nodeName == "" {
		return false, ErrEdgeNodeInstanceMissing
	}
	result := DB.Model(&SystemInstance{}).Where("node_name = ?", nodeName).Update("disabled", disabled)
	if result.Error != nil {
		return false, result.Error
	}
	return result.RowsAffected > 0, nil
}

// CanRemoveSystemInstance reports whether an instance entry may be deleted:
// only a disabled or offline (stale) entry can be removed. A live, enabled
// entry is still reporting and must be disabled first.
func CanRemoveSystemInstance(instance *SystemInstance, now int64) bool {
	if instance == nil {
		return false
	}
	return instance.Disabled || now-instance.LastSeenAt > SystemInstanceStaleAfterSeconds
}

// EnsureEdgeNodeSyncState returns the node's cursor row, creating it at
// revision 0 on first use.
func EnsureEdgeNodeSyncState(nodeName string) (*EdgeNodeSyncState, error) {
	return EnsureEdgeNodeSyncStateTx(DB, nodeName)
}

// EnsureEdgeNodeSyncStateTx is EnsureEdgeNodeSyncState inside the caller's
// transaction (a single-connection database would deadlock otherwise).
func EnsureEdgeNodeSyncStateTx(tx *gorm.DB, nodeName string) (*EdgeNodeSyncState, error) {
	row := &EdgeNodeSyncState{NodeName: nodeName}
	if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(row).Error; err != nil {
		return nil, err
	}
	var state EdgeNodeSyncState
	if err := tx.Where("node_name = ?", nodeName).Take(&state).Error; err != nil {
		return nil, err
	}
	return &state, nil
}

// AdvanceEdgeNodeSyncRevision increments and persists the node's cursor inside
// the caller's transaction and returns the new revision.
func AdvanceEdgeNodeSyncRevision(tx *gorm.DB, nodeName string) (int64, error) {
	if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&EdgeNodeSyncState{NodeName: nodeName}).Error; err != nil {
		return 0, err
	}
	if err := lockForUpdate(tx).Model(&EdgeNodeSyncState{}).Where("node_name = ?", nodeName).
		Updates(map[string]any{"revision": gorm.Expr("revision + 1"), "updated_at": common.GetTimestamp()}).Error; err != nil {
		return 0, err
	}
	var state EdgeNodeSyncState
	if err := tx.Where("node_name = ?", nodeName).Take(&state).Error; err != nil {
		return 0, err
	}
	return state.Revision, nil
}

// ListEdgeNodeSyncItems returns the stored hashes for one node and entity.
func ListEdgeNodeSyncItems(tx *gorm.DB, nodeName, entity string) (map[string]EdgeNodeSyncItem, error) {
	var rows []EdgeNodeSyncItem
	if err := tx.Where("node_name = ? AND entity = ?", nodeName, entity).Find(&rows).Error; err != nil {
		return nil, err
	}
	items := make(map[string]EdgeNodeSyncItem, len(rows))
	for _, row := range rows {
		items[row.ItemID] = row
	}
	return items, nil
}

// UpsertEdgeNodeSyncItem records the published hash and revision for one row.
func UpsertEdgeNodeSyncItem(tx *gorm.DB, item EdgeNodeSyncItem) error {
	return tx.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "node_name"}, {Name: "entity"}, {Name: "item_id"}},
		DoUpdates: clause.AssignmentColumns([]string{"hash", "revision"}),
	}).Create(&item).Error
}

// DeleteEdgeNodeSyncItem forgets a row that no longer exists in the source.
func DeleteEdgeNodeSyncItem(tx *gorm.DB, nodeName, entity, itemID string) error {
	return tx.Where("node_name = ? AND entity = ? AND item_id = ?", nodeName, entity, itemID).Delete(&EdgeNodeSyncItem{}).Error
}

// EdgeNodeUsageInput is one settled usage record replayed by a worker. The
// RequestId is the idempotency key: the same request_id applied twice charges
// once.
type EdgeNodeUsageInput struct {
	RequestId        string
	NodeName         string
	UserId           int
	TokenId          int
	Quota            int
	Username         string
	TokenName        string
	ModelName        string
	ChannelId        int
	PromptTokens     int
	CompletionTokens int
	UseTimeSeconds   int
	IsStream         bool
	Group            string
	Content          string
	Other            string
}

// ApplyEdgeNodeUsage applies one usage record exactly once inside one
// transaction: it inserts the request_id ledger row first (the unique primary
// key rejects a replay), then charges the user wallet and the token quota,
// updates the user's used quota/request count, and writes the consume log. A
// replay returns duplicate=true and changes nothing.
//
// The wallet/token updates here use the same explicit SQL expressions as the
// in-process settlement so all three databases behave identically; batch-update
// queues and Redis token caches are deliberately bypassed so the charge is
// durable before the worker's replay is acknowledged.
func ApplyEdgeNodeUsage(input EdgeNodeUsageInput) (duplicate bool, err error) {
	if input.RequestId == "" || input.NodeName == "" || input.UserId <= 0 || input.Quota < 0 {
		return false, ErrEdgeNodeIngestInvalid
	}
	err = DB.Transaction(func(tx *gorm.DB) error {
		record := EdgeNodeIngestRecord{
			RequestId: input.RequestId, NodeName: input.NodeName, UserId: input.UserId,
			TokenId: input.TokenId, Quota: input.Quota, AppliedAt: common.GetTimestamp(),
		}
		inserted := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&record)
		if inserted.Error != nil {
			return inserted.Error
		}
		if inserted.RowsAffected == 0 {
			duplicate = true
			return nil
		}
		if input.Quota > 0 {
			if err := tx.Model(&User{}).Where("id = ?", input.UserId).Updates(map[string]any{
				"quota":         gorm.Expr("quota - ?", input.Quota),
				"used_quota":    gorm.Expr("used_quota + ?", input.Quota),
				"request_count": gorm.Expr("request_count + 1"),
			}).Error; err != nil {
				return err
			}
		} else {
			if err := tx.Model(&User{}).Where("id = ?", input.UserId).Updates(map[string]any{
				"used_quota":    gorm.Expr("used_quota + ?", input.Quota),
				"request_count": gorm.Expr("request_count + 1"),
			}).Error; err != nil {
				return err
			}
		}
		if input.TokenId > 0 {
			if err := tx.Model(&Token{}).Where("id = ?", input.TokenId).Updates(map[string]any{
				"remain_quota":  gorm.Expr("remain_quota - ?", input.Quota),
				"used_quota":    gorm.Expr("used_quota + ?", input.Quota),
				"accessed_time": common.GetTimestamp(),
			}).Error; err != nil {
				return err
			}
		}
		if !common.LogConsumeEnabled {
			return nil
		}
		now := common.GetTimestamp()
		log := &Log{
			UserId: input.UserId, Username: input.Username, CreatedAt: now, Type: LogTypeConsume,
			Content: input.Content, PromptTokens: input.PromptTokens, CompletionTokens: input.CompletionTokens,
			TokenName: input.TokenName, ModelName: input.ModelName, Quota: input.Quota,
			ChannelId: input.ChannelId, TokenId: input.TokenId, UseTime: input.UseTimeSeconds,
			IsStream: input.IsStream, Group: input.Group, RequestId: input.RequestId, Other: input.Other,
		}
		ensureLogRequestId(log)
		return tx.Create(log).Error
	})
	return duplicate, err
}

// EdgeNodeIngestRecordExists reports whether request_id was already applied.
func EdgeNodeIngestRecordExists(requestID string) (bool, error) {
	var count int64
	if err := DB.Model(&EdgeNodeIngestRecord{}).Where("request_id = ?", requestID).Count(&count).Error; err != nil {
		return false, err
	}
	return count > 0, nil
}
