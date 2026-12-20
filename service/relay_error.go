package service

import (
	"context"
	"errors"
	"slices"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/setting/operation_setting"

	"github.com/bytedance/gopkg/util/gopool"
	"github.com/gin-gonic/gin"
)

// IsChannelFailure includes upstream response errors wrapped by the gateway,
// while excluding local validation, pricing and quota rejections.
func IsChannelFailure(err *types.NewAPIError) bool {
	if err == nil || IsChannelCapacityError(err) {
		return false
	}
	if IsUpstreamFirstByteTimeout(err) || err.GetErrorCode() == types.ErrorCodeUpstreamFirstByteTimeout {
		return true
	}
	if types.IsChannelError(err) || err.GetErrorType() != types.ErrorTypeNewAPIError {
		return true
	}
	switch err.GetErrorCode() {
	case types.ErrorCodeDoRequestFailed, types.ErrorCodeReadResponseBodyFailed,
		types.ErrorCodeBadResponseStatusCode, types.ErrorCodeBadResponse,
		types.ErrorCodeBadResponseBody, types.ErrorCodeEmptyResponse, types.ErrorCodeAwsInvokeError:
		return true
	default:
		return false
	}
}

// DecideRelayRetry is the single retry decision for relay attempts. The reason
// is recorded in the request policy decision events of the log details.
// DecideRelayRetry is the single retry decision for relay attempts. The reason
// is recorded in the request policy decision events of the log details.
// MatchedUpstreamErrorCustomRule returns the first enabled administrator rule
// matching this error, if the error is an upstream-shaped failure. Retry and
// health decisions keep using the original error; the rule only adds the
// administrator's skip_retry/skip_auto_disable choice on top.
func MatchedUpstreamErrorCustomRule(c *gin.Context, err *types.NewAPIError) *model.UpstreamErrorCustomRule {
	if err == nil || RelayErrorSource(err) == "local" {
		return nil
	}
	if err.GetErrorType() == types.ErrorTypeNewAPIError && RelayErrorSource(err) != "upstream" {
		return nil
	}
	if _, ok := err.Err.(*safeUpstreamErrorProjection); ok {
		return nil
	}
	if c == nil || c.Request == nil {
		return nil
	}
	status, received := err.GetUpstreamStatusCode()
	if !received || status <= 0 {
		status = err.StatusCode
	}
	code, errorType, message, ok := upstreamErrorEnvelope(err)
	if !ok {
		code, errorType, message = string(err.GetErrorCode()), string(err.GetErrorType()), err.Error()
	}
	channelID := common.GetContextKeyInt(c, constant.ContextKeyChannelId)
	return MatchUpstreamErrorCustomRule(status, code, errorType, message, channelID)
}

func DecideRelayRetry(c *gin.Context, err *types.NewAPIError, retryTimes int) PolicyDecision {
	if common.IsSiteReview(c) {
		return PolicyDecision{Action: "stop", Reason: "review_attempt_limit", Source: "system"}
	}
	if err == nil {
		return PolicyDecision{Action: "stop", Reason: "request_completed", Source: "system"}
	}
	if IsChannelCapacityError(err) {
		return PolicyDecision{Action: "stop", Reason: string(err.GetErrorCode()), Source: "capacity"}
	}
	if c != nil && c.Request != nil && c.Request.Context().Err() != nil {
		return PolicyDecision{Action: "stop", Reason: "client_cancelled", Source: "system"}
	}
	rejection := RecognizedUpstreamRejection(err)
	if rejection == UpstreamRejectionConcurrency && c != nil {
		state := RequestPolicy(c)
		channelID := state.CurrentChannelID
		if channelID <= 0 {
			channelID = c.GetInt("channel_id")
		}
		if channelID > 0 && !slices.Contains(state.UpstreamBusyChannelIDs, channelID) {
			state.UpstreamBusyChannelIDs = append(state.UpstreamBusyChannelIDs, channelID)
		}
	}
	// A credential that needs a new login only leaves another candidate on a
	// multi-key channel. A single-key channel remains a failed channel.
	keyCanFailOver := c != nil && common.GetContextKeyBool(c, constant.ContextKeyChannelIsMultiKey) && errors.Is(err, ErrPluginCredentialNeedsLogin)
	if IsChannelFailure(err) && !keyCanFailOver {
		RecordChannelFailure(c)
	}
	if c != nil && c.Writer != nil && c.Writer.Written() {
		return PolicyDecision{Action: "stop", Reason: "response_started", Source: "system"}
	}
	if ShouldSkipRetryAfterChannelAffinityFailure(c) {
		source := RequestPolicy(c).SessionModeSource
		if source == "" {
			source = "session_rule"
		}
		return PolicyDecision{Action: "stop", Reason: "strict_session", Source: source}
	}
	if GetChannelConstraints(c).SuppressesRetry() {
		return PolicyDecision{Action: "stop", Reason: "pinned_channel", Source: "channel_constraint"}
	}
	if types.IsChannelError(err) {
		return PolicyDecision{Action: "retry", Reason: "channel_error", Source: "system"}
	}
	if types.IsSkipRetryError(err) {
		return PolicyDecision{Action: "stop", Reason: "non_retryable_error", Source: "system"}
	}
	if rule := MatchedUpstreamErrorCustomRule(c, err); rule != nil && rule.SkipRetry {
		return PolicyDecision{Action: "stop", Reason: "custom_rule_skip_retry", Source: "request_policy"}
	}
	if retryTimes <= 0 {
		return PolicyDecision{Action: "stop", Reason: "attempt_budget_exhausted", Source: "global"}
	}
	if IsUpstreamFirstByteTimeout(err) || err.GetErrorCode() == types.ErrorCodeUpstreamFirstByteTimeout {
		return PolicyDecision{Action: "retry", Reason: "upstream_first_byte_timeout", Source: "system"}
	}
	code := err.StatusCode
	if code >= 200 && code < 300 {
		return PolicyDecision{Action: "stop", Reason: "system_retry_exclusion", Source: "system"}
	}
	if code < 100 || code > 599 {
		return PolicyDecision{Action: "retry", Reason: "unrecognized_status", Source: "system"}
	}
	if operation_setting.IsAlwaysSkipRetryCode(err.GetErrorCode()) {
		return PolicyDecision{Action: "stop", Reason: "system_retry_exclusion", Source: "system"}
	}
	if operation_setting.ShouldRetryByStatusCode(code) {
		// Name a recognized refusal so logs distinguish a missing model from an
		// ordinary retryable status. The retry outcome still follows the
		// configured status ranges.
		recordedModelError, _ := c.Get("relay_model_unavailable_error")
		if recordedModelError == err || ClassifyUpstreamModelUnavailable(err, "") != UpstreamModelUnavailableNone {
			return PolicyDecision{Action: "retry", Reason: "upstream_model_unavailable", Source: "upstream"}
		}
		// Name a recognized refusal so logs distinguish an upstream
		// concurrency rejection from a general rate limit or quota exhaustion.
		// The retry outcome still follows the configured status ranges.
		if rejection != UpstreamRejectionNone {
			return PolicyDecision{Action: "retry", Reason: string(rejection), Source: "upstream"}
		}
		return PolicyDecision{Action: "retry", Reason: "retry_status_matched", Source: "global"}
	}
	return PolicyDecision{Action: "stop", Reason: "status_not_retryable", Source: "global"}
}

func ShouldRetryRelayError(c *gin.Context, openaiErr *types.NewAPIError, retryTimes int) bool {
	return DecideRelayRetry(c, openaiErr, retryTimes).Action == "retry"
}

// DeferredRelayErrorLog owns a detached attempt until its final client write.
// It never retains the pooled Gin context or its response writer.
type DeferredRelayErrorLog struct {
	context      *gin.Context
	channelID    int
	apiError     *types.NewAPIError
	relayInfo    *relaycommon.RelayInfo
	evidenceOnly bool
	once         sync.Once
}

func DeferRelayErrorLog(c *gin.Context, channelID int, apiError *types.NewAPIError, info *relaycommon.RelayInfo) {
	if c == nil || apiError == nil {
		return
	}
	// A previous failed attempt is not the response to this attempt.
	if previous := TakeDeferredRelayErrorLog(c); previous != nil {
		if previous.apiError == apiError {
			c.Set(string(constant.ContextKeyDeferRelayErrorLog), previous)
			return
		}
		previous.Write(nil)
	}
	if !constant.ErrorLogEnabled || !types.IsRecordErrorLog(apiError) {
		c.Set("request_error_log_excluded", true)
		if info == nil || (len(info.RequestPluginSteps) == 0 && IngressPluginSteps(c) == nil) {
			return
		}
		value := relaycommon.RelayInfo{}
		if info != nil {
			value = *info
			if info.ChannelMeta != nil {
				meta := *info.ChannelMeta
				value.ChannelMeta = &meta
			}
		}
		attemptContext := c.Copy()
		if c.Request != nil {
			attemptContext.Request = c.Request.WithContext(context.WithoutCancel(c.Request.Context()))
		}
		c.Set(string(constant.ContextKeyDeferRelayErrorLog), &DeferredRelayErrorLog{
			context: attemptContext, channelID: channelID, apiError: apiError, relayInfo: &value, evidenceOnly: true,
		})
		return
	}
	var attemptInfo *relaycommon.RelayInfo
	if info != nil {
		value := *info
		if info.ChannelMeta != nil {
			meta := *info.ChannelMeta
			value.ChannelMeta = &meta
		}
		attemptInfo = &value
	}
	c.Set("request_error_log_written", true)
	attemptContext := c.Copy()
	if c.Request != nil {
		attemptContext.Request = c.Request.WithContext(context.WithoutCancel(c.Request.Context()))
	}
	policy := RequestPolicy(c)
	attemptContext.Set(requestPolicyContextKey, &RequestPolicyState{
		StartedAt: policy.StartedAt, Attempts: policy.Attempts,
		SelectedGroup: policy.SelectedGroup, RuleName: policy.RuleName,
		SessionMode: policy.SessionMode, SessionModeSource: policy.SessionModeSource,
		CurrentChannelID: policy.CurrentChannelID, events: policy.Events(),
	})
	attemptContext.Set("use_channel", slices.Clone(c.GetStringSlice("use_channel")))
	common.SetContextKey(attemptContext, constant.ContextKeyGatewayErrorResponse, nil)
	c.Set(string(constant.ContextKeyDeferRelayErrorLog), &DeferredRelayErrorLog{
		context: attemptContext, channelID: channelID, apiError: apiError, relayInfo: attemptInfo,
	})
}

func TakeDeferredRelayErrorLog(c *gin.Context) *DeferredRelayErrorLog {
	if c == nil || c.Request == nil {
		return nil
	}
	value, _ := c.Get(string(constant.ContextKeyDeferRelayErrorLog))
	c.Set(string(constant.ContextKeyDeferRelayErrorLog), nil)
	draft, _ := value.(*DeferredRelayErrorLog)
	return draft
}

func RetainWSTurnInterception(requestID string, draft *DeferredRelayErrorLog, evidence *common.EvidenceOriginalHandle) {
	if evidence != nil {
		common.PublishEvidenceOriginal(requestID, evidence)
	}
	if draft != nil {
		draft.RetainEvidence()
	}
}

// RetainEvidence stores this draft's interception decision (and its original
// bytes, when the decision needs them) without writing the ordinary error
// log. Only an evidence-only draft (error logging off) is retained here;
// other drafts are written through Write, which shares the same once.
func (draft *DeferredRelayErrorLog) RetainEvidence() {
	if draft == nil || !draft.evidenceOnly {
		return
	}
	draft.once.Do(func() {
		var steps any
		var modelName string
		if draft.relayInfo != nil {
			if len(draft.relayInfo.RequestPluginSteps) > 0 {
				steps = draft.relayInfo.RequestPluginSteps
			}
			modelName = draft.relayInfo.OriginModelName
		}
		if steps == nil {
			steps = IngressPluginSteps(draft.context)
		}
		if steps == nil {
			return
		}
		if modelName == "" {
			modelName = draft.context.GetString("original_model")
		}
		model.RetainInterceptionWithoutLog(draft.context, model.LogTypeError, modelName, draft.channelID, steps)
	})
}

const ingressPluginStepsKey = "ingress_plugin_steps"

func SetIngressPluginSteps(c *gin.Context, steps []relaycommon.RequestPluginStep, record []relaycommon.RequestPluginRecord) {
	if c == nil || len(steps) == 0 {
		return
	}
	c.Set(ingressPluginStepsKey, steps)
	if len(record) > 0 {
		c.Set("ingress_plugin_record", record)
	}
}
func IngressPluginSteps(c *gin.Context) []relaycommon.RequestPluginStep {
	if c == nil {
		return nil
	}
	if value, exists := c.Get(ingressPluginStepsKey); exists {
		if steps, ok := value.([]relaycommon.RequestPluginStep); ok {
			return steps
		}
	}
	return nil
}

func (draft *DeferredRelayErrorLog) Write(response *GatewayErrorResponse) {
	if draft == nil {
		return
	}
	draft.once.Do(func() {
		if draft.evidenceOnly {
			draft.RetainEvidence()
			return
		}
		if response != nil {
			common.SetContextKey(draft.context, constant.ContextKeyGatewayErrorResponse, *response)
		}
		RecordRelayErrorLog(draft.context, draft.channelID, draft.apiError, draft.relayInfo)
	})
}

func FinishRelayErrorLog(c *gin.Context, apiError *types.NewAPIError, info *relaycommon.RelayInfo) {
	if c == nil {
		return
	}
	var response *GatewayErrorResponse
	if apiError != nil && types.IsRecordErrorLog(apiError) {
		if recorded, ok := common.GetContextKeyType[GatewayErrorResponse](c, constant.ContextKeyGatewayErrorResponse); ok {
			response = &recorded
		}
	}
	draft := TakeDeferredRelayErrorLog(c)
	if draft != nil && apiError != nil && apiError != draft.apiError {
		draft.Write(nil)
		DeferRelayErrorLog(c, c.GetInt("channel_id"), apiError, info)
		draft = TakeDeferredRelayErrorLog(c)
	}
	if draft != nil {
		draft.Write(response)
		return
	}
	if apiError != nil && !c.GetBool("request_error_log_written") && !c.GetBool("request_error_log_excluded") {
		RecordRelayErrorLog(c, c.GetInt("channel_id"), apiError, info)
	}
}

func ProcessChannelError(c *gin.Context, channelError types.ChannelError, err *types.NewAPIError, relayInfo *relaycommon.RelayInfo, deferErrorLog ...bool) {
	if err == nil || IsChannelCapacityError(err) {
		return
	}
	if c != nil && c.Request != nil && c.Request.Context().Err() != nil {
		return
	}
	RecordChannel429Avoid(c, channelError.ChannelId, err, relayInfo)
	upstreamURLs := common.UpstreamAddresses(c)
	logger.LogError(c, common.LogText("channel error (channel #%d, status code: %d): %s", channelError.ChannelId, err.StatusCode, common.LocalLogPreview(err.MaskSensitiveErrorWithStatusCode(upstreamURLs...))))
	if ShouldDisableChannel(err) && channelError.AutoBan {
		reason := err.MaskSensitiveErrorWithStatusCode(upstreamURLs...)
		// A retry can change the selected allocation and Gin recycles its
		// context. Capture the attempt's identity before queuing the write.
		var allocation model.ChannelAllocation
		if c != nil {
			allocation, _ = common.GetContextKeyType[model.ChannelAllocation](c, constant.ContextKeyChannelAllocation)
		}
		gopool.Go(func() {
			if allocation.EntryID > 0 {
				DisableChannelAllocation(channelError, reason, allocation)
				return
			}
			DisableChannel(channelError, reason)
		})
	}

	if deferFinalLog := len(deferErrorLog) > 0 && deferErrorLog[0]; deferFinalLog {
		DeferRelayErrorLog(c, channelError.ChannelId, err, relayInfo)
	} else {
		RecordRelayErrorLog(c, channelError.ChannelId, err, relayInfo)
	}
	RecordUpstreamModelUnavailability(c, channelError, err, relayInfo)
}

// RecordUpstreamModelUnavailability remembers that the attempted credential of a
// channel cannot serve the model, so later requests skip that combination. Only
// a definite upstream 404/410 refusal with a real envelope qualifies, and only
// before any output was delivered: local errors, endpoint or parameter
// refusals, ambiguous text and post-output failures never persist state. The
// stored entry is validated against the current credential and mapping, so a
// late response cannot mark a replaced key or a changed mapping.
func RecordUpstreamModelUnavailability(c *gin.Context, channelError types.ChannelError, err *types.NewAPIError, relayInfo *relaycommon.RelayInfo) {
	if relayInfo == nil || relayInfo.ChannelMeta == nil || channelError.ChannelId <= 0 {
		return
	}
	if c != nil && c.Writer != nil && c.Writer.Written() {
		return
	}
	evidence := ClassifyUpstreamModelUnavailable(err, relayInfo.UpstreamModelName)
	if evidence == UpstreamModelUnavailableNone {
		return
	}
	// Remember only this exact, classified attempt error for its retry reason.
	// A later error in the same request cannot inherit the classification.
	if c != nil {
		c.Set("relay_model_unavailable_error", err)
	}
	originModel := relayInfo.OriginModelName
	attemptMapping := ""
	if c != nil {
		if originModel == "" {
			originModel = c.GetString("original_model")
		}
		attemptMapping = c.GetString("model_mapping")
	}
	var selected []model.ChannelAllocation
	allocationID, allocationRevision := selectedChannelAllocation(c)
	if allocationID != 0 || allocationRevision != 0 {
		// Pass only non-secret identity metadata. The recorder revalidates the
		// row and its effective mapping under the owning channel lock.
		allocation := model.ChannelAllocation{
			ChannelID: channelError.ChannelId,
			EntryID:   allocationID,
			Revision:  allocationRevision,
		}
		// A transport/channel-eligibility change advances the epoch without
		// touching the entry revision. Carry the epoch the attempt actually used
		// so the recorder can reject a late observation from the old transport.
		if current, ok := common.GetContextKeyType[model.ChannelAllocation](c, constant.ContextKeyChannelAllocation); ok && current.ChannelID == channelError.ChannelId {
			allocation.AuthorizationEpoch = current.AuthorizationEpoch
		}
		selected = []model.ChannelAllocation{allocation}
	}
	if _, recordErr := model.RecordChannelModelUnavailability(channelError.ChannelId, originModel, channelError.UsingKey, attemptMapping, relayInfo.UpstreamModelName, err.StatusCode, string(evidence), selected...); recordErr != nil {
		logger.LogError(c, common.LogText("failed to record model unavailability (channel #%d): %v", channelError.ChannelId, recordErr))
	}
}

// RecordRelayErrorLog writes the error log of a failed relay request when
// error logs are on. channelId is 0 for a request that reached no channel.
func RecordRelayErrorLog(c *gin.Context, channelId int, err *types.NewAPIError, relayInfo *relaycommon.RelayInfo) {
	if c == nil {
		return
	}
	if !constant.ErrorLogEnabled || !types.IsRecordErrorLog(err) {
		c.Set("request_error_log_excluded", true)
		var steps any
		if relayInfo != nil && len(relayInfo.RequestPluginSteps) > 0 {
			steps = relayInfo.RequestPluginSteps
		} else {
			steps = IngressPluginSteps(c)
		}
		if steps != nil {
			model.RetainInterceptionWithoutLog(c, model.LogTypeError, c.GetString("original_model"), channelId, steps)
		}
		return
	}
	c.Set("request_error_log_written", true)
	if captureErr := CaptureRequestErrorMonitor(c, channelId, err, relayInfo); captureErr != nil {
		logger.LogWarn(c, common.LogText("request error monitor capture failed"))
	}
	userId := c.GetInt("id")
	tokenName := c.GetString("token_name")
	modelName := c.GetString("original_model")
	tokenId := c.GetInt("token_id")
	userGroup := c.GetString("group")
	other := model.NewLogOther()
	if c.Request != nil && c.Request.URL != nil {
		other.SetPublic("request_path", c.Request.URL.Path)
	}
	publicError := prepareSafeClientError(c, err, i18n.LangEn, c.GetString(common.RequestIdKey))
	if call := common.SiteReviewFrom(c); call != nil {
		publicError = types.NewErrorWithStatusCode(errors.New("site model review failed"), types.ErrorCodeBadResponseStatusCode, err.StatusCode, types.ErrOptionWithSkipRetry())
	}
	if RelayErrorSource(err) == "upstream" {
		clientError := publicError.ToOpenAIError()
		other.SetPublic("error_type", clientError.Type)
		other.SetPublic("error_code", clientError.Code)
	} else {
		other.SetPublic("error_type", err.GetErrorType())
		other.SetPublic("error_code", err.GetErrorCode())
	}
	other.SetPublic("status_code", err.StatusCode)
	if upstreamStatus, ok := err.GetUpstreamStatusCode(); ok {
		other.SetPublic("upstream_status", upstreamStatus)
	}
	AppendRelayLogAdminInfo(c, relayInfo, other)
	if relayInfo == nil || len(relayInfo.RequestPluginSteps) == 0 {
		// A validation failure before relayInfo exists still carries the
		// ingress decision on the request context; keep it in the log.
		if steps := IngressPluginSteps(c); len(steps) > 0 {
			other.SetAdmin("request_plugins", steps)
		}
	}
	if call := common.SiteReviewFrom(c); call != nil {
		// Never retain the provider body, raw error or selected text.
		outcome := call.Failure()
		_, upstream := err.GetUpstreamStatusCode()
		switch {
		case errors.Is(err, context.DeadlineExceeded) || IsUpstreamFirstByteTimeout(err) || err.GetErrorCode() == types.ErrorCodeUpstreamFirstByteTimeout:
			outcome = "timeout"
		case outcome != "":
		case upstream:
			outcome = "upstream_http"
		case err.GetErrorCode() == types.ErrorCodeDoRequestFailed:
			outcome = "dispatch_failed"
		case err.GetErrorCode() == types.ErrorCodeBadResponseBody || err.GetErrorCode() == types.ErrorCodeReadResponseBodyFailed:
			outcome = "invalid_response"
		default:
			outcome = "failed"
		}
		other.SetAdmin("review_call", map[string]string{"review_model": call.Model, "source_request_id": call.SourceRequestID, "outcome": outcome})
	}
	// Keep the bounded retry evidence without archiving arbitrary provider
	// codes. The internal policy still holds the original decision inputs.
	if events := RequestPolicy(c).Events(); len(events) > 0 {
		for i := range events {
			if events[i].ErrorSource == "upstream" && events[i].ErrorCode != "" {
				events[i].ErrorCode = "upstream_error"
			}
		}
		other.SetAdmin("request_policy", events)
	}
	appendRequestConversionChain(relayInfo, other)
	appendFinalRequestFormat(relayInfo, other)
	appendRequestPluginRecord(relayInfo, other)
	AppendResponseModelLogInfo(relayInfo, other)
	AppendTaskPluginContextAuditInfo(c, other)
	startTime := common.GetContextKeyTime(c, constant.ContextKeyRequestStartTime)
	if startTime.IsZero() {
		startTime = time.Now()
	}
	useTimeSeconds := int(time.Since(startTime).Seconds())
	model.RecordErrorLog(c, userId, channelId, modelName, tokenName, publicError.MaskSensitiveErrorWithStatusCode(common.UpstreamAddresses(c)...), tokenId, useTimeSeconds, common.GetContextKeyBool(c, constant.ContextKeyIsStream), userGroup, other)
}
