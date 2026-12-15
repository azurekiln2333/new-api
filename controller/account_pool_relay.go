package controller

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
)

const accountPoolRequestStateKey = "host_account_pool_request_state"

type accountPoolRequestState struct {
	retryChannel *model.Channel
	refreshed    *service.AccountPoolAttempt
	excluded     map[int][]int
}

func poolRequestState(c *gin.Context) *accountPoolRequestState {
	if value, exists := c.Get(accountPoolRequestStateKey); exists {
		return value.(*accountPoolRequestState)
	}
	state := &accountPoolRequestState{excluded: make(map[int][]int)}
	c.Set(accountPoolRequestStateKey, state)
	return state
}

// acquireAccountPoolChannel substitutes the ordinary host acquisition. Account
// refresh, candidate filtering and quota policy run before this one atomic grant.
// It never stacks a channel lease with an Account lease or uses the old waiter.
func acquireAccountPoolChannel(c *gin.Context, info *relaycommon.RelayInfo, selected *model.Channel) (*model.Channel, *service.ChannelCapacityLease, *types.NewAPIError) {
	relaycommon.SetAccountPoolAttempt(c, nil)
	info.AccountPoolAttempt = nil
	if err := validatePoolRequest(c, info); err != nil {
		return nil, nil, err
	}
	state := poolRequestState(c)
	state.retryChannel = nil
	channel, err := model.ReadChannelKeyEntriesSnapshot(c.Request.Context(), selected.Id)
	if err != nil || channel == nil || channel.Type != constant.ChannelTypeAccountPool || channel.Status != common.ChannelStatusEnabled {
		return nil, nil, poolLocalError(c)
	}
	allowed, _ := model.ChannelSatisfiesFilters(channel, info.OriginModelName, service.GetChannelConstraints(c).Filters, info.UserId)
	if !allowed || !channel.KeyServesModel(0, info.OriginModelName) {
		return nil, nil, poolLocalError(c)
	}
	if apiErr := middleware.SetupContextForSelectedChannel(c, channel, info.OriginModelName); apiErr != nil {
		return nil, nil, apiErr
	}
	var lastCapacityErr *types.NewAPIError
	for range 1000 {
		attempt := state.refreshed
		state.refreshed = nil
		if attempt == nil {
			var apiErr *types.NewAPIError
			attempt, apiErr = service.PrepareAccountPoolAttempt(c.Request.Context(), channel, state.excluded[channel.Id])
			if apiErr != nil {
				if lastCapacityErr != nil && errors.Is(apiErr, service.ErrAccountPoolCandidatesExhausted) {
					return nil, nil, lastCapacityErr
				}
				return nil, nil, apiErr
			}
		}
		allocation, ok := common.GetContextKeyType[model.ChannelAllocation](c, constant.ContextKeyChannelAllocation)
		if !ok || allocation.ChannelID != channel.Id || allocation.EntryID <= 0 || allocation.Key != "" || attempt.Allocation().EntryID != allocation.EntryID || attempt.Allocation().Revision != allocation.Revision {
			return nil, nil, poolLocalError(c)
		}
		// This explicit API replaces AcquireRequestChannelCapacity. It reads
		// current Account.Concurrency and checks channel+Account in one Lua.
		lease, apiErr := service.AcquireAllocationAccountCapacity(c.Request.Context(), allocation, attempt.AccountID())
		if apiErr != nil {
			if apiErr.GetErrorCode() != types.ErrorCodeChannelCapacitySaturated {
				return nil, nil, apiErr
			}
			var evidence service.ChannelCapacityEvidence
			if common.Unmarshal(apiErr.Metadata, &evidence) != nil || evidence.ChannelID != channel.Id || evidence.LiveCount == nil || evidence.ErrorClass != "" {
				return nil, nil, apiErr
			}
			if evidence.ResourceType != "account" || evidence.PoolID != "account:"+strconv.Itoa(attempt.AccountID()) {
				// Channel-pool full rejects the channel, not an Account. Unknown
				// evidence must not authorize another resource or a default slot.
				return nil, nil, apiErr
			}
			lastCapacityErr = apiErr
			state.excluded[channel.Id] = append(state.excluded[channel.Id], attempt.AccountID())
			continue
		}
		if lease == nil {
			return nil, nil, poolLocalError(c)
		}
		if attempt.Revalidate(lease.Context()) != nil {
			lease.Release()
			state.excluded[channel.Id] = append(state.excluded[channel.Id], attempt.AccountID())
			continue
		}
		common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, attempt.GetBaseURL())
		relaycommon.SetAccountPoolAttempt(c, attempt)
		info.AccountPoolAttempt = attempt
		return channel, lease, nil
	}
	return nil, nil, poolLocalError(c)
}

func validatePoolRequest(c *gin.Context, info *relaycommon.RelayInfo) *types.NewAPIError {
	if c.Request.Method != http.MethodPost || strings.EqualFold(c.GetHeader("Upgrade"), "websocket") {
		return types.NewErrorWithStatusCode(errors.New(i18n.T(c, i18n.MsgRelayChannelEndpointUnsupported)), types.ErrorCodeInvalidRequest, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
	}
	if info.RelayFormat != types.RelayFormatClaude && !(info.RelayFormat == types.RelayFormatOpenAI && info.RelayMode == relayconstant.RelayModeChatCompletions) && !(info.RelayFormat == types.RelayFormatOpenAIResponses && info.RelayMode == relayconstant.RelayModeResponses) {
		return types.NewErrorWithStatusCode(errors.New(i18n.T(c, i18n.MsgRelayChannelEndpointUnsupported)), types.ErrorCodeInvalidRequest, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
	}
	if request, ok := info.Request.(*dto.OpenAIResponsesRequest); ok {
		if request.PreviousResponseID != "" || len(request.Conversation) > 0 && string(request.Conversation) != "null" {
			return types.NewErrorWithStatusCode(errors.New("Account pool resumed history requires an Account producer identity"), types.ErrorCodeInvalidRequest, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
		}
		// Provider-owned encrypted input is Account-specific even on one
		// channel. Never invoke channel-only encrypted recovery for this type.
		var items []map[string]common.RawMessage
		if len(request.Input) > 0 && strings.HasPrefix(strings.TrimSpace(string(request.Input)), "[") && common.Unmarshal(request.Input, &items) != nil {
			return types.NewErrorWithStatusCode(errors.New("Invalid account pool input"), types.ErrorCodeInvalidRequest, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
		}
		for _, item := range items {
			for field, raw := range item {
				if !strings.EqualFold(field, "encrypted_content") {
					continue
				}
				var encrypted string
				if common.Unmarshal(raw, &encrypted) != nil || encrypted != "" {
					return types.NewErrorWithStatusCode(errors.New("Account pool resumed history requires an Account producer identity"), types.ErrorCodeInvalidRequest, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
				}
			}
		}
	}
	return nil
}

// retryAccountPoolAttempt runs after the previous provider body and lease ended.
// It uses the existing request-wide BillingSession and ordinary retry budget;
// only Account outcomes change, never channel health/avoid/busy state.
func retryAccountPoolAttempt(c *gin.Context, info *relaycommon.RelayInfo, channel *model.Channel, apiErr *types.NewAPIError, retry *service.RetryParam) bool {
	attempt, ok := info.AccountPoolAttempt.(*service.AccountPoolAttempt)
	if !ok || !attempt.Dispatched() || apiErr == nil {
		return false
	}
	decision := service.PolicyDecision{Action: "stop", Reason: "account_attempt_failed", Source: "upstream"}
	defer func() {
		service.RequestPolicy(c).AddEvent(service.PolicyEvent{ChannelID: channel.Id, Status: apiErr.StatusCode, Decision: decision, Health: "unchanged"})
		service.DeferRelayErrorLog(c, channel.Id, apiErr, info)
	}()
	if c.Request.Context().Err() != nil || c.Writer.Written() || common.IsSiteReview(c) || service.IsChannelCapacityError(apiErr) || types.IsSkipRetryError(apiErr) {
		return false
	}
	if service.ShouldSkipRetryAfterChannelAffinityFailure(c) || service.RequestPolicy(c).SessionMode == "strict" || service.GetChannelConstraints(c).SuppressesRetry() {
		return false
	}
	if common.RetryTimes-retry.GetRetry() <= 0 {
		decision.Reason = "attempt_budget_exhausted"
		return false
	}
	status, received := apiErr.GetUpstreamStatusCode()
	if !received || operation_setting.IsAlwaysSkipRetryCode(apiErr.GetErrorCode()) {
		return false
	}
	// A received 200 can carry an early protocol-level rejection. The native
	// handler sets the retry status only while no output/work was committed.
	if status < 400 {
		status = apiErr.StatusCode
	}
	if status < 400 {
		return false
	}
	if status != http.StatusUnauthorized && !operation_setting.ShouldRetryByStatusCode(apiErr.StatusCode) {
		return false
	}
	state := poolRequestState(c)
	if status == http.StatusUnauthorized {
		fresh, refreshErr := attempt.ForceRefresh(c.Request.Context())
		if refreshErr == nil {
			state.refreshed = fresh
			state.retryChannel = channel
			service.ReleaseAttemptChannelBudget(c, info)
			retry.IncreaseRetry()
			decision = service.PolicyDecision{Action: "retry", Reason: "account_credential_refreshed", Source: "upstream"}
			return true
		}
		// Refresh failures must not mark an administratively changed or newer
		// credential; the guarded writer checks the dispatched exact source.
		_ = attempt.RecordOutcome(context.WithoutCancel(c.Request.Context()), status, "")
	}
	if !slices.Contains(state.excluded[channel.Id], attempt.AccountID()) {
		state.excluded[channel.Id] = append(state.excluded[channel.Id], attempt.AccountID())
	}
	state.retryChannel = channel
	service.ReleaseAttemptChannelBudget(c, info)
	retry.IncreaseRetry()
	decision = service.PolicyDecision{Action: "retry", Reason: "account_failover", Source: "upstream"}
	return true
}

func safePoolAttemptError(source *types.NewAPIError) *types.NewAPIError {
	if source == nil {
		return nil
	}
	// The caller retains the closed retry code/type/status but no provider
	// prose/metadata, which can echo the selected bearer even on HTTP 200.
	copy := *source
	copy.Err = errors.New("Account upstream request failed")
	copy.Metadata = nil
	switch source.GetErrorType() {
	case types.ErrorTypeClaudeError:
		copy.RelayError = types.ClaudeError{Type: "upstream_error", Message: copy.Err.Error()}
	default:
		copy.RelayError = types.OpenAIError{Type: "upstream_error", Code: string(source.GetErrorCode()), Message: copy.Err.Error()}
	}
	return &copy
}

func poolLocalError(c *gin.Context) *types.NewAPIError {
	return types.NewErrorWithStatusCode(errors.New("Account pool is unavailable"), types.ErrorCode("account_pool_unavailable"), http.StatusServiceUnavailable, types.ErrOptionWithSkipRetry())
}
