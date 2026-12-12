package model

import (
	"context"
	"errors"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/logger"
)

// ChannelAffinityBinding retains the producer of Responses encrypted items.
// The scope is a digest of user, group, model and session; neither a session
// identifier nor a usable upstream credential belongs in this table.
// SQL is authoritative, including when Redis is disabled or restarted.
type ChannelAffinityBinding struct {
	ScopeKey       string `gorm:"type:char(64);primaryKey"`
	ChannelID      int    `gorm:"not null"`
	KeyEntryID     int64  `gorm:"not null"`
	KeyFingerprint string `gorm:"type:char(32);not null"`
	ExpiresAt      int64  `gorm:"type:bigint;not null;index:idx_channel_affinity_bindings_expiry"`
}

func (ChannelAffinityBinding) TableName() string { return "channel_affinity_bindings" }

func GetResponsesAffinityBinding(ctx context.Context, scope string, now int64) (*ChannelAffinityBinding, error) {
	var binding ChannelAffinityBinding
	err := DB.WithContext(ctx).Session(&gorm.Session{Logger: logger.Discard}).
		Where("scope_key = ? AND expires_at > ?", scope, now).First(&binding).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &binding, nil
}

func SaveResponsesAffinityBinding(ctx context.Context, binding ChannelAffinityBinding, now int64) error {
	if binding.ScopeKey == "" || binding.ChannelID <= 0 || binding.KeyEntryID <= 0 || binding.KeyFingerprint == "" || binding.ExpiresAt <= now {
		return errors.New("invalid Responses affinity binding")
	}
	db := DB.WithContext(ctx).Session(&gorm.Session{Logger: logger.Discard})
	if err := db.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "scope_key"}},
		DoUpdates: clause.AssignmentColumns([]string{"channel_id", "key_entry_id", "key_fingerprint", "expires_at"}),
	}).Create(&binding).Error; err != nil {
		return err
	}
	// Expiry also bounds retained storage. Delete only a bounded page and
	// recheck expiry at deletion so a concurrently refreshed scope survives.
	var expired []string
	if err := db.Model(&ChannelAffinityBinding{}).Where("expires_at <= ?", now).
		Order("expires_at, scope_key").Limit(100).Pluck("scope_key", &expired).Error; err != nil {
		return err
	}
	if len(expired) == 0 {
		return nil
	}
	return db.Where("scope_key IN ? AND expires_at <= ?", expired, now).Delete(&ChannelAffinityBinding{}).Error
}
