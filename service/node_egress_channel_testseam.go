package service

import (
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/gorilla/websocket"
)

// Test seams for the two-instance channel egress fixtures. They exist so a
// controller- or relay-level test can run the real forwarding path with a
// loopback peer instead of a second process. Every entry point panics outside a
// test binary, so a production build cannot be steered by them and a caller can
// never depend on one.

func requireTestProcess(seam string) {
	if !testing.Testing() {
		panic("channel egress test seam called outside a test binary: " + seam)
	}
}

// ResetNodeEgressProbeStateForTest drops recorded probe observations so a
// fixture starts from a clean forwarding decision.
func ResetNodeEgressProbeStateForTest() error {
	requireTestProcess("ResetNodeEgressProbeStateForTest")
	nodeEgressProbes.Lock()
	nodeEgressProbes.observations = make(map[nodeEgressProbeKey]NodeEgressProbeObservation)
	nodeEgressProbes.Unlock()
	nodeEgressHeartbeatCache.Lock()
	nodeEgressHeartbeatCache.entries = map[string]nodeEgressHeartbeatEntry{}
	nodeEgressHeartbeatCache.Unlock()
	return nil
}

// ScanScheduledPluginWithChannelForTest drives one scheduled-hook run from a
// stale channel snapshot, so a test can prove the hook uses the saved channel's
// current egress binding. It returns the hook error instead of swallowing it.
func ScanScheduledPluginWithChannelForTest(stale *model.Channel, pluginKey, line, reason string) error {
	requireTestProcess("ScanScheduledPluginWithChannelForTest")
	plugin, ok := jsplugin.DefaultRegistry.Get(pluginKey)
	if !ok {
		return fmt.Errorf("plugin %q is not registered", pluginKey)
	}
	_, _, _, err := runScheduledPlugin(context.Background(), stale, plugin, 0, line, reason)
	return err
}

// NodeEgressAdvertisedPurposesForTest exposes the purposes this build serves.
func NodeEgressAdvertisedPurposesForTest() []string {
	requireTestProcess("NodeEgressAdvertisedPurposesForTest")
	return nodeEgressAdvertisedPurposes()
}

// MarkEgressTopicsAppliedForTest records that this node applied the current
// snapshot revisions. A zero revision keeps the published one.
func MarkEgressTopicsAppliedForTest(egressRevision, channelRevision int64) error {
	requireTestProcess("MarkEgressTopicsAppliedForTest")
	publication := nodeEgressSnapshotPublication.Load()
	if publication == nil {
		return ErrNodeEgressUnavailable
	}
	if egressRevision == 0 {
		egressRevision = publication.runtime.Revision
	}
	if channelRevision == 0 {
		channelRevision = publication.channelRevision
	}
	nodeSync.mu.Lock()
	if nodeSync.states == nil {
		nodeSync.states = map[string]NodeSyncTopicState{}
	}
	nodeSync.states[model.SyncTopicEgress] = NodeSyncTopicState{Revision: egressRevision, AppliedAt: common.GetTimestamp()}
	nodeSync.states[model.SyncTopicChannels] = NodeSyncTopicState{Revision: channelRevision, AppliedAt: common.GetTimestamp()}
	nodeSync.mu.Unlock()
	return nil
}

// ObserveEgressTargetsForTest records an eligible probe for every published
// target, the way the real probe loop does for a reachable peer.
func ObserveEgressTargetsForTest() error {
	requireTestProcess("ObserveEgressTargetsForTest")
	publication := nodeEgressSnapshotPublication.Load()
	if publication == nil {
		return ErrNodeEgressUnavailable
	}
	nodeEgressProbeRefreshMu.Lock()
	defer nodeEgressProbeRefreshMu.Unlock()
	now := common.GetTimestamp()
	observationByKey := make(map[nodeEgressProbeKey]NodeEgressProbeObservation)
	nodeEgressProbes.Lock()
	for key, observation := range nodeEgressProbes.observations {
		observationByKey[key] = observation
	}
	nodeEgressProbes.Unlock()
	for _, target := range nodeEgressProbeTargets(publication.runtime, now) {
		key := nodeEgressProbeIdentity(target.instance, target.info)
		observation, exists := observationByKey[key]
		if !exists || observation.CheckedAt == nil || now-*observation.CheckedAt > int64(nodeEgressProbeMaxAge/time.Second) {
			zero := int64(0)
			recordNodeEgressProbe(target.instance, target.info, NodeEgressProbeObservation{Eligible: true, LatencyMs: &zero, CheckedAt: &now}, now)
		}
	}
	return nil
}

// NodeEgressRelayHandlerForTest pins the internal relay listener to one node
// identity.
func NodeEgressRelayHandlerForTest(localNodeName string, localStartTime int64) http.Handler {
	requireTestProcess("NodeEgressRelayHandlerForTest")
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !nodeEgressInternalRoute(w, r, "", false, localNodeName, localStartTime) {
			http.NotFound(w, r)
		}
	})
}

// NodeEgressDomainRelayHandlerForTest pins the domain tunnel listener to one
// node identity, so a fixture can serve the inner mTLS relay and artifact
// endpoints at the node's bound domain.
func NodeEgressDomainRelayHandlerForTest(localNodeName string, localStartTime int64) http.Handler {
	requireTestProcess("NodeEgressDomainRelayHandlerForTest")
	return nodeDomainRelayHandlerForIdentity(localNodeName, localStartTime)
}

// NodeEgressWSHandlerForTest pins the WebSocket bridge to one node identity.
func NodeEgressWSHandlerForTest(expectedOrigin, localNodeName string, localStartTime int64, domainMode bool) http.Handler {
	requireTestProcess("NodeEgressWSHandlerForTest")
	return nodeEgressWSHandlerForIdentity(expectedOrigin, localNodeName, localStartTime, domainMode)
}

// NodeEgressWSUpgradeReadLimitForTest lets a test shorten the pre-upgrade read deadline.
func NodeEgressWSUpgradeReadLimitForTest(limit time.Duration) func() {
	requireTestProcess("NodeEgressWSUpgradeReadLimitForTest")
	previous := nodeEgressWSReadLimit.Load()
	nodeEgressWSReadLimit.Store(int64(limit))
	return func() { nodeEgressWSReadLimit.Store(previous) }
}

// NodeEgressWSHandshakeForTest overrides the tunnel WebSocket handshake timeout.
func NodeEgressWSHandshakeForTest(timeout time.Duration) func() {
	requireTestProcess("NodeEgressWSHandshakeForTest")
	previous := nodeEgressWSTunnelHandshake.Load()
	nodeEgressWSTunnelHandshake.Store(int64(timeout))
	return func() { nodeEgressWSTunnelHandshake.Store(previous) }
}

// NodeEgressWSControlHeaderForTest exposes the bridge control header name.
func NodeEgressWSControlHeaderForTest() string {
	requireTestProcess("NodeEgressWSControlHeaderForTest")
	return nodeEgressWSControlHeader
}

// SetNodeEgressWSDialForTest replaces the bridge dial for one test and
// returns a function restoring the previous dial.
func SetNodeEgressWSDialForTest(dial func(websocket.Dialer, string, []byte) (*websocket.Conn, error)) func() {
	requireTestProcess("SetNodeEgressWSDialForTest")
	previous := dialNodeEgressBridgeURL
	dialNodeEgressBridgeURL = dial
	return func() { dialNodeEgressBridgeURL = previous }
}

// SetNodeEgressUpstreamWSDialForTest replaces the bound node's upstream
// WebSocket dial for one test and returns a function restoring the old dial.
func SetNodeEgressUpstreamWSDialForTest(dial func(websocket.Dialer, string, http.Header) (*websocket.Conn, error)) func() {
	requireTestProcess("SetNodeEgressUpstreamWSDialForTest")
	previous := nodeEgressUpstreamWSDial
	nodeEgressUpstreamWSDial = dial
	return func() { nodeEgressUpstreamWSDial = previous }
}

// SetNodeDomainTunnelForTest replaces the outer tunnel TLS roots and dialer a
// domain-mode sender uses, so a controller- or relay-level test can point the
// tunnel at a loopback listener while the inner mutual-TLS handshake stays
// real. The returned function restores the previous pair.
func SetNodeDomainTunnelForTest(tlsConfig func(string) *tls.Config, dial func(context.Context, string, string) (net.Conn, error)) func() {
	requireTestProcess("SetNodeDomainTunnelForTest")
	previousTLS, previousDial := nodeDomainOuterTLSConfig, nodeDomainDialContext
	nodeDomainOuterTLSConfig, nodeDomainDialContext = tlsConfig, dial
	return func() { nodeDomainOuterTLSConfig, nodeDomainDialContext = previousTLS, previousDial }
}

// SetNodeEgressUpstreamClientFactoryForTest replaces the receiving node's own
// upstream dial for one test, so a test can observe and answer the single
// upstream call without reaching the network. The returned function restores
// the previous factory.
func SetNodeEgressUpstreamClientFactoryForTest(factory func(dto.ChannelSettings, *url.URL) *http.Client) func() {
	requireTestProcess("SetNodeEgressUpstreamClientFactoryForTest")
	previous := nodeEgressUpstreamClientFactory
	nodeEgressUpstreamClientFactory = factory
	return func() { nodeEgressUpstreamClientFactory = previous }
}

// SetNodeEgressDomainDialForTest replaces the outer dial of the domain tunnel
// for one test and returns the previous dialer. A fixture outside package
// service uses it to reach its loopback reverse proxy without tripping the
// local direct dialer installed to detect fallback.
func SetNodeEgressDomainDialForTest(dial func(context.Context, string, string) (net.Conn, error)) func(context.Context, string, string) (net.Conn, error) {
	requireTestProcess("SetNodeEgressDomainDialForTest")
	previous := nodeDomainDialContext
	nodeDomainDialContext = dial
	return previous
}

// SetNodeEgressDomainOuterTLSConfigForTest replaces the outer TLS client
// configuration of the domain tunnel for one test and returns the previous
// builder. A fixture uses it to present its own loopback reverse proxy's client
// certificate instead of a cluster CA one.
func SetNodeEgressDomainOuterTLSConfigForTest(config func(string) *tls.Config) func(string) *tls.Config {
	requireTestProcess("SetNodeEgressDomainOuterTLSConfigForTest")
	previous := nodeDomainOuterTLSConfig
	nodeDomainOuterTLSConfig = config
	return previous
}

// SetNodeEgressUpstreamClientFactoryForTest replaces the bound node's upstream
// dialer for one test and returns the previous factory. A fixture outside
// package service uses it to point the bound node at its own TLS listener
// while keeping node-a's local dialer counted.
func SetNodeEgressUpstreamClientFactoryForTest(factory func(dto.ChannelSettings, *url.URL) *http.Client) func(dto.ChannelSettings, *url.URL) *http.Client {
	requireTestProcess("SetNodeEgressUpstreamClientFactoryForTest")
	previous := nodeEgressUpstreamClientFactory
	nodeEgressUpstreamClientFactory = factory
	return previous
}

// GetHttpClientForTest returns the shared direct client a fixture replaces to
// count local dials.
func GetHttpClientForTest() *http.Client {
	requireTestProcess("GetHttpClientForTest")
	return httpClient
}

// SetHttpClientForTest replaces the shared direct client for one test.
func SetHttpClientForTest(client *http.Client) {
	requireTestProcess("SetHttpClientForTest")
	httpClient = client
}

// ResetProxyClientCacheForTest drops cached proxy clients after the shared
// dialer changed.
func ResetProxyClientCacheForTest() {
	requireTestProcess("ResetProxyClientCacheForTest")
	ResetProxyClientCache()
}

// NodeEgressAllowedDestinationForTest resolves one channel's decision from the
// published snapshot and asks the receiver-side destination check.
func NodeEgressAllowedDestinationForTest(channelID int, settings dto.ChannelSettings, purpose ChannelEgressPurpose, method, raw, host string) bool {
	requireTestProcess("NodeEgressAllowedDestinationForTest")
	snapshot := currentNodeEgressRuntimeSnapshot()
	if snapshot == nil {
		return false
	}
	decision, err := resolveNodeEgressPolicyForSnapshot(snapshot, channelID, settings, common.GetTimestamp(), true)
	if err != nil {
		return false
	}
	return ChannelEgressAllowedDestination(decision, purpose, method, raw, host)
}

// NodeEgressRoundTripForTest drives the real bound-channel sender RoundTrip
// with a caller-owned request, so a test can check that get-body-less requests
// are copied rather than mutated and oversized bodies are rejected before the
// bound node sends anything.
func NodeEgressRoundTripForTest(channelID int, settings dto.ChannelSettings, purpose ChannelEgressPurpose, req *http.Request) (*http.Response, error) {
	requireTestProcess("NodeEgressRoundTripForTest")
	transport := &nodeEgressTransport{channelID: channelID, settings: settings, purpose: purpose}
	return transport.RoundTrip(req)
}

// NodeEgressRepublishForTest republishes the current runtime snapshot so a test
// can verify that key-derived regions always come from the database.
func NodeEgressRepublishForTest(ctx context.Context) error {
	requireTestProcess("NodeEgressRepublishForTest")
	return PublishNodeEgressRuntimeSnapshot(ctx)
}

// nodeEgressRelayTargetsForPurposeWithSupport lists the targets that may carry
// one purpose and reports whether any live target was skipped because it does
// not advertise that purpose, so the caller can name the version gap.
func nodeEgressRelayTargetsForPurposeWithSupport(decision *nodeEgressDecision, sourceName string, now int64, purpose ChannelEgressPurpose) ([]nodeEgressRelayTarget, bool) {
	domainSecret := NodeRelayDomainSecret()
	domainSecretReady := len(domainSecret) >= 32
	clear(domainSecret)
	signingReady := len(nodeEgressSigningKey()) != 0
	var targets []nodeEgressRelayTarget
	unsupported := false
	for name, instance := range decision.allowed {
		if name == sourceName {
			continue
		}
		live := nodeEgressLiveInstance(name, now)
		if live == nil || live.StartedAt != instance.StartedAt {
			continue
		}
		if !channelEgressTargetSupports(live, purpose) || !nodeEgressInstanceAdvertises(live, purpose) {
			unsupported = true
			continue
		}
		if nodeEgressPeerDigestVersion(live) != NodeEgressDigestVersion {
			unsupported = true
			continue
		}
		if domain := NodeRelayDomain(name); domain != "" && domainSecretReady {
			domainInfo := &SystemInstanceEgressInfo{RelayURL: domain, Ready: true, ProtocolVersion: NodeEgressProtocolVersion,
				Purposes: nodeEgressAdvertisedPurposes()}
			if nodeEgressEligibleForRelay(instance, domainInfo, now) {
				targets = append(targets, nodeEgressRelayTarget{instance: instance, origin: domain, domainMode: true})
				continue
			}
		}
		if !signingReady {
			continue
		}
		var info SystemInstanceInfo
		if common.UnmarshalJsonStr(instance.Info, &info) != nil || info.Egress == nil || !info.Egress.Ready || info.Egress.ProtocolVersion != NodeEgressProtocolVersion {
			continue
		}
		origin, err := NodeRelayOrigin(info.Egress.RelayURL)
		if err == nil && origin == info.Egress.RelayURL && nodeEgressEligibleForRelay(instance, info.Egress, now) {
			targets = append(targets, nodeEgressRelayTarget{instance: instance, origin: info.Egress.RelayURL, domainMode: false})
		}
	}
	return targets, unsupported
}

// nodeEgressInstanceAdvertises reads one heartbeat's own egress advertisement.
func nodeEgressInstanceAdvertises(instance *model.SystemInstance, purpose ChannelEgressPurpose) bool {
	if instance == nil {
		return false
	}
	var info SystemInstanceInfo
	if common.UnmarshalJsonStr(instance.Info, &info) != nil {
		return false
	}
	return channelEgressPurposeAdvertised(info.Egress, purpose)
}

// nodeEgressEligibleForRelay is the single forwarding-eligibility check for a
// candidate target. Only this process's own successful probe authorises a
// relay; a shared record from another instance is display state and never a
// grant.
func nodeEgressEligibleForRelay(instance *model.SystemInstance, info *SystemInstanceEgressInfo, now int64) bool {
	if instance == nil || info == nil {
		return false
	}
	nodeEgressProbes.Lock()
	observation, exists := nodeEgressProbes.observations[nodeEgressProbeIdentity(instance, info)]
	nodeEgressProbes.Unlock()
	if !exists || observation.CheckedAt == nil || now < *observation.CheckedAt || now-*observation.CheckedAt > int64(nodeEgressProbeMaxAge/time.Second) {
		return false
	}
	return observation.Eligible
}
