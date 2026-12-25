package relay

import (
	"bytes"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/internal/egresstest"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestChannelEgressAllowedDestinationAllChannelTypes drives the real adaptor
// URL builder for every channel type registered in constant.ChannelTypeNames.
// A channel type missing from the table fails, so a newly added provider cannot
// silently skip the bound-node host review.
func TestChannelEgressAllowedDestinationAllChannelTypes(t *testing.T) {
	urlCases := map[int]struct {
		baseURL     string
		key         string
		purpose     service.ChannelEgressPurpose
		urls        []string
		noBase      bool
		skipBuilder bool
	}{
		constant.ChannelTypeOpenAI:         {urls: []string{"https://api.openai.com/v1/chat/completions"}},
		constant.ChannelTypeMidjourney:     {urls: []string{"https://oa.api2d.net/mj/submit/imagine"}},
		constant.ChannelTypeAzure:          {baseURL: "https://example.openai.azure.com", urls: []string{"https://example.openai.azure.com/openai/deployments/dep/chat/completions?api-version=2024-02-01"}},
		constant.ChannelTypeOllama:         {baseURL: "https://ollama.example.com", urls: []string{"https://ollama.example.com/api/chat"}},
		constant.ChannelTypeMidjourneyPlus: {urls: []string{"https://api.openai-sb.com/v1/chat/completions"}},
		constant.ChannelTypeOpenAIMax:      {urls: []string{"https://api.openaimax.com/v1/chat/completions"}},
		constant.ChannelTypeOhMyGPT:        {urls: []string{"https://api.ohmygpt.com/v1/chat/completions"}},
		constant.ChannelTypeCustom:         {baseURL: "https://custom.example.com", urls: []string{"https://custom.example.com/v1/chat/completions"}},
		constant.ChannelTypeAILS:           {urls: []string{"https://api.caipacity.com/v1/chat/completions"}},
		constant.ChannelTypeAIProxy:        {urls: []string{"https://api.aiproxy.io/v1/chat/completions"}},
		constant.ChannelTypePaLM:           {baseURL: "https://generativelanguage.googleapis.com", urls: []string{"https://generativelanguage.googleapis.com/v1beta2/models/chat-bison-001:generateMessage"}},
		constant.ChannelTypeAPI2GPT:        {urls: []string{"https://api.api2gpt.com/v1/chat/completions"}},
		constant.ChannelTypeAIGC2D:         {urls: []string{"https://api.aigc2d.com/v1/chat/completions"}},
		constant.ChannelTypeAnthropic:      {urls: []string{"https://api.anthropic.com/v1/messages"}},
		constant.ChannelTypeBaidu:          {key: "client|secret", purpose: service.ChannelEgressCredential, skipBuilder: true, urls: []string{"https://aip.baidubce.com/oauth/2.0/token?grant_type=client_credentials"}},
		constant.ChannelTypeZhipu:          {urls: []string{"https://open.bigmodel.cn/api/paas/v4/chat/completions"}},
		constant.ChannelTypeAli:            {urls: []string{"https://dashscope.aliyuncs.com/compatible-mode/v1/chat/completions"}},
		constant.ChannelTypeXunfei:         {noBase: true, purpose: service.ChannelEgressWebSocket, urls: []string{"wss://spark-api.xf-yun.com/v4.0/chat"}},
		constant.ChannelType360:            {urls: []string{"https://api.360.cn/v1/chat/completions"}},
		constant.ChannelTypeOpenRouter:     {urls: []string{"https://openrouter.ai/api/v1/chat/completions"}},
		constant.ChannelTypeAIProxyLibrary: {urls: []string{"https://api.aiproxy.io/v1/chat/completions"}},
		constant.ChannelTypeFastGPT:        {urls: []string{"https://fastgpt.run/api/openapi/v1/chat/completions"}},
		constant.ChannelTypeTencent:        {urls: []string{"https://tokenhub.tencentmaas.com/v1/chat/completions"}},
		constant.ChannelTypeGemini:         {urls: []string{"https://generativelanguage.googleapis.com/v1beta/models/gemini-2.0-flash:generateContent"}},
		constant.ChannelTypeMoonshot:       {urls: []string{"https://api.moonshot.cn/v1/messages"}},
		constant.ChannelTypeZhipu_v4:       {urls: []string{"https://open.bigmodel.cn/api/paas/v4/chat/completions"}},
		constant.ChannelTypePerplexity:     {urls: []string{"https://api.perplexity.ai/sonar/chat/completions"}},
		constant.ChannelTypeLingYiWanWu:    {urls: []string{"https://api.lingyiwanwu.com/v1/chat/completions"}},
		constant.ChannelTypeAws:            {noBase: true, key: "ak|sk|us-west-2", urls: []string{"https://bedrock-runtime.us-west-2.amazonaws.com/model/us.anthropic.claude-3-5-sonnet-20240620-v1%3A0/invoke"}},
		constant.ChannelTypeCohere:         {urls: []string{"https://api.cohere.ai/v2/chat"}},
		constant.ChannelTypeMiniMax:        {urls: []string{"https://api.minimax.chat/v1/chat/completions"}},
		constant.ChannelTypeSunoAPI:        {baseURL: "https://api.openai.com", urls: []string{"https://api.openai.com/v1/chat/completions"}},
		constant.ChannelTypeDify:           {urls: []string{"https://api.dify.ai/v1/chat-messages"}},
		constant.ChannelTypeJina:           {skipBuilder: true, urls: []string{"https://api.jina.ai/v1/embeddings"}},
		constant.ChannelCloudflare:         {baseURL: "https://api.cloudflare.com", urls: []string{"https://api.cloudflare.com/client/v4/accounts/acc/ai/v1/chat/completions"}},
		constant.ChannelTypeSiliconFlow:    {urls: []string{"https://api.siliconflow.cn/v1/chat/completions"}},
		constant.ChannelTypeVertexAi:       {noBase: true, urls: []string{"https://us-central1-aiplatform.googleapis.com/v1/projects/project/locations/us-central1/publishers/google/models/gemini-2.0-flash:generateContent"}},
		constant.ChannelTypeMistral:        {urls: []string{"https://api.mistral.ai/v1/chat/completions"}},
		constant.ChannelTypeDeepSeek:       {urls: []string{"https://api.deepseek.com/chat/completions"}},
		constant.ChannelTypeMokaAI:         {urls: []string{"https://api.moka.ai/v1/chat/completions"}},
		constant.ChannelTypeVolcEngine:     {purpose: service.ChannelEgressWebSocket, urls: []string{"wss://openspeech.bytedance.com/v1/tts"}},
		constant.ChannelTypeBaiduV2:        {urls: []string{"https://qianfan.baidubce.com/v2/chat/completions"}},
		constant.ChannelTypeXinference:     {baseURL: "https://xinference.example.com", urls: []string{"https://xinference.example.com/v1/chat/completions"}},
		constant.ChannelTypeXai:            {urls: []string{"https://api.x.ai/v1/chat/completions"}},
		constant.ChannelTypeCoze:           {urls: []string{"https://api.coze.cn/v1/chat/completions"}},
		constant.ChannelTypeKling:          {urls: []string{"https://api.klingai.com/v1/videos/text2video"}},
		constant.ChannelTypeJimeng:         {urls: []string{"https://visual.volcengineapi.com/v1/chat/completions"}},
		constant.ChannelTypeVidu:           {urls: []string{"https://api.vidu.cn/v1/videos/generations"}},
		constant.ChannelTypeSubmodel:       {urls: []string{"https://llm.submodel.ai/v1/chat/completions"}},
		constant.ChannelTypeDoubaoVideo:    {urls: []string{"https://ark.cn-beijing.volces.com/v1/contents/generations/tasks"}},
		constant.ChannelTypeSora:           {urls: []string{"https://api.openai.com/v1/video/generations/jobs"}},
		constant.ChannelTypeReplicate:      {urls: []string{"https://api.replicate.com/v1/models/model/predictions"}},
		constant.ChannelTypeCodex:          {skipBuilder: true, urls: []string{"https://chatgpt.com/v1/responses"}},
		constant.ChannelTypeAdvancedCustom: {baseURL: "https://custom.example.com", skipBuilder: true, urls: []string{"https://custom.example.com/v1/chat/completions"}},
		constant.ChannelTypeSub2API:        {baseURL: "https://sub2api.example.com", urls: []string{"https://sub2api.example.com/v1/chat/completions"}},
		constant.ChannelTypeNewAPI:         {baseURL: "https://newapi.example.com", urls: []string{"https://newapi.example.com/v1/chat/completions"}},
		constant.ChannelTypeTaskPlugin:     {baseURL: "https://plugin.example.com", urls: []string{"https://plugin.example.com/v1/chat/completions"}},
		constant.ChannelTypeVLLM:           {baseURL: "https://vllm.example.com", skipBuilder: true, urls: []string{"https://vllm.example.com/v1/chat/completions"}},
		constant.ChannelTypeSGLang:         {baseURL: "https://sglang.example.com", skipBuilder: true, urls: []string{"https://sglang.example.com/v1/chat/completions"}},
	}
	var missing []int
	for channelType := range constant.ChannelTypeNames {
		if channelType == constant.ChannelTypeUnknown {
			continue
		}
		if _, ok := urlCases[channelType]; !ok {
			missing = append(missing, channelType)
		}
	}
	sort.Ints(missing)
	require.Empty(t, missing, "ChannelTypeNames entries must be reviewed in urlCases")

	channelTypes := make([]int, 0, len(urlCases))
	for channelType := range urlCases {
		channelTypes = append(channelTypes, channelType)
	}
	sort.Ints(channelTypes)
	for _, channelType := range channelTypes {
		tc := urlCases[channelType]
		t.Run(constant.ChannelTypeNames[channelType], func(t *testing.T) {
			baseURL := tc.baseURL
			if baseURL == "" && !tc.noBase {
				baseURL = constant.GetChannelBaseURL(channelType)
			}
			options := egresstest.EntryOptions{
				ChannelType: channelType,
				BaseURL:     baseURL,
				NoBaseURL:   tc.noBase,
				Key:         tc.key,
				Models:      "model-alias",
			}
			if baseURL != "" {
				options.Settings = func(settings *dto.ChannelSettings) {
					settings.BaseURLs = []string{baseURL}
				}
			}
			fixture := egresstest.SetupEntryFixture(t, options)
			apiType, _ := common.ChannelType2APIType(channelType)
			purpose := tc.purpose
			if purpose == "" {
				purpose = service.ChannelEgressRelayRequest
			}
			info := &relaycommon.RelayInfo{
				RelayMode:      relayconstant.RelayModeChatCompletions,
				RequestURLPath: "/v1/chat/completions",
				ChannelMeta: &relaycommon.ChannelMeta{
					ChannelType:       channelType,
					ChannelId:         fixture.Channel.Id,
					ApiType:           apiType,
					ApiKey:            fixture.Channel.Key,
					ChannelBaseUrl:    baseURL,
					ChannelSetting:    fixture.Settings,
					UpstreamModelName: "model-alias",
				},
			}
			switch channelType {
			case constant.ChannelTypeAzure:
				info.ApiVersion = "2024-02-01"
			case constant.ChannelCloudflare:
				info.ApiVersion = "acc"
			case constant.ChannelTypeVertexAi:
				info.ApiVersion = "us-central1"
				info.ChannelOtherSettings.VertexKeyType = dto.VertexKeyTypeAPIKey
				info.ChannelOtherSettings.VertexProjectID = "project"
			}
			if adaptor := GetAdaptor(apiType); adaptor != nil && !tc.skipBuilder {
				adaptor.Init(info)
				built, err := adaptor.GetRequestURL(info)
				require.NoError(t, err, constant.ChannelTypeNames[channelType])
				if built != "" {
					if strings.HasPrefix(built, "/") {
						built = baseURL + built
					}
					assertAllowed(t, fixture.Channel.Id, fixture.Settings, purpose, built,
						"%s adaptor built URL", constant.ChannelTypeNames[channelType])
				}
			}
			for _, candidate := range tc.urls {
				assertAllowed(t, fixture.Channel.Id, fixture.Settings, purpose, candidate,
					"%s supported URL", constant.ChannelTypeNames[channelType])
			}
		})
	}
}

// TestChannelEgressDefaultHostPolicies pins the adapter-specific conditions
// under which a channel may reach a host it constructs itself, and rejects
// prefix domains, other regions, wrong ports and non-HTTPS schemes.
func TestChannelEgressDefaultHostPolicies(t *testing.T) {
	cases := []struct {
		name     string
		channel  int
		baseURL  string
		noBase   bool
		key      string
		purpose  service.ChannelEgressPurpose
		allowed  []string
		rejected []string
	}{
		{
			name:    "AWS Mantle uses only key regions and needs no custom base",
			channel: constant.ChannelTypeAws, noBase: true, key: "ak|sk|us-west-2\nak2|sk2|eu-central-1",
			purpose: service.ChannelEgressRelayRequest,
			allowed: []string{"https://bedrock-mantle.us-west-2.api.aws/v1/anthropic", "https://bedrock-mantle.eu-central-1.api.aws/v1/anthropic"},
			rejected: []string{
				"https://bedrock-mantle.ap-southeast-1.api.aws/v1/anthropic",
				"https://bedrock-mantle.us-west-2.api.aws.evil.com/v1/anthropic",
				"https://bedrock-mantle.us-west-2.api.aws:8443/v1/anthropic",
				"http://bedrock-mantle.us-west-2.api.aws/v1/anthropic",
				"https://user@bedrock-mantle.us-west-2.api.aws/v1/anthropic",
			},
		},
		{
			name:    "Vertex relay accepts regional and multi-region hosts",
			channel: constant.ChannelTypeVertexAi, noBase: true,
			purpose: service.ChannelEgressRelayRequest,
			allowed: []string{
				"https://us-central1-aiplatform.googleapis.com/v1/x",
				"https://aiplatform.googleapis.com/v1/x",
				"https://aiplatform.us.rep.googleapis.com/v1/x",
				"https://aiplatform.eu.rep.googleapis.com/v1/x",
			},
			rejected: []string{
				"https://evil-aiplatform.googleapis.com/v1/x",
				"https://us-central1-aiplatform.googleapis.com.evil.com/v1/x",
				"https://us-central1-aiplatform.googleapis.com:8443/v1/x",
				"http://aiplatform.googleapis.com/v1/x",
				"https://user@aiplatform.googleapis.com/v1/x",
			},
		},
		{
			name:    "Tencent TokenHub needs an empty or explicitly default base",
			channel: constant.ChannelTypeTencent, noBase: true,
			purpose: service.ChannelEgressRelayRequest,
			allowed: []string{"https://tokenhub.tencentmaas.com/v1/chat/completions"},
			rejected: []string{
				"https://tokenhub.tencentmaas.com.evil.com/v1/chat/completions",
				"https://tokenhub.tencentmaas.com:8443/v1/chat/completions",
			},
		},
		{
			name:    "Volcengine TTS needs the default base saved explicitly",
			channel: constant.ChannelTypeVolcEngine,
			baseURL: constant.GetChannelBaseURL(constant.ChannelTypeVolcEngine),
			purpose: service.ChannelEgressWebSocket,
			allowed: []string{"wss://openspeech.bytedance.com/v1/tts"},
			rejected: []string{
				"https://openspeech.bytedance.com/v1/tts",
				"http://openspeech.bytedance.com/v1/tts",
				"wss://openspeech.bytedance.com.evil.com/v1/tts",
				"wss://openspeech.bytedance.com:8443/v1/tts",
			},
		},
		{
			name:    "Xunfei websocket always uses its spark host",
			channel: constant.ChannelTypeXunfei, noBase: true,
			purpose: service.ChannelEgressWebSocket,
			allowed: []string{"wss://spark-api.xf-yun.com/v4.0/chat"},
			rejected: []string{
				"wss://spark-api.xf-yun.com.evil.com/v4.0/chat",
				"wss://spark-api.xf-yun.com:8443/v4.0/chat",
				"https://spark-api.xf-yun.com/v4.0/chat",
				"http://spark-api.xf-yun.com/v4.0/chat",
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			options := egresstest.EntryOptions{ChannelType: tc.channel, BaseURL: tc.baseURL, NoBaseURL: tc.noBase, Key: tc.key}
			if tc.baseURL != "" {
				options.Settings = func(settings *dto.ChannelSettings) {
					settings.BaseURLs = []string{tc.baseURL}
				}
			}
			fixture := egresstest.SetupEntryFixture(t, options)
			for _, raw := range tc.allowed {
				assertAllowed(t, fixture.Channel.Id, fixture.Settings, tc.purpose, raw, "must allow")
			}
			for _, raw := range tc.rejected {
				parsed, err := url.Parse(raw)
				require.NoError(t, err)
				assert.False(t, service.NodeEgressAllowedDestinationForTest(fixture.Channel.Id, fixture.Settings, tc.purpose, "POST", raw, parsed.Host),
					"%s must reject %s", tc.name, raw)
			}
		})
	}
}

func assertAllowed(t *testing.T, channelID int, settings dto.ChannelSettings, purpose service.ChannelEgressPurpose, raw, msg string, args ...any) {
	t.Helper()
	parsed, err := url.Parse(raw)
	require.NoError(t, err)
	assert.Truef(t, service.NodeEgressAllowedDestinationForTest(channelID, settings, purpose, "POST", raw, parsed.Host), msg+": %s", append([]any{raw}, args...)...)
}

// TestChannelEgressAWSRegionsFollowCurrentKeys proves that republishing the
// runtime snapshot always derives Bedrock regions from the database: clearing
// the key or switching regions immediately revokes the old host.
func TestChannelEgressAWSRegionsFollowCurrentKeys(t *testing.T) {
	fixture := egresstest.SetupEntryFixture(t, egresstest.EntryOptions{
		ChannelType: constant.ChannelTypeAws,
		NoBaseURL:   true,
		Key:         "first-key|first-secret|us-west-2",
	})
	usWest := "https://bedrock-runtime.us-west-2.amazonaws.com/model/us.anthropic.claude-3-5-sonnet-20240620-v1%3A0/invoke"
	euCentral := "https://bedrock-runtime.eu-central-1.amazonaws.com/model/us.anthropic.claude-3-5-sonnet-20240620-v1%3A0/invoke"
	mantleUS := "https://bedrock-mantle.us-west-2.api.aws/anthropic/v1/messages"
	mantleEU := "https://bedrock-mantle.eu-central-1.api.aws/anthropic/v1/messages"
	check := func(t *testing.T, wantUS, wantEU bool) {
		t.Helper()
		assertAllowedWithExpected(t, fixture.Channel.Id, fixture.Settings, service.ChannelEgressRelayRequest, usWest, wantUS)
		assertAllowedWithExpected(t, fixture.Channel.Id, fixture.Settings, service.ChannelEgressRelayRequest, euCentral, wantEU)
		assertAllowedWithExpected(t, fixture.Channel.Id, fixture.Settings, service.ChannelEgressRelayRequest, mantleUS, wantUS)
		assertAllowedWithExpected(t, fixture.Channel.Id, fixture.Settings, service.ChannelEgressRelayRequest, mantleEU, wantEU)
	}
	check(t, true, false)

	require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", fixture.Channel.Id).Update("key", "second-key|second-secret|eu-central-1").Error)
	require.NoError(t, service.NodeEgressRepublishForTest(t.Context()))
	check(t, false, true)

	require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", fixture.Channel.Id).Update("key", "").Error)
	require.NoError(t, service.NodeEgressRepublishForTest(t.Context()))
	check(t, false, false)
}

func assertAllowedWithExpected(t *testing.T, channelID int, settings dto.ChannelSettings, purpose service.ChannelEgressPurpose, raw string, want bool) {
	t.Helper()
	parsed, err := url.Parse(raw)
	require.NoError(t, err)
	assert.Equal(t, want, service.NodeEgressAllowedDestinationForTest(channelID, settings, purpose, "POST", raw, parsed.Host), raw)
}

// TestChannelEgressRoundTripDoesNotMutateCallerRequest proves the sender copies
// a body-less-GetBody request and rejects an oversized body before the bound
// node makes any upstream call.
func TestChannelEgressRoundTripDoesNotMutateCallerRequest(t *testing.T) {
	fixture := egresstest.SetupEntryFixture(t, egresstest.EntryOptions{
		ChannelType: constant.ChannelTypeOpenAI,
		BaseURL:     "https://api.openai.com",
		Key:         "sk-egress",
	})
	build := func(body []byte) *http.Request {
		req, err := http.NewRequest(http.MethodPost, "https://api.openai.com/v1/chat/completions", bytes.NewReader(body))
		require.NoError(t, err)
		req.GetBody = nil
		req.ContentLength = int64(len(body))
		return req
	}

	req := build([]byte(`{"model":"gpt-4.1","messages":[{"role":"user","content":"hi"}]}`))
	resp, err := service.NodeEgressRoundTripForTest(fixture.Channel.Id, fixture.Settings, service.ChannelEgressRelayRequest, req)
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	assert.Nil(t, req.GetBody, "RoundTrip must not mutate the caller's GetBody")
	assert.Contains(t, fixture.UpstreamBody.Load(), `"content":"hi"`)
	fixture.RequireEgressSuccess()

	fixture.UpstreamHits.Store(0)
	fixture.LocalDirect.Store(0)
	oversized := bytes.Repeat([]byte("x"), int(nodeEgressRequestLimitForTest())+1)
	big := build(oversized)
	_, err = service.NodeEgressRoundTripForTest(fixture.Channel.Id, fixture.Settings, service.ChannelEgressRelayRequest, big)
	require.Error(t, err)
	assert.Nil(t, big.GetBody)
	assert.Zero(t, fixture.UpstreamHits.Load(), "an oversized body must not reach the bound node")
	require.Zero(t, fixture.LocalDirect.Load())
}

func nodeEgressRequestLimitForTest() int64 {
	mb := constant.MaxRequestBodyMB
	if mb <= 0 {
		return 16 << 20
	}
	return int64(min(mb, 16)) << 20
}
