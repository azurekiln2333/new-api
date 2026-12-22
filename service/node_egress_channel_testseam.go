package service

import (
	"net/http"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gorilla/websocket"
)

// Test seams for the two-instance channel egress fixtures. They exist so a
// controller- or relay-level test can run the real forwarding path with a
// loopback peer instead of a second process; production never calls them.

// ResetNodeEgressProbeStateForTest drops recorded probe observations so a
// fixture starts from a clean forwarding decision.
func ResetNodeEgressProbeStateForTest() error {
	nodeEgressProbes.Lock()
	nodeEgressProbes.observations = make(map[nodeEgressProbeKey]NodeEgressProbeObservation)
	nodeEgressProbes.Unlock()
	nodeEgressHeartbeatCache.Lock()
	nodeEgressHeartbeatCache.entries = map[string]nodeEgressHeartbeatEntry{}
	nodeEgressHeartbeatCache.Unlock()
	return nil
}

// NodeEgressAdvertisedPurposesForTest exposes the purposes this build serves.
func NodeEgressAdvertisedPurposesForTest() []string {
	return nodeEgressAdvertisedPurposes()
}

// MarkEgressTopicsAppliedForTest records that this node applied the current
// snapshot revisions. A zero revision keeps the published one.
func MarkEgressTopicsAppliedForTest(egressRevision, channelRevision int64) error {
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
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !nodeEgressInternalRoute(w, r, "", false, localNodeName, localStartTime) {
			http.NotFound(w, r)
		}
	})
}

// NodeEgressWSHandlerForTest pins the WebSocket bridge to one node identity.
func NodeEgressWSHandlerForTest(expectedOrigin, localNodeName string, localStartTime int64, domainMode bool) http.Handler {
	return nodeEgressWSHandlerForIdentity(expectedOrigin, localNodeName, localStartTime, domainMode)
}

// NodeEgressWSControlHeaderForTest exposes the bridge control header name.
func NodeEgressWSControlHeaderForTest() string { return nodeEgressWSControlHeader }

// SetNodeEgressWSDialForTest replaces the bridge dial for one test.
func SetNodeEgressWSDialForTest(dial func(websocket.Dialer, string, []byte) (*websocket.Conn, error)) {
	dialNodeEgressBridgeURL = dial
}

// SetNodeEgressUpstreamWSDialForTest replaces the bound node's upstream
// WebSocket dial for one test.
func SetNodeEgressUpstreamWSDialForTest(dial func(websocket.Dialer, string, http.Header) (*websocket.Conn, error)) {
	nodeEgressUpstreamWSDial = dial
}

// GetHttpClientForTest returns the shared direct client a fixture replaces to
// count local dials.
func GetHttpClientForTest() *http.Client { return httpClient }

// SetHttpClientForTest replaces the shared direct client for one test.
func SetHttpClientForTest(client *http.Client) { httpClient = client }

// ResetProxyClientCacheForTest drops cached proxy clients after the shared
// dialer changed.
func ResetProxyClientCacheForTest() { ResetProxyClientCache() }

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
