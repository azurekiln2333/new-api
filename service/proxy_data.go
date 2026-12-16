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

// proxyDataKey is the credential identity of a proxy: protocol, host, port,
// username and password, trimmed exactly like the account importer builds it.
func proxyDataKey(proxy AccountDataProxy) string {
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
	return fmt.Sprintf("%s|%s|%d|%s|%s", proxy.Protocol, proxy.Host, proxy.Port,
		strings.TrimSpace(proxy.Username), strings.TrimSpace(string(password))), nil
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
		if item.ProxyKey == "" {
			item.ProxyKey = proxyDataKey(item)
		}
		if item.ProxyKey != proxyDataKey(item) || !slices.Contains([]string{"http", "https", "socks5", "socks5h"}, item.Protocol) ||
			item.Host == "" || len(item.Host) > 255 || item.Port < 1 || item.Port > 65535 ||
			len(item.Username) > 255 || len(item.Password) > 8192 ||
			item.ExpiresAt != nil && (*item.ExpiresAt < 0 || *item.ExpiresAt > 253402300799) ||
			!slices.Contains([]string{"", "active", "inactive", "disabled", "expired"}, item.Status) ||
			!slices.Contains([]string{"", "none", "direct", "proxy"}, item.FallbackMode) || item.ExpiryWarnDays < 0 || item.ExpiryWarnDays > 36500 {
			return result, model.ErrProxyInvalid
		}
		if item.Name == "" {
			item.Name = proxyImportName(item.ProxyKey)
		}
		if len(item.Name) > 100 || strings.ContainsRune(item.Name, '\x00') {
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
		if item.ExpiryWarnDays == 0 {
			item.ExpiryWarnDays = 7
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
		byID := make(map[int]model.Proxy, len(stored)+len(uniqueIncoming))
		byNameID := make(map[string]int, len(stored)+len(uniqueIncoming))
		byKeyID := make(map[string]int, len(stored)+len(uniqueIncoming))
		backupGraph := make(map[int]int, len(stored)+len(uniqueIncoming))
		for i := range stored {
			row := stored[i]
			key, err := storedProxyDataKey(&row)
			if err != nil {
				return err
			}
			byID[row.Id], byKeyID[key] = row, row.Id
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
				row := byID[id]
				if row.Name != item.Name {
					return model.ErrProxyConflict
				}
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
				ExpiresAt: common.GetPointer(expires), FallbackMode: common.GetPointer(fallback), ExpiryWarnDays: common.GetPointer(item.ExpiryWarnDays),
			})
			if err != nil {
				return err
			}
			byID[row.Id], byNameID[item.Name], byKeyID[item.ProxyKey] = *row, row.Id, row.Id
			incomingByNameID[item.Name] = row.Id
			result.ProxyCreated++
		}
		updates := make(map[int]model.ProxyInput, len(uniqueIncoming))
		for _, item := range uniqueIncoming {
			id := incomingByNameID[item.Name]
			input := model.ProxyInput{
				Status: common.GetPointer(item.Status), ExpiresAt: common.GetPointer(int64(0)),
				FallbackMode: common.GetPointer(item.FallbackMode), ExpiryWarnDays: common.GetPointer(item.ExpiryWarnDays),
			}
			if item.ExpiresAt != nil {
				input.ExpiresAt = item.ExpiresAt
			}
			if item.BackupProxyName == "" {
				input.BackupProxyId = common.GetPointer(0)
			} else {
				backupID, exists := byNameID[item.BackupProxyName]
				if !exists {
					return model.ErrProxyInvalid
				}
				input.BackupProxyId = common.GetPointer(backupID)
			}
			backupGraph[id] = *input.BackupProxyId
			updates[id] = input
		}
		// Validate the complete proposed graph before updating any existing row,
		// including removed edges and chains through proxies outside this import.
		// Apply targets first so per-row validation never sees a temporary cycle
		// while reversing an edge. Each imported row still needs only one update.
		validated := make(map[int]bool, len(backupGraph))
		updateOrder := make([]int, 0, len(updates))
		for _, start := range slices.Sorted(maps.Keys(backupGraph)) {
			visited := make(map[int]bool)
			var chain []int
			for id := start; id != 0 && !validated[id]; id = backupGraph[id] {
				if visited[id] {
					return model.ErrProxyInvalid
				}
				visited[id] = true
				chain = append(chain, id)
			}
			for i := len(chain) - 1; i >= 0; i-- {
				id := chain[i]
				validated[id] = true
				if _, incoming := updates[id]; incoming {
					updateOrder = append(updateOrder, id)
				}
			}
		}
		for _, id := range updateOrder {
			if _, err := model.UpdateManagedProxyTx(tx, id, updates[id]); err != nil {
				return err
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
			ProxyKey: fmt.Sprintf("%s|%s|%d|%s|%s", row.Protocol, row.Host, row.Port, strings.TrimSpace(row.Username), strings.TrimSpace(string(password))),
			Name:     row.Name, Protocol: row.Protocol, Host: row.Host, Port: row.Port,
			Username: row.Username, Password: string(password), Status: row.Status,
			FallbackMode: row.FallbackMode, ExpiryWarnDays: row.ExpiryWarnDays,
		}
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
