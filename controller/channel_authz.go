package controller

import (
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"slices"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/authz"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

var errAccountPoolRootRequired = errors.New("account-pool channel settings require a root browser session")

type effectiveAccountPoolSettings struct {
	Present         bool
	Configured      bool
	Platform        string
	Bindings        []dto.AccountPoolBinding
	BindingsSet     bool
	BindingsPresent bool
	GroupNames      []string
	StickySeconds   *int
}

func accountPoolSettings(setting *string) (effectiveAccountPoolSettings, error) {
	var channelSettings dto.ChannelSettings
	poolPresent := false
	bindingsPresent := false
	if setting != nil && *setting != "" {
		var fields map[string]json.RawMessage
		if err := common.UnmarshalJsonStr(*setting, &fields); err != nil {
			return effectiveAccountPoolSettings{}, err
		}
		pool, poolPresentNow := fields["account_pool"]
		poolPresent = poolPresentNow
		if poolPresent {
			// A present key, including null, expresses the pool even when the
			// effective selection is unchanged; non-root writers must not rewrite it.
			var poolFields map[string]json.RawMessage
			if common.GetJsonType(pool) == "object" && common.Unmarshal(pool, &poolFields) == nil {
				_, bindingsPresent = poolFields["bindings"]
			}
		}
		if err := common.UnmarshalJsonStr(*setting, &channelSettings); err != nil {
			return effectiveAccountPoolSettings{}, err
		}
	}
	config := channelSettings.AccountPool
	if config == nil {
		return effectiveAccountPoolSettings{Present: poolPresent, BindingsPresent: bindingsPresent}, nil
	}
	policy := effectiveAccountPoolSettings{Present: true, Configured: true, Platform: config.Platform, BindingsSet: config.Bindings != nil, BindingsPresent: bindingsPresent}
	if config.Bindings != nil {
		policy.Bindings = config.EffectiveBindings()
	} else if len(config.AccountIDs) > 0 {
		policy.Bindings = config.EffectiveBindings()
	}
	if len(config.GroupNames) > 0 {
		policy.GroupNames = slices.Clone(config.GroupNames)
	}
	if config.StickySeconds != nil {
		seconds := *config.StickySeconds
		policy.StickySeconds = &seconds
	}
	return policy, nil
}

func accountPoolSettingsChanged(before, after *string) (bool, error) {
	previous, err := accountPoolSettings(before)
	if err != nil {
		return false, err
	}
	current, err := accountPoolSettings(after)
	if err != nil {
		return false, err
	}
	return !reflect.DeepEqual(previous, current), nil
}

func accountPoolConfigured(setting *string) (bool, error) {
	var channelSettings dto.ChannelSettings
	if setting != nil && *setting != "" {
		if err := common.UnmarshalJsonStr(*setting, &channelSettings); err != nil {
			return false, err
		}
	}
	return channelSettings.AccountPool != nil, nil
}

func validateRootAccountPoolSession(c *gin.Context, tx *gorm.DB) error {
	identity, session := middleware.GetSessionAuthIdentity(c)
	if !session || identity.UserID != c.GetInt("id") || c.GetInt("role") != common.RoleRootUser {
		return errAccountPoolRootRequired
	}
	_, user, err := service.ValidateLoginSession(identity)
	if err != nil || user.Role != common.RoleRootUser {
		return errAccountPoolRootRequired
	}
	if tx == nil {
		return nil
	}
	if err := model.ValidateAuthSessionWithTx(tx, identity); err != nil {
		return errAccountPoolRootRequired
	}
	var actor model.User
	if err := tx.Select("id", "role").First(&actor, identity.UserID).Error; err != nil || actor.Role != common.RoleRootUser {
		return errAccountPoolRootRequired
	}
	return nil
}

func rejectAccountPoolWrite(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	common.ApiErrorStatus(c, http.StatusForbidden, common.NewMessage("Unauthorized, insufficient privileges"))
}

func requireChannelSensitiveWrite(c *gin.Context) bool {
	if !authz.Can(c.GetInt("id"), c.GetInt("role"), authz.ChannelSensitiveWrite) {
		common.ApiErrorT(c, "Unauthorized, insufficient privileges")
		return false
	}
	return middleware.RequireAccessTokenScope(c, authz.ChannelSensitiveWrite)
}

func channelHasSensitiveChanges(channel *PatchChannel, origin *model.Channel, requestData map[string]any) bool {
	if _, ok := requestData["type"]; ok && channel.Type != origin.Type {
		return true
	}
	if _, ok := requestData["key"]; ok && channel.Key != "" && channel.Key != origin.Key {
		return true
	}
	if channel.SiteType != nil && !equalStringPtr(channel.SiteType, origin.SiteType) {
		return true
	}
	if _, ok := requestData["base_url"]; ok && !equalStringPtr(channel.BaseURL, origin.BaseURL) {
		return true
	}
	if _, ok := requestData["openai_organization"]; ok && !equalStringPtr(channel.OpenAIOrganization, origin.OpenAIOrganization) {
		return true
	}
	if _, ok := requestData["header_override"]; ok && !equalStringPtr(channel.HeaderOverride, origin.HeaderOverride) {
		return true
	}
	if _, ok := requestData["param_override"]; ok && !equalStringPtr(channel.ParamOverride, origin.ParamOverride) {
		return true
	}
	if _, ok := requestData["setting"]; ok && !equalStringPtr(channel.Setting, origin.Setting) {
		return true
	}
	if _, ok := requestData["other"]; ok && channel.Other != origin.Other {
		return true
	}
	if _, ok := requestData["settings"]; ok && channel.OtherSettings != origin.OtherSettings {
		return true
	}
	if _, ok := requestData["key_mode"]; ok && channel.KeyMode != nil {
		return true
	}
	// Turning a single-key channel into a multi-key one changes how the stored
	// keys are used, the same way an append/replace does.
	if _, ok := requestData["to_multi_key"]; ok && channel.ToMultiKey != nil && *channel.ToMultiKey {
		return true
	}
	// Fail closed: any field present in the request that is neither a known
	// sensitive field (gated above) nor an explicitly classified non-sensitive
	// field must be treated as sensitive. This keeps a newly added channel field
	// from silently becoming editable by ChannelWrite-only admins until it is
	// consciously classified in channelNonSensitiveFields.
	for field := range requestData {
		if _, ok := channelSensitiveFields[field]; ok {
			continue
		}
		if _, ok := channelNonSensitiveFields[field]; ok {
			continue
		}
		if _, ok := channelOperationalFields[field]; ok {
			continue
		}
		if _, ok := channelReadOnlyFields[field]; ok {
			continue
		}
		return true
	}
	return false
}

// channelSensitiveFields lists the channel fields whose modification requires
// ChannelSensitiveWrite. They are each checked individually in
// channelHasSensitiveChanges with a precise old-vs-new comparison; this set is
// used to exclude them from the fail-closed scan for unknown fields.
var channelSensitiveFields = map[string]struct{}{
	"type":                {},
	"key":                 {},
	"site_type":           {},
	"base_url":            {},
	"openai_organization": {},
	"header_override":     {},
	"param_override":      {},
	"setting":             {},
	"other":               {},
	"settings":            {},
	"key_mode":            {},
	"expected_revision":   {},
	"to_multi_key":        {},
}

// channelOperationalFields lists fields managed by operation endpoints instead
// of the general channel edit endpoint.
var channelOperationalFields = map[string]struct{}{
	"status": {},
	"hidden": {},
}

// channelReadOnlyFields lists server-managed/accounting fields that the general
// channel edit endpoint must ignore even if a client sends them.
var channelReadOnlyFields = map[string]struct{}{
	"created_time":         {},
	"test_time":            {},
	"response_time":        {},
	"balance":              {},
	"balance_updated_time": {},
	"used_quota":           {},
	"balance_detail":       {},
	"key_entry_ids":        {},
}

func clearChannelReadOnlyFields(channel *PatchChannel, requestData map[string]any) {
	if _, ok := requestData["created_time"]; ok {
		channel.CreatedTime = 0
	}
	if _, ok := requestData["test_time"]; ok {
		channel.TestTime = 0
	}
	if _, ok := requestData["response_time"]; ok {
		channel.ResponseTime = 0
	}
	if _, ok := requestData["balance"]; ok {
		channel.Balance = 0
	}
	if _, ok := requestData["balance_updated_time"]; ok {
		channel.BalanceUpdatedTime = 0
	}
	if _, ok := requestData["used_quota"]; ok {
		channel.UsedQuota = 0
	}
	if _, ok := requestData["balance_detail"]; ok {
		channel.BalanceDetail = nil
	}
}

// channelNonSensitiveFields lists routing / server-managed channel
// fields a ChannelWrite admin may edit without ChannelSensitiveWrite. When a new
// field is added to model.Channel it must be added to either this set or
// channelSensitiveFields or channelOperationalFields; otherwise it falls through
// to the fail-closed branch and is treated as sensitive. The
// TestChannelFieldsAreClassified guard test enforces this.
var channelNonSensitiveFields = map[string]struct{}{
	"id":                  {},
	"test_model":          {},
	"name":                {},
	"weight":              {},
	"models":              {},
	"group":               {},
	"model_mapping":       {},
	"status_code_mapping": {},
	"priority":            {},
	"auto_ban":            {},
	"other_info":          {},
	"tag":                 {},
	"remark":              {},
	"channel_info":        {},
	"multi_key_mode":      {},
}
