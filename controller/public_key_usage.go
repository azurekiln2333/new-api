package controller

import (
	"bytes"
	"context"
	"errors"
	"io"
	"mime"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

// LookupPublicKeyUsage is possession-based read-only authentication. It creates
// no browser session and deliberately does not reuse the legacy user-quota DTO.
func LookupPublicKeyUsage(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	unavailable := func() {
		common.ApiErrorStatus(c, http.StatusUnauthorized, common.NewMessage("Invalid parameters"), gin.H{"code": "KEY_USAGE_UNAVAILABLE"})
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 5*time.Second)
	defer cancel()
	if ctx.Err() != nil {
		common.ApiErrorStatus(c, http.StatusServiceUnavailable, common.NewMessage("Operation failed"))
		return
	}
	enabled, err := model.PublicKeyUsageEnabled(ctx)
	if err != nil {
		common.ApiErrorStatus(c, http.StatusServiceUnavailable, common.NewMessage("Operation failed"))
		return
	}
	if !enabled {
		c.Status(http.StatusNotFound)
		return
	}
	contentType, _, err := mime.ParseMediaType(c.GetHeader("Content-Type"))
	if err != nil || contentType != "application/json" || c.Request.URL.RawQuery != "" {
		unavailable()
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, 2048))
	defer clear(body)
	if err != nil {
		var timeout net.Error
		if ctx.Err() != nil || errors.As(err, &timeout) && timeout.Timeout() {
			common.ApiErrorStatus(c, http.StatusServiceUnavailable, common.NewMessage("Operation failed"))
			return
		}
		unavailable()
		return
	}
	if ctx.Err() != nil {
		common.ApiErrorStatus(c, http.StatusServiceUnavailable, common.NewMessage("Operation failed"))
		return
	}
	var fields map[string]common.RawMessage
	if common.DecodeJsonBody(bytes.NewReader(body), &fields) != nil || len(fields) < 1 || len(fields) > 2 {
		unavailable()
		return
	}
	for key := range fields {
		if key != "api_key" && key != "turnstile_token" {
			unavailable()
			return
		}
	}
	var key, challenge string
	if common.GetJsonType(fields["api_key"]) != "string" || common.Unmarshal(fields["api_key"], &key) != nil {
		unavailable()
		return
	}
	if raw, present := fields["turnstile_token"]; present {
		if common.GetJsonType(raw) != "string" || common.Unmarshal(raw, &challenge) != nil {
			unavailable()
			return
		}
	}
	key = strings.TrimPrefix(key, "sk-")
	if len(key) < 16 || len(key) > 128 {
		unavailable()
		return
	}
	for _, char := range key {
		if !(char >= '0' && char <= '9' || char >= 'a' && char <= 'z' || char >= 'A' && char <= 'Z') {
			unavailable()
			return
		}
	}
	allowed, retryAfter, err := middleware.TakePublicKeyUsageAllowance(ctx, "key:"+common.GenerateHMAC("public-key-usage/key\x00"+key), 5)
	if err != nil {
		common.ApiErrorStatus(c, http.StatusServiceUnavailable, common.NewMessage("Operation failed"))
		return
	}
	if !allowed {
		c.Header("Retry-After", strconv.FormatInt(retryAfter, 10))
		common.ApiErrorStatus(c, http.StatusTooManyRequests, common.NewMessage("Too many requests"), gin.H{"code": "RATE_LIMIT_EXCEEDED"})
		return
	}
	if common.TurnstileCheckEnabled {
		err := service.DefaultPublicKeyUsageChallengeVerifier.Verify(ctx, challenge, c.ClientIP())
		if errors.Is(err, service.ErrPublicKeyUsageChallenge) {
			unavailable()
			return
		}
		if err != nil {
			common.ApiErrorStatus(c, http.StatusServiceUnavailable, common.NewMessage("Operation failed"))
			return
		}
	}
	result, err := model.ReadPublicKeyUsage(ctx, key, c.ClientIP(), time.Now().Unix())
	if errors.Is(err, model.ErrPublicKeyUsageUnavailable) {
		unavailable()
		return
	}
	if err != nil {
		common.ApiErrorStatus(c, http.StatusServiceUnavailable, common.NewMessage("Operation failed"))
		return
	}
	if ctx.Err() != nil {
		common.ApiErrorStatus(c, http.StatusServiceUnavailable, common.NewMessage("Operation failed"))
		return
	}
	// Recheck the opt-in after the potentially slow cross-store read. A peer's
	// committed disable must not be defeated by an earlier true snapshot.
	enabled, err = model.PublicKeyUsageEnabled(ctx)
	if err != nil {
		common.ApiErrorStatus(c, http.StatusServiceUnavailable, common.NewMessage("Operation failed"))
		return
	}
	if !enabled {
		c.Status(http.StatusNotFound)
		return
	}
	common.ApiSuccess(c, result)
}
