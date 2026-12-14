package model

import (
	"encoding/hex"
	"errors"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// ChannelCheckinState owns one channel's durable queue, never its credentials.
// A new binding gets a fresh ID even if it restores an earlier configuration.
type ChannelCheckinState struct {
	ChannelID       int    `gorm:"primaryKey;autoIncrement:false"`
	AccountID       int    `gorm:"not null;index"`
	BindingID       string `gorm:"type:char(32);not null"`
	SiteURL         string `gorm:"type:text;not null"`
	TimeZone        string `gorm:"type:varchar(64)"`
	DailyTime       string `gorm:"type:varchar(5)"`
	JitterSeconds   int
	ScheduledDay    string `gorm:"type:varchar(10)"`
	NextRunAt       int64  `gorm:"index"`
	RetryCount      int
	PendingAction   string `gorm:"type:varchar(16);index"`
	RequestID       string `gorm:"type:varchar(128)"`
	RequestedBy     int
	LastCheckedAt   int64
	LastConfirmedAt int64
	Result          string `gorm:"type:varchar(32)"`
	Balance         *float64
	BalanceUnit     string `gorm:"type:varchar(16)"`
}

// An intent outlives deletion or rebinding of the channel that initiated it.
// Hash the canonical URL so path case remains significant on every dialect.
type ChannelCheckinAttempt struct {
	AccountID   int    `gorm:"primaryKey;autoIncrement:false"`
	SiteHash    string `gorm:"primaryKey;type:char(64)"`
	Period      string `gorm:"primaryKey;type:varchar(32)"`
	OwnerID     string `gorm:"type:char(32);not null"`
	Stage       string `gorm:"type:varchar(16);not null"`
	SubmittedAt int64  `gorm:"index"`
}

// ReserveAttemptTx runs after the caller locks and checks the binding and lease.
// Only the winning transaction may submit, and only after its audit commits.
func (s ChannelCheckinState) ReserveAttemptTx(tx *gorm.DB, period string, now int64) (bool, error) {
	if s.AccountID <= 0 || s.SiteURL == "" || period == "" || len(period) > 32 || now <= 0 {
		return false, errors.New("invalid channel check-in intent")
	}
	intent := ChannelCheckinAttempt{
		AccountID: s.AccountID, SiteHash: hex.EncodeToString(common.Sha256Raw([]byte(s.SiteURL))),
		Period: period, OwnerID: common.GetUUID(), Stage: "pending", SubmittedAt: now,
	}
	if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&intent).Error; err != nil {
		return false, err
	}
	// MySQL's affected-row count depends on clientFoundRows. Compare a unique
	// nonce instead so retries by the very same runner also lose the race.
	var stored ChannelCheckinAttempt
	err := lockForUpdate(tx).Select("owner_id").Where("account_id = ? AND site_hash = ? AND period = ?",
		intent.AccountID, intent.SiteHash, period).Take(&stored).Error
	return err == nil && stored.OwnerID == intent.OwnerID, err
}

func invalidateChannelCheckinTx(tx *gorm.DB, before, after *Channel) error {
	if before.SiteType == nil || *before.SiteType == "" || *before.SiteType == "none" {
		return nil
	}
	if after.SiteType != nil && *before.SiteType == *after.SiteType && before.GetBaseURL() == after.GetBaseURL() {
		return nil
	}
	return tx.Where("channel_id = ?", before.Id).Delete(&ChannelCheckinState{}).Error
}

func pruneChannelCheckinsTx(tx *gorm.DB, channelIDs []int) error {
	var enabled []int
	if err := tx.Model(&Channel{}).Where("id IN ? AND site_type IN ?", channelIDs, []string{"newapi", "sub2api"}).Pluck("id", &enabled).Error; err != nil || len(enabled) == 0 {
		return err
	}
	return tx.Where("channel_id IN ?", enabled).Delete(&ChannelCheckinState{}).Error
}
