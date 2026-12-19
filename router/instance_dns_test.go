package router

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestInstanceDNSRoutesRequireRoot(t *testing.T) {
	engine := newSecurityAuditRouterForTest(t)
	for _, tc := range []struct{ method, path string }{
		{http.MethodGet, "/api/system-info/cloudflare"},
		{http.MethodPut, "/api/system-info/cloudflare"},
		{http.MethodPost, "/api/system-info/cloudflare/test"},
		{http.MethodPost, "/api/system-info/instances/worker-1/rotation"},
		{http.MethodGet, "/api/system-info/secret-box/status"},
	} {
		req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(`{"token":"test-only-placeholder"}`))
		req.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		engine.ServeHTTP(response, req)
		assert.Contains(t, []int{http.StatusUnauthorized, http.StatusForbidden}, response.Code, "%s %s", tc.method, tc.path)
		assert.NotContains(t, response.Body.String(), "test-only-placeholder")
	}
}

func TestInstanceHealthRejectsInvalidChallenges(t *testing.T) {
	engine := newSecurityAuditRouterForTest(t)
	for _, challenge := range []string{"", "invalid", strings.Repeat("a", 65)} {
		req := httptest.NewRequest(http.MethodGet, "/api/instance-health", nil)
		req.Header.Set("X-Instance-Challenge", challenge)
		response := httptest.NewRecorder()
		engine.ServeHTTP(response, req)
		assert.Equal(t, http.StatusBadRequest, response.Code)
		assert.Contains(t, response.Header().Get("Cache-Control"), "no-store")
		assert.NotContains(t, response.Body.String(), "boot_id")
		assert.NotContains(t, response.Body.String(), "proof")
	}
}

func TestInstanceHealthHasIndependentRateLimit(t *testing.T) {
	for _, redis := range []bool{false, true} {
		t.Run(fmt.Sprintf("redis=%t", redis), func(t *testing.T) {
			previous := common.NodeName
			t.Cleanup(func() { common.NodeName = previous })
			common.NodeName = "worker-one"
			engine := newPanelRateLimitTestEngine(t, redis, 1)
			common.NodeName = "worker-two"
			other := gin.New()
			require.NoError(t, other.SetTrustedProxies(nil))
			SetApiRouter(other)
			seq := panelRateLimitTestIPs.Add(1)
			ip := fmt.Sprintf("198.19.20.%d", seq)
			badReset := fmt.Sprintf(`{"email":"instance-health-%d@example.com","token":"wrong-reset-code"}`, seq)
			// A rejected credential spends the login bucket; an empty body is request
			// validation and never counts.
			login := func() int {
				return panelRateLimitRequest(engine, http.MethodPost, "/api/user/reset", ip, badReset).Code
			}
			assert.Equal(t, http.StatusOK, login())
			probe := func(target http.Handler) int {
				response := panelRateLimitRequest(target, http.MethodGet, "/api/instance-health", ip, "")
				assert.Contains(t, response.Header().Get("Cache-Control"), "no-store")
				return response.Code
			}
			for range 10 {
				require.Equal(t, http.StatusBadRequest, probe(engine))
			}
			assert.Equal(t, http.StatusTooManyRequests, probe(engine))
			assert.Equal(t, http.StatusBadRequest, probe(other))
			// The login bucket is independent of the instance-health bucket: the
			// earlier credential failure already exhausted it.
			assert.Equal(t, http.StatusTooManyRequests, login())
		})
	}
}
