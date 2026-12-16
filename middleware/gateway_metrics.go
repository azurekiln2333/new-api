package middleware

import (
	"maps"
	"net/http"
	"sync"

	"github.com/QuantumNous/new-api/common"
	"github.com/gin-gonic/gin"
)

type gatewayRejectionStore struct {
	mu     sync.Mutex
	counts map[string]uint64
}

var gatewayRejections = gatewayRejectionStore{
	counts: make(map[string]uint64),
}

func recordGatewayRejection(c *gin.Context, reason string) {
	c.Set("gateway_rejection_counted", true)
	gatewayRejections.mu.Lock()
	gatewayRejections.counts[reason]++
	gatewayRejections.mu.Unlock()
}

func GetGatewayRejections() map[string]uint64 {
	gatewayRejections.mu.Lock()
	defer gatewayRejections.mu.Unlock()
	return maps.Clone(gatewayRejections.counts)
}

func unrecordedRelayError(c *gin.Context, status int) bool {
	return status >= http.StatusBadRequest && !c.GetBool("gateway_rejection_counted") &&
		!c.GetBool("request_error_log_written") && !c.GetBool("request_error_log_excluded")
}

// recordUnreadGatewayRejectionIfNeeded counts a gateway rejection that aborted
// before any channel selection or request body read, avoiding empty error logs.
func recordUnreadGatewayRejectionIfNeeded(c *gin.Context) bool {
	status := c.Writer.Status()
	if !unrecordedRelayError(c, status) || c.GetInt("channel_id") != 0 || common.RequestBodyReadAttempted(c) {
		return false
	}
	reason := "gateway_other"
	switch status {
	case http.StatusTooManyRequests:
		reason = "rate_limit"
	case http.StatusForbidden, http.StatusUnauthorized:
		reason = "access_denied"
	case http.StatusBadRequest, http.StatusRequestEntityTooLarge:
		reason = "invalid_request"
	}
	recordGatewayRejection(c, reason)
	return true
}
