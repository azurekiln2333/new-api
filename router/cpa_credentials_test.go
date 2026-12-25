package router

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"io"
	"log"
	"mime"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/internal/testutil"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/authz"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/go-redis/redis/v8"
	sqlmysql "github.com/go-sql-driver/mysql"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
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
	appLogs  *cpaTestLogs
	client   *service.CPAClient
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
	previousCPAClient := service.DefaultCPAClient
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
		service.DefaultCPAClient = previousCPAClient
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
	var adminDriver gorm.Dialector
	databaseName := ""
	switch dialect {
	case "sqlite":
		// Intentionally deferred: production must acquire a writer before reads.
		driver = sqlite.Open(dsn)
	case "mysql", "postgres":
		dsn = os.Getenv("TEST_" + strings.ToUpper(dialect) + "_DSN")
		require.NotEmpty(t, dsn, "the selected real database is required")
		databaseName = fmt.Sprintf("newapi_cpa_%d", time.Now().UnixNano())
		if dialect == "mysql" {
			config, err := sqlmysql.ParseDSN(dsn)
			require.NoError(t, err)
			require.Equal(t, "tcp", config.Net)
			host, _, err := net.SplitHostPort(config.Addr)
			require.NoError(t, err)
			require.True(t, net.ParseIP(host).IsLoopback())
			adminDriver = mysql.Open(dsn)
			config.DBName = databaseName
			dsn = config.FormatDSN()
			driver = mysql.Open(dsn)
		} else {
			parsed, err := url.Parse(dsn)
			require.NoError(t, err)
			require.True(t, net.ParseIP(parsed.Hostname()).IsLoopback())
			adminDriver = postgres.Open(dsn)
			parsed.Path = "/" + databaseName
			dsn = parsed.String()
			driver = postgres.Open(dsn)
		}
		admin, err := gorm.Open(adminDriver, &gorm.Config{Logger: logger.Discard})
		require.NoError(t, err)
		statement := "CREATE DATABASE " + databaseName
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
	databasePools := make([]*sql.DB, 0, 2)
	for _, connection := range []*gorm.DB{database, peer} {
		pool, err := connection.DB()
		require.NoError(t, err)
		pool.SetMaxOpenConns(4)
		databasePools = append(databasePools, pool)
	}
	t.Cleanup(func() {
		for _, pool := range databasePools {
			assert.NoError(t, pool.Close())
		}
		if databaseName == "" {
			return
		}
		admin, err := gorm.Open(adminDriver, &gorm.Config{Logger: logger.Discard})
		if err != nil {
			t.Errorf("reopen CPA integration database admin connection: %v", err)
			return
		}
		dropErr := admin.Exec("DROP DATABASE " + databaseName).Error
		assert.NoError(t, dropErr)
		adminPool, err := admin.DB()
		if err == nil {
			assert.NoError(t, adminPool.Close())
		}
	})
	common.SetDatabaseTypes(common.DatabaseType(dialect), common.DatabaseType(dialect))
	model.DB, model.LOG_DB = database, database
	require.NoError(t, database.AutoMigrate(&model.Option{}, &model.User{}, &model.UserSession{}, &model.SessionSigningKeyEpoch{}, &model.UserAccessToken{}, &model.Account{}, &model.Proxy{}, &model.CPAAccountMetadata{}, &model.CPASource{}, &model.CPACredentialUsageSnapshot{},
		&model.AuthFlow{}, &model.TwoFA{}, &model.TwoFABackupCode{}, &model.PasskeyCredential{}, &model.UserOAuthBinding{},
		&model.AuditLog{}, &model.AuditEventOutbox{}, &model.SystemTask{}, &model.SystemTaskLock{}))
	testutil.PrepareSessionSigningKey(t, database)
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
	common.LogWriterMu.Lock()
	previousWriter, previousErrorWriter := gin.DefaultWriter, gin.DefaultErrorWriter
	appLogs := &cpaTestLogs{}
	gin.DefaultWriter, gin.DefaultErrorWriter = appLogs, appLogs
	common.LogWriterMu.Unlock()
	t.Cleanup(func() {
		common.LogWriterMu.Lock()
		gin.DefaultWriter, gin.DefaultErrorWriter = previousWriter, previousErrorWriter
		common.LogWriterMu.Unlock()
	})
	client := &service.CPAClient{Database: database}
	service.DefaultCPAClient = client
	engine := gin.New()
	require.NoError(t, engine.SetTrustedProxies(nil))
	SetApiRouter(engine)
	return &cpaFixture{database: database, peer: peer, engine: engine, root: root, identity: identity, browser: bundle.AccessToken, logs: logs, appLogs: appLogs, client: client}
}

func (fixture *cpaFixture) request(t *testing.T, method, path, credential, proof string, body any) *httptest.ResponseRecorder {
	t.Helper()
	return fixture.requestWithContext(t, t.Context(), method, path, credential, proof, body)
}

func (fixture *cpaFixture) requestWithContext(t *testing.T, ctx context.Context, method, path, credential, proof string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var encoded []byte
	if body != nil {
		var err error
		encoded, err = common.Marshal(body)
		require.NoError(t, err)
	}
	request := httptest.NewRequestWithContext(ctx, method, path, bytes.NewReader(encoded))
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
	methods := fixture.request(t, http.MethodGet, "/api/verify/methods?scope="+operation.Scope, fixture.browser, "", nil)
	require.Equal(t, http.StatusOK, methods.Code, methods.Body.String())
	var available struct {
		Success bool `json:"success"`
		Data    struct {
			Scope   string                             `json:"scope"`
			Methods []service.VerificationMethodOption `json:"methods"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(methods.Body.Bytes(), &available))
	require.True(t, available.Success, methods.Body.String())
	require.Equal(t, operation.Scope, available.Data.Scope)
	input := service.VerificationInput{Scope: operation.Scope, Context: operation.Context}
	if len(available.Data.Methods) == 1 && available.Data.Methods[0].Method == service.VerificationMethodSession {
		require.True(t, available.Data.Methods[0].Available)
		input.Method = service.VerificationMethodSession
	} else {
		require.Contains(t, available.Data.Methods, service.VerificationMethodOption{Method: service.VerificationMethodPassword, Available: true})
		input.Method = service.VerificationMethodPassword
		input.Password = "synthetic-cpa-root-password!"
	}
	response := fixture.request(t, http.MethodPost, "/api/verify", fixture.browser, "", input)
	var result struct {
		Success bool                  `json:"success"`
		Data    service.SecurityProof `json:"data"`
	}
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
	require.True(t, result.Success, response.Body.String())
	require.NotEmpty(t, result.Data.ProofToken)
	return result.Data.ProofToken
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

func saveCPASettings(t *testing.T, fixture *cpaFixture, baseURL, managementKey string) model.CPASettings {
	t.Helper()
	current, err := model.GetCPASettings(t.Context())
	require.NoError(t, err)
	input := model.CPASettingsUpdate{BaseURL: baseURL, ManagementKey: managementKey, Revision: current.Revision}
	response := fixture.request(t, http.MethodPut, "/api/cpa/settings", fixture.browser, fixture.settingsProof(t, input), input)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	var result struct {
		Success bool              `json:"success"`
		Data    model.CPASettings `json:"data"`
	}
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
	require.True(t, result.Success, response.Body.String())
	return result.Data
}

func TestR90RoutineWritesDoNotSpendCriticalBuckets(t *testing.T) {
	for _, redisEnabled := range []bool{false, true} {
		t.Run(fmt.Sprintf("redis=%t", redisEnabled), func(t *testing.T) {
			fixture := newCPAFixture(t)
			previousRDB := common.RDB
			previousNum, previousDuration := common.CriticalRateLimitNum, common.CriticalRateLimitDuration
			t.Cleanup(func() {
				common.RDB = previousRDB
				common.CriticalRateLimitNum, common.CriticalRateLimitDuration = previousNum, previousDuration
			})
			common.CriticalRateLimitEnable, common.CriticalRateLimitNum, common.CriticalRateLimitDuration = true, 1, 71
			common.RedisEnabled = redisEnabled
			if redisEnabled {
				server := miniredis.RunT(t)
				client := redis.NewClient(&redis.Options{Addr: server.Addr()})
				common.RDB = client
				t.Cleanup(func() { assert.NoError(t, client.Close()) })
			}
			fixture.engine = gin.New()
			require.NoError(t, fixture.engine.SetTrustedProxies(nil))
			SetApiRouter(fixture.engine)
			ip := fmt.Sprintf("198.19.6.%d", panelRateLimitTestIPs.Add(1))
			// Spend the entire panel allowance first. Routine requests must still
			// reach their existing validation instead of an unrelated 429.
			panelRateLimitRequest(fixture.engine, http.MethodGet, "/api/ratio_config", ip, "")
			require.Equal(t, http.StatusTooManyRequests, panelRateLimitRequest(fixture.engine, http.MethodGet, "/api/ratio_config", ip, "").Code)
			created := accountOAuthRateLimitRequest(fixture.engine, http.MethodPost, "/api/account/", ip, fixture.browser,
				`{"name":"R90 account","platform":"anthropic","type":"oauth","credentials":{"access_token":"synthetic-r90-account-token"}}`)
			require.Equal(t, http.StatusOK, created.Code, created.Body.String())
			var account struct {
				Data struct {
					ID int `json:"id"`
				} `json:"data"`
			}
			require.NoError(t, common.Unmarshal(created.Body.Bytes(), &account))
			require.Positive(t, account.Data.ID, created.Body.String())
			for attempt := range 30 {
				response := accountOAuthRateLimitRequest(fixture.engine, http.MethodPut, fmt.Sprintf("/api/account/%d", account.Data.ID), ip, fixture.browser, fmt.Sprintf(`{"notes":"save %d"}`, attempt))
				require.Equal(t, http.StatusOK, response.Code, response.Body.String())
				require.Contains(t, response.Body.String(), `"success":true`)
			}
			for _, route := range []struct{ method, path string }{
				{http.MethodPost, "/api/account/"}, {http.MethodPut, "/api/account/1"},
				{http.MethodPost, "/api/account/import"}, {http.MethodPost, "/api/account/import/credentials"},
				{http.MethodPost, "/api/account/batch/clear-error"}, {http.MethodPost, "/api/account/batch/update-credentials"},
				{http.MethodPost, "/api/account/batch/refresh-usage"}, {http.MethodPost, "/api/account/batch/update"}, {http.MethodPost, "/api/account/1/usage"}, {http.MethodPost, "/api/account/1/test"},
				{http.MethodPut, "/api/cpa/settings"}, {http.MethodPost, "/api/cpa/test"},
				{http.MethodPost, "/api/cpa/credentials/import"}, {http.MethodPost, "/api/cpa/credentials/row/usage"},
				{http.MethodPost, "/api/cpa/sources"}, {http.MethodPut, "/api/cpa/sources/1"},
				{http.MethodPost, "/api/cpa/sources/test"}, {http.MethodPost, "/api/cpa/sources/1/credentials/row/usage"},
				{http.MethodPatch, "/api/cpa/sources/1/credentials/status"},
				{http.MethodPost, "/api/verify"},
				{http.MethodPost, "/api/user/passkey/verify/begin"}, {http.MethodPost, "/api/user/passkey/verify/finish"},
			} {
				for range 3 {
					response := accountOAuthRateLimitRequest(fixture.engine, route.method, route.path, ip, fixture.browser, `{`)
					require.NotEqual(t, http.StatusTooManyRequests, response.Code, route.path+": "+response.Body.String())
					require.Contains(t, []int{http.StatusOK, http.StatusBadRequest, http.StatusNotFound, http.StatusServiceUnavailable}, response.Code, route.path+": "+response.Body.String())
				}
			}
			// Console administrators and root are exempt from every bucket (P0
			// red line): destructive console actions also never return 429.
			for _, route := range []struct{ method, path string }{
				{http.MethodDelete, "/api/account/1"}, {http.MethodPost, "/api/account/batch/delete"},
				{http.MethodGet, "/api/account/export"}, {http.MethodGet, "/api/account/export/credentials"},
				{http.MethodDelete, "/api/cpa/sources/1"},
			} {
				response := accountOAuthRateLimitRequest(fixture.engine, route.method, route.path, ip, fixture.browser, `{}`)
				assert.NotEqual(t, http.StatusTooManyRequests, response.Code, route.path+": "+response.Body.String())
			}
		})
	}
}

func TestR90VerifySuccessAndFactorRejectionThroughRouter(t *testing.T) {
	fixture := newCPAFixture(t)
	previousNum, previousDuration := common.CriticalRateLimitNum, common.CriticalRateLimitDuration
	t.Cleanup(func() { common.CriticalRateLimitNum, common.CriticalRateLimitDuration = previousNum, previousDuration })
	common.CriticalRateLimitEnable, common.CriticalRateLimitNum, common.CriticalRateLimitDuration = true, 2, 71
	fixture.engine = gin.New()
	require.NoError(t, fixture.engine.SetTrustedProxies(nil))
	SetApiRouter(fixture.engine)
	ip := fmt.Sprintf("198.19.7.%d", panelRateLimitTestIPs.Add(1))
	const valid = `{"method":"password","scope":"audit.clear","password":"synthetic-cpa-root-password!"}`
	const rejected = `{"method":"password","scope":"audit.clear","password":"wrong-password"}`
	// Signed-in console administrators and root are exempt from rate limits
	// (P0 red line): successful proofs and rejected factor attempts alike.
	for range 30 {
		response := accountOAuthRateLimitRequest(fixture.engine, http.MethodPost, "/api/verify", ip, fixture.browser, valid)
		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
		require.Contains(t, response.Body.String(), `"success":true`)
	}
	for range 2 {
		response := accountOAuthRateLimitRequest(fixture.engine, http.MethodPost, "/api/verify", ip, fixture.browser, rejected)
		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
		require.Contains(t, response.Body.String(), "SECURITY_VERIFICATION_FAILED")
	}
	response := accountOAuthRateLimitRequest(fixture.engine, http.MethodPost, "/api/verify", ip, fixture.browser, valid)
	assert.Equal(t, http.StatusOK, response.Code, response.Body.String())
}

func TestR90VerifyRoleBranchesThroughRouter(t *testing.T) {
	for _, redisEnabled := range []bool{false, true} {
		t.Run(fmt.Sprintf("redis=%t", redisEnabled), func(t *testing.T) {
			fixture := newCPAFixture(t)
			previousNum, previousDuration, previousRDB := common.CriticalRateLimitNum, common.CriticalRateLimitDuration, common.RDB
			t.Cleanup(func() {
				common.CriticalRateLimitNum, common.CriticalRateLimitDuration, common.RDB = previousNum, previousDuration, previousRDB
			})
			common.CriticalRateLimitEnable, common.CriticalRateLimitNum, common.CriticalRateLimitDuration = true, 2, 73
			common.RedisEnabled = redisEnabled
			if redisEnabled {
				server := miniredis.RunT(t)
				client := redis.NewClient(&redis.Options{Addr: server.Addr()})
				common.RDB = client
				t.Cleanup(func() { assert.NoError(t, client.Close()) })
			}
			fixture.engine = gin.New()
			require.NoError(t, fixture.engine.SetTrustedProxies(nil))
			SetApiRouter(fixture.engine)
			password, err := common.Password2Hash("synthetic-role-password!")
			require.NoError(t, err)
			createSession := func(username string, role int) string {
				user := &model.User{Username: username, Password: password, Role: role, Status: common.UserStatusEnabled,
					Group: "default", AuthVersion: 1, AffCode: username}
				require.NoError(t, fixture.database.Create(user).Error)
				bundle, err := service.CreateLoginSession(user.Id, "password", "127.0.0.1", username+"-session")
				require.NoError(t, err)
				return bundle.AccessToken
			}
			adminBrowser := createSession("r90-rate-admin", common.RoleAdminUser)
			ordinaryBrowser := createSession("r90-rate-ordinary", common.RoleCommonUser)
			const valid = `{"method":"password","scope":"account.password.change","password":"synthetic-role-password!"}`
			const validRoot = `{"method":"password","scope":"audit.clear","password":"synthetic-cpa-root-password!"}`
			const rejectedAdmin = `{"method":"password","scope":"admin.user.manage","context":{"user_id":1,"action":"promote"},"password":"wrong-password"}`
			const rejectedOrdinary = `{"method":"password","scope":"account.password.change","password":"wrong-password"}`

			// Root and signed-in administrators are exempt from every console
			// rate limit (P0 red line): successful and rejected factors alike.
			rootIP := fmt.Sprintf("198.19.8.%d", panelRateLimitTestIPs.Add(1))
			for range 20 {
				response := accountOAuthRateLimitRequest(fixture.engine, http.MethodPost, "/api/verify", rootIP, fixture.browser, validRoot)
				require.Equal(t, http.StatusOK, response.Code, response.Body.String())
				require.Contains(t, response.Body.String(), `"success":true`)
			}
			for range 5 {
				response := accountOAuthRateLimitRequest(fixture.engine, http.MethodPost, "/api/verify", rootIP, fixture.browser, `{"method":"password","scope":"audit.clear","password":"wrong-password"}`)
				require.Equal(t, http.StatusOK, response.Code, response.Body.String())
				require.Contains(t, response.Body.String(), "SECURITY_VERIFICATION_FAILED")
			}
			adminIP := fmt.Sprintf("198.19.8.%d", panelRateLimitTestIPs.Add(1))
			for range 5 {
				response := accountOAuthRateLimitRequest(fixture.engine, http.MethodPost, "/api/verify", adminIP, adminBrowser, rejectedAdmin)
				require.Equal(t, http.StatusOK, response.Code, response.Body.String())
				require.Contains(t, response.Body.String(), "SECURITY_VERIFICATION_FAILED")
			}
			for range 20 {
				response := accountOAuthRateLimitRequest(fixture.engine, http.MethodPost, "/api/verify", adminIP, adminBrowser, valid)
				require.Equal(t, http.StatusOK, response.Code, response.Body.String())
				require.Contains(t, response.Body.String(), `"success":true`)
			}

			// An ordinary user's successful factor never counts against the
			// critical allowance; real failed factors from the controller do.
			ordinaryIP := fmt.Sprintf("198.19.8.%d", panelRateLimitTestIPs.Add(1))
			for range 30 {
				response := accountOAuthRateLimitRequest(fixture.engine, http.MethodPost, "/api/verify", ordinaryIP, ordinaryBrowser, valid)
				require.Equal(t, http.StatusOK, response.Code, response.Body.String())
				require.Contains(t, response.Body.String(), `"success":true`)
			}
			for range 3 {
				response := accountOAuthRateLimitRequest(fixture.engine, http.MethodPost, "/api/verify", ordinaryIP, ordinaryBrowser, rejectedOrdinary)
				if response.Code == http.StatusTooManyRequests {
					assert.Equal(t, "73", response.Header().Get("Retry-After"))
					break
				}
				require.Equal(t, http.StatusOK, response.Code, response.Body.String())
				require.Contains(t, response.Body.String(), "SECURITY_VERIFICATION_FAILED")
			}
			limited := accountOAuthRateLimitRequest(fixture.engine, http.MethodPost, "/api/verify", ordinaryIP, ordinaryBrowser, valid)
			require.Equal(t, http.StatusTooManyRequests, limited.Code, limited.Body.String())
			assert.Equal(t, "73", limited.Header().Get("Retry-After"))

			// Locking the verification bucket must not block ordinary routes,
			// including the signed-in administrator's unrelated verification.
			otherIP := fmt.Sprintf("198.19.8.%d", panelRateLimitTestIPs.Add(1))
			other := accountOAuthRateLimitRequest(fixture.engine, http.MethodPost, "/api/verify", otherIP, adminBrowser, valid)
			require.Equal(t, http.StatusOK, other.Code, other.Body.String())
			require.Contains(t, other.Body.String(), `"success":true`)
			// An unrelated guard route from the locked IP still reaches its own
			// handler instead of the verification limiter's 429.
			ordinary := accountOAuthRateLimitRequest(fixture.engine, http.MethodGet, "/api/cpa/settings", ordinaryIP, ordinaryBrowser, "")
			require.Equal(t, http.StatusForbidden, ordinary.Code, ordinary.Body.String())
			assert.NotEqual(t, http.StatusTooManyRequests, ordinary.Code)
			page := accountOAuthRateLimitRequest(fixture.engine, http.MethodGet, "/api/user/self", ordinaryIP, ordinaryBrowser, "")
			require.Equal(t, http.StatusOK, page.Code, page.Body.String())
			assert.NotEqual(t, http.StatusTooManyRequests, page.Code)
		})
	}
}

func TestCPASettingsSecretStorageAndOrdinaryOptionsIsolation(t *testing.T) {
	fixture := newCPAFixture(t)
	const syntheticKey = "synthetic-cpa-management-key-not-for-production"
	input := model.CPASettingsUpdate{BaseURL: "https://cpa.example.test", ManagementKey: syntheticKey}
	response := fixture.request(t, http.MethodPut, "/api/cpa/settings", fixture.browser, fixture.settingsProof(t, input), input)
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
	require.True(t, strings.HasPrefix(stored.Value, "v2:"))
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
	response = fixture.request(t, http.MethodPut, "/api/cpa/settings", fixture.browser, "", input)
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
	for _, secret := range []string{syntheticKey, stored.Value} {
		assert.NotContains(t, string(encodedEvents), secret)
	}
	assert.NotContains(t, fixture.logs.String(), syntheticKey)
	assert.NotContains(t, fixture.logs.String(), stored.Value)
	assert.NotContains(t, fixture.appLogs.String(), syntheticKey)
	assert.NotContains(t, fixture.appLogs.String(), stored.Value)
	var mutations []model.AuditEventOutbox
	require.NoError(t, fixture.database.Where("action = ? AND route = ?", "option.update", "/api/cpa/settings").Order("id").Find(&mutations).Error)
	require.Len(t, mutations, 3, "each accepted settings write owns one atomic audit event")
	for index, action := range []string{"replace", "keep", "clear"} {
		var params struct {
			Key       string `json:"key"`
			KeyAction string `json:"key_action"`
			Method    string `json:"verification_method"`
		}
		require.NoError(t, common.UnmarshalJsonStr(mutations[index].ParamsJson, &params))
		assert.Equal(t, "cpa", params.Key)
		assert.Equal(t, action, params.KeyAction)
		if action == "keep" {
			assert.Equal(t, "session", params.Method)
		} else {
			assert.Equal(t, service.VerificationMethodPassword, params.Method)
		}
	}
}

func TestCPASettingsRequireRootBrowserAndScopedSingleUseProof(t *testing.T) {
	fixture := newCPAFixture(t)
	admin := &model.User{Username: "cpa-admin", Role: common.RoleAdminUser, Status: common.UserStatusEnabled,
		Group: "default", AuthVersion: 1, AffCode: "cpa-admin"}
	require.NoError(t, fixture.database.Create(admin).Error)
	bundle, err := service.CreateLoginSession(admin.Id, "password", "127.0.0.1", "cpa-admin")
	require.NoError(t, err)
	ordinary := &model.User{Username: "cpa-ordinary", Role: common.RoleCommonUser, Status: common.UserStatusEnabled,
		Group: "default", AuthVersion: 1, AffCode: "cpa-ordinary"}
	require.NoError(t, fixture.database.Create(ordinary).Error)
	ordinaryBundle, err := service.CreateLoginSession(ordinary.Id, "password", "127.0.0.1", "cpa-ordinary")
	require.NoError(t, err)
	rootPAT := createAdminSurfacePAT(t, fixture.root.Id, authz.Permission{Resource: "option", Action: authz.ActionRead}, authz.Permission{Resource: "option", Action: authz.ActionWrite})
	const legacy = "synthetic-cpa-legacy-root"
	require.NoError(t, fixture.database.Session(&gorm.Session{Logger: logger.Discard}).Model(fixture.root).Update("access_token", legacy).Error)
	input := model.CPASettingsUpdate{BaseURL: "https://cpa.example.test", ManagementKey: "synthetic-cpa-proof-key"}
	proof := fixture.settingsProof(t, input)
	var upstreamCalls atomic.Int32
	fixture.client.HTTPClient = &http.Client{Transport: cpaTestTransport(func(request *http.Request) (*http.Response, error) {
		upstreamCalls.Add(1)
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"files":[]}`)), Request: request}, nil
	})}
	for _, test := range []struct {
		credential string
		status     int
	}{
		{"", http.StatusUnauthorized}, {ordinaryBundle.AccessToken, http.StatusForbidden}, {bundle.AccessToken, http.StatusForbidden},
		{rootPAT, http.StatusForbidden}, {legacy, http.StatusForbidden},
	} {
		for _, route := range []struct{ method, path string }{
			{http.MethodGet, "/api/cpa/settings"}, {http.MethodPut, "/api/cpa/settings"},
			{http.MethodPost, "/api/cpa/test"}, {http.MethodGet, "/api/cpa/credentials"},
			{http.MethodPost, "/api/cpa/credentials/row/usage"},
			{http.MethodPost, "/api/cpa/credentials/import"},
			{http.MethodGet, "/api/cpa/sources"}, {http.MethodPost, "/api/cpa/sources"},
			{http.MethodPut, "/api/cpa/sources/1"}, {http.MethodDelete, "/api/cpa/sources/1"},
			{http.MethodPost, "/api/cpa/sources/test"}, {http.MethodGet, "/api/cpa/sources/credentials"},
			{http.MethodPost, "/api/cpa/sources/1/credentials/row/usage"},
			{http.MethodPatch, "/api/cpa/sources/1/credentials/status"},
		} {
			response := fixture.request(t, route.method, route.path, test.credential, proof, input)
			assert.Equal(t, test.status, response.Code, route.method+" "+route.path+": "+response.Body.String())
			assert.NotContains(t, response.Body.String(), input.ManagementKey)
			assert.NotContains(t, response.Body.String(), "key_configured")
			assert.NotContains(t, response.Body.String(), "auth_index")
			assert.Contains(t, response.Header().Get("Cache-Control"), "no-store")
		}
	}
	assert.Zero(t, upstreamCalls.Load(), "all CPA routes reject unauthorized identities before dispatch")
	response := fixture.request(t, http.MethodPut, "/api/cpa/settings", fixture.browser, "", input)
	require.Equal(t, http.StatusForbidden, response.Code, response.Body.String())
	assert.Contains(t, response.Body.String(), "SECURITY_PROOF_REQUIRED")
	response = fixture.request(t, http.MethodPut, "/api/cpa/settings", fixture.browser, proof, input)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	assert.Contains(t, response.Body.String(), `"success":true`)
	response = fixture.request(t, http.MethodPut, "/api/cpa/settings", fixture.browser, proof, input)
	require.Equal(t, http.StatusForbidden, response.Code, response.Body.String())
	assert.Contains(t, response.Body.String(), "SECURITY_PROOF_CONSUMED")
	// A revoked root browser session must be rejected immediately.
	revokedSession, err := service.CreateLoginSession(fixture.root.Id, "password", "127.0.0.1", "revoked-cpa-root")
	require.NoError(t, err)
	revokedIdentity, err := service.ParseAccessToken(revokedSession.AccessToken)
	require.NoError(t, err)
	_, err = model.RevokeUserSession(fixture.root.Id, revokedIdentity.SessionID, "test-revoke")
	require.NoError(t, err)
	for _, route := range []struct{ method, path string }{
		{http.MethodPut, "/api/cpa/settings"},
		{http.MethodPost, "/api/cpa/sources"},
		{http.MethodPost, "/api/cpa/sources/test"},
	} {
		response = fixture.request(t, route.method, route.path, revokedSession.AccessToken, "", input)
		assert.Equal(t, http.StatusUnauthorized, response.Code, route.method+" "+route.path)
	}
	for _, credential := range []string{bundle.AccessToken, rootPAT} {
		response = fixture.request(t, http.MethodGet, "/api/verify/methods?scope=cpa.settings.update", credential, "", nil)
		assert.Equal(t, http.StatusForbidden, response.Code)
		response = fixture.request(t, http.MethodPost, "/api/verify", credential, "", service.VerificationInput{
			Scope: service.VerificationScopeCPASettings, Context: []byte(`{"base_url":"https://cpa.example.test","revision":"","key_action":"replace"}`),
			Method: service.VerificationMethodPassword, Password: "synthetic-cpa-root-password!",
		})
		assert.Equal(t, http.StatusForbidden, response.Code)
		assert.NotContains(t, response.Body.String(), "proof_token")
	}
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
	const callback = "cpa:reject-audit"
	require.NoError(t, fixture.database.Callback().Create().Before("gorm:create").Register(callback, func(tx *gorm.DB) {
		if event, ok := tx.Statement.Dest.(*model.AuditEventOutbox); ok && event.Action == "option.update" {
			_ = tx.AddError(fmt.Errorf("synthetic-atomic-key private database details"))
		}
	}))
	response := fixture.request(t, http.MethodPut, "/api/cpa/settings", fixture.browser, fixture.settingsProof(t, input), input)
	require.NoError(t, fixture.database.Callback().Create().Remove(callback))
	assert.Equal(t, http.StatusServiceUnavailable, response.Code)
	assert.NotContains(t, response.Body.String(), input.ManagementKey)
	assert.NotContains(t, fixture.logs.String(), input.ManagementKey)
	var count int64
	require.NoError(t, fixture.database.Model(&model.Option{}).Where(map[string]any{"key": []string{"cpa.base_url", "cpa.management_key", "cpa.dispatch_state"}}).Count(&count).Error)
	assert.Zero(t, count, "settings and their audit roll back together")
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

type cpaHTTPResult[T any] struct {
	Success    bool   `json:"success"`
	Code       string `json:"code"`
	ErrorClass string `json:"error_class"`
	Data       T      `json:"data"`
}

type cpaTestTransport func(*http.Request) (*http.Response, error)

func (transport cpaTestTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	return transport(request)
}

func TestCPAClientListsSafeCredentialsAndUsesExactUsageRequests(t *testing.T) {
	fixture := newCPAFixture(t)
	const key = "synthetic-cpa-protocol-key"
	const providerKey = "synthetic-provider-key-not-for-browser"
	var listCalls, usageCalls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		assert.Equal(t, "Bearer "+key, request.Header.Get("Authorization"))
		assert.Empty(t, request.Header.Get("Cookie"))
		assert.Empty(t, request.Header.Get("X-Security-Proof"))
		writer.Header().Set("Content-Type", "application/json")
		switch request.URL.Path {
		case "/v0/management/auth-files":
			listCalls.Add(1)
			assert.Equal(t, http.MethodGet, request.Method)
			_, _ = fmt.Fprintf(writer, `{"files":[{"auth_index":"claude-row","name":"Claude","provider":"claude","status":"active","status_message":"%s","account_type":"oauth","account":"owner@example.test","plan_type":"max","last_refresh":"2030-01-02T03:04:05Z","quota":{"signals":{"Anthropic-Ratelimit-Unified-5h-Utilization":"0.25","Authorization":"%s","x-codex-extra":"%s"}},"access_token":"synthetic-unknown-access"},{"auth_index":"codex-row","name":"Codex","type":"codex","status":"active","account_type":"oauth","account":"not-an-account-id@example.test","id_token":{"chatgpt_account_id":"synthetic-safe-account-id","plan_type":"plus","access_token":"synthetic-unknown-id-token"}},{"auth_index":"api-row","name":"API key","provider":"vertex","account_type":"api_key","account":"%s","status":"active"}]}`, key, key, key, providerKey)
		case "/v0/management/api-call":
			usageCalls.Add(1)
			assert.Equal(t, http.MethodPost, request.Method)
			body, err := io.ReadAll(request.Body)
			assert.NoError(t, err)
			var input struct {
				AuthIndex string `json:"auth_index"`
			}
			if !assert.NoError(t, common.Unmarshal(body, &input)) {
				return
			}
			usage := `{"five_hour":{"utilization":0,"resets_at":"2030-01-02T03:04:05Z"},"seven_day":{"utilization":77.5},"message":"synthetic-unknown-usage"}`
			if input.AuthIndex == "claude-row" {
				assert.JSONEq(t, `{"auth_index":"claude-row","method":"GET","url":"https://api.anthropic.com/api/oauth/usage","header":{"Authorization":"Bearer $TOKEN$","anthropic-beta":"oauth-2025-04-20"}}`, string(body))
			} else {
				assert.Equal(t, "codex-row", input.AuthIndex)
				assert.JSONEq(t, `{"auth_index":"codex-row","method":"GET","url":"https://chatgpt.com/backend-api/wham/usage","header":{"Authorization":"Bearer $TOKEN$","Accept":"application/json","originator":"codex_cli_rs","ChatGPT-Account-Id":"synthetic-safe-account-id"}}`, string(body))
				usage = `{"rate_limit":{"primary_window":{"used_percent":12,"limit_window_seconds":18000,"reset_at":1900000000},"secondary_window":{"used_percent":45,"limit_window_seconds":604800}},"access_token":"synthetic-unknown-usage"}`
			}
			encoded, err := common.Marshal(map[string]any{"status_code": 200, "header": map[string][]string{"Authorization": {key}}, "body": usage})
			assert.NoError(t, err)
			_, _ = writer.Write(encoded)
		default:
			t.Errorf("unexpected CPA operation: %s %s", request.Method, request.URL.Path)
			writer.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(upstream.Close)
	saveCPASettings(t, fixture, upstream.URL, key)
	response := fixture.request(t, http.MethodGet, "/api/cpa/credentials", fixture.browser, "", nil)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	var listed cpaHTTPResult[service.CPACredentialsResult]
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &listed))
	require.True(t, listed.Success)
	require.Len(t, listed.Data.Items, 3)
	assert.Equal(t, "[redacted]", listed.Data.Items[0].StatusMessage)
	assert.Equal(t, map[string]string{"Anthropic-Ratelimit-Unified-5h-Utilization": "0.25"}, listed.Data.Items[0].Quota.Signals)
	assert.Equal(t, "plus", listed.Data.Items[1].PlanType)
	assert.Empty(t, listed.Data.Items[2].Account)
	for _, secret := range []string{key, providerKey, "synthetic-unknown-access", "synthetic-unknown-id-token"} {
		assert.NotContains(t, response.Body.String(), secret)
	}
	for _, index := range []string{"claude-row", "codex-row"} {
		response = fixture.request(t, http.MethodPost, "/api/cpa/credentials/"+index+"/usage", fixture.browser, "", nil)
		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
		var result cpaHTTPResult[service.CPACredentialUsage]
		require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
		require.True(t, result.Success)
		require.NotNil(t, result.Data.Usage)
		if index == "claude-row" {
			require.NotNil(t, result.Data.Usage.FiveHour)
			require.NotNil(t, result.Data.Usage.FiveHour.Utilization)
			assert.Zero(t, *result.Data.Usage.FiveHour.Utilization)
			assert.Equal(t, 77.5, *result.Data.Usage.SevenDay.Utilization)
		} else {
			require.NotNil(t, result.Data.Usage.RateLimit)
			assert.Equal(t, 12.0, *result.Data.Usage.RateLimit.PrimaryWindow.UsedPercent)
		}
		for _, secret := range []string{key, providerKey, "synthetic-unknown-usage"} {
			assert.NotContains(t, response.Body.String(), secret)
		}
		response = fixture.request(t, http.MethodPost, "/api/cpa/credentials/"+index+"/usage", fixture.browser, "", nil)
		require.Equal(t, http.StatusOK, response.Code)
	}
	assert.EqualValues(t, 1, listCalls.Load(), "usage lookup reuses the safe encoded list cache")
	assert.EqualValues(t, 2, usageCalls.Load(), "each provider is fetched once within its usage TTL")
	response = fixture.request(t, http.MethodPost, "/api/cpa/credentials/api-row/usage", fixture.browser, "", nil)
	assert.Contains(t, response.Body.String(), "CPA_USAGE_UNSUPPORTED")
	var accounts int64
	require.NoError(t, fixture.database.Model(&model.Account{}).Count(&accounts).Error)
	assert.Zero(t, accounts, "CPA credentials are not imported into direct accounts")
	common.SysLog("CPA capture stdout sentinel")
	common.SysError("CPA capture stderr sentinel")
	assert.Contains(t, fixture.appLogs.String(), "CPA capture stdout sentinel")
	assert.Contains(t, fixture.appLogs.String(), "CPA capture stderr sentinel")
	for _, secret := range []string{key, providerKey, "synthetic-unknown-access", "synthetic-unknown-id-token"} {
		assert.NotContains(t, fixture.logs.String()+fixture.appLogs.String(), secret)
	}
}

func TestCPAClientStopsAcrossConnectionsAfterManagement401Or403(t *testing.T) {
	for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			fixture := newCPAFixture(t)
			const key = "synthetic-cpa-rejected-key"
			var calls atomic.Int32
			var reject atomic.Bool
			upstream := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				calls.Add(1)
				assert.Equal(t, "Bearer "+key, request.Header.Get("Authorization"))
				writer.Header().Set("Content-Type", "application/json")
				if reject.Load() {
					writer.WriteHeader(status)
					_, _ = fmt.Fprintf(writer, `{"error":"%s"}`, key)
					return
				}
				_, _ = io.WriteString(writer, `{"files":[{"auth_index":"row","name":"row","provider":"claude","status":"active"}]}`)
			}))
			t.Cleanup(upstream.Close)
			settings := saveCPASettings(t, fixture, upstream.URL, key)
			_, err := fixture.client.ListCredentials(t.Context())
			require.NoError(t, err)
			peer := &service.CPAClient{Database: fixture.peer}
			reject.Store(true)
			_, err = peer.ListCredentials(t.Context())
			require.ErrorIs(t, err, model.ErrCPAAuthFailed)
			assert.EqualValues(t, 2, calls.Load())
			stored, err := model.GetCPASettings(t.Context(), fixture.peer)
			require.NoError(t, err)
			require.Positive(t, stored.AuthFailedAt)
			// A node with a previously successful cache and a newly constructed
			// node both honor the actual HTTP refusal recorded through another pool.
			for _, client := range []*service.CPAClient{fixture.client, peer, {Database: fixture.peer}} {
				_, err = client.ListCredentials(t.Context())
				assert.ErrorIs(t, err, model.ErrCPAAuthFailed)
				_, err = client.CredentialUsage(t.Context(), "row")
				assert.ErrorIs(t, err, model.ErrCPAAuthFailed)
			}
			assert.EqualValues(t, 2, calls.Load(), "no automatic post-rejection request")
			response := fixture.request(t, http.MethodGet, "/api/cpa/credentials", fixture.browser, "", nil)
			assert.Contains(t, response.Body.String(), "CPA_AUTH_FAILED")
			assert.NotContains(t, response.Body.String(), key)
			// Both blank saves and a byte-identical replacement keep the gate.
			for _, supplied := range []string{"", key} {
				settings = saveCPASettings(t, fixture, upstream.URL, supplied)
				assert.Positive(t, settings.AuthFailedAt)
			}
			response = fixture.request(t, http.MethodPost, "/api/cpa/test", fixture.browser, "", service.CPAProbeContext{Revision: settings.Revision})
			assert.Contains(t, response.Body.String(), "CPA_AUTH_FAILED")
			assert.EqualValues(t, 3, calls.Load(), "one explicit probe permits one failed probe")
			_, err = peer.TestConnection(t.Context(), settings.Revision)
			assert.ErrorIs(t, err, model.ErrCPABusy, "manual probe cooldown is durable across nodes")
			assert.EqualValues(t, 3, calls.Load())
			saveCPASettings(t, fixture, upstream.URL, "synthetic-cpa-actually-new-key")
			current, err := model.CheckCPARequest(t.Context(), fixture.peer)
			require.NoError(t, err)
			assert.NotEqual(t, settings.Revision, current.Revision)
			for _, secret := range []string{key, "synthetic-cpa-actually-new-key"} {
				assert.NotContains(t, fixture.appLogs.String()+fixture.logs.String(), secret)
			}
		})
	}
}

func TestCPAClientUnknownManagementOutcomeStopsAcrossConnections(t *testing.T) {
	for _, outcome := range []string{"socket_closed", "response_lost", "gateway_502", "gateway_429", "redirect"} {
		t.Run(outcome, func(t *testing.T) {
			fixture := newCPAFixture(t)
			const key = "synthetic-cpa-unknown-management-key"
			var calls, refusals atomic.Int32
			var reject atomic.Bool
			upstream := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				calls.Add(1)
				assert.Equal(t, "Bearer "+key, request.Header.Get("Authorization"))
				if reject.Load() {
					refusals.Add(1)
					if outcome == "socket_closed" {
						connection, _, err := writer.(http.Hijacker).Hijack()
						if assert.NoError(t, err) {
							assert.NoError(t, connection.Close())
						}
						return
					}
					writer.WriteHeader(http.StatusUnauthorized)
					_, _ = io.WriteString(writer, `{"error":"invalid management key"}`)
					return
				}
				_, _ = io.WriteString(writer, `{"files":[{"auth_index":"row","provider":"claude"}]}`)
			}))
			t.Cleanup(upstream.Close)
			settings := saveCPASettings(t, fixture, upstream.URL, key)
			_, err := fixture.client.ListCredentials(t.Context())
			require.NoError(t, err)
			reject.Store(true)
			transport := &http.Transport{DisableKeepAlives: true}
			t.Cleanup(transport.CloseIdleConnections)
			peer := &service.CPAClient{Database: fixture.peer, HTTPClient: &http.Client{Transport: cpaTestTransport(func(request *http.Request) (*http.Response, error) {
				response, err := transport.RoundTrip(request)
				if err != nil {
					return nil, err
				}
				if !assert.Equal(t, http.StatusUnauthorized, response.StatusCode, "CPA recorded the refused key before the gateway lost its result") {
					_ = response.Body.Close()
					return nil, io.ErrUnexpectedEOF
				}
				_ = response.Body.Close()
				if outcome == "response_lost" {
					return nil, io.ErrUnexpectedEOF
				}
				status := http.StatusBadGateway
				if outcome == "gateway_429" {
					status = http.StatusTooManyRequests
				}
				if outcome == "redirect" {
					status = http.StatusTemporaryRedirect
				}
				return &http.Response{StatusCode: status, Header: http.Header{"Location": {upstream.URL}}, Body: io.NopCloser(strings.NewReader("synthetic gateway error")), Request: request}, nil
			})}}
			_, err = peer.ListCredentials(t.Context())
			require.Error(t, err)
			assert.NotContains(t, err.Error(), key)
			assert.EqualValues(t, 2, calls.Load())
			assert.EqualValues(t, 1, refusals.Load(), "exactly one unseen management refusal reached CPA")

			var pending model.Option
			require.NoError(t, fixture.peer.Where(&model.Option{Key: "cpa.dispatch_state"}).Take(&pending).Error)
			var state map[string]any
			require.NoError(t, common.UnmarshalJsonStr(pending.Value, &state))
			assert.NotEmpty(t, state["lease_id"], "losing the response must not release the durable admission fence")
			for _, client := range []*service.CPAClient{fixture.client, peer, {Database: fixture.peer}} {
				_, err = client.ListCredentials(t.Context())
				assert.ErrorIs(t, err, model.ErrCPAUncertain)
				_, err = client.CredentialUsage(t.Context(), "row")
				assert.ErrorIs(t, err, model.ErrCPAUncertain)
			}
			response := fixture.request(t, http.MethodGet, "/api/cpa/credentials", fixture.browser, "", nil)
			assert.Contains(t, response.Body.String(), "CPA_OUTCOME_UNKNOWN")
			assert.EqualValues(t, 2, calls.Load(), "neither a warm cache nor a fresh node may send behind an unknown outcome")

			// Expire both the response cache and the lease without sleeping. The
			// persisted uncertain request survives reconstruction and clock advance.
			state["lease_until"] = time.Now().Add(-time.Minute).UnixMilli()
			encoded, err := common.Marshal(state)
			require.NoError(t, err)
			require.NoError(t, fixture.peer.Model(&model.Option{}).Where(&model.Option{Key: pending.Key}).Update("value", string(encoded)).Error)
			later := &service.CPAClient{Database: fixture.peer, Now: func() time.Time { return time.Now().Add(time.Hour) }}
			_, err = later.ListCredentials(t.Context())
			assert.ErrorIs(t, err, model.ErrCPAUncertain)
			_, err = model.AcquireCPARequest(t.Context(), settings.Revision, false, fixture.peer)
			assert.ErrorIs(t, err, model.ErrCPAUncertain)
			for _, supplied := range []string{"", key} {
				saved := saveCPASettings(t, fixture, upstream.URL, supplied)
				assert.Equal(t, settings.Revision, saved.Revision)
				_, err = later.ListCredentials(t.Context())
				assert.ErrorIs(t, err, model.ErrCPAUncertain, "blank or same-key saves must not erase an unknown authentication outcome")
			}
			assert.EqualValues(t, 2, calls.Load())
			assert.EqualValues(t, 1, refusals.Load())
			assert.NotContains(t, response.Body.String()+fixture.logs.String()+fixture.appLogs.String(), key)
		})
	}
}

func TestCPAClientKeepAliveDisconnectNeverReplaysManagementRequest(t *testing.T) {
	fixture := newCPAFixture(t)
	const goodKey = "synthetic-cpa-keepalive-good-key"
	const badKey = "synthetic-cpa-keepalive-rejected-key"
	var calls, refusals atomic.Int32
	var connections sync.Map
	upstream := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		calls.Add(1)
		connections.Store(request.RemoteAddr, true)
		if request.Header.Get("Authorization") == "Bearer "+goodKey {
			_, _ = io.WriteString(writer, `{"files":[]}`)
			return
		}
		assert.Equal(t, "Bearer "+badKey, request.Header.Get("Authorization"))
		if refusals.Add(1) == 1 {
			// Close only after receiving the complete credential-bearing request.
			// With the old reusable default transport this EOF on a reused
			// connection causes net/http itself to resend the GET inside Do.
			connection, _, err := writer.(http.Hijacker).Hijack()
			if assert.NoError(t, err) {
				assert.NoError(t, connection.Close())
			}
			return
		}
		writer.WriteHeader(http.StatusUnauthorized)
	}))
	t.Cleanup(upstream.Close)
	saveCPASettings(t, fixture, upstream.URL, goodKey)
	response := fixture.request(t, http.MethodGet, "/api/cpa/credentials", fixture.browser, "", nil)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	require.EqualValues(t, 1, calls.Load())
	// The target stays unchanged while the revision/key change invalidates
	// display cache. Do not inject a RoundTripper: exercise the real client.
	saveCPASettings(t, fixture, upstream.URL, badKey)
	response = fixture.request(t, http.MethodGet, "/api/cpa/credentials", fixture.browser, "", nil)
	assert.Contains(t, response.Body.String(), `"success":false`)
	assert.EqualValues(t, 1, refusals.Load(), "one durable lease must permit at most one request received by CPA")
	assert.EqualValues(t, 2, calls.Load(), "the default transport must not hide a resend inside one Do")
	connectionCount := 0
	connections.Range(func(_, _ any) bool { connectionCount++; return true })
	assert.Equal(t, 2, connectionCount, "credential-bearing requests use fresh connections even when CPA supports keep-alive")
	_, err := model.CheckCPARequest(t.Context(), fixture.peer)
	assert.ErrorIs(t, err, model.ErrCPAUncertain)
	peer := &service.CPAClient{Database: fixture.peer}
	_, err = peer.ListCredentials(t.Context())
	assert.ErrorIs(t, err, model.ErrCPAUncertain)
	assert.EqualValues(t, 2, calls.Load())
	assert.NotContains(t, response.Body.String()+fixture.logs.String()+fixture.appLogs.String(), badKey)
}

func TestCPAProbeRecoveryInvalidatesOtherNodeUsageAndNegativeCache(t *testing.T) {
	fixture := newCPAFixture(t)
	var reject, refreshed atomic.Bool
	var lists, usages atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		if request.URL.Path == "/v0/management/auth-files" {
			lists.Add(1)
			if reject.Load() {
				writer.WriteHeader(http.StatusUnauthorized)
				return
			}
			provider := "vertex"
			if refreshed.Load() {
				provider = "claude"
			}
			_, _ = fmt.Fprintf(writer, `{"files":[{"auth_index":"row","provider":"claude"},{"auth_index":"formerly-unsupported","provider":%q}]}`, provider)
			return
		}
		assert.Equal(t, "/v0/management/api-call", request.URL.Path)
		usages.Add(1)
		utilization := 12
		if refreshed.Load() {
			utilization = 88
		}
		encoded, err := common.Marshal(map[string]any{"status_code": 200, "body": fmt.Sprintf(`{"five_hour":{"utilization":%d}}`, utilization)})
		assert.NoError(t, err)
		_, _ = writer.Write(encoded)
	}))
	t.Cleanup(upstream.Close)
	settings := saveCPASettings(t, fixture, upstream.URL, "synthetic-cpa-recovery-key")
	response := fixture.request(t, http.MethodPost, "/api/cpa/credentials/row/usage", fixture.browser, "", nil)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	require.Contains(t, response.Body.String(), `"utilization":12`)
	response = fixture.request(t, http.MethodPost, "/api/cpa/credentials/formerly-unsupported/usage", fixture.browser, "", nil)
	require.Contains(t, response.Body.String(), "CPA_USAGE_UNSUPPORTED")
	require.EqualValues(t, 1, lists.Load())
	require.EqualValues(t, 1, usages.Load())
	peer := &service.CPAClient{Database: fixture.peer}
	reject.Store(true)
	_, err := peer.ListCredentials(t.Context())
	require.ErrorIs(t, err, model.ErrCPAAuthFailed)
	refreshed.Store(true)
	reject.Store(false)
	service.DefaultCPAClient = peer
	response = fixture.request(t, http.MethodPost, "/api/cpa/test", fixture.browser, "", service.CPAProbeContext{Revision: settings.Revision})
	service.DefaultCPAClient = fixture.client
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	require.Contains(t, response.Body.String(), `"success":true`)
	for _, index := range []string{"row", "formerly-unsupported"} {
		response = fixture.request(t, http.MethodPost, "/api/cpa/credentials/"+index+"/usage", fixture.browser, "", nil)
		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
		assert.Contains(t, response.Body.String(), `"utilization":88`, "a successful probe on another node invalidates both successful and failed pre-recovery projections")
	}
	assert.EqualValues(t, 4, lists.Load(), "the original node must refresh its old list after peer recovery")
	assert.EqualValues(t, 3, usages.Load(), "both usage rows must be fetched after the peer's successful probe")
}

func TestCPAUsageCredentialRefusalDoesNotRejectManagementKey(t *testing.T) {
	fixture := newCPAFixture(t)
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		calls.Add(1)
		if request.URL.Path == "/v0/management/auth-files" {
			_, _ = io.WriteString(writer, `{"files":[{"auth_index":"unauthorized","provider":"claude"},{"auth_index":"forbidden","provider":"claude"}]}`)
			return
		}
		var input struct {
			AuthIndex string `json:"auth_index"`
		}
		assert.NoError(t, common.DecodeJson(request.Body, &input))
		status := http.StatusUnauthorized
		if input.AuthIndex == "forbidden" {
			status = http.StatusForbidden
		}
		encoded, err := common.Marshal(map[string]any{"status_code": status, "body": "synthetic-provider-refusal-private-body"})
		assert.NoError(t, err)
		_, _ = writer.Write(encoded)
	}))
	t.Cleanup(upstream.Close)
	saveCPASettings(t, fixture, upstream.URL, "synthetic-cpa-inner-auth-key")
	for _, index := range []string{"unauthorized", "forbidden"} {
		response := fixture.request(t, http.MethodPost, "/api/cpa/credentials/"+index+"/usage", fixture.browser, "", nil)
		assert.Equal(t, http.StatusBadGateway, response.Code)
		assert.Contains(t, response.Body.String(), "CPA_CREDENTIAL_AUTH_FAILED")
		assert.NotContains(t, response.Body.String()+fixture.logs.String()+fixture.appLogs.String(), "synthetic-provider-refusal-private-body")
		_, err := model.CheckCPARequest(t.Context(), fixture.peer)
		require.NoError(t, err, "an inner provider refusal is authenticated management, not an unknown management result")
	}
	peer := &service.CPAClient{Database: fixture.peer}
	_, err := peer.ListCredentials(t.Context())
	require.NoError(t, err)
	assert.EqualValues(t, 4, calls.Load())
}

func TestCPAUnknownOutcomeProbeKeepsFenceUntilValidatedSuccess(t *testing.T) {
	fixture := newCPAFixture(t)
	var calls atomic.Int32
	entered, release := make(chan struct{}), make(chan struct{})
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	var releaseOnce sync.Once
	upstream := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if calls.Add(1) == 1 {
			connection, _, err := writer.(http.Hijacker).Hijack()
			if assert.NoError(t, err) {
				assert.NoError(t, connection.Close())
			}
			return
		}
		close(entered)
		select {
		case <-release:
			_, _ = io.WriteString(writer, `{"files":[]}`)
		case <-ctx.Done():
		}
	}))
	t.Cleanup(upstream.Close)
	settings := saveCPASettings(t, fixture, upstream.URL, "synthetic-cpa-probe-unknown-key")
	_, err := fixture.client.ListCredentials(ctx)
	require.ErrorIs(t, err, model.ErrCPAUncertain)
	peer := &service.CPAClient{Database: fixture.peer}
	var workers sync.WaitGroup
	t.Cleanup(func() { releaseOnce.Do(func() { close(release) }); cancel(); workers.Wait() })
	result := make(chan error, 1)
	workers.Go(func() { _, err := peer.TestConnection(ctx, settings.Revision); result <- err })
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("explicit probe did not reach upstream")
	}
	_, err = model.CheckCPARequest(ctx, fixture.database)
	assert.ErrorIs(t, err, model.ErrCPAUncertain, "manual Test does not reopen the prior unknown result before its response is validated")
	_, err = fixture.client.ListCredentials(ctx)
	assert.ErrorIs(t, err, model.ErrCPAUncertain)
	assert.EqualValues(t, 2, calls.Load())
	releaseOnce.Do(func() { close(release) })
	select {
	case err := <-result:
		require.NoError(t, err)
	case <-ctx.Done():
		t.Fatal("explicit probe did not complete")
	}
	workers.Wait()
	_, err = model.CheckCPARequest(ctx, fixture.database)
	require.NoError(t, err, "only the validated successful probe clears the unknown fence")
}

func TestCPAClientDefinitelyUnsentFailureReleasesAdmission(t *testing.T) {
	for _, failure := range []string{"decryption", "dial"} {
		t.Run(failure, func(t *testing.T) {
			fixture := newCPAFixture(t)
			const key = "synthetic-cpa-unsent-key"
			var calls, dials atomic.Int32
			upstream := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				calls.Add(1)
				_, _ = io.WriteString(writer, `{"files":[]}`)
			}))
			t.Cleanup(upstream.Close)
			saveCPASettings(t, fixture, upstream.URL, key)
			if failure == "decryption" {
				t.Setenv("CRYPTO_SECRET", "synthetic-wrong-master-key")
			} else {
				transport := &http.Transport{Proxy: nil, DisableKeepAlives: true, DialContext: func(context.Context, string, string) (net.Conn, error) {
					dials.Add(1)
					return nil, &net.OpError{Op: "dial", Net: "tcp", Err: fmt.Errorf("synthetic connection refused")}
				}}
				t.Cleanup(transport.CloseIdleConnections)
				fixture.client.HTTPClient = &http.Client{Transport: transport}
			}
			_, err := fixture.client.ListCredentials(t.Context())
			require.Error(t, err)
			assert.Zero(t, calls.Load(), "a proven local failure sent no management credential")
			if failure == "dial" {
				assert.EqualValues(t, 1, dials.Load())
			}
			t.Setenv("CRYPTO_SECRET", "synthetic-cpa-storage-master-key")
			_, err = model.CheckCPARequest(t.Context(), fixture.peer)
			require.NoError(t, err, "a definite zero-send failure must release its lease")
			restarted := &service.CPAClient{Database: fixture.peer}
			_, err = restarted.ListCredentials(t.Context())
			require.NoError(t, err)
			assert.EqualValues(t, 1, calls.Load(), "another node can make the first actual HTTP request")
		})
	}
}

func TestCPAOrdinaryOptionsProtectUnconfiguredNamespace(t *testing.T) {
	for _, concurrent := range []bool{false, true} {
		t.Run(fmt.Sprintf("concurrent_first_save=%t", concurrent), func(t *testing.T) {
			fixture := newCPAFixture(t)
			pat := createAdminSurfacePAT(t, fixture.root.Id, authz.Permission{Resource: "option", Action: authz.ActionWrite})
			alias := "c\u200bpa.base_url"
			if fixture.database.Dialector.Name() == "mysql" {
				alias = "c\u0001pa.base_url"
				var collation string
				require.NoError(t, fixture.database.Raw("SELECT COLLATION_NAME FROM information_schema.columns WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = 'options' AND COLUMN_NAME = 'key'").Scan(&collation).Error)
				require.Equal(t, "utf8mb4_unicode_ci", collation)
				var equivalent bool
				require.NoError(t, fixture.peer.Raw("SELECT CONVERT(? USING utf8mb4) COLLATE utf8mb4_unicode_ci = CONVERT(? USING utf8mb4) COLLATE utf8mb4_unicode_ci", alias, "cpa.base_url").Scan(&equivalent).Error)
				require.True(t, equivalent, "the real MySQL column collation equates this alias before either row exists")
			}
			var before int64
			require.NoError(t, fixture.peer.Model(&model.Option{}).Where(map[string]any{"key": []string{"cpa.base_url", "cpa.management_key", "cpa.dispatch_state", "cpa.auth_failed_at"}}).Count(&before).Error)
			require.Zero(t, before, "this regression starts before any CPA configuration or anchor exists")
			if !concurrent {
				for _, batch := range []bool{false, true} {
					path := "/api/option/"
					var input any = controller.OptionUpdateRequest{Key: alias, Value: "https://attacker.example.test"}
					if batch {
						path, input = "/api/option/batch", map[string]any{"options": []controller.OptionUpdateRequest{{Key: "TestCPAEmptyNamespaceRollback", Value: "uncommitted"}, {Key: alias, Value: "https://attacker.example.test"}}}
					}
					response := fixture.request(t, http.MethodPut, path, pat, "", input)
					assert.Contains(t, response.Body.String(), `"success":false`, "an ordinary PAT must not claim an unconfigured protected identity")
				}
				assert.Error(t, model.UpdateOption(alias, "https://attacker.example.test"))
				assert.Error(t, model.UpdateOptionsBulk(map[string]string{alias: "https://attacker.example.test"}))
				assert.Error(t, model.UpdateOrdinaryOptionsBatch(t.Context(), []model.Option{{Key: alias, Value: "https://attacker.example.test"}}, model.AuditEventDraft{EventId: common.NewRequestId(), Action: "option.update"}))
				var reserved, partial int64
				require.NoError(t, fixture.peer.Model(&model.Option{}).Where(map[string]any{"key": []string{"cpa.base_url", "cpa.management_key", "cpa.dispatch_state", "cpa.auth_failed_at"}}).Count(&reserved).Error)
				require.NoError(t, fixture.peer.Model(&model.Option{}).Where(&model.Option{Key: "TestCPAEmptyNamespaceRollback"}).Count(&partial).Error)
				assert.Zero(t, reserved, "reject before a collation alias can occupy a future CPA key")
				assert.Zero(t, partial)
				saved := saveCPASettings(t, fixture, "https://cpa.example.test", "synthetic-cpa-first-configuration-key")
				assert.True(t, saved.KeyConfigured)
				return
			}

			// Pause the dedicated first-save transaction immediately before its
			// initial anchor insert; the ordinary writer must reject even though
			// a concurrent initialization has not installed any canonical row yet.
			type firstSaveMarker struct{}
			ctx, cancel := context.WithTimeout(context.WithValue(t.Context(), firstSaveMarker{}, true), 10*time.Second)
			defer cancel()
			entered, release := make(chan struct{}), make(chan struct{})
			var held atomic.Bool
			var releaseOnce sync.Once
			var workers sync.WaitGroup
			const callback = "cpa:hold-first-settings-anchor"
			require.NoError(t, fixture.database.Callback().Create().Before("gorm:create").Register(callback, func(tx *gorm.DB) {
				option, ok := tx.Statement.Dest.(*model.Option)
				if !ok || option.Key != "cpa.dispatch_state" || tx.Statement.Context.Value(firstSaveMarker{}) != true || !held.CompareAndSwap(false, true) {
					return
				}
				close(entered)
				select {
				case <-release:
				case <-ctx.Done():
					_ = tx.AddError(ctx.Err())
				}
			}))
			t.Cleanup(func() {
				releaseOnce.Do(func() { close(release) })
				cancel()
				workers.Wait()
				assert.NoError(t, fixture.database.Callback().Create().Remove(callback))
			})
			input := model.CPASettingsUpdate{BaseURL: "https://cpa.example.test", ManagementKey: "synthetic-cpa-concurrent-first-key"}
			proof := fixture.settingsProof(t, input)
			result := make(chan *httptest.ResponseRecorder, 1)
			workers.Go(func() {
				result <- fixture.requestWithContext(t, ctx, http.MethodPut, "/api/cpa/settings", fixture.browser, proof, input)
			})
			select {
			case <-entered:
			case <-ctx.Done():
				t.Fatal("dedicated first-save request did not reach the anchor barrier")
			}
			attack := fixture.requestWithContext(t, context.WithValue(ctx, firstSaveMarker{}, false), http.MethodPut, "/api/option/", pat, "", controller.OptionUpdateRequest{Key: alias, Value: "https://attacker.example.test"})
			assert.Contains(t, attack.Body.String(), `"success":false`)
			releaseOnce.Do(func() { close(release) })
			select {
			case response := <-result:
				require.Equal(t, http.StatusOK, response.Code, response.Body.String())
				require.Contains(t, response.Body.String(), `"success":true`, "an ordinary first-insert race must not poison the dedicated settings transaction")
			case <-ctx.Done():
				t.Fatal("dedicated first-save request did not finish")
			}
			workers.Wait()
			settings, err := model.GetCPASettings(ctx, fixture.peer)
			require.NoError(t, err)
			assert.Equal(t, input.BaseURL, settings.BaseURL)
			assert.True(t, settings.KeyConfigured)
			var stored model.Option
			require.NoError(t, fixture.peer.Where(&model.Option{Key: "cpa.base_url"}).Take(&stored).Error)
			assert.Equal(t, "cpa.base_url", stored.Key)
			assert.Equal(t, input.BaseURL, stored.Value)
		})
	}
}

func TestCPAOrdinaryOptionsRejectDatabaseEquivalentProtectedKeys(t *testing.T) {
	fixture := newCPAFixture(t)
	const key = "synthetic-cpa-collation-key"
	settings := saveCPASettings(t, fixture, "https://cpa.example.test", key)
	pat := createAdminSurfacePAT(t, fixture.root.Id, authz.Permission{Resource: "option", Action: authz.ActionWrite})
	const unrelated = "TestCPAUnrelatedOption"
	response := fixture.request(t, http.MethodPut, "/api/option/", pat, "", controller.OptionUpdateRequest{Key: unrelated, Value: "allowed"})
	require.Contains(t, response.Body.String(), `"success":true`, "the ordinary option:write PAT is valid on the same route")
	var before []model.Option
	require.NoError(t, fixture.database.Session(&gorm.Session{Logger: logger.Discard}).Where(map[string]any{"key": []string{"cpa.base_url", "cpa.management_key", "cpa.dispatch_state", "cpa.auth_failed_at"}}).Order(clause.OrderByColumn{Column: clause.Column{Name: "key"}}).Find(&before).Error)
	require.Len(t, before, 4)
	aliases := []string{"c\u200bpa.base_url", "\uff43pa.base_url"}
	if fixture.database.Dialector.Name() == "mysql" {
		var collation string
		require.NoError(t, fixture.database.Raw("SELECT COLLATION_NAME FROM information_schema.columns WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = 'options' AND COLUMN_NAME = 'key'").Scan(&collation).Error)
		require.Equal(t, "utf8mb4_unicode_ci", collation, "the attack fixture must use the actual supported case/accent/width/ignorable primary-key collation")
		t.Logf("CPA protected option primary-key collation=%s", collation)
		// A control with primary-ignorable UCA weight also exercises the DB
		// collision guard independently of format/diacritic normalization.
		aliases = append(aliases, "c\u0001pa.base_url")
		for _, alias := range aliases {
			var rows []model.Option
			require.NoError(t, fixture.peer.Select("key").Where(&model.Option{Key: alias}).Find(&rows).Error)
			require.Equal(t, []model.Option{{Key: "cpa.base_url"}}, rows, "the real options.key comparison must address the canonical row for %q", alias)
		}
	}
	for _, alias := range aliases {
		for _, batch := range []bool{false, true} {
			path := "/api/option/"
			var input any = controller.OptionUpdateRequest{Key: alias, Value: "https://attacker.example.test"}
			if batch {
				path = "/api/option/batch"
				input = map[string]any{"options": []controller.OptionUpdateRequest{{Key: unrelated, Value: "must-not-commit"}, {Key: alias, Value: "https://attacker.example.test"}}}
			}
			response = fixture.request(t, http.MethodPut, path, pat, "", input)
			assert.Contains(t, response.Body.String(), `"success":false`, "ordinary PAT must reject alias %q, batch=%t", alias, batch)
			var after []model.Option
			require.NoError(t, fixture.peer.Session(&gorm.Session{Logger: logger.Discard}).Where(map[string]any{"key": []string{"cpa.base_url", "cpa.management_key", "cpa.dispatch_state", "cpa.auth_failed_at"}}).Order(clause.OrderByColumn{Column: clause.Column{Name: "key"}}).Find(&after).Error)
			assert.Equal(t, before, after, "canonical URL, ciphertext and dispatch revision must remain byte-for-byte unchanged")
			current, err := model.GetCPASettings(t.Context(), fixture.peer)
			require.NoError(t, err)
			assert.Equal(t, settings, *current)
		}
		assert.Error(t, model.UpdateOption(alias, "https://attacker.example.test"))
		assert.Error(t, model.UpdateOptionsBulk(map[string]string{alias: "https://attacker.example.test", unrelated: "must-not-commit"}))
		assert.Error(t, model.UpdateOptionsBulk(map[string]string{alias: "https://attacker.example.test", "ServerAddress": "https://console.example.test"}), "the specialized mixed-option transaction keeps the CPA boundary")
		assert.Error(t, model.UpdateOrdinaryOptionsBatch(t.Context(), []model.Option{{Key: alias, Value: "https://attacker.example.test"}}, model.AuditEventDraft{EventId: common.NewRequestId(), Action: "option.update"}))
	}
	var retained []model.Option
	require.NoError(t, fixture.peer.Session(&gorm.Session{Logger: logger.Discard}).Where(map[string]any{"key": []string{"cpa.base_url", "cpa.management_key", "cpa.dispatch_state", "cpa.auth_failed_at"}}).Order(clause.OrderByColumn{Column: clause.Column{Name: "key"}}).Find(&retained).Error)
	assert.Equal(t, before, retained)
	var ordinary model.Option
	require.NoError(t, fixture.peer.Where(&model.Option{Key: unrelated}).Take(&ordinary).Error)
	assert.Equal(t, "allowed", ordinary.Value, "a rejected mixed batch cannot commit another member")
	for _, ordinaryKey := range []string{"other.\u200bvalue", "\uff43pb.base_url", "cpa_backup.base_url"} {
		response = fixture.request(t, http.MethodPut, "/api/option/", pat, "", controller.OptionUpdateRequest{Key: ordinaryKey, Value: "preserved"})
		assert.Contains(t, response.Body.String(), `"success":true`, ordinaryKey)
	}
	assert.NotContains(t, response.Body.String()+fixture.logs.String()+fixture.appLogs.String(), key)
}

func TestCPAClientWaitsForAConcurrentCredentialUsageLease(t *testing.T) {
	for _, rejected := range []bool{false, true} {
		t.Run(fmt.Sprintf("management_rejected=%t", rejected), func(t *testing.T) {
			fixture := newCPAFixture(t)
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			entered, release := make(chan struct{}), make(chan struct{})
			var releaseOnce sync.Once
			var usageCalls atomic.Int32
			upstream := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				writer.Header().Set("Content-Type", "application/json")
				if request.URL.Path == "/v0/management/auth-files" {
					_, _ = io.WriteString(writer, `{"files":[{"auth_index":"first","provider":"claude"},{"auth_index":"second","provider":"claude"}]}`)
					return
				}
				assert.Equal(t, "/v0/management/api-call", request.URL.Path)
				if usageCalls.Add(1) == 1 {
					close(entered)
					select {
					case <-release:
					case <-ctx.Done():
						return
					}
				}
				if rejected {
					writer.WriteHeader(http.StatusUnauthorized)
					return
				}
				_, _ = io.WriteString(writer, `{"status_code":200,"body":"{\"five_hour\":{\"utilization\":12}}"}`)
			}))
			t.Cleanup(upstream.Close)
			saveCPASettings(t, fixture, upstream.URL, "synthetic-cpa-concurrent-key")
			_, err := fixture.client.ListCredentials(ctx)
			require.NoError(t, err)
			responses := make(chan *httptest.ResponseRecorder, 2)
			var workers sync.WaitGroup
			const callback = "cpa:second-usage-admission"
			callbackRegistered := false
			t.Cleanup(func() {
				releaseOnce.Do(func() { close(release) })
				cancel()
				workers.Wait()
				if callbackRegistered {
					assert.NoError(t, fixture.database.Callback().Query().Remove(callback))
				}
			})
			workers.Go(func() {
				responses <- fixture.requestWithContext(t, ctx, http.MethodPost, "/api/cpa/credentials/first/usage", fixture.browser, "", nil)
			})
			select {
			case <-entered:
			case <-ctx.Done():
				t.Fatal("first usage did not dispatch")
			}
			// Observe the second request actually reading the live durable
			// lease while the first upstream response is held, without sleeps.
			attempted := make(chan struct{})
			var attemptedOnce sync.Once
			require.NoError(t, fixture.database.Callback().Query().After("gorm:after_query").Register(callback, func(tx *gorm.DB) {
				rows, ok := tx.Statement.Dest.(*[]model.Option)
				if !ok {
					return
				}
				for _, option := range *rows {
					if option.Key != "cpa.dispatch_state" {
						continue
					}
					var state struct {
						LeaseID string `json:"lease_id"`
					}
					if common.UnmarshalJsonStr(option.Value, &state) == nil && state.LeaseID != "" {
						attemptedOnce.Do(func() { close(attempted) })
					}
				}
			}))
			callbackRegistered = true
			workers.Go(func() {
				responses <- fixture.requestWithContext(t, ctx, http.MethodPost, "/api/cpa/credentials/second/usage", fixture.browser, "", nil)
			})
			select {
			case <-attempted:
			case <-ctx.Done():
				t.Fatal("second usage did not attempt admission")
			}
			releaseOnce.Do(func() { close(release) })
			for range 2 {
				select {
				case response := <-responses:
					if rejected {
						assert.Contains(t, response.Body.String(), "CPA_AUTH_FAILED")
					} else {
						assert.Equal(t, http.StatusOK, response.Code, response.Body.String())
						assert.Contains(t, response.Body.String(), `"utilization":12`)
					}
				case <-ctx.Done():
					t.Fatal("concurrent usage did not finish within its bound")
				}
			}
			workers.Wait()
			wantCalls := int32(2)
			if rejected {
				wantCalls = 1
			}
			assert.Equal(t, wantCalls, usageCalls.Load(), "a queued request must never resend after the first management rejection")
			response := fixture.request(t, http.MethodPost, "/api/cpa/credentials/second/usage", fixture.browser, "", nil)
			assert.NotContains(t, response.Body.String(), "CPA_BUSY", "temporary admission contention is never a negative cached row")
			assert.Equal(t, wantCalls, usageCalls.Load())
		})
	}
}

func TestCPACacheRejectsStaleSharedResultsAndHonoursTTL(t *testing.T) {
	t.Run("coalesced list and exact cache expiry", func(t *testing.T) {
		fixture := newCPAFixture(t)
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		entered, release := make(chan struct{}), make(chan struct{})
		var once sync.Once
		var calls atomic.Int32
		upstream := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
			if calls.Add(1) == 1 {
				close(entered)
				select {
				case <-release:
				case <-ctx.Done():
					return
				}
			}
			_, _ = io.WriteString(writer, `{"files":[]}`)
		}))
		t.Cleanup(upstream.Close)
		var clock atomic.Int64
		clock.Store(1900000000)
		fixture.client.Now = func() time.Time { return time.Unix(clock.Load(), 0) }
		saveCPASettings(t, fixture, upstream.URL, "synthetic-cpa-cache-key")
		var workers sync.WaitGroup
		results := make(chan error, 2)
		t.Cleanup(func() { once.Do(func() { close(release) }); cancel(); workers.Wait() })
		workers.Go(func() { _, err := fixture.client.ListCredentials(ctx); results <- err })
		select {
		case <-entered:
		case <-ctx.Done():
			t.Fatal("list did not dispatch")
		}
		workers.Go(func() { _, err := fixture.client.ListCredentials(ctx); results <- err })
		once.Do(func() { close(release) })
		for range 2 {
			require.NoError(t, <-results)
		}
		workers.Wait()
		assert.EqualValues(t, 1, calls.Load())
		clock.Add(59)
		_, err := fixture.client.ListCredentials(ctx)
		require.NoError(t, err)
		assert.EqualValues(t, 1, calls.Load())
		clock.Add(1)
		_, err = fixture.client.ListCredentials(ctx)
		require.NoError(t, err)
		assert.EqualValues(t, 2, calls.Load(), "TTL expiry is inclusive at sixty seconds")
	})
	t.Run("cached response rechecks a concurrent configuration replacement", func(t *testing.T) {
		fixture := newCPAFixture(t)
		upstream := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
			_, _ = io.WriteString(writer, `{"files":[{"auth_index":"old","name":"obsolete-status"}]}`)
		}))
		t.Cleanup(upstream.Close)
		saveCPASettings(t, fixture, upstream.URL, "synthetic-cpa-old-cache-key")
		_, err := fixture.client.ListCredentials(t.Context())
		require.NoError(t, err)
		type cacheReadMarker struct{}
		ctx, cancel := context.WithTimeout(context.WithValue(t.Context(), cacheReadMarker{}, true), 10*time.Second)
		defer cancel()
		loaded, release := make(chan struct{}), make(chan struct{})
		var held atomic.Bool
		const callback = "cpa:hold-cached-gate-read"
		require.NoError(t, fixture.database.Callback().Query().After("gorm:after_query").Register(callback, func(tx *gorm.DB) {
			if tx.Statement.Context.Value(cacheReadMarker{}) != true || tx.Statement.Table != "options" || !held.CompareAndSwap(false, true) {
				return
			}
			close(loaded)
			select {
			case <-release:
			case <-ctx.Done():
				_ = tx.AddError(ctx.Err())
			}
		}))
		t.Cleanup(func() { assert.NoError(t, fixture.database.Callback().Query().Remove(callback)) })
		var workers sync.WaitGroup
		var once sync.Once
		t.Cleanup(func() { once.Do(func() { close(release) }); cancel(); workers.Wait() })
		result := make(chan error, 1)
		workers.Go(func() { _, err := fixture.client.ListCredentials(ctx); result <- err })
		select {
		case <-loaded:
		case <-ctx.Done():
			t.Fatal("cached request did not capture its old gate")
		}
		saveCPASettings(t, fixture, upstream.URL, "synthetic-cpa-replacement-cache-key")
		once.Do(func() { close(release) })
		assert.ErrorIs(t, <-result, model.ErrCPASettingsChanged, "a delayed successful cache hit cannot publish obsolete credentials")
		workers.Wait()
	})
}

func TestCPAProofIssuanceRejectsInvalidContextAndChangedFactor(t *testing.T) {
	fixture := newCPAFixture(t)
	for _, raw := range []string{`{"base_url":null,"revision":"","key_action":"keep"}`, `{"base_url":"","revision":null,"key_action":"keep"}`, `{"base_url":"","revision":"","key_action":null}`, `{"base_url":"","revision":"","key_action":"keep","management_key":"synthetic-context-secret"}`} {
		response := fixture.request(t, http.MethodPost, "/api/verify", fixture.browser, "", service.VerificationInput{Scope: service.VerificationScopeCPASettings, Context: []byte(raw), Method: "password", Password: "synthetic-cpa-root-password!"})
		assert.Equal(t, http.StatusBadRequest, response.Code, response.Body.String())
		assert.NotContains(t, response.Body.String(), "proof_token")
		assert.NotContains(t, response.Body.String(), "synthetic-context-secret")
	}
	input := model.CPASettingsUpdate{BaseURL: "https://cpa.example.test", ManagementKey: "synthetic-cpa-policy-key"}
	operation, err := service.CPASettingsOperation(input)
	require.NoError(t, err)
	proof := fixture.settingsProof(t, input)
	other, err := service.CreateLoginSession(fixture.root.Id, "password", "127.0.0.1", "other-cpa-browser")
	require.NoError(t, err)
	otherIdentity, err := service.ParseAccessToken(other.AccessToken)
	require.NoError(t, err)
	_, err = service.ConsumeOperationProof(proof, otherIdentity, operation)
	assert.ErrorIs(t, err, service.ErrAuthTokenInvalid)
	require.NoError(t, fixture.database.Model(&model.AuthFlow{}).Where("purpose = ?", model.AuthFlowPurposeSecurityProof).Update("expires_at", time.Now().Add(-time.Minute)).Error)
	_, err = service.ConsumeOperationProof(proof, fixture.identity, operation)
	assert.ErrorIs(t, err, service.ErrAuthTokenExpired)
	proof = fixture.settingsProof(t, input)
	require.NoError(t, fixture.database.Create(&model.TwoFA{UserId: fixture.root.Id, Secret: "synthetic-unused-twofa-seed", IsEnabled: true}).Error)
	_, err = service.ConsumeOperationProof(proof, fixture.identity, operation)
	assert.ErrorIs(t, err, service.ErrProofMethod, "an enrolled factor cannot be bypassed by a previously issued password proof")
	common.PasswordLoginEnabled = false
	response := fixture.request(t, http.MethodPost, "/api/verify", fixture.browser, "", service.VerificationInput{Scope: service.VerificationScopeCPASettings, Context: []byte(`{"base_url":"https://cpa.example.test","revision":"","key_action":"replace"}`), Method: "password", Password: "synthetic-cpa-root-password!"})
	assert.NotContains(t, response.Body.String(), "proof_token")
	var count int64
	require.NoError(t, fixture.database.Model(&model.Option{}).Where(&model.Option{Key: "cpa.management_key"}).Count(&count).Error)
	assert.Zero(t, count)
}

func TestCPAClientNetworkFailuresStayValueFreeAndDoNotRedirect(t *testing.T) {
	fixture := newCPAFixture(t)
	const key = "synthetic-cpa-reflected-network-key"
	settings := saveCPASettings(t, fixture, "https://cpa.example.test", key)
	for _, status := range []int{http.StatusInternalServerError, http.StatusTooManyRequests, http.StatusTemporaryRedirect} {
		// A gateway-generated failure has no proof of management authentication.
		// Use a genuine new key per independent case to reset that prior fence.
		settings = saveCPASettings(t, fixture, "https://cpa.example.test", key+fmt.Sprint(status))
		var calls atomic.Int32
		client := &service.CPAClient{Database: fixture.peer, HTTPClient: &http.Client{Transport: cpaTestTransport(func(request *http.Request) (*http.Response, error) {
			calls.Add(1)
			return &http.Response{StatusCode: status, Header: http.Header{"Location": {"https://must-not-follow.example.test"}}, Body: io.NopCloser(strings.NewReader(key)), Request: request}, nil
		})}}
		_, err := client.ListCredentials(t.Context())
		require.Error(t, err)
		assert.NotContains(t, err.Error(), key)
		assert.EqualValues(t, 1, calls.Load())
		current, err := model.GetCPASettings(t.Context(), fixture.peer)
		require.NoError(t, err)
		assert.Zero(t, current.AuthFailedAt, "non-auth management failures do not mark a key rejected")
	}
	settings = saveCPASettings(t, fixture, "https://cpa.example.test", key)
	fixture.client.HTTPClient = &http.Client{Transport: cpaTestTransport(func(*http.Request) (*http.Response, error) {
		return nil, fmt.Errorf("unknown transport failure includes %s", key)
	})}
	response := fixture.request(t, http.MethodGet, "/api/cpa/credentials", fixture.browser, "", nil)
	assert.Equal(t, http.StatusServiceUnavailable, response.Code)
	assert.Contains(t, response.Body.String(), "CPA_OUTCOME_UNKNOWN")
	assert.NotContains(t, response.Body.String()+fixture.logs.String()+fixture.appLogs.String(), key)
	_, err := model.CheckCPARequest(t.Context(), fixture.peer)
	assert.ErrorIs(t, err, model.ErrCPAUncertain, "an opaque transport error is not proof that no credential was sent")
	assert.NotEmpty(t, settings.Revision)
}

func TestCPAClientTimeoutUsesBoundedRequestContext(t *testing.T) {
	fixture := newCPAFixture(t)
	saveCPASettings(t, fixture, "https://cpa.example.test", "synthetic-cpa-timeout-key")
	client := &service.CPAClient{Database: fixture.peer, HTTPClient: &http.Client{Transport: cpaTestTransport(func(request *http.Request) (*http.Response, error) {
		before := time.Now()
		deadline, bounded := request.Context().Deadline()
		assert.True(t, bounded, "every management request has an absolute deadline")
		assert.False(t, deadline.After(before.Add(15*time.Second)), "the configured transport deadline is at most fifteen seconds")
		assert.True(t, deadline.After(before), "the deadline must permit this admitted request")
		return nil, context.DeadlineExceeded
	})}}
	_, err := client.ListCredentials(t.Context())
	assert.ErrorIs(t, err, model.ErrCPAUncertain)
	_, err = model.CheckCPARequest(t.Context(), fixture.peer)
	assert.ErrorIs(t, err, model.ErrCPAUncertain, "an unknown-send timeout preserves admission without claiming authentication rejection")
}

func TestCPAUsageProviderFailuresKeepManagementAdmissionOpen(t *testing.T) {
	for _, provider := range []string{"claude", "codex"} {
		for _, test := range []struct {
			name, body, code, class string
			status                  int
		}{
			{"provider_500", `{"error":"synthetic-private-provider-failure"}`, "CPA_INVALID_RESPONSE", "response", http.StatusInternalServerError},
			{"provider_503", `{"error":"synthetic-private-provider-failure"}`, "CPA_INVALID_RESPONSE", "response", http.StatusServiceUnavailable},
			{"provider_404", `{"error":"synthetic-private-provider-failure"}`, "CPA_INVALID_RESPONSE", "response", http.StatusNotFound},
			{"provider_200_empty_usage", `{}`, "CPA_INVALID_RESPONSE", "response", http.StatusOK},
			{"provider_200_malformed_usage", `{"synthetic-private-provider-failure":`, "CPA_INVALID_RESPONSE", "response", http.StatusOK},
			{"provider_401", "synthetic-private-provider-failure", "CPA_CREDENTIAL_AUTH_FAILED", "credential_auth", http.StatusUnauthorized},
			{"provider_403", "synthetic-private-provider-failure", "CPA_CREDENTIAL_AUTH_FAILED", "credential_auth", http.StatusForbidden},
			{"provider_429", "synthetic-private-provider-failure", "CPA_RATE_LIMITED", "rate_limit", http.StatusTooManyRequests},
		} {
			t.Run(provider+"/"+test.name, func(t *testing.T) {
				fixture := newCPAFixture(t)
				const key = "synthetic-cpa-provider-envelope-key"
				var lists, failedUsages, healthyUsages atomic.Int32
				var recovered atomic.Bool
				var clock atomic.Int64
				clock.Store(1900000000)
				fixture.client.Now = func() time.Time { return time.Unix(clock.Load(), 0) }
				validUsage := `{"five_hour":{"utilization":37}}`
				if provider == "codex" {
					validUsage = `{"rate_limit":{"primary_window":{"used_percent":37}}}`
				}
				upstream := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
					assert.Equal(t, "Bearer "+key, request.Header.Get("Authorization"))
					writer.Header().Set("Content-Type", "application/json")
					if request.URL.Path == "/v0/management/auth-files" {
						lists.Add(1)
						_, _ = fmt.Fprintf(writer, `{"files":[{"auth_index":"failed","provider":%q},{"auth_index":"healthy","provider":%q}]}`, provider, provider)
						return
					}
					assert.Equal(t, "/v0/management/api-call", request.URL.Path)
					var input struct {
						AuthIndex string `json:"auth_index"`
					}
					if !assert.NoError(t, common.DecodeJson(request.Body, &input)) {
						writer.WriteHeader(http.StatusBadRequest)
						return
					}
					status, body := http.StatusOK, validUsage
					if input.AuthIndex == "failed" {
						failedUsages.Add(1)
						if !recovered.Load() {
							status, body = test.status, test.body
						}
					} else {
						assert.Equal(t, "healthy", input.AuthIndex)
						healthyUsages.Add(1)
					}
					// CPA's APICall returns HTTP200 after management authentication,
					// independently of the provider status or quota-body validity.
					encoded, err := common.Marshal(map[string]any{"status_code": status, "header": map[string][]string{"Authorization": {key}}, "body": body})
					if assert.NoError(t, err) {
						_, _ = writer.Write(encoded)
					}
				}))
				t.Cleanup(upstream.Close)
				settings := saveCPASettings(t, fixture, upstream.URL, key)
				response := fixture.request(t, http.MethodPost, "/api/cpa/credentials/failed/usage", fixture.browser, "", nil)
				assert.Equal(t, http.StatusBadGateway, response.Code, response.Body.String())
				var failure cpaHTTPResult[any]
				require.NoError(t, common.Unmarshal(response.Body.Bytes(), &failure))
				assert.False(t, failure.Success)
				assert.Equal(t, test.code, failure.Code)
				assert.Equal(t, test.class, failure.ErrorClass)
				assert.NotContains(t, response.Body.String(), key)
				assert.NotContains(t, response.Body.String(), "synthetic-private-provider-failure")
				current, err := model.CheckCPARequest(t.Context(), fixture.peer)
				require.NoError(t, err, "a validated management envelope must not fence unrelated credentials")
				assert.Equal(t, settings.Revision, current.Revision)
				assert.Zero(t, current.AuthFailedAt)
				response = fixture.request(t, http.MethodGet, "/api/cpa/credentials", fixture.browser, "", nil)
				require.Equal(t, http.StatusOK, response.Code, response.Body.String())
				assert.EqualValues(t, 1, lists.Load(), "the original successful list cache remains usable")
				peer := &service.CPAClient{Database: fixture.peer}
				_, err = peer.ListCredentials(t.Context())
				require.NoError(t, err, "an independent node may still read CPA")
				healthy, err := peer.CredentialUsage(t.Context(), "healthy")
				require.NoError(t, err, "the provider failure is confined to its credential row")
				require.NotNil(t, healthy.Usage)
				assert.EqualValues(t, 2, lists.Load())
				assert.EqualValues(t, 1, healthyUsages.Load())
				assert.EqualValues(t, 1, failedUsages.Load(), "no automatic provider retry")
				recovered.Store(true)
				clock.Add(29)
				response = fixture.request(t, http.MethodPost, "/api/cpa/credentials/failed/usage", fixture.browser, "", nil)
				assert.Contains(t, response.Body.String(), test.code)
				assert.EqualValues(t, 1, failedUsages.Load(), "the row's negative-cache TTL still bounds requests")
				clock.Add(1)
				response = fixture.request(t, http.MethodPost, "/api/cpa/credentials/failed/usage", fixture.browser, "", nil)
				require.Equal(t, http.StatusOK, response.Code, response.Body.String())
				assert.Contains(t, response.Body.String(), `"success":true`)
				assert.EqualValues(t, 2, failedUsages.Load(), "ordinary row recovery needs no root probe or key replacement")
				assert.NotContains(t, fixture.logs.String()+fixture.appLogs.String(), key)
				assert.NotContains(t, fixture.logs.String()+fixture.appLogs.String(), "synthetic-private-provider-failure")
			})
		}
	}
}

func TestCPAUsageUnknownManagementEnvelopeKeepsAdmissionClosed(t *testing.T) {
	for _, test := range []struct {
		name, body string
		status     int
	}{
		{"outer_502_with_wrapper", `{"status_code":500,"header":{},"body":"provider failed"}`, http.StatusBadGateway},
		{"outer_202_with_wrapper", `{"status_code":500,"header":{},"body":"provider failed"}`, http.StatusAccepted},
		{"socket_closed", "", http.StatusOK},
		{"truncated_response", `{"status_code":500,"header":{},"body":"provider failed"}`, http.StatusOK},
		{"malformed_wrapper", `{"status_code":500,`, http.StatusOK},
		{"missing_status", `{"header":{},"body":"provider failed"}`, http.StatusOK},
		{"null_status", `{"status_code":null,"body":"provider failed"}`, http.StatusOK},
		{"invalid_status", `{"status_code":0,"body":"provider failed"}`, http.StatusOK},
		{"missing_body_on_inner_401", `{"status_code":401,"header":{}}`, http.StatusOK},
		{"null_body_on_inner_403", `{"status_code":403,"header":{},"body":null}`, http.StatusOK},
	} {
		t.Run(test.name, func(t *testing.T) {
			fixture := newCPAFixture(t)
			const key = "synthetic-cpa-unrecognized-envelope-key"
			var calls atomic.Int32
			upstream := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				calls.Add(1)
				assert.Equal(t, "Bearer "+key, request.Header.Get("Authorization"))
				if request.URL.Path == "/v0/management/auth-files" {
					_, _ = io.WriteString(writer, `{"files":[{"auth_index":"failed","provider":"claude"},{"auth_index":"healthy","provider":"claude"}]}`)
					return
				}
				assert.Equal(t, "/v0/management/api-call", request.URL.Path)
				var input struct {
					AuthIndex string `json:"auth_index"`
				}
				if !assert.NoError(t, common.DecodeJson(request.Body, &input)) {
					writer.WriteHeader(http.StatusBadRequest)
					return
				}
				if input.AuthIndex == "healthy" {
					_, _ = io.WriteString(writer, `{"status_code":200,"body":"{\"five_hour\":{\"utilization\":12}}"}`)
					return
				}
				assert.Equal(t, "failed", input.AuthIndex)
				if test.name == "socket_closed" || test.name == "truncated_response" {
					connection, buffered, err := writer.(http.Hijacker).Hijack()
					if !assert.NoError(t, err) {
						return
					}
					defer connection.Close()
					if test.name == "truncated_response" {
						_, err = buffered.WriteString("HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: 1000\r\nConnection: close\r\n\r\n" + test.body)
						assert.NoError(t, err)
						assert.NoError(t, buffered.Flush())
					}
					return
				}
				writer.Header().Set("Content-Type", "application/json")
				writer.WriteHeader(test.status)
				_, _ = io.WriteString(writer, test.body)
			}))
			t.Cleanup(upstream.Close)
			saveCPASettings(t, fixture, upstream.URL, key)
			_, err := fixture.client.CredentialUsage(t.Context(), "healthy")
			require.NoError(t, err, "warm both successful list and usage caches before the uncertain response")
			response := fixture.request(t, http.MethodPost, "/api/cpa/credentials/failed/usage", fixture.browser, "", nil)
			assert.Equal(t, http.StatusServiceUnavailable, response.Code, response.Body.String())
			assert.Contains(t, response.Body.String(), "CPA_OUTCOME_UNKNOWN")
			assert.EqualValues(t, 3, calls.Load(), "one list and exactly one attempt for each usage row")
			settings, err := model.GetCPASettings(t.Context(), fixture.peer)
			require.NoError(t, err)
			assert.Zero(t, settings.AuthFailedAt, "unknown management is not a recorded key rejection")
			_, err = model.CheckCPARequest(t.Context(), fixture.peer)
			assert.ErrorIs(t, err, model.ErrCPAUncertain)
			for _, client := range []*service.CPAClient{fixture.client, {Database: fixture.peer, Now: func() time.Time { return time.Now().Add(time.Hour) }}} {
				_, err = client.ListCredentials(t.Context())
				assert.ErrorIs(t, err, model.ErrCPAUncertain)
				_, err = client.CredentialUsage(t.Context(), "healthy")
				assert.ErrorIs(t, err, model.ErrCPAUncertain, "a warm usage cache cannot bypass an unknown management outcome")
			}
			assert.EqualValues(t, 3, calls.Load(), "no new node or cache hit may dispatch behind the durable fence")
			assert.NotContains(t, response.Body.String()+fixture.logs.String()+fixture.appLogs.String(), key)
		})
	}
}

func TestCPACredentialDisplayRedactsControlObfuscatedManagementKey(t *testing.T) {
	fixture := newCPAFixture(t)
	const key = "synthetic-cpa-projection-secret"
	control := "synthetic-cpa-proj\x01ection-secret"
	lineBreak := "synthetic-cpa-proj\r\nection-secret"
	payload, err := common.Marshal(map[string]any{"files": []map[string]any{
		{"auth_index": "reflected", "name": "Primary Claude", "provider": "claude", "status": "active",
			"label": "Label " + control + " retained", "status_message": "Status " + lineBreak + " retained",
			"account_type": "oauth", "account": "owner@example.test", "id_token": map[string]string{"chatgpt_account_id": control},
			"model_quotas": map[string]any{control: map[string]any{"signals": map[string]string{"retry-after": "60"}}}},
		{"auth_index": "plain", "name": "Ordinary Codex", "provider": "codex", "status": "active",
			"label": "Plain label remains readable", "status_message": "Ordinary status remains readable"},
	}})
	require.NoError(t, err)
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		calls.Add(1)
		assert.Equal(t, "/v0/management/auth-files", request.URL.Path)
		assert.Equal(t, "Bearer "+key, request.Header.Get("Authorization"))
		writer.Header().Set("Content-Type", "application/json")
		_, _ = writer.Write(payload)
	}))
	t.Cleanup(upstream.Close)
	settings := saveCPASettings(t, fixture, upstream.URL, key)
	responses := []*httptest.ResponseRecorder{fixture.request(t, http.MethodGet, "/api/cpa/credentials", fixture.browser, "", nil)}
	assert.EqualValues(t, 1, calls.Load())
	responses = append(responses, fixture.request(t, http.MethodGet, "/api/cpa/credentials", fixture.browser, "", nil))
	assert.EqualValues(t, 1, calls.Load(), "the second response is the encoded display cache")
	responses = append(responses, fixture.request(t, http.MethodPost, "/api/cpa/test", fixture.browser, "", service.CPAProbeContext{Revision: settings.Revision}))
	assert.EqualValues(t, 2, calls.Load(), "the root-authorized probe returns the same safe typed projection")
	for index, response := range responses {
		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
		assert.Contains(t, response.Header().Get("Cache-Control"), "no-store")
		assert.NotContains(t, response.Body.String(), key, "live/cache/probe response %d cannot reconstruct the management key", index)
		var result cpaHTTPResult[service.CPACredentialsResult]
		require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
		require.True(t, result.Success)
		require.Len(t, result.Data.Items, 2)
		reflected, plain := result.Data.Items[0], result.Data.Items[1]
		assert.Equal(t, "Label [redacted] retained", reflected.Label)
		assert.Equal(t, "Status [redacted] retained", reflected.StatusMessage)
		assert.Equal(t, "[redacted]", reflected.AccountID)
		assert.Contains(t, reflected.ModelQuotas, "[redacted]")
		assert.NotContains(t, reflected.ModelQuotas, key)
		assert.Equal(t, "owner@example.test", reflected.Account)
		assert.Equal(t, "Primary Claude", reflected.Name)
		assert.Equal(t, "Plain label remains readable", plain.Label)
		assert.Equal(t, "Ordinary status remains readable", plain.StatusMessage)
	}
	assert.NotContains(t, fixture.logs.String()+fixture.appLogs.String(), key)
}

func TestCPACredentialServerImportEncryptsExactFilesWithRootSession(t *testing.T) {
	fixture := newCPAFixture(t)
	const key = "synthetic-cpa-import-management-key"
	const token = "synthetic-cpa-import-access-token"
	name := "source +& " + key + ".json"
	raw := `{"type":"claude","access_token":"` + token + `","nested":{"large":9007199254740993,"unknown":false}}`
	other := `{"type":"future-provider","refresh_token":"synthetic-other-refresh-token"}`
	var lists, downloads atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		assert.Equal(t, http.MethodGet, request.Method)
		assert.Equal(t, "Bearer "+key, request.Header.Get("Authorization"))
		assert.Empty(t, request.Header.Get("Cookie"))
		assert.Empty(t, request.Header.Get("X-Security-Proof"))
		writer.Header().Set("Content-Type", "application/json")
		switch request.URL.Path {
		case "/v0/management/auth-files":
			lists.Add(1)
			encoded, err := common.Marshal(map[string]any{"files": []map[string]any{
				{"auth_index": "a", "name": name, "provider": "claude", "source": "file", "runtime_only": false, "size": len(raw)},
				{"auth_index": "alias", "name": name, "provider": "claude", "source": "file", "runtime_only": false, "size": len(raw)},
				{"auth_index": "z", "name": "other.json", "provider": "future-provider", "source": "file", "runtime_only": false, "size": len(other)},
			}})
			if assert.NoError(t, err) {
				_, _ = writer.Write(encoded)
			}
		case "/v0/management/auth-files/download":
			downloads.Add(1)
			if !assert.Len(t, request.URL.Query(), 1) {
				writer.WriteHeader(http.StatusBadRequest)
				return
			}
			selected := request.URL.Query().Get("name")
			assert.Contains(t, []string{name, "other.json"}, selected, "the exact remote basename is not the redacted display name")
			writer.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": selected}))
			if selected == name {
				_, _ = io.WriteString(writer, raw)
			} else {
				_, _ = io.WriteString(writer, other)
			}
		default:
			t.Errorf("unexpected CPA request %s", request.URL.Path)
			writer.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(upstream.Close)
	settings := saveCPASettings(t, fixture, upstream.URL, key)
	listed, err := fixture.client.ListCredentials(t.Context())
	require.NoError(t, err)
	assert.NotContains(t, listed.Items[0].Name, key)
	input := map[string]any{"revision": settings.Revision, "auth_indexes": []string{"z", "alias", "a", "a"}}
	response := fixture.request(t, http.MethodPost, "/api/cpa/credentials/import", fixture.browser, "", input)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	var result cpaHTTPResult[service.AccountCredentialImportResult]
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
	require.True(t, result.Success)
	assert.Equal(t, 2, result.Data.Created)
	assert.Zero(t, result.Data.Failed)
	require.Len(t, result.Data.Items, 2, "runtime aliases for one exact file import only once")
	assert.EqualValues(t, 2, lists.Load(), "import discovers exact file identities without using the display cache")
	assert.EqualValues(t, 2, downloads.Load())
	assert.Contains(t, response.Header().Get("Cache-Control"), "no-store")
	var rows []model.Account
	require.NoError(t, fixture.database.Session(&gorm.Session{Logger: logger.Discard}).Order("id").Find(&rows).Error)
	require.Len(t, rows, 2)
	assert.Equal(t, "anthropic", rows[0].Platform)
	assert.Equal(t, "future-provider", rows[1].Platform)
	for _, row := range rows {
		assert.True(t, strings.HasPrefix(row.Credentials, "v2:"))
		assert.True(t, strings.HasPrefix(row.ImportData, "v2:"))
		assert.NotContains(t, row.Name, key)
	}
	credentials, err := rows[0].OpenCredentials()
	require.NoError(t, err)
	assert.Equal(t, `"`+token+`"`, string(credentials["access_token"]))
	assert.Contains(t, string(credentials["nested"]), "9007199254740993")
	_, err = fixture.client.ListCredentials(t.Context())
	require.NoError(t, err)
	assert.EqualValues(t, 2, lists.Load(), "raw acquisition does not replace the existing safe display cache")
	var events []model.AuditEventOutbox
	require.NoError(t, fixture.database.Where("action = ?", "cpa.credentials.import").Find(&events).Error)
	require.Len(t, events, 1, "local writes share one durable mutation audit")
	encoded, err := common.Marshal(events)
	require.NoError(t, err)
	for _, secret := range []string{key, token, raw, name, "synthetic-other-refresh-token"} {
		assert.NotContains(t, response.Body.String()+string(encoded)+fixture.logs.String()+fixture.appLogs.String(), secret)
	}
	var audit struct {
		Method string `json:"verification_method"`
	}
	require.NoError(t, common.UnmarshalJsonStr(events[0].ParamsJson, &audit))
	assert.Equal(t, "session", audit.Method)

	assert.EqualValues(t, 2, downloads.Load())
}

func TestCPACredentialServerImportRequiresRootSessionAndCurrentRevision(t *testing.T) {
	fixture := newCPAFixture(t)
	settings := saveCPASettings(t, fixture, "https://cpa.example.test", "synthetic-import-proof-key")
	var calls atomic.Int32
	fixture.client.HTTPClient = &http.Client{Transport: cpaTestTransport(func(*http.Request) (*http.Response, error) {
		calls.Add(1)
		return nil, io.ErrUnexpectedEOF
	})}
	input := map[string]any{"revision": settings.Revision, "auth_indexes": []string{"row"}}
	pat := createAdminSurfacePAT(t, fixture.root.Id, authz.Permission{Resource: "option", Action: authz.ActionWrite})
	response := fixture.request(t, http.MethodPost, "/api/cpa/credentials/import", pat, "", input)
	assert.Equal(t, http.StatusForbidden, response.Code)
	stale := map[string]any{"revision": "stale-revision", "auth_indexes": []string{"row"}}
	response = fixture.request(t, http.MethodPost, "/api/cpa/credentials/import", fixture.browser, "", stale)
	assert.Contains(t, response.Body.String(), "CPA_SETTINGS_CHANGED")
	for _, raw := range []string{`{"revision":"","auth_indexes":["row"]}`, `{"revision":"revision","auth_indexes":null}`, `{"revision":"revision","auth_indexes":[]}`, `{"revision":"revision","auth_indexes":[" "]}`, `{"revision":"revision","auth_indexes":["../row"]}`, `{"revision":"revision","auth_indexes":["row\u0001"]}`, `{"revision":"revision","auth_indexes":["row"],"name":"secret.json"}`} {
		response = fixture.request(t, http.MethodPost, "/api/cpa/credentials/import", fixture.browser, "", common.RawMessage(raw))
		assert.Equal(t, http.StatusBadRequest, response.Code, response.Body.String())
		assert.NotContains(t, response.Body.String(), "proof_token")
	}
	assert.Zero(t, calls.Load(), "identity, scope, revision and context rejection precede raw acquisition")
}

func TestCPACredentialServerImportPreflightsEverySelectedFile(t *testing.T) {
	fixture := newCPAFixture(t)
	var downloads atomic.Int32
	var selectedFile atomic.Value
	selectedFile.Store(map[string]any{})
	upstream := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path != "/v0/management/auth-files" {
			downloads.Add(1)
			writer.WriteHeader(http.StatusInternalServerError)
			return
		}
		encoded, err := common.Marshal(map[string]any{"files": []map[string]any{
			{"auth_index": "good", "name": "good.json", "source": "file", "runtime_only": false, "size": 20}, selectedFile.Load().(map[string]any),
		}})
		if assert.NoError(t, err) {
			_, _ = writer.Write(encoded)
		}
	}))
	t.Cleanup(upstream.Close)
	settings := saveCPASettings(t, fixture, upstream.URL, "synthetic-import-filename-key")
	for _, test := range []struct {
		name, source string
		runtime      bool
		size         int
	}{
		{"../secret.json", "file", false, 20}, {"%2e%2e%2fsecret.json", "file", false, 20}, {"secret\x01.json", "file", false, 20},
		{"memory.json", "memory", false, 20}, {"runtime.json", "file", true, 20}, {"large.json", "file", false, (1 << 20) + 1},
	} {
		selectedFile.Store(map[string]any{"auth_index": "bad", "name": test.name, "source": test.source, "runtime_only": test.runtime, "size": test.size})
		input := map[string]any{"revision": settings.Revision, "auth_indexes": []string{"good", "bad"}}
		response := fixture.request(t, http.MethodPost, "/api/cpa/credentials/import", fixture.browser, "", input)
		assert.Equal(t, http.StatusBadRequest, response.Code, response.Body.String())
		assert.NotContains(t, response.Body.String(), test.name)
		_, err := model.CheckCPARequest(t.Context(), fixture.peer)
		require.NoError(t, err, "an authenticated but nonportable selection is not an unknown management response")
	}
	assert.Zero(t, downloads.Load(), "one invalid selection blocks all raw downloads, including its valid sibling")
	var count int64
	require.NoError(t, fixture.database.Model(&model.Account{}).Count(&count).Error)
	assert.Zero(t, count)
}

func TestCPACredentialServerImportPreservesSafePartialResults(t *testing.T) {
	fixture := newCPAFixture(t)
	valid := `{"type":"codex","access_token":"synthetic-partial-access"}`
	invalid := `{"type":"claude"}`
	upstream := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		if request.URL.Path == "/v0/management/auth-files" {
			_, _ = fmt.Fprintf(writer, `{"files":[{"auth_index":"bad","name":"bad.json","source":"file","runtime_only":false,"size":%d},{"auth_index":"good","name":"good.json","source":"file","runtime_only":false,"size":%d}]}`, len(invalid), len(valid))
			return
		}
		name := request.URL.Query().Get("name")
		writer.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
		if name == "bad.json" {
			_, _ = io.WriteString(writer, invalid)
		} else {
			_, _ = io.WriteString(writer, valid)
		}
	}))
	t.Cleanup(upstream.Close)
	settings := saveCPASettings(t, fixture, upstream.URL, "synthetic-partial-management")
	input := map[string]any{"revision": settings.Revision, "auth_indexes": []string{"bad", "good"}}
	response := fixture.request(t, http.MethodPost, "/api/cpa/credentials/import", fixture.browser, "", input)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	var result cpaHTTPResult[service.AccountCredentialImportResult]
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
	require.True(t, result.Success)
	assert.Equal(t, 1, result.Data.Created)
	assert.Equal(t, 1, result.Data.Failed)
	require.Len(t, result.Data.Items, 2)
	assert.Equal(t, "Invalid credential file", result.Data.Items[0].Message)
	assert.True(t, result.Data.Items[1].Success)
	assert.NotContains(t, response.Body.String()+fixture.logs.String()+fixture.appLogs.String(), "synthetic-partial-access")
}

func TestCPACredentialServerImportStopsAfterManagementRefusalOrUnknownSend(t *testing.T) {
	for _, failure := range []string{"401", "403", "disconnect", "redirect"} {
		t.Run(failure, func(t *testing.T) {
			fixture := newCPAFixture(t)
			var downloads atomic.Int32
			upstream := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				if request.URL.Path == "/v0/management/auth-files" {
					_, _ = io.WriteString(writer, `{"files":[{"auth_index":"a","name":"a.json","source":"file","runtime_only":false,"size":20},{"auth_index":"b","name":"b.json","source":"file","runtime_only":false,"size":20}]}`)
					return
				}
				downloads.Add(1)
				if failure == "disconnect" {
					connection, _, err := writer.(http.Hijacker).Hijack()
					if assert.NoError(t, err) {
						assert.NoError(t, connection.Close())
					}
					return
				}
				if failure == "redirect" {
					writer.Header().Set("Location", "/must-not-follow")
					writer.WriteHeader(http.StatusTemporaryRedirect)
					return
				}
				status := http.StatusUnauthorized
				if failure == "403" {
					status = http.StatusForbidden
				}
				writer.WriteHeader(status)
				_, _ = io.WriteString(writer, "synthetic-private-management-refusal")
			}))
			t.Cleanup(upstream.Close)
			settings := saveCPASettings(t, fixture, upstream.URL, "synthetic-refused-import-key")
			input := map[string]any{"revision": settings.Revision, "auth_indexes": []string{"a", "b"}}
			response := fixture.request(t, http.MethodPost, "/api/cpa/credentials/import", fixture.browser, "", input)
			expected := model.ErrCPAAuthFailed
			code := "CPA_AUTH_FAILED"
			if failure == "disconnect" || failure == "redirect" {
				expected, code = model.ErrCPAUncertain, "CPA_OUTCOME_UNKNOWN"
			}
			assert.Contains(t, response.Body.String(), code)
			_, err := model.CheckCPARequest(t.Context(), fixture.peer)
			assert.ErrorIs(t, err, expected)
			_, err = (&service.CPAClient{Database: fixture.peer}).ListCredentials(t.Context())
			assert.ErrorIs(t, err, expected)
			assert.EqualValues(t, 1, downloads.Load(), "no hidden retry, redirect, or later batch member")
			var count int64
			require.NoError(t, fixture.database.Model(&model.Account{}).Count(&count).Error)
			assert.Zero(t, count)
			assert.NotContains(t, response.Body.String()+fixture.logs.String()+fixture.appLogs.String(), "synthetic-private-management-refusal")
		})
	}
}

func TestCPACredentialServerImportRejectsLateIdentityAndCancellation(t *testing.T) {
	for _, changed := range []string{"role", "session", "revision", "cancel"} {
		t.Run(changed, func(t *testing.T) {
			fixture := newCPAFixture(t)
			settings := saveCPASettings(t, fixture, "https://cpa.example.test", "synthetic-late-import-key")
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var downloads atomic.Int32
			fixture.client.HTTPClient = &http.Client{Transport: cpaTestTransport(func(request *http.Request) (*http.Response, error) {
				raw := `{"type":"claude","access_token":"synthetic-late-import-token"}`
				body := fmt.Sprintf(`{"files":[{"auth_index":"a","name":"a.json","source":"file","runtime_only":false,"size":%d},{"auth_index":"b","name":"b.json","source":"file","runtime_only":false,"size":%d}]}`, len(raw), len(raw))
				headers := http.Header{"Content-Type": {"application/json"}}
				if request.URL.Path == "/v0/management/auth-files/download" {
					downloads.Add(1)
					body = raw
					headers.Set("Content-Disposition", `attachment; filename="a.json"`)
					switch changed {
					case "role":
						require.NoError(t, fixture.peer.Model(&model.User{}).Where("id = ?", fixture.root.Id).Update("role", common.RoleAdminUser).Error)
					case "session":
						require.NoError(t, fixture.peer.Model(&model.UserSession{}).Where("sid = ?", fixture.identity.SessionID).Update("revoked_at", time.Now().Unix()).Error)
					case "revision":
						var option model.Option
						require.NoError(t, fixture.peer.Where(&model.Option{Key: "cpa.dispatch_state"}).Take(&option).Error)
						var state map[string]any
						require.NoError(t, common.UnmarshalJsonStr(option.Value, &state))
						state["lease_until"] = time.Now().Add(-time.Minute).UnixMilli()
						encoded, err := common.Marshal(state)
						require.NoError(t, err)
						require.NoError(t, fixture.peer.Model(&model.Option{}).Where(&model.Option{Key: option.Key}).Update("value", string(encoded)).Error)
						saveCPASettings(t, fixture, "https://cpa.example.test", "synthetic-replacement-import-key")
					case "cancel":
						cancel()
					}
				}
				return &http.Response{StatusCode: http.StatusOK, Header: headers, Body: io.NopCloser(strings.NewReader(body)), Request: request}, nil
			})}
			response := fixture.requestWithContext(t, ctx, http.MethodPost, "/api/cpa/credentials/import", fixture.browser, "", map[string]any{"revision": settings.Revision, "auth_indexes": []string{"a", "b"}})
			assert.Contains(t, response.Body.String(), `"success":false`)
			assert.EqualValues(t, 1, downloads.Load(), "a stale owner cannot dispatch the next file")
			var count int64
			require.NoError(t, fixture.peer.Model(&model.Account{}).Count(&count).Error)
			assert.Zero(t, count)
			assert.NotContains(t, response.Body.String()+fixture.logs.String()+fixture.appLogs.String(), "synthetic-late-import-token")
		})
	}
}

func TestCPACredentialServerImportAuditFailureLeavesNoLocalMutation(t *testing.T) {
	for _, phase := range []string{"authorization", "commit", "storage"} {
		t.Run(phase, func(t *testing.T) {
			fixture := newCPAFixture(t)
			settings := saveCPASettings(t, fixture, "https://cpa.example.test", "synthetic-audit-import-key")
			indexes := []string{"row", "sibling"}
			var calls atomic.Int32
			fixture.client.HTTPClient = &http.Client{Transport: cpaTestTransport(func(request *http.Request) (*http.Response, error) {
				calls.Add(1)
				raw := `{"type":"claude","access_token":"synthetic-audit-import-token"}`
				body := fmt.Sprintf(`{"files":[{"auth_index":"row","name":"row.json","source":"file","runtime_only":false,"size":%d},{"auth_index":"sibling","name":"sibling.json","source":"file","runtime_only":false,"size":%d}]}`, len(raw), len(raw))
				headers := http.Header{"Content-Type": {"application/json"}}
				if request.URL.Path == "/v0/management/auth-files/download" {
					body = raw
					headers.Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": request.URL.Query().Get("name")}))
				}
				return &http.Response{StatusCode: http.StatusOK, Header: headers, Body: io.NopCloser(strings.NewReader(body)), Request: request}, nil
			})}
			action := "cpa.credentials.import"
			if phase == "authorization" {
				action += ".authorization"
			}
			const callback = "cpa:reject-import-audit"
			var accountCreates int
			require.NoError(t, fixture.database.Callback().Create().Before("gorm:create").Register(callback, func(tx *gorm.DB) {
				var current string
				switch event := tx.Statement.Dest.(type) {
				case *model.AuditEventOutbox:
					current = event.Action
				case *model.AuditLog:
					current = event.Action
				case *model.Account:
					accountCreates++
					if phase == "storage" && accountCreates == 2 {
						_ = tx.AddError(fmt.Errorf("synthetic-private-import-storage-error"))
					}
				}
				if phase != "storage" && current == action {
					_ = tx.AddError(fmt.Errorf("synthetic-private-import-audit-error"))
				}
			}))
			response := fixture.request(t, http.MethodPost, "/api/cpa/credentials/import", fixture.browser, "", map[string]any{"revision": settings.Revision, "auth_indexes": indexes})
			require.NoError(t, fixture.database.Callback().Create().Remove(callback))
			assert.Contains(t, response.Body.String(), `"success":false`)
			var count int64
			require.NoError(t, fixture.database.Model(&model.Account{}).Count(&count).Error)
			assert.Zero(t, count, "an unauditable mutation never commits credentials")
			require.NoError(t, fixture.database.Model(&model.AuditEventOutbox{}).Where("action = ? AND success = ?", "cpa.credentials.import", true).Count(&count).Error)
			assert.Zero(t, count, "failed batches never retain a successful mutation audit")
			if phase == "storage" {
				assert.Equal(t, 2, accountCreates, "a later storage failure rolls back the earlier created sibling")
				assert.Contains(t, response.Body.String(), "CPA_STORAGE_UNAVAILABLE")
			}
			if phase == "authorization" {
				assert.Zero(t, calls.Load(), "audit failure blocks external credential disclosure too")
			} else {
				assert.EqualValues(t, 3, calls.Load())
			}
			for _, secret := range []string{"synthetic-audit-import-token", "synthetic-private-import-audit-error", "synthetic-private-import-storage-error"} {
				assert.NotContains(t, response.Body.String()+fixture.logs.String()+fixture.appLogs.String(), secret)
			}
		})
	}
}

func TestCPASourcesMultiSourceAndDraftProbe(t *testing.T) {
	t.Run("multi-source CRUD, pre-save draft test, aggregation, partial failure, recovery and usage", func(t *testing.T) {
		fixture := newCPAFixture(t)
		const keyOne = "synthetic-multi-cpa-key-one"
		const keyTwo = "synthetic-multi-cpa-key-two"
		var rejectTwo atomic.Bool

		upstreamOne := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
			if request.Header.Get("Authorization") != "Bearer "+keyOne {
				writer.WriteHeader(http.StatusUnauthorized)
				return
			}
			writer.Header().Set("Content-Type", "application/json")
			switch request.URL.Path {
			case "/v0/management/auth-files":
				_, _ = fmt.Fprintf(writer, `{"files":[{"auth_index":"cpa1-claude","name":"CPA1 Claude","provider":"claude","status":"active","status_message":"ok %s","account_type":"oauth","account":"one@example.test"}]}`, keyOne)
			case "/v0/management/api-call":
				encoded, err := common.Marshal(map[string]any{"status_code": 200, "body": `{"five_hour":{"utilization":23.5}}`})
				assert.NoError(t, err)
				_, _ = writer.Write(encoded)
			default:
				writer.WriteHeader(http.StatusNotFound)
			}
		}))
		t.Cleanup(upstreamOne.Close)

		upstreamTwo := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
			if rejectTwo.Load() || request.Header.Get("Authorization") != "Bearer "+keyTwo {
				writer.WriteHeader(http.StatusUnauthorized)
				return
			}
			writer.Header().Set("Content-Type", "application/json")
			if request.URL.Path == "/v0/management/auth-files" {
				_, _ = io.WriteString(writer, `{"files":[{"auth_index":"cpa2-codex","name":"CPA2 Codex","provider":"codex","status":"active","account_type":"oauth","account":"two@example.test"}]}`)
				return
			}
			writer.WriteHeader(http.StatusNotFound)
		}))
		t.Cleanup(upstreamTwo.Close)

		// 1. Pre-save draft probe works directly before any source is saved, with no 2FA popup.
		response := fixture.request(t, http.MethodPost, "/api/cpa/sources/test", fixture.browser, "", map[string]any{
			"base_url":       upstreamOne.URL,
			"management_key": keyOne,
		})
		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
		var probeResult cpaHTTPResult[service.CPACredentialsResult]
		require.NoError(t, common.Unmarshal(response.Body.Bytes(), &probeResult))
		require.True(t, probeResult.Success)
		require.Len(t, probeResult.Data.Items, 1)
		assert.Equal(t, "ok [redacted]", probeResult.Data.Items[0].StatusMessage)
		assert.NotContains(t, response.Body.String(), keyOne)

		// Invalid non-loopback HTTP URL rejected cleanly.
		response = fixture.request(t, http.MethodPost, "/api/cpa/sources/test", fixture.browser, "", map[string]any{
			"base_url":       "http://cpa.azurekiln.cn",
			"management_key": keyOne,
		})
		assert.Equal(t, http.StatusBadRequest, response.Code)
		assert.Contains(t, response.Body.String(), "CPA_SETTINGS_INVALID")

		// Bad key draft probe returns CPA_AUTH_FAILED without leaking the key.
		response = fixture.request(t, http.MethodPost, "/api/cpa/sources/test", fixture.browser, "", map[string]any{
			"base_url":       upstreamOne.URL,
			"management_key": "synthetic-wrong-draft-key",
		})
		assert.Equal(t, http.StatusBadGateway, response.Code)
		assert.Contains(t, response.Body.String(), "CPA_AUTH_FAILED")
		assert.NotContains(t, response.Body.String(), "synthetic-wrong-draft-key")

		// 2. Create two distinct CPA sources (one named, one auto-named from host).
		first := model.CPASourceInput{Name: "Primary CPA", BaseURL: upstreamOne.URL, ManagementKey: keyOne}
		response = fixture.request(t, http.MethodPost, "/api/cpa/sources", fixture.browser, "", first)
		require.Equal(t, http.StatusForbidden, response.Code, response.Body.String())
		assert.Contains(t, response.Body.String(), "SECURITY_PROOF_REQUIRED")
		proof := fixture.settingsProof(t, model.CPASettingsUpdate{BaseURL: upstreamOne.URL, Revision: "source:create", ManagementKey: keyOne})
		response = fixture.request(t, http.MethodPost, "/api/cpa/sources", fixture.browser, proof, first)
		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
		var srcOneResp cpaHTTPResult[model.CPASourceView]
		require.NoError(t, common.Unmarshal(response.Body.Bytes(), &srcOneResp))
		require.True(t, srcOneResp.Success)
		srcOne := srcOneResp.Data
		assert.Equal(t, "Primary CPA", srcOne.Name)
		assert.True(t, srcOne.Enabled)
		assert.True(t, srcOne.KeyConfigured)
		assert.NotContains(t, response.Body.String(), keyOne)

		response = fixture.request(t, http.MethodPost, "/api/cpa/sources", fixture.browser, proof, first)
		require.Equal(t, http.StatusForbidden, response.Code)
		assert.Contains(t, response.Body.String(), "SECURITY_PROOF_CONSUMED")
		proof = fixture.settingsProof(t, model.CPASettingsUpdate{BaseURL: upstreamTwo.URL, Revision: "source:create", ManagementKey: keyTwo})
		response = fixture.request(t, http.MethodPost, "/api/cpa/sources", fixture.browser, proof, map[string]any{
			"base_url":       upstreamTwo.URL + "/",
			"management_key": keyTwo,
		})
		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
		var srcTwoResp cpaHTTPResult[model.CPASourceView]
		require.NoError(t, common.Unmarshal(response.Body.Bytes(), &srcTwoResp))
		require.True(t, srcTwoResp.Success)
		srcTwo := srcTwoResp.Data
		assert.NotEmpty(t, srcTwo.Name, "empty name falls back to URL host")
		assert.Equal(t, upstreamTwo.URL, srcTwo.BaseURL)

		var storedRow model.CPASource
		require.NoError(t, fixture.database.Session(&gorm.Session{Logger: logger.Discard}).First(&storedRow, srcOne.Id).Error)
		assert.True(t, strings.HasPrefix(storedRow.SealedKey, "v2:"))

		// 3. Aggregated credentials return items from both sources tagged with source_id/source_name.
		response = fixture.request(t, http.MethodGet, "/api/cpa/sources/credentials", fixture.browser, "", nil)
		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
		var aggResp cpaHTTPResult[struct {
			Items  []service.CPACredential `json:"items"`
			Errors []struct {
				SourceID int    `json:"source_id"`
				Code     string `json:"code"`
			} `json:"errors"`
		}]
		require.NoError(t, common.Unmarshal(response.Body.Bytes(), &aggResp))
		require.True(t, aggResp.Success)
		require.Len(t, aggResp.Data.Items, 2)
		assert.Empty(t, aggResp.Data.Errors)
		assert.Equal(t, srcOne.Id, aggResp.Data.Items[0].SourceID)
		assert.Equal(t, "Primary CPA", aggResp.Data.Items[0].SourceName)
		assert.Equal(t, srcTwo.Id, aggResp.Data.Items[1].SourceID)

		// Per-source filter returns only source 1.
		response = fixture.request(t, http.MethodGet, fmt.Sprintf("/api/cpa/sources/credentials?source_id=%d", srcOne.Id), fixture.browser, "", nil)
		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
		require.NoError(t, common.Unmarshal(response.Body.Bytes(), &aggResp))
		require.Len(t, aggResp.Data.Items, 1)
		assert.Equal(t, "cpa1-claude", aggResp.Data.Items[0].AuthIndex)

		// 4. Per-source usage refresh works independently.
		response = fixture.request(t, http.MethodPost, fmt.Sprintf("/api/cpa/sources/%d/credentials/cpa1-claude/usage", srcOne.Id), fixture.browser, "", nil)
		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
		assert.Contains(t, response.Body.String(), `"utilization":23.5`)

		// 5. Partial source failure isolates cleanly: Source 2 fails 401 while Source 1 still loads.
		fixture.client.InvalidateSourceCache(srcTwo.Id)
		rejectTwo.Store(true)
		response = fixture.request(t, http.MethodGet, "/api/cpa/sources/credentials", fixture.browser, "", nil)
		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
		require.NoError(t, common.Unmarshal(response.Body.Bytes(), &aggResp))
		require.Len(t, aggResp.Data.Items, 1)
		assert.Equal(t, srcOne.Id, aggResp.Data.Items[0].SourceID)
		require.Len(t, aggResp.Data.Errors, 1)
		assert.Equal(t, srcTwo.Id, aggResp.Data.Errors[0].SourceID)
		assert.Equal(t, "CPA_AUTH_FAILED", aggResp.Data.Errors[0].Code)

		// 6. Post-save test recovers Source 2 without retyping key once upstream accepts again.
		rejectTwo.Store(false)
		response = fixture.request(t, http.MethodPost, "/api/cpa/sources/test", fixture.browser, "", map[string]any{"id": srcTwo.Id})
		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
		recovered, err := model.GetCPASource(t.Context(), srcTwo.Id)
		require.NoError(t, err)
		assert.Zero(t, recovered.AuthFailedAt)

		// 7. Update (disable) and Delete Source 2 cleanly.
		disabled := false
		response = fixture.request(t, http.MethodPut, fmt.Sprintf("/api/cpa/sources/%d", srcTwo.Id), fixture.browser, "", map[string]any{
			"name":     "Secondary CPA",
			"base_url": upstreamTwo.URL,
			"enabled":  &disabled,
			"revision": recovered.Revision,
		})
		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
		response = fixture.request(t, http.MethodGet, "/api/cpa/sources/credentials", fixture.browser, "", nil)
		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
		require.NoError(t, common.Unmarshal(response.Body.Bytes(), &aggResp))
		require.Len(t, aggResp.Data.Items, 1)
		assert.Empty(t, aggResp.Data.Errors)

		response = fixture.request(t, http.MethodDelete, fmt.Sprintf("/api/cpa/sources/%d", srcTwo.Id), fixture.browser, "", nil)
		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
		response = fixture.request(t, http.MethodGet, "/api/cpa/sources", fixture.browser, "", nil)
		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
		var listResp cpaHTTPResult[[]model.CPASourceView]
		require.NoError(t, common.Unmarshal(response.Body.Bytes(), &listResp))
		require.Len(t, listResp.Data, 1)
		assert.Equal(t, srcOne.Id, listResp.Data[0].Id)

		for _, secret := range []string{keyOne, keyTwo, storedRow.SealedKey} {
			assert.NotContains(t, fixture.logs.String()+fixture.appLogs.String(), secret)
		}
	})

	t.Run("one-time migration from legacy single CPA options never resurrects deleted source", func(t *testing.T) {
		fixture := newCPAFixture(t)
		const legacyKey = "synthetic-legacy-cpa-migration-key"
		saveCPASettings(t, fixture, "https://cpa.azurekiln.cn", legacyKey)

		response := fixture.request(t, http.MethodGet, "/api/cpa/sources", fixture.browser, "", nil)
		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
		var listResp cpaHTTPResult[[]model.CPASourceView]
		require.NoError(t, common.Unmarshal(response.Body.Bytes(), &listResp))
		require.Len(t, listResp.Data, 1)
		assert.Equal(t, "cpa.azurekiln.cn", listResp.Data[0].Name)
		assert.Equal(t, "https://cpa.azurekiln.cn", listResp.Data[0].BaseURL)
		assert.True(t, listResp.Data[0].KeyConfigured)
		assert.True(t, listResp.Data[0].Enabled)
		assert.NotContains(t, response.Body.String(), legacyKey)

		// Delete migrated source; subsequent list must stay empty.
		response = fixture.request(t, http.MethodDelete, fmt.Sprintf("/api/cpa/sources/%d", listResp.Data[0].Id), fixture.browser, "", nil)
		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
		response = fixture.request(t, http.MethodGet, "/api/cpa/sources", fixture.browser, "", nil)
		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
		require.NoError(t, common.Unmarshal(response.Body.Bytes(), &listResp))
		assert.Empty(t, listResp.Data)
	})
}

func TestCPADatabaseEquivalentAuditRetentionKeyCannotBypassProof(t *testing.T) {
	fixture := newCPAFixture(t)
	const canonical = operation_setting.AuditRetentionDaysOptionKey
	aliases := []string{"LOG_SETTING.AUDIT_RETENTION_DAYS"}
	if fixture.database.Dialector.Name() == "mysql" {
		var collation string
		require.NoError(t, fixture.database.Raw("SELECT COLLATION_NAME FROM information_schema.columns WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = 'options' AND COLUMN_NAME = 'key'").Scan(&collation).Error)
		require.Equal(t, "utf8mb4_unicode_ci", collation)
		accentAlias := strings.Replace(canonical, "setting", "s\u00e9tting", 1)
		require.False(t, strings.EqualFold(accentAlias, canonical), "the accent alias must exercise more than Go's case-folding guard")
		var equivalent bool
		require.NoError(t, fixture.peer.Raw("SELECT CONVERT(? USING utf8mb4) COLLATE utf8mb4_unicode_ci = CONVERT(? USING utf8mb4) COLLATE utf8mb4_unicode_ci", accentAlias, canonical).Scan(&equivalent).Error)
		require.True(t, equivalent, "the actual options.key collation must equate the non-EqualFold accent alias")
		aliases = append(aliases, accentAlias)
		t.Logf("audit retention alias=%q EqualFold=false collation=%s equivalent=%t", accentAlias, collation, equivalent)
	}
	// Seed storage directly; the generic write path is what this test exercises.
	require.NoError(t, fixture.database.Create(&model.Option{Key: canonical, Value: "30"}).Error)
	runtimeSettings := operation_setting.GetLogSetting()
	common.OptionMapRWMutex.Lock()
	previousDays := runtimeSettings.AuditRetentionDays
	runtimeSettings.AuditRetentionDays = 30
	common.OptionMapRWMutex.Unlock()
	t.Cleanup(func() {
		common.OptionMapRWMutex.Lock()
		runtimeSettings.AuditRetentionDays = previousDays
		common.OptionMapRWMutex.Unlock()
	})
	pat := createAdminSurfacePAT(t, fixture.root.Id, authz.Permission{Resource: "option", Action: authz.ActionWrite})
	for _, alias := range aliases {
		if fixture.database.Dialector.Name() == "mysql" {
			var matched []model.Option
			require.NoError(t, fixture.peer.Select("key").Where(&model.Option{Key: alias}).Find(&matched).Error)
			require.Equal(t, []model.Option{{Key: canonical}}, matched, "the real options.key lookup must address the canonical row for %q", alias)
		}
		for _, tc := range []struct {
			path string
			body any
		}{
			{path: "/api/option/", body: controller.OptionUpdateRequest{Key: alias, Value: "60"}},
			{path: "/api/option/batch", body: map[string]any{"options": []controller.OptionUpdateRequest{{Key: "AuditRetentionAliasSentinel", Value: "must-not-commit"}, {Key: alias, Value: "60"}}}},
		} {
			response := fixture.request(t, http.MethodPut, tc.path, pat, "", tc.body)
			assert.Contains(t, response.Body.String(), `"success":false`, tc.path+" "+alias)
			var stored model.Option
			require.NoError(t, fixture.peer.Where(&model.Option{Key: canonical}).Take(&stored).Error)
			assert.Equal(t, canonical, stored.Key)
			assert.Equal(t, "30", stored.Value)
			var sentinel int64
			require.NoError(t, fixture.peer.Model(&model.Option{}).Where(&model.Option{Key: "AuditRetentionAliasSentinel"}).Count(&sentinel).Error)
			assert.Zero(t, sentinel)
			assert.Equal(t, 30, operation_setting.AuditRetentionDays())
		}
		assert.Error(t, model.UpdateOption(alias, "60"), alias)
		assert.Error(t, model.UpdateOptionsBulk(map[string]string{alias: "60", "AuditRetentionAliasSentinel": "must-not-commit"}), alias)
		assert.Error(t, model.UpdateOrdinaryOptionsBatch(t.Context(), []model.Option{
			{Key: "AuditRetentionAliasSentinel", Value: "must-not-commit"}, {Key: alias, Value: "60"},
		}, model.AuditEventDraft{EventId: common.NewRequestId(), Action: "option.update"}), alias)
		var stored model.Option
		require.NoError(t, fixture.peer.Where(&model.Option{Key: canonical}).Take(&stored).Error)
		assert.Equal(t, canonical, stored.Key)
		assert.Equal(t, "30", stored.Value, "model writers cannot change the protected row through %q", alias)
		var sentinel int64
		require.NoError(t, fixture.peer.Model(&model.Option{}).Where(&model.Option{Key: "AuditRetentionAliasSentinel"}).Count(&sentinel).Error)
		assert.Zero(t, sentinel, "rejected model batches roll back their ordinary sibling")
		assert.Equal(t, 30, operation_setting.AuditRetentionDays())
	}
	proof := fixture.proof(t, service.VerificationOperation{Scope: service.VerificationScopeAuditRetention, Context: []byte(`{"retention_days":60}`)})
	response := fixture.request(t, http.MethodPut, "/api/security-audit/settings/retention", fixture.browser, proof,
		map[string]any{"retention_days": 60})
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	var result cpaHTTPResult[service.AuditRetentionContext]
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
	require.True(t, result.Success, response.Body.String())
	assert.Equal(t, 60, result.Data.RetentionDays)
	var stored model.Option
	require.NoError(t, fixture.peer.Where(&model.Option{Key: canonical}).Take(&stored).Error)
	assert.Equal(t, canonical, stored.Key)
	assert.Equal(t, "60", stored.Value)
	assert.Equal(t, 60, operation_setting.AuditRetentionDays())
}
