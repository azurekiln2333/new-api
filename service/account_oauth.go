package service

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/coreos/go-oidc/v3/oidc"
)

const (
	accountOAuthTTL             = 10 * time.Minute
	accountOAuthExchangeTimeout = 25 * time.Second
	accountOAuthAbandonedAfter  = 40 * time.Second
)

var (
	ErrAccountOAuthUnsupported = errors.New("account authorization method is not supported")
	ErrAccountOAuthInput       = errors.New("account authorization input is invalid")
	ErrAccountOAuthProvider    = errors.New("account authorization provider failed")
	ErrAccountOAuthConfig      = errors.New("account authorization configuration is unavailable")
)

type AccountOAuthStartInput struct {
	Provider string `json:"provider"`
	Method   string `json:"method"`
	Name     string `json:"name,omitempty"`
	Notes    string `json:"notes,omitempty"`
}

type AccountOAuthCompleteInput struct {
	FlowID      string `json:"flow_id"`
	CallbackURL string `json:"callback_url,omitempty"`
	Code        string `json:"code,omitempty"`
	State       string `json:"state,omitempty"`
}

// AccountOAuthResult is the only enrollment projection returned to the browser.
// Account fields are top-level and present only on a durable success.
// It must never contain a provider response, credential document or private flow.
type AccountOAuthResult struct {
	FlowID           string `json:"flow_id"`
	Provider         string `json:"provider"`
	Method           string `json:"method"`
	Status           string `json:"status"`
	ExpiresAt        int64  `json:"expires_at"`
	PollAfterMS      int64  `json:"poll_after_ms"`
	AuthorizationURL string `json:"authorization_url,omitempty"`
	CompletionKind   string `json:"completion_kind,omitempty"`
	AccountID        int    `json:"account_id,omitempty"`
	Platform         string `json:"platform,omitempty"`
	Type             string `json:"type,omitempty"`
	Name             string `json:"name,omitempty"`
	FailureCode      string `json:"failure_code,omitempty"`
}

// AccountOAuthEngine owns enrollment, not dashboard sign-in or relay scheduling.
// An injected client is a server-side transport seam, never an API parameter.
// Even an injected client cannot opt into redirects or a shared cookie jar.
type AccountOAuthEngine struct {
	client    *http.Client
	codexKeys oidc.KeySet
}

func NewAccountOAuthEngine(client *http.Client) *AccountOAuthEngine {
	if client == nil {
		client = accountUsageHTTPClient()
	}
	bounded := *client
	bounded.Timeout = 15 * time.Second
	bounded.Jar = nil
	bounded.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	base := bounded.Transport
	if base == nil {
		base = http.DefaultTransport
	}
	bounded.Transport = accountOAuthTransport{base: base}
	return &AccountOAuthEngine{
		client: &bounded,
		codexKeys: oidc.NewRemoteKeySet(oidc.ClientContext(context.Background(), &bounded),
			"https://auth.openai.com/.well-known/jwks.json"),
	}
}

// The same bounded transport protects the long-lived JWKS client's response
// reads. Its URL allowlist is independent of provider/JWT supplied metadata.
type accountOAuthTransport struct{ base http.RoundTripper }

func (transport accountOAuthTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	if request == nil || request.URL == nil || request.URL.User != nil || request.URL.Fragment != "" {
		return nil, ErrAccountOAuthProvider
	}
	allowed := request.Method == http.MethodPost && (request.URL.String() == claudeAccountTokenURL || request.URL.String() == codexOAuthTokenURL) ||
		request.Method == http.MethodGet && request.URL.String() == "https://auth.openai.com/.well-known/jwks.json"
	if !allowed {
		return nil, ErrAccountOAuthProvider
	}
	response, err := transport.base.RoundTrip(request)
	if err != nil {
		return nil, accountOAuthProviderError(request.Context(), err)
	}
	if response == nil || response.Body == nil {
		return nil, ErrAccountOAuthProvider
	}
	response.Body = &accountUsageLimitedBody{ReadCloser: response.Body, remaining: maxAccountOAuthTokenBody}
	return response, nil
}

func AccountOAuthCreateOperation() VerificationOperation {
	return VerificationOperation{Scope: VerificationScopeAccountManage, Context: common.RawMessage(`{"action":"create","ids":[]}`)}
}

// Preflight rejects unsupported/configuration/input failures before the caller
// spends its one-use management proof. Start rechecks rather than trusting it.
func (engine *AccountOAuthEngine) Preflight(input AccountOAuthStartInput) error {
	if engine == nil || engine.client == nil || engine.codexKeys == nil {
		return ErrAccountOAuthConfig
	}
	if _, err := accountOAuthProviderConfig(input.Provider, input.Method); err != nil {
		return err
	}
	if utf8.RuneCountInString(input.Name) > 100 || len(input.Notes) > 12000 ||
		!utf8.ValidString(input.Name) || !utf8.ValidString(input.Notes) || strings.ContainsAny(input.Name+input.Notes, "\x00") {
		return ErrAccountOAuthInput
	}
	// Both the existing handle HMAC and browser sessions use SessionSecret.
	// CRYPTO_SECRET alone makes encryption stable, not those identities.
	if os.Getenv("SESSION_SECRET") == "" {
		return ErrAccountOAuthConfig
	}
	if _, err := common.SealSecret(nil, "auth_flows/account_oauth/configuration-check"); err != nil {
		return ErrAccountOAuthConfig
	}
	return nil
}

func (engine *AccountOAuthEngine) Start(ctx context.Context, identity AuthIdentity, authorization *model.AuthFlowAuthorization, input AccountOAuthStartInput, audit model.AccountOAuthAudit) (*AccountOAuthResult, error) {
	if err := engine.Preflight(input); err != nil {
		return nil, err
	}
	if err := model.ValidateAccountOAuthIdentity(ctx, identity); err != nil {
		return nil, err
	}
	if err := ValidateFlowAuthorization(identity, AccountOAuthCreateOperation(), authorization); err != nil {
		return nil, model.ErrAccountOAuthForbidden
	}
	provider, err := accountOAuthProviderConfig(input.Provider, input.Method)
	if err != nil {
		return nil, err
	}
	name := strings.TrimSpace(input.Name)
	if name == "" {
		name = "Claude OAuth Account"
		if input.Method == "setup-token" {
			name = "Claude Setup Token Account"
		} else if input.Provider == "openai" {
			name = "Codex OAuth Account"
		}
	}
	randomState, err := accountOAuthRandomBinding()
	if err != nil {
		return nil, ErrAccountOAuthConfig
	}
	randomVerifier, err := accountOAuthRandomBinding()
	if err != nil {
		return nil, ErrAccountOAuthConfig
	}
	payload := model.AccountOAuthPayload{
		Version: 1, Identity: identity, Authorization: authorization,
		Method: input.Method, Name: name, Notes: input.Notes,
		State: randomState, CodeVerifier: randomVerifier,
		ClientID: provider.clientID, RedirectURI: provider.redirectURI, Status: model.AccountOAuthAwaiting,
	}
	if input.Provider == "openai" {
		payload.Nonce, err = accountOAuthRandomBinding()
		if err != nil {
			return nil, ErrAccountOAuthConfig
		}
	}
	token, flow, err := model.CreateAccountOAuthFlow(ctx, identity, input.Provider, payload, time.Now().Add(accountOAuthTTL), audit)
	if err != nil {
		return nil, err
	}
	result := accountOAuthResult(token, flow)
	result.AuthorizationURL = provider.authorizationURL(flow)
	result.CompletionKind = "callback_url"
	return result, nil
}

func accountOAuthRandomBinding() (string, error) {
	var random [32]byte
	if _, err := rand.Read(random[:]); err != nil {
		return "", err
	}
	defer clear(random[:])
	return base64.RawURLEncoding.EncodeToString(random[:]), nil
}

func (engine *AccountOAuthEngine) flow(ctx context.Context, identity AuthIdentity, flowID string) (*model.AccountOAuthFlow, error) {
	flow, err := model.GetAccountOAuthFlow(ctx, identity, flowID)
	if err != nil {
		return nil, err
	}
	if err := ValidateFlowAuthorization(identity, AccountOAuthCreateOperation(), flow.Payload.Authorization); err != nil {
		return nil, model.ErrAccountOAuthForbidden
	}
	return flow, nil
}

func (engine *AccountOAuthEngine) Poll(ctx context.Context, identity AuthIdentity, flowID string, audit model.AccountOAuthAudit) (*AccountOAuthResult, error) {
	flow, err := engine.flow(ctx, identity, flowID)
	if err != nil {
		return nil, err
	}
	if flow.Payload.Status == model.AccountOAuthProcessing && time.Now().Unix()-flow.Payload.ClaimedAt >= int64(accountOAuthAbandonedAfter/time.Second) {
		flow, err = model.FailAccountOAuthFlow(ctx, identity, flowID, flow.Payload.ClaimID, "ACCOUNT_OAUTH_OUTCOME_UNKNOWN", audit)
		if err != nil {
			return nil, err
		}
	}
	result := accountOAuthResult(flowID, flow)
	if flow.Payload.Status == model.AccountOAuthAwaiting {
		provider, err := accountOAuthProviderConfig(flow.Row.Provider, flow.Payload.Method)
		if err != nil {
			return nil, err
		}
		result.AuthorizationURL, result.CompletionKind = provider.authorizationURL(flow), "callback_url"
	}
	return result, nil
}

func (engine *AccountOAuthEngine) Complete(ctx context.Context, identity AuthIdentity, input AccountOAuthCompleteInput, audit model.AccountOAuthAudit) (*AccountOAuthResult, error) {
	if engine == nil || engine.client == nil || len(input.CallbackURL) > 16384 || len(input.Code) > 8192 || len(input.State) > 512 {
		return nil, ErrAccountOAuthInput
	}
	flow, err := engine.flow(ctx, identity, input.FlowID)
	if err != nil {
		return nil, err
	}
	if flow.Payload.Status != model.AccountOAuthAwaiting {
		return accountOAuthResult(input.FlowID, flow), nil
	}
	code, err := accountOAuthAuthorizationCode(input, flow)
	if err != nil {
		return nil, err
	}
	provider, err := accountOAuthProviderConfig(flow.Row.Provider, flow.Payload.Method)
	if err != nil || !provider.matchesFlowConfiguration(&flow.Payload) {
		return nil, model.ErrAccountOAuthInvalid
	}
	claimed, winner, err := model.ClaimAccountOAuthFlow(ctx, identity, input.FlowID, flow, audit)
	if err != nil {
		return nil, err
	}
	if !winner {
		return accountOAuthResult(input.FlowID, claimed), nil
	}
	claimID := claimed.Payload.ClaimID
	exchangeCtx, cancel := context.WithTimeout(ctx, accountOAuthExchangeTimeout)
	credentials, err := engine.exchange(exchangeCtx, provider, &claimed.Payload, code)
	cancel()
	defer clearAccountCredentialValues(credentials)
	if err != nil {
		failure := "ACCOUNT_OAUTH_PROVIDER_FAILED"
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			failure = "ACCOUNT_OAUTH_OUTCOME_UNKNOWN"
		}
		engine.fail(identity, input.FlowID, claimID, failure, audit)
		return nil, ErrAccountOAuthProvider
	}
	if err := ValidateFlowAuthorization(identity, AccountOAuthCreateOperation(), claimed.Payload.Authorization); err != nil {
		engine.fail(identity, input.FlowID, claimID, "ACCOUNT_OAUTH_SESSION_CHANGED", audit)
		return nil, model.ErrAccountOAuthForbidden
	}
	finished, err := model.FinishAccountOAuthFlow(ctx, identity, input.FlowID, claimID, credentials, audit)
	if err == nil {
		return accountOAuthResult(input.FlowID, finished), nil
	}
	// SQL may have committed before its acknowledgement was lost. Recover only
	// the durable result. Never resend the code or create an Account separately.
	recoveryCtx, stop := context.WithTimeout(context.Background(), 3*time.Second)
	recovered, recoveryErr := engine.flow(recoveryCtx, identity, input.FlowID)
	stop()
	if recoveryErr == nil && recovered.Payload.Status == model.AccountOAuthSucceeded {
		return accountOAuthResult(input.FlowID, recovered), nil
	}
	failure := "ACCOUNT_OAUTH_STORAGE_FAILED"
	if errors.Is(err, model.ErrAccountOAuthForbidden) || errors.Is(err, model.ErrAccountOAuthExpired) {
		failure = "ACCOUNT_OAUTH_SESSION_CHANGED"
	}
	engine.fail(identity, input.FlowID, claimID, failure, audit)
	return nil, err
}

func (engine *AccountOAuthEngine) fail(identity AuthIdentity, flowID, claimID, code string, audit model.AccountOAuthAudit) {
	// Client cancellation must not strand a usable exchange secret. Cleanup is
	// destruction-only and bounded, retaining the durable no-replay claim on error.
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_, _ = model.FailAccountOAuthFlow(ctx, identity, flowID, claimID, code, audit)
}

func accountOAuthAuthorizationCode(input AccountOAuthCompleteInput, flow *model.AccountOAuthFlow) (string, error) {
	code, state := strings.TrimSpace(input.Code), strings.TrimSpace(input.State)
	if input.CallbackURL != "" {
		if code != "" || state != "" {
			return "", ErrAccountOAuthInput
		}
		callback, err := url.Parse(input.CallbackURL)
		expected, expectedErr := url.Parse(flow.Payload.RedirectURI)
		if err != nil || expectedErr != nil || callback.User != nil || callback.Opaque != "" || callback.Fragment != "" ||
			callback.Scheme != expected.Scheme || callback.Host != expected.Host || callback.EscapedPath() != expected.EscapedPath() {
			return "", ErrAccountOAuthInput
		}
		values, err := url.ParseQuery(callback.RawQuery)
		if err != nil || len(values["code"]) != 1 || len(values["state"]) != 1 || values.Has("error") || values.Has("error_description") {
			return "", ErrAccountOAuthInput
		}
		if values.Has("iss") && (len(values["iss"]) != 1 || flow.Row.Provider != "openai" || values.Get("iss") != "https://auth.openai.com") {
			return "", ErrAccountOAuthInput
		}
		code, state = values.Get("code"), values.Get("state")
	} else if displayedCode, displayedState, found := strings.Cut(code, "#"); found {
		if state != "" && state != displayedState {
			return "", ErrAccountOAuthInput
		}
		code, state = displayedCode, displayedState
	}
	if code == "" || state == "" || len(code) > 8192 || len(state) > 512 || strings.ContainsAny(code+state, "\x00\r\n") ||
		!utf8.ValidString(code) || !utf8.ValidString(state) || subtle.ConstantTimeCompare([]byte(state), []byte(flow.Payload.State)) != 1 {
		return "", ErrAccountOAuthInput
	}
	return code, nil
}

func accountOAuthResult(flowID string, flow *model.AccountOAuthFlow) *AccountOAuthResult {
	result := &AccountOAuthResult{FlowID: flowID, Provider: flow.Row.Provider, Method: flow.Payload.Method,
		Status: flow.Payload.Status, ExpiresAt: flow.Row.ExpiresAt.Unix()}
	switch flow.Payload.Status {
	case model.AccountOAuthAwaiting, model.AccountOAuthProcessing:
		result.PollAfterMS = 2000
	case model.AccountOAuthSucceeded:
		result.AccountID, result.Platform, result.Name = flow.Payload.AccountID, flow.Row.Provider, flow.Payload.Name
		result.Type = "oauth"
		if flow.Payload.Method == "setup-token" {
			result.Type = "setup-token"
		}
	case model.AccountOAuthFailed:
		result.FailureCode = flow.Payload.FailureCode
	}
	return result
}
