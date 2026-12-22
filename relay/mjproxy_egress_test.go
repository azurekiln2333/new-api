package relay

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestRelayMidjourneyImageRefusesBoundChannelWithoutEgressPath proves the
// Midjourney image proxy resolves its client from the channel egress entry
// point: a bound channel with an unavailable node fails closed and never dials
// the image URL from this instance.
func TestRelayMidjourneyImageRefusesBoundChannelWithoutEgressPath(t *testing.T) {
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		_, _ = w.Write([]byte("image"))
	}))
	t.Cleanup(upstream.Close)
	database := setupRelayChannelDB(t)
	require.NoError(t, database.AutoMigrate(&model.Midjourney{}, &model.EgressEndpoint{}, &model.SystemTask{}, &model.SystemTaskLock{}))
	channel := &model.Channel{Name: "mj-bound", Type: 22, Key: "mj-key", Status: common.ChannelStatusEnabled}
	require.NoError(t, model.DB.Create(channel).Error)
	t.Cleanup(func() { require.NoError(t, model.DB.Delete(channel).Error) })
	endpoint, _, err := model.RegisterEgressEndpoint(t.Context(), model.EgressEndpointKindClusterNode, "mj-egress-node")
	require.NoError(t, err)
	boundSetting := fmt.Sprintf(`{"egress_node_mode":"include","egress_node_refs":["member:%d"]}`, endpoint.Id)
	channel.Setting = &boundSetting
	require.NoError(t, model.DB.Save(channel).Error)
	model.CacheUpdateChannel(channel)
	task := &model.Midjourney{MjId: "mj-egress-test", ChannelId: channel.Id, ImageUrl: upstream.URL}
	require.NoError(t, model.DB.Create(task).Error)
	t.Cleanup(func() { require.NoError(t, model.DB.Delete(task).Error) })

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Params = gin.Params{{Key: "id", Value: task.MjId}}
	c.Request = httptest.NewRequest(http.MethodGet, "/mj/image/"+task.MjId, nil)
	RelayMidjourneyImage(c)
	assert.Equal(t, http.StatusServiceUnavailable, recorder.Code, recorder.Body.String())
	assert.Contains(t, recorder.Body.String(), "node_egress_unavailable")
	assert.Zero(t, calls.Load(), "a bound channel's Midjourney image proxy must never dial from this instance")
}
