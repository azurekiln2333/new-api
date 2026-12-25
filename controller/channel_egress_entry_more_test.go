package controller

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/internal/egresstest"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/lmfp"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestChannelFingerprintProbeLeavesFromBoundNode drives the fingerprint
// detection entry (runFingerprintProbe -> runChannelTest) through a healthy
// bound node.
func TestChannelFingerprintProbeLeavesFromBoundNode(t *testing.T) {
	userID := setupChannelDiagnosticRequests(t)
	fixture := egresstest.SetupEntryFixture(t, egresstest.EntryOptions{KeepDatabase: true, Models: "gpt-4.1"})
	fixture.SetReplyFunc(channelEgressEntryReply)

	channel, err := model.GetChannelById(fixture.Channel.Id, true)
	require.NoError(t, err)
	result, err := runFingerprintProbe(t.Context(), channel, userID, "gpt-4.1", "openai",
		lmfp.Challenge{Prompt: "12 34 56"}, 32, service.FingerprintKeySelection{Index: -1})
	require.NoError(t, err)
	assert.Equal(t, "12 34 56", result.Text)
	fixture.RequireEgressSuccess()
}

// TestChannelAutoRecoveryHealthCheckLeavesFromBoundNode drives the automatic
// recovery health-check entry: a manually disabled channel with a disabled key
// is probed by a per-key diagnostic, and a successful reply restores it through
// the bound node.
func TestChannelAutoRecoveryHealthCheckLeavesFromBoundNode(t *testing.T) {
	userID := setupChannelDiagnosticRequests(t)
	fixture := egresstest.SetupEntryFixture(t, egresstest.EntryOptions{
		KeepDatabase: true,
		Models:       "gpt-4.1", Status: common.ChannelStatusManuallyDisabled, MultiKey: true,
	})
	fixture.SetReplyFunc(channelEgressEntryReply)

	channel, err := model.GetChannelById(fixture.Channel.Id, true)
	require.NoError(t, err)
	_, err = model.UpdateChannelStatusAtomic(channel.Id, common.ChannelStatusManuallyDisabled, "egress recovery fixture")
	require.NoError(t, err)
	require.NoError(t, service.PublishNodeEgressRuntimeSnapshot(t.Context()))
	result := runChannelTest(t.Context(), channel, channelTestSpec{
		userID: userID, model: "gpt-4.1", endpoint: "openai", keyIndex: 0,
	})
	require.NoError(t, result.localErr)
	require.Nil(t, result.newAPIError)
	fixture.RequireEgressSuccess()
}

// TestChannelHealthProbeLeavesFromBoundNode drives the periodic health probe
// entry (performChannelTests with allowDisable=true) through a healthy bound
// node.
func TestChannelHealthProbeLeavesFromBoundNode(t *testing.T) {
	userID := setupChannelDiagnosticRequests(t)
	fixture := egresstest.SetupEntryFixture(t, egresstest.EntryOptions{KeepDatabase: true, Models: "gpt-4.1"})
	fixture.SetReplyFunc(channelEgressEntryReply)

	channel, err := model.GetChannelById(fixture.Channel.Id, true)
	require.NoError(t, err)
	summary := performChannelTests(t.Context(), []*model.Channel{channel}, userID, true, 1, nil)
	assert.Equal(t, 1, summary.Succeeded)
	fixture.RequireEgressSuccess()
}

// TestOpenAISubscriptionBalanceLeavesFromBoundNode drives the standard OpenAI
// balance detail entry (UpdateChannelBalance) through a healthy bound node.
func TestOpenAISubscriptionBalanceLeavesFromBoundNode(t *testing.T) {
	setupChannelCreateTest(t)
	service.InitHttpClient()
	fixture := egresstest.SetupEntryFixture(t, egresstest.EntryOptions{KeepDatabase: true})
	fixture.SetReplyFunc(func(req *http.Request) string {
		if req.URL.Path == "/v1/dashboard/billing/subscription" {
			return `{"hard_limit_usd":12.5,"has_payment_method":true}`
		}
		return `{"total_usage":0}`
	})

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Params = gin.Params{{Key: "id", Value: strconv.Itoa(fixture.Channel.Id)}}
	c.Request = httptest.NewRequest(http.MethodPost, "/api/channel/update_balance", nil)
	UpdateChannelBalance(c)
	assert.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	assert.Contains(t, recorder.Body.String(), `"success":true`)
	fixture.RequireEgressSuccess()
}

// TestDeepSeekBalanceLeavesFromBoundNode drives a provider-specific balance
// entry (updateChannelDeepSeekBalance) through a healthy bound node.
func TestDeepSeekBalanceLeavesFromBoundNode(t *testing.T) {
	setupChannelCreateTest(t)
	service.InitHttpClient()
	fixture := egresstest.SetupEntryFixture(t, egresstest.EntryOptions{
		KeepDatabase: true,
		ChannelType:  constant.ChannelTypeDeepSeek, BaseURL: "https://api.deepseek.com", Key: "ds-test-key",
	})
	fixture.SetReply(`{"balance_infos":[{"currency":"USD","total_balance":"7.25"}]}`)

	channel, err := model.GetChannelById(fixture.Channel.Id, true)
	require.NoError(t, err)
	balance, err := updateChannelDeepSeekBalance(t.Context(), channel)
	require.NoError(t, err)
	assert.InDelta(t, 7.25, balance, 0.001)
	fixture.RequireEgressSuccess()
}
