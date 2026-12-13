package router

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestInstanceDNSRoutesRequireRoot(t *testing.T) {
	engine := newSecurityAuditRouterForTest(t)
	for _, tc := range []struct{ method, path string }{
		{http.MethodGet, "/api/system-info/cloudflare"},
		{http.MethodPut, "/api/system-info/cloudflare"},
		{http.MethodPost, "/api/system-info/cloudflare/test"},
		{http.MethodPost, "/api/system-info/instances/worker-1/rotation"},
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
