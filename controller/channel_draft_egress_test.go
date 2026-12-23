package controller

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/internal/egresstest"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func callFetchModelsPayload(t *testing.T, payload fetchModelsRequest) (int, string, []string) {
	t.Helper()
	body, err := common.Marshal(payload)
	require.NoError(t, err)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/channel/fetch_models", bytes.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")
	FetchModels(c)
	var response struct {
		Success bool     `json:"success"`
		Message string   `json:"message"`
		Data    []string `json:"data"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
	return recorder.Code, response.Message, response.Data
}

// TestFetchModelsDraftEgressLeavesNoDirectDial proves that a brand-new channel
// whose form selects a bound node is refused before any upstream dial, with a
// message telling the administrator to save the channel first.
func TestFetchModelsDraftEgressLeavesNoDirectDial(t *testing.T) {
	setupChannelCreateTest(t)
	service.InitHttpClient()
	fixture := egresstest.SetupEntryFixture(t, egresstest.EntryOptions{})
	status, message, data := callFetchModelsPayload(t, fetchModelsRequest{
		Type:           constant.ChannelTypeOpenAI,
		Key:            "sk-draft",
		BaseURL:        common.GetPointer("https://api.openai.com"),
		EgressNodeMode: fixture.Settings.EgressNodeMode,
		EgressNodeRefs: fixture.Settings.EgressNodeRefs,
	})
	assert.Equal(t, http.StatusOK, status)
	assert.Contains(t, message, service.ChannelEgressDraftSaveFirstMessage)
	assert.Empty(t, data)
	assert.Zero(t, fixture.UpstreamHits.Load())
	assert.Zero(t, fixture.LocalDirect.Load())
}

// TestFetchModelsDraftDirectWithProxyUsesFormProxy proves that a new channel
// the form leaves in the default direct mode is never refused and still sends
// through the proxy typed in the form, not a saved row's settings.
func TestFetchModelsDraftDirectWithProxyUsesFormProxy(t *testing.T) {
	setupChannelCreateTest(t)
	service.InitHttpClient()
	formProxy := startRecordingProxy(t)

	status, message, data := callFetchModelsPayload(t, fetchModelsRequest{
		Type:           constant.ChannelTypeOpenAI,
		Key:            "sk-draft",
		BaseURL:        common.GetPointer("http://127.0.0.1:1"),
		Proxy:          common.GetPointer(formProxy.URL),
		EgressNodeMode: dto.EgressNodeModeDirect,
	})
	assert.Equal(t, http.StatusOK, status)
	assert.Empty(t, message)
	assert.Equal(t, []string{"gpt-4.1"}, data)
	assert.GreaterOrEqual(t, formProxy.requests.Load(), int32(1), "the direct-mode draft request must leave through the form proxy")
}

// TestFetchModelsDraftDirectWithoutProxySucceeds proves the default direct form
// mode keeps working when no proxy is typed.
func TestFetchModelsDraftDirectWithoutProxySucceeds(t *testing.T) {
	setupChannelCreateTest(t)
	service.InitHttpClient()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[{"id":"gpt-4.1"}]}`))
	}))
	t.Cleanup(upstream.Close)

	status, message, data := callFetchModelsPayload(t, fetchModelsRequest{
		Type:           constant.ChannelTypeOpenAI,
		Key:            "sk-draft",
		BaseURL:        common.GetPointer(upstream.URL),
		EgressNodeMode: dto.EgressNodeModeDirect,
	})
	assert.Equal(t, http.StatusOK, status)
	assert.Empty(t, message)
	assert.Equal(t, []string{"gpt-4.1"}, data)
}

// TestFetchModelsSavedChannelUsesFormProxy proves that an unsaved proxy typed
// while editing a saved channel is used, matching the existing behavior on
// main, even when the saved channel is bound to an egress node.
func TestFetchModelsSavedChannelUsesFormProxy(t *testing.T) {
	setupChannelCreateTest(t)
	service.InitHttpClient()
	fixture := egresstest.SetupEntryFixture(t, egresstest.EntryOptions{
		Settings: func(settings *dto.ChannelSettings) {
			settings.BaseURLs = []string{"https://api.openai.com"}
		},
	})
	fixture.SetReply(`{"data":[{"id":"gpt-4.1"}]}`)

	status, message, data := callFetchModelsPayload(t, fetchModelsRequest{
		ChannelID:      fixture.Channel.Id,
		Type:           constant.ChannelTypeOpenAI,
		BaseURL:        common.GetPointer("https://api.openai.com"),
		Proxy:          common.GetPointer("http://127.0.0.1:1"),
		EgressNodeMode: fixture.Settings.EgressNodeMode,
		EgressNodeRefs: fixture.Settings.EgressNodeRefs,
	})
	assert.Equal(t, http.StatusOK, status)
	assert.Empty(t, message)
	assert.Equal(t, []string{"gpt-4.1"}, data)
	assert.Zero(t, fixture.LocalDirect.Load())
	assert.Equal(t, int32(1), fixture.UpstreamHits.Load())
}

// recordingProxy is one loopback HTTP proxy that answers requests itself and
// counts how many requests reached it.
type recordingProxy struct {
	URL      string
	requests atomic.Int32
}

func startRecordingProxy(t *testing.T) *recordingProxy {
	t.Helper()
	proxy := &recordingProxy{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxy.requests.Add(1)
		if r.Method == http.MethodConnect {
			http.Error(w, "no tunnel", http.StatusBadGateway)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[{"id":"gpt-4.1"}]}`))
	}))
	t.Cleanup(server.Close)
	proxy.URL = server.URL
	return proxy
}

// TestFetchModelsSavedChannelLookupFailureReturnsError proves a saved channel
// row that cannot be read fails the preview instead of being treated as an
// unbound channel that dials directly.
func TestFetchModelsSavedChannelLookupFailureReturnsError(t *testing.T) {
	setupChannelCreateTest(t)
	service.InitHttpClient()

	status, message, data := callFetchModelsPayload(t, fetchModelsRequest{
		ChannelID:      987654,
		Type:           constant.ChannelTypeOpenAI,
		BaseURL:        common.GetPointer("http://upstream.example"),
		EgressNodeMode: dto.EgressNodeModeDirect,
	})
	assert.Equal(t, http.StatusOK, status)
	assert.NotEmpty(t, message)
	assert.Empty(t, data)
}

// TestFetchModelsChangedEgressPolicyRequiresSave proves that editing a saved
// channel and changing its egress node in the form is refused until saved,
// while an unchanged form still uses the saved bound node. Omitting the node
// fields entirely keeps the form unbound, matching the default form state.
func TestFetchModelsChangedEgressPolicyRequiresSave(t *testing.T) {
	setupChannelCreateTest(t)
	service.InitHttpClient()
	fixture := egresstest.SetupEntryFixture(t, egresstest.EntryOptions{
		Settings: func(settings *dto.ChannelSettings) {
			settings.BaseURLs = []string{"https://api.openai.com"}
		},
	})
	fixture.SetReply(`{"data":[{"id":"gpt-4.1"}]}`)
	ref := fixture.Settings.EgressNodeRefs[0]

	status, message, data := callFetchModelsPayload(t, fetchModelsRequest{
		ChannelID:      fixture.Channel.Id,
		Type:           constant.ChannelTypeOpenAI,
		BaseURL:        common.GetPointer("https://api.openai.com"),
		EgressNodeMode: dto.EgressNodeModeInclude,
		EgressNodeRefs: []string{"member:" + strconv.Itoa(fixture.Channel.Id+100)},
	})
	assert.Equal(t, http.StatusOK, status)
	assert.Contains(t, message, service.ChannelEgressDraftSaveFirstMessage)
	assert.Empty(t, data)
	assert.Zero(t, fixture.UpstreamHits.Load())
	assert.Zero(t, fixture.LocalDirect.Load())

	status, message, data = callFetchModelsPayload(t, fetchModelsRequest{
		ChannelID:      fixture.Channel.Id,
		Type:           constant.ChannelTypeOpenAI,
		BaseURL:        common.GetPointer("https://api.openai.com"),
		EgressNodeMode: fixture.Settings.EgressNodeMode,
		EgressNodeRefs: []string{ref},
	})
	assert.Equal(t, http.StatusOK, status)
	assert.Empty(t, message)
	assert.Equal(t, []string{"gpt-4.1"}, data)
	fixture.RequireEgressSuccess()

	// Omitting the node fields sends the default unbound form, so the saved
	// bound node must not be dialed from this instance either.
	fixture.UpstreamHits.Store(0)
	fixture.LocalDirect.Store(0)
	status, message, data = callFetchModelsPayload(t, fetchModelsRequest{
		ChannelID: fixture.Channel.Id,
		Type:      constant.ChannelTypeOpenAI,
		BaseURL:   common.GetPointer("https://api.openai.com"),
	})
	assert.Equal(t, http.StatusOK, status)
	assert.Contains(t, message, service.ChannelEgressDraftSaveFirstMessage)
	assert.Empty(t, data)
	assert.Zero(t, fixture.UpstreamHits.Load())
	assert.Zero(t, fixture.LocalDirect.Load())
}
