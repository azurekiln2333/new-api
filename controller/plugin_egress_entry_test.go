package controller

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/internal/egresstest"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Every hook that exchanges a plugin credential on a channel-bound upstream
// must reach it through the channel's own proxy and bound egress node. These
// tests drive the real hook entries over the two-instance fixture and assert
// that node-b made the only upstream call.

const pluginEgressHookSource = `export const meta = {
 apiVersion: 1, key: "%KEY%", name: "EgressPlugin", version: "1.0.0", author: {name: "Test"},
 relay: [{incoming_path: "/v1/chat/completions", upstream_path: "/v1/chat/completions"}]
};
export function login(ctx, input) {
 LOGIN_BODY
}
export function refresh(ctx) { return {credential: utils.fetch({url: ctx.baseUrl + "/oauth/token", method: "POST"}).body}; }
export function exchangeKey(ctx) { return {token: utils.fetch({url: ctx.baseUrl + "/oauth/exchange", method: "POST"}).body}; }
export function revoke(ctx) { utils.fetch({url: ctx.baseUrl + "/revoke", method: "POST"}); }
export function scheduled(ctx) { utils.fetch({url: ctx.baseUrl + "/scheduled", method: "POST"}); return {next: 600}; }
`

const pluginEgressLoginFields = `if (input === null) return {type: "fields", fields: [{name: "api_token", type: "password", required: true}]};
 return {type: "done", credential: {token: input.fields.api_token}, accountId: "acct-1"};`

type pluginEgressFixture struct {
	fixture    *egresstest.EntryFixture
	pluginKey  string
	credential string
}

func setupPluginEgressFixture(t *testing.T, key, loginBody string) *pluginEgressFixture {
	t.Helper()
	pluginKey := "egress-" + key
	source := strings.ReplaceAll(pluginEgressHookSource, "%KEY%", pluginKey)
	source = strings.Replace(source, "LOGIN_BODY", loginBody, 1)
	_, err := jsplugin.DefaultRegistry.Register(source, jsplugin.Options{})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, jsplugin.DefaultRegistry.Unregister(pluginKey)) })

	credential, err := jsplugin.Credential{Plugin: pluginKey, Data: json.RawMessage(`{"token":"old"}`), ExpiresAt: time.Now().Unix() + 60}.Line()
	require.NoError(t, err)
	fixture := egresstest.SetupEntryFixture(t, egresstest.EntryOptions{
		Key: credential, PluginKey: pluginKey,
	})
	return &pluginEgressFixture{fixture: fixture, pluginKey: pluginKey, credential: credential}
}

func (f *pluginEgressFixture) requireUpstream(t *testing.T, wantURL string) {
	t.Helper()
	f.fixture.RequireEgressSuccess()
	assert.Equal(t, "POST "+wantURL, f.fixture.UpstreamURL.Load())
}

func pluginExchangeKeyLine(t *testing.T, pluginKey string) string {
	t.Helper()
	data, err := common.Marshal(map[string]any{"plugin": pluginKey, "key": "sk-test"})
	require.NoError(t, err)
	return string(data)
}

// TestPluginRefreshHookLeavesFromBoundNode drives service.RefreshPluginCredential,
// the real credential refresh entry of a request or background scan.
func TestPluginRefreshHookLeavesFromBoundNode(t *testing.T) {
	setupChannelDiagnosticRequests(t)
	f := setupPluginEgressFixture(t, "refresh", pluginEgressLoginFields)
	refreshed, err := service.RefreshPluginCredential(t.Context(), f.fixture.Channel.Id, 0, f.credential)
	require.NoError(t, err)
	credential, ok := jsplugin.ParseCredential(refreshed)
	require.True(t, ok)
	assert.JSONEq(t, `{"ok":true}`, string(credential.Data))
	f.requireUpstream(t, "https://api.openai.com/oauth/token")
}

// TestPluginExchangeKeyHookLeavesFromBoundNode drives service.PluginKeyToken,
// the real static-key exchange entry of a provider plugin channel.
func TestPluginExchangeKeyHookLeavesFromBoundNode(t *testing.T) {
	setupChannelDiagnosticRequests(t)
	f := setupPluginEgressFixture(t, "exchange", pluginEgressLoginFields)
	plugin, ok := jsplugin.DefaultRegistry.Get(f.pluginKey)
	require.True(t, ok)
	setting := f.fixture.Settings
	line := pluginExchangeKeyLine(t, f.pluginKey)
	token, err := service.PluginKeyToken(t.Context(), plugin, f.fixture.Channel.Id, line, nil, "https://api.openai.com", &setting)
	t.Cleanup(func() {
		service.InvalidatePluginKeyToken(plugin, f.fixture.Channel.Id, line, nil, "https://api.openai.com", token)
	})
	require.NoError(t, err)
	assert.JSONEq(t, `{"ok":true}`, string(token))
	f.requireUpstream(t, "https://api.openai.com/oauth/exchange")
}

// TestPluginLoginHookLeavesFromBoundNode drives service.StartPluginLogin, whose
// login hook uses the channel's credential hook context.
func TestPluginLoginHookLeavesFromBoundNode(t *testing.T) {
	setupChannelDiagnosticRequests(t)
	require.NoError(t, model.DB.AutoMigrate(&model.AuthFlow{}))
	f := setupPluginEgressFixture(t, "login", `utils.fetch({url: ctx.baseUrl + "/login/start", method: "POST"}); return {type: "done", credential: {token: "issued"}};`)
	_, err := service.StartPluginLogin(t.Context(), service.PluginLoginIdentity{UserID: 7, SessionID: "egress-login"}, f.fixture.Channel.Id, nil, false)
	require.NoError(t, err)
	f.requireUpstream(t, "https://api.openai.com/login/start")
}

// TestPluginRevokeHookLeavesFromBoundNode drives service.RevokePluginCredentials
// with the channel's captured settings, as deletion and key edits do.
func TestPluginRevokeHookLeavesFromBoundNode(t *testing.T) {
	setupChannelDiagnosticRequests(t)
	f := setupPluginEgressFixture(t, "revoke", pluginEgressLoginFields)
	setting := f.fixture.Settings
	service.RevokePluginCredentials(f.pluginKey, f.fixture.Channel.GetBaseURL(), &setting, f.fixture.Channel.Id, nil, []string{f.credential})
	require.Eventually(t, func() bool { return f.fixture.UpstreamHits.Load() == 1 }, 5*time.Second, 10*time.Millisecond)
	f.requireUpstream(t, "https://api.openai.com/revoke")
}

// TestPluginScheduledHookLeavesFromBoundNode drives the real plugin scheduler
// with a stale scanned channel: the saved channel was rebound to a new base
// URL and node binding before the hook ran, and the hook must use the saved
// channel's current settings and reach the upstream through node-b.
func TestPluginScheduledHookLeavesFromBoundNode(t *testing.T) {
	setupChannelDiagnosticRequests(t)
	f := setupPluginEgressFixture(t, "scheduled", pluginEgressLoginFields)

	// The scan holds an older, unbound channel snapshot while the saved channel
	// is bound to node-b. The hook must read the saved channel's settings.
	stale := *f.fixture.Channel
	staleBase := "https://old-vendor.example"
	staleSetting := dto.ChannelSettings{BaseURLs: []string{staleBase}, TaskPluginKey: f.pluginKey}
	encoded, err := common.Marshal(staleSetting)
	require.NoError(t, err)
	staleSettingText := string(encoded)
	stale.BaseURL = &staleBase
	stale.Setting = &staleSettingText

	wasMaster := common.IsMasterNode
	common.IsMasterNode = true
	t.Cleanup(func() { common.IsMasterNode = wasMaster })
	require.NoError(t, service.ScanScheduledPluginWithChannelForTest(&stale, f.pluginKey, f.credential, "timer"))
	f.requireUpstream(t, "https://api.openai.com/scheduled")
}

// TestPluginHooksFailClosedWhenBoundNodeIsOffline proves no plugin credential
// hook falls back to a direct dial when the bound node is unreachable.
func TestPluginHooksFailClosedWhenBoundNodeIsOffline(t *testing.T) {
	setupChannelDiagnosticRequests(t)
	f := setupPluginEgressFixture(t, "offline", pluginEgressLoginFields)
	require.NoError(t, service.ResetNodeEgressProbeStateForTest())

	_, err := service.RefreshPluginCredential(t.Context(), f.fixture.Channel.Id, 0, f.credential)
	require.Error(t, err)
	assert.Zero(t, f.fixture.UpstreamHits.Load())
	assert.Zero(t, f.fixture.LocalDirect.Load())

	plugin, ok := jsplugin.DefaultRegistry.Get(f.pluginKey)
	require.True(t, ok)
	setting := f.fixture.Settings
	_, err = service.PluginKeyToken(t.Context(), plugin, f.fixture.Channel.Id, pluginExchangeKeyLine(t, f.pluginKey), nil, "https://api.openai.com", &setting)
	require.Error(t, err)
	assert.Zero(t, f.fixture.UpstreamHits.Load())
	assert.Zero(t, f.fixture.LocalDirect.Load())

	require.NoError(t, model.DB.AutoMigrate(&model.AuthFlow{}))
	_, err = service.StartPluginLogin(t.Context(), service.PluginLoginIdentity{UserID: 7, SessionID: "egress-offline-login"}, f.fixture.Channel.Id, nil, false)
	require.Error(t, err)
	assert.Zero(t, f.fixture.UpstreamHits.Load())
	assert.Zero(t, f.fixture.LocalDirect.Load())

	wasMaster := common.IsMasterNode
	common.IsMasterNode = true
	t.Cleanup(func() { common.IsMasterNode = wasMaster })
	require.Error(t, service.ScanScheduledPluginWithChannelForTest(f.fixture.Channel, f.pluginKey, f.credential, "timer"))
	assert.Zero(t, f.fixture.UpstreamHits.Load())
	assert.Zero(t, f.fixture.LocalDirect.Load())
}
