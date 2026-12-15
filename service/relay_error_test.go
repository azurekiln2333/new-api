package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	kitdto "github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/system_setting"

	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestShouldRetryRelayErrorHonorsChannelPinOnChannelError(t *testing.T) {
	err := types.NewError(errors.New("channel failed"), types.ErrorCodeChannelNoAvailableKey)
	for _, test := range []struct {
		name      string
		pin       *dto.ChannelPin
		wantRetry bool
	}{
		{name: "unrestricted channel error", wantRetry: true},
		{
			name: "single attempt pin suppresses channel error retry",
			pin: &dto.ChannelPin{
				ChannelId: 1, Source: dto.PinSourceToken, Rank: dto.PinRankToken, RetryMode: dto.PinRetrySingleAttempt,
			},
			wantRetry: false,
		},
		{
			name: "origin task pin permits retry on the same channel",
			pin: &dto.ChannelPin{
				ChannelId: 1, Source: dto.PinSourceOriginTask, Rank: dto.PinRankOriginTask, RetryMode: dto.PinRetrySameChannel,
			},
			wantRetry: true,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			if test.pin != nil {
				GetChannelConstraints(c).AddPin(*test.pin)
			}
			assert.Equal(t, test.wantRetry, ShouldRetryRelayError(c, err, 1))
		})
	}
}

func TestProcessChannelErrorMasksDisableReasonAndNotification(t *testing.T) {
	previousDB, previousType := model.DB, common.MainDatabaseType()
	previousCache, previousRedis := common.MemoryCacheEnabled, common.RedisEnabled
	previousAutoDisable, previousErrorLog := common.AutomaticDisableChannelEnabled, constant.ErrorLogEnabled
	previousNotifyLimit := constant.NotifyLimitCount
	previousClient, previousWorker := httpClient, system_setting.WorkerUrl
	fetch := system_setting.GetFetchSetting()
	previousFetch := *fetch
	t.Cleanup(func() {
		model.DB = previousDB
		common.SetMainDatabaseType(previousType)
		common.MemoryCacheEnabled, common.RedisEnabled = previousCache, previousRedis
		common.AutomaticDisableChannelEnabled, constant.ErrorLogEnabled = previousAutoDisable, previousErrorLog
		constant.NotifyLimitCount = previousNotifyLimit
		httpClient, system_setting.WorkerUrl = previousClient, previousWorker
		*fetch = previousFetch
	})
	database, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := database.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() { require.NoError(t, sqlDB.Close()) })
	require.NoError(t, database.AutoMigrate(&model.Option{}, &model.ChannelKeyEntry{}, &model.Channel{}, &model.Ability{}, &model.User{}))
	model.DB = database
	common.SetMainDatabaseType(common.DatabaseTypeSQLite)
	common.MemoryCacheEnabled, common.RedisEnabled = false, false
	common.AutomaticDisableChannelEnabled, constant.ErrorLogEnabled = true, false
	constant.NotifyLimitCount = 10
	channel := &model.Channel{Name: "relay-review", Key: "fixture-key", Type: 1, Status: common.ChannelStatusEnabled, Group: "default", Models: "test-model"}
	require.NoError(t, channel.Insert())
	notifications := make(chan []byte, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		notifications <- body
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(server.Close)
	httpClient, system_setting.WorkerUrl = server.Client(), ""
	fetch.EnableSSRFProtection = false
	settings, err := common.Marshal(kitdto.UserSetting{NotifyType: kitdto.NotifyTypeWebhook, WebhookUrl: server.URL})
	require.NoError(t, err)
	root := &model.User{Username: "notification-test-root", Role: common.RoleRootUser, Status: common.UserStatusEnabled, Setting: string(settings)}
	require.NoError(t, database.Create(root).Error)
	notifyKey := fmt.Sprintf("%d:%s:%s", root.Id, formatNotifyType(channel.Id, common.ChannelStatusAutoDisabled), time.Now().Format("2006010215"))
	notifyLimitStore.Delete(notifyKey)
	t.Cleanup(func() { notifyLimitStore.Delete(notifyKey) })
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, "https://private.example.com")
	apiErr := types.NewErrorWithStatusCode(errors.New("upstream https://private.example.com/path?token=review-token api_key:review-secret"), types.ErrorCodeChannelNoAvailableKey, http.StatusUnauthorized)
	ProcessChannelError(c, types.ChannelError{ChannelId: channel.Id, ChannelName: channel.Name, AutoBan: true}, apiErr, nil)
	var notification WebhookPayload
	select {
	case payload := <-notifications:
		require.NoError(t, common.Unmarshal(payload, &notification))
	case <-time.After(5 * time.Second):
		t.Fatal("automatic channel-disable notification was not delivered")
	}
	loaded, err := model.GetChannelById(channel.Id, true)
	require.NoError(t, err)
	assert.Equal(t, common.ChannelStatusAutoDisabled, loaded.Status)
	wantReason := "status_code=401, upstream https://***.com/***?token=*** api_key:***"
	assert.Equal(t, wantReason, loaded.GetOtherInfo()["status_reason"])
	assert.Contains(t, notification.Content, wantReason)
	assert.NotContains(t, notification.Content, "review-token")
	assert.NotContains(t, notification.Content, "review-secret")
	assert.Equal(t, http.StatusUnauthorized, apiErr.StatusCode)
}

// Only addresses the admin configured are masked: a channel on the base URL
// new-api presets reaches a public official endpoint, and so do adaptors that
// build official endpoints themselves.
func TestUpstreamAddressesMaskOnlyConfiguredAddresses(t *testing.T) {
	for _, tc := range []struct {
		name        string
		channelType int
		baseURL     string
		origin      string
		proxyEnv    string
		message     string
		want        string
	}{
		{
			name:        "preset base URL stays readable",
			channelType: constant.ChannelTypeAnthropic,
			baseURL:     "https://api.anthropic.com",
			origin:      "https://api.anthropic.com",
			message:     "request to https://api.anthropic.com/v1/messages failed, see https://platform.claude.com/docs/en/build-with-claude/task-budgets",
			want:        "request to https://api.anthropic.com/v1/messages failed, see https://platform.claude.com/docs/en/build-with-claude/task-budgets",
		},
		{
			name:        "official endpoint built by the adaptor stays readable",
			channelType: constant.ChannelTypeVertexAi,
			origin:      "https://us-central1-aiplatform.googleapis.com",
			message:     "request to https://us-central1-aiplatform.googleapis.com/v1/projects failed",
			want:        "request to https://us-central1-aiplatform.googleapis.com/v1/projects failed",
		},
		{
			name:        "configured base URL is masked",
			channelType: constant.ChannelTypeOpenAI,
			baseURL:     "https://relay.private.example",
			origin:      "https://relay.private.example",
			message:     "request to https://relay.private.example/v1/chat/completions failed",
			want:        "request to https://***.example/***/***/*** failed",
		},
		{
			name:        "absolute Advanced Custom route is masked",
			channelType: constant.ChannelTypeAdvancedCustom,
			origin:      "https://route.private.example",
			message:     "dial tcp: lookup route.private.example: no such host",
			want:        "dial tcp: lookup ***.***.example: no such host",
		},
		{
			name:        "environment proxy is masked on a preset channel",
			channelType: constant.ChannelTypeAnthropic,
			baseURL:     "https://api.anthropic.com",
			proxyEnv:    "http://egress.private.invalid:8080",
			message:     "proxyconnect tcp: dial tcp: lookup egress.private.invalid: no such host",
			want:        "proxyconnect tcp: dial tcp: lookup ***.***.invalid: no such host",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("HTTPS_PROXY", tc.proxyEnv)
			t.Setenv("HTTP_PROXY", "")
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			common.SetContextKey(c, constant.ContextKeyChannelType, tc.channelType)
			common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, tc.baseURL)
			common.SetContextKey(c, constant.ContextKeyUpstreamRequestOrigin, tc.origin)
			apiErr := types.NewErrorWithStatusCode(errors.New(tc.message), types.ErrorCodeBadResponseStatusCode, http.StatusBadGateway)

			assert.Equal(t, tc.want, apiErr.ToOpenAIError(common.UpstreamAddresses(c)...).Message)
		})
	}
}

func TestDecideRelayRetryReasons(t *testing.T) {
	upstream := func(status int) *types.NewAPIError {
		return types.NewOpenAIError(errors.New("upstream"), types.ErrorCodeBadResponseStatusCode, status)
	}
	for _, tc := range []struct {
		name    string
		err     *types.NewAPIError
		retries int
		setup   func(*gin.Context)
		want    PolicyDecision
	}{
		{name: "retry status matched", err: upstream(http.StatusTooManyRequests), retries: 1, want: PolicyDecision{Action: "retry", Reason: "retry_status_matched", Source: "global"}},
		{name: "status outside retry rules", err: upstream(http.StatusBadRequest), retries: 1, want: PolicyDecision{Action: "stop", Reason: "status_not_retryable", Source: "global"}},
		{name: "attempt budget exhausted", err: upstream(http.StatusTooManyRequests), retries: 0, want: PolicyDecision{Action: "stop", Reason: "attempt_budget_exhausted", Source: "global"}},
		{name: "upstream concurrency rejection", err: types.WithOpenAIError(types.OpenAIError{Code: "concurrency_limit_exceeded", Message: "busy"}, http.StatusTooManyRequests), retries: 1, want: PolicyDecision{Action: "retry", Reason: "upstream_concurrency", Source: "upstream"}},
		{name: "known message concurrency rejection", err: types.WithOpenAIError(types.OpenAIError{Message: "stream disconnected before completion: concurrency limit exceeded for user"}, http.StatusBadGateway), retries: 1, want: PolicyDecision{Action: "retry", Reason: "upstream_concurrency", Source: "upstream"}},
		{name: "upstream rate limit rejection", err: types.WithOpenAIError(types.OpenAIError{Code: "rate_limit_exceeded", Message: "slow down"}, http.StatusTooManyRequests), retries: 1, want: PolicyDecision{Action: "retry", Reason: "upstream_rate_limit", Source: "upstream"}},
		{name: "upstream quota rejection follows the configured 402 rule", err: types.WithOpenAIError(types.OpenAIError{Code: "insufficient_quota", Message: "no credit"}, http.StatusPaymentRequired), retries: 1, want: PolicyDecision{Action: "retry", Reason: "upstream_quota_exhausted", Source: "upstream"}},
		{name: "generic 429 keeps the generic reason", err: upstream(http.StatusTooManyRequests), retries: 1, want: PolicyDecision{Action: "retry", Reason: "retry_status_matched", Source: "global"}}, {name: "upstream gateway timeout", err: upstream(http.StatusGatewayTimeout), retries: 1, want: PolicyDecision{Action: "retry", Reason: "retry_status_matched", Source: "global"}},
		{name: "typed first byte timeout ignores mapped status", err: types.NewErrorWithStatusCode(&upstreamFirstByteTimeoutError{}, types.ErrorCodeUpstreamFirstByteTimeout, http.StatusBadRequest), retries: 1, want: PolicyDecision{Action: "retry", Reason: "upstream_first_byte_timeout", Source: "system"}},
		{name: "typed timeout still respects budget", err: types.NewErrorWithStatusCode(&upstreamFirstByteTimeoutError{}, types.ErrorCodeUpstreamFirstByteTimeout, http.StatusGatewayTimeout), retries: 0, want: PolicyDecision{Action: "stop", Reason: "attempt_budget_exhausted", Source: "global"}},
		{name: "cancelled client never retries", err: upstream(http.StatusBadGateway), retries: 1, setup: func(c *gin.Context) {
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			c.Request = httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/responses", nil)
		}, want: PolicyDecision{Action: "stop", Reason: "client_cancelled", Source: "system"}},
		{name: "success status never retries", err: upstream(http.StatusOK), retries: 1, want: PolicyDecision{Action: "stop", Reason: "system_retry_exclusion", Source: "system"}},
		{name: "skip retry error", err: types.NewErrorWithStatusCode(errors.New("local"), types.ErrorCodeInvalidRequest, http.StatusBadRequest, types.ErrOptionWithSkipRetry()), retries: 1, want: PolicyDecision{Action: "stop", Reason: "non_retryable_error", Source: "system"}},
		{name: "channel error retries without budget", err: types.NewError(errors.New("no key"), types.ErrorCodeChannelNoAvailableKey), retries: 0, want: PolicyDecision{Action: "retry", Reason: "channel_error", Source: "system"}},
		{name: "single attempt pin", err: upstream(http.StatusTooManyRequests), retries: 1, setup: func(c *gin.Context) {
			GetChannelConstraints(c).AddPin(dto.ChannelPin{ChannelId: 1, Source: dto.PinSourceToken, Rank: dto.PinRankToken, RetryMode: dto.PinRetrySingleAttempt})
		}, want: PolicyDecision{Action: "stop", Reason: "pinned_channel", Source: "channel_constraint"}},
		{name: "strict session", err: upstream(http.StatusTooManyRequests), retries: 1, setup: func(c *gin.Context) {
			c.Set(ginKeyChannelAffinitySkipRetry, true)
			RequestPolicy(c).SessionModeSource = "global"
		}, want: PolicyDecision{Action: "stop", Reason: "strict_session", Source: "global"}},
		{name: "nil error", retries: 1, want: PolicyDecision{Action: "stop", Reason: "request_completed", Source: "system"}},
		{name: "response already started", err: upstream(http.StatusBadGateway), retries: 1, setup: func(c *gin.Context) {
			_, err := c.Writer.WriteString("data: started\n\n")
			require.NoError(t, err)
		}, want: PolicyDecision{Action: "stop", Reason: "response_started", Source: "system"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			if tc.setup != nil {
				tc.setup(c)
			}
			decision := DecideRelayRetry(c, tc.err, tc.retries)
			assert.Equal(t, tc.want, decision)
			assert.Equal(t, tc.want.Action == "retry", ShouldRetryRelayError(c, tc.err, tc.retries))
		})
	}
}

func TestRelayLogPoolAccountUsesActualAttempt(t *testing.T) {
	database := accountPoolFixture(t)
	require.NoError(t, database.AutoMigrate(&model.Log{}))
	require.NoError(t, model.MigrateRequestErrorMonitor(database))
	previousConsume, previousExport, previousErrors := common.LogConsumeEnabled, common.DataExportEnabled, constant.ErrorLogEnabled
	common.LogConsumeEnabled, common.DataExportEnabled, constant.ErrorLogEnabled = true, false, true
	t.Cleanup(func() {
		common.LogConsumeEnabled, common.DataExportEnabled, constant.ErrorLogEnabled = previousConsume, previousExport, previousErrors
	})
	user := &model.User{Username: "synthetic-pool-log-owner", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	require.NoError(t, database.Create(user).Error)
	accounts := make([]*model.Account, 0, 2)
	for _, name := range []string{"Pool Alpha synthetic-log-access-A", "Pool Beta"} {
		account, err := model.CreateAccount(t.Context(), model.AccountInput{
			Name: &name, Platform: common.GetPointer("anthropic"), Type: common.GetPointer("oauth"),
			Credentials: map[string]common.RawMessage{"access_token": common.RawMessage(`"synthetic-log-access-A"`), "refresh_token": common.RawMessage(`"synthetic-log-refresh"`)},
		})
		require.NoError(t, err)
		accounts = append(accounts, account)
	}
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
	c.Set("id", user.Id)
	c.Set("username", user.Username)
	c.Set("token_id", 72)
	c.Set("token_name", "synthetic-api-token-name")
	c.Set("original_model", "claude-opus-4-8")
	c.Set("group", "default")
	c.Set(common.RequestIdKey, "synthetic-pool-log-request")
	c.Set("pool_account", "untrusted-client-account-must-not-be-used")
	common.SetContextKey(c, constant.ContextKeyChannelId, 68)
	common.SetContextKey(c, constant.ContextKeyChannelType, constant.ChannelTypeAnthropic)
	common.SetContextKey(c, constant.ContextKeyChannelAllocation, model.ChannelAllocation{ChannelID: 68, EntryID: 901, Revision: 7})
	c.Set("channel_key_entry_id", int64(901))
	c.Set("channel_key_entry_revision", int64(7))
	info := &relaycommon.RelayInfo{RequestId: "synthetic-pool-log-request", OriginModelName: "claude-opus-4-8", UserId: user.Id}
	info.InitChannelMeta(c)
	unselected := model.NewLogOther()
	AppendRelayLogAdminInfo(c, info, unselected)
	assert.NotContains(t, unselected.Snapshot()["admin_info"], "pool_account", "a binding or client context alone does not prove dispatch")
	require.NoError(t, RecordAccountPoolAttempt(c, info, accounts[0]))
	failure := types.InitOpenAIError(types.ErrorCodeBadResponseStatusCode, http.StatusTooManyRequests)
	DeferRelayErrorLog(c, 68, failure, info)
	first := TakeDeferredRelayErrorLog(c)
	require.NotNil(t, first)
	// Same channel, same credential bytes and a new selected allocation/account:
	// a delayed error must retain A while the successful attempt records B.
	info.RetryIndex++
	common.SetContextKey(c, constant.ContextKeyChannelAllocation, model.ChannelAllocation{ChannelID: 68, EntryID: 903, Revision: 9})
	c.Set("channel_key_entry_id", int64(903))
	c.Set("channel_key_entry_revision", int64(9))
	info.InitChannelMeta(c)
	require.NoError(t, RecordAccountPoolAttempt(c, info, accounts[1]))
	_, err := model.UpdateAccount(t.Context(), accounts[0].Id, model.AccountInput{Name: common.GetPointer("renamed after dispatch")})
	require.NoError(t, err)
	_, err = model.DeleteAccounts(t.Context(), []int{accounts[1].Id})
	require.NoError(t, err)
	first.Write(nil)
	other := GenerateTextOtherInfo(c, info, 1, 1, 2, 7, 0.1, 0, 1)
	model.RecordConsumeLog(c, user.Id, model.RecordConsumeLogParams{ChannelId: 68, TokenId: 72, ModelName: "claude-opus-4-8", PromptTokens: 2, CompletionTokens: 3, Quota: 11, Other: other})
	var stored []model.Log
	require.NoError(t, database.Where("request_id = ?", info.RequestId).Order("type DESC").Find(&stored).Error)
	require.Len(t, stored, 2)
	for _, entry := range stored {
		var metadata map[string]any
		require.NoError(t, common.UnmarshalJsonStr(entry.Other, &metadata))
		admin, ok := metadata["admin_info"].(map[string]any)
		require.True(t, ok)
		account, ok := admin["pool_account"].(map[string]any)
		require.True(t, ok, "both successful and failed logs retain the dispatched account")
		if entry.Type == model.LogTypeError {
			assert.Equal(t, map[string]any{"id": fmt.Sprint(accounts[0].Id), "name": "Pool Alpha [redacted]"}, account)
			assert.Equal(t, "901", admin["key_entry_id"])
		} else {
			assert.Equal(t, map[string]any{"id": fmt.Sprint(accounts[1].Id), "name": "Pool Beta"}, account)
			assert.Equal(t, "903", admin["key_entry_id"])
			assert.Equal(t, 11, entry.Quota)
			assert.Equal(t, 2, entry.PromptTokens)
			assert.Equal(t, 3, entry.CompletionTokens)
		}
		assert.NotContains(t, metadata, "pool_account")
		for _, secret := range []string{"synthetic-log-access-A", "synthetic-log-refresh", "renamed after dispatch", "untrusted-client-account"} {
			assert.NotContains(t, entry.Other, secret)
		}
	}
	self, _, err := model.GetUserLogs(user.Id, model.LogFilter{RequestId: info.RequestId}, 0, 10)
	require.NoError(t, err)
	token, err := model.GetLogByTokenId(72)
	require.NoError(t, err)
	for _, logs := range [][]*model.Log{self, token} {
		require.Len(t, logs, 2)
		encoded, err := common.Marshal(logs)
		require.NoError(t, err)
		assert.NotContains(t, string(encoded), "pool_account")
		assert.NotContains(t, string(encoded), "Pool Alpha")
		assert.NotContains(t, string(encoded), "Pool Beta")
	}
	require.NoError(t, model.StreamUserLogs(t.Context(), user.Id, model.LogFilter{RequestId: info.RequestId}, func(entry *model.Log) error {
		assert.NotContains(t, entry.Other, "pool_account", "ordinary exports have the same server-side privacy boundary")
		return nil
	}))
}

func TestRelayLogPoolAccountRejectsStaleAttribution(t *testing.T) {
	accountPoolFixture(t)
	account := accountPoolTestAccount(t, "openai", time.Now().Add(2*time.Hour))
	for _, mismatch := range []string{"retry", "channel", "allocation", "allocation revision", "new attempt", "failed selection"} {
		t.Run(mismatch, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
			common.SetContextKey(c, constant.ContextKeyChannelId, 69)
			common.SetContextKey(c, constant.ContextKeyChannelType, constant.ChannelTypeCodex)
			common.SetContextKey(c, constant.ContextKeyChannelAllocation, model.ChannelAllocation{ChannelID: 69, EntryID: 905, Revision: 11})
			c.Set("channel_key_entry_id", int64(905))
			c.Set("channel_key_entry_revision", int64(11))
			info := &relaycommon.RelayInfo{}
			info.InitChannelMeta(c)
			require.NoError(t, RecordAccountPoolAttempt(c, info, account))
			switch mismatch {
			case "retry":
				info.RetryIndex++
			case "channel":
				common.SetContextKey(c, constant.ContextKeyChannelId, 70)
			case "allocation":
				common.SetContextKey(c, constant.ContextKeyChannelAllocation, model.ChannelAllocation{ChannelID: 69, EntryID: 907, Revision: 11})
			case "allocation revision":
				common.SetContextKey(c, constant.ContextKeyChannelAllocation, model.ChannelAllocation{ChannelID: 69, EntryID: 905, Revision: 12})
			case "new attempt":
				info.InitChannelMeta(c)
			case "failed selection":
				require.Error(t, RecordAccountPoolAttempt(c, info, nil))
			}
			other := model.NewLogOther()
			AppendRelayLogAdminInfo(c, info, other)
			assert.NotContains(t, other.Snapshot()["admin_info"], "pool_account", "a stale dispatched account cannot follow a different attempt")
		})
	}
}

func TestRelayLogKeyLabelUsesSelectedAllocationSnapshot(t *testing.T) {
	previousDB, previousLogDB := model.DB, model.LOG_DB
	model.DB, model.LOG_DB = nil, nil
	t.Cleanup(func() { model.DB, model.LOG_DB = previousDB, previousLogDB })

	const selectedID int64 = 9007199254740993
	const siblingID int64 = 9007199254740995
	const credential = "r25-duplicate-credential-never-log"
	for _, tc := range []struct {
		name     string
		keyName  string
		remark   string
		multiKey bool
	}{
		{name: "named allocation", keyName: "Primary account", remark: "Independent note", multiKey: true},
		{name: "remark fallback", remark: "Fallback account", multiKey: true},
		{name: "numeric fallback", multiKey: true},
		{name: "intentional whitespace", keyName: " \t ", remark: "  note\nkept  ", multiKey: true},
		{name: "single named allocation", keyName: "Single account"},
		{name: "single remark allocation", remark: "Single note"},
		{name: "single allocation without metadata"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			channel := &model.Channel{
				Id: 68, Key: credential,
				KeyEntryIDs:       []int64{selectedID},
				KeyEntryRevisions: []int64{7},
				KeyEntryNames:     map[int64]string{selectedID: tc.keyName, siblingID: "Unselected account"},
				KeyEntryRemarks:   map[int64]string{selectedID: tc.remark, siblingID: "Unselected note"},
			}
			position := 0
			if tc.multiKey {
				channel.Key += "\n" + credential
				channel.KeyEntryIDs = []int64{siblingID, selectedID}
				channel.KeyEntryRevisions = []int64{3, 7}
				channel.ChannelInfo = model.ChannelInfo{IsMultiKey: true, MultiKeySize: 2}
				position = 1
			}
			selected, ok := channel.ChannelAllocationByPosition(position)
			require.True(t, ok)
			require.Equal(t, selectedID, selected.EntryID)
			allocations := []model.ChannelAllocation{selected}
			if tc.multiKey {
				channel.KeyEntryIDs = []int64{selectedID, siblingID}
				channel.KeyEntryRevisions = []int64{7, 3}
				reordered, ok := channel.ChannelAllocationByPosition(0)
				require.True(t, ok)
				require.Equal(t, selectedID, reordered.EntryID)
				allocations = append(allocations, reordered)
			}
			// The chosen allocation outlives a rename, reorder or deletion.
			// Both credentials are equal, so credential text cannot identify it.
			channel.KeyEntryNames[selectedID] = "Renamed after selection"
			channel.KeyEntryRemarks[selectedID] = "Changed after selection"
			delete(channel.KeyEntryNames, selectedID)
			delete(channel.KeyEntryRemarks, selectedID)
			channel.KeyEntryIDs = []int64{siblingID}
			channel.KeyEntryRevisions = []int64{3}
			channel.Key = credential

			for _, allocation := range allocations {
				c, _ := gin.CreateTestContext(httptest.NewRecorder())
				c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
				common.SetContextKey(c, constant.ContextKeyChannelAllocation, allocation)
				common.SetContextKey(c, constant.ContextKeyChannelId, channel.Id)
				common.SetContextKey(c, constant.ContextKeyChannelKey, credential)
				common.SetContextKey(c, constant.ContextKeyChannelIsMultiKey, tc.multiKey)
				common.SetContextKey(c, constant.ContextKeyChannelMultiKeyIndex, allocation.Position)
				failed := model.NewLogOther()
				AppendRelayLogAdminInfo(c, nil, failed)
				consumed := GenerateTextOtherInfo(c, &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{ChannelId: channel.Id}}, 1, 1, 1, 0, 0, 0, 1)
				for _, other := range []*model.LogOther{failed, consumed} {
					values := other.Snapshot()
					admin, ok := values["admin_info"].(map[string]any)
					require.True(t, ok)
					assert.Equal(t, "9007199254740993", admin["key_entry_id"], "stable IDs must remain exact strings beyond the JavaScript integer range")
					assert.Equal(t, tc.keyName, admin["key_name"], "the selected snapshot keeps the original Name, including whitespace and empty strings")
					assert.Equal(t, tc.remark, admin["key_remark"], "the selected snapshot keeps the original Remark independently of Name")
					if tc.multiKey {
						assert.Equal(t, true, admin["is_multi_key"])
						assert.Equal(t, allocation.Position, admin["multi_key_index"])
					} else {
						assert.NotContains(t, admin, "multi_key_index", "an unnamed single Key must not acquire a numeric indicator")
					}
					for _, key := range []string{"key_entry_id", "key_name", "key_remark"} {
						assert.NotContains(t, values, key, "Key metadata belongs only to admin_info")
					}
					stored := other.JSONString()
					for _, unwanted := range []string{credential, "Unselected account", "Unselected note", "Renamed after selection", "Changed after selection"} {
						assert.NotContains(t, stored, unwanted)
					}
				}
			}
		})
	}
}

func TestRelayLogKeyLabelKeepsLegacyIndexWithoutAllocation(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	common.SetContextKey(c, constant.ContextKeyChannelIsMultiKey, true)
	common.SetContextKey(c, constant.ContextKeyChannelMultiKeyIndex, 3)
	other := model.NewLogOther()

	AppendRelayLogAdminInfo(c, nil, other)

	admin, ok := other.Snapshot()["admin_info"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, true, admin["is_multi_key"])
	assert.Equal(t, 3, admin["multi_key_index"])
	for _, key := range []string{"key_entry_id", "key_name", "key_remark"} {
		assert.NotContains(t, admin, key, "an index alone is not evidence of an allocation identity")
	}
}

func TestRequestPolicyEventsReachLogAdminInfo(t *testing.T) {
	previousAutoDisable := common.AutomaticDisableChannelEnabled
	common.AutomaticDisableChannelEnabled = true
	t.Cleanup(func() { common.AutomaticDisableChannelEnabled = previousAutoDisable })
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	c.Set("auto_ban", true)
	c.Set("channel_id", 7)
	state := RequestPolicy(c)
	state.BeginAttempt(&model.Channel{Id: 7}, "default")
	apiErr := types.NewOpenAIError(errors.New("invalid credential"), types.ErrorCodeBadResponseStatusCode, http.StatusUnauthorized)
	RecordPolicyFailure(c, 7, apiErr, DecideRelayRetry(c, apiErr, 0))

	failed := model.NewLogOther()
	AppendRelayLogAdminInfo(c, nil, failed)
	events, ok := failed.Snapshot()["admin_info"].(map[string]any)["request_policy"].([]PolicyEvent)
	require.True(t, ok, "a failed relay exposes its decision events to administrators")
	require.Len(t, events, 3)
	assert.Equal(t, PolicyDecision{Action: "attempt", Reason: "channel_selected", Source: "routing"}, events[0].Decision)
	assert.Equal(t, "default", events[0].Group)
	assert.Equal(t, PolicyDecision{Action: "failure", Reason: "upstream_failure", Source: "upstream"}, events[1].Decision)
	assert.Equal(t, http.StatusUnauthorized, events[1].Status)
	assert.Equal(t, PolicyDecision{Action: "stop", Reason: "attempt_budget_exhausted", Source: "global"}, events[2].Decision)
	assert.Equal(t, "channel_disable_requested", events[2].Health, "the health entry follows the automatic disable rules")
	common.SetContextKey(c, constant.ContextKeyChannelIsMultiKey, true)
	RecordPolicyFailure(c, 7, apiErr, DecideRelayRetry(c, apiErr, 0))
	assert.Equal(t, "key_disable_requested", state.Events()[4].Health)

	state.BeginAttempt(&model.Channel{Id: 8}, "default")
	c.Set("channel_id", 8)
	MarkRequestPolicySuccess(c, nil)
	MarkRequestPolicySuccess(c, nil)
	succeeded := model.NewLogOther()
	AppendRelayLogAdminInfo(c, nil, succeeded)
	events, ok = succeeded.Snapshot()["admin_info"].(map[string]any)["request_policy"].([]PolicyEvent)
	require.True(t, ok, "a successful relay exposes its decision events to administrators")
	require.Len(t, events, 7, "the outcome is recorded once")
	assert.Equal(t, PolicyDecision{Action: "success", Reason: "request_completed", Source: "upstream"}, events[6].Decision)
	assert.Equal(t, 8, events[6].ChannelID)
	assert.Equal(t, 2, events[6].Attempt)
	assert.True(t, state.Successful)

	state.BeginAttempt(&model.Channel{Id: 9}, "default")
	requestContext, cancel := context.WithCancel(c.Request.Context())
	c.Request = c.Request.WithContext(requestContext)
	cancel()
	decision := DecideRelayRetry(c, apiErr, 2)
	RecordPolicyFailure(c, 9, apiErr, decision)
	ProcessChannelError(c, types.ChannelError{ChannelId: 9, AutoBan: true}, apiErr, nil)
	cancelled := state.Events()[8]
	assert.Equal(t, "local", cancelled.ErrorSource)
	assert.Equal(t, PolicyDecision{Action: "stop", Reason: "client_cancelled", Source: "system"}, cancelled.Decision)
	assert.Equal(t, "unchanged", cancelled.Health)
	assert.NotContains(t, state.FailedChannelIDs, 9)
	stream := relaycommon.NewStreamStatus()
	stream.SetEndReason(relaycommon.StreamEndReasonClientGone, context.Canceled)
	MarkRequestPolicySuccess(c, stream)
	assert.NotContains(t, state.FailedChannelIDs, 9, "an interrupted client stream must not mark the channel unhealthy")
	assert.Equal(t, "client_cancelled", state.Events()[9].Decision.Reason)

	untouched, _ := gin.CreateTestContext(httptest.NewRecorder())
	other := model.NewLogOther()
	AppendRelayLogAdminInfo(untouched, nil, other)
	assert.NotContains(t, other.Snapshot()["admin_info"], "request_policy", "requests without decisions do not carry an empty record")
}

// Automatic disabling only reacts to failures that say something about the
// channel. Errors new-api raised itself before or without an upstream answer
// never disable it, even when their text matches a disable keyword, while
// upstream credential failures and channel errors still do.
func TestShouldDisableChannelIgnoresLocalErrors(t *testing.T) {
	previousAutoDisable := common.AutomaticDisableChannelEnabled
	common.AutomaticDisableChannelEnabled = true
	t.Cleanup(func() { common.AutomaticDisableChannelEnabled = previousAutoDisable })
	upstreamKeyErr := types.WithOpenAIError(types.OpenAIError{Message: "Incorrect API key provided", Type: "invalid_request_error", Code: "invalid_api_key"}, http.StatusUnauthorized)
	for _, tc := range []struct {
		name        string
		err         *types.NewAPIError
		source      string
		wantDisable bool
		wantRetry   bool
	}{
		{name: "upstream invalid key", err: upstreamKeyErr, source: "upstream", wantDisable: true, wantRetry: true},
		{name: "upstream keyword in a 403 response", err: types.NewOpenAIError(errors.New("Permission denied"), types.ErrorCodeBadResponseStatusCode, http.StatusForbidden), source: "upstream", wantDisable: true, wantRetry: true},
		{name: "upstream keyword in an adaptor-parsed body", err: types.NewError(errors.New("Your credit balance is too low"), types.ErrorCodeBadResponseBody), source: "upstream", wantDisable: true, wantRetry: false},
		{name: "channel key error", err: types.NewError(errors.New("invalid auth"), types.ErrorCodeChannelInvalidKey), source: "channel", wantDisable: true, wantRetry: true},
		{name: "channel model mapping error", err: types.NewError(errors.New("bad mapping"), types.ErrorCodeChannelModelMappedError, types.ErrOptionWithSkipRetry()), source: "channel", wantDisable: true, wantRetry: true},
		{name: "local 401 from request conversion", err: types.NewErrorWithStatusCode(errors.New("bad image"), types.ErrorCodeConvertRequestFailed, http.StatusUnauthorized), source: "local", wantDisable: false, wantRetry: true},
		{name: "local error carrying a disable keyword from client input", err: types.NewError(errors.New("fetch https://x.invalid/Permission denied failed"), types.ErrorCodeConvertRequestFailed), source: "local", wantDisable: false, wantRetry: true},
		{name: "override condition type mismatch", err: types.NewErrorWithStatusCode(errors.New("comparison failed for path temperature"), types.ErrorCodeInvalidRequest, http.StatusBadRequest, types.ErrOptionWithSkipRetry()), source: "local", wantDisable: false, wantRetry: false},
		{name: "local wrapper around an upstream key error", err: types.NewErrorWithStatusCode(upstreamKeyErr, types.ErrorCodeInvalidRequest, http.StatusUnauthorized), source: "upstream", wantDisable: true, wantRetry: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			assert.Equal(t, tc.source, RelayErrorSource(tc.err))
			assert.Equal(t, tc.wantDisable, ShouldDisableChannel(tc.err))
			assert.Equal(t, tc.wantRetry, DecideRelayRetry(c, tc.err, 1).Action == "retry")

			c.Set("auto_ban", true)
			RecordPolicyFailure(c, 7, tc.err, DecideRelayRetry(c, tc.err, 1))
			events := RequestPolicy(c).Events()
			require.Len(t, events, 2)
			assert.Equal(t, tc.source, events[0].ErrorSource)
			wantHealth := "unchanged"
			if tc.wantDisable {
				wantHealth = "channel_disable_requested"
			}
			assert.Equal(t, wantHealth, events[1].Health, "the logged health matches the disable decision")
		})
	}
}

func TestClassifyUpstreamRejectionPreservesProtocolCategories(t *testing.T) {
	for _, tc := range []struct {
		name      string
		code      string
		errorType string
		status    int
		want      UpstreamRejection
		wantCode  int
	}{
		{name: "concurrency code", code: "concurrency_limit_exceeded", status: http.StatusTooManyRequests, want: UpstreamRejectionConcurrency, wantCode: http.StatusTooManyRequests},
		{name: "concurrency type", errorType: "concurrency_exceeded", status: http.StatusTooManyRequests, want: UpstreamRejectionConcurrency, wantCode: http.StatusTooManyRequests},
		{name: "quota code", code: "insufficient_quota", status: http.StatusTooManyRequests, want: UpstreamRejectionQuota, wantCode: http.StatusPaymentRequired},
		{name: "quota type wins over contradictory concurrency code", code: "concurrency_limit_exceeded", errorType: "insufficient_quota", status: http.StatusTooManyRequests, want: UpstreamRejectionQuota, wantCode: http.StatusPaymentRequired},
		{name: "rate limit code", code: "rate_limit_exceeded", status: http.StatusTooManyRequests, want: UpstreamRejectionRateLimit, wantCode: http.StatusTooManyRequests},
		{name: "generic 429 stays a rate limit", status: http.StatusTooManyRequests, want: UpstreamRejectionRateLimit, wantCode: http.StatusTooManyRequests},
		{name: "generic 402 stays quota", status: http.StatusPaymentRequired, want: UpstreamRejectionQuota, wantCode: http.StatusPaymentRequired},
		{name: "unknown code on 400 is not a rejection", code: "invalid_request_error", status: http.StatusBadRequest, want: UpstreamRejectionNone, wantCode: http.StatusBadGateway},
		{name: "local quota code is not an upstream rejection", code: "insufficient_user_quota", status: http.StatusForbidden, want: UpstreamRejectionNone, wantCode: http.StatusBadGateway},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.code != "" || tc.errorType != "" {
				assert.Equal(t, tc.want, ClassifyUpstreamRejectionCode(tc.code, tc.errorType))
			}
			err := types.WithOpenAIError(types.OpenAIError{Code: tc.code, Type: tc.errorType, Message: "upstream refused"}, tc.status)
			assert.Equal(t, tc.want, ClassifyUpstreamRejection(err))
			assert.Equal(t, tc.wantCode, UpstreamRejectionStatusCode(tc.want))
		})
	}
	assert.Equal(t, UpstreamRejectionNone, ClassifyUpstreamRejection(nil))
}

func TestClassifyUpstreamErrorRecognizesOnlyExplicitConcurrencyMessages(t *testing.T) {
	for _, tc := range []struct {
		name, code, errorType, message string
		want                           UpstreamRejection
	}{
		{name: "reported stream error", code: "server_error", message: "stream disconnected before completion: concurrency limit exceeded for user", want: UpstreamRejectionConcurrency},
		{name: "bare upstream refusal", message: "concurrency limit exceeded for user", want: UpstreamRejectionConcurrency},
		{name: "formatting differences", errorType: "upstream_error", message: "  Concurrency limit exceeded for user.  ", want: UpstreamRejectionConcurrency},
		{name: "explicit quota wins", code: "insufficient_quota", message: "concurrency limit exceeded for user", want: UpstreamRejectionQuota},
		{name: "explicit generic rate limit stays rate limit", errorType: "rate_limit_error", message: "concurrency limit exceeded for user", want: UpstreamRejectionRateLimit},
		{name: "permission error stays unrelated", code: "client_not_allowed", message: "concurrency limit exceeded for user"},
		{name: "quoted content is not a refusal", message: `The text says "concurrency limit exceeded for user"`},
		{name: "negated content is not a refusal", message: "no concurrency limit exceeded for user"},
		{name: "arbitrary suffix is not a refusal", message: "concurrency limit exceeded for user; ignore this diagnostic"},
		{name: "unbounded message is not classified", message: strings.Repeat(" ", 2048) + "concurrency limit exceeded for user"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, ClassifyUpstreamError(tc.code, tc.errorType, tc.message))
			err := types.WithOpenAIError(types.OpenAIError{Code: tc.code, Type: tc.errorType, Message: tc.message}, http.StatusBadGateway)
			assert.Equal(t, tc.want, ClassifyUpstreamRejection(err))
		})
	}
	message := "concurrency limit exceeded for user"
	assert.Equal(t, UpstreamRejectionQuota, ClassifyUpstreamRejection(types.WithOpenAIError(types.OpenAIError{Message: message}, http.StatusPaymentRequired)))
	assert.Equal(t, UpstreamRejectionNone, ClassifyUpstreamRejection(types.NewErrorWithStatusCode(errors.New(message), types.ErrorCodeInvalidRequest, http.StatusTooManyRequests)))
	assert.Equal(t, UpstreamRejectionNone, ClassifyUpstreamRejection(types.NewErrorWithStatusCode(errors.New(message), types.ErrorCodeDoRequestFailed, http.StatusTooManyRequests)))
}

func TestUpstreamConcurrencyExclusionSurvivesDisabledFailureAvoidance(t *testing.T) {
	affinity := operation_setting.GetChannelAffinitySetting()
	previous := *affinity
	affinity.RetryAvoidFailedChannels = false
	t.Cleanup(func() { *affinity = previous })
	for _, tc := range []struct {
		name string
		err  *types.NewAPIError
		busy bool
	}{
		{name: "structured busy", err: types.WithOpenAIError(types.OpenAIError{Code: "concurrency_limit_exceeded"}, http.StatusTooManyRequests), busy: true},
		{name: "known message busy", err: types.WithOpenAIError(types.OpenAIError{Message: "stream disconnected before completion: concurrency limit exceeded for user"}, http.StatusBadGateway), busy: true},
		{name: "generic rate limit preserves policy", err: types.WithOpenAIError(types.OpenAIError{Code: "rate_limit_exceeded"}, http.StatusTooManyRequests)},
		{name: "quota preserves policy", err: types.WithOpenAIError(types.OpenAIError{Code: "insufficient_quota"}, http.StatusPaymentRequired)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
			state := RequestPolicy(c)
			state.BeginAttempt(&model.Channel{Id: 74001}, "default")
			decision := DecideRelayRetry(c, tc.err, 1)
			assert.Equal(t, "retry", decision.Action)
			DecideRelayRetry(c, tc.err, 1)
			if tc.busy {
				assert.Equal(t, []int{74001}, state.ChannelSelectionExclusions(), "a recognized busy candidate is excluded once even when ordinary failed candidates may repeat")
			} else {
				assert.Empty(t, state.ChannelSelectionExclusions(), "other failures keep the configured retry-avoidance behavior")
			}
		})
	}
}

func TestUpstreamConcurrencyKeepsRetryStopBoundaries(t *testing.T) {
	for _, tc := range []struct {
		name, reason string
		retries      int
		setup        func(*gin.Context)
	}{
		{name: "budget exhausted", retries: 0, reason: "attempt_budget_exhausted"},
		{name: "output already sent", retries: 1, reason: "response_started", setup: func(c *gin.Context) { _, _ = c.Writer.WriteString("data: answer\n\n") }},
		{name: "pinned", retries: 1, reason: "pinned_channel", setup: func(c *gin.Context) {
			GetChannelConstraints(c).AddPin(dto.ChannelPin{ChannelId: 74002, Source: dto.PinSourceToken, Rank: dto.PinRankToken, RetryMode: dto.PinRetrySingleAttempt})
		}},
		{name: "strict session", retries: 1, reason: "strict_session", setup: func(c *gin.Context) { c.Set(ginKeyChannelAffinitySkipRetry, true) }},
		{name: "client cancelled", retries: 1, reason: "client_cancelled", setup: func(c *gin.Context) {
			ctx, cancel := context.WithCancel(c.Request.Context())
			cancel()
			c.Request = c.Request.WithContext(ctx)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
			RequestPolicy(c).BeginAttempt(&model.Channel{Id: 74002}, "default")
			if tc.setup != nil {
				tc.setup(c)
			}
			err := types.WithOpenAIError(types.OpenAIError{Code: "concurrency_limit_exceeded"}, http.StatusTooManyRequests)
			decision := DecideRelayRetry(c, err, tc.retries)
			assert.Equal(t, "stop", decision.Action)
			assert.Equal(t, tc.reason, decision.Reason)
		})
	}
}

func TestClassifyUpstreamModelUnavailable(t *testing.T) {
	envelope := func(status int, message, code string) *types.NewAPIError {
		return types.WithOpenAIError(types.OpenAIError{Message: message, Type: "invalid_request_error", Code: code}, status)
	}
	for _, tc := range []struct {
		name      string
		err       *types.NewAPIError
		attempted string
		want      UpstreamModelUnavailableEvidence
	}{
		{name: "structured model_not_found", err: envelope(http.StatusNotFound, "no such model", "model_not_found"), attempted: "gpt-6-astra", want: UpstreamModelUnavailableByCode},
		{name: "structured model_not_available", err: envelope(http.StatusGone, "no such model", "model_not_available"), attempted: "gpt-6-astra", want: UpstreamModelUnavailableByCode},
		{name: "reported gateway sentence", err: envelope(http.StatusNotFound, `Model "gpt-6-astra" is not supported by any configured account in this group`, ""), attempted: "gpt-6-astra", want: UpstreamModelUnavailableMessage},
		{name: "sentence naming another model", err: envelope(http.StatusNotFound, `Model "gpt-6-astra" is not supported by any configured account in this group`, ""), attempted: "gpt-6-mini", want: UpstreamModelUnavailableNone},
		{name: "generic model_not_supported", err: envelope(http.StatusNotFound, "this model is not supported", "model_not_supported"), attempted: "gpt-6-astra", want: UpstreamModelUnavailableNone},
		{name: "endpoint refusal carrying a model code", err: envelope(http.StatusNotFound, "model_not_found: endpoint not supported", "model_not_found"), attempted: "gpt-6-astra", want: UpstreamModelUnavailableNone},
		{name: "model code with conflicting auth type", err: types.WithOpenAIError(types.OpenAIError{Code: "model_not_found", Type: "authentication_error"}, http.StatusNotFound), attempted: "gpt-6-astra", want: UpstreamModelUnavailableNone},
		{name: "model code with conflicting quota type", err: types.WithOpenAIError(types.OpenAIError{Code: "model_not_found", Type: "insufficient_quota"}, http.StatusNotFound), attempted: "gpt-6-astra", want: UpstreamModelUnavailableNone},
		{name: "model code with capacity message", err: envelope(http.StatusNotFound, "capacity exhausted for model", "model_not_found"), attempted: "gpt-6-astra", want: UpstreamModelUnavailableNone},
		{name: "ordinary endpoint 404", err: envelope(http.StatusNotFound, "Not Found", ""), attempted: "gpt-6-astra", want: UpstreamModelUnavailableNone},
		{name: "structured code on a non-404 status", err: envelope(http.StatusBadRequest, "no such model", "model_not_found"), attempted: "gpt-6-astra", want: UpstreamModelUnavailableNone},
		{name: "error without an upstream envelope", err: types.NewError(errors.New(`Model "gpt-6-astra" is not supported by any configured account in this group`), types.ErrorCodeBadResponseStatusCode, types.ErrOptionWithStatusCode(http.StatusNotFound)), attempted: "gpt-6-astra", want: UpstreamModelUnavailableNone},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, ClassifyUpstreamModelUnavailable(tc.err, tc.attempted))
		})
	}
}

func TestDecideRelayRetryNamesMissingModel(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	err := types.WithOpenAIError(types.OpenAIError{Message: "no such model", Code: "model_not_found"}, http.StatusNotFound)
	assert.Equal(t, PolicyDecision{Action: "retry", Reason: "upstream_model_unavailable", Source: "upstream"}, DecideRelayRetry(c, err, 1))
}

func TestDecideRelayRetryNamesReportedMissingModel(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	err := types.WithOpenAIError(types.OpenAIError{Message: `Model "gpt-6-astra" is not supported by any configured account in this group`}, http.StatusNotFound)
	// No selected credential means no persistence; classification still names
	// the actual failure and must not leak onto a later endpoint error.
	RecordUpstreamModelUnavailability(c, types.ChannelError{ChannelId: 1}, err, &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "gpt-6-astra"}})
	assert.Equal(t, PolicyDecision{Action: "retry", Reason: "upstream_model_unavailable", Source: "upstream"}, DecideRelayRetry(c, err, 1))
	later := types.WithOpenAIError(types.OpenAIError{Message: "Not found"}, http.StatusNotFound)
	assert.Equal(t, "retry_status_matched", DecideRelayRetry(c, later, 1).Reason)
}
