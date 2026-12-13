package providerplugin

import (
	"bytes"
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The TCP handshake is real. The first data write is held at the transport
// boundary, without filling platform-dependent socket buffers or sleeping.
type blockedPluginSocket struct {
	net.Conn
	started   chan struct{}
	closed    chan struct{}
	startOnce sync.Once
	closeOnce sync.Once
}

func (c *blockedPluginSocket) Write(body []byte) (int, error) {
	if bytes.HasPrefix(body, []byte("GET ")) {
		return c.Conn.Write(body)
	}
	c.startOnce.Do(func() { close(c.started) })
	<-c.closed
	return 0, net.ErrClosed
}

func (c *blockedPluginSocket) Close() error {
	var err error
	c.closeOnce.Do(func() {
		err = c.Conn.Close()
		close(c.closed)
	})
	return err
}

func newPluginSocketPair(t *testing.T) (*websocket.Conn, *websocket.Conn) {
	t.Helper()
	connected := make(chan *websocket.Conn, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		peer, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
		if err == nil {
			connected <- peer
		}
	}))
	t.Cleanup(server.Close)
	client, response, err := websocket.DefaultDialer.DialContext(context.Background(), "ws"+strings.TrimPrefix(server.URL, "http"), nil)
	if response != nil && response.Body != nil {
		_ = response.Body.Close()
	}
	require.NoError(t, err)
	peer := <-connected
	t.Cleanup(func() { _ = client.Close(); _ = peer.Close() })
	return client, peer
}

func TestPluginWebSocketInitialWriteCancellationClosesPeer(t *testing.T) {
	for _, cause := range []string{"client_abort", "lease_loss"} {
		t.Run(cause, func(t *testing.T) {
			plugin, err := jsplugin.NewRegistry().Register(`
export const meta = {apiVersion: 1, key: "r42-ws-write", name: "Socket", version: "1.0.0", author: {name: "Test"}, relay: [
  {incoming_path: "/v1/chat/completions", upstream_path: "/socket", converter: "plugin"}
]};
export function convertRequest() { return {websocket: {messages: ["start"]}}; }
export function convertResponse() { return {body: {}}; }
export function convertStreamEvent() { return {}; }
`, jsplugin.Options{})
			require.NoError(t, err)
			peerClosed := make(chan struct{})
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				peer, upgradeErr := (&websocket.Upgrader{}).Upgrade(w, r, nil)
				if upgradeErr != nil {
					return
				}
				defer peer.Close()
				_, _, _ = peer.ReadMessage()
				close(peerClosed)
			}))
			t.Cleanup(upstream.Close)
			started, closed := make(chan struct{}), make(chan struct{})
			transport := make(chan *blockedPluginSocket, 1)
			dialer := *websocket.DefaultDialer
			previousDialer := websocket.DefaultDialer
			dialer.NetDialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
				connection, dialErr := (&net.Dialer{}).DialContext(ctx, network, address)
				if dialErr != nil {
					return nil, dialErr
				}
				socket := &blockedPluginSocket{Conn: connection, started: started, closed: closed}
				transport <- socket
				return socket, nil
			}
			websocket.DefaultDialer = &dialer
			t.Cleanup(func() { websocket.DefaultDialer = previousDialer })
			ctx, cancel := context.WithCancelCause(context.Background())
			t.Cleanup(func() { cancel(context.Canceled) })
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil).WithContext(ctx)
			info := &relaycommon.RelayInfo{OriginModelName: "socket-model", RequestURLPath: "/v1/chat/completions", IsStream: true, ChannelMeta: &relaycommon.ChannelMeta{
				ChannelBaseUrl: upstream.URL, UpstreamModelName: "socket-model",
			}}
			info.ChannelOtherSettings.AdvancedCustom = plugin.Meta.ChannelRelayConfig(nil)
			adaptor := &Adaptor{plugin: plugin}
			adaptor.Init(info)
			done := make(chan struct{})
			var callErr error
			go func() {
				defer close(done)
				var response any
				response, callErr = adaptor.openWebSocket(c, info, jsplugin.ConvertedRequest{WebSocket: &jsplugin.WebSocketRequest{Messages: []jsplugin.WebSocketMessage{{Text: "start"}}}})
				if resp, ok := response.(*http.Response); ok && resp.Body != nil {
					_ = resp.Body.Close()
				}
			}()
			select {
			case socket := <-transport:
				t.Cleanup(func() {
					_ = socket.Close()
					select {
					case <-done:
					case <-time.After(3 * time.Second):
						t.Error("initial writer did not exit after fixture cleanup")
					}
				})
			case <-time.After(3 * time.Second):
				require.FailNow(t, "WebSocket dial did not reach the transport")
			}
			select {
			case <-started:
			case <-time.After(3 * time.Second):
				require.FailNow(t, "initial WebSocket write did not reach the transport barrier")
			}
			if cause == "lease_loss" {
				cancel(types.NewError(context.Canceled, types.ErrorCodeChannelCapacityUnavailable))
			} else {
				cancel(context.Canceled)
			}
			select {
			case <-peerClosed:
			case <-time.After(3 * time.Second):
				require.FailNow(t, "cancellation did not physically close the pre-prime upstream socket")
			}
			select {
			case <-done:
				require.Error(t, callErr)
			case <-time.After(3 * time.Second):
				require.FailNow(t, "initial WebSocket writer outlived cancellation")
			}
		})
	}
}

func TestPluginWebSocketEveryWriteRefreshesDeadline(t *testing.T) {
	for _, message := range []jsplugin.WebSocketMessage{{Text: "next turn"}, {IsBinary: true, Binary: []byte{0, 1, 2}}} {
		t.Run(map[bool]string{false: "text", true: "binary"}[message.IsBinary], func(t *testing.T) {
			client, peer := newPluginSocketPair(t)
			require.NoError(t, client.SetWriteDeadline(time.Unix(1, 0)), "a preceding turn's deadline is expired")
			require.NoError(t, writeWebSocketMessage(client, message), "an active session gets a fresh bound for each write")
			require.NoError(t, peer.SetReadDeadline(time.Now().Add(3*time.Second)))
			kind, body, err := peer.ReadMessage()
			require.NoError(t, err)
			if message.IsBinary {
				assert.Equal(t, websocket.BinaryMessage, kind)
				assert.Equal(t, message.Binary, body)
			} else {
				assert.Equal(t, websocket.TextMessage, kind)
				assert.Equal(t, message.Text, string(body))
			}
		})
	}
}

func TestPluginWebSocketCancellationAfterPrimeClosesPeer(t *testing.T) {
	previousTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = previousTimeout })
	plugin, err := jsplugin.NewRegistry().Register(`
export const meta = {apiVersion: 1, key: "r42-ws-lifetime", name: "Socket", version: "1.0.0", author: {name: "Test"}, relay: [
  {incoming_path: "/v1/chat/completions", upstream_path: "/socket", converter: "plugin"}
]};
export function convertRequest() { return {websocket: {}}; }
export function convertResponse() { return {body: {}}; }
export function convertStreamEvent(ctx, event) { return event.done ? {} : {events: [{data: event.data}]}; }
`, jsplugin.Options{})
	require.NoError(t, err)
	client, peer := newPluginSocketPair(t)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil).WithContext(ctx)
	converter := (&Adaptor{plugin: plugin}).newStreamConverter(c, &relaycommon.RelayInfo{IsStream: true, ChannelMeta: &relaycommon.ChannelMeta{}}, nil, client, client)
	converter.source = &webSocketSource{session: client, touch: converter.touch, limit: streamLineLimit()}
	t.Cleanup(func() { _ = converter.Close() })
	require.NoError(t, peer.WriteMessage(websocket.TextMessage, []byte("first")))
	response, err := converter.respond(c, http.Header{})
	require.NoError(t, err)
	require.NotNil(t, response)
	buffer := make([]byte, 128)
	n, err := response.Body.Read(buffer)
	require.NoError(t, err)
	assert.Equal(t, "data: first\n\n", string(buffer[:n]))
	peerClosed := make(chan error, 1)
	go func() { _, _, readErr := peer.ReadMessage(); peerClosed <- readErr }()
	cancel()
	select {
	case readErr := <-peerClosed:
		require.Error(t, readErr)
	case <-time.After(3 * time.Second):
		require.FailNow(t, "returning the primed body detached upstream cancellation")
	}
	_, err = response.Body.Read(buffer)
	assert.True(t, err != nil || converter.done, "cancellation ends the remaining upstream read")
	assert.NoError(t, response.Body.Close())
}
