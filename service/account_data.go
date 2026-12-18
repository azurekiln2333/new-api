// DataPayload import/export behavior ported from github.com/Wei-Shaw/sub2api.
// Copyright (c) 2026 Wesley Liddick
// SPDX-License-Identifier: LGPL-3.0-or-later
package service

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

type AccountDataPayload struct {
	Type       string               `json:"type,omitempty"`
	Version    int                  `json:"version,omitempty"`
	ExportedAt string               `json:"exported_at"`
	Proxies    []AccountDataProxy   `json:"proxies"`
	Accounts   []AccountDataAccount `json:"accounts"`
}

type AccountDataProxy struct {
	ProxyKey        string `json:"proxy_key"`
	Name            string `json:"name"`
	Protocol        string `json:"protocol"`
	Host            string `json:"host"`
	Port            int    `json:"port"`
	Username        string `json:"username,omitempty"`
	Password        string `json:"password,omitempty"`
	Status          string `json:"status"`
	ExpiresAt       *int64 `json:"expires_at,omitempty"`
	FallbackMode    string `json:"fallback_mode,omitempty"`
	BackupProxyName string `json:"backup_proxy_name,omitempty"`
	ExpiryWarnDays  int    `json:"expiry_warn_days,omitempty"`
}

type AccountDataAccount struct {
	Name               string                       `json:"name"`
	Notes              *string                      `json:"notes,omitempty"`
	Platform           string                       `json:"platform"`
	Type               string                       `json:"type"`
	Credentials        map[string]common.RawMessage `json:"credentials"`
	Extra              map[string]common.RawMessage `json:"extra,omitempty"`
	ProxyKey           *string                      `json:"proxy_key,omitempty"`
	Concurrency        int                          `json:"concurrency"`
	Priority           int                          `json:"priority"`
	Weight             *uint                        `json:"weight,omitempty"`
	RateMultiplier     *float64                     `json:"rate_multiplier,omitempty"`
	ExpiresAt          *int64                       `json:"expires_at,omitempty"`
	AutoPauseOnExpired *bool                        `json:"auto_pause_on_expired,omitempty"`
}

type AccountDataImportError struct {
	Kind    string `json:"kind"`
	Name    string `json:"name,omitempty"`
	Message string `json:"message"`
}

type AccountDataImportResult struct {
	ProxyCreated   int                      `json:"proxy_created"`
	ProxyReused    int                      `json:"proxy_reused"`
	ProxyFailed    int                      `json:"proxy_failed"`
	AccountCreated int                      `json:"account_created"`
	AccountFailed  int                      `json:"account_failed"`
	Errors         []AccountDataImportError `json:"errors,omitempty"`
}

// Pending proxy data is encrypted on the owning account until proxy management
// can resolve it. Original optional-field presence is retained for backup parity.
// A proxy_key contains a password, so it must never be put in public Extra.
type AccountImportState struct {
	Source       string             `json:"source,omitempty"`
	SourceType   common.RawMessage  `json:"source_type,omitempty"`
	NativeFields []string           `json:"native_fields,omitempty"`
	Account      AccountDataAccount `json:"account"`
	Proxies      []AccountDataProxy `json:"proxies"`
	// ProxyUnbound marks an explicit unbind: the account was bound or pending,
	// then the owner removed its proxy. The snapshot fields above are cleared
	// at the same time, so a later export never resurrects the removed proxy.
	ProxyUnbound bool `json:"proxy_unbound,omitempty"`
}

// AccountDataImportAuthority is the browser session and audit obligation of the
// account import request. Shared proxy rows created or changed by an import are
// written under the same control as the proxy management import: the session is
// rechecked as a live root browser session inside the write transaction and the
// proxy.import audit event commits with the rows. Accounts without proxy writes
// keep the ordinary root-session contract of the account import.
type AccountDataImportAuthority struct {
	Identity model.AuthSessionIdentity
	Audit    model.AuditEventDraft
}

var ErrAccountDataInvalid = errors.New("Invalid sub2api account file")

// AccountDataImportFailure is a real storage or authorization failure that
// aborted the whole import. It carries the per-item result already known so the
// caller can still distinguish session/authorization errors
// (model.ErrUserSessionInactive) from storage failures.
type AccountDataImportFailure struct {
	Result AccountDataImportResult
	Err    error
}

func (failure *AccountDataImportFailure) Error() string {
	if failure == nil || failure.Err == nil {
		return ""
	}
	return failure.Err.Error()
}

func (failure *AccountDataImportFailure) Unwrap() error {
	if failure == nil {
		return nil
	}
	return failure.Err
}

func ImportAccountData(ctx context.Context, payload AccountDataPayload, authority AccountDataImportAuthority) (AccountDataImportResult, error) {
	result := AccountDataImportResult{}
	if payload.Type != "" && payload.Type != "sub2api-data" && payload.Type != "sub2api-bundle" ||
		payload.Version != 0 && payload.Version != 1 || payload.Proxies == nil || payload.Accounts == nil ||
		len(payload.Proxies) > 1000 || len(payload.Accounts) > 1000 {
		return result, ErrAccountDataInvalid
	}
	if _, err := common.SealSecret(nil, "accounts/import-check"); err != nil {
		return result, err
	}
	if authority.Identity.UserID <= 0 || authority.Identity.SessionID == "" {
		return result, model.ErrUserSessionInactive
	}
	if hasAccountDataProxyMutation(payload) && authority.Audit.EventId == "" {
		return result, model.ErrProxyInvalid
	}
	// Independent encrypted inventory survives failed or deleted accounts. Keep
	// reading legacy per-account escrow so imports made before this table exists
	// remain reusable; no proxy clients or runtime routing are introduced here.
	known := make(map[string]bool)
	storedProxies := make(map[string]AccountDataProxy)
	persisted := make(map[string]AccountDataProxy)
	for afterID := 0; ; {
		rows, err := model.ListAccountProxyEscrows(ctx, afterID, 1000)
		if err != nil {
			return result, err
		}
		for i := range rows {
			raw, err := rows[i].OpenPayload()
			if err != nil {
				return result, err
			}
			var proxy AccountDataProxy
			if common.Unmarshal(raw, &proxy) != nil || proxy.ProxyKey == "" {
				clear(raw)
				return result, common.ErrSecretBoxInvalid
			}
			clear(raw)
			known[proxy.ProxyKey] = true
			storedProxies[proxy.ProxyKey] = proxy
			persisted[proxy.ProxyKey] = proxy
			afterID = rows[i].Id
		}
		if len(rows) < 1000 {
			break
		}
	}
	for offset := 0; ; offset += 1000 {
		rows, total, err := model.ListAccounts(ctx, model.AccountFilter{}, offset, 1000)
		if err != nil {
			return result, err
		}
		for i := range rows {
			raw, err := rows[i].OpenImportData()
			if err != nil {
				return result, err
			}
			var state AccountImportState
			if len(raw) > 0 && common.Unmarshal(raw, &state) != nil {
				clear(raw)
				return result, common.ErrSecretBoxInvalid
			}
			clear(raw)
			for _, proxy := range state.Proxies {
				if _, exists := storedProxies[proxy.ProxyKey]; !exists {
					known[proxy.ProxyKey] = true
					storedProxies[proxy.ProxyKey] = proxy
				}
			}
		}
		if offset+len(rows) >= int(total) || len(rows) == 0 {
			break
		}
	}
	available := make(map[string]bool, len(payload.Proxies))
	batchProxies := make(map[string]AccountDataProxy, len(payload.Proxies))
	invalidProxies := make(map[string]bool, len(payload.Proxies))
	for _, raw := range payload.Proxies {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		item, problem := normalizeAccountDataProxy(raw)
		if problem != "" {
			result.ProxyFailed++
			result.Errors = append(result.Errors, AccountDataImportError{Kind: "proxy", Message: problem})
			if raw.ProxyKey != "" {
				invalidProxies[raw.ProxyKey] = true
			}
			continue
		}
		escrow, err := common.Marshal(item)
		if err != nil {
			result.ProxyFailed++
			result.Errors = append(result.Errors, AccountDataImportError{Kind: "proxy", Message: "Invalid proxy data"})
			continue
		}
		previous, saved := persisted[item.ProxyKey]
		previousRaw, _ := common.Marshal(previous)
		unchanged := saved && string(previousRaw) == string(escrow)
		clear(previousRaw)
		created := false
		if !unchanged {
			_, created, err = model.StoreAccountProxyEscrow(ctx, item.ProxyKey, escrow)
		}
		clear(escrow)
		if err != nil {
			result.ProxyFailed++
			result.Errors = append(result.Errors, AccountDataImportError{Kind: "proxy", Message: "Account storage is unavailable"})
			continue
		}
		if known[item.ProxyKey] || available[item.ProxyKey] || !created {
			result.ProxyReused++
		} else {
			result.ProxyCreated++
		}
		available[item.ProxyKey] = true
		batchProxies[item.ProxyKey] = item
		storedProxies[item.ProxyKey] = item
		persisted[item.ProxyKey] = item
	}
	// Resolve the proxies each imported account references (explicitly in this
	// batch, already present in the management table, or present in the durable
	// escrow inventory) into live `proxies` rows inside one management
	// transaction. Each account reference is validated independently: a
	// conflicting bundle entry invalidates only the references whose chain
	// contains it, so valid bindings in the same batch still succeed. Any
	// repository failure returns the error; no binding comes from rolled-back
	// rows.
	bindings, rejected, err := importAccountProxyBindings(ctx, storedProxies, batchProxies, invalidProxies, payload.Accounts, authority)
	if err != nil {
		return result, err
	}
	for _, item := range payload.Accounts {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		referenced := item.ProxyKey != nil && *item.ProxyKey != ""
		if referenced {
			if _, ok := bindings[*item.ProxyKey]; !ok {
				result.AccountFailed++
				message := "Account proxy reference was not found"
				if rejected[*item.ProxyKey] {
					message = "Invalid proxy data"
				}
				result.Errors = append(result.Errors, AccountDataImportError{Kind: "account", Message: message})
				continue
			}
		}
		// Retain the selected proxy and its complete backup chain as the
		// historical snapshot. A valid reference already has a live binding, so
		// export reads the live row and its current backup chain; the snapshot is
		// only used while an account is still pending.
		accountProxies := make([]AccountDataProxy, 0)
		if item.ProxyKey != nil {
			if stored, exists := storedProxies[*item.ProxyKey]; exists {
				accountProxies = append(accountProxies, stored)
			}
		}
		original := item
		original.Credentials, original.Extra = nil, nil
		state, err := common.Marshal(AccountImportState{Account: original, Proxies: accountProxies})
		if err != nil {
			return result, ErrAccountDataInvalid
		}
		input := model.AccountInput{
			Name: &item.Name, Notes: item.Notes, Platform: &item.Platform, Type: &item.Type, Credentials: item.Credentials, Extra: item.Extra,
			Concurrency: &item.Concurrency, Priority: &item.Priority, Weight: item.Weight, RateMultiplier: item.RateMultiplier,
			ExpiresAt: item.ExpiresAt, AutoPauseOnExpired: item.AutoPauseOnExpired, ImportData: state,
		}
		var proxyID *int
		if referenced {
			id, ok := bindings[*item.ProxyKey]
			if !ok || id <= 0 {
				clear(state)
				result.AccountFailed++
				result.Errors = append(result.Errors, AccountDataImportError{Kind: "account", Message: "Account proxy reference was not found"})
				continue
			}
			proxyID = &id
		}
		_, err = createBoundAccount(ctx, input, proxyID)
		clear(state)
		if err != nil {
			result.AccountFailed++
			message := "Invalid account data"
			if !errors.Is(err, model.ErrAccountInvalid) {
				message = "Account storage is unavailable"
			}
			// Never echo names, proxy keys, raw decoder/driver errors or values
			// from a credential-bearing file into the import result.
			result.Errors = append(result.Errors, AccountDataImportError{Kind: "account", Message: message})
			continue
		}
		result.AccountCreated++
	}
	return result, nil
}

// normalizeAccountDataProxy validates one bundle proxy entry before anything is
// written and returns the canonical entry with its credential identity key.
// problem is empty for a valid entry. Every value the management model would
// reject is rejected here as a per-item business failure, so an invalid entry
// can never abort the transaction that writes the valid ones.
func normalizeAccountDataProxy(raw AccountDataProxy) (AccountDataProxy, string) {
	item := raw
	deleteIdentity := item.ProxyKey == "" || item.ProxyKey == proxyDataKey(item)
	item.Protocol = strings.ToLower(strings.TrimSpace(item.Protocol))
	item.Host = strings.TrimSpace(item.Host)
	item.Username = strings.TrimSpace(item.Username)
	item.Name = strings.TrimSpace(item.Name)
	invalid := "Invalid proxy data"
	if item.Host == "" || len(item.Host) > 255 || strings.ContainsAny(item.Host, "/\\@?#%[]") || strings.ContainsFunc(item.Host, isProxyHostSpaceOrControl) ||
		item.Port < 1 || item.Port > 65535 || !slices.Contains([]string{"http", "https", "socks5", "socks5h"}, item.Protocol) ||
		!slices.Contains([]string{"", "active", "inactive", "disabled", "expired"}, item.Status) ||
		item.ExpiresAt != nil && (*item.ExpiresAt < 0 || *item.ExpiresAt > 253402300799) ||
		!slices.Contains([]string{"", "none", "direct", "proxy"}, item.FallbackMode) ||
		item.ExpiryWarnDays < 0 || item.ExpiryWarnDays > 36500 ||
		len(item.Username) > 255 || !utf8.ValidString(item.Username) || strings.ContainsRune(item.Username, '\x00') ||
		len(item.Password) > 8192 || !utf8.ValidString(item.Password) || strings.ContainsRune(item.Password, '\x00') {
		return item, invalid
	}
	if (item.Protocol == "socks5" || item.Protocol == "socks5h") && len(item.Password) > 255 {
		return item, invalid
	}
	if item.Name == "" {
		item.Name = proxyImportName(proxyDataKey(item))
	}
	if utf8.RuneCountInString(item.Name) > 100 || strings.ContainsRune(item.Name, '\x00') || !utf8.ValidString(item.Name) {
		return item, invalid
	}
	if item.Status == "inactive" || item.Status == "expired" {
		item.Status = "disabled"
	}
	// An absent status keeps a live row's current status on update and defaults
	// a new row to active; the model owns those defaults when the field is nil,
	// so the empty value stays empty here.
	if item.ExpiryWarnDays == 0 {
		item.ExpiryWarnDays = 7
	}
	if item.FallbackMode == "" {
		item.FallbackMode = "none"
	}
	item.BackupProxyName = strings.TrimSpace(item.BackupProxyName)
	if (item.BackupProxyName != "") != (item.FallbackMode == "proxy") {
		return item, invalid
	}
	// Absent optional fields stay absent in the stored/escrowed entry; the
	// writer supplies the model defaults (7 days, none) when the field is nil.
	if raw.FallbackMode == "" {
		item.FallbackMode = ""
	}
	if raw.ExpiryWarnDays == 0 {
		item.ExpiryWarnDays = 0
	}
	identity := proxyDataKey(item)
	if deleteIdentity || item.ProxyKey == "" {
		item.ProxyKey = identity
	}
	return item, ""
}

// isProxyHostSpaceOrControl mirrors the model's host validation (unicode space
// or control characters are not allowed in a proxy host).
func isProxyHostSpaceOrControl(r rune) bool {
	return r <= 0x20 || r == 0x7f || r == 0x85 || r == 0xa0 || r == 0x1680 || r >= 0x2000 && r <= 0x200a ||
		r == 0x2028 || r == 0x2029 || r == 0x202f || r == 0x205f || r == 0x3000
}

// hasAccountDataProxyMutation reports whether the payload can write a live proxy
// row: it carries bundle entries or an account references a proxy.
func hasAccountDataProxyMutation(payload AccountDataPayload) bool {
	return len(payload.Proxies) > 0 || slices.ContainsFunc(payload.Accounts, func(item AccountDataAccount) bool {
		return item.ProxyKey != nil && *item.ProxyKey != ""
	})
}

// createBoundAccount creates the account row, its sealed envelopes and its proxy
// binding on one database transaction, so a failed bind never leaves an unbound
// or cancelled account behind.
func createBoundAccount(ctx context.Context, input model.AccountInput, proxyID *int) (*model.Account, error) {
	if model.DB == nil {
		return nil, model.ErrAccountStorage
	}
	var created *model.Account
	err := model.ProxyManagementTransaction(ctx, func(tx *gorm.DB) error {
		account, createErr := model.CreateAccountTx(tx, input)
		if createErr != nil {
			return createErr
		}
		if proxyID != nil {
			if bindErr := model.SetAccountProxyTx(tx, account.Id, proxyID); bindErr != nil {
				return bindErr
			}
			account.ProxyId = proxyID
		}
		created = account
		return nil
	})
	if err != nil {
		if !errors.Is(err, model.ErrAccountInvalid) && !errors.Is(err, model.ErrAccountStorage) {
			return nil, model.ErrAccountStorage
		}
		return nil, err
	}
	return created, nil
}

// proxyGraphNode is one proxy participating in the import: either an existing
// `proxies` row or a new bundle entry that will be created. Only an explicit
// bundle entry carries configuration to apply; a pure reference keeps the live
// row's current configuration.
type proxyGraphNode struct {
	key         string // internal node key: row:<id>, new:<key> or escrow:<key>
	proxyKey    string // bundle/account-facing key, set for explicit entries
	identity    string // credential identity (protocol|host|port|user|pass)
	id          int    // existing row id, zero for a new entry
	item        AccountDataProxy
	explicit    bool
	creatable   bool // explicit bundle entry or escrow snapshot that may create a row
	plannedName string
	fallback    string
	invalid     bool
	backupNode  string // node key of the resolved backup, empty for none
	used        bool
}

// proxyImportPlan is the fully validated outcome of an account import's proxy
// references, computed before any row is written so a rejected entry or a
// conflicting name never turns into a transaction failure for unrelated items.
type proxyImportPlan struct {
	nodes   map[string]*proxyGraphNode
	creates []*proxyGraphNode          // new nodes used by a valid chain, in key order
	updates []*proxyGraphNode          // explicit nodes on a valid chain, ascending depth
	writes  bool                       // any create or update; pure references write nothing
	roots   map[string]*proxyGraphNode // account reference key -> resolved root node
	rejects map[string]bool            // reference keys whose chain is invalid
}

// importAccountProxyBindings resolves every reference an imported account makes
// into a live `proxies` row id inside one management transaction, returning the
// map from account proxy key to row id. Only references whose complete chain is
// valid are returned; invalid references are simply absent so the caller fails
// only those accounts. The whole proposed graph is validated before any row is
// written, so a rejected reference never rolls back an unrelated one.
func importAccountProxyBindings(ctx context.Context, storedProxies map[string]AccountDataProxy, explicit map[string]AccountDataProxy, invalidProxies map[string]bool, accounts []AccountDataAccount, authority AccountDataImportAuthority) (map[string]int, map[string]bool, error) {
	rejected := map[string]bool{}
	var bindingsOut map[string]int
	if model.DB == nil {
		return map[string]int{}, rejected, nil
	}
	rootKeys := make([]string, 0, len(accounts))
	seenRoot := map[string]bool{}
	for _, item := range accounts {
		if item.ProxyKey == nil || *item.ProxyKey == "" || seenRoot[*item.ProxyKey] {
			continue
		}
		seenRoot[*item.ProxyKey] = true
		rootKeys = append(rootKeys, *item.ProxyKey)
	}
	if len(rootKeys) == 0 {
		return map[string]int{}, rejected, nil
	}
	slices.Sort(rootKeys)
	var authorityErr error
	err := model.ProxyManagementTransaction(ctx, func(tx *gorm.DB) error {
		rejected = map[string]bool{}
		for key := range seenRoot {
			if invalidProxies[key] {
				rejected[key] = true
			}
		}
		plan, err := planAccountProxyImport(tx, storedProxies, explicit, invalidProxies, rootKeys, rejected)
		if err != nil {
			return err
		}
		if plan.writes {
			// Shared proxy rows are created or changed: the same authority and
			// audit obligation as the proxy management import apply.
			if err := authorizeAccountDataProxyWrites(tx, authority); err != nil {
				authorityErr = err
				return err
			}
		} else if err := authorizeAccountDataProxySession(tx, authority.Identity); err != nil {
			// A pure reference still requires a live root browser session,
			// rechecked in the transaction that decides the binding.
			authorityErr = err
			return err
		}
		if plan.writes {
			if err := applyAccountProxyImport(tx, plan, authority); err != nil {
				return err
			}
		}
		bindingsOut = make(map[string]int, len(plan.roots))
		for key, root := range plan.roots {
			if root != nil && root.id != 0 {
				bindingsOut[key] = root.id
			}
		}
		for key := range plan.rejects {
			rejected[key] = true
		}
		return nil
	})
	if err != nil {
		if authorityErr != nil {
			return map[string]int{}, map[string]bool{}, authorityErr
		}
		return map[string]int{}, map[string]bool{}, err
	}
	return bindingsOut, rejected, nil
}

// planAccountProxyImport loads the live rows and the escrow inventory under the
// caller's transaction and computes which references survive, without writing
// anything.
// planAccountProxyImport loads the live rows and the escrow inventory under the
// caller's transaction and computes which references survive, without writing
// anything.
func planAccountProxyImport(tx *gorm.DB, storedProxies map[string]AccountDataProxy, explicit map[string]AccountDataProxy, invalidProxies map[string]bool, rootKeys []string, rejected map[string]bool) (*proxyImportPlan, error) {
	var stored []model.Proxy
	if tx.Find(&stored).Error != nil {
		return nil, model.ErrProxyStorage
	}
	nodes := make(map[string]*proxyGraphNode, len(stored)+len(explicit)+len(storedProxies))
	identityRows := make(map[string][]int, len(stored))
	for i := range stored {
		row := stored[i]
		identity, err := storedProxyDataKey(&row)
		if err != nil {
			return nil, err
		}
		node := &proxyGraphNode{
			key: rowIdentityKey(row.Id), identity: identity, id: row.Id,
			plannedName: row.Name, fallback: row.FallbackMode,
		}
		if row.FallbackMode == "proxy" && row.BackupProxyId != nil {
			node.backupNode = rowIdentityKey(*row.BackupProxyId)
		}
		if row.NodeId != nil {
			node.invalid = true
		}
		nodes[node.key] = node
		identityRows[identity] = append(identityRows[identity], row.Id)
	}
	explicitNode := make(map[string]*proxyGraphNode, len(explicit))
	for _, key := range slices.Sorted(maps.Keys(explicit)) {
		item := explicit[key]
		name := strings.TrimSpace(item.Name)
		if name == "" {
			name = proxyImportName(key)
		}
		if utf8.RuneCountInString(name) > 100 || strings.ContainsRune(name, 0) || !utf8.ValidString(name) {
			continue
		}
		item.Name = name
		identity := proxyDataKey(item)
		ids := identityRows[identity]
		if len(ids) > 1 {
			// Two rows share one credential identity: never guess which one
			// the bundle means. Every reference to that identity fails.
			for _, id := range ids {
				if existing := nodes[rowIdentityKey(id)]; existing != nil {
					existing.explicit, existing.item, existing.invalid = true, item, true
					existing.plannedName = name
					existing.fallback = item.FallbackMode
				}
			}
			explicitNode[key] = nodes[rowIdentityKey(ids[0])]
			continue
		}
		var node *proxyGraphNode
		if len(ids) == 1 {
			node = nodes[rowIdentityKey(ids[0])]
			node.explicit, node.item, node.fallback = true, item, item.FallbackMode
			node.plannedName = name
		} else {
			node = &proxyGraphNode{
				key: "new:" + key, proxyKey: key, identity: identity, item: item,
				explicit: true, creatable: true, plannedName: name, fallback: item.FallbackMode,
			}
			nodes[node.key] = node
		}
		node.creatable = true
		explicitNode[key] = node
	}
	// Escrow snapshots that no live row and no explicit bundle entry covers
	// still materialize on demand: they are the only record of those proxies
	// (e.g. a proxy-only bundle imported earlier, then referenced by an
	// account now). A snapshot whose credential identity matches exactly one
	// live row never applies over it; a snapshot over several rows with the
	// same identity is ambiguous and never picks the first row.
	escrowNode := make(map[string]*proxyGraphNode, len(storedProxies))
	for _, key := range slices.Sorted(maps.Keys(storedProxies)) {
		if _, exists := explicitNode[key]; exists {
			continue
		}
		snapshot := storedProxies[key]
		identity := proxyDataKey(snapshot)
		if ids := identityRows[identity]; len(ids) == 1 {
			escrowNode[key] = nodes[rowIdentityKey(ids[0])]
			continue
		} else if len(ids) > 1 {
			continue
		}
		name := strings.TrimSpace(snapshot.Name)
		if name == "" {
			name = proxyImportName(key)
		}
		if utf8.RuneCountInString(name) > 100 || strings.ContainsRune(name, 0) || !utf8.ValidString(name) {
			continue
		}
		snapshot.Name = name
		node := &proxyGraphNode{
			key: "escrow:" + key, proxyKey: key, identity: identity, item: snapshot,
			creatable: true, plannedName: name, fallback: snapshot.FallbackMode,
		}
		nodes[node.key] = node
		escrowNode[key] = node
	}
	// Final-state name index: explicit entries and new nodes appear under their
	// planned name; live rows renamed by an explicit entry no longer occupy their
	// previous name. A planned name claimed by several nodes makes the explicit
	// nodes claiming it invalid (they would violate the unique name key), and
	// removing those invalid nodes releases the name for backup resolution.
	finalNameNodes := make(map[string][]*proxyGraphNode, len(nodes))
	for _, node := range nodes {
		finalNameNodes[node.plannedName] = append(finalNameNodes[node.plannedName], node)
	}
	for _, key := range slices.Sorted(maps.Keys(explicitNode)) {
		node := explicitNode[key]
		if node == nil {
			continue
		}
		for _, owner := range finalNameNodes[node.plannedName] {
			if owner != node {
				node.invalid = true
			}
		}
	}
	// A backup_proxy_name resolves against nodes whose final name is unique and
	// valid. Nodes that already failed validation (duplicate name, cycle, ...)
	// are not valid targets.
	nameNodes := make(map[string]*proxyGraphNode, len(nodes))
	for _, node := range nodes {
		nameNodes[node.plannedName] = node
	}
	for _, key := range slices.Sorted(maps.Keys(nodes)) {
		node := nodes[key]
		if node.invalid {
			delete(nameNodes, node.plannedName)
		}
	}
	for _, key := range slices.Sorted(maps.Keys(explicitNode)) {
		node := explicitNode[key]
		if node == nil || node.invalid {
			continue
		}
		switch node.fallback {
		case "proxy":
			name := strings.TrimSpace(node.item.BackupProxyName)
			backup := nameNodes[name]
			if name == "" || backup == nil || backup.invalid || backup.key == node.key {
				node.invalid = true
				continue
			}
			node.backupNode = backup.key
		case "none", "direct", "":
			node.backupNode = ""
		default:
			node.invalid = true
		}
	}
	// Two live rows may share a display name only if legacy data allowed it;
	// every node on a chain whose backup edge points outside the imported set
	// is invalid.
	for _, node := range nodes {
		if node.backupNode != "" {
			if _, ok := nodes[node.backupNode]; !ok {
				node.invalid = true
			}
		}
	}
	// Validate the complete proposed graph for cycles and invalidate every
	// node on a cycle.
	for _, key := range slices.Sorted(maps.Keys(nodes)) {
		visited := map[string]bool{}
		for next := key; next != ""; {
			if visited[next] {
				for seen := next; ; {
					n := nodes[seen]
					if n == nil {
						break
					}
					n.invalid = true
					seen = n.backupNode
					if seen == next || seen == "" {
						break
					}
				}
				break
			}
			visited[next] = true
			n := nodes[next]
			if n == nil {
				break
			}
			next = n.backupNode
		}
	}
	for _, key := range rootKeys {
		if rejected[key] {
			continue
		}
		if invalidProxies[key] {
			rejected[key] = true
			continue
		}
		ids := identityRows[key]
		if len(ids) > 1 {
			rejected[key] = true
		}
	}
	// Resolve the root node for each account reference: the bundle entry key
	// wins; otherwise a key that equals a live credential identity resolves to
	// the unique live row; an escrow snapshot's own bundle key resolves to the
	// snapshot (which already points at its unique live row, if any).
	rootNode := make(map[string]*proxyGraphNode, len(rootKeys))
	for _, key := range rootKeys {
		if rejected[key] {
			continue
		}
		if node, ok := explicitNode[key]; ok {
			rootNode[key] = node
			continue
		}
		if node, ok := escrowNode[key]; ok {
			rootNode[key] = node
			continue
		}
		if node, ok := bundleKeyNodesFor(key, storedProxies, identityRows, nodes); ok {
			rootNode[key] = node
		}
	}
	// Walk each reference's chain; only chains whose every node is valid
	// survive, and only nodes on surviving chains are written.
	plan := &proxyImportPlan{nodes: nodes, roots: make(map[string]*proxyGraphNode, len(rootKeys)), rejects: rejected}
	for _, key := range rootKeys {
		root := rootNode[key]
		if root == nil {
			continue
		}
		chain := []*proxyGraphNode{}
		seen := map[string]bool{}
		ok := true
		for node := root; node != nil; {
			if seen[node.key] || node.invalid {
				ok = false
				break
			}
			seen[node.key] = true
			chain = append(chain, node)
			if node.backupNode == "" {
				break
			}
			node = nodes[node.backupNode]
		}
		if !ok {
			rejected[key] = true
			continue
		}
		plan.roots[key] = root
		for _, node := range chain {
			node.used = true
		}
	}
	for _, key := range slices.Sorted(maps.Keys(nodes)) {
		node := nodes[key]
		if !node.creatable || !node.used {
			continue
		}
		plan.writes = true
		if node.id == 0 {
			plan.creates = append(plan.creates, node)
		}
	}
	// Depth of a node in the final graph: 0 for a terminal node, larger for
	// nodes that chain to a backup. Writing targets first (ascending depth)
	// means reversing an old edge (A→B becomes B→A) never trips per-row
	// transient cycle validation.
	depth := func(node *proxyGraphNode) int {
		n := 0
		for next := node; next != nil && next.backupNode != "" && n <= len(nodes); n++ {
			next = nodes[next.backupNode]
		}
		return n
	}
	for _, node := range nodes {
		if node.explicit && node.used && node.id != 0 {
			plan.updates = append(plan.updates, node)
		}
	}
	slices.SortStableFunc(plan.updates, func(left, right *proxyGraphNode) int {
		if d := depth(left) - depth(right); d != 0 {
			return d
		}
		return left.id - right.id
	})
	return plan, nil
}

// bundleKeyNodesFor resolves a historical bundle key (the proxy_key an escrow
// snapshot or an explicit entry was stored under, e.g. a synthetic key) through
// its credential identity to the unique live row it names. A key shared by
// several live rows stays ambiguous and resolves to nothing.
func bundleKeyNodesFor(key string, storedProxies map[string]AccountDataProxy, identityRows map[string][]int, nodes map[string]*proxyGraphNode) (*proxyGraphNode, bool) {
	if snapshot, ok := storedProxies[key]; ok && snapshot.ProxyKey == key {
		if ids := identityRows[proxyDataKey(snapshot)]; len(ids) == 1 {
			return nodes[rowIdentityKey(ids[0])], true
		} else if len(ids) > 1 {
			return nil, false
		}
	}
	if ids := identityRows[key]; len(ids) == 1 {
		return nodes[rowIdentityKey(ids[0])], true
	}
	return nil, false
}

// applyAccountProxyImport writes the planned rows and enqueues the audit
// obligation in the caller's transaction.
func applyAccountProxyImport(tx *gorm.DB, plan *proxyImportPlan, authority AccountDataImportAuthority) error {
	created := map[string]int{}
	for _, node := range plan.creates {
		input := model.ProxyInput{
			Name: common.GetPointer(node.plannedName), Protocol: common.GetPointer(strings.ToLower(strings.TrimSpace(node.item.Protocol))),
			Host: common.GetPointer(strings.TrimSpace(node.item.Host)), Port: common.GetPointer(node.item.Port),
			Username: common.GetPointer(strings.TrimSpace(node.item.Username)), Password: common.GetPointer(node.item.Password),
			FallbackMode: common.GetPointer("none"), ExpiryWarnDays: common.GetPointer(7),
		}
		if node.item.ExpiryWarnDays > 0 {
			input.ExpiryWarnDays = common.GetPointer(node.item.ExpiryWarnDays)
		}
		if node.item.Status != "" {
			input.Status = common.GetPointer(node.item.Status)
		}
		if node.item.ExpiresAt != nil {
			input.ExpiresAt = common.GetPointer(*node.item.ExpiresAt)
		}
		if f := strings.TrimSpace(node.item.FallbackMode); f == "direct" {
			input.FallbackMode = common.GetPointer("direct")
		}
		row, err := model.CreateProxyTx(tx, input)
		if err != nil {
			return err
		}
		node.id = row.Id
		created[node.key] = row.Id
	}
	resolveID := func(key string) int {
		if id := created[key]; id != 0 {
			return id
		}
		if node := plan.nodes[key]; node != nil {
			return node.id
		}
		return 0
	}
	// Created rows with a fallback edge are linked once every target exists.
	for _, node := range plan.creates {
		if fallback := node.fallback; fallback == "proxy" && node.backupNode != "" {
			backupID := resolveID(node.backupNode)
			if backupID == 0 || backupID == node.id {
				return model.ErrProxyInvalid
			}
			input := model.ProxyInput{FallbackMode: common.GetPointer("proxy"), BackupProxyId: common.GetPointer(backupID)}
			if _, err := model.UpdateManagedProxyTx(tx, node.id, input); err != nil {
				return err
			}
		}
	}
	for _, node := range plan.updates {
		fallback := node.fallback
		if fallback != "direct" && fallback != "proxy" {
			fallback = "none"
		}
		warn := node.item.ExpiryWarnDays
		if warn <= 0 {
			warn = 7
		}
		input := model.ProxyInput{
			Name: common.GetPointer(node.plannedName), FallbackMode: common.GetPointer(fallback),
			ExpiryWarnDays: common.GetPointer(warn), ExpiresAt: common.GetPointer(int64(0)),
			BackupProxyId: common.GetPointer(0),
		}
		// An absent status keeps the row's current status; the field is nil
		// so the model leaves it untouched.
		if node.item.Status != "" {
			input.Status = common.GetPointer(node.item.Status)
		}
		if node.item.ExpiresAt != nil {
			input.ExpiresAt = node.item.ExpiresAt
		}
		if fallback == "proxy" && node.backupNode != "" {
			backupID := resolveID(node.backupNode)
			if backupID == 0 || backupID == node.id {
				return model.ErrProxyInvalid
			}
			input.BackupProxyId = common.GetPointer(backupID)
		}
		if _, err := model.UpdateManagedProxyTx(tx, node.id, input); err != nil {
			return err
		}
	}
	if _, err := model.EnqueueAuditEventTx(tx, authority.Audit); err != nil {
		return model.ErrProxyStorage
	}
	return nil
}

// authorizeAccountDataProxyWrites rechecks the proxy management authority inside
// the write transaction: a live root browser session, the same rule the proxy
// management import enforces, and an audit obligation to commit with the rows.
func authorizeAccountDataProxyWrites(tx *gorm.DB, authority AccountDataImportAuthority) error {
	if authority.Audit.EventId == "" {
		return model.ErrUserSessionInactive
	}
	return authorizeAccountDataProxySession(tx, authority.Identity)
}

func authorizeAccountDataProxySession(tx *gorm.DB, identity model.AuthSessionIdentity) error {
	if identity.UserID <= 0 || identity.SessionID == "" {
		return model.ErrUserSessionInactive
	}
	if _, personalToken := model.ParseAccessTokenSessionID(identity.SessionID); personalToken {
		return model.ErrUserSessionInactive
	}
	if err := model.ValidateAuthSessionWithTx(tx, identity); err != nil {
		if errors.Is(err, model.ErrUserSessionInactive) {
			return model.ErrUserSessionInactive
		}
		return model.ErrProxyStorage
	}
	var actor model.User
	if tx.Select("id", "role").First(&actor, identity.UserID).Error != nil || actor.Role != common.RoleRootUser {
		return model.ErrUserSessionInactive
	}
	return nil
}

func rowIdentityKey(id int) string { return fmt.Sprintf("row:%d", id) }

func ExportAccountData(ctx context.Context, ids []int) (*AccountDataPayload, error) {
	payload := &AccountDataPayload{Type: "sub2api-data", Version: 1, ExportedAt: time.Now().UTC().Format(time.RFC3339), Proxies: []AccountDataProxy{}, Accounts: []AccountDataAccount{}}
	if len(ids) == 0 || len(ids) > 1000 {
		return nil, model.ErrAccountInvalid
	}
	type exportedAccount struct {
		item         AccountDataAccount
		stateProxies []AccountDataProxy
		boundKey     *string
		pending      bool
	}
	exported := make([]exportedAccount, 0, len(ids))
	// Pass one collects every live binding and its complete backup chain. Live
	// rows always take precedence over historical snapshots by resolved
	// credential identity, not by the raw key string: a pending legacy account
	// holding an old alias snapshot of the same credential identity must not
	// shadow or duplicate the current row's name, status or fallback.
	seen := make(map[string]bool)
	for _, id := range slices.Compact(slices.Sorted(slices.Values(ids))) {
		account, err := model.GetAccount(ctx, id)
		if err != nil {
			return nil, err
		}
		credentials, err := account.OpenCredentials()
		if err != nil {
			return nil, err
		}
		raw, err := account.OpenImportData()
		if err != nil {
			return nil, err
		}
		var state AccountImportState
		if len(raw) > 0 && common.Unmarshal(raw, &state) != nil {
			clear(raw)
			return nil, common.ErrSecretBoxInvalid
		}
		clear(raw)
		item := state.Account
		item.Name, item.Platform, item.Type = account.Name, account.Platform, account.Type
		item.Concurrency, item.Priority = account.Concurrency, account.Priority
		if account.Weight != 0 || item.Weight != nil || account.ImportData == "" {
			weight := account.Weight
			item.Weight = &weight
		}
		item.Credentials = credentials
		if account.Notes != "" || item.Notes != nil {
			item.Notes = &account.Notes
		}
		if account.RateMultiplier != 1 || item.RateMultiplier != nil || account.ImportData == "" {
			item.RateMultiplier = &account.RateMultiplier
		}
		if account.ExpiresAt != 0 || item.ExpiresAt != nil {
			item.ExpiresAt = &account.ExpiresAt
		}
		if !account.AutoPauseOnExpired || item.AutoPauseOnExpired != nil || account.ImportData == "" {
			item.AutoPauseOnExpired = &account.AutoPauseOnExpired
		}
		if common.UnmarshalJsonStr(account.Extra, &item.Extra) != nil {
			return nil, common.ErrSecretBoxInvalid
		}
		entry := exportedAccount{item: item, stateProxies: state.Proxies}
		switch {
		case account.ProxyId != nil && *account.ProxyId > 0 && model.DB != nil:
			primary, chain, err := exportBoundProxy(ctx, *account.ProxyId, map[int]bool{})
			if err != nil {
				return nil, err
			}
			for _, proxy := range chain {
				identity := proxyDataKey(proxy)
				if seen[identity] {
					continue
				}
				seen[identity] = true
				payload.Proxies = append(payload.Proxies, proxy)
			}
			entry.boundKey = common.GetPointer(proxyDataKey(primary))
		case model.AccountProxyUnbound(account):
			// Explicitly unbound accounts keep no proxy reference, and their
			// historical snapshot is not resurrected.
			entry.item.ProxyKey = nil
		case item.ProxyKey != nil && *item.ProxyKey != "":
			// Still-pending legacy account: no live binding. Its snapshot is
			// added in pass two only for identities no live row exported.
			entry.pending = true
		}
		exported = append(exported, entry)
	}
	for i := range exported {
		entry := &exported[i]
		if entry.boundKey != nil {
			entry.item.ProxyKey = entry.boundKey
		}
		if entry.pending {
			resolvedKey := ""
			for _, proxy := range entry.stateProxies {
				identity := proxyDataKey(proxy)
				if !seen[identity] {
					seen[identity] = true
					payload.Proxies = append(payload.Proxies, proxy)
				}
				if resolvedKey == "" && entry.item.ProxyKey != nil && proxy.ProxyKey == *entry.item.ProxyKey {
					resolvedKey = identity
				}
			}
			if resolvedKey != "" {
				entry.item.ProxyKey = common.GetPointer(resolvedKey)
			}
		}
		payload.Accounts = append(payload.Accounts, entry.item)
	}
	return payload, nil
}

func exportBoundProxy(ctx context.Context, id int, visited map[int]bool) (AccountDataProxy, []AccountDataProxy, error) {
	if visited[id] {
		return AccountDataProxy{}, nil, model.ErrProxyInvalid
	}
	visited[id] = true
	bound, err := model.GetProxy(ctx, id)
	if err != nil {
		return AccountDataProxy{}, nil, err
	}
	if bound.NodeId != nil {
		return AccountDataProxy{}, nil, model.ErrProxyInvalid
	}
	password, err := bound.OpenPassword()
	if err != nil {
		return AccountDataProxy{}, nil, common.ErrSecretBoxInvalid
	}
	key := fmt.Sprintf("%s|%s|%d|%s|%s", bound.Protocol, bound.Host, bound.Port, strings.TrimSpace(bound.Username), strings.TrimSpace(string(password)))
	proxy := AccountDataProxy{
		ProxyKey: key, Name: bound.Name, Protocol: bound.Protocol, Host: bound.Host, Port: bound.Port,
		Username: bound.Username, Password: string(password), Status: bound.Status,
		FallbackMode: bound.FallbackMode, ExpiryWarnDays: bound.ExpiryWarnDays,
	}
	clear(password)
	if bound.ExpiresAt > 0 {
		value := bound.ExpiresAt
		proxy.ExpiresAt = &value
	}
	chain := []AccountDataProxy{proxy}
	if bound.FallbackMode == "proxy" {
		if bound.BackupProxyId == nil {
			return AccountDataProxy{}, nil, model.ErrProxyInvalid
		}
		backup, backupChain, err := exportBoundProxy(ctx, *bound.BackupProxyId, visited)
		if err != nil {
			return AccountDataProxy{}, nil, err
		}
		proxy.BackupProxyName = backup.Name
		chain[0] = proxy
		chain = append(chain, backupChain...)
	}
	return proxy, chain, nil
}
