package middleware

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	taskdto "github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/authz"

	"github.com/MoeForge/moego/ojson"
	"github.com/gin-gonic/gin"
)

// maxKeyScopeFallbacks bounds how many alternative channels one request tries
// after the selected channel turns out to have no enabled key serving it.
const maxKeyScopeFallbacks = 3

type ModelRequest struct {
	Model string `json:"model"`
	Group string `json:"group,omitempty"`
}

func Distribute() func(c *gin.Context) {
	return func(c *gin.Context) {
		var channel *model.Channel
		defer func() {
			if c.Writer.Status() >= 400 {
				service.RecordRequestPolicyTermination(c, types.NewErrorWithStatusCode(errors.New("request rejected"), types.ErrorCodeInvalidRequest, c.Writer.Status(), types.ErrOptionWithSkipRetry()))
			}
		}()
		requestPath := common.NormalizeRelayPath(c.Request.URL.Path)
		constraints := service.GetChannelConstraints(c)
		constraints.AddFilter(taskdto.ChannelFilter{
			Kind:        taskdto.FilterRequestPath,
			RequestPath: requestPath,
		})
		service.AppendTaskPluginIdentityFilter(c, c.GetString("expected_task_plugin_key"))
		modelRequest, shouldSelectChannel, err := getModelRequest(c)
		if err != nil {
			abortWithOpenAiMessage(c, invalidRequestStatus(err), i18n.T(c, i18n.MsgDistributorInvalidRequest, map[string]any{"Error": err.Error()}))
			return
		}
		// Keep the parsed client identity available to rejection logs even when
		// later catalog resolution or authorization fails before channel selection.
		common.SetContextKey(c, constant.ContextKeyOriginalModel, modelRequest.Model)
		if modelRequest.Group != "" && c.Request.URL.Path == "/pg/chat/completions" {
			if !service.GroupInUserUsableGroups(c.GetString("group"), modelRequest.Group) {
				abortWithOpenAiMessage(c, http.StatusForbidden, i18n.T(c, i18n.MsgDistributorGroupAccessDenied))
				return
			}
			common.SetContextKey(c, constant.ContextKeyUsingGroup, modelRequest.Group)
		}
		if shouldSelectChannel && modelRequest.Model != "" {
			requested := modelRequest.Model
			if raw := common.GetContextKeyString(c, constant.ContextKeyRequestedModel); raw != "" {
				requested = raw
			}
			canonical, resolveErr := service.ResolveRequestModelIdentity(c, requested)
			if resolveErr != nil {
				abortWithOpenAiMessage(c, http.StatusForbidden, resolveErr.Error())
				return
			}
			modelRequest.Model = canonical
		}
		// Rejections before channel selection still need the parsed model in
		// their error log. No channel identity exists until selection succeeds.
		common.SetContextKey(c, constant.ContextKeyOriginalModel, modelRequest.Model)
		// A recognized goal-triggered turn becomes a channel constraint, so the
		// same eligibility rule applies to the initial selection and to every
		// retry, and a pinned channel that refuses it is rejected locally. The
		// classification reads what this distributor scan already saw, so a long
		// conversation is not decoded a second time only to find the descriptor.
		service.ApplyGoalTurnConstraintFromRequest(c)
		if c.Request.URL.Path == "/pg/chat/completions" {
			var request struct {
				Group     string `json:"group"`
				ChannelID *int   `json:"channel_id"`
			}
			if err := common.UnmarshalBodyReusable(c, &request); err != nil {
				abortWithOpenAiMessage(c, http.StatusBadRequest, i18n.T(c, i18n.MsgDistributorInvalidPlayground, map[string]any{"Error": err.Error()}))
				return
			}
			userGroup := c.GetString("group")
			common.SetContextKey(c, constant.ContextKeyUsingGroup, userGroup)
			if request.Group != "" {
				if !service.GroupInUserUsableGroups(userGroup, request.Group) {
					abortWithOpenAiMessage(c, http.StatusForbidden, i18n.T(c, i18n.MsgDistributorGroupAccessDenied))
					return
				}
				common.SetContextKey(c, constant.ContextKeyUsingGroup, request.Group)
			}
			if request.ChannelID != nil {
				if c.GetBool("use_access_token") || c.GetInt("role") < common.RoleAdminUser || !authz.Can(c.GetInt("id"), c.GetInt("role"), authz.ChannelRead) {
					abortWithOpenAiMessage(c, http.StatusForbidden, i18n.T(c, i18n.MsgAuthChannelSelectForbidden))
					return
				}
				if *request.ChannelID <= 0 {
					abortWithOpenAiMessage(c, http.StatusBadRequest, i18n.T(c, i18n.MsgDistributorInvalidChannelId))
					return
				}
				selected, err := model.CacheGetChannel(*request.ChannelID)
				if err != nil || selected == nil {
					abortWithOpenAiMessage(c, http.StatusBadRequest, i18n.T(c, i18n.MsgDistributorInvalidChannelId))
					return
				}
				group := common.GetContextKeyString(c, constant.ContextKeyUsingGroup)
				effectiveGroup, eligible := service.PlaygroundChannelModels(selected, c.GetInt("id"), userGroup, group)[modelRequest.Model]
				if !eligible {
					abortWithOpenAiMessage(c, http.StatusForbidden, noAvailableChannelMessage(c, group, modelRequest.Model, i18n.MsgDistributorNoAvailableChannel))
					return
				}
				common.SetContextKey(c, constant.ContextKeyUsingGroup, effectiveGroup)
				constraints.AddPin(taskdto.ChannelPin{ChannelId: selected.Id, Source: taskdto.PinSourcePlayground, Rank: taskdto.PinRankPlayground, RetryMode: taskdto.PinRetrySingleAttempt})
				// The pin is gateway metadata. Remove it from the reusable body too,
				// because passthrough channels forward that body without DTO filtering.
				var body map[string]common.RawMessage
				if err := common.UnmarshalBodyReusable(c, &body); err != nil {
					abortWithOpenAiMessage(c, http.StatusBadRequest, i18n.T(c, i18n.MsgDistributorInvalidPlayground, map[string]any{"Error": err.Error()}))
					return
				}
				for key := range body {
					if strings.EqualFold(key, "channel_id") {
						delete(body, key)
					}
				}
				encoded, err := common.Marshal(body)
				if err != nil {
					abortWithOpenAiMessage(c, http.StatusInternalServerError, i18n.T(c, i18n.MsgDistributorInvalidPlayground, map[string]any{"Error": err.Error()}))
					return
				}
				storage, err := common.CreateBodyStorage(encoded)
				if err != nil {
					abortWithOpenAiMessage(c, http.StatusInternalServerError, i18n.T(c, i18n.MsgDistributorInvalidPlayground, map[string]any{"Error": err.Error()}))
					return
				}
				previousStorage, _ := c.Get(common.KeyBodyStorage)
				common.SetBodyStorage(c, storage)
				if previousStorage, ok := previousStorage.(common.BodyStorage); ok {
					_ = previousStorage.Close()
				}
				c.Set(common.KeyRequestBody, nil)
				c.Request.Body = io.NopCloser(storage)
				c.Request.ContentLength = storage.Size()
			}
		}
		_, pinned, _ := constraints.ResolvedPin()
		{
			// Model scopes apply to pins too; a pin is not a model grant.
			// Select a channel for the user
			// check token model mapping
			modelLimitEnable := common.GetContextKeyBool(c, constant.ContextKeyTokenModelLimitEnabled)
			if modelLimitEnable {
				s, ok := common.GetContextKey(c, constant.ContextKeyTokenModelLimit)
				if !ok {
					// token model limit is empty, all models are not allowed
					abortWithOpenAiMessage(c, http.StatusForbidden, i18n.T(c, i18n.MsgDistributorTokenNoModelAccess))
					return
				}
				var tokenModelLimit map[string]bool
				tokenModelLimit, ok = s.(map[string]bool)
				if !ok {
					tokenModelLimit = map[string]bool{}
				}
				if !TokenModelLimitAllows(tokenModelLimit, modelRequest.Model, common.GetContextKeyString(c, constant.ContextKeyCatalogModel)) {
					abortWithOpenAiMessage(c, http.StatusForbidden, i18n.T(c, i18n.MsgDistributorTokenModelForbidden, map[string]any{"Model": modelRequest.Model}))
					return
				}
			}

			if shouldSelectChannel {
				if modelRequest.Model == "" {
					abortWithOpenAiMessage(c, http.StatusBadRequest, i18n.T(c, i18n.MsgDistributorModelNameRequired))
					return
				}
			}
		}
		if pinned || shouldSelectChannel {
			usingGroup := common.GetContextKeyString(c, constant.ContextKeyUsingGroup)
			var selectErr *service.ChannelSelectError
			if value, exists := c.Get(contextKeyTaskPluginEndpointSelection); exists && !pinned {
				if selected, ok := value.(taskPluginEndpointSelection); ok && selected.Model == modelRequest.Model && selected.Channel != nil && selected.Channel.Status == common.ChannelStatusEnabled {
					if matches, _ := model.ChannelSatisfiesFilters(selected.Channel, modelRequest.Model, constraints.Filters, c.GetInt("id")); matches {
						channel = selected.Channel
					}
				}
			}
			if channel == nil {
				channel, _, selectErr = service.SelectChannelForRequest(c, modelRequest.Model, &service.RetryParam{
					Ctx:         c,
					ModelName:   modelRequest.Model,
					TokenGroup:  usingGroup,
					RequestPath: requestPath,
					Retry:       common.GetPointer(0),
				})
			}
			if selectErr != nil {
				if selectErr.FilterKind == taskdto.FilterTaskPluginIdentity {
					logTaskPluginChannelDecision(c, selectErr.Channel, modelRequest.Model, "channel_rejected", "identity_mismatch")
				}
				message := selectErr.Message
				if selectErr.NoAvailableChannel {
					message = noAvailableChannelMessage(c, usingGroup, modelRequest.Model, selectErr.MessageID)
				} else if selectErr.MessageID != "" {
					message = i18n.T(c, selectErr.MessageID, selectErr.Params)
				}
				abortWithOpenAiMessage(c, selectErr.StatusCode, message, selectErr.Code)
				return
			}
		}
		common.SetContextKey(c, constant.ContextKeyRequestStartTime, time.Now())
		// A channel can be eligible for the group and the model yet hold no enabled
		// key that serves this request (a per-key model scope, or every matching key
		// bound to another user). That case falls back to the next candidate channel
		// instead of forwarding without a key, which would surface as an upstream
		// auth failure. Every other setup outcome keeps the previous behaviour: task
		// routes that select no channel call this with a nil channel and carry on.
		setupErr := SetupContextForSelectedChannel(c, channel, modelRequest.Model)
		if channel != nil {
			service.ResponsesEncryptedProducerRejected(c, channel.Id, setupErr, common.RetryTimes)
		}
		if setupErr != nil && constraints.SuppressesRetry() {
			abortWithOpenAiMessage(c, setupErr.StatusCode, noAvailableChannelMessage(c, common.GetContextKeyString(c, constant.ContextKeyUsingGroup), modelRequest.Model, i18n.MsgDistributorNoAvailableChannel), setupErr.GetErrorCode())
			return
		}
		if setupErr != nil && setupErr.GetErrorCode() == types.ErrorCodeChannelKeyScopeUnsatisfied {
			policyState := service.RequestPolicy(c)
			for attempt := 1; setupErr != nil && setupErr.GetErrorCode() == types.ErrorCodeChannelKeyScopeUnsatisfied && attempt <= maxKeyScopeFallbacks; attempt++ {
				// The channel stays healthy for other requests, so only this attempt moves on.
				if channel != nil && !slices.Contains(policyState.FailedChannelIDs, channel.Id) {
					policyState.FailedChannelIDs = append(policyState.FailedChannelIDs, channel.Id)
				}
				next, _, nextErr := service.SelectChannelForRequest(c, modelRequest.Model, &service.RetryParam{
					Ctx:         c,
					ModelName:   modelRequest.Model,
					TokenGroup:  common.GetContextKeyString(c, constant.ContextKeyUsingGroup),
					RequestPath: requestPath,
					Retry:       common.GetPointer(attempt),
				})
				if nextErr != nil || next == nil {
					break
				}
				if slices.Contains(policyState.FailedChannelIDs, next.Id) && policyState.KeyRouteEntryID == 0 {
					// Ordinary routing skips failed channels; a saved Key route can
					// still select an untried allocation of the same channel.
					continue
				}
				channel = next
				setupErr = SetupContextForSelectedChannel(c, channel, modelRequest.Model)
			}
			if setupErr != nil {
				abortWithOpenAiMessage(c, setupErr.StatusCode, i18n.T(c, i18n.MsgDistributorNoAvailableChannel, map[string]any{
					"Group": common.GetContextKeyString(c, constant.ContextKeyUsingGroup),
					"Model": modelRequest.Model,
				}), setupErr.GetErrorCode())
				return
			}
		}
		if setupErr != nil && (pinned || shouldSelectChannel) {
			abortWithOpenAiMessage(c, setupErr.StatusCode, setupErr.Error(), setupErr.GetErrorCode())
			return
		}
		c.Next()
		// A channel reached through a user-bound key is exclusive to that user, so
		// it must not enter session affinity that other users could hit.
		if channel != nil && !pinned && c.Writer != nil && c.Writer.Status() < http.StatusBadRequest && !service.UserBoundChannelRouted(c) {
			service.RecordChannelAffinity(c, channel.Id)
		}
	}
}

// noAvailableChannelMessage logs candidate plugin keys under the request ID.
// A 503 also tells the caller when a task plugin claims the model.
func noAvailableChannelMessage(c *gin.Context, group, modelName, messageID string) string {
	value, exists := c.Get(jsplugin.ContextKeyPinnedPlugin)
	pinned, ok := value.(jsplugin.PinnedPlugin)
	if exists && ok && pinned.Plugin != nil {
		keys := []string{pinned.Plugin.Meta.Key}
		if _, candidates := pinnedCandidatePlugins(c); len(candidates) > 0 {
			keys = nil
			for _, candidate := range candidates {
				if candidate != nil {
					keys = append(keys, candidate.Meta.Key)
				}
			}
		}
		logger.LogWarn(c, common.LogText("task_plugin subsystem=distribution event=no_available_channel group=%q model=%q plugins=%q reason=no_eligible_channel", group, modelName, strings.Join(keys, ",")))
		if messageID == i18n.MsgDistributorNoAvailableChannel {
			messageID = i18n.MsgDistributorNoAvailableChannelTaskPlugin
		}
	}
	if messageID == "" {
		messageID = i18n.MsgDistributorNoAvailableChannel
	}
	return i18n.T(c, messageID, map[string]any{"Group": group, "Model": modelName})
}

func channelMatchesExpectedTaskPlugin(c *gin.Context, channel *model.Channel, expected string) bool {
	if channel == nil {
		return false
	}
	if c != nil {
		if _, matched := pinnedEndpointCandidateForChannel(c, channel, expected); matched {
			return true
		}
	}
	if expected == "" {
		return channel.Type != constant.ChannelTypeTaskPlugin
	}
	if channel.Type == constant.ChannelTypeTaskPlugin || channel.Type == constant.ChannelTypeNewAPI {
		return channel.GetSetting().BindsTaskPlugin(expected)
	}

	if c == nil {
		return false
	}
	value, exists := c.Get(jsplugin.ContextKeyPinnedPlugin)
	pinned, ok := value.(jsplugin.PinnedPlugin)
	if !exists || !ok || pinned.Generation == nil || pinned.Plugin == nil || pinned.Plugin.Meta.Key != expected {
		return false
	}
	return slices.Contains(pinned.Plugin.Meta.ChannelTypes, channel.Type)
}

// pinnedCandidatePlugins returns the plugins a pinned shared host endpoint, or
// a native route several plugins declare, may execute, in ascending key order.
func pinnedCandidatePlugins(c *gin.Context) (*jsplugin.RoutingGeneration, []*jsplugin.LoadedPlugin) {
	if value, exists := c.Get(jsplugin.ContextKeyPinnedEndpoint); exists {
		pinned, ok := value.(jsplugin.PinnedEndpoint)
		if !ok || pinned.Generation == nil || pinned.Plugin == nil {
			return nil, nil
		}
		if len(pinned.Candidates) == 0 {
			return pinned.Generation, []*jsplugin.LoadedPlugin{pinned.Plugin}
		}
		plugins := make([]*jsplugin.LoadedPlugin, 0, len(pinned.Candidates))
		for _, candidate := range pinned.Candidates {
			plugins = append(plugins, candidate.Plugin)
		}
		return pinned.Generation, plugins
	}
	if value, exists := c.Get(jsplugin.ContextKeyPinnedRoute); exists {
		pinned, ok := value.(jsplugin.PinnedRoute)
		if !ok || pinned.Generation == nil || len(pinned.Candidates) < 2 {
			return nil, nil
		}
		plugins := make([]*jsplugin.LoadedPlugin, 0, len(pinned.Candidates))
		for _, candidate := range pinned.Candidates {
			plugins = append(plugins, candidate.Plugin)
		}
		return pinned.Generation, plugins
	}
	return nil, nil
}

// pinnedEndpointCandidateForChannel returns the index, among
// pinnedCandidatePlugins, of the candidate that executes on channel.
func pinnedEndpointCandidateForChannel(c *gin.Context, channel *model.Channel, expected string) (int, bool) {
	if c == nil || channel == nil || expected == "" {
		return -1, false
	}
	generation, candidates := pinnedCandidatePlugins(c)
	if generation == nil {
		return -1, false
	}
	expectedOwned := false
	selected := -1
	setting := channel.GetSetting()
	for index, candidate := range candidates {
		if candidate == nil {
			continue
		}
		if candidate.Meta.Key == expected {
			expectedOwned = true
		}
		// A New API channel may bind several candidates, and a built-in
		// channel type may be declared by several. The first candidate in
		// generation order that the channel serves executes, so the billing
		// provider depends only on the channel and the request, never on
		// which channels an earlier retry attempt happened to try.
		if selected >= 0 {
			continue
		}
		if channel.Type == constant.ChannelTypeTaskPlugin || channel.Type == constant.ChannelTypeNewAPI {
			if setting.BindsTaskPlugin(candidate.Meta.Key) {
				selected = index
			}
			continue
		}
		if slices.Contains(candidate.Meta.ChannelTypes, channel.Type) {
			selected = index
		}
	}
	return selected, expectedOwned && selected >= 0
}

// getModelFromRequest 从请求中读取模型信息
// 根据 Content-Type 自动处理：
// - application/json
// - application/x-www-form-urlencoded
// - multipart/form-data
func getModelFromRequest(c *gin.Context) (*ModelRequest, error) {
	if cached, exists := c.Get(contextKeyTaskPluginEndpointModel); exists {
		if modelRequest, ok := cached.(ModelRequest); ok {
			cachedRequest := modelRequest
			return &cachedRequest, nil
		}
	}
	if strings.HasPrefix(c.Request.Header.Get("Content-Type"), "application/json") {
		return getModelFromJSONBody(c)
	}

	var modelRequest ModelRequest
	err := common.UnmarshalBodyReusable(c, &modelRequest)
	if err != nil {
		return nil, err
	}
	return &modelRequest, nil
}

func getModelFromJSONBody(c *gin.Context) (*ModelRequest, error) {
	storage, err := common.GetBodyStorage(c)
	if err != nil {
		return nil, err
	}
	var keys jsonModelKeyCounter
	if storage.IsDisk() {
		reader, err := storage.NewReader()
		if err != nil {
			return nil, err
		}
		defer reader.Close()
		valid, err := ojson.ValidReader(io.TeeReader(reader, &keys))
		if err != nil {
			return nil, err
		}
		if !valid {
			return nil, errors.New("invalid JSON request body")
		}
	} else {
		requestBody, err := storage.Bytes()
		if err != nil {
			return nil, err
		}
		if !ojson.ValidBytes(requestBody) {
			return nil, errors.New("invalid JSON request body")
		}
		_, _ = keys.Write(requestBody)
	}
	if keys.count > 1 {
		return nil, errors.New("model must be provided once")
	}
	// Only ask for keys found during validation. A missing path forces another
	// walk to the end of the conversation, even when model is the first key.
	paths := []string{"model"}
	if keys.hasGroup {
		paths = append(paths, "group")
	}
	if keys.metadataCount == 1 {
		paths = append(paths, keys.metadataKey)
	}
	values, err := common.ReadBodyJSONFields(storage, paths...)
	if err != nil {
		return nil, err
	}
	model, err := getJSONStringValue(values[0], "model")
	if err != nil {
		return nil, err
	}
	var group string
	if keys.hasGroup {
		group, err = getJSONStringValue(values[1], "group")
		if err != nil {
			return nil, err
		}
	}
	var scan service.GoalTurnMetadataScan
	if keys.metadataCount > 1 {
		// Repeated objects merge during decoding. A single lookup cannot
		// reproduce that behavior.
		scan = service.AmbiguousGoalTurnMetadataScan()
	} else if keys.metadataCount == 1 {
		raw := values[len(values)-1].Raw
		if raw == "" {
			scan = service.AmbiguousGoalTurnMetadataScan()
		} else {
			scan = service.ReadGoalTurnMetadata([]byte(raw))
		}
	}
	service.RecordGoalTurnMetadataScan(c, scan)

	if _, seekErr := storage.Seek(0, io.SeekStart); seekErr != nil {
		return nil, seekErr
	}
	c.Request.Body = io.NopCloser(storage)

	return &ModelRequest{
		Model: model,
		Group: group,
	}, nil
}

// jsonModelKeyCounter counts the top-level keys routing and goal-turn
// classification need while JSON validation reads the body. An escaped spelling
// of a 15-letter key occupies at most 92 bytes with quotes.
type jsonModelKeyCounter struct {
	depth         int
	rootObject    bool
	inString      bool
	escaped       bool
	expectingKey  bool
	isKey         bool
	key           [96]byte
	keyLen        int
	count         int
	hasGroup      bool
	metadataCount int
	metadataKey   string
}

func (c *jsonModelKeyCounter) Write(data []byte) (int, error) {
	for _, current := range data {
		if c.inString {
			if c.isKey {
				if c.keyLen < len(c.key) {
					c.key[c.keyLen] = current
				}
				c.keyLen++
			}
			if c.escaped {
				c.escaped = false
				continue
			}
			if current == '\\' {
				c.escaped = true
				continue
			}
			if current != '"' {
				continue
			}
			c.inString = false
			if c.isKey {
				// Even fully escaped, none of the routing keys can overflow key.
				if c.keyLen <= len(c.key) {
					var key string
					if common.Unmarshal(c.key[:c.keyLen], &key) == nil {
						switch {
						case key == "model":
							c.count++
						case key == "group":
							c.hasGroup = true
						case strings.EqualFold(key, service.GoalTurnMetadataJSONPath()):
							c.metadataCount++
							c.metadataKey = key
						}
					}
				}
				c.expectingKey = false
				c.isKey = false
			}
			continue
		}
		switch current {
		case '"':
			c.inString = true
			c.isKey = c.rootObject && c.depth == 1 && c.expectingKey
			if c.isKey {
				c.key[0], c.keyLen = '"', 1
			}
		case '{':
			c.depth++
			if c.depth == 1 {
				c.rootObject, c.expectingKey = true, true
			}
		case '[':
			c.depth++
		case '}', ']':
			c.depth--
		case ',':
			if c.depth == 1 {
				c.expectingKey = true
			}
		}
	}
	return len(data), nil
}

func getJSONStringValue(result ojson.Result, field string) (string, error) {
	if !result.Exists() || result.Type == ojson.Null {
		return "", nil
	}
	if result.Type != ojson.String {
		return "", fmt.Errorf("field %s must be a string", field)
	}
	return result.String(), nil
}

func getModelRequest(c *gin.Context) (*ModelRequest, bool, error) {
	var modelRequest ModelRequest
	shouldSelectChannel := true
	var err error
	if modelName := c.GetString("resolved_task_model"); modelName != "" {
		modelRequest.Model = modelName
	} else if strings.Contains(c.Request.URL.Path, "/mj/") {
		relayMode := relayconstant.Path2RelayModeMidjourney(c.Request.URL.Path)
		if relayMode == relayconstant.RelayModeMidjourneyTaskFetch ||
			relayMode == relayconstant.RelayModeMidjourneyTaskFetchByCondition ||
			relayMode == relayconstant.RelayModeMidjourneyNotify ||
			relayMode == relayconstant.RelayModeMidjourneyTaskImageSeed {
			shouldSelectChannel = false
		} else {
			midjourneyRequest := taskdto.MidjourneyRequest{}
			err = common.UnmarshalBodyReusable(c, &midjourneyRequest)
			if err != nil {
				return nil, false, err
			}
			midjourneyModel, mjErr, success := service.GetMjRequestModel(relayMode, &midjourneyRequest)
			if mjErr != nil {
				return nil, false, fmt.Errorf("%s", mjErr.Description)
			}
			if midjourneyModel == "" {
				if !success {
					return nil, false, fmt.Errorf("%s", i18n.T(c, i18n.MsgDistributorInvalidParseModel))
				} else {
					// task fetch, task fetch by condition, notify
					shouldSelectChannel = false
				}
			}
			modelRequest.Model = midjourneyModel
		}
		c.Set("relay_mode", relayMode)
	} else if strings.Contains(c.Request.URL.Path, "/v1/videos/") && strings.HasSuffix(c.Request.URL.Path, "/remix") {
		relayMode := relayconstant.RelayModeVideoSubmit
		c.Set("relay_mode", relayMode)
		shouldSelectChannel = false
	} else if strings.Contains(c.Request.URL.Path, "/v1/videos") {
		//curl https://api.openai.com/v1/videos \
		//  -H "Authorization: Bearer $OPENAI_API_KEY" \
		//  -F "model=sora-2" \
		//  -F "prompt=A calico cat playing a piano on stage"
		//	-F input_reference="@image.jpg"
		relayMode := relayconstant.RelayModeUnknown
		if c.Request.Method == http.MethodPost {
			relayMode = relayconstant.RelayModeVideoSubmit
			req, err := getModelFromRequest(c)
			if err != nil {
				return nil, false, err
			}
			if req != nil {
				modelRequest.Model = req.Model
			}
		} else if c.Request.Method == http.MethodGet {
			relayMode = relayconstant.RelayModeVideoFetchByID
			shouldSelectChannel = false
			modelRequest.Model = getTaskOriginModelName(c)
		}
		c.Set("relay_mode", relayMode)
	} else if strings.Contains(c.Request.URL.Path, "/v1/video/generations") {
		relayMode := relayconstant.RelayModeUnknown
		if c.Request.Method == http.MethodPost {
			req, err := getModelFromRequest(c)
			if err != nil {
				return nil, false, err
			}
			modelRequest.Model = req.Model
			relayMode = relayconstant.RelayModeVideoSubmit
		} else if c.Request.Method == http.MethodGet {
			relayMode = relayconstant.RelayModeVideoFetchByID
			shouldSelectChannel = false
			modelRequest.Model = getTaskOriginModelName(c)
		}
		if _, ok := c.Get("relay_mode"); !ok {
			c.Set("relay_mode", relayMode)
		}
	} else if strings.HasPrefix(c.Request.URL.Path, "/v1beta/models/") || strings.HasPrefix(c.Request.URL.Path, "/v1/models/") {
		// Gemini API 路径处理: /v1beta/models/gemini-2.0-flash:generateContent
		relayMode := relayconstant.RelayModeGemini
		modelName := extractModelNameFromGeminiPath(c.Request.URL.Path)
		if modelName != "" {
			modelRequest.Model = modelName
		}
		c.Set("relay_mode", relayMode)
	} else if !strings.HasPrefix(c.Request.URL.Path, "/v1/audio/transcriptions") && !strings.Contains(c.Request.Header.Get("Content-Type"), "multipart/form-data") {
		req, err := getModelFromRequest(c)
		if err != nil {
			return nil, false, err
		}
		modelRequest.Model = req.Model
	}
	if strings.HasPrefix(c.Request.URL.Path, "/v1/realtime") {
		//wss://api.openai.com/v1/realtime?model=gpt-4o-realtime-preview-2024-10-01
		modelRequest.Model = c.Query("model")
	}
	if strings.HasPrefix(c.Request.URL.Path, "/v1/moderations") {
		if modelRequest.Model == "" {
			modelRequest.Model = "text-moderation-stable"
		}
	}
	if strings.HasSuffix(c.Request.URL.Path, "embeddings") {
		if modelRequest.Model == "" {
			modelRequest.Model = c.Param("model")
		}
	}
	// The routing name is also the billing name, so a model named in the body
	// must not replace it: DeepSeek ignores that field.
	if strings.HasPrefix(c.Request.URL.Path, "/v1/tools/search") {
		modelRequest.Model = constant.DeepSeekSearchModel
	} else if strings.HasPrefix(c.Request.URL.Path, "/v1/tools/fetch") {
		modelRequest.Model = constant.DeepSeekFetchModel
	}
	if strings.HasPrefix(c.Request.URL.Path, "/v1/images/generations") {
		modelRequest.Model = common.GetStringIfEmpty(modelRequest.Model, "dall-e")
	} else if strings.HasPrefix(c.Request.URL.Path, "/v1/images/edits") {
		//modelRequest.Model = common.GetStringIfEmpty(c.PostForm("model"), "gpt-image-1")
		contentType := c.ContentType()
		if slices.Contains([]string{gin.MIMEPOSTForm, gin.MIMEMultipartPOSTForm}, contentType) {
			req, err := getModelFromRequest(c)
			if err == nil && req.Model != "" {
				modelRequest.Model = req.Model
			}
		}
	}
	if strings.HasPrefix(c.Request.URL.Path, "/v1/audio") {
		relayMode := relayconstant.RelayModeAudioSpeech
		if strings.HasPrefix(c.Request.URL.Path, "/v1/audio/speech") {

			modelRequest.Model = common.GetStringIfEmpty(modelRequest.Model, "tts-1")
		} else if strings.HasPrefix(c.Request.URL.Path, "/v1/audio/translations") {
			// 先尝试从请求读取
			if req, err := getModelFromRequest(c); err == nil && req.Model != "" {
				modelRequest.Model = req.Model
			}
			modelRequest.Model = common.GetStringIfEmpty(modelRequest.Model, "whisper-1")
			relayMode = relayconstant.RelayModeAudioTranslation
		} else if strings.HasPrefix(c.Request.URL.Path, "/v1/audio/transcriptions") {
			// 先尝试从请求读取
			if req, err := getModelFromRequest(c); err == nil && req.Model != "" {
				modelRequest.Model = req.Model
			}
			modelRequest.Model = common.GetStringIfEmpty(modelRequest.Model, "whisper-1")
			relayMode = relayconstant.RelayModeAudioTranscription
		}
		c.Set("relay_mode", relayMode)
	}
	if strings.HasPrefix(c.Request.URL.Path, "/pg/chat/completions") {
		// playground chat completions
		req, err := getModelFromRequest(c)
		if err != nil {
			return nil, false, err
		}
		modelRequest.Model = req.Model
		modelRequest.Group = req.Group
		common.SetContextKey(c, constant.ContextKeyTokenGroup, modelRequest.Group)
	}

	return &modelRequest, shouldSelectChannel, nil
}

// TokenModelLimitAllows reports whether a token model-limit map authorizes
// model. Exact name, wildcard-normalized name, and routing-normalized name
// (modifiers and legacy aliases stripped) are all accepted. The Responses
// WebSocket relay shares this rule so both transports admit the same names.
func TokenModelLimitAllows(limit map[string]bool, model string, catalogModels ...string) bool {
	return service.TokenModelLimitAllows(limit, model, catalogModels...)
}

// 修复 #4834: GET /v1/video/generations/:task_id && /v1/video/:task_id 此前不解析 model，
// 当 token 启用「可用模型限制」时，下游 modelLimitEnable 校验会因
// modelRequest.Model 为空而误报 "This token has no access to model"。
// 从已存储的任务记录中回填 OriginModelName 即可让校验走在正确的模型上。
func getTaskOriginModelName(c *gin.Context) string {
	if !common.GetContextKeyBool(c, constant.ContextKeyTokenModelLimitEnabled) {
		return ""
	}

	taskId := c.Param("task_id")
	if taskId == "" {
		return ""
	}

	userId := c.GetInt("id")
	if task, exist, err := model.GetByTaskId(userId, taskId); err == nil && exist && task != nil {
		return task.Properties.OriginModelName
	}
	return ""
}

// SetupChannelTestContext prepares the relay context for a channel test and binds
// the explicitly requested key. A channel test names the key it wants to
// exercise, so key selection is bypassed: the key is used even when it is
// disabled or bound to a user, which lets an operator confirm whether that key
// works again.
func SetupChannelTestContext(c *gin.Context, channel *model.Channel, modelName string, key string, keyIndex int) *types.NewAPIError {
	if newAPIError := applySelectedChannelContext(c, channel, modelName); newAPIError != nil {
		return newAPIError
	}
	return setSelectedChannelKey(c, channel, key, keyIndex)
}

// SetupContextForSelectedChannel prepares the relay context for a channel chosen
// by the distributor and selects the key that serves the request.
func SetupContextForSelectedChannel(c *gin.Context, channel *model.Channel, modelName string) *types.NewAPIError {
	return SetupContextForSelectedChannelExcluding(c, channel, modelName, nil)
}

func SetupContextForSelectedChannelExcluding(c *gin.Context, channel *model.Channel, modelName string, excludedIDs []int64) *types.NewAPIError {
	state := service.RequestPolicy(c)
	var affinityErr *types.NewAPIError
	channel, affinityErr = service.ResponsesAffinityChannel(c, channel, modelName)
	if affinityErr != nil {
		return affinityErr
	}
	entryID := state.KeyRouteEntryID
	affinityEntryID := int64(0)
	if channel != nil {
		affinityEntryID = service.ResponsesAffinityKeyEntryID(c, channel.Id)
	}
	if affinityEntryID > 0 {
		entryID = affinityEntryID
	}
	c.Set("channel_capacity_fixed_key", entryID > 0)
	state.KeyRouteEntryID = 0
	if entryID > 0 {
		if exactIndex := slices.Index(channel.KeyEntryIDs, entryID); exactIndex >= 0 {
			// The route (or an encrypted producer) named this exact allocation.
			// Direct selection keeps it even when a bound user owns none and
			// when the channel's own random/polling policy would draw another.
			// A failed or disabled allocation is refused so the caller can fail
			// over to the next eligible route entry, and setup never polls or
			// rewrites channel info for an exact selection.
			if slices.Contains(excludedIDs, entryID) {
				return types.NewError(model.ErrChannelKeyEntryNotFound, types.ErrorCodeChannelKeyScopeUnsatisfied)
			}
			if status, found := channel.ChannelInfo.MultiKeyStatusList[exactIndex]; found && status != common.ChannelStatusEnabled {
				return types.NewError(errors.New("no enabled key serves this request"), types.ErrorCodeChannelKeyScopeUnsatisfied, types.ErrOptionWithStatusCode(http.StatusServiceUnavailable))
			}
			if !channel.KeyServesModel(exactIndex, modelName) {
				return types.NewError(errors.New("no enabled key serves this request"), types.ErrorCodeChannelKeyScopeUnsatisfied, types.ErrOptionWithStatusCode(http.StatusServiceUnavailable))
			}
			if owner := channel.ChannelInfo.MultiKeyUsers[exactIndex]; owner != 0 && owner != c.GetInt("id") {
				return types.NewError(errors.New("no enabled key serves this request"), types.ErrorCodeChannelKeyScopeUnsatisfied, types.ErrOptionWithStatusCode(http.StatusServiceUnavailable))
			}
			if len(channel.ChannelInfo.ModelUnavailable) > 0 {
				// Reuse the model's mapped-credential availability rule restricted
				// to this allocation, without changing the cached channel's maps.
				candidate := *channel
				candidate.ChannelInfo.IsMultiKey = true
				candidate.ChannelInfo.MultiKeyStatusList = make(map[int]int, len(channel.KeyEntryIDs))
				for position := range channel.KeyEntryIDs {
					if position != exactIndex {
						candidate.ChannelInfo.MultiKeyStatusList[position] = common.ChannelStatusManuallyDisabled
					}
				}
				if candidate.ModelUnavailableForServingKeys(modelName, c.GetInt("id")) {
					return types.NewError(errors.New("no enabled key serves this request"), types.ErrorCodeChannelKeyScopeUnsatisfied, types.ErrOptionWithStatusCode(http.StatusServiceUnavailable))
				}
			}
			if newAPIError := applySelectedChannelContext(c, channel, modelName); newAPIError != nil {
				return newAPIError
			}
			keys := channel.GetKeys()
			if newAPIError := setSelectedChannelKey(c, channel, keys[exactIndex], exactIndex); newAPIError != nil {
				return newAPIError
			}
			if !slices.Contains(state.TriedKeyEntryIDs, entryID) {
				state.TriedKeyEntryIDs = append(state.TriedKeyEntryIDs, entryID)
			}
			service.RememberResponsesEncryptedSelection(c)
			return nil
		}
	}
	if newAPIError := applySelectedChannelContext(c, channel, modelName); newAPIError != nil {
		return newAPIError
	}
	if affinityEntryID > 0 && !slices.Contains(channel.KeyEntryIDs, affinityEntryID) {
		return types.NewError(model.ErrChannelKeyEntryNotFound, types.ErrorCodeChannelKeyScopeUnsatisfied)
	}
	if entryID > 0 && slices.Contains(channel.KeyEntryIDs, entryID) {
		excludedIDs = slices.Clone(excludedIDs)
		for _, id := range channel.KeyEntryIDs {
			if id != entryID && !slices.Contains(excludedIDs, id) {
				excludedIDs = append(excludedIDs, id)
			}
		}
	}
	// A key bound to the requesting user belongs to that user alone, and a
	// per-key model scope decides which key serves this model.
	key, index, newAPIError := channel.GetNextEnabledKeyFor(modelName, c.GetInt("id"), excludedIDs...)
	if newAPIError != nil {
		return newAPIError
	}
	if newAPIError := setSelectedChannelKey(c, channel, key, index); newAPIError != nil {
		return newAPIError
	}
	if entryID := channel.ChannelKeyEntryID(index); entryID > 0 && !slices.Contains(state.TriedKeyEntryIDs, entryID) {
		state.TriedKeyEntryIDs = append(state.TriedKeyEntryIDs, entryID)
	}
	service.RememberResponsesEncryptedSelection(c)
	return nil
}

// NextModelKeyRouteEntryID returns the saved model route entry a capacity
// retry of channel should try next, after the entries already excluded. It
// reads the same ordered route the distributor used, so a saturated allocation
// is followed by the next saved or priority-ranked sibling, never a random one.
func NextModelKeyRouteEntryID(c *gin.Context, channel *model.Channel, modelName, group string, excludedIDs []int64) (int64, bool) {
	if c == nil || channel == nil {
		return 0, false
	}
	if group == "auto" {
		group = common.GetContextKeyString(c, constant.ContextKeyAutoGroup)
	}
	state := service.RequestPolicy(c)
	userID := c.GetInt("id")
	for _, ref := range model.ModelKeyRouteFor(group, modelName) {
		if ref.ChannelID != channel.Id || ref.EntryID <= 0 || slices.Contains(excludedIDs, ref.EntryID) || slices.Contains(state.TriedKeyEntryIDs, ref.EntryID) {
			continue
		}
		index := slices.Index(channel.KeyEntryIDs, ref.EntryID)
		if index < 0 || index >= len(channel.GetKeys()) || !channel.KeyServesModel(index, modelName) {
			continue
		}
		if status, exists := channel.ChannelInfo.MultiKeyStatusList[index]; exists && status != common.ChannelStatusEnabled {
			continue
		}
		if owner := channel.ChannelInfo.MultiKeyUsers[index]; owner != 0 && owner != userID {
			continue
		}
		return ref.EntryID, true
	}
	return 0, false
}

// SetupContextForReservedChannelAllocation revalidates and binds the exact Key
// already counted by a queue grant. No random Key selection follows a grant.
func SetupContextForReservedChannelAllocation(c *gin.Context, channel *model.Channel, modelName string, selected model.ChannelAllocation) *types.NewAPIError {
	var affinityErr *types.NewAPIError
	channel, affinityErr = service.ResponsesAffinityChannel(c, channel, modelName)
	if affinityErr != nil {
		return affinityErr
	}
	if entryID := service.ResponsesAffinityKeyEntryID(c, channel.Id); entryID > 0 && entryID != selected.EntryID {
		return types.NewError(model.ErrChannelKeyEntryRevisionStale, types.ErrorCodeChannelKeyScopeUnsatisfied)
	}
	index := slices.Index(channel.KeyEntryIDs, selected.EntryID)
	current, ok := channel.ChannelAllocationByPosition(index)
	if !ok || current.ChannelID != selected.ChannelID || current.AuthorizationEpoch != selected.AuthorizationEpoch || current.Revision != selected.Revision || current.Key != selected.Key {
		return types.NewError(model.ErrChannelKeyEntryRevisionStale, types.ErrorCodeChannelKeyScopeUnsatisfied)
	}
	excluded := make([]int64, 0, len(channel.KeyEntryIDs)-1)
	for _, id := range channel.KeyEntryIDs {
		if id != selected.EntryID {
			excluded = append(excluded, id)
		}
	}
	key, position, apiErr := channel.GetNextEnabledKeyFor(modelName, c.GetInt("id"), excluded...)
	if apiErr != nil {
		return apiErr
	}
	if apiErr := applySelectedChannelContext(c, channel, modelName); apiErr != nil {
		return apiErr
	}
	if apiErr := setSelectedChannelKey(c, channel, key, position); apiErr != nil {
		return apiErr
	}
	service.RememberResponsesEncryptedSelection(c)
	return nil
}

// setSelectedChannelKey freezes the selected credential, allocation policy and
// independently chosen address for one attempt. No transport redraws the pool.
func setSelectedChannelKey(c *gin.Context, channel *model.Channel, key string, index int) *types.NewAPIError {
	if channel == nil {
		return types.NewError(errors.New("channel is nil"), types.ErrorCodeGetChannelFailed, types.ErrOptionWithSkipRetry())
	}
	// Clear all attempt-scoped selection before any validation can fail, so a
	// rejected retry cannot inherit credentials, mapping, allocation or URL.
	service.ClearSelectedChannelAllocation(c)
	common.SetContextKey(c, constant.ContextKeyChannelAllocation, model.ChannelAllocation{})
	common.SetContextKey(c, constant.ContextKeyChannelKey, "")
	common.SetContextKey(c, constant.ContextKeyChannelKeyProtocol, dto.ChannelUpstreamProtocolInherit)
	common.SetContextKey(c, constant.ContextKeyChannelIsMultiKey, false)
	common.SetContextKey(c, constant.ContextKeyChannelMultiKeyIndex, 0)
	common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, "")
	common.SetContextKey(c, constant.ContextKeyChannelModelMapping, "")

	// A pinned single-Key diagnostic uses -1 as its retry sentinel, but its
	// authoritative allocation and per-Key settings still live at position 0.
	if index == -1 && !channel.ChannelInfo.IsMultiKey && key != "" && strings.TrimSpace(key) == strings.TrimSpace(channel.Key) {
		index = 0
	}
	if channel.ChannelInfo.IsMultiKey {
		keys := channel.GetKeys()
		if index < 0 || index >= len(keys) || strings.TrimSpace(keys[index]) != strings.TrimSpace(key) {
			return types.NewError(errors.New("channel key allocation changed, retry the request"), types.ErrorCodeChannelKeyScopeUnsatisfied, types.ErrOptionWithSkipRetry())
		}
	} else if index != 0 || strings.TrimSpace(key) != strings.TrimSpace(channel.Key) {
		return types.NewError(errors.New("channel key allocation changed, retry the request"), types.ErrorCodeChannelKeyScopeUnsatisfied, types.ErrOptionWithSkipRetry())
	}
	mapping, err := channel.GetModelMappingForKey(index)
	if err != nil {
		return types.NewError(err, types.ErrorCodeChannelModelMappedError, types.ErrOptionWithSkipRetry())
	}
	baseURL, err := channel.SelectUpstreamBaseURL()
	if err != nil {
		return types.NewErrorWithStatusCode(errors.New(i18n.T(c, i18n.MsgRelayChannelEndpointInvalid)), types.ErrorCodeInvalidRequest, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
	}
	common.SetContextKey(c, constant.ContextKeyChannelModelMapping, mapping)
	common.SetContextKey(c, constant.ContextKeyChannelIsMultiKey, channel.ChannelInfo.IsMultiKey)
	common.SetContextKey(c, constant.ContextKeyChannelMultiKeyIndex, index)
	protocol := channel.KeyUpstreamProtocol(index)
	if allocation, ok := channel.ChannelAllocationByPosition(index); ok && strings.TrimSpace(allocation.Key) == strings.TrimSpace(key) {
		service.SetSelectedChannelAllocation(c, allocation.EntryID, allocation.Revision)
		common.SetContextKey(c, constant.ContextKeyChannelAllocation, allocation)
		protocol = allocation.UpstreamProtocol
	}
	common.SetContextKey(c, constant.ContextKeyChannelKey, key)
	common.SetContextKey(c, constant.ContextKeyChannelKeyProtocol, protocol)
	common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, baseURL)
	return nil
}

// applySelectedChannelContext copies the selected channel's configuration into the
// relay context, before the key that serves the request is chosen.
func applySelectedChannelContext(c *gin.Context, channel *model.Channel, modelName string) *types.NewAPIError {
	c.Set("original_model", modelName) // for retry
	expectedPlugin := c.GetString("expected_task_plugin_key")
	if channel != nil {
		if canonical := common.GetContextKeyString(c, constant.ContextKeyCanonicalModel); canonical != "" &&
			(modelName != canonical || !channel.AdmitsModelIdentity(common.GetContextKeyString(c, constant.ContextKeyRequestedModel), canonical, common.GetContextKeyString(c, constant.ContextKeyCatalogModel))) {
			return types.NewErrorWithStatusCode(errors.New("channel does not admit the resolved model identity"), types.ErrorCodeAccessDenied, http.StatusForbidden, types.ErrOptionWithSkipRetry())
		}
	}
	if channel == nil {
		logTaskPluginChannelDecision(c, nil, modelName, "channel_rejected", "nil_channel")
		return types.NewError(errors.New("channel is nil"), types.ErrorCodeGetChannelFailed, types.ErrOptionWithSkipRetry())
	}
	if expectedPlugin != "" && !channelMatchesExpectedTaskPlugin(c, channel, expectedPlugin) {
		logTaskPluginChannelDecision(c, channel, modelName, "channel_rejected", "identity_mismatch")
		return types.NewError(
			errors.New("selected channel does not match the pinned task plugin"),
			types.ErrorCodeGetChannelFailed,
			types.ErrOptionWithSkipRetry(),
		)
	}
	if index, matched := pinnedEndpointCandidateForChannel(c, channel, expectedPlugin); matched {
		previousPlugin := ""
		var selected *jsplugin.LoadedPlugin
		var generation *jsplugin.RoutingGeneration
		if value, exists := c.Get(jsplugin.ContextKeyPinnedEndpoint); exists {
			if pinned, ok := value.(jsplugin.PinnedEndpoint); ok && index < len(pinned.Candidates) && pinned.Candidates[index].Plugin != pinned.Plugin {
				candidate := pinned.Candidates[index]
				previousPlugin, selected, generation = pinned.Plugin.Meta.Key, candidate.Plugin, pinned.Generation
				pinned.Plugin = candidate.Plugin
				pinned.Protocol = candidate.Protocol
				pinned.Operation = candidate.Operation
				c.Set(jsplugin.ContextKeyPinnedEndpoint, pinned)
			}
		} else if value, exists := c.Get(jsplugin.ContextKeyPinnedRoute); exists {
			if pinned, ok := value.(jsplugin.PinnedRoute); ok && pinned.Plugin != nil && pinned.Candidates[index].Plugin != pinned.Plugin {
				candidate := pinned.Candidates[index]
				previousPlugin, selected, generation = pinned.Plugin.Meta.Key, candidate.Plugin, pinned.Generation
				pinned.Plugin = candidate.Plugin
				pinned.Route = candidate.Route
				c.Set(jsplugin.ContextKeyPinnedRoute, pinned)
			}
		}
		if selected != nil {
			c.Set(jsplugin.ContextKeyPinnedPlugin, jsplugin.PinnedPlugin{Generation: generation, Plugin: selected})
			c.Set("expected_task_plugin_key", selected.Meta.Key)
			c.Set("task_plugin_key", selected.Meta.Key)
			c.Set("platform", selected.Meta.Key)
			logger.LogDebug(
				c,
				"task_plugin subsystem=endpoint event=provider_selected generation=%d previous_plugin=%q plugin=%q model=%q channel_id=%d channel_type=%d",
				generation.Number,
				previousPlugin,
				selected.Meta.Key,
				modelName,
				channel.Id,
				channel.Type,
			)
		}
	}
	common.SetContextKey(c, constant.ContextKeyChannelId, channel.Id)
	common.SetContextKey(c, constant.ContextKeyChannelName, channel.Name)
	common.SetContextKey(c, constant.ContextKeyChannelType, channel.Type)
	common.SetContextKey(c, constant.ContextKeyChannelCreateTime, channel.CreatedTime)
	common.SetContextKey(c, constant.ContextKeyChannelSetting, channel.GetSetting())
	otherSettings := channel.GetOtherSettings()
	// An ordinary request on a task plugin channel runs on the relay routes of
	// its plugin, pinned for the request like a task relay pins its plugin.
	var providerPlugin any
	if channel.Type == constant.ChannelTypeTaskPlugin && c.GetString("expected_task_plugin_key") == "" {
		generation := jsplugin.DefaultRegistry.Generation()
		if plugin, ok := generation.Get(channel.GetSetting().TaskPluginKey); ok && plugin.Meta.HasProviderPart() {
			providerPlugin = jsplugin.PinnedPlugin{Generation: generation, Plugin: plugin}
			otherSettings.AdvancedCustom = plugin.Meta.ChannelRelayConfig(plugin.ChannelConfigFor(otherSettings.PluginConfig))
		}
	}
	common.SetContextKey(c, constant.ContextKeyChannelOtherSetting, otherSettings)
	common.SetContextKey(c, constant.ContextKeyProviderPlugin, providerPlugin)
	switch channel.Type {
	case constant.ChannelTypeTaskPlugin:
		c.Set("task_plugin_key", channel.GetSetting().TaskPluginKey)
	case constant.ChannelTypeNewAPI:
		// The bound plugin verified above executes; ordinary requests through
		// the same gateway channel carry no pinned plugin.
		if executing := c.GetString("expected_task_plugin_key"); executing != "" {
			c.Set("task_plugin_key", executing)
		}
	}
	logTaskPluginChannelDecision(c, channel, modelName, "channel_selected", "")
	paramOverride := channel.GetParamOverride()
	headerOverride := channel.GetHeaderOverride()
	if mergedParam, applied := service.ApplyChannelAffinityOverrideTemplate(c, paramOverride); applied {
		paramOverride = mergedParam
	}
	common.SetContextKey(c, constant.ContextKeyChannelParamOverride, paramOverride)
	common.SetContextKey(c, constant.ContextKeyChannelHeaderOverride, headerOverride)
	if nil != channel.OpenAIOrganization && *channel.OpenAIOrganization != "" {
		common.SetContextKey(c, constant.ContextKeyChannelOrganization, *channel.OpenAIOrganization)
	}
	common.SetContextKey(c, constant.ContextKeyChannelAutoBan, channel.GetAutoBan())
	common.SetContextKey(c, constant.ContextKeyChannelModelMapping, channel.GetModelMapping())
	common.SetContextKey(c, constant.ContextKeyChannelStatusCodeMapping, channel.GetStatusCodeMapping())

	common.SetContextKey(c, constant.ContextKeySystemPromptOverride, false)

	// TODO: api_version统一
	switch channel.Type {
	case constant.ChannelTypeAzure:
		c.Set("api_version", channel.Other)
	case constant.ChannelTypeVertexAi:
		c.Set("region", channel.Other)
	case constant.ChannelTypeXunfei:
		c.Set("api_version", channel.Other)
	case constant.ChannelTypeGemini:
		c.Set("api_version", channel.Other)
	case constant.ChannelTypeAli:
		c.Set("plugin", channel.Other)
	case constant.ChannelCloudflare:
		c.Set("api_version", channel.Other)
	case constant.ChannelTypeMokaAI:
		c.Set("api_version", channel.Other)
	case constant.ChannelTypeCoze:
		c.Set("bot_id", channel.Other)
	}
	return nil
}

// extractModelNameFromGeminiPath 从 Gemini API URL 路径中提取模型名
// 输入格式: /v1beta/models/gemini-2.0-flash:generateContent
// 输出: gemini-2.0-flash
func extractModelNameFromGeminiPath(path string) string {
	// 查找 "/models/" 的位置
	modelsPrefix := "/models/"
	modelsIndex := strings.Index(path, modelsPrefix)
	if modelsIndex == -1 {
		return ""
	}

	// 从 "/models/" 之后开始提取
	startIndex := modelsIndex + len(modelsPrefix)
	if startIndex >= len(path) {
		return ""
	}

	// 查找 ":" 的位置，模型名在 ":" 之前
	colonIndex := strings.Index(path[startIndex:], ":")
	if colonIndex == -1 {
		// 如果没有找到 ":"，返回从 "/models/" 到路径结尾的部分
		return path[startIndex:]
	}

	// 返回模型名部分
	return path[startIndex : startIndex+colonIndex]
}
