package service

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
)

// ChannelEgressPurpose names what a channel's outbound request is for. The
// receiving node revalidates the destination against a fixed per-purpose
// allowlist built from its own snapshot, so a sending node can never turn a
// bound egress node into an open proxy or reach a host the channel itself could
// not reach.
type ChannelEgressPurpose string

const (
	// ChannelEgressRelayRequest is a client relay request to the channel upstream.
	ChannelEgressRelayRequest ChannelEgressPurpose = "relay"
	// ChannelEgressModelDiscovery lists the models of the channel upstream.
	ChannelEgressModelDiscovery ChannelEgressPurpose = "models"
	// ChannelEgressBalance reads the channel upstream balance.
	ChannelEgressBalance ChannelEgressPurpose = "balance"
	// ChannelEgressUsage reads the channel's own upstream usage or quota.
	ChannelEgressUsage ChannelEgressPurpose = "usage"
	// ChannelEgressCredential exchanges, refreshes or revokes a channel credential.
	ChannelEgressCredential ChannelEgressPurpose = "credential"
	// ChannelEgressDiagnostic is an explicit administrator channel test.
	ChannelEgressDiagnostic ChannelEgressPurpose = "diagnostic"
	// ChannelEgressCheckin is a channel-bound site check-in.
	ChannelEgressCheckin ChannelEgressPurpose = "checkin"
	// ChannelEgressMedia uploads or reads a file of the channel upstream.
	ChannelEgressMedia ChannelEgressPurpose = "media"
	// ChannelEgressWebSocket is a channel-bound upstream WebSocket.
	ChannelEgressWebSocket ChannelEgressPurpose = "websocket"
	// ChannelEgressUpdateCheck asks an upstream's release or update endpoint.
	ChannelEgressUpdateCheck ChannelEgressPurpose = "update_check"
)

var channelEgressPurposes = []ChannelEgressPurpose{ChannelEgressRelayRequest, ChannelEgressModelDiscovery, ChannelEgressBalance, ChannelEgressUsage,
	ChannelEgressCredential, ChannelEgressDiagnostic, ChannelEgressCheckin, ChannelEgressMedia, ChannelEgressWebSocket, ChannelEgressUpdateCheck}

func (purpose ChannelEgressPurpose) valid() bool {
	return slices.Contains(channelEgressPurposes, purpose)
}

// ChannelEgressRequest describes one outbound request made on behalf of a
// channel. Settings must be the channel's current settings: they carry both the
// channel proxy and the egress node policy.
type ChannelEgressRequest struct {
	ChannelID int
	Settings  dto.ChannelSettings
	Purpose   ChannelEgressPurpose
	// AllowDisabled lets an explicit administrator diagnostic use a disabled
	// channel; every other purpose requires the enabled channel a receiver sees.
	AllowDisabled bool
}

func (request ChannelEgressRequest) bound() bool {
	return request.Settings.EgressNodeMode != "" && request.Settings.EgressNodeMode != dto.EgressNodeModeDirect
}

// ChannelEgressClient returns the client a channel's outbound request must use.
// A channel with no egress node policy gets the ordinary proxy-aware client, so
// its behavior and cost are unchanged and the channel proxy still applies. A
// policy that cannot be honored returns an error naming the reason and never
// falls back to a direct connection.
func ChannelEgressClient(ctx context.Context, request ChannelEgressRequest) (*http.Client, error) {
	if err := request.Settings.NormalizeEgressNodePolicy(); err != nil {
		return nil, channelEgressReasonError(channelEgressReasonInvalidPolicy)
	}
	if request.Purpose == "" || !request.Purpose.valid() {
		return nil, channelEgressReasonError(channelEgressReasonInvalidPurpose)
	}
	if !request.bound() {
		// Keep the shared cached client, including its redirect policy, so a
		// direct channel behaves exactly as it did before the egress entry point.
		return GetHttpClientWithProxySettings(request.Settings.Proxy, request.Settings)
	}
	transport, err := ChannelEgressTransport(ctx, request, nil)
	if err != nil {
		return nil, err
	}
	return &http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}, nil
}

// ChannelEgressSupportedBy reports whether a bound node that is itself listed as
// an egress candidate advertises support for the purpose. A node that does not
// advertise the capability runs an older protocol version, so a purpose newer
// than plain relay cannot be sent to it: the older node re-encodes the signed
// control and rejects it as an unknown field. A relay request carries no
// purpose on the wire, so plain relay stays compatible with an old target.
func ChannelEgressSupportedBy(instance *model.SystemInstance, purpose ChannelEgressPurpose) bool {
	if purpose == "" || purpose == ChannelEgressRelayRequest {
		return true
	}
	if instance == nil {
		return false
	}
	var info SystemInstanceInfo
	if common.UnmarshalJsonStr(instance.Info, &info) != nil {
		return false
	}
	return channelEgressPurposeAdvertised(info.Egress, purpose)
}

// channelEgressPurposeAdvertised reports whether one node's advertised egress
// info lists the purpose. A blank list means the node predates purpose
// negotiation and supports plain relay only.
func channelEgressPurposeAdvertised(info *SystemInstanceEgressInfo, purpose ChannelEgressPurpose) bool {
	if info == nil || info.ProtocolVersion != NodeEgressProtocolVersion {
		return false
	}
	if purpose == "" || purpose == ChannelEgressRelayRequest {
		return true
	}
	return slices.Contains(info.Purposes, string(purpose))
}

// channelEgressTargetSupports reports whether a candidate may receive one
// purpose. Relay keeps the old wire format for every target; other purposes
// are only sent to a target that explicitly advertises them.
func channelEgressTargetSupports(instance *model.SystemInstance, purpose ChannelEgressPurpose) bool {
	if purpose == ChannelEgressRelayRequest {
		return true
	}
	return ChannelEgressSupportedBy(instance, purpose)
}

// ChannelEgressTransport wraps next with the channel's egress policy. A direct
// channel returns next unchanged, or the channel's proxy client when next is nil.
func ChannelEgressTransport(ctx context.Context, request ChannelEgressRequest, next http.RoundTripper) (http.RoundTripper, error) {
	if err := request.Settings.NormalizeEgressNodePolicy(); err != nil {
		return nil, channelEgressReasonError(channelEgressReasonInvalidPolicy)
	}
	if request.Purpose == "" || !request.Purpose.valid() {
		return nil, channelEgressReasonError(channelEgressReasonInvalidPurpose)
	}
	if !request.bound() {
		if next != nil {
			return next, nil
		}
		client, err := GetHttpClientWithProxySettings(request.Settings.Proxy, request.Settings)
		if err != nil {
			return nil, err
		}
		return client.Transport, nil
	}
	if request.ChannelID <= 0 {
		// An unsaved channel has no row a receiver could revalidate, so the
		// policy is refused instead of silently leaving the process directly.
		return nil, channelEgressReasonError(channelEgressReasonDraftChannel)
	}
	return withNodeEgressRequestTransport(ctx, request, next)
}

// Failure reasons a bound channel reports instead of dialing directly.
const (
	channelEgressReasonInvalidPolicy  = "invalid_policy"
	channelEgressReasonInvalidPurpose = "invalid_purpose"
	channelEgressReasonDraftChannel   = "channel_not_saved"
	channelEgressReasonNoNode         = "no_egress_node"
	channelEgressReasonUnknownNode    = "node_not_found"
	channelEgressReasonNodeDisabled   = "node_disabled"
	channelEgressReasonNodeOffline    = "node_offline"
	channelEgressReasonSyncing        = "config_syncing"
	channelEgressReasonUnreachable    = "node_unreachable"
	channelEgressReasonRefused        = "node_refused"
	channelEgressReasonTargetTooOld   = "node_egress_target_too_old"
)

// channelEgressReasonTargetTooOldNote is the operator-facing cause: a purpose
// newer than plain relay needs a target that advertises it, and a node running
// an older build cannot.
const channelEgressReasonTargetTooOldNote = "target instance version is too old"

// channelEgressTooOldError names the target version as the cause, so an operator
// sees that a non-relay purpose needs a newer target instead of a generic failure.
func channelEgressTooOldError() error {
	return nodeEgressErrorf(channelEgressReasonTargetTooOldNote, 0, "")
}

// channelEgressReasonError keeps the stable node_egress_unavailable code and states
// the specific reason, so an operator sees why a bound channel could not leave
// through its node.
func channelEgressReasonError(reason string) error {
	apiErr := nodeEgressError()
	apiErr.Err = errors.New("node egress unavailable: " + reason)
	return apiErr
}

// nodeEgressReasonOf reports the specific reason a policy resolution failed,
// translating the forwarding verdicts into the channel entry point's codes.
func nodeEgressReasonOf(err error) string {
	if err == nil {
		return ""
	}
	message := err.Error()
	for _, reason := range []string{channelEgressReasonUnknownNode, channelEgressReasonNodeDisabled, channelEgressReasonNoNode, channelEgressReasonDraftChannel} {
		if strings.Contains(message, reason) {
			return reason
		}
	}
	switch {
	case strings.Contains(message, channelEgressReasonTargetTooOldNote):
		return channelEgressReasonTargetTooOld
	case strings.Contains(message, nodeEgressReasonDisabledChannel):
		return channelEgressReasonNodeDisabled
	case strings.Contains(message, nodeEgressReasonOffline), strings.Contains(message, nodeEgressReasonMissingRelayURL):
		return channelEgressReasonNodeOffline
	case strings.Contains(message, nodeEgressReasonNotConfigured), strings.Contains(message, nodeEgressReasonLocal):
		return channelEgressReasonRefused
	case strings.Contains(message, nodeEgressReasonTimeout):
		return channelEgressReasonUnreachable
	}
	if errors.Is(err, model.ErrEgressForbidden) || errors.Is(err, ErrNodeEgressUnavailable) {
		return channelEgressReasonSyncing
	}
	return channelEgressReasonUnreachable
}

// resolveNodeEgressRefs expands a channel's endpoint and group references into
// the enabled cluster-node endpoint names, without touching runtime health.
func resolveNodeEgressRefs(snapshot *model.EgressRuntimeSnapshot, settings dto.ChannelSettings) ([]string, error) {
	if snapshot == nil {
		return nil, ErrNodeEgressUnavailable
	}
	endpoints := make(map[int]model.EgressEndpoint, len(snapshot.Endpoints))
	for _, endpoint := range snapshot.Endpoints {
		endpoints[endpoint.Id] = endpoint
	}
	groups := make(map[int]model.EgressGroup, len(snapshot.Groups))
	for _, group := range snapshot.Groups {
		groups[group.Id] = group
	}
	selected := make(map[int]bool, len(settings.EgressNodeRefs))
	for _, ref := range settings.EgressNodeRefs {
		kind, rawID, _ := strings.Cut(ref, ":")
		id, err := strconv.Atoi(rawID)
		if err != nil {
			return nil, errors.New(channelEgressReasonUnknownNode)
		}
		if kind == "member" {
			selected[id] = true
			continue
		}
		group, exists := groups[id]
		if !exists {
			return nil, errors.New(channelEgressReasonUnknownNode)
		}
		if !group.Enabled {
			return nil, errors.New(channelEgressReasonNodeDisabled)
		}
		members := 0
		for _, member := range snapshot.Members {
			if member.GroupId == id {
				selected[member.EndpointId] = true
				members++
			}
		}
		if members == 0 {
			return nil, errors.New(channelEgressReasonUnknownNode)
		}
	}
	names := make([]string, 0, len(selected))
	for id := range selected {
		endpoint, exists := endpoints[id]
		if !exists || endpoint.Kind != model.EgressEndpointKindClusterNode {
			return nil, errors.New(channelEgressReasonUnknownNode)
		}
		if !endpoint.Enabled {
			return nil, errors.New(channelEgressReasonNodeDisabled)
		}
		if settings.EgressNodeMode == dto.EgressNodeModeInclude {
			names = append(names, endpoint.SourceKey)
		}
	}
	if settings.EgressNodeMode == dto.EgressNodeModeExclude {
		for _, endpoint := range snapshot.Endpoints {
			if endpoint.Kind != model.EgressEndpointKindClusterNode || !endpoint.Enabled || selected[endpoint.Id] {
				continue
			}
			names = append(names, endpoint.SourceKey)
		}
	}
	slices.Sort(names)
	return names, nil
}

// ChannelEgressAllowedDestination reports whether one purpose may reach raw from
// the receiving node. The channel type and its upstream hosts come from the
// receiver's own snapshot, never from the sender, so a request cannot widen it.
func ChannelEgressAllowedDestination(decision *nodeEgressDecision, purpose ChannelEgressPurpose, method, raw, host string) bool {
	if decision == nil || decision.channel == nil || purpose == "" || !purpose.valid() {
		return false
	}
	if purpose == ChannelEgressRelayRequest && channelEgressRelayKeepsPathRules(decision.channel.Type) {
		// The client relay keeps its reviewed per-path provider rules.
		_, err := nodeEgressUpstreamURL(decision, method, raw, host)
		return err == nil
	}
	target, err := url.Parse(raw)
	if err != nil || target.User != nil || target.Opaque != "" || target.Fragment != "" || target.Hostname() == "" || len(raw) > 8192 {
		return false
	}
	// A channel-bound WebSocket keeps its ws(s) scheme; every other purpose is
	// plain HTTP(S) and must not be smuggled in as a WebSocket URL.
	if target.Scheme != "https" && !(purpose == ChannelEgressWebSocket && target.Scheme == "wss") {
		return false
	}
	if host != "" && !strings.EqualFold(host, target.Host) {
		return false
	}
	if !slices.Contains(channelEgressAllowedMethods(purpose), method) {
		return false
	}
	if nodeEgressUnsafePath(target) {
		return false
	}
	hostKey := hostPortKey(target)
	if purpose == ChannelEgressMedia {
		// An artifact on the channel's own base host keeps its method, headers
		// and body; other hosts (CDNs, object storage) use the task-identity
		// artifact channel instead.
		if slices.Contains(channelEgressChannelHosts(decision), hostKey) && channelEgressPathUnderBase(decision, target) {
			return true
		}
		return slices.Contains(channelEgressOfficialHosts(decision.channel.Type, purpose), hostKey)
	}
	if slices.Contains(channelEgressChannelHosts(decision), hostKey) {
		// The channel's credentials belong to this host: billing, model lists,
		// wham usage and tests may all live outside the base URL's path prefix.
		return true
	}
	if purpose == ChannelEgressRelayRequest && channelEgressAllowsAWSBedrock(decision, target) {
		return true
	}
	return slices.Contains(channelEgressOfficialHosts(decision.channel.Type, purpose), hostKey)
}

// channelEgressPathUnderBase limits a media request on the channel's own host
// to a base URL's path. The bases are the ones the channel itself declares (the
// same set the relay path check uses), so an explicit /v1 base really does
// restrict a media fetch. A declared base host with no path allows that host.
func channelEgressPathUnderBase(decision *nodeEgressDecision, target *url.URL) bool {
	hostKey := hostPortKey(target)
	bases := slices.Clone(decision.settings.BaseURLs)
	if len(bases) == 0 {
		base := constant.GetChannelBaseURL(decision.channel.Type)
		if decision.channel.BaseURL != nil && *decision.channel.BaseURL != "" {
			base = *decision.channel.BaseURL
		}
		bases = []string{base}
	}
	for _, rawBase := range bases {
		parsed, err := url.Parse(rawBase)
		if err != nil || hostPortKey(parsed) != hostKey {
			continue
		}
		if parsed.Path == "" || parsed.Path == "/" {
			return true
		}
		prefix := strings.TrimRight(parsed.Path, "/") + "/"
		if target.Path == parsed.Path || strings.HasPrefix(target.Path, prefix) {
			return true
		}
	}
	return false
}

// ChannelEgressIsBound reports whether the settings send the channel's
// upstream requests through a bound egress node.
func ChannelEgressIsBound(settings dto.ChannelSettings) bool {
	return ChannelEgressRequest{Settings: settings}.bound()
}

// ChannelEgressDestinationAllowed reports whether a bound node would accept this
// destination for the purpose, judged from this instance's own channel snapshot.
// A media request that targets the channel's own base host keeps its method and
// headers; anything else must use the task-identity artifact channel. A policy
// that cannot be resolved returns false so the caller never assumes a path the
// node would refuse.
func ChannelEgressDestinationAllowed(channelID int, settings dto.ChannelSettings, purpose ChannelEgressPurpose, method, raw, host string) bool {
	decision, _, _, err := nodeEgressChannelDecision(ChannelEgressRequest{ChannelID: channelID, Settings: settings, Purpose: purpose})
	if err != nil {
		return false
	}
	return ChannelEgressAllowedDestination(decision, purpose, method, raw, host)
}

// nodeEgressUnsafePath rejects traversal and escaping forms so a permitted host
// cannot be combined with a path the channel never configured.
func nodeEgressUnsafePath(target *url.URL) bool {
	path := target.Path
	if path == "" {
		path = "/"
	}
	if !strings.HasPrefix(path, "/") || strings.Contains(path, "//") || strings.ContainsRune(path, '\\') {
		return true
	}
	for segment := range strings.SplitSeq(path, "/") {
		if segment == "." || segment == ".." {
			return true
		}
	}
	escaped := strings.ToLower(target.EscapedPath())
	for _, forbidden := range []string{"%2f", "%5c", "%2e", "%25"} {
		if strings.Contains(escaped, forbidden) {
			return true
		}
	}
	return false
}

func channelEgressAllowedMethods(purpose ChannelEgressPurpose) []string {
	switch purpose {
	case ChannelEgressModelDiscovery, ChannelEgressBalance, ChannelEgressUsage, ChannelEgressCheckin:
		return []string{http.MethodGet, http.MethodPost}
	case ChannelEgressCredential:
		return []string{http.MethodPost}
	case ChannelEgressMedia:
		return []string{http.MethodGet, http.MethodHead, http.MethodPost}
	}
	return []string{http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete, http.MethodHead, http.MethodOptions}
}

// nodeEgressChannelHosts is every host the channel itself declares, keyed by
// host:port so a port other than the base URL's is never accepted.
func channelEgressChannelHosts(decision *nodeEgressDecision) []string {
	hosts := make([]string, 0, len(decision.settings.BaseURLs)+2)
	add := func(raw string) {
		parsed, err := url.Parse(raw)
		if err != nil || parsed.Hostname() == "" {
			return
		}
		host := hostPortKey(parsed)
		if !slices.Contains(hosts, host) {
			hosts = append(hosts, host)
		}
	}
	for _, baseURL := range decision.settings.BaseURLs {
		add(baseURL)
	}
	if decision.channel.BaseURL != nil {
		add(*decision.channel.BaseURL)
	}
	add(constant.GetChannelBaseURL(decision.channel.Type))
	return hosts
}

// hostPortKey is the allowlist comparison key: the lower-cased host with its
// effective port, so https://api.openai.com:8443 never matches the default.
func hostPortKey(parsed *url.URL) string {
	port := parsed.Port()
	if port == "" {
		if parsed.Scheme == "http" {
			port = "80"
		} else {
			port = "443"
		}
	}
	return strings.ToLower(parsed.Hostname()) + ":" + port
}

// channelEgressOfficialHosts is the fixed allowlist of a provider's own
// auxiliary endpoints, as host:port keys. It never includes a host the sending
// node chose.
func channelEgressOfficialHosts(channelType int, purpose ChannelEgressPurpose) []string {
	hosts := func(values ...string) []string {
		keys := make([]string, 0, len(values))
		for _, value := range values {
			keys = append(keys, value+":443")
		}
		return keys
	}
	switch purpose {
	case ChannelEgressCredential:
		switch channelType {
		case constant.ChannelTypeVertexAi:
			return hosts("oauth2.googleapis.com", "www.googleapis.com")
		case constant.ChannelTypeBaidu:
			return hosts("aip.baidubce.com")
		case constant.ChannelTypeCodex:
			return hosts("auth.openai.com")
		}
	case ChannelEgressUsage:
		if channelType == constant.ChannelTypeCodex {
			return hosts("chatgpt.com", "chat.openai.com")
		}
	case ChannelEgressUpdateCheck:
		if channelType == constant.ChannelTypeCodex {
			return hosts("api.github.com")
		}
	}
	return nil
}

// channelEgressAllowsAWSBedrock reports whether target is the Bedrock runtime
// host of the exact region named by the channel's own credential. The region is
// never taken from the request, so this is not a wildcard.
func channelEgressAllowsAWSBedrock(decision *nodeEgressDecision, target *url.URL) bool {
	if decision == nil || decision.channel == nil || decision.channel.Type != constant.ChannelTypeAws || decision.channel.Key == "" {
		return false
	}
	if target.Port() != "" {
		return false
	}
	parts := strings.Split(decision.channel.Key, "|")
	region := ""
	switch len(parts) {
	case 2:
		region = strings.TrimSpace(parts[1])
	case 3:
		region = strings.TrimSpace(parts[2])
	}
	if region == "" || strings.ContainsAny(region, "./\\:") {
		return false
	}
	domain := "amazonaws.com"
	if strings.HasPrefix(region, "cn-") {
		domain = "amazonaws.com.cn"
	}
	return strings.EqualFold(target.Hostname(), "bedrock-runtime."+region+"."+domain)
}
