package service

import (
	"cmp"
	"slices"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
)

// AccountPoolCandidate carries the account snapshot plus channel-local
// scheduling overrides. Account fields remain the global defaults; overrides
// never mutate the Account row or another channel's binding.
type AccountPoolCandidate struct {
	Account  model.Account
	Priority int
	Weight   uint
}

// AccountPoolCandidates is the pure pre-admission filter and ordering boundary
// for a channel's bound account snapshot. Global channel-pool and account
// concurrency admission belongs to the shared lease API, never this list.
func AccountPoolCandidates(accounts []model.Account, boundAccountIDs []int, platform string, now time.Time) []model.Account {
	if platform != "anthropic" && platform != "openai" || len(accounts) == 0 || len(boundAccountIDs) == 0 {
		return nil
	}
	bound := make(map[int]struct{}, len(boundAccountIDs))
	for _, accountID := range boundAccountIDs {
		if accountID <= 0 {
			continue
		}
		if _, exists := bound[accountID]; exists {
			continue
		}
		bound[accountID] = struct{}{}
	}
	if len(bound) == 0 {
		return nil
	}

	candidates := make([]model.Account, 0, min(len(accounts), len(bound)))
	for _, account := range accounts {
		if _, allowed := bound[account.Id]; !allowed || !accountPoolAccountEligible(account, platform, now) {
			continue
		}
		if account.ProxyId != nil {
			proxyID := *account.ProxyId
			account.ProxyId = &proxyID
		}
		candidates = append(candidates, account)
		delete(bound, account.Id)
	}
	if len(candidates) == 0 {
		return nil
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

// AccountPoolCandidatesWithBindings applies explicit channel bindings. A
// present binding list is authoritative; legacy account_ids are represented by
// bindings without overrides. Scoped bindings fail closed when requestedModel
// is empty. Quota-paused affects eligibility; display metadata does not.
func AccountPoolCandidatesWithBindings(accounts []model.Account, bindings []dto.AccountPoolBinding, platform string, now time.Time, requestedModel ...string) []AccountPoolCandidate {
	if platform != "anthropic" && platform != "openai" || len(accounts) == 0 || len(bindings) == 0 || len(bindings) > dto.MaxAccountPoolBindings || len(requestedModel) > 1 {
		return nil
	}
	modelName := ""
	if len(requestedModel) == 1 {
		modelName = requestedModel[0]
	}
	byID := make(map[int]dto.AccountPoolBinding, len(bindings))
	for _, binding := range bindings {
		if binding.AccountID <= 0 ||
			binding.Priority != nil && (*binding.Priority < 0 || *binding.Priority > dto.MaxAccountPoolPriority) ||
			binding.Weight != nil && *binding.Weight > dto.MaxAccountPoolWeight || binding.Models != nil && len(*binding.Models) > 256 {
			return nil
		}
		if _, exists := byID[binding.AccountID]; exists {
			return nil
		}
		byID[binding.AccountID] = binding
	}
	if len(byID) == 0 {
		return nil
	}

	candidates := make([]AccountPoolCandidate, 0, min(len(accounts), len(byID)))
	for _, account := range accounts {
		binding, allowed := byID[account.Id]
		if !allowed || binding.Models != nil && (modelName == "" || !slices.Contains(*binding.Models, modelName)) ||
			!accountPoolAccountEligible(account, platform, now) ||
			binding.Enabled != nil && !*binding.Enabled {
			continue
		}
		priority := account.Priority
		if binding.Priority != nil {
			priority = *binding.Priority
		}
		weight := account.Weight
		if binding.Weight != nil {
			weight = *binding.Weight
		}
		if account.ProxyId != nil {
			proxyID := *account.ProxyId
			account.ProxyId = &proxyID
		}
		candidates = append(candidates, AccountPoolCandidate{Account: account, Priority: priority, Weight: weight})
		delete(byID, account.Id)
	}

	slices.SortStableFunc(candidates, func(left, right AccountPoolCandidate) int {
		if order := cmp.Compare(left.Priority, right.Priority); order != 0 {
			return order
		}
		if left.Account.LastUsedAt == 0 && right.Account.LastUsedAt != 0 {
			return -1
		}
		if left.Account.LastUsedAt != 0 && right.Account.LastUsedAt == 0 {
			return 1
		}
		if order := cmp.Compare(left.Account.LastUsedAt, right.Account.LastUsedAt); order != 0 {
			return order
		}
		return cmp.Compare(left.Account.Id, right.Account.Id)
	})
	return candidates
}

// accountPoolAccountEligible is the shared platform, account-state and cooldown
// gate for both legacy ID selection and explicit per-channel bindings.
func accountPoolAccountEligible(account model.Account, platform string, now time.Time) bool {
	if account.DeletedAt.Valid || account.Status != "active" || !account.Schedulable || account.QuotaPaused || account.Platform != platform {
		return false
	}
	if platform == "anthropic" {
		if account.Type != "oauth" && account.Type != "setup-token" {
			return false
		}
	} else if platform != "openai" || account.Type != "oauth" {
		return false
	}
	unixNow := now.Unix()
	return !(account.ExpiresAt > 0 && account.ExpiresAt <= unixNow ||
		account.RateLimitResetAt > unixNow || account.OverloadUntil > unixNow || account.TempUnschedulableUntil > unixNow)
}

// SelectWeightedAccountPoolCandidate chooses only from the lowest eligible
// priority tier. randomInt is injected for deterministic tests and may be nil
// to use the gateway's bounded random helper. Effective weight is weight+10,
// matching model.Ability routing; zero is neutral, not disabled.
func SelectWeightedAccountPoolCandidate(candidates []AccountPoolCandidate, randomInt func(int) int) (AccountPoolCandidate, bool) {
	if len(candidates) == 0 || len(candidates) > dto.MaxAccountPoolBindings {
		return AccountPoolCandidate{}, false
	}
	priority := candidates[0].Priority
	for _, candidate := range candidates {
		if candidate.Weight > dto.MaxAccountPoolWeight {
			return AccountPoolCandidate{}, false
		}
		priority = min(priority, candidate.Priority)
	}

	weightSum := uint64(0)
	for _, candidate := range candidates {
		if candidate.Priority != priority {
			continue
		}
		weightSum += uint64(candidate.Weight) + 10
	}
	// At most 1000 bindings with weight <= 1,000,000 fit a 32-bit int.
	if weightSum == 0 || weightSum > uint64(^uint(0)>>1) {
		return AccountPoolCandidate{}, false
	}
	if randomInt == nil {
		randomInt = common.GetRandomInt
	}
	pick := randomInt(int(weightSum))
	if pick < 0 || uint64(pick) >= weightSum {
		return AccountPoolCandidate{}, false
	}
	for _, candidate := range candidates {
		if candidate.Priority != priority {
			continue
		}
		weight := int(candidate.Weight) + 10
		if pick < weight {
			return candidate, true
		}
		pick -= weight
	}
	return AccountPoolCandidate{}, false
}
