package controller

import (
	"errors"
	"mime"
	"net/http"
	"strings"
	"sync"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

var defaultAccountOAuth = sync.OnceValue(func() *AccountOAuthHandler {
	return NewAccountOAuthHandler(service.NewAccountOAuthEngine(nil))
})

// AccountOAuthHandler composes the engine without changing shared HTTP clients,
// dashboard OAuth providers, or existing account-management handlers.
type AccountOAuthHandler struct{ engine *service.AccountOAuthEngine }

func NewAccountOAuthHandler(engine *service.AccountOAuthEngine) *AccountOAuthHandler {
	return &AccountOAuthHandler{engine: engine}
}

// AccountOAuthRequestBoundary belongs before RootAuth on only the enrollment
// subgroup. Reject query transport without leaving a code/state in access logs,
// including when the request is subsequently unauthenticated.
func AccountOAuthRequestBoundary() gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		c.Header("Referrer-Policy", "no-referrer")
		if c.Request.URL.RawQuery != "" {
			c.Request.URL.RawQuery = ""
			writeAccountOAuthError(c, service.ErrAccountOAuthInput)
			c.Abort()
			return
		}
		c.Next()
	}
}

func StartAccountOAuth(c *gin.Context)    { defaultAccountOAuth().Start(c) }
func PollAccountOAuth(c *gin.Context)     { defaultAccountOAuth().Poll(c) }
func CompleteAccountOAuth(c *gin.Context) { defaultAccountOAuth().Complete(c) }

func (handler *AccountOAuthHandler) Start(c *gin.Context) {
	identity, ok := accountOAuthSession(c)
	if !ok {
		return
	}
	var input service.AccountOAuthStartInput
	if !accountOAuthBody(c, &input, []string{"provider", "method", "name", "notes"}) {
		return
	}
	if err := handler.engine.Preflight(input); err != nil {
		writeAccountOAuthError(c, err)
		return
	}
	authorization := middleware.RequireSecurityProof(c, service.AccountOAuthCreateOperation())
	if authorization == nil {
		return
	}
	result, err := handler.engine.Start(c.Request.Context(), identity, authorization, input, accountOAuthAudit(c))
	if err != nil {
		writeAccountOAuthError(c, err)
		return
	}
	common.SetContextKey(c, constant.ContextKeyAuditLogged, true)
	common.ApiSuccess(c, result)
}

func (handler *AccountOAuthHandler) Poll(c *gin.Context) {
	identity, ok := accountOAuthSession(c)
	if !ok {
		return
	}
	var input struct {
		FlowID string `json:"flow_id"`
	}
	if !accountOAuthBody(c, &input, []string{"flow_id"}) {
		return
	}
	result, err := handler.engine.Poll(c.Request.Context(), identity, input.FlowID, accountOAuthAudit(c))
	if err != nil {
		writeAccountOAuthError(c, err)
		return
	}
	common.ApiSuccess(c, result)
}

func (handler *AccountOAuthHandler) Complete(c *gin.Context) {
	identity, ok := accountOAuthSession(c)
	if !ok {
		return
	}
	var input service.AccountOAuthCompleteInput
	if !accountOAuthBody(c, &input, []string{"flow_id", "callback_url", "code", "state"}) {
		return
	}
	result, err := handler.engine.Complete(c.Request.Context(), identity, input, accountOAuthAudit(c))
	if err != nil {
		writeAccountOAuthError(c, err)
		return
	}
	if result.Status == model.AccountOAuthSucceeded {
		common.SetContextKey(c, constant.ContextKeyAuditLogged, true)
	}
	common.ApiSuccess(c, result)
}

// Require explicit dashboard bearer credentials even if a caller accidentally
// registers a handler without RootAuth. Cookies/PATs cannot start or recover it.
func accountOAuthSession(c *gin.Context) (service.AuthIdentity, bool) {
	c.Header("Cache-Control", "no-store")
	c.Header("Referrer-Policy", "no-referrer")
	parts := strings.Fields(c.GetHeader("Authorization"))
	if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") {
		common.ApiErrorStatus(c, http.StatusUnauthorized, common.NewMessage("Unauthorized, invalid access token"), gin.H{"code": "AUTH_UNAUTHORIZED"})
		return service.AuthIdentity{}, false
	}
	identity, internal, err := service.ParseDashboardAccessToken(parts[1])
	if !internal || err != nil {
		common.ApiErrorStatus(c, http.StatusForbidden, common.NewMessage("Unauthorized, insufficient privileges"), gin.H{"code": "ACCOUNT_OAUTH_FORBIDDEN"})
		return service.AuthIdentity{}, false
	}
	if current, exists := middleware.GetSessionAuthIdentity(c); !exists || current != identity {
		writeAccountOAuthError(c, model.ErrAccountOAuthForbidden)
		return service.AuthIdentity{}, false
	}
	if err := model.ValidateAccountOAuthIdentity(c.Request.Context(), identity); err != nil {
		writeAccountOAuthError(c, err)
		return service.AuthIdentity{}, false
	}
	return identity, true
}

// Every enrollment body is bounded and a single JSON object of allowlisted
// strings. Unknown fields must not become silent endpoint/proxy overrides.
func accountOAuthBody(c *gin.Context, target any, allowed []string) bool {
	mediaType, _, err := mime.ParseMediaType(c.GetHeader("Content-Type"))
	if err != nil || mediaType != "application/json" || c.Request.URL.RawQuery != "" {
		writeAccountOAuthError(c, service.ErrAccountOAuthInput)
		return false
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 32<<10)
	var raw common.RawMessage
	if common.DecodeJsonBody(c.Request.Body, &raw) != nil || common.GetJsonType(raw) != "object" {
		writeAccountOAuthError(c, service.ErrAccountOAuthInput)
		return false
	}
	defer clear(raw)
	var fields map[string]common.RawMessage
	if common.Unmarshal(raw, &fields) != nil {
		writeAccountOAuthError(c, service.ErrAccountOAuthInput)
		return false
	}
	for key, value := range fields {
		accepted := false
		for _, candidate := range allowed {
			accepted = accepted || key == candidate
		}
		if !accepted || common.GetJsonType(value) != "string" {
			writeAccountOAuthError(c, service.ErrAccountOAuthInput)
			return false
		}
	}
	if common.Unmarshal(raw, target) != nil {
		writeAccountOAuthError(c, service.ErrAccountOAuthInput)
		return false
	}
	return true
}

func accountOAuthAudit(c *gin.Context) model.AccountOAuthAudit {
	return model.AccountOAuthAudit{RequestID: c.GetString(common.RequestIdKey), IP: c.ClientIP(), UserAgent: c.Request.UserAgent(), Route: c.FullPath()}
}

func writeAccountOAuthError(c *gin.Context, err error) {
	status, code, message := http.StatusInternalServerError, "ACCOUNT_OAUTH_STORAGE_FAILED", "Please try again later."
	switch {
	case errors.Is(err, service.ErrAccountOAuthUnsupported):
		status, code, message = http.StatusBadRequest, "ACCOUNT_OAUTH_UNSUPPORTED", "Invalid parameters"
	case errors.Is(err, service.ErrAccountOAuthInput), errors.Is(err, model.ErrAccountOAuthInvalid):
		status, code, message = http.StatusBadRequest, "ACCOUNT_OAUTH_INVALID", "Invalid parameters"
	case errors.Is(err, model.ErrAccountOAuthExpired):
		status, code, message = http.StatusBadRequest, "ACCOUNT_OAUTH_EXPIRED", "Verification flow expired"
	case errors.Is(err, model.ErrAccountOAuthForbidden):
		status, code, message = http.StatusForbidden, "ACCOUNT_OAUTH_FORBIDDEN", "Unauthorized, insufficient privileges"
	case errors.Is(err, model.ErrAccountOAuthLimit):
		status, code, message = http.StatusTooManyRequests, "ACCOUNT_OAUTH_LIMIT", "Too many requests"
	case errors.Is(err, service.ErrAccountOAuthConfig), errors.Is(err, common.ErrSecretBoxUnconfigured):
		status, code, message = http.StatusBadRequest, "ACCOUNT_OAUTH_CONFIGURATION", "Please try again later."
	case errors.Is(err, service.ErrAccountOAuthProvider):
		status, code, message = http.StatusBadGateway, "ACCOUNT_OAUTH_PROVIDER_FAILED", "Please try again later."
	}
	// Never pass err/cause to Gin, the SQL logger, or the browser: upstream
	// and driver failures can include usable codes and request-bound values.
	common.ApiErrorStatus(c, status, common.NewMessage(message), gin.H{"code": code})
}
