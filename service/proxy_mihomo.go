package service

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gopkg.in/yaml.v3"
)

var ErrMihomoSync = errors.New("mihomo synchronization failed")

// ErrChainUnavailable is returned when a landing node's front cannot be
// resolved or brought up; the landing node must not be applied without it.
var ErrChainUnavailable = model.ErrChainUnavailable

type MihomoSyncResult struct {
	Enabled bool `json:"enabled"`
	Applied int  `json:"applied"`
}

type MihomoClient struct {
	// These seams are set only by server code and tests, never request JSON.
	Client        *http.Client
	CheckListener func(context.Context, *model.Proxy) error
}

type mihomoListenerUser struct {
	Username string `yaml:"username"`
	Password string `yaml:"password"`
}

type mihomoListener struct {
	Name   string               `yaml:"name"`
	Type   string               `yaml:"type"`
	Listen string               `yaml:"listen"`
	Port   int                  `yaml:"port"`
	Proxy  string               `yaml:"proxy"`
	Users  []mihomoListenerUser `yaml:"users"`
	UDP    bool                 `yaml:"udp"`
}

// Sync sends only server-generated configuration. Imports cannot install rules,
// providers, local files, a controller, scripts or unauthenticated listeners.
// Database ownership is acquired and released in short transactions around I/O.
func (client MihomoClient) Sync(ctx context.Context) (*MihomoSyncResult, error) {
	snapshot, err := model.BeginProxyMihomoSync(ctx)
	if err != nil {
		return nil, err
	}
	if !snapshot.Settings.Enabled() {
		return &MihomoSyncResult{}, nil
	}
	failureClass := "configuration"
	defer func() {
		// A cancelled request may still release only its exact owned operation.
		// Failure here leaves listeners unavailable and the durable fence held.
		if snapshot.Lease != "" {
			finishContext, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
			_ = model.FinishProxyMihomoSync(finishContext, snapshot, failureClass)
		}
	}()
	config := struct {
		AllowLAN        bool             `yaml:"allow-lan"`
		LogLevel        string           `yaml:"log-level"`
		Mode            string           `yaml:"mode"`
		FindProcessMode string           `yaml:"find-process-mode"`
		Proxies         []map[string]any `yaml:"proxies"`
		ProxyGroups     []map[string]any `yaml:"proxy-groups,omitempty"`
		Listeners       []mihomoListener `yaml:"listeners"`
		Rules           []string         `yaml:"rules"`
	}{AllowLAN: true, LogLevel: "error", Mode: "rule", FindProcessMode: "off", Proxies: make([]map[string]any, 0, len(snapshot.Nodes)), Listeners: make([]mihomoListener, 0, len(snapshot.Nodes)), Rules: []string{"MATCH,REJECT"}}
	fronts, waitingFor, chainErr := clashChainFronts(ctx, snapshot)
	_ = fronts
	if chainErr != nil {
		return nil, ErrMihomoSync
	}
	if len(waitingFor) > 0 {
		return nil, ErrChainUnavailable
	}
	enabledNodes := make(map[string]int, len(snapshot.Nodes))
	for i := range snapshot.Nodes {
		if snapshot.Nodes[i].Enabled && snapshot.Nodes[i].Supported {
			enabledNodes[snapshot.Nodes[i].Name] = snapshot.Nodes[i].Id
		}
	}
	byNode := make(map[int]*model.Proxy, len(snapshot.Proxies))
	for i := range snapshot.Proxies {
		proxy := &snapshot.Proxies[i]
		if proxy.NodeId == nil || byNode[*proxy.NodeId] != nil {
			return nil, ErrMihomoSync
		}
		byNode[*proxy.NodeId] = proxy
	}
	for _, node := range snapshot.Nodes {
		proxy := byNode[node.Id]
		if !node.Supported || proxy == nil || node.ListenerPort == nil || proxy.Port != *node.ListenerPort || proxy.Host != snapshot.Settings.ListenHost || proxy.Protocol != "socks5" {
			return nil, ErrMihomoSync
		}
		plain, err := node.OpenConfig()
		if err != nil {
			return nil, ErrMihomoSync
		}
		var mapping map[string]any
		decodeErr := common.Unmarshal(plain, &mapping)
		clear(plain)
		if decodeErr != nil || mapping == nil || ClashNodeUnsupportedReason(mapping) != "" {
			return nil, ErrMihomoSync
		}
		generationSuffix := strconv.FormatInt(snapshot.Generation, 10) + "-" + snapshot.Lease[:16]
		name := "managed-node-" + strconv.Itoa(node.Id) + "-" + generationSuffix
		mapping["name"] = name
		if target := node.ChainNext(); target != "" {
			resolved, ok := rewriteDialerProxy(target, enabledNodes, nil)
			if !ok {
				return nil, ErrChainUnavailable
			}
			mapping["dialer-proxy"] = resolved
		}
		mapping["server"], mapping["port"], mapping["type"] = node.Server, node.Port, node.Type
		delete(mapping, "udp")
		config.Proxies = append(config.Proxies, mapping)
		password, err := proxy.OpenPassword()
		if err != nil || len(password) == 0 || len(password) > 255 || len(proxy.Username) == 0 || len(proxy.Username) > 255 {
			clear(password)
			return nil, ErrMihomoSync
		}
		config.Listeners = append(config.Listeners, mihomoListener{Name: "managed-listener-" + strconv.Itoa(node.Id) + "-" + generationSuffix,
			Type: "socks", Listen: "0.0.0.0", Port: *node.ListenerPort, Proxy: name,
			Users: []mihomoListenerUser{{Username: proxy.Username, Password: string(password)}}})
		clear(password)
	}
	if groupsErr := attachClashEngineGroups(ctx, snapshot, &config.ProxyGroups); groupsErr != nil {
		return nil, groupsErr
	}
	payload, err := yaml.Marshal(config)
	if err != nil || len(payload) > 5<<20 {
		return nil, ErrMihomoSync
	}
	defer clear(payload)
	encoded, err := common.Marshal(struct {
		Payload string `json:"payload"`
	}{Payload: string(payload)})
	if err != nil {
		return nil, ErrMihomoSync
	}
	defer clear(encoded)
	secret, err := common.OpenSecret(snapshot.Settings.Secret, "options/proxy.mihomo_secret")
	if err != nil {
		return nil, ErrMihomoSync
	}
	defer clear(secret)
	callContext, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	address, err := url.Parse(snapshot.Settings.ControllerURL)
	if err != nil {
		return nil, ErrMihomoSync
	}
	address.Path, address.RawPath, address.RawQuery = "/configs", "", "force=true"
	request, err := http.NewRequestWithContext(callContext, http.MethodPut, address.String(), bytes.NewReader(encoded))
	if err != nil {
		return nil, ErrMihomoSync
	}
	request.Header.Set("Authorization", "Bearer "+string(secret))
	request.Header.Set("Content-Type", "application/json")
	httpClient := client.Client
	if httpClient == nil {
		transport := &http.Transport{Proxy: nil, DialContext: (&net.Dialer{Timeout: 5 * time.Second}).DialContext,
			TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12}, TLSHandshakeTimeout: 5 * time.Second,
			ResponseHeaderTimeout: 15 * time.Second, DisableKeepAlives: true}
		httpClient = &http.Client{Transport: transport}
	}
	httpCopy := *httpClient
	httpCopy.Timeout = 30 * time.Second
	httpCopy.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	defer httpCopy.CloseIdleConnections()
	response, err := httpCopy.Do(request)
	if err != nil {
		failureClass = proxyProbeFailureClass(err)
		return nil, ErrMihomoSync
	}
	body, readErr := io.ReadAll(io.LimitReader(response.Body, (8<<10)+1))
	_ = response.Body.Close()
	responseTooLarge := len(body) > 8<<10
	clear(body)
	if readErr != nil || responseTooLarge || response.StatusCode != http.StatusNoContent && response.StatusCode != http.StatusOK {
		failureClass = "controller"
		return nil, ErrMihomoSync
	}
	check := client.CheckListener
	if check == nil {
		check = CheckMihomoListener
	}
	for i := range snapshot.Proxies {
		if err := check(callContext, &snapshot.Proxies[i]); err != nil {
			failureClass = "listener"
			return nil, ErrMihomoSync
		}
	}
	if callContext.Err() != nil {
		failureClass = "cancelled"
		return nil, ErrMihomoSync
	}
	if err := model.FinishProxyMihomoSync(callContext, snapshot, ""); err != nil {
		failureClass = "changed"
		return nil, err
	}
	snapshot.Lease = ""
	return &MihomoSyncResult{Enabled: true, Applied: len(snapshot.Nodes)}, nil
}

// CheckMihomoListener verifies RFC1929 authentication without contacting an
// upstream destination. mihomo's config endpoint logs bind failures and still
// returns 204, so HTTP success alone cannot make a listener selectable.
func CheckMihomoListener(ctx context.Context, proxy *model.Proxy) error {
	if proxy == nil || proxy.NodeId == nil || proxy.Protocol != "socks5" || proxy.Port < 1 || proxy.Port > 65535 {
		return ErrManagedProxyUnavailable
	}
	password, err := proxy.OpenPassword()
	if err != nil || len(password) == 0 || len(password) > 255 || len(proxy.Username) == 0 || len(proxy.Username) > 255 {
		clear(password)
		return ErrMihomoListenerNotReady
	}
	defer clear(password)
	callContext, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	connection, err := (&net.Dialer{Timeout: 5 * time.Second}).DialContext(callContext, "tcp", net.JoinHostPort(proxy.Host, strconv.Itoa(proxy.Port)))
	if err != nil {
		return ErrMihomoListenerNotReady
	}
	defer connection.Close()
	stop := context.AfterFunc(callContext, func() { _ = connection.Close() })
	defer stop()
	deadline, _ := callContext.Deadline()
	if connection.SetDeadline(deadline) != nil {
		return ErrMihomoListenerNotReady
	}
	if n, err := connection.Write([]byte{5, 1, 2}); err != nil || n != 3 {
		return ErrMihomoListenerNotReady
	}
	var reply [2]byte
	if _, err := io.ReadFull(connection, reply[:]); err != nil || reply != [2]byte{5, 2} {
		return ErrMihomoListenerNotReady
	}
	auth := append([]byte{1, byte(len(proxy.Username))}, []byte(proxy.Username)...)
	auth = append(auth, byte(len(password)))
	auth = append(auth, password...)
	defer clear(auth)
	if n, err := connection.Write(auth); err != nil || n != len(auth) {
		return ErrMihomoListenerNotReady
	}
	if _, err := io.ReadFull(connection, reply[:]); err != nil || reply != [2]byte{1, 0} || callContext.Err() != nil {
		return ErrMihomoListenerNotReady
	}
	return nil
}

// ErrMihomoListenerNotReady marks a listener this host could not prove. It
// wraps ErrManagedProxyUnavailable so existing callers keep the same sentinel
// while a multi-node plan can isolate the failed listener and keep the rest
// ready.
var ErrMihomoListenerNotReady = fmt.Errorf("%w: mihomo listener did not accept connections", ErrManagedProxyUnavailable)
