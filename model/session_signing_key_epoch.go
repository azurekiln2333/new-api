package model

import (
	"errors"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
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
}

func (SessionSigningKeyEpoch) TableName() string {
	return "session_signing_key_epochs"
}

const sessionSigningKeyHead = "active-session-signing-key"

var errSessionSigningKeyRetired = errors.New("session signing key was already superseded")

// lockSessionSigningKeyEpoch serializes bootstrap, authority changes and the
// session updates in the caller's transaction. INSERT ON CONFLICT is also the
// first write on SQLite, acquiring its writer lock before any authority read.
// PostgreSQL absorbs concurrent bootstrap without aborting the transaction.
func lockSessionSigningKeyEpoch(tx *gorm.DB) (*SessionSigningKeyEpoch, error) {
	if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&SessionSigningKeyEpoch{
		Fingerprint: sessionSigningKeyHead,
	}).Error; err != nil {
		return nil, err
	}
	var head SessionSigningKeyEpoch
	if err := lockForUpdate(tx).Where("fingerprint = ?", sessionSigningKeyHead).Take(&head).Error; err != nil {
		return nil, err
	}
	return &head, nil
}

// claimSessionSigningKeyEpoch is called only while holding the fixed head lock.
// A retired identity cannot become authoritative even after every live instance
// report has disappeared. The same lock remains held through session cleanup.
func claimSessionSigningKeyEpoch(tx *gorm.DB, head *SessionSigningKeyEpoch, fingerprint string, now int64) error {
	if fingerprint == "" || fingerprint == sessionSigningKeyHead {
		return ErrUserSessionInvalid
	}
	var identity SessionSigningKeyEpoch
	err := tx.Where("fingerprint = ?", fingerprint).Take(&identity).Error
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	if err == nil && identity.RetiredAt != 0 {
		return errSessionSigningKeyRetired
	}
	if head.CurrentFingerprint == fingerprint {
		return nil
	}
	if head.CurrentFingerprint != "" {
		if err := tx.Model(&SessionSigningKeyEpoch{}).Where("fingerprint = ? AND retired_at = ?", head.CurrentFingerprint, 0).
			Updates(map[string]any{"retired_at": now, "retired_reason": "superseded"}).Error; err != nil {
			return err
		}
	}
	if errors.Is(err, gorm.ErrRecordNotFound) {
		if err := tx.Create(&SessionSigningKeyEpoch{Fingerprint: fingerprint, IntroducedAt: now}).Error; err != nil {
			return err
		}
	}
	if err := tx.Model(&SessionSigningKeyEpoch{}).Where("fingerprint = ?", sessionSigningKeyHead).
		Updates(map[string]any{"current_fingerprint": fingerprint, "introduced_at": now}).Error; err != nil {
		return err
	}
	head.CurrentFingerprint = fingerprint
	return nil
}
