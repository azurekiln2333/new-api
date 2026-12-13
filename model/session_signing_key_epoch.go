package model

import (
	"errors"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// SessionSigningKeyEpoch keeps one locked head and retired signing identities.
// SystemInstance rows expire and are deleted, user sessions have retention, and
// Option is administrator-editable configuration. None can retain an immutable
// retired-key fence without changing its existing lifecycle or public surface.
// This metadata contains fingerprints only, never secrets or audit events.
type SessionSigningKeyEpoch struct {
	Fingerprint        string `json:"-" gorm:"column:fingerprint;type:varchar(64);primaryKey"`
	CurrentFingerprint string `json:"-" gorm:"column:current_fingerprint;type:varchar(64)"`
	IntroducedAt       int64  `json:"-" gorm:"column:introduced_at;type:bigint;not null"`
	RetiredAt          int64  `json:"-" gorm:"column:retired_at;type:bigint;not null;default:0"`
	RetiredReason      string `json:"-" gorm:"column:retired_reason;type:varchar(64)"`
	Epoch              string `json:"-" gorm:"column:epoch;type:varchar(64)"`
	LeaseFingerprint   string `json:"-" gorm:"column:lease_fingerprint;type:varchar(64);index:idx_session_key_lease_fingerprint"`
	LeaseNodeName      string `json:"-" gorm:"column:lease_node_name;type:varchar(128)"`
	LeaseUntil         int64  `json:"-" gorm:"column:lease_until;type:bigint;not null;default:0"`
}

func (SessionSigningKeyEpoch) TableName() string {
	return "session_signing_key_epochs"
}

const sessionSigningKeyHead = "active-session-signing-key"

var errSessionSigningKeyRetired = errors.New("session signing key was already superseded")

// lockSessionSigningKeyEpoch requires a heartbeat-created head. The no-op write
// takes SQLite's writer lock before any authority read, and row-locks the same
// head on MySQL/PostgreSQL. Reads and issuance never bootstrap authority.
func lockSessionSigningKeyEpoch(tx *gorm.DB) (*SessionSigningKeyEpoch, error) {
	if err := tx.Model(&SessionSigningKeyEpoch{}).Where("fingerprint = ?", sessionSigningKeyHead).
		UpdateColumn("fingerprint", gorm.Expr("fingerprint")).Error; err != nil {
		return nil, err
	}
	var head SessionSigningKeyEpoch
	if err := lockForUpdate(tx).Where("fingerprint = ?", sessionSigningKeyHead).Take(&head).Error; err != nil {
		return nil, err
	}
	return &head, nil
}

// claimSessionSigningKeyEpoch runs under the fixed head lock. Selecting a new
// identity first fences every older identity against lease renewal and issuance.
// Existing read leases drain before cleanup may mark those identities retired.
func claimSessionSigningKeyEpoch(tx *gorm.DB, head *SessionSigningKeyEpoch, fingerprint string, now int64) error {
	identity, err := loadSessionSigningKeyEpoch(tx, fingerprint, now)
	if err != nil {
		return err
	}
	if identity.RetiredAt != 0 || identity.RetiredReason != "" {
		return errSessionSigningKeyRetired
	}
	if err := tx.Model(&SessionSigningKeyEpoch{}).
		Where("fingerprint <> ? AND fingerprint <> ? AND retired_at = ? AND (retired_reason IS NULL OR retired_reason = ?)", sessionSigningKeyHead, fingerprint, 0, "").
		Where("COALESCE(lease_fingerprint, '') <> ?", fingerprint).
		Update("retired_reason", "retiring").Error; err != nil {
		return err
	}
	if head.CurrentFingerprint == fingerprint {
		return nil
	}
	if err := tx.Model(&SessionSigningKeyEpoch{}).Where("fingerprint = ?", sessionSigningKeyHead).
		Updates(map[string]any{"current_fingerprint": fingerprint, "introduced_at": now}).Error; err != nil {
		return err
	}
	head.CurrentFingerprint = fingerprint
	return nil
}

// loadSessionSigningKeyEpoch is used only while the caller holds the fixed head
// lock. A new epoch distinguishes a recreated authority store from old caches.
func loadSessionSigningKeyEpoch(tx *gorm.DB, fingerprint string, now int64) (*SessionSigningKeyEpoch, error) {
	if fingerprint == "" || fingerprint == sessionSigningKeyHead {
		return nil, ErrUserSessionInvalid
	}
	var identity SessionSigningKeyEpoch
	err := tx.Where("fingerprint = ?", fingerprint).Take(&identity).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		identity = SessionSigningKeyEpoch{Fingerprint: fingerprint, Epoch: common.GetUUID(), IntroducedAt: now}
		return &identity, tx.Create(&identity).Error
	}
	if err != nil {
		return nil, err
	}
	if identity.Epoch == "" {
		identity.Epoch = common.GetUUID()
		if err := tx.Model(&identity).Update("epoch", identity.Epoch).Error; err != nil {
			return nil, err
		}
	}
	return &identity, nil
}
