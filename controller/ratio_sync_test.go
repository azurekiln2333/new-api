package controller

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPricingSyncExpressionPriority(t *testing.T) {
	expression := `tier("base", p * 2 + c * 8 + cr * 0)`
	cases := []struct {
		name       string
		local      map[string]any
		source     map[string]any
		wantFields []string
	}{
		{"equal expressions suppress stale ratios", map[string]any{"billing_mode": map[string]string{"m": "tiered_expr"}, "billing_expr": map[string]string{"m": expression}}, map[string]any{"billing_mode": map[string]string{"m": "tiered_expr"}, "billing_expr": map[string]string{"m": expression}, "model_ratio": map[string]float64{"m": 3}, "model_price": map[string]float64{"m": 2}}, nil},
		{"local expression excludes legacy-only source", map[string]any{"billing_mode": map[string]string{"m": "tiered_expr"}, "billing_expr": map[string]string{"m": expression}}, map[string]any{"model_ratio": map[string]float64{"m": 3}, "completion_ratio": map[string]float64{"m": 2}}, nil},
		{"expression imports without legacy conflicts", map[string]any{"model_ratio": map[string]float64{"m": 1}}, map[string]any{"billing_mode": map[string]string{"m": "tiered_expr"}, "billing_expr": map[string]string{"m": expression}, "model_ratio": map[string]float64{"m": 3}, "model_price": map[string]float64{"m": 2}}, []string{"billing_mode", "billing_expr"}},
		{"inactive expression follows explicit ratio mode", map[string]any{"model_ratio": map[string]float64{"m": 1}}, map[string]any{"billing_mode": map[string]string{"m": "ratio"}, "billing_expr": map[string]string{"m": expression}, "model_ratio": map[string]float64{"m": 3}}, []string{"model_ratio"}},
		{"empty active expression never imports a false free price", map[string]any{}, map[string]any{"billing_mode": map[string]string{"m": "tiered_expr"}, "billing_expr": map[string]string{"m": " "}, "model_ratio": map[string]float64{"m": 0}}, nil},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			diff := buildDifferences(tt.local, []struct {
				name string
				data map[string]any
			}{{"source", tt.source}})
			fields := make([]string, 0, len(diff["m"]))
			for field := range diff["m"] {
				fields = append(fields, field)
			}
			assert.ElementsMatch(t, tt.wantFields, fields)
		})
	}
}

func TestRatioConfigExportsEffectiveExpressions(t *testing.T) {
	before := config.GlobalConfig.ExportAllConfigs()
	expose := ratio_setting.IsExposeRatioEnabled()
	t.Cleanup(func() {
		config.UpdateConfigFromMap(config.GlobalConfig.Get("billing_setting"), map[string]string{"billing_mode": before["billing_setting.billing_mode"], "billing_expr": before["billing_setting.billing_expr"]})
		ratio_setting.SetExposeRatioEnabled(expose)
	})
	config.UpdateConfigFromMap(config.GlobalConfig.Get("billing_setting"), map[string]string{"billing_mode": `{"sync-export":"tiered_expr"}`, "billing_expr": `{"sync-export":"tier(\"base\", p * 2)"}`})
	ratio_setting.SetExposeRatioEnabled(true)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/ratio_config", nil)
	GetRatioConfig(c)
	var response struct {
		Success bool
		Data    map[string]any
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
	require.True(t, response.Success)
	assert.Equal(t, billing_setting.BillingModeTieredExpr, valueMap(response.Data["billing_mode"])["sync-export"])
	assert.Equal(t, `tier("base", p * 2)`, valueMap(response.Data["billing_expr"])["sync-export"])
}

func TestPricingSyncCompleteSourcesAndArrayFormats(t *testing.T) {
	before := config.GlobalConfig.ExportAllConfigs()
	oldRatios, oldCompletion := ratio_setting.ModelRatio2JSONString(), ratio_setting.CompletionRatio2JSONString()
	t.Cleanup(func() {
		config.UpdateConfigFromMap(config.GlobalConfig.Get("billing_setting"), map[string]string{"billing_mode": before["billing_setting.billing_mode"], "billing_expr": before["billing_setting.billing_expr"]})
		require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(oldRatios))
		require.NoError(t, ratio_setting.UpdateCompletionRatioByJSONString(oldCompletion))
	})
	require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(`{"sync-token":1}`))
	require.NoError(t, ratio_setting.UpdateCompletionRatioByJSONString(`{"sync-token":2}`))
	expression := `len <= 200000 ? tier("short", p * 2 + c * 8 + cr * 0) : tier("long", p * 4 + c * 12)`
	expressions, err := common.Marshal(map[string]string{"sync-already": expression})
	require.NoError(t, err)
	config.UpdateConfigFromMap(config.GlobalConfig.Get("billing_setting"), map[string]string{"billing_mode": `{"sync-already":"tiered_expr"}`, "billing_expr": string(expressions)})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var data any
		if r.URL.Path == "/ratio_config" {
			data = map[string]any{
				"billing_mode":     map[string]string{"sync-already": "tiered_expr", "sync-expression": "tiered_expr"},
				"billing_expr":     map[string]string{"sync-already": expression, "sync-expression": expression},
				"model_ratio":      map[string]float64{"sync-already": 9, "sync-expression": 9, "sync-token": 1},
				"model_price":      map[string]float64{"sync-expression": 4},
				"completion_ratio": map[string]float64{"sync-token": 4},
				"cache_ratio":      map[string]float64{"sync-token": 0},
			}
		} else {
			data = []map[string]any{
				{"model_name": "sync-already", "model_ratio": 5, "completion_ratio": 3},
				{"model_name": "sync-expression", "model_ratio": 2, "model_price": 1},
				{"model_name": "sync-array-expression", "billing_mode": "tiered_expr", "billing_expr": expression, "quota_type": 1, "model_price": 0},
				{"model_name": "sync-unpriced"},
				{"model_name": "sync-invalid-expression", "billing_mode": "tiered_expr", "billing_expr": "", "model_ratio": 0},
				{"model_name": "sync-free", "model_ratio": 0, "completion_ratio": 0},
			}
		}
		encoded, err := common.Marshal(map[string]any{"success": true, "data": data})
		require.NoError(t, err)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(encoded)
	}))
	defer server.Close()
	var response struct {
		Success bool
		Data    struct {
			Differences map[string]map[string]dto.DifferenceItem
			Prices      map[string]struct {
				Current   map[string]any
				Upstreams map[string]map[string]any
			}
			TestResults []dto.TestResult `json:"test_results"`
		}
	}
	body := map[string]any{"upstreams": []map[string]any{
		{"id": -1, "name": "Expressions", "base_url": server.URL, "endpoint": "/ratio_config"},
		{"id": -2, "name": "Legacy", "base_url": server.URL, "endpoint": "/pricing"},
	}}
	recorder := modelManagementRequest(t, FetchUpstreamRatios, http.MethodPost, "/api/channel/fetch_upstream_ratios", body, &response)
	require.True(t, response.Success, recorder.Body.String())
	require.Len(t, response.Data.TestResults, 2)
	for _, result := range response.Data.TestResults {
		require.Equal(t, "success", result.Status, result.Error)
	}
	assert.NotContains(t, response.Data.Differences, "sync-already")
	assert.NotContains(t, response.Data.Differences, "sync-unpriced")
	assert.NotContains(t, response.Data.Differences, "sync-invalid-expression")
	assert.Equal(t, map[string]any{"billing_mode": "tiered_expr", "billing_expr": expression}, response.Data.Prices["sync-expression"].Upstreams["Expressions(-1)"])
	assert.NotContains(t, response.Data.Prices["sync-expression"].Upstreams, "Legacy(-2)")
	assert.Equal(t, map[string]any{"billing_mode": "tiered_expr", "billing_expr": expression}, response.Data.Prices["sync-array-expression"].Upstreams["Legacy(-2)"])
	assert.Equal(t, float64(1), response.Data.Prices["sync-token"].Upstreams["Expressions(-1)"]["model_ratio"], "unchanged base prices are included for a complete price preview")
	assert.Equal(t, float64(4), response.Data.Prices["sync-token"].Upstreams["Expressions(-1)"]["completion_ratio"])
	assert.Equal(t, float64(0), response.Data.Prices["sync-token"].Upstreams["Expressions(-1)"]["cache_ratio"])
	assert.Equal(t, float64(0), response.Data.Prices["sync-free"].Upstreams["Legacy(-2)"]["model_ratio"])
	assert.NotContains(t, response.Data.Prices, "sync-already")
	body["include_unchanged"] = true
	recorder = modelManagementRequest(t, FetchUpstreamRatios, http.MethodPost, "/api/ratio_sync/fetch", body, &response)
	require.True(t, response.Success, recorder.Body.String())
	assert.Equal(t, map[string]any{"billing_mode": "tiered_expr", "billing_expr": expression}, response.Data.Prices["sync-already"].Upstreams["Expressions(-1)"])
	assert.NotContains(t, response.Data.Prices["sync-already"].Upstreams, "Legacy(-2)")
	assert.NotContains(t, response.Data.Prices, "sync-unpriced")
	assert.NotContains(t, response.Data.Prices, "sync-invalid-expression")
	assert.NotContains(t, response.Data.Differences, "sync-already")
}

func TestPricingSyncChannelManagementUsesSavedOriginProxyAndEnabledKey(t *testing.T) {
	setupChannelCreateTest(t)
	const channelID = 82710
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodGet, r.Method)
		assert.Equal(t, "pricing.example", r.URL.Host)
		assert.Equal(t, "/prefix/v1/models", r.URL.Path)
		assert.Equal(t, "Bearer enabled-key", r.Header.Get("Authorization"))
		assert.Equal(t, "enabled-key", r.Header.Get("X-Static-Key"))
		assert.Empty(t, r.Header.Get("X-Copied"))
		assert.Empty(t, r.Header.Get("X-Browser"))
		assert.Equal(t, 1, *service.ReadChannelConcurrency(r.Context(), []int{channelID})[channelID].Current)
		_, _ = io.WriteString(w, `{"data":[{"id":"ratio-sync-test-openrouter","pricing":{"prompt":"0.000001","completion":"0.000002"}}]}`)
	}))
	defer proxy.Close()
	public := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/custom-price-source", r.URL.Path)
		assert.Empty(t, r.Header.Get("Authorization"))
		assert.Empty(t, r.Header.Get("X-Static-Key"))
		_, _ = io.WriteString(w, `{"success":true,"data":{"model_ratio":{"ratio-sync-test-manual":3}}}`)
	}))
	defer public.Close()
	channel := &model.Channel{
		Id: channelID, Type: constant.ChannelTypeOpenRouter, Name: "saved price source",
		BaseURL: common.GetPointer("http://pricing.example/prefix/"), Key: "disabled-key\nenabled-key",
		HeaderOverride: common.GetPointer(`{"X-Static-Key":"{api_key}","X-Copied":"{client_header:X-Browser}","*":""}`),
		ChannelInfo: model.ChannelInfo{
			IsMultiKey: true, MultiKeySize: 2,
			MultiKeyStatusList: map[int]int{0: common.ChannelStatusManuallyDisabled},
		},
	}
	channel.SetSetting(dto.ChannelSettings{Proxy: proxy.URL, MaxConcurrentRequests: common.GetPointer(1)})
	require.NoError(t, model.DB.Create(channel).Error)
	t.Cleanup(func() { require.NoError(t, model.DB.Delete(channel).Error) })

	var response struct {
		Success bool
		Data    struct {
			Differences map[string]map[string]dto.DifferenceItem
			TestResults []dto.TestResult `json:"test_results"`
		}
	}
	body := dto.UpstreamRequest{Upstreams: []dto.UpstreamDTO{
		{ID: channelID, Name: "Saved", BaseURL: public.URL, Endpoint: "openrouter"},
		{ID: channelID, Name: "Public", BaseURL: public.URL, Endpoint: public.URL + "/custom-price-source"},
	}}
	post := func(c *gin.Context) {
		c.Request.Header.Set("Authorization", "Bearer browser-session")
		c.Request.Header.Set("X-Browser", "browser-only")
		FetchUpstreamRatios(c)
	}
	recorder := modelManagementRequest(t, post, http.MethodPost, "/api/ratio_sync/fetch", body, &response)
	require.True(t, response.Success, recorder.Body.String())
	assert.ElementsMatch(t, []dto.TestResult{
		{Name: fmt.Sprintf("Saved(%d)", channelID), Status: "success"},
		{Name: fmt.Sprintf("Public(%d)", channelID), Status: "success"},
	}, response.Data.TestResults)
	assert.Contains(t, response.Data.Differences, "ratio-sync-test-openrouter")
	assert.Contains(t, response.Data.Differences, "ratio-sync-test-manual")
	assert.Zero(t, *service.ReadChannelConcurrency(t.Context(), []int{channelID})[channelID].Current)
}

func TestPricingSyncChannelManagementExcludesHiddenSources(t *testing.T) {
	setupChannelCreateTest(t)
	visibleURL := "https://visible-ratio-sync.example/v1"
	hiddenURL := "https://hidden-ratio-sync.example/v1"
	visible := &model.Channel{
		Name: "visible ratio source", Type: constant.ChannelTypeOpenAI,
		Key: "visible-ratio-key", Models: "visible-model", Group: "default",
		Status: common.ChannelStatusEnabled, BaseURL: &visibleURL,
	}
	hidden := &model.Channel{
		Name: "hidden ratio source", Type: constant.ChannelTypeOpenAI,
		Key: "hidden-ratio-key", Models: "hidden-model", Group: "default",
		Status: common.ChannelStatusEnabled, Hidden: true, BaseURL: &hiddenURL,
	}
	require.NoError(t, visible.Insert())
	require.NoError(t, hidden.Insert())
	t.Cleanup(func() {
		_, err := model.BatchDeleteChannels([]int{visible.Id, hidden.Id})
		assert.NoError(t, err)
	})
	observer := observeChannelQueries(t)
	readSources := func() []dto.SyncableChannel {
		t.Helper()
		recorder := httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(recorder)
		ctx.Request = httptest.NewRequest(http.MethodGet, "/api/ratio_sync/channels", nil)
		GetSyncableChannels(ctx)
		var response struct {
			Success bool                  `json:"success"`
			Data    []dto.SyncableChannel `json:"data"`
		}
		require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
		require.True(t, response.Success, recorder.Body.String())
		return response.Data
	}
	sources := readSources()
	ids := make([]int, 0, len(sources))
	for _, channel := range sources {
		ids = append(ids, channel.ID)
		if channel.ID == visible.Id {
			assert.Equal(t, visible.Name, channel.Name)
			assert.Equal(t, visibleURL, channel.BaseURL)
			assert.Equal(t, common.ChannelStatusEnabled, channel.Status)
			assert.Equal(t, constant.ChannelTypeOpenAI, channel.Type)
		}
	}
	assert.ElementsMatch(t, []int{visible.Id, officialRatioPresetID, modelsDevPresetID}, ids)
	_, allocations, _, allocationRows := observer.snapshot()
	assert.Zero(t, allocations, "price-source names do not require allocation reads")
	assert.Zero(t, allocationRows)

	require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", hidden.Id).Update("hidden", false).Error)
	sources = readSources()
	ids = ids[:0]
	for _, channel := range sources {
		ids = append(ids, channel.ID)
	}
	assert.Contains(t, ids, hidden.Id, "unhiding restores the existing source")
}
