package controller_test

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/internal/testutil"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/router"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/console_setting"
	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type announcementAPIFixture struct {
	router      *gin.Engine
	db          *gorm.DB
	userID      int
	accessToken string
	sessionID   string
}

type announcementAPIResponse struct {
	Success    bool              `json:"success"`
	MessageKey string            `json:"message_key"`
	Data       common.RawMessage `json:"data"`
}

func setupAnnouncementAPI(t *testing.T) announcementAPIFixture {
	t.Helper()
	previousDB, previousType := model.DB, common.MainDatabaseType()
	previousRedis, previousSecret := common.RedisEnabled, common.SessionSecret
	previousGlobalLimit, previousCriticalLimit := common.GlobalApiRateLimitEnable, common.CriticalRateLimitEnable
	previousMode := gin.Mode()
	common.OptionMapRWMutex.RLock()
	previousAnnouncements := console_setting.GetConsoleSetting().Announcements
	previousEnabled := console_setting.GetConsoleSetting().AnnouncementsEnabled
	common.OptionMapRWMutex.RUnlock()
	t.Cleanup(func() {
		model.DB = previousDB
		common.SetMainDatabaseType(previousType)
		common.RedisEnabled, common.SessionSecret = previousRedis, previousSecret
		common.GlobalApiRateLimitEnable, common.CriticalRateLimitEnable = previousGlobalLimit, previousCriticalLimit
		gin.SetMode(previousMode)
		common.OptionMapRWMutex.Lock()
		console_setting.GetConsoleSetting().Announcements = previousAnnouncements
		console_setting.GetConsoleSetting().AnnouncementsEnabled = previousEnabled
		common.OptionMapRWMutex.Unlock()
	})
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "announcement-api.db")), &gorm.Config{})
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)
	t.Cleanup(func() { assert.NoError(t, pool.Close()) })
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.UserSession{}, &model.SessionSigningKeyEpoch{}, &model.AnnouncementInteraction{}))
	model.DB = db
	common.SetMainDatabaseType(common.DatabaseTypeSQLite)
	common.RedisEnabled = false
	common.SessionSecret = "announcement-api-fixture-signing-key"
	testutil.PrepareSessionSigningKey(t, db)
	common.GlobalApiRateLimitEnable, common.CriticalRateLimitEnable = false, false
	gin.SetMode(gin.TestMode)
	publishTestAnnouncements(true, `[{"id":101,"content":"Maintenance","publishDate":"2026-12-01T00:00:00Z"},{"id":102,"content":"Release","publishDate":"2026-12-02T00:00:00Z"}]`)
	user := model.User{
		Username: "announcement-reader", Password: "unused", Role: common.RoleCommonUser,
		Status: common.UserStatusEnabled, Group: "default", AuthVersion: 1, AffCode: "announcement-reader",
	}
	require.NoError(t, db.Create(&user).Error)
	const sid = "announcement-api-session"
	now := common.GetTimestamp()
	require.NoError(t, model.CreateUserSession(&model.UserSession{
		SID: sid, UserID: user.Id, Version: 1, UserAuthVersion: 1,
		Status: model.UserSessionStatusActive, RefreshHash: strings.Repeat("a", 64),
		LoginMethod: "password", CreatedAt: now, LastActiveAt: now, ExpiresAt: now + 3600,
	}))
	accessToken, _, err := service.IssueAccessToken(service.AuthIdentity{
		UserID: user.Id, SessionID: sid, UserAuthVersion: 1, SessionVersion: 1,
	})
	require.NoError(t, err)
	engine := gin.New()
	router.SetApiRouter(engine)
	return announcementAPIFixture{router: engine, db: db, userID: user.Id, accessToken: accessToken, sessionID: sid}
}

func publishTestAnnouncements(enabled bool, announcements string) {
	common.OptionMapRWMutex.Lock()
	defer common.OptionMapRWMutex.Unlock()
	console_setting.GetConsoleSetting().AnnouncementsEnabled = enabled
	console_setting.GetConsoleSetting().Announcements = announcements
}

func requestAnnouncementAPI(t *testing.T, fixture announcementAPIFixture, method, path, credential, body string) (*httptest.ResponseRecorder, announcementAPIResponse) {
	t.Helper()
	request := httptest.NewRequest(method, path, strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	if credential != "" {
		request.Header.Set("Authorization", "Bearer "+credential)
	}
	response := httptest.NewRecorder()
	fixture.router.ServeHTTP(response, request)
	var payload announcementAPIResponse
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &payload), response.Body.String())
	return response, payload
}

func TestAnnouncementAPI(t *testing.T) {
	t.Run("stats include only current numeric ids and anonymous views have no personal like", func(t *testing.T) {
		fixture := setupAnnouncementAPI(t)
		publishTestAnnouncements(true, `[{"id":101},{"id":102},{"id":103},{"id":101},{},{"id":0},{"id":-1},{"id":"104"},{"id":104.5},{"id":null},{"id":true},{"id":{}},{"id":9223372036854775808}]`)
		require.NoError(t, fixture.db.Create(&[]model.AnnouncementInteraction{
			{AnnouncementId: 101, UserId: fixture.userID, ReadAt: 123, Liked: true},
			{AnnouncementId: 101, UserId: 77, ReadAt: 456},
			{AnnouncementId: 102, UserId: 77, Liked: true},
			{AnnouncementId: 901, UserId: fixture.userID, ReadAt: 789, Liked: true},
		}).Error)
		for _, credential := range []string{fixture.accessToken, ""} {
			response, payload := requestAnnouncementAPI(t, fixture, http.MethodGet, "/api/announcements/stats?ids=901&user_id=77", credential, "")
			require.Equal(t, http.StatusOK, response.Code, response.Body.String())
			require.True(t, payload.Success, response.Body.String())
			assert.Contains(t, response.Header().Get("Cache-Control"), "no-store")
			var stats map[int]model.AnnouncementStats
			require.NoError(t, common.Unmarshal(payload.Data, &stats))
			assert.Equal(t, map[int]model.AnnouncementStats{
				101: {Reads: 2, Likes: 1, LikedByMe: credential != ""},
				102: {Likes: 1},
				103: {},
			}, stats)
		}
	})

	t.Run("the current list accepts one hundred ids and rejects an oversized publication", func(t *testing.T) {
		fixture := setupAnnouncementAPI(t)
		announcements := make([]map[string]int, 101)
		for i := range announcements {
			announcements[i] = map[string]int{"id": i + 1}
		}
		for _, size := range []int{100, 101} {
			encoded, err := common.Marshal(announcements[:size])
			require.NoError(t, err)
			publishTestAnnouncements(true, string(encoded))
			response, payload := requestAnnouncementAPI(t, fixture, http.MethodGet, "/api/announcements/stats", "", "")
			require.Equal(t, http.StatusOK, response.Code)
			if size == 101 {
				assert.False(t, payload.Success)
				assert.Equal(t, "Announcements cannot exceed 100 entries", payload.MessageKey)
				continue
			}
			require.True(t, payload.Success)
			var stats map[int]model.AnnouncementStats
			require.NoError(t, common.Unmarshal(payload.Data, &stats))
			assert.Len(t, stats, 100)
			assert.Equal(t, model.AnnouncementStats{}, stats[100])
		}
	})

	t.Run("read and like desired-state retries return idempotent counts for the authenticated viewer", func(t *testing.T) {
		fixture := setupAnnouncementAPI(t)
		for _, step := range []struct {
			method, path string
			want         model.AnnouncementStats
		}{
			{http.MethodPost, "/api/announcements/101/read", model.AnnouncementStats{Reads: 1}},
			{http.MethodPost, "/api/announcements/101/read", model.AnnouncementStats{Reads: 1}},
			{http.MethodPost, "/api/announcements/101/like", model.AnnouncementStats{Reads: 1, Likes: 1, LikedByMe: true}},
			{http.MethodPost, "/api/announcements/101/like", model.AnnouncementStats{Reads: 1, Likes: 1, LikedByMe: true}},
			{http.MethodDelete, "/api/announcements/101/like", model.AnnouncementStats{Reads: 1}},
			{http.MethodDelete, "/api/announcements/101/like", model.AnnouncementStats{Reads: 1}},
		} {
			// Neither the query nor body can select the interaction's owner.
			response, payload := requestAnnouncementAPI(t, fixture, step.method, step.path+"?user_id=77", fixture.accessToken, `{"user_id":77,"id":102}`)
			require.Equal(t, http.StatusOK, response.Code, response.Body.String())
			require.True(t, payload.Success, response.Body.String())
			var stats model.AnnouncementStats
			require.NoError(t, common.Unmarshal(payload.Data, &stats))
			assert.Equal(t, step.want, stats)
		}
		var rows []model.AnnouncementInteraction
		require.NoError(t, fixture.db.Find(&rows).Error)
		require.Len(t, rows, 1)
		assert.Equal(t, fixture.userID, rows[0].UserId)
		assert.Equal(t, 101, rows[0].AnnouncementId)
	})

	t.Run("unknown and malformed announcement ids are rejected before any write", func(t *testing.T) {
		fixture := setupAnnouncementAPI(t)
		for _, id := range []string{"999", "0", "-1", "missing", "101.5", "9223372036854775808"} {
			for _, endpoint := range []struct{ method, suffix string }{
				{http.MethodPost, "/read"}, {http.MethodPost, "/like"}, {http.MethodDelete, "/like"},
			} {
				response, payload := requestAnnouncementAPI(t, fixture, endpoint.method, "/api/announcements/"+id+endpoint.suffix, fixture.accessToken, "")
				assert.Equal(t, http.StatusNotFound, response.Code, response.Body.String())
				assert.False(t, payload.Success)
				assert.Equal(t, "Announcement not found", payload.MessageKey)
			}
		}
		var count int64
		require.NoError(t, fixture.db.Model(&model.AnnouncementInteraction{}).Count(&count).Error)
		assert.Zero(t, count)
	})

	t.Run("deletion hides retained interactions and blocks further engagement", func(t *testing.T) {
		fixture := setupAnnouncementAPI(t)
		require.NoError(t, model.SetAnnouncementLike(101, fixture.userID, true))
		publishTestAnnouncements(true, "[]")
		response, payload := requestAnnouncementAPI(t, fixture, http.MethodGet, "/api/announcements/stats", fixture.accessToken, "")
		require.Equal(t, http.StatusOK, response.Code)
		require.True(t, payload.Success)
		assert.JSONEq(t, `{}`, string(payload.Data))
		response, payload = requestAnnouncementAPI(t, fixture, http.MethodDelete, "/api/announcements/101/like", fixture.accessToken, "")
		assert.Equal(t, http.StatusNotFound, response.Code)
		assert.Equal(t, "Announcement not found", payload.MessageKey)
		var retained model.AnnouncementInteraction
		require.NoError(t, fixture.db.First(&retained).Error)
		assert.True(t, retained.Liked)
	})

	t.Run("disabled announcements return not found for stats and every write", func(t *testing.T) {
		fixture := setupAnnouncementAPI(t)
		publishTestAnnouncements(false, `[{"id":101}]`)
		for _, endpoint := range []struct{ method, path string }{
			{http.MethodGet, "/api/announcements/stats"},
			{http.MethodPost, "/api/announcements/101/read"},
			{http.MethodPost, "/api/announcements/101/like"},
			{http.MethodDelete, "/api/announcements/101/like"},
		} {
			response, payload := requestAnnouncementAPI(t, fixture, endpoint.method, endpoint.path, fixture.accessToken, "")
			assert.Equal(t, http.StatusNotFound, response.Code)
			assert.False(t, payload.Success)
			assert.Equal(t, "Announcement not found", payload.MessageKey)
		}
		var count int64
		require.NoError(t, fixture.db.Model(&model.AnnouncementInteraction{}).Count(&count).Error)
		assert.Zero(t, count)
	})

	t.Run("anonymous writes cannot adopt a supplied user id", func(t *testing.T) {
		fixture := setupAnnouncementAPI(t)
		for _, endpoint := range []struct{ method, path string }{
			{http.MethodPost, "/api/announcements/101/read"},
			{http.MethodPost, "/api/announcements/101/like"},
			{http.MethodDelete, "/api/announcements/101/like"},
		} {
			response, payload := requestAnnouncementAPI(t, fixture, endpoint.method, endpoint.path+"?user_id=1", "", `{"user_id":1}`)
			assert.Equal(t, http.StatusUnauthorized, response.Code)
			assert.False(t, payload.Success)
		}
		var count int64
		require.NoError(t, fixture.db.Model(&model.AnnouncementInteraction{}).Count(&count).Error)
		assert.Zero(t, count)
	})

	t.Run("expired and revoked sessions cannot record engagement", func(t *testing.T) {
		for _, state := range []string{"expired", "revoked"} {
			t.Run(state, func(t *testing.T) {
				fixture := setupAnnouncementAPI(t)
				if state == "expired" {
					require.NoError(t, fixture.db.Model(&model.UserSession{}).Where("sid = ?", fixture.sessionID).UpdateColumn("expires_at", 1).Error)
				} else {
					revoked, err := model.RevokeUserSession(fixture.userID, fixture.sessionID, "announcement-test")
					require.NoError(t, err)
					require.True(t, revoked)
				}
				for _, endpoint := range []struct{ method, path string }{
					{http.MethodPost, "/api/announcements/101/read"},
					{http.MethodPost, "/api/announcements/101/like"},
					{http.MethodDelete, "/api/announcements/101/like"},
				} {
					response, payload := requestAnnouncementAPI(t, fixture, endpoint.method, endpoint.path, fixture.accessToken, "")
					assert.Equal(t, http.StatusUnauthorized, response.Code)
					assert.False(t, payload.Success)
				}
				var count int64
				require.NoError(t, fixture.db.Model(&model.AnnouncementInteraction{}).Count(&count).Error)
				assert.Zero(t, count)
			})
		}
	})

	t.Run("personal access tokens can read stats but cannot record engagement", func(t *testing.T) {
		fixture := setupAnnouncementAPI(t)
		previousLogDB, previousLogType := model.LOG_DB, common.LogDatabaseType()
		model.LOG_DB = fixture.db
		common.SetLogDatabaseType(common.DatabaseTypeSQLite)
		t.Cleanup(func() {
			model.LOG_DB = previousLogDB
			common.SetLogDatabaseType(previousLogType)
		})
		require.NoError(t, fixture.db.AutoMigrate(&model.UserAccessToken{}, &model.AuditLog{}, &model.AuditEventOutbox{}))
		const raw = "nap_announcement-api-personal-access-token-fixture"
		token := model.UserAccessToken{UserId: fixture.userID, Name: "reader", TokenHash: model.AccessTokenFingerprint(raw), TokenHint: "ture"}
		require.NoError(t, token.SetScopes([]string{"profile:read"}))
		require.NoError(t, fixture.db.Create(&token).Error)
		require.NoError(t, model.SetAnnouncementLike(101, fixture.userID, true))
		response, payload := requestAnnouncementAPI(t, fixture, http.MethodGet, "/api/announcements/stats", raw, "")
		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
		require.True(t, payload.Success)
		var stats map[int]model.AnnouncementStats
		require.NoError(t, common.Unmarshal(payload.Data, &stats))
		assert.Equal(t, model.AnnouncementStats{Likes: 1, LikedByMe: true}, stats[101])
		for _, endpoint := range []struct{ method, path string }{
			{http.MethodPost, "/api/announcements/101/read"},
			{http.MethodPost, "/api/announcements/101/like"},
			{http.MethodDelete, "/api/announcements/101/like"},
		} {
			response, payload := requestAnnouncementAPI(t, fixture, endpoint.method, endpoint.path, raw, "")
			assert.Equal(t, http.StatusForbidden, response.Code)
			assert.False(t, payload.Success)
			assert.Equal(t, "a dashboard login session is required", payload.MessageKey)
		}
		var saved model.AnnouncementInteraction
		require.NoError(t, fixture.db.First(&saved).Error)
		assert.Zero(t, saved.ReadAt)
		assert.True(t, saved.Liked)
	})

	t.Run("read like and unlike share a per-user write limit even when the ip changes", func(t *testing.T) {
		fixture := setupAnnouncementAPI(t)
		server := miniredis.RunT(t)
		client := redis.NewClient(&redis.Options{Addr: server.Addr()})
		previousClient := common.RDB
		previousNum, previousDuration := common.CriticalRateLimitNum, common.CriticalRateLimitDuration
		t.Cleanup(func() {
			common.RDB = previousClient
			common.CriticalRateLimitNum, common.CriticalRateLimitDuration = previousNum, previousDuration
			assert.NoError(t, client.Close())
		})
		common.RDB, common.RedisEnabled = client, true
		common.CriticalRateLimitEnable = true
		common.CriticalRateLimitNum, common.CriticalRateLimitDuration = 2, 60
		fixture.router = gin.New()
		router.SetApiRouter(fixture.router)
		for _, step := range []struct {
			method, path, address string
			status                int
		}{
			{http.MethodPost, "/api/announcements/101/read", "192.0.2.1:1234", http.StatusOK},
			{http.MethodPost, "/api/announcements/101/like", "192.0.2.2:1234", http.StatusOK},
			{http.MethodDelete, "/api/announcements/101/like", "192.0.2.3:1234", http.StatusTooManyRequests},
		} {
			request := httptest.NewRequest(step.method, step.path, nil)
			request.Header.Set("Authorization", "Bearer "+fixture.accessToken)
			request.RemoteAddr = step.address
			response := httptest.NewRecorder()
			fixture.router.ServeHTTP(response, request)
			assert.Equal(t, step.status, response.Code, response.Body.String())
			if step.status == http.StatusTooManyRequests {
				assert.NotEmpty(t, response.Header().Get("Retry-After"))
			}
		}
		var saved model.AnnouncementInteraction
		require.NoError(t, fixture.db.First(&saved).Error)
		assert.True(t, saved.Liked, "rate-limited unlike must not persist")
		assert.Positive(t, saved.ReadAt)
		response, payload := requestAnnouncementAPI(t, fixture, http.MethodGet, "/api/announcements/stats", fixture.accessToken, "")
		assert.Equal(t, http.StatusOK, response.Code, "stats do not spend the write budget")
		assert.True(t, payload.Success)
	})

	t.Run("storage failures return a stable error instead of successful zero counts", func(t *testing.T) {
		fixture := setupAnnouncementAPI(t)
		require.NoError(t, fixture.db.Migrator().DropTable(&model.AnnouncementInteraction{}))
		for _, endpoint := range []struct{ method, path string }{
			{http.MethodGet, "/api/announcements/stats"},
			{http.MethodPost, "/api/announcements/101/read"},
			{http.MethodPost, "/api/announcements/101/like"},
			{http.MethodDelete, "/api/announcements/101/like"},
		} {
			response, payload := requestAnnouncementAPI(t, fixture, endpoint.method, endpoint.path, fixture.accessToken, "")
			assert.Equal(t, http.StatusInternalServerError, response.Code)
			assert.False(t, payload.Success)
			assert.Equal(t, "Database error, please contact the administrator", payload.MessageKey)
			assert.NotContains(t, response.Body.String(), "announcement_interactions")
			assert.NotContains(t, response.Body.String(), fixture.accessToken)
		}
	})
}
