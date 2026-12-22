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
// bound, its node. An empty test name is a real gap and carries its reason.
type channelEgressCoverageRow struct {
	request       string
	entry         string
	proxy         string
	node          string
	test          string
	reasonIfEmpty string
}

var channelEgressCoverageMatrix = []channelEgressCoverageRow{
	{"single channel test", "controller/channel-test.go testChannelAttempt", "unified entry", "bound node", "TestChannelEgressDisabledChannelDiagnosticLeavesFromBoundNode", ""},
	{"batch channel test", "controller/channel-test.go TestChannels", "unified entry", "bound node or refused", "TestChannelDiagnosticBoundChannelFailsClosed", ""},
	{"scheduled channel test", "controller/channel-test.go scheduled run", "unified entry", "bound node or refused", "TestChannelDiagnosticBoundChannelFailsClosed", ""},
	{"per-key channel test", "controller/channel-test.go pinned key", "unified entry", "bound node or refused", "TestChannelDiagnosticBoundChannelFailsClosed", ""},
	{"per-model channel test", "controller/channel-test.go all models", "unified entry", "bound node or refused", "TestChannelDiagnosticBoundChannelFailsClosed", ""},
	{"streaming channel test", "controller/channel-test.go stream attempt", "unified entry", "bound node or refused", "TestChannelDiagnosticBoundChannelFailsClosed", ""},
	{"disabled channel test", "controller/channel-test.go IsChannelTest", "unified entry", "bound node", "TestChannelEgressDisabledChannelDiagnosticLeavesFromBoundNode", ""},
	{"draft channel test", "ChannelEgressClient channelID <= 0", "unified entry", "refused", "TestChannelEgressBoundNodeOfflineFailsWithoutDirectDial", ""},
	{"playground relay", "controller/playground.go Playground", "unified entry", "bound node or refused", "TestPlaygroundRefusesBoundChannelWithoutEgressPath", ""},
	{"model discovery", "service.DoChannelManagementRequest", "unified entry", "bound node", "TestChannelEgressFetchModelsRequestLeavesFromBoundNode", ""},
	{"balance check", "service.DoChannelManagementRequest", "unified entry", "bound node", "TestChannelEgressBalanceRequestLeavesFromBoundNode", ""},
	{"upstream update check", "service.lookupCodexModelClientVersion", "unified entry", "bound node", "TestChannelEgressUpdateCheckLeavesFromBoundNode", ""},
	{"Codex usage", "controller/codex_usage.go DoChannelManagementRequest", "unified entry", "bound node or refused", "TestCodexWhamUsageRefusesBoundChannelWithoutEgressPath", ""},
	{"credential refresh", "service.RefreshCodexOAuthTokenForChannel", "unified entry", "bound node", "TestChannelEgressCredentialRefreshLeavesFromBoundNode", ""},
	{"ratio sync", "controller/ratio_sync.go DoChannelManagementRequest", "unified entry", "bound node or refused", "TestPricingSyncRefusesBoundChannelWithoutEgressPath", ""},
	{"site check-in", "service.channelCheckinSiteAdapter.request", "unified entry", "bound node", "TestChannelEgressCheckinLeavesFromBoundNode", ""},
	{"task plugin fetch", "service.PluginFetcher", "unified entry", "bound node", "TestChannelEgressPluginFetchLeavesFromBoundNode", ""},
	{"Midjourney request", "service.DoMidjourneyHttpRequest", "unified entry", "bound node", "TestChannelEgressMidjourneyRequestLeavesFromBoundNode", ""},
	{"Midjourney proxy", "relay/mjproxy_handler.go", "unified entry", "bound node or refused", "TestRelayMidjourneyImageRefusesBoundChannelWithoutEgressPath", ""},
	{"video proxy", "controller/video_proxy.go", "unified entry", "bound node or refused", "TestProxyTaskMediaRefusesBoundChannelWithoutEgressPath", ""},
	{"generic relay", "relay/channel.DoApiRequest", "unified entry", "bound node", "TestAPIRequestRefusesBoundChannelWithoutEgressPath", ""},
	{"WebSocket relay", "service.DialChannelEgressWebSocket", "unified entry", "bound node", "TestChannelEgressWebSocketBidirectional", ""},
	{"WebSocket version negotiation", "service.nodeEgressWSHandlerForIdentity", "unified entry", "bound node or refused", "TestChannelEgressWebSocketVersionMatrix", ""},
	{"HTTP version negotiation", "service.nodeEgressTransport.RoundTrip", "unified entry", "bound node or refused", "TestChannelEgressHTTPVersionMatrix", ""},
	{"outbound client guard", "service/channel_egress_guard_test.go", "source scan", "not applicable", "TestNoUngovernedChannelOutboundClient", ""},
}

// TestChannelEgressCoverageMatrixIsComplete protects the matrix itself: every
// row names its entry point and a test that really exists, and every row is
// unique. The matrix is the report table kept beside the code, so a new channel
// entry point without coverage cannot quietly disappear from it.
func TestChannelEgressCoverageMatrixIsComplete(t *testing.T) {
	root := ".."
	require.NotEmpty(t, channelEgressCoverageMatrix)

	var missing []string
	seen := make(map[string]bool, len(channelEgressCoverageMatrix))
	for _, row := range channelEgressCoverageMatrix {
		assert.NotEmpty(t, row.request)
		assert.NotEmpty(t, row.entry)
		assert.NotEmpty(t, row.proxy)
		assert.NotEmpty(t, row.node)
		assert.False(t, seen[row.request], "duplicate matrix row: %s", row.request)
		seen[row.request] = true
		if row.test == "" {
			require.NotEmpty(t, row.reasonIfEmpty, "%s has no coverage and no recorded reason", row.request)
			continue
		}
		name := strings.SplitN(row.test, "/", 2)[0]
		if !channelEgressTestExists(t, root, name) {
			missing = append(missing, row.request+" -> "+name)
		}
	}
	assert.Empty(t, missing, "matrix rows must name an existing test:\n%s", strings.Join(missing, "\n"))
}

// channelEgressTestExists reports whether a Go test function of that exact name
// is declared under relay/, controller/ or service/.
func channelEgressTestExists(t *testing.T, root, name string) bool {
	t.Helper()
	found := false
	for _, dir := range []string{"service", "controller", "relay", "relay/channel", "relay/helper"} {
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
