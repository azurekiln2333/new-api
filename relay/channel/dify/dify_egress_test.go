package dify

import (
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/internal/egresstest"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestUploadDifyFileLeavesFromBoundNode drives the real multipart upload with a
// base64 image and verifies the bound node sends the exact file and user field.
func TestUploadDifyFileLeavesFromBoundNode(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const baseURL = "https://api.dify.ai"
	fixture := egresstest.SetupEntryFixture(t, egresstest.EntryOptions{
		ChannelType: constant.ChannelTypeDify,
		BaseURL:     baseURL,
		Key:         "app-egress-key",
		Settings: func(settings *dto.ChannelSettings) {
			settings.BaseURLs = []string{baseURL}
		},
	})
	fixture.SetReply(`{"id":"dify-file-egress"}`)

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat-messages", nil).WithContext(t.Context())
	info := &relaycommon.RelayInfo{
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelType:    constant.ChannelTypeDify,
			ChannelId:      fixture.Channel.Id,
			ChannelSetting: fixture.Settings,
			ApiKey:         fixture.Channel.Key,
			ChannelBaseUrl: baseURL,
		},
	}
	media := dto.MediaContent{
		Type: dto.ContentTypeImageURL,
		ImageUrl: &dto.MessageImageUrl{
			Url:      "data:image/png;base64," + base64.StdEncoding.EncodeToString([]byte("egress-image-bytes")),
			MimeType: "image/png",
		},
	}

	result := uploadDifyFile(c, info, "user-egress", media)
	require.NotNil(t, result)
	assert.Equal(t, "dify-file-egress", result.UploadFileId)
	assert.Equal(t, "image", result.Type)
	upstreamURL, _ := fixture.UpstreamURL.Load().(string)
	assert.Equal(t, "POST "+baseURL+"/v1/files/upload", upstreamURL)
	body, _ := fixture.UpstreamBody.Load().(string)
	assert.Contains(t, body, `name="user"`)
	assert.Contains(t, body, "user-egress")
	assert.Contains(t, body, `name="file"; filename="image.png"`)
	assert.Contains(t, body, "egress-image-bytes")
	fixture.RequireEgressSuccess()
}
