package egresstest

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service"
	"github.com/alicebob/miniredis/v2"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/require"
)

const channelEgressTestSecret = "synthetic-domain-relay-secret-0123456789abcdef"

// ChannelEgressFixture runs a real two-instance channel egress topology in one
// test process. Node-a owns the channel, node-b is the bound egress node behind
// an outer TLS reverse proxy, and every upstream dial is forced through node-b.
// A counter on node-a's local dialer makes any silent local fallback visible.
type ChannelEgressFixture struct {
	T            *testing.T
	Channel      *model.Channel
	Settings     dto.ChannelSettings
	UpstreamHits atomic.Int32
	// ServeUpstream answers the bound node's upstream request instead of the
	// generic JSON reply. It returns handled=false for a request the default
	// reply should serve.
	ServeUpstream      func(*http.Request) (*http.Response, bool)
	UpstreamURL        atomic.Value
	UpstreamBody       atomic.Value
	UpstreamTrace      atomic.Value
	UpstreamReply      atomic.Value
	ReplyFunc          atomic.Value
	LocalDirect        atomic.Int32
	ProxyHits          atomic.Int32
	ProxyURL           string
	Upstream           *httptest.Server
	TargetOrigin       string
	RewriteUpstreamURL func(string) string
	previous           []func()
}

type ChannelEgressOptions struct {
	ChannelType int
	BaseURL     string
	Settings    func(*dto.ChannelSettings)
	// WithProxy starts a real HTTP CONNECT proxy and assigns it to the channel.
	// Requests forwarded by node-b must leave through this proxy.
	WithProxy bool
}

// SetupChannelEgressFixture creates the two-instance topology for tests outside
// package service.
func SetupChannelEgressFixture(t *testing.T, options ChannelEgressOptions) *ChannelEgressFixture {
	t.Helper()
	fixture := &ChannelEgressFixture{T: t}
	restore := func(fn func()) { fixture.previous = append(fixture.previous, fn) }

	require.NoError(t, model.DB.AutoMigrate(&model.SystemInstance{}, &model.Channel{}, &model.EgressEndpoint{},
		&model.EgressGroup{}, &model.EgressGroupMember{}, &model.SystemTask{}, &model.SystemTaskLock{},
		&model.Option{}, &model.Midjourney{}, &model.Task{}, &model.User{}))
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	prevRDB, prevRedisEnabled := common.RDB, common.RedisEnabled
	common.RDB, common.RedisEnabled = rdb, true
	restore(func() { common.RDB, common.RedisEnabled = prevRDB, prevRedisEnabled })

	prevSecret := os.Getenv("NODE_RELAY_SECRET")
	require.NoError(t, os.Setenv("NODE_RELAY_SECRET", channelEgressTestSecret))
	restore(func() { _ = os.Setenv("NODE_RELAY_SECRET", prevSecret) })

	prevStart, prevNodeName := common.StartTime, common.NodeName
	common.StartTime, common.NodeName = time.Now().Unix()-10, "node-a"
	restore(func() { common.StartTime, common.NodeName = prevStart, prevNodeName })

	_, _, err := model.RegisterEgressEndpoint(t.Context(), model.EgressEndpointKindClusterNode, "node-a")
	require.NoError(t, err)
	remoteEndpoint, _, err := model.RegisterEgressEndpoint(t.Context(), model.EgressEndpointKindClusterNode, "node-b")
	require.NoError(t, err)
	require.NoError(t, model.DB.Where("node_name IN ?", []string{"node-a", "node-b"}).Delete(&model.SystemInstance{}).Error)
	require.NoError(t, service.ResetNodeEgressProbeStateForTest())

	baseURL := options.BaseURL
	if baseURL == "" {
		baseURL = "https://api.openai.com"
	}
	settings := dto.ChannelSettings{
		BaseURLs:       []string{baseURL},
		EgressNodeMode: dto.EgressNodeModeInclude,
		EgressNodeRefs: []string{"member:" + strconv.Itoa(remoteEndpoint.Id)},
	}
	if options.WithProxy {
		proxyServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodConnect {
				http.Error(w, "proxy requires CONNECT", http.StatusMethodNotAllowed)
				return
			}
			fixture.ProxyHits.Add(1)
			dst, dialErr := net.DialTimeout("tcp", r.Host, 5*time.Second)
			if dialErr != nil {
				http.Error(w, dialErr.Error(), http.StatusBadGateway)
				return
			}
			hijacker, ok := w.(http.Hijacker)
			if !ok {
				_ = dst.Close()
				http.Error(w, "hijack unsupported", http.StatusInternalServerError)
				return
			}
			client, _, hijackErr := hijacker.Hijack()
			if hijackErr != nil {
				_ = dst.Close()
				return
			}
			_, _ = client.Write([]byte("HTTP/1.1 200 Connection Established\r\n\r\n"))
			var wg sync.WaitGroup
			wg.Add(2)
			go func() { defer wg.Done(); _, _ = io.Copy(dst, client); _ = dst.Close() }()
			go func() { defer wg.Done(); _, _ = io.Copy(client, dst); _ = client.Close() }()
			wg.Wait()
		}))
		t.Cleanup(proxyServer.Close)
		fixture.ProxyURL = proxyServer.URL
		settings.Proxy = proxyServer.URL
	}
	if options.Settings != nil {
		options.Settings(&settings)
	}
	require.NoError(t, settings.NormalizeEgressNodePolicy())
	encodedSettings, err := common.Marshal(settings)
	require.NoError(t, err)
	setting := string(encodedSettings)
	channelType := options.ChannelType
	if channelType == 0 {
		channelType = constant.ChannelTypeOpenAI
	}
	fixture.Channel = &model.Channel{Type: channelType, Key: "sk-test", Name: "egress-coverage-test",
		Models: "gpt-4o", Group: "default", Status: common.ChannelStatusEnabled, BaseURL: &baseURL, Setting: &setting}
	require.NoError(t, model.DB.Create(fixture.Channel).Error)
	fixture.Settings = settings

	now := common.GetTimestamp()
	revisions, err := model.GetLatestSyncRevisions()
	require.NoError(t, err)
	infoBytes, err := common.Marshal(service.SystemInstanceInfo{
		Sync: map[string]service.NodeSyncTopicState{
			model.SyncTopicEgress:   {Revision: revisions[model.SyncTopicEgress], AppliedAt: now},
			model.SyncTopicChannels: {Revision: revisions[model.SyncTopicChannels], AppliedAt: now},
		},
		EgressDigestVersion: service.NodeEgressDigestVersion,
		Egress: &service.SystemInstanceEgressInfo{Ready: true,
			ProtocolVersion: service.NodeEgressProtocolVersion, Purposes: service.NodeEgressAdvertisedPurposesForTest()},
	})
	require.NoError(t, err)
	require.NoError(t, model.DB.Create(&model.SystemInstance{NodeName: "node-a", StartedAt: common.StartTime, LastSeenAt: now, Info: string(infoBytes)}).Error)
	require.NoError(t, model.DB.Create(&model.SystemInstance{NodeName: "node-b", StartedAt: common.StartTime + 1, LastSeenAt: now, Info: string(infoBytes)}).Error)

	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fixture.UpstreamHits.Add(1)
		fixture.UpstreamURL.Store(r.Method + " " + r.URL.String())
		body, _ := io.ReadAll(r.Body)
		fixture.UpstreamBody.Store(string(body))
		trace, _ := fixture.UpstreamTrace.Load().([]string)
		fixture.UpstreamTrace.Store(append(trace, r.Method+" "+r.URL.Path))
		if fixture.ServeUpstream != nil {
			if response, handled := fixture.ServeUpstream(r); handled {
				for name, values := range response.Header {
					w.Header()[name] = values
				}
				w.WriteHeader(response.StatusCode)
				_, _ = io.Copy(w, response.Body)
				_ = response.Body.Close()
				return
			}
		}
		reply, _ := fixture.UpstreamReply.Load().(string)
		if dynamic, ok := fixture.ReplyFunc.Load().(func(*http.Request) string); ok {
			reply = dynamic(r)
		}
		if reply == "" {
			reply = `{"ok":true}`
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(reply))
	}))
	t.Cleanup(upstream.Close)
	fixture.Upstream = upstream

	// Point the fixture channel's base host at node-b's upstream TLS listener so
	// the real receiver dialer reaches it while node-a's dialer stays counted.
	nodeBHandler := service.NodeEgressDomainRelayHandlerForTest("node-b", common.StartTime+1)
	outerProxy := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.TLS = nil
		nodeBHandler.ServeHTTP(w, r)
	}))
	t.Cleanup(outerProxy.Close)
	parsedProxy, err := url.Parse(outerProxy.URL)
	require.NoError(t, err)
	fixture.TargetOrigin = "https://" + parsedProxy.Host
	domainsJSON, err := common.Marshal(map[string]string{"node-b": fixture.TargetOrigin})
	require.NoError(t, err)
	require.NoError(t, model.DB.Create(&model.Option{Key: model.ProxyEgressNodeDomainsKey, Value: string(domainsJSON)}).Error)
	require.NoError(t, service.PublishNodeEgressRuntimeSnapshot(t.Context()))
	require.NoError(t, service.MarkEgressTopicsAppliedForTest(0, 0))
	require.NoError(t, service.ObserveEgressTargetsForTest())

	// The bound node dials this fixture's TLS upstream through its own upstream
	// client, which the service exposes as a test seam. The target keeps the URL
	// the request named, so the receiver's own host and redirect rules still run;
	// only the socket is pinned to the local listener. Node-a still only has the
	// counting dialer below, so a local direct dial stays visible as a count.
	previousUpstreamFactory := service.SetNodeEgressUpstreamClientFactoryForTest(func(_ dto.ChannelSettings, target *url.URL) *http.Client {
		return fixture.nodeEgressUpstreamClient(target)
	})
	restore(func() { service.SetNodeEgressUpstreamClientFactoryForTest(previousUpstreamFactory) })

	// Artifact and WebSocket control frames travel through the domain tunnel to
	// node-b, so the local direct dialer must not intercept that internal hop.
	prevDomainDial := service.SetNodeEgressDomainDialForTest(func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, network, parsedProxy.Host)
	})
	restore(func() { service.SetNodeEgressDomainDialForTest(prevDomainDial) })
	prevOuterTLS := service.SetNodeEgressDomainOuterTLSConfigForTest(func(serverName string) *tls.Config {
		config := outerProxy.Client().Transport.(*http.Transport).TLSClientConfig.Clone()
		config.ServerName = serverName
		return config
	})
	restore(func() { service.SetNodeEgressDomainOuterTLSConfigForTest(prevOuterTLS) })

	countingDial := &http.Transport{Proxy: nil, DialContext: localDirectDial(fixture)}
	prevDefaultTransport, prevHTTPClient := http.DefaultTransport, service.GetHttpClientForTest()
	http.DefaultTransport = countingDial
	service.SetHttpClientForTest(&http.Client{Transport: countingDial})
	service.ResetProxyClientCache()
	restore(func() {
		http.DefaultTransport = prevDefaultTransport
		service.SetHttpClientForTest(prevHTTPClient)
		service.ResetProxyClientCache()
	})
	t.Cleanup(func() {
		for index := len(fixture.previous) - 1; index >= 0; index-- {
			fixture.previous[index]()
		}
	})
	return fixture
}

var errLocalDirect = errors.New("local direct dial is forbidden for a bound channel")

func localDirectDial(fixture *ChannelEgressFixture) func(context.Context, string, string) (net.Conn, error) {
	return func(context.Context, string, string) (net.Conn, error) {
		fixture.LocalDirect.Add(1)
		return nil, errLocalDirect
	}
}

func rewriteHostPort(raw, port string) string {
	parsed, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	parsed.Host = net.JoinHostPort(parsed.Hostname(), port)
	return parsed.String()
}

// nodeEgressUpstreamClient is the bound node's upstream dial for these fixtures:
// it keeps the destination the request named and only pins the socket to the
// fixture's local TLS listener, so the receiver's host, redirect and header
// rules stay under test while the peer's real dialer is replaced.
func (fixture *ChannelEgressFixture) nodeEgressUpstreamClient(target *url.URL) *http.Client {
	dialAddress := fixture.Upstream.Listener.Addr().String()
	transport := &http.Transport{
		DisableKeepAlives: true,
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, network, dialAddress)
		},
		TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12, InsecureSkipVerify: true, ServerName: target.Hostname()},
	}
	return &http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
}
