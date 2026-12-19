package relay

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	appconstant "github.com/QuantumNous/new-api/constant"
	appdto "github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/middleware"
	appmodel "github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	perfmetrics "github.com/QuantumNous/new-api/pkg/perf_metrics"
	"github.com/QuantumNous/new-api/pkg/wsmanager"
	relaychannel "github.com/QuantumNous/new-api/relay/channel"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relay/requestplugin"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"

	"github.com/MoeForge/moego/ojson"
	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
)

const responsesWSEventTypeResponseCreate = "response.create"
const responsesWSWriteTimeout = 30 * time.Second

// ResponsesWSRequestRunner executes the existing authentication and rate-limit
// middleware around one complete request, without a second HTTP connection.
type ResponsesWSRequestRunner func(*http.Request, string, func(*gin.Context) *types.NewAPIError) *types.NewAPIError

type responsesWSErrorLogKey struct{}

// This holder outlives only one middleware invocation. It carries a detached
// diagnostic draft and the turn's evidence lease, never the pooled request
// context or writer.
type responsesWSErrorLogHolder struct {
	draft    *service.DeferredRelayErrorLog
	evidence *common.EvidenceOriginalHandle
}

// SetResponsesWSEvidenceOriginal hands the turn's evidence lease to the turn
// that owns the retained original after the middleware has cleaned the
// request body. The holder takes its own reference, so the source stays alive
// once the middleware releases the request's reference. The turn releases it
// with ReleaseEvidence after its retention write finished.
func SetResponsesWSEvidenceOriginal(request *http.Request, source *common.EvidenceOriginalHandle) bool {
	if holder, ok := request.Context().Value(responsesWSErrorLogKey{}).(*responsesWSErrorLogHolder); ok {
		source.Retain()
		holder.evidence = source
		return true
	}
	return false
}

// EvidenceOriginalFromRequest returns the turn's evidence lease carried by a
// WebSocket turn request.
func ResponsesWSEvidenceOriginalFromRequest(request *http.Request) *common.EvidenceOriginalHandle {
	if request == nil {
		return nil
	}
	if holder, ok := request.Context().Value(responsesWSErrorLogKey{}).(*responsesWSErrorLogHolder); ok {
		return holder.EvidenceOriginal()
	}
	return nil
}

// ResponsesWSEvidenceOriginal returns the turn's evidence lease, if any.
func (h *responsesWSErrorLogHolder) EvidenceOriginal() *common.EvidenceOriginalHandle {
	if h == nil {
		return nil
	}
	return h.evidence
}

// ReleaseEvidence drops the holder's own reference once the turn's retention
// write finished.
func (h *responsesWSErrorLogHolder) ReleaseEvidence() {
	if h == nil || h.evidence == nil {
		return
	}
	h.evidence.Release()
	h.evidence = nil
}

// ResponsesWSDraft returns the detached middleware draft carried by a turn.
func ResponsesWSDraft(request *http.Request) *service.DeferredRelayErrorLog {
	if request == nil {
		return nil
	}
	if holder, ok := request.Context().Value(responsesWSErrorLogKey{}).(*responsesWSErrorLogHolder); ok {
		return holder.draft
	}
	return nil
}

// SetResponsesWSErrorLog transfers the detached middleware draft to the turn
// that owns the final write. Standalone runners have no turn holder.
func SetResponsesWSErrorLog(request *http.Request, draft *service.DeferredRelayErrorLog) bool {
	if holder, ok := request.Context().Value(responsesWSErrorLogKey{}).(*responsesWSErrorLogHolder); ok {
		holder.draft = draft
		return true
	}
	return false
}

type responsesWSCreateEvent struct {
	Type     string            `json:"type"`
	EventID  string            `json:"event_id,omitempty"`
	StreamID common.RawMessage `json:"stream_id,omitempty"`
	Generate common.RawMessage `json:"generate,omitempty"`
	Request  common.RawMessage `json:"response,omitempty"`
}

type responsesWSCreateRequest struct {
	Request  dto.OpenAIResponsesRequest
	Body     []byte
	Generate common.RawMessage
	StreamID string
	EventID  string
}

type responsesWSErrorEvent struct {
	Type       string             `json:"type"`
	Status     int                `json:"status"`
	EventID    string             `json:"event_id,omitempty"`
	StreamID   string             `json:"stream_id,omitempty"`
	ResponseID string             `json:"response_id,omitempty"`
	Error      *types.OpenAIError `json:"error"`
}

type responsesWSMessage struct {
	kind int
	body []byte
	err  error
}

// responsesWSControl is a client control event (response.cancel) whose
// envelope the read loop already parsed.
type responsesWSControl struct {
	body              []byte
	eventID, streamID string
}

// Only the request worker reads or changes billing state. Socket readers pass
// bounded messages to it; cancellation never performs an independent refund.
type responsesWSCallState struct {
	inbox         chan responsesWSMessage
	controls      chan responsesWSControl
	done          chan struct{}
	admissionWait *middleware.AdmissionWait
	cancelEventID atomic.Pointer[string]
	streamID      string
	terminal      *responsesWSMessage
	lease         *service.ChannelCapacityLease
	leaseTarget   *websocket.Conn
	// A nonzero closeCode ends the connection after this request.
	closeCode   int
	closeReason string
}

type responsesWSSession struct {
	ctx            context.Context
	cancel         context.CancelFunc
	client         *websocket.Conn
	runner         ResponsesWSRequestRunner
	request        *http.Request
	requestID      string
	nextEventIndex int
	workers        sync.WaitGroup
	closeOnce      sync.Once

	clientWriteMu    sync.Mutex
	targetWriteMu    sync.Mutex
	connectionMu     sync.Mutex
	target           *websocket.Conn
	targetClosed     chan struct{}
	targetReaderDone chan struct{}
	unregister       func()
	targetLease      *service.ChannelCapacityLease
	stopLeaseClose   func() bool
	capacityErr      *types.NewAPIError
	stateMu          sync.Mutex
	current          *responsesWSCallState

	// clientWriteBudget is guarded by clientWriteMu.
	clientWriteBudget helper.StreamWriteBudget

	// These fields belong to the serial request worker and describe the actual
	// established connection. Per-request token/user data is never stored here.
	lastResponseID           string
	lockedModel              string
	lockedChannelID          int
	lockedGroup              string
	lockedKey                string
	lockedKeyIndex           int
	lockedAllocationID       int64
	lockedAllocationRevision int64
	lockedAuthorizationHash  string
	lockedAuthorizationEpoch int64
	lockedContext            map[appconstant.ContextKey]any
	lockedRoute              dto.AdvancedCustomRoute
	goalHeaderUsed           bool
}

func ResponsesWebSocketHelper(c *gin.Context, client *websocket.Conn, runner ResponsesWSRequestRunner) *types.NewAPIError {
	ctx, cancel := context.WithCancel(c.Request.Context())
	s := &responsesWSSession{ctx: ctx, cancel: cancel, client: client, runner: runner,
		request: c.Request.Clone(ctx), requestID: c.GetString(common.RequestIdKey)}
	if s.requestID == "" {
		s.requestID = common.NewRequestId()
	}
	maxMB := appconstant.MaxRequestBodyMB
	if maxMB <= 0 {
		maxMB = 128
	}
	client.SetReadLimit(int64(maxMB) << 20)
	defer func() {
		// Unless an earlier shutdown ended the read, the client closed or left.
		// Gorilla already answered a client close frame, so this tells the upstream.
		s.shutdown(websocket.CloseNormalClosure, "")
		s.workers.Wait()
	}()

	for {
		_, message, err := client.ReadMessage()
		if err != nil {
			return nil
		}
		envelope, streamID, err := parseResponsesWSEnvelope(message)
		eventType := envelope.Type
		if err != nil {
			s.sendError(envelope.EventID, streamID, newResponsesWSInvalidRequestError(err))
			continue
		}
		if eventType != responsesWSEventTypeResponseCreate {
			// Controls are owned by the active request too. In particular a cancel
			// arriving during authentication must not precede its upstream create.
			state := s.getCurrent()
			if eventType != "response.cancel" || state == nil {
				s.sendError(envelope.EventID, streamID, newResponsesWSInvalidRequestError(fmt.Errorf("unsupported websocket event %q", eventType)))
				continue
			}
			select {
			case state.controls <- responsesWSControl{body: message, eventID: envelope.EventID, streamID: streamID}:
				// Only an accepted control can cancel admission. While queued,
				// the slot stays occupied and Cancel publishes its ID to the worker.
				if (streamID == "" || streamID == state.streamID) && !ojson.GetBytesNoCopy(message, "response_id").Exists() {
					eventID := envelope.EventID
					state.cancelEventID.Store(&eventID)
					state.admissionWait.Cancel()
				}
			case <-state.done:
			case <-s.ctx.Done():
				return nil
			default:
				s.sendError(envelope.EventID, streamID, newResponsesWSInvalidRequestError(errors.New("a response control event is already pending")))
			}
			continue
		}
		requestContext, wait := middleware.WithAdmissionWait(s.ctx)
		state := &responsesWSCallState{
			inbox:         make(chan responsesWSMessage),
			controls:      make(chan responsesWSControl, 1),
			done:          make(chan struct{}),
			admissionWait: wait,
			streamID:      streamID,
		}
		if !s.tryReserveCurrent(state) {
			s.sendError(envelope.EventID, streamID, types.NewErrorWithStatusCode(errors.New("another response.create is already in progress on this websocket connection"), types.ErrorCodeInvalidRequest, http.StatusConflict, types.ErrOptionWithSkipRetry()))
			continue
		}
		requestID := fmt.Sprintf("%s-ws-%d", s.requestID, s.nextEventIndex)
		s.nextEventIndex++
		s.workers.Go(func() { s.runRequest(requestContext, state, message, envelope, requestID) })
	}
}

func (s *responsesWSSession) runRequest(requestContext context.Context, state *responsesWSCallState, message []byte, envelope responsesWSCreateEvent, requestID string) {
	streamID := state.streamID
	create, parseErr := normalizeResponsesWSCreateEvent(message, envelope, streamID)
	var apiErr *types.NewAPIError
	var clientError *types.NewAPIError
	var upstreamURLs []string
	errorLog := &responsesWSErrorLogHolder{}
	defer func() {
		var delivered *service.GatewayErrorResponse
		defer func() {
			// Retain this turn's interception decision before the terminal
			// client write is delivered, while its own evidence lease is still
			// readable. The write itself may read the published original.
			service.RetainWSTurnInterception(requestID, errorLog.draft, errorLog.EvidenceOriginal())
			errorLog.draft.Write(delivered)
			common.DropEvidenceOriginal(requestID)
			errorLog.ReleaseEvidence()
		}()
		if recovered := recover(); recovered != nil {
			apiErr = types.NewError(fmt.Errorf("responses websocket request panic: %v", recovered), types.ErrorCodeBadResponse, types.ErrOptionWithSkipRetry())
			state.closeCode = websocket.CloseInternalServerErr
		}
		// Finish the middleware count before publishing the terminal event. Hold
		// admission while writing it so an immediate next create cannot race
		// the current request's release. A failing request also shuts down
		// before that release, so a concurrent upstream close cannot report it
		// as a normal closure; shutdown itself takes neither lock.
		outgoing := state.terminal
		if apiErr != nil {
			if clientError == nil {
				clientError = service.PrepareSafeClientError(nil, apiErr, requestID)
			}
			if body, err := buildResponsesWSErrorPayload(envelope.EventID, streamID, clientError, upstreamURLs...); err == nil {
				outgoing = &responsesWSMessage{kind: websocket.TextMessage, body: body}
			}
		}
		s.clientWriteMu.Lock()
		s.stateMu.Lock()
		// Settlement, report hooks and middleware have finished. Release before
		// publishing the terminal, while the next turn is still fenced out.
		s.releaseTurnLease(state.leaseTarget, state.lease)
		if outgoing != nil {
			if err := s.client.SetWriteDeadline(s.clientWriteBudget.Deadline(time.Now(), len(outgoing.body))); err != nil {
				state.closeCode = websocket.CloseInternalServerErr
			} else if err := s.client.WriteMessage(outgoing.kind, outgoing.body); err != nil {
				state.closeCode = websocket.CloseInternalServerErr
			} else if apiErr == nil || types.IsRecordErrorLog(apiErr) {
				delivered = service.GatewayErrorResponseFromPayload(outgoing.body, 0)
			}
		}
		if state.closeCode != 0 {
			s.shutdown(state.closeCode, state.closeReason)
		}
		s.current = nil
		close(state.done)
		s.stateMu.Unlock()
		s.clientWriteMu.Unlock()
	}()
	request := s.request.Clone(context.WithValue(requestContext, responsesWSErrorLogKey{}, errorLog))
	request.Body = io.NopCloser(bytes.NewReader(message))
	request.ContentLength = int64(len(message))
	request.Header.Set("Content-Type", "application/json")
	apiErr = s.runner(request, requestID, func(c *gin.Context) *types.NewAPIError {
		if parseErr != nil {
			return newResponsesWSInvalidRequestError(parseErr)
		}
		c.Request.Body = io.NopCloser(bytes.NewReader(create.Body))
		c.Request.ContentLength = int64(len(create.Body))
		callErr := s.runCall(c, state, create)
		upstreamURLs = common.UpstreamAddresses(c)
		clientError = service.PrepareSafeClientError(c, callErr)
		if draft := service.TakeDeferredRelayErrorLog(c); draft != nil {
			errorLog.draft = draft
		}
		return callErr
	})
	if apiErr == nil && state.admissionWait.Cancelled() {
		event := gin.H{"type": "response.cancelled", "response": gin.H{"status": "cancelled", "output": []any{}}}
		if cancelID := state.cancelEventID.Load(); cancelID != nil && *cancelID != "" {
			event["event_id"] = *cancelID
		}
		if streamID != "" {
			event["stream_id"] = streamID
		}
		body, _ := common.Marshal(event)
		state.terminal = &responsesWSMessage{kind: websocket.TextMessage, body: body}
	}
	if apiErr != nil && (apiErr.StatusCode == http.StatusUnauthorized || apiErr.StatusCode == http.StatusForbidden) {
		state.closeCode = websocket.ClosePolicyViolation
	}
}

func (s *responsesWSSession) runCall(c *gin.Context, state *responsesWSCallState, create responsesWSCreateRequest) (apiErr *types.NewAPIError) {
	service.MarkResponsesWebSocketRequest(c)
	policy := service.RequestPolicy(c)
	goalHeader := c.Request.Header
	if s.goalHeaderUsed {
		goalHeader = nil
	}
	s.goalHeaderUsed = true
	originalCallRequest := c.Request
	defer func() { c.Request = originalCallRequest }()
	modelName := create.Request.Model
	started := time.Now()
	var info *relaycommon.RelayInfo
	var pendingLease *service.ChannelCapacityLease
	billingPrepared := false
	var ingressSteps []relaycommon.RequestPluginStep
	var ingressRecord []relaycommon.RequestPluginRecord
	// stopErr is the error the client gets for a response a request plugin
	// stopped while checking its text.
	var stopErr *types.NewAPIError
	var terminalError *types.NewAPIError
	defer func() {
		if recovered := recover(); recovered != nil {
			apiErr = types.NewError(fmt.Errorf("responses websocket call panic: %v", recovered), types.ErrorCodeBadResponse, types.ErrOptionWithSkipRetry())
			state.closeCode = websocket.CloseInternalServerErr
		}
		if pendingLease != nil {
			if coordinationErr := pendingLease.Err(); coordinationErr != nil {
				apiErr = coordinationErr
			}
			pendingLease.Release()
		}
		s.connectionMu.Lock()
		if s.capacityErr != nil && !policy.Successful {
			apiErr = s.capacityErr
		}
		s.connectionMu.Unlock()
		if info == nil && modelName != "" {
			info = &relaycommon.RelayInfo{OriginModelName: modelName, UsingGroup: common.GetContextKeyString(c, appconstant.ContextKeyUsingGroup), StartTime: started}
			info.SetRequestPluginIngress(ingressSteps, ingressRecord)
		}
		if !service.IsChannelCapacityError(apiErr) {
			perfmetrics.RecordRelayResult(c.Request.Context(), info, apiErr)
		}
		if policy.CurrentChannelID > 0 && service.IsChannelFailure(apiErr) {
			service.RecordChannelFailure(c)
		}
		if policy.Successful {
			service.RecordChannelAffinity(c, s.lockedChannelID)
		}
		// Settlement already marks the request policy successful, and nothing
		// reads a termination decision after this point on the WebSocket path,
		// so neither policy record belongs here.
		if info != nil && billingPrepared {
			apiErr = RefundFailedRequestBilling(c, info, apiErr)
		}
		// The request plugins' report hooks get the response once it settled.
		requestplugin.Report(c, types.RelayFormatOpenAIResponses, info, ingressRecord, cmp.Or(apiErr, stopErr))
		// A plugin reply stop is a delivered client response, not a failed
		// request, so only gateway and upstream errors write an error log.
		if finalError := cmp.Or(apiErr, terminalError); finalError != nil &&
			!c.GetBool("request_error_log_excluded") {
			service.DeferRelayErrorLog(c, policy.CurrentChannelID, finalError, info)
		}
	}()
	if modelName == "" {
		return newResponsesWSInvalidRequestError(errors.New("model is required"))
	}
	// A socket turn owns a fresh identity; retries within that turn keep it.
	common.SetContextKey(c, appconstant.ContextKeyCanonicalModel, "")
	common.SetContextKey(c, appconstant.ContextKeyCatalogModel, "")
	common.SetContextKey(c, appconstant.ContextKeyRequestedModel, "")
	constraints := service.GetChannelConstraints(c)
	filters := constraints.Filters[:0]
	for _, filter := range constraints.Filters {
		if filter.Kind != appdto.FilterModelIdentity {
			filters = append(filters, filter)
		}
	}
	constraints.Filters = filters
	common.SetContextKey(c, appconstant.ContextKeyOriginalModel, modelName)
	common.SetContextKey(c, appconstant.ContextKeyRequestStartTime, time.Now())
	// As on HTTP, the request plugins' ingress reads the create before the
	// model access and channel checks; a changed body is decoded again.
	changed, ingressSteps, ingressRecord, ingressErr := requestplugin.SocketIngress(c, types.RelayFormatOpenAIResponses)
	if ingressErr != nil {
		ingress := &relaycommon.RelayInfo{}
		ingress.SetRequestPluginIngress(ingressSteps, ingressRecord)
		service.DeferRelayErrorLog(c, 0, ingressErr, ingress)
		return ingressErr
	}
	if changed {
		if apiErr = reloadResponsesWSCreate(c, &create); apiErr != nil {
			return apiErr
		}
	}
	canonical, resolveErr := service.ResolveRequestModelIdentity(c, create.Request.Model)
	if resolveErr != nil {
		return types.NewErrorWithStatusCode(resolveErr, types.ErrorCodeAccessDenied, http.StatusForbidden, types.ErrOptionWithSkipRetry())
	}
	modelName = canonical
	if s.lockedModel != "" && modelName != s.lockedModel {
		return newResponsesWSInvalidRequestError(fmt.Errorf("responses websocket connection is locked to model %q", s.lockedModel))
	}
	create.Request.Model = modelName
	if apiErr = checkResponsesWSModelAccess(c, modelName); apiErr != nil {
		return apiErr
	}
	service.GetChannelConstraints(c).AddFilter(appdto.ChannelFilter{Kind: appdto.FilterRequestPath, RequestPath: c.Request.URL.Path})
	// Each message carries its own turn descriptor, so the goal classification
	// is recomputed per message. The handshake header may describe the first
	// turn only; it must not become a fallback for later turns on this socket.
	goalTurn := service.ClassifyGoalTurnMessage(create.Request.ClientMetadata, goalHeader)
	service.ApplyGoalTurnConstraint(c, goalTurn)
	if s.lockedChannelID != 0 && service.ResponsesEncryptedConnectionMustReconnect(c, modelName, common.GetContextKeyString(c, appconstant.ContextKeyUsingGroup), s.lockedChannelID, s.lockedAllocationID) {
		s.disconnectEncryptedTarget()
	}

	retry := &service.RetryParam{Ctx: c, TokenGroup: common.GetContextKeyString(c, appconstant.ContextKeyUsingGroup), ModelName: modelName, RequestPath: c.Request.URL.Path, Retry: common.GetPointer(0)}
retryEncrypted:
	for {
		apiErr = nil
		if s.lockedChannelID != 0 {
			service.GetPreferredChannelByAffinity(c, modelName, common.GetContextKeyString(c, appconstant.ContextKeyUsingGroup))
			if apiErr = s.restoreConnectionContext(c, modelName); apiErr != nil {
				return apiErr
			}
			settings, _ := common.GetContextKeyType[dto.ChannelSettings](c, appconstant.ContextKeyChannelSetting)
			pendingLease, apiErr = service.AcquireSelectedChannelCapacity(originalCallRequest.Context(), c, s.lockedChannelID, settings)
			if apiErr != nil {
				return apiErr
			}
			target := s.getTarget()
			if target == nil || !s.setTarget(target, pendingLease) {
				return types.NewError(context.Canceled, types.ErrorCodeBadResponse, types.ErrOptionWithSkipRetry())
			}
			state.lease, state.leaseTarget = pendingLease, target
			c.Request = c.Request.WithContext(pendingLease.Context())
			pendingLease = nil
			info = relaycommon.GenRelayInfoResponses(c, &create.Request)
			info.IsStream = true
			info.SetRequestPluginIngress(ingressSteps, ingressRecord)
			common.SetContextKey(c, appconstant.ContextKeyIsStream, true)
			if apiErr = service.PrepareResponsesEncryptedContext(c, info); apiErr != nil {
				return apiErr
			}
			if apiErr = PrepareRequestBilling(c, info); apiErr != nil {
				return apiErr
			}
			billingPrepared = true
			var payload []byte
			payload, apiErr = buildResponsesWSCreatePayload(c, info, create.Request, create.Generate, create.StreamID)
			if apiErr != nil {
				recordResponsesWSPluginError(c, info, apiErr)
				return apiErr
			}
			if apiErr = service.PrepareAttemptChannelBudget(c, info); apiErr != nil {
				return apiErr
			}
			if err := s.writeTarget(websocket.TextMessage, payload); err != nil {
				state.closeCode = websocket.CloseInternalServerErr
				return types.NewError(err, types.ErrorCodeBadResponse, types.ErrOptionWithSkipRetry())
			}
		} else {
			for retry.GetRetry() <= common.RetryTimes {
				var channel *appmodel.Channel
				var lastBusy *types.NewAPIError
				for {
					var selectionErr *types.NewAPIError
					channel, selectionErr = selectResponsesWSChannel(c, modelName, retry)
					if selectionErr != nil {
						if service.ResponsesEncryptedProducerRejected(c, c.GetInt("channel_id"), selectionErr, common.RetryTimes-retry.GetRetry()) {
							continue
						}
						if apiErr != nil {
							return apiErr
						}
						if lastBusy != nil {
							return lastBusy
						}
						return selectionErr
					}
					// The physical socket is reusable; capacity belongs to this turn.
					pendingLease, selectionErr = service.AcquireSelectedChannelCapacity(originalCallRequest.Context(), c, channel.Id, channel.GetSetting())
					if selectionErr == nil {
						break
					}
					if service.ResponsesEncryptedProducerRejected(c, channel.Id, selectionErr, common.RetryTimes-retry.GetRetry()) {
						continue
					}
					if service.ResponsesEncryptedRecoveryPending(c) || service.ResponsesEncryptedContextDropped(c) {
						return selectionErr
					}
					if !service.RetryChannelAdmission(c, channel.Id, selectionErr, retry) {
						return selectionErr
					}
					lastBusy = selectionErr
				}
				c.Request = originalCallRequest.WithContext(pendingLease.Context())
				if draft := service.TakeDeferredRelayErrorLog(c); draft != nil {
					draft.Write(nil)
				}
				if info == nil {
					info = relaycommon.GenRelayInfoResponses(c, &create.Request)
					info.IsStream = true
					info.SetRequestPluginIngress(ingressSteps, ingressRecord)
					common.SetContextKey(c, appconstant.ContextKeyIsStream, true)
				}
				info.ChannelBudget = relaycommon.BudgetAttempt{}
				info.RetryIndex = retry.GetRetry()
				if apiErr = service.PrepareResponsesEncryptedContext(c, info); apiErr != nil {
					return apiErr
				}
				if !billingPrepared {
					if apiErr = PrepareRequestBilling(c, info); apiErr != nil {
						return apiErr
					}
					billingPrepared = true
				} else {
					info.PriceData.GroupRatioInfo = helper.HandleGroupRatio(c, info)
					if apiErr = service.PrepareTieredBillingForSelectedGroup(c, info); apiErr != nil {
						return apiErr
					}
				}
				info.RetryIndex = retry.GetRetry()
				policy.BeginAttempt(channel, info.UsingGroup)
				var payload []byte
				payload, apiErr = buildResponsesWSCreatePayload(c, info, create.Request, create.Generate, create.StreamID)
				if apiErr != nil {
					recordResponsesWSPluginError(c, info, apiErr)
					return apiErr
				}
				adaptor := GetAdaptor(info.ApiType)
				adaptor.Init(info)
				originalRequest := c.Request
				c.Request = originalRequest.WithContext(pendingLease.Context())
				target, dialErr := relaychannel.DoWssRequest(adaptor, c, info, nil)
				c.Request = originalRequest
				if dialErr != nil {
					coordinationErr := pendingLease.Err()
					pendingLease.Release()
					pendingLease = nil
					c.Request = originalCallRequest
					if coordinationErr != nil {
						return coordinationErr
					}
					apiErr = service.NormalizeViolationFeeError(types.NewError(dialErr, types.ErrorCodeDoRequestFailed))
					info.LastError = apiErr
					if !service.ResponsesEncryptedContextDropped(c) && service.RetryChannelBudgetAdmission(c, channel.Id, apiErr, retry) {
						service.ReleaseAttemptChannelBudget(c, info)
						continue
					}
					if service.IsChannelBudgetCandidateRejection(c, apiErr) {
						return apiErr
					}
					service.AppendUsedChannel(c, channel.Id)
					service.ResetStatusCode(apiErr, c.GetString("status_code_mapping"))
					decision := service.DecideRelayRetry(c, apiErr, common.RetryTimes-retry.GetRetry())
					recoverEncrypted, recoveryErr := service.RetryResponsesEncryptedContext(c, info, apiErr, common.RetryTimes-retry.GetRetry(), decision.Action == "retry")
					if recoveryErr != nil {
						return recoveryErr
					}
					if recoverEncrypted {
						decision.Action = "retry"
					} else if service.ResponsesEncryptedContextDropped(c) {
						decision.Action = "stop"
					}
					service.RecordPolicyFailure(c, channel.Id, apiErr, decision)
					service.ProcessChannelError(c, *types.NewChannelError(channel.Id, channel.Type, channel.Name, channel.ChannelInfo.IsMultiKey, info.ApiKey, channel.GetAutoBan()), apiErr, info, true)
					if decision.Action == "retry" {
						// Keep a final attempt's reservation for the deferred fee policy.
						service.ReleaseAttemptChannelBudget(c, info)
						retry.IncreaseRetry()
						continue
					}
					return apiErr
				}
				service.AppendUsedChannel(c, channel.Id)
				if !s.setTarget(target, pendingLease) {
					return types.NewError(context.Canceled, types.ErrorCodeBadResponse, types.ErrOptionWithSkipRetry())
				}
				c.Request = c.Request.WithContext(pendingLease.Context())
				state.lease, state.leaseTarget = pendingLease, target
				pendingLease = nil // the active turn, not the idle socket, owns it
				// DoWssRequest admitted this first turn before dialing the socket.
				if err := s.writeTarget(websocket.TextMessage, payload); err != nil {
					state.closeCode = websocket.CloseInternalServerErr
					return types.NewError(err, types.ErrorCodeBadResponse, types.ErrOptionWithSkipRetry())
				}
				s.lockedModel, s.lockedChannelID, s.lockedGroup = modelName, channel.Id, info.UsingGroup
				s.lockedKey, s.lockedKeyIndex = info.ApiKey, info.ChannelMultiKeyIndex
				allocation, _ := common.GetContextKeyType[appmodel.ChannelAllocation](c, appconstant.ContextKeyChannelAllocation)
				s.lockedAllocationID, s.lockedAllocationRevision = allocation.EntryID, allocation.Revision
				s.lockedAuthorizationHash = allocation.AuthorizationFingerprint
				s.lockedAuthorizationEpoch = allocation.AuthorizationEpoch
				s.lockedRoute, _ = connectionOtherSettings(c, channel).AdvancedCustom.MatchPathForModel(c.Request.URL.Path, modelName)
				s.lockedContext = make(map[appconstant.ContextKey]any)
				for _, key := range []appconstant.ContextKey{
					appconstant.ContextKeyChannelId, appconstant.ContextKeyChannelName, appconstant.ContextKeyChannelType,
					appconstant.ContextKeyChannelCreateTime, appconstant.ContextKeyChannelSetting, appconstant.ContextKeyChannelOtherSetting,
					appconstant.ContextKeyChannelParamOverride, appconstant.ContextKeyChannelHeaderOverride, appconstant.ContextKeyChannelOrganization,
					appconstant.ContextKeyChannelAutoBan, appconstant.ContextKeyChannelModelMapping, appconstant.ContextKeyChannelStatusCodeMapping,
					appconstant.ContextKeyChannelIsMultiKey, appconstant.ContextKeyChannelMultiKeyIndex, appconstant.ContextKeyChannelKey, appconstant.ContextKeyChannelBaseUrl,
					appconstant.ContextKeyChannelKeyProtocol,
					appconstant.ContextKeyUpstreamRequestOrigin, appconstant.ContextKeyProviderPlugin,
				} {
					if value, ok := c.Get(string(key)); ok {
						s.lockedContext[key] = value
					}
				}
				s.registerChannelClose(channel.Id)
				s.startTargetReader(target)
				apiErr = nil
				break
			}
			if apiErr != nil {
				return apiErr
			}
		}

		// The request plugins' reply check reads the text of the response before
		// the client gets it; without a reply or report instance the events go
		// out untouched.
		socket := requestplugin.ResponsesSocket(c, info, func(message []byte) {
			if err := s.writeClient(websocket.TextMessage, message); err != nil {
				s.shutdown(websocket.CloseInternalServerErr, "")
			}
		})
		// terminalOf is the event that ends the response for the client: the
		// reply check reads the rest of the text first, and a response it
		// stopped ends with the error instead.
		var responseID string
		responseBound := false
		terminalOf := func(incoming responsesWSMessage) *responsesWSMessage {
			if socket != nil && stopErr == nil && incoming.kind == websocket.TextMessage {
				if body := socket.Terminal(incoming.body); body != nil {
					incoming.body = body
				}
				stopErr = socket.Stopped()
			}
			if stopErr == nil {
				return &incoming
			}
			openAIErr := service.PrepareSafeClientError(c, stopErr).ToOpenAIError(common.UpstreamAddresses(c)...)
			body, _ := common.Marshal(&responsesWSErrorEvent{Type: "error", Status: stopErr.StatusCode, EventID: create.EventID, StreamID: create.StreamID, ResponseID: responseID, Error: &openAIErr})
			return &responsesWSMessage{kind: websocket.TextMessage, body: body}
		}
		// finishSocket ends the reply check of a response that ended without
		// its terminal event.
		finishSocket := func() {
			if socket != nil && stopErr == nil {
				socket.Finish()
				stopErr = socket.Stopped()
			}
		}

		accumulator := service.NewResponsesUsageAccumulator(info)
		info.StreamStatus = relaycommon.NewStreamStatus()
		info.StreamStatus.RequireTerminal()
		common.SetContextKey(c, appconstant.ContextKeyResponseStreamStatus, info.StreamStatus)
		timeout := time.Duration(appconstant.StreamingTimeout) * time.Second
		if timeout <= 0 {
			timeout = 300 * time.Second
		}
		idle := time.NewTimer(timeout)
		defer idle.Stop()
		accepted := false
		committed := false
		sawWork := false
		var framing []responsesWSMessage
		framingBytes := 0
		var pendingControl []byte
		var sentControl []byte
		// cancelled is set once the response.cancel of a stop went upstream.
		cancelled := false
		for {
			select {
			case incoming := <-state.inbox:
				idle.Reset(timeout)
				if incoming.err != nil {
					finishSocket()
					info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonScannerErr, incoming.err)
					state.closeCode, state.closeReason = websocket.CloseInternalServerErr, "upstream connection closed"
					ConsumeResponsesQuota(c, info, accumulator.Finish())
					return nil
				}
				info.SetFirstResponseTime()
				// Inspect and settle the original event below. Every client/plugin
				// writer uses this separate projection, including other-stream events.
				clientIncoming := incoming
				if incoming.kind == websocket.TextMessage {
					body, err := service.SanitizeUpstreamErrorEvent(c, incoming.body, 0)
					if err != nil {
						invalid := types.NewError(err, types.ErrorCodeBadResponse)
						body, _ = buildResponsesWSErrorPayload(create.EventID, create.StreamID, service.PrepareSafeClientError(c, invalid))
					}
					clientIncoming.body = body
				}
				var event struct {
					dto.ResponsesStreamResponse
					StreamID string `json:"stream_id"`
				}
				if err := common.Unmarshal(incoming.body, &event); err != nil {
					info.StreamStatus.RecordError("invalid upstream websocket event")
				} else {
					if event.Type != "error" && event.StreamID != "" && event.StreamID != create.StreamID {
						if err := s.writeClient(clientIncoming.kind, clientIncoming.body); err != nil {
							s.shutdown(websocket.CloseInternalServerErr, "")
						}
						continue
					}
					// A repeated terminal from the previous response must never finish
					// a subsequent request on this persistent connection.
					if event.Response != nil && event.Response.ID != "" && event.Response.ID == s.lastResponseID {
						continue
					}
					service.ObserveResponsesEncryptedOutput(c, incoming.body)
					if event.Response != nil {
						usage := event.Response.Usage
						sawWork = sawWork || len(event.Response.Output) > 0 || usage != nil && (usage.InputTokens > 0 || usage.OutputTokens > 0 || usage.TotalTokens > 0 || usage.PromptTokens > 0 || usage.CompletionTokens > 0)
					}
					if event.Type == "error" {
						var rejection responsesWSErrorEvent
						_ = common.Unmarshal(incoming.body, &rejection)
						if rejection.ResponseID != "" && rejection.ResponseID == s.lastResponseID {
							continue
						}
						terminal, ambiguous, controlError := responsesWSErrorEndsRequest(rejection, create.StreamID, responseID, sentControl)
						if !terminal {
							// A stopped response sends nothing more before its error.
							if stopErr != nil {
								if controlError {
									sentControl = nil
								}
								continue
							}
							if err := s.writeClient(clientIncoming.kind, clientIncoming.body); err != nil {
								s.shutdown(websocket.CloseInternalServerErr, "")
							}
							// Only a control error in this stream resolves its pending control.
							if controlError {
								sentControl = nil
							}
							continue
						}
						if rejection.Error == nil {
							rejection.Error = &types.OpenAIError{Type: "invalid_request_error", Message: event.Message, Code: event.Code}
						}
						rejected := types.WithOpenAIError(*rejection.Error, rejection.Status, types.ErrOptionWithSkipRetry())
						if rejected.StatusCode < 400 || rejected.StatusCode > 599 {
							rejected.StatusCode = http.StatusBadRequest
						}
						if !committed && !sawWork && pendingControl == nil && sentControl == nil && stopErr == nil {
							recoverEncrypted, recoveryErr := service.RetryResponsesEncryptedContext(c, info, rejected, common.RetryTimes-retry.GetRetry(), false)
							if recoveryErr != nil {
								return recoveryErr
							}
							if recoverEncrypted {
								service.ReleaseAttemptChannelBudget(c, info)
								s.disconnectEncryptedTarget()
								c.Request = c.Request.WithContext(s.ctx)
								retry.IncreaseRetry()
								continue retryEncrypted
							}
						}
						if accepted {
							for _, frame := range framing {
								if socket != nil && frame.kind == websocket.TextMessage {
									socket.Event(frame.body)
								} else if err := s.writeClient(frame.kind, frame.body); err != nil {
									s.shutdown(websocket.CloseInternalServerErr, "")
								}
							}
							upstreamError := rejection.Error
							if upstreamError == nil {
								upstreamError = &types.OpenAIError{Message: event.Message, Code: event.Code}
							}
							terminalError = types.WithOpenAIError(*upstreamError, rejection.Status)
							if rejection.Error != nil {
								code := ""
								if rejection.Error.Code != nil {
									code = fmt.Sprint(rejection.Error.Code)
								}
								info.StreamStatus.MarkFailed(code, rejection.Error.Type, rejection.Status)
							}
							accumulator.Observe(&event.ResponsesStreamResponse, incoming.body)
							info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonDone, nil)
							s.lastResponseID = responseID
							state.terminal = terminalOf(clientIncoming)
							if ambiguous {
								state.closeCode = websocket.CloseInternalServerErr
							}
							ConsumeResponsesQuota(c, info, accumulator.Finish())
							return nil
						}
						return rejected
					}
					if strings.HasPrefix(event.Type, "response.") {
						accepted = true
						if event.Response != nil && event.Response.ID != "" {
							responseID = event.Response.ID
							if !responseBound {
								responseBound = true
								service.RecordResponsesRequestID(c, info, responseID)
							}
						}
					}
					if event.Type == "response.failed" && !committed && !sawWork && pendingControl == nil && sentControl == nil && stopErr == nil && event.Response != nil {
						usage := event.Response.Usage
						if usage == nil || usage.InputTokens == 0 && usage.OutputTokens == 0 && usage.TotalTokens == 0 && usage.PromptTokens == 0 && usage.CompletionTokens == 0 {
							if upstreamError := event.Response.GetOpenAIError(); upstreamError != nil {
								rejected := types.WithOpenAIError(*upstreamError, http.StatusBadRequest)
								recoverEncrypted, recoveryErr := service.RetryResponsesEncryptedContext(c, info, rejected, common.RetryTimes-retry.GetRetry(), false)
								if recoveryErr != nil {
									return recoveryErr
								}
								if recoverEncrypted {
									service.ReleaseAttemptChannelBudget(c, info)
									s.disconnectEncryptedTarget()
									c.Request = c.Request.WithContext(s.ctx)
									retry.IncreaseRetry()
									continue retryEncrypted
								}
							}
						}
					}
					// A created/in-progress frame may already report billable usage.
					// Retain that cumulative fact even if a later refusal omits it.
					if event.Response != nil {
						accumulator.ObserveKnownUsage(event.Response.Usage)
					}
					accumulator.Observe(&event.ResponsesStreamResponse, incoming.body)
				}
				if !committed && !sawWork && service.ResponsesEncryptedCanRecover(c, common.RetryTimes-retry.GetRetry()) &&
					(event.Type == "response.created" || event.Type == "response.in_progress") && framingBytes+len(clientIncoming.body) <= 64<<10 {
					framing = append(framing, clientIncoming)
					framingBytes += len(clientIncoming.body)
					if pendingControl != nil {
						if err := s.writeTarget(websocket.TextMessage, pendingControl); err != nil {
							s.shutdown(websocket.CloseInternalServerErr, "")
						}
						sentControl, pendingControl = pendingControl, nil
					}
					continue
				}
				for _, frame := range framing {
					if socket != nil && frame.kind == websocket.TextMessage {
						socket.Event(frame.body)
					} else if err := s.writeClient(frame.kind, frame.body); err != nil {
						s.shutdown(websocket.CloseInternalServerErr, "")
					}
				}
				framing = nil
				committed = true
				switch event.Type {
				case "response.completed", "response.done", "response.incomplete", "response.failed", "response.cancelled", "response.canceled":
					// Only a projected terminal error needs a response snapshot. Empty
					// error members on successful events are inert. Keep the original
					// provider envelope for diagnostics, independent of settlement.
					if service.GatewayErrorResponseFromPayload(clientIncoming.body, 0) != nil {
						var upstreamError *types.OpenAIError
						for _, path := range []string{"error", "response.error", "response.status_details.error"} {
							var errorField any
							if common.UnmarshalJsonStr(ojson.GetBytesNoCopy(incoming.body, path).Raw, &errorField) == nil && errorField != nil {
								upstreamError = dto.GetOpenAIError(errorField)
								break
							}
						}
						if upstreamError == nil {
							upstreamError = &types.OpenAIError{Message: "upstream websocket response failed"}
						}
						terminalError = types.WithOpenAIError(*upstreamError, http.StatusBadGateway)
					}
					if event.Response != nil {
						s.lastResponseID = event.Response.ID
					}
					info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonDone, nil)
					state.terminal = terminalOf(clientIncoming)
					ConsumeResponsesQuota(c, info, accumulator.Finish())
					return nil
				}
				if stopErr == nil {
					if socket != nil && clientIncoming.kind == websocket.TextMessage {
						socket.Event(clientIncoming.body)
						stopErr = socket.Stopped()
					} else if err := s.writeClient(clientIncoming.kind, clientIncoming.body); err != nil {
						s.shutdown(websocket.CloseInternalServerErr, "")
					}
				}
				if accepted && pendingControl != nil {
					if err := s.writeTarget(websocket.TextMessage, pendingControl); err != nil {
						s.shutdown(websocket.CloseInternalServerErr, "")
					}
					sentControl = pendingControl
					pendingControl = nil
				}
				if stopErr != nil && !cancelled && sentControl == nil {
					// A stop ends the response as a client cancel does; the
					// upstream terminal settles it and the client gets the error.
					cancelled = true
					cancel := map[string]string{"type": "response.cancel", "event_id": "evt_" + common.GetUUID()}
					if responseID != "" {
						cancel["response_id"] = responseID
					}
					if create.StreamID != "" {
						cancel["stream_id"] = create.StreamID
					}
					body, _ := common.Marshal(cancel)
					if err := s.writeTarget(websocket.TextMessage, body); err != nil {
						s.shutdown(websocket.CloseInternalServerErr, "")
					}
					sentControl = body
				}
			case control := <-state.controls:
				if stopErr != nil {
					// The response is already ending.
					continue
				}
				if pendingControl != nil || sentControl != nil {
					s.sendError(control.eventID, control.streamID, newResponsesWSInvalidRequestError(errors.New("a response control event is already pending")))
					continue
				}
				if !accepted {
					pendingControl = control.body
					continue
				}
				if err := s.writeTarget(websocket.TextMessage, control.body); err != nil {
					s.shutdown(websocket.CloseInternalServerErr, "")
				}
				sentControl = control.body
			case <-idle.C:
				finishSocket()
				info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonTimeout, context.DeadlineExceeded)
				state.closeCode, state.closeReason = websocket.CloseInternalServerErr, "upstream response timed out"
				ConsumeResponsesQuota(c, info, accumulator.Finish())
				return nil
			case <-s.ctx.Done():
				info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonClientGone, s.ctx.Err())
				ConsumeResponsesQuota(c, info, accumulator.Finish())
				return nil
			}
		}
	}
}

// A single generation is active, but a cancel can fail independently. Correlate
// available IDs first; uncorrelated control/server errors require a bounded
// connection close because continuing could leave the generation stuck forever.
func responsesWSErrorEndsRequest(event responsesWSErrorEvent, streamID, responseID string, control []byte) (terminal, ambiguous, controlError bool) {
	if len(control) > 0 {
		var pending struct {
			EventID    string `json:"event_id"`
			StreamID   string `json:"stream_id"`
			ResponseID string `json:"response_id"`
		}
		_ = common.Unmarshal(control, &pending)
		if event.EventID != "" && event.EventID == pending.EventID {
			return false, false, true
		}
		if event.ResponseID != "" && event.ResponseID == pending.ResponseID && event.ResponseID != responseID {
			return false, false, true
		}
		if (event.StreamID == "" || event.StreamID == pending.StreamID) && event.Error != nil && event.Error.Type == "invalid_request_error" {
			switch event.Error.Code {
			case "response_not_found", "response_not_active", "response_already_completed":
				return false, false, true
			}
		}
	}
	if event.StreamID != "" && event.StreamID != streamID || responseID != "" && event.ResponseID != "" && event.ResponseID != responseID {
		return false, false, false
	}
	return true, len(control) > 0 && event.ResponseID == "", false
}

func (s *responsesWSSession) restoreConnectionContext(c *gin.Context, model string) *types.NewAPIError {
	// The channel type is not rechecked: a locked channel keeps its type, and
	// the FilterResponsesWebSocket rules were applied when it was selected.
	channel, err := appmodel.CacheGetChannel(s.lockedChannelID)
	if err != nil || channel == nil || channel.Status != common.ChannelStatusEnabled || !channel.GetSetting().ResponsesWebSocketEnabled {
		return types.NewErrorWithStatusCode(errors.New("Responses WebSocket is disabled for this channel"), types.ErrorCode(appdto.FilterResponsesWebSocket), http.StatusForbidden, types.ErrOptionWithSkipRetry())
	}
	// Validate this turn against the same channel snapshot used for connection
	// restoration. Lookup failure must never skip policy evaluation and then
	// succeed on a second lookup. A locked socket needs a reconnect to reroute.
	if ok, kind := appmodel.ChannelSatisfiesFilters(channel, model, service.GetChannelConstraints(c).Filters, c.GetInt("id")); !ok {
		return newResponsesWSInvalidRequestError(fmt.Errorf("channel %d does not accept this request (%s); reconnect to route it to another channel", s.lockedChannelID, kind))
	}
	keyIndex := s.lockedKeyIndex
	var allocation appmodel.ChannelAllocation
	keyEnabled := false
	if s.lockedAllocationID > 0 {
		// Positions can move and two entries may have the same key text. Recover
		// only the allocation that authorized the established upstream socket.
		keyIndex = slices.Index(channel.KeyEntryIDs, s.lockedAllocationID)
		allocation, keyEnabled = channel.ChannelAllocationByPosition(keyIndex)
		// The epoch fences channel-wide eligibility and transport edits; the
		// fingerprint fences this allocation's credential and traffic scope, so a
		// presentation or capacity edit that only advances the CAS revision keeps
		// the established upstream credential.
		keyEnabled = keyEnabled && allocation.AuthorizationEpoch == s.lockedAuthorizationEpoch && allocation.Revision >= s.lockedAllocationRevision && allocation.AuthorizationFingerprint == s.lockedAuthorizationHash && allocation.Key == s.lockedKey &&
			(allocation.UserID == 0 || allocation.UserID == c.GetInt("id"))
	} else if channel.ChannelInfo.KeyEntryRevision == 0 {
		// Only a legacy, unmigrated channel can reuse its old credential pin
		// without a stable allocation. Never infer an identity after migration.
		keyEnabled = channel.Key == s.lockedKey
		if channel.ChannelInfo.IsMultiKey {
			keys := channel.GetKeys()
			keyEnabled = keyIndex >= 0 && keyIndex < len(keys) && keys[keyIndex] == s.lockedKey
		}
	}
	if status, set := channel.ChannelInfo.MultiKeyStatusList[keyIndex]; set && status != common.ChannelStatusEnabled {
		keyEnabled = false
	}
	if !keyEnabled || !channel.KeyServesModel(keyIndex, model) {
		return types.NewErrorWithStatusCode(errors.New("the upstream connection credential is no longer allowed; reconnect required"), types.ErrorCodeAccessDenied, http.StatusForbidden, types.ErrOptionWithSkipRetry())
	}
	// Changes that alter the physical upstream connection require a new
	// handshake. Request-level settings can be refreshed without rotating keys.
	baseURLs := channel.GetSetting().BaseURLs
	lockedBaseURL, _ := s.lockedContext[appconstant.ContextKeyChannelBaseUrl].(string)
	baseURLMatches := channel.GetBaseURL() == lockedBaseURL
	if channel.Type == appconstant.ChannelTypeOpenAI || channel.Type == appconstant.ChannelTypeAnthropic {
		baseURLMatches = false
		for _, candidate := range channel.GetBaseURLs() {
			if strings.TrimRight(candidate, "/") == strings.TrimRight(lockedBaseURL, "/") {
				baseURLMatches = true
				break
			}
		}
	}
	previousSettings, _ := s.lockedContext[appconstant.ContextKeyChannelSetting].(dto.ChannelSettings)
	if !baseURLMatches || !slices.Equal(baseURLs, previousSettings.BaseURLs) ||
		!reflect.DeepEqual(channel.GetHeaderOverride(), s.lockedContext[appconstant.ContextKeyChannelHeaderOverride]) {
		return types.NewErrorWithStatusCode(errors.New("upstream connection settings changed; reconnect required"), types.ErrorCodeAccessDenied, http.StatusForbidden, types.ErrOptionWithSkipRetry())
	}
	if previous, ok := s.lockedContext[appconstant.ContextKeyChannelSetting].(dto.ChannelSettings); ok && previous.Proxy != channel.GetSetting().Proxy {
		return types.NewErrorWithStatusCode(errors.New("upstream proxy changed; reconnect required"), types.ErrorCodeAccessDenied, http.StatusForbidden, types.ErrOptionWithSkipRetry())
	}
	// An advanced custom connection was dialed through the route matched for
	// this model. Only the fields that shape the upstream handshake force a
	// reconnect: target path, protocol conversion and credential placement.
	// Other channel types match the zero route on both sides.
	if pinned, ok := s.lockedContext[appconstant.ContextKeyProviderPlugin]; ok {
		c.Set(string(appconstant.ContextKeyProviderPlugin), pinned)
	}
	otherSettings := connectionOtherSettings(c, channel)
	route, _ := otherSettings.AdvancedCustom.MatchPathForModel(c.Request.URL.Path, model)
	if strings.TrimSpace(route.UpstreamPath) != strings.TrimSpace(s.lockedRoute.UpstreamPath) ||
		route.IsNative() != s.lockedRoute.IsNative() ||
		!reflect.DeepEqual(route.Auth, s.lockedRoute.Auth) {
		return types.NewErrorWithStatusCode(errors.New("upstream route changed; reconnect required"), types.ErrorCodeAccessDenied, http.StatusForbidden, types.ErrOptionWithSkipRetry())
	}
	if pin, found, _ := service.GetChannelConstraints(c).ResolvedPin(); found {
		if pin.ChannelId != s.lockedChannelID {
			return types.NewErrorWithStatusCode(errors.New("channel pin changed; reconnect required"), types.ErrorCodeAccessDenied, http.StatusForbidden, types.ErrOptionWithSkipRetry())
		}
	} else if allocation.UserID == 0 {
		group := common.GetContextKeyString(c, appconstant.ContextKeyUsingGroup)
		if group == "auto" {
			if !slices.Contains(service.GetRequestAutoGroups(c, common.GetContextKeyString(c, appconstant.ContextKeyUserGroup)), s.lockedGroup) {
				return types.NewErrorWithStatusCode(errors.New("the connection group is no longer allowed"), types.ErrorCodeAccessDenied, http.StatusForbidden, types.ErrOptionWithSkipRetry())
			}
			group = s.lockedGroup
			common.SetContextKey(c, appconstant.ContextKeyAutoGroup, group)
		}
		if !appmodel.IsChannelEnabledForGroupModel(group, model, s.lockedChannelID) {
			return types.NewErrorWithStatusCode(errors.New("the connection channel is no longer allowed for this group and model"), types.ErrorCodeAccessDenied, http.StatusForbidden, types.ErrOptionWithSkipRetry())
		}
	}
	for key, value := range s.lockedContext {
		c.Set(string(key), value)
	}
	common.SetContextKey(c, appconstant.ContextKeyChannelIsMultiKey, channel.ChannelInfo.IsMultiKey)
	common.SetContextKey(c, appconstant.ContextKeyChannelMultiKeyIndex, keyIndex)
	common.SetContextKey(c, appconstant.ContextKeyChannelKeyProtocol, channel.KeyUpstreamProtocol(keyIndex))
	if allocation.EntryID > 0 {
		service.SetSelectedChannelAllocation(c, allocation.EntryID, allocation.Revision)
		common.SetContextKey(c, appconstant.ContextKeyChannelAllocation, allocation)
	}
	common.SetContextKey(c, appconstant.ContextKeyChannelSetting, channel.GetSetting())
	common.SetContextKey(c, appconstant.ContextKeyChannelOtherSetting, otherSettings)
	common.SetContextKey(c, appconstant.ContextKeyChannelParamOverride, channel.GetParamOverride())
	mapping, mappingErr := channel.GetModelMappingForKey(keyIndex)
	if mappingErr != nil {
		return types.NewError(mappingErr, types.ErrorCodeChannelModelMappedError, types.ErrOptionWithSkipRetry())
	}
	common.SetContextKey(c, appconstant.ContextKeyChannelModelMapping, mapping)
	common.SetContextKey(c, appconstant.ContextKeyChannelStatusCodeMapping, channel.GetStatusCodeMapping())
	policy := service.RequestPolicy(c)
	policy.BeginAttempt(channel, s.lockedGroup)
	policy.AddEvent(service.PolicyEvent{ChannelID: channel.Id, Decision: service.PolicyDecision{Action: "select", Reason: "pinned_channel", Source: "channel_constraint"}})
	return nil
}

// connectionOtherSettings is the channel's other settings as its requests use
// them: a task plugin channel runs on the relay routes of the plugin pinned
// for the connection, with the channel's plugin config.
func connectionOtherSettings(c *gin.Context, channel *appmodel.Channel) dto.ChannelOtherSettings {
	otherSettings := channel.GetOtherSettings()
	pinned, _ := common.GetContextKey(c, appconstant.ContextKeyProviderPlugin)
	if plugin, ok := pinned.(jsplugin.PinnedPlugin); ok && channel.Type == appconstant.ChannelTypeTaskPlugin {
		otherSettings.AdvancedCustom = plugin.Plugin.Meta.ChannelRelayConfig(plugin.Plugin.ChannelConfigFor(otherSettings.PluginConfig))
	}
	return otherSettings
}

// reloadResponsesWSCreate decodes a create body the request plugins' ingress
// changed, with the checks the first decode applied.
func reloadResponsesWSCreate(c *gin.Context, create *responsesWSCreateRequest) *types.NewAPIError {
	storage, err := common.GetBodyStorage(c)
	var body []byte
	if err == nil {
		body, err = storage.Bytes()
	}
	var request dto.OpenAIResponsesRequest
	if err == nil {
		err = common.Unmarshal(body, &request)
	}
	if err == nil && helper.ExceedsMaxTokensLimit(request.MaxOutputTokens) {
		err = errors.New("max_output_tokens is invalid")
	}
	if err != nil {
		return newResponsesWSInvalidRequestError(err)
	}
	request.Stream = nil
	request.StreamOptions = nil
	create.Request = request
	return nil
}

// recordResponsesWSPluginError writes the error log of a create a request
// plugin stopped; it shows what the plugins did.
func recordResponsesWSPluginError(c *gin.Context, info *relaycommon.RelayInfo, apiErr *types.NewAPIError) {
	switch apiErr.GetErrorCode() {
	case types.ErrorCodeRequestRejected, types.ErrorCodeRequestPluginFailed:
		service.DeferRelayErrorLog(c, info.ChannelId, apiErr, info)
	}
}

func buildResponsesWSCreatePayload(c *gin.Context, info *relaycommon.RelayInfo, req dto.OpenAIResponsesRequest, generate common.RawMessage, streamID string) ([]byte, *types.NewAPIError) {
	_, body, closer, apiErr := PrepareResponsesRequest(c, info, &req)
	if apiErr != nil {
		return nil, apiErr
	}
	defer closer.Close()
	// Chat and Messages conversions are HTTP-only. Refuse before either a
	// dial or a send on a reused socket; never put their bodies in a Responses
	// WebSocket event or silently switch the selected Key's protocol.
	if info.UpstreamTextEndpoint == types.RelayFormatClaude || info.UpstreamTextEndpoint == types.RelayFormatOpenAI || info.UpstreamTextEndpoint == types.RelayFormatGemini {
		return nil, types.NewErrorWithStatusCode(
			errors.New(i18n.T(c, i18n.MsgRelayChannelEndpointUnsupported)),
			types.ErrorCodeInvalidRequest,
			http.StatusBadRequest,
			types.ErrOptionWithSkipRetry(),
		)
	}
	jsonData, err := io.ReadAll(body)
	if err != nil {
		return nil, types.NewError(err, types.ErrorCodeReadRequestBodyFailed, types.ErrOptionWithSkipRetry())
	}
	event, err := buildResponsesWSCreateEvent(jsonData, generate, streamID)
	if err != nil {
		return nil, types.NewError(err, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
	}
	return event, nil
}

func (s *responsesWSSession) startTargetReader(target *websocket.Conn) {
	s.connectionMu.Lock()
	closed := s.targetClosed
	done := s.targetReaderDone
	s.connectionMu.Unlock()
	limit := int64(helper.DefaultMaxScannerBufferSize)
	if appconstant.StreamScannerMaxBufferMB > 0 {
		limit = int64(appconstant.StreamScannerMaxBufferMB) << 20
	}
	target.SetReadLimit(limit)
	s.workers.Go(func() {
		defer close(done)
		for {
			kind, body, err := target.ReadMessage()
			select {
			case <-closed:
				return
			default:
			}
			incoming := responsesWSMessage{kind: kind, body: body, err: err}
			if state := s.getCurrent(); state != nil {
				select {
				case state.inbox <- incoming:
					if err != nil {
						return
					}
					continue
				case <-state.done:
				case <-closed:
					return
				case <-s.ctx.Done():
					return
				}
			}
			// No request owns this message. An idle upstream that closed
			// normally ends the client session with the same code.
			if err != nil {
				code := websocket.CloseInternalServerErr
				if websocket.IsCloseError(err, websocket.CloseNormalClosure, websocket.CloseGoingAway) {
					code = err.(*websocket.CloseError).Code
				}
				s.releaseIdleConnectionLease(target)
				s.shutdown(code, "upstream connection closed")
				return
			}
			if writeErr := s.writeClient(kind, body); writeErr != nil {
				s.shutdown(websocket.CloseInternalServerErr, "")
				return
			}
		}
	})
}

func (s *responsesWSSession) getCurrent() *responsesWSCallState {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	return s.current
}

func (s *responsesWSSession) tryReserveCurrent(state *responsesWSCallState) bool {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	if s.current != nil {
		return false
	}
	s.current = state
	return true
}

// releaseIdleConnectionLease frees the upstream slot once an idle upstream
// socket has closed and the session is shutting down for that reason. Only the
// lease belonging to closedTarget is released, preventing a closing reader from
// releasing a lease installed for a newer target connection.
func (s *responsesWSSession) releaseIdleConnectionLease(closedTarget *websocket.Conn) {
	if s.ctx.Err() != nil {
		return
	}
	s.connectionMu.Lock()
	if s.target != closedTarget {
		s.connectionMu.Unlock()
		return
	}
	lease := s.targetLease
	s.targetLease = nil
	stop := s.stopLeaseClose
	s.stopLeaseClose = nil
	s.connectionMu.Unlock()
	if stop != nil {
		stop()
	}
	if lease != nil {
		lease.Release()
	}
}
func (s *responsesWSSession) releaseTurnLease(target *websocket.Conn, lease *service.ChannelCapacityLease) {
	if lease == nil {
		return
	}
	s.connectionMu.Lock()
	var stop func() bool
	if s.target == target && s.targetLease == lease {
		s.targetLease = nil
		stop, s.stopLeaseClose = s.stopLeaseClose, nil
	}
	s.connectionMu.Unlock()
	if stop != nil {
		stop()
	}
	lease.Release()
}

func (s *responsesWSSession) getTarget() *websocket.Conn {
	s.connectionMu.Lock()
	defer s.connectionMu.Unlock()
	return s.target
}

func (s *responsesWSSession) setTarget(target *websocket.Conn, lease *service.ChannelCapacityLease) bool {
	s.connectionMu.Lock()
	defer s.connectionMu.Unlock()
	if s.ctx.Err() != nil || lease.Context().Err() != nil {
		_ = target.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""), time.Now().Add(time.Second))
		_ = target.Close()
		return false
	}
	if s.target != target {
		s.target = target
		s.targetClosed = make(chan struct{})
		s.targetReaderDone = make(chan struct{})
	}
	s.targetLease = lease
	s.stopLeaseClose = context.AfterFunc(lease.Context(), func() {
		s.connectionMu.Lock()
		if s.target != target || s.targetLease != lease {
			s.connectionMu.Unlock()
			return
		}
		s.capacityErr = lease.Err()
		// Fence a concurrent next turn before releasing connectionMu. Merely
		// checking target is insufficient when the same socket is reused.
		s.cancel()
		s.connectionMu.Unlock()
		s.shutdown(websocket.CloseInternalServerErr, "channel capacity lease ended")
	})
	return true
}

// An encrypted refusal before output may reconnect exactly once without ending
// the client session. Retire the old reader before closing its socket so its
// expected read error cannot terminate the replacement connection.
func (s *responsesWSSession) disconnectEncryptedTarget() {
	s.targetWriteMu.Lock()
	s.connectionMu.Lock()
	target, lease, unregister, stop, done := s.target, s.targetLease, s.unregister, s.stopLeaseClose, s.targetReaderDone
	if s.targetClosed != nil {
		close(s.targetClosed)
	}
	s.target, s.targetLease, s.unregister, s.stopLeaseClose, s.targetClosed = nil, nil, nil, nil, nil
	s.connectionMu.Unlock()
	if stop != nil {
		stop()
	}
	if unregister != nil {
		unregister()
	}
	if target != nil {
		_ = target.Close()
	}
	if done != nil {
		<-done
	}
	lease.Release()
	s.targetWriteMu.Unlock()
	// Response IDs are scoped to an upstream connection. The replacement
	// provider may legitimately issue the same ID as the retired connection.
	s.lastResponseID = ""
	s.lockedChannelID, s.lockedAllocationID, s.lockedAllocationRevision, s.lockedAuthorizationEpoch = 0, 0, 0, 0
	s.lockedAuthorizationHash = ""
	s.lockedKey, s.lockedGroup, s.lockedContext = "", "", nil
}

func (s *responsesWSSession) writeTarget(kind int, message []byte) error {
	s.targetWriteMu.Lock()
	defer s.targetWriteMu.Unlock()
	target := s.getTarget()
	if target == nil {
		return errors.New("responses websocket upstream is not connected")
	}
	if err := target.SetWriteDeadline(time.Now().Add(responsesWSWriteTimeout)); err != nil {
		return err
	}
	return target.WriteMessage(kind, message)
}

func (s *responsesWSSession) writeClient(kind int, message []byte) error {
	s.clientWriteMu.Lock()
	defer s.clientWriteMu.Unlock()
	if err := s.client.SetWriteDeadline(s.clientWriteBudget.Deadline(time.Now(), len(message))); err != nil {
		return err
	}
	return s.client.WriteMessage(kind, message)
}

func (s *responsesWSSession) sendError(eventID, streamID string, apiErr *types.NewAPIError) {
	if apiErr == nil {
		return
	}
	payload, err := buildResponsesWSErrorPayload(eventID, streamID, service.PrepareSafeClientError(nil, apiErr))
	if err == nil {
		_ = s.writeClient(websocket.TextMessage, payload)
	}
}

// shutdown ends the connection once. Each peer gets a close frame that says
// why, bounded to one second, and both sockets close even if a write failed.
// Close frames are control writes, which gorilla allows alongside a blocked
// data writer, so shutdown takes no write lock and never waits for workers.
func (s *responsesWSSession) shutdown(code int, reason string) {
	s.closeOnce.Do(func() {
		s.cancel()
		s.connectionMu.Lock()
		target, unregister := s.target, s.unregister
		lease, stopLeaseClose := s.targetLease, s.stopLeaseClose
		s.target, s.unregister = nil, nil
		s.targetLease, s.stopLeaseClose = nil, nil
		s.connectionMu.Unlock()
		if stopLeaseClose != nil {
			stopLeaseClose()
		}
		if unregister != nil {
			unregister()
		}
		closeMessage := websocket.FormatCloseMessage(code, reason)
		_ = s.client.WriteControl(websocket.CloseMessage, closeMessage, time.Now().Add(time.Second))
		if target != nil {
			_ = target.WriteControl(websocket.CloseMessage, closeMessage, time.Now().Add(time.Second))
			_ = target.Close()
		}
		lease.Release()
		_ = s.client.Close()
	})
}

func (s *responsesWSSession) registerChannelClose(channelID int) {
	unregister := wsmanager.Register(channelID, wsmanager.KindResponses, s.closeForPolicy)
	s.connectionMu.Lock()
	if s.ctx.Err() != nil {
		s.connectionMu.Unlock()
		unregister()
		return
	}
	s.unregister = unregister
	s.connectionMu.Unlock()
}

// closeForPolicy tells both peers why the connection ends, like the realtime
// relay does.
func (s *responsesWSSession) closeForPolicy(reason string) {
	s.shutdown(websocket.ClosePolicyViolation, reason)
}

// Stream identity belongs to the WebSocket envelope. For the legacy wrapped
// input, the top-level field takes precedence over response.stream_id.
func parseResponsesWSEnvelope(message []byte) (responsesWSCreateEvent, string, error) {
	var event responsesWSCreateEvent
	if err := common.Unmarshal(message, &event); err != nil {
		return event, "", fmt.Errorf("invalid websocket event json: %w", err)
	}
	streamRaw := event.StreamID
	if len(streamRaw) == 0 && len(event.Request) > 0 {
		var wrapped struct {
			StreamID common.RawMessage `json:"stream_id"`
		}
		if err := common.Unmarshal(event.Request, &wrapped); err == nil {
			streamRaw = wrapped.StreamID
		}
	}
	var streamID string
	if len(streamRaw) > 0 {
		if err := common.Unmarshal(streamRaw, &streamID); err != nil || len(streamID) < 1 || len(streamID) > 256 {
			return event, "", errors.New("stream_id must contain 1-256 ASCII letters, digits, underscores, hyphens, or periods")
		}
		for _, char := range streamID {
			if !(char >= 'a' && char <= 'z' || char >= 'A' && char <= 'Z' || char >= '0' && char <= '9' || char == '_' || char == '-' || char == '.') {
				return event, "", errors.New("stream_id must contain only ASCII letters, digits, underscores, hyphens, or periods")
			}
		}
	}
	if strings.TrimSpace(event.Type) == "" {
		return event, streamID, errors.New("websocket event type is required")
	}
	return event, streamID, nil
}

func newResponsesWSInvalidRequestError(err error) *types.NewAPIError {
	return types.NewErrorWithStatusCode(err, types.ErrorCodeInvalidRequest, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
}

// normalizeResponsesWSCreateEvent builds the HTTP-shaped request body from a
// response.create whose envelope the read loop already parsed and validated.
// The body is the message with the WebSocket members removed, and is decoded
// once as the typed request; the envelope is not parsed again.
func normalizeResponsesWSCreateEvent(message []byte, event responsesWSCreateEvent, streamID string) (responsesWSCreateRequest, error) {
	create := responsesWSCreateRequest{StreamID: streamID, Generate: event.Generate, EventID: event.EventID}
	// Edit the wrapped request on its own so outer fields cannot enter the HTTP body.
	source := message
	if len(event.Request) > 0 {
		source = event.Request
	}
	if !ojson.GetBytesNoCopy(source, "@this").IsObject() {
		return create, errors.New("response.create request must be a JSON object")
	}
	doc := ojson.NewDoc(source)
	if len(event.Request) > 0 {
		if generate := doc.Get("generate"); len(create.Generate) == 0 && generate.Exists() {
			create.Generate = common.RawMessage(generate.Raw)
		}
	} else {
		for _, key := range []string{"type", "event_id", "background", "stream", "stream_options"} {
			if err := relaycommon.DeleteJSONMember(doc, key); err != nil {
				return create, err
			}
		}
	}
	for _, key := range []string{"generate", "stream_id"} {
		if err := relaycommon.DeleteJSONMember(doc, key); err != nil {
			return create, err
		}
	}
	payload := doc.Bytes()
	if err := common.Unmarshal(payload, &create.Request); err != nil {
		return create, err
	}
	if helper.ExceedsMaxTokensLimit(create.Request.MaxOutputTokens) {
		return create, errors.New("max_output_tokens is invalid")
	}
	create.Request.Stream = nil
	create.Request.StreamOptions = nil
	create.Body = payload
	return create, nil
}

func buildResponsesWSCreateEvent(jsonData []byte, generate common.RawMessage, streamID string) ([]byte, error) {
	if !ojson.ValidBytes(jsonData) || !ojson.GetBytesNoCopy(jsonData, "@this").IsObject() {
		return nil, errors.New("response.create body must be a JSON object")
	}
	event := ojson.NewDoc(jsonData)
	// The normalized body never carries stream_id; a channel parameter
	// override may inject one, and it must not shadow the envelope's value.
	keys := []string{"type", "stream_id", "event_id", "background", "stream", "stream_options"}
	if len(generate) > 0 {
		keys = append(keys, "generate")
	}
	for _, key := range keys {
		if err := relaycommon.DeleteJSONMember(event, key); err != nil {
			return nil, err
		}
	}
	if err := event.Set("type", responsesWSEventTypeResponseCreate); err != nil {
		return nil, err
	}
	if streamID != "" {
		if err := event.Set("stream_id", streamID); err != nil {
			return nil, err
		}
	}
	if len(generate) > 0 {
		if err := event.SetRawBytes("generate", generate); err != nil {
			return nil, err
		}
	}
	return event.Bytes(), nil
}

func buildResponsesWSErrorPayload(eventID, streamID string, apiErr *types.NewAPIError, upstreamURLs ...string) ([]byte, error) {
	if apiErr == nil {
		return nil, errors.New("api error is nil")
	}
	status := apiErr.StatusCode
	if upstreamStatus, ok := apiErr.GetUpstreamStatusCode(); ok {
		status = upstreamStatus
	}
	if status == 0 {
		status = http.StatusInternalServerError
	}
	openaiErr := apiErr.ToOpenAIError(upstreamURLs...)
	return common.Marshal(&responsesWSErrorEvent{
		Type:     "error",
		Status:   status,
		EventID:  eventID,
		StreamID: streamID,
		Error:    &openaiErr,
	})
}

// checkResponsesWSModelAccess applies the token model limit with the same name
// matching as the HTTP distributor, including pinned requests.
func checkResponsesWSModelAccess(c *gin.Context, modelName string) *types.NewAPIError {
	if !common.GetContextKeyBool(c, appconstant.ContextKeyTokenModelLimitEnabled) {
		return nil
	}
	raw, ok := common.GetContextKey(c, appconstant.ContextKeyTokenModelLimit)
	if !ok {
		return types.NewErrorWithStatusCode(errors.New("token has no model access"), types.ErrorCodeAccessDenied, http.StatusForbidden, types.ErrOptionWithSkipRetry())
	}
	tokenModelLimit, ok := raw.(map[string]bool)
	if !ok {
		tokenModelLimit = map[string]bool{}
	}
	if !middleware.TokenModelLimitAllows(tokenModelLimit, modelName, common.GetContextKeyString(c, appconstant.ContextKeyCatalogModel)) {
		return types.NewErrorWithStatusCode(fmt.Errorf("token is not allowed to use model %s", modelName), types.ErrorCodeAccessDenied, http.StatusForbidden, types.ErrOptionWithSkipRetry())
	}
	return nil
}

// selectResponsesWSChannel narrows the shared HTTP selection to channels that
// speak the Responses WebSocket protocol and renders its outcome as a
// non-retryable NewAPIError.
func selectResponsesWSChannel(c *gin.Context, modelName string, retryParam *service.RetryParam) (*appmodel.Channel, *types.NewAPIError) {
	constraints := service.GetChannelConstraints(c)
	if !slices.ContainsFunc(constraints.Filters, func(filter appdto.ChannelFilter) bool {
		return filter.Kind == appdto.FilterResponsesWebSocket
	}) {
		constraints.AddFilter(appdto.ChannelFilter{Kind: appdto.FilterResponsesWebSocket})
	}
	channel, _, selectErr := service.SelectChannelForRequest(c, modelName, retryParam)
	if selectErr != nil {
		message := selectErr.Message
		if selectErr.MessageID != "" {
			message = i18n.T(c, selectErr.MessageID, selectErr.Params)
		}
		code := selectErr.Code
		if code == "" {
			code = types.ErrorCodeGetChannelFailed
		}
		return nil, types.NewErrorWithStatusCode(errors.New(message), code, selectErr.StatusCode, types.ErrOptionWithSkipRetry())
	}
	if err := middleware.SetupContextForSelectedChannel(c, channel, modelName); err != nil {
		return nil, err
	}
	return channel, nil
}
