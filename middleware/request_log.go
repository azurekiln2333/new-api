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
		if !capturing {
			// Even with every usage-log switch off, the authenticated request is
			// marked so the first body read copies the original bytes for
			// independent interception evidence.
			common.BeginEvidenceOriginalCapture(c)
		}
		if capturing {
			defer model.TrackRequestContentWrites(c)()
		}
		defer func() {
			if requestID := c.GetString(common.RequestIdKey); requestID != "" {
				common.DropEvidenceOriginal(requestID)
			}
			common.ReleaseEvidenceOriginal(c)
		}()
		c.Next()
		status := c.Writer.Status()
		if !unrecordedRelayError(c, status) {
			return
		}
		if recordUnreadGatewayRejectionIfNeeded(c) {
			return
		}
		if !capturing || !constant.ErrorLogEnabled {
			return
		}
		err := types.NewErrorWithStatusCode(errors.New(http.StatusText(status)), types.ErrorCodeInvalidRequest, status)
		service.RecordRelayErrorLog(c, c.GetInt("channel_id"), err, nil)
	}
}
