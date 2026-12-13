package controller_test

import (
	"crypto/hmac"
	"crypto/sha256"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/internal/testutil"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/router"
	"github.com/QuantumNous/new-api/service"
	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"
	sqlmysql "github.com/go-sql-driver/mysql"
	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// The wire fixture intentionally compiles before the Notice production model
// exists, so the tests-only baseline fails at the actual missing HTTP routes.
type noticeInteractionWire struct {
	Id         int    `gorm:"primaryKey"`
	NoticeHash string `gorm:"type:varchar(64);not null;uniqueIndex:,composite:notice_user,priority:1"`
	UserId     int    `gorm:"not null;uniqueIndex:,composite:notice_user,priority:2"`
	ReadAt     int64  `gorm:"type:bigint;not null"`
	Liked      bool   `gorm:"not null"`
	UpdatedAt  int64  `gorm:"type:bigint;not null;autoCreateTime:false;autoUpdateTime:false"`
}

func (noticeInteractionWire) TableName() string { return "notice_interactions" }

type noticeStatsWire struct {
	NoticeHash string `json:"notice_hash"`
	Reads      int64  `json:"reads"`
	Likes      int64  `json:"likes"`
	ReadByMe   bool   `json:"read_by_me"`
	LikedByMe  bool   `json:"liked_by_me"`
}

func setupNoticeAPI(t *testing.T, content string) announcementAPIFixture {
	t.Helper()
	fixture := setupAnnouncementAPI(t)
	// The controller test binary leaves common.OptionMap nil unless a previous
	// case loaded it, and this write holds OptionMapRWMutex while assigning.
	// Initialise the map and release the lock on every exit path so a failure
	// here can never wedge the announcement fixture's t.Cleanup Lock().
	var previousNotice string
	var existed bool
	func() {
		common.OptionMapRWMutex.Lock()
		defer common.OptionMapRWMutex.Unlock()
		if common.OptionMap == nil {
			common.OptionMap = make(map[string]string)
		}
		previousNotice, existed = common.OptionMap["Notice"]
		common.OptionMap["Notice"] = content
	}()
	t.Cleanup(func() {
		common.OptionMapRWMutex.Lock()
		defer common.OptionMapRWMutex.Unlock()
		if existed {
			common.OptionMap["Notice"] = previousNotice
		} else {
			delete(common.OptionMap, "Notice")
		}
	})
	dialect := os.Getenv("TEST_NOTICE_DIALECT")
	if dialect == "" {
		dialect = "sqlite"
	}
	if dialect != "sqlite" {
		require.Contains(t, []string{"mysql", "postgres"}, dialect)
		dsn := os.Getenv("TEST_" + strings.ToUpper(dialect) + "_DSN")
		require.NotEmpty(t, dsn)
		name := fmt.Sprintf("newapi_notice_%d", time.Now().UnixNano())
		var original, isolated gorm.Dialector
		if dialect == "mysql" {
			config, err := sqlmysql.ParseDSN(dsn)
			require.NoError(t, err)
			host, _, err := net.SplitHostPort(config.Addr)
			require.NoError(t, err)
			require.True(t, net.ParseIP(host).IsLoopback())
			original = mysql.Open(dsn)
			config.DBName = name
			isolated = mysql.Open(config.FormatDSN())
		} else {
			parsed, err := url.Parse(dsn)
			require.NoError(t, err)
			require.True(t, net.ParseIP(parsed.Hostname()).IsLoopback())
			original = postgres.Open(dsn)
			parsed.Path = "/" + name
			isolated = postgres.Open(parsed.String())
		}
		admin, err := gorm.Open(original, &gorm.Config{Logger: logger.Discard})
		require.NoError(t, err)
		create := "CREATE DATABASE " + name
		if dialect == "mysql" {
			create += " CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci"
		}
		require.NoError(t, admin.Exec(create).Error)
		adminPool, err := admin.DB()
		require.NoError(t, err)
		require.NoError(t, adminPool.Close())
		db, err := gorm.Open(isolated, &gorm.Config{Logger: logger.Discard})
		require.NoError(t, err)
		require.NoError(t, db.AutoMigrate(&model.User{}, &model.UserSession{}, &model.AnnouncementInteraction{}))
		var user model.User
		var session model.UserSession
		require.NoError(t, fixture.db.First(&user, fixture.userID).Error)
		require.NoError(t, fixture.db.Where("sid = ?", fixture.sessionID).First(&session).Error)
		require.NoError(t, db.Create(&user).Error)
		require.NoError(t, db.Create(&session).Error)
		fixture.db, model.DB = db, db
		if dialect == "mysql" {
			common.SetMainDatabaseType(common.DatabaseTypeMySQL)
		} else {
			common.SetMainDatabaseType(common.DatabaseTypePostgreSQL)
		}
		t.Cleanup(func() {
			pool, err := db.DB()
			if assert.NoError(t, err) {
				assert.NoError(t, pool.Close())
			}
		})
		testutil.PrepareSessionSigningKey(t, db)
	}
	var version string
	versionQuery := "SELECT VERSION()"
	if dialect == "sqlite" {
		versionQuery = "SELECT sqlite_version()"
	}
	require.NoError(t, fixture.db.Raw(versionQuery).Scan(&version).Error)
	t.Logf("notice database: %s %s", dialect, version)
	require.NoError(t, fixture.db.AutoMigrate(&model.Option{}, &noticeInteractionWire{}))
	require.NoError(t, fixture.db.Create(&model.Option{Key: "Notice", Value: content}).Error)
	return fixture
}

func TestNoticeAPIRevisionAndIndependentEngagement(t *testing.T) {
	t.Run("ECMAScript trim preserves non-trim whitespace", func(t *testing.T) {
		fixture := setupNoticeAPI(t, "\ufeff\u0085Notice\u0085\ufeff")
		hash := fmt.Sprintf("%x", sha256.Sum256([]byte("\u0085Notice\u0085")))
		response, payload := requestAnnouncementAPI(t, fixture, http.MethodGet, "/api/notice/stats", "", "")
		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
		require.True(t, payload.Success)
		var stats noticeStatsWire
		require.NoError(t, common.Unmarshal(payload.Data, &stats))
		assert.Equal(t, noticeStatsWire{NoticeHash: hash}, stats)
		response, payload = requestAnnouncementAPI(t, fixture, http.MethodPost, "/api/notice/read", fixture.accessToken, `
			{"notice_hash":"`+hash+`","user_id":999}`)
		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
		require.True(t, payload.Success)
		var saved noticeInteractionWire
		require.NoError(t, fixture.db.First(&saved).Error)
		assert.Equal(t, fixture.userID, saved.UserId, "submitted owner fields cannot redirect engagement")
	})

	const content = "\ufeff\u00a0 \u2028# Notice 佬友\u2029\u3000"
	fixture := setupNoticeAPI(t, content)
	hash := fmt.Sprintf("%x", sha256.Sum256([]byte("# Notice 佬友")))
	for _, step := range []struct {
		method, path string
		reads, likes int64
		read, liked  bool
	}{
		{http.MethodGet, "/api/notice/stats", 0, 0, false, false},
		{http.MethodPost, "/api/notice/like", 0, 1, false, true},
		{http.MethodPost, "/api/notice/like", 0, 1, false, true},
		{http.MethodPost, "/api/notice/read", 1, 1, true, true},
		{http.MethodPost, "/api/notice/read", 1, 1, true, true},
		{http.MethodDelete, "/api/notice/like", 1, 0, true, false},
		{http.MethodDelete, "/api/notice/like", 1, 0, true, false},
	} {
		response, payload := requestAnnouncementAPI(t, fixture, step.method, step.path, fixture.accessToken, `{"notice_hash":"`+hash+`"}`)
		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
		require.True(t, payload.Success)
		assert.Contains(t, response.Header().Get("Cache-Control"), "no-store")
		var stats noticeStatsWire
		require.NoError(t, common.Unmarshal(payload.Data, &stats))
		assert.Equal(t, noticeStatsWire{hash, step.reads, step.likes, step.read, step.liked}, stats)
	}
	var saved noticeInteractionWire
	require.NoError(t, fixture.db.First(&saved).Error)
	assert.Equal(t, fixture.userID, saved.UserId)
	firstRead := saved.ReadAt
	response, payload := requestAnnouncementAPI(t, fixture, http.MethodGet, "/api/notice/stats?user_id=1&notice_hash=ignored", "", "")
	require.Equal(t, http.StatusOK, response.Code)
	var anonymous noticeStatsWire
	require.NoError(t, common.Unmarshal(payload.Data, &anonymous))
	assert.Equal(t, noticeStatsWire{NoticeHash: hash, Reads: 1}, anonymous)
	response, payload = requestAnnouncementAPI(t, fixture, http.MethodGet, "/api/notice", "", "")
	require.Equal(t, http.StatusOK, response.Code)
	var original string
	require.NoError(t, common.Unmarshal(payload.Data, &original))
	assert.Equal(t, content, original, "existing content endpoint remains the original string")
	// A committed SQL publication wins while this process still holds A.
	require.NoError(t, fixture.db.Model(&model.Option{}).Where(map[string]any{"key": "Notice"}).Update("value", "Notice B").Error)
	hashB := fmt.Sprintf("%x", sha256.Sum256([]byte("Notice B")))
	response, payload = requestAnnouncementAPI(t, fixture, http.MethodGet, "/api/notice/stats", fixture.accessToken, "")
	require.Equal(t, http.StatusOK, response.Code)
	var revised noticeStatsWire
	require.NoError(t, common.Unmarshal(payload.Data, &revised))
	assert.Equal(t, noticeStatsWire{NoticeHash: hashB}, revised)
	for _, path := range []string{"/api/notice/read", "/api/notice/like"} {
		response, _ = requestAnnouncementAPI(t, fixture, http.MethodPost, path, fixture.accessToken, `{"notice_hash":"`+hash+`"}`)
		assert.Equal(t, http.StatusConflict, response.Code, response.Body.String())
		assert.Contains(t, response.Body.String(), `"code":"NOTICE_REVISION_MISMATCH"`)
	}
	var rows []noticeInteractionWire
	require.NoError(t, fixture.db.Find(&rows).Error)
	require.Len(t, rows, 1)
	assert.Equal(t, firstRead, rows[0].ReadAt)
	assert.Equal(t, hash, rows[0].NoticeHash)
}

func TestNoticeAPIAuthenticationAndBoundedInput(t *testing.T) {
	t.Run("only a current browser session can write", func(t *testing.T) {
		fixture := setupNoticeAPI(t, "Notice")
		hash := fmt.Sprintf("%x", sha256.Sum256([]byte("Notice")))
		previousLogDB, previousLogType := model.LOG_DB, common.LogDatabaseType()
		model.LOG_DB = fixture.db
		common.SetLogDatabaseType(common.MainDatabaseType())
		t.Cleanup(func() {
			model.LOG_DB = previousLogDB
			common.SetLogDatabaseType(previousLogType)
		})
		require.NoError(t, fixture.db.AutoMigrate(&model.UserAccessToken{}, &model.AuditLog{}, &model.AuditEventOutbox{}, &model.Token{}))
		const pat = "nap_notice-personal-access-token-fixture"
		token := model.UserAccessToken{UserId: fixture.userID, Name: "reader", TokenHash: model.AccessTokenFingerprint(pat), TokenHint: "ture"}
		require.NoError(t, token.SetScopes([]string{"profile:read"}))
		require.NoError(t, fixture.db.Create(&token).Error)
		require.NoError(t, fixture.db.Create(&noticeInteractionWire{
			NoticeHash: hash, UserId: fixture.userID, Liked: true, UpdatedAt: common.GetTimestamp(),
		}).Error)
		response, payload := requestAnnouncementAPI(t, fixture, http.MethodGet, "/api/notice/stats", pat, "")
		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
		var stats noticeStatsWire
		require.NoError(t, common.Unmarshal(payload.Data, &stats))
		assert.True(t, stats.LikedByMe, "a read-scoped PAT can read its own optional viewer state")
		const relayKey = "notice-relay-api-token-fixture"
		require.NoError(t, fixture.db.Create(&model.Token{UserId: fixture.userID, Key: relayKey, Status: common.TokenStatusEnabled, ExpiredTime: -1, UnlimitedQuota: true}).Error)
		bundle, err := service.CreateLoginSession(fixture.userID, "password", "127.0.0.1", "notice-cookie-test")
		require.NoError(t, err)
		// Retain a valid signature and all identity claims while expiring the
		// access JWT, so this exercises expiry rather than a malformed token.
		claims := jwt.MapClaims{}
		_, _, err = jwt.NewParser().ParseUnverified(fixture.accessToken, claims)
		require.NoError(t, err)
		claims["exp"] = time.Now().Add(-time.Minute).Unix()
		key := hmac.New(sha256.New, []byte(common.SessionSecret))
		_, err = key.Write([]byte("new-api/auth/access/v1"))
		require.NoError(t, err)
		expired, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString(key.Sum(nil))
		require.NoError(t, err)
		for _, credential := range []struct {
			name, bearer, cookie, code string
			status                     int
		}{
			{"personal access token", pat, "", "AUTH_SESSION_REQUIRED", http.StatusForbidden},
			{"relay API key", "sk-" + relayKey, "", "", http.StatusUnauthorized},
			{"refresh cookie only", "", bundle.RefreshToken, "", http.StatusUnauthorized},
			{"expired access JWT", expired, "", "AUTH_TOKEN_EXPIRED", http.StatusUnauthorized},
		} {
			t.Run(credential.name, func(t *testing.T) {
				for _, endpoint := range []struct{ method, path string }{{"POST", "/api/notice/read"}, {"POST", "/api/notice/like"}, {"DELETE", "/api/notice/like"}} {
					request := httptest.NewRequest(endpoint.method, endpoint.path, strings.NewReader(`{"notice_hash":"`+hash+`","user_id":1}`))
					request.Header.Set("Content-Type", "application/json")
					if credential.bearer != "" {
						request.Header.Set("Authorization", "Bearer "+credential.bearer)
					}
					if credential.cookie != "" {
						request.AddCookie(&http.Cookie{Name: service.RefreshCookieName, Value: credential.cookie})
						request.AddCookie(&http.Cookie{Name: service.SessionHintCookieName, Value: service.SessionHintCookieValue})
						request.Header.Set("Origin", "https://untrusted.example")
					}
					response := httptest.NewRecorder()
					fixture.router.ServeHTTP(response, request)
					assert.Equal(t, credential.status, response.Code, response.Body.String())
					assert.Contains(t, response.Header().Get("Cache-Control"), "no-store")
					if credential.bearer != "" {
						assert.NotContains(t, response.Body.String(), credential.bearer, "response must exclude credentials")
					}
					if credential.cookie != "" {
						assert.NotContains(t, response.Body.String(), credential.cookie, "response must exclude refresh cookies")
					}
					if credential.code != "" {
						assert.Contains(t, response.Body.String(), `"code":"`+credential.code+`"`)
					}
				}
			})
		}
		var count int64
		require.NoError(t, fixture.db.Model(&noticeInteractionWire{}).Count(&count).Error)
		assert.EqualValues(t, 1, count, "every rejected identity leaves engagement unchanged")
		var saved noticeInteractionWire
		require.NoError(t, fixture.db.First(&saved).Error)
		assert.Zero(t, saved.ReadAt)
		assert.True(t, saved.Liked)
	})

	fixture := setupNoticeAPI(t, "Notice")
	hash := fmt.Sprintf("%x", sha256.Sum256([]byte("Notice")))
	for _, endpoint := range []struct{ method, path string }{{"POST", "/api/notice/read"}, {"POST", "/api/notice/like"}, {"DELETE", "/api/notice/like"}} {
		response, _ := requestAnnouncementAPI(t, fixture, endpoint.method, endpoint.path, "", `{"notice_hash":"`+hash+`","user_id":1}`)
		assert.Equal(t, http.StatusUnauthorized, response.Code)
	}
	for _, body := range []string{`{}`, `null`, `{"notice_hash":1}`, `{"notice_hash":"bad"}`, `{"notice_hash":"` + strings.ToUpper(hash) + `"}`, `{"notice_hash":"` + hash + `"} {}`, strings.Repeat(" ", 2049)} {
		response, _ := requestAnnouncementAPI(t, fixture, "POST", "/api/notice/read", fixture.accessToken, body)
		assert.Equal(t, http.StatusBadRequest, response.Code, response.Body.String())
	}
	require.NoError(t, fixture.db.Model(&model.UserSession{}).Where("sid = ?", fixture.sessionID).Update("status", model.UserSessionStatusRevoked).Error)
	response, _ := requestAnnouncementAPI(t, fixture, "POST", "/api/notice/read", fixture.accessToken, `{"notice_hash":"`+hash+`"}`)
	assert.Equal(t, http.StatusUnauthorized, response.Code)
	var count int64
	require.NoError(t, fixture.db.Model(&noticeInteractionWire{}).Count(&count).Error)
	assert.Zero(t, count)
}

func TestNoticeAPIStorageRollbackAndConcurrentIdempotence(t *testing.T) {
	fixture := setupNoticeAPI(t, "Notice")
	hash := fmt.Sprintf("%x", sha256.Sum256([]byte("Notice")))
	callback := "notice:test:failed-projection"
	require.NoError(t, fixture.db.Callback().Query().Before("gorm:query").Register(callback, func(tx *gorm.DB) {
		if tx.Statement.Table == "notice_interactions" {
			tx.AddError(errors.New("private database projection failure"))
		}
	}))
	response, _ := requestAnnouncementAPI(t, fixture, "POST", "/api/notice/read", fixture.accessToken, `{"notice_hash":"`+hash+`"}`)
	assert.Equal(t, http.StatusInternalServerError, response.Code, response.Body.String())
	assert.NotContains(t, response.Body.String(), "private database")
	require.NoError(t, fixture.db.Callback().Query().Remove(callback))
	var count int64
	require.NoError(t, fixture.db.Model(&noticeInteractionWire{}).Count(&count).Error)
	assert.Zero(t, count, "a response projection failure rolls back engagement")
	start := make(chan struct{})
	responses := make(chan *httptest.ResponseRecorder, 4)
	var workers sync.WaitGroup
	for _, path := range []string{"/api/notice/read", "/api/notice/like", "/api/notice/read", "/api/notice/like"} {
		workers.Go(func() {
			<-start
			request := httptest.NewRequest("POST", path, strings.NewReader(`{"notice_hash":"`+hash+`"}`))
			request.Header.Set("Authorization", "Bearer "+fixture.accessToken)
			request.Header.Set("Content-Type", "application/json")
			response := httptest.NewRecorder()
			fixture.router.ServeHTTP(response, request)
			responses <- response
		})
	}
	close(start)
	workers.Wait()
	close(responses)
	for response := range responses {
		assert.Equal(t, http.StatusOK, response.Code, response.Body.String())
	}
	response, payload := requestAnnouncementAPI(t, fixture, "GET", "/api/notice/stats", fixture.accessToken, "")
	require.Equal(t, http.StatusOK, response.Code)
	var stats noticeStatsWire
	require.NoError(t, common.Unmarshal(payload.Data, &stats))
	assert.Equal(t, noticeStatsWire{hash, 1, 1, true, true}, stats)
	require.NoError(t, fixture.db.Model(&noticeInteractionWire{}).Count(&count).Error)
	assert.EqualValues(t, 1, count)
}

func TestNoticeAPIWriteRateLimitAndUnavailableStore(t *testing.T) {
	t.Run("empty and missing publications have no engagement", func(t *testing.T) {
		fixture := setupNoticeAPI(t, "\ufeff \u00a0\u2028")
		hash := fmt.Sprintf("%x", sha256.Sum256([]byte("")))
		for _, missing := range []bool{false, true} {
			if missing {
				require.NoError(t, fixture.db.Where(map[string]any{"key": "Notice"}).Delete(&model.Option{}).Error)
			}
			for _, endpoint := range []struct{ method, path string }{{"GET", "/api/notice/stats"}, {"POST", "/api/notice/read"}, {"POST", "/api/notice/like"}, {"DELETE", "/api/notice/like"}} {
				response, payload := requestAnnouncementAPI(t, fixture, endpoint.method, endpoint.path, fixture.accessToken, `{"notice_hash":"`+hash+`"}`)
				assert.Equal(t, http.StatusNotFound, response.Code, response.Body.String())
				assert.False(t, payload.Success)
				assert.Contains(t, response.Body.String(), `"code":"NOTICE_NOT_FOUND"`)
				assert.Contains(t, response.Header().Get("Cache-Control"), "no-store")
			}
		}
		var count int64
		require.NoError(t, fixture.db.Model(&noticeInteractionWire{}).Count(&count).Error)
		assert.Zero(t, count)
	})

	fixture := setupNoticeAPI(t, "Notice")
	hash := fmt.Sprintf("%x", sha256.Sum256([]byte("Notice")))
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	previousClient, previousNum, previousDuration := common.RDB, common.CriticalRateLimitNum, common.CriticalRateLimitDuration
	t.Cleanup(func() {
		common.RDB = previousClient
		common.CriticalRateLimitNum, common.CriticalRateLimitDuration = previousNum, previousDuration
		assert.NoError(t, client.Close())
	})
	common.RDB, common.RedisEnabled, common.CriticalRateLimitEnable = client, true, true
	common.CriticalRateLimitNum, common.CriticalRateLimitDuration = 2, 60
	fixture.router = gin.New()
	router.SetApiRouter(fixture.router)
	for i, endpoint := range []struct{ method, path string }{{"POST", "/api/notice/read"}, {"POST", "/api/notice/like"}, {"DELETE", "/api/notice/like"}} {
		request := httptest.NewRequest(endpoint.method, endpoint.path, strings.NewReader(`{"notice_hash":"`+hash+`"}`))
		request.Header.Set("Authorization", "Bearer "+fixture.accessToken)
		request.Header.Set("Content-Type", "application/json")
		request.RemoteAddr = fmt.Sprintf("192.0.2.%d:1234", i+1)
		response := httptest.NewRecorder()
		fixture.router.ServeHTTP(response, request)
		want := http.StatusOK
		if i == 2 {
			want = http.StatusTooManyRequests
			assert.NotEmpty(t, response.Header().Get("Retry-After"))
		}
		assert.Equal(t, want, response.Code, response.Body.String())
	}
	response, payload := requestAnnouncementAPI(t, fixture, "GET", "/api/notice/stats", fixture.accessToken, "")
	require.Equal(t, http.StatusOK, response.Code)
	var stats noticeStatsWire
	require.NoError(t, common.Unmarshal(payload.Data, &stats))
	assert.True(t, stats.LikedByMe)
	require.NoError(t, fixture.db.Migrator().DropTable(&noticeInteractionWire{}))
	response, _ = requestAnnouncementAPI(t, fixture, "GET", "/api/notice/stats", "", "")
	assert.Equal(t, http.StatusInternalServerError, response.Code)
	assert.NotContains(t, response.Body.String(), "notice_interactions")
}
