package service

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"maps"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"golang.org/x/net/http/httpguts"
)

const (
	NodeEgressProtocolVersion    = 1
	NodeEgressInternalPath       = "/api/internal/node-egress-relay"
	nodeEgressProbeTimeout       = 4 * time.Second
	nodeEgressDomainProbeTimeout = 10 * time.Second
	// The domain path may spend the full probe timeout before it answers. A
	// round that is shorter than that timeout overlaps itself; every target is
	// timed independently inside the round, so one slow node cannot delay the
	// others. The record stays valid for three rounds, matching the failure
	// threshold, so a still-working target survives one or two slow rounds.
	nodeEgressProbeRefreshInterval = 20 * time.Second
	nodeEgressProbeMaxAge          = 3 * nodeEgressProbeRefreshInterval
	nodeEgressProbePageSize        = 64
	nodeEgressProbeMaxPages        = 4
	nodeEgressProbeConcurrency     = 64

	// nodeEgressProbeFailureThreshold is how many consecutive failures turn a
	// reachable target into a failed one. A single timeout must not erase a
	// working node from the list while its result is still valid.
	nodeEgressProbeFailureThreshold = 3

	// nodeEgressProbeRecordTTL keeps a probe result long enough to survive a
	// refresh, an instance restart and an observer switch, so the list shows the
	// same recent result on every instance.
	nodeEgressProbeRecordTTL = 7 * 24 * time.Hour

	// Probe states are what the console shows. They are separate from the local
	// forwarding eligibility, which is never derived from another instance.
	NodeEgressProbeStateOnline  = "online"
	NodeEgressProbeStateFailed  = "failed"
	NodeEgressProbeStateSyncing = "syncing"
	NodeEgressProbeStateUnknown = "unknown"

	// NodeEgressDigestVersion scopes the forwarding digest to the channel and
	// the endpoints it references. Version 0 is the legacy digest, whose global
	// revision equality remains required for compatibility with old nodes. A
	// heartbeat advertises this version so a sender picks a wire format the
	// receiver can decode.
	NodeEgressDigestVersion = 2

	// nodeEgressClockSkewSeconds is how far ahead of this node a peer heartbeat
	// may be and still count as live. Cluster machines drift; a strict
	// now >= LastSeenAt turns a one-second lead into an outage.
	nodeEgressClockSkewSeconds int64 = 30

	// NodeEgressClockSkewSeconds is the shared heartbeat tolerance used by the
	// console and the relay path.
	NodeEgressClockSkewSeconds = nodeEgressClockSkewSeconds
)

// How long a sender waits, before writing anything, for a refreshed runtime
// snapshot after a channel revision was applied by the sync topic but not yet
// republished. Variables so a test can shorten them.
var (
	nodeEgressSnapshotWaitWindow   = 2 * time.Second
	nodeEgressSnapshotPollInterval = 50 * time.Millisecond
	// nodeEgressWSReadLimit bounds the pre-upgrade HTTP handshake, never an
	// established WebSocket bridge, which can stay idle far longer.
	nodeEgressWSReadLimit atomic.Int64
	// nodeEgressWSTunnelHandshake bounds the tunnel dial used to open a
	// WebSocket bridge.
	nodeEgressWSTunnelHandshake atomic.Int64
)

// Forwarding failure reasons. They name the concrete cause in the relay error
// and never carry a key, signature, token or request body.
const (
	nodeEgressReasonSyncing         = "configuration syncing"
	nodeEgressReasonRejected        = "node rejected the request"
	nodeEgressReasonOffline         = "target node is offline"
	nodeEgressReasonDisabledChannel = "channel is disabled"
	nodeEgressReasonNotConfigured   = "channel has no egress node policy"
	nodeEgressReasonDisabledTarget  = "target node is disabled for this channel"
	nodeEgressStatusHeader          = "X-New-Api-Node-Egress-Status"
	nodeEgressStatusSyncing         = "syncing"
	nodeEgressStatusRejected        = "rejected"
	nodeEgressReasonMissingRelayURL = "target node has no relay address"
	nodeEgressReasonTimeout         = "relay connection timed out"
	nodeEgressReasonUnreachable     = "relay connection failed"
	nodeEgressReasonLocal           = "local egress is unavailable"
)

// Policy verdicts are shared by the sender and the receiver so both sides agree
// on when a request may be forwarded and when the configuration is merely
// still propagating.
type nodeEgressPolicyState int

const (
	nodeEgressPolicyAccept nodeEgressPolicyState = iota
	nodeEgressPolicySyncing
	nodeEgressPolicyReject
	// nodeEgressPolicyLegacy is a sender that predates the scoped digest: its
	// request carries version 0 and must still match applied revisions.
	nodeEgressPolicyLegacy
)

type nodeEgressPolicyCheck struct {
	state    nodeEgressPolicyState
	reason   string
	decision *nodeEgressDecision
}

// errNodeEgressSyncing marks a receiver answer that says only the sender's
// configuration view is behind; the sender retries with backoff.
var errNodeEgressSyncing = errors.New(nodeEgressReasonSyncing)

// errNodeEgressRejected marks a receiver answer that will never succeed by
// retrying the same request.
var errNodeEgressRejected = errors.New(nodeEgressReasonRejected)

// nodeEgressFailure carries the concrete cause while staying recognisable as
// node egress unavailability, so callers can both name the reason and test it
// with errors.Is.
type nodeEgressFailure struct {
	reason string
}

func (failure *nodeEgressFailure) Error() string { return failure.reason }

func (failure *nodeEgressFailure) Unwrap() error { return ErrNodeEgressUnavailable }

var ErrNodeEgressUnavailable = errors.New("node egress is unavailable")
var nodeEgressReceiverReady atomic.Bool

// NodeRelayOrigin accepts only a dedicated HTTPS origin from node-owned
// configuration. Display addresses, request headers and channel proxies are not
// inputs to this boundary. Certificate verification is never disabled.
func NodeRelayOrigin(raw string) (string, error) {
	if raw == "" || len(raw) > 2048 || strings.TrimSpace(raw) != raw || strings.ContainsAny(raw, "\\?#%") || strings.ContainsFunc(raw, unicode.IsControl) {
		return "", ErrNodeEgressUnavailable
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Scheme != "https" || parsed.Hostname() == "" || parsed.User != nil || parsed.Opaque != "" || parsed.Path != "" && parsed.Path != "/" {
		return "", ErrNodeEgressUnavailable
	}
	if port := parsed.Port(); port != "" {
		value, err := strconv.Atoi(port)
		if err != nil || value < 1 || value > 65535 || strconv.Itoa(value) != port {
			return "", ErrNodeEgressUnavailable
		}
	}
	for _, char := range parsed.Hostname() {
		if char > unicode.MaxASCII || !(char >= 'a' && char <= 'z' || char >= 'A' && char <= 'Z' || char >= '0' && char <= '9' || strings.ContainsRune(".-:", char)) {
			return "", ErrNodeEgressUnavailable
		}
	}
	return "https://" + strings.ToLower(parsed.Host), nil
}

func nodeEgressSigningKey() []byte {
	secret := os.Getenv("NODE_RELAY_SECRET")
	if len(secret) < 32 {
		return nil
	}
	derive := hmac.New(sha256.New, []byte(secret))
	derive.Write([]byte("new-api/node-egress/v1"))
	return derive.Sum(nil)
}

func configuredNodeEgress() *SystemInstanceEgressInfo {
	raw := os.Getenv("NODE_RELAY_URL")
	if raw == "" {
		return nil
	}
	origin, err := NodeRelayOrigin(raw)
	if err != nil {
		return nil
	}
	return &SystemInstanceEgressInfo{RelayURL: origin, Ready: nodeEgressReceiverReady.Load() && len(nodeEgressSigningKey()) != 0 && common.RedisEnabled && common.RDB != nil,
		ProtocolVersion: NodeEgressProtocolVersion, Purposes: nodeEgressAdvertisedPurposes()}
}

// nodeEgressAdvertisedPurposes lists the channel purposes this build can serve
// as a bound egress node. A sender refuses a purpose a target does not list, so
// a node running an older protocol is never sent a control with a new field.
func nodeEgressAdvertisedPurposes() []string {
	purposes := make([]string, 0, len(channelEgressPurposes))
	for _, purpose := range channelEgressPurposes {
		purposes = append(purposes, string(purpose))
	}
	return purposes
}

type nodeEgressReadyListener struct {
	net.Listener
	ready chan struct{}
	once  sync.Once
}

func (listener *nodeEgressReadyListener) Accept() (net.Conn, error) {
	listener.once.Do(func() { close(listener.ready) })
	return listener.Listener.Accept()
}

// StartNodeEgressRelayServer starts the internal listener only when its origin,
// bind address, mTLS material and shared replay store are explicitly configured.
func StartNodeEgressRelayServer(ctx context.Context) error {
	nodeEgressReceiverReady.Store(false)
	if ctx == nil || ctx.Err() != nil {
		return ErrNodeEgressUnavailable
	}
	origin, err := NodeRelayOrigin(os.Getenv("NODE_RELAY_URL"))
	if err != nil {
		return ErrNodeEgressUnavailable
	}
	parsedOrigin, err := url.Parse(origin)
	if err != nil {
		return ErrNodeEgressUnavailable
	}
	listenAddress := os.Getenv("NODE_RELAY_LISTEN_ADDR")
	if listenAddress == "" || len(nodeEgressSigningKey()) == 0 || !common.RedisEnabled || common.RDB == nil {
		return ErrNodeEgressUnavailable
	}
	_, listenPort, err := net.SplitHostPort(listenAddress)
	if err != nil {
		return ErrNodeEgressUnavailable
	}
	originPort := parsedOrigin.Port()
	if originPort == "" {
		originPort = "443"
	}
	if listenPort != originPort {
		return ErrNodeEgressUnavailable
	}
	if _, err := nodeEgressNodeURI(common.GetNodeIdentity().Name); err != nil {
		return ErrNodeEgressUnavailable
	}
	snapshot := nodeEgressRuntimeSnapshot()
	if snapshot == nil || !nodeEgressSnapshotIsCurrent(snapshot) {
		return ErrNodeEgressUnavailable
	}
	tlsConfig, err := nodeEgressServerTLSConfig()
	if err != nil {
		return ErrNodeEgressUnavailable
	}
	pingCtx, cancelPing := context.WithTimeout(ctx, time.Second)
	err = common.RDB.Ping(pingCtx).Err()
	cancelPing()
	if err != nil {
		return ErrNodeEgressUnavailable
	}
	listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp", listenAddress)
	if err != nil {
		return ErrNodeEgressUnavailable
	}
	server := &http.Server{Handler: NodeEgressRelayHandler(), TLSConfig: tlsConfig, ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 32 << 10}
	readyListener := &nodeEgressReadyListener{Listener: tls.NewListener(listener, tlsConfig), ready: make(chan struct{})}
	go func() {
		<-ctx.Done()
		nodeEgressReceiverReady.Store(false)
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = server.Shutdown(shutdownCtx)
	}()
	go func() {
		if err := server.Serve(readyListener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			common.SysError(common.LogText("node egress relay listener stopped"))
		}
		nodeEgressReceiverReady.Store(false)
	}()
	select {
	case <-readyListener.ready:
		nodeEgressReceiverReady.Store(true)
		return nil
	case <-ctx.Done():
		_ = server.Close()
		return ErrNodeEgressUnavailable
	}
}

// nodeEgressMACForPurpose derives independent HMAC keys for request, response
// and probe messages so a valid proof in one protocol role cannot be reused in another.
func nodeEgressMACForPurpose(purpose string, fields ...string) string {
	secret := os.Getenv("NODE_RELAY_SECRET")
	if len(secret) < 32 {
		return ""
	}
	derive := hmac.New(sha256.New, []byte(secret))
	derive.Write([]byte("new-api/node-egress/v1/" + purpose))
	mac := hmac.New(sha256.New, derive.Sum(nil))
	for _, field := range fields {
		mac.Write([]byte(strconv.Itoa(len(field))))
		mac.Write([]byte{':'})
		mac.Write([]byte(field))
	}
	return hex.EncodeToString(mac.Sum(nil))
}

type nodeEgressProbeRequest struct {
	Version         int    `json:"version"`
	Action          string `json:"action"`
	Source          string `json:"source"`
	SourceStartedAt int64  `json:"source_started_at"`
	Target          string `json:"target"`
	StartedAt       int64  `json:"started_at"`
	Origin          string `json:"origin"`
	Timestamp       int64  `json:"timestamp"`
	Nonce           string `json:"nonce"`
	MAC             string `json:"mac"`
}

type nodeEgressProbeResponse struct {
	Version   int    `json:"version"`
	Node      string `json:"node"`
	StartedAt int64  `json:"started_at"`
	Ready     bool   `json:"ready"`
	MAC       string `json:"mac"`
}

func (request nodeEgressProbeRequest) signature() string {
	return nodeEgressMACForPurpose("probe-request", "probe", "1", http.MethodPost, NodeEgressInternalPath, request.Source, strconv.FormatInt(request.SourceStartedAt, 10), request.Target,
		strconv.FormatInt(request.StartedAt, 10), request.Origin, strconv.FormatInt(request.Timestamp, 10), request.Nonce)
}

func nodeEgressProbeResponseMAC(request nodeEgressProbeRequest, ready bool) string {
	return nodeEgressMACForPurpose("probe-response", "probe-response", request.signature(), strconv.FormatBool(ready))
}

func nodeEgressNodeURI(nodeName string) (string, error) {
	if nodeName == "" || len(nodeName) > 128 {
		return "", ErrNodeEgressUnavailable
	}
	for _, char := range nodeName {
		if !(char >= 'a' && char <= 'z' || char >= 'A' && char <= 'Z' || char >= '0' && char <= '9' || char == '.' || char == '_' || char == '-') {
			return "", ErrNodeEgressUnavailable
		}
	}
	return (&url.URL{Scheme: "spiffe", Host: "new-api", Path: "/node/" + nodeName}).String(), nil
}

func nodeEgressCertificateNodeName(certificate *x509.Certificate) (string, bool) {
	if certificate == nil || len(certificate.URIs) != 1 || certificate.URIs[0] == nil {
		return "", false
	}
	uri := certificate.URIs[0]
	if uri.Scheme != "spiffe" || uri.Host != "new-api" || uri.User != nil || uri.Opaque != "" || uri.RawQuery != "" || uri.ForceQuery || uri.Fragment != "" {
		return "", false
	}
	nodeName, ok := strings.CutPrefix(uri.Path, "/node/")
	if !ok {
		return "", false
	}
	expected, err := nodeEgressNodeURI(nodeName)
	return nodeName, err == nil && uri.String() == expected
}

func nodeEgressCertificateMatchesNode(certificate *x509.Certificate, nodeName string) bool {
	actual, ok := nodeEgressCertificateNodeName(certificate)
	return ok && actual == nodeName
}

func nodeEgressTLSMaterial() (tls.Certificate, *x509.CertPool, error) {
	certificatePath, keyPath, caPath := os.Getenv("NODE_RELAY_TLS_CERT"), os.Getenv("NODE_RELAY_TLS_KEY"), os.Getenv("NODE_RELAY_TLS_CA")
	if certificatePath == "" || keyPath == "" || caPath == "" {
		return tls.Certificate{}, nil, ErrNodeEgressUnavailable
	}
	certificate, err := tls.LoadX509KeyPair(certificatePath, keyPath)
	if err != nil || len(certificate.Certificate) == 0 {
		return tls.Certificate{}, nil, ErrNodeEgressUnavailable
	}
	certificate.Leaf, err = x509.ParseCertificate(certificate.Certificate[0])
	if err != nil || !nodeEgressCertificateMatchesNode(certificate.Leaf, common.GetNodeIdentity().Name) {
		return tls.Certificate{}, nil, ErrNodeEgressUnavailable
	}
	caPEM, err := os.ReadFile(caPath)
	if err != nil {
		return tls.Certificate{}, nil, ErrNodeEgressUnavailable
	}
	roots := x509.NewCertPool()
	trustedCA := false
	for len(caPEM) > 0 {
		block, rest := pem.Decode(caPEM)
		if block == nil {
			break
		}
		caPEM = rest
		if block.Type == "CERTIFICATE" {
			trustedCA = roots.AppendCertsFromPEM(pem.EncodeToMemory(block)) || trustedCA
		}
	}
	if !trustedCA {
		return tls.Certificate{}, nil, ErrNodeEgressUnavailable
	}
	return certificate, roots, nil
}

func nodeEgressServerTLSConfig() (*tls.Config, error) {
	certificate, roots, err := nodeEgressTLSMaterial()
	if err != nil {
		return nil, err
	}
	return &tls.Config{
		MinVersion:   tls.VersionTLS12,
		Certificates: []tls.Certificate{certificate},
		ClientAuth:   tls.RequireAndVerifyClientCert,
		ClientCAs:    roots,
		VerifyConnection: func(state tls.ConnectionState) error {
			if len(state.PeerCertificates) == 0 || len(state.VerifiedChains) == 0 {
				return ErrNodeEgressUnavailable
			}
			if _, ok := nodeEgressCertificateNodeName(state.PeerCertificates[0]); !ok {
				return ErrNodeEgressUnavailable
			}
			return nil
		},
	}, nil
}

func nodeEgressClientTLSConfig(targetNode, origin string) (*tls.Config, error) {
	if _, err := nodeEgressNodeURI(targetNode); err != nil {
		return nil, err
	}
	parsed, err := url.Parse(origin)
	if err != nil || parsed.Scheme != "https" || parsed.Hostname() == "" {
		return nil, ErrNodeEgressUnavailable
	}
	certificate, roots, err := nodeEgressTLSMaterial()
	if err != nil {
		return nil, err
	}
	return &tls.Config{
		MinVersion:   tls.VersionTLS12,
		RootCAs:      roots,
		Certificates: []tls.Certificate{certificate},
		ServerName:   parsed.Hostname(),
		VerifyConnection: func(state tls.ConnectionState) error {
			if len(state.PeerCertificates) == 0 || len(state.VerifiedChains) == 0 || !nodeEgressCertificateMatchesNode(state.PeerCertificates[0], targetNode) {
				return ErrNodeEgressUnavailable
			}
			return nil
		},
	}, nil
}

// newNodeEgressClient never inherits environment/channel proxies or upstream TLS
// options. Dedicated private node addresses are allowed; local, metadata and
// link-local destinations are not. DNS is checked and pinned on the actual dial.
func newNodeEgressClient(targetNode, origin string) (*http.Client, error) {
	tlsConfig, err := nodeEgressClientTLSConfig(targetNode, origin)
	if err != nil {
		return nil, err
	}
	transport := &http.Transport{Proxy: nil, DisableKeepAlives: true, DisableCompression: true, ResponseHeaderTimeout: nodeEgressProbeTimeout, TLSClientConfig: tlsConfig,
		DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(address)
			if err != nil {
				return nil, &nodeEgressBeforeWriteError{}
			}
			addresses, err := net.DefaultResolver.LookupIPAddr(ctx, host)
			if err != nil || len(addresses) == 0 {
				return nil, &nodeEgressBeforeWriteError{}
			}
			for _, address := range addresses {
				ip := address.IP.To4()
				if ip == nil || !ip.IsGlobalUnicast() || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified() || ip.IsMulticast() ||
					ip.String() == "fd00:ec2::254" || strings.HasPrefix(ip.String(), "64:ff9b:") {
					return nil, &nodeEgressBeforeWriteError{}
				}
			}
			conn, err := (&net.Dialer{Timeout: nodeEgressProbeTimeout}).DialContext(ctx, network, net.JoinHostPort(addresses[0].IP.To4().String(), port))
			if err != nil {
				return nil, &nodeEgressBeforeWriteError{}
			}
			return conn, nil
		}}
	applyHTTP1Force(transport)
	transport.DisableKeepAlives = true
	return &http.Client{Transport: transport, Timeout: nodeEgressProbeTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}, nil
}

var (
	nodeEgressHTTPClientFactory     = newNodeEgressClient
	nodeEgressProbeRunner           = ProbeNodeEgress
	nodeEgressSnapshotPublication   atomic.Pointer[nodeEgressPublication]
	nodeEgressRuntimeSnapshot       = currentNodeEgressRuntimeSnapshot
	nodeEgressUpstreamClientFactory = newNodeEgressUpstreamClient
	nodeEgressRelaySender           = sendNodeEgressWithMode
	nodeEgressSyncingRetryWindowVar = 5 * time.Second
	// nodeEgressInstanceLookup resolves a node's live heartbeat row through the
	// short shared cache. Tests replace it to isolate liveness from a snapshot's
	// older heartbeat copy.
	nodeEgressInstanceLookup = lookupNodeEgressInstanceCached
	nodeEgressSnapshotWait   = waitForCurrentNodeEgressSnapshot
)

// nodeEgressHeartbeatCache keeps the last heartbeat reads for one or two seconds.
// Every forwarded request and every probe needs the current liveness and the
// digest capability of a peer, and a per-request row read would multiply that
// cost by the request rate. A failed read reuses the snapshot's still-valid
// heartbeat instead of turning a transient database error into an outage.
var nodeEgressHeartbeatCache = struct {
	sync.Mutex
	entries map[string]nodeEgressHeartbeatEntry
}{entries: make(map[string]nodeEgressHeartbeatEntry)}

// nodeEgressHeartbeatReader reads one registry row. Tests replace it to count
// reads without a database.
var nodeEgressHeartbeatReader = readNodeEgressInstance

type nodeEgressHeartbeatEntry struct {
	instance *model.SystemInstance
	expires  int64
}

const nodeEgressHeartbeatCacheSeconds int64 = 2

// lookupNodeEgressInstanceCached is the production heartbeat reader: a short
// shared cache in front of the registry row, keyed by node name.
func lookupNodeEgressInstanceCached(nodeName string, now int64) *model.SystemInstance {
	if nodeName == "" {
		return nil
	}
	nodeEgressHeartbeatCache.Lock()
	entry, cached := nodeEgressHeartbeatCache.entries[nodeName]
	if cached && now <= entry.expires {
		nodeEgressHeartbeatCache.Unlock()
		return entry.instance
	}
	nodeEgressHeartbeatCache.Unlock()
	instance, err := nodeEgressHeartbeatReader(nodeName)
	if err != nil {
		if cached && entry.instance != nil {
			return entry.instance
		}
		return nil
	}
	if instance != nil {
		copy := *instance
		instance = &copy
	}
	nodeEgressHeartbeatCache.Lock()
	for name, stale := range nodeEgressHeartbeatCache.entries {
		if now > stale.expires+nodeEgressHeartbeatCacheSeconds {
			delete(nodeEgressHeartbeatCache.entries, name)
		}
	}
	nodeEgressHeartbeatCache.entries[nodeName] = nodeEgressHeartbeatEntry{instance: instance, expires: now + nodeEgressHeartbeatCacheSeconds}
	nodeEgressHeartbeatCache.Unlock()
	return instance
}

// lookupNodeEgressInstanceFresh reads the registry row and reports whether the
// read itself succeeded, so a caller can fall back to the snapshot instead of
// treating a failed read as an offline node.
func lookupNodeEgressInstanceFresh(nodeName string) (*model.SystemInstance, error) {
	instance, err := nodeEgressHeartbeatReader(nodeName)
	if err != nil {
		return nil, err
	}
	if instance == nil {
		return nil, ErrNodeEgressUnavailable
	}
	return instance, nil
}

func readNodeEgressInstance(nodeName string) (*model.SystemInstance, error) {
	if model.DB == nil || nodeName == "" {
		return nil, ErrNodeEgressUnavailable
	}
	var instance model.SystemInstance
	if err := model.DB.Where("node_name = ?", nodeName).Take(&instance).Error; err != nil {
		return nil, ErrNodeEgressUnavailable
	}
	return &instance, nil
}

// nodeEgressHeartbeatLive reports whether a heartbeat row is current. A clock a
// few seconds ahead of this node must not read as offline: two machines drifting
// by one second would otherwise fail every request between them.
func nodeEgressHeartbeatLive(instance *model.SystemInstance, now int64) bool {
	if instance == nil || instance.StartedAt <= 0 || instance.LastSeenAt <= 0 {
		return false
	}
	if instance.LastSeenAt > now+nodeEgressClockSkewSeconds {
		return false
	}
	return now-instance.LastSeenAt <= model.SystemInstanceStaleAfterSeconds
}

// nodeEgressLiveInstance is the forwarding-path heartbeat reader: a cached row
// still has to be live when it is used.
func nodeEgressLiveInstance(nodeName string, now int64) *model.SystemInstance {
	instance := nodeEgressInstanceLookup(nodeName, now)
	if !nodeEgressHeartbeatLive(instance, now) {
		return nil
	}
	return instance
}

type nodeEgressPublication struct {
	runtime         *model.EgressRuntimeSnapshot
	channelRevision int64
	// awsRegions holds only the parsed region names of AWS channels. The
	// channel keys themselves never enter the snapshot, digest or logs.
	awsRegions map[int]map[string]bool
}

func currentNodeEgressRuntimeSnapshot() *model.EgressRuntimeSnapshot {
	publication := nodeEgressSnapshotPublication.Load()
	if publication == nil {
		return nil
	}
	return publication.runtime
}

var nodeEgressSnapshotPublishMu sync.Mutex

// PublishNodeEgressRuntimeSnapshot leaves the last known-good runtime in place
// if channel or egress configuration changes while its independent rows load.
func PublishNodeEgressRuntimeSnapshot(ctx context.Context) error {
	nodeEgressSnapshotPublishMu.Lock()
	defer nodeEgressSnapshotPublishMu.Unlock()
	for range 3 {
		before, err := model.GetLatestSyncRevisions()
		if err != nil {
			return ErrNodeEgressUnavailable
		}
		if err := model.PublishEgressRuntimeSnapshot(ctx); err != nil {
			return err
		}
		base := model.CurrentEgressRuntimeSnapshot()
		if base == nil || model.DB == nil {
			return ErrNodeEgressUnavailable
		}
		runtime := *base
		runtime.Endpoints = slices.Clone(base.Endpoints)
		runtime.Groups = slices.Clone(base.Groups)
		runtime.Members = slices.Clone(base.Members)
		runtime.NodeDomains = maps.Clone(base.NodeDomains)
		runtime.Instances = make([]*model.SystemInstance, len(base.Instances))
		for index, instance := range base.Instances {
			if instance != nil {
				copy := *instance
				runtime.Instances[index] = &copy
			}
		}
		// The model-owned generic snapshot intentionally stays small. The
		// transport owner enriches only the fields needed to revalidate upstream
		// origins, and publishes this copy only after revision fencing succeeds.
		runtime.Channels = make([]model.Channel, 0)
		if err := model.DB.WithContext(ctx).Select("id", "type", "base_url", "setting", "status", "settings", "header_override").Order("id").Find(&runtime.Channels).Error; err != nil {
			return ErrNodeEgressUnavailable
		}
		awsRegions, err := loadNodeEgressAWSRegions(ctx)
		if err != nil {
			return ErrNodeEgressUnavailable
		}
		after, err := model.GetLatestSyncRevisions()
		if err != nil {
			return ErrNodeEgressUnavailable
		}
		if runtime.Revision == after[model.SyncTopicEgress] && before[model.SyncTopicEgress] == after[model.SyncTopicEgress] && before[model.SyncTopicChannels] == after[model.SyncTopicChannels] {
			runtime.LoadedAt = time.Now().Unix()
			nodeEgressSnapshotPublication.Store(&nodeEgressPublication{runtime: &runtime, channelRevision: after[model.SyncTopicChannels], awsRegions: awsRegions})
			return nil
		}
	}
	return ErrNodeEgressUnavailable
}

func nodeEgressSnapshotIsCurrent(snapshot *model.EgressRuntimeSnapshot) bool {
	publication := nodeEgressSnapshotPublication.Load()
	if publication == nil || publication.runtime != snapshot {
		return false
	}
	state := NodeSyncStates()[model.SyncTopicChannels]
	egressState := NodeSyncStates()[model.SyncTopicEgress]
	return state.AppliedAt > 0 && state.Revision == publication.channelRevision && state.Error == "" && egressState.AppliedAt > 0 && egressState.Revision == snapshot.Revision && egressState.Error == ""
}

func StartNodeEgressRuntimeSnapshotRefresh(ctx context.Context) {
	go func() {
		ticker := time.NewTicker(30 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if PublishNodeEgressRuntimeSnapshot(ctx) != nil {
					common.SysError(common.LogText("node egress runtime snapshot refresh failed"))
				}
			}
		}
	}()
}

func StartNodeEgressProbeRefresh(ctx context.Context) {
	go func() {
		refreshNodeEgressProbes(ctx)
		ticker := time.NewTicker(nodeEgressProbeRefreshInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				refreshNodeEgressProbes(ctx)
			}
		}
	}()
}

// refreshNodeEgressProbes runs one background round. A round answers only
// whether a node can be reached; a snapshot that lags its sync topic, or is not
// published yet, must not suspend probing, otherwise a channel change hides the
// real state of every node until the next publication.
func refreshNodeEgressProbes(ctx context.Context) int {
	if ctx.Err() != nil || !nodeEgressProbeRefreshMu.TryLock() {
		return 0
	}
	defer nodeEgressProbeRefreshMu.Unlock()
	var snapshot *model.EgressRuntimeSnapshot
	if publication := nodeEgressSnapshotPublication.Load(); publication != nil {
		snapshot = publication.runtime
	}
	now := common.GetTimestamp()
	targets := nodeEgressProbeTargets(snapshot, now)
	return refreshNodeEgressProbeTargets(ctx, targets, now, nodeEgressProbeRunner)
}

// nodeEgressProbeTargets lists the enabled cluster-node egress endpoints whose
// live heartbeat row is fresh. Liveness comes from the registry's latest row,
// never from the older heartbeat copies kept inside a published snapshot.
func nodeEgressProbeTargets(snapshot *model.EgressRuntimeSnapshot, now int64) []nodeEgressProbeTarget {
	endpoints := make(map[string]bool)
	if snapshot != nil {
		for _, endpoint := range snapshot.Endpoints {
			if endpoint.Kind == model.EgressEndpointKindClusterNode && endpoint.Enabled {
				endpoints[endpoint.SourceKey] = true
			}
		}
	}
	// The local node always joins the round. On a single-node deployment it is
	// the only exit, its readiness comes from the local Redis self check, and a
	// missing runtime snapshot must not leave it permanently unprobed.
	endpoints[common.GetNodeIdentity().Name] = true
	names := slices.Sorted(maps.Keys(endpoints))
	targets := make([]nodeEgressProbeTarget, 0, len(names))
	for _, name := range names {
		instance := nodeEgressInstanceLookup(name, now)
		if instance == nil {
			continue
		}
		if domain := NodeRelayDomain(name); domain != "" && len(NodeRelayDomainSecret()) >= 32 {
			targets = append(targets, nodeEgressProbeTarget{
				instance: instance,
				info:     &SystemInstanceEgressInfo{RelayURL: domain, Ready: true, ProtocolVersion: NodeEgressProtocolVersion},
			})
			continue
		}
		if instance.NodeName == common.GetNodeIdentity().Name {
			targets = append(targets, nodeEgressProbeTarget{instance: instance, info: &SystemInstanceEgressInfo{}})
			continue
		}
		var info SystemInstanceInfo
		if common.UnmarshalJsonStr(instance.Info, &info) != nil || info.Egress == nil {
			// A node without a relay address is still probed so its display state
			// names the concrete cause instead of vanishing from the list.
			targets = append(targets, nodeEgressProbeTarget{instance: instance, info: &SystemInstanceEgressInfo{}})
			continue
		}
		infoCopy := *info.Egress
		targets = append(targets, nodeEgressProbeTarget{instance: instance, info: &infoCopy})
	}
	return targets
}

// refreshNodeEgressProbeTargets rotates through a bounded page window and caps
// concurrent network work independently of cluster size.
func refreshNodeEgressProbeTargets(ctx context.Context, targets []nodeEgressProbeTarget, now int64, probe func(context.Context, *model.SystemInstance, *SystemInstanceEgressInfo) NodeEgressProbeObservation) int {
	return refreshNodeEgressProbeTargetsWithLimits(ctx, targets, now, nodeEgressProbePageSize, nodeEgressProbeMaxPages, nodeEgressProbeConcurrency, &nodeEgressProbeRefreshCursor, probe)
}

func refreshNodeEgressProbeTargetsWithLimits(ctx context.Context, targets []nodeEgressProbeTarget, now int64, pageSize, maxPages, concurrency int, cursor *atomic.Uint64, probe func(context.Context, *model.SystemInstance, *SystemInstanceEgressInfo) NodeEgressProbeObservation) int {
	if len(targets) == 0 || pageSize <= 0 || maxPages <= 0 || concurrency <= 0 || cursor == nil || probe == nil || ctx.Err() != nil {
		return 0
	}
	// Each round visits a contiguous window of pageSize targets, at most
	// pageSize*maxPages, from the rotating cursor. The worker count stays a
	// separate, smaller budget so a slow target never widens CPU use. A window
	// that only matched the worker count would make a large directory fall behind
	// its 60s record lifetime.
	limit := min(len(targets), pageSize*maxPages)
	start := int(cursor.Add(uint64(limit))-uint64(limit)) % len(targets)
	selected := make([]nodeEgressProbeTarget, 0, limit)
	for index := range limit {
		selected = append(selected, targets[(start+index)%len(targets)])
	}
	workerCount := min(concurrency, len(selected))
	jobs := make(chan nodeEgressProbeTarget, workerCount)
	var workers sync.WaitGroup
	for range workerCount {
		workers.Go(func() {
			for {
				select {
				case <-ctx.Done():
					return
				case target, ok := <-jobs:
					if !ok {
						return
					}
					observation := probe(ctx, target.instance, target.info)
					if observation.CheckedAt == nil {
						checkedAt := now
						observation.CheckedAt = &checkedAt
					}
					recordNodeEgressProbe(target.instance, target.info, observation, now)
				}
			}
		})
	}
	started := 0
	cancelled := false
	for start := 0; start < len(selected) && !cancelled; start += workerCount {
		end := min(start+workerCount, len(selected))
		for _, target := range selected[start:end] {
			select {
			case jobs <- target:
				started++
			case <-ctx.Done():
				cancelled = true
			}
			if cancelled {
				break
			}
		}
	}
	close(jobs)
	workers.Wait()
	return started
}

func init() {
	nodeEgressWSReadLimit.Store(int64(30 * time.Second))
	nodeEgressWSTunnelHandshake.Store(int64(nodeEgressWSHandshake))
}

func NodeEgressHTTPHandler(next http.Handler) http.Handler {
	domainHandler := NodeDomainRelayHandler()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == NodeEgressInternalPath || r.URL.Path == NodeEgressArtifactInternalPath || r.URL.Path == NodeEgressWSInternalPath {
			domainHandler.ServeHTTP(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// NodeEgressRelayHandler serves the internal mTLS listener for HTTP, artifact
// and WebSocket forwarding.
func NodeEgressRelayHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !nodeEgressInternalRoute(w, r, "", false, common.GetNodeIdentity().Name, common.StartTime) {
			http.NotFound(w, r)
		}
	})
}

// nodeEgressInternalRoute serves one internal forwarding path. It returns false
// when the request is not an internal forwarding request at all.
func nodeEgressInternalRoute(w http.ResponseWriter, r *http.Request, expectedOrigin string, domainMode bool, localNodeName string, localStartTime int64) bool {
	switch r.URL.Path {
	case NodeEgressInternalPath, NodeEgressArtifactInternalPath, NodeEgressWSInternalPath:
		if r.URL.RawPath != "" && r.URL.RawPath != r.URL.Path {
			http.Error(w, "node egress unavailable", http.StatusServiceUnavailable)
			return true
		}
		_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(time.Duration(nodeEgressWSReadLimit.Load())))
		switch r.URL.Path {
		case NodeEgressInternalPath:
			handleNodeEgressRelayWithIdentity(w, r, expectedOrigin, domainMode, localNodeName, localStartTime)
		case NodeEgressArtifactInternalPath:
			HandleNodeEgressArtifactRelay(w, r, expectedOrigin, domainMode, localNodeName, localStartTime)
		case NodeEgressWSInternalPath:
			nodeEgressWSHandlerForIdentity(expectedOrigin, localNodeName, localStartTime, domainMode).ServeHTTP(w, r)
		}
		return true
	}
	return false
}

type nodeEgressProbeKey struct {
	Source          string
	SourceStartedAt int64
	Target          string
	Origin          string
	StartedAt       int64
	Version         int
}

type NodeEgressProbeObservation struct {
	Eligible            bool
	LatencyMs           *int64
	CheckedAt           *int64
	LastSuccessAt       *int64
	Reason              string
	State               string
	FailureReason       string
	FailureDetail       string
	ObservedBy          string
	ConsecutiveFailures int
}

var nodeEgressProbes = struct {
	sync.Mutex
	observations map[nodeEgressProbeKey]NodeEgressProbeObservation
}{observations: make(map[nodeEgressProbeKey]NodeEgressProbeObservation)}

// nodeEgressNodeDomains is a test-only override for domain bindings. Production
// leaves it nil and reads the trusted snapshot through NodeRelayDomain.
var nodeEgressNodeDomains map[string]string

var (
	nodeEgressProbeRefreshMu     sync.Mutex
	nodeEgressProbeRefreshCursor atomic.Uint64
)

type nodeEgressProbeTarget struct {
	instance *model.SystemInstance
	info     *SystemInstanceEgressInfo
}

func nodeEgressProbeIdentity(instance *model.SystemInstance, info *SystemInstanceEgressInfo) nodeEgressProbeKey {
	return nodeEgressProbeKey{Source: common.GetNodeIdentity().Name, SourceStartedAt: common.StartTime, Target: instance.NodeName, Origin: info.RelayURL,
		StartedAt: instance.StartedAt, Version: info.ProtocolVersion}
}

func nodeEgressProbeRedisKey(key nodeEgressProbeKey) string {
	// The record is display state shared by every instance, so the observing
	// node is part of the value, not of the key: whoever probes last updates the
	// one result the list shows.
	digest := sha256.Sum256([]byte(key.Target + "\x00" + key.Origin + "\x00" + strconv.FormatInt(key.StartedAt, 10) + "\x00" + strconv.Itoa(key.Version)))
	return "node-egress:probe:" + key.Target + ":" + hex.EncodeToString(digest[:8])
}

// NodeEgressProbeState reports the most recent display result. The recorded
// result itself is shared through Redis, but eligibility is decided only from
// this node's own observation; another instance's success never authorizes a
// relay from this one. An expired record is still returned with its timestamp so
// the list shows when the node was last seen instead of an empty row.
func NodeEgressProbeState(instance *model.SystemInstance, info *SystemInstanceEgressInfo, now int64) NodeEgressProbeObservation {
	observation, exists := localNodeEgressProbeState(instance, info, now)
	if exists {
		return observation
	}
	observation = nodeEgressSharedProbeRecord(instance, info)
	if observation.CheckedAt == nil {
		return NodeEgressProbeObservation{Reason: "unknown", State: NodeEgressProbeStateUnknown}
	}
	// A shared record never contributes to this process's failure threshold.
	observation.ConsecutiveFailures = 0
	return nodeEgressDisplayObservation(observation, now)
}

// nodeEgressSharedProbeRecord reads the shared record this process does not
// have. It is display state only and never grants eligibility.
func nodeEgressSharedProbeRecord(instance *model.SystemInstance, info *SystemInstanceEgressInfo) NodeEgressProbeObservation {
	if instance == nil || info == nil || !common.RedisEnabled || common.RDB == nil {
		return NodeEgressProbeObservation{}
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	value, err := common.RDB.Get(ctx, nodeEgressProbeRedisKey(nodeEgressProbeIdentity(instance, info))).Bytes()
	if err != nil {
		return NodeEgressProbeObservation{}
	}
	var observation NodeEgressProbeObservation
	if common.Unmarshal(value, &observation) != nil {
		return NodeEgressProbeObservation{}
	}
	return observation
}

// nodeEgressDisplayObservation keeps a record readable after it expired: the
// timestamps stay so the list shows when the node was last checked, but an
// expired record never authorizes a relay and never keeps a stale failure text
// that would contradict its "not checked" state. "stale" is reserved for an
// expired instance heartbeat, so an expired probe observation uses "unknown".
func nodeEgressDisplayObservation(observation NodeEgressProbeObservation, now int64) NodeEgressProbeObservation {
	observation.Eligible = false
	if observation.CheckedAt == nil || now < *observation.CheckedAt-nodeEgressClockSkewSeconds || now-*observation.CheckedAt > int64(nodeEgressProbeMaxAge/time.Second) {
		observation.State, observation.Reason = NodeEgressProbeStateUnknown, "unknown"
		observation.FailureReason, observation.FailureDetail = "", ""
	}
	return observation
}

// localNodeEgressProbeState is the forwarding eligibility source: it reads only
// this process's probe, never a shared observation from another instance.
func localNodeEgressProbeState(instance *model.SystemInstance, info *SystemInstanceEgressInfo, now int64) (NodeEgressProbeObservation, bool) {
	if instance == nil || info == nil {
		return NodeEgressProbeObservation{Reason: "missing_relay_url"}, false
	}
	nodeEgressProbes.Lock()
	observation, exists := nodeEgressProbes.observations[nodeEgressProbeIdentity(instance, info)]
	nodeEgressProbes.Unlock()
	if !exists || observation.CheckedAt == nil {
		return NodeEgressProbeObservation{Reason: "unknown"}, false
	}
	if now < *observation.CheckedAt-nodeEgressClockSkewSeconds || now-*observation.CheckedAt > int64(nodeEgressProbeMaxAge/time.Second) {
		// The eligibility answer stays negative, but the record is still returned
		// so the console can show its timestamps.
		return nodeEgressDisplayObservation(observation, now), true
	}
	return observation, true
}

func nodeEgressProbeEligibleForRelay(instance *model.SystemInstance, info *SystemInstanceEgressInfo, now int64) bool {
	observation, ok := localNodeEgressProbeState(instance, info, now)
	return ok && observation.Eligible
}

// nodeEgressRoundState names one probe round's outcome. It is not the stable
// display state: a single failure still shows failed here while the list keeps
// the last success until the threshold is reached.
func nodeEgressRoundState(observation NodeEgressProbeObservation) string {
	if observation.Eligible {
		return NodeEgressProbeStateOnline
	}
	if observation.Reason == "syncing" {
		return NodeEgressProbeStateSyncing
	}
	if observation.CheckedAt == nil {
		return NodeEgressProbeStateUnknown
	}
	return NodeEgressProbeStateFailed
}

// nodeEgressLocalSelfEligible reports whether this process is the only live
// instance. On such a deployment the local node can serve its own egress
// without Redis or a relay address; forwarding by other nodes still requires
// the shared registry and relay transport.
func nodeEgressLocalSelfEligible(instance *model.SystemInstance, now int64) bool {
	if instance == nil || instance.NodeName != common.GetNodeIdentity().Name || !nodeEgressHeartbeatLive(instance, now) {
		return false
	}
	instances, err := model.ListSystemInstances()
	if err != nil {
		return false
	}
	online := 0
	for _, peer := range instances {
		if peer != nil && peer.LastSeenAt > 0 && peer.LastSeenAt <= now+nodeEgressClockSkewSeconds && now-peer.LastSeenAt <= model.SystemInstanceStaleAfterSeconds {
			online++
		}
	}
	return online == 1
}

// ProbeNodeEgress sends no user body/URL and authenticates the expected node,
// origin, generation and challenge. An old address or same-name restart does not
// inherit another instance's successful observation.
func ProbeNodeEgress(ctx context.Context, instance *model.SystemInstance, info *SystemInstanceEgressInfo) (result NodeEgressProbeObservation) {
	result = NodeEgressProbeObservation{Reason: "unknown"}
	defer func() {
		// The caller sees this round's real result, not the threshold-filtered
		// display state kept for the list.
		result.State = nodeEgressRoundState(result)
	}()
	if instance == nil {
		result.Reason, result.FailureReason = "missing_relay_url", "missing_relay_url"
		return result
	}
	domainOrigin := NodeRelayDomain(instance.NodeName)
	if nodeEgressNodeDomains != nil {
		domainOrigin = nodeEgressNodeDomains[instance.NodeName]
	}
	domainMode := domainOrigin != ""
	if domainMode {
		info = &SystemInstanceEgressInfo{RelayURL: domainOrigin, Ready: true, ProtocolVersion: NodeEgressProtocolVersion}
	}
	if info == nil || (!domainMode && instance.NodeName != common.GetNodeIdentity().Name && info.RelayURL == "") {
		return NodeEgressProbeObservation{Reason: "missing_relay_url", FailureReason: "missing_relay_url", State: NodeEgressProbeStateUnknown}
	}
	checkedAt := common.GetTimestamp()
	result.CheckedAt = &checkedAt
	recordAndReturn := func() NodeEgressProbeObservation {
		recordNodeEgressProbe(instance, info, result, checkedAt)
		return result
	}
	// A node never relays to itself across the network; verify local readiness
	// and Redis availability instead of triggering a self-hop loop. A single
	// instance without Redis still reports online: it is its own exit and the
	// only thing required for a local manual test or background probe.
	if instance.NodeName == common.GetNodeIdentity().Name {
		if !nodeEgressHeartbeatLive(instance, checkedAt) {
			result.Reason, result.FailureReason = "stale", "stale"
			return recordAndReturn()
		}
		singleInstance := nodeEgressLocalSelfEligible(instance, checkedAt)
		if !common.RedisEnabled || common.RDB == nil {
			if singleInstance {
				zero := int64(0)
				result.LatencyMs, result.Eligible = &zero, true
			} else {
				result.Reason, result.FailureReason = "redis", "redis"
			}
			return recordAndReturn()
		}
		pingCtx, cancelPing := context.WithTimeout(ctx, time.Second)
		pingErr := common.RDB.Ping(pingCtx).Err()
		cancelPing()
		if pingErr != nil && !singleInstance {
			result.Reason, result.FailureReason = "redis", "redis"
			return recordAndReturn()
		}
		zero := int64(0)
		result.LatencyMs, result.Eligible = &zero, true
		return recordAndReturn()
	}
	if !nodeEgressHeartbeatLive(instance, checkedAt) {
		result.Reason, result.FailureReason = "stale", "stale"
		return recordAndReturn()
	}
	targetInstance := nodeEgressInstanceLookup(instance.NodeName, checkedAt)
	if targetInstance == nil || targetInstance.StartedAt != instance.StartedAt {
		result.Reason, result.FailureReason = "stale", "stale"
		return recordAndReturn()
	}
	relayOrigin := info.RelayURL
	var signingReady bool
	if domainMode {
		relayOrigin = domainOrigin
		signingReady = len(NodeRelayDomainSecret()) >= 32
	} else {
		var err error
		relayOrigin, err = NodeRelayOrigin(info.RelayURL)
		signingReady = len(nodeEgressSigningKey()) != 0
		if err != nil || !info.Ready || instance.StartedAt <= 0 || info.ProtocolVersion != NodeEgressProtocolVersion {
			result.Reason, result.FailureReason = "not_configured", "not_configured"
			return recordAndReturn()
		}
	}
	if relayOrigin == "" || !signingReady || common.StartTime <= 0 {
		result.Reason, result.FailureReason = "not_configured", "not_configured"
		return recordAndReturn()
	}
	request := nodeEgressProbeRequest{Version: NodeEgressProtocolVersion, Action: "probe", Source: common.GetNodeIdentity().Name, SourceStartedAt: common.StartTime,
		Target: instance.NodeName, StartedAt: instance.StartedAt, Origin: relayOrigin, Timestamp: checkedAt, Nonce: rand.Text()}
	request.MAC = request.signatureWithMode(domainMode)
	var client *http.Client
	var err error
	if domainMode {
		client, err = newNodeDomainClient(instance.NodeName, relayOrigin)
	} else {
		client, err = nodeEgressHTTPClientFactory(instance.NodeName, relayOrigin)
	}
	if err != nil {
		result.Reason, result.FailureReason, result.FailureDetail = "connect", "connect", "client"
		return recordAndReturn()
	}
	defer client.CloseIdleConnections()
	started := time.Now()
	ready, reason, detail, err := probeNodeEgressWithMode(ctx, client, request, domainMode)
	result.FailureReason, result.FailureDetail = reason, detail
	if err == nil {
		latency := time.Since(started).Milliseconds()
		result.LatencyMs, result.Eligible = &latency, ready
		if ready {
			result.Reason = ""
		} else {
			result.Reason = "rejected"
		}
	} else {
		result.Reason = reason
	}
	return recordAndReturn()
}

func recordNodeEgressProbe(instance *model.SystemInstance, info *SystemInstanceEgressInfo, observation NodeEgressProbeObservation, now int64) {
	if instance == nil || info == nil || observation.CheckedAt == nil {
		return
	}
	key := nodeEgressProbeIdentity(instance, info)
	observation.ObservedBy = key.Source
	if observation.Eligible {
		observation.ConsecutiveFailures = 0
		observation.LastSuccessAt = observation.CheckedAt
		observation.State = NodeEgressProbeStateOnline
	} else {
		nodeEgressProbes.Lock()
		previous, exists := nodeEgressProbes.observations[key]
		nodeEgressProbes.Unlock()
		observation.ConsecutiveFailures = 1
		if exists {
			observation.ConsecutiveFailures = previous.ConsecutiveFailures + 1
			observation.LastSuccessAt = previous.LastSuccessAt
			// A single failure keeps the last success; the target only leaves the
			// eligible set after the threshold is reached.
			observation.Eligible = previous.Eligible && observation.ConsecutiveFailures < nodeEgressProbeFailureThreshold
		}
		if observation.Eligible {
			observation.State = NodeEgressProbeStateOnline
			if observation.LastSuccessAt == nil && exists && previous.Eligible {
				observation.LastSuccessAt = previous.CheckedAt
			}
		} else if observation.Reason == "syncing" {
			observation.State = NodeEgressProbeStateSyncing
		} else {
			observation.State = NodeEgressProbeStateFailed
		}
	}
	nodeEgressProbes.Lock()
	for oldKey, old := range nodeEgressProbes.observations {
		if old.CheckedAt == nil || now < *old.CheckedAt-nodeEgressClockSkewSeconds || now-*old.CheckedAt > int64(nodeEgressProbeMaxAge/time.Second) {
			delete(nodeEgressProbes.observations, oldKey)
		}
	}
	previousState := ""
	if previous, exists := nodeEgressProbes.observations[key]; exists {
		previousState = previous.State
	}
	nodeEgressProbes.observations[key] = observation
	nodeEgressProbes.Unlock()
	if previousState != observation.State {
		logger.LogWarn(context.Background(), common.LogText("node egress probe state changed: target=%s state=%s reason=%s detail=%s observer=%s",
			instance.NodeName, observation.State, observation.Reason, observation.FailureDetail, observation.ObservedBy))
	}
	if common.RedisEnabled && common.RDB != nil {
		// The shared record is the display result only. Consecutive failures are
		// this process's own threshold state; writing them here would let another
		// observer's failure count flip this node's list entry.
		shared := observation
		shared.ConsecutiveFailures = 0
		encoded, err := common.Marshal(shared)
		if err == nil {
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			setErr := common.RDB.Set(ctx, nodeEgressProbeRedisKey(key), encoded, nodeEgressProbeRecordTTL).Err()
			cancel()
			if setErr != nil {
				// A failed write loses the shared memory, not the live state, but it
				// is the difference between "remembered" and "checked again" after a
				// restart, so it must be visible without flooding the log.
				nodeEgressProbeRecordWriteFailure(setErr)
			}
		}
	}
}

// nodeEgressProbeRecordWriteFailure logs a failed shared-record write at most
// once a minute. The message carries the node name only: a Redis error can quote
// a key, never a secret.
func nodeEgressProbeRecordWriteFailure(err error) {
	now := time.Now().Unix()
	nodeEgressProbeRecordWarn.Lock()
	if now-nodeEgressProbeRecordWarn.at < 60 {
		nodeEgressProbeRecordWarn.Unlock()
		return
	}
	nodeEgressProbeRecordWarn.at = now
	nodeEgressProbeRecordWarn.Unlock()
	logger.LogWarn(context.Background(), common.LogText("node egress probe record write failed: node=%s error=%v", common.GetNodeIdentity().Name, err))
}

var nodeEgressProbeRecordWarn struct {
	sync.Mutex
	at int64
}

// probeNodeEgressWithMode classifies the probe answer. reason is the stable
// failure category and detail is a short, non-secret suffix such as an HTTP
// status code.
func probeNodeEgressWithMode(ctx context.Context, client *http.Client, request nodeEgressProbeRequest, domainMode bool) (bool, string, string, error) {
	timeout := nodeEgressProbeTimeout
	if domainMode {
		timeout = nodeEgressDomainProbeTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	data, err := common.Marshal(request)
	if err != nil {
		return false, "rejected", "encode", ErrNodeEgressUnavailable
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, request.Origin+NodeEgressInternalPath, bytes.NewReader(data))
	if err != nil {
		return false, "connect", "request", ErrNodeEgressUnavailable
	}
	req.Header.Set("Content-Type", "application/json")
	response, err := client.Do(req)
	if err != nil {
		return false, nodeEgressProbeErrorReason(err), "", ErrNodeEgressUnavailable
	}
	defer response.Body.Close()
	body, err := io.ReadAll(io.LimitReader(response.Body, 4097))
	if err != nil {
		return false, "connect", "body", ErrNodeEgressUnavailable
	}
	if len(body) > 4096 {
		return false, "rejected", "response", ErrNodeEgressUnavailable
	}
	if response.StatusCode != http.StatusOK {
		return false, "http_status", strconv.Itoa(response.StatusCode), ErrNodeEgressUnavailable
	}
	if common.Unmarshal(body, &map[string]any{}) != nil {
		return false, "rejected", "response", ErrNodeEgressUnavailable
	}
	var reply nodeEgressProbeResponse
	if common.Unmarshal(body, &reply) != nil || reply.Version != NodeEgressProtocolVersion || reply.Node != request.Target || reply.StartedAt != request.StartedAt ||
		!hmac.Equal([]byte(reply.MAC), []byte(nodeEgressProbeResponseMACWithMode(domainMode, request, reply.Ready))) {
		return false, "rejected", "signature", ErrNodeEgressUnavailable
	}
	return reply.Ready, "", "", nil
}

func nodeEgressProbeErrorReason(err error) string {
	var urlError *url.Error
	if errors.As(err, &urlError) && urlError.Timeout() {
		return "timeout"
	}
	var dnsError *net.DNSError
	if errors.As(err, &dnsError) {
		return "dns"
	}
	var recordHeader tls.RecordHeaderError
	var verifyError *tls.CertificateVerificationError
	var alertError tls.AlertError
	if errors.As(err, &recordHeader) || errors.As(err, &verifyError) || errors.As(err, &alertError) {
		return "tls"
	}
	switch {
	case errors.Is(err, context.DeadlineExceeded), os.IsTimeout(err):
		return "timeout"
	case errors.Is(err, context.Canceled):
		return "connect"
	default:
		return "connect"
	}
}

// HandleNodeEgressProbe is isolated from public API/session middleware. A relay
// receiver must not advertise readiness until business transport is installed.
func HandleNodeEgressProbe(w http.ResponseWriter, r *http.Request) {
	handleNodeEgressProbeWithMode(w, r, "", false)
}

func handleNodeEgressProbeWithMode(w http.ResponseWriter, r *http.Request, expectedOrigin string, domainMode bool) {
	handleNodeEgressProbeWithIdentity(w, r, expectedOrigin, domainMode, common.GetNodeIdentity().Name, common.StartTime)
}

func handleNodeEgressProbeWithIdentity(w http.ResponseWriter, r *http.Request, expectedOrigin string, domainMode bool, localNodeName string, localStartTime int64) {
	w.Header().Set("Cache-Control", "no-store")
	defer r.Body.Close()
	if !nodeEgressInternalRequestForOrigin(r, expectedOrigin) {
		http.Error(w, "node egress unavailable", http.StatusServiceUnavailable)
		return
	}
	var request nodeEgressProbeRequest
	body, err := io.ReadAll(io.LimitReader(r.Body, 4097))
	if err != nil || len(body) > 4096 || common.Unmarshal(body, &request) != nil {
		http.Error(w, "node egress unavailable", http.StatusServiceUnavailable)
		return
	}
	canonical, err := common.Marshal(request)
	if err != nil || !bytes.Equal(body, canonical) {
		http.Error(w, "node egress unavailable", http.StatusServiceUnavailable)
		return
	}
	now := common.GetTimestamp()
	localReady := false
	localOrigin := expectedOrigin
	secretReady := false
	if domainMode {
		localDomain := NodeRelayDomain(localNodeName)
		secret := NodeRelayDomainSecret()
		secretReady = len(secret) >= 32
		clear(secret)
		localReady = localDomain != "" && localDomain == expectedOrigin && secretReady && common.RedisEnabled && common.RDB != nil
	} else {
		local := configuredNodeEgress()
		secretReady = len(nodeEgressSigningKey()) != 0
		if local != nil {
			localOrigin = local.RelayURL
			localReady = local.Ready
		}
	}
	if localOrigin == "" || !secretReady || request.Version != NodeEgressProtocolVersion || request.Action != "probe" || request.Target != localNodeName ||
		request.StartedAt != localStartTime || request.Origin != localOrigin || request.Source == "" || len(request.Source) > 128 || request.SourceStartedAt <= 0 || len(request.Nonce) < 20 || len(request.Nonce) > 64 ||
		request.Timestamp < now-60 || request.Timestamp > now+60 || !nodeEgressPeerMatches(r, request.Source) || !hmac.Equal([]byte(request.MAC), []byte(request.signatureWithMode(domainMode))) || !common.RedisEnabled || common.RDB == nil {
		http.Error(w, "node egress unavailable", http.StatusServiceUnavailable)
		return
	}
	// The probe only answers reachability. A channel revision that has been
	// applied by the sync topic but not yet republished in the snapshot must not
	// make a reachable peer look offline; forwarding still checks the scoped
	// digest and the latest heartbeat independently.
	snapshot := nodeEgressRuntimeSnapshot()
	source := nodeEgressInstanceLookup(request.Source, now)
	if !nodeEgressClusterIdentity(snapshot, request.Source) || !nodeEgressClusterIdentity(snapshot, request.Target) || source == nil || source.StartedAt != request.SourceStartedAt || request.Source == request.Target {
		http.Error(w, "node egress unavailable", http.StatusServiceUnavailable)
		return
	}
	nonceDigest := sha256.Sum256([]byte(request.Source + "\x00" + request.Nonce))
	ctx, cancel := context.WithTimeout(r.Context(), time.Second)
	defer cancel()
	claimed, err := common.RDB.SetNX(ctx, "node-egress:nonce:probe:"+hex.EncodeToString(nonceDigest[:]), "1", 3*time.Minute).Result()
	if err != nil || !claimed {
		http.Error(w, "node egress unavailable", http.StatusServiceUnavailable)
		return
	}
	reply := nodeEgressProbeResponse{Version: NodeEgressProtocolVersion, Node: request.Target, StartedAt: localStartTime, Ready: localReady,
		MAC: nodeEgressProbeResponseMACWithMode(domainMode, request, localReady)}
	encoded, err := common.Marshal(reply)
	if err != nil {
		http.Error(w, "node egress unavailable", http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(encoded)
}

const (
	nodeEgressContentType  = "application/vnd.new-api.node-egress.v1"
	nodeEgressReplyHeader  = "X-New-Api-Node-Egress-Response"
	nodeEgressControlLimit = 64 << 10
	// Larger/non-replayable inputs are explicitly refused, never streamed to an
	// upstream before verification. This bound is independent of response size.
	nodeEgressBodyLimit = 16 << 20
)

type nodeEgressHopKey struct{}

// nodeEgressChannelTestKey marks an administrator channel attempt. Only that
// attempt may use a disabled channel through a bound egress node; ordinary
// traffic is rejected by both ends.
type nodeEgressChannelTestKey struct{}

// WithNodeEgressChannelTest marks an administrator channel test attempt.
func WithNodeEgressChannelTest(ctx context.Context) context.Context {
	return context.WithValue(ctx, nodeEgressChannelTestKey{}, true)
}

func nodeEgressIsChannelTest(ctx context.Context) bool {
	value, _ := ctx.Value(nodeEgressChannelTestKey{}).(bool)
	return value
}

type nodeEgressBeforeWriteError struct{}

func (*nodeEgressBeforeWriteError) Error() string { return nodeEgressReasonUnreachable }

func (*nodeEgressBeforeWriteError) Unwrap() error { return ErrNodeEgressUnavailable }

func nodeEgressError() *types.NewAPIError {
	return nodeEgressErrorf(nodeEgressReasonRejected, 0, "")
}

// nodeEgressErrorf builds the relay error with a concrete cause. It keeps the
// node_egress_unavailable code, names the channel and target node, and carries
// no key, signature, token or request content.
func nodeEgressErrorf(reason string, channelID int, nodeName string) *types.NewAPIError {
	message := reason
	if channelID > 0 {
		message += " (channel " + strconv.Itoa(channelID) + ")"
	}
	if nodeName != "" {
		message += " on node " + nodeName
	}
	return types.NewErrorWithStatusCode(&nodeEgressFailure{reason: message}, types.ErrorCode("node_egress_unavailable"), http.StatusServiceUnavailable, types.ErrOptionWithSkipRetry())
}

// nodeEgressWrapError maps an internal failure to its concrete reason while
// keeping a recognized relay error unchanged.
func nodeEgressWrapError(err error, channelID int, nodeName string) error {
	if err == nil {
		return nodeEgressErrorf(nodeEgressReasonRejected, channelID, nodeName)
	}
	var apiErr *types.NewAPIError
	if errors.As(err, &apiErr) {
		return apiErr
	}
	reason := nodeEgressReasonRejected
	var beforeWrite *nodeEgressBeforeWriteError
	switch {
	case errors.Is(err, errNodeEgressSyncing):
		reason = nodeEgressReasonSyncing
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled), os.IsTimeout(err):
		reason = nodeEgressReasonTimeout
	case errors.As(err, &beforeWrite):
		reason = nodeEgressReasonUnreachable
	}
	logger.LogWarn(context.Background(), common.LogText("node egress forward failed: reason=%s channel=%d node=%s", reason, channelID, nodeName))
	return nodeEgressErrorf(reason, channelID, nodeName)
}

// nodeEgressSenderError turns a sender-side transport failure into the relay
// reason the caller reports. A syncing answer stays distinct because the retry
// loop owns it, and a failure before the request was written keeps its marker so
// the caller may still try another candidate.
func nodeEgressSenderError(err error, control nodeEgressRelayRequest) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, errNodeEgressSyncing) || errors.Is(err, errNodeEgressRejected) {
		return err
	}
	var apiErr *types.NewAPIError
	if errors.As(err, &apiErr) {
		return apiErr
	}
	if errors.Is(err, context.Canceled) {
		return err
	}
	if errors.Is(err, context.DeadlineExceeded) || os.IsTimeout(err) {
		logger.LogWarn(context.Background(), common.LogText("node egress forward failed: reason=%s channel=%d node=%s", nodeEgressReasonTimeout, control.ChannelID, control.Target))
		return nodeEgressErrorf(nodeEgressReasonTimeout, control.ChannelID, control.Target)
	}
	var beforeWrite *nodeEgressBeforeWriteError
	if errors.As(err, &beforeWrite) {
		// The request never reached the peer's body, so the caller may switch to
		// another candidate; keep the marker intact until it decides.
		return err
	}
	logger.LogWarn(context.Background(), common.LogText("node egress forward failed: reason=%s channel=%d node=%s", nodeEgressReasonRejected, control.ChannelID, control.Target))
	return errNodeEgressRejected
}

// nodeEgressSendWithRetry retries only a configuration-syncing answer, within
// the retry window and only before the request body was forwarded upstream.
func nodeEgressSendWithRetry(ctx context.Context, req *http.Request, control nodeEgressRelayRequest, settings dto.ChannelSettings, domainMode bool) (*http.Response, error) {
	deadline := time.Now().Add(nodeEgressSyncingRetryWindowVar)
	delay := 100 * time.Millisecond
	for {
		response, err := nodeEgressRelaySender(req, control, settings, domainMode)
		if err == nil || !errors.Is(err, errNodeEgressSyncing) {
			return response, nodeEgressSenderError(err, control)
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			logger.LogWarn(ctx, common.LogText("node egress configuration is still syncing: channel=%d node=%s", control.ChannelID, control.Target))
			return nil, err
		}
		wait := min(delay, remaining)
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(wait):
		}
		delay = min(delay*2, 2*time.Second)
		// A fresh nonce and timestamp per attempt keeps replay protection exact.
		control.Timestamp, control.Nonce = common.GetTimestamp(), rand.Text()
		control.MAC = control.signatureWithMode(domainMode)
	}
}

// waitForCurrentNodeEgressSnapshot waits for the runtime snapshot to catch up
// with an applied channel revision before a request is written. The channel
// topic can apply a new revision up to 30 seconds before the snapshot refresh
// publishes it, and the receiver answers that window with syncing; waiting here
// makes that propagation gap invisible to callers.
func waitForCurrentNodeEgressSnapshot(ctx context.Context) *model.EgressRuntimeSnapshot {
	return waitForCurrentNodeEgressSnapshotAt(ctx, nodeEgressRuntimeSnapshot)
}

// waitForCurrentNodeEgressSnapshotAt is the same wait with an injected reader, so
// a test can drive the snapshot publication without global state.
func waitForCurrentNodeEgressSnapshotAt(ctx context.Context, read func() *model.EgressRuntimeSnapshot) *model.EgressRuntimeSnapshot {
	deadline := time.Now().Add(nodeEgressSnapshotWaitWindow)
	for {
		snapshot := read()
		if nodeEgressSnapshotIsCurrent(snapshot) {
			return snapshot
		}
		remaining := time.Until(deadline)
		if remaining <= 0 || ctx.Err() != nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(min(nodeEgressSnapshotPollInterval, remaining)):
		}
	}
}

// nodeEgressActiveInstance returns a node's heartbeat for the forwarding path.
// It uses the shared short cache, so the receiver does not run one database read
// per request; a failed registry read falls back to the snapshot copy, which
// still has to be fresh, instead of reading as an offline peer.
func nodeEgressActiveInstance(snapshot *model.EgressRuntimeSnapshot, name string, now int64) *model.SystemInstance {
	instance := nodeEgressInstanceLookup(name, now)
	if nodeEgressHeartbeatLive(instance, now) {
		return instance
	}
	return nodeEgressInstance(snapshot, name, now)
}

// nodeEgressPeerDigestVersion reports which forwarding digest a peer decodes: 0
// when the heartbeat predates the scoped digest, otherwise the highest version
// both sides understand. An unreadable heartbeat is treated as the legacy
// contract, which fails closed instead of sending a shape the peer cannot
// verify, while a peer that is ahead of this node negotiates down instead of
// falling back to the oldest protocol.
func nodeEgressPeerDigestVersion(instance *model.SystemInstance) int {
	if instance == nil {
		return 0
	}
	var info SystemInstanceInfo
	if common.UnmarshalJsonStr(instance.Info, &info) != nil || info.EgressDigestVersion < 0 {
		return 0
	}
	return min(info.EgressDigestVersion, NodeEgressDigestVersion)
}

// writeNodeEgressRelayStatus answers before the business body is read. The
// status header is plain text and outside the MAC scope on purpose: it only
// classifies a refusal, and the sender still rejects any answer whose signed
// metadata does not verify.
func writeNodeEgressRelayStatus(w http.ResponseWriter, status string) {
	w.Header().Set(nodeEgressStatusHeader, status)
	http.Error(w, "node egress "+status, http.StatusServiceUnavailable)
}

// nodeEgressSnapshotChannel returns the one channel row named by the control.
func nodeEgressSnapshotChannel(snapshot *model.EgressRuntimeSnapshot, channelID int) *model.Channel {
	if snapshot == nil || channelID <= 0 {
		return nil
	}
	for i := range snapshot.Channels {
		if snapshot.Channels[i].Id == channelID {
			return &snapshot.Channels[i]
		}
	}
	return nil
}

// nodeEgressReceiverFailure maps the receiver's pre-forward status answer to a
// sender-side failure. The receiver sets the status header before reading the
// request body, so a syncing answer is retried with backoff while a rejection
// fails once. Any other answer is a transport-level rejection.
func nodeEgressReceiverFailure(response *http.Response, control nodeEgressRelayRequest) error {
	if response == nil {
		return errNodeEgressRejected
	}
	switch response.Header.Get(nodeEgressStatusHeader) {
	case nodeEgressStatusSyncing:
		return errNodeEgressSyncing
	case nodeEgressStatusRejected:
		return errNodeEgressRejected
	}
	return errNodeEgressRejected
}

func nodeEgressSnapshotFresh(snapshot *model.EgressRuntimeSnapshot, now int64) bool {
	return snapshot != nil && snapshot.Revision >= 0 && snapshot.LoadedAt > 0 && now >= snapshot.LoadedAt && now-snapshot.LoadedAt <= model.SystemInstanceStaleAfterSeconds
}

func nodeEgressClusterIdentity(snapshot *model.EgressRuntimeSnapshot, nodeName string) bool {
	if snapshot == nil || nodeName == "" {
		return false
	}
	for _, endpoint := range snapshot.Endpoints {
		if endpoint.Kind == model.EgressEndpointKindClusterNode && endpoint.SourceKey == nodeName && endpoint.Enabled {
			return true
		}
	}
	return false
}

func nodeEgressInstance(snapshot *model.EgressRuntimeSnapshot, name string, now int64) *model.SystemInstance {
	if snapshot == nil || name == "" {
		return nil
	}
	var found *model.SystemInstance
	for _, instance := range snapshot.Instances {
		if instance == nil || instance.NodeName != name {
			continue
		}
		if found != nil || !nodeEgressHeartbeatLive(instance, now) {
			return nil
		}
		found = instance
	}
	return found
}

type nodeEgressDecision struct {
	channel         *model.Channel
	settings        dto.ChannelSettings
	revision        int64
	channelRevision int64
	digest          string
	legacyDigest    string
	allowed         map[string]*model.SystemInstance
	awsRegions      map[string]bool
}

// nodeEgressLegacyDecisionDigest is the pre-version digest: every endpoint,
// group and member in the snapshot plus both global revisions. It is only ever
// compared for a sender that predates the scoped digest, so the exact legacy
// bytes must stay reproducible.
func nodeEgressLegacyDecisionDigest(snapshot *model.EgressRuntimeSnapshot, decision *nodeEgressDecision) (string, error) {
	if snapshot == nil || decision == nil || decision.channel == nil {
		return "", ErrNodeEgressUnavailable
	}
	configuration, err := common.Marshal(struct {
		Revision        int64
		ChannelRevision int64
		ChannelID       int
		ChannelType     int
		BaseURL         *string
		Setting         *string
		OtherSettings   string
		HeaderOverride  *string
		Endpoints       []model.EgressEndpoint
		Groups          []model.EgressGroup
		Members         []model.EgressGroupMember
	}{snapshot.Revision, decision.channelRevision, decision.channel.Id, decision.channel.Type, decision.channel.BaseURL, decision.channel.Setting,
		decision.channel.OtherSettings, decision.channel.HeaderOverride, snapshot.Endpoints, snapshot.Groups, snapshot.Members})
	if err != nil {
		return "", ErrNodeEgressUnavailable
	}
	digest := sha256.Sum256(configuration)
	return hex.EncodeToString(digest[:]), nil
}

// nodeEgressDecisionDigest returns the forwarding digest of one resolved
// decision. It covers only this channel's own configuration and the endpoint
// rows, group rows and group members that its policy references: unrelated
// channels, endpoints, groups, or any global revision never change it. That is
// what allows a forwarding request to survive an unrelated channel write.
//
// Only configurable state that changes the outcome is hashed: identity, kind,
// source key, enabled state, membership, the channel's own status and its own
// forwarding rows. Labels, descriptions and row timestamps are display data and
// stay out. The status is part of it so a receiver whose row still says
// "disabled" reports the channel as propagating instead of refusing it.
func nodeEgressDecisionDigest(snapshot *model.EgressRuntimeSnapshot, decision *nodeEgressDecision) (string, error) {
	if snapshot == nil || decision == nil || decision.channel == nil {
		return "", ErrNodeEgressUnavailable
	}
	referenced, err := nodeEgressReferencedPolicy(snapshot, decision.settings)
	if err != nil {
		return "", err
	}
	configuration, err := common.Marshal(struct {
		DigestVersion  int
		Mode           string
		ChannelID      int
		ChannelType    int
		ChannelStatus  int
		BaseURL        *string
		Setting        *string
		OtherSettings  string
		HeaderOverride *string
		Endpoints      []nodeEgressDigestEndpoint
		Groups         []nodeEgressDigestGroup
		Members        []nodeEgressDigestMember
	}{NodeEgressDigestVersion, decision.settings.EgressNodeMode, decision.channel.Id, decision.channel.Type, decision.channel.Status, decision.channel.BaseURL, decision.channel.Setting,
		decision.channel.OtherSettings, decision.channel.HeaderOverride, referenced.endpoints, referenced.groups, referenced.members})
	if err != nil {
		return "", ErrNodeEgressUnavailable
	}
	digest := sha256.Sum256(configuration)
	return hex.EncodeToString(digest[:]), nil
}

// Digest rows carry only forwarding-relevant fields, so renaming a group or
// bumping a display timestamp cannot force a resync.
type nodeEgressDigestEndpoint struct {
	ID        int
	Kind      string
	SourceKey string
	Enabled   bool
}

type nodeEgressDigestGroup struct {
	ID      int
	Enabled bool
}

type nodeEgressDigestMember struct {
	GroupID    int
	EndpointID int
}

type nodeEgressReferenced struct {
	endpoints []nodeEgressDigestEndpoint
	groups    []nodeEgressDigestGroup
	members   []nodeEgressDigestMember
}

// nodeEgressReferencedPolicy selects the rows one channel's policy actually
// references, in a stable order, without looking at anything else in the
// snapshot.
func nodeEgressReferencedPolicy(snapshot *model.EgressRuntimeSnapshot, settings dto.ChannelSettings) (nodeEgressReferenced, error) {
	memberIDs := make(map[int]bool, len(settings.EgressNodeRefs))
	groupIDs := make(map[int]bool, len(settings.EgressNodeRefs))
	for _, ref := range settings.EgressNodeRefs {
		kind, rawID, _ := strings.Cut(ref, ":")
		id, err := strconv.Atoi(rawID)
		if err != nil || id <= 0 {
			return nodeEgressReferenced{}, ErrNodeEgressUnavailable
		}
		if kind == "member" {
			memberIDs[id] = true
			continue
		}
		if kind != "group" {
			return nodeEgressReferenced{}, ErrNodeEgressUnavailable
		}
		groupIDs[id] = true
	}
	result := nodeEgressReferenced{}
	for _, group := range snapshot.Groups {
		if groupIDs[group.Id] {
			result.groups = append(result.groups, nodeEgressDigestGroup{ID: group.Id, Enabled: group.Enabled})
		}
	}
	endpointIDs := make(map[int]bool, len(memberIDs))
	for id := range memberIDs {
		endpointIDs[id] = true
	}
	for _, member := range snapshot.Members {
		if !groupIDs[member.GroupId] {
			continue
		}
		result.members = append(result.members, nodeEgressDigestMember{GroupID: member.GroupId, EndpointID: member.EndpointId})
		endpointIDs[member.EndpointId] = true
	}
	for _, endpoint := range snapshot.Endpoints {
		if endpointIDs[endpoint.Id] {
			result.endpoints = append(result.endpoints, nodeEgressDigestEndpoint{ID: endpoint.Id, Kind: endpoint.Kind, SourceKey: endpoint.SourceKey, Enabled: endpoint.Enabled})
		}
	}
	slices.SortFunc(result.endpoints, func(a, b nodeEgressDigestEndpoint) int { return a.ID - b.ID })
	slices.SortFunc(result.groups, func(a, b nodeEgressDigestGroup) int { return a.ID - b.ID })
	slices.SortFunc(result.members, func(a, b nodeEgressDigestMember) int {
		if a.GroupID != b.GroupID {
			return a.GroupID - b.GroupID
		}
		return a.EndpointID - b.EndpointID
	})
	return result, nil
}

// nodeEgressSnapshotDigest recomputes the scoped digest for one channel exactly
// as the receiver's own snapshot describes it. It answers "do both ends read the
// same configuration", never "may this target serve the request", and it does
// not require the reference rows to resolve, so a receiver whose own rows are
// still catching up reports that instead of a permanent refusal.
func nodeEgressSnapshotDigest(snapshot *model.EgressRuntimeSnapshot, channel *model.Channel) (string, error) {
	if snapshot == nil || channel == nil || channel.Setting == nil {
		return "", ErrNodeEgressUnavailable
	}
	var settings dto.ChannelSettings
	if common.UnmarshalJsonStr(*channel.Setting, &settings) != nil || settings.NormalizeEgressNodePolicy() != nil {
		return "", ErrNodeEgressUnavailable
	}
	return nodeEgressDecisionDigest(snapshot, &nodeEgressDecision{channel: channel, settings: settings})
}

// nodeEgressPolicyVerdict decides whether a receiver may forward one request.
// The digest is recomputed from the receiver's own snapshot, so no global
// revision equality is needed: an unrelated write leaves this channel's digest
// unchanged. A mismatch means this node's rows have not caught up, and the
// answer is syncing. Only once both ends read the same configuration does the
// receiver judge its own rules: channel enabled, policy resolvable, target in
// the allow list its snapshot derives.
func nodeEgressPolicyVerdict(snapshot *model.EgressRuntimeSnapshot, control *nodeEgressRelayRequest, channelStatus int) nodeEgressPolicyCheck {
	if snapshot == nil || control == nil || control.ChannelID <= 0 {
		return nodeEgressPolicyCheck{state: nodeEgressPolicyReject, reason: nodeEgressReasonRejected}
	}
	// A sender that predates the scoped digest sends no version and keeps the
	// legacy exact-revision contract; version 2 is the only scoped digest.
	if control.PolicyDigestVersion != NodeEgressDigestVersion {
		if control.PolicyDigestVersion != 0 {
			return nodeEgressPolicyCheck{state: nodeEgressPolicyReject, reason: nodeEgressReasonRejected}
		}
		return nodeEgressPolicyCheck{state: nodeEgressPolicyLegacy, reason: ""}
	}
	channel := nodeEgressSnapshotChannel(snapshot, control.ChannelID)
	if channel == nil {
		// This node has not read the channel row yet: that is propagation, not
		// a permanent refusal of a channel that may be perfectly valid.
		return nodeEgressPolicyCheck{state: nodeEgressPolicySyncing, reason: nodeEgressReasonSyncing}
	}
	receiverDigest, err := nodeEgressSnapshotDigest(snapshot, channel)
	if err != nil {
		return nodeEgressPolicyCheck{state: nodeEgressPolicySyncing, reason: nodeEgressReasonSyncing}
	}
	if !hmac.Equal([]byte(receiverDigest), []byte(control.PolicyDigest)) {
		return nodeEgressPolicyCheck{state: nodeEgressPolicySyncing, reason: nodeEgressReasonSyncing}
	}
	if channelStatus != common.ChannelStatusEnabled && !control.ChannelTest {
		return nodeEgressPolicyCheck{state: nodeEgressPolicyReject, reason: nodeEgressReasonDisabledChannel}
	}
	channelSettings, err := settingsOfChannel(*channel)
	if err != nil {
		return nodeEgressPolicyCheck{state: nodeEgressPolicyReject, reason: nodeEgressReasonRejected}
	}
	// The signed channel-test mark is the only way a disabled channel may be
	// used; every other request needs an enabled channel row.
	decision, err := resolveNodeEgressPolicyFor(snapshot, channel, *channelSettings, common.GetTimestamp(), control.ChannelTest)
	if err != nil {
		return nodeEgressPolicyCheck{state: nodeEgressPolicyReject, reason: nodeEgressReasonRejected}
	}
	// A digest only proves that both ends read the same configuration. Whether
	// this target may serve the request is decided from this snapshot alone,
	// which is what closes the exclude-mode gap.
	if decision.allowed[control.Target] == nil {
		return nodeEgressPolicyCheck{state: nodeEgressPolicyReject, reason: nodeEgressReasonDisabledTarget}
	}
	return nodeEgressPolicyCheck{state: nodeEgressPolicyAccept, decision: decision}
}

// settingsOfChannel reads one channel's egress policy from its own settings.
func settingsOfChannel(channel model.Channel) (*dto.ChannelSettings, error) {
	if channel.Setting == nil {
		return nil, ErrNodeEgressUnavailable
	}
	var settings dto.ChannelSettings
	if common.UnmarshalJsonStr(*channel.Setting, &settings) != nil {
		return nil, ErrNodeEgressUnavailable
	}
	return &settings, nil
}

// resolveNodeEgressPolicyFor checks one channel row from the receiver's own
// snapshot against its policy. allowDisabled admits an authenticated
// administrator channel test through a disabled channel; every other caller
// requires an enabled channel.
func resolveNodeEgressPolicyFor(snapshot *model.EgressRuntimeSnapshot, channel *model.Channel, settings dto.ChannelSettings, now int64, allowDisabled bool) (*nodeEgressDecision, error) {
	if !nodeEgressSnapshotFresh(snapshot, now) || channel == nil || channel.Id <= 0 || settings.NormalizeEgressNodePolicy() != nil || settings.EgressNodeMode == "" || settings.EgressNodeMode == dto.EgressNodeModeDirect {
		return nil, ErrNodeEgressUnavailable
	}
	var current dto.ChannelSettings
	if (channel.Status != common.ChannelStatusEnabled && !allowDisabled) || channel.Setting == nil || common.UnmarshalJsonStr(*channel.Setting, &current) != nil || current.NormalizeEgressNodePolicy() != nil ||
		current.EgressNodeMode != settings.EgressNodeMode || !slices.Equal(current.EgressNodeRefs, settings.EgressNodeRefs) {
		return nil, ErrNodeEgressUnavailable
	}
	endpoints := make(map[int]model.EgressEndpoint, len(snapshot.Endpoints))
	identities := make(map[string]bool)
	for _, endpoint := range snapshot.Endpoints {
		if _, duplicate := endpoints[endpoint.Id]; duplicate || endpoint.Id <= 0 || endpoint.SourceKey == "" || identities[endpoint.Kind+":"+endpoint.SourceKey] {
			return nil, ErrNodeEgressUnavailable
		}
		endpoints[endpoint.Id] = endpoint
		identities[endpoint.Kind+":"+endpoint.SourceKey] = true
	}
	groups := make(map[int]model.EgressGroup, len(snapshot.Groups))
	for _, group := range snapshot.Groups {
		if _, duplicate := groups[group.Id]; duplicate || group.Id <= 0 || group.Revision <= 0 {
			return nil, ErrNodeEgressUnavailable
		}
		groups[group.Id] = group
	}
	selected := make(map[int]bool)
	for _, ref := range current.EgressNodeRefs {
		kind, rawID, _ := strings.Cut(ref, ":")
		id, err := strconv.Atoi(rawID)
		if err != nil {
			return nil, ErrNodeEgressUnavailable
		}
		if kind == "member" {
			selected[id] = true
			continue
		}
		group, exists := groups[id]
		if !exists || !group.Enabled {
			return nil, ErrNodeEgressUnavailable
		}
		count := 0
		for _, member := range snapshot.Members {
			if member.GroupId == id {
				selected[member.EndpointId] = true
				count++
			}
		}
		if count == 0 {
			return nil, ErrNodeEgressUnavailable
		}
	}
	// Expand and exclude stable identities before checking runtime health.
	for id := range selected {
		endpoint, exists := endpoints[id]
		if !exists || !endpoint.Enabled || endpoint.Kind != model.EgressEndpointKindClusterNode {
			return nil, ErrNodeEgressUnavailable
		}
	}
	allowed := make(map[string]*model.SystemInstance)
	for id, endpoint := range endpoints {
		if !endpoint.Enabled || endpoint.Kind != model.EgressEndpointKindClusterNode || selected[id] != (current.EgressNodeMode == dto.EgressNodeModeInclude) {
			continue
		}
		if instance := nodeEgressInstance(snapshot, endpoint.SourceKey, now); instance != nil {
			allowed[instance.NodeName] = instance
		}
	}
	// Heartbeats are not part of the configuration digest. Only this channel and
	// the endpoints it references are hashed, so global revisions and unrelated
	// rows never change the digest.
	publication := nodeEgressSnapshotPublication.Load()
	channelRevision := int64(0)
	var awsRegions map[string]bool
	if publication != nil && publication.runtime == snapshot {
		channelRevision = publication.channelRevision
		awsRegions = publication.awsRegions[channel.Id]
	}
	decision := &nodeEgressDecision{channel: channel, settings: current, revision: snapshot.Revision, channelRevision: channelRevision, allowed: allowed, awsRegions: awsRegions}
	digest, err := nodeEgressDecisionDigest(snapshot, decision)
	if err != nil {
		return nil, ErrNodeEgressUnavailable
	}
	decision.digest = digest
	legacy, err := nodeEgressLegacyDecisionDigest(snapshot, decision)
	if err != nil {
		return nil, ErrNodeEgressUnavailable
	}
	decision.legacyDigest = legacy
	return decision, nil
}

// resolveNodeEgressPolicy looks up one channel in the snapshot and checks it
// with the sender's own settings and the real current time; a stale snapshot
// is refused instead of being treated as fresh.
func resolveNodeEgressPolicy(snapshot *model.EgressRuntimeSnapshot, channelID int, settings dto.ChannelSettings, now int64) (*nodeEgressDecision, error) {
	if snapshot == nil || channelID <= 0 {
		return nil, ErrNodeEgressUnavailable
	}
	var channel *model.Channel
	for i := range snapshot.Channels {
		if snapshot.Channels[i].Id == channelID {
			if channel != nil {
				return nil, ErrNodeEgressUnavailable
			}
			channel = &snapshot.Channels[i]
		}
	}
	return resolveNodeEgressPolicyFor(snapshot, channel, settings, now, false)
}

func nodeEgressLocalApplied(revision int64) bool {
	nodeSync.mu.Lock()
	defer nodeSync.mu.Unlock()
	state := nodeSync.states[model.SyncTopicEgress]
	return !nodeSync.listFailed && state.AppliedAt > 0 && state.Revision == revision && state.Error == "" && len(state.Errors) == 0
}

func nodeEgressLocalChannelsApplied(revision int64) bool {
	nodeSync.mu.Lock()
	defer nodeSync.mu.Unlock()
	state := nodeSync.states[model.SyncTopicChannels]
	return !nodeSync.listFailed && state.AppliedAt > 0 && state.Revision == revision && state.Error == ""
}

func nodeEgressInstanceApplied(instance *model.SystemInstance, egressRevision, channelRevision int64) bool {
	if instance == nil {
		return false
	}
	var info SystemInstanceInfo
	if common.UnmarshalJsonStr(instance.Info, &info) != nil {
		return false
	}
	egress, hasEgress := info.Sync[model.SyncTopicEgress]
	channels, hasChannels := info.Sync[model.SyncTopicChannels]
	return hasEgress && egress.AppliedAt > 0 && egress.Revision == egressRevision && egress.Error == "" && len(egress.Errors) == 0 &&
		hasChannels && channels.AppliedAt > 0 && channels.Revision == channelRevision && channels.Error == "" && len(channels.Errors) == 0
}

// WithNodeEgressTransport composes only the attempt's shallow client copy.
// Legacy/direct requests return the original transport with zero extra I/O.
func WithNodeEgressTransport(ctx context.Context, channelID int, settings dto.ChannelSettings, next http.RoundTripper) (http.RoundTripper, error) {
	return withNodeEgressRequestTransport(ctx, ChannelEgressRequest{ChannelID: channelID, Settings: settings, Purpose: ChannelEgressRelayRequest}, next)
}

func withNodeEgressRequestTransport(ctx context.Context, request ChannelEgressRequest, next http.RoundTripper) (http.RoundTripper, error) {
	channelID, settings, purpose := request.ChannelID, request.Settings, request.Purpose
	allowDisabled := request.AllowDisabled && purpose == ChannelEgressRelayRequest
	if err := settings.NormalizeEgressNodePolicy(); err != nil {
		return nil, nodeEgressErrorf(nodeEgressReasonRejected, channelID, "")
	}
	if settings.EgressNodeMode == "" || settings.EgressNodeMode == dto.EgressNodeModeDirect {
		if next != nil {
			return next, nil
		}
		client, err := GetHttpClientWithProxySettings(settings.Proxy, settings)
		if err != nil {
			return nil, channelEgressReasonError(channelEgressReasonInvalidPolicy)
		}
		return client.Transport, nil
	}
	if ctx != nil && (ctx.Value(nodeEgressHopKey{}) != nil || common.IsSiteReview(ctx)) {
		return nil, nodeEgressErrorf(nodeEgressReasonRejected, channelID, "")
	}
	// The administrator test mark travels on the attempt context, so a channel
	// test of a disabled channel resolves here exactly as it does downstream.
	channelTest := nodeEgressIsChannelTest(ctx) || allowDisabled
	snapshot := nodeEgressSnapshotWait(ctx)
	if !nodeEgressSnapshotIsCurrent(snapshot) {
		return nil, nodeEgressErrorf(nodeEgressReasonSyncing, channelID, "")
	}
	now := common.GetTimestamp()
	if _, err := resolveNodeEgressPolicyForSnapshot(snapshot, channelID, settings, now, channelTest); err != nil {
		return nil, nodeEgressErrorf(nodeEgressPolicyFailureReason(snapshot, channelID, settings, now, channelTest), channelID, "")
	}
	return &nodeEgressTransport{next: next, channelID: channelID, settings: settings, purpose: purpose, channelTest: channelTest}, nil
}

// nodeEgressPolicyFailureReason names why a policy could not be resolved for one
// attempt. A row this node has not read yet is propagation; a read row that is
// disabled, has no usable credentials, or names only unusable targets is a
// concrete failure with its own cause.
func nodeEgressPolicyFailureReason(snapshot *model.EgressRuntimeSnapshot, channelID int, settings dto.ChannelSettings, now int64, allowDisabled bool) string {
	if snapshot == nil {
		return nodeEgressReasonSyncing
	}
	channel := nodeEgressSnapshotChannel(snapshot, channelID)
	if channel == nil {
		return nodeEgressReasonSyncing
	}
	var current dto.ChannelSettings
	if channel.Setting == nil || common.UnmarshalJsonStr(*channel.Setting, &current) != nil ||
		current.EgressNodeMode != settings.EgressNodeMode || !slices.Equal(current.EgressNodeRefs, settings.EgressNodeRefs) {
		return nodeEgressReasonSyncing
	}
	if channel.Status != common.ChannelStatusEnabled && !allowDisabled {
		return nodeEgressReasonDisabledChannel
	}
	if nodeEgressLiveInstance(common.GetNodeIdentity().Name, now) == nil {
		return nodeEgressReasonLocal
	}
	domainSecret := NodeRelayDomainSecret()
	domainSecretReady := len(domainSecret) >= 32
	clear(domainSecret)
	if (len(nodeEgressSigningKey()) == 0 && !domainSecretReady) || !common.RedisEnabled || common.RDB == nil {
		return nodeEgressReasonNotConfigured
	}
	// Everything else that can fail here is a selected endpoint that is
	// disabled, not a cluster node, or has no live heartbeat.
	return nodeEgressReasonOffline
}

type nodeEgressTransport struct {
	next        http.RoundTripper
	channelID   int
	settings    dto.ChannelSettings
	purpose     ChannelEgressPurpose
	channelTest bool
}

func (transport *nodeEgressTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	closeBody := true
	defer func() {
		if closeBody && req.Body != nil {
			_ = req.Body.Close()
		}
	}()
	if req.Context().Value(nodeEgressHopKey{}) != nil || common.IsSiteReview(req.Context()) {
		return nil, nodeEgressError()
	}
	snapshot := nodeEgressSnapshotWait(req.Context())
	if !nodeEgressSnapshotIsCurrent(snapshot) {
		return nil, nodeEgressErrorf(nodeEgressReasonSyncing, transport.channelID, "")
	}
	now := common.GetTimestamp()
	channelTest := nodeEgressIsChannelTest(req.Context()) || transport.channelTest
	decision, err := resolveNodeEgressPolicyForSnapshot(snapshot, transport.channelID, transport.settings, now, channelTest)
	if err != nil {
		// A channel this node has not applied yet reports syncing so the caller
		// retries; a genuinely absent, disabled or unreachable policy names the
		// real cause instead of one catch-all sentence.
		return nil, nodeEgressErrorf(nodeEgressPolicyFailureReason(snapshot, transport.channelID, transport.settings, now, channelTest), transport.channelID, "")
	}
	sourceName := common.GetNodeIdentity().Name
	source := nodeEgressLiveInstance(sourceName, now)
	if source == nil || source.StartedAt != common.StartTime {
		return nil, nodeEgressErrorf(nodeEgressReasonLocal, transport.channelID, sourceName)
	}
	// The local side only needs its own egress view to be applied: an unrelated
	// channel write must not block forwarding.
	if !nodeEgressLocalApplied(decision.revision) {
		return nil, nodeEgressErrorf(nodeEgressReasonSyncing, transport.channelID, sourceName)
	}
	knownSource := slices.ContainsFunc(snapshot.Endpoints, func(endpoint model.EgressEndpoint) bool {
		return endpoint.Kind == model.EgressEndpointKindClusterNode && endpoint.SourceKey == sourceName
	})
	if !knownSource {
		return nil, nodeEgressErrorf(nodeEgressReasonRejected, transport.channelID, sourceName)
	}
	if decision.allowed[sourceName] != nil {
		next := transport.next
		if next == nil {
			client, clientErr := GetHttpClientWithProxySettings(transport.settings.Proxy, transport.settings)
			if clientErr != nil {
				return nil, channelEgressReasonError(channelEgressReasonInvalidPolicy)
			}
			next = client.Transport
		}
		closeBody = false // The original transport owns an asynchronously written body.
		return next.RoundTrip(req)
	}
	domainSecret := NodeRelayDomainSecret()
	domainSecretReady := len(domainSecret) >= 32
	clear(domainSecret)
	if (len(nodeEgressSigningKey()) == 0 && !domainSecretReady) || !common.RedisEnabled || common.RDB == nil {
		return nil, nodeEgressErrorf(nodeEgressReasonNotConfigured, transport.channelID, "")
	}
	if _, err = nodeEgressSenderDestination(decision, transport.purpose, req.Method, req.URL.String(), req.Host); err != nil {
		return nil, nodeEgressErrorf(nodeEgressReasonRejected, transport.channelID, "")
	}
	type egressCandidate struct {
		instance      *model.SystemInstance
		origin        string
		domainMode    bool
		digestVersion int
	}
	var candidates []egressCandidate
	purposeUnsupported := false
	for name, instance := range decision.allowed {
		if name == sourceName {
			continue
		}
		// Liveness and the peer's supported digest version come from the latest
		// heartbeat row, not from the snapshot's older heartbeat copy.
		live := nodeEgressLiveInstance(name, now)
		if live == nil || live.StartedAt != instance.StartedAt {
			continue
		}
		// A purpose the target does not advertise is never put on the wire: an
		// older receiver re-encodes the control and rejects the extra field.
		if !channelEgressTargetSupports(live, transport.purpose) {
			purposeUnsupported = true
			continue
		}
		digestVersion := nodeEgressPeerDigestVersion(live)
		// A receiver that cannot read the scoped digest has no bridge endpoint at
		// all, so a non-relay purpose needs a target that advertises it.
		if transport.purpose != "" && channelEgressPurposeNeedsWire(transport.purpose, decision.channel.Type) && digestVersion != NodeEgressDigestVersion {
			purposeUnsupported = true
			continue
		}
		// A receiver that cannot read the scoped digest still needs both applied
		// revisions; requiring that here keeps a new sender from sending a
		// format the old receiver would reject.
		if digestVersion == 0 && !nodeEgressInstanceApplied(live, decision.revision, decision.channelRevision) {
			continue
		}
		if domain := NodeRelayDomain(name); domain != "" && domainSecretReady {
			domainInfo := &SystemInstanceEgressInfo{RelayURL: domain, Ready: true, ProtocolVersion: NodeEgressProtocolVersion}
			if nodeEgressProbeEligibleForRelay(instance, domainInfo, now) {
				candidates = append(candidates, egressCandidate{instance: instance, origin: domain, domainMode: true, digestVersion: digestVersion})
				continue
			}
		}
		if len(nodeEgressSigningKey()) == 0 {
			continue
		}
		var info SystemInstanceInfo
		if common.UnmarshalJsonStr(instance.Info, &info) != nil || info.Egress == nil || !info.Egress.Ready || info.Egress.ProtocolVersion != NodeEgressProtocolVersion {
			continue
		}
		origin, err := NodeRelayOrigin(info.Egress.RelayURL)
		if err == nil && origin == info.Egress.RelayURL && nodeEgressProbeEligibleForRelay(instance, info.Egress, now) {
			candidates = append(candidates, egressCandidate{instance: instance, origin: info.Egress.RelayURL, domainMode: false, digestVersion: digestVersion})
		}
	}
	if len(candidates) == 0 {
		// A live target that cannot carry this purpose is a version gap, not an
		// outage, and it is reported as such instead of falling back locally.
		if transport.purpose != "" && channelEgressPurposeNeedsWire(transport.purpose, decision.channel.Type) && purposeUnsupported {
			return nil, channelEgressTooOldError()
		}
		return nil, nodeEgressErrorf(nodeEgressReasonOffline, transport.channelID, "")
	}
	headers, err := nodeEgressBusinessHeaders(req.Header)
	if err != nil || req.Header.Get("Content-Encoding") != "" {
		return nil, nodeEgressErrorf(nodeEgressReasonRejected, transport.channelID, "")
	}
	bodyHash := sha256.New()
	var size int64
	if req.Body != nil && req.Body != http.NoBody {
		var reader io.ReadCloser
		if req.GetBody == nil {
			// SDK-built requests attach a body without GetBody; copy it once so the
			// sender can hash it and still forward the exact bytes downstream.
			payload, readErr := io.ReadAll(io.LimitReader(req.Body, nodeEgressRequestLimit()+1))
			_ = req.Body.Close()
			if readErr != nil || int64(len(payload)) > nodeEgressRequestLimit() {
				return nil, nodeEgressErrorf(nodeEgressReasonRejected, transport.channelID, "")
			}
			// http.RoundTripper must not mutate the caller's request; SDK retries
			// reuse it. Work on a shallow copy and leave req.GetBody untouched.
			req = req.Clone(req.Context())
			req.Body = io.NopCloser(bytes.NewReader(payload))
			req.GetBody = func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(payload)), nil }
			req.ContentLength = int64(len(payload))
		}
		reader, err := req.GetBody()
		if err != nil {
			return nil, nodeEgressErrorf(nodeEgressReasonRejected, transport.channelID, "")
		}
		size, err = io.Copy(bodyHash, io.LimitReader(reader, nodeEgressRequestLimit()+1))
		_ = reader.Close()
		if err != nil || size > nodeEgressRequestLimit() || req.ContentLength > 0 && req.ContentLength != size {
			return nil, nodeEgressErrorf(nodeEgressReasonRejected, transport.channelID, "")
		}
	}
	// Plain relay of a channel whose paths are reviewed keeps the old wire
	// format so an older target can still serve it. Every other request names its
	// purpose and is only sent after candidate filtering confirmed the target
	// advertises it.
	purposeOnWire := transport.purpose
	if purposeOnWire == ChannelEgressRelayRequest && channelEgressRelayKeepsPathRules(decision.channel.Type) {
		purposeOnWire = ""
	}
	control := nodeEgressRelayRequest{Version: NodeEgressProtocolVersion, Action: "relay", Source: sourceName, SourceStartedAt: source.StartedAt,
		Hop: 1, ChannelID: transport.channelID, Revision: decision.revision, ChannelRevision: decision.channelRevision,
		PolicyDigest: decision.digest, PolicyDigestVersion: NodeEgressDigestVersion,
		ChannelTest: channelTest, Purpose: string(purposeOnWire), Method: req.Method, URL: req.URL.String(), Host: req.Host,
		Headers: headers, BodySize: size, BodyHash: hex.EncodeToString(bodyHash.Sum(nil))}
	var lastErr error
	for attempt := range min(2, len(candidates)) {
		index, err := rand.Int(rand.Reader, big.NewInt(int64(len(candidates))))
		if err != nil {
			return nil, nodeEgressErrorf(nodeEgressReasonRejected, transport.channelID, "")
		}
		target := candidates[index.Int64()]
		candidates = slices.Delete(candidates, int(index.Int64()), int(index.Int64())+1)
		control.Target, control.StartedAt, control.Origin = target.instance.NodeName, target.instance.StartedAt, target.origin
		if target.digestVersion == NodeEgressDigestVersion {
			control.PolicyDigestVersion, control.PolicyDigest = NodeEgressDigestVersion, decision.digest
			control.ChannelTest = channelTest
		} else {
			// An old receiver re-encodes the control and compares the digest it
			// recomputes itself, so the legacy shape needs the legacy digest, not
			// an empty field that can never match. Channel testing and purposes are
			// newer than that shape, so a relay request keeps them absent.
			control.PolicyDigestVersion, control.PolicyDigest = 0, decision.legacyDigest
			control.ChannelTest, control.Purpose = false, ""
		}
		control.Timestamp, control.Nonce = common.GetTimestamp(), rand.Text()
		control.MAC = control.signatureWithMode(target.domainMode)
		response, err := nodeEgressSendWithRetry(req.Context(), req, control, transport.settings, target.domainMode)
		if err == nil {
			return response, nil
		}
		if IsUpstreamFirstByteTimeout(err) {
			return nil, err
		}
		lastErr = err
		var beforeWrite *nodeEgressBeforeWriteError
		if attempt != 0 || !errors.As(err, &beforeWrite) || req.Context().Err() != nil || nodeEgressRuntimeSnapshot() != snapshot {
			return nil, nodeEgressWrapError(err, transport.channelID, target.instance.NodeName)
		}
	}
	if lastErr != nil {
		return nil, nodeEgressWrapError(lastErr, transport.channelID, "")
	}
	return nil, nodeEgressErrorf(nodeEgressReasonRejected, transport.channelID, "")
}

// resolveNodeEgressPolicyForSnapshot resolves one channel from the snapshot with
// the attempt's own settings; allowDisabled is set only by an authenticated
// administrator channel test.
func resolveNodeEgressPolicyForSnapshot(snapshot *model.EgressRuntimeSnapshot, channelID int, settings dto.ChannelSettings, now int64, allowDisabled bool) (*nodeEgressDecision, error) {
	if snapshot == nil || channelID <= 0 {
		return nil, ErrNodeEgressUnavailable
	}
	var channel *model.Channel
	for i := range snapshot.Channels {
		if snapshot.Channels[i].Id == channelID {
			if channel != nil {
				return nil, ErrNodeEgressUnavailable
			}
			channel = &snapshot.Channels[i]
		}
	}
	return resolveNodeEgressPolicyFor(snapshot, channel, settings, now, allowDisabled)
}

type nodeEgressHeader struct {
	Name   string   `json:"name"`
	Values []string `json:"values"`
}

type nodeEgressRelayRequest struct {
	Version         int    `json:"version"`
	Action          string `json:"action"`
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
	// which continues to require exact applied revisions on both nodes; the
	// field is omitted for it so a receiver that predates it re-encodes and
	// compares the same bytes.
	PolicyDigestVersion int `json:"policy_digest_version,omitempty"`
	// ChannelTest marks an administrator channel test, which may run against a
	// disabled channel. It is inside the MAC-covered control; ordinary traffic
	// never sets it and a user request cannot inject it.
	ChannelTest bool `json:"channel_test,omitempty"`
	// Purpose names the channel's outbound operation so the receiver applies
	// the matching destination allowlist. It is omitted for legacy traffic.
	Purpose  string             `json:"purpose,omitempty"`
	Method   string             `json:"method"`
	URL      string             `json:"url"`
	Host     string             `json:"host"`
	Headers  []nodeEgressHeader `json:"headers"`
	BodySize int64              `json:"body_size"`
	BodyHash string             `json:"body_hash"`
	MAC      string             `json:"mac"`
}

func (request nodeEgressRelayRequest) signature() string {
	request.MAC = ""
	encoded, err := common.Marshal(request)
	if err != nil {
		return ""
	}
	return nodeEgressMACForPurpose("relay-request", "relay", "1", http.MethodPost, NodeEgressInternalPath, string(encoded))
}

type nodeEgressRelayResponse struct {
	Status        int                `json:"status"`
	Headers       []nodeEgressHeader `json:"headers"`
	ContentLength int64              `json:"content_length"`
	Proto         string             `json:"proto"`
	Failure       string             `json:"failure"`
	MAC           string             `json:"mac"`
}

func (response nodeEgressRelayResponse) signature(request nodeEgressRelayRequest) string {
	response.MAC = ""
	encoded, err := common.Marshal(response)
	if err != nil {
		return ""
	}
	return nodeEgressMACForPurpose("relay-response", "relay-response", request.MAC, string(encoded))
}

// Controls are framed separately from exact request/response bytes. Canonical
// re-encoding rejects duplicate, differently cased and unknown control fields.
// No public request header is used as a control or an authentication proof.
func nodeEgressBusinessHeaders(header http.Header) ([]nodeEgressHeader, error) {
	skip := map[string]bool{"connection": true, "keep-alive": true, "proxy-authenticate": true, "proxy-authorization": true, "te": true, "trailer": true,
		"transfer-encoding": true, "upgrade": true, "host": true, "content-length": true, "cookie": true, "cookie2": true, "set-cookie": true,
		"forwarded": true, "x-real-ip": true, "cf-connecting-ip": true, "x-security-proof": true, "x-csrf-token": true, "x-xsrf-token": true}
	for _, value := range header.Values("Connection") {
		for field := range strings.SplitSeq(value, ",") {
			skip[strings.ToLower(strings.TrimSpace(field))] = true
		}
	}
	seen := make(map[string]bool, len(header))
	result := make([]nodeEgressHeader, 0, len(header))
	for name, values := range header {
		lower := strings.ToLower(name)
		if !httpguts.ValidHeaderFieldName(name) || seen[lower] {
			return nil, ErrNodeEgressUnavailable
		}
		seen[lower] = true
		if skip[lower] || strings.HasPrefix(lower, "x-new-api-") || strings.HasPrefix(lower, "x-node-egress-") || strings.HasPrefix(lower, "x-node-") || strings.HasPrefix(lower, "x-internal-") || strings.HasPrefix(lower, "x-relay-") || strings.HasPrefix(lower, "x-gateway-") || strings.HasPrefix(lower, "x-forwarded-") || strings.HasPrefix(lower, "sec-websocket-") {
			continue
		}
		if len(values) == 0 || len(values) > 128 {
			return nil, ErrNodeEgressUnavailable
		}
		for _, value := range values {
			if !httpguts.ValidHeaderFieldValue(value) {
				return nil, ErrNodeEgressUnavailable
			}
		}
		result = append(result, nodeEgressHeader{Name: lower, Values: slices.Clone(values)})
	}
	slices.SortFunc(result, func(a, b nodeEgressHeader) int { return strings.Compare(a.Name, b.Name) })
	encoded, err := common.Marshal(result)
	if err != nil || len(encoded) > nodeEgressControlLimit/2 {
		return nil, ErrNodeEgressUnavailable
	}
	return result, nil
}

func nodeEgressResponseHeaders(header http.Header) ([]nodeEgressHeader, error) {
	skip := map[string]bool{"connection": true, "keep-alive": true, "proxy-authenticate": true, "proxy-authorization": true, "te": true, "trailer": true,
		"transfer-encoding": true, "upgrade": true, "content-length": true}
	result := make([]nodeEgressHeader, 0, len(header))
	for name, values := range header {
		lower := strings.ToLower(name)
		if skip[lower] || !httpguts.ValidHeaderFieldName(name) || lower == strings.ToLower(nodeEgressReplyHeader) || strings.HasPrefix(lower, "x-new-api-") || strings.HasPrefix(lower, "x-node-") || strings.HasPrefix(lower, "x-internal-") || strings.HasPrefix(lower, "x-relay-") || strings.HasPrefix(lower, "x-gateway-") {
			continue
		}
		if len(values) == 0 || len(values) > 128 {
			return nil, ErrNodeEgressUnavailable
		}
		for _, value := range values {
			if !httpguts.ValidHeaderFieldValue(value) {
				return nil, ErrNodeEgressUnavailable
			}
		}
		result = append(result, nodeEgressHeader{Name: lower, Values: slices.Clone(values)})
	}
	slices.SortFunc(result, func(a, b nodeEgressHeader) int { return strings.Compare(a.Name, b.Name) })
	encoded, err := common.Marshal(result)
	if err != nil || len(encoded) > nodeEgressControlLimit/2 {
		return nil, ErrNodeEgressUnavailable
	}
	return result, nil
}

func nodeEgressRestoreHeaders(entries []nodeEgressHeader) (http.Header, error) {
	headers := make(http.Header)
	for _, entry := range entries {
		name := http.CanonicalHeaderKey(entry.Name)
		if _, duplicate := headers[name]; duplicate {
			return nil, ErrNodeEgressUnavailable
		}
		headers[name] = slices.Clone(entry.Values)
	}
	validated, err := nodeEgressBusinessHeaders(headers)
	validatedJSON, validatedErr := common.Marshal(validated)
	originalJSON, originalErr := common.Marshal(entries)
	if err != nil || validatedErr != nil || originalErr != nil || !bytes.Equal(validatedJSON, originalJSON) {
		return nil, ErrNodeEgressUnavailable
	}
	return headers, nil
}

func nodeEgressRestoreResponseHeaders(entries []nodeEgressHeader) (http.Header, error) {
	headers := make(http.Header)
	for _, entry := range entries {
		name := http.CanonicalHeaderKey(entry.Name)
		if _, duplicate := headers[name]; duplicate {
			return nil, ErrNodeEgressUnavailable
		}
		headers[name] = slices.Clone(entry.Values)
	}
	validated, err := nodeEgressResponseHeaders(headers)
	validatedJSON, validatedErr := common.Marshal(validated)
	originalJSON, originalErr := common.Marshal(entries)
	if err != nil || validatedErr != nil || originalErr != nil || !bytes.Equal(validatedJSON, originalJSON) {
		return nil, ErrNodeEgressUnavailable
	}
	return headers, nil
}

func nodeEgressRequestLimit() int64 {
	mb := constant.MaxRequestBodyMB
	if mb <= 0 {
		return nodeEgressBodyLimit
	}
	return int64(min(mb, nodeEgressBodyLimit>>20)) << 20
}

type nodeEgressWireBody struct {
	io.Reader
	io.Closer
}

func sendNodeEgressWithMode(original *http.Request, control nodeEgressRelayRequest, settings dto.ChannelSettings, domainMode bool) (*http.Response, error) {
	encoded, err := common.Marshal(control)
	if err != nil || len(encoded) > nodeEgressControlLimit {
		return nil, ErrNodeEgressUnavailable
	}
	var prefix [4]byte
	binary.BigEndian.PutUint32(prefix[:], uint32(len(encoded)))
	var body io.ReadCloser = http.NoBody
	if control.BodySize != 0 {
		body, err = original.GetBody()
		if err != nil {
			return nil, ErrNodeEgressUnavailable
		}
	}
	wire := &nodeEgressWireBody{Reader: io.MultiReader(bytes.NewReader(prefix[:]), bytes.NewReader(encoded), body), Closer: body}
	req, err := http.NewRequestWithContext(original.Context(), http.MethodPost, control.Origin+NodeEgressInternalPath, wire)
	if err != nil {
		_ = wire.Close()
		return nil, ErrNodeEgressUnavailable
	}
	req.ContentLength, req.GetBody = int64(4+len(encoded))+control.BodySize, nil
	req.Header.Set("Content-Type", nodeEgressContentType)
	var client *http.Client
	if domainMode {
		client, err = newNodeDomainClient(control.Target, control.Origin)
	} else {
		client, err = nodeEgressHTTPClientFactory(control.Target, control.Origin)
	}
	if err != nil {
		_ = wire.Close()
		return nil, ErrNodeEgressUnavailable
	}
	defer client.CloseIdleConnections()
	// No whole-stream probe timeout, no shared-client mutation, no automatic
	// replay. The first-byte timer surrounds the real upstream response body.
	attemptClient := *client
	attemptClient.Timeout = 0
	if base, ok := client.Transport.(*http.Transport); ok {
		owned := base.Clone()
		owned.ResponseHeaderTimeout = time.Duration(max(0, min(common.RelayResponseHeaderTimeout, maxTimeoutSeconds))) * time.Second
		attemptClient.Transport = owned
		defer owned.CloseIdleConnections()
	}
	attemptClient.Transport = withUpstreamFirstByteTimeout(attemptClient.Transport, EffectiveUpstreamFirstByteTimeoutSeconds(settings))
	attemptClient.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	response, err := attemptClient.Do(req)
	if err != nil {
		if IsUpstreamFirstByteTimeout(err) {
			// The internal HTTP status is not an observed provider status.
			return nil, types.NewErrorWithStatusCode(&upstreamFirstByteTimeoutError{}, types.ErrorCodeUpstreamFirstByteTimeout, http.StatusGatewayTimeout)
		}
		return nil, err
	}
	var reply nodeEgressRelayResponse
	values := response.Header.Values(nodeEgressReplyHeader)
	var metadata []byte
	if len(values) == 1 && len(values[0]) <= base64.RawURLEncoding.EncodedLen(nodeEgressControlLimit) {
		metadata, err = base64.RawURLEncoding.DecodeString(values[0])
	} else {
		err = ErrNodeEgressUnavailable
	}
	if err != nil || response.StatusCode != http.StatusOK || common.Unmarshal(metadata, &reply) != nil || len(reply.MAC) != sha256.Size*2 || !hmac.Equal([]byte(reply.MAC), []byte(reply.signatureWithMode(domainMode, control))) {
		_ = response.Body.Close()
		return nil, nodeEgressReceiverFailure(response, control)
	}
	if reply.Failure != "" {
		_ = response.Body.Close()
		if reply.Failure == "first_byte_timeout" {
			return nil, types.NewErrorWithStatusCode(&upstreamFirstByteTimeoutError{}, types.ErrorCodeUpstreamFirstByteTimeout, http.StatusGatewayTimeout)
		}
		return nil, ErrNodeEgressUnavailable
	}
	headers, err := nodeEgressRestoreResponseHeaders(reply.Headers)
	if err != nil || reply.Status < 200 || reply.Status > 599 || reply.ContentLength < -1 {
		_ = response.Body.Close()
		return nil, ErrNodeEgressUnavailable
	}
	response.Header = headers
	response.StatusCode, response.Status = reply.Status, fmt.Sprintf("%d %s", reply.Status, http.StatusText(reply.Status))
	response.ContentLength, response.Request = reply.ContentLength, original
	response.Proto = reply.Proto
	response.ProtoMajor, response.ProtoMinor = 1, 1
	response.Close, response.Uncompressed, response.Trailer, response.TransferEncoding = true, false, nil, nil
	return response, nil
}

func nodeEgressInternalRequestForOrigin(r *http.Request, expectedOrigin string) bool {
	rawOrigin := expectedOrigin
	if rawOrigin == "" {
		rawOrigin = os.Getenv("NODE_RELAY_URL")
	}
	origin, err := NodeRelayOrigin(rawOrigin)
	if err != nil {
		return false
	}
	target, err := url.Parse(origin)
	return err == nil && r.Host == target.Host && r.TLS != nil && len(r.TLS.VerifiedChains) > 0 && len(r.TLS.PeerCertificates) > 0 && r.Method == http.MethodPost && r.URL.Path == NodeEgressInternalPath && (r.URL.RawPath == "" || r.URL.RawPath == NodeEgressInternalPath) && r.URL.RawQuery == "" &&
		!r.URL.ForceQuery && r.Header.Get("Content-Encoding") == "" && r.Header.Get("Cookie") == "" && r.Header.Get("Authorization") == "" && r.Header.Get("X-Security-Proof") == ""
}

func nodeEgressPeerMatches(r *http.Request, expected string) bool {
	if r == nil || r.TLS == nil || len(r.TLS.VerifiedChains) == 0 || len(r.TLS.PeerCertificates) == 0 {
		return false
	}
	return nodeEgressCertificateMatchesNode(r.TLS.PeerCertificates[0], expected)
}

// HandleNodeEgressRelay is a local sender only: it never enters channel
// distribution, authorization, concurrency, retry, accounting or usage handlers.
func HandleNodeEgressRelay(w http.ResponseWriter, r *http.Request) {
	handleNodeEgressRelayWithMode(w, r, "", false)
}

func handleNodeEgressRelayWithMode(w http.ResponseWriter, r *http.Request, expectedOrigin string, domainMode bool) {
	handleNodeEgressRelayWithIdentity(w, r, expectedOrigin, domainMode, common.GetNodeIdentity().Name, common.StartTime)
}

func handleNodeEgressRelayWithIdentity(w http.ResponseWriter, r *http.Request, expectedOrigin string, domainMode bool, localNodeName string, localStartTime int64) {
	if !nodeEgressInternalRequestForOrigin(r, expectedOrigin) {
		http.Error(w, "node egress unavailable", http.StatusServiceUnavailable)
		return
	}
	if r.Header.Get("Content-Type") != nodeEgressContentType {
		handleNodeEgressProbeWithIdentity(w, r, expectedOrigin, domainMode, localNodeName, localStartTime)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	defer r.Body.Close()
	if !nodeEgressInternalRequestForOrigin(r, expectedOrigin) {
		http.Error(w, "node egress unavailable", http.StatusServiceUnavailable)
		return
	}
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
	var control nodeEgressRelayRequest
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
			localOrigin = local.RelayURL
			localReady = local.Ready
		}
	}
	if err != nil || !bytes.Equal(encoded, canonical) || !localReady || localOrigin == "" || control.Version != NodeEgressProtocolVersion || control.Action != "relay" || control.Hop != 1 ||
		!nodeEgressPeerMatches(r, control.Source) ||
		control.Target != localNodeName || control.Source == control.Target || control.StartedAt != localStartTime || control.SourceStartedAt <= 0 || control.Origin != localOrigin ||
		control.Source == "" || len(control.Source) > 128 || len(control.Nonce) < 20 || len(control.Nonce) > 64 || control.Timestamp < now-60 || control.Timestamp > now+60 ||
		control.BodySize < 0 || control.BodySize > nodeEgressRequestLimit() || len(control.MAC) != sha256.Size*2 || !hmac.Equal([]byte(control.MAC), []byte(control.signatureWithMode(domainMode))) {
		http.Error(w, "node egress unavailable", http.StatusServiceUnavailable)
		return
	}
	snapshot := nodeEgressRuntimeSnapshot()
	if !nodeEgressSnapshotIsCurrent(snapshot) {
		writeNodeEgressRelayStatus(w, nodeEgressStatusSyncing)
		return
	}
	// Liveness and the target's applied state come from the latest heartbeat
	// rows, not from the snapshot's older copies.
	source := nodeEgressActiveInstance(snapshot, control.Source, now)
	target := nodeEgressActiveInstance(snapshot, control.Target, now)
	if !nodeEgressSnapshotFresh(snapshot, now) || source == nil || target == nil || source.StartedAt != control.SourceStartedAt || target.StartedAt != localStartTime {
		writeNodeEgressRelayStatus(w, nodeEgressStatusRejected)
		return
	}
	// Scoped-digest traffic proves the sender's configuration matches this
	// snapshot, so only legacy traffic needs the exact applied revisions.
	if control.PolicyDigestVersion == 0 && (!nodeEgressLocalApplied(control.Revision) || !nodeEgressLocalChannelsApplied(control.ChannelRevision)) {
		writeNodeEgressRelayStatus(w, nodeEgressStatusSyncing)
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
	verdict := nodeEgressPolicyVerdict(snapshot, &control, channel.Status)
	if verdict.state == nodeEgressPolicySyncing {
		// The body is still untouched, so the sender may retry safely.
		writeNodeEgressRelayStatus(w, nodeEgressStatusSyncing)
		return
	}
	if verdict.state == nodeEgressPolicyReject {
		writeNodeEgressRelayStatus(w, nodeEgressStatusRejected)
		return
	}
	decision := verdict.decision
	if verdict.state == nodeEgressPolicyLegacy {
		// An unchanged sender still requires both nodes to have applied the exact
		// same global revisions that it advertised.
		if !nodeEgressLocalApplied(control.Revision) || !nodeEgressLocalChannelsApplied(control.ChannelRevision) || !nodeEgressInstanceApplied(source, control.Revision, control.ChannelRevision) {
			writeNodeEgressRelayStatus(w, nodeEgressStatusSyncing)
			return
		}
		legacy, err := resolveNodeEgressPolicyFor(snapshot, channel, settings, now, control.ChannelTest)
		if err != nil {
			writeNodeEgressRelayStatus(w, nodeEgressStatusSyncing)
			return
		}
		// The legacy digest covers every row plus both global revisions, so it
		// must be recomputed with the old algorithm and compared to the value an
		// unchanged sender still sends.
		legacyDigest, err := nodeEgressLegacyDecisionDigest(snapshot, legacy)
		if err != nil || legacy.revision != control.Revision || legacy.channelRevision != control.ChannelRevision || legacyDigest != control.PolicyDigest {
			writeNodeEgressRelayStatus(w, nodeEgressStatusSyncing)
			return
		}
		decision = legacy
	}
	// A digest only proves that both ends read the same configuration. Whether
	// this target may serve the request is decided from this snapshot alone,
	// which is what closes the exclude mode gap.
	if decision == nil || decision.allowed[control.Target] == nil {
		writeNodeEgressRelayStatus(w, nodeEgressStatusRejected)
		return
	}
	upstreamURL, err := nodeEgressReceiverURL(decision, control.Purpose, control.Method, control.URL, control.Host)
	if err != nil {
		writeNodeEgressRelayStatus(w, nodeEgressStatusRejected)
		return
	}
	if decision.awsRegions == nil {
		publication := nodeEgressSnapshotPublication.Load()
		if publication != nil && publication.runtime == snapshot {
			decision.awsRegions = publication.awsRegions[channel.Id]
		}
	}
	headers, err := nodeEgressRestoreHeaders(control.Headers)
	if err != nil || headers.Get("Content-Encoding") != "" {
		http.Error(w, "node egress unavailable", http.StatusServiceUnavailable)
		return
	}
	nonceDigest := sha256.Sum256([]byte(control.Source + "\x00" + control.Nonce))
	nonceCtx, cancelNonce := context.WithTimeout(r.Context(), time.Second)
	claimed, err := common.RDB.SetNX(nonceCtx, "node-egress:nonce:relay:"+hex.EncodeToString(nonceDigest[:]), "1", 3*time.Minute).Result()
	cancelNonce()
	if err != nil || !claimed {
		http.Error(w, "node egress unavailable", http.StatusServiceUnavailable)
		return
	}
	storage, err := common.CreateBodyStorageFromReader(r.Body, control.BodySize, nodeEgressRequestLimit())
	if err != nil {
		http.Error(w, "node egress unavailable", http.StatusServiceUnavailable)
		return
	}
	defer storage.Close()
	reader, err := storage.NewReader()
	if err != nil {
		http.Error(w, "node egress unavailable", http.StatusServiceUnavailable)
		return
	}
	digest := sha256.New()
	_, err = io.Copy(digest, reader)
	_ = reader.Close()
	if err != nil || storage.Size() != control.BodySize || control.BodyHash != hex.EncodeToString(digest.Sum(nil)) || nodeEgressRuntimeSnapshot() != snapshot {
		http.Error(w, "node egress unavailable", http.StatusServiceUnavailable)
		return
	}
	_ = http.NewResponseController(w).SetReadDeadline(time.Time{})
	reader, err = storage.NewReader()
	if err != nil {
		http.Error(w, "node egress unavailable", http.StatusServiceUnavailable)
		return
	}
	defer reader.Close()
	ctx := context.WithValue(r.Context(), nodeEgressHopKey{}, 1)
	upstream, err := http.NewRequestWithContext(ctx, control.Method, upstreamURL.String(), reader)
	if err != nil {
		http.Error(w, "node egress unavailable", http.StatusServiceUnavailable)
		return
	}
	upstream.Header = make(http.Header)
	for _, header := range control.Headers {
		upstream.Header[http.CanonicalHeaderKey(header.Name)] = slices.Clone(header.Values)
	}
	upstream.Host, upstream.ContentLength, upstream.GetBody = control.Host, control.BodySize, nil
	client := nodeEgressUpstreamClientFactory(decision.settings, upstreamURL)
	defer client.CloseIdleConnections()
	response, err := client.Do(upstream)
	if err != nil {
		failure := "transport"
		if IsUpstreamFirstByteTimeout(err) {
			failure = "first_byte_timeout"
		}
		reply := nodeEgressRelayResponse{Failure: failure}
		reply.MAC = reply.signatureWithMode(domainMode, control)
		metadata, _ := common.Marshal(reply)
		w.Header().Set(nodeEgressReplyHeader, base64.RawURLEncoding.EncodeToString(metadata))
		w.WriteHeader(http.StatusOK)
		return
	}
	defer response.Body.Close()
	responseHeaders, err := nodeEgressResponseHeaders(response.Header)
	if err != nil || response.StatusCode == http.StatusSwitchingProtocols {
		http.Error(w, "node egress unavailable", http.StatusServiceUnavailable)
		return
	}
	reply := nodeEgressRelayResponse{Status: response.StatusCode, Headers: responseHeaders, ContentLength: response.ContentLength, Proto: response.Proto}
	reply.MAC = reply.signatureWithMode(domainMode, control)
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
			// Returning normally would convert a truncated chunked stream into
			// clean EOF. net/http consumes this sentinel without a panic log.
			panic(http.ErrAbortHandler)
		}
	}
}

// nodeEgressSenderDestination validates the destination of a channel request
// before it is sent to a bound node. A blank purpose keeps the original relay
// path check, so an unupgraded sender is handled exactly as before.
func nodeEgressSenderDestination(decision *nodeEgressDecision, purpose ChannelEgressPurpose, method, raw, host string) (*url.URL, error) {
	if purpose == "" {
		return nodeEgressUpstreamURL(decision, method, raw, host)
	}
	if !ChannelEgressAllowedDestination(decision, purpose, method, raw, host) {
		return nil, ErrNodeEgressUnavailable
	}
	return url.Parse(raw)
}

// nodeEgressReceiverURL validates the destination a bound node received. The
// purpose is authenticated because it is part of the signed control; an unknown
// purpose is refused instead of guessed, so the new entry points cannot widen
// the relay path rules of an older node.
func nodeEgressReceiverURL(decision *nodeEgressDecision, purpose, method, raw, host string) (*url.URL, error) {
	if purpose == "" {
		return nodeEgressUpstreamURL(decision, method, raw, host)
	}
	if !ChannelEgressAllowedDestination(decision, ChannelEgressPurpose(purpose), method, raw, host) {
		return nil, ErrNodeEgressUnavailable
	}
	return url.Parse(raw)
}

// channelEgressRelayKeepsPathRules reports whether a relay request of this
// channel type is restricted to the reviewed provider path list. The list only
// covers the OpenAI and Anthropic shapes, so every other channel type relays
// under the same channel-host and safe-path check as a named purpose; otherwise
// a bound channel of any other provider could never be relayed at all.
func channelEgressRelayKeepsPathRules(channelType int) bool {
	return channelType == constant.ChannelTypeOpenAI || channelType == constant.ChannelTypeAnthropic
}

// channelEgressPurposeNeedsWire reports whether a purpose has to travel in the
// signed control. A relay request of a reviewed channel shape is the only case
// that still fits the older wire format, so an unchanged target keeps serving
// it; every other request names its purpose and therefore needs a target that
// can read it back.
func channelEgressPurposeNeedsWire(purpose ChannelEgressPurpose, channelType int) bool {
	return purpose != ChannelEgressRelayRequest || !channelEgressRelayKeepsPathRules(channelType)
}

// P1 verifies only provider paths whose URL rules have been reviewed here.
// SDKs, absolute-path overrides, proxy-side DNS and internal upstreams are not
// inferred from the signed URL; unsupported paths fail before either dial.
func nodeEgressUpstreamURL(decision *nodeEgressDecision, method, raw, host string) (*url.URL, error) {
	if decision == nil || !slices.Contains([]string{http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete, http.MethodHead, http.MethodOptions}, method) || len(raw) > 8192 || strings.ContainsAny(raw, "\\#") || strings.ContainsFunc(raw, unicode.IsControl) ||
		(decision.channel.Type != constant.ChannelTypeOpenAI && decision.channel.Type != constant.ChannelTypeAnthropic) {
		return nil, ErrNodeEgressUnavailable
	}
	target, err := url.Parse(raw)
	if err != nil || target.Scheme != "https" || target.User != nil || target.Opaque != "" || target.Hostname() == "" || target.Fragment != "" || host != "" && host != target.Host {
		return nil, ErrNodeEgressUnavailable
	}
	if _, err := NodeRelayOrigin("https://" + target.Host); err != nil {
		return nil, ErrNodeEgressUnavailable
	}
	if _, err := url.ParseQuery(target.RawQuery); err != nil {
		return nil, ErrNodeEgressUnavailable
	}
	path := target.Path
	if !strings.HasPrefix(path, "/") || strings.Contains(path, "//") || strings.ContainsRune(path, '\\') || strings.ContainsFunc(path, unicode.IsControl) {
		return nil, ErrNodeEgressUnavailable
	}
	for segment := range strings.SplitSeq(path, "/") {
		if segment == "." || segment == ".." {
			return nil, ErrNodeEgressUnavailable
		}
	}
	escaped := strings.ToLower(target.EscapedPath())
	for _, forbidden := range []string{"%2f", "%5c", "%2e", "%25"} {
		if strings.Contains(escaped, forbidden) {
			return nil, ErrNodeEgressUnavailable
		}
	}
	bases := slices.Clone(decision.settings.BaseURLs)
	if len(bases) == 0 {
		base := constant.GetChannelBaseURL(decision.channel.Type)
		if decision.channel.BaseURL != nil && *decision.channel.BaseURL != "" {
			base = *decision.channel.BaseURL
		}
		bases = []string{base}
	}
	for _, rawBase := range bases {
		base, err := url.Parse(rawBase)
		if err != nil || base.Scheme != "https" || base.User != nil || base.RawQuery != "" || base.Fragment != "" || !strings.EqualFold(target.Hostname(), base.Hostname()) {
			continue
		}
		targetPort, basePort := target.Port(), base.Port()
		if targetPort == "" {
			targetPort = "443"
		}
		if basePort == "" {
			basePort = "443"
		}
		if targetPort != basePort {
			continue
		}
		suffix, matches := strings.CutPrefix(path, strings.TrimRight(base.Path, "/")+"/")
		if !matches {
			continue
		}
		if decision.channel.Type == constant.ChannelTypeAnthropic {
			if suffix == "v1/messages" {
				return target, nil
			}
			continue
		}
		if slices.Contains([]string{"v1/chat/completions", "v1/responses", "v1/responses/compact", "v1/messages", "v1/embeddings", "v1/images/generations", "v1/images/edits", "v1/audio/speech", "v1/audio/transcriptions", "v1/audio/translations", "v1/moderations", "v1/rerank"}, suffix) {
			return target, nil
		}
	}
	return nil, ErrNodeEgressUnavailable
}

// nodeEgressFailingClient is the client a bound channel gets when its own
// snapshot cannot build a usable upstream client. It fails instead of dialing.
func nodeEgressFailingClient() *http.Client {
	return &http.Client{Transport: failingRoundTripper{}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

type failingRoundTripper struct{}

func (failingRoundTripper) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, ErrNodeEgressUnavailable
}

func newNodeEgressUpstreamClient(settings dto.ChannelSettings, target *url.URL) *http.Client {
	// The channel proxy is part of the receiver's own channel snapshot, so using
	// it here cannot widen what the sender chose. It is the same proxy client the
	// channel would use without a bound node; the direct case keeps the dial-time
	// address pin below.
	if strings.TrimSpace(settings.Proxy) != "" {
		proxyURL, _, proxyErr := common.ParseProxyURLRuntime(strings.TrimSpace(settings.Proxy))
		if proxyErr != nil || proxyURL == nil {
			return nodeEgressFailingClient()
		}
		policy := NormalizeHTTPTransportPolicy(settings)
		policy.UpstreamFirstByteTimeoutSeconds = EffectiveUpstreamFirstByteTimeoutSeconds(settings)
		client, err := newHTTPClientFromPolicy(policy, proxyURL, nodeEgressUpstreamTLSConfig(target))
		if err != nil {
			return nodeEgressFailingClient()
		}
		// Refuse only local destinations the proxy must not reach; a domain is
		// resolved by the proxy itself, never by this node's DNS (which may be
		// unavailable or return fake-ip addresses). Relay redirects stay
		// unfollowed exactly as on the direct branch.
		if !nodeEgressProxyDestinationAllowed(target) {
			return nodeEgressFailingClient()
		}
		client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		return client
	}
	transport := &http.Transport{Proxy: nil, DisableCompression: true, TLSHandshakeTimeout: 10 * time.Second, ResponseHeaderTimeout: time.Duration(max(0, min(common.RelayResponseHeaderTimeout, maxTimeoutSeconds))) * time.Second,
		TLSClientConfig: nodeEgressUpstreamTLSConfig(target),
		DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(address)
			if err != nil || !strings.EqualFold(host, target.Hostname()) {
				return nil, ErrNodeEgressUnavailable
			}
			addresses, err := net.DefaultResolver.LookupIPAddr(ctx, host)
			if err != nil || len(addresses) == 0 {
				return nil, ErrNodeEgressUnavailable
			}
			protection := common.SSRFProtection{}
			for _, address := range addresses {
				ip := address.IP
				// Local-use NAT64 is not in the shared legacy range list.
				if protection.ValidateResolvedIP(host, ip) != nil || ip.To4() == nil && strings.HasPrefix(ip.String(), "64:ff9b:1:") {
					return nil, ErrNodeEgressUnavailable
				}
			}
			return (&net.Dialer{Timeout: 30 * time.Second}).DialContext(ctx, network, net.JoinHostPort(addresses[0].IP.String(), port))
		}}
	applyHTTP1Force(transport)
	transport.DisableKeepAlives = true
	client := newRelayHTTPClient(withUpstreamFirstByteTimeout(transport, EffectiveUpstreamFirstByteTimeoutSeconds(settings)))
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return client
}

// nodeEgressUpstreamTLSConfig pins the TLS server name to the destination host,
// so a proxy or a redirect cannot silently serve another host's certificate.
func nodeEgressUpstreamTLSConfig(target *url.URL) *tls.Config {
	return &tls.Config{MinVersion: tls.VersionTLS12, ServerName: target.Hostname()}
}

// nodeEgressProxyDestinationAllowed rejects a local target on a proxy branch
// without doing local DNS: an administrator's channel proxy may be the only
// working resolver, and fake-ip ranges like 198.18.0.0/15 must still reach it.
func nodeEgressProxyDestinationAllowed(target *url.URL) bool {
	host := strings.ToLower(strings.TrimSuffix(target.Hostname(), "."))
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return false
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return true
	}
	if v4 := ip.To4(); v4 != nil && v4[0] == 198 && (v4[1] == 18 || v4[1] == 19) {
		// Benchmark/fake-ip range used by local proxy resolvers.
		return true
	}
	protection := common.SSRFProtection{}
	return protection.IsIPAccessAllowed(ip) && !ip.IsLoopback() && !ip.IsUnspecified() &&
		!ip.IsLinkLocalUnicast() && !ip.IsLinkLocalMulticast() && !ip.IsMulticast() &&
		!(ip.To4() == nil && strings.HasPrefix(ip.String(), "64:ff9b:"))
}
