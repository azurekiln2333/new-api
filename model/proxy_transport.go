package model

import (
	"context"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// ReadyManagedProxy checks the exact listener credential which the caller owns.
// State, node and proxy follow the synchronization lock order; no I/O runs here.
func ReadyManagedProxy(ctx context.Context, expected *Proxy) error {
	if expected == nil || expected.Id <= 0 || expected.NodeId == nil || *expected.NodeId <= 0 {
		return ErrProxyInvalid
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return ProxyTransaction(ctx, func(tx *gorm.DB) error {
		var state Option
		if lockForUpdate(tx).Where(&Option{Key: proxyMihomoStateKey}).First(&state).Error != nil || state.Key != proxyMihomoStateKey {
			return ErrProxyStorage
		}
		var ownership proxyMihomoState
		if common.UnmarshalJsonStr(state.Value, &ownership) != nil || ownership.Generation < 1 || ownership.Lease != "" || ownership.LeaseUntil != 0 {
			return ErrProxyConflict
		}
		settings, err := loadProxyMihomoSettings(tx)
		if err != nil {
			return err
		}
		if !settings.Enabled() {
			return ErrProxyMihomoDisabled
		}
		var node ProxyNode
		if lockForUpdate(tx).First(&node, *expected.NodeId).Error != nil || !node.Enabled || !node.Supported || node.SyncStatus != "synced" || node.SyncError != "" || node.ListenerPort == nil {
			return ErrProxyConflict
		}
		var current Proxy
		if lockForUpdate(tx).First(&current, expected.Id).Error != nil {
			return ErrProxyConflict
		}
		if current.NodeId == nil || *current.NodeId != node.Id || current.Password != expected.Password || current.Protocol != expected.Protocol ||
			current.Host != expected.Host || current.Port != expected.Port || current.Username != expected.Username ||
			current.Status != "active" || current.IsExpired(time.Now().Unix()) || current.Host != settings.ListenHost || current.Port != *node.ListenerPort || current.Protocol != "socks5" {
			return ErrProxyConflict
		}
		if settings.IsLocalController() {
			// Local mode requires this process's own successful push. A shared row
			// marked synced by another replica is not proof that this host bound
			// the listener.
			password, openErr := current.OpenPassword()
			if openErr != nil {
				clear(password)
				return ErrProxyConflict
			}
			hash := LocalListenerCredentialHash(current.Username, string(password))
			clear(password)
			if !LocalMihomoNodeReady(node.Id, LocalMihomoEpoch(*settings), hash, current.Port) {
				return ErrProxyConflict
			}
		}
		return nil
	})
}
