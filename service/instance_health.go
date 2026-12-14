package service

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
)

var instanceBootID = rand.Text()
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

func discoverInstanceAddress(ctx context.Context, settings model.InstanceDNSSettings, client *http.Client) instanceAddress {
	if !settings.Enabled {
		return instanceAddress{}
	}
	if override := strings.TrimSpace(os.Getenv("INSTANCE_PUBLIC_IP")); override != "" {
		if !publicIPv4(override) {
			return instanceAddress{Source: "invalid_override"}
		}
		return instanceAddress{IP: override, Source: "env"}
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
