package service

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
)

var instanceBootID = channelPoolPolicies.bootID
var instanceRotationEnabled atomic.Bool

// The challenge has a fixed width and boot IDs are generated once per process.
// The response identifies this particular instance, never a console session.
func instanceHealthMAC(secret string, challenge []byte, bootID, nodeName string) []byte {
	derive := hmac.New(sha256.New, []byte(secret))
	derive.Write([]byte("new-api/instance-health/v1"))
	mac := hmac.New(sha256.New, derive.Sum(nil))
	mac.Write(challenge)
	mac.Write([]byte(bootID))
	mac.Write([]byte{0})
	mac.Write([]byte(nodeName))
	return mac.Sum(nil)
}

func InstanceHealthResponse(challenge []byte) (string, bool) {
	identity := common.GetNodeIdentity()
	if len(challenge) != sha256.Size || !instanceRotationEnabled.Load() || strings.TrimSpace(os.Getenv("SESSION_SECRET")) == "" || identity.Name == "" {
		return "", false
	}
	return hex.EncodeToString(instanceHealthMAC(common.SessionSecret, challenge, instanceBootID, identity.Name)), true
}

type instanceAddress struct {
	IP     string `json:"public_ip,omitempty"`
	Source string `json:"ip_source,omitempty"`
}

var reportedAddress atomic.Pointer[instanceAddress]

func publicIPv4(text string) bool {
	ip := net.ParseIP(text)
	return ip.To4() != nil && ip.String() == text && ip.IsGlobalUnicast() && (&common.SSRFProtection{}).IsIPAccessAllowed(ip)
}

func configuredInstanceAddress() instanceAddress {
	override := strings.TrimSpace(os.Getenv("INSTANCE_PUBLIC_IP"))
	if override == "" {
		return instanceAddress{}
	}
	if !publicIPv4(override) {
		return instanceAddress{Source: "invalid_override"}
	}
	return instanceAddress{IP: override, Source: "env"}
}

func discoverInstanceAddress(ctx context.Context, settings model.InstanceDNSSettings, client *http.Client) instanceAddress {
	if address := configuredInstanceAddress(); address.Source != "" || !settings.Enabled {
		return address
	}
	failure := instanceAddress{Source: "unavailable"}
	endpoint, err := url.Parse(settings.TraceURL)
	if err != nil || endpoint.Scheme != "https" || endpoint.Hostname() == "" || endpoint.User != nil || endpoint.Fragment != "" {
		return failure
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint.String(), nil)
	if err != nil {
		return failure
	}
	response, err := client.Do(req)
	if err != nil {
		return failure
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return failure
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, 4097))
	if err != nil || len(data) > 4096 {
		return failure
	}
	for line := range strings.SplitSeq(string(data), "\n") {
		if ip, ok := strings.CutPrefix(strings.TrimSpace(line), "ip="); ok && publicIPv4(ip) {
			return instanceAddress{IP: ip, Source: "trace"}
		}
	}
	return failure
}

// Keep discovery outside the authentication heartbeat and pin the validated
// address at dial time so a later DNS lookup cannot change the destination.
func watchInstanceAddress() {
	transport := &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(address)
		if err != nil {
			return nil, err
		}
		ips, err := net.DefaultResolver.LookupIP(ctx, "ip4", host)
		if err != nil {
			return nil, err
		}
		for _, ip := range ips {
			if publicIPv4(ip.String()) {
				return (&net.Dialer{}).DialContext(ctx, "tcp4", net.JoinHostPort(ip.String(), port))
			}
		}
		return nil, net.InvalidAddrError("no public IPv4 address")
	}}
	client := &http.Client{Transport: transport, Timeout: 4 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	ticker := time.NewTicker(systemInstanceReportInterval)
	defer ticker.Stop()
	var revision string
	var next time.Time
	for ; ; <-ticker.C {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		settings, err := model.ReadInstanceDNS(ctx)
		if err != nil || !settings.Enabled {
			instanceRotationEnabled.Store(false)
			reportedAddress.Store(nil)
			revision = ""
			next = time.Time{}
		} else if settings.Revision != revision || time.Now().After(next) {
			address := discoverInstanceAddress(ctx, settings, client)
			current, err := model.ReadInstanceDNS(ctx)
			if err == nil && current.Enabled && current.Revision == settings.Revision {
				revision = current.Revision
				next = time.Now().Add(10 * time.Minute)
				if address.IP == "" {
					next = time.Time{}
				}
				reportedAddress.Store(&address)
				instanceRotationEnabled.Store(true)
			} else {
				instanceRotationEnabled.Store(false)
				reportedAddress.Store(nil)
				next = time.Time{}
			}
		}
		cancel()
	}
}

// Trust anchors published at https://developers.cloudflare.com/ssl/origin-configuration/origin-ca/.
// Keep these roots private to the origin probe, never the global HTTP client.
var originCARoots = sync.OnceValue(func() *x509.CertPool {
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM([]byte(`
-----BEGIN CERTIFICATE-----
MIICiTCCAi6gAwIBAgIUXZP3MWb8MKwBE1Qbawsp1sfA/Y4wCgYIKoZIzj0EAwIw
gY8xCzAJBgNVBAYTAlVTMRMwEQYDVQQIEwpDYWxpZm9ybmlhMRYwFAYDVQQHEw1T
YW4gRnJhbmNpc2NvMRkwFwYDVQQKExBDbG91ZEZsYXJlLCBJbmMuMTgwNgYDVQQL
Ey9DbG91ZEZsYXJlIE9yaWdpbiBTU0wgRUNDIENlcnRpZmljYXRlIEF1dGhvcml0
eTAeFw0xOTA4MjMyMTA4MDBaFw0yOTA4MTUxNzAwMDBaMIGPMQswCQYDVQQGEwJV
UzETMBEGA1UECBMKQ2FsaWZvcm5pYTEWMBQGA1UEBxMNU2FuIEZyYW5jaXNjbzEZ
MBcGA1UEChMQQ2xvdWRGbGFyZSwgSW5jLjE4MDYGA1UECxMvQ2xvdWRGbGFyZSBP
cmlnaW4gU1NMIEVDQyBDZXJ0aWZpY2F0ZSBBdXRob3JpdHkwWTATBgcqhkjOPQIB
BggqhkjOPQMBBwNCAASR+sGALuaGshnUbcxKry+0LEXZ4NY6JUAtSeA6g87K3jaA
xpIg9G50PokpfWkhbarLfpcZu0UAoYy2su0EhN7wo2YwZDAOBgNVHQ8BAf8EBAMC
AQYwEgYDVR0TAQH/BAgwBgEB/wIBAjAdBgNVHQ4EFgQUhTBdOypw1O3VkmcH/es5
tBoOOKcwHwYDVR0jBBgwFoAUhTBdOypw1O3VkmcH/es5tBoOOKcwCgYIKoZIzj0E
AwIDSQAwRgIhAKilfntP2ILGZjwajktkBtXE1pB4Y/fjAfLkIRUzrI15AiEA5UCL
XYZZ9m2c3fKwIenMMojL1eqydsgqj/wK4p5kagQ=
-----END CERTIFICATE-----
-----BEGIN CERTIFICATE-----
MIIEADCCAuigAwIBAgIID+rOSdTGfGcwDQYJKoZIhvcNAQELBQAwgYsxCzAJBgNV
BAYTAlVTMRkwFwYDVQQKExBDbG91ZEZsYXJlLCBJbmMuMTQwMgYDVQQLEytDbG91
ZEZsYXJlIE9yaWdpbiBTU0wgQ2VydGlmaWNhdGUgQXV0aG9yaXR5MRYwFAYDVQQH
Ew1TYW4gRnJhbmNpc2NvMRMwEQYDVQQIEwpDYWxpZm9ybmlhMB4XDTE5MDgyMzIx
MDgwMFoXDTI5MDgxNTE3MDAwMFowgYsxCzAJBgNVBAYTAlVTMRkwFwYDVQQKExBD
bG91ZEZsYXJlLCBJbmMuMTQwMgYDVQQLEytDbG91ZEZsYXJlIE9yaWdpbiBTU0wg
Q2VydGlmaWNhdGUgQXV0aG9yaXR5MRYwFAYDVQQHEw1TYW4gRnJhbmNpc2NvMRMw
EQYDVQQIEwpDYWxpZm9ybmlhMIIBIjANBgkqhkiG9w0BAQEFAAOCAQ8AMIIBCgKC
AQEAwEiVZ/UoQpHmFsHvk5isBxRehukP8DG9JhFev3WZtG76WoTthvLJFRKFCHXm
V6Z5/66Z4S09mgsUuFwvJzMnE6Ej6yIsYNCb9r9QORa8BdhrkNn6kdTly3mdnykb
OomnwbUfLlExVgNdlP0XoRoeMwbQ4598foiHblO2B/LKuNfJzAMfS7oZe34b+vLB
yrP/1bgCSLdc1AxQc1AC0EsQQhgcyTJNgnG4va1c7ogPlwKyhbDyZ4e59N5lbYPJ
SmXI/cAe3jXj1FBLJZkwnoDKe0v13xeF+nF32smSH0qB7aJX2tBMW4TWtFPmzs5I
lwrFSySWAdwYdgxw180yKU0dvwIDAQABo2YwZDAOBgNVHQ8BAf8EBAMCAQYwEgYD
VR0TAQH/BAgwBgEB/wIBAjAdBgNVHQ4EFgQUJOhTV118NECHqeuU27rhFnj8KaQw
HwYDVR0jBBgwFoAUJOhTV118NECHqeuU27rhFnj8KaQwDQYJKoZIhvcNAQELBQAD
ggEBAHwOf9Ur1l0Ar5vFE6PNrZWrDfQIMyEfdgSKofCdTckbqXNTiXdgbHs+TWoQ
wAB0pfJDAHJDXOTCWRyTeXOseeOi5Btj5CnEuw3P0oXqdqevM1/+uWp0CM35zgZ8
VD4aITxity0djzE6Qnx3Syzz+ZkoBgTnNum7d9A66/V636x4vTeqbZFBr9erJzgz
hhurjcoacvRNhnjtDRM0dPeiCJ50CP3wEYuvUzDHUaowOsnLCjQIkWbR7Ni6KEIk
MOz2U0OBSif3FTkhCgZWQKOOLo1P42jHC3ssUZAtVNXrCk3fw9/E15k8NPkBazZ6
0iykLhH1trywrKRMVw67F44IE8Y=
-----END CERTIFICATE-----
`))
	return pool
})

func probeInstance(ctx context.Context, settings model.InstanceDNSSettings, node, boot, ip string) string {
	if !publicIPv4(ip) || node == "" || boot == "" || strings.TrimSpace(os.Getenv("SESSION_SECRET")) == "" {
		return "unconfigured"
	}
	scheme := "https"
	tlsConfig := &tls.Config{ServerName: settings.RecordName, MinVersion: tls.VersionTLS12}
	switch settings.ProbeMode {
	case "origin_ca":
		tlsConfig.RootCAs = originCARoots()
	case "public":
	case "direct":
		scheme = "http"
	default:
		return "unconfigured"
	}
	transport := &http.Transport{TLSClientConfig: tlsConfig, DisableKeepAlives: true}
	client := http.Client{Transport: transport, Timeout: 4 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	endpoint := scheme + "://" + net.JoinHostPort(ip, strconv.Itoa(settings.Port)) + "/api/instance-health"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return "unconfigured"
	}
	req.Host = settings.RecordName
	challenge := make([]byte, sha256.Size)
	rand.Read(challenge)
	req.Header.Set("X-Instance-Challenge", hex.EncodeToString(challenge))
	req.Header.Set("Cache-Control", "no-store")
	response, err := client.Do(req)
	if err != nil {
		var invalid *tls.CertificateVerificationError
		if errors.As(err, &invalid) {
			return "tls_failed"
		}
		return "unreachable"
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusTooManyRequests {
		return "unknown"
	}
	if response.StatusCode != http.StatusOK {
		return "unhealthy"
	}
	var answer struct {
		Ready bool   `json:"ready"`
		Proof string `json:"proof"`
	}
	payload, err := io.ReadAll(io.LimitReader(response.Body, 1025))
	if err != nil || len(payload) > 1024 || common.Unmarshal(payload, &answer) != nil || !answer.Ready {
		return "unhealthy"
	}
	mac, err := hex.DecodeString(answer.Proof)
	if err != nil || !hmac.Equal(mac, instanceHealthMAC(common.SessionSecret, challenge, boot, node)) {
		return "identity_failed"
	}
	return "healthy"
}
