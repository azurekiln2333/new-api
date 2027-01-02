package controller

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func accountManagementFixture(t *testing.T) (*gin.Engine, service.AuthIdentity, string) {
	t.Helper()
	user, identity := setupSecurityEnrollmentTest(t)
	t.Setenv("CRYPTO_SECRET", "synthetic-controller-account-key")
	require.NoError(t, model.DB.Model(user).Update("role", common.RoleRootUser).Error)
	require.NoError(t, model.PublishUserAuthCache(user.Id))
	require.NoError(t, model.DB.AutoMigrate(&model.Account{}, &model.AccountCNB{}, &model.AccountProxyEscrow{}, &model.CPAAccountMetadata{}, &model.CPASource{}, &model.CPACredentialUsageSnapshot{}, &model.Proxy{}, &model.Option{}, &model.SystemTask{}, &model.SystemTaskLock{}))
	t.Cleanup(func() {
		assert.NoError(t, model.DB.Migrator().DropTable(&model.AccountCNB{}, &model.Account{}, &model.AccountProxyEscrow{}, &model.CPAAccountMetadata{}, &model.CPASource{}, &model.CPACredentialUsageSnapshot{}, &model.Proxy{}, &model.SystemTask{}, &model.SystemTaskLock{}))
	})
	bundle, err := service.CreateLoginSession(user.Id, "password", "127.0.0.1", "account-management")
	require.NoError(t, err)
	identity, err = service.ParseAccessToken(bundle.AccessToken)
	require.NoError(t, err)
	router := gin.New()
	router.POST("/api/account/cnb/register", middleware.DisableCache(), RegisterCNBOrganization)
	group := router.Group("/api/account", middleware.DisableCache(), middleware.RootAuth())
	group.GET("/", ListAccounts)
	group.GET("/credentials", ListAccountCredentials)
	group.GET("/groups", ListAccountGroups)
	group.PATCH("/credentials/metadata", PatchAccountCredentialsMetadata)
	group.GET("/cnb/orgs", ListCNBOrganizations)
	group.POST("/cnb/orgs/:id/rotate", middleware.CriticalRateLimit(), RotateCNBRegistrationToken)
	group.POST("/cnb/orgs/:id/probe", middleware.CriticalRateLimit(), ProbeCNBOrganization)
	group.POST("/cnb/orgs/:id/quota/refresh", middleware.CriticalRateLimit(), RefreshCNBOrganizationQuota)
	group.PATCH("/cnb/orgs/:id/enabled", middleware.CriticalRateLimit(), UpdateCNBOrganization)
	group.GET("/:id", GetAccount)
	group.POST("/", CreateAccount)
	group.PUT("/:id", UpdateAccount)
	group.DELETE("/:id", DeleteAccount)
	group.POST("/batch/delete", BatchDeleteAccounts)
	group.POST("/batch/clear-error", BatchClearAccountErrors)
	group.POST("/batch/update-credentials", BatchUpdateAccountCredentials)
	group.POST("/batch/refresh-usage", BatchRefreshAccountUsage)
	group.POST("/:id/usage", RefreshAccountUsage)
	group.POST("/:id/test", TestAccount)
	group.GET("/export", ExportAccounts)
	group.POST("/import", ImportAccounts)
	group.POST("/import/credentials", ImportAccountCredentials)
	group.GET("/export/credentials", ExportAccountCredentials)
	router.GET("/api/verify/methods", middleware.UserAuth(), GetVerificationMethods)
	router.POST("/api/verify", middleware.UserAuth(), UniversalVerify)
	return router, identity, bundle.AccessToken
}

func accountManagementRequest(t *testing.T, router *gin.Engine, method, path, token, proof string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var input io.Reader
	if body != nil {
		encoded, err := common.Marshal(body)
		require.NoError(t, err)
		input = bytes.NewReader(encoded)
	}
	request := httptest.NewRequestWithContext(t.Context(), method, path, input)
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("X-Security-Proof", proof)
	response := httptest.NewRecorder()
	router.ServeHTTP(response, request)
	return response
}

func accountManagementProof(t *testing.T, identity service.AuthIdentity, action string, ids []int) string {
	t.Helper()
	context, err := common.Marshal(service.AccountManageContext{Action: action, IDs: ids})
	require.NoError(t, err)
	return issueSecurityEnrollmentProof(t, identity, service.VerificationOperation{Scope: service.VerificationScopeAccountManage, Context: context}, "password")
}

func accountCNBRotationProof(t *testing.T, identity service.AuthIdentity, id int, revision string) string {
	t.Helper()
	context, err := common.Marshal(service.AccountManageContext{Action: "rotate-registration-token", IDs: []int{id}, ExpectedRevision: revision})
	require.NoError(t, err)
	return issueSecurityEnrollmentProof(t, identity, service.VerificationOperation{Scope: service.VerificationScopeAccountManage, Context: context}, "password")
}

func accountCNBCallbackRequest(router *gin.Engine, token, uri, remote string) *httptest.ResponseRecorder {
	body, _ := common.Marshal(map[string]string{"uri": uri})
	request := httptest.NewRequest(http.MethodPost, "/api/account/cnb/register", bytes.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("X-Reg-Token", token)
	request.RemoteAddr = remote
	response := httptest.NewRecorder()
	router.ServeHTTP(response, request)
	return response
}

func TestAccountManagementRootAuthorizationOnEveryEndpoint(t *testing.T) {
	router, identity, _ := accountManagementFixture(t)
	require.NoError(t, model.DB.Model(&model.User{}).Where("id = ?", identity.UserID).Update("role", common.RoleAdminUser).Error)
	require.NoError(t, model.PublishUserAuthCache(identity.UserID))
	bundle, err := service.CreateLoginSession(identity.UserID, "password", "127.0.0.1", "admin")
	require.NoError(t, err)
	for _, route := range router.Routes() {
		if !strings.HasPrefix(route.Path, "/api/account") || route.Path == "/api/account/cnb/register" {
			continue
		}
		path := strings.ReplaceAll(route.Path, ":id", "1")
		response := accountManagementRequest(t, router, route.Method, path, bundle.AccessToken, "", map[string]any{})
		assert.Equal(t, http.StatusForbidden, response.Code, route.Method+" "+route.Path)
		assert.NotContains(t, response.Body.String(), "credentials")
	}
}

func TestAccountManagementRejectsRootPATAndRevokedBrowser(t *testing.T) {
	router, identity, token := accountManagementFixture(t)
	pat, _ := createScopedAccessToken(t, identity.UserID, 0, "option:write", "option:read", "account_security:write")
	for _, route := range router.Routes() {
		if !strings.HasPrefix(route.Path, "/api/account") || route.Path == "/api/account/cnb/register" {
			continue
		}
		path := strings.ReplaceAll(route.Path, ":id", "1")
		response := accountManagementRequest(t, router, route.Method, path, pat, "", map[string]any{})
		assert.Equal(t, http.StatusForbidden, response.Code, route.Method+" "+route.Path)
		assert.NotContains(t, response.Body.String(), "credentials_masked")
	}
	response := accountManagementRequest(t, router, "GET", "/api/verify/methods?scope=admin.account.manage", pat, "", nil)
	assert.Equal(t, http.StatusForbidden, response.Code)
	response = accountManagementRequest(t, router, "POST", "/api/verify", pat, "", map[string]any{
		"scope": "admin.account.manage", "method": "password", "password": "enrollment-password", "context": service.AccountManageContext{Action: "create", IDs: []int{}},
	})
	assert.Equal(t, http.StatusForbidden, response.Code)
	assert.NotContains(t, response.Body.String(), "proof_token")
	_, err := model.RevokeUserSession(identity.UserID, identity.SessionID, "synthetic-account-revocation")
	require.NoError(t, err)
	response = accountManagementRequest(t, router, "GET", "/api/account/", token, "", nil)
	assert.Equal(t, http.StatusUnauthorized, response.Code)
	assert.NotContains(t, response.Body.String(), "credentials_masked")
}

func TestAccountManagementRejectsMalformedProofContextAndTrailingJSON(t *testing.T) {
	router, identity, token := accountManagementFixture(t)
	for _, context := range []string{`{"action":"create","ids":null}`, `{"action":"create","ids":[1]}`, `{"action":"update","ids":[]}`, `{"action":"export","ids":[0]}`, `{"action":"export","ids":[1],"extra":true}`, `{"action":"create","unrelated":[]}`} {
		_, err := service.BindVerificationOperation(service.VerificationOperation{Scope: service.VerificationScopeAccountManage, Context: []byte(context)})
		assert.ErrorIs(t, err, service.ErrVerificationContextInvalid)
	}
	proof := accountManagementProof(t, identity, "create", []int{})
	request := httptest.NewRequestWithContext(t.Context(), "POST", "/api/account/", strings.NewReader(`{"name":"not created","platform":"anthropic","type":"oauth","credentials":{"access_token":"synthetic-trailing-secret"}} {}`))
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("X-Security-Proof", proof)
	response := httptest.NewRecorder()
	router.ServeHTTP(response, request)
	assert.Equal(t, http.StatusBadRequest, response.Code)
	var count int64
	require.NoError(t, model.DB.Model(&model.Account{}).Count(&count).Error)
	assert.Zero(t, count)
	assert.NotContains(t, response.Body.String(), "synthetic-trailing-secret")
}

func TestAccountManagementMaskedCRUDImportExportAndLogs(t *testing.T) {
	router, identity, token := accountManagementFixture(t)
	var output bytes.Buffer
	previousLogger := model.DB.Logger
	model.DB.Logger = logger.New(&accountTestLogWriter{output: &output}, logger.Config{LogLevel: logger.Info})
	t.Cleanup(func() { model.DB.Logger = previousLogger })
	input := map[string]any{
		"name": "Claude synthetic", "platform": "anthropic", "type": "oauth", "notes": "saved note",
		"credentials": map[string]any{"access_token": "synthetic-controller-access", "refresh_token": "synthetic-controller-refresh", "short": "xy"},
		"extra":       map[string]any{"nested": map[string]any{"password": "synthetic-nested-secret"}, "echo": "synthetic-controller-access"},
	}
	proof := accountManagementProof(t, identity, "create", []int{})
	response := accountManagementRequest(t, router, "POST", "/api/account/", token, proof, input)
	var envelope struct {
		Success bool                `json:"success"`
		Data    service.AccountView `json:"data"`
	}
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &envelope))
	require.True(t, envelope.Success, response.Body.String())
	id := envelope.Data.Id
	require.Positive(t, id)
	assert.Equal(t, "set", envelope.Data.CredentialsMasked["access_token"])
	assert.Equal(t, "set", envelope.Data.CredentialsMasked["short"])
	responses := []string{response.Body.String()}
	for _, path := range []string{"/api/account/", fmt.Sprintf("/api/account/%d", id)} {
		response = accountManagementRequest(t, router, "GET", path, token, "", nil)
		assert.Equal(t, 200, response.Code)
		responses = append(responses, response.Body.String())
	}
	proof = accountManagementProof(t, identity, "update", []int{id})
	response = accountManagementRequest(t, router, "PUT", fmt.Sprintf("/api/account/%d", id), token, proof, map[string]any{
		"notes": "edited", "credentials": map[string]string{"access_token": ""}, "priority": 0, "auto_pause_on_expired": false,
	})
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &envelope))
	require.True(t, envelope.Success, response.Body.String())
	responses = append(responses, response.Body.String())
	stored, err := model.GetAccount(t.Context(), id)
	require.NoError(t, err)
	credentials, err := stored.OpenCredentials()
	require.NoError(t, err)
	assert.Equal(t, `"synthetic-controller-access"`, string(credentials["access_token"]))
	assert.False(t, stored.AutoPauseOnExpired)
	assert.Zero(t, stored.Priority)
	proof = accountManagementProof(t, identity, "export", []int{id})
	response = accountManagementRequest(t, router, "GET", "/api/account/export?ids="+strconv.Itoa(id), token, proof, nil)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	assert.Contains(t, response.Header().Get("Content-Disposition"), "attachment")
	assert.Contains(t, response.Header().Get("Cache-Control"), "no-store")
	var payload service.AccountDataPayload
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &payload))
	require.Len(t, payload.Accounts, 1)
	assert.Equal(t, `"synthetic-controller-access"`, string(payload.Accounts[0].Credentials["access_token"]))
	proof = accountManagementProof(t, identity, "import", []int{})
	response = accountManagementRequest(t, router, "POST", "/api/account/import", token, proof, map[string]any{"data": payload})
	assert.Contains(t, response.Body.String(), `"account_created":1`)
	responses = append(responses, response.Body.String())
	for _, body := range responses {
		for _, secret := range []string{"synthetic-controller-access", "synthetic-controller-refresh", "synthetic-nested-secret", `"xy"`} {
			assert.NotContains(t, body, secret)
		}
	}
	drainControllerAuditOutbox(t)
	var audits []model.AuditLog
	require.NoError(t, model.LOG_DB.Find(&audits).Error)
	encoded, err := common.Marshal(audits)
	require.NoError(t, err)
	for _, secret := range []string{"synthetic-controller-access", "synthetic-controller-refresh", "synthetic-nested-secret", proof} {
		assert.NotContains(t, output.String(), secret)
		assert.NotContains(t, string(encoded), secret)
	}
	assert.Contains(t, string(encoded), "account.export")
}

func TestAccountManagementCredentialReplacementKeepsOldEchoesWriteOnly(t *testing.T) {
	router, identity, token := accountManagementFixture(t)
	for _, action := range []string{"replace", "clear", "rotate"} {
		t.Run(action, func(t *testing.T) {
			account, err := model.CreateAccount(t.Context(), model.AccountInput{
				Name: common.GetPointer("credential synthetic-retired-secret echo"), Notes: common.GetPointer("keep synthetic-retired-secret note"), Platform: common.GetPointer("anthropic"), Type: common.GetPointer("oauth"),
				Credentials: map[string]common.RawMessage{"access_token": common.RawMessage(`"synthetic-retired-secret"`), "nested": common.RawMessage(`{"duplicate":"synthetic-retired-secret"}`)},
				Extra:       map[string]common.RawMessage{"echo": common.RawMessage(`"synthetic-retired-secret"`), "nested": common.RawMessage(`{"synthetic-retired-secret":["prefix synthetic-retired-secret suffix",9007199254740993]}`), "retained": common.RawMessage(`{"enabled":false,"value":0}`)},
			})
			require.NoError(t, err)
			require.NoError(t, model.DB.Model(account).Updates(map[string]any{"error_message": "old synthetic-retired-secret error", "temp_unschedulable_reason": "keep synthetic-retired-secret reason"}).Error)
			input := map[string]any{"credentials": map[string]any{"access_token": "synthetic-new-secret", "nested": map[string]string{"duplicate": "synthetic-new-secret"}}}
			if action == "clear" {
				input = map[string]any{"clear_credentials": []string{"access_token", "nested"}}
			}
			proof := accountManagementProof(t, identity, "update", []int{account.Id})
			path := fmt.Sprintf("/api/account/%d", account.Id)
			var response *httptest.ResponseRecorder
			if action == "rotate" {
				_, err = model.CompareAndSwapAccountCredentials(t.Context(), account, map[string]common.RawMessage{"access_token": common.RawMessage(`"synthetic-new-secret"`)})
				require.NoError(t, err)
				response = accountManagementRequest(t, router, http.MethodGet, path, token, "", nil)
			} else {
				response = accountManagementRequest(t, router, http.MethodPut, path, token, proof, input)
			}
			require.Equal(t, http.StatusOK, response.Code, response.Body.String())
			for _, body := range []string{response.Body.String(), accountManagementRequest(t, router, http.MethodGet, path, token, "", nil).Body.String(), accountManagementRequest(t, router, http.MethodGet, "/api/account/", token, "", nil).Body.String()} {
				assert.NotContains(t, body, "synthetic-retired-secret")
				assert.NotContains(t, body, "synthetic-new-secret")
				assert.Contains(t, body, "9007199254740993")
			}
			stored, err := model.GetAccount(t.Context(), account.Id)
			require.NoError(t, err)
			assert.Equal(t, "credential [redacted] echo", stored.Name)
			assert.Equal(t, "keep [redacted] note", stored.Notes)
			assert.Equal(t, "old [redacted] error", stored.ErrorMessage)
			assert.Equal(t, "keep [redacted] reason", stored.TempUnschedulableReason)
			var extra map[string]common.RawMessage
			require.NoError(t, common.UnmarshalJsonStr(stored.Extra, &extra))
			assert.JSONEq(t, `{"enabled":false,"value":0}`, string(extra["retained"]))
		})
	}
}

func TestAccountCredentialMultipartLimitIncludesTrailingBody(t *testing.T) {
	router, identity, token := accountManagementFixture(t)
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	part, err := writer.CreateFormFile("files", "valid.json")
	require.NoError(t, err)
	_, err = part.Write([]byte(`{"type":"codex","access_token":"synthetic-oversized-body-secret"}`))
	require.NoError(t, err)
	require.NoError(t, writer.Close())
	payload := append(body.Bytes(), bytes.Repeat([]byte{'x'}, 32<<20)...)
	for _, chunked := range []bool{false, true} {
		t.Run(strconv.FormatBool(chunked), func(t *testing.T) {
			proof := accountManagementProof(t, identity, "import-credentials", []int{})
			request := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/account/import/credentials?source=cliproxy-auth-files", bytes.NewReader(payload))
			if chunked {
				request.ContentLength = -1
			}
			request.Header.Set("Content-Type", writer.FormDataContentType())
			request.Header.Set("Authorization", "Bearer "+token)
			request.Header.Set("New-Api-User", strconv.Itoa(identity.UserID))
			request.Header.Set("X-Security-Proof", proof)
			response := httptest.NewRecorder()
			router.ServeHTTP(response, request)
			assert.Equal(t, http.StatusRequestEntityTooLarge, response.Code, response.Body.String())
			assert.NotContains(t, response.Body.String(), "synthetic-oversized-body-secret")
			var count int64
			require.NoError(t, model.DB.Model(&model.Account{}).Count(&count).Error)
			assert.Zero(t, count)
		})
	}
}

func TestAccountManagementHandlersRequireLiveRootSession(t *testing.T) {
	_, identity, _ := accountManagementFixture(t)
	_, err := model.RevokeUserSession(identity.UserID, identity.SessionID, "account-handler-revocation")
	require.NoError(t, err)
	response := securityEnrollmentRequest("GET", "/api/account/", "", "", identity, func(c *gin.Context) {
		c.Set("role", common.RoleRootUser)
		ListAccounts(c)
	})
	assert.Equal(t, http.StatusForbidden, response.Code)
	assert.NotContains(t, response.Body.String(), `"items"`)
}

func TestAccountManagementListAndBatchContracts(t *testing.T) {
	router, identity, token := accountManagementFixture(t)
	ids := make([]int, 0, 3)
	for i, platform := range []string{"anthropic", "anthropic", "openai"} {
		account, err := model.CreateAccount(t.Context(), model.AccountInput{
			Name: common.GetPointer(fmt.Sprintf("batch synthetic %d", i)), Platform: &platform, Type: common.GetPointer("oauth"),
			Credentials: map[string]common.RawMessage{"access_token": common.RawMessage(`"synthetic-batch-access"`)}, Priority: &i,
		})
		require.NoError(t, err)
		ids = append(ids, account.Id)
	}
	for page, id := range ids[:2] {
		response := accountManagementRequest(t, router, "GET", fmt.Sprintf("/api/account/?p=%d&page_size=1&keyword=batch&platform=anthropic&type=oauth&status=active&proxy_id=0", page+1), token, "", nil)
		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
		var envelope struct {
			Data struct {
				Items []service.AccountView `json:"items"`
				Total int64                 `json:"total"`
			} `json:"data"`
		}
		require.NoError(t, common.Unmarshal(response.Body.Bytes(), &envelope))
		assert.EqualValues(t, 2, envelope.Data.Total)
		require.Len(t, envelope.Data.Items, 1)
		assert.Equal(t, id, envelope.Data.Items[0].Id)
		assert.Contains(t, response.Header().Get("Cache-Control"), "no-store")
	}
	require.NoError(t, model.DB.Model(&model.Account{}).Where("id IN ?", ids[:2]).Updates(map[string]any{"status": "error", "error_message": "synthetic safe failure", "temp_unschedulable_until": 1900000000}).Error)
	response := accountManagementRequest(t, router, "POST", "/api/account/batch/clear-error", token, "", map[string]any{"ids": []int{ids[0], ids[0], ids[1]}})
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	for _, id := range ids[:2] {
		stored, err := model.GetAccount(t.Context(), id)
		require.NoError(t, err)
		assert.Equal(t, "active", stored.Status)
		assert.Empty(t, stored.ErrorMessage)
		assert.Zero(t, stored.TempUnschedulableUntil)
	}
	missingID := ids[2] + 100
	proof := accountManagementProof(t, identity, "update-credentials", []int{ids[0], missingID})
	response = accountManagementRequest(t, router, "POST", "/api/account/batch/update-credentials", token, proof, map[string]any{
		"ids": []int{missingID, ids[0], ids[0]}, "credentials": map[string]common.RawMessage{"large": common.RawMessage(`9007199254740993`)}, "clear_credentials": []string{"access_token"},
	})
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	var batch struct {
		Data []struct {
			Id      int    `json:"id"`
			Success bool   `json:"success"`
			Message string `json:"message"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &batch))
	require.Len(t, batch.Data, 2)
	assert.True(t, batch.Data[0].Success)
	assert.False(t, batch.Data[1].Success)
	assert.Equal(t, "Failed to update account credentials", batch.Data[1].Message)
	stored, err := model.GetAccount(t.Context(), ids[0])
	require.NoError(t, err)
	credentials, err := stored.OpenCredentials()
	require.NoError(t, err)
	assert.Equal(t, `9007199254740993`, string(credentials["large"]))
	assert.NotContains(t, credentials, "access_token")
	response = accountManagementRequest(t, router, "POST", "/api/account/batch/delete", token, "", map[string]any{"ids": ids})
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	for _, id := range ids {
		_, err := model.GetAccount(t.Context(), id)
		assert.ErrorIs(t, err, gorm.ErrRecordNotFound)
	}
	for _, invalid := range [][]int{nil, {}, {0}, {-1}, make([]int, 101)} {
		response = accountManagementRequest(t, router, "POST", "/api/account/batch/clear-error", token, "", map[string]any{"ids": invalid})
		assert.Equal(t, http.StatusBadRequest, response.Code)
	}
}

func TestAccountManagementErrorsAreValueFreeAndConflictIsRetryable(t *testing.T) {
	router, _, token := accountManagementFixture(t)
	for _, scenario := range []struct {
		name    string
		err     error
		status  int
		message string
	}{
		{"stale usage", fmt.Errorf("synthetic-private-driver-secret: %w", model.ErrAccountConflict), http.StatusConflict, model.ErrAccountConflict.Error()},
		{"missing", gorm.ErrRecordNotFound, http.StatusNotFound, "Account was not found"},
		{"storage", errors.New("synthetic-private-driver-secret"), http.StatusInternalServerError, "Account storage is unavailable"},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			require.NoError(t, model.DB.Callback().Query().Before("gorm:query").Register("account-http-error", func(tx *gorm.DB) {
				if tx.Statement.Table == "accounts" {
					_ = tx.AddError(scenario.err)
				}
			}))
			defer func() { require.NoError(t, model.DB.Callback().Query().Remove("account-http-error")) }()
			response := accountManagementRequest(t, router, "GET", "/api/account/1", token, "", nil)
			assert.Equal(t, scenario.status, response.Code)
			assert.Contains(t, response.Body.String(), scenario.message)
			assert.NotContains(t, response.Body.String(), "synthetic-private-driver-secret")
		})
	}
}

func TestAccountManagementMutationAuditFailurePreventsWrites(t *testing.T) {
	router, identity, token := accountManagementFixture(t)
	proof := accountManagementProof(t, identity, "create", []int{})
	require.NoError(t, model.DB.Callback().Create().Before("gorm:create").Register("account-write-audit-failure", func(tx *gorm.DB) {
		if tx.Statement.Table == "audit_event_outbox" {
			_ = tx.AddError(errors.New("synthetic audit storage failure"))
		}
	}))
	require.NoError(t, model.LOG_DB.Callback().Create().Before("gorm:create").Register("account-write-log-failure", func(tx *gorm.DB) { _ = tx.AddError(errors.New("synthetic audit storage failure")) }))
	defer func() {
		require.NoError(t, model.DB.Callback().Create().Remove("account-write-audit-failure"))
		require.NoError(t, model.LOG_DB.Callback().Create().Remove("account-write-log-failure"))
	}()
	response := accountManagementRequest(t, router, "POST", "/api/account/", token, proof, map[string]any{
		"name": "must not be created", "platform": "anthropic", "type": "oauth", "credentials": map[string]string{"access_token": "synthetic-audit-access"},
	})
	assert.Equal(t, http.StatusInternalServerError, response.Code)
	assert.NotContains(t, response.Body.String(), "synthetic-audit-access")
	var count int64
	require.NoError(t, model.DB.Model(&model.Account{}).Count(&count).Error)
	assert.Zero(t, count, "an unauditable credential mutation must not proceed")
}

type accountTestLogWriter struct{ output *bytes.Buffer }

func (writer *accountTestLogWriter) Printf(format string, values ...any) {
	_, _ = fmt.Fprintf(writer.output, format, values...)
}

func TestAccountManagementProofExpiryReplayTargetAndAuditFailure(t *testing.T) {
	router, identity, token := accountManagementFixture(t)
	account, err := model.CreateAccount(t.Context(), model.AccountInput{
		Name: common.GetPointer("proof target"), Platform: common.GetPointer("anthropic"), Type: common.GetPointer("oauth"),
		Credentials: map[string]common.RawMessage{"access_token": common.RawMessage(`"synthetic-proof-access"`)},
	})
	require.NoError(t, err)
	// Routine create/update/import/batch-update succeed with an active root browser session without X-Security-Proof.
	response := accountManagementRequest(t, router, "POST", "/api/account/", token, "", map[string]any{
		"name": "routine no-proof account", "platform": "anthropic", "type": "oauth",
		"credentials": map[string]string{"access_token": "synthetic-routine-access"},
	})
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	var createdEnvelope struct {
		Success bool                `json:"success"`
		Data    service.AccountView `json:"data"`
	}
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &createdEnvelope))
	require.True(t, createdEnvelope.Success)
	response = accountManagementRequest(t, router, "PUT", fmt.Sprintf("/api/account/%d", createdEnvelope.Data.Id), token, "", map[string]any{"notes": "updated without 2fa"})
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	assert.Contains(t, response.Body.String(), `"success":true`)

	// Deleting needs only the live root session; plaintext export still enforces single-use operation-bound proofs.
	response = accountManagementRequest(t, router, "DELETE", fmt.Sprintf("/api/account/%d", createdEnvelope.Data.Id), token, "", nil)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	_, err = model.GetAccount(t.Context(), createdEnvelope.Data.Id)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	for _, scenario := range []string{"missing", "other target", "expired", "other session", "replay"} {
		t.Run(scenario, func(t *testing.T) {
			target, err := model.CreateAccount(t.Context(), model.AccountInput{
				Name: common.GetPointer("export proof target " + scenario), Platform: common.GetPointer("anthropic"), Type: common.GetPointer("oauth"),
				Credentials: map[string]common.RawMessage{"access_token": common.RawMessage(`"synthetic-proof-access"`)},
			})
			require.NoError(t, err)
			targetPath := fmt.Sprintf("/api/account/export?ids=%d", target.Id)
			ids := []int{target.Id}
			if scenario == "other target" {
				ids[0]++
			}
			proof := accountManagementProof(t, identity, "export", ids)
			if scenario == "missing" {
				proof = ""
			}
			if scenario == "expired" {
				require.NoError(t, model.DB.Model(&model.AuthFlow{}).Where("purpose = ?", model.AuthFlowPurposeSecurityProof).Update("expires_at", time.Now().Add(-time.Minute)).Error)
			}
			credential := token
			if scenario == "other session" {
				bundle, err := service.CreateLoginSession(identity.UserID, "password", "127.0.0.1", "other")
				require.NoError(t, err)
				credential = bundle.AccessToken
			}
			if scenario == "replay" {
				first := accountManagementRequest(t, router, "GET", targetPath, token, proof, nil)
				require.Equal(t, http.StatusOK, first.Code, first.Body.String())
			}
			response := accountManagementRequest(t, router, "GET", targetPath, credential, proof, nil)
			assert.Equal(t, http.StatusForbidden, response.Code, response.Body.String())
			assert.NotContains(t, response.Body.String(), "synthetic-proof-access", "an unauthorized export must disclose nothing")
		})
	}
	proof := accountManagementProof(t, identity, "export", []int{account.Id})
	require.NoError(t, model.DB.Callback().Create().Before("gorm:create").Register("account-audit-failure", func(tx *gorm.DB) {
		if tx.Statement.Table == "audit_event_outbox" {
			_ = tx.AddError(fmt.Errorf("synthetic audit failure"))
		}
	}))
	require.NoError(t, model.LOG_DB.Callback().Create().Before("gorm:create").Register("account-log-failure", func(tx *gorm.DB) { _ = tx.AddError(fmt.Errorf("synthetic audit failure")) }))
	response = accountManagementRequest(t, router, "GET", "/api/account/export?ids="+strconv.Itoa(account.Id), token, proof, nil)
	assert.Equal(t, http.StatusInternalServerError, response.Code)
	assert.NotContains(t, response.Body.String(), "synthetic-proof-access")
	require.NoError(t, model.DB.Callback().Create().Remove("account-audit-failure"))
	require.NoError(t, model.LOG_DB.Callback().Create().Remove("account-log-failure"))
}

func TestAccountManagementCredentialAttachmentsAndProofBinding(t *testing.T) {
	router, identity, token := accountManagementFixture(t)
	var output bytes.Buffer
	previousLogger := model.DB.Logger
	model.DB.Logger = logger.New(&accountTestLogWriter{output: &output}, logger.Config{LogLevel: logger.Info})
	t.Cleanup(func() { model.DB.Logger = previousLogger })
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	for _, name := range []string{"first.json", "second.json"} {
		part, err := writer.CreateFormFile("files", name)
		require.NoError(t, err)
		_, err = io.WriteString(part, `{"type":"codex","access_token":"synthetic-source-access","unknown":9007199254740993}`)
		require.NoError(t, err)
	}
	require.NoError(t, writer.Close())
	proof := accountManagementProof(t, identity, "import-credentials", []int{})
	request := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/account/import/credentials?source=cliproxy-auth-files", &body)
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("X-Security-Proof", proof)
	request.Header.Set("Content-Type", writer.FormDataContentType())
	response := httptest.NewRecorder()
	router.ServeHTTP(response, request)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	var result struct {
		Data service.AccountCredentialImportResult `json:"data"`
	}
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
	require.Equal(t, 2, result.Data.Created)
	require.Len(t, result.Data.Items, 2)
	assert.NotContains(t, response.Body.String(), "synthetic-source-access")
	ids := []int{result.Data.Items[0].AccountID, result.Data.Items[1].AccountID}
	_, err := model.UpdateAccount(t.Context(), ids[0], model.AccountInput{Credentials: map[string]common.RawMessage{"access_token": common.RawMessage(`"synthetic-source-replacement"`)}})
	require.NoError(t, err)
	path := fmt.Sprintf("/api/account/export/credentials?source=cliproxy-auth-files&ids=%d,%d,%d", ids[1], ids[0], ids[0])
	proof = accountManagementProof(t, identity, "export-credentials", []int{})
	response = accountManagementRequest(t, router, http.MethodGet, path, token, proof, nil)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	assert.Equal(t, "application/zip", response.Header().Get("Content-Type"))
	assert.Contains(t, response.Header().Get("Content-Disposition"), "attachment")
	assert.Equal(t, "nosniff", response.Header().Get("X-Content-Type-Options"))
	assert.Contains(t, response.Header().Get("Cache-Control"), "no-store")
	archive, err := zip.NewReader(bytes.NewReader(response.Body.Bytes()), int64(response.Body.Len()))
	require.NoError(t, err)
	require.Len(t, archive.File, 2, "query targets are deduplicated independently of the empty proof target")
	for i, file := range archive.File {
		reader, err := file.Open()
		require.NoError(t, err)
		data, err := io.ReadAll(reader)
		require.NoError(t, err)
		require.NoError(t, reader.Close())
		assert.Contains(t, string(data), `"unknown":9007199254740993`)
		if i == 0 {
			assert.Contains(t, string(data), "synthetic-source-replacement")
			assert.NotContains(t, string(data), "synthetic-source-access")
		}
	}
	replay := accountManagementRequest(t, router, http.MethodGet, path, token, proof, nil)
	assert.Equal(t, http.StatusForbidden, replay.Code)
	assert.NotContains(t, replay.Body.String(), "synthetic-source-access")
	for _, scenario := range []string{"wrong action", "other session", "expired", "missing row", "wrong source"} {
		t.Run(scenario, func(t *testing.T) {
			action, credential, target := "export-credentials", token, path
			if scenario == "wrong action" {
				action = "import-credentials"
			}
			proof := accountManagementProof(t, identity, action, []int{})
			if scenario == "other session" {
				bundle, err := service.CreateLoginSession(identity.UserID, "password", "127.0.0.1", "source-export-other")
				require.NoError(t, err)
				credential = bundle.AccessToken
			}
			status := http.StatusForbidden
			if scenario == "expired" {
				require.NoError(t, model.DB.Model(&model.AuthFlow{}).Where("purpose = ?", model.AuthFlowPurposeSecurityProof).Update("expires_at", time.Now().Add(-time.Minute)).Error)
			}
			if scenario == "missing row" {
				target += ",99999999"
				status = http.StatusNotFound
			}
			if scenario == "wrong source" {
				target = strings.Replace(target, "cliproxy-auth-files", "codearts2api", 1)
				status = http.StatusBadRequest
			}
			response := accountManagementRequest(t, router, http.MethodGet, target, credential, proof, nil)
			assert.Equal(t, status, response.Code, response.Body.String())
			assert.Empty(t, response.Header().Get("Content-Disposition"))
			assert.NotContains(t, response.Body.String(), "synthetic-source-access")
			assert.NotContains(t, response.Body.String(), "synthetic-source-replacement")
		})
	}
	drainControllerAuditOutbox(t)
	var audits []model.AuditLog
	require.NoError(t, model.LOG_DB.Find(&audits).Error)
	audit, err := common.Marshal(audits)
	require.NoError(t, err)
	assert.Contains(t, string(audit), "account.export_credentials")
	assert.Contains(t, string(audit), "cliproxy-auth-files")
	for _, secret := range []string{"synthetic-source-access", "synthetic-source-replacement", "first.json", "second.json", proof} {
		assert.NotContains(t, output.String(), secret)
		assert.NotContains(t, string(audit), secret)
	}
}

func TestAccountCredentialQueriesRejectMalformedPairsBeforeSelection(t *testing.T) {
	router, identity, token := accountManagementFixture(t)
	imported, err := service.ImportAccountCredentialFiles(t.Context(), "cliproxy-auth-files", []service.AccountCredentialFile{{Name: "one.json", Data: []byte(`{"type":"codex","access_token":"synthetic-query-secret"}`)}})
	require.NoError(t, err)
	require.Equal(t, 1, imported.Created)
	for _, suffix := range []string{"&ids=%ZZ", "&source=%ZZ", "&ids=18;ignored=1", "&%ZZ=17", "&other=%ZZ"} {
		t.Run(suffix, func(t *testing.T) {
			proof := accountManagementProof(t, identity, "export-credentials", []int{})
			path := fmt.Sprintf("/api/account/export/credentials?source=cliproxy-auth-files&ids=%d%s", imported.Items[0].AccountID, suffix)
			response := accountManagementRequest(t, router, http.MethodGet, path, token, proof, nil)
			assert.Equal(t, http.StatusBadRequest, response.Code, response.Body.String())
			assert.Empty(t, response.Header().Get("Content-Disposition"))
			assert.NotContains(t, response.Body.String(), "synthetic-query-secret")
		})
	}
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	part, err := writer.CreateFormFile("files", "new.json")
	require.NoError(t, err)
	_, err = part.Write([]byte(`{"type":"codex","access_token":"synthetic-query-secret"}`))
	require.NoError(t, err)
	require.NoError(t, writer.Close())
	proof := accountManagementProof(t, identity, "import-credentials", []int{})
	request := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/account/import/credentials?source=cliproxy-auth-files&source=%ZZ", &body)
	request.Header.Set("Content-Type", writer.FormDataContentType())
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("X-Security-Proof", proof)
	response := httptest.NewRecorder()
	router.ServeHTTP(response, request)
	assert.Equal(t, http.StatusBadRequest, response.Code, response.Body.String())
	var count int64
	require.NoError(t, model.DB.Model(&model.Account{}).Count(&count).Error)
	assert.EqualValues(t, 1, count)
}

func TestAccountManagementMetadataHTTPContracts(t *testing.T) {
	router, _, token := accountManagementFixture(t)
	account, err := model.CreateAccount(t.Context(), model.AccountInput{
		Name: common.GetPointer("Local team"), Platform: common.GetPointer("anthropic"), Type: common.GetPointer("oauth"), Priority: common.GetPointer(0),
		Credentials: map[string]common.RawMessage{"access_token": common.RawMessage(`"synthetic-metadata-access"`)},
	})
	require.NoError(t, err)
	_, err = model.CreateAccount(t.Context(), model.AccountInput{
		Name: common.GetPointer("Other local"), Platform: common.GetPointer("anthropic"), Type: common.GetPointer("oauth"), Priority: common.GetPointer(50),
		Credentials: map[string]common.RawMessage{"access_token": common.RawMessage(`"synthetic-metadata-other"`)},
	})
	require.NoError(t, err)
	var failFirst bool
	upstreams := make([]*httptest.Server, 0, 2)
	for index := range 2 {
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if index == 0 && failFirst {
				w.WriteHeader(http.StatusBadGateway)
				_, _ = io.WriteString(w, "synthetic-private-error")
				return
			}
			assert.Equal(t, "/v0/management/auth-files", r.URL.Path)
			assert.Equal(t, "Bearer synthetic-cpa-metadata-key", r.Header.Get("Authorization"))
			_, _ = io.WriteString(w, `{"files":[{"auth_index":"same.json","name":"same","provider":"claude","status":"active","account_type":"oauth","email":"team@example.invalid","access_token":"synthetic-upstream-secret"}]}`)
		}))
		t.Cleanup(upstream.Close)
		upstreams = append(upstreams, upstream)
	}
	sealed, err := common.SealSecret([]byte("synthetic-cpa-metadata-key"), "cpa_sources/management_key")
	require.NoError(t, err)
	sources := []model.CPASource{
		{Name: "CPA one", BaseURL: upstreams[0].URL, SealedKey: sealed, Enabled: true, Revision: "metadata-one"},
		{Name: "CPA two", BaseURL: upstreams[1].URL, SealedKey: sealed, Enabled: true, Revision: "metadata-two"},
	}
	require.NoError(t, model.DB.Create(&sources).Error)
	previousClient := service.DefaultCPAClient
	service.DefaultCPAClient = &service.CPAClient{Database: model.DB, HTTPClient: upstreams[0].Client()}
	t.Cleanup(func() { service.DefaultCPAClient = previousClient })
	items := []model.AccountMetadataIdentity{{Kind: "local", AccountID: account.Id}, {Kind: "cpa", SourceID: sources[0].Id, AuthIndex: "same.json"}}
	response := accountManagementRequest(t, router, http.MethodPatch, "/api/account/credentials/metadata", token, "", map[string]any{"items": items, "pinned": true, "group_name": " Production ", "tags": []string{"team"}})
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	assert.Contains(t, response.Body.String(), `"updated":2`)
	response = accountManagementRequest(t, router, http.MethodGet, "/api/account/credentials?source=all&visibility=all&page_size=1&p=1", token, "", nil)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	var listed struct {
		Data service.AccountCredentialList `json:"data"`
	}
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &listed))
	assert.Equal(t, 4, listed.Data.Total)
	assert.Equal(t, service.AccountCredentialStats{All: 4, Normal: 4}, listed.Data.Stats)
	require.Len(t, listed.Data.Items, 1)
	assert.True(t, listed.Data.Items[0].Pinned, "pin tier is computed before paging")
	assert.Equal(t, "local", listed.Data.Items[0].Kind)
	for _, path := range []string{
		"/api/account/credentials?keyword=TEAM&group_name=Production&tag=team&platform=anthropic&type=oauth&status=active&pinned=true",
		"/api/account/credentials?keyword=TEAM&group_name=Production&tag=team&platform=anthropic&type=oauth&status=active&pinned=true&p=1&page_size=1",
	} {
		response = accountManagementRequest(t, router, http.MethodGet, path, token, "", nil)
		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
		require.NoError(t, common.Unmarshal(response.Body.Bytes(), &listed))
		assert.Equal(t, 2, listed.Data.Total)
		assert.Equal(t, service.AccountCredentialStats{All: 2, Normal: 2}, listed.Data.Stats)
		assert.Contains(t, response.Header().Get("Cache-Control"), "no-store")
	}
	response = accountManagementRequest(t, router, http.MethodGet, "/api/account/groups?source=all", token, "", nil)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	assert.Contains(t, response.Body.String(), `"count":2`)
	assert.Contains(t, response.Body.String(), `"name":"Production"`)
	response = accountManagementRequest(t, router, http.MethodPatch, "/api/account/credentials/metadata", token, "", map[string]any{"items": items, "hidden": true})
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	response = accountManagementRequest(t, router, http.MethodGet, "/api/account/credentials", token, "", nil)
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &listed))
	assert.Equal(t, 2, listed.Data.Total)
	assert.Equal(t, service.AccountCredentialStats{All: 2, Normal: 2, Hidden: 2}, listed.Data.Stats)
	response = accountManagementRequest(t, router, http.MethodGet, "/api/account/credentials?visibility=hidden", token, "", nil)
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &listed))
	assert.Equal(t, 2, listed.Data.Total)
	assert.Equal(t, service.AccountCredentialStats{All: 2, Normal: 2, Hidden: 2}, listed.Data.Stats)
	response = accountManagementRequest(t, router, http.MethodPatch, "/api/account/credentials/metadata", token, "", map[string]any{"items": []model.AccountMetadataIdentity{items[0], {Kind: "cpa", SourceID: sources[1].Id, AuthIndex: "missing.json"}}, "group_name": "not committed"})
	assert.Equal(t, http.StatusNotFound, response.Code, response.Body.String())
	stored, err := model.GetAccount(t.Context(), account.Id)
	require.NoError(t, err)
	assert.Equal(t, "Production", stored.GroupName)
	assert.Equal(t, `["team"]`, stored.Tags)
	assert.Zero(t, stored.Priority)
	failFirst = true
	service.DefaultCPAClient.InvalidateSourceCache(sources[0].Id)
	response = accountManagementRequest(t, router, http.MethodGet, "/api/account/credentials?visibility=all", token, "", nil)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &listed))
	assert.Equal(t, 3, listed.Data.Total)
	assert.Equal(t, service.AccountCredentialStats{All: 2, Normal: 2, Hidden: 1}, listed.Data.Stats)
	assert.Contains(t, response.Body.String(), `"source_id":`+strconv.Itoa(sources[0].Id))
	assert.NotContains(t, response.Body.String(), "synthetic-private-error")
	metadata, err := model.ListCPAAccountMetadata(t.Context(), []int{sources[0].Id})
	require.NoError(t, err)
	assert.Equal(t, "Production", metadata[items[1]].GroupName)
	for _, query := range []string{"source=cpa:0", "source=other", "visibility=no", "pinned=1", "p=1&p=2", "sort=name", "sort=created&order=random", "keyword=%ZZ"} {
		response = accountManagementRequest(t, router, http.MethodGet, "/api/account/credentials?"+query, token, "", nil)
		assert.Equal(t, http.StatusBadRequest, response.Code, query)
		assert.Contains(t, response.Header().Get("Cache-Control"), "no-store")
	}
	for _, field := range []string{"pinned", "hidden", "group_name", "tags"} {
		response = accountManagementRequest(t, router, http.MethodPatch, "/api/account/credentials/metadata", token, "", map[string]any{"items": items[:1], field: nil})
		assert.Equal(t, http.StatusBadRequest, response.Code, field)
	}
	drainControllerAuditOutbox(t)
	var audits []model.AuditLog
	require.NoError(t, model.LOG_DB.Find(&audits).Error)
	encoded, err := common.Marshal(audits)
	require.NoError(t, err)
	for _, secret := range []string{"same.json", "Production", "synthetic-metadata-access", "synthetic-cpa-metadata-key", "synthetic-upstream-secret"} {
		assert.NotContains(t, string(encoded), secret)
		assert.NotContains(t, response.Body.String(), secret)
	}
}

func TestAccountManagementMetadataCPAProjectionBeforeFilteringAndPaging(t *testing.T) {
	router, _, token := accountManagementFixture(t)
	const inventory = `{"files":[
		{"auth_index":"01-claude","provider":"claude","account_type":"OAUTH","status":"active"},
		{"auth_index":"02-codex","provider":"codex","account_type":"oauth","status":"active"},
		{"auth_index":"03-api-key","provider":"Claude","account_type":"api_key","status":"active"},
		{"auth_index":"04-disabled","provider":"codex","account_type":"API_KEY","status":"active","disabled":true},
		{"auth_index":"05-unavailable","provider":"claude","account_type":"oauth","status":"active","unavailable":true},
		{"auth_index":"06-both","provider":"claude","account_type":"oauth","status":"active","disabled":true,"unavailable":true},
		{"auth_index":"07-not-active","provider":"codex","account_type":"oauth","status":"pending"},
		{"auth_index":"08-plan-fallback","type":"codex","plan_type":"plus","status":"active"}
	]}`
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/v0/management/auth-files", r.URL.Path)
		_, _ = io.WriteString(w, inventory)
	}))
	t.Cleanup(upstream.Close)
	sealed, err := common.SealSecret([]byte("synthetic-projection-management-key"), "cpa_sources/management_key")
	require.NoError(t, err)
	source := model.CPASource{Name: "Projection", BaseURL: upstream.URL, SealedKey: sealed, Enabled: true, Revision: "projection-v1"}
	require.NoError(t, model.DB.Create(&source).Error)
	previousClient := service.DefaultCPAClient
	service.DefaultCPAClient = &service.CPAClient{Database: model.DB, HTTPClient: upstream.Client()}
	t.Cleanup(func() { service.DefaultCPAClient = previousClient })
	for _, tc := range []struct {
		name, query, platform, kind, status string
		indexes                             []string
	}{
		{"Claude OAuth", "platform=anthropic&type=oauth&status=active", "anthropic", "oauth", "active", []string{"01-claude"}},
		{"Codex OAuth", "platform=openai&type=oauth&status=active", "openai", "oauth", "active", []string{"02-codex"}},
		{"API key canonical type", "platform=anthropic&type=apikey&status=active", "anthropic", "apikey", "active", []string{"03-api-key"}},
		{"disabled beats active", "platform=openai&type=apikey&status=disabled", "openai", "apikey", "disabled", []string{"04-disabled"}},
		{"unavailable beats active", "platform=anthropic&type=oauth&status=error", "anthropic", "oauth", "error", []string{"05-unavailable"}},
		{"disabled beats unavailable", "platform=anthropic&type=oauth&status=disabled", "anthropic", "oauth", "disabled", []string{"06-both"}},
		{"other upstream state is error", "platform=openai&type=oauth&status=error", "openai", "oauth", "error", []string{"07-not-active"}},
		{"provider type fallback and plan type", "platform=openai&type=plus&status=active", "openai", "plus", "active", []string{"08-plan-fallback"}},
		{"canonical active set paged globally", "status=active", "", "", "active", []string{"01-claude", "02-codex", "03-api-key", "08-plan-fallback"}},
		{"active excludes disabled and unavailable", "platform=anthropic&status=active", "anthropic", "", "active", []string{"01-claude", "03-api-key"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for page, authIndex := range tc.indexes {
				path := fmt.Sprintf("/api/account/credentials?source=cpa:%d&page_size=1&p=%d&%s", source.Id, page+1, tc.query)
				response := accountManagementRequest(t, router, http.MethodGet, path, token, "", nil)
				require.Equal(t, http.StatusOK, response.Code, response.Body.String())
				var result struct {
					Data service.AccountCredentialList `json:"data"`
				}
				require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
				assert.Equal(t, len(tc.indexes), result.Data.Total)
				require.Len(t, result.Data.Items, 1)
				row := result.Data.Items[0]
				require.NotNil(t, row.Credential)
				assert.Equal(t, authIndex, row.Credential.AuthIndex)
				assert.Equal(t, authIndex, row.Name, "unnamed CPA entries retain the baseline display-name fallback")
				assert.Equal(t, source.Id, row.SourceID)
				assert.Equal(t, tc.status, row.Status)
				if tc.platform != "" {
					assert.Equal(t, tc.platform, row.Platform)
				}
				if tc.kind != "" {
					assert.Equal(t, tc.kind, row.Type)
				}
				assert.NotNil(t, result.Data.Groups)
				assert.NotNil(t, result.Data.Errors)
				assert.Contains(t, response.Header().Get("Cache-Control"), "no-store")
			}
		})
	}
	response := accountManagementRequest(t, router, http.MethodGet, "/api/account/credentials?source=cpa&type=setup-token", token, "", nil)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	var empty struct {
		Data service.AccountCredentialList `json:"data"`
	}
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &empty))
	assert.Zero(t, empty.Data.Total)
	assert.NotNil(t, empty.Data.Items)
	assert.Empty(t, empty.Data.Items)
	assert.NotNil(t, empty.Data.Groups)
	assert.NotNil(t, empty.Data.Errors)
}

// Sorting, counting and searching read what is stored, across local accounts and
// CPA credentials together. A row without the value stays behind the others.
func TestAccountManagementCredentialListReadsStoredValues(t *testing.T) {
	router, _, token := accountManagementFixture(t)
	create := func(name string, priority int, credentials map[string]common.RawMessage, stored map[string]any) {
		account, err := model.CreateAccount(t.Context(), model.AccountInput{
			Name: &name, Platform: common.GetPointer("anthropic"), Type: common.GetPointer("oauth"), Priority: &priority, Credentials: credentials,
		})
		require.NoError(t, err)
		require.NoError(t, model.DB.Model(&model.Account{}).Where("id = ?", account.Id).Updates(stored).Error)
	}
	create("used", 0, map[string]common.RawMessage{"access_token": common.RawMessage(`"synthetic-sort-access"`), "email": common.RawMessage(`"owner@example.invalid"`)}, map[string]any{
		"created_time": 2, "last_used_at": 6, "weight": 5, "usage_fetched_at": 1,
		"usage_snapshot": `{"five_hour":{"utilization":25},"seven_day":{"utilization":60},"error_class":"rate_limit","fetched_at":1}`,
	})
	create("paused", 50, map[string]common.RawMessage{"access_token": common.RawMessage(`"synthetic-sort-other"`)}, map[string]any{"created_time": 3, "weight": 1, "quota_paused": true})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"files":[{"auth_index":"cpa-unread","provider":"claude","status":"active"},{"auth_index":"cpa-used","provider":"claude","status":"active"}]}`)
	}))
	t.Cleanup(upstream.Close)
	sealed, err := common.SealSecret([]byte("synthetic-sort-management-key"), "cpa_sources/management_key")
	require.NoError(t, err)
	source := model.CPASource{Name: "Sorted", BaseURL: upstream.URL, SealedKey: sealed, Enabled: true, Revision: "sorted-v1"}
	require.NoError(t, model.DB.Create(&source).Error)
	previousClient := service.DefaultCPAClient
	service.DefaultCPAClient = &service.CPAClient{Database: model.DB, HTTPClient: upstream.Client()}
	t.Cleanup(func() { service.DefaultCPAClient = previousClient })
	written, err := model.SaveCPAUsageSnapshot(t.Context(), model.DB, model.CPAUsageSnapshotWrite{
		SourceID: source.Id, AuthIndex: "cpa-used", Provider: "claude", Revision: source.Revision, UsageJSON: `{"five_hour":{"utilization":95},"fetched_at":1}`, FetchedAt: 1,
	})
	require.NoError(t, err)
	require.True(t, written)
	list := func(query string) ([]string, service.AccountCredentialStats) {
		response := accountManagementRequest(t, router, http.MethodGet, "/api/account/credentials?"+query, token, "", nil)
		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
		var listed struct {
			Data service.AccountCredentialList `json:"data"`
		}
		require.NoError(t, common.Unmarshal(response.Body.Bytes(), &listed))
		names := make([]string, 0, len(listed.Data.Items))
		for _, item := range listed.Data.Items {
			names = append(names, item.Name)
		}
		return names, listed.Data.Stats
	}
	for query, want := range map[string][]string{
		"sort=priority&order=asc":         {"used", "paused", "cpa-unread", "cpa-used"},
		"sort=priority&order=desc":        {"paused", "used", "cpa-unread", "cpa-used"},
		"sort=weight&order=asc":           {"paused", "used", "cpa-unread", "cpa-used"},
		"sort=created&order=desc":         {"paused", "used", "cpa-unread", "cpa-used"},
		"sort=recent&order=desc":          {"used", "paused", "cpa-unread", "cpa-used"},
		"sort=quota_remaining&order=desc": {"used", "cpa-used", "paused", "cpa-unread"},
		"sort=quota_remaining&order=asc":  {"cpa-used", "used", "paused", "cpa-unread"},
		"status=error":                    {"paused"},
		"status=active":                   {"used", "cpa-unread", "cpa-used"},
		"keyword=OWNER%40example":         {"used"},
	} {
		names, _ := list(query)
		assert.Equal(t, want, names, query)
	}
	// An account paused for its quota is not a healthy one, and listing one status
	// leaves the counts of the others alone.
	for _, query := range []string{"", "status=error", "status=disabled"} {
		_, stats := list(query)
		assert.Equal(t, service.AccountCredentialStats{All: 4, Normal: 3, Abnormal: 1}, stats, query)
	}
}

// Every way to add an account asks for its first usage read.
func TestAccountManagementNewAccountsQueueTheirFirstUsageRead(t *testing.T) {
	router, identity, token := accountManagementFixture(t)
	document := map[string]any{"access_token": "synthetic-first-read"}
	for _, scenario := range []struct {
		name string
		add  func() *httptest.ResponseRecorder
	}{
		{"create", func() *httptest.ResponseRecorder {
			return accountManagementRequest(t, router, http.MethodPost, "/api/account/", token, accountManagementProof(t, identity, "create", []int{}), map[string]any{
				"name": "created", "platform": "anthropic", "type": "oauth", "credentials": document,
			})
		}},
		{"import", func() *httptest.ResponseRecorder {
			return accountManagementRequest(t, router, http.MethodPost, "/api/account/import", token, accountManagementProof(t, identity, "import", []int{}), map[string]any{
				"proxies": []any{}, "accounts": []any{map[string]any{"name": "imported", "platform": "anthropic", "type": "oauth", "credentials": document, "concurrency": 3, "priority": 50}},
			})
		}},
		{"import credentials", func() *httptest.ResponseRecorder {
			var body bytes.Buffer
			writer := multipart.NewWriter(&body)
			part, err := writer.CreateFormFile("files", "first.json")
			require.NoError(t, err)
			_, err = part.Write([]byte(`{"type":"claude","access_token":"synthetic-first-read"}`))
			require.NoError(t, err)
			require.NoError(t, writer.Close())
			request := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/account/import/credentials?source=cliproxy-auth-files", &body)
			request.Header.Set("Content-Type", writer.FormDataContentType())
			request.Header.Set("Authorization", "Bearer "+token)
			request.Header.Set("X-Security-Proof", accountManagementProof(t, identity, "import-credentials", []int{}))
			response := httptest.NewRecorder()
			router.ServeHTTP(response, request)
			return response
		}},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			require.NoError(t, model.DB.Where("1 = 1").Delete(&model.SystemTask{}).Error)
			require.NoError(t, model.DB.Model(&model.Account{}).Where("1 = 1").Update("usage_fetched_at", 1).Error)
			response := scenario.add()
			require.Equal(t, http.StatusOK, response.Code, response.Body.String())
			task, err := model.GetLatestSystemTask("account_usage_refresh")
			require.NoError(t, err)
			require.NotNil(t, task)
			assert.Equal(t, model.SystemTaskStatusPending, task.Status)
		})
	}
}

func TestAccountManagementCredentialExportAuditFailureWithholdsAttachment(t *testing.T) {
	router, identity, token := accountManagementFixture(t)
	imported, err := service.ImportAccountCredentialFiles(t.Context(), "cliproxy-auth-files", []service.AccountCredentialFile{{Name: "credential.json", Data: []byte(`{"type":"codex","access_token":"synthetic-source-audit-secret"}`)}})
	require.NoError(t, err)
	require.Equal(t, 1, imported.Created)
	proof := accountManagementProof(t, identity, "export-credentials", []int{})
	require.NoError(t, model.DB.Callback().Create().Before("gorm:create").Register("source-export-audit-failure", func(tx *gorm.DB) {
		if tx.Statement.Table == "audit_event_outbox" {
			_ = tx.AddError(errors.New("synthetic audit failure"))
		}
	}))
	require.NoError(t, model.LOG_DB.Callback().Create().Before("gorm:create").Register("source-export-log-failure", func(tx *gorm.DB) { _ = tx.AddError(errors.New("synthetic audit failure")) }))
	defer func() {
		require.NoError(t, model.DB.Callback().Create().Remove("source-export-audit-failure"))
		require.NoError(t, model.LOG_DB.Callback().Create().Remove("source-export-log-failure"))
	}()
	response := accountManagementRequest(t, router, http.MethodGet, fmt.Sprintf("/api/account/export/credentials?source=cliproxy-auth-files&ids=%d", imported.Items[0].AccountID), token, proof, nil)
	assert.Equal(t, http.StatusInternalServerError, response.Code)
	assert.Empty(t, response.Header().Get("Content-Disposition"))
	assert.NotContains(t, response.Body.String(), "synthetic-source-audit-secret")
}

func TestAccountManagementImportExportSub2APIProxyPayload(t *testing.T) {
	router, identity, token := accountManagementFixture(t)
	payload := service.AccountDataPayload{
		Proxies: []service.AccountDataProxy{
			{ProxyKey: "synthetic-controller-backup", Name: "Controller Backup", Protocol: "socks5", Host: "controller-backup.invalid", Port: 1080, Password: "synthetic-controller-proxy-backup-secret", Status: "active", FallbackMode: "direct", ExpiryWarnDays: 7},
			{ProxyKey: "synthetic-controller-primary", Name: "Controller Primary", Protocol: "http", Host: "controller-primary.invalid", Port: 8080, Password: "synthetic-controller-proxy-primary-secret", Status: "active", FallbackMode: "proxy", BackupProxyName: "Controller Backup", ExpiryWarnDays: 7},
		},
		Accounts: []service.AccountDataAccount{{
			Name: "Controller proxy account", Platform: "anthropic", Type: "oauth",
			Credentials: map[string]common.RawMessage{"access_token": common.RawMessage(`"synthetic-controller-proxy-access"`)},
			ProxyKey:    common.GetPointer("synthetic-controller-primary"), Concurrency: 3, Priority: 50,
		}},
	}
	encodedPayload, err := common.Marshal(payload)
	require.NoError(t, err)
	proof := accountManagementProof(t, identity, "import", []int{})
	response := accountManagementRequest(t, router, "POST", "/api/account/import", token, proof, map[string]any{"data": payload})
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	assert.Contains(t, response.Body.String(), `"proxy_created":2`)
	assert.Contains(t, response.Body.String(), `"account_created":1`)
	for _, secret := range []string{"synthetic-controller-proxy-primary-secret", "synthetic-controller-proxy-backup-secret", "synthetic-controller-proxy-access", string(encodedPayload)} {
		assert.NotContains(t, response.Body.String(), secret)
	}

	var accounts []model.Account
	require.NoError(t, model.DB.Find(&accounts).Error)
	require.Len(t, accounts, 1)
	require.NotNil(t, accounts[0].ProxyId)

	proof = accountManagementProof(t, identity, "export", []int{accounts[0].Id})
	response = accountManagementRequest(t, router, "GET", fmt.Sprintf("/api/account/export?ids=%d", accounts[0].Id), token, proof, nil)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	var exported service.AccountDataPayload
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &exported))
	require.Len(t, exported.Proxies, 2)
	require.Len(t, exported.Accounts, 1)
	require.NotNil(t, exported.Accounts[0].ProxyKey)
	assert.Equal(t, "Controller Primary", exported.Proxies[0].Name)
	assert.Equal(t, "synthetic-controller-proxy-primary-secret", exported.Proxies[0].Password)
	assert.Equal(t, "Controller Backup", exported.Proxies[0].BackupProxyName)
	assert.Equal(t, "Controller Backup", exported.Proxies[1].Name)
	assert.Equal(t, "synthetic-controller-proxy-backup-secret", exported.Proxies[1].Password)
	assert.Equal(t, exported.Proxies[0].ProxyKey, *exported.Accounts[0].ProxyKey, "the exported account points at the exported primary proxy identity")

	// Response envelope and audit rows never carry the proxy secrets or the
	// account credential; the import and export audit events themselves exist.
	drainControllerAuditOutbox(t)
	var audits []model.AuditLog
	require.NoError(t, model.LOG_DB.Find(&audits).Error)
	actions := map[string]bool{}
	for _, audit := range audits {
		actions[audit.Action] = true
	}
	assert.True(t, actions["account.import"], "the import audit event is recorded")
	assert.True(t, actions["account.export"], "the export audit event is recorded")
	encodedAudits, err := common.Marshal(audits)
	require.NoError(t, err)
	for _, secret := range []string{"synthetic-controller-proxy-primary-secret", "synthetic-controller-proxy-backup-secret", "synthetic-controller-proxy-access"} {
		assert.NotContains(t, string(encodedAudits), secret)
	}
}

// A canceled browser request and a timed-out one must not both read as
// "Request failed": the row that was never started tells the operator whether
// she navigated away or the upstream was slow.
func TestRefreshCPAUsageItemsDistinguishesCancelFromTimeout(t *testing.T) {
	gin.SetMode(gin.TestMode)
	targets := []cpaUsageTarget{{SourceID: 1, AuthIndex: "one.json"}}

	build := func(ctx context.Context) []gin.H {
		request := httptest.NewRequestWithContext(ctx, "POST", "/api/account/batch/refresh-usage", nil)
		recorder := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(recorder)
		c.Request = request
		return refreshCPAUsageItems(c, targets)
	}

	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	items := build(canceled)
	require.Len(t, items, 1)
	assert.False(t, items[0]["success"].(bool))
	assert.Equal(t, "CPA_CANCELED", items[0]["code"])
	assert.Equal(t, "canceled", items[0]["error_class"])
	assert.Equal(t, "Refresh canceled", items[0]["message"])

	deadline, stop := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer stop()
	items = build(deadline)
	require.Len(t, items, 1)
	assert.False(t, items[0]["success"].(bool))
	assert.Equal(t, "CPA_TIMEOUT", items[0]["code"])
	assert.Equal(t, "timeout", items[0]["error_class"])
	assert.Equal(t, "Request timed out. Try again later.", items[0]["message"])
}
