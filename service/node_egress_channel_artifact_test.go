package service

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestChannelEgressArtifactRefusesUnknownTask proves the receiver only forwards
// a URL it can derive from the channel's own task record.
func TestChannelEgressArtifactRefusesUnknownTask(t *testing.T) {
	fixture := setupChannelEgressTwoInstances(t, nil)
	const artifactURL = "https://cdn.example/artifacts/video.mp4"
	previousLookup := nodeEgressArtifactURLLookup
	nodeEgressArtifactURLLookup = func(context.Context, int, string) (string, error) {
		return "", errors.New("unknown task")
	}
	t.Cleanup(func() { nodeEgressArtifactURLLookup = previousLookup })

	client, err := ChannelEgressArtifactClient(t.Context(), ChannelEgressArtifactRequest{
		ChannelID: fixture.channel.Id, Settings: fixture.settings, TaskIdentity: "task:other",
		Method: http.MethodGet, URL: artifactURL,
	})
	require.NoError(t, err)
	request, err := http.NewRequestWithContext(t.Context(), http.MethodGet, artifactURL, nil)
	require.NoError(t, err)
	_, err = client.Do(request)
	require.Error(t, err, "an unknown task identity must never be forwarded")
	assert.Zero(t, fixture.upstreamHits.Load())
	assert.Zero(t, fixture.localDirect.Load())
}

// TestChannelEgressArtifactForwardsOnlyRangeAndValidators proves a credential
// header on the caller's request never reaches the artifact upstream.
func TestChannelEgressArtifactForwardsOnlyRangeAndValidators(t *testing.T) {
	entries, err := nodeEgressArtifactHeaderCarry(http.Header{
		"Range":         []string{"bytes=0-99"},
		"If-None-Match": []string{`"etag"`},
		"Accept":        []string{"video/mp4"},
		"Authorization": []string{"Bearer channel-secret"},
		"Cookie":        []string{"session=abc"},
		"X-Api-Key":     []string{"sk-secret"},
	})
	require.NoError(t, err)
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.Name)
	}
	assert.Equal(t, []string{"Range", "If-None-Match", "Accept"}, names)
	assert.NoError(t, nodeEgressArtifactHeadersValid(entries))
	assert.Error(t, nodeEgressArtifactHeadersValid([]nodeEgressHeader{{Name: "Authorization", Values: []string{"Bearer sk"}}}))
}

// TestChannelEgressArtifactRedirectFollowedOnNode proves the receiving node
// follows a stored artifact's redirect itself, keeping the range header and the
// 206 metadata.
func TestChannelEgressArtifactRedirectFollowedOnNode(t *testing.T) {
	const artifactURL = "https://cdn.example/artifacts/video.mp4"
	const finalURL = "https://files.example/objects/video.mp4"
	var seen []string
	previousFactory := nodeEgressUpstreamClientFactory
	nodeEgressUpstreamClientFactory = func(_ dto.ChannelSettings, target *url.URL) *http.Client {
		return &http.Client{Transport: firstByteTestTransport(func(request *http.Request) (*http.Response, error) {
			seen = append(seen, request.URL.String()+" "+request.Header.Get("Range"))
			if target.String() == artifactURL {
				return &http.Response{StatusCode: http.StatusFound, Proto: "HTTP/1.1",
					Header: http.Header{"Location": []string{finalURL}}, Body: io.NopCloser(strings.NewReader("")), Request: request}, nil
			}
			return &http.Response{StatusCode: http.StatusPartialContent, Proto: "HTTP/1.1",
				Header: http.Header{"Content-Range": []string{"bytes 0-9/100"}}, Body: io.NopCloser(strings.NewReader("partial")), Request: request}, nil
		})}
	}
	t.Cleanup(func() { nodeEgressUpstreamClientFactory = previousFactory })

	start, err := url.Parse(artifactURL)
	require.NoError(t, err)
	response, err := nodeEgressFollowArtifactRedirects(t.Context(), nodeEgressUpstreamClientFactory, dto.ChannelSettings{},
		nodeEgressArtifactRequest{Method: http.MethodGet, Headers: []nodeEgressHeader{{Name: "Range", Values: []string{"bytes=0-9"}}}},
		start)
	require.NoError(t, err)
	defer response.Body.Close()
	payload, err := io.ReadAll(response.Body)
	require.NoError(t, err)
	assert.Equal(t, http.StatusPartialContent, response.StatusCode)
	assert.Equal(t, "partial", string(payload))
	assert.Equal(t, []string{artifactURL + " bytes=0-9", finalURL + " bytes=0-9"}, seen,
		"each hop keeps the client's range header and the node follows one redirect")
}

// TestChannelEgressArtifactRedirectRejectsLocalHop proves a redirect to a local
// address is refused instead of dialed.
func TestChannelEgressArtifactRedirectRejectsLocalHop(t *testing.T) {
	const artifactURL = "https://cdn.example/artifacts/video.mp4"
	previousFactory := nodeEgressUpstreamClientFactory
	t.Cleanup(func() { nodeEgressUpstreamClientFactory = previousFactory })
	for _, location := range []string{"https://127.0.0.1/secret", "http://cdn.example/artifacts/video.mp4", "https://user:pass@cdn.example/x"} {
		nodeEgressUpstreamClientFactory = func(_ dto.ChannelSettings, _ *url.URL) *http.Client {
			return &http.Client{Transport: firstByteTestTransport(func(request *http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: http.StatusFound, Proto: "HTTP/1.1",
					Header: http.Header{"Location": []string{location}}, Body: io.NopCloser(strings.NewReader("")), Request: request}, nil
			})}
		}
		start, err := url.Parse(artifactURL)
		require.NoError(t, err)
		_, err = nodeEgressFollowArtifactRedirects(t.Context(), nodeEgressUpstreamClientFactory, dto.ChannelSettings{},
			nodeEgressArtifactRequest{Method: http.MethodGet}, start)
		assert.Error(t, err, "%s must not be followed", location)
	}
}
