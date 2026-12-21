package router

import (
	"net/http"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// opsBackupRoutes is the registration contract of the root-only backup API:
// every route is registered once, carries the audit read permission, and is
// declared as a browser-session route so a personal access token never reaches
// it.
var opsBackupRoutes = []struct{ method, path string }{
	{http.MethodGet, "/api/ops-backup/"},
	{http.MethodPost, "/api/ops-backup/"},
	{http.MethodGet, "/api/ops-backup/:id"},
	{http.MethodPost, "/api/ops-backup/:id/download"},
	{http.MethodPost, "/api/ops-backup/:id/restore"},
	{http.MethodDelete, "/api/ops-backup/:id"},
	{http.MethodPost, "/api/ops-backup/cleanup"},
	{http.MethodPut, "/api/ops-backup/retention"},
}

func TestOpsBackupRoutesAreRegisteredAsSessionOnly(t *testing.T) {
	engine := newAccessTokenScopeTestEngine(t)
	registered := map[string]int{}
	for _, route := range engine.Routes() {
		registered[route.Method+" "+route.Path]++
	}
	for _, route := range opsBackupRoutes {
		key := route.method + " " + route.path
		assert.Equal(t, 1, registered[key], "%s must be registered exactly once by SetApiRouter", key)
		rule, ok := middleware.AccessTokenRouteRule(key)
		require.True(t, ok, "%s needs an access-token scope rule", key)
		assert.Equal(t, "session", rule.Kind(), "%s must stay session-only", key)
	}
}

// TestOpsBackupDownloadRejectsWrongProofBeforeArchiveAccess proves the
// download endpoint only accepts a proof bound to its own scope and archive:
// no proof, a restore proof, and a download proof for another archive id are
// all rejected as an invalid action before the archive is opened.
func TestOpsBackupDownloadRejectsWrongProofBeforeArchiveAccess(t *testing.T) {
	fixture := newCPAFixture(t)
	require.NoError(t, fixture.database.AutoMigrate(&model.OpsBackup{}))
	t.Setenv("OPS_BACKUP_DIR", t.TempDir())
	t.Setenv("OPS_BACKUP_PASSWORD", "synthetic-backup-password!")
	const id = "opsbk-0123456789abcdef0123456789abcdef"
	require.NoError(t, fixture.database.Create(&model.OpsBackup{
		Id:            id,
		FileName:      id + ".naibackup",
		Status:        model.OpsBackupStatusCompleted,
		SchemaVersion: model.OpsBackupSchemaVersion,
		DatabaseType:  service.OpsBackupDatabaseType(),
		Encrypted:     true,
		TriggeredBy:   "manual",
		RetentionDays: 30,
		StartedAt:     time.Now().Unix(),
		FinishedAt:    time.Now().Unix(),
	}).Error)
	proofFor := func(scope, backupID string) string {
		body, err := common.Marshal(service.OpsBackupArchiveContext{BackupID: backupID})
		require.NoError(t, err)
		return fixture.proof(t, service.VerificationOperation{Scope: scope, Context: body})
	}
	restoreProof := proofFor(service.VerificationScopeOpsBackupRestore, id)
	otherProof := proofFor(service.VerificationScopeOpsBackupDownload, "opsbk-ffffffffffffffffffffffffffffffff")
	for _, proof := range []string{"", restoreProof, otherProof} {
		response := fixture.request(t, http.MethodPost, "/api/ops-backup/"+id+"/download", fixture.browser, proof, nil)
		assert.Contains(t, []int{http.StatusBadRequest, http.StatusForbidden}, response.Code, "download must reject proof %q: %s", proof, response.Body.String())
	}
}
