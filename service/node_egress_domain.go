package service

import (
	"context"
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"errors"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/gorilla/websocket"
)

const (
	nodeDomainHandshakeTimeout = 10 * time.Second
	nodeDomainInternalSuffix   = ".node.new-api.internal"
)

var (
	// Test-only hooks. Production always leaves these nil so outer TLS
	// verification and DNS/IP SSRF filtering run with strict defaults.
	nodeDomainOuterTLSConfig func(serverName string) *tls.Config
	nodeDomainDialContext    func(ctx context.Context, network, address string) (net.Conn, error)

	nodeDomainMaterialCache struct {
		mu     sync.Mutex
		key    string
		cert   tls.Certificate
		caPool *x509.CertPool
	}

	nodeDomainWSUpgrader = websocket.Upgrader{
		ReadBufferSize:  32 << 10,
		WriteBufferSize: 32 << 10,
		// Outer HTTP carries no ambient credentials (cookies/auth headers are
		// rejected before upgrade). Mutual TLS 1.3 inside the tunnel enforces
		// cluster peer identity.
		CheckOrigin: func(*http.Request) bool { return true },
	}
)

func nodeDomainServerName(nodeName string) string {
	return nodeName + nodeDomainInternalSuffix
}

// nodeDomainTLSMaterial deterministically derives a cluster-scoped Ed25519 CA
// and this node's SPIFFE-authenticated leaf certificate from the shared cluster
// secret so instances behind reverse proxies authenticate via standard TLS 1.3
// mTLS without manual certificate distribution.
func nodeDomainTLSMaterial(nodeName string) (tls.Certificate, *x509.CertPool, error) {
	uriText, err := nodeEgressNodeURI(nodeName)
	if err != nil {
		return tls.Certificate{}, nil, ErrNodeEgressUnavailable
	}
	uri, err := url.Parse(uriText)
	if err != nil {
		return tls.Certificate{}, nil, ErrNodeEgressUnavailable
	}
	secret := NodeRelayDomainSecret()
	if len(secret) < 32 {
		clear(secret)
		return tls.Certificate{}, nil, ErrNodeEgressUnavailable
	}
	defer clear(secret)

	secretHash := sha256.Sum256(secret)
	cacheKey := hex.EncodeToString(secretHash[:]) + "|" + nodeName
	nodeDomainMaterialCache.mu.Lock()
	if nodeDomainMaterialCache.key == cacheKey && nodeDomainMaterialCache.caPool != nil && len(nodeDomainMaterialCache.cert.Certificate) > 0 {
		cert, pool := nodeDomainMaterialCache.cert, nodeDomainMaterialCache.caPool
		nodeDomainMaterialCache.mu.Unlock()
		return cert, pool, nil
	}
	nodeDomainMaterialCache.mu.Unlock()

	derive := func(label string) []byte {
		mac := hmac.New(sha256.New, secret)
		mac.Write([]byte("new-api/node-egress-domain/v1/" + label))
		return mac.Sum(nil)
	}

	caSeed := derive("ca-ed25519-seed")
	caPriv := ed25519.NewKeyFromSeed(caSeed[:ed25519.SeedSize])
	clear(caSeed)
	caSerialBytes := derive("ca-serial")[:16]
	caSerialBytes[0] &= 0x7f
	caSerial := new(big.Int).SetBytes(caSerialBytes)
	if caSerial.Sign() == 0 {
		caSerial.SetInt64(1)
	}
	notBefore := time.Unix(1704067200, 0).UTC() // 2024-01-01T00:00:00Z
	notAfter := time.Unix(4102444800, 0).UTC()  // 2100-01-01T00:00:00Z

	caTemplate := &x509.Certificate{
		SerialNumber:          caSerial,
		Subject:               pkix.Name{CommonName: "new-api-node-egress-domain-ca"},
		NotBefore:             notBefore,
		NotAfter:              notAfter,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
		MaxPathLenZero:        true,
	}
	caDER, err := x509.CreateCertificate(deterministicZeroReader(derive("ca-rand")), caTemplate, caTemplate, caPriv.Public(), caPriv)
	if err != nil {
		return tls.Certificate{}, nil, ErrNodeEgressUnavailable
	}
	caCert, err := x509.ParseCertificate(caDER)
	if err != nil {
		return tls.Certificate{}, nil, ErrNodeEgressUnavailable
	}
	caPool := x509.NewCertPool()
	caPool.AddCert(caCert)

	leafSeed := derive("leaf-ed25519-seed/" + nodeName)
	leafPriv := ed25519.NewKeyFromSeed(leafSeed[:ed25519.SeedSize])
	clear(leafSeed)
	leafSerialBytes := derive("leaf-serial/" + nodeName)[:16]
	leafSerialBytes[0] &= 0x7f
	leafSerial := new(big.Int).SetBytes(leafSerialBytes)
	if leafSerial.Sign() == 0 {
		leafSerial.SetInt64(2)
	}
	leafTemplate := &x509.Certificate{
		SerialNumber: leafSerial,
		Subject:      pkix.Name{CommonName: nodeName},
		DNSNames:     []string{nodeDomainServerName(nodeName)},
		URIs:         []*url.URL{uri},
		NotBefore:    notBefore,
		NotAfter:     notAfter,
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth, x509.ExtKeyUsageServerAuth},
	}
	leafDER, err := x509.CreateCertificate(deterministicZeroReader(derive("leaf-rand/"+nodeName)), leafTemplate, caCert, leafPriv.Public(), caPriv)
	if err != nil {
		return tls.Certificate{}, nil, ErrNodeEgressUnavailable
	}
	leafCert, err := x509.ParseCertificate(leafDER)
	if err != nil {
		return tls.Certificate{}, nil, ErrNodeEgressUnavailable
	}
	cert := tls.Certificate{
		Certificate: [][]byte{leafDER},
		PrivateKey:  leafPriv,
		Leaf:        leafCert,
	}

	nodeDomainMaterialCache.mu.Lock()
	nodeDomainMaterialCache.key = cacheKey
	nodeDomainMaterialCache.cert = cert
	nodeDomainMaterialCache.caPool = caPool
	nodeDomainMaterialCache.mu.Unlock()
	return cert, caPool, nil
}

// deterministicZeroReader supplies deterministic bytes for Ed25519 x509 signing
// (Ed25519 itself does not require randomness; x509.CreateCertificate accepts
// an io.Reader parameter).
type deterministicReader struct {
	seed []byte
	pos  int
}

func deterministicZeroReader(seed []byte) io.Reader {
	return &deterministicReader{seed: seed}
}

func (r *deterministicReader) Read(p []byte) (int, error) {
	if len(r.seed) == 0 {
		return 0, io.ErrUnexpectedEOF
	}
	for i := range p {
		p[i] = r.seed[r.pos%len(r.seed)]
		r.pos++
	}
	return len(p), nil
}

func nodeDomainServerTLSConfig(localNodeName string) (*tls.Config, error) {
	cert, caPool, err := nodeDomainTLSMaterial(localNodeName)
	if err != nil {
		return nil, err
	}
	return &tls.Config{
		MinVersion:   tls.VersionTLS13,
		Certificates: []tls.Certificate{cert},
		ClientAuth:   tls.RequireAndVerifyClientCert,
		ClientCAs:    caPool,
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

func nodeDomainClientTLSConfig(localNodeName, targetNodeName string) (*tls.Config, error) {
	if _, err := nodeEgressNodeURI(targetNodeName); err != nil {
		return nil, ErrNodeEgressUnavailable
	}
	cert, caPool, err := nodeDomainTLSMaterial(localNodeName)
	if err != nil {
		return nil, err
	}
	return &tls.Config{
		MinVersion:   tls.VersionTLS13,
		Certificates: []tls.Certificate{cert},
		RootCAs:      caPool,
		ServerName:   nodeDomainServerName(targetNodeName),
		VerifyConnection: func(state tls.ConnectionState) error {
			if len(state.PeerCertificates) == 0 || len(state.VerifiedChains) == 0 || !nodeEgressCertificateMatchesNode(state.PeerCertificates[0], targetNodeName) {
				return ErrNodeEgressUnavailable
			}
			return nil
		},
	}, nil
}

// wsNetConn adapts a binary WebSocket stream into a full-duplex net.Conn for
// the inner TLS 1.3 handshake and the HTTP/1.1 exchange or WebSocket bridge it
// carries. Received bytes pass through a pipe because a read deadline on the
// WebSocket itself is permanent: net/http interrupts its pending read with an
// expired deadline when a handler hijacks the connection, and reads must work
// again afterwards.
type wsNetConn struct {
	ws         *websocket.Conn
	received   net.Conn
	receiveErr error
	writeMu    sync.Mutex
	closeOnce  sync.Once
	closeErr   error
}

func newWSNetConn(ws *websocket.Conn) *wsNetConn {
	received, feed := net.Pipe()
	c := &wsNetConn{ws: ws, received: received}
	go func() {
		// Closing feed publishes receiveErr to the reader.
		defer feed.Close()
		buffer := make([]byte, 16<<10)
		for {
			messageType, reader, err := ws.NextReader()
			if err == nil && messageType != websocket.BinaryMessage {
				err = ErrNodeEgressUnavailable
			}
			if err == nil {
				_, err = io.CopyBuffer(feed, reader, buffer)
			}
			if err != nil {
				if !websocket.IsCloseError(err, websocket.CloseNormalClosure, websocket.CloseGoingAway) {
					c.receiveErr = err
				}
				return
			}
		}
	}()
	return c
}

func (c *wsNetConn) Read(p []byte) (int, error) {
	n, err := c.received.Read(p)
	if errors.Is(err, io.EOF) && c.receiveErr != nil {
		err = c.receiveErr
	}
	return n, err
}

func (c *wsNetConn) Write(p []byte) (int, error) {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if len(p) == 0 {
		return 0, nil
	}
	if err := c.ws.WriteMessage(websocket.BinaryMessage, p); err != nil {
		return 0, err
	}
	return len(p), nil
}

func (c *wsNetConn) Close() error {
	c.closeOnce.Do(func() {
		c.writeMu.Lock()
		_ = c.ws.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""), time.Now().Add(time.Second))
		c.writeMu.Unlock()
		c.closeErr = c.ws.Close()
		_ = c.received.Close()
	})
	return c.closeErr
}

func (c *wsNetConn) LocalAddr() net.Addr                { return c.ws.LocalAddr() }
func (c *wsNetConn) RemoteAddr() net.Addr               { return c.ws.RemoteAddr() }
func (c *wsNetConn) SetReadDeadline(t time.Time) error  { return c.received.SetReadDeadline(t) }
func (c *wsNetConn) SetWriteDeadline(t time.Time) error { return c.ws.SetWriteDeadline(t) }
func (c *wsNetConn) SetDeadline(t time.Time) error {
	if err := c.SetReadDeadline(t); err != nil {
		return err
	}
	return c.ws.SetWriteDeadline(t)
}

// singleConnListener yields one verified inner TLS connection to net/http and
// then signals EOF so the per-tunnel http.Server exits cleanly after handling
// that one connection.
type singleConnListener struct {
	conn net.Conn
	addr net.Addr
	once sync.Once
	done chan struct{}
}

func newSingleConnListener(conn net.Conn) *singleConnListener {
	return &singleConnListener{conn: conn, addr: conn.LocalAddr(), done: make(chan struct{})}
}

func (l *singleConnListener) Accept() (net.Conn, error) {
	var accepted net.Conn
	l.once.Do(func() { accepted = l.conn })
	if accepted != nil {
		return accepted, nil
	}
	<-l.done
	return nil, net.ErrClosed
}

func (l *singleConnListener) Close() error {
	select {
	case <-l.done:
	default:
		close(l.done)
	}
	return nil
}

func (l *singleConnListener) Addr() net.Addr { return l.addr }

// NodeDomainRelayHandler serves /api/internal/node-egress-relay on the main New
// API HTTP port for instances that have a bound HTTPS domain in the trusted
// egress snapshot. Forwarded headers, cookies and public auth headers are never
// trusted; every caller must complete an inner TLS 1.3 mutual-TLS handshake
// authenticated by the cluster CA.
func NodeDomainRelayHandler() http.Handler {
	return nodeDomainRelayHandlerForIdentity("", 0)
}

func nodeDomainRelayHandlerForIdentity(overrideNode string, overrideStart int64) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != NodeEgressInternalPath && r.URL.Path != NodeEgressArtifactInternalPath && r.URL.Path != NodeEgressWSInternalPath {
			http.NotFound(w, r)
			return
		}
		localNodeName := overrideNode
		if localNodeName == "" {
			localNodeName = common.GetNodeIdentity().Name
		}
		localStartTime := overrideStart
		if localStartTime <= 0 {
			localStartTime = common.StartTime
		}
		localOrigin := NodeRelayDomain(localNodeName)
		if localOrigin == "" || !common.RedisEnabled || common.RDB == nil {
			http.NotFound(w, r)
			return
		}
		if r.Method != http.MethodGet || r.URL.RawQuery != "" || r.URL.ForceQuery ||
			r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") != "" || r.Header.Get("X-Security-Proof") != "" ||
			!websocket.IsWebSocketUpgrade(r) {
			http.Error(w, "node egress unavailable", http.StatusServiceUnavailable)
			return
		}
		tlsConfig, err := nodeDomainServerTLSConfig(localNodeName)
		if err != nil {
			http.Error(w, "node egress unavailable", http.StatusServiceUnavailable)
			return
		}
		ws, err := nodeDomainWSUpgrader.Upgrade(w, r, http.Header{"Cache-Control": []string{"no-store"}})
		if err != nil {
			return
		}
		wsConn := newWSNetConn(ws)
		inner := tls.Server(wsConn, tlsConfig)
		_ = inner.SetDeadline(time.Now().Add(nodeDomainHandshakeTimeout))
		if err := inner.HandshakeContext(r.Context()); err != nil {
			_ = inner.Close()
			_ = wsConn.Close()
			return
		}
		_ = inner.SetDeadline(time.Time{})
		listener := newSingleConnListener(inner)
		var handled sync.Once
		var closeListener sync.Once
		server := &http.Server{
			ReadHeaderTimeout: 10 * time.Second,
			IdleTimeout:       15 * time.Second,
			MaxHeaderBytes:    32 << 10,
			ConnState: func(_ net.Conn, state http.ConnState) {
				if state == http.StateClosed {
					_ = listener.Close()
				}
			},
			Handler: http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
				rw.Header().Set("Connection", "close")
				isFirst := false
				handled.Do(func() { isFirst = true })
				if !isFirst {
					http.Error(rw, "node egress unavailable", http.StatusServiceUnavailable)
					return
				}
				if !nodeEgressInternalRoute(rw, req, localOrigin, true, localNodeName, localStartTime) {
					http.NotFound(rw, req)
				}
				if req.URL.Path == NodeEgressWSInternalPath {
					closeListener.Do(func() { _ = listener.Close() })
				}
			}),
		}
		stopCtxWatch := make(chan struct{})
		ctx := r.Context()
		go func() {
			select {
			case <-ctx.Done():
				_ = listener.Close()
				_ = inner.Close()
				_ = wsConn.Close()
			case <-stopCtxWatch:
			}
		}()
		defer func() {
			close(stopCtxWatch)
			_ = listener.Close()
			_ = server.Close()
			_ = inner.Close()
			_ = wsConn.Close()
		}()
		_ = server.Serve(listener)
	})
}

func nodeDomainDialOuter(ctx context.Context, network, address string) (net.Conn, error) {
	if nodeDomainDialContext != nil {
		return nodeDomainDialContext(ctx, network, address)
	}
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, &nodeEgressBeforeWriteError{}
	}
	addresses, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil || len(addresses) == 0 {
		return nil, &nodeEgressBeforeWriteError{}
	}
	var dialIP net.IP
	for _, entry := range addresses {
		ip := entry.IP
		if ip == nil || !ip.IsGlobalUnicast() || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified() || ip.IsMulticast() ||
			ip.String() == "fd00:ec2::254" || strings.HasPrefix(ip.String(), "64:ff9b:") {
			return nil, &nodeEgressBeforeWriteError{}
		}
		if dialIP == nil {
			dialIP = ip
		}
	}
	if dialIP == nil {
		return nil, &nodeEgressBeforeWriteError{}
	}
	conn, err := (&net.Dialer{Timeout: nodeEgressProbeTimeout}).DialContext(ctx, network, net.JoinHostPort(dialIP.String(), port))
	if err != nil {
		return nil, &nodeEgressBeforeWriteError{}
	}
	return conn, nil
}

// newNodeDomainClient builds a single-use HTTP client that tunnels an inner
// mutual-TLS 1.3 connection inside an outer verified HTTPS WebSocket to the
// target instance's bound domain on its existing New API port.
func newNodeDomainClient(targetNode, origin string) (*http.Client, error) {
	normalizedOrigin, err := NodeRelayOrigin(origin)
	if err != nil || normalizedOrigin != origin {
		return nil, ErrNodeEgressUnavailable
	}
	parsed, err := url.Parse(normalizedOrigin)
	if err != nil || parsed.Scheme != "https" || parsed.Hostname() == "" {
		return nil, ErrNodeEgressUnavailable
	}
	localNodeName := common.GetNodeIdentity().Name
	innerTLS, err := nodeDomainClientTLSConfig(localNodeName, targetNode)
	if err != nil {
		return nil, err
	}
	outerTLS := &tls.Config{MinVersion: tls.VersionTLS12, ServerName: parsed.Hostname()}
	if nodeDomainOuterTLSConfig != nil {
		outerTLS = nodeDomainOuterTLSConfig(parsed.Hostname())
	}
	wsURL := "wss://" + parsed.Host + NodeEgressInternalPath

	transport := &http.Transport{
		Proxy:              nil,
		DisableKeepAlives:  true,
		DisableCompression: true,
		// The public domain path is slower than an internal hop. Forwarding
		// replaces this timeout, so it only bounds a probe and its dial.
		ResponseHeaderTimeout: nodeEgressDomainProbeTimeout,
		DialTLSContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			dialer := websocket.Dialer{
				Proxy:            nil,
				NetDialContext:   nodeDomainDialOuter,
				TLSClientConfig:  outerTLS,
				HandshakeTimeout: nodeDomainHandshakeTimeout,
				ReadBufferSize:   32 << 10,
				WriteBufferSize:  32 << 10,
			}
			ws, resp, err := dialer.DialContext(ctx, wsURL, http.Header{})
			if resp != nil && resp.Body != nil {
				_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1024))
				_ = resp.Body.Close()
			}
			if err != nil {
				return nil, &nodeEgressBeforeWriteError{}
			}
			wsConn := newWSNetConn(ws)
			inner := tls.Client(wsConn, innerTLS.Clone())
			handshakeCtx, cancel := context.WithTimeout(ctx, nodeDomainHandshakeTimeout)
			defer cancel()
			if err := inner.HandshakeContext(handshakeCtx); err != nil {
				_ = inner.Close()
				_ = wsConn.Close()
				return nil, &nodeEgressBeforeWriteError{}
			}
			return inner, nil
		},
	}
	applyHTTP1Force(transport)
	transport.DisableKeepAlives = true
	return &http.Client{
		Transport:     transport,
		Timeout:       nodeEgressDomainProbeTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}, nil
}

// nodeEgressMACForPurposeWithSecret computes the same length-prefixed HMAC as
// nodeEgressMACForPurpose using an explicit secret byte slice.
func nodeEgressMACForPurposeWithSecret(secret []byte, purpose string, fields ...string) string {
	if len(secret) < 32 {
		return ""
	}
	derive := hmac.New(sha256.New, secret)
	derive.Write([]byte("new-api/node-egress/v1/" + purpose))
	mac := hmac.New(sha256.New, derive.Sum(nil))
	for _, field := range fields {
		mac.Write([]byte(strconv.Itoa(len(field))))
		mac.Write([]byte{':'})
		mac.Write([]byte(field))
	}
	return hex.EncodeToString(mac.Sum(nil))
}

func nodeEgressMACWithMode(domainMode bool, purpose string, fields ...string) string {
	if !domainMode {
		return nodeEgressMACForPurpose(purpose, fields...)
	}
	secret := NodeRelayDomainSecret()
	if len(secret) < 32 {
		clear(secret)
		return ""
	}
	defer clear(secret)
	return nodeEgressMACForPurposeWithSecret(secret, purpose, fields...)
}

func (request nodeEgressProbeRequest) signatureWithMode(domainMode bool) string {
	return nodeEgressMACWithMode(domainMode, "probe-request", "probe", "1", http.MethodPost, NodeEgressInternalPath, request.Source, strconv.FormatInt(request.SourceStartedAt, 10), request.Target,
		strconv.FormatInt(request.StartedAt, 10), request.Origin, strconv.FormatInt(request.Timestamp, 10), request.Nonce)
}

func nodeEgressProbeResponseMACWithMode(domainMode bool, request nodeEgressProbeRequest, ready bool) string {
	return nodeEgressMACWithMode(domainMode, "probe-response", "probe-response", request.signatureWithMode(domainMode), strconv.FormatBool(ready))
}

func (request nodeEgressRelayRequest) signatureWithMode(domainMode bool) string {
	request.MAC = ""
	encoded, err := common.Marshal(request)
	if err != nil {
		return ""
	}
	return nodeEgressMACWithMode(domainMode, "relay-request", "relay", "1", http.MethodPost, NodeEgressInternalPath, string(encoded))
}

func (response nodeEgressRelayResponse) signatureWithMode(domainMode bool, request nodeEgressRelayRequest) string {
	response.MAC = ""
	encoded, err := common.Marshal(response)
	if err != nil {
		return ""
	}
	return nodeEgressMACWithMode(domainMode, "relay-response", "relay-response", request.MAC, string(encoded))
}
