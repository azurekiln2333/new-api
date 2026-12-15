package controller

import (
	"context"
	"errors"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"

	"github.com/gin-gonic/gin"
)

// The missing authentication events of B2. Each writer records only values that
// are already safe to store: the submitted credential, verification code, flow
// token and cookie never reach the audit row, and the actor role of an
// unauthenticated attempt stays unknown so the row is root-visible only.

// recordSecurityAuditAuthFailure writes one failed authentication attempt. The
// request id links the row to the existing raw request log entries of the same
// attempt without copying any of their content.
func recordSecurityAuditAuthFailure(c *gin.Context, action, method, username string, userID int, reason string, status int) {
	if c == nil || action == "" {
		return
	}
	ctx := context.Background()
	requestID, userAgent := "", ""
	if c.Request != nil {
		ctx = c.Request.Context()
		requestID = c.GetString(common.RequestIdKey)
		userAgent = c.Request.UserAgent()
	}
	if err := model.WriteSecurityAuditAuthFailure(ctx, model.SecurityAuditAuthFailureInput{
		Action: action, Method: method, Username: username, UserID: userID,
		IP: c.ClientIP(), UserAgent: userAgent, RequestID: requestID, Reason: reason, Status: status,
	}); err != nil {
		common.SysError(common.LogText("failed to write security audit authentication failure: %v", err))
	}
}

// recordSecurityAuditSessionEvent writes a logout or session revocation made by
// the account owner. Only the acting account is recorded; the revoked session id
// and its refresh token are credentials and stay out of the audit store.
func recordSecurityAuditSessionEvent(c *gin.Context, userID int, username string, action string, count int, reason string, selfSession bool) {
	recordSecurityAuditSessionEventAs(c, userID, username, c.GetInt("role"), action, count, reason, selfSession)
}

// recordSecurityAuditSessionEventAs records a session lifecycle event with an
// actor role that the caller already resolved. The public logout route has no
// authenticated identity, so it takes the role from the account that owned the
// session the revocation actually performed instead of from the request.
func recordSecurityAuditSessionEventAs(c *gin.Context, userID int, username string, actorRole int, action string, count int, reason string, selfSession bool) {
	if c == nil || action == "" || userID <= 0 {
		return
	}
	ctx := context.Background()
	requestID, userAgent := "", ""
	if c.Request != nil {
		ctx = c.Request.Context()
		requestID = c.GetString(common.RequestIdKey)
		userAgent = c.Request.UserAgent()
	}
	if username == "" {
		username, _ = model.GetUsernameById(userID, false)
	}
	if err := model.WriteSecurityAuditSessionEvent(ctx, model.SecurityAuditSessionEventInput{
		Action: action, UserID: userID, Username: username, ActorRole: actorRole,
		IP: c.ClientIP(), UserAgent: userAgent, RequestID: requestID,
		Count: count, Reason: reason, SelfSession: selfSession,
	}); err != nil {
		common.SysError(common.LogText("failed to write security audit session event: %v", err))
	}
}

// securityAuditLoginFailureReason maps the login error to a stable, non-secret
// reason that never reveals whether the account exists.
func securityAuditLoginFailureReason(unknownAccount bool) string {
	if unknownAccount {
		return "invalid_credentials"
	}
	return "invalid_credentials"
}

// securityAuditVerificationFailureReason maps a rejected login verification to a
// stable reason. The error text is never stored: it can describe internal state.
func securityAuditVerificationFailureReason(err error) string {
	switch {
	case errors.Is(err, service.ErrVerificationLocked):
		return "locked"
	case errors.Is(err, service.ErrVerificationFailed):
		return "invalid_code"
	case errors.Is(err, model.ErrAuthFlowExpired):
		return "flow_expired"
	case errors.Is(err, model.ErrAuthFlowInvalid):
		return "flow_invalid"
	default:
		return "verification_rejected"
	}
}

// securityAuditAuthActionForRoute names the failure action of one login route.
func securityAuditAuthActionForRoute(route string) string {
	switch {
	case strings.HasSuffix(route, "/login/2fa"), strings.HasSuffix(route, "/login/verify"):
		return "auth.mfa.failure"
	case strings.Contains(route, "passkey"):
		return "auth.passkey.failure"
	default:
		return "auth.login.failure"
	}
}
