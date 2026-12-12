// Claude refresh protocol adapted from github.com/Wei-Shaw/sub2api.
// Copyright (c) 2026 Wesley Liddick
// SPDX-License-Identifier: LGPL-3.0-or-later
package service

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/go-redis/redis/v8"
	"golang.org/x/sync/singleflight"
)

const (
	claudeAccountTokenURL     = "https://platform.claude.com/v1/oauth/token"
	claudeAccountClientID     = "9d1c250a-e61b-44d9-88ed-5944d1962f5e"
	accountRefreshMargin      = time.Hour
	accountRefreshTimeout     = 20 * time.Second
	accountRefreshHTTPTimeout = 15 * time.Second
	accountRefreshLockTTL     = 30 * time.Second
	accountRefreshIntentField = "_new_api_refresh"
)

var (
	ErrAccountRefreshFailed      = errors.New("Account credential refresh failed")
	ErrAccountRefreshUnavailable = errors.New("Account credential refresh is unavailable")
	accountCredentialRefresher   AccountCredentialRefresher
)

// AccountCredentialRefresher exchanges credentials outside SQL transactions and
// generation capacity. Zero value uses fixed provider endpoints and verified TLS.
// Private transport/endpoint seams are only for in-package upstream tests.
type AccountCredentialRefresher struct {
	group          singleflight.Group
	client         *http.Client
	claudeTokenURL string
	codexTokenURL  string
	redisClient    *redis.Client
}

type accountCredentialIdentity struct {
	access  [sha256.Size]byte
	refresh [sha256.Size]byte
}

type accountRefreshResult struct {
	source    accountCredentialIdentity
	stored    accountCredentialIdentity
	refreshed bool
}

// The encrypted intent is committed before consuming a rotating refresh token.
// Lock expiry, a crashed gateway, Redis restart or an uncertain SQL result cannot
// authorize replay. Only successful rotation or a different manually supplied
// refresh token resolves it. This is credential ownership, not generation quota.
type accountRefreshIntent struct {
	Owner       string `json:"owner"`
	Fingerprint string `json:"token_fingerprint"`
}

// RefreshAccountCredential returns a persisted account snapshot. upstreamStatus
// is the received status from that snapshot's request; only 401 forces refresh.
func RefreshAccountCredential(ctx context.Context, expected *model.Account, upstreamStatus int) (*model.Account, error) {
	return accountCredentialRefresher.Refresh(ctx, expected, upstreamStatus)
}

func (refresher *AccountCredentialRefresher) Refresh(ctx context.Context, expected *model.Account, upstreamStatus int) (*model.Account, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if expected == nil || expected.Id <= 0 || expected.Credentials == "" {
		return nil, ErrAccountRefreshUnavailable
	}
	source := *expected
	if source.ProxyId != nil {
		source.ProxyId = common.GetPointer(*source.ProxyId)
	}
	sourceValues, err := source.OpenCredentials()
	if err != nil {
		return nil, ErrAccountRefreshUnavailable
	}
	sourceIdentity := accountCredentialTokenIdentity(sourceValues, source.Type)
	clearAccountCredentialValues(sourceValues)
	force := upstreamStatus == http.StatusUnauthorized
	for range 3 {
		flight := refresher.group.DoChan(strconv.Itoa(source.Id), func() (any, error) {
			// Waiter cancellation cannot interrupt rotation needed by other callers.
			// All shared work ends before the distributed refresh lock's TTL.
			sharedContext, cancel := context.WithTimeout(context.Background(), accountRefreshTimeout)
			defer cancel()
			completed := accountRefreshResult{}
			err := refresher.refresh(sharedContext, &source, sourceIdentity, force, &completed)
			return completed, err
		})
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case result := <-flight:
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			// Each waiter obtains a detached durable row. A persisted rotation
			// does not restore an administrative disable, expiry or proxy choice.
			current, readErr := model.GetAccount(ctx, source.Id)
			if readErr != nil || !accountPoolRefreshEligible(current, &source) {
				return nil, ErrAccountRefreshUnavailable
			}
			values, openErr := current.OpenCredentials()
			if openErr != nil {
				return nil, ErrAccountRefreshUnavailable
			}
			pending, intentErr := accountCredentialRefreshPending(values)
			expiresAt, expiryErr := accountCredentialExpiry(values)
			identity := accountCredentialTokenIdentity(values, current.Type)
			clearAccountCredentialValues(values)
			if intentErr != nil || pending || expiryErr != nil || identity.access == [sha256.Size]byte{} || expiresAt > 0 && expiresAt <= time.Now().Unix() {
				if result.Err != nil {
					return nil, result.Err
				}
				return nil, ErrAccountRefreshUnavailable
			}
			if result.Err != nil {
				// A new nonce or metadata edit cannot recover a rejected token.
				// Only a different usable token pair is a durable replacement.
				if identity != sourceIdentity {
					return current, nil
				}
				return nil, result.Err
			}
			completed := result.Val.(accountRefreshResult)
			if force && identity == sourceIdentity && (!completed.refreshed || completed.source != sourceIdentity || completed.stored != identity) {
				continue
			}
			return current, nil
		}
	}
	return nil, ErrAccountRefreshUnavailable
}

func (refresher *AccountCredentialRefresher) refresh(ctx context.Context, expected *model.Account, sourceIdentity accountCredentialIdentity, force bool, completed *accountRefreshResult) error {
	current, err := model.GetAccount(ctx, expected.Id)
	if err != nil || !accountPoolRefreshEligible(current, expected) {
		return ErrAccountRefreshUnavailable
	}
	values, err := current.OpenCredentials()
	if err != nil {
		return ErrAccountRefreshUnavailable
	}
	defer func() { clearAccountCredentialValues(values) }()
	pending, err := accountCredentialRefreshPending(values)
	if err != nil {
		return ErrAccountRefreshUnavailable
	}
	if !pending && accountCredentialTokenIdentity(values, current.Type) != sourceIdentity {
		return nil
	}
	if !pending {
		needed, err := accountCredentialNeedsRefresh(values, current.Type, force)
		if err != nil {
			return err
		}
		if !needed {
			return nil
		}
	}
	var refreshToken string
	if common.Unmarshal(values["refresh_token"], &refreshToken) != nil || strings.TrimSpace(refreshToken) == "" {
		return ErrAccountRefreshFailed
	}
	client := refresher.redisClient
	if common.RedisEnabled && client == nil {
		client = common.RDB
	}
	if common.RedisEnabled && client == nil {
		return ErrAccountRefreshUnavailable
	}
	lockKey, owner := "new-api:account-refresh:"+strconv.Itoa(current.Id), rand.Text()
	if client != nil {
		for {
			commandContext, cancel := context.WithTimeout(ctx, time.Second)
			acquired, lockErr := client.SetNX(commandContext, lockKey, owner, accountRefreshLockTTL).Result()
			cancel()
			if lockErr != nil {
				cleanup, stop := context.WithTimeout(context.Background(), time.Second)
				_, _ = accountRefreshUnlock.Run(cleanup, client, []string{lockKey}, owner).Result()
				stop()
				return ErrAccountRefreshUnavailable
			}
			if acquired {
				defer func() {
					cleanup, stop := context.WithTimeout(context.Background(), time.Second)
					defer stop()
					_, _ = accountRefreshUnlock.Run(cleanup, client, []string{lockKey}, owner).Result()
				}()
				break
			}
			fresh, readErr := model.GetAccount(ctx, current.Id)
			if readErr != nil || !accountPoolRefreshEligible(fresh, expected) {
				return ErrAccountRefreshUnavailable
			}
			opened, openErr := fresh.OpenCredentials()
			if openErr != nil {
				return ErrAccountRefreshUnavailable
			}
			inProgress, intentErr := accountCredentialRefreshPending(opened)
			identity := accountCredentialTokenIdentity(opened, fresh.Type)
			clearAccountCredentialValues(opened)
			if intentErr != nil {
				return ErrAccountRefreshUnavailable
			}
			if !inProgress && identity != sourceIdentity {
				return nil
			}
			timer := time.NewTimer(50 * time.Millisecond)
			select {
			case <-ctx.Done():
				timer.Stop()
				return ErrAccountRefreshUnavailable
			case <-timer.C:
			}
		}
	}
	// Re-read after acquiring the distributed owner. SQL CAS still serializes
	// refresh intent when Redis is disabled or loses all coordinator state.
	fresh, err := model.GetAccount(ctx, current.Id)
	if err != nil || !accountPoolRefreshEligible(fresh, expected) {
		return ErrAccountRefreshUnavailable
	}
	clearAccountCredentialValues(values)
	values, err = fresh.OpenCredentials()
	if err != nil {
		return ErrAccountRefreshUnavailable
	}
	pending, err = accountCredentialRefreshPending(values)
	if err != nil || pending {
		return ErrAccountRefreshUnavailable
	}
	if accountCredentialTokenIdentity(values, fresh.Type) != sourceIdentity {
		return nil
	}
	needed, err := accountCredentialNeedsRefresh(values, fresh.Type, force)
	if err != nil {
		return err
	}
	if !needed {
		return nil
	}
	if common.Unmarshal(values["refresh_token"], &refreshToken) != nil || strings.TrimSpace(refreshToken) == "" {
		return ErrAccountRefreshFailed
	}
	current = fresh
	completed.source = accountCredentialTokenIdentity(values, current.Type)
	fingerprint := sha256.Sum256([]byte(strings.TrimSpace(refreshToken)))
	fingerprintText := hex.EncodeToString(fingerprint[:])
	intent, err := common.Marshal(accountRefreshIntent{Owner: owner, Fingerprint: fingerprintText})
	if err != nil {
		return ErrAccountRefreshUnavailable
	}
	values[accountRefreshIntentField] = intent
	claimed, err := model.CompareAndSwapAccountCredentials(ctx, current, values)
	if err != nil {
		// A lost claim acknowledgement never authorizes dispatch. Its durable
		// pending intent continues fencing the token after a worker restart.
		return ErrAccountRefreshUnavailable
	}
	var dispatch atomic.Uint32
	defer func() {
		// Fence a transport goroutine that has not started yet. If it has
		// claimed dispatch, only the durable pending intent remains safe.
		if !dispatch.CompareAndSwap(0, 2) {
			return
		}
		// Only this invocation knows no token POST has started. A reseal may
		// have changed the envelope; prove the same intent before clearing it
		// through the latest exact-envelope CAS, keeping current metadata.
		cleanup, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		clearUnsentAccountCredentialRefresh(cleanup, claimed, values)
	}()
	if !accountPoolRefreshEligible(claimed, expected) {
		return ErrAccountRefreshUnavailable
	}
	outcome := "failed"
	defer func() {
		logger.LogInfo(context.Background(), common.LogText("account credential refresh: account_id=%d platform=%s outcome=%s", current.Id, current.Platform, outcome))
	}()
	if client != nil {
		commandContext, cancel := context.WithTimeout(ctx, time.Second)
		owned, lockErr := accountRefreshOwned.Run(commandContext, client, []string{lockKey}, owner).Int()
		cancel()
		if lockErr != nil || owned != 1 {
			return ErrAccountRefreshUnavailable
		}
	}
	beforeExchange, readErr := model.GetAccount(ctx, claimed.Id)
	if readErr != nil || beforeExchange.Credentials != claimed.Credentials || !accountPoolRefreshEligible(beforeExchange, expected) {
		return ErrAccountRefreshUnavailable
	}
	updated, exchangeErr := refresher.exchange(ctx, current.Platform, values, refreshToken, &dispatch)
	if exchangeErr != nil || ctx.Err() != nil {
		return ErrAccountRefreshFailed
	}
	defer clearAccountCredentialValues(updated)
	if client != nil {
		commandContext, cancel := context.WithTimeout(ctx, time.Second)
		owned, lockErr := accountRefreshOwned.Run(commandContext, client, []string{lockKey}, owner).Int()
		cancel()
		if lockErr != nil || owned != 1 {
			return ErrAccountRefreshUnavailable
		}
	}
	// The same owner can follow a metadata-only reseal, but every write still
	// uses the exact freshly loaded envelope. Network exchange is never retried.
	stored, err := persistAccountCredentialRotation(ctx, claimed, values, updated)
	if err != nil {
		return err
	}
	completed.stored = stored
	completed.refreshed = true
	outcome = "stored"
	return nil
}

// A completed external rotation belongs to its encrypted intent and token pair,
// not the nonce used to store them. Rebase only that owner's result onto a fresh
// complete document; administrative credential replacements always win.
func persistAccountCredentialRotation(ctx context.Context, claimed *model.Account, source, updated map[string]common.RawMessage) (accountCredentialIdentity, error) {
	var noIdentity accountCredentialIdentity
	for range 3 {
		current, err := model.GetAccount(ctx, claimed.Id)
		if err != nil || current.Platform != claimed.Platform || current.Type != claimed.Type {
			return noIdentity, ErrAccountRefreshUnavailable
		}
		values, err := current.OpenCredentials()
		if err != nil {
			return noIdentity, ErrAccountRefreshUnavailable
		}
		if !accountCredentialRefreshOwned(values, source, current.Type) {
			clearAccountCredentialValues(values)
			return noIdentity, ErrAccountRefreshUnavailable
		}
		for key, value := range updated {
			switch key {
			case "access_token", "refresh_token", "expires_at", "expired", "last_refresh", "token_type", "scope":
			default:
				// Copied/derived profile metadata is not permission to erase an
				// administrator's concurrent change to that same member.
				if !bytes.Equal(values[key], source[key]) {
					continue
				}
			}
			clear(values[key])
			values[key] = bytes.Clone(value)
		}
		clear(values[accountRefreshIntentField])
		delete(values, accountRefreshIntentField)
		identity := accountCredentialTokenIdentity(values, current.Type)
		_, err = model.CompareAndSwapAccountCredentials(ctx, current, values)
		if err == nil {
			clearAccountCredentialValues(values)
			return identity, nil
		}
		if errors.Is(err, model.ErrAccountConflict) {
			clearAccountCredentialValues(values)
			continue
		}
		// SQL can commit before its acknowledgement is lost. Recover only the
		// complete intended document, never repeat the provider exchange.
		stored, readErr := model.GetAccount(ctx, claimed.Id)
		if readErr != nil || stored.Platform != claimed.Platform || stored.Type != claimed.Type {
			clearAccountCredentialValues(values)
			return noIdentity, ErrAccountRefreshUnavailable
		}
		persisted, openErr := stored.OpenCredentials()
		matches := openErr == nil && accountCredentialDocumentsEqual(persisted, values)
		clearAccountCredentialValues(persisted)
		clearAccountCredentialValues(values)
		if matches {
			return identity, nil
		}
		return noIdentity, ErrAccountRefreshUnavailable
	}
	return noIdentity, ErrAccountRefreshUnavailable
}

// Proven unsent cleanup follows metadata-only reseals without erasing another
// intent or credential. SQL writes remain exact-envelope CAS operations.
func clearUnsentAccountCredentialRefresh(ctx context.Context, claimed *model.Account, source map[string]common.RawMessage) {
	for range 3 {
		current, err := model.GetAccount(ctx, claimed.Id)
		if err != nil || current.Platform != claimed.Platform || current.Type != claimed.Type {
			return
		}
		values, err := current.OpenCredentials()
		if err != nil {
			return
		}
		if !accountCredentialRefreshOwned(values, source, current.Type) {
			clearAccountCredentialValues(values)
			return
		}
		clear(values[accountRefreshIntentField])
		delete(values, accountRefreshIntentField)
		_, err = model.CompareAndSwapAccountCredentials(ctx, current, values)
		clearAccountCredentialValues(values)
		if !errors.Is(err, model.ErrAccountConflict) {
			return
		}
	}
}

func accountCredentialRefreshOwned(values, source map[string]common.RawMessage, kind string) bool {
	pending, err := accountCredentialRefreshPending(values)
	if err != nil || !pending || accountCredentialTokenIdentity(values, kind) != accountCredentialTokenIdentity(source, kind) {
		return false
	}
	var currentIntent, sourceIntent accountRefreshIntent
	if common.Unmarshal(values[accountRefreshIntentField], &currentIntent) != nil ||
		common.Unmarshal(source[accountRefreshIntentField], &sourceIntent) != nil || currentIntent != sourceIntent {
		return false
	}
	// Account routing identities cannot change under the completed grant.
	for _, key := range []string{"id_token", "account_id", "chatgpt_account_id", "organization_id"} {
		if bytes.Equal(values[key], source[key]) {
			continue
		}
		var currentValue, sourceValue string
		if len(values[key]) > 0 && common.Unmarshal(values[key], &currentValue) != nil ||
			len(source[key]) > 0 && common.Unmarshal(source[key], &sourceValue) != nil || currentValue != sourceValue {
			return false
		}
	}
	return true
}

var accountRefreshUnlock = redis.NewScript(`
if redis.call('GET',KEYS[1])~=ARGV[1] then return 0 end
return redis.call('DEL',KEYS[1])
`)

var accountRefreshOwned = redis.NewScript(`
if redis.call('GET',KEYS[1])~=ARGV[1] then return 0 end
if redis.call('PTTL',KEYS[1])<=0 then return 0 end
return 1
`)

func accountPoolCredentialSupported(account *model.Account) bool {
	return account != nil && (account.Platform == "anthropic" && (account.Type == "oauth" || account.Type == "setup-token") || account.Platform == "openai" && account.Type == "oauth")
}

func accountPoolRefreshEligible(account, source *model.Account) bool {
	return accountPoolCredentialSupported(account) && !account.DeletedAt.Valid && account.Status == "active" && account.Schedulable &&
		account.Platform == source.Platform && account.Type == source.Type &&
		(account.ExpiresAt == 0 || account.ExpiresAt > time.Now().Unix()) &&
		account.ProxyId == nil && !accountHasPendingProxy(account)
}

func clearAccountCredentialValues(values map[string]common.RawMessage) {
	for key, value := range values {
		clear(value)
		delete(values, key)
	}
}

// Token-pair identity is separate from the random encrypted storage envelope.
// Keep only digests while coordinating waiters; they are never logged or stored.
func accountCredentialTokenIdentity(values map[string]common.RawMessage, kind string) accountCredentialIdentity {
	var access, refresh string
	_ = common.Unmarshal(values["access_token"], &access)
	if access == "" && kind == "setup-token" {
		_ = common.Unmarshal(values["token"], &access)
	}
	_ = common.Unmarshal(values["refresh_token"], &refresh)
	identity := accountCredentialIdentity{}
	if access = strings.TrimSpace(access); access != "" {
		identity.access = sha256.Sum256([]byte(access))
	}
	if refresh = strings.TrimSpace(refresh); refresh != "" {
		identity.refresh = sha256.Sum256([]byte(refresh))
	}
	return identity
}

func accountCredentialNeedsRefresh(values map[string]common.RawMessage, kind string, force bool) (bool, error) {
	expiresAt, err := accountCredentialExpiry(values)
	if err != nil {
		return false, err
	}
	now := time.Now()
	if !force && (expiresAt == 0 || expiresAt > now.Add(accountRefreshMargin).Unix()) {
		return false, nil
	}
	var refresh string
	if common.Unmarshal(values["refresh_token"], &refresh) != nil || strings.TrimSpace(refresh) == "" {
		// A nonrefreshable setup-token remains valid until its actual expiry.
		// The proactive window is not an early revocation or a 401 bypass.
		if !force && kind == "setup-token" && expiresAt > now.Unix() {
			return false, nil
		}
		return false, ErrAccountRefreshFailed
	}
	return true, nil
}

func accountCredentialRefreshPending(values map[string]common.RawMessage) (bool, error) {
	raw, exists := values[accountRefreshIntentField]
	if !exists {
		return false, nil
	}
	var intent accountRefreshIntent
	if common.Unmarshal(raw, &intent) != nil || intent.Owner == "" || len(intent.Owner) > 128 || len(intent.Fingerprint) != sha256.Size*2 {
		return false, ErrAccountRefreshUnavailable
	}
	decoded, decodeErr := hex.DecodeString(intent.Fingerprint)
	if decodeErr != nil || len(decoded) != sha256.Size {
		return false, ErrAccountRefreshUnavailable
	}
	var token string
	if common.Unmarshal(values["refresh_token"], &token) != nil || strings.TrimSpace(token) == "" {
		return true, nil
	}
	fingerprint := sha256.Sum256([]byte(strings.TrimSpace(token)))
	return intent.Fingerprint == hex.EncodeToString(fingerprint[:]), nil
}

func accountCredentialDocumentsEqual(left, right map[string]common.RawMessage) bool {
	if len(left) != len(right) {
		return false
	}
	for key, value := range left {
		other, exists := right[key]
		if !exists || !bytes.Equal(value, other) {
			return false
		}
	}
	return true
}

// accountCredentialExpiry keeps sub2api Unix-seconds/RFC3339 import semantics.
// The Codex channel's legacy expired field is accepted as a fallback only.
func accountCredentialExpiry(values map[string]common.RawMessage) (int64, error) {
	raw := values["expires_at"]
	if len(raw) == 0 {
		raw = values["expired"]
	}
	if len(raw) == 0 || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return 0, nil
	}
	var seconds int64
	var text string
	var err error
	if common.Unmarshal(raw, &text) == nil {
		if text == "" {
			return 0, nil
		}
		if parsed, parseErr := time.Parse(time.RFC3339, text); parseErr == nil {
			seconds = parsed.Unix()
		} else {
			seconds, err = strconv.ParseInt(text, 10, 64)
		}
	} else {
		err = common.Unmarshal(raw, &seconds)
	}
	if err != nil || seconds < 0 {
		return 0, ErrAccountRefreshUnavailable
	}
	return seconds, nil
}

// Mark the uncertain-send boundary only when net/http invokes transport, after
// local credential/request validation. Even a transport failure can have consumed
// the grant, so only failures before RoundTrip permit intent cleanup.
type accountRefreshDispatchTransport struct {
	base     http.RoundTripper
	dispatch *atomic.Uint32 // 0 prepared, 1 dispatch claimed, 2 aborted unsent
}

func (transport accountRefreshDispatchTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	if !transport.dispatch.CompareAndSwap(0, 1) {
		return nil, ErrAccountRefreshUnavailable
	}
	return transport.base.RoundTrip(request)
}

func (refresher *AccountCredentialRefresher) exchange(ctx context.Context, platform string, credentials map[string]common.RawMessage, refreshToken string, dispatch ...*atomic.Uint32) (map[string]common.RawMessage, error) {
	client := refresher.client
	if client == nil {
		// Reuse child1's bounded, certificate-validating account transport.
		// It never inherits relay TLS opt-outs or channel header overrides.
		client = accountUsageHTTPClient()
	}
	verified := *client
	verified.Timeout = accountRefreshHTTPTimeout
	verified.Jar = nil
	verified.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	if len(dispatch) > 0 {
		base := verified.Transport
		if base == nil {
			base = http.DefaultTransport
		}
		verified.Transport = accountRefreshDispatchTransport{base: base, dispatch: dispatch[0]}
	}
	var access, rotated, tokenType, scope string
	var expires time.Time
	values := make(map[string]any)
	if platform == "openai" {
		address := refresher.codexTokenURL
		if address == "" {
			address = codexOAuthTokenURL
		}
		key := &CodexOAuthKey{RefreshToken: refreshToken}
		for _, field := range []struct {
			name   string
			target *string
		}{
			{"id_token", &key.IDToken}, {"account_id", &key.AccountID}, {"email", &key.Email}, {"type", &key.Type},
		} {
			if raw := credentials[field.name]; len(raw) > 0 && common.Unmarshal(raw, field.target) != nil {
				return nil, ErrAccountRefreshFailed
			}
		}
		if key.AccountID == "" {
			for _, field := range []string{"chatgpt_account_id", "organization_id"} {
				if common.Unmarshal(credentials[field], &key.AccountID) == nil && key.AccountID != "" {
					break
				}
			}
		}
		result, err := refreshCodexCredential(ctx, &verified, address, key)
		if err != nil {
			return nil, ErrAccountRefreshFailed
		}
		access, rotated = result.AccessToken, result.RefreshToken
		expires, err = time.Parse(time.RFC3339, result.Expired)
		if err != nil {
			return nil, ErrAccountRefreshFailed
		}
		values["expired"], values["type"] = result.Expired, result.Type
		if result.AccountID != "" {
			values["account_id"] = result.AccountID
		}
		if result.Email != "" {
			values["email"] = result.Email
		}
	} else {
		address := refresher.claudeTokenURL
		if address == "" {
			address = claudeAccountTokenURL
		}
		body, err := common.Marshal(map[string]string{"grant_type": "refresh_token", "refresh_token": refreshToken, "client_id": claudeAccountClientID})
		if err != nil {
			return nil, ErrAccountRefreshFailed
		}
		defer clear(body)
		request, err := http.NewRequestWithContext(ctx, http.MethodPost, address, bytes.NewReader(body))
		if err != nil {
			return nil, ErrAccountRefreshFailed
		}
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("Accept", "application/json, text/plain, */*")
		request.Header.Set("User-Agent", "axios/1.13.6")
		response, err := verified.Do(request)
		if err != nil {
			return nil, ErrAccountRefreshFailed
		}
		defer response.Body.Close()
		if response.StatusCode < 200 || response.StatusCode >= 300 {
			return nil, ErrAccountRefreshFailed
		}
		raw, err := io.ReadAll(io.LimitReader(response.Body, (1<<20)+1))
		defer clear(raw)
		if err != nil || len(raw) > 1<<20 {
			return nil, ErrAccountRefreshFailed
		}
		var payload struct {
			AccessToken  string `json:"access_token"`
			RefreshToken string `json:"refresh_token"`
			ExpiresIn    int64  `json:"expires_in"`
			TokenType    string `json:"token_type"`
			Scope        string `json:"scope"`
		}
		if common.Unmarshal(raw, &payload) != nil || strings.TrimSpace(payload.AccessToken) == "" || payload.ExpiresIn <= 0 || payload.ExpiresIn > int64(maxTimeoutSeconds) {
			return nil, ErrAccountRefreshFailed
		}
		access, rotated, tokenType, scope = payload.AccessToken, payload.RefreshToken, payload.TokenType, payload.Scope
		expires = time.Now().Add(time.Duration(payload.ExpiresIn) * time.Second)
	}
	values["access_token"] = access
	values["expires_at"] = expires.Format(time.RFC3339)
	values["last_refresh"] = time.Now().Format(time.RFC3339)
	if rotated != "" {
		values["refresh_token"] = rotated
	}
	if tokenType != "" {
		values["token_type"] = tokenType
	}
	if scope != "" {
		values["scope"] = scope
	}
	// Encode only provider-owned token fields; preserve all other imported
	// credentials in the caller's complete replacement object, without floats.
	updated := make(map[string]common.RawMessage, len(values))
	for key, value := range values {
		raw, err := common.Marshal(value)
		if err != nil {
			return nil, ErrAccountRefreshFailed
		}
		updated[key] = raw
	}
	return updated, nil
}
