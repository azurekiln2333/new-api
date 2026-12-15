package controller

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relay/requestplugin"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/request_plugin_setting"

	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"gorm.io/gorm"
)

// maxRequestPluginOptionBytes bounds the stored instance list. It fits a
// full keyword list, and stays under MySQL's default max_allowed_packet of
// 4 MiB.
const maxRequestPluginOptionBytes = 3 << 20

// Bounds of an instance's models.
const (
	maxRequestPluginModels     = 100
	maxRequestPluginModelRunes = 128
)

// maxRequestPluginDryRunReplyBytes bounds the sample answer of a dry run.
const maxRequestPluginDryRunReplyBytes = 16 << 10

type requestPluginInstancesRequest struct {
	Instances []request_plugin_setting.Instance `json:"instances"`
}

var requestPluginSaveMu sync.Mutex

func publicRequestPluginInstances(instances []request_plugin_setting.Instance, root bool) []request_plugin_setting.Instance {
	projected := make([]request_plugin_setting.Instance, 0, len(instances))
	for _, instance := range instances {
		projected = append(projected, request_plugin_setting.PublicInstance(instance, root))
	}
	return projected
}

func GetRequestPluginInstances(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	common.ApiSuccess(c, gin.H{"instances": publicRequestPluginInstances(request_plugin_setting.GetInstances(), c.GetInt("role") >= common.RoleRootUser)})
}

func GetRequestPluginReviewTokens(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	page := common.GetPageQuery(c)
	if page.Page < 1 || page.PageSize < 1 || page.GetStartIdx() < 0 {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid parameters"))
		return
	}
	items, total, err := model.GetReviewTokenOptions(c.GetInt("id"), page.GetStartIdx(), page.GetPageSize())
	if err != nil {
		common.ApiError(c, common.NewMessage(request_plugin_setting.ReviewTokenUnavailableMessage))
		return
	}
	page.SetTotal(int(total))
	page.SetItems(items)
	common.ApiSuccess(c, page)
}

// UpdateRequestPluginInstances replaces the instance list whole, in the order
// given. Each config is saved as the plugin validated it, with its defaults.
func UpdateRequestPluginInstances(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	requestPluginSaveMu.Lock()
	defer requestPluginSaveMu.Unlock()
	var request requestPluginInstancesRequest
	if err := common.DecodeJson(c.Request.Body, &request); err != nil {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid parameters"))
		return
	}
	instances, err := normalizeRequestPluginInstances(request.Instances, c.GetInt("id"))
	if err != nil {
		common.ApiErrorStatus(c, http.StatusBadRequest, err)
		return
	}
	if targets := reviewConfigMutationIDs(request.Instances, instances); len(targets) > 0 {
		if c.GetInt("role") != common.RoleRootUser {
			common.ApiErrorStatus(c, http.StatusForbidden, common.NewMessage("Unauthorized, insufficient privileges"))
			return
		}
		payload, _ := common.Marshal(map[string]any{"instance_ids": targets})
		operation := service.VerificationOperation{Scope: service.VerificationScopeRequestPluginReviewUpdate, Context: payload}
		if strings.TrimSpace(c.GetHeader("X-Security-Proof")) == "" {
			common.ApiErrorStatus(c, http.StatusForbidden, common.NewMessage("Additional verification required"), gin.H{
				"code": "SECURITY_PROOF_REQUIRED", "data": gin.H{"verification": operation},
			})
			return
		}
		if middleware.RequireSecurityProof(c, operation) == nil {
			return
		}
	}
	encoded, err := common.Marshal(instances)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if len(encoded) > maxRequestPluginOptionBytes {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Request plugin settings must not exceed {{max}} bytes", map[string]any{"max": maxRequestPluginOptionBytes}))
		return
	}
	draft := buildAuditDraft(snapshotAuditActor(c), "option.update", map[string]any{"key": request_plugin_setting.InstancesOption})
	if err = model.UpdateOrdinaryOptionsBatch(c.Request.Context(), []model.Option{{Key: request_plugin_setting.InstancesOption, Value: string(encoded)}}, draft); err != nil {
		common.ApiError(c, common.NewMessage("Failed to update settings"))
		return
	}
	markAuditLogged(c)
	common.ApiSuccess(c, gin.H{"instances": publicRequestPluginInstances(instances, true)})
}

// reviewConfigMutationIDs binds step-up verification to review settings that
// select or redirect a separately billed review model call.
func reviewConfigMutationIDs(instances, normalized []request_plugin_setting.Instance) []string {
	saved := map[string]request_plugin_setting.Instance{}
	for _, instance := range request_plugin_setting.GetInstances() {
		saved[instance.ID] = instance
	}
	var targets []string
	for index, instance := range instances {
		previous := saved[instance.ID]
		delete(saved, instance.ID)
		next := normalized[index]
		if previous.ReviewOwnerID == 0 && next.ReviewOwnerID == 0 {
			continue
		}
		changed := previous.ReviewOwnerID != next.ReviewOwnerID || previous.Enabled != next.Enabled
		var fields, before map[string]json.RawMessage
		_ = common.Unmarshal(next.Config, &fields)
		_ = common.Unmarshal(previous.Config, &before)
		for name, value := range fields {
			if strings.HasPrefix(name, "review") && string(value) != string(before[name]) {
				changed = true
			}
		}
		for name := range before {
			if strings.HasPrefix(name, "review") && fields[name] == nil {
				changed = true
			}
		}
		if changed {
			id := instance.ID
			if id == "" {
				id = "new"
			}
			if !slices.Contains(targets, id) {
				targets = append(targets, id)
			}
		}
	}
	for id, instance := range saved {
		if instance.ReviewOwnerID > 0 {
			targets = append(targets, id)
		}
	}
	slices.Sort(targets)
	return targets
}

// normalizeRequestPluginInstances checks an instance list and returns it as
// it is saved: ids filled in, names trimmed and configs validated. An enabled
// instance needs an available plugin; a disabled one may keep a plugin that
// was removed or switched off, so the rest of the list can still be saved.
func normalizeRequestPluginInstances(instances []request_plugin_setting.Instance, ownerID int) ([]request_plugin_setting.Instance, error) {
	return normalizeRequestPluginInstancesMode(instances, false, ownerID)
}

func normalizeRequestPluginInstancesMode(instances []request_plugin_setting.Instance, dryRun bool, ownerID int) ([]request_plugin_setting.Instance, error) {
	normalized := make([]request_plugin_setting.Instance, 0, len(instances))
	ids := make(map[string]bool, len(instances))
	savedScopes := map[string]*request_plugin_setting.Scope{}
	for _, saved := range request_plugin_setting.GetInstances() {
		if saved.PluginScope != nil {
			savedScopes[saved.ID] = saved.PluginScope
		}
	}
	for _, instance := range instances {
		if instance.ID != "" {
			if ids[instance.ID] {
				return nil, common.NewMessage("Request plugin instance id {{id}} is used more than once", map[string]any{"id": instance.ID})
			}
			ids[instance.ID] = true
		}
	}
	for _, instance := range instances {
		instance.Name = strings.TrimSpace(instance.Name)
		if instance.Name == "" || utf8.RuneCountInString(instance.Name) > 64 {
			return nil, common.NewMessage("Request plugin instance names must be 1 to 64 characters")
		}
		if instance.ID == "" {
			for instance.ID == "" || ids[instance.ID] {
				instance.ID = "rp_" + strings.ToLower(rand.Text()[:8])
			}
			ids[instance.ID] = true
		}
		if instance.Groups == nil {
			instance.Groups = []string{}
		}
		for _, group := range instance.Groups {
			if strings.TrimSpace(group) == "" {
				return nil, common.NewMessage("Request plugin instance {{name}} has an empty group", map[string]any{"name": instance.Name})
			}
		}
		models := make([]string, 0, len(instance.Models))
		for _, name := range instance.Models {
			name = strings.TrimSpace(name)
			if name == "" {
				return nil, common.NewMessage("Request plugin instance {{name}} has an empty model name", map[string]any{"name": instance.Name})
			}
			if utf8.RuneCountInString(name) > maxRequestPluginModelRunes {
				return nil, common.NewMessage("Request plugin instance {{name}} has a model name longer than {{max}} characters", map[string]any{"name": instance.Name, "max": maxRequestPluginModelRunes})
			}
			if !slices.Contains(models, name) {
				models = append(models, name)
			}
		}
		if len(models) > maxRequestPluginModels {
			return nil, common.NewMessage("Request plugin instance {{name}} lists more than {{max}} models", map[string]any{"name": instance.Name, "max": maxRequestPluginModels})
		}
		instance.Models = models
		if len(instance.Config) == 0 || string(instance.Config) == "null" {
			instance.Config = json.RawMessage("{}")
		}
		instance.ReviewOwnerID = 0
		if request_plugin_setting.HasLegacyReviewCredential(instance.Plugin, instance.Config) {
			return nil, common.NewMessage("Invalid parameters")
		}
		if instance.Plugin == "request-filter" && !dryRun {
			id, selected := request_plugin_setting.ReviewTokenID(instance.Config)
			if selected {
				if _, err := model.GetReviewTokenByID(id, ownerID); err != nil {
					return nil, common.NewMessage(request_plugin_setting.ReviewTokenUnavailableMessage)
				}
				instance.ReviewOwnerID = ownerID
			} else if gjson.GetBytes(instance.Config, "reviewTokenId").Exists() || gjson.GetBytes(instance.Config, "reviewEnabled").Bool() {
				return nil, common.NewMessage(request_plugin_setting.ReviewTokenUnavailableMessage)
			}
		}
		// Request processing does not follow the plugin master switch.
		plugin, ok := jsplugin.DefaultRegistry.GetIgnoringMasterSwitch(instance.Plugin)
		if ok && !plugin.Meta.HasTransformPart() {
			return nil, common.NewMessage("Plugin {{plugin}} has no request processing hooks", map[string]any{"plugin": instance.Plugin})
		}
		if instance.PluginScope != nil {
			// The confirmed scope is the plugin's current one, sent back as
			// the administrator saw it. A saved instance may keep the scope
			// it confirmed before, so other edits of the list still save.
			var declared *jsplugin.TransformScope
			if ok {
				declared = plugin.Meta.Scope
			}
			saved := savedScopes[instance.ID]
			confirmsDeclared := declared != nil && instance.PluginScope.Equal(declared.Models, declared.ChannelTypes)
			keepsSaved := saved != nil && saved.Equal(instance.PluginScope.Models, instance.PluginScope.ChannelTypes)
			if !confirmsDeclared && !keepsSaved {
				return nil, common.NewMessage("Plugin {{plugin}} changed where it runs; review it again before saving", map[string]any{"plugin": instance.Plugin})
			}
			instance.Global, instance.Groups, instance.Models = false, []string{}, []string{}
			instance.PluginScope = instance.PluginScope.Clone()
		}
		if !ok {
			if instance.Enabled {
				return nil, common.NewMessage("Plugin {{plugin}} is not installed or is turned off", map[string]any{"plugin": instance.Plugin})
			}
		} else {
			config, err := plugin.ValidateConfig(instance.Config)
			if err != nil {
				return nil, common.NewMessage("Request plugin instance {{name}} has an invalid config: {{error}}", map[string]any{"name": instance.Name, "error": err.Error()})
			}
			instance.Config = config
		}
		if !dryRun && instance.Plugin == "request-filter" && instance.ReviewOwnerID == 0 && gjson.GetBytes(instance.Config, "reviewEnabled").Bool() {
			return nil, common.NewMessage(request_plugin_setting.ReviewTokenUnavailableMessage)
		}
		normalized = append(normalized, instance)
	}
	return normalized, nil
}

type requestPluginDryRunRequest struct {
	Format    string          `json:"format"`
	Path      string          `json:"path"`
	Model     string          `json:"model"`
	Group     string          `json:"group"`
	ChannelID int             `json:"channel_id"`
	Body      json.RawMessage `json:"body"`
	// Reply is an answer text to run the reply checks on.
	Reply *string `json:"reply"`
	// Instance is an unsaved instance to run alone instead of the saved ones.
	Instance *request_plugin_setting.Instance `json:"instance"`
}

// DryRunRequestPlugins runs the saved instances on a request body as a relay
// request would, with a channel's bindings, without sending or charging it.
// Given an unsaved instance, it runs that one alone, as the editor tries it.
func DryRunRequestPlugins(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	var request requestPluginDryRunRequest
	if err := common.DecodeJson(c.Request.Body, &request); err != nil {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid parameters"))
		return
	}
	var body map[string]any
	if request.Format == "" || request.Model == "" || common.Unmarshal(request.Body, &body) != nil || body == nil {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("A dry run needs a format, a model and a JSON object body"))
		return
	}
	if request.Reply != nil && len(*request.Reply) > maxRequestPluginDryRunReplyBytes {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("A dry run reply must not exceed {{max}} bytes", map[string]any{"max": maxRequestPluginDryRunReplyBytes}))
		return
	}
	input := requestplugin.DryRunInput{
		Format:         request.Format,
		Path:           request.Path,
		Model:          request.Model,
		Group:          request.Group,
		Body:           request.Body,
		ModifierEffort: helper.ModelModifierEffort(request.Model),
		User:           jsplugin.TransformUser{ID: c.GetInt("id"), Username: c.GetString("username")},
		Reply:          request.Reply,
	}
	if request.Instance != nil {
		instance := *request.Instance
		instance.Enabled = true
		if strings.TrimSpace(instance.Name) == "" {
			instance.Name = instance.Plugin
		}
		if request_plugin_setting.HasLegacyReviewCredential(instance.Plugin, instance.Config) {
			common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid parameters"))
			return
		}
		normalized, err := normalizeRequestPluginInstancesMode([]request_plugin_setting.Instance{instance}, true, c.GetInt("id"))
		if err != nil {
			common.ApiErrorStatus(c, http.StatusBadRequest, err)
			return
		}
		input.Instance = &normalized[0]
	}
	if request.ChannelID > 0 {
		channel, err := model.GetChannelById(request.ChannelID, false)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Channel does not exist"))
			return
		}
		if err != nil {
			common.ApiError(c, err)
			return
		}
		input.Channel = &jsplugin.TransformChannel{ID: channel.Id, Type: channel.Type}
		input.Bound = channel.GetSetting().RequestPlugins
	}
	common.ApiSuccess(c, requestplugin.DryRun(c.Request.Context(), input))
}
