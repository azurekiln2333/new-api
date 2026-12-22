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
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"golang.org/x/net/http/httpguts"
)

const (
	NodeEgressProtocolVersion      = 1
	NodeEgressInternalPath         = "/api/internal/node-egress-relay"
	nodeEgressProbeTimeout         = 4 * time.Second
	nodeEgressProbeMaxAge          = 60 * time.Second
	nodeEgressProbeRefreshInterval = 10 * time.Second
	nodeEgressProbePageSize        = 64
	nodeEgressProbeMaxPages        = 4
	nodeEgressProbeConcurrency     = 64
)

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
)

type nodeEgressPublication struct {
	runtime         *model.EgressRuntimeSnapshot
	channelRevision int64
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
		after, err := model.GetLatestSyncRevisions()
		if err != nil {
			return ErrNodeEgressUnavailable
		}
		if runtime.Revision == after[model.SyncTopicEgress] && before[model.SyncTopicEgress] == after[model.SyncTopicEgress] && before[model.SyncTopicChannels] == after[model.SyncTopicChannels] {
			runtime.LoadedAt = time.Now().Unix()
			nodeEgressSnapshotPublication.Store(&nodeEgressPublication{runtime: &runtime, channelRevision: after[model.SyncTopicChannels]})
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

func refreshNodeEgressProbes(ctx context.Context) int {
	if ctx.Err() != nil || !nodeEgressProbeRefreshMu.TryLock() {
		return 0
	}
	defer nodeEgressProbeRefreshMu.Unlock()
	publication := nodeEgressSnapshotPublication.Load()
	if publication == nil || !nodeEgressSnapshotIsCurrent(publication.runtime) {
		return 0
	}
	now := common.GetTimestamp()
	endpoints := make(map[string]bool)
	for _, endpoint := range publication.runtime.Endpoints {
		if endpoint.Kind == model.EgressEndpointKindClusterNode && endpoint.Enabled {
			endpoints[endpoint.SourceKey] = true
		}
	}
	targets := make([]nodeEgressProbeTarget, 0, min(len(publication.runtime.Instances), len(endpoints)))
	for _, instance := range publication.runtime.Instances {
		if instance == nil || instance.NodeName == common.GetNodeIdentity().Name || !endpoints[instance.NodeName] || instance.LastSeenAt <= 0 || now < instance.LastSeenAt || now-instance.LastSeenAt > model.SystemInstanceStaleAfterSeconds {
			continue
		}
		if domain := NodeRelayDomain(instance.NodeName); domain != "" && len(NodeRelayDomainSecret()) >= 32 {
			copy := *instance
			targets = append(targets, nodeEgressProbeTarget{
				instance: &copy,
				info:     &SystemInstanceEgressInfo{RelayURL: domain, Ready: true, ProtocolVersion: NodeEgressProtocolVersion},
			})
			continue
		}
		var info SystemInstanceInfo
		if common.UnmarshalJsonStr(instance.Info, &info) != nil || info.Egress == nil || !info.Egress.Ready || info.Egress.RelayURL == "" {
			continue
		}
		copy := *instance
		infoCopy := *info.Egress
		targets = append(targets, nodeEgressProbeTarget{instance: &copy, info: &infoCopy})
	}
	slices.SortFunc(targets, func(a, b nodeEgressProbeTarget) int { return strings.Compare(a.instance.NodeName, b.instance.NodeName) })
	return refreshNodeEgressProbeTargets(ctx, targets, now, nodeEgressProbeRunner)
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
	limit := min(len(targets), pageSize*maxPages)
	start := int(cursor.Add(uint64(limit))-uint64(limit)) % len(targets)
	selected := make([]nodeEgressProbeTarget, 0, limit)
	for index := range limit {
		selected = append(selected, targets[(start+index)%len(targets)])
	}
	workerCount := min(concurrency, len(selected))
	jobs := make(chan nodeEgressProbeTarget, pageSize)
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
	for start := 0; start < len(selected) && !cancelled; start += pageSize {
		end := min(start+pageSize, len(selected))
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

func NodeEgressHTTPHandler(next http.Handler) http.Handler {
	domainHandler := NodeDomainRelayHandler()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == NodeEgressInternalPath {
			domainHandler.ServeHTTP(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func NodeEgressRelayHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != NodeEgressInternalPath {
			http.NotFound(w, r)
			return
		}
		if r.URL.RawPath != "" && r.URL.RawPath != NodeEgressInternalPath {
			http.Error(w, "node egress unavailable", http.StatusServiceUnavailable)
			return
		}
		_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(30 * time.Second))
		defer http.NewResponseController(w).SetReadDeadline(time.Time{})
		HandleNodeEgressRelay(w, r)
	})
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
	Eligible  bool
	LatencyMs *int64
	CheckedAt *int64
	Reason    string
}

var nodeEgressProbes = struct {
	sync.Mutex
	observations map[nodeEgressProbeKey]NodeEgressProbeObservation
}{observations: make(map[nodeEgressProbeKey]NodeEgressProbeObservation)}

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

func NodeEgressProbeState(instance *model.SystemInstance, info *SystemInstanceEgressInfo, now int64) NodeEgressProbeObservation {
	if instance == nil || info == nil {
		return NodeEgressProbeObservation{Reason: "missing_relay_url"}
	}
	nodeEgressProbes.Lock()
	observation, exists := nodeEgressProbes.observations[nodeEgressProbeIdentity(instance, info)]
	nodeEgressProbes.Unlock()
	if !exists || observation.CheckedAt == nil || now < *observation.CheckedAt || now-*observation.CheckedAt > int64(nodeEgressProbeMaxAge/time.Second) {
		return NodeEgressProbeObservation{Reason: "unknown"}
	}
	return observation
}

// ProbeNodeEgress sends no user body/URL and authenticates the expected node,
// origin, generation and challenge. An old address or same-name restart does not
// inherit another instance's successful observation.
func ProbeNodeEgress(ctx context.Context, instance *model.SystemInstance, info *SystemInstanceEgressInfo) NodeEgressProbeObservation {
	result := NodeEgressProbeObservation{Reason: "unknown"}
	if instance == nil {
		result.Reason = "missing_relay_url"
		return result
	}
	domainOrigin := NodeRelayDomain(instance.NodeName)
	domainMode := domainOrigin != ""
	if domainMode {
		info = &SystemInstanceEgressInfo{RelayURL: domainOrigin, Ready: true, ProtocolVersion: NodeEgressProtocolVersion}
	}
	if info == nil || info.RelayURL == "" {
		result.Reason = "missing_relay_url"
		return result
	}
	checkedAt := common.GetTimestamp()
	result.CheckedAt = &checkedAt
	if instance.LastSeenAt <= 0 || checkedAt < instance.LastSeenAt || checkedAt-instance.LastSeenAt > model.SystemInstanceStaleAfterSeconds {
		result.Reason = "stale"
		return result
	}
	origin, err := NodeRelayOrigin(info.RelayURL)
	secretReady := len(nodeEgressSigningKey()) != 0
	if domainMode {
		secret := NodeRelayDomainSecret()
		secretReady = len(secret) >= 32
		clear(secret)
	}
	if err != nil || !info.Ready || instance.StartedAt <= 0 || info.ProtocolVersion != NodeEgressProtocolVersion || !secretReady {
		result.Reason = "unhealthy"
		return result
	}
	publication := nodeEgressSnapshotPublication.Load()
	if publication == nil || publication.runtime == nil || !nodeEgressSnapshotIsCurrent(publication.runtime) {
		result.Reason = "unknown"
		return result
	}
	egressState := NodeSyncStates()[model.SyncTopicEgress]
	if egressState.AppliedAt == 0 || publication.runtime.Revision != egressState.Revision {
		result.Reason = "unknown"
		return result
	}
	targetInstance := nodeEgressInstance(publication.runtime, instance.NodeName, checkedAt)
	if targetInstance == nil || targetInstance.StartedAt != instance.StartedAt ||
		!nodeEgressInstanceApplied(targetInstance, publication.runtime.Revision, publication.channelRevision) {
		result.Reason = "unhealthy"
		return result
	}
	sourceInstance := nodeEgressInstance(publication.runtime, common.GetNodeIdentity().Name, checkedAt)
	if sourceInstance == nil || sourceInstance.StartedAt != common.StartTime ||
		!nodeEgressLocalApplied(publication.runtime.Revision) || !nodeEgressLocalChannelsApplied(publication.channelRevision) {
		result.Reason = "unknown"
		return result
	}
	sourceStartedAt := common.StartTime
	if sourceStartedAt <= 0 {
		result.Reason = "unknown"
		return result
	}
	// A node never relays to itself across the network; verify local readiness
	// and Redis availability instead of triggering a self-hop loop.
	if instance.NodeName == common.GetNodeIdentity().Name {
		if !common.RedisEnabled || common.RDB == nil {
			result.Reason = "unhealthy"
			recordNodeEgressProbe(instance, info, result, checkedAt)
			return result
		}
		pingCtx, cancelPing := context.WithTimeout(ctx, time.Second)
		pingErr := common.RDB.Ping(pingCtx).Err()
		cancelPing()
		if pingErr != nil {
			result.Reason = "unhealthy"
		} else {
			zero := int64(0)
			result.LatencyMs, result.Eligible, result.Reason = &zero, true, ""
		}
		recordNodeEgressProbe(instance, info, result, checkedAt)
		return result
	}
	request := nodeEgressProbeRequest{Version: NodeEgressProtocolVersion, Action: "probe", Source: common.GetNodeIdentity().Name, SourceStartedAt: sourceStartedAt,
		Target: instance.NodeName, StartedAt: instance.StartedAt, Origin: origin, Timestamp: checkedAt, Nonce: rand.Text()}
	request.MAC = request.signatureWithMode(domainMode)
	var client *http.Client
	if domainMode {
		client, err = newNodeDomainClient(instance.NodeName, origin)
	} else {
		client, err = nodeEgressHTTPClientFactory(instance.NodeName, origin)
	}
	if err != nil {
		result.Reason = "unhealthy"
		recordNodeEgressProbe(instance, info, result, checkedAt)
		return result
	}
	defer client.CloseIdleConnections()
	started := time.Now()
	ready, err := probeNodeEgressWithMode(ctx, client, request, domainMode)
	if err == nil {
		latency := time.Since(started).Milliseconds()
		result.LatencyMs, result.Eligible = &latency, ready
		if ready {
			result.Reason = ""
		} else {
			result.Reason = "unhealthy"
		}
	} else {
		result.Reason = "unhealthy"
	}
	recordNodeEgressProbe(instance, info, result, checkedAt)
	return result
}

func recordNodeEgressProbe(instance *model.SystemInstance, info *SystemInstanceEgressInfo, observation NodeEgressProbeObservation, now int64) {
	if instance == nil || info == nil || observation.CheckedAt == nil {
		return
	}
	nodeEgressProbes.Lock()
	defer nodeEgressProbes.Unlock()
	for key, old := range nodeEgressProbes.observations {
		if old.CheckedAt == nil || now < *old.CheckedAt || now-*old.CheckedAt > int64(nodeEgressProbeMaxAge/time.Second) {
			delete(nodeEgressProbes.observations, key)
		}
	}
	nodeEgressProbes.observations[nodeEgressProbeIdentity(instance, info)] = observation
}

func probeNodeEgress(ctx context.Context, client *http.Client, request nodeEgressProbeRequest) (bool, error) {
	return probeNodeEgressWithMode(ctx, client, request, false)
}

func probeNodeEgressWithMode(ctx context.Context, client *http.Client, request nodeEgressProbeRequest, domainMode bool) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, nodeEgressProbeTimeout)
	defer cancel()
	data, err := common.Marshal(request)
	if err != nil {
		return false, ErrNodeEgressUnavailable
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, request.Origin+NodeEgressInternalPath, bytes.NewReader(data))
	if err != nil {
		return false, ErrNodeEgressUnavailable
	}
	req.Header.Set("Content-Type", "application/json")
	response, err := client.Do(req)
	if err != nil {
		return false, ErrNodeEgressUnavailable
	}
	defer response.Body.Close()
	body, err := io.ReadAll(io.LimitReader(response.Body, 4097))
	if err != nil || len(body) > 4096 || response.StatusCode != http.StatusOK {
		return false, ErrNodeEgressUnavailable
	}
	var reply nodeEgressProbeResponse
	if common.Unmarshal(body, &reply) != nil || reply.Version != NodeEgressProtocolVersion || reply.Node != request.Target || reply.StartedAt != request.StartedAt ||
		!hmac.Equal([]byte(reply.MAC), []byte(nodeEgressProbeResponseMACWithMode(domainMode, request, reply.Ready))) {
		return false, ErrNodeEgressUnavailable
	}
	return reply.Ready, nil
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
	snapshot := nodeEgressRuntimeSnapshot()
	source := nodeEgressInstance(snapshot, request.Source, now)
	if !nodeEgressSnapshotIsCurrent(snapshot) || !nodeEgressClusterIdentity(snapshot, request.Source) || !nodeEgressClusterIdentity(snapshot, request.Target) || source == nil || source.StartedAt != request.SourceStartedAt || request.Source == request.Target {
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

type nodeEgressBeforeWriteError struct{}

func (*nodeEgressBeforeWriteError) Error() string {
	return "node egress connect failed before dispatch"
}
func (*nodeEgressBeforeWriteError) Unwrap() error { return ErrNodeEgressUnavailable }

func nodeEgressError() *types.NewAPIError {
	return types.NewErrorWithStatusCode(ErrNodeEgressUnavailable, types.ErrorCode("node_egress_unavailable"), http.StatusServiceUnavailable, types.ErrOptionWithSkipRetry())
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
		if found != nil || instance.StartedAt <= 0 || instance.LastSeenAt <= 0 || now < instance.LastSeenAt || now-instance.LastSeenAt > model.SystemInstanceStaleAfterSeconds {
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
	allowed         map[string]*model.SystemInstance
}

// resolveNodeEgressPolicy reads one immutable publication; it never uses SQL,
// GetSetting (which repairs invalid rows), or request-controlled node identity.
func resolveNodeEgressPolicy(snapshot *model.EgressRuntimeSnapshot, channelID int, settings dto.ChannelSettings, now int64) (*nodeEgressDecision, error) {
	return resolveNodeEgressPolicyWithPurpose(snapshot, channelID, settings, ChannelEgressRelayRequest, now)
}

// resolveNodeEgressPolicyWithPurpose is the single policy resolver. The relay
// entry keeps its exact enabled-channel contract; explicit diagnostics and
// WebSocket dials may carry a saved but disabled channel.
func resolveNodeEgressPolicyWithPurpose(snapshot *model.EgressRuntimeSnapshot, channelID int, settings dto.ChannelSettings, purpose ChannelEgressPurpose, now int64) (*nodeEgressDecision, error) {
	if !nodeEgressSnapshotFresh(snapshot, now) || channelID <= 0 || settings.NormalizeEgressNodePolicy() != nil || settings.EgressNodeMode == "" || settings.EgressNodeMode == dto.EgressNodeModeDirect {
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
	requireEnabled := purpose != ChannelEgressDiagnostic
	var current dto.ChannelSettings
	if channel == nil || (requireEnabled && channel.Status != common.ChannelStatusEnabled) || channel.Setting == nil || common.UnmarshalJsonStr(*channel.Setting, &current) != nil || current.NormalizeEgressNodePolicy() != nil ||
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
	// Heartbeats are not part of the configuration digest. Sorted publications
	// bind endpoint membership, group revisions and the actual channel settings.
	publication := nodeEgressSnapshotPublication.Load()
	channelRevision := int64(0)
	if publication != nil && publication.runtime == snapshot {
		channelRevision = publication.channelRevision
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
	}{snapshot.Revision, channelRevision, channel.Id, channel.Type, channel.BaseURL, channel.Setting, channel.OtherSettings, channel.HeaderOverride, snapshot.Endpoints, snapshot.Groups, snapshot.Members})
	if err != nil {
		return nil, ErrNodeEgressUnavailable
	}
	digest := sha256.Sum256(configuration)
	return &nodeEgressDecision{channel: channel, settings: current, revision: snapshot.Revision, channelRevision: channelRevision, digest: hex.EncodeToString(digest[:]), allowed: allowed}, nil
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

func nodeEgressApplied(instance *model.SystemInstance, revision int64) bool {
	if instance == nil {
		return false
	}
	var info SystemInstanceInfo
	if common.UnmarshalJsonStr(instance.Info, &info) != nil {
		return false
	}
	state, exists := info.Sync[model.SyncTopicEgress]
	return exists && state.AppliedAt > 0 && state.Revision == revision && state.Error == "" && len(state.Errors) == 0
}

// WithNodeEgressTransport composes only the attempt's shallow client copy.
// Legacy/direct requests return the original transport with zero extra I/O.
func WithNodeEgressTransport(ctx context.Context, channelID int, settings dto.ChannelSettings, next http.RoundTripper) (http.RoundTripper, error) {
	return withNodeEgressPurposeTransport(ctx, channelID, settings, ChannelEgressRelayRequest, next)
}

// withNodeEgressPurposeTransport is the one egress entry point: every channel
// outbound request, not only a relay call, resolves its client here.
func withNodeEgressPurposeTransport(ctx context.Context, channelID int, settings dto.ChannelSettings, purpose ChannelEgressPurpose, next http.RoundTripper) (http.RoundTripper, error) {
	if err := settings.NormalizeEgressNodePolicy(); err != nil {
		return nil, nodeEgressReasonError(nodeEgressReasonInvalidPolicy)
	}
	if settings.EgressNodeMode == "" || settings.EgressNodeMode == dto.EgressNodeModeDirect {
		if next != nil {
			return next, nil
		}
		client, err := GetHttpClientWithProxySettings(settings.Proxy, settings)
		if err != nil {
			return nil, nodeEgressReasonError(nodeEgressReasonInvalidPolicy)
		}
		return client.Transport, nil
	}
	if ctx != nil && (ctx.Value(nodeEgressHopKey{}) != nil || common.IsSiteReview(ctx)) {
		return nil, nodeEgressReasonError(nodeEgressReasonRefused)
	}
	snapshot := nodeEgressRuntimeSnapshot()
	if !nodeEgressSnapshotIsCurrent(snapshot) {
		return nil, nodeEgressReasonError(nodeEgressReasonSyncing)
	}
	if _, err := resolveNodeEgressPolicyWithPurpose(snapshot, channelID, settings, policyPurpose(ctx, purpose), common.GetTimestamp()); err != nil {
		return nil, nodeEgressReasonError(nodeEgressReasonOf(err))
	}
	return &nodeEgressTransport{next: next, channelID: channelID, settings: settings, purpose: purpose, channelTest: IsChannelEgressChannelTest(ctx)}, nil
}

// policyPurpose is the purpose the policy resolver enforces. An explicit
// administrator channel test of a saved but disabled channel is the one case
// that relaxes the enabled requirement; the wire purpose stays "relay".
func policyPurpose(ctx context.Context, purpose ChannelEgressPurpose) ChannelEgressPurpose {
	if purpose == ChannelEgressRelayRequest && IsChannelEgressChannelTest(ctx) {
		return ChannelEgressDiagnostic
	}
	return purpose
}

// nodeEgressChannelTestKey marks a context whose channel request is an explicit
// administrator channel test. It is only set by the channel test entry point
// and only widens the enabled-channel check; the wire purpose is unchanged.
type nodeEgressChannelTestKey struct{}

// IsChannelEgressChannelTest reports whether ctx carries the channel test
// marker of a relay attempt.
func IsChannelEgressChannelTest(ctx context.Context) bool {
	return ctx != nil && ctx.Value(nodeEgressChannelTestKey{}) != nil
}

// WithChannelEgressChannelTest marks ctx as an explicit administrator channel
// test. Only the channel test entry point may set it.
func WithChannelEgressChannelTest(ctx context.Context) context.Context {
	return context.WithValue(ctx, nodeEgressChannelTestKey{}, true)
}

func (transport *nodeEgressTransport) resolverPurpose() ChannelEgressPurpose {
	if transport.channelTest || transport.purpose == ChannelEgressDiagnostic {
		return ChannelEgressDiagnostic
	}
	return transport.purpose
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
	if req.Context().Value(nodeEgressHopKey{}) != nil {
		return nil, nodeEgressError()
	}
	now := common.GetTimestamp()
	snapshot := nodeEgressRuntimeSnapshot()
	if !nodeEgressSnapshotIsCurrent(snapshot) {
		return nil, nodeEgressError()
	}
	decision, err := resolveNodeEgressPolicyWithPurpose(snapshot, transport.channelID, transport.settings, transport.resolverPurpose(), now)
	if err != nil {
		return nil, nodeEgressReasonError(nodeEgressReasonOf(err))
	}
	sourceName := common.GetNodeIdentity().Name
	source := nodeEgressInstance(snapshot, sourceName, now)
	if source == nil || source.StartedAt != common.StartTime || !nodeEgressLocalApplied(decision.revision) || !nodeEgressLocalChannelsApplied(decision.channelRevision) {
		return nil, nodeEgressError()
	}
	knownSource := slices.ContainsFunc(snapshot.Endpoints, func(endpoint model.EgressEndpoint) bool {
		return endpoint.Kind == model.EgressEndpointKindClusterNode && endpoint.SourceKey == sourceName
	})
	if !knownSource {
		return nil, nodeEgressError()
	}
	if decision.allowed[sourceName] != nil {
		next := transport.next
		if next == nil {
			client, clientErr := GetHttpClientWithProxySettings(transport.settings.Proxy, transport.settings)
			if clientErr != nil {
				return nil, nodeEgressReasonError(nodeEgressReasonInvalidPolicy)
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
		return nil, nodeEgressError()
	}
	if _, err = nodeEgressSenderDestination(decision, transport.purpose, req.Method, req.URL.String(), req.Host); err != nil {
		return nil, nodeEgressReasonError(nodeEgressReasonRefused)
	}
	type egressCandidate struct {
		instance   *model.SystemInstance
		origin     string
		domainMode bool
	}
	var candidates []egressCandidate
	for name, instance := range decision.allowed {
		if name == sourceName || !nodeEgressInstanceApplied(instance, decision.revision, decision.channelRevision) {
			continue
		}
		if domain := NodeRelayDomain(name); domain != "" && domainSecretReady {
			domainInfo := &SystemInstanceEgressInfo{RelayURL: domain, Ready: true, ProtocolVersion: NodeEgressProtocolVersion}
			if NodeEgressProbeState(instance, domainInfo, now).Eligible {
				candidates = append(candidates, egressCandidate{instance: instance, origin: domain, domainMode: true})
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
		if err == nil && origin == info.Egress.RelayURL && NodeEgressProbeState(instance, info.Egress, now).Eligible {
			candidates = append(candidates, egressCandidate{instance: instance, origin: info.Egress.RelayURL, domainMode: false})
		}
	}
	if len(candidates) == 0 {
		return nil, nodeEgressReasonError(nodeEgressReasonNodeOffline)
	}
	headers, err := nodeEgressBusinessHeaders(req.Header)
	if err != nil || req.Header.Get("Content-Encoding") != "" {
		return nil, nodeEgressError()
	}
	bodyHash := sha256.New()
	var size int64
	if req.Body != nil && req.Body != http.NoBody {
		if req.GetBody == nil {
			return nil, nodeEgressError()
		}
		reader, err := req.GetBody()
		if err != nil {
			return nil, nodeEgressError()
		}
		size, err = io.Copy(bodyHash, io.LimitReader(reader, nodeEgressRequestLimit()+1))
		_ = reader.Close()
		if err != nil || size > nodeEgressRequestLimit() || req.ContentLength > 0 && req.ContentLength != size {
			return nil, nodeEgressError()
		}
	}
	control := nodeEgressRelayRequest{Version: NodeEgressProtocolVersion, Action: "relay", Source: sourceName, SourceStartedAt: source.StartedAt,
		Hop: 1, ChannelID: transport.channelID, Revision: decision.revision, ChannelRevision: decision.channelRevision, PolicyDigest: decision.digest,
		Method: req.Method, URL: req.URL.String(), Host: req.Host, Purpose: string(transport.purpose), Headers: headers, BodySize: size, BodyHash: hex.EncodeToString(bodyHash.Sum(nil))}
	for attempt := range min(2, len(candidates)) {
		index, err := rand.Int(rand.Reader, big.NewInt(int64(len(candidates))))
		if err != nil {
			return nil, nodeEgressError()
		}
		target := candidates[index.Int64()]
		candidates = slices.Delete(candidates, int(index.Int64()), int(index.Int64())+1)
		control.Target, control.StartedAt, control.Origin = target.instance.NodeName, target.instance.StartedAt, target.origin
		control.Timestamp, control.Nonce = common.GetTimestamp(), rand.Text()
		control.MAC = control.signatureWithMode(target.domainMode)
		response, err := sendNodeEgressWithMode(req, control, transport.settings, target.domainMode)
		if err == nil {
			return response, nil
		}
		if IsUpstreamFirstByteTimeout(err) {
			return nil, err
		}
		var beforeWrite *nodeEgressBeforeWriteError
		if attempt != 0 || !errors.As(err, &beforeWrite) || req.Context().Err() != nil || nodeEgressRuntimeSnapshot() != snapshot {
			return nil, nodeEgressError()
		}
	}
	return nil, nodeEgressError()
}

type nodeEgressHeader struct {
	Name   string   `json:"name"`
	Values []string `json:"values"`
}

type nodeEgressRelayRequest struct {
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
	Method          string             `json:"method"`
	URL             string             `json:"url"`
	Host            string             `json:"host"`
	Purpose         string             `json:"purpose,omitempty"`
	Headers         []nodeEgressHeader `json:"headers"`
	BodySize        int64              `json:"body_size"`
	BodyHash        string             `json:"body_hash"`
	MAC             string             `json:"mac"`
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

func sendNodeEgress(original *http.Request, control nodeEgressRelayRequest, settings dto.ChannelSettings) (*http.Response, error) {
	return sendNodeEgressWithMode(original, control, settings, false)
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
		return nil, ErrNodeEgressUnavailable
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

func nodeEgressInternalRequest(r *http.Request) bool {
	return nodeEgressInternalRequestForOrigin(r, "")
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
		http.Error(w, "node egress unavailable", http.StatusServiceUnavailable)
		return
	}
	source := nodeEgressInstance(snapshot, control.Source, now)
	target := nodeEgressInstance(snapshot, control.Target, now)
	if !nodeEgressSnapshotFresh(snapshot, now) || source == nil || target == nil || source.StartedAt != control.SourceStartedAt || target.StartedAt != localStartTime ||
		!nodeEgressInstanceApplied(source, control.Revision, control.ChannelRevision) || !nodeEgressLocalApplied(control.Revision) || !nodeEgressLocalChannelsApplied(control.ChannelRevision) {
		http.Error(w, "node egress unavailable", http.StatusServiceUnavailable)
		return
	}
	// Resolve using the receiver's own channel settings, never A's settings.
	var settings dto.ChannelSettings
	for _, channel := range snapshot.Channels {
		if channel.Id == control.ChannelID && channel.Setting != nil {
			if common.UnmarshalJsonStr(*channel.Setting, &settings) != nil {
				http.Error(w, "node egress unavailable", http.StatusServiceUnavailable)
				return
			}
		}
	}
	decision, err := resolveNodeEgressPolicy(snapshot, control.ChannelID, settings, now)
	if err != nil || decision.revision != control.Revision || decision.channelRevision != control.ChannelRevision || decision.digest != control.PolicyDigest || decision.allowed[control.Target] == nil {
		http.Error(w, "node egress unavailable", http.StatusServiceUnavailable)
		return
	}
	upstreamURL, err := nodeEgressReceiverURL(decision, control.Purpose, control.Method, control.URL, control.Host)
	if err != nil {
		http.Error(w, "node egress unavailable", http.StatusServiceUnavailable)
		return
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
	if purpose == "" || purpose == ChannelEgressRelayRequest {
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

// P1 verifies only provider paths whose URL rules have been reviewed here.
// SDKs, absolute-path overrides, proxy-side DNS and internal upstreams are not
// inferred from the signed URL; unsupported paths fail before either dial.
func nodeEgressUpstreamURL(decision *nodeEgressDecision, method, raw, host string) (*url.URL, error) {
	if decision == nil || !slices.Contains([]string{http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete, http.MethodHead, http.MethodOptions}, method) || decision.settings.Proxy != "" || len(raw) > 8192 || strings.ContainsAny(raw, "\\#") || strings.ContainsFunc(raw, unicode.IsControl) ||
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

func newNodeEgressUpstreamClient(settings dto.ChannelSettings, target *url.URL) *http.Client {
	transport := &http.Transport{Proxy: nil, DisableCompression: true, TLSHandshakeTimeout: 10 * time.Second, ResponseHeaderTimeout: time.Duration(max(0, min(common.RelayResponseHeaderTimeout, maxTimeoutSeconds))) * time.Second,
		TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12, ServerName: target.Hostname()},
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
