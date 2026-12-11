package router

import (
	"bytes"
	"context"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/authz"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	sqlmysql "github.com/go-sql-driver/mysql"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

type cpaTestLogs struct {
	mutex sync.Mutex
	bytes.Buffer
}

func (logs *cpaTestLogs) Write(value []byte) (int, error) {
	logs.mutex.Lock()
	defer logs.mutex.Unlock()
	return logs.Buffer.Write(value)
}

func (logs *cpaTestLogs) String() string {
	logs.mutex.Lock()
	defer logs.mutex.Unlock()
	return logs.Buffer.String()
}

type cpaFixture struct {
	database *gorm.DB
	peer     *gorm.DB
	engine   *gin.Engine
	root     *model.User
	identity service.AuthIdentity
	browser  string
	logs     *cpaTestLogs
}

// Each configured engine gets a separate disposable database, including fixed
// TableName authentication/audit models. A configured DSN failure is fatal.
func newCPAFixture(t *testing.T) *cpaFixture {
	t.Helper()
	gin.SetMode(gin.TestMode)
	require.NoError(t, i18n.Init())
	t.Setenv("CRYPTO_SECRET", "synthetic-cpa-storage-master-key")
	t.Setenv("SESSION_SECRET", "synthetic-cpa-session-signing-key")
	previousDB, previousLogDB := model.DB, model.LOG_DB
	previousMain, previousLog := common.MainDatabaseType(), common.LogDatabaseType()
	previousRedis, previousMaster := common.RedisEnabled, common.IsMasterNode
	previousGlobal, previousCritical := common.GlobalApiRateLimitEnable, common.CriticalRateLimitEnable
	previousPassword, previousEncryption := common.PasswordLoginEnabled, common.PasswordLoginEncryptionEnabled
	previousSecret := common.SessionSecret
	common.OptionMapRWMutex.Lock()
	previousOptions := common.OptionMap
	common.OptionMap = map[string]string{}
	common.OptionMapRWMutex.Unlock()
	common.RedisEnabled, common.IsMasterNode = false, true
	common.GlobalApiRateLimitEnable, common.CriticalRateLimitEnable = false, false
	common.PasswordLoginEnabled, common.PasswordLoginEncryptionEnabled = true, false
	common.SessionSecret = "synthetic-cpa-session-signing-key"
	t.Cleanup(func() {
		model.DB, model.LOG_DB = previousDB, previousLogDB
		common.SetDatabaseTypes(previousMain, previousLog)
		common.RedisEnabled, common.IsMasterNode = previousRedis, previousMaster
		common.GlobalApiRateLimitEnable, common.CriticalRateLimitEnable = previousGlobal, previousCritical
		common.PasswordLoginEnabled, common.PasswordLoginEncryptionEnabled = previousPassword, previousEncryption
		common.SessionSecret = previousSecret
		common.OptionMapRWMutex.Lock()
		common.OptionMap = previousOptions
		common.OptionMapRWMutex.Unlock()
	})
	dialect := os.Getenv("TEST_CPA_DIALECT")
	if dialect == "" {
		dialect = "sqlite"
	}
	dsn := filepath.Join(t.TempDir(), "cpa.db") + "?_pragma=busy_timeout(30000)&_pragma=journal_mode(WAL)"
	var driver gorm.Dialector
	switch dialect {
	case "sqlite":
		// Intentionally deferred: production must acquire a writer before reads.
		driver = sqlite.Open(dsn)
	case "mysql", "postgres":
		dsn = os.Getenv("TEST_" + strings.ToUpper(dialect) + "_DSN")
		require.NotEmpty(t, dsn, "the selected real database is required")
		name := fmt.Sprintf("newapi_cpa_%d", time.Now().UnixNano())
		var adminDriver gorm.Dialector
		if dialect == "mysql" {
			config, err := sqlmysql.ParseDSN(dsn)
			require.NoError(t, err)
			require.Equal(t, "tcp", config.Net)
			host, _, err := net.SplitHostPort(config.Addr)
			require.NoError(t, err)
			require.True(t, net.ParseIP(host).IsLoopback())
			adminDriver = mysql.Open(dsn)
			config.DBName = name
			dsn = config.FormatDSN()
			driver = mysql.Open(dsn)
		} else {
			parsed, err := url.Parse(dsn)
			require.NoError(t, err)
			require.True(t, net.ParseIP(parsed.Hostname()).IsLoopback())
			adminDriver = postgres.Open(dsn)
			parsed.Path = "/" + name
			dsn = parsed.String()
			driver = postgres.Open(dsn)
		}
		admin, err := gorm.Open(adminDriver, &gorm.Config{Logger: logger.Discard})
		require.NoError(t, err)
		statement := "CREATE DATABASE " + name
		if dialect == "mysql" {
			statement += " CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci"
		}
		require.NoError(t, admin.Exec(statement).Error)
		pool, err := admin.DB()
		require.NoError(t, err)
		require.NoError(t, pool.Close())
	default:
		t.Fatalf("unsupported CPA test engine %q", dialect)
	}
	database, err := gorm.Open(driver, &gorm.Config{Logger: logger.Discard})
	require.NoError(t, err)
	peer, err := gorm.Open(driver, &gorm.Config{Logger: logger.Discard})
	require.NoError(t, err)
	for _, connection := range []*gorm.DB{database, peer} {
		pool, err := connection.DB()
		require.NoError(t, err)
		pool.SetMaxOpenConns(4)
		t.Cleanup(func() { assert.NoError(t, pool.Close()) })
	}
	common.SetDatabaseTypes(common.DatabaseType(dialect), common.DatabaseType(dialect))
	model.DB, model.LOG_DB = database, database
	require.NoError(t, database.AutoMigrate(&model.Option{}, &model.User{}, &model.UserSession{}, &model.UserAccessToken{},
		&model.AuthFlow{}, &model.TwoFA{}, &model.TwoFABackupCode{}, &model.PasskeyCredential{}, &model.UserOAuthBinding{},
		&model.AuditLog{}, &model.AuditEventOutbox{}, &model.SystemTask{}, &model.SystemTaskLock{}))
	require.NoError(t, model.EnsureLegacyAccessTokenRetireAt(time.Now().Unix()))
	var version string
	versionSQL := "SELECT version()"
	if dialect == "sqlite" {
		versionSQL = "SELECT sqlite_version()"
	}
	require.NoError(t, database.Raw(versionSQL).Scan(&version).Error)
	t.Logf("CPA engine=%s version=%s", dialect, version)
	password, err := common.Password2Hash("synthetic-cpa-root-password!")
	require.NoError(t, err)
	root := &model.User{Username: "cpa-root", Password: password, Role: common.RoleRootUser,
		Status: common.UserStatusEnabled, Group: "default", AuthVersion: 1, AffCode: "cpa-root"}
	require.NoError(t, database.Create(root).Error)
	bundle, err := service.CreateLoginSession(root.Id, "password", "127.0.0.1", "cpa-fixture")
	require.NoError(t, err)
	identity, err := service.ParseAccessToken(bundle.AccessToken)
	require.NoError(t, err)
	logs := &cpaTestLogs{}
	database.Logger = logger.New(log.New(logs, "", 0), logger.Config{LogLevel: logger.Info, ParameterizedQueries: false})
	engine := gin.New()
	require.NoError(t, engine.SetTrustedProxies(nil))
	SetApiRouter(engine)
	return &cpaFixture{database: database, peer: peer, engine: engine, root: root, identity: identity, browser: bundle.AccessToken, logs: logs}
}

func (fixture *cpaFixture) request(t *testing.T, method, path, credential, proof string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var encoded []byte
	if body != nil {
		var err error
		encoded, err = common.Marshal(body)
		require.NoError(t, err)
	}
	request := httptest.NewRequestWithContext(t.Context(), method, path, bytes.NewReader(encoded))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Origin", "http://example.com")
	if credential != "" {
		request.Header.Set("Authorization", "Bearer "+credential)
	}
	if proof != "" {
		request.Header.Set("X-Security-Proof", proof)
	}
	response := httptest.NewRecorder()
	fixture.engine.ServeHTTP(response, request)
	return response
}

func (fixture *cpaFixture) proof(t *testing.T, operation service.VerificationOperation) string {
	t.Helper()
	binding, err := service.BindVerificationOperation(operation)
	require.NoError(t, err)
	proof, _, err := service.IssueSecurityProof(fixture.identity, service.VerificationMethodPassword, binding)
	require.NoError(t, err)
	return proof
}

func (fixture *cpaFixture) settingsProof(t *testing.T, input model.CPASettingsUpdate) string {
	t.Helper()
	action := "keep"
	if input.ManagementKey != "" {
		action = "replace"
	}
	if input.ClearKey {
		action = "clear"
	}
	context, err := common.Marshal(service.CPASettingsContext{BaseURL: input.BaseURL, Revision: input.Revision, KeyAction: action})
	require.NoError(t, err)
	return fixture.proof(t, service.VerificationOperation{Scope: service.VerificationScopeCPASettings, Context: context})
}

func TestCPASettingsSecretStorageAndOrdinaryOptionsIsolation(t *testing.T) {
	fixture := newCPAFixture(t)
	const syntheticKey = "synthetic-cpa-management-key-not-for-production"
	input := model.CPASettingsUpdate{BaseURL: "https://cpa.example.test", ManagementKey: syntheticKey}
	proof := fixture.settingsProof(t, input)
	response := fixture.request(t, http.MethodPut, "/api/cpa/settings", fixture.browser, proof, input)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	var result struct {
		Success bool              `json:"success"`
		Data    model.CPASettings `json:"data"`
	}
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
	require.True(t, result.Success, response.Body.String())
	assert.Equal(t, input.BaseURL, result.Data.BaseURL)
	assert.True(t, result.Data.KeyConfigured)
	require.NotEmpty(t, result.Data.Revision)
	assert.Zero(t, result.Data.AuthFailedAt)
	assert.NotContains(t, response.Body.String(), syntheticKey)
	assert.Contains(t, response.Header().Get("Cache-Control"), "no-store")
	var stored model.Option
	require.NoError(t, fixture.database.Session(&gorm.Session{Logger: logger.Discard}).Where(&model.Option{Key: "cpa.management_key"}).Take(&stored).Error)
	require.True(t, strings.HasPrefix(stored.Value, "v1:"))
	opened, err := common.OpenSecret(stored.Value, "options/cpa.management_key")
	require.NoError(t, err)
	assert.Equal(t, syntheticKey, string(opened))
	clear(opened)
	_, err = common.OpenSecret(stored.Value, "options/cpa.base_url")
	assert.ErrorIs(t, err, common.ErrSecretBoxInvalid)

	for range 2 {
		require.NoError(t, model.LoadOptionsFromDatabase())
		common.OptionMapRWMutex.RLock()
		for key, value := range common.OptionMap {
			assert.False(t, model.IsCPAOption(key), "CPA state must never be published in OptionMap")
			assert.NotContains(t, value, syntheticKey)
			assert.NotEqual(t, stored.Value, value)
		}
		common.OptionMapRWMutex.RUnlock()
		response = fixture.request(t, http.MethodGet, "/api/cpa/settings", fixture.browser, "", nil)
		assert.NotContains(t, response.Body.String(), syntheticKey)
		assert.NotContains(t, response.Body.String(), stored.Value)
		require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
		assert.True(t, result.Data.KeyConfigured)
	}
	// A legacy process map entry is not an API disclosure path either.
	common.OptionMapRWMutex.Lock()
	common.OptionMap["cpa.management_key"] = syntheticKey
	common.OptionMap["CPA.dispatch_state"] = stored.Value
	common.OptionMapRWMutex.Unlock()
	response = fixture.request(t, http.MethodGet, "/api/option/", fixture.browser, "", nil)
	assert.NotContains(t, response.Body.String(), syntheticKey)
	assert.NotContains(t, response.Body.String(), stored.Value)
	assert.Contains(t, response.Body.String(), `"key":"cpa.management_key_configured","value":"true"`)

	for _, key := range []string{"cpa.base_url", "cpa.management_key", "cpa.auth_failed_at", "cpa.dispatch_state", "cpa.management_key_configured", "CPA.management_key", " cpa.management_key ", "ćpá.management_key"} {
		for _, batch := range []bool{false, true} {
			path := "/api/option/"
			var body any = controller.OptionUpdateRequest{Key: key, Value: "synthetic-rejected-draft"}
			if batch {
				path = "/api/option/batch"
				body = map[string]any{"options": []controller.OptionUpdateRequest{{Key: "TestCPAMustNotCommit", Value: "draft"}, {Key: key, Value: "synthetic-rejected-draft"}}}
			}
			response = fixture.request(t, http.MethodPut, path, fixture.browser, "", body)
			assert.Contains(t, response.Body.String(), `"success":false`, key)
			assert.NotContains(t, response.Body.String(), "synthetic-rejected-draft")
		}
		assert.Error(t, model.UpdateOption(key, "synthetic-rejected-draft"))
		assert.Error(t, model.UpdateOptionsBulk(map[string]string{key: "synthetic-rejected-draft", "TestCPAMustNotCommit": "draft"}))
	}
	var count int64
	require.NoError(t, fixture.database.Model(&model.Option{}).Where(&model.Option{Key: "TestCPAMustNotCommit"}).Count(&count).Error)
	assert.Zero(t, count)
	assert.NotContains(t, fixture.logs.String(), syntheticKey)
	assert.NotContains(t, fixture.logs.String(), stored.Value)
	assert.NotContains(t, fixture.logs.String(), "synthetic-rejected-draft")

	input.ManagementKey, input.Revision = "", result.Data.Revision
	response = fixture.request(t, http.MethodPut, "/api/cpa/settings", fixture.browser, fixture.settingsProof(t, input), input)
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
	require.True(t, result.Success, response.Body.String())
	assert.True(t, result.Data.KeyConfigured, "blank keeps the key")
	var retained model.Option
	require.NoError(t, fixture.database.Session(&gorm.Session{Logger: logger.Discard}).Where(&model.Option{Key: stored.Key}).Take(&retained).Error)
	assert.Equal(t, stored.Value, retained.Value, "blank is not a re-encryption or circuit reset")
	input.ClearKey, input.Revision = true, result.Data.Revision
	response = fixture.request(t, http.MethodPut, "/api/cpa/settings", fixture.browser, fixture.settingsProof(t, input), input)
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
	require.True(t, result.Success, response.Body.String())
	assert.False(t, result.Data.KeyConfigured)
	retained = model.Option{}
	require.NoError(t, fixture.database.Where(&model.Option{Key: stored.Key}).Take(&retained).Error)
	assert.Empty(t, retained.Value)
	var events []model.AuditEventOutbox
	require.NoError(t, fixture.database.Find(&events).Error)
	encodedEvents, err := common.Marshal(events)
	require.NoError(t, err)
	for _, secret := range []string{syntheticKey, stored.Value, proof} {
		assert.NotContains(t, string(encodedEvents), secret)
	}
	assert.NotContains(t, fixture.logs.String(), syntheticKey)
	assert.NotContains(t, fixture.logs.String(), stored.Value)
}

func TestCPASettingsRequireRootBrowserAndScopedSingleUseProof(t *testing.T) {
	fixture := newCPAFixture(t)
	admin := &model.User{Username: "cpa-admin", Role: common.RoleAdminUser, Status: common.UserStatusEnabled,
		Group: "default", AuthVersion: 1, AffCode: "cpa-admin"}
	require.NoError(t, fixture.database.Create(admin).Error)
	bundle, err := service.CreateLoginSession(admin.Id, "password", "127.0.0.1", "cpa-admin")
	require.NoError(t, err)
	rootPAT := createAdminSurfacePAT(t, fixture.root.Id, authz.Permission{Resource: "option", Action: authz.ActionRead}, authz.Permission{Resource: "option", Action: authz.ActionWrite})
	const legacy = "synthetic-cpa-legacy-root"
	require.NoError(t, fixture.database.Session(&gorm.Session{Logger: logger.Discard}).Model(fixture.root).Update("access_token", legacy).Error)
	input := model.CPASettingsUpdate{BaseURL: "https://cpa.example.test", ManagementKey: "synthetic-cpa-proof-key"}
	proof := fixture.settingsProof(t, input)
	for _, test := range []struct {
		credential string
		status     int
	}{
		{"", http.StatusUnauthorized}, {bundle.AccessToken, http.StatusForbidden},
		{rootPAT, http.StatusForbidden}, {legacy, http.StatusForbidden},
	} {
		for _, method := range []string{http.MethodGet, http.MethodPut} {
			response := fixture.request(t, method, "/api/cpa/settings", test.credential, proof, input)
			assert.Equal(t, test.status, response.Code, response.Body.String())
			assert.NotContains(t, response.Body.String(), input.ManagementKey)
			assert.Contains(t, response.Header().Get("Cache-Control"), "no-store")
		}
	}
	response := fixture.request(t, http.MethodPut, "/api/cpa/settings", fixture.browser, "", input)
	assert.Equal(t, http.StatusForbidden, response.Code)
	assert.Contains(t, response.Body.String(), "SECURITY_PROOF_REQUIRED")
	wrong := input
	wrong.BaseURL = "https://different.example.test"
	response = fixture.request(t, http.MethodPut, "/api/cpa/settings", fixture.browser, proof, wrong)
	assert.Contains(t, response.Body.String(), "SECURITY_PROOF_CONTEXT_MISMATCH")
	response = fixture.request(t, http.MethodPut, "/api/cpa/settings", fixture.browser, proof, input)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	assert.Contains(t, response.Body.String(), `"success":true`)
	response = fixture.request(t, http.MethodPut, "/api/cpa/settings", fixture.browser, proof, input)
	assert.Contains(t, response.Body.String(), "SECURITY_PROOF_CONSUMED")
	response = fixture.request(t, http.MethodGet, "/api/verify/methods?scope=cpa.settings.update", rootPAT, "", nil)
	assert.Equal(t, http.StatusForbidden, response.Code)
	assert.NotContains(t, response.Body.String(), "proof_token")
}

func TestCPASettingsValidationAndAtomicAuditFailure(t *testing.T) {
	fixture := newCPAFixture(t)
	for _, address := range []string{"http://cpa.example.test", "file:///etc/passwd", "https://user:password@cpa.example.test", "https://cpa.example.test?key=synthetic", "https://cpa.example.test#fragment", "https://cpa.example.test/%0a", "https://cpa.example.test/../other"} {
		response := fixture.request(t, http.MethodPut, "/api/cpa/settings", fixture.browser, "", model.CPASettingsUpdate{BaseURL: address, ManagementKey: "synthetic-invalid-draft"})
		assert.Equal(t, http.StatusBadRequest, response.Code, address)
		assert.NotContains(t, response.Body.String(), "synthetic-invalid-draft")
		assert.NotContains(t, response.Body.String(), "password@")
	}
	input := model.CPASettingsUpdate{BaseURL: "https://cpa.example.test", ManagementKey: "synthetic-atomic-key"}
	proof := fixture.settingsProof(t, input)
	const callback = "cpa:reject-audit"
	require.NoError(t, fixture.database.Callback().Create().Before("gorm:create").Register(callback, func(tx *gorm.DB) {
		if tx.Statement.Table == "audit_event_outbox" {
			_ = tx.AddError(fmt.Errorf("synthetic-atomic-key private database details"))
		}
	}))
	response := fixture.request(t, http.MethodPut, "/api/cpa/settings", fixture.browser, proof, input)
	require.NoError(t, fixture.database.Callback().Create().Remove(callback))
	assert.Equal(t, http.StatusInternalServerError, response.Code)
	assert.NotContains(t, response.Body.String(), input.ManagementKey)
	assert.NotContains(t, fixture.logs.String(), input.ManagementKey)
	var count int64
	require.NoError(t, fixture.database.Model(&model.Option{}).Where(map[string]any{"key": []string{"cpa.base_url", "cpa.management_key", "cpa.dispatch_state"}}).Count(&count).Error)
	assert.Zero(t, count, "settings and their audit roll back together")
	response = fixture.request(t, http.MethodPut, "/api/cpa/settings", fixture.browser, proof, input)
	assert.Contains(t, response.Body.String(), "SECURITY_PROOF_CONSUMED", "business failure never restores proof")
	t.Setenv("CRYPTO_SECRET", "")
	t.Setenv("SESSION_SECRET", "")
	response = fixture.request(t, http.MethodPut, "/api/cpa/settings", fixture.browser, fixture.settingsProof(t, input), input)
	assert.Equal(t, http.StatusServiceUnavailable, response.Code)
	assert.NotContains(t, response.Body.String(), input.ManagementKey)
}

func TestCPARequestGateUsesDatabaseAndKeepsUncertainOutcomesClosed(t *testing.T) {
	fixture := newCPAFixture(t)
	input := model.CPASettingsUpdate{BaseURL: "https://cpa.example.test", ManagementKey: "synthetic-cpa-gate-key"}
	response := fixture.request(t, http.MethodPut, "/api/cpa/settings", fixture.browser, fixture.settingsProof(t, input), input)
	require.Contains(t, response.Body.String(), `"success":true`)
	settings, err := model.GetCPASettings(t.Context())
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	lease, err := model.AcquireCPARequest(ctx, settings.Revision, false)
	require.NoError(t, err)
	assert.Equal(t, settings.BaseURL, lease.BaseURL)
	_, err = model.AcquireCPARequest(ctx, settings.Revision, false, fixture.peer)
	assert.ErrorIs(t, err, model.ErrCPABusy, "another node cannot dispatch behind an unresolved request")
	require.NoError(t, model.FinishCPARequest(ctx, lease, true, false))
	_, err = model.AcquireCPARequest(ctx, settings.Revision, false, fixture.peer)
	assert.ErrorIs(t, err, model.ErrCPAAuthFailed, "the peer reads the committed rejection without OptionMap sync")
	settings, err = model.GetCPASettings(ctx, fixture.peer)
	require.NoError(t, err)
	assert.Positive(t, settings.AuthFailedAt)
	for _, key := range []string{"", input.ManagementKey} {
		input.ManagementKey, input.Revision = key, settings.Revision
		response = fixture.request(t, http.MethodPut, "/api/cpa/settings", fixture.browser, fixture.settingsProof(t, input), input)
		require.Contains(t, response.Body.String(), `"success":true`)
		_, err = model.AcquireCPARequest(ctx, settings.Revision, false, fixture.peer)
		assert.ErrorIs(t, err, model.ErrCPAAuthFailed, "blank and identical saves never reset a rejected credential")
	}
	probe, err := model.AcquireCPARequest(ctx, settings.Revision, true, fixture.peer)
	require.NoError(t, err)
	_, err = model.AcquireCPARequest(ctx, settings.Revision, false)
	assert.ErrorIs(t, err, model.ErrCPAAuthFailed, "Test does not clear the rejection while the probe is pending")
	require.NoError(t, model.FinishCPARequest(ctx, probe, false, false, fixture.peer))
	_, err = model.AcquireCPARequest(ctx, settings.Revision, false)
	assert.ErrorIs(t, err, model.ErrCPAAuthFailed, "a network/protocol failure does not reopen the circuit")
	_, err = model.AcquireCPARequest(ctx, settings.Revision, true)
	assert.ErrorIs(t, err, model.ErrCPABusy, "manual probes have a durable cooldown across nodes")

	input.ManagementKey, input.Revision = "synthetic-cpa-new-gate-key", settings.Revision
	response = fixture.request(t, http.MethodPut, "/api/cpa/settings", fixture.browser, fixture.settingsProof(t, input), input)
	require.Contains(t, response.Body.String(), `"success":true`)
	current, err := model.GetCPASettings(ctx)
	require.NoError(t, err)
	assert.NotEqual(t, settings.Revision, current.Revision)
	assert.Zero(t, current.AuthFailedAt)
	_, err = model.AcquireCPARequest(ctx, settings.Revision, false)
	assert.ErrorIs(t, err, model.ErrCPASettingsChanged, "an old cached configuration never authorizes a send")
	require.NoError(t, model.FinishCPARequest(ctx, lease, true, false), "late old-key rejection cannot poison the replacement")
	lease, err = model.AcquireCPARequest(ctx, current.Revision, false)
	require.NoError(t, err)
	// Simulate process death after dispatch, then expiry, without sleeping.
	// Persisted lease state is a public cross-node safety contract.
	var stateOption model.Option
	require.NoError(t, fixture.database.Where(&model.Option{Key: "cpa.dispatch_state"}).Take(&stateOption).Error)
	var state map[string]any
	require.NoError(t, common.UnmarshalJsonStr(stateOption.Value, &state))
	state["lease_until"] = time.Now().Add(-time.Minute).UnixMilli()
	stateJSON, err := common.Marshal(state)
	require.NoError(t, err)
	require.NoError(t, fixture.database.Model(&model.Option{}).Where(&model.Option{Key: stateOption.Key}).Update("value", string(stateJSON)).Error)
	_, err = model.AcquireCPARequest(ctx, current.Revision, false, fixture.peer)
	assert.ErrorIs(t, err, model.ErrCPAUncertain, "expiry is not evidence that an auth failure was persisted")
	probe, err = model.AcquireCPARequest(ctx, current.Revision, true, fixture.peer)
	require.NoError(t, err)
	require.NoError(t, model.FinishCPARequest(ctx, probe, false, true, fixture.peer))
	lease, err = model.AcquireCPARequest(ctx, current.Revision, false)
	require.NoError(t, err)
	require.NoError(t, model.FinishCPARequest(ctx, lease, false, true))
	settings, err = model.GetCPASettings(ctx, fixture.peer)
	require.NoError(t, err)
	assert.Zero(t, settings.AuthFailedAt)
}
