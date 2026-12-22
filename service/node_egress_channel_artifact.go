package service

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"golang.org/x/net/http/httpguts"
)

const (
	// NodeEgressArtifactInternalPath carries a task-owned artifact request to a
	// bound node. It is a separate path so the artifact shape can never be
	// mistaken for a channel relay control.
	NodeEgressArtifactInternalPath = "/api/internal/node-egress-artifact"
	nodeEgressArtifactMaxURL       = 8192
	nodeEgressArtifactMaxIdentity  = 256
)

// ErrChannelEgressArtifactUnavailable reports an artifact hop the receiver
// refused, so a caller can map it to a rejected request instead of a transport
// error.
var ErrChannelEgressArtifactUnavailable = errors.New("channel egress artifact unavailable")

var (
	errChannelEgressArtifactUnavailable = ErrChannelEgressArtifactUnavailable
	// nodeEgressArtifactURLLookup resolves the stored artifact URL of one
	// channel-owned task from the receiver's own database. Tests replace it only
	// to avoid a second database.
	nodeEgressArtifactURLLookup = channelEgressStoredArtifactURL
)

// ChannelEgressArtifactRequest describes one task-owned artifact fetch. The
// receiver resolves TaskIdentity against its own rows and forwards only when the
// requested URL is exactly the URL stored for that task, so a bound channel can
// reach a CDN without turning its node into an open proxy.
type ChannelEgressArtifactRequest struct {
	ChannelID int
	Settings  dto.ChannelSettings
	// TaskIdentity is "<kind>:<id>", where kind is "task" for a generic task and
	// "mj" for a Midjourney task. The receiver looks the row up by channel.
	TaskIdentity string
	Method       string
	URL          string
	// Headers carries the client's own conditional and range headers. Channel
	// credentials never travel here: an artifact is public content.
	Headers map[string]string
}

// nodeEgressArtifactForwardedHeaders is the only set a client's request may
// contribute to an artifact fetch. Range and the validators keep a resumable
// download working; nothing else reaches the upstream.
var nodeEgressArtifactForwardedHeaders = []string{"Range", "If-Range", "If-None-Match", "If-Modified-Since", "Accept"}

// nodeEgressArtifactHeaderCarry keeps the allowed headers the caller actually
// set on the artifact request, which is what the bound node forwards upstream.
func nodeEgressArtifactHeaderCarry(header http.Header) ([]nodeEgressHeader, error) {
	entries := make([]nodeEgressHeader, 0, len(nodeEgressArtifactForwardedHeaders))
	for _, name := range nodeEgressArtifactForwardedHeaders {
		values := header.Values(name)
		if len(values) == 0 {
			continue
		}
		for _, value := range values {
			if !httpguts.ValidHeaderFieldValue(value) || len(value) > 1024 {
				return nil, errChannelEgressArtifactUnavailable
			}
		}
		entries = append(entries, nodeEgressHeader{Name: name, Values: slices.Clone(values)})
	}
	return entries, nil
}

// mergeNodeEgressArtifactHeaders combines the configured client headers with
// the ones actually set on this request, keeping the configured ones on top.
func mergeNodeEgressArtifactHeaders(configured, carried []nodeEgressHeader) []nodeEgressHeader {
	merged := make(map[string][]string, len(configured)+len(carried))
	for _, entry := range carried {
		merged[entry.Name] = slices.Clone(entry.Values)
	}
	for _, entry := range configured {
		merged[entry.Name] = slices.Clone(entry.Values)
	}
	result := make([]nodeEgressHeader, 0, len(merged))
	for name, values := range merged {
		result = append(result, nodeEgressHeader{Name: name, Values: values})
	}
	slices.SortFunc(result, func(a, b nodeEgressHeader) int { return strings.Compare(a.Name, b.Name) })
	return result
}

// ChannelEgressArtifactClient returns the client a task-owned artifact fetch
// must use. A channel with no egress node policy keeps the ordinary proxy-aware
// client; a bound channel reaches the artifact only through its bound node and
// never dials it locally.
func ChannelEgressArtifactClient(ctx context.Context, request ChannelEgressArtifactRequest) (*http.Client, error) {
	if err := request.Settings.NormalizeEgressNodePolicy(); err != nil {
		return nil, channelEgressReasonError(channelEgressReasonInvalidPolicy)
	}
	if !slices.Contains([]string{http.MethodGet, http.MethodHead}, request.Method) {
		return nil, channelEgressReasonError(channelEgressReasonRefused)
	}
	if request.ChannelID <= 0 {
		return nil, channelEgressReasonError(channelEgressReasonDraftChannel)
	}
	if request.TaskIdentity == "" || len(request.TaskIdentity) > nodeEgressArtifactMaxIdentity || request.URL == "" || len(request.URL) > nodeEgressArtifactMaxURL {
		return nil, channelEgressReasonError(channelEgressReasonRefused)
	}
	if _, err := nodeEgressArtifactRequestHeaders(request.Headers); err != nil {
		return nil, channelEgressReasonError(channelEgressReasonRefused)
	}
	target, err := url.Parse(request.URL)
	if err != nil || !strings.EqualFold(target.Scheme, "https") || target.User != nil || target.Hostname() == "" || target.Fragment != "" || nodeEgressUnsafePath(target) {
		return nil, channelEgressReasonError(channelEgressReasonRefused)
	}
	if !(ChannelEgressRequest{ChannelID: request.ChannelID, Settings: request.Settings}).bound() {
		return GetHttpClientWithProxySettings(request.Settings.Proxy, request.Settings)
	}
	decision, snapshot, local, err := nodeEgressChannelDecision(ChannelEgressRequest{
		ChannelID: request.ChannelID, Settings: request.Settings, Purpose: ChannelEgressMedia,
	})
	if err != nil {
		return nil, err
	}
	if local {
		return GetHttpClientWithProxySettings(decision.settings.Proxy, decision.settings)
	}
	now := common.GetTimestamp()
	targets, unsupported := nodeEgressRelayTargetsForPurposeWithSupport(decision, common.GetNodeIdentity().Name, now, ChannelEgressMedia)
	if len(targets) == 0 {
		if unsupported {
			return nil, channelEgressTooOldError()
		}
		return nil, channelEgressReasonError(channelEgressReasonNodeOffline)
	}
	return &http.Client{
		Transport: &nodeEgressArtifactTransport{snapshot: snapshot, request: request, headers: request.Headers, targets: targets, now: now},
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}, nil
}

// nodeEgressArtifactRequest is the signed artifact control. TaskIdentity is
// omitted by an older sender, which never asks for one.
type nodeEgressArtifactRequest struct {
	Version         int                `json:"version"`
	Action          string             `json:"action"`
	Source          string             `json:"source"`
	SourceStartedAt int64              `json:"source_started_at"`
	Target          string             `json:"target"`
	StartedAt       int64              `json:"started_at"`
	Origin          string             `json:"origin"`
	Timestamp       int64              `json:"timestamp"`
	Nonce           string             `json:"nonce"`
	Hop             int                `json:"hop"`
	ChannelID       int                `json:"channel_id"`
	Revision        int64              `json:"revision"`
	ChannelRevision int64              `json:"channel_revision"`
	PolicyDigest    string             `json:"policy_digest"`
	TaskIdentity    string             `json:"task_identity,omitempty"`
	Method          string             `json:"method"`
	URL             string             `json:"url"`
	Host            string             `json:"host"`
	Headers         []nodeEgressHeader `json:"headers,omitempty"`
	MAC             string             `json:"mac"`
}

func (request nodeEgressArtifactRequest) signatureWithMode(domainMode bool) string {
	request.MAC = ""
	encoded, err := common.Marshal(request)
	if err != nil {
		return ""
	}
	return nodeEgressMACWithMode(domainMode, "relay-artifact", "relay-artifact", "1", http.MethodPost, NodeEgressArtifactInternalPath, string(encoded))
}

func (response nodeEgressRelayResponse) artifactSignatureWithMode(domainMode bool, request nodeEgressArtifactRequest) string {
	response.MAC = ""
	encoded, err := common.Marshal(response)
	if err != nil {
		return ""
	}
	return nodeEgressMACWithMode(domainMode, "relay-artifact-response", "relay-artifact-response", request.MAC, string(encoded))
}

type nodeEgressArtifactTransport struct {
	snapshot *model.EgressRuntimeSnapshot
	request  ChannelEgressArtifactRequest
	headers  map[string]string
	targets  []nodeEgressRelayTarget
	now      int64
}

func (transport *nodeEgressArtifactTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Context().Value(nodeEgressHopKey{}) != nil || common.IsSiteReview(req.Context()) {
		return nil, channelEgressReasonError(channelEgressReasonRefused)
	}
	if nodeEgressRuntimeSnapshot() != transport.snapshot {
		return nil, channelEgressReasonError(channelEgressReasonSyncing)
	}
	if !slices.Contains([]string{http.MethodGet, http.MethodHead}, req.Method) || req.URL.String() != transport.request.URL ||
		req.URL.Scheme != "https" || req.URL.User != nil || req.URL.Fragment != "" || nodeEgressUnsafePath(req.URL) || req.ContentLength > 0 {
		return nil, channelEgressReasonError(channelEgressReasonRefused)
	}
	signedHeaders, err := nodeEgressArtifactRequestHeaders(transport.headers)
	if err != nil {
		return nil, channelEgressReasonError(channelEgressReasonRefused)
	}
	carried, err := nodeEgressArtifactHeaderCarry(req.Header)
	if err != nil {
		return nil, channelEgressReasonError(channelEgressReasonRefused)
	}
	headers := mergeNodeEgressArtifactHeaders(signedHeaders, carried)
	sourceName := common.GetNodeIdentity().Name
	source := nodeEgressLiveInstance(sourceName, transport.now)
	if source == nil || source.StartedAt != common.StartTime {
		return nil, channelEgressReasonError(channelEgressReasonSyncing)
	}
	decision, snapshot, _, err := nodeEgressChannelDecision(ChannelEgressRequest{
		ChannelID: transport.request.ChannelID, Settings: transport.request.Settings, Purpose: ChannelEgressMedia,
	})
	if err != nil {
		return nil, err
	}
	if snapshot != transport.snapshot {
		return nil, channelEgressReasonError(channelEgressReasonSyncing)
	}
	candidates := slices.Clone(transport.targets)
	var lastErr error
	for range min(2, len(candidates)) {
		index, indexErr := rand.Int(rand.Reader, big.NewInt(int64(len(candidates))))
		if indexErr != nil {
			return nil, channelEgressReasonError(channelEgressReasonRefused)
		}
		selected := int(index.Int64())
		target := candidates[selected]
		candidates = append(candidates[:selected], candidates[selected+1:]...)
		now := common.GetTimestamp()
		control := nodeEgressArtifactRequest{Version: NodeEgressProtocolVersion, Action: "relay-artifact", Source: sourceName,
			SourceStartedAt: common.StartTime, Target: target.instance.NodeName, StartedAt: target.instance.StartedAt,
			Origin: target.origin, Timestamp: now, Nonce: rand.Text(), Hop: 1, ChannelID: transport.request.ChannelID,
			Revision: decision.revision, ChannelRevision: decision.channelRevision, PolicyDigest: decision.digest,
			TaskIdentity: transport.request.TaskIdentity, Method: req.Method, URL: req.URL.String(), Host: req.Host,
			Headers: headers}
		control.MAC = control.signatureWithMode(target.domainMode)
		response, sendErr := sendNodeEgressArtifact(req, control, decision.settings, target)
		if sendErr == nil {
			return response, nil
		}
		lastErr = sendErr
		if nodeEgressRuntimeSnapshot() != transport.snapshot || req.Context().Err() != nil {
			return nil, sendErr
		}
	}
	if lastErr == nil {
		lastErr = channelEgressReasonError(channelEgressReasonUnreachable)
	}
	return nil, lastErr
}

func sendNodeEgressArtifact(original *http.Request, control nodeEgressArtifactRequest, settings dto.ChannelSettings, target nodeEgressRelayTarget) (*http.Response, error) {
	encoded, err := common.Marshal(control)
	if err != nil || len(encoded) > nodeEgressControlLimit {
		return nil, channelEgressReasonError(channelEgressReasonRefused)
	}
	var prefix [4]byte
	binary.BigEndian.PutUint32(prefix[:], uint32(len(encoded)))
	wire := &nodeEgressWireBody{Reader: io.MultiReader(bytes.NewReader(prefix[:]), bytes.NewReader(encoded)), Closer: http.NoBody}
	request, err := http.NewRequestWithContext(original.Context(), http.MethodPost, target.origin+NodeEgressArtifactInternalPath, wire)
	if err != nil {
		return nil, channelEgressReasonError(channelEgressReasonRefused)
	}
	request.ContentLength, request.GetBody = int64(4+len(encoded)), nil
	request.Header.Set("Content-Type", nodeEgressContentType)
	var client *http.Client
	if target.domainMode {
		client, err = newNodeDomainClient(control.Target, control.Origin)
	} else {
		client, err = nodeEgressHTTPClientFactory(control.Target, control.Origin)
	}
	if err != nil {
		return nil, channelEgressReasonError(channelEgressReasonUnreachable)
	}
	defer client.CloseIdleConnections()
	attemptClient := *client
	attemptClient.Timeout = 0
	attemptClient.Transport = withUpstreamFirstByteTimeout(attemptClient.Transport, EffectiveUpstreamFirstByteTimeoutSeconds(settings))
	attemptClient.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	response, err := attemptClient.Do(request)
	if err != nil {
		return nil, err
	}
	values := response.Header.Values(nodeEgressReplyHeader)
	var metadata []byte
	if len(values) == 1 && len(values[0]) <= base64.RawURLEncoding.EncodedLen(nodeEgressControlLimit) {
		metadata, err = base64.RawURLEncoding.DecodeString(values[0])
	} else {
		err = errChannelEgressArtifactUnavailable
	}
	var reply nodeEgressRelayResponse
	if err != nil || response.StatusCode != http.StatusOK || common.Unmarshal(metadata, &reply) != nil ||
		len(reply.MAC) != sha256.Size*2 || !hmac.Equal([]byte(reply.MAC), []byte(reply.artifactSignatureWithMode(target.domainMode, control))) {
		_ = response.Body.Close()
		return nil, channelEgressReasonError(channelEgressReasonRefused)
	}
	if reply.Failure != "" {
		_ = response.Body.Close()
		return nil, channelEgressReasonError(channelEgressReasonRefused)
	}
	headers, err := nodeEgressRestoreResponseHeaders(reply.Headers)
	if err != nil || reply.Status < 200 || reply.Status > 599 || reply.ContentLength < -1 {
		_ = response.Body.Close()
		return nil, channelEgressReasonError(channelEgressReasonRefused)
	}
	response.Header = headers
	response.StatusCode, response.Status = reply.Status, fmt.Sprintf("%d %s", reply.Status, http.StatusText(reply.Status))
	response.ContentLength, response.Request = reply.ContentLength, original
	response.Proto, response.ProtoMajor, response.ProtoMinor = "HTTP/1.1", 1, 1
	response.Close, response.Uncompressed, response.Trailer, response.TransferEncoding = true, false, nil, nil
	return response, nil
}

// channelEgressStoredArtifactURL returns the artifact URL the receiver itself
// stored for one channel-owned task. An unknown identity, a different channel or
// a discarded artifact is refused rather than guessed.
func channelEgressStoredArtifactURL(ctx context.Context, channelID int, identity string) (string, error) {
	if channelID <= 0 || identity == "" || model.DB == nil {
		return "", errChannelEgressArtifactUnavailable
	}
	kind, rawID, ok := strings.Cut(identity, ":")
	if !ok || rawID == "" || len(rawID) > 191 {
		return "", errChannelEgressArtifactUnavailable
	}
	switch kind {
	case "task":
		var task model.Task
		if err := model.DB.WithContext(ctx).Where("channel_id = ? AND task_id = ?", channelID, rawID).First(&task).Error; err != nil {
			return "", errChannelEgressArtifactUnavailable
		}
		if task.GetResultURL() == "" || task.PrivateData.ResultDiscarded {
			return "", errChannelEgressArtifactUnavailable
		}
		return task.GetResultURL(), nil
	case "mj":
		var task model.Midjourney
		if err := model.DB.WithContext(ctx).Where("channel_id = ? AND mj_id = ?", channelID, rawID).First(&task).Error; err != nil || task.ImageUrl == "" {
			return "", errChannelEgressArtifactUnavailable
		}
		return task.ImageUrl, nil
	}
	return "", errChannelEgressArtifactUnavailable
}

// nodeEgressArtifactHeadersValid checks the signed client header list: only
// range and validator headers may be forwarded, with no credentials.
func nodeEgressArtifactHeadersValid(entries []nodeEgressHeader) error {
	if len(entries) > len(nodeEgressArtifactForwardedHeaders) {
		return errChannelEgressArtifactUnavailable
	}
	seen := make(map[string]bool, len(entries))
	for _, entry := range entries {
		if !slices.Contains(nodeEgressArtifactForwardedHeaders, entry.Name) || seen[entry.Name] ||
			len(entry.Values) == 0 || len(entry.Values) > 8 {
			return errChannelEgressArtifactUnavailable
		}
		seen[entry.Name] = true
		for _, value := range entry.Values {
			if !httpguts.ValidHeaderFieldValue(value) || len(value) > 1024 {
				return errChannelEgressArtifactUnavailable
			}
		}
	}
	return nil
}

// nodeEgressFollowArtifactRedirects follows at most 5 redirects on the bound
// node itself. Every hop must be https, each hop builds a client pinned to that
// hop's host with the dial-time private-address check, and no credential header
// is sent.
func nodeEgressFollowArtifactRedirects(ctx context.Context, factory func(dto.ChannelSettings, *url.URL) *http.Client, settings dto.ChannelSettings, control nodeEgressArtifactRequest, start *url.URL) (*http.Response, error) {
	current := start
	method := control.Method
	for hop := range 6 {
		upstream, err := http.NewRequestWithContext(ctx, method, current.String(), nil)
		if err != nil {
			return nil, err
		}
		for _, entry := range control.Headers {
			for _, value := range entry.Values {
				upstream.Header.Add(entry.Name, value)
			}
		}
		client := factory(settings, current)
		client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		response, err := client.Do(upstream)
		client.CloseIdleConnections()
		if err != nil || response.StatusCode != http.StatusMovedPermanently && response.StatusCode != http.StatusFound &&
			response.StatusCode != http.StatusSeeOther && response.StatusCode != http.StatusTemporaryRedirect && response.StatusCode != http.StatusPermanentRedirect {
			return response, err
		}
		location := response.Header.Get("Location")
		_ = response.Body.Close()
		if hop == 5 || location == "" || len(location) > nodeEgressArtifactMaxURL {
			return nil, errChannelEgressArtifactUnavailable
		}
		next, err := url.Parse(location)
		if err != nil || next.User != nil || next.Fragment != "" {
			return nil, errChannelEgressArtifactUnavailable
		}
		current = current.ResolveReference(next)
		if current.Scheme != "https" || current.User != nil || current.Fragment != "" ||
			current.Hostname() == "" || nodeEgressUnsafePath(current) {
			return nil, errChannelEgressArtifactUnavailable
		}
		if _, err := NodeRelayOrigin("https://" + current.Host); err != nil {
			return nil, errChannelEgressArtifactUnavailable
		}
		if response.StatusCode == http.StatusSeeOther && method != http.MethodHead {
			method = http.MethodGet
		}
	}
	return nil, errChannelEgressArtifactUnavailable
}

// nodeEgressArtifactRequestHeaders keeps only the allowed client headers of the
// artifact request and refuses a header a caller tried to smuggle in.
func nodeEgressArtifactRequestHeaders(raw map[string]string) ([]nodeEgressHeader, error) {
	entries := make([]nodeEgressHeader, 0, len(raw))
	for name, value := range raw {
		canonical := http.CanonicalHeaderKey(name)
		if !slices.Contains(nodeEgressArtifactForwardedHeaders, canonical) || !httpguts.ValidHeaderFieldValue(value) || len(value) > 1024 {
			return nil, errChannelEgressArtifactUnavailable
		}
		entries = append(entries, nodeEgressHeader{Name: canonical, Values: []string{value}})
	}
	slices.SortFunc(entries, func(a, b nodeEgressHeader) int { return strings.Compare(a.Name, b.Name) })
	return entries, nil
}

func nodeEgressArtifactInternalRequest(r *http.Request, expectedOrigin string) bool {
	if r == nil || r.Method != http.MethodPost || r.URL.Path != NodeEgressArtifactInternalPath ||
		(r.URL.RawPath != "" && r.URL.RawPath != NodeEgressArtifactInternalPath) || r.URL.RawQuery != "" ||
		r.Header.Get("Content-Encoding") != "" || r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") != "" ||
		r.Header.Get("X-Security-Proof") != "" {
		return false
	}
	rawOrigin := expectedOrigin
	if rawOrigin == "" {
		rawOrigin = os.Getenv("NODE_RELAY_URL")
	}
	if rawOrigin == "" {
		// A non-domain deployment names its relay address only in the node's own
		// configuration, exactly like the relay endpoint does.
		if local := configuredNodeEgress(); local != nil && local.Ready {
			rawOrigin = local.RelayURL
		}
	}
	origin, err := NodeRelayOrigin(rawOrigin)
	if err != nil {
		return false
	}
	target, err := url.Parse(origin)
	return err == nil && r.Host == target.Host && r.TLS != nil && len(r.TLS.VerifiedChains) > 0 && len(r.TLS.PeerCertificates) > 0
}

// HandleNodeEgressArtifactRelay serves the artifact forwarding endpoint on the
// bound node. It never enters channel distribution, authorization, concurrency,
// retry, accounting or usage handlers.
func HandleNodeEgressArtifactRelay(w http.ResponseWriter, r *http.Request, expectedOrigin string, domainMode bool, localNodeName string, localStartTime int64) {
	if !nodeEgressArtifactInternalRequest(r, expectedOrigin) {
		http.Error(w, "node egress unavailable", http.StatusServiceUnavailable)
		return
	}
	if r.Header.Get("Content-Type") != nodeEgressContentType {
		http.Error(w, "node egress unavailable", http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	defer r.Body.Close()
	var prefix [4]byte
	if _, err := io.ReadFull(r.Body, prefix[:]); err != nil {
		http.Error(w, "node egress unavailable", http.StatusServiceUnavailable)
		return
	}
	size := binary.BigEndian.Uint32(prefix[:])
	if size == 0 || size > nodeEgressControlLimit {
		http.Error(w, "node egress unavailable", http.StatusServiceUnavailable)
		return
	}
	encoded := make([]byte, int(size))
	var control nodeEgressArtifactRequest
	if _, err := io.ReadFull(r.Body, encoded); err != nil || common.Unmarshal(encoded, &control) != nil {
		http.Error(w, "node egress unavailable", http.StatusServiceUnavailable)
		return
	}
	canonical, err := common.Marshal(control)
	now := common.GetTimestamp()
	localOrigin := expectedOrigin
	localReady := false
	if domainMode {
		localDomain := NodeRelayDomain(localNodeName)
		secret := NodeRelayDomainSecret()
		secretReady := len(secret) >= 32
		clear(secret)
		localReady = localDomain != "" && localDomain == expectedOrigin && secretReady && common.RedisEnabled && common.RDB != nil
	} else {
		local := configuredNodeEgress()
		if local != nil {
			localOrigin, localReady = local.RelayURL, local.Ready
		}
	}
	if err != nil || !bytes.Equal(encoded, canonical) || !localReady || localOrigin == "" ||
		control.Version != NodeEgressProtocolVersion || control.Action != "relay-artifact" || control.Hop != 1 ||
		nodeEgressArtifactHeadersValid(control.Headers) != nil ||
		!nodeEgressPeerMatches(r, control.Source) || control.Target != localNodeName || control.Source == control.Target ||
		control.StartedAt != localStartTime || control.SourceStartedAt <= 0 || control.Origin != localOrigin ||
		control.Source == "" || len(control.Source) > 128 || len(control.Nonce) < 20 || len(control.Nonce) > 64 ||
		control.Timestamp < now-60 || control.Timestamp > now+60 ||
		!slices.Contains([]string{http.MethodGet, http.MethodHead}, control.Method) ||
		control.TaskIdentity == "" || len(control.TaskIdentity) > nodeEgressArtifactMaxIdentity ||
		control.URL == "" || len(control.URL) > nodeEgressArtifactMaxURL ||
		len(control.MAC) != sha256.Size*2 || !hmac.Equal([]byte(control.MAC), []byte(control.signatureWithMode(domainMode))) {
		http.Error(w, "node egress unavailable", http.StatusServiceUnavailable)
		return
	}
	snapshot := nodeEgressRuntimeSnapshot()
	if !nodeEgressSnapshotIsCurrent(snapshot) {
		writeNodeEgressRelayStatus(w, nodeEgressStatusSyncing)
		return
	}
	source := nodeEgressActiveInstance(snapshot, control.Source, now)
	target := nodeEgressActiveInstance(snapshot, control.Target, now)
	if source == nil || target == nil || source.StartedAt != control.SourceStartedAt || target.StartedAt != localStartTime {
		writeNodeEgressRelayStatus(w, nodeEgressStatusRejected)
		return
	}
	channel := nodeEgressSnapshotChannel(snapshot, control.ChannelID)
	if channel == nil || channel.Setting == nil {
		writeNodeEgressRelayStatus(w, nodeEgressStatusSyncing)
		return
	}
	var settings dto.ChannelSettings
	if common.UnmarshalJsonStr(*channel.Setting, &settings) != nil {
		writeNodeEgressRelayStatus(w, nodeEgressStatusSyncing)
		return
	}
	decision, err := resolveNodeEgressPolicyForSnapshot(snapshot, control.ChannelID, settings, now, false)
	if err != nil || decision.allowed[control.Target] == nil || decision.digest != control.PolicyDigest {
		writeNodeEgressRelayStatus(w, nodeEgressStatusRejected)
		return
	}
	// The sender names a task, not a destination: only the URL this receiver
	// stored for that same channel-owned task may be forwarded.
	storedURL, err := nodeEgressArtifactURLLookup(r.Context(), control.ChannelID, control.TaskIdentity)
	if err != nil || storedURL != control.URL {
		writeNodeEgressRelayStatus(w, nodeEgressStatusRejected)
		return
	}
	upstreamURL, err := url.Parse(storedURL)
	if err != nil || upstreamURL.Scheme != "https" || upstreamURL.User != nil || upstreamURL.Fragment != "" ||
		upstreamURL.Hostname() == "" || nodeEgressUnsafePath(upstreamURL) {
		writeNodeEgressRelayStatus(w, nodeEgressStatusRejected)
		return
	}
	// net/http fills Request.Host from the URL, so a caller repeats the host it
	// is already fetching. Any other value would select a virtual host the
	// stored URL does not name, and is refused.
	if control.Host != "" && !strings.EqualFold(control.Host, upstreamURL.Host) {
		writeNodeEgressRelayStatus(w, nodeEgressStatusRejected)
		return
	}
	nonceDigest := sha256.Sum256([]byte(control.Source + "\x00" + control.Nonce))
	nonceCtx, cancelNonce := context.WithTimeout(r.Context(), time.Second)
	claimed, nonceErr := common.RDB.SetNX(nonceCtx, "node-egress:nonce:relay-artifact:"+hex.EncodeToString(nonceDigest[:]), "1", 3*time.Minute).Result()
	cancelNonce()
	if nonceErr != nil || !claimed {
		http.Error(w, "node egress unavailable", http.StatusServiceUnavailable)
		return
	}
	ctx := context.WithValue(r.Context(), nodeEgressHopKey{}, 1)
	response, err := nodeEgressFollowArtifactRedirects(ctx, nodeEgressUpstreamClientFactory, decision.settings, control, upstreamURL)
	if err != nil {
		failure := "transport"
		if IsUpstreamFirstByteTimeout(err) {
			failure = "first_byte_timeout"
		}
		reply := nodeEgressRelayResponse{Failure: failure}
		reply.MAC = reply.artifactSignatureWithMode(domainMode, control)
		metadata, _ := common.Marshal(reply)
		w.Header().Set(nodeEgressReplyHeader, base64.RawURLEncoding.EncodeToString(metadata))
		w.WriteHeader(http.StatusOK)
		return
	}
	defer response.Body.Close()
	headers, err := nodeEgressResponseHeaders(response.Header)
	if err != nil || response.StatusCode == http.StatusSwitchingProtocols {
		http.Error(w, "node egress unavailable", http.StatusServiceUnavailable)
		return
	}
	reply := nodeEgressRelayResponse{Status: response.StatusCode, Headers: headers, ContentLength: response.ContentLength, Proto: response.Proto}
	reply.MAC = reply.artifactSignatureWithMode(domainMode, control)
	metadata, err := common.Marshal(reply)
	if err != nil || len(metadata) > nodeEgressControlLimit {
		http.Error(w, "node egress unavailable", http.StatusServiceUnavailable)
		return
	}
	w.Header().Set(nodeEgressReplyHeader, base64.RawURLEncoding.EncodeToString(metadata))
	w.Header().Set("Content-Type", "application/octet-stream")
	w.WriteHeader(http.StatusOK)
	flusher := http.NewResponseController(w)
	if flusher.Flush() != nil {
		return
	}
	buffer := make([]byte, 32<<10)
	for {
		n, readErr := response.Body.Read(buffer)
		if n > 0 {
			if _, err := w.Write(buffer[:n]); err != nil {
				return
			}
			if flusher.Flush() != nil {
				return
			}
		}
		if readErr == io.EOF {
			return
		}
		if readErr != nil {
			// Returning normally would convert a truncated chunked stream into a
			// clean EOF. net/http consumes this sentinel without a panic log.
			panic(http.ErrAbortHandler)
		}
	}
}
