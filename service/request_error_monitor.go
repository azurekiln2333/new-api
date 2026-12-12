package service

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
)

const requestErrorMonitorCorrelationKey = "request_error_monitor_correlation"
const requestErrorMonitorCleanupType = "request_error_monitor_cleanup"

// CaptureRequestErrorMonitor captures compact evidence at RecordRelayErrorLog's
// eligibility boundary, independently of whether the diagnostic log is retained.
// It never changes the original error, retry/accounting policy or log outcome.
// It must run synchronously on the request goroutine, before Gin is recycled.
func CaptureRequestErrorMonitor(c *gin.Context, channelID int, apiErr *types.NewAPIError, info *relaycommon.RelayInfo) error {
	if c == nil || common.IsSiteReview(c) || !constant.ErrorLogEnabled || !types.IsRecordErrorLog(apiErr) {
		return nil
	}
	correlation := c.GetString(requestErrorMonitorCorrelationKey)
	if correlation == "" {
		correlation = c.GetString(common.RequestIdKey)
		if info != nil && model.ValidRequestErrorMonitorRequestID(info.RequestId) {
			correlation = info.RequestId
		}
		if !model.ValidRequestErrorMonitorRequestID(correlation) {
			var nonce [16]byte
			if _, err := rand.Read(nonce[:]); err != nil {
				return errors.New("request error monitor correlation unavailable")
			}
			correlation = "mon-" + hex.EncodeToString(nonce[:])
		}
		// Freeze BEFORE the SQL call, including failed/uncertain commits. Even
		// if RelayInfo gains a request ID later, replay keeps this identity.
		c.Set(requestErrorMonitorCorrelationKey, correlation)
	}
	requestID := correlation
	ctx := context.Background()
	if c.Request != nil {
		ctx = c.Request.Context()
	}
	// Bound catalog verification and the compact write together.
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	attempt, retry := 0, 0
	if value, exists := c.Get(requestPolicyContextKey); exists {
		if policy, ok := value.(*RequestPolicyState); ok {
			attempt = policy.Attempts
		}
	}
	phase, protocol, modelName := "ingress", "unknown", ""
	if channelID > 0 {
		phase = "attempt"
	}
	if info != nil {
		retry = info.RetryIndex
		protocol = string(info.RelayFormat)
		if info.IsStream && channelID > 0 {
			phase = "stream"
		}
		if info.RelayFormat == types.RelayFormatTask || info.RelayFormat == types.RelayFormatMjProxy {
			phase = "task"
		}
		modelName = info.OriginModelName
	}
	if modelName == "" {
		modelName = c.GetString("original_model")
	}
	// Parsed ingress names are user-controlled. Only retain an exact saved
	// catalog member from the attempted channel, never a rejected body value.
	if channelID <= 0 || !model.ValidRequestErrorMonitorModel(modelName) {
		modelName = ""
	} else if common.MemoryCacheEnabled {
		channel, err := model.CacheGetChannel(channelID)
		if err != nil || channel == nil || !slices.Contains(channel.GetModels(), modelName) {
			modelName = ""
		}
	} else if model.DB != nil {
		// Select only the saved catalog, with the capture deadline. Do not load
		// credentials or allocation hooks just to validate a display dimension.
		var catalog struct{ Models string }
		err := model.DB.WithContext(ctx).Model(&model.Channel{}).Select("models").Where("id = ?", channelID).Scan(&catalog).Error
		if err != nil || !slices.Contains(strings.Split(catalog.Models, ","), modelName) {
			modelName = ""
		}
	} else {
		modelName = ""
	}
	category, code := "unknown", "unknown"
	// Only the gateway-owned error type may contribute detailed code labels.
	// A provider-controlled matching string cannot impersonate a local cause.
	if apiErr.GetErrorType() == types.ErrorTypeNewAPIError {
		switch apiErr.GetErrorCode() {
		case types.ErrorCodeInsufficientUserQuota, types.ErrorCodePreConsumeTokenQuotaFailed:
			category = "quota"
		case types.ErrorCodeChannelCapacitySaturated, types.ErrorCodeChannelCapacityUnavailable, types.ErrorCodeChannelCapacityQueueFull, types.ErrorCodeChannelCapacityWaitTimeout:
			category = "capacity"
		case types.ErrorCodeUpstreamFirstByteTimeout, types.ErrorCodeChannelResponseTimeExceeded:
			category = "timeout"
		case types.ErrorCodeDoRequestFailed:
			category = "transport"
		case types.ErrorCodeChannelInvalidKey:
			category = "authentication"
		case types.ErrorCodeAccessDenied:
			category = "permission"
		case types.ErrorCodeModelNotFound, types.ErrorCodeChannelKeyScopeUnsatisfied:
			category = "model_unavailable"
		case types.ErrorCodeInvalidRequest, types.ErrorCodeBadRequestBody, types.ErrorCodeReadRequestBodyFailed, types.ErrorCodeConvertRequestFailed, types.ErrorCodeSensitiveWordsDetected, types.ErrorCodeRequestRejected, types.ErrorCodeResponseRejected, types.ErrorCodePromptBlocked:
			category = "invalid_request"
		case types.ErrorCodeReadResponseBodyFailed, types.ErrorCodeBadResponseStatusCode, types.ErrorCodeBadResponse, types.ErrorCodeBadResponseBody, types.ErrorCodeEmptyResponse, types.ErrorCodeAwsInvokeError:
			category = "upstream"
		case types.ErrorCodeCountTokenFailed, types.ErrorCodeModelPriceError, types.ErrorCodeInvalidApiType, types.ErrorCodeJsonMarshalFailed, types.ErrorCodeGetChannelFailed, types.ErrorCodeGenRelayInfoFailed, types.ErrorCodeRequestPluginFailed, types.ErrorCodeQueryDataError, types.ErrorCodeUpdateDataError, types.ErrorCodeChannelNoAvailableKey, types.ErrorCodeChannelParamOverrideInvalid, types.ErrorCodeChannelHeaderOverrideInvalid, types.ErrorCodeChannelModelMappedError, types.ErrorCodeChannelAwsClientError:
			category = "internal"
		}
		if category != "unknown" {
			code = string(apiErr.GetErrorCode())
		}
	}
	if category == "unknown" || category == "upstream" {
		switch StructuredUpstreamRejection(apiErr) {
		case UpstreamRejectionQuota:
			category, code = "quota", "quota"
		case UpstreamRejectionConcurrency:
			category, code = "capacity", "capacity"
		case UpstreamRejectionRateLimit:
			category, code = "rate_limit", "rate_limit"
		}
	}
	if category == "unknown" {
		switch apiErr.StatusCode {
		case http.StatusPaymentRequired:
			category = "quota"
		case http.StatusUnauthorized:
			category = "authentication"
		case http.StatusForbidden:
			category = "permission"
		case http.StatusTooManyRequests:
			category = "rate_limit"
		case http.StatusRequestTimeout, http.StatusGatewayTimeout:
			category = "timeout"
		case http.StatusBadRequest, http.StatusUnprocessableEntity:
			category = "invalid_request"
		default:
			if apiErr.StatusCode >= 500 && apiErr.StatusCode <= 599 {
				category = "upstream"
			}
		}
		code = category
	}
	// No goroutine, raw SQL error logging or fire-and-forget durability claim.
	_, err := model.RecordRequestErrorMonitor(ctx, model.DB, model.RequestErrorMonitorInput{
		Correlation: correlation, RequestID: requestID, ChannelID: channelID, ModelName: modelName,
		RetryIndex: retry, AttemptSequence: attempt, Phase: phase, Protocol: protocol,
		Category: category, Code: code, StatusCode: apiErr.StatusCode,
	})
	if err != nil {
		return errors.New("request error monitor capture failed")
	}
	return nil
}

// Expiry runs even when capture is disabled, through the existing master-only
// leased scheduler. It touches neither diagnostic logs nor R24 numeric facts.
type requestErrorMonitorCleanupHandler struct{}

func (requestErrorMonitorCleanupHandler) Type() string            { return requestErrorMonitorCleanupType }
func (requestErrorMonitorCleanupHandler) Enabled() bool           { return common.IsMasterNode }
func (requestErrorMonitorCleanupHandler) Interval() time.Duration { return time.Hour }
func (requestErrorMonitorCleanupHandler) NewPayload() any         { return nil }
func (requestErrorMonitorCleanupHandler) Run(ctx context.Context, task *model.SystemTask, runnerID string) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	complete := false
	// At most the full compact-store capacity plus one empty confirmation
	// batch. Concurrent capture cannot turn this task into an unbounded loop.
	for range model.RequestErrorMonitorCapacity/500 + 1 {
		deleted, err := model.ExpireRequestErrorMonitor(ctx, model.DB, 500)
		if err != nil {
			failSystemTask(task, runnerID, errors.New("request error monitor cleanup failed"))
			return
		}
		if deleted < 500 {
			complete = true
			break
		}
	}
	if !complete || ctx.Err() != nil {
		failSystemTask(task, runnerID, errors.New("request error monitor cleanup failed"))
		return
	}
	if err := model.FinishSystemTask(task.TaskID, runnerID, model.SystemTaskStatusSucceeded, nil, ""); err != nil {
		logSystemTaskLockError(ctx, task, err)
	}
}

func init() {
	RegisterSystemTaskHandler(requestErrorMonitorCleanupHandler{})
}
