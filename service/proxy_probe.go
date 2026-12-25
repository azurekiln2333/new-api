// Proxy probe behavior adapted from github.com/Wei-Shaw/sub2api.
// Copyright (c) 2026 Wesley Liddick
// SPDX-License-Identifier: LGPL-3.0-or-later
package service

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
)

var ErrManagedProxyUnavailable = errors.New("Account proxy is unavailable")

// Targets are injected only by server code/tests. Request JSON cannot select a
// probe destination, HTTP header, parser or expected response status.
type ProxyExitTarget struct {
	URL    string
	Parser string
}

type ProxyQualityTarget struct {
	Name            string
	URL             string
	AllowedStatuses []int
}

type ProxyProbeResult struct {
	Success     bool   `json:"success"`
	LatencyMs   int64  `json:"latency_ms"`
	ExitIP      string `json:"exit_ip"`
	Country     string `json:"country"`
	CountryCode string `json:"country_code"`
	Region      string `json:"region"`
	City        string `json:"city"`
	CheckedAt   int64  `json:"checked_at"`
	// FailureClass names why the proxy failed the test; empty on success.
	FailureClass string `json:"failure_class,omitempty"`
}

type ProxyQualityItem struct {
	Target     string `json:"target"`
	Status     string `json:"status"`
	HTTPStatus int    `json:"http_status"`
	LatencyMs  int64  `json:"latency_ms"`
	ErrorClass string `json:"error_class,omitempty"`
}

type ProxyQualityResult struct {
	ProxyID        int                `json:"proxy_id"`
	ExitIP         string             `json:"exit_ip"`
	Country        string             `json:"country"`
	CountryCode    string             `json:"country_code"`
	Score          int                `json:"score"`
	Grade          string             `json:"grade"`
	PassedCount    int                `json:"passed_count"`
	WarnCount      int                `json:"warn_count"`
	FailedCount    int                `json:"failed_count"`
	ChallengeCount int                `json:"challenge_count"`
	CheckedAt      int64              `json:"checked_at"`
	Items          []ProxyQualityItem `json:"items"`
}

type ProxyProbeError struct {
	Class string
}

func (*ProxyProbeError) Error() string { return "Proxy probe failed" }

const proxyProbeBodyLimit = 8 << 10

var proxyProbePermits = make(chan struct{}, 4)

// ProxyProber performs explicit management work outside database transactions.
// HTTP handlers enqueue work; they never call this on a relay request path.
type ProxyProber struct {
	ExitTargets    []ProxyExitTarget
	QualityTargets []ProxyQualityTarget
	// Server-owned transport seam for deterministic deadlines and controlled
	// controller probes. HTTP request data can never supply a factory.
	ClientFactory func(*model.Proxy) (*http.Client, error)
}

// NewManagedProxyHTTPClient never inherits channel TLS overrides, a cached
// credential-bearing proxy URL, or an environment proxy. Caller closes idle
// connections after the bounded operation. A missing proxy is never direct.
func NewManagedProxyHTTPClient(proxy *model.Proxy) (*http.Client, error) {
	if proxy == nil || proxy.Id <= 0 || proxy.Status != "active" || proxy.IsExpired(time.Now().Unix()) {
		return nil, ErrManagedProxyUnavailable
	}
	if proxy.NodeId != nil {
		if model.ReadyManagedProxy(context.Background(), proxy) != nil {
			return nil, ErrManagedProxyUnavailable
		}
		transport := &http.Transport{Proxy: nil, TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12},
			TLSHandshakeTimeout: 5 * time.Second, ResponseHeaderTimeout: 10 * time.Second, DisableKeepAlives: true, ForceAttemptHTTP2: false}
		owner := &managedListenerTransport{transport: transport, proxy: *proxy}
		transport.DialContext = owner.dial
		return &http.Client{Transport: owner, Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}, nil
	}
	password, err := proxy.OpenPassword()
	if err != nil {
		return nil, ErrManagedProxyUnavailable
	}
	defer clear(password)
	address := &url.URL{Scheme: proxy.Protocol, Host: net.JoinHostPort(proxy.Host, strconv.Itoa(proxy.Port))}
	if proxy.Username != "" || len(password) > 0 {
		address.User = url.UserPassword(proxy.Username, string(password))
	}
	transport := &http.Transport{
		DialContext:         (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		TLSClientConfig:     &tls.Config{MinVersion: tls.VersionTLS12},
		TLSHandshakeTimeout: 10 * time.Second, ResponseHeaderTimeout: 10 * time.Second,
		IdleConnTimeout: 30 * time.Second, MaxIdleConns: 4, MaxIdleConnsPerHost: 2, ForceAttemptHTTP2: true,
	}
	if configureProxyTransport(transport, address) != nil {
		return nil, ErrManagedProxyUnavailable
	}
	return &http.Client{
		Transport: transport, Timeout: 15 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}, nil
}

func (prober ProxyProber) Probe(ctx context.Context, proxy *model.Proxy) (*ProxyProbeResult, error) {
	if len(prober.ExitTargets) > 0 && !ProbeTargetsAllowed(prober.ExitTargets, nil) {
		return nil, &ProxyProbeError{Class: "configuration"}
	}
	callContext, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if err := callContext.Err(); err != nil {
		return nil, err
	}
	select {
	case proxyProbePermits <- struct{}{}:
		defer func() { <-proxyProbePermits }()
	case <-callContext.Done():
		return nil, callContext.Err()
	}
	factory := prober.ClientFactory
	if factory == nil {
		factory = NewManagedProxyHTTPClient
	}
	client, err := factory(proxy)
	if err != nil {
		return nil, ErrManagedProxyUnavailable
	}
	if client == nil {
		return nil, ErrManagedProxyUnavailable
	}
	defer client.CloseIdleConnections()
	return prober.probeExit(callContext, client)
}

func (prober ProxyProber) probeExit(ctx context.Context, client *http.Client) (*ProxyProbeResult, error) {
	targets := prober.ExitTargets
	if targets == nil {
		targets = []ProxyExitTarget{
			{URL: "http://ip-api.com/json/?lang=zh-CN", Parser: "ip-api"},
			{URL: "http://api64.ipify.org?format=json", Parser: "ipify"},
		}
	}
	var lastErr error = &ProxyProbeError{Class: "response"}
	for _, target := range targets {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, target.URL, nil)
		if err != nil || request.URL.User != nil || (request.URL.Scheme != "http" && request.URL.Scheme != "https") {
			return nil, &ProxyProbeError{Class: "configuration"}
		}
		request.Header.Set("Accept", "application/json")
		started := time.Now()
		response, err := client.Do(request)
		if err != nil {
			lastErr = &ProxyProbeError{Class: proxyProbeFailureClass(err)}
			continue
		}
		body, readErr := io.ReadAll(io.LimitReader(response.Body, proxyProbeBodyLimit+1))
		_ = response.Body.Close()
		if readErr != nil || len(body) > proxyProbeBodyLimit || response.StatusCode != http.StatusOK {
			clear(body)
			lastErr = &ProxyProbeError{Class: "response"}
			continue
		}
		var parsed struct {
			Status      string `json:"status"`
			Query       string `json:"query"`
			IP          string `json:"ip"`
			Country     string `json:"country"`
			CountryCode string `json:"countryCode"`
			Region      string `json:"region"`
			RegionName  string `json:"regionName"`
			City        string `json:"city"`
		}
		decodeErr := common.Unmarshal(body, &parsed)
		clear(body)
		ip := parsed.IP
		if target.Parser == "ip-api" {
			ip = parsed.Query
			if parsed.Status != "success" {
				decodeErr = errors.New("invalid probe status")
			}
		} else if target.Parser != "ipify" {
			return nil, &ProxyProbeError{Class: "configuration"}
		}
		address := net.ParseIP(ip)
		if decodeErr != nil || address == nil {
			lastErr = &ProxyProbeError{Class: "response"}
			continue
		}
		region := parsed.RegionName
		if region == "" {
			region = parsed.Region
		}
		if !utf8.ValidString(parsed.Country+parsed.CountryCode+region+parsed.City) ||
			utf8.RuneCountInString(parsed.Country) > 100 || len(parsed.CountryCode) > 8 ||
			utf8.RuneCountInString(region) > 100 || utf8.RuneCountInString(parsed.City) > 100 ||
			strings.ContainsFunc(parsed.Country+parsed.CountryCode+region+parsed.City, unicode.IsControl) {
			lastErr = &ProxyProbeError{Class: "response"}
			continue
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return &ProxyProbeResult{Success: true, LatencyMs: time.Since(started).Milliseconds(), ExitIP: address.String(),
			Country: parsed.Country, CountryCode: parsed.CountryCode, Region: region, City: parsed.City, CheckedAt: time.Now().Unix()}, nil
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return nil, lastErr
}

func (prober ProxyProber) CheckQuality(ctx context.Context, proxy *model.Proxy) (*ProxyQualityResult, error) {
	if (len(prober.ExitTargets) > 0 || len(prober.QualityTargets) > 0) && !ProbeTargetsAllowed(prober.ExitTargets, prober.QualityTargets) {
		return nil, &ProxyProbeError{Class: "configuration"}
	}
	callContext, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	if err := callContext.Err(); err != nil {
		return nil, err
	}
	select {
	case proxyProbePermits <- struct{}{}:
		defer func() { <-proxyProbePermits }()
	case <-callContext.Done():
		return nil, callContext.Err()
	}
	factory := prober.ClientFactory
	if factory == nil {
		factory = NewManagedProxyHTTPClient
	}
	client, err := factory(proxy)
	if err != nil {
		return nil, ErrManagedProxyUnavailable
	}
	if client == nil {
		return nil, ErrManagedProxyUnavailable
	}
	defer client.CloseIdleConnections()
	result := &ProxyQualityResult{ProxyID: proxy.Id, CheckedAt: time.Now().Unix(), Items: make([]ProxyQualityItem, 0, 5)}
	probeContext, cancelProbe := context.WithTimeout(callContext, 15*time.Second)
	exit, err := prober.probeExit(probeContext, client)
	cancelProbe()
	if err != nil {
		if callContext.Err() != nil {
			return nil, callContext.Err()
		}
		result.Items = append(result.Items, ProxyQualityItem{Target: "base_connectivity", Status: "fail", ErrorClass: proxyProbeFailureClass(err)})
		result.FailedCount = 1
	} else {
		result.ExitIP, result.Country, result.CountryCode = exit.ExitIP, exit.Country, exit.CountryCode
		result.Items = append(result.Items, ProxyQualityItem{Target: "base_connectivity", Status: "pass", LatencyMs: exit.LatencyMs, HTTPStatus: 200})
		result.PassedCount = 1
		targets := prober.QualityTargets
		if targets == nil {
			targets = []ProxyQualityTarget{
				{Name: "openai", URL: "https://api.openai.com/v1/models", AllowedStatuses: []int{401}},
				{Name: "anthropic", URL: "https://api.anthropic.com/v1/messages", AllowedStatuses: []int{400, 401, 404, 405}},
				{Name: "gemini", URL: "https://generativelanguage.googleapis.com/$discovery/rest?version=v1beta", AllowedStatuses: []int{200}},
				{Name: "grok", URL: "https://api.x.ai/v1/models", AllowedStatuses: []int{401}},
			}
		}
		for _, target := range targets {
			if err := callContext.Err(); err != nil {
				return nil, err
			}
			item := runManagedProxyQualityTarget(callContext, client, target)
			result.Items = append(result.Items, item)
			switch item.Status {
			case "pass":
				result.PassedCount++
			case "warn":
				result.WarnCount++
			case "challenge":
				result.ChallengeCount++
			default:
				result.FailedCount++
			}
		}
	}
	if err := callContext.Err(); err != nil {
		return nil, err
	}
	result.Score = max(0, 100-result.WarnCount*10-result.FailedCount*22-result.ChallengeCount*30)
	switch {
	case result.Score >= 90:
		result.Grade = "A"
	case result.Score >= 75:
		result.Grade = "B"
	case result.Score >= 60:
		result.Grade = "C"
	case result.Score >= 40:
		result.Grade = "D"
	default:
		result.Grade = "F"
	}
	return result, nil
}

func runManagedProxyQualityTarget(ctx context.Context, client *http.Client, target ProxyQualityTarget) ProxyQualityItem {
	item := ProxyQualityItem{Target: target.Name, Status: "fail"}
	callContext, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(callContext, http.MethodGet, target.URL, nil)
	if err != nil || request.URL.User != nil || (request.URL.Scheme != "http" && request.URL.Scheme != "https") {
		item.ErrorClass = "configuration"
		return item
	}
	request.Header.Set("Accept", "application/json,text/html,*/*")
	started := time.Now()
	response, err := client.Do(request)
	item.LatencyMs = time.Since(started).Milliseconds()
	if err != nil {
		item.ErrorClass = proxyProbeFailureClass(err)
		return item
	}
	defer response.Body.Close()
	item.HTTPStatus = response.StatusCode
	body, err := io.ReadAll(io.LimitReader(response.Body, proxyProbeBodyLimit+1))
	defer clear(body)
	if err != nil {
		item.ErrorClass = "response"
		return item
	}
	body = body[:min(len(body), proxyProbeBodyLimit)]
	challenge := strings.EqualFold(response.Header.Get("cf-mitigated"), "challenge") ||
		(response.StatusCode == 403 || response.StatusCode == 503) && (strings.Contains(string(body), "_cf_chl_opt") || strings.Contains(string(body), "cf-chl-"))
	switch {
	case challenge:
		item.Status = "challenge"
	case slices.Contains(target.AllowedStatuses, response.StatusCode):
		item.Status = "pass"
	case response.StatusCode == http.StatusTooManyRequests:
		item.Status = "warn"
	default:
		item.ErrorClass = "upstream"
	}
	return item
}

func proxyProbeFailureClass(err error) string {
	var probeErr *ProxyProbeError
	if errors.As(err, &probeErr) {
		return probeErr.Class
	}
	if errors.Is(err, ErrManagedProxyUnavailable) {
		return "unavailable"
	}
	if errors.Is(err, context.Canceled) {
		return "cancelled"
	}
	var networkErr net.Error
	if errors.Is(err, context.DeadlineExceeded) || errors.As(err, &networkErr) && networkErr.Timeout() {
		return "timeout"
	}
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		return "dns"
	}
	var tlsErr *tls.CertificateVerificationError
	if errors.As(err, &tlsErr) {
		return "tls"
	}
	return "network"
}
