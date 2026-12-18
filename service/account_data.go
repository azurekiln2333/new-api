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

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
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
}

var ErrAccountDataInvalid = errors.New("Invalid sub2api account file")

func ImportAccountData(ctx context.Context, payload AccountDataPayload) (AccountDataImportResult, error) {
	result := AccountDataImportResult{}
	if payload.Type != "" && payload.Type != "sub2api-data" && payload.Type != "sub2api-bundle" ||
		payload.Version != 0 && payload.Version != 1 || payload.Proxies == nil || payload.Accounts == nil ||
		len(payload.Proxies) > 1000 || len(payload.Accounts) > 1000 {
		return result, ErrAccountDataInvalid
	}
	if _, err := common.SealSecret(nil, "accounts/import-check"); err != nil {
		return result, err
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
	for _, item := range payload.Proxies {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		if strings.TrimSpace(item.Host) == "" || strings.ContainsRune(item.Host, '\x00') || item.Port < 1 || item.Port > 65535 ||
			!slices.Contains([]string{"http", "https", "socks5", "socks5h"}, item.Protocol) ||
			!slices.Contains([]string{"", "active", "inactive", "disabled", "expired"}, item.Status) {
			result.ProxyFailed++
			result.Errors = append(result.Errors, AccountDataImportError{Kind: "proxy", Message: "Invalid proxy data"})
			continue
		}
		if item.ProxyKey == "" {
			item.ProxyKey = fmt.Sprintf("%s|%s|%d|%s|%s", strings.TrimSpace(item.Protocol), strings.TrimSpace(item.Host), item.Port, strings.TrimSpace(item.Username), strings.TrimSpace(item.Password))
		}
		raw, err := common.Marshal(item)
		if err != nil {
			result.ProxyFailed++
			result.Errors = append(result.Errors, AccountDataImportError{Kind: "proxy", Message: "Invalid proxy data"})
			continue
		}
		previous, saved := persisted[item.ProxyKey]
		previousRaw, _ := common.Marshal(previous)
		unchanged := saved && string(previousRaw) == string(raw)
		clear(previousRaw)
		created := false
		if !unchanged {
			_, created, err = model.StoreAccountProxyEscrow(ctx, item.ProxyKey, raw)
		}
		clear(raw)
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
		storedProxies[item.ProxyKey] = item
		persisted[item.ProxyKey] = item
	}
	proxiesByName := make(map[string]AccountDataProxy, len(storedProxies))
	ambiguousNames := make(map[string]bool)
	for _, key := range slices.Sorted(maps.Keys(storedProxies)) {
		proxy := storedProxies[key]
		if proxy.Name == "" {
			continue
		}
		if previous, exists := proxiesByName[proxy.Name]; exists && previous.ProxyKey != proxy.ProxyKey {
			ambiguousNames[proxy.Name] = true
		}
		proxiesByName[proxy.Name] = proxy
	}
	for _, item := range payload.Accounts {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		if item.ProxyKey != nil && *item.ProxyKey != "" && !available[*item.ProxyKey] && !known[*item.ProxyKey] {
			result.AccountFailed++
			result.Errors = append(result.Errors, AccountDataImportError{Kind: "account", Message: "Account proxy reference was not found"})
			continue
		}
		// Retain the selected proxy and its complete backup chain, not the
		// whole uploaded bundle on every account. This also applies when the
		// primary was reused from escrow written by an earlier import.
		accountProxies := make([]AccountDataProxy, 0)
		seen := make(map[string]bool)
		var proxy AccountDataProxy
		if item.ProxyKey != nil {
			proxy = storedProxies[*item.ProxyKey]
		}
		invalidChain := false
		for proxy.ProxyKey != "" {
			if seen[proxy.ProxyKey] {
				invalidChain = true
				break
			}
			seen[proxy.ProxyKey] = true
			accountProxies = append(accountProxies, proxy)
			if proxy.BackupProxyName == "" {
				break
			}
			// A display name is not a credential identity. Reject a referenced
			// ambiguous/missing backup rather than selecting one by map order,
			// lexical key, import arrival or a changed stored account's priority.
			backup, exists := proxiesByName[proxy.BackupProxyName]
			if !exists || ambiguousNames[proxy.BackupProxyName] {
				invalidChain = true
				break
			}
			proxy = backup
		}
		if invalidChain {
			result.AccountFailed++
			result.Errors = append(result.Errors, AccountDataImportError{Kind: "account", Message: "Invalid proxy data"})
			continue
		}
		original := item
		original.Credentials, original.Extra = nil, nil
		state, err := common.Marshal(AccountImportState{Account: original, Proxies: accountProxies})
		if err != nil {
			return result, ErrAccountDataInvalid
		}
		_, err = model.CreateAccount(ctx, model.AccountInput{
			Name: &item.Name, Notes: item.Notes, Platform: &item.Platform, Type: &item.Type, Credentials: item.Credentials, Extra: item.Extra,
			Concurrency: &item.Concurrency, Priority: &item.Priority, Weight: item.Weight, RateMultiplier: item.RateMultiplier,
			ExpiresAt: item.ExpiresAt, AutoPauseOnExpired: item.AutoPauseOnExpired, ImportData: state,
		})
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

func ExportAccountData(ctx context.Context, ids []int) (*AccountDataPayload, error) {
	payload := &AccountDataPayload{Type: "sub2api-data", Version: 1, ExportedAt: time.Now().UTC().Format(time.RFC3339), Proxies: []AccountDataProxy{}, Accounts: []AccountDataAccount{}}
	if len(ids) == 0 || len(ids) > 1000 {
		return nil, model.ErrAccountInvalid
	}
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
		for _, proxy := range state.Proxies {
			if seen[proxy.ProxyKey] {
				continue
			}
			seen[proxy.ProxyKey] = true
			payload.Proxies = append(payload.Proxies, proxy)
		}
		payload.Accounts = append(payload.Accounts, item)
	}
	return payload, nil
}
