package dto

import (
	"errors"
	"slices"
)

const (
	MaxChannelPoolAccounts = 1000
	MaxChannelPoolPriority = 1_000_000
	MaxChannelPoolWeight   = 1_000_000
)

var ErrChannelAccountPoolInvalid = errors.New("Invalid account pool configuration")

// ChannelAccountPool is configuration, not evidence that an account was used.
// AccountIDs retains the original binding contract; Bindings adds local overrides.
type ChannelAccountPool struct {
	Platform   string                  `json:"platform"`
	AccountIDs []int                   `json:"account_ids,omitempty"`
	Bindings   []ChannelAccountBinding `json:"bindings,omitempty"`
}

type ChannelAccountBinding struct {
	AccountID int   `json:"account_id"`
	Priority  *int  `json:"priority,omitempty"`
	Weight    *int  `json:"weight,omitempty"`
	Enabled   *bool `json:"enabled,omitempty"`
}

// NormalizedBindings returns the sorted union without mutating or borrowing the
// caller's pointers. Overlap between the two lists is valid; duplicates within
// either list are invalid. Missing overrides retain inheritance, including nil
// versus explicitly zero/false values.
func (pool *ChannelAccountPool) NormalizedBindings() ([]ChannelAccountBinding, error) {
	if pool == nil {
		return nil, nil
	}
	if pool.Platform != "anthropic" && pool.Platform != "openai" ||
		len(pool.AccountIDs) > MaxChannelPoolAccounts || len(pool.Bindings) > MaxChannelPoolAccounts {
		return nil, ErrChannelAccountPoolInvalid
	}
	bindings := make(map[int]ChannelAccountBinding, len(pool.AccountIDs)+len(pool.Bindings))
	for _, id := range pool.AccountIDs {
		if id <= 0 {
			return nil, ErrChannelAccountPoolInvalid
		}
		if _, duplicate := bindings[id]; duplicate {
			return nil, ErrChannelAccountPoolInvalid
		}
		bindings[id] = ChannelAccountBinding{AccountID: id}
	}
	seen := make(map[int]bool, len(pool.Bindings))
	for _, binding := range pool.Bindings {
		if binding.AccountID <= 0 || seen[binding.AccountID] ||
			binding.Priority != nil && (*binding.Priority < 0 || *binding.Priority > MaxChannelPoolPriority) ||
			binding.Weight != nil && (*binding.Weight < 0 || *binding.Weight > MaxChannelPoolWeight) {
			return nil, ErrChannelAccountPoolInvalid
		}
		seen[binding.AccountID] = true
		if binding.Priority != nil {
			value := *binding.Priority
			binding.Priority = &value
		}
		if binding.Weight != nil {
			value := *binding.Weight
			binding.Weight = &value
		}
		if binding.Enabled != nil {
			value := *binding.Enabled
			binding.Enabled = &value
		}
		bindings[binding.AccountID] = binding
	}
	if len(bindings) == 0 || len(bindings) > MaxChannelPoolAccounts {
		return nil, ErrChannelAccountPoolInvalid
	}
	result := make([]ChannelAccountBinding, 0, len(bindings))
	for _, binding := range bindings {
		result = append(result, binding)
	}
	slices.SortFunc(result, func(left, right ChannelAccountBinding) int {
		if left.AccountID < right.AccountID {
			return -1
		}
		if left.AccountID > right.AccountID {
			return 1
		}
		return 0
	})
	return result, nil
}
