package service

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/tokenkit"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
)

func setupResponsesRequestBindingDB(t *testing.T) *gorm.DB {
	t.Helper()
	previousDB, previousLogDB := model.DB, model.LOG_DB
	previousType, previousLogType := common.MainDatabaseType(), common.LogDatabaseType()
	database, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{Logger: gormlogger.Default.LogMode(gormlogger.Silent)})
	require.NoError(t, err)
	sqlDB, err := database.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() {
		model.DB, model.LOG_DB = previousDB, previousLogDB
		common.SetDatabaseTypes(previousType, previousLogType)
		require.NoError(t, sqlDB.Close())
	})
	model.DB, model.LOG_DB = database, database
	common.SetDatabaseTypes(common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
	require.NoError(t, database.AutoMigrate(&model.LogRequestManifest{}, &model.LogRequestPendingResponseRef{}, &model.LogRequestResponseRef{}))
	return database
}

func responsesRequestBindingContext(snapshot *common.RequestContentSnapshot) (*gin.Context, *relaycommon.RelayInfo) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	c.Set(common.RequestIdKey, "binding-request")
	common.SetContextKey(c, constant.ContextKeyUserId, 7)
	common.SetContextKey(c, constant.ContextKeyTokenId, 11)
	common.RestoreRequestContent(c, snapshot)
	return c, &relaycommon.RelayInfo{RequestId: "binding-request", UserId: 7, TokenId: 11}
}

func TestRecordResponsesRequestIDCaptureIdentity(t *testing.T) {
	database := setupResponsesRequestBindingDB(t)
	for _, tc := range []struct {
		name              string
		status            string
		disabled          bool
		absent            bool
		wrongUser         bool
		wrongToken        bool
		wrongTurn         bool
		wrongSnapshotUser bool
		wrongSnapshotTurn bool
		want              int64
	}{
		{name: "recorded", status: common.RequestContentStatusRecorded, want: 1},
		{name: "truncated", status: common.RequestContentStatusTruncated, want: 1},
		{name: "disabled setting", status: common.RequestContentStatusRecorded, disabled: true},
		{name: "disabled snapshot", status: common.RequestContentStatusDisabled},
		{name: "uncaptured", status: common.RequestContentStatusUnavailable},
		{name: "absent capture", absent: true},
		{name: "different user", status: common.RequestContentStatusRecorded, wrongUser: true},
		{name: "different token", status: common.RequestContentStatusRecorded, wrongToken: true},
		{name: "previous socket turn", status: common.RequestContentStatusRecorded, wrongTurn: true},
		{name: "foreign capture owner", status: common.RequestContentStatusRecorded, wrongSnapshotUser: true},
		{name: "stale capture snapshot", status: common.RequestContentStatusRecorded, wrongSnapshotTurn: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("REQUEST_CONTENT_LOG_ENABLED", "true")
			if tc.disabled {
				t.Setenv("REQUEST_CONTENT_LOG_ENABLED", "false")
			}
			snapshot := &common.RequestContentSnapshot{Ref: common.GetUUID(), RequestID: "binding-request", UserID: 7, Status: tc.status}
			if tc.absent {
				snapshot = nil
			}
			if tc.wrongSnapshotUser {
				snapshot.UserID = 8
			}
			if tc.wrongSnapshotTurn {
				snapshot.RequestID = "previous-binding-request"
			}
			c, info := responsesRequestBindingContext(snapshot)
			if tc.wrongUser {
				info.UserId = 8
			}
			if tc.wrongToken {
				info.TokenId = 12
			}
			if tc.wrongTurn {
				info.RequestId = "next-binding-request"
			}
			responseID := "resp_" + common.GetUUID()
			RecordResponsesRequestID(c, info, responseID)
			var count int64
			require.NoError(t, database.Model(&model.LogRequestPendingResponseRef{}).Where("response_id = ?", responseID).Count(&count).Error)
			assert.Equal(t, tc.want, count)
			if tc.want == 1 {
				var pending model.LogRequestPendingResponseRef
				require.NoError(t, database.Where("response_id = ?", responseID).Take(&pending).Error)
				assert.Equal(t, snapshot.Ref, pending.Ref)
				assert.Equal(t, snapshot.RequestID, pending.RequestID)
				assert.Equal(t, 7, pending.UserID)
				assert.Equal(t, 11, pending.TokenID)
			}
		})
	}
}

func TestRecordResponsesRequestIDPendingAndTenantIsolation(t *testing.T) {
	database := setupResponsesRequestBindingDB(t)
	t.Setenv("REQUEST_CONTENT_LOG_ENABLED", "true")
	snapshot := &common.RequestContentSnapshot{Ref: common.GetUUID(), RequestID: "binding-request", UserID: 7, Status: common.RequestContentStatusRecorded}
	c, info := responsesRequestBindingContext(snapshot)
	RecordResponsesRequestID(c, info, "resp_pending")
	manifest := model.LogRequestManifest{
		Ref: snapshot.Ref, RequestID: snapshot.RequestID, UserID: 7, TokenID: 11,
		SessionID: "session-bound", Turn: 2, TurnSeq: 2,
	}
	require.NoError(t, database.Create(&manifest).Error)
	require.NoError(t, model.RecoverPendingRequestResponseIDs(context.Background(), 10))
	var bound model.LogRequestResponseRef
	require.NoError(t, database.Where("response_id = ? AND user_id = ? AND token_id = ?", "resp_pending", 7, 11).Take(&bound).Error)
	assert.Equal(t, manifest.Ref, bound.Ref)
	assert.Equal(t, manifest.RequestID, bound.RequestID)
	assert.Equal(t, manifest.SessionID, bound.SessionID)
	assert.Equal(t, manifest.TurnSeq, bound.TurnSeq)
	var count int64
	require.NoError(t, database.Model(&model.LogRequestPendingResponseRef{}).Where("ref = ?", manifest.Ref).Count(&count).Error)
	assert.Zero(t, count)

	// The same provider id may exist for another tenant without changing this turn.
	foreign := model.LogRequestResponseRef{ResponseID: "resp_pending", UserID: 8, TokenID: 11, SessionID: "foreign-session", Ref: common.GetUUID(), RequestID: "foreign-request"}
	require.NoError(t, database.Create(&foreign).Error)
	RecordResponsesRequestID(c, info, "resp_pending")
	var foreignAfter model.LogRequestResponseRef
	require.NoError(t, database.Where("response_id = ? AND user_id = ? AND token_id = ?", "resp_pending", 8, 11).Take(&foreignAfter).Error)
	assert.Equal(t, foreign, foreignAfter)

	// A capture reference cannot be rebound through a manifest owned by another token.
	require.NoError(t, database.Model(&model.LogRequestManifest{}).Where("ref = ?", manifest.Ref).Update("token_id", 12).Error)
	RecordResponsesRequestID(c, info, "resp_wrong_tenant")
	require.NoError(t, database.Model(&model.LogRequestResponseRef{}).Where("response_id = ?", "resp_wrong_tenant").Count(&count).Error)
	assert.Zero(t, count)
}

func TestResponsesUsageAccumulatorTerminalAccounting(t *testing.T) {
	operation_setting.SetToolPriceForTest("responses_priced_fn", 5)
	t.Cleanup(func() { operation_setting.DeleteToolPriceForTest("responses_priced_fn") })
	for _, tc := range []struct {
		eventType  string
		wantImages int
	}{
		{eventType: "response.completed", wantImages: 1},
		{eventType: "response.done", wantImages: 1},
		{eventType: "response.incomplete", wantImages: 1},
		{eventType: "response.failed", wantImages: 1},
		{eventType: "response.cancelled", wantImages: 1},
		{eventType: "response.canceled", wantImages: 1},
	} {
		t.Run(tc.eventType, func(t *testing.T) {
			info := &relaycommon.RelayInfo{OriginModelName: "gpt-5.1", StreamStatus: relaycommon.NewStreamStatus()}
			accumulator := NewResponsesUsageAccumulator(info)
			for _, item := range []dto.ResponsesOutput{
				{Type: dto.BuildInCallWebSearchCall},
				{Type: dto.BuildInCallFileSearchCall},
				{Type: dto.BuildInCallFunctionCall, Name: "responses_priced_fn"},
				{Type: dto.BuildInCallFunctionCall, Name: "responses_unpriced_fn"},
			} {
				accumulator.Observe(&dto.ResponsesStreamResponse{Type: dto.ResponsesOutputTypeItemDone, Item: &item}, nil)
			}
			image := dto.ResponsesOutput{ID: "image-1", Type: dto.ResponsesOutputTypeImageGenerationCall, Status: "completed", Result: "image-data"}
			accumulator.Observe(&dto.ResponsesStreamResponse{Type: dto.ResponsesOutputTypeItemDone, Item: &image}, nil)
			upstream := &dto.Usage{InputTokens: 20, OutputTokens: 5, TotalTokens: 25, InputTokensDetails: &dto.InputTokenDetails{CachedTokens: 4}}
			upstream.BillingUsage = dto.NewOpenAIResponsesBillingUsage(upstream)
			terminal := &dto.ResponsesStreamResponse{
				Type: tc.eventType,
				Response: &dto.OpenAIResponsesResponse{
					Usage: upstream, Output: []dto.ResponsesOutput{image},
				},
			}
			accumulator.Observe(terminal, nil)
			accumulator.Observe(terminal, nil)
			usage := accumulator.Finish()
			assert.Equal(t, tc.eventType == "response.failed", info.StreamStatus.ResponseFailed())
			assert.NotEmpty(t, info.StreamStatus.ResponseOutcome())

			assert.Equal(t, 20, usage.PromptTokens)
			assert.Equal(t, 5, usage.CompletionTokens)
			assert.Equal(t, 25, usage.TotalTokens)
			assert.Equal(t, 4, usage.PromptTokensDetails.CachedTokens)
			require.NotNil(t, usage.BillingUsage)
			assert.Equal(t, upstream.BillingUsage, usage.BillingUsage)
			assert.NotSame(t, upstream.BillingUsage, usage.BillingUsage)
			tools := info.ResponsesUsageInfo.BuiltInTools
			for _, name := range []string{dto.BuildInToolWebSearchPreview, dto.BuildInToolFileSearch, "responses_priced_fn"} {
				require.Contains(t, tools, name)
				assert.Equal(t, 1, tools[name].CallCount)
			}
			assert.NotContains(t, tools, "responses_unpriced_fn")
			require.Contains(t, tools, dto.BuildInToolImageGeneration)
			assert.Equal(t, tc.wantImages, tools[dto.BuildInToolImageGeneration].CallCount)
		})
	}
}

func TestResponsesUsageAccumulatorInterruptedTextFallback(t *testing.T) {
	for _, withUsage := range []bool{false, true} {
		name := "disconnect without terminal usage"
		if withUsage {
			name = "failed response preserves native billing usage"
		}
		t.Run(name, func(t *testing.T) {
			info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "gpt-4o"}}
			info.SetEstimatePromptTokens(100)
			accumulator := NewResponsesUsageAccumulator(info)
			accumulator.Observe(&dto.ResponsesStreamResponse{Type: "response.output_text.delta", Delta: "hello"}, nil)
			if withUsage {
				upstream := &dto.Usage{InputTokens: 20, InputTokensDetails: &dto.InputTokenDetails{CachedTokens: 4}}
				upstream.BillingUsage = dto.NewOpenAIResponsesBillingUsage(upstream)
				accumulator.Observe(&dto.ResponsesStreamResponse{Type: "response.failed", Response: &dto.OpenAIResponsesResponse{Usage: upstream}}, nil)
			}
			usage := accumulator.Finish()
			assert.Equal(t, 1, usage.CompletionTokens)
			if withUsage {
				assert.Equal(t, 20, usage.PromptTokens)
				assert.Equal(t, 21, usage.TotalTokens)
				require.NotNil(t, usage.BillingUsage)
				assert.Equal(t, dto.BillingUsageSourceOAIResponses, usage.BillingUsage.Source)
				assert.True(t, usage.BillingUsage.Estimated)
				canonical, ok := usage.BillingUsage.CanonicalUsage()
				require.True(t, ok)
				assert.Equal(t, 4, canonical.PromptTokensDetails.CachedTokens)
				assert.Equal(t, 1, canonical.CompletionTokens)
			} else {
				assert.Equal(t, 100, usage.PromptTokens)
				assert.Equal(t, 101, usage.TotalTokens)
			}
			accumulator.Observe(&dto.ResponsesStreamResponse{Type: "response.output_text.delta", Delta: " late output"}, nil)
			assert.Equal(t, usage, accumulator.Finish())
			assert.Equal(t, 1, usage.CompletionTokens)
		})
	}
}

func TestObserveResponsesOutcomeRecordsProtocolFacts(t *testing.T) {
	for _, tc := range []struct {
		name        string
		event       string
		wantOutcome relaycommon.ResponseOutcome
		wantCode    string
		wantType    string
		wantIncompl string
	}{
		{"flat sse error", `{"type":"error","code":"context_length_exceeded","message":"too long"}`, relaycommon.ResponseOutcomeFailed, "context_length_exceeded", "", ""},
		{"done with failed status", `{"type":"response.done","response":{"status":"failed","error":{"code":"invalid_api_key","type":"invalid_request_error","message":"bad key"}}}`, relaycommon.ResponseOutcomeFailed, "invalid_api_key", "invalid_request_error", ""},
		{"incomplete keeps reason", `{"type":"response.incomplete","response":{"status":"incomplete","incomplete_details":{"reason":"max_output_tokens"}}}`, relaycommon.ResponseOutcomeIncomplete, "", "", "max_output_tokens"},
		{"in progress is not terminal", `{"type":"response.created","response":{"status":"in_progress"}}`, relaycommon.ResponseOutcomeUnknown, "", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var event dto.ResponsesStreamResponse
			require.NoError(t, common.UnmarshalJsonStr(tc.event, &event))
			info := &relaycommon.RelayInfo{StreamStatus: relaycommon.NewStreamStatus()}
			ObserveResponsesOutcome(info, &event)
			outcome := info.StreamStatus.OutcomeSnapshot()
			assert.Equal(t, tc.wantOutcome, outcome.Response)
			assert.Equal(t, tc.wantCode, outcome.ErrorCode)
			assert.Equal(t, tc.wantType, outcome.ErrorType)
			assert.Equal(t, tc.wantIncompl, outcome.IncompleteReason)
		})
	}
}

func TestResponsesUsageAccumulatorDisconnectBillsCompletedImage(t *testing.T) {
	info := &relaycommon.RelayInfo{OriginModelName: "gpt-5.1", StreamStatus: relaycommon.NewStreamStatus()}
	accumulator := NewResponsesUsageAccumulator(info)
	accumulator.Observe(&dto.ResponsesStreamResponse{
		Type: dto.ResponsesOutputTypeItemDone,
		Item: &dto.ResponsesOutput{ID: "complete-image", Type: dto.ResponsesOutputTypeImageGenerationCall, Status: "completed", Result: "final-image-data"},
	}, nil)
	accumulator.Observe(&dto.ResponsesStreamResponse{
		Type: dto.ResponsesOutputTypeItemDone,
		Item: &dto.ResponsesOutput{ID: "partial-image", Type: dto.ResponsesOutputTypeImageGenerationCall, Status: "partial", Result: "partial-image-data"},
	}, nil)
	usage := accumulator.Finish()
	assert.Zero(t, usage.TotalTokens)
	require.Contains(t, info.ResponsesUsageInfo.BuiltInTools, dto.BuildInToolImageGeneration)
	assert.Equal(t, 1, info.ResponsesUsageInfo.BuiltInTools[dto.BuildInToolImageGeneration].CallCount)
	accumulator.Finish()
	assert.Equal(t, 1, info.ResponsesUsageInfo.BuiltInTools[dto.BuildInToolImageGeneration].CallCount)
}

func TestApplyResponsesUsageCopiesTokenDetails(t *testing.T) {
	dst := &dto.Usage{}
	src := &dto.Usage{
		InputTokens:  11,
		OutputTokens: 7,
		TotalTokens:  18,
		InputTokensDetails: &dto.InputTokenDetails{
			CachedTokens:         3,
			CachedCreationTokens: 2,
			TextTokens:           6,
			AudioTokens:          4,
			ImageTokens:          5,
		},
		OutputTokensDetails: &dto.OutputTokenDetails{
			TextTokens:      1,
			AudioTokens:     2,
			ImageTokens:     3,
			ReasoningTokens: 4,
		},
		PromptCacheHitTokens: 3,
		UsageSemantic:        "openai",
		UsageSource:          "upstream",
	}

	ApplyResponsesUsage(dst, src)

	assert.Equal(t, 11, dst.PromptTokens)
	assert.Equal(t, 7, dst.CompletionTokens)
	assert.Equal(t, 18, dst.TotalTokens)
	require.NotNil(t, dst.InputTokensDetails)
	assert.Equal(t, *src.InputTokensDetails, dst.PromptTokensDetails)
	assert.Equal(t, src.InputTokensDetails, dst.InputTokensDetails)
	assert.NotSame(t, src.InputTokensDetails, dst.InputTokensDetails)
	assert.Equal(t, *src.OutputTokensDetails, dst.CompletionTokenDetails)
	require.NotNil(t, dst.OutputTokensDetails)
	assert.Equal(t, *src.OutputTokensDetails, *dst.OutputTokensDetails)
	assert.NotSame(t, src.OutputTokensDetails, dst.OutputTokensDetails)
	assert.Equal(t, 3, dst.PromptCacheHitTokens)
	assert.Equal(t, "openai", dst.UsageSemantic)
	assert.Equal(t, "upstream", dst.UsageSource)
}

func TestApplyResponsesUsageFallsBackToCompletionTokenDetails(t *testing.T) {
	dst := &dto.Usage{}
	src := &dto.Usage{
		CompletionTokenDetails: dto.OutputTokenDetails{
			ReasoningTokens: 9,
		},
	}

	ApplyResponsesUsage(dst, src)

	assert.Equal(t, 9, dst.CompletionTokenDetails.ReasoningTokens)
	require.NotNil(t, dst.OutputTokensDetails)
	assert.Equal(t, 9, dst.OutputTokensDetails.ReasoningTokens)
}

func TestApplyResponsesUsagePreservesBillingSnapshotAcrossPartialUpdates(t *testing.T) {
	dst := &dto.Usage{}
	src := &dto.Usage{
		InputTokens:  20,
		OutputTokens: 10,
		TotalTokens:  30,
		InputTokensDetails: &dto.InputTokenDetails{
			CachedTokens: 3,
			AudioTokens:  2,
		},
		CompletionTokenDetails: dto.OutputTokenDetails{AudioTokens: 4},
		UsageSemantic:          "openai",
		UsageSource:            "upstream",
	}
	src.BillingUsage = dto.NewOpenAIResponsesBillingUsage(src)
	ApplyResponsesUsage(dst, src)
	ApplyResponsesUsage(dst, &dto.Usage{
		OutputTokens:        12,
		InputTokensDetails:  &dto.InputTokenDetails{},
		OutputTokensDetails: &dto.OutputTokenDetails{ReasoningTokens: 5},
	})

	assert.Equal(t, 20, dst.PromptTokens)
	assert.Equal(t, 12, dst.CompletionTokens)
	assert.Equal(t, 32, dst.TotalTokens)
	assert.Equal(t, 3, dst.PromptTokensDetails.CachedTokens)
	assert.Equal(t, 2, dst.PromptTokensDetails.AudioTokens)
	assert.Equal(t, 4, dst.CompletionTokenDetails.AudioTokens)
	assert.Equal(t, 5, dst.CompletionTokenDetails.ReasoningTokens)
	require.NotNil(t, dst.OutputTokensDetails)
	assert.Equal(t, dst.CompletionTokenDetails, *dst.OutputTokensDetails)
	assert.Equal(t, "openai", dst.UsageSemantic)
	assert.Equal(t, "upstream", dst.UsageSource)
	require.NotNil(t, dst.BillingUsage)
	assert.Equal(t, src.BillingUsage, dst.BillingUsage)
	assert.NotSame(t, src.BillingUsage, dst.BillingUsage)
}

func TestResponsesUsageAccumulatorMissingUsageEstimation(t *testing.T) {
	const model = "gpt-4o"
	const summary = "Inspect the repository before editing."
	const arguments = `{"command":["bash","-lc","ls"]}`
	inProgress := &dto.OpenAIResponsesResponse{Status: []byte(`"in_progress"`)}
	for _, tc := range []struct {
		name           string
		events         []dto.ResponsesStreamResponse
		wantPrompt     int
		wantCompletion int
	}{
		{
			name: "tool call stream cut before terminal usage",
			events: []dto.ResponsesStreamResponse{
				{Type: "response.created", Response: inProgress},
				{Type: "response.reasoning_summary_text.delta", Delta: summary},
				{Type: "response.function_call_arguments.delta", Delta: arguments},
				{Type: dto.ResponsesOutputTypeItemDone, Item: &dto.ResponsesOutput{Type: dto.BuildInCallFunctionCall, Name: "shell"}},
			},
			wantPrompt:     100,
			wantCompletion: tokenkit.Count(model, summary+arguments),
		},
		{
			name: "created only then disconnect bills the prompt",
			events: []dto.ResponsesStreamResponse{
				{Type: "response.created", Response: inProgress},
			},
			wantPrompt: 100,
		},
		{
			name: "incomplete without usage bills the prompt",
			events: []dto.ResponsesStreamResponse{
				{Type: "response.created", Response: inProgress},
				{Type: "response.incomplete", Response: &dto.OpenAIResponsesResponse{Status: []byte(`"incomplete"`)}},
			},
			wantPrompt: 100,
		},
		{
			name: "completed without usage estimates from terminal output",
			events: []dto.ResponsesStreamResponse{
				{Type: "response.completed", Response: &dto.OpenAIResponsesResponse{
					Status: []byte(`"completed"`),
					Output: []dto.ResponsesOutput{{
						Type:    "message",
						Role:    "assistant",
						Content: []dto.ResponsesOutputContent{{Type: "output_text", Text: "final answer"}},
					}},
				}},
			},
			wantPrompt:     100,
			wantCompletion: tokenkit.Count(model, "final answer"),
		},
		{
			name: "explicit failure without usage bills nothing",
			events: []dto.ResponsesStreamResponse{
				{Type: "response.created", Response: inProgress},
				{Type: "response.failed", Response: &dto.OpenAIResponsesResponse{Status: []byte(`"failed"`)}},
			},
		},
		{
			name: "flat error event bills nothing",
			events: []dto.ResponsesStreamResponse{
				{Type: "response.created", Response: inProgress},
				{Type: "error", Code: "server_error"},
			},
		},
		{
			name: "no upstream events bills nothing",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			info := &relaycommon.RelayInfo{
				ChannelMeta:  &relaycommon.ChannelMeta{UpstreamModelName: model},
				StreamStatus: relaycommon.NewStreamStatus(),
			}
			info.SetEstimatePromptTokens(100)
			accumulator := NewResponsesUsageAccumulator(info)
			for i := range tc.events {
				accumulator.Observe(&tc.events[i], nil)
			}
			usage := accumulator.Finish()
			assert.Equal(t, tc.wantPrompt, usage.PromptTokens)
			assert.Equal(t, tc.wantCompletion, usage.CompletionTokens)
			assert.Equal(t, tc.wantPrompt+tc.wantCompletion, usage.TotalTokens)
		})
	}
}

func TestPromptPrefixCountingPreservesExactUsage(t *testing.T) {
	history := strings.Repeat(" abc", 20000)
	for _, model := range []string{"gpt-4o", "gpt-4", "claude-3"} {
		t.Run(model, func(t *testing.T) {
			var cache promptPrefixCache
			info := &relaycommon.RelayInfo{UserId: 7, TokenId: 11}
			var counted []int
			count := func(model, text string) int { counted = append(counted, len(text)); return tokenkit.Count(model, text) }
			for _, tc := range []struct {
				name, text string
				reuse      bool
			}{
				{"first", history + "\nassistant\nhello", false},
				{"append", history + "\nassistant\nhello\nuser\nnext", true},
				{"edit inside prefix", history[:50000] + "X" + history[50001:] + "\nassistant\nhello\nuser\nnext", false},
				{"punctuation and CRLF", history + "!\r\n\n/next", false},
				{"unicode", history + "\n中文🙂\n\t hello", false},
			} {
				counted = nil
				got := cache.count(info, model, tc.text, count)
				assert.Equal(t, tokenkit.Count(model, tc.text), got, tc.name)
				if tc.reuse && tokenkit.ModelFamily(model) == tokenkit.FamilyOpenAI {
					require.NotEmpty(t, counted)
					for _, n := range counted {
						assert.Less(t, n, len(history), "append must not tokenize the shared history again")
					}
				}
			}
		})
	}
}

func TestPromptPrefixIsolation(t *testing.T) {
	history := strings.Repeat(" abc", 5000) + "\n"
	text := history + "assistant\nanswer"
	for _, tc := range []struct {
		name         string
		user, token  int
		model, input string
	}{
		{"user", 8, 11, "gpt-4o", text},
		{"token", 7, 12, "gpt-4o", text},
		{"encoding", 7, 11, "gpt-4", text},
		{"changed boundary", 7, 11, "gpt-4o", history + "assistant\n/answer\nnext"},
		{"changed middle", 7, 11, "gpt-4o", history[:12000] + "中文" + history[12000:] + "assistant\nanswer"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var cache promptPrefixCache
			cache.count(&relaycommon.RelayInfo{UserId: 7, TokenId: 11}, "gpt-4o", text, tokenkit.Count)
			counted := 0
			got := cache.count(&relaycommon.RelayInfo{UserId: tc.user, TokenId: tc.token}, tc.model, tc.input, func(model, part string) int {
				counted += len(part)
				return tokenkit.Count(model, part)
			})
			assert.Equal(t, len(tc.input), counted)
			assert.Equal(t, tokenkit.Count(tc.model, tc.input), got)
		})
	}
	var cache promptPrefixCache
	var wg sync.WaitGroup
	for i, suffix := range []string{"assistant\nhello", "assistant\nworld", "user\n你好", "user\nmore\nwords"} {
		wg.Go(func() {
			info := &relaycommon.RelayInfo{UserId: 7, TokenId: 11 + i%2}
			input := history + suffix
			assert.Equal(t, tokenkit.Count("gpt-4o", input), cache.count(info, "gpt-4o", input, tokenkit.Count))
		})
	}
	wg.Wait()
}

func TestPromptPrefixInterleavedConversations(t *testing.T) {
	var cache promptPrefixCache
	history := strings.Repeat(" shared", 3000) + "\nassistant\n"
	for turn, suffix := range []string{"reply", "reply\nuser\nnext"} {
		for _, owner := range []struct {
			user, token int
			model       string
		}{{7, 11, "gpt-4o"}, {8, 11, "gpt-4o"}, {7, 12, "gpt-4o"}, {7, 11, "gpt-4"}} {
			info := &relaycommon.RelayInfo{UserId: owner.user, TokenId: owner.token}
			text := history + suffix
			counted := 0
			got := cache.count(info, owner.model, text, func(model, part string) int {
				counted += len(part)
				return tokenkit.Count(model, part)
			})
			assert.Equal(t, tokenkit.Count(owner.model, text), got)
			if turn == 1 {
				assert.Equal(t, len(suffix), counted, "shared system prompts must not displace other users or encodings")
			}
		}
	}
}
