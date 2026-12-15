package service

import (
	"cmp"
	"slices"
	"time"

	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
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

// AccountPoolCandidate retains the account's own defaults separately from this
// channel's resolved scheduling policy. It is neither a credential nor a lease.
type AccountPoolCandidate struct {
	Account  model.Account
	Priority int
	Weight   int
}

func AccountPoolBoundCandidates(accounts []model.Account, pool *dto.ChannelAccountPool, now time.Time) ([]AccountPoolCandidate, error) {
	bindings, err := pool.NormalizedBindings()
	if err != nil || pool == nil {
		return nil, err
	}
	ids := make([]int, 0, len(bindings))
	overrides := make(map[int]dto.ChannelAccountBinding, len(bindings))
	for _, binding := range bindings {
		if binding.Enabled != nil && !*binding.Enabled || binding.Weight != nil && *binding.Weight == 0 {
			continue
		}
		ids = append(ids, binding.AccountID)
		overrides[binding.AccountID] = binding
	}
	eligible := AccountPoolCandidates(accounts, ids, pool.Platform, now)
	candidates := make([]AccountPoolCandidate, 0, len(eligible))
	for _, account := range eligible {
		binding := overrides[account.Id]
		priority, weight := account.Priority, 1
		if binding.Priority != nil {
			priority = *binding.Priority
		}
		if binding.Weight != nil {
			weight = *binding.Weight
		}
		candidates = append(candidates, AccountPoolCandidate{Account: account, Priority: priority, Weight: weight})
	}
	slices.SortStableFunc(candidates, func(left, right AccountPoolCandidate) int {
		if order := cmp.Compare(left.Priority, right.Priority); order != 0 {
			return order
		}
		if order := cmp.Compare(left.Account.LastUsedAt, right.Account.LastUsedAt); order != 0 {
			return order
		}
		return cmp.Compare(left.Account.Id, right.Account.Id)
	})
	return candidates, nil
}

// DrawAccountPoolCandidate accepts an externally drawn deterministic ticket.
// Only the lowest priority tier participates; full/tried accounts must first be
// removed by the admission owner. There is no all-zero fallback.
func DrawAccountPoolCandidate(candidates []AccountPoolCandidate, ticket int) (AccountPoolCandidate, error) {
	if len(candidates) == 0 || len(candidates) > dto.MaxChannelPoolAccounts || ticket < 0 {
		return AccountPoolCandidate{}, dto.ErrChannelAccountPoolInvalid
	}
	priority := candidates[0].Priority
	for _, candidate := range candidates {
		priority = min(priority, candidate.Priority)
		if candidate.Priority < 0 || candidate.Weight < 0 || candidate.Weight > dto.MaxChannelPoolWeight {
			return AccountPoolCandidate{}, dto.ErrChannelAccountPoolInvalid
		}
	}
	total := 0
	for _, candidate := range candidates {
		if candidate.Priority == priority {
			total += candidate.Weight
		}
	}
	if ticket >= total {
		return AccountPoolCandidate{}, dto.ErrChannelAccountPoolInvalid
	}
	for _, candidate := range candidates {
		if candidate.Priority != priority {
			continue
		}
		if ticket < candidate.Weight {
			return candidate, nil
		}
		ticket -= candidate.Weight
	}
	return AccountPoolCandidate{}, dto.ErrChannelAccountPoolInvalid
}
