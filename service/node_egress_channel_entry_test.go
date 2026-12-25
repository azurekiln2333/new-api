package service

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// These tests drive the remaining channel-bound credential and official-host
// entries through the real two-instance forwarding path. The bound node makes
// the only upstream call; this instance's local direct dialer counts every
// fallback.

func entryFixtureForCredential(t *testing.T, channelType int, baseURL string) *channelEgressTwoInstances {
	t.Helper()
	fixture := setupChannelEgressTwoInstances(t, func(settings *dto.ChannelSettings) {
		settings.BaseURLs = []string{baseURL}
	})
	fixture.retypeChannel(t, channelType)
	return fixture
}

// TestChannelEgressBaiduCredentialLeavesFromBoundNode proves the official Baidu
// token host is reachable for a bound Baidu channel, which is where
// relay/channel/baidu getBaiduAccessTokenHelper exchanges the token.
func TestChannelEgressBaiduCredentialLeavesFromBoundNode(t *testing.T) {
	fixture := entryFixtureForCredential(t, constant.ChannelTypeBaidu, "https://aip.baidubce.com")
	fixture.upstreamReply.Store(`{"access_token":"baidu-access","expires_in":7200}`)
	client, err := ChannelEgressClient(t.Context(), ChannelEgressRequest{
		ChannelID: fixture.channel.Id, Settings: fixture.settings, Purpose: ChannelEgressCredential,
	})
	require.NoError(t, err)
	rawURL := "https://aip.baidubce.com/oauth/2.0/token?grant_type=client_credentials&client_id=baidu-id&client_secret=baidu-secret"
	request, err := http.NewRequestWithContext(t.Context(), http.MethodPost, rawURL, nil)
	require.NoError(t, err)
	response, err := client.Do(request)
	require.NoError(t, err)
	defer response.Body.Close()

	assert.Equal(t, http.StatusOK, response.StatusCode)
	assert.Equal(t, int32(1), fixture.upstreamHits.Load())
	assert.Equal(t, "POST "+rawURL, fixture.upstreamURL.Load())
	assert.Zero(t, fixture.localDirect.Load())
}

// TestChannelEgressVertexCredentialLeavesFromBoundNode proves the fixed Google
// OAuth host is reachable for a bound Vertex AI channel, which is the exchange
// relay/channel/vertex AcquireChannelAccessToken performs.
func TestChannelEgressVertexCredentialLeavesFromBoundNode(t *testing.T) {
	fixture := entryFixtureForCredential(t, constant.ChannelTypeVertexAi, "https://us-central1-aiplatform.googleapis.com")
	fixture.upstreamReply.Store(`{"access_token":"vertex-access","expires_in":3600}`)

	client, err := ChannelEgressClient(t.Context(), ChannelEgressRequest{
		ChannelID: fixture.channel.Id, Settings: fixture.settings, Purpose: ChannelEgressCredential,
	})
	require.NoError(t, err)
	request, err := http.NewRequestWithContext(t.Context(), http.MethodPost,
		"https://www.googleapis.com/oauth2/v4/token", strings.NewReader("grant_type=urn:ietf:params:oauth:grant-type:jwt-bearer"))
	require.NoError(t, err)
	response, err := client.Do(request)
	require.NoError(t, err)
	defer response.Body.Close()

	assert.Equal(t, http.StatusOK, response.StatusCode)
	assert.Equal(t, int32(1), fixture.upstreamHits.Load())
	assert.Equal(t, "POST https://www.googleapis.com/oauth2/v4/token", fixture.upstreamURL.Load())
	assert.Zero(t, fixture.localDirect.Load())
}

// TestRefreshPluginCredentialLeavesFromBoundNode drives the real
// RefreshPluginCredential entry. Its hook resolves utils.fetch through
// PluginCredentialHookContext, which must carry the channel's egress policy so
// the refresh reaches upstream through node-b, never locally.
func TestRefreshPluginCredentialLeavesFromBoundNode(t *testing.T) {
	fixture := entryFixtureForCredential(t, constant.ChannelTypeOpenAI, "https://api.openai.com")
	pluginSource := `export const meta = {apiVersion: 1, key: "egress-refresh", name: "EgressRefresh", version: "1.0.0", author: {name: "Test"}, relay: [{incoming_path: "/v1/chat/completions", upstream_path: "/v1/chat/completions"}]};
export function refresh(ctx) { return {credential: utils.fetch({url: ctx.baseUrl + "/v1/token/refresh", method: "POST"}).body}; }`
	_, err := jsplugin.DefaultRegistry.Register(pluginSource, jsplugin.Options{})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, jsplugin.DefaultRegistry.Unregister("egress-refresh")) })

	credential, err := jsplugin.Credential{Plugin: "egress-refresh", Data: json.RawMessage(`{}`), ExpiresAt: time.Now().Unix() + 60}.Line()
	require.NoError(t, err)
	require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", fixture.channel.Id).Updates(map[string]any{
		"type": constant.ChannelTypeTaskPlugin, "key": credential,
	}).Error)
	channel, err := model.GetChannelById(fixture.channel.Id, true)
	require.NoError(t, err)
	originalType, originalKey := channel.Type, channel.Key
	settings := channel.GetSetting()
	settings.TaskPluginKey = "egress-refresh"
	channel.SetSetting(settings)
	require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", channel.Id).Update("setting", *channel.Setting).Error)
	model.CacheUpdateChannel(channel)
	require.NoError(t, PublishNodeEgressRuntimeSnapshot(t.Context()))
	markEgressTopicsApplied(t)
	observeEgressTargets(t)
	t.Cleanup(func() {
		channel, err := model.GetChannelById(fixture.channel.Id, true)
		require.NoError(t, err)
		channel.SetSetting(settings)
		require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", channel.Id).Updates(map[string]any{
			"type": originalType, "key": originalKey, "setting": *channel.Setting,
		}).Error)
	})

	refreshed, err := RefreshPluginCredential(t.Context(), fixture.channel.Id, 0, credential)
	require.NoError(t, err)
	stored, ok := jsplugin.ParseCredential(refreshed)
	require.True(t, ok)
	assert.JSONEq(t, `{"ok":true}`, string(stored.Data))
	assert.Equal(t, int32(1), fixture.upstreamHits.Load())
	assert.Equal(t, "POST https://api.openai.com/v1/token/refresh", fixture.upstreamURL.Load())
	assert.Zero(t, fixture.localDirect.Load())
}
