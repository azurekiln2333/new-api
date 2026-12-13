package service

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/system_setting"
)

var (
	ErrPublicKeyUsageChallenge            = errors.New("public key usage verification failed")
	ErrPublicKeyUsageChallengeUnavailable = errors.New("public key usage verification is unavailable")
)

// The relay's optional insecure TLS flag must never weaken challenge validation.
var publicKeyUsageChallengeClient = &http.Client{
	Timeout: 5 * time.Second,
	Transport: &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           (&net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		TLSHandshakeTimeout:   5 * time.Second,
		ResponseHeaderTimeout: 5 * time.Second,
		IdleConnTimeout:       30 * time.Second,
		MaxIdleConns:          4,
		MaxIdleConnsPerHost:   2,
		TLSClientConfig:       &tls.Config{MinVersion: tls.VersionTLS12},
	},
}

// PublicKeyUsageChallengeVerifier owns the external verification boundary.
// HTTPClient is injectable for a controlled external transport, never a bypass.
type PublicKeyUsageChallengeVerifier struct {
	HTTPClient *http.Client
	// DialContext replaces only the external network boundary. The production
	// TLS validation configuration remains intact (used by transport regressions).
	DialContext func(context.Context, string, string) (net.Conn, error)
}

var DefaultPublicKeyUsageChallengeVerifier = PublicKeyUsageChallengeVerifier{}

func (verifier PublicKeyUsageChallengeVerifier) Verify(ctx context.Context, token, clientIP string) error {
	if token == "" || len(token) > 1024 {
		return ErrPublicKeyUsageChallenge
	}
	bounded, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	input := url.Values{"secret": {common.TurnstileSecretKey}, "response": {token}, "remoteip": {clientIP}}
	request, err := http.NewRequestWithContext(bounded, http.MethodPost, "https://challenges.cloudflare.com/turnstile/v0/siteverify", strings.NewReader(input.Encode()))
	if err != nil {
		return ErrPublicKeyUsageChallengeUnavailable
	}
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	client := publicKeyUsageChallengeClient
	if verifier.HTTPClient != nil {
		client = verifier.HTTPClient
	} else if verifier.DialContext != nil {
		transport := publicKeyUsageChallengeClient.Transport.(*http.Transport).Clone()
		transport.Proxy = nil
		transport.DialContext = verifier.DialContext
		defer transport.CloseIdleConnections()
		clone := *publicKeyUsageChallengeClient
		clone.Transport = transport
		client = &clone
	}
	owned := *client
	owned.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	response, err := owned.Do(request)
	if err != nil {
		return ErrPublicKeyUsageChallengeUnavailable
	}
	defer response.Body.Close()
	payload, err := io.ReadAll(io.LimitReader(response.Body, 4097))
	if err != nil {
		return ErrPublicKeyUsageChallengeUnavailable
	}
	var result struct {
		Success  bool   `json:"success"`
		Hostname string `json:"hostname"`
		Action   string `json:"action"`
	}
	if response.StatusCode != http.StatusOK || len(payload) > 4096 || common.DecodeJsonBody(bytes.NewReader(payload), &result) != nil ||
		!result.Success || result.Action != "key_usage" {
		return ErrPublicKeyUsageChallenge
	}
	// Request Host and forwarded headers cannot add a trusted challenge domain.
	for _, origin := range system_setting.CORSAllowedOrigins() {
		parsed, err := url.Parse(origin)
		if err == nil && strings.EqualFold(parsed.Hostname(), result.Hostname) && result.Hostname != "" {
			return nil
		}
	}
	return ErrPublicKeyUsageChallenge
}
