package service

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const channelEgressTestSecret = "synthetic-domain-relay-secret-0123456789abcdef"

// channelEgressTwoInstances is the real two-node fixture: node-a owns the
// channel, node-b is the bound egress node reached through the domain tunnel,
// and every upstream request is served by an injected receiver-side dialer so
// a direct dial from node-a is always visible as nextHits.
type channelEgressTwoInstances struct {
	channel       *model.Channel
	settings      dto.ChannelSettings
	decision      *nodeEgressDecision
	target        nodeEgressRelayTarget
	upstreamHits  atomic.Int32
	upstreamURL   atomic.Value
	upstreamBody  atomic.Value
	upstreamTrace atomic.Value
	// upstreamReply is the body the bound node's upstream serves. It defaults to
	// a generic success JSON so a test that needs a provider shape can set it.
	upstreamReply atomic.Value
	// upstreamReplyFunc serves a reply that depends on the request, such as a
	// provider that reports the claim only after the POST.
	upstreamReplyFunc atomic.Value
	// localDirect counts every dial this node attempts with its own direct
	// client. The dial itself fails, so a silent local fallback is visible as a
	// count and never as a successful request to the wrong origin.
	localDirect *atomic.Int32
}

// errChannelEgressLocalDirect fails the dial a bound channel must never make.
var errChannelEgressLocalDirect = errors.New("local direct dial is forbidden for a bound channel")

func setupChannelEgressTwoInstances(t *testing.T, settingsMutate func(*dto.ChannelSettings)) *channelEgressTwoInstances {
	t.Helper()
	fixture := &channelEgressTwoInstances{}
	managedProxyStoreFixture(t)
	require.NoError(t, model.DB.AutoMigrate(&model.SystemInstance{}, &model.Channel{}, &model.EgressEndpoint{}, &model.EgressGroup{}, &model.EgressGroupMember{}, &model.SystemTask{}, &model.SystemTaskLock{}))

	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	prevRDB, prevRedisEnabled := common.RDB, common.RedisEnabled
	common.RDB, common.RedisEnabled = rdb, true
	t.Cleanup(func() { common.RDB, common.RedisEnabled = prevRDB, prevRedisEnabled })

	prevSecret := os.Getenv("NODE_RELAY_SECRET")
	require.NoError(t, os.Setenv("NODE_RELAY_SECRET", channelEgressTestSecret))
	t.Cleanup(func() { _ = os.Setenv("NODE_RELAY_SECRET", prevSecret) })

	prevStart := common.StartTime
	common.StartTime = time.Now().Unix() - 10
	t.Cleanup(func() { common.StartTime = prevStart })
	prevNodeName := common.NodeName
	common.NodeName = "node-a"
	t.Cleanup(func() { common.NodeName = prevNodeName })

	_, _, err := model.RegisterEgressEndpoint(t.Context(), model.EgressEndpointKindClusterNode, "node-a")
	require.NoError(t, err)
	remoteEndpoint, _, err := model.RegisterEgressEndpoint(t.Context(), model.EgressEndpointKindClusterNode, "node-b")
	require.NoError(t, err)
	// Other fixtures in this package register the same node names with their own
	// generation, so a leftover row or a cached heartbeat would read as stale.
	require.NoError(t, model.DB.Where("node_name IN ?", []string{"node-a", "node-b"}).Delete(&model.SystemInstance{}).Error)
	nodeEgressHeartbeatCache.Lock()
	nodeEgressHeartbeatCache.entries = map[string]nodeEgressHeartbeatEntry{}
	nodeEgressHeartbeatCache.Unlock()
	t.Cleanup(func() {
		nodeEgressHeartbeatCache.Lock()
		nodeEgressHeartbeatCache.entries = map[string]nodeEgressHeartbeatEntry{}
		nodeEgressHeartbeatCache.Unlock()
	})

	settings := dto.ChannelSettings{
		BaseURLs:       []string{"https://api.openai.com"},
		EgressNodeMode: dto.EgressNodeModeInclude,
		EgressNodeRefs: []string{"member:" + strconv.Itoa(remoteEndpoint.Id)},
	}
	if settingsMutate != nil {
		settingsMutate(&settings)
	}
	require.NoError(t, settings.NormalizeEgressNodePolicy())
	encodedSettings, err := common.Marshal(settings)
	require.NoError(t, err)
	setting := string(encodedSettings)
	baseURL := "https://api.openai.com"
	fixture.channel = &model.Channel{Type: constant.ChannelTypeOpenAI, Key: "sk-test", Name: "egress-coverage-test",
		Models: "gpt-4o", Group: "default", BaseURL: &baseURL, Setting: &setting}
	require.NoError(t, model.DB.Create(fixture.channel).Error)
	fixture.settings = settings

	now := common.GetTimestamp()
	revisions, err := model.GetLatestSyncRevisions()
	require.NoError(t, err)
	syncInfo := map[string]NodeSyncTopicState{
		model.SyncTopicEgress:   {Revision: revisions[model.SyncTopicEgress], AppliedAt: now},
		model.SyncTopicChannels: {Revision: revisions[model.SyncTopicChannels], AppliedAt: now},
	}
	infoBytes, err := common.Marshal(SystemInstanceInfo{Sync: syncInfo, EgressDigestVersion: NodeEgressDigestVersion, Egress: &SystemInstanceEgressInfo{
		Ready: true, ProtocolVersion: NodeEgressProtocolVersion, Purposes: nodeEgressAdvertisedPurposes(),
	}})
	require.NoError(t, err)
	require.NoError(t, model.DB.Create(&model.SystemInstance{NodeName: "node-a", StartedAt: common.StartTime, LastSeenAt: now, Info: string(infoBytes)}).Error)
	require.NoError(t, model.DB.Create(&model.SystemInstance{NodeName: "node-b", StartedAt: common.StartTime + 1, LastSeenAt: now, Info: string(infoBytes)}).Error)

	nodeSync.mu.Lock()
	previousStates := nodeSync.states
	previousFailed := nodeSync.listFailed
	nodeSync.states = map[string]NodeSyncTopicState{
		model.SyncTopicEgress:   {Revision: revisions[model.SyncTopicEgress], AppliedAt: now},
		model.SyncTopicChannels: {Revision: revisions[model.SyncTopicChannels], AppliedAt: now},
	}
	nodeSync.listFailed = false
	nodeSync.mu.Unlock()
	t.Cleanup(func() {
		nodeSync.mu.Lock()
		nodeSync.states = previousStates
		nodeSync.listFailed = previousFailed
		nodeSync.mu.Unlock()
	})

	// An edge reverse proxy terminates outer HTTPS and forwards plain HTTP to
	// node-b's handler, exactly like a real deployment behind Nginx or Caddy.
	outerProxy := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.TLS = nil
		nodeDomainRelayHandlerForIdentity("node-b", common.StartTime+1).ServeHTTP(w, r)
	}))
	t.Cleanup(outerProxy.Close)
	parsedProxy, err := url.Parse(outerProxy.URL)
	require.NoError(t, err)
	targetOrigin := "https://" + parsedProxy.Host

	domainsJSON, err := common.Marshal(map[string]string{"node-b": targetOrigin})
	require.NoError(t, err)
	require.NoError(t, model.DB.Create(&model.Option{Key: model.ProxyEgressNodeDomainsKey, Value: string(domainsJSON)}).Error)
	require.NoError(t, PublishNodeEgressRuntimeSnapshot(t.Context()))

	previousOuterTLS := nodeDomainOuterTLSConfig
	previousOuterDial := nodeDomainDialContext
	nodeDomainOuterTLSConfig = func(serverName string) *tls.Config {
		config := outerProxy.Client().Transport.(*http.Transport).TLSClientConfig.Clone()
		config.ServerName = serverName
		return config
	}
	nodeDomainDialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, network, parsedProxy.Host)
	}
	t.Cleanup(func() {
		nodeDomainOuterTLSConfig = previousOuterTLS
		nodeDomainDialContext = previousOuterDial
	})

	// Every local direct dial is counted and refused: the shared client and any
	// client built from the default transport share the counting dialer, so a
	// fallback to this node shows up instead of reaching the network.
	fixture.localDirect = new(atomic.Int32)
	countingDial := &http.Transport{Proxy: nil, DialContext: func(context.Context, string, string) (net.Conn, error) {
		fixture.localDirect.Add(1)
		return nil, errChannelEgressLocalDirect
	}}
	previousDefaultTransport := http.DefaultTransport
	previousDirectClient := httpClient
	http.DefaultTransport = countingDial
	httpClient = &http.Client{Transport: countingDial}
	ResetProxyClientCache()
	t.Cleanup(func() {
		httpClient = previousDirectClient
		http.DefaultTransport = previousDefaultTransport
		ResetProxyClientCache()
	})

	// The receiver's own upstream dial. Recording the URL and body here proves
	// node-b received the request and made the only upstream call.
	previousUpstreamClient := nodeEgressUpstreamClientFactory
	nodeEgressUpstreamClientFactory = func(_ dto.ChannelSettings, target *url.URL) *http.Client {
		return &http.Client{Transport: firstByteTestTransport(func(req *http.Request) (*http.Response, error) {
			fixture.upstreamHits.Add(1)
			fixture.upstreamURL.Store(req.Method + " " + target.String())
			body, _ := io.ReadAll(req.Body)
			fixture.upstreamBody.Store(string(body))
			trace, _ := fixture.upstreamTrace.Load().([]string)
			fixture.upstreamTrace.Store(append(trace, req.Method+" "+req.URL.Path))
			reply, _ := fixture.upstreamReply.Load().(string)
			if dynamic, ok := fixture.upstreamReplyFunc.Load().(func(*http.Request) string); ok {
				reply = dynamic(req)
			}
			if reply == "" {
				reply = `{"ok":true}`
			}
			return &http.Response{StatusCode: http.StatusOK, Proto: "HTTP/1.1",
				Header: http.Header{"Content-Type": []string{"application/json"}},
				Body:   io.NopCloser(bytes.NewBufferString(reply))}, nil
		})}
	}
	t.Cleanup(func() { nodeEgressUpstreamClientFactory = previousUpstreamClient })

	// Only node-b is reachable; the local node factory fails loudly so a bug
	// that dials from node-a surfaces as an error instead of a silent hit.
	previousNodeClient := nodeEgressHTTPClientFactory
	nodeEgressHTTPClientFactory = func(node, origin string) (*http.Client, error) {
		if node == "node-b" && origin == targetOrigin {
			return newNodeDomainClient(node, origin)
		}
		return nil, ErrNodeEgressUnavailable
	}
	t.Cleanup(func() { nodeEgressHTTPClientFactory = previousNodeClient })

	var remote model.SystemInstance
	require.NoError(t, model.DB.Where("node_name = ?", "node-b").First(&remote).Error)
	observation := ProbeNodeEgress(t.Context(), &remote, nil)
	require.True(t, observation.Eligible, "the bound node probe must succeed, reason=%q", observation.Reason)

	snapshot := nodeEgressRuntimeSnapshot()
	require.NotNil(t, snapshot)
	fixture.decision, err = resolveNodeEgressPolicyForSnapshot(snapshot, fixture.channel.Id, settings, common.GetTimestamp(), false)
	require.NoError(t, err)
	targets, _ := nodeEgressRelayTargetsForPurposeWithSupport(fixture.decision, "node-a", common.GetTimestamp(), ChannelEgressRelayRequest)
	require.Len(t, targets, 1)
	fixture.target = targets[0]
	return fixture
}

// countingTransport records any dial the local node attempts for a channel
// request. The egress tests require it to stay at zero.
func countingTransport(t *testing.T) (http.RoundTripper, *atomic.Int32) {
	t.Helper()
	hits := new(atomic.Int32)
	return firstByteTestTransport(func(*http.Request) (*http.Response, error) {
		hits.Add(1)
		return nil, io.ErrUnexpectedEOF
	}), hits
}

func channelEgressPurposeURL(purpose ChannelEgressPurpose) (string, string) {
	if purpose == ChannelEgressRelayRequest {
		return http.MethodPost, "https://api.openai.com/v1/chat/completions"
	}
	return http.MethodPost, "https://api.openai.com/v1/models"
}

// disableChannel marks the fixture channel manually disabled and republishes
// both nodes' view, matching an administrator test of a saved disabled channel.
func (fixture *channelEgressTwoInstances) disableChannel(t *testing.T) {
	t.Helper()
	require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", fixture.channel.Id).Update("status", common.ChannelStatusManuallyDisabled).Error)
	require.NoError(t, PublishNodeEgressRuntimeSnapshot(t.Context()))
	markEgressTopicsApplied(t)
	observeEgressTargets(t)
}

// rebaseChannel points the channel at another upstream origin, which is a
// channel-bound site for a purpose like check-in rather than the provider base
// URL. It republishes and re-probes the way a saved edit does.
func (fixture *channelEgressTwoInstances) rebaseChannel(t *testing.T, baseURL string) {
	t.Helper()
	settings := fixture.settings
	settings.BaseURLs = []string{baseURL}
	require.NoError(t, settings.NormalizeEgressNodePolicy())
	encoded, err := common.Marshal(settings)
	require.NoError(t, err)
	setting := string(encoded)
	require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", fixture.channel.Id).Updates(map[string]any{"base_url": baseURL, "setting": setting}).Error)
	fixture.channel.BaseURL = &baseURL
	fixture.channel.Setting = &setting
	fixture.settings = settings
	if common.MemoryCacheEnabled {
		model.CacheUpdateChannel(fixture.channel)
	}
	require.NoError(t, PublishNodeEgressRuntimeSnapshot(t.Context()))
	markEgressTopicsApplied(t)
	observeEgressTargets(t)
	snapshot := nodeEgressRuntimeSnapshot()
	require.NotNil(t, snapshot)
	decision, err := resolveNodeEgressPolicyForSnapshot(snapshot, fixture.channel.Id, settings, common.GetTimestamp(), false)
	require.NoError(t, err)
	fixture.decision = decision
	targets, _ := nodeEgressRelayTargetsForPurposeWithSupport(decision, "node-a", common.GetTimestamp(), ChannelEgressRelayRequest)
	require.Len(t, targets, 1)
	fixture.target = targets[0]
}

// retypeChannel changes the channel's type after the fixture published its
// snapshot, then republishes and re-probes so the decision matches the new row.
// Purposes whose official allowlist depends on the channel type need this.
func (fixture *channelEgressTwoInstances) retypeChannel(t *testing.T, channelType int) {
	t.Helper()
	require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", fixture.channel.Id).Update("type", channelType).Error)
	require.NoError(t, PublishNodeEgressRuntimeSnapshot(t.Context()))
	markEgressTopicsApplied(t)
	observeEgressTargets(t)
	snapshot := nodeEgressRuntimeSnapshot()
	require.NotNil(t, snapshot)
	decision, err := resolveNodeEgressPolicyForSnapshot(snapshot, fixture.channel.Id, fixture.settings, common.GetTimestamp(), false)
	require.NoError(t, err)
	fixture.decision = decision
	targets, _ := nodeEgressRelayTargetsForPurposeWithSupport(decision, "node-a", common.GetTimestamp(), ChannelEgressRelayRequest)
	require.Len(t, targets, 1)
	fixture.target = targets[0]
}

// TestChannelEgressFetchModelsRequestLeavesFromBoundNode drives the real model
// discovery entry point: a management request resolves its client through the
// channel egress policy, so the bound node performs the only upstream dial and
// this node never dials directly.
func TestChannelEgressFetchModelsRequestLeavesFromBoundNode(t *testing.T) {
	fixture := setupChannelEgressTwoInstances(t, nil)
	request, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "https://api.openai.com/v1/models", nil)
	require.NoError(t, err)
	request.Header.Set("Authorization", "Bearer sk-test")
	response, err := DoChannelManagementRequest(ChannelManagementCall{
		Request: request, Settings: fixture.settings, ChannelID: fixture.channel.Id, Purpose: ChannelEgressModelDiscovery,
	})
	require.NoError(t, err)
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	require.NoError(t, err)
	assert.Equal(t, http.StatusOK, response.StatusCode)
	assert.Equal(t, `{"ok":true}`, string(body))
	assert.Equal(t, int32(1), fixture.upstreamHits.Load(), "the bound node must make the only upstream call")
	assert.Equal(t, "GET https://api.openai.com/v1/models", fixture.upstreamURL.Load())
	assert.Zero(t, fixture.localDirect.Load(), "a bound channel must never dial from this node")

	// The counter is wired to the client a fallback would use, so a zero above
	// means "no dial happened", not "nothing was counted".
	direct, directErr := GetHttpClientWithProxySettings("", dto.ChannelSettings{})
	require.NoError(t, directErr)
	_, directErr = direct.Get("https://api.openai.com/v1/models")
	require.ErrorIs(t, directErr, errChannelEgressLocalDirect)
	assert.Equal(t, int32(1), fixture.localDirect.Load(), "the local direct client must be the counting dialer")
}

// TestChannelEgressBalanceRequestLeavesFromBoundNode drives the balance entry
// point the controller uses: the query is read from the bound node and this
// node never dials, including when the balance is read twice.
func TestChannelEgressBalanceRequestLeavesFromBoundNode(t *testing.T) {
	fixture := setupChannelEgressTwoInstances(t, nil)
	for range 2 {
		request, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "https://api.openai.com/v1/dashboard/billing/subscription", nil)
		require.NoError(t, err)
		request.Header.Set("Authorization", "Bearer sk-test")
		response, err := DoChannelManagementRequest(ChannelManagementCall{
			Request: request, Settings: fixture.settings, ChannelID: fixture.channel.Id, Purpose: ChannelEgressBalance,
		})
		require.NoError(t, err)
		_, err = io.Copy(io.Discard, response.Body)
		require.NoError(t, err)
		require.NoError(t, response.Body.Close())
		assert.Equal(t, http.StatusOK, response.StatusCode)
	}
	assert.Equal(t, int32(2), fixture.upstreamHits.Load(), "the bound node must serve every balance read")
	assert.Equal(t, "GET https://api.openai.com/v1/dashboard/billing/subscription", fixture.upstreamURL.Load())
	assert.Zero(t, fixture.localDirect.Load(), "a bound channel must never dial its balance from this node")
}

// TestChannelEgressUpdateCheckLeavesFromBoundNode drives the real Codex release
// lookup entry point: GitHub is an official update-check host, so the bound
// node's fixed allowlist accepts it and this node never dials.
func TestChannelEgressUpdateCheckLeavesFromBoundNode(t *testing.T) {
	fixture := setupChannelEgressTwoInstances(t, func(settings *dto.ChannelSettings) {
		settings.BaseURLs = []string{"https://chatgpt.com"}
	})
	fixture.upstreamReply.Store(`{"name":"rust-v1.2.3","tag_name":"rust-v1.2.3"}`)
	fixture.retypeChannel(t, constant.ChannelTypeCodex)
	cache := &latestCodexClientVersion
	cache.Lock()
	previousVersion, previousExpiry := cache.version, cache.expiresAt
	cache.version, cache.expiresAt = "", time.Time{}
	cache.Unlock()
	t.Cleanup(func() {
		cache.Lock()
		cache.version, cache.expiresAt = previousVersion, previousExpiry
		cache.Unlock()
	})
	version, err := lookupCodexModelClientVersion(t.Context(), fixture.channel.Id, fixture.settings)
	require.NoError(t, err)
	assert.Equal(t, "rust-v1.2.3", version)
	assert.Equal(t, int32(1), fixture.upstreamHits.Load(), "the bound node must make the only update-check call")
	assert.Equal(t, "GET https://api.github.com/repos/openai/codex/releases/latest", fixture.upstreamURL.Load())
	assert.Zero(t, fixture.localDirect.Load(), "a bound channel must never dial the update check from this node")
}

// TestChannelEgressCredentialRefreshLeavesFromBoundNode drives the channel-bound
// credential exchange: the token endpoint is an official host for the channel
// type, so the bound node reaches it and this node never dials.
func TestChannelEgressCredentialRefreshLeavesFromBoundNode(t *testing.T) {
	fixture := setupChannelEgressTwoInstances(t, nil)
	fixture.upstreamReply.Store(`{"access_token":"rotated-access","refresh_token":"rotated-refresh","expires_in":7200}`)
	fixture.retypeChannel(t, constant.ChannelTypeCodex)

	result, err := RefreshCodexOAuthTokenForChannel(t.Context(), fixture.channel.Id, fixture.settings, "source-refresh-token")
	require.NoError(t, err)
	require.NotNil(t, result)
	assert.Equal(t, "rotated-access", result.AccessToken)
	assert.Equal(t, "rotated-refresh", result.RefreshToken)
	assert.Equal(t, int32(1), fixture.upstreamHits.Load(), "the bound node must make the only token exchange")
	assert.Equal(t, "POST https://auth.openai.com/oauth/token", fixture.upstreamURL.Load())
	assert.Contains(t, fixture.upstreamBody.Load(), "grant_type=refresh_token")
	assert.Zero(t, fixture.localDirect.Load(), "a bound channel must never exchange its credential from this node")
}

// TestChannelEgressCheckinLeavesFromBoundNode drives the site adapter's real
// request path, with the production adapter and no injected client. The bound
// node performs the check-in reads and POST; this instance dials nothing.
func TestChannelEgressCheckinLeavesFromBoundNode(t *testing.T) {
	fixture := setupChannelEgressTwoInstances(t, nil)
	// The site reports an eligible period until the claim POST, then confirms it.
	claimed := false
	fixture.upstreamReplyFunc.Store(func(*http.Request) string {
		if claimed {
			return `{"success":true,"data":{"enabled":true,"stats":{"checked_in_today":true}}}`
		}
		return `{"success":true,"data":{"enabled":true,"stats":{"checked_in_today":false}}}`
	})
	fixture.rebaseChannel(t, "https://api.openai.com")
	adapter := &channelCheckinSiteAdapter{
		validateTarget: func(context.Context, ChannelCheckinTarget) error { return nil },
		validateURL:    func(string) error { return nil },
		loadSession: func(context.Context, ChannelCheckinTarget) (channelCheckinSession, error) {
			return channelCheckinSession{AccessToken: "synthetic-checkin-token", UserID: "42"}, nil
		},
		egress: func(context.Context, ChannelCheckinTarget) (*model.Proxy, error) { return nil, nil },
	}
	target := ChannelCheckinTarget{ChannelID: fixture.channel.Id, SiteType: "newapi", AccountID: 27, BindingID: "synthetic-binding", SiteURL: "https://api.openai.com"}

	status, err := adapter.CheckStatus(t.Context(), target)
	require.NoError(t, err)
	assert.True(t, status.Eligible)
	assert.Equal(t, int32(3), fixture.upstreamHits.Load(), "check-in status reads run on the bound node")
	assert.Zero(t, fixture.localDirect.Load())

	claimed = true
	final, err := adapter.SubmitReserved(t.Context(), target, "2026-12-22", status)
	require.NoError(t, err)
	assert.True(t, final.CheckedIn)
	assert.Equal(t, int32(7), fixture.upstreamHits.Load(), "the POST and the confirmation read also run on the bound node")
	trace, _ := fixture.upstreamTrace.Load().([]string)
	assert.Contains(t, trace, "GET /api/user/checkin")
	assert.Contains(t, trace, "POST /api/user/checkin")
	assert.Zero(t, fixture.localDirect.Load(), "a bound channel must never check in from this node")
}

// TestChannelEgressMidjourneyRequestLeavesFromBoundNode drives the real
// Midjourney request helper: the task lookup goes through the channel egress
// entry point, so the bound node performs the only upstream call.
func TestChannelEgressMidjourneyRequestLeavesFromBoundNode(t *testing.T) {
	fixture := setupChannelEgressTwoInstances(t, nil)
	fixture.upstreamReply.Store(`{"code":1,"description":"ok","result":"task-1"}`)
	fixture.retypeChannel(t, constant.ChannelTypeMidjourney)
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodGet, "/mj/task/task-1/fetch", nil)
	common.SetContextKey(c, constant.ContextKeyChannelSetting, fixture.settings)
	common.SetContextKey(c, constant.ContextKeyChannelKey, "mj-test-secret")
	c.Set("channel_id", fixture.channel.Id)

	response, body, err := DoMidjourneyHttpRequest(c, 10*time.Second, "https://api.openai.com/mj/task/task-1/fetch", false)
	require.NoError(t, err)
	require.NotNil(t, response)
	assert.Equal(t, http.StatusOK, response.StatusCode)
	assert.Equal(t, 1, response.Response.Code)
	assert.Contains(t, string(body), "task-1")
	assert.Equal(t, int32(1), fixture.upstreamHits.Load(), "the bound node must make the only Midjourney call")
	assert.Equal(t, "GET https://api.openai.com/mj/task/task-1/fetch", fixture.upstreamURL.Load())
	assert.Zero(t, fixture.localDirect.Load(), "a bound channel must never call Midjourney from this node")
}

// TestChannelEgressPluginFetchLeavesFromBoundNode drives the real channel
// plugin fetcher: the plugin's request reaches only the bound node, and the
// plugin's allowed-host rule still applies at the receiver.
func TestChannelEgressPluginFetchLeavesFromBoundNode(t *testing.T) {
	fixture := setupChannelEgressTwoInstances(t, nil)
	plugin := &jsplugin.LoadedPlugin{Meta: jsplugin.Meta{Key: "egress-fetch", AllowedHosts: []string{"api.openai.com"}}}
	fetcher := PluginFetcher(plugin, fixture.channel.Id, "https://api.openai.com", &fixture.settings)
	result, err := fetcher(t.Context(), jsplugin.FetchRequest{
		Method: http.MethodGet, URL: "https://api.openai.com/v1/chat/completions", Headers: map[string]string{"Accept": "application/json"},
	})
	require.NoError(t, err)
	assert.Equal(t, http.StatusOK, result.Status)
	assert.Equal(t, `{"ok":true}`, string(result.Body))
	assert.Equal(t, int32(1), fixture.upstreamHits.Load())
	assert.Equal(t, "GET https://api.openai.com/v1/chat/completions", fixture.upstreamURL.Load())
	assert.Zero(t, fixture.localDirect.Load(), "a plugin fetch on a bound channel must never dial locally")

	_, err = fetcher(t.Context(), jsplugin.FetchRequest{Method: http.MethodGet, URL: "https://attacker.example/v1/chat/completions"})
	require.Error(t, err, "the plugin host rule must still refuse an unapproved host")
	assert.Equal(t, int32(1), fixture.upstreamHits.Load())
}

// TestChannelEgressHTTPVersionMatrix covers the HTTP wire matrix against a
// target that predates the scoped digest. A non-relay purpose cannot be named
// to such a target and is refused instead of falling back; a relay request of a
// reviewed channel shape keeps the legacy shape and is still served.
func TestChannelEgressHTTPVersionMatrix(t *testing.T) {
	fixture := setupChannelEgressTwoInstances(t, nil)
	// The bound node runs a build that predates the scoped digest.
	require.NoError(t, model.DB.Model(&model.SystemInstance{}).Where("node_name = ?", "node-b").
		Update("info", string(egressHotfixPeerInfo(t, 0))).Error)
	nodeEgressHeartbeatCache.Lock()
	nodeEgressHeartbeatCache.entries = map[string]nodeEgressHeartbeatEntry{}
	nodeEgressHeartbeatCache.Unlock()
	observeEgressTargets(t)

	legacyPeer := func() *model.SystemInstance {
		var instance model.SystemInstance
		require.NoError(t, model.DB.Where("node_name = ?", "node-b").First(&instance).Error)
		return &instance
	}
	assert.Equal(t, 0, nodeEgressPeerDigestVersion(legacyPeer()), "the fixture target must read as a legacy peer")

	roundTrip := func(purpose ChannelEgressPurpose) error {
		transport, err := ChannelEgressTransport(t.Context(), ChannelEgressRequest{
			ChannelID: fixture.channel.Id, Settings: fixture.settings, Purpose: purpose,
		}, firstByteTestTransport(func(*http.Request) (*http.Response, error) { return nil, io.ErrUnexpectedEOF }))
		require.NoError(t, err)
		method, rawURL := channelEgressPurposeURL(purpose)
		request, err := http.NewRequestWithContext(t.Context(), method, rawURL, strings.NewReader(`{"model":"gpt-4o"}`))
		require.NoError(t, err)
		request.GetBody = func() (io.ReadCloser, error) { return io.NopCloser(strings.NewReader(`{"model":"gpt-4o"}`)), nil }
		response, err := transport.RoundTrip(request)
		if err != nil {
			return err
		}
		_, err = io.Copy(io.Discard, response.Body)
		require.NoError(t, err)
		return response.Body.Close()
	}

	// A purpose the target cannot decode fails closed with the version reason.
	err := roundTrip(ChannelEgressModelDiscovery)
	require.Error(t, err)
	assert.Equal(t, channelEgressReasonTargetTooOld, nodeEgressReasonOf(err))
	assert.Equal(t, channelEgressReasonTargetTooOldNote, err.Error())
	assert.Zero(t, fixture.upstreamHits.Load(), "an older target must not receive a purpose it cannot decode")
	assert.Zero(t, fixture.localDirect.Load(), "an older target must never turn into a local dial")

	// The reviewed relay shape stays on the legacy wire and is still served.
	require.NoError(t, roundTrip(ChannelEgressRelayRequest))
	assert.Equal(t, int32(1), fixture.upstreamHits.Load())
	assert.Zero(t, fixture.localDirect.Load())
}

// TestChannelEgressDisabledChannelDiagnosticLeavesFromBoundNode drives the
// real relay entry point used by an administrator channel test. A disabled
// channel is refused for ordinary traffic, but the marked diagnostic reaches
// only the bound node and never dials from this instance.
func TestChannelEgressDisabledChannelDiagnosticLeavesFromBoundNode(t *testing.T) {
	fixture := setupChannelEgressTwoInstances(t, nil)
	fixture.disableChannel(t)

	body := `{"model":"gpt-4o"}`
	roundTrip := func(allowDisabled bool) error {
		transport, err := ChannelEgressTransport(t.Context(), ChannelEgressRequest{
			ChannelID: fixture.channel.Id, Settings: fixture.settings, Purpose: ChannelEgressRelayRequest, AllowDisabled: allowDisabled,
		}, firstByteTestTransport(func(*http.Request) (*http.Response, error) { return nil, io.ErrUnexpectedEOF }))
		if err != nil {
			return err
		}
		request, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "https://api.openai.com/v1/chat/completions", strings.NewReader(body))
		require.NoError(t, err)
		request.GetBody = func() (io.ReadCloser, error) { return io.NopCloser(strings.NewReader(body)), nil }
		response, err := transport.RoundTrip(request)
		if err != nil {
			return err
		}
		_, err = io.Copy(io.Discard, response.Body)
		require.NoError(t, err)
		require.NoError(t, response.Body.Close())
		return nil
	}

	require.Error(t, roundTrip(false), "ordinary traffic must not use a disabled channel")
	assert.Zero(t, fixture.upstreamHits.Load())
	assert.Zero(t, fixture.localDirect.Load())

	require.NoError(t, roundTrip(true), "an administrator diagnostic must use the bound node")
	assert.Equal(t, int32(1), fixture.upstreamHits.Load())
	assert.Zero(t, fixture.localDirect.Load(), "a disabled channel test must never dial locally")
}

// TestChannelEgressSendsEveryPurposeThroughBoundNode is the acceptance test: for
// each channel purpose the request leaves from the bound node, the receiving
// node validates and forwards it once, and the local node dials nothing.
func TestChannelEgressSendsEveryPurposeThroughBoundNode(t *testing.T) {
	fixture := setupChannelEgressTwoInstances(t, nil)
	for _, purpose := range channelEgressPurposes {
		if purpose == ChannelEgressWebSocket {
			continue // The WebSocket lifecycle tests cover this purpose.
		}
		t.Run(string(purpose), func(t *testing.T) {
			next, localHits := countingTransport(t)
			transport, err := ChannelEgressTransport(t.Context(), ChannelEgressRequest{
				ChannelID: fixture.channel.Id, Settings: fixture.settings, Purpose: purpose,
			}, next)
			require.NoError(t, err)
			method, rawURL := channelEgressPurposeURL(purpose)
			before := fixture.upstreamHits.Load()
			body := `{"model":"gpt-4o"}`
			request, err := http.NewRequestWithContext(t.Context(), method, rawURL, strings.NewReader(body))
			require.NoError(t, err)
			request.GetBody = func() (io.ReadCloser, error) { return io.NopCloser(strings.NewReader(body)), nil }
			request.Header.Set("Authorization", "Bearer sk-test")
			response, err := transport.RoundTrip(request)
			require.NoError(t, err)
			defer response.Body.Close()
			assert.Equal(t, http.StatusOK, response.StatusCode)
			payload, err := io.ReadAll(response.Body)
			require.NoError(t, err)
			assert.Equal(t, `{"ok":true}`, string(payload))
			assert.Equal(t, int32(1), fixture.upstreamHits.Load()-before, "the bound node must forward the request exactly once")
			assert.Equal(t, method+" "+rawURL, fixture.upstreamURL.Load())
			assert.Zero(t, localHits.Load(), "the local node must never dial a bound channel directly")
		})
	}
}

// TestChannelEgressBoundNodeOfflineFailsWithoutDirectDial proves an unavailable
// node reports the reason and never silently leaves from the local instance.
func TestChannelEgressBoundNodeOfflineFailsWithoutDirectDial(t *testing.T) {
	fixture := setupChannelEgressTwoInstances(t, nil)
	nodeEgressProbes.Lock()
	previous := nodeEgressProbes.observations
	nodeEgressProbes.observations = make(map[nodeEgressProbeKey]NodeEgressProbeObservation)
	nodeEgressProbes.Unlock()
	t.Cleanup(func() {
		nodeEgressProbes.Lock()
		nodeEgressProbes.observations = previous
		nodeEgressProbes.Unlock()
	})

	next, localHits := countingTransport(t)
	transport, err := ChannelEgressTransport(t.Context(), ChannelEgressRequest{
		ChannelID: fixture.channel.Id, Settings: fixture.settings, Purpose: ChannelEgressModelDiscovery,
	}, next)
	require.NoError(t, err)
	request, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "https://api.openai.com/v1/models", nil)
	require.NoError(t, err)
	_, err = transport.RoundTrip(request)
	require.Error(t, err)
	assert.Contains(t, nodeEgressReasonOf(err), channelEgressReasonNodeOffline)
	assert.Zero(t, localHits.Load(), "a bound node outage must never fall back to the local instance")
	assert.Zero(t, fixture.upstreamHits.Load())

	_, err = ChannelEgressClient(t.Context(), ChannelEgressRequest{ChannelID: 0, Settings: fixture.settings, Purpose: ChannelEgressModelDiscovery})
	require.Error(t, err)
	assert.Contains(t, err.Error(), channelEgressReasonDraftChannel, "an unsaved bound channel must be refused, not dialed locally")
}

// TestChannelEgressRefusesHostOutsidePurposeAllowlist proves the receiver's own
// snapshot, not the sender's URL, decides what a bound node will reach.
func TestChannelEgressRefusesHostOutsidePurposeAllowlist(t *testing.T) {
	fixture := setupChannelEgressTwoInstances(t, nil)
	decision := fixture.decision
	for _, tc := range []struct {
		name    string
		purpose ChannelEgressPurpose
		method  string
		raw     string
		host    string
		allowed bool
	}{
		{name: "channel host", purpose: ChannelEgressModelDiscovery, method: http.MethodGet, raw: "https://api.openai.com/v1/models", allowed: true},
		{name: "unknown host", purpose: ChannelEgressModelDiscovery, method: http.MethodGet, raw: "https://attacker.example/v1/models"},
		{name: "path traversal", purpose: ChannelEgressModelDiscovery, method: http.MethodGet, raw: "https://api.openai.com/v1/../models"},
		{name: "userinfo", purpose: ChannelEgressModelDiscovery, method: http.MethodGet, raw: "https://user@api.openai.com/v1/models"},
		{name: "plaintext", purpose: ChannelEgressModelDiscovery, method: http.MethodGet, raw: "http://api.openai.com/v1/models"},
		{name: "websocket escaped as http", purpose: ChannelEgressModelDiscovery, method: http.MethodGet, raw: "wss://api.openai.com/v1/models"},
		{name: "host header mismatch", purpose: ChannelEgressModelDiscovery, method: http.MethodGet, raw: "https://api.openai.com/v1/models", host: "attacker.example"},
		{name: "method outside purpose", purpose: ChannelEgressCredential, method: http.MethodGet, raw: "https://api.openai.com/v1/models"},
		{name: "official host for wrong channel type", purpose: ChannelEgressCredential, method: http.MethodPost, raw: "https://aip.baidubce.com/token"},
		{name: "websocket purpose", purpose: ChannelEgressWebSocket, method: http.MethodGet, raw: "wss://api.openai.com/v1/realtime", allowed: true},
		{name: "relay path", purpose: ChannelEgressRelayRequest, method: http.MethodPost, raw: "https://api.openai.com/v1/chat/completions", allowed: true},
		{name: "relay unsupported path", purpose: ChannelEgressRelayRequest, method: http.MethodPost, raw: "https://api.openai.com/v1/unknown"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.allowed, ChannelEgressAllowedDestination(decision, tc.purpose, tc.method, tc.raw, tc.host))
		})
	}
	assert.False(t, ChannelEgressAllowedDestination(nil, ChannelEgressModelDiscovery, http.MethodGet, "https://api.openai.com/v1/models", ""))
	assert.False(t, ChannelEgressAllowedDestination(decision, "", http.MethodGet, "https://api.openai.com/v1/models", ""))
	assert.False(t, ChannelEgressAllowedDestination(decision, ChannelEgressPurpose("invented"), http.MethodGet, "https://api.openai.com/v1/models", ""))
}

// TestChannelEgressRefusesOlderTargetNode proves a node that does not advertise
// the purpose is refused with an explicit reason instead of receiving a control
// its older protocol cannot decode.
func TestChannelEgressRefusesOlderTargetNode(t *testing.T) {
	for _, tc := range []struct {
		name       string
		info       *SystemInstanceEgressInfo
		relay      bool
		discovery  bool
		websocket  bool
		credential bool
	}{
		{name: "nil egress", info: nil, relay: false, discovery: false, websocket: false, credential: false},
		{name: "ready without protocol", info: &SystemInstanceEgressInfo{Ready: true, Purposes: nodeEgressAdvertisedPurposes()}, relay: false, discovery: false, websocket: false, credential: false},
		{name: "ready without purposes", info: &SystemInstanceEgressInfo{Ready: true, ProtocolVersion: NodeEgressProtocolVersion}, relay: true, discovery: false, websocket: false, credential: false},
		{name: "older protocol", info: &SystemInstanceEgressInfo{Ready: true, ProtocolVersion: NodeEgressProtocolVersion - 1, Purposes: nodeEgressAdvertisedPurposes()}, relay: false, discovery: false, websocket: false, credential: false},
		{name: "current protocol", info: &SystemInstanceEgressInfo{Ready: true, ProtocolVersion: NodeEgressProtocolVersion, Purposes: nodeEgressAdvertisedPurposes()}, relay: true, discovery: true, websocket: true, credential: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.relay, channelEgressPurposeAdvertised(tc.info, ChannelEgressRelayRequest))
			assert.Equal(t, tc.discovery, channelEgressPurposeAdvertised(tc.info, ChannelEgressModelDiscovery))
			assert.Equal(t, tc.websocket, channelEgressPurposeAdvertised(tc.info, ChannelEgressWebSocket))
			assert.Equal(t, tc.credential, channelEgressPurposeAdvertised(tc.info, ChannelEgressCredential))
		})
	}
}

// channelEgressBridgeServer pins the bound node's upstream WebSocket dial to
// a local echo server and returns a hook that closes it with one close code.
// The bridge itself is reached through the real domain tunnel and
// NodeEgressHTTPHandler, never a substituted dial.
func channelEgressBridgeServer(t *testing.T) func(code int) {
	t.Helper()
	upstreamConns := sync.Map{}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := (&websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}).Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		upstreamConns.Store(conn, conn)
		defer upstreamConns.Delete(conn)
		for {
			messageType, payload, err := conn.ReadMessage()
			if err != nil {
				return
			}
			if err := conn.WriteMessage(messageType, payload); err != nil {
				return
			}
		}
	}))
	t.Cleanup(upstream.Close)
	previousUpstream := nodeEgressUpstreamWSDial
	nodeEgressUpstreamWSDial = func(_ websocket.Dialer, _ string, header http.Header) (*websocket.Conn, error) {
		dialer := websocket.Dialer{Proxy: nil, HandshakeTimeout: nodeEgressWSHandshake}
		conn, resp, err := dialer.Dial("ws"+strings.TrimPrefix(upstream.URL, "http"), header)
		if resp != nil {
			_ = resp.Body.Close()
		}
		return conn, err
	}
	t.Cleanup(func() {
		nodeEgressUpstreamWSDial = previousUpstream
	})
	return func(code int) {
		upstreamConns.Range(func(_, value any) bool {
			if conn, ok := value.(*websocket.Conn); ok {
				_ = conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(code, "done"), time.Now().Add(time.Second))
			}
			return true
		})
	}
}

// TestChannelEgressWebSocketBidirectional proves a channel-bound WebSocket is
// dialed by the bound node and carries frames in both directions.
func TestChannelEgressWebSocketBidirectional(t *testing.T) {
	fixture := setupChannelEgressTwoInstances(t, nil)
	channelEgressBridgeServer(t)

	conn, err := DialChannelEgressWebSocket(ChannelEgressRequest{
		ChannelID: fixture.channel.Id, Settings: fixture.settings, Purpose: ChannelEgressWebSocket,
	}, "wss://api.openai.com/v1/realtime", http.Header{"Authorization": []string{"Bearer sk-test"}})
	require.NoError(t, err)
	defer conn.Close()
	require.NoError(t, conn.WriteMessage(websocket.TextMessage, []byte("hello-upstream")))
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	_, message, err := conn.ReadMessage()
	require.NoError(t, err)
	assert.Equal(t, "hello-upstream", string(message), "the bound node must carry the client frame upstream and back")
}

// TestChannelEgressWebSocketClosesWithEitherSide proves the bridge releases both
// connections and its goroutines when the client or the upstream closes first.
func TestChannelEgressWebSocketClosesWithEitherSide(t *testing.T) {
	fixture := setupChannelEgressTwoInstances(t, nil)
	before := runtime.NumGoroutine()
	for _, tc := range []struct {
		name        string
		closeClient bool
	}{
		{name: "client closes", closeClient: true},
		{name: "upstream closes"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			closeUpstream := channelEgressBridgeServer(t)
			conn, err := DialChannelEgressWebSocket(ChannelEgressRequest{
				ChannelID: fixture.channel.Id, Settings: fixture.settings, Purpose: ChannelEgressWebSocket,
			}, "wss://api.openai.com/v1/realtime", http.Header{})
			require.NoError(t, err)
			require.NoError(t, conn.WriteMessage(websocket.TextMessage, []byte("ping")))
			_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
			_, _, err = conn.ReadMessage()
			require.NoError(t, err)

			if tc.closeClient {
				require.NoError(t, conn.WriteMessage(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, "")))
				_ = conn.Close()
			} else {
				closeUpstream(4001)
				_, _, err = conn.ReadMessage()
				assert.True(t, websocket.IsCloseError(err, 4001), "the upstream close code must reach the caller, got %v", err)
			}
			_ = conn.Close()
		})
	}
	assert.Eventually(t, func() bool { return runtime.NumGoroutine() <= before+6 }, 10*time.Second, 100*time.Millisecond,
		"a closed bridge must not leave goroutines behind")
}

// TestChannelEgressWebSocketVersionMatrix proves the bridge's version contract:
// a control shaped like the pre-scoped-digest sender is refused, while the
// current sender is accepted and really carries frames. A sender that predates
// the bridge has no bridge endpoint at all, so there is no older accepted form.
func TestChannelEgressWebSocketVersionMatrix(t *testing.T) {
	fixture := setupChannelEgressTwoInstances(t, nil)
	channelEgressBridgeServer(t)
	bridgeWS := "wss://" + strings.TrimPrefix(fixture.target.origin, "https://") + NodeEgressWSInternalPath

	buildControl := func(digestVersion int) []byte {
		now := common.GetTimestamp()
		control := nodeEgressWSRequest{Version: NodeEgressProtocolVersion, Action: "relay-ws", Purpose: string(ChannelEgressWebSocket),
			Source: "node-a", SourceStartedAt: common.StartTime, Target: "node-b", StartedAt: common.StartTime + 1,
			Origin: fixture.target.origin, Timestamp: now, Nonce: rand.Text(), Hop: 1,
			ChannelID: fixture.channel.Id, Revision: fixture.decision.revision, ChannelRevision: fixture.decision.channelRevision,
			PolicyDigestVersion: digestVersion, PolicyDigest: fixture.decision.digest, URL: "wss://api.openai.com/v1/realtime"}
		control.MAC = control.signatureWithMode(true)
		encoded, err := common.Marshal(control)
		require.NoError(t, err)
		return encoded
	}
	dial := func(encoded []byte) (*websocket.Conn, error) {
		client, clientErr := newNodeDomainClient("node-a", fixture.target.origin)
		if clientErr != nil {
			return nil, clientErr
		}
		transport := client.Transport.(*http.Transport)
		dialer := websocket.Dialer{Proxy: nil, HandshakeTimeout: nodeEgressWSHandshake,
			NetDialContext: transport.DialTLSContext, TLSClientConfig: nil}
		conn, response, err := dialer.Dial("ws"+strings.TrimPrefix(bridgeWS, "wss"),
			http.Header{nodeEgressWSControlHeader: []string{base64.RawURLEncoding.EncodeToString(encoded)}})
		if response != nil && response.Body != nil {
			_ = response.Body.Close()
		}
		if err != nil {
			if conn != nil {
				_ = conn.Close()
			}
			return nil, err
		}
		return conn, nil
	}

	// The pre-scoped-digest shape of the bridge control is refused outright.
	_, err := dial(buildControl(0))
	require.Error(t, err, "a bridge control without the scoped digest version must be refused")
	assert.Zero(t, fixture.upstreamHits.Load(), "a refused control never reaches an upstream")

	// The current sender is accepted and the bridge really carries frames.
	conn, err := DialChannelEgressWebSocket(ChannelEgressRequest{
		ChannelID: fixture.channel.Id, Settings: fixture.settings, Purpose: ChannelEgressWebSocket,
	}, "wss://api.openai.com/v1/realtime", http.Header{})
	require.NoError(t, err)
	defer conn.Close()
	require.NoError(t, conn.WriteMessage(websocket.TextMessage, []byte("matrix-ok")))
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	_, message, err := conn.ReadMessage()
	require.NoError(t, err)
	assert.Equal(t, "matrix-ok", string(message))
}

// TestChannelEgressWebSocketRejectsReplaySecondHopAndUnknownOrigin proves the
// bridge keeps single-hop, replay and origin protection for WebSockets.
func TestChannelEgressWebSocketRejectsReplaySecondHopAndUnknownOrigin(t *testing.T) {
	fixture := setupChannelEgressTwoInstances(t, nil)
	channelEgressBridgeServer(t)
	bridgeWS := "wss://" + strings.TrimPrefix(fixture.target.origin, "https://") + NodeEgressWSInternalPath

	buildControl := func(mutate func(*nodeEgressWSRequest)) []byte {
		now := common.GetTimestamp()
		control := nodeEgressWSRequest{Version: NodeEgressProtocolVersion, Action: "relay-ws", Purpose: string(ChannelEgressWebSocket),
			Source: "node-a", SourceStartedAt: common.StartTime, Target: "node-b", StartedAt: common.StartTime + 1,
			Origin: fixture.target.origin, Timestamp: now, Nonce: "nonce-" + strconv.FormatInt(now, 10) + "-0123456789", Hop: 1,
			ChannelID: fixture.channel.Id, Revision: fixture.decision.revision, ChannelRevision: fixture.decision.channelRevision,
			PolicyDigest: fixture.decision.digest, URL: "wss://api.openai.com/v1/realtime"}
		if mutate != nil {
			mutate(&control)
		}
		control.MAC = control.signatureWithMode(true)
		encoded, err := common.Marshal(control)
		require.NoError(t, err)
		return encoded
	}
	dial := func(encoded []byte) error {
		client, clientErr := newNodeDomainClient("node-a", fixture.target.origin)
		if clientErr != nil {
			return clientErr
		}
		transport := client.Transport.(*http.Transport)
		dialer := websocket.Dialer{Proxy: nil, HandshakeTimeout: nodeEgressWSHandshake,
			NetDialContext: transport.DialTLSContext, TLSClientConfig: nil}
		conn, response, err := dialer.Dial("ws"+strings.TrimPrefix(bridgeWS, "wss"),
			http.Header{nodeEgressWSControlHeader: []string{base64.RawURLEncoding.EncodeToString(encoded)}})
		if response != nil && response.Body != nil {
			_ = response.Body.Close()
		}
		if conn != nil {
			_ = conn.Close()
		}
		return err
	}

	// A second hop is refused before any upstream dial.
	assert.Error(t, dial(buildControl(func(control *nodeEgressWSRequest) { control.Hop = 2 })))
	// The receiver's own domain is the only accepted origin.
	assert.Error(t, dial(buildControl(func(control *nodeEgressWSRequest) { control.Origin = "https://attacker.example" })))
	// An already claimed nonce is refused.
	replayed := buildControl(nil)
	var control nodeEgressWSRequest
	require.NoError(t, common.Unmarshal(replayed, &control))
	digest := sha256.Sum256([]byte(control.Source + "\x00" + control.Nonce))
	require.NoError(t, common.RDB.Set(t.Context(), "node-egress:nonce:relay-ws:"+hex.EncodeToString(digest[:]), "1", time.Minute).Err())
	assert.Error(t, dial(replayed))
}

// TestChannelEgressProxyBranchLeavesDomainResolutionToProxy proves the receiver
// does not resolve a channel host locally when a channel proxy is configured:
// fake-ip DNS and unresolvable names are the proxy's business, while local IP
// literals and localhost are still refused.
func TestChannelEgressProxyBranchLeavesDomainResolutionToProxy(t *testing.T) {
	for _, tc := range []struct {
		host    string
		allowed bool
	}{
		{host: "proxy-resolved.example", allowed: true},
		{host: "198.18.0.10", allowed: true},
		{host: "10.0.0.5"},
		{host: "127.0.0.1"},
		{host: "169.254.169.254"},
		{host: "localhost"},
		{host: "api.localhost"},
	} {
		t.Run(tc.host, func(t *testing.T) {
			target, err := url.Parse("https://" + tc.host + "/v1/models")
			require.NoError(t, err)
			assert.Equal(t, tc.allowed, nodeEgressProxyDestinationAllowed(target))
		})
	}
}

// TestChannelEgressSameHostPathsOutsideBase proves a channel's own host remains
// allowed outside the base URL path prefix: billing, model lists, wham usage
// and tests share that host. Media uploads on the other hand stay under base.
func TestChannelEgressSameHostPathsOutsideBase(t *testing.T) {
	s := dto.ChannelSettings{BaseURLs: []string{"https://api.openai.com/v1"}}
	encoded, err := common.Marshal(s)
	require.NoError(t, err)
	setting := string(encoded)
	baseURL := "https://api.openai.com/v1"
	channel := &model.Channel{Type: constant.ChannelTypeOpenAI, BaseURL: &baseURL, Setting: &setting}
	decision := &nodeEgressDecision{channel: channel, settings: s}
	for _, tc := range []struct {
		name    string
		purpose ChannelEgressPurpose
		method  string
		raw     string
		allowed bool
	}{
		{name: "balance outside base", purpose: ChannelEgressBalance, method: http.MethodGet, raw: "https://api.openai.com/dashboard/billing/credit_grants", allowed: true},
		{name: "model list", purpose: ChannelEgressModelDiscovery, method: http.MethodGet, raw: "https://api.openai.com/v1/models", allowed: true},
		{name: "codex wham usage", purpose: ChannelEgressUsage, method: http.MethodGet, raw: "https://api.openai.com/backend-api/wham/usage", allowed: true},
		{name: "diagnostic test", purpose: ChannelEgressDiagnostic, method: http.MethodPost, raw: "https://api.openai.com/v1/chat/completions", allowed: true},
		{name: "media upload under base", purpose: ChannelEgressMedia, method: http.MethodPost, raw: "https://api.openai.com/v1/files", allowed: true},
		{name: "media outside base", purpose: ChannelEgressMedia, method: http.MethodGet, raw: "https://api.openai.com/dashboard/billing/credit_grants"},
		{name: "path traversal still refused", purpose: ChannelEgressBalance, method: http.MethodGet, raw: "https://api.openai.com/dashboard/../admin"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.allowed, ChannelEgressAllowedDestination(decision, tc.purpose, tc.method, tc.raw, ""))
		})
	}
}

// TestChannelEgressTaskPluginAllowedHosts proves a bound task plugin channel
// may reach the hosts its plugin declares in allowedHosts. The receiver reads
// the plugin from its own registry (its own database) and never from the
// request; undeclared hosts, private addresses, plaintext and non-https forms
// stay refused.
func TestChannelEgressTaskPluginAllowedHosts(t *testing.T) {
	const pluginKey = "egress-allowed-hosts-test"
	source := `export const meta = {apiVersion: 1, key: "` + pluginKey + `", name: "Egress allowed hosts", version: "1.0.0", author: {name: "Test"},
  models: ["provider-model"], allowedHosts: ["vidgen.example", "cdn.example:8443"],
  relay: [{incoming_path: "/v1/chat/completions", upstream_path: "/v1/chat/completions"}]};`
	plugin, err := jsplugin.DefaultRegistry.Register(source, jsplugin.Options{})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, jsplugin.DefaultRegistry.Unregister(plugin.Meta.Key)) })
	require.Equal(t, []string{"vidgen.example", "cdn.example:8443"}, plugin.Meta.AllowedHosts)

	baseURL := "https://api.openai.com"
	makeDecision := func(taskPluginKey string) *nodeEgressDecision {
		settings := dto.ChannelSettings{BaseURLs: []string{baseURL}, TaskPluginKey: taskPluginKey}
		encoded, marshalErr := common.Marshal(settings)
		require.NoError(t, marshalErr)
		text := string(encoded)
		return &nodeEgressDecision{
			channel:  &model.Channel{Id: 7001, Type: constant.ChannelTypeTaskPlugin, BaseURL: &baseURL, Setting: &text},
			settings: settings,
		}
	}
	decision := makeDecision(pluginKey)
	otherPlugin := makeDecision("not-the-declared-plugin")
	plainChannel := makeDecision("")

	for _, tc := range []struct {
		name     string
		decision *nodeEgressDecision
		method   string
		raw      string
		allowed  bool
	}{
		{name: "declared allowed host", decision: decision, method: http.MethodGet, raw: "https://vidgen.example/v1/status", allowed: true},
		{name: "declared allowed host with port", decision: decision, method: http.MethodPost, raw: "https://cdn.example:8443/upload", allowed: true},
		{name: "channel base host", decision: decision, method: http.MethodPost, raw: "https://api.openai.com/v1/chat/completions", allowed: true},
		{name: "undeclared host", decision: decision, method: http.MethodGet, raw: "https://attacker.example/v1/status"},
		{name: "declared host on another port", decision: decision, method: http.MethodGet, raw: "https://cdn.example:9443/upload"},
		{name: "declared host plaintext", decision: decision, method: http.MethodGet, raw: "http://vidgen.example/v1/status"},
		{name: "declared host ws scheme", decision: decision, method: http.MethodGet, raw: "wss://vidgen.example/v1/status"},
		{name: "private address never allowed", decision: decision, method: http.MethodGet, raw: "https://10.0.0.5/v1/status"},
		{name: "loopback never allowed", decision: decision, method: http.MethodGet, raw: "https://127.0.0.1/v1/status"},
		{name: "metadata address never allowed", decision: decision, method: http.MethodGet, raw: "https://169.254.169.254/latest/meta-data"},
		{name: "localhost never allowed", decision: decision, method: http.MethodGet, raw: "https://localhost/v1/status"},
		{name: "host belongs to another plugin only", decision: otherPlugin, method: http.MethodGet, raw: "https://vidgen.example/v1/status"},
		{name: "no plugin binding", decision: plainChannel, method: http.MethodGet, raw: "https://vidgen.example/v1/status"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.allowed, ChannelEgressAllowedDestination(tc.decision, ChannelEgressRelayRequest, tc.method, tc.raw, ""))
		})
	}
}
