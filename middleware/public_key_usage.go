package middleware

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/gin-gonic/gin"
)

const publicKeyUsageWindow = int64(60)

// The public secret-input surface must not grow an unbounded in-memory subject
// map or evict an active bucket to grant a fresh brute-force allowance.
var publicKeyUsageBuckets = struct {
	sync.Mutex
	entries map[string]publicKeyUsageBucket
}{entries: make(map[string]publicKeyUsageBucket)}

type publicKeyUsageBucket struct {
	count   int
	expires time.Time
}

// TakePublicKeyUsageAllowance shares the existing atomic fixed-window primitive
// with other dashboard limits. A configured Redis failure never falls back.
func TakePublicKeyUsageAllowance(ctx context.Context, subject string, limit int) (bool, int64, error) {
	if ctx == nil || subject == "" || limit < 1 {
		return false, 0, errors.New("invalid public usage limit")
	}
	if err := ctx.Err(); err != nil {
		return false, 0, err
	}
	if common.RedisEnabled {
		bounded, cancel := context.WithTimeout(ctx, time.Second)
		defer cancel()
		allowed, _, remaining, err := redisFixedWindowTake(bounded, "rateLimit:v2:key-usage:"+subject, limit, publicKeyUsageWindow)
		return allowed, max(1, remaining), err
	}
	if err := ctx.Err(); err != nil {
		return false, 0, err
	}
	publicKeyUsageBuckets.Lock()
	defer publicKeyUsageBuckets.Unlock()
	now := time.Now()
	bucket, exists := publicKeyUsageBuckets.entries[subject]
	if exists && !now.Before(bucket.expires) {
		delete(publicKeyUsageBuckets.entries, subject)
		bucket = publicKeyUsageBucket{}
		exists = false
	}
	if !exists {
		if len(publicKeyUsageBuckets.entries) >= 4096 {
			for key, entry := range publicKeyUsageBuckets.entries {
				if !now.Before(entry.expires) {
					delete(publicKeyUsageBuckets.entries, key)
				}
			}
			if len(publicKeyUsageBuckets.entries) >= 4096 {
				return false, publicKeyUsageWindow, nil
			}
		}
		bucket.expires = now.Add(time.Duration(publicKeyUsageWindow) * time.Second)
	}
	remaining := max(1, int64(time.Until(bucket.expires)/time.Second)+1)
	if bucket.count >= limit {
		return false, remaining, nil
	}
	bucket.count++
	publicKeyUsageBuckets.entries[subject] = bucket
	return true, remaining, nil
}

// PublicKeyUsageRequestBounds runs before response wrappers, so ResponseController
// can reach the real server connection. A context deadline alone cannot interrupt
// a slow client holding the secret-bearing request body open.
func PublicKeyUsageRequestBounds() gin.HandlerFunc {
	return func(c *gin.Context) {
		if c.Request.Method != http.MethodPost || c.FullPath() != "/api/key-usage/lookup" {
			c.Next()
			return
		}
		ctx, cancel := context.WithTimeout(c.Request.Context(), 5*time.Second)
		defer cancel()
		c.Request = c.Request.WithContext(ctx)
		connection := http.NewResponseController(c.Writer)
		deadline, _ := ctx.Deadline()
		_ = connection.SetReadDeadline(deadline)
		body := c.Request.Body
		closed := make(chan struct{})
		stop := context.AfterFunc(ctx, func() {
			defer close(closed)
			_ = connection.SetReadDeadline(time.Now())
			if body != nil {
				_ = body.Close()
			}
		})
		defer func() {
			if !stop() {
				<-closed
			}
			_ = connection.SetReadDeadline(time.Time{})
		}()
		c.Next()
	}
}

// PublicKeyUsageIPLimit runs before JSON parsing, option reads or key lookup.
func PublicKeyUsageIPLimit() gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		subject := "ip:" + common.GenerateHMAC("public-key-usage/ip\x00"+c.ClientIP())
		allowed, retryAfter, err := TakePublicKeyUsageAllowance(c.Request.Context(), subject, 20)
		if err != nil {
			common.ApiErrorStatus(c, http.StatusServiceUnavailable, common.NewMessage("Operation failed"))
			c.Abort()
			return
		}
		if !allowed {
			c.Header("Retry-After", strconv.FormatInt(retryAfter, 10))
			writeRateLimited(c, retryAfter)
			return
		}
		c.Next()
	}
}
