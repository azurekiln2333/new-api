package controller

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/internal/egresstest"
	"github.com/QuantumNous/new-api/relay"
	"github.com/QuantumNous/new-api/relay/channel"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestDoWssRequestLeavesFromBoundNode drives the real relay/channel.DoWssRequest
// entry for a channel bound to node-b and proves the upstream WebSocket
// handshake happens on the bound node, with zero direct dials from node-a.
func TestDoWssRequestLeavesFromBoundNode(t *testing.T) {
	setupChannelDiagnosticRequests(t)
	fixture := egresstest.SetupEntryFixture(t, egresstest.EntryOptions{KeepDatabase: true})
	bridgeWS := fixture.SetupWebSocketBridge(t)

	info := &relaycommon.RelayInfo{
		RelayMode:      relayconstant.RelayModeResponses,
		RequestURLPath: "/v1/responses",
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelId:         fixture.Channel.Id,
			ChannelType:       constant.ChannelTypeOpenAI,
			ChannelBaseUrl:    fixture.Channel.GetBaseURL(),
			ChannelSetting:    fixture.Settings,
			ApiKey:            "sk-test",
			UpstreamModelName: "gpt-4o",
		},
	}
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodGet, "/v1/realtime", nil)

	adaptor := relay.GetAdaptor(constant.APITypeOpenAI)
	adaptor.Init(info)
	conn, err := channel.DoWssRequest(adaptor, c, info, nil)
	require.NoError(t, err)
	defer conn.Close()

	require.NoError(t, conn.WriteMessage(websocket.TextMessage, []byte("egress-ws-ok")))
	require.NoError(t, conn.SetReadDeadline(time.Now().Add(5*time.Second)))
	_, reply, err := conn.ReadMessage()
	require.NoError(t, err)
	assert.Equal(t, "egress-ws-ok", string(reply))
	assert.GreaterOrEqual(t, fixture.UpstreamHits.Load(), int32(1))
	assert.Zero(t, fixture.LocalDirect.Load())
	assert.Equal(t, "WS /v1/responses", fixture.UpstreamURL.Load())
	assert.True(t, strings.HasPrefix(bridgeWS, "wss://"))
}
