package controller

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/internal/egresstest"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Every test in this file drives a real controller entry point of a saved
// channel bound to a healthy egress node and asserts the contract the user
// asked for: the bound node receives the request and reaches upstream, and this
// instance makes no direct dial.

const channelEgressEntryModel = "gpt-4.1"

// channelEgressEntryReply answers a chat completion for the running model, and
// a plain success for management calls.
func channelEgressEntryReply(request *http.Request) string {
	if strings.Contains(request.URL.Path, "chat/completions") {
		return channelDiagnosticChatReply
	}
	return `{"ok":true}`
}

func channelEgressEntryStreamReply(*http.Request) string {
	return `data: {"id":"chatcmpl-test","object":"chat.completion.chunk","model":"gpt-4.1","choices":[{"index":0,"delta":{"role":"assistant","content":"12 34 56"},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15}}` + "\n\ndata: [DONE]\n\n"
}

// TestChannelDiagnosticSingleLeavesFromBoundNode drives the single-channel test
// entry (controller.TestChannel's attempt) through a healthy bound node.
func TestChannelDiagnosticSingleLeavesFromBoundNode(t *testing.T) {
	userID := setupChannelDiagnosticRequests(t)
	fixture := egresstest.SetupEntryFixture(t, egresstest.EntryOptions{Models: channelEgressEntryModel})
	fixture.SetReplyFunc(channelEgressEntryReply)

	stored, err := model.GetChannelById(fixture.Channel.Id, true)
	require.NoError(t, err)
	result := testChannel(t.Context(), stored, userID, channelEgressEntryModel, "openai", false, -1)
	require.NoError(t, result.localErr)
	require.Nil(t, result.newAPIError)
	fixture.RequireEgressSuccess()
}

// TestChannelDiagnosticBatchLeavesFromBoundNode drives the batch test entry
// (performChannelTests) through a healthy bound node.
func TestChannelDiagnosticBatchLeavesFromBoundNode(t *testing.T) {
	userID := setupChannelDiagnosticRequests(t)
	fixture := egresstest.SetupEntryFixture(t, egresstest.EntryOptions{Models: channelEgressEntryModel})
	fixture.SetReplyFunc(channelEgressEntryReply)

	stored, err := model.GetChannelById(fixture.Channel.Id, true)
	require.NoError(t, err)
	summary := performChannelTests(t.Context(), []*model.Channel{stored}, userID, false, 1, nil)
	assert.Equal(t, 1, summary.Succeeded, "the batch test must reach the bound node's upstream")
	fixture.RequireEgressSuccess()
}

// TestChannelDiagnosticScheduledLeavesFromBoundNode drives the scheduled health
// test entry (testChannelForHealthCheck) through a healthy bound node.
func TestChannelDiagnosticScheduledLeavesFromBoundNode(t *testing.T) {
	userID := setupChannelDiagnosticRequests(t)
	fixture := egresstest.SetupEntryFixture(t, egresstest.EntryOptions{Models: channelEgressEntryModel})
	fixture.SetReplyFunc(channelEgressEntryReply)

	stored, err := model.GetChannelById(fixture.Channel.Id, true)
	require.NoError(t, err)
	summary := testChannelForHealthCheck(t.Context(), stored, userID, false, 10000)
	assert.Equal(t, 1, summary.Succeeded, "the scheduled health test must reach the bound node's upstream")
	fixture.RequireEgressSuccess()
}

// TestChannelDiagnosticPerKeyLeavesFromBoundNode drives the per-key test entry
// (channelTestSpec.keyIndex on a multi-key channel) through a healthy bound node.
func TestChannelDiagnosticPerKeyLeavesFromBoundNode(t *testing.T) {
	userID := setupChannelDiagnosticRequests(t)
	fixture := egresstest.SetupEntryFixture(t, egresstest.EntryOptions{Models: channelEgressEntryModel, MultiKey: true})
	fixture.SetReplyFunc(channelEgressEntryReply)

	stored, err := model.GetChannelById(fixture.Channel.Id, true)
	require.NoError(t, err)
	result := runChannelTest(t.Context(), stored, channelTestSpec{
		userID: userID, model: channelEgressEntryModel, endpoint: "openai", keyIndex: 0,
	})
	require.NoError(t, result.localErr)
	require.Nil(t, result.newAPIError)
	fixture.RequireEgressSuccess()
}

// TestChannelDiagnosticPerModelLeavesFromBoundNode drives the per-model test
// entry (no named model, all configured models) through a healthy bound node.
func TestChannelDiagnosticPerModelLeavesFromBoundNode(t *testing.T) {
	userID := setupChannelDiagnosticRequests(t)
	fixture := egresstest.SetupEntryFixture(t, egresstest.EntryOptions{Models: channelEgressEntryModel})
	fixture.SetReplyFunc(channelEgressEntryReply)

	stored, err := model.GetChannelById(fixture.Channel.Id, true)
	require.NoError(t, err)
	result := runChannelTest(t.Context(), stored, channelTestSpec{userID: userID, endpoint: "openai", keyIndex: -1})
	require.NoError(t, result.localErr)
	require.Nil(t, result.newAPIError)
	fixture.RequireEgressSuccess()
}

// TestChannelDiagnosticStreamingLeavesFromBoundNode drives the streaming test
// entry (channelTestSpec.stream) through a healthy bound node.
func TestChannelDiagnosticStreamingLeavesFromBoundNode(t *testing.T) {
	previousTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = previousTimeout })
	userID := setupChannelDiagnosticRequests(t)
	fixture := egresstest.SetupEntryFixture(t, egresstest.EntryOptions{Models: channelEgressEntryModel})
	fixture.SetReplyFunc(func(request *http.Request) string { return channelEgressEntryStreamReply(request) })

	stored, err := model.GetChannelById(fixture.Channel.Id, true)
	require.NoError(t, err)
	result := runChannelTest(t.Context(), stored, channelTestSpec{
		userID: userID, model: channelEgressEntryModel, endpoint: "openai", stream: true, keyIndex: -1,
	})
	require.NoError(t, result.localErr)
	require.Nil(t, result.newAPIError)
	fixture.RequireEgressSuccess()
}

// TestPlaygroundLeavesFromBoundNode drives the real Playground relay entry
// through a healthy bound node.
func TestPlaygroundLeavesFromBoundNode(t *testing.T) {
	rootID := setupPlaygroundEgressFixture(t)
	fixture := egresstest.SetupEntryFixture(t, egresstest.EntryOptions{
		Models: channelEgressEntryModel, ChannelName: "pg-egress-bound", Key: "egress-bound-key",
	})
	fixture.SetReplyFunc(channelEgressEntryReply)

	requestBody, err := common.Marshal(map[string]any{
		"model": channelEgressEntryModel, "group": "default", "channel_id": fixture.Channel.Id, "stream": false,
		"messages": []dto.Message{{Role: "user", Content: "hello"}},
	})
	require.NoError(t, err)
	router := gin.New()
	router.POST("/pg/chat/completions", middleware.BodyStorageCleanup(), func(c *gin.Context) {
		c.Set("id", rootID)
		c.Set("role", common.RoleRootUser)
		c.Set("group", "default")
		common.SetContextKey(c, constant.ContextKeyUserSetting, dto.UserSetting{Language: "en"})
		c.Next()
	}, middleware.Distribute(), Playground)
	request := httptest.NewRequest(http.MethodPost, "/pg/chat/completions", bytes.NewReader(requestBody))
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	router.ServeHTTP(response, request)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	assert.Contains(t, response.Body.String(), "12 34 56")
	fixture.RequireEgressSuccess()
}

// TestChannelModelDiscoveryLeavesFromBoundNode drives the console model-list
// entry (FetchUpstreamModels) through a healthy bound node.
func TestChannelModelDiscoveryLeavesFromBoundNode(t *testing.T) {
	setupChannelCreateTest(t)
	service.InitHttpClient()
	fixture := egresstest.SetupEntryFixture(t, egresstest.EntryOptions{})
	fixture.SetReply(`{"data":[{"id":"gpt-4o"}]}`)

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Params = gin.Params{{Key: "id", Value: fmt.Sprint(fixture.Channel.Id)}}
	c.Request = httptest.NewRequest(http.MethodGet, "/api/channel/fetch_models", nil)
	FetchUpstreamModels(c)
	assert.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	assert.Contains(t, recorder.Body.String(), "gpt-4o")
	fixture.RequireEgressSuccess()
}

// TestChannelBalanceLeavesFromBoundNode drives the balance entry
// (updateChannelBalanceContext, the query behind UpdateChannelBalance) through a
// healthy bound node.
func TestChannelBalanceLeavesFromBoundNode(t *testing.T) {
	setupChannelCreateTest(t)
	service.InitHttpClient()
	fixture := egresstest.SetupEntryFixture(t, egresstest.EntryOptions{})
	fixture.SetReplyFunc(func(req *http.Request) string {
		if strings.Contains(req.URL.Path, "billing/subscription") {
			return `{"hard_limit_usd":12.5,"has_payment_method":true}`
		}
		return `{"total_usage":0}`
	})

	channel, err := model.GetChannelById(fixture.Channel.Id, true)
	require.NoError(t, err)
	result, err := updateChannelBalanceContext(t.Context(), channel)
	require.NoError(t, err)
	assert.Equal(t, 12.5, result.Balance)
	fixture.RequireEgressSuccess()
}

// TestCodexWhamUsageLeavesFromBoundNode drives the Codex usage console entry
// (GetCodexChannelUsage) through a healthy bound node.
func TestCodexWhamUsageLeavesFromBoundNode(t *testing.T) {
	setupChannelCreateTest(t)
	service.InitHttpClient()
	key := `{"access_token":"access-token","account_id":"account-one"}`
	fixture := egresstest.SetupEntryFixture(t, egresstest.EntryOptions{
		ChannelType: constant.ChannelTypeCodex, BaseURL: "https://chatgpt.com", Key: key,
	})
	fixture.SetReply(`{"remaining":2}`)

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Params = gin.Params{{Key: "id", Value: fmt.Sprint(fixture.Channel.Id)}}
	c.Request = httptest.NewRequest(http.MethodGet, "/api/channel/wham", nil)
	GetCodexChannelUsage(c)
	assert.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	assert.Contains(t, recorder.Body.String(), `"upstream_status":200`, recorder.Body.String())
	fixture.RequireEgressSuccess()
}

// TestPricingSyncLeavesFromBoundNode drives the price-sync entry
// (FetchUpstreamRatios for a saved channel) through a healthy bound node.
func TestPricingSyncLeavesFromBoundNode(t *testing.T) {
	setupChannelCreateTest(t)
	service.InitHttpClient()
	fixture := egresstest.SetupEntryFixture(t, egresstest.EntryOptions{
		ChannelType: constant.ChannelTypeOpenRouter, BaseURL: "https://openrouter.ai", Key: "ratio-key",
	})
	fixture.SetReply(`{"data":[{"id":"vendor/model","pricing":{"prompt":"0.000001","completion":"0.000002"}}]}`)

	var response struct {
		Success bool `json:"success"`
		Data    struct {
			TestResults []dto.TestResult `json:"test_results"`
		} `json:"data"`
	}
	request := dto.UpstreamRequest{Upstreams: []dto.UpstreamDTO{
		{ID: fixture.Channel.Id, Name: "Saved", BaseURL: "https://openrouter.ai", Endpoint: "openrouter"},
	}}
	modelManagementRequest(t, FetchUpstreamRatios, http.MethodPost, "/api/ratio_sync/fetch", request, &response)
	require.Len(t, response.Data.TestResults, 1)
	assert.Equal(t, "success", response.Data.TestResults[0].Status, response.Data.TestResults[0].Error)
	fixture.RequireEgressSuccess()
}

// setupPlaygroundEgressFixture prepares a root account that can use the
// Playground, with self-use mode on and a funded quota.
func setupPlaygroundEgressFixture(t *testing.T) int {
	t.Helper()
	rootID := setupChannelCreateTest(t)
	require.NoError(t, model.DB.Model(&model.User{}).Where("id = ?", rootID).Updates(map[string]any{"quota": 1000000, "group": "default"}).Error)
	require.NoError(t, model.DB.AutoMigrate(&model.UserSubscription{}))
	previousSelfUse := operation_setting.SelfUseModeEnabled
	operation_setting.SelfUseModeEnabled = true
	t.Cleanup(func() { operation_setting.SelfUseModeEnabled = previousSelfUse })
	return rootID
}
