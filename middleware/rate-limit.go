package middleware

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-contrib/static"
	"github.com/gin-gonic/gin"
)

const redisRateLimitNamespace = "rateLimit:v2"
const rateLimitSPAFallbackKey = "rate_limit_spa_fallback"

const rateLimitedPage = `<!doctype html>
<html lang="zh-CN">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<title>请求过多 / Too many requests</title>
<style>
:root{color-scheme:light dark;--bg:#fff;--fg:#171717;--muted:#525252;--border:#ddd;--error:#b42318}
@media(prefers-color-scheme:dark){:root{--bg:#262626;--fg:#f5f5f5;--muted:#ccc;--border:#525252;--error:#fda29b}}
*{box-sizing:border-box}body{margin:0;min-height:100vh;padding:1.5rem;display:grid;place-items:center;background:var(--bg);color:var(--fg);font:16px/1.6 system-ui,sans-serif}
main{max-width:36rem;padding:2rem;text-align:center;border:1px solid var(--border);border-radius:1rem}svg{width:3rem;height:3rem;color:var(--error)}h1{font-size:1.5rem}p{color:var(--muted)}button{padding:.65rem 1.25rem;border:1px solid var(--border);border-radius:.5rem;background:var(--fg);color:var(--bg);font:inherit;cursor:pointer}button:focus-visible{outline:2px solid var(--fg);outline-offset:4px}
</style>
</head>
<body><main>
<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" aria-hidden="true"><circle cx="12" cy="12" r="10"/><path d="M12 7v6m0 4h.01"/></svg>
<h1>请求过多 / Too many requests</h1>
<p>%s</p>
<button type="button" onclick="location.reload()">重试 / Retry</button>
</main></body></html>`

// Redis rate limiting intentionally uses a fixed window. The single Lua script
// makes increment, expiry, and the limit decision atomic, while retaining the
// simple fixed-window behavior: traffic at a window boundary can burst up to
// twice the configured limit. Do not replace this with a sliding-window ZSET
// unless that externally visible behavior is intentionally changed.
const redisFixedWindowScript = `
local count = redis.call('INCR', KEYS[1])
if count == 1 then
  redis.call('EXPIRE', KEYS[1], ARGV[2])
end
local ttl = redis.call('TTL', KEYS[1])
if ttl < 0 then
  redis.call('EXPIRE', KEYS[1], ARGV[2])
  ttl = redis.call('TTL', KEYS[1])
end
if count > tonumber(ARGV[1]) then
  return {0, count, ttl}
end
return {1, count, ttl}
`

// statusClientClosedRequest is the nginx convention for a request the client
// abandoned before the server responded. It is never seen by the client and
// only keeps access logs from counting the abort as a server error.
const statusClientClosedRequest = 499

var inMemoryRateLimiter common.InMemoryRateLimiter

// requestCanceledByClient reports whether a Redis rate limit failure was caused
// by the client closing its request. A deadline or any other Redis failure is
// still a server error, so the limiter keeps failing closed for those.
func requestCanceledByClient(c *gin.Context, err error) bool {
	return errors.Is(err, context.Canceled) && errors.Is(c.Request.Context().Err(), context.Canceled)
}

var defNext = func(c *gin.Context) {
	c.Next()
}

func redisIPRateLimitKey(mark string, clientIP string) string {
	return fmt.Sprintf("%s:ip:%s:%s", redisRateLimitNamespace, mark, clientIP)
}

func redisUserRateLimitKey(mark string, userID int) string {
	return fmt.Sprintf("%s:user:%s:%d", redisRateLimitNamespace, mark, userID)
}

func redisReplyInteger(value any) (int64, error) {
	switch typed := value.(type) {
	case int64:
		return typed, nil
	case string:
		return strconv.ParseInt(typed, 10, 64)
	case []byte:
		return strconv.ParseInt(string(typed), 10, 64)
	default:
		return 0, fmt.Errorf("unexpected Redis integer reply type %T", value)
	}
}

func redisFixedWindowTake(ctx context.Context, key string, maxRequestNum int, duration int64) (bool, int64, int64, error) {
	if common.RDB == nil {
		return false, 0, 0, errors.New("Redis client is not initialized")
	}
	if key == "" {
		return false, 0, 0, errors.New("rate limit key is empty")
	}
	if maxRequestNum <= 0 {
		return false, 0, 0, errors.New("rate limit maximum must be positive")
	}
	if duration <= 0 {
		return false, 0, 0, errors.New("rate limit duration must be positive")
	}

	values, err := common.RDB.Eval(
		ctx,
		redisFixedWindowScript,
		[]string{key},
		maxRequestNum,
		duration,
	).Slice()
	if err != nil {
		return false, 0, 0, err
	}
	if len(values) != 3 {
		return false, 0, 0, fmt.Errorf("unexpected Redis rate limit reply length %d", len(values))
	}

	allowedValue, err := redisReplyInteger(values[0])
	if err != nil {
		return false, 0, 0, err
	}
	count, err := redisReplyInteger(values[1])
	if err != nil {
		return false, 0, 0, err
	}
	ttlSeconds, err := redisReplyInteger(values[2])
	if err != nil {
		return false, 0, 0, err
	}

	return allowedValue == 1, count, ttlSeconds, nil
}

// rateLimitBypassRole reports whether the request is an authenticated console
// administrator or root. The role comes only from the server-side auth
// context written by UserAuth/AdminAuth/RootAuth/TryUserAuth. Relay tokens
// keep their bucket: TokenAuth writes the token owner's id and the relay
// route tag, so a relay request is never treated as a console admin. API-key
// credentials on console routes (TokenAuthReadOnly, which also sets token_id
// without writing the owner's role) likewise never qualify: they carry a
// token_id, and their role is never part of the dashboard auth context.
func rateLimitBypassRole(c *gin.Context) bool {
	if c.GetInt("id") <= 0 {
		return false
	}
	if c.GetString(RouteTagKey) == "relay" || c.GetInt("token_id") > 0 {
		return false
	}
	role := c.GetInt("role")
	if !common.IsAdminRole(role) {
		return false
	}
	return true
}

func redisRateLimiter(c *gin.Context, maxRequestNum int, duration int64, mark string) {
	allowed, _, ttlSeconds, err := redisFixedWindowTake(
		c.Request.Context(),
		redisIPRateLimitKey(mark, c.ClientIP()),
		maxRequestNum,
		duration,
	)
	if err != nil {
		if requestCanceledByClient(c, err) {
			c.AbortWithStatus(statusClientClosedRequest)
			return
		}
		logger.LogError(c.Request.Context(), common.LogText("rate limit check failed (mark=%s): %v", mark, err))
		c.Status(http.StatusInternalServerError)
		c.Abort()
		return
	}
	if !allowed {
		writeRateLimited(c, ttlSeconds)
	}
}

func memoryRateLimiter(c *gin.Context, maxRequestNum int, duration int64, mark string) {
	key := mark + c.ClientIP()
	if !inMemoryRateLimiter.Request(key, maxRequestNum, duration) {
		writeRateLimited(c, duration)
		return
	}
}

// writeRateLimited rejects the request with 429 and a Retry-After hint so
// clients can back off instead of treating the rejection as a fatal error.
// The in-memory limiter cannot report the remaining window, so callers
// without a TTL pass the full window duration as a conservative upper bound.
func writeRateLimited(c *gin.Context, retryAfterSeconds int64) {
	if retryAfterSeconds > 0 {
		c.Header("Retry-After", strconv.FormatInt(retryAfterSeconds, 10))
	}
	method := c.Request.Method
	path := c.Request.URL.Path
	tag := c.GetString(RouteTagKey)
	isAPI := strings.HasPrefix(path, "/api") || strings.HasPrefix(path, "/v1") || strings.HasPrefix(path, "/assets") || (tag != "" && tag != "web")
	accept := strings.ToLower(c.GetHeader("Accept"))
	isNavigation := (method == http.MethodGet || method == http.MethodHead) && !isAPI &&
		(strings.Contains(accept, "text/html") || (c.GetBool(rateLimitSPAFallbackKey) && !strings.Contains(accept, "json")))
	if isNavigation {
		c.Header("Cache-Control", "no-store")
		if method == http.MethodHead {
			c.Header("Content-Type", "text/html; charset=utf-8")
			c.Status(http.StatusTooManyRequests)
		} else {
			message := "请稍后重试 / Please try again shortly."
			if retryAfterSeconds > 0 {
				message = fmt.Sprintf("请在 %d 秒后重试 / Please retry in %d seconds.", retryAfterSeconds, retryAfterSeconds)
			}
			c.Data(http.StatusTooManyRequests, "text/html; charset=utf-8", []byte(fmt.Sprintf(rateLimitedPage, message)))
		}
		c.Abort()
		return
	}
	common.ApiErrorStatus(c, http.StatusTooManyRequests, common.NewMessage("Too many requests"), gin.H{"code": "RATE_LIMIT_EXCEEDED"})
	c.Abort()
}

func rateLimitFactory(maxRequestNum int, duration int64, mark string) func(c *gin.Context) {
	if common.RedisEnabled {
		return func(c *gin.Context) {
			if rateLimitBypassRole(c) {
				c.Next()
				return
			}
			redisRateLimiter(c, maxRequestNum, duration, mark)
		}
	}
	// It's safe to call multi times.
	inMemoryRateLimiter.Init(common.RateLimitKeyExpirationDuration)
	return func(c *gin.Context) {
		if rateLimitBypassRole(c) {
			c.Next()
			return
		}
		memoryRateLimiter(c, maxRequestNum, duration, mark)
	}
}

// bufferedResponseWriter captures status, body and header mutations so a
// post-handler bucket decision never leaks partial output or headers into the
// committed response.
type bufferedResponseWriter struct {
	gin.ResponseWriter
	status int
	body   []byte
	header http.Header
}

func newBufferedResponseWriter(w gin.ResponseWriter) *bufferedResponseWriter {
	return &bufferedResponseWriter{ResponseWriter: w, header: make(http.Header)}
}

func (w *bufferedResponseWriter) Header() http.Header {
	return w.header
}

func (w *bufferedResponseWriter) WriteHeader(status int) {
	if w.status != 0 {
		return
	}
	w.status = status
}

func (w *bufferedResponseWriter) WriteHeaderNow() {}

func (w *bufferedResponseWriter) Write(data []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	w.body = append(w.body, data...)
	return len(data), nil
}

func (w *bufferedResponseWriter) WriteString(data string) (int, error) {
	return w.Write([]byte(data))
}

func (w *bufferedResponseWriter) Status() int {
	return w.status
}

func (w *bufferedResponseWriter) Size() int {
	return len(w.body)
}

func (w *bufferedResponseWriter) Written() bool {
	return w.status != 0
}

func (w *bufferedResponseWriter) Flush() {}

func (w *bufferedResponseWriter) commit() {
	if w.status == 0 {
		return
	}
	for key, values := range w.header {
		w.ResponseWriter.Header()[key] = values
	}
	w.ResponseWriter.WriteHeader(w.status)
	if len(w.body) > 0 {
		_, _ = w.ResponseWriter.Write(w.body)
	}
}

// peekConsoleSubject checks whether an incoming request carries a valid,
// enabled console session JWT or scoped personal access token BEFORE an
// unauthenticated IP limiter runs. Doing this ahead of the limiter lets
// authenticated console callers bypass IP buckets without wrapping c.Writer
// (preserving SSE Flush() and streaming downloads) and rejects rate-limited
// anonymous traffic BEFORE the handler executes (preventing side effects on
// rate-limited requests like /api/user/register).
//
// It never trusts client-supplied role claims and skips sk-* relay keys.
func peekConsoleSubject(c *gin.Context) (role int, ok bool) {
	if c.GetString(RouteTagKey) == "relay" || c.GetInt("token_id") > 0 {
		return 0, false
	}
	if c.GetInt("id") > 0 {
		return c.GetInt("role"), true
	}
	raw, hasAuth := authorizationToken(c.GetHeader("Authorization"))
	if !hasAuth || strings.HasPrefix(raw, "sk-") || model.DB == nil {
		return 0, false
	}
	user, _, credentialKind, err := classifyDashboardCredential(c)
	if err != nil || credentialKind == dashboardCredentialUnmatched || user == nil {
		return 0, false
	}
	if user.Status != common.UserStatusEnabled || !validUserInfo(user.Username, user.Role) {
		return 0, false
	}
	if credentialKind == dashboardCredentialPAT {
		lookup := requestAccessTokenLookup(c)
		if lookup == nil || !enforceAccessTokenRoute(c, lookup, false) {
			return 0, false
		}
	}
	return user.Role, true
}

func isAdminOrRootRole(role int) bool {
	return common.IsAdminRole(role)
}

// preAuthRateLimit runs an IP-keyed bucket mounted before authentication.
// Valid console callers (or admins only when adminOnly is true) are detected
// before rate limiting so their response writer is never buffered (keeping SSE
// Flush() intact), while rate-limited anonymous callers are rejected before
// the route handler ever runs.
func preAuthRateLimit(limit func(c *gin.Context), adminOnly bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		if _, started := c.Get(accessTokenAuditContextKey); !started {
			defer finishAccessTokenAudit(c)
		}
		if adminOnly {
			if rateLimitBypassRole(c) {
				c.Next()
				return
			}
			if role, ok := peekConsoleSubject(c); ok && isAdminOrRootRole(role) {
				c.Next()
				return
			}
		} else {
			if rateLimitConsoleSubject(c) {
				c.Next()
				return
			}
			if _, ok := peekConsoleSubject(c); ok {
				c.Next()
				return
			}
		}
		limit(c)
	}
}

// rateLimitConsoleSubject reports whether the request is a signed-in console
// account (any role) rather than an anonymous caller or a relay token. The
// shared per-IP console buckets exist to throttle anonymous traffic; a signed
// in user's own actions are bounded by the per-user buckets instead.
//
// A personal access token is a dashboard credential: UserAuth/TryUserAuth
// authenticate it as the owner and set their role, and it is not a token_id.
// Relay API keys and TokenAuthReadOnly keys carry token_id, so they keep
// their IP buckets and an admin-owned relay key never becomes a console
// subject.
func rateLimitConsoleSubject(c *gin.Context) bool {
	if rateLimitBypassRole(c) {
		return true
	}
	return c.GetInt("id") > 0 && c.GetInt("token_id") == 0 && c.GetString(RouteTagKey) != "relay"
}

// GlobalWebRateLimit limits dashboard pages and other fallback paths per IP.
// Files that exist in the frontend build count against a separate static
// limiter instead, so lazy-loaded chunks and icons do not use up the page
// budget. The static limiter is disabled by default.
func GlobalWebRateLimit(frontendFS static.ServeFileSystem) func(c *gin.Context) {
	webLimit := defNext
	if common.GlobalWebRateLimitEnable {
		webLimit = rateLimitFactory(common.GlobalWebRateLimitNum, common.GlobalWebRateLimitDuration, "GW")
	}
	staticLimit := defNext
	if common.GlobalStaticRateLimitEnable {
		staticLimit = rateLimitFactory(common.GlobalStaticRateLimitNum, common.GlobalStaticRateLimitDuration, "GS")
	}
	return func(c *gin.Context) {
		if frontendFS.Exists("/", c.Request.URL.Path) {
			staticLimit(c)
			return
		}
		// This is the same fallback that serves the SPA shell after the limiter.
		// API/relay prefixes and explicit JSON requests stay JSON in writeRateLimited.
		c.Set(rateLimitSPAFallbackKey, true)
		webLimit(c)
	}
}

// A master probes several instances from the same IP. Keep probes local to
// the receiving process so they never share the cluster's ordinary API quota.
func InstanceHealthRateLimit() gin.HandlerFunc {
	inMemoryRateLimiter.Init(common.RateLimitKeyExpirationDuration)
	mark := "instance-health:" + common.NodeName + ":"
	return preAuthRateLimit(func(c *gin.Context) {
		memoryRateLimiter(c, 10, 60, mark)
	}, true)
}

func GlobalAPIRateLimit() func(c *gin.Context) {
	if common.GlobalApiRateLimitEnable {
		return preAuthRateLimit(rateLimitFactory(common.GlobalApiRateLimitNum, common.GlobalApiRateLimitDuration, "GA"), false)
	}
	return defNext
}

// CriticalRateLimitScope is a closed set of server-selected business scopes.
// Never derive it from a URL, username, cookie, or other client input.
type CriticalRateLimitScope uint8

const (
	CriticalScopeLogin CriticalRateLimitScope = iota
	CriticalScopeRegistration
	CriticalScopeRefresh
	CriticalScopeLogout
	CriticalScopePanel
)

// CriticalRateLimit keeps existing panel actions together without spending the
// anonymous login, registration or session-maintenance allowances.
func CriticalRateLimit() gin.HandlerFunc {
	return CriticalRateLimitFor(CriticalScopePanel)
}

// CriticalRateLimitFor retains IP protection and the configured maximum/window
// for each business scope. All login alternatives must share CriticalScopeLogin.
func CriticalRateLimitFor(scope CriticalRateLimitScope) gin.HandlerFunc {
	var mark string
	switch scope {
	case CriticalScopeLogin:
		// Preserve live login counters during rollout rather than resetting
		// brute-force protection when the unrelated scopes are separated.
		mark = "CT"
	case CriticalScopeRegistration:
		mark = "CT:registration"
	case CriticalScopeRefresh:
		mark = "CT:session-refresh"
	case CriticalScopeLogout:
		mark = "CT:session-logout"
	case CriticalScopePanel:
		mark = "CT:panel"
	default:
		panic("invalid critical rate limit scope")
	}
	if common.CriticalRateLimitEnable {
		limit := rateLimitFactory(common.CriticalRateLimitNum, common.CriticalRateLimitDuration, mark)
		switch scope {
		case CriticalScopeLogin:
			// Login has its own failed-attempt bucket; see LoginAttemptRateLimit.
			return LoginAttemptRateLimit()
		case CriticalScopeRegistration:
			// Anonymous only: an administrator signed in is exempt, and
			// rate-limited anonymous calls abort before the handler runs.
			return preAuthRateLimit(limit, true)
		case CriticalScopeRefresh, CriticalScopeLogout:
			// Session maintenance runs on a timer in every open tab and is
			// already authenticated by the refresh cookie or access token. An
			// IP bucket here only locks out shared addresses, so this scope no
			// longer limits; revoked or invalid sessions are rejected by the
			// session check itself.
			return defNext
		case CriticalScopePanel:
			// Per-IP panel bucket only throttles anonymous traffic (e.g.
			// /api/ratio_config); signed-in console actions are bounded by
			// each account's own buckets and the administrator exemption.
			return func(c *gin.Context) {
				if rateLimitConsoleSubject(c) {
					c.Next()
					return
				}
				limit(c)
			}
		}
		return limit
	}
	return defNext
}

// InvitationValidationRateLimit secures the anonymous read-only invitation
// probe. It deliberately uses its own window instead of
// CriticalScopeRegistration: validating a code while filling the form must
// never spend the single submit allowance that /api/user/register shares. The
// limit is generous enough for a person correcting a typo and bounded enough
// that the endpoint cannot be used to load the database at will. Turning off
// the critical limiter leaves the probe unmetered like the other anonymous
// account routes.
const (
	invitationValidationRateLimitMark = "IV"
	invitationValidationMaxRequests   = 30
	invitationValidationDuration      = 60
)

func InvitationValidationRateLimit() gin.HandlerFunc {
	if !common.CriticalRateLimitEnable {
		return defNext
	}
	inMemoryRateLimiter.Init(common.RateLimitKeyExpirationDuration)
	limit := rateLimitFactory(invitationValidationMaxRequests, invitationValidationDuration, invitationValidationRateLimitMark)
	return func(c *gin.Context) {
		if rateLimitBypassRole(c) {
			c.Next()
			return
		}
		limit(c)
	}
}

func UserCriticalRateLimit(scope string) func(c *gin.Context) {
	if !common.CriticalRateLimitEnable {
		return defNext
	}
	return userRateLimitFactory(
		common.CriticalRateLimitNum,
		common.CriticalRateLimitDuration,
		"UC:"+scope,
	)
}

func DownloadRateLimit() func(c *gin.Context) {
	return rateLimitFactory(common.DownloadRateLimitNum, common.DownloadRateLimitDuration, "DW")
}

func UploadRateLimit() func(c *gin.Context) {
	return rateLimitFactory(common.UploadRateLimitNum, common.UploadRateLimitDuration, "UP")
}

// userRateLimitFactory creates a rate limiter keyed by authenticated user ID
// instead of client IP, making it resistant to proxy rotation attacks.
// Must be used AFTER authentication middleware (UserAuth).
func userRateLimitFactory(maxRequestNum int, duration int64, mark string) func(c *gin.Context) {
	if common.RedisEnabled {
		return func(c *gin.Context) {
			userID := c.GetInt("id")
			if userID == 0 {
				c.Status(http.StatusUnauthorized)
				c.Abort()
				return
			}
			if rateLimitBypassRole(c) {
				c.Next()
				return
			}
			userRedisRateLimiter(c, maxRequestNum, duration, redisUserRateLimitKey(mark, userID))
		}
	}
	// It's safe to call multi times.
	inMemoryRateLimiter.Init(common.RateLimitKeyExpirationDuration)
	return func(c *gin.Context) {
		userID := c.GetInt("id")
		if userID == 0 {
			c.Status(http.StatusUnauthorized)
			c.Abort()
			return
		}
		if rateLimitBypassRole(c) {
			c.Next()
			return
		}
		key := fmt.Sprintf("%s:user:%d", mark, userID)
		if !inMemoryRateLimiter.Request(key, maxRequestNum, duration) {
			writeRateLimited(c, duration)
			return
		}
	}
}

// userRedisRateLimiter is like redisRateLimiter but accepts a pre-built key
// (to support user-ID-based keys).
func userRedisRateLimiter(c *gin.Context, maxRequestNum int, duration int64, key string) {
	allowed, _, ttlSeconds, err := redisFixedWindowTake(c.Request.Context(), key, maxRequestNum, duration)
	if err != nil {
		if requestCanceledByClient(c, err) {
			c.AbortWithStatus(statusClientClosedRequest)
			return
		}
		logger.LogError(c.Request.Context(), common.LogText("rate limit check failed (key=%s): %v", key, err))
		c.Status(http.StatusInternalServerError)
		c.Abort()
		return
	}
	if !allowed {
		writeRateLimited(c, ttlSeconds)
	}
}

// SearchRateLimit returns a per-user rate limiter for search endpoints.
// Configurable via SEARCH_RATE_LIMIT_ENABLE / SEARCH_RATE_LIMIT / SEARCH_RATE_LIMIT_DURATION.
func SearchRateLimit() func(c *gin.Context) {
	if !common.SearchRateLimitEnable {
		return defNext
	}
	return userRateLimitFactory(common.SearchRateLimitNum, common.SearchRateLimitDuration, "SR")
}

// loginAttemptFailedKey records an explicit rejected-credential outcome. Only
// handlers that checked a credential call MarkLoginAttemptFailed; every other
// response (validation, OAuth redirect, configuration error, successful
// sign-in or challenge hand-out) leaves the login allowance untouched.
const loginAttemptFailedKey = "login_attempt_failed"

// MarkLoginAttemptFailed records that the request presented a rejected
// credential (wrong password, second-factor code, passkey assertion or reset
// token). The IP and account login allowances are charged for it.
func MarkLoginAttemptFailed(c *gin.Context) {
	c.Set(loginAttemptFailedKey, true)
}

// loginAttemptAccountKey derives the per-account failure bucket from the
// submitted account identifier. The identifier is never echoed in a response;
// the hash keeps the key free of raw usernames and email addresses.
func loginAttemptAccountKey(identifier string) string {
	digest := sha256.Sum256([]byte(strings.ToLower(strings.TrimSpace(identifier))))
	return "CT:account:" + hex.EncodeToString(digest[:16])
}

// loginRequestAccounts reads the account identifiers the login alternatives
// submit (username or email) without consuming the body the handler needs.
// It is best-effort: an unreadable body simply skips the account bucket while
// the IP bucket still applies.
func loginRequestAccounts(c *gin.Context) []string {
	if c.Request == nil || c.Request.Body == nil {
		return nil
	}
	originalBody := c.Request.Body
	body, err := io.ReadAll(io.LimitReader(originalBody, 64<<10))
	if err != nil {
		return nil
	}
	c.Request.Body = struct {
		io.Reader
		io.Closer
	}{
		Reader: io.MultiReader(bytes.NewReader(body), originalBody),
		Closer: originalBody,
	}
	var fields struct {
		Username string `json:"username"`
		Email    string `json:"email"`
	}
	if common.Unmarshal(body, &fields) != nil {
		return nil
	}
	var accounts []string
	for _, value := range []string{fields.Username, fields.Email} {
		if value = strings.TrimSpace(value); value != "" {
			accounts = append(accounts, value)
		}
	}
	return accounts
}

// loginAttemptExceeded reports whether a bucket is already exhausted without
// consuming an attempt, along with the remaining window for Retry-After.
func loginAttemptExceeded(ctx context.Context, key string, redisKey string, max int, duration int64) (bool, int64) {
	if common.RedisEnabled {
		value, err := common.RDB.Get(ctx, redisKey).Int()
		if err != nil {
			return false, duration
		}
		if value < max {
			return false, duration
		}
		ttl, err := common.RDB.TTL(ctx, redisKey).Result()
		if err != nil || ttl <= 0 {
			return true, duration
		}
		return true, int64(ttl.Seconds())
	}
	return inMemoryRateLimiter.Count(key, duration) >= max, duration
}

func chargeLoginAttempt(ctx context.Context, key string, redisKey string, max int, duration int64) (bool, int64) {
	if common.RedisEnabled {
		allowed, _, ttl, err := redisFixedWindowTake(ctx, redisKey, max, duration)
		if err != nil {
			logger.LogError(ctx, common.LogText("rate limit check failed (key=%s): %v", redisKey, err))
			return false, 0
		}
		return allowed, ttl
	}
	return inMemoryRateLimiter.Request(key, max, duration), duration
}

// LoginAttemptRateLimit protects the login, second-factor, passkey and password
// reset entry points with failed-attempt limits by IP and by account, as OWASP
// requires, without penalising successful sign-ins.
//
// Only a request whose handler called MarkLoginAttemptFailed spends an
// allowance. A successful login, a challenge hand-out, an OAuth redirect, a
// malformed body or a server error never does. When either the IP bucket
// (the historical CriticalScopeLogin key "CT") or the account bucket is
// already exhausted, the request is rejected before the credential is checked.
// A console administrator already signed in is exempt like every other bucket.
//
// /api/user/login and its alternatives are mounted anonymously; the account
// bucket is keyed by the submitted username/email, never by a request claim
// the client could choose to skip the bucket.
func LoginAttemptRateLimit() gin.HandlerFunc {
	if !common.CriticalRateLimitEnable {
		return defNext
	}
	max := common.CriticalRateLimitNum
	duration := common.CriticalRateLimitDuration
	inMemoryRateLimiter.Init(common.RateLimitKeyExpirationDuration)
	return func(c *gin.Context) {
		if _, started := c.Get(accessTokenAuditContextKey); !started {
			defer finishAccessTokenAudit(c)
		}
		if rateLimitBypassRole(c) {
			c.Next()
			return
		}
		if role, ok := peekConsoleSubject(c); ok && isAdminOrRootRole(role) {
			c.Next()
			return
		}
		ctx := c.Request.Context()
		accounts := loginRequestAccounts(c)
		ipKey := "CT" + c.ClientIP()
		ipRedisKey := redisIPRateLimitKey("CT", c.ClientIP())
		if exceeded, ttl := loginAttemptExceeded(ctx, ipKey, ipRedisKey, max, duration); exceeded {
			writeRateLimited(c, ttl)
			return
		}
		for _, account := range accounts {
			key := loginAttemptAccountKey(account)
			if exceeded, ttl := loginAttemptExceeded(ctx, key, redisRateLimitNamespace+":"+key, max, duration); exceeded {
				writeRateLimited(c, ttl)
				return
			}
		}
		capture := newBufferedResponseWriter(c.Writer)
		original := c.Writer
		c.Writer = capture
		c.Next()
		c.Writer = original
		if !rateLimitBypassRole(c) && c.GetBool(loginAttemptFailedKey) {
			allowed, ttl := chargeLoginAttempt(ctx, ipKey, ipRedisKey, max, duration)
			if !allowed {
				writeRateLimited(c, ttl)
				return
			}
			for _, account := range accounts {
				key := loginAttemptAccountKey(account)
				allowed, ttl := chargeLoginAttempt(ctx, key, redisRateLimitNamespace+":"+key, max, duration)
				if !allowed {
					writeRateLimited(c, ttl)
					return
				}
			}
		}
		capture.commit()
	}
}
