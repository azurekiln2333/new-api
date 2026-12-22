package service

import (
	"bytes"
	"context"
	"crypto/tls"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/alicebob/miniredis/v2"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func setupDomainRelayTestEnv(t *testing.T, localNode, remoteNode, remoteOrigin, secret string) (*miniredis.Miniredis, *model.Channel) {
	t.Helper()
	managedProxyStoreFixture(t)
	require.NoError(t, model.DB.AutoMigrate(&model.SystemInstance{}, &model.Channel{}, &model.EgressEndpoint{}, &model.EgressGroup{}, &model.EgressGroupMember{}, &model.SystemTask{}, &model.SystemTaskLock{}))

	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	prevRDB, prevRedisEnabled := common.RDB, common.RedisEnabled
	common.RDB, common.RedisEnabled = rdb, true
	t.Cleanup(func() { common.RDB, common.RedisEnabled = prevRDB, prevRedisEnabled })

	prevSecret := os.Getenv("NODE_RELAY_SECRET")
	require.NoError(t, os.Setenv("NODE_RELAY_SECRET", secret))
	t.Cleanup(func() { _ = os.Setenv("NODE_RELAY_SECRET", prevSecret) })

	prevStart := common.StartTime
	common.StartTime = time.Now().Unix() - 10
	t.Cleanup(func() { common.StartTime = prevStart })

	prevNodeName := common.NodeName
	common.NodeName = localNode
	t.Cleanup(func() { common.NodeName = prevNodeName })

	epLocal, _, err := model.RegisterEgressEndpoint(t.Context(), model.EgressEndpointKindClusterNode, localNode)
	require.NoError(t, err)
	epRemote, _, err := model.RegisterEgressEndpoint(t.Context(), model.EgressEndpointKindClusterNode, remoteNode)
	require.NoError(t, err)
	_ = epLocal

	baseURL := "https://api.openai.com"
	setting := `{"egress_node_mode":"include","egress_node_refs":["member:` + strconv.Itoa(epRemote.Id) + `"]}`
	ch := &model.Channel{Type: constant.ChannelTypeOpenAI, Key: "sk-test", Name: "domain-egress-test", Models: "gpt-4o", Group: "default", BaseURL: &baseURL, Setting: &setting}
	require.NoError(t, model.DB.Create(ch).Error)

	now := common.GetTimestamp()
	revs, err := model.GetLatestSyncRevisions()
	require.NoError(t, err)
	syncInfo := map[string]NodeSyncTopicState{
		model.SyncTopicEgress:   {Revision: revs[model.SyncTopicEgress], AppliedAt: now},
		model.SyncTopicChannels: {Revision: revs[model.SyncTopicChannels], AppliedAt: now},
	}
	infoBytes, err := common.Marshal(SystemInstanceInfo{Sync: syncInfo})
	require.NoError(t, err)
	require.NoError(t, model.DB.Create(&model.SystemInstance{NodeName: localNode, StartedAt: common.StartTime, LastSeenAt: now, Info: string(infoBytes)}).Error)
	require.NoError(t, model.DB.Create(&model.SystemInstance{NodeName: remoteNode, StartedAt: common.StartTime + 1, LastSeenAt: now, Info: string(infoBytes)}).Error)

	nodeSync.mu.Lock()
	prevStates := nodeSync.states
	prevFailed := nodeSync.listFailed
	nodeSync.states = map[string]NodeSyncTopicState{
		model.SyncTopicEgress:   {Revision: revs[model.SyncTopicEgress], AppliedAt: now},
		model.SyncTopicChannels: {Revision: revs[model.SyncTopicChannels], AppliedAt: now},
	}
	nodeSync.listFailed = false
	nodeSync.mu.Unlock()
	t.Cleanup(func() {
		nodeSync.mu.Lock()
		nodeSync.states = prevStates
		nodeSync.listFailed = prevFailed
		nodeSync.mu.Unlock()
	})

	domainsJSON, err := common.Marshal(map[string]string{remoteNode: remoteOrigin})
	require.NoError(t, err)
	require.NoError(t, model.DB.Create(&model.Option{Key: model.ProxyEgressNodeDomainsKey, Value: string(domainsJSON)}).Error)
	require.NoError(t, PublishNodeEgressRuntimeSnapshot(t.Context()))
	return mr, ch
}

func TestNodeDomainRelayHandlerRejectsUnconfiguredAndUntrustedRequests(t *testing.T) {
	_, _ = setupDomainRelayTestEnv(t, "node-a", "node-b", "https://node-b.example.com", "synthetic-domain-relay-secret-32bytes!!")

	// Local node-a has no domain bound -> must fail closed with 404 even on the internal path.
	handler := NodeEgressHTTPHandler(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusTeapot)
	}))
	req := httptest.NewRequest(http.MethodGet, NodeEgressInternalPath, nil)
	req.Header.Set("X-Forwarded-Proto", "https")
	req.Header.Set("X-Forwarded-For", "127.0.0.1")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusNotFound, rec.Code)

	// Bind local domain for node-a; non-WebSocket / cookie-bearing requests must be rejected.
	domainsJSON, err := common.Marshal(map[string]string{"node-a": "https://node-a.example.com"})
	require.NoError(t, err)
	require.NoError(t, model.DB.Model(&model.Option{}).Where("`key` = ?", model.ProxyEgressNodeDomainsKey).Update("value", string(domainsJSON)).Error)
	require.NoError(t, PublishNodeEgressRuntimeSnapshot(t.Context()))

	for _, tc := range []struct {
		name   string
		method string
		header map[string]string
	}{
		{name: "plain GET without upgrade", method: http.MethodGet},
		{name: "plain POST", method: http.MethodPost},
		{name: "cookie rejected", method: http.MethodGet, header: map[string]string{"Cookie": "session=abc", "Connection": "Upgrade", "Upgrade": "websocket"}},
		{name: "authorization rejected", method: http.MethodGet, header: map[string]string{"Authorization": "Bearer sk-1", "Connection": "Upgrade", "Upgrade": "websocket"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(tc.method, NodeEgressInternalPath, nil)
			for k, v := range tc.header {
				r.Header.Set(k, v)
			}
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, r)
			assert.Equal(t, http.StatusServiceUnavailable, w.Code)
		})
	}
}

func TestNodeDomainRelayEndToEndProbeAndStreamingThroughReverseProxy(t *testing.T) {
	secret := "synthetic-domain-relay-secret-0123456789abcdef"

	// Simulate an edge reverse proxy terminating outer HTTPS and forwarding plain
	// HTTP (r.TLS == nil) to the target node's NodeDomainRelayHandler.
	var targetOrigin string
	var serverNodeName = "node-b"
	var serverStartTime int64

	// Start outer HTTPS server simulating Nginx/Caddy fronting node-b's plain HTTP handler.
	outerProxy := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Strip r.TLS as a real reverse proxy forwarding to container HTTP port 3000 would.
		r.TLS = nil
		nodeDomainRelayHandlerForIdentity(serverNodeName, serverStartTime).ServeHTTP(w, r)
	}))
	t.Cleanup(outerProxy.Close)

	parsedProxy, err := url.Parse(outerProxy.URL)
	require.NoError(t, err)
	targetOrigin = "https://" + parsedProxy.Host

	_, ch := setupDomainRelayTestEnv(t, "node-a", serverNodeName, targetOrigin, secret)
	serverStartTime = common.StartTime + 1

	// Hook only outer test TLS roots & dialer for httptest loopback TLS server;
	// inner TLS 1.3 mTLS remains 100% real stdlib crypto/tls.
	prevOuterTLS := nodeDomainOuterTLSConfig
	prevOuterDial := nodeDomainDialContext
	nodeDomainOuterTLSConfig = func(serverName string) *tls.Config {
		cfg := outerProxy.Client().Transport.(*http.Transport).TLSClientConfig.Clone()
		cfg.ServerName = serverName
		return cfg
	}
	nodeDomainDialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, network, parsedProxy.Host)
	}
	t.Cleanup(func() {
		nodeDomainOuterTLSConfig = prevOuterTLS
		nodeDomainDialContext = prevOuterDial
	})

	// Mock upstream called by node-b after verifying inner mTLS + HMAC + policy.
	prevUpstream := nodeEgressUpstreamClientFactory
	upstreamHits := 0
	nodeEgressUpstreamClientFactory = func(_ dto.ChannelSettings, target *url.URL) *http.Client {
		return &http.Client{Transport: firstByteTestTransport(func(req *http.Request) (*http.Response, error) {
			upstreamHits++
			assert.Equal(t, "https://api.openai.com/v1/chat/completions", req.URL.String())
			assert.Equal(t, "Bearer upstream-secret-key", req.Header.Get("Authorization"))
			body, _ := io.ReadAll(req.Body)
			assert.Equal(t, `{"model":"gpt-4o","stream":true}`, string(body))
			return &http.Response{
				StatusCode: http.StatusOK,
				Proto:      "HTTP/1.1",
				Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
				Body:       io.NopCloser(bytes.NewBufferString("data: chunk-1\n\ndata: [DONE]\n\n")),
			}, nil
		})}
	}
	t.Cleanup(func() { nodeEgressUpstreamClientFactory = prevUpstream })

	// 1. Domain probe from node-a to node-b must succeed end-to-end.
	var remoteInstance model.SystemInstance
	require.NoError(t, model.DB.Where("node_name = ?", serverNodeName).First(&remoteInstance).Error)
	obs := ProbeNodeEgress(t.Context(), &remoteInstance, nil)
	require.True(t, obs.Eligible, "domain probe must succeed, got reason=%q", obs.Reason)
	assert.Empty(t, obs.Reason)
	require.NotNil(t, obs.LatencyMs)

	// 2. Real streaming relay via WithNodeEgressTransport from node-a -> node-b -> mock upstream.
	settings, err := model.ReadChannelEgressSettings(ch.Setting)
	require.NoError(t, err)
	directFallbackCalled := false
	next := firstByteTestTransport(func(*http.Request) (*http.Response, error) {
		directFallbackCalled = true
		return nil, assert.AnError
	})
	rt, err := WithNodeEgressTransport(t.Context(), ch.Id, settings, next)
	require.NoError(t, err)

	payload := []byte(`{"model":"gpt-4o","stream":true}`)
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "https://api.openai.com/v1/chat/completions", bytes.NewReader(payload))
	require.NoError(t, err)
	req.GetBody = func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(payload)), nil }
	req.Header.Set("Authorization", "Bearer upstream-secret-key")
	req.Header.Set("Content-Type", "application/json")

	resp, err := rt.RoundTrip(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	assert.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Equal(t, "text/event-stream", resp.Header.Get("Content-Type"))
	streamBody, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	assert.Equal(t, "data: chunk-1\n\ndata: [DONE]\n\n", string(streamBody))
	assert.Equal(t, 1, upstreamHits)
	assert.False(t, directFallbackCalled, "domain relay must never fall back to direct")

	// 3. Missing/short cluster secret must fail closed and NEVER fall back to direct.
	require.NoError(t, os.Setenv("NODE_RELAY_SECRET", "too-short"))
	obsFail := ProbeNodeEgress(t.Context(), &remoteInstance, nil)
	assert.False(t, obsFail.Eligible)
	assert.Equal(t, "not_configured", obsFail.FailureReason, "a short cluster secret must name its concrete probe cause")
	assert.False(t, obsFail.Eligible)
	assert.False(t, directFallbackCalled)

	// 4. Mismatched cluster secrets between client and server must fail inner TLS 1.3 mTLS handshake.
	require.NoError(t, os.Setenv("NODE_RELAY_SECRET", secret))
	clientCfg, err := nodeDomainClientTLSConfig("node-a", serverNodeName)
	require.NoError(t, err)
	require.NoError(t, os.Setenv("NODE_RELAY_SECRET", "different-wrong-cluster-secret-0123456789"))
	serverCfg, err := nodeDomainServerTLSConfig(serverNodeName)
	require.NoError(t, err)
	cConn, sConn := net.Pipe()
	serverErrCh := make(chan error, 1)
	go func() {
		srv := tls.Server(sConn, serverCfg)
		serverErrCh <- srv.Handshake()
		_ = srv.Close()
	}()
	cli := tls.Client(cConn, clientCfg)
	cliErr := cli.Handshake()
	_ = cli.Close()
	srvErr := <-serverErrCh
	assert.Error(t, cliErr, "mismatched cluster secret must fail client inner mTLS handshake")
	assert.Error(t, srvErr, "mismatched cluster secret must fail server inner mTLS handshake")
}

func TestNodeDomainOptionGuardAndNormalization(t *testing.T) {
	managedProxyStoreFixture(t)

	for _, tc := range []struct {
		raw  string
		want string
		ok   bool
	}{
		{"", "", true},
		{"hk.example.com", "https://hk.example.com", true},
		{"HK.Example.COM:8443", "https://hk.example.com:8443", true},
		{"https://syd01.example.com", "https://syd01.example.com", true},
		{"http://hk.example.com", "", false},
		{"https://hk.example.com/path", "", false},
		{"https://user@hk.example.com", "", false},
		{"hk.example.com/foo", "", false},
	} {
		got, err := model.NormalizeNodeRelayDomain(tc.raw)
		if tc.ok {
			require.NoError(t, err, tc.raw)
			assert.Equal(t, tc.want, got, tc.raw)
		} else {
			assert.Error(t, err, tc.raw)
		}
	}

	assert.True(t, model.IsProxyMihomoOption(model.ProxyEgressNodeDomainsKey))
	assert.True(t, model.IsProxyMihomoOption(model.ProxyEgressClusterSecretKey))
	assert.True(t, model.IsProxyMihomoOption(model.ProxyMihomoLocalOptionKey))
	filtered, err := model.FilterProxyMihomoOptions(map[string]string{
		model.ProxyEgressNodeDomainsKey:   `{"node-a":"https://a.example.com"}`,
		model.ProxyEgressClusterSecretKey: "sealed",
		"SiteName":                        "ok",
	})
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"SiteName": "ok"}, filtered)
}
