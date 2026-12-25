package vertex

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/internal/egresstest"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	relaytypes "github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func testServiceAccountKey(t *testing.T) (Credentials, string) {
	t.Helper()
	privateKey, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	pkcs8, err := x509.MarshalPKCS8PrivateKey(privateKey)
	require.NoError(t, err)
	pemBytes := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: pkcs8})
	creds := Credentials{
		ProjectID:    "egress-project",
		PrivateKeyID: "key-egress",
		PrivateKey:   string(pemBytes),
		ClientEmail:  "egress@project.iam.gserviceaccount.com",
	}
	payload, err := json.Marshal(creds)
	require.NoError(t, err)
	return creds, string(payload)
}

// TestVertexChannelEntriesLeaveFromBoundNode exercises both real entry points:
// AcquireChannelAccessToken with a service account, and the main relay URL
// built by the Vertex adaptor from that key. Both must leave from node-b.
func TestVertexChannelEntriesLeaveFromBoundNode(t *testing.T) {
	gin.SetMode(gin.TestMode)
	creds, key := testServiceAccountKey(t)
	fixture := egresstest.SetupEntryFixture(t, egresstest.EntryOptions{
		ChannelType: constant.ChannelTypeVertexAi,
		NoBaseURL:   true,
		Key:         key,
		Models:      "gemini-2.0-flash",
	})
	fixture.SetResponder(func(request *http.Request) *http.Response {
		if strings.Contains(request.URL.Path, "/oauth2/v4/token") {
			return &http.Response{StatusCode: http.StatusOK, Proto: "HTTP/1.1",
				Header: http.Header{"Content-Type": []string{"application/json"}},
				Body:   io.NopCloser(strings.NewReader(`{"access_token":"egress-token","expires_in":3600}`))}
		}
		return &http.Response{StatusCode: http.StatusOK, Proto: "HTTP/1.1",
			Header: http.Header{"Content-Type": []string{"application/json"}},
			Body:   io.NopCloser(strings.NewReader(`{"candidates":[{"content":{"role":"model","parts":[{"text":"hello"}]}}]}`))}
	})

	t.Run("credential", func(t *testing.T) {
		fixture.UpstreamURL.Store("")
		token, err := AcquireChannelAccessToken(creds, fixture.Channel.Id, fixture.Settings)
		require.NoError(t, err)
		assert.Equal(t, "egress-token", token)
		upstreamURL, _ := fixture.UpstreamURL.Load().(string)
		assert.Equal(t, "POST https://www.googleapis.com/oauth2/v4/token", upstreamURL)
		body, _ := fixture.UpstreamBody.Load().(string)
		assert.Contains(t, body, "grant_type=urn%3Aietf%3Aparams%3Aoauth%3Agrant-type%3Ajwt-bearer")
		assert.Contains(t, body, "assertion=")
		fixture.RequireEgressSuccess()
	})

	t.Run("relay", func(t *testing.T) {
		fixture.UpstreamURL.Store("")
		recorder := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(recorder)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"gemini-2.0-flash","messages":[{"role":"user","content":"hi"}]}`)).WithContext(t.Context())
		info := &relaycommon.RelayInfo{
			StartTime:       time.Now(),
			OriginModelName: "gemini-2.0-flash",
			RelayMode:       relayconstant.RelayModeChatCompletions,
			RelayFormat:     relaytypes.RelayFormatOpenAI,
			ChannelMeta: &relaycommon.ChannelMeta{
				ChannelType:          constant.ChannelTypeVertexAi,
				ChannelId:            fixture.Channel.Id,
				ChannelSetting:       fixture.Settings,
				ApiKey:               key,
				UpstreamModelName:    "gemini-2.0-flash",
				ChannelOtherSettings: dto.ChannelOtherSettings{VertexKeyType: dto.VertexKeyTypeJSON},
			},
		}
		adaptor := &Adaptor{}
		adaptor.Init(info)
		requestURL, err := adaptor.GetRequestURL(info)
		require.NoError(t, err)
		assert.Contains(t, requestURL, "aiplatform.googleapis.com")
		_, err = adaptor.DoRequest(c, info, strings.NewReader(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`))
		require.NoError(t, err)
		upstreamURL, _ := fixture.UpstreamURL.Load().(string)
		assert.Contains(t, upstreamURL, "POST https://aiplatform.googleapis.com/v1/projects/egress-project/locations/global/publishers/google/models/gemini-2.0-flash:generateContent")
		fixture.RequireEgressSuccess()
	})
}
