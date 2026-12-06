package controller

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"testing/iotest"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	perfmetrics "github.com/QuantumNous/new-api/pkg/perf_metrics"
	"github.com/QuantumNous/new-api/relay/channel/claude"
	"github.com/QuantumNous/new-api/relay/channel/gemini"
	"github.com/QuantumNous/new-api/relay/channel/openai"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"

	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestSafeUpstreamErrorParsingAndClientEnvelopes(t *testing.T) {
	require.NoError(t, i18n.Init())
	const private = "Shared free quota exhausted; buy https://purchase.example/key, join group 123456, sk-private-fragment"
	for _, tc := range []struct {
		name     string
		body     string
		status   int
		category types.ClientErrorCategory
		readFail bool
	}{
		{"OpenAI promotional 403", `{"error":{"message":"` + private + `","type":"private-provider-type","code":"private-provider-code","param":"private-provider-param","metadata":{"offer":"private-provider-metadata"}}}`, http.StatusForbidden, types.ClientErrorUpstreamRejected, false},
		{"Claude structured quota", `{"type":"error","error":{"type":"insufficient_quota","message":"` + private + `"}}`, http.StatusTooManyRequests, types.ClientErrorUpstreamQuotaRestriction, false},
		{"JSON string", `{"error":"` + private + `"}`, http.StatusForbidden, types.ClientErrorUpstreamRejected, false},
		{"non JSON", private, http.StatusServiceUnavailable, types.ClientErrorUpstreamUnavailable, false},
		{"unreadable body", "", http.StatusTooManyRequests, types.ClientErrorUpstreamRateLimit, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, showBody := range []bool{false, true} {
				var reader io.Reader = strings.NewReader(tc.body)
				if tc.readFail {
					reader = iotest.ErrReader(errors.New("private-provider-read-error"))
				}
				resp := &http.Response{StatusCode: tc.status, Header: make(http.Header), Body: io.NopCloser(reader)}
				apiErr := service.RelayErrorHandler(t.Context(), resp, showBody)
				require.NotNil(t, apiErr)
				require.True(t, apiErr.IsUpstreamResponse())
				assert.Equal(t, tc.category, apiErr.SafeClientErrorCategory())
				if !tc.readFail && (showBody || tc.name != "non JSON") {
					assert.Contains(t, apiErr.Error(), private, "the internal cause is not a client projection")
				}
				originalErr, originalRelay := apiErr.Err, apiErr.RelayError
				originalCode, originalType := apiErr.GetErrorCode(), apiErr.GetErrorType()
				originalMetadata := string(apiErr.Metadata)
				rejection := service.ClassifyUpstreamRejection(apiErr)
				for _, lang := range []string{"en", "zh-CN", "zh-TW"} {
					for _, format := range []types.RelayFormat{types.RelayFormatOpenAI, types.RelayFormatClaude, types.RelayFormatOpenAIResponses} {
						w := httptest.NewRecorder()
						c, _ := gin.CreateTestContext(w)
						c.Request = httptest.NewRequest(http.MethodPost, "/stream", nil)
						c.Request.Header.Set("Accept-Language", lang)
						c.Set(common.RequestIdKey, "req-safe-upstream")
						service.PrepareSafeClientError(c, apiErr)
						expected := common.MessageWithRequestId(i18n.Translate(lang, string(tc.category)), "req-safe-upstream")
						openAIErr, claudeErr := apiErr.ToOpenAIError(), apiErr.ToClaudeError()
						assert.Equal(t, expected, openAIErr.Message)
						assert.Equal(t, expected, claudeErr.Message)
						assert.Equal(t, string(types.ErrorTypeUpstreamError), openAIErr.Type)
						assert.Equal(t, openAIErr.Type, claudeErr.Type)
						assert.Equal(t, string(tc.category), openAIErr.Code)
						assert.Empty(t, openAIErr.Param)
						assert.Empty(t, openAIErr.Metadata)
						helper.SetEventStreamHeaders(c)
						require.NoError(t, helper.PingData(c))
						writeRelayStreamError(c, format, apiErr)
						streamStatus, ok := common.GetContextKeyType[*relaycommon.StreamStatus](c, constant.ContextKeyResponseStreamStatus)
						require.True(t, ok)
						require.NotNil(t, streamStatus)
						assert.Equal(t, apiErr.GetInternalErrorType(), streamStatus.OutcomeSnapshot().ErrorType)
						assert.Equal(t, string(originalCode), streamStatus.OutcomeSnapshot().ErrorCode)
						assert.Equal(t, tc.status, streamStatus.OutcomeSnapshot().ErrorStatus)
						assert.Equal(t, http.StatusOK, w.Code, "an already open SSE response keeps its HTTP status")
						assert.Contains(t, w.Header().Get("Content-Type"), "text/event-stream")
						assert.Contains(t, w.Body.String(), expected)
						for _, secret := range []string{"purchase.example", "123456", "sk-private", "private-provider", "Shared free quota"} {
							assert.NotContains(t, w.Body.String(), secret)
						}
						switch format {
						case types.RelayFormatClaude:
							assert.Contains(t, w.Body.String(), "event: error\n")
						case types.RelayFormatOpenAIResponses:
							assert.Contains(t, w.Body.String(), "event: response.failed\n")
						default:
							assert.Contains(t, w.Body.String(), "data: [DONE]")
						}
					}
				}
				if originalErr == nil {
					assert.Nil(t, apiErr.Err)
				} else {
					assert.Same(t, originalErr, apiErr.Err)
				}
				assert.Equal(t, originalRelay, apiErr.RelayError)
				assert.Equal(t, originalCode, apiErr.GetErrorCode())
				assert.Equal(t, originalType, apiErr.GetErrorType())
				assert.Equal(t, originalMetadata, string(apiErr.Metadata))
				assert.Equal(t, tc.status, apiErr.StatusCode)
				assert.Equal(t, rejection, service.ClassifyUpstreamRejection(apiErr))
				assert.True(t, types.IsRecordErrorLog(apiErr))
				assert.False(t, types.IsSkipRetryError(apiErr))
			}
		})
	}
}

func TestSafeUpstreamParsedProtocolErrors(t *testing.T) {
	require.NoError(t, i18n.Init())
	previousTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = previousTimeout })
	const private = "Shared free quota exhausted; buy https://purchase.example/key, join group 123456, sk-private-fragment"
	const openAIBody = `{"error":{"message":"` + private + `","type":"private-provider-type","code":"private-provider-code"}}`
	for _, name := range []string{"Chat JSON", "Responses JSON", "Responses to Chat JSON", "buffered Responses failure", "native Responses SSE", "Responses to Chat SSE", "Responses to Claude SSE", "Claude to Responses SSE", "Gemini Chat blocked", "Gemini Responses blocked", "Gemini empty local"} {
		t.Run(name, func(t *testing.T) {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
			c.Request.Header.Set("Accept-Language", "en")
			c.Set(common.RequestIdKey, "req-parsed-error")
			info := &relaycommon.RelayInfo{OriginModelName: "gpt-test", DisablePing: true, StartTime: time.Now(),
				RelayFormat: types.RelayFormatOpenAIResponses, ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "gpt-test"}}
			body := openAIBody
			switch name {
			case "buffered Responses failure", "native Responses SSE", "Responses to Chat SSE", "Responses to Claude SSE":
				body = "data: " + `{"type":"response.failed","response":{"status":"failed","error":{"message":"` + private + `","type":"private-provider-type","code":"private-provider-code"}}}` + "\n\n"
				if name != "buffered Responses failure" {
					info.IsStream = true
				}
				if name == "Responses to Chat SSE" {
					info.RelayFormat = types.RelayFormatOpenAI
				} else if name == "Responses to Claude SSE" {
					info.RelayFormat = types.RelayFormatClaude
				}
			case "Claude to Responses SSE":
				info.IsStream = true
				body = "data: " + `{"type":"error","error":{"type":"private-provider-type","message":"` + private + `"}}` + "\n\n"
			case "Gemini Chat blocked", "Gemini Responses blocked":
				body = `{"candidates":[],"promptFeedback":{"blockReason":"` + private + `"}}`
			case "Gemini empty local":
				body = `{"candidates":[]}`
			}
			resp := &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}
			var apiErr *types.NewAPIError
			switch name {
			case "Chat JSON":
				_, apiErr = openai.OpenaiHandler(c, info, resp)
			case "Responses JSON":
				_, apiErr = openai.OaiResponsesHandler(c, info, resp)
			case "Responses to Chat JSON":
				_, apiErr = openai.OaiResponsesToChatHandler(c, info, resp)
			case "buffered Responses failure":
				_, apiErr = openai.OaiResponsesToChatBufferedStreamHandler(c, info, resp)
			case "native Responses SSE":
				gate := helper.InstallStreamCommitGate(c, time.Minute)
				defer gate.Finish(c)
				_, apiErr = openai.OaiResponsesStreamHandler(c, info, resp)
			case "Responses to Chat SSE", "Responses to Claude SSE":
				_, apiErr = openai.OaiResponsesToChatStreamHandler(c, info, resp)
			case "Claude to Responses SSE":
				_, apiErr = claude.ClaudeResponsesStreamHandler(c, resp, info)
			case "Gemini Chat blocked", "Gemini empty local":
				_, apiErr = gemini.GeminiChatHandler(c, info, resp)
			case "Gemini Responses blocked":
				_, apiErr = gemini.GeminiResponsesHandler(c, info, resp)
			}
			if name == "Gemini empty local" {
				require.Nil(t, apiErr)
				assert.Contains(t, w.Body.String(), "empty response from Gemini API")
				assert.Equal(t, "gemini_empty_candidates", common.GetContextKeyString(c, constant.ContextKeyAdminRejectReason))
				return
			}
			if name == "Claude to Responses SSE" || name == "Gemini Chat blocked" {
				require.Nil(t, apiErr)
				assert.Contains(t, w.Body.String(), "req-parsed-error")
				if name == "Claude to Responses SSE" {
					assert.Contains(t, w.Body.String(), "response.failed")
					assert.Contains(t, w.Body.String(), string(types.ClientErrorUpstreamUnavailable))
				} else {
					assert.Equal(t, http.StatusBadRequest, w.Code)
					assert.Contains(t, w.Body.String(), string(types.ClientErrorUpstreamRejected))
				}
			} else {
				require.NotNil(t, apiErr)
				assert.True(t, apiErr.IsUpstreamResponse())
				assert.Contains(t, apiErr.Error(), private)
				service.PrepareSafeClientError(c, apiErr)
				payload, err := common.Marshal(apiErr.ToOpenAIError())
				require.NoError(t, err)
				_, err = w.Write(payload)
				require.NoError(t, err)
				if name == "native Responses SSE" || name == "Responses to Chat SSE" || name == "Responses to Claude SSE" {
					require.NotNil(t, info.StreamStatus)
					assert.Equal(t, "private-provider-type", info.StreamStatus.OutcomeSnapshot().ErrorType, "stream classification must use the preserved provider type")
				}
			}
			if strings.HasPrefix(name, "Gemini") {
				assert.Equal(t, "gemini_prompt_blocked", common.GetContextKeyString(c, constant.ContextKeyAdminRejectReason))
			}
			for _, secret := range []string{"purchase.example", "123456", "sk-private", "private-provider", "Shared free quota"} {
				assert.NotContains(t, w.Body.String(), secret)
			}
		})
	}
}

func TestSafeUpstreamRelayClientResponses(t *testing.T) {
	user, token := setupResponsesWSRequestTest(t)
	db := model.DB
	require.NoError(t, db.AutoMigrate(&model.Channel{}, &model.Ability{}, &model.ChannelKeyEntry{}))
	previousRetries, previousConsume, previousErrors := common.RetryTimes, common.LogConsumeEnabled, constant.ErrorLogEnabled
	previousCount, previousBatch := constant.CountToken, common.BatchUpdateEnabled
	previousRatios, previousGroups := ratio_setting.ModelRatio2JSONString(), ratio_setting.GroupRatio2JSONString()
	quota := operation_setting.GetQuotaSetting()
	previousFree := quota.EnableFreeModelPreConsume
	affinity := operation_setting.GetChannelAffinitySetting()
	previousAffinity := *affinity
	common.RetryTimes, common.LogConsumeEnabled, constant.ErrorLogEnabled = 0, false, false
	constant.CountToken, common.BatchUpdateEnabled, quota.EnableFreeModelPreConsume = false, false, false
	*affinity = operation_setting.ChannelAffinitySetting{RetryAvoidFailedChannels: true}
	t.Cleanup(func() {
		common.RetryTimes, common.LogConsumeEnabled, constant.ErrorLogEnabled = previousRetries, previousConsume, previousErrors
		constant.CountToken, common.BatchUpdateEnabled, quota.EnableFreeModelPreConsume = previousCount, previousBatch, previousFree
		*affinity = previousAffinity
		require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(previousRatios))
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(previousGroups))
	})
	require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(`{"safe-upstream-test":0}`))
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1}`))
	service.InitHttpClient()
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Retry-After", "17")
		w.WriteHeader(http.StatusForbidden)
		_, _ = io.WriteString(w, `{"error":{"message":"Shared free quota exhausted; buy https://purchase.example/key, join group 123456, sk-private-fragment","type":"private-provider-type","code":"private-provider-code"}}`)
	}))
	t.Cleanup(upstream.Close)
	channel := &model.Channel{Name: "safe-upstream", Type: constant.ChannelTypeOpenAI, Key: "test-only-safe-upstream", BaseURL: &upstream.URL,
		Status: common.ChannelStatusEnabled, Group: "default", Models: "safe-upstream-test", AutoBan: common.GetPointer(0)}
	require.NoError(t, channel.Insert())
	t.Cleanup(func() {
		require.NoError(t, db.Where("channel_id = ?", channel.Id).Delete(&model.ChannelKeyEntry{}).Error)
		require.NoError(t, db.Where("channel_id = ?", channel.Id).Delete(&model.Ability{}).Error)
		require.NoError(t, db.Delete(channel).Error)
	})
	for _, tc := range []struct {
		path   string
		body   string
		format types.RelayFormat
	}{
		{"/v1/chat/completions", `{"model":"safe-upstream-test","messages":[{"role":"user","content":"hello"}]}`, types.RelayFormatOpenAI},
		{"/v1/messages", `{"model":"safe-upstream-test","max_tokens":16,"messages":[{"role":"user","content":"hello"}]}`, types.RelayFormatClaude},
		{"/v1/responses", `{"model":"safe-upstream-test","input":"hello"}`, types.RelayFormatOpenAIResponses},
	} {
		t.Run(string(tc.format), func(t *testing.T) {
			beforeCalls := calls.Load()
			requestID := common.NewRequestId()
			engine := gin.New()
			var events []service.PolicyEvent
			var retryAfter string
			engine.POST(tc.path, middleware.TokenAuth(), middleware.Distribute(), func(c *gin.Context) {
				defer common.CleanupBodyStorage(c)
				c.Set(common.RequestIdKey, requestID)
				common.SetContextKey(c, constant.ContextKeyUserSetting, dto.UserSetting{Language: "en"})
				Relay(c, tc.format)
				events = service.RequestPolicy(c).Events()
				retryAfter = helper.UpstreamRetryAfter(c)
			})
			request := httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(tc.body))
			request.Header.Set("Content-Type", "application/json")
			request.Header.Set("Authorization", "Bearer sk-"+token.Key)
			w := httptest.NewRecorder()
			engine.ServeHTTP(w, request)
			assert.Equal(t, http.StatusForbidden, w.Code)
			assert.Contains(t, w.Header().Get("Content-Type"), "application/json")
			assert.Equal(t, "17", retryAfter, "the original upstream backoff remains available to routing")
			assert.Equal(t, beforeCalls+1, calls.Load(), "safe projection must not cause replay")
			var response struct {
				Type  string            `json:"type"`
				Error types.OpenAIError `json:"error"`
			}
			require.NoError(t, common.Unmarshal(w.Body.Bytes(), &response))
			assert.Equal(t, string(types.ErrorTypeUpstreamError), response.Error.Type)
			assert.Equal(t, common.MessageWithRequestId(types.ClientErrorUpstreamRejected.DefaultMessage(), requestID), response.Error.Message)
			if tc.format == types.RelayFormatClaude {
				assert.Equal(t, "error", response.Type)
				assert.Nil(t, response.Error.Code)
			} else {
				assert.Equal(t, string(types.ClientErrorUpstreamRejected), response.Error.Code)
			}
			assert.Empty(t, response.Error.Param)
			assert.Empty(t, response.Error.Metadata)
			require.NotEmpty(t, events)
			assert.Equal(t, "attempt_budget_exhausted", events[len(events)-1].Decision.Reason)
			assert.Equal(t, "private-provider-code", events[len(events)-1].ErrorCode, "retry evidence stays internal and unchanged")
			for _, secret := range []string{"purchase.example", "123456", "sk-private", "private-provider", "Shared free quota"} {
				assert.NotContains(t, w.Body.String(), secret)
			}
		})
	}
	var storedUser model.User
	var storedToken model.Token
	require.NoError(t, db.First(&storedUser, user.Id).Error)
	require.NoError(t, db.First(&storedToken, token.Id).Error)
	assert.Equal(t, user.Quota, storedUser.Quota, "rejected free-model requests do not charge the wallet")
	assert.Equal(t, token.RemainQuota, storedToken.RemainQuota, "rejected free-model requests do not charge the token")
}

func TestSafeUpstreamResponsesWSTurnPreservesErrorAndExclusion(t *testing.T) {
	user, token := setupResponsesWSRequestTest(t)
	require.NoError(t, model.LOG_DB.AutoMigrate(&model.Log{}))
	require.NoError(t, model.MigrateLogRequestDetails())
	previousErrors := constant.ErrorLogEnabled
	constant.ErrorLogEnabled = true
	t.Cleanup(func() { constant.ErrorLogEnabled = previousErrors })
	t.Setenv("REQUEST_CONTENT_LOG_ENABLED", "true")
	runner, _ := newResponsesWSTestRunner(t, token)
	for _, lang := range []string{"en", "zh-CN"} {
		t.Run(lang, func(t *testing.T) {
			requestID := common.NewRequestId()
			apiErr := types.WithOpenAIError(types.OpenAIError{Type: "private-provider-type", Code: "private-provider-code",
				Message: "buy https://purchase.example/key, join group 123456, sk-private-fragment"}, http.StatusForbidden,
				types.ErrOptionWithUpstreamResponse(), types.ErrOptionWithNoRecordErrorLog())
			originalErr, originalRelay := apiErr.Err, apiErr.RelayError
			request := httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(`{"input":"private excluded input"}`))
			returned := runner(request, requestID, func(c *gin.Context) *types.NewAPIError {
				_, err := common.GetBodyStorage(c)
				require.NoError(t, err)
				common.SetContextKey(c, constant.ContextKeyUserSetting, dto.UserSetting{Language: lang})
				return apiErr
			})
			require.Same(t, apiErr, returned)
			assert.Equal(t, common.MessageWithRequestId(i18n.Translate(lang, i18n.MsgRelayUpstreamRejected), requestID), returned.ToOpenAIError().Message)
			assert.Same(t, originalErr, returned.Err)
			assert.Equal(t, originalRelay, returned.RelayError)
			assert.Equal(t, types.ErrorCode("private-provider-code"), returned.GetErrorCode())
			assert.Equal(t, http.StatusForbidden, returned.StatusCode)
			assert.False(t, types.IsRecordErrorLog(returned))
			var logCount, detailCount int64
			require.NoError(t, model.LOG_DB.Model(&model.Log{}).Where("request_id = ? AND user_id = ?", requestID, user.Id).Count(&logCount).Error)
			require.NoError(t, model.LOG_DB.Model(&model.LogRequestDetail{}).Where("request_id = ?", requestID).Count(&detailCount).Error)
			assert.Zero(t, logCount)
			assert.Zero(t, detailCount)
		})
	}
}

func TestSafeUpstreamErrorStorageAndNoRecordPolicy(t *testing.T) {
	require.NoError(t, i18n.Init())
	db, _ := newAuditTestDatabase(t, "sqlite", "")
	useLogExportDatabases(t, db, db, common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.Log{}))
	require.NoError(t, model.MigrateLogRequestDetails())
	user := &model.User{Username: "safe-upstream-log", AffCode: "safe-upstream-log"}
	require.NoError(t, db.Create(user).Error)
	previousErrorLog := constant.ErrorLogEnabled
	constant.ErrorLogEnabled = true
	t.Cleanup(func() { constant.ErrorLogEnabled = previousErrorLog })
	t.Setenv("REQUEST_CONTENT_LOG_ENABLED", "true")
	const private = "Shared free quota exhausted; buy https://purchase.example/key, join group 123456, sk-private-fragment"
	for _, name := range []string{"OpenAI", "Claude", "local after upstream", "excluded"} {
		t.Run(name, func(t *testing.T) {
			requestID := common.NewRequestId()
			engine := gin.New()
			engine.Use(middleware.BodyStorageCleanup(), func(c *gin.Context) {
				c.Set("id", user.Id)
				c.Set("username", user.Username)
				c.Set(common.RequestIdKey, requestID)
				common.SetContextKey(c, constant.ContextKeyUserSetting, dto.UserSetting{Language: "zh-CN"})
			})
			engine.POST("/v1/responses", middleware.RequestLogDiagnostics(), func(c *gin.Context) {
				_, err := common.GetBodyStorage(c)
				require.NoError(t, err)
				apiErr := service.RelayErrorHandler(t.Context(), &http.Response{StatusCode: http.StatusForbidden,
					Body: io.NopCloser(strings.NewReader(`{"error":{"message":"` + private + `","type":"private-provider-type","code":"private-provider-code","metadata":{"offer":"private-provider-metadata"}}}`))}, false)
				if name == "Claude" {
					apiErr = types.WithClaudeError(types.ClaudeError{Type: "private-provider-type", Message: private}, http.StatusForbidden, types.ErrOptionWithUpstreamResponse())
				}
				if name == "excluded" {
					apiErr = apiErr.WithInternalErrorCode(apiErr.GetErrorCode(), types.ErrOptionWithNoRecordErrorLog())
				}
				state := service.RequestPolicy(c)
				state.AddEvent(service.PolicyEvent{ChannelID: 40, ErrorCode: "private-earlier-provider-code", ErrorSource: "upstream", Decision: service.PolicyDecision{Action: "retry", Reason: "retry_status_matched", Source: "global"}})
				state.AddEvent(service.PolicyEvent{ChannelID: 41, ErrorCode: string(apiErr.GetErrorCode()), ErrorSource: "upstream", Decision: service.PolicyDecision{Action: "stop", Reason: "attempt_budget_exhausted", Source: "global"}})
				if name == "local after upstream" {
					apiErr = types.NewErrorWithStatusCode(errors.New("Local validation remains useful"), types.ErrorCodeInvalidRequest, http.StatusBadRequest)
				}
				state.AddEvent(service.PolicyEvent{ErrorCode: string(types.ErrorCodeInvalidRequest), ErrorSource: "local", Decision: service.PolicyDecision{Action: "stop", Reason: "local_rejection", Source: "system"}})
				originalEvents := state.Events()
				originalErr, originalRelay := apiErr.Err, apiErr.RelayError
				originalCode, originalType, originalStatus := apiErr.GetErrorCode(), apiErr.GetErrorType(), apiErr.StatusCode
				service.PrepareSafeClientError(c, apiErr)
				service.RecordRelayErrorLog(c, 41, apiErr, nil)
				assert.Equal(t, originalEvents, state.Events(), "stored policy evidence must be a detached copy")
				assert.Same(t, originalErr, apiErr.Err)
				assert.Equal(t, originalRelay, apiErr.RelayError)
				assert.Equal(t, originalCode, apiErr.GetErrorCode())
				assert.Equal(t, originalType, apiErr.GetErrorType())
				assert.Equal(t, originalStatus, apiErr.StatusCode)
				assert.Equal(t, name != "excluded", types.IsRecordErrorLog(apiErr))
				assert.Equal(t, name == "excluded", c.GetBool("request_error_log_excluded"))
				if name == "Claude" {
					c.JSON(apiErr.StatusCode, gin.H{"type": "error", "error": apiErr.ToClaudeError()})
				} else {
					c.JSON(apiErr.StatusCode, gin.H{"error": apiErr.ToOpenAIError()})
				}
			})
			request := httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(`{"input":"original prompt"}`))
			request.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			engine.ServeHTTP(w, request)
			local := name == "local after upstream"
			if local {
				assert.Equal(t, http.StatusBadRequest, w.Code)
				assert.Contains(t, w.Body.String(), "Local validation remains useful")
			} else {
				assert.Equal(t, http.StatusForbidden, w.Code)
				assert.Contains(t, w.Body.String(), common.MessageWithRequestId(i18n.Translate("zh-CN", i18n.MsgRelayUpstreamRejected), requestID))
			}
			var logs []model.Log
			require.NoError(t, db.Where("request_id = ?", requestID).Find(&logs).Error)
			if name == "excluded" {
				assert.Empty(t, logs, "fallback diagnostics must not recreate an excluded error")
				var detailCount int64
				require.NoError(t, db.Model(&model.LogRequestDetail{}).Where("request_id = ?", requestID).Count(&detailCount).Error)
				assert.Zero(t, detailCount, "excluded errors must not store request content")
				return
			}
			require.Len(t, logs, 1)
			assert.Equal(t, requestID, logs[0].RequestId)
			assert.Equal(t, 41, logs[0].ChannelId)
			var other struct {
				Code   string `json:"error_code"`
				Type   string `json:"error_type"`
				Status int    `json:"status_code"`
				Admin  struct {
					Events []service.PolicyEvent `json:"request_policy"`
				} `json:"admin_info"`
			}
			require.NoError(t, common.UnmarshalJsonStr(logs[0].Other, &other))
			require.Len(t, other.Admin.Events, 3)
			assert.Equal(t, string(types.ClientErrorUpstreamGeneric), other.Admin.Events[0].ErrorCode)
			assert.Equal(t, string(types.ClientErrorUpstreamGeneric), other.Admin.Events[1].ErrorCode)
			assert.Equal(t, string(types.ErrorCodeInvalidRequest), other.Admin.Events[2].ErrorCode)
			assert.Equal(t, "retry_status_matched", other.Admin.Events[0].Decision.Reason)
			if local {
				assert.Contains(t, logs[0].Content, "Local validation remains useful")
				assert.Equal(t, string(types.ErrorCodeInvalidRequest), other.Code)
				assert.Equal(t, string(types.ErrorTypeNewAPIError), other.Type)
				assert.Equal(t, http.StatusBadRequest, other.Status)
			} else {
				assert.Equal(t, types.ClientErrorUpstreamRejected.DefaultMessage(), logs[0].Content, "storage uses a stable English key, not the localized client message")
				assert.Equal(t, string(types.ClientErrorUpstreamRejected), other.Code)
				assert.Equal(t, string(types.ErrorTypeUpstreamError), other.Type)
				assert.Equal(t, http.StatusForbidden, other.Status)
			}
			for _, secret := range []string{"purchase.example", "123456", "sk-private", "private-provider", "private-earlier-provider", "Shared free quota"} {
				assert.NotContains(t, logs[0].Content+logs[0].Other+w.Body.String(), secret)
			}
		})
	}
}

func TestSafeUpstreamNormalizationPreservesClassification(t *testing.T) {
	require.NoError(t, i18n.Init())
	for _, tc := range []struct {
		name      string
		provider  types.OpenAIError
		status    int
		rejection service.UpstreamRejection
		fee       bool
	}{
		{"concurrency from type", types.OpenAIError{Type: "concurrency_limit_exceeded", Code: "server_error", Message: "private-provider-message"}, http.StatusTooManyRequests, service.UpstreamRejectionConcurrency, false},
		{"quota before rate type", types.OpenAIError{Type: "rate_limit_error", Code: "insufficient_quota", Message: "private-provider-message"}, http.StatusTooManyRequests, service.UpstreamRejectionQuota, false},
		{"CSAM fee", types.OpenAIError{Type: "permission_error", Code: "provider_code", Message: service.CSAMViolationMarker + " private-provider-message"}, http.StatusForbidden, service.UpstreamRejectionNone, true},
		{"usage violation fee", types.OpenAIError{Type: "permission_error", Code: "provider_code", Message: service.ContentViolatesUsageMarker + " private-provider-message"}, http.StatusForbidden, service.UpstreamRejectionNone, true},
		{"existing fee", types.OpenAIError{Type: "permission_error", Code: "violation_fee.existing", Message: "private-provider-message"}, http.StatusForbidden, service.UpstreamRejectionNone, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			apiErr := types.WithOpenAIError(tc.provider, tc.status, types.ErrOptionWithUpstreamResponse(), types.ErrOptionWithNoRecordErrorLog())
			originalErr, originalRelay, originalCode := apiErr.Err, apiErr.RelayError, apiErr.GetErrorCode()
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
			c.Request.Header.Set("Accept-Language", "en")
			c.Set(common.RequestIdKey, "req-normalized")
			assert.Equal(t, tc.rejection, service.ClassifyUpstreamRejection(apiErr))
			outcome := perfmetrics.ClassifyRelayOutcome(t.Context(), &relaycommon.RelayInfo{}, apiErr)
			service.PrepareSafeClientError(c, apiErr)
			assert.Equal(t, outcome, perfmetrics.ClassifyRelayOutcome(t.Context(), &relaycommon.RelayInfo{}, apiErr))
			normalized := service.NormalizeViolationFeeError(apiErr)
			require.NotNil(t, normalized)
			assert.Equal(t, tc.rejection, service.ClassifyUpstreamRejection(normalized))
			assert.Equal(t, tc.provider.Type, normalized.GetInternalErrorType())
			if tc.fee {
				assert.Equal(t, perfmetrics.OutcomeIgnored, perfmetrics.ClassifyRelayOutcome(t.Context(), &relaycommon.RelayInfo{}, normalized))
			} else {
				assert.Equal(t, outcome, perfmetrics.ClassifyRelayOutcome(t.Context(), &relaycommon.RelayInfo{}, normalized))
			}
			assert.Same(t, originalErr, normalized.Err)
			assert.Equal(t, originalRelay, normalized.RelayError)
			assert.Equal(t, tc.status, normalized.StatusCode)
			assert.True(t, normalized.IsUpstreamResponse())
			assert.False(t, types.IsRecordErrorLog(normalized))
			assert.Equal(t, tc.fee, types.IsSkipRetryError(normalized))
			assert.Equal(t, originalCode, apiErr.GetErrorCode(), "normalizing a fee must not alter the original error")
			assert.False(t, types.IsSkipRetryError(apiErr))
			assert.NotContains(t, normalized.ToOpenAIError().Message, "private-provider")
			if tc.fee {
				assert.NotSame(t, apiErr, normalized)
				assert.True(t, service.IsViolationFeeCode(normalized.GetErrorCode()))
			}
		})
	}
}

func TestRequestContentRelayLogLifecycle(t *testing.T) {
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
		{"unread rejection", http.StatusTooManyRequests, []int{model.LogTypeError}, false, common.RequestContentStatusUnavailable},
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
			resp := httptest.NewRecorder()
			engine.ServeHTTP(resp, req)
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
	db, _ := newAuditTestDatabase(t, "sqlite", "")
	useLogExportDatabases(t, db, db, common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.Log{}))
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
	previousConsume, previousError := common.LogConsumeEnabled, constant.ErrorLogEnabled
	common.LogConsumeEnabled, constant.ErrorLogEnabled = true, true
	t.Cleanup(func() { common.LogConsumeEnabled, constant.ErrorLogEnabled = previousConsume, previousError })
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
			assert.Equal(t, string(recordedErr.GetErrorCode()), errorOther["error_code"])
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
