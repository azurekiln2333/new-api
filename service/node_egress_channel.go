package service

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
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
// channel proxy and the egress node policy. FormEgress, when set, is the
// unsaved console form's egress_node_mode and egress_node_refs; the request is
// then refused with ErrChannelEgressFormSaveRequired instead of dialing directly
// whenever that policy binds a node the saved channel row does not already
// carry.
type ChannelEgressRequest struct {
	ChannelID int
	Settings  dto.ChannelSettings
	Purpose   ChannelEgressPurpose
	// AllowDisabled lets an explicit administrator diagnostic use a disabled
	// channel; every other purpose requires the enabled channel a receiver sees.
	AllowDisabled bool
	FormEgress    *dto.ChannelSettings
}

// ErrChannelEgressFormSaveRequired is returned when an unsaved console form
// asks a bound egress node to reach an upstream before the channel is saved.
// The console shows ChannelEgressDraftSaveFirstMessage for it and zero requests
// leave this instance directly.
var ErrChannelEgressFormSaveRequired = errors.New(ChannelEgressDraftSaveFirstMessage)

// ChannelEgressPolicyMatches reports whether a console form's egress node
// policy equals a channel's persisted policy. Only EgressNodeMode and
// EgressNodeRefs take part; the proxy and every other setting stay the
// caller's own.
func ChannelEgressPolicyMatches(form, saved dto.ChannelSettings) bool {
	return form.EgressNodeMode == saved.EgressNodeMode && slices.Equal(form.EgressNodeRefs, saved.EgressNodeRefs)
}

// checkChannelEgressFormPolicy refuses a console preview whose unsaved form
// binds egress nodes (or sends no binding at all, which is the default unbound
// form) before the channel is saved or after the binding changed. It is the
// single judge for every unsaved-channel access: only a form that explicitly
// asks for direct routing is never refused here, a saved form whose policy
// equals the saved row keeps using the saved binding, and a lookup failure is
// returned instead of treated as an unbound channel.
func checkChannelEgressFormPolicy(ctx context.Context, channelID int, form *dto.ChannelSettings) error {
	if form == nil {
		return nil
	}
	if channelID <= 0 {
		if form == nil || form.EgressNodeMode == "" || form.EgressNodeMode == dto.EgressNodeModeDirect {
			return nil
		}
		return ErrChannelEgressFormSaveRequired
	}
	saved, err := model.GetChannelById(channelID, true)
	if err != nil {
		return err
	}
	if saved == nil {
		return ErrChannelEgressFormSaveRequired
	}
	savedSettings := saved.GetSetting()
	savedBound := savedSettings.EgressNodeMode != "" && savedSettings.EgressNodeMode != dto.EgressNodeModeDirect
	formBound := form != nil && form.EgressNodeMode != "" && form.EgressNodeMode != dto.EgressNodeModeDirect
	if !savedBound {
		// A saved direct or unbound channel has no node binding to bypass;
		// a form that binds one is still refused until saved.
		if formBound {
			return ErrChannelEgressFormSaveRequired
		}
		return nil
	}
	if !formBound || !ChannelEgressPolicyMatches(*form, savedSettings) {
		return ErrChannelEgressFormSaveRequired
	}
	return nil
}

// CheckChannelEgressFormPolicy is the single judge for a console form's
// unsaved egress node policy. It refuses a bound form with
// ErrChannelEgressFormSaveRequired until the channel is saved or its binding
// changes; an empty or direct mode is never refused, and a lookup failure is
// returned rather than treated as an unbound channel.
func CheckChannelEgressFormPolicy(ctx context.Context, channelID int, form *dto.ChannelSettings) error {
	return checkChannelEgressFormPolicy(ctx, channelID, form)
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
	if err := checkChannelEgressFormPolicy(ctx, request.ChannelID, request.FormEgress); err != nil {
		return nil, err
	}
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
	// ChannelEgressDraftSaveFirstMessage is returned to the console when an
	// unsaved or changed form asks a bound egress node to reach an upstream.
	ChannelEgressDraftSaveFirstMessage = "Save the channel before fetching models through the selected egress node"
	channelEgressReasonUnknownNode     = "node_not_found"
	channelEgressReasonNodeDisabled    = "node_disabled"
	channelEgressReasonNodeOffline     = "node_offline"
	channelEgressReasonSyncing         = "config_syncing"
	channelEgressReasonUnreachable     = "node_unreachable"
	channelEgressReasonRefused         = "node_refused"
	channelEgressReasonTargetTooOld    = "node_egress_target_too_old"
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
	for _, reason := range []string{channelEgressReasonUnknownNode, channelEgressReasonNodeDisabled, channelEgressReasonDraftChannel} {
		if strings.Contains(message, reason) {
			return reason
		}
	}
	switch {
	case strings.Contains(message, channelEgressReasonTargetTooOldNote):
		return channelEgressReasonTargetTooOld
	case strings.Contains(message, nodeEgressReasonDisabledChannel):
		return channelEgressReasonNodeDisabled
	case strings.Contains(message, nodeEgressReasonDisabledTarget):
		return channelEgressReasonUnknownNode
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
	// A channel-bound WebSocket keeps its wss scheme; every other purpose is
	// plain HTTPS and must not be smuggled in as a WebSocket URL.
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
	if purpose == ChannelEgressRelayRequest && channelEgressAllowsTaskPluginHost(decision, hostKey) {
		return true
	}
	return slices.Contains(channelEgressOfficialHosts(decision.channel.Type, purpose), hostKey) ||
		channelEgressDefaultHost(decision, purpose, target)
}

// channelEgressAllowsTaskPluginHost reports whether hostKey is one of the
// allowedHosts a task plugin declares for the task plugin this channel is bound
// to. The plugin list comes from the receiver's own registry (loaded from its
// own database by the key stored in the channel's own snapshot), never from the
// request, so a sender cannot widen it. Only a well-formed https host outside
// private, loopback and link-local ranges is accepted; SSRF validation and
// address pinning still run when the bound node dials.
func channelEgressAllowsTaskPluginHost(decision *nodeEgressDecision, hostKey string) bool {
	if decision == nil || decision.settings.TaskPluginKey == "" {
		return false
	}
	if decision.channel.Type != constant.ChannelTypeTaskPlugin && decision.channel.Type != constant.ChannelTypeNewAPI {
		return false
	}
	plugin, ok := jsplugin.DefaultRegistry.Get(decision.settings.TaskPluginKey)
	if !ok || plugin == nil || len(plugin.Meta.AllowedHosts) == 0 {
		return false
	}
	host, port, err := net.SplitHostPort(hostKey)
	if err != nil || host == "" || port == "" {
		return false
	}
	if net.ParseIP(host) != nil || host == "localhost" || strings.HasSuffix(host, ".localhost") || strings.HasSuffix(host, ".local") {
		return false
	}
	for _, allowed := range plugin.Meta.AllowedHosts {
		allowedHost, allowedPort := allowed, "443"
		if splitHost, splitPort, splitErr := net.SplitHostPort(allowed); splitErr == nil {
			allowedHost, allowedPort = splitHost, splitPort
		} else if strings.HasPrefix(allowed, "[") && strings.HasSuffix(allowed, "]") {
			allowedHost = allowed[1 : len(allowed)-1]
		}
		if allowedHost == "" || net.ParseIP(allowedHost) != nil {
			continue
		}
		if _, portErr := strconv.Atoi(allowedPort); portErr != nil {
			continue
		}
		if strings.EqualFold(allowedHost, host) && allowedPort == port {
			return true
		}
	}
	return false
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
