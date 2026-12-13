// OAuth protocol parameters adapted from github.com/Wei-Shaw/sub2api.
// Copyright (c) 2026 Wesley Liddick
// SPDX-License-Identifier: LGPL-3.0-or-later
package service

import (
	"bytes"
	"context"
	"crypto/subtle"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"
)

const (
	claudeAccountAuthorizeURL  = "https://claude.com/cai/oauth/authorize"
	claudeAccountRedirectURI   = "https://platform.claude.com/oauth/code/callback"
	claudeAccountFullScope     = "org:create_api_key user:profile user:inference user:sessions:claude_code user:mcp_servers user:file_upload"
	claudeAccountSetupScope    = "user:inference"
	codexOAuthAuthorizeURL     = "https://auth.openai.com/oauth/authorize"
	codexOAuthRedirectURI      = "http://localhost:1455/auth/callback"
	codexOAuthScope            = "openid profile email offline_access"
	maxAccountOAuthTokenBody   = 1 << 20
	maxAccountOAuthCredentials = 24000
)

type accountOAuthProvider struct {
	provider, method, clientID, redirectURI, authorizeURL, tokenURL, scope string
	clientSecret                                                           string
}

func accountOAuthProviderConfig(provider, method string) (accountOAuthProvider, error) {
	switch {
	case provider == "anthropic" && method == "pkce":
		return accountOAuthProvider{
			provider: "anthropic", method: "pkce", clientID: claudeAccountClientID,
			redirectURI: claudeAccountRedirectURI, authorizeURL: claudeAccountAuthorizeURL,
			tokenURL: claudeAccountTokenURL, scope: claudeAccountFullScope,
		}, nil
	case provider == "anthropic" && method == "setup-token":
		return accountOAuthProvider{
			provider: "anthropic", method: "setup-token", clientID: claudeAccountClientID,
			redirectURI: claudeAccountRedirectURI, authorizeURL: claudeAccountAuthorizeURL,
			tokenURL: claudeAccountTokenURL, scope: claudeAccountSetupScope,
		}, nil
	case provider == "openai" && method == "pkce":
		return accountOAuthProvider{
			provider: "openai", method: "pkce", clientID: codexOAuthClientID,
			redirectURI: codexOAuthRedirectURI, authorizeURL: codexOAuthAuthorizeURL,
			tokenURL: codexOAuthTokenURL, scope: codexOAuthScope,
		}, nil
	default:
		return accountOAuthProvider{}, ErrAccountOAuthUnsupported
	}
}

func (provider accountOAuthProvider) authorizationURL(flow *model.AccountOAuthFlow) string {
	if flow == nil || !provider.matchesFlowConfiguration(&flow.Payload) {
		return ""
	}
	parameters := url.Values{}
	parameters.Set("response_type", "code")
	parameters.Set("client_id", flow.Payload.ClientID)
	parameters.Set("redirect_uri", flow.Payload.RedirectURI)
	parameters.Set("scope", provider.scope)
	parameters.Set("state", flow.Payload.State)
	parameters.Set("code_challenge", oauth2.S256ChallengeFromVerifier(flow.Payload.CodeVerifier))
	parameters.Set("code_challenge_method", "S256")

	if provider.provider == "anthropic" {
		parameters.Set("code", "true")
	}
	if provider.provider == "openai" {
		parameters.Set("nonce", flow.Payload.Nonce)
		parameters.Set("codex_cli_simplified_flow", "true")
		parameters.Set("id_token_add_organizations", "true")
	}
	if provider.provider == "gemini" {
		parameters.Set("nonce", flow.Payload.Nonce)
		parameters.Set("access_type", "offline")
		parameters.Set("prompt", "consent")
		parameters.Set("include_granted_scopes", "true")
	}
	return provider.authorizeURL + "?" + parameters.Encode()
}

// The sealed flow fixes the client, method and callback; the registry alone owns
// endpoints and scopes. Neither a completion request nor a transport can override them.
func (provider accountOAuthProvider) matchesFlowConfiguration(payload *model.AccountOAuthPayload) bool {
	if provider.provider == "gemini" {
		return provider.matchesGeminiFlowConfiguration(payload)
	}
	fixed, err := accountOAuthProviderConfig(provider.provider, provider.method)
	return err == nil && provider == fixed && payload != nil && payload.Method == provider.method &&
		payload.ClientID == provider.clientID && payload.RedirectURI == provider.redirectURI &&
		payload.State != "" && payload.CodeVerifier != "" && (provider.provider != "openai" || payload.Nonce != "")
}

func (engine *AccountOAuthEngine) exchange(ctx context.Context, provider accountOAuthProvider, payload *model.AccountOAuthPayload, code string) (map[string]common.RawMessage, error) {
	if provider.provider == "gemini" {
		return engine.exchangeGemini(ctx, provider, payload, code)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if engine == nil || engine.client == nil || !provider.matchesFlowConfiguration(payload) || strings.TrimSpace(code) == "" ||
		provider.provider == "openai" && engine.codexKeys == nil {
		return nil, ErrAccountOAuthProvider
	}

	var request *http.Request
	var err error
	switch provider.provider {
	case "anthropic":
		body, marshalErr := common.Marshal(map[string]string{
			"grant_type": "authorization_code", "code": code, "client_id": payload.ClientID,
			"redirect_uri": payload.RedirectURI, "code_verifier": payload.CodeVerifier, "state": payload.State,
		})
		if marshalErr != nil {
			return nil, ErrAccountOAuthProvider
		}
		defer clear(body)
		request, err = http.NewRequestWithContext(ctx, http.MethodPost, provider.tokenURL, bytes.NewReader(body))
		if err == nil {
			request.Header.Set("Content-Type", "application/json")
			request.Header.Set("User-Agent", "axios/1.13.6")
		}
	case "openai":
		form := url.Values{}
		form.Set("grant_type", "authorization_code")
		form.Set("client_id", payload.ClientID)
		form.Set("code", code)
		form.Set("redirect_uri", payload.RedirectURI)
		form.Set("code_verifier", payload.CodeVerifier)
		request, err = http.NewRequestWithContext(ctx, http.MethodPost, provider.tokenURL, strings.NewReader(form.Encode()))
		if err == nil {
			request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			request.Header.Set("originator", "codex_cli_rs")
		}
	default:
		return nil, ErrAccountOAuthProvider
	}
	if err != nil {
		return nil, accountOAuthProviderError(ctx, err)
	}
	request.Header.Set("Accept", "application/json")

	// Count token lifetime from before dispatch, not after a potentially delayed
	// ID-token verification. Verification must never extend upstream validity.
	issuedAt := time.Now().UTC().Truncate(time.Second)
	response, err := engine.client.Do(request)
	if err != nil {
		return nil, accountOAuthProviderError(ctx, err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(io.LimitReader(response.Body, maxAccountOAuthTokenBody+1))
	defer clear(body)
	if err != nil || len(body) > maxAccountOAuthTokenBody || response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
		return nil, accountOAuthProviderError(ctx, err)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	var credentials map[string]common.RawMessage
	switch provider.provider {
	case "anthropic":
		credentials, err = claudeAccountOAuthCredentials(body, provider, issuedAt)
	case "openai":
		credentials, err = engine.codexAccountOAuthCredentials(ctx, body, provider, payload, issuedAt)
	default:
		return nil, ErrAccountOAuthProvider
	}
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		clearAccountCredentialValues(credentials)
		return nil, err
	}
	return credentials, nil
}

func claudeAccountOAuthCredentials(body []byte, provider accountOAuthProvider, issuedAt time.Time) (map[string]common.RawMessage, error) {
	var token struct {
		Error        common.RawMessage `json:"error"`
		AccessToken  string            `json:"access_token"`
		RefreshToken string            `json:"refresh_token"`
		TokenType    string            `json:"token_type"`
		ExpiresIn    int64             `json:"expires_in"`
		Scope        common.RawMessage `json:"scope"`
		Organization *struct {
			UUID string `json:"uuid"`
		} `json:"organization"`
		Account *struct {
			UUID         string `json:"uuid"`
			EmailAddress string `json:"email_address"`
		} `json:"account"`
	}
	decodeErr := common.Unmarshal(body, &token)
	defer clear(token.Error)
	defer clear(token.Scope)
	if decodeErr != nil || len(token.Error) != 0 || !validAccountOAuthToken(token.AccessToken, token.TokenType, token.ExpiresIn) {
		return nil, ErrAccountOAuthProvider
	}
	// An omitted scope retains the authorized request scope (RFC 6749 §5.1).
	// A present scope is an explicit grant, including an empty or null value;
	// neither full nor setup enrollment may accept a grant without inference.
	scope := provider.scope
	if len(token.Scope) > 0 && (common.GetJsonType(token.Scope) != "string" || common.Unmarshal(token.Scope, &scope) != nil ||
		!validAccountOAuthScopes(scope, provider.scope) || !strings.Contains(" "+scope+" ", " user:inference ")) {
		return nil, ErrAccountOAuthProvider
	}
	if provider.method == "pkce" && strings.TrimSpace(token.RefreshToken) == "" ||
		token.RefreshToken != "" && strings.TrimSpace(token.RefreshToken) == "" {
		return nil, ErrAccountOAuthProvider
	}
	expiresAt := issuedAt.Add(time.Duration(token.ExpiresIn) * time.Second)
	if !expiresAt.After(time.Now()) {
		return nil, ErrAccountOAuthProvider
	}
	credentials := map[string]any{
		"access_token": token.AccessToken,
		"expires_at":   expiresAt.Format(time.RFC3339),
		"scope":        scope,
	}
	if token.RefreshToken != "" {
		credentials["refresh_token"] = token.RefreshToken
	}
	if token.TokenType != "" {
		credentials["token_type"] = token.TokenType
	}
	if token.Organization != nil && strings.TrimSpace(token.Organization.UUID) != "" {
		credentials["org_uuid"] = strings.TrimSpace(token.Organization.UUID)
	}
	if token.Account != nil {
		if accountID := strings.TrimSpace(token.Account.UUID); accountID != "" {
			credentials["account_uuid"] = accountID
		}
		if email := strings.TrimSpace(token.Account.EmailAddress); email != "" {
			credentials["email_address"] = email
		}
	}
	return accountOAuthCredentialMessages(credentials)
}

func (engine *AccountOAuthEngine) codexAccountOAuthCredentials(ctx context.Context, body []byte, provider accountOAuthProvider, payload *model.AccountOAuthPayload, issuedAt time.Time) (map[string]common.RawMessage, error) {
	var token struct {
		Error        common.RawMessage `json:"error"`
		AccessToken  string            `json:"access_token"`
		RefreshToken string            `json:"refresh_token"`
		IDToken      string            `json:"id_token"`
		TokenType    string            `json:"token_type"`
		ExpiresIn    int64             `json:"expires_in"`
		Scope        string            `json:"scope"`
	}
	decodeErr := common.Unmarshal(body, &token)
	defer clear(token.Error)
	if decodeErr != nil || len(token.Error) != 0 || !validAccountOAuthToken(token.AccessToken, token.TokenType, token.ExpiresIn) ||
		strings.TrimSpace(token.RefreshToken) == "" || strings.TrimSpace(token.IDToken) == "" ||
		payload.Nonce == "" || payload.ClientID != codexOAuthClientID || !validAccountOAuthScopes(token.Scope, provider.scope) || engine.codexKeys == nil {
		return nil, ErrAccountOAuthProvider
	}
	verified, err := oidc.NewVerifier("https://auth.openai.com", engine.codexKeys, &oidc.Config{
		ClientID:             payload.ClientID,
		SupportedSigningAlgs: []string{oidc.RS256},
	}).Verify(ctx, token.IDToken)
	if err != nil {
		return nil, accountOAuthProviderError(ctx, err)
	}
	if verified.Subject == "" || verified.IssuedAt.Unix() <= 0 || verified.IssuedAt.After(time.Now().Add(time.Minute)) ||
		!verified.Expiry.After(verified.IssuedAt) || subtle.ConstantTimeCompare([]byte(verified.Nonce), []byte(payload.Nonce)) != 1 {
		return nil, ErrAccountOAuthProvider
	}
	if verified.AccessTokenHash != "" && verified.VerifyAccessToken(token.AccessToken) != nil {
		return nil, ErrAccountOAuthProvider
	}
	var claims struct {
		Email           string `json:"email"`
		AuthorizedParty string `json:"azp"`
		NotBefore       *int64 `json:"nbf"`
		Auth            struct {
			ChatGPTAccountID string `json:"chatgpt_account_id"`
			ChatGPTUserID    string `json:"chatgpt_user_id"`
			PlanType         string `json:"chatgpt_plan_type"`
			Organizations    []struct {
				ID        string `json:"id"`
				IsDefault bool   `json:"is_default"`
			} `json:"organizations"`
		} `json:"https://api.openai.com/auth"`
	}
	var rawClaims common.RawMessage
	if verified.Claims(&rawClaims) != nil {
		return nil, ErrAccountOAuthProvider
	}
	defer clear(rawClaims)
	if common.Unmarshal(rawClaims, &claims) != nil ||
		claims.NotBefore != nil && *claims.NotBefore > time.Now().Unix() ||
		claims.AuthorizedParty != "" && claims.AuthorizedParty != payload.ClientID ||
		len(verified.Audience) > 1 && claims.AuthorizedParty != payload.ClientID {
		return nil, ErrAccountOAuthProvider
	}
	accountID := strings.TrimSpace(claims.Auth.ChatGPTAccountID)
	if accountID == "" {
		return nil, ErrAccountOAuthProvider
	}
	if token.Scope == "" {
		token.Scope = provider.scope
	}
	expiresAt := issuedAt.Add(time.Duration(token.ExpiresIn) * time.Second)
	if !expiresAt.After(time.Now()) {
		return nil, ErrAccountOAuthProvider
	}
	credentials := map[string]any{
		"access_token":       token.AccessToken,
		"refresh_token":      token.RefreshToken,
		"id_token":           token.IDToken,
		"client_id":          payload.ClientID,
		"account_id":         accountID,
		"chatgpt_account_id": accountID,
		"type":               "codex",
		"expires_at":         expiresAt.Format(time.RFC3339),
		"expired":            expiresAt.Format(time.RFC3339),
		"scope":              token.Scope,
	}
	if token.TokenType != "" {
		credentials["token_type"] = token.TokenType
	}
	if email := strings.TrimSpace(claims.Email); email != "" {
		credentials["email"] = email
	}
	if userID := strings.TrimSpace(claims.Auth.ChatGPTUserID); userID != "" {
		credentials["chatgpt_user_id"] = userID
	}
	if plan := strings.TrimSpace(claims.Auth.PlanType); plan != "" {
		credentials["plan_type"] = plan
	}
	var organizationID string
	for _, organization := range claims.Auth.Organizations {
		id := strings.TrimSpace(organization.ID)
		if id == "" {
			continue
		}
		if organizationID == "" || organization.IsDefault {
			organizationID = id
		}
		if organization.IsDefault {
			break
		}
	}
	if organizationID != "" {
		// Workspace identity is metadata, never a substitute for account_id.
		credentials["organization_id"] = organizationID
	}
	return accountOAuthCredentialMessages(credentials)
}

func validAccountOAuthToken(accessToken, tokenType string, expiresIn int64) bool {
	return strings.TrimSpace(accessToken) != "" && (tokenType == "" || strings.EqualFold(tokenType, "Bearer")) &&
		expiresIn > 0 && expiresIn <= int64(maxTimeoutSeconds)
}

func validAccountOAuthScopes(returned, expected string) bool {
	if returned == "" {
		return true
	}
	allowed := make(map[string]struct{})
	for scope := range strings.FieldsSeq(expected) {
		allowed[scope] = struct{}{}
	}
	for scope := range strings.SplitSeq(returned, " ") {
		if _, ok := allowed[scope]; !ok {
			return false
		}
	}
	return true
}

func accountOAuthCredentialMessages(values map[string]any) (map[string]common.RawMessage, error) {
	encoded, err := common.Marshal(values)
	if err != nil || len(encoded) > maxAccountOAuthCredentials {
		clear(encoded)
		return nil, ErrAccountOAuthProvider
	}
	defer clear(encoded)
	var credentials map[string]common.RawMessage
	if common.Unmarshal(encoded, &credentials) != nil || credentials == nil {
		clearAccountCredentialValues(credentials)
		return nil, ErrAccountOAuthProvider
	}
	return credentials, nil
}

// Provider and HTTP errors can contain codes, tokens or credential-bearing URLs.
// Only the fixed sentinel and bare context errors cross the adapter boundary.
func accountOAuthProviderError(ctx context.Context, err error) error {
	if ctxErr := ctx.Err(); ctxErr != nil {
		return ctxErr
	}
	if errors.Is(err, context.Canceled) {
		return context.Canceled
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return context.DeadlineExceeded
	}
	return ErrAccountOAuthProvider
}
