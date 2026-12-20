package openai

import (
	"fmt"
	"net/http"

	"github.com/QuantumNous/new-api/relay/channel"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/gin-gonic/gin"
)

// GeminiUpstreamResponder answers a native Gemini generateContent response
// for a converted OpenAI-compatible channel. The Gemini adaptor installs it
// at init so this adaptor stays independent of that package, which itself
// calls the OpenAI stream helpers.
var GeminiUpstreamResponder func(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*dto.Usage, *types.NewAPIError)

// GeminiRequestNormalizer applies the Gemini adaptor's native request
// normalization to a converted Gemini request.
var GeminiRequestNormalizer func(*gin.Context, *relaycommon.RelayInfo, *dto.GeminiChatRequest) (any, error)

func convertToGeminiUpstream(c *gin.Context, info *relaycommon.RelayInfo, request any) (any, error) {
	geminiRequest, native := request.(*dto.GeminiChatRequest)
	if !native {
		result, err := service.ConvertRequest(c, info, types.RelayFormatGemini, request)
		if err != nil {
			return nil, err
		}
		var ok bool
		geminiRequest, ok = result.Value.(*dto.GeminiChatRequest)
		if !ok {
			return nil, fmt.Errorf("expected Gemini generateContent request, got %T", result.Value)
		}
	}
	if GeminiRequestNormalizer == nil {
		return nil, fmt.Errorf("gemini upstream request handler is not installed")
	}
	return GeminiRequestNormalizer(c, info, geminiRequest)
}

// geminiUpstreamRequestURL points at the Gemini native model action for the
// current attempt. Streaming clients get SSE frames and are not probed
// mid-stream.
func geminiUpstreamRequestURL(info *relaycommon.RelayInfo) string {
	if info.IsStream {
		info.DisablePing = true
	}
	version := model_setting.GetGeminiVersionSetting(info.UpstreamModelName)
	action := "generateContent"
	if info.IsStream {
		action = "streamGenerateContent?alt=sse"
	}
	return fmt.Sprintf("%s/%s/models/%s:%s", info.ChannelBaseUrl, version, info.UpstreamModelName, action)
}

// setupGeminiUpstreamHeaders sends the channel key in whichever header the
// upstream expects. Header overrides are applied later by the request layer
// and keep the final say.
func setupGeminiUpstreamHeaders(c *gin.Context, header *http.Header, info *relaycommon.RelayInfo) error {
	channel.SetupApiRequestHeader(info, c, header)
	if info.ChannelSetting.GeminiUpstreamUsesBearer() {
		header.Set("Authorization", "Bearer "+info.ApiKey)
	} else {
		header.Set("x-goog-api-key", info.ApiKey)
	}
	return nil
}

// geminiUpstreamDoResponse decodes the Gemini native response and converts it
// back into the client's protocol. Usage and conversion-chain bookkeeping are
// identical to a native Gemini channel so billing sees the same quantities.
func geminiUpstreamDoResponse(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*dto.Usage, *types.NewAPIError) {
	info.FinalRequestRelayFormat = types.RelayFormatGemini
	if GeminiUpstreamResponder == nil {
		return nil, types.NewError(fmt.Errorf("gemini upstream response handler is not installed"), types.ErrorCodeBadResponse, types.ErrOptionWithStatusCode(http.StatusInternalServerError))
	}
	return GeminiUpstreamResponder(c, info, resp)
}
