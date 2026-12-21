package controller

import (
	"errors"
	"net/http"
	"slices"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

// reserveSelectedChannelBudget holds the current attempt's budget. A budget
// refusal is a candidate rejection: no upstream attempt has run, so another
// Key of the same channel (keeping pin / strict / owner constraints) may still
// serve the request.
//
// Traversal ends in one of three ways:
//   - admitted: the replacement's lease is stored in *lease and the request
//     keeps running on it;
//   - rejected (no replacement or a capacity rejection): *lease is nil and the
//     caller restores its original request before touching the error;
//   - a non-budget error from ReserveAttemptChannelBudget: *lease is unchanged.
//
// The attempted Key's capacity lease is released before a replacement is
// admitted: the replacement must not inherit the released (cancelled) lease
// context, and a replacement sharing the freed pool must not be blocked by
// the old entry itself.
func reserveSelectedChannelBudget(c *gin.Context, info *relaycommon.RelayInfo, lease **service.ChannelCapacityLease, transportRequest *http.Request) *types.NewAPIError {
	// The first HTTP relay has no ChannelMeta; on retry it may describe the
	// previous channel. Always use the current selection for the hold.
	info.InitChannelMeta(c)
	// Replacement admission runs on the transport request: c.Request is bound
	// to the lease this function may release, and releasing a lease cancels
	// its own context. A request that never carried the transport base (a
	// nested call) keeps its current request.
	if transportRequest == nil {
		transportRequest = c.Request
	}
	var excluded []int64
	var channel *model.Channel
	releaseHeldLease := func() {
		if lease != nil && *lease != nil {
			(*lease).Release()
			*lease = nil
		}
	}
	for {
		apiErr := service.ReserveAttemptChannelBudget(c, info)
		if !service.IsChannelBudgetCandidateRejection(c, apiErr) {
			return apiErr
		}
		current, _ := common.GetContextKeyType[model.ChannelAllocation](c, constant.ContextKeyChannelAllocation)
		if current.EntryID <= 0 || slices.Contains(excluded, current.EntryID) {
			return apiErr
		}
		excluded = append(excluded, current.EntryID)
		if channel == nil {
			var err error
			channel, err = model.GetChannelById(info.ChannelId, true)
			if err != nil {
				return apiErr
			}
			if ok, _ := model.ChannelSatisfiesFilters(channel, info.OriginModelName, service.GetChannelConstraints(c).Filters, info.UserId); !ok || channel.Status != common.ChannelStatusEnabled {
				return apiErr
			}
		}
		// Hand the request back to its own context before releasing the
		// attempted lease: the old entry must not hold a slot the replacement
		// needs, and the next admission and budget reservation must not run on
		// a context the release is about to cancel.
		transportRequest = channelCapacityBaseRequest(transportRequest)
		c.Request = transportRequest
		releaseHeldLease()
		admittedLease, admissionErr := admitReplacementAllocation(c, info, channel, &excluded)
		if admittedLease == nil {
			// Candidate exhaustion is the original budget refusal, not the
			// walk's terminal selection error (which carries no status).
			if admissionErr != nil {
				// A capacity or request error ends the walk with its own
				// classification; only a key-scope failure means candidates
				// are exhausted and the budget refusal stands.
				if admissionErr.GetErrorCode() != types.ErrorCodeChannelKeyScopeUnsatisfied {
					return admissionErr
				}
			}
			return apiErr
		}
		// The replacement lease must have been admitted on the original
		// request, never on the lease that was just released: releasing a
		// lease cancels its context. A replacement admitted on a cancelled
		// context is useless and its lease must be returned.
		if admittedLease.Context().Err() != nil {
			admittedLease.Release()
			return types.NewErrorWithStatusCode(errors.New("replacement admission ran on a cancelled context"), types.ErrorCodeDoRequestFailed, http.StatusRequestTimeout, types.ErrOptionWithSkipRetry())
		}
		if lease != nil {
			*lease = admittedLease
		} else {
			admittedLease.Release()
		}
		// Bind the request to the replacement lease and restore upstream error
		// capture on its context; the attempt defer restores the original
		// request at the end of the attempt.
		attemptCtx := admittedLease.Context()
		if (constant.ErrorLogEnabled || common.LogConsumeEnabled) && !common.IsSiteReview(c) {
			attemptCtx = service.WithUpstreamErrorCapture(attemptCtx, func(status int, headers http.Header, body []byte) {
				detail := upstreamErrorFromResponse(status, body, headers, channel, info)
				common.SetContextKey(c, constant.ContextKeyUpstreamErrorDetail, detail)
			})
		}
		c.Request = transportRequest.WithContext(attemptCtx)
		info.InitChannelMeta(c)
	}
}

// admitReplacementAllocation admits the next untried allocation of the same
// channel using the same filter, visibility and capacity checks as a fresh
// selection. A saturated replacement is excluded and traversal continues; a
// non-saturated error ends it with that error.
func admitReplacementAllocation(c *gin.Context, info *relaycommon.RelayInfo, channel *model.Channel, excluded *[]int64) (*service.ChannelCapacityLease, *types.NewAPIError) {
	var capacityErr *types.NewAPIError
	for {
		if setupErr := middleware.SetupContextForSelectedChannelExcluding(c, channel, info.OriginModelName, *excluded); setupErr != nil {
			return nil, setupErr
		}
		chosen, _ := common.GetContextKeyType[model.ChannelAllocation](c, constant.ContextKeyChannelAllocation)
		// A bound channel reached outside the public group cannot fall back to
		// that channel's public pool. The reservation checks live policy.
		if chosen.UserID == 0 && !model.IsChannelEnabledForGroupModel(info.UsingGroup, info.OriginModelName, channel.Id) {
			return nil, nil
		}
		replacement, capErr := service.AcquireRequestChannelCapacity(c, channel.Id)
		if capErr == nil {
			return replacement, nil
		}
		if capErr.GetErrorCode() != types.ErrorCodeChannelCapacitySaturated {
			capacityErr = capErr
			break
		}
		selected, _ := common.GetContextKeyType[model.ChannelAllocation](c, constant.ContextKeyChannelAllocation)
		if selected.EntryID <= 0 {
			capacityErr = capErr
			break
		}
		snapshot, snapshotErr := channelCapacitySnapshot(c, channel)
		if snapshotErr != nil {
			return nil, snapshotErr
		}
		channel = snapshot
		// A saturated replacement shares its pool with entries that cannot
		// be tried while it is full: the Key itself, and every other Key with
		// no own limit when either side inherits the channel pool.
		growth := false
		for _, id := range channel.KeyEntryIDs {
			if id == selected.EntryID || selected.MaxConcurrentRequests == nil && channel.KeyEntryConcurrentRequests[id] == nil {
				if !slices.Contains(*excluded, id) {
					*excluded = append(*excluded, id)
					growth = true
				}
			}
		}
		if !growth {
			capacityErr = capErr
			break
		}
	}
	// Capacity exhaustion while walking replacements keeps its own status so
	// the request can wait or switch channels; only an exhausted candidate
	// list reports the original budget refusal.
	if capacityErr != nil {
		return nil, capacityErr
	}
	return nil, nil
}
