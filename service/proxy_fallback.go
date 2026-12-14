// Proxy expiry fallback semantics adapted from github.com/Wei-Shaw/sub2api.
// Copyright (c) 2026 Wesley Liddick
// SPDX-License-Identifier: LGPL-3.0-or-later
package service

import (
	"context"

	"github.com/QuantumNous/new-api/model"
)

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

// ApplyExpiredProxyFallbacks runs under the existing system task lease. An
// unreadable backup leaves its accounts in place without blocking other sources.
func ApplyExpiredProxyFallbacks(ctx context.Context, now int64) (int, error) {
	const pageSize = 100
	var after, changed int
	var firstErr error
	for {
		var ids []int
		bound := model.DB.WithContext(ctx).Model(&model.Account{}).Select("proxy_id").Where("proxy_id IS NOT NULL")
		err := model.DB.WithContext(ctx).Model(&model.Proxy{}).
			Where("id > ? AND expires_at > 0 AND expires_at <= ? AND fallback_mode IN ?", after, now, []string{"proxy", "direct"}).
			Where("id IN (?)", bound).Order("id").Limit(pageSize).Pluck("id", &ids).Error
		if err != nil {
			return changed, model.ErrProxyStorage
		}
		for _, id := range ids {
			cursor := 0
			for {
				if err := ctx.Err(); err != nil {
					return changed, err
				}
				next, count, err := model.ApplyProxyExpiryBatch(ctx, id, cursor, now, ResolveProxyFallbackTarget)
				if err != nil && firstErr == nil {
					firstErr = err
				}
				changed += count
				if next == 0 {
					break
				}
				cursor = next
			}
		}
		if len(ids) < pageSize {
			return changed, firstErr
		}
		after = ids[len(ids)-1]
	}
}
