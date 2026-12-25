package egresstest

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/service"
	"github.com/gorilla/websocket"
)

// SetupWebSocketBridge adds the real node-b WebSocket bridge endpoint and its
// upstream WebSocket answerer to an EntryFixture. It returns the ws URL of the
// bridge, so a test can drive relay/channel.DoWssRequest and assert node-b
// made the only upstream handshake while node-a made zero direct dials.
func (fixture *EntryFixture) SetupWebSocketBridge(t *testing.T) string {
	t.Helper()
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}

	// node-b's upstream answerer: one upstream WebSocket handshake counts as
	// one upstream hit, and text frames are echoed back to the caller.
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !websocket.IsWebSocketUpgrade(r) {
			http.Error(w, "upgrade required", http.StatusBadRequest)
			return
		}
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		fixture.UpstreamHits.Add(1)
		fixture.UpstreamURL.Store("WS " + r.URL.String())
		for {
			kind, message, err := conn.ReadMessage()
			if err != nil {
				return
			}
			if err = conn.WriteMessage(kind, message); err != nil {
				return
			}
		}
	}))
	t.Cleanup(upstream.Close)

	previousUpstreamDial := service.SetNodeEgressUpstreamWSDialForTest(func(_ websocket.Dialer, rawURL string, _ http.Header) (*websocket.Conn, error) {
		target := upstream.URL + "/v1/realtime"
		if strings.Contains(rawURL, "/v1/responses") {
			target = upstream.URL + "/v1/responses"
		}
		conn, resp, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(target, "http"), nil)
		if resp != nil && resp.Body != nil {
			_ = resp.Body.Close()
		}
		return conn, err
	})
	fixture.T.Cleanup(previousUpstreamDial)

	// The same TLS listener that carries HTTP relays also terminates the
	// bridge's outer WebSocket connection; only the path differs.
	return "wss" + strings.TrimPrefix(fixture.outerOrigin, "https") + service.NodeEgressWSInternalPath
}
