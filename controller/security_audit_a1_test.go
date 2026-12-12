package controller

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// securityAuditRouter registers write routes that are deliberately absent from
// middleware.auditRouteActions, so every documented case exercises the generic
// fallback rather than a hand-maintained table entry.
func securityAuditRouter() *gin.Engine {
	router := gin.New()
	router.Use(middleware.RequestId())
	admin := router.Group("/api/admin", middleware.AdminAuth())
	admin.POST("/security-audit-probe", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"success": true})
	})
	admin.PUT("/security-audit-probe", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"success": true})
	})
	admin.PATCH("/security-audit-probe", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"success": false})
	})
	admin.DELETE("/security-audit-probe", func(c *gin.Context) {
		c.Status(http.StatusNoContent)
	})
	admin.POST("/security-audit-fail", func(c *gin.Context) {
		c.JSON(http.StatusBadRequest, gin.H{"success": false})
	})
	admin.POST("/security-audit-error", func(c *gin.Context) {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false})
	})
	admin.POST("/security-audit-abort", func(c *gin.Context) {
		c.AbortWithStatus(http.StatusTooManyRequests)
	})
	admin.POST("/security-audit-rich", func(c *gin.Context) {
		recordManageAudit(c, "channel.key_view", map[string]any{"id": 7, "key": "sk-live-abcdefghijklmnop"})
		c.JSON(http.StatusOK, gin.H{"success": true})
	})
	admin.POST("/security-audit-marked", func(c *gin.Context) {
		common.SetContextKey(c, constant.ContextKeyAuditLogged, true)
		c.JSON(http.StatusOK, gin.H{"success": true})
	})
	admin.GET("/security-audit-probe", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"success": true})
	})
	return router
}

func securityAuditSessionRequest(t *testing.T, router http.Handler, method, path, jwt string) *httptest.ResponseRecorder {
	t.Helper()
	request := httptest.NewRequest(method, path, strings.NewReader(`{"password":"body-secret-value","token":"body-token-value"}`))
	request.Header.Set("Authorization", "Bearer "+jwt)
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("User-Agent", "audit-a1-client")
	request.RemoteAddr = "198.51.100.9:4321"
	response := httptest.NewRecorder()
	router.ServeHTTP(response, request)
	return response
}

// TestAdminWriteAuditCoverage is the A1 contract: every admin/root mutating
// request produces exactly one operation audit row, a handler that writes a
// richer record is not duplicated, and the skip marker suppresses the generic
// row. Failures and a 204 still leave one row with the true outcome.
func TestAdminWriteAuditCoverage(t *testing.T) {
	user, _ := setupAccessTokenAudit(t)
	_, jwt := createAccessTokenTestSession(t, user.Id, "a1-admin-session")
	require.NoError(t, model.DB.Model(&model.User{}).Where("id = ?", user.Id).Update("email", "audit-actor@example.com").Error)
	router := securityAuditRouter()

	cases := []struct {
		name        string
		method      string
		path        string
		wantStatus  int
		wantSuccess bool
		wantAction  string
	}{
		{"post", http.MethodPost, "/api/admin/security-audit-probe", 200, true, "generic"},
		{"put", http.MethodPut, "/api/admin/security-audit-probe", 200, true, "generic"},
		{"patch-business-failure", http.MethodPatch, "/api/admin/security-audit-probe", 200, false, "generic"},
		{"delete-no-content", http.MethodDelete, "/api/admin/security-audit-probe", 204, true, "generic"},
		{"bad-request", http.MethodPost, "/api/admin/security-audit-fail", 400, false, "generic"},
		{"server-error", http.MethodPost, "/api/admin/security-audit-error", 500, false, "generic"},
		{"aborted", http.MethodPost, "/api/admin/security-audit-abort", 429, false, "generic"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			response := securityAuditSessionRequest(t, router, tc.method, tc.path, jwt)
			require.Equal(t, tc.wantStatus, response.Code)
			drainControllerAuditOutbox(t)
			var rows []model.AuditLog
			require.NoError(t, model.LOG_DB.Where("method = ? AND route = ?", tc.method, tc.path).Find(&rows).Error)
			require.Len(t, rows, 1, "each mutating admin request leaves exactly one audit row")
			row := rows[0]
			assert.Equal(t, model.AuditCategoryOperation, row.Category)
			assert.Equal(t, tc.wantAction, row.Action)
			assert.Equal(t, tc.wantStatus, row.Status)
			assert.Equal(t, tc.wantSuccess, row.Success)
			assert.Equal(t, user.Id, row.UserId)
			assert.Equal(t, user.Role, row.ActorRole)
			assert.Equal(t, "audit-actor@example.com", row.ActorEmail, "the actor email is a display snapshot")
			assert.Equal(t, "session", row.AuthMethod)
			assert.GreaterOrEqual(t, row.LatencyMs, int64(0))
			assert.Equal(t, "Bearer ***", row.CredentialMasked, "the credential is stored masked only")
			assert.NotContains(t, strings.ToLower(row.Content), "body-secret-value")
			stored, err := common.Marshal(row)
			require.NoError(t, err)
			assert.NotContains(t, string(stored), "body-secret-value", "request bodies must never enter an audit row")
			assert.NotContains(t, string(stored), "body-token-value")
			require.NotNil(t, row.Other.AuditInfo)
			assert.Equal(t, tc.method, row.Other.AuditInfo.Method)
			assert.Equal(t, tc.wantSuccess, row.Other.AuditInfo.Success)
		})
	}

	t.Run("rich-handler-not-duplicated", func(t *testing.T) {
		response := securityAuditSessionRequest(t, router, http.MethodPost, "/api/admin/security-audit-rich", jwt)
		require.Equal(t, 200, response.Code)
		drainControllerAuditOutbox(t)
		var rows []model.AuditLog
		require.NoError(t, model.LOG_DB.Where("route = ?", "/api/admin/security-audit-rich").Find(&rows).Error)
		require.Len(t, rows, 1, "a handler that records its own audit event must not also get the generic row")
		assert.Equal(t, "channel.key_view", rows[0].Action)
		stored, err := common.Marshal(rows[0])
		require.NoError(t, err)
		assert.NotContains(t, string(stored), "sk-live-abcdefghijklmnop", "a channel key must be masked in the audit row")
	})

	t.Run("skip-marker-emits-nothing", func(t *testing.T) {
		response := securityAuditSessionRequest(t, router, http.MethodPost, "/api/admin/security-audit-marked", jwt)
		require.Equal(t, 200, response.Code)
		drainControllerAuditOutbox(t)
		var count int64
		require.NoError(t, model.LOG_DB.Model(&model.AuditLog{}).Where("route = ?", "/api/admin/security-audit-marked").Count(&count).Error)
		assert.Zero(t, count, "the handler skip marker must suppress the generic operation row")
	})

	t.Run("read-request-not-audited", func(t *testing.T) {
		response := securityAuditSessionRequest(t, router, http.MethodGet, "/api/admin/security-audit-probe", jwt)
		require.Equal(t, 200, response.Code)
		drainControllerAuditOutbox(t)
		var count int64
		require.NoError(t, model.LOG_DB.Model(&model.AuditLog{}).Where("method = ? AND category = ?", http.MethodGet, model.AuditCategoryOperation).Count(&count).Error)
		assert.Zero(t, count, "GET requests must not create an operation row through the mutation fallback")
	})
}
