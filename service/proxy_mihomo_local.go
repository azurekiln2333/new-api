package service

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gopkg.in/yaml.v3"
)

// Local sidecar mode: each replica pushes its own plan to the mihomo instance on
// the same host through the exact loopback controller. The external-controller
// mode above is untouched; this file only adds the local path.
//
// Readiness is decided by the push that actually ran on this host. The shared
// database stays a configuration store, never a readiness signal, because a push
// that succeeded on another machine says nothing about whether this machine
// bound the listener.

// errLocalMihomoNotConfigured holds local pushes when the mode is off. It is a
// distinct error so the root orchestration can skip instead of retrying.
var errLocalMihomoNotConfigured = errors.New("local mihomo mode is not configured")

// localMihomoClientFactory is the server-owned HTTP seam for tests. Production
// builds dial the loopback sidecar with a fixed transport that never inherits an
// environment or channel proxy.
var localMihomoClientFactory = func() *http.Client {
	transport := &http.Transport{
		Proxy:                 nil,
		DialContext:           (&net.Dialer{Timeout: 5 * time.Second}).DialContext,
		TLSClientConfig:       &tls.Config{MinVersion: tls.VersionTLS12},
		TLSHandshakeTimeout:   5 * time.Second,
		ResponseHeaderTimeout: 15 * time.Second,
		DisableKeepAlives:     true,
	}
	return &http.Client{Transport: transport}
}

var (
	localMihomoSyncMu        sync.Mutex
	localMihomoListenerCheck = CheckMihomoListener
)

// SyncLocalMihomo pushes this replica's enabled-node plan to the local sidecar
// and returns the number of listeners this host proved ready.
//
// Each replica syncs independently without taking a shared DB lease or mutating
// shared rows to disabled/failed: a failure on this host clears only this host's
// in-memory readiness while healthy peers continue serving uninterrupted.
func SyncLocalMihomo(ctx context.Context, secret string) (int, error) {
	if secret == "" {
		return 0, localMihomoSyncFailure(LocalMihomoReasonConfigRejected, "", 0)
	}
	localMihomoSyncMu.Lock()
	defer localMihomoSyncMu.Unlock()

	snapshot, localSecretBytes, err := model.BeginLocalMihomoPlan(ctx, secret)
	if err != nil {
		if errors.Is(err, model.ErrProxyMihomoDisabled) {
			model.ClearLocalMihomoReady()
			return 0, errLocalMihomoNotConfigured
		}
		model.ClearLocalMihomoReady()
		return 0, localMihomoSyncFailure(LocalMihomoReasonDatabaseError, "", 0)
	}
	localSecret := string(localSecretBytes)
	clear(localSecretBytes)

	payload, proxies, skipped, err := buildLocalMihomoPlan(snapshot, localSecret)
	if err != nil {
		model.ClearLocalMihomoReady()
		return 0, err
	}
	defer clear(payload)
	if len(proxies) == 0 && len(skipped) > 0 {
		// Every node in the plan was rejected; nothing is left to bind, so the
		// whole instance fails with the first skipped node's reason instead of
		// pushing an empty listener document.
		model.ClearLocalMihomoReady()
		return 0, skipped[0]
	}
	encoded, err := common.Marshal(struct {
		Payload string `json:"payload"`
	}{Payload: string(payload)})
	if err != nil {
		model.ClearLocalMihomoReady()
		return 0, localMihomoSyncFailure(LocalMihomoReasonConfigRejected, "", 0)
	}
	defer clear(encoded)
	callContext, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(callContext, http.MethodPut, model.ProxyMihomoLocalController+"/configs?force=true", bytes.NewReader(encoded))
	if err != nil {
		model.ClearLocalMihomoReady()
		return 0, localMihomoSyncFailure(LocalMihomoReasonConfigRejected, "", 0)
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Authorization", "Bearer "+secret)
	httpClient := localMihomoClientFactory()
	httpClient.Timeout = 30 * time.Second
	httpClient.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	defer httpClient.CloseIdleConnections()
	response, err := httpClient.Do(request)
	if err != nil {
		model.ClearLocalMihomoReady()
		return 0, localMihomoSyncFailure(LocalMihomoReasonConfigRejected, "", 0)
	}
	body, readErr := io.ReadAll(io.LimitReader(response.Body, (8<<10)+1))
	_ = response.Body.Close()
	tooLarge := len(body) > 8<<10
	clear(body)
	if readErr != nil || tooLarge || response.StatusCode != http.StatusNoContent && response.StatusCode != http.StatusOK {
		model.ClearLocalMihomoReady()
		return 0, localMihomoSyncFailure(LocalMihomoReasonConfigRejected, "", 0)
	}
	// mihomo answers 204 even when a listener could not bind, so each listener
	// is verified on the real loopback socket before marking local readiness.
	// A listener that fails this single-node check is isolated: it is never
	// marked ready and never falls back to a direct connection, while the
	// healthy listeners still become usable on this host.
	ready := make([]model.LocalListenerReady, 0, len(proxies))
	for i := range proxies {
		if err := localMihomoListenerCheck(callContext, &proxies[i]); err != nil {
			if proxies[i].NodeId == nil {
				skipped = append(skipped, localMihomoSyncFailure(LocalMihomoReasonListenerFailed, "", proxies[i].Port))
				continue
			}
			skipped = append(skipped, localMihomoSyncFailure(LocalMihomoReasonListenerFailed, localMihomoNodeLabel(proxies[i].NodeId), proxies[i].Port))
			continue
		}
		if proxies[i].NodeId == nil {
			skipped = append(skipped, localMihomoSyncFailure(LocalMihomoReasonListenerFailed, "", proxies[i].Port))
			continue
		}
		username, password, credentialErr := model.LocalListenerCredentials(*proxies[i].NodeId, localSecret)
		if credentialErr != nil {
			skipped = append(skipped, localMihomoSyncFailure(LocalMihomoReasonDatabaseError, localMihomoNodeLabel(proxies[i].NodeId), proxies[i].Port))
			continue
		}
		ready = append(ready, model.LocalListenerReady{NodeID: *proxies[i].NodeId, Port: proxies[i].Port,
			CredentialHash: model.LocalListenerCredentialHash(username, password)})
		passwordBytes := []byte(password)
		clear(passwordBytes)
	}
	if callContext.Err() != nil {
		model.ClearLocalMihomoReady()
		return 0, localMihomoSyncFailure(LocalMihomoReasonListenerFailed, "", 0)
	}
	if err := model.CommitLocalMihomoReadiness(callContext, snapshot, ready); err != nil {
		model.ClearLocalMihomoReady()
		return 0, localMihomoSyncFailure(LocalMihomoReasonDatabaseError, "", 0)
	}
	if len(skipped) > 0 {
		return len(ready), &PartialPlanSyncError{Skipped: skipped}
	}
	return len(ready), nil
}

// localMihomoSyncFailure keeps the failing node id (never a node name or
// password) and the listener port with the bounded reason code.
func localMihomoSyncFailure(code, node string, port int) *SyncLocalMihomoFailure {
	return &SyncLocalMihomoFailure{Code: code, Node: node, Port: port}
}

func localMihomoNodeLabel(nodeID *int) string {
	if nodeID == nil {
		return ""
	}
	return "node:" + strconv.Itoa(*nodeID)
}

// buildLocalMihomoPlan renders the sidecar configuration. It derives each
// listener credential from the shared local secret. A node whose row cannot be
// expressed safely is skipped and reported in the returned skipped list: the
// rest of the plan is still pushed, and the skipped node is never marked ready
// nor turned into a direct connection.
func buildLocalMihomoPlan(snapshot *model.ProxyMihomoSnapshot, localSecret string) ([]byte, []model.Proxy, []*SyncLocalMihomoFailure, error) {
	proxies := make([]model.Proxy, 0, len(snapshot.Proxies))
	proxyByName := make(map[int]*model.Proxy, len(snapshot.Proxies))
	for i := range snapshot.Proxies {
		proxy := snapshot.Proxies[i]
		if proxy.NodeId == nil || proxyByName[*proxy.NodeId] != nil {
			continue
		}
		proxies = append(proxies, proxy)
		proxyByName[*proxy.NodeId] = &proxies[len(proxies)-1]
	}
	config := struct {
		AllowLAN        bool             `yaml:"allow-lan"`
		LogLevel        string           `yaml:"log-level"`
		Mode            string           `yaml:"mode"`
		FindProcessMode string           `yaml:"find-process-mode"`
		Proxies         []map[string]any `yaml:"proxies"`
		Listeners       []mihomoListener `yaml:"listeners"`
		Rules           []string         `yaml:"rules"`
	}{AllowLAN: false, LogLevel: "error", Mode: "rule", FindProcessMode: "off",
		Proxies: make([]map[string]any, 0, len(snapshot.Nodes)), Listeners: make([]mihomoListener, 0, len(snapshot.Nodes)),
		Rules: []string{"MATCH,REJECT"}}
	skipped := make([]*SyncLocalMihomoFailure, 0)
	usable := make([]model.Proxy, 0, len(proxies))
	for i := range snapshot.Nodes {
		node := &snapshot.Nodes[i]
		proxy := proxyByName[node.Id]
		if proxy == nil || !node.Supported || node.ListenerPort == nil || *node.ListenerPort < model.ProxyMihomoLocalPortBase || *node.ListenerPort > 65535 ||
			proxy.Host != snapshot.Settings.ListenHost || proxy.Port != *node.ListenerPort || proxy.Protocol != "socks5" || proxy.Username == "" {
			skipped = append(skipped, localMihomoSyncFailure(LocalMihomoReasonNodeInvalid, localMihomoNodeLabel(&node.Id), 0))
			continue
		}
		plain, err := node.OpenConfig()
		if err != nil {
			skipped = append(skipped, localMihomoSyncFailure(LocalMihomoReasonNodeInvalid, localMihomoNodeLabel(&node.Id), 0))
			continue
		}
		var mapping map[string]any
		decodeErr := common.Unmarshal(plain, &mapping)
		clear(plain)
		if decodeErr != nil || mapping == nil || ClashNodeUnsupportedReason(mapping) != "" {
			skipped = append(skipped, localMihomoSyncFailure(LocalMihomoReasonNodeInvalid, localMihomoNodeLabel(&node.Id), 0))
			continue
		}
		name := "local-node-" + strconv.Itoa(node.Id)
		mapping["name"] = name
		mapping["server"], mapping["port"], mapping["type"] = node.Server, node.Port, node.Type
		delete(mapping, "udp")
		config.Proxies = append(config.Proxies, mapping)
		username, password, credentialErr := model.LocalListenerCredentials(node.Id, localSecret)
		if credentialErr != nil {
			config.Proxies = config.Proxies[:len(config.Proxies)-1]
			skipped = append(skipped, localMihomoSyncFailure(LocalMihomoReasonNodeInvalid, localMihomoNodeLabel(&node.Id), 0))
			continue
		}
		config.Listeners = append(config.Listeners, mihomoListener{Name: "local-listener-" + strconv.Itoa(node.Id), Type: "socks",
			Listen: "127.0.0.1", Port: *node.ListenerPort, Proxy: name,
			Users: []mihomoListenerUser{{Username: username, Password: password}}})
		usable = append(usable, *proxy)
		passwordBytes := []byte(password)
		clear(passwordBytes)
	}
	payload, err := yaml.Marshal(config)
	if err != nil || len(payload) > 5<<20 {
		return nil, nil, nil, localMihomoSyncFailure(LocalMihomoReasonConfigRejected, "", 0)
	}
	return payload, usable, skipped, nil
}

// ReportLocalMihomoProgress publishes a stage change immediately so the cluster
// view names the current stage instead of waiting for the next heartbeat. It is
// declared once in proxy_cluster.go.
