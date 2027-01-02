package model

import (
	"context"
	"crypto/subtle"
	"errors"
	"net/url"
	"strings"
	"time"
	"unicode"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/logger"
)

const (
	cpaSourceManagementKeyPurpose = "cpa_sources/management_key"
	cpaSourcesMigratedOptionKey   = "cpa.sources_migrated"
)

var (
	ErrCPASourceNotFound = errors.New("CPA source not found")
	ErrCPASourceDisabled = errors.New("CPA source is disabled")
)

type CPASource struct {
	Id           int    `json:"id" gorm:"primaryKey"`
	Name         string `json:"name" gorm:"type:varchar(128);not null"`
	BaseURL      string `json:"base_url" gorm:"type:varchar(2048);not null"`
	SealedKey    string `json:"-" gorm:"type:text"`
	Enabled      bool   `json:"enabled"`
	AuthFailedAt int64  `json:"auth_failed_at"`
	Revision     string `json:"revision" gorm:"type:varchar(64)"`
	DispatchJSON string `json:"-" gorm:"type:text"`
	CreatedTime  int64  `json:"created_time"`
	UpdatedTime  int64  `json:"updated_time"`
}

func (CPASource) TableName() string {
	return "cpa_sources"
}

type CPASourceView struct {
	Id              int    `json:"id"`
	Name            string `json:"name"`
	BaseURL         string `json:"base_url"`
	KeyConfigured   bool   `json:"key_configured"`
	Enabled         bool   `json:"enabled"`
	AuthFailedAt    int64  `json:"auth_failed_at"`
	Revision        string `json:"revision"`
	CreatedTime     int64  `json:"created_time"`
	UpdatedTime     int64  `json:"updated_time"`
	CacheGeneration string `json:"-"`
}

type CPASourceInput struct {
	Name          string `json:"name"`
	BaseURL       string `json:"base_url"`
	ManagementKey string `json:"management_key,omitempty"`
	ClearKey      bool   `json:"clear_key,omitempty"`
	Enabled       *bool  `json:"enabled,omitempty"`
	Revision      string `json:"revision,omitempty"`
}

func ValidateCPAManagementKey(key string) error {
	if len(key) > 4096 {
		return ErrCPASettingsInvalid
	}
	for _, character := range key {
		if character < 0x21 || character > 0x7e {
			return ErrCPASettingsInvalid
		}
	}
	return nil
}

func ValidateCPASourceInput(input CPASourceInput, creating bool) (string, string, error) {
	baseURL, err := NormalizeCPABaseURL(input.BaseURL)
	if err != nil || baseURL == "" {
		return "", "", ErrCPASettingsInvalid
	}
	if input.ClearKey && input.ManagementKey != "" {
		return "", "", ErrCPASettingsInvalid
	}
	if creating && input.ManagementKey == "" {
		return "", "", ErrCPASettingsInvalid
	}
	if err := ValidateCPAManagementKey(input.ManagementKey); err != nil {
		return "", "", err
	}
	name := strings.TrimSpace(input.Name)
	if name == "" {
		if parsed, parseErr := url.Parse(baseURL); parseErr == nil && parsed.Host != "" {
			name = parsed.Host
		} else {
			name = "CPA"
		}
	}
	if len(name) > 128 {
		return "", "", ErrCPASettingsInvalid
	}
	for _, character := range name {
		if unicode.IsControl(character) {
			return "", "", ErrCPASettingsInvalid
		}
	}
	return name, baseURL, nil
}

func parseCPASourceState(row CPASource) (cpaDispatchState, error) {
	state := cpaDispatchState{Revision: row.Revision, AuthFailedAt: row.AuthFailedAt}
	if strings.TrimSpace(row.DispatchJSON) != "" {
		if common.UnmarshalJsonStr(row.DispatchJSON, &state) != nil {
			return cpaDispatchState{}, ErrCPAStorage
		}
	}
	if state.Revision == "" {
		state.Revision = row.Revision
	}
	if state.AuthFailedAt < 0 || state.LeaseUntil < 0 || state.ProbeAfter < 0 ||
		(state.LeaseID == "") != (state.LeaseUntil == 0) ||
		(state.OutcomeUnknown || state.ProbeInFlight) && state.LeaseID == "" {
		return cpaDispatchState{}, ErrCPAStorage
	}
	return state, nil
}

func cpaSourceToView(row CPASource, state cpaDispatchState) CPASourceView {
	return CPASourceView{
		Id:              row.Id,
		Name:            row.Name,
		BaseURL:         row.BaseURL,
		KeyConfigured:   row.SealedKey != "",
		Enabled:         row.Enabled,
		AuthFailedAt:    state.AuthFailedAt,
		Revision:        state.Revision,
		CreatedTime:     row.CreatedTime,
		UpdatedTime:     row.UpdatedTime,
		CacheGeneration: state.CacheGeneration,
	}
}

func ensureLegacyCPASourceMigrated(ctx context.Context, database *gorm.DB) error {
	store := database.WithContext(ctx).Session(&gorm.Session{Logger: logger.Discard})
	var marker Option
	if err := store.Where(&Option{Key: cpaSourcesMigratedOptionKey}).Take(&marker).Error; err == nil {
		return nil
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		return ErrCPAStorage
	}
	var existing int64
	if err := store.Model(&CPASource{}).Count(&existing).Error; err != nil {
		return ErrCPAStorage
	}
	if existing > 0 {
		_ = store.Clauses(clause.OnConflict{DoNothing: true}).Create(&Option{Key: cpaSourcesMigratedOptionKey, Value: "1"}).Error
		return nil
	}
	settings, sealed, _, err := readCPAOptions(store)
	if err != nil {
		return err
	}
	if settings.BaseURL == "" && sealed == "" {
		return nil
	}
	return store.Transaction(func(tx *gorm.DB) error {
		var already Option
		if err := tx.Where(&Option{Key: cpaSourcesMigratedOptionKey}).Take(&already).Error; err == nil {
			return nil
		}
		var count int64
		if err := tx.Model(&CPASource{}).Count(&count).Error; err != nil {
			return ErrCPAStorage
		}
		if count > 0 {
			return tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&Option{Key: cpaSourcesMigratedOptionKey, Value: "1"}).Error
		}
		lockedSettings, lockedSealed, lockedState, err := lockCPAOptions(tx)
		if err != nil {
			return err
		}
		if lockedSettings.BaseURL != "" {
			normalizedURL, normErr := NormalizeCPABaseURL(lockedSettings.BaseURL)
			if normErr == nil && normalizedURL != "" {
				reSealed := ""
				if lockedSealed != "" {
					opened, openErr := common.OpenSecret(lockedSealed, cpaManagementKeyPurpose)
					if openErr != nil {
						return openErr
					}
					reSealed, err = common.SealSecret(opened, cpaSourceManagementKeyPurpose)
					clear(opened)
					if err != nil {
						return err
					}
				}
				name := "CPA"
				if parsed, parseErr := url.Parse(normalizedURL); parseErr == nil && parsed.Host != "" {
					name = parsed.Host
				}
				revision := lockedState.Revision
				if revision == "" {
					revision = common.GetUUID()
				}
				sourceState := cpaDispatchState{
					Revision:     revision,
					AuthFailedAt: lockedState.AuthFailedAt,
				}
				encodedState, err := common.Marshal(sourceState)
				if err != nil {
					return ErrCPAStorage
				}
				now := time.Now().Unix()
				row := CPASource{
					Name:         name,
					BaseURL:      normalizedURL,
					SealedKey:    reSealed,
					Enabled:      true,
					AuthFailedAt: lockedState.AuthFailedAt,
					Revision:     revision,
					DispatchJSON: string(encodedState),
					CreatedTime:  now,
					UpdatedTime:  now,
				}
				if err := tx.Create(&row).Error; err != nil {
					return ErrCPAStorage
				}
			}
		}
		return tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&Option{Key: cpaSourcesMigratedOptionKey, Value: "1"}).Error
	})
}

func ListCPASources(ctx context.Context, databases ...*gorm.DB) ([]CPASourceView, error) {
	database := cpaDatabase(databases)
	if database == nil {
		return nil, ErrCPAStorage
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := ensureLegacyCPASourceMigrated(ctx, database); err != nil {
		return nil, err
	}
	var rows []CPASource
	if err := database.WithContext(ctx).Session(&gorm.Session{Logger: logger.Discard}).Order("id ASC").Find(&rows).Error; err != nil {
		return nil, ErrCPAStorage
	}
	views := make([]CPASourceView, 0, len(rows))
	for _, row := range rows {
		state, err := parseCPASourceState(row)
		if err != nil {
			return nil, err
		}
		views = append(views, cpaSourceToView(row, state))
	}
	return views, nil
}

func GetCPASource(ctx context.Context, id int, databases ...*gorm.DB) (*CPASourceView, error) {
	if id <= 0 {
		return nil, ErrCPASourceNotFound
	}
	database := cpaDatabase(databases)
	if database == nil {
		return nil, ErrCPAStorage
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var row CPASource
	if err := database.WithContext(ctx).Session(&gorm.Session{Logger: logger.Discard}).First(&row, id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrCPASourceNotFound
		}
		return nil, ErrCPAStorage
	}
	state, err := parseCPASourceState(row)
	if err != nil {
		return nil, err
	}
	view := cpaSourceToView(row, state)
	return &view, nil
}

func GetCPASourceDraftTarget(ctx context.Context, id int, databases ...*gorm.DB) (string, string, error) {
	if id <= 0 {
		return "", "", ErrCPASourceNotFound
	}
	database := cpaDatabase(databases)
	if database == nil {
		return "", "", ErrCPAStorage
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var row CPASource
	if err := database.WithContext(ctx).Session(&gorm.Session{Logger: logger.Discard}).First(&row, id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return "", "", ErrCPASourceNotFound
		}
		return "", "", ErrCPAStorage
	}
	return row.BaseURL, row.SealedKey, nil
}

func OpenCPASourceKey(sealed string) ([]byte, error) {
	return common.OpenSecret(sealed, cpaSourceManagementKeyPurpose)
}

func CreateCPASource(ctx context.Context, input CPASourceInput, identity AuthSessionIdentity, audit AuditEventDraft) (*CPASourceView, error) {
	name, baseURL, err := ValidateCPASourceInput(input, true)
	if err != nil {
		return nil, err
	}
	if identity.UserID <= 0 || identity.SessionID == "" || audit.EventId == "" ||
		strings.HasPrefix(identity.SessionID, AccessTokenSessionPrefix) {
		return nil, ErrUserSessionInactive
	}
	if DB == nil {
		return nil, ErrCPAStorage
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var created CPASourceView
	err = DB.WithContext(ctx).Session(&gorm.Session{Logger: logger.Discard}).Transaction(func(tx *gorm.DB) error {
		if err := ValidateAuthSessionWithTx(tx, identity); err != nil {
			return ErrUserSessionInactive
		}
		var actor User
		if err := tx.Select("id", "role").First(&actor, identity.UserID).Error; err != nil || actor.Role != common.RoleRootUser {
			return ErrUserSessionInactive
		}
		plaintext := []byte(input.ManagementKey)
		sealed, err := common.SealSecret(plaintext, cpaSourceManagementKeyPurpose)
		clear(plaintext)
		if err != nil {
			return err
		}
		enabled := true
		if input.Enabled != nil {
			enabled = *input.Enabled
		}
		revision := common.GetUUID()
		state := cpaDispatchState{Revision: revision}
		encodedState, err := common.Marshal(state)
		if err != nil {
			return ErrCPAStorage
		}
		now := time.Now().Unix()
		row := CPASource{
			Name:         name,
			BaseURL:      baseURL,
			SealedKey:    sealed,
			Enabled:      enabled,
			AuthFailedAt: 0,
			Revision:     revision,
			DispatchJSON: string(encodedState),
			CreatedTime:  now,
			UpdatedTime:  now,
		}
		if err := tx.Create(&row).Error; err != nil {
			return ErrCPAStorage
		}
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&Option{Key: cpaSourcesMigratedOptionKey, Value: "1"}).Error; err != nil {
			return ErrCPAStorage
		}
		if _, err := EnqueueAuditEventTx(tx, audit); err != nil {
			return ErrCPAStorage
		}
		created = cpaSourceToView(row, state)
		return nil
	})
	if err != nil {
		if errors.Is(err, ErrUserSessionInactive) || errors.Is(err, common.ErrSecretBoxUnconfigured) || errors.Is(err, common.ErrSecretBoxInvalid) {
			return nil, err
		}
		return nil, ErrCPAStorage
	}
	return &created, nil
}

func lockCPASourceRow(tx *gorm.DB, id int) (CPASource, error) {
	if tx.Dialector.Name() == "sqlite" {
		// Upgrade a deferred SQLite transaction to a writer before reading so
		// concurrent per-source leases serialize via busy_timeout instead of
		// failing with immediate SQLITE_BUSY on read-to-write upgrade.
		if err := tx.Model(&CPASource{}).Where("id = ?", id).UpdateColumn("updated_time", gorm.Expr("updated_time")).Error; err != nil {
			return CPASource{}, ErrCPAStorage
		}
	}
	var row CPASource
	if err := lockForUpdate(tx).First(&row, id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return CPASource{}, ErrCPASourceNotFound
		}
		return CPASource{}, ErrCPAStorage
	}
	return row, nil
}

func UpdateCPASource(ctx context.Context, id int, input CPASourceInput, identity AuthSessionIdentity, audit AuditEventDraft) (*CPASourceView, error) {
	if id <= 0 {
		return nil, ErrCPASourceNotFound
	}
	name, baseURL, err := ValidateCPASourceInput(input, false)
	if err != nil {
		return nil, err
	}
	if identity.UserID <= 0 || identity.SessionID == "" || audit.EventId == "" ||
		strings.HasPrefix(identity.SessionID, AccessTokenSessionPrefix) {
		return nil, ErrUserSessionInactive
	}
	if DB == nil {
		return nil, ErrCPAStorage
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var saved CPASourceView
	err = DB.WithContext(ctx).Session(&gorm.Session{Logger: logger.Discard}).Transaction(func(tx *gorm.DB) error {
		if err := ValidateAuthSessionWithTx(tx, identity); err != nil {
			return ErrUserSessionInactive
		}
		var actor User
		if err := tx.Select("id", "role").First(&actor, identity.UserID).Error; err != nil || actor.Role != common.RoleRootUser {
			return ErrUserSessionInactive
		}
		row, err := lockCPASourceRow(tx, id)
		if err != nil {
			return err
		}
		state, err := parseCPASourceState(row)
		if err != nil {
			return err
		}
		if input.Revision != "" && state.Revision != input.Revision {
			return ErrCPASettingsChanged
		}
		if state.LeaseID != "" && (!state.OutcomeUnknown || state.ProbeInFlight) && state.LeaseUntil > time.Now().UnixMilli() {
			return ErrCPABusy
		}
		sealed := row.SealedKey
		keyChanged := input.ClearKey && sealed != ""
		if input.ManagementKey != "" {
			opened, openErr := common.OpenSecret(sealed, cpaSourceManagementKeyPurpose)
			unchanged := openErr == nil && subtle.ConstantTimeCompare(opened, []byte(input.ManagementKey)) == 1
			clear(opened)
			if !unchanged {
				plaintext := []byte(input.ManagementKey)
				sealed, err = common.SealSecret(plaintext, cpaSourceManagementKeyPurpose)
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
		enabled := row.Enabled
		if input.Enabled != nil {
			enabled = *input.Enabled
		}
		if baseURL != row.BaseURL || keyChanged || enabled != row.Enabled || name != row.Name {
			state.Revision = common.GetUUID()
		}
		if keyChanged {
			state.AuthFailedAt, state.LeaseUntil, state.ProbeAfter, state.LeaseID = 0, 0, 0, ""
			state.OutcomeUnknown, state.ProbeInFlight = false, false
		}
		encodedState, err := common.Marshal(state)
		if err != nil {
			return ErrCPAStorage
		}
		now := time.Now().Unix()
		updates := map[string]any{
			"name":           name,
			"base_url":       baseURL,
			"sealed_key":     sealed,
			"enabled":        enabled,
			"auth_failed_at": state.AuthFailedAt,
			"revision":       state.Revision,
			"dispatch_json":  string(encodedState),
			"updated_time":   now,
		}
		if err := tx.Model(&CPASource{}).Where("id = ?", row.Id).Updates(updates).Error; err != nil {
			return ErrCPAStorage
		}
		if _, err := EnqueueAuditEventTx(tx, audit); err != nil {
			return ErrCPAStorage
		}
		row.Name = name
		row.BaseURL = baseURL
		row.SealedKey = sealed
		row.Enabled = enabled
		row.AuthFailedAt = state.AuthFailedAt
		row.Revision = state.Revision
		row.UpdatedTime = now
		saved = cpaSourceToView(row, state)
		return nil
	})
	if err != nil {
		if errors.Is(err, ErrCPASourceNotFound) || errors.Is(err, ErrCPASettingsChanged) || errors.Is(err, ErrCPABusy) ||
			errors.Is(err, ErrUserSessionInactive) || errors.Is(err, common.ErrSecretBoxUnconfigured) || errors.Is(err, common.ErrSecretBoxInvalid) {
			return nil, err
		}
		return nil, ErrCPAStorage
	}
	return &saved, nil
}

func DeleteCPASource(ctx context.Context, id int, identity AuthSessionIdentity, audit AuditEventDraft) error {
	if id <= 0 {
		return ErrCPASourceNotFound
	}
	if identity.UserID <= 0 || identity.SessionID == "" || audit.EventId == "" ||
		strings.HasPrefix(identity.SessionID, AccessTokenSessionPrefix) {
		return ErrUserSessionInactive
	}
	if DB == nil {
		return ErrCPAStorage
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	err := DB.WithContext(ctx).Session(&gorm.Session{Logger: logger.Discard}).Transaction(func(tx *gorm.DB) error {
		if err := ValidateAuthSessionWithTx(tx, identity); err != nil {
			return ErrUserSessionInactive
		}
		var actor User
		if err := tx.Select("id", "role").First(&actor, identity.UserID).Error; err != nil || actor.Role != common.RoleRootUser {
			return ErrUserSessionInactive
		}
		row, err := lockCPASourceRow(tx, id)
		if err != nil {
			return err
		}
		if err := DeleteCPAAccountMetadataForSourceTx(tx, id); err != nil {
			return ErrCPAStorage
		}
		if err := DeleteCPAUsageSnapshotsForSourceTx(tx, id); err != nil {
			return ErrCPAStorage
		}
		if err := tx.Delete(&row).Error; err != nil {
			return ErrCPAStorage
		}
		if _, err := EnqueueAuditEventTx(tx, audit); err != nil {
			return ErrCPAStorage
		}
		return nil
	})
	if err != nil {
		if errors.Is(err, ErrCPASourceNotFound) || errors.Is(err, ErrUserSessionInactive) {
			return err
		}
		return ErrCPAStorage
	}
	return nil
}

func CheckCPASourceRequest(ctx context.Context, id int, databases ...*gorm.DB) (*CPASourceView, error) {
	if id <= 0 {
		return nil, ErrCPASourceNotFound
	}
	database := cpaDatabase(databases)
	if database == nil {
		return nil, ErrCPAStorage
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var row CPASource
	if err := database.WithContext(ctx).Session(&gorm.Session{Logger: logger.Discard}).First(&row, id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrCPASourceNotFound
		}
		return nil, ErrCPAStorage
	}
	if !row.Enabled {
		return nil, ErrCPASourceDisabled
	}
	state, err := parseCPASourceState(row)
	if err != nil {
		return nil, err
	}
	if row.SealedKey == "" || row.BaseURL == "" || state.Revision == "" {
		return nil, ErrCPANotConfigured
	}
	if state.AuthFailedAt > 0 {
		return nil, ErrCPAAuthFailed
	}
	if state.OutcomeUnknown || state.LeaseID != "" && state.LeaseUntil <= time.Now().UnixMilli() {
		return nil, ErrCPAUncertain
	}
	view := cpaSourceToView(row, state)
	return &view, nil
}

func WaitForCPASourceRequest(ctx context.Context, id int, revision string, databases ...*gorm.DB) error {
	database := cpaDatabase(databases)
	if database == nil {
		return ErrCPAStorage
	}
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		readContext, cancel := context.WithTimeout(ctx, 5*time.Second)
		var row CPASource
		err := database.WithContext(readContext).Session(&gorm.Session{Logger: logger.Discard}).First(&row, id).Error
		cancel()
		if err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrCPASourceNotFound
			}
			return ErrCPAStorage
		}
		if !row.Enabled {
			return ErrCPASourceDisabled
		}
		state, err := parseCPASourceState(row)
		if err != nil {
			return err
		}
		if state.Revision != revision {
			return ErrCPASettingsChanged
		}
		if row.SealedKey == "" || row.BaseURL == "" || state.Revision == "" {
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

func AcquireCPASourceRequest(ctx context.Context, id int, revision string, probe bool, databases ...*gorm.DB) (*CPARequestLease, error) {
	if id <= 0 {
		return nil, ErrCPASourceNotFound
	}
	database := cpaDatabase(databases)
	if database == nil {
		return nil, ErrCPAStorage
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var lease *CPARequestLease
	err := database.WithContext(ctx).Session(&gorm.Session{Logger: logger.Discard}).Transaction(func(tx *gorm.DB) error {
		row, err := lockCPASourceRow(tx, id)
		if err != nil {
			return err
		}
		if !row.Enabled && !probe {
			return ErrCPASourceDisabled
		}
		state, err := parseCPASourceState(row)
		if err != nil {
			return err
		}
		if state.Revision != revision {
			return ErrCPASettingsChanged
		}
		if row.SealedKey == "" || row.BaseURL == "" || state.Revision == "" {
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
			state.ProbeAfter = now + 10_000
		}
		encoded, err := common.Marshal(state)
		if err != nil {
			return ErrCPAStorage
		}
		if err := tx.Model(&CPASource{}).Where("id = ?", row.Id).Update("dispatch_json", string(encoded)).Error; err != nil {
			return ErrCPAStorage
		}
		lease = &CPARequestLease{
			SourceID:  row.Id,
			BaseURL:   row.BaseURL,
			SealedKey: row.SealedKey,
			Revision:  state.Revision,
			ID:        state.LeaseID,
			Deadline:  state.LeaseUntil,
			Probe:     probe,
		}
		return nil
	})
	if err != nil {
		switch {
		case errors.Is(err, ErrCPASourceNotFound), errors.Is(err, ErrCPASourceDisabled), errors.Is(err, ErrCPASettingsChanged),
			errors.Is(err, ErrCPANotConfigured), errors.Is(err, ErrCPAAuthFailed), errors.Is(err, ErrCPABusy), errors.Is(err, ErrCPAUncertain):
			return nil, err
		default:
			return nil, ErrCPAStorage
		}
	}
	return lease, nil
}

func CompleteCPASourceRequest(ctx context.Context, lease *CPARequestLease, outcome CPARequestOutcome, databases ...*gorm.DB) error {
	if lease == nil || lease.SourceID <= 0 || lease.ID == "" || lease.Revision == "" || outcome > CPARequestSucceeded {
		return ErrCPASettingsInvalid
	}
	database := cpaDatabase(databases)
	if database == nil {
		return ErrCPAStorage
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	err := database.WithContext(ctx).Session(&gorm.Session{Logger: logger.Discard}).Transaction(func(tx *gorm.DB) error {
		row, err := lockCPASourceRow(tx, lease.SourceID)
		if err != nil {
			if errors.Is(err, ErrCPASourceNotFound) {
				return nil
			}
			return err
		}
		state, err := parseCPASourceState(row)
		if err != nil {
			return err
		}
		if state.Revision != lease.Revision || state.LeaseID != lease.ID {
			return nil
		}
		if outcome == CPARequestUnknown || lease.Probe && state.OutcomeUnknown && outcome != CPARequestSucceeded && outcome != CPARequestRejected {
			state.OutcomeUnknown, state.ProbeInFlight = true, false
			encoded, err := common.Marshal(state)
			if err != nil {
				return ErrCPAStorage
			}
			return tx.Model(&CPASource{}).Where("id = ?", row.Id).Update("dispatch_json", string(encoded)).Error
		}
		if outcome == CPARequestRejected {
			state.AuthFailedAt = time.Now().Unix()
		} else if lease.Probe && outcome == CPARequestSucceeded {
			state.AuthFailedAt = 0
			state.CacheGeneration = common.GetUUID()
		}
		state.LeaseID, state.LeaseUntil, state.OutcomeUnknown, state.ProbeInFlight = "", 0, false, false
		encoded, err := common.Marshal(state)
		if err != nil {
			return ErrCPAStorage
		}
		return tx.Model(&CPASource{}).Where("id = ?", row.Id).Updates(map[string]any{
			"auth_failed_at": state.AuthFailedAt,
			"dispatch_json":  string(encoded),
		}).Error
	})
	if err != nil {
		return ErrCPAStorage
	}
	return nil
}
