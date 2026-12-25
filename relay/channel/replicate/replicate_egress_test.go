package replicate

import (
	"bytes"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/internal/egresstest"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestUploadFileFromFormLeavesFromBoundNode drives the real multipart image
// upload through node-b and checks the exact file part and response URL.
func TestUploadFileFromFormLeavesFromBoundNode(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const baseURL = "https://api.replicate.com"
	fixture := egresstest.SetupEntryFixture(t, egresstest.EntryOptions{
		ChannelType: constant.ChannelTypeReplicate,
		BaseURL:     baseURL,
		Key:         "r8-egress-key",
		Settings: func(settings *dto.ChannelSettings) {
			settings.BaseURLs = []string{baseURL}
		},
	})
	fixture.SetReply(`{"urls":{"get":"https://replicate.delivery/egress-image.png"}}`)

	var form bytes.Buffer
	writer := multipart.NewWriter(&form)
	part, err := writer.CreateFormFile("image", "egress.png")
	require.NoError(t, err)
	_, err = part.Write([]byte("replicate-image-bytes"))
	require.NoError(t, err)
	require.NoError(t, writer.Close())

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/models/owner/model/predictions", &form).WithContext(t.Context())
	c.Request.Header.Set("Content-Type", writer.FormDataContentType())
	_, err = c.MultipartForm()
	require.NoError(t, err)
	info := &relaycommon.RelayInfo{
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelType:    constant.ChannelTypeReplicate,
			ChannelId:      fixture.Channel.Id,
			ChannelSetting: fixture.Settings,
			ApiKey:         fixture.Channel.Key,
			ChannelBaseUrl: baseURL,
		},
	}

	imageURL, err := uploadFileFromForm(c, info, "image", "image[]", "image_prompt")
	require.NoError(t, err)
	assert.Equal(t, "https://replicate.delivery/egress-image.png", imageURL)
	upstreamURL, _ := fixture.UpstreamURL.Load().(string)
	assert.Equal(t, "POST "+baseURL+"/v1/files", upstreamURL)
	body, _ := fixture.UpstreamBody.Load().(string)
	assert.Contains(t, body, `name="content"; filename="egress.png"`)
	assert.Contains(t, body, "replicate-image-bytes")
	assert.False(t, strings.Contains(body, `name="image"`))
	fixture.RequireEgressSuccess()
}
