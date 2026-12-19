package controller

import (
	"bytes"
	"errors"
	"io"
	"mime"
	"net/http"
	"regexp"
	"strconv"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

// A single allowlisted JSON string property also rejects duplicate keys and
// decoder aliases. JSON string unescaping still uses the common codec.
var cnbRegisterObject = regexp.MustCompile(`(?s)^\s*\{\s*"uri"\s*:\s*("(?:[^"\\]|\\.)*")\s*\}\s*$`)

func cnbRegisterError(c *gin.Context, status int) {
	c.AbortWithStatusJSON(status, gin.H{"ok": false})
}

func RegisterCNBOrganization(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	c.Header("Pragma", "no-cache")
	c.Header("Referrer-Policy", "no-referrer")
	c.Header("X-Content-Type-Options", "nosniff")
	allowed, err := service.CNBRegistrationRateLimit(c.Request.Context(), "ip:"+c.ClientIP(), 60)
	if err != nil {
		cnbRegisterError(c, http.StatusServiceUnavailable)
		return
	}
	if !allowed {
		c.Header("Retry-After", "60")
		cnbRegisterError(c, http.StatusTooManyRequests)
		return
	}
	headers := c.Request.Header.Values("X-Reg-Token")
	if len(headers) != 1 || !model.ValidCNBRegistrationToken(headers[0]) {
		cnbRegisterError(c, http.StatusUnauthorized)
		return
	}
	token := headers[0]
	allowed, err = service.CNBRegistrationRateLimit(c.Request.Context(), "token:"+token, 30)
	if err != nil {
		cnbRegisterError(c, http.StatusServiceUnavailable)
		return
	}
	if !allowed {
		c.Header("Retry-After", strconv.Itoa(60))
		cnbRegisterError(c, http.StatusTooManyRequests)
		return
	}
	mediaType, _, err := mime.ParseMediaType(c.GetHeader("Content-Type"))
	if err != nil || mediaType != "application/json" || c.Request.URL.RawQuery != "" || c.Request.ContentLength > 4<<10 {
		cnbRegisterError(c, http.StatusBadRequest)
		return
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 4<<10)
	raw, err := io.ReadAll(c.Request.Body)
	defer clear(raw)
	if err != nil {
		var limit *http.MaxBytesError
		if errors.As(err, &limit) {
			cnbRegisterError(c, http.StatusRequestEntityTooLarge)
			return
		}
		cnbRegisterError(c, http.StatusBadRequest)
		return
	}
	match := cnbRegisterObject.FindSubmatch(raw)
	var endpoint string
	if len(match) != 2 || common.Unmarshal(match[1], &endpoint) != nil || !model.ValidCNBWorkspaceEndpoint(endpoint) || !bytes.Contains(raw, []byte(`"uri"`)) {
		cnbRegisterError(c, http.StatusBadRequest)
		return
	}
	candidates, err := model.CNBTokenCandidates(c.Request.Context(), token)
	if err != nil {
		cnbRegisterError(c, http.StatusServiceUnavailable)
		return
	}
	if len(candidates) != 1 {
		cnbRegisterError(c, http.StatusUnauthorized)
		return
	}
	audit := cnbAuditDraft(c, "register", false)
	updated, receipt, err := model.MutateAccountCNB(c.Request.Context(), candidates[0].Id, "", token, endpoint, nil, audit)
	if err != nil {
		if errors.Is(err, model.ErrAccountCNBTokenInvalid) {
			cnbRegisterError(c, http.StatusUnauthorized)
			return
		}
		cnbRegisterError(c, http.StatusConflict)
		return
	}
	common.SetContextKey(c, constant.ContextKeyAuditLogged, true)
	service.ProbeCNBWorkspaceAsync(updated.Id, receipt.Endpoint, receipt.Revision)
	c.JSON(http.StatusOK, receipt)
}
