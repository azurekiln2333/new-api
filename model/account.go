// Account field semantics adapted from github.com/Wei-Shaw/sub2api.
// Copyright (c) 2026 Wesley Liddick
// SPDX-License-Identifier: LGPL-3.0-or-later
package model

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"maps"
	"math"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/logger"
)

var (
	ErrAccountInvalid  = errors.New("Invalid account data")
	ErrAccountStorage  = errors.New("Account storage is unavailable")
	ErrAccountConflict = errors.New("Account changed; reload and try again")
)

const MaxAccountWeight uint = 1_000_000

// Account is an upstream credential store. It is independent of Channel and
// relay scheduling. Secret columns are never serialized into management JSON.
type Account struct {
	Id                      int            `gorm:"primaryKey" json:"id"`
	Name                    string         `gorm:"type:varchar(100);not null;index" json:"name"`
	Notes                   string         `gorm:"type:text" json:"notes"`
	Platform                string         `gorm:"type:varchar(50);not null;index;index:idx_account_platform_priority,priority:1" json:"platform"`
	Type                    string         `gorm:"type:varchar(20);not null;index" json:"type"`
	Credentials             string         `gorm:"type:text" json:"-"`
	Extra                   string         `gorm:"type:text" json:"-"`
	ImportData              string         `gorm:"type:text" json:"-"`
	Pinned                  bool           `gorm:"index" json:"pinned"`
	Hidden                  bool           `gorm:"index" json:"hidden"`
	GroupName               string         `gorm:"type:varchar(100);index" json:"group_name"`
	Tags                    string         `gorm:"column:tags;type:text" json:"-"`
	ProxyId                 *int           `gorm:"index" json:"proxy_id"`
	Concurrency             int            `json:"concurrency"`
	Priority                int            `gorm:"index;index:idx_account_platform_priority,priority:2;index:idx_account_priority_status,priority:1" json:"priority"`
	RateMultiplier          float64        `json:"rate_multiplier"`
	Status                  string         `gorm:"type:varchar(20);index;index:idx_account_priority_status,priority:2" json:"status"`
	ErrorMessage            string         `gorm:"type:text" json:"error_message"`
	Schedulable             bool           `gorm:"index" json:"schedulable"`
	ExpiresAt               int64          `json:"expires_at"`
	LastUsedAt              int64          `gorm:"index" json:"last_used_at"`
	RateLimitedAt           int64          `gorm:"index" json:"rate_limited_at"`
	RateLimitResetAt        int64          `gorm:"index" json:"rate_limit_reset_at"`
	OverloadUntil           int64          `gorm:"index" json:"overload_until"`
	TempUnschedulableUntil  int64          `json:"temp_unschedulable_until"`
	TempUnschedulableReason string         `gorm:"type:varchar(255)" json:"temp_unschedulable_reason"`
	AutoPauseOnExpired      bool           `json:"auto_pause_on_expired"`
	QuotaPaused             bool           `gorm:"index" json:"quota_paused"`
	QuotaPolicyRevision     int64          `json:"-"`
	Weight                  uint           `json:"weight"`
	UsageSnapshot           string         `gorm:"type:text" json:"-"`
	UsageFetchedAt          int64          `json:"usage_fetched_at"`
	CreatedTime             int64          `json:"created_time"`
	UpdatedTime             int64          `json:"updated_time"`
	DeletedAt               gorm.DeletedAt `gorm:"index" json:"-"`
}

// AccountCNB keeps the registration verifier index on its own table. Adding a
// unique/plain index to accounts requires ALTER TABLE DDL, which SQLite rejects
// on an existing table created by a released version. This table is created
// independently, so fresh and upgraded databases share one migration shape.
type AccountCNB struct {
	AccountID    int     `gorm:"primaryKey" json:"-"`
	Registration string  `gorm:"type:text" json:"-"`
	Fingerprint  string  `gorm:"type:char(64);index" json:"-"`
	Organization *string `gorm:"type:varchar(190);index" json:"-"`
	UpdatedTime  int64   `json:"-"`
}

// AccountProxyEscrow retains unlinked imported proxies independently of account
// lifetime until proxy management consumes them. The payload is never API JSON.
type AccountProxyEscrow struct {
	Id             int    `gorm:"primaryKey" json:"id"`
	KeyFingerprint string `gorm:"type:char(64);not null;uniqueIndex" json:"-"`
	Payload        string `gorm:"type:text" json:"-"`
	CreatedTime    int64  `json:"created_time"`
}

func (escrow *AccountProxyEscrow) OpenPayload() ([]byte, error) {
	return common.OpenSecret(escrow.Payload, "account_proxy_escrows/payload/"+strconv.Itoa(escrow.Id))
}

func StoreAccountProxyEscrow(ctx context.Context, proxyKey string, payload []byte) (*AccountProxyEscrow, bool, error) {
	// Base64 plus GCM overhead must remain within MySQL's TEXT byte capacity.
	if proxyKey == "" || len(payload) == 0 || len(payload) > 48000 {
		return nil, false, ErrAccountInvalid
	}
	secret := os.Getenv("CRYPTO_SECRET")
	if secret == "" {
		secret = os.Getenv("SESSION_SECRET")
	}
	if secret == "" {
		return nil, false, common.ErrSecretBoxUnconfigured
	}
	fingerprint := common.GenerateHMACWithKey([]byte(secret), "new-api/account-proxy-escrow/key-fingerprint/v1/"+proxyKey)
	var escrow AccountProxyEscrow
	created := false
	err := DB.WithContext(ctx).Session(&gorm.Session{Logger: logger.Discard}).Transaction(func(tx *gorm.DB) error {
		escrow = AccountProxyEscrow{KeyFingerprint: fingerprint, CreatedTime: time.Now().Unix()}
		if common.UsingMainDatabase(common.DatabaseTypeSQLite) {
			if tx.Model(&AccountProxyEscrow{}).Where("key_fingerprint = ?", fingerprint).
				UpdateColumn("created_time", gorm.Expr("created_time")).Error != nil {
				return ErrAccountStorage
			}
		}
		result := tx.Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "key_fingerprint"}},
			DoNothing: true,
		}).Create(&escrow)
		if result.Error != nil {
			return ErrAccountStorage
		}
		// The insert establishes a write lock even for SQLite. Read the actual
		// row instead of interpreting MySQL affected-row/clientFoundRows rules.
		escrow = AccountProxyEscrow{}
		if lockForUpdate(tx).Where("key_fingerprint = ?", fingerprint).First(&escrow).Error != nil {
			return ErrAccountStorage
		}
		created = escrow.Payload == ""
		sealed, err := common.SealSecret(payload, "account_proxy_escrows/payload/"+strconv.Itoa(escrow.Id))
		if err != nil {
			return err
		}
		if tx.Model(&escrow).Update("payload", sealed).Error != nil {
			return ErrAccountStorage
		}
		escrow.Payload = sealed
		return nil
	})
	if err != nil {
		return nil, false, err
	}
	return &escrow, created, nil
}

func ListAccountProxyEscrows(ctx context.Context, afterID, limit int) ([]AccountProxyEscrow, error) {
	rows := make([]AccountProxyEscrow, 0)
	if DB.WithContext(ctx).Session(&gorm.Session{Logger: logger.Discard}).Where("id > ?", max(0, afterID)).
		Order("id").Limit(max(1, min(limit, 1000))).Find(&rows).Error != nil {
		return nil, ErrAccountStorage
	}
	return rows, nil
}

// AccountInput uses pointers for optional settings so explicit zero and false
// survive create/import/update. Credentials and Extra retain raw JSON numbers.
type AccountInput struct {
	Name               *string                      `json:"name"`
	Notes              *string                      `json:"notes"`
	Platform           *string                      `json:"platform"`
	Type               *string                      `json:"type"`
	Credentials        map[string]common.RawMessage `json:"credentials"`
	ClearCredentials   []string                     `json:"clear_credentials"`
	Extra              map[string]common.RawMessage `json:"extra"`
	ExtraJSON          *string                      `json:"extra_json"`
	ProxyId            *int                         `json:"proxy_id"`
	Concurrency        *int                         `json:"concurrency"`
	Priority           *int                         `json:"priority"`
	Weight             *uint                        `json:"weight"`
	RateMultiplier     *float64                     `json:"rate_multiplier"`
	Status             *string                      `json:"status"`
	Schedulable        *bool                        `json:"schedulable"`
	ExpiresAt          *int64                       `json:"expires_at"`
	AutoPauseOnExpired *bool                        `json:"auto_pause_on_expired"`
	// Sealed with row-bound AAD alongside credentials. Contains pending proxy
	// payloads and import field presence; never exported through ordinary APIs.
	ImportData []byte `json:"-"`
}

type AccountFilter struct {
	Keyword  string
	Platform string
	Type     string
	Status   string
	ProxyId  *int
}

func (account *Account) OpenCredentials() (map[string]common.RawMessage, error) {
	plain, err := common.OpenSecret(account.Credentials, "accounts/credentials/"+strconv.Itoa(account.Id))
	if err != nil {
		return nil, err
	}
	defer clear(plain)
	var values map[string]common.RawMessage
	if common.Unmarshal(plain, &values) != nil || values == nil {
		return nil, common.ErrSecretBoxInvalid
	}
	return values, nil
}

func (account *Account) OpenImportData() ([]byte, error) {
	if account.ImportData == "" {
		return nil, nil
	}
	return common.OpenSecret(account.ImportData, "accounts/import/"+strconv.Itoa(account.Id))
}

func (account *Account) applyInput(input AccountInput) error {
	if input.Name != nil {
		account.Name = *input.Name
	}
	if input.Notes != nil {
		account.Notes = *input.Notes
	}
	if input.Platform != nil {
		account.Platform = *input.Platform
	}
	if input.Type != nil {
		account.Type = *input.Type
	}
	if input.Concurrency != nil {
		account.Concurrency = *input.Concurrency
	}
	if input.Priority != nil {
		account.Priority = *input.Priority
	}
	if input.Weight != nil {
		account.Weight = *input.Weight
	}
	if input.RateMultiplier != nil {
		account.RateMultiplier = *input.RateMultiplier
	}
	if input.Status != nil {
		account.Status = *input.Status
	}
	if input.Schedulable != nil {
		account.Schedulable = *input.Schedulable
	}
	if input.ExpiresAt != nil {
		account.ExpiresAt = *input.ExpiresAt
	}
	if input.AutoPauseOnExpired != nil {
		account.AutoPauseOnExpired = *input.AutoPauseOnExpired
	}
	// Proxy references are assigned only by SetAccountProxyTx, which validates
	// the proxy row on the same transaction. An explicit proxy_id=0 in the
	// management update is an unbind: it clears the live binding and records the
	// unbind in the sealed import envelope so export cannot bring the proxy back.
	if input.ProxyId != nil && *input.ProxyId != 0 {
		return ErrAccountInvalid
	}
	if input.ExtraJSON != nil {
		if input.Extra != nil || len(*input.ExtraJSON) > 24000 {
			return ErrAccountInvalid
		}
		var extra map[string]common.RawMessage
		if common.UnmarshalJsonStr(*input.ExtraJSON, &extra) != nil || extra == nil {
			return ErrAccountInvalid
		}
		raw, err := common.Marshal(extra)
		if err != nil || len(raw) > 24000 {
			return ErrAccountInvalid
		}
		account.Extra = string(raw)
	}
	if input.Extra != nil {
		raw, err := common.Marshal(input.Extra)
		if err != nil || len(raw) > 24000 {
			return ErrAccountInvalid
		}
		account.Extra = string(raw)
	}
	if _, err := AccountQuotaProtectionsFor(account); err != nil {
		return err
	}
	if strings.TrimSpace(account.Name) == "" || utf8.RuneCountInString(account.Name) > 100 ||
		strings.TrimSpace(account.Platform) == "" || len(account.Platform) > 50 ||
		!slices.Contains([]string{"oauth", "setup-token", "apikey", "upstream"}, account.Type) ||
		!slices.Contains([]string{"active", "disabled", "error"}, account.Status) ||
		account.Concurrency < 0 || account.Priority < 0 || account.Weight > MaxAccountWeight || account.RateMultiplier < 0 ||
		math.IsNaN(account.RateMultiplier) || math.IsInf(account.RateMultiplier, 0) ||
		account.ExpiresAt < 0 || len(account.Notes) > 24000 {
		return ErrAccountInvalid
	}
	for _, value := range []string{account.Name, account.Platform, account.Notes} {
		if !utf8.ValidString(value) || strings.ContainsRune(value, '\x00') {
			return ErrAccountInvalid
		}
	}
	return nil
}

func CreateAccount(ctx context.Context, input AccountInput, databases ...*gorm.DB) (*Account, error) {
	if len(databases) > 0 && databases[0] != nil {
		return createAccountOn(ctx, databases[0], input)
	}
	return createAccountOn(ctx, DB, input)
}

// CreateAccountTx runs the shared account insert and secret envelopes on the
// caller's transaction so an account and its proxy binding commit atomically.
func CreateAccountTx(tx *gorm.DB, input AccountInput) (*Account, error) {
	if tx == nil {
		return nil, ErrAccountStorage
	}
	return createAccountInTx(tx, input)
}

func createAccountOn(ctx context.Context, database *gorm.DB, input AccountInput) (*Account, error) {
	account, credentials, registrationFingerprint, err := prepareAccountForCreate(input)
	if err != nil {
		return nil, err
	}
	if database == nil {
		return nil, ErrAccountStorage
	}
	err = database.WithContext(ctx).Session(&gorm.Session{Logger: logger.Discard}).Transaction(func(tx *gorm.DB) error {
		return writeAccountCreate(tx, account, credentials, registrationFingerprint, input)
	})
	if err != nil {
		return nil, err
	}
	result := *account
	return &result, nil
}

func createAccountInTx(tx *gorm.DB, input AccountInput) (*Account, error) {
	account, credentials, registrationFingerprint, err := prepareAccountForCreate(input)
	if err != nil {
		return nil, err
	}
	if err := writeAccountCreate(tx, account, credentials, registrationFingerprint, input); err != nil {
		return nil, err
	}
	return account, nil
}

func prepareAccountForCreate(input AccountInput) (*Account, []byte, string, error) {
	if len(input.Credentials) == 0 || len(input.ClearCredentials) != 0 {
		return nil, nil, "", ErrAccountInvalid
	}
	if len(input.ImportData) > 40000 {
		return nil, nil, "", ErrAccountInvalid
	}
	// A CNB registration token is stored as a verifier, never as a credential.
	credentialValues := maps.Clone(input.Credentials)
	registrationToken := ""
	if input.Platform != nil && *input.Platform == "cnb" {
		var err error
		registrationToken, err = prepareCNBCredentials(credentialValues)
		if err != nil || registrationToken != "" && !ValidStoredCNBRegistrationToken(registrationToken) {
			return nil, nil, "", ErrAccountInvalid
		}
	}
	credentials, err := common.Marshal(credentialValues)
	if err != nil || len(credentials) == 0 || len(credentials) > 24000 {
		return nil, nil, "", ErrAccountInvalid
	}
	registrationFingerprint := ""
	if registrationToken != "" {
		key, err := CNBRegistrationSecretKey()
		if err != nil {
			clear(credentials)
			return nil, nil, "", err
		}
		registrationFingerprint = cnbTokenVerifier(key, registrationToken)
	}
	// Check configuration before beginning the insert transaction.
	if _, err := common.SealSecret(nil, "accounts/configuration-check"); err != nil {
		clear(credentials)
		return nil, nil, "", err
	}
	account := &Account{Concurrency: 3, Priority: 50, RateMultiplier: 1, Status: "active", Schedulable: true, AutoPauseOnExpired: true, Extra: "{}"}
	if err := account.applyInput(input); err != nil {
		clear(credentials)
		return nil, nil, "", err
	}
	account.CreatedTime = time.Now().Unix()
	account.UpdatedTime = account.CreatedTime
	return account, credentials, registrationFingerprint, nil
}

func writeAccountCreate(tx *gorm.DB, account *Account, credentials []byte, registrationFingerprint string, input AccountInput) error {
	defer clear(credentials)
	if err := tx.Create(account).Error; err != nil {
		return ErrAccountStorage
	}
	sealedRegistration := ""
	if registrationFingerprint != "" {
		state := &AccountCNBRegistration{Version: 1, Revision: "1", TokenVerifier: registrationFingerprint}
		sealed, err := state.seal(account.Id)
		if err != nil {
			return err
		}
		sealedRegistration = sealed
	}
	envelope, err := common.SealSecret(credentials, "accounts/credentials/"+strconv.Itoa(account.Id))
	if err != nil {
		return err
	}
	account.Credentials = envelope
	if input.ImportData != nil {
		sealed, err := common.SealSecret(input.ImportData, "accounts/import/"+strconv.Itoa(account.Id))
		if err != nil {
			return err
		}
		account.ImportData = sealed
	}
	if tx.Model(account).Updates(map[string]any{"credentials": account.Credentials, "import_data": account.ImportData}).Error != nil {
		return ErrAccountStorage
	}
	if account.Platform != "cnb" {
		return nil
	}
	info, err := account.CNBOrganizationWithDB(tx)
	if err != nil {
		return err
	}
	organization := strings.ToLower(info.Org)
	// Upsert instead of insert-then-update so a create never leaves a failed
	// statement behind in the caller's transaction.
	return tx.Session(&gorm.Session{Logger: logger.Discard}).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "account_id"}},
		DoUpdates: clause.AssignmentColumns([]string{"registration", "fingerprint", "organization", "updated_time"}),
	}).Create(&AccountCNB{AccountID: account.Id, Registration: sealedRegistration, Fingerprint: registrationFingerprint, Organization: &organization, UpdatedTime: account.UpdatedTime}).Error
}

func GetAccount(ctx context.Context, id int) (*Account, error) {
	var account Account
	err := DB.WithContext(ctx).Session(&gorm.Session{Logger: logger.Discard}).First(&account, id).Error
	return &account, err
}

func ListAccounts(ctx context.Context, filter AccountFilter, offset, limit int) ([]Account, int64, error) {
	query := DB.WithContext(ctx).Session(&gorm.Session{Logger: logger.Discard}).Model(&Account{})
	if filter.Keyword != "" {
		query = query.Where("name LIKE ?", "%"+filter.Keyword+"%")
	}
	for _, item := range []struct{ column, value string }{{"platform", filter.Platform}, {"type", filter.Type}, {"status", filter.Status}} {
		if item.value != "" {
			query = query.Where(map[string]any{item.column: item.value})
		}
	}
	if filter.ProxyId != nil {
		if *filter.ProxyId == 0 {
			query = query.Where("proxy_id IS NULL")
		} else {
			query = query.Where("proxy_id = ?", *filter.ProxyId)
		}
	}
	var total int64
	if err := query.Count(&total).Error; err != nil {
		return nil, 0, ErrAccountStorage
	}
	rows := make([]Account, 0)
	err := query.Order("priority, id DESC").Offset(max(0, offset)).Limit(max(1, min(limit, 1000))).Find(&rows).Error
	if err != nil {
		return nil, 0, ErrAccountStorage
	}
	return rows, total, nil
}

func UpdateAccount(ctx context.Context, id int, input AccountInput) (*Account, error) {
	var account Account
	err := DB.WithContext(ctx).Session(&gorm.Session{Logger: logger.Discard}).Transaction(func(tx *gorm.DB) error {
		updated, err := updateAccountTx(tx, id, input)
		if err != nil {
			return err
		}
		account = *updated
		return nil
	})
	if err != nil {
		return nil, err
	}
	result := account
	return &result, nil
}

// updateAccountTx is the single-edit account mutation body. It runs on the
// caller's transaction so a batch edit can bind a proxy in the same commit, and
// so the single-edit handler and the batch endpoint share one validation path.
func updateAccountTx(tx *gorm.DB, id int, input AccountInput) (*Account, error) {
	var account Account
	if common.UsingMainDatabase(common.DatabaseTypeSQLite) {
		if err := tx.Model(&Account{}).Where("id = ?", id).UpdateColumn("updated_time", gorm.Expr("updated_time")).Error; err != nil {
			return nil, ErrAccountStorage
		}
	}
	if err := lockForUpdate(tx).First(&account, id).Error; err != nil {
		return nil, err
	}
	previousPlatform, previousType := account.Platform, account.Type
	previousQuotaPolicy := AccountQuotaPolicyFingerprint(&account)
	if err := account.applyInput(input); err != nil {
		return nil, err
	}
	if AccountQuotaPolicyFingerprint(&account) != previousQuotaPolicy {
		if account.QuotaPolicyRevision == math.MaxInt64 {
			return nil, ErrAccountStorage
		}
		account.QuotaPolicyRevision++
		if AccountQuotaPolicyFingerprint(&account) == "" {
			account.QuotaPaused = false
		}
		account.UsageSnapshot, account.UsageFetchedAt = "", 0
	}
	if account.Platform == "cnb" != (previousPlatform == "cnb") {
		return nil, ErrAccountInvalid
	}
	if account.Platform != previousPlatform || account.Type != previousType {
		account.UsageSnapshot, account.UsageFetchedAt = "", 0
	}
	if input.Credentials != nil || len(input.ClearCredentials) > 0 {
		values, err := account.OpenCredentials()
		if err != nil {
			return nil, err
		}
		previous := maps.Clone(values)
		for key, value := range input.Credentials {
			var text string
			if common.Unmarshal(value, &text) == nil && text == "" {
				continue
			}
			values[key] = value
		}
		for _, key := range input.ClearCredentials {
			delete(values, key)
		}
		if account.Platform == "cnb" {
			newRegistrationToken, err := prepareCNBCredentials(values)
			if err != nil || newRegistrationToken != "" {
				return nil, ErrAccountInvalid
			}
		}
		if err := account.redactCredentialEchoes(previous, values); err != nil {
			return nil, err
		}
		raw, err := common.Marshal(values)
		if err != nil || len(raw) > 24000 {
			return nil, ErrAccountInvalid
		}
		defer clear(raw)
		account.Credentials, err = common.SealSecret(raw, "accounts/credentials/"+strconv.Itoa(id))
		if err != nil {
			return nil, err
		}
		account.UsageSnapshot, account.UsageFetchedAt = "", 0
	}
	if account.Platform == "cnb" {
		info, err := account.CNBOrganizationWithDB(tx)
		if err != nil {
			return nil, err
		}
		organization := strings.ToLower(info.Org)
		existing, err := getAccountCNB(tx, account.Id)
		if err != nil {
			return nil, err
		}
		if existing.Organization == nil || *existing.Organization != organization {
			existing.Organization = &organization
			existing.UpdatedTime = account.UpdatedTime
			if err := saveAccountCNB(tx, existing); err != nil {
				return nil, err
			}
		}
	}
	account.UpdatedTime = time.Now().Unix()
	err := tx.Model(&Account{}).Where("id = ?", account.Id).Updates(map[string]any{
		"name": account.Name, "notes": account.Notes, "error_message": account.ErrorMessage,
		"temp_unschedulable_reason": account.TempUnschedulableReason, "extra": account.Extra,
		"platform": account.Platform, "type": account.Type,
		"credentials": account.Credentials, "concurrency": account.Concurrency, "priority": account.Priority,
		"weight": account.Weight, "quota_paused": account.QuotaPaused, "quota_policy_revision": account.QuotaPolicyRevision,
		"rate_multiplier": account.RateMultiplier, "status": account.Status, "schedulable": account.Schedulable, "expires_at": account.ExpiresAt,
		"auto_pause_on_expired": account.AutoPauseOnExpired, "usage_snapshot": account.UsageSnapshot, "usage_fetched_at": account.UsageFetchedAt,
		"updated_time": account.UpdatedTime,
	}).Error
	if err != nil || tx.Model(&Account{}).Where("id = ?", account.Id).UpdateColumn("concurrency", account.Concurrency).Error != nil {
		return nil, ErrAccountStorage
	}
	if input.ProxyId != nil && *input.ProxyId == 0 {
		if err := unbindAccountProxyTx(tx, &account); err != nil {
			return nil, err
		}
		account.ProxyId = nil
	}
	return &account, nil
}

// Retiring a credential must not reveal its copies in ordinary metadata when
// the management projection starts masking only the replacement credential.
// Redact while the old document is still available under the same row lock.
func (account *Account) redactCredentialEchoes(previous, current map[string]common.RawMessage) error {
	// The non-secret fields of a check-in site account (site URL, username,
	// email, user ID, mode) are identity metadata, not secrets: they must not
	// redact the account's own name or notes when they change.
	secretValues := func(values map[string]common.RawMessage) []string {
		out := []string{}
		for key, value := range values {
			if account.Platform == "newapi" || account.Platform == "sub2api" {
				if accountCheckinMetadataKey(key) {
					continue
				}
			}
			out = append(out, accountCredentialEchoValues(value)...)
		}
		return out
	}
	secrets := secretValues(previous)
	retained := secretValues(current)
	secrets = slices.DeleteFunc(secrets, func(secret string) bool { return slices.Contains(retained, secret) })
	if len(secrets) == 0 {
		return nil
	}
	slices.SortFunc(secrets, func(left, right string) int {
		if len(left) != len(right) {
			return len(right) - len(left)
		}
		return strings.Compare(left, right)
	})
	secrets = slices.Compact(secrets)
	raw, err := redactAccountCredentialMetadata(common.RawMessage(account.Extra), secrets)
	if err != nil {
		return common.ErrSecretBoxInvalid
	}
	if len(raw) > 24000 {
		return ErrAccountInvalid
	}
	account.Extra = string(raw)
	for _, field := range []*string{&account.Name, &account.Notes, &account.ErrorMessage, &account.TempUnschedulableReason} {
		for _, secret := range secrets {
			*field = strings.ReplaceAll(*field, secret, "[redacted]")
		}
	}
	return nil
}

// accountCheckinMetadataKey reports whether a credential key of a check-in
// site account is non-secret identity metadata rather than a secret.
func accountCheckinMetadataKey(key string) bool {
	switch key {
	case "site_url", "username", "email", "user_id", "auth_mode":
		return true
	}
	return false
}

func accountCredentialEchoValues(raw common.RawMessage) []string {
	switch common.GetJsonType(raw) {
	case "string":
		var value string
		if common.Unmarshal(raw, &value) == nil && value != "" {
			return []string{value}
		}
	case "number":
		return []string{string(bytes.TrimSpace(raw))}
	case "object":
		var object map[string]common.RawMessage
		if common.Unmarshal(raw, &object) == nil {
			values := []string{}
			for _, value := range object {
				values = append(values, accountCredentialEchoValues(value)...)
			}
			return values
		}
	case "array":
		var items []common.RawMessage
		if common.Unmarshal(raw, &items) == nil {
			values := []string{}
			for _, value := range items {
				values = append(values, accountCredentialEchoValues(value)...)
			}
			return values
		}
	}
	return nil
}

func redactAccountCredentialMetadata(raw common.RawMessage, secrets []string) (common.RawMessage, error) {
	switch common.GetJsonType(raw) {
	case "string":
		var value string
		if err := common.Unmarshal(raw, &value); err != nil {
			return nil, err
		}
		for _, secret := range secrets {
			value = strings.ReplaceAll(value, secret, "[redacted]")
		}
		return common.Marshal(value)
	case "number":
		if slices.Contains(secrets, string(bytes.TrimSpace(raw))) {
			return common.RawMessage(`"[redacted]"`), nil
		}
	case "object":
		var object map[string]common.RawMessage
		if err := common.Unmarshal(raw, &object); err != nil {
			return nil, err
		}
		redacted := make(map[string]common.RawMessage, len(object))
		for _, key := range slices.Sorted(maps.Keys(object)) {
			name := key
			for _, secret := range secrets {
				name = strings.ReplaceAll(name, secret, "[redacted]")
			}
			base := name
			for suffix := 2; ; suffix++ {
				_, used := redacted[name]
				_, reserved := object[name]
				if !used && (!reserved || name == key) {
					break
				}
				name = base + " (" + strconv.Itoa(suffix) + ")"
			}
			value, err := redactAccountCredentialMetadata(object[key], secrets)
			if err != nil {
				return nil, err
			}
			redacted[name] = value
		}
		return common.Marshal(redacted)
	case "array":
		var items []common.RawMessage
		if err := common.Unmarshal(raw, &items); err != nil {
			return nil, err
		}
		for i := range items {
			value, err := redactAccountCredentialMetadata(items[i], secrets)
			if err != nil {
				return nil, err
			}
			items[i] = value
		}
		return common.Marshal(items)
	}
	return raw, nil
}

func DeleteAccounts(ctx context.Context, ids []int) (int64, error) {
	if len(ids) == 0 || len(ids) > 1000 {
		return 0, ErrAccountInvalid
	}
	ids = slices.Clone(ids)
	slices.Sort(ids)
	ids = slices.Compact(ids)
	var count int64
	err := DB.WithContext(ctx).Session(&gorm.Session{Logger: logger.Discard}).Transaction(func(tx *gorm.DB) error {
		if tx.Dialector.Name() == "sqlite" && tx.Model(&Account{}).Where("id IN ?", ids).
			UpdateColumn("updated_time", gorm.Expr("updated_time")).Error != nil {
			return ErrAccountStorage
		}
		var locked []Account
		if err := lockForUpdate(tx).Select("id").Where("id IN ?", ids).Order("id").Find(&locked).Error; err != nil {
			return ErrAccountStorage
		}
		if len(locked) != 0 && tx.Model(&Account{}).Where("id IN ?", ids).
			Updates(map[string]any{"credentials": "", "import_data": "", "extra": "{}", "usage_snapshot": ""}).Error != nil {
			return ErrAccountStorage
		}
		if tx.Where("account_id IN ?", ids).Delete(&AccountCNB{}).Error != nil {
			return ErrAccountStorage
		}
		result := tx.Where("id IN ?", ids).Delete(&Account{})
		count = result.RowsAffected
		if result.Error != nil {
			return result.Error
		}
		return pruneChannelCheckinAccountTx(tx, ids)
	})
	return count, err
}

func ClearAccountErrors(ctx context.Context, ids []int) (int64, error) {
	result := DB.WithContext(ctx).Session(&gorm.Session{Logger: logger.Discard}).Model(&Account{}).Where("id IN ?", ids).
		Updates(map[string]any{"error_message": "", "status": "active", "temp_unschedulable_reason": "", "temp_unschedulable_until": 0, "updated_time": time.Now().Unix()})
	return result.RowsAffected, result.Error
}

// CompareAndSwapAccountCredentials persists the complete replacement object only
// for the exact credential identity which authorized an upstream token refresh.
// Callers retain a pre-request snapshot and serialize network refresh separately.
func CompareAndSwapAccountCredentials(ctx context.Context, expected *Account, credentials map[string]common.RawMessage) (*Account, error) {
	if expected == nil || expected.Id <= 0 || expected.Credentials == "" || len(credentials) == 0 {
		return nil, ErrAccountInvalid
	}
	raw, err := common.Marshal(credentials)
	if err != nil {
		return nil, ErrAccountInvalid
	}
	defer clear(raw)
	if len(raw) > 24000 {
		// Internal refresh ownership is not user credential capacity. Reserve a
		// small typed intent budget while retaining every public credential byte.
		intentRaw := credentials["_new_api_refresh"]
		var fields map[string]common.RawMessage
		var intent struct {
			Owner       string `json:"owner"`
			Fingerprint string `json:"token_fingerprint"`
		}
		if len(raw) > 24576 || len(intentRaw) == 0 || len(intentRaw) > 512 ||
			common.Unmarshal(intentRaw, &fields) != nil || len(fields) != 2 || fields["owner"] == nil || fields["token_fingerprint"] == nil ||
			common.Unmarshal(intentRaw, &intent) != nil || intent.Owner == "" || len(intent.Owner) > 128 || len(intent.Fingerprint) != 64 {
			return nil, ErrAccountInvalid
		}
		fingerprint, decodeErr := hex.DecodeString(intent.Fingerprint)
		if decodeErr != nil || len(fingerprint) != 32 {
			return nil, ErrAccountInvalid
		}
		public := make(map[string]common.RawMessage, len(credentials)-1)
		for key, value := range credentials {
			if key != "_new_api_refresh" {
				public[key] = value
			}
		}
		publicRaw, marshalErr := common.Marshal(public)
		publicSize := len(publicRaw)
		clear(publicRaw)
		if marshalErr != nil || publicSize > 24000 {
			return nil, ErrAccountInvalid
		}
	}
	var current Account
	err = DB.WithContext(ctx).Session(&gorm.Session{Logger: logger.Discard}).Transaction(func(tx *gorm.DB) error {
		if common.UsingMainDatabase(common.DatabaseTypeSQLite) {
			if tx.Model(&Account{}).Where("id = ?", expected.Id).UpdateColumn("updated_time", gorm.Expr("updated_time")).Error != nil {
				return ErrAccountStorage
			}
		}
		if err := lockForUpdate(tx).First(&current, expected.Id).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrAccountConflict
			}
			return ErrAccountStorage
		}
		// Compare bytes in Go: MySQL TEXT collations are not secret identities.
		if current.Credentials != expected.Credentials || current.Platform != expected.Platform || current.Type != expected.Type {
			return ErrAccountConflict
		}
		previous, err := current.OpenCredentials()
		if err != nil {
			return err
		}
		if err := current.redactCredentialEchoes(previous, credentials); err != nil {
			return err
		}
		current.Credentials, err = common.SealSecret(raw, "accounts/credentials/"+strconv.Itoa(current.Id))
		if err != nil {
			return err
		}
		current.UsageSnapshot, current.UsageFetchedAt = "", 0
		current.UpdatedTime = time.Now().Unix()
		if tx.Model(&current).Updates(map[string]any{
			"credentials": current.Credentials, "extra": current.Extra, "name": current.Name, "notes": current.Notes,
			"error_message": current.ErrorMessage, "temp_unschedulable_reason": current.TempUnschedulableReason,
			"usage_snapshot": "", "usage_fetched_at": 0, "updated_time": current.UpdatedTime,
		}).Error != nil {
			return ErrAccountStorage
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &current, nil
}

// StoreAccountUsage requires the exact source credential, proxy and cache
// snapshot. A delayed response cannot replace a newer same-credential result,
// including two requests which started during the same Unix second.
func StoreAccountUsage(ctx context.Context, account *Account, snapshot string, fetchedAt int64, samples ...AccountQuotaSample) error {
	if account == nil || account.Id <= 0 || account.Credentials == "" || snapshot == "" || fetchedAt < 0 || len(snapshot) > 24000 || len(samples) > 1 {
		return ErrAccountInvalid
	}
	var quotaSample *AccountQuotaSample
	if len(samples) == 1 {
		quotaSample = &samples[0]
		if quotaSample.FetchedAt != fetchedAt || quotaSample.PolicyFingerprint != AccountQuotaPolicyFingerprint(account) {
			return ErrAccountInvalid
		}
	}
	return DB.WithContext(ctx).Session(&gorm.Session{Logger: logger.Discard}).Transaction(func(tx *gorm.DB) error {
		if common.UsingMainDatabase(common.DatabaseTypeSQLite) {
			if tx.Model(&Account{}).Where("id = ?", account.Id).UpdateColumn("usage_fetched_at", gorm.Expr("usage_fetched_at")).Error != nil {
				return ErrAccountStorage
			}
		}
		var current Account
		if err := lockForUpdate(tx).First(&current, account.Id).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrAccountConflict
			}
			return ErrAccountStorage
		}
		if current.Credentials != account.Credentials || current.Platform != account.Platform || current.Type != account.Type ||
			current.QuotaPolicyRevision != account.QuotaPolicyRevision ||
			AccountQuotaPolicyFingerprint(&current) != AccountQuotaPolicyFingerprint(account) ||
			current.ImportData != account.ImportData || (current.ProxyId == nil) != (account.ProxyId == nil) ||
			current.ProxyId != nil && *current.ProxyId != *account.ProxyId ||
			current.UsageSnapshot != account.UsageSnapshot || current.UsageFetchedAt != account.UsageFetchedAt || fetchedAt < current.UsageFetchedAt {
			return ErrAccountConflict
		}
		updates := map[string]any{"usage_snapshot": snapshot, "usage_fetched_at": fetchedAt}
		if quotaSample != nil {
			sample := *quotaSample
			if current.Status == "active" && current.Schedulable {
				action, evaluateErr := EvaluateAccountQuotaProtection(&current, sample, time.Now())
				if evaluateErr != nil {
					return evaluateErr
				}
				if action == AccountQuotaPause {
					updates["quota_paused"] = true
					current.QuotaPaused = true
				} else if action == AccountQuotaResume {
					updates["quota_paused"] = false
					current.QuotaPaused = false
				}
			}
		}
		// MySQL reports zero affected rows for the same snapshot fetched in the
		// same second. The locked matching row still makes that a valid refresh.
		// Usage and its scheduler transition commit together, not in a second
		// transaction that a newer policy or process shutdown can interrupt.
		if tx.Model(&current).Updates(updates).Error != nil {
			return ErrAccountStorage
		}
		return nil
	})
}
