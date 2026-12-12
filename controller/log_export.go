package controller

import (
	"io"
	"net/http"
	"strconv"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
)

// GetLogRequestRaw streams an authorized, byte-exact request body.
func GetLogRequestRaw(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if c.GetInt("role") < common.RoleAdminUser {
		c.Status(http.StatusForbidden)
		return
	}
	detail, err := model.ResolveLogRequestScope(c.Request.Context(), c.Param("ref"))
	if err != nil || !requestContentScopeAllowed(c, detail) {
		c.Status(http.StatusNotFound)
		return
	}
	reader, size, digest, err := model.OpenLogRequestRaw(c.Request.Context(), c.Param("ref"))
	if err != nil {
		c.Status(http.StatusNotFound)
		return
	}
	defer reader.Close()
	c.Header("Content-Type", "application/octet-stream")
	c.Header("Content-Length", strconv.FormatInt(size, 10))
	c.Header("X-Content-SHA256", digest)
	c.Status(http.StatusOK)
	if _, err := io.Copy(c.Writer, reader); err != nil {
		return
	}
}

func requestContentScopeAllowed(c *gin.Context, detail *model.LogRequestDetail) bool {
	if detail == nil || detail.UserID <= 0 || detail.TokenID < 0 {
		return false
	}
	filter, ok := requestContentLogFilter(c)
	if !ok {
		return false
	}
	switch filter.UserScope {
	case model.LogUserScopeSelf:
		return detail.UserID == c.GetInt("id")
	case model.LogUserScopeOthers:
		return detail.UserID != c.GetInt("id")
	case model.LogUserScopeAll:
		return true
	}
	return false
}

func requestContentLogFilter(c *gin.Context) (model.LogFilter, bool) {
	if c.GetInt("role") < common.RoleAdminUser || c.GetInt("id") <= 0 {
		return model.LogFilter{}, false
	}
	query := c.Request.URL.Query()
	for _, key := range []string{"user_id", "token_id", "scope_user_id"} {
		if _, supplied := query[key]; supplied {
			return model.LogFilter{}, false
		}
	}
	filter, err := logFilterFromQuery(c, true)
	return filter, err == nil
}

func GetLogRequestByID(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	filter, ok := requestContentLogFilter(c)
	if !ok {
		c.Status(http.StatusNotFound)
		return
	}
	scope, err := model.ResolveLogRequestIDScope(c.Request.Context(), c.Param("request_id"), filter.UserScope, c.GetInt("id"))
	if err != nil {
		c.Status(http.StatusNotFound)
		return
	}
	detail, err := model.GetLogRequestDetail(c.Request.Context(), scope.Ref)
	if err != nil {
		c.Status(http.StatusNotFound)
		return
	}
	common.ApiSuccess(c, detail)
}

func GetLogRequestSession(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	scope, found, err := model.GetRequestSessionScope(c.Request.Context(), c.Param("session_id"))
	if err != nil || !found || !requestContentScopeAllowed(c, &model.LogRequestDetail{UserID: scope.UserID, TokenID: scope.TokenID}) {
		c.Status(http.StatusNotFound)
		return
	}
	opts := model.SessionReadOptions{UserID: scope.UserID, TokenID: scope.TokenID, Direction: c.DefaultQuery("direction", "back"), Limit: 50}
	if opts.Direction != "back" && opts.Direction != "forward" {
		c.Status(http.StatusBadRequest)
		return
	}
	if value := c.Query("limit"); value != "" {
		opts.Limit, err = strconv.Atoi(value)
		if err != nil || opts.Limit < 1 || opts.Limit > 100 {
			c.Status(http.StatusBadRequest)
			return
		}
	}
	if value := c.Query("context"); value != "" {
		opts.ContextTurns, err = strconv.Atoi(value)
		if err != nil || opts.ContextTurns < 0 || opts.ContextTurns > 50 || (opts.ContextTurns > 0 && opts.Direction != "forward") {
			c.Status(http.StatusBadRequest)
			return
		}
	}
	if cursor := c.Query("cursor"); cursor != "" {
		seq, _, err := model.DecodeRequestSessionCursor(cursor, scope.SessionID)
		if err != nil {
			c.Status(http.StatusBadRequest)
			return
		}
		if opts.Direction == "forward" {
			opts.AfterTurnSeq = seq
		} else {
			opts.BeforeTurnSeq = seq
		}
	}
	window, err := model.ReadRequestSession(c.Request.Context(), scope.SessionID, opts)
	if err != nil {
		c.Status(http.StatusNotFound)
		return
	}
	common.ApiSuccess(c, window)
}

func GetLogRequestSessionTurn(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	scope, found, err := model.GetRequestSessionScope(c.Request.Context(), c.Param("session_id"))
	if err != nil || !found || !requestContentScopeAllowed(c, &model.LogRequestDetail{UserID: scope.UserID, TokenID: scope.TokenID}) {
		c.Status(http.StatusNotFound)
		return
	}
	turn, err := strconv.Atoi(c.Param("turn"))
	if err != nil || turn < 1 {
		c.Status(http.StatusNotFound)
		return
	}
	detail, err := model.GetRequestSessionTurn(c.Request.Context(), scope.SessionID, turn, scope.UserID, scope.TokenID)
	if err != nil {
		c.Status(http.StatusNotFound)
		return
	}
	common.ApiSuccess(c, detail)
}
