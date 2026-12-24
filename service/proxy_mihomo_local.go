package service

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/http"
	"slices"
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
		return 0, ErrMihomoSync
	}
	localMihomoSyncMu.Lock()
	defer localMihomoSyncMu.Unlock()

	snapshot, localSecretBytes, err := model.BeginLocalMihomoPlan(ctx, secret)
	if err != nil {
		if errors.Is(err, model.ErrProxyMihomoDisabled) {
			model.ClearLocalMihomoReady()
			return 0, errLocalMihomoNotConfigured
		}
		return 0, err
	}
	localSecret := string(localSecretBytes)
	clear(localSecretBytes)

	payload, proxies, err := buildLocalMihomoPlan(snapshot, localSecret)
	if err != nil {
		model.ClearLocalMihomoReady()
		return 0, ErrMihomoSync
	}
	defer clear(payload)
	encoded, err := common.Marshal(struct {
		Payload string `json:"payload"`
	}{Payload: string(payload)})
	if err != nil {
		model.ClearLocalMihomoReady()
		return 0, ErrMihomoSync
	}
	defer clear(encoded)
	callContext, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(callContext, http.MethodPut, model.ProxyMihomoLocalController+"/configs?force=true", bytes.NewReader(encoded))
	if err != nil {
		model.ClearLocalMihomoReady()
		return 0, ErrMihomoSync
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
		return 0, ErrMihomoSync
	}
	body, readErr := io.ReadAll(io.LimitReader(response.Body, (8<<10)+1))
	_ = response.Body.Close()
	tooLarge := len(body) > 8<<10
	clear(body)
	if readErr != nil || tooLarge || response.StatusCode != http.StatusNoContent && response.StatusCode != http.StatusOK {
		model.ClearLocalMihomoReady()
		return 0, ErrMihomoSync
	}
	// mihomo answers 204 even when a listener could not bind, so each listener
	// is verified on the real loopback socket before marking local readiness.
	ready := make([]model.LocalListenerReady, 0, len(proxies))
	for i := range proxies {
		if err := localMihomoListenerCheck(callContext, &proxies[i]); err != nil {
			model.ClearLocalMihomoReady()
			return 0, ErrMihomoSync
		}
		if proxies[i].NodeId == nil {
			model.ClearLocalMihomoReady()
			return 0, ErrMihomoSync
		}
		username, password, credentialErr := model.LocalListenerCredentials(*proxies[i].NodeId, localSecret)
		if credentialErr != nil {
			model.ClearLocalMihomoReady()
			return 0, ErrMihomoSync
		}
		ready = append(ready, model.LocalListenerReady{NodeID: *proxies[i].NodeId, Port: proxies[i].Port,
			CredentialHash: model.LocalListenerCredentialHash(username, password)})
		passwordBytes := []byte(password)
		clear(passwordBytes)
	}
	if callContext.Err() != nil {
		model.ClearLocalMihomoReady()
		return 0, ErrMihomoSync
	}
	if err := model.CommitLocalMihomoReadiness(callContext, snapshot, ready); err != nil {
		return 0, err
	}
	return len(ready), nil
}

// buildLocalMihomoPlan renders the sidecar configuration. It derives each
// listener credential from the shared local secret and refuses state the local
// mode cannot guarantee: a port below the local allocation range, a non-socks5
// listener, or a proxy row that does not match its node.
func buildLocalMihomoPlan(snapshot *model.ProxyMihomoSnapshot, localSecret string) ([]byte, []model.Proxy, error) {
	proxies := make([]model.Proxy, 0, len(snapshot.Proxies))
	proxyByName := make(map[int]*model.Proxy, len(snapshot.Proxies))
	for i := range snapshot.Proxies {
		proxy := snapshot.Proxies[i]
		if proxy.NodeId == nil {
			return nil, nil, ErrMihomoSync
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
		ProxyGroups     []map[string]any `yaml:"proxy-groups,omitempty"`
		Listeners       []mihomoListener `yaml:"listeners"`
		Rules           []string         `yaml:"rules"`
	}{AllowLAN: false, LogLevel: "error", Mode: "rule", FindProcessMode: "off",
		Proxies: make([]map[string]any, 0, len(snapshot.Nodes)), Listeners: make([]mihomoListener, 0, len(snapshot.Nodes)),
		Rules: []string{"MATCH,REJECT"}}
	_, waitingFor, chainErr := clashChainFronts(context.Background(), snapshot)
	if chainErr != nil {
		return nil, nil, ErrMihomoSync
	}
	if len(waitingFor) > 0 {
		// A landing node whose front is no longer enabled must not be applied.
		return nil, nil, ErrChainUnavailable
	}
	enabledNodes := make(map[string]int, len(snapshot.Nodes))
	for i := range snapshot.Nodes {
		node := &snapshot.Nodes[i]
		if node.Enabled && node.Supported {
			enabledNodes[node.Name] = node.Id
		}
	}
	var enabledGroups []model.EgressGroup
	var groupMembers map[int][]int
	var allNodes map[int]model.ProxyNode
	if model.DB != nil {
		if model.DB.Where("enabled = ?", true).Limit(500).Find(&enabledGroups).Error != nil {
			return nil, nil, ErrMihomoSync
		}
		enabledGroups = slices.DeleteFunc(enabledGroups, func(group model.EgressGroup) bool {
			switch group.Kind {
			case "select", "url-test", "fallback", "load-balance":
				return false
			}
			return true
		})
		groupMembers = map[int][]int{}
		allNodes = map[int]model.ProxyNode{}
		for i := range snapshot.Nodes {
			allNodes[snapshot.Nodes[i].Id] = snapshot.Nodes[i]
		}
		var endpoints []model.EgressEndpoint
		if len(enabledGroups) > 0 {
			if model.DB.Where("kind = ?", model.EgressEndpointKindMihomoNode).Find(&endpoints).Error != nil {
				return nil, nil, ErrMihomoSync
			}
			endpointNode := map[int]int{}
			for _, endpoint := range endpoints {
				if id, err := strconv.Atoi(endpoint.SourceKey); err == nil {
					endpointNode[endpoint.Id] = id
				}
			}
			groupIDs := make([]int, 0, len(enabledGroups))
			for _, group := range enabledGroups {
				groupIDs = append(groupIDs, group.Id)
			}
			var members []model.EgressGroupMember
			if model.DB.Where("group_id IN ?", groupIDs).Order("group_id, endpoint_id").Find(&members).Error != nil {
				return nil, nil, ErrMihomoSync
			}
			for _, member := range members {
				if id, ok := endpointNode[member.EndpointId]; ok {
					groupMembers[member.GroupId] = append(groupMembers[member.GroupId], id)
				}
			}
		}
	}
	groupNames := map[string]bool{}
	for _, group := range enabledGroups {
		groupNames[group.SourceName] = true
	}
	nestedGroups := map[string]bool{}
	for _, group := range enabledGroups {
		nestedGroups[group.SourceName] = true
	}
	for i := range snapshot.Nodes {
		node := &snapshot.Nodes[i]
		proxy := proxyByName[node.Id]
		if proxy == nil || !node.Supported || node.ListenerPort == nil || *node.ListenerPort < model.ProxyMihomoLocalPortBase || *node.ListenerPort > 65535 ||
			proxy.Host != snapshot.Settings.ListenHost || proxy.Port != *node.ListenerPort || proxy.Protocol != "socks5" || proxy.Username == "" {
			return nil, nil, ErrMihomoSync
		}
		plain, err := node.OpenConfig()
		if err != nil {
			return nil, nil, ErrMihomoSync
		}
		var mapping map[string]any
		decodeErr := common.Unmarshal(plain, &mapping)
		clear(plain)
		if decodeErr != nil || mapping == nil || ClashNodeUnsupportedReason(mapping) != "" {
			return nil, nil, ErrMihomoSync
		}
		if target := node.ChainNext(); target != "" {
			resolved, ok := rewriteDialerProxy(target, enabledNodes, groupNames)
			if !ok {
				return nil, nil, ErrChainUnavailable
			}
			mapping["dialer-proxy"] = resolved
		}
		name := engineNodeName(node.Id)
		mapping["name"] = name
		mapping["server"], mapping["port"], mapping["type"] = node.Server, node.Port, node.Type
		delete(mapping, "udp")
		config.Proxies = append(config.Proxies, mapping)
		username, password, credentialErr := model.LocalListenerCredentials(node.Id, localSecret)
		if credentialErr != nil {
			return nil, nil, ErrMihomoSync
		}
		config.Listeners = append(config.Listeners, mihomoListener{Name: "local-listener-" + strconv.Itoa(node.Id), Type: "socks",
			Listen: "127.0.0.1", Port: *node.ListenerPort, Proxy: name,
			Users: []mihomoListenerUser{{Username: username, Password: password}}})
		passwordBytes := []byte(password)
		clear(passwordBytes)
	}
	if len(enabledGroups) > 0 {
		providerMembers := clashProviderGroupMembers(snapshot, enabledGroups)
		config.ProxyGroups = buildClashEngineGroupDefinitions(enabledGroups, groupMembers, allNodes, providerMembers, nestedGroups)
	}
	payload, err := yaml.Marshal(config)
	if err != nil || len(payload) > 5<<20 {
		return nil, nil, ErrMihomoSync
	}
	return payload, proxies, nil
}
