package service

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/internal/testutil"
	"github.com/QuantumNous/new-api/model"
	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupAuthSessionTestDB(t *testing.T) *model.User {
	t.Helper()
	previousDB, previousRedis := model.DB, common.RedisEnabled
	previousActiveLimit := common.UserSessionActiveLimit
	previousIssuanceLimit := common.UserSessionIssuanceLimit
	previousIssuanceWindow := common.UserSessionIssuanceWindowSeconds
	previousRevokedRetention := common.UserSessionRevokedRetentionDays
	previousAlertThreshold := common.UserSessionHourlyAlertThreshold
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.UserSession{}, &model.SessionSigningKeyEpoch{}, &model.AuthFlow{}, &model.UserAccessToken{}))
	model.DB = db
	common.RedisEnabled = false
	common.UserSessionActiveLimit = common.DefaultUserSessionActiveLimit
	common.UserSessionIssuanceLimit = common.DefaultUserSessionIssuanceLimit
	common.UserSessionIssuanceWindowSeconds = int64(common.DefaultUserSessionIssuanceWindowSeconds)
	common.UserSessionRevokedRetentionDays = common.DefaultUserSessionRevokedRetentionDays
	common.UserSessionHourlyAlertThreshold = common.DefaultUserSessionHourlyAlertThreshold
	testutil.PrepareSessionSigningKey(t, db)
	t.Cleanup(func() {
		model.DB = previousDB
		common.RedisEnabled = previousRedis
		common.UserSessionActiveLimit = previousActiveLimit
		common.UserSessionIssuanceLimit = previousIssuanceLimit
		common.UserSessionIssuanceWindowSeconds = previousIssuanceWindow
		common.UserSessionRevokedRetentionDays = previousRevokedRetention
		common.UserSessionHourlyAlertThreshold = previousAlertThreshold
		_ = sqlDB.Close()
	})
	user := &model.User{
		Username:    "session-user",
		Password:    "unused-password-hash",
		Role:        common.RoleCommonUser,
		Status:      common.UserStatusEnabled,
		Group:       "default",
		AuthVersion: 1,
	}
	require.NoError(t, db.Create(user).Error)
	return user
}

type independentAuthSessionRedisFixture struct {
	serverB    *miniredis.Miniredis
	clientA    *redis.Client
	clientB    *redis.Client
	database   *gorm.DB
	userID     int
	userKey    string
	sessionKey string
	// sessionKeys records every auth:session key the production cache writer
	// actually addressed, keyed by the session identifier its EVAL payload
	// carried and kept in observation order. Tests read it instead of
	// recomputing the production cache identity, which is a keyed digest over
	// the live signing-key epoch: a key can legitimately change when the epoch
	// advances, so every observed key is retained for exact cleanup.
	sessionKeys map[string][]string
	// sessionKeysMu guards sessionKeys: both fixture clients share the map and
	// are written from the goroutine the cache call runs on, while the test and
	// its cleanup goroutine read it.
	sessionKeysMu *sync.Mutex
}

// authSessionCacheKeyHook observes the exact session hash key the production
// writer used. The cache identity is an HMAC over the live signing-key epoch,
// so a fixture must never recompute it: a copied v1 formula addresses a key the
// application never writes, and a copied v2 formula duplicates production
// keying material in a test.
type authSessionCacheKeyHook struct {
	sessionKeys map[string][]string
	mu          *sync.Mutex
}

func (hook authSessionCacheKeyHook) record(cmd redis.Cmder) {
	args := cmd.Args()
	// writeUserSessionCache issues EVAL <script> 1 <key> <sid> <userID> ...
	if len(args) < 5 || cmd.Name() != "eval" {
		return
	}
	key, ok := args[3].(string)
	if !ok || !strings.HasPrefix(key, "auth:session:") {
		return
	}
	sid, ok := args[4].(string)
	if !ok || sid == "" {
		return
	}
	hook.mu.Lock()
	defer hook.mu.Unlock()
	observed := hook.sessionKeys[sid]
	for _, existing := range observed {
		if existing == key {
			return
		}
	}
	hook.sessionKeys[sid] = append(observed, key)
}

func (hook authSessionCacheKeyHook) BeforeProcess(ctx context.Context, cmd redis.Cmder) (context.Context, error) {
	hook.record(cmd)
	return ctx, nil
}

func (authSessionCacheKeyHook) AfterProcess(context.Context, redis.Cmder) error { return nil }

func (hook authSessionCacheKeyHook) BeforeProcessPipeline(ctx context.Context, cmds []redis.Cmder) (context.Context, error) {
	for _, cmd := range cmds {
		hook.record(cmd)
	}
	return ctx, nil
}

func (authSessionCacheKeyHook) AfterProcessPipeline(context.Context, []redis.Cmder) error { return nil }

// observeSessionCacheKeys installs the exact-key recorder on a fixture client.
func observeSessionCacheKeys(client *redis.Client, fixture *independentAuthSessionRedisFixture) {
	client.AddHook(authSessionCacheKeyHook{sessionKeys: fixture.sessionKeys, mu: fixture.sessionKeysMu})
}

// observedSessionCacheKeys returns a stable copy of the recorded identities.
func (fixture *independentAuthSessionRedisFixture) observedSessionCacheKeys() []string {
	fixture.sessionKeysMu.Lock()
	defer fixture.sessionKeysMu.Unlock()
	keys := make([]string, 0, len(fixture.sessionKeys))
	for _, observed := range fixture.sessionKeys {
		keys = append(keys, observed...)
	}
	return keys
}

// observedSessionCacheKeysOf returns a stable copy of one session's identities.
func (fixture *independentAuthSessionRedisFixture) observedSessionCacheKeysOf(sid string) []string {
	fixture.sessionKeysMu.Lock()
	defer fixture.sessionKeysMu.Unlock()
	return append([]string{}, fixture.sessionKeys[sid]...)
}

// sessionCacheKeyOf returns the identity production wrote when this session was
// first cached and fails loudly when the fixture never observed a write, so an
// assertion can never silently inspect a key the application does not use. The
// first identity is the one the session was created under: if the signing-key
// epoch later advanced, the new key is a different identity and an assertion
// must keep following the original one instead of silently adopting the new.
func (fixture *independentAuthSessionRedisFixture) sessionCacheKeyOf(t *testing.T, sid string) string {
	t.Helper()
	observed := fixture.observedSessionCacheKeysOf(sid)
	require.NotEmpty(t, observed, "the fixture must observe the production session cache key for %q", sid)
	return observed[0]
}

func useIndependentAuthSessionRedis(t *testing.T, userID int, backend string) *independentAuthSessionRedisFixture {
	t.Helper()
	address := os.Getenv("TEST_REDIS_ADDR")
	if backend == "real" && address == "" {
		t.Skip("TEST_REDIS_ADDR is required for real Redis session convergence verification")
	}
	previousRedisEnabled := common.RedisEnabled
	previousRDB := common.RDB
	previousSyncFrequency := common.SyncFrequency
	fixture := &independentAuthSessionRedisFixture{
		database: model.DB, userID: userID, userKey: fmt.Sprintf("user:%d", userID),
		sessionKeys: map[string][]string{}, sessionKeysMu: &sync.Mutex{},
	}
	if backend == "real" {
		// Different logical databases model independent node caches, not two
		// connections sharing the same immediately updated hash.
		fixture.clientA = redis.NewClient(&redis.Options{
			Addr: address, DB: 14, MaxRetries: -1,
			DialTimeout: 5 * time.Second, ReadTimeout: 5 * time.Second, WriteTimeout: 5 * time.Second,
		})
		fixture.clientB = redis.NewClient(&redis.Options{
			Addr: address, DB: 15, MaxRetries: -1,
			DialTimeout: 5 * time.Second, ReadTimeout: 5 * time.Second, WriteTimeout: 5 * time.Second,
		})
	} else {
		serverA := miniredis.RunT(t)
		fixture.serverB = miniredis.RunT(t)
		fixture.clientA = redis.NewClient(&redis.Options{Addr: serverA.Addr()})
		fixture.clientB = redis.NewClient(&redis.Options{Addr: fixture.serverB.Addr()})
	}
	userKeys := []string{fixture.userKey, "auth:user:fence:{" + fixture.userKey + "}", "auth:user:version:{" + fixture.userKey + "}"}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		keys := append([]string{}, userKeys...)
		if fixture.sessionKey != "" {
			keys = append(keys, fixture.sessionKey)
		}
		// Remove exactly the keys this fixture observed, plus any session the SQL
		// fixture published before token issuance failed, so a fatal assertion
		// cannot leave a cache entry behind. Only recorded keys are deleted: no
		// SCAN, KEYS, wildcard or recomputed identity is ever used.
		keys = append(keys, fixture.observedSessionCacheKeys()...)
		var sessions []model.UserSession
		if err := fixture.database.WithContext(ctx).Model(&model.UserSession{}).Select("sid").Where("user_id = ?", fixture.userID).Find(&sessions).Error; err != nil {
			assert.NoError(t, err)
		} else {
			for _, session := range sessions {
				keys = append(keys, fixture.observedSessionCacheKeysOf(session.SID)...)
			}
		}
		for _, client := range []*redis.Client{fixture.clientA, fixture.clientB} {
			assert.NoError(t, client.Del(ctx, keys...).Err())
		}
		common.RedisEnabled, common.RDB, common.SyncFrequency = previousRedisEnabled, previousRDB, previousSyncFrequency
		assert.NoError(t, fixture.clientA.Close())
		assert.NoError(t, fixture.clientB.Close())
	})
	if backend == "real" {
		for _, client := range []*redis.Client{fixture.clientA, fixture.clientB} {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			err := client.Ping(ctx).Err()
			cancel()
			require.NoError(t, err, "configured real Redis must be available")
			info, err := client.Info(t.Context(), "server").Result()
			require.NoError(t, err)
			version := ""
			for line := range strings.SplitSeq(info, "\n") {
				if value, ok := strings.CutPrefix(strings.TrimSpace(line), "redis_version:"); ok {
					version = value
				}
			}
			require.NotEmpty(t, version)
			t.Logf("real Redis backend version=%s databases=%d", version, client.Options().DB)
			require.NoError(t, client.Del(t.Context(), userKeys...).Err())
		}
	}
	common.RedisEnabled = true
	common.SyncFrequency = 2
	if backend == "real" {
		common.SyncFrequency = 60
	}
	observeSessionCacheKeys(fixture.clientA, fixture)
	observeSessionCacheKeys(fixture.clientB, fixture)
	common.RDB = fixture.clientA
	return fixture
}

func cachedLoginSessionKey(t *testing.T, fixture *independentAuthSessionRedisFixture) string {
	t.Helper()
	if fixture.serverB != nil {
		if fixture.serverB.Exists(fixture.sessionKey) {
			return fixture.sessionKey
		}
		require.FailNow(t, "login session was not cached")
		return ""
	}
	count, err := fixture.clientB.Exists(t.Context(), fixture.sessionKey, fixture.userKey).Result()
	require.NoError(t, err)
	require.EqualValues(t, 2, count, "node B must hold its own session and user cache entries")
	return fixture.sessionKey
}

func (fixture *independentAuthSessionRedisFixture) expirePeerCache(t *testing.T) {
	t.Helper()
	if fixture.serverB != nil {
		fixture.serverB.FastForward(3 * time.Second)
		return
	}
	floorKey := "auth:user:version:{" + fixture.userKey + "}"
	fenceKey := "auth:user:fence:{" + fixture.userKey + "}"
	floor, err := fixture.clientB.Get(t.Context(), floorKey).Result()
	require.NoError(t, err)
	require.Equal(t, "1", floor, "node B retains its old committed auth floor until it reads shared SQL")
	for _, key := range []string{fixture.sessionKey, fixture.userKey} {
		ttl, err := fixture.clientB.PTTL(t.Context(), key).Result()
		require.NoError(t, err)
		require.Positive(t, ttl, "the real peer hash must be warm with a bounded lifetime")
		expired, err := fixture.clientB.PExpireAt(t.Context(), key, time.UnixMilli(1)).Result()
		require.NoError(t, err)
		require.True(t, expired)
	}
	remaining, err := fixture.clientB.Exists(t.Context(), fixture.sessionKey, fixture.userKey).Result()
	require.NoError(t, err)
	require.Zero(t, remaining, "expire only the peer's bounded cache observations, without sleeping")
	retainedFloor, err := fixture.clientB.Get(t.Context(), floorKey).Result()
	require.NoError(t, err)
	assert.Equal(t, floor, retainedFloor, "cache expiry must not remove the persistent auth floor")
	pending, err := fixture.clientB.Exists(t.Context(), fenceKey).Result()
	require.NoError(t, err)
	assert.Zero(t, pending, "node A's mutation cannot publish a fence into the independent peer cache")
}

func TestSigningKeyFailedInstanceReportInvalidatesHotSession(t *testing.T) {
	useTestSessionSecret(t)
	user := setupAuthSessionTestDB(t)
	useIndependentAuthSessionRedis(t, user.Id, "mini")
	require.NoError(t, model.DB.AutoMigrate(&model.SystemInstance{}))
	bundle, err := CreateLoginSession(user.Id, "password", "127.0.0.1", "report-failure-browser")
	require.NoError(t, err)
	identity, err := ParseAccessToken(bundle.AccessToken)
	require.NoError(t, err)
	_, _, err = ValidateLoginSession(identity)
	require.NoError(t, err)

	const callback = "test:d8-report-storage-failure"
	require.NoError(t, model.DB.Callback().Create().Before("gorm:create").Register(callback, func(tx *gorm.DB) {
		if tx.Statement.Table == "system_instances" {
			tx.AddError(errors.New("instance report storage unavailable"))
		}
	}))
	require.NoError(t, model.DB.Callback().Query().Before("gorm:query").Register(callback, func(tx *gorm.DB) {
		tx.AddError(errors.New("authority lookup storage unavailable"))
	}))
	t.Cleanup(func() {
		assert.NoError(t, model.DB.Callback().Create().Remove(callback))
		assert.NoError(t, model.DB.Callback().Query().Remove(callback))
	})
	_, _, err = ValidateLoginSession(identity)
	require.NoError(t, err, "the pre-existing valid hot cache is database-free")
	reportSystemInstanceWithLog()
	_, _, err = ValidateLoginSession(identity)
	assert.Error(t, err, "a failed heartbeat cannot leave the old allow lease active")
}

func TestSigningKeyFailedReporterCannotRenewFromReadableStore(t *testing.T) {
	useTestSessionSecret(t)
	user := setupAuthSessionTestDB(t)
	useIndependentAuthSessionRedis(t, user.Id, "mini")
	require.NoError(t, model.DB.AutoMigrate(&model.SystemInstance{}))
	bundle, err := CreateLoginSession(user.Id, "password", "127.0.0.1", "readable-store-browser")
	require.NoError(t, err)
	identity, err := ParseAccessToken(bundle.AccessToken)
	require.NoError(t, err)
	_, _, err = ValidateLoginSession(identity)
	require.NoError(t, err)

	const callback = "test:d8-heartbeat-only-failure"
	require.NoError(t, model.DB.Callback().Create().Before("gorm:create").Register(callback, func(tx *gorm.DB) {
		if tx.Statement.Table == "system_instances" {
			tx.AddError(errors.New("heartbeat persistence rejected"))
		}
	}))
	t.Cleanup(func() { assert.NoError(t, model.DB.Callback().Create().Remove(callback)) })
	reportSystemInstanceWithLog()
	// Only the reporter write failed; every authority read/update is available.
	// Repeated cache use must not silently recreate an allow lease.
	for range 2 {
		_, _, err = ValidateLoginSession(identity)
		assert.Error(t, err, "a failed reporter stays fenced until a successful heartbeat")
	}
	require.NoError(t, model.DB.Callback().Create().Remove(callback))
	reportSystemInstanceWithLog()
	_, _, err = ValidateLoginSession(identity)
	require.NoError(t, err, "a persisted recovery heartbeat restores the read path")
}

func TestSigningKeyStaleReporterCannotRenewWithReadableAuthorityStore(t *testing.T) {
	useTestSessionSecret(t)
	user := setupAuthSessionTestDB(t)
	useIndependentAuthSessionRedis(t, user.Id, "mini")
	require.NoError(t, model.DB.AutoMigrate(&model.SystemInstance{}))
	reportSystemInstanceWithLog()
	bundle, err := CreateLoginSession(user.Id, "password", "127.0.0.1", "stale-report-browser")
	require.NoError(t, err)
	identity, err := ParseAccessToken(bundle.AccessToken)
	require.NoError(t, err)
	_, _, err = ValidateLoginSession(identity)
	require.NoError(t, err)

	const callback = "test:d8-readable-authority-heartbeat-failure"
	require.NoError(t, model.DB.Callback().Create().Before("gorm:create").Register(callback, func(tx *gorm.DB) {
		if tx.Statement.Table == "system_instances" {
			tx.AddError(errors.New("heartbeat persistence rejected"))
		}
	}))
	t.Cleanup(func() { assert.NoError(t, model.DB.Callback().Create().Remove(callback)) })
	reportSystemInstanceWithLog()
	// The primary database remains readable: repeatedly validating used to
	// replace a failed heartbeat's lease forever from the old epoch row.
	for range 2 {
		_, _, err = ValidateLoginSession(identity)
		assert.Error(t, err, "failed reporter cannot renew through readable authority storage")
	}

	require.NoError(t, model.DB.Callback().Create().Remove(callback))
	staleBefore := model.GetDBTimestamp() - model.SystemInstanceStaleAfterSeconds - 1
	require.NoError(t, model.DB.Model(&model.SystemInstance{}).Where("node_name = ?", common.GetNodeIdentity().Name).
		Update("last_seen_at", staleBefore).Error)
	model.ResetUserSessionSigningKeyState()
	_, _, err = ValidateLoginSession(identity)
	assert.Error(t, err, "a reporter beyond its DB-time stale boundary fails closed")

	reportSystemInstanceWithLog()
	_, _, err = ValidateLoginSession(identity)
	require.NoError(t, err, "a successful persisted heartbeat restores the session")
}

func TestSigningKeyHeartbeatLogNamesCauseWithoutDriverText(t *testing.T) {
	useTestSessionSecret(t)
	setupAuthSessionTestDB(t)
	require.NoError(t, model.DB.AutoMigrate(&model.SystemInstance{}))
	reportSystemInstanceWithLog()

	var logBuffer bytes.Buffer
	common.LogWriterMu.Lock()
	previousErrorWriter := gin.DefaultErrorWriter
	gin.DefaultErrorWriter = &logBuffer
	common.LogWriterMu.Unlock()
	t.Cleanup(func() {
		common.LogWriterMu.Lock()
		gin.DefaultErrorWriter = previousErrorWriter
		common.LogWriterMu.Unlock()
	})

	const callback = "test:d8-heartbeat-log-driver-text"
	require.NoError(t, model.DB.Callback().Create().Before("gorm:create").Register(callback, func(tx *gorm.DB) {
		if tx.Statement.Table == "system_instances" {
			tx.AddError(errors.New("INSERT INTO system_instances bound secret-123"))
		}
	}))
	t.Cleanup(func() { assert.NoError(t, model.DB.Callback().Create().Remove(callback)) })
	reportSystemInstanceWithLog()
	reportSystemInstanceWithLog()
	line := logBuffer.String()
	assert.Contains(t, line, "database_error", "the warning names the failing branch")
	assert.NotContains(t, line, "INSERT", "the warning never echoes SQL or bound values")
	assert.NotContains(t, line, "secret-123")
}

func TestCreateLoginSessionDefaultUnlimitedSkipsActiveCount(t *testing.T) {
	useTestSessionSecret(t)
	user := setupAuthSessionTestDB(t)
	require.Zero(t, common.UserSessionActiveLimit)
	now := time.Now().Unix()
	rows := make([]model.UserSession, 51)
	for i := range rows {
		rows[i] = model.UserSession{
			SID: fmt.Sprintf("unlimited-session-%02d", i), UserID: user.Id, Version: 1,
			UserAuthVersion: user.AuthVersion, Status: model.UserSessionStatusActive,
			RefreshHash: fmt.Sprintf("unlimited-hash-%02d", i), LoginMethod: "password",
			CreatedAt: now - int64(i), LastActiveAt: now - int64(i), ExpiresAt: now + 3600,
		}
	}
	rows[0].UserAuthVersion++
	require.NoError(t, model.DB.Create(&rows).Error)

	activeCountQueries := 0
	callbackName := "test:unlimited_session_active_count"
	require.NoError(t, model.DB.Callback().Query().After("gorm:query").Register(callbackName, func(tx *gorm.DB) {
		query := strings.ToLower(tx.Statement.SQL.String())
		if tx.Statement.Table == "user_sessions" && strings.Contains(query, "count(") && strings.Contains(query, "status") {
			activeCountQueries++
		}
	}))
	t.Cleanup(func() { _ = model.DB.Callback().Query().Remove(callbackName) })

	bundle, err := CreateLoginSession(user.Id, "password", "127.0.0.1", "new-browser")
	require.NoError(t, err, "the default must allow more than 50 active sessions, including stale auth versions")
	identity, err := ParseAccessToken(bundle.AccessToken)
	require.NoError(t, err)
	_, _, err = ValidateLoginSession(identity)
	require.NoError(t, err)
	assert.Zero(t, activeCountQueries, "an unlimited active cap must skip the active-count query")
	var count int64
	require.NoError(t, model.DB.Model(&model.UserSession{}).Count(&count).Error)
	assert.EqualValues(t, 52, count)
	var original model.UserSession
	require.NoError(t, model.DB.First(&original, "sid = ?", rows[0].SID).Error)
	assert.Equal(t, model.UserSessionStatusActive, original.Status, "login must not evict existing sessions")
	assert.Equal(t, rows[0].UserAuthVersion, original.UserAuthVersion)
}

func TestCreateLoginSessionPositiveCapCountsOnlyUsableSessions(t *testing.T) {
	useTestSessionSecret(t)
	user := setupAuthSessionTestDB(t)
	common.UserSessionActiveLimit = 2
	common.UserSessionIssuanceLimit = 100
	now := time.Now().Unix()
	rows := make([]model.UserSession, 5)
	for i := range rows {
		rows[i] = model.UserSession{
			SID: fmt.Sprintf("active-limit-%02d", i), UserID: user.Id, Version: 1,
			UserAuthVersion: user.AuthVersion, Status: model.UserSessionStatusActive,
			RefreshHash: fmt.Sprintf("hash-%02d", i), LoginMethod: "password",
			CreatedAt: now - int64(i), LastActiveAt: now - int64(i), ExpiresAt: now + 3600,
		}
	}
	rows[1].UserAuthVersion++
	rows[2].ExpiresAt = now
	rows[3].Status, rows[3].RevokedAt = model.UserSessionStatusRevoked, now
	rows[4].RevokedAt = now
	require.NoError(t, model.DB.Create(&rows).Error)

	_, err := CreateLoginSession(user.Id, "password", "127.0.0.1", "test-agent")
	require.NoError(t, err, "stale, expired and revoked sessions must not consume the opt-in cap")

	_, err = CreateLoginSession(user.Id, "password", "127.0.0.1", "test-agent")
	assert.ErrorIs(t, err, model.ErrUserSessionLimit, "current usable sessions still enforce the opt-in cap")
	var count int64
	require.NoError(t, model.DB.Model(&model.UserSession{}).Count(&count).Error)
	assert.EqualValues(t, 6, count, "admission must preserve historical session rows")
}

func TestCreateLoginSessionEnforcesIssuanceLimitAcrossAllStatuses(t *testing.T) {
	useTestSessionSecret(t)
	user := setupAuthSessionTestDB(t)
	common.UserSessionActiveLimit = 0
	common.UserSessionIssuanceLimit = 3
	common.UserSessionIssuanceWindowSeconds = 60
	now := time.Now().Unix()
	rows := []model.UserSession{
		{
			SID: "issuance-limit-revoked", UserID: user.Id, Version: 1, UserAuthVersion: user.AuthVersion + 1,
			Status: model.UserSessionStatusRevoked, RefreshHash: "hash-revoked", LoginMethod: "password",
			CreatedAt: now - 2, LastActiveAt: now - 2, ExpiresAt: now + 3600, RevokedAt: now - 1,
		},
		{
			SID: "issuance-limit-expired", UserID: user.Id, Version: 1, UserAuthVersion: user.AuthVersion,
			Status: model.UserSessionStatusActive, RefreshHash: "hash-expired", LoginMethod: "password",
			CreatedAt: now - 1, LastActiveAt: now - 1, ExpiresAt: now - 1,
		},
		{
			SID: "issuance-outside-effective-window", UserID: user.Id, Version: 1, UserAuthVersion: user.AuthVersion,
			Status: model.UserSessionStatusRevoked, RefreshHash: "hash-outside", LoginMethod: "password",
			CreatedAt: now - 61, LastActiveAt: now - 61, ExpiresAt: now + 3600, RevokedAt: now - 60,
		},
	}
	require.NoError(t, model.DB.Create(&rows).Error)

	_, err := CreateLoginSession(user.Id, "password", "127.0.0.1", "test-agent")
	require.NoError(t, err, "rows outside the effective issuance window must not consume the limit")

	_, err = CreateLoginSession(user.Id, "password", "127.0.0.1", "test-agent")
	assert.ErrorIs(t, err, model.ErrUserSessionIssuanceLimit)
	var count int64
	require.NoError(t, model.DB.Model(&model.UserSession{}).Count(&count).Error)
	assert.Equal(t, int64(4), count)
}

func TestPasswordResetDoesNotClearSessionIssuanceHistory(t *testing.T) {
	useTestSessionSecret(t)
	user := setupAuthSessionTestDB(t)
	common.UserSessionActiveLimit = 50
	common.UserSessionIssuanceLimit = 1
	email := "session-reset@example.com"
	require.NoError(t, model.DB.Model(user).Update("email", email).Error)

	_, err := CreateLoginSession(user.Id, "password", "127.0.0.1", "test-agent")
	require.NoError(t, err)
	require.NoError(t, model.ResetUserPasswordByEmail(email, "new-password"))

	_, err = CreateLoginSession(user.Id, "password", "127.0.0.1", "test-agent")
	assert.ErrorIs(t, err, model.ErrUserSessionIssuanceLimit)
}

func TestCreateLoginSessionFailsClosedWhenLimitCountFails(t *testing.T) {
	useTestSessionSecret(t)
	user := setupAuthSessionTestDB(t)
	forcedErr := errors.New("forced session count failure")
	callbackName := "test:fail_user_session_limit_count"
	callbackRegistered := true
	require.NoError(t, model.DB.Callback().Query().Before("gorm:query").Register(callbackName, func(tx *gorm.DB) {
		if tx.Statement != nil && tx.Statement.Table == "user_sessions" {
			tx.AddError(forcedErr)
		}
	}))
	t.Cleanup(func() {
		if callbackRegistered {
			_ = model.DB.Callback().Query().Remove(callbackName)
		}
	})

	_, err := CreateLoginSession(user.Id, "password", "127.0.0.1", "test-agent")
	assert.ErrorIs(t, err, forcedErr)
	require.NoError(t, model.DB.Callback().Query().Remove(callbackName))
	callbackRegistered = false
	var count int64
	require.NoError(t, model.DB.Model(&model.UserSession{}).Count(&count).Error)
	assert.Zero(t, count)
}

func TestCleanupAuthArtifactsAlertsBeforeDeletingHourlyIssuance(t *testing.T) {
	setupAuthSessionTestDB(t)
	common.UserSessionHourlyAlertThreshold = 2
	common.UserSessionIssuanceWindowSeconds = 1
	now := time.Now()
	boundaryRows := make([]model.UserSession, 0, 2)
	for i := range 2 {
		boundaryRows = append(boundaryRows, model.UserSession{
			SID: "hourly-boundary-" + string(rune('a'+i)), UserID: 1, Version: 1, UserAuthVersion: 1,
			Status: model.UserSessionStatusActive, RefreshHash: "hash", LoginMethod: "password",
			CreatedAt: now.Add(-2 * time.Second).Unix(), LastActiveAt: now.Add(-time.Hour).Unix(), ExpiresAt: now.Add(-time.Minute).Unix(),
		})
	}
	require.NoError(t, model.DB.Create(&boundaryRows).Error)

	var logBuffer bytes.Buffer
	common.LogWriterMu.Lock()
	previousErrorWriter := gin.DefaultErrorWriter
	gin.DefaultErrorWriter = &logBuffer
	common.LogWriterMu.Unlock()
	t.Cleanup(func() {
		common.LogWriterMu.Lock()
		gin.DefaultErrorWriter = previousErrorWriter
		common.LogWriterMu.Unlock()
	})

	cleanupAuthArtifacts()
	assert.Empty(t, logBuffer.String(), "the hourly alert uses a strict greater-than threshold")
	var count int64
	require.NoError(t, model.DB.Model(&model.UserSession{}).Count(&count).Error)
	assert.Zero(t, count)

	exceededRows := make([]model.UserSession, 0, 3)
	for i := range 3 {
		exceededRows = append(exceededRows, model.UserSession{
			SID: "hourly-exceeded-" + string(rune('a'+i)), UserID: 1, Version: 1, UserAuthVersion: 1,
			Status: model.UserSessionStatusActive, RefreshHash: "hash", LoginMethod: "password",
			CreatedAt: now.Add(-2 * time.Second).Unix(), LastActiveAt: now.Add(-time.Hour).Unix(), ExpiresAt: now.Add(-time.Minute).Unix(),
		})
	}
	require.NoError(t, model.DB.Create(&exceededRows).Error)
	logBuffer.Reset()
	cleanupAuthArtifacts()
	assert.Contains(t, logBuffer.String(), "hourly user session issuance exceeded alert threshold")
	require.NoError(t, model.DB.Model(&model.UserSession{}).Count(&count).Error)
	assert.Zero(t, count, "alerting must happen before expired rows are deleted")
}

func TestCleanupAuthArtifactsRemovesOnlyExpiredRecords(t *testing.T) {
	setupAuthSessionTestDB(t)
	now := time.Now()
	oldExpiry := now.Add(-25 * time.Hour)
	require.NoError(t, model.DB.Create(&model.UserSession{
		SID: "expired-session", UserID: 1, Version: 1, UserAuthVersion: 1,
		Status: model.UserSessionStatusActive, RefreshHash: "hash", LoginMethod: "password",
		CreatedAt: oldExpiry.Unix(), LastActiveAt: oldExpiry.Unix(), ExpiresAt: oldExpiry.Unix(),
	}).Error)
	require.NoError(t, model.DB.Create(&model.AuthFlow{
		TokenHash: "expired-flow", Purpose: model.AuthFlowPurposeTwoFALogin,
		ExpiresAt: oldExpiry,
	}).Error)
	require.NoError(t, model.DB.Create(&model.AuthFlow{
		TokenHash: "recent-flow", Purpose: model.AuthFlowPurposeTwoFALogin,
		ExpiresAt: now.Add(time.Minute),
	}).Error)

	retention := time.Duration(common.UserSessionRevokedRetentionDays) * 24 * time.Hour
	for _, token := range []model.UserAccessToken{
		{Name: "past retention", TokenHash: "past-retention", ExpiresAt: now.Add(-retention - time.Hour).Unix()},
		{Name: "within retention", TokenHash: "within-retention", ExpiresAt: now.Add(-retention + time.Hour).Unix()},
		{Name: "never expires", TokenHash: "never-expires"},
	} {
		token.UserId = 1
		require.NoError(t, model.DB.Create(&token).Error)
	}

	cleanupAuthArtifacts()

	var sessionCount int64
	require.NoError(t, model.DB.Model(&model.UserSession{}).Count(&sessionCount).Error)
	assert.Zero(t, sessionCount)
	var flows []model.AuthFlow
	require.NoError(t, model.DB.Find(&flows).Error)
	require.Len(t, flows, 1)
	assert.Equal(t, "recent-flow", flows[0].TokenHash)
	var kept []string
	require.NoError(t, model.DB.Model(&model.UserAccessToken{}).Order("id").Pluck("token_hash", &kept).Error)
	assert.Equal(t, []string{"within-retention", "never-expires"}, kept)
}

func TestCleanupAuthArtifactsContinuesWithRevokedCleanupAfterExpiredBatchFailure(t *testing.T) {
	setupAuthSessionTestDB(t)
	now := time.Now()
	oldCreatedAt := now.Add(-8 * 24 * time.Hour).Unix()
	require.NoError(t, model.DB.Create(&[]model.UserSession{
		{
			SID: "failed-expired-cleanup", UserID: 1, Version: 1, UserAuthVersion: 1,
			Status: model.UserSessionStatusActive, RefreshHash: "hash-expired", LoginMethod: "password",
			CreatedAt: oldCreatedAt, LastActiveAt: oldCreatedAt, ExpiresAt: now.Add(-time.Minute).Unix(),
		},
		{
			SID: "independent-revoked-cleanup", UserID: 1, Version: 1, UserAuthVersion: 1,
			Status: model.UserSessionStatusRevoked, RefreshHash: "hash-revoked", LoginMethod: "password",
			CreatedAt: oldCreatedAt, LastActiveAt: oldCreatedAt, ExpiresAt: now.Add(time.Hour).Unix(),
			RevokedAt: now.Add(-8 * 24 * time.Hour).Unix(),
		},
	}).Error)

	forcedErr := errors.New("forced expired cleanup failure")
	callbackName := "test:fail_first_user_session_cleanup_batch"
	failedFirstDelete := false
	require.NoError(t, model.DB.Callback().Delete().Before("gorm:delete").Register(callbackName, func(tx *gorm.DB) {
		if tx.Statement != nil && tx.Statement.Table == "user_sessions" && !failedFirstDelete {
			failedFirstDelete = true
			tx.AddError(forcedErr)
		}
	}))
	t.Cleanup(func() { _ = model.DB.Callback().Delete().Remove(callbackName) })

	cleanupAuthArtifacts()

	var expired model.UserSession
	require.NoError(t, model.DB.First(&expired, "sid = ?", "failed-expired-cleanup").Error)
	var revoked model.UserSession
	assert.ErrorIs(t, model.DB.First(&revoked, "sid = ?", "independent-revoked-cleanup").Error, gorm.ErrRecordNotFound)
}

func TestLoginSessionCreateRefreshAndRevoke(t *testing.T) {
	useTestSessionSecret(t)
	user := setupAuthSessionTestDB(t)

	bundle, err := CreateLoginSession(user.Id, "password", "127.0.0.1", "test-agent")
	require.NoError(t, err)
	assert.NotEmpty(t, bundle.RefreshToken)
	identity, err := ParseAccessToken(bundle.AccessToken)
	require.NoError(t, err)
	_, cachedUser, err := ValidateLoginSession(identity)
	require.NoError(t, err)
	assert.Equal(t, user.Id, cachedUser.Id)
	require.NoError(t, RevokeByRefreshToken(bundle.Session.SID+".wrong-refresh-secret", "", "logout"))
	_, _, err = ValidateLoginSession(identity)
	require.NoError(t, err, "a caller that only knows sid must not be able to revoke the session")

	refreshed, _, err := RefreshLoginSession(bundle.RefreshToken, bundle.Session.SID, "127.0.0.2", "test-agent-2")
	require.NoError(t, err)
	assert.NotEqual(t, bundle.RefreshToken, refreshed.RefreshToken)
	recovered, _, err := RefreshLoginSession(bundle.RefreshToken, bundle.Session.SID, "127.0.0.2", "test-agent-2")
	require.NoError(t, err)
	assert.Equal(t, refreshed.RefreshToken, recovered.RefreshToken, "a concurrent refresh must recover the winner's rotated token")

	_, _, err = RefreshLoginSession(refreshed.RefreshToken, "different-session", "127.0.0.2", "test-agent-2")
	assert.ErrorIs(t, err, ErrLoginSessionMismatch)

	require.NoError(t, RevokeByRefreshToken(refreshed.RefreshToken, refreshed.Session.SID, "logout"))
	_, _, err = ValidateLoginSession(identity)
	assert.True(t, errors.Is(err, ErrLoginSessionRevoked))
}

func TestIndependentRedisSessionRevokeConvergesAfterCacheTTL(t *testing.T) {
	for _, backend := range []string{"mini", "real"} {
		t.Run("redis="+backend, func(t *testing.T) {
			useTestSessionSecret(t)
			user := setupAuthSessionTestDB(t)
			fixture := useIndependentAuthSessionRedis(t, user.Id, backend)

			common.RDB = fixture.clientA
			bundle, err := CreateLoginSession(user.Id, "password", "127.0.0.1", "node-a")
			require.NoError(t, err)
			fixture.sessionKey = fixture.sessionCacheKeyOf(t, bundle.Session.SID)
			identity, err := ParseAccessToken(bundle.AccessToken)
			require.NoError(t, err)

			common.RDB = fixture.clientB
			_, _, err = ValidateLoginSession(identity)
			require.NoError(t, err)
			assert.NotEmpty(t, cachedLoginSessionKey(t, fixture), "node B must hold its own session cache entry")

			common.RDB = fixture.clientA
			require.NoError(t, RevokeByRefreshToken(bundle.RefreshToken, bundle.Session.SID, "logout"))
			if backend == "real" {
				status, err := fixture.clientB.HGet(t.Context(), fixture.sessionKey, "Status").Result()
				require.NoError(t, err)
				assert.Equal(t, model.UserSessionStatusActive, status, "node A cannot directly rewrite node B's cached session")
			}

			fixture.expirePeerCache(t)
			common.RDB = fixture.clientB
			_, _, err = ValidateLoginSession(identity)
			assert.ErrorIs(t, err, ErrLoginSessionRevoked)
		})
	}
}

func TestIndependentRedisAuthVersionAdvanceConvergesAfterCacheTTL(t *testing.T) {
	for _, backend := range []string{"mini", "real"} {
		t.Run("redis="+backend, func(t *testing.T) {
			useTestSessionSecret(t)
			user := setupAuthSessionTestDB(t)
			fixture := useIndependentAuthSessionRedis(t, user.Id, backend)

			common.RDB = fixture.clientA
			bundle, err := CreateLoginSession(user.Id, "password", "127.0.0.1", "node-a")
			require.NoError(t, err)
			fixture.sessionKey = fixture.sessionCacheKeyOf(t, bundle.Session.SID)
			oldIdentity, err := ParseAccessToken(bundle.AccessToken)
			require.NoError(t, err)

			common.RDB = fixture.clientB
			_, _, err = ValidateLoginSession(oldIdentity)
			require.NoError(t, err)
			cacheKey := cachedLoginSessionKey(t, fixture)
			version, err := fixture.clientB.HGet(t.Context(), cacheKey, "Version").Result()
			require.NoError(t, err)
			assert.Equal(t, "1", version, "node B must hold the pre-rotation session version")

			common.RDB = fixture.clientA
			rotated, err := AdvanceCurrentSessionSecurity(oldIdentity, "security_update")
			require.NoError(t, err)
			newIdentity, err := ParseAccessToken(rotated.AccessToken)
			require.NoError(t, err)
			assert.Greater(t, newIdentity.SessionVersion, oldIdentity.SessionVersion)
			assert.Greater(t, newIdentity.UserAuthVersion, oldIdentity.UserAuthVersion)
			if backend == "real" {
				peerVersion, err := fixture.clientB.HGet(t.Context(), cacheKey, "Version").Result()
				require.NoError(t, err)
				assert.Equal(t, version, peerVersion, "node A cannot directly rotate node B's cached session")
				peerAuthVersion, err := fixture.clientB.HGet(t.Context(), fixture.userKey, "AuthVersion").Result()
				require.NoError(t, err)
				assert.Equal(t, "1", peerAuthVersion, "node B still holds the old user snapshot")
			}

			fixture.expirePeerCache(t)
			common.RDB = fixture.clientB
			_, _, err = ValidateLoginSession(newIdentity)
			require.NoError(t, err)
			_, _, err = ValidateLoginSession(oldIdentity)
			assert.ErrorIs(t, err, ErrLoginSessionRevoked)
			if backend == "real" {
				floor, err := fixture.clientB.Get(t.Context(), "auth:user:version:{"+fixture.userKey+"}").Result()
				require.NoError(t, err)
				assert.Equal(t, "2", floor, "node B must publish the advanced committed floor after revalidation")
			}
		})
	}
}

func TestRefreshLoginSessionHotPathAndCookieLifetime(t *testing.T) {
	useTestSessionSecret(t)
	user := setupAuthSessionTestDB(t)
	bundle, err := CreateLoginSession(user.Id, "password", "127.0.0.1", "refresh-hot-path")
	require.NoError(t, err)

	// The refresh path answers from the session itself without renewing the
	// signing-key authority head; only the background renewer does that.
	const callback = "test:refresh-hot-path-no-lease-renewal"
	require.NoError(t, model.DB.Callback().Update().Register(callback, func(tx *gorm.DB) {
		if tx.Statement != nil && tx.Statement.Table == "session_signing_key_epochs" {
			tx.AddError(errors.New("refresh path must not renew the signing-key head"))
		}
	}))
	t.Cleanup(func() { assert.NoError(t, model.DB.Callback().Update().Remove(callback)) })

	refreshed, _, err := RefreshLoginSession(bundle.RefreshToken, bundle.Session.SID, "127.0.0.2", "refresh-hot-path-2")
	require.NoError(t, err)
	stored, err := model.GetUserSessionBySID(bundle.Session.SID)
	require.NoError(t, err)
	assert.Equal(t, stored.ExpiresAt, refreshed.Session.ExpiresAt, "refresh must rotate the secret without shortening the session lifetime")
	assert.Equal(t, "127.0.0.2", refreshed.Session.IP)
	assert.Equal(t, "refresh-hot-path-2", refreshed.Session.UserAgent)
}

func TestWriteRefreshCookieForBundleAvoidsSessionLookup(t *testing.T) {
	useTestSessionSecret(t)
	user := setupAuthSessionTestDB(t)
	bundle, err := CreateLoginSession(user.Id, "password", "127.0.0.1", "cookie-expiry")
	require.NoError(t, err)

	const callback = "test:refresh-cookie-no-session-query"
	require.NoError(t, model.DB.Callback().Query().Register(callback, func(tx *gorm.DB) {
		if tx.Statement != nil && tx.Statement.Table == "user_sessions" {
			tx.AddError(errors.New("cookie write must reuse the refreshed session lifetime"))
		}
	}))
	t.Cleanup(func() { assert.NoError(t, model.DB.Callback().Query().Remove(callback)) })

	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	WriteRefreshCookieForBundle(c, bundle.RefreshToken, bundle.Session.ExpiresAt)
	cookies := recorder.Result().Cookies()
	var refresh, hint *http.Cookie
	for _, cookie := range cookies {
		switch cookie.Name {
		case RefreshCookieName:
			refresh = cookie
		case SessionHintCookieName:
			hint = cookie
		}
	}
	require.NotNil(t, refresh)
	require.NotNil(t, hint)
	assert.Equal(t, RefreshCookieName, refresh.Name)
	assert.Equal(t, bundle.Session.ExpiresAt, refresh.Expires.Unix())
	assert.Equal(t, bundle.Session.ExpiresAt, hint.Expires.Unix())
	assert.Positive(t, refresh.MaxAge)
}

func TestUserAuthVersionInvalidatesExistingSession(t *testing.T) {
	useTestSessionSecret(t)
	user := setupAuthSessionTestDB(t)
	bundle, err := CreateLoginSession(user.Id, "password", "127.0.0.1", "test-agent")
	require.NoError(t, err)
	identity, err := ParseAccessToken(bundle.AccessToken)
	require.NoError(t, err)

	_, err = model.BumpUserAuthVersion(user.Id)
	require.NoError(t, err)
	_, _, err = ValidateLoginSession(identity)
	assert.ErrorIs(t, err, ErrLoginSessionRevoked)
	_, err = CreateLoginSessionAtAuthVersion(user.Id, identity.UserAuthVersion, "2fa", "127.0.0.1", "test-agent")
	assert.ErrorIs(t, err, ErrLoginSessionRevoked, "a pending 2FA flow must not survive an auth-version change")
}
