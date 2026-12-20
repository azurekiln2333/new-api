package dto

import (
	"fmt"
	"slices"
	"strings"
	"unicode"
)

const (
	MaxAccountPoolBindings      = 1000
	MaxAccountPoolWeight        = 1_000_000
	MaxAccountPoolPriority      = 1_000_000
	MaxAccountPoolStickySeconds = 86400
)

// AccountPoolBinding overrides only the scheduling policy of this channel.
// Nil inherits the Account default; explicit zero and false remain explicit.
type AccountPoolBinding struct {
	AccountID int       `json:"account_id"`
	Priority  *int      `json:"priority,omitempty"`
	Weight    *uint     `json:"weight,omitempty"`
	Enabled   *bool     `json:"enabled,omitempty"`
	Models    *[]string `json:"models,omitempty"`
}

// AccountPoolConfig selects explicit accounts or named account groups. A
// present bindings list, including [], supersedes legacy account_ids.
type AccountPoolConfig struct {
	Platform      string                `json:"platform"`
	AccountIDs    []int                 `json:"account_ids,omitempty"`
	Bindings      *[]AccountPoolBinding `json:"bindings,omitempty"`
	GroupNames    []string              `json:"group_names,omitempty"`
	StickySeconds *int                  `json:"sticky_seconds,omitempty"`
}

func (config *AccountPoolConfig) Validate() error {
	if config == nil {
		return nil
	}
	if config.Platform != "anthropic" && config.Platform != "openai" || len(config.AccountIDs) > MaxAccountPoolBindings || len(config.GroupNames) > 100 ||
		config.StickySeconds != nil && (*config.StickySeconds < 0 || *config.StickySeconds > MaxAccountPoolStickySeconds) {
		return fmt.Errorf("Invalid account data")
	}
	seen := make(map[int]bool, len(config.AccountIDs))
	for _, id := range config.AccountIDs {
		if id <= 0 || seen[id] {
			return fmt.Errorf("Invalid account data")
		}
		seen[id] = true
	}
	if config.Bindings != nil {
		if len(*config.Bindings) > MaxAccountPoolBindings {
			return fmt.Errorf("Invalid account data")
		}
		clear(seen)
		for _, binding := range *config.Bindings {
			if binding.AccountID <= 0 || seen[binding.AccountID] ||
				binding.Priority != nil && (*binding.Priority < 0 || *binding.Priority > MaxAccountPoolPriority) ||
				binding.Weight != nil && *binding.Weight > MaxAccountPoolWeight || binding.Models != nil && len(*binding.Models) > 256 {
				return fmt.Errorf("Invalid account data")
			}
			seen[binding.AccountID] = true
			if binding.Models != nil {
				for i, model := range *binding.Models {
					if model == "" || strings.TrimSpace(model) != model || len(model) > 255 || strings.ContainsFunc(model, unicode.IsControl) || slices.Contains((*binding.Models)[:i], model) {
						return fmt.Errorf("Invalid account data")
					}
				}
			}
		}
	}
	for i, group := range config.GroupNames {
		if group == "" || strings.TrimSpace(group) != group || len([]rune(group)) > 100 || strings.ContainsFunc(group, unicode.IsControl) || slices.Contains(config.GroupNames[:i], group) {
			return fmt.Errorf("Invalid account data")
		}
	}
	return nil
}

// EffectiveBindings returns a detached slice and never resurrects account_ids
// after an explicit bindings:[] save.
func (config AccountPoolConfig) EffectiveBindings() []AccountPoolBinding {
	var bindings []AccountPoolBinding
	if config.Bindings != nil {
		bindings = slices.Clone(*config.Bindings)
	} else {
		bindings = make([]AccountPoolBinding, 0, len(config.AccountIDs))
		for _, id := range config.AccountIDs {
			bindings = append(bindings, AccountPoolBinding{AccountID: id})
		}
	}
	for i := range bindings {
		binding := &bindings[i]
		if binding.Models != nil {
			models := slices.Clone(*binding.Models)
			binding.Models = &models
		}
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
	}
	return bindings
}
