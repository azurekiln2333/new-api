package middleware

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/alicebob/miniredis/v2"
	"github.com/gin-contrib/static"
	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func useRateLimitMiniRedis(t *testing.T) (*miniredis.Miniredis, *redis.Client) {
	t.Helper()

	previousRedisEnabled := common.RedisEnabled
	previousRedisClient := common.RDB
	redisServer := miniredis.RunT(t)
	redisClient := redis.NewClient(&redis.Options{Addr: redisServer.Addr()})
	require.NoError(t, redisClient.Ping(context.Background()).Err())

	common.RedisEnabled = true
	common.RDB = redisClient
	t.Cleanup(func() {
		_ = redisClient.Close()
		common.RedisEnabled = previousRedisEnabled
		common.RDB = previousRedisClient
	})

	return redisServer, redisClient
}

func performRateLimitRequest(router http.Handler, path string, remoteAddr string) *httptest.ResponseRecorder {
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, path, nil)
	request.RemoteAddr = remoteAddr
	router.ServeHTTP(recorder, request)
	return recorder
}

func TestRedisIPRateLimiterThresholdTTLAndNamespace(t *testing.T) {
	gin.SetMode(gin.TestMode)
	redisServer, _ := useRateLimitMiniRedis(t)

	router := gin.New()
	require.NoError(t, router.SetTrustedProxies(nil))
	router.GET("/limited", rateLimitFactory(2, 37, "TEST"), func(c *gin.Context) {
		c.Status(http.StatusNoContent)
	})

	remoteAddr := "192.0.2.10:12345"
	legacyKey := "rateLimit:TEST192.0.2.10"
	_, err := redisServer.Push(legacyKey, "legacy-list-entry")
	require.NoError(t, err)
	assert.Equal(t, http.StatusNoContent, performRateLimitRequest(router, "/limited", remoteAddr).Code)
	assert.Equal(t, http.StatusNoContent, performRateLimitRequest(router, "/limited", remoteAddr).Code)
	limitedResponse := performRateLimitRequest(router, "/limited", remoteAddr)
	assert.Equal(t, http.StatusTooManyRequests, limitedResponse.Code)
	assert.Equal(t, "37", limitedResponse.Header().Get("Retry-After"))

	key := redisIPRateLimitKey("TEST", "192.0.2.10")
	count, err := redisServer.Get(key)
	require.NoError(t, err)
	assert.Equal(t, "3", count)
	assert.Equal(t, 37*time.Second, redisServer.TTL(key))
	assert.True(t, redisServer.Exists(legacyKey), "the v2 counter must not touch an old list key")
}

func TestRedisUserRateLimiterUsesSharedFixedWindow(t *testing.T) {
	gin.SetMode(gin.TestMode)
	redisServer, _ := useRateLimitMiniRedis(t)

	router := gin.New()
	router.GET(
		"/limited",
		func(c *gin.Context) { c.Set("id", 42) },
		userRateLimitFactory(1, 23, "USER"),
		func(c *gin.Context) { c.Status(http.StatusNoContent) },
	)

	assert.Equal(t, http.StatusNoContent, performRateLimitRequest(router, "/limited", "192.0.2.20:12345").Code)
	assert.Equal(t, http.StatusTooManyRequests, performRateLimitRequest(router, "/limited", "198.51.100.20:12345").Code)

	key := redisUserRateLimitKey("USER", 42)
	assert.True(t, redisServer.Exists(key))
	assert.Equal(t, 23*time.Second, redisServer.TTL(key))
}

func TestRedisEmailVerificationRateLimiterPreservesResponseAndTTL(t *testing.T) {
	gin.SetMode(gin.TestMode)
	redisServer, _ := useRateLimitMiniRedis(t)

	router := gin.New()
	require.NoError(t, router.SetTrustedProxies(nil))
	router.GET("/verify", EmailVerificationRateLimit(), func(c *gin.Context) {
		c.Status(http.StatusNoContent)
	})

	remoteAddr := "192.0.2.30:12345"
	assert.Equal(t, http.StatusNoContent, performRateLimitRequest(router, "/verify", remoteAddr).Code)
	assert.Equal(t, http.StatusNoContent, performRateLimitRequest(router, "/verify", remoteAddr).Code)
	response := performRateLimitRequest(router, "/verify", remoteAddr)
	assert.Equal(t, http.StatusTooManyRequests, response.Code)
	assert.JSONEq(t, `{"success":false,"message":"Please wait 30 seconds before requesting another verification code.","message_key":"Please wait {{seconds}} seconds before requesting another verification code.","message_params":{"seconds":30}}`, response.Body.String())

	key := redisIPRateLimitKey(EmailVerificationRateLimitMark, "192.0.2.30")
	assert.True(t, redisServer.Exists(key))
	assert.Equal(t, time.Duration(EmailVerificationDuration)*time.Second, redisServer.TTL(key))
}

func TestRedisFixedWindowIsAtomicUnderConcurrency(t *testing.T) {
	redisServer, _ := useRateLimitMiniRedis(t)
	const (
		requestCount = 20
		maximumCount = 7
		duration     = int64(41)
	)
	key := redisIPRateLimitKey("CONCURRENT", "192.0.2.40")

	var allowedCount atomic.Int64
	errorsFound := make(chan error, requestCount)
	var waitGroup sync.WaitGroup
	waitGroup.Add(requestCount)
	for range requestCount {
		go func() {
			defer waitGroup.Done()
			allowed, _, _, err := redisFixedWindowTake(context.Background(), key, maximumCount, duration)
			if err != nil {
				errorsFound <- err
				return
			}
			if allowed {
				allowedCount.Add(1)
			}
		}()
	}
	waitGroup.Wait()
	close(errorsFound)
	for err := range errorsFound {
		require.NoError(t, err)
	}

	assert.Equal(t, int64(maximumCount), allowedCount.Load())
	count, err := redisServer.Get(key)
	require.NoError(t, err)
	assert.Equal(t, "20", count)
	assert.Equal(t, time.Duration(duration)*time.Second, redisServer.TTL(key))
}

func TestRedisFixedWindowResetsAtBoundary(t *testing.T) {
	redisServer, _ := useRateLimitMiniRedis(t)
	const duration = int64(10)
	key := redisIPRateLimitKey("BOUNDARY", "192.0.2.50")

	for range 2 {
		allowed, _, _, err := redisFixedWindowTake(context.Background(), key, 2, duration)
		require.NoError(t, err)
		assert.True(t, allowed)
	}
	allowed, _, _, err := redisFixedWindowTake(context.Background(), key, 2, duration)
	require.NoError(t, err)
	assert.False(t, allowed)

	// This reset is intentional fixed-window behavior. A client can consume one
	// full allowance immediately before and another immediately after a boundary.
	redisServer.FastForward(time.Duration(duration) * time.Second)
	for range 2 {
		allowed, _, _, err = redisFixedWindowTake(context.Background(), key, 2, duration)
		require.NoError(t, err)
		assert.True(t, allowed)
	}
}

func TestRedisFixedWindowRepairsCounterWithoutTTL(t *testing.T) {
	redisServer, _ := useRateLimitMiniRedis(t)
	const duration = int64(29)
	key := redisIPRateLimitKey("MISSING-TTL", "192.0.2.51")
	redisServer.Set(key, "5")

	allowed, count, ttl, err := redisFixedWindowTake(context.Background(), key, 3, duration)
	require.NoError(t, err)
	assert.False(t, allowed)
	assert.Equal(t, int64(6), count)
	assert.Equal(t, duration, ttl)
	assert.Equal(t, time.Duration(duration)*time.Second, redisServer.TTL(key))

	redisServer.FastForward(time.Duration(duration) * time.Second)
	assert.False(t, redisServer.Exists(key), "a recovered counter must not remain permanently rate-limited")
}

func TestRedisFailurePolicies(t *testing.T) {
	gin.SetMode(gin.TestMode)
	_, redisClient := useRateLimitMiniRedis(t)
	require.NoError(t, redisClient.Close())

	router := gin.New()
	require.NoError(t, router.SetTrustedProxies(nil))
	router.GET("/ip", rateLimitFactory(1, 30, "FAIL-IP"), func(c *gin.Context) {
		c.Status(http.StatusNoContent)
	})
	router.GET(
		"/user",
		func(c *gin.Context) { c.Set("id", 7) },
		userRateLimitFactory(1, 30, "FAIL-USER"),
		func(c *gin.Context) { c.Status(http.StatusNoContent) },
	)
	router.GET("/email", EmailVerificationRateLimit(), func(c *gin.Context) {
		c.Status(http.StatusNoContent)
	})

	ipResponse := performRateLimitRequest(router, "/ip", "192.0.2.60:12345")
	assert.Equal(t, http.StatusInternalServerError, ipResponse.Code)
	assert.Empty(t, ipResponse.Body.String())
	userResponse := performRateLimitRequest(router, "/user", "192.0.2.61:12345")
	assert.Equal(t, http.StatusInternalServerError, userResponse.Code)
	assert.Empty(t, userResponse.Body.String())
	assert.Equal(t, http.StatusNoContent, performRateLimitRequest(router, "/email", "192.0.2.62:12345").Code)
}

func TestRedisRateLimiterRequestContextErrors(t *testing.T) {
	useRateLimitMiniRedis(t)

	canceledContext := func() context.Context {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		return ctx
	}
	expiredContext := func() context.Context {
		ctx, cancel := context.WithDeadline(context.Background(), time.Unix(0, 0))
		cancel()
		return ctx
	}

	tests := []struct {
		name       string
		path       string
		requestCtx func() context.Context
		wantStatus int
		wantLogged bool
	}{
		{name: "IP limiter client canceled", path: "/ip", requestCtx: canceledContext, wantStatus: 499},
		{name: "user limiter client canceled", path: "/user", requestCtx: canceledContext, wantStatus: 499},
		{name: "IP limiter deadline exceeded", path: "/ip", requestCtx: expiredContext, wantStatus: http.StatusInternalServerError, wantLogged: true},
		{name: "user limiter deadline exceeded", path: "/user", requestCtx: expiredContext, wantStatus: http.StatusInternalServerError, wantLogged: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var logs bytes.Buffer
			common.LogWriterMu.Lock()
			previousErrorWriter := gin.DefaultErrorWriter
			gin.DefaultErrorWriter = &logs
			common.LogWriterMu.Unlock()
			restoreErrorWriter := func() {
				common.LogWriterMu.Lock()
				gin.DefaultErrorWriter = previousErrorWriter
				common.LogWriterMu.Unlock()
			}
			t.Cleanup(restoreErrorWriter)

			downstreamCalled := false
			downstream := func(c *gin.Context) {
				downstreamCalled = true
				c.Status(http.StatusNoContent)
			}
			router := gin.New()
			require.NoError(t, router.SetTrustedProxies(nil))
			router.GET("/ip", rateLimitFactory(1, 30, "CTX-IP"), downstream)
			router.GET("/user", func(c *gin.Context) { c.Set("id", 9) }, userRateLimitFactory(1, 30, "CTX-USER"), downstream)

			recorder := httptest.NewRecorder()
			request := httptest.NewRequestWithContext(tt.requestCtx(), http.MethodGet, tt.path, nil)
			request.RemoteAddr = "192.0.2.63:12345"
			router.ServeHTTP(recorder, request)
			restoreErrorWriter()

			assert.Equal(t, tt.wantStatus, recorder.Code)
			assert.Empty(t, recorder.Body.String())
			assert.False(t, downstreamCalled)
			assert.Equal(t, tt.wantLogged, strings.Contains(logs.String(), "rate limit check failed"), logs.String())
		})
	}
}

var criticalRateLimitTestIPs atomic.Uint32
var verificationRateLimitTestUsers atomic.Int64

func newVerificationRateLimitTestEngine(t *testing.T, redisEnabled bool, maximum int, handler gin.HandlerFunc) *gin.Engine {
	t.Helper()
	previousEnabled, previousNum, previousDuration, previousRedis := common.CriticalRateLimitEnable, common.CriticalRateLimitNum, common.CriticalRateLimitDuration, common.RedisEnabled
	common.CriticalRateLimitEnable, common.CriticalRateLimitNum, common.CriticalRateLimitDuration, common.RedisEnabled = true, maximum, 37, redisEnabled
	t.Cleanup(func() {
		common.CriticalRateLimitEnable, common.CriticalRateLimitNum, common.CriticalRateLimitDuration, common.RedisEnabled = previousEnabled, previousNum, previousDuration, previousRedis
	})
	if redisEnabled {
		useRateLimitMiniRedis(t)
	}
	engine := gin.New()
	require.NoError(t, engine.SetTrustedProxies(nil))
	userID := int(verificationRateLimitTestUsers.Add(1)) + 7000000
	engine.POST("/api/verify", func(c *gin.Context) {
		id := userID
		if c.GetHeader("Test-Other-User") != "" {
			id += 1000000
		}
		c.Set("id", id)
	}, SecurityVerificationRateLimit(), handler)
	return engine
}

func verificationRateLimitRequest(engine http.Handler, ip, outcome string, otherUser bool) *httptest.ResponseRecorder {
	request := httptest.NewRequest(http.MethodPost, "/api/verify", nil)
	request.RemoteAddr = ip + ":12345"
	request.Header.Set("Test-Outcome", outcome)
	if otherUser {
		request.Header.Set("Test-Other-User", "true")
	}
	response := httptest.NewRecorder()
	engine.ServeHTTP(response, request)
	return response
}

func TestSecurityVerificationRateLimitCountsOnlyFactorFailures(t *testing.T) {
	for _, redisEnabled := range []bool{false, true} {
		t.Run(fmt.Sprintf("redis=%t", redisEnabled), func(t *testing.T) {
			engine := newVerificationRateLimitTestEngine(t, redisEnabled, 2, func(c *gin.Context) {
				switch c.GetHeader("Test-Outcome") {
				case "failed":
					c.Set("security_verification_failed", true)
					c.Status(http.StatusOK) // Business failures use the existing 200 envelope.
				case "invalid-context":
					c.Status(http.StatusBadRequest)
				case "storage-error":
					c.Status(http.StatusInternalServerError)
				default:
					c.Status(http.StatusNoContent)
				}
			})
			ip := fmt.Sprintf("198.18.4.%d", criticalRateLimitTestIPs.Add(1))
			for range 30 {
				require.Equal(t, http.StatusNoContent, verificationRateLimitRequest(engine, ip, "success", false).Code)
			}
			for _, outcome := range []struct {
				name   string
				status int
			}{{"failed", http.StatusOK}, {"invalid-context", http.StatusBadRequest}, {"storage-error", http.StatusInternalServerError}, {"success", http.StatusNoContent}, {"failed", http.StatusOK}} {
				assert.Equal(t, outcome.status, verificationRateLimitRequest(engine, ip, outcome.name, false).Code)
			}
			limited := verificationRateLimitRequest(engine, ip, "success", false)
			assert.Equal(t, http.StatusTooManyRequests, limited.Code)
			assert.Equal(t, "37", limited.Header().Get("Retry-After"))
			assert.JSONEq(t, `{"success":false,"code":"RATE_LIMIT_EXCEEDED","message":"Too many requests","message_key":"Too many requests"}`, limited.Body.String())
			// Neither a new IP for the same account nor another account at the
			// same IP bypasses the failed-factor ceiling.
			otherIP := fmt.Sprintf("198.18.4.%d", criticalRateLimitTestIPs.Add(1))
			assert.Equal(t, http.StatusTooManyRequests, verificationRateLimitRequest(engine, otherIP, "success", false).Code)
			assert.Equal(t, http.StatusTooManyRequests, verificationRateLimitRequest(engine, ip, "success", true).Code)
			assert.Equal(t, http.StatusNoContent, verificationRateLimitRequest(engine, otherIP, "success", true).Code, "a rejected user reservation must release its IP reservation")
		})
	}
}

func TestSecurityVerificationRateLimitReservesParallelAttempts(t *testing.T) {
	for _, redisEnabled := range []bool{false, true} {
		for _, failed := range []bool{false, true} {
			t.Run(fmt.Sprintf("redis=%t/failed=%t", redisEnabled, failed), func(t *testing.T) {
				entered, release, finished := make(chan struct{}), make(chan struct{}), make(chan *httptest.ResponseRecorder, 1)
				var first atomic.Bool
				engine := newVerificationRateLimitTestEngine(t, redisEnabled, 1, func(c *gin.Context) {
					if first.CompareAndSwap(false, true) {
						close(entered)
						<-release
					}
					c.Set("security_verification_failed", failed)
					c.Status(http.StatusNoContent)
				})
				ip := fmt.Sprintf("198.18.5.%d", criticalRateLimitTestIPs.Add(1))
				go func() { finished <- verificationRateLimitRequest(engine, ip, "", false) }()
				select {
				case <-entered:
				case <-time.After(5 * time.Second):
					close(release)
					t.Fatal("factor handler did not start")
				}
				assert.Equal(t, http.StatusTooManyRequests, verificationRateLimitRequest(engine, ip, "", false).Code)
				otherIP := fmt.Sprintf("198.18.5.%d", criticalRateLimitTestIPs.Add(1))
				assert.Equal(t, http.StatusTooManyRequests, verificationRateLimitRequest(engine, otherIP, "", false).Code)
				close(release)
				require.Equal(t, http.StatusNoContent, (<-finished).Code)
				want := http.StatusNoContent
				if failed {
					want = http.StatusTooManyRequests
				}
				assert.Equal(t, want, verificationRateLimitRequest(engine, ip, "", false).Code)
			})
		}
	}
}

func TestSecurityVerificationRateLimitRedisExpiryAndOldCompletion(t *testing.T) {
	server, client := useRateLimitMiniRedis(t)
	key := redisIPRateLimitKey("security-verification-failures", "192.0.2.221")
	old := &securityVerificationReservation{redis: client, key: key, token: "old", duration: 37}
	current := &securityVerificationReservation{redis: client, key: key, token: "current", duration: 37}
	result, err := client.Eval(t.Context(), securityVerificationReserveScript, []string{key}, 1, 37, old.token).Int64()
	require.NoError(t, err)
	require.Zero(t, result)
	server.FastForward(37 * time.Second)
	result, err = client.Eval(t.Context(), securityVerificationReserveScript, []string{key}, 1, 37, current.token).Int64()
	require.NoError(t, err)
	require.Zero(t, result)
	old.complete(t.Context(), false)
	result, err = client.Eval(t.Context(), securityVerificationReserveScript, []string{key}, 1, 37, "third").Int64()
	require.NoError(t, err)
	assert.Positive(t, result, "old success cannot refund a current reservation")
	current.complete(t.Context(), false)
	assert.Zero(t, client.Exists(t.Context(), key).Val())
	late := &securityVerificationReservation{redis: client, key: key, token: "expired-failure", duration: 37}
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	late.complete(cancelled, true)
	late.complete(cancelled, true)
	assert.Equal(t, "1", client.HGet(t.Context(), key, "count").Val(), "late/cancelled failure is retained exactly once")
	assert.Equal(t, 37*time.Second, server.TTL(key))
	server.FastForward(37 * time.Second)
	result, err = client.Eval(t.Context(), securityVerificationReserveScript, []string{key}, 1, 37, "after-expiry").Int64()
	require.NoError(t, err)
	assert.Zero(t, result, "expired failures release the allowance")
}

func TestSecurityVerificationRateLimitRetainsGlobalSafety(t *testing.T) {
	for _, redisEnabled := range []bool{false, true} {
		t.Run(fmt.Sprintf("redis=%t", redisEnabled), func(t *testing.T) {
			engine := newVerificationRateLimitTestEngine(t, redisEnabled, 1, func(c *gin.Context) { c.Status(http.StatusNoContent) })
			previousEnabled, previousNum, previousDuration := common.GlobalApiRateLimitEnable, common.GlobalApiRateLimitNum, common.GlobalApiRateLimitDuration
			t.Cleanup(func() {
				common.GlobalApiRateLimitEnable, common.GlobalApiRateLimitNum, common.GlobalApiRateLimitDuration = previousEnabled, previousNum, previousDuration
			})
			common.GlobalApiRateLimitEnable, common.GlobalApiRateLimitNum, common.GlobalApiRateLimitDuration = true, 2, 43
			// Wrap the verification engine as the real router wraps every API.
			outer := gin.New()
			require.NoError(t, outer.SetTrustedProxies(nil))
			outer.Use(GlobalAPIRateLimit())
			outer.POST("/api/verify", func(c *gin.Context) { engine.ServeHTTP(c.Writer, c.Request) })
			ip := fmt.Sprintf("198.18.6.%d", criticalRateLimitTestIPs.Add(1))
			for range 2 {
				require.Equal(t, http.StatusNoContent, verificationRateLimitRequest(outer, ip, "", false).Code)
			}
			response := verificationRateLimitRequest(outer, ip, "", false)
			assert.Equal(t, http.StatusTooManyRequests, response.Code)
			assert.Equal(t, "43", response.Header().Get("Retry-After"))
		})
	}
}

func TestSecurityVerificationRateLimitRedisUnavailableFailsClosed(t *testing.T) {
	var called bool
	engine := newVerificationRateLimitTestEngine(t, true, 1, func(c *gin.Context) { called = true })
	require.NoError(t, common.RDB.Close())
	assert.Equal(t, http.StatusInternalServerError, verificationRateLimitRequest(engine, "192.0.2.222", "", false).Code)
	assert.False(t, called)
}

func TestCriticalRateLimitScopesIsolateBusinessFlows(t *testing.T) {
	previousEnabled, previousNum, previousDuration, previousRedis := common.CriticalRateLimitEnable, common.CriticalRateLimitNum, common.CriticalRateLimitDuration, common.RedisEnabled
	common.CriticalRateLimitEnable, common.CriticalRateLimitNum, common.CriticalRateLimitDuration = true, 2, 47
	t.Cleanup(func() {
		common.CriticalRateLimitEnable, common.CriticalRateLimitNum, common.CriticalRateLimitDuration, common.RedisEnabled = previousEnabled, previousNum, previousDuration, previousRedis
	})
	for _, redisEnabled := range []bool{false, true} {
		t.Run(fmt.Sprintf("redis=%t", redisEnabled), func(t *testing.T) {
			common.RedisEnabled = redisEnabled
			if redisEnabled {
				useRateLimitMiniRedis(t)
			}
			ip := fmt.Sprintf("198.18.0.%d", criticalRateLimitTestIPs.Add(1))
			otherAddr := fmt.Sprintf("198.18.1.%d:12345", criticalRateLimitTestIPs.Add(1))
			scopes := []struct {
				path    string
				scope   CriticalRateLimitScope
				failure bool
			}{
				{"/register", CriticalScopeRegistration, false}, {"/login", CriticalScopeLogin, true}, {"/panel", CriticalScopePanel, false},
			}
			// Session maintenance is never IP-limited: every tab refreshes on a
			// timer and the session check itself rejects invalid cookies.
			engine := gin.New()
			require.NoError(t, engine.SetTrustedProxies(nil))
			for _, scope := range []CriticalRateLimitScope{CriticalScopeRefresh, CriticalScopeLogout} {
				engine.GET("/session-"+fmt.Sprint(scope), CriticalRateLimitFor(scope), func(c *gin.Context) { c.Status(http.StatusUnauthorized) })
				for attempt := range 30 {
					assert.Equal(t, http.StatusUnauthorized, performRateLimitRequest(engine, "/session-"+fmt.Sprint(scope), ip+":12345").Code, "session maintenance %d is never rate limited", attempt+1)
				}
			}
			// Separate engines share the same store, as nodes using one Redis
			// database do. Neither route instances nor client claims reset it.
			engines := []*gin.Engine{gin.New(), gin.New()}
			for _, engine := range engines {
				require.NoError(t, engine.SetTrustedProxies(nil))
				for _, scope := range scopes {
					failure := scope.failure
					handler := CriticalRateLimitFor(scope.scope)
					if scope.scope == CriticalScopePanel {
						handler = CriticalRateLimit()
					}
					if failure {
						// Login only spends the bucket when the handler rejects the
						// credential.
						engine.GET(scope.path, handler, func(c *gin.Context) {
							if scope.scope == CriticalScopeLogin {
								MarkLoginAttemptFailed(c)
							}
							c.Status(http.StatusUnauthorized)
						})
						continue
					}
					engine.GET(scope.path, handler, func(c *gin.Context) { c.Status(http.StatusNoContent) })
				}
			}
			for _, scope := range scopes {
				for attempt := range 3 {
					recorder := httptest.NewRecorder()
					request := httptest.NewRequest(http.MethodGet, scope.path, nil)
					request.RemoteAddr = ip + ":12345"
					request.Header.Set("Cookie", fmt.Sprintf("session=unverified-session-%d", attempt))
					request.Header.Set("X-Auth-Session", fmt.Sprintf("unverified-session-%d", attempt))
					request.Header.Set("Authorization", fmt.Sprintf("Bearer unverified-token-%d", attempt))
					request.Header.Set("X-Forwarded-For", fmt.Sprintf("203.0.113.%d", attempt+1))
					engines[attempt%len(engines)].ServeHTTP(recorder, request)
					if attempt < 2 {
						want := http.StatusNoContent
						if scope.failure {
							want = http.StatusUnauthorized
						}
						assert.Equal(t, want, recorder.Code, scope.path)
						continue
					}
					assert.Equal(t, http.StatusTooManyRequests, recorder.Code, scope.path)
					assert.Equal(t, "47", recorder.Header().Get("Retry-After"))
					assert.JSONEq(t, `{"success":false,"code":"RATE_LIMIT_EXCEEDED","message":"Too many requests","message_key":"Too many requests"}`, recorder.Body.String())
				}
				wantOther := http.StatusNoContent
				if scope.failure {
					wantOther = http.StatusUnauthorized
				}
				assert.Equal(t, wantOther, performRateLimitRequest(engines[0], scope.path, otherAddr).Code,
					"a different client IP has an independent allowance")
			}
		})
	}
}

func TestCriticalRateLimitScopesRetainGlobalAPICeiling(t *testing.T) {
	previousEnabled, previousNum, previousDuration, previousRedis := common.CriticalRateLimitEnable, common.CriticalRateLimitNum, common.CriticalRateLimitDuration, common.RedisEnabled
	previousAPIEnabled, previousAPINum, previousAPIDuration := common.GlobalApiRateLimitEnable, common.GlobalApiRateLimitNum, common.GlobalApiRateLimitDuration
	common.CriticalRateLimitEnable, common.CriticalRateLimitNum, common.CriticalRateLimitDuration = true, 1, 43
	common.GlobalApiRateLimitEnable, common.GlobalApiRateLimitNum, common.GlobalApiRateLimitDuration = true, 3, 53
	t.Cleanup(func() {
		common.CriticalRateLimitEnable, common.CriticalRateLimitNum, common.CriticalRateLimitDuration, common.RedisEnabled = previousEnabled, previousNum, previousDuration, previousRedis
		common.GlobalApiRateLimitEnable, common.GlobalApiRateLimitNum, common.GlobalApiRateLimitDuration = previousAPIEnabled, previousAPINum, previousAPIDuration
	})
	for _, redisEnabled := range []bool{false, true} {
		t.Run(fmt.Sprintf("redis=%t", redisEnabled), func(t *testing.T) {
			common.RedisEnabled = redisEnabled
			if redisEnabled {
				useRateLimitMiniRedis(t)
			}
			ip := fmt.Sprintf("198.18.0.%d", criticalRateLimitTestIPs.Add(1))
			engine := gin.New()
			require.NoError(t, engine.SetTrustedProxies(nil))
			engine.Use(GlobalAPIRateLimit())
			for _, scope := range []struct {
				path  string
				scope CriticalRateLimitScope
			}{
				{"/register", CriticalScopeRegistration}, {"/login", CriticalScopeLogin},
				{"/refresh", CriticalScopeRefresh}, {"/logout", CriticalScopeLogout},
			} {
				engine.GET(scope.path, CriticalRateLimitFor(scope.scope), func(c *gin.Context) { c.Status(http.StatusNoContent) })
			}
			for _, path := range []string{"/register", "/login", "/refresh"} {
				assert.Equal(t, http.StatusNoContent, performRateLimitRequest(engine, path, ip+":12345").Code)
			}
			response := performRateLimitRequest(engine, "/logout", ip+":12345")
			assert.Equal(t, http.StatusTooManyRequests, response.Code, "the aggregate GA cap still covers every scope")
			assert.Equal(t, "53", response.Header().Get("Retry-After"))
		})
	}
}

func TestInvitationValidationRateLimitIsIndependentOfRegistration(t *testing.T) {
	previousEnabled, previousNum, previousDuration, previousRedis := common.CriticalRateLimitEnable, common.CriticalRateLimitNum, common.CriticalRateLimitDuration, common.RedisEnabled
	common.CriticalRateLimitEnable, common.CriticalRateLimitNum, common.CriticalRateLimitDuration = true, 2, 47
	t.Cleanup(func() {
		common.CriticalRateLimitEnable, common.CriticalRateLimitNum, common.CriticalRateLimitDuration, common.RedisEnabled = previousEnabled, previousNum, previousDuration, previousRedis
	})
	for _, redisEnabled := range []bool{false, true} {
		t.Run(fmt.Sprintf("redis=%t", redisEnabled), func(t *testing.T) {
			common.RedisEnabled = redisEnabled
			if redisEnabled {
				useRateLimitMiniRedis(t)
			}
			noContent := func(c *gin.Context) { c.Status(http.StatusNoContent) }
			ip := fmt.Sprintf("198.18.7.%d", criticalRateLimitTestIPs.Add(1))
			engine := gin.New()
			require.NoError(t, engine.SetTrustedProxies(nil))
			engine.POST("/validate", InvitationValidationRateLimit(), noContent)
			engine.POST("/register", CriticalRateLimitFor(CriticalScopeRegistration), noContent)
			request := func(path string) *httptest.ResponseRecorder {
				req := httptest.NewRequest(http.MethodPost, path, nil)
				req.RemoteAddr = ip + ":12345"
				recorder := httptest.NewRecorder()
				engine.ServeHTTP(recorder, req)
				return recorder
			}

			// Form hints never spend the single submit allowance that registration
			// shares across every anonymous source of the IP.
			for attempt := range invitationValidationMaxRequests {
				require.Equal(t, http.StatusNoContent, request("/validate").Code, "probe %d", attempt+1)
			}
			limited := request("/validate")
			assert.Equal(t, http.StatusTooManyRequests, limited.Code)
			assert.Equal(t, strconv.Itoa(invitationValidationDuration), limited.Header().Get("Retry-After"))
			assert.JSONEq(t, `{"success":false,"code":"RATE_LIMIT_EXCEEDED","message":"Too many requests","message_key":"Too many requests"}`, limited.Body.String())

			// An exhausted probe bucket leaves the registration allowance intact.
			registry := gin.New()
			require.NoError(t, registry.SetTrustedProxies(nil))
			registry.POST("/register", CriticalRateLimitFor(CriticalScopeRegistration), noContent)
			for attempt := range 2 {
				req := httptest.NewRequest(http.MethodPost, "/register", nil)
				req.RemoteAddr = ip + ":12345"
				recorder := httptest.NewRecorder()
				registry.ServeHTTP(recorder, req)
				require.Equal(t, http.StatusNoContent, recorder.Code, "exhausting the probe bucket must not spend the %d registration permit", attempt+1)
			}
		})
	}
}

func TestCriticalRateLimitLoginPreservesExistingRedisCounter(t *testing.T) {
	server, _ := useRateLimitMiniRedis(t)
	previousEnabled, previousNum, previousDuration := common.CriticalRateLimitEnable, common.CriticalRateLimitNum, common.CriticalRateLimitDuration
	common.CriticalRateLimitEnable, common.CriticalRateLimitNum, common.CriticalRateLimitDuration = true, 2, 59
	t.Cleanup(func() {
		common.CriticalRateLimitEnable, common.CriticalRateLimitNum, common.CriticalRateLimitDuration = previousEnabled, previousNum, previousDuration
	})
	server.Set(redisIPRateLimitKey("CT", "192.0.2.80"), "2")
	server.SetTTL(redisIPRateLimitKey("CT", "192.0.2.80"), 19*time.Second)
	engine := gin.New()
	require.NoError(t, engine.SetTrustedProxies(nil))
	engine.GET("/login", CriticalRateLimitFor(CriticalScopeLogin), func(c *gin.Context) { c.Status(http.StatusNoContent) })
	engine.GET("/register", CriticalRateLimitFor(CriticalScopeRegistration), func(c *gin.Context) { c.Status(http.StatusNoContent) })
	response := performRateLimitRequest(engine, "/login", "192.0.2.80:12345")
	assert.Equal(t, http.StatusTooManyRequests, response.Code)
	assert.Equal(t, "19", response.Header().Get("Retry-After"), "keep the live login window, not a fresh allowance")
	assert.Equal(t, http.StatusNoContent, performRateLimitRequest(engine, "/register", "192.0.2.80:12345").Code)
}

func TestRateLimitedResponseNegotiatesHTMLWithoutChangingJSON(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, tc := range []struct {
		name   string
		method string
		path   string
		accept string
		html   bool
	}{
		{name: "page navigation", method: http.MethodGet, path: "/channels", accept: "text/html,application/xhtml+xml", html: true},
		{name: "page HEAD", method: http.MethodHead, path: "/channels", accept: "text/html", html: true},
		{name: "JSON API", method: http.MethodGet, path: "/api/channel", accept: "application/json"},
		{name: "API with HTML accept", method: http.MethodGet, path: "/api/channel", accept: "text/html"},
		{name: "relay with HTML accept", method: http.MethodGet, path: "/v1/models", accept: "text/html"},
		{name: "JSON page request", method: http.MethodGet, path: "/channels", accept: "application/json"},
		{name: "POST is not navigation", method: http.MethodPost, path: "/channels", accept: "text/html"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			engine := gin.New()
			engine.Any(tc.path, func(c *gin.Context) {
				c.Header("X-RateLimit-Remaining", "0")
				writeRateLimited(c, 37)
			}, func(c *gin.Context) {
				t.Error("a rejected request must not reach the handler")
			})
			request := httptest.NewRequest(tc.method, tc.path, nil)
			request.Header.Set("Accept", tc.accept)
			response := httptest.NewRecorder()
			engine.ServeHTTP(response, request)

			require.Equal(t, http.StatusTooManyRequests, response.Code)
			assert.Equal(t, "37", response.Header().Get("Retry-After"))
			assert.Equal(t, "0", response.Header().Get("X-RateLimit-Remaining"))
			if !tc.html {
				assert.Contains(t, response.Header().Get("Content-Type"), "application/json")
				assert.JSONEq(t, `{"success":false,"code":"RATE_LIMIT_EXCEEDED","message":"Too many requests","message_key":"Too many requests"}`, response.Body.String())
				return
			}
			assert.Equal(t, "text/html; charset=utf-8", response.Header().Get("Content-Type"))
			assert.Equal(t, "no-store", response.Header().Get("Cache-Control"))
			if tc.method == http.MethodHead {
				assert.Empty(t, response.Body.String())
				return
			}
			assert.Contains(t, response.Body.String(), "请求过多 / Too many requests")
			assert.Contains(t, response.Body.String(), "Please retry in 37 seconds")
			assert.Contains(t, response.Body.String(), "<svg")
			assert.Contains(t, response.Body.String(), `onclick="location.reload()"`)
			assert.NotContains(t, response.Body.String(), "RATE_LIMIT_EXCEEDED")
		})
	}
}

func TestGlobalWebRateLimitReturnsHTMLForSPAFallbackWithoutHTMLAccept(t *testing.T) {
	gin.SetMode(gin.TestMode)
	useRateLimitMiniRedis(t)
	previousEnable, previousNum, previousDuration := common.GlobalWebRateLimitEnable, common.GlobalWebRateLimitNum, common.GlobalWebRateLimitDuration
	previousStaticEnable := common.GlobalStaticRateLimitEnable
	common.GlobalWebRateLimitEnable, common.GlobalWebRateLimitNum, common.GlobalWebRateLimitDuration = true, 1, 41
	common.GlobalStaticRateLimitEnable = false
	t.Cleanup(func() {
		common.GlobalWebRateLimitEnable, common.GlobalWebRateLimitNum, common.GlobalWebRateLimitDuration = previousEnable, previousNum, previousDuration
		common.GlobalStaticRateLimitEnable = previousStaticEnable
	})
	frontendFS := static.LocalFile(t.TempDir(), false)
	engine := gin.New()
	require.NoError(t, engine.SetTrustedProxies(nil))
	engine.NoRoute(GlobalWebRateLimit(frontendFS), func(c *gin.Context) { c.Status(http.StatusNoContent) })
	const remoteAddr = "192.0.2.71:12345"
	assert.Equal(t, http.StatusNoContent, performRateLimitRequest(engine, "/channels", remoteAddr).Code)

	for _, tc := range []struct {
		path   string
		accept string
		html   bool
	}{
		{path: "/channels", html: true},
		{path: "/channels", accept: "*/*", html: true},
		{path: "/channels", accept: "application/json"},
		{path: "/api/missing"},
		{path: "/v1/missing"},
		{path: "/assets/missing.js"},
	} {
		request := httptest.NewRequest(http.MethodGet, tc.path, nil)
		request.RemoteAddr = remoteAddr
		request.Header.Set("Accept", tc.accept)
		response := httptest.NewRecorder()
		engine.ServeHTTP(response, request)
		require.Equal(t, http.StatusTooManyRequests, response.Code)
		assert.Equal(t, "41", response.Header().Get("Retry-After"))
		if tc.html {
			assert.Equal(t, "text/html; charset=utf-8", response.Header().Get("Content-Type"))
			assert.Contains(t, response.Body.String(), "Please retry in 41 seconds")
		} else {
			assert.JSONEq(t, `{"success":false,"code":"RATE_LIMIT_EXCEEDED","message":"Too many requests","message_key":"Too many requests"}`, response.Body.String())
		}
	}
}

func TestGlobalWebRateLimitCountsFrontendFilesInStaticBucket(t *testing.T) {
	gin.SetMode(gin.TestMode)
	previousWebEnable, previousWebNum, previousWebDuration := common.GlobalWebRateLimitEnable, common.GlobalWebRateLimitNum, common.GlobalWebRateLimitDuration
	previousStaticEnable, previousStaticNum, previousStaticDuration := common.GlobalStaticRateLimitEnable, common.GlobalStaticRateLimitNum, common.GlobalStaticRateLimitDuration
	t.Cleanup(func() {
		common.GlobalWebRateLimitEnable, common.GlobalWebRateLimitNum, common.GlobalWebRateLimitDuration = previousWebEnable, previousWebNum, previousWebDuration
		common.GlobalStaticRateLimitEnable, common.GlobalStaticRateLimitNum, common.GlobalStaticRateLimitDuration = previousStaticEnable, previousStaticNum, previousStaticDuration
	})
	common.GlobalWebRateLimitEnable, common.GlobalWebRateLimitNum, common.GlobalWebRateLimitDuration = true, 2, 41
	common.GlobalStaticRateLimitNum, common.GlobalStaticRateLimitDuration = 2, 43

	frontendDir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(frontendDir, "static", "js"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(frontendDir, "static", "js", "app.js"), []byte("app"), 0o644))
	frontendFS := static.LocalFile(frontendDir, false)

	const clientIP = "192.0.2.70"
	const remoteAddr = clientIP + ":12345"

	t.Run("static limiter disabled by default", func(t *testing.T) {
		redisServer, _ := useRateLimitMiniRedis(t)
		common.GlobalStaticRateLimitEnable = false
		router := gin.New()
		require.NoError(t, router.SetTrustedProxies(nil))
		router.NoRoute(GlobalWebRateLimit(frontendFS), func(c *gin.Context) { c.Status(http.StatusNoContent) })

		for range 5 {
			assert.Equal(t, http.StatusNoContent, performRateLimitRequest(router, "/static/js/app.js", remoteAddr).Code)
		}
		assert.Equal(t, http.StatusNoContent, performRateLimitRequest(router, "/channels", remoteAddr).Code)
		assert.Equal(t, http.StatusNoContent, performRateLimitRequest(router, "/static/js/missing.js", remoteAddr).Code)
		pageResponse := performRateLimitRequest(router, "/channels", remoteAddr)
		assert.Equal(t, http.StatusTooManyRequests, pageResponse.Code)
		assert.Equal(t, "41", pageResponse.Header().Get("Retry-After"))

		webCount, err := redisServer.Get(redisIPRateLimitKey("GW", clientIP))
		require.NoError(t, err)
		assert.Equal(t, "3", webCount)
		assert.False(t, redisServer.Exists(redisIPRateLimitKey("GS", clientIP)))
	})

	t.Run("static limiter enabled uses its own bucket", func(t *testing.T) {
		redisServer, _ := useRateLimitMiniRedis(t)
		common.GlobalStaticRateLimitEnable = true
		router := gin.New()
		require.NoError(t, router.SetTrustedProxies(nil))
		router.NoRoute(GlobalWebRateLimit(frontendFS), func(c *gin.Context) { c.Status(http.StatusNoContent) })

		assert.Equal(t, http.StatusNoContent, performRateLimitRequest(router, "/static/js/app.js", remoteAddr).Code)
		assert.Equal(t, http.StatusNoContent, performRateLimitRequest(router, "/static/js/app.js", remoteAddr).Code)
		staticResponse := performRateLimitRequest(router, "/static/js/app.js", remoteAddr)
		assert.Equal(t, http.StatusTooManyRequests, staticResponse.Code)
		assert.Equal(t, "43", staticResponse.Header().Get("Retry-After"))
		assert.Equal(t, http.StatusNoContent, performRateLimitRequest(router, "/channels", remoteAddr).Code)

		staticCount, err := redisServer.Get(redisIPRateLimitKey("GS", clientIP))
		require.NoError(t, err)
		assert.Equal(t, "3", staticCount)
		webCount, err := redisServer.Get(redisIPRateLimitKey("GW", clientIP))
		require.NoError(t, err)
		assert.Equal(t, "1", webCount)
	})
}

func TestAuthenticatedAdminsAreExemptFromConsoleRateLimits(t *testing.T) {
	gin.SetMode(gin.TestMode)
	previousEnabled, previousNum, previousDuration, previousRedis := common.CriticalRateLimitEnable, common.CriticalRateLimitNum, common.CriticalRateLimitDuration, common.RedisEnabled
	previousGAEnable, previousGANum, previousGADuration := common.GlobalApiRateLimitEnable, common.GlobalApiRateLimitNum, common.GlobalApiRateLimitDuration
	previousSearchEnable, previousSearchNum, previousSearchDuration := common.SearchRateLimitEnable, common.SearchRateLimitNum, common.SearchRateLimitDuration
	common.CriticalRateLimitEnable, common.CriticalRateLimitNum, common.CriticalRateLimitDuration = true, 1, 47
	common.GlobalApiRateLimitEnable, common.GlobalApiRateLimitNum, common.GlobalApiRateLimitDuration = true, 1, 47
	common.SearchRateLimitEnable, common.SearchRateLimitNum, common.SearchRateLimitDuration = true, 1, 47
	t.Cleanup(func() {
		common.CriticalRateLimitEnable, common.CriticalRateLimitNum, common.CriticalRateLimitDuration, common.RedisEnabled = previousEnabled, previousNum, previousDuration, previousRedis
		common.GlobalApiRateLimitEnable, common.GlobalApiRateLimitNum, common.GlobalApiRateLimitDuration = previousGAEnable, previousGANum, previousGADuration
		common.SearchRateLimitEnable, common.SearchRateLimitNum, common.SearchRateLimitDuration = previousSearchEnable, previousSearchNum, previousSearchDuration
	})
	for _, redisEnabled := range []bool{false, true} {
		t.Run(fmt.Sprintf("redis=%t", redisEnabled), func(t *testing.T) {
			common.RedisEnabled = redisEnabled
			if redisEnabled {
				useRateLimitMiniRedis(t)
			}
			admin := func(c *gin.Context) {
				c.Set("id", 4242)
				c.Set("role", common.RoleAdminUser)
			}
			user := func(c *gin.Context) {
				c.Set("id", 5252)
				c.Set("role", common.RoleCommonUser)
			}
			noContent := func(c *gin.Context) { c.Status(http.StatusNoContent) }
			engine := gin.New()
			require.NoError(t, engine.SetTrustedProxies(nil))
			// One route per protected surface, each behind its own bucket.
			engine.GET("/panel", admin, GlobalAPIRateLimit(), CriticalRateLimit(), UserCriticalRateLimit("access-token"), noContent)
			engine.GET("/search", admin, GlobalAPIRateLimit(), SearchRateLimit(), noContent)
			engine.GET("/verification", admin, GlobalAPIRateLimit(), EmailVerificationRateLimit(), noContent)
			engine.GET("/user-panel", user, GlobalAPIRateLimit(), CriticalRateLimit(), noContent)
			engine.POST("/refresh", SessionCookieOriginGuard(), CriticalRateLimitFor(CriticalScopeRefresh), noContent)
			engine.GET("/relay", func(c *gin.Context) {
				c.Set("id", 4242)
				c.Set("role", common.RoleAdminUser)
				c.Set("token_id", 9)
				c.Set(RouteTagKey, "relay")
				c.Next()
			}, GlobalAPIRateLimit(), CriticalRateLimit(), SearchRateLimit(), noContent)

			for attempt := range 200 {
				for _, path := range []string{"/panel", "/search", "/verification"} {
					response := performRateLimitRequest(engine, path, "192.0.2.9:12345")
					require.Equal(t, http.StatusNoContent, response.Code, "%s admin attempt %d", path, attempt+1)
				}
				response := performRateLimitRequest(engine, "/user-panel", "192.0.2.9:12345")
				require.Equal(t, http.StatusNoContent, response.Code, "ordinary user console panel attempt %d", attempt+1)
			}
			for attempt := range 2 {
				response := performRateLimitRequest(engine, "/relay", "192.0.2.9:12345")
				if attempt == 0 {
					require.Equal(t, http.StatusNoContent, response.Code)
					continue
				}
				require.Equal(t, http.StatusTooManyRequests, response.Code, "admin-owned relay tokens keep /v1 limits")
			}
		})
	}
}

func TestLoginAttemptRateLimitCountsOnlyRejectedCredentials(t *testing.T) {
	gin.SetMode(gin.TestMode)
	previousEnabled, previousNum, previousDuration, previousRedis := common.CriticalRateLimitEnable, common.CriticalRateLimitNum, common.CriticalRateLimitDuration, common.RedisEnabled
	common.CriticalRateLimitEnable, common.CriticalRateLimitNum, common.CriticalRateLimitDuration = true, 3, 47
	t.Cleanup(func() {
		common.CriticalRateLimitEnable, common.CriticalRateLimitNum, common.CriticalRateLimitDuration, common.RedisEnabled = previousEnabled, previousNum, previousDuration, previousRedis
	})
	for _, redisEnabled := range []bool{false, true} {
		t.Run(fmt.Sprintf("redis=%t", redisEnabled), func(t *testing.T) {
			common.RedisEnabled = redisEnabled
			if redisEnabled {
				useRateLimitMiniRedis(t)
			}
			engine := gin.New()
			require.NoError(t, engine.SetTrustedProxies(nil))
			engine.POST("/login", LoginAttemptRateLimit(), func(c *gin.Context) {
				var request struct {
					Username string `json:"username"`
					Password string `json:"password"`
				}
				_ = common.DecodeJson(c.Request.Body, &request)
				if request.Password == "correct" {
					common.ApiSuccess(c, gin.H{})
					return
				}
				MarkLoginAttemptFailed(c)
				common.ApiErrorT(c, "Username or password is incorrect, or user has been banned")
			})
			login := func(ip, username, password string) *httptest.ResponseRecorder {
				request := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(fmt.Sprintf(`{"username":%q,"password":%q}`, username, password)))
				request.RemoteAddr = ip + ":12345"
				request.Header.Set("Content-Type", "application/json")
				recorder := httptest.NewRecorder()
				engine.ServeHTTP(recorder, request)
				return recorder
			}
			status := func(recorder *httptest.ResponseRecorder) int {
				var body struct {
					Success bool `json:"success"`
				}
				_ = common.Unmarshal(recorder.Body.Bytes(), &body)
				if body.Success {
					return http.StatusOK
				}
				if recorder.Code == http.StatusOK {
					return http.StatusUnauthorized
				}
				return recorder.Code
			}
			// Successful sign-ins never spend the IP or account allowance.
			for range 20 {
				require.Equal(t, http.StatusOK, status(login("192.0.2.10", "alice", "correct")))
			}
			// Failed credentials are counted by IP and by account.
			for attempt := range 3 {
				require.Equal(t, http.StatusUnauthorized, status(login("192.0.2.10", "alice", "wrong")), "failure %d", attempt+1)
			}
			require.Equal(t, http.StatusTooManyRequests, login("192.0.2.10", "alice", "correct").Code, "the IP bucket blocks after three failures")
			// A different IP still hits the exhausted account bucket.
			require.Equal(t, http.StatusTooManyRequests, login("192.0.2.11", "alice", "correct").Code, "the account bucket blocks after three failures")
			// Another account from a fresh IP is unaffected.
			require.Equal(t, http.StatusOK, status(login("192.0.2.12", "bob", "correct")))
			// An admin signed in on the console is not locked by other users' failures.
			engine.GET("/admin-login-check", func(c *gin.Context) {
				c.Set("id", 4242)
				c.Set("role", common.RoleAdminUser)
			}, LoginAttemptRateLimit(), func(c *gin.Context) {
				MarkLoginAttemptFailed(c)
				common.ApiErrorT(c, "Username or password is incorrect, or user has been banned")
			})
			response := performRateLimitRequest(engine, "/admin-login-check", "192.0.2.10:12345")
			require.NotEqual(t, http.StatusTooManyRequests, response.Code, "admin console session keeps the login bucket exempt")
		})
	}
}

func TestPreAuthRateLimitAbortsBeforeHandlerAndPreservesStreaming(t *testing.T) {
	gin.SetMode(gin.TestMode)
	previousEnabled, previousNum, previousDuration, previousRedis := common.CriticalRateLimitEnable, common.CriticalRateLimitNum, common.CriticalRateLimitDuration, common.RedisEnabled
	previousGAEnable, previousGANum, previousGADuration := common.GlobalApiRateLimitEnable, common.GlobalApiRateLimitNum, common.GlobalApiRateLimitDuration
	common.CriticalRateLimitEnable, common.CriticalRateLimitNum, common.CriticalRateLimitDuration = true, 1, 47
	common.GlobalApiRateLimitEnable, common.GlobalApiRateLimitNum, common.GlobalApiRateLimitDuration = true, 1, 47
	common.RedisEnabled = false
	t.Cleanup(func() {
		common.CriticalRateLimitEnable, common.CriticalRateLimitNum, common.CriticalRateLimitDuration, common.RedisEnabled = previousEnabled, previousNum, previousDuration, previousRedis
		common.GlobalApiRateLimitEnable, common.GlobalApiRateLimitNum, common.GlobalApiRateLimitDuration = previousGAEnable, previousGANum, previousGADuration
	})

	registerCalls := 0
	engine := gin.New()
	require.NoError(t, engine.SetTrustedProxies(nil))
	engine.POST("/register", CriticalRateLimitFor(CriticalScopeRegistration), func(c *gin.Context) {
		registerCalls++
		c.Status(http.StatusCreated)
	})
	engine.GET("/admin-stream", func(c *gin.Context) {
		c.Set("id", 4242)
		c.Set("role", common.RoleAdminUser)
	}, GlobalAPIRateLimit(), func(c *gin.Context) {
		c.Header("Content-Type", "text/event-stream")
		_, _ = c.Writer.WriteString("data: ping\n\n")
		c.Writer.Flush()
	})

	ip := fmt.Sprintf("198.18.99.%d:12345", criticalRateLimitTestIPs.Add(1))
	req1 := httptest.NewRequest(http.MethodPost, "/register", nil)
	req1.RemoteAddr = ip
	rec1 := httptest.NewRecorder()
	engine.ServeHTTP(rec1, req1)
	require.Equal(t, http.StatusCreated, rec1.Code)
	require.Equal(t, 1, registerCalls)

	req2 := httptest.NewRequest(http.MethodPost, "/register", nil)
	req2.RemoteAddr = ip
	rec2 := httptest.NewRecorder()
	engine.ServeHTTP(rec2, req2)
	require.Equal(t, http.StatusTooManyRequests, rec2.Code)
	assert.Equal(t, 1, registerCalls, "rate-limited anonymous request must never execute the registration handler")

	streamRec := performRateLimitRequest(engine, "/admin-stream", ip)
	require.Equal(t, http.StatusOK, streamRec.Code)
	assert.True(t, streamRec.Flushed, "GlobalAPIRateLimit must not swallow Flush() on SSE streams")
	assert.Contains(t, streamRec.Body.String(), "data: ping")
}
