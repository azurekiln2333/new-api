package service

import (
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestChannelEgressProxyBranchReachesUpstreamThroughProxy proves the receiving
// node uses the channel's own proxy for a bound channel: the request leaves
// through the proxy to an upstream the local DNS cannot resolve, and the proxy
// is the only one doing the name resolution.
func TestChannelEgressProxyBranchReachesUpstreamThroughProxy(t *testing.T) {
	var upstreamHits atomic.Int32
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		upstreamHits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"proxied":true}`))
	}))
	t.Cleanup(upstream.Close)

	var proxyHits atomic.Int32
	proxyServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodConnect {
			http.Error(w, "CONNECT required", http.StatusMethodNotAllowed)
			return
		}
		proxyHits.Add(1)
		// The proxy resolves the name; this node never does.
		dst, dialErr := net.DialTimeout("tcp", upstream.Listener.Addr().String(), 5*time.Second)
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
		go func() { _, _ = io.Copy(dst, client); _ = dst.Close() }()
		go func() { _, _ = io.Copy(client, dst); _ = client.Close() }()
	}))
	t.Cleanup(proxyServer.Close)

	// "proxy-resolved.example" does not resolve on this host; only the proxy
	// can reach the test upstream for it.
	target, err := url.Parse("https://proxy-resolved.example/v1/models")
	require.NoError(t, err)
	settings := dto.ChannelSettings{Proxy: proxyServer.URL, TLSInsecureSkipVerify: true}
	client := newNodeEgressUpstreamClient(settings, target)
	defer client.CloseIdleConnections()
	request, err := http.NewRequestWithContext(t.Context(), http.MethodGet, target.String(), nil)
	require.NoError(t, err)
	response, err := client.Do(request)
	require.NoError(t, err, "a domain the proxy resolves must not be refused for local DNS reasons")
	defer response.Body.Close()
	payload, err := io.ReadAll(response.Body)
	require.NoError(t, err)
	assert.Equal(t, `{"proxied":true}`, string(payload))
	assert.Equal(t, int32(1), upstreamHits.Load())
	assert.Equal(t, int32(1), proxyHits.Load(), "a bound channel with a proxy must leave through that proxy")
	assert.Equal(t, http.ErrUseLastResponse, client.CheckRedirect(&http.Request{URL: target}, nil),
		"the receiver never follows a relay redirect, exactly like the direct branch")
}

// TestChannelEgressProxyBranchRefusesLocalTargets proves a local destination is
// still refused when the channel proxy would dial it.
func TestChannelEgressProxyBranchRefusesLocalTargets(t *testing.T) {
	var proxyHits atomic.Int32
	proxyServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		proxyHits.Add(1)
		http.Error(w, "should not be reached", http.StatusBadGateway)
	}))
	t.Cleanup(proxyServer.Close)
	settings := dto.ChannelSettings{Proxy: proxyServer.URL}
	for _, host := range []string{"10.0.0.5", "127.0.0.1", "169.254.169.254", "localhost", "api.localhost"} {
		target, err := url.Parse("https://" + host + "/v1/models")
		require.NoError(t, err)
		client := newNodeEgressUpstreamClient(settings, target)
		request, err := http.NewRequestWithContext(t.Context(), http.MethodGet, target.String(), nil)
		require.NoError(t, err)
		response, dialErr := client.Do(request)
		if response != nil {
			_ = response.Body.Close()
		}
		assert.Error(t, dialErr, "%s must never be reached through the proxy branch", host)
	}
	assert.Zero(t, proxyHits.Load(), "a refused local target must not even open the proxy tunnel")
}
