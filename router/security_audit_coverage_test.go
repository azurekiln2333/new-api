package router

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestAdminMutationRoutesAreAudited proves the automatic A1 coverage on the real
// registration. /api/performance and /api/option are root-only groups built with
// RootAuth, so the request passes the production middleware chain and a missing
// or duplicated row here is a real behaviour regression rather than a fixture
// artefact. Exactly one row is expected, not "at most one".
func TestAdminMutationRoutesAreAudited(t *testing.T) {
	fixture := setupAdminChannelSurfaceFixture(t)

	// Promote the fixture administrator to root so the root-only groups are
	// reachable, then create a server-side session after the promotion.
	require.NoError(t, fixture.database.Model(&model.User{}).Where("id = ?", fixture.adminId).
		Update("role", common.RoleRootUser).Error)
	rootBundle, err := service.CreateLoginSession(fixture.adminId, "password", "127.0.0.1", "security-audit-coverage")
	require.NoError(t, err)

	for _, tc := range []struct{ name, method, path, route, action string }{
		{"performance-gc", http.MethodPost, "/api/performance/gc", "/api/performance/gc", "performance.gc"},
		{"affinity-cache-clear", http.MethodDelete, "/api/option/channel_affinity_cache?all=true", "/api/option/channel_affinity_cache", "option.clear_affinity_cache"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before := businessAuditRowCount(t, fixture)
			response := fixture.request(tc.method, tc.path, rootBundle.AccessToken, "")
			require.Equal(t, http.StatusOK, response.Code, response.Body.String())

			drainRouterAuditOutbox(t)
			var rows []model.AuditLog
			require.NoError(t, fixture.database.
				Where("method = ? AND route = ? AND event_id <> ?", tc.method, tc.route, model.AuditChainCheckpointEventId).
				Find(&rows).Error)
			require.Len(t, rows, 1, "one mutating production request leaves exactly one operation audit row")
			assert.Equal(t, model.AuditCategoryOperation, rows[0].Category)
			assert.Equal(t, tc.action, rows[0].Action)
			assert.Equal(t, http.StatusOK, rows[0].Status)
			assert.True(t, rows[0].Success)
			assert.Equal(t, fixture.adminId, rows[0].UserId)
			// The log database also holds the single internal checkpoint row,
			// which the business count above excludes.
			assert.Equal(t, before+1, businessAuditRowCount(t, fixture))
		})
	}
}

// TestRejectedRootMutationIsAuditedOnce proves coverage does not silently drop a
// failure: authentication succeeds, the handler rejects the request, and exactly
// one failed row is stored.
func TestRejectedRootMutationIsAuditedOnce(t *testing.T) {
	fixture := setupAdminChannelSurfaceFixture(t)
	require.NoError(t, fixture.database.Model(&model.User{}).Where("id = ?", fixture.adminId).
		Update("role", common.RoleRootUser).Error)
	rootBundle, err := service.CreateLoginSession(fixture.adminId, "password", "127.0.0.1", "security-audit-rejected")
	require.NoError(t, err)

	before := businessAuditRowCount(t, fixture)
	// Clearing the affinity cache without rule_name or all=true is a 400.
	response := fixture.request(http.MethodDelete, "/api/option/channel_affinity_cache", rootBundle.AccessToken, "")
	require.Equal(t, http.StatusBadRequest, response.Code, response.Body.String())

	drainRouterAuditOutbox(t)
	var rows []model.AuditLog
	require.NoError(t, fixture.database.
		Where("route = ? AND event_id <> ?", "/api/option/channel_affinity_cache", model.AuditChainCheckpointEventId).
		Find(&rows).Error)
	require.Len(t, rows, 1, "a rejected root mutation leaves exactly one audit row")
	assert.Equal(t, http.StatusBadRequest, rows[0].Status)
	assert.False(t, rows[0].Success)
	assert.Equal(t, before+1, businessAuditRowCount(t, fixture))
}

func businessAuditRowCount(t *testing.T, fixture *adminChannelSurfaceFixture) int64 {
	t.Helper()
	var count int64
	require.NoError(t, fixture.database.Model(&model.AuditLog{}).
		Where("event_id <> ?", model.AuditChainCheckpointEventId).Count(&count).Error)
	return count
}

// drainRouterAuditOutbox delivers queued audit obligations before the log rows are
// asserted. The fixture shares one database for the primary and log stores.
func drainRouterAuditOutbox(t *testing.T) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	model.DrainAuditOutbox(ctx)
	require.NoError(t, ctx.Err())
}
