package service

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func managedProxyFixture(t *testing.T, server *httptest.Server) *model.Proxy {
	t.Helper()
	t.Setenv("CRYPTO_SECRET", "synthetic-managed-proxy-service-key")
	parsed, err := url.Parse(server.URL)
	require.NoError(t, err)
	host, port, err := net.SplitHostPort(parsed.Host)
	require.NoError(t, err)
	number, err := strconv.Atoi(port)
	require.NoError(t, err)
	password, err := common.SealSecret([]byte("synthetic-proxy-password"), "proxies/password/17")
	require.NoError(t, err)
	return &model.Proxy{Id: 17, Name: "synthetic probe", Protocol: "http", Host: host, Port: number, Username: "synthetic-proxy-user", Password: password, Status: "active", FallbackMode: "none", ExpiryWarnDays: 7}
}

func TestManagedProxyProbeUsesSavedProxyAndSafeFallback(t *testing.T) {
	var destinations []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		destinations = append(destinations, request.URL.Host)
		assert.Equal(t, "Basic c3ludGhldGljLXByb3h5LXVzZXI6c3ludGhldGljLXByb3h5LXBhc3N3b3Jk", request.Header.Get("Proxy-Authorization"))
		assert.Empty(t, request.Header.Get("Authorization"), "probe never receives account credentials")
		assert.Empty(t, request.Header.Get("Cookie"))
		w.Header().Set("Content-Type", "application/json")
		if request.URL.Host == "ip-api.com" {
			_, _ = io.WriteString(w, `{"status":"fail","message":"synthetic-secret-upstream-body"}`)
			return
		}
		_, _ = io.WriteString(w, `{"ip":"203.0.113.7"}`)
	}))
	t.Cleanup(server.Close)
	proxy := managedProxyFixture(t, server)
	result, err := (ProxyProber{}).Probe(t.Context(), proxy)
	require.NoError(t, err)
	assert.True(t, result.Success)
	assert.Equal(t, "203.0.113.7", result.ExitIP)
	assert.GreaterOrEqual(t, result.LatencyMs, int64(0))
	assert.Equal(t, []string{"ip-api.com", "api64.ipify.org"}, destinations)
	encoded, err := common.Marshal(result)
	require.NoError(t, err)
	assert.NotContains(t, string(encoded), "synthetic-secret")
	assert.NotContains(t, string(encoded), "synthetic-proxy-password")
	assert.NotContains(t, string(encoded), proxy.Password)
}

func TestManagedProxyProbeClassifiesExitAndRejectsUntrustedBodies(t *testing.T) {
	for _, test := range []struct {
		name, body, wantIP, wantCountry string
	}{
		{"success", `{"status":"success","query":"2001:db8::7","country":"Synthetic","countryCode":"US","regionName":"Region","city":"City"}`, "2001:db8::7", "Synthetic"},
		{"invalid address", `{"status":"success","query":"synthetic-secret-not-an-ip"}`, "", ""},
		{"invalid JSON", `{"synthetic-secret":`, "", ""},
		{"oversized", strings.Repeat("synthetic-secret", 6000), "", ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_, _ = io.WriteString(w, test.body)
			}))
			t.Cleanup(server.Close)
			proxy := managedProxyFixture(t, server)
			prober := ProxyProber{ExitTargets: []ProxyExitTarget{{URL: "http://exit.synthetic.invalid/json", Parser: "ip-api"}}}
			result, err := prober.Probe(t.Context(), proxy)
			if test.wantIP == "" {
				require.Error(t, err)
				assert.NotContains(t, err.Error(), "synthetic-secret")
				assert.NotContains(t, err.Error(), "127.0.0.1")
				assert.Nil(t, result)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, test.wantIP, result.ExitIP)
			assert.Equal(t, test.wantCountry, result.Country)
			assert.Equal(t, "US", result.CountryCode)
			assert.Equal(t, "Region", result.Region)
			assert.Equal(t, "City", result.City)
		})
	}
}

func TestManagedProxyQualityUsesAllowedStatusesAndBoundsProviderText(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/exit":
			_, _ = io.WriteString(w, `{"ip":"203.0.113.7"}`)
		case "/models":
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = io.WriteString(w, "synthetic-secret-auth-error")
		case "/rate":
			w.WriteHeader(http.StatusTooManyRequests)
		case "/challenge":
			w.Header().Set("cf-mitigated", "challenge")
			w.WriteHeader(http.StatusForbidden)
			_, _ = io.WriteString(w, "synthetic-secret-challenge")
		default:
			w.WriteHeader(http.StatusBadGateway)
		}
	}))
	t.Cleanup(server.Close)
	proxy := managedProxyFixture(t, server)
	prober := ProxyProber{
		ExitTargets: []ProxyExitTarget{{URL: "http://quality.invalid/exit", Parser: "ipify"}},
		QualityTargets: []ProxyQualityTarget{
			{Name: "openai", URL: "http://quality.invalid/models", AllowedStatuses: []int{401}},
			{Name: "anthropic", URL: "http://quality.invalid/rate", AllowedStatuses: []int{401, 405}},
			{Name: "gemini", URL: "http://quality.invalid/challenge", AllowedStatuses: []int{200}},
			{Name: "grok", URL: "http://quality.invalid/fail", AllowedStatuses: []int{401}},
		},
	}
	result, err := prober.CheckQuality(t.Context(), proxy)
	require.NoError(t, err)
	require.Len(t, result.Items, 5)
	assert.Equal(t, []string{"pass", "pass", "warn", "challenge", "fail"}, []string{result.Items[0].Status, result.Items[1].Status, result.Items[2].Status, result.Items[3].Status, result.Items[4].Status})
	assert.Equal(t, 38, result.Score)
	assert.Equal(t, "F", result.Grade)
	assert.Equal(t, 2, result.PassedCount)
	assert.Equal(t, 1, result.WarnCount)
	assert.Equal(t, 1, result.FailedCount)
	assert.Equal(t, 1, result.ChallengeCount)
	encoded, err := common.Marshal(result)
	require.NoError(t, err)
	assert.NotContains(t, string(encoded), "synthetic-secret")
	assert.NotContains(t, string(encoded), "quality.invalid")
}

func TestManagedProxyProbeDoesNotFollowRedirectOrDialWhenUnavailable(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		calls.Add(1)
		w.Header().Set("Location", "http://forbidden.invalid/secret")
		w.WriteHeader(http.StatusFound)
	}))
	t.Cleanup(server.Close)
	proxy := managedProxyFixture(t, server)
	prober := ProxyProber{ExitTargets: []ProxyExitTarget{{URL: "http://original.invalid/exit", Parser: "ipify"}}}
	_, err := prober.Probe(t.Context(), proxy)
	require.Error(t, err)
	assert.EqualValues(t, 1, calls.Load())
	proxy.Status = "disabled"
	_, err = prober.Probe(t.Context(), proxy)
	assert.Error(t, err)
	proxy.Status, proxy.ExpiresAt = "active", time.Now().Unix()-1
	_, err = prober.Probe(t.Context(), proxy)
	assert.Error(t, err)
	proxy.ExpiresAt = 0
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = prober.Probe(ctx, proxy)
	assert.ErrorIs(t, err, context.Canceled)
	assert.EqualValues(t, 1, calls.Load(), "unavailable and cancelled operations never use a direct fallback")
}

func managedProxyStoreFixture(t *testing.T) *gorm.DB {
	t.Helper()
	t.Setenv("CRYPTO_SECRET", "synthetic-clash-store-key")
	// The shared fixture creates a disposable real database, records its exact
	// version and fails when an explicitly selected external DSN is missing.
	// TEST_TASK_DB_DIALECT selects sqlite/mysql/postgres in hosted CI.
	db := useProviderPluginDatabase(t).Session(&gorm.Session{Logger: logger.Discard})
	model.DB = db
	pool, err := db.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)
	require.NoError(t, db.AutoMigrate(&model.Proxy{}, &model.ProxySubscription{}, &model.ProxyNode{}))
	require.NoError(t, db.AutoMigrate(&model.EgressEndpoint{}, &model.EgressGroup{}, &model.EgressGroupMember{}, &model.SystemTaskLock{}, &model.SystemInstance{}, &model.Channel{}))
	require.NoError(t, db.AutoMigrate(&model.Account{}, &model.AccountProxyEscrow{}, &model.AuditEventOutbox{}, &model.User{}, &model.UserSession{}))
	return db
}

func TestManagedProxyClashImportRetainsNodesGroupsAndExactReimport(t *testing.T) {
	managedProxyStoreFixture(t)
	const syntheticYAML = `proxies:
  - {name: SS-1, type: ss, server: ss-1.invalid, port: 443, cipher: aes-256-gcm, password: synthetic-ss-1}
  - {name: SS-2, type: ss, server: ss-2.invalid, port: 443, cipher: aes-256-gcm, password: synthetic-ss-2, udp: false}
  - {name: SS-3, type: ss, server: ss-3.invalid, port: 8443, cipher: aes-256-gcm, password: synthetic-ss-3}
  - {name: VM-WS, type: vmess, server: ws.invalid, port: 443, uuid: 00000000-0000-4000-8000-000000000001, alterId: 0, cipher: auto, network: ws, ws-opts: {path: /synthetic, headers: {Host: cdn.invalid}}}
  - {name: VM-TLS, type: vmess, server: tls.invalid, port: 443, uuid: 00000000-0000-4000-8000-000000000002, alterId: 0, cipher: auto, tls: true, servername: tls.invalid}
  - {name: Trojan, type: trojan, server: trojan.invalid, port: 443, password: synthetic-trojan}
  - {name: Unknown, type: future-transport, password: synthetic-unsupported}
proxy-groups:
  - {name: Select, type: select, proxies: [SS-1, VM-WS, DIRECT]}
  - {name: Other, type: select, proxies: [SS-2, SS-3, VM-TLS, Trojan, Unknown]}
`
	result, err := ImportClashSubscription(t.Context(), ClashSubscriptionImport{Name: "Synthetic", Source: "file", Data: []byte(syntheticYAML)})
	require.NoError(t, err)
	assert.Equal(t, 7, result.Created)
	assert.Zero(t, result.Updated)
	require.Len(t, result.Unsupported, 1)
	assert.Equal(t, "Unknown", result.Unsupported[0].Name)
	assert.Equal(t, "future-transport", result.Unsupported[0].Type)
	rows, total, err := model.ListProxyNodes(t.Context(), result.SubscriptionID, 0, 20)
	require.NoError(t, err)
	assert.EqualValues(t, 7, total)
	var wsID int
	for _, node := range rows {
		assert.False(t, node.Enabled)
		assert.Nil(t, node.ListenerPort)
		assert.NotContains(t, node.Config, "synthetic-")
		if node.Name != "VM-WS" {
			continue
		}
		wsID = node.Id
		plain, err := node.OpenConfig()
		require.NoError(t, err)
		assert.Contains(t, string(plain), `"path":"/synthetic"`)
		assert.Contains(t, string(plain), `"Host":"cdn.invalid"`)
		clear(plain)
	}
	assert.Positive(t, wsID)
	subscription, err := model.GetProxySubscription(t.Context(), result.SubscriptionID)
	require.NoError(t, err)
	assert.Equal(t, 7, subscription.NodeCount)
	assert.Contains(t, subscription.Groups, "Select")
	assert.Contains(t, subscription.Groups, "Other")
	reimport := strings.Replace(syntheticYAML, "path: /synthetic", "path: /replacement", 1)
	updated, err := ImportClashSubscription(t.Context(), ClashSubscriptionImport{SubscriptionID: result.SubscriptionID, Name: "Synthetic", Source: "file", Data: []byte(reimport)})
	require.NoError(t, err)
	assert.Zero(t, updated.Created)
	assert.Equal(t, 7, updated.Updated)
	node, err := model.GetProxyNode(t.Context(), wsID)
	require.NoError(t, err)
	plain, err := node.OpenConfig()
	require.NoError(t, err)
	assert.Contains(t, string(plain), "/replacement")
	clear(plain)
	before := *subscription
	_, err = ImportClashSubscription(t.Context(), ClashSubscriptionImport{SubscriptionID: result.SubscriptionID, Name: "Synthetic", Source: "file", Data: []byte("proxies:\n  - {name: duplicate, type: ss, server: x.invalid, port: 443, password: synthetic-secret}\n  - {name: duplicate, type: ss, server: x.invalid, port: 443, password: synthetic-secret}\n")})
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "synthetic-secret")
	after, err := model.GetProxySubscription(t.Context(), result.SubscriptionID)
	require.NoError(t, err)
	assert.Equal(t, before.NodeCount, after.NodeCount)
	assert.Equal(t, before.Groups, after.Groups)
}

func TestManagedProxyClashParserRejectsMalformedAndSecretBearingErrors(t *testing.T) {
	for _, data := range []string{
		"proxies: [synthetic-secret",
		"proxies: []\n---\nproxies: []",
		"proxies: [{name: A, name: B, type: ss}]",
		"proxies: [{name: A, type: ss, server: a.invalid, port: 65536, password: synthetic-secret}]",
		"proxies: []\nproxy-groups: [{name: group, type: select, proxies: [Missing]}]",
	} {
		_, err := ParseClashSubscription([]byte(data))
		require.Error(t, err)
		assert.NotContains(t, err.Error(), "synthetic-secret")
	}
}

func TestManagedProxyQualityCancellationNeverPublishesAPartialGrade(t *testing.T) {
	t.Setenv("CRYPTO_SECRET", "synthetic-managed-proxy-service-key")
	password, err := common.SealSecret(nil, "proxies/password/17")
	require.NoError(t, err)
	proxy := &model.Proxy{Id: 17, Protocol: "http", Host: "unused.invalid", Port: 8080, Password: password, Status: "active"}
	for _, operation := range []string{"probe", "quality"} {
		t.Run(operation, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				prober := ProxyProber{ClientFactory: func(*model.Proxy) (*http.Client, error) {
					return &http.Client{Transport: firstByteTestTransport(func(request *http.Request) (*http.Response, error) {
						if request.URL.Path == "/exit" {
							return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"ip":"203.0.113.7"}`))}, nil
						}
						cancel()
						return nil, context.Canceled
					})}, nil
				}, ExitTargets: []ProxyExitTarget{{URL: "http://synthetic.invalid/exit", Parser: "ipify"}}, QualityTargets: []ProxyQualityTarget{{Name: "last", URL: "http://synthetic.invalid/last", AllowedStatuses: []int{200}}}}
				if operation == "probe" {
					prober.ExitTargets[0].URL = "http://synthetic.invalid/last"
					result, err := prober.Probe(ctx, proxy)
					require.ErrorIs(t, err, context.Canceled)
					assert.Nil(t, result)
					return
				}
				result, err := prober.CheckQuality(ctx, proxy)
				require.ErrorIs(t, err, context.Canceled)
				assert.Nil(t, result, "cancelling the last target cannot be a completed quality report")
			})
		})
	}
}

func TestManagedProxyProbeDeadlineBoundsStalledResponse(t *testing.T) {
	t.Setenv("CRYPTO_SECRET", "synthetic-managed-proxy-service-key")
	password, err := common.SealSecret(nil, "proxies/password/17")
	require.NoError(t, err)
	proxy := &model.Proxy{Id: 17, Protocol: "http", Host: "unused.invalid", Port: 8080, Password: password, Status: "active"}
	synctest.Test(t, func(t *testing.T) {
		prober := ProxyProber{ClientFactory: func(*model.Proxy) (*http.Client, error) {
			return &http.Client{Transport: firstByteTestTransport(func(request *http.Request) (*http.Response, error) {
				<-request.Context().Done()
				return nil, request.Context().Err()
			})}, nil
		}}
		started := time.Now()
		result, err := prober.Probe(t.Context(), proxy)
		require.ErrorIs(t, err, context.DeadlineExceeded)
		assert.Nil(t, result)
		assert.Equal(t, 15*time.Second, time.Since(started), "virtual time verifies the whole operation bound")
	})
}

func TestManagedProxyClashUnsupportedConfigurationIsRetainedButNotSelectable(t *testing.T) {
	for _, mapping := range []string{
		"{name: Node, type: ss, server: a.invalid, port: 443, cipher: aes-256-gcm}",
		"{name: Node, type: vmess, server: a.invalid, port: 443, uuid: synthetic-not-a-uuid}",
		"{name: Node, type: trojan, server: a.invalid, port: 443}",
		"{name: Node, type: ss, server: a.invalid, port: 443, cipher: aes-256-gcm, password: synthetic-secret, dialer-proxy: Other}",
		"{name: Node, type: ss, server: a.invalid, port: 443, cipher: aes-256-gcm, password: synthetic-secret, ca: /etc/private.pem}",
		"{name: Node, type: socks5, server: a.invalid, port: 1080, username: synthetic, password: synthetic-secret, skip-cert-verify: true}",
	} {
		parsed, err := ParseClashSubscription([]byte("proxies: [" + mapping + "]"))
		require.NoError(t, err)
		require.Len(t, parsed.Nodes, 1)
		assert.False(t, parsed.Nodes[0].Supported)
		assert.NotEmpty(t, parsed.Nodes[0].UnsupportedReason)
		assert.NotContains(t, parsed.Nodes[0].UnsupportedReason, "synthetic-secret")
		assert.NotEmpty(t, parsed.Nodes[0].Config, "retain the full encrypted-source input for explicit backup")
		clear(parsed.Nodes[0].Config)
	}
}

func TestManagedProxyClashImportRollsBackTheWholeSourceOnStorageFailure(t *testing.T) {
	db := managedProxyStoreFixture(t)
	const original = "proxies: [{name: Node, type: ss, server: node.invalid, port: 443, cipher: aes-256-gcm, password: synthetic-original}]"
	result, err := ImportClashSubscription(t.Context(), ClashSubscriptionImport{Name: "Original", Source: "file", Data: []byte(original)})
	require.NoError(t, err)
	before, err := model.GetProxySubscription(t.Context(), result.SubscriptionID)
	require.NoError(t, err)
	nodes, _, err := model.ListProxyNodes(t.Context(), result.SubscriptionID, 0, 10)
	require.NoError(t, err)
	const callback = "managed-proxy:fail-last-node"
	require.NoError(t, db.Callback().Create().Before("gorm:create").Register(callback, func(tx *gorm.DB) {
		if node, ok := tx.Statement.Dest.(*model.ProxyNode); ok && node.Name == "Failure" {
			tx.AddError(errors.New("synthetic-secret-bearing-driver-error"))
		}
	}))
	t.Cleanup(func() { _ = db.Callback().Create().Remove(callback) })
	const replacement = "proxies: [{name: Node, type: ss, server: new.invalid, port: 8443, cipher: aes-256-gcm, password: synthetic-replacement}, {name: Failure, type: trojan, server: fail.invalid, port: 443, password: synthetic-failure}]"
	failed, err := ImportClashSubscription(t.Context(), ClashSubscriptionImport{SubscriptionID: result.SubscriptionID, Name: "Replacement", Source: "file", Data: []byte(replacement)})
	require.ErrorIs(t, err, model.ErrProxyStorage)
	assert.Nil(t, failed)
	assert.NotContains(t, err.Error(), "synthetic-secret")
	after, err := model.GetProxySubscription(t.Context(), result.SubscriptionID)
	require.NoError(t, err)
	assert.Equal(t, *before, *after)
	afterNodes, _, err := model.ListProxyNodes(t.Context(), result.SubscriptionID, 0, 10)
	require.NoError(t, err)
	assert.Equal(t, nodes, afterNodes, "re-sealed earlier nodes and source metadata roll back with the failing node")
}

func TestManagedProxyMihomoDisabledImportsNormallyAndNeverCallsController(t *testing.T) {
	managedProxyStoreFixture(t)
	result, err := ImportClashSubscription(t.Context(), ClashSubscriptionImport{Name: "Disabled sidecar", Source: "file", Data: []byte("proxies: [{name: Node, type: ss, server: node.invalid, port: 443, cipher: aes-256-gcm, password: synthetic-node}]")})
	require.NoError(t, err)
	nodes, _, err := model.ListProxyNodes(t.Context(), result.SubscriptionID, 0, 10)
	require.NoError(t, err)
	require.Len(t, nodes, 1)
	_, err = model.SetProxyNodeEnabled(t.Context(), nodes[0].Id, true)
	assert.ErrorIs(t, err, model.ErrProxyMihomoDisabled)
	var calls atomic.Int32
	client := MihomoClient{Client: &http.Client{Transport: firstByteTestTransport(func(*http.Request) (*http.Response, error) {
		calls.Add(1)
		return nil, errors.New("synthetic controller must not be contacted")
	})}}
	synced, err := client.Sync(t.Context())
	require.NoError(t, err)
	assert.False(t, synced.Enabled)
	assert.Zero(t, calls.Load())
	stored, err := model.GetProxyNode(t.Context(), nodes[0].Id)
	require.NoError(t, err)
	assert.False(t, stored.Enabled)
	assert.Nil(t, stored.ListenerPort)
	_, total, err := model.ListProxies(t.Context(), model.ProxyFilter{}, 0, 10)
	require.NoError(t, err)
	assert.Zero(t, total)
}

func TestManagedProxyMihomoSyncUsesAuthenticatedListenersAndRetainsFailureForRetry(t *testing.T) {
	db := managedProxyStoreFixture(t)
	var calls atomic.Int32
	var fail atomic.Bool
	fail.Store(true)
	var received []byte
	controller := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		calls.Add(1)
		assert.Equal(t, http.MethodPut, request.Method)
		assert.Equal(t, "/configs", request.URL.Path)
		assert.Equal(t, "true", request.URL.Query().Get("force"))
		assert.Equal(t, "Bearer synthetic-mihomo-controller-key", request.Header.Get("Authorization"))
		assert.Empty(t, request.Header.Get("Cookie"))
		var body struct {
			Payload string `json:"payload"`
		}
		assert.NoError(t, common.DecodeJson(request.Body, &body))
		received = []byte(body.Payload)
		if fail.Load() {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, "synthetic-secret-controller-parser-body")
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(controller.Close)
	settings, err := model.UpdateProxyMihomoSettings(t.Context(), model.ProxyMihomoSettingsInput{
		ControllerURL: &controller.URL, Secret: common.GetPointer("synthetic-mihomo-controller-key"), ListenHost: common.GetPointer("mihomo"), PortBase: common.GetPointer(17890),
	})
	require.NoError(t, err)
	assert.True(t, settings.Enabled())
	assert.True(t, settings.SecretConfigured)
	encoded, err := common.Marshal(settings)
	require.NoError(t, err)
	assert.NotContains(t, string(encoded), "synthetic-mihomo-controller-key")
	var option model.Option
	require.NoError(t, db.Where(&model.Option{Key: "proxy.mihomo_secret"}).First(&option).Error)
	assert.True(t, strings.HasPrefix(option.Value, "v2:"))
	assert.NotContains(t, option.Value, "synthetic-mihomo-controller-key")
	result, err := ImportClashSubscription(t.Context(), ClashSubscriptionImport{Name: "Managed sidecar", Source: "file", Data: []byte("proxies: [{name: Node, type: vmess, server: node.invalid, port: 443, uuid: 00000000-0000-4000-8000-000000000001, alterId: 0, cipher: auto, network: ws, tls: true, ws-opts: {path: /synthetic, headers: {Host: cdn.invalid}}}]")})
	require.NoError(t, err)
	nodes, _, err := model.ListProxyNodes(t.Context(), result.SubscriptionID, 0, 10)
	require.NoError(t, err)
	require.Len(t, nodes, 1)
	node, err := model.SetProxyNodeEnabled(t.Context(), nodes[0].Id, true)
	require.NoError(t, err)
	require.NotNil(t, node.ListenerPort)
	assert.Equal(t, 17890, *node.ListenerPort)
	client := MihomoClient{Client: controller.Client(), CheckListener: func(context.Context, *model.Proxy) error { return nil }}
	_, err = client.Sync(t.Context())
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "synthetic-secret")
	node, err = model.GetProxyNode(t.Context(), node.Id)
	require.NoError(t, err)
	assert.True(t, node.Enabled)
	assert.Equal(t, "failed", node.SyncStatus)
	proxies, _, err := model.ListProxies(t.Context(), model.ProxyFilter{}, 0, 10)
	require.NoError(t, err)
	require.Len(t, proxies, 1)
	assert.Equal(t, "disabled", proxies[0].Status, "a failed push cannot authorize proxy selection")
	fail.Store(false)
	synced, err := client.Sync(t.Context())
	require.NoError(t, err)
	assert.Equal(t, 1, synced.Applied)
	assert.EqualValues(t, 2, calls.Load())
	var config struct {
		Proxies   []map[string]any `yaml:"proxies"`
		Listeners []struct {
			Name  string `yaml:"name"`
			Type  string `yaml:"type"`
			Port  int    `yaml:"port"`
			Proxy string `yaml:"proxy"`
			Users []struct {
				Username string `yaml:"username"`
				Password string `yaml:"password"`
			} `yaml:"users"`
		} `yaml:"listeners"`
	}
	require.NoError(t, yaml.Unmarshal(received, &config))
	require.Len(t, config.Proxies, 1)
	require.Len(t, config.Listeners, 1)
	assert.Equal(t, "socks", config.Listeners[0].Type)
	assert.Equal(t, *node.ListenerPort, config.Listeners[0].Port)
	assert.Equal(t, config.Proxies[0]["name"], config.Listeners[0].Proxy)
	require.Len(t, config.Listeners[0].Users, 1)
	assert.NotEmpty(t, config.Listeners[0].Users[0].Password)
	saved, err := model.GetProxy(t.Context(), proxies[0].Id)
	require.NoError(t, err)
	assert.Equal(t, "active", saved.Status)
	assert.Equal(t, "mihomo", saved.Host)
	assert.Equal(t, "socks5", saved.Protocol)
	password, err := saved.OpenPassword()
	require.NoError(t, err)
	assert.Equal(t, config.Listeners[0].Users[0].Password, string(password))
	clear(password)
	_, err = model.SetProxyNodeEnabled(t.Context(), node.Id, false)
	require.NoError(t, err)
	_, err = client.Sync(t.Context())
	require.NoError(t, err)
	_, total, err := model.ListProxies(t.Context(), model.ProxyFilter{}, 0, 10)
	require.NoError(t, err)
	assert.Zero(t, total, "disable retires the managed listener proxy")
	clear(received)
}

func TestManagedProxyMihomoDedicatedSettingsRejectGenericOptionWrites(t *testing.T) {
	managedProxyStoreFixture(t)
	for _, key := range []string{"proxy.mihomo_secret", "proxy.mihomo_controller_url", "proxy.mihomo_listen_host", "proxy.mihomo_port_base", "internal.proxy_mihomo.state_secret"} {
		err := model.UpdateOption(key, "synthetic-plaintext-key")
		require.Error(t, err)
		assert.NotContains(t, err.Error(), "synthetic-plaintext-key")
		var count int64
		require.NoError(t, model.DB.Model(&model.Option{}).Where(&model.Option{Key: key}).Count(&count).Error)
		assert.Zero(t, count, "general settings cannot bypass encryption and sync invalidation")
	}
}

// A committed ordinary save may publish before the first full hydration created
// the runtime snapshot. Assigning into a nil OptionMap panicked after the row and
// its sync task had already committed, so the console showed a failure for a
// value that was actually stored.
func TestManagedProxyOrdinarySavePublishesBeforeFirstHydration(t *testing.T) {
	db := managedProxyStoreFixture(t)
	require.NoError(t, db.AutoMigrate(&model.SystemTaskLock{}, &model.AuditEventOutbox{}))
	common.OptionMapRWMutex.Lock()
	previous := common.OptionMap
	common.OptionMap = nil
	common.OptionMapRWMutex.Unlock()
	t.Cleanup(func() {
		common.OptionMapRWMutex.Lock()
		common.OptionMap = previous
		common.OptionMapRWMutex.Unlock()
	})
	var err error
	require.NotPanics(t, func() { err = model.UpdateOption("TestUnorderedUnicode代理", "retained") })
	require.NoError(t, err)
	common.OptionMapRWMutex.RLock()
	published, exists := common.OptionMap["TestUnorderedUnicode代理"]
	common.OptionMapRWMutex.RUnlock()
	assert.True(t, exists, "a committed save publishes into a snapshot it creates on demand")
	assert.Equal(t, "retained", published)
	var stored model.Option
	require.NoError(t, model.DB.Where(&model.Option{Key: "TestUnorderedUnicode代理"}).First(&stored).Error)
	assert.Equal(t, "retained", stored.Value)
}

func TestManagedProxyMihomoOrdinaryOptionsRejectRealCollationAliasesBeforeFirstSave(t *testing.T) {
	db := managedProxyStoreFixture(t)
	require.NoError(t, db.AutoMigrate(&model.SystemTaskLock{}, &model.AuditEventOutbox{}))
	if !common.UsingMainDatabase(common.DatabaseTypeMySQL) {
		return // the actual collation boundary is exercised by the MySQL invocation
	}
	require.NoError(t, db.Exec("ALTER TABLE options MODIFY `key` varchar(191) CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci NOT NULL").Error)
	const canonical = "proxy.mihomo_secret"
	for _, alias := range []string{"próxy.mihomo_secret", "proxy.\u200bmihomo_secret", "ｐroxy.mihomo_secret", "proxy.mihomo_secret ", "proxy.\u0001mihomo_secret"} {
		var equivalent int
		require.NoError(t, db.Raw("SELECT CONVERT(? USING utf8mb4) COLLATE utf8mb4_unicode_ci = CONVERT(? USING utf8mb4) COLLATE utf8mb4_unicode_ci", alias, canonical).Scan(&equivalent).Error)
		require.Equal(t, 1, equivalent, "the real engine must prove this input addresses the protected PK identity")
		for _, writer := range []string{"single", "bulk", "batch", "specialized mixed"} {
			var err error
			switch writer {
			case "single":
				err = model.UpdateOption(alias, "synthetic-alias-secret")
			case "bulk":
				err = model.UpdateOptionsBulk(map[string]string{alias: "synthetic-alias-secret"})
			case "batch":
				err = model.UpdateOrdinaryOptionsBatch(t.Context(), []model.Option{{Key: "TestMihomoUnrelated", Value: "must-rollback"}, {Key: alias, Value: "synthetic-alias-secret"}}, model.AuditEventDraft{EventId: common.NewRequestId(), Action: "proxy.settings.test"})
			case "specialized mixed":
				err = model.UpdateOptionsBulk(map[string]string{"ServerAddress": "", alias: "synthetic-alias-secret"})
			}
			require.Error(t, err, "%s must reject a protected identity even when its canonical row is absent", writer)
			assert.NotContains(t, err.Error(), "synthetic-alias-secret")
			var count int64
			require.NoError(t, db.Model(&model.Option{}).Where(&model.Option{Key: canonical}).Count(&count).Error)
			assert.Zero(t, count, "rejection cannot leave a first alias row behind")
			require.NoError(t, db.Model(&model.Option{}).Where(&model.Option{Key: "TestMihomoUnrelated"}).Count(&count).Error)
			assert.Zero(t, count, "a blocked section cannot commit an earlier unrelated option")
		}
	}
	require.NoError(t, model.UpdateOption("TestUnrelatedUnicode代理", "retained"), "ordinary unrelated Unicode keys stay supported")
}

func TestManagedProxyMihomoReimportCannotPublishThePreviousNodeConfig(t *testing.T) {
	managedProxyStoreFixture(t)
	controller := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(controller.Close)
	_, err := model.UpdateProxyMihomoSettings(t.Context(), model.ProxyMihomoSettingsInput{ControllerURL: &controller.URL, Secret: common.GetPointer("synthetic-controller"), ListenHost: common.GetPointer("mihomo")})
	require.NoError(t, err)
	const original = "proxies: [{name: Node, type: ss, server: before.invalid, port: 443, cipher: aes-256-gcm, password: synthetic-before}]"
	result, err := ImportClashSubscription(t.Context(), ClashSubscriptionImport{Name: "Source", Source: "file", Data: []byte(original)})
	require.NoError(t, err)
	nodes, _, err := model.ListProxyNodes(t.Context(), result.SubscriptionID, 0, 10)
	require.NoError(t, err)
	require.Len(t, nodes, 1)
	_, err = model.SetProxyNodeEnabled(t.Context(), nodes[0].Id, true)
	require.NoError(t, err)
	snapshot, err := model.BeginProxyMihomoSync(t.Context())
	require.NoError(t, err)
	_, err = ImportClashSubscription(t.Context(), ClashSubscriptionImport{SubscriptionID: result.SubscriptionID, Name: "Source", Source: "file", Data: []byte(strings.Replace(original, "before.invalid", "after.invalid", 1))})
	require.NoError(t, err)
	assert.ErrorIs(t, model.FinishProxyMihomoSync(t.Context(), snapshot, ""), model.ErrProxyConflict)
	proxies, _, err := model.ListProxies(t.Context(), model.ProxyFilter{}, 0, 10)
	require.NoError(t, err)
	require.Len(t, proxies, 1)
	assert.Equal(t, "disabled", proxies[0].Status)
	_, err = (MihomoClient{Client: controller.Client(), CheckListener: func(context.Context, *model.Proxy) error { return nil }}).Sync(t.Context())
	require.NoError(t, err, "a rejected obsolete result releases its own sync operation for an explicit retry")
}

func TestManagedProxyMihomoControllerRedirectDoesNotForwardSecrets(t *testing.T) {
	managedProxyStoreFixture(t)
	var redirected atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { redirected.Add(1) }))
	t.Cleanup(target.Close)
	controller := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		w.Header().Set("Location", target.URL)
		w.WriteHeader(http.StatusTemporaryRedirect)
	}))
	t.Cleanup(controller.Close)
	_, err := model.UpdateProxyMihomoSettings(t.Context(), model.ProxyMihomoSettingsInput{ControllerURL: &controller.URL, Secret: common.GetPointer("synthetic-redirect-key"), ListenHost: common.GetPointer("mihomo")})
	require.NoError(t, err)
	_, err = (MihomoClient{Client: controller.Client()}).Sync(t.Context())
	require.Error(t, err)
	assert.Zero(t, redirected.Load())
	assert.NotContains(t, err.Error(), "synthetic-redirect-key")
}

func managedMihomoNodeFixture(t *testing.T, db *gorm.DB, listenHost string, portBase int) (*model.ProxyNode, *httptest.Server) {
	t.Helper()
	controller := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }))
	t.Cleanup(controller.Close)
	_, err := model.UpdateProxyMihomoSettings(t.Context(), model.ProxyMihomoSettingsInput{ControllerURL: &controller.URL,
		Secret: common.GetPointer("synthetic-controller"), ListenHost: &listenHost, PortBase: &portBase})
	require.NoError(t, err)
	result, err := ImportClashSubscription(t.Context(), ClashSubscriptionImport{Name: "Synthetic recovery source", Source: "file",
		Data: []byte("proxies: [{name: Node, type: ss, server: node.invalid, port: 443, cipher: aes-256-gcm, password: synthetic-node}]")})
	require.NoError(t, err)
	var node model.ProxyNode
	require.NoError(t, db.Where("subscription_id = ?", result.SubscriptionID).First(&node).Error)
	enabled, err := model.SetProxyNodeEnabled(t.Context(), node.Id, true)
	require.NoError(t, err)
	return enabled, controller
}

func TestManagedProxyMihomoExpiredOwnerRecoversWithNewListenerCredentials(t *testing.T) {
	db := managedProxyStoreFixture(t)
	_, _ = managedMihomoNodeFixture(t, db, "mihomo", 17890)
	first, err := model.BeginProxyMihomoSync(t.Context())
	require.NoError(t, err)
	require.Len(t, first.Proxies, 1)
	_, err = model.BeginProxyMihomoSync(t.Context())
	require.ErrorIs(t, err, model.ErrProxyMihomoBusy)
	var state model.Option
	require.NoError(t, db.Where(&model.Option{Key: "internal.proxy_mihomo.state_secret"}).First(&state).Error)
	var fields map[string]common.RawMessage
	require.NoError(t, common.UnmarshalJsonStr(state.Value, &fields))
	fields["lease_until"] = common.RawMessage(strconv.FormatInt(time.Now().Unix()-1, 10))
	raw, err := common.Marshal(fields)
	require.NoError(t, err)
	require.NoError(t, db.Model(&state).Update("value", string(raw)).Error)
	second, err := model.BeginProxyMihomoSync(t.Context())
	require.NoError(t, err, "a crashed sender must not permanently block retry")
	require.Len(t, second.Proxies, 1)
	assert.NotEqual(t, first.Lease, second.Lease)
	assert.Greater(t, second.Generation, first.Generation)
	before, err := first.Proxies[0].OpenPassword()
	require.NoError(t, err)
	after, err := second.Proxies[0].OpenPassword()
	require.NoError(t, err)
	assert.NotEqual(t, string(before), string(after), "late old sidecar configuration cannot authenticate a current listener client")
	clear(before)
	clear(after)
	assert.ErrorIs(t, model.FinishProxyMihomoSync(t.Context(), first, ""), model.ErrProxyConflict)
	require.NoError(t, model.FinishProxyMihomoSync(t.Context(), second, ""), "the old owner cannot release the recovered operation")
	assert.ErrorIs(t, model.FinishProxyMihomoSync(t.Context(), first, "controller"), model.ErrProxyConflict)
	stored, err := model.GetProxy(t.Context(), second.Proxies[0].Id)
	require.NoError(t, err)
	assert.Equal(t, "active", stored.Status)
}

func TestManagedProxyMihomoFinishRejectsChangedListenerIdentity(t *testing.T) {
	for _, field := range []string{"host", "username", "password", "port", "protocol"} {
		t.Run(field, func(t *testing.T) {
			db := managedProxyStoreFixture(t)
			_, _ = managedMihomoNodeFixture(t, db, "mihomo", 17890)
			snapshot, err := model.BeginProxyMihomoSync(t.Context())
			require.NoError(t, err)
			require.Len(t, snapshot.Proxies, 1)
			var value any = "changed.invalid"
			switch field {
			case "password":
				value, err = common.SealSecret([]byte("synthetic-replacement"), "proxies/password/"+strconv.Itoa(snapshot.Proxies[0].Id))
				require.NoError(t, err)
			case "port":
				value = 17891
			case "protocol":
				value = "http"
			}
			require.NoError(t, db.Model(&model.Proxy{}).Where("id = ?", snapshot.Proxies[0].Id).Update(field, value).Error)
			assert.ErrorIs(t, model.FinishProxyMihomoSync(t.Context(), snapshot, ""), model.ErrProxyConflict)
			stored, err := model.GetProxy(t.Context(), snapshot.Proxies[0].Id)
			require.NoError(t, err)
			assert.Equal(t, "disabled", stored.Status, "a checked old endpoint never authorizes a changed listener")
		})
	}
}

func TestManagedProxyMihomoSettingsChangeRebuildsTheCurrentListenerEndpoint(t *testing.T) {
	db := managedProxyStoreFixture(t)
	_, controller := managedMihomoNodeFixture(t, db, "mihomo", 17890)
	_, err := model.UpdateProxyMihomoSettings(t.Context(), model.ProxyMihomoSettingsInput{ListenHost: common.GetPointer("replacement-mihomo")})
	require.NoError(t, err)
	var checked []string
	_, err = (MihomoClient{Client: controller.Client(), CheckListener: func(_ context.Context, proxy *model.Proxy) error {
		checked = append(checked, proxy.Host)
		return nil
	}}).Sync(t.Context())
	require.NoError(t, err)
	assert.Equal(t, []string{"replacement-mihomo"}, checked)
	proxies, _, err := model.ListProxies(t.Context(), model.ProxyFilter{}, 0, 10)
	require.NoError(t, err)
	require.Len(t, proxies, 1)
	assert.Equal(t, "replacement-mihomo", proxies[0].Host)
}

func TestManagedProxyMihomoCorruptStateAndSettingsFailClosed(t *testing.T) {
	for _, value := range []string{
		`{"generation":1,"lease":"","lease_until":1,"error_class":""}`,
		`{"generation":1,"lease":"short","lease_until":1900000000,"error_class":""}`,
		`{"generation":1,"lease":"","lease_until":0,"error_class":"synthetic-private-error"}`,
		`{"generation":1,"generation":2}`,
		`{"generation":1,"unexpected":true}`,
	} {
		t.Run(value, func(t *testing.T) {
			db := managedProxyStoreFixture(t)
			state := model.Option{Key: "internal.proxy_mihomo.state_secret", Value: value}
			require.NoError(t, db.Create(&state).Error)
			_, err := model.UpdateProxyMihomoSettings(t.Context(), model.ProxyMihomoSettingsInput{ListenHost: common.GetPointer("mihomo")})
			require.ErrorIs(t, err, model.ErrProxyStorage)
			assert.NotContains(t, err.Error(), "synthetic-private")
			var stored model.Option
			require.NoError(t, db.Where(&model.Option{Key: state.Key}).First(&stored).Error)
			assert.Equal(t, value, stored.Value, "corrupt coordination cannot be silently replaced")
		})
	}
	t.Run("collated stored setting is not an absent canonical setting", func(t *testing.T) {
		db := managedProxyStoreFixture(t)
		if !common.UsingMainDatabase(common.DatabaseTypeMySQL) {
			return
		}
		require.NoError(t, db.Exec("ALTER TABLE options MODIFY `key` varchar(191) CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci NOT NULL").Error)
		require.NoError(t, db.Create(&model.Option{Key: "próxy.mihomo_controller_url", Value: "https://synthetic-controller.invalid"}).Error)
		settings, err := model.GetProxyMihomoSettings(t.Context())
		assert.ErrorIs(t, err, model.ErrProxyStorage)
		assert.Nil(t, settings, "invalid configured identity must not be projected as disabled defaults")
	})
}

func TestManagedProxyMihomoPrivateOptionsNeverHydrateIntoOrdinarySettings(t *testing.T) {
	db := managedProxyStoreFixture(t)
	for _, key := range []string{"proxy.mihomo_secret", "internal.proxy_mihomo.state_secret", "proxy.mihomo_unknown_secret"} {
		require.NoError(t, db.Create(&model.Option{Key: key, Value: "synthetic-private-option"}).Error)
	}
	options, err := model.AllOption()
	require.NoError(t, err)
	encoded, err := common.Marshal(options)
	require.NoError(t, err)
	assert.NotContains(t, string(encoded), "synthetic-private-option")
}

func TestManagedProxyMihomoOversizedControllerResponseCannotActivateListeners(t *testing.T) {
	db := managedProxyStoreFixture(t)
	_, controller := managedMihomoNodeFixture(t, db, "mihomo", 17890)
	var checked bool
	_, err := (MihomoClient{Client: &http.Client{Transport: firstByteTestTransport(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(strings.Repeat("x", (8<<10)+1)))}, nil
	})}, CheckListener: func(context.Context, *model.Proxy) error { checked = true; return nil }}).Sync(t.Context())
	require.ErrorIs(t, err, ErrMihomoSync)
	assert.False(t, checked)
	proxies, _, err := model.ListProxies(t.Context(), model.ProxyFilter{}, 0, 10)
	require.NoError(t, err)
	require.Len(t, proxies, 1)
	assert.Equal(t, "disabled", proxies[0].Status)
	assert.NotEmpty(t, controller.URL)
}

func TestManagedProxyMihomoListenerRequiresRFC1929AndHonorsCancellation(t *testing.T) {
	for _, scenario := range []string{"authenticated", "no authentication", "wrong method version", "rejected", "cancelled", "truncated reply"} {
		t.Run(scenario, func(t *testing.T) {
			t.Setenv("CRYPTO_SECRET", "synthetic-socks-listener-key")
			listener, err := net.Listen("tcp", "127.0.0.1:0")
			require.NoError(t, err)
			t.Cleanup(func() { _ = listener.Close() })
			host, portText, err := net.SplitHostPort(listener.Addr().String())
			require.NoError(t, err)
			port, err := strconv.Atoi(portText)
			require.NoError(t, err)
			password, err := common.SealSecret([]byte("synthetic-socks-password"), "proxies/password/17")
			require.NoError(t, err)
			proxy := &model.Proxy{Id: 17, NodeId: common.GetPointer(7), Protocol: "socks5", Host: host, Port: port, Username: "synthetic-user", Password: password}
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			done := make(chan error, 1)
			go func() {
				connection, err := listener.Accept()
				if err != nil {
					done <- err
					return
				}
				defer connection.Close()
				_ = connection.SetDeadline(time.Now().Add(10 * time.Second))
				var greeting [3]byte
				_, err = io.ReadFull(connection, greeting[:])
				if err != nil || greeting != [3]byte{5, 1, 2} {
					done <- errors.New("unexpected SOCKS greeting")
					return
				}
				switch scenario {
				case "cancelled":
					cancel()
					var probe [1]byte
					_, err = connection.Read(probe[:])
					if err == nil {
						done <- errors.New("cancelled checker did not close the connection")
						return
					}
					done <- nil
					return
				case "truncated reply":
					_, err = connection.Write([]byte{5})
				case "no authentication":
					_, err = connection.Write([]byte{5, 0})
				case "wrong method version":
					_, err = connection.Write([]byte{4, 2})
				default:
					_, err = connection.Write([]byte{5, 2})
					var header [2]byte
					if err == nil {
						_, err = io.ReadFull(connection, header[:])
					}
					username := make([]byte, int(header[1]))
					if err == nil {
						_, err = io.ReadFull(connection, username)
					}
					var length [1]byte
					if err == nil {
						_, err = io.ReadFull(connection, length[:])
					}
					secret := make([]byte, int(length[0]))
					if err == nil {
						_, err = io.ReadFull(connection, secret)
					}
					if err == nil && (header[0] != 1 || string(username) != proxy.Username || string(secret) != "synthetic-socks-password") {
						err = errors.New("unexpected SOCKS authentication")
					}
					clear(secret)
					status := byte(0)
					if scenario == "rejected" {
						status = 1
					}
					if err == nil {
						_, err = connection.Write([]byte{1, status})
					}
				}
				done <- err
			}()
			err = CheckMihomoListener(ctx, proxy)
			if scenario == "authenticated" {
				assert.NoError(t, err)
			} else {
				assert.ErrorIs(t, err, ErrManagedProxyUnavailable)
			}
			select {
			case peerErr := <-done:
				require.NoError(t, peerErr)
			case <-t.Context().Done():
				t.Fatal("SOCKS peer did not finish")
			}
		})
	}
}

func TestManagedProxyMihomoTransportRejectsPendingReimportAndStaleClients(t *testing.T) {
	db := managedProxyStoreFixture(t)
	node, controller := managedMihomoNodeFixture(t, db, "mihomo", 17890)
	var proxy model.Proxy
	require.NoError(t, db.Where("node_id = ?", node.Id).First(&proxy).Error)
	_, err := NewManagedProxyHTTPClient(&proxy)
	assert.ErrorIs(t, err, ErrManagedProxyUnavailable)
	_, err = (MihomoClient{Client: controller.Client(), CheckListener: func(context.Context, *model.Proxy) error { return nil }}).Sync(t.Context())
	require.NoError(t, err)
	require.NoError(t, db.Where("node_id = ?", node.Id).First(&proxy).Error)
	client, err := NewManagedProxyHTTPClient(&proxy)
	require.NoError(t, err, "a successfully synchronized listener must be selectable")
	t.Cleanup(client.CloseIdleConnections)
	replacement := []byte("proxies: [{name: Node, type: ss, server: changed.invalid, port: 443, cipher: aes-256-gcm, password: synthetic-changed}]")
	_, err = ImportClashSubscription(t.Context(), ClashSubscriptionImport{SubscriptionID: node.SubscriptionId, Name: "Changed", Source: "file", Data: replacement})
	require.NoError(t, err)
	request, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "https://never-contact.invalid/", nil)
	require.NoError(t, err)
	response, err := client.Do(request)
	require.ErrorIs(t, err, ErrManagedProxyUnavailable, "a previously created client must revalidate before dispatch")
	assert.Nil(t, response)
	require.NoError(t, db.Where("node_id = ?", node.Id).First(&proxy).Error)
	_, err = NewManagedProxyHTTPClient(&proxy)
	assert.ErrorIs(t, err, ErrManagedProxyUnavailable)
}

func TestManagedProxyMihomoTransportRequiresAuthOnTheActualForwardingConnection(t *testing.T) {
	for _, allowAuth := range []bool{true, false} {
		t.Run(strconv.FormatBool(allowAuth), func(t *testing.T) {
			db := managedProxyStoreFixture(t)
			listener, err := net.Listen("tcp", "127.0.0.1:0")
			require.NoError(t, err)
			t.Cleanup(func() { _ = listener.Close() })
			host, portText, err := net.SplitHostPort(listener.Addr().String())
			require.NoError(t, err)
			port, err := strconv.Atoi(portText)
			require.NoError(t, err)
			node, controller := managedMihomoNodeFixture(t, db, host, port)
			_, err = (MihomoClient{Client: controller.Client(), CheckListener: func(context.Context, *model.Proxy) error { return nil }}).Sync(t.Context())
			require.NoError(t, err)
			var proxy model.Proxy
			require.NoError(t, db.Where("node_id = ?", node.Id).First(&proxy).Error)
			password, err := proxy.OpenPassword()
			require.NoError(t, err)
			defer clear(password)
			peer := make(chan error, 1)
			go func() {
				connection, err := listener.Accept()
				if err != nil {
					peer <- err
					return
				}
				defer connection.Close()
				_ = connection.SetDeadline(time.Now().Add(10 * time.Second))
				var header [2]byte
				if _, err = io.ReadFull(connection, header[:]); err != nil {
					peer <- err
					return
				}
				methods := make([]byte, int(header[1]))
				if _, err = io.ReadFull(connection, methods); err != nil {
					peer <- err
					return
				}
				if header[0] != 5 || string(methods) != string([]byte{2}) {
					peer <- errors.New("forwarding offered an unauthenticated SOCKS method")
					return
				}
				if !allowAuth {
					_, err = connection.Write([]byte{5, 0})
					peer <- err
					return
				}
				_, err = connection.Write([]byte{5, 2})
				if err == nil {
					_, err = io.ReadFull(connection, header[:])
				}
				user := make([]byte, int(header[1]))
				if err == nil {
					_, err = io.ReadFull(connection, user)
				}
				var length [1]byte
				if err == nil {
					_, err = io.ReadFull(connection, length[:])
				}
				secret := make([]byte, int(length[0]))
				if err == nil {
					_, err = io.ReadFull(connection, secret)
				}
				if err == nil && (header[0] != 1 || string(user) != proxy.Username || string(secret) != string(password)) {
					err = errors.New("forwarding used wrong SOCKS identity")
				}
				clear(secret)
				if err == nil {
					_, err = connection.Write([]byte{1, 0})
				}
				var connect [5]byte
				if err == nil {
					_, err = io.ReadFull(connection, connect[:])
				}
				if err == nil && (connect[0] != 5 || connect[1] != 1 || connect[2] != 0 || connect[3] != 3) {
					err = errors.New("unexpected SOCKS CONNECT")
				}
				destination := make([]byte, int(connect[4])+2)
				if err == nil {
					_, err = io.ReadFull(connection, destination)
				}
				if err == nil && string(destination[:len(destination)-2]) != "forward.invalid" {
					err = errors.New("unexpected forwarding host")
				}
				if err == nil {
					_, err = connection.Write([]byte{5, 0, 0, 1, 127, 0, 0, 1, 0, 1})
				}
				if err == nil {
					reader := bufio.NewReader(connection)
					request, readErr := http.ReadRequest(reader)
					err = readErr
					if err == nil {
						_ = request.Body.Close()
						_, err = io.WriteString(connection, "HTTP/1.1 200 OK\r\nContent-Length: 18\r\nConnection: close\r\n\r\nforwarded-via-node")
					}
				}
				peer <- err
			}()
			client, err := NewManagedProxyHTTPClient(&proxy)
			require.NoError(t, err)
			t.Cleanup(client.CloseIdleConnections)
			request, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://forward.invalid:8080/resource", nil)
			require.NoError(t, err)
			response, err := client.Do(request)
			if allowAuth {
				require.NoError(t, err)
				body, err := io.ReadAll(response.Body)
				require.NoError(t, err)
				require.NoError(t, response.Body.Close())
				assert.Equal(t, "forwarded-via-node", string(body))
			} else {
				require.Error(t, err)
				assert.Nil(t, response)
			}
			select {
			case err := <-peer:
				require.NoError(t, err)
			case <-time.After(10 * time.Second):
				t.Fatal("forwarding peer did not complete")
			}
		})
	}
}

func TestManagedProxyMihomoEverySyncUsesDistinctRuntimeNames(t *testing.T) {
	db := managedProxyStoreFixture(t)
	_, _ = managedMihomoNodeFixture(t, db, "mihomo", 17890)
	var names, listenerNames []string
	client := MihomoClient{Client: &http.Client{Transport: firstByteTestTransport(func(request *http.Request) (*http.Response, error) {
		var envelope struct {
			Payload string `json:"payload"`
		}
		require.NoError(t, common.DecodeJson(request.Body, &envelope))
		var config struct {
			Proxies []struct {
				Name string `yaml:"name"`
			} `yaml:"proxies"`
			Listeners []struct {
				Name  string `yaml:"name"`
				Proxy string `yaml:"proxy"`
			} `yaml:"listeners"`
		}
		require.NoError(t, yaml.Unmarshal([]byte(envelope.Payload), &config))
		require.Len(t, config.Proxies, 1)
		require.Len(t, config.Listeners, 1)
		assert.Equal(t, config.Proxies[0].Name, config.Listeners[0].Proxy)
		names = append(names, config.Proxies[0].Name)
		listenerNames = append(listenerNames, config.Listeners[0].Name)
		return &http.Response{StatusCode: http.StatusNoContent, Body: http.NoBody}, nil
	})}, CheckListener: func(context.Context, *model.Proxy) error { return nil }}
	for range 2 {
		_, err := client.Sync(t.Context())
		require.NoError(t, err)
	}
	require.Len(t, names, 2)
	assert.NotEqual(t, names[0], names[1], "late old config must not reuse the special-proxy name of a currently authenticated connection")
	assert.NotEqual(t, listenerNames[0], listenerNames[1], "old listener ownership must remain distinct from the new generation")
}

func TestManagedProxyFallbackResolvesOnlyUsableTargetsAndKeepsCycles(t *testing.T) {
	const now int64 = 1900000000
	source := model.Proxy{Id: 1, Status: "active", ExpiresAt: now - 1, FallbackMode: "proxy", BackupProxyId: common.GetPointer(2)}
	for _, test := range []struct {
		name    string
		mode    string
		backups map[int]model.Proxy
		want    *int
		change  bool
	}{
		{name: "none", mode: "none"},
		{name: "direct", mode: "direct", change: true},
		{name: "healthy backup", mode: "proxy", backups: map[int]model.Proxy{2: {Id: 2, Status: "active"}}, want: common.GetPointer(2), change: true},
		{name: "disabled backup skips to healthy", mode: "proxy", backups: map[int]model.Proxy{2: {Id: 2, Status: "disabled", FallbackMode: "proxy", BackupProxyId: common.GetPointer(3)}, 3: {Id: 3, Status: "active", ExpiresAt: now + 1}}, want: common.GetPointer(3), change: true},
		{name: "expired backup direct", mode: "proxy", backups: map[int]model.Proxy{2: {Id: 2, Status: "active", ExpiresAt: now, FallbackMode: "direct"}}, change: true},
		{name: "cycle", mode: "proxy", backups: map[int]model.Proxy{2: {Id: 2, Status: "disabled", FallbackMode: "proxy", BackupProxyId: common.GetPointer(1)}}},
		{name: "missing", mode: "proxy"},
		{name: "unsupported listener", mode: "proxy", backups: map[int]model.Proxy{2: {Id: 2, Status: "disabled", NodeId: common.GetPointer(7)}}},
	} {
		t.Run(test.name, func(t *testing.T) {
			current := source
			current.FallbackMode = test.mode
			byID := map[int]model.Proxy{1: current}
			for id, proxy := range test.backups {
				byID[id] = proxy
			}
			target, change := ResolveProxyFallbackTarget(current, byID, now)
			assert.Equal(t, test.want, target)
			assert.Equal(t, test.change, change)
		})
	}
}

// managedProxyDataFixture prepares a root session and the account/audit tables
// the DataProxy import rechecks under its own transaction.
func managedProxyDataFixture(t *testing.T) (model.AuthSessionIdentity, func(string) model.AuditEventDraft) {
	t.Helper()
	db := managedProxyStoreFixture(t)
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.UserSession{}, &model.Account{}, &model.AuditEventOutbox{}))
	root := model.User{Username: "proxy-data-root", Password: "unused-password-hash", Role: common.RoleRootUser,
		Status: common.UserStatusEnabled, Group: "default", AffCode: "proxy-data-root-aff", AuthVersion: 1}
	require.NoError(t, db.Create(&root).Error)
	session := model.UserSession{SID: "proxy-data-root-session", UserID: root.Id, Version: 1, UserAuthVersion: 1,
		Status: model.UserSessionStatusActive, RefreshHash: strings.Repeat("s", 64), ExpiresAt: time.Now().Add(time.Hour).Unix()}
	require.NoError(t, db.Create(&session).Error)
	identity := model.AuthSessionIdentity{UserID: root.Id, SessionID: session.SID, UserAuthVersion: 1, SessionVersion: 1}
	return identity, func(action string) model.AuditEventDraft {
		return model.AuditEventDraft{EventId: common.NewRequestId(), Action: action, ActorUserId: root.Id, ActorUsername: root.Username,
			ActorRole: common.RoleRootUser, Success: true}
	}
}

func TestManagedProxyDataImportReordersBackupUpdatesAtomically(t *testing.T) {
	for _, test := range []struct {
		name         string
		intermediate bool
		cycle        bool
		auditFailure bool
	}{
		{name: "reverse edge"},
		{name: "reverse through unchanged proxy", intermediate: true},
		{name: "reject final cycle", cycle: true},
		{name: "audit failure rolls back reversal", auditFailure: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			identity, audit := managedProxyDataFixture(t)
			payload := ProxyDataPayload{
				Type: "sub2api-data", Version: 1, Accounts: []AccountDataAccount{},
				Proxies: []AccountDataProxy{
					{Name: "Primary", Protocol: "http", Host: "z-primary.invalid", Port: 8080,
						FallbackMode: "proxy", BackupProxyName: "Backup"},
					{Name: "Backup", Protocol: "http", Host: "a-backup.invalid", Port: 8080},
				},
			}
			if test.intermediate {
				payload.Proxies = append(payload.Proxies, AccountDataProxy{
					Name: "Intermediate", Protocol: "http", Host: "m-intermediate.invalid", Port: 8080,
					FallbackMode: "proxy", BackupProxyName: "Primary",
				})
			}
			_, err := ImportManagedProxyData(t.Context(), payload, identity, audit("proxy.import"))
			require.NoError(t, err)
			before, total, err := model.ListProxies(t.Context(), model.ProxyFilter{}, 0, 10)
			require.NoError(t, err)
			if !test.cycle {
				payload.Proxies[0].FallbackMode, payload.Proxies[0].BackupProxyName = "none", ""
			}
			payload.Proxies[1].FallbackMode, payload.Proxies[1].BackupProxyName = "proxy", "Primary"
			if test.intermediate {
				payload.Proxies[1].BackupProxyName = "Intermediate"
				payload.Proxies = payload.Proxies[:2] // The intermediate edge stays outside the import.
			}
			if test.auditFailure {
				const callback = "test:proxy-data-audit-failure"
				require.NoError(t, model.DB.Callback().Create().Before("gorm:create").Register(callback, func(tx *gorm.DB) {
					if tx.Statement.Schema != nil && tx.Statement.Schema.Name == "AuditEventOutbox" {
						tx.AddError(errors.New("synthetic audit failure"))
					}
				}))
				t.Cleanup(func() { _ = model.DB.Callback().Create().Remove(callback) })
			}

			result, err := ImportManagedProxyData(t.Context(), payload, identity, audit("proxy.import"))
			if test.cycle {
				require.ErrorIs(t, err, model.ErrProxyInvalid)
			} else if test.auditFailure {
				require.ErrorIs(t, err, model.ErrProxyStorage)
			} else {
				require.NoError(t, err, "a valid final graph must not be rejected for a temporary cycle")
				assert.Zero(t, result.ProxyCreated)
				assert.Equal(t, 2, result.ProxyReused)
			}
			after, count, err := model.ListProxies(t.Context(), model.ProxyFilter{}, 0, 10)
			require.NoError(t, err)
			assert.Equal(t, total, count)
			var events int64
			require.NoError(t, model.DB.Model(&model.AuditEventOutbox{}).Where("action = ?", "proxy.import").Count(&events).Error)
			if test.cycle || test.auditFailure {
				assert.Equal(t, before, after, "rejection rolls back every proxy field")
				assert.EqualValues(t, 1, events, "rejected imports leave no audit event")
				return
			}
			byName := make(map[string]model.Proxy, len(after))
			for _, row := range after {
				byName[row.Name] = row
			}
			primary, backup := byName["Primary"], byName["Backup"]
			assert.Nil(t, primary.BackupProxyId)
			assert.Equal(t, "none", primary.FallbackMode)
			assert.Equal(t, "proxy", backup.FallbackMode)
			if test.intermediate {
				intermediate := byName["Intermediate"]
				assert.Equal(t, &intermediate.Id, backup.BackupProxyId)
				assert.Equal(t, &primary.Id, intermediate.BackupProxyId)
			} else {
				assert.Equal(t, &primary.Id, backup.BackupProxyId)
			}
			assert.EqualValues(t, 2, events, "one successful reversal adds one audit event")
		})
	}
}

func TestNodeEgressCertificateIdentityIsExactAndBoundToPeer(t *testing.T) {
	uri, err := url.Parse("spiffe://new-api/node/relay-node-a")
	require.NoError(t, err)
	certificate := &x509.Certificate{URIs: []*url.URL{uri}}
	assert.True(t, nodeEgressCertificateMatchesNode(certificate, "relay-node-a"))
	assert.False(t, nodeEgressCertificateMatchesNode(certificate, "relay-node-b"))
	request := &http.Request{TLS: &tls.ConnectionState{PeerCertificates: []*x509.Certificate{certificate}, VerifiedChains: [][]*x509.Certificate{{certificate}}}}
	assert.True(t, nodeEgressPeerMatches(request, "relay-node-a"))
	assert.False(t, nodeEgressPeerMatches(request, "relay-node-b"))

	for _, raw := range []string{
		"spiffe://new-api/node/relay-node-a/extra",
		"spiffe://new-api/node/relay-node-a?other=1",
		"spiffe://new-api/node/relay-node-a#fragment",
		"spiffe://other/node/relay-node-a",
		"spiffe://new-api/node/relay-node-a%2fother",
		"https://new-api/node/relay-node-a",
	} {
		t.Run(raw, func(t *testing.T) {
			parsed, err := url.Parse(raw)
			require.NoError(t, err)
			invalid := &x509.Certificate{URIs: []*url.URL{parsed}}
			assert.False(t, nodeEgressCertificateMatchesNode(invalid, "relay-node-a"))
		})
	}
	assert.False(t, nodeEgressCertificateMatchesNode(&x509.Certificate{URIs: []*url.URL{uri, uri}}, "relay-node-a"))
	assert.False(t, nodeEgressCertificateMatchesNode(&x509.Certificate{}, "relay-node-a"))
	assert.False(t, nodeEgressPeerMatches(&http.Request{TLS: &tls.ConnectionState{PeerCertificates: []*x509.Certificate{certificate}}}, "relay-node-a"),
		"a URI SAN without a verified chain is not an authenticated peer")
}

// TestNodeEgressProbeRefreshLargeClusterCoversAllTargets covers a directory
// larger than the round window: every round takes its bounded, contiguous
// window from the rotating cursor, never more than the worker budget at once,
// and successive rounds reach the targets the first round could not.
func TestNodeEgressProbeRefreshLargeClusterCoversAllTargets(t *testing.T) {
	const totalTargets = 300
	const pageSize = 64
	const maxPages = 4
	const concurrency = 16
	window := pageSize * maxPages
	now := common.GetTimestamp()
	targets := make([]nodeEgressProbeTarget, totalTargets)
	for index := range targets {
		targets[index] = nodeEgressProbeTarget{
			instance: &model.SystemInstance{NodeName: "probe-cluster-node-" + strconv.Itoa(index), StartedAt: int64(index + 1), LastSeenAt: now},
			info:     &SystemInstanceEgressInfo{RelayURL: "https://probe-cluster-" + strconv.Itoa(index) + ".invalid", Ready: true, ProtocolVersion: NodeEgressProtocolVersion},
		}
	}
	t.Cleanup(func() {
		nodeEgressProbes.Lock()
		defer nodeEgressProbes.Unlock()
		for _, target := range targets {
			delete(nodeEgressProbes.observations, nodeEgressProbeIdentity(target.instance, target.info))
		}
	})

	var cursor atomic.Uint64
	var calls atomic.Int32
	var active atomic.Int32
	var maximumActive atomic.Int32
	probe := func(_ context.Context, _ *model.SystemInstance, _ *SystemInstanceEgressInfo) NodeEgressProbeObservation {
		calls.Add(1)
		current := active.Add(1)
		for previous := maximumActive.Load(); current > previous && !maximumActive.CompareAndSwap(previous, current); previous = maximumActive.Load() {
		}
		defer active.Add(-1)
		checkedAt := now
		return NodeEgressProbeObservation{Eligible: true, CheckedAt: &checkedAt}
	}

	visited := make(map[string]bool, totalTargets)
	for round := range 2 {
		calls.Store(0)
		roundNow := now + int64(round)
		count := refreshNodeEgressProbeTargetsWithLimits(t.Context(), targets, roundNow, pageSize, maxPages, concurrency, &cursor, probe)
		assert.Equal(t, window, count, "one round takes its full bounded window")
		assert.EqualValues(t, window, calls.Load())
		assert.LessOrEqual(t, maximumActive.Load(), int32(concurrency), "the window never widens the worker budget")
		assert.Equal(t, uint64((round+1)*window), cursor.Load(), "the cursor advances by the round window")
		roundVisited := make(map[string]bool, window)
		for index := range window {
			target := targets[(round*window+index)%totalTargets]
			observation := NodeEgressProbeState(target.instance, target.info, roundNow)
			require.NotNil(t, observation.CheckedAt, "a probed target must carry its timestamp")
			roundVisited[target.instance.NodeName] = true
			visited[target.instance.NodeName] = true
		}
		assert.Len(t, roundVisited, window, "each round visits 256 distinct targets")
		assert.False(t, roundVisited[targets[(round*window+window)%totalTargets].instance.NodeName],
			"a round stops at its bounded window")
	}
	assert.Len(t, visited, totalTargets, "successive rounds cover every target in a 300-node directory")
}

func TestNodeEgressProbeRefreshRenewsExpiredObservationsWithinBounds(t *testing.T) {
	const now int64 = 1_900_000_000
	instance := &model.SystemInstance{NodeName: "probe-refresh-test-node", StartedAt: 100, LastSeenAt: now}
	info := &SystemInstanceEgressInfo{RelayURL: "https://probe-refresh-test.invalid", Ready: true, ProtocolVersion: NodeEgressProtocolVersion}
	checkedAt := now - int64(nodeEgressProbeMaxAge/time.Second) - 1
	recordNodeEgressProbe(instance, info, NodeEgressProbeObservation{Eligible: true, CheckedAt: &checkedAt}, now)
	assert.False(t, NodeEgressProbeState(instance, info, now).Eligible, "expired probe results cannot authorize a relay target")

	var cursor atomic.Uint64
	var calls atomic.Int32
	var active atomic.Int32
	var maximumActive atomic.Int32
	targets := make([]nodeEgressProbeTarget, 7)
	targets[0] = nodeEgressProbeTarget{instance: instance, info: info}
	for index := 1; index < len(targets); index++ {
		targets[index] = nodeEgressProbeTarget{
			instance: &model.SystemInstance{NodeName: "probe-refresh-test-node-" + strconv.Itoa(index), StartedAt: int64(index + 1), LastSeenAt: now},
			info:     &SystemInstanceEgressInfo{RelayURL: "https://probe-refresh-" + strconv.Itoa(index) + ".invalid", Ready: true, ProtocolVersion: NodeEgressProtocolVersion},
		}
	}
	t.Cleanup(func() {
		nodeEgressProbes.Lock()
		defer nodeEgressProbes.Unlock()
		for _, target := range targets {
			delete(nodeEgressProbes.observations, nodeEgressProbeIdentity(target.instance, target.info))
		}
	})
	var refreshNow atomic.Int64
	refreshNow.Store(now)
	started := make(chan struct{}, 3)
	release := make(chan struct{})
	var blockProbes atomic.Bool
	blockProbes.Store(true)
	probe := func(_ context.Context, _ *model.SystemInstance, _ *SystemInstanceEgressInfo) NodeEgressProbeObservation {
		calls.Add(1)
		current := active.Add(1)
		for previous := maximumActive.Load(); current > previous && !maximumActive.CompareAndSwap(previous, current); previous = maximumActive.Load() {
		}
		if blockProbes.Load() {
			started <- struct{}{}
			<-release
		}
		active.Add(-1)
		checked := refreshNow.Load()
		return NodeEgressProbeObservation{Eligible: true, CheckedAt: &checked}
	}
	refreshDone := make(chan int, 1)
	go func() {
		refreshDone <- refreshNodeEgressProbeTargetsWithLimits(t.Context(), targets, now, 2, 2, 3, &cursor, probe)
	}()
	for range 3 {
		select {
		case <-started:
		case <-time.After(time.Second):
			t.Fatal("refresh did not start its configured concurrent probes")
		}
	}
	close(release)
	refreshed := <-refreshDone
	assert.Equal(t, 4, refreshed, "a refresh pass is bounded by page size multiplied by page count")
	assert.EqualValues(t, 4, calls.Load())
	assert.EqualValues(t, 3, maximumActive.Load(), "probe execution uses but never exceeds its worker limit")
	assert.Equal(t, int64(now), *NodeEgressProbeState(targets[0].instance, targets[0].info, now).CheckedAt)

	calls.Store(0)
	blockProbes.Store(false)
	refreshNow.Store(now + 1)
	refreshed = refreshNodeEgressProbeTargetsWithLimits(t.Context(), targets, now+1, 2, 2, 3, &cursor, probe)
	assert.Equal(t, 4, refreshed, "the rotating bounded page wraps through the online set")
	assert.EqualValues(t, 4, calls.Load())
	assert.Equal(t, int64(now+1), *NodeEgressProbeState(instance, info, now+1).CheckedAt)
	assert.True(t, NodeEgressProbeState(instance, info, now+1).Eligible)
	assert.False(t, NodeEgressProbeState(instance, info, now+1+int64(nodeEgressProbeMaxAge/time.Second)+1).Eligible,
		"refreshed observations also expire at the configured age")

	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	assert.Zero(t, refreshNodeEgressProbeTargetsWithLimits(cancelled, targets, now+2, 2, 2, 3, &cursor, probe))
}

func TestManagedProxyDataImportExportKeepsBindingsAndDeletionGuards(t *testing.T) {
	identity, audit := managedProxyDataFixture(t)
	const backupName = "Data backup"
	payload := ProxyDataPayload{
		Type: "sub2api-data", Version: 1, Accounts: []AccountDataAccount{},
		Proxies: []AccountDataProxy{
			{Name: backupName, Protocol: "socks5", Host: "backup.invalid", Port: 1080,
				Username: "synthetic-backup-user", Password: "synthetic-backup-password", Status: "active"},
			{Name: "Data primary", Protocol: "http", Host: "primary.invalid", Port: 8080, Status: "active",
				FallbackMode: "proxy", BackupProxyName: backupName},
		},
	}
	imported, err := ImportManagedProxyData(t.Context(), payload, identity, audit("proxy.import"))
	require.NoError(t, err)
	assert.Equal(t, 2, imported.ProxyCreated)
	assert.Zero(t, imported.ProxyReused)

	rows, total, err := model.ListProxies(t.Context(), model.ProxyFilter{}, 0, 10)
	require.NoError(t, err)
	require.EqualValues(t, 2, total)
	byName := make(map[string]model.Proxy, len(rows))
	for i := range rows {
		byName[rows[i].Name] = rows[i]
	}
	primary, backup := byName["Data primary"], byName[backupName]
	require.NotZero(t, primary.Id)
	require.NotZero(t, backup.Id)
	assert.Equal(t, &backup.Id, primary.BackupProxyId, "the declared backup edge is written once every row exists")
	assert.Equal(t, "proxy", primary.FallbackMode)
	opened, err := backup.OpenPassword()
	require.NoError(t, err)
	assert.Equal(t, "synthetic-backup-password", string(opened))
	clear(opened)

	var events int64
	require.NoError(t, model.DB.Model(&model.AuditEventOutbox{}).Where("action = ?", "proxy.import").Count(&events).Error)
	assert.EqualValues(t, 1, events, "one import file is one durable audit event")

	reimported, err := ImportManagedProxyData(t.Context(), payload, identity, audit("proxy.import"))
	require.NoError(t, err)
	assert.Zero(t, reimported.ProxyCreated, "an unchanged file reuses the stored rows")
	assert.Equal(t, 2, reimported.ProxyReused)
	rows, total, err = model.ListProxies(t.Context(), model.ProxyFilter{}, 0, 10)
	require.NoError(t, err)
	require.EqualValues(t, 2, total)
	for i := range rows {
		assert.NotEqual(t, "synthetic-backup-password", rows[i].Password, "import stores an envelope, never the clear credential")
	}

	withAccounts := payload
	withAccounts.Accounts = []AccountDataAccount{{Name: "synthetic account", Platform: "anthropic", Type: "oauth",
		Credentials: map[string]common.RawMessage{"access_token": common.RawMessage(`"synthetic-access"`)}}}
	_, err = ImportManagedProxyData(t.Context(), withAccounts, identity, audit("proxy.import"))
	assert.ErrorIs(t, err, model.ErrProxyInvalid, "a proxy-only import cannot silently create accounts")

	exported, err := ExportManagedProxyData(t.Context(), []int{primary.Id})
	require.NoError(t, err)
	assert.Len(t, exported.Proxies, 2, "the export closes over the backup chain")
	assert.Empty(t, exported.Accounts)
	exportedByName := make(map[string]AccountDataProxy, len(exported.Proxies))
	for _, item := range exported.Proxies {
		exportedByName[item.Name] = item
	}
	assert.Equal(t, "proxy", exportedByName["Data primary"].FallbackMode)
	assert.Equal(t, backupName, exportedByName["Data primary"].BackupProxyName)
	assert.Equal(t, "synthetic-backup-password", exportedByName[backupName].Password, "export is the only surface allowed to return clear credentials")
	assert.Contains(t, exportedByName[backupName].ProxyKey, "backup.invalid", "the exported key stays the credential identity")
	assert.Equal(t, 1080, exportedByName[backupName].Port)

	require.NoError(t, model.DB.Model(&model.Proxy{}).Where("id = ?", backup.Id).Update("node_id", 4242).Error)
	_, err = ExportManagedProxyData(t.Context(), []int{primary.Id})
	assert.ErrorIs(t, err, model.ErrProxyInvalid, "a listener-backed row is infrastructure, not portable proxy data")
	require.NoError(t, model.DB.Model(&model.Proxy{}).Where("id = ?", backup.Id).Update("node_id", nil).Error)

	activeAccount, err := model.CreateAccount(t.Context(), model.AccountInput{
		Name: common.GetPointer("proxy data active"), Platform: common.GetPointer("anthropic"), Type: common.GetPointer("oauth"),
		Credentials: map[string]common.RawMessage{"access_token": common.RawMessage(`"synthetic-active"`)}})
	require.NoError(t, err)
	pausedAccount, err := model.CreateAccount(t.Context(), model.AccountInput{
		Name: common.GetPointer("proxy data paused"), Platform: common.GetPointer("anthropic"), Type: common.GetPointer("oauth"),
		Status: common.GetPointer("disabled"), Credentials: map[string]common.RawMessage{"access_token": common.RawMessage(`"synthetic-paused"`)}})
	require.NoError(t, err)
	require.NoError(t, model.DB.Model(&model.Account{}).Where("id IN ?", []int{activeAccount.Id, pausedAccount.Id}).Update("proxy_id", backup.Id).Error)

	counts, err := model.ManagedProxyAccountCounts(t.Context(), []int{backup.Id, primary.Id, 999999})
	require.NoError(t, err)
	assert.EqualValues(t, 2, counts[backup.Id])
	assert.Zero(t, counts[primary.Id])
	assert.NotContains(t, counts, 999999)
	stats, err := model.GetManagedProxyAccountStats(t.Context(), backup.Id)
	require.NoError(t, err)
	assert.EqualValues(t, 2, stats.Total)
	assert.EqualValues(t, 1, stats.Active, "only the account the relay may use counts as active")

	_, err = model.MutateManagedProxies(t.Context(), identity, "delete", []int{backup.Id}, nil, audit("proxy.delete"))
	require.ErrorIs(t, err, model.ErrProxyInUse, "a proxy bound to accounts or used as a backup stays")

	require.NoError(t, model.DB.Model(&model.Account{}).Where("id IN ?", []int{activeAccount.Id, pausedAccount.Id}).Update("proxy_id", nil).Error)
	require.ErrorIs(t, model.DeleteProxy(t.Context(), backup.Id), model.ErrProxyInUse,
		"unbinding every account still leaves the primary's fallback edge in place")
	_, err = model.UpdateProxy(t.Context(), primary.Id, model.ProxyInput{FallbackMode: common.GetPointer("none"), BackupProxyId: common.GetPointer(0)})
	require.NoError(t, err)
	require.NoError(t, model.DeleteProxy(t.Context(), backup.Id))
	require.NoError(t, model.DeleteProxy(t.Context(), primary.Id))
	var deleted model.Proxy
	require.NoError(t, model.DB.Unscoped().First(&deleted, backup.Id).Error)
	assert.True(t, deleted.DeletedAt.Valid)
	assert.Empty(t, deleted.Password, "deletion erases the credential envelope")
	assert.Nil(t, deleted.NameKey, "deletion releases the display name identity")
}

func TestManagedProxyClashCatalogReportsGroupsCycleAndMappingHints(t *testing.T) {
	const syntheticYAML = `proxies:
  - {name: SS-1, type: ss, server: ss-1.invalid, port: 443, cipher: aes-256-gcm, password: synthetic-ss-1}
  - {name: VM-WS, type: vmess, server: ws.invalid, port: 443, uuid: 00000000-0000-4000-8000-000000000001, alterId: 0, cipher: auto, network: ws}
  - {name: Plain-HTTP, type: http, server: plain.invalid, port: 8080, username: synthetic-user, password: synthetic-password}
  - {name: Unknown, type: future-transport, password: synthetic-unsupported}
proxy-groups:
  - {name: Select, type: select, proxies: [SS-1, VM-WS, DIRECT]}
  - {name: Auto, type: url-test, proxies: [Select, REJECT, Plain-HTTP]}
  - {name: Fallback, type: fallback, proxies: [Auto]}
  - {name: Loop-A, type: select, proxies: [Loop-B]}
  - {name: Loop-B, type: load-balance, proxies: [Loop-A]}
  - {name: Self-Loop, type: select, proxies: [Self-Loop, SS-1]}
  - {name: Into-Loop, type: fallback, proxies: [Loop-A]}
  - {name: Unknown-Mode, type: weird-mode, proxies: [SS-1]}
`
	parsed, err := ParseClashSubscription([]byte(syntheticYAML))
	require.NoError(t, err)
	catalog := BuildClashSubscriptionCatalogWithMihomo(parsed, true)
	require.Len(t, catalog.Nodes, 4)
	nodes := map[string]ClashNodeCatalogEntry{}
	for _, node := range catalog.Nodes {
		nodes[node.Name] = node
	}
	assert.True(t, nodes["SS-1"].Supported)
	assert.True(t, nodes["SS-1"].MihomoEnabled)
	disabled := BuildClashSubscriptionCatalogWithMihomo(parsed, false)
	for _, node := range disabled.Nodes {
		assert.False(t, node.MihomoEnabled, "disabled sidecar never reports a node as enabled: %s", node.Name)
	}
	assert.True(t, disabled.Nodes[0].Supported, "protocol support is independent of the sidecar setting")
	assert.Equal(t, []string{"Select", "Self-Loop", "Unknown-Mode"}, nodes["SS-1"].Groups)
	assert.False(t, nodes["Unknown"].Supported)
	assert.False(t, nodes["Unknown"].MihomoEnabled)
	assert.NotEmpty(t, nodes["Unknown"].UnsupportedReason)
	assert.NotContains(t, nodes["Unknown"].UnsupportedReason, "synthetic")
	assert.Equal(t, []string{"Auto"}, nodes["Plain-HTTP"].Groups)
	groups := map[string]ClashGroupCatalogEntry{}
	for _, group := range catalog.Groups {
		groups[group.Name] = group
	}
	selectGroup := groups["Select"]
	assert.Equal(t, "select", selectGroup.Kind)
	assert.Equal(t, []string{"SS-1", "VM-WS"}, selectGroup.Members)
	assert.Equal(t, []string{}, selectGroup.Groups)
	assert.Equal(t, []string{"DIRECT"}, selectGroup.Builtins)
	autoGroup := groups["Auto"]
	assert.Equal(t, "url-test", autoGroup.Kind)
	assert.Equal(t, []string{"Plain-HTTP"}, autoGroup.Members)
	assert.Equal(t, []string{"Select"}, autoGroup.Groups)
	assert.Equal(t, []string{"REJECT"}, autoGroup.Builtins)
	assert.Equal(t, []string{"Auto"}, groups["Fallback"].Groups)
	assert.True(t, groups["Loop-A"].HasCycle)
	assert.True(t, groups["Loop-B"].HasCycle)
	assert.True(t, groups["Self-Loop"].HasCycle)
	assert.False(t, groups["Into-Loop"].HasCycle, "a group that only points into a cycle never reaches itself")
	assert.Equal(t, "fallback", groups["Into-Loop"].Kind)
	assert.False(t, groups["Select"].HasCycle)
	assert.False(t, groups["Auto"].HasCycle)
	assert.False(t, groups["Fallback"].HasCycle)
	assert.Equal(t, "fallback", groups["Fallback"].Kind)
	assert.Equal(t, "other", groups["Unknown-Mode"].Kind)
	assert.Equal(t, "load-balance", groups["Loop-B"].Kind)
	encoded, err := common.Marshal(catalog)
	require.NoError(t, err)
	assert.NotContains(t, string(encoded), "synthetic-ss-1")
	assert.NotContains(t, string(encoded), "synthetic-password")
	assert.NotContains(t, string(encoded), "synthetic-unsupported")
}

func TestManagedProxyClashCatalogParsesFullMappingGroupsWithoutBreakingNodeVocabulary(t *testing.T) {
	const syntheticYAML = `proxies:
  - {name: Node, type: ss, server: node.invalid, port: 443, cipher: aes-256-gcm, password: synthetic-node}
proxy-groups:
  - {name: Group, type: select, url: http://probe.synthetic.invalid/health, interval: 60, proxies: [Node, DIRECT]}
`
	parsed, err := ParseClashSubscription([]byte(syntheticYAML))
	require.NoError(t, err)
	require.Len(t, parsed.Groups, 1)
	assert.Equal(t, "select", parsed.Groups[0].Type)
	assert.Equal(t, []string{"Node", "DIRECT"}, parsed.Groups[0].Proxies)
}

func TestManagedProxyClashDirectProxyInputConvertsPlainNodesOnly(t *testing.T) {
	managedProxyStoreFixture(t)
	result, err := ImportClashSubscription(t.Context(), ClashSubscriptionImport{Name: "Direct nodes", Source: "file", Data: []byte(`proxies:
  - {name: Plain-HTTP, type: http, server: plain.invalid, port: 8080, username: synthetic-user, password: synthetic-password}
  - {name: Plain-SOCKS, type: socks5, server: socks.invalid, port: 1080, username: synthetic-user, password: synthetic-password}
  - {name: SS-1, type: ss, server: ss-1.invalid, port: 443, cipher: aes-256-gcm, password: synthetic-ss-1}
  - {name: Plain-SOCKS-TLS, type: socks5, server: socks.invalid, port: 1080, tls: true}
  - {name: Plain-HTTP-SNI, type: http, server: plain.invalid, port: 8443, tls: true, sni: sni.invalid}
  - {name: Plain-HTTP-TLS, type: http, server: plain.invalid, port: 8443, tls: true}
  - {name: Unknown, type: future-transport, password: synthetic-unsupported}
`)})
	require.NoError(t, err)
	require.NotNil(t, result.Catalog)
	for _, node := range result.Catalog.Nodes {
		assert.False(t, node.MihomoEnabled, "the fixture has no sidecar configured: %s", node.Name)
	}
	nodes, _, err := model.ListProxyNodes(t.Context(), result.SubscriptionID, 0, 20)
	require.NoError(t, err)
	require.Len(t, nodes, 7)
	byName := map[string]*model.ProxyNode{}
	for i := range nodes {
		byName[nodes[i].Name] = &nodes[i]
	}
	input, err := DirectProxyInput(byName["Plain-HTTP"])
	require.ErrorIs(t, err, ErrClashNodeNotUsable, "a node that is not enabled cannot be handed out")
	assert.Nil(t, input)
	_, err = model.SetProxyNodeEnabled(t.Context(), byName["Plain-HTTP"].Id, true)
	require.ErrorIs(t, err, model.ErrProxyMihomoDisabled)
	direct := byName["Plain-HTTP"]
	direct.Enabled = true
	input, err = DirectProxyInput(direct)
	require.NoError(t, err)
	assert.Equal(t, "http", *input.Protocol)
	assert.Equal(t, "plain.invalid", *input.Host)
	assert.Equal(t, 8080, *input.Port)
	assert.Equal(t, "synthetic-user", *input.Username)
	assert.Equal(t, "synthetic-password", *input.Password)
	assert.Equal(t, "Clash Plain-HTTP", *input.Name)
	socks := byName["Plain-SOCKS"]
	socks.Enabled = true
	input, err = DirectProxyInput(socks)
	require.NoError(t, err)
	assert.Equal(t, "socks5", *input.Protocol)
	assert.Equal(t, 1080, *input.Port)
	created, err := model.CreateProxy(t.Context(), *input)
	require.NoError(t, err)
	assert.Equal(t, "socks5", created.Protocol)
	sniTLS := byName["Plain-HTTP-SNI"]
	sniTLS.Enabled = true
	_, err = DirectProxyInput(sniTLS)
	assert.ErrorIs(t, err, ErrClashNodeNotDirect, "an unrepresentable transport option is refused, not downgraded")
	socksTLS := byName["Plain-SOCKS-TLS"]
	socksTLS.Enabled = true
	_, err = DirectProxyInput(socksTLS)
	assert.ErrorIs(t, err, ErrClashNodeNotDirect, "managed socks5 cannot express a TLS handshake to the proxy")
	plainHTTPS := byName["Plain-HTTP-TLS"]
	require.NotNil(t, plainHTTPS, "the TLS-only HTTP node is imported")
	plainHTTPS.Enabled = true
	httpsInput, err := DirectProxyInput(plainHTTPS)
	require.NoError(t, err)
	assert.Equal(t, "https", *httpsInput.Protocol, "a TLS-only HTTP node must stay TLS upstream")
	assert.Equal(t, "Clash Plain-HTTP-TLS", *httpsInput.Name)
	created, err = model.CreateProxy(t.Context(), *httpsInput)
	require.NoError(t, err)
	assert.Equal(t, "https", created.Protocol)
	for _, bound := range []struct {
		name  string
		valid bool
	}{
		{strings.Repeat("n", 94), true},
		{strings.Repeat("n", 95), false},
		{strings.Repeat("n", 255), false},
	} {
		candidate := *plainHTTPS
		candidate.Name = bound.name
		converted, err := DirectProxyInput(&candidate)
		if !bound.valid {
			require.ErrorIs(t, err, ErrClashNodeNameTooLong, "%d runes plus the prefix cannot produce a savable proxy", len(bound.name))
			assert.Nil(t, converted)
			continue
		}
		require.NoError(t, err)
		assert.Equal(t, directProxyNamePrefix+bound.name, *converted.Name)
		saved, err := model.CreateProxy(t.Context(), *converted)
		require.NoError(t, err, "94 runes plus the prefix fits the 100-rune limit")
		assert.Equal(t, directProxyNamePrefix+bound.name, saved.Name)
	}
	ss := byName["SS-1"]
	ss.Enabled = true
	_, err = DirectProxyInput(ss)
	assert.ErrorIs(t, err, ErrClashNodeNotUsable)
	_, err = DirectProxyInput(byName["Unknown"])
	assert.ErrorIs(t, err, ErrClashNodeNotUsable)
	_, err = DirectProxyInput(nil)
	assert.ErrorIs(t, err, ErrClashNodeNotUsable)
}

// TestManagedProxyClashDirectTLSNodeReachesTLSOnlyUpstream converts a TLS-only
// Clash HTTP node for direct use and requires it to reach an HTTPS-only
// upstream proxy. A plain HTTP target over an HTTPS proxy does not use
// CONNECT: the standard transport hands the GET to the proxy inside TLS.
// The fixture therefore accepts only a GET whose request.TLS is set and
// whose request URI names the actual target host, and counts each success.
// A downgraded plaintext http:// proxy fails the handshake or gets an HTTP
// 400 from the TLS listener; neither reaches the success counter.
func TestManagedProxyClashDirectTLSNodeReachesTLSOnlyUpstream(t *testing.T) {
	_ = managedProxyStoreFixture(t)
	var successes atomic.Int32
	upstream := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		if request.TLS == nil || request.Method != http.MethodGet || request.URL.Host != "upstream.synthetic.invalid" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		successes.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	upstream.StartTLS()
	t.Cleanup(upstream.Close)
	upstreamAddress := upstream.Listener.Addr().(*net.TCPAddr)
	// The fixture is the only certificate the test clients trust.
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: upstream.Certificate().Raw})
	pool := x509.NewCertPool()
	require.True(t, pool.AppendCertsFromPEM(certPEM))
	trustFixture := func(client *http.Client) *http.Client {
		transport, ok := client.Transport.(*http.Transport)
		require.True(t, ok)
		require.NotNil(t, transport.TLSClientConfig)
		transport.TLSClientConfig.RootCAs = pool.Clone()
		return client
	}
	sealedNode, err := common.SealSecret([]byte(`{"name":"TLS-HTTP","type":"http","server":"`+upstreamAddress.IP.String()+`","port":`+strconv.Itoa(upstreamAddress.Port)+`,"tls":true}`), "proxy_nodes/config/4242")
	require.NoError(t, err)
	tlsNode, err := DirectProxyInput(&model.ProxyNode{Id: 4242, Name: "TLS-HTTP", Type: "http", Server: upstreamAddress.IP.String(), Port: upstreamAddress.Port, Supported: true, Enabled: true, Config: sealedNode})
	require.NoError(t, err)
	require.Equal(t, "https", *tlsNode.Protocol)
	createdDirect, err := model.CreateProxy(t.Context(), *tlsNode)
	require.NoError(t, err)
	storedDirect, err := model.GetProxy(t.Context(), createdDirect.Id)
	require.NoError(t, err)
	directClient, err := NewManagedProxyHTTPClient(storedDirect)
	require.NoError(t, err)
	directClient = trustFixture(directClient)
	response, err := directClient.Get("http://upstream.synthetic.invalid/")
	require.NoError(t, err, "the converted TLS HTTP proxy reaches the HTTPS-only upstream proxy")
	_, _ = io.Copy(io.Discard, response.Body)
	_ = response.Body.Close()
	directClient.CloseIdleConnections()
	assert.Equal(t, http.StatusOK, response.StatusCode)
	assert.EqualValues(t, 1, successes.Load(), "the upstream answered one GET inside TLS for the target host")
	// The client checked the fixture certificate: without it the same request
	// fails during the handshake and never reaches the handler.
	successesBeforeUntrusted := successes.Load()
	untrustedClient, err := NewManagedProxyHTTPClient(storedDirect)
	require.NoError(t, err)
	untrustedResponse, err := untrustedClient.Get("http://upstream.synthetic.invalid/")
	if err == nil {
		_, _ = io.Copy(io.Discard, untrustedResponse.Body)
		_ = untrustedResponse.Body.Close()
	}
	untrustedClient.CloseIdleConnections()
	assert.Error(t, err, "the fixture certificate is trusted only by the test client")
	assert.Equal(t, successesBeforeUntrusted, successes.Load(), "the untrusted client's request never reaches the handler")
	createdPlain, err := model.CreateProxy(t.Context(), model.ProxyInput{Name: common.GetPointer("Clash Plain-Downgraded"), Protocol: common.GetPointer("http"), Host: tlsNode.Host, Port: tlsNode.Port})
	require.NoError(t, err)
	plainClient, err := NewManagedProxyHTTPClient(createdPlain)
	require.NoError(t, err)
	successesBeforePlain := successes.Load()
	plainResponse, err := plainClient.Get("http://upstream.synthetic.invalid/")
	if err != nil {
		plainClient.CloseIdleConnections()
		assert.Error(t, err, "the plaintext attempt is refused at the transport level")
		assert.Equal(t, successesBeforePlain, successes.Load(), "a refused plaintext attempt never succeeds")
		return
	}
	_, _ = io.Copy(io.Discard, plainResponse.Body)
	_ = plainResponse.Body.Close()
	plainClient.CloseIdleConnections()
	assert.Equal(t, http.StatusBadRequest, plainResponse.StatusCode, "the TLS listener rejects a plaintext request with 400")
	assert.Equal(t, successesBeforePlain, successes.Load(), "a rejected plaintext request never increments the success count")
}

func TestManagedProxyProbeTargetGuardRejectsPrivateAndLocalDestinations(t *testing.T) {
	for _, allowed := range []string{
		"http://ip-api.com/json/?lang=zh-CN",
		"http://api64.ipify.org?format=json",
		"https://api.openai.com/v1/models",
		"https://generativelanguage.googleapis.com/$discovery/rest?version=v1beta",
		"https://api.x.ai/v1/models",
	} {
		assert.True(t, ProbeTargetAllowed(allowed), allowed)
	}
	for _, rejected := range []string{
		"http://localhost:3000/api/option",
		"http://localhost./x",
		"http://svc.localhost/x",
		"http://127.0.0.1:9090/configs",
		"http://[::1]:8080/",
		"http://10.0.0.8/",
		"http://192.168.1.20/",
		"http://172.16.5.5/",
		"http://169.254.169.254/latest/meta-data/",
		"http://0.0.0.0/",
		"http://127.1/",
		"ftp://ip-api.com/json/",
		"http://user:pass@ip-api.com/json/",
		"http://ip-api.com/json/#frag",
		"",
		"not a url",
		"http://2130706433/",
		"http://0x7f.1/",
		"http://010.0.0.1/",
		"http://127.0.0.1./",
	} {
		assert.False(t, ProbeTargetAllowed(rejected), rejected)
	}
	for _, numericPublic := range []string{"http://134744072/", "http://0x08.0x08.0x08.0x08/"} {
		assert.True(t, ProbeTargetAllowed(numericPublic), numericPublic)
	}
}

func TestManagedProxyUnsafeTargetsNeverReachTheProxy(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		calls.Add(1)
		_, _ = io.WriteString(w, `{"ip":"203.0.113.7"}`)
	}))
	t.Cleanup(server.Close)
	proxy := managedProxyFixture(t, server)
	for _, target := range []string{"http://127.0.0.1:9090/configs", "http://169.254.169.254/latest/meta-data/"} {
		_, err := (ProxyProber{ExitTargets: []ProxyExitTarget{{URL: target, Parser: "ipify"}}}).Probe(t.Context(), proxy)
		require.Error(t, err)
		_, err = (ProxyProber{QualityTargets: []ProxyQualityTarget{{Name: "bad", URL: target, AllowedStatuses: []int{200}}}}).CheckQuality(t.Context(), proxy)
		require.Error(t, err)
	}
	_, err := (ProxyProber{ExitTargets: []ProxyExitTarget{{URL: "http://127.0.0.1:9090/configs", Parser: "ipify"}},
		QualityTargets: []ProxyQualityTarget{{Name: "ok", URL: "http://ip-api.com/json/", AllowedStatuses: []int{200}}}}).CheckQuality(t.Context(), proxy)
	require.Error(t, err)
	assert.Zero(t, calls.Load(), "a rejected target never reaches the proxy")
}

func TestManagedProxySub2APIDataPayloadLinksAccountsAndRoundTrips(t *testing.T) {
	db := managedProxyStoreFixture(t)
	require.NoError(t, db.AutoMigrate(&model.Account{}, &model.AccountProxyEscrow{}, &model.AuditEventOutbox{}))
	const proxyKey = "http|edge.invalid|8080|synthetic-user|synthetic-edge-password"
	const backupKey = "socks5|backup.invalid|1080||synthetic-backup-password"
	payload := AccountDataPayload{
		Type: "sub2api-data", Version: 1, ExportedAt: "2026-01-02T03:04:05Z",
		Proxies: []AccountDataProxy{
			{ProxyKey: proxyKey, Name: "Edge", Protocol: "http", Host: "edge.invalid", Port: 8080, Username: "synthetic-user", Password: "synthetic-edge-password", Status: "active", FallbackMode: "proxy", BackupProxyName: "Backup", ExpiryWarnDays: 7},
			{ProxyKey: backupKey, Name: "Backup", Protocol: "socks5", Host: "backup.invalid", Port: 1080, Password: "synthetic-backup-password", Status: "inactive", FallbackMode: "direct", ExpiryWarnDays: 3},
		},
		Accounts: []AccountDataAccount{},
	}
	linked := AccountDataAccount{Name: "Linked", Platform: "anthropic", Type: "oauth", Credentials: map[string]common.RawMessage{"access_token": common.RawMessage(`"synthetic-linked-access"`)}, ProxyKey: common.GetPointer(proxyKey), Concurrency: 3, Priority: 50}
	unlinked := AccountDataAccount{Name: "Unlinked", Platform: "openai", Type: "oauth", Credentials: map[string]common.RawMessage{"access_token": common.RawMessage(`"synthetic-unlinked-access"`)}, Concurrency: 3, Priority: 50}
	payload.Accounts = []AccountDataAccount{linked, unlinked}
	result, err := importAccountDataForTest(t, payload)
	require.NoError(t, err)
	assert.Equal(t, 2, result.ProxyCreated)
	assert.Equal(t, 2, result.AccountCreated)
	require.Empty(t, result.Errors)

	proxies, total, err := model.ListProxies(t.Context(), model.ProxyFilter{}, 0, 10)
	require.NoError(t, err)
	require.EqualValues(t, 2, total)
	byName := make(map[string]model.Proxy, len(proxies))
	for i := range proxies {
		byName[proxies[i].Name] = proxies[i]
		assert.NotEqual(t, "synthetic-edge-password", proxies[i].Password, "password is stored sealed")
		assert.True(t, strings.HasPrefix(proxies[i].Password, "v1:") || strings.HasPrefix(proxies[i].Password, "v2:") || proxies[i].Password == "")
	}
	edge, backup := byName["Edge"], byName["Backup"]
	require.NotZero(t, edge.Id)
	require.NotZero(t, backup.Id)
	assert.Equal(t, "disabled", backup.Status, "inactive proxies map onto the management status")
	require.NotNil(t, edge.BackupProxyId, "the primary keeps its fallback edge to the backup row in the database")
	assert.Equal(t, backup.Id, *edge.BackupProxyId)
	assert.Equal(t, "proxy", edge.FallbackMode)

	rows, _, err := model.ListAccounts(t.Context(), model.AccountFilter{}, 0, 10)
	require.NoError(t, err)
	require.Len(t, rows, 2)
	byAccount := map[string]model.Account{}
	for _, row := range rows {
		byAccount[row.Name] = row
	}
	require.NotNil(t, byAccount["Linked"].ProxyId)
	assert.Equal(t, edge.Id, *byAccount["Linked"].ProxyId, "account is bound to the materialised proxy row")
	assert.Nil(t, byAccount["Unlinked"].ProxyId)
	assert.NotContains(t, byAccount["Linked"].Extra, "synthetic-edge-password")
	assert.NotContains(t, byAccount["Linked"].Credentials, "synthetic-linked-access")
	counts, err := model.ManagedProxyAccountCounts(t.Context(), []int{edge.Id, backup.Id})
	require.NoError(t, err)
	assert.EqualValues(t, 1, counts[edge.Id])
	assert.Zero(t, counts[backup.Id])

	// Re-import the exported payload: rows are reused, edges and statuses kept.
	exportedForReimport, err := ExportAccountData(t.Context(), []int{byAccount["Linked"].Id})
	require.NoError(t, err)
	reimported, err := importAccountDataForTest(t, *exportedForReimport)
	require.NoError(t, err)
	assert.Zero(t, reimported.ProxyCreated, "re-import reuses the stored proxy rows")
	assert.Equal(t, 2, reimported.ProxyReused)
	assert.Equal(t, 1, reimported.AccountCreated)
	_, total, err = model.ListProxies(t.Context(), model.ProxyFilter{}, 0, 10)
	require.NoError(t, err)
	assert.EqualValues(t, 2, total)
	edgeAgain, err := model.GetProxy(t.Context(), edge.Id)
	require.NoError(t, err)
	assert.True(t, edgeAgain.Password == edge.Password, "re-import leaves the stored sealed credential untouched")

	exported, err := ExportAccountData(t.Context(), []int{byAccount["Linked"].Id})
	require.NoError(t, err)
	require.Len(t, exported.Accounts, 1)
	require.NotNil(t, exported.Accounts[0].ProxyKey)
	assert.Equal(t, proxyKey, *exported.Accounts[0].ProxyKey)
	require.Len(t, exported.Proxies, 2, "export carries the bound proxy and its escrowed backup chain")
	assert.Equal(t, "Edge", exported.Proxies[0].Name)
	assert.Equal(t, "Backup", exported.Proxies[0].BackupProxyName)
	assert.Equal(t, "proxy", exported.Proxies[0].FallbackMode)
	assert.Equal(t, "Backup", exported.Proxies[1].Name)
	assert.Equal(t, "direct", exported.Proxies[1].FallbackMode)
	encoded, err := common.Marshal(exported)
	require.NoError(t, err)
	assert.Contains(t, string(encoded), "synthetic-edge-password", "export is the only surface carrying clear credentials")
	encodedResult, err := common.Marshal(result)
	require.NoError(t, err)
	for _, secret := range []string{"synthetic-edge-password", "synthetic-backup-password", "synthetic-linked-access", proxyKey} {
		assert.NotContains(t, string(encodedResult), secret)
	}

	// The bound proxy is protected by the deletion guard through the real binding.
	err = model.DeleteProxy(t.Context(), edge.Id)
	assert.ErrorIs(t, err, model.ErrProxyInUse)
	// A listener-backed proxy is infrastructure and cannot be bound or exported.
	require.NoError(t, db.Model(&model.Proxy{}).Where("id = ?", backup.Id).Update("node_id", 9001).Error)
	require.Error(t, db.WithContext(t.Context()).Transaction(func(tx *gorm.DB) error {
		return model.SetAccountProxyTx(tx, byAccount["Linked"].Id, &backup.Id)
	}))
}

func TestAccountDataReviewRoundOneRegressions(t *testing.T) {
	db := managedProxyStoreFixture(t)
	require.NoError(t, db.AutoMigrate(&model.Account{}, &model.AccountProxyEscrow{}))

	const primaryKey = "synthetic-review-primary"
	const backupKey = "synthetic-review-backup"
	backup := AccountDataProxy{ProxyKey: backupKey, Name: "Review Backup", Protocol: "socks5", Host: "review-backup.invalid", Port: 1080, Password: "synthetic-review-backup-password", Status: "active", FallbackMode: "direct", ExpiryWarnDays: 7}
	primary := AccountDataProxy{ProxyKey: primaryKey, Name: "Review Primary", Protocol: "http", Host: "review-primary.invalid", Port: 8080, Password: "synthetic-review-primary-password", Status: "active", FallbackMode: "proxy", BackupProxyName: "Review Backup", ExpiryWarnDays: 7}
	account := AccountDataAccount{Name: "review account", Platform: "anthropic", Type: "oauth", Credentials: map[string]common.RawMessage{"access_token": common.RawMessage(`"synthetic-review-access"`)}, ProxyKey: common.GetPointer(primaryKey), Concurrency: 3, Priority: 50}
	imported, err := importAccountDataForTest(t, AccountDataPayload{Proxies: []AccountDataProxy{primary, backup}, Accounts: []AccountDataAccount{account}})
	require.NoError(t, err)
	require.Equal(t, 1, imported.AccountCreated)
	require.Empty(t, imported.Errors)

	// (4) The primary/backup edge is persisted on the real rows.
	proxies, _, err := model.ListProxies(t.Context(), model.ProxyFilter{}, 0, 10)
	require.NoError(t, err)
	require.Len(t, proxies, 2)
	byName := map[string]model.Proxy{}
	for _, row := range proxies {
		byName[row.Name] = row
	}
	edgeRow, backupRow := byName["Review Primary"], byName["Review Backup"]
	require.NotNil(t, edgeRow.BackupProxyId)
	assert.Equal(t, backupRow.Id, *edgeRow.BackupProxyId)
	rows, _, err := model.ListAccounts(t.Context(), model.AccountFilter{}, 0, 10)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	bound := rows[0]
	require.NotNil(t, bound.ProxyId)
	assert.Equal(t, edgeRow.Id, *bound.ProxyId)

	// (7) A bound account is not reported as pending.
	view, err := AccountManagementView(&bound)
	require.NoError(t, err)
	assert.False(t, view.ProxyPending, "a live binding is not pending")
	assert.NotNil(t, view.ProxyId)
	// A pending legacy account (snapshot reference, no live binding, never
	// explicitly unbound) is reported as pending and exposes no binding.
	pendingState, err := common.Marshal(AccountImportState{
		Account: AccountDataAccount{ProxyKey: common.GetPointer("synthetic-review-pending")},
	})
	require.NoError(t, err)
	pendingRow, err := model.CreateAccount(t.Context(), model.AccountInput{
		Name: common.GetPointer("review pending"), Platform: common.GetPointer("anthropic"), Type: common.GetPointer("oauth"),
		Credentials: map[string]common.RawMessage{"access_token": common.RawMessage(`"synthetic-review-pending-access"`)}, ImportData: pendingState,
	})
	clear(pendingState)
	require.NoError(t, err)
	pendingView, err := AccountManagementView(pendingRow)
	require.NoError(t, err)
	assert.True(t, pendingView.ProxyPending, "a snapshot reference without a binding is pending")
	assert.Nil(t, pendingView.ProxyId)

	// Restore the original fixture for the remaining checks in this database.
	edgeRow = byName["Review Primary"]
	require.NoError(t, model.DB.Model(&model.Account{}).Where("id = ?", bound.Id).Update("proxy_id", edgeRow.Id).Error)

	// (5) mutate the live proxy then export: the attachment reflects the current
	// configuration and never includes the replaced credential.
	_, err = model.UpdateProxy(t.Context(), edgeRow.Id, model.ProxyInput{
		Name: common.GetPointer("Review Primary Renamed"), Status: common.GetPointer("disabled"),
		FallbackMode: common.GetPointer("direct"), BackupProxyId: common.GetPointer(0),
		Password: common.GetPointer("synthetic-review-new-password"),
	})
	require.NoError(t, err)
	changed, err := ExportAccountData(t.Context(), []int{bound.Id})
	require.NoError(t, err)
	require.Len(t, changed.Proxies, 1)
	assert.Equal(t, "Review Primary Renamed", changed.Proxies[0].Name)
	assert.Equal(t, "disabled", changed.Proxies[0].Status)
	assert.Equal(t, "direct", changed.Proxies[0].FallbackMode)
	assert.Equal(t, "synthetic-review-new-password", changed.Proxies[0].Password)
	assert.Equal(t, "http|review-primary.invalid|8080||synthetic-review-new-password", changed.Proxies[0].ProxyKey)
	encodedChanged, err := common.Marshal(changed)
	require.NoError(t, err)
	assert.NotContains(t, string(encodedChanged), "synthetic-review-primary-password", "the replaced credential is not exported")
	assert.NotContains(t, string(encodedChanged), "Review Backup", "a detached backup is not exported")

	// Re-import the exported attachment into a clean database: one proxy, current state.
	clean := managedProxyStoreFixture(t)
	require.NoError(t, clean.AutoMigrate(&model.Account{}, &model.AccountProxyEscrow{}))
	replayed, err := importAccountDataForTest(t, *changed)
	require.NoError(t, err)
	require.Equal(t, 1, replayed.AccountCreated)
	require.Empty(t, replayed.Errors)
	replayedRows, _, err := model.ListAccounts(t.Context(), model.AccountFilter{}, 0, 10)
	require.NoError(t, err)
	require.Len(t, replayedRows, 1)
	require.NotNil(t, replayedRows[0].ProxyId)
	replayedProxy, err := model.GetProxy(t.Context(), *replayedRows[0].ProxyId)
	require.NoError(t, err)
	assert.Equal(t, "Review Primary Renamed", replayedProxy.Name)
	assert.Equal(t, "disabled", replayedProxy.Status)
	assert.Nil(t, replayedProxy.BackupProxyId)
	_, replayedTotal, err := model.ListProxies(t.Context(), model.ProxyFilter{}, 0, 10)
	require.NoError(t, err)
	assert.EqualValues(t, 1, replayedTotal)

	// (6) The management update path unbinds with proxy_id=0: clears the live
	// binding, marks the sealed envelope unbound and keeps every optional field
	// the account had explicitly set. Export keeps no proxy and re-import into
	// an empty database binds none.
	zeroProxy := 0
	unbound, err := model.UpdateAccount(t.Context(), bound.Id, model.AccountInput{ProxyId: &zeroProxy})
	require.NoError(t, err)
	unbound, err = model.GetAccount(t.Context(), bound.Id)
	require.NoError(t, err)
	require.Nil(t, unbound.ProxyId)
	view, err = AccountManagementView(unbound)
	require.NoError(t, err)
	assert.False(t, view.ProxyPending, "an explicitly unbound account is not pending")
	assert.Nil(t, view.ProxyId)
	exportedUnbound, err := ExportAccountData(t.Context(), []int{unbound.Id})
	require.NoError(t, err)
	require.Len(t, exportedUnbound.Accounts, 1)
	assert.Nil(t, exportedUnbound.Accounts[0].ProxyKey)
	assert.Empty(t, exportedUnbound.Proxies)

	// (3) an existing proxy is reused from empty proxies[] and bound; a name
	// conflict fails the reference explicitly instead of dropping the binding.
	// The primary was renamed and re-keyed by check (5); reuse uses its current
	// credential identity as the payload names it.
	const renamedKey = "http|review-primary.invalid|8080||synthetic-review-new-password"
	reuseAccount := account
	reuseAccount.Name = "review reuse"
	reuseAccount.ProxyKey = common.GetPointer(renamedKey)
	reused, err := importAccountDataForTest(t, AccountDataPayload{Proxies: []AccountDataProxy{}, Accounts: []AccountDataAccount{reuseAccount}})
	require.NoError(t, err)
	require.Equal(t, 1, reused.AccountCreated)
	require.Empty(t, reused.Errors)
	rows, _, err = model.ListAccounts(t.Context(), model.AccountFilter{Keyword: "review reuse"}, 0, 10)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.NotNil(t, rows[0].ProxyId, "empty proxies[] still binds the known proxy")

	conflictAccount := account
	conflictAccount.Name = "review conflict"
	conflictAccount.ProxyKey = common.GetPointer("http|review-primary.invalid|8080||other-proxy-password")
	conflicting, err := importAccountDataForTest(t, AccountDataPayload{
		Proxies:  []AccountDataProxy{{ProxyKey: "synthetic-review-other", Name: "Review Primary Renamed", Protocol: "http", Host: "review-primary.invalid", Port: 8080, Password: "other-proxy-password", Status: "active"}},
		Accounts: []AccountDataAccount{conflictAccount},
	})
	require.NoError(t, err)
	assert.Zero(t, conflicting.AccountCreated)
	assert.Equal(t, 1, conflicting.AccountFailed, "a name conflict fails the referencing account explicitly")

	// (3b) a payload reference that never existed still fails.
	missingAccount := account
	missingAccount.Name = "review missing"
	missingAccount.ProxyKey = common.GetPointer("synthetic-review-missing")
	missing, err := importAccountDataForTest(t, AccountDataPayload{Proxies: []AccountDataProxy{}, Accounts: []AccountDataAccount{missingAccount}})
	require.NoError(t, err)
	assert.Zero(t, missing.AccountCreated)
	assert.Equal(t, 1, missing.AccountFailed)

	// (2) account create and bind share one transaction: a bind failure leaves
	// no account behind. The proxy row the account names is listener-backed, so
	// the resolver rejects it and the referencing account fails as a whole.
	liveProxies, _, err := model.ListProxies(t.Context(), model.ProxyFilter{}, 0, 10)
	require.NoError(t, err)
	require.Len(t, liveProxies, 1)
	liveEdge := liveProxies[0]
	require.NoError(t, model.DB.Model(&model.Proxy{}).Where("id = ?", liveEdge.Id).Update("node_id", 9002).Error)
	brokenAccount := account
	brokenAccount.Name = "review broken bind"
	brokenAccount.ProxyKey = common.GetPointer(renamedKey)
	broken, err := importAccountDataForTest(t, AccountDataPayload{Proxies: []AccountDataProxy{}, Accounts: []AccountDataAccount{brokenAccount}})
	require.NoError(t, err)
	assert.Zero(t, broken.AccountCreated)
	assert.Equal(t, 1, broken.AccountFailed)
	rows, _, err = model.ListAccounts(t.Context(), model.AccountFilter{Keyword: "review broken bind"}, 0, 10)
	require.NoError(t, err)
	assert.Empty(t, rows, "a failed bind leaves no orphan account")
	require.NoError(t, model.DB.Model(&model.Proxy{}).Where("id = ?", liveEdge.Id).Update("node_id", nil).Error)

	// (1) A failure after the first new proxy row was inserted rolls the whole
	// resolver back: both rows vanish, the error is surfaced and no account or
	// binding is counted as created. Only the second proxy UPDATE fails; the
	// SQLite reservation no-op write (1 = 0) passes through.
	proxyUpdates := 0
	require.NoError(t, model.DB.Callback().Update().Before("gorm:update").Register("review-fail-proxy-update", func(tx *gorm.DB) {
		if tx.Statement.Table == "proxies" {
			proxyUpdates++
			if proxyUpdates >= 2 {
				_ = tx.AddError(fmt.Errorf("synthetic-review-failure"))
			}
		}
	}))
	_, proxiesBefore, err := model.ListProxies(t.Context(), model.ProxyFilter{}, 0, 50)
	require.NoError(t, err)
	rollbackAlpha := AccountDataProxy{ProxyKey: "synthetic-rollback-alpha", Name: "Rollback Alpha", Protocol: "http", Host: "rollback-alpha.invalid", Port: 8091, Password: "synthetic-rollback-alpha-password", Status: "active", FallbackMode: "proxy", BackupProxyName: "Rollback Beta", ExpiryWarnDays: 7}
	rollbackBeta := AccountDataProxy{ProxyKey: "synthetic-rollback-beta", Name: "Rollback Beta", Protocol: "http", Host: "rollback-beta.invalid", Port: 8092, Password: "synthetic-rollback-beta-password", Status: "active", FallbackMode: "none", ExpiryWarnDays: 7}
	failedAccount := account
	failedAccount.Name = "review rollback"
	failedAccount.ProxyKey = common.GetPointer(rollbackAlpha.ProxyKey)
	failed, err := importAccountDataForTest(t, AccountDataPayload{Proxies: []AccountDataProxy{rollbackAlpha, rollbackBeta}, Accounts: []AccountDataAccount{failedAccount}})
	assert.Error(t, err, "a transaction failure is returned, not swallowed")
	assert.Zero(t, failed.AccountCreated)
	assert.GreaterOrEqual(t, proxyUpdates, 2, "the injected failure fired after a new proxy row was written")
	rows, _, err = model.ListAccounts(t.Context(), model.AccountFilter{Keyword: "review rollback"}, 0, 10)
	require.NoError(t, err)
	assert.Empty(t, rows)
	_, proxiesAfter, err := model.ListProxies(t.Context(), model.ProxyFilter{}, 0, 50)
	require.NoError(t, err)
	assert.EqualValues(t, proxiesBefore, proxiesAfter, "no proxy row from the rolled-back transaction survives")
	require.NoError(t, model.DB.Callback().Update().Remove("review-fail-proxy-update"))

	// A failure of the binding update after the account insert leaves no orphan
	// account behind: create and bind share one transaction.
	require.NoError(t, model.DB.Callback().Update().Before("gorm:update").Register("review-fail-bind-update", func(tx *gorm.DB) {
		if tx.Statement.Table == "accounts" && strings.Contains(fmt.Sprint(tx.Statement.Dest), "proxy_id") {
			_ = tx.AddError(fmt.Errorf("synthetic-review-bind-failure"))
		}
	}))
	clearUpdates := func() { require.NoError(t, model.DB.Callback().Update().Remove("review-fail-bind-update")) }
	orphanAccount := account
	orphanAccount.Name = "review orphan bind"
	orphanAccount.ProxyKey = common.GetPointer(renamedKey)
	orphan, err := importAccountDataForTest(t, AccountDataPayload{Proxies: []AccountDataProxy{}, Accounts: []AccountDataAccount{orphanAccount}})
	clearUpdates()
	require.NoError(t, err)
	assert.Zero(t, orphan.AccountCreated)
	assert.Equal(t, 1, orphan.AccountFailed)
	rows, _, err = model.ListAccounts(t.Context(), model.AccountFilter{Keyword: "review orphan bind"}, 0, 10)
	require.NoError(t, err)
	assert.Empty(t, rows, "a failed bind leaves no orphan account")
}

func TestAccountDataReviewRoundThreeRegressions(t *testing.T) {
	db := managedProxyStoreFixture(t)
	require.NoError(t, db.AutoMigrate(&model.Account{}, &model.AccountProxyEscrow{}))

	// (P0) AutoMigrate on the accounts table is idempotent and a raw row written
	// without the optional proxy columns still inserts.
	require.NoError(t, db.AutoMigrate(&model.Account{}, &model.AccountProxyEscrow{}))
	require.NoError(t, db.AutoMigrate(&model.Account{}, &model.AccountProxyEscrow{}))
	require.NoError(t, db.Table("accounts").Create(map[string]any{
		"name": "legacy raw", "platform": "anthropic", "type": "oauth", "credentials": "", "extra": "{}",
		"concurrency": 3, "priority": 50, "rate_multiplier": 1, "status": "active", "schedulable": true, "auto_pause_on_expired": true,
	}).Error)
	legacyRaw, _, err := model.ListAccounts(t.Context(), model.AccountFilter{Keyword: "legacy raw"}, 0, 10)
	require.NoError(t, err)
	require.Len(t, legacyRaw, 1)
	assert.Nil(t, legacyRaw[0].ProxyId)

	// (P1-3) A proxy created only in proxy management is reusable by credential
	// identity with an empty proxies[] without rewriting its current settings.
	mgmt, err := model.CreateProxy(t.Context(), model.ProxyInput{
		Name: common.GetPointer("Managed Only"), Protocol: common.GetPointer("http"), Host: common.GetPointer("managed.invalid"),
		Port: common.GetPointer(8080), Password: common.GetPointer("synthetic-managed-password"),
		Status: common.GetPointer("active"), FallbackMode: common.GetPointer("none"), ExpiryWarnDays: common.GetPointer(7),
	})
	require.NoError(t, err)
	const managedKey = "http|managed.invalid|8080||synthetic-managed-password"
	mgmtAccount := AccountDataAccount{Name: "managed reuse", Platform: "anthropic", Type: "oauth", Credentials: map[string]common.RawMessage{"access_token": common.RawMessage(`"synthetic-managed-access"`)}, ProxyKey: common.GetPointer(managedKey)}
	result, err := importAccountDataForTest(t, AccountDataPayload{Proxies: []AccountDataProxy{}, Accounts: []AccountDataAccount{mgmtAccount}})
	require.NoError(t, err)
	require.Equal(t, 1, result.AccountCreated)
	require.Empty(t, result.Errors)
	managedRows, _, err := model.ListAccounts(t.Context(), model.AccountFilter{Keyword: "managed reuse"}, 0, 10)
	require.NoError(t, err)
	require.Len(t, managedRows, 1)
	require.NotNil(t, managedRows[0].ProxyId, "a management-only proxy resolves by credential identity")
	assert.Equal(t, mgmt.Id, *managedRows[0].ProxyId)

	// Disable the proxy in management, then import another account that only
	// references it (escrow snapshot is still active): the live row stays
	// disabled because only an explicit bundle entry updates configuration.
	require.NoError(t, model.DB.Model(&model.Proxy{}).Where("id = ?", mgmt.Id).Update("status", "disabled").Error)
	snapshotState, err := common.Marshal(AccountImportState{Proxies: []AccountDataProxy{{ProxyKey: managedKey, Name: "Managed Only", Protocol: "http", Host: "managed.invalid", Port: 8080, Password: "synthetic-managed-password", Status: "active", FallbackMode: "none", ExpiryWarnDays: 7}}})
	require.NoError(t, err)
	_, err = model.CreateAccount(t.Context(), model.AccountInput{
		Name: common.GetPointer("escrow seed"), Platform: common.GetPointer("anthropic"), Type: common.GetPointer("oauth"),
		Credentials: map[string]common.RawMessage{"access_token": common.RawMessage(`"synthetic-escrow-seed"`)}, ImportData: snapshotState,
	})
	clear(snapshotState)
	require.NoError(t, err)
	referenceOnly := mgmtAccount
	referenceOnly.Name = "reference only"
	reused, err := importAccountDataForTest(t, AccountDataPayload{Proxies: []AccountDataProxy{}, Accounts: []AccountDataAccount{referenceOnly}})
	require.NoError(t, err)
	require.Equal(t, 1, reused.AccountCreated)
	reusedRow, _, err := model.ListAccounts(t.Context(), model.AccountFilter{Keyword: "reference only"}, 0, 10)
	require.NoError(t, err)
	require.Len(t, reusedRow, 1)
	require.NotNil(t, reusedRow[0].ProxyId)
	storedMgmt, err := model.GetProxy(t.Context(), mgmt.Id)
	require.NoError(t, err)
	assert.Equal(t, "disabled", storedMgmt.Status, "a pure reference never reapplies a stored snapshot over the live row")

	// Duplicate credential identity rows are ambiguous for a pure reference.
	_, err = model.CreateProxy(t.Context(), model.ProxyInput{
		Name: common.GetPointer("Dup A"), Protocol: common.GetPointer("http"), Host: common.GetPointer("dup.invalid"),
		Port: common.GetPointer(8081), Password: common.GetPointer("synthetic-dup-password"),
		Status: common.GetPointer("active"), FallbackMode: common.GetPointer("none"), ExpiryWarnDays: common.GetPointer(7),
	})
	require.NoError(t, err)
	_, err = model.CreateProxy(t.Context(), model.ProxyInput{
		Name: common.GetPointer("Dup B"), Protocol: common.GetPointer("http"), Host: common.GetPointer("dup.invalid"),
		Port: common.GetPointer(8081), Password: common.GetPointer("synthetic-dup-password"),
		Status: common.GetPointer("active"), FallbackMode: common.GetPointer("none"), ExpiryWarnDays: common.GetPointer(7),
	})
	require.NoError(t, err)
	dupAccount := AccountDataAccount{Name: "duplicate identity", Platform: "anthropic", Type: "oauth", Credentials: map[string]common.RawMessage{"access_token": common.RawMessage(`"synthetic-dup-access"`)}, ProxyKey: common.GetPointer("http|dup.invalid|8081||synthetic-dup-password")}
	dupResult, err := importAccountDataForTest(t, AccountDataPayload{Proxies: []AccountDataProxy{}, Accounts: []AccountDataAccount{dupAccount}})
	require.NoError(t, err)
	assert.Zero(t, dupResult.AccountCreated)
	assert.Equal(t, 1, dupResult.AccountFailed)

	// (P1-4) A legitimate reversal A→B becomes B→A without a transient cycle.
	revA := AccountDataProxy{ProxyKey: "synthetic-rev-a", Name: "Rev A", Protocol: "http", Host: "rev-a.invalid", Port: 8082, Password: "synthetic-rev-a-password", Status: "active", FallbackMode: "proxy", BackupProxyName: "Rev B", ExpiryWarnDays: 7}
	revB := AccountDataProxy{ProxyKey: "synthetic-rev-b", Name: "Rev B", Protocol: "http", Host: "rev-b.invalid", Port: 8083, Password: "synthetic-rev-b-password", Status: "active", FallbackMode: "none", ExpiryWarnDays: 7}
	revAccount := AccountDataAccount{Name: "rev seed", Platform: "anthropic", Type: "oauth", Credentials: map[string]common.RawMessage{"access_token": common.RawMessage(`"synthetic-rev-access"`)}, ProxyKey: common.GetPointer(revA.ProxyKey)}
	_, err = importAccountDataForTest(t, AccountDataPayload{Proxies: []AccountDataProxy{revA, revB}, Accounts: []AccountDataAccount{revAccount}})
	require.NoError(t, err)
	revRows, _, err := model.ListProxies(t.Context(), model.ProxyFilter{}, 0, 20)
	require.NoError(t, err)
	revID := map[string]int{}
	for _, r := range revRows {
		revID[r.Name] = r.Id
	}
	revA2 := revA
	revA2.FallbackMode, revA2.BackupProxyName = "none", ""
	revB2 := revB
	revB2.FallbackMode, revB2.BackupProxyName = "proxy", "Rev A"
	revAccount.Name = "rev reversed"
	revAccount.ProxyKey = common.GetPointer(revB.ProxyKey)
	revResult, err := importAccountDataForTest(t, AccountDataPayload{Proxies: []AccountDataProxy{revA2, revB2}, Accounts: []AccountDataAccount{revAccount}})
	require.NoError(t, err)
	require.Empty(t, revResult.Errors)
	require.Equal(t, 2, revResult.ProxyReused)
	require.Equal(t, 0, revResult.ProxyFailed)
	require.Equal(t, 1, revResult.AccountCreated, "reversing a fallback edge is not a cycle")
	reversedA, err := model.GetProxy(t.Context(), revID["Rev A"])
	require.NoError(t, err)
	reversedB, err := model.GetProxy(t.Context(), revID["Rev B"])
	require.NoError(t, err)
	assert.Nil(t, reversedA.BackupProxyId)
	require.NotNil(t, reversedB.BackupProxyId)
	assert.Equal(t, reversedA.Id, *reversedB.BackupProxyId)
	assert.Equal(t, "proxy", reversedB.FallbackMode)

	// (P1-5) A conflicting bundle entry invalidates only its own chain. Bundle
	// entry "Clash Name" conflicts with the stored proxy of that name; the
	// account referencing it fails while a second account referencing its
	// otherwise valid backup still binds in the same batch.
	_, err = model.CreateProxy(t.Context(), model.ProxyInput{
		Name: common.GetPointer("Clash Name"), Protocol: common.GetPointer("http"), Host: common.GetPointer("clash-reserved.invalid"),
		Port: common.GetPointer(8084), Password: common.GetPointer("synthetic-clash-reserved-password"),
		Status: common.GetPointer("active"), FallbackMode: common.GetPointer("none"), ExpiryWarnDays: common.GetPointer(7),
	})
	require.NoError(t, err)
	conflictA := AccountDataProxy{ProxyKey: "synthetic-conflict-a", Name: "Clash Name", Protocol: "http", Host: "conflict-a.invalid", Port: 8085, Password: "synthetic-conflict-a-password", Status: "active", FallbackMode: "proxy", BackupProxyName: "Isolated Backup", ExpiryWarnDays: 7}
	isolatedB := AccountDataProxy{ProxyKey: "synthetic-isolated-b", Name: "Isolated Backup", Protocol: "http", Host: "isolated-b.invalid", Port: 8086, Password: "synthetic-isolated-b-password", Status: "active", FallbackMode: "none", ExpiryWarnDays: 7}
	accountA := AccountDataAccount{Name: "conflicted chain", Platform: "anthropic", Type: "oauth", Credentials: map[string]common.RawMessage{"access_token": common.RawMessage(`"synthetic-conflict-a-access"`)}, ProxyKey: common.GetPointer(conflictA.ProxyKey)}
	accountB := AccountDataAccount{Name: "isolated backup", Platform: "anthropic", Type: "oauth", Credentials: map[string]common.RawMessage{"access_token": common.RawMessage(`"synthetic-isolated-b-access"`)}, ProxyKey: common.GetPointer(isolatedB.ProxyKey)}
	isolated, err := importAccountDataForTest(t, AccountDataPayload{Proxies: []AccountDataProxy{conflictA, isolatedB}, Accounts: []AccountDataAccount{accountA, accountB}})
	require.NoError(t, err)
	assert.Zero(t, isolated.AccountCreated-1, "only the isolated account is created")
	assert.Equal(t, 1, isolated.AccountCreated)
	assert.Equal(t, 1, isolated.AccountFailed)
	isolatedRows, _, err := model.ListAccounts(t.Context(), model.AccountFilter{Keyword: "isolated backup"}, 0, 10)
	require.NoError(t, err)
	require.Len(t, isolatedRows, 1)
	require.NotNil(t, isolatedRows[0].ProxyId, "the valid sibling reference binds")
	isolatedProxy, err := model.GetProxy(t.Context(), *isolatedRows[0].ProxyId)
	require.NoError(t, err)
	assert.Equal(t, "Isolated Backup", isolatedProxy.Name)
	conflictRows, _, err := model.ListAccounts(t.Context(), model.AccountFilter{Keyword: "conflicted chain"}, 0, 10)
	require.NoError(t, err)
	assert.Empty(t, conflictRows)

	// A renamed existing backup resolves by its planned new name.
	renamePayload := AccountDataPayload{
		Proxies: []AccountDataProxy{
			{ProxyKey: "synthetic-isolated-b", Name: "Renamed Backup", Protocol: "http", Host: "isolated-b.invalid", Port: 8086, Password: "synthetic-isolated-b-password", Status: "active", FallbackMode: "none", ExpiryWarnDays: 7},
			{ProxyKey: "synthetic-renamed-primary", Name: "Renamed Primary", Protocol: "http", Host: "renamed-primary.invalid", Port: 8087, Password: "synthetic-renamed-primary-password", Status: "active", FallbackMode: "proxy", BackupProxyName: "Renamed Backup", ExpiryWarnDays: 7},
		},
		Accounts: []AccountDataAccount{{Name: "renamed backup account", Platform: "anthropic", Type: "oauth", Credentials: map[string]common.RawMessage{"access_token": common.RawMessage(`"synthetic-renamed-access"`)}, ProxyKey: common.GetPointer("synthetic-renamed-primary")}},
	}
	renamed, err := importAccountDataForTest(t, renamePayload)
	require.NoError(t, err)
	assert.Equal(t, 1, renamed.AccountCreated, "the primary resolves the backup by its planned new name")
	renamedRows, _, err := model.ListAccounts(t.Context(), model.AccountFilter{Keyword: "renamed backup account"}, 0, 10)
	require.NoError(t, err)
	require.Len(t, renamedRows, 1)
	require.NotNil(t, renamedRows[0].ProxyId)
	renamedPrimary, err := model.GetProxy(t.Context(), *renamedRows[0].ProxyId)
	require.NoError(t, err)
	require.NotNil(t, renamedPrimary.BackupProxyId)
	assert.Equal(t, isolatedProxy.Id, *renamedPrimary.BackupProxyId)

	// (P1-6) Mixed export: a pending legacy account with a stale snapshot never
	// shadows the live binding regardless of account id order.
	for _, boundFirst := range []bool{true, false} {
		stale := AccountImportState{
			Account: AccountDataAccount{ProxyKey: common.GetPointer("http|mixed.invalid|8090||synthetic-mixed-password")},
			Proxies: []AccountDataProxy{{ProxyKey: "http|mixed.invalid|8090||synthetic-mixed-password", Name: "Stale Snapshot", Protocol: "http", Host: "mixed.invalid", Port: 8090, Password: "synthetic-mixed-password", Status: "active", FallbackMode: "direct", ExpiryWarnDays: 7}},
		}
		staleRaw, err := common.Marshal(stale)
		require.NoError(t, err)
		createPending := func(name string) *model.Account {
			row, err := model.CreateAccount(t.Context(), model.AccountInput{
				Name: common.GetPointer(name), Platform: common.GetPointer("anthropic"), Type: common.GetPointer("oauth"),
				Credentials: map[string]common.RawMessage{"access_token": common.RawMessage(`"synthetic-mixed-access"`)}, ImportData: staleRaw,
			})
			require.NoError(t, err)
			return row
		}
		makeBound := func(name string) *model.Account {
			row, err := model.CreateAccount(t.Context(), model.AccountInput{
				Name: common.GetPointer(name), Platform: common.GetPointer("anthropic"), Type: common.GetPointer("oauth"),
				Credentials: map[string]common.RawMessage{"access_token": common.RawMessage(`"synthetic-mixed-bound-access"`)},
			})
			require.NoError(t, err)
			return row
		}
		mixedName := "Mixed Live"
		if !boundFirst {
			mixedName = "Mixed Live Reverse"
		}
		mixedProxy, err := model.CreateProxy(t.Context(), model.ProxyInput{
			Name: common.GetPointer(mixedName), Protocol: common.GetPointer("http"), Host: common.GetPointer("mixed.invalid"),
			Port: common.GetPointer(8090), Password: common.GetPointer("synthetic-mixed-password"),
			Status: common.GetPointer("disabled"), FallbackMode: common.GetPointer("none"), ExpiryWarnDays: common.GetPointer(7),
		})
		require.NoError(t, err)
		var pendingRow, boundRow *model.Account
		if boundFirst {
			boundRow = makeBound("mixed bound early")
			pendingRow = createPending("mixed pending late")
		} else {
			pendingRow = createPending("mixed pending early")
			boundRow = makeBound("mixed bound late")
		}
		require.NoError(t, model.DB.WithContext(t.Context()).Transaction(func(tx *gorm.DB) error {
			return model.SetAccountProxyTx(tx, boundRow.Id, &mixedProxy.Id)
		}))
		mixedPayload, err := ExportAccountData(t.Context(), []int{pendingRow.Id, boundRow.Id})
		require.NoError(t, err)
		require.Len(t, mixedPayload.Proxies, 1, "the live record wins over the stale snapshot regardless of id order")
		assert.Equal(t, mixedName, mixedPayload.Proxies[0].Name)
		assert.Equal(t, "disabled", mixedPayload.Proxies[0].Status)
	}

	// (P2-7) Unbinding preserves the explicit optional-field presence record.
	notes := ""
	rate := 1.0
	expiry := int64(0)
	pause := true
	preserveState, err := common.Marshal(AccountImportState{
		Account: AccountDataAccount{Notes: &notes, RateMultiplier: &rate, ExpiresAt: &expiry, AutoPauseOnExpired: &pause, ProxyKey: common.GetPointer(managedKey)},
		Proxies: []AccountDataProxy{{ProxyKey: managedKey, Name: "Managed Only", Protocol: "http", Host: "managed.invalid", Port: 8080, Password: "synthetic-managed-password", Status: "active", FallbackMode: "none", ExpiryWarnDays: 7}},
	})
	require.NoError(t, err)
	preserveRow, err := model.CreateAccount(t.Context(), model.AccountInput{
		Name: common.GetPointer("preserve optional"), Platform: common.GetPointer("anthropic"), Type: common.GetPointer("oauth"),
		Credentials: map[string]common.RawMessage{"access_token": common.RawMessage(`"synthetic-preserve-access"`)}, ImportData: preserveState,
	})
	clear(preserveState)
	require.NoError(t, err)
	preserved, err := ExportAccountData(t.Context(), []int{preserveRow.Id})
	require.NoError(t, err)
	require.Len(t, preserved.Accounts, 1)
	require.NotNil(t, preserved.Accounts[0].Notes, "an explicit empty notes stays present")
	assert.Equal(t, "", *preserved.Accounts[0].Notes)
	require.NotNil(t, preserved.Accounts[0].RateMultiplier)
	assert.Equal(t, 1.0, *preserved.Accounts[0].RateMultiplier)
	require.NotNil(t, preserved.Accounts[0].ExpiresAt)
	assert.Equal(t, int64(0), *preserved.Accounts[0].ExpiresAt)
	require.NotNil(t, preserved.Accounts[0].AutoPauseOnExpired)
	assert.True(t, *preserved.Accounts[0].AutoPauseOnExpired)

	// A corrupted sealed envelope fails the unbind and leaves the binding whole.
	require.NoError(t, model.DB.WithContext(t.Context()).Transaction(func(tx *gorm.DB) error {
		return model.SetAccountProxyTx(tx, preserveRow.Id, &mgmt.Id)
	}))
	require.NoError(t, model.DB.Model(&model.Account{}).Where("id = ?", preserveRow.Id).Update("import_data", "v1:not-a-valid-envelope").Error)
	require.Error(t, model.DB.WithContext(t.Context()).Transaction(func(tx *gorm.DB) error {
		return model.SetAccountProxyTx(tx, preserveRow.Id, nil)
	}))
	stillBound, err := model.GetAccount(t.Context(), preserveRow.Id)
	require.NoError(t, err)
	require.NotNil(t, stillBound.ProxyId)
	assert.Equal(t, mgmt.Id, *stillBound.ProxyId)

	// (P2-8) A cancelled context still aborts a regular account create.
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = model.CreateAccount(cancelled, model.AccountInput{
		Name: common.GetPointer("cancelled create"), Platform: common.GetPointer("anthropic"), Type: common.GetPointer("oauth"),
		Credentials: map[string]common.RawMessage{"access_token": common.RawMessage(`"synthetic-cancelled-access"`)},
	})
	assert.ErrorIs(t, err, context.Canceled)
	cancelledRows, _, err := model.ListAccounts(t.Context(), model.AccountFilter{Keyword: "cancelled create"}, 0, 10)
	require.NoError(t, err)
	assert.Empty(t, cancelledRows)
}

// --- local mihomo mode ---

// localMihomoFixture enables local mode with the exact loopback controller and
// seeds the shared listener secret through the same settings write the console
// uses.
func localMihomoFixture(t *testing.T, db *gorm.DB) {
	t.Helper()
	_, err := model.UpdateProxyMihomoSettings(t.Context(), model.ProxyMihomoSettingsInput{
		ControllerURL: common.GetPointer(model.ProxyMihomoLocalController),
		Secret:        common.GetPointer("synthetic-controller-secret"),
		ListenHost:    common.GetPointer("mihomo"),
		LocalSecret:   common.GetPointer("synthetic-local-listener-secret"),
		LocalEnabled:  common.GetPointer(true),
	})
	require.NoError(t, err)
}

func TestManagedProxyMihomoLocalModeRequiresExactControllerAndSwitch(t *testing.T) {
	managedProxyStoreFixture(t)
	for _, controller := range []string{"http://127.0.0.1:19091", "http://localhost:19090", "https://127.0.0.1:19090"} {
		_, err := model.UpdateProxyMihomoSettings(t.Context(), model.ProxyMihomoSettingsInput{
			ControllerURL: common.GetPointer(controller), Secret: common.GetPointer("synthetic-controller-secret"),
			LocalSecret: common.GetPointer("synthetic-local-listener-secret"), LocalEnabled: common.GetPointer(true),
		})
		assert.Error(t, err, "only the exact loopback sidecar is local mode: %s", controller)
	}
	// The switch resets readiness and requires the exact controller.
	settings, err := model.GetProxyMihomoSettings(t.Context())
	require.NoError(t, err)
	assert.False(t, settings.IsLocalController())
	enabled, err := model.LocalMihomoEnabled(t.Context())
	require.NoError(t, err)
	assert.False(t, enabled)
}

func TestManagedProxyMihomoLocalModeStableIdentityAcrossReplicas(t *testing.T) {
	db := managedProxyStoreFixture(t)
	result, err := ImportClashSubscription(t.Context(), ClashSubscriptionImport{Name: "Source", Source: "file",
		Data: []byte("proxies: [{name: Node, type: ss, server: node.invalid, port: 443, cipher: aes-256-gcm, password: synthetic-node}]")})
	require.NoError(t, err)
	var node model.ProxyNode
	require.NoError(t, db.Where("subscription_id = ?", result.SubscriptionID).First(&node).Error)
	localMihomoFixture(t, db)
	_, err = model.SetProxyNodeEnabled(t.Context(), node.Id, true)
	require.NoError(t, err)
	// A second enable on another replica must not rotate the stored credential.
	_, err = model.SetProxyNodeEnabled(t.Context(), node.Id, true)
	require.NoError(t, err)
	var managed model.Proxy
	require.NoError(t, db.Where("node_id = ?", node.Id).First(&managed).Error)
	first, err := managed.OpenPassword()
	require.NoError(t, err)
	username := managed.Username
	_, err = model.SetProxyNodeEnabled(t.Context(), node.Id, true)
	require.NoError(t, err)
	require.NoError(t, db.Where("node_id = ?", node.Id).First(&managed).Error)
	second, err := managed.OpenPassword()
	require.NoError(t, err)
	assert.Equal(t, string(first), string(second), "local mode never rotates the listener password")
	assert.Equal(t, username, managed.Username)
	assert.Equal(t, 17890, managed.Port)
	clear(first)
	clear(second)
}

func TestManagedProxyMihomoLocalModeFailureKeepsListenersUnavailable(t *testing.T) {
	db := managedProxyStoreFixture(t)
	result, err := ImportClashSubscription(t.Context(), ClashSubscriptionImport{Name: "Source", Source: "file",
		Data: []byte("proxies: [{name: Node, type: ss, server: node.invalid, port: 443, cipher: aes-256-gcm, password: synthetic-node}]")})
	require.NoError(t, err)
	var node model.ProxyNode
	require.NoError(t, db.Where("subscription_id = ?", result.SubscriptionID).First(&node).Error)
	localMihomoFixture(t, db)
	_, err = model.SetProxyNodeEnabled(t.Context(), node.Id, true)
	require.NoError(t, err)
	// The local sidecar is unreachable. The failure must not authorize a direct
	// connection and must leave the shared rows disabled.
	previous := localMihomoClientFactory
	localMihomoClientFactory = func() *http.Client {
		return &http.Client{Transport: firstByteTestTransport(func(*http.Request) (*http.Response, error) {
			return nil, errors.New("synthetic loopback sidecar unavailable")
		})}
	}
	t.Cleanup(func() { localMihomoClientFactory = previous })
	_, err = SyncLocalMihomo(t.Context(), "synthetic-local-listener-secret")
	require.ErrorIs(t, err, ErrMihomoSync)
	proxies, _, listErr := model.ListProxies(t.Context(), model.ProxyFilter{}, 0, 10)
	require.NoError(t, listErr)
	require.Len(t, proxies, 1)
	assert.ErrorIs(t, model.ReadyManagedProxy(t.Context(), &proxies[0]), model.ErrProxyConflict, "unready local host must fail closed without falling back to direct")
	epoch := model.LocalMihomoEpoch(model.ProxyMihomoSettings{ControllerURL: model.ProxyMihomoLocalController, PortBase: model.ProxyMihomoLocalPortBase})
	assert.False(t, model.LocalMihomoNodeReady(node.Id, epoch, "synthetic-hash", 17890))
}

func TestManagedProxyMihomoLocalModeSuccessMarksOnlyThisHostReady(t *testing.T) {
	db := managedProxyStoreFixture(t)
	result, err := ImportClashSubscription(t.Context(), ClashSubscriptionImport{Name: "Source", Source: "file",
		Data: []byte("proxies: [{name: Node, type: ss, server: node.invalid, port: 443, cipher: aes-256-gcm, password: synthetic-node}]")})
	require.NoError(t, err)
	var node model.ProxyNode
	require.NoError(t, db.Where("subscription_id = ?", result.SubscriptionID).First(&node).Error)
	localMihomoFixture(t, db)
	_, err = model.SetProxyNodeEnabled(t.Context(), node.Id, true)
	require.NoError(t, err)
	previous := localMihomoClientFactory
	prevCheck := localMihomoListenerCheck
	localMihomoClientFactory = func() *http.Client {
		return &http.Client{Transport: firstByteTestTransport(func(request *http.Request) (*http.Response, error) {
			assert.Equal(t, http.MethodPut, request.Method)
			assert.Equal(t, "/configs", request.URL.Path)
			assert.Equal(t, "true", request.URL.Query().Get("force"))
			assert.Equal(t, "Bearer synthetic-local-listener-secret", request.Header.Get("Authorization"))
			return &http.Response{StatusCode: http.StatusNoContent, Body: io.NopCloser(strings.NewReader("")), Header: http.Header{}}, nil
		})}
	}
	localMihomoListenerCheck = func(context.Context, *model.Proxy) error { return nil }
	t.Cleanup(func() {
		localMihomoClientFactory = previous
		localMihomoListenerCheck = prevCheck
	})
	applied, err := SyncLocalMihomo(t.Context(), "synthetic-local-listener-secret")
	require.NoError(t, err)
	assert.Equal(t, 1, applied, "a successful push reports only verified listeners")
	proxies, _, listErr := model.ListProxies(t.Context(), model.ProxyFilter{}, 0, 10)
	require.NoError(t, listErr)
	require.Len(t, proxies, 1)
	assert.Equal(t, "active", proxies[0].Status)
	assert.NoError(t, model.ReadyManagedProxy(t.Context(), &proxies[0]))
	ready := model.LocalMihomoReadySnapshot()
	require.Len(t, ready, 1)
	assert.True(t, ready[node.Id].Ready)
	stored, err := model.GetProxyNode(t.Context(), node.Id)
	require.NoError(t, err)
	assert.Equal(t, "synced", stored.SyncStatus)
}

func TestManagedProxyMihomoLocalModeRejectsWrongSecretAndKeepsExternalMode(t *testing.T) {
	db := managedProxyStoreFixture(t)
	// External mode is untouched: a non-local controller still syncs through
	// the provided client and never enters local mode.
	var calls atomic.Int32
	controller := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(controller.Close)
	_, err := model.UpdateProxyMihomoSettings(t.Context(), model.ProxyMihomoSettingsInput{
		ControllerURL: common.GetPointer(controller.URL), Secret: common.GetPointer("synthetic-controller-secret"),
	})
	require.NoError(t, err)
	result, err := ImportClashSubscription(t.Context(), ClashSubscriptionImport{Name: "Source", Source: "file",
		Data: []byte("proxies: [{name: Node, type: ss, server: node.invalid, port: 443, cipher: aes-256-gcm, password: synthetic-node}]")})
	require.NoError(t, err)
	var node model.ProxyNode
	require.NoError(t, db.Where("subscription_id = ?", result.SubscriptionID).First(&node).Error)
	_, err = model.SetProxyNodeEnabled(t.Context(), node.Id, true)
	require.NoError(t, err)
	_, err = (MihomoClient{Client: controller.Client(), CheckListener: func(context.Context, *model.Proxy) error { return nil }}).Sync(t.Context())
	require.NoError(t, err)
	assert.EqualValues(t, 1, calls.Load())
	_, err = SyncLocalMihomo(t.Context(), "synthetic-local-listener-secret")
	assert.ErrorIs(t, err, errLocalMihomoNotConfigured)
}

func TestManagedProxyMihomoLocalModeListenerFailureNeverActivates(t *testing.T) {
	db := managedProxyStoreFixture(t)
	result, err := ImportClashSubscription(t.Context(), ClashSubscriptionImport{Name: "Source", Source: "file",
		Data: []byte("proxies: [{name: Node, type: ss, server: node.invalid, port: 443, cipher: aes-256-gcm, password: synthetic-node}]")})
	require.NoError(t, err)
	var node model.ProxyNode
	require.NoError(t, db.Where("subscription_id = ?", result.SubscriptionID).First(&node).Error)
	localMihomoFixture(t, db)
	_, err = model.SetProxyNodeEnabled(t.Context(), node.Id, true)
	require.NoError(t, err)
	// mihomo answers 204 even when a listener failed to bind. The panel check is
	// the only proof, so a silent bind failure must stay unavailable.
	previous := localMihomoClientFactory
	localMihomoClientFactory = func() *http.Client {
		return &http.Client{Transport: firstByteTestTransport(func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: http.StatusNoContent, Body: io.NopCloser(strings.NewReader("")), Header: http.Header{}}, nil
		})}
	}
	t.Cleanup(func() { localMihomoClientFactory = previous })
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	require.NoError(t, listener.Close(), "nothing listens on the allocated port")
	proxies, _, err := model.ListProxies(t.Context(), model.ProxyFilter{}, 0, 10)
	require.NoError(t, err)
	require.Len(t, proxies, 1)
	unavailable, err := model.GetProxyNode(t.Context(), node.Id)
	require.NoError(t, err)
	assert.Equal(t, 17890, *unavailable.ListenerPort)
	_, err = SyncLocalMihomo(t.Context(), "synthetic-local-listener-secret")
	require.ErrorIs(t, err, ErrMihomoSync)
	assert.Empty(t, model.LocalMihomoReadySnapshot())
	assert.ErrorIs(t, model.ReadyManagedProxy(t.Context(), &proxies[0]), model.ErrProxyConflict)
}

func TestManagedProxyMihomoLocalModeRejectsChangedPlanDuringPush(t *testing.T) {
	db := managedProxyStoreFixture(t)
	result, err := ImportClashSubscription(t.Context(), ClashSubscriptionImport{Name: "Source", Source: "file",
		Data: []byte("proxies: [{name: Node, type: ss, server: node.invalid, port: 443, cipher: aes-256-gcm, password: synthetic-node}]")})
	require.NoError(t, err)
	var node model.ProxyNode
	require.NoError(t, db.Where("subscription_id = ?", result.SubscriptionID).First(&node).Error)
	localMihomoFixture(t, db)
	_, err = model.SetProxyNodeEnabled(t.Context(), node.Id, true)
	require.NoError(t, err)
	previous := localMihomoClientFactory
	prevCheck := localMihomoListenerCheck
	localMihomoClientFactory = func() *http.Client {
		return &http.Client{Transport: firstByteTestTransport(func(*http.Request) (*http.Response, error) {
			// Change the shared plan while the push is in flight: the result must
			// be rejected as stale and never mark this host ready.
			if err := model.DB.Model(&model.ProxyNode{}).Where("id = ?", node.Id).
				Update("listener_port", 17895).Error; err != nil {
				return nil, err
			}
			return &http.Response{StatusCode: http.StatusNoContent, Body: io.NopCloser(strings.NewReader("")), Header: http.Header{}}, nil
		})}
	}
	localMihomoListenerCheck = func(context.Context, *model.Proxy) error { return nil }
	t.Cleanup(func() {
		localMihomoClientFactory = previous
		localMihomoListenerCheck = prevCheck
	})
	_, err = SyncLocalMihomo(t.Context(), "synthetic-local-listener-secret")
	require.Error(t, err)
	assert.Empty(t, model.LocalMihomoReadySnapshot(), "a changed plan can never leave a readiness proof")
}

// egressGroupsBySource returns the subscription-owned groups keyed by the
// source group name so tests can assert what an import created.
func egressGroupsBySource(t *testing.T, subscriptionID int) map[string]model.EgressGroup {
	t.Helper()
	var groups []model.EgressGroup
	require.NoError(t, model.DB.Where("source_subscription_id = ?", subscriptionID).Order("id").Find(&groups).Error)
	result := make(map[string]model.EgressGroup, len(groups))
	for _, group := range groups {
		result[group.SourceName] = group
	}
	return result
}

func TestManagedProxyClashImportSyncsEgressGroupsWithPreview(t *testing.T) {
	managedProxyStoreFixture(t)
	const syntheticYAML = `proxies:
  - {name: HK-2, type: ss, server: hk-2.invalid, port: 443, cipher: aes-256-gcm, password: synthetic-hk-2}
  - {name: HK-10, type: ss, server: hk-10.invalid, port: 443, cipher: aes-256-gcm, password: synthetic-hk-10}
  - {name: US-1, type: ss, server: us-1.invalid, port: 443, cipher: aes-256-gcm, password: synthetic-us-1}
  - {name: Unsupported-Node, type: future-transport, password: synthetic-unsupported}
proxy-groups:
  - {name: HK, type: select, proxies: [HK-2, HK-10, DIRECT]}
  - {name: Overseas, type: fallback, proxies: [HK, US-1, DIRECT, REJECT]}
  - {name: Loop-A, type: select, proxies: [Loop-B, HK-2]}
  - {name: Loop-B, type: select, proxies: [Loop-A]}
`
	// Preview must not write any group row.
	preview, err := PreviewClashSubscription(t.Context(), ClashSubscriptionImport{Name: "Synthetic", Source: "file", Data: []byte(syntheticYAML)})
	require.NoError(t, err)
	assert.Equal(t, 4, preview.Nodes)
	require.Len(t, preview.Unsupported, 1)
	assert.Equal(t, "Unsupported-Node", preview.Unsupported[0].Name)
	planBySource := map[string]ClashGroupPlanEntry{}
	for _, entry := range preview.GroupPlan {
		planBySource[entry.Source] = entry
	}
	assert.Equal(t, 2, planBySource["HK"].Members, "nested group only counts the resolved node members, DIRECT is ignored")
	assert.Equal(t, 3, planBySource["Overseas"].Members, "nested expansion merges HK and US-1, built-ins are ignored")
	assert.Contains(t, planBySource, "HK")
	assert.NotContains(t, planBySource, "Loop-A")
	assert.NotContains(t, planBySource, "Loop-B")
	var loopReports int
	for _, unsupported := range preview.UnsupportedGroups {
		if unsupported.Reason == "Group reference cycle" {
			loopReports++
		}
	}
	assert.Equal(t, 2, loopReports)
	var beforeCount int64
	require.NoError(t, model.DB.Model(&model.EgressGroup{}).Count(&beforeCount).Error)
	assert.Zero(t, beforeCount, "preview never creates egress groups")

	result, err := ImportClashSubscription(t.Context(), ClashSubscriptionImport{Name: "Synthetic", Source: "file", Data: []byte(syntheticYAML)})
	require.NoError(t, err)
	assert.Equal(t, 2, result.GroupsCreated)
	assert.Equal(t, 2, result.GroupsSkipped)
	groups := egressGroupsBySource(t, result.SubscriptionID)
	require.Contains(t, groups, "HK")
	require.Contains(t, groups, "Overseas")
	assert.Equal(t, "select", groups["HK"].Kind)
	assert.Equal(t, "fallback", groups["Overseas"].Kind)
	assert.NotContains(t, groups, "Loop-A")
	hkIDs, err := model.EgressGroupEndpointIDs(t.Context(), groups["HK"].Id)
	require.NoError(t, err)
	assert.Len(t, hkIDs, 2, "HK contains HK-2 and HK-10, DIRECT is not an endpoint")
	overseasIDs, err := model.EgressGroupEndpointIDs(t.Context(), groups["Overseas"].Id)
	require.NoError(t, err)
	assert.Len(t, overseasIDs, 3, "Overseas flattens HK and US-1, DIRECT/REJECT are not endpoints")

	// Re-import with a changed group set: sync only this subscription's groups
	// and keep a channel-bound group that the source dropped.
	channel := model.Channel{Name: "bound", Setting: common.GetPointer(`{"egress_node_mode":"include","egress_node_refs":["group:` + strconv.Itoa(groups["HK"].Id) + `"]}`)}
	require.NoError(t, model.DB.Create(&channel).Error)
	manual := model.EgressGroup{Name: "Manual", NameKey: model.EgressGroupNameKey("Manual"), Enabled: true, Revision: 1}
	require.NoError(t, model.DB.Create(&manual).Error)
	const reimported = `proxies:
  - {name: HK-2, type: ss, server: hk-2.invalid, port: 443, cipher: aes-256-gcm, password: synthetic-hk-2}
  - {name: HK-10, type: ss, server: hk-10.invalid, port: 443, cipher: aes-256-gcm, password: synthetic-hk-10}
  - {name: US-1, type: ss, server: us-1.invalid, port: 443, cipher: aes-256-gcm, password: synthetic-us-1}
  - {name: Unsupported-Node, type: future-transport, password: synthetic-unsupported}
proxy-groups:
  - {name: Overseas, type: fallback, proxies: [HK-10, US-1]}
`
	updated, err := ImportClashSubscription(t.Context(), ClashSubscriptionImport{SubscriptionID: result.SubscriptionID, Name: "Synthetic", Source: "file", Data: []byte(reimported)})
	require.NoError(t, err)
	assert.Equal(t, 1, updated.GroupsUpdated)
	assert.Equal(t, 1, updated.GroupsBound)
	var kept model.EgressGroup
	require.NoError(t, model.DB.First(&kept, groups["HK"].Id).Error, "a bound group is kept when the source drops it")
	var manualAfter model.EgressGroup
	require.NoError(t, model.DB.First(&manualAfter, manual.Id).Error, "manual groups stay untouched")
	groupsAfter := egressGroupsBySource(t, result.SubscriptionID)
	require.Contains(t, groupsAfter, "Overseas")
	require.Contains(t, groupsAfter, "HK", "the kept bound group still belongs to this subscription")
	assert.Equal(t, groups["HK"].Id, groupsAfter["HK"].Id)
	overkill, err := model.EgressGroupEndpointIDs(t.Context(), groupsAfter["Overseas"].Id)
	require.NoError(t, err)
	assert.Len(t, overkill, 2, "re-import replaces membership with the new source members")
}

func TestManagedProxyClashImportRenamesCollidingGroupWithSubscriptionPrefix(t *testing.T) {
	managedProxyStoreFixture(t)
	manual := model.EgressGroup{Name: "HK", NameKey: model.EgressGroupNameKey("HK"), Enabled: true, Revision: 1}
	require.NoError(t, model.DB.Create(&manual).Error)
	const syntheticYAML = `proxies:
  - {name: HK-2, type: ss, server: hk-2.invalid, port: 443, cipher: aes-256-gcm, password: synthetic-hk-2}
proxy-groups:
  - {name: HK, type: select, proxies: [HK-2]}
`
	result, err := ImportClashSubscription(t.Context(), ClashSubscriptionImport{Name: "My Sub", Source: "file", Data: []byte(syntheticYAML)})
	require.NoError(t, err)
	require.Len(t, result.GroupPlan, 1)
	assert.True(t, result.GroupPlan[0].Renamed)
	assert.Equal(t, "My Sub HK", result.GroupPlan[0].Name)
	var kept model.EgressGroup
	require.NoError(t, model.DB.First(&kept, manual.Id).Error)
	assert.Equal(t, "HK", kept.Name, "manual group is not overwritten by the import")
	var created model.EgressGroup
	require.NoError(t, model.DB.Where("source_subscription_id = ?", result.SubscriptionID).First(&created).Error)
	assert.Equal(t, "My Sub HK", created.Name)
}

func TestManagedProxyClashImportSkipsPlaceholderDirectEntries(t *testing.T) {
	const syntheticYAML = `proxies:
  - {name: direct, type: direct}
  - {name: HK-2, type: ss, server: hk-2.invalid, port: 443, cipher: aes-256-gcm, password: synthetic-hk-2}
`
	parsed, err := ParseClashSubscription([]byte(syntheticYAML))
	require.NoError(t, err)
	require.Len(t, parsed.Nodes, 1)
	assert.Equal(t, "HK-2", parsed.Nodes[0].Name)
	assert.Equal(t, 1, parsed.Skipped)
}

func TestManagedProxyClashParserMarksChainCyclesAndMissingTargetsPerNode(t *testing.T) {
	const syntheticYAML = `proxies:
  - {name: Front, type: ss, server: front.invalid, port: 443, cipher: aes-256-gcm, password: synthetic-front}
  - {name: Landing, type: ss, server: landing.invalid, port: 443, cipher: aes-256-gcm, password: synthetic-landing, dialer-proxy: Front}
  - {name: Missing-Target, type: ss, server: missing.invalid, port: 443, cipher: aes-256-gcm, password: synthetic-missing, dialer-proxy: Nowhere}
  - {name: Loop-A, type: ss, server: a.invalid, port: 443, cipher: aes-256-gcm, password: synthetic-a, dialer-proxy: Loop-B}
  - {name: Loop-B, type: ss, server: b.invalid, port: 443, cipher: aes-256-gcm, password: synthetic-b, dialer-proxy: Loop-A}
  - {name: Chain-Self, type: ss, server: self.invalid, port: 443, cipher: aes-256-gcm, password: synthetic-self, dialer-proxy: Chain-Self}
  - {name: Through-Group, type: ss, server: group.invalid, port: 443, cipher: aes-256-gcm, password: synthetic-group, dialer-proxy: Select}
proxy-groups:
  - {name: Select, type: select, proxies: [Front, Through-Group]}
`
	parsed, err := ParseClashSubscription([]byte(syntheticYAML))
	require.NoError(t, err, "a bad chain never fails the whole import")
	supported := map[string]bool{}
	reasons := map[string]string{}
	for _, node := range parsed.Nodes {
		supported[node.Name] = node.Supported
		reasons[node.Name] = node.UnsupportedReason
	}
	assert.True(t, supported["Front"])
	assert.True(t, supported["Landing"], "a chain target that exists stays supported")
	assert.True(t, supported["Through-Group"], "a dialer-proxy target may be a group")
	assert.False(t, supported["Missing-Target"])
	assert.Equal(t, "Proxy chain target does not exist", reasons["Missing-Target"])
	assert.False(t, supported["Loop-A"])
	assert.False(t, supported["Loop-B"])
	assert.Equal(t, "Proxy chain loops back to the node", reasons["Loop-A"])
	assert.False(t, supported["Chain-Self"])
}

func TestManagedProxyClashParserAcceptsExtendedProtocolsAndIgnoresExtraFields(t *testing.T) {
	const syntheticYAML = `proxies:
  - {name: TUIC-1, type: tuic, server: tuic.invalid, port: 443, uuid: 00000000-0000-4000-8000-000000000003, token: synthetic-tuic, alpn: [h3], congestion_controller: cubic, udp-relay-mode: native}
  - {name: Hysteria-1, type: hysteria, server: hy.invalid, port: 443, auth-str: synthetic-hy, up: 100, down: 200}
  - {name: SSR-1, type: ssr, server: ssr.invalid, port: 443, cipher: aes-256-cfb, password: synthetic-ssr, protocol: auth_aes128_md5, obfs: tls1.2_ticket_auth, protocol-param: synthetic-pp, obfs-param: synthetic-op}
  - {name: AnyTLS-1, type: anytls, server: anytls.invalid, port: 443, password: synthetic-anytls}
  - {name: VLESS-Extra, type: vless, server: vless.invalid, port: 443, uuid: 00000000-0000-4000-8000-000000000004, alterId: 0, cipher: auto}
  - {name: Skip-Cert, type: ss, server: skip.invalid, port: 443, cipher: aes-256-gcm, password: synthetic-skip, skip-cert-verify: true}
`
	parsed, err := ParseClashSubscription([]byte(syntheticYAML))
	require.NoError(t, err)
	byName := map[string]model.ProxyNodeInput{}
	for _, node := range parsed.Nodes {
		byName[node.Name] = node
	}
	assert.True(t, byName["TUIC-1"].Supported)
	assert.True(t, byName["Hysteria-1"].Supported)
	assert.True(t, byName["SSR-1"].Supported)
	assert.True(t, byName["AnyTLS-1"].Supported)
	assert.True(t, byName["VLESS-Extra"].Supported, "protocol-irrelevant extra fields are ignored")
	assert.False(t, byName["Skip-Cert"].Supported, "skip-cert-verify: true stays unsupported")
	assert.Equal(t, "This node disabled certificate verification", byName["Skip-Cert"].UnsupportedReason)
}

func TestManagedProxyNodesNaturalSortOrderSurvivesPagination(t *testing.T) {
	managedProxyStoreFixture(t)
	const syntheticYAML = `proxies:
  - {name: 香港 10, type: ss, server: hk-10.invalid, port: 443, cipher: aes-256-gcm, password: synthetic-hk-10}
  - {name: 香港 2, type: ss, server: hk-2.invalid, port: 443, cipher: aes-256-gcm, password: synthetic-hk-2}
  - {name: 香港 1, type: ss, server: hk-1.invalid, port: 443, cipher: aes-256-gcm, password: synthetic-hk-1}
  - {name: Alpha 9, type: ss, server: a9.invalid, port: 443, cipher: aes-256-gcm, password: synthetic-a9}
`
	result, err := ImportClashSubscription(t.Context(), ClashSubscriptionImport{Name: "Sort", Source: "file", Data: []byte(syntheticYAML)})
	require.NoError(t, err)
	firstPage, total, err := model.ListProxyNodesSorted(t.Context(), result.SubscriptionID, 0, 2, "name", "asc")
	require.NoError(t, err)
	require.EqualValues(t, 4, total)
	require.Len(t, firstPage, 2)
	assert.Equal(t, "Alpha 9", firstPage[0].Name)
	assert.Equal(t, "香港 1", firstPage[1].Name)
	secondPage, _, err := model.ListProxyNodesSorted(t.Context(), result.SubscriptionID, 2, 2, "name", "asc")
	require.NoError(t, err)
	require.Len(t, secondPage, 2)
	assert.Equal(t, "香港 2", secondPage[0].Name, "natural order puts 香港 2 before 香港 10 across pages")
	assert.Equal(t, "香港 10", secondPage[1].Name)
	descending, _, err := model.ListProxyNodesSorted(t.Context(), result.SubscriptionID, 0, 4, "name", "desc")
	require.NoError(t, err)
	assert.Equal(t, "香港 10", descending[0].Name)
}

func TestManagedProxyNodesBatchEnableReportsPartialFailures(t *testing.T) {
	managedProxyStoreFixture(t)
	const syntheticYAML = `proxies:
  - {name: Good-1, type: ss, server: good-1.invalid, port: 443, cipher: aes-256-gcm, password: synthetic-good-1}
  - {name: Good-2, type: ss, server: good-2.invalid, port: 443, cipher: aes-256-gcm, password: synthetic-good-2}
  - {name: Bad, type: future-transport, password: synthetic-bad}
`
	result, err := ImportClashSubscription(t.Context(), ClashSubscriptionImport{Name: "Batch", Source: "file", Data: []byte(syntheticYAML)})
	require.NoError(t, err)
	rows, _, err := model.ListProxyNodes(t.Context(), result.SubscriptionID, 0, 20)
	require.NoError(t, err)
	localMihomoFixture(t, model.DB)
	ids := make([]int, 0, len(rows)+1)
	var badID int
	for _, node := range rows {
		ids = append(ids, node.Id)
		if !node.Supported {
			badID = node.Id
		}
	}
	ids = append(ids, 999999)
	succeeded, failed := model.SetProxyNodeEnabledBatch(t.Context(), ids, true)
	assert.Len(t, succeeded, 2)
	assert.Contains(t, failed, badID, "the unsupported node reports its own failure")
	assert.Contains(t, failed, 999999, "a missing node reports its own failure")
	assert.NotEmpty(t, failed[badID], "the failure carries a reason")
	var enabled int64
	require.NoError(t, model.DB.Model(&model.ProxyNode{}).Where("id IN ? AND enabled = ?", []int{succeeded[0].Id, succeeded[1].Id}, true).Count(&enabled).Error)
	assert.EqualValues(t, 2, enabled)
}

func TestManagedProxyProviderPlanKeepsSingleMemberIdentity(t *testing.T) {
	managedProxyStoreFixture(t)
	providerNode := map[string]any{"name": "Provider-HK", "type": "ss", "server": "p.invalid", "port": 443, "cipher": "aes-256-gcm", "password": "synthetic-provider"}
	provider := storedClashProvider{Name: "remote", Type: "http", URL: "https://provider.invalid/nodes.yaml", Nodes: []map[string]any{providerNode}}
	proxies := map[string]map[string]any{}
	order := []string{}
	dialers := map[string][]string{}
	expanded := expandClashProvider(provider, proxies, &order, dialers)
	require.Len(t, expanded.Names, 1, "the provider node is expanded under a provider-specific engine name")
	managed := &model.EgressGroup{Name: "HK", NameKey: model.EgressGroupNameKey("HK"), Enabled: true, Revision: 1, SourceSubscriptionId: 1, SourceName: "HK", SourceNameKey: exportedEgressGroupKey("HK")}
	require.NoError(t, model.DB.Create(managed).Error)
	endpoint, _, err := model.RegisterEgressEndpoint(t.Context(), model.EgressEndpointKindMihomoNode, "42")
	require.NoError(t, err)
	subscription := model.ProxySubscription{Id: 1, Name: "Sub", Groups: `[{"name":"HK","type":"select","proxies":["HK-1"],"use":["remote"]}]`, GroupSource: `{"groups":[{"name":"HK","type":"select","proxies":["HK-1"],"use":["remote"]}]}`,
		ProvidersJson: `[{"name":"remote","type":"http","url":"https://provider.invalid/nodes.yaml","nodes":[{"name":"Provider-HK","type":"ss","server":"p.invalid","port":443,"cipher":"aes-256-gcm","password":"synthetic-provider"}]}]`}
	artifacts, err := buildClashSubscriptionArtifacts(t.Context(), model.DB, subscription)
	require.NoError(t, err)
	require.Len(t, artifacts.GroupPlan, 1, "the managed group is found for this subscription")
	require.NotEmpty(t, artifacts.GroupPlan[0].Use, "the group's use list is carried into the plan")
	require.NoError(t, model.DB.Create(&model.EgressGroupMember{GroupId: managed.Id, EndpointId: endpoint.Id}).Error)
	artifacts, err = buildClashSubscriptionArtifacts(t.Context(), model.DB, subscription)
	require.NoError(t, err)
	artifacts.Providers = []ClashProviderArtifacts{expanded}
	artifacts.Proxies = []map[string]any{}
	document, err := renderClashSubscriptionEngineConfig(artifacts)
	require.NoError(t, err)
	var rendered struct {
		Groups []map[string]any `yaml:"proxy-groups"`
	}
	require.NoError(t, yaml.Unmarshal(document, &rendered))
	require.Len(t, rendered.Groups, 1)
	members, _ := rendered.Groups[0]["proxies"].([]any)
	uses, _ := rendered.Groups[0]["use"].([]any)
	assert.Len(t, uses, 1)
	assert.Empty(t, members, "a group that declares use must not also list the same provider nodes in proxies")
}

func TestManagedProxyProviderOverrideDialerIsAppliedToExpandedNodes(t *testing.T) {
	managedProxyStoreFixture(t)
	const syntheticYAML = `proxies:
  - {name: Front, type: ss, server: front.invalid, port: 443, cipher: aes-256-gcm, password: synthetic-front}
proxy-providers:
  remote:
    type: http
    url: https://provider.invalid/nodes.yaml
    override:
      dialer-proxy: Front
    filter: HK
    exclude-filter: Bad
`
	parsed, err := ParseClashSubscription([]byte(syntheticYAML))
	require.NoError(t, err)
	require.Len(t, parsed.Providers, 1)
	assert.Equal(t, "Front", parsed.Providers[0].Dialer)
	assert.Equal(t, "HK", parsed.Providers[0].Filter)
	assert.Equal(t, "Bad", parsed.Providers[0].Exclude)
	parsed.Providers[0].Nodes = []map[string]any{
		{"name": "HK-Good", "type": "ss", "server": "good.invalid", "port": 443, "cipher": "aes-256-gcm", "password": "synthetic-good"},
		{"name": "HK-Bad", "type": "ss", "server": "bad.invalid", "port": 443, "cipher": "aes-256-gcm", "password": "synthetic-bad"},
	}
	proxies := map[string]map[string]any{}
	order := []string{}
	dialers := map[string][]string{}
	artifacts := &ClashSubscriptionArtifacts{Providers: []ClashProviderArtifacts{expandClashProvider(storedClashProvider{Name: "remote", Type: "http", Nodes: parsed.Providers[0].Nodes, Filter: parsed.Providers[0].Filter, Exclude: parsed.Providers[0].Exclude, Dialer: parsed.Providers[0].Dialer}, proxies, &order, dialers)}}
	require.Len(t, artifacts.Providers[0].Names, 1)
	first := artifacts.Providers[0].Names[0]
	targets := dialers[first]
	require.Len(t, targets, 1, "expanded provider nodes carry the override dialer-proxy before resolution")
	artifacts.GroupPlan = []ClashEngineGroup{{SourceName: "HK", Name: clashGroupProxyName("HK"), Type: "select", Use: []string{"remote"}}}
	proxies[clashGroupProxyName("HK")] = map[string]any{"name": clashGroupProxyName("HK"), "type": "select", "proxies": []string{}, "use": []string{"remote"}}
	frontNode := model.ProxyNode{Id: 7, Name: "Front"}
	front := engineProxyNameForNode(frontNode)
	groupProxy := map[string]string{}
	nodeByName := map[string]*model.ProxyNode{"Front": &frontNode}
	resolved := resolveClashDialer(first, targets, groupProxy, nodeByName, proxies)
	assert.Equal(t, front, resolved, "the provider dialer target resolves to the subscriber node engine name")
	assert.NotEmpty(t, dialers)
}

func TestManagedProxyProviderFilterLongerThanLimitSurvivesParse(t *testing.T) {
	longFilter := strings.Repeat("a", 1100)
	syntheticYAML := `proxies:
  - {name: Front, type: ss, server: front.invalid, port: 443, cipher: aes-256-gcm, password: synthetic-front}
proxy-providers:
  remote:
    type: http
    url: https://provider.invalid/nodes.yaml
    filter: ` + longFilter + `
`
	parsed, err := ParseClashSubscription([]byte(syntheticYAML))
	require.NoError(t, err)
	require.Len(t, parsed.Providers, 1)
	assert.Equal(t, longFilter, parsed.Providers[0].Filter, "a valid filter longer than 1024 chars must not be dropped silently")
}

func TestManagedProxyReimportWithGroupSelectionSkipsExistingGroups(t *testing.T) {
	managedProxyStoreFixture(t)
	const syntheticYAML = `proxies:
  - {name: HK-1, type: ss, server: hk.invalid, port: 443, cipher: aes-256-gcm, password: synthetic-hk}
proxy-groups:
  - {name: HK, type: select, proxies: [HK-1]}
`
	first, err := ImportClashSubscription(t.Context(), ClashSubscriptionImport{Name: "Sub", Source: "file", Data: []byte(syntheticYAML)})
	require.NoError(t, err)
	require.Equal(t, 1, first.GroupsCreated)
	groups := egressGroupsBySource(t, first.SubscriptionID)
	require.Contains(t, groups, "HK")
	const changedYAML = `proxies:
  - {name: HK-1, type: ss, server: hk.invalid, port: 443, cipher: aes-256-gcm, password: synthetic-hk}
  - {name: HK-2, type: ss, server: hk2.invalid, port: 443, cipher: aes-256-gcm, password: synthetic-hk2}
proxy-groups:
  - {name: HK, type: select, proxies: [HK-1, HK-2]}
`
	result, err := ImportClashSubscription(t.Context(), ClashSubscriptionImport{SubscriptionID: first.SubscriptionID, Name: "Sub", Source: "file", Data: []byte(changedYAML), GroupSelection: []string{}})
	require.NoError(t, err)
	require.Len(t, result.GroupPlan, 1)
	assert.True(t, result.GroupPlan[0].Exists)
	assert.True(t, result.GroupPlan[0].Selected, "a group that already existed stays selected when group_selection omits it")
	ids, err := model.EgressGroupEndpointIDs(t.Context(), groups["HK"].Id)
	require.NoError(t, err)
	require.Len(t, ids, 2, "a group that already existed and is omitted from group_selection is still synced")
}
