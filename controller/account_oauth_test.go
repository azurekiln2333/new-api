package controller

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"testing/iotest"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type accountOAuthTestTransport func(*http.Request) (*http.Response, error)

func (transport accountOAuthTestTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	return transport(request)
}

func accountOAuthTestResponse(request *http.Request, status int, body string) *http.Response {
	return &http.Response{Request: request, StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}
}

func accountOAuthFixture(t *testing.T, transport http.RoundTripper) (*gin.Engine, service.AuthIdentity, string) {
	t.Helper()
	user, identity := setupSecurityEnrollmentTest(t)
	t.Setenv("SESSION_SECRET", common.SessionSecret)
	t.Setenv("CRYPTO_SECRET", "synthetic-account-oauth-encryption")
	passwordEnabled := common.PasswordLoginEnabled
	common.PasswordLoginEnabled = true
	t.Cleanup(func() { common.PasswordLoginEnabled = passwordEnabled })
	require.NoError(t, model.DB.Model(user).Update("role", common.RoleRootUser).Error)
	require.NoError(t, model.PublishUserAuthCache(user.Id))
	require.NoError(t, model.DB.AutoMigrate(&model.Account{}))
	bundle, err := service.CreateLoginSession(user.Id, "password", "127.0.0.1", "oauth-fixture")
	require.NoError(t, err)
	identity, err = service.ParseAccessToken(bundle.AccessToken)
	require.NoError(t, err)
	handler := NewAccountOAuthHandler(service.NewAccountOAuthEngine(&http.Client{Transport: transport}))
	router := gin.New()
	group := router.Group("/api/account/oauth", AccountOAuthRequestBoundary(), middleware.RootAuth())
	group.POST("/start", handler.Start)
	group.POST("/poll", handler.Poll)
	group.POST("/complete", handler.Complete)
	return router, identity, bundle.AccessToken
}

func accountOAuthRequest(t *testing.T, router *gin.Engine, path, token, proof string, body any) *httptest.ResponseRecorder {
	t.Helper()
	raw, err := common.Marshal(body)
	require.NoError(t, err)
	request := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/account/oauth/"+path, bytes.NewReader(raw))
	request.Header.Set("Content-Type", "application/json")
	if token != "" {
		request.Header.Set("Authorization", "Bearer "+token)
	}
	if proof != "" {
		request.Header.Set("X-Security-Proof", proof)
	}
	response := httptest.NewRecorder()
	router.ServeHTTP(response, request)
	return response
}

func accountOAuthStart(t *testing.T, router *gin.Engine, token, provider, method string) service.AccountOAuthResult {
	t.Helper()
	response := accountOAuthRequest(t, router, "start", token, "", service.AccountOAuthStartInput{Provider: provider, Method: method, Name: "Enrollment fixture"})
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	var envelope struct {
		Success bool                       `json:"success"`
		Data    service.AccountOAuthResult `json:"data"`
	}
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &envelope))
	require.True(t, envelope.Success, response.Body.String())
	return envelope.Data
}

func accountOAuthCompletion(t *testing.T, result service.AccountOAuthResult) service.AccountOAuthCompleteInput {
	t.Helper()
	address, err := url.Parse(result.AuthorizationURL)
	require.NoError(t, err)
	callback, err := url.Parse(address.Query().Get("redirect_uri"))
	require.NoError(t, err)
	callback.RawQuery = url.Values{"code": {"synthetic-authorization-code"}, "state": {address.Query().Get("state")}}.Encode()
	return service.AccountOAuthCompleteInput{FlowID: result.FlowID, CallbackURL: callback.String()}
}

func TestAccountOAuthRootProofAndBody(t *testing.T) {
	var calls atomic.Int32
	router, identity, token := accountOAuthFixture(t, accountOAuthTestTransport(func(request *http.Request) (*http.Response, error) {
		calls.Add(1)
		return nil, errors.New("must not dispatch")
	}))
	input := service.AccountOAuthStartInput{Provider: "anthropic", Method: "pkce"}
	for _, path := range []string{"start", "poll", "complete"} {
		response := accountOAuthRequest(t, router, path, "", "", input)
		assert.Equal(t, http.StatusUnauthorized, response.Code)
	}
	response := accountOAuthRequest(t, router, "start", token, "", input)
	require.Equal(t, http.StatusOK, response.Code, "an active root session starts enrollment without step-up: %s", response.Body.String())
	assert.NotContains(t, response.Body.String(), "SECURITY_PROOF_REQUIRED")
	const proof = "stale-unrelated-proof"
	for _, body := range []string{
		`{"provider":"anthropic","method":"pkce","token_url":"https://attacker.invalid"}`,
		`{"provider":"anthropic","method":"pkce","proxy_id":1}`,
		`{"provider":"anthropic","method":"pkce"} {}`,
		`{"provider":"anthropic","method":null}`,
	} {
		request := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/account/oauth/start", strings.NewReader(body))
		request.Header.Set("Authorization", "Bearer "+token)
		request.Header.Set("X-Security-Proof", proof)
		request.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		router.ServeHTTP(response, request)
		assert.Equal(t, http.StatusBadRequest, response.Code)
	}
	response = accountOAuthRequest(t, router, "start", token, proof, input)
	require.Equal(t, http.StatusOK, response.Code, "an unrelated proof header neither gates nor blocks enrollment: %s", response.Body.String())
	queryRequest := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/account/oauth/poll?state=synthetic-query-secret", strings.NewReader(`{}`))
	queryResponse := httptest.NewRecorder()
	router.ServeHTTP(queryResponse, queryRequest)
	assert.Equal(t, http.StatusBadRequest, queryResponse.Code)
	assert.Empty(t, queryRequest.URL.RawQuery)
	assert.NotContains(t, queryResponse.Body.String(), "synthetic-query-secret")
	response = accountOAuthRequest(t, router, "start", token, proof, input)
	assert.Equal(t, http.StatusOK, response.Code, "unrelated proof headers do not gate routine account creation")
	var proofRows int64
	require.NoError(t, model.DB.Model(&model.AuthFlow{}).Where("purpose = ?", model.AuthFlowPurposeSecurityProof).Count(&proofRows).Error)
	assert.Zero(t, proofRows, "enrollment does not issue a step-up proof")
	cookieRequest := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/account/oauth/start", strings.NewReader(`{"provider":"anthropic","method":"pkce"}`))
	cookieRequest.Header.Set("Content-Type", "application/json")
	cookieRequest.AddCookie(&http.Cookie{Name: "access_token", Value: token})
	cookieResponse := httptest.NewRecorder()
	router.ServeHTTP(cookieResponse, cookieRequest)
	assert.Equal(t, http.StatusUnauthorized, cookieResponse.Code, "ambient cookies cannot authorize enrollment")
	pat, _ := createScopedAccessToken(t, identity.UserID, 0, "option:write", "account_security:write")
	for _, path := range []string{"start", "poll", "complete"} {
		response := accountOAuthRequest(t, router, path, pat, "", input)
		assert.Equal(t, http.StatusForbidden, response.Code)
		assert.NotContains(t, response.Body.String(), "authorization_url")
	}
	require.NoError(t, model.DB.Model(&model.User{}).Where("id = ?", identity.UserID).Update("role", common.RoleAdminUser).Error)
	require.NoError(t, model.PublishUserAuthCache(identity.UserID))
	response = accountOAuthRequest(t, router, "start", token, "", input)
	assert.Equal(t, http.StatusForbidden, response.Code)
	assert.Zero(t, calls.Load())
}

func TestAccountOAuthPKCECredentialStorageAndReplay(t *testing.T) {
	for _, scenario := range []struct {
		name, method, responseScope, expectedScope string
	}{
		{name: "full omitted scope", method: "pkce"},
		{name: "setup omitted scope", method: "setup-token"},
		{name: "full explicit inference", method: "pkce", responseScope: `,"scope":"user:profile user:inference"`, expectedScope: "user:profile user:inference"},
		{name: "setup explicit inference", method: "setup-token", responseScope: `,"scope":"user:inference"`, expectedScope: "user:inference"},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			method := scenario.method
			var calls atomic.Int32
			var sent struct {
				CodeVerifier string `json:"code_verifier"`
				State        string `json:"state"`
				RedirectURI  string `json:"redirect_uri"`
			}
			router, identity, token := accountOAuthFixture(t, accountOAuthTestTransport(func(request *http.Request) (*http.Response, error) {
				calls.Add(1)
				assert.Equal(t, "https://platform.claude.com/v1/oauth/token", request.URL.String())
				assert.Equal(t, http.MethodPost, request.Method)
				require.NoError(t, common.DecodeJson(request.Body, &sent))
				refresh := `,"refresh_token":"synthetic-refresh-secret"`
				if method == "setup-token" {
					refresh = ""
				}
				return accountOAuthTestResponse(request, 200, `{"access_token":"synthetic-access-secret","expires_in":3600,"token_type":"Bearer"`+refresh+scenario.responseScope+`}`), nil
			}))
			started := accountOAuthStart(t, router, token, "anthropic", method)
			assert.Equal(t, "awaiting_authorization", started.Status)
			assert.Equal(t, "callback_url", started.CompletionKind)
			address, err := url.Parse(started.AuthorizationURL)
			require.NoError(t, err)
			assert.NotEqual(t, started.FlowID, address.Query().Get("state"))
			assert.Equal(t, "S256", address.Query().Get("code_challenge_method"))
			var stored model.AuthFlow
			require.NoError(t, model.DB.Where("purpose = ?", model.AuthFlowPurposeAccountOAuth).First(&stored).Error)
			assert.True(t, strings.HasPrefix(stored.Payload, "v2:"))
			assert.NotContains(t, stored.Payload, address.Query().Get("state"))
			assert.NotContains(t, stored.Payload, "Enrollment fixture")
			other, err := service.CreateLoginSession(identity.UserID, "password", "127.0.0.1", "other")
			require.NoError(t, err)
			response := accountOAuthRequest(t, router, "complete", other.AccessToken, "", accountOAuthCompletion(t, started))
			assert.Equal(t, http.StatusBadRequest, response.Code)
			assert.Zero(t, calls.Load())
			response = accountOAuthRequest(t, router, "complete", token, "", accountOAuthCompletion(t, started))
			require.Equal(t, http.StatusOK, response.Code, response.Body.String())
			var result struct {
				Data service.AccountOAuthResult `json:"data"`
			}
			require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
			assert.Equal(t, "succeeded", result.Data.Status)
			assert.Positive(t, result.Data.AccountID)
			assert.Empty(t, result.Data.AuthorizationURL)
			assert.Zero(t, result.Data.PollAfterMS)
			assert.Equal(t, "anthropic", result.Data.Platform)
			expectedType := "oauth"
			if method == "setup-token" {
				expectedType = "setup-token"
			}
			assert.Equal(t, expectedType, result.Data.Type)
			assert.Equal(t, address.Query().Get("state"), sent.State)
			challenge := sha256Base64URL(sent.CodeVerifier)
			assert.Equal(t, address.Query().Get("code_challenge"), challenge)
			account, err := model.GetAccount(t.Context(), result.Data.AccountID)
			require.NoError(t, err)
			assert.NotContains(t, account.Credentials, "synthetic-access-secret")
			credentials, err := account.OpenCredentials()
			require.NoError(t, err)
			assert.Equal(t, `"synthetic-access-secret"`, string(credentials["access_token"]))
			expectedScope := scenario.expectedScope
			if expectedScope == "" {
				expectedScope = address.Query().Get("scope")
			}
			scope, err := common.Marshal(expectedScope)
			require.NoError(t, err)
			assert.Equal(t, string(scope), string(credentials["scope"]), "preserve an explicit grant or the fixed request scope when omitted")
			if method == "setup-token" {
				assert.NotContains(t, credentials, "refresh_token")
			}
			for _, path := range []string{"poll", "complete"} {
				response = accountOAuthRequest(t, router, path, token, "", map[string]string{"flow_id": started.FlowID})
				assert.Equal(t, http.StatusOK, response.Code)
				assert.Contains(t, response.Body.String(), `"status":"succeeded"`)
				for _, secret := range []string{"synthetic-access-secret", "synthetic-refresh-secret", sent.CodeVerifier, sent.State} {
					assert.NotContains(t, response.Body.String(), secret)
				}
			}
			assert.EqualValues(t, 1, calls.Load())
			require.NoError(t, model.DB.First(&stored, stored.Id).Error)
			plain, err := common.OpenSecret(stored.Payload, fmt.Sprintf("auth_flows/account_oauth/%d", stored.Id))
			require.NoError(t, err)
			assert.NotContains(t, string(plain), sent.CodeVerifier)
			assert.NotContains(t, string(plain), sent.State)
			var audits []model.AuditEventOutbox
			require.NoError(t, model.DB.Where("action LIKE ?", "account.oauth.%").Find(&audits).Error)
			assert.Len(t, audits, 3)
			auditJSON, err := common.Marshal(audits)
			require.NoError(t, err)
			for _, secret := range []string{started.FlowID, sent.State, sent.CodeVerifier, "synthetic-access-secret", "synthetic-refresh-secret"} {
				assert.NotContains(t, string(auditJSON), secret)
			}
		})
	}
}

func sha256Base64URL(value string) string {
	digest := sha256.Sum256([]byte(value))
	return base64.RawURLEncoding.EncodeToString(digest[:])
}

func TestAccountOAuthCallbackBindingBeforeExchange(t *testing.T) {
	var calls atomic.Int32
	router, _, token := accountOAuthFixture(t, accountOAuthTestTransport(func(request *http.Request) (*http.Response, error) {
		calls.Add(1)
		return accountOAuthTestResponse(request, 200, `{"access_token":"safe-access","refresh_token":"safe-refresh","expires_in":3600}`), nil
	}))
	started := accountOAuthStart(t, router, token, "anthropic", "pkce")
	valid := accountOAuthCompletion(t, started)
	for _, callback := range []string{
		strings.Replace(valid.CallbackURL, "platform.claude.com", "attacker.invalid", 1),
		valid.CallbackURL + "&state=duplicate",
		valid.CallbackURL + "&error=access_denied",
		strings.Replace(valid.CallbackURL, "state=", "state=wrong-", 1),
		valid.CallbackURL + "#fragment",
		strings.Replace(valid.CallbackURL, "/oauth/code/callback", "/other", 1),
	} {
		response := accountOAuthRequest(t, router, "complete", token, "", service.AccountOAuthCompleteInput{FlowID: started.FlowID, CallbackURL: callback})
		assert.Equal(t, http.StatusBadRequest, response.Code, callback)
	}
	response := accountOAuthRequest(t, router, "complete", token, "", service.AccountOAuthCompleteInput{FlowID: started.FlowID, Code: "code-without-returned-state"})
	assert.Equal(t, http.StatusBadRequest, response.Code)
	assert.Zero(t, calls.Load())
	response = accountOAuthRequest(t, router, "complete", token, "", valid)
	assert.Equal(t, http.StatusOK, response.Code, response.Body.String())
	assert.EqualValues(t, 1, calls.Load())
}

func TestAccountOAuthConcurrentCompletionAndRevocation(t *testing.T) {
	for _, scenario := range []string{"active", "session revoked", "root downgraded", "auth version changed"} {
		t.Run(scenario, func(t *testing.T) {
			entered, release := make(chan struct{}), make(chan struct{})
			var calls atomic.Int32
			router, identity, token := accountOAuthFixture(t, accountOAuthTestTransport(func(request *http.Request) (*http.Response, error) {
				if calls.Add(1) == 1 {
					close(entered)
				}
				<-release
				return accountOAuthTestResponse(request, 200, `{"access_token":"concurrent-access","refresh_token":"concurrent-refresh","expires_in":3600}`), nil
			}))
			started := accountOAuthStart(t, router, token, "anthropic", "pkce")
			input := accountOAuthCompletion(t, started)
			body, err := common.Marshal(input)
			require.NoError(t, err)
			done := make(chan *httptest.ResponseRecorder, 1)
			go func() {
				request := httptest.NewRequest(http.MethodPost, "/api/account/oauth/complete", bytes.NewReader(body))
				request.Header.Set("Content-Type", "application/json")
				request.Header.Set("Authorization", "Bearer "+token)
				response := httptest.NewRecorder()
				router.ServeHTTP(response, request)
				done <- response
			}()
			select {
			case <-entered:
			case <-time.After(10 * time.Second):
				close(release)
				t.Fatal("exchange did not reach controlled transport")
			}
			second := accountOAuthRequest(t, router, "complete", token, "", input)
			assert.Equal(t, http.StatusOK, second.Code, second.Body.String())
			assert.Contains(t, second.Body.String(), `"status":"processing"`)
			switch scenario {
			case "session revoked":
				_, err := model.RevokeUserSession(identity.UserID, identity.SessionID, "oauth-test")
				require.NoError(t, err)
			case "root downgraded":
				require.NoError(t, model.DB.Model(&model.User{}).Where("id = ?", identity.UserID).Update("role", common.RoleAdminUser).Error)
			case "auth version changed":
				require.NoError(t, model.DB.Model(&model.User{}).Where("id = ?", identity.UserID).Update("auth_version", identity.UserAuthVersion+1).Error)
			}
			close(release)
			first := <-done
			var count int64
			require.NoError(t, model.DB.Model(&model.Account{}).Count(&count).Error)
			assert.EqualValues(t, 1, calls.Load())
			if scenario != "active" {
				assert.Equal(t, http.StatusForbidden, first.Code)
				assert.Zero(t, count)
				var row model.AuthFlow
				require.NoError(t, model.DB.Where("purpose = ?", model.AuthFlowPurposeAccountOAuth).First(&row).Error)
				plain, err := common.OpenSecret(row.Payload, fmt.Sprintf("auth_flows/account_oauth/%d", row.Id))
				require.NoError(t, err)
				var payload model.AccountOAuthPayload
				require.NoError(t, common.Unmarshal(plain, &payload))
				clear(plain)
				assert.Equal(t, model.AccountOAuthFailed, payload.Status)
				assert.Empty(t, payload.CodeVerifier)
				assert.Empty(t, payload.State)
				assert.Empty(t, payload.ClaimID)
			} else {
				assert.Equal(t, http.StatusOK, first.Code, first.Body.String())
				assert.EqualValues(t, 1, count)
			}
		})
	}
}

func TestAccountOAuthProviderFailureIsTerminalAndValueFree(t *testing.T) {
	for _, scenario := range []string{"rejected", "redirect", "malformed", "missing refresh", "full scope without inference", "setup scope without inference", "empty scope", "null scope", "oversized", "transport"} {
		t.Run(scenario, func(t *testing.T) {
			var calls atomic.Int32
			router, _, token := accountOAuthFixture(t, accountOAuthTestTransport(func(request *http.Request) (*http.Response, error) {
				calls.Add(1)
				switch scenario {
				case "rejected":
					return accountOAuthTestResponse(request, 400, `{"error":"synthetic-private-token-secret"}`), nil
				case "redirect":
					response := accountOAuthTestResponse(request, 307, "")
					response.Header.Set("Location", "https://attacker.invalid/?code=synthetic-private-token-secret")
					return response, nil
				case "malformed":
					return accountOAuthTestResponse(request, 200, `{"access_token":`), nil
				case "missing refresh":
					return accountOAuthTestResponse(request, 200, `{"access_token":"synthetic-private-token-secret","expires_in":3600}`), nil
				case "full scope without inference":
					return accountOAuthTestResponse(request, 200, `{"access_token":"synthetic-private-token-secret","refresh_token":"synthetic-private-refresh","expires_in":3600,"scope":"user:profile"}`), nil
				case "empty scope":
					return accountOAuthTestResponse(request, 200, `{"access_token":"synthetic-private-token-secret","refresh_token":"synthetic-private-refresh","expires_in":3600,"scope":""}`), nil
				case "setup scope without inference":
					return accountOAuthTestResponse(request, 200, `{"access_token":"synthetic-private-token-secret","refresh_token":"synthetic-private-refresh","expires_in":3600,"scope":"user:profile"}`), nil
				case "null scope":
					return accountOAuthTestResponse(request, 200, `{"access_token":"synthetic-private-token-secret","refresh_token":"synthetic-private-refresh","expires_in":3600,"scope":null}`), nil
				case "oversized":
					return accountOAuthTestResponse(request, 200, strings.Repeat("x", (1<<20)+1)), nil
				default:
					return nil, errors.New("synthetic-private-token-secret")
				}
			}))
			method := "pkce"
			if scenario == "setup scope without inference" {
				method = "setup-token"
			}
			started := accountOAuthStart(t, router, token, "anthropic", method)
			response := accountOAuthRequest(t, router, "complete", token, "", accountOAuthCompletion(t, started))
			assert.Equal(t, http.StatusBadGateway, response.Code)
			assert.NotContains(t, response.Body.String(), "synthetic-private-token-secret")
			response = accountOAuthRequest(t, router, "poll", token, "", map[string]string{"flow_id": started.FlowID})
			assert.Equal(t, http.StatusOK, response.Code)
			assert.Contains(t, response.Body.String(), `"status":"failed"`)
			response = accountOAuthRequest(t, router, "complete", token, "", map[string]string{"flow_id": started.FlowID})
			assert.Contains(t, response.Body.String(), `"status":"failed"`)
			assert.EqualValues(t, 1, calls.Load())
			var count int64
			require.NoError(t, model.DB.Model(&model.Account{}).Count(&count).Error)
			assert.Zero(t, count)
		})
	}
}

func TestAccountOAuthExpiryAuditRollbackAndFlowAAD(t *testing.T) {
	for _, scenario := range []string{"expiry", "aad", "audit", "account"} {
		t.Run(scenario, func(t *testing.T) {
			var calls atomic.Int32
			router, identity, token := accountOAuthFixture(t, accountOAuthTestTransport(func(request *http.Request) (*http.Response, error) {
				calls.Add(1)
				return accountOAuthTestResponse(request, 200, `{"access_token":"atomic-access","refresh_token":"atomic-refresh","expires_in":3600}`), nil
			}))
			started := accountOAuthStart(t, router, token, "anthropic", "pkce")
			var row model.AuthFlow
			require.NoError(t, model.DB.Where("purpose = ?", model.AuthFlowPurposeAccountOAuth).First(&row).Error)
			switch scenario {
			case "expiry":
				require.NoError(t, model.DB.Model(&row).Update("expires_at", time.Now().Add(-time.Second)).Error)
			case "aad":
				second := accountOAuthStart(t, router, token, "anthropic", "pkce")
				other, err := model.GetAccountOAuthFlow(t.Context(), identity, second.FlowID)
				require.NoError(t, err)
				require.NoError(t, model.DB.Model(&row).Update("payload", other.Row.Payload).Error)
			case "audit", "account":
				require.NoError(t, model.DB.Callback().Create().Before("gorm:create").Register("oauth_atomic_failure", func(tx *gorm.DB) {
					if scenario == "account" && tx.Statement.Table == "accounts" {
						_ = tx.AddError(errors.New("private database failure"))
					}
					if scenario == "audit" && tx.Statement.Table == "audit_event_outbox" {
						if draft, ok := tx.Statement.Dest.(*model.AuditEventOutbox); ok && draft.Action == "account.oauth.succeeded" {
							_ = tx.AddError(errors.New("private audit failure"))
						}
					}
				}))
				t.Cleanup(func() { assert.NoError(t, model.DB.Callback().Create().Remove("oauth_atomic_failure")) })
			}
			response := accountOAuthRequest(t, router, "complete", token, "", accountOAuthCompletion(t, started))
			assert.GreaterOrEqual(t, response.Code, 400)
			assert.NotContains(t, response.Body.String(), "private")
			var count int64
			require.NoError(t, model.DB.Model(&model.Account{}).Count(&count).Error)
			assert.Zero(t, count)
			expectedCalls := int32(0)
			if scenario == "audit" || scenario == "account" {
				expectedCalls = 1
				response = accountOAuthRequest(t, router, "complete", token, "", map[string]string{"flow_id": started.FlowID})
				assert.Contains(t, response.Body.String(), `"status":"failed"`)
			}
			assert.Equal(t, expectedCalls, calls.Load())
			if scenario == "expiry" {
				require.NoError(t, model.DB.First(&row, row.Id).Error)
				assert.Empty(t, row.Payload, "expired ciphertext is scrubbed")
			}
		})
	}
}

func TestAccountOAuthCodexVerifiesOIDCAndKeepsIdentity(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	for _, scenario := range []string{"valid", "nonce", "issuer", "audience", "expired", "wrong signature"} {
		t.Run(scenario, func(t *testing.T) {
			var nonce string
			var exchanges atomic.Int32
			router, _, token := accountOAuthFixture(t, accountOAuthTestTransport(func(request *http.Request) (*http.Response, error) {
				if request.Method == http.MethodGet {
					assert.Equal(t, "https://auth.openai.com/.well-known/jwks.json", request.URL.String())
					keys, err := common.Marshal(map[string]any{"keys": []any{map[string]any{"kty": "RSA", "alg": "RS256", "use": "sig", "kid": "fixture", "n": base64.RawURLEncoding.EncodeToString(key.N.Bytes()), "e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(key.E)).Bytes())}}})
					require.NoError(t, err)
					return accountOAuthTestResponse(request, 200, string(keys)), nil
				}
				exchanges.Add(1)
				assert.Equal(t, "https://auth.openai.com/oauth/token", request.URL.String())
				claims := jwt.MapClaims{"iss": "https://auth.openai.com", "aud": "app_EMoamEEZ73f0CkXaXp7hrann", "sub": "verified-user", "iat": time.Now().Unix(), "exp": time.Now().Add(time.Hour).Unix(), "nonce": nonce, "email": "fixture@example.com", "https://api.openai.com/auth": map[string]any{"chatgpt_account_id": "personal-account", "chatgpt_user_id": "verified-user", "chatgpt_plan_type": "pro", "organizations": []any{map[string]any{"id": "workspace-not-account", "is_default": true}}}}
				signingKey := key
				switch scenario {
				case "nonce":
					claims["nonce"] = "wrong"
				case "issuer":
					claims["iss"] = "https://attacker.invalid"
				case "audience":
					claims["aud"] = "other-client"
				case "expired":
					claims["exp"] = time.Now().Add(-time.Minute).Unix()
				case "wrong signature":
					var err error
					signingKey, err = rsa.GenerateKey(rand.Reader, 2048)
					require.NoError(t, err)
				}
				idToken := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
				idToken.Header["kid"] = "fixture"
				signed, err := idToken.SignedString(signingKey)
				require.NoError(t, err)
				body, err := common.Marshal(map[string]any{"access_token": "codex-access", "refresh_token": "codex-refresh", "id_token": signed, "expires_in": 3600, "token_type": "Bearer"})
				require.NoError(t, err)
				return accountOAuthTestResponse(request, 200, string(body)), nil
			}))
			started := accountOAuthStart(t, router, token, "openai", "pkce")
			address, err := url.Parse(started.AuthorizationURL)
			require.NoError(t, err)
			nonce = address.Query().Get("nonce")
			require.NotEmpty(t, nonce)
			response := accountOAuthRequest(t, router, "complete", token, "", accountOAuthCompletion(t, started))
			var accounts []model.Account
			require.NoError(t, model.DB.Find(&accounts).Error)
			if scenario != "valid" {
				assert.Equal(t, http.StatusBadGateway, response.Code)
				assert.Empty(t, accounts)
			} else {
				require.Equal(t, http.StatusOK, response.Code, response.Body.String())
				require.Len(t, accounts, 1)
				credentials, err := accounts[0].OpenCredentials()
				require.NoError(t, err)
				assert.Equal(t, `"personal-account"`, string(credentials["account_id"]))
				assert.Equal(t, `"workspace-not-account"`, string(credentials["organization_id"]))
				assert.Equal(t, `"codex-refresh"`, string(credentials["refresh_token"]))
			}
			assert.EqualValues(t, 1, exchanges.Load())
			assert.NotContains(t, response.Body.String(), "codex-access")
			assert.NotContains(t, response.Body.String(), "codex-refresh")
			assert.NotContains(t, response.Body.String(), nonce)
		})
	}
}

func TestAccountOAuthFlowLimitAndUnconfiguredSecret(t *testing.T) {
	router, _, token := accountOAuthFixture(t, accountOAuthTestTransport(func(request *http.Request) (*http.Response, error) { return nil, errors.New("unused") }))
	for range 3 {
		accountOAuthStart(t, router, token, "anthropic", "pkce")
	}
	response := accountOAuthRequest(t, router, "start", token, "", service.AccountOAuthStartInput{Provider: "anthropic", Method: "pkce"})
	assert.Equal(t, http.StatusTooManyRequests, response.Code)
	t.Setenv("SESSION_SECRET", "")
	response = accountOAuthRequest(t, router, "start", token, "", service.AccountOAuthStartInput{Provider: "anthropic", Method: "pkce"})
	assert.Equal(t, http.StatusBadRequest, response.Code)
	assert.NotContains(t, response.Body.String(), "authorization_url")
}

// Gemini fixtures exercise only the fixed token/JWKS endpoints. Any profile,
// Drive, project or onboarding request is an unexpected side effect.
type accountOAuthGeminiUpstream struct {
	t          *testing.T
	key        *rsa.PrivateKey
	signingKey *rsa.PrivateKey
	nonce      string
	clientID   string
	scope      string
	claims     func(jwt.MapClaims)
	token      func(map[string]any)
	form       url.Values
	exchanges  atomic.Int32
	keyReads   atomic.Int32
}

func (upstream *accountOAuthGeminiUpstream) RoundTrip(request *http.Request) (*http.Response, error) {
	t := upstream.t
	if request.Method == http.MethodGet && request.URL.String() == "https://www.googleapis.com/oauth2/v3/certs" {
		upstream.keyReads.Add(1)
		keys, err := common.Marshal(map[string]any{"keys": []any{map[string]any{
			"kty": "RSA", "alg": "RS256", "use": "sig", "kid": "gemini-fixture",
			"n": base64.RawURLEncoding.EncodeToString(upstream.key.N.Bytes()),
			"e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(upstream.key.E)).Bytes()),
		}}})
		require.NoError(t, err)
		return accountOAuthTestResponse(request, http.StatusOK, string(keys)), nil
	}
	if request.Method != http.MethodPost || request.URL.String() != "https://oauth2.googleapis.com/token" {
		assert.Fail(t, "unexpected Gemini metadata/provisioning request", "%s %s", request.Method, request.URL)
		return nil, errors.New("unexpected Gemini request")
	}
	upstream.exchanges.Add(1)
	assert.Equal(t, "application/x-www-form-urlencoded", request.Header.Get("Content-Type"))
	assert.Empty(t, request.Header.Get("Authorization"), "no dashboard bearer forwarded upstream")
	raw, err := io.ReadAll(request.Body)
	require.NoError(t, err)
	upstream.form, err = url.ParseQuery(string(raw))
	require.NoError(t, err)
	assert.Equal(t, "authorization_code", upstream.form.Get("grant_type"))
	assert.Equal(t, "synthetic-authorization-code", upstream.form.Get("code"))
	claims := jwt.MapClaims{
		"iss": "https://accounts.google.com", "aud": upstream.clientID, "sub": "google-subject-123",
		"iat": time.Now().Unix(), "exp": time.Now().Add(time.Hour).Unix(), "nonce": upstream.nonce,
		"email": "gemini@example.com", "email_verified": true,
	}
	if upstream.claims != nil {
		upstream.claims(claims)
	}
	key := upstream.key
	if upstream.signingKey != nil {
		key = upstream.signingKey
	}
	idToken := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
	idToken.Header["kid"] = "gemini-fixture"
	signed, err := idToken.SignedString(key)
	require.NoError(t, err)
	values := map[string]any{
		"access_token": "synthetic-gemini-access", "refresh_token": "synthetic-gemini-refresh",
		"id_token": signed, "token_type": "Bearer", "expires_in": 90,
	}
	if upstream.scope != "" {
		values["scope"] = upstream.scope
	}
	if upstream.token != nil {
		upstream.token(values)
	}
	body, err := common.Marshal(values)
	require.NoError(t, err)
	return accountOAuthTestResponse(request, http.StatusOK, string(body)), nil
}

func TestAccountOAuthGeminiProfilesUseFixedCallbackClientAndScope(t *testing.T) {
	for _, profile := range []struct{ method, clientID, callback, scope string }{
		{"code_assist", "681255809395-oo8ft2oprdrnp9e3aqf6av3hmdib135j.apps.googleusercontent.com", "https://codeassist.google.com/authcode", "openid https://www.googleapis.com/auth/cloud-platform https://www.googleapis.com/auth/userinfo.email https://www.googleapis.com/auth/userinfo.profile"},
		{"google_one", "681255809395-oo8ft2oprdrnp9e3aqf6av3hmdib135j.apps.googleusercontent.com", "https://codeassist.google.com/authcode", "openid https://www.googleapis.com/auth/cloud-platform https://www.googleapis.com/auth/userinfo.email https://www.googleapis.com/auth/userinfo.profile"},
		{"ai_studio", "synthetic-custom-client.apps.googleusercontent.com", "http://localhost:1455/auth/callback", "openid https://www.googleapis.com/auth/cloud-platform https://www.googleapis.com/auth/generative-language.retriever"},
	} {
		t.Run(profile.method, func(t *testing.T) {
			t.Setenv("GEMINI_CLI_OAUTH_CLIENT_SECRET", "synthetic-built-in-client-secret")
			t.Setenv("GEMINI_OAUTH_CLIENT_ID", "synthetic-custom-client.apps.googleusercontent.com")
			t.Setenv("GEMINI_OAUTH_CLIENT_SECRET", "synthetic-custom-client-secret")
			var calls atomic.Int32
			router, identity, token := accountOAuthFixture(t, accountOAuthTestTransport(func(*http.Request) (*http.Response, error) {
				calls.Add(1)
				return nil, errors.New("start and poll must not dispatch")
			}))
			for _, field := range []string{"client_id", "client_secret", "redirect_uri", "token_url", "scope", "project_id"} {
				response := accountOAuthRequest(t, router, "start", token, "", map[string]string{"provider": "gemini", "method": profile.method, field: "https://attacker.invalid"})
				assert.Equal(t, http.StatusBadRequest, response.Code)
			}
			started := accountOAuthStart(t, router, token, "gemini", profile.method)
			address, err := url.Parse(started.AuthorizationURL)
			require.NoError(t, err)
			assert.Equal(t, "https://accounts.google.com/o/oauth2/v2/auth", address.Scheme+"://"+address.Host+address.Path)
			query := address.Query()
			assert.Equal(t, profile.clientID, query.Get("client_id"))
			assert.Equal(t, profile.callback, query.Get("redirect_uri"))
			assert.Equal(t, profile.scope, query.Get("scope"))
			assert.Equal(t, "code", query.Get("response_type"))
			assert.Equal(t, "S256", query.Get("code_challenge_method"))
			assert.Equal(t, "offline", query.Get("access_type"))
			assert.Equal(t, "consent", query.Get("prompt"))
			assert.False(t, query.Has("include_granted_scopes"), "Gemini profiles must not request previously granted scopes")
			assert.Len(t, query.Get("state"), 43)
			assert.Len(t, query.Get("nonce"), 43)
			assert.NotEqual(t, query.Get("state"), query.Get("nonce"))
			assert.NotEqual(t, started.FlowID, query.Get("state"))
			assert.NotContains(t, started.AuthorizationURL, "client-secret")
			flow, err := model.GetAccountOAuthFlow(t.Context(), identity, started.FlowID)
			require.NoError(t, err)
			assert.Equal(t, query.Get("code_challenge"), sha256Base64URL(flow.Payload.CodeVerifier))
			for _, secret := range []string{query.Get("state"), query.Get("nonce"), flow.Payload.CodeVerifier, "synthetic-built-in-client-secret", "synthetic-custom-client-secret"} {
				assert.NotContains(t, flow.Row.Payload, secret)
			}
			// Configuration changes cannot retarget an already created flow.
			t.Setenv("GEMINI_OAUTH_CLIENT_ID", "replacement.apps.googleusercontent.com")
			t.Setenv("GEMINI_OAUTH_CLIENT_SECRET", "replacement-secret")
			response := accountOAuthRequest(t, router, "poll", token, "", map[string]string{"flow_id": started.FlowID})
			require.Equal(t, http.StatusOK, response.Code, response.Body.String())
			var envelope struct {
				Data service.AccountOAuthResult `json:"data"`
			}
			require.NoError(t, common.Unmarshal(response.Body.Bytes(), &envelope))
			assert.Equal(t, started.AuthorizationURL, envelope.Data.AuthorizationURL)
			assert.Zero(t, calls.Load())
		})
	}
}

func TestAccountOAuthGeminiConfigurationFailureDoesNotSpendProof(t *testing.T) {
	for _, scenario := range []struct{ name, method, cliSecret, clientID, clientSecret string }{
		{"missing built-in secret", "code_assist", "", "custom.apps.googleusercontent.com", "configured-custom"},
		{"Google One cannot borrow custom secret", "google_one", "", "custom.apps.googleusercontent.com", "configured-custom"},
		{"missing AI Studio client", "ai_studio", "configured-cli", "", "configured-custom"},
		{"missing AI Studio secret", "ai_studio", "configured-cli", "custom.apps.googleusercontent.com", ""},
		{"AI Studio cannot borrow built-in client", "ai_studio", "configured-cli", "681255809395-oo8ft2oprdrnp9e3aqf6av3hmdib135j.apps.googleusercontent.com", "configured-custom"},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			t.Setenv("GEMINI_CLI_OAUTH_CLIENT_SECRET", scenario.cliSecret)
			t.Setenv("GEMINI_OAUTH_CLIENT_ID", scenario.clientID)
			t.Setenv("GEMINI_OAUTH_CLIENT_SECRET", scenario.clientSecret)
			var calls atomic.Int32
			router, _, token := accountOAuthFixture(t, accountOAuthTestTransport(func(*http.Request) (*http.Response, error) {
				calls.Add(1)
				return nil, errors.New("configuration failure must not dispatch")
			}))
			response := accountOAuthRequest(t, router, "start", token, "", service.AccountOAuthStartInput{Provider: "gemini", Method: scenario.method})
			assert.Equal(t, http.StatusBadRequest, response.Code)
			assert.Contains(t, response.Body.String(), "ACCOUNT_OAUTH_CONFIGURATION")
			assert.NotContains(t, response.Body.String(), "authorization_url")
			var flows, proofRows int64
			require.NoError(t, model.DB.Model(&model.AuthFlow{}).Where("purpose = ?", model.AuthFlowPurposeAccountOAuth).Count(&flows).Error)
			require.NoError(t, model.DB.Model(&model.AuthFlow{}).Where("purpose = ?", model.AuthFlowPurposeSecurityProof).Count(&proofRows).Error)
			assert.Zero(t, flows, "preflight writes no durable flow")
			assert.Zero(t, proofRows, "routine creation spends no step-up proof")
			assert.Zero(t, calls.Load())
		})
	}
	// Only the three fixed profiles exist; any other Gemini method must fail
	// before durable state, so it can never inherit a client or account type.
	t.Setenv("GEMINI_CLI_OAUTH_CLIENT_SECRET", "synthetic-built-in-client-secret")
	var calls atomic.Int32
	router, _, token := accountOAuthFixture(t, accountOAuthTestTransport(func(*http.Request) (*http.Response, error) {
		calls.Add(1)
		return nil, errors.New("unsupported method must not dispatch")
	}))
	response := accountOAuthRequest(t, router, "start", token, "", service.AccountOAuthStartInput{Provider: "gemini", Method: "web"})
	assert.Equal(t, http.StatusBadRequest, response.Code)
	assert.Contains(t, response.Body.String(), "ACCOUNT_OAUTH_UNSUPPORTED")
	var flows int64
	require.NoError(t, model.DB.Model(&model.AuthFlow{}).Where("purpose = ?", model.AuthFlowPurposeAccountOAuth).Count(&flows).Error)
	assert.Zero(t, flows)
	assert.Zero(t, calls.Load())
}

func TestAccountOAuthGeminiVerifiesOIDCNonceIssuerAudienceAndExpiry(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	wrongKey, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	for _, scenario := range []string{"valid", "extra scope", "missing id token", "malformed id token", "nonce", "issuer", "audience", "expired", "future iat", "missing iat", "future nbf", "empty sub", "wrong azp", "multi audience without azp", "access token hash", "wrong signature"} {
		t.Run(scenario, func(t *testing.T) {
			t.Setenv("GEMINI_CLI_OAUTH_CLIENT_SECRET", "synthetic-built-in-client-secret")
			upstream := &accountOAuthGeminiUpstream{t: t, key: key, claims: func(claims jwt.MapClaims) {
				switch scenario {
				case "nonce":
					claims["nonce"] = "other-flow-nonce"
				case "issuer":
					claims["iss"] = "https://attacker.invalid"
				case "audience":
					claims["aud"] = "other-client.apps.googleusercontent.com"
				case "expired":
					claims["exp"] = time.Now().Add(-time.Minute).Unix()
				case "future iat":
					claims["iat"] = time.Now().Add(5 * time.Minute).Unix()
				case "missing iat":
					delete(claims, "iat")
				case "future nbf":
					claims["nbf"] = time.Now().Add(5 * time.Minute).Unix()
				case "empty sub":
					claims["sub"] = ""
				case "wrong azp":
					claims["azp"] = "other-client.apps.googleusercontent.com"
				case "multi audience without azp":
					claims["aud"] = []string{claims["aud"].(string), "other-client"}
				case "access token hash":
					claims["at_hash"] = "wrong-access-token-hash"
				}
			}}
			if scenario == "wrong signature" {
				upstream.signingKey = wrongKey
			}
			if scenario == "missing id token" || scenario == "malformed id token" {
				upstream.token = func(values map[string]any) {
					if scenario == "malformed id token" {
						values["id_token"] = "synthetic-not-a-jwt"
						return
					}
					delete(values, "id_token")
				}
			}
			router, _, token := accountOAuthFixture(t, upstream)
			started := accountOAuthStart(t, router, token, "gemini", "code_assist")
			address, err := url.Parse(started.AuthorizationURL)
			require.NoError(t, err)
			upstream.nonce, upstream.clientID = address.Query().Get("nonce"), address.Query().Get("client_id")
			if scenario == "valid" || scenario == "extra scope" {
				upstream.scope = address.Query().Get("scope")
				if scenario == "extra scope" {
					upstream.scope += " https://www.googleapis.com/auth/drive.readonly"
				}
			}
			response := accountOAuthRequest(t, router, "complete", token, "", accountOAuthCompletion(t, started))
			var accounts []model.Account
			require.NoError(t, model.DB.Find(&accounts).Error)
			if scenario == "valid" {
				require.Equal(t, http.StatusOK, response.Code, response.Body.String())
				require.Len(t, accounts, 1)
				credentials, err := accounts[0].OpenCredentials()
				require.NoError(t, err)
				assert.Equal(t, `"google-subject-123"`, string(credentials["subject"]))
				assert.Equal(t, `"https://accounts.google.com"`, string(credentials["issuer"]))
			} else {
				assert.Equal(t, http.StatusBadGateway, response.Code, response.Body.String())
				assert.Empty(t, accounts)
			}
			for _, secret := range []string{"synthetic-gemini-access", "synthetic-gemini-refresh", "synthetic-built-in-client-secret", upstream.nonce} {
				assert.NotContains(t, response.Body.String(), secret)
			}
			response = accountOAuthRequest(t, router, "complete", token, "", accountOAuthCompletion(t, started))
			assert.Equal(t, http.StatusOK, response.Code)
			assert.EqualValues(t, 1, upstream.exchanges.Load(), "terminal outcome never re-exchanges the code")
			if scenario == "extra scope" {
				assert.Contains(t, response.Body.String(), `"status":"failed"`)
				assert.Contains(t, response.Body.String(), "ACCOUNT_OAUTH_PROVIDER_FAILED")
			}
			if scenario == "valid" {
				assert.Positive(t, upstream.keyReads.Load())
			}
		})
	}
}

func TestAccountOAuthGeminiStoresRefreshClientBindingAndTruthfulExpiry(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	for _, scenario := range []struct {
		method  string
		refresh bool
	}{
		{"code_assist", true}, {"google_one", true}, {"ai_studio", true}, {"ai_studio", false},
	} {
		t.Run(fmt.Sprintf("%s/refresh=%t", scenario.method, scenario.refresh), func(t *testing.T) {
			t.Setenv("GEMINI_CLI_OAUTH_CLIENT_SECRET", "synthetic-built-in-client-secret")
			t.Setenv("GEMINI_OAUTH_CLIENT_ID", "original-client.apps.googleusercontent.com")
			t.Setenv("GEMINI_OAUTH_CLIENT_SECRET", "synthetic-original-custom-secret")
			upstream := &accountOAuthGeminiUpstream{t: t, key: key, token: func(values map[string]any) {
				if !scenario.refresh {
					delete(values, "refresh_token")
				}
			}}
			router, identity, token := accountOAuthFixture(t, upstream)
			started := accountOAuthStart(t, router, token, "gemini", scenario.method)
			address, err := url.Parse(started.AuthorizationURL)
			require.NoError(t, err)
			upstream.nonce, upstream.clientID = address.Query().Get("nonce"), address.Query().Get("client_id")
			// A restarted worker has different operator config. It must consume
			// the original sealed binding, not substitute a different client.
			t.Setenv("GEMINI_OAUTH_CLIENT_ID", "replacement-client.apps.googleusercontent.com")
			t.Setenv("GEMINI_OAUTH_CLIENT_SECRET", "synthetic-replacement-secret")
			t.Setenv("GEMINI_CLI_OAUTH_CLIENT_SECRET", "synthetic-replacement-cli-secret")
			restarted := service.NewAccountOAuthEngine(&http.Client{Transport: upstream})
			pending, err := restarted.Poll(t.Context(), identity, started.FlowID, model.AccountOAuthAudit{})
			require.NoError(t, err)
			assert.Equal(t, started.AuthorizationURL, pending.AuthorizationURL)
			before := time.Now()
			result, err := restarted.Complete(t.Context(), identity, accountOAuthCompletion(t, started), model.AccountOAuthAudit{})
			after := time.Now()
			require.NoError(t, err)
			require.Equal(t, model.AccountOAuthSucceeded, result.Status)
			account, err := model.GetAccount(t.Context(), result.AccountID)
			require.NoError(t, err)
			assert.Equal(t, "gemini", account.Platform)
			assert.Equal(t, "oauth", account.Type)
			credentials, err := account.OpenCredentials()
			require.NoError(t, err)
			secret := "synthetic-built-in-client-secret"
			if scenario.method == "ai_studio" {
				secret = "synthetic-original-custom-secret"
			}
			assert.Equal(t, upstream.clientID, upstream.form.Get("client_id"))
			assert.Equal(t, secret, upstream.form.Get("client_secret"))
			assert.Equal(t, address.Query().Get("redirect_uri"), upstream.form.Get("redirect_uri"))
			assert.Equal(t, address.Query().Get("code_challenge"), sha256Base64URL(upstream.form.Get("code_verifier")))
			for name, expected := range map[string]string{"client_id": upstream.clientID, "oauth_type": scenario.method, "access_token": "synthetic-gemini-access", "profile_status": "pending", "scope": address.Query().Get("scope")} {
				var actual string
				require.NoError(t, common.Unmarshal(credentials[name], &actual), name)
				assert.Equal(t, expected, actual, name)
			}
			// Only the caller-issued AI Studio client is bound to the account, so a
			// refresh keeps the original identity. The built-in CLI secret stays in
			// server configuration and is never duplicated into account state.
			if scenario.method == "ai_studio" {
				assert.Equal(t, `"synthetic-original-custom-secret"`, string(credentials["client_secret"]))
			} else {
				assert.NotContains(t, credentials, "client_secret")
			}
			if scenario.refresh {
				assert.Equal(t, `"synthetic-gemini-refresh"`, string(credentials["refresh_token"]))
			} else {
				assert.NotContains(t, credentials, "refresh_token")
			}
			var expiry string
			require.NoError(t, common.Unmarshal(credentials["expires_at"], &expiry))
			expiresAt, err := time.Parse(time.RFC3339, expiry)
			require.NoError(t, err)
			assert.GreaterOrEqual(t, expiresAt.Unix(), before.Unix()+90)
			assert.LessOrEqual(t, expiresAt.Unix(), after.Unix()+90, "no fake minimum or extra validity after verification")
			for _, name := range []string{"project_id", "tier_id", "plan_type", "quota"} {
				assert.NotContains(t, credentials, name)
			}
			assert.Empty(t, account.UsageSnapshot)
			view, err := service.AccountManagementView(account)
			require.NoError(t, err)
			projection, err := common.Marshal(view)
			require.NoError(t, err)
			var flowRow model.AuthFlow
			require.NoError(t, model.DB.Where("purpose = ?", model.AuthFlowPurposeAccountOAuth).First(&flowRow).Error)
			terminal, err := common.OpenSecret(flowRow.Payload, fmt.Sprintf("auth_flows/account_oauth/%d", flowRow.Id))
			require.NoError(t, err)
			var audits []model.AuditEventOutbox
			require.NoError(t, model.DB.Where("action LIKE ?", "account.oauth.%").Find(&audits).Error)
			auditJSON, err := common.Marshal(audits)
			require.NoError(t, err)
			for _, value := range []string{secret, "synthetic-gemini-access", "synthetic-gemini-refresh", upstream.form.Get("code_verifier"), upstream.nonce} {
				assert.NotContains(t, account.Credentials, value)
				assert.NotContains(t, string(projection), value)
				assert.NotContains(t, string(terminal), value)
				assert.NotContains(t, string(auditJSON), value)
			}
			assert.EqualValues(t, 1, upstream.exchanges.Load())
			assert.EqualValues(t, 1, upstream.keyReads.Load())
			response := accountOAuthRequest(t, router, "poll", token, "", map[string]string{"flow_id": started.FlowID})
			assert.Equal(t, http.StatusOK, response.Code)
			assert.Contains(t, response.Body.String(), `"status":"succeeded"`)
		})
	}
}

// The sealed payload is the only place a confidential client binding lives, so
// every bound is revalidated when it is reopened rather than trusted on write.
// Mutations go through the encoded payload so this suite compiles against the
// pre-increment model and stays a behavioral regression.
func TestAccountOAuthGeminiSealedPayloadBoundaries(t *testing.T) {
	for _, scenario := range []struct {
		name   string
		mutate func(payload map[string]any)
	}{
		{"unmodified", func(map[string]any) {}},
		{"secret oversized", func(payload map[string]any) {
			payload["client_secret"] = strings.Repeat("s", 4097)
		}},
		{"secret contains control", func(payload map[string]any) {
			payload["client_secret"] = "synthetic\x07secret"
		}},
		{"secret padded", func(payload map[string]any) {
			payload["client_secret"] = " synthetic-secret"
		}},
		{"scope empty token", func(payload map[string]any) {
			payload["scope"] = payload["scope"].(string) + " "
		}},
		{"scope quote", func(payload map[string]any) {
			payload["scope"] = "openid \"quoted\""
		}},
		{"scope oversized", func(payload map[string]any) {
			payload["scope"] = payload["scope"].(string) + " " + strings.Repeat("s", 2048)
		}},
		{"nonce too short", func(payload map[string]any) {
			payload["nonce"] = strings.Repeat("n", 31)
		}},
		{"terminal retains secret", func(payload map[string]any) {
			payload["status"], payload["failure_code"] = model.AccountOAuthFailed, "ACCOUNT_OAUTH_PROVIDER_FAILED"
			for _, field := range []string{"state", "nonce", "code_verifier", "client_id", "redirect_uri", "notes"} {
				delete(payload, field)
			}
		}},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			t.Setenv("GEMINI_CLI_OAUTH_CLIENT_SECRET", "synthetic-built-in-client-secret")
			router, identity, token := accountOAuthFixture(t, accountOAuthTestTransport(func(*http.Request) (*http.Response, error) {
				return nil, errors.New("a rejected sealed payload never dispatches")
			}))
			started := accountOAuthStart(t, router, token, "gemini", "code_assist")
			flow, err := model.GetAccountOAuthFlow(t.Context(), identity, started.FlowID)
			require.NoError(t, err)
			plain, err := common.OpenSecret(flow.Row.Payload, "auth_flows/account_oauth/"+strconv.FormatInt(flow.Row.Id, 10))
			require.NoError(t, err)
			var payload map[string]any
			require.NoError(t, common.Unmarshal(plain, &payload))
			clear(plain)
			scenario.mutate(payload)
			raw, err := common.Marshal(payload)
			require.NoError(t, err)
			sealed, err := common.SealSecret(raw, "auth_flows/account_oauth/"+strconv.FormatInt(flow.Row.Id, 10))
			clear(raw)
			require.NoError(t, err)
			require.NoError(t, model.DB.Model(&model.AuthFlow{}).Where("id = ?", flow.Row.Id).UpdateColumn("payload", sealed).Error)
			if scenario.name == "terminal retains secret" {
				require.NoError(t, model.DB.Model(&model.AuthFlow{}).Where("id = ?", flow.Row.Id).UpdateColumn("consumed_at", time.Now()).Error)
			}
			response := accountOAuthRequest(t, router, "poll", token, "", map[string]string{"flow_id": started.FlowID})
			if scenario.name == "unmodified" {
				assert.Equal(t, http.StatusOK, response.Code, response.Body.String())
				assert.NotContains(t, response.Body.String(), "synthetic-built-in-client-secret")
				return
			}
			assert.Equal(t, http.StatusBadRequest, response.Code)
			assert.Contains(t, response.Body.String(), "ACCOUNT_OAUTH_INVALID")
			for _, secret := range []string{"synthetic-built-in-client-secret", sealed} {
				assert.NotContains(t, response.Body.String(), secret)
			}
		})
	}
}

func TestAccountOAuthGeminiProviderFailureIsTerminalWithoutReplay(t *testing.T) {
	for _, scenario := range []string{"network", "timeout", "body read", "rejected", "redirect", "malformed", "oversized"} {
		t.Run(scenario, func(t *testing.T) {
			t.Setenv("GEMINI_CLI_OAUTH_CLIENT_SECRET", "synthetic-built-in-client-secret")
			var calls atomic.Int32
			router, _, token := accountOAuthFixture(t, accountOAuthTestTransport(func(request *http.Request) (*http.Response, error) {
				calls.Add(1)
				assert.Equal(t, "https://oauth2.googleapis.com/token", request.URL.String())
				switch scenario {
				case "network":
					return nil, errors.New("synthetic-private-gemini-error")
				case "timeout":
					return nil, context.DeadlineExceeded
				case "body read":
					response := accountOAuthTestResponse(request, http.StatusOK, "")
					response.Body = io.NopCloser(iotest.ErrReader(errors.New("synthetic-private-gemini-error")))
					return response, nil
				case "rejected":
					return accountOAuthTestResponse(request, http.StatusBadRequest, `{"error":"invalid_grant","error_description":"synthetic-private-gemini-error"}`), nil
				case "redirect":
					response := accountOAuthTestResponse(request, http.StatusTemporaryRedirect, "")
					response.Header.Set("Location", "https://attacker.invalid/?code=synthetic-private-gemini-error")
					return response, nil
				case "oversized":
					return accountOAuthTestResponse(request, http.StatusOK, strings.Repeat("x", (1<<20)+1)), nil
				default:
					return accountOAuthTestResponse(request, http.StatusOK, `{"access_token":`), nil
				}
			}))
			started := accountOAuthStart(t, router, token, "gemini", "code_assist")
			valid := accountOAuthCompletion(t, started)
			for _, callback := range []string{
				strings.Replace(valid.CallbackURL, "codeassist.google.com", "attacker.invalid", 1),
				strings.Replace(valid.CallbackURL, "https://", "https://attacker@", 1),
				strings.Replace(valid.CallbackURL, "state=", "state=wrong-", 1),
				valid.CallbackURL + "&state=duplicate", valid.CallbackURL + "#fragment", valid.CallbackURL + "&error=access_denied",
			} {
				response := accountOAuthRequest(t, router, "complete", token, "", service.AccountOAuthCompleteInput{FlowID: started.FlowID, CallbackURL: callback})
				assert.Equal(t, http.StatusBadRequest, response.Code)
			}
			assert.Zero(t, calls.Load(), "bad callbacks never claim or dispatch")
			response := accountOAuthRequest(t, router, "complete", token, "", valid)
			assert.Equal(t, http.StatusBadGateway, response.Code)
			assert.NotContains(t, response.Body.String(), "synthetic-private-gemini-error")
			for _, path := range []string{"poll", "complete"} {
				response = accountOAuthRequest(t, router, path, token, "", map[string]string{"flow_id": started.FlowID})
				assert.Equal(t, http.StatusOK, response.Code)
				assert.Contains(t, response.Body.String(), `"status":"failed"`)
				if scenario == "network" || scenario == "timeout" || scenario == "body read" {
					assert.Contains(t, response.Body.String(), "ACCOUNT_OAUTH_OUTCOME_UNKNOWN")
				}
			}
			var count int64
			require.NoError(t, model.DB.Model(&model.Account{}).Count(&count).Error)
			assert.Zero(t, count)
			assert.EqualValues(t, 1, calls.Load())
			// Terminal cleanup destroys the sealed confidential client binding too:
			// neither the stored payload nor the projection may keep it.
			var flowRow model.AuthFlow
			require.NoError(t, model.DB.Where("purpose = ?", model.AuthFlowPurposeAccountOAuth).First(&flowRow).Error)
			terminal, err := common.OpenSecret(flowRow.Payload, fmt.Sprintf("auth_flows/account_oauth/%d", flowRow.Id))
			require.NoError(t, err)
			var terminalPayload struct {
				Status       string `json:"status"`
				ClientSecret string `json:"client_secret"`
				Scope        string `json:"scope"`
				CodeVerifier string `json:"code_verifier"`
				Nonce        string `json:"nonce"`
				State        string `json:"state"`
			}
			require.NoError(t, common.Unmarshal(terminal, &terminalPayload))
			clear(terminal)
			assert.Equal(t, model.AccountOAuthFailed, terminalPayload.Status)
			assert.Empty(t, terminalPayload.ClientSecret)
			assert.Empty(t, terminalPayload.Scope)
			assert.Empty(t, terminalPayload.CodeVerifier)
			assert.Empty(t, terminalPayload.Nonce)
			assert.Empty(t, terminalPayload.State)
		})
	}
}
