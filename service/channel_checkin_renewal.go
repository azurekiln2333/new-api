package service

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base32"
	"encoding/base64"
	"encoding/binary"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/go-redis/redis/v8"
)

// Check-in account credential field names. The account gateway check-in
// import (service/account_gateway_checkin.go) owns the stored credential
// object; these constants keep the login/renewal side reading and writing the
// same fields without depending on that file.
const (
	AccountCredentialSiteURL      = "site_url"
	AccountCredentialUsername     = "username"
	AccountCredentialEmail        = "email"
	AccountCredentialUserID       = "user_id"
	AccountCredentialPassword     = "password"
	AccountCredentialAccessToken  = "access_token"
	AccountCredentialRefreshToken = "refresh_token"
	AccountCredentialTOTP         = "totp"
	AccountCredentialAuthMode     = "auth_mode"
)

// normalizeAccountGatewayTOTP normalizes a stored TOTP secret (bare Base32,
// otpauth URL, or space-grouped Base32) to the upper-case Base32 form used by
// channelCheckinTOTP. It is a local fallback; the gateway check-in import
// service owns the canonical normalization and the same rules are applied.
func normalizeAccountGatewayTOTP(input string) (string, error) {
	value := strings.TrimSpace(input)
	if strings.HasPrefix(strings.ToLower(value), "otpauth://") {
		parsed, err := url.Parse(value)
		if err != nil {
			return "", errors.New("invalid totp secret")
		}
		value = parsed.Query().Get("secret")
	}
	value = strings.ToUpper(strings.Join(strings.Fields(value), ""))
	value = strings.TrimRight(value, "=")
	if value == "" || len(value) > 256 {
		return "", errors.New("invalid totp secret")
	}
	for _, char := range value {
		if (char < 'A' || char > 'Z') && (char < '2' || char > '7') {
			return "", errors.New("invalid totp secret")
		}
	}
	if _, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(value); err != nil {
		return "", errors.New("invalid totp secret")
	}
	return value, nil
}

// Check-in account renewal, ported from azurekiln-gateway-checkin
// server/engine.js ensure() and the newapi/sub2api gateways. The access token
// is the primary session; a refresh token or the account password renews it.
// Rotated tokens are written back to the encrypted account credentials at
// once, and renewal of one account is serialized in-process and across nodes.

const (
	channelCheckinRenewAhead    = 5 * time.Minute
	channelCheckinMinAhead      = time.Minute
	channelCheckinMaxSecret     = 8192
	channelCheckinPasswordLabel = "password-v2"
	channelCheckinRenewLockTTL  = 2 * time.Minute
	channelCheckinRenewLockWait = 30 * time.Second
	channelCheckinRenewLockPoll = 100 * time.Millisecond
)

var errChannelCheckinRenewAuth = errors.New("channel check-in renewal rejected the stored credential")

// channelCheckinSession is the in-memory working copy of one account's login
// session: loaded from the encrypted credentials, renewed by a gateway flow
// and written back only when a flow produced a new session.
type channelCheckinSession struct {
	AccessToken  string
	RefreshToken string
	UserID       string
	Username     string
	Password     string
	Email        string
	TOTP         string
	SessionID    string // newapi X-Auth-Session (sid) used for refresh
	ExpiresAt    int64  // unix seconds; 0 means unknown
	IssuedAt     int64
	Renewed      bool
	// SuppliedCode is the one-time second-factor code a human submitted for
	// this login call only. It stays in memory and is never persisted.
	SuppliedCode string
}

func (session *channelCheckinSession) wipe() {
	channelCheckinWipeString(&session.AccessToken)
	channelCheckinWipeString(&session.RefreshToken)
	channelCheckinWipeString(&session.Password)
	channelCheckinWipeString(&session.TOTP)
	channelCheckinWipeString(&session.SuppliedCode)
}

// channelCheckinSessionSource is the credential store seam of the adapter.
// Production reads and writes the encrypted account credentials; tests inject
// in-memory functions.
type channelCheckinSessionSource struct {
	Load func(context.Context, ChannelCheckinTarget) (channelCheckinSession, error)
	Save func(context.Context, ChannelCheckinTarget, channelCheckinSession) error
}

var channelCheckinRenewLocks = struct {
	mutex sync.Mutex
	held  map[int]chan struct{}
}{held: map[int]chan struct{}{}}

// channelCheckinLockAccount serializes renewal of one account inside this
// process.
func channelCheckinLockAccount(ctx context.Context, accountID int) (func(), error) {
	for {
		channelCheckinRenewLocks.mutex.Lock()
		wait, busy := channelCheckinRenewLocks.held[accountID]
		if !busy {
			release := make(chan struct{})
			channelCheckinRenewLocks.held[accountID] = release
			channelCheckinRenewLocks.mutex.Unlock()
			return func() {
				channelCheckinRenewLocks.mutex.Lock()
				delete(channelCheckinRenewLocks.held, accountID)
				close(release)
				channelCheckinRenewLocks.mutex.Unlock()
			}, nil
		}
		channelCheckinRenewLocks.mutex.Unlock()
		select {
		case <-wait:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

// channelCheckinLocalSession reads the stored login session from the encrypted
// account credentials.
func channelCheckinLocalSession(ctx context.Context, target ChannelCheckinTarget) (channelCheckinSession, error) {
	account, err := model.GetAccount(ctx, target.AccountID)
	if err != nil || account.DeletedAt.Valid || account.Status != "active" ||
		account.Platform != target.SiteType || (account.Type != "upstream" && account.Type != "apikey" && account.Type != "oauth") ||
		account.ExpiresAt > 0 && account.ExpiresAt <= time.Now().Unix() {
		return channelCheckinSession{}, ErrChannelCheckinCredential
	}
	values, err := account.OpenCredentials()
	if err != nil {
		return channelCheckinSession{}, ErrChannelCheckinCredential
	}
	defer clearAccountCredentialValues(values)
	session, err := channelCheckinSessionFromCredentials(target.SiteType, values)
	if err != nil {
		session.wipe()
		return channelCheckinSession{}, err
	}
	return session, nil
}

func channelCheckinCredentialText(values map[string]common.RawMessage, key string) string {
	var text string
	if common.Unmarshal(values[key], &text) == nil {
		return text
	}
	return ""
}

func channelCheckinCredentialToken(raw common.RawMessage) string {
	var text string
	if len(raw) == 0 || common.Unmarshal(raw, &text) != nil {
		return ""
	}
	text = strings.TrimSpace(text)
	if text == "" || len(text) > channelCheckinMaxSecret+1024 || strings.ContainsAny(text, " \t\r\n\x00\v\f") {
		return ""
	}
	return text
}

// channelCheckinSessionFromCredentials maps the gateway check-in credential
// field names (AccountCredential* in account_gateway_checkin.go) to a session.
func channelCheckinSessionFromCredentials(siteType string, values map[string]common.RawMessage) (channelCheckinSession, error) {
	session := channelCheckinSession{
		Username: strings.TrimSpace(channelCheckinCredentialText(values, AccountCredentialUsername)),
		Email:    strings.TrimSpace(channelCheckinCredentialText(values, AccountCredentialEmail)),
		Password: channelCheckinCredentialText(values, AccountCredentialPassword),
	}
	session.AccessToken = channelCheckinCredentialToken(values[AccountCredentialAccessToken])
	if session.AccessToken == "" {
		// Older api key accounts name the token api_key or token.
		for _, key := range []string{"api_key", "token"} {
			if token := channelCheckinCredentialToken(values[key]); token != "" {
				session.AccessToken = token
				break
			}
		}
	}
	session.RefreshToken = channelCheckinCredentialToken(values[AccountCredentialRefreshToken])
	if totp := strings.TrimSpace(channelCheckinCredentialText(values, AccountCredentialTOTP)); totp != "" {
		normalized, err := normalizeAccountGatewayTOTP(totp)
		if err != nil {
			return channelCheckinSession{}, ErrChannelCheckinCredential
		}
		session.TOTP = normalized
	}
	if password := session.Password; password != "" && (len(password) > channelCheckinMaxSecret || strings.ContainsRune(password, '\x00')) {
		return channelCheckinSession{}, ErrChannelCheckinCredential
	}
	if session.Username != "" && (len(session.Username) > channelCheckinMaxSecret || strings.ContainsAny(session.Username, "\x00")) {
		return channelCheckinSession{}, ErrChannelCheckinCredential
	}
	if session.Email != "" && len(session.Email) > 254 {
		return channelCheckinSession{}, ErrChannelCheckinCredential
	}
	if len(session.AccessToken) > channelCheckinMaxSecret+1024 || strings.ContainsAny(session.AccessToken, " \t\r\n\x00\v\f") {
		return channelCheckinSession{}, ErrChannelCheckinCredential
	}
	session.UserID = channelCheckinCredentialIdentity(values[AccountCredentialUserID])
	session.SessionID = channelCheckinCredentialToken(values["new_api_session_id"])
	if siteType == "newapi" && session.SessionID == "" {
		session.SessionID = channelCheckinCredentialToken(values["session_id"])
	}
	if siteType == "newapi" && session.UserID == "" {
		session.UserID = channelCheckinCredentialIdentity(values["new_api_user_id"])
	}
	expiry, expiryErr := accountCredentialExpiry(values)
	if expiryErr != nil {
		return channelCheckinSession{}, ErrChannelCheckinCredential
	}
	session.ExpiresAt = expiry
	return session, nil
}

// channelCheckinWriteSession persists the rotated token pair on the existing
// encrypted credential object. Only the session fields change; user supplied
// credentials stay untouched.
func channelCheckinWriteSession(ctx context.Context, target ChannelCheckinTarget, session channelCheckinSession) error {
	account, err := model.GetAccount(ctx, target.AccountID)
	if err != nil || account.DeletedAt.Valid || account.Platform != target.SiteType {
		return ErrChannelCheckinCredential
	}
	values, err := account.OpenCredentials()
	if err != nil {
		return ErrChannelCheckinCredential
	}
	defer clearAccountCredentialValues(values)
	set := func(key, value string) error {
		encoded, err := common.Marshal(value)
		if err != nil {
			return err
		}
		values[key] = encoded
		return nil
	}
	if session.AccessToken != "" {
		if err := set(AccountCredentialAccessToken, session.AccessToken); err != nil {
			return ErrChannelCheckinCredential
		}
	}
	if session.RefreshToken != "" {
		if err := set(AccountCredentialRefreshToken, session.RefreshToken); err != nil {
			return ErrChannelCheckinCredential
		}
	}
	if session.UserID != "" {
		if err := set(AccountCredentialUserID, session.UserID); err != nil {
			return ErrChannelCheckinCredential
		}
	}
	if session.SessionID != "" {
		if err := set("new_api_session_id", session.SessionID); err != nil {
			return ErrChannelCheckinCredential
		}
	}
	if session.ExpiresAt > 0 {
		if err := set("expires_at", strconv.FormatInt(session.ExpiresAt, 10)); err != nil {
			return ErrChannelCheckinCredential
		}
	} else {
		delete(values, "expires_at")
	}
	// Compare-and-swap: a concurrent writer that already rotated the same
	// account wins; the caller's token is still valid because renewal is
	// serialized, and the upstream token issued to us stays usable.
	if _, err := model.CompareAndSwapAccountCredentials(ctx, account, values); err != nil && !errors.Is(err, model.ErrAccountConflict) {
		return ErrChannelCheckinCredential
	}
	return nil
}

func (adapter *channelCheckinSiteAdapter) now() time.Time {
	if adapter.nowFunc != nil {
		return adapter.nowFunc().UTC()
	}
	return time.Now().UTC()
}

func (adapter *channelCheckinSiteAdapter) sessionSource() channelCheckinSessionSource {
	source := channelCheckinSessionSource{Load: channelCheckinLocalSession, Save: channelCheckinWriteSession}
	if adapter.loadSession != nil {
		source.Load = adapter.loadSession
	}
	if adapter.saveSession != nil {
		source.Save = adapter.saveSession
	}
	return source
}

// channelCheckinAhead matches the gateway rule: renew ahead of expiry, and for
// a short-lived token renew in its last quarter instead of on every call.
func channelCheckinAhead(expiresAt, issuedAt int64) time.Duration {
	if expiresAt > 0 && issuedAt > 0 && expiresAt > issuedAt {
		lifetime := time.Duration(expiresAt-issuedAt) * time.Second
		return min(channelCheckinRenewAhead, max(channelCheckinMinAhead, lifetime/4))
	}
	return channelCheckinRenewAhead
}

func (session channelCheckinSession) usable(now time.Time) bool {
	if session.AccessToken == "" {
		return false
	}
	if session.ExpiresAt <= 0 {
		return true
	}
	return now.Add(channelCheckinAhead(session.ExpiresAt, session.IssuedAt)).Unix() < session.ExpiresAt
}

// requiresRenewal reports whether the stored session must be renewed before
// use: no access token, or an expiry that is reached or within the renewal
// window.
func (session channelCheckinSession) requiresRenewal(now time.Time) bool {
	return !session.usable(now)
}

// resolveSession returns a usable login session for the target, renewing it
// with the refresh token first and a password login second. Renewal of one
// account is serialized; after waiting it re-reads the stored session so a
// rotated refresh token is never presented twice.
func (adapter *channelCheckinSiteAdapter) resolveSession(ctx context.Context, target ChannelCheckinTarget) (channelCheckinSession, error) {
	source := adapter.sessionSource()
	session, err := source.Load(ctx, target)
	if err != nil {
		return channelCheckinSession{}, err
	}
	if !session.requiresRenewal(adapter.now()) {
		return session, nil
	}
	unlock, err := adapter.acquireRenewLock(ctx, target.AccountID)
	if err != nil {
		return channelCheckinSession{}, err
	}
	defer unlock()
	session, err = source.Load(ctx, target)
	if err != nil {
		return channelCheckinSession{}, err
	}
	if !session.requiresRenewal(adapter.now()) {
		return session, nil
	}
	return adapter.renewSession(ctx, target, session, source)
}

// renewSession tries the refresh token first, then the password login. A
// still-valid token is kept when renewal is only temporarily unavailable, as
// the gateway does.
func (adapter *channelCheckinSiteAdapter) renewSession(ctx context.Context, target ChannelCheckinTarget, session channelCheckinSession, source channelCheckinSessionSource) (channelCheckinSession, error) {
	keepValid := session.usable(adapter.now())
	var lastErr error
	if session.RefreshToken != "" && (target.SiteType == "sub2api" || session.SessionID != "" && session.UserID != "") {
		refreshed, err := adapter.refreshSession(ctx, target, session)
		if err == nil {
			return adapter.persistSession(ctx, target, refreshed, source)
		}
		lastErr = err
		if !errors.Is(err, errChannelCheckinRenewAuth) {
			if keepValid {
				return session, nil
			}
			return channelCheckinSession{}, channelCheckinRenewError(err)
		}
	}
	if channelCheckinCanPasswordLogin(target, session) {
		loggedIn, err := adapter.loginSession(ctx, target, session)
		if err == nil {
			return adapter.persistSession(ctx, target, loggedIn, source)
		}
		lastErr = err
	}
	if keepValid {
		return session, nil
	}
	if lastErr != nil {
		return channelCheckinSession{}, channelCheckinRenewError(lastErr)
	}
	return channelCheckinSession{}, ErrChannelCheckinCredential
}

func channelCheckinCanPasswordLogin(target ChannelCheckinTarget, session channelCheckinSession) bool {
	if session.Password == "" {
		return false
	}
	if target.SiteType == "sub2api" {
		return strings.TrimSpace(session.Email) != "" || strings.TrimSpace(session.Username) != ""
	}
	return strings.TrimSpace(session.Username) != ""
}

func channelCheckinRenewError(err error) error {
	switch {
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return err
	case errors.Is(err, ErrChannelCheckinRequiresHuman):
		return ErrChannelCheckinRequiresHuman
	case errors.Is(err, ErrChannelCheckinSiteRequest):
		return ErrChannelCheckinSiteRequest
	default:
		return ErrChannelCheckinCredential
	}
}

// persistSession writes a rotated token pair back before any follow-up request
// uses it, so a crash never loses the new tokens.
func (adapter *channelCheckinSiteAdapter) persistSession(ctx context.Context, target ChannelCheckinTarget, session channelCheckinSession, source channelCheckinSessionSource) (channelCheckinSession, error) {
	if session.Renewed {
		if err := source.Save(ctx, target, session); err != nil {
			session.wipe()
			return channelCheckinSession{}, ErrChannelCheckinCredential
		}
	}
	return session, nil
}

var channelCheckinRenewUnlock = redis.NewScript(`
if redis.call('GET',KEYS[1])~=ARGV[1] then return 0 end
return redis.call('DEL',KEYS[1])
`)

// acquireDistributedAccountRenewLock takes the cross-node Redis lease of one
// account's renewal when Redis is configured. Without Redis, the in-process
// lock and the credential compare-and-swap are the whole serialization; a
// second node waits for the owner to write the rotated tokens, then reloads
// them. The returned function releases the lease.
func acquireDistributedAccountRenewLock(ctx context.Context, accountID int) (func(), bool) {
	if !common.RedisEnabled {
		return func() {}, true
	}
	client := common.RDB
	if client == nil {
		return nil, false
	}
	key := "new-api:channel-checkin-renew:" + strconv.Itoa(accountID)
	owner := common.GetUUID()
	deadline := time.Now().Add(channelCheckinRenewLockWait)
	for {
		commandContext, cancel := context.WithTimeout(ctx, time.Second)
		acquired, err := client.SetNX(commandContext, key, owner, channelCheckinRenewLockTTL).Result()
		cancel()
		if err != nil {
			return nil, false
		}
		if acquired {
			return func() {
				cleanup, stop := context.WithTimeout(context.Background(), time.Second)
				defer stop()
				_, _ = channelCheckinRenewUnlock.Run(cleanup, client, []string{key}, owner).Result()
			}, true
		}
		poll := time.NewTimer(channelCheckinRenewLockPoll)
		select {
		case <-ctx.Done():
			poll.Stop()
			return nil, false
		case <-poll.C:
		}
		if time.Now().After(deadline) {
			return nil, false
		}
	}
}

// acquireRenewLock serializes renewal of one account: the in-process lock
// always, the Redis lease additionally when another node can share the
// account. Tests may inject adapter.lockAccount.
func (adapter *channelCheckinSiteAdapter) acquireRenewLock(ctx context.Context, accountID int) (func(), error) {
	if adapter.lockAccount != nil {
		return adapter.lockAccount(ctx, accountID)
	}
	unlockLocal, err := channelCheckinLockAccount(ctx, accountID)
	if err != nil {
		return nil, err
	}
	unlockDistributed, ok := acquireDistributedAccountRenewLock(ctx, accountID)
	if !ok {
		unlockLocal()
		return nil, ErrChannelCheckinCredential
	}
	return func() {
		unlockDistributed()
		unlockLocal()
	}, nil
}

// refreshSession renews the access token with the stored refresh credential.
// A rejected refresh returns errChannelCheckinRenewAuth so the caller falls
// back to a password login; a transient failure returns ErrChannelCheckinSiteRequest.
func (adapter *channelCheckinSiteAdapter) refreshSession(ctx context.Context, target ChannelCheckinTarget, session channelCheckinSession) (channelCheckinSession, error) {
	if target.SiteType == "sub2api" {
		return adapter.refreshSub2APISession(ctx, target, session)
	}
	return adapter.refreshNewAPISession(ctx, target, session)
}

func (adapter *channelCheckinSiteAdapter) refreshSub2APISession(ctx context.Context, target ChannelCheckinTarget, session channelCheckinSession) (channelCheckinSession, error) {
	body, err := common.Marshal(map[string]string{"refresh_token": session.RefreshToken})
	if err != nil {
		return channelCheckinSession{}, ErrChannelCheckinCredential
	}
	defer clear(body)
	response, err := adapter.request(ctx, target, channelCheckinRequest{method: http.MethodPost, endpoint: "/api/v1/auth/refresh", body: body, sub2APIHeaders: true})
	if err != nil {
		return channelCheckinSession{}, err
	}
	if response.StatusCode == http.StatusUnauthorized || response.StatusCode == http.StatusBadRequest || response.StatusCode == http.StatusForbidden {
		return channelCheckinSession{}, errChannelCheckinRenewAuth
	}
	if response.StatusCode == http.StatusTooManyRequests || response.StatusCode >= http.StatusInternalServerError {
		return channelCheckinSession{}, ErrChannelCheckinSiteRequest
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return channelCheckinSession{}, errChannelCheckinRenewAuth
	}
	data, err := parseSub2APIEnvelope(response.Body)
	if err != nil {
		return channelCheckinSession{}, err
	}
	accessToken := channelCheckinCredentialToken(data["access_token"])
	if accessToken == "" {
		return channelCheckinSession{}, ErrChannelCheckinSiteRequest
	}
	refreshed := session
	refreshed.AccessToken = accessToken
	if token := channelCheckinCredentialToken(data["refresh_token"]); token != "" {
		refreshed.RefreshToken = token
	}
	refreshed.ExpiresAt = adapter.sessionExpiry(data, accessToken)
	refreshed.IssuedAt = adapter.now().Unix()
	refreshed.Renewed = true
	return refreshed, nil
}

func (adapter *channelCheckinSiteAdapter) refreshNewAPISession(ctx context.Context, target ChannelCheckinTarget, session channelCheckinSession) (channelCheckinSession, error) {
	response, err := adapter.request(ctx, target, channelCheckinRequest{method: http.MethodPost, endpoint: "/api/user/auth/refresh", body: []byte("{}"), newAPIRefresh: true, sessionID: session.SessionID})
	if err != nil {
		return channelCheckinSession{}, err
	}
	if response.StatusCode == http.StatusUnauthorized || response.StatusCode == http.StatusBadRequest || response.StatusCode == http.StatusForbidden {
		return channelCheckinSession{}, errChannelCheckinRenewAuth
	}
	if response.StatusCode == http.StatusTooManyRequests || response.StatusCode >= http.StatusInternalServerError {
		return channelCheckinSession{}, ErrChannelCheckinSiteRequest
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return channelCheckinSession{}, errChannelCheckinRenewAuth
	}
	var envelope struct {
		Success *bool                        `json:"success"`
		Data    map[string]common.RawMessage `json:"data"`
	}
	if common.Unmarshal(response.Body, &envelope) != nil || envelope.Success == nil || !*envelope.Success || envelope.Data == nil {
		return channelCheckinSession{}, errChannelCheckinRenewAuth
	}
	data := envelope.Data
	accessToken := channelCheckinCredentialToken(data["access_token"])
	if accessToken == "" {
		return channelCheckinSession{}, ErrChannelCheckinSiteRequest
	}
	// The renewed session must keep the same identity.
	sid := session.SessionID
	if rawSession, ok := channelCheckinJSONObject(data["session"]); ok {
		if value := channelCheckinCredentialToken(rawSession["sid"]); value != "" {
			sid = value
		}
	}
	if sid != session.SessionID {
		return channelCheckinSession{}, errChannelCheckinRenewAuth
	}
	userID := session.UserID
	if rawUser, ok := channelCheckinJSONObject(data["user"]); ok {
		if value := channelCheckinCredentialIdentity(rawUser["id"]); value != "" {
			userID = value
		}
	}
	if userID != session.UserID {
		return channelCheckinSession{}, errChannelCheckinRenewAuth
	}
	refreshed := session
	refreshed.AccessToken = accessToken
	if expiry := channelCheckinUnixSeconds(data["access_expires_at"]); expiry > 0 {
		refreshed.ExpiresAt = expiry
	}
	refreshed.IssuedAt = adapter.now().Unix()
	refreshed.Renewed = true
	return refreshed, nil
}

// loginSession performs a password login, completing TOTP when the site asks
// for a second factor. A human verification challenge stops here.
func (adapter *channelCheckinSiteAdapter) loginSession(ctx context.Context, target ChannelCheckinTarget, session channelCheckinSession) (channelCheckinSession, error) {
	if target.SiteType == "sub2api" {
		return adapter.loginSub2APISession(ctx, target, session)
	}
	return adapter.loginNewAPISession(ctx, target, session)
}

func (adapter *channelCheckinSiteAdapter) totpCode(session channelCheckinSession) string {
	if session.TOTP == "" {
		return ""
	}
	code, err := channelCheckinTOTP(session.TOTP, adapter.now())
	if err != nil {
		return ""
	}
	return code
}

// secondFactorCode answers a site challenge: the stored TOTP secret is used
// first when one exists; otherwise, and when the human supplied a code, that
// in-memory code answers. The code never leaves the login request.
func (adapter *channelCheckinSiteAdapter) secondFactorCode(session channelCheckinSession) string {
	if session.TOTP != "" {
		if code := adapter.totpCode(session); code != "" {
			return code
		}
	}
	return session.SuppliedCode
}

// channelCheckinLoginChallengeFailed classifies a challenge the site still
// wants after a second-factor code was submitted. A site-side marker (Turnstile,
// captcha, passkey) can never be answered with a code; anything else means the
// submitted code did not satisfy the challenge.
func channelCheckinLoginChallengeFailed(response channelCheckinHTTPResult) error {
	if channelCheckinBodyLoginChallenge(response.Body) || channelCheckinBodyNeedsHuman(response.Body) {
		return channelCheckinSiteChallenge()
	}
	return ErrChannelCheckinRequiresHuman
}

func (adapter *channelCheckinSiteAdapter) loginSub2APISession(ctx context.Context, target ChannelCheckinTarget, session channelCheckinSession) (channelCheckinSession, error) {
	identity := strings.TrimSpace(session.Email)
	// sub2api logs in with the email; the gateway's username field carries it.
	if strings.TrimSpace(session.Username) != "" {
		identity = strings.TrimSpace(session.Username)
	}
	if identity == "" || session.Password == "" {
		return channelCheckinSession{}, ErrChannelCheckinCredential
	}
	body, err := common.Marshal(map[string]string{"email": identity, "password": session.Password})
	if err != nil {
		return channelCheckinSession{}, ErrChannelCheckinCredential
	}
	defer clear(body)
	response, err := adapter.request(ctx, target, channelCheckinRequest{method: http.MethodPost, endpoint: "/api/v1/auth/login", body: body, sub2APIHeaders: true})
	if err != nil {
		return channelCheckinSession{}, err
	}
	if err := channelCheckinClassifyLoginResponse(response); err != nil {
		return channelCheckinSession{}, err
	}
	data, err := parseSub2APIEnvelope(response.Body)
	if err != nil {
		return channelCheckinSession{}, err
	}
	if requires2FA, _ := channelCheckinOptionalBool(data["requires_2fa"]); requires2FA {
		tempToken := channelCheckinCredentialToken(data["temp_token"])
		code := adapter.secondFactorCode(session)
		if tempToken == "" {
			return channelCheckinSession{}, ErrChannelCheckinSiteRequest
		}
		if code == "" {
			return channelCheckinSession{}, ErrChannelCheckinRequiresHuman
		}
		challengeBody, err := common.Marshal(map[string]string{"temp_token": tempToken, "totp_code": code})
		if err != nil {
			return channelCheckinSession{}, ErrChannelCheckinCredential
		}
		defer clear(challengeBody)
		response, err = adapter.request(ctx, target, channelCheckinRequest{method: http.MethodPost, endpoint: "/api/v1/auth/login/2fa", body: challengeBody, sub2APIHeaders: true})
		if err != nil {
			return channelCheckinSession{}, err
		}
		if err := channelCheckinClassifyLoginResponse(response); err != nil {
			if errors.Is(err, ErrChannelCheckinRequiresHuman) {
				return channelCheckinSession{}, channelCheckinLoginChallengeFailed(response)
			}
			return channelCheckinSession{}, err
		}
		if data, err = parseSub2APIEnvelope(response.Body); err != nil {
			return channelCheckinSession{}, err
		}
	}
	accessToken := channelCheckinCredentialToken(data["access_token"])
	if accessToken == "" {
		return channelCheckinSession{}, ErrChannelCheckinSiteRequest
	}
	loggedIn := session
	loggedIn.AccessToken = accessToken
	if token := channelCheckinCredentialToken(data["refresh_token"]); token != "" {
		loggedIn.RefreshToken = token
	}
	loggedIn.ExpiresAt = adapter.sessionExpiry(data, accessToken)
	loggedIn.IssuedAt = adapter.now().Unix()
	if rawUser, ok := channelCheckinJSONObject(data["user"]); ok {
		if value := channelCheckinCredentialIdentity(rawUser["id"]); value != "" {
			loggedIn.UserID = value
		}
	}
	loggedIn.Renewed = true
	return loggedIn, nil
}

func (adapter *channelCheckinSiteAdapter) loginNewAPISession(ctx context.Context, target ChannelCheckinTarget, session channelCheckinSession) (channelCheckinSession, error) {
	if strings.TrimSpace(session.Username) == "" || session.Password == "" {
		return channelCheckinSession{}, ErrChannelCheckinCredential
	}
	body := map[string]string{"username": session.Username}
	// The session-token fork encrypts the password with the site's public
	// key; a site without the capability endpoint uses plaintext.
	encryption, err := adapter.newAPIEncryptionKey(ctx, target)
	if err != nil {
		return channelCheckinSession{}, err
	}
	if encryption != nil {
		encrypted, encryptErr := encryptNewAPIPassword(session.Password, encryption)
		if encryptErr != nil {
			return channelCheckinSession{}, ErrChannelCheckinCredential
		}
		body["password_encrypted"] = encrypted.passwordEncrypted
		body["encryption_key_id"] = encrypted.keyID
	} else {
		body["password"] = session.Password
	}
	encoded, err := common.Marshal(body)
	if err != nil {
		return channelCheckinSession{}, ErrChannelCheckinCredential
	}
	defer clear(encoded)
	response, err := adapter.request(ctx, target, channelCheckinRequest{method: http.MethodPost, endpoint: "/api/user/login", body: encoded})
	if err != nil {
		return channelCheckinSession{}, err
	}
	if err := channelCheckinClassifyLoginResponse(response); err != nil {
		return channelCheckinSession{}, err
	}
	data, err := parseNewAPILoginEnvelope(response.Body)
	if err != nil {
		return channelCheckinSession{}, err
	}
	if requires, _ := channelCheckinOptionalBool(data["require_verification"]); requires {
		flowToken := channelCheckinCredentialToken(data["flow_token"])
		if flowToken == "" {
			return channelCheckinSession{}, ErrChannelCheckinSiteRequest
		}
		// Only a 2FA method can be completed automatically; a Passkey-only
		// site needs a human.
		if !channelCheckinNewAPIHasTOTPMethod(data["methods"]) {
			return channelCheckinSession{}, channelCheckinSiteChallenge()
		}
		code := adapter.secondFactorCode(session)
		if code == "" {
			return channelCheckinSession{}, ErrChannelCheckinRequiresHuman
		}
		if data, err = adapter.newAPIVerifyFlow(ctx, target, flowToken, code); err != nil {
			return channelCheckinSession{}, err
		}
	} else if requires2FA, _ := channelCheckinOptionalBool(data["require_2fa"]); requires2FA {
		code := adapter.secondFactorCode(session)
		if code == "" {
			return channelCheckinSession{}, ErrChannelCheckinRequiresHuman
		}
		if data, err = adapter.newAPILegacy2FA(ctx, target, code); err != nil {
			return channelCheckinSession{}, err
		}
	}
	loggedIn := session
	if accessToken := channelCheckinCredentialToken(data["access_token"]); accessToken != "" {
		loggedIn.AccessToken = accessToken
		if expiry := channelCheckinUnixSeconds(data["access_expires_at"]); expiry > 0 {
			loggedIn.ExpiresAt = expiry
		} else {
			loggedIn.ExpiresAt = channelCheckinJWTExpiry(accessToken)
		}
	}
	if rawSession, ok := channelCheckinJSONObject(data["session"]); ok {
		if sid := channelCheckinCredentialToken(rawSession["sid"]); sid != "" {
			loggedIn.SessionID = sid
		}
	}
	if rawUser, ok := channelCheckinJSONObject(data["user"]); ok {
		if value := channelCheckinCredentialIdentity(rawUser["id"]); value != "" {
			loggedIn.UserID = value
		}
	}
	if rawDataUser, ok := channelCheckinJSONObject(data["user_data"]); ok {
		if value := channelCheckinCredentialIdentity(rawDataUser["id"]); value != "" {
			loggedIn.UserID = value
		}
	}
	if loggedIn.AccessToken == "" {
		return channelCheckinSession{}, ErrChannelCheckinSiteRequest
	}
	loggedIn.IssuedAt = adapter.now().Unix()
	loggedIn.Renewed = true
	return loggedIn, nil
}

func channelCheckinNewAPIHasTOTPMethod(raw common.RawMessage) bool {
	var methods []map[string]common.RawMessage
	if len(raw) == 0 || common.Unmarshal(raw, &methods) != nil {
		return false
	}
	for _, method := range methods {
		var name string
		if common.Unmarshal(method["method"], &name) != nil || name != "2fa" {
			continue
		}
		if available, ok := channelCheckinOptionalBool(method["available"]); !ok || available {
			return true
		}
	}
	return false
}

type channelCheckinNewAPIEncryption struct {
	keyID     string
	publicKey *rsa.PublicKey
}

func (adapter *channelCheckinSiteAdapter) newAPIEncryptionKey(ctx context.Context, target ChannelCheckinTarget) (*channelCheckinNewAPIEncryption, error) {
	response, err := adapter.request(ctx, target, channelCheckinRequest{method: http.MethodGet, endpoint: "/api/user/login/encryption-key"})
	if err != nil {
		return nil, err
	}
	// Only a missing capability endpoint permits a plaintext login.
	if response.StatusCode == http.StatusNotFound || response.StatusCode == http.StatusMethodNotAllowed {
		return nil, nil
	}
	if response.StatusCode >= http.StatusInternalServerError {
		return nil, ErrChannelCheckinSiteRequest
	}
	var envelope struct {
		Success *bool                        `json:"success"`
		Data    map[string]common.RawMessage `json:"data"`
	}
	if common.Unmarshal(response.Body, &envelope) != nil || envelope.Success == nil || !*envelope.Success {
		return nil, ErrChannelCheckinSiteRequest
	}
	data := envelope.Data
	enabled, hasEnabled := channelCheckinOptionalBool(data["enabled"])
	if !hasEnabled {
		return nil, ErrChannelCheckinSiteRequest
	}
	if !enabled {
		return nil, nil
	}
	keyID := channelCheckinCredentialToken(data["kid"])
	publicKeyPEM := channelCheckinCredentialText(data, "public_key")
	if keyID == "" || !strings.Contains(publicKeyPEM, "BEGIN PUBLIC KEY") {
		return nil, ErrChannelCheckinSiteRequest
	}
	block, _ := pem.Decode([]byte(publicKeyPEM))
	if block == nil {
		return nil, ErrChannelCheckinSiteRequest
	}
	parsed, parseErr := x509.ParsePKIXPublicKey(block.Bytes)
	if parseErr != nil {
		return nil, ErrChannelCheckinSiteRequest
	}
	publicKey, ok := parsed.(*rsa.PublicKey)
	if !ok || publicKey.N == nil || publicKey.N.BitLen() < 2048 {
		return nil, ErrChannelCheckinSiteRequest
	}
	return &channelCheckinNewAPIEncryption{keyID: keyID, publicKey: publicKey}, nil
}

type channelCheckinEncryptedPassword struct {
	passwordEncrypted string
	keyID             string
}

// encryptNewAPIPassword mirrors the fork's v2 scheme: RSA-OAEP(SHA-256, label
// "password-v2") wraps a random AES-256-GCM key; the password is sealed with
// AAD "password-v2:<kid>".
func encryptNewAPIPassword(password string, encryption *channelCheckinNewAPIEncryption) (channelCheckinEncryptedPassword, error) {
	rawKey := make([]byte, 32)
	nonce := make([]byte, 12)
	if _, err := rand.Read(rawKey); err != nil {
		return channelCheckinEncryptedPassword{}, err
	}
	defer clear(rawKey)
	if _, err := rand.Read(nonce); err != nil {
		return channelCheckinEncryptedPassword{}, err
	}
	wrapped, err := rsa.EncryptOAEP(sha256.New(), rand.Reader, encryption.publicKey, rawKey, []byte(channelCheckinPasswordLabel))
	if err != nil {
		return channelCheckinEncryptedPassword{}, err
	}
	block, err := aes.NewCipher(rawKey)
	if err != nil {
		return channelCheckinEncryptedPassword{}, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return channelCheckinEncryptedPassword{}, err
	}
	sealed := aead.Seal(nil, nonce, []byte(password), []byte(channelCheckinPasswordLabel+":"+encryption.keyID))
	encoded := "v2." + base64.StdEncoding.EncodeToString(wrapped) + "." + base64.StdEncoding.EncodeToString(nonce) + "." + base64.StdEncoding.EncodeToString(sealed)
	clear(sealed)
	return channelCheckinEncryptedPassword{passwordEncrypted: encoded, keyID: encryption.keyID}, nil
}

func (adapter *channelCheckinSiteAdapter) newAPIVerifyFlow(ctx context.Context, target ChannelCheckinTarget, flowToken, code string) (map[string]common.RawMessage, error) {
	body, err := common.Marshal(map[string]string{"flow_token": flowToken, "method": "2fa", "code": code})
	if err != nil {
		return nil, ErrChannelCheckinCredential
	}
	defer clear(body)
	response, err := adapter.request(ctx, target, channelCheckinRequest{method: http.MethodPost, endpoint: "/api/user/login/verify", body: body})
	if err != nil {
		return nil, err
	}
	if data, err := channelCheckinNewAPIChallengeResponse(response); err != nil {
		if errors.Is(err, ErrChannelCheckinRequiresHuman) {
			return nil, channelCheckinLoginChallengeFailed(response)
		}
		return nil, err
	} else {
		return data, nil
	}
}

func (adapter *channelCheckinSiteAdapter) newAPILegacy2FA(ctx context.Context, target ChannelCheckinTarget, code string) (map[string]common.RawMessage, error) {
	body, err := common.Marshal(map[string]string{"code": code})
	if err != nil {
		return nil, ErrChannelCheckinCredential
	}
	defer clear(body)
	response, err := adapter.request(ctx, target, channelCheckinRequest{method: http.MethodPost, endpoint: "/api/user/login/2fa", body: body})
	if err != nil {
		return nil, err
	}
	if data, err := channelCheckinNewAPIChallengeResponse(response); err != nil {
		if errors.Is(err, ErrChannelCheckinRequiresHuman) {
			return nil, channelCheckinLoginChallengeFailed(response)
		}
		return nil, err
	} else {
		return data, nil
	}
}

func channelCheckinNewAPIChallengeResponse(response channelCheckinHTTPResult) (map[string]common.RawMessage, error) {
	if err := channelCheckinClassifyLoginResponse(response); err != nil {
		return nil, err
	}
	return parseNewAPILoginEnvelope(response.Body)
}

func parseNewAPILoginEnvelope(body []byte) (map[string]common.RawMessage, error) {
	var envelope struct {
		Success *bool                        `json:"success"`
		Message string                       `json:"message"`
		Data    map[string]common.RawMessage `json:"data"`
	}
	if len(body) == 0 || common.Unmarshal(body, &envelope) != nil {
		return nil, ErrChannelCheckinSiteRequest
	}
	if envelope.Success == nil || !*envelope.Success {
		if channelCheckinHumanMessage(envelope.Message) {
			return nil, channelCheckinSiteChallenge()
		}
		return nil, errChannelCheckinRenewAuth
	}
	if envelope.Data == nil {
		return nil, ErrChannelCheckinSiteRequest
	}
	return envelope.Data, nil
}

// channelCheckinClassifyLoginResponse turns a non-2xx login-stage response
// into a fixed error: human challenge, rejected credential, or site failure.
// The provider message never crosses this boundary.
func channelCheckinClassifyLoginResponse(response channelCheckinHTTPResult) error {
	if response.StatusCode >= 200 && response.StatusCode < 300 {
		return nil
	}
	if response.StatusCode == http.StatusTooManyRequests || response.StatusCode >= http.StatusInternalServerError {
		return ErrChannelCheckinSiteRequest
	}
	if channelCheckinBodyNeedsHuman(response.Body) || channelCheckinBodyLoginChallenge(response.Body) {
		return channelCheckinSiteChallenge()
	}
	switch response.StatusCode {
	case http.StatusUnauthorized, http.StatusForbidden, http.StatusBadRequest:
		return errChannelCheckinRenewAuth
	}
	return ErrChannelCheckinSiteRequest
}

// channelCheckinBodyLoginChallenge matches a login-stage human verification
// (Turnstile, captcha, or a passkey-only second factor).
func channelCheckinBodyLoginChallenge(body []byte) bool {
	var envelope struct {
		Message string `json:"message"`
		Error   string `json:"error"`
	}
	_ = common.Unmarshal(body, &envelope)
	text := strings.ToLower(envelope.Message + " " + envelope.Error)
	for _, marker := range []string{"turnstile", "captcha", "passkey", "人机", "验证码"} {
		if strings.Contains(text, marker) {
			return true
		}
	}
	return false
}

func parseSub2APIEnvelope(body []byte) (map[string]common.RawMessage, error) {
	var envelope struct {
		Code    common.RawMessage            `json:"code"`
		Message string                       `json:"message"`
		Data    map[string]common.RawMessage `json:"data"`
	}
	if len(body) == 0 || common.Unmarshal(body, &envelope) != nil {
		return nil, ErrChannelCheckinSiteRequest
	}
	if !channelCheckinSuccessCode(envelope.Code) {
		if channelCheckinBodyLoginChallenge(body) {
			return nil, channelCheckinSiteChallenge()
		}
		return nil, errChannelCheckinRenewAuth
	}
	if envelope.Data == nil {
		return nil, ErrChannelCheckinSiteRequest
	}
	return envelope.Data, nil
}

func channelCheckinJSONObject(raw common.RawMessage) (map[string]common.RawMessage, bool) {
	if len(raw) == 0 || common.GetJsonType(raw) != "object" {
		return nil, false
	}
	var object map[string]common.RawMessage
	if common.Unmarshal(raw, &object) != nil || object == nil {
		return nil, false
	}
	return object, true
}

// channelCheckinTOTP computes an RFC 6238 SHA-1 six digit code with a 30
// second step, as the gateway's totp.js does.
func channelCheckinTOTP(secret string, now time.Time) (string, error) {
	normalized, err := normalizeAccountGatewayTOTP(secret)
	if err != nil {
		return "", ErrChannelCheckinCredential
	}
	key, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(normalized)
	if err != nil || len(key) == 0 {
		return "", ErrChannelCheckinCredential
	}
	var message [8]byte
	binary.BigEndian.PutUint64(message[:], uint64(now.Unix()/30))
	mac := hmac.New(sha1.New, key)
	mac.Write(message[:])
	sum := mac.Sum(nil)
	offset := sum[len(sum)-1] & 0x0f
	code := (binary.BigEndian.Uint32(sum[offset:offset+4]) & 0x7fffffff) % 1_000_000
	return fmt.Sprintf("%06d", code), nil
}

func (adapter *channelCheckinSiteAdapter) sessionExpiry(data map[string]common.RawMessage, accessToken string) int64 {
	if expiresIn := channelCheckinOptionalNumber(data["expires_in"]); expiresIn != nil && *expiresIn > 0 {
		return adapter.now().Unix() + int64(*expiresIn)
	}
	if expiry := channelCheckinUnixSeconds(data["access_expires_at"]); expiry > 0 {
		return expiry
	}
	return channelCheckinJWTExpiry(accessToken)
}

func channelCheckinUnixSeconds(raw common.RawMessage) int64 {
	number := channelCheckinOptionalNumber(raw)
	if number == nil || *number <= 0 {
		return 0
	}
	if *number < 1e12 {
		return int64(*number)
	}
	return int64(*number) / 1000
}

// channelCheckinJWTExpiry reads the exp claim of a JWT access token.
func channelCheckinJWTExpiry(token string) int64 {
	parts := strings.Split(token, ".")
	if len(parts) < 2 {
		return 0
	}
	payload, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(parts[1], "="))
	if err != nil {
		return 0
	}
	var claims struct {
		Exp int64 `json:"exp"`
	}
	if common.Unmarshal(payload, &claims) != nil || claims.Exp <= 0 {
		return 0
	}
	return claims.Exp
}
