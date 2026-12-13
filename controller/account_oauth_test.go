package controller

import (
	"bytes"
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
	"strings"
	"sync/atomic"
	"testing"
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
	require.Equal(t, http.StatusOK, response.Code, "active root sessions start without step-up: %s", response.Body.String())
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
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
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
		response := accountOAuthRequest(t, router, path, pat, proof, input)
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
			assert.True(t, strings.HasPrefix(stored.Payload, "v1:"))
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
