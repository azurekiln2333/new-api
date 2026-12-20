package service

import (
	"context"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/MoeForge/moego/ojson"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
)

const responsesAffinityContextKey = "responses_encrypted_affinity"
const responsesWebSocketRequestContextKey = "responses_websocket_request"

// MarkResponsesWebSocketRequest identifies an upgraded transport whose HTTP
// handshake is committed while each response.create turn remains retryable.
func MarkResponsesWebSocketRequest(c *gin.Context) {
	if c != nil {
		c.Set(responsesWebSocketRequestContextKey, true)
	}
}

// Ciphertext belongs to a channel and stable allocation, not to a polling
// position. Ordinary requests retain the existing saved-route/affinity order.
type responsesAffinityState struct {
	bodyStorage      common.BodyStorage
	modelName        string
	scope            string
	ttl              int
	group            string
	producerGroup    string
	recoveryChannel  int
	meta             channelAffinityMeta
	mode             string
	modeSource       string
	producer         *model.ChannelAffinityBinding
	encrypted        bool
	unavailable      bool
	recoveryAllowed  bool
	dropped          bool
	produced         bool
	worked           bool
	persistAttempted bool
	ordinaryRefusal  bool
}

func responsesAffinity(c *gin.Context) *responsesAffinityState {
	if c == nil {
		return nil
	}
	value, _ := c.Get(responsesAffinityContextKey)
	state, _ := value.(*responsesAffinityState)
	return state
}

func prepareResponsesAffinity(c *gin.Context, modelName, group string) *responsesAffinityState {
	if c == nil {
		return nil
	}
	if state := responsesAffinity(c); state != nil {
		return state
	}
	c.Set(responsesAffinityContextKey, (*responsesAffinityState)(nil))
	if c.Request == nil || c.Request.URL == nil || c.Request.Method != http.MethodPost ||
		c.Request.URL.Path != "/v1/responses" || c.GetInt("id") <= 0 {
		return nil
	}
	storage, err := common.GetBodyStorage(c)
	if err != nil {
		return nil
	}
	raw, err := storage.Bytes()
	if err != nil {
		return nil
	}
	state := &responsesAffinityState{group: group, modelName: modelName, bodyStorage: storage}
	var input ojson.Result
	// Typed request decoding honors the final duplicate member. Iterate the
	// object once with the same case-insensitive field matching and final-member
	// rule instead of routing on a first-match path.
	ojson.ParseBytes(raw).ForEach(func(key, value ojson.Result) bool {
		if strings.EqualFold(key.String(), "input") {
			input = value
		}
		return true
	})
	input.ForEach(func(_, item ojson.Result) bool {
		if responsesEncryptedItem(item) {
			state.encrypted = true
			return false
		}
		return true
	})
	meta, mode, source, matched := matchChannelAffinityRule(c, modelName, group)
	if matched && mode != "off" && len(meta.CacheKey) <= 8192 {
		// The matched rule owns model/group/rule-name scoping. User identity
		// always isolates durable producer bindings, including public Keys.
		encoded, err := common.Marshal([]any{c.GetInt("id"), meta.ProducerScope})
		if err != nil {
			return nil
		}
		state.scope = hex.EncodeToString(common.Sha256Raw(encoded))
		state.meta, state.mode, state.modeSource = meta, mode, source
		state.ttl = meta.TTLSeconds
		if state.ttl <= 0 {
			state.ttl = 3600
		}
	}
	c.Set(responsesAffinityContextKey, state)
	if state.encrypted && state.scope != "" {
		setChannelAffinityContext(c, state.meta)
		policy := RequestPolicy(c)
		policy.SessionMode, policy.SessionModeSource, policy.RuleName = state.mode, state.modeSource, state.meta.RuleName
	}
	if !state.encrypted || state.scope == "" {
		return state
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 2*time.Second)
	defer cancel()
	state.producer, err = model.GetResponsesAffinityBinding(ctx, state.scope, time.Now().Unix())
	if err != nil {
		// An uncertain authoritative read must not fall through to the old
		// channel-only cache and send ciphertext to a random sibling Key.
		state.unavailable = true
		state.recoveryAllowed = common.RetryTimes > 0
		logger.LogWarn(c, common.LogText("Responses encrypted context producer lookup unavailable"))
	}
	return state
}

// RefreshResponsesEncryptedInput runs after ingress, before admission/billing.
// It keeps an unsent selection when the effective affinity and encryption
// decision is unchanged, and reselects when ingress changes that decision.
func RefreshResponsesEncryptedInput(c *gin.Context, modelName, group string) bool {
	state := responsesAffinity(c)
	if state == nil {
		return false
	}
	storage, err := common.GetBodyStorage(c)
	if err != nil || storage == state.bodyStorage {
		return false
	}
	raw, err := storage.Bytes()
	if err != nil {
		return false
	}
	var input ojson.Result
	ojson.ParseBytes(raw).ForEach(func(key, value ojson.Result) bool {
		if strings.EqualFold(key.String(), "input") {
			input = value
		}
		return true
	})
	containsEncryptedContext := false
	input.ForEach(func(_, item ojson.Result) bool {
		containsEncryptedContext = containsEncryptedContext || responsesEncryptedItem(item)
		return !containsEncryptedContext
	})
	scope := ""
	meta, mode, _, matched := matchChannelAffinityRule(c, modelName, group)
	if matched && mode != "off" && len(meta.CacheKey) <= 8192 {
		encoded, marshalErr := common.Marshal([]any{c.GetInt("id"), meta.ProducerScope})
		if marshalErr == nil {
			scope = hex.EncodeToString(common.Sha256Raw(encoded))
		}
	}
	if containsEncryptedContext == state.encrypted && scope == state.scope &&
		modelName == state.modelName && group == state.group {
		// The distributed channel/Key has not become unsafe for these bytes.
		// Ingress can still redact text or add instructions; its unsent route
		// selection remains the saved first candidate.
		state.bodyStorage = storage
		return false
	}
	c.Set(responsesAffinityContextKey, (*responsesAffinityState)(nil))
	policy := RequestPolicy(c)
	policy.EncryptedContextChannelIDs = nil
	policy.KeyRouteEntryID = 0
	policy.RoutedGroup = ""
	c.Set("channel_capacity_fixed_key", false)
	prepareResponsesAffinity(c, modelName, group)
	return true
}

func responsesItemField(item ojson.Result, name string) ojson.Result {
	var result ojson.Result
	item.ForEach(func(key, value ojson.Result) bool {
		if strings.EqualFold(key.String(), name) {
			result = value
		}
		return true
	})
	return result
}

func responsesEncryptedItem(item ojson.Result) bool {
	kind := responsesItemField(item, "type").String()
	encrypted := responsesItemField(item, "encrypted_content")
	return encrypted.Type == ojson.String && encrypted.String() != "" &&
		(kind == "reasoning" || kind == "function_call_output")
}

// ResponsesAffinityChannel reads the current channel and allocation together.
// Its snapshot revision is checked again by the ordinary admission boundary;
// credential replacement, retirement, scope and owner changes never grant a
// different credential permission to decrypt this conversation.
func ResponsesAffinityChannel(c *gin.Context, channel *model.Channel, modelName string) (*model.Channel, *types.NewAPIError) {
	state := responsesAffinity(c)
	if channel != nil && state != nil && state.encrypted && !state.dropped && state.unavailable &&
		(state.producer == nil || channel.Id != state.producer.ChannelID) {
		if state.recoveryChannel != 0 && state.recoveryChannel != channel.Id {
			return nil, types.NewError(model.ErrChannelKeyEntryNotFound, types.ErrorCodeChannelKeyScopeUnsatisfied, types.ErrOptionWithSkipRetry())
		}
		state.recoveryChannel = channel.Id
	}
	if channel == nil || state == nil || !state.encrypted || state.dropped || state.producer == nil ||
		state.producer.ChannelID != channel.Id {
		return channel, nil
	}
	if state.unavailable {
		return nil, types.NewError(model.ErrChannelKeyEntryNotFound, types.ErrorCodeChannelKeyScopeUnsatisfied)
	}
	current, err := model.ReadChannelKeyEntriesForAdmission(c.Request.Context(), channel.Id)
	if err == nil {
		index := slices.Index(current.KeyEntryIDs, state.producer.KeyEntryID)
		allocation, found := current.ChannelAllocationByPosition(index)
		usable := found && allocation.EntryID > 0 && allocation.Revision > 0 &&
			model.ChannelKeyFingerprint(allocation.Key) == state.producer.KeyFingerprint &&
			(allocation.UserID == 0 || allocation.UserID == c.GetInt("id")) && current.KeyServesModel(index, modelName)
		if status, exists := current.ChannelInfo.MultiKeyStatusList[index]; exists && status != common.ChannelStatusEnabled {
			usable = false
		}
		if usable {
			// Restrict availability and group checks to this exact allocation.
			// A healthy sibling is not proof that this producer remains usable.
			exact := *current
			exact.ChannelInfo.MultiKeyStatusList = make(map[int]int, len(current.KeyEntryIDs))
			for position := range current.KeyEntryIDs {
				if position != index {
					exact.ChannelInfo.MultiKeyStatusList[position] = common.ChannelStatusManuallyDisabled
				}
			}
			usable, _ = model.ChannelSatisfiesFilters(&exact, modelName, GetChannelConstraints(c).Filters, c.GetInt("id"))
			if usable && model.ChannelBudgetsEnabled() {
				allowed, budgetErr := model.ChannelBudgetAllows(c.Request.Context(), current.Id, []int64{allocation.EntryID})
				usable = budgetErr == nil && allowed[allocation.EntryID]
			}
			groups := []string{state.group}
			if state.group == "auto" {
				groups = GetRequestAutoGroups(c, common.GetContextKeyString(c, constant.ContextKeyUserGroup))
			}
			usable = usable && slices.ContainsFunc(groups, func(group string) bool {
				models := exact.EligibleModelsForUserGroup(group, c.GetInt("id"))
				if slices.Contains(models, modelName) || slices.Contains(models, ratio_setting.RoutingMatchModelName(modelName)) {
					state.producerGroup = group
					return true
				}
				return false
			})
		}
		if usable && current.Status == common.ChannelStatusEnabled {
			return current, nil
		}
	}
	markResponsesEncryptedProducerUnavailable(c, state.producer.ChannelID)
	return nil, types.NewError(model.ErrChannelKeyEntryNotFound, types.ErrorCodeChannelKeyScopeUnsatisfied)
}

func PreferredResponsesEncryptedProducer(c *gin.Context, modelName, group string) (*model.Channel, string) {
	state := prepareResponsesAffinity(c, modelName, group)
	if state == nil || !state.encrypted || state.producer == nil || state.dropped || state.unavailable {
		return nil, ""
	}
	channel, apiErr := ResponsesAffinityChannel(c, &model.Channel{Id: state.producer.ChannelID}, modelName)
	if apiErr != nil {
		return nil, ""
	}
	selectedGroup := state.producerGroup
	if group == "auto" {
		common.SetContextKey(c, constant.ContextKeyAutoGroup, selectedGroup)
	}
	policy := RequestPolicy(c)
	if state.scope != "" {
		setChannelAffinityContext(c, state.meta)
		policy.SessionMode, policy.SessionModeSource, policy.RuleName = state.mode, state.modeSource, state.meta.RuleName
	}
	policy.AddEvent(PolicyEvent{ChannelID: channel.Id, Group: selectedGroup,
		Decision: PolicyDecision{Action: "select", Reason: "responses_encrypted_producer", Source: "session_rule"}})
	return channel, selectedGroup
}

func markResponsesEncryptedProducerUnavailable(c *gin.Context, channelID int) {
	state := responsesAffinity(c)
	if state == nil || !state.encrypted || state.dropped {
		return
	}
	if state.producer == nil && channelID > 0 {
		state.producer = &model.ChannelAffinityBinding{ChannelID: channelID}
	}
	state.unavailable = true
	state.recoveryAllowed = common.RetryTimes > 0
	excludeResponsesEncryptedChannel(c, channelID)
}

func ResponsesEncryptedProducerUnavailable(c *gin.Context) bool {
	state := responsesAffinity(c)
	return state != nil && state.unavailable
}

// ResponsesAffinityKeyEntryID constrains all Key redraws, including capacity
// traversal, to the same stable producer until one explicit recovery.
func ResponsesAffinityKeyEntryID(c *gin.Context, channelID int) int64 {
	state := responsesAffinity(c)
	if state == nil || !state.encrypted || state.dropped || state.unavailable || state.producer == nil || state.producer.ChannelID != channelID {
		return 0
	}
	return state.producer.KeyEntryID
}

// ResponsesEncryptedConnectionMustReconnect prevents a socket retained from a
// previous turn from bypassing a newly restored producer or its availability.
func ResponsesEncryptedConnectionMustReconnect(c *gin.Context, modelName, group string, channelID int, keyEntryID int64) bool {
	state := prepareResponsesAffinity(c, modelName, group)
	if state == nil || !state.encrypted || state.dropped || state.producer == nil {
		return false
	}
	if !state.unavailable {
		_, _ = ResponsesAffinityChannel(c, &model.Channel{Id: state.producer.ChannelID}, modelName)
	}
	return state.unavailable || state.producer.ChannelID != channelID || state.producer.KeyEntryID != keyEntryID
}

// RememberResponsesEncryptedSelection also protects pre-upgrade conversations:
// their first exact attempt can fail, but subsequent selection must not hand
// the same opaque input to another Key or channel.
func RememberResponsesEncryptedSelection(c *gin.Context) {
	state := responsesAffinity(c)
	if state == nil || !state.encrypted || state.dropped || state.unavailable {
		return
	}
	allocation, ok := common.GetContextKeyType[model.ChannelAllocation](c, constant.ContextKeyChannelAllocation)
	if !ok || allocation.EntryID <= 0 || allocation.ChannelID != c.GetInt("channel_id") {
		return
	}
	if state.producer == nil {
		state.producer = &model.ChannelAffinityBinding{ChannelID: allocation.ChannelID, KeyEntryID: allocation.EntryID,
			KeyFingerprint: model.ChannelKeyFingerprint(allocation.Key)}
	}
	c.Set("channel_capacity_fixed_key", true)
}

func excludeResponsesEncryptedChannel(c *gin.Context, channelID int) {
	policy := RequestPolicy(c)
	if channelID > 0 && !slices.Contains(policy.EncryptedContextChannelIDs, channelID) {
		policy.EncryptedContextChannelIDs = append(policy.EncryptedContextChannelIDs, channelID)
	}
	policy.KeyRouteEntryID = 0
}

func responsesRecoveryAllowed(c *gin.Context, state *responsesAffinityState, remaining int) bool {
	_, pinned, _ := GetChannelConstraints(c).ResolvedPin()
	webSocketTurn := c.GetBool(responsesWebSocketRequestContextKey)
	return state != nil && state.encrypted && !state.dropped && remaining > 0 && !pinned &&
		c.Request != nil && c.Request.Context().Err() == nil && (webSocketTurn || !c.Writer.Written())
}

func ResponsesEncryptedCanRecover(c *gin.Context, remaining int) bool {
	return responsesRecoveryAllowed(c, responsesAffinity(c), remaining)
}

// ResponsesEncryptedProducerRejected authorizes only a producer's local
// unavailability, not an ordinary upstream error. It selects another channel
// without sending the opaque body; Prepare performs the atomic body rewrite.
func ResponsesEncryptedProducerRejected(c *gin.Context, channelID int, apiErr *types.NewAPIError, remaining int) bool {
	state := responsesAffinity(c)
	if apiErr == nil || !responsesRecoveryAllowed(c, state, remaining) || state.recoveryChannel != 0 ||
		state.producer != nil && state.producer.ChannelID != channelID {
		return false
	}
	if !IsChannelCapacityError(apiErr) && !IsChannelBudgetCandidateRejection(c, apiErr) &&
		apiErr.GetErrorCode() != types.ErrorCodeChannelKeyScopeUnsatisfied && apiErr.GetErrorCode() != types.ErrorCodeChannelNoAvailableKey {
		return false
	}
	if state.producer == nil {
		state.producer = &model.ChannelAffinityBinding{ChannelID: channelID}
	}
	state.unavailable, state.recoveryAllowed = true, true
	excludeResponsesEncryptedChannel(c, channelID)
	RequestPolicy(c).SessionMode = "prefer"
	c.Set(ginKeyChannelAffinitySkipRetry, false)
	return true
}

// ObserveResponsesEncryptedOutput records presence only, never ciphertext. The
// native response writer calls it before releasing an item to the client.
func ObserveResponsesEncryptedOutput(c *gin.Context, payload []byte) {
	state := responsesAffinity(c)
	if state == nil || state.scope == "" || state.persistAttempted {
		return
	}
	root := ojson.ParseBytes(payload)
	for _, path := range []string{"output", "response.output"} {
		root.Get(path).ForEach(func(_, item ojson.Result) bool {
			state.produced = state.produced || responsesEncryptedItem(item)
			return !state.produced
		})
	}
	switch root.Get("type").String() {
	case "response.output_item.added", "response.output_item.done":
		state.produced = state.produced || responsesEncryptedItem(root.Get("item"))
	}
	if state.produced {
		RecordResponsesEncryptedProducer(c)
	}
}

func RecordResponsesEncryptedProducer(c *gin.Context) {
	state := responsesAffinity(c)
	if state == nil || state.scope == "" || !state.produced || state.persistAttempted || c.Request == nil {
		return
	}
	allocation, ok := common.GetContextKeyType[model.ChannelAllocation](c, constant.ContextKeyChannelAllocation)
	if !ok || allocation.EntryID <= 0 || allocation.ChannelID != c.GetInt("channel_id") {
		return
	}
	// At most one bounded SQL attempt per upstream attempt, even on failure.
	// Subsequent stream chunks never repeatedly block on persistence.
	state.persistAttempted = true
	now := time.Now().Unix()
	binding := model.ChannelAffinityBinding{ScopeKey: state.scope, ChannelID: allocation.ChannelID,
		KeyEntryID: allocation.EntryID, KeyFingerprint: model.ChannelKeyFingerprint(allocation.Key), ExpiresAt: now + int64(state.ttl)}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(c.Request.Context()), 2*time.Second)
	defer cancel()
	if err := model.SaveResponsesAffinityBinding(ctx, binding, now); err != nil {
		logger.LogWarn(c, common.LogText("Responses encrypted context producer persistence unavailable"))
	}
}

// IsResponsesEncryptedContentError accepts only an actual upstream envelope,
// never prompt text, a local error or a generic provider 400.
func IsResponsesEncryptedContentError(apiErr *types.NewAPIError) bool {
	if apiErr == nil || RelayErrorSource(apiErr) != "upstream" {
		return false
	}
	code, errorType, message, ok := upstreamErrorEnvelope(apiErr)
	if !ok || errorType != "" && errorType != "invalid_request_error" && errorType != "upstream_error" {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(code)) {
	case "invalid_encrypted_content", "encrypted_content_error", "encrypted_content_decryption_failed":
		return true
	case "", "invalid_request_error", "bad_request", "400":
	default:
		return false
	}
	switch strings.ToLower(strings.TrimSuffix(strings.TrimSpace(message), ".")) {
	case "encrypted function output content could not be decrypted or decoded", "upstream encrypted content error":
		return true
	default:
		return false
	}
}

func ResponsesEncryptedRecoveryPending(c *gin.Context) bool {
	state := responsesAffinity(c)
	return state != nil && state.encrypted && !state.dropped && state.unavailable
}

func ResponsesEncryptedContextDropped(c *gin.Context) bool {
	state := responsesAffinity(c)
	return state != nil && state.dropped
}

// MarkResponsesEncryptedWork records billable output on an error response so
// the special encrypted-context retry cannot replay work already done upstream.
func MarkResponsesEncryptedWork(c *gin.Context) {
	if state := responsesAffinity(c); state != nil {
		state.worked = true
	}
}

// PrepareResponsesEncryptedContext runs after exact admission, before billing
// and dispatch. A capacity, budget or setup fallback must never forward opaque
// input to a different credential, even for a pre-upgrade conversation.
func PrepareResponsesEncryptedContext(c *gin.Context, info *relaycommon.RelayInfo) *types.NewAPIError {
	state := prepareResponsesAffinity(c, info.OriginModelName, info.TokenGroup)
	if state == nil {
		return nil
	}
	state.produced, state.persistAttempted = false, false
	if !state.encrypted || state.dropped {
		return nil
	}
	RememberResponsesEncryptedSelection(c)
	if state.producer == nil && !state.unavailable {
		return types.NewErrorWithStatusCode(errors.New("encrypted Responses producer has no stable allocation"), types.ErrorCodeChannelKeyScopeUnsatisfied,
			http.StatusServiceUnavailable, types.ErrOptionWithSkipRetry())
	}
	allocation, _ := common.GetContextKeyType[model.ChannelAllocation](c, constant.ContextKeyChannelAllocation)
	if !state.unavailable && state.producer != nil && state.producer.ChannelID == allocation.ChannelID &&
		state.producer.KeyEntryID == allocation.EntryID && state.producer.KeyFingerprint == model.ChannelKeyFingerprint(allocation.Key) {
		return nil
	}
	remaining := common.RetryTimes - info.RetryIndex
	if state.recoveryAllowed || info.RetryIndex > 0 {
		remaining++ // The already-authorized next attempt is within the original budget.
	}
	if !responsesRecoveryAllowed(c, state, remaining) {
		return types.NewErrorWithStatusCode(errors.New("encrypted Responses producer is unavailable"), types.ErrorCodeChannelKeyScopeUnsatisfied,
			http.StatusServiceUnavailable, types.ErrOptionWithSkipRetry())
	}
	if session, ok := info.Billing.(*BillingSession); ok {
		if _, settled := session.SettledFundingQuota(); settled {
			return types.NewError(errors.New("encrypted Responses recovery cannot replay settled work"), types.ErrorCodeBadResponse, types.ErrOptionWithSkipRetry())
		}
	}
	return dropResponsesEncryptedContext(c, info)
}

// RetryResponsesEncryptedContext uses the ordinary retry budget. A recognized
// encrypted refusal can recover directly; other unavailable-upstream failures
// recover only when the existing policy already permits another attempt.
// Ordinary 400s, hard pins, output and settled usage remain non-replayable.
func RetryResponsesEncryptedContext(c *gin.Context, info *relaycommon.RelayInfo, apiErr *types.NewAPIError, remaining int, retryAllowed bool) (bool, *types.NewAPIError) {
	state := responsesAffinity(c)
	if state != nil && apiErr != nil {
		received, hasStatus := apiErr.GetUpstreamStatusCode()
		state.ordinaryRefusal = !IsResponsesEncryptedContentError(apiErr) &&
			(apiErr.StatusCode == http.StatusBadRequest || hasStatus && received == http.StatusBadRequest)
	}
	if !responsesRecoveryAllowed(c, state, remaining) || state.ordinaryRefusal || state.worked ||
		!IsResponsesEncryptedContentError(apiErr) && !(retryAllowed && IsChannelFailure(apiErr)) {
		return false, nil
	}
	if session, ok := info.Billing.(*BillingSession); ok {
		if _, settled := session.SettledFundingQuota(); settled {
			return false, nil
		}
	}
	if err := dropResponsesEncryptedContext(c, info); err != nil {
		return false, err
	}
	excludeResponsesEncryptedChannel(c, c.GetInt("channel_id"))
	RequestPolicy(c).SessionMode = "prefer"
	c.Set(ginKeyChannelAffinitySkipRetry, false)
	return true, nil
}

func dropResponsesEncryptedContext(c *gin.Context, info *relaycommon.RelayInfo) *types.NewAPIError {
	state := responsesAffinity(c)
	request, ok := info.Request.(*dto.OpenAIResponsesRequest)
	if state == nil || !ok || state.dropped {
		return nil
	}
	var items []common.RawMessage
	if err := common.Unmarshal(request.Input, &items); err != nil {
		return types.NewError(errors.New("invalid Responses encrypted input"), types.ErrorCodeInvalidRequest, types.ErrOptionWithSkipRetry())
	}
	plain := make([]common.RawMessage, 0, len(items))
	changed := false
	for _, item := range items {
		parsed := ojson.ParseBytes(item)
		if !responsesEncryptedItem(parsed) {
			plain = append(plain, item)
			continue
		}
		changed = true
		kind := responsesItemField(parsed, "type").String()
		doc := ojson.NewDoc(slices.Clone(item))
		var encryptedAliases []string
		parsed.ForEach(func(key, _ ojson.Result) bool {
			if strings.EqualFold(key.String(), "encrypted_content") {
				encryptedAliases = append(encryptedAliases, key.String())
			}
			return true
		})
		for _, key := range encryptedAliases {
			if err := relaycommon.DeleteJSONMember(doc, ojson.Escape(key)); err != nil {
				return types.NewError(errors.New("invalid Responses encrypted input"), types.ErrorCodeInvalidRequest, types.ErrOptionWithSkipRetry())
			}
		}
		if kind == "reasoning" {
			summary := responsesItemField(parsed, "summary")
			content := responsesItemField(parsed, "content")
			if len(summary.Array()) == 0 && len(content.Array()) == 0 {
				continue // Omit opaque-only reasoning, not an invalid empty shell.
			}
			if !summary.Exists() {
				if err := relaycommon.SetJSONMember(doc, "", "summary", []any{}); err != nil {
					return types.NewError(err, types.ErrorCodeInvalidRequest, types.ErrOptionWithSkipRetry())
				}
			}
		} else {
			output := responsesItemField(parsed, "output")
			if !output.Exists() || output.Type == ojson.Null {
				var outputAliases []string
				parsed.ForEach(func(key, _ ojson.Result) bool {
					if strings.EqualFold(key.String(), "output") {
						outputAliases = append(outputAliases, key.String())
					}
					return true
				})
				for _, key := range outputAliases {
					if err := relaycommon.DeleteJSONMember(doc, ojson.Escape(key)); err != nil {
						return types.NewError(errors.New("invalid Responses encrypted input"), types.ErrorCodeInvalidRequest, types.ErrOptionWithSkipRetry())
					}
				}
				// Preserve call_id and pair opaque-only results with valid plaintext.
				if err := relaycommon.SetJSONMember(doc, "", "output", ""); err != nil {
					return types.NewError(err, types.ErrorCodeInvalidRequest, types.ErrOptionWithSkipRetry())
				}
			}
		}
		plain = append(plain, slices.Clone(doc.Bytes()))
	}
	if !changed {
		return types.NewError(errors.New("invalid Responses encrypted input"), types.ErrorCodeInvalidRequest, types.ErrOptionWithSkipRetry())
	}
	input, err := common.Marshal(plain)
	if err != nil {
		return types.NewError(err, types.ErrorCodeInvalidRequest, types.ErrOptionWithSkipRetry())
	}
	storage, err := common.GetBodyStorage(c)
	if err != nil {
		return types.NewError(err, types.ErrorCodeReadRequestBodyFailed, types.ErrOptionWithSkipRetry())
	}
	raw, err := storage.Bytes()
	if err != nil {
		return types.NewError(err, types.ErrorCodeReadRequestBodyFailed, types.ErrOptionWithSkipRetry())
	}
	// Stage both representations before changing either. Failure leaves the
	// original DTO/storage valid; passthrough retains all other JSON fields.
	doc := ojson.NewDoc(slices.Clone(raw))
	var inputAliases []string
	doc.Get("@this").ForEach(func(key, _ ojson.Result) bool {
		if strings.EqualFold(key.String(), "input") {
			inputAliases = append(inputAliases, key.String())
		}
		return true
	})
	for _, key := range inputAliases {
		if err := relaycommon.DeleteJSONMember(doc, ojson.Escape(key)); err != nil {
			return types.NewError(errors.New("invalid Responses encrypted input"), types.ErrorCodeInvalidRequest, types.ErrOptionWithSkipRetry())
		}
	}
	if err := relaycommon.SetJSONMember(doc, "", "input", common.RawMessage(input)); err != nil {
		return types.NewError(err, types.ErrorCodeInvalidRequest, types.ErrOptionWithSkipRetry())
	}
	maxMB := constant.MaxRequestBodyMB
	if maxMB <= 0 {
		maxMB = 128
	}
	body := doc.Bytes()
	if int64(len(body)) > int64(maxMB)<<20 {
		return types.NewErrorWithStatusCode(common.ErrRequestBodyTooLarge, types.ErrorCodeReadRequestBodyFailed,
			http.StatusRequestEntityTooLarge, types.ErrOptionWithSkipRetry())
	}
	replacement, err := common.CreateBodyStorage(body)
	if err != nil {
		return types.NewError(err, types.ErrorCodeReadRequestBodyFailed, types.ErrOptionWithSkipRetry())
	}
	common.CleanupBodyStorage(c)
	c.Set(common.KeyBodyStorage, replacement)
	c.Set(common.KeyRequestBody, nil)
	c.Request.Body = io.NopCloser(replacement)
	c.Request.ContentLength = replacement.Size()
	request.Input = input
	state.dropped, state.unavailable = true, false
	RequestPolicy(c).AddEvent(PolicyEvent{ChannelID: c.GetInt("channel_id"), Health: "unchanged",
		Decision: PolicyDecision{Action: "recover", Reason: "encrypted context dropped", Source: "upstream"}})
	return nil
}
