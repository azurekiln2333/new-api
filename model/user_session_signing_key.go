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

var userSessionSigningKeyLease struct {
	sync.RWMutex
	renew       sync.Mutex
	revision    uint64
	store       *gorm.DB
	pool        gorm.ConnPool
	fingerprint string
	epoch       string
	deadline    time.Time
}

const userSessionSigningKeyLeaseSeconds int64 = 30

// sessionSigningKeyDBTime deliberately does not use GetDBTimestamp: that helper
// falls back to the process clock, which cannot authorize a security lease.
// PostgreSQL clock_timestamp is evaluated after waiting for the authority lock.
func sessionSigningKeyDBTime(tx *gorm.DB) (int64, error) {
	query := "SELECT UNIX_TIMESTAMP()"
	switch tx.Dialector.Name() {
	case "sqlite":
		query = "SELECT CAST(strftime('%s','now') AS INTEGER)"
	case "postgres":
		query = "SELECT FLOOR(EXTRACT(EPOCH FROM clock_timestamp()))::bigint"
	}
	var now int64
	if err := tx.Raw(query).Scan(&now).Error; err != nil {
		return 0, err
	}
	if now <= 0 {
		return 0, ErrUserSessionInactive
	}
	return now, nil
}

// ensureUserSessionSigningKeyActive grants only reads a bounded, database-issued
// lease. The local deadline is monotonic and starts before the SQL operation,
// so neither application clock skew nor a delayed commit extends the DB lease.
// Renewal and retirement take the same fixed head lock. A retiring key cannot
// renew, and final retirement waits for every committed read lease to drain.
func ensureUserSessionSigningKeyActive(store *gorm.DB) error {
	if store == nil {
		return ErrUserSessionInactive
	}
	fingerprint := UserSessionSigningKeyFingerprint()
	lease := &userSessionSigningKeyLease
	lease.RLock()
	valid := lease.store == store && lease.pool == store.Config.ConnPool && lease.fingerprint == fingerprint && lease.epoch != "" && time.Now().Before(lease.deadline)
	lease.RUnlock()
	if valid {
		return nil
	}
	// Do not hold the cache lock while acquiring a SQL lock: cleanup owns the
	// SQL head and publishes deny-cache entries in the opposite direction.
	lease.renew.Lock()
	defer lease.renew.Unlock()
	lease.RLock()
	valid = lease.store == store && lease.pool == store.Config.ConnPool && lease.fingerprint == fingerprint && lease.epoch != "" && time.Now().Before(lease.deadline)
	revision := lease.revision
	lease.RUnlock()
	if valid {
		return nil
	}
	started := time.Now()
	var identity *SessionSigningKeyEpoch
	err := store.Transaction(func(tx *gorm.DB) error {
		if _, err := lockSessionSigningKeyEpoch(tx); err != nil {
			return err
		}
		now, err := sessionSigningKeyDBTime(tx)
		if err != nil {
			return err
		}
		identity, err = loadSessionSigningKeyEpoch(tx, fingerprint, now)
		if err != nil {
			return err
		}
		if identity.RetiredAt != 0 || identity.RetiredReason != "" {
			return ErrUserSessionInactive
		}
		identity.LeaseUntil = min(max(identity.LeaseUntil, now+userSessionSigningKeyLeaseSeconds), now+SystemInstanceStaleAfterSeconds)
		return tx.Model(identity).Update("lease_until", identity.LeaseUntil).Error
	})
	if err != nil {
		return err
	}
	// Two seconds cover DB timestamp granularity. Do not derive this duration
	// from an older lease extended by a different node.
	deadline := started.Add(time.Duration(userSessionSigningKeyLeaseSeconds-2) * time.Second)
	if !time.Now().Before(deadline) {
		return ErrUserSessionInactive
	}
	lease.Lock()
	defer lease.Unlock()
	if lease.revision != revision {
		return ErrUserSessionInactive
	}
	lease.store, lease.pool, lease.fingerprint, lease.epoch, lease.deadline = store, store.Config.ConnPool, fingerprint, identity.Epoch, deadline
	return nil
}

// invalidateUserSessionSigningKeyLease fences an observed refresh failure and
// prevents an in-flight renewal from publishing after the invalidation returns.
func invalidateUserSessionSigningKeyLease(store *gorm.DB) {
	userSessionSigningKeyLease.Lock()
	defer userSessionSigningKeyLease.Unlock()
	userSessionSigningKeyLease.revision++
	if userSessionSigningKeyLease.store == store {
		userSessionSigningKeyLease.deadline = time.Time{}
	}
}

// InvalidateUserSessionSigningKeyLease is the heartbeat failure boundary. A failed
// report cannot retain a previously granted local allow lease.
func InvalidateUserSessionSigningKeyLease() {
	invalidateUserSessionSigningKeyLease(DB)
}

// ResetUserSessionSigningKeyState is the primary-store lifecycle boundary. Call
// before reopening/restoring a store, including a restore behind the same pool.
// It invalidates in-flight renewals and discards the old cache namespace.
func ResetUserSessionSigningKeyState() {
	userSessionSigningKeyLease.Lock()
	defer userSessionSigningKeyLease.Unlock()
	userSessionSigningKeyLease.revision++
	userSessionSigningKeyLease.store = nil
	userSessionSigningKeyLease.pool = nil
	userSessionSigningKeyLease.epoch = ""
	userSessionSigningKeyLease.deadline = time.Time{}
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
	store := DB
	invalidateUserSessionSigningKeyLease(store)
	total, err := revokeStaleUserSessionsForKey(store, UserSessionSigningKeyFingerprint(), nodeName, now)
	if err != nil {
		invalidateUserSessionSigningKeyLease(store)
		return 0, err
	}
	if err := ensureUserSessionSigningKeyActive(store); err != nil {
		invalidateUserSessionSigningKeyLease(store)
		if errors.Is(err, ErrUserSessionInactive) {
			return total, nil
		}
		return total, err
	}
	return total, nil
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
		dbNow, err := sessionSigningKeyDBTime(tx)
		if err != nil {
			return err
		}
		identity, err := loadSessionSigningKeyEpoch(tx, fingerprint, dbNow)
		if err != nil {
			return err
		}
		if identity.RetiredAt != 0 || identity.RetiredReason != "" {
			return nil
		}
		if err := tx.Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "node_name"}},
			DoUpdates: clause.AssignmentColumns([]string{"session_signing_key", "last_seen_at"}),
		}).Create(&SystemInstance{
			NodeName: nodeName, SessionSigningKey: fingerprint, StartedAt: common.StartTime,
			LastSeenAt: dbNow, CreatedAt: dbNow, UpdatedAt: dbNow,
		}).Error; err != nil {
			return err
		}
		var conflicting int64
		inactiveKeys := tx.Model(&SessionSigningKeyEpoch{}).Select("fingerprint").Where("retired_reason <> ?", "")
		if err := tx.Model(&SystemInstance{}).Where(
			"node_name <> ? AND last_seen_at >= ? AND (session_signing_key IS NULL OR session_signing_key = '' OR session_signing_key <> ?)",
			nodeName, dbNow-SystemInstanceStaleAfterSeconds, fingerprint,
		).Where("(session_signing_key IS NULL OR session_signing_key NOT IN (?))", inactiveKeys).Count(&conflicting).Error; err != nil {
			return err
		}
		if conflicting != 0 {
			return nil
		}
		if err := claimSessionSigningKeyEpoch(tx, head, fingerprint, dbNow); err != nil {
			if errors.Is(err, errSessionSigningKeyRetired) {
				return nil
			}
			return err
		}
		// The retiring fence is already durable even when this pass must wait.
		// No old process can renew its lease and postpone retirement forever.
		var outstanding int64
		if err := tx.Model(&SessionSigningKeyEpoch{}).
			Where("retired_at = ? AND retired_reason = ? AND lease_until > ?", 0, "retiring", dbNow).
			Count(&outstanding).Error; err != nil {
			return err
		}
		if outstanding != 0 {
			return nil
		}
		if err := tx.Model(&SessionSigningKeyEpoch{}).
			Where("retired_at = ? AND retired_reason = ?", 0, "retiring").
			Updates(map[string]any{"retired_at": dbNow, "retired_reason": "superseded"}).Error; err != nil {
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
