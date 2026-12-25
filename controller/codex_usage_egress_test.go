package controller

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestCodexWhamUsageRefusesBoundChannelWithoutEgressPath proves the controller's
// Codex usage and credit-reset calls leave through the channel's egress entry
// point: an unavailable bound node returns an error and never dials locally.
func TestCodexWhamUsageRefusesBoundChannelWithoutEgressPath(t *testing.T) {
	userID := setupChannelCreateTest(t)
	service.InitHttpClient()
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		_, _ = w.Write([]byte(`{"remaining":2}`))
	}))
	t.Cleanup(upstream.Close)
	channel := &model.Channel{
		Type: constant.ChannelTypeCodex, Name: "wham-bound", Status: common.ChannelStatusEnabled,
		BaseURL: common.GetPointer(upstream.URL), Key: `{"access_token":"access-only","account_id":"account-one"}`,
	}
	require.NoError(t, model.DB.Create(channel).Error)
	t.Cleanup(func() { require.NoError(t, model.DB.Delete(channel).Error) })
	identity := newChannelBrowserIdentity(t, userID)
	endpoint, _, err := model.RegisterEgressEndpoint(t.Context(), model.EgressEndpointKindClusterNode, "usage-egress-node")
	require.NoError(t, err)
	boundSetting := fmt.Sprintf(`{"egress_node_mode":"include","egress_node_refs":["member:%d"]}`, endpoint.Id)
	body, err := common.Marshal(map[string]any{"id": channel.Id, "name": channel.Name, "setting": boundSetting})
	require.NoError(t, err)
	updated := putUpdateChannelWithIdentity(t, userID, common.RoleRootUser, &identity, false, string(body))
	require.Equal(t, http.StatusOK, updated.Code, updated.Body.String())
	stored, err := model.GetChannelById(channel.Id, true)
	require.NoError(t, err)
	require.JSONEq(t, boundSetting, *stored.Setting)

	for _, handler := range []struct {
		name    string
		method  string
		handler gin.HandlerFunc
	}{
		{"usage", http.MethodGet, GetCodexChannelUsage},
		{"credits", http.MethodGet, GetCodexChannelRateLimitResetCredits},
		{"consume", http.MethodPost, ResetCodexChannelUsage},
	} {
		recorder := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(recorder)
		c.Params = gin.Params{{Key: "id", Value: strconv.Itoa(channel.Id)}}
		c.Request = httptest.NewRequestWithContext(t.Context(), handler.method, "/api/channel/wham", nil)
		handler.handler(c)
		assert.Zero(t, calls.Load(), "%s: a bound channel's Codex usage request must never dial from this instance", handler.name)
	}
}
