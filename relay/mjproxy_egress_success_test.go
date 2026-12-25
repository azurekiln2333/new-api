package relay

import (
	"context"
	"crypto/tls"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/internal/egresstest"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// TestRelayMidjourneyImageLeavesFromBoundNode proves a Midjourney image stored
// on an external CDN is fetched by the channel's bound node: the image bytes
// and Content-Type reach the client, and this instance never dials the CDN.
func TestRelayMidjourneyImageLeavesFromBoundNode(t *testing.T) {
	const imageURL = "https://cdn.example/generated/mj-image.png"
	previousDB := model.DB
	database, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := database.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	model.DB = database
	common.SetMainDatabaseType(common.DatabaseTypeSQLite)
	t.Cleanup(func() {
		model.DB = previousDB
		_ = sqlDB.Close()
	})
	fixture := egresstest.SetupChannelEgressFixture(t, egresstest.ChannelEgressOptions{BaseURL: "https://api.openai.com"})
	previousFetchSetting := *system_setting.GetFetchSetting()
	system_setting.GetFetchSetting().EnableSSRFProtection = false
	t.Cleanup(func() { *system_setting.GetFetchSetting() = previousFetchSetting })
	imageUpstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fixture.UpstreamHits.Add(1)
		fixture.UpstreamURL.Store(r.Method + " " + r.Host + r.URL.Path)
		assert.Empty(t, r.Header.Get("Authorization"), "an MJ image artifact carries no channel credential")
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write([]byte("png-bytes"))
	}))
	defer imageUpstream.Close()
	previousFactory := service.SetNodeEgressUpstreamClientFactoryForTest(func(_ dto.ChannelSettings, _ *url.URL) *http.Client {
		client := imageUpstream.Client()
		transport := client.Transport.(*http.Transport).Clone()
		transport.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12, InsecureSkipVerify: true, ServerName: "cdn.example"}
		transport.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, imageUpstream.Listener.Addr().String())
		}
		client.Transport = transport
		return client
	})
	t.Cleanup(func() { service.SetNodeEgressUpstreamClientFactoryForTest(previousFactory) })

	task := &model.Midjourney{MjId: "mj-egress-image", ChannelId: fixture.Channel.Id, ImageUrl: imageURL}
	require.NoError(t, model.DB.Create(task).Error)

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Params = gin.Params{{Key: "id", Value: task.MjId}}
	c.Request = httptest.NewRequest(http.MethodGet, "/mj/image/"+task.MjId, nil)
	RelayMidjourneyImage(c)

	assert.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	assert.Equal(t, "png-bytes", recorder.Body.String())
	assert.Equal(t, "image/png", recorder.Header().Get("Content-Type"))
	assert.Equal(t, "GET cdn.example/generated/mj-image.png", fixture.UpstreamURL.Load())
	assert.Equal(t, int32(1), fixture.UpstreamHits.Load(), "the bound node makes the only upstream call")
	assert.Equal(t, int32(0), fixture.LocalDirect.Load(), "a bound channel's Midjourney image must never dial from this instance")
	assert.Zero(t, fixture.LocalDirect.Load(), "a bound channel's Midjourney image must never dial from this instance")
}
