package controller

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// Keep this numeric test input usable on the tests-first baseline. The runtime
// constant is owned by the new channel, not by the staging bindings feature.
const accountPoolRelayChannelType = 64

const accountPoolClaudeUsage = `{"input_tokens":100,"output_tokens":10,"cache_read_input_tokens":40,"cache_creation_input_tokens":20,"cache_creation":{"ephemeral_5m_input_tokens":12,"ephemeral_1h_input_tokens":8}}`
const accountPoolResponsesUsage = `{"input_tokens":100,"output_tokens":10,"total_tokens":110,"input_tokens_details":{"cached_tokens":40}}`

type accountPoolRelayWire struct {
	method, path, query string
	headers             http.Header
	body                []byte
	wallet, token       int
	err                 error
}

type accountPoolRelayFixture struct {
	db, logDB *gorm.DB
	user      *model.User
	token     *model.Token
	channel   *model.Channel
	accounts  []*model.Account
	gateway   *httptest.Server
	calls     chan accountPoolRelayWire
	originals chan []byte
	finished  chan struct{}
	handle    func(http.ResponseWriter, *http.Request, bool)
}

func newAccountPoolRelayFixture(t *testing.T, platform string, channelType int, fixed bool) *accountPoolRelayFixture {
	t.Helper()
	user, token := setupResponsesWSRequestTest(t)
	db, logDB := model.DB, model.LOG_DB
	t.Setenv("CRYPTO_SECRET", "synthetic-account-pool-relay-key")
	t.Setenv("CHANNEL_CAPACITY_ENFORCEMENT", "on")
	require.NoError(t, db.AutoMigrate(&model.Account{}, &model.AccountProxyEscrow{}, &model.Channel{}, &model.ChannelKeyEntry{}, &model.Ability{}, &model.QuotaData{}))
	// The quota-policy migration is supplied by p2. A missing table must fail
	// closed in runtime, not masquerade as an absent per-account policy.
	require.NoError(t, db.AutoMigrate(&model.AccountQuotaPolicy{}))
	require.NoError(t, logDB.AutoMigrate(&model.Log{}))
	oldRetries, oldLogs, oldErrors := common.RetryTimes, common.LogConsumeEnabled, constant.ErrorLogEnabled
	oldBatch, oldCount, oldUnits := common.BatchUpdateEnabled, constant.CountToken, common.QuotaPerUnit
	oldQuota := *operation_setting.GetQuotaSetting()
	oldAffinity := *operation_setting.GetChannelAffinitySetting()
	oldGlobal := *model_setting.GetGlobalSettings()
	oldGeneral := *operation_setting.GetGeneralSetting()
	oldPrices, oldRatios := ratio_setting.ModelPrice2JSONString(), ratio_setting.ModelRatio2JSONString()
	oldCompletion, oldCache := ratio_setting.CompletionRatio2JSONString(), ratio_setting.CacheRatio2JSONString()
	oldCreate, oldGroups := ratio_setting.CreateCacheRatio2JSONString(), ratio_setting.GroupRatio2JSONString()
	oldSpecial, oldRetryCodes := ratio_setting.GroupGroupRatio2JSONString(), operation_setting.AutomaticRetryStatusCodesToString()
	savedBilling := map[string]string{}
	require.NoError(t, config.GlobalConfig.SaveToDB(func(key, value string) error {
		if key == "billing_setting.billing_mode" || key == "billing_setting.billing_expr" {
			savedBilling[key] = value
		}
		return nil
	}))
	t.Cleanup(func() {
		common.RetryTimes, common.LogConsumeEnabled, constant.ErrorLogEnabled = oldRetries, oldLogs, oldErrors
		common.BatchUpdateEnabled, constant.CountToken, common.QuotaPerUnit = oldBatch, oldCount, oldUnits
		*operation_setting.GetQuotaSetting() = oldQuota
		*operation_setting.GetChannelAffinitySetting() = oldAffinity
		*model_setting.GetGlobalSettings() = oldGlobal
		*operation_setting.GetGeneralSetting() = oldGeneral
		assert.NoError(t, ratio_setting.UpdateModelPriceByJSONString(oldPrices))
		assert.NoError(t, ratio_setting.UpdateModelRatioByJSONString(oldRatios))
		assert.NoError(t, ratio_setting.UpdateCompletionRatioByJSONString(oldCompletion))
		assert.NoError(t, ratio_setting.UpdateCacheRatioByJSONString(oldCache))
		assert.NoError(t, ratio_setting.UpdateCreateCacheRatioByJSONString(oldCreate))
		assert.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(oldGroups))
		assert.NoError(t, ratio_setting.UpdateGroupGroupRatioByJSONString(oldSpecial))
		assert.NoError(t, operation_setting.AutomaticRetryStatusCodesFromString(oldRetryCodes))
		assert.NoError(t, config.GlobalConfig.LoadFromDB(savedBilling))
	})
	common.RetryTimes, common.LogConsumeEnabled, constant.ErrorLogEnabled = 0, true, false
	common.BatchUpdateEnabled, constant.CountToken, common.QuotaPerUnit = false, false, 500000
	operation_setting.GetQuotaSetting().TrustQuotaUSD = 0
	operation_setting.GetQuotaSetting().PreConsumeMultiplier = 1
	*operation_setting.GetChannelAffinitySetting() = operation_setting.ChannelAffinitySetting{}
	model_setting.GetGlobalSettings().PassThroughRequestEnabled = false
	operation_setting.GetGeneralSetting().PingIntervalEnabled = false
	require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{"billing_setting.billing_mode": `{}`, "billing_setting.billing_expr": `{}`}))
	require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{}`))
	if fixed {
		require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{"pool-fixture":0.000002}`))
	}
	require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(`{"pool-fixture":1}`))
	require.NoError(t, ratio_setting.UpdateCompletionRatioByJSONString(`{"pool-fixture":2}`))
	require.NoError(t, ratio_setting.UpdateCacheRatioByJSONString(`{"pool-fixture":0.25}`))
	require.NoError(t, ratio_setting.UpdateCreateCacheRatioByJSONString(`{"pool-fixture":1.25}`))
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1}`))
	require.NoError(t, ratio_setting.UpdateGroupGroupRatioByJSONString(`{}`))
	require.NoError(t, operation_setting.AutomaticRetryStatusCodesFromString("401,403,429,500-599"))
	require.NoError(t, db.Model(user).Updates(map[string]any{"quota": 100000, "used_quota": 0, "request_count": 0, "setting": `{"billing_preference":"wallet_only","quota_warning_enabled":false}`}).Error)
	token.Key = "poolfixture" + strings.ReplaceAll(common.GetUUID(), "-", "")
	require.NoError(t, db.Model(token).Updates(map[string]any{"key": token.Key, "remain_quota": 3000, "used_quota": 0}).Error)
	fixture := &accountPoolRelayFixture{db: db, logDB: logDB, user: user, token: token, calls: make(chan accountPoolRelayWire, 16), originals: make(chan []byte, 16), finished: make(chan struct{}, 16)}
	for i := range 3 {
		credentials, err := common.Marshal(map[string]any{
			"access_token": fmt.Sprintf("synthetic-pool-access-%d", i), "refresh_token": fmt.Sprintf("synthetic-pool-refresh-%d", i),
			"account_id": fmt.Sprintf("synthetic-pool-account-%d", i), "expires_at": time.Now().Add(3 * time.Hour).Format(time.RFC3339),
		})
		require.NoError(t, err)
		var values map[string]common.RawMessage
		require.NoError(t, common.Unmarshal(credentials, &values))
		account, err := model.CreateAccount(t.Context(), model.AccountInput{Name: common.GetPointer(fmt.Sprintf("pool-account-%d", i)), Platform: &platform, Type: common.GetPointer("oauth"), Credentials: values, Concurrency: common.GetPointer(0), RateMultiplier: common.GetPointer(7.0), Priority: common.GetPointer(i)})
		require.NoError(t, err)
		fixture.accounts = append(fixture.accounts, account)
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		wire := accountPoolRelayWire{method: r.Method, path: r.URL.Path, query: r.URL.RawQuery, headers: r.Header.Clone()}
		wire.body, wire.err = io.ReadAll(r.Body)
		if wire.err == nil {
			wire.err = db.Model(&model.User{}).Where("id = ?", user.Id).Select("quota").Scan(&wire.wallet).Error
		}
		if wire.err == nil {
			wire.err = db.Model(&model.Token{}).Where("id = ?", token.Id).Select("remain_quota").Scan(&wire.token).Error
		}
		fixture.calls <- wire
		var incoming struct {
			Stream bool `json:"stream"`
		}
		if common.Unmarshal(wire.body, &incoming) != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if fixture.handle != nil {
			fixture.handle(w, r, incoming.Stream)
			return
		}
		accountPoolNativeResponse(w, platform, incoming.Stream, false)
	}))
	t.Cleanup(upstream.Close)
	pool, err := common.Marshal(map[string]any{"platform": platform, "account_ids": []int{fixture.accounts[1].Id, fixture.accounts[2].Id}})
	require.NoError(t, err)
	setting := `{"max_concurrent_requests":0,"account_pool":` + string(pool) + `}`
	key := ""
	if channelType == constant.ChannelTypeAnthropic || channelType == constant.ChannelTypeOpenAI {
		key = "synthetic-ordinary-key"
		setting = `{"max_concurrent_requests":0}`
	}
	if channelType == constant.ChannelTypeCodex {
		key = `{"access_token":"synthetic-ordinary-access","account_id":"synthetic-ordinary-account"}`
		setting = `{"max_concurrent_requests":0}`
	}
	upstreamModel := "gpt-5.1"
	if platform == "anthropic" {
		upstreamModel = "claude-sonnet-4-20250514"
	}
	mapping, err := common.Marshal(map[string]string{"pool-fixture": upstreamModel})
	require.NoError(t, err)
	channel := &model.Channel{Name: t.Name(), Type: channelType, Status: common.ChannelStatusEnabled, Key: key, Models: "pool-fixture", Group: "default", BaseURL: &upstream.URL, Setting: &setting, ModelMapping: common.GetPointer(string(mapping)), AutoBan: common.GetPointer(1)}
	require.NoError(t, channel.Insert())
	fixture.channel = channel
	require.NoError(t, model.ReloadChannelCache(t.Context()))
	service.InitHttpClient()
	t.Cleanup(func() {
		assert.NoError(t, logDB.Where("token_id = ?", token.Id).Delete(&model.Log{}).Error)
		assert.NoError(t, db.Where("channel_id = ?", channel.Id).Delete(&model.ChannelKeyEntry{}).Error)
		assert.NoError(t, db.Where("channel_id = ?", channel.Id).Delete(&model.Ability{}).Error)
		assert.NoError(t, db.Delete(channel).Error)
		for _, account := range fixture.accounts {
			assert.NoError(t, db.Where("account_id = ?", account.Id).Delete(&model.AccountQuotaPolicy{}).Error)
			assert.NoError(t, db.Unscoped().Delete(account).Error)
		}
	})
	engine := gin.New()
	engine.Use(middleware.RequestId(), middleware.BodyStorageCleanup())
	handle := func(format types.RelayFormat) gin.HandlerFunc {
		return func(c *gin.Context) {
			Relay(c, format)
			if storage, err := common.GetBodyStorage(c); err == nil {
				body, err := storage.Bytes()
				if assert.NoError(t, err) {
					fixture.originals <- append([]byte(nil), body...)
				}
			}
		}
	}
	engine.Use(func(c *gin.Context) { defer func() { fixture.finished <- struct{}{} }(); c.Next() })
	engine.POST("/v1/messages", middleware.TokenAuth(), middleware.Distribute(), handle(types.RelayFormatClaude))
	engine.POST("/v1/responses", middleware.TokenAuth(), middleware.Distribute(), handle(types.RelayFormatOpenAIResponses))
	engine.POST("/v1/chat/completions", middleware.TokenAuth(), middleware.Distribute(), handle(types.RelayFormatOpenAI))
	engine.POST("/v1/embeddings", middleware.TokenAuth(), middleware.Distribute(), handle(types.RelayFormatEmbedding))
	fixture.gateway = httptest.NewServer(engine)
	// Owned requests finish and refund before fixture rows or global DB state
	// are restored. Redis/batching are explicitly off in this accounting lane.
	t.Cleanup(func() {
		fixture.gateway.CloseClientConnections()
		fixture.gateway.Close()
		var logs []model.Log
		if assert.NoError(t, logDB.Where("token_id = ? AND type = ?", token.Id, model.LogTypeConsume).Find(&logs).Error) {
			charge := 0
			for _, entry := range logs {
				charge += entry.Quota
			}
			fixture.assertAccounting(t, charge, len(logs))
		}
	})
	return fixture
}

func accountPoolNativeResponse(w http.ResponseWriter, platform string, stream, zero bool) {
	usage, output := accountPoolResponsesUsage, `[{"id":"msg_pool_output","type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":"ok","annotations":[]}]}]`
	if zero {
		usage, output = `{"input_tokens":0,"output_tokens":0,"total_tokens":0}`, `[]`
	}
	if platform == "anthropic" {
		usage = accountPoolClaudeUsage
		if zero {
			usage = `{"input_tokens":0,"output_tokens":0,"cache_read_input_tokens":0,"cache_creation_input_tokens":0}`
		}
		if !stream {
			content := `[{"type":"text","text":"ok"}]`
			if zero {
				content = `[]`
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprintf(w, `{"id":"msg_pool_fixture","type":"message","role":"assistant","model":"claude-sonnet-4-20250514","content":%s,"stop_reason":"end_turn","usage":%s}`, content, usage)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprintf(w, "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_pool_fixture\",\"type\":\"message\",\"role\":\"assistant\",\"model\":\"claude-sonnet-4-20250514\",\"content\":[],\"usage\":%s}}\n\n", usage)
		if !zero {
			_, _ = io.WriteString(w, "event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\nevent: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"ok\"}}\n\nevent: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":0}\n\n")
		}
		_, _ = fmt.Fprintf(w, "event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":%s}\n\nevent: message_stop\ndata: {\"type\":\"message_stop\"}\n\n", usage)
		return
	}
	response := fmt.Sprintf(`{"id":"resp_pool_fixture","object":"response","status":"completed","model":"gpt-5.1","output":%s,"usage":%s}`, output, usage)
	if !stream {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, response)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	_, _ = io.WriteString(w, "event: response.created\ndata: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_pool_fixture\",\"status\":\"in_progress\"}}\n\n")
	if !zero {
		_, _ = io.WriteString(w, "event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"ok\"}\n\n")
	}
	_, _ = fmt.Fprintf(w, "event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":%s}\n\n", response)
}

func (f *accountPoolRelayFixture) request(t *testing.T, path, body string, stream bool) (int, string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, f.gateway.URL+path, strings.NewReader(body))
	require.NoError(t, err)
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Authorization", "Bearer sk-"+f.token.Key)
	request.Header.Set("X-Api-Key", "synthetic-client-key")
	request.Header.Set("Chatgpt-Account-Id", "synthetic-client-account")
	request.Header.Set("Cookie", "synthetic-client-cookie")
	if stream {
		request.Header.Set("Accept", "text/event-stream")
	}
	response, err := f.gateway.Client().Do(request)
	require.NoError(t, err)
	data, err := io.ReadAll(response.Body)
	require.NoError(t, err)
	require.NoError(t, response.Body.Close())
	select {
	case <-f.finished:
	case <-ctx.Done():
		require.FailNow(t, "gateway handler did not finish")
	}
	return response.StatusCode, string(data)
}

func (f *accountPoolRelayFixture) assertAccounting(t *testing.T, charge, consumeCount int) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	require.Eventually(t, func() bool {
		var user model.User
		var token model.Token
		return f.db.WithContext(ctx).First(&user, f.user.Id).Error == nil && f.db.WithContext(ctx).First(&token, f.token.Id).Error == nil &&
			user.Quota == 100000-charge && token.RemainQuota == 3000-charge && user.UsedQuota == charge && token.UsedQuota == charge
	}, 3*time.Second, 10*time.Millisecond, "wallet and API-token debit/refund must match exactly once")
	var logs []model.Log
	require.NoError(t, f.logDB.Where("token_id = ? AND type = ?", f.token.Id, model.LogTypeConsume).Find(&logs).Error)
	require.Len(t, logs, consumeCount)
	var sum int
	for _, entry := range logs {
		sum += entry.Quota
	}
	assert.Equal(t, charge, sum)
}

func TestAccountPoolRelay(t *testing.T) {
	for _, platform := range []string{"anthropic", "openai"} {
		for _, stream := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/stream=%t", platform, stream), func(t *testing.T) {
				f := newAccountPoolRelayFixture(t, platform, accountPoolRelayChannelType, false)
				// Per-binding priority makes the selected Account deterministic;
				// the unbound account has higher priority but must never be used.
				overrides := `{"Authorization":"{client_header:Authorization}","x-api-key":"synthetic-override-key","Cookie":"synthetic-override-cookie","chatgpt-account-id":"synthetic-override-account"}`
				require.NoError(t, f.db.Model(f.channel).Update("header_override", overrides).Error)
				body := fmt.Sprintf(`{"model":"pool-fixture","input":"hello","stream":%t,"store":true,"max_output_tokens":16}`, stream)
				path, wantPath, charge := "/v1/responses", "/backend-api/codex/responses", 90
				if platform == "anthropic" {
					path, wantPath, charge = "/v1/messages", "/v1/messages", 161
					body = fmt.Sprintf(`{"model":"pool-fixture","max_tokens":16,"temperature":0,"stream":%t,"system":"fixture-user-system","messages":[{"role":"user","content":"hello"}]}`, stream)
				}
				status, response := f.request(t, path, body, stream)
				require.Equal(t, http.StatusOK, status, response)
				require.Len(t, f.calls, 1)
				wire := <-f.calls
				require.NoError(t, wire.err)
				assert.Equal(t, http.MethodPost, wire.method)
				assert.Equal(t, wantPath, wire.path)
				assert.Equal(t, "Bearer synthetic-pool-access-1", wire.headers.Get("Authorization"))
				assert.Empty(t, wire.headers.Get("X-Api-Key"))
				assert.Empty(t, wire.headers.Get("Cookie"))
				assert.Equal(t, 100000, wire.wallet)
				assert.Equal(t, 3000, wire.token)
				assert.NotContains(t, string(wire.body), "synthetic-pool-refresh")
				assert.NotContains(t, response, "synthetic-pool-access")
				if platform == "anthropic" {
					assert.Empty(t, wire.headers.Get("chatgpt-account-id"))
					assert.Contains(t, strings.Split(wire.headers.Get("anthropic-beta"), ","), "oauth-2025-04-20")
					assert.Contains(t, string(wire.body), "You are Claude Code, Anthropic's official CLI for Claude.")
					assert.Contains(t, string(wire.body), "fixture-user-system")
				} else {
					assert.Equal(t, "synthetic-pool-account-1", wire.headers.Get("chatgpt-account-id"))
					var converted map[string]common.RawMessage
					require.NoError(t, common.Unmarshal(wire.body, &converted))
					assert.JSONEq(t, `false`, string(converted["store"]))
					assert.JSONEq(t, `""`, string(converted["instructions"]))
					assert.NotContains(t, converted, "max_output_tokens")
				}
				require.Len(t, f.originals, 1)
				assert.Equal(t, body, string(<-f.originals), "original reusable request is immutable")
				f.assertAccounting(t, charge, 1)
				var entry model.Log
				require.NoError(t, f.logDB.Where("token_id = ? AND type = ?", f.token.Id, model.LogTypeConsume).First(&entry).Error)
				assert.Equal(t, 100, entry.PromptTokens)
				assert.Equal(t, 10, entry.CompletionTokens)
				var other map[string]any
				require.NoError(t, common.UnmarshalJsonStr(entry.Other, &other))
				assert.EqualValues(t, 40, other["cache_tokens"])
				if platform == "anthropic" {
					assert.Equal(t, "anthropic", other["usage_semantic"])
					assert.EqualValues(t, 20, other["cache_write_tokens"])
					assert.EqualValues(t, 12, other["cache_creation_tokens_5m"])
					assert.EqualValues(t, 8, other["cache_creation_tokens_1h"])
				}
				// Attribution stays in the admin scope: the hit Account, its approved
				// credential provenance and the channel-local binding actually used.
				allocation := channelCapacityAllocationForTest(t, f.channel.Id, 0)
				admin, ok := other["admin_info"].(map[string]any)
				require.True(t, ok, "relay logs keep admin_info")
				identity, ok := admin["account_pool"].(map[string]any)
				require.True(t, ok)
				assert.EqualValues(t, f.accounts[1].Id, identity["account_id"])
				assert.Equal(t, "pool-account-1", identity["account_name"])
				assert.Equal(t, "local", identity["source"])
				assert.EqualValues(t, f.channel.Id, identity["channel_id"])
				assert.EqualValues(t, allocation.EntryID, identity["key_entry_id"])
				assert.EqualValues(t, 1, identity["priority"])
				assert.EqualValues(t, 1, identity["weight"])
				assert.NotContains(t, identity, "credentials")
				assert.Empty(t, allocation.Key)
				var count int64
				require.NoError(t, f.db.Model(&model.ChannelKeyEntry{}).Where("channel_id = ? AND retired_at = 0", f.channel.Id).Count(&count).Error)
				assert.EqualValues(t, 1, count)
			})
		}
	}

	t.Run("429 switches Account without a second reservation or channel ban", func(t *testing.T) {
		f := newAccountPoolRelayFixture(t, "openai", accountPoolRelayChannelType, true)
		common.RetryTimes = 1
		f.handle = func(w http.ResponseWriter, r *http.Request, stream bool) {
			if r.Header.Get("Authorization") == "Bearer synthetic-pool-access-1" {
				w.Header().Set("Content-Type", "application/json")
				w.Header().Set("Retry-After", "300")
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = io.WriteString(w, `{"error":{"type":"rate_limit_error","code":"rate_limit_exceeded","message":"synthetic-provider-private-detail"}}`)
				return
			}
			accountPoolNativeResponse(w, "openai", stream, false)
		}
		status, response := f.request(t, "/v1/responses", `{"model":"pool-fixture","input":"hello"}`, false)
		require.Equal(t, http.StatusOK, status, response)
		require.Len(t, f.calls, 2)
		for i := range 2 {
			wire := <-f.calls
			assert.Equal(t, fmt.Sprintf("Bearer synthetic-pool-access-%d", i+1), wire.headers.Get("Authorization"))
			assert.Equal(t, 99999, wire.wallet)
			assert.Equal(t, 2999, wire.token)
		}
		f.assertAccounting(t, 1, 1)
		stored, err := model.GetAccount(t.Context(), f.accounts[1].Id)
		require.NoError(t, err)
		assert.Greater(t, stored.RateLimitResetAt, time.Now().Unix())
		channel, err := model.ReadChannelKeyEntriesSnapshot(t.Context(), f.channel.Id)
		require.NoError(t, err)
		assert.Equal(t, common.ChannelStatusEnabled, channel.Status)
		assert.Empty(t, channel.ChannelInfo.MultiKeyStatusList)
		// The settled log attributes the Account that produced output, not the
		// Account whose 429 was recorded.
		var first model.Log
		require.NoError(t, f.logDB.Where("token_id = ? AND type = ?", f.token.Id, model.LogTypeConsume).First(&first).Error)
		var firstOther map[string]any
		require.NoError(t, common.UnmarshalJsonStr(first.Other, &firstOther))
		firstIdentity, ok := firstOther["admin_info"].(map[string]any)["account_pool"].(map[string]any)
		require.True(t, ok)
		assert.EqualValues(t, f.accounts[2].Id, firstIdentity["account_id"])
		status, response = f.request(t, "/v1/responses", `{"model":"pool-fixture","input":"next"}`, false)
		require.Equal(t, http.StatusOK, status, response)
		require.Len(t, f.calls, 1)
		assert.Equal(t, "Bearer synthetic-pool-access-2", (<-f.calls).headers.Get("Authorization"))
		f.assertAccounting(t, 2, 2)
		var second model.Log
		require.NoError(t, f.logDB.Where("token_id = ? AND type = ?", f.token.Id, model.LogTypeConsume).Order("id desc").First(&second).Error)
		var secondOther map[string]any
		require.NoError(t, common.UnmarshalJsonStr(second.Other, &secondOther))
		secondIdentity, ok := secondOther["admin_info"].(map[string]any)["account_pool"].(map[string]any)
		require.True(t, ok)
		assert.EqualValues(t, f.accounts[2].Id, secondIdentity["account_id"], "the same channel keeps serving through the cool Account's sibling")
	})

	t.Run("admin attribution reports approved provenance and omits unknown labels", func(t *testing.T) {
		f := newAccountPoolRelayFixture(t, "openai", accountPoolRelayChannelType, true)
		// ImportData is sealed with the same row-bound AAD the importer uses; the
		// fixture writes only that column, so credential/proxy state is untouched.
		setImportSource := func(account *model.Account, source string) {
			sealed, err := common.SealSecret([]byte(`{"source":"`+source+`","proxies":[]}`), "accounts/import/"+strconv.Itoa(account.Id))
			require.NoError(t, err)
			require.NoError(t, f.db.Model(&model.Account{}).Where("id = ?", account.Id).Update("import_data", sealed).Error)
		}
		const approved = "cliproxy-auth-files"
		setImportSource(f.accounts[1], approved)
		status, response := f.request(t, "/v1/responses", `{"model":"pool-fixture","input":"hello"}`, false)
		require.Equal(t, http.StatusOK, status, response)
		f.assertAccounting(t, 1, 1)
		var entry model.Log
		require.NoError(t, f.logDB.Where("token_id = ? AND type = ?", f.token.Id, model.LogTypeConsume).First(&entry).Error)
		var other map[string]any
		require.NoError(t, common.UnmarshalJsonStr(entry.Other, &other))
		identity, ok := other["admin_info"].(map[string]any)["account_pool"].(map[string]any)
		require.True(t, ok)
		assert.Equal(t, approved, identity["source"])
		// The stored JSON is a fixed enum. A tampered label is not reflected, and an
		// unrecognised value omits the key instead of forwarding arbitrary text.
		setImportSource(f.accounts[1], "synthetic-unreviewed-source")
		status, response = f.request(t, "/v1/responses", `{"model":"pool-fixture","input":"next"}`, false)
		require.Equal(t, http.StatusOK, status, response)
		f.assertAccounting(t, 2, 2)
		var next model.Log
		require.NoError(t, f.logDB.Where("token_id = ? AND type = ?", f.token.Id, model.LogTypeConsume).Order("id desc").First(&next).Error)
		var nextOther map[string]any
		require.NoError(t, common.UnmarshalJsonStr(next.Other, &nextOther))
		nextIdentity, ok := nextOther["admin_info"].(map[string]any)["account_pool"].(map[string]any)
		require.True(t, ok)
		assert.EqualValues(t, f.accounts[1].Id, nextIdentity["account_id"])
		assert.NotContains(t, nextIdentity, "source")
		assert.NotContains(t, next.Other, "synthetic-unreviewed-source")
	})

	for _, platform := range []string{"anthropic", "openai"} {
		// The response body echoes the live bearer on purpose. Sanitizing at the
		// body boundary must redact it while leaving the usage numbers untouched,
		// so metering stays exactly 161/90 rather than becoming an unparsable body.
		t.Run(platform+" redacts echoed credentials but keeps usage metering", func(t *testing.T) {
			f := newAccountPoolRelayFixture(t, platform, accountPoolRelayChannelType, false)
			const echoed = "synthetic-pool-access-1"
			f.handle = func(w http.ResponseWriter, r *http.Request, stream bool) {
				require.False(t, stream)
				w.Header().Set("Content-Type", "application/json")
				if platform == "anthropic" {
					_, _ = fmt.Fprintf(w, `{"id":"msg_pool_fixture","type":"message","role":"assistant","model":"claude-sonnet-4-20250514","content":[{"type":"text","text":"echo %s"}],"stop_reason":"end_turn","usage":%s}`, echoed, accountPoolClaudeUsage)
					return
				}
				_, _ = fmt.Fprintf(w, `{"id":"resp_pool_fixture","object":"response","status":"completed","model":"gpt-5.1","output":[{"id":"msg_pool_output","type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":"echo %s","annotations":[]}]}],"usage":%s}`, echoed, accountPoolResponsesUsage)
			}
			path, body, charge := "/v1/responses", `{"model":"pool-fixture","input":"hello"}`, 90
			if platform == "anthropic" {
				path, body, charge = "/v1/messages", `{"model":"pool-fixture","max_tokens":16,"messages":[{"role":"user","content":"hello"}]}`, 161
			}
			status, response := f.request(t, path, body, false)
			require.Equal(t, http.StatusOK, status, response)
			assert.Contains(t, response, "[redacted]")
			for _, secret := range []string{echoed, "synthetic-pool-refresh-1", "synthetic-pool-account-1", f.token.Key} {
				assert.NotContains(t, response, secret)
			}
			require.Len(t, f.calls, 1)
			wire := <-f.calls
			require.NoError(t, wire.err)
			assert.NotContains(t, string(wire.body), "synthetic-pool-refresh-1")
			f.assertAccounting(t, charge, 1)
			var logs []model.Log
			require.NoError(t, f.logDB.Where("token_id = ?", f.token.Id).Find(&logs).Error)
			encoded, err := common.Marshal(logs)
			require.NoError(t, err)
			for _, secret := range []string{echoed, "synthetic-pool-refresh-1"} {
				assert.NotContains(t, string(encoded), secret)
			}
		})

		// A provider protocol error can arrive with HTTP 200. It is neither an
		// auth rejection nor billable work: the Account stays active, the request
		// refunds, and no provider prose (which may echo the bearer) reaches the
		// client or the stored log.
		t.Run(platform+" HTTP 200 protocol error is scrubbed and refunded", func(t *testing.T) {
			f := newAccountPoolRelayFixture(t, platform, accountPoolRelayChannelType, true)
			const echoed = "synthetic-pool-access-1"
			f.handle = func(w http.ResponseWriter, r *http.Request, stream bool) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = fmt.Fprintf(w, `{"error":{"type":"invalid_request_error","code":"invalid_request","message":"rejected %s"}}`, echoed)
			}
			path, body := "/v1/responses", `{"model":"pool-fixture","input":"hello"}`
			if platform == "anthropic" {
				path, body = "/v1/messages", `{"model":"pool-fixture","max_tokens":16,"messages":[{"role":"user","content":"hello"}]}`
			}
			_, response := f.request(t, path, body, false)
			// A provider envelope on HTTP 200 still reports the error; the HTTP
			// carrier itself is not rewritten to a provider status.
			assert.Contains(t, response, `"error"`)
			for _, secret := range []string{echoed, "synthetic-pool-refresh-1", "synthetic-provider-private-detail"} {
				assert.NotContains(t, response, secret)
			}
			require.Len(t, f.calls, 1)
			f.assertAccounting(t, 0, 0)
			stored, err := model.GetAccount(t.Context(), f.accounts[1].Id)
			require.NoError(t, err)
			assert.Equal(t, "active", stored.Status, "a protocol error on HTTP 200 is not an auth rejection")
			assert.Zero(t, stored.RateLimitResetAt)
			var logs []model.Log
			require.NoError(t, f.logDB.Where("token_id = ? AND type = ?", f.token.Id, model.LogTypeConsume).Find(&logs).Error)
			assert.Empty(t, logs)
		})
	}

	for _, kind := range []int{constant.ChannelTypeOpenAI, constant.ChannelTypeAnthropic, constant.ChannelTypeCodex} {
		t.Run(fmt.Sprintf("legacy-%d never queries Accounts", kind), func(t *testing.T) {
			platform := "openai"
			if kind == constant.ChannelTypeAnthropic {
				platform = "anthropic"
			}
			f := newAccountPoolRelayFixture(t, platform, kind, false)
			var queries atomic.Int32
			callback := "test:pool-legacy-no-account-query"
			observe := func(tx *gorm.DB) {
				if tx.Statement.Table == "accounts" {
					queries.Add(1)
					_ = tx.AddError(errors.New("fixture: legacy relay queried accounts"))
				}
			}
			require.NoError(t, f.db.Callback().Query().Before("gorm:query").Register(callback, observe))
			require.NoError(t, f.db.Callback().Row().Before("gorm:row").Register(callback, observe))
			t.Cleanup(func() {
				assert.NoError(t, f.db.Callback().Query().Remove(callback))
				assert.NoError(t, f.db.Callback().Row().Remove(callback))
			})
			path, body, wantPath, wantAuth, charge := "/v1/responses", `{"model":"pool-fixture","input":"hello"}`, "/v1/responses", "Bearer synthetic-ordinary-key", 90
			if kind == constant.ChannelTypeAnthropic {
				path, body, wantPath, wantAuth, charge = "/v1/messages", `{"model":"pool-fixture","max_tokens":16,"messages":[{"role":"user","content":"hello"}]}`, "/v1/messages", "", 161
			}
			if kind == constant.ChannelTypeCodex {
				wantPath, wantAuth = "/backend-api/codex/responses", "Bearer synthetic-ordinary-access"
			}
			status, response := f.request(t, path, body, false)
			require.Equal(t, http.StatusOK, status, response)
			require.Len(t, f.calls, 1)
			wire := <-f.calls
			assert.Equal(t, wantPath, wire.path)
			assert.Equal(t, wantAuth, wire.headers.Get("Authorization"))
			if kind == constant.ChannelTypeAnthropic {
				assert.Equal(t, "synthetic-ordinary-key", wire.headers.Get("x-api-key"))
			}
			assert.Zero(t, queries.Load())
			f.assertAccounting(t, charge, 1)
		})
	}

	t.Run("unsupported pool protocol rejects before dispatch and billing", func(t *testing.T) {
		f := newAccountPoolRelayFixture(t, "openai", accountPoolRelayChannelType, true)
		status, _ := f.request(t, "/v1/embeddings", `{"model":"pool-fixture","input":"hello"}`, false)
		assert.Equal(t, http.StatusBadRequest, status)
		assert.Empty(t, f.calls)
		f.assertAccounting(t, 0, 0)
	})
}

// The fallback root and environment proxy caches are process-wide. Each platform
// gets a fresh test binary; no production refresher or transport is replaced.
func TestAccountPoolRelayRefreshProcess(t *testing.T) {
	const childPlatform = "TEST_ACCOUNT_POOL_RELAY_REFRESH_PLATFORM"
	platform := os.Getenv(childPlatform)
	if platform == "" {
		executable, err := os.Executable()
		require.NoError(t, err)
		var debug []string
		for option := range strings.SplitSeq(os.Getenv("GODEBUG"), ",") {
			if option != "" && !strings.HasPrefix(option, "x509usefallbackroots=") {
				debug = append(debug, option)
			}
		}
		debug = append(debug, "x509usefallbackroots=1")
		for _, platform := range []string{"anthropic", "openai"} {
			t.Run(platform, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), 65*time.Second)
				defer cancel()
				child := exec.CommandContext(ctx, executable, "-test.run=^TestAccountPoolRelayRefreshProcess$", "-test.count=1", "-test.timeout=60s", "-test.v")
				child.WaitDelay = 5 * time.Second
				child.Env = append(os.Environ(), childPlatform+"="+platform, "GODEBUG="+strings.Join(debug, ","))
				output, err := child.CombinedOutput()
				require.NoError(t, err, "%s", output)
			})
		}
		return
	}
	require.Contains(t, []string{"anthropic", "openai"}, platform)
	require.Contains(t, strings.Split(os.Getenv("GODEBUG"), ","), "x509usefallbackroots=1")

	const oldAccess = "synthetic-pool-access-1"
	const oldRefresh = "synthetic-pool-refresh-1"
	const rotatedAccess = "synthetic-pool-rotated-access"
	const rotatedRefresh = "synthetic-pool-rotated-refresh"
	const idToken = "synthetic-pool-private-id-token"
	const accountID = "synthetic-pool-account-1"
	wantHost, wantTokenPath, wantClientID := "auth.openai.com", "/oauth/token", "app_EMoamEEZ73f0CkXaXp7hrann"
	wantContentType := "application/x-www-form-urlencoded"
	if platform == "anthropic" {
		wantHost, wantTokenPath, wantClientID = "platform.claude.com", "/v1/oauth/token", "9d1c250a-e61b-44d9-88ed-5944d1962f5e"
		wantContentType = "application/json"
	}
	type occupancy struct {
		active int32
		sample service.ChannelConcurrencySample
	}
	type generationObservation struct {
		active           int32
		access, envelope string
		err              error
	}
	var fixtureReady atomic.Pointer[accountPoolRelayFixture]
	var generationActive, generationCalls, tokenCalls atomic.Int32
	tokenPosts := make(chan occupancy, 16)
	allowRefresh := make(chan struct{})
	releaseRefresh := sync.OnceFunc(func() { close(allowRefresh) })
	defer releaseRefresh()
	generations := make(chan generationObservation, 16)
	proxyURL, connects, closeNetwork := newAccountPoolRefreshNetwork(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tokenCalls.Add(1)
		assert.Equal(t, http.MethodPost, r.Method)
		assert.Equal(t, wantHost, r.Host)
		assert.Equal(t, wantTokenPath, r.URL.Path)
		assert.Empty(t, r.URL.RawQuery)
		assert.NotNil(t, r.TLS)
		if r.TLS != nil {
			assert.Equal(t, wantHost, r.TLS.ServerName)
		}
		assert.Equal(t, wantContentType, r.Header.Get("Content-Type"))
		for _, header := range []string{"Authorization", "Chatgpt-Account-Id", "X-Api-Key", "Cookie"} {
			assert.Empty(t, r.Header.Get(header), "generation credentials do not belong on the token endpoint")
		}
		body, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		var form url.Values
		if platform == "anthropic" {
			var payload map[string]string
			assert.NoError(t, common.Unmarshal(body, &payload))
			form = make(url.Values, len(payload))
			for key, value := range payload {
				form.Set(key, value)
			}
		} else {
			form, err = url.ParseQuery(string(body))
			assert.NoError(t, err)
		}
		assert.Equal(t, url.Values{"grant_type": {"refresh_token"}, "refresh_token": {oldRefresh}, "client_id": {wantClientID}}, form)
		assert.NotContains(t, string(body), idToken)
		assert.NotContains(t, string(body), oldAccess)
		f := fixtureReady.Load()
		if f == nil {
			t.Error("token exchange started before the real relay fixture was ready")
			http.Error(w, "fixture not ready", http.StatusInternalServerError)
			return
		}
		tokenPosts <- occupancy{active: generationActive.Load(), sample: service.ReadChannelConcurrency(r.Context(), []int{f.channel.Id})[f.channel.Id]}
		select {
		case <-allowRefresh:
		case <-r.Context().Done():
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"access_token":%q,"refresh_token":%q,"expires_in":7200,"token_type":"Bearer","scope":"user:inference"}`, rotatedAccess, rotatedRefresh)
	}))
	// Set both cases before any request can initialize ProxyFromEnvironment.
	// The proxy rejects every non-owned destination instead of forwarding it.
	for _, name := range []string{"HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy"} {
		t.Setenv(name, proxyURL)
	}
	for _, name := range []string{"NO_PROXY", "no_proxy"} {
		t.Setenv(name, "localhost,127.0.0.1,::1")
	}
	for _, name := range []string{"ALL_PROXY", "all_proxy", "REQUEST_METHOD"} {
		t.Setenv(name, "")
	}
	f := newAccountPoolRelayFixture(t, platform, accountPoolRelayChannelType, true)
	// Run before the fixture deletes rows/restores globals, including failures.
	// Closing the tunnel also joins the private TLS token handler.
	t.Cleanup(closeNetwork)
	common.RetryTimes = 1
	selected, err := model.UpdateAccount(t.Context(), f.accounts[1].Id, model.AccountInput{Credentials: map[string]common.RawMessage{"id_token": common.RawMessage(`"` + idToken + `"`)}})
	require.NoError(t, err)
	f.accounts[1] = selected
	fixtureReady.Store(f)
	f.handle = func(w http.ResponseWriter, r *http.Request, stream bool) {
		index := generationCalls.Add(1)
		active := generationActive.Add(1)
		defer generationActive.Add(-1)
		observation := generationObservation{active: active}
		stored, readErr := model.GetAccount(r.Context(), selected.Id)
		observation.err = readErr
		if readErr == nil {
			observation.envelope = stored.Credentials
			values, openErr := stored.OpenCredentials()
			observation.err = openErr
			if openErr == nil {
				observation.err = common.Unmarshal(values["access_token"], &observation.access)
			}
		}
		generations <- observation
		if index != 2 || r.Header.Get("Authorization") != "Bearer "+rotatedAccess {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = io.WriteString(w, `{"error":{"type":"authentication_error","code":"invalid_api_key","message":"Synthetic expired account access"}}`)
			return
		}
		accountPoolNativeResponse(w, platform, stream, false)
	}
	// This unlimited Redis-off lane observes physical generation and the
	// channel sample during refresh. It does not prove global Account capacity.
	assert.False(t, common.RedisEnabled)
	assert.Zero(t, selected.Concurrency)
	path, wantPath := "/v1/responses", "/backend-api/codex/responses"
	body := `{"model":"pool-fixture","input":"hello","stream":false,"store":true,"max_output_tokens":16}`
	if platform == "anthropic" {
		path, wantPath = "/v1/messages", "/v1/messages"
		body = `{"model":"pool-fixture","max_tokens":16,"stream":false,"messages":[{"role":"user","content":"hello"}]}`
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, f.gateway.URL+path, strings.NewReader(body))
	require.NoError(t, err)
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Authorization", "Bearer sk-"+f.token.Key)
	request.Header.Set("X-Api-Key", "synthetic-client-key")
	request.Header.Set("Chatgpt-Account-Id", "synthetic-client-account")
	request.Header.Set("Cookie", "synthetic-client-cookie")
	type relayResult struct {
		status int
		body   string
		err    error
	}
	result := make(chan relayResult, 1)
	clientDone := make(chan struct{})
	t.Cleanup(func() {
		releaseRefresh()
		cancel()
		select {
		case <-clientDone:
		case <-time.After(3 * time.Second):
			t.Error("refresh fixture client did not stop")
		}
	})
	go func() {
		defer close(clientDone)
		response, err := f.gateway.Client().Do(request)
		if err != nil {
			result <- relayResult{err: err}
			return
		}
		data, readErr := io.ReadAll(response.Body)
		closeErr := response.Body.Close()
		if readErr == nil {
			readErr = closeErr
		}
		result <- relayResult{status: response.StatusCode, body: string(data), err: readErr}
	}()
	var post occupancy
	select {
	case post = <-tokenPosts:
	case finished := <-result:
		require.FailNow(t, "relay finished without a real token exchange", "status=%d body=%s err=%v", finished.status, finished.body, finished.err)
	case <-ctx.Done():
		require.FailNow(t, "real token exchange did not reach the TLS endpoint", "%v", ctx.Err())
	}
	assert.EqualValues(t, 1, generationCalls.Load(), "the token response is held before the second generation")
	assert.Zero(t, post.active, "the previous physical generation has ended before refresh")
	if assert.NotNil(t, post.sample.Current, "an unavailable sample is not zero") {
		assert.Zero(t, *post.sample.Current, "refresh must not retain a generation lease")
	}
	releaseRefresh()
	var finished relayResult
	select {
	case finished = <-result:
	case <-ctx.Done():
		require.FailNow(t, "refreshed relay request did not finish", "%v", ctx.Err())
	}
	require.NoError(t, finished.err)
	select {
	case <-f.finished:
	case <-ctx.Done():
		require.FailNow(t, "refreshed gateway handler did not finish", "%v", ctx.Err())
	}
	status, response := finished.status, finished.body
	require.Equal(t, http.StatusOK, status, response)
	assert.EqualValues(t, 2, generationCalls.Load(), "one received 401 consumes the only generation retry")
	assert.EqualValues(t, 1, tokenCalls.Load(), "the real rotating refresh grant is exchanged once")
	require.Len(t, connects, 1)
	assert.Equal(t, wantHost+":443", <-connects)
	assert.Empty(t, tokenPosts, "no second refresh token POST is permitted")
	require.Len(t, f.calls, 2)
	require.Len(t, generations, 2)
	for index, wantAccess := range []string{oldAccess, rotatedAccess} {
		wire, observed := <-f.calls, <-generations
		require.NoError(t, wire.err)
		require.NoError(t, observed.err)
		assert.Equal(t, http.MethodPost, wire.method)
		assert.Equal(t, wantPath, wire.path)
		assert.Empty(t, wire.query)
		assert.Equal(t, "Bearer "+wantAccess, wire.headers.Get("Authorization"))
		assert.NotContains(t, string(wire.body), oldRefresh)
		assert.NotContains(t, string(wire.body), rotatedRefresh)
		assert.NotContains(t, string(wire.body), idToken)
		if platform == "openai" {
			var converted map[string]common.RawMessage
			require.NoError(t, common.Unmarshal(wire.body, &converted))
			assert.JSONEq(t, `false`, string(converted["store"]))
			assert.JSONEq(t, `""`, string(converted["instructions"]))
			assert.NotContains(t, converted, "max_output_tokens")
		} else {
			assert.Contains(t, strings.Split(wire.headers.Get("anthropic-beta"), ","), "oauth-2025-04-20")
			assert.Contains(t, string(wire.body), "You are Claude Code, Anthropic's official CLI for Claude.")
		}
		assert.Equal(t, wantAccess, observed.access, "generation uses the encrypted durable winner, not an unpersisted token reply")
		assert.Equal(t, int32(1), observed.active)
		assert.Equal(t, 99999, wire.wallet, "attempt %d retains the single request-wide reservation", index)
		assert.Equal(t, 2999, wire.token)
		assert.Empty(t, wire.headers.Get("X-Api-Key"))
		assert.Empty(t, wire.headers.Get("Cookie"))
		if platform == "openai" {
			assert.Equal(t, accountID, wire.headers.Get("Chatgpt-Account-Id"))
		} else {
			assert.Empty(t, wire.headers.Get("Chatgpt-Account-Id"))
		}
		headers, err := common.Marshal(wire.headers)
		require.NoError(t, err)
		for _, secret := range []string{oldRefresh, rotatedRefresh, idToken, selected.Credentials, observed.envelope, f.token.Key} {
			assert.NotContains(t, string(headers)+string(wire.body)+wire.query, secret)
		}
		if index == 0 {
			assert.Equal(t, selected.Credentials, observed.envelope)
		} else {
			assert.NotEqual(t, selected.Credentials, observed.envelope)
		}
	}
	assert.Zero(t, generationActive.Load())
	sample := service.ReadChannelConcurrency(t.Context(), []int{f.channel.Id})[f.channel.Id]
	if assert.NotNil(t, sample.Current, "an unavailable sample is not zero") {
		assert.Zero(t, *sample.Current)
	}
	require.Len(t, f.originals, 1)
	assert.Equal(t, body, string(<-f.originals), "refresh does not mutate reusable client input")
	f.assertAccounting(t, 1, 1)
	var user model.User
	require.NoError(t, f.db.First(&user, f.user.Id).Error)
	assert.Equal(t, 1, user.RequestCount)
	var channel model.Channel
	require.NoError(t, f.db.First(&channel, f.channel.Id).Error)
	assert.EqualValues(t, 1, channel.UsedQuota)
	assert.Empty(t, channel.Key, "Account rotation never writes the legacy channel credential")
	assert.Equal(t, common.ChannelStatusEnabled, channel.Status)
	stored, err := model.GetAccount(t.Context(), selected.Id)
	require.NoError(t, err)
	assert.NotEqual(t, selected.Credentials, stored.Credentials)
	assert.True(t, strings.HasPrefix(stored.Credentials, "v1:"))
	assert.Equal(t, "active", stored.Status)
	assert.True(t, stored.Schedulable)
	values, err := stored.OpenCredentials()
	require.NoError(t, err)
	assert.JSONEq(t, `"`+rotatedAccess+`"`, string(values["access_token"]))
	assert.JSONEq(t, `"`+rotatedRefresh+`"`, string(values["refresh_token"]))
	assert.JSONEq(t, `"`+idToken+`"`, string(values["id_token"]))
	assert.JSONEq(t, `"`+accountID+`"`, string(values["account_id"]))
	assert.NotContains(t, values, "_new_api_refresh", "a completed exchange clears its durable pending intent")
	var expiresAt string
	require.NoError(t, common.Unmarshal(values["expires_at"], &expiresAt))
	expires, err := time.Parse(time.RFC3339, expiresAt)
	require.NoError(t, err)
	assert.Greater(t, expires.Unix(), time.Now().Add(time.Hour).Unix())
	assert.LessOrEqual(t, expires.Unix(), time.Now().Add(2*time.Hour).Unix())
	var logs []model.Log
	require.NoError(t, f.logDB.Where("token_id = ?", f.token.Id).Find(&logs).Error)
	encodedLogs, err := common.Marshal(logs)
	require.NoError(t, err)
	secretValues := []string{oldAccess, rotatedAccess, oldRefresh, rotatedRefresh, idToken, f.token.Key}
	for _, secret := range secretValues {
		assert.NotContains(t, stored.Credentials, secret, "encrypted storage contains no plaintext credential")
		assert.NotContains(t, response, secret)
		assert.NotContains(t, string(encodedLogs), secret)
	}
	for _, envelope := range []string{selected.Credentials, stored.Credentials} {
		assert.NotContains(t, response, envelope)
		assert.NotContains(t, string(encodedLogs), envelope)
	}
}

// All TLS and CONNECT traffic stays on loopback, while the real service client
// still verifies the fixed provider host against this child's private root.
func newAccountPoolRefreshNetwork(t *testing.T, tokenHandler http.Handler) (string, <-chan string, func()) {
	t.Helper()
	now := time.Now()
	rootKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	rootTemplate := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "account-pool-refresh-test-root"},
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(24 * time.Hour), IsCA: true, BasicConstraintsValid: true,
		KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageCRLSign}
	rootDER, err := x509.CreateCertificate(rand.Reader, rootTemplate, rootTemplate, &rootKey.PublicKey, rootKey)
	require.NoError(t, err)
	root, err := x509.ParseCertificate(rootDER)
	require.NoError(t, err)
	roots := x509.NewCertPool()
	roots.AddCert(root)
	// Exactly once per child, before httptest/service clients or environment
	// proxy access. GODEBUG forces this pool even on hosts with system roots.
	x509.SetFallbackRoots(roots)
	leafKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	leafTemplate := &x509.Certificate{SerialNumber: big.NewInt(2), DNSNames: []string{"platform.claude.com", "auth.openai.com"},
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(12 * time.Hour), BasicConstraintsValid: true,
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	leafDER, err := x509.CreateCertificate(rand.Reader, leafTemplate, root, &leafKey.PublicKey, rootKey)
	require.NoError(t, err)
	tokens := httptest.NewUnstartedServer(tokenHandler)
	tokens.TLS = &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{{Certificate: [][]byte{leafDER, rootDER}, PrivateKey: leafKey}}}
	tokens.StartTLS()
	t.Cleanup(tokens.Close)
	connects := make(chan string, 16)
	var mutex sync.Mutex
	var handlers sync.WaitGroup
	connections := make(map[net.Conn]struct{})
	closing := false
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mutex.Lock()
		if closing {
			mutex.Unlock()
			http.Error(w, "fixture closed", http.StatusServiceUnavailable)
			return
		}
		handlers.Add(1)
		mutex.Unlock()
		defer handlers.Done()
		if r.Method != http.MethodConnect || r.Host != "platform.claude.com:443" && r.Host != "auth.openai.com:443" {
			t.Errorf("unexpected refresh proxy destination: %s %s", r.Method, r.Host)
			http.Error(w, "destination denied", http.StatusForbidden)
			return
		}
		connects <- r.Host
		backend, err := (&net.Dialer{Timeout: 3 * time.Second}).DialContext(r.Context(), "tcp", tokens.Listener.Addr().String())
		if !assert.NoError(t, err) {
			http.Error(w, "fixture listener unavailable", http.StatusBadGateway)
			return
		}
		defer backend.Close()
		client, buffered, err := w.(http.Hijacker).Hijack()
		if !assert.NoError(t, err) {
			return
		}
		defer client.Close()
		mutex.Lock()
		if closing {
			mutex.Unlock()
			return
		}
		connections[client], connections[backend] = struct{}{}, struct{}{}
		mutex.Unlock()
		defer func() {
			mutex.Lock()
			delete(connections, client)
			delete(connections, backend)
			mutex.Unlock()
		}()
		if _, err := buffered.WriteString("HTTP/1.1 200 Connection Established\r\n\r\n"); !assert.NoError(t, err) {
			return
		}
		if !assert.NoError(t, buffered.Flush()) {
			return
		}
		copied := make(chan struct{})
		go func() {
			_, _ = io.Copy(backend, buffered.Reader)
			_ = backend.Close()
			_ = client.Close()
			close(copied)
		}()
		_, _ = io.Copy(client, backend)
		_ = backend.Close()
		_ = client.Close()
		<-copied
	}))
	closeNetwork := sync.OnceFunc(func() {
		mutex.Lock()
		closing = true
		for connection := range connections {
			_ = connection.Close()
		}
		mutex.Unlock()
		proxy.CloseClientConnections()
		proxy.Close()
		handlers.Wait()
		tokens.CloseClientConnections()
		tokens.Close()
	})
	t.Cleanup(closeNetwork)
	return proxy.URL, connects, closeNetwork
}
