package service

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// gatewayCheckinFakeSite is a local HTTPS site that implements the wire
// contract of one check-in upstream (Sub2API or New API) for the integration
// test. It keeps its own session state: which bearer tokens are live, which
// refresh tokens were already rotated, and whether the account checked in
// today.
type gatewayCheckinFakeSite struct {
	t      *testing.T
	server *httptest.Server
	mu     sync.Mutex

	// configuration of the site behaviour
	require2FA        bool
	totpSecret        string
	encryptedPassword bool
	privateKey        *rsa.PrivateKey
	keyID             string

	// session state
	accessTokens  map[string]bool
	refreshTokens map[string]bool
	sessions      map[string]string // newapi sid -> user id
	checkedIn     bool
	period        string

	selectedTokens map[string]bool
	acceptedClaims int

	// observable counters
	logins      int
	logins2FA   int
	refreshes   int
	checks      int
	claims      int
	claimDenied int
	requests    []string
}

func newGatewayCheckinFakeSite(t *testing.T, totpSecret string, period string) *gatewayCheckinFakeSite {
	t.Helper()
	site := &gatewayCheckinFakeSite{
		t: t, totpSecret: totpSecret, period: period,
		accessTokens: map[string]bool{}, refreshTokens: map[string]bool{}, sessions: map[string]string{},
		selectedTokens: map[string]bool{},
	}
	site.server = httptest.NewTLSServer(http.HandlerFunc(site.serve))
	t.Cleanup(site.server.Close)
	return site
}

func (site *gatewayCheckinFakeSite) issueTokens() (access, refresh, sid string) {
	access, refresh, sid = "access-"+common.GetUUID(), "refresh-"+common.GetUUID(), "sid-"+common.GetUUID()
	site.accessTokens[access] = true
	site.refreshTokens[refresh] = true
	site.sessions[sid] = "42"
	return access, refresh, sid
}

func (site *gatewayCheckinFakeSite) record(method, path string) {
	site.requests = append(site.requests, method+" "+path)
}

func (site *gatewayCheckinFakeSite) serve(w http.ResponseWriter, r *http.Request) {
	site.mu.Lock()
	defer site.mu.Unlock()
	site.record(r.Method, r.URL.Path)
	w.Header().Set("Content-Type", "application/json")
	body, _ := io.ReadAll(r.Body)
	path := r.URL.Path

	switch {
	case path == "/api/checkin/status" || path == "/api/v1/check-in/status" || path == "/api/v1/user/checkin":
		if !site.authorized(r) {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"code":401,"message":"unauthenticated"}`))
			return
		}
		if path != "/api/checkin/status" {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"code":404,"message":"route absent"}`))
			return
		}
		site.checks++
		checked := site.checkedIn
		_, _ = w.Write([]byte(`{"code":0,"data":{"enabled":true,"checked_in":` + boolText(checked) + `,"can_checkin":` + boolText(!checked) +
			`,"balance":"12.5","balance_unit":"USD","period_key":"` + site.period + `"}}`))
	case path == "/api/v1/auth/refresh":
		site.refreshes++
		var payload struct {
			RefreshToken string `json:"refresh_token"`
		}
		_ = common.Unmarshal(body, &payload)
		if !site.refreshTokens[payload.RefreshToken] {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"code":401,"message":"refresh token expired"}`))
			return
		}
		delete(site.refreshTokens, payload.RefreshToken)
		access, refresh, _ := site.issueTokens()
		_, _ = w.Write([]byte(`{"code":0,"data":{"access_token":"` + access + `","refresh_token":"` + refresh + `","expires_in":3600}}`))
	case path == "/api/v1/auth/login":
		site.logins++
		var payload struct {
			Email    string `json:"email"`
			Password string `json:"password"`
		}
		_ = common.Unmarshal(body, &payload)
		if payload.Email != "one@example.invalid" || payload.Password != "synthetic-sub-password" {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"code":400,"message":"bad credentials"}`))
			return
		}
		if site.require2FA {
			_, _ = w.Write([]byte(`{"code":0,"data":{"requires_2fa":true,"temp_token":"temp-sub"}}`))
			return
		}
		access, refresh, _ := site.issueTokens()
		_, _ = w.Write([]byte(`{"code":0,"data":{"access_token":"` + access + `","refresh_token":"` + refresh + `","expires_in":3600}}`))
	case path == "/api/v1/auth/login/2fa":
		site.logins2FA++
		var payload struct {
			TempToken string `json:"temp_token"`
			Code      string `json:"totp_code"`
		}
		_ = common.Unmarshal(body, &payload)
		if payload.TempToken != "temp-sub" || payload.Code != channelCheckinTestTOTP(site.t, site.totpSecret) {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"code":401,"message":"bad code"}`))
			return
		}
		access, refresh, _ := site.issueTokens()
		_, _ = w.Write([]byte(`{"code":0,"data":{"access_token":"` + access + `","refresh_token":"` + refresh + `","expires_in":3600}}`))
	case path == "/api/user/checkin" && r.Method == http.MethodGet:
		if !site.newAPIAuthorized(r) {
			site.unauthorizedNewAPI(w, path)
			return
		}
		site.checks++
		_, _ = w.Write([]byte(`{"success":true,"data":{"enabled":true,"stats":{"checked_in_today":` + boolText(site.checkedIn) + `}}}`))
	case path == "/api/user/self":
		if !site.newAPIAuthorized(r) {
			site.unauthorizedNewAPI(w, path)
			return
		}
		_, _ = w.Write([]byte(`{"success":true,"data":{"quota":6250000}}`))
	case path == "/api/status":
		_, _ = w.Write([]byte(`{"success":true,"data":{"quota_per_unit":500000}}`))
	case path == "/api/user/login/encryption-key":
		if !site.encryptedPassword {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"success":false,"message":"not found"}`))
			return
		}
		derived, err := x509.MarshalPKIXPublicKey(&site.privateKey.PublicKey)
		require.NoError(site.t, err)
		publicPEM := string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: derived}))
		encoded, err := common.Marshal(publicPEM)
		require.NoError(site.t, err)
		_, _ = w.Write([]byte(`{"success":true,"data":{"enabled":true,"kid":"` + site.keyID + `","public_key":` + string(encoded) + `}}`))
	case path == "/api/user/login":
		site.logins++
		var payload map[string]string
		_ = common.Unmarshal(body, &payload)
		if payload["username"] != "newapi-user" {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"success":false,"message":"bad credentials"}`))
			return
		}
		if site.encryptedPassword {
			if payload["password"] != "" || payload["encryption_key_id"] != site.keyID || site.openPassword(payload["password_encrypted"]) != "synthetic-newapi-password" {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"success":false,"message":"bad credentials"}`))
				return
			}
		} else if payload["password"] != "synthetic-newapi-password" {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"success":false,"message":"bad credentials"}`))
			return
		}
		if site.require2FA {
			_, _ = w.Write([]byte(`{"success":true,"data":{"require_verification":true,"flow_token":"flow-new","methods":[{"method":"2fa","available":true}]}}`))
			return
		}
		access, _, sid := site.issueTokens()
		_, _ = w.Write([]byte(`{"success":true,"data":{"access_token":"` + access + `","access_expires_at":` + intText(time.Now().Add(time.Hour).Unix()) +
			`,"session":{"sid":"` + sid + `"},"user":{"id":42}}}`))
	case path == "/api/user/login/verify":
		site.logins2FA++
		var payload struct {
			FlowToken string `json:"flow_token"`
			Method    string `json:"method"`
			Code      string `json:"code"`
		}
		_ = common.Unmarshal(body, &payload)
		if payload.FlowToken != "flow-new" || payload.Method != "2fa" || payload.Code != channelCheckinTestTOTP(site.t, site.totpSecret) {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"success":false,"message":"bad code"}`))
			return
		}
		access, _, sid := site.issueTokens()
		_, _ = w.Write([]byte(`{"success":true,"data":{"access_token":"` + access + `","access_expires_at":` + intText(time.Now().Add(time.Hour).Unix()) +
			`,"session":{"sid":"` + sid + `"},"user":{"id":42}}}`))
	case path == "/api/user/auth/refresh":
		site.refreshes++
		sid := r.Header.Get("X-Auth-Session")
		if site.sessions[sid] != "42" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"success":false,"message":"session expired"}`))
			return
		}
		access := "access-" + common.GetUUID()
		site.accessTokens[access] = true
		_, _ = w.Write([]byte(`{"success":true,"data":{"access_token":"` + access + `","access_expires_at":` + intText(time.Now().Add(time.Hour).Unix()) +
			`,"session":{"sid":"` + sid + `"},"user":{"id":42}}}`))
	case path == "/api/user/checkin" && r.Method == http.MethodPost:
		if !site.newAPIAuthorized(r) {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"success":false,"message":"unauthorized"}`))
			return
		}
		site.claim(r.Header.Get("Authorization"))
		_, _ = w.Write([]byte(`{"success":true,"data":{"quota_awarded":250000,"checkin_date":"` + site.period + `"}}`))
	case path == "/api/checkin":
		if !site.authorized(r) {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"code":401,"message":"unauthenticated"}`))
			return
		}
		site.claim(r.Header.Get("Authorization"))
		_, _ = w.Write([]byte(`{"code":0,"data":{"amount":5,"period_key":"` + site.period + `"}}`))
	case (path == "/api/checkin" || path == "/api/v1/check-in" || path == "/api/v1/user/checkin") && r.Method == http.MethodPost:
		if !site.authorized(r) {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"code":401,"message":"unauthenticated"}`))
			return
		}
		site.claim(r.Header.Get("Authorization"))
		_, _ = w.Write([]byte(`{"code":0,"data":{"amount":5,"period_key":"` + site.period + `"}}`))
	default:
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"message":"route absent"}`))
	}
}

// claim records one accepted check-in submission; a second submission for the
// same period is rejected the way a real site does and counted as a resend.
func (site *gatewayCheckinFakeSite) claim(authorization string) {
	site.claims++
	if site.checkedIn {
		site.claimDenied++
	} else if site.selectedTokens[authorization] {
		site.acceptedClaims++
	}
	site.checkedIn = true
}

func (site *gatewayCheckinFakeSite) authorized(r *http.Request) bool {
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	return ok && site.accessTokens[token]
}

func (site *gatewayCheckinFakeSite) newAPIAuthorized(r *http.Request) bool {
	return site.authorized(r) && r.Header.Get("New-Api-User") == "42"
}

func (site *gatewayCheckinFakeSite) unauthorizedNewAPI(w http.ResponseWriter, _ string) {
	w.WriteHeader(http.StatusUnauthorized)
	_, _ = w.Write([]byte(`{"success":false,"message":"unauthorized"}`))
}

func (site *gatewayCheckinFakeSite) openPassword(encoded string) string {
	parts := strings.Split(encoded, ".")
	if len(parts) != 4 || parts[0] != "v2" {
		return ""
	}
	wrapped, err1 := base64.StdEncoding.DecodeString(parts[1])
	nonce, err2 := base64.StdEncoding.DecodeString(parts[2])
	sealed, err3 := base64.StdEncoding.DecodeString(parts[3])
	if err1 != nil || err2 != nil || err3 != nil {
		return ""
	}
	rawKey, err := rsa.DecryptOAEP(sha256.New(), rand.Reader, site.privateKey, wrapped, []byte("password-v2"))
	if err != nil {
		return ""
	}
	block, err := aes.NewCipher(rawKey)
	if err != nil {
		return ""
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return ""
	}
	plain, err := aead.Open(nil, nonce, sealed, []byte("password-v2:"+site.keyID))
	if err != nil {
		return ""
	}
	return string(plain)
}

func boolText(value bool) string {
	if value {
		return "true"
	}
	return "false"
}

func intText(value int64) string {
	encoded, _ := common.Marshal(value)
	return string(encoded)
}

func channelCheckinTestTOTP(t *testing.T, secret string) string {
	t.Helper()
	code, err := channelCheckinTOTP(secret, time.Now())
	require.NoError(t, err)
	return code
}

// setupGatewayCheckinIntegration opens the local fake site to the check-in
// adapter the way the settings do for a self-hosted deployment and installs
// the SQLite store the runner works on.
func setupGatewayCheckinIntegration(t *testing.T) *gorm.DB {
	t.Helper()
	t.Setenv("CRYPTO_SECRET", "synthetic-integration-account-key")
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "checkin-integration.db")), &gorm.Config{Logger: logger.Discard})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.Channel{}, &model.Account{}, &model.ChannelCheckinState{}, &model.ChannelCheckinAttempt{}, &model.AuditEventOutbox{}, &model.AuditLog{}, &model.SystemTask{}, &model.SystemTaskLock{}, &model.AuthFlow{}))
	previous, previousType := model.DB, common.MainDatabaseType()
	model.DB = db
	common.SetMainDatabaseType(common.DatabaseTypeSQLite)
	fetch := system_setting.GetFetchSetting()
	previousFetch := *fetch
	fetch.EnableSSRFProtection = false
	fetch.AllowPrivateIp = true
	fetch.AllowedPorts = []string{}
	t.Cleanup(func() {
		*fetch = previousFetch
		RegisterChannelCheckinExecutor(nil)
		RegisterChannelCheckinAuthorization(ChannelCheckinAuthorization{})
		model.DB = previous
		common.SetMainDatabaseType(previousType)
		if connection, err := db.DB(); err == nil {
			_ = connection.Close()
		}
	})
	return db
}

func gatewayCheckinIntegrationChannel(t *testing.T, db *gorm.DB, name, baseURL, siteType string) *model.Channel {
	t.Helper()
	base := strings.TrimSuffix(baseURL, "/")
	channel := &model.Channel{
		Name: name, Type: 1, Models: "checkin-model", Key: "test-key", Group: "default",
		Status: common.ChannelStatusEnabled, BaseURL: &base, SiteType: common.GetPointer(siteType),
	}
	require.NoError(t, db.Create(channel).Error)
	require.NoError(t, db.Where("id = ?", channel.Id).Take(channel).Error)
	return channel
}

func gatewayCheckinIntegrationAccount(t *testing.T, accountID int) *model.Account {
	t.Helper()
	account, err := model.GetAccount(t.Context(), accountID)
	require.NoError(t, err)
	return account
}

func gatewayCheckinIntegrationState(t *testing.T, channelID int) model.ChannelCheckinState {
	t.Helper()
	var state model.ChannelCheckinState
	require.NoError(t, model.DB.Where("channel_id = ?", channelID).Take(&state).Error)
	return state
}

// TestGatewayCheckinIntegrationEndToEnd walks the whole chain with local fake
// Sub2API and New API sites: import a gateway-checkin export file, bind both
// channels automatically, expire the tokens (a refresh for the Sub2API account,
// the access token alone for the New API account), watch the check run log in
// and persist the rotated credentials, submit the check-in, and repeat the
// submission without the site ever receiving a second claim.
func TestGatewayCheckinIntegrationEndToEnd(t *testing.T) {
	db := setupGatewayCheckinIntegration(t)
	if common.MainDatabaseType() != common.DatabaseTypeSQLite {
		t.Skip("SQLite-only integration fixture")
	}

	subSite := newGatewayCheckinFakeSite(t, "JBSWY3DPEHPK3PXP", "2026-12-24")
	subSite.require2FA = true
	subAccess, subRefresh, _ := subSite.issueTokens()
	newSite := newGatewayCheckinFakeSite(t, "KRSXG5CTMVRXEZLU", "2026-12-24")
	future := time.Now().Add(time.Hour).Unix()

	subChannel := gatewayCheckinIntegrationChannel(t, db, "ch-sub2api", subSite.server.URL, "sub2api")
	newChannel := gatewayCheckinIntegrationChannel(t, db, "ch-newapi", newSite.server.URL, "")

	document := []byte(`{"format":"gateway-checkin-accounts","version":2,"exportedAt":"2026-12-24T00:00:00.000Z","accounts":[` +
		`{"provider":"chatflows","site":"` + subSite.server.URL + `","id":"1001","name":"Chat 1","email":"one@example.invalid","username":"one@example.invalid",` +
		`"password":"synthetic-sub-password","token":"` + subAccess + `","refresh_token":"` + subRefresh + `","auth_mode":"password","totp":"jbsw y3dp ehpk 3pxp","expires_at":"` + intText(future) + `"},` +
		`{"provider":"newapi","site":"` + newSite.server.URL + `","id":"2002","user_id":"42","email":"two@example.invalid","username":"newapi-user","password":"synthetic-newapi-password","auth_mode":"password","totp":"krsxg5ctmvrxezlu","expires_at":"` + intText(future) + `"}]}`)
	imported, err := ImportAccountCredentialFiles(t.Context(), AccountGatewayCheckinSource, []AccountCredentialFile{{Name: "gateway-checkin-export.json", Data: document}})
	require.NoError(t, err)
	require.Equal(t, 2, imported.Created)
	require.Equal(t, 0, imported.Failed)
	require.Empty(t, imported.Errors)

	// Import binds each channel to the only account of its site and fills the
	// missing site_type of the New API channel.
	subState, newState := gatewayCheckinIntegrationState(t, subChannel.Id), gatewayCheckinIntegrationState(t, newChannel.Id)
	subAccount, newAccount := gatewayCheckinIntegrationAccount(t, subState.AccountID), gatewayCheckinIntegrationAccount(t, newState.AccountID)
	assert.Equal(t, "sub2api", subAccount.Platform)
	assert.Equal(t, "newapi", newAccount.Platform)
	require.NoError(t, db.Where("id = ?", newChannel.Id).Take(newChannel).Error)
	assert.Equal(t, "newapi", newChannel.SiteTypeValue())
	assert.Equal(t, subSite.server.URL, subState.SiteURL)
	assert.Equal(t, newSite.server.URL, newState.SiteURL)

	// The Sub2API access token is expired and a refresh already happened on the
	// site: only a fresh read of the stored refresh token succeeds. The New API
	// account never had refresh or session credentials, so its expired access
	// token has to go through a password login.
	subSite.mu.Lock()
	subSite.refreshTokens = map[string]bool{subRefresh: true}
	subSite.mu.Unlock()
	stored, err := model.GetAccount(t.Context(), subAccount.Id)
	require.NoError(t, err)
	credentials, err := stored.OpenCredentials()
	require.NoError(t, err)
	credentials[AccountCredentialAccessToken] = []byte(`"access-expired"`)
	credentials["expires_at"] = []byte(`"1"`)
	_, err = model.CompareAndSwapAccountCredentials(t.Context(), stored, credentials)
	require.NoError(t, err)
	clearAccountCredentialValues(credentials)

	newSite.mu.Lock()
	newSite.require2FA = true
	newSite.encryptedPassword = true
	privateKey, keyErr := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, keyErr)
	newSite.privateKey, newSite.keyID = privateKey, "kid-integration"
	newSite.accessTokens = map[string]bool{}
	newSite.sessions = map[string]string{}
	newSite.mu.Unlock()
	newStored, err := model.GetAccount(t.Context(), newAccount.Id)
	require.NoError(t, err)
	newCredentials, err := newStored.OpenCredentials()
	require.NoError(t, err)
	newCredentials[AccountCredentialAccessToken] = []byte(`"access-expired"`)
	newCredentials["expires_at"] = []byte(`"1"`)
	_, err = model.CompareAndSwapAccountCredentials(t.Context(), newStored, newCredentials)
	require.NoError(t, err)
	clearAccountCredentialValues(newCredentials)

	registered := NewChannelCheckinSiteAdapter().(*channelCheckinSiteAdapter)
	registered.client = &http.Client{Transport: &http.Transport{TLSClientConfig: newSite.server.Client().Transport.(*http.Transport).TLSClientConfig}}
	RegisterChannelCheckinExecutor(registered)
	RegisterChannelCheckinAuthorization(ChannelCheckinAuthorization{
		Target: func(ctx context.Context, target ChannelCheckinTarget) error {
			channel, err := model.GetChannelById(target.ChannelID, false)
			if err != nil || channel == nil || channel.SiteTypeValue() != target.SiteType {
				return ErrChannelCheckinAuthorizationUnavailable
			}
			return nil
		},
		Credential: func(context.Context, ChannelCheckinTarget) error { return nil },
	})
	// Check: both channels read the site status. Sub2API rotates the stored
	// refresh token; New API logs in with the encrypted password and TOTP.
	checkResult, _, err := QueueChannelCheckin(t.Context(), subChannel, string(ChannelCheckinActionCheck), 1, time.Now(), subState)
	require.NoError(t, err)
	require.NotZero(t, checkResult.PendingNextRunAt)
	_, _, err = QueueChannelCheckin(t.Context(), newChannel, string(ChannelCheckinActionCheck), 1, time.Now(), newState)
	require.NoError(t, err)
	processed, err := runDueChannelCheckinsAt(t.Context(), 10, time.Now().Add(time.Second))
	require.NoError(t, err)
	assert.Equal(t, 2, processed)

	for _, channelID := range []int{subChannel.Id, newChannel.Id} {
		state := gatewayCheckinIntegrationState(t, channelID)
		assert.Equal(t, ChannelCheckinResultEligible, state.Result, "channel %d", channelID)
		assert.Empty(t, state.PendingAction, "channel %d", channelID)
		assert.Equal(t, 0, state.RetryCount, "channel %d", channelID)
	}
	subSite.mu.Lock()
	assert.Equal(t, 1, subSite.refreshes, "sub2api renews with the stored refresh token")
	assert.Zero(t, subSite.logins, "a working refresh token must not need a password login")
	subSite.mu.Unlock()
	newSite.mu.Lock()
	assert.Equal(t, 1, newSite.logins, "newapi logs in with the stored password")
	assert.Equal(t, 1, newSite.logins2FA, "the login completes the TOTP challenge")
	assert.Zero(t, newSite.refreshes, "no session id means no New API refresh attempt")
	newSite.mu.Unlock()

	rotated, err := gatewayCheckinIntegrationAccount(t, subAccount.Id).OpenCredentials()
	require.NoError(t, err)
	assert.NotEqual(t, `"access-expired"`, string(rotated[AccountCredentialAccessToken]))
	var rotatedAccess string
	require.NoError(t, common.Unmarshal(rotated[AccountCredentialAccessToken], &rotatedAccess))
	assert.True(t, subSite.accessTokens[rotatedAccess], "the rotated access token is live on the site")
	subSite.selectedTokens["Bearer "+rotatedAccess] = true
	var rotatedRefresh string
	require.NoError(t, common.Unmarshal(rotated[AccountCredentialRefreshToken], &rotatedRefresh))
	assert.True(t, subSite.refreshTokens[rotatedRefresh], "the rotated refresh token is persisted, not the consumed one")
	clearAccountCredentialValues(rotated)
	subSite.refreshTokens = nil

	loggedIn, err := gatewayCheckinIntegrationAccount(t, newAccount.Id).OpenCredentials()
	require.NoError(t, err)
	var newAccessToken string
	require.NoError(t, common.Unmarshal(loggedIn[AccountCredentialAccessToken], &newAccessToken))
	assert.True(t, newSite.accessTokens[newAccessToken], "the login access token is persisted")
	newSite.selectedTokens["Bearer "+newAccessToken] = true
	assert.Empty(t, string(loggedIn[AccountCredentialRefreshToken]), "the password-mode import has no refresh token")
	clearAccountCredentialValues(loggedIn)

	// Check-in: one reserved POST per channel, confirmed by the read that follows.
	subSite.mu.Lock()
	subSite.refreshTokens = nil
	subSite.mu.Unlock()
	subState, newState = gatewayCheckinIntegrationState(t, subChannel.Id), gatewayCheckinIntegrationState(t, newChannel.Id)
	_, _, err = QueueChannelCheckin(t.Context(), subChannel, string(ChannelCheckinActionSubmit), 1, time.Now(), subState)
	require.NoError(t, err)
	_, _, err = QueueChannelCheckin(t.Context(), newChannel, string(ChannelCheckinActionSubmit), 1, time.Now(), newState)
	require.NoError(t, err)
	processed, err = runDueChannelCheckinsAt(t.Context(), 10, time.Now().Add(2*time.Second))
	require.NoError(t, err)
	assert.Equal(t, 2, processed)

	for _, channelID := range []int{subChannel.Id, newChannel.Id} {
		state := gatewayCheckinIntegrationState(t, channelID)
		assert.Equal(t, ChannelCheckinResultCheckedIn, state.Result, "channel %d", channelID)
		assert.Empty(t, state.PendingAction, "channel %d", channelID)
		assert.NotZero(t, state.LastConfirmedAt, "channel %d", channelID)
		assert.Greater(t, state.NextRunAt, time.Now().Unix(), "channel %d is re-armed for the next day", channelID)
	}
	subSite.mu.Lock()
	assert.Equal(t, 1, subSite.claims, "sub2api has exactly one accepted claim")
	assert.Equal(t, 1, subSite.acceptedClaims, "the claim used the rotated token")
	assert.Zero(t, subSite.claimDenied, "no claim was sent twice")
	subSite.mu.Unlock()
	newSite.mu.Lock()
	assert.Equal(t, 1, newSite.claims, "newapi has exactly one accepted claim")
	assert.Equal(t, 1, newSite.acceptedClaims, "the claim used the login token")
	assert.Zero(t, newSite.claimDenied, "no claim was sent twice")
	newSite.mu.Unlock()

	// The confirmed check-in re-armed the next slot; nothing is due now, so the
	// runner neither posts again nor re-reads the site.
	due, err := runDueChannelCheckinsAt(t.Context(), 10, time.Now().Add(3*time.Second))
	require.NoError(t, err)
	assert.Zero(t, due)
	subSite.mu.Lock()
	assert.Equal(t, 1, subSite.claims)
	subSite.mu.Unlock()
	newSite.mu.Lock()
	assert.Equal(t, 1, newSite.claims)
	newSite.mu.Unlock()

	// A second manual submission on the same day finds the site already checked
	// in: the read-only preflight stops it and the site receives no second POST.
	// The session is still live, so neither site logs in again.
	subState, newState = gatewayCheckinIntegrationState(t, subChannel.Id), gatewayCheckinIntegrationState(t, newChannel.Id)
	_, _, err = QueueChannelCheckin(t.Context(), subChannel, string(ChannelCheckinActionSubmit), 1, time.Now(), subState)
	require.NoError(t, err)
	_, _, err = QueueChannelCheckin(t.Context(), newChannel, string(ChannelCheckinActionSubmit), 1, time.Now(), newState)
	require.NoError(t, err)
	processed, err = runDueChannelCheckinsAt(t.Context(), 10, time.Now().Add(4*time.Second))
	require.NoError(t, err)
	assert.Equal(t, 2, processed)
	for _, channelID := range []int{subChannel.Id, newChannel.Id} {
		state := gatewayCheckinIntegrationState(t, channelID)
		assert.Equal(t, ChannelCheckinResultCheckedIn, state.Result, "channel %d", channelID)
		assert.Empty(t, state.PendingAction, "channel %d", channelID)
	}
	subSite.mu.Lock()
	assert.Equal(t, 1, subSite.claims, "a repeated submission does not reach the site")
	assert.Zero(t, subSite.claimDenied)
	assert.Zero(t, subSite.logins)
	subSite.mu.Unlock()
	newSite.mu.Lock()
	assert.Equal(t, 1, newSite.claims, "a repeated submission does not reach the site")
	assert.Zero(t, newSite.claimDenied)
	assert.Equal(t, 1, newSite.logins, "the live session is reused, not logged in again")
	newSite.mu.Unlock()

	// One more expiry: this time the stored Sub2API refresh token is rejected and
	// the New API session is gone, so both accounts fall back to a password
	// login (TOTP included) before reading the status.
	subSite.mu.Lock()
	subSite.accessTokens = map[string]bool{}
	subSite.refreshTokens = map[string]bool{}
	subSite.mu.Unlock()
	newSite.mu.Lock()
	newSite.accessTokens = map[string]bool{}
	newSite.sessions = map[string]string{}
	newSite.mu.Unlock()
	_, _, err = QueueChannelCheckin(t.Context(), subChannel, string(ChannelCheckinActionCheck), 1, time.Now(), subState)
	require.NoError(t, err)
	_, _, err = QueueChannelCheckin(t.Context(), newChannel, string(ChannelCheckinActionCheck), 1, time.Now(), newState)
	require.NoError(t, err)
	processed, err = runDueChannelCheckinsAt(t.Context(), 10, time.Now().Add(5*time.Second))
	require.NoError(t, err)
	assert.Equal(t, 2, processed)
	for _, channelID := range []int{subChannel.Id, newChannel.Id} {
		state := gatewayCheckinIntegrationState(t, channelID)
		assert.Equal(t, ChannelCheckinResultCheckedIn, state.Result, "channel %d", channelID)
		assert.Empty(t, state.PendingAction, "channel %d", channelID)
	}
	subSite.mu.Lock()
	assert.Equal(t, 1, subSite.logins, "sub2api logs in after the rejected refresh")
	assert.Equal(t, 1, subSite.logins2FA, "sub2api completes the TOTP challenge")
	assert.Equal(t, 2, subSite.refreshes, "the expired session was refreshed and the second refresh was rejected")
	assert.Equal(t, 1, subSite.claims, "no claim is posted by a check")
	subSite.mu.Unlock()
	newSite.mu.Lock()
	assert.Equal(t, 2, newSite.logins, "newapi logs in again with the encrypted password")
	assert.Equal(t, 2, newSite.logins2FA, "newapi completes the TOTP challenge again")
	assert.Equal(t, 1, newSite.claims, "no claim is posted by a check")
	newSite.mu.Unlock()
}
