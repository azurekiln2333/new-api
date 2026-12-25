package controller

import (
	"net/http"
	"testing"

	"github.com/QuantumNous/new-api/internal/egresstest"
	"github.com/QuantumNous/new-api/service"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestEntryFixtureSmoke proves the shared controller fixture forwards a plain
// management request through a healthy bound node.
func TestEntryFixtureSmoke(t *testing.T) {
	setupChannelCreateTest(t)
	service.InitHttpClient()
	fixture := egresstest.SetupEntryFixture(t, egresstest.EntryOptions{})

	request, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "https://api.openai.com/v1/models", nil)
	require.NoError(t, err)
	response, err := service.DoChannelManagementRequest(service.ChannelManagementCall{
		Request: request, Settings: fixture.Settings, ChannelID: fixture.Channel.Id, Purpose: service.ChannelEgressModelDiscovery,
	})
	require.NoError(t, err)
	defer response.Body.Close()
	assert.Equal(t, http.StatusOK, response.StatusCode)
	fixture.RequireEgressSuccess()
}
