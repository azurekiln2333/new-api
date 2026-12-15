package model

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"net"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

const (
	AuthFlowPurposeAccountOAuth = "account_oauth"
	AccountOAuthAwaiting        = "awaiting_authorization"
	AccountOAuthProcessing      = "processing"
	AccountOAuthSucceeded       = "succeeded"
	AccountOAuthFailed          = "failed"

	accountOAuthIntent     = "enroll"
	accountOAuthMaxPayload = 24000
)

var (
	ErrAccountOAuthInvalid   = errors.New("Account authorization flow is invalid")
	ErrAccountOAuthExpired   = errors.New("Account authorization flow has expired")
	ErrAccountOAuthForbidden = errors.New("Account authorization requires the initiating root browser session")
	ErrAccountOAuthStorage   = errors.New("Account authorization storage is unavailable")
	ErrAccountOAuthLimit     = errors.New("Too many account authorization flows")
)

// AccountOAuthPayload is private server state, encoded only inside the row-bound
// sealed AuthFlow.Payload. It is never a management API response.
type AccountOAuthPayload struct {
	Version      int                 `json:"version"`
	Identity     AuthSessionIdentity `json:"identity"`
	Method       string              `json:"method"`
	Name         string              `json:"name"`
	Notes        string              `json:"notes,omitempty"`
	State        string              `json:"state,omitempty"`
	Nonce        string              `json:"nonce,omitempty"`
	CodeVerifier string              `json:"code_verifier,omitempty"`
	ClientID     string              `json:"client_id,omitempty"`
	ClientSecret string              `json:"client_secret,omitempty"`
	Scope        string              `json:"scope,omitempty"`
	RedirectURI  string              `json:"redirect_uri,omitempty"`
	Status       string              `json:"status"`
	ClaimID      string              `json:"claim_id,omitempty"`
	ClaimedAt    int64               `json:"claimed_at,omitempty"`
	AccountID    int                 `json:"account_id,omitempty"`
	FailureCode  string              `json:"failure_code,omitempty"`
}

type AccountOAuthFlow struct {
	Row     AuthFlow            `json:"-"`
	Payload AccountOAuthPayload `json:"-"`
}

// AccountOAuthAudit contains request metadata only, never a raw URL or body.
// Actor and lifecycle parameters are reconstructed by the model.
type AccountOAuthAudit struct {
	RequestID string
	IP        string
	UserAgent string
	Route     string
}

// ValidateAccountOAuthIdentity checks authoritative root role and the exact live
// browser session without renewing or changing authentication state.
func ValidateAccountOAuthIdentity(ctx context.Context, identity AuthSessionIdentity) error {
	if !validAccountOAuthIdentity(identity) {
		return ErrAccountOAuthForbidden
	}
	if DB == nil {
		return ErrAccountOAuthStorage
	}
	err := DB.WithContext(ctx).Session(&gorm.Session{Logger: logger.Discard}).Transaction(func(tx *gorm.DB) error {
		_, err := lockAccountOAuthIdentity(tx, identity)
		return err
	})
	return accountOAuthError(err)
}

func CreateAccountOAuthFlow(ctx context.Context, identity AuthSessionIdentity, provider string, payload AccountOAuthPayload, expiresAt time.Time, audit AccountOAuthAudit) (string, *AccountOAuthFlow, error) {
	if !validAccountOAuthIdentity(identity) {
		return "", nil, ErrAccountOAuthForbidden
	}
	now := time.Now().UTC()
	if expiresAt.IsZero() {
		expiresAt = now.Add(10 * time.Minute)
	}
	if !expiresAt.After(now) || expiresAt.After(now.Add(15*time.Minute)) {
		return "", nil, ErrAccountOAuthInvalid
	}
	if payload.Name == "" {
		payload.Name = provider
	}
	flow := &AccountOAuthFlow{
		Row: AuthFlow{Purpose: AuthFlowPurposeAccountOAuth, Provider: provider, Intent: accountOAuthIntent,
			UserId: identity.UserID, SessionId: identity.SessionID, ExpiresAt: expiresAt},
		Payload: payload,
	}
	if err := flow.validatePayload(identity); err != nil {
		return "", nil, err
	}
	// Reserve space for dispatch ownership before inserting even an empty row;
	// an accepted draft must still fit after the irreversible claim is recorded.
	processing := flow.Payload
	processing.Status = AccountOAuthProcessing
	processing.ClaimID = strings.Repeat("A", 43)
	processing.ClaimedAt = now.Unix()
	raw, err := common.Marshal(processing)
	if err != nil || len(raw) > accountOAuthMaxPayload {
		clear(raw)
		return "", nil, ErrAccountOAuthInvalid
	}
	clear(raw)
	if _, err := common.SealSecret(nil, "auth_flows/account_oauth/configuration-check"); err != nil {
		return "", nil, accountOAuthError(err)
	}
	if DB == nil {
		return "", nil, ErrAccountOAuthStorage
	}

	var token string
	err = DB.WithContext(ctx).Session(&gorm.Session{Logger: logger.Discard}).Transaction(func(tx *gorm.DB) error {
		actor, err := lockAccountOAuthIdentity(tx, identity)
		if err != nil {
			return err
		}
		// The locked owner serializes starts, including starts on different nodes.
		// Count all unexpired rows: an abandoned processing intent cannot evade
		// the bound, and terminal reads never extend the original deadline.
		var active int64
		if tx.Model(&AuthFlow{}).Where("purpose = ? AND intent = ? AND user_id = ? AND session_id = ? AND expires_at > ?",
			AuthFlowPurposeAccountOAuth, accountOAuthIntent, identity.UserID, identity.SessionID, time.Now()).Count(&active).Error != nil {
			return ErrAccountOAuthStorage
		}
		if active >= 3 {
			return ErrAccountOAuthLimit
		}
		createdToken, row, err := createAuthFlowWithTx(tx, AuthFlowCreate{
			Purpose: AuthFlowPurposeAccountOAuth, Provider: provider, Intent: accountOAuthIntent,
			UserId: identity.UserID, SessionId: identity.SessionID, ExpiresAt: expiresAt,
		})
		if err != nil {
			return ErrAccountOAuthStorage
		}
		flow.Row = *row
		if err := flow.storePayload(tx); err != nil {
			return err
		}
		if err := enqueueAccountOAuthAudit(tx, actor, flow, audit); err != nil {
			return err
		}
		if !expiresAt.After(time.Now()) {
			return ErrAccountOAuthExpired
		}
		token = createdToken
		return nil
	})
	if err != nil {
		// A lost commit acknowledgement never delivers a usable handle.
		return "", nil, accountOAuthError(err)
	}
	return token, flow, nil
}

// GetAccountOAuthFlow deliberately reads consumed rows: consumption fences the
// external exchange, while terminal results remain readable until absolute expiry.
func GetAccountOAuthFlow(ctx context.Context, identity AuthSessionIdentity, token string) (*AccountOAuthFlow, error) {
	if !validAccountOAuthIdentity(identity) {
		return nil, ErrAccountOAuthForbidden
	}
	if !validAccountOAuthToken(token) {
		return nil, ErrAccountOAuthInvalid
	}
	if DB == nil {
		return nil, ErrAccountOAuthStorage
	}
	var flow *AccountOAuthFlow
	expired := false
	err := DB.WithContext(ctx).Session(&gorm.Session{Logger: logger.Discard}).Transaction(func(tx *gorm.DB) error {
		var err error
		flow, err = lockAccountOAuthFlow(tx, identity, token)
		if err != nil {
			return err
		}
		if _, err := lockAccountOAuthIdentity(tx, identity); err != nil {
			return err
		}
		if !flow.Row.ExpiresAt.After(time.Now()) {
			expired = true
			// Best-effort destructive cleanup; no decryption of expired state.
			return tx.Model(&AuthFlow{}).Where("id = ?", flow.Row.Id).UpdateColumn("payload", "").Error
		}
		return flow.openPayload(identity)
	})
	if expired {
		return nil, ErrAccountOAuthExpired
	}
	if err != nil {
		return nil, accountOAuthError(err)
	}
	return flow, nil
}

// ClaimAccountOAuthFlow commits dispatch intent before any upstream I/O. Only a
// successfully acknowledged winner may dispatch; a failed transaction or lost
// acknowledgement returns no flow and no dispatch authority.
func ClaimAccountOAuthFlow(ctx context.Context, identity AuthSessionIdentity, token string, expected *AccountOAuthFlow, audit AccountOAuthAudit) (*AccountOAuthFlow, bool, error) {
	if !validAccountOAuthIdentity(identity) {
		return nil, false, ErrAccountOAuthForbidden
	}
	if !validAccountOAuthToken(token) || expected == nil || expected.Row.Id <= 0 ||
		expected.Payload.Identity != identity || expected.Payload.Method == "" {
		return nil, false, ErrAccountOAuthInvalid
	}
	if DB == nil {
		return nil, false, ErrAccountOAuthStorage
	}
	var flow *AccountOAuthFlow
	claimed, expired := false, false
	err := DB.WithContext(ctx).Session(&gorm.Session{Logger: logger.Discard}).Transaction(func(tx *gorm.DB) error {
		now := time.Now().UTC().Truncate(time.Millisecond)
		// First statement is a conditional write, not a deferred SQLite read
		// upgrade. No ciphertext is compared under a database text collation.
		result := tx.Model(&AuthFlow{}).Where("id = ? AND token_hash = ? AND purpose = ? AND intent = ? AND user_id = ? AND session_id = ? AND consumed_at IS NULL AND expires_at > ?",
			expected.Row.Id, authFlowTokenHash(token), AuthFlowPurposeAccountOAuth, accountOAuthIntent, identity.UserID, identity.SessionID, now).
			UpdateColumn("consumed_at", now)
		if result.Error != nil {
			return ErrAccountOAuthStorage
		}
		claimed = result.RowsAffected == 1
		var err error
		flow, err = lockAccountOAuthFlow(tx, identity, token)
		if err != nil {
			return err
		}
		actor, err := lockAccountOAuthIdentity(tx, identity)
		if err != nil {
			return err
		}
		if !flow.Row.ExpiresAt.After(time.Now()) {
			expired = true
			return tx.Model(&AuthFlow{}).Where("id = ?", flow.Row.Id).UpdateColumn("payload", "").Error
		}
		// The newly written consumed_at belongs to this transaction. Validate
		// the sealed *pre-claim* awaiting state before advancing its payload.
		consumedAt := flow.Row.ConsumedAt
		if claimed {
			flow.Row.ConsumedAt = nil
		}
		err = flow.openPayload(identity)
		flow.Row.ConsumedAt = consumedAt
		if err != nil {
			return err
		}
		if flow.Row.Id != expected.Row.Id || flow.Row.Provider != expected.Row.Provider || flow.Payload.Method != expected.Payload.Method ||
			claimed && flow.Row.Payload != expected.Row.Payload {
			// Exact envelope bytes are compared in Go, never by MySQL TEXT
			// equality. Only the prevalidated awaiting snapshot can be claimed.
			return ErrAccountOAuthInvalid
		}
		if flow.Payload.Status == AccountOAuthSucceeded || flow.Payload.Status == AccountOAuthFailed {
			// Terminal state has already discarded state/verifier/claim secrets.
			if claimed {
				return ErrAccountOAuthInvalid
			}
			return nil
		}
		if subtle.ConstantTimeCompare([]byte(flow.Payload.State), []byte(expected.Payload.State)) != 1 {
			return ErrAccountOAuthInvalid
		}
		if !claimed {
			if flow.Payload.Status != AccountOAuthProcessing {
				return ErrAccountOAuthInvalid
			}
			return nil
		}
		if flow.Payload.Status != AccountOAuthAwaiting || consumedAt == nil {
			return ErrAccountOAuthInvalid
		}
		random := make([]byte, 32)
		if _, err := rand.Read(random); err != nil {
			return ErrAccountOAuthStorage
		}
		flow.Payload.ClaimID = base64.RawURLEncoding.EncodeToString(random)
		clear(random)
		flow.Payload.ClaimedAt = now.Unix()
		flow.Payload.Status = AccountOAuthProcessing
		if err := flow.storePayload(tx); err != nil {
			return err
		}
		if err := enqueueAccountOAuthAudit(tx, actor, flow, audit); err != nil {
			return err
		}
		if !flow.Row.ExpiresAt.After(time.Now()) {
			return ErrAccountOAuthExpired
		}
		return nil
	})
	if expired {
		return nil, false, ErrAccountOAuthExpired
	}
	if err != nil {
		return nil, false, accountOAuthError(err)
	}
	if !claimed {
		return flow.publicState(), false, nil
	}
	return flow, true, nil
}

// FinishAccountOAuthFlow creates one new Account through the shared
// transaction-aware store. Account, flow result and audit commit together.
func FinishAccountOAuthFlow(ctx context.Context, identity AuthSessionIdentity, token, claimID string, credentials map[string]common.RawMessage, audit AccountOAuthAudit) (*AccountOAuthFlow, error) {
	if !validAccountOAuthIdentity(identity) {
		return nil, ErrAccountOAuthForbidden
	}
	if !validAccountOAuthToken(token) {
		return nil, ErrAccountOAuthInvalid
	}
	if DB == nil {
		return nil, ErrAccountOAuthStorage
	}
	var flow *AccountOAuthFlow
	expired := false
	err := DB.WithContext(ctx).Session(&gorm.Session{Logger: logger.Discard}).Transaction(func(tx *gorm.DB) error {
		var err error
		flow, err = lockAccountOAuthFlow(tx, identity, token)
		if err != nil {
			return err
		}
		actor, err := lockAccountOAuthIdentity(tx, identity)
		if err != nil {
			return err
		}
		if !flow.Row.ExpiresAt.After(time.Now()) {
			expired = true
			return tx.Model(&AuthFlow{}).Where("id = ?", flow.Row.Id).UpdateColumn("payload", "").Error
		}
		if err := flow.openPayload(identity); err != nil {
			return err
		}
		if flow.Payload.Status == AccountOAuthSucceeded {
			return nil
		}
		if flow.Payload.Status != AccountOAuthProcessing || !validAccountOAuthToken(claimID) ||
			subtle.ConstantTimeCompare([]byte(flow.Payload.ClaimID), []byte(claimID)) != 1 || len(credentials) == 0 {
			return ErrAccountOAuthInvalid
		}
		draft, err := flow.accountDraft()
		if err != nil {
			return err
		}
		account, err := CreateAccount(ctx, AccountInput{
			Name: &draft.Name, Notes: &draft.Notes, Platform: &draft.Platform, Type: &draft.Type,
			Credentials: credentials,
		}, tx)
		if err != nil || account == nil || account.Id <= 0 {
			return ErrAccountOAuthStorage
		}
		flow.Payload.Status = AccountOAuthSucceeded
		flow.Payload.AccountID = account.Id
		flow.Payload.clearExchangeSecrets()
		if err := flow.storePayload(tx); err != nil {
			return err
		}
		if err := enqueueAccountOAuthAudit(tx, actor, flow, audit); err != nil {
			return err
		}
		if !flow.Row.ExpiresAt.After(time.Now()) {
			return ErrAccountOAuthExpired
		}
		return nil
	})
	if expired {
		return nil, ErrAccountOAuthExpired
	}
	if err != nil {
		return nil, accountOAuthError(err)
	}
	return flow.publicState(), nil
}

// FailAccountOAuthFlow is destruction-only. Logout, role changes and expiry must
// not prevent the exact initiating identity and dispatch owner from purging its
// secrets. A late worker can never overwrite a committed terminal outcome.
func FailAccountOAuthFlow(ctx context.Context, identity AuthSessionIdentity, token, claimID, failureCode string, audit AccountOAuthAudit) (*AccountOAuthFlow, error) {
	if !validAccountOAuthIdentity(identity) {
		return nil, ErrAccountOAuthForbidden
	}
	if !validAccountOAuthToken(token) || !validAccountOAuthToken(claimID) || !validAccountOAuthFailure(failureCode) {
		return nil, ErrAccountOAuthInvalid
	}
	if DB == nil {
		return nil, ErrAccountOAuthStorage
	}
	var flow *AccountOAuthFlow
	err := DB.WithContext(ctx).Session(&gorm.Session{Logger: logger.Discard}).Transaction(func(tx *gorm.DB) error {
		var err error
		flow, err = lockAccountOAuthFlow(tx, identity, token)
		if err != nil {
			return err
		}
		if err := flow.openPayload(identity); err != nil {
			return err
		}
		if flow.Payload.Status == AccountOAuthSucceeded || flow.Payload.Status == AccountOAuthFailed {
			// No mutation, no private exchange material and no duplicate audit.
			return nil
		}
		if flow.Payload.Status != AccountOAuthProcessing ||
			subtle.ConstantTimeCompare([]byte(flow.Payload.ClaimID), []byte(claimID)) != 1 {
			return ErrAccountOAuthInvalid
		}
		// The sealed identity was verified as root at start and dispatch. Load
		// only the current username, including after soft deletion, for audit;
		// do not require a live role/session for this destructive transition.
		actor := User{Id: identity.UserID, Role: common.RoleRootUser}
		if err := tx.Unscoped().Select("id", "username").Where("id = ?", identity.UserID).First(&actor).Error; err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrAccountOAuthStorage
		}
		flow.Payload.Status = AccountOAuthFailed
		flow.Payload.FailureCode = failureCode
		flow.Payload.clearExchangeSecrets()
		if err := flow.storePayload(tx); err != nil {
			return err
		}
		return enqueueAccountOAuthAudit(tx, &actor, flow, audit)
	})
	if err != nil {
		return nil, accountOAuthError(err)
	}
	return flow.publicState(), nil
}

// DeleteExpiredAccountOAuthSecrets scrubs ciphertext independently of generic
// auth-flow tombstone retention. The existing cleanup owner schedules this call.
func DeleteExpiredAccountOAuthSecrets(ctx context.Context, now time.Time) error {
	if now.IsZero() {
		return ErrAccountOAuthInvalid
	}
	if DB == nil {
		return ErrAccountOAuthStorage
	}
	return accountOAuthError(DB.WithContext(ctx).Session(&gorm.Session{Logger: logger.Discard}).Model(&AuthFlow{}).
		Where("purpose = ? AND expires_at <= ? AND payload <> ?", AuthFlowPurposeAccountOAuth, now, "").
		UpdateColumn("payload", "").Error)
}

func validAccountOAuthIdentity(identity AuthSessionIdentity) bool {
	return identity.UserID > 0 && identity.UserAuthVersion > 0 && identity.SessionVersion > 0 &&
		identity.SessionID != "" && len(identity.SessionID) <= 64 && utf8.ValidString(identity.SessionID) &&
		!strings.ContainsRune(identity.SessionID, '\x00') && !strings.HasPrefix(identity.SessionID, AccessTokenSessionPrefix)
}

func validAccountOAuthToken(token string) bool {
	if len(token) != 43 || strings.ContainsAny(token, "\r\n") {
		return false
	}
	raw, err := base64.RawURLEncoding.Strict().DecodeString(token)
	defer clear(raw)
	return err == nil && len(raw) == 32
}

func validAccountOAuthFailure(code string) bool {
	switch code {
	case "ACCOUNT_OAUTH_PROVIDER_FAILED", "ACCOUNT_OAUTH_OUTCOME_UNKNOWN", "ACCOUNT_OAUTH_STORAGE_FAILED", "ACCOUNT_OAUTH_SESSION_CHANGED":
		return true
	default:
		return false
	}
}

func lockAccountOAuthIdentity(tx *gorm.DB, identity AuthSessionIdentity) (*User, error) {
	if !validAccountOAuthIdentity(identity) {
		return nil, ErrAccountOAuthForbidden
	}
	if common.UsingMainDatabase(common.DatabaseTypeSQLite) {
		if tx.Model(&User{}).Where("id = ?", identity.UserID).UpdateColumn("auth_version", gorm.Expr("auth_version")).Error != nil {
			return nil, ErrAccountOAuthStorage
		}
	}
	if err := ValidateAuthSessionWithTx(tx, identity); err != nil {
		if errors.Is(err, ErrUserSessionInactive) || errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrAccountOAuthForbidden
		}
		return nil, ErrAccountOAuthStorage
	}
	var actor User
	if err := lockForUpdate(tx).Select("id", "username", "role", "status", "auth_version").First(&actor, identity.UserID).Error; err != nil {
		return nil, ErrAccountOAuthStorage
	}
	if actor.Role != common.RoleRootUser || actor.Status != common.UserStatusEnabled || actor.AuthVersion != identity.UserAuthVersion {
		return nil, ErrAccountOAuthForbidden
	}
	// ValidateAuthSessionWithTx holds the session lock. Verify SID bytes as well:
	// a MySQL case-insensitive lookup must not accept a different browser SID.
	var session UserSession
	if tx.Select("sid").Where("sid = ? AND user_id = ?", identity.SessionID, identity.UserID).First(&session).Error != nil {
		return nil, ErrAccountOAuthStorage
	}
	if session.SID != identity.SessionID {
		return nil, ErrAccountOAuthForbidden
	}
	return &actor, nil
}

// Existing-flow operations consistently lock flow before live owner on engines
// with row locks. SQLite reserves its writer before *any* read. Create only
// counts flows after locking the owner and never takes a conflicting flow lock.
func lockAccountOAuthFlow(tx *gorm.DB, identity AuthSessionIdentity, token string) (*AccountOAuthFlow, error) {
	if common.UsingMainDatabase(common.DatabaseTypeSQLite) {
		if tx.Model(&User{}).Where("id = ?", identity.UserID).UpdateColumn("auth_version", gorm.Expr("auth_version")).Error != nil {
			return nil, ErrAccountOAuthStorage
		}
	}
	flow := &AccountOAuthFlow{}
	hash := authFlowTokenHash(token)
	if err := lockForUpdate(tx).Where("token_hash = ? AND purpose = ? AND intent = ? AND user_id = ? AND session_id = ?",
		hash, AuthFlowPurposeAccountOAuth, accountOAuthIntent, identity.UserID, identity.SessionID).First(&flow.Row).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrAccountOAuthInvalid
		}
		return nil, ErrAccountOAuthStorage
	}
	if flow.Row.Id <= 0 || flow.Row.TokenHash != hash || flow.Row.Purpose != AuthFlowPurposeAccountOAuth || flow.Row.Intent != accountOAuthIntent ||
		flow.Row.UserId != identity.UserID || flow.Row.SessionId != identity.SessionID {
		return nil, ErrAccountOAuthInvalid
	}
	return flow, nil
}

func (flow *AccountOAuthFlow) openPayload(identity AuthSessionIdentity) error {
	if flow.Row.Payload == "" || len(flow.Row.Payload) > 33000 {
		return ErrAccountOAuthInvalid
	}
	raw, err := common.OpenSecret(flow.Row.Payload, "auth_flows/account_oauth/"+strconv.FormatInt(flow.Row.Id, 10))
	if err != nil {
		return accountOAuthError(err)
	}
	defer clear(raw)
	if len(raw) > accountOAuthMaxPayload || common.Unmarshal(raw, &flow.Payload) != nil {
		return ErrAccountOAuthInvalid
	}
	return flow.validatePayload(identity)
}

func (flow *AccountOAuthFlow) validatePayload(identity AuthSessionIdentity) error {
	payload := &flow.Payload
	if payload.Version != 1 || payload.Identity != identity || !validAccountOAuthIdentity(identity) || flow.Row.ExpiresAt.IsZero() {
		return ErrAccountOAuthInvalid
	}
	if _, err := flow.accountDraft(); err != nil {
		return err
	}
	for _, value := range []string{payload.State, payload.Nonce, payload.ClientID, payload.ClientSecret, payload.Scope, payload.RedirectURI} {
		if !utf8.ValidString(value) || strings.ContainsRune(value, '\x00') {
			return ErrAccountOAuthInvalid
		}
	}
	if len(payload.ClientSecret) > 4096 || strings.TrimSpace(payload.ClientSecret) != payload.ClientSecret ||
		strings.IndexFunc(payload.ClientSecret, unicode.IsControl) >= 0 || len(payload.Scope) > 2048 {
		return ErrAccountOAuthInvalid
	}
	if payload.Scope != "" {
		// RFC 6749 scope tokens are visible ASCII except quote and backslash,
		// separated by a single space. The service pins the exact profile set.
		for token := range strings.SplitSeq(payload.Scope, " ") {
			if token == "" {
				return ErrAccountOAuthInvalid
			}
			for _, char := range token {
				if char < 0x21 || char > 0x7e || char == '"' || char == '\\' {
					return ErrAccountOAuthInvalid
				}
			}
		}
	}
	switch payload.Status {
	case AccountOAuthAwaiting, AccountOAuthProcessing:
		if len(payload.State) < 32 || len(payload.State) > 512 || len(payload.Nonce) > 512 ||
			(flow.Row.Provider == "openai" || flow.Row.Provider == "gemini") && len(payload.Nonce) < 32 || len(payload.CodeVerifier) < 43 || len(payload.CodeVerifier) > 128 ||
			payload.ClientID == "" || len(payload.ClientID) > 256 || payload.RedirectURI == "" || len(payload.RedirectURI) > 2048 ||
			flow.Row.Provider == "gemini" && (payload.ClientSecret == "" || payload.Scope == "") ||
			payload.AccountID != 0 || payload.FailureCode != "" {
			return ErrAccountOAuthInvalid
		}
		for _, char := range payload.CodeVerifier {
			if !(char >= 'a' && char <= 'z' || char >= 'A' && char <= 'Z' || char >= '0' && char <= '9' || strings.ContainsRune("-._~", char)) {
				return ErrAccountOAuthInvalid
			}
		}
		if payload.Status == AccountOAuthAwaiting {
			if flow.Row.ConsumedAt != nil || payload.ClaimID != "" || payload.ClaimedAt != 0 {
				return ErrAccountOAuthInvalid
			}
		} else if flow.Row.ConsumedAt == nil || flow.Row.ConsumedAt.IsZero() || !validAccountOAuthToken(payload.ClaimID) ||
			payload.ClaimedAt <= 0 || payload.ClaimedAt > flow.Row.ExpiresAt.Unix() {
			return ErrAccountOAuthInvalid
		}
	case AccountOAuthSucceeded, AccountOAuthFailed:
		if flow.Row.ConsumedAt == nil || flow.Row.ConsumedAt.IsZero() || payload.State != "" || payload.Nonce != "" || payload.CodeVerifier != "" ||
			payload.ClientID != "" || payload.ClientSecret != "" || payload.Scope != "" || payload.RedirectURI != "" || payload.Notes != "" || payload.ClaimID != "" || payload.ClaimedAt != 0 {
			return ErrAccountOAuthInvalid
		}
		if payload.Status == AccountOAuthSucceeded && (payload.AccountID <= 0 || payload.FailureCode != "") ||
			payload.Status == AccountOAuthFailed && (payload.AccountID != 0 || !validAccountOAuthFailure(payload.FailureCode)) {
			return ErrAccountOAuthInvalid
		}
	default:
		return ErrAccountOAuthInvalid
	}
	return nil
}

func (flow *AccountOAuthFlow) storePayload(tx *gorm.DB) error {
	if flow.Row.Id <= 0 {
		return ErrAccountOAuthStorage
	}
	if err := flow.validatePayload(flow.Payload.Identity); err != nil {
		return err
	}
	raw, err := common.Marshal(flow.Payload)
	defer clear(raw)
	if err != nil || len(raw) > accountOAuthMaxPayload {
		return ErrAccountOAuthInvalid
	}
	sealed, err := common.SealSecret(raw, "auth_flows/account_oauth/"+strconv.FormatInt(flow.Row.Id, 10))
	if err != nil {
		return accountOAuthError(err)
	}
	result := tx.Model(&AuthFlow{}).Where("id = ?", flow.Row.Id).UpdateColumn("payload", sealed)
	if result.Error != nil || result.RowsAffected != 1 {
		return ErrAccountOAuthStorage
	}
	flow.Row.Payload = sealed
	return nil
}

func (flow *AccountOAuthFlow) accountDraft() (*Account, error) {
	accountType := "oauth"
	switch {
	case flow.Row.Provider == "anthropic" && flow.Payload.Method == "setup-token":
		accountType = "setup-token"
	case (flow.Row.Provider == "anthropic" || flow.Row.Provider == "openai") && flow.Payload.Method == "pkce":
	case flow.Row.Provider == "gemini" && (flow.Payload.Method == "code_assist" || flow.Payload.Method == "google_one" || flow.Payload.Method == "ai_studio"):
	default:
		return nil, ErrAccountOAuthInvalid
	}
	account := &Account{Concurrency: 3, Priority: 50, RateMultiplier: 1, Status: "active", Schedulable: true, AutoPauseOnExpired: true, Extra: "{}"}
	if account.applyInput(AccountInput{Name: &flow.Payload.Name, Notes: &flow.Payload.Notes, Platform: &flow.Row.Provider, Type: &accountType}) != nil {
		return nil, ErrAccountOAuthInvalid
	}
	return account, nil
}

func (payload *AccountOAuthPayload) clearExchangeSecrets() {
	payload.Notes, payload.State, payload.Nonce, payload.CodeVerifier = "", "", "", ""
	payload.ClientID, payload.RedirectURI, payload.ClaimID = "", "", ""
	payload.ClientSecret, payload.Scope = "", ""
	payload.ClaimedAt = 0
}

func (flow *AccountOAuthFlow) publicState() *AccountOAuthFlow {
	return &AccountOAuthFlow{
		Row: AuthFlow{Id: flow.Row.Id, Purpose: flow.Row.Purpose, Provider: flow.Row.Provider, Intent: flow.Row.Intent,
			CreatedAt: flow.Row.CreatedAt, ExpiresAt: flow.Row.ExpiresAt, ConsumedAt: flow.Row.ConsumedAt},
		Payload: AccountOAuthPayload{Version: flow.Payload.Version, Method: flow.Payload.Method, Name: flow.Payload.Name,
			Status: flow.Payload.Status, AccountID: flow.Payload.AccountID, FailureCode: flow.Payload.FailureCode},
	}
}

func enqueueAccountOAuthAudit(tx *gorm.DB, actor *User, flow *AccountOAuthFlow, audit AccountOAuthAudit) error {
	var action, content, category, route string
	status, success := 200, true
	switch flow.Payload.Status {
	case AccountOAuthAwaiting:
		action, content, category, route = "account.oauth.start", "Started account authorization", "authorization_started", "/api/account/oauth/start"
	case AccountOAuthProcessing:
		action, content, category, route = "account.oauth.claim", "Claimed account authorization exchange", "exchange_intent", "/api/account/oauth/complete"
	case AccountOAuthSucceeded:
		action, content, category, route = "account.oauth.succeeded", "Created account from authorization", "account_created", "/api/account/oauth/complete"
	case AccountOAuthFailed:
		action, content, category, route = "account.oauth.failed", "Account authorization failed", flow.Payload.FailureCode, "/api/account/oauth/complete"
		status, success = 502, false
		if category == "ACCOUNT_OAUTH_STORAGE_FAILED" {
			status = 500
		} else if category == "ACCOUNT_OAUTH_SESSION_CHANGED" {
			status = 403
		}
	default:
		return ErrAccountOAuthInvalid
	}
	params, err := common.Marshal(map[string]any{
		"provider": flow.Row.Provider, "method": flow.Payload.Method, "flow_row_id": flow.Row.Id,
		"account_id": flow.Payload.AccountID, "category": category,
	})
	if err != nil {
		return ErrAccountOAuthStorage
	}
	if audit.Route == "/api/account/oauth/start" || audit.Route == "/api/account/oauth/poll" || audit.Route == "/api/account/oauth/complete" {
		route = audit.Route
	}
	requestID := audit.RequestID
	if requestID == "" || len(requestID) > 64 || strings.IndexFunc(requestID, func(char rune) bool {
		return !(char >= 'a' && char <= 'z' || char >= 'A' && char <= 'Z' || char >= '0' && char <= '9' || char == '-' || char == '_')
	}) >= 0 {
		requestID = common.NewRequestId()
	}
	ip := ""
	if parsed := net.ParseIP(audit.IP); parsed != nil {
		ip = parsed.String()
	}
	userAgent := strings.Map(func(char rune) rune {
		if unicode.IsControl(char) || char == utf8.RuneError {
			return -1
		}
		return char
	}, audit.UserAgent)
	_, err = EnqueueAuditEventTx(tx, AuditEventDraft{
		EventId: common.NewRequestId(), Category: AuditCategorySecurity, Action: action,
		ActorUserId: actor.Id, ActorUsername: actor.Username, ActorRole: common.RoleRootUser, AuthMethod: "session",
		Ip: ip, UserAgent: userAgent, Method: "POST", Route: route, Status: status, Success: success,
		RequestId: requestID, Content: content, ParamsJson: string(params),
	})
	if err != nil {
		return ErrAccountOAuthStorage
	}
	return nil
}

// Never pass driver errors (including commit errors) or their bound secret
// values across this model boundary.
func accountOAuthError(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, ErrAccountOAuthInvalid):
		return ErrAccountOAuthInvalid
	case errors.Is(err, ErrAccountOAuthExpired):
		return ErrAccountOAuthExpired
	case errors.Is(err, ErrAccountOAuthForbidden):
		return ErrAccountOAuthForbidden
	case errors.Is(err, ErrAccountOAuthLimit):
		return ErrAccountOAuthLimit
	case errors.Is(err, common.ErrSecretBoxUnconfigured):
		return common.ErrSecretBoxUnconfigured
	default:
		return ErrAccountOAuthStorage
	}
}
