// Proxy expiry fallback semantics adapted from github.com/Wei-Shaw/sub2api.
// Copyright (c) 2026 Wesley Liddick
// SPDX-License-Identifier: LGPL-3.0-or-later
package service

import "github.com/QuantumNous/new-api/model"

// ResolveProxyFallbackTarget is a pure decision over one caller-owned snapshot.
// A disabled/expired backup may define a next hop, but is never the destination.
// false leaves the account bound (fail closed); true with nil means explicit
// direct fallback. The original account owner is retained by the persisted writer.
func ResolveProxyFallbackTarget(start model.Proxy, byID map[int]model.Proxy, now int64) (*int, bool) {
	switch start.FallbackMode {
	case "direct":
		return nil, true
	case "proxy":
		visited := map[int]bool{start.Id: true}
		current := start.BackupProxyId
		for current != nil {
			if visited[*current] {
				return nil, false
			}
			proxy, found := byID[*current]
			if !found || proxy.DeletedAt.Valid {
				return nil, false
			}
			visited[*current] = true
			if proxy.Status == "active" && !proxy.IsExpired(now) {
				id := proxy.Id
				return &id, true
			}
			switch proxy.FallbackMode {
			case "direct":
				return nil, true
			case "proxy":
				current = proxy.BackupProxyId
			default:
				return nil, false
			}
		}
	}
	return nil, false
}
