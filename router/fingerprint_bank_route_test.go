package router

import (
	"net/http"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service/authz"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// bankRootPAT builds a root user with a full-setting access token.
func bankRootPAT(t *testing.T, fixture *adminChannelSurfaceFixture, name string) string {
	t.Helper()
	root := &model.User{Username: name, Password: "password-placeholder", Role: common.RoleRootUser,
		Status: common.UserStatusEnabled, Group: "default", AffCode: name + "-aff", AuthVersion: 1}
	require.NoError(t, fixture.database.Create(root).Error)
	return createAdminSurfacePAT(t, root.Id, authz.SystemSettingRead, authz.SystemSettingWrite)
}

// The reference bank update is a root-level setting: an anonymous caller is
// rejected before the handler, an ordinary administrator is refused by the
// permission middleware, and a root credential reaches the handler.
func TestFingerprintBankRoutesRequireRootSettings(t *testing.T) {
	fixture := setupAdminChannelSurfaceFixture(t)
	require.NoError(t, fixture.database.AutoMigrate(&model.FingerprintBank{}, &model.FingerprintBankChunk{}))
	rootPAT := bankRootPAT(t, fixture, "bank-root")

	for _, route := range []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/api/option/fingerprint_bank"},
		{http.MethodGet, "/api/option/fingerprint_bank/stored"},
		{http.MethodPost, "/api/option/fingerprint_bank/check"},
		{http.MethodPost, "/api/option/fingerprint_bank/update"},
		{http.MethodPost, "/api/option/fingerprint_bank/reset"},
	} {
		anonymous := fixture.request(route.method, route.path, "", "{}")
		assert.Equal(t, http.StatusUnauthorized, anonymous.Code, route.method+" "+route.path)

		ordinary := fixture.request(route.method, route.path, fixture.ordinarySession, "{}")
		assert.Equal(t, http.StatusForbidden, ordinary.Code, route.method+" "+route.path)

		admin := fixture.request(route.method, route.path, fixture.adminSession, "{}")
		assert.Equal(t, http.StatusForbidden, admin.Code, route.method+" "+route.path)

		// A root credential passes the guard; the handler then answers with its
		// real result (the network-backed paths may fail, never with 401/403).
		rootResponse := fixture.request(route.method, route.path, rootPAT, "{}")
		assert.NotEqual(t, http.StatusUnauthorized, rootResponse.Code, route.method+" "+route.path)
		assert.NotEqual(t, http.StatusForbidden, rootResponse.Code, route.method+" "+route.path)
		assert.Contains(t, rootResponse.Header().Get("Cache-Control"), "no-store", route.path)
	}
}

// A read-only access token must not adopt a bank, and a read must not require
// the write scope.
func TestFingerprintBankRouteScopesAreNotInterchangeable(t *testing.T) {
	fixture := setupAdminChannelSurfaceFixture(t)
	require.NoError(t, fixture.database.AutoMigrate(&model.FingerprintBank{}, &model.FingerprintBankChunk{}))
	root := &model.User{Username: "bank-scope-root", Password: "password-placeholder", Role: common.RoleRootUser,
		Status: common.UserStatusEnabled, Group: "default", AffCode: "bank-scope-root-aff", AuthVersion: 1}
	require.NoError(t, fixture.database.Create(root).Error)
	readOnly := createAdminSurfacePAT(t, root.Id, authz.SystemSettingRead)

	status := fixture.request(http.MethodGet, "/api/option/fingerprint_bank", readOnly, "")
	assert.Equal(t, http.StatusOK, status.Code, status.Body.String())

	updated := fixture.request(http.MethodPost, "/api/option/fingerprint_bank/update", readOnly, "{}")
	assert.Equal(t, http.StatusForbidden, updated.Code, updated.Body.String())
}
