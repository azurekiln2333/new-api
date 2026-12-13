package middleware

import (
	"errors"
	"net/http"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

// RequestLogDiagnostics runs after relay authentication and before any body
// preparation. Unread gateway rejections are counted without creating empty logs.
// It freezes the original prompt fields before plugins or parameter
// overrides rewrite the request, and guarantees one generic error log for a
// final authenticated rejection that no other relay path recorded.
func RequestLogDiagnostics() gin.HandlerFunc {
	return func(c *gin.Context) {
		capturing := (common.LogConsumeEnabled || constant.ErrorLogEnabled) && common.BeginRequestContentCapture(c)
		if capturing {
			defer model.TrackRequestContentWrites(c)()
		}
		c.Next()
		status := c.Writer.Status()
		if !unrecordedRelayError(c, status) {
			return
		}
		if c.GetInt("channel_id") == 0 && !common.RequestBodyReadAttempted(c) {
			countUnreadGatewayRejection(c, status)
			return
		}
		if !capturing || !constant.ErrorLogEnabled {
			return
		}
		err := types.NewErrorWithStatusCode(errors.New(http.StatusText(status)), types.ErrorCodeInvalidRequest, status)
		service.RecordRelayErrorLog(c, c.GetInt("channel_id"), err, nil)
	}
}

func unrecordedRelayError(c *gin.Context, status int) bool {
	return status >= http.StatusBadRequest && !c.GetBool("gateway_rejection_counted") &&
		!c.GetBool("request_error_log_written") && !c.GetBool("request_error_log_excluded")
}

func countUnreadGatewayRejection(c *gin.Context, status int) {
	reason := "gateway_other"
	switch status {
	case http.StatusTooManyRequests:
		reason = "rate_limit"
	case http.StatusForbidden, http.StatusUnauthorized:
		reason = "access_denied"
	case http.StatusBadRequest, http.StatusRequestEntityTooLarge:
		reason = "invalid_request"
	}
	countGatewayRejection(c, reason)
}
