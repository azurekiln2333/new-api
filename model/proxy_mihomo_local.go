package model

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strconv"
	"strings"
	"sync"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/logger"
)

// Local sidecar mode keeps the external-controller design intact and adds an
// opt-in local plan. It applies only when the root switch is on and the
// controller address is exactly the loopback sidecar, so a remote controller
// can never become a local one.
//
// Two invariants drive the local mode:
//
//  1. Listener identity is derived from one deployment-wide secret and is
//     stable. Replicas derive identical bytes and never rotate a password, so a
//     listener published by one replica stays valid while another routes to it.
//     The derived password is written to a proxy row only when it actually
//     differs, so a healthy cluster does not rewrite shared state per sync.
//  2. Readiness is per process. Only a replica that pushed to its own sidecar
//     and verified the listener may route to that listener. A shared database
//     status written by another replica never authorizes traffic here.
const (
	// ProxyMihomoLocalOptionKey is the root-owned boolean switch.
	ProxyMihomoLocalOptionKey = "proxy.mihomo_local_enabled"
	// ProxyMihomoLocalController is the only address treated as a local sidecar.
	ProxyMihomoLocalController = "http://127.0.0.1:19090"
	// ProxyMihomoLocalPortBase is the first listener port used by local mode.
	ProxyMihomoLocalPortBase = 17890

	proxyMihomoLocalSecretKey   = "internal.proxy_mihomo.local_secret"
	proxyMihomoLocalSecretUsage = "options/" + proxyMihomoLocalSecretKey
)

// localMihomoReady holds the per-process proof that this host bound a listener.
var (
	localMihomoReadyMu sync.RWMutex
	localMihomoReady   = map[int]localMihomoListenerReady{}
)

type localMihomoListenerReady struct {
	Epoch          string
	CredentialHash string
	Port           int
}

// LocalMihomoReadyState is the caller-facing summary of one node on this host.
type LocalMihomoReadyState struct {
	Ready bool `json:"ready"`
	Port  int  `json:"port"`
}

// LocalMihomoEnabled reads the root-owned local switch. An absent row is off;
// an unreadable or malformed value fails closed with ErrProxyStorage.
func LocalMihomoEnabled(ctx context.Context) (bool, error) {
	if DB == nil {
		return false, ErrProxyStorage
	}
	var options []Option
	if DB.WithContext(ctx).Session(&gorm.Session{Logger: logger.Discard}).
		Where(map[string]any{"key": []string{ProxyMihomoLocalOptionKey}}).Find(&options).Error != nil {
		return false, ErrProxyStorage
	}
	for _, option := range options {
		if option.Key != ProxyMihomoLocalOptionKey {
			return false, ErrProxyStorage // a collated alias is not the canonical switch
		}
		switch strings.TrimSpace(option.Value) {
		case "true", "1":
			return true, nil
		case "false", "0", "":
			return false, nil
		default:
			return false, ErrProxyStorage
		}
	}
	return false, nil
}

// IsLocalController reports the exact loopback controller address. The root
// switch is a separate condition evaluated by callers that own a context.
func (settings ProxyMihomoSettings) IsLocalController() bool {
	return settings.ControllerURL == ProxyMihomoLocalController
}

// LocalMihomoEpoch identifies one exact local listener plan. A readiness proof
// recorded under another epoch is stale.
func LocalMihomoEpoch(settings ProxyMihomoSettings) string {
	digest := sha256.New()
	_, _ = digest.Write([]byte(settings.ControllerURL))
	_, _ = digest.Write([]byte("|" + strconv.Itoa(settings.PortBase)))
	return hex.EncodeToString(digest.Sum(nil)[:16])
}

// MarkLocalMihomoReady records this process's successful push for a node.
func MarkLocalMihomoReady(nodeID int, epoch, credentialHash string, port int) {
	if nodeID <= 0 || epoch == "" || port < 1 || port > 65535 {
		return
	}
	localMihomoReadyMu.Lock()
	defer localMihomoReadyMu.Unlock()
	localMihomoReady[nodeID] = localMihomoListenerReady{Epoch: epoch, CredentialHash: credentialHash, Port: port}
}

// PruneLocalMihomoReady drops entries the current plan no longer contains.
func PruneLocalMihomoReady(keep map[int]bool) {
	localMihomoReadyMu.Lock()
	defer localMihomoReadyMu.Unlock()
	for nodeID := range localMihomoReady {
		if !keep[nodeID] {
			delete(localMihomoReady, nodeID)
		}
	}
}

// ClearLocalMihomoReady invalidates every local readiness entry.
func ClearLocalMihomoReady() {
	localMihomoReadyMu.Lock()
	defer localMihomoReadyMu.Unlock()
	clear(localMihomoReady)
}

// ClearLocalMihomoNodeReady drops one node's readiness after it is disabled.
func ClearLocalMihomoNodeReady(nodeID int) {
	localMihomoReadyMu.Lock()
	defer localMihomoReadyMu.Unlock()
	delete(localMihomoReady, nodeID)
}

// LocalMihomoNodeReady reports whether this process holds a matching proof for
// the exact plan and credential that is about to be used.
func LocalMihomoNodeReady(nodeID int, epoch, credentialHash string, port int) bool {
	localMihomoReadyMu.RLock()
	defer localMihomoReadyMu.RUnlock()
	ready, found := localMihomoReady[nodeID]
	return found && ready.Epoch == epoch && ready.CredentialHash == credentialHash && ready.Port == port
}

// LocalMihomoReadySnapshot returns this process's readiness for status views.
func LocalMihomoReadySnapshot() map[int]LocalMihomoReadyState {
	localMihomoReadyMu.RLock()
	defer localMihomoReadyMu.RUnlock()
	states := make(map[int]LocalMihomoReadyState, len(localMihomoReady))
	for nodeID, ready := range localMihomoReady {
		states[nodeID] = LocalMihomoReadyState{Ready: true, Port: ready.Port}
	}
	return states
}

// LocalMihomoSharedSecret returns the sealed deployment-wide listener secret.
// The first local sync seals the caller-supplied secret once; later syncs and
// every other replica reuse the stored envelope instead of rewriting it.
func LocalMihomoSharedSecret(ctx context.Context, supplied string) (string, error) {
	if DB == nil {
		return "", ErrProxyStorage
	}
	var result string
	err := ProxyTransaction(ctx, func(tx *gorm.DB) error {
		stored, err := LocalMihomoSharedSecretInTx(tx, supplied)
		if err != nil {
			return err
		}
		result = stored
		return nil
	})
	if err != nil {
		return "", err
	}
	return result, nil
}

// LocalMihomoSharedSecretInTx seeds and returns the shared listener secret on
// the caller's transaction. It never opens a nested transaction, so a settings
// change can seed the secret in the same short write.
func LocalMihomoSharedSecretInTx(tx *gorm.DB, supplied string) (string, error) {
	if tx == nil {
		return "", ErrProxyStorage
	}
	stored, err := readLocalMihomoSecret(tx)
	if err != nil {
		return "", err
	}
	if stored != "" {
		return stored, nil
	}
	if supplied == "" {
		return "", ErrProxyInvalid
	}
	envelope, sealErr := common.SealSecret([]byte(supplied), proxyMihomoLocalSecretUsage)
	if sealErr != nil {
		return "", common.ErrSecretBoxInvalid
	}
	if tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "key"}}, DoNothing: true}).
		Create(&Option{Key: proxyMihomoLocalSecretKey, Value: envelope}).Error != nil {
		return "", ErrProxyStorage
	}
	created, readErr := readLocalMihomoSecret(tx)
	if readErr != nil || created == "" {
		return "", ErrProxyStorage
	}
	return created, nil
}

// readLocalMihomoSecret reads the sealed shared secret. A missing row is not an
// error; callers decide whether absence is acceptable.
func readLocalMihomoSecret(tx *gorm.DB) (string, error) {
	var options []Option
	if tx.Session(&gorm.Session{Logger: logger.Discard}).
		Where(map[string]any{"key": []string{proxyMihomoLocalSecretKey}}).Find(&options).Error != nil {
		return "", ErrProxyStorage
	}
	for _, option := range options {
		if option.Key != proxyMihomoLocalSecretKey || option.Value == "" {
			return "", ErrProxyStorage
		}
		return option.Value, nil
	}
	return "", nil
}

// LocalListenerCredentials derives the stable listener identity for one node
// from a plaintext deployment secret. Reading never writes shared state.
func LocalListenerCredentials(nodeID int, secret string) (string, string, error) {
	if nodeID <= 0 || secret == "" {
		return "", "", ErrProxyInvalid
	}
	digest := sha256.New()
	_, _ = digest.Write([]byte("proxy_mihomo_local_listener|"))
	_, _ = digest.Write([]byte(strconv.Itoa(nodeID)))
	_, _ = digest.Write([]byte("|"))
	_, _ = digest.Write([]byte(secret))
	return "node-" + strconv.Itoa(nodeID), hex.EncodeToString(digest.Sum(nil))[:48], nil
}

// LocalListenerCredentialHash fingerprints a listener identity for readiness
// comparison without retaining the plaintext password.
func LocalListenerCredentialHash(username, password string) string {
	digest := sha256.Sum256([]byte(username + "|" + password))
	return hex.EncodeToString(digest[:16])
}

// applyLocalSettings pins local mode to loopback listeners from the fixed port
// base. External mode keeps its configured listener host and port base.
func applyLocalSettings(settings *ProxyMihomoSettings) {
	if settings == nil || !settings.IsLocalController() {
		return
	}
	settings.ListenHost = "127.0.0.1"
	settings.PortBase = ProxyMihomoLocalPortBase
}

// ensureLocalListenerIdentity aligns one managed proxy row with the shared local
// identity. It writes only when the stored value differs, so replicas converge
// without rewriting the same row on every push.
func ensureLocalListenerIdentity(tx *gorm.DB, proxy *Proxy, secret string) error {
	if proxy == nil || proxy.NodeId == nil || *proxy.NodeId <= 0 || secret == "" {
		return ErrProxyInvalid
	}
	username, password, err := LocalListenerCredentials(*proxy.NodeId, secret)
	if err != nil {
		return err
	}
	stored, openErr := proxy.OpenPassword()
	matches := openErr == nil && proxy.Username == username && string(stored) == password
	clear(stored)
	if matches {
		return nil
	}
	passwordBytes := []byte(password)
	defer clear(passwordBytes)
	envelope, sealErr := common.SealSecret(passwordBytes, "proxies/password/"+strconv.Itoa(proxy.Id))
	if sealErr != nil {
		return sealErr
	}
	if tx.Model(proxy).Updates(map[string]any{"username": username, "password": envelope}).Error != nil {
		return ErrProxyStorage
	}
	proxy.Username, proxy.Password = username, envelope
	return nil
}

// ErrLocalMihomoSecretMissing reports a local-mode write that needs the shared
// listener secret before any replica has provided one.
var ErrLocalMihomoSecretMissing = errors.New("local mihomo listener secret is not configured")

// OpenLocalMihomoSharedSecret opens the stored shared secret. A missing or
// corrupt value fails closed so a local push never invents a credential other
// replicas cannot derive. The caller clears the returned bytes after use.
func OpenLocalMihomoSharedSecret(stored string) ([]byte, error) {
	if stored == "" {
		return nil, ErrLocalMihomoSecretMissing
	}
	secret, err := common.OpenSecret(stored, proxyMihomoLocalSecretUsage)
	if err != nil || len(secret) == 0 || len(secret) > 8192 {
		clear(secret)
		return nil, common.ErrSecretBoxInvalid
	}
	return secret, nil
}

// BeginLocalMihomoPlan reads the current local-mode plan without taking a
// shared sync lease or marking shared rows disabled. Replicas therefore sync
// independently without interrupting healthy peers.
func BeginLocalMihomoPlan(ctx context.Context, seedSecret string) (*ProxyMihomoSnapshot, []byte, error) {
	if DB == nil {
		return nil, nil, ErrProxyStorage
	}
	enabled, err := LocalMihomoEnabled(ctx)
	if err != nil {
		return nil, nil, err
	}
	if !enabled {
		return nil, nil, ErrProxyMihomoDisabled
	}
	settings, err := GetProxyMihomoSettings(ctx)
	if err != nil {
		return nil, nil, err
	}
	if !settings.IsLocalController() {
		return nil, nil, ErrProxyMihomoDisabled
	}
	envelope, err := LocalMihomoSharedSecret(ctx, seedSecret)
	if err != nil {
		return nil, nil, err
	}
	localSecret, err := OpenLocalMihomoSharedSecret(envelope)
	if err != nil {
		return nil, nil, err
	}
	snapshot := &ProxyMihomoSnapshot{Settings: *settings, Epoch: LocalMihomoEpoch(*settings)}
	var stateOption Option
	if err := DB.WithContext(ctx).Session(&gorm.Session{Logger: logger.Discard}).
		Where(&Option{Key: proxyMihomoStateKey}).First(&stateOption).Error; err == nil {
		var state proxyMihomoState
		if common.UnmarshalJsonStr(stateOption.Value, &state) == nil && state.Generation > 0 {
			snapshot.Generation = state.Generation
		}
	}
	if DB.WithContext(ctx).Session(&gorm.Session{Logger: logger.Discard}).Where("enabled = ?", true).Order("id").Limit(2001).Find(&snapshot.Nodes).Error != nil || len(snapshot.Nodes) > 2000 ||
		DB.WithContext(ctx).Session(&gorm.Session{Logger: logger.Discard}).Where("node_id IS NOT NULL").Order("id").Limit(2001).Find(&snapshot.Proxies).Error != nil || len(snapshot.Proxies) > 2000 {
		clear(localSecret)
		return nil, nil, ErrProxyStorage
	}
	byNode := make(map[int]*ProxyNode, len(snapshot.Nodes))
	for i := range snapshot.Nodes {
		node := &snapshot.Nodes[i]
		// A node that a later import made unsupported stays in the snapshot and is
		// skipped on its own when the plan is built.
		if node.ListenerPort == nil || *node.ListenerPort < ProxyMihomoLocalPortBase || *node.ListenerPort > 65535 {
			clear(localSecret)
			return nil, nil, ErrProxyInvalid
		}
		byNode[node.Id] = node
	}
	if len(snapshot.Nodes) != len(snapshot.Proxies) {
		clear(localSecret)
		return nil, nil, ErrProxyConflict
	}
	// Check whether any proxy row needs one-time alignment (host, status or
	// derived password). In steady state this loop makes zero DB writes.
	needsAlign := false
	for i := range snapshot.Proxies {
		proxy := &snapshot.Proxies[i]
		if proxy.NodeId == nil || byNode[*proxy.NodeId] == nil || proxy.Protocol != "socks5" || proxy.Port != *byNode[*proxy.NodeId].ListenerPort || proxy.Username == "" {
			clear(localSecret)
			return nil, nil, ErrProxyConflict
		}
		username, password, credErr := LocalListenerCredentials(*proxy.NodeId, string(localSecret))
		if credErr != nil {
			clear(localSecret)
			return nil, nil, credErr
		}
		stored, openErr := proxy.OpenPassword()
		matches := openErr == nil && proxy.Username == username && string(stored) == password
		clear(stored)
		if !matches || proxy.Host != settings.ListenHost || proxy.Status != "active" {
			needsAlign = true
		}
	}
	if needsAlign {
		err = ProxyTransaction(ctx, func(tx *gorm.DB) error {
			for i := range snapshot.Proxies {
				proxy := &snapshot.Proxies[i]
				if err := ensureLocalListenerIdentity(tx, proxy, string(localSecret)); err != nil {
					return err
				}
				if proxy.Host != settings.ListenHost || proxy.Status != "active" {
					if tx.Model(proxy).Updates(map[string]any{"host": settings.ListenHost, "status": "active"}).Error != nil {
						return ErrProxyStorage
					}
					proxy.Host, proxy.Status = settings.ListenHost, "active"
				}
			}
			if tx.Model(&ProxyNode{}).Where("enabled = ?", true).Updates(map[string]any{"sync_status": "synced", "sync_error": ""}).Error != nil {
				return ErrProxyStorage
			}
			return nil
		})
		if err != nil {
			clear(localSecret)
			return nil, nil, err
		}
	}
	return snapshot, localSecret, nil
}

// CommitLocalMihomoReadiness verifies that the durable plan did not change
// while this replica pushed to its local sidecar, then records per-process
// readiness for this host only without mutating shared DB rows.
func CommitLocalMihomoReadiness(ctx context.Context, snapshot *ProxyMihomoSnapshot, ready []LocalListenerReady) error {
	if snapshot == nil || !snapshot.Settings.IsLocalController() || DB == nil {
		return ErrProxyInvalid
	}
	enabled, err := LocalMihomoEnabled(ctx)
	if err != nil {
		return err
	}
	if !enabled {
		ClearLocalMihomoReady()
		return ErrProxyMihomoDisabled
	}
	currentSettings, err := GetProxyMihomoSettings(ctx)
	if err != nil {
		return err
	}
	var currentGen int64
	var stateOption Option
	if err := DB.WithContext(ctx).Session(&gorm.Session{Logger: logger.Discard}).
		Where(&Option{Key: proxyMihomoStateKey}).First(&stateOption).Error; err == nil {
		var state proxyMihomoState
		if common.UnmarshalJsonStr(stateOption.Value, &state) == nil && state.Generation > 0 {
			currentGen = state.Generation
		}
	}
	var nodes []ProxyNode
	var proxies []Proxy
	if DB.WithContext(ctx).Session(&gorm.Session{Logger: logger.Discard}).Where("enabled = ?", true).Order("id").Limit(2001).Find(&nodes).Error != nil ||
		DB.WithContext(ctx).Session(&gorm.Session{Logger: logger.Discard}).Where("node_id IS NOT NULL").Order("id").Limit(2001).Find(&proxies).Error != nil {
		return ErrProxyStorage
	}
	conflict := currentGen != snapshot.Generation || *currentSettings != snapshot.Settings || len(nodes) != len(snapshot.Nodes) || len(proxies) != len(snapshot.Proxies)
	for i := range nodes {
		if conflict {
			break
		}
		before, current := snapshot.Nodes[i], nodes[i]
		if before.Id != current.Id || before.Config != current.Config || before.Supported != current.Supported ||
			before.Type != current.Type || before.Server != current.Server || before.Port != current.Port ||
			(before.ListenerPort == nil) != (current.ListenerPort == nil) || before.ListenerPort != nil && *before.ListenerPort != *current.ListenerPort {
			conflict = true
		}
	}
	for i := range proxies {
		if conflict {
			break
		}
		before, current := snapshot.Proxies[i], proxies[i]
		if before.Id != current.Id || before.Password != current.Password || before.Username != current.Username || before.Host != current.Host ||
			before.Port != current.Port || before.Protocol != current.Protocol ||
			(before.NodeId == nil) != (current.NodeId == nil) || before.NodeId != nil && *before.NodeId != *current.NodeId {
			conflict = true
		}
	}
	if conflict {
		ClearLocalMihomoReady()
		return ErrProxyConflict
	}
	epoch := LocalMihomoEpoch(*currentSettings)
	keep := make(map[int]bool, len(ready))
	for _, item := range ready {
		if item.NodeID <= 0 || item.Port < 1024 || item.Port > 65535 || item.CredentialHash == "" {
			return ErrProxyInvalid
		}
		keep[item.NodeID] = true
		MarkLocalMihomoReady(item.NodeID, epoch, item.CredentialHash, item.Port)
	}
	PruneLocalMihomoReady(keep)
	return nil
}
