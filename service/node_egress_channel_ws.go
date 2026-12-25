package service

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/gorilla/websocket"
)

const (
	// NodeEgressWSInternalPath is the dedicated internal endpoint that carries a
	// channel-bound upstream WebSocket through a bound egress node.
	NodeEgressWSInternalPath  = "/api/internal/node-egress-ws"
	nodeEgressWSControlHeader = "X-New-Api-Node-Egress-Ws"
	nodeEgressWSSubprotocol   = "new-api.node-egress.ws.v1"
	nodeEgressWSHandshake     = 20 * time.Second
)

// nodeEgressWSRequest is the signed control of one bridged WebSocket. It names
// the channel, the purpose, the exact upstream URL and the headers the relay
// asked for; the receiver validates every field against its own snapshot.
type nodeEgressWSRequest struct {
	Version         int    `json:"version"`
	Action          string `json:"action"`
	Purpose         string `json:"purpose"`
	Source          string `json:"source"`
	SourceStartedAt int64  `json:"source_started_at"`
	Target          string `json:"target"`
	StartedAt       int64  `json:"started_at"`
	Origin          string `json:"origin"`
	Timestamp       int64  `json:"timestamp"`
	Nonce           string `json:"nonce"`
	Hop             int    `json:"hop"`
	ChannelID       int    `json:"channel_id"`
	Revision        int64  `json:"revision"`
	ChannelRevision int64  `json:"channel_revision"`
	PolicyDigest    string `json:"policy_digest"`
	// PolicyDigestVersion selects the scoped digest. Zero is the legacy digest,
	// which an older receiver re-encodes and compares byte for byte, so the
	// field is omitted for it.
	PolicyDigestVersion int                `json:"policy_digest_version,omitempty"`
	URL                 string             `json:"url"`
	Host                string             `json:"host"`
	Headers             []nodeEgressHeader `json:"headers"`
	MAC                 string             `json:"mac"`
}

func (request nodeEgressWSRequest) signatureWithMode(domainMode bool) string {
	request.MAC = ""
	encoded, err := common.Marshal(request)
	if err != nil {
		return ""
	}
	return nodeEgressMACWithMode(domainMode, "relay-ws", "relay-ws", "1", NodeEgressWSInternalPath, string(encoded))
}

// nodeEgressRelayTarget is one node that may carry the request.
type nodeEgressRelayTarget struct {
	instance   *model.SystemInstance
	origin     string
	domainMode bool
}

// DialChannelEgressWebSocket returns a channel-bound upstream WebSocket. A
// channel policy that allows the local node dials directly; otherwise a bound
// node is opened and bridged. A policy that cannot be honored returns an error
// naming the reason and never dials directly.
func DialChannelEgressWebSocket(request ChannelEgressRequest, targetURL string, header http.Header) (*websocket.Conn, error) {
	decision, snapshot, local, err := nodeEgressChannelDecision(request)
	if err != nil {
		return nil, err
	}
	if local {
		return dialNodeEgressUpstreamWebSocket(decision, targetURL, header, request.Settings)
	}
	now := common.GetTimestamp()
	if !ChannelEgressAllowedDestination(decision, request.Purpose, http.MethodGet, targetURL, "") {
		return nil, channelEgressReasonError(channelEgressReasonRefused)
	}
	entries, err := nodeEgressBusinessHeaders(header)
	if err != nil {
		return nil, channelEgressReasonError(channelEgressReasonRefused)
	}
	targets, unsupported := nodeEgressRelayTargetsForPurposeWithSupport(decision, common.GetNodeIdentity().Name, now, request.Purpose)
	if len(targets) == 0 {
		if unsupported {
			return nil, channelEgressTooOldError()
		}
		return nil, channelEgressReasonError(channelEgressReasonNodeOffline)
	}
	var lastErr error
	for range min(2, len(targets)) {
		index, randErr := rand.Int(rand.Reader, big.NewInt(int64(len(targets))))
		if randErr != nil {
			break
		}
		selected := int(index.Int64())
		target := targets[selected]
		targets = append(targets[:selected], targets[selected+1:]...)
		control := nodeEgressWSRequest{Version: NodeEgressProtocolVersion, Action: "relay-ws", Purpose: string(request.Purpose),
			Source: common.GetNodeIdentity().Name, SourceStartedAt: common.StartTime, Target: target.instance.NodeName,
			StartedAt: target.instance.StartedAt, Origin: target.origin, Timestamp: now, Nonce: rand.Text(), Hop: 1,
			ChannelID: request.ChannelID, Revision: decision.revision, ChannelRevision: decision.channelRevision,
			PolicyDigestVersion: NodeEgressDigestVersion, PolicyDigest: decision.digest, URL: targetURL, Headers: entries}
		control.MAC = control.signatureWithMode(target.domainMode)
		connection, dialErr := dialNodeEgressBridge(target, control)
		if dialErr == nil {
			return connection, nil
		}
		lastErr = dialErr
		if nodeEgressRuntimeSnapshot() != snapshot {
			break
		}
	}
	if lastErr == nil {
		lastErr = channelEgressReasonError(channelEgressReasonUnreachable)
	}
	return nil, lastErr
}

// nodeEgressChannelDecision resolves one channel policy and reports whether the
// local node itself carries the request.
func nodeEgressChannelDecision(request ChannelEgressRequest) (*nodeEgressDecision, *model.EgressRuntimeSnapshot, bool, error) {
	if err := request.Settings.NormalizeEgressNodePolicy(); err != nil {
		return nil, nil, false, channelEgressReasonError(channelEgressReasonInvalidPolicy)
	}
	allowDisabled := request.Purpose == ChannelEgressRelayRequest && request.AllowDisabled
	if request.Purpose == "" || !request.Purpose.valid() {
		return nil, nil, false, channelEgressReasonError(channelEgressReasonInvalidPurpose)
	}
	if request.ChannelID <= 0 {
		return nil, nil, false, channelEgressReasonError(channelEgressReasonDraftChannel)
	}
	snapshot := nodeEgressRuntimeSnapshot()
	if !nodeEgressSnapshotIsCurrent(snapshot) {
		return nil, nil, false, channelEgressReasonError(nodeEgressReasonSyncing)
	}
	now := common.GetTimestamp()
	decision, err := resolveNodeEgressPolicyForSnapshot(snapshot, request.ChannelID, request.Settings, now, allowDisabled)
	if err != nil {
		return nil, nil, false, channelEgressReasonError(nodeEgressReasonOf(err))
	}
	sourceName := common.GetNodeIdentity().Name
	source := nodeEgressLiveInstance(sourceName, now)
	if source == nil || source.StartedAt != common.StartTime || !nodeEgressLocalApplied(decision.revision) {
		return nil, nil, false, channelEgressReasonError(nodeEgressReasonSyncing)
	}
	return decision, snapshot, decision.allowed[sourceName] != nil, nil
}

// dialNodeEgressBridge opens the verified outer WebSocket to a bound node.
func dialNodeEgressBridge(target nodeEgressRelayTarget, control nodeEgressWSRequest) (*websocket.Conn, error) {
	encoded, err := common.Marshal(control)
	if err != nil || len(encoded) > nodeEgressControlLimit {
		return nil, channelEgressReasonError(channelEgressReasonRefused)
	}
	dialer := websocket.Dialer{Proxy: nil, HandshakeTimeout: nodeEgressWSHandshake, ReadBufferSize: 32 << 10, WriteBufferSize: 32 << 10,
		Subprotocols: []string{nodeEgressWSSubprotocol}}
	var client *http.Client
	if target.domainMode {
		client, err = newNodeDomainClient(target.instance.NodeName, target.origin)
	} else {
		client, err = nodeEgressHTTPClientFactory(target.instance.NodeName, target.origin)
	}
	if err != nil {
		return nil, channelEgressReasonError(channelEgressReasonUnreachable)
	}
	transport, ok := client.Transport.(*http.Transport)
	if !ok {
		return nil, channelEgressReasonError(channelEgressReasonUnreachable)
	}
	if target.domainMode && transport.DialTLSContext != nil {
		// The domain tunnel's DialTLSContext performs outer TLS plus inner mTLS;
		// carry the WebSocket handshake inside that verified connection so the
		// receiving http.Server can hijack it like a normal upgrade.
		return dialNodeEgressBridgeOverTunnel(dialer, transport.DialTLSContext, target.origin+NodeEgressWSInternalPath, encoded)
	}
	dialer.NetDialContext = transport.DialContext
	dialer.TLSClientConfig = transport.TLSClientConfig
	conn, err := dialNodeEgressBridgeURL(dialer, target.origin+NodeEgressWSInternalPath, encoded)
	if err != nil {
		return nil, channelEgressReasonError(channelEgressReasonUnreachable)
	}
	return conn, nil
}

// dialNodeEgressBridgeURL is the single WebSocket dial of the bridge; tests
// replace it only to trust a loopback test certificate.
var dialNodeEgressBridgeURL = func(dialer websocket.Dialer, rawURL string, control []byte) (*websocket.Conn, error) {
	return dialNodeEgressBridgeDial(dialer, rawURL, control)
}

// dialNodeEgressBridgeDial performs the WebSocket handshake with an already
// configured dialer.
var dialNodeEgressBridgeDial = func(dialer websocket.Dialer, rawURL string, control []byte) (*websocket.Conn, error) {
	wsURL := rawURL
	if strings.HasPrefix(rawURL, "https://") || strings.HasPrefix(rawURL, "http://") {
		wsURL = "wss://" + strings.TrimPrefix(strings.TrimPrefix(rawURL, "https://"), "http://")
	}
	header := http.Header{nodeEgressWSControlHeader: []string{base64.RawURLEncoding.EncodeToString(control)}}
	conn, response, err := dialer.Dial(wsURL, header)
	if response != nil && response.Body != nil {
		_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 1024))
		_ = response.Body.Close()
	}
	if err != nil {
		return nil, err
	}
	return conn, nil
}

// dialNodeEgressBridgeOverTunnel performs one WebSocket handshake inside the
// already verified domain-tunnel connection (outer TLS plus inner mTLS).
var dialNodeEgressBridgeOverTunnel = func(dialer websocket.Dialer, dialTLS func(context.Context, string, string) (net.Conn, error), rawURL string, control []byte) (*websocket.Conn, error) {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return nil, err
	}
	dialer.HandshakeTimeout = time.Duration(nodeEgressWSTunnelHandshake.Load())
	dialer.Proxy = nil
	dialer.NetDialContext = dialTLS
	dialer.NetDialTLSContext = nil
	dialer.TLSClientConfig = nil
	conn, response, err := dialer.Dial("ws://"+parsed.Host+parsed.Path, http.Header{
		nodeEgressWSControlHeader: []string{base64.RawURLEncoding.EncodeToString(control)},
	})
	if response != nil && response.Body != nil {
		_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 1024))
		_ = response.Body.Close()
	}
	if err != nil {
		return nil, err
	}
	return conn, nil
}

// NodeEgressWSHandler serves the internal WebSocket bridge. It only runs on the
// node egress listener or the authenticated domain tunnel, never on a public route.
func NodeEgressWSHandler() http.Handler {
	return nodeEgressWSHandlerForIdentity("", "", 0, false)
}

// nodeEgressWSHandlerForIdentity pins the handler to one node identity, so a
// test or an alternate listener validates the peer it expects.
func nodeEgressWSHandlerForIdentity(expectedOrigin, localNodeName string, localStartTime int64, domainMode bool) http.Handler {
	upgrader := websocket.Upgrader{ReadBufferSize: 32 << 10, WriteBufferSize: 32 << 10,
		Subprotocols: []string{nodeEgressWSSubprotocol},
		CheckOrigin:  func(*http.Request) bool { return true }}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !websocket.IsWebSocketUpgrade(r) {
			http.Error(w, "node egress unavailable", http.StatusServiceUnavailable)
			return
		}
		if r.URL.Path != NodeEgressWSInternalPath || r.URL.RawQuery != "" || r.URL.ForceQuery {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") != "" || r.Header.Get("X-Security-Proof") != "" {
			http.Error(w, "node egress unavailable", http.StatusServiceUnavailable)
			return
		}
		localName := localNodeName
		if localName == "" {
			localName = common.GetNodeIdentity().Name
		}
		localStart := localStartTime
		if localStart <= 0 {
			localStart = common.StartTime
		}
		origin := expectedOrigin
		if origin == "" {
			origin = NodeRelayDomain(localName)
			if origin == "" {
				http.NotFound(w, r)
				return
			}
			domainMode = true
		}
		if !domainMode && r.TLS == nil {
			http.Error(w, "node egress unavailable", http.StatusServiceUnavailable)
			return
		}
		if !common.RedisEnabled || common.RDB == nil {
			http.Error(w, "node egress unavailable", http.StatusServiceUnavailable)
			return
		}
		values := r.Header.Values(nodeEgressWSControlHeader)
		if len(values) != 1 || len(values[0]) > base64.RawURLEncoding.EncodedLen(nodeEgressControlLimit) {
			http.Error(w, "node egress unavailable", http.StatusServiceUnavailable)
			return
		}
		encoded, err := base64.RawURLEncoding.DecodeString(values[0])
		var control nodeEgressWSRequest
		if err != nil || common.Unmarshal(encoded, &control) != nil {
			http.Error(w, "node egress unavailable", http.StatusServiceUnavailable)
			return
		}
		canonical, marshalErr := common.Marshal(control)
		now := common.GetTimestamp()
		if marshalErr != nil || !hmac.Equal(canonical, encoded) || !nodeEgressPeerMatches(r, control.Source) ||
			control.Version != NodeEgressProtocolVersion || control.Action != "relay-ws" || control.Hop != 1 ||
			control.Purpose != string(ChannelEgressWebSocket) || control.Target != localName || control.Source == "" || control.Source == control.Target ||
			len(control.Source) > 128 || control.StartedAt != localStart || control.SourceStartedAt <= 0 || len(control.Nonce) < 20 || len(control.Nonce) > 64 ||
			control.Timestamp < now-60 || control.Timestamp > now+60 || control.Origin != origin || len(control.MAC) != sha256.Size*2 ||
			!hmac.Equal([]byte(control.MAC), []byte(control.signatureWithMode(domainMode))) {
			http.Error(w, "node egress unavailable", http.StatusServiceUnavailable)
			return
		}
		snapshot := nodeEgressSnapshotWait(r.Context())
		source := nodeEgressActiveInstance(snapshot, control.Source, now)
		target := nodeEgressActiveInstance(snapshot, control.Target, now)
		if !nodeEgressSnapshotFresh(snapshot, now) || !nodeEgressSnapshotIsCurrent(snapshot) || source == nil || target == nil || source.StartedAt != control.SourceStartedAt || target.StartedAt != localStart {
			http.Error(w, "node egress unavailable", http.StatusServiceUnavailable)
			return
		}
		var settings dto.ChannelSettings
		for _, channel := range snapshot.Channels {
			if channel.Id == control.ChannelID && channel.Setting != nil {
				_ = common.UnmarshalJsonStr(*channel.Setting, &settings)
			}
		}
		var decision *nodeEgressDecision
		// The scoped digest is computed from the receiver's own rows, so an
		// unrelated write on either side cannot break a live WebSocket bridge.
		// The bridge is newer than the legacy relay shape, so a control without
		// the scoped digest version cannot come from a real sender: an unchanged
		// node has no bridge to send it with. It is refused instead of guessed.
		if control.PolicyDigestVersion != NodeEgressDigestVersion || !nodeEgressLocalApplied(control.Revision) || !nodeEgressLocalChannelsApplied(control.ChannelRevision) {
			http.Error(w, "node egress unavailable", http.StatusServiceUnavailable)
			return
		}
		decision, err = resolveNodeEgressPolicyForSnapshot(snapshot, control.ChannelID, settings, now, false)
		if err != nil || decision.digest != control.PolicyDigest {
			http.Error(w, "node egress unavailable", http.StatusServiceUnavailable)
			return
		}
		if decision.allowed[control.Target] == nil || !ChannelEgressAllowedDestination(decision, ChannelEgressWebSocket, http.MethodGet, control.URL, control.Host) {
			http.Error(w, "node egress unavailable", http.StatusServiceUnavailable)
			return
		}
		headers, err := nodeEgressRestoreHeaders(control.Headers)
		if err != nil {
			http.Error(w, "node egress unavailable", http.StatusServiceUnavailable)
			return
		}
		nonceDigest := sha256.Sum256([]byte(control.Source + "\x00" + control.Nonce))
		nonceCtx, cancel := context.WithTimeout(r.Context(), time.Second)
		claimed, err := common.RDB.SetNX(nonceCtx, "node-egress:nonce:relay-ws:"+hex.EncodeToString(nonceDigest[:]), "1", 3*time.Minute).Result()
		cancel()
		if err != nil || !claimed {
			http.Error(w, "node egress unavailable", http.StatusServiceUnavailable)
			return
		}
		upstream, upstreamErr := dialNodeEgressUpstreamWebSocket(decision, control.URL, headers, settings)
		if upstreamErr != nil {
			http.Error(w, "node egress upstream unavailable", http.StatusBadGateway)
			return
		}
		client, upgradeErr := upgrader.Upgrade(w, r, http.Header{"Cache-Control": []string{"no-store"}})
		if upgradeErr != nil {
			_ = upstream.Close()
			return
		}
		_ = http.NewResponseController(w).SetReadDeadline(time.Time{})
		_ = http.NewResponseController(w).SetWriteDeadline(time.Time{})
		bridgeNodeEgressWebSockets(client, upstream)
	})
}

// dialNodeEgressUpstreamWebSocket dials the real upstream WebSocket. The
// receiving node is already at its hop, so it dials the upstream exactly once
// and never consults an egress policy again.
func dialNodeEgressUpstreamWebSocket(decision *nodeEgressDecision, targetURL string, header http.Header, settings dto.ChannelSettings) (*websocket.Conn, error) {
	target, err := url.Parse(targetURL)
	if err != nil || target.Hostname() == "" {
		return nil, channelEgressReasonError(channelEgressReasonRefused)
	}
	dialer := websocket.Dialer{Proxy: nil, HandshakeTimeout: nodeEgressWSHandshake, ReadBufferSize: 32 << 10, WriteBufferSize: 32 << 10}
	tlsConfig := nodeEgressUpstreamTLSConfig(target)
	if settings.TLSInsecureSkipVerify {
		tlsConfig.InsecureSkipVerify = true
	}
	if strings.TrimSpace(settings.Proxy) != "" {
		proxyURL, _, proxyErr := common.ParseProxyURLRuntime(strings.TrimSpace(settings.Proxy))
		if proxyErr != nil || proxyURL == nil || !nodeEgressProxyDestinationAllowed(target) {
			return nil, channelEgressReasonError(channelEgressReasonInvalidPolicy)
		}
		dialer.Proxy = http.ProxyURL(proxyURL)
		dialer.NetDialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
			return (&net.Dialer{Timeout: 30 * time.Second}).DialContext(ctx, network, address)
		}
		dialer.TLSClientConfig = tlsConfig
	} else {
		// Resolve and validate every candidate IP before dialing, then pin the
		// socket to the validated address the way the HTTP upstream client does.
		dialer.NetDialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
			host, port, splitErr := net.SplitHostPort(address)
			if splitErr != nil || !strings.EqualFold(host, target.Hostname()) {
				return nil, ErrNodeEgressUnavailable
			}
			addresses, lookupErr := net.DefaultResolver.LookupIPAddr(ctx, host)
			if lookupErr != nil || len(addresses) == 0 {
				return nil, ErrNodeEgressUnavailable
			}
			protection := common.SSRFProtection{}
			for _, entry := range addresses {
				ip := entry.IP
				if protection.ValidateResolvedIP(host, ip) != nil || ip.To4() == nil && strings.HasPrefix(ip.String(), "64:ff9b:1:") {
					return nil, ErrNodeEgressUnavailable
				}
			}
			return (&net.Dialer{Timeout: 30 * time.Second}).DialContext(ctx, network, net.JoinHostPort(addresses[0].IP.String(), port))
		}
		dialer.TLSClientConfig = tlsConfig
	}
	clean := header.Clone()
	clean.Del(nodeEgressWSControlHeader)
	conn, err := nodeEgressUpstreamWSDial(dialer, targetURL, clean)
	if err != nil {
		return nil, channelEgressReasonError(channelEgressReasonUnreachable)
	}
	return conn, nil
}

// nodeEgressUpstreamWSDial is the single upstream WebSocket dial of the bound
// node; tests replace it only to pin the target to a local echo server.
var nodeEgressUpstreamWSDial = func(dialer websocket.Dialer, targetURL string, header http.Header) (*websocket.Conn, error) {
	conn, response, err := dialer.Dial(targetURL, header)
	if response != nil && response.Body != nil {
		_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 1024))
		_ = response.Body.Close()
	}
	if err != nil {
		return nil, channelEgressReasonError(channelEgressReasonUnreachable)
	}
	return conn, nil
}

// bridgeNodeEgressWebSockets forwards frames in both directions until either
// side closes. The close frame of the side that ended is passed on, so the
// other side sees the same close code as on a direct connection. Every
// goroutine it starts ends when the first close completes, so a dropped node,
// upstream or client leaves nothing running.
func bridgeNodeEgressWebSockets(client, upstream *websocket.Conn) {
	pump := func(source, destination *websocket.Conn) {
		defer func() {
			_ = client.Close()
			_ = upstream.Close()
		}()
		for {
			messageType, reader, err := source.NextReader()
			if err != nil {
				code, text := websocket.CloseGoingAway, ""
				var closed *websocket.CloseError
				// An abnormal closure is a dropped connection and has no frame.
				if errors.As(err, &closed) && closed.Code != websocket.CloseAbnormalClosure {
					code, text = closed.Code, closed.Text
				}
				_ = destination.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(code, text), time.Now().Add(time.Second))
				return
			}
			writer, err := destination.NextWriter(messageType)
			if err != nil {
				return
			}
			if _, err := io.Copy(writer, reader); err != nil {
				_ = writer.Close()
				return
			}
			if err := writer.Close(); err != nil {
				return
			}
		}
	}
	go pump(client, upstream)
	pump(upstream, client)
}
