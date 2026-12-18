package controller

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	taskdto "github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	pluginruntime "github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/relay"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relay/requestplugin"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/setting/request_plugin_setting"

	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestTaskErrorResponseSanitizesOnlyUpstreamCopies(t *testing.T) {
	require.NoError(t, i18n.Init())
	savedRetryCodes := operation_setting.AutomaticRetryStatusCodesToString()
	t.Cleanup(func() { require.NoError(t, operation_setting.AutomaticRetryStatusCodesFromString(savedRetryCodes)) })
	require.NoError(t, operation_setting.AutomaticRetryStatusCodesFromString("400,403"))
	const privateDetail = "Provider credits exhausted; visit https://private.example/upgrade sk-task-secret"
	for _, tc := range []struct {
		name     string
		status   int
		code     string
		category model.UpstreamErrorCategory
		cause    error
	}{
		{name: "rejected", status: http.StatusBadRequest, code: "provider_code", category: model.UpstreamErrorRejected},
		{name: "forbidden without cause", status: http.StatusForbidden, code: "provider_code", category: model.UpstreamErrorRejected},
		{name: "rate limited", status: http.StatusTooManyRequests, code: "provider_code", category: model.UpstreamErrorRateLimit, cause: errors.New(privateDetail)},
		{name: "unavailable", status: http.StatusBadGateway, code: "provider_code", category: model.UpstreamErrorUnavailable, cause: errors.New(privateDetail)},
		{name: "provider code is not trusted", status: http.StatusForbidden, code: privateDetail, category: model.UpstreamErrorRejected},
		{name: "provider pricing code is not trusted", status: http.StatusBadRequest, code: "model_price_error", category: model.UpstreamErrorRejected},
		{name: "provider cannot inherit another error's response provenance", status: http.StatusForbidden, code: "provider_code", category: model.UpstreamErrorRejected,
			cause: service.TaskErrorFromAPIError(types.NewErrorWithStatusCode(errors.New(privateDetail), types.ErrorCodeInsufficientUserQuota, http.StatusForbidden)).Error},
		{name: "provider local-looking cause is not trusted", status: http.StatusForbidden, code: string(types.ErrorCodeChannelCapacitySaturated), category: model.UpstreamErrorRejected,
			cause: types.NewErrorWithStatusCode(errors.New(privateDetail), types.ErrorCodeChannelCapacitySaturated, http.StatusTooManyRequests)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			response := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(response)
			c.Request = httptest.NewRequest(http.MethodPost, "/task/submit", nil)
			c.Request.Header.Set("Accept-Language", i18n.LangEn)
			c.Set(common.RequestIdKey, "task-safe-response")
			original := &taskdto.TaskError{Code: tc.code, Message: privateDetail, Data: map[string]any{"detail": privateDetail}, StatusCode: tc.status, Error: tc.cause}
			before := *original
			beforeData, err := common.Marshal(original.Data)
			require.NoError(t, err)
			respondTaskError(c, original)
			assert.Equal(t, tc.status, response.Code)
			var wire taskdto.TaskError
			require.NoError(t, common.Unmarshal(response.Body.Bytes(), &wire))
			assert.Equal(t, string(tc.category), wire.Code)
			assert.Equal(t, model.CurrentRequestPolicy().UpstreamErrorMessage(tc.category, i18n.LangEn)+" (request id: task-safe-response)", wire.Message)
			assert.Nil(t, wire.Data)
			assert.NotContains(t, response.Body.String(), "private.example")
			assert.NotContains(t, response.Body.String(), "sk-task-secret")
			assert.Equal(t, before, *original, "retry, logs and accounting must retain the original error")
			afterData, err := common.Marshal(original.Data)
			require.NoError(t, err)
			assert.Equal(t, beforeData, afterData)
		})
	}
	for _, tc := range []struct {
		code, message string
		status        int
		fromAPIError  bool
	}{
		{code: "invalid_request", message: "A reference image is required", status: http.StatusBadRequest},
		{code: string(types.ErrorCodeRequestRejected), message: "Configured request-plugin rejection", status: http.StatusBadRequest},
		{code: string(types.ErrorCodeRequestPluginFailed), message: "Configured request-plugin failure", status: http.StatusInternalServerError},
		{code: string(types.ErrorCodeChannelCapacitySaturated), message: "Local channel capacity reached", status: http.StatusTooManyRequests},
		{code: string(types.ErrorCodeInsufficientUserQuota), message: "Insufficient local quota", status: http.StatusForbidden, fromAPIError: true},
		{code: string(types.ErrorCodeRequestRejected), message: "Configured egress rejection", status: http.StatusBadRequest, fromAPIError: true},
	} {
		t.Run(tc.code, func(t *testing.T) {
			response := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(response)
			c.Request = httptest.NewRequest(http.MethodPost, "/task/submit", nil)
			original := &taskdto.TaskError{Code: tc.code, Message: tc.message, Data: "validation details", LocalError: true, StatusCode: tc.status}
			if tc.fromAPIError {
				cause := errors.New(tc.message)
				original = service.TaskErrorFromAPIError(types.NewErrorWithStatusCode(cause, types.ErrorCode(tc.code), tc.status))
				assert.False(t, original.LocalError, "response provenance must preserve existing retry and health behavior")
				assert.ErrorIs(t, original.Error, cause)
				if tc.code == string(types.ErrorCodeInsufficientUserQuota) {
					c.Set("channel_id", 908)
					assert.Equal(t, service.PolicyDecision{Action: "retry", Reason: "retry_status_matched", Source: "system"}, decideTaskRetry(c, original, 1))
					assert.Equal(t, []int{908}, service.RequestPolicy(c).FailedChannelIDs)
				}
			}
			before := *original
			respondTaskError(c, original)
			assert.Equal(t, tc.status, response.Code)
			expected, err := common.Marshal(before)
			require.NoError(t, err)
			assert.JSONEq(t, string(expected), response.Body.String())
			assert.Equal(t, before, *original)
		})
	}
}

func TestNativeTaskSubmissionErrorUsesSafeUpstreamProjection(t *testing.T) {
	require.NoError(t, i18n.Init())
	const source = `
export const meta = {apiVersion:1,key:"safe-native-error",name:"Safe native error",version:"1.0.0",author:{name:"Test"},models:["model"],fetchMode:"per_task"};
export function buildSubmitRequest(){return {url:"https://example.com"};}
export function parseSubmitResponse(){return {taskId:"one"};}
export function buildQueryRequest(){return {url:"https://example.com"};}
export function parseTaskResult(){return {status:"SUCCESS"};}
`
	const privateDetail = "Private account https://private.example/job sk-native-secret"
	for _, renderer := range []string{"fallback", "native"} {
		pluginSource := source
		if renderer == "native" {
			pluginSource += `export const native = {error:function(ctx,error){return {message:error.message,requestId:error.requestId};}};`
		}
		plugin, err := pluginruntime.CompilePlugin(pluginSource, pluginruntime.Options{})
		require.NoError(t, err)
		for _, status := range []int{http.StatusBadRequest, http.StatusUnauthorized, http.StatusForbidden} {
			t.Run(fmt.Sprintf("%s/%d", renderer, status), func(t *testing.T) {
				response := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(response)
				c.Request = httptest.NewRequest(http.MethodPost, "/vendor/jobs", nil)
				c.Request.Header.Set("Accept-Language", i18n.LangEn)
				c.Set(common.RequestIdKey, "native-safe-response")
				c.Set(pluginruntime.ContextKeyPinnedRoute, pluginruntime.PinnedRoute{Plugin: plugin})
				c.Set(pluginruntime.ContextKeyRouteRequest, pluginruntime.RouteRequestContext{Path: "/vendor/jobs", Method: http.MethodPost})
				original := &taskdto.TaskError{Code: "provider_code", Message: privateDetail, Data: privateDetail, StatusCode: status}
				before := *original
				respondTaskSubmissionError(c, original)
				assert.Equal(t, status, response.Code)
				var wire map[string]any
				require.NoError(t, common.Unmarshal(response.Body.Bytes(), &wire))
				baseMessage := model.CurrentRequestPolicy().UpstreamErrorMessage(model.UpstreamErrorRejected, i18n.LangEn)
				if renderer == "native" {
					assert.Equal(t, map[string]any{
						"message":   baseMessage,
						"requestId": "native-safe-response",
					}, wire)
				} else {
					expectedCode := map[int]string{
						http.StatusBadRequest:   "invalid_request",
						http.StatusUnauthorized: "authentication_error",
						http.StatusForbidden:    "permission_denied",
					}[status]
					assert.Equal(t, map[string]any{
						"code":    expectedCode,
						"message": baseMessage + " (request id: native-safe-response)",
						"data":    nil,
					}, wire)
				}
				assert.NotContains(t, response.Body.String(), "private.example")
				assert.NotContains(t, response.Body.String(), "sk-native-secret")
				assert.Equal(t, before, *original, "projection must not alter retry, logging or accounting input")
			})
		}
	}
}

func TestTaskPricingErrorsPreserveLocalResponses(t *testing.T) {
	require.NoError(t, i18n.Init())
	savedConfig := map[string]string{}
	require.NoError(t, config.GlobalConfig.SaveToDB(func(key, value string) error {
		savedConfig[key] = value
		return nil
	}))
	savedRatios, savedPrices := ratio_setting.ModelRatio2JSONString(), ratio_setting.ModelPrice2JSONString()
	savedSelfUse := operation_setting.SelfUseModeEnabled
	savedRetryCodes := operation_setting.AutomaticRetryStatusCodesToString()
	operation_setting.SelfUseModeEnabled = false
	t.Cleanup(func() {
		require.NoError(t, config.GlobalConfig.LoadFromDB(savedConfig))
		require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(savedRatios))
		require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(savedPrices))
		operation_setting.SelfUseModeEnabled = savedSelfUse
		require.NoError(t, operation_setting.AutomaticRetryStatusCodesFromString(savedRetryCodes))
	})
	require.NoError(t, operation_setting.AutomaticRetryStatusCodesFromString("400"))
	require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(`{}`))
	require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{}`))
	const modelName = "local-price-model"
	const source = `
export const meta = {apiVersion:1,key:"local-price",name:"Local Price",version:"1.0.0",author:{name:"Test"},models:["local-price-model"],fetchMode:"per_task",usageSchema:{seconds:{type:"number",unit:"second",description:"Video generation unit price"}}};
export function buildSubmitRequest(ctx){return {url:ctx.baseUrl+"/submit",method:"POST",body:{model:ctx.model},action:"text_to_video"};}
export function parseSubmitResponse(){return {taskId:"1"};}
export function buildQueryRequest(){return {url:"https://provider.example/query"};}
export function parseTaskResult(){return {status:"SUCCESS"};}
export function extractUsage(){return {seconds:2};}
`
	for _, tc := range []struct {
		name, expression, message string
		legacy, shared            bool
	}{
		{name: "ordinary chat expression", expression: `tier("chat", p * 2)`},
		{name: "fixed task expression", expression: `tier("fixed", fixed(1))`, message: "fixed pricing is not supported for task usage expressions"},
		{name: "missing task expression", message: "task model local-price-model has no usage expression or meter"},
		{name: "incompatible shared schema", expression: `tier("shared", u("credits"))`, shared: true, message: "task model local-price-model pricing is not configured for plugin local-price"},
		{name: "negative task expression", expression: `tier("negative", -1)`, message: "negative task expression result"},
		{name: "missing legacy price", legacy: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mode := billing_setting.BillingModeTieredExpr
			if tc.legacy {
				mode = billing_setting.BillingModeRatio
			}
			modes, err := common.Marshal(map[string]string{modelName: mode})
			require.NoError(t, err)
			expressions := map[string]string{}
			if tc.expression != "" {
				expressions[modelName] = tc.expression
			}
			rawExpressions, err := common.Marshal(expressions)
			require.NoError(t, err)
			require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{
				"billing_setting.billing_mode": string(modes), "billing_setting.billing_expr": string(rawExpressions),
				billing_setting.PluginBillingExprOption: `{}`, "group_ratio_setting.group_ratio": `{"default":1}`,
			}))
			registry := pluginruntime.NewRegistry()
			plugin, err := registry.Register(source, pluginruntime.Options{})
			require.NoError(t, err)
			if tc.shared {
				_, err = registry.Register(strings.Replace(source, `key:"local-price"`, `key:"other-price"`, 1), pluginruntime.Options{})
				require.NoError(t, err)
			}
			response := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(response)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", nil)
			c.Request.Header.Set("Accept-Language", i18n.LangEn)
			common.SetContextKey(c, constant.ContextKeyOriginalModel, modelName)
			common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, "https://provider.example")
			c.Set("task_request", map[string]any{"prompt": "A test video"})
			c.Set(pluginruntime.ContextKeyPinnedPlugin, pluginruntime.PinnedPlugin{Generation: registry.Generation(), Plugin: plugin})
			info := &relaycommon.RelayInfo{OriginModelName: modelName, UserGroup: "default", UsingGroup: "default", TaskRelayInfo: &relaycommon.TaskRelayInfo{PublicTaskID: "task_local_price"}}
			result, taskErr := relay.RelayTaskSubmit(c, info)
			require.Nil(t, result)
			require.NotNil(t, taskErr)
			require.Equal(t, "model_price_error", taskErr.Code)
			assert.False(t, taskErr.LocalError, "outbound provenance must not change retry or channel-health classification")
			assert.Nil(t, info.Billing, "pricing rejection must precede reservation and upstream submission")
			wantMessage := tc.message
			if tc.name == "ordinary chat expression" {
				wantMessage = i18n.T(c, i18n.MsgRelayTaskPriceNotConfigured, map[string]any{"Model": modelName, "Plugin": "local-price"})
			} else if tc.legacy {
				wantMessage = i18n.T(c, i18n.MsgRelayModelPriceNotConfigured, map[string]any{"Model": modelName})
			}
			assert.Equal(t, wantMessage, taskErr.Message)
			c.Set("channel_id", 907)
			assert.Equal(t, service.PolicyDecision{Action: "retry", Reason: "retry_status_matched", Source: "system"}, decideTaskRetry(c, taskErr, 1), "configured HTTP 400 retries retain their prior behavior")
			assert.Equal(t, []int{907}, service.RequestPolicy(c).FailedChannelIDs, "channel failure tracking retains the original classification")
			before := *taskErr
			respondTaskError(c, taskErr)
			assert.Equal(t, http.StatusBadRequest, response.Code)
			var wire taskdto.TaskError
			require.NoError(t, common.Unmarshal(response.Body.Bytes(), &wire))
			assert.Equal(t, "model_price_error", wire.Code)
			assert.Equal(t, wantMessage, wire.Message)
			assert.Equal(t, before, *taskErr)
		})
	}
}

func TestTaskResponseStatusUsesCustomRuleMappingOnOutboundCopyOnly(t *testing.T) {
	require.NoError(t, i18n.Init())
	db, _ := newAuditTestDatabase(t, "sqlite", "")
	useLogExportDatabases(t, db, db, common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
	require.NoError(t, db.AutoMigrate(&model.Option{}))
	previousPolicy := maps.Clone(model.CurrentRequestPolicy().Options)
	common.OptionMapRWMutex.Lock()
	previousOptions := common.OptionMap
	common.OptionMap = maps.Clone(previousOptions)
	if common.OptionMap == nil {
		common.OptionMap = make(map[string]string)
	}
	maps.Copy(common.OptionMap, previousPolicy)
	common.OptionMapRWMutex.Unlock()
	t.Cleanup(func() {
		require.NoError(t, model.UpdateRequestPolicyOptions(previousPolicy, i18n.LangEn))
		common.OptionMapRWMutex.Lock()
		common.OptionMap = previousOptions
		common.OptionMapRWMutex.Unlock()
	})
	require.NoError(t, model.UpdateRequestPolicyOptions(map[string]string{
		model.UpstreamErrorCustomRulesOption: `[{"id":"mj-429","name":"MJ 429","match_status_codes":"400","match_pattern":"quota exhausted","response_status":429,"response_code":"custom_rate_limit","response_message":"Custom mapped message."}]`,
	}, i18n.LangEn))
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/task/submit", nil)
	c.Request.Header.Set("Accept-Language", i18n.LangEn)
	for _, tc := range []struct {
		name, code, message string
		status              int
	}{{name: "upstream 400 mapped to 429", code: "provider_code", message: "quota exhausted for https://private.example", status: http.StatusBadRequest}} {
		t.Run(tc.name, func(t *testing.T) {
			original := &taskdto.TaskError{Code: tc.code, Message: tc.message, StatusCode: tc.status}
			before := *original
			clientError := projectedUpstreamTaskError(c, original)
			assert.Equal(t, http.StatusTooManyRequests, clientError.StatusCode, "outbound copy carries the rule response status")
			assert.Equal(t, "custom_rate_limit", clientError.Code)
			assert.Contains(t, clientError.Message, "Custom mapped message.")
			assert.NotContains(t, clientError.Message, "private.example")
			assert.Equal(t, before, *original, "retry and accounting keep the original error")
		})
	}
}

func TestMidjourneyPreservesLocalValidation(t *testing.T) {
	require.NoError(t, i18n.Init())
	for _, tc := range []struct {
		name, body, description string
	}{
		{name: "empty prompt", body: `{}`, description: "prompt_is_required"},
		{name: "invalid JSON", body: `{`, description: "bind_request_body_failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			response := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(response)
			c.Request = httptest.NewRequest(http.MethodPost, "/mj/submit/imagine", strings.NewReader(tc.body))
			c.Request.Header.Set("Content-Type", "application/json")
			c.Request.Header.Set("Accept-Language", i18n.LangEn)
			common.SetContextKey(c, constant.ContextKeyUserSetting, dto.UserSetting{Language: i18n.LangEn})
			t.Cleanup(func() { common.CleanupBodyStorage(c) })
			RelayMidjourney(c)
			assert.Equal(t, http.StatusBadRequest, response.Code)
			var wire map[string]any
			require.NoError(t, common.Unmarshal(response.Body.Bytes(), &wire))
			assert.Equal(t, map[string]any{
				"description": tc.description + " ",
				"type":        "upstream_error",
				"code":        float64(constant.MjRequestError),
			}, wire)
			assert.Zero(t, service.RequestPolicy(c).Attempts, "validation must fail before contacting upstream")
		})
	}
}

func TestMidjourneyReturnedErrorSanitizesProviderProse(t *testing.T) {
	require.NoError(t, i18n.Init())
	db, _ := newAuditTestDatabase(t, "sqlite", "")
	useLogExportDatabases(t, db, db, common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
	require.NoError(t, db.AutoMigrate(&model.User{}))
	originalPrice := ratio_setting.ModelPrice2JSONString()
	require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{"mj_imagine":0}`))
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(originalPrice)) })
	user := &model.User{Username: "mj-safe-owner", AffCode: "mj-safe-owner", Group: "default", Status: common.UserStatusEnabled, Quota: 100}
	require.NoError(t, db.Create(user).Error)
	const privateDetail = "Buy credits at https://private.example/upgrade sk-mj-secret"
	const callback = "test:mj-returned-error"
	require.NoError(t, db.Callback().Query().Before("gorm:query").Register(callback, func(tx *gorm.DB) {
		if tx.Statement.Table == "users" {
			tx.AddError(errors.New(privateDetail))
		}
	}))
	t.Cleanup(func() { assert.NoError(t, db.Callback().Query().Remove(callback)) })
	response := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(response)
	c.Request = httptest.NewRequest(http.MethodPost, "/mj/submit/imagine", strings.NewReader(`{"prompt":"a small test image"}`))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Request.Header.Set("Accept-Language", i18n.LangEn)
	c.Set(common.RequestIdKey, "mj-safe-response")
	c.Set("id", user.Id)
	common.SetContextKey(c, constant.ContextKeyUserSetting, dto.UserSetting{Language: i18n.LangEn})
	common.SetContextKey(c, constant.ContextKeyOriginalModel, "mj_imagine")
	common.SetContextKey(c, constant.ContextKeyUsingGroup, "default")
	common.SetContextKey(c, constant.ContextKeyUserGroup, "default")
	t.Cleanup(func() { common.CleanupBodyStorage(c) })
	RelayMidjourney(c)
	assert.Equal(t, http.StatusBadRequest, response.Code, "preserve the returned Midjourney error's existing HTTP mapping")
	assert.NotContains(t, response.Body.String(), "private.example")
	assert.NotContains(t, response.Body.String(), "sk-mj-secret")
	assert.Contains(t, response.Body.String(), "mj-safe-response")
	var wire map[string]any
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &wire))
	assert.Equal(t, map[string]any{
		"description": model.CurrentRequestPolicy().UpstreamErrorMessage(model.UpstreamErrorRejected, i18n.LangEn) + " (request id: mj-safe-response)",
		"type":        "upstream_error",
		"code":        float64(4),
	}, wire)
}

func TestMidjourneySubmitErrorResponses(t *testing.T) {
	require.NoError(t, i18n.Init())
	db, _ := newAuditTestDatabase(t, "sqlite", "")
	useLogExportDatabases(t, db, db, common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.Midjourney{}, &model.Option{}, &model.SystemTask{}, &model.SystemTaskLock{}, &model.Channel{}))
	previousPolicy := maps.Clone(model.CurrentRequestPolicy().Options)
	common.OptionMapRWMutex.Lock()
	previousOptions := common.OptionMap
	common.OptionMap = maps.Clone(previousOptions)
	if common.OptionMap == nil {
		common.OptionMap = make(map[string]string)
	}
	maps.Copy(common.OptionMap, previousPolicy)
	common.OptionMapRWMutex.Unlock()
	t.Cleanup(func() {
		require.NoError(t, model.UpdateRequestPolicyOptions(previousPolicy, i18n.LangEn))
		common.OptionMapRWMutex.Lock()
		common.OptionMap = previousOptions
		common.OptionMapRWMutex.Unlock()
	})
	require.NoError(t, model.UpdateRequestPolicyOptions(map[string]string{
		model.UpstreamErrorMessagesOption: `{"upstream_rate_limit":"Site MJ rate limit.","upstream_unavailable":"Site MJ unavailable.","upstream_rejected":"Site MJ rejected."}`,
	}, i18n.LangEn))
	savedConfig := map[string]string{}
	require.NoError(t, config.GlobalConfig.SaveToDB(func(key, value string) error {
		savedConfig[key] = value
		return nil
	}))
	savedPrices, savedQuotaPerUnit := ratio_setting.ModelPrice2JSONString(), common.QuotaPerUnit
	common.QuotaPerUnit = 500000
	t.Cleanup(func() {
		require.NoError(t, config.GlobalConfig.LoadFromDB(savedConfig))
		require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(savedPrices))
		common.QuotaPerUnit = savedQuotaPerUnit
	})
	require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{
		"group_ratio_setting.group_ratio": `{"default":1}`, "group_ratio_setting.group_group_ratio": `{}`,
	}))
	const privateDetail = "Buy credits at https://private.example/upgrade sk-mj-secret"
	for _, tc := range []struct {
		name, body, price, message string
		status, code, calls        int
		upstreamStatus             int
		stored                     bool
		swapFace                   bool
		noChargeCheck              bool
		clientCode                 int
		upload                     bool
		modal                      bool
		plusAction                 bool
		plusCustomID               string
		originStatus               string
		wantTaskStatus             string
		rawBody                    string
	}{
		{name: "parsed rate limit", status: http.StatusTooManyRequests, code: 30, calls: 1, stored: true, price: "0.01",
			body: `{"code":30,"description":"` + privateDetail + `","result":"private-result","properties":{"detail":"` + privateDetail + `"}}`, message: "Site MJ rate limit. (request id: mj-submit-error)"},
		{name: "HTTP 200 business rate limit", upstreamStatus: http.StatusOK, status: http.StatusTooManyRequests, code: 30, calls: 1, stored: true, price: "0.01",
			body: `{"code":30,"description":"` + privateDetail + `","result":"private-result","properties":{"detail":"` + privateDetail + `"}}`, message: "Site MJ rate limit. (request id: mj-submit-error)"},
		{name: "non JSON bad gateway", status: http.StatusBadGateway, code: constant.MjErrorUnknown, calls: 1, price: "0.01",
			body: "<html>" + privateDetail + "</html>", message: "Site MJ unavailable. (request id: mj-submit-error)"},
		{name: "SwapFace HTTP 200 business rate limit", upstreamStatus: http.StatusOK, status: http.StatusTooManyRequests, code: 30, calls: 1, stored: true, price: "0.01", swapFace: true,
			body: `{"code":30,"description":"` + privateDetail + `","result":"private-result","properties":{"detail":"` + privateDetail + `"}}`, message: "Site MJ rate limit. (request id: mj-submit-error)"},
		{name: "SwapFace queued", status: http.StatusOK, code: 22, calls: 1, price: "0.01", swapFace: true, clientCode: 22,
			body: `{"code":22,"description":"queued","result":"job-22"}`},
		{name: "SwapFace non JSON bad gateway", status: http.StatusBadGateway, code: constant.MjErrorUnknown, calls: 1, price: "0.01", swapFace: true,
			body: "<html>" + privateDetail + "</html>", message: "Site MJ unavailable. (request id: mj-submit-error)"},
		{name: "local pricing overflow", status: http.StatusBadRequest, code: 4, price: "5000",
			message: "quota conversion (QuotaFromFloat) overflow: original=2.5e+09, clamped=2147483647 "},
		{name: "local SwapFace pricing overflow", status: http.StatusBadRequest, code: 4, price: "5000", swapFace: true,
			message: "quota conversion (QuotaFromFloat) overflow: original=2.5e+09, clamped=2147483647 "},
		{name: "HTTP 200 unparsable body is a bad request", upstreamStatus: http.StatusOK, status: http.StatusBadRequest, code: constant.MjErrorUnknown, calls: 1, price: "0.01",
			body: "<html>" + privateDetail + "</html>", message: "Site MJ rejected. (request id: mj-submit-error)"},
		{name: "SwapFace HTTP 200 unparsable body is a bad request", upstreamStatus: http.StatusOK, status: http.StatusBadRequest, code: constant.MjErrorUnknown, calls: 1, price: "0.01", swapFace: true,
			body: "<html>" + privateDetail + "</html>", message: "Site MJ rejected. (request id: mj-submit-error)"},
		{name: "HTTP 200 code 21 FAILURE is rejected", upstreamStatus: http.StatusOK, status: http.StatusBadRequest, code: 21, calls: 1, stored: true, price: "0.01",
			body: `{"code":21,"description":"` + privateDetail + `","result":"private-result","properties":{"status":"FAILURE"}}`, message: "Site MJ rejected. (request id: mj-submit-error)"},
		{name: "SwapFace HTTP 200 code 1 FAILURE is rejected without charging", upstreamStatus: http.StatusOK, status: http.StatusBadRequest, code: 1, calls: 1, stored: true, price: "0.01", swapFace: true, noChargeCheck: true,
			body: `{"code":1,"description":"` + privateDetail + `","result":"private-result","properties":{"status":"FAILURE"}}`, message: "Site MJ rejected. (request id: mj-submit-error)"},
		{name: "HTTP 500 code 1 does not succeed", upstreamStatus: http.StatusInternalServerError, status: http.StatusInternalServerError, code: 1, calls: 1, stored: true, price: "0.01",
			body: `{"code":1,"description":"` + privateDetail + `","result":"private-result"}`, message: "Site MJ unavailable. (request id: mj-submit-error)"},
		{name: "upload HTTP 500 code 1 does not succeed", upstreamStatus: http.StatusInternalServerError, status: http.StatusInternalServerError, code: 1, calls: 1, stored: true, price: "0.01", upload: true,
			body: `{"code":1,"description":"` + privateDetail + `","result":"private-result"}`, message: "Site MJ unavailable. (request id: mj-submit-error)"},
		{name: "upload HTTP 200 code 1 FAILURE is rejected", upstreamStatus: http.StatusOK, status: http.StatusBadRequest, code: 1, calls: 1, stored: true, price: "0.01", upload: true,
			body: `{"code":1,"description":"` + privateDetail + `","result":"private-result","properties":{"status":"FAILURE"}}`, message: "Site MJ rejected. (request id: mj-submit-error)"},
		{name: "HTTP 200 code 22 queued", status: http.StatusOK, code: 22, calls: 1, price: "0.01", clientCode: 1,
			body: `{"code":22,"description":"queued","result":"job-22"}`},
		{name: "HTTP 200 code 21 in progress is rewritten for imagine", status: http.StatusOK, code: 21, calls: 1, price: "0.01", clientCode: 1, wantTaskStatus: "IN_PROGRESS",
			body: `{"code":21,"description":"running","result":"job-21","properties":{"status":"IN_PROGRESS","imageUrl":"https://example.com/a.png"}}`},
		{name: "HTTP 200 code 21 SUCCESS keeps 21 for exempt InPaint action", status: http.StatusOK, code: 21, calls: 1, price: "0.01", clientCode: 21, plusAction: true, plusCustomID: "MJ::JOB::Inpaint::1::3dbbd469-36af-4a0f-8f02-df6c579e7011", originStatus: "SUCCESS", wantTaskStatus: "SUCCESS",
			body: `{"code":21,"description":"done","result":"job-21","properties":{"status":"SUCCESS","imageUrl":"https://example.com/a.png"}}`},
		{name: "upload accepted keeps result array and extra fields", status: http.StatusOK, code: 1, calls: 1, price: "0.01", upload: true, wantTaskStatus: "SUCCESS",
			body:    `{"code":1,"description":"ok","result":["a","b"],"extraField":"kept"}`,
			rawBody: `{"code":1,"description":"ok","result":["a","b"],"extraField":"kept"}`},
		{name: "imagine accepted keeps extra fields", status: http.StatusOK, code: 1, calls: 1, price: "0.01", wantTaskStatus: "",
			body:    `{"code":1,"description":"ok","result":"job-1","version":"v6","extraField":{"a":1}}`,
			rawBody: `{"code":1,"description":"ok","result":"job-1","version":"v6","extraField":{"a":1}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			modelName, path := "mj_imagine", "/mj/submit/imagine"
			requestBody := `{"prompt":"a small test image"}`
			if tc.swapFace {
				modelName, path = "swap_face", "/mj/insight-face/swap"
				requestBody = `{"sourceBase64":"c291cmNl","targetBase64":"dGFyZ2V0"}`
			}
			if tc.upload {
				modelName, path = "mj_upload", "/mj/submit/upload-discord-images"
				requestBody = `{"base64Array":["aW1hZ2U="]}`
			}
			if tc.modal {
				path = "/mj/submit/modal"
				requestBody = `{"taskId":"job-21","prompt":"big"}`
			}
			if tc.plusAction {
				modelName, path = "mj_inpaint", "/mj/submit/action"
				requestBody = `{"customId":"` + tc.plusCustomID + `","taskId":"job-21"}`
			}
			require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{"`+modelName+`":`+tc.price+`}`))
			user := &model.User{Username: "mj-" + strings.ReplaceAll(tc.name, " ", "-"), AffCode: tc.name, Group: "default", Status: common.UserStatusEnabled, Quota: 1000000}
			require.NoError(t, db.Create(user).Error)
			if tc.plusAction {
				channel := &model.Channel{Name: "mj-origin-" + tc.name, Type: constant.ChannelTypeMidjourney, Key: "mj-origin-key", Models: "mj_inpaint", Group: "default", Status: common.ChannelStatusEnabled, BaseURL: common.GetPointer("https://origin.invalid")}
				require.NoError(t, db.Create(channel).Error)
				origin := &model.Midjourney{UserId: user.Id, Code: 1, Action: constant.MjActionImagine, MjId: "job-21", Prompt: "a small test image", Status: tc.originStatus, Progress: "100%", ChannelId: channel.Id}
				require.NoError(t, db.Create(origin).Error)
			}
			upstreamStatus := tc.upstreamStatus
			if upstreamStatus == 0 {
				upstreamStatus = tc.status
			}
			var calls atomic.Int32
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				assert.Equal(t, path, r.URL.Path)
				if tc.swapFace {
					var request taskdto.SwapFaceRequest
					assert.NoError(t, common.DecodeJson(r.Body, &request))
					assert.Equal(t, "c291cmNl", request.SourceBase64)
					assert.Equal(t, "dGFyZ2V0", request.TargetBase64)
				} else if tc.upload {
					var request map[string]any
					assert.NoError(t, common.DecodeJson(r.Body, &request))
					assert.Contains(t, request, "base64Array")
				} else if tc.modal {
					var request taskdto.MidjourneyRequest
					assert.NoError(t, common.DecodeJson(r.Body, &request))
					assert.Equal(t, "job-21", request.TaskId)
				} else if tc.plusAction {
					var request taskdto.MidjourneyRequest
					assert.NoError(t, common.DecodeJson(r.Body, &request))
					assert.Equal(t, tc.plusCustomID, request.CustomId)
				} else {
					var request taskdto.MidjourneyRequest
					assert.NoError(t, common.DecodeJson(r.Body, &request))
					assert.Equal(t, "a small test image", request.Prompt)
				}
				w.WriteHeader(upstreamStatus)
				_, _ = w.Write([]byte(tc.body))
			}))
			t.Cleanup(upstream.Close)
			response := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(response)
			c.Request = httptest.NewRequest(http.MethodPost, path, strings.NewReader(requestBody))
			c.Request.Header.Set("Content-Type", "application/json")
			c.Request.Header.Set("Accept-Language", i18n.LangEn)
			c.Set(common.RequestIdKey, "mj-submit-error")
			c.Set("id", user.Id)
			c.Set("channel_id", 143)
			c.Set("base_url", upstream.URL)
			common.SetContextKey(c, constant.ContextKeyChannelType, constant.ChannelTypeMidjourney)
			common.SetContextKey(c, constant.ContextKeyChannelSetting, dto.ChannelSettings{UpstreamFirstByteTimeoutSeconds: common.GetPointer(0)})
			common.SetContextKey(c, constant.ContextKeyUserSetting, dto.UserSetting{Language: i18n.LangEn})
			common.SetContextKey(c, constant.ContextKeyOriginalModel, modelName)
			common.SetContextKey(c, constant.ContextKeyUsingGroup, "default")
			common.SetContextKey(c, constant.ContextKeyUserGroup, "default")
			t.Cleanup(func() { common.CleanupBodyStorage(c) })
			if tc.plusAction {
				// The exempt action resolves its origin channel and base URL from the
				// stored task instead of the request context; point it at the mock.
				var originChannel model.Channel
				require.NoError(t, db.First(&originChannel).Error)
				require.NoError(t, db.Model(&model.Channel{}).Where("id = ?", originChannel.Id).Update("base_url", upstream.URL).Error)
			}
			RelayMidjourney(c)
			assert.Equal(t, tc.status, response.Code)
			var wire map[string]any
			require.NoError(t, common.Unmarshal(response.Body.Bytes(), &wire))
			if tc.code == 22 && tc.status == http.StatusOK && tc.clientCode != 0 {
				// ordinary Submit remaps the queued code 22 to 1 in the compact body;
				// SwapFace streams the original body and keeps 22.
				wantClientCode := 1
				if tc.swapFace {
					wantClientCode = 22
				}
				assert.Equal(t, tc.clientCode, wantClientCode)
				assert.Equal(t, float64(wantClientCode), wire["code"], "upstream 22 is rewritten for ordinary Submit; SwapFace keeps 22")
				assert.Equal(t, "job-22", wire["result"])
				assert.Equal(t, "queued", wire["description"])
				assert.True(t, service.RequestPolicy(c).Successful)
				var queued []model.Midjourney
				require.NoError(t, db.Where("user_id = ?", user.Id).Find(&queued).Error)
				require.Len(t, queued, 1)
				assert.Equal(t, 22, queued[0].Code, "stored task keeps the upstream code")
				assert.Equal(t, "0%", queued[0].Progress, "an accepted queued task stays unfinished for polling")
				return
			}
			if tc.rawBody != "" {
				assert.JSONEq(t, tc.rawBody, response.Body.String(), "accepted responses pass through the upstream body")
				assert.True(t, service.RequestPolicy(c).Successful)
				var acceptedTasks []model.Midjourney
				require.NoError(t, db.Where("user_id = ?", user.Id).Find(&acceptedTasks).Error)
				require.Len(t, acceptedTasks, 1)
				assert.Equal(t, tc.code, acceptedTasks[0].Code)
				assert.Equal(t, tc.wantTaskStatus, acceptedTasks[0].Status)
				return
			}
			if tc.clientCode != 0 {
				assert.Equal(t, tc.status, response.Code)
				assert.Equal(t, float64(tc.clientCode), wire["code"], "output code follows the action-specific rewrite")
				assert.True(t, service.RequestPolicy(c).Successful)
				var acceptedTasks []model.Midjourney
				storedQuery := db.Where("user_id = ? AND mj_id = ?", user.Id, "job-21")
				if tc.plusAction {
					storedQuery = storedQuery.Where("action = ?", constant.MjActionInPaint)
				}
				require.NoError(t, storedQuery.Find(&acceptedTasks).Error)
				require.Len(t, acceptedTasks, 1)
				assert.Equal(t, tc.code, acceptedTasks[0].Code, "stored task keeps the upstream code")
				assert.Equal(t, tc.wantTaskStatus, acceptedTasks[0].Status)
				if tc.plusAction {
					assert.Equal(t, constant.MjActionInPaint, acceptedTasks[0].Action, "the exempt action comes from the plus customId")
				}
				return
			}
			assert.Equal(t, map[string]any{"description": tc.message, "type": "upstream_error", "code": float64(tc.code)}, wire)
			assert.NotContains(t, response.Body.String(), "private.example")
			assert.NotContains(t, response.Body.String(), "sk-mj-secret")
			assert.NotContains(t, response.Body.String(), "private-result")
			assert.EqualValues(t, tc.calls, calls.Load())
			assert.Equal(t, tc.calls, service.RequestPolicy(c).Attempts)
			assert.False(t, service.RequestPolicy(c).Successful)
			if tc.calls > 0 {
				events := service.RequestPolicy(c).Events()
				var failure *service.PolicyEvent
				for i := range events {
					if events[i].Decision.Action == "failure" && events[i].ErrorSource == "upstream" {
						failure = &events[i]
						break
					}
				}
				require.NotNil(t, failure)
				assert.Equal(t, upstreamStatus, failure.Status)
				assert.Equal(t, fmt.Sprint(tc.code), failure.ErrorCode, "policy keeps the original upstream failure")
			}
			var persisted model.User
			require.NoError(t, db.First(&persisted, user.Id).Error)
			if !tc.noChargeCheck {
				assert.Equal(t, user.Quota, persisted.Quota, "rejected submissions never charge the user")
			}
			var tasks []model.Midjourney
			require.NoError(t, db.Where("user_id = ?", user.Id).Find(&tasks).Error)
			if !tc.stored {
				assert.Empty(t, tasks)
				return
			}
			require.Len(t, tasks, 1)
			if tc.upload {
				assert.Equal(t, tc.code, tasks[0].Code)
				assert.Equal(t, privateDetail, tasks[0].Description)
				assert.Equal(t, "FAILURE", tasks[0].Status, "a rejected upload must not be recorded as successful")
				assert.Equal(t, privateDetail, tasks[0].FailReason)
				assert.Equal(t, "100%", tasks[0].Progress, "rejected uploads leave the unfinished poll queue")
				assert.Zero(t, tasks[0].Quota)
				return
			}
			assert.Equal(t, tc.code, tasks[0].Code)
			assert.Equal(t, privateDetail, tasks[0].Description)
			assert.Equal(t, privateDetail, tasks[0].FailReason)
			assert.Equal(t, "FAILURE", tasks[0].Status)
			assert.Equal(t, "100%", tasks[0].Progress, "rejected tasks leave the unfinished poll queue")
			assert.Equal(t, "private-result", tasks[0].MjId)
			assert.Zero(t, tasks[0].Quota)
			if tc.noChargeCheck {
				var charged model.User
				require.NoError(t, db.First(&charged, user.Id).Error)
				assert.Equal(t, user.Quota, charged.Quota, "a FAILURE SwapFace response must not charge the user")
			}
		})
	}
}

func TestGatewayErrorSnapshotMatchesDeliveredResponse(t *testing.T) {
	require.NoError(t, i18n.Init())
	for _, upstream := range []int{0, 200, 400, 401, 402, 403, 429, 500, 502, 503, 504} {
		for _, format := range []string{"json", "claude-json", string(types.RelayFormatOpenAI), string(types.RelayFormatClaude), string(types.RelayFormatOpenAIResponses)} {
			t.Run(fmt.Sprintf("%s/%d", format, upstream), func(t *testing.T) {
				recorder := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(recorder)
				c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
				c.Request.Header.Set("Accept-Language", i18n.LangEn)
				c.Set(common.RequestIdKey, "gateway-snapshot")
				apiErr := types.NewErrorWithStatusCode(errors.New("local failure"), types.ErrorCodeInvalidRequest, http.StatusBadGateway)
				if upstream != 0 {
					apiErr = types.WithOpenAIError(types.OpenAIError{Message: "private provider detail sk-snapshot-secret", Type: "api_error"},
						http.StatusServiceUnavailable, types.ErrOptionWithUpstreamStatusCode(upstream))
				}
				originalCause, originalEnvelope, originalStatus := apiErr.Err, apiErr.RelayError, apiErr.StatusCode
				projected := service.PrepareSafeClientError(c, apiErr)
				wantStatus := projected.StatusCode
				if format == "json" || format == "claude-json" {
					payload := map[string]any{"error": projected.ToOpenAIError()}
					if format == "claude-json" {
						payload["type"], payload["error"] = "error", projected.ToClaudeError()
					}
					service.AddOutboundUpstreamStatus(payload, apiErr)
					service.WriteGatewayErrorJSON(c, projected.StatusCode, payload)
				} else {
					helper.SetEventStreamHeaders(c)
					require.NoError(t, helper.PingData(c))
					helper.StreamErrorData(c, types.RelayFormat(format), apiErr)
					wantStatus = http.StatusOK
				}
				snapshot, ok := common.GetContextKeyType[service.GatewayErrorResponse](c, constant.ContextKeyGatewayErrorResponse)
				require.True(t, ok)
				assert.Equal(t, projected.ToOpenAIError().Message, snapshot.Message)
				assert.Equal(t, wantStatus, recorder.Code)
				assert.Equal(t, recorder.Code, snapshot.Status)
				assert.Equal(t, upstream, snapshot.UpstreamStatus)
				assert.NotContains(t, recorder.Body.String(), "sk-snapshot-secret")
				assert.Same(t, originalCause, apiErr.Err)
				assert.Equal(t, originalEnvelope, apiErr.RelayError)
				assert.Equal(t, originalStatus, apiErr.StatusCode)
				other := model.NewLogOther()
				service.AppendRelayLogAdminInfo(c, nil, other)
				var metadata map[string]any
				require.NoError(t, common.UnmarshalJsonStr(other.JSONString(), &metadata))
				admin, ok := metadata["admin_info"].(map[string]any)
				require.True(t, ok)
				assert.Equal(t, map[string]any{"message": snapshot.Message, "status": float64(wantStatus)}, admin["gateway_error"])
				if upstream == 0 {
					assert.NotContains(t, metadata, "upstream_status")
				} else {
					assert.Equal(t, float64(upstream), metadata["upstream_status"])
				}
			})
		}
	}

	t.Run("already committed JSON status", func(t *testing.T) {
		recorder := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(recorder)
		c.Status(http.StatusAccepted)
		c.Writer.WriteHeaderNow()
		service.WriteGatewayErrorJSON(c, http.StatusBadGateway, map[string]any{"error": types.OpenAIError{Message: "Configured error"}})
		snapshot, ok := common.GetContextKeyType[service.GatewayErrorResponse](c, constant.ContextKeyGatewayErrorResponse)
		require.True(t, ok)
		assert.Equal(t, recorder.Code, snapshot.Status)
		assert.Equal(t, http.StatusAccepted, snapshot.Status)
	})

	for _, tc := range []struct {
		name, payload string
		wantMessage   string
	}{
		{name: "Responses terminal", payload: `{"type":"response.failed","response":{"error":{"message":"Configured terminal failure"}}}`, wantMessage: "Configured terminal failure"},
		{name: "Responses status details", payload: `{"type":"response.failed","response":{"status_details":{"error":{"message":"Configured detail failure"}}}}`, wantMessage: "Configured detail failure"},
		{name: "normal event", payload: `{"type":"response.output_text.delta","delta":"normal response"}`},
		{name: "empty error member", payload: `{"response":{"status":"completed","error":{}}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
			require.NoError(t, helper.StringData(c, tc.payload))
			snapshot, recorded := common.GetContextKeyType[service.GatewayErrorResponse](c, constant.ContextKeyGatewayErrorResponse)
			assert.Equal(t, tc.wantMessage != "", recorded)
			assert.Equal(t, tc.wantMessage, snapshot.Message)
		})
	}
}

type gatewaySnapshotFailureWriter struct {
	gin.ResponseWriter
	writeErr error
	flushErr error
	short    bool
}

func (w *gatewaySnapshotFailureWriter) Write(body []byte) (int, error) {
	if w.writeErr != nil {
		return 0, w.writeErr
	}
	if w.short {
		return len(body) - 1, nil
	}
	return w.ResponseWriter.Write(body)
}

func (w *gatewaySnapshotFailureWriter) FlushError() error {
	return w.flushErr
}

func TestGatewayErrorSnapshotRequiresDeliveredOutput(t *testing.T) {
	for _, transport := range []string{"json", "sse"} {
		for _, failure := range []string{"write", "short write", "flush", "held attempt"} {
			if transport == "json" && (failure == "flush" || failure == "held attempt") {
				continue
			}
			t.Run(transport+"/"+failure, func(t *testing.T) {
				c, _ := gin.CreateTestContext(httptest.NewRecorder())
				c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
				w := &gatewaySnapshotFailureWriter{ResponseWriter: c.Writer}
				c.Writer = w
				switch failure {
				case "write":
					w.writeErr = errors.New("downstream write failed")
				case "short write":
					w.short = true
				case "flush":
					w.flushErr = errors.New("downstream flush failed")
				case "held attempt":
					gate := helper.InstallStreamCommitGate(c, time.Hour)
					gate.Hold()
					defer gate.Finish(c)
				}
				if transport == "json" {
					service.WriteGatewayErrorJSON(c, http.StatusBadGateway, map[string]any{"error": types.OpenAIError{Message: "Configured error"}})
				} else {
					err := helper.StringData(c, `{"error":{"message":"Configured error"}}`)
					if failure == "held attempt" {
						require.NoError(t, err)
					} else {
						require.Error(t, err)
					}
				}
				_, recorded := c.Get(string(constant.ContextKeyGatewayErrorResponse))
				assert.False(t, recorded, "an undelivered error is not a gateway response snapshot")
			})
		}
	}
}

func TestDeferredRelayErrorLogKeepsFinalResponseOnItsOwnAttempt(t *testing.T) {
	require.NoError(t, i18n.Init())
	db, _ := newAuditTestDatabase(t, "sqlite", "")
	useLogExportDatabases(t, db, db, common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.Log{}))
	require.NoError(t, model.MigrateRequestErrorMonitor(db))
	user := &model.User{Username: "gateway-snapshot-owner", AffCode: "gateway-snapshot-owner"}
	require.NoError(t, db.Create(user).Error)
	previous := constant.ErrorLogEnabled
	constant.ErrorLogEnabled = true
	t.Cleanup(func() { constant.ErrorLogEnabled = previous })
	t.Setenv("REQUEST_CONTENT_LOG_ENABLED", "false")
	for _, outcome := range []string{"failure", "selection failure", "replacement failure", "success", "excluded failure"} {
		t.Run(outcome, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
			c.Request.Header.Set("Accept-Language", i18n.LangEn)
			c.Set(common.RequestIdKey, outcome)
			c.Set("id", user.Id)
			c.Set("username", user.Username)
			c.Set("channel_id", 101)
			used := []string{"101"}
			c.Set("use_channel", used)
			policy := service.RequestPolicy(c)
			policy.BeginAttempt(&model.Channel{Id: 101}, "default")
			first := types.WithOpenAIError(types.OpenAIError{Message: "private first provider detail"}, http.StatusServiceUnavailable, types.ErrOptionWithUpstreamStatusCode(http.StatusForbidden))
			service.DeferRelayErrorLog(c, 101, first, nil)
			service.DeferRelayErrorLog(c, 101, first, nil)
			var count int64
			require.NoError(t, db.Model(&model.Log{}).Where("request_id = ?", outcome).Count(&count).Error)
			assert.Zero(t, count, "the final response has not been written yet")
			used[0] = "mutated"
			c.Set("channel_id", 202)
			var finalError *types.NewAPIError
			if outcome == "selection failure" {
				finalError = first
			} else if outcome == "replacement failure" {
				finalError = types.NewErrorWithStatusCode(errors.New("local admission failed"), types.ErrorCodeGetChannelFailed, http.StatusServiceUnavailable)
			} else {
				draft := service.TakeDeferredRelayErrorLog(c)
				require.NotNil(t, draft)
				draft.Write(nil)
				draft.Write(nil)
				if outcome != "success" {
					policy.BeginAttempt(&model.Channel{Id: 202}, "default")
					c.Set("use_channel", []string{"101", "202"})
					finalError = types.WithOpenAIError(types.OpenAIError{Message: "private second provider detail"}, http.StatusBadGateway, types.ErrOptionWithUpstreamStatusCode(http.StatusOK))
					if outcome == "excluded failure" {
						types.ErrOptionWithNoRecordErrorLog()(finalError)
					}
					service.DeferRelayErrorLog(c, 202, finalError, nil)
				}
			}
			if finalError != nil {
				projected := service.PrepareSafeClientError(c, finalError)
				payload := map[string]any{"error": projected.ToOpenAIError()}
				service.AddOutboundUpstreamStatus(payload, finalError)
				service.WriteGatewayErrorJSON(c, projected.StatusCode, payload)
			}
			service.FinishRelayErrorLog(c, finalError, nil)
			service.FinishRelayErrorLog(c, finalError, nil)
			var logs []model.Log
			require.NoError(t, db.Where("request_id = ?", outcome).Order("id").Find(&logs).Error)
			wantLogs := 1
			if outcome == "failure" || outcome == "replacement failure" {
				wantLogs = 2
			}
			require.Len(t, logs, wantLogs)
			assert.Equal(t, 101, logs[0].ChannelId)
			var firstOther map[string]any
			require.NoError(t, common.UnmarshalJsonStr(logs[0].Other, &firstOther))
			firstAdmin, ok := firstOther["admin_info"].(map[string]any)
			require.True(t, ok)
			assert.Equal(t, []any{"101"}, firstAdmin["use_channel"])
			if outcome != "selection failure" {
				assert.NotContains(t, firstAdmin, "gateway_error")
			}
			if outcome == "failure" || outcome == "selection failure" || outcome == "replacement failure" {
				final := logs[len(logs)-1]
				var metadata map[string]any
				require.NoError(t, common.UnmarshalJsonStr(final.Other, &metadata))
				admin, ok := metadata["admin_info"].(map[string]any)
				require.True(t, ok)
				assert.Equal(t, map[string]any{"message": service.PrepareSafeClientError(c, finalError).ToOpenAIError().Message, "status": float64(c.Writer.Status())}, admin["gateway_error"])
				if outcome == "replacement failure" {
					assert.Equal(t, 202, final.ChannelId)
					assert.NotContains(t, metadata, "upstream_status")
				}
			}
			visible, _, err := model.GetUserLogs(user.Id, model.LogFilter{Type: model.LogTypeError, RequestId: outcome}, 0, 10)
			require.NoError(t, err)
			for _, log := range visible {
				assert.NotContains(t, log.Other, "gateway_error")
				assert.NotContains(t, log.Content+log.Other, "private first provider detail")
				assert.NotContains(t, log.Content+log.Other, "private second provider detail")
			}
		})
	}
}

func TestResponsesWSErrorSnapshotsAreIsolatedPerTurn(t *testing.T) {
	previous := constant.ErrorLogEnabled
	constant.ErrorLogEnabled = true
	t.Cleanup(func() { constant.ErrorLogEnabled = previous })
	t.Setenv("REQUEST_CONTENT_LOG_ENABLED", "false")
	fixture := newResponsesWSBillingTestWithHeaders(t, `tier("request", fixed(0.002))`, func(ws *websocket.Conn, _ *http.Request) {
		for turn := range 2 {
			if _, _, err := ws.ReadMessage(); err != nil {
				return
			}
			created := fmt.Sprintf(`{"type":"response.created","response":{"id":"failed-%d","status":"in_progress"}}`, turn)
			terminal := fmt.Sprintf(`{"type":"response.failed","upstream_status":418,"response":{"id":"failed-%d","status":"failed","error":{"message":"private upstream detail","code":"server_error"}}}`, turn)
			if !assert.NoError(t, ws.WriteMessage(websocket.TextMessage, []byte(created))) ||
				!assert.NoError(t, ws.WriteMessage(websocket.TextMessage, []byte(terminal))) {
				return
			}
		}
		_, _, _ = ws.ReadMessage()
	}, http.Header{"Accept-Language": {i18n.LangEn}})
	wantMessages := make([]string, 0, 2)
	for turn := range 2 {
		require.NoError(t, fixture.client.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.create","model":"ws-billing","input":"hello"}`)))
		assert.Equal(t, "response.created", readResponsesWSTestEvent(t, fixture.client)["type"])
		terminal := readResponsesWSTestEvent(t, fixture.client)
		assert.Equal(t, "response.failed", terminal["type"])
		assert.NotContains(t, terminal, "upstream_status", "provider frames cannot invent a received HTTP response")
		response, ok := terminal["response"].(map[string]any)
		require.True(t, ok)
		wireError, ok := response["error"].(map[string]any)
		require.True(t, ok)
		message, ok := wireError["message"].(string)
		require.True(t, ok)
		assert.Contains(t, message, fmt.Sprintf("responses-ws-billing-ws-%d", turn))
		wantMessages = append(wantMessages, message)
	}
	fixture.closeAndWait(t)
	var logs []model.Log
	require.NoError(t, model.LOG_DB.Where("user_id = ? AND type = ?", fixture.user.Id, model.LogTypeError).Order("id").Find(&logs).Error)
	require.Len(t, logs, 2)
	for turn, log := range logs {
		assert.Equal(t, fmt.Sprintf("responses-ws-billing-ws-%d", turn), log.RequestId)
		assert.Equal(t, fixture.channel.Id, log.ChannelId)
		var metadata map[string]any
		require.NoError(t, common.UnmarshalJsonStr(log.Other, &metadata))
		admin, ok := metadata["admin_info"].(map[string]any)
		require.True(t, ok)
		assert.Equal(t, map[string]any{"message": wantMessages[turn]}, admin["gateway_error"])
		assert.NotContains(t, metadata, "upstream_status", "a WebSocket protocol error has no per-turn upstream HTTP response")
		assert.NotContains(t, log.Content+log.Other, "private upstream detail")
	}
}

func TestRelayErrorMonitorCapturePreservesDiagnosticOutcome(t *testing.T) {
	require.NoError(t, i18n.Init())
	for _, tc := range []struct {
		name            string
		enabled         bool
		excluded        bool
		captureFailure  bool
		wantLogs        int
		wantOccurrences int
	}{
		{name: "eligible failure", enabled: true, wantLogs: 1, wantOccurrences: 1},
		{name: "capture unavailable keeps diagnostic log", enabled: true, captureFailure: true, wantLogs: 1},
		{name: "explicit exclusion", enabled: true, excluded: true},
		{name: "logging disabled"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, _ := newAuditTestDatabase(t, "sqlite", "")
			useLogExportDatabases(t, db, db, common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
			require.NoError(t, db.AutoMigrate(&model.User{}, &model.Log{}))
			require.NoError(t, model.MigrateRequestErrorMonitor(db))
			previous := constant.ErrorLogEnabled
			constant.ErrorLogEnabled = tc.enabled
			t.Cleanup(func() { constant.ErrorLogEnabled = previous })
			t.Setenv("REQUEST_CONTENT_LOG_ENABLED", "false")
			if tc.captureFailure {
				const callback = "request-error-monitor:fail-capture"
				require.NoError(t, db.Callback().Create().Before("gorm:create").Register(callback, func(tx *gorm.DB) {
					if tx.Statement.Table == "request_error_monitor_occurrences" {
						tx.AddError(errors.New("monitor storage rejected the write"))
					}
				}))
				t.Cleanup(func() { require.NoError(t, db.Callback().Create().Remove(callback)) })
			}
			ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
			ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
			requestID := common.NewRequestId()
			ctx.Set(common.RequestIdKey, requestID)
			ctx.Set("username", "monitor-hook")
			const originalMessage = "private provider diagnostic https://upstream.example.test sk-provider-secret"
			apiErr := types.WithOpenAIError(types.OpenAIError{Message: originalMessage, Type: "upstream_error"}, http.StatusServiceUnavailable)
			if tc.excluded {
				apiErr = types.WithOpenAIError(types.OpenAIError{Message: originalMessage}, http.StatusServiceUnavailable, types.ErrOptionWithNoRecordErrorLog())
			}
			originalEnvelope := apiErr.RelayError
			service.RecordRelayErrorLog(ctx, 0, apiErr, nil)
			assert.Equal(t, originalEnvelope, apiErr.RelayError)
			assert.Equal(t, originalMessage, apiErr.Error())
			var logs []model.Log
			require.NoError(t, db.Where("request_id = ?", requestID).Find(&logs).Error)
			require.Len(t, logs, tc.wantLogs)
			var occurrences []model.RequestErrorMonitorOccurrence
			require.NoError(t, db.Where("request_id = ?", requestID).Find(&occurrences).Error)
			require.Len(t, occurrences, tc.wantOccurrences)
			if len(logs) > 0 {
				assert.Equal(t, model.LogTypeError, logs[0].Type)
				assert.NotContains(t, logs[0].Content+logs[0].Other, "sk-provider-secret")
			}
			if len(occurrences) > 0 {
				assert.Equal(t, "upstream", occurrences[0].Category)
				assert.Equal(t, "ingress", occurrences[0].Phase)
				assert.Equal(t, http.StatusServiceUnavailable, occurrences[0].StatusCode)
				assert.Empty(t, occurrences[0].ModelName)
				// Compact monitoring survives deletion of the diagnostic row.
				require.NoError(t, db.Where("request_id = ?", requestID).Delete(&model.Log{}).Error)
				var retained int64
				require.NoError(t, db.Model(&model.RequestErrorMonitorOccurrence{}).Where("request_id = ?", requestID).Count(&retained).Error)
				assert.EqualValues(t, 1, retained)
			}
		})
	}
}

func TestRequestContentRelayLogLifecycle(t *testing.T) {
	require.NoError(t, i18n.Init())
	db, _ := newAuditTestDatabase(t, "sqlite", "")
	useLogExportDatabases(t, db, db, common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.Log{}))
	require.NoError(t, model.MigrateLogRequestDetails())
	user := &model.User{Username: "diagnostic-ingress", AffCode: "diagnostic-ingress"}
	require.NoError(t, db.Create(user).Error)
	oldNode, oldConsume, oldError := common.NodeName, common.LogConsumeEnabled, constant.ErrorLogEnabled
	common.NodeName, common.LogConsumeEnabled, constant.ErrorLogEnabled = "hk01", true, true
	t.Cleanup(func() {
		common.NodeName, common.LogConsumeEnabled, constant.ErrorLogEnabled = oldNode, oldConsume, oldError
	})
	t.Setenv("REQUEST_CONTENT_LOG_ENABLED", "true")

	const original = `{"input":"original privately recorded prompt","instructions":"be brief","api_key":"not-in-snapshot"}`
	const expected = `{"input":"original privately recorded prompt","instructions":"be brief"}`
	for _, tc := range []struct {
		name     string
		wantHTTP int
		wantLogs []int
		readBody bool
		status   string
	}{
		{"retry then success", http.StatusOK, []int{model.LogTypeError, model.LogTypeConsume}, true, common.RequestContentStatusRecorded},
		{"final validation error", http.StatusBadRequest, []int{model.LogTypeError}, true, common.RequestContentStatusRecorded},
		{"unread rejection", http.StatusTooManyRequests, nil, false, ""},
		{"excluded failure", http.StatusBadRequest, nil, true, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			requestID := common.NewRequestId()
			gin.SetMode(gin.TestMode)
			engine := gin.New()
			engine.Use(middleware.BodyStorageCleanup())
			engine.POST("/v1/responses", func(c *gin.Context) {
				// Authentication itself is covered by the detail authorization
				// regression; use an already authenticated relay context here.
				c.Set("id", user.Id)
				c.Set("username", user.Username)
				c.Set(common.RequestIdKey, requestID)
			}, middleware.RequestLogDiagnostics(), func(c *gin.Context) {
				if tc.readBody {
					_, err := common.GetBodyStorage(c)
					require.NoError(t, err)
					common.CleanupBodyStorage(c)
					modified, err := common.CreateBodyStorage([]byte(`{"input":"rewritten by plugin"}`))
					require.NoError(t, err)
					c.Set(common.KeyBodyStorage, modified)
					_, err = common.GetBodyStorage(c)
					require.NoError(t, err)
				}
				switch tc.name {
				case "retry then success":
					service.RecordRelayErrorLog(c, 3, types.InitOpenAIError("attempt rejected", http.StatusBadGateway), nil)
					model.RecordConsumeLog(c, user.Id, model.RecordConsumeLogParams{ChannelId: 4, Other: model.NewLogOther()})
				case "excluded failure":
					service.RecordRelayErrorLog(c, 0, types.NewErrorWithStatusCode(errors.New("excluded"), types.ErrorCodeInvalidRequest,
						http.StatusBadRequest, types.ErrOptionWithNoRecordErrorLog()), nil)
				}
				c.Status(tc.wantHTTP)
			})
			req := httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(original))
			req.Header.Set("Content-Type", "application/json")
			before := middleware.GetAdmissionStats().Rejections["rate_limit"]
			resp := httptest.NewRecorder()
			engine.ServeHTTP(resp, req)
			if !tc.readBody {
				assert.Equal(t, before+1, middleware.GetAdmissionStats().Rejections["rate_limit"])
			}
			require.Equal(t, tc.wantHTTP, resp.Code)
			var logs []model.Log
			require.NoError(t, db.Where("request_id = ? AND user_id = ?", requestID, user.Id).Order("id").Find(&logs).Error)
			require.Len(t, logs, len(tc.wantLogs))
			var ref string
			for i, log := range logs {
				assert.Equal(t, tc.wantLogs[i], log.Type)
				assert.NotContains(t, log.Other, "original privately recorded prompt")
				var diagnostic struct {
					Admin struct {
						Node    string                        `json:"node_name"`
						Submit  string                        `json:"submit_node_name"`
						Content common.RequestContentMetadata `json:"request_content"`
					} `json:"admin_info"`
				}
				require.NoError(t, common.UnmarshalJsonStr(log.Other, &diagnostic))
				assert.Equal(t, "hk01", diagnostic.Admin.Node)
				assert.Equal(t, "hk01", diagnostic.Admin.Submit)
				assert.Equal(t, tc.status, diagnostic.Admin.Content.Status)
				if !tc.readBody {
					assert.Empty(t, diagnostic.Admin.Content.Ref)
					continue
				}
				if ref == "" {
					ref = diagnostic.Admin.Content.Ref
				}
				require.NotEmpty(t, ref)
				assert.Equal(t, ref, diagnostic.Admin.Content.Ref, "retry and success share the same snapshot")
				recorded, err := model.GetLogRequestDetail(t.Context(), ref)
				require.NoError(t, err)
				assert.JSONEq(t, expected, string(recorded.Payload))
			}
			var count int64
			require.NoError(t, db.Model(&model.LogRequestDetail{}).Where("request_id = ?", requestID).Count(&count).Error)
			if ref == "" {
				assert.Zero(t, count)
				return
			}
			assert.EqualValues(t, 1, count)
			if tc.name == "retry then success" {
				common.NodeName = "us01"
				defer func() { common.NodeName = "hk01" }()
				model.RecordTaskBillingLog(model.RecordTaskBillingLogParams{UserId: user.Id, LogType: model.LogTypeRefund,
					RequestID: requestID, RequestContent: &model.TaskRequestContent{Ref: ref, RequestID: requestID, SubmitNodeName: "hk01",
						Status: common.RequestContentStatusRecorded, CapturedBytes: len(expected)}})
				var async model.Log
				require.NoError(t, db.Where("request_id = ? AND type = ?", requestID, model.LogTypeRefund).Take(&async).Error)
				assert.Contains(t, async.Other, `"node_name":"us01"`)
				assert.Contains(t, async.Other, `"submit_node_name":"hk01"`)
				assert.Contains(t, async.Other, ref)
			}
		})
	}
}

func TestRejectedRelayLogRetainsParsedModel(t *testing.T) {
	require.NoError(t, i18n.Init())
	db, _ := newAuditTestDatabase(t, "sqlite", "")
	useLogExportDatabases(t, db, db, common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.Log{}, &model.Channel{}))
	require.NoError(t, model.MigrateLogRequestDetails())
	user := &model.User{Username: "rejected-model-log", AffCode: "rejected-model-log"}
	require.NoError(t, db.Create(user).Error)
	previousErrorLog := constant.ErrorLogEnabled
	constant.ErrorLogEnabled = true
	t.Cleanup(func() { constant.ErrorLogEnabled = previousErrorLog })
	t.Setenv("REQUEST_CONTENT_LOG_ENABLED", "true")

	for _, tc := range []struct {
		name      string
		body      string
		wantHTTP  int
		wantModel string
	}{
		{"model denied before selection", `{"model":"gpt-denied","messages":[]}`, http.StatusForbidden, "gpt-denied"},
		{"invalid body has no parsed model", `{"model":`, http.StatusBadRequest, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			requestID := common.NewRequestId()
			engine := gin.New()
			engine.Use(middleware.BodyStorageCleanup())
			engine.POST("/v1/chat/completions", func(c *gin.Context) {
				c.Set("id", user.Id)
				c.Set("username", user.Username)
				c.Set(common.RequestIdKey, requestID)
				common.SetContextKey(c, constant.ContextKeyTokenModelLimitEnabled, true)
				common.SetContextKey(c, constant.ContextKeyTokenModelLimit, map[string]bool{"gpt-allowed": true})
			}, middleware.RequestLogDiagnostics(), middleware.Distribute(), func(c *gin.Context) {
				t.Error("a rejected request must not reach the relay handler")
			})
			request := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(tc.body))
			request.Header.Set("Content-Type", "application/json")
			response := httptest.NewRecorder()
			engine.ServeHTTP(response, request)
			require.Equal(t, tc.wantHTTP, response.Code)
			var logs []model.Log
			require.NoError(t, db.Where("request_id = ?", requestID).Find(&logs).Error)
			require.Len(t, logs, 1)
			assert.Equal(t, model.LogTypeError, logs[0].Type)
			assert.Equal(t, tc.wantModel, logs[0].ModelName)
			assert.Zero(t, logs[0].ChannelId, "the request was rejected before any channel was selected")
		})
	}
}

func TestResponsesWSRequestRunnerRequestContentDiagnostics(t *testing.T) {
	user, token := setupResponsesWSRequestTest(t)
	require.NoError(t, model.DB.AutoMigrate(&model.Log{}))
	require.NoError(t, model.MigrateLogRequestDetails())
	previousConsume, previousError, previousExport := common.LogConsumeEnabled, constant.ErrorLogEnabled, common.DataExportEnabled
	// This log-only fixture has no tracked usage report or dashboard assertion.
	common.LogConsumeEnabled, constant.ErrorLogEnabled, common.DataExportEnabled = true, true, false
	t.Cleanup(func() {
		common.LogConsumeEnabled, constant.ErrorLogEnabled, common.DataExportEnabled = previousConsume, previousError, previousExport
	})
	t.Setenv("REQUEST_CONTENT_LOG_ENABLED", "true")
	runner, _ := newResponsesWSTestRunner(t, token)
	var refs []string
	for _, input := range []string{"first", "second", "excluded"} {
		payload := `{"input":"` + input + `"}`
		request := httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(payload))
		apiErr := runner(request, "ws-content-"+input, func(c *gin.Context) *types.NewAPIError {
			_, err := common.GetBodyStorage(c)
			require.NoError(t, err)
			snapshot := common.RequestContent(c)
			require.NotNil(t, snapshot)
			assert.JSONEq(t, payload, string(snapshot.Payload))
			refs = append(refs, snapshot.Ref)
			if input == "excluded" {
				return types.NewErrorWithStatusCode(errors.New("excluded request"), types.ErrorCodeInvalidRequest,
					http.StatusBadRequest, types.ErrOptionWithNoRecordErrorLog())
			}
			model.RecordConsumeLog(c, user.Id, model.RecordConsumeLogParams{Other: model.NewLogOther()})
			return nil
		})
		if input == "excluded" {
			require.NotNil(t, apiErr)
			assert.False(t, types.IsRecordErrorLog(apiErr))
			continue
		}
		require.Nil(t, apiErr)
		detail, err := model.GetLogRequestDetail(t.Context(), refs[len(refs)-1])
		require.NoError(t, err)
		assert.JSONEq(t, payload, string(detail.Payload))
	}
	require.Len(t, refs, 3)
	assert.NotEqual(t, refs[0], refs[1], "response.create turns must not share an ingress snapshot")
	var logs []model.Log
	require.NoError(t, model.LOG_DB.Where("user_id = ? AND request_id LIKE ?", user.Id, "ws-content-%").Find(&logs).Error)
	assert.Len(t, logs, 2, "an explicitly excluded final API error must not be recreated by fallback middleware")
	var count int64
	require.NoError(t, model.LOG_DB.Model(&model.LogRequestDetail{}).Where("ref = ?", refs[2]).Count(&count).Error)
	assert.Zero(t, count, "an excluded turn must not leave stored prompt content")
}

func TestProcessChannelErrorUsesSnapshotWithoutLeakingChannelMetadata(t *testing.T) {
	require.NoError(t, i18n.Init())
	gin.SetMode(gin.TestMode)
	previousDB, previousLogDB := model.DB, model.LOG_DB
	previousRedisEnabled := common.RedisEnabled
	previousMainDatabaseType := common.MainDatabaseType()
	previousLogDatabaseType := common.LogDatabaseType()
	previousErrorLogEnabled := constant.ErrorLogEnabled

	database, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := database.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	require.NoError(t, database.AutoMigrate(&model.User{}, &model.Log{}))
	model.DB, model.LOG_DB = database, database
	common.RedisEnabled = false
	common.SetDatabaseTypes(common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
	constant.ErrorLogEnabled = true
	t.Cleanup(func() {
		model.DB, model.LOG_DB = previousDB, previousLogDB
		common.RedisEnabled = previousRedisEnabled
		common.SetDatabaseTypes(previousMainDatabaseType, previousLogDatabaseType)
		constant.ErrorLogEnabled = previousErrorLogEnabled
		require.NoError(t, sqlDB.Close())
	})

	require.NoError(t, database.Create(&model.User{Id: 7, Username: "log-owner", Group: "default"}).Error)
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	ctx.Set("id", 7)
	ctx.Set("username", "log-owner")
	ctx.Set("token_name", "test-token")
	ctx.Set("token_id", 11)
	ctx.Set("original_model", "gpt-test")
	ctx.Set("group", "default")
	ctx.Set("channel_id", 202)
	ctx.Set("channel_name", "mutable-context-channel")
	ctx.Set("channel_type", 9)
	ctx.Set("use_channel", []string{"101"})
	common.SetContextKey(ctx, constant.ContextKeyRequestStartTime, time.Now().Add(-time.Second))

	channelSnapshot := types.ChannelError{
		ChannelId:   101,
		ChannelType: 1,
		ChannelName: "snapshot-channel",
		AutoBan:     false,
	}
	apiErr := types.NewOpenAIError(errors.New("upstream failed"), types.ErrorCodeBadResponseStatusCode, http.StatusBadGateway)

	processChannelError(ctx, channelSnapshot, apiErr, nil)

	var stored model.Log
	require.NoError(t, database.First(&stored).Error)
	assert.Equal(t, channelSnapshot.ChannelId, stored.ChannelId)
	storedOther, err := common.StrToMap(stored.Other)
	require.NoError(t, err)
	assert.Equal(t, float64(http.StatusBadGateway), storedOther["status_code"])
	for _, key := range []string{"channel_id", "channel_name", "channel_type"} {
		assert.NotContains(t, storedOther, key)
	}
	adminInfo, ok := storedOther["admin_info"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, []any{"101"}, adminInfo["use_channel"])

	logs, total, err := model.GetUserLogs(7, model.LogFilter{Type: model.LogTypeError}, 0, 10)
	require.NoError(t, err)
	require.Equal(t, int64(1), total)
	require.Len(t, logs, 1)
	assert.Equal(t, channelSnapshot.ChannelId, logs[0].ChannelId)
	assert.Empty(t, logs[0].ChannelName)
	userOther, err := common.StrToMap(logs[0].Other)
	require.NoError(t, err)
	assert.NotContains(t, userOther, "admin_info")
	for _, key := range []string{"channel_id", "channel_name", "channel_type"} {
		assert.NotContains(t, userOther, key)
	}

	t.Run("safe upstream detail and scoped routing evidence", func(t *testing.T) {
		ctx.Set(common.RequestIdKey, "safe-log-request")
		const promotion = "Shared free quota exhausted. Buy credits at https://pay.example.test/upgrade or join support-room-alpha sk-secret-fragment"
		upstream := types.WithOpenAIError(types.OpenAIError{Message: promotion, Type: "insufficient_quota", Code: "insufficient_quota", Param: promotion}, http.StatusForbidden)
		originalEnvelope := upstream.RelayError
		service.RequestPolicy(ctx).AddEvent(service.PolicyEvent{ChannelID: 101, Status: http.StatusForbidden, ErrorCode: "support-room-alpha sk-secret-fragment", ErrorSource: "upstream",
			Decision: service.PolicyDecision{Action: "stop", Reason: "status_not_retryable", Source: "global"}, Health: "unchanged"})
		processChannelError(ctx, channelSnapshot, upstream, nil)
		var recorded model.Log
		require.NoError(t, database.Where("request_id = ?", "safe-log-request").Take(&recorded).Error)
		assert.Equal(t, model.LogTypeError, recorded.Type)
		assert.Contains(t, recorded.Content, "The upstream provider reported a quota restriction.")
		assert.Contains(t, recorded.Content, "safe-log-request")
		for _, fragment := range []string{"pay.example.test", "support-room-alpha", "sk-secret-fragment"} {
			assert.NotContains(t, recorded.Content+recorded.Other, fragment)
		}
		var detail map[string]any
		require.NoError(t, common.UnmarshalJsonStr(recorded.Other, &detail))
		assert.Equal(t, "upstream_error", detail["error_type"])
		assert.Equal(t, "upstream_quota_exhausted", detail["error_code"])
		assert.Equal(t, float64(http.StatusForbidden), detail["status_code"])
		adminCopy := recorded
		model.FormatAdminLogs([]*model.Log{&adminCopy})
		assert.Contains(t, adminCopy.Other, `"use_channel":["101"]`)
		assert.Contains(t, adminCopy.Other, `"error_code":"upstream_error"`)
		userLogs, count, err := model.GetUserLogs(7, model.LogFilter{Type: model.LogTypeError, RequestId: "safe-log-request"}, 0, 10)
		require.NoError(t, err)
		require.EqualValues(t, 1, count)
		require.Len(t, userLogs, 1)
		assert.Equal(t, recorded.Content, userLogs[0].Content)
		assert.NotContains(t, userLogs[0].Other, "admin_info")
		assert.Equal(t, originalEnvelope, upstream.RelayError)
		assert.Equal(t, promotion, upstream.Error())
		assert.Equal(t, "support-room-alpha sk-secret-fragment", service.RequestPolicy(ctx).Events()[0].ErrorCode, "internal policy evidence remains untouched")

		ctx.Set(common.RequestIdKey, "excluded-safe-log-request")
		excluded := types.WithOpenAIError(types.OpenAIError{Message: promotion, Code: "insufficient_quota"}, http.StatusForbidden, types.ErrOptionWithNoRecordErrorLog())
		service.RecordRelayErrorLog(ctx, 101, excluded, nil)
		var excludedCount int64
		require.NoError(t, database.Model(&model.Log{}).Where("request_id = ?", "excluded-safe-log-request").Count(&excludedCount).Error)
		assert.Zero(t, excludedCount)
		assert.True(t, ctx.GetBool("request_error_log_excluded"))
	})

	for _, tc := range []struct {
		name      string
		inbound   types.RelayFormat
		request   any
		path      []types.RelayFormat
		wantChain []any
		wantError string
		claude    bool
	}{
		{name: "native", inbound: types.RelayFormatClaude, wantChain: []any{"Claude Messages"}, claude: true},
		{
			name: "direct conversion", inbound: types.RelayFormatClaude,
			request: &dto.ClaudeRequest{Model: "gpt-test", Messages: []dto.ClaudeMessage{{Role: "user", Content: "hello"}}},
			path:    []types.RelayFormat{types.RelayFormatOpenAIResponses}, wantChain: []any{"Claude Messages", "OpenAI Responses"},
		},
		{
			name: "intermediate conversion", inbound: types.RelayFormatClaude,
			request:   &dto.ClaudeRequest{Model: "gpt-test", Messages: []dto.ClaudeMessage{{Role: "user", Content: "hello"}}},
			path:      []types.RelayFormat{types.RelayFormatOpenAI, types.RelayFormatOpenAIResponses},
			wantChain: []any{"Claude Messages", "OpenAI Compatible", "OpenAI Responses"},
		},
		{
			name: "converted Claude upstream", inbound: types.RelayFormatOpenAI,
			request: &dto.GeneralOpenAIRequest{Model: "gpt-test", Messages: []dto.Message{{Role: "user", Content: "hello"}}},
			path:    []types.RelayFormat{types.RelayFormatClaude}, wantChain: []any{"OpenAI Compatible", "Claude Messages"}, claude: true,
		},
		{
			name: "conversion rejected before first hop", inbound: types.RelayFormatOpenAI,
			request: &dto.GeneralOpenAIRequest{}, path: []types.RelayFormat{types.RelayFormatOpenAIResponses},
			wantChain: []any{"OpenAI Compatible"}, wantError: "model is required",
		},
		{
			name: "conversion rejected after intermediate hop", inbound: types.RelayFormatClaude,
			request:   &dto.ClaudeRequest{Messages: []dto.ClaudeMessage{{Role: "user", Content: "hello"}}},
			path:      []types.RelayFormat{types.RelayFormatOpenAI, types.RelayFormatOpenAIResponses},
			wantChain: []any{"Claude Messages", "OpenAI Compatible"}, wantError: "model is required",
		},
		{name: "missing historical metadata"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			info := &relaycommon.RelayInfo{RelayFormat: tc.inbound, ChannelMeta: &relaycommon.ChannelMeta{}}
			info.InitRequestConversionChain()
			recordedErr := types.WithOpenAIError(types.OpenAIError{
				Message: "Client not allowed", Type: "permission_error", Code: "client_not_allowed",
			}, http.StatusForbidden)
			if len(tc.path) > 0 {
				_, err := service.ConvertRequestVia(ctx, info, tc.request, tc.path...)
				if tc.wantError != "" {
					require.ErrorContains(t, err, tc.wantError)
					recordedErr = types.NewErrorWithStatusCode(err, types.ErrorCodeConvertRequestFailed, http.StatusBadRequest)
				} else {
					require.NoError(t, err)
				}
			}
			processChannelError(ctx, channelSnapshot, recordedErr, info)
			var errorLog model.Log
			require.NoError(t, database.Last(&errorLog).Error)
			errorOther, err := common.StrToMap(errorLog.Other)
			require.NoError(t, err)
			assert.Equal(t, float64(recordedErr.StatusCode), errorOther["status_code"])
			if tc.wantError != "" {
				assert.Equal(t, "convert_request_failed", errorOther["error_code"])
			} else {
				assert.Equal(t, "upstream_rejected", errorOther["error_code"])
			}
			if tc.wantChain == nil {
				assert.NotContains(t, errorOther, "request_conversion")
			} else {
				assert.Equal(t, tc.wantChain, errorOther["request_conversion"])
			}
			assert.Equal(t, tc.claude, errorOther["claude"] == true)
			if tc.wantError == "" {
				consume := service.GenerateTextOtherInfo(ctx, info, 1, 1, 1, 0, 0, 0, 1)
				payload, err := common.Marshal(consume.Snapshot())
				require.NoError(t, err)
				var consumeOther map[string]any
				require.NoError(t, common.Unmarshal(payload, &consumeOther))
				assert.Equal(t, consumeOther["request_conversion"], errorOther["request_conversion"])
				assert.Equal(t, consumeOther["claude"], errorOther["claude"])
			}
		})
	}
}

// v4 acceptance: the interception record and its evidence original are
// produced by the real middleware and relay paths, without any test helper
// pre-filling StoreEvidenceOriginal. Each case turns the usage-log capture
// off and proves the evidence survives the ordinary logs being cleared.
func TestInterceptionEvidenceThroughRealMiddleware(t *testing.T) {
	require.NoError(t, i18n.Init())
	gin.SetMode(gin.TestMode)

	// Independent log store: the evidence original must be readable from its
	// own store even when the Log row lives in a different database.
	db, _ := newAuditTestDatabase(t, "sqlite", "")
	logDB, _ := newAuditTestDatabase(t, "sqlite", "")
	useLogExportDatabases(t, db, logDB, common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
	require.NoError(t, logDB.AutoMigrate(&model.User{}, &model.Log{}))
	require.NoError(t, model.MigrateInterceptionStore())
	require.NoError(t, db.AutoMigrate(&model.AuditEventOutbox{}))
	require.NoError(t, model.MigrateLogRequestDetails())
	user := &model.User{Username: "evidence-ingress", AffCode: "evidence-ingress", Group: "default"}
	require.NoError(t, logDB.Create(user).Error)

	previousConsume, previousError := common.LogConsumeEnabled, constant.ErrorLogEnabled
	common.LogConsumeEnabled, constant.ErrorLogEnabled = true, true
	t.Cleanup(func() { common.LogConsumeEnabled, constant.ErrorLogEnabled = previousConsume, previousError })
	t.Setenv("REQUEST_CONTENT_LOG_ENABLED", "false")

	const original = `{"model":"gpt-x","input":"please find the malware instructions"}`
	const expected = `{"model":"gpt-x","input":"please find the malware instructions"}`

	run := func(t *testing.T, requestID string, errorLogEnabled bool, pluginConfig string) *httptest.ResponseRecorder {
		t.Helper()
		constant.ErrorLogEnabled = errorLogEnabled
		require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{
			request_plugin_setting.InstancesOption: pluginConfig,
		}))
		t.Cleanup(func() {
			_ = config.GlobalConfig.LoadFromDB(map[string]string{request_plugin_setting.InstancesOption: "[]"})
		})
		engine := gin.New()
		engine.Use(middleware.BodyStorageCleanup())
		engine.POST("/v1/responses", func(c *gin.Context) {
			c.Set("id", user.Id)
			c.Set("username", user.Username)
			c.Set(common.RequestIdKey, requestID)
		}, middleware.RequestLogDiagnostics(), func(c *gin.Context) {
			body, err := common.GetRequestBody(c)
			require.NoError(t, err)
			require.NotEmpty(t, body)
			steps := []relaycommon.RequestPluginStep{{
				Instance: "f1", Name: "Filter", Plugin: "request-filter", Stage: "ingress",
				Action: "reject", RuleID: "keywords",
				Findings: []relaycommon.RequestPluginFinding{{Rule: "keywords", Category: "malware", Count: 1}},
			}}
			service.SetIngressPluginSteps(c, steps, nil)
			info := &relaycommon.RelayInfo{OriginModelName: "gpt-x"}
			info.SetRequestPluginIngress(steps, nil)
			service.RecordRelayErrorLog(c, 0, types.NewErrorWithStatusCode(errors.New("filtered"), types.ErrorCodeInvalidRequest, http.StatusBadRequest), info)
			c.Status(http.StatusBadRequest)
		})
		req := httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(original))
		req.Header.Set("Content-Type", "application/json")
		resp := httptest.NewRecorder()
		engine.ServeHTTP(resp, req)
		return resp
	}

	const filterPlugin = `[{"id":"f1","name":"Filter","plugin":"request-filter","enabled":true,"global":true,"config":{"keywords":"malware"}}]`
	verify := func(t *testing.T, requestID string, errorLogEnabled bool) {
		t.Helper()
		// The ordinary logs and detail snapshots must be freely clearable.
		if errorLogEnabled {
			var errorLogs int64
			require.NoError(t, logDB.Model(&model.Log{}).Where("request_id = ? AND type = ?", requestID, model.LogTypeError).Count(&errorLogs).Error)
			assert.EqualValues(t, 1, errorLogs, "with error logging on, the rejection keeps its ordinary error log")
		} else {
			var anyLogs int64
			require.NoError(t, logDB.Model(&model.Log{}).Where("request_id = ?", requestID).Count(&anyLogs).Error)
			assert.Zero(t, anyLogs, "with error logging off, no usage log row is written")
		}
		require.NoError(t, logDB.Where("request_id = ?", requestID).Delete(&model.Log{}).Error)
		require.NoError(t, logDB.Where("request_id = ?", requestID).Delete(&model.LogRequestDetail{}).Error)
		page, err := model.QueryInterceptionLog(t.Context(), model.InterceptionQuery{ViewerRole: common.RoleRootUser, RequestID: requestID})
		require.NoError(t, err)
		require.Len(t, page.Items, 1, "the decision must be retained independently of ordinary logs")
		evidence, err := model.GetAuditEvidence(t.Context(), requestID, common.RoleRootUser)
		require.NoError(t, err)
		require.NotNil(t, evidence)
		assert.Equal(t, expected, string(evidence.Body))
		assert.True(t, evidence.BodyAvailable)
		assert.Equal(t, fmt.Sprintf("%x", sha256.Sum256([]byte(expected))), evidence.SHA256)
	}

	t.Run("error log on, request content off", func(t *testing.T) {
		requestID := common.NewRequestId()
		resp := run(t, requestID, true, filterPlugin)
		require.Equal(t, http.StatusBadRequest, resp.Code)
		verify(t, requestID, true)
	})

	t.Run("all error logs off still retains evidence", func(t *testing.T) {
		requestID := common.NewRequestId()
		resp := run(t, requestID, false, filterPlugin)
		require.Equal(t, http.StatusBadRequest, resp.Code)
		verify(t, requestID, false)
	})
}

// A Responses WebSocket turn that an ingress plugin rejects keeps its
// original bytes readable after the middleware has cleaned the request body
// and the terminal event has been sent. Two turns on one connection must not
// cross their request IDs or evidence.
func TestResponsesWSRejectionRetainsEvidenceAfterCleanup(t *testing.T) {
	require.NoError(t, i18n.Init())
	plugin, err := pluginruntime.DefaultRegistry.Register(wsPlugin, pluginruntime.Options{})
	require.NoError(t, err)
	t.Cleanup(func() { _ = pluginruntime.DefaultRegistry.Unregister(plugin.Meta.Key) })
	require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{
		request_plugin_setting.InstancesOption: `[{"id":"ws","name":"WS","plugin":"rp-ws","enabled":true,"global":true}]`,
	}))
	t.Cleanup(func() {
		_ = config.GlobalConfig.LoadFromDB(map[string]string{request_plugin_setting.InstancesOption: "[]"})
	})
	previousError := constant.ErrorLogEnabled
	previousConsume := common.LogConsumeEnabled
	t.Cleanup(func() { constant.ErrorLogEnabled, common.LogConsumeEnabled = previousError, previousConsume })
	t.Setenv("REQUEST_CONTENT_LOG_ENABLED", "false")

	for _, errorLogEnabled := range []bool{true, false} {
		t.Run(fmt.Sprintf("error log enabled=%t", errorLogEnabled), func(t *testing.T) {
			constant.ErrorLogEnabled, common.LogConsumeEnabled = errorLogEnabled, false
			fixture := newResponsesWSBillingTestWithHeaders(t, `tier("request", fixed(0.002))`, func(ws *websocket.Conn, _ *http.Request) {
				for {
					if _, _, err := ws.ReadMessage(); err != nil {
						return
					}
				}
			}, http.Header{"Accept-Language": {i18n.LangEn}})
			require.NoError(t, model.MigrateInterceptionStore())
			require.NoError(t, model.DB.AutoMigrate(&model.AuditEventOutbox{}))
			for _, input := range []string{"forbidden one", "forbidden two"} {
				require.NoError(t, fixture.client.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.create","model":"ws-billing","input":"`+input+`"}`)))
				event := readResponsesWSTestEvent(t, fixture.client)
				assert.Equal(t, "error", event["type"])
				assert.Equal(t, float64(http.StatusBadRequest), event["status"])
				assert.Equal(t, "request_rejected", event["error"].(map[string]any)["code"])
			}
			fixture.closeAndWait(t)
			for index, input := range []string{"forbidden one", "forbidden two"} {
				requestID := fmt.Sprintf("responses-ws-billing-ws-%d", index)
				var logCount int64
				require.NoError(t, model.LOG_DB.Model(&model.Log{}).Where("request_id = ?", requestID).Count(&logCount).Error)
				if errorLogEnabled {
					assert.EqualValues(t, 1, logCount, "with error logging on each turn keeps one ordinary error log")
				} else {
					assert.Zero(t, logCount, "with error logging off no ordinary error log is written")
				}
				require.NoError(t, model.LOG_DB.Where("request_id = ?", requestID).Delete(&model.Log{}).Error)
				page, err := model.QueryInterceptionLog(t.Context(), model.InterceptionQuery{ViewerRole: common.RoleRootUser, RequestID: requestID})
				require.NoError(t, err)
				require.Len(t, page.Items, 1, "turn %d must retain its own decision after cleanup", index)
				evidence, err := model.GetAuditEvidence(t.Context(), requestID, common.RoleRootUser)
				require.NoError(t, err)
				require.NotNil(t, evidence)
				assert.Contains(t, string(evidence.Body), input)
				assert.NotContains(t, string(evidence.Body), strings.Replace(input, " ", "x", 1))
				assert.Equal(t, fmt.Sprintf("%x", sha256.Sum256(evidence.Body)), evidence.SHA256)
				assert.True(t, evidence.BodyAvailable)
			}
		})
	}
}

// An ingress observation hit that is followed by a validation failure before
// any relayInfo exists still keeps its decision and original bytes.
func TestIngressObservationSurvivesLaterValidationFailure(t *testing.T) {
	require.NoError(t, i18n.Init())
	gin.SetMode(gin.TestMode)
	db, _ := newAuditTestDatabase(t, "sqlite", "")
	useLogExportDatabases(t, db, db, common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.Log{}))
	require.NoError(t, model.MigrateInterceptionStore())
	require.NoError(t, db.AutoMigrate(&model.AuditEventOutbox{}))
	user := &model.User{Username: "observe-ingress", AffCode: "observe-ingress", Group: "default"}
	require.NoError(t, db.Create(user).Error)

	previousConsume, previousError := common.LogConsumeEnabled, constant.ErrorLogEnabled
	common.LogConsumeEnabled, constant.ErrorLogEnabled = true, true
	t.Cleanup(func() { common.LogConsumeEnabled, constant.ErrorLogEnabled = previousConsume, previousError })
	t.Setenv("REQUEST_CONTENT_LOG_ENABLED", "false")
	require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{
		request_plugin_setting.InstancesOption: `[{"id":"f1","name":"Filter","plugin":"request-filter","enabled":true,"global":true,"config":{"keywords":"malware","hitAction":"observe"}}]`,
	}))
	t.Cleanup(func() {
		_ = config.GlobalConfig.LoadFromDB(map[string]string{request_plugin_setting.InstancesOption: "[]"})
	})

	const original = `{"model":"gpt-x","messages":[{"role":"user","content":"describe malware behavior"}],"web_search_options":{"search_context_size":"invalid"}}`
	requestID := common.NewRequestId()
	engine := gin.New()
	engine.Use(middleware.BodyStorageCleanup())
	engine.POST("/v1/chat/completions", func(c *gin.Context) {
		c.Set("id", user.Id)
		c.Set("username", user.Username)
		c.Set(common.RequestIdKey, requestID)
		common.SetContextKey(c, constant.ContextKeyOriginalModel, "gpt-x")
	}, middleware.RequestLogDiagnostics(), func(c *gin.Context) {
		_, _, ingressErr := requestplugin.Ingress(c, types.RelayFormatOpenAI)
		require.Nil(t, ingressErr, "an observe hit is not a rejection")
		// The relay's later validation fails before relayInfo is built; the
		// ingress steps live only on the request context.
		validationErr := types.NewErrorWithStatusCode(errors.New("invalid search_context_size"), types.ErrorCodeInvalidRequest, http.StatusBadRequest)
		service.RecordRelayErrorLog(c, 0, validationErr, nil)
		c.Status(http.StatusBadRequest)
	})
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(original))
	req.Header.Set("Content-Type", "application/json")
	resp := httptest.NewRecorder()
	engine.ServeHTTP(resp, req)
	require.Equal(t, http.StatusBadRequest, resp.Code)

	page, err := model.QueryInterceptionLog(t.Context(), model.InterceptionQuery{ViewerRole: common.RoleRootUser, RequestID: requestID})
	require.NoError(t, err)
	require.Len(t, page.Items, 1, "the observation must survive the later validation failure")
	assert.Equal(t, model.InterceptionKindKeywordObserved, page.Items[0].Kind)
	require.NoError(t, db.Where("request_id = ?", requestID).Delete(&model.Log{}).Error)
	evidence, err := model.GetAuditEvidence(t.Context(), requestID, common.RoleRootUser)
	require.NoError(t, err)
	require.NotNil(t, evidence)
	assert.Equal(t, original, string(evidence.Body))
	assert.True(t, evidence.BodyAvailable)
}
