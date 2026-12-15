package model

import (
	"context"
	"slices"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// MutateManagedProxies commits management changes with their secret-free audit
// obligation. Proof consumption is owned by the HTTP controller and never
// restored by a failed business transaction.
func MutateManagedProxies(ctx context.Context, identity AuthSessionIdentity, action string, ids []int, inputs []ProxyInput, audit AuditEventDraft) ([]Proxy, error) {
	if audit.EventId == "" || identity.UserID <= 0 || !slices.Contains([]string{"create", "update", "delete", "batch_create", "batch_delete"}, action) {
		return nil, ErrProxyInvalid
	}
	if _, pat := ParseAccessTokenSessionID(identity.SessionID); pat {
		return nil, ErrUserSessionInactive
	}
	if len(ids) > 1000 || len(inputs) > 1000 || slices.ContainsFunc(ids, func(id int) bool { return id <= 0 }) {
		return nil, ErrProxyInvalid
	}
	ids = slices.Compact(slices.Sorted(slices.Values(ids)))
	rows := make([]Proxy, 0, len(inputs))
	err := ProxyTransaction(ctx, func(tx *gorm.DB) error {
		if err := ValidateAuthSessionWithTx(tx, identity); err != nil {
			return ErrUserSessionInactive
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
			proxy, err := UpdateProxyTx(tx, ids[0], inputs[0])
			if err != nil {
				return err
			}
			rows = append(rows, *proxy)
		case "delete", "batch_delete":
			if len(ids) == 0 || len(inputs) != 0 || action == "delete" && len(ids) != 1 {
				return ErrProxyInvalid
			}
			for _, id := range ids {
				if err := DeleteProxyTx(tx, id); err != nil {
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

// SaveProxyProbeResult compares the complete network identity under a short row lock.
// A delayed test of a replaced proxy cannot publish a stale exit or quality result.
func SaveProxyProbeResult(ctx context.Context, expected *Proxy, result ProxyProbeSnapshot) error {
	if expected == nil || expected.Id <= 0 || result.CheckedAt <= 0 || result.LatencyMs < 0 || len(result.ExitIP) > 64 || len(result.Country) > 100 || len(result.CountryCode) > 8 || len(result.Region) > 100 || len(result.City) > 100 || len(result.Status) > 24 || len(result.Quality) > 24000 {
		return ErrProxyInvalid
	}
	return ProxyTransaction(ctx, func(tx *gorm.DB) error {
		var current Proxy
		if err := lockForUpdate(tx).First(&current, expected.Id).Error; err != nil {
			return ErrProxyConflict
		}
		if current.Password != expected.Password || current.Username != expected.Username || current.Protocol != expected.Protocol || current.Host != expected.Host || current.Port != expected.Port || current.Status != expected.Status || current.ExpiresAt != expected.ExpiresAt || (current.NodeId == nil) != (expected.NodeId == nil) || current.NodeId != nil && *current.NodeId != *expected.NodeId {
			return ErrProxyConflict
		}
		values := map[string]any{"last_checked_at": result.CheckedAt, "last_probe_status": result.Status, "updated_time": time.Now().Unix()}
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

// ManagedProxyAccountStats is the management summary of one proxy's account
// bindings. Active counts only the accounts the relay may currently use.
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

func ManagedProxyAccountCounts(ctx context.Context, ids []int) (map[int]int64, error) {
	counts := make(map[int]int64, len(ids))
	if len(ids) == 0 {
		return counts, nil
	}
	var rows []struct {
		ProxyId int
		Count   int64
	}
	if DB.WithContext(ctx).Model(&Account{}).Select("proxy_id, COUNT(*) AS count").Where("proxy_id IN ?", ids).Group("proxy_id").Scan(&rows).Error != nil {
		return nil, ErrProxyStorage
	}
	for _, row := range rows {
		counts[row.ProxyId] = row.Count
	}
	return counts, nil
}
