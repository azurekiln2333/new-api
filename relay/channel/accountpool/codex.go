package accountpool

import (
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/relay/channel"
	"github.com/QuantumNous/new-api/relay/channel/codex"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
)

// CodexAdaptor keeps the ordinary Codex conversion and response/usage handlers,
// but requires the exact host-selected Account and reapplies auth after overrides.
type CodexAdaptor struct {
	codex.Adaptor
	CredentialProvider relaycommon.AccountPoolCredential
}

var (
	_ channel.Adaptor       = (*CodexAdaptor)(nil)
	_ channel.RequestSigner = (*CodexAdaptor)(nil)
)

func (a *CodexAdaptor) Init(info *relaycommon.RelayInfo) {
	a.Adaptor.CredentialProvider = a.CredentialProvider
	a.Adaptor.Init(info)
}

func (a *CodexAdaptor) GetRequestURL(info *relaycommon.RelayInfo) (string, error) {
	if info == nil || info.ChannelMeta == nil || info.RelayMode != relayconstant.RelayModeResponses {
		return "", errUnsupportedEndpoint
	}
	return a.Adaptor.GetRequestURL(info)
}

func (a *CodexAdaptor) ConvertOpenAIResponsesRequest(c *gin.Context, info *relaycommon.RelayInfo, request dto.OpenAIResponsesRequest) (any, error) {
	if info == nil || info.ChannelMeta == nil || info.RelayMode != relayconstant.RelayModeResponses {
		return nil, errUnsupportedEndpoint
	}
	cloned, err := common.DeepCopy(&request)
	if err != nil {
		return nil, err
	}
	return a.Adaptor.ConvertOpenAIResponsesRequest(c, info, *cloned)
}

func (a *CodexAdaptor) SetupRequestHeader(c *gin.Context, req *http.Header, info *relaycommon.RelayInfo) error {
	if req == nil {
		return errCredentialUnavailable
	}
	if *req == nil {
		*req = make(http.Header)
	}
	clearCredentialHeaders(*req)
	if c == nil || c.Request == nil || c.Request.Method != http.MethodPost || info == nil || info.ChannelMeta == nil || info.RelayMode != relayconstant.RelayModeResponses {
		return errUnsupportedEndpoint
	}
	if _, err := revalidateCredential(c, info, a.CredentialProvider, "openai"); err != nil {
		return err
	}
	// Always install the typed provider, including when SetupRequestHeader is
	// called without Init. No failure can reach the legacy info.ApiKey parser.
	a.Adaptor.CredentialProvider = a.CredentialProvider
	if err := a.Adaptor.SetupRequestHeader(c, req, info); err != nil {
		clearCredentialHeaders(*req)
		return errCredentialUnavailable
	}
	token, _ := strings.CutPrefix(req.Get("Authorization"), "Bearer ")
	if !validCredentialHeaderValue(token) || !validCredentialHeaderValue(req.Get("chatgpt-account-id")) {
		clearCredentialHeaders(*req)
		return errCredentialUnavailable
	}
	return nil
}

func (a *CodexAdaptor) SignUpstreamRequest(c *gin.Context, info *relaycommon.RelayInfo, method string, _ *url.URL, header http.Header) error {
	clearCredentialHeaders(header)
	if method != http.MethodPost || header == nil {
		return errUnsupportedEndpoint
	}
	return a.SetupRequestHeader(c, &header, info)
}

func (a *CodexAdaptor) DoRequest(c *gin.Context, info *relaycommon.RelayInfo, requestBody io.Reader) (any, error) {
	return channel.DoApiRequest(a, c, info, requestBody)
}

func (a *CodexAdaptor) DoResponse(c *gin.Context, resp *http.Response, info *relaycommon.RelayInfo) (any, *types.NewAPIError) {
	resp, body, err := sanitizeResponse(resp, info, a.CredentialProvider)
	if err != nil {
		return nil, types.NewError(errResponseBody, types.ErrorCodeBadResponseBody)
	}
	defer body.Close()
	usage, apiErr := a.Adaptor.DoResponse(c, resp, info)
	return usage, body.responseError(info, apiErr)
}
