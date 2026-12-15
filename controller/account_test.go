package controller

import (
	"bytes"
	"errors"
	"fmt"
	"io"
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
	require.NoError(t, model.DB.AutoMigrate(&model.Account{}, &model.AccountProxyEscrow{}))
	t.Cleanup(func() { assert.NoError(t, model.DB.Migrator().DropTable(&model.Account{}, &model.AccountProxyEscrow{})) })
	bundle, err := service.CreateLoginSession(user.Id, "password", "127.0.0.1", "account-management")
	require.NoError(t, err)
	identity, err = service.ParseAccessToken(bundle.AccessToken)
	require.NoError(t, err)
	router := gin.New()
	group := router.Group("/api/account", middleware.RootAuth())
	group.GET("/", ListAccounts)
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

func TestAccountManagementRootAuthorizationOnEveryEndpoint(t *testing.T) {
	router, identity, _ := accountManagementFixture(t)
	require.NoError(t, model.DB.Model(&model.User{}).Where("id = ?", identity.UserID).Update("role", common.RoleAdminUser).Error)
	require.NoError(t, model.PublishUserAuthCache(identity.UserID))
	bundle, err := service.CreateLoginSession(identity.UserID, "password", "127.0.0.1", "admin")
	require.NoError(t, err)
	for _, route := range router.Routes() {
		if !strings.HasPrefix(route.Path, "/api/account") {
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
		if !strings.HasPrefix(route.Path, "/api/account") {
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

func TestAccountManagementCredentialProofActionsUseEmptyIDs(t *testing.T) {
	router, identity, token := accountManagementFixture(t)
	previousPassword := common.PasswordLoginEnabled
	common.PasswordLoginEnabled = true
	t.Cleanup(func() { common.PasswordLoginEnabled = previousPassword })
	for _, action := range []string{"import-credentials", "export-credentials"} {
		t.Run(action, func(t *testing.T) {
			operation := service.VerificationOperation{Scope: service.VerificationScopeAccountManage, Context: common.RawMessage(`{"action":"` + action + `","ids":[]}`)}
			response := accountManagementRequest(t, router, http.MethodPost, "/api/verify", token, "", map[string]any{
				"scope": service.VerificationScopeAccountManage, "method": service.VerificationMethodPassword,
				"password": "enrollment-password", "context": common.RawMessage(operation.Context),
			})
			require.Equal(t, http.StatusOK, response.Code, response.Body.String())
			var envelope struct {
				Success bool                  `json:"success"`
				Data    service.SecurityProof `json:"data"`
			}
			require.NoError(t, common.Unmarshal(response.Body.Bytes(), &envelope))
			require.True(t, envelope.Success, response.Body.String())
			require.NotEmpty(t, envelope.Data.ProofToken)
			invalidTarget := service.VerificationOperation{Scope: operation.Scope, Context: common.RawMessage(`{"action":"` + action + `","ids":[1]}`)}
			_, err := service.ConsumeOperationProof(envelope.Data.ProofToken, identity, invalidTarget)
			assert.ErrorIs(t, err, service.ErrVerificationContextInvalid)
			otherAction := "export-credentials"
			if action == otherAction {
				otherAction = "import-credentials"
			}
			_, err = service.ConsumeOperationProof(envelope.Data.ProofToken, identity, service.VerificationOperation{
				Scope: operation.Scope, Context: common.RawMessage(`{"action":"` + otherAction + `","ids":[]}`),
			})
			assert.ErrorIs(t, err, service.ErrProofContext)
			authorization, err := service.ConsumeOperationProof(envelope.Data.ProofToken, identity, operation)
			require.NoError(t, err)
			assert.Equal(t, operation.Scope, authorization.Scope)
			_, err = service.ConsumeOperationProof(envelope.Data.ProofToken, identity, operation)
			assert.ErrorIs(t, err, service.ErrProofConsumed, "credential file authorization is one-use")
		})
	}
	for _, context := range []string{
		`{"action":"import-credentials","ids":null}`, `{"action":"export-credentials"}`,
		`{"action":"import-credentials","ids":[1]}`, `{"action":"export-credentials","ids":[1]}`,
		`{"action":"import-credentials","ids":["1"]}`, `{"action":"export-credentials","ids":[1.5]}`,
	} {
		response := accountManagementRequest(t, router, http.MethodPost, "/api/verify", token, "", map[string]any{
			"scope": service.VerificationScopeAccountManage, "method": service.VerificationMethodPassword,
			"password": "enrollment-password", "context": common.RawMessage(context),
		})
		assert.Equal(t, http.StatusBadRequest, response.Code, response.Body.String())
		assert.NotContains(t, response.Body.String(), "proof_token")
	}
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
		"extra": map[string]any{"nested": map[string]any{"password": "synthetic-nested-secret"}, "echo": "synthetic-controller-access"},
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
				Total int64 `json:"total"`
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
	var batch struct { Data []struct { Id int `json:"id"`; Success bool `json:"success"`; Message string `json:"message"` } `json:"data"` }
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
	proof = accountManagementProof(t, identity, "delete", ids)
	response = accountManagementRequest(t, router, "POST", "/api/account/batch/delete", token, proof, map[string]any{"ids": ids})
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
	for _, scenario := range []struct { name string; err error; status int; message string }{
		{"stale usage", fmt.Errorf("synthetic-private-driver-secret: %w", model.ErrAccountConflict), http.StatusConflict, model.ErrAccountConflict.Error()},
		{"missing", gorm.ErrRecordNotFound, http.StatusNotFound, "Account was not found"},
		{"storage", errors.New("synthetic-private-driver-secret"), http.StatusInternalServerError, "Account storage is unavailable"},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			require.NoError(t, model.DB.Callback().Query().Before("gorm:query").Register("account-http-error", func(tx *gorm.DB) {
				if tx.Statement.Table == "accounts" { _ = tx.AddError(scenario.err) }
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
		if tx.Statement.Table == "audit_event_outbox" { _ = tx.AddError(errors.New("synthetic audit storage failure")) }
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
	path := fmt.Sprintf("/api/account/%d", account.Id)
	for _, scenario := range []string{"missing", "other target", "expired", "other session", "replay"} {
		t.Run(scenario, func(t *testing.T) {
			ids := []int{account.Id}
			if scenario == "other target" {
				ids[0]++
			}
			proof := accountManagementProof(t, identity, "update", ids)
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
				first := accountManagementRequest(t, router, "PUT", path, token, proof, map[string]any{"notes": "once"})
				require.Contains(t, first.Body.String(), `"success":true`)
			}
			response := accountManagementRequest(t, router, "PUT", path, credential, proof, map[string]any{"notes": "forbidden"})
			assert.Equal(t, http.StatusForbidden, response.Code, response.Body.String())
			stored, err := model.GetAccount(t.Context(), account.Id)
			require.NoError(t, err)
			assert.NotEqual(t, "forbidden", stored.Notes)
		})
	}
	proof := accountManagementProof(t, identity, "export", []int{account.Id})
	require.NoError(t, model.DB.Callback().Create().Before("gorm:create").Register("account-audit-failure", func(tx *gorm.DB) {
		if tx.Statement.Table == "audit_event_outbox" {
			_ = tx.AddError(fmt.Errorf("synthetic audit failure"))
		}
	}))
	require.NoError(t, model.LOG_DB.Callback().Create().Before("gorm:create").Register("account-log-failure", func(tx *gorm.DB) { _ = tx.AddError(fmt.Errorf("synthetic audit failure")) }))
	response := accountManagementRequest(t, router, "GET", "/api/account/export?ids="+strconv.Itoa(account.Id), token, proof, nil)
	assert.Equal(t, http.StatusInternalServerError, response.Code)
	assert.NotContains(t, response.Body.String(), "synthetic-proof-access")
	require.NoError(t, model.DB.Callback().Create().Remove("account-audit-failure"))
	require.NoError(t, model.LOG_DB.Callback().Create().Remove("account-log-failure"))
}
