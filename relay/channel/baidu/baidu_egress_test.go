package baidu

import (
	"testing"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/internal/egresstest"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestBaiduAccessTokenHelperLeavesFromBoundNode drives the real credential
// exchange through node-b, with the token request's key material in the URL.
func TestBaiduAccessTokenHelperLeavesFromBoundNode(t *testing.T) {
	gin.SetMode(gin.TestMode)
	fixture := egresstest.SetupEntryFixture(t, egresstest.EntryOptions{
		ChannelType: constant.ChannelTypeBaidu,
		Key:         "client-id|client-secret",
	})
	fixture.SetReply(`{"access_token":"baidu-egress-token","expires_in":3600}`)

	token, err := getBaiduAccessTokenHelper(fixture.Channel.Key, fixture.Channel.Id, fixture.Settings)
	require.NoError(t, err)
	require.NotNil(t, token)
	assert.Equal(t, "baidu-egress-token", token.AccessToken)
	upstreamURL, _ := fixture.UpstreamURL.Load().(string)
	assert.Equal(t, "POST https://aip.baidubce.com/oauth/2.0/token?grant_type=client_credentials&client_id=client-id&client_secret=client-secret", upstreamURL)
	fixture.RequireEgressSuccess()
}
