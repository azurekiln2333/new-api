package model

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/logger"
)

var ErrAccountMetadataNotFound = errors.New("Account metadata target was not found")

type CPAAccountMetadata struct {
	Id        int    `gorm:"primaryKey" json:"-"`
	SourceID  int    `gorm:"not null;uniqueIndex:idx_cpa_account_metadata_identity,priority:1;index" json:"source_id"`
	AuthIndex string `gorm:"type:varchar(128);not null" json:"auth_index"`
	// Hash the exact bytes so case-insensitive MySQL collations cannot merge
	// distinct auth indices. Identity remains (source_id, auth_index).
	AuthIndexHash string `gorm:"type:char(64);not null;uniqueIndex:idx_cpa_account_metadata_identity,priority:2" json:"-"`
	Pinned        bool   `gorm:"index" json:"pinned"`
	Hidden        bool   `gorm:"index" json:"hidden"`
	GroupName     string `gorm:"type:varchar(100);index" json:"group_name"`
	Tags          string `gorm:"type:text" json:"-"`
	CreatedAt     int64  `json:"created_at"`
	UpdatedAt     int64  `json:"updated_at"`
}

func (CPAAccountMetadata) TableName() string { return "cpa_account_metadata" }

type AccountMetadataIdentity struct {
	Kind      string `json:"kind"`
	AccountID int    `json:"account_id,omitempty"`
	SourceID  int    `json:"source_id,omitempty"`
	AuthIndex string `json:"auth_index,omitempty"`
}

type AccountMetadataPatch struct {
	Items     []AccountMetadataIdentity `json:"items"`
	Pinned    common.RawMessage         `json:"pinned"`
	Hidden    common.RawMessage         `json:"hidden"`
	GroupName common.RawMessage         `json:"group_name"`
	Tags      common.RawMessage         `json:"tags"`
}

type AccountMetadataValues struct {
	Pinned    bool     `json:"pinned"`
	Hidden    bool     `json:"hidden"`
	GroupName string   `json:"group_name"`
	Tags      []string `json:"tags"`
}

type normalizedAccountMetadataPatch struct {
	pinned    *bool
	hidden    *bool
	groupName *string
	tags      *[]string
}

func ParseAccountMetadataPatch(raw []byte) (AccountMetadataPatch, error) {
	patch := AccountMetadataPatch{}
	var fields map[string]common.RawMessage
	if common.Unmarshal(raw, &fields) != nil || fields == nil {
		return patch, ErrAccountInvalid
	}
	for key := range fields {
		if !slices.Contains([]string{"items", "pinned", "hidden", "group_name", "tags"}, key) {
			return AccountMetadataPatch{}, ErrAccountInvalid
		}
	}
	if common.GetJsonType(fields["items"]) != "array" || common.Unmarshal(fields["items"], &patch.Items) != nil || patch.Items == nil {
		return AccountMetadataPatch{}, ErrAccountInvalid
	}
	patch.Pinned, patch.Hidden = fields["pinned"], fields["hidden"]
	patch.GroupName, patch.Tags = fields["group_name"], fields["tags"]
	var rawItems []common.RawMessage
	if common.Unmarshal(fields["items"], &rawItems) != nil {
		return AccountMetadataPatch{}, ErrAccountInvalid
	}
	for index, encoded := range rawItems {
		var identityFields map[string]common.RawMessage
		if common.Unmarshal(encoded, &identityFields) != nil || identityFields == nil {
			return AccountMetadataPatch{}, ErrAccountInvalid
		}
		var kind string
		if common.GetJsonType(identityFields["kind"]) != "string" || common.Unmarshal(identityFields["kind"], &kind) != nil {
			return AccountMetadataPatch{}, ErrAccountInvalid
		}
		allowed := []string{"kind", "account_id"}
		if kind == "cpa" {
			allowed = []string{"kind", "source_id", "auth_index"}
		} else if kind != "local" {
			return AccountMetadataPatch{}, ErrAccountInvalid
		}
		if len(identityFields) != len(allowed) {
			return AccountMetadataPatch{}, ErrAccountInvalid
		}
		for key := range identityFields {
			if !slices.Contains(allowed, key) {
				return AccountMetadataPatch{}, ErrAccountInvalid
			}
		}
		identity := AccountMetadataIdentity{Kind: kind}
		if kind == "local" {
			if common.GetJsonType(identityFields["account_id"]) != "number" || common.Unmarshal(identityFields["account_id"], &identity.AccountID) != nil {
				return AccountMetadataPatch{}, ErrAccountInvalid
			}
		} else {
			if common.GetJsonType(identityFields["source_id"]) != "number" || common.Unmarshal(identityFields["source_id"], &identity.SourceID) != nil ||
				common.GetJsonType(identityFields["auth_index"]) != "string" || common.Unmarshal(identityFields["auth_index"], &identity.AuthIndex) != nil {
				return AccountMetadataPatch{}, ErrAccountInvalid
			}
		}
		patch.Items[index] = identity
	}
	if _, err := patch.normalize(); err != nil {
		return AccountMetadataPatch{}, err
	}
	return patch, nil
}

func (patch AccountMetadataPatch) normalize() (normalizedAccountMetadataPatch, error) {
	var result normalizedAccountMetadataPatch
	if len(patch.Items) == 0 || len(patch.Items) > 100 || patch.Pinned == nil && patch.Hidden == nil && patch.GroupName == nil && patch.Tags == nil {
		return result, ErrAccountInvalid
	}
	for _, identity := range patch.Items {
		switch identity.Kind {
		case "local":
			if identity.AccountID <= 0 || identity.SourceID != 0 || identity.AuthIndex != "" {
				return result, ErrAccountInvalid
			}
		case "cpa":
			if identity.AccountID != 0 || identity.SourceID <= 0 || identity.AuthIndex == "" || len(identity.AuthIndex) > 128 ||
				strings.ContainsAny(identity.AuthIndex, "/\\\x00\r\n") || !utf8.ValidString(identity.AuthIndex) {
				return result, ErrAccountInvalid
			}
		default:
			return result, ErrAccountInvalid
		}
	}
	identities := slices.Clone(patch.Items)
	slices.SortFunc(identities, func(left, right AccountMetadataIdentity) int {
		if left.Kind != right.Kind {
			return strings.Compare(left.Kind, right.Kind)
		}
		if left.Kind == "local" {
			return cmp.Compare(left.AccountID, right.AccountID)
		}
		if left.SourceID != right.SourceID {
			return cmp.Compare(left.SourceID, right.SourceID)
		}
		return strings.Compare(left.AuthIndex, right.AuthIndex)
	})
	for index := 1; index < len(identities); index++ {
		if identities[index] == identities[index-1] {
			return result, ErrAccountInvalid
		}
	}
	if patch.Pinned != nil {
		if common.GetJsonType(patch.Pinned) != "boolean" || common.Unmarshal(patch.Pinned, &result.pinned) != nil || result.pinned == nil {
			return normalizedAccountMetadataPatch{}, ErrAccountInvalid
		}
	}
	if patch.Hidden != nil {
		if common.GetJsonType(patch.Hidden) != "boolean" || common.Unmarshal(patch.Hidden, &result.hidden) != nil || result.hidden == nil {
			return normalizedAccountMetadataPatch{}, ErrAccountInvalid
		}
	}
	if patch.GroupName != nil {
		var name string
		if common.GetJsonType(patch.GroupName) != "string" || common.Unmarshal(patch.GroupName, &name) != nil || !utf8.ValidString(name) {
			return normalizedAccountMetadataPatch{}, ErrAccountInvalid
		}
		name = strings.TrimSpace(name)
		if utf8.RuneCountInString(name) > 100 || strings.ContainsRune(name, '\x00') {
			return normalizedAccountMetadataPatch{}, ErrAccountInvalid
		}
		result.groupName = &name
	}
	if patch.Tags != nil {
		var tags []string
		if common.GetJsonType(patch.Tags) != "array" || common.Unmarshal(patch.Tags, &tags) != nil || len(tags) > 20 {
			return normalizedAccountMetadataPatch{}, ErrAccountInvalid
		}
		seen := make(map[string]struct{}, len(tags))
		for index := range tags {
			tags[index] = strings.TrimSpace(tags[index])
			if tags[index] == "" || utf8.RuneCountInString(tags[index]) > 64 || !utf8.ValidString(tags[index]) || strings.ContainsRune(tags[index], '\x00') {
				return normalizedAccountMetadataPatch{}, ErrAccountInvalid
			}
			if _, exists := seen[tags[index]]; exists {
				return normalizedAccountMetadataPatch{}, ErrAccountInvalid
			}
			seen[tags[index]] = struct{}{}
		}
		result.tags = &tags
	}
	return result, nil
}

func (metadata *CPAAccountMetadata) Values() (AccountMetadataValues, error) {
	values := AccountMetadataValues{Pinned: metadata.Pinned, Hidden: metadata.Hidden, GroupName: metadata.GroupName, Tags: []string{}}
	if metadata.Tags == "" {
		return values, nil
	}
	if len(metadata.Tags) > 16<<10 || common.UnmarshalJsonStr(metadata.Tags, &values.Tags) != nil || values.Tags == nil {
		return AccountMetadataValues{}, ErrAccountStorage
	}
	return values, nil
}

func AccountMetadataTags(encoded string) ([]string, error) {
	if encoded == "" {
		return []string{}, nil
	}
	var tags []string
	if len(encoded) > 16<<10 || common.UnmarshalJsonStr(encoded, &tags) != nil || tags == nil {
		return nil, ErrAccountStorage
	}
	return tags, nil
}

func ListCPAAccountMetadata(ctx context.Context, sourceIDs []int, databases ...*gorm.DB) (map[AccountMetadataIdentity]AccountMetadataValues, error) {
	database := DB
	if len(databases) != 0 {
		database = databases[0]
	}
	if database == nil {
		return nil, ErrAccountStorage
	}
	query := database.WithContext(ctx).Session(&gorm.Session{Logger: logger.Discard}).Model(&CPAAccountMetadata{})
	if len(sourceIDs) != 0 {
		query = query.Where("source_id IN ?", sourceIDs)
	}
	var rows []CPAAccountMetadata
	if err := query.Find(&rows).Error; err != nil {
		return nil, ErrAccountStorage
	}
	result := make(map[AccountMetadataIdentity]AccountMetadataValues, len(rows))
	for index := range rows {
		values, err := rows[index].Values()
		if err != nil {
			return nil, err
		}
		result[AccountMetadataIdentity{Kind: "cpa", SourceID: rows[index].SourceID, AuthIndex: rows[index].AuthIndex}] = values
	}
	return result, nil
}

// PatchAccountMetadata applies only supplied display fields. CPA identities are
// preflighted through the guarded provider client before this short transaction.
// Locked local/source rows fence deletion and revision changes through commit;
// any supplied audit obligation is committed atomically with the metadata.
type AccountMetadataAuthorization struct {
	Identity AuthSessionIdentity
	Audit    AuditEventDraft
}

func PatchAccountMetadata(ctx context.Context, patch AccountMetadataPatch, availableCPA map[AccountMetadataIdentity]string, authorizations ...AccountMetadataAuthorization) (int, error) {
	normalized, err := patch.normalize()
	if err != nil {
		return 0, err
	}
	database := DB
	if database == nil {
		return 0, ErrAccountStorage
	}
	updated := 0
	err = database.WithContext(ctx).Session(&gorm.Session{Logger: logger.Discard}).Transaction(func(tx *gorm.DB) error {
		localIDs := make([]int, 0, len(patch.Items))
		sourceIDs := make([]int, 0, len(patch.Items))
		for _, identity := range patch.Items {
			if identity.Kind == "local" {
				localIDs = append(localIDs, identity.AccountID)
			} else {
				sourceIDs = append(sourceIDs, identity.SourceID)
			}
		}
		slices.Sort(localIDs)
		slices.Sort(sourceIDs)
		if tx.Dialector.Name() == "sqlite" {
			if len(localIDs) != 0 && tx.Model(&Account{}).Where("id IN ?", localIDs).UpdateColumn("updated_time", gorm.Expr("updated_time")).Error != nil {
				return ErrAccountStorage
			}
			if len(sourceIDs) != 0 && tx.Model(&CPASource{}).Where("id IN ?", sourceIDs).UpdateColumn("updated_time", gorm.Expr("updated_time")).Error != nil {
				return ErrAccountStorage
			}
		}
		if len(authorizations) != 0 {
			identity := authorizations[0].Identity
			if identity.UserID <= 0 || identity.SessionID == "" || strings.HasPrefix(identity.SessionID, AccessTokenSessionPrefix) || authorizations[0].Audit.EventId == "" {
				return ErrUserSessionInactive
			}
			if err := ValidateAuthSessionWithTx(tx, identity); err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) || errors.Is(err, ErrUserSessionInactive) {
					return ErrUserSessionInactive
				}
				return ErrAccountStorage
			}
			var actor User
			if err := tx.Select("id", "role").First(&actor, identity.UserID).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return ErrUserSessionInactive
				}
				return ErrAccountStorage
			}
			if actor.Role != common.RoleRootUser {
				return ErrUserSessionInactive
			}
		}
		if len(localIDs) != 0 {
			var rows []Account
			if err := lockForUpdate(tx).Select("id").Where("id IN ?", localIDs).Order("id").Find(&rows).Error; err != nil {
				return ErrAccountStorage
			}
			if len(rows) != len(localIDs) {
				return ErrAccountMetadataNotFound
			}
		}
		for _, sourceID := range slices.Compact(sourceIDs) {
			var source CPASource
			if err := lockForUpdate(tx).Select("id", "revision").First(&source, sourceID).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return ErrAccountMetadataNotFound
				}
				return ErrAccountStorage
			}
			for _, identity := range patch.Items {
				if identity.Kind != "cpa" || identity.SourceID != sourceID {
					continue
				}
				revision, ok := availableCPA[identity]
				if !ok || revision == "" {
					return ErrAccountMetadataNotFound
				}
				if revision != source.Revision {
					return ErrAccountConflict
				}
			}
		}

		updates := make(map[string]any, 4)
		if normalized.pinned != nil {
			updates["pinned"] = *normalized.pinned
		}
		if normalized.hidden != nil {
			updates["hidden"] = *normalized.hidden
		}
		if normalized.groupName != nil {
			updates["group_name"] = *normalized.groupName
		}
		if normalized.tags != nil {
			encoded, marshalErr := common.Marshal(*normalized.tags)
			if marshalErr != nil || len(encoded) > 16<<10 {
				return ErrAccountInvalid
			}
			updates["tags"] = string(encoded)
		}
		if len(localIDs) != 0 {
			updates["updated_time"] = time.Now().Unix()
			if err := tx.Model(&Account{}).Where("id IN ?", localIDs).Updates(updates).Error; err != nil {
				return ErrAccountStorage
			}
		}
		for _, identity := range patch.Items {
			if identity.Kind != "cpa" {
				continue
			}
			digest := sha256.Sum256([]byte(identity.AuthIndex))
			row := CPAAccountMetadata{SourceID: identity.SourceID, AuthIndex: identity.AuthIndex, AuthIndexHash: hex.EncodeToString(digest[:]), CreatedAt: time.Now().Unix(), UpdatedAt: time.Now().Unix()}
			metadataUpdates := make(map[string]any, 4)
			if normalized.pinned != nil {
				row.Pinned = *normalized.pinned
				metadataUpdates["pinned"] = *normalized.pinned
			}
			if normalized.hidden != nil {
				row.Hidden = *normalized.hidden
				metadataUpdates["hidden"] = *normalized.hidden
			}
			if normalized.groupName != nil {
				row.GroupName = *normalized.groupName
				metadataUpdates["group_name"] = *normalized.groupName
			}
			if normalized.tags != nil {
				encoded, marshalErr := common.Marshal(*normalized.tags)
				if marshalErr != nil || len(encoded) > 16<<10 {
					return ErrAccountInvalid
				}
				row.Tags = string(encoded)
				metadataUpdates["tags"] = string(encoded)
			}
			metadataUpdates["updated_at"] = row.UpdatedAt
			if err := tx.Clauses(clause.OnConflict{
				Columns:   []clause.Column{{Name: "source_id"}, {Name: "auth_index_hash"}},
				DoUpdates: clause.Assignments(metadataUpdates),
			}).Create(&row).Error; err != nil {
				return ErrAccountStorage
			}
		}
		if len(authorizations) != 0 {
			if _, err := EnqueueAuditEventTx(tx, authorizations[0].Audit); err != nil {
				return ErrAccountStorage
			}
		}
		updated = len(patch.Items)
		return nil
	})
	if err != nil {
		return 0, err
	}
	return updated, nil
}

func DeleteCPAAccountMetadataForSourceTx(tx *gorm.DB, sourceID int) error {
	if sourceID <= 0 {
		return ErrAccountInvalid
	}
	return tx.Where("source_id = ?", sourceID).Delete(&CPAAccountMetadata{}).Error
}
