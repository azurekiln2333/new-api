package model

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// CNB organization state lives in AccountCNB, keyed by the Account id. The
// registration verifier and the mutable workspace origin share one row-bound
// encrypted document, so a callback rechecks the verifier under the same lock as
// rotation. The keyed fingerprint column carries the lookup index.
type AccountCNBRegistration struct {
	Version       int    `json:"version"`
	Endpoint      string `json:"endpoint"`
	RegisteredAt  int64  `json:"registered_at"`
	Revision      string `json:"revision"`
	TokenVerifier string `json:"token_verifier"`
	ProbeAt       int64  `json:"probe_at"`
	ProbeClass    string `json:"probe_class"`
}

type AccountCNBRegistrationSummary struct {
	Org          string `json:"org"`
	Repo         string `json:"repo"`
	Endpoint     string `json:"endpoint"`
	RegisteredAt int64  `json:"registered_at"`
	Revision     string `json:"revision"`
	HasToken     bool   `json:"has_token"`
	Enabled      bool   `json:"enabled"`
	UpstreamMode string `json:"upstream_mode"`
	ProbeAt      int64  `json:"probe_at"`
	ProbeClass   string `json:"probe_class"`
}

type CNBRegistrationReceipt struct {
	OK           bool   `json:"ok"`
	AccountID    int    `json:"account_id"`
	Org          string `json:"org"`
	Endpoint     string `json:"endpoint"`
	RegisteredAt int64  `json:"registered_at"`
	Revision     string `json:"revision"`
}

var (
	ErrAccountCNBRegistrationInvalid = errors.New("Invalid CNB registration data")
	ErrAccountCNBTokenInvalid        = errors.New("Invalid CNB registration token")
	ErrAccountCNBQuotaUnavailable    = errors.New("CNB quota is unavailable")
	cnbWorkspacePattern              = regexp.MustCompile(`^[a-z0-9-]+-[0-9]+$`)
	cnbOrgPattern                    = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)
)

// ValidCNBWorkspaceEndpoint accepts only the exact HTTPS origin of a CNB
// workspace: no userinfo, port suffix outside the allowlist shape, path, query
// or fragment, and a bounded host label with a valid port number.
func ValidCNBWorkspaceEndpoint(endpoint string) bool {
	if len(endpoint) > 253 || !strings.HasPrefix(endpoint, "https://") {
		return false
	}
	host := strings.TrimPrefix(endpoint, "https://")
	if strings.ContainsAny(host, "/?#@\\: \t\r\n%") || !strings.HasSuffix(host, ".cnb.run") {
		return false
	}
	label := strings.TrimSuffix(host, ".cnb.run")
	if len(label) > 63 || !cnbWorkspacePattern.MatchString(label) {
		return false
	}
	separator := strings.LastIndexByte(label, '-')
	port, err := strconv.Atoi(label[separator+1:])
	return err == nil && port > 0 && port <= 65535
}

// CNBRegistrationSecretKey derives the keyed lookup key for registration token
// fingerprints. It requires a fixed configured secret and never falls back to a
// generated per-process key.
func CNBRegistrationSecretKey() ([]byte, error) {
	secret := os.Getenv("CRYPTO_SECRET")
	if secret == "" {
		secret = os.Getenv("SESSION_SECRET")
	}
	if secret == "" {
		return nil, common.ErrSecretBoxUnconfigured
	}
	sum := sha256.Sum256([]byte("new-api/cnb-registration/verifier/v1/" + secret))
	return sum[:], nil
}

func ValidCNBRegistrationToken(token string) bool {
	if len(token) < 32 || len(token) > 256 {
		return false
	}
	return cnbTokenCharacters(token)
}

// ValidStoredCNBRegistrationToken accepts the registration token shipped in an
// imported panel snapshot. The strict shape gate applies only to tokens the
// server generates and to tokens presented back over the callback.
func ValidStoredCNBRegistrationToken(token string) bool {
	if token == "" || len(token) > 256 {
		return false
	}
	return cnbTokenCharacters(token)
}

func cnbTokenCharacters(token string) bool {
	for _, character := range token {
		if character <= 32 || character >= 127 {
			return false
		}
	}
	return true
}

func cnbTokenVerifier(key []byte, token string) string {
	return common.GenerateHMACWithKey(key, "new-api/cnb-registration/token/v1/"+token)
}

func (account *Account) OpenCNBRegistration() (*AccountCNBRegistration, error) {
	return account.openCNBRegistration(DB)
}

func (account *Account) openCNBRegistration(db *gorm.DB) (*AccountCNBRegistration, error) {
	state := &AccountCNBRegistration{Version: 1, Revision: "0"}
	row, err := getAccountCNB(db, account.Id)
	if err != nil {
		return nil, err
	}
	if row.Registration == "" {
		return state, nil
	}
	plain, err := common.OpenSecret(row.Registration, "accounts/cnb_registration/"+strconv.Itoa(account.Id))
	if err != nil {
		return nil, err
	}
	defer clear(plain)
	if common.Unmarshal(plain, state) != nil || state.Version != 1 {
		return nil, common.ErrSecretBoxInvalid
	}
	if _, err := strconv.ParseUint(state.Revision, 10, 63); err != nil {
		return nil, common.ErrSecretBoxInvalid
	}
	return state, nil
}

func (state *AccountCNBRegistration) seal(id int) (string, error) {
	raw, err := common.Marshal(state)
	if err != nil {
		return "", ErrAccountStorage
	}
	defer clear(raw)
	return common.SealSecret(raw, "accounts/cnb_registration/"+strconv.Itoa(id))
}

func getAccountCNB(db *gorm.DB, accountID int) (*AccountCNB, error) {
	var row AccountCNB
	err := db.Session(&gorm.Session{Logger: logger.Discard}).Where("account_id = ?", accountID).First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return &AccountCNB{AccountID: accountID}, nil
	}
	if err != nil {
		return nil, ErrAccountStorage
	}
	return &row, nil
}

// saveAccountCNB inserts or replaces the CNB row inside the caller's
// transaction. Insert runs first so SQLite takes its write lock before any
// read; a duplicate key means the row exists and is updated under the Account
// row lock the caller already holds.
func saveAccountCNB(tx *gorm.DB, row *AccountCNB) error {
	if row.AccountID <= 0 {
		return ErrAccountStorage
	}
	if err := tx.Session(&gorm.Session{Logger: logger.Discard}).Create(row).Error; err == nil {
		return nil
	}
	result := tx.Session(&gorm.Session{Logger: logger.Discard}).Model(&AccountCNB{}).Where("account_id = ?", row.AccountID).Updates(map[string]any{
		"registration": row.Registration, "fingerprint": row.Fingerprint, "organization": row.Organization, "updated_time": row.UpdatedTime,
	})
	if result.Error != nil || result.RowsAffected != 1 {
		return ErrAccountStorage
	}
	return nil
}

// CNBOrganizationInfo reads only validated public identity fields from the
// imported document. Nested secrets remain write-only.
func (account *Account) CNBOrganizationInfo() (AccountCNBRegistrationSummary, error) {
	return account.cnbOrganizationInfo(DB)
}

// CNBOrganizationWithDB is the transaction-bound variant used while a row is
// being created or edited inside the caller's transaction.
func (account *Account) CNBOrganizationWithDB(tx *gorm.DB) (AccountCNBRegistrationSummary, error) {
	return account.cnbOrganizationInfo(tx)
}

func (account *Account) cnbOrganizationInfo(db *gorm.DB) (AccountCNBRegistrationSummary, error) {
	info := AccountCNBRegistrationSummary{Enabled: account.Status == "active" && account.Schedulable, UpstreamMode: "inherit", Revision: "0"}
	if account.Platform != "cnb" {
		return info, ErrAccountCNBRegistrationInvalid
	}
	values, err := account.OpenCredentials()
	if err != nil {
		return info, err
	}
	var extra map[string]common.RawMessage
	if common.UnmarshalJsonStr(account.Extra, &extra) != nil {
		return info, common.ErrSecretBoxInvalid
	}
	for _, source := range []map[string]common.RawMessage{extra, values} {
		if raw := source["org"]; raw != nil {
			_ = common.Unmarshal(raw, &info.Org)
		}
		if raw := source["repo"]; raw != nil {
			_ = common.Unmarshal(raw, &info.Repo)
		}
		if raw := source["endpoint"]; raw != nil {
			_ = common.Unmarshal(raw, &info.Endpoint)
		}
		if raw := source["upstreamMode"]; raw != nil {
			_ = common.Unmarshal(raw, &info.UpstreamMode)
		}
	}
	if info.Org == "" {
		info.Org, _, _ = strings.Cut(info.Repo, "/")
	}
	if info.Org == "" {
		info.Org = account.Name
	}
	if len(info.Org) > 200 || info.Org == "." || info.Org == ".." || !cnbOrgPattern.MatchString(info.Org) {
		return info, ErrAccountCNBRegistrationInvalid
	}
	if len(info.Repo) > 512 || strings.ContainsAny(info.Repo, "\x00\r\n") {
		return info, ErrAccountCNBRegistrationInvalid
	}
	if !slices.Contains([]string{"inherit", "auto", "ide", "classic"}, info.UpstreamMode) {
		return info, ErrAccountCNBRegistrationInvalid
	}
	if !ValidCNBWorkspaceEndpoint(info.Endpoint) {
		info.Endpoint = ""
	}
	state, err := account.openCNBRegistration(db)
	if err != nil {
		return info, err
	}
	if state.Endpoint != "" {
		info.Endpoint = state.Endpoint
	}
	row, err := getAccountCNB(db, account.Id)
	if err != nil {
		return info, err
	}
	info.RegisteredAt, info.Revision = state.RegisteredAt, state.Revision
	info.HasToken = row.Fingerprint != "" || state.TokenVerifier != ""
	if !info.HasToken {
		info.HasToken = cnbLegacyToken(values) != ""
	}
	info.ProbeAt, info.ProbeClass = state.ProbeAt, state.ProbeClass
	return info, nil
}

func cnbStringField(values map[string]common.RawMessage, key string) (string, bool, error) {
	raw, ok := values[key]
	if !ok {
		return "", false, nil
	}
	if common.GetJsonType(raw) != "string" {
		return "", true, ErrAccountCNBRegistrationInvalid
	}
	var value string
	if common.Unmarshal(raw, &value) != nil {
		return "", true, ErrAccountCNBRegistrationInvalid
	}
	return value, true, nil
}

func clearAccountCredentialValues(values map[string]common.RawMessage) {
	for key, value := range values {
		clear(value)
		delete(values, key)
	}
}

func cnbLegacyToken(values map[string]common.RawMessage) string {
	outer, _, _ := cnbStringField(values, "registrationToken")
	var nested map[string]common.RawMessage
	_ = common.Unmarshal(values["secrets"], &nested)
	inner, _, _ := cnbStringField(nested, "registrationToken")
	if outer != "" {
		return outer
	}
	return inner
}

// prepareCNBCredentials removes registration tokens from the stored credential
// JSON. CreateAccount moves a valid token into its row-bound verifier; account
// edits may not change it and must use the proof-bound rotation endpoint.
func prepareCNBCredentials(values map[string]common.RawMessage) (string, error) {
	outer, outerPresent, err := cnbStringField(values, "registrationToken")
	if err != nil {
		return "", err
	}
	var nested map[string]common.RawMessage
	if raw := values["secrets"]; raw != nil && common.Unmarshal(raw, &nested) != nil {
		return "", ErrAccountCNBRegistrationInvalid
	}
	inner, innerPresent, err := cnbStringField(nested, "registrationToken")
	if err != nil {
		return "", err
	}
	if outerPresent && innerPresent && outer != inner {
		return "", ErrAccountCNBRegistrationInvalid
	}
	delete(values, "registrationToken")
	if outerPresent {
		clear(values["registrationToken"])
	}
	if innerPresent {
		clear(nested["registrationToken"])
		delete(nested, "registrationToken")
		if len(nested) == 0 {
			delete(values, "secrets")
		} else {
			encoded, err := common.Marshal(nested)
			if err != nil {
				return "", ErrAccountCNBRegistrationInvalid
			}
			values["secrets"] = encoded
		}
	}
	if outer != "" {
		return outer, nil
	}
	if inner != "" {
		return inner, nil
	}
	return "", nil
}

func cnbAccountTokenMatches(account *Account, token string, key []byte) (bool, error) {
	row, err := getAccountCNB(DB, account.Id)
	if err != nil {
		return false, err
	}
	state, err := account.openCNBRegistration(DB)
	if err != nil {
		return false, err
	}
	return cnbTokenMatchesState(account, row, state, token, key)
}

// cnbAccountTokenMatchesForRow verifies against the row and state read inside
// the caller's transaction, so a rotation committed by a concurrent request is
// observed under the same lock instead of through the package connection.
func cnbAccountTokenMatchesForRow(tx *gorm.DB, account *Account, row *AccountCNB, token string, key []byte) (bool, error) {
	state, err := account.openCNBRegistration(tx)
	if err != nil {
		return false, err
	}
	return cnbTokenMatchesState(account, row, state, token, key)
}

func cnbTokenMatchesState(account *Account, row *AccountCNB, state *AccountCNBRegistration, token string, key []byte) (bool, error) {
	verifier := row.Fingerprint
	if verifier == "" {
		verifier = state.TokenVerifier
	}
	if verifier == "" {
		values, err := account.OpenCredentials()
		if err != nil {
			return false, err
		}
		legacy := cnbLegacyToken(values)
		if ValidStoredCNBRegistrationToken(legacy) {
			verifier = cnbTokenVerifier(key, legacy)
		}
	}
	if verifier == "" {
		verifier = strings.Repeat("0", 64)
	}
	return subtle.ConstantTimeCompare([]byte(verifier), []byte(cnbTokenVerifier(key, token))) == 1, nil
}

// CNBTokenCandidates resolves the organization from the presented token only.
// Indexed fingerprint lookup is exact; legacy rows without a fingerprint are
// scanned in a bounded way and every candidate is compared in constant time.
func CNBTokenCandidates(ctx context.Context, token string) ([]Account, error) {
	if !ValidCNBRegistrationToken(token) {
		return nil, ErrAccountCNBTokenInvalid
	}
	key, err := CNBRegistrationSecretKey()
	if err != nil {
		return nil, err
	}
	fingerprint := cnbTokenVerifier(key, token)
	query := DB.WithContext(ctx).Session(&gorm.Session{Logger: logger.Discard})
	var indexed []int
	if query.Model(&AccountCNB{}).Where("fingerprint = ?", fingerprint).Limit(1001).Pluck("account_id", &indexed).Error != nil || len(indexed) > 1000 {
		return nil, ErrAccountStorage
	}
	var rows []Account
	if len(indexed) > 0 {
		if query.Where("platform = ? AND id IN ?", "cnb", indexed).Find(&rows).Error != nil {
			return nil, ErrAccountStorage
		}
	}
	var legacy []Account
	var known []int
	if query.Model(&AccountCNB{}).Limit(1001).Pluck("account_id", &known).Error != nil || len(known) > 1000 {
		return nil, ErrAccountStorage
	}
	legacyQuery := query.Model(&Account{}).Where("platform = ?", "cnb")
	if len(known) > 0 {
		legacyQuery = legacyQuery.Where("id NOT IN ?", known)
	}
	if legacyQuery.Order("id").Limit(1001).Find(&legacy).Error != nil || len(legacy) > 1000 {
		return nil, ErrAccountStorage
	}
	rows = append(rows, legacy...)
	matches := make([]Account, 0, 1)
	for i := range rows {
		matched, err := cnbAccountTokenMatches(&rows[i], token, key)
		if err != nil {
			return nil, err
		}
		if matched {
			matches = append(matches, rows[i])
		}
	}
	return matches, nil
}

// MutateAccountCNB advances the organization revision and includes its audit
// obligation in the same SQL commit. Only the owning Account and its CNB row
// are locked, never channels or options. authorization == nil is the machine
// callback path (token + endpoint); otherwise it is proof-bound rotation.
func MutateAccountCNB(ctx context.Context, id int, expectedRevision, token, endpoint string, authorization *AuthFlowAuthorization, audit AuditEventDraft) (*Account, *CNBRegistrationReceipt, error) {
	if id <= 0 || audit.EventId == "" || endpoint != "" && !ValidCNBWorkspaceEndpoint(endpoint) || !ValidCNBRegistrationToken(token) {
		return nil, nil, ErrAccountCNBRegistrationInvalid
	}
	key, err := CNBRegistrationSecretKey()
	if err != nil {
		return nil, nil, err
	}
	var updated Account
	var receipt CNBRegistrationReceipt
	err = DB.WithContext(ctx).Session(&gorm.Session{Logger: logger.Discard}).Transaction(func(tx *gorm.DB) error {
		if common.UsingMainDatabase(common.DatabaseTypeSQLite) {
			if tx.Model(&Account{}).Where("id = ?", id).UpdateColumn("updated_time", gorm.Expr("updated_time")).Error != nil {
				return ErrAccountStorage
			}
		}
		if authorization != nil {
			if authorization.Scope != "admin.account.manage" || authorization.ProofID <= 0 || strings.HasPrefix(authorization.SessionID, AccessTokenSessionPrefix) {
				return ErrAccountCNBTokenInvalid
			}
			if err := ValidateAuthSessionWithTx(tx, authorization.AuthSessionIdentity); err != nil {
				return err
			}
			var actor User
			if tx.Select("id", "username", "role").First(&actor, authorization.UserID).Error != nil || actor.Role != common.RoleRootUser {
				return ErrAccountCNBTokenInvalid
			}
			audit.ActorUserId, audit.ActorUsername, audit.ActorRole = actor.Id, actor.Username, actor.Role
		}
		if err := lockForUpdate(tx).First(&updated, id).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrAccountCNBTokenInvalid
			}
			return ErrAccountStorage
		}
		if updated.Platform != "cnb" {
			return ErrAccountCNBTokenInvalid
		}
		info, err := updated.CNBOrganizationInfo()
		if err != nil {
			return err
		}
		row, err := getAccountCNB(tx, id)
		if err != nil {
			return err
		}
		state, err := updated.openCNBRegistration(tx)
		if err != nil {
			return err
		}
		if authorization == nil {
			matched, err := cnbAccountTokenMatchesForRow(tx, &updated, row, token, key)
			if err != nil {
				return err
			}
			if !matched {
				return ErrAccountCNBTokenInvalid
			}
			if !info.Enabled {
				return ErrAccountCNBTokenInvalid
			}
			if row.Organization != nil && *row.Organization != "" && *row.Organization != strings.ToLower(info.Org) {
				return ErrAccountConflict
			}
		} else if expectedRevision != state.Revision || endpoint != "" {
			return ErrAccountConflict
		}
		revision, err := strconv.ParseUint(state.Revision, 10, 63)
		if err != nil || revision == uint64(1<<63-1) {
			return ErrAccountConflict
		}
		state.Revision = strconv.FormatUint(revision+1, 10)
		now := time.Now().Unix()
		state.TokenVerifier = cnbTokenVerifier(key, token)
		row.Fingerprint = state.TokenVerifier
		if authorization == nil {
			state.Endpoint, state.RegisteredAt = endpoint, now
			state.ProbeAt, state.ProbeClass = 0, ""
		} else {
			// Rotation never changes the live endpoint or probe facts.
			state.Endpoint = info.Endpoint
		}
		values, err := updated.OpenCredentials()
		if err != nil {
			return err
		}
		legacyToken, err := prepareCNBCredentials(values)
		if err != nil {
			clearAccountCredentialValues(values)
			return ErrAccountCNBRegistrationInvalid
		}
		credentialChanges := map[string]any{}
		if legacyToken != "" && authorization == nil {
			credentialBytes, err := common.Marshal(values)
			clearAccountCredentialValues(values)
			if err != nil || len(credentialBytes) == 0 || len(credentialBytes) > 24000 {
				clear(credentialBytes)
				return ErrAccountInvalid
			}
			sealedCredentials, sealErr := common.SealSecret(credentialBytes, "accounts/credentials/"+strconv.Itoa(updated.Id))
			clear(credentialBytes)
			if sealErr != nil {
				return sealErr
			}
			updated.Credentials = sealedCredentials
			credentialChanges["credentials"] = sealedCredentials
		} else {
			clearAccountCredentialValues(values)
		}
		sealed, err := state.seal(updated.Id)
		if err != nil {
			return err
		}
		row.Registration = sealed
		row.UpdatedTime = now
		if row.Organization == nil {
			organization := strings.ToLower(info.Org)
			row.Organization = &organization
		}
		if err := saveAccountCNB(tx, row); err != nil {
			return err
		}
		credentialChanges["updated_time"] = now
		result := tx.Model(&Account{}).Where("id = ?", updated.Id).Updates(credentialChanges)
		if result.Error != nil || result.RowsAffected != 1 {
			return ErrAccountStorage
		}
		host := ""
		if origin, err := url.Parse(state.Endpoint); err == nil {
			host = origin.Hostname()
		}
		params, err := common.Marshal(map[string]any{"account_id": updated.Id, "org": info.Org, "host": host, "revision": state.Revision})
		if err != nil {
			return ErrAccountStorage
		}
		audit.ParamsJson, audit.Other = string(params), nil
		if _, err := EnqueueAuditEventTx(tx, audit, now); err != nil {
			return ErrAccountStorage
		}
		updated.UpdatedTime = now
		receipt = CNBRegistrationReceipt{OK: true, AccountID: updated.Id, Org: info.Org, Endpoint: state.Endpoint, RegisteredAt: state.RegisteredAt, Revision: state.Revision}
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	return &updated, &receipt, nil
}

func RecordAccountCNBProbe(ctx context.Context, id int, endpoint, revision, class string, at int64) error {
	if id <= 0 || at <= 0 || !slices.Contains([]string{"ok", "auth", "network", "timeout", "upstream", "response"}, class) {
		return ErrAccountCNBRegistrationInvalid
	}
	return DB.WithContext(ctx).Session(&gorm.Session{Logger: logger.Discard}).Transaction(func(tx *gorm.DB) error {
		if common.UsingMainDatabase(common.DatabaseTypeSQLite) {
			if tx.Model(&Account{}).Where("id = ?", id).UpdateColumn("updated_time", gorm.Expr("updated_time")).Error != nil {
				return ErrAccountStorage
			}
		}
		var account Account
		if err := lockForUpdate(tx).First(&account, id).Error; err != nil {
			return ErrAccountStorage
		}
		state, err := account.openCNBRegistration(tx)
		if err != nil {
			return err
		}
		if account.Platform != "cnb" || state.Endpoint != endpoint || state.Revision != revision {
			return ErrAccountConflict
		}
		row, err := getAccountCNB(tx, id)
		if err != nil {
			return err
		}
		state.ProbeAt, state.ProbeClass = at, class
		sealed, err := state.seal(account.Id)
		if err != nil {
			return err
		}
		row.Registration = sealed
		row.UpdatedTime = at
		return saveAccountCNB(tx, row)
	})
}
