package service

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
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
	return client.sync(ctx, model.AuthSessionIdentity{}, nil, nil)
}

// SyncWithAudit runs the same controller and listener I/O outside any
// transaction, then commits the terminal node/proxy state together with its
// audit event. A failed commit leaves the lease owned so the failure is retained
// for retry. audit receives the committed sync outcome and renders the draft;
// the result is written only after the commit succeeded.
func (client MihomoClient) SyncWithAudit(ctx context.Context, identity model.AuthSessionIdentity, audit func(*MihomoSyncResult) model.AuditEventDraft, publish func(*MihomoSyncResult)) (*MihomoSyncResult, error) {
	if audit == nil || identity.UserID <= 0 {
		return nil, model.ErrProxyInvalid
	}
	snapshot, err := model.BeginProxyMihomoSync(ctx)
	if err != nil {
		return nil, err
	}
	result := &MihomoSyncResult{}
	if !snapshot.Settings.Enabled() {
		var committed model.AuditEventDraft
		err := model.FinishProxyMihomoSyncWithAudit(ctx, nil, "", identity, nil)
		_ = committed
		_ = err
		return result, nil
	}
	return client.syncSnapshot(ctx, snapshot, identity, audit, publish)
}

func (client MihomoClient) sync(ctx context.Context, identity model.AuthSessionIdentity, audit func(string) model.AuditEventDraft, committed func(string)) (*MihomoSyncResult, error) {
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
			if audit != nil {
				_, _ = model.FinishProxyMihomoSyncWithAudit(finishContext, snapshot, failureClass, identity, func(status string) model.AuditEventDraft {
					return audit(status)
				})
			} else {
				_ = model.FinishProxyMihomoSync(finishContext, snapshot, failureClass)
			}
		}
	}()
	config := struct {
		AllowLAN        bool             `yaml:"allow-lan"`
		LogLevel        string           `yaml:"log-level"`
		Mode            string           `yaml:"mode"`
		FindProcessMode string           `yaml:"find-process-mode"`
		Proxies         []map[string]any `yaml:"proxies"`
		Listeners       []mihomoListener `yaml:"listeners"`
		Rules           []string         `yaml:"rules"`
	}{AllowLAN: true, LogLevel: "error", Mode: "rule", FindProcessMode: "off", Proxies: make([]map[string]any, 0, len(snapshot.Nodes)), Listeners: make([]mihomoListener, 0, len(snapshot.Nodes)), Rules: []string{"MATCH,REJECT"}}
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
		mapping["server"], mapping["port"], mapping["type"] = node.Server, node.Port, node.Type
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
	if audit != nil {
		status, err := model.FinishProxyMihomoSyncWithAudit(callContext, snapshot, "", identity, audit)
		if err != nil {
			if errors.Is(err, model.ErrProxyConflict) {
				failureClass = "changed"
				return nil, err
			}
			return nil, err
		}
		if committed != nil {
			committed(status)
		}
	} else if err := model.FinishProxyMihomoSync(callContext, snapshot, ""); err != nil {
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
		return ErrManagedProxyUnavailable
	}
	defer clear(password)
	callContext, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	connection, err := (&net.Dialer{Timeout: 5 * time.Second}).DialContext(callContext, "tcp", net.JoinHostPort(proxy.Host, strconv.Itoa(proxy.Port)))
	if err != nil {
		return ErrManagedProxyUnavailable
	}
	defer connection.Close()
	stop := context.AfterFunc(callContext, func() { _ = connection.Close() })
	defer stop()
	deadline, _ := callContext.Deadline()
	if connection.SetDeadline(deadline) != nil {
		return ErrManagedProxyUnavailable
	}
	if n, err := connection.Write([]byte{5, 1, 2}); err != nil || n != 3 {
		return ErrManagedProxyUnavailable
	}
	var reply [2]byte
	if _, err := io.ReadFull(connection, reply[:]); err != nil || reply != [2]byte{5, 2} {
		return ErrManagedProxyUnavailable
	}
	auth := append([]byte{1, byte(len(proxy.Username))}, []byte(proxy.Username)...)
	auth = append(auth, byte(len(password)))
	auth = append(auth, password...)
	defer clear(auth)
	if n, err := connection.Write(auth); err != nil || n != len(auth) {
		return ErrManagedProxyUnavailable
	}
	if _, err := io.ReadFull(connection, reply[:]); err != nil || reply != [2]byte{1, 0} || callContext.Err() != nil {
		return ErrManagedProxyUnavailable
	}
	return nil
}
