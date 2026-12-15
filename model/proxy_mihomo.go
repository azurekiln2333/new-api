package model

import (
	"context"
	"errors"
	"math"
	"net"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/QuantumNous/new-api/common"
	"github.com/tidwall/gjson"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/logger"
)

const proxyMihomoStateKey = "internal.proxy_mihomo.state_secret"

var (
	ErrProxyMihomoDisabled = errors.New("mihomo is not enabled")
	ErrProxyMihomoBusy     = errors.New("mihomo synchronization is already running")
	ErrProxyConflict       = errors.New("Proxy changed; reload and try again")
)

type ProxyMihomoSettings struct {
	ControllerURL    string `json:"controller_url"`
	Secret           string `json:"-"`
	SecretConfigured bool   `json:"secret_configured"`
	ListenHost       string `json:"listen_host"`
	PortBase         int    `json:"port_base"`
}

func (settings ProxyMihomoSettings) Enabled() bool { return settings.ControllerURL != "" }

type ProxyMihomoSettingsInput struct {
	ControllerURL *string `json:"controller_url"`
	Secret        *string `json:"secret"`
	ClearSecret   bool    `json:"clear_secret"`
	ListenHost    *string `json:"listen_host"`
	PortBase      *int    `json:"port_base"`
}

// One existing Option row serializes allocation, settings and sync ownership.
// No network work holds this row lock. Keep its lease out of ordinary JSON.
// Every sync rotates listener authentication before sending. Expired senders
// can be replaced without giving old configurations usable current credentials.
// Pending, failed and superseded listeners are unavailable to account routing.
type proxyMihomoState struct {
	Generation int64  `json:"generation"`
	Lease      string `json:"lease"`
	LeaseUntil int64  `json:"lease_until"`
	ErrorClass string `json:"error_class"`
}

func proxyMihomoTransaction(ctx context.Context, apply func(*gorm.DB, *proxyMihomoState) error) error {
	return ProxyManagementTransaction(ctx, func(tx *gorm.DB) error {
		if tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "key"}}, DoNothing: true}).
			Create(&Option{Key: proxyMihomoStateKey, Value: `{"generation":1,"lease":"","lease_until":0,"error_class":""}`}).Error != nil {
			return ErrProxyStorage
		}
		var option Option
		if lockForUpdate(tx).Where(&Option{Key: proxyMihomoStateKey}).First(&option).Error != nil {
			return ErrProxyStorage
		}
		var state proxyMihomoState
		if option.Key != proxyMihomoStateKey || len(option.Value) > 1024 || common.UnmarshalJsonStr(option.Value, &state) != nil || state.Generation < 1 ||
			(state.Lease == "") != (state.LeaseUntil == 0) || state.LeaseUntil < 0 || state.LeaseUntil > 253402300799 ||
			state.Lease != "" && (len(state.Lease) != 48 || strings.ContainsFunc(state.Lease, func(character rune) bool {
				return !strings.ContainsRune("0123456789abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ", character)
			})) || !slices.Contains([]string{"", "configuration", "controller", "listener", "cancelled", "changed", "timeout", "dns", "tls", "network", "response", "unavailable"}, state.ErrorClass) {
			return ErrProxyStorage
		}
		seen := make(map[string]bool, 4)
		valid := true
		gjson.Parse(option.Value).ForEach(func(key, value gjson.Result) bool {
			name := key.String()
			if seen[name] || !slices.Contains([]string{"generation", "lease", "lease_until", "error_class"}, name) ||
				(name == "generation" || name == "lease_until") && value.Type != gjson.Number ||
				(name == "lease" || name == "error_class") && value.Type != gjson.String {
				valid = false
				return false
			}
			seen[name] = true
			return true
		})
		if !valid || len(seen) != 4 {
			return ErrProxyStorage
		}
		if err := apply(tx, &state); err != nil {
			return err
		}
		encoded, err := common.Marshal(state)
		if err != nil || tx.Model(&option).Update("value", string(encoded)).Error != nil {
			return ErrProxyStorage
		}
		return nil
	})
}

// authorizeProxyBrowserMutationTx rechecks the proof-bearing browser session
// and root role inside the business transaction, so a revocation between the
// HTTP check and the commit cannot still write rows or their audit event.
func authorizeProxyBrowserMutationTx(tx *gorm.DB, identity AuthSessionIdentity) error {
	if identity.UserID <= 0 {
		return ErrProxyInvalid
	}
	if _, personalToken := ParseAccessTokenSessionID(identity.SessionID); personalToken {
		return ErrUserSessionInactive
	}
	if err := ValidateAuthSessionWithTx(tx, identity); err != nil {
		return ErrUserSessionInactive
	}
	var actor User
	if tx.Select("id", "role").First(&actor, identity.UserID).Error != nil || actor.Role != common.RoleRootUser {
		return ErrUserSessionInactive
	}
	return nil
}

func loadProxyMihomoSettings(tx *gorm.DB) (*ProxyMihomoSettings, error) {
	settings := &ProxyMihomoSettings{ListenHost: "mihomo", PortBase: 17890}
	var options []Option
	if tx.Session(&gorm.Session{Logger: logger.Discard}).Where(map[string]any{"key": []string{
		"proxy.mihomo_controller_url", "proxy.mihomo_secret", "proxy.mihomo_listen_host", "proxy.mihomo_port_base",
	}}).Find(&options).Error != nil {
		return nil, ErrProxyStorage
	}
	for _, option := range options {
		switch option.Key {
		case "proxy.mihomo_controller_url":
			settings.ControllerURL = option.Value
		case "proxy.mihomo_secret":
			settings.Secret, settings.SecretConfigured = option.Value, option.Value != ""
		case "proxy.mihomo_listen_host":
			settings.ListenHost = option.Value
		case "proxy.mihomo_port_base":
			var err error
			settings.PortBase, err = strconv.Atoi(option.Value)
			if err != nil {
				return nil, ErrProxyInvalid
			}
		default:
			// A SQL-equivalent alias is not an absent canonical configuration.
			return nil, ErrProxyStorage
		}
	}
	if settings.Secret != "" {
		secret, err := common.OpenSecret(settings.Secret, "options/proxy.mihomo_secret")
		valid := err == nil && len(secret) > 0 && len(secret) <= 8192 && !strings.ContainsFunc(string(secret), unicode.IsControl)
		clear(secret)
		if !valid {
			return nil, common.ErrSecretBoxInvalid
		}
	}
	if err := validateProxyMihomoSettings(*settings); err != nil {
		return nil, err
	}
	return settings, nil
}

func validateProxyMihomoSettings(settings ProxyMihomoSettings) error {
	if !validProxyHost(settings.ListenHost) || settings.PortBase < 1024 || settings.PortBase > 65535 {
		return ErrProxyInvalid
	}
	if !settings.Enabled() {
		return nil
	}
	address, err := url.Parse(settings.ControllerURL)
	if err != nil || len(settings.ControllerURL) > 2048 || address.Hostname() == "" || address.User != nil ||
		address.RawQuery != "" || address.ForceQuery || address.Fragment != "" || address.Opaque != "" ||
		address.Path != "" && address.Path != "/" || strings.ContainsRune(settings.ControllerURL, '\\') ||
		strings.ContainsFunc(settings.ControllerURL, unicode.IsControl) || !settings.SecretConfigured {
		return ErrProxyInvalid
	}
	if port := address.Port(); port != "" {
		value, err := strconv.Atoi(port)
		if err != nil || value < 1 || value > 65535 {
			return ErrProxyInvalid
		}
	}
	if address.Scheme == "https" {
		return nil
	}
	// HTTP is reserved for explicit local/private sidecars. Public remote
	// controllers must authenticate over verified TLS.
	ip := net.ParseIP(address.Hostname())
	if address.Scheme != "http" || address.Hostname() != "mihomo" && address.Hostname() != "localhost" &&
		(ip == nil || !ip.IsPrivate() && !ip.IsLoopback()) {
		return ErrProxyInvalid
	}
	return nil
}

func GetProxyMihomoSettings(ctx context.Context) (*ProxyMihomoSettings, error) {
	if DB == nil {
		return nil, ErrProxyStorage
	}
	return loadProxyMihomoSettings(DB.WithContext(ctx))
}

func UpdateProxyMihomoSettings(ctx context.Context, input ProxyMihomoSettingsInput) (*ProxyMihomoSettings, error) {
	return updateProxyMihomoSettings(ctx, input, nil, nil)
}

// UpdateProxyMihomoSettingsWithAudit commits the settings change and its audit
// event in one transaction. The callback renders the draft from the committed
// settings, so the audit describes exactly what was stored.
func UpdateProxyMihomoSettingsWithAudit(ctx context.Context, identity AuthSessionIdentity, input ProxyMihomoSettingsInput, audit func(*ProxyMihomoSettings) AuditEventDraft) (*ProxyMihomoSettings, error) {
	if audit == nil {
		return nil, ErrProxyInvalid
	}
	return updateProxyMihomoSettings(ctx, input, identity, audit)
}

func updateProxyMihomoSettings(ctx context.Context, input ProxyMihomoSettingsInput, identity AuthSessionIdentity, audit func(*ProxyMihomoSettings) AuditEventDraft) (*ProxyMihomoSettings, error) {
	var settings *ProxyMihomoSettings
	err := proxyMihomoTransaction(ctx, func(tx *gorm.DB, state *proxyMihomoState) error {
		if audit != nil {
			if err := authorizeProxyBrowserMutationTx(tx, identity); err != nil {
				return err
			}
		}
		if state.Lease != "" && state.LeaseUntil > time.Now().Unix() {
			return ErrProxyMihomoBusy
		}
		state.Lease, state.LeaseUntil = "", 0
		var err error
		settings, err = loadProxyMihomoSettings(tx)
		if err != nil {
			return err
		}
		if input.ControllerURL != nil {
			settings.ControllerURL = strings.TrimSpace(*input.ControllerURL)
		}
		if input.ListenHost != nil {
			settings.ListenHost = strings.TrimSpace(*input.ListenHost)
		}
		if input.PortBase != nil {
			settings.PortBase = *input.PortBase
		}
		if input.ClearSecret {
			settings.Secret, settings.SecretConfigured = "", false
		} else if input.Secret != nil && *input.Secret != "" {
			if len(*input.Secret) > 8192 || strings.ContainsFunc(*input.Secret, unicode.IsControl) {
				return ErrProxyInvalid
			}
			plain := []byte(*input.Secret)
			defer clear(plain)
			settings.Secret, err = common.SealSecret(plain, "options/proxy.mihomo_secret")
			if err != nil {
				return err
			}
			settings.SecretConfigured = true
		}
		if err := validateProxyMihomoSettings(*settings); err != nil {
			return err
		}
		if state.Generation == math.MaxInt64 {
			return ErrProxyStorage
		}
		state.Generation++
		for key, value := range map[string]string{
			"proxy.mihomo_controller_url": settings.ControllerURL, "proxy.mihomo_secret": settings.Secret,
			"proxy.mihomo_listen_host": settings.ListenHost, "proxy.mihomo_port_base": strconv.Itoa(settings.PortBase),
		} {
			if tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "key"}}, DoUpdates: clause.AssignmentColumns([]string{"value"})}).Create(&Option{Key: key, Value: value}).Error != nil {
				return ErrProxyStorage
			}
		}
		if tx.Model(&ProxyNode{}).Where("enabled = ?", true).Updates(map[string]any{"sync_status": "pending", "sync_error": ""}).Error != nil ||
			tx.Model(&Proxy{}).Where("node_id IS NOT NULL").Updates(map[string]any{"host": settings.ListenHost, "status": "disabled"}).Error != nil {
			return ErrProxyStorage
		}
		if audit != nil {
			draft := audit(settings)
			if draft.EventId == "" {
				return ErrProxyInvalid
			}
			if _, err := EnqueueAuditEventTx(tx, draft); err != nil {
				return ErrProxyStorage
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return settings, nil
}

func SetProxyNodeEnabled(ctx context.Context, id int, enabled bool) (*ProxyNode, error) {
	return setProxyNodeEnabled(ctx, id, enabled, nil, nil)
}

// SetProxyNodeEnabledWithAudit commits the node toggle (and its listener/port
// side effects) together with its audit event in one transaction.
func SetProxyNodeEnabledWithAudit(ctx context.Context, identity AuthSessionIdentity, id int, enabled bool, audit func(*ProxyNode) AuditEventDraft) (*ProxyNode, error) {
	if audit == nil {
		return nil, ErrProxyInvalid
	}
	return setProxyNodeEnabled(ctx, id, enabled, identity, audit)
}

func setProxyNodeEnabled(ctx context.Context, id int, enabled bool, identity AuthSessionIdentity, audit func(*ProxyNode) AuditEventDraft) (*ProxyNode, error) {
	if id <= 0 {
		return nil, ErrProxyInvalid
	}
	var node ProxyNode
	err := proxyMihomoTransaction(ctx, func(tx *gorm.DB, state *proxyMihomoState) error {
		if audit != nil {
			if err := authorizeProxyBrowserMutationTx(tx, identity); err != nil {
				return err
			}
		}
		if state.Lease != "" && state.LeaseUntil > time.Now().Unix() {
			return ErrProxyMihomoBusy
		}
		state.Lease, state.LeaseUntil = "", 0
		settings, err := loadProxyMihomoSettings(tx)
		if err != nil {
			return err
		}
		if enabled && !settings.Enabled() {
			return ErrProxyMihomoDisabled
		}
		if err := lockForUpdate(tx).First(&node, id).Error; err != nil {
			return err
		}
		if enabled && !node.Supported {
			return ErrProxyInvalid
		}
		var managed Proxy
		found := tx.Where("node_id = ?", id).First(&managed).Error
		if found != nil && !errors.Is(found, gorm.ErrRecordNotFound) {
			return ErrProxyStorage
		}
		if !enabled && found == nil {
			var references int64
			if tx.Model(&Proxy{}).Where("backup_proxy_id = ?", managed.Id).Count(&references).Error != nil {
				return ErrProxyStorage
			}
			if references > 0 {
				return ErrProxyInUse
			}
			if tx.Migrator().HasTable(&Account{}) {
				if tx.Model(&Account{}).Where("proxy_id = ?", managed.Id).Count(&references).Error != nil {
					return ErrProxyStorage
				}
				if references > 0 {
					return ErrProxyInUse
				}
			}
		}
		if enabled && node.ListenerPort == nil {
			var ports []int
			// Retain allocations on retired nodes too: an old suspended client
			// must never connect to a different node on a recycled port.
			if tx.Unscoped().Model(&ProxyNode{}).Where("listener_port IS NOT NULL").Pluck("listener_port", &ports).Error != nil {
				return ErrProxyStorage
			}
			used := make(map[int]bool, len(ports))
			for _, port := range ports {
				used[port] = true
			}
			for port := settings.PortBase; port <= 65535; port++ {
				if !used[port] {
					node.ListenerPort = &port
					break
				}
			}
			if node.ListenerPort == nil {
				return ErrProxyInvalid
			}
		}
		if enabled && found != nil {
			password, err := common.GenerateRandomCharsKey(48)
			if err != nil {
				return ErrProxyStorage
			}
			name := "mihomo-node-" + strconv.Itoa(node.Id)
			proxy, err := CreateProxyTx(tx, ProxyInput{Name: &name, Protocol: common.GetPointer("socks5"), Host: &settings.ListenHost,
				Port: node.ListenerPort, Username: common.GetPointer("node-" + strconv.Itoa(node.Id)), Password: &password, Status: common.GetPointer("disabled")})
			if err != nil {
				return err
			}
			if tx.Model(proxy).Update("node_id", id).Error != nil {
				return ErrProxyStorage
			}
		} else if found == nil {
			if enabled {
				if tx.Model(&managed).Updates(map[string]any{"host": settings.ListenHost, "port": *node.ListenerPort, "status": "disabled"}).Error != nil {
					return ErrProxyStorage
				}
			} else if tx.Model(&managed).Updates(map[string]any{"password": "", "name_key": nil, "node_id": nil, "status": "disabled"}).Error != nil || tx.Delete(&managed).Error != nil {
				return ErrProxyStorage
			}
		}
		node.Enabled, node.SyncError = enabled, ""
		node.SyncStatus = "disabled"
		if enabled {
			node.SyncStatus = "pending"
		}
		node.UpdatedTime = time.Now().Unix()
		if state.Generation == math.MaxInt64 || tx.Save(&node).Error != nil {
			return ErrProxyStorage
		}
		state.Generation++
		if audit != nil {
			draft := audit(&node)
			if draft.EventId == "" {
				return ErrProxyInvalid
			}
			if _, err := EnqueueAuditEventTx(tx, draft); err != nil {
				return ErrProxyStorage
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &node, nil
}

// ProxyMihomoSnapshot owns the exact configuration and encrypted node/proxy
// identities sent by one coordinator. Never serialize it into an API response.
type ProxyMihomoSnapshot struct {
	Settings   ProxyMihomoSettings `json:"-"`
	Generation int64               `json:"-"`
	Lease      string              `json:"-"`
	Nodes      []ProxyNode         `json:"-"`
	Proxies    []Proxy             `json:"-"`
}

func BeginProxyMihomoSync(ctx context.Context) (*ProxyMihomoSnapshot, error) {
	settings, err := GetProxyMihomoSettings(ctx)
	if err != nil {
		return nil, err
	}
	if !settings.Enabled() {
		return &ProxyMihomoSnapshot{Settings: *settings}, nil
	}
	snapshot := &ProxyMihomoSnapshot{}
	err = proxyMihomoTransaction(ctx, func(tx *gorm.DB, state *proxyMihomoState) error {
		if state.Lease != "" && state.LeaseUntil > time.Now().Unix() {
			return ErrProxyMihomoBusy
		}
		state.Lease, state.LeaseUntil = "", 0
		settings, err := loadProxyMihomoSettings(tx)
		if err != nil {
			return err
		}
		snapshot.Settings = *settings
		if !settings.Enabled() {
			return nil
		}
		if lockForUpdate(tx).Where("enabled = ?", true).Order("id").Limit(2001).Find(&snapshot.Nodes).Error != nil || len(snapshot.Nodes) > 2000 ||
			lockForUpdate(tx).Where("node_id IS NOT NULL").Order("id").Limit(2001).Find(&snapshot.Proxies).Error != nil || len(snapshot.Proxies) > 2000 {
			return ErrProxyStorage
		}
		if state.Generation == math.MaxInt64 {
			return ErrProxyStorage
		}
		state.Generation++
		byNode := make(map[int]*ProxyNode, len(snapshot.Nodes))
		for i := range snapshot.Nodes {
			node := &snapshot.Nodes[i]
			if !node.Supported || node.ListenerPort == nil || *node.ListenerPort < 1024 || *node.ListenerPort > 65535 {
				return ErrProxyInvalid
			}
			byNode[node.Id] = node
		}
		if len(snapshot.Nodes) != len(snapshot.Proxies) {
			return ErrProxyConflict
		}
		for i := range snapshot.Proxies {
			proxy := &snapshot.Proxies[i]
			if proxy.NodeId == nil || byNode[*proxy.NodeId] == nil || proxy.Protocol != "socks5" || proxy.Port != *byNode[*proxy.NodeId].ListenerPort || proxy.Username == "" {
				return ErrProxyConflict
			}
			password, err := common.GenerateRandomCharsKey(48)
			if err != nil {
				return ErrProxyStorage
			}
			plain := []byte(password)
			proxy.Password, err = common.SealSecret(plain, "proxies/password/"+strconv.Itoa(proxy.Id))
			clear(plain)
			if err != nil {
				return err
			}
			proxy.Host, proxy.Status = settings.ListenHost, "disabled"
			if tx.Model(proxy).Updates(map[string]any{"password": proxy.Password, "host": proxy.Host, "status": proxy.Status}).Error != nil {
				return ErrProxyStorage
			}
		}
		lease, err := common.GenerateRandomCharsKey(48)
		if err != nil {
			return ErrProxyStorage
		}
		state.Lease, state.LeaseUntil = lease, time.Now().Add(45*time.Second).Unix()
		snapshot.Generation, snapshot.Lease = state.Generation, lease
		if tx.Model(&ProxyNode{}).Where("enabled = ?", true).Updates(map[string]any{"sync_status": "pending", "sync_error": ""}).Error != nil ||
			tx.Model(&Proxy{}).Where("node_id IS NOT NULL").Update("status", "disabled").Error != nil {
			return ErrProxyStorage
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return snapshot, nil
}

func FinishProxyMihomoSync(ctx context.Context, snapshot *ProxyMihomoSnapshot, failureClass string) error {
	_, err := finishProxyMihomoSync(ctx, snapshot, failureClass, nil, nil)
	return err
}

// FinishProxyMihomoSyncWithAudit releases the sync lease, publishes the node and
// proxy terminal state and enqueues the audit event in one transaction. An
// audit failure rolls everything back, so the lease stays owned and the nodes
// stay pending for a retry. status is empty when the snapshot was already
// superseded (conflict); the caller still receives ErrProxyConflict.
func FinishProxyMihomoSyncWithAudit(ctx context.Context, snapshot *ProxyMihomoSnapshot, failureClass string, identity AuthSessionIdentity, audit func(status string) AuditEventDraft) (string, error) {
	if audit == nil {
		return "", ErrProxyInvalid
	}
	return finishProxyMihomoSync(ctx, snapshot, failureClass, identity, audit)
}

func finishProxyMihomoSync(ctx context.Context, snapshot *ProxyMihomoSnapshot, failureClass string, identity AuthSessionIdentity, audit func(status string) AuditEventDraft) (string, error) {
	if snapshot == nil || snapshot.Lease == "" || !slices.Contains([]string{"", "configuration", "controller", "listener", "cancelled", "changed", "timeout", "dns", "tls", "network", "response", "unavailable"}, failureClass) {
		return "", ErrProxyInvalid
	}
	conflict := false
	committedStatus := ""
	err := proxyMihomoTransaction(ctx, func(tx *gorm.DB, state *proxyMihomoState) error {
		if audit != nil {
			if err := authorizeProxyBrowserMutationTx(tx, identity); err != nil {
				return err
			}
		}
		// Expiry permits a takeover; the locked lease and generation identify
		// whether one actually happened while the listener checks ran.
		if state.Lease != snapshot.Lease || state.Generation != snapshot.Generation {
			return ErrProxyConflict
		}
		state.Lease, state.LeaseUntil = "", 0
		settings, err := loadProxyMihomoSettings(tx)
		if err != nil {
			return err
		}
		var nodes []ProxyNode
		var proxies []Proxy
		if lockForUpdate(tx).Where("enabled = ?", true).Order("id").Limit(2001).Find(&nodes).Error != nil ||
			lockForUpdate(tx).Where("node_id IS NOT NULL").Order("id").Limit(2001).Find(&proxies).Error != nil {
			return ErrProxyStorage
		}
		conflict = *settings != snapshot.Settings || len(nodes) != len(snapshot.Nodes) || len(proxies) != len(snapshot.Proxies)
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
				before.Port != current.Port || before.Protocol != current.Protocol || before.ExpiresAt != current.ExpiresAt ||
				(before.NodeId == nil) != (current.NodeId == nil) || before.NodeId != nil && *before.NodeId != *current.NodeId {
				conflict = true
			}
		}
		if conflict {
			failureClass = "changed"
		}
		status, proxyStatus := "synced", "active"
		if failureClass != "" {
			status, proxyStatus = "failed", "disabled"
		}
		state.ErrorClass = failureClass
		if tx.Model(&ProxyNode{}).Where("enabled = ?", true).Updates(map[string]any{"sync_status": status, "sync_error": failureClass}).Error != nil ||
			tx.Model(&Proxy{}).Where("node_id IS NOT NULL").Update("status", proxyStatus).Error != nil {
			return ErrProxyStorage
		}
		if audit != nil {
			draft := audit(status)
			if draft.EventId == "" {
				return ErrProxyInvalid
			}
			if _, err := EnqueueAuditEventTx(tx, draft); err != nil {
				return ErrProxyStorage
			}
		}
		committedStatus = status
		return nil
	})
	if err != nil {
		return "", err
	}
	if conflict {
		return "", ErrProxyConflict
	}
	return committedStatus, nil
}
