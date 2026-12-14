// Proxy migration payload behavior adapted from github.com/Wei-Shaw/sub2api.
// Copyright (c) 2026 Wesley Liddick
// SPDX-License-Identifier: LGPL-3.0-or-later
package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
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

// ProxyDataPayload is the sub2api DataPayload shape restricted to proxies. The
// accounts slice stays present-and-empty so an unchanged sub2api file cannot be
// mistaken for an account import.
type ProxyDataPayload struct {
	Type       string               `json:"type,omitempty"`
	Version    int                  `json:"version,omitempty"`
	ExportedAt string               `json:"exported_at"`
	Proxies    []AccountDataProxy   `json:"proxies"`
	Accounts   []AccountDataAccount `json:"accounts"`
}

// Preserve sub2api's original wire key for unambiguous rows. A separate
// namespace keeps separators and significant credential whitespace lossless.
func proxyDataKey(proxy AccountDataProxy) string {
	if strings.Contains(proxy.Host, "|") || strings.Contains(proxy.Username, "|") || strings.Contains(proxy.Password, "|") ||
		proxy.Username != strings.TrimSpace(proxy.Username) || proxy.Password != strings.TrimSpace(proxy.Password) {
		return fmt.Sprintf("v2:%s|%q|%d|%q|%q", proxy.Protocol, proxy.Host, proxy.Port, proxy.Username, proxy.Password)
	}
	return legacyProxyDataKey(proxy)
}

func legacyProxyDataKey(proxy AccountDataProxy) string {
	return fmt.Sprintf("%s|%s|%d|%s|%s", strings.TrimSpace(proxy.Protocol), strings.TrimSpace(proxy.Host), proxy.Port,
		strings.TrimSpace(proxy.Username), strings.TrimSpace(proxy.Password))
}

// proxyImportName is the deterministic display name for a proxy that arrived
// without one, so re-importing the same file reuses the same row.
func proxyImportName(key string) string {
	digest := sha256.Sum256([]byte(key))
	return "Imported proxy " + hex.EncodeToString(digest[:8])
}

// storedProxyDataKey recomputes the identity from the decrypted stored row so a
// re-import matches an existing proxy even though only the envelope is stored.
func storedProxyDataKey(proxy *model.Proxy) (string, error) {
	password, err := proxy.OpenPassword()
	if err != nil {
		return "", common.ErrSecretBoxInvalid
	}
	defer clear(password)
	return proxyDataKey(AccountDataProxy{Protocol: proxy.Protocol, Host: proxy.Host, Port: proxy.Port,
		Username: proxy.Username, Password: string(password)}), nil
}

// ImportManagedProxyData imports only proxy rows from the sub2api DataPayload.
// Credential envelopes, backup references, cycle checks and the audit event all
// commit in one transaction, so a rejected file leaves no partial inventory.
func ImportManagedProxyData(ctx context.Context, payload ProxyDataPayload, identity model.AuthSessionIdentity, audit model.AuditEventDraft) (AccountDataImportResult, error) {
	result := AccountDataImportResult{Errors: []AccountDataImportError{}}
	if (payload.Type != "" && payload.Type != "sub2api-data" && payload.Type != "sub2api-bundle") ||
		(payload.Version != 0 && payload.Version != 1) || payload.Proxies == nil || payload.Accounts == nil ||
		len(payload.Proxies) > 1000 || len(payload.Accounts) != 0 || identity.UserID <= 0 || audit.EventId == "" {
		return result, model.ErrProxyInvalid
	}
	incomingByKey := make(map[string]AccountDataProxy, len(payload.Proxies))
	incomingByName := make(map[string]AccountDataProxy, len(payload.Proxies))
	for _, item := range payload.Proxies {
		item.Protocol = strings.ToLower(strings.TrimSpace(item.Protocol))
		item.Host = strings.TrimSpace(item.Host)
		item.Name = strings.TrimSpace(item.Name)
		item.ProxyKey = strings.TrimSpace(item.ProxyKey)
		key := proxyDataKey(item)
		if item.ProxyKey != "" && item.ProxyKey != key && item.ProxyKey != legacyProxyDataKey(item) {
			return result, model.ErrProxyInvalid
		}
		item.ProxyKey = key
		if item.ExpiryWarnDays == nil {
			item.ExpiryWarnDays = common.GetPointer(7)
		}
		if !slices.Contains([]string{"http", "https", "socks5", "socks5h"}, item.Protocol) ||
			item.Host == "" || len(item.Host) > 255 || item.Port < 1 || item.Port > 65535 ||
			len(item.Username) > 255 || len(item.Password) > 8192 ||
			item.ExpiresAt != nil && (*item.ExpiresAt < 0 || *item.ExpiresAt > 253402300799) ||
			!slices.Contains([]string{"", "active", "inactive", "disabled", "expired"}, item.Status) ||
			!slices.Contains([]string{"", "none", "direct", "proxy"}, item.FallbackMode) || *item.ExpiryWarnDays < 0 || *item.ExpiryWarnDays > 36500 {
			return result, model.ErrProxyInvalid
		}
		if item.Name == "" {
			item.Name = proxyImportName(item.ProxyKey)
		}
		if !utf8.ValidString(item.Name) || utf8.RuneCountInString(item.Name) > 100 || strings.ContainsRune(item.Name, '\x00') {
			return result, model.ErrProxyInvalid
		}
		// sub2api distinguishes inactive from expired; both map onto the
		// management status the proxy table stores.
		if item.Status == "inactive" || item.Status == "expired" {
			item.Status = "disabled"
		}
		if item.Status == "" {
			item.Status = "active"
		}
		if item.FallbackMode == "" {
			item.FallbackMode = "none"
		}
		// A backup name only makes sense in proxy fallback mode, and proxy mode
		// without a name would silently fall back to direct.
		if (item.BackupProxyName != "") != (item.FallbackMode == "proxy") {
			return result, model.ErrProxyInvalid
		}
		if previous, exists := incomingByKey[item.ProxyKey]; exists {
			if previous.Name != item.Name || previous.BackupProxyName != item.BackupProxyName || previous.FallbackMode != item.FallbackMode {
				return result, model.ErrProxyInvalid
			}
			result.ProxyReused++
			continue
		}
		if previous, exists := incomingByName[item.Name]; exists && previous.ProxyKey != item.ProxyKey {
			return result, model.ErrProxyInvalid
		}
		incomingByKey[item.ProxyKey] = item
		incomingByName[item.Name] = item
	}
	if len(incomingByKey) == 0 {
		err := model.ProxyManagementTransaction(ctx, func(tx *gorm.DB) error {
			if err := model.ValidateAuthSessionWithTx(tx, identity); err != nil {
				return model.ErrUserSessionInactive
			}
			var actor model.User
			if tx.Select("id", "role").First(&actor, identity.UserID).Error != nil || actor.Role != common.RoleRootUser {
				return model.ErrUserSessionInactive
			}
			if _, err := model.EnqueueAuditEventTx(tx, audit); err != nil {
				return model.ErrProxyStorage
			}
			return nil
		})
		return result, err
	}

	incomingByNameID := make(map[string]int, len(incomingByName))
	uniqueIncoming := make([]AccountDataProxy, 0, len(incomingByKey))
	for _, item := range incomingByKey {
		uniqueIncoming = append(uniqueIncoming, item)
	}
	// A stable creation order keeps driver-generated IDs reproducible for the
	// same file, which matters when a backup references a later row.
	slices.SortFunc(uniqueIncoming, func(left, right AccountDataProxy) int { return strings.Compare(left.ProxyKey, right.ProxyKey) })

	err := model.ProxyManagementTransaction(ctx, func(tx *gorm.DB) error {
		if err := model.ValidateAuthSessionWithTx(tx, identity); err != nil {
			return model.ErrUserSessionInactive
		}
		var actor model.User
		if tx.Select("id", "role").First(&actor, identity.UserID).Error != nil || actor.Role != common.RoleRootUser {
			return model.ErrUserSessionInactive
		}
		var stored []model.Proxy
		if tx.Find(&stored).Error != nil {
			return model.ErrProxyStorage
		}
		byNameID := make(map[string]int, len(stored)+len(uniqueIncoming))
		byKeyID := make(map[string]int, len(stored)+len(uniqueIncoming))
		backupGraph := make(map[int]int, len(stored)+len(uniqueIncoming))
		for i := range stored {
			row := stored[i]
			key, err := storedProxyDataKey(&row)
			if err != nil {
				return err
			}
			byKeyID[key] = row.Id
			if previous, exists := byNameID[row.Name]; exists && previous != row.Id {
				return model.ErrProxyConflict
			}
			byNameID[row.Name] = row.Id
			if row.BackupProxyId != nil {
				backupGraph[row.Id] = *row.BackupProxyId
			}
		}
		for _, item := range uniqueIncoming {
			if err := ctx.Err(); err != nil {
				return err
			}
			if id, exists := byKeyID[item.ProxyKey]; exists {
				if existing, collision := byNameID[item.Name]; collision && existing != id {
					return model.ErrProxyConflict
				}
				// Resolve backup references by the file's alias without renaming the stored row.
				byNameID[item.Name] = id
				incomingByNameID[item.Name] = id
				result.ProxyReused++
				continue
			}
			if _, collision := byNameID[item.Name]; collision {
				return model.ErrProxyConflict
			}
			expires := int64(0)
			if item.ExpiresAt != nil {
				expires = *item.ExpiresAt
			}
			// Create the row without its backup edge: the target may be created
			// later in this same loop, and the edge is written once all rows exist.
			fallback := item.FallbackMode
			if fallback == "proxy" {
				fallback = "none"
			}
			row, err := model.CreateProxyTx(tx, model.ProxyInput{
				Name: common.GetPointer(item.Name), Protocol: common.GetPointer(item.Protocol), Host: common.GetPointer(item.Host), Port: common.GetPointer(item.Port),
				Username: common.GetPointer(item.Username), Password: common.GetPointer(item.Password), Status: common.GetPointer(item.Status),
				ExpiresAt: common.GetPointer(expires), FallbackMode: common.GetPointer(fallback), ExpiryWarnDays: item.ExpiryWarnDays,
			})
			if err != nil {
				return err
			}
			byNameID[item.Name], byKeyID[item.ProxyKey] = row.Id, row.Id
			incomingByNameID[item.Name] = row.Id
			result.ProxyCreated++
		}
		for _, item := range uniqueIncoming {
			id := incomingByNameID[item.Name]
			input := model.ProxyInput{
				Status: common.GetPointer(item.Status), ExpiresAt: common.GetPointer(int64(0)),
				FallbackMode: common.GetPointer(item.FallbackMode), ExpiryWarnDays: item.ExpiryWarnDays,
			}
			if item.ExpiresAt != nil {
				input.ExpiresAt = item.ExpiresAt
			}
			if item.BackupProxyName == "" {
				input.BackupProxyId = common.GetPointer(0)
				delete(backupGraph, id)
			} else {
				backupID, exists := byNameID[item.BackupProxyName]
				if !exists {
					return model.ErrProxyInvalid
				}
				input.BackupProxyId = common.GetPointer(backupID)
				backupGraph[id] = backupID
			}
			if _, err := model.UpdateManagedProxyTx(tx, id, input); err != nil {
				return err
			}
		}
		// A cycle would make the expiry fallback walk forever; reject the whole
		// file rather than leaving a closed loop in the backup graph.
		for start := range backupGraph {
			visited := make(map[int]bool)
			for id := start; id != 0; id = backupGraph[id] {
				if visited[id] {
					return model.ErrProxyInvalid
				}
				visited[id] = true
			}
		}
		if _, err := model.EnqueueAuditEventTx(tx, audit); err != nil {
			return model.ErrProxyStorage
		}
		return nil
	})
	if err != nil {
		return AccountDataImportResult{}, err
	}
	return result, nil
}

// ExportManagedProxyData writes the selected proxies plus their complete backup
// chain. The export is the only response that may contain clear credentials, and
// the controller gates it behind a consumed `export` proof.
func ExportManagedProxyData(ctx context.Context, ids []int) (*ProxyDataPayload, error) {
	if len(ids) == 0 || len(ids) > 1000 || slices.ContainsFunc(ids, func(id int) bool { return id <= 0 }) {
		return nil, model.ErrProxyInvalid
	}
	if model.DB == nil {
		return nil, model.ErrProxyStorage
	}
	var stored []model.Proxy
	if model.DB.WithContext(ctx).Find(&stored).Error != nil {
		return nil, model.ErrProxyStorage
	}
	byID := make(map[int]model.Proxy, len(stored))
	byName := make(map[string]int, len(stored))
	for _, row := range stored {
		byID[row.Id] = row
		if previous, exists := byName[row.Name]; exists && previous != row.Id {
			return nil, model.ErrProxyConflict
		}
		byName[row.Name] = row.Id
	}
	selected := make(map[int]bool, len(ids))
	for _, id := range ids {
		selected[id] = true
	}
	for _, id := range ids {
		row, exists := byID[id]
		if !exists {
			return nil, gorm.ErrRecordNotFound
		}
		visited := make(map[int]bool)
		for {
			if visited[row.Id] {
				return nil, model.ErrProxyConflict
			}
			visited[row.Id] = true
			// A node-backed listener is infrastructure, not portable proxy data:
			// exporting it would either leak the mihomo credential or produce a
			// file the importer rejects.
			if row.NodeId != nil {
				return nil, model.ErrProxyInvalid
			}
			if row.BackupProxyId == nil {
				break
			}
			if len(selected) >= 1000 && !selected[*row.BackupProxyId] {
				return nil, model.ErrProxyInvalid
			}
			selected[*row.BackupProxyId] = true
			next, exists := byID[*row.BackupProxyId]
			if !exists {
				return nil, model.ErrProxyConflict
			}
			row = next
		}
	}
	ordered := slices.Collect(maps.Keys(selected))
	slices.Sort(ordered)
	nameByID := make(map[int]string, len(ordered))
	for _, id := range ordered {
		nameByID[id] = byID[id].Name
	}
	payload := &ProxyDataPayload{
		Type: "sub2api-data", Version: 1, ExportedAt: time.Now().UTC().Format(time.RFC3339),
		Proxies: make([]AccountDataProxy, 0, len(ordered)), Accounts: []AccountDataAccount{},
	}
	for _, id := range ordered {
		row := byID[id]
		password, err := row.OpenPassword()
		if err != nil {
			return nil, common.ErrSecretBoxInvalid
		}
		item := AccountDataProxy{
			Name: row.Name, Protocol: row.Protocol, Host: row.Host, Port: row.Port,
			Username: row.Username, Password: string(password), Status: row.Status,
			FallbackMode: row.FallbackMode, ExpiryWarnDays: common.GetPointer(row.ExpiryWarnDays),
		}
		item.ProxyKey = proxyDataKey(item)
		clear(password)
		if row.ExpiresAt > 0 {
			value := row.ExpiresAt
			item.ExpiresAt = &value
		}
		if row.BackupProxyId != nil {
			item.BackupProxyName = nameByID[*row.BackupProxyId]
		}
		payload.Proxies = append(payload.Proxies, item)
	}
	return payload, nil
}
