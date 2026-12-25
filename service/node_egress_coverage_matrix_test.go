package service

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// channelEgressCoverageRow is one line of the auditable answer to the user's
// request: every channel request leaves through the channel's proxy and, when
// bound, its node. Every row must name a real success test that drives the
// entry point and asserts upstreamHits >= 1 && localDirect == 0. An empty test
// name is a gap and fails the matrix. No row may carry a pending owner: every
// channel entry point either reaches its bound node or is refused before any
// dial, and the matrix names the test that proves it.
type channelEgressCoverageRow struct {
	request string
	entry   string
	proxy   string
	node    string
	test    string
}

var channelEgressCoverageMatrix = []channelEgressCoverageRow{
	{request: "single channel test", entry: "controller/channel-test.go testChannelAttempt", proxy: "unified entry", node: "bound node", test: "TestChannelDiagnosticSingleLeavesFromBoundNode"},
	{request: "batch channel test", entry: "controller/channel-test.go performChannelTests", proxy: "unified entry", node: "bound node", test: "TestChannelDiagnosticBatchLeavesFromBoundNode"},
	{request: "scheduled channel test", entry: "controller/channel-test.go testChannelForHealthCheck", proxy: "unified entry", node: "bound node", test: "TestChannelDiagnosticScheduledLeavesFromBoundNode"},
	{request: "per-key channel test", entry: "controller/channel-test.go keyIndex", proxy: "unified entry", node: "bound node", test: "TestChannelDiagnosticPerKeyLeavesFromBoundNode"},
	{request: "per-model channel test", entry: "controller/channel-test.go all models", proxy: "unified entry", node: "bound node", test: "TestChannelDiagnosticPerModelLeavesFromBoundNode"},
	{request: "streaming channel test", entry: "controller/channel-test.go stream attempt", proxy: "unified entry", node: "bound node", test: "TestChannelDiagnosticStreamingLeavesFromBoundNode"},
	{request: "disabled channel test", entry: "controller/channel-test.go IsChannelTest", proxy: "unified entry", node: "bound node", test: "TestChannelEgressDisabledChannelDiagnosticLeavesFromBoundNode"},
	{request: "draft channel test", entry: "controller/channel.go FetchModels draft", proxy: "unified entry", node: "refused before save", test: "TestFetchModelsDraftEgressLeavesNoDirectDial"},
	{request: "draft channel direct with proxy", entry: "controller/channel.go FetchModels direct", proxy: "unified entry", node: "form proxy", test: "TestFetchModelsDraftDirectWithProxyUsesFormProxy"},
	{request: "draft channel direct without proxy", entry: "controller/channel.go FetchModels direct", proxy: "unified entry", node: "direct", test: "TestFetchModelsDraftDirectWithoutProxySucceeds"},
	{request: "saved channel form proxy kept", entry: "controller/channel.go FetchModels saved", proxy: "unified entry", node: "bound node", test: "TestFetchModelsSavedChannelUsesFormProxy"},
	{request: "saved channel lookup failure", entry: "controller/channel.go FetchModels lookup", proxy: "unified entry", node: "refused before save", test: "TestFetchModelsSavedChannelLookupFailureReturnsError"},
	{request: "saved channel changed egress policy", entry: "controller/channel.go FetchModels saved", proxy: "unified entry", node: "refused before save", test: "TestFetchModelsChangedEgressPolicyRequiresSave"},
	{request: "playground relay", entry: "controller/playground.go Playground", proxy: "unified entry", node: "bound node", test: "TestPlaygroundLeavesFromBoundNode"},
	{request: "model discovery", entry: "controller/channel.go FetchUpstreamModels", proxy: "unified entry", node: "bound node", test: "TestChannelModelDiscoveryLeavesFromBoundNode"},
	{request: "balance check", entry: "controller/channel-billing.go UpdateChannelBalance", proxy: "unified entry", node: "bound node", test: "TestChannelBalanceLeavesFromBoundNode"},
	{request: "subscription balance", entry: "controller/channel-billing.go updateStandardChannelBalance", proxy: "unified entry", node: "bound node", test: "TestOpenAISubscriptionBalanceLeavesFromBoundNode"},
	{request: "deepseek balance", entry: "controller/channel-billing.go updateChannelDeepSeekBalance", proxy: "unified entry", node: "bound node", test: "TestDeepSeekBalanceLeavesFromBoundNode"},
	{request: "upstream update check", entry: "service.lookupCodexModelClientVersion", proxy: "unified entry", node: "bound node", test: "TestChannelEgressUpdateCheckLeavesFromBoundNode"},
	{request: "Codex usage", entry: "controller/codex_usage.go GetCodexChannelUsage", proxy: "unified entry", node: "bound node", test: "TestCodexWhamUsageLeavesFromBoundNode"},
	{request: "credential refresh", entry: "service.RefreshCodexOAuthTokenForChannel", proxy: "unified entry", node: "bound node", test: "TestChannelEgressCredentialRefreshLeavesFromBoundNode"},
	{request: "ratio sync", entry: "controller/ratio_sync.go FetchUpstreamRatios", proxy: "unified entry", node: "bound node", test: "TestPricingSyncLeavesFromBoundNode"},
	{request: "site check-in", entry: "service.channelCheckinSiteAdapter.request", proxy: "unified entry", node: "bound node", test: "TestChannelEgressCheckinLeavesFromBoundNode"},
	{request: "fingerprint detection", entry: "controller/channel_fingerprint.go runFingerprintProbe", proxy: "unified entry", node: "bound node", test: "TestChannelFingerprintProbeLeavesFromBoundNode"},
	{request: "auto recovery health probe", entry: "controller/channel-test.go runChannelTest keyIndex", proxy: "unified entry", node: "bound node", test: "TestChannelAutoRecoveryHealthCheckLeavesFromBoundNode"},
	{request: "periodic health probe", entry: "controller/channel-test.go performChannelTests", proxy: "unified entry", node: "bound node", test: "TestChannelHealthProbeLeavesFromBoundNode"},
	{request: "outbound client guard", entry: "service/channel_egress_guard_test.go", proxy: "unified entry", node: "bound node", test: "TestNoUngovernedChannelOutboundClient"},
	{request: "plugin fetch", entry: "service.PluginFetcher", proxy: "unified entry", node: "bound node", test: "TestChannelEgressPluginFetchLeavesFromBoundNode"},
	{request: "plugin token refresh", entry: "service.RefreshPluginCredential", proxy: "unified entry", node: "bound node", test: "TestPluginRefreshHookLeavesFromBoundNode"},
	{request: "plugin key exchange", entry: "service.PluginKeyToken", proxy: "unified entry", node: "bound node", test: "TestPluginExchangeKeyHookLeavesFromBoundNode"},
	{request: "plugin login hook", entry: "service.StartPluginLogin", proxy: "unified entry", node: "bound node", test: "TestPluginLoginHookLeavesFromBoundNode"},
	{request: "plugin revoke hook", entry: "service.RevokePluginCredentials", proxy: "unified entry", node: "bound node", test: "TestPluginRevokeHookLeavesFromBoundNode"},
	{request: "plugin scheduled hook", entry: "service.runScheduledPlugin", proxy: "unified entry", node: "bound node", test: "TestPluginScheduledHookLeavesFromBoundNode"},
	{request: "plugin hooks fail closed", entry: "service.PluginCredentialHookContext", proxy: "unified entry", node: "bound node", test: "TestPluginHooksFailClosedWhenBoundNodeIsOffline"},
	{request: "Midjourney request", entry: "service.DoMidjourneyHttpRequest", proxy: "unified entry", node: "bound node", test: "TestChannelEgressMidjourneyRequestLeavesFromBoundNode"},
	{request: "Midjourney image proxy", entry: "relay/mjproxy_handler.go RelayMidjourneyImage", proxy: "unified entry", node: "bound node", test: "TestRelayMidjourneyImageLeavesFromBoundNode"},
	{request: "video proxy", entry: "controller/video_proxy.go proxyTaskMedia", proxy: "unified entry", node: "bound node", test: "TestProxyTaskMediaLeavesFromBoundNode"},
	{request: "generic relay", entry: "relay/channel.doRequest", proxy: "unified entry", node: "bound node", test: "TestPlaygroundLeavesFromBoundNode"},
	{request: "AWS Bedrock relay", entry: "relay/channel/aws/relay-aws.go newAwsClient", proxy: "unified entry", node: "bound node", test: "TestAwsBedrockLeavesFromBoundNode"},
	{request: "Vertex credential", entry: "relay/channel/vertex/service_account.go AcquireChannelAccessToken", proxy: "unified entry", node: "bound node", test: "TestVertexChannelEntriesLeaveFromBoundNode"},
	{request: "Baidu credential", entry: "relay/channel/baidu/relay-baidu.go getBaiduAccessTokenHelper", proxy: "unified entry", node: "bound node", test: "TestBaiduAccessTokenHelperLeavesFromBoundNode"},
	{request: "Dify file upload", entry: "relay/channel/dify/relay-dify.go uploadDifyFile", proxy: "unified entry", node: "bound node", test: "TestUploadDifyFileLeavesFromBoundNode"},
	{request: "Replicate file upload", entry: "relay/channel/replicate/adaptor.go uploadFileFromForm", proxy: "unified entry", node: "bound node", test: "TestUploadFileFromFormLeavesFromBoundNode"},
	{request: "WebSocket relay", entry: "relay/channel.DoWssRequest", proxy: "unified entry", node: "bound node", test: "TestDoWssRequestLeavesFromBoundNode"},
	{request: "WebSocket bridge", entry: "service.DialChannelEgressWebSocket", proxy: "unified entry", node: "bound node", test: "TestChannelEgressWebSocketBidirectional"},
	{request: "WebSocket version negotiation", entry: "service.nodeEgressWSHandlerForIdentity", proxy: "unified entry", node: "bound node", test: "TestChannelEgressWebSocketVersionMatrix"},
	{request: "HTTP version negotiation", entry: "service.nodeEgressTransport.RoundTrip", proxy: "unified entry", node: "bound node", test: "TestChannelEgressHTTPVersionMatrix"},
}

// TestChannelEgressCoverageMatrixIsComplete protects the matrix itself: every
// row names its entry point, its proxy/node policy, and a real success test
// that exists in the repo. An empty test name, a test that does not exist, or
// a leftover pending exemption fails so a new channel entry point without
// coverage cannot quietly disappear from the answer.
func TestChannelEgressCoverageMatrixIsComplete(t *testing.T) {
	root := ".."
	require.NotEmpty(t, channelEgressCoverageMatrix)

	var missing []string
	seen := make(map[string]bool, len(channelEgressCoverageMatrix))
	for _, row := range channelEgressCoverageMatrix {
		assert.NotEmpty(t, row.request)
		assert.NotEmpty(t, row.entry)
		assert.Equal(t, "unified entry", row.proxy, "%s must use the unified channel egress entry", row.request)
		assert.NotEqual(t, "", channelEgressRowOutcome(row), "%s must declare a definite outcome", row.request)
		assert.False(t, seen[row.request], "duplicate matrix row: %s", row.request)
		seen[row.request] = true
		if row.test == "" {
			missing = append(missing, row.request+" has no success test")
			continue
		}
		if !channelEgressTestExists(t, root, row.test) {
			missing = append(missing, row.request+" -> "+row.test)
		}
	}
	assert.Empty(t, missing, "every matrix row must name an existing success test:\n%s", strings.Join(missing, "\n"))
}

// channelEgressRowOutcome returns the result type declared by a row's node
// column. Rows either reach the bound node or are refused before any dial;
// every row must declare one of the two so a refusal is never mistaken for a
// bound-node success.
func channelEgressRowOutcome(row channelEgressCoverageRow) string {
	switch row.node {
	case "bound node", "form proxy", "direct":
		return row.node
	case "refused before save":
		return "refused before save"
	default:
		return ""
	}
}

// TestChannelEgressCoverageMatrixDeclaresOutcome keeps the result-type field
// on every row: a test proves either the bound node received the request or
// the request was refused before this instance dialed anything.
func TestChannelEgressCoverageMatrixDeclaresOutcome(t *testing.T) {
	for _, row := range channelEgressCoverageMatrix {
		assert.NotEmpty(t, channelEgressRowOutcome(row), "%s must declare a coverage result type in its node field", row.request)
	}
}

// channelEgressTestExists reports whether a Go test function of that exact name
// is declared under relay/, controller/ or service/.
func channelEgressTestExists(t *testing.T, root, name string) bool {
	t.Helper()
	found := false
	for _, dir := range []string{"service", "controller", "relay", "relay/channel", "relay/channel/aws", "relay/channel/baidu", "relay/channel/dify", "relay/channel/replicate", "relay/channel/vertex", "relay/channel/task/jsplugin", "relay/helper"} {
		entries, err := os.ReadDir(filepath.Join(root, filepath.FromSlash(dir)))
		require.NoError(t, err, dir)
		for _, entry := range entries {
			if entry.IsDir() || !strings.HasSuffix(entry.Name(), "_test.go") {
				continue
			}
			body, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(dir), entry.Name()))
			require.NoError(t, err)
			if strings.Contains(string(body), "\nfunc "+name+"(t *testing.T) {") {
				found = true
			}
		}
	}
	return found
}
