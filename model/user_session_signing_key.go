package model

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	UserSessionSigningKeyRotatedReason = "signing_key_rotated"
	UserSessionSigningKeyLegacyReason  = "signing_key_unknown"

	userSessionSigningKeyLabel = "user_session_signing_key_fp_v1"
)

var userSessionRetiredKeyFence struct {
	sync.RWMutex
	store       *gorm.DB
	fingerprint string
	retired     bool
}

// ensureUserSessionSigningKeyActive checks one indexed primary key before
// trusting a cached session or issuing a new one. Only a confirmed retirement
// is cached: liveness disagreement never means a local key was retired, and a
// failed initial database read must not turn into authentication success.
func ensureUserSessionSigningKeyActive(store *gorm.DB) error {
	if store == nil {
		return ErrUserSessionInactive
	}
	fingerprint := UserSessionSigningKeyFingerprint()
	userSessionRetiredKeyFence.RLock()
	retired := userSessionRetiredKeyFence.store == store && userSessionRetiredKeyFence.fingerprint == fingerprint && userSessionRetiredKeyFence.retired
	userSessionRetiredKeyFence.RUnlock()
	if retired {
		return ErrUserSessionInactive
	}
	var identity SessionSigningKeyEpoch
	err := store.Where("fingerprint = ?", fingerprint).Take(&identity).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if identity.RetiredAt == 0 {
		return nil
	}
	userSessionRetiredKeyFence.Lock()
	userSessionRetiredKeyFence.store, userSessionRetiredKeyFence.fingerprint, userSessionRetiredKeyFence.retired = store, fingerprint, true
	userSessionRetiredKeyFence.Unlock()
	return ErrUserSessionInactive
}

// UserSessionSigningKeyFingerprint is a one-way identity, not a credential. The
// public domain label keys the HMAC and SESSION_SECRET is its input, so the
// fingerprint cannot be reused as an existing session/authentication derivative.
func UserSessionSigningKeyFingerprint() string {
	mac := hmac.New(sha256.New, []byte(userSessionSigningKeyLabel))
	mac.Write([]byte(common.SessionSecret))
	return hex.EncodeToString(mac.Sum(nil))
}

// RevokeStaleUserSessions retires active rows issued by an invalid signing key.
// It runs at startup and is retried by the existing instance heartbeat. Legacy
// rows have an unknown issuing key and require re-login. Audit logs are untouched.
// A published fingerprint is never adopted as a replacement for a local secret.
func RevokeStaleUserSessions(now int64) (int64, error) {
	if now <= 0 {
		now = common.GetTimestamp()
	}
	if DB == nil {
		return 0, errors.New("database is not initialized")
	}
	nodeName := strings.TrimSpace(common.NodeName)
	if nodeName == "" {
		nodeName = common.GetNodeIdentity().Name
	}
	if nodeName == "" {
		return 0, errors.New("session signing-key cleanup requires a node identity")
	}
	return revokeStaleUserSessionsForKey(DB, UserSessionSigningKeyFingerprint(), nodeName, now)
}

// revokeStaleUserSessionsForKey serializes the authority decision and every
// session mutation on the primary database. Checking authority outside this
// transaction would allow a stale node to revoke sessions after another node
// rotated the key. Different live keys defer cleanup until the cluster agrees.
func revokeStaleUserSessionsForKey(store *gorm.DB, fingerprint, nodeName string, now int64) (int64, error) {
	if store == nil || fingerprint == "" || nodeName == "" || now <= 0 {
		return 0, ErrUserSessionInvalid
	}
	var total int64
	var revoked []UserSession
	err := store.Transaction(func(tx *gorm.DB) error {
		head, err := lockSessionSigningKeyEpoch(tx)
		if err != nil {
			return err
		}
		if err := tx.Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "node_name"}},
			DoUpdates: clause.AssignmentColumns([]string{"session_signing_key", "last_seen_at"}),
		}).Create(&SystemInstance{
			NodeName: nodeName, SessionSigningKey: fingerprint, StartedAt: common.StartTime,
			LastSeenAt: now, CreatedAt: now, UpdatedAt: now,
		}).Error; err != nil {
			return err
		}
		var conflicting int64
		if err := tx.Model(&SystemInstance{}).Where(
			"node_name <> ? AND last_seen_at >= ? AND (session_signing_key IS NULL OR session_signing_key = '' OR session_signing_key <> ?)",
			nodeName, now-SystemInstanceStaleAfterSeconds, fingerprint,
		).Count(&conflicting).Error; err != nil {
			return err
		}
		if conflicting != 0 {
			return nil
		}
		if err := claimSessionSigningKeyEpoch(tx, head, fingerprint, now); err != nil {
			if errors.Is(err, errSessionSigningKeyRetired) {
				return nil
			}
			return err
		}
		for {
			var stale []UserSession
			if err := lockForUpdate(tx).Where(
				"status = ? AND revoked_at = ? AND expires_at > ? AND (signing_key IS NULL OR signing_key = '' OR signing_key <> ?)",
				UserSessionStatusActive, 0, now, fingerprint,
			).Order("sid").Limit(userSessionRevokeBatchSize).Find(&stale).Error; err != nil {
				return err
			}
			if len(stale) == 0 {
				return nil
			}
			for i := range stale {
				session := &stale[i]
				reason := UserSessionSigningKeyRotatedReason
				if session.SigningKey == "" {
					reason = UserSessionSigningKeyLegacyReason
				}
				if err := writeUserSessionDenyFence(session, UserSessionStatusRevoking, now, reason); err != nil {
					return err
				}
				result := tx.Model(&UserSession{}).Where("sid = ? AND status = ? AND revoked_at = ?", session.SID, UserSessionStatusActive, 0).
					Updates(map[string]any{"status": UserSessionStatusRevoked, "revoked_at": now, "revoked_reason": reason})
				if result.Error != nil {
					return result.Error
				}
				if result.RowsAffected != 0 {
					session.Status, session.RevokedAt, session.RevokedReason = UserSessionStatusRevoked, now, reason
					revoked = append(revoked, *session)
					total += result.RowsAffected
				}
			}
		}
	})
	if err != nil {
		return 0, err
	}
	for i := range revoked {
		if err := writeUserSessionCache(revoked[i].cacheEntry(), time.Time{}); err != nil {
			common.SysLog(common.LogText("failed to finalize session signing-key revocation cache: %s", err.Error()))
		}
	}
	return total, nil
}
