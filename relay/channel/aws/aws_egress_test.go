package aws

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/internal/egresstest"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	relaytypes "github.com/QuantumNous/new-api/relaykit/types"
	"github.com/aws/aws-sdk-go-v2/service/bedrockruntime"
	bedrockruntimeTypes "github.com/aws/aws-sdk-go-v2/service/bedrockruntime/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The AWS SDK derives the Bedrock host from the region in the channel key. A
// bound channel must still send both InvokeModel and InvokeModelWithResponseStream
// through its egress node, to the exact regional runtime host, with no direct
// dial from this instance.
func awsEntryFixture(t *testing.T, key, modelID string) *egresstest.EntryFixture {
	t.Helper()
	return egresstest.SetupEntryFixture(t, egresstest.EntryOptions{
		ChannelType: constant.ChannelTypeAws,
		NoBaseURL:   true,
		Key:         key,
		Models:      modelID,
	})
}

func TestAwsBedrockLeavesFromBoundNode(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const region = "us-west-2"
	const modelID = "us.anthropic.claude-3-5-sonnet-20240620-v1:0"
	const escapedModelID = "us.anthropic.claude-3-5-sonnet-20240620-v1%3A0"
	const inputBody = `{"anthropic_version":"bedrock-2023-05-31","max_tokens":16,"messages":[{"role":"user","content":"hello"}]}`
	const claudeReply = `{"id":"msg_egress","type":"message","role":"assistant","model":"claude-3-5-sonnet-20240620","content":[{"type":"text","text":"hello"}],"stop_reason":"end_turn","usage":{"input_tokens":10,"output_tokens":5}}`

	for _, stream := range []bool{false, true} {
		name := "nonstream"
		if stream {
			name = "stream"
		}
		t.Run(name, func(t *testing.T) {
			fixture := awsEntryFixture(t, "access-key|secret-key|"+region, modelID)
			if stream {
				var eventBody strings.Builder
				for _, event := range []string{
					`{"type":"message_start","message":{"id":"msg_egress","type":"message","role":"assistant","model":"claude-3-5-sonnet-20240620","content":[],"usage":{"input_tokens":10,"output_tokens":1}}}`,
					`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
					`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"hello"}}`,
					`{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":5}}`,
					`{"type":"message_stop"}`,
				} {
					require.NoError(t, writeAwsStreamEvent(&eventBody, event))
				}
				fixture.SetResponder(func(request *http.Request) *http.Response {
					assert.Equal(t, "application/json", request.Header.Get("Content-Type"))
					return &http.Response{StatusCode: http.StatusOK, Proto: "HTTP/1.1",
						Header: http.Header{
							"Content-Type":                []string{"application/vnd.amazon.eventstream"},
							"X-Amzn-Bedrock-Content-Type": []string{"application/json"},
						},
						Body: io.NopCloser(strings.NewReader(eventBody.String()))}
				})
			} else {
				fixture.SetReply(claudeReply)
			}

			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(inputBody)).WithContext(t.Context())

			info := &relaycommon.RelayInfo{
				StartTime:       time.Now(),
				OriginModelName: modelID,
				IsStream:        stream,
				RelayFormat:     relaytypes.RelayFormatClaude,
				ChannelMeta: &relaycommon.ChannelMeta{
					ChannelType:       constant.ChannelTypeAws,
					ChannelId:         fixture.Channel.Id,
					ChannelSetting:    fixture.Settings,
					ApiKey:            fixture.Channel.Key,
					UpstreamModelName: modelID,
				},
			}

			adaptor := &Adaptor{}
			_, err := adaptor.DoRequest(c, info, strings.NewReader(inputBody))
			require.NoError(t, err)

			wantAction := "invoke"
			if stream {
				wantAction = "invoke-with-response-stream"
			}
			var outbound []byte
			if stream {
				input, ok := adaptor.AwsReq.(*bedrockruntime.InvokeModelWithResponseStreamInput)
				require.True(t, ok)
				outbound = input.Body
				resp, err := adaptor.AwsClient.InvokeModelWithResponseStream(context.Background(), input)
				require.NoError(t, err)
				streamEvents := resp.GetStream().Events()
				var received []byte
				for event := range streamEvents {
					if chunk, ok := event.(*bedrockruntimeTypes.ResponseStreamMemberChunk); ok {
						received = append(received, chunk.Value.Bytes...)
					}
				}
				require.NoError(t, resp.GetStream().Err())
				assert.Contains(t, string(received), `"msg_egress"`)
			} else {
				input, ok := adaptor.AwsReq.(*bedrockruntime.InvokeModelInput)
				require.True(t, ok)
				outbound = input.Body
				apiErr, usage := awsHandler(c, info, adaptor)
				require.Nil(t, apiErr)
				require.NotNil(t, usage)
				assert.Contains(t, recorder.Body.String(), "hello")
			}
			assert.Contains(t, string(outbound), `"anthropic_version":"bedrock-2023-05-31"`)
			assert.Contains(t, string(outbound), `"content":"hello"`)
			upstreamURL, _ := fixture.UpstreamURL.Load().(string)
			assert.Equal(t, "POST https://bedrock-runtime."+region+".amazonaws.com/model/"+escapedModelID+"/"+wantAction, upstreamURL)
			fixture.RequireEgressSuccess()
		})
	}
}

// TestAwsBedrockMultiKeyRegionAndMantleLeaveFromBoundNode covers the two cases
// where the AWS host is derived from channel-key lines rather than base_url:
// multi-key Bedrock (one line per region) and Mantle Messages API.
func TestAwsBedrockMultiKeyRegionAndMantleLeaveFromBoundNode(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const modelID = "us.anthropic.claude-3-5-sonnet-20240620-v1:0"
	const inputBody = `{"anthropic_version":"bedrock-2023-05-31","max_tokens":16,"messages":[{"role":"user","content":"hello"}]}`
	const claudeReply = `{"id":"msg_egress","type":"message","role":"assistant","model":"claude-3-5-sonnet-20240620","content":[{"type":"text","text":"hello"}],"stop_reason":"end_turn","usage":{"input_tokens":10,"output_tokens":5}}`

	t.Run("multi_key_region", func(t *testing.T) {
		const region = "eu-central-1"
		fixture := awsEntryFixture(t, "first-key|first-secret|us-west-2\nsecond-key|second-secret|"+region+"\n", modelID)
		fixture.SetReply(claudeReply)

		recorder := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(recorder)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(inputBody)).WithContext(t.Context())
		info := &relaycommon.RelayInfo{
			StartTime:       time.Now(),
			OriginModelName: modelID,
			RelayFormat:     relaytypes.RelayFormatClaude,
			ChannelMeta: &relaycommon.ChannelMeta{
				ChannelType:       constant.ChannelTypeAws,
				ChannelId:         fixture.Channel.Id,
				ChannelSetting:    fixture.Settings,
				ApiKey:            "second-key|second-secret|" + region,
				UpstreamModelName: modelID,
			},
		}
		adaptor := &Adaptor{}
		_, err := adaptor.DoRequest(c, info, strings.NewReader(inputBody))
		require.NoError(t, err)
		apiErr, usage := awsHandler(c, info, adaptor)
		require.Nil(t, apiErr)
		require.NotNil(t, usage)
		upstreamURL, _ := fixture.UpstreamURL.Load().(string)
		assert.Equal(t, "POST https://bedrock-runtime."+region+".amazonaws.com/model/us.anthropic.claude-3-5-sonnet-20240620-v1%3A0/invoke", upstreamURL)
		fixture.RequireEgressSuccess()
	})

	t.Run("mantle", func(t *testing.T) {
		const region = "us-east-1"
		fixture := awsEntryFixture(t, "mantle-key|mantle-secret|"+region, "claude-3-5-sonnet-20240620")
		fixture.SetReply(claudeReply)

		recorder := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(recorder)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(inputBody)).WithContext(t.Context())
		info := &relaycommon.RelayInfo{
			StartTime:       time.Now(),
			OriginModelName: "claude-3-5-sonnet-20240620",
			RelayFormat:     relaytypes.RelayFormatClaude,
			ChannelMeta: &relaycommon.ChannelMeta{
				ChannelType:          constant.ChannelTypeAws,
				ChannelId:            fixture.Channel.Id,
				ChannelSetting:       fixture.Settings,
				ApiKey:               fixture.Channel.Key,
				ChannelBaseUrl:       "https://bedrock-mantle." + region + ".api.aws",
				ChannelOtherSettings: dto.ChannelOtherSettings{AwsApiType: dto.AwsApiTypeMantle},
				UpstreamModelName:    "claude-3-5-sonnet-20240620",
			},
		}
		adaptor := &Adaptor{}
		adaptor.Init(info)
		_, err := adaptor.DoRequest(c, info, strings.NewReader(inputBody))
		require.NoError(t, err)
		upstreamURL, _ := fixture.UpstreamURL.Load().(string)
		assert.Equal(t, "POST https://bedrock-mantle."+region+".api.aws/anthropic/v1/messages", upstreamURL)
		body, _ := fixture.UpstreamBody.Load().(string)
		assert.Contains(t, body, `"content":"hello"`)
		fixture.RequireEgressSuccess()
	})
}
