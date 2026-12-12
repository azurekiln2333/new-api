package service

import (
	"cmp"
	"slices"
	"time"

	"github.com/QuantumNous/new-api/model"
)

// AccountPoolCandidates is the pure pre-admission filter and ordering boundary
// for a channel's bound account snapshot. Global channel-pool and account
// concurrency admission belongs to the shared lease API, never this list.
func AccountPoolCandidates(accounts []model.Account, boundAccountIDs []int, platform string, now time.Time) []model.Account {
	if platform != "anthropic" && platform != "openai" || len(accounts) == 0 || len(boundAccountIDs) == 0 {
		return nil
	}
	bound := make(map[int]struct{}, len(boundAccountIDs))
	for _, accountID := range boundAccountIDs {
		if accountID > 0 {
			bound[accountID] = struct{}{}
		}
	}
	if len(bound) == 0 {
		return nil
	}

	unixNow := now.Unix()
	candidates := make([]model.Account, 0, min(len(accounts), len(bound)))
	for _, account := range accounts {
		if _, allowed := bound[account.Id]; !allowed || account.DeletedAt.Valid ||
			account.Platform != platform || account.Status != "active" || !account.Schedulable {
			continue
		}
		if platform == "anthropic" {
			if account.Type != "oauth" && account.Type != "setup-token" {
				continue
			}
		} else if account.Type != "oauth" {
			continue
		}
		if account.ExpiresAt > 0 && account.ExpiresAt <= unixNow ||
			account.RateLimitResetAt > unixNow || account.OverloadUntil > unixNow || account.TempUnschedulableUntil > unixNow {
			continue
		}
		if account.ProxyId != nil {
			proxyID := *account.ProxyId
			account.ProxyId = &proxyID
		}
		candidates = append(candidates, account)
		delete(bound, account.Id)
	}

	slices.SortStableFunc(candidates, func(left, right model.Account) int {
		if order := cmp.Compare(left.Priority, right.Priority); order != 0 {
			return order
		}
		if left.LastUsedAt == 0 && right.LastUsedAt != 0 {
			return -1
		}
		if left.LastUsedAt != 0 && right.LastUsedAt == 0 {
			return 1
		}
		if order := cmp.Compare(left.LastUsedAt, right.LastUsedAt); order != 0 {
			return order
		}
		return cmp.Compare(left.Id, right.Id)
	})
	return candidates
}
