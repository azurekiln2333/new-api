package relay

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/QuantumNous/new-api/tokenkit"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The optional estimation method also compiles on the baseline. Exact metadata
// joins the real request text; observing its calls proves whether that work ran.
type countedPromptRequest struct {
	dto.GeneralOpenAIRequest
	counts int
}

func (r *countedPromptRequest) GetTokenCountMeta() *types.TokenCountMeta {
	r.counts++
	return r.GeneralOpenAIRequest.GetTokenCountMeta()
}

func (r *countedPromptRequest) GetTokenCountMetaForEstimation() *types.TokenCountMeta {
	return &types.TokenCountMeta{MessagesCount: len(r.Messages)}
}

type promptReservation struct {
	quota int
}

func (s *promptReservation) Settle(int) error                    { return nil }
func (s *promptReservation) Refund(*gin.Context)                 {}
func (s *promptReservation) NeedsRefund() bool                   { return false }
func (s *promptReservation) GetPreConsumedQuota() int            { return s.quota }
func (s *promptReservation) Reserve(quota int) error             { s.quota = quota; return nil }
func (s *promptReservation) ReserveBeforeSubmit(quota int) error { s.quota = quota; return nil }

func promptBillingFixture(t testing.TB, body []byte, request dto.Request) (*gin.Context, *relaycommon.RelayInfo) {
	t.Helper()
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")
	common.SetContextKey(c, constant.ContextKeyOriginalModel, "gpt-4o")
	storage, err := common.CreateBodyStorage(body)
	require.NoError(t, err)
	c.Set(common.KeyBodyStorage, storage)
	t.Cleanup(func() { common.CleanupBodyStorage(c) })
	return c, &relaycommon.RelayInfo{
		Request: request, RelayFormat: types.RelayFormatOpenAI, OriginModelName: "r7-fixture",
		ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "gpt-4o"},
		UserGroup:   "default", UsingGroup: "default",
		UserSetting: dto.UserSetting{AcceptUnsetRatioModel: true}, Billing: &promptReservation{},
		StreamStatus: relaycommon.NewStreamStatus(),
	}
}

func configurePromptBillingFixture(t testing.TB) {
	t.Helper()
	previousMode := gin.Mode()
	gin.SetMode(gin.TestMode)
	t.Cleanup(func() { gin.SetMode(previousMode) })
	saved := map[string]string{}
	require.NoError(t, config.GlobalConfig.SaveToDB(func(key, value string) error {
		saved[key] = value
		return nil
	}))
	t.Cleanup(func() { require.NoError(t, config.GlobalConfig.LoadFromDB(saved)) })
	require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{
		"billing_setting.billing_mode":         `{"r7-fixture":"tiered_expr"}`,
		"billing_setting.billing_expr":         `{"r7-fixture":"tier(\"base\", p * 2)"}`,
		"group_ratio_setting.group_ratio":      `{"default":1}`,
		"quota_setting.pre_consume_multiplier": "1",
	}))
}

func TestPrepareRequestBillingLazyPromptAccounting(t *testing.T) {
	configurePromptBillingFixture(t)
	previous := constant.CountToken
	constant.CountToken = true
	t.Cleanup(func() { constant.CountToken = previous })
	body := []byte(`{"model":"gpt-4o","messages":[{"role":"user","content":"hello from the accounting fixture"}]}`)
	for _, upstreamUsage := range []bool{true, false} {
		name := "missing usage counts once"
		if upstreamUsage {
			name = "native usage skips exact count"
		}
		t.Run(name, func(t *testing.T) {
			request := &countedPromptRequest{}
			require.NoError(t, common.Unmarshal(body, &request.GeneralOpenAIRequest))
			c, info := promptBillingFixture(t, body, request)
			exact, err := service.CountRequestToken(c, request.GeneralOpenAIRequest.GetTokenCountMeta(), info)
			require.NoError(t, err)
			require.Nil(t, PrepareRequestBilling(c, info))
			assert.Zero(t, request.counts, "reservation must not join/tokenize the prompt")
			assert.Greater(t, info.Billing.GetPreConsumedQuota(), exact)
			accumulator := service.NewResponsesUsageAccumulator(info)
			terminal := &dto.OpenAIResponsesResponse{}
			if upstreamUsage {
				terminal.Usage = &dto.Usage{InputTokens: 3, OutputTokens: 2, TotalTokens: 5}
			}
			accumulator.Observe(&dto.ResponsesStreamResponse{Type: "response.completed", Response: terminal}, nil)
			usage := accumulator.Finish()
			if upstreamUsage {
				assert.Equal(t, 3, usage.PromptTokens)
				assert.Zero(t, request.counts)
			} else {
				assert.Equal(t, exact, usage.PromptTokens, "the byte reservation is never billable usage")
				info.RetryIndex++
				assert.Equal(t, exact, info.GetEstimatePromptTokens())
				assert.Equal(t, exact, accumulator.Finish().PromptTokens)
				assert.Equal(t, 1, request.counts)
			}
		})
	}
}

// The same source runs on the base and candidate with ten distinct histories.
// Construction and parsing stay outside the measured reservation path.
func BenchmarkLongContextPrepareRequestBillingPrompt(b *testing.B) {
	configurePromptBillingFixture(b)
	previous := constant.CountToken
	constant.CountToken = true
	b.Cleanup(func() { constant.CountToken = previous })
	for _, size := range []int{256, 2500000} {
		name := "short"
		if size > 256 {
			name = "2500000_bytes"
		}
		b.Run(name, func(b *testing.B) {
			contexts := make([]*gin.Context, 10)
			infos := make([]*relaycommon.RelayInfo, 10)
			for i := range contexts {
				prefix := `{"model":"gpt-4o","messages":[{"role":"user","content":"` + string(rune('A'+i))
				suffix := `"}]}`
				text := strings.Repeat(" abc", size/4+1)
				body := []byte(prefix + text[:size-len(prefix)-len(suffix)] + suffix)
				request := &dto.GeneralOpenAIRequest{}
				require.NoError(b, common.Unmarshal(body, request))
				contexts[i], infos[i] = promptBillingFixture(b, body, request)
			}
			b.ReportAllocs()
			b.SetBytes(int64(size))
			tokens := tokenkit.Count("gpt-4o", infos[0].Request.GetTokenCountMeta().CombineText)
			b.ResetTimer()
			for i := range b.N {
				info := *infos[i%len(infos)]
				info.Billing = &promptReservation{}
				info.TokenCountMeta = relaycommon.TokenCountMeta{}
				if apiErr := PrepareRequestBilling(contexts[i%len(contexts)], &info); apiErr != nil {
					b.Fatal(apiErr)
				}
			}
			b.ReportMetric(float64(tokens), "tokens/op")
		})
	}
}

// Exercise the lazy fallback only. Ten distinct short tails share a conversation
// or edit its middle while retaining the same model, actor and leading text.
func BenchmarkLongContextMissingUsage(b *testing.B) {
	previousMode := gin.Mode()
	gin.SetMode(gin.TestMode)
	b.Cleanup(func() { gin.SetMode(previousMode) })
	previous := constant.CountToken
	constant.CountToken = true
	b.Cleanup(func() { constant.CountToken = previous })
	for _, tc := range []struct {
		name    string
		size    int
		rewrite bool
	}{
		{"short", 256, false}, {"append", 2500000, false}, {"grow", 2500000, false}, {"interleaved", 2500000, false}, {"rewrite", 2500000, true},
	} {
		b.Run(tc.name, func(b *testing.B) {
			var contexts [10]*gin.Context
			var infos [10]*relaycommon.RelayInfo
			var expected [10]int
			for i := range contexts {
				prefix := `{"model":"gpt-4o","messages":[{"role":"user","content":"`
				suffix := `"},{"role":"assistant","content":"reply"},{"role":"user","content":"turn ` + string(rune('A'+i)) + `"}]}`
				text := strings.Repeat(" abc", tc.size/4+1)
				history := text[:tc.size-len(prefix)-len(suffix)]
				if tc.name == "grow" {
					suffix = strings.Repeat(`"},{"role":"assistant","content":"reply"},{"role":"user","content":"next`, i) + suffix
				}
				body := []byte(prefix + history + suffix)
				if tc.rewrite {
					body[len(body)/2] = byte('A' + i)
				}
				req := &dto.GeneralOpenAIRequest{}
				require.NoError(b, common.Unmarshal(body, req))
				c, info := promptBillingFixture(b, body, req)
				info.UserId, info.TokenId = 7, 11
				if tc.name == "interleaved" {
					info.UserId += i % 2
				}
				contexts[i], infos[i] = c, info
				n, err := service.CountRequestToken(c, req.GetTokenCountMeta(), info)
				require.NoError(b, err)
				expected[i] = n
				if tc.size > 256 && (n < 600000 || n > 650000) {
					b.Fatalf("long fixture tokens=%d, want 600000..650000", n)
				}
			}
			b.ReportAllocs()
			b.SetBytes(int64(tc.size))
			b.ResetTimer()
			for i := range b.N {
				index := i % len(contexts)
				info := *infos[index]
				if _, _, err := service.PrepareRequestTokenEstimate(contexts[index], &info); err != nil {
					b.Fatal(err)
				}
				if n := info.GetEstimatePromptTokens(); n != expected[index] {
					b.Fatalf("got %d tokens, want %d", n, expected[index])
				}
			}
			b.ReportMetric(float64(expected[0]), "tokens/op")
		})
	}
}

func TestLongContextPromptReservationFixture(t *testing.T) {
	for i := range 10 {
		prefix := `{"model":"gpt-4o","messages":[{"role":"user","content":"` + string(rune('A'+i))
		suffix := `"}]}`
		text := strings.Repeat(" abc", 2500000/4+1)
		body := []byte(prefix + text[:2500000-len(prefix)-len(suffix)] + suffix)
		request := &dto.GeneralOpenAIRequest{}
		require.NoError(t, common.Unmarshal(body, request))
		count := tokenkit.Count("gpt-4o", request.GetTokenCountMeta().CombineText)
		assert.Len(t, body, 2500000)
		assert.Greater(t, count, 600000)
		assert.Less(t, count, 650000)
		t.Log(fmt.Sprintf("R7_FIXTURE variant=%d bytes=%d tokens=%d", i, len(body), count))
	}
}

// BenchmarkLongContextPassthroughPrepareResponses uses shared baseline APIs so
// CI can run the identical short and realistic long request against both refs.
// Body parsing and fixtures stay outside the timer; every operation represents
// a fresh request selected from ten distinct histories.
func BenchmarkLongContextPassthroughPrepareResponses(b *testing.B) {
	previousMode := gin.Mode()
	gin.SetMode(gin.TestMode)
	b.Cleanup(func() { gin.SetMode(previousMode) })
	previous := model_setting.GetGlobalSettings().PassThroughRequestEnabled
	model_setting.GetGlobalSettings().PassThroughRequestEnabled = false
	b.Cleanup(func() { model_setting.GetGlobalSettings().PassThroughRequestEnabled = previous })
	for _, size := range []int{256, 2500000} {
		name := "short"
		if size > 256 {
			name = "2500000_bytes"
		}
		b.Run(name, func(b *testing.B) {
			contexts := make([]*gin.Context, 10)
			infos := make([]*relaycommon.RelayInfo, 10)
			requests := make([]*dto.OpenAIResponsesRequest, 10)
			bodySizes := make([]int, 10)
			for i := range contexts {
				prefix := `{"model":"m","input":"` + string(rune('A'+i))
				suffix := `","temperature":0,"store":false}`
				text := strings.Repeat(" abc", size/4+1)
				body := []byte(prefix + text[:size-len(prefix)-len(suffix)] + suffix)
				request := &dto.OpenAIResponsesRequest{}
				require.NoError(b, common.UnmarshalJsonStr(string(body), request))
				c, _ := gin.CreateTestContext(httptest.NewRecorder())
				c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader(body))
				c.Request.Header.Set("Content-Type", "application/json")
				common.SetContextKey(c, constant.ContextKeyOriginalModel, "m")
				common.SetContextKey(c, constant.ContextKeyChannelType, constant.ChannelTypeOpenAI)
				common.SetContextKey(c, constant.ContextKeyChannelSetting, dto.ChannelSettings{PassThroughBodyEnabled: true})
				storage, err := common.CreateBodyStorage(body)
				require.NoError(b, err)
				c.Set(common.KeyBodyStorage, storage)
				b.Cleanup(func() { common.CleanupBodyStorage(c) })
				contexts[i] = c
				requests[i] = request
				infos[i] = relaycommon.GenRelayInfoResponses(c, request)
				bodySizes[i] = len(body)
			}
			bodyBytes := bodySizes[0]
			if bodyBytes != size {
				b.Fatalf("fixture size=%d, want %d", bodyBytes, size)
			}
			tokens := tokenkit.Count("gpt-4o", requests[0].GetTokenCountMeta().CombineText)
			if size > 256 && (tokens < 600000 || tokens > 650000) {
				b.Fatalf("long fixture tokens=%d, want 600000..650000", tokens)
			}
			b.ReportAllocs()
			b.SetBytes(int64(bodyBytes))
			b.ResetTimer()
			for i := range b.N {
				index := i % len(contexts)
				info := *infos[index]
				_, body, closer, apiErr := PrepareResponsesRequest(contexts[index], &info, requests[index])
				if apiErr != nil {
					b.Fatal(apiErr)
				}
				if body.Size() != int64(bodySizes[index]) {
					b.Fatalf("passthrough body size=%d, want %d", body.Size(), bodySizes[index])
				}
				if err := closer.Close(); err != nil {
					b.Fatal(err)
				}
			}
			b.ReportMetric(float64(bodyBytes), "body-bytes/op")
			b.ReportMetric(float64(tokens), "tokens/op")
		})
	}
}

// Stop at a deterministic model mapping cycle to measure request preparation
// after validation without including output serialization, the network or billing.
func BenchmarkLongContextGeminiEmbeddingPrepare(b *testing.B) {
	previousMode := gin.Mode()
	gin.SetMode(gin.TestMode)
	b.Cleanup(func() { gin.SetMode(previousMode) })
	for _, size := range []int{256, 2500000} {
		for _, batch := range []bool{false, true} {
			action := "embedContent"
			if batch {
				action = "batchEmbedContents"
			}
			b.Run(fmt.Sprintf("%s/%d_bytes", action, size), func(b *testing.B) {
				var contexts [10]*gin.Context
				var infos [10]*relaycommon.RelayInfo
				tokens := 0
				for i := range contexts {
					prefix := `{"content":{"parts":[{"text":"` + string(rune('A'+i))
					suffix := `"}]}}`
					if batch {
						prefix = `{"requests":[` + prefix
						suffix += `,{"content":{"parts":[{"text":"tail"}]}}]}`
					}
					text := strings.Repeat(" abc", size/4+1)
					body := prefix + text[:size-len(prefix)-len(suffix)] + suffix
					c, _ := gin.CreateTestContext(httptest.NewRecorder())
					c.Request = httptest.NewRequest(http.MethodPost, "/v1beta/models/embedding-client:"+action, strings.NewReader(body))
					c.Request.Header.Set("Content-Type", "application/json")
					common.SetContextKey(c, constant.ContextKeyChannelType, constant.ChannelTypeGemini)
					common.SetContextKey(c, constant.ContextKeyOriginalModel, "embedding-client")
					c.Set("model_mapping", `{"embedding-client":"embedding-other","embedding-other":"embedding-client"}`)
					b.Cleanup(func() { common.CleanupBodyStorage(c) })
					req, err := helper.GetAndValidateRequest(c, types.RelayFormatGemini)
					require.NoError(b, err)
					contexts[i] = c
					infos[i] = relaycommon.GenRelayInfoGemini(c, req)
					if i == 0 {
						tokens = tokenkit.Count("gpt-4o", req.GetTokenCountMeta().CombineText)
						if size > 256 && (tokens < 600000 || tokens > 650000) {
							b.Fatalf("long fixture tokens=%d, want 600000..650000", tokens)
						}
					}
				}
				b.ReportAllocs()
				b.SetBytes(int64(size))
				b.ResetTimer()
				for i := range b.N {
					index := i % len(contexts)
					info := *infos[index]
					apiErr := GeminiEmbeddingHandler(contexts[index], &info)
					if apiErr == nil || apiErr.GetErrorCode() != types.ErrorCodeChannelModelMappedError {
						b.Fatalf("expected mapping cycle, got %v", apiErr)
					}
				}
				b.ReportMetric(float64(size), "body-bytes/op")
				b.ReportMetric(float64(tokens), "tokens/op")
			})
		}
	}
}
