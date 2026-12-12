package controller

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The nested privileged group used by production routes is `AdminAuth` then
// `RootAuth`. Both middlewares start the fallback audit, so without the
// single-writer guard one mutation would be recorded twice. These tests build the
// group locally because this package cannot import router (import cycle);
// production registration is verified in the router package.
//
// Each case owns its fixture, so one case cannot observe the other's rows.

func TestAdminWriteAuditNestedRootActor(t *testing.T) {
	user, rootJWT := nestedRootFixture(t, "a1-nested-root-session")
	engine := nestedRootEngine()

	before := businessAuditCount(t)
	request := httptest.NewRequest(http.MethodPost, "/api/admin/root/probe", nil)
	request.Header.Set("Authorization", "Bearer "+rootJWT)
	request.RemoteAddr = "198.51.100.11:4321"
	response := httptest.NewRecorder()
	engine.ServeHTTP(response, request)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())

	drainControllerAuditOutbox(t)
	rows := businessAuditRows(t, "/api/admin/root/probe")
	require.Len(t, rows, 1, "nested AdminAuth then RootAuth must record exactly one row")
	assert.Equal(t, common.RoleRootUser, rows[0].ActorRole)
	assert.Equal(t, model.AuditCategoryOperation, rows[0].Category)
	assert.True(t, rows[0].Success)
	assert.Equal(t, user.Id, rows[0].UserId)
	assert.Equal(t, before+1, businessAuditCount(t))
}

// TestAdminWriteAuditNestedRootRejection proves a request that passed the outer
// AdminAuth but is refused by the inner RootAuth still leaves exactly one failed
// row: A1 records the rejection instead of dropping it.
func TestAdminWriteAuditNestedRootRejection(t *testing.T) {
	user, adminJWT := nestedAdminFixture(t, "a1-nested-admin-session")
	engine := nestedRootEngine()

	request := httptest.NewRequest(http.MethodPost, "/api/admin/root/probe", nil)
	request.Header.Set("Authorization", "Bearer "+adminJWT)
	request.RemoteAddr = "198.51.100.12:4321"
	response := httptest.NewRecorder()
	engine.ServeHTTP(response, request)
	require.Equal(t, http.StatusForbidden, response.Code, response.Body.String())

	drainControllerAuditOutbox(t)
	rows := businessAuditRows(t, "/api/admin/root/probe")
	require.Len(t, rows, 1, "a request rejected by the inner RootAuth leaves exactly one failed row")
	assert.False(t, rows[0].Success)
	assert.Equal(t, http.StatusForbidden, rows[0].Status)
	assert.Equal(t, user.Id, rows[0].UserId)
}

// nestedRootFixture promotes the fixture actor to root and issues a session after
// the promotion, so the root-only group is reachable.
func nestedRootFixture(t *testing.T, sid string) (*model.User, string) {
	t.Helper()
	user, _ := setupAccessTokenAudit(t)
	require.NoError(t, model.DB.Model(&model.User{}).Where("id = ?", user.Id).
		Update("role", common.RoleRootUser).Error)
	identity, jwt := createAccessTokenTestSession(t, user.Id, sid)
	require.NotEmpty(t, identity.SessionID)
	return user, jwt
}

// nestedAdminFixture keeps the actor an administrator so the inner RootAuth
// rejects the request after the outer AdminAuth accepted it.
func nestedAdminFixture(t *testing.T, sid string) (*model.User, string) {
	t.Helper()
	user, _ := setupAccessTokenAudit(t)
	identity, jwt := createAccessTokenTestSession(t, user.Id, sid)
	require.NotEmpty(t, identity.SessionID)
	return user, jwt
}

func nestedRootEngine() *gin.Engine {
	engine := gin.New()
	admin := engine.Group("/api/admin")
	admin.Use(middleware.AdminAuth())
	root := admin.Group("/root")
	root.Use(middleware.RootAuth())
	root.POST("/probe", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"success": true})
	})
	return engine
}

func businessAuditCount(t *testing.T) int64 {
	t.Helper()
	var count int64
	require.NoError(t, model.LOG_DB.Model(&model.AuditLog{}).
		Where("event_id <> ?", model.AuditChainCheckpointEventId).Count(&count).Error)
	return count
}

// businessAuditRows returns the operation rows for one route, excluding the
// internal chain checkpoint that shares the same table.
func businessAuditRows(t *testing.T, route string) []model.AuditLog {
	t.Helper()
	var rows []model.AuditLog
	require.NoError(t, model.LOG_DB.
		Where("route = ? AND event_id <> ?", route, model.AuditChainCheckpointEventId).
		Order("id").Find(&rows).Error)
	return rows
}
