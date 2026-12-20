package model

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/bytedance/gopkg/util/gopool"
	"gorm.io/gorm"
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
	nodeName    string
	failed      bool
	fingerprint string
	epoch       string
	deadline    time.Time
	generation  uint64
}

var userSessionSigningKeyRenewer struct {
	started bool
	wake    chan struct{}
}

var userSessionSigningKeyRenewerMu sync.Mutex

const userSessionSigningKeyRenewerTick = time.Second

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

// userSessionSigningKeyRenewWindow is how much of the local lease must remain
// before the background renewer asks the database for another lease. Database
// renewal acquires the fixed signing-key head lock, so it stays off request
// paths: readers only consume an already-granted, unexpired lease.
const userSessionSigningKeyRenewWindow = 10 * time.Second

// sessionSigningKeyLeaseState reports whether the local lease currently
// authorizes reads for this store, node and key, and whether a background
// renewal should be requested because it is about to expire.
func sessionSigningKeyLeaseState(store *gorm.DB, now time.Time) (authorized bool, renewDue bool) {
	if store == nil {
		return false, false
	}
	lease := &userSessionSigningKeyLease
	lease.RLock()
	defer lease.RUnlock()
	if lease.failed {
		return false, false
	}
	identityMatches := lease.store == store && lease.pool == store.Config.ConnPool &&
		lease.nodeName == sessionSigningKeyNodeName() && lease.fingerprint == UserSessionSigningKeyFingerprint()
	if !identityMatches || lease.epoch == "" {
		return false, false
	}
	remaining := lease.deadline.Sub(now)
	return remaining > 0, remaining <= userSessionSigningKeyRenewWindow
}

// ensureUserSessionSigningKeyActive serves reads from a bounded, database-issued
// lease. The local deadline is monotonic and starts before the SQL operation,
// so neither application clock skew nor a delayed commit extends the DB lease.
// Renewal and retirement take the same fixed head lock. A retiring key cannot
// renew, and final retirement waits for every committed read lease to drain.
//
// The hot path (an unexpired lease near its renew window) never takes the head
// lock: it signals the background renewer and returns. Only a missing or
// expired lease falls back to one synchronous renewal, because a request then
// has no authority to serve at all. The failed-reporter latch still fails
// closed before any SQL.
func ensureUserSessionSigningKeyActive(store *gorm.DB) error {
	if store == nil {
		return ErrUserSessionInactive
	}
	authorized, renewDue := sessionSigningKeyLeaseState(store, time.Now())
	if authorized {
		if renewDue {
			requestUserSessionSigningKeyRenewal()
		}
		return nil
	}
	if err := renewUserSessionSigningKeyIfMissing(store); err != nil {
		requestUserSessionSigningKeyRenewal()
		return err
	}
	return nil
}

// renewUserSessionSigningKeyIfMissing is the cold-path fallback: a request with
// no local lease performs the same serialized renewal the background loop runs.
// It never clears the failed-reporter latch, and it returns the storage error
// unchanged so a forced failure still fails closed.
func renewUserSessionSigningKeyIfMissing(store *gorm.DB) error {
	userSessionSigningKeyLease.renew.Lock()
	defer userSessionSigningKeyLease.renew.Unlock()
	userSessionSigningKeyLease.RLock()
	failed := userSessionSigningKeyLease.failed
	userSessionSigningKeyLease.RUnlock()
	if failed {
		return ErrUserSessionInactive
	}
	return renewUserSessionSigningKey(store)
}

// renewUserSessionSigningKey performs the SQL renewal for store and publishes
// the new local lease only if the process-wide state was not invalidated while
// the transaction was in flight. Callers must serialize it through
// userSessionSigningKeyLease.renew.
func renewUserSessionSigningKey(store *gorm.DB) error {
	fingerprint := UserSessionSigningKeyFingerprint()
	nodeName := sessionSigningKeyNodeName()
	lease := &userSessionSigningKeyLease
	lease.RLock()
	failed := lease.failed
	revision := lease.revision
	lease.RUnlock()
	if failed {
		return ErrUserSessionInactive
	}
	started := time.Now()
	var identity *SessionSigningKeyEpoch
	var remaining int64
	err := store.Transaction(func(tx *gorm.DB) error {
		if _, err := lockSessionSigningKeyEpoch(tx); err != nil {
			return err
		}
		now, err := sessionSigningKeyDBTime(tx)
		if err != nil {
			return err
		}
		root, err := sessionSigningKeyIdentity(tx, fingerprint, true)
		if err != nil {
			return err
		}
		if root.RetiredAt != 0 || root.RetiredReason != "" {
			return ErrUserSessionInactive
		}
		reporter, err := sessionSigningKeyReporter(tx, nodeName, fingerprint, now)
		if err != nil {
			return err
		}
		heartbeatAt := reporter.SessionSigningKeyHeartbeatAt
		leaseID := sessionSigningKeyReadLeaseID(nodeName, fingerprint)
		leaseIdentity, err := sessionSigningKeyIdentity(tx, leaseID, true)
		if err != nil {
			return err
		}
		if leaseIdentity.RetiredAt != 0 || leaseIdentity.RetiredReason != "" ||
			leaseIdentity.LeaseFingerprint != fingerprint || leaseIdentity.LeaseNodeName != nodeName {
			return ErrUserSessionInactive
		}
		leaseUntil := min(now+userSessionSigningKeyLeaseSeconds, heartbeatAt+SystemInstanceStaleAfterSeconds, reporter.LastSeenAt+SystemInstanceStaleAfterSeconds)
		if err := tx.Model(leaseIdentity).Update("lease_until", leaseUntil).Error; err != nil {
			return err
		}
		remaining = leaseUntil - now
		identity = root
		return nil
	})
	if err != nil {
		invalidateUserSessionSigningKeyReporter(store, nodeName, fingerprint)
		return err
	}
	// Two seconds cover DB timestamp granularity. Do not derive this duration
	// from an older lease extended by a different node.
	deadline := started.Add(time.Duration(max(remaining-2, 0)) * time.Second)
	if !time.Now().Before(deadline) {
		invalidateUserSessionSigningKeyReporter(store, nodeName, fingerprint)
		return ErrUserSessionInactive
	}
	lease.Lock()
	defer lease.Unlock()
	if lease.revision != revision {
		return ErrUserSessionInactive
	}
	lease.store, lease.pool, lease.nodeName, lease.fingerprint, lease.epoch, lease.deadline = store, store.Config.ConnPool, nodeName, fingerprint, identity.Epoch, deadline
	return nil
}

// userSessionSigningKeyRenewer is the single background loop that keeps this
// process's read lease fresh. It has no lifecycle of its own beyond the
// process: a successful committed heartbeat (sessionSigningKeyReporterRecovered)
// re-arms it after invalidation, re-open or failure.

// StartUserSessionSigningKeyRenewer starts the once-per-process background loop
// that renews the signing-key read lease before it expires. It never runs SQL
// on the caller's goroutine and coalesces every request into one renewal.
func StartUserSessionSigningKeyRenewer() {
	userSessionSigningKeyRenewerMu.Lock()
	if userSessionSigningKeyRenewer.started {
		userSessionSigningKeyRenewerMu.Unlock()
		return
	}
	userSessionSigningKeyRenewer.started = true
	userSessionSigningKeyRenewer.wake = make(chan struct{}, 1)
	userSessionSigningKeyRenewerMu.Unlock()
	gopool.Go(func() {
		runUserSessionSigningKeyRenewer()
	})
}

// GrantUserSessionSigningKeyReadLease performs one serialized renewal attempt
// for the given store when its local lease is missing. Startup and tests call
// it to model the background loop that keeps the lease ahead of expiry; the
// failed-reporter latch is never cleared here, only by a committed heartbeat.
func GrantUserSessionSigningKeyReadLease(store *gorm.DB) error {
	if store == nil {
		return ErrUserSessionInactive
	}
	if authorized, _ := sessionSigningKeyLeaseState(store, time.Now()); authorized {
		return nil
	}
	userSessionSigningKeyLease.renew.Lock()
	defer userSessionSigningKeyLease.renew.Unlock()
	if authorized, _ := sessionSigningKeyLeaseState(store, time.Now()); authorized {
		return nil
	}
	userSessionSigningKeyLease.RLock()
	failed := userSessionSigningKeyLease.failed
	userSessionSigningKeyLease.RUnlock()
	if failed {
		return ErrUserSessionInactive
	}
	return renewUserSessionSigningKey(store)
}

// requestUserSessionSigningKeyRenewal wakes the background renewer without
// blocking. Coalesced requests become a single renewal attempt.
func requestUserSessionSigningKeyRenewal() {
	userSessionSigningKeyRenewerMu.Lock()
	wake := userSessionSigningKeyRenewer.wake
	userSessionSigningKeyRenewerMu.Unlock()
	if wake == nil {
		return
	}
	select {
	case wake <- struct{}{}:
	default:
	}
}

func runUserSessionSigningKeyRenewer() {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-userSessionSigningKeyRenewer.wake:
		case <-ticker.C:
		}
		renewUserSessionSigningKeyIfDue()
	}
}

// renewUserSessionSigningKeyIfDue runs one serialized renewal attempt for the
// current primary store. It skips healthy leases and never clears or bypasses
// the failed-reporter latch: only a committed heartbeat recovers it.
func renewUserSessionSigningKeyIfDue() {
	store := DB
	authorized, renewDue := sessionSigningKeyLeaseState(store, time.Now())
	if authorized && !renewDue {
		return
	}
	lease := &userSessionSigningKeyLease
	lease.renew.Lock()
	defer lease.renew.Unlock()
	authorized, renewDue = sessionSigningKeyLeaseState(store, time.Now())
	if authorized && !renewDue {
		return
	}
	lease.RLock()
	failed := lease.failed
	lease.RUnlock()
	if failed {
		return
	}
	_ = renewUserSessionSigningKey(store)
}

// invalidateUserSessionSigningKeyLease fences an observed refresh failure and
// prevents an in-flight renewal from publishing after the invalidation returns.
func invalidateUserSessionSigningKeyLease(store *gorm.DB) {
	userSessionSigningKeyLease.Lock()
	defer userSessionSigningKeyLease.Unlock()
	userSessionSigningKeyLease.revision++
	userSessionSigningKeyLease.generation++
	if userSessionSigningKeyLease.store == store {
		userSessionSigningKeyLease.deadline = time.Time{}
	}
}

// InvalidateUserSessionSigningKeyLease is the heartbeat failure boundary. A failed
// report cannot retain a previously granted local allow lease. The failure is
// process-wide: switching node/key identity or the SQL pool is not recovery.
func InvalidateUserSessionSigningKeyLease() {
	invalidateUserSessionSigningKeyReporter(DB, sessionSigningKeyNodeName(), UserSessionSigningKeyFingerprint())
}

func invalidateUserSessionSigningKeyReporter(store *gorm.DB, nodeName, fingerprint string) {
	lease := &userSessionSigningKeyLease
	lease.Lock()
	defer lease.Unlock()
	lease.revision++
	lease.store, lease.nodeName, lease.fingerprint = store, nodeName, fingerprint
	lease.pool = nil
	if store != nil {
		lease.pool = store.Config.ConnPool
	}
	lease.failed = true
	lease.generation++
	lease.deadline = time.Time{}
}

// sessionSigningKeyNodeName uses the same fallback as the instance reporter.
func sessionSigningKeyNodeName() string {
	if name := strings.TrimSpace(common.GetNodeIdentity().Name); name != "" {
		return name
	}
	name, _ := os.Hostname()
	return strings.TrimSpace(name)
}

func sessionSigningKeyIdentity(tx *gorm.DB, fingerprint string, lock bool) (*SessionSigningKeyEpoch, error) {
	var identity SessionSigningKeyEpoch
	query := tx
	if lock {
		query = lockForUpdate(query)
	}
	if err := query.Where("fingerprint = ?", fingerprint).Take(&identity).Error; err != nil {
		return nil, err
	}
	return &identity, nil
}

func sessionSigningKeyReporter(tx *gorm.DB, nodeName, fingerprint string, now int64) (*SystemInstance, error) {
	var reporter SystemInstance
	err := lockForUpdate(tx).Where("node_name = ? AND session_signing_key = ?", nodeName, fingerprint).Take(&reporter).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrUserSessionInactive
	}
	if err != nil {
		return nil, err
	}
	if reporter.SessionSigningKeyHeartbeatAt <= 0 || reporter.SessionSigningKeyHeartbeatAt > now ||
		reporter.SessionSigningKeyHeartbeatAt+SystemInstanceStaleAfterSeconds <= now ||
		reporter.LastSeenAt > now || reporter.LastSeenAt+SystemInstanceStaleAfterSeconds <= now {
		return nil, ErrUserSessionInactive
	}
	return &reporter, nil
}

func sessionSigningKeyReadLeaseID(nodeName, fingerprint string) string {
	digest := sha256.Sum256([]byte("session-key-read-lease-v1\x00" + nodeName + "\x00" + fingerprint))
	return hex.EncodeToString(digest[:])
}

// sessionSigningKeyReporterRecovered runs only after the matching durable
// heartbeat commits. A normal heartbeat preserves the hot cache namespace;
// recovery invalidates it, and cannot erase a concurrent failure observation.
func sessionSigningKeyReporterRecovered(store *gorm.DB, nodeName, fingerprint string, revision uint64) {
	if store != DB || nodeName != sessionSigningKeyNodeName() || fingerprint != UserSessionSigningKeyFingerprint() {
		return
	}
	lease := &userSessionSigningKeyLease
	lease.Lock()
	defer lease.Unlock()
	if lease.revision != revision {
		return
	}
	if lease.store == store && lease.pool == store.Config.ConnPool && lease.nodeName == nodeName && lease.fingerprint == fingerprint && !lease.failed {
		return
	}
	lease.revision++
	lease.store, lease.pool, lease.nodeName, lease.fingerprint = store, store.Config.ConnPool, nodeName, fingerprint
	lease.failed = false
	lease.generation++
	lease.deadline = time.Time{}
}

// ResetUserSessionSigningKeyState is the primary-store lifecycle boundary. Call
// before reopening/restoring a store, including a restore behind the same pool.
// It invalidates in-flight renewals and discards the old cache namespace, but
// preserves an observed reporter failure until a committed heartbeat recovers it.
func ResetUserSessionSigningKeyState() {
	userSessionSigningKeyLease.Lock()
	defer userSessionSigningKeyLease.Unlock()
	userSessionSigningKeyLease.revision++
	userSessionSigningKeyLease.store = nil
	userSessionSigningKeyLease.pool = nil
	userSessionSigningKeyLease.epoch = ""
	if !userSessionSigningKeyLease.failed {
		userSessionSigningKeyLease.nodeName = ""
		userSessionSigningKeyLease.fingerprint = ""
	}
	userSessionSigningKeyLease.generation++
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
	nodeName := sessionSigningKeyNodeName()
	if nodeName == "" {
		InvalidateUserSessionSigningKeyLease()
		return 0, ErrUserSessionInactive
	}
	store := DB
	fingerprint := UserSessionSigningKeyFingerprint()
	total, err := revokeStaleUserSessionsForKey(store, fingerprint, nodeName, now)
	if err != nil {
		invalidateUserSessionSigningKeyReporter(store, nodeName, fingerprint)
	}
	return total, err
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
		identity, err := sessionSigningKeyIdentity(tx, fingerprint, true)
		if err != nil {
			return err
		}
		if identity.RetiredAt != 0 || identity.RetiredReason != "" {
			return nil
		}
		dbNow, err := sessionSigningKeyDBTime(tx)
		if err != nil {
			return err
		}
		if _, err := sessionSigningKeyReporter(tx, nodeName, fingerprint, dbNow); err != nil {
			return err
		}
		var conflicting int64
		inactiveKeys := tx.Model(&SessionSigningKeyEpoch{}).Select("fingerprint").Where("retired_reason <> ?", "")
		if err := tx.Model(&SystemInstance{}).
			Where("node_name <> ? AND last_seen_at > ? AND (session_signing_key IS NULL OR session_signing_key = '' OR session_signing_key <> ?)", nodeName, dbNow-SystemInstanceStaleAfterSeconds, fingerprint).
			Where("(session_signing_key IS NULL OR session_signing_key NOT IN (?))", inactiveKeys).
			Count(&conflicting).Error; err != nil {
			return err
		}
		if conflicting != 0 {
			return nil
		}
		if err := claimSessionSigningKeyEpoch(tx, head, fingerprint, dbNow); err != nil {
			return err
		}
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
