package accountpool

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/relay/channel/claude"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestClaudeOAuthUsesOnlySelectedAccountCredential(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/v1/messages", nil)
	c.Request.Header.Set("Authorization", "Bearer synthetic-browser-token")
	c.Request.Header.Set("Cookie", "synthetic-browser-cookie")
	c.Request.Header.Set("anthropic-beta", "structured-outputs-2025-11-13")
	info := &relaycommon.RelayInfo{OriginModelName: "claude-opus-4-8", IsStream: true,
		ChannelMeta: &relaycommon.ChannelMeta{ChannelBaseUrl: "https://api.anthropic.com", ApiKey: "synthetic-unused-channel-key"}}
	adaptor := &ClaudeOAuthAdaptor{AccessToken: "synthetic-selected-access"}
	header := http.Header{"X-Api-Key": {"synthetic-obsolete-key"}, "Cookie": {"synthetic-obsolete-cookie"}}
	require.NoError(t, adaptor.SetupRequestHeader(c, &header, info))
	assert.Equal(t, "Bearer synthetic-selected-access", header.Get("Authorization"))
	assert.Empty(t, header.Get("x-api-key"))
	assert.Empty(t, header.Get("Cookie"))
	assert.Equal(t, "2023-06-01", header.Get("anthropic-version"))
	for _, beta := range []string{"oauth-2025-04-20", "claude-code-20250219", "structured-outputs-2025-11-13"} {
		assert.Contains(t, strings.Split(header.Get("anthropic-beta"), ","), beta)
	}
	assert.Equal(t, "application/json", header.Get("Accept"))
	assert.Equal(t, "application/json", header.Get("Content-Type"))
	assert.Equal(t, "cli", header.Get("X-App"))
	assert.Regexp(t, `^claude-cli/\d+\.\d+\.\d+`, header.Get("User-Agent"))
	address, err := adaptor.GetRequestURL(info)
	require.NoError(t, err)
	assert.Equal(t, "https://api.anthropic.com/v1/messages?beta=true", address)
	missing := &ClaudeOAuthAdaptor{}
	require.Error(t, missing.SetupRequestHeader(c, &header, info))
	assert.Empty(t, header.Get("Authorization"), "a missing selected credential cannot reuse an earlier header")
}

func TestClaudeOAuthIdentityKeepsClientRequestAndInstructions(t *testing.T) {
	for _, system := range []string{`"Project instructions"`, `[{"type":"text","text":"Project instructions","cache_control":{"type":"ephemeral","ttl":"1h"}}]`} {
		t.Run(system, func(t *testing.T) {
			body := `{"model":"claude-opus-4-8","max_tokens":1024,"temperature":0,"stream":false,"system":` + system + `,"tools":[{"name":"lookup","input_schema":{"type":"object","properties":{"z":{"type":"number"},"a":{"type":"string"}}}}],"metadata":{"user_id":"synthetic-session"},"messages":[{"role":"user","content":"hello"}]}`
			var source dto.ClaudeRequest
			require.NoError(t, common.UnmarshalJsonStr(body, &source))
			before, err := common.Marshal(source)
			require.NoError(t, err)
			info := &relaycommon.RelayInfo{OriginModelName: source.Model, Request: &source, ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: source.Model}}
			converted, err := (&ClaudeOAuthAdaptor{}).ConvertClaudeRequest(nil, info, &source)
			require.NoError(t, err)
			upstream, ok := converted.(*dto.ClaudeRequest)
			require.True(t, ok)
			assert.NotSame(t, &source, upstream)
			assert.Equal(t, source.Model, upstream.Model)
			assert.Equal(t, uint(1024), *upstream.MaxTokens)
			assert.Zero(t, *upstream.Temperature)
			assert.False(t, *upstream.Stream)
			assert.Equal(t, source.Tools, upstream.Tools, "tool schema bytes and property ordering survive")
			assert.Equal(t, source.Metadata, upstream.Metadata)
			blocks := upstream.ParseSystem()
			require.GreaterOrEqual(t, len(blocks), 2)
			assert.Contains(t, blocks[0].GetText(), "x-anthropic-billing-header: cc_version=")
			assert.Contains(t, blocks[0].GetText(), "cc_entrypoint=cli")
			assert.Equal(t, "You are Claude Code, Anthropic's official CLI for Claude.", blocks[1].GetText())
			require.Len(t, upstream.Messages, 3)
			instructions, err := upstream.Messages[0].ParseContent()
			require.NoError(t, err)
			require.NotEmpty(t, instructions)
			assert.Equal(t, "[System Instructions]\nProject instructions", instructions[0].GetText())
			if strings.HasPrefix(system, "[") {
				assert.JSONEq(t, `{"type":"ephemeral","ttl":"1h"}`, string(instructions[0].CacheControl))
			}
			assert.Equal(t, source.Messages[0], upstream.Messages[2])
			after, err := common.Marshal(source)
			require.NoError(t, err)
			assert.Equal(t, string(before), string(after), "retry source remains immutable")
			second, err := (&ClaudeOAuthAdaptor{}).ConvertClaudeRequest(nil, info, upstream)
			require.NoError(t, err)
			encoded, err := common.Marshal(second)
			require.NoError(t, err)
			assert.Equal(t, 1, strings.Count(string(encoded), "[System Instructions]"), "identity shaping is idempotent")
		})
	}
}

func TestClaudeOAuthDelegatesNativeResponseUsage(t *testing.T) {
	const body = `{"id":"msg_synthetic","type":"message","role":"assistant","model":"claude-opus-4-8","content":[{"type":"text","text":"hello"}],"stop_reason":"end_turn","usage":{"input_tokens":2,"output_tokens":3,"cache_read_input_tokens":7,"cache_creation_input_tokens":11,"cache_creation":{"ephemeral_5m_input_tokens":4,"ephemeral_1h_input_tokens":7}}}`
	var usages []*dto.Usage
	var wires []string
	for _, oauth := range []bool{false, true} {
		writer := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(writer)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
		info := &relaycommon.RelayInfo{OriginModelName: "claude-opus-4-8", RelayFormat: types.RelayFormatClaude,
			StartTime: time.Now(), ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "claude-opus-4-8"}}
		response := &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}
		var usage any
		var apiErr *types.NewAPIError
		if oauth {
			usage, apiErr = (&ClaudeOAuthAdaptor{}).DoResponse(c, response, info)
		} else {
			usage, apiErr = (&claude.Adaptor{}).DoResponse(c, response, info)
		}
		require.Nil(t, apiErr)
		value, ok := usage.(*dto.Usage)
		require.True(t, ok)
		usages = append(usages, value)
		wires = append(wires, writer.Body.String())
	}
	assert.Equal(t, usages[0], usages[1], "existing Claude usage is authoritative for pool billing")
	assert.Equal(t, wires[0], wires[1])
	assert.Equal(t, 7, usages[1].PromptTokensDetails.CachedTokens)
	assert.Equal(t, 11, usages[1].PromptTokensDetails.CachedCreationTokens)
	assert.Equal(t, 4, usages[1].ClaudeCacheCreation5mTokens)
	assert.Equal(t, 7, usages[1].ClaudeCacheCreation1hTokens)
}
