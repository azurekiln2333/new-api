package service

import (
	"bufio"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// nodeEgressUngovernedClients records every outbound client construction that
// is allowed to bypass a channel's egress policy, with the reason it is not a
// channel request. A channel request that builds its own client is a gap: a
// channel bound to an egress node must send every upstream request from that
// node, including model discovery, balance, usage, credential refresh, tests,
// file upload helpers and WebSocket dials.
var nodeEgressUngovernedClients = map[string]string{
	// The client factories themselves. Every channel outbound request reaches
	// them through ChannelEgressClient/ChannelEgressTransport or, for a direct
	// channel, through the same proxy-aware client as before.
	"service/http_client.go|GetHttpClientWithProxySettings|GetHttpClientWithProxySettings(":           "client factory: builds the proxy-aware client the egress entry point returns for a direct channel",
	"service/http_client.go|GetHttpClientWithProxy|GetHttpClientWithProxy(":                           "client factory: deployment-wide proxy client, wrapped by the egress entry point where needed",
	"service/http_client.go|GetHttpClientWithProxy|GetHttpClientWithProxySettings(":                   "client factory: implementation detail of the proxy client constructor",
	"service/http_client.go|GetHttpClient|GetHttpClient()":                                            "client factory: shared direct client, only used outside the channel path",
	"service/http_client.go|GetRelayHttpClientForContext|GetRelayHttpClientForContext(":               "client factory: relay client lookup the relay path wraps with the egress transport",
	"service/http_client.go|GetRelayHttpClientForContext|GetRelayHttpClientWithProxySettings(":        "client factory: implementation detail of the relay client lookup",
	"service/http_client.go|GetRelayHttpClientWithProxySettings|GetRelayHttpClientWithProxySettings(": "client factory: implementation detail of the relay client lookup",
	"service/http_client.go|GetSSRFProtectedHTTPClient|GetHttpClient()":                               "client factory: SSRF-protected fetch client for site-owned fetches",
	"service/http_client.go|NewProxyHttpClient|GetHttpClientWithProxy(":                               "client factory: managed-proxy control-plane client",
	"service/http_client.go|getOrCreateDirectClient|GetHttpClient()":                                  "client factory: direct client cache",
	"service/http_client.go|getOrCreateDirectClient|http.DefaultClient":                               "client factory: direct client cache fallback",

	"service/http_client.go|newRelayHTTPClient|&http.Client{": "client factory: relay client constructor",

	// The egress machinery itself: these build the transport that carries a
	// channel request to its bound node, they are not channel requests.
	"service/node_egress.go|RoundTrip|GetHttpClientWithProxySettings(":                                    "egress transport: local-candidate direct dial through the channel proxy",
	"service/node_egress.go|newNodeEgressClient|&http.Client{":                                            "egress transport: mTLS client to a bound egress node",
	"service/node_egress.go|withNodeEgressRequestTransport|GetHttpClientWithProxySettings(":               "egress transport: direct channel keeps its proxy client",
	"service/node_egress.go|nodeEgressFailingClient|&http.Client{":                                        "egress transport: fails closed when the bound channel cannot build an upstream client",
	"service/node_egress.go|newNodeEgressClient|&net.Dialer{":                                             "egress transport: mTLS client to a bound egress node",
	"service/node_egress.go|newNodeEgressUpstreamClient|&net.Dialer{":                                     "egress transport: validates and pins every upstream IP",
	"service/node_egress.go|newNodeEgressUpstreamClient|&http.Transport{":                                 "egress transport: bound node's upstream HTTP transport",
	"service/node_egress_channel_artifact.go|ChannelEgressArtifactClient|&http.Client{":                   "egress entry point: task-owned artifact client on a bound channel",
	"service/node_egress_channel_artifact.go|ChannelEgressArtifactClient|GetHttpClientWithProxySettings(": "egress entry point: an unbound channel keeps its proxy client for artifacts",
	"service/node_egress_channel.go|ChannelEgressClient|&http.Client{":                                    "egress entry point: wraps the resolved transport",
	"service/node_egress_channel.go|ChannelEgressClient|GetHttpClientWithProxySettings(":                  "egress entry point: an unbound channel keeps its proxy client",
	"service/node_egress_channel.go|ChannelEgressTransport|GetHttpClientWithProxySettings(":               "egress entry point: unbound channel keeps its proxy client",
	"service/node_egress_channel_ws.go|dialNodeEgressBridge|websocket.Dialer":                             "egress WebSocket: dials the bound node, not a channel upstream",
	"service/node_egress_channel_ws.go|dialNodeEgressUpstreamWebSocket|websocket.Dialer":                  "egress WebSocket: the bound node dials the upstream once, at its hop",
	"service/node_egress_channel_ws.go|dialNodeEgressUpstreamWebSocket|&net.Dialer{":                      "egress WebSocket: the bound node pins and validates the upstream IP",
	"service/node_egress_domain.go|nodeDomainDialOuter|&net.Dialer{":                                      "egress domain tunnel: validates the outer IP",
	"service/node_egress_domain.go|newNodeDomainClient|&http.Client{":                                     "egress domain tunnel: client to a bound node",
	"service/node_egress_domain.go|newNodeDomainClient|websocket.Dialer":                                  "egress domain tunnel: WebSocket client to a bound node",

	// Additional outbound construction forms in router/, middleware/ and pkg/.
	// None of these are channel upstream requests; a bound channel's upstream
	// calls go through ChannelEgressClient, ChannelEgressTransport or
	// DialChannelEgressWebSocket.
	"middleware/console_forward.go|newConsoleForwardTransport|&net.Dialer{": "console forward transport: dials the site's own master console",
	"middleware/turnstile-check.go|TurnstileCheck|http.PostForm(":           "Turnstile login verification against Cloudflare, not a channel upstream",
	"pkg/ionet/client.go|NewDefaultHTTPClient|&http.Client{":                "IONET platform client, site-owned",

	// Relay main path: the client is created here and wrapped with the channel
	// egress transport below, so the call site itself is the wrapper.
	"relay/channel/api_request.go|doRequest|GetRelayHttpClientForContext(": "relay main path: the client it returns is wrapped by ChannelEgressTransport in the same function",
	"relay/channel/api_request.go|DoWssRequest|websocket.DefaultDialer":    "relay WebSocket direct path: copied only when the channel has no egress node",

	// Channel adaptors whose direct path keeps its original dialer; the bound
	// path calls ChannelEgressClient/DialChannelEgressWebSocket before this one.
	"relay/channel/aws/relay-aws.go|newAwsClient|GetRelayHttpClientForContext(":                 "relay AWS: the client it returns is wrapped by ChannelEgressTransport in the same function",
	"relay/channel/providerplugin/chain.go|dialWebSocket|websocket.DefaultDialer":               "provider plugin WebSocket direct path: bound channel uses DialChannelEgressWebSocket first",
	"relay/channel/volcengine/tts.go|dialVolcengineTTSWebSocket|websocket.DefaultDialer":        "volcengine TTS WebSocket direct path: bound channel uses DialChannelEgressWebSocket first",
	"relay/channel/xunfei/relay-xunfei.go|dialXunfeiWebSocket|websocket.Dialer":                 "xunfei WebSocket direct path: bound channel uses DialChannelEgressWebSocket first",
	"relay/channel/vertex/service_account.go|exchangeJwtForAccessToken|GetHttpClientWithProxy(": "vertex token relay without a channel row",
	"relay/channel/vertex/service_account.go|requestAccessToken|GetHttpClientWithProxy(":        "vertex token relay without a channel row",
	"service/midjourney.go|DoMidjourneyHttpRequest|GetHttpClient()":                             "relay main path: the client it returns is wrapped by midjourneyEgressClient in the same flow",
	"service/midjourney.go|DoMidjourneyHttpRequest|GetRelayHttpClientWithProxySettings(":        "relay main path: the relay client it returns is wrapped by midjourneyEgressClient for a bound channel",
	"service/codex_models.go|lookupCodexModelClientVersion|&http.Client{":                       "codex release lookup: transport already resolved by ChannelEgressTransport",
	"service/codex_oauth.go|getCodexOAuthHTTPClient|&http.Client{":                              "codex token refresh without a channel row",
	"service/codex_oauth.go|getCodexOAuthHTTPClient|GetHttpClientWithProxy(":                    "codex token refresh without a channel row",

	// Site-owned traffic: not a channel upstream request, therefore outside a
	// channel's proxy and egress policy.
	"controller/custom_oauth.go|FetchCustomOAuthDiscovery|&http.Client{":      "site login OAuth discovery, no channel involved",
	"controller/model_sync.go|newHTTPClient|&http.Client{":                    "site model catalog sync against configured catalog sources",
	"controller/task_plugin.go|postCommunityPluginInstall|http.DefaultClient": "plugin marketplace install, not a channel upstream",
	"controller/topup_creem.go|genCreemLink|&http.Client{":                    "payment provider link, not a channel upstream",
	"controller/uptime_kuma.go|GetUptimeKumaStatus|&http.Client{":             "site uptime monitor, not a channel upstream",
	"service/account_cnb.go|CNBRegistrationRateLimit|&http.Client{":           "account registration rate limit probe, not a channel upstream",

	"service/account_usage.go|accountUsageErrorMessage|&http.Client{": "error message text for an account usage probe; no channel request",
	"service/cloudflare_dns.go|newCloudflareDNS|&http.Client{":        "Cloudflare DNS control plane, not a channel upstream",
	"service/cpa_client.go||&http.Client{":                            "CPA pool control plane client, not a channel upstream request",
	"service/cpa_client.go||&net.Dialer{":                             "CPA pool control plane client dialer, not a channel upstream",
	"service/download.go|DoWorkerRequest|GetHttpClient()":             "release artifact download from the project's own worker",
	"service/worker_probe.go|ProbeWorkerConnection|GetHttpClient()":    "worker connection probe to the site's own worker, not a channel upstream",
	"service/worker_probe.go|ProbeWorkerConnection|http.DefaultClient": "worker connection probe fallback when no client is configured, not a channel upstream",
	"service/edgeworker/client.go|httpClient|&http.Client{":           "edge worker control plane client",
	"service/instance_health.go|watchInstanceAddress|&net.Dialer{":    "cluster instance health probe",
	"service/instance_health.go|watchInstanceAddress|&http.Client{":   "cluster instance health probe",
	"service/mihomo_process.go|waitControllerReady|&net.Dialer{":      "mihomo controller readiness probe",
	"service/node_update_task.go|postNodeUpdateWebhook|&http.Client{": "node update webhook to the operator's own endpoint",
	"service/official_status.go||&http.Client{":                       "public status page fetch, site-owned",

	"service/protected_fetch_client.go|newProtectedFetchHTTPClientWithProxy|&net.Dialer{":  "SSRF-protected fetch client constructor",
	"service/protected_fetch_client.go|newProtectedFetchHTTPClientWithProxy|&http.Client{": "SSRF-protected fetch client constructor",
	"service/proxy_clash.go|FetchClashSubscription|&http.Client{":                          "Clash subscription fetch for managed proxy configuration",
	"service/proxy_clash.go|FetchClashSubscription|&net.Dialer{":                           "Clash subscription fetch for managed proxy configuration",
	"service/proxy_clash.go|FetchClashSubscription|&http.Transport{":                       "Clash subscription fetch for managed proxy configuration",
	"service/proxy_mihomo.go|Sync|&http.Client{":                                           "mihomo control plane sync",
	"service/proxy_mihomo.go|Sync|&net.Dialer{":                                            "mihomo control plane sync",
	"service/proxy_mihomo_local.go||&net.Dialer{":                                          "local mihomo process control plane",
	"service/proxy_mihomo_local.go||&http.Client{":                                         "local mihomo process control plane",
	"service/proxy_probe.go|NewManagedProxyHTTPClient|&http.Client{":                       "managed proxy probe client",
	"service/proxy_probe.go|NewManagedProxyHTTPClient|&net.Dialer{":                        "managed proxy probe client",

	"service/public_key_usage.go||&http.Client{":                                      "public key usage fetch for site statistics",
	"service/public_key_usage.go||&http.Transport{":                                   "public key usage fetch for site statistics",
	"service/public_key_usage.go||&net.Dialer{":                                       "public key usage fetch for site statistics",
	"service/fingerprint_bank_task.go|StubFingerprintBankUpdateFetcher|&http.Client{": "fingerprint bank download stub for tests, not a channel upstream",
	"service/provider_plugin.go|RequestPluginFetcher|GetHttpClientWithProxySettings(": "request-processing plugin service host, explicitly not a channel upstream",

	// Expanded pattern sites: none of these are channel upstream requests.
	"controller/model_sync.go|newHTTPClient|&http.Transport{":                                     "site model catalog sync against configured catalog sources",
	"controller/model_sync.go|newHTTPClient|&net.Dialer{":                                         "site model catalog sync against configured catalog sources",
	"middleware/console_forward.go|newConsoleForwardTransport|&http.Transport{":                   "console forward transport: dials the site's own master console",
	"service/account_cnb.go|CNBRegistrationRateLimit|&http.Transport{":                            "account registration rate limit probe, not a channel upstream",
	"service/account_cnb.go|CNBRegistrationRateLimit|&net.Dialer{":                                "account registration rate limit probe, not a channel upstream",
	"service/account_oauth.go|NewAccountOAuthEngine|http.DefaultTransport":                        "account OAuth client without a channel row",
	"service/account_pool_refresh.go|exchange|http.DefaultTransport":                              "account pool refresh client without a channel row",
	"service/account_usage.go|accountUsageErrorMessage|&http.Transport{":                          "error message text for an account usage probe; no channel request",
	"service/account_usage.go|accountUsageErrorMessage|&net.Dialer{":                              "error message text for an account usage probe; no channel request",
	"service/cpa_client.go||&http.Transport{":                                                     "CPA pool control plane client, not a channel upstream",
	"service/http_client.go|configureProxyTransport|&net.Dialer{":                                 "client factory: deployment-wide proxy transport dialer",
	"service/http_client.go|newRelayHTTPTransport|&http.Transport{":                               "client factory: relay HTTP transport constructor",
	"service/http_client.go|newRelayHTTPTransport|&net.Dialer{":                                   "client factory: relay HTTP transport dialer",
	"service/http_client.go|newRelayHTTPTransport|http.DefaultTransport":                          "client factory: relay HTTP transport default",
	"service/instance_health.go|probeInstance|&http.Transport{":                                   "cluster instance health probe",
	"service/instance_health.go|watchInstanceAddress|&http.Transport{":                            "cluster instance health probe",
	"service/mihomo_process.go|waitControllerReady|&http.Client{":                                 "mihomo controller readiness probe",
	"service/mihomo_process.go|waitControllerReady|&http.Transport{":                              "mihomo controller readiness probe",
	"service/node_egress.go|newNodeEgressClient|&http.Transport{":                                 "egress transport: mTLS client to a bound egress node",
	"service/node_egress_channel_testseam.go|SetNodeEgressUpstreamWSDialForTest|websocket.Dialer": "test seam: replaces the bound node's upstream WebSocket dial, never a channel request",
	"service/node_egress_channel_testseam.go|SetNodeEgressWSDialForTest|websocket.Dialer":         "test seam: replaces the bridge dial, never a channel request",
	"service/node_egress_domain.go|newNodeDomainClient|&http.Transport{":                          "egress domain tunnel: client to a bound node",
	"service/ops_monitor.go|EvaluateOpsAlertRules|&http.Client{":                                  "ops alert webhook, site-owned",
	"service/protected_fetch_client.go|newTransport|&http.Transport{":                             "SSRF-protected fetch client constructor",
	"service/proxy_mihomo.go|CheckMihomoListener|&net.Dialer{":                                    "mihomo control plane readiness check",
	"service/proxy_mihomo.go|Sync|&http.Transport{":                                               "mihomo control plane sync",
	"service/proxy_mihomo_local.go||&http.Transport{":                                             "local mihomo process control plane",
	"service/proxy_probe.go|NewManagedProxyHTTPClient|&http.Transport{":                           "managed proxy probe client",
	"service/proxy_transport.go|dial|&net.Dialer{":                                                "managed proxy control plane dial",
}

var nodeEgressClientPatterns = []*regexp.Regexp{
	regexp.MustCompile(`\bGetHttpClient\(\)`),
	regexp.MustCompile(`\bGetHttpClientWithProxy(?:Settings)?\(`),
	regexp.MustCompile(`\bGetRelayHttpClient(?:WithProxySettings|ForContext)?\(`),
	regexp.MustCompile(`\bhttp\.DefaultClient\b`),
	regexp.MustCompile(`\bhttp\.DefaultTransport\b`),
	regexp.MustCompile(`\bhttp\.(?:Get|Post|PostForm|Head)\(`),
	regexp.MustCompile(`&http\.Client\{`),
	regexp.MustCompile(`&http\.Transport\{`),
	regexp.MustCompile(`\bnet\.Dial\(`),
	regexp.MustCompile(`&net\.Dialer\{`),
	regexp.MustCompile(`\btls\.Dial\(`),
	regexp.MustCompile(`\bwebsocket\.Dialer\b`),
	regexp.MustCompile(`\bwebsocket\.DefaultDialer\b`),
}

func nodeEgressOutboundClientSites(t *testing.T, root string, dirs []string) map[string][]string {
	t.Helper()
	sites := make(map[string][]string)
	for _, dir := range dirs {
		base := filepath.Join(root, dir)
		err := filepath.WalkDir(base, func(path string, entry fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if entry.IsDir() {
				if entry.Name() == "node_modules" || entry.Name() == ".git" {
					return fs.SkipDir
				}
				return nil
			}
			if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			file, err := os.Open(path)
			if err != nil {
				return err
			}
			defer file.Close()
			relative, err := filepath.Rel(root, path)
			if err != nil {
				return err
			}
			relative = filepath.ToSlash(relative)
			function := ""
			scanner := bufio.NewScanner(file)
			scanner.Buffer(make([]byte, 0, 64<<10), 1<<20)
			for scanner.Scan() {
				line := scanner.Text()
				if trimmed := strings.TrimSpace(line); strings.HasPrefix(trimmed, "func ") {
					function = nodeEgressGuardFunctionName(trimmed)
				}
				for _, pattern := range nodeEgressClientPatterns {
					match := pattern.FindString(line)
					if match == "" {
						continue
					}
					key := relative + "|" + function + "|" + match
					sites[key] = append(sites[key], strings.TrimSpace(line))
				}
			}
			return scanner.Err()
		})
		require.NoError(t, err, dir)
	}
	return sites
}

func nodeEgressGuardFunctionName(declaration string) string {
	declaration = strings.TrimPrefix(declaration, "func ")
	if strings.HasPrefix(declaration, "(") {
		if end := strings.Index(declaration, ")"); end > 0 {
			declaration = strings.TrimSpace(declaration[end+1:])
		}
	}
	if index := strings.Index(declaration, "("); index >= 0 {
		declaration = declaration[:index]
	}
	return strings.TrimSpace(declaration)
}

// TestNoUngovernedChannelOutboundClient fails when any outbound client in
// relay/, controller/ or service/ is built outside the channel egress entry
// point without an explicit "not a channel request" reason. Adding a new
// channel upstream call that skips ChannelEgressClient turns CI red.
func TestNoUngovernedChannelOutboundClient(t *testing.T) {
	root := ".."
	sites := nodeEgressOutboundClientSites(t, root, []string{"relay", "controller", "service", "router", "middleware", "pkg"})
	require.NotEmpty(t, sites)

	var ungoverned []string
	for key := range sites {
		if _, ok := nodeEgressUngovernedClients[key]; !ok {
			ungoverned = append(ungoverned, key)
		}
	}
	sort.Strings(ungoverned)
	assert.Empty(t, ungoverned, "outbound clients outside the channel egress entry point:\n%s", strings.Join(ungoverned, "\n"))

	var stale []string
	for key := range nodeEgressUngovernedClients {
		if _, ok := sites[key]; !ok {
			stale = append(stale, key)
		}
	}
	sort.Strings(stale)
	assert.Empty(t, stale, "allowlist entries no longer present, remove them:\n%s", strings.Join(stale, "\n"))
}

// TestNodeEgressInternalPathsReachProductionHandler proves every internal path
// constant in the receiver is wired into the public entry point used by main.go,
// and into the domain tunnel and mTLS listener that dispatch it. A new internal
// endpoint that forgets the route fails here. It also checks the source for
// path declarations so an unreferenced constant cannot slip in.
func TestNodeEgressInternalPathsReachProductionHandler(t *testing.T) {
	var declared []string
	pattern := regexp.MustCompile(`^\s*(?:NodeEgress|nodeEgress)[A-Za-z]*Path\s*=\s*"(/[^"]+)"`)
	for _, file := range []string{"service/node_egress.go", "service/node_egress_channel_artifact.go", "service/node_egress_channel_ws.go"} {
		source, err := os.ReadFile(filepath.Join("..", filepath.FromSlash(file)))
		require.NoError(t, err, file)
		for line := range strings.SplitSeq(string(source), "\n") {
			if match := pattern.FindStringSubmatch(line); match != nil {
				declared = append(declared, match[1])
			}
		}
	}
	require.Len(t, declared, 3, "all internal path constants must be discovered")

	for _, path := range declared {
		request := httptest.NewRequest(http.MethodGet, path, nil)
		recorder := httptest.NewRecorder()
		NodeEgressHTTPHandler(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusTeapot)
		})).ServeHTTP(recorder, request)
		assert.NotEqual(t, http.StatusTeapot, recorder.Code, "%s must be routed to the node egress receiver", path)

		request = httptest.NewRequest(http.MethodGet, path, nil)
		recorder = httptest.NewRecorder()
		NodeEgressRelayHandler().ServeHTTP(recorder, request)
		assert.NotEqual(t, http.StatusNotFound, recorder.Code, "%s must be dispatched, not 404, by the internal mTLS listener", path)
	}
}

// TestChannelEgressGuardCoversEveryChannelEntryPoint pins the entry points the
// user named: a channel's proxy and egress node must apply to every request
// that leaves on the channel's behalf, not only to its relay calls.
func TestChannelEgressGuardCoversEveryChannelEntryPoint(t *testing.T) {
	for _, entry := range []string{
		"relay/channel/api_request.go",
		"relay/channel/aws/relay-aws.go",
		"relay/channel/baidu/relay-baidu.go",
		"relay/channel/coze/relay-coze.go",
		"relay/channel/dify/relay-dify.go",
		"relay/channel/replicate/adaptor.go",
		"relay/channel/task/jsplugin/adaptor.go",
		"relay/channel/vertex/service_account.go",
		"relay/mjproxy_handler.go",
		"controller/midjourney.go",
		"controller/video_proxy.go",
		"service/channel_checkin_site.go",
		"service/channel_management_request.go",
		"service/codex_models.go",
		"service/codex_oauth.go",
		"service/midjourney.go",
		"service/provider_plugin.go",
	} {
		source, err := os.ReadFile(filepath.Join("..", filepath.FromSlash(entry)))
		require.NoError(t, err, entry)
		text := string(source)
		assert.True(t, strings.Contains(text, "ChannelEgress"), "%s must obtain its channel client from the channel egress entry point", entry)
	}
}
