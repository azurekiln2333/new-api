package controller

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay/channel"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestProxyTaskMediaRefusesBoundChannelWithoutEgressPath proves video/artifact
// proxy traffic on a channel bound to an egress node fails closed with the
// egress reason instead of dialing the artifact URL from this instance.
func TestProxyTaskMediaRefusesBoundChannelWithoutEgressPath(t *testing.T) {
	task := setupGenericTaskTest(t)
	allowPrivateTaskMediaTest(t)
	var upstreamCalls int
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		upstreamCalls++
		_, _ = w.Write([]byte("video"))
	}))
	t.Cleanup(upstream.Close)

	bound, err := model.GetChannelById(1, true)
	require.NoError(t, err)
	for _, table := range []any{&model.EgressEndpoint{}, &model.EgressGroup{}, &model.EgressGroupMember{}, &model.SystemInstance{}, &model.SystemTask{}, &model.SystemTaskLock{}, &model.Option{}, &model.Channel{}} {
		require.NoError(t, model.DB.AutoMigrate(table))
	}
	endpoint, _, err := model.RegisterEgressEndpoint(t.Context(), model.EgressEndpointKindClusterNode, "task-media-egress-node")
	require.NoError(t, err)
	setting := fmt.Sprintf(`{"egress_node_mode":"include","egress_node_refs":["member:%d"]}`, endpoint.Id)
	bound.Setting = &setting
	require.NoError(t, model.DB.Save(bound).Error)
	model.CacheUpdateChannel(bound)
	require.NoError(t, service.PublishNodeEgressRuntimeSnapshot(t.Context()))
	require.NoError(t, service.MarkEgressTopicsAppliedForTest(0, 0))

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodGet, "/content", nil)
	err = proxyTaskMedia(c, task, &channel.TaskContentRequest{URL: upstream.URL, Method: http.MethodGet})
	var proxyErr *taskMediaProxyError
	require.ErrorAs(t, err, &proxyErr)
	assert.Equal(t, "artifact_channel_egress_unavailable", proxyErr.code)
	assert.Contains(t, proxyErr.err.Error(), "node egress unavailable", "an offline node reports its reason instead of dialing")
	assert.Zero(t, upstreamCalls, "a bound channel's media proxy must never dial from this instance")
}
