// SPDX-License-Identifier: LGPL-3.0-only
// Claude OAuth CLI header values adapted from sub2api (GNU LGPL version 3):
// https://github.com/Wei-Shaw/sub2api/blob/b0d97176144fddc6e860a011bb43e10397650165/backend/internal/pkg/claude/constants.go
// Adaptation: keep the initial OAuth betas and host-owned attempt credentials;
// restore protected headers after channel overrides without changing legacy APIs.
package accountpool

import (
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/relay/channel"
	"github.com/QuantumNous/new-api/relay/channel/claude"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
)

// ClaudeOAuthAdaptor changes only the selected credential and Claude OAuth
// request identity. The ordinary Claude adaptor owns response conversion/usage.
type ClaudeOAuthAdaptor struct {
	claude.Adaptor
	CredentialProvider relaycommon.AccountPoolCredential
}

var (
	_ channel.Adaptor       = (*ClaudeOAuthAdaptor)(nil)
	_ channel.RequestSigner = (*ClaudeOAuthAdaptor)(nil)
)

func (a *ClaudeOAuthAdaptor) GetRequestURL(info *relaycommon.RelayInfo) (string, error) {
	if info == nil || info.ChannelMeta == nil {
		return "", errUnsupportedEndpoint
	}
	switch info.RelayMode {
	case relayconstant.RelayModeUnknown, relayconstant.RelayModeChatCompletions, relayconstant.RelayModeResponses:
	default:
		return "", errUnsupportedEndpoint
	}
	target, err := url.Parse(info.ChannelBaseUrl)
	if err != nil || target.Host == "" || target.User != nil || target.Fragment != "" || (target.Scheme != "http" && target.Scheme != "https") {
		return "", errUnsupportedEndpoint
	}
	target.Path = strings.TrimRight(target.Path, "/") + "/v1/messages"
	target.RawPath = ""
	query := target.Query()
	query.Set("beta", "true")
	target.RawQuery = query.Encode()
	return target.String(), nil
}

func (a *ClaudeOAuthAdaptor) SetupRequestHeader(c *gin.Context, req *http.Header, info *relaycommon.RelayInfo) error {
	if req == nil {
		return errCredentialUnavailable
	}
	if *req == nil {
		*req = make(http.Header)
	}
	clearCredentialHeaders(*req)
	if c == nil || c.Request == nil || info == nil || info.ChannelMeta == nil {
		return errCredentialUnavailable
	}
	channel.SetupApiRequestHeader(info, c, req)
	claude.CommonClaudeHeadersOperation(c, req, info)
	return a.SignUpstreamRequest(c, info, c.Request.Method, nil, *req)
}

func (a *ClaudeOAuthAdaptor) SignUpstreamRequest(c *gin.Context, info *relaycommon.RelayInfo, method string, target *url.URL, header http.Header) error {
	clearCredentialHeaders(header)
	if method != http.MethodPost || header == nil || info == nil {
		return errUnsupportedEndpoint
	}
	switch info.RelayMode {
	case relayconstant.RelayModeUnknown, relayconstant.RelayModeChatCompletions, relayconstant.RelayModeResponses:
	default:
		return errUnsupportedEndpoint
	}
	ctx, err := revalidateCredential(c, info, a.CredentialProvider, "anthropic")
	if err != nil {
		return err
	}
	token, err := a.CredentialProvider.ClaudeAccessToken(ctx)
	token = strings.TrimSpace(token)
	if err != nil || !validCredentialHeaderValue(token) {
		return errCredentialUnavailable
	}
	if c != nil && c.Request != nil {
		header["Anthropic-Beta"] = append(header.Values("anthropic-beta"), c.Request.Header.Values("anthropic-beta")...)
	}
	betas := []string{"oauth-2025-04-20", "claude-code-20250219"}
	seen := map[string]bool{betas[0]: true, betas[1]: true}
	for _, line := range header.Values("anthropic-beta") {
		for beta := range strings.SplitSeq(line, ",") {
			beta = strings.TrimSpace(beta)
			if beta != "" && !seen[beta] {
				betas = append(betas, beta)
				seen[beta] = true
			}
		}
	}
	header.Set("anthropic-beta", strings.Join(betas, ","))
	header.Set("anthropic-version", "2023-06-01")
	header.Set("User-Agent", "claude-cli/"+claudeOAuthCLIVersion+" (external, cli)")
	header.Set("X-App", "cli")
	header.Set("X-Stainless-Lang", "js")
	header.Set("X-Stainless-Package-Version", "0.94.0")
	header.Set("X-Stainless-OS", "Linux")
	header.Set("X-Stainless-Arch", "arm64")
	header.Set("X-Stainless-Runtime", "node")
	header.Set("X-Stainless-Runtime-Version", "v24.3.0")
	header.Set("X-Stainless-Retry-Count", "0")
	header.Set("X-Stainless-Timeout", "600")
	header.Set("Content-Type", "application/json")
	header.Set("Accept", "application/json")
	header.Set("Authorization", "Bearer "+token)
	if target != nil {
		query := target.Query()
		query.Set("beta", "true")
		target.RawQuery = query.Encode()
	}
	return nil
}

func (a *ClaudeOAuthAdaptor) ConvertClaudeRequest(c *gin.Context, info *relaycommon.RelayInfo, request *dto.ClaudeRequest) (any, error) {
	if info == nil || info.ChannelMeta == nil {
		return nil, errUnsupportedEndpoint
	}
	cloned, err := common.DeepCopy(request)
	if err != nil {
		return nil, err
	}
	converted, err := a.Adaptor.ConvertClaudeRequest(c, info, cloned)
	if err != nil {
		return nil, err
	}
	// The legacy adaptor treats zero as unset. OAuth cache-prewarming keeps the
	// client's explicit zero without changing that ordinary-channel contract.
	if request.MaxTokens != nil && *request.MaxTokens == 0 {
		cloned.MaxTokens = common.GetPointer(uint(0))
	}
	return shapeClaudeOAuthRequest(converted)
}

func (a *ClaudeOAuthAdaptor) ConvertOpenAIRequest(c *gin.Context, info *relaycommon.RelayInfo, request *dto.GeneralOpenAIRequest) (any, error) {
	if info == nil || info.ChannelMeta == nil {
		return nil, errUnsupportedEndpoint
	}
	cloned, err := common.DeepCopy(request)
	if err != nil {
		return nil, err
	}
	converted, err := a.Adaptor.ConvertOpenAIRequest(c, info, cloned)
	if err != nil {
		return nil, err
	}
	claudeRequest, ok := converted.(*dto.ClaudeRequest)
	if !ok || claudeRequest == nil {
		return nil, errors.New("account pool Claude conversion failed")
	}
	maxTokens := cloned.MaxCompletionTokens
	if maxTokens == nil {
		maxTokens = cloned.MaxTokens
	}
	if maxTokens != nil && *maxTokens == 0 {
		claudeRequest.MaxTokens = common.GetPointer(uint(0))
	}
	// Cross-protocol conversion has already applied Claude reasoning/defaults.
	// Shape its detached result directly, rather than converting it a second time.
	return shapeClaudeOAuthRequest(claudeRequest)
}

func (a *ClaudeOAuthAdaptor) ConvertOpenAIResponsesRequest(c *gin.Context, info *relaycommon.RelayInfo, request dto.OpenAIResponsesRequest) (any, error) {
	if info == nil || info.ChannelMeta == nil {
		return nil, errUnsupportedEndpoint
	}
	cloned, err := common.DeepCopy(&request)
	if err != nil {
		return nil, err
	}
	converted, err := a.Adaptor.ConvertOpenAIResponsesRequest(c, info, *cloned)
	if err != nil {
		return nil, err
	}
	claudeRequest, ok := converted.(*dto.ClaudeRequest)
	if !ok || claudeRequest == nil {
		return nil, errors.New("account pool Claude conversion failed")
	}
	if cloned.MaxOutputTokens != nil && *cloned.MaxOutputTokens == 0 {
		claudeRequest.MaxTokens = common.GetPointer(uint(0))
	}
	return shapeClaudeOAuthRequest(claudeRequest)
}

func (a *ClaudeOAuthAdaptor) ConvertGeminiRequest(*gin.Context, *relaycommon.RelayInfo, *dto.GeminiChatRequest) (any, error) {
	return nil, errUnsupportedEndpoint
}

func (a *ClaudeOAuthAdaptor) DoRequest(c *gin.Context, info *relaycommon.RelayInfo, requestBody io.Reader) (any, error) {
	// The outer receiver is required: an embedded DoRequest would hide our
	// signer and let header overrides replace the selected Account credential.
	return channel.DoApiRequest(a, c, info, requestBody)
}

func (a *ClaudeOAuthAdaptor) DoResponse(c *gin.Context, resp *http.Response, info *relaycommon.RelayInfo) (any, *types.NewAPIError) {
	resp, body, err := sanitizeResponse(resp, info, a.CredentialProvider)
	if err != nil {
		return nil, types.NewError(errResponseBody, types.ErrorCodeBadResponseBody)
	}
	defer body.Close()
	usage, apiErr := a.Adaptor.DoResponse(c, resp, info)
	return usage, body.responseError(info, apiErr)
}
