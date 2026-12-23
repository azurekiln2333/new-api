package egresstest

import (
	"io"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/service"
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
