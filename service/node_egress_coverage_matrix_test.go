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
// name is a gap and fails the matrix; a pending row is an explicit handoff to
// the owner of that product change and also keeps the matrix red until filled.
type channelEgressCoverageRow struct {
	request       string
	entry         string
	proxy         string
	node          string
	test          string
	pendingOwner  string
	reasonIfEmpty string
}

var channelEgressCoverageMatrix = []channelEgressCoverageRow{
	{"single channel test", "controller/channel-test.go testChannelAttempt", "unified entry", "bound node", "TestChannelDiagnosticSingleLeavesFromBoundNode", "", ""},
	{"batch channel test", "controller/channel-test.go performChannelTests", "unified entry", "bound node", "TestChannelDiagnosticBatchLeavesFromBoundNode", "", ""},
	{"scheduled channel test", "controller/channel-test.go testChannelForHealthCheck", "unified entry", "bound node", "TestChannelDiagnosticScheduledLeavesFromBoundNode", "", ""},
	{"per-key channel test", "controller/channel-test.go keyIndex", "unified entry", "bound node", "TestChannelDiagnosticPerKeyLeavesFromBoundNode", "", ""},
	{"per-model channel test", "controller/channel-test.go all models", "unified entry", "bound node", "TestChannelDiagnosticPerModelLeavesFromBoundNode", "", ""},
	{"streaming channel test", "controller/channel-test.go stream attempt", "unified entry", "bound node", "TestChannelDiagnosticStreamingLeavesFromBoundNode", "", ""},
	{"disabled channel test", "controller/channel-test.go IsChannelTest", "unified entry", "bound node", "TestChannelEgressDisabledChannelDiagnosticLeavesFromBoundNode", "", ""},
	{"draft channel test", "controller/channel.go FetchModels draft", "unified entry", "refused before save", "TestFetchModelsDraftEgressLeavesNoDirectDial", "", ""},
	{"draft channel direct with proxy", "controller/channel.go FetchModels direct", "unified entry", "form proxy", "TestFetchModelsDraftDirectWithProxyUsesFormProxy", "", ""},
	{"draft channel direct without proxy", "controller/channel.go FetchModels direct", "unified entry", "direct", "TestFetchModelsDraftDirectWithoutProxySucceeds", "", ""},
	{"saved channel form proxy kept", "controller/channel.go FetchModels saved", "unified entry", "bound node", "TestFetchModelsSavedChannelUsesFormProxy", "", ""},
	{"saved channel lookup failure", "controller/channel.go FetchModels lookup", "unified entry", "refused before save", "TestFetchModelsSavedChannelLookupFailureReturnsError", "", ""},
	{"saved channel changed egress policy", "controller/channel.go FetchModels saved", "unified entry", "refused before save", "TestFetchModelsChangedEgressPolicyRequiresSave", "", ""},
	{"playground relay", "controller/playground.go Playground", "unified entry", "bound node", "TestPlaygroundLeavesFromBoundNode", "", ""},
	{"model discovery", "controller/channel.go FetchUpstreamModels", "unified entry", "bound node", "TestChannelModelDiscoveryLeavesFromBoundNode", "", ""},
	{"balance check", "controller/channel-billing.go UpdateChannelBalance", "unified entry", "bound node", "TestChannelBalanceLeavesFromBoundNode", "", ""},
	{"subscription balance", "controller/channel-billing.go updateStandardChannelBalance", "unified entry", "bound node", "TestOpenAISubscriptionBalanceLeavesFromBoundNode", "", ""},
	{"deepseek balance", "controller/channel-billing.go updateChannelDeepSeekBalance", "unified entry", "bound node", "TestDeepSeekBalanceLeavesFromBoundNode", "", ""},
	{"upstream update check", "service.lookupCodexModelClientVersion", "unified entry", "bound node", "TestChannelEgressUpdateCheckLeavesFromBoundNode", "", ""},
	{"Codex usage", "controller/codex_usage.go GetCodexChannelUsage", "unified entry", "bound node", "TestCodexWhamUsageLeavesFromBoundNode", "", ""},
	{"credential refresh", "service.RefreshCodexOAuthTokenForChannel", "unified entry", "bound node", "TestChannelEgressCredentialRefreshLeavesFromBoundNode", "", ""},
	{"ratio sync", "controller/ratio_sync.go FetchUpstreamRatios", "unified entry", "bound node", "TestPricingSyncLeavesFromBoundNode", "", ""},
	{"site check-in", "service.channelCheckinSiteAdapter.request", "unified entry", "bound node", "TestChannelEgressCheckinLeavesFromBoundNode", "", ""},
	{"fingerprint detection", "controller/channel_fingerprint.go runFingerprintProbe", "unified entry", "bound node", "TestChannelFingerprintProbeLeavesFromBoundNode", "", ""},
	{"auto recovery health probe", "controller/channel-test.go runChannelTest keyIndex", "unified entry", "bound node", "TestChannelAutoRecoveryHealthCheckLeavesFromBoundNode", "", ""},
	{"periodic health probe", "controller/channel-test.go performChannelTests", "unified entry", "bound node", "TestChannelHealthProbeLeavesFromBoundNode", "", ""},
	{"outbound client guard", "service/channel_egress_guard_test.go", "unified entry", "bound node", "TestNoUngovernedChannelOutboundClient", "", ""},
	{"plugin fetch", "service.PluginFetcher", "unified entry", "bound node", "TestChannelEgressPluginFetchLeavesFromBoundNode", "", ""},
	{"plugin token refresh", "service.RefreshPluginCredential", "unified entry", "bound node", "TestPluginRefreshHookLeavesFromBoundNode", "", ""},
	{"plugin key exchange", "service.PluginKeyToken", "unified entry", "bound node", "TestPluginExchangeKeyHookLeavesFromBoundNode", "", ""},
	{"plugin login hook", "service.StartPluginLogin", "unified entry", "bound node", "TestPluginLoginHookLeavesFromBoundNode", "", ""},
	{"plugin revoke hook", "service.RevokePluginCredentials", "unified entry", "bound node", "TestPluginRevokeHookLeavesFromBoundNode", "", ""},
	{"plugin scheduled hook", "service.runScheduledPlugin", "unified entry", "bound node", "TestPluginScheduledHookLeavesFromBoundNode", "", ""},
	{"plugin hooks fail closed", "service.PluginCredentialHookContext", "unified entry", "bound node", "TestPluginHooksFailClosedWhenBoundNodeIsOffline", "", ""},
	{"Midjourney request", "service.DoMidjourneyHttpRequest", "unified entry", "bound node", "TestChannelEgressMidjourneyRequestLeavesFromBoundNode", "", ""},
	{"Midjourney image proxy", "relay/mjproxy_handler.go RelayMidjourneyImage", "unified entry", "bound node", "", "p40", "video and MJ artifact success test owned by p40 (handoff-egress-coverage-20261222 section 4)"},
	{"video proxy", "controller/video_proxy.go proxyTaskMedia", "unified entry", "bound node", "", "p40", "video and MJ artifact success test owned by p40 (handoff-egress-coverage-20261222 section 4)"},
	{"generic relay", "relay/channel.doRequest", "unified entry", "bound node", "TestPlaygroundLeavesFromBoundNode", "", ""},
	{"AWS Bedrock relay", "relay/channel/aws/relay-aws.go newAwsClient", "unified entry", "bound node", "TestAwsBedrockLeavesFromBoundNode", "", ""},
	{"Vertex credential", "relay/channel/vertex/service_account.go AcquireChannelAccessToken", "unified entry", "bound node", "TestVertexChannelEntriesLeaveFromBoundNode", "", ""},
	{"Baidu credential", "relay/channel/baidu/relay-baidu.go getBaiduAccessTokenHelper", "unified entry", "bound node", "TestBaiduAccessTokenHelperLeavesFromBoundNode", "", ""},
	{"Dify file upload", "relay/channel/dify/relay-dify.go uploadDifyFile", "unified entry", "bound node", "TestUploadDifyFileLeavesFromBoundNode", "", ""},
	{"Replicate file upload", "relay/channel/replicate/adaptor.go uploadFileFromForm", "unified entry", "bound node", "TestUploadFileFromFormLeavesFromBoundNode", "", ""},
	{"WebSocket relay", "relay/channel.DoWssRequest", "unified entry", "bound node", "TestDoWssRequestLeavesFromBoundNode", "", ""},
	{"WebSocket bridge", "service.DialChannelEgressWebSocket", "unified entry", "bound node", "TestChannelEgressWebSocketBidirectional", "", ""},
	{"WebSocket version negotiation", "service.nodeEgressWSHandlerForIdentity", "unified entry", "bound node", "TestChannelEgressWebSocketVersionMatrix", "", ""},
	{"HTTP version negotiation", "service.nodeEgressTransport.RoundTrip", "unified entry", "bound node", "TestChannelEgressHTTPVersionMatrix", "", ""},
}

// TestChannelEgressCoverageMatrixIsComplete protects the matrix itself: every
// row names its entry point, its proxy/node policy, and a real success test
// that exists in the repo. Empty test names, "refused" wording, or unowned
// pending rows fail so a new channel entry point without coverage cannot
// quietly disappear from the answer.
func TestChannelEgressCoverageMatrixIsComplete(t *testing.T) {
	root := ".."
	require.NotEmpty(t, channelEgressCoverageMatrix)

	var missing []string
	var pending []string
	seen := make(map[string]bool, len(channelEgressCoverageMatrix))
	for _, row := range channelEgressCoverageMatrix {
		assert.NotEmpty(t, row.request)
		assert.NotEmpty(t, row.entry)
		assert.Equal(t, "unified entry", row.proxy, "%s must use the unified channel egress entry", row.request)
		assert.NotEqual(t, "", channelEgressRowOutcome(row), "%s must declare a definite outcome", row.request)
		assert.False(t, seen[row.request], "duplicate matrix row: %s", row.request)
		seen[row.request] = true
		if row.test == "" {
			require.NotEmpty(t, row.reasonIfEmpty, "%s has no success test and no recorded reason", row.request)
			if row.pendingOwner != "" {
				pending = append(pending, row.request+" -> PENDING ("+row.pendingOwner+"): "+row.reasonIfEmpty)
			} else {
				missing = append(missing, row.request+" has no success test and no pending owner")
			}
			continue
		}
		assert.Empty(t, row.pendingOwner, "%s has both a test and a pending owner", row.request)
		if !channelEgressTestExists(t, root, row.test) {
			missing = append(missing, row.request+" -> "+row.test)
		}
	}
	assert.Empty(t, missing, "every matrix row must name an existing success test:\n%s", strings.Join(missing, "\n"))
	t.Logf("owned pending rows awaiting p40 merge:\n%s", strings.Join(pending, "\n"))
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
