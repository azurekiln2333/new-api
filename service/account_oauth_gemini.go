// Gemini OAuth protocol parameters adapted from github.com/Wei-Shaw/sub2api.
// Copyright (c) 2026 Wesley Liddick
// SPDX-License-Identifier: LGPL-3.0-or-later
package service

import (
	"context"
	"crypto/subtle"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/coreos/go-oidc/v3/oidc"
)

const (
	geminiAccountAuthorizeURL = "https://accounts.google.com/o/oauth2/v2/auth"
	geminiAccountTokenURL     = "https://oauth2.googleapis.com/token"
	geminiAccountIssuer       = "https://accounts.google.com"
	geminiAccountJWKSURL      = "https://www.googleapis.com/oauth2/v3/certs"
	geminiAccountClientID     = "681255809395-oo8ft2oprdrnp9e3aqf6av3hmdib135j.apps.googleusercontent.com"
	geminiAccountRedirectURI  = "https://codeassist.google.com/authcode"
	geminiStudioRedirectURI   = "http://localhost:1455/auth/callback"
	// openid is required in addition to the source resource scopes: an OAuth
	// access token alone is not a verified Google identity or nonce binding.
	geminiAccountScope = "openid https://www.googleapis.com/auth/cloud-platform https://www.googleapis.com/auth/userinfo.email https://www.googleapis.com/auth/userinfo.profile"
	geminiStudioScope  = "openid https://www.googleapis.com/auth/cloud-platform https://www.googleapis.com/auth/generative-language.retriever"
)

var errAccountOAuthOutcomeUnknown = errors.New("account authorization exchange outcome is unknown")

// Only the host reads operator configuration, once per engine construction.
// Existing flows use their sealed binding even after another worker restarts
// with a new client. No source-embedded default secret is used.
type accountOAuthGeminiConfig struct {
	cliSecret, clientID, clientSecret string
}

func accountOAuthGeminiServerConfig() accountOAuthGeminiConfig {
	return accountOAuthGeminiConfig{
		cliSecret: os.Getenv("GEMINI_CLI_OAUTH_CLIENT_SECRET"),
		clientID:  os.Getenv("GEMINI_OAUTH_CLIENT_ID"), clientSecret: os.Getenv("GEMINI_OAUTH_CLIENT_SECRET"),
	}
}

func geminiAccountOAuthProfile(method string) (accountOAuthProvider, error) {
	provider := accountOAuthProvider{provider: "gemini", method: method, authorizeURL: geminiAccountAuthorizeURL,
		tokenURL: geminiAccountTokenURL, clientID: geminiAccountClientID, redirectURI: geminiAccountRedirectURI, scope: geminiAccountScope}
	switch method {
	case "code_assist", "google_one":
	case "ai_studio":
		provider.clientID, provider.redirectURI, provider.scope = "", geminiStudioRedirectURI, geminiStudioScope
	default:
		return accountOAuthProvider{}, ErrAccountOAuthUnsupported
	}
	return provider, nil
}

func (engine *AccountOAuthEngine) providerConfig(platform, method string) (accountOAuthProvider, error) {
	if platform != "gemini" {
		return accountOAuthProviderConfig(platform, method)
	}
	provider, err := geminiAccountOAuthProfile(method)
	if err != nil {
		return accountOAuthProvider{}, err
	}
	if engine == nil || engine.geminiKeys == nil {
		return accountOAuthProvider{}, ErrAccountOAuthConfig
	}
	provider.clientSecret = engine.geminiConfig.cliSecret
	if method == "ai_studio" {
		provider.clientID, provider.clientSecret = engine.geminiConfig.clientID, engine.geminiConfig.clientSecret
	}
	if !validGeminiAccountClient(provider) {
		return accountOAuthProvider{}, ErrAccountOAuthConfig
	}
	return provider, nil
}

// A flow is the only source for a previously selected confidential client.
// The registry still fixes all endpoints, resource scopes and callbacks.
func accountOAuthFlowProvider(flow *model.AccountOAuthFlow) (accountOAuthProvider, error) {
	if flow == nil {
		return accountOAuthProvider{}, model.ErrAccountOAuthInvalid
	}
	if flow.Row.Provider != "gemini" {
		return accountOAuthProviderConfig(flow.Row.Provider, flow.Payload.Method)
	}
	provider, err := geminiAccountOAuthProfile(flow.Payload.Method)
	if err != nil {
		return accountOAuthProvider{}, model.ErrAccountOAuthInvalid
	}
	provider.clientID, provider.clientSecret, provider.scope = flow.Payload.ClientID, flow.Payload.ClientSecret, flow.Payload.Scope
	if !provider.matchesGeminiFlowConfiguration(&flow.Payload) {
		return accountOAuthProvider{}, model.ErrAccountOAuthInvalid
	}
	return provider, nil
}

func validGeminiAccountClient(provider accountOAuthProvider) bool {
	if provider.clientID == "" || len(provider.clientID) > 256 || !strings.HasSuffix(provider.clientID, ".apps.googleusercontent.com") ||
		provider.clientSecret == "" || len(provider.clientSecret) > 4096 || strings.TrimSpace(provider.clientSecret) != provider.clientSecret ||
		!utf8.ValidString(provider.clientSecret) || strings.IndexFunc(provider.clientSecret, unicode.IsControl) >= 0 {
		return false
	}
	for _, char := range provider.clientID {
		if !(char >= 'a' && char <= 'z' || char >= 'A' && char <= 'Z' || char >= '0' && char <= '9' || strings.ContainsRune("-._", char)) {
			return false
		}
	}
	if provider.method == "ai_studio" {
		return provider.clientID != geminiAccountClientID
	}
	return (provider.method == "code_assist" || provider.method == "google_one") && provider.clientID == geminiAccountClientID
}

func (provider accountOAuthProvider) matchesGeminiFlowConfiguration(payload *model.AccountOAuthPayload) bool {
	fixed, err := geminiAccountOAuthProfile(provider.method)
	if err != nil || payload == nil || !validGeminiAccountClient(provider) {
		return false
	}
	return provider.provider == "gemini" && provider.authorizeURL == fixed.authorizeURL && provider.tokenURL == fixed.tokenURL &&
		provider.redirectURI == fixed.redirectURI && provider.scope == fixed.scope && payload.Method == provider.method &&
		payload.ClientID == provider.clientID && payload.RedirectURI == provider.redirectURI && payload.Scope == provider.scope &&
		subtle.ConstantTimeCompare([]byte(payload.ClientSecret), []byte(provider.clientSecret)) == 1 &&
		payload.State != "" && payload.CodeVerifier != "" && len(payload.Nonce) >= 32
}

func (engine *AccountOAuthEngine) exchangeGemini(ctx context.Context, provider accountOAuthProvider, payload *model.AccountOAuthPayload, code string) (map[string]common.RawMessage, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if engine == nil || engine.client == nil || engine.geminiKeys == nil || !provider.matchesGeminiFlowConfiguration(payload) || strings.TrimSpace(code) == "" {
		return nil, ErrAccountOAuthProvider
	}
	form := url.Values{
		"grant_type": {"authorization_code"}, "client_id": {payload.ClientID}, "client_secret": {payload.ClientSecret},
		"code": {code}, "redirect_uri": {payload.RedirectURI}, "code_verifier": {payload.CodeVerifier},
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, geminiAccountTokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, ErrAccountOAuthProvider
	}
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request.Header.Set("Accept", "application/json")
	issuedAt := time.Now().UTC().Truncate(time.Second)
	response, err := engine.client.Do(request)
	if err != nil {
		// Even a connection error after dispatch can hide a redeemed grant.
		// The durable engine must never turn an unknown outcome into a retry.
		return nil, errAccountOAuthOutcomeUnknown
	}
	defer response.Body.Close()
	body, err := io.ReadAll(io.LimitReader(response.Body, maxAccountOAuthTokenBody+1))
	defer clear(body)
	if err != nil {
		return nil, errAccountOAuthOutcomeUnknown
	}
	if len(body) > maxAccountOAuthTokenBody || response.StatusCode != http.StatusOK {
		return nil, ErrAccountOAuthProvider
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return engine.geminiAccountOAuthCredentials(ctx, body, provider, payload, issuedAt)
}

func (engine *AccountOAuthEngine) geminiAccountOAuthCredentials(ctx context.Context, body []byte, provider accountOAuthProvider, payload *model.AccountOAuthPayload, issuedAt time.Time) (map[string]common.RawMessage, error) {
	var token struct {
		Error        common.RawMessage `json:"error"`
		AccessToken  string            `json:"access_token"`
		RefreshToken string            `json:"refresh_token"`
		IDToken      string            `json:"id_token"`
		TokenType    string            `json:"token_type"`
		ExpiresIn    int64             `json:"expires_in"`
		Scope        common.RawMessage `json:"scope"`
	}
	decodeErr := common.Unmarshal(body, &token)
	defer clear(token.Error)
	defer clear(token.Scope)
	if decodeErr != nil || len(token.Error) != 0 || !validAccountOAuthToken(token.AccessToken, token.TokenType, token.ExpiresIn) ||
		strings.TrimSpace(token.IDToken) == "" || token.RefreshToken != "" && strings.TrimSpace(token.RefreshToken) == "" {
		return nil, ErrAccountOAuthProvider
	}
	scope := provider.scope
	if len(token.Scope) > 0 && (common.GetJsonType(token.Scope) != "string" || common.Unmarshal(token.Scope, &scope) != nil ||
		scope == "" || !validAccountOAuthScopes(scope, provider.scope)) {
		return nil, ErrAccountOAuthProvider
	}
	for required := range strings.FieldsSeq(provider.scope) {
		if !strings.Contains(" "+scope+" ", " "+required+" ") {
			return nil, ErrAccountOAuthProvider
		}
	}
	verified, err := oidc.NewVerifier(geminiAccountIssuer, engine.geminiKeys, &oidc.Config{
		ClientID: payload.ClientID, SupportedSigningAlgs: []string{oidc.RS256},
	}).Verify(ctx, token.IDToken)
	if err != nil {
		return nil, accountOAuthProviderError(ctx, err)
	}
	// Pin the canonical issuer even if a verifier supports legacy Google
	// aliases. Neither JWT headers nor discovery can supply another key URL.
	if verified.Issuer != geminiAccountIssuer || strings.TrimSpace(verified.Subject) == "" || verified.IssuedAt.Unix() <= 0 ||
		verified.IssuedAt.After(time.Now().Add(time.Minute)) || !verified.Expiry.After(verified.IssuedAt) ||
		subtle.ConstantTimeCompare([]byte(verified.Nonce), []byte(payload.Nonce)) != 1 ||
		verified.AccessTokenHash != "" && verified.VerifyAccessToken(token.AccessToken) != nil {
		return nil, ErrAccountOAuthProvider
	}
	var claims struct {
		AuthorizedParty string `json:"azp"`
		NotBefore       *int64 `json:"nbf"`
		Email           string `json:"email"`
		EmailVerified   bool   `json:"email_verified"`
	}
	var rawClaims common.RawMessage
	if verified.Claims(&rawClaims) != nil {
		return nil, ErrAccountOAuthProvider
	}
	defer clear(rawClaims)
	if common.Unmarshal(rawClaims, &claims) != nil || claims.NotBefore != nil && *claims.NotBefore > time.Now().Unix() ||
		claims.AuthorizedParty != "" && claims.AuthorizedParty != payload.ClientID ||
		len(verified.Audience) > 1 && claims.AuthorizedParty != payload.ClientID {
		return nil, ErrAccountOAuthProvider
	}
	expiresAt := issuedAt.Add(time.Duration(token.ExpiresIn) * time.Second)
	if !expiresAt.After(time.Now()) {
		return nil, ErrAccountOAuthProvider
	}
	values := map[string]any{
		"access_token": token.AccessToken, "id_token": token.IDToken, "expires_at": expiresAt.Format(time.RFC3339), "scope": scope,
		"oauth_type": provider.method, "client_id": payload.ClientID,
		"issuer": verified.Issuer, "subject": verified.Subject,
		// Credential durability is not project, plan or relay-readiness proof.
		// Enrichment is a separately owned, revision-bound post-creation action.
		"profile_status": "pending",
	}
	// Only a caller-issued confidential client is bound to the account itself:
	// its secret is needed to refresh with the original identity after the
	// operator rotates the server configuration. A built-in CLI client keeps its
	// secret in server configuration and is never copied into account state.
	if provider.method == "ai_studio" {
		values["client_secret"] = payload.ClientSecret
	}
	if token.RefreshToken != "" {
		values["refresh_token"] = token.RefreshToken
	}
	if token.TokenType != "" {
		values["token_type"] = token.TokenType
	}
	if claims.EmailVerified && claims.Email != "" && len(claims.Email) <= 320 && utf8.ValidString(claims.Email) && strings.IndexFunc(claims.Email, unicode.IsControl) < 0 {
		values["email"] = claims.Email
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return accountOAuthCredentialMessages(values)
}
