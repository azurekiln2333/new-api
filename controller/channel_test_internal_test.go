package controller

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	relaychannel "github.com/QuantumNous/new-api/relay/channel"
	"github.com/QuantumNous/new-api/relay/channel/ollama"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	relaykittypes "github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestOllamaChannelManagementHandlers(t *testing.T) {
	for _, tc := range []struct {
		name, method, path string
		stream             *bool
		handler            gin.HandlerFunc
	}{
		{name: "pull", method: http.MethodPost, path: "/api/pull", stream: common.GetPointer(false), handler: OllamaPullModel},
		{name: "stream pull", method: http.MethodPost, path: "/api/pull", stream: common.GetPointer(true), handler: OllamaPullModelStream},
		{name: "delete", method: http.MethodDelete, path: "/api/delete", handler: OllamaDeleteModel},
		{name: "version", method: http.MethodGet, path: "/api/version", handler: OllamaVersion},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setupChannelCreateTest(t)
			var channelID int
			var requests atomic.Int32
			proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				assert.Equal(t, tc.method, r.Method)
				assert.Equal(t, "/prefix"+tc.path, r.URL.Path)
				assert.Equal(t, "route.ollama.internal", r.Host)
				assert.Equal(t, "Bearer enabled-key", r.Header.Get("Authorization"))
				assert.Equal(t, "enabled-key", r.Header.Get("X-Static-Key"))
				assert.Empty(t, r.Header.Get("X-Browser"))
				assert.Empty(t, r.Header.Get("X-Copied"))
				sample := service.ReadChannelConcurrency(r.Context(), []int{channelID})[channelID]
				if assert.NotNil(t, sample.Current) {
					assert.Equal(t, 1, *sample.Current)
				}
				if r.Method != http.MethodGet {
					var body struct {
						Name   string `json:"name"`
						Stream *bool  `json:"stream"`
					}
					if assert.NoError(t, common.DecodeJson(r.Body, &body)) {
						assert.Equal(t, "example-model", body.Name)
						assert.Equal(t, tc.stream, body.Stream)
					}
				}
				if tc.method == http.MethodGet {
					_, _ = io.WriteString(w, `{"version":"test-version"}`)
				} else if tc.stream != nil && *tc.stream {
					_, _ = io.WriteString(w, "{\"status\":\"pulling manifest\"}\n{\"status\":\"success\"}\n")
				} else {
					_, _ = io.WriteString(w, `{"status":"success"}`)
				}
			}))
			defer proxy.Close()
			channel := &model.Channel{
				Type: constant.ChannelTypeOllama, Name: "ollama-management-" + tc.name,
				Status:  common.ChannelStatusManuallyDisabled,
				BaseURL: common.GetPointer("http://ollama.internal/prefix"), Key: "disabled-key\nenabled-key",
				HeaderOverride: common.GetPointer(`{"Host":"route.ollama.internal","X-Static-Key":"{api_key}","X-Copied":"{client_header:X-Browser}","*":""}`),
				ChannelInfo:    model.ChannelInfo{IsMultiKey: true, MultiKeySize: 2, MultiKeyStatusList: map[int]int{0: common.ChannelStatusManuallyDisabled}},
			}
			channel.SetSetting(dto.ChannelSettings{Proxy: proxy.URL, MaxConcurrentRequests: common.GetPointer(1)})
			require.NoError(t, model.DB.Create(channel).Error)
			channelID = channel.Id
			t.Cleanup(func() { require.NoError(t, model.DB.Delete(channel).Error) })

			body := fmt.Sprintf(`{"channel_id":%d,"model_name":"example-model"}`, channel.Id)
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest(tc.method, "/api/channel/ollama", strings.NewReader(body))
			c.Request.Header.Set("Content-Type", "application/json")
			c.Request.Header.Set("Authorization", "Bearer browser-session")
			c.Request.Header.Set("X-Browser", "must-not-be-forwarded")
			c.Request.Header.Set("Origin", "https://not-allowed.example")
			c.Params = gin.Params{{Key: "id", Value: fmt.Sprint(channel.Id)}}
			tc.handler(c)
			require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
			assert.Equal(t, int32(1), requests.Load())
			assert.Empty(t, recorder.Header().Get("Access-Control-Allow-Origin"))
			if tc.stream != nil && *tc.stream {
				assert.Contains(t, recorder.Body.String(), `"status":"pulling manifest"`)
				assert.Contains(t, recorder.Body.String(), "data: [DONE]")
			} else {
				var response struct {
					Success bool `json:"success"`
				}
				require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
				assert.True(t, response.Success, recorder.Body.String())
			}
			sample := service.ReadChannelConcurrency(t.Context(), []int{channel.Id})[channel.Id]
			require.NotNil(t, sample.Current)
			assert.Zero(t, *sample.Current)
		})
	}
}

func TestOllamaChannelManagementReloadsPolicyAndPropagatesCancellation(t *testing.T) {
	setupChannelCreateTest(t)
	started := make(chan struct{})
	closed := make(chan struct{})
	var channelID int
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer r.Body.Close()
		if _, err := io.Copy(io.Discard, r.Body); !assert.NoError(t, err) {
			return
		}
		assert.Equal(t, "Bearer current-key", r.Header.Get("Authorization"))
		assert.Equal(t, "current-key", r.Header.Get("X-Static-Key"))
		assert.Equal(t, "current.ollama.internal", r.Host)
		assert.Equal(t, "/new/api/pull", r.URL.Path)
		sample := service.ReadChannelConcurrency(r.Context(), []int{channelID})[channelID]
		if assert.NotNil(t, sample.Current) {
			assert.Equal(t, 1, *sample.Current, "cap regrant must not leave a nested lease")
		}
		_, _ = io.WriteString(w, "{\"status\":\"pulling manifest\"}\n")
		w.(http.Flusher).Flush()
		close(started)
		<-r.Context().Done()
		close(closed)
	}))
	defer proxy.Close()
	channel := &model.Channel{
		Type: constant.ChannelTypeOllama, Name: "ollama-reload-cancel",
		BaseURL: common.GetPointer("http://old.ollama.internal/old"), Key: "old-key",
	}
	channel.SetSetting(dto.ChannelSettings{MaxConcurrentRequests: common.GetPointer(1)})
	require.NoError(t, model.DB.Create(channel).Error)
	channelID = channel.Id
	t.Cleanup(func() { require.NoError(t, model.DB.Delete(channel).Error) })
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	admission := service.NewChannelDiagnosticAdmission(ctx, 0)
	defer admission.Close()
	options := ollamaManagementOptions(ctx, channel, admission)
	_, err := model.UpdateChannelLocked(channel.Id, func(current *model.Channel) error {
		current.Key = "current-key"
		return nil
	})
	require.NoError(t, err)
	setting, err := common.Marshal(dto.ChannelSettings{Proxy: proxy.URL, MaxConcurrentRequests: common.GetPointer(2)})
	require.NoError(t, err)
	require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", channel.Id).Updates(map[string]any{
		"base_url": "http://new.ollama.internal/new", "setting": string(setting),
		"header_override": `{"X-Static-Key":"{api_key}","Host":"current.ollama.internal"}`,
	}).Error)
	done := make(chan error, 1)
	go func() {
		done <- ollama.PullOllamaModelStream(ctx, *channel.BaseURL, "", "model", options, nil)
	}()
	select {
	case <-started:
	case err := <-done:
		t.Fatalf("stream stopped before dispatch: %v", err)
	case <-time.After(3 * time.Second):
		t.Fatal("stream did not reach the current upstream")
	}
	cancel()
	select {
	case err := <-done:
		require.Error(t, err)
	case <-time.After(3 * time.Second):
		t.Fatal("caller cancellation did not stop the upstream stream")
	}
	select {
	case <-closed:
	case <-time.After(3 * time.Second):
		t.Fatal("upstream body was not closed")
	}
	sample := service.ReadChannelConcurrency(t.Context(), []int{channel.Id})[channel.Id]
	require.NotNil(t, sample.Current)
	assert.Zero(t, *sample.Current)
}

func TestChannelManagementBrowserDiscoveryHonorsCancellation(t *testing.T) {
	rootID := setupChannelCreateTest(t)
	var requests atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		_, _ = io.WriteString(w, `{"data":[{"id":"unexpected"}]}`)
	}))
	defer upstream.Close()
	channel := &model.Channel{
		Name: "canceled-browser-discovery", Type: constant.ChannelTypeOpenAI,
		BaseURL: &upstream.URL, Key: "first-key\nsecond-key", Models: "existing",
		ChannelInfo: model.ChannelInfo{IsMultiKey: true, MultiKeySize: 2},
	}
	require.NoError(t, model.DB.Create(channel).Error)
	t.Cleanup(func() { require.NoError(t, model.DB.Delete(channel).Error) })
	for _, action := range []string{"saved models", "preview models", "fetch_key_models", "sync_key_models"} {
		t.Run(action, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			body, err := common.Marshal(MultiKeyManageRequest{
				ChannelId: channel.Id, Action: action, KeyIndex: common.GetPointer(1), Apply: true,
			})
			require.NoError(t, err)
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Set("id", rootID)
			c.Set("role", common.RoleRootUser)
			c.Request = httptest.NewRequest(http.MethodPost, "/api/channel/multi_key/manage", bytes.NewReader(body)).WithContext(ctx)
			c.Request.Header.Set("Content-Type", "application/json")
			if action == "saved models" {
				c.Params = gin.Params{{Key: "id", Value: fmt.Sprint(channel.Id)}}
				FetchUpstreamModels(c)
			} else if action == "preview models" {
				FetchModels(c)
			} else {
				ManageMultiKeys(c)
			}
			var response struct {
				Success bool `json:"success"`
			}
			require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
			assert.False(t, response.Success, recorder.Body.String())
			assert.Zero(t, requests.Load(), "a canceled browser operation must not dispatch")
			var stored model.Channel
			require.NoError(t, model.DB.First(&stored, channel.Id).Error)
			assert.Equal(t, "existing", stored.Models, "canceled sync must not apply a partial result")
		})
	}
}

func TestGetChannelDefaultBaseURLsUsesBuiltInDefaults(t *testing.T) {
	originalBaseURLs := constant.ChannelBaseURLs
	constant.ChannelBaseURLs = append([]string(nil), originalBaseURLs...)
	constant.ChannelBaseURLs[constant.ChannelTypeDeepSeek] = "https://deepseek.server.example"
	t.Cleanup(func() {
		constant.ChannelBaseURLs = originalBaseURLs
	})

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/channel/default_base_urls", nil)
	GetChannelDefaultBaseURLs(c)

	require.Equal(t, http.StatusOK, recorder.Code)
	var response struct {
		Success bool           `json:"success"`
		Data    map[int]string `json:"data"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
	require.True(t, response.Success)
	assert.Equal(t, "https://deepseek.server.example", response.Data[constant.ChannelTypeDeepSeek])
	assert.Equal(t, "https://api.openai.com", response.Data[constant.ChannelTypeOpenAI])
	assert.NotContains(t, response.Data, constant.ChannelTypeAzure)
	assert.NotContains(t, response.Data, constant.ChannelTypeNewAPI)
	assert.NotContains(t, response.Data, constant.ChannelTypeTaskPlugin)
}

func TestValidateChannelProxy(t *testing.T) {
	tests := []struct {
		name    string
		proxy   string
		wantErr bool
	}{
		{name: "empty"},
		{name: "http", proxy: "http://proxy.example:8080"},
		{name: "https", proxy: "https://proxy.example:8443"},
		{name: "socks5", proxy: "socks5://proxy.example"},
		{name: "socks5h", proxy: "socks5h://proxy.example:1080/"},
		{name: "unsupported", proxy: "ftp://proxy.example", wantErr: true},
		{name: "path", proxy: "socks5://proxy.example:1080/path", wantErr: true},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			setting, err := common.Marshal(dto.ChannelSettings{Proxy: test.proxy})
			require.NoError(t, err)
			channel := &model.Channel{
				Type:    constant.ChannelTypeOpenAI,
				Setting: common.GetPointer(string(setting)),
			}

			err = validateChannel(channel, false)

			if test.wantErr {
				require.ErrorContains(t, err, "invalid channel proxy")
				return
			}
			require.NoError(t, err)
		})
	}
}

func TestValidateChannelRequiresNewAPIBaseURL(t *testing.T) {
	tests := []struct {
		name    string
		baseURL *string
		wantErr bool
	}{
		{name: "missing", wantErr: true},
		{name: "blank", baseURL: common.GetPointer("  "), wantErr: true},
		{name: "configured", baseURL: common.GetPointer("https://new-api.example")},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			channel := &model.Channel{
				Type:    constant.ChannelTypeNewAPI,
				BaseURL: test.baseURL,
			}

			err := validateChannel(channel, false)

			if test.wantErr {
				require.ErrorContains(t, err, "New API channel base URL cannot be empty")
				return
			}
			require.NoError(t, err)
		})
	}
}

func TestNewAPIChannelRegistration(t *testing.T) {
	apiType, ok := common.ChannelType2APIType(constant.ChannelTypeNewAPI)

	require.True(t, ok)
	assert.Equal(t, constant.APITypeNewAPI, apiType)
	assert.Equal(t, "New API", constant.GetChannelTypeName(constant.ChannelTypeNewAPI))
	require.Greater(t, len(constant.ChannelBaseURLs), constant.ChannelTypeNewAPI)
	assert.Empty(t, constant.ChannelBaseURLs[constant.ChannelTypeNewAPI])
}

func TestResponsesCompactChannelSupport(t *testing.T) {
	tests := []struct {
		name        string
		channelType int
		apiType     int
		want        bool
	}{
		{name: "OpenAI", channelType: constant.ChannelTypeOpenAI, apiType: constant.APITypeOpenAI, want: true},
		{name: "Azure", channelType: constant.ChannelTypeAzure, apiType: constant.APITypeOpenAI, want: true},
		{name: "Codex", channelType: constant.ChannelTypeCodex, apiType: constant.APITypeCodex, want: true},
		{name: "Advanced Custom", channelType: constant.ChannelTypeAdvancedCustom, apiType: constant.APITypeAdvancedCustom, want: true},
		{name: "Sub2API", channelType: constant.ChannelTypeSub2API, apiType: constant.APITypeSub2API, want: true},
		{name: "New API", channelType: constant.ChannelTypeNewAPI, apiType: constant.APITypeNewAPI, want: true},
		{name: "Anthropic", channelType: constant.ChannelTypeAnthropic, apiType: constant.APITypeAnthropic, want: false},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			assert.Equal(t, test.want, common.SupportsResponsesCompact(test.channelType, test.apiType))
		})
	}
}

func TestMultiprotocolGatewayEndpointTypes(t *testing.T) {
	want := []constant.EndpointType{
		constant.EndpointTypeOpenAI,
		constant.EndpointTypeOpenAIResponse,
		constant.EndpointTypeOpenAIResponseCompact,
		constant.EndpointTypeAnthropic,
		constant.EndpointTypeGemini,
		constant.EndpointTypeOpenAIAlphaSearch,
	}

	assert.Equal(t, want, common.GetEndpointTypesByChannelType(constant.ChannelTypeNewAPI, "gpt-5"))
	assert.Equal(t, want, common.GetEndpointTypesByChannelType(constant.ChannelTypeSub2API, "gpt-5"))
}

func TestCopyChannelRejectsInvalidLegacyProxySettings(t *testing.T) {
	db := setupModelListControllerTestDB(t)
	settingBytes, err := common.Marshal(dto.ChannelSettings{
		Proxy: "socks5://proxy.example/legacy-path",
	})
	require.NoError(t, err)
	setting := string(settingBytes)
	origin := &model.Channel{
		Type:    constant.ChannelTypeOpenAI,
		Name:    "legacy proxy channel",
		Key:     "test-key",
		Models:  "gpt-test",
		Group:   "default",
		Setting: &setting,
	}
	require.NoError(t, db.Create(origin).Error)

	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Params = gin.Params{{Key: "id", Value: fmt.Sprintf("%d", origin.Id)}}
	ctx.Request = httptest.NewRequest(http.MethodPost, "/api/channel/copy", nil)

	CopyChannel(ctx)

	assert.Contains(t, recorder.Body.String(), "invalid channel settings")
	var channelCount int64
	require.NoError(t, db.Model(&model.Channel{}).Count(&channelCount).Error)
	assert.Equal(t, int64(1), channelCount)
}

func TestDeleteChannelResetsProxyCacheWhenPreReadFails(t *testing.T) {
	db := setupModelListControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.Log{}, &model.AuditLog{}))
	service.ResetProxyClientCache()
	t.Cleanup(service.ResetProxyClientCache)

	proxyURL := "http://proxy.example:8080"
	beforeDelete, err := service.GetHttpClientWithProxy(proxyURL)
	require.NoError(t, err)

	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Params = gin.Params{{Key: "id", Value: "999999"}}
	ctx.Request = httptest.NewRequest(http.MethodDelete, "/api/channel/999999", nil)

	DeleteChannel(ctx)

	assert.Contains(t, recorder.Body.String(), `"success":true`)
	afterDelete, err := service.GetHttpClientWithProxy(proxyURL)
	require.NoError(t, err)
	assert.NotSame(t, beforeDelete, afterDelete)
}

func TestDeleteChannelBatchReportsAndAuditsActualDeletedCount(t *testing.T) {
	db := setupModelListControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.Log{}, &model.AuditLog{}))
	channel := &model.Channel{Name: "existing", Key: "test-key"}
	require.NoError(t, db.Create(channel).Error)

	requestBody, err := common.Marshal(ChannelBatch{Ids: []int{channel.Id, 999999}})
	require.NoError(t, err)
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodDelete, "/api/channel/batch", bytes.NewReader(requestBody))
	ctx.Request.Header.Set("Content-Type", "application/json")

	DeleteChannelBatch(ctx)

	var response struct {
		Success bool  `json:"success"`
		Data    int64 `json:"data"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
	assert.True(t, response.Success)
	assert.Equal(t, int64(1), response.Data)

	drainControllerAuditOutbox(t)
	var auditLog model.AuditLog
	require.NoError(t, db.Order("id desc").First(&auditLog).Error)
	var auditData struct {
		Operation struct {
			Params map[string]any `json:"params"`
		} `json:"op"`
	}
	encodedAudit, err := common.Marshal(auditLog.Other)
	require.NoError(t, err)
	require.NoError(t, common.Unmarshal(encodedAudit, &auditData))
	assert.Equal(t, float64(1), auditData.Operation.Params["count"])
}

func TestSettleTestQuotaUsesTieredBilling(t *testing.T) {
	info := &relaycommon.RelayInfo{
		TieredBillingSnapshot: &billingexpr.BillingSnapshot{
			BillingMode:   "tiered_expr",
			ExprString:    `param("stream") == true ? tier("stream", p * 3) : tier("base", p * 2)`,
			ExprHash:      billingexpr.ExprHashString(`param("stream") == true ? tier("stream", p * 3) : tier("base", p * 2)`),
			GroupRatio:    1,
			EstimatedTier: "stream",
			QuotaPerUnit:  common.QuotaPerUnit,
			ExprVersion:   1,
		},
		BillingRequestInput: &billingexpr.RequestInput{
			Body: []byte(`{"stream":true}`),
		},
	}

	quota, result := settleTestQuota(info, types.PriceData{
		ModelRatio:      1,
		CompletionRatio: 2,
	}, &dto.Usage{
		PromptTokens: 1000,
	})

	require.Equal(t, 1500, quota)
	require.NotNil(t, result)
	require.Equal(t, "stream", result.MatchedTier)
}

func TestBuildTestLogOtherInjectsTieredInfo(t *testing.T) {
	gin.SetMode(gin.TestMode)
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())

	info := &relaycommon.RelayInfo{
		TieredBillingSnapshot: &billingexpr.BillingSnapshot{
			BillingMode: "tiered_expr",
			ExprString:  `tier("base", p * 2)`,
		},
		ChannelMeta: &relaycommon.ChannelMeta{},
	}
	priceData := types.PriceData{
		GroupRatioInfo: types.GroupRatioInfo{GroupRatio: 1},
	}
	usage := &dto.Usage{
		PromptTokensDetails: dto.InputTokenDetails{
			CachedTokens: 12,
		},
	}

	requestRules := []billingexpr.RequestRuleTrace{{
		Cond:       `param("service_tier") == "fast"`,
		Multiplier: 2,
		Matched:    true,
	}}
	other := buildTestLogOther(ctx, info, priceData, usage, &billingexpr.TieredResult{
		MatchedTier:  "base",
		RequestRules: requestRules,
	})

	fields := other.Snapshot()
	require.Equal(t, "tiered_expr", fields["billing_mode"])
	require.Equal(t, "base", fields["matched_tier"])
	require.Equal(t, requestRules, fields["request_rules"])
	require.NotEmpty(t, fields["expr_b64"])
}

func TestResolveChannelTestUserIDUsesRequestUser(t *testing.T) {
	gin.SetMode(gin.TestMode)
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Set("id", 2)

	userID, err := resolveChannelTestUserID(ctx)

	require.NoError(t, err)
	require.Equal(t, 2, userID)
}

func TestSelectChannelsForAutomaticTestPassiveRecoveryOnlyUsesAutoDisabled(t *testing.T) {
	channels := []*model.Channel{
		{Id: 1, Status: common.ChannelStatusEnabled},
		{Id: 2, Status: common.ChannelStatusAutoDisabled},
		{Id: 3, Status: common.ChannelStatusManuallyDisabled},
	}

	selected := selectChannelsForAutomaticTest(channels, operation_setting.ChannelTestModePassiveRecovery)

	require.Len(t, selected, 1)
	require.Equal(t, 2, selected[0].Id)
}

func TestSelectChannelsForAutomaticTestScheduledSkipsManualDisabled(t *testing.T) {
	channels := []*model.Channel{
		{Id: 1, Status: common.ChannelStatusEnabled},
		{Id: 2, Status: common.ChannelStatusAutoDisabled},
		{Id: 3, Status: common.ChannelStatusManuallyDisabled},
	}

	selected := selectChannelsForAutomaticTest(channels, operation_setting.ChannelTestModeScheduledAll)

	require.Len(t, selected, 2)
	require.Equal(t, 1, selected[0].Id)
	require.Equal(t, 2, selected[1].Id)
}

func TestSelectChannelsForAutomaticTestSkipsHealthProbeOptOut(t *testing.T) {
	for _, mode := range []string{
		operation_setting.ChannelTestModeScheduledAll,
		operation_setting.ChannelTestModeAutoBanOnly,
		operation_setting.ChannelTestModePassiveRecovery,
	} {
		t.Run(mode, func(t *testing.T) {
			status := common.ChannelStatusEnabled
			if mode == operation_setting.ChannelTestModePassiveRecovery {
				status = common.ChannelStatusAutoDisabled
			}
			channels := []*model.Channel{
				{Id: 1, Status: status, AutoBan: common.GetPointer(1), Setting: common.GetPointer(`{"no_health_probes":true}`)},
				{Id: 2, Status: status, AutoBan: common.GetPointer(1), Setting: common.GetPointer(`{"no_health_probes":false}`)},
				{Id: 3, Status: status, AutoBan: common.GetPointer(1)},
			}

			selected := selectChannelsForAutomaticTest(channels, mode)

			require.Len(t, selected, 2)
			assert.Equal(t, 2, selected[0].Id)
			assert.Equal(t, 3, selected[1].Id)
		})
	}
}

func TestChannelUpdateHealthProbeOptOutSkipsScheduledAndManualTasks(t *testing.T) {
	userID := setupChannelDiagnosticRequests(t)
	monitor := operation_setting.GetMonitorSetting()
	previousMonitor := *monitor
	t.Setenv("CHANNEL_TEST_ENABLED", "true")
	t.Setenv("CHANNEL_TEST_FREQUENCY", "")
	previousDisable, previousInterval := common.AutomaticDisableChannelEnabled, common.RequestInterval
	common.AutomaticDisableChannelEnabled, common.RequestInterval = false, 0
	t.Cleanup(func() {
		*monitor = previousMonitor
		common.AutomaticDisableChannelEnabled, common.RequestInterval = previousDisable, previousInterval
	})
	common.MemoryCacheEnabled = true
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, channelDiagnosticChatReply)
	}))
	t.Cleanup(upstream.Close)
	channel := &model.Channel{
		Type: constant.ChannelTypeOpenAI, Name: t.Name(), Key: "health-probe-key",
		Models: "gpt-4.1", Group: "default", Status: common.ChannelStatusEnabled,
		BaseURL: &upstream.URL, AutoBan: common.GetPointer(1),
		Setting: common.GetPointer(`{"supported_endpoints":["chat"],"max_concurrent_requests":1}`),
	}
	require.NoError(t, channel.Insert())
	t.Cleanup(func() { require.NoError(t, channel.Delete()) })
	require.NoError(t, model.ReloadChannelCache(t.Context()))
	initial, err := model.GetChannelById(channel.Id, true)
	require.NoError(t, err)

	for _, step := range []struct {
		name   string
		optOut *bool
	}{
		{name: "legacy default"},
		{name: "opted out", optOut: common.GetPointer(true)},
		{name: "restored", optOut: common.GetPointer(false)},
	} {
		t.Run(step.name, func(t *testing.T) {
			if step.optOut != nil {
				setting := fmt.Sprintf(`{"supported_endpoints":["chat"],"max_concurrent_requests":1,"no_health_probes":%t}`, *step.optOut)
				body, err := common.Marshal(map[string]any{"id": channel.Id, "setting": setting})
				require.NoError(t, err)
				response := putUpdateChannel(t, userID, common.RoleRootUser, string(body))
				var saved struct{ Success bool }
				require.NoError(t, common.Unmarshal(response.Body.Bytes(), &saved))
				require.True(t, saved.Success, response.Body.String())
			}
			stored, err := model.GetChannelById(channel.Id, true)
			require.NoError(t, err)
			cached, err := model.CacheGetChannel(channel.Id)
			require.NoError(t, err)
			assert.Equal(t, stored.Setting, cached.Setting, "the saved setting must publish before the response")
			assert.Equal(t, initial.KeyEntryIDs, stored.KeyEntryIDs)
			assert.Equal(t, initial.KeyEntryRevisions, stored.KeyEntryRevisions)
			assert.Equal(t, initial.Key, stored.Key)
			assert.Equal(t, initial.Status, stored.Status)
			assert.Equal(t, initial.AutoBan, stored.AutoBan)
			assert.Equal(t, initial.UsedQuota, stored.UsedQuota)
			for _, memoryCache := range []bool{true, false} {
				common.MemoryCacheEnabled = memoryCache
				selected, err := model.GetRandomSatisfiedChannel("default", "gpt-4.1", 0, nil)
				require.NoError(t, err)
				require.NotNil(t, selected, "health opt-out must not remove real routing eligibility")
				assert.Equal(t, channel.Id, selected.Id)
			}
			common.MemoryCacheEnabled = true

			for _, mode := range []string{
				operation_setting.ChannelTestModeScheduledAll,
				operation_setting.ChannelTestModeAutoBanOnly,
				operation_setting.ChannelTestModePassiveRecovery,
				"manual all",
			} {
				t.Run(mode, func(t *testing.T) {
					status := common.ChannelStatusEnabled
					if mode == operation_setting.ChannelTestModePassiveRecovery {
						status = common.ChannelStatusAutoDisabled
					}
					_, err := model.UpdateChannelStatusAtomic(channel.Id, status, "health probe fixture")
					require.NoError(t, err)
					monitor.ChannelTestMode = mode
					handler := channelTestHandler{}
					require.True(t, handler.Enabled(), "global automatic health testing is enabled")
					var task *model.SystemTask
					if mode == "manual all" {
						// Manual Test all must force the full set, independently of the scheduled mode.
						monitor.ChannelTestMode = operation_setting.ChannelTestModePassiveRecovery
						recorder := httptest.NewRecorder()
						c, _ := gin.CreateTestContext(recorder)
						c.Request = httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/channel/test", nil)
						TestAllChannels(c)
						require.Equal(t, http.StatusOK, recorder.Code)
						task, err = model.GetActiveSystemTask(model.SystemTaskTypeChannelTest)
					} else {
						task, err = model.CreateSystemTask(handler.Type(), handler.NewPayload(), nil)
					}
					require.NoError(t, err)
					require.NotNil(t, task)
					claimed, acquired, err := model.ClaimSystemTask(task.ID, handler.Type(), "probe-opt-out-runner", common.GetTimestamp()+60)
					require.NoError(t, err)
					require.True(t, acquired)
					calls.Store(0)
					handler.Run(t.Context(), claimed, "probe-opt-out-runner")
					finished, err := model.GetSystemTaskByTaskID(task.TaskID)
					require.NoError(t, err)
					require.NotNil(t, finished)
					require.Equal(t, model.SystemTaskStatusSucceeded, finished.Status, finished.Error)
					var summary channelTestSummary
					require.NoError(t, common.UnmarshalJsonStr(finished.Result, &summary))
					if step.optOut != nil && *step.optOut {
						assert.Zero(t, calls.Load(), "an opted-out channel must never reach upstream")
						assert.Equal(t, channelTestSummary{}, summary)
					} else {
						assert.Equal(t, int32(1), calls.Load())
						assert.Equal(t, channelTestSummary{Tested: 1, Succeeded: 1}, summary)
					}
					current, err := model.GetChannelById(channel.Id, true)
					require.NoError(t, err)
					assert.Equal(t, status, current.Status)
					assert.Equal(t, initial.UsedQuota, current.UsedQuota)
					_, err = model.UpdateChannelStatusAtomic(channel.Id, common.ChannelStatusEnabled, "health probe fixture reset")
					require.NoError(t, err)
				})
			}
		})
	}
}

// TestChannelDiagnosticBoundChannelFailsClosed proves the real channel test
// entry point never sends a bound channel's diagnostic to its own configured
// upstream when the egress node cannot be resolved. It exercises the shared
// testChannelAttempt used by single, batch, scheduled, per-key, per-model and
// streaming diagnostics through their common relay client.
func TestChannelDiagnosticBoundChannelFailsClosed(t *testing.T) {
	userID := setupChannelDiagnosticRequests(t)
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, channelDiagnosticChatReply)
	}))
	t.Cleanup(upstream.Close)
	channel := &model.Channel{Type: constant.ChannelTypeOpenAI, Name: t.Name(), Key: "bound-egress-key",
		Models: "gpt-4.1", Group: "default", Status: common.ChannelStatusEnabled,
		BaseURL: &upstream.URL, Setting: common.GetPointer(`{}`)}
	require.NoError(t, channel.Insert())
	t.Cleanup(func() { require.NoError(t, channel.Delete()) })
	identity := newChannelBrowserIdentity(t, userID)
	endpoint, _, err := model.RegisterEgressEndpoint(t.Context(), model.EgressEndpointKindClusterNode, "diag-egress-node")
	require.NoError(t, err)
	boundSetting := fmt.Sprintf(`{"egress_node_mode":"include","egress_node_refs":["member:%d"]}`, endpoint.Id)
	body, err := common.Marshal(map[string]any{"id": channel.Id, "name": channel.Name, "setting": boundSetting})
	require.NoError(t, err)
	updated := putUpdateChannelWithIdentity(t, userID, common.RoleRootUser, &identity, false, string(body))
	require.Equal(t, http.StatusOK, updated.Code, updated.Body.String())
	stored, err := model.GetChannelById(channel.Id, true)
	require.NoError(t, err)
	require.NotNil(t, stored.Setting)
	require.JSONEq(t, boundSetting, *stored.Setting)
	if common.MemoryCacheEnabled {
		model.CacheUpdateChannel(stored)
	}

	result := testChannel(t.Context(), stored, userID, "gpt-4.1", "openai", true, -1)
	require.Error(t, result.localErr)
	assert.Equal(t, int32(0), calls.Load(), "a bound channel diagnostic must never dial its own upstream from this instance")

	// The remaining diagnostic entries reuse runChannelTest but pass different
	// specs: per-key, per-model, batch and scheduled health checks.
	perKey := runChannelTest(t.Context(), stored, channelTestSpec{userID: userID, model: "gpt-4.1", endpoint: "openai", keyIndex: 0})
	require.Error(t, perKey.localErr)
	perModel := runChannelTest(t.Context(), stored, channelTestSpec{userID: userID, endpoint: "openai", keyIndex: -1})
	require.Error(t, perModel.localErr)
	batch := performChannelTests(t.Context(), []*model.Channel{stored}, userID, true, 1, nil)
	scheduled := testChannelForHealthCheck(t.Context(), stored, userID, true, 10000)
	assert.Zero(t, batch.Succeeded, "a bound channel without a reachable node reports no successful diagnostic")
	assert.Zero(t, scheduled.Succeeded)
	assert.Equal(t, int32(0), calls.Load(), "no diagnostic entry may dial a bound channel's upstream from this instance")
}

func TestChannelDiagnosticHealthProbeOptOutRechecksAdmittedPolicy(t *testing.T) {
	userID := setupChannelDiagnosticRequests(t)
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, channelDiagnosticChatReply)
	}))
	t.Cleanup(upstream.Close)
	channel := &model.Channel{
		Type: constant.ChannelTypeOpenAI, Name: t.Name(), Key: "admitted-probe-key",
		Models: "gpt-4.1", Group: "default", Status: common.ChannelStatusEnabled,
		BaseURL: &upstream.URL, Setting: common.GetPointer(`{"max_concurrent_requests":1,"supported_endpoints":["chat"]}`),
	}
	require.NoError(t, channel.Insert())
	t.Cleanup(func() { require.NoError(t, channel.Delete()) })
	// The worker selected this pre-edit snapshot, then admission reloads the saved opt-out.
	snapshot, err := model.GetChannelById(channel.Id, true)
	require.NoError(t, err)
	body, err := common.Marshal(map[string]any{
		"id": channel.Id, "setting": `{"max_concurrent_requests":1,"supported_endpoints":["chat"],"no_health_probes":true}`,
	})
	require.NoError(t, err)
	response := putUpdateChannel(t, userID, common.RoleRootUser, string(body))
	var saved struct{ Success bool }
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &saved))
	require.True(t, saved.Success, response.Body.String())
	summary := testChannelForHealthCheck(t.Context(), snapshot, userID, true, 10000)
	assert.Equal(t, channelTestSummary{}, summary)
	assert.Zero(t, calls.Load(), "post-admission reload must honor the newer opt-out")
	current, err := model.GetChannelById(channel.Id, true)
	require.NoError(t, err)
	assert.Zero(t, current.TestTime, "skipping must not fabricate a last-tested result")
	assert.Zero(t, current.ResponseTime)
	sample := service.ReadChannelConcurrency(t.Context(), []int{channel.Id})[channel.Id]
	require.NotNil(t, sample.Current)
	assert.Zero(t, *sample.Current, "a skipped admitted probe must release its capacity")
	// Deliberate manual diagnostics remain available through their existing server path.
	result := testChannel(t.Context(), current, userID, "gpt-4.1", "openai", false, -1)
	require.NoError(t, result.localErr)
	require.Nil(t, result.newAPIError)
	assert.Equal(t, int32(1), calls.Load())
}

func TestSelectChannelsForAutomaticTestAutoBanOnlyUsesEligibleChannels(t *testing.T) {
	autoBanEnabled := 1
	autoBanDisabled := 0
	channels := []*model.Channel{
		{Id: 1, Status: common.ChannelStatusEnabled, AutoBan: &autoBanEnabled},
		{Id: 2, Status: common.ChannelStatusEnabled, AutoBan: &autoBanDisabled},
		{Id: 3, Status: common.ChannelStatusAutoDisabled, AutoBan: &autoBanEnabled},
		{Id: 4, Status: common.ChannelStatusManuallyDisabled, AutoBan: &autoBanEnabled},
		{Id: 5, Status: common.ChannelStatusEnabled},
	}

	selected := selectChannelsForAutomaticTest(channels, operation_setting.ChannelTestModeAutoBanOnly)

	require.Len(t, selected, 2)
	require.Equal(t, 1, selected[0].Id)
	require.Equal(t, 3, selected[1].Id)
}

func TestRunChannelTestWorkersHonorsConfiguredConcurrency(t *testing.T) {
	originalInterval := common.RequestInterval
	common.RequestInterval = 0
	t.Cleanup(func() { common.RequestInterval = originalInterval })

	channels := []*model.Channel{
		{Id: 1, Status: common.ChannelStatusEnabled},
		{Id: 2, Status: common.ChannelStatusEnabled},
		{Id: 3, Status: common.ChannelStatusEnabled},
		{Id: 4, Status: common.ChannelStatusEnabled},
	}
	started := make(chan struct{}, len(channels))
	release := make(chan struct{})
	var active atomic.Int32
	var maxActive atomic.Int32
	progress := make([]int, 0, len(channels)+1)
	summaryResult := make(chan channelTestSummary, 1)

	go func() {
		summaryResult <- runChannelTestWorkers(
			context.Background(),
			channels,
			2,
			func(_ context.Context, _ *model.Channel) channelTestSummary {
				current := active.Add(1)
				defer active.Add(-1)
				for {
					observed := maxActive.Load()
					if current <= observed || maxActive.CompareAndSwap(observed, current) {
						break
					}
				}
				started <- struct{}{}
				<-release
				return channelTestSummary{Tested: 1, Succeeded: 1}
			},
			func(processed, _ int) {
				progress = append(progress, processed)
			},
		)
	}()

	<-started
	<-started
	select {
	case <-started:
		t.Fatal("started more channel tests than the configured concurrency")
	default:
	}
	close(release)

	summary := <-summaryResult

	assert.Equal(t, int32(2), maxActive.Load())
	assert.Equal(t, channelTestSummary{Tested: 4, Succeeded: 4}, summary)
	assert.Equal(t, []int{0, 1, 2, 3, 4}, progress)
}

func TestRunChannelTestWorkersStopsAfterCancellation(t *testing.T) {
	originalInterval := common.RequestInterval
	common.RequestInterval = 0
	t.Cleanup(func() { common.RequestInterval = originalInterval })

	ctx, cancel := context.WithCancel(context.Background())
	channels := []*model.Channel{
		{Id: 1, Status: common.ChannelStatusEnabled},
		{Id: 2, Status: common.ChannelStatusEnabled},
		{Id: 3, Status: common.ChannelStatusEnabled},
		{Id: 4, Status: common.ChannelStatusEnabled},
	}
	started := make(chan struct{}, len(channels))
	progress := make([]int, 0, 1)
	summaryResult := make(chan channelTestSummary, 1)

	go func() {
		summaryResult <- runChannelTestWorkers(
			ctx,
			channels,
			2,
			func(ctx context.Context, _ *model.Channel) channelTestSummary {
				started <- struct{}{}
				<-ctx.Done()
				return channelTestSummary{Tested: 1, Succeeded: 1}
			},
			func(processed, _ int) {
				progress = append(progress, processed)
			},
		)
	}()

	<-started
	<-started
	cancel()

	summary := <-summaryResult

	select {
	case <-started:
		t.Fatal("started another channel test after cancellation")
	default:
	}
	assert.Equal(t, channelTestSummary{Tested: 2, Succeeded: 2}, summary)
	assert.Equal(t, []int{0}, progress)
}

func TestTestAllChannelsRejectsExistingActiveTask(t *testing.T) {
	db := setupModelListControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.SystemTask{}, &model.SystemTaskLock{}))

	existing, err := model.CreateSystemTask(model.SystemTaskTypeChannelTest, nil, nil)
	require.NoError(t, err)

	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/api/channel/test", nil)

	TestAllChannels(ctx)

	require.Equal(t, http.StatusConflict, recorder.Code)
	require.Contains(t, recorder.Body.String(), existing.TaskID)
	require.Contains(t, recorder.Body.String(), "A channel test task is already running or queued")
}

func TestChannelTestHeaderPassthroughIsNotProofOfUpstreamOutage(t *testing.T) {
	// Channel tests run through the channel adaptor with IsChannelTest set; the
	// exported helper is what the adaptor applies before sending the probe.
	gin.SetMode(gin.TestMode)
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	ctx.Request.Header.Set("X-Trace-Id", "trace-123")
	info := &relaycommon.RelayInfo{
		IsChannelTest: true,
		ChannelMeta: &relaycommon.ChannelMeta{
			HeadersOverride: map[string]any{
				"X-Upstream-Trace": "{client_header:X-Trace-Id}",
				"*":                "",
			},
		},
	}
	headers, err := relaychannel.ResolveHeaderOverride(info, ctx)
	require.NoError(t, err)
	assert.NotContains(t, headers, "x-upstream-trace")
	assert.Empty(t, headers, "a channel test never copies the CI client's headers upstream")
	t.Run("an invalid passthrough pattern stays a channel-local error", func(t *testing.T) {
		broken := &relaycommon.RelayInfo{
			ChannelMeta: &relaycommon.ChannelMeta{
				HeadersOverride: map[string]any{"re:[": ""},
			},
		}
		_, err := relaychannel.ResolveHeaderOverride(broken, ctx)
		require.Error(t, err)
		var apiErr *relaykittypes.NewAPIError
		require.ErrorAs(t, err, &apiErr)
		assert.Equal(t, relaykittypes.ErrorCodeChannelHeaderOverrideInvalid, apiErr.GetErrorCode())
		assert.Equal(t, "channel", service.RelayErrorSource(apiErr))
	})
	t.Run("a scheduled passive-recovery run only revisits auto-disabled channels on its configured interval", func(t *testing.T) {
		monitor := operation_setting.GetMonitorSetting()
		previous := *monitor
		t.Cleanup(func() { *monitor = previous })
		for _, tc := range []struct {
			name     string
			enabled  bool
			minutes  float64
			interval time.Duration
		}{
			{name: "disabled", enabled: false, minutes: 5, interval: 5 * time.Minute},
			{name: "configured cadence", enabled: true, minutes: 7.5, interval: 450 * time.Second},
			{name: "zero minutes falls back to ten", enabled: true, minutes: 0, interval: 10 * time.Minute},
		} {
			t.Run(tc.name, func(t *testing.T) {
				monitor.AutoTestChannelEnabled = tc.enabled
				monitor.AutoTestChannelMinutes = tc.minutes
				monitor.ChannelTestMode = operation_setting.ChannelTestModePassiveRecovery
				handler := channelTestHandler{}
				assert.Equal(t, tc.enabled, handler.Enabled())
				assert.Equal(t, tc.interval, handler.Interval())
				channels := []*model.Channel{
					{Id: 1, Name: "auto-disabled", Status: common.ChannelStatusAutoDisabled},
					{Id: 2, Name: "enabled", Status: common.ChannelStatusEnabled},
					{Id: 3, Name: "manual", Status: common.ChannelStatusManuallyDisabled},
				}
				selected := selectChannelsForAutomaticTest(channels, monitor.ChannelTestMode)
				require.Len(t, selected, 1)
				assert.Equal(t, 1, selected[0].Id)
			})
		}
	})
	t.Run("a scheduled all-channel run skips manually disabled channels when testing is off", func(t *testing.T) {
		monitor := operation_setting.GetMonitorSetting()
		previous := *monitor
		t.Cleanup(func() { *monitor = previous })
		monitor.AutoTestChannelEnabled = false
		monitor.ChannelTestMode = operation_setting.ChannelTestModeScheduledAll
		handler := channelTestHandler{}
		assert.False(t, handler.Enabled())
		assert.Equal(t, 10*time.Minute, handler.Interval())
		channels := []*model.Channel{
			{Id: 1, Name: "enabled", Status: common.ChannelStatusEnabled},
			{Id: 2, Name: "manual", Status: common.ChannelStatusManuallyDisabled},
		}
		selected := selectChannelsForAutomaticTest(channels, monitor.ChannelTestMode)
		require.Len(t, selected, 1)
		assert.Equal(t, 1, selected[0].Id)
	})
}
