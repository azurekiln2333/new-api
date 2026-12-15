package controller

import (
	"bytes"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/netip"
	"strconv"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

// Relay metadata is optional, never an alternative credential or selector.
func cnbRelayReceipt(headers http.Header) (model.CNBRelayReceipt, error) {
	version := headers.Values("X-Cnb2api-Registration-Relay")
	source := headers.Values("X-Cnb2api-Relay-Source")
	revision := headers.Values("X-Cnb2api-Relay-Revision")
	if len(version)+len(source)+len(revision) == 0 {
		return model.CNBRelayReceipt{}, nil
	}
	if len(version) != 1 || version[0] != "1" || len(source) != 1 || len(source[0]) != 36 || len(revision) != 1 || len(revision[0]) > 16 {
		return model.CNBRelayReceipt{}, model.ErrAccountInvalid
	}
	id, err := uuid.Parse(source[0])
	if err != nil {
		return model.CNBRelayReceipt{}, model.ErrAccountInvalid
	}
	n, err := strconv.ParseUint(revision[0], 10, 53)
	if err != nil || n == 0 || strconv.FormatUint(n, 10) != revision[0] {
		return model.CNBRelayReceipt{}, model.ErrAccountInvalid
	}
	return model.CNBRelayReceipt{Source: id.String(), Revision: int64(n)}, nil
}

func rejectCNBRegistration(c *gin.Context, status int) {
	ip, _ := netip.ParseAddr(c.ClientIP())
	logger.LogWarn(c.Request.Context(), common.LogText("CNB registration rejected (ip=%s, status=%d)", ip.Unmap(), status))
	c.AbortWithStatusJSON(status, gin.H{"ok": false})
}

// The workspace sender requires top-level ok, not a dashboard success envelope.
func RegisterCNBWorkspace(registrar *service.CNBRegistrar) gin.HandlerFunc {
	return func(c *gin.Context) {
		req := c.Request
		tokens := req.Header.Values("X-Reg-Token")
		req.Header.Del("X-Reg-Token")
		grant, retry, err := registrar.Authenticate(req.Context(), c.ClientIP(), tokens)
		if retry > 0 {
			c.Header("Retry-After", strconv.Itoa(retry))
			rejectCNBRegistration(c, http.StatusTooManyRequests)
			return
		}
		if err != nil {
			if errors.Is(err, model.ErrAccountConflict) {
				rejectCNBRegistration(c, http.StatusForbidden)
			} else {
				rejectCNBRegistration(c, http.StatusServiceUnavailable)
			}
			return
		}
		const maxBody = 4096
		if req.ContentLength > maxBody {
			rejectCNBRegistration(c, http.StatusRequestEntityTooLarge)
			return
		}
		receipt, err := cnbRelayReceipt(req.Header)
		mediaType, params, mediaErr := mime.ParseMediaType(req.Header.Get("Content-Type"))
		if err != nil || mediaErr != nil || mediaType != "application/json" || len(req.Header.Values("Content-Type")) != 1 ||
			len(req.Header.Values("Content-Encoding")) != 0 || req.Body == nil || req.URL.RawQuery != "" ||
			(params["charset"] != "" && params["charset"] != "utf-8" && params["charset"] != "UTF-8") {
			rejectCNBRegistration(c, http.StatusBadRequest)
			return
		}
		body, err := io.ReadAll(http.MaxBytesReader(c.Writer, req.Body, maxBody))
		defer clear(body)
		if err != nil {
			var oversized *http.MaxBytesError
			if errors.As(err, &oversized) {
				rejectCNBRegistration(c, http.StatusRequestEntityTooLarge)
			} else {
				rejectCNBRegistration(c, http.StatusBadRequest)
			}
			return
		}
		// Neither the sole key nor a CNB origin can contain a comma. Reject
		// member separators before map decoding can collapse duplicate keys,
		// including a second spelling of uri using JSON escapes.
		var payload map[string]string
		if bytes.IndexByte(body, ',') >= 0 || common.DecodeJsonBody(bytes.NewReader(body), &payload) != nil || len(payload) != 1 || payload["uri"] == "" {
			rejectCNBRegistration(c, http.StatusBadRequest)
			return
		}
		result, err := registrar.Register(req.Context(), grant, payload["uri"], receipt)
		switch {
		case errors.Is(err, model.ErrAccountInvalid):
			rejectCNBRegistration(c, http.StatusBadRequest)
		case errors.Is(err, model.ErrAccountConflict):
			rejectCNBRegistration(c, http.StatusForbidden)
		case err != nil:
			rejectCNBRegistration(c, http.StatusServiceUnavailable)
		default:
			c.JSON(http.StatusOK, gin.H{
				"ok": true, "account_id": result.AccountID, "org": result.Org,
				"endpoint": result.Endpoint, "registered_at": result.RegisteredAt,
				"revision": strconv.FormatInt(result.Revision, 10),
			})
		}
	}
}
