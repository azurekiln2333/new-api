package router

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEdgeNodeRoutesRejectMissingOrInvalidTokens(t *testing.T) {
	t.Setenv("SESSION_SECRET", "edge-node-router-test-secret")
	engine := newSecurityAuditRouterForTest(t)
	for _, tc := range []struct{ method, path string }{
		{http.MethodGet, "/api/edge-node/snapshot?entity=channel"},
		{http.MethodPost, "/api/edge-node/leases"},
		{http.MethodPost, "/api/edge-node/leases/lease-1/renew"},
		{http.MethodDelete, "/api/edge-node/leases/lease-1"},
		{http.MethodPost, "/api/edge-node/usage"},
	} {
		req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(`{"records":[]}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set(common.EdgeNodeTokenHeader, "test-only-garbage-token")
		response := httptest.NewRecorder()
		engine.ServeHTTP(response, req)
		assert.Equal(t, http.StatusUnauthorized, response.Code, "%s %s", tc.method, tc.path)
		assert.Contains(t, response.Header().Get("Cache-Control"), "no-store")
		assert.NotContains(t, response.Body.String(), "test-only-garbage-token")
		var body struct {
			Code string `json:"code"`
		}
		require.NoError(t, json.Unmarshal(response.Body.Bytes(), &body))
		assert.Equal(t, "edge_token_invalid", body.Code)
	}
}

func TestEdgeNodeHandshakeRejectsInvalidInput(t *testing.T) {
	t.Setenv("SESSION_SECRET", "edge-node-router-test-secret")
	engine := newSecurityAuditRouterForTest(t)
	for _, body := range []string{`{}`, `{"node_name":"edge-a","challenge":"bad","proof":"bad","issued_at":1}`, `not-json`} {
		req := httptest.NewRequest(http.MethodPost, "/api/edge-node/handshake", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		engine.ServeHTTP(response, req)
		assert.Contains(t, []int{http.StatusBadRequest, http.StatusUnauthorized}, response.Code, body)
		assert.Contains(t, response.Header().Get("Cache-Control"), "no-store")
	}
}

func TestEdgeNodeAdminDisableRouteRequiresRoot(t *testing.T) {
	engine := newSecurityAuditRouterForTest(t)
	req := httptest.NewRequest(http.MethodPost, "/api/system-info/instances/edge-a/edge-disable", strings.NewReader(`{"disabled":true}`))
	req.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	engine.ServeHTTP(response, req)
	assert.Contains(t, []int{http.StatusUnauthorized, http.StatusForbidden}, response.Code)
}
