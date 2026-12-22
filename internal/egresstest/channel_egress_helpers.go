package egresstest

import (
	"encoding/base64"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/gorilla/websocket"
)

// RelayRequest sends one signed channel request through node-a to node-b and
// returns the response. Every local direct dial is counted in LocalDirect.
func (fixture *ChannelEgressFixture) RelayRequest(method, rawURL, body string) (int, string, error) {
	transport, err := service.ChannelEgressTransport(fixture.T.Context(), service.ChannelEgressRequest{
		ChannelID: fixture.Channel.Id, Settings: fixture.Settings, Purpose: service.ChannelEgressRelayRequest,
	}, &http.Transport{Proxy: nil, DialContext: localDirectDial(fixture)})
	if err != nil {
		return 0, "", err
	}
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	req, err := http.NewRequestWithContext(fixture.T.Context(), method, rawURL, reader)
	if err != nil {
		return 0, "", err
	}
	if body != "" {
		req.GetBody = func() (io.ReadCloser, error) { return io.NopCloser(strings.NewReader(body)), nil }
	}
	resp, err := transport.RoundTrip(req)
	if err != nil {
		return 0, "", err
	}
	defer resp.Body.Close()
	payload, err := io.ReadAll(resp.Body)
	return resp.StatusCode, string(payload), err
}

// ChannelEgressBridge exposes node-b's WebSocket bridge on a local listener.
func (fixture *ChannelEgressFixture) ChannelEgressBridge(t *testing.T) string {
	t.Helper()
	upstreamConns := sync.Map{}
	wsUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := (&websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}).Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		upstreamConns.Store(conn, conn)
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
	t.Cleanup(wsUpstream.Close)
	server := httptest.NewServer(service.NodeEgressWSHandlerForTest(fixture.TargetOrigin, "node-b", common.StartTime+1, true))
	t.Cleanup(server.Close)
	service.SetNodeEgressWSDialForTest(func(dialer websocket.Dialer, _ string, control []byte) (*websocket.Conn, error) {
		conn, resp, err := dialer.Dial("ws"+strings.TrimPrefix(server.URL, "http")+service.NodeEgressWSInternalPath,
			http.Header{service.NodeEgressWSControlHeaderForTest(): []string{base64.RawURLEncoding.EncodeToString(control)}})
		if resp != nil && resp.Body != nil {
			_ = resp.Body.Close()
		}
		return conn, err
	})
	service.SetNodeEgressUpstreamWSDialForTest(func(websocket.Dialer, string, http.Header) (*websocket.Conn, error) {
		conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(wsUpstream.URL, "http"), http.Header{})
		return conn, err
	})
	return server.URL
}
