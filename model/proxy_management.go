// Proxy management write boundary and read-side aggregates.
//
// Every management mutation commits its secret-free audit obligation in the same
// business transaction as the rows it changes. Step-up proof consumption is owned
// by the HTTP controller and is deliberately never restored by a failed action.
//
// The account-facing proxy semantics live in model/proxy.go; this file only adds
// the transactional variants that management batches and the sub2api DataProxy
// import need, plus the bounded aggregates the list projection requires.
package model

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

var managedProxyActions = []string{"create", "update", "delete", "batch_create", "batch_delete"}

// managedProxyTransaction is ProxyTransaction with one extra sentinel preserved:
// a session that became inactive inside the audited boundary must surface as an
// authentication failure, not as an opaque storage error.
func managedProxyTransaction(ctx context.Context, apply func(*gorm.DB) error) error {
	if DB == nil || apply == nil {
		return ErrProxyStorage
	}
	err := DB.WithContext(ctx).Session(&gorm.Session{Logger: logger.Discard}).Transaction(func(tx *gorm.DB) error {
		if common.UsingMainDatabase(common.DatabaseTypeSQLite) {
			if tx.Model(&Proxy{}).Where("1 = 0").UpdateColumn("id", gorm.Expr("id")).Error != nil {
				return ErrProxyStorage
			}
		}
		return apply(tx)
	})
	switch {
	case err == nil, errors.Is(err, ErrProxyInvalid), errors.Is(err, ErrProxyStorage), errors.Is(err, ErrProxyInUse),
		errors.Is(err, ErrProxyNodeNotFound), errors.Is(err, gorm.ErrRecordNotFound), errors.Is(err, ErrUserSessionInactive),
		errors.Is(err, ErrProxyMihomoDisabled), errors.Is(err, ErrProxyMihomoBusy), errors.Is(err, ErrProxyConflict),
		errors.Is(err, common.ErrSecretBoxInvalid), errors.Is(err, common.ErrSecretBoxUnconfigured),
		errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return err
	default:
		// Commit and driver failures can contain bound credentials too.
		return ErrProxyStorage
	}
}

// ProxyManagementTransaction exposes the audited write boundary to services that
// own their own business transaction (the sub2api DataProxy import) and must keep
// the session-inactive sentinel instead of collapsing it into a storage error.
func ProxyManagementTransaction(ctx context.Context, apply func(*gorm.DB) error) error {
	return managedProxyTransaction(ctx, apply)
}

// MutateManagedProxies commits management changes with their audit obligation.
// The actor and its session are rechecked under the same transaction, so a
// revocation between the HTTP check and the write cannot still mutate rows.
func MutateManagedProxies(ctx context.Context, identity AuthSessionIdentity, action string, ids []int, inputs []ProxyInput, audit AuditEventDraft) ([]Proxy, error) {
	if audit.EventId == "" || identity.UserID <= 0 || !slices.Contains(managedProxyActions, action) {
		return nil, ErrProxyInvalid
	}
	if _, personalToken := ParseAccessTokenSessionID(identity.SessionID); personalToken {
		// Management surfaces are browser-session only: a personal token has no
		// dashboard session to bind a single-use proof to.
		return nil, ErrUserSessionInactive
	}
	if len(ids) > 1000 || len(inputs) > 1000 || slices.ContainsFunc(ids, func(id int) bool { return id <= 0 }) {
		return nil, ErrProxyInvalid
	}
	ids = slices.Compact(slices.Sorted(slices.Values(ids)))
	rows := make([]Proxy, 0, len(inputs))
	err := managedProxyTransaction(ctx, func(tx *gorm.DB) error {
		if err := ValidateAuthSessionWithTx(tx, identity); err != nil {
			if errors.Is(err, ErrUserSessionInactive) {
				return ErrUserSessionInactive
			}
			return ErrProxyStorage
		}
		var actor User
		if tx.Select("id", "role").First(&actor, identity.UserID).Error != nil || actor.Role != common.RoleRootUser {
			return ErrUserSessionInactive
		}
		switch action {
		case "create", "batch_create":
			if len(ids) != 0 || len(inputs) == 0 || action == "create" && len(inputs) != 1 {
				return ErrProxyInvalid
			}
			for _, input := range inputs {
				proxy, err := CreateProxyTx(tx, input)
				if err != nil {
					return err
				}
				rows = append(rows, *proxy)
			}
		case "update":
			if len(ids) != 1 || len(inputs) != 1 {
				return ErrProxyInvalid
			}
			proxy, err := UpdateManagedProxyTx(tx, ids[0], inputs[0])
			if err != nil {
				return err
			}
			rows = append(rows, *proxy)
		case "delete", "batch_delete":
			if len(ids) == 0 || len(inputs) != 0 || action == "delete" && len(ids) != 1 {
				return ErrProxyInvalid
			}
			for _, id := range ids {
				if err := DeleteManagedProxyTx(tx, id); err != nil {
					return err
				}
			}
		}
		if _, err := EnqueueAuditEventTx(tx, audit); err != nil {
			return ErrProxyStorage
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return rows, nil
}

// UpdateManagedProxyTx shares the locked edit with audited management batches and
// the proxy-only DataProxy import. The row lock is taken before the backup
// reference is validated, matching the single-row edit used by model.UpdateProxy.
func UpdateManagedProxyTx(tx *gorm.DB, id int, input ProxyInput) (*Proxy, error) {
	if tx == nil || id <= 0 {
		return nil, ErrProxyInvalid
	}
	tx = tx.Session(&gorm.Session{Logger: logger.Discard})
	var proxy Proxy
	if err := lockForUpdate(tx).First(&proxy, id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, err
		}
		return nil, ErrProxyStorage
	}
	if proxy.NodeId != nil {
		// Listener host, port and credentials are owned by the mihomo sync; a
		// manual edit would silently break the authenticated listener.
		return nil, ErrProxyInvalid
	}
	before := proxy
	if err := proxy.applyInput(input); err != nil {
		return nil, err
	}
	if err := validateProxyBackupTx(tx, &proxy); err != nil {
		return nil, err
	}
	if input.ClearPassword || input.Password != nil && *input.Password != "" {
		password := []byte{}
		if !input.ClearPassword {
			password = []byte(*input.Password)
		}
		defer clear(password)
		envelope, err := common.SealSecret(password, "proxies/password/"+strconv.Itoa(id))
		if err != nil {
			return nil, err
		}
		proxy.Password = envelope
	}
	if proxy.Protocol != before.Protocol || proxy.Host != before.Host || proxy.Port != before.Port || proxy.Username != before.Username || proxy.Password != before.Password {
		proxy.LastLatencyMs, proxy.LastCheckedAt = nil, 0
		proxy.LastExitIp, proxy.LastCountry, proxy.LastCountryCode, proxy.LastRegion, proxy.LastCity, proxy.LastProbeStatus, proxy.LastQuality = "", "", "", "", "", "", ""
	}
	proxy.UpdatedTime = time.Now().Unix()
	if tx.Save(&proxy).Error != nil {
		return nil, ErrProxyStorage
	}
	return &proxy, nil
}

// DeleteManagedProxyTx keeps the reference, erasure and retirement checks on the
// caller's transaction. A proxy stays undeletable while any account, backup
// reference or node listener still depends on it.
func DeleteManagedProxyTx(tx *gorm.DB, id int) error {
	if tx == nil || id <= 0 {
		return ErrProxyInvalid
	}
	tx = tx.Session(&gorm.Session{Logger: logger.Discard})
	var proxy Proxy
	if err := lockForUpdate(tx).First(&proxy, id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		return ErrProxyStorage
	}
	var backups int64
	if tx.Model(&Proxy{}).Where("backup_proxy_id = ?", id).Count(&backups).Error != nil {
		return ErrProxyStorage
	}
	if backups > 0 || proxy.NodeId != nil {
		return ErrProxyInUse
	}
	if tx.Migrator().HasTable("accounts") {
		var accounts int64
		if tx.Table("accounts").Where("proxy_id = ? AND deleted_at IS NULL", id).Count(&accounts).Error != nil {
			return ErrProxyStorage
		}
		if accounts > 0 {
			return ErrProxyInUse
		}
	}
	if tx.Model(&proxy).Updates(map[string]any{"password": "", "last_quality": "", "name_key": nil}).Error != nil || tx.Delete(&proxy).Error != nil {
		return ErrProxyStorage
	}
	return nil
}

// ProxyProbeSnapshot is one probe or quality result. Success fields are only
// published when the probe actually reached its exit target.
type ProxyProbeSnapshot struct {
	Success     bool
	LatencyMs   int64
	ExitIP      string
	Country     string
	CountryCode string
	Region      string
	City        string
	CheckedAt   int64
	Status      string
	Quality     string
}

// SaveProxyProbeResult compares the complete network identity under a short row
// lock, so a delayed probe of a replaced proxy cannot publish a stale exit IP,
// grade or country over the new credentials.
func SaveProxyProbeResult(ctx context.Context, expected *Proxy, result ProxyProbeSnapshot) error {
	if expected == nil || expected.Id <= 0 || result.CheckedAt <= 0 || result.LatencyMs < 0 ||
		len(result.ExitIP) > 64 || len(result.Country) > 100 || len(result.CountryCode) > 8 ||
		len(result.Region) > 100 || len(result.City) > 100 || len(result.Status) > 24 || len(result.Quality) > 24000 {
		return ErrProxyInvalid
	}
	return managedProxyTransaction(ctx, func(tx *gorm.DB) error {
		var current Proxy
		if err := lockForUpdate(tx).First(&current, expected.Id).Error; err != nil {
			return ErrProxyConflict
		}
		if current.Password != expected.Password || current.Username != expected.Username || current.Protocol != expected.Protocol ||
			current.Host != expected.Host || current.Port != expected.Port || current.Status != expected.Status ||
			current.ExpiresAt != expected.ExpiresAt || (current.NodeId == nil) != (expected.NodeId == nil) ||
			current.NodeId != nil && *current.NodeId != *expected.NodeId {
			return ErrProxyConflict
		}
		values := map[string]any{
			"last_checked_at": result.CheckedAt, "last_probe_status": result.Status,
			"updated_time": time.Now().Unix(),
		}
		if result.Success {
			latency := result.LatencyMs
			values["last_latency_ms"], values["last_exit_ip"], values["last_country"] = &latency, result.ExitIP, result.Country
			values["last_country_code"], values["last_region"], values["last_city"] = result.CountryCode, result.Region, result.City
			if result.Quality != "" {
				values["last_quality"] = result.Quality
			}
		}
		if tx.Model(&current).Updates(values).Error != nil {
			return ErrProxyStorage
		}
		return nil
	})
}

// ManagedProxyAccountStats is the management summary of one proxy's bindings.
// Active counts only the accounts the relay may currently use.
type ManagedProxyAccountStats struct {
	Total  int64
	Active int64
}

func GetManagedProxyAccountStats(ctx context.Context, id int) (ManagedProxyAccountStats, error) {
	if id <= 0 {
		return ManagedProxyAccountStats{}, ErrProxyInvalid
	}
	if DB == nil {
		return ManagedProxyAccountStats{}, ErrProxyStorage
	}
	var stats ManagedProxyAccountStats
	if DB.WithContext(ctx).Model(&Account{}).Where("proxy_id = ?", id).Count(&stats.Total).Error != nil {
		return ManagedProxyAccountStats{}, ErrProxyStorage
	}
	if DB.WithContext(ctx).Model(&Account{}).Where("proxy_id = ? AND status = ?", id, "active").Count(&stats.Active).Error != nil {
		return ManagedProxyAccountStats{}, ErrProxyStorage
	}
	return stats, nil
}

// ManagedProxyAccountCounts loads the binding count for one response page in a
// single grouped query instead of one count per row.
func ManagedProxyAccountCounts(ctx context.Context, ids []int) (map[int]int64, error) {
	counts := make(map[int]int64, len(ids))
	if len(ids) == 0 {
		return counts, nil
	}
	if len(ids) > 1000 || slices.ContainsFunc(ids, func(id int) bool { return id <= 0 }) {
		return nil, ErrProxyInvalid
	}
	if DB == nil {
		return nil, ErrProxyStorage
	}
	var rows []struct {
		ProxyId int
		Count   int64
	}
	if DB.WithContext(ctx).Model(&Account{}).Select("proxy_id, COUNT(*) AS count").
		Where("proxy_id IN ?", slices.Compact(slices.Sorted(slices.Values(ids)))).Group("proxy_id").Scan(&rows).Error != nil {
		return nil, ErrProxyStorage
	}
	for _, row := range rows {
		counts[row.ProxyId] = row.Count
	}
	return counts, nil
}

// SetAccountProxyTx binds an account to a portable proxy row on the caller's
// transaction. Listener-backed proxies are mihomo runtime infrastructure and a
// nil id clears the binding. The account row is locked so a concurrent delete
// or edit cannot silently keep a stale binding.
//
// An explicit unbind is recorded inside the ciphertext of the sealed import
// envelope (never as a new accounts column): the envelope is optional and old
// databases may hold accounts without one, so adding a NOT NULL column would
// break upgrades of existing account rows in SQLite and PostgreSQL.
func SetAccountProxyTx(tx *gorm.DB, accountID int, proxyID *int) error {
	if tx == nil || accountID <= 0 {
		return ErrAccountInvalid
	}
	tx = tx.Session(&gorm.Session{Logger: logger.Discard})
	var account Account
	if err := lockForUpdate(tx).First(&account, accountID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrAccountInvalid
		}
		return ErrAccountStorage
	}
	if proxyID == nil {
		return unbindAccountProxyTx(tx, &account)
	}
	if *proxyID <= 0 {
		return ErrAccountInvalid
	}
	var proxy Proxy
	if err := lockForUpdate(tx).First(&proxy, *proxyID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrAccountInvalid
		}
		return ErrAccountStorage
	}
	if proxy.NodeId != nil || !slices.Contains([]string{"active", "disabled"}, proxy.Status) {
		return ErrAccountInvalid
	}
	if account.ProxyId == nil || *account.ProxyId != proxy.Id || accountProxyUnbound(&account) {
		if err := tx.Model(&Account{}).Where("id = ?", accountID).Update("proxy_id", proxy.Id).Error; err != nil {
			return ErrAccountStorage
		}
		if err := clearAccountProxyUnboundTx(tx, &account); err != nil {
			return err
		}
	}
	return nil
}

// unbindAccountProxyTx clears the live binding and records the explicit
// unbind inside the sealed import envelope so export can tell it apart from a
// historical pending reference. Any storage, decryption or decode failure on
// the envelope is returned instead of silently leaving the old snapshot behind.
func unbindAccountProxyTx(tx *gorm.DB, account *Account) error {
	if account.ProxyId != nil {
		if err := tx.Model(&Account{}).Where("id = ?", account.Id).Update("proxy_id", nil).Error; err != nil {
			return ErrAccountStorage
		}
	}
	return writeAccountImportProxyStateTx(tx, account, func(state map[string]common.RawMessage) error {
		if accountFields, ok := state["account"]; ok && len(accountFields) > 0 {
			var fields map[string]common.RawMessage
			if common.Unmarshal(accountFields, &fields) != nil {
				return ErrAccountStorage
			}
			delete(fields, "proxy_key")
			encoded, err := common.Marshal(fields)
			if err != nil {
				return ErrAccountStorage
			}
			state["account"] = encoded
		}
		delete(state, "proxies")
		state["proxy_unbound"] = common.RawMessage(`true`)
		return nil
	})
}

// clearAccountProxyUnboundTx removes only the explicit-unbind marker from the
// sealed import envelope after a new binding is committed, leaving every other
// field of the envelope byte-for-byte intact.
func clearAccountProxyUnboundTx(tx *gorm.DB, account *Account) error {
	if !accountProxyUnbound(account) {
		return nil
	}
	return writeAccountImportProxyStateTx(tx, account, func(state map[string]common.RawMessage) error {
		delete(state, "proxy_unbound")
		return nil
	})
}

// writeAccountImportProxyStateTx re-seals the account's import envelope after
// mutate changed it. The envelope is absent for accounts that were never
// imported: those have no historical proxy reference to clear, so a new binding
// simply has nothing to mark. An unreadable envelope is a storage error.
func writeAccountImportProxyStateTx(tx *gorm.DB, account *Account, mutate func(map[string]common.RawMessage) error) error {
	if account.ImportData == "" {
		return nil
	}
	raw, err := account.OpenImportData()
	if err != nil {
		return ErrAccountStorage
	}
	defer clear(raw)
	var state map[string]common.RawMessage
	if common.Unmarshal(raw, &state) != nil || state == nil {
		return ErrAccountStorage
	}
	if err := mutate(state); err != nil {
		return err
	}
	encoded, err := common.Marshal(state)
	if err != nil {
		return ErrAccountStorage
	}
	defer clear(encoded)
	sealed, err := common.SealSecret(encoded, "accounts/import/"+strconv.Itoa(account.Id))
	if err != nil {
		return ErrAccountStorage
	}
	if tx.Model(&Account{}).Where("id = ?", account.Id).Update("import_data", sealed).Error != nil {
		return ErrAccountStorage
	}
	account.ImportData = sealed
	return nil
}

// accountProxyUnbound reports whether the account's sealed import envelope
// carries the explicit-unbind marker. A missing or unreadable envelope is not
// unbound, matching how pending-proxy detection treats it.
func accountProxyUnbound(account *Account) bool {
	if account == nil || account.ImportData == "" {
		return false
	}
	raw, err := account.OpenImportData()
	if err != nil {
		return false
	}
	defer clear(raw)
	var state struct {
		ProxyUnbound bool `json:"proxy_unbound"`
	}
	return common.Unmarshal(raw, &state) == nil && state.ProxyUnbound
}

// AccountProxyUnbound exposes the explicit-unbind marker to the account view
// and the sub2api import/export layer without letting them decode the envelope.
func AccountProxyUnbound(account *Account) bool { return accountProxyUnbound(account) }

// GetProxyNodes loads the nodes referenced by one response page in a single
// query. Missing rows are simply absent, so the caller reports those proxies as
// unavailable instead of failing the whole projection.
func GetProxyNodes(ctx context.Context, ids []int) ([]ProxyNode, error) {
	if len(ids) == 0 {
		return []ProxyNode{}, nil
	}
	if len(ids) > 1000 || slices.ContainsFunc(ids, func(id int) bool { return id <= 0 }) {
		return nil, ErrProxyInvalid
	}
	if DB == nil {
		return nil, ErrProxyStorage
	}
	rows := make([]ProxyNode, 0, len(ids))
	if DB.WithContext(ctx).Session(&gorm.Session{Logger: logger.Discard}).
		Where("id IN ?", slices.Compact(slices.Sorted(slices.Values(ids)))).Find(&rows).Error != nil {
		return nil, ErrProxyStorage
	}
	return rows, nil
}
