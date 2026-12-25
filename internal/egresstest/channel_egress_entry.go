package egresstest

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service"
	"github.com/alicebob/miniredis/v2"
	"github.com/glebarez/sqlite"
	"github.com/go-redis/redis/v8"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// EntryFixture runs the real two-instance channel egress topology in one
// process for tests outside package service. Node-a owns the saved bound
// channel, node-b is the bound egress node reached through the domain tunnel,
// node-b's own upstream client is injected so it counts and answers the only
// upstream call, and every direct dial from node-a is counted and refused.
type EntryFixture struct {
	T            *testing.T
	Channel      *model.Channel
	Settings     dto.ChannelSettings
	UpstreamHits atomic.Int32
	UpstreamURL  atomic.Value
	UpstreamBody atomic.Value
	LocalDirect  atomic.Int32
	Reply        atomic.Value
	ReplyFunc    atomic.Value
	previous     []func()
	outerOrigin  string
}

// EntryOptions configures the bound channel of an EntryFixture. BaseURL and
// Settings().BaseURLs must name the same origin: the receiver revalidates the
// destination against the channel's own declared hosts.
type EntryOptions struct {
	ChannelType int
	BaseURL     string
	Key         string
	Models      string
	Status      int
	ChannelName string
	// MultiKey stores two newline-separated keys, so per-key entries have a key
	// index to select.
	MultiKey bool
	// NoBaseURL keeps the channel's base URL empty so an adaptor that builds
	// its own default host is exercised.
	NoBaseURL bool
	Settings  func(*dto.ChannelSettings)
	// PluginKey binds a task plugin channel to this plugin, with Key holding
	// its credential line instead of a static key.
	PluginKey string
	// KeepDatabase runs the entry on the database the test already isolated,
	// including the MySQL and PostgreSQL ones used in CI.
	KeepDatabase bool
}

// SetupChannel creates one saved channel bound to this fixture's healthy
// node-b. It is for entries that need a different channel shape than the
// default OpenAI fixture, such as a plugin credential channel.
func (fixture *EntryFixture) SetupChannel(t *testing.T, options EntryOptions) {
	t.Helper()
	require.NoError(t, model.DB.AutoMigrate(&model.Channel{}, &model.EgressEndpoint{}, &model.EgressGroup{}, &model.EgressGroupMember{}, &model.SystemTask{}, &model.SystemTaskLock{}))
	remoteEndpoint, _, err := model.RegisterEgressEndpoint(t.Context(), model.EgressEndpointKindClusterNode, "node-b")
	require.NoError(t, err)

	baseURL := options.BaseURL
	if baseURL == "" && !options.NoBaseURL {
		baseURL = "https://api.openai.com"
	}
	settings := dto.ChannelSettings{
		BaseURLs:       []string{baseURL},
		EgressNodeMode: dto.EgressNodeModeInclude,
		EgressNodeRefs: []string{"member:" + strconv.Itoa(remoteEndpoint.Id)},
	}
	if options.NoBaseURL {
		settings.BaseURLs = nil
	}
	if options.Settings != nil {
		options.Settings(&settings)
	}
	require.NoError(t, settings.NormalizeEgressNodePolicy())
	encodedSettings, err := common.Marshal(settings)
	require.NoError(t, err)
	settingText := string(encodedSettings)

	channelType := options.ChannelType
	if channelType == 0 {
		channelType = constant.ChannelTypeOpenAI
	}
	key := options.Key
	if key == "" {
		key = "sk-test"
	}
	if options.PluginKey != "" {
		channelType = constant.ChannelTypeTaskPlugin
		settings.TaskPluginKey = options.PluginKey
		encoded, err := common.Marshal(settings)
		require.NoError(t, err)
		settingText = string(encoded)
	}
	channelInfo := model.ChannelInfo{}
	if options.MultiKey {
		key = key + "\n" + key + "-second"
		channelInfo.IsMultiKey, channelInfo.MultiKeySize = true, 2
	}
	models := options.Models
	if models == "" {
		models = "gpt-4o"
	}
	status := options.Status
	if status == 0 {
		status = common.ChannelStatusEnabled
	}
	name := options.ChannelName
	if name == "" {
		name = "egress-entry-fixture"
	}
	fixture.Channel = &model.Channel{Type: channelType, Key: key, Name: name, Models: models,
		Group: "default", Status: status, ChannelInfo: channelInfo, BaseURL: &baseURL, Setting: &settingText}
	require.NoError(t, model.DB.Create(fixture.Channel).Error)
	fixture.Settings = settings
	if common.MemoryCacheEnabled {
		model.CacheUpdateChannel(fixture.Channel)
	}
	require.NoError(t, service.PublishNodeEgressRuntimeSnapshot(t.Context()))
	require.NoError(t, service.MarkEgressTopicsAppliedForTest(0, 0))
	require.NoError(t, service.ObserveEgressTargetsForTest())
}

// RebindTo changes the saved channel's base URL and egress settings after the
// fixture was created, republishing the snapshot and re-probing node-b. It
// leaves the caller's original channel snapshot untouched so a test can pass
// that stale snapshot to a scheduler or background scan.
func (fixture *EntryFixture) RebindTo(t *testing.T, baseURL string, settings dto.ChannelSettings) {
	t.Helper()
	settings.BaseURLs = []string{baseURL}
	require.NoError(t, settings.NormalizeEgressNodePolicy())
	encoded, err := common.Marshal(settings)
	require.NoError(t, err)
	require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", fixture.Channel.Id).Updates(map[string]any{
		"base_url": baseURL, "setting": string(encoded),
	}).Error)
	stored, err := model.GetChannelById(fixture.Channel.Id, true)
	require.NoError(t, err)
	fixture.Channel, fixture.Settings = stored, settings
	if common.MemoryCacheEnabled {
		model.CacheUpdateChannel(stored)
	}
	require.NoError(t, service.PublishNodeEgressRuntimeSnapshot(t.Context()))
	require.NoError(t, service.MarkEgressTopicsAppliedForTest(0, 0))
	require.NoError(t, service.ObserveEgressTargetsForTest())
}

// SetupEntryFixture creates one saved channel bound to a healthy node-b and
// publishes the runtime snapshot both instances read. Upstream requests reach
// only the injected receiver client; this instance's direct dialer always
// fails and is counted.
func SetupEntryFixture(t *testing.T, options EntryOptions) *EntryFixture {
	t.Helper()
	fixture := &EntryFixture{T: t}
	restore := func(fn func()) { fixture.previous = append(fixture.previous, fn) }
	t.Cleanup(func() {
		for index := len(fixture.previous) - 1; index >= 0; index-- {
			fixture.previous[index]()
		}
	})

	// The published snapshot seals the cluster relay secret, which needs a key.
	t.Setenv("CRYPTO_SECRET", "synthetic-egress-entry-key")
	if !options.KeepDatabase {
		setupEntryDatabase(t)
	}
	require.NoError(t, model.DB.AutoMigrate(&model.SystemInstance{}, &model.Channel{}, &model.EgressEndpoint{},
		&model.EgressGroup{}, &model.EgressGroupMember{}, &model.SystemTask{}, &model.SystemTaskLock{},
		&model.Option{}, &model.Midjourney{}, &model.Task{}))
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
	_, _, err = model.RegisterEgressEndpoint(t.Context(), model.EgressEndpointKindClusterNode, "node-b")
	require.NoError(t, err)
	// Earlier fixtures register the same node names with their own generation.
	require.NoError(t, model.DB.Where("node_name IN ?", []string{"node-a", "node-b"}).Delete(&model.SystemInstance{}).Error)
	require.NoError(t, service.ResetNodeEgressProbeStateForTest())

	fixture.SetupChannel(t, options)

	// An edge reverse proxy terminates outer HTTPS and forwards plain HTTP to the
	// real receiver handler, exactly like a deployment behind Nginx or Caddy.
	// Node-b's domain is the test listener, so the published snapshot names it.
	var outerOrigin string
	outerProxy := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.TLS = nil
		if r.URL.Path == service.NodeEgressWSInternalPath {
			service.NodeEgressWSHandlerForTest(outerOrigin, "node-b", common.StartTime+1, true).ServeHTTP(w, r)
			return
		}
		service.NodeDomainRelayHandlerForTest("node-b", common.StartTime+1).ServeHTTP(w, r)
	}))
	t.Cleanup(outerProxy.Close)
	parsedProxy, err := url.Parse(outerProxy.URL)
	require.NoError(t, err)
	outerOrigin = "https://" + parsedProxy.Host
	fixture.outerOrigin = outerOrigin
	domainsJSON, err := common.Marshal(map[string]string{"node-b": fixture.outerOrigin})
	require.NoError(t, err)
	require.NoError(t, model.DB.Create(&model.Option{Key: model.ProxyEgressNodeDomainsKey, Value: string(domainsJSON)}).Error)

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
	require.NoError(t, service.PublishNodeEgressRuntimeSnapshot(t.Context()))
	require.NoError(t, service.MarkEgressTopicsAppliedForTest(revisions[model.SyncTopicEgress], revisions[model.SyncTopicChannels]))

	// The bound node's own upstream client is the single place an upstream dial
	// can happen. It records the exact request and serves the fixture's reply.
	previousFactory := service.SetNodeEgressUpstreamClientFactoryForTest(func(_ dto.ChannelSettings, target *url.URL) *http.Client {
		return &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			fixture.UpstreamHits.Add(1)
			fixture.UpstreamURL.Store(req.Method + " " + req.URL.String())
			body, _ := io.ReadAll(req.Body)
			fixture.UpstreamBody.Store(string(body))
			reply := "{\"ok\":true}"
			if fixed, ok := fixture.Reply.Load().(string); ok && fixed != "" {
				reply = fixed
			}
			if dynamic, ok := fixture.ReplyFunc.Load().(func(*http.Request) string); ok {
				reply = dynamic(req)
			}
			if responder, ok := fixture.ReplyFunc.Load().(func(*http.Request) *http.Response); ok {
				return responder(req), nil
			}
			return &http.Response{StatusCode: http.StatusOK, Proto: "HTTP/1.1",
				Header: http.Header{"Content-Type": []string{"application/json"}},
				Body:   io.NopCloser(bytes.NewBufferString(reply))}, nil
		})}
	})
	restore(func() { service.SetNodeEgressUpstreamClientFactoryForTest(previousFactory) })

	// Every direct dial from node-a is counted and refused.
	countingDial := &http.Transport{Proxy: nil, DialContext: func(context.Context, string, string) (net.Conn, error) {
		fixture.LocalDirect.Add(1)
		return nil, errEntryLocalDirect
	}}
	prevDefaultTransport, prevHTTPClient := http.DefaultTransport, service.GetHttpClientForTest()
	http.DefaultTransport = countingDial
	service.SetHttpClientForTest(&http.Client{Transport: countingDial})
	service.ResetProxyClientCacheForTest()
	restore(func() {
		http.DefaultTransport = prevDefaultTransport
		service.SetHttpClientForTest(prevHTTPClient)
		service.ResetProxyClientCacheForTest()
	})

	// The outer tunnel trusts the loopback TLS listener and dials it, while the
	// inner mutual-TLS handshake stays real: only the outer roots move.
	restore(service.SetNodeDomainTunnelForTest(
		func(serverName string) *tls.Config {
			cfg := outerProxy.Client().Transport.(*http.Transport).TLSClientConfig.Clone()
			cfg.ServerName = serverName
			return cfg
		},
		func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, network, parsedProxy.Host)
		}))
	restore(service.SetNodeEgressWSDialForTest(func(dialer websocket.Dialer, rawURL string, control []byte) (*websocket.Conn, error) {
		cfg := outerProxy.Client().Transport.(*http.Transport).TLSClientConfig.Clone()
		dialer.TLSClientConfig = cfg
		dialer.NetDialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, network, parsedProxy.Host)
		}
		wsURL := "wss://" + strings.TrimPrefix(strings.TrimPrefix(rawURL, "https://"), "http://")
		conn, resp, err := dialer.Dial(wsURL, http.Header{service.NodeEgressWSControlHeaderForTest(): []string{base64.RawURLEncoding.EncodeToString(control)}})
		if resp != nil && resp.Body != nil {
			_ = resp.Body.Close()
		}
		return conn, err
	}))
	require.NoError(t, service.ObserveEgressTargetsForTest())

	var remote model.SystemInstance
	require.NoError(t, model.DB.Where("node_name = ?", "node-b").First(&remote).Error)
	observation := service.ProbeNodeEgress(t.Context(), &remote, nil)
	require.True(t, observation.Eligible, "the bound node probe must succeed, reason=%q", observation.Reason)
	return fixture
}

// RequireEgressSuccess asserts every entry test's core contract: the bound node
// received the request and made at least one upstream call, and this instance
// made zero direct dials.
func (fixture *EntryFixture) RequireEgressSuccess() {
	fixture.T.Helper()
	require.GreaterOrEqual(fixture.T, fixture.UpstreamHits.Load(), int32(1),
		"the bound node must reach the upstream at least once")
	require.Zero(fixture.T, fixture.LocalDirect.Load(),
		"a bound channel must never dial directly from this instance")
}

// SetReply sets the upstream response body for every later request.
func (fixture *EntryFixture) SetReply(body string) { fixture.Reply.Store(body) }

// SetReplyFunc sets a per-request upstream response body.
func (fixture *EntryFixture) SetReplyFunc(fn func(*http.Request) string) { fixture.ReplyFunc.Store(fn) }

// SetResponder sets a per-request upstream response, including status and
// headers, for protocols that need more than a JSON body.
func (fixture *EntryFixture) SetResponder(fn func(*http.Request) *http.Response) {
	fixture.ReplyFunc.Store(fn)
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

var errEntryLocalDirect = errors.New("local direct dial is forbidden for a bound channel")

// setupEntryDatabase gives each entry test an isolated SQLite database, so
// packages outside controller do not depend on that package's test fixture.
func setupEntryDatabase(t *testing.T) {
	t.Helper()
	if common.MainDatabaseType() == common.DatabaseTypeSQLite && model.DB != nil {
		return
	}
	prevDB, prevLogDB := model.DB, model.LOG_DB
	prevMainType, prevLogType := common.MainDatabaseType(), common.LogDatabaseType()
	prevSQLitePath := common.SQLitePath
	common.SQLitePath = common.SQLiteDSN(filepath.Join(t.TempDir(), "egress-entry.db"))
	db, err := gorm.Open(sqlite.Open(common.SQLitePath), &gorm.Config{})
	require.NoError(t, err)
	model.DB, model.LOG_DB = db, db
	common.SetDatabaseTypes(common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
	t.Cleanup(func() {
		model.DB, model.LOG_DB = prevDB, prevLogDB
		common.SetDatabaseTypes(prevMainType, prevLogType)
		common.SQLitePath = prevSQLitePath
		// Release the pooled handles so Windows can remove the temporary file.
		if sqlDB, err := db.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})
}
