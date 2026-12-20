package gemini

import (
	"net/http"

	"github.com/QuantumNous/new-api/relay/channel/openai"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
)

// The Gemini adaptor already imports OpenAI stream helpers, so register the
// reverse path here without introducing a package import cycle.
func init() {
	openai.GeminiRequestNormalizer = (&Adaptor{}).ConvertGeminiRequest
	openai.GeminiUpstreamResponder = relayGeminiUpstreamResponse
}

// Select by the client format, regardless of the converted request's mode.
func relayGeminiUpstreamResponse(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*dto.Usage, *types.NewAPIError) {
	if info.RelayFormat == types.RelayFormatOpenAIResponses {
		if info.IsStream {
			return GeminiResponsesStreamHandler(c, info, resp)
		}
		return GeminiResponsesHandler(c, info, resp)
	}
	if info.RelayFormat == types.RelayFormatGemini {
		if info.IsStream {
			return GeminiTextGenerationStreamHandler(c, info, resp)
		}
		return GeminiTextGenerationHandler(c, info, resp)
	}
	if info.IsStream {
		return GeminiChatStreamHandler(c, info, resp)
	}
	return GeminiChatHandler(c, info, resp)
}
