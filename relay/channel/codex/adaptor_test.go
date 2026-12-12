package codex

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/gin-gonic/gin"
	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type codexCredentialTestProvider func(context.Context) (*OAuthKey, error)

func (provider codexCredentialTestProvider) CodexCredential(ctx context.Context) (*OAuthKey, error) {
	return provider(ctx)
}

func TestCodexCredentialSourcePreservesRequestContract(t *testing.T) {
	for _, tc := range []struct {
		name       string
		mode       int
		stream     bool
		accept     string
		beta       string
		originator string
		path       string
		wantAccept string
	}{
		{name: "responses defaults", mode: relayconstant.RelayModeResponses, path: "/backend-api/codex/responses", wantAccept: "application/json"},
		{name: "stream forces event stream", mode: relayconstant.RelayModeResponses, stream: true, accept: "text/plain", path: "/backend-api/codex/responses", wantAccept: "text/event-stream"},
		{name: "compact preserves explicit headers", mode: relayconstant.RelayModeResponsesCompact, accept: "application/custom", beta: "explicit-beta", originator: "explicit-originator", path: "/backend-api/codex/responses/compact", wantAccept: "application/custom"},
		{name: "alpha search", mode: relayconstant.RelayModeAlphaSearch, path: "/backend-api/codex/alpha/search", wantAccept: "application/json"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/responses", nil)
			c.Request.Header.Set("Content-Type", "application/json; charset=utf-8")
			c.Request.Header.Set("Accept", tc.accept)
			c.Request.Header.Set("Authorization", "Bearer synthetic-client-must-not-forward")
			info := &relaycommon.RelayInfo{
				ChannelMeta: &relaycommon.ChannelMeta{
					ChannelType: constant.ChannelTypeCodex, ChannelBaseUrl: "https://chatgpt.com/prefix",
					ApiKey: ` {"access_token":" synthetic-codex-access ","account_id":" synthetic-codex-account ","refresh_token":"synthetic-refresh-never-forward","id_token":"synthetic-id-never-forward"} `,
				},
				RelayMode: tc.mode, IsStream: tc.stream,
			}
			beta, originator := tc.beta, tc.originator
			if beta == "" {
				beta = "responses=experimental"
			}
			if originator == "" {
				originator = "codex_cli_rs"
			}
			want := http.Header{
				"Authorization":      {"Bearer synthetic-codex-access"},
				"Chatgpt-Account-Id": {"synthetic-codex-account"},
				"Openai-Beta":        {beta},
				"Originator":         {originator},
				"Content-Type":       {"application/json"},
				"Accept":             {tc.wantAccept},
			}
			for _, typed := range []bool{false, true} {
				adaptor := &Adaptor{}
				if typed {
					info.ApiKey = "not-a-json-channel-key"
					adaptor.CredentialProvider = codexCredentialTestProvider(func(ctx context.Context) (*OAuthKey, error) {
						assert.Same(t, c.Request.Context(), ctx)
						return &OAuthKey{AccessToken: " synthetic-codex-access ", AccountID: " synthetic-codex-account ", RefreshToken: "synthetic-refresh-never-forward"}, nil
					})
				}
				headers := http.Header{}
				if tc.beta != "" {
					headers.Set("OpenAI-Beta", tc.beta)
				}
				if tc.originator != "" {
					headers.Set("originator", tc.originator)
				}
				require.NoError(t, adaptor.SetupRequestHeader(c, &headers, info))
				assert.Equal(t, want, headers, "typed=%t", typed)
				address, err := adaptor.GetRequestURL(info)
				require.NoError(t, err)
				assert.Equal(t, "https://chatgpt.com/prefix"+tc.path, address)
			}
		})
	}
}

func TestCodexCredentialProviderFailureNeverFallsBackToChannelKey(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/responses", nil)
	info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{
		ApiKey: `{"access_token":"synthetic-fallback-not-authorized","account_id":"synthetic-account"}`,
	}}
	failure := errors.New("account credential is unavailable")
	for _, tc := range []struct {
		name string
		key  *OAuthKey
		err  error
		want string
	}{
		{name: "provider failure", err: failure, want: failure.Error()},
		{name: "missing credential", want: "codex channel: empty oauth key"},
		{name: "missing access", key: &OAuthKey{AccountID: "synthetic-account"}, want: "codex channel: access_token is required"},
		{name: "missing account", key: &OAuthKey{AccessToken: "synthetic-access"}, want: "codex channel: account_id is required"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			adaptor := &Adaptor{CredentialProvider: codexCredentialTestProvider(func(context.Context) (*OAuthKey, error) { return tc.key, tc.err })}
			headers := http.Header{}
			require.EqualError(t, adaptor.SetupRequestHeader(c, &headers, info), tc.want)
			assert.Empty(t, headers.Get("Authorization"))
		})
	}
}

func TestGetRequestURLAlphaSearch(t *testing.T) {
	adaptor := &Adaptor{}
	info := &relaycommon.RelayInfo{
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelType:    constant.ChannelTypeCodex,
			ChannelBaseUrl: "https://chatgpt.com",
		},
		RelayMode: relayconstant.RelayModeAlphaSearch,
	}

	url, err := adaptor.GetRequestURL(info)
	require.NoError(t, err)
	assert.Equal(t, "https://chatgpt.com/backend-api/codex/alpha/search", url)
}

// The Codex backend rejects these fields, so the adaptor clears them rather
// than forwarding what the client sent.
func TestConvertOpenAIResponsesRequestDropsPenalties(t *testing.T) {
	adaptor := &Adaptor{}
	info := &relaycommon.RelayInfo{
		ChannelMeta: &relaycommon.ChannelMeta{ChannelType: constant.ChannelTypeCodex},
		RelayMode:   relayconstant.RelayModeResponses,
	}

	converted, err := adaptor.ConvertOpenAIResponsesRequest(nil, info, dto.OpenAIResponsesRequest{
		Model:            "gpt-5-codex",
		Input:            json.RawMessage(`"hello"`),
		MaxOutputTokens:  lo.ToPtr(uint(128)),
		Temperature:      lo.ToPtr(1.0),
		FrequencyPenalty: json.RawMessage(`1.5`),
		PresencePenalty:  json.RawMessage(`1.5`),
	})
	require.NoError(t, err)

	request, ok := converted.(dto.OpenAIResponsesRequest)
	require.True(t, ok)
	assert.Nil(t, request.MaxOutputTokens)
	assert.Nil(t, request.Temperature)
	assert.Nil(t, request.FrequencyPenalty)
	assert.Nil(t, request.PresencePenalty)
}
