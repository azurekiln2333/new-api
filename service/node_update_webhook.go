package service

import (
	"net/url"
	"os"
	"strings"
)

// Node update webhook environment variables. The manual updater target is
// configured exclusively from the node's own process environment: the console
// never accepts, stores, returns or logs the URL or the token.
const (
	NodeUpdateWebhookURLEnv   = "NODE_UPDATE_WEBHOOK_URL"
	NodeUpdateWebhookTokenEnv = "NODE_UPDATE_WEBHOOK_TOKEN"
)

// NodeUpdateWebhookConfig is the validated, server-side-only update webhook
// configuration of this node. Its values are never serialized into heartbeat
// payloads, API responses, task state or logs.
type NodeUpdateWebhookConfig struct {
	endpoint *url.URL
	token    string
}

// Configured reports whether this node can be updated manually.
func (config NodeUpdateWebhookConfig) Configured() bool {
	return config.endpoint != nil
}

// ParseNodeUpdateWebhookConfig validates a webhook endpoint and token read from
// the node environment. Only http/https URLs with a non-empty host are accepted.
// Private, loopback and Docker-bridge hosts are intentionally allowed because
// the updater is host-local; SSRF is prevented by locking the target to server
// environment instead of request data.
func ParseNodeUpdateWebhookConfig(rawURL string, token string) (NodeUpdateWebhookConfig, bool) {
	rawURL = strings.TrimSpace(rawURL)
	token = strings.TrimSpace(token)
	if rawURL == "" || token == "" {
		return NodeUpdateWebhookConfig{}, false
	}
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return NodeUpdateWebhookConfig{}, false
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "http" && scheme != "https" {
		return NodeUpdateWebhookConfig{}, false
	}
	if parsed.Host == "" || parsed.Hostname() == "" {
		return NodeUpdateWebhookConfig{}, false
	}
	if parsed.User != nil {
		// Credentials belong in the token, never embedded in the URL.
		return NodeUpdateWebhookConfig{}, false
	}
	return NodeUpdateWebhookConfig{endpoint: parsed, token: token}, true
}

// LoadNodeUpdateWebhookConfig reads this node's update webhook configuration
// from the process environment at call time.
func LoadNodeUpdateWebhookConfig() NodeUpdateWebhookConfig {
	config, _ := ParseNodeUpdateWebhookConfig(
		os.Getenv(NodeUpdateWebhookURLEnv),
		os.Getenv(NodeUpdateWebhookTokenEnv),
	)
	return config
}

// NodeUpdateCapable reports whether this node has a valid manual updater
// configured. It never reveals the endpoint or the token.
func NodeUpdateCapable() bool {
	return LoadNodeUpdateWebhookConfig().Configured()
}
