package model

import (
	"context"
	"crypto/subtle"
	"errors"
	"net"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"golang.org/x/text/unicode/norm"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/logger"
)

const cpaManagementKeyPurpose = "options/cpa.management_key"

var (
	ErrCPASettingsInvalid = errors.New("invalid CPA settings")
	ErrCPASettingsChanged = errors.New("CPA settings changed")
	ErrCPAStorage         = errors.New("CPA settings storage is unavailable")
	ErrCPANotConfigured   = errors.New("CPA is not configured")
	ErrCPAAuthFailed      = errors.New("CPA rejected the management key")
	ErrCPABusy            = errors.New("a CPA request is already in progress")
	ErrCPAUncertain       = errors.New("the previous CPA request has no recorded outcome")
)

type CPASettings struct {
	BaseURL         string `json:"base_url"`
	KeyConfigured   bool   `json:"key_configured"`
	AuthFailedAt    int64  `json:"auth_failed_at"`
	Revision        string `json:"revision"`
	CacheGeneration string `json:"-"`
}

type CPASettingsUpdate struct {
	BaseURL       string `json:"base_url"`
	ManagementKey string `json:"management_key,omitempty"`
	ClearKey      bool   `json:"clear_key,omitempty"`
	Revision      string `json:"revision"`
}

// The single options row serializes settings and dispatch on every node. A
// pending expired lease is uncertain, not permission to try the same key again.
// No network operation runs in any of the transactions in this file.
// Millisecond lease deadlines are internal; public failure times use seconds.
type cpaDispatchState struct {
	Revision        string `json:"revision"`
	AuthFailedAt    int64  `json:"auth_failed_at"`
	LeaseID         string `json:"lease_id"`
	LeaseUntil      int64  `json:"lease_until"`
	ProbeAfter      int64  `json:"probe_after"`
	OutcomeUnknown  bool   `json:"outcome_unknown,omitempty"`
	ProbeInFlight   bool   `json:"probe_in_flight,omitempty"`
	CacheGeneration string `json:"cache_generation,omitempty"`
}

type CPARequestLease struct {
	SourceID  int    `json:"-"`
	BaseURL   string `json:"-"`
	SealedKey string `json:"-"`
	Revision  string `json:"-"`
	ID        string `json:"-"`
	Deadline  int64  `json:"-"`
	Probe     bool   `json:"-"`
}

// IsCPAOption recognizes the reserved namespace for validation and display.
// It is not a substitute for the actual option-primary-key collision guard in
// writeNonCPAOption: database collation weights are authoritative there.
func IsCPAOption(key string) bool {
	var normalized strings.Builder
	for _, character := range norm.NFKD.String(strings.ToLower(strings.TrimSpace(key))) {
		if !unicode.In(character, unicode.Mn, unicode.Cf) {
			normalized.WriteRune(character)
		}
	}
	return strings.HasPrefix(normalized.String(), "cpa.")
}

// writeNonCPAOption keeps ordinary writers out of the CPA secret/control plane.
// MySQL compares reserved identities using options.key's actual character set
// and collation even before any CPA row exists. The subsequent upsert and key
// read also hold the matched row lock until the caller commits or rolls back.
// Neither check reads existing values/ciphertext or changes non-CPA key names.
func writeNonCPAOption(tx *gorm.DB, key, value string) error {
	return writeOptionWithAuditRetention(tx, key, value, false)
}

func writeAuditRetentionOption(tx *gorm.DB, key, value string) error {
	if key != operation_setting.AuditRetentionDaysOptionKey && key != operation_setting.OpsBackupRetentionDaysOptionKey {
		return common.NewMessage("Invalid parameters")
	}
	return writeOptionWithAuditRetention(tx, key, value, true)
}

func writeOptionWithAuditRetention(tx *gorm.DB, key, value string, allowAuditRetention bool) error {
	reservedRetention := allowAuditRetention && (key == operation_setting.AuditRetentionDaysOptionKey || key == operation_setting.OpsBackupRetentionDaysOptionKey)
	if IsCPAOption(key) || ((IsAuditRetentionOptionKey(key) || IsOpsBackupRetentionOptionKey(key)) && !reservedRetention) {
		return common.NewMessage("Invalid parameters")
	}
	store := tx.Session(&gorm.Session{Logger: logger.Discard})
	if store.Dialector.Name() == "mysql" {
		statement := &gorm.Statement{DB: store}
		if err := statement.Parse(&Option{}); err != nil {
			return common.NewMessage("Failed to update settings")
		}
		var column struct {
			CharacterSetName string
			CollationName    string
		}
		if err := store.Table("information_schema.columns").Select("CHARACTER_SET_NAME AS character_set_name, COLLATION_NAME AS collation_name").
			Where("table_schema = DATABASE() AND table_name = ? AND column_name = ?", statement.Schema.Table, "key").Take(&column).Error; err != nil ||
			!optionSafeIdent(column.CharacterSetName) || !optionSafeIdent(column.CollationName) {
			return common.NewMessage("Failed to update settings")
		}
		// Metadata identifiers are validated ASCII names, never request text.
		// Explicit CONVERT/COLLATE prevents the connection's default collation
		// from deciding equality differently from the actual unique key.
		operand := "CONVERT(? USING " + column.CharacterSetName + ") COLLATE " + column.CollationName
		reservedKeys := []string{"cpa.base_url", "cpa.management_key", "cpa.auth_failed_at", "cpa.dispatch_state", "cpa.management_key_configured", "cpa.sources_migrated", operation_setting.AuditRetentionDaysOptionKey, operation_setting.OpsBackupRetentionDaysOptionKey}
		// Only the dedicated proof-authorized writer may persist the canonical
		// retention key. A collation-equivalent spelling is rejected even when
		// the canonical row does not exist yet.
		for _, reserved := range reservedKeys {
			var equivalent bool
			if err := store.Raw("SELECT "+operand+" = "+operand, key, reserved).Scan(&equivalent).Error; err != nil {
				return common.NewMessage("Failed to update settings")
			}
			if equivalent && !(allowAuditRetention && key == reserved) {
				return common.NewMessage("Invalid parameters")
			}
		}
	}
	if err := store.Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "key"}}, DoUpdates: clause.AssignmentColumns([]string{"value"}),
	}).Create(&Option{Key: key, Value: value}).Error; err != nil {
		return common.NewMessage("Failed to update settings")
	}
	var matched []Option
	if err := store.Select("key").Where(&Option{Key: key}).Find(&matched).Error; err != nil {
		return common.NewMessage("Failed to update settings")
	}
	if len(matched) != 1 || IsCPAOption(matched[0].Key) ||
		(matched[0].Key != key && (IsAuditRetentionOptionKey(matched[0].Key) || IsAuditRetentionOptionKey(key) || IsOpsBackupRetentionOptionKey(matched[0].Key) || IsOpsBackupRetentionOptionKey(key))) {
		return common.NewMessage("Invalid parameters")
	}
	return nil
}

// NormalizeCPABaseURL accepts an operator-selected deployment, not an arbitrary
// request target. TLS is mandatory except for explicit loopback development.
// Query/fragment/userinfo and path traversal can never carry hidden secrets or
// change the fixed management paths selected by the service.
func NormalizeCPABaseURL(raw string) (string, error) {
	if len(raw) > 2048 || strings.ContainsAny(raw, "\\\x00\r\n\t") {
		return "", ErrCPASettingsInvalid
	}
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	// A bare host such as "cpa.example.com" means HTTPS; only localhost may use HTTP.
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Host == "" || parsed.Hostname() == "" || parsed.User != nil || parsed.Opaque != "" ||
		parsed.RawQuery != "" || parsed.ForceQuery || parsed.Fragment != "" || strings.ContainsAny(raw, "?#") {
		return "", ErrCPASettingsInvalid
	}
	loopback := parsed.Hostname() == "localhost"
	if ip := net.ParseIP(parsed.Hostname()); ip != nil {
		loopback = ip.IsLoopback()
	}
	if parsed.Scheme != "https" && (parsed.Scheme != "http" || !loopback) {
		return "", ErrCPASettingsInvalid
	}
	if port := parsed.Port(); port != "" {
		number, err := strconv.Atoi(port)
		if err != nil || number < 1 || number > 65535 {
			return "", ErrCPASettingsInvalid
		}
	}
	for _, character := range parsed.Path {
		if unicode.IsControl(character) || character == '\\' {
			return "", ErrCPASettingsInvalid
		}
	}
	trimmedPath := strings.TrimRight(parsed.Path, "/")
	if trimmedPath != "" && (path.Clean(trimmedPath) != trimmedPath || !strings.HasPrefix(trimmedPath, "/")) {
		return "", ErrCPASettingsInvalid
	}
	parsed.Path, parsed.RawPath = trimmedPath, ""
	return strings.TrimRight(parsed.String(), "/"), nil
}

func ValidateCPASettingsUpdate(input CPASettingsUpdate) error {
	if _, err := NormalizeCPABaseURL(input.BaseURL); err != nil {
		return err
	}
	if input.ClearKey && input.ManagementKey != "" || len(input.ManagementKey) > 4096 {
		return ErrCPASettingsInvalid
	}
	for _, character := range input.ManagementKey {
		if character < 0x21 || character > 0x7e {
			return ErrCPASettingsInvalid
		}
	}
	return nil
}

func cpaDatabase(databases []*gorm.DB) *gorm.DB {
	if len(databases) > 0 {
		return databases[0]
	}
	return DB
}

func readCPAOptions(tx *gorm.DB) (CPASettings, string, cpaDispatchState, error) {
	var rows []Option
	settings := CPASettings{}
	state := cpaDispatchState{}
	sealed := ""
	if err := tx.Where(map[string]any{"key": []string{"cpa.base_url", "cpa.management_key", "cpa.dispatch_state"}}).Find(&rows).Error; err != nil {
		return settings, "", state, ErrCPAStorage
	}
	for _, row := range rows {
		switch row.Key {
		case "cpa.base_url":
			settings.BaseURL = row.Value
		case "cpa.management_key":
			sealed = row.Value
		case "cpa.dispatch_state":
			if common.UnmarshalJsonStr(row.Value, &state) != nil {
				return settings, "", state, ErrCPAStorage
			}
		default:
			// A collated alias is not an alternative configuration identity.
			return settings, "", state, ErrCPAStorage
		}
	}
	settings.KeyConfigured, settings.AuthFailedAt, settings.Revision = sealed != "", state.AuthFailedAt, state.Revision
	settings.CacheGeneration = state.CacheGeneration
	if state.AuthFailedAt < 0 || state.LeaseUntil < 0 || state.ProbeAfter < 0 || (state.LeaseID == "") != (state.LeaseUntil == 0) || (state.OutcomeUnknown || state.ProbeInFlight) && state.LeaseID == "" {
		return settings, "", state, ErrCPAStorage
	}
	return settings, sealed, state, nil
}

func GetCPASettings(ctx context.Context, databases ...*gorm.DB) (*CPASettings, error) {
	database := cpaDatabase(databases)
	if database == nil {
		return nil, ErrCPAStorage
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	settings, _, _, err := readCPAOptions(database.WithContext(ctx).Session(&gorm.Session{Logger: logger.Discard}))
	if err != nil {
		return nil, err
	}
	return &settings, nil
}

// CheckCPARequest reads the gate even for cache hits. Local caches and single-
// flight groups are never authoritative for a rejected or uncertain credential.
func CheckCPARequest(ctx context.Context, databases ...*gorm.DB) (*CPASettings, error) {
	database := cpaDatabase(databases)
	if database == nil {
		return nil, ErrCPAStorage
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	settings, _, state, err := readCPAOptions(database.WithContext(ctx).Session(&gorm.Session{Logger: logger.Discard}))
	if err != nil {
		return nil, err
	}
	if !settings.KeyConfigured || settings.BaseURL == "" || state.Revision == "" {
		return nil, ErrCPANotConfigured
	}
	if state.AuthFailedAt > 0 {
		return nil, ErrCPAAuthFailed
	}
	if state.OutcomeUnknown || state.LeaseID != "" && state.LeaseUntil <= time.Now().UnixMilli() {
		return nil, ErrCPAUncertain
	}
	return &settings, nil
}

// WaitForCPARequest waits for the current node-to-node dispatch lease to finish
// before a new account-row usage refresh. Authentication failures, changed
// configuration, storage errors and unresolved expired leases remain terminal.
// A waiter never acquires a lease itself; AcquireCPARequest remains the atomic
// authority and callers retry admission if another node wins the race.
func WaitForCPARequest(ctx context.Context, revision string, databases ...*gorm.DB) error {
	database := cpaDatabase(databases)
	if database == nil {
		return ErrCPAStorage
	}
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		readContext, cancel := context.WithTimeout(ctx, 5*time.Second)
		settings, _, state, err := readCPAOptions(database.WithContext(readContext).Session(&gorm.Session{Logger: logger.Discard}))
		cancel()
		if err != nil {
			return err
		}
		if state.Revision != revision {
			return ErrCPASettingsChanged
		}
		if !settings.KeyConfigured || settings.BaseURL == "" || state.Revision == "" {
			return ErrCPANotConfigured
		}
		if state.AuthFailedAt > 0 {
			return ErrCPAAuthFailed
		}
		if state.OutcomeUnknown {
			return ErrCPAUncertain
		}
		if state.LeaseID == "" {
			return nil
		}
		if state.LeaseUntil <= time.Now().UnixMilli() {
			return ErrCPAUncertain
		}
		timer := time.NewTimer(25 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}

func lockCPAOptions(tx *gorm.DB) (CPASettings, string, cpaDispatchState, error) {
	initial, err := common.Marshal(cpaDispatchState{})
	if err != nil {
		return CPASettings{}, "", cpaDispatchState{}, ErrCPAStorage
	}
	// The first statement is a write, including with a deferred SQLite DSN.
	// Upsert of this one permanent row also serializes concurrent first use.
	if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&Option{Key: "cpa.dispatch_state", Value: string(initial)}).Error; err != nil {
		return CPASettings{}, "", cpaDispatchState{}, ErrCPAStorage
	}
	var anchor Option
	if err := lockForUpdate(tx).Where(&Option{Key: "cpa.dispatch_state"}).Take(&anchor).Error; err != nil {
		return CPASettings{}, "", cpaDispatchState{}, ErrCPAStorage
	}
	return readCPAOptions(tx)
}

func writeCPAOption(tx *gorm.DB, key, value string) error {
	if err := tx.Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "key"}}, DoUpdates: clause.AssignmentColumns([]string{"value"}),
	}).Create(&Option{Key: key, Value: value}).Error; err != nil {
		return ErrCPAStorage
	}
	return nil
}

func writeCPADispatchState(tx *gorm.DB, state cpaDispatchState) error {
	encoded, err := common.Marshal(state)
	if err != nil {
		return ErrCPAStorage
	}
	return writeCPAOption(tx, "cpa.dispatch_state", string(encoded))
}

func UpdateCPASettings(ctx context.Context, input CPASettingsUpdate, identity AuthSessionIdentity, audit AuditEventDraft) (*CPASettings, error) {
	if err := ValidateCPASettingsUpdate(input); err != nil {
		return nil, err
	}
	baseURL, _ := NormalizeCPABaseURL(input.BaseURL)
	if identity.UserID <= 0 || identity.SessionID == "" || audit.EventId == "" ||
		strings.HasPrefix(identity.SessionID, AccessTokenSessionPrefix) {
		return nil, ErrUserSessionInactive
	}
	if DB == nil {
		return nil, ErrCPAStorage
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var saved CPASettings
	err := DB.WithContext(ctx).Session(&gorm.Session{Logger: logger.Discard}).Transaction(func(tx *gorm.DB) error {
		settings, sealed, state, err := lockCPAOptions(tx)
		if err != nil {
			return err
		}
		if settings.Revision != input.Revision {
			return ErrCPASettingsChanged
		}
		if err := ValidateAuthSessionWithTx(tx, identity); err != nil {
			return ErrUserSessionInactive
		}
		var actor User
		if err := tx.Select("id", "role").First(&actor, identity.UserID).Error; err != nil || actor.Role != common.RoleRootUser {
			return ErrUserSessionInactive
		}
		if state.LeaseID != "" && (!state.OutcomeUnknown || state.ProbeInFlight) && state.LeaseUntil > time.Now().UnixMilli() {
			return ErrCPABusy
		}
		keyChanged := input.ClearKey && sealed != ""
		if input.ManagementKey != "" {
			opened, openErr := common.OpenSecret(sealed, cpaManagementKeyPurpose)
			unchanged := openErr == nil && subtle.ConstantTimeCompare(opened, []byte(input.ManagementKey)) == 1
			clear(opened)
			if !unchanged {
				plaintext := []byte(input.ManagementKey)
				sealed, err = common.SealSecret(plaintext, cpaManagementKeyPurpose)
				clear(plaintext)
				if err != nil {
					return err
				}
				keyChanged = true
			}
		}
		if input.ClearKey {
			sealed = ""
		}
		if baseURL != settings.BaseURL || keyChanged {
			state.Revision = common.GetUUID()
		}
		// A URL edit, blank key or identical replacement never re-enables a
		// rejected key. Only an actual replacement/clear or successful probe can.
		if keyChanged {
			state.AuthFailedAt, state.LeaseUntil, state.ProbeAfter, state.LeaseID = 0, 0, 0, ""
			state.OutcomeUnknown, state.ProbeInFlight = false, false
		}
		if err := writeCPAOption(tx, "cpa.base_url", baseURL); err != nil {
			return err
		}
		if err := writeCPAOption(tx, "cpa.management_key", sealed); err != nil {
			return err
		}
		if err := writeCPAOption(tx, "cpa.auth_failed_at", strconv.FormatInt(state.AuthFailedAt, 10)); err != nil {
			return err
		}
		if err := writeCPADispatchState(tx, state); err != nil {
			return err
		}
		if _, err := EnqueueAuditEventTx(tx, audit); err != nil {
			return ErrCPAStorage
		}
		saved = CPASettings{BaseURL: baseURL, KeyConfigured: sealed != "", AuthFailedAt: state.AuthFailedAt, Revision: state.Revision, CacheGeneration: state.CacheGeneration}
		return nil
	})
	if err != nil {
		if errors.Is(err, ErrCPASettingsChanged) || errors.Is(err, ErrCPABusy) || errors.Is(err, ErrUserSessionInactive) ||
			errors.Is(err, common.ErrSecretBoxUnconfigured) || errors.Is(err, common.ErrSecretBoxInvalid) {
			return nil, err
		}
		return nil, ErrCPAStorage
	}
	return &saved, nil
}

// WithCPAImportAuthorization binds each disclosure or local import commit to
// the current CPA configuration, browser session and durable audit obligation.
// The action performs database work only; credential downloads run outside it.
func WithCPAImportAuthorization(ctx context.Context, revision string, identity AuthSessionIdentity, audit AuditEventDraft, action func(*gorm.DB) error) error {
	if identity.UserID <= 0 || identity.SessionID == "" ||
		strings.HasPrefix(identity.SessionID, AccessTokenSessionPrefix) ||
		audit.ActorUserId != identity.UserID || audit.ActorRole != common.RoleRootUser || audit.AuthMethod != "session" || audit.TokenRef != "" {
		return ErrUserSessionInactive
	}
	if revision == "" || len(revision) > 64 {
		return ErrCPASettingsInvalid
	}
	if ctx == nil || DB == nil || action == nil || audit.EventId == "" ||
		(audit.Action != "cpa.credentials.import" && audit.Action != "cpa.credentials.import.authorization") {
		return ErrCPAStorage
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	err := DB.WithContext(ctx).Session(&gorm.Session{Logger: logger.Discard}).Transaction(func(tx *gorm.DB) error {
		settings, _, state, err := lockCPAOptions(tx)
		if err != nil {
			return err
		}
		if settings.Revision != revision {
			return ErrCPASettingsChanged
		}
		if !settings.KeyConfigured || settings.BaseURL == "" || state.Revision == "" {
			return ErrCPANotConfigured
		}
		if state.AuthFailedAt > 0 {
			return ErrCPAAuthFailed
		}
		if state.OutcomeUnknown || state.LeaseID != "" && state.LeaseUntil <= time.Now().UnixMilli() {
			return ErrCPAUncertain
		}
		if state.LeaseID != "" {
			return ErrCPABusy
		}
		if err := ValidateAuthSessionWithTx(tx, identity); err != nil {
			if errors.Is(err, ErrUserSessionInactive) || errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrUserSessionInactive
			}
			return err
		}
		var actor User
		if err := tx.Select("id", "role").First(&actor, identity.UserID).Error; err != nil {
			return err
		}
		if actor.Role != common.RoleRootUser {
			return ErrUserSessionInactive
		}
		if _, err := EnqueueAuditEventTx(tx, audit); err != nil {
			return ErrCPAStorage
		}
		if err := action(tx); err != nil {
			return err
		}
		return ctx.Err()
	})
	if err == nil {
		return nil
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	switch {
	case errors.Is(err, ErrCPASettingsChanged), errors.Is(err, ErrCPANotConfigured), errors.Is(err, ErrCPAAuthFailed),
		errors.Is(err, ErrCPAUncertain), errors.Is(err, ErrCPABusy), errors.Is(err, ErrUserSessionInactive),
		errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return err
	default:
		return ErrCPAStorage
	}
}

func AcquireCPARequest(ctx context.Context, revision string, probe bool, databases ...*gorm.DB) (*CPARequestLease, error) {
	database := cpaDatabase(databases)
	if database == nil {
		return nil, ErrCPAStorage
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var lease *CPARequestLease
	err := database.WithContext(ctx).Session(&gorm.Session{Logger: logger.Discard}).Transaction(func(tx *gorm.DB) error {
		settings, sealed, state, err := lockCPAOptions(tx)
		if err != nil {
			return err
		}
		if state.Revision != revision {
			return ErrCPASettingsChanged
		}
		if !settings.KeyConfigured || settings.BaseURL == "" || state.Revision == "" {
			return ErrCPANotConfigured
		}
		if state.AuthFailedAt > 0 && !probe {
			return ErrCPAAuthFailed
		}
		now := time.Now().UnixMilli()
		if state.LeaseID != "" {
			if (!state.OutcomeUnknown || state.ProbeInFlight) && state.LeaseUntil > now {
				return ErrCPABusy
			}
			if !probe {
				return ErrCPAUncertain
			}
		}
		if probe && state.ProbeAfter > now {
			return ErrCPABusy
		}
		unresolved := state.OutcomeUnknown || state.LeaseID != "" && state.LeaseUntil <= now
		state.LeaseID, state.LeaseUntil = common.GetUUID(), now+30_000
		state.OutcomeUnknown, state.ProbeInFlight = unresolved, probe
		if probe {
			state.ProbeAfter = now + 60_000
		}
		if err := writeCPADispatchState(tx, state); err != nil {
			return err
		}
		lease = &CPARequestLease{BaseURL: settings.BaseURL, SealedKey: sealed, Revision: state.Revision,
			ID: state.LeaseID, Deadline: state.LeaseUntil, Probe: probe}
		return nil
	})
	if err != nil {
		switch {
		case errors.Is(err, ErrCPASettingsChanged), errors.Is(err, ErrCPANotConfigured), errors.Is(err, ErrCPAAuthFailed), errors.Is(err, ErrCPABusy), errors.Is(err, ErrCPAUncertain):
			return nil, err
		default:
			return nil, ErrCPAStorage
		}
	}
	return lease, nil
}

type CPARequestOutcome uint8

const (
	CPARequestUnknown CPARequestOutcome = iota
	CPARequestNotSent
	CPARequestAuthenticated
	CPARequestRejected
	CPARequestSucceeded
)

// FinishCPARequest retains the original explicit refusal/success API. Neither
// flag is evidence of zero sends: false/false records a durable unknown result.
func FinishCPARequest(ctx context.Context, lease *CPARequestLease, authFailed, succeeded bool, databases ...*gorm.DB) error {
	outcome := CPARequestUnknown
	if authFailed {
		outcome = CPARequestRejected
	} else if succeeded {
		outcome = CPARequestSucceeded
	}
	return CompleteCPARequest(ctx, lease, outcome, databases...)
}

// CompleteCPARequest runs after closing the HTTP response, on a fresh bounded
// context even if the browser disconnected. An unknown result retains its
// durable fence; only proven zero-send or authenticated results release it.
func CompleteCPARequest(ctx context.Context, lease *CPARequestLease, outcome CPARequestOutcome, databases ...*gorm.DB) error {
	if lease == nil || lease.ID == "" || lease.Revision == "" || outcome > CPARequestSucceeded {
		return ErrCPASettingsInvalid
	}
	database := cpaDatabase(databases)
	if database == nil {
		return ErrCPAStorage
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	err := database.WithContext(ctx).Session(&gorm.Session{Logger: logger.Discard}).Transaction(func(tx *gorm.DB) error {
		_, _, state, err := lockCPAOptions(tx)
		if err != nil {
			return err
		}
		if state.Revision != lease.Revision || state.LeaseID != lease.ID {
			return nil
		}
		if outcome == CPARequestUnknown || lease.Probe && state.OutcomeUnknown && outcome != CPARequestSucceeded && outcome != CPARequestRejected {
			state.OutcomeUnknown, state.ProbeInFlight = true, false
			return writeCPADispatchState(tx, state)
		}
		if outcome == CPARequestRejected {
			state.AuthFailedAt = time.Now().Unix()
		} else if lease.Probe && outcome == CPARequestSucceeded {
			state.AuthFailedAt = 0
			// Recovery invalidates every node's old display/negative caches
			// without changing the settings revision bound into root proofs.
			state.CacheGeneration = common.GetUUID()
		}
		state.LeaseID, state.LeaseUntil, state.OutcomeUnknown, state.ProbeInFlight = "", 0, false, false
		if err := writeCPADispatchState(tx, state); err != nil {
			return err
		}
		return writeCPAOption(tx, "cpa.auth_failed_at", strconv.FormatInt(state.AuthFailedAt, 10))
	})
	if err != nil {
		return ErrCPAStorage
	}
	return nil
}
