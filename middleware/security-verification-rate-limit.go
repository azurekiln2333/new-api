package middleware

import (
	"context"
	"net/http"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"
)

// Reserve before checking a factor so parallel guesses cannot all pass the
// admission check. Only the request owning a reservation can release it.
const securityVerificationReserveScript = `
local count = tonumber(redis.call('HGET', KEYS[1], 'count') or '0')
if count >= tonumber(ARGV[1]) then
  if redis.call('TTL', KEYS[1]) < 0 then
    redis.call('EXPIRE', KEYS[1], ARGV[2])
  end
  return math.max(redis.call('TTL', KEYS[1]), 1)
end
redis.call('HSET', KEYS[1], 'count', count + 1, ARGV[3], 1)
if redis.call('TTL', KEYS[1]) < 0 then
  redis.call('EXPIRE', KEYS[1], ARGV[2])
end
return 0
`

const securityVerificationCompleteScript = `
local owned = redis.call('HDEL', KEYS[1], ARGV[1])
if owned == 1 and ARGV[2] == '0' then
  if redis.call('HINCRBY', KEYS[1], 'count', -1) <= 0 then
    redis.call('DEL', KEYS[1])
  end
elseif owned == 0 and ARGV[2] == '1' then
  -- A slow factor failure belongs to the current window even if its original
  -- reservation expired. An old success must never refund a newer request.
  redis.call('HINCRBY', KEYS[1], 'count', 1)
  if redis.call('TTL', KEYS[1]) < 0 then
    redis.call('EXPIRE', KEYS[1], ARGV[3])
  end
end
return 1
`

type securityVerificationReservation struct {
	memory   *common.RateLimitReservation
	redis    *redis.Client
	key      string
	token    string
	duration int64
	once     sync.Once
}

func (r *securityVerificationReservation) complete(ctx context.Context, failed bool) {
	r.once.Do(func() {
		if r.memory != nil {
			r.memory.Complete(failed)
			return
		}
		// Client cancellation must not discard a rejected factor or leave a
		// successful request charged. Keep this cleanup bounded independently.
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		failedValue := 0
		if failed {
			failedValue = 1
		}
		if err := r.redis.Eval(ctx, securityVerificationCompleteScript, []string{r.key}, r.token, failedValue, r.duration).Err(); err != nil {
			// Keep the reserved attempt on storage failure: never fall back to a
			// process-local allowance while other nodes still enforce Redis.
			logger.LogError(ctx, common.LogText("rate limit check failed (mark=%s): %v", "security-verification-complete", err))
		}
	})
}

// SecurityVerificationRateLimit must follow UserAuth. The controller marks only
// actual factor rejection with security_verification_failed; successful proofs,
// invalid action/context and operational errors do not spend either allowance.
func SecurityVerificationRateLimit() gin.HandlerFunc {
	if !common.CriticalRateLimitEnable {
		return defNext
	}
	maximum, duration := common.CriticalRateLimitNum, common.CriticalRateLimitDuration
	redisEnabled, client := common.RedisEnabled, common.RDB
	if !redisEnabled {
		inMemoryRateLimiter.Init(common.RateLimitKeyExpirationDuration)
	}
	return func(c *gin.Context) {
		userID := c.GetInt("id")
		if userID <= 0 {
			c.AbortWithStatus(http.StatusUnauthorized)
			return
		}
		// Signed-in console administrators and root are exempt from console
		// rate limits (P0 red line), like every other authenticated bucket.
		// Successful proofs never spend this allowance anyway; only rejected
		// factor attempts for ordinary accounts are counted.
		if rateLimitBypassRole(c) {
			c.Next()
			return
		}
		if maximum <= 0 || duration <= 0 || (redisEnabled && client == nil) {
			c.AbortWithStatus(http.StatusInternalServerError)
			return
		}
		// This closed server-selected namespace is independent of ordinary
		// panel writes and of the existing login and enrollment counters.
		for _, key := range []string{
			redisIPRateLimitKey("security-verification-failures", c.ClientIP()),
			redisUserRateLimitKey("security-verification-failures", userID),
		} {
			reservation := &securityVerificationReservation{redis: client, key: key, token: common.GetUUID(), duration: duration}
			ttl := duration
			var err error
			if redisEnabled {
				ttl, err = client.Eval(c.Request.Context(), securityVerificationReserveScript, []string{key}, maximum, duration, reservation.token).Int64()
			} else {
				reservation.memory = inMemoryRateLimiter.Reserve(key, maximum, duration)
				if reservation.memory != nil {
					ttl = 0
				}
			}
			if err != nil {
				logger.LogError(c.Request.Context(), common.LogText("rate limit check failed (mark=%s): %v", "security-verification-reserve", err))
				c.AbortWithStatus(http.StatusInternalServerError)
				return
			}
			if ttl > 0 {
				writeRateLimited(c, ttl)
				return
			}
			defer func() { reservation.complete(c.Request.Context(), c.GetBool("security_verification_failed")) }()
		}
		c.Next()
	}
}
