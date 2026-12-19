package model

import (
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/glebarez/sqlite"
	mysqldriver "github.com/go-sql-driver/mysql"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// D8: when SESSION_SECRET changes, the access JWT, the refresh HMAC and the
// session cache key all change with it, so every existing user_sessions row
// becomes an unusable zombie that the session list still shows. The cleanup
// revokes exactly those rows and never touches audit_logs.
//
// OWASP references for this control:
//   - ASVS 5.0 V7.4.1: a terminated session must be unusable at the backend.
//   - Session Management Cheat Sheet: invalidate the server-side session, not
//     only the cookie, and never log session identifiers.

const d8SessionTableName = "user_sessions"

func setupSigningKeyTest(t *testing.T) {
	t.Helper()
	db := openSessionSigningKeyDatabase(t, sessionSigningKeyDatabase{name: "sqlite", databaseType: common.DatabaseTypeSQLite})
	useSigningKeyDatabase(t, db, common.DatabaseTypeSQLite)
	require.NoError(t, DB.AutoMigrate(&User{}, &UserSession{}, &AuditLog{}, &SystemInstance{}, &SessionSigningKeyEpoch{}))
}

// renewSigningKeyReadLease drives one renewal through the same locked path the
// background loop uses, returning the storage error instead of latching it.
func renewSigningKeyReadLease(t *testing.T) error {
	t.Helper()
	defer userSessionSigningKeyLease.renew.Unlock()
	userSessionSigningKeyLease.renew.Lock()
	return renewUserSessionSigningKey(DB)
}

// grantSigningKeyReadLease commits a durable heartbeat and publishes the
// matching local read lease through the renewal path the background loop uses.
// Production starts the renewer at process start; tests that model a live node
// call this after creating or recovering its reporter.
func grantSigningKeyReadLease(t *testing.T) {
	t.Helper()
	require.NoError(t, ReportSystemInstanceHeartbeat(sessionSigningKeyNodeName(), nil, common.StartTime))
	require.NoError(t, renewSigningKeyReadLease(t))
}

func setupSigningKeyReporterTest(t *testing.T) {
	t.Helper()
	setupSigningKeyTest(t)
	grantSigningKeyReadLease(t)
}

func useSigningKeyDatabase(t *testing.T, db *gorm.DB, databaseType common.DatabaseType) {
	t.Helper()
	previousDB, previousLogDB := DB, LOG_DB
	previousMainType, previousLogType := common.MainDatabaseType(), common.LogDatabaseType()
	previousRedis, previousNode, previousStart := common.RedisEnabled, common.NodeName, common.StartTime
	DB, LOG_DB = db, db
	common.SetDatabaseTypes(databaseType, databaseType)
	common.RedisEnabled, common.NodeName = false, "d8-test-node"
	common.StartTime = common.GetTimestamp()
	ResetUserSessionSigningKeyState()
	initCol()
	t.Cleanup(func() {
		ResetUserSessionSigningKeyState()
		DB, LOG_DB = previousDB, previousLogDB
		common.SetDatabaseTypes(previousMainType, previousLogType)
		common.RedisEnabled, common.NodeName, common.StartTime = previousRedis, previousNode, previousStart
		initCol()
	})
}

// withSessionSecret runs fn with a chosen SessionSecret and always restores the
// process value, because the cache key and refresh HMAC read it directly.
func withSessionSecret(t *testing.T, secret string, fn func()) {
	t.Helper()
	previous := common.SessionSecret
	common.SessionSecret = secret
	defer func() { common.SessionSecret = previous }()
	err := ReportSystemInstanceHeartbeat(sessionSigningKeyNodeName(), nil, common.StartTime)
	if !errors.Is(err, ErrUserSessionInactive) {
		require.NoError(t, err)
		require.NoError(t, renewSigningKeyReadLease(t))
	}
	fn()
}

func sessionRowWithFingerprint(sid string, userID int, now int64, fingerprint string) UserSession {
	session := newTestUserSession(sid, userID, now)
	session.SigningKey = fingerprint
	return *session
}

func seedSigningKeyReporter(t *testing.T, db *gorm.DB, nodeName, fingerprint string) {
	t.Helper()
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		now, err := sessionSigningKeyDBTime(tx)
		if err != nil {
			return err
		}
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&SessionSigningKeyEpoch{Fingerprint: sessionSigningKeyHead}).Error; err != nil {
			return err
		}
		if _, err := lockSessionSigningKeyEpoch(tx); err != nil {
			return err
		}
		if _, err := loadSessionSigningKeyEpoch(tx, fingerprint, now); err != nil {
			return err
		}
		return tx.Create(&SystemInstance{
			NodeName: nodeName, SessionSigningKey: fingerprint, LastSeenAt: now,
			SessionSigningKeyHeartbeatAt: now, StartedAt: common.StartTime,
		}).Error
	}))
}

func expireSigningKeyReadLeases(t *testing.T, db *gorm.DB) {
	t.Helper()
	// Model database time reaching a granted read lease without sleeping.
	// The next sweep must still observe the already-committed retiring fence.
	require.NoError(t, db.Model(&SessionSigningKeyEpoch{}).Where("fingerprint <> ?", sessionSigningKeyHead).
		Update("lease_until", 0).Error)
	invalidateUserSessionSigningKeyLease(db)
}

func findSessionBySID(t *testing.T, sessions []UserSession, sid string) UserSession {
	t.Helper()
	for _, session := range sessions {
		if session.SID == sid {
			return session
		}
	}
	t.Fatalf("session %s not found", sid)
	return UserSession{}
}

func TestUserSessionSigningKeyFingerprintIsDomainSeparatedAndNotTheSecret(t *testing.T) {
	setupSigningKeyTest(t)
	const secret = "d8-signing-key-secret-value"
	var fingerprint string
	withSessionSecret(t, secret, func() {
		fingerprint = UserSessionSigningKeyFingerprint()
		assert.Len(t, fingerprint, 64)
		_, err := hex.DecodeString(fingerprint)
		require.NoError(t, err)
		assert.NotContains(t, fingerprint, secret)
		assert.Equal(t, fingerprint, UserSessionSigningKeyFingerprint(), "the fingerprint is stable for one key")
	})
	withSessionSecret(t, secret+"-rotated", func() {
		rotated := UserSessionSigningKeyFingerprint()
		assert.Len(t, rotated, 64)
		assert.NotEqual(t, fingerprint, rotated, "a rotated key must not keep the old fingerprint")
		assert.NotContains(t, rotated, secret)
	})
	withSessionSecret(t, secret, func() {
		// Domain separation: the same secret under another label must not yield
		// this value, so the fingerprint cannot double as another credential.
		other := common.GenerateHMACWithKey([]byte(common.SessionSecret), "unrelated_credential_domain_v1")
		assert.NotEqual(t, other, UserSessionSigningKeyFingerprint())
	})
}

func TestUserSessionSigningKeyStampOnIssue(t *testing.T) {
	setupSigningKeyTest(t)
	now := time.Now().Unix()
	createUserSessionTestUser(t, 2101, 1)
	var issued *UserSession
	var expectedFingerprint string
	withSessionSecret(t, "d8-issue-secret", func() {
		expectedFingerprint = UserSessionSigningKeyFingerprint()
		issued = newTestUserSession("stamp-issued", 2101, now)
		require.NoError(t, CreateUserSession(issued))
	})
	var stored UserSession
	require.NoError(t, DB.Where("sid = ?", issued.SID).Take(&stored).Error)
	assert.Equal(t, issued.SigningKey, stored.SigningKey)
	assert.Equal(t, expectedFingerprint, stored.SigningKey)
	assert.NotEmpty(t, stored.SigningKey, "issuance stamps the active key fingerprint")
	assert.Len(t, stored.SigningKey, 64, "the stamp is the full fingerprint")
}

// TestRevokeStaleSigningKeyUserSessionsDatabaseMatrix covers real SQLite, MySQL
// and PostgreSQL, each with a fresh schema and a schema created by the previous
// release, both migrated twice.
func TestRevokeStaleSigningKeyUserSessionsDatabaseMatrix(t *testing.T) {
	for _, test := range sessionSigningKeyMatrix() {
		t.Run(test.name, func(t *testing.T) {
			db := openSessionSigningKeyDatabase(t, test)
			useSigningKeyDatabase(t, db, test.databaseType)
			for _, upgrade := range []bool{false, true} {
				t.Run(fmt.Sprintf("upgrade=%v", upgrade), func(t *testing.T) {
					cleanup := resetSessionSigningKeyTables(t, db, upgrade)
					t.Cleanup(cleanup)
					now := time.Now().Unix()
					const oldSecret = "d8-old-signing-secret"
					const newSecret = "d8-new-signing-secret"
					audit := AuditLog{EventId: "d8-audit", CreatedAt: now - 10, UserId: 2201, ActorRole: common.RoleCommonUser,
						Category: AuditCategoryLogin, Action: "auth.login.success", Success: true}
					require.NoError(t, DB.Create(&audit).Error)

					var oldFingerprint string
					withSessionSecret(t, oldSecret, func() {
						oldFingerprint = UserSessionSigningKeyFingerprint()
						current := sessionRowWithFingerprint("d8-old-issued", 2201, now, oldFingerprint)
						require.NoError(t, CreateUserSession(&current))
						// (a) A restart with the same key keeps every session.
						revoked, err := RevokeStaleUserSessions(now)
						require.NoError(t, err)
						if upgrade {
							assert.EqualValues(t, 1, revoked, "only the pre-feature legacy session needs re-login")
						} else {
							assert.Zero(t, revoked, "an unchanged SESSION_SECRET revokes nothing")
						}
					})
					var active int64
					require.NoError(t, DB.Model(&UserSession{}).Where("sid = ? AND status = ?", "d8-old-issued", UserSessionStatusActive).Count(&active).Error)
					assert.EqualValues(t, 1, active, "an unchanged key preserves the active session")

					for i := range 2 {
						stale := sessionRowWithFingerprint(fmt.Sprintf("d8-stale-%d", i), 2201, now, oldFingerprint)
						require.NoError(t, DB.Create(&stale).Error)
					}
					// A row written by the previous release carries no
					// fingerprint, so its key cannot be proven.
					if !upgrade {
						legacy := sessionRowWithFingerprint("d8-legacy", 2202, now, "")
						require.NoError(t, DB.Create(&legacy).Error)
					}
					// (b) A restart with a different key revokes exactly the
					// zombie rows and leaves the audit trail alone.
					var newFingerprint string
					var revoked int64
					withSessionSecret(t, newSecret, func() {
						newFingerprint = UserSessionSigningKeyFingerprint()
						current := newTestUserSession("d8-current", 2201, now)
						require.NoError(t, CreateUserSession(current))
						var err error
						revoked, err = RevokeStaleUserSessions(now)
						require.NoError(t, err)
						assert.Zero(t, revoked, "retirement waits for the old key's granted read lease")
						var retiring SessionSigningKeyEpoch
						require.NoError(t, db.Where("fingerprint = ?", oldFingerprint).Take(&retiring).Error)
						assert.Equal(t, "retiring", retiring.RetiredReason)
						assert.Zero(t, retiring.RetiredAt)
						expireSigningKeyReadLeases(t, db)
						revoked, err = RevokeStaleUserSessions(now)
						require.NoError(t, err)
					})
					if upgrade {
						assert.EqualValues(t, 3, revoked, "the legacy row was already retired on the first startup")
					} else {
						assert.EqualValues(t, 4, revoked, "three rows of the old key plus one row of unknowable key")
					}

					var sessions []UserSession
					require.NoError(t, DB.Order("sid").Find(&sessions).Error)
					require.Len(t, sessions, 5, "the sweep revokes, never deletes")
					survivor := findSessionBySID(t, sessions, "d8-current")
					assert.Equal(t, UserSessionStatusActive, survivor.Status, "a session of the active key stays active")
					assert.Equal(t, newFingerprint, survivor.SigningKey)
					for _, session := range sessions {
						if session.SID == "d8-current" {
							continue
						}
						assert.Equal(t, UserSessionStatusRevoked, session.Status, session.SID)
						assert.NotZero(t, session.RevokedAt, session.SID)
						if session.SID == "d8-legacy" {
							assert.Equal(t, UserSessionSigningKeyLegacyReason, session.RevokedReason)
						} else {
							assert.Equal(t, UserSessionSigningKeyRotatedReason, session.RevokedReason, session.SID)
						}
						assert.Equal(t, now, session.RevokedAt)
					}
					assert.Equal(t, UserSessionSigningKeyLegacyReason, findSessionBySID(t, sessions, "d8-legacy").RevokedReason,
						"an unknowable legacy key is recorded distinctly from a rotation")

					withSessionSecret(t, newSecret, func() {
						revoked, err := RevokeStaleUserSessions(now)
						require.NoError(t, err)
						assert.Zero(t, revoked, "a repeated startup finds nothing stale")
					})

					// (c) audit_logs keeps the row untouched.
					var auditAfter []AuditLog
					require.NoError(t, DB.Order("event_id").Find(&auditAfter).Error)
					require.Len(t, auditAfter, 1, "audit_logs must keep the row")
					assert.Equal(t, audit, auditAfter[0], "audit_logs must be untouched")
				})
			}
			t.Run("reporter-lease-boundaries", func(t *testing.T) {
				cleanup := resetSessionSigningKeyTables(t, db, false)
				t.Cleanup(cleanup)
				common.NodeName = "d8-lease-matrix-a"
				require.NoError(t, ReportSystemInstanceHeartbeat(common.NodeName, nil, common.StartTime))
				fingerprint := UserSessionSigningKeyFingerprint()
				aLeaseID := sessionSigningKeyReadLeaseID(common.NodeName, fingerprint)
				common.NodeName = "d8-lease-matrix-b"
				require.NoError(t, ReportSystemInstanceHeartbeat(common.NodeName, nil, common.StartTime))
				bLeaseID := sessionSigningKeyReadLeaseID(common.NodeName, fingerprint)
				_, err := RevokeStaleUserSessions(common.GetTimestamp())
				require.NoError(t, err)
				for _, leaseID := range []string{aLeaseID, bLeaseID} {
					var lease SessionSigningKeyEpoch
					require.NoError(t, db.Where("fingerprint = ?", leaseID).Take(&lease).Error)
					assert.Empty(t, lease.RetiredReason, "same-key nodes keep independent renewable leases")
				}
				now, err := sessionSigningKeyDBTime(db)
				require.NoError(t, err)
				heartbeatAt := now - SystemInstanceStaleAfterSeconds + 10
				require.NoError(t, db.Model(&SystemInstance{}).Where("node_name = ?", common.NodeName).
					Updates(map[string]any{"last_seen_at": heartbeatAt, "session_signing_key_heartbeat_at": heartbeatAt}).Error)
				require.NoError(t, db.Model(&SessionSigningKeyEpoch{}).Where("fingerprint = ?", bLeaseID).
					Update("lease_until", now+86400).Error)
				invalidateUserSessionSigningKeyLease(db)
				require.NoError(t, ensureUserSessionSigningKeyActive(db))
				var renewed SessionSigningKeyEpoch
				require.NoError(t, db.Where("fingerprint = ?", bLeaseID).Take(&renewed).Error)
				assert.Greater(t, renewed.LeaseUntil, now)
				assert.LessOrEqual(t, renewed.LeaseUntil, heartbeatAt+SystemInstanceStaleAfterSeconds)
				userSessionSigningKeyLease.RLock()
				deadline := userSessionSigningKeyLease.deadline
				userSessionSigningKeyLease.RUnlock()
				assert.Positive(t, time.Until(deadline))
				assert.LessOrEqual(t, time.Until(deadline), 8*time.Second)

				const callback = "test:d8-matrix-renewal-failure"
				forced := errors.New("lease renewal storage unavailable")
				require.NoError(t, db.Callback().Update().Before("gorm:update").Register(callback, func(tx *gorm.DB) {
					if fields, ok := tx.Statement.Dest.(map[string]any); ok && tx.Statement.Table == "session_signing_key_epochs" {
						if _, found := fields["lease_until"]; found {
							tx.AddError(forced)
						}
					}
				}))
				t.Cleanup(func() { assert.NoError(t, db.Callback().Update().Remove(callback)) })
				// The forced failure below bypasses the background loop's backoff,
				// so the successful renewal after recovery must not be skipped.
				invalidateUserSessionSigningKeyLease(db)
				require.ErrorIs(t, ensureUserSessionSigningKeyActive(db), forced)
				require.NoError(t, db.Callback().Update().Remove(callback))
				assert.ErrorIs(t, ensureUserSessionSigningKeyActive(db), ErrUserSessionInactive,
					"readable SQL does not recover an observed renewal failure")
				ResetUserSessionSigningKeyState()
				assert.ErrorIs(t, ensureUserSessionSigningKeyActive(db), ErrUserSessionInactive,
					"store lifecycle reset cannot bypass the failed-reporter latch")
				require.NoError(t, ReportSystemInstanceHeartbeat(common.NodeName, nil, common.StartTime))
				require.NoError(t, ensureUserSessionSigningKeyActive(db))
			})
			t.Run("concurrent-first-cleanup", func(t *testing.T) {
				cleanup := resetSessionSigningKeyTables(t, db, false)
				t.Cleanup(cleanup)
				now := common.GetTimestamp()
				fingerprint := strings.Repeat("a", 64)
				for i := range 2 {
					seedSigningKeyReporter(t, db, fmt.Sprintf("d8-concurrent-%d", i), fingerprint)
				}
				live := sessionRowWithFingerprint("d8-concurrent-live", 2201, now, fingerprint)
				stale := sessionRowWithFingerprint("d8-concurrent-stale", 2201, now, strings.Repeat("b", 64))
				require.NoError(t, db.Create(&live).Error)
				require.NoError(t, db.Create(&stale).Error)
				start := make(chan struct{})
				type result struct {
					revoked int64
					err     error
				}
				results := make(chan result, 2)
				var workers sync.WaitGroup
				for i := range 2 {
					workers.Add(1)
					go func() {
						defer workers.Done()
						<-start
						revoked, err := revokeStaleUserSessionsForKey(db, fingerprint, fmt.Sprintf("d8-concurrent-%d", i), now)
						results <- result{revoked, err}
					}()
				}
				close(start)
				workers.Wait()
				close(results)
				var revoked int64
				for result := range results {
					require.NoError(t, result.err)
					revoked += result.revoked
				}
				assert.EqualValues(t, 1, revoked, "concurrent first cleanup revokes each stale session exactly once")
				var stored UserSession
				require.NoError(t, db.Where("sid = ?", live.SID).Take(&stored).Error)
				stored.RefreshHash = strings.TrimSpace(stored.RefreshHash)
				assert.Equal(t, live, stored)
				stored = UserSession{}
				require.NoError(t, db.Where("sid = ?", stale.SID).Take(&stored).Error)
				assert.Equal(t, UserSessionStatusRevoked, stored.Status)
			})
			t.Run("same-head-fences-stale-disagreement-key", func(t *testing.T) {
				cleanup := resetSessionSigningKeyTables(t, db, false)
				t.Cleanup(cleanup)
				now := common.GetTimestamp()
				var otherFingerprint string
				common.NodeName = "d8-head-a"
				withSessionSecret(t, "d8-head-a-secret", func() {
					_, err := RevokeStaleUserSessions(now)
					require.NoError(t, err)
				})
				common.NodeName = "d8-other-b"
				withSessionSecret(t, "d8-other-b-secret", func() {
					otherFingerprint = UserSessionSigningKeyFingerprint()
					count, err := RevokeStaleUserSessions(now)
					require.NoError(t, err)
					require.Zero(t, count, "live disagreement preserves both identities")
					require.NoError(t, CreateUserSession(newTestUserSession("d8-other-issued", 2201, now)))
				})
				require.NoError(t, db.Model(&SystemInstance{}).Where("node_name = ?", "d8-other-b").Update("last_seen_at", now-SystemInstanceStaleAfterSeconds-1).Error)
				common.NodeName = "d8-head-a"
				withSessionSecret(t, "d8-head-a-secret", func() {
					count, err := RevokeStaleUserSessions(now)
					require.NoError(t, err)
					assert.Zero(t, count, "same head waits for the other key's granted read lease")
				})
				var before SessionSigningKeyEpoch
				require.NoError(t, db.Where("fingerprint = ?", otherFingerprint).Take(&before).Error)
				require.Equal(t, "retiring", before.RetiredReason, "same head must fence the no-longer-live disagreement key")
				assert.Zero(t, before.RetiredAt)
				common.NodeName = "d8-other-b"
				withSessionSecret(t, "d8-other-b-secret", func() {
					_, err := RevokeStaleUserSessions(now)
					require.NoError(t, err)
					_, err = GetUserSessionCached("d8-other-issued")
					assert.ErrorIs(t, err, ErrUserSessionInactive, "retiring cannot renew")
					assert.ErrorIs(t, CreateUserSession(newTestUserSession("d8-other-denied", 2201, now)), ErrUserSessionInactive)
				})
				var after SessionSigningKeyEpoch
				require.NoError(t, db.Where("fingerprint = ?", otherFingerprint).Take(&after).Error)
				assert.Equal(t, before.LeaseUntil, after.LeaseUntil, "an old worker cannot indefinitely postpone retirement")
				expireSigningKeyReadLeases(t, db)
				common.NodeName = "d8-head-a"
				withSessionSecret(t, "d8-head-a-secret", func() {
					count, err := RevokeStaleUserSessions(now)
					require.NoError(t, err)
					assert.EqualValues(t, 1, count)
				})
			})
			t.Run("concurrent-mixed-first-start", func(t *testing.T) {
				cleanup := resetSessionSigningKeyTables(t, db, false)
				t.Cleanup(cleanup)
				now := common.GetTimestamp()
				fingerprints := []string{strings.Repeat("c", 64), strings.Repeat("d", 64)}
				for i, fingerprint := range fingerprints {
					seedSigningKeyReporter(t, db, fmt.Sprintf("d8-mixed-%d", i), fingerprint)
					session := sessionRowWithFingerprint(fmt.Sprintf("d8-mixed-session-%d", i), 2201, now, fingerprint)
					require.NoError(t, db.Create(&session).Error)
				}
				start := make(chan struct{})
				errors := make(chan error, 2)
				counts := make(chan int64, 2)
				var workers sync.WaitGroup
				for i, fingerprint := range fingerprints {
					workers.Add(1)
					go func() {
						defer workers.Done()
						<-start
						count, err := revokeStaleUserSessionsForKey(db, fingerprint, fmt.Sprintf("d8-mixed-%d", i), now)
						errors <- err
						counts <- count
					}()
				}
				close(start)
				workers.Wait()
				for range 2 {
					require.NoError(t, <-errors)
					assert.Zero(t, <-counts, "different live keys cannot elect competing cleanup authorities")
				}
				var active int64
				require.NoError(t, db.Model(&UserSession{}).Where("status = ?", UserSessionStatusActive).Count(&active).Error)
				assert.EqualValues(t, 2, active)
			})
		})
	}
}

// TestRevokeStaleSigningKeyUserSessionsKeepsExplicitRevocation proves the sweep
// revokes instead of deleting, so the online session list stops offering
// zombies while the existing retention policy stays in charge of deletion.
func TestRevokeStaleSigningKeyUserSessionsKeepsExplicitRevocation(t *testing.T) {
	setupSigningKeyTest(t)
	now := time.Now().Unix()
	createUserSessionTestUser(t, 2202, 1)
	staleFingerprint := strings.Repeat("2", 64)
	stale := sessionRowWithFingerprint("d8-revoked-stale", 2202, now, staleFingerprint)
	require.NoError(t, DB.Create(&stale).Error)
	alreadyRevoked := sessionRowWithFingerprint("d8-already-revoked", 2202, now, staleFingerprint)
	alreadyRevoked.Status = UserSessionStatusRevoked
	alreadyRevoked.RevokedAt = now - 100
	alreadyRevoked.RevokedReason = "logout"
	require.NoError(t, DB.Create(&alreadyRevoked).Error)
	expired := sessionRowWithFingerprint("d8-expired-stale", 2202, now, staleFingerprint)
	expired.ExpiresAt = now - 10
	require.NoError(t, DB.Create(&expired).Error)

	withSessionSecret(t, "d8-newer-secret", func() {
		revoked, err := RevokeStaleUserSessions(now)
		require.NoError(t, err)
		assert.EqualValues(t, 1, revoked, "only an unexpired active session needs key revocation")
	})
	var sessions []UserSession
	require.NoError(t, DB.Where("user_id = ?", 2202).Order("sid").Find(&sessions).Error)
	require.Len(t, sessions, 3, "zombies are revoked, never deleted by the sweep")
	for _, session := range sessions {
		if session.SID == alreadyRevoked.SID {
			assert.Equal(t, "logout", session.RevokedReason, "an existing revocation reason is preserved")
			assert.EqualValues(t, alreadyRevoked.RevokedAt, session.RevokedAt)
			continue
		}
		if session.SID == expired.SID {
			assert.Equal(t, expired, session, "expiry cleanup retains ownership of expired rows")
			continue
		}
		assert.Equal(t, UserSessionStatusRevoked, session.Status)
		assert.Equal(t, UserSessionSigningKeyRotatedReason, session.RevokedReason)
	}
	// The session list is what the user sees, so no zombie may remain in it.
	listed, err := ListActiveUserSessions(2202, "", now)
	require.NoError(t, err)
	assert.Empty(t, listed, "no active zombie remains in the session list")
}

// TestRevokeStaleSigningKeyUserSessionsNeedsClusterAgreement covers a multi-node
// deployment: a forgotten instance still running the previous SESSION_SECRET
// must not be able to log the whole cluster out, and the rotated nodes must not
// log out that instance's users before it is updated either. Every node reports
// its key; the sweep only runs once they agree.
func TestRevokeStaleSigningKeyUserSessionsNeedsClusterAgreement(t *testing.T) {
	setupSigningKeyTest(t)
	now := time.Now().Unix()
	createUserSessionTestUser(t, 2203, 1)
	const rotatedSecret = "d8-rotated-cluster-secret"
	const staleSecret = "d8-stale-cluster-secret"
	previousSecret := common.SessionSecret
	common.SessionSecret = rotatedSecret
	rotatedFingerprint := UserSessionSigningKeyFingerprint()
	common.SessionSecret = staleSecret
	staleFingerprint := UserSessionSigningKeyFingerprint()
	common.SessionSecret = previousSecret
	common.NodeName, common.StartTime = "d8-old-node", now-3600
	withSessionSecret(t, staleSecret, func() {
		revoked, err := RevokeStaleUserSessions(now)
		require.NoError(t, err)
		assert.Zero(t, revoked)
	})
	for _, node := range []SystemInstance{
		{NodeName: "d8-new-node", SessionSigningKey: rotatedFingerprint, StartedAt: now - 60, LastSeenAt: now},
	} {
		require.NoError(t, DB.Create(&node).Error)
	}
	live := sessionRowWithFingerprint("d8-live-new-key", 2203, now, rotatedFingerprint)
	stale := sessionRowWithFingerprint("d8-live-old-key", 2203, now, staleFingerprint)
	require.NoError(t, DB.Create(&live).Error)
	require.NoError(t, DB.Create(&stale).Error)

	// A forgotten node is still live under the previous secret.
	common.NodeName, common.StartTime = "d8-old-node", now-3600
	withSessionSecret(t, staleSecret, func() {
		revoked, err := RevokeStaleUserSessions(now)
		require.NoError(t, err)
		assert.Zero(t, revoked, "an old-key node cannot revoke the live new-key session")
		assert.Equal(t, staleFingerprint, UserSessionSigningKeyFingerprint(), "the local identity cannot adopt a fingerprint as a signing key")
	})

	// A rotated node now sees the disagreement and must not sweep.
	common.NodeName, common.StartTime = "d8-new-node", now-60
	withSessionSecret(t, rotatedSecret, func() {
		revoked, err := RevokeStaleUserSessions(now)
		require.NoError(t, err)
		assert.Zero(t, revoked, "an inconsistent cluster must not destroy sessions")
	})
	var stored UserSession
	require.NoError(t, DB.Where("sid = ?", live.SID).Take(&stored).Error)
	assert.Equal(t, live, stored, "the live session is neither relabeled nor revoked while instances disagree")

	// The stale node is updated and restarted: it can no longer be live under
	// its old key, so it stops having an opinion.
	require.NoError(t, DB.Model(&SystemInstance{}).Where("node_name = ?", "d8-old-node").
		Update("last_seen_at", now-SystemInstanceStaleAfterSeconds-1).Error)
	withSessionSecret(t, rotatedSecret, func() {
		revoked, err := RevokeStaleUserSessions(now)
		require.NoError(t, err)
		assert.Zero(t, revoked, "the retiring fence commits before outstanding leases drain")
		expireSigningKeyReadLeases(t, DB)
		revoked, err = RevokeStaleUserSessions(now)
		require.NoError(t, err)
		assert.EqualValues(t, 1, revoked, "the old-key session is retired after cluster agreement and lease drain")
	})
	require.NoError(t, DB.Where("sid = ?", live.SID).Take(&stored).Error)
	stored.RefreshHash = strings.TrimSpace(stored.RefreshHash)
	assert.Equal(t, live, stored)
	stored = UserSession{}
	require.NoError(t, DB.Where("sid = ?", stale.SID).Take(&stored).Error)
	assert.Equal(t, UserSessionStatusRevoked, stored.Status)
	assert.Equal(t, UserSessionSigningKeyRotatedReason, stored.RevokedReason)
	// A forgotten retired-key node later restarts alone. Liveness cannot make
	// an already-superseded signing identity authoritative again.
	require.NoError(t, DB.Model(&SystemInstance{}).Where("node_name = ?", "d8-new-node").
		Update("last_seen_at", now-SystemInstanceStaleAfterSeconds-1).Error)
	common.NodeName = "d8-old-node"
	withSessionSecret(t, staleSecret, func() {
		revoked, err := RevokeStaleUserSessions(now)
		require.NoError(t, err)
		assert.Zero(t, revoked, "a retired signing key cannot regain destructive authority")
	})
	stored = UserSession{}
	require.NoError(t, DB.Where("sid = ?", live.SID).Take(&stored).Error)
	stored.RefreshHash = strings.TrimSpace(stored.RefreshHash)
	assert.Equal(t, live, stored)
}

func TestUserSessionSigningKeyLegacyRowsRequireReLogin(t *testing.T) {
	setupSigningKeyTest(t)
	now := time.Now().Unix()
	createUserSessionTestUser(t, 2204, 1)
	// First deployment of this feature: rows issued by the previous release
	// carry no fingerprint and the old key is not knowable.
	legacy := sessionRowWithFingerprint("d8-first-deploy", 2204, now, "")
	require.NoError(t, DB.Create(&legacy).Error)
	withSessionSecret(t, "d8-first-deploy-secret", func() {
		revoked, err := RevokeStaleUserSessions(now)
		require.NoError(t, err)
		assert.EqualValues(t, 1, revoked, "an unknown key cannot be proven valid")
	})
	var stored UserSession
	require.NoError(t, DB.Where("sid = ?", legacy.SID).Take(&stored).Error)
	assert.Equal(t, UserSessionStatusRevoked, stored.Status)
	assert.Equal(t, UserSessionSigningKeyLegacyReason, stored.RevokedReason)
}

func TestSigningKeyCleanupInvalidatesCachedActiveSession(t *testing.T) {
	setupSigningKeyReporterTest(t)
	useUserCacheMiniRedis(t)
	now := common.GetTimestamp()
	stale := sessionRowWithFingerprint("d8-cached-stale", 2205, now, strings.Repeat("f", 64))
	require.NoError(t, DB.Create(&stale).Error)
	require.NoError(t, writeUserSessionCache(stale.cacheEntry(), userSessionCacheDeadline()))
	_, err := GetUserSessionCached(stale.SID)
	require.NoError(t, err)
	revoked, err := RevokeStaleUserSessions(now)
	require.NoError(t, err)
	assert.EqualValues(t, 1, revoked)
	_, err = GetUserSessionCached(stale.SID)
	assert.ErrorIs(t, err, ErrUserSessionInactive, "cached active state cannot resurrect a revoked session")
}

func TestRetiredSigningKeyRejectsOldRedisSessionAndIssuance(t *testing.T) {
	setupSigningKeyTest(t)
	useUserCacheMiniRedis(t)
	now := common.GetTimestamp()
	var oldSession *UserSession
	withSessionSecret(t, "d8-redis-old-secret", func() {
		oldSession = newTestUserSession("d8-old-namespace", 2206, now)
		require.NoError(t, CreateUserSession(oldSession))
		_, err := RevokeStaleUserSessions(now)
		require.NoError(t, err)
		_, err = GetUserSessionCached(oldSession.SID)
		require.NoError(t, err)
	})
	withSessionSecret(t, "d8-redis-new-secret", func() {
		revoked, err := RevokeStaleUserSessions(now)
		require.NoError(t, err)
		assert.Zero(t, revoked, "previously granted reads drain before final retirement")
		expireSigningKeyReadLeases(t, DB)
		revoked, err = RevokeStaleUserSessions(now)
		require.NoError(t, err)
		assert.EqualValues(t, 1, revoked)
	})
	withSessionSecret(t, "d8-redis-old-secret", func() {
		// Its Redis key is derived from the old secret and cannot be erased by
		// the new process using only a fingerprint. The persisted retirement
		// fence must therefore reject it before any active cache is trusted.
		_, err := GetUserSessionCached(oldSession.SID)
		assert.ErrorIs(t, err, ErrUserSessionInactive)
		issued := newTestUserSession("d8-rejected-old-issue", 2206, now)
		assert.ErrorIs(t, CreateUserSession(issued), ErrUserSessionInactive)
		var count int64
		require.NoError(t, DB.Model(&UserSession{}).Where("sid = ?", issued.SID).Count(&count).Error)
		assert.Zero(t, count)
	})
}

func TestSigningKeyFenceReadFailureDoesNotTrustCache(t *testing.T) {
	setupSigningKeyReporterTest(t)
	useUserCacheMiniRedis(t)
	now := common.GetTimestamp()
	session := newTestUserSession("d8-fence-db-failure", 2207, now)
	require.NoError(t, CreateUserSession(session))
	require.NoError(t, DB.Migrator().DropTable(&SessionSigningKeyEpoch{}))
	invalidateUserSessionSigningKeyLease(DB) // A restart has no process-local lease.
	_, err := GetUserSessionCached(session.SID)
	assert.Error(t, err, "an unavailable authority store must not authenticate from cache on restart")
	assert.Error(t, CreateUserSession(newTestUserSession("d8-fence-rejected-issue", 2207, now)))
}

func TestSigningKeyHeartbeatKeepsValidSessionCacheDatabaseFree(t *testing.T) {
	setupSigningKeyReporterTest(t)
	useUserCacheMiniRedis(t)
	session := newTestUserSession("d8-hot-heartbeat", 2208, common.GetTimestamp())
	require.NoError(t, CreateUserSession(session))
	_, err := RevokeStaleUserSessions(common.GetTimestamp())
	require.NoError(t, err)

	const callback = "test:d8-authority-storage-failure"
	require.NoError(t, DB.Callback().Query().Before("gorm:query").Register(callback, func(tx *gorm.DB) {
		tx.AddError(errors.New("authority storage unavailable"))
	}))
	t.Cleanup(func() { assert.NoError(t, DB.Callback().Query().Remove(callback)) })
	_, err = GetUserSessionCached(session.SID)
	require.NoError(t, err, "a live heartbeat and signed session cache require no SQL")

	// A failed authority refresh invalidates the earlier success immediately.
	_, err = RevokeStaleUserSessions(common.GetTimestamp())
	require.Error(t, err)
	_, err = GetUserSessionCached(session.SID)
	assert.Error(t, err, "refresh failure cannot leave an earlier allow cached")
	require.NoError(t, DB.Callback().Query().Remove(callback))
	require.NoError(t, ReportSystemInstanceHeartbeat(sessionSigningKeyNodeName(), nil, common.StartTime))
	require.NoError(t, renewSigningKeyReadLease(t))
	_, err = RevokeStaleUserSessions(common.GetTimestamp())
	require.NoError(t, err)
	_, err = GetUserSessionCached(session.SID)
	require.NoError(t, err, "a verified heartbeat restores the normal path")
}

func TestSigningKeyHeartbeatExpiresBeforeItsReporterCanBeStale(t *testing.T) {
	setupSigningKeyReporterTest(t)
	useUserCacheMiniRedis(t)
	now := common.GetTimestamp()
	session := newTestUserSession("d8-expired-heartbeat", 2209, now)
	require.NoError(t, CreateUserSession(session))
	_, err := RevokeStaleUserSessions(now)
	require.NoError(t, err)
	userSessionSigningKeyLease.Lock()
	userSessionSigningKeyLease.deadline = time.Now().Add(-time.Second)
	userSessionSigningKeyLease.Unlock()
	require.NoError(t, DB.Migrator().DropTable(&SessionSigningKeyEpoch{}))
	_, err = GetUserSessionCached(session.SID)
	assert.Error(t, err, "an old heartbeat cannot authorize a hot session without the authority store")
}

func TestSigningKeyHeartbeatCannotAuthorizeAnotherProcessKey(t *testing.T) {
	setupSigningKeyTest(t)
	useUserCacheMiniRedis(t)
	now := common.GetTimestamp()
	var oldSession *UserSession
	withSessionSecret(t, "d8-cached-process-old", func() {
		oldSession = newTestUserSession("d8-process-old", 2210, now)
		require.NoError(t, CreateUserSession(oldSession))
		_, err := RevokeStaleUserSessions(now)
		require.NoError(t, err)
	})
	withSessionSecret(t, "d8-cached-process-new", func() {
		_, err := RevokeStaleUserSessions(now)
		require.NoError(t, err)
	})
	withSessionSecret(t, "d8-cached-process-old", func() {
		_, err := GetUserSessionCached(oldSession.SID)
		assert.ErrorIs(t, err, ErrUserSessionInactive, "new-key heartbeat never authorizes an old cache namespace")
		assert.ErrorIs(t, CreateUserSession(newTestUserSession("d8-process-old-reissue", 2210, now)), ErrUserSessionInactive)
	})
}

func TestSigningKeyStoreLifecycleResetCannotTrustOldNamespace(t *testing.T) {
	setupSigningKeyReporterTest(t)
	useUserCacheMiniRedis(t)
	session := newTestUserSession("d8-restored-store", 2211, common.GetTimestamp())
	require.NoError(t, CreateUserSession(session))
	oldNamespace := userSessionCacheKey(session.SID)
	// Restore the authority schema behind the exact same GORM handle/pool.
	ResetUserSessionSigningKeyState()
	require.NoError(t, DB.Migrator().DropTable(&SessionSigningKeyEpoch{}))
	require.NoError(t, DB.AutoMigrate(&SessionSigningKeyEpoch{}))
	_, err := GetUserSessionCached(session.SID)
	require.Error(t, err, "a restored store needs a new committed heartbeat; reads cannot bootstrap it")
	require.NoError(t, ReportSystemInstanceHeartbeat(sessionSigningKeyNodeName(), nil, common.StartTime))
	_, err = GetUserSessionCached(session.SID)
	require.NoError(t, err, "the committed recovery heartbeat re-arms the restored epoch read lease")
	assert.NotEqual(t, oldNamespace, userSessionCacheKey(session.SID))

	ResetUserSessionSigningKeyState()
	require.NoError(t, DB.Migrator().DropTable(&SessionSigningKeyEpoch{}))
	_, err = GetUserSessionCached(session.SID)
	assert.Error(t, err, "a reset followed by failed initialization stays closed")
}

func TestSigningKeyLeaseIsBoundedByDatabaseTime(t *testing.T) {
	setupSigningKeyReporterTest(t)
	now, err := sessionSigningKeyDBTime(DB)
	require.NoError(t, err)
	leaseID := sessionSigningKeyReadLeaseID(sessionSigningKeyNodeName(), UserSessionSigningKeyFingerprint())
	require.NoError(t, DB.Model(&SessionSigningKeyEpoch{}).Where("fingerprint = ?", leaseID).
		Update("lease_until", now+86400).Error)
	// The reporter has ten seconds left, even though an old lease is far in
	// the future. Neither renewal nor the local monotonic deadline may use it.
	heartbeatAt := now - SystemInstanceStaleAfterSeconds + 10
	require.NoError(t, DB.Model(&SystemInstance{}).Where("node_name = ?", sessionSigningKeyNodeName()).
		Updates(map[string]any{"last_seen_at": heartbeatAt, "session_signing_key_heartbeat_at": heartbeatAt}).Error)
	invalidateUserSessionSigningKeyLease(DB)
	require.NoError(t, ensureUserSessionSigningKeyActive(DB))
	var identity SessionSigningKeyEpoch
	require.NoError(t, DB.Where("fingerprint = ?", leaseID).Take(&identity).Error)
	assert.LessOrEqual(t, identity.LeaseUntil, heartbeatAt+SystemInstanceStaleAfterSeconds,
		"a skewed stored lease cannot outlive the node's persisted heartbeat")
	userSessionSigningKeyLease.RLock()
	deadline := userSessionSigningKeyLease.deadline
	userSessionSigningKeyLease.RUnlock()
	assert.Positive(t, time.Until(deadline))
	assert.LessOrEqual(t, time.Until(deadline), 8*time.Second,
		"the positive deadline uses the remaining DB lease, not a fresh fixed window")
}

func TestSigningKeyReporterOwnsAuthorityBootstrapAndRecovery(t *testing.T) {
	setupSigningKeyTest(t)
	useUserCacheMiniRedis(t)
	for _, target := range []any{&SessionSigningKeyEpoch{}, &SystemInstance{}} {
		require.NoError(t, DB.Session(&gorm.Session{AllowGlobalUpdate: true}).Delete(target).Error)
	}
	ResetUserSessionSigningKeyState()
	now := common.GetTimestamp()
	session := newTestUserSession("d8-no-self-bootstrap", 2212, now)
	require.Error(t, CreateUserSession(session), "issuance cannot bootstrap the signing head")
	require.Error(t, ensureUserSessionSigningKeyActive(DB), "a read cannot create authority")
	var count int64
	require.NoError(t, DB.Model(&SessionSigningKeyEpoch{}).Count(&count).Error)
	assert.Zero(t, count, "failed reads leave the authority table empty")
	require.NoError(t, DB.Model(&UserSession{}).Where("sid = ?", session.SID).Count(&count).Error)
	assert.Zero(t, count)

	const callback = "test:d8-heartbeat-lease-write-failure"
	forced := errors.New("heartbeat lease persistence rejected")
	require.NoError(t, DB.Callback().Update().Before("gorm:update").Register(callback, func(tx *gorm.DB) {
		if tx.Statement.Table == "session_signing_key_epochs" {
			if fields, ok := tx.Statement.Dest.(map[string]any); ok {
				if _, found := fields["lease_fingerprint"]; found {
					tx.AddError(forced)
				}
			}
		}
	}))
	t.Cleanup(func() { assert.NoError(t, DB.Callback().Update().Remove(callback)) })
	assert.ErrorIs(t, ReportSystemInstanceHeartbeat(sessionSigningKeyNodeName(), nil, common.StartTime), forced)
	require.NoError(t, DB.Model(&SystemInstance{}).Count(&count).Error)
	assert.Zero(t, count, "node report rolls back with the failed durable lease")
	require.NoError(t, DB.Model(&SessionSigningKeyEpoch{}).Count(&count).Error)
	assert.Zero(t, count, "head and fingerprint creation share that transaction")
	require.NoError(t, DB.Callback().Update().Remove(callback))
	require.Error(t, ensureUserSessionSigningKeyActive(DB), "readable storage cannot clear the failed reporter latch")
	require.NoError(t, ReportSystemInstanceHeartbeat(sessionSigningKeyNodeName(), nil, common.StartTime))
	require.NoError(t, renewSigningKeyReadLease(t))
	require.NoError(t, CreateUserSession(session))

	key := userSessionCacheKey(session.SID)
	require.NoError(t, ReportSystemInstanceHeartbeat(sessionSigningKeyNodeName(), nil, common.StartTime))
	assert.Equal(t, key, userSessionCacheKey(session.SID), "a healthy heartbeat preserves the signed hot cache")
	const queryFailure = "test:d8-healthy-heartbeat-cache"
	require.NoError(t, DB.Callback().Query().Before("gorm:query").Register(queryFailure, func(tx *gorm.DB) {
		tx.AddError(errors.New("database reads unavailable"))
	}))
	t.Cleanup(func() { assert.NoError(t, DB.Callback().Query().Remove(queryFailure)) })
	_, err := GetUserSessionCached(session.SID)
	require.NoError(t, err, "healthy heartbeats do not force SQL on a valid signed cache")
}

func TestSigningKeyLeaseRenewalRequiresExistingFreshReporter(t *testing.T) {
	for _, test := range []struct {
		name   string
		change func(*testing.T, *gorm.DB, int64, string)
	}{
		{name: "missing node", change: func(t *testing.T, db *gorm.DB, _ int64, _ string) {
			require.NoError(t, db.Delete(&SystemInstance{}, "node_name = ?", sessionSigningKeyNodeName()).Error)
		}},
		{name: "changed key", change: func(t *testing.T, db *gorm.DB, _ int64, _ string) {
			require.NoError(t, db.Model(&SystemInstance{}).Where("node_name = ?", sessionSigningKeyNodeName()).Update("session_signing_key", strings.Repeat("e", 64)).Error)
		}},
		{name: "missing durable lease", change: func(t *testing.T, db *gorm.DB, _ int64, leaseID string) {
			require.NoError(t, db.Delete(&SessionSigningKeyEpoch{}, "fingerprint = ?", leaseID).Error)
		}},
		{name: "stale heartbeat", change: func(t *testing.T, db *gorm.DB, now int64, _ string) {
			require.NoError(t, db.Model(&SystemInstance{}).Where("node_name = ?", sessionSigningKeyNodeName()).Update("session_signing_key_heartbeat_at", now-SystemInstanceStaleAfterSeconds).Error)
		}},
		{name: "stale node", change: func(t *testing.T, db *gorm.DB, now int64, _ string) {
			require.NoError(t, db.Model(&SystemInstance{}).Where("node_name = ?", sessionSigningKeyNodeName()).Update("last_seen_at", now-SystemInstanceStaleAfterSeconds).Error)
		}},
		{name: "future heartbeat", change: func(t *testing.T, db *gorm.DB, now int64, _ string) {
			require.NoError(t, db.Model(&SystemInstance{}).Where("node_name = ?", sessionSigningKeyNodeName()).Update("session_signing_key_heartbeat_at", now+86400).Error)
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			setupSigningKeyReporterTest(t)
			useUserCacheMiniRedis(t)
			session := newTestUserSession("d8-renew-reporter", 2213, common.GetTimestamp())
			require.NoError(t, CreateUserSession(session))
			now, err := sessionSigningKeyDBTime(DB)
			require.NoError(t, err)
			leaseID := sessionSigningKeyReadLeaseID(sessionSigningKeyNodeName(), UserSessionSigningKeyFingerprint())
			test.change(t, DB, now, leaseID)
			invalidateUserSessionSigningKeyLease(DB)
			_, err = GetUserSessionCached(session.SID)
			require.Error(t, err, "a prior valid cache cannot bypass the reporter boundary")
			// Restoring only readable metadata is not a successful heartbeat.
			require.NoError(t, UpsertSystemInstance(sessionSigningKeyNodeName(), nil, common.StartTime, now))
			_, err = GetUserSessionCached(session.SID)
			assert.Error(t, err)
			require.NoError(t, ReportSystemInstanceHeartbeat(sessionSigningKeyNodeName(), nil, common.StartTime))
			require.NoError(t, renewSigningKeyReadLease(t))
			_, err = GetUserSessionCached(session.SID)
			require.NoError(t, err)
		})
	}
}

func TestSigningKeyExistingLeaseRenewsBetweenHeartbeats(t *testing.T) {
	setupSigningKeyReporterTest(t)
	useUserCacheMiniRedis(t)
	session := newTestUserSession("d8-renew-without-gap", 2214, common.GetTimestamp())
	require.NoError(t, CreateUserSession(session))
	now, err := sessionSigningKeyDBTime(DB)
	require.NoError(t, err)
	leaseID := sessionSigningKeyReadLeaseID(sessionSigningKeyNodeName(), UserSessionSigningKeyFingerprint())
	require.NoError(t, DB.Model(&SessionSigningKeyEpoch{}).Where("fingerprint = ?", leaseID).Update("lease_until", now).Error)
	invalidateUserSessionSigningKeyLease(DB)
	_, err = GetUserSessionCached(session.SID)
	require.NoError(t, err, "a fresh reporter renews its existing lease at the heartbeat interval boundary")
	var lease SessionSigningKeyEpoch
	require.NoError(t, DB.Where("fingerprint = ?", leaseID).Take(&lease).Error)
	assert.Greater(t, lease.LeaseUntil, now+2)
	var reporter SystemInstance
	require.NoError(t, DB.Where("node_name = ?", sessionSigningKeyNodeName()).Take(&reporter).Error)
	assert.LessOrEqual(t, lease.LeaseUntil, reporter.SessionSigningKeyHeartbeatAt+SystemInstanceStaleAfterSeconds)
}

func TestSigningKeyFailedRenewalNeedsCommittedHeartbeat(t *testing.T) {
	setupSigningKeyReporterTest(t)
	useUserCacheMiniRedis(t)
	session := newTestUserSession("d8-renew-failure-recovery", 2215, common.GetTimestamp())
	require.NoError(t, CreateUserSession(session))
	invalidateUserSessionSigningKeyLease(DB)
	const callback = "test:d8-read-lease-renewal-failure"
	forced := errors.New("durable lease renewal rejected")
	require.NoError(t, DB.Callback().Update().Before("gorm:update").Register(callback, func(tx *gorm.DB) {
		if tx.Statement.Table == "session_signing_key_epochs" {
			if fields, ok := tx.Statement.Dest.(map[string]any); ok {
				if _, found := fields["lease_until"]; found {
					tx.AddError(forced)
				}
			}
		}
	}))
	t.Cleanup(func() { assert.NoError(t, DB.Callback().Update().Remove(callback)) })
	_, err := GetUserSessionCached(session.SID)
	require.ErrorIs(t, err, forced)
	require.NoError(t, DB.Callback().Update().Remove(callback))
	_, err = RevokeStaleUserSessions(common.GetTimestamp())
	require.NoError(t, err, "cleanup may succeed but does not certify heartbeat recovery")
	_, err = GetUserSessionCached(session.SID)
	assert.ErrorIs(t, err, ErrUserSessionInactive, "readable storage and successful cleanup cannot reset the failure latch")
	ResetUserSessionSigningKeyState()
	_, err = GetUserSessionCached(session.SID)
	assert.ErrorIs(t, err, ErrUserSessionInactive, "a store reset cannot clear an observed reporter failure either")
	original := DB
	replacement, err := gorm.Open(original.Dialector, &gorm.Config{})
	require.NoError(t, err)
	replacementPool, err := replacement.DB()
	require.NoError(t, err)
	require.NotSame(t, original.Config.ConnPool, replacement.Config.ConnPool)
	DB = replacement
	t.Cleanup(func() {
		DB = original
		assert.NoError(t, replacementPool.Close())
	})
	_, err = GetUserSessionCached(session.SID)
	assert.ErrorIs(t, err, ErrUserSessionInactive, "reopening the same store behind a new handle and pool cannot reset the failure latch")
	assert.ErrorIs(t, CreateUserSession(newTestUserSession("d8-renew-latched-issue", 2215, common.GetTimestamp())), ErrUserSessionInactive)
	require.NoError(t, ReportSystemInstanceHeartbeat(sessionSigningKeyNodeName(), nil, common.StartTime))
	require.NoError(t, renewSigningKeyReadLease(t))
	_, err = GetUserSessionCached(session.SID)
	require.NoError(t, err)
}

func TestSigningKeyFailedReporterCannotSwitchToPreviouslyReportedIdentity(t *testing.T) {
	for _, test := range []struct {
		name    string
		newNode bool
		newKey  bool
	}{
		{name: "node only", newNode: true},
		{name: "key only", newKey: true},
		{name: "node and key", newNode: true, newKey: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			setupSigningKeyReporterTest(t)
			originalNode, originalSecret := common.NodeName, common.SessionSecret
			t.Cleanup(func() { common.NodeName, common.SessionSecret = originalNode, originalSecret })
			targetNode, targetSecret := originalNode, originalSecret
			if test.newNode {
				targetNode = "d8-existing-peer"
			}
			if test.newKey {
				targetSecret += "-existing-peer-key"
			}
			// The target already has fresh reporter and durable lease rows before
			// the local reporter fails. Those rows cannot certify its recovery.
			common.NodeName, common.SessionSecret = targetNode, targetSecret
			require.NoError(t, ReportSystemInstanceHeartbeat(common.NodeName, nil, common.StartTime))
			common.NodeName, common.SessionSecret = originalNode, originalSecret
			require.NoError(t, ReportSystemInstanceHeartbeat(common.NodeName, nil, common.StartTime))
			const callback = "test:d8-identity-switch-report-failure"
			forced := errors.New("local heartbeat rejected")
			require.NoError(t, DB.Callback().Create().Before("gorm:create").Register(callback, func(tx *gorm.DB) {
				if tx.Statement.Table == "system_instances" {
					tx.AddError(forced)
				}
			}))
			t.Cleanup(func() { assert.NoError(t, DB.Callback().Create().Remove(callback)) })
			require.ErrorIs(t, ReportSystemInstanceHeartbeat(common.NodeName, nil, common.StartTime), forced)
			require.NoError(t, DB.Callback().Create().Remove(callback))
			common.NodeName, common.SessionSecret = targetNode, targetSecret
			session := newTestUserSession("d8-switch-must-stay-fenced", 2216, common.GetTimestamp())
			assert.ErrorIs(t, CreateUserSession(session), ErrUserSessionInactive,
				"issuance cannot borrow a previously reported identity after the process observed failure")
			assert.ErrorIs(t, ensureUserSessionSigningKeyActive(DB), ErrUserSessionInactive,
				"read renewal cannot clear the latch through a different persisted node/key")
			ResetUserSessionSigningKeyState()
			assert.ErrorIs(t, ensureUserSessionSigningKeyActive(DB), ErrUserSessionInactive)
			var count int64
			require.NoError(t, DB.Model(&UserSession{}).Where("sid = ?", session.SID).Count(&count).Error)
			assert.Zero(t, count)
			require.NoError(t, ReportSystemInstanceHeartbeat(common.NodeName, nil, common.StartTime))
			require.NoError(t, renewSigningKeyReadLease(t))
			require.NoError(t, CreateUserSession(session), "the current process's committed heartbeat recovers the identity")
		})
	}
}

func TestSigningKeySameFingerprintNodesAndChangedKeyLeases(t *testing.T) {
	setupSigningKeyTest(t)
	now := common.GetTimestamp()
	fingerprint := UserSessionSigningKeyFingerprint()
	common.NodeName = "d8-same-fp-a"
	require.NoError(t, ReportSystemInstanceHeartbeat(common.NodeName, nil, common.StartTime))
	aLeaseID := sessionSigningKeyReadLeaseID(common.NodeName, fingerprint)
	require.NoError(t, renewSigningKeyReadLease(t))
	require.NoError(t, ensureUserSessionSigningKeyActive(DB))
	common.NodeName = "d8-same-fp-b"
	require.NoError(t, ReportSystemInstanceHeartbeat(common.NodeName, nil, common.StartTime))
	bLeaseID := sessionSigningKeyReadLeaseID(common.NodeName, fingerprint)
	require.NotEqual(t, aLeaseID, bLeaseID)
	require.NoError(t, renewSigningKeyReadLease(t))
	require.NoError(t, ensureUserSessionSigningKeyActive(DB))
	_, err := RevokeStaleUserSessions(now)
	require.NoError(t, err)
	for _, leaseID := range []string{aLeaseID, bLeaseID} {
		var lease SessionSigningKeyEpoch
		require.NoError(t, DB.Where("fingerprint = ?", leaseID).Take(&lease).Error)
		assert.Empty(t, lease.RetiredReason, "same-fingerprint sibling leases remain renewable")
	}
	common.NodeName = "d8-same-fp-a"
	require.NoError(t, renewSigningKeyReadLease(t))
	require.NoError(t, ensureUserSessionSigningKeyActive(DB))
	var prior SessionSigningKeyEpoch
	require.NoError(t, DB.Where("fingerprint = ?", aLeaseID).Take(&prior).Error)
	oldSecret := common.SessionSecret
	common.SessionSecret = oldSecret + "-rotated"
	t.Cleanup(func() { common.SessionSecret = oldSecret })
	require.NoError(t, ReportSystemInstanceHeartbeat(common.NodeName, nil, common.StartTime))
	require.NoError(t, renewSigningKeyReadLease(t))
	require.NoError(t, ensureUserSessionSigningKeyActive(DB))
	var unchanged SessionSigningKeyEpoch
	require.NoError(t, DB.Where("fingerprint = ?", aLeaseID).Take(&unchanged).Error)
	assert.Equal(t, prior, unchanged, "a different key gets a different node+fingerprint lease, never relabels the old one")
	common.SessionSecret = oldSecret
	invalidateUserSessionSigningKeyLease(DB)
	assert.Error(t, ensureUserSessionSigningKeyActive(DB), "the old lease cannot authorize a node now reporting a different key")
}

func TestSigningKeyHeartbeatFailureCauseNamesBranchWithoutDriverText(t *testing.T) {
	for _, test := range []struct {
		name  string
		cause string
		plant func(t *testing.T, nodeName string)
	}{
		{name: "retired signing key", cause: "key_retired", plant: func(t *testing.T, _ string) {
			fingerprint := UserSessionSigningKeyFingerprint()
			require.NoError(t, DB.Model(&SessionSigningKeyEpoch{}).Where("fingerprint = ?", fingerprint).
				Updates(map[string]any{"retired_at": 1, "retired_reason": "superseded"}).Error)
		}},
		{name: "newer instance owns the node name", cause: "newer_instance", plant: func(t *testing.T, nodeName string) {
			require.NoError(t, DB.Model(&SystemInstance{}).Where("node_name = ?", nodeName).
				Update("started_at", common.StartTime+60).Error)
		}},
		{name: "read lease belongs to another key", cause: "lease_conflict", plant: func(t *testing.T, nodeName string) {
			leaseID := sessionSigningKeyReadLeaseID(nodeName, UserSessionSigningKeyFingerprint())
			require.NoError(t, DB.Model(&SessionSigningKeyEpoch{}).Where("fingerprint = ?", leaseID).
				Update("lease_fingerprint", strings.Repeat("9", 64)).Error)
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			setupSigningKeyReporterTest(t)
			test.plant(t, sessionSigningKeyNodeName())
			err := ReportSystemInstanceHeartbeat(sessionSigningKeyNodeName(), nil, common.StartTime)
			require.ErrorIs(t, err, ErrUserSessionInactive, "authorization callers keep the sentinel")
			assert.Equal(t, test.cause, HeartbeatFailureCause(err))
			assert.Equal(t, test.cause, HeartbeatFailureCause(fmt.Errorf("wrapped: %w", err)), "wrapping keeps the cause")
		})
	}

	t.Run("invalid input", func(t *testing.T) {
		setupSigningKeyTest(t)
		err := ReportSystemInstanceHeartbeat("", nil, common.StartTime)
		require.ErrorIs(t, err, ErrUserSessionInvalid)
		assert.Equal(t, "invalid_input", HeartbeatFailureCause(err))
	})

	t.Run("unencodable info is an input failure, not a database one", func(t *testing.T) {
		setupSigningKeyReporterTest(t)
		unencodable := map[string]any{"bad": make(chan int)}
		err := ReportSystemInstanceHeartbeat(sessionSigningKeyNodeName(), unencodable, common.StartTime)
		require.Error(t, err)
		require.ErrorIs(t, err, ErrUserSessionInvalid, "pre-transaction encoding failures keep the invalid sentinel")
		assert.Equal(t, "info_encode_failed", HeartbeatFailureCause(err),
			"an unencodable info payload must not be reported as a database failure")
		assert.NotEqual(t, "database_error", HeartbeatFailureCause(err))
		assert.Equal(t, "info_encode_failed", HeartbeatFailureCause(fmt.Errorf("wrapped: %w", err)))
	})

	t.Run("node name lookup failure is not a database failure", func(t *testing.T) {
		setupSigningKeyTest(t)
		err := CreateHeartbeatNodeNameError(errors.New("hostname lookup failed"))
		assert.ErrorIs(t, err, errHeartbeatNodeNameEmpty)
		assert.Equal(t, "node_name_missing", HeartbeatFailureCause(err))
		assert.NotEqual(t, "database_error", HeartbeatFailureCause(err))
		assert.Equal(t, "node_name_missing", HeartbeatFailureCause(fmt.Errorf("wrapped: %w", err)))
	})

	t.Run("driver failure is not echoed", func(t *testing.T) {
		setupSigningKeyReporterTest(t)
		const callback = "test:d8-heartbeat-cause-driver-text"
		require.NoError(t, DB.Callback().Create().Before("gorm:create").Register(callback, func(tx *gorm.DB) {
			if tx.Statement.Table == "system_instances" {
				tx.AddError(errors.New("INSERT INTO system_instances ... bound secret-123"))
			}
		}))
		t.Cleanup(func() { assert.NoError(t, DB.Callback().Create().Remove(callback)) })
		err := ReportSystemInstanceHeartbeat(sessionSigningKeyNodeName(), nil, common.StartTime)
		require.Error(t, err)
		cause := HeartbeatFailureCause(err)
		assert.Equal(t, "database_error", cause)
		assert.NotContains(t, cause, "INSERT", "log category must not echo SQL or bound values")
	})
}

func TestSigningKeyRequestPathNeverRenewsOnExpiringLease(t *testing.T) {
	setupSigningKeyReporterTest(t)
	session := newTestUserSession("d8-expiring-lease", 2218, common.GetTimestamp())
	require.NoError(t, CreateUserSession(session))
	userSessionSigningKeyLease.Lock()
	userSessionSigningKeyLease.deadline = time.Now().Add(time.Second)
	userSessionSigningKeyLease.Unlock()
	// A request inside the renew window is served from memory: it neither takes
	// the authority head lock nor blocks on the renewal transaction.
	const callback = "test:d8-request-path-no-head-lock"
	require.NoError(t, DB.Callback().Query().Before("gorm:query").Register(callback, func(tx *gorm.DB) {
		tx.AddError(errors.New("request path must not query during renewal decision"))
	}))
	t.Cleanup(func() { assert.NoError(t, DB.Callback().Query().Remove(callback)) })
	require.NoError(t, ensureUserSessionSigningKeyActive(DB))
	require.NoError(t, DB.Callback().Query().Remove(callback))
	// The background renewal extends the lease back beyond the renew window.
	require.NoError(t, renewSigningKeyReadLease(t))
	userSessionSigningKeyLease.RLock()
	deadline := userSessionSigningKeyLease.deadline
	userSessionSigningKeyLease.RUnlock()
	assert.Greater(t, time.Until(deadline), userSessionSigningKeyRenewWindow,
		"the background renewer extends the local lease ahead of expiry")
}

func TestSigningKeyExpiringLeaseRequestsBackgroundRenewalWithoutLocking(t *testing.T) {
	setupSigningKeyReporterTest(t)
	// Simulate the background loop acknowledging the wake signal without
	// performing SQL, proving the request path only signals and returns.
	userSessionSigningKeyRenewerMu.Lock()
	previousWake := userSessionSigningKeyRenewer.wake
	userSessionSigningKeyRenewer.wake = make(chan struct{}, 1)
	userSessionSigningKeyRenewerMu.Unlock()
	t.Cleanup(func() {
		userSessionSigningKeyRenewerMu.Lock()
		userSessionSigningKeyRenewer.wake = previousWake
		userSessionSigningKeyRenewerMu.Unlock()
	})
	userSessionSigningKeyLease.Lock()
	userSessionSigningKeyLease.deadline = time.Now().Add(time.Second)
	userSessionSigningKeyLease.Unlock()
	require.NoError(t, ensureUserSessionSigningKeyActive(DB))
	assert.Len(t, userSessionSigningKeyRenewer.wake, 1, "the request asks the background loop to renew")
}

func TestUserSessionSigningKeyRenewerConcurrentReadRequestsTakeNoLock(t *testing.T) {
	setupSigningKeyReporterTest(t)
	// One background loop renewal serves concurrent request-path checks, and
	// none of the request goroutines touches the authority head.
	const callback = "test:d8-concurrent-request-path-no-query"
	require.NoError(t, DB.Callback().Query().Before("gorm:query").Register(callback, func(tx *gorm.DB) {
		tx.AddError(errors.New("request path must not query"))
	}))
	t.Cleanup(func() { assert.NoError(t, DB.Callback().Query().Remove(callback)) })
	start := make(chan struct{})
	errs := make(chan error, 16)
	var workers sync.WaitGroup
	for range 16 {
		workers.Add(1)
		go func() {
			defer workers.Done()
			<-start
			errs <- ensureUserSessionSigningKeyActive(DB)
		}()
	}
	close(start)
	workers.Wait()
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}
}

func TestSigningKeyBackgroundRenewerCoalescesAndLatchesFailure(t *testing.T) {
	setupSigningKeyReporterTest(t)
	var renewals atomic.Int32
	const callback = "test:d8-count-renewals"
	require.NoError(t, DB.Callback().Update().Before("gorm:update").Register(callback, func(tx *gorm.DB) {
		if fields, ok := tx.Statement.Dest.(map[string]any); ok {
			if _, found := fields["lease_until"]; found {
				renewals.Add(1)
			}
		}
	}))
	t.Cleanup(func() { assert.NoError(t, DB.Callback().Update().Remove(callback)) })

	const failCallback = "test:d8-fail-renewal"
	require.NoError(t, DB.Callback().Update().Before("gorm:update").Register(failCallback, func(tx *gorm.DB) {
		if fields, ok := tx.Statement.Dest.(map[string]any); ok {
			if _, found := fields["lease_until"]; found {
				tx.AddError(errors.New("renewal rejected"))
			}
		}
	}))
	t.Cleanup(func() { assert.NoError(t, DB.Callback().Update().Remove(failCallback)) })
	invalidateUserSessionSigningKeyLease(DB)
	var concurrent sync.WaitGroup
	for range 4 {
		concurrent.Add(1)
		go func() {
			defer concurrent.Done()
			renewUserSessionSigningKeyIfDue()
		}()
	}
	concurrent.Wait()
	userSessionSigningKeyLease.RLock()
	latched := userSessionSigningKeyLease.failed
	userSessionSigningKeyLease.RUnlock()
	assert.Equal(t, int32(1), renewals.Load(), "concurrent due checks coalesce into one renewal transaction")
	require.True(t, latched, "a renewal failure latches the reporter until a committed heartbeat")

	// While the failed-reporter latch is set, the renewer performs no further
	// renewal transaction; only a committed heartbeat clears it.
	before := renewals.Load()
	renewUserSessionSigningKeyIfDue()
	assert.Equal(t, before, renewals.Load(), "the failed-reporter latch suppresses further renewal attempts")

	require.NoError(t, DB.Callback().Update().Remove(failCallback))
	require.NoError(t, ReportSystemInstanceHeartbeat(sessionSigningKeyNodeName(), nil, common.StartTime))
	userSessionSigningKeyLease.RLock()
	deadline := userSessionSigningKeyLease.deadline
	userSessionSigningKeyLease.RUnlock()
	assert.Greater(t, time.Until(deadline), userSessionSigningKeyRenewWindow,
		"a committed heartbeat restores a full lease")
}

func TestSigningKeyReadDoesNotBootstrapMissingReporter(t *testing.T) {
	setupSigningKeyTest(t)
	now := common.GetTimestamp()
	session := sessionRowWithFingerprint("d8-unreported-session", 2217, now, UserSessionSigningKeyFingerprint())
	require.NoError(t, DB.Create(&session).Error)

	_, err := GetUserSessionCached(session.SID)
	require.Error(t, err, "a read must not bootstrap signing-key authority without a durable node heartbeat")

	var reporters int64
	require.NoError(t, DB.Model(&SystemInstance{}).Count(&reporters).Error)
	assert.Zero(t, reporters, "a read cannot manufacture its heartbeat evidence")
	var identities int64
	require.NoError(t, DB.Model(&SessionSigningKeyEpoch{}).Where("fingerprint <> ?", sessionSigningKeyHead).Count(&identities).Error)
	assert.Zero(t, identities, "a read cannot create an authorized signing-key identity")
}

// legacyUserSessionWithoutSigningKey is the released user_sessions schema. It
// exists only to prove the additive column migrates an existing table.
type legacyUserSessionWithoutSigningKey struct {
	SID                 string `gorm:"column:sid;type:varchar(64);primaryKey"`
	UserID              int    `gorm:"column:user_id;not null"`
	Version             int64  `gorm:"column:version;type:bigint;not null;default:1"`
	UserAuthVersion     int64  `gorm:"column:user_auth_version;type:bigint;not null"`
	Status              string `gorm:"column:status;type:varchar(16);not null"`
	RefreshHash         string `gorm:"column:refresh_hash;type:char(64);not null"`
	PreviousRefreshHash string `gorm:"column:previous_refresh_hash;type:varchar(64)"`
	PreviousValidUntil  int64  `gorm:"column:previous_valid_until;type:bigint;not null;default:0"`
	LoginMethod         string `gorm:"column:login_method;type:varchar(32);not null"`
	IP                  string `gorm:"column:ip;type:varchar(64)"`
	UserAgent           string `gorm:"column:user_agent;type:text"`
	CreatedAt           int64  `gorm:"column:created_at"`
	LastActiveAt        int64  `gorm:"column:last_active_at;type:bigint;not null"`
	ExpiresAt           int64  `gorm:"column:expires_at;type:bigint;not null"`
	RevokedAt           int64  `gorm:"column:revoked_at;type:bigint;not null;default:0"`
	RevokedReason       string `gorm:"column:revoked_reason;type:varchar(64)"`
}

func (legacyUserSessionWithoutSigningKey) TableName() string { return d8SessionTableName }

type legacySigningKeySystemInstance struct {
	NodeName   string `gorm:"type:varchar(128);primaryKey"`
	Info       string `gorm:"type:text"`
	StartedAt  int64  `gorm:"bigint;index"`
	LastSeenAt int64  `gorm:"bigint;index"`
	CreatedAt  int64  `gorm:"bigint;index"`
	UpdatedAt  int64  `gorm:"bigint;index"`
}

func (legacySigningKeySystemInstance) TableName() string { return "system_instances" }

type sessionSigningKeyDatabase struct {
	name         string
	env          string
	databaseType common.DatabaseType
}

func sessionSigningKeyMatrix() []sessionSigningKeyDatabase {
	return []sessionSigningKeyDatabase{
		{name: "sqlite", databaseType: common.DatabaseTypeSQLite},
		{name: "mysql", env: "TEST_MYSQL_DSN", databaseType: common.DatabaseTypeMySQL},
		{name: "postgres", env: "TEST_POSTGRES_DSN", databaseType: common.DatabaseTypePostgreSQL},
	}
}

func openSessionSigningKeyDatabase(t *testing.T, test sessionSigningKeyDatabase) *gorm.DB {
	t.Helper()
	var driver gorm.Dialector
	switch test.name {
	case "sqlite":
		driver = sqlite.Open(filepath.Join(t.TempDir(), "sessions.db") + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)")
	default:
		dsn := strings.TrimSpace(os.Getenv(test.env))
		if dsn == "" {
			t.Skip(test.env + " is not configured")
		}
		name := "d8_signing_" + strings.ReplaceAll(common.GetUUID(), "-", "")
		if test.name == "mysql" {
			config, err := mysqldriver.ParseDSN(dsn)
			require.NoError(t, err)
			host, _, err := net.SplitHostPort(config.Addr)
			require.NoError(t, err)
			require.True(t, host == "localhost" || net.ParseIP(host).IsLoopback(), "D8 matrix accepts loopback test databases only")
			admin, err := gorm.Open(mysql.Open(dsn), &gorm.Config{})
			require.NoError(t, err)
			adminSQL, err := admin.DB()
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, adminSQL.Close()) })
			require.NoError(t, admin.Exec("CREATE DATABASE "+name).Error)
			t.Cleanup(func() { require.NoError(t, admin.Exec("DROP DATABASE "+name).Error) })
			config.DBName = name
			driver = mysql.Open(config.FormatDSN())
		} else {
			config, err := pgx.ParseConfig(dsn)
			require.NoError(t, err)
			require.True(t, config.Host == "localhost" || net.ParseIP(config.Host).IsLoopback(), "D8 matrix accepts loopback test databases only")
			admin, err := gorm.Open(postgres.New(postgres.Config{DSN: dsn, PreferSimpleProtocol: true}), &gorm.Config{})
			require.NoError(t, err)
			adminSQL, err := admin.DB()
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, adminSQL.Close()) })
			require.NoError(t, admin.Exec("CREATE SCHEMA "+name).Error)
			t.Cleanup(func() { require.NoError(t, admin.Exec("DROP SCHEMA "+name+" CASCADE").Error) })
			config.RuntimeParams["search_path"] = name
			config.DefaultQueryExecMode = pgx.QueryExecModeSimpleProtocol
			connection := stdlib.OpenDB(*config)
			driver = postgres.New(postgres.Config{Conn: connection, PreferSimpleProtocol: true})
		}
	}
	db, err := gorm.Open(driver, &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	if test.name == "sqlite" {
		sqlDB.SetMaxOpenConns(4)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	versionSQL := "SELECT version()"
	if test.databaseType == common.DatabaseTypeSQLite {
		versionSQL = "SELECT sqlite_version()"
	}
	var version string
	require.NoError(t, db.Raw(versionSQL).Scan(&version).Error)
	t.Logf("D8 session store: %s %s", test.name, version)
	return db
}

// resetSessionSigningKeyTables prepares one real table set. upgrade=true first
// creates the released schema without the signing-key column, so the new column
// is added to an existing table rather than created with it.
func resetSessionSigningKeyTables(t *testing.T, db *gorm.DB, upgrade bool) func() {
	t.Helper()
	drop := func() {
		for _, model := range []any{&UserSession{}, &User{}, &AuditLog{}, &legacyUserSessionWithoutSigningKey{}, &SystemInstance{}, &SessionSigningKeyEpoch{}} {
			assert.NoError(t, db.Migrator().DropTable(model))
		}
	}
	drop()
	require.NoError(t, db.AutoMigrate(&User{}, &AuditLog{}))
	if upgrade {
		require.NoError(t, db.AutoMigrate(&legacyUserSessionWithoutSigningKey{}, &legacySigningKeySystemInstance{}))
		require.False(t, db.Migrator().HasColumn(&legacyUserSessionWithoutSigningKey{}, "signing_key"))
		require.False(t, db.Migrator().HasColumn(&legacySigningKeySystemInstance{}, "session_signing_key"))
		now := common.GetTimestamp()
		require.NoError(t, db.Create(&legacySigningKeySystemInstance{
			NodeName: "d8-legacy-reporter", Info: "legacy instance metadata", LastSeenAt: now - SystemInstanceStaleAfterSeconds - 1,
		}).Error)
		legacy := legacyUserSessionWithoutSigningKey{
			SID: "d8-legacy", UserID: 2202, Version: 1, UserAuthVersion: 1,
			Status: UserSessionStatusActive, RefreshHash: strings.Repeat("a", 64), LoginMethod: "password",
			CreatedAt: now - 30, LastActiveAt: now - 30, ExpiresAt: now + 3600,
		}
		require.NoError(t, db.Create(&legacy).Error)
	}
	ResetUserSessionSigningKeyState()
	require.NoError(t, db.AutoMigrate(&UserSession{}, &SystemInstance{}, &SessionSigningKeyEpoch{}))
	require.NoError(t, db.AutoMigrate(&UserSession{}, &SystemInstance{}, &SessionSigningKeyEpoch{}), "migration must be idempotent")
	require.True(t, db.Migrator().HasColumn(&SystemInstance{}, "session_signing_key_heartbeat_at"))
	require.True(t, db.Migrator().HasColumn(&SessionSigningKeyEpoch{}, "lease_fingerprint"))
	require.True(t, db.Migrator().HasColumn(&SessionSigningKeyEpoch{}, "lease_node_name"))
	require.True(t, db.Migrator().HasColumn(&UserSession{}, "signing_key"))
	require.True(t, db.Migrator().HasColumn(&SystemInstance{}, "session_signing_key"))
	if upgrade {
		var legacy UserSession
		require.NoError(t, db.Where("sid = ?", "d8-legacy").Take(&legacy).Error)
		assert.Equal(t, UserSessionStatusActive, legacy.Status, "migration preserves the existing session before cleanup")
		assert.Empty(t, legacy.SigningKey)
		var instance SystemInstance
		require.NoError(t, db.Where("node_name = ?", "d8-legacy-reporter").Take(&instance).Error)
		assert.Equal(t, "legacy instance metadata", instance.Info)
		assert.Empty(t, instance.SessionSigningKey)
	}
	return drop
}
