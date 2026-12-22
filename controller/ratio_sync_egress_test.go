package controller

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestPricingSyncRefusesBoundChannelWithoutEgressPath proves that a channel
// bound to an egress node cannot have its pricing sync dialed directly from
// this instance when the node is unavailable.
func TestPricingSyncRefusesBoundChannelWithoutEgressPath(t *testing.T) {
	userID := setupChannelCreateTest(t)
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		_, _ = w.Write([]byte(`{"data":[]}`))
	}))
	t.Cleanup(upstream.Close)
	channel := &model.Channel{Type: constant.ChannelTypeOpenRouter, Name: "ratio-bound",
		BaseURL: common.GetPointer(upstream.URL + "/v1"), Key: "ratio-key", Status: common.ChannelStatusEnabled}
	require.NoError(t, model.DB.Create(channel).Error)
	t.Cleanup(func() { require.NoError(t, model.DB.Delete(channel).Error) })
	identity := newChannelBrowserIdentity(t, userID)
	for _, table := range []any{&model.EgressEndpoint{}, &model.EgressGroup{}, &model.EgressGroupMember{}, &model.SystemInstance{}, &model.SystemTask{}, &model.SystemTaskLock{}, &model.Option{}} {
		require.NoError(t, model.DB.AutoMigrate(table))
	}
	endpoint, _, err := model.RegisterEgressEndpoint(t.Context(), model.EgressEndpointKindClusterNode, "ratio-egress-node")
	require.NoError(t, err)
	boundSetting := fmt.Sprintf(`{"egress_node_mode":"include","egress_node_refs":["member:%d"]}`, endpoint.Id)
	body, err := common.Marshal(map[string]any{"id": channel.Id, "name": channel.Name, "setting": boundSetting})
	require.NoError(t, err)
	updated := putUpdateChannelWithIdentity(t, userID, common.RoleRootUser, &identity, false, string(body))
	require.Equal(t, 200, updated.Code, updated.Body.String())
	stored, err := model.GetChannelById(channel.Id, true)
	require.NoError(t, err)
	require.JSONEq(t, boundSetting, *stored.Setting)
	require.NoError(t, service.PublishNodeEgressRuntimeSnapshot(t.Context()))
	require.NoError(t, service.MarkEgressTopicsAppliedForTest(0, 0))

	var response struct {
		Success bool `json:"success"`
		Data    struct {
			TestResults []dto.TestResult `json:"test_results"`
		}
	}
	request := dto.UpstreamRequest{Upstreams: []dto.UpstreamDTO{
		{ID: channel.Id, Name: "Saved", BaseURL: upstream.URL, Endpoint: "openrouter"},
	}}
	post := func(c *gin.Context) {
		c.Request.Header.Set("Authorization", "Bearer browser-session")
		FetchUpstreamRatios(c)
	}
	modelManagementRequest(t, post, "POST", "/api/ratio_sync/fetch", request, &response)
	assert.Zero(t, calls.Load(), "a bound channel's pricing sync must never dial from this instance")
	require.Len(t, response.Data.TestResults, 1)
	assert.Equal(t, "error", response.Data.TestResults[0].Status)
	assert.Contains(t, response.Data.TestResults[0].Error, "Upstream request failed")
}
