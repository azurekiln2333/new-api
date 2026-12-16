package middleware

import (
	"crypto/sha256"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
)

// relayApiDisabledDenyTTL bounds the anti-amplification memory that keeps a
// denied non-admin request from repeating the credential lookup. Admin and
// Root tokens are never cached so revocation takes effect immediately.
const (
	relayApiDisabledDenyTTL        = 5 * time.Second
	relayApiDisabledDenyMaxEntries = 20000
)

type relayApiDenyEntry struct {
	expiresAt time.Time
	digest    [16]byte
}

type relayApiDenyCache struct {
	mu      sync.Mutex
	entries map[[16]byte]relayApiDenyEntry
	order   [][16]byte
}

var (
	relayApiDeny = &relayApiDenyCache{entries: make(map[[16]byte]relayApiDenyEntry)}
	// relayApiSwitchGeneration is bumped whenever the switch is turned on so a
	// deny decision made while disabled cannot outlive the toggle.
	relayApiSwitchGeneration atomic.Uint64
	relayApiSwitchWasEnabled atomic.Bool
)

func relayApiDisabledMessage(c *gin.Context) string {
	message := model.CurrentRequestPolicy().RelayApiDisabledMessage
	if message == "" {
		return i18n.T(c, "API service is temporarily unavailable for maintenance")
	}
	return message
}

// ResetRelayApiGateCache clears the bounded deny cache and resets toggle
// tracking. Tests and a switch transition call it.
func ResetRelayApiGateCache() {
	relayApiDeny.mu.Lock()
	relayApiDeny.entries = make(map[[16]byte]relayApiDenyEntry)
	relayApiDeny.order = nil
	relayApiDeny.mu.Unlock()
}

// relayApiGateEnabled reads the lock-free atomic snapshot. Switching from
// enabled to disabled is a no-op; switching back to enabled clears the cache in
// the same publication step so a request right after re-enable passes through.
func relayApiGateEnabled() bool {
	enabled := model.CurrentRequestPolicy().RelayApiEnabled
	if !enabled {
		relayApiSwitchWasEnabled.Store(false)
		return false
	}
	if relayApiSwitchWasEnabled.CompareAndSwap(false, true) {
		relayApiSwitchGeneration.Add(1)
		ResetRelayApiGateCache()
	}
	return true
}

func relayApiDenyDigest(secret string) [16]byte {
	sum := sha256.Sum256([]byte("relay-api-deny:" + secret))
	var digest [16]byte
	copy(digest[:], sum[:16])
	return digest
}

func relayApiDenyCached(digest [16]byte) bool {
	now := time.Now()
	relayApiDeny.mu.Lock()
	defer relayApiDeny.mu.Unlock()
	entry, exists := relayApiDeny.entries[digest]
	if !exists {
		return false
	}
	if !now.Before(entry.expiresAt) {
		delete(relayApiDeny.entries, digest)
		return false
	}
	return true
}

func relayApiDenyRemember(digest [16]byte, now time.Time) {
	relayApiDeny.mu.Lock()
	defer relayApiDeny.mu.Unlock()
	if _, exists := relayApiDeny.entries[digest]; exists {
		relayApiDeny.entries[digest] = relayApiDenyEntry{expiresAt: now.Add(relayApiDisabledDenyTTL), digest: digest}
		return
	}
	if len(relayApiDeny.entries) >= relayApiDisabledDenyMaxEntries {
		// Evict expired entries first, then the oldest recorded key.
		for key, entry := range relayApiDeny.entries {
			if !now.Before(entry.expiresAt) {
				delete(relayApiDeny.entries, key)
			}
		}
		for len(relayApiDeny.entries) >= relayApiDisabledDenyMaxEntries && len(relayApiDeny.order) > 0 {
			oldest := relayApiDeny.order[0]
			relayApiDeny.order = relayApiDeny.order[1:]
			delete(relayApiDeny.entries, oldest)
		}
	}
	relayApiDeny.entries[digest] = relayApiDenyEntry{expiresAt: now.Add(relayApiDisabledDenyTTL), digest: digest}
	relayApiDeny.order = append(relayApiDeny.order, digest)
}

// extractRelayCredential returns the normalized API token key presented on
// the request without touching the database, Redis or the request body. It
// matches TokenAuth's header, query, WebSocket subprotocol, "sk-" prefix, and
// "-<channelID>" suffix handling.
func extractRelayCredential(c *gin.Context) string {
	raw := strings.TrimSpace(c.GetHeader("Authorization"))
	if raw != "" {
		if strings.HasPrefix(strings.ToLower(raw), "bearer ") {
			raw = strings.TrimSpace(raw[len("bearer "):])
		}
	}
	if raw == "" || raw == "midjourney-proxy" {
		if mj := strings.TrimSpace(c.GetHeader("mj-api-secret")); mj != "" {
			if strings.HasPrefix(strings.ToLower(mj), "bearer ") {
				mj = strings.TrimSpace(mj[len("bearer "):])
			}
			raw = mj
		}
	}
	if raw == "" {
		if key := strings.TrimSpace(c.GetHeader("x-api-key")); key != "" {
			raw = key
		} else if key := strings.TrimSpace(c.GetHeader("x-goog-api-key")); key != "" {
			raw = key
		} else if key := strings.TrimSpace(c.Query("key")); key != "" {
			raw = key
		} else if wsProto := c.GetHeader("Sec-WebSocket-Protocol"); wsProto != "" {
			for part := range strings.SplitSeq(wsProto, ",") {
				trimmed := strings.TrimSpace(part)
				if key, ok := strings.CutPrefix(trimmed, "openai-insecure-api-key."); ok && key != "" {
					raw = key
					break
				}
			}
		}
	}
	if raw == "" {
		return ""
	}
	raw = strings.TrimPrefix(raw, "sk-")
	key, _, _ := strings.Cut(raw, "-")
	return key
}

// isAdminCredential reports whether the presented credential belongs to an
// enabled administrator or Root user. It only runs once the master switch is
// off; its result is never cached so revocation or disable takes effect on the
// next request. The check reads through the same token/user lookup TokenAuth
// uses, never client-supplied role headers.
func isAdminCredential(key string) bool {
	if key == "" || model.DB == nil {
		return false
	}
	token, err := model.ValidateUserToken(key)
	if err != nil || token == nil {
		return false
	}
	user, err := model.GetUserCache(token.UserId)
	if err != nil || user == nil {
		return false
	}
	if user.Status != common.UserStatusEnabled {
		return false
	}
	return user.Role >= common.RoleAdminUser
}

func writeRelayApiDisabled(c *gin.Context) {
	message := relayApiDisabledMessage(c)
	fullMessage := common.MessageWithRequestId(message, c.GetString(common.RequestIdKey))
	if strings.HasPrefix(c.Request.URL.Path, "/v1/messages") {
		c.JSON(http.StatusServiceUnavailable, gin.H{
			"type": "error",
			"error": gin.H{
				"type":    "overloaded_error",
				"message": fullMessage,
				"code":    "relay_api_disabled",
			},
		})
		c.Abort()
		return
	}
	c.JSON(http.StatusServiceUnavailable, gin.H{
		"error": gin.H{
			"message": fullMessage,
			"type":    "new_api_error",
			"code":    "relay_api_disabled",
		},
	})
	c.Abort()
}

// RelayApiGate is the external API master switch. When the switch is on it is
// a single lock-free atomic read. When off, requests without a credential are
// rejected immediately; non-admin credentials are denied through a bounded
// sha256-keyed 5s deny cache so retry storms never reach the token lookup
// repeatedly; valid and enabled admin/Root tokens pass through to TokenAuth.
// It never reads the request body and never enters channel distribution.
func RelayApiGate() gin.HandlerFunc {
	return func(c *gin.Context) {
		if relayApiGateEnabled() {
			c.Next()
			return
		}
		key := extractRelayCredential(c)
		if key == "" {
			writeRelayApiDisabled(c)
			return
		}
		digest := relayApiDenyDigest(key)
		now := time.Now()
		if relayApiDenyCached(digest) {
			writeRelayApiDisabled(c)
			return
		}
		if isAdminCredential(key) {
			c.Next()
			return
		}
		relayApiDenyRemember(digest, now)
		writeRelayApiDisabled(c)
	}
}
