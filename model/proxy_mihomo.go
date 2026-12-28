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
	// LocalSecretConfigured reports whether the deployment-wide listener secret
	// exists without revealing it. The address itself is projected through the
	// IsLocalController method so settings equality stays address-only.
	LocalSecretConfigured bool `json:"local_secret_configured"`
}

func (settings ProxyMihomoSettings) Enabled() bool { return settings.ControllerURL != "" }

// OpenProxyMihomoControllerSecret opens the stored controller secret for the
// local sync caller. The caller clears the returned bytes after use.
func OpenProxyMihomoControllerSecret(settings *ProxyMihomoSettings) ([]byte, error) {
	if settings == nil || settings.Secret == "" {
		return nil, ErrProxyInvalid
	}
	secret, err := common.OpenSecret(settings.Secret, "options/proxy.mihomo_secret")
	if err != nil || len(secret) == 0 || len(secret) > 8192 {
		clear(secret)
		return nil, ErrProxyInvalid
	}
	return secret, nil
}

type ProxyMihomoSettingsInput struct {
	ControllerURL *string `json:"controller_url"`
	Secret        *string `json:"secret"`
	ClearSecret   bool    `json:"clear_secret"`
	ListenHost    *string `json:"listen_host"`
	PortBase      *int    `json:"port_base"`
	// LocalSecret seeds the deployment-wide listener secret for local mode. It is
	// written once and is never echoed back.
	LocalSecret *string `json:"local_secret"`
	// LocalEnabled toggles root-owned proxy.mihomo_local_enabled together with
	// the settings change, so one proven request owns both.
	LocalEnabled *bool `json:"local_enabled"`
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
	return ProxyTransaction(ctx, func(tx *gorm.DB) error {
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

func loadProxyMihomoSettings(tx *gorm.DB) (*ProxyMihomoSettings, error) {
	settings := &ProxyMihomoSettings{ListenHost: "127.0.0.1", PortBase: 17890}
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
	applyLocalSettings(settings)
	if settings.IsLocalController() {
		stored, readErr := readLocalMihomoSecret(tx)
		if readErr != nil {
			return nil, readErr
		}
		settings.LocalSecretConfigured = stored != ""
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
		strings.ContainsFunc(settings.ControllerURL, unicode.IsControl) || (!settings.SecretConfigured && !settings.IsLocalController()) {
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
	var settings *ProxyMihomoSettings
	err := proxyMihomoTransaction(ctx, func(tx *gorm.DB, state *proxyMihomoState) error {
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
		applyLocalSettings(settings)
		if state.Generation == math.MaxInt64 {
			return ErrProxyStorage
		}
		state.Generation++
		ClearLocalMihomoReady()
		// Entering local mode requires the root switch; the shared listener secret
		// is seeded from the mode's own setting rather than the controller secret.
		if settings.IsLocalController() && input.LocalSecret != nil {
			if len(*input.LocalSecret) == 0 || len(*input.LocalSecret) > 8192 || strings.ContainsFunc(*input.LocalSecret, unicode.IsControl) {
				return ErrProxyInvalid
			}
			if _, seedErr := LocalMihomoSharedSecretInTx(tx, *input.LocalSecret); seedErr != nil {
				return seedErr
			}
		}
		if input.LocalEnabled != nil {
			// The switch is part of the same proven settings write. Turning it on
			// requires the exact loopback controller; turning it off drops this
			// process's readiness.
			if *input.LocalEnabled && !settings.IsLocalController() {
				return ErrProxyInvalid
			}
			value := "false"
			if *input.LocalEnabled {
				value = "true"
			}
			if tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "key"}}, DoUpdates: clause.AssignmentColumns([]string{"value"})}).
				Create(&Option{Key: ProxyMihomoLocalOptionKey, Value: value}).Error != nil {
				return ErrProxyStorage
			}
		}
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
		return nil
	})
	if err != nil {
		return nil, err
	}
	return settings, nil
}

// SetProxyNodeEnabledBatch enables or disables a set of nodes in one request.
// Each node is applied independently: one bad or unsupported node reports its
// own failure reason without rolling back the rest of the batch. Every enabled
// node that needs a listener keeps the same allocation and readiness rules as
// the single-node path, and successful nodes register their mihomo_node egress
// endpoint so a synced group can route to them.
func SetProxyNodeEnabledBatch(ctx context.Context, ids []int, enabled bool) (created []ProxyNode, failed map[int]string) {
	failed = map[int]string{}
	created = make([]ProxyNode, 0, len(ids))
	seen := make(map[int]bool, len(ids))
	for _, id := range ids {
		if id <= 0 {
			failed[id] = ErrProxyInvalid.Error()
			continue
		}
		if seen[id] {
			continue
		}
		seen[id] = true
		node, err := SetProxyNodeEnabled(ctx, id, enabled)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			err = ErrProxyNodeNotFound
		}
		if err != nil {
			failed[id] = err.Error()
			continue
		}
		if enabled {
			if _, _, regErr := RegisterEgressEndpoint(ctx, EgressEndpointKindMihomoNode, strconv.Itoa(node.Id)); regErr != nil {
				failed[id] = regErr.Error()
				continue
			}
		}
		created = append(created, *node)
	}
	return created, failed
}

// NodeSourceSubscriptionID returns the subscription a node came from, or 0.
func NodeSourceSubscriptionID(node *ProxyNode) int {
	if node == nil {
		return 0
	}
	return node.SubscriptionId
}

// SetProxyNodeEnabled toggles one node or group as an exit of its own. The
// fronts it dials through stay as they are; the engine plan adds them.
func SetProxyNodeEnabled(ctx context.Context, id int, enabled bool) (*ProxyNode, error) {
	var node ProxyNode
	err := proxyMihomoTransaction(ctx, func(tx *gorm.DB, state *proxyMihomoState) error {
		var err error
		node, err = setProxyNodeEnabledTx(tx, state, id, enabled)
		return err
	})
	if err != nil {
		return nil, err
	}
	return &node, nil
}

// ProxyPlanTransaction runs a change to stored nodes or groups that alters what
// the engines must run. It takes the plan state before any row, in the same
// order as enabling a node, and tells every instance to load the new plan.
func ProxyPlanTransaction(ctx context.Context, apply func(*gorm.DB) error) error {
	return proxyMihomoTransaction(ctx, func(tx *gorm.DB, state *proxyMihomoState) error {
		if err := apply(tx); err != nil {
			return err
		}
		if state.Generation == math.MaxInt64 || bumpSyncTopic(tx, SyncTopicEgress) != nil {
			return ErrProxyStorage
		}
		state.Generation++
		return nil
	})
}

func setProxyNodeEnabledTx(tx *gorm.DB, state *proxyMihomoState, id int, enabled bool) (ProxyNode, error) {
	var node ProxyNode
	if id <= 0 {
		return node, ErrProxyInvalid
	}
	if state.Lease != "" && state.LeaseUntil > time.Now().Unix() {
		return node, ErrProxyMihomoBusy
	}
	state.Lease, state.LeaseUntil = "", 0
	settings, err := loadProxyMihomoSettings(tx)
	if err != nil {
		return node, err
	}
	if enabled && !settings.Enabled() {
		return node, ErrProxyMihomoDisabled
	}
	if err := lockForUpdate(tx).First(&node, id).Error; err != nil {
		return node, err
	}
	if enabled && !node.Supported {
		return node, ErrProxyInvalid
	}
	var managed Proxy
	found := tx.Where("node_id = ?", id).First(&managed).Error
	if found != nil && !errors.Is(found, gorm.ErrRecordNotFound) {
		return node, ErrProxyStorage
	}
	if !enabled && found == nil {
		var references int64
		if tx.Model(&Proxy{}).Where("backup_proxy_id = ?", managed.Id).Count(&references).Error != nil {
			return node, ErrProxyStorage
		}
		if references > 0 {
			return node, ErrProxyInUse
		}
		if tx.Migrator().HasTable(&Account{}) {
			if tx.Model(&Account{}).Where("proxy_id = ?", managed.Id).Count(&references).Error != nil {
				return node, ErrProxyStorage
			}
			if references > 0 {
				return node, ErrProxyInUse
			}
		}
	}
	if enabled && node.ListenerPort == nil {
		var ports []int
		// Retain allocations on retired nodes too: an old suspended client
		// must never connect to a different node on a recycled port.
		if tx.Unscoped().Model(&ProxyNode{}).Where("listener_port IS NOT NULL").Pluck("listener_port", &ports).Error != nil {
			return node, ErrProxyStorage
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
			return node, ErrProxyInvalid
		}
	}
	if enabled && found != nil {
		// Local mode keeps one stable listener identity derived from the shared
		// sealed envelope; it never rotates the password on enable.
		var username, password string
		if settings.IsLocalController() {
			stored, readErr := readLocalMihomoSecret(tx)
			if readErr != nil {
				return node, readErr
			}
			if stored == "" {
				generated, genErr := common.GenerateRandomCharsKey(48)
				if genErr != nil {
					return node, ErrProxyStorage
				}
				stored, readErr = LocalMihomoSharedSecretInTx(tx, generated)
				clear([]byte(generated))
				if readErr != nil {
					return node, readErr
				}
			}
			secret, openErr := OpenLocalMihomoSharedSecret(stored)
			if openErr != nil {
				return node, openErr
			}
			var credErr error
			username, password, credErr = LocalListenerCredentials(node.Id, string(secret))
			clear(secret)
			if credErr != nil {
				return node, credErr
			}
		} else {
			var genErr error
			username = "node-" + strconv.Itoa(node.Id)
			password, genErr = common.GenerateRandomCharsKey(48)
			if genErr != nil {
				return node, ErrProxyStorage
			}
		}
		initialStatus := "disabled"
		if settings.IsLocalController() {
			initialStatus = "active"
		}
		name := "mihomo-node-" + strconv.Itoa(node.Id)
		proxy, err := CreateProxyTx(tx, ProxyInput{Name: &name, Protocol: common.GetPointer("socks5"), Host: &settings.ListenHost,
			Port: node.ListenerPort, Username: &username, Password: &password, Status: &initialStatus})
		if err != nil {
			return node, err
		}
		if tx.Model(proxy).Update("node_id", id).Error != nil {
			return node, ErrProxyStorage
		}
	} else if found == nil {
		if enabled {
			nextStatus := "disabled"
			if settings.IsLocalController() {
				nextStatus = "active"
			}
			if tx.Model(&managed).Updates(map[string]any{"host": settings.ListenHost, "port": *node.ListenerPort, "status": nextStatus}).Error != nil {
				return node, ErrProxyStorage
			}
			if settings.IsLocalController() {
				stored, readErr := readLocalMihomoSecret(tx)
				if readErr != nil {
					return node, readErr
				}
				if stored != "" {
					secret, openErr := OpenLocalMihomoSharedSecret(stored)
					if openErr != nil {
						return node, openErr
					}
					identityErr := ensureLocalListenerIdentity(tx, &managed, string(secret))
					clear(secret)
					if identityErr != nil {
						return node, identityErr
					}
				}
			}
		} else if tx.Model(&managed).Updates(map[string]any{"password": "", "name_key": nil, "node_id": nil, "status": "disabled"}).Error != nil || tx.Delete(&managed).Error != nil {
			return node, ErrProxyStorage
		}
	}
	node.Enabled, node.SyncError = enabled, ""
	node.SyncStatus = "disabled"
	if enabled {
		if settings.IsLocalController() {
			node.SyncStatus = "synced"
		} else {
			node.SyncStatus = "pending"
		}
	}
	node.UpdatedTime = time.Now().Unix()
	if state.Generation == math.MaxInt64 || tx.Save(&node).Error != nil {
		return node, ErrProxyStorage
	}
	state.Generation++
	if settings.IsLocalController() {
		if bumpSyncTopic(tx, SyncTopicEgress) != nil {
			return node, ErrProxyStorage
		}
	}
	if !enabled {
		ClearLocalMihomoNodeReady(id)
	}
	return node, nil
}

// ProxyMihomoSnapshot owns the exact configuration and encrypted node/proxy
// identities sent by one coordinator. Never serialize it into an API response.
type ProxyMihomoSnapshot struct {
	Settings   ProxyMihomoSettings `json:"-"`
	Generation int64               `json:"-"`
	Lease      string              `json:"-"`
	Epoch      string              `json:"-"`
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
			if settings.IsLocalController() {
				stored, readErr := readLocalMihomoSecret(tx)
				if readErr != nil {
					return readErr
				}
				secret, openErr := OpenLocalMihomoSharedSecret(stored)
				if openErr != nil {
					return openErr
				}
				identityErr := ensureLocalListenerIdentity(tx, proxy, string(secret))
				clear(secret)
				if identityErr != nil {
					return identityErr
				}
				proxy.Host, proxy.Status = settings.ListenHost, "disabled"
				if tx.Model(proxy).Update("status", proxy.Status).Error != nil {
					return ErrProxyStorage
				}
				continue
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

// LocalListenerReady is one listener this host proved bound for the exact plan
// and credential. The push reports them so the caller can mark readiness.
type LocalListenerReady struct {
	NodeID         int
	Port           int
	CredentialHash string
}

// FinishProxyMihomoLocalSync marks only the listeners this host verified. It
// runs inside the shared sync fence, so an interleaved settings change or node
// change is still reported as a conflict and nothing is marked ready.
func FinishProxyMihomoLocalSync(ctx context.Context, snapshot *ProxyMihomoSnapshot, ready []LocalListenerReady) error {
	if snapshot == nil || snapshot.Lease == "" || !snapshot.Settings.IsLocalController() {
		return ErrProxyInvalid
	}
	epoch := LocalMihomoEpoch(snapshot.Settings)
	conflict := false
	err := proxyMihomoTransaction(ctx, func(tx *gorm.DB, state *proxyMihomoState) error {
		if state.Lease != snapshot.Lease || state.LeaseUntil <= time.Now().Unix() {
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
		// An import or a new group choice during the sync moves the generation on.
		// The owner still releases its lease; its result counts as changed.
		conflict = state.Generation != snapshot.Generation || *settings != snapshot.Settings || len(nodes) != len(snapshot.Nodes) || len(proxies) != len(snapshot.Proxies)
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
			state.ErrorClass = "changed"
			if tx.Model(&ProxyNode{}).Where("enabled = ?", true).Updates(map[string]any{"sync_status": "failed", "sync_error": "changed"}).Error != nil ||
				tx.Model(&Proxy{}).Where("node_id IS NOT NULL").Update("status", "disabled").Error != nil {
				return ErrProxyStorage
			}
			return nil
		}
		state.ErrorClass = ""
		readyNodes := make(map[int]bool, len(ready))
		readyProxies := make(map[int]bool, len(ready))
		for _, item := range ready {
			if item.NodeID <= 0 || item.Port < 1024 || item.Port > 65535 || item.CredentialHash == "" {
				return ErrProxyInvalid
			}
			readyNodes[item.NodeID] = true
		}
		for i := range proxies {
			if proxies[i].NodeId != nil && readyNodes[*proxies[i].NodeId] {
				readyProxies[proxies[i].Id] = true
			}
		}
		if tx.Model(&ProxyNode{}).Where("enabled = ?", true).Updates(map[string]any{"sync_status": "pending", "sync_error": ""}).Error != nil {
			return ErrProxyStorage
		}
		for _, item := range ready {
			if tx.Model(&ProxyNode{}).Where("id = ? AND enabled = ?", item.NodeID, true).Updates(map[string]any{"sync_status": "synced", "sync_error": ""}).Error != nil {
				return ErrProxyStorage
			}
		}
		if tx.Model(&Proxy{}).Where("node_id IS NOT NULL").Update("status", "disabled").Error != nil {
			return ErrProxyStorage
		}
		for proxyID := range readyProxies {
			if tx.Model(&Proxy{}).Where("id = ?", proxyID).Update("status", "active").Error != nil {
				return ErrProxyStorage
			}
		}
		snapshot.Epoch = epoch
		return nil
	})
	if err != nil {
		return err
	}
	if conflict {
		ClearLocalMihomoReady()
		return ErrProxyConflict
	}
	keep := make(map[int]bool, len(ready))
	for _, item := range ready {
		keep[item.NodeID] = true
		MarkLocalMihomoReady(item.NodeID, epoch, item.CredentialHash, item.Port)
	}
	PruneLocalMihomoReady(keep)
	snapshot.Lease = ""
	return nil
}

func FinishProxyMihomoSync(ctx context.Context, snapshot *ProxyMihomoSnapshot, failureClass string) error {
	if snapshot == nil || snapshot.Lease == "" || !slices.Contains([]string{"", "configuration", "controller", "listener", "cancelled", "changed", "timeout", "dns", "tls", "network", "response", "unavailable"}, failureClass) {
		return ErrProxyInvalid
	}
	conflict := false
	err := proxyMihomoTransaction(ctx, func(tx *gorm.DB, state *proxyMihomoState) error {
		if state.Lease != snapshot.Lease || state.LeaseUntil <= time.Now().Unix() {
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
		// An import or a new group choice during the sync moves the generation on.
		// The owner still releases its lease; its result counts as changed.
		conflict = state.Generation != snapshot.Generation || *settings != snapshot.Settings || len(nodes) != len(snapshot.Nodes) || len(proxies) != len(snapshot.Proxies)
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
		if settings.IsLocalController() {
			// In local mode the shared rows stay disabled/pending until this process's
			// own push succeeds. FinishProxyMihomoLocalSync owns that transition so a
			// shared 'synced' written by another replica can never authorize traffic.
			if failureClass != "" {
				if tx.Model(&ProxyNode{}).Where("enabled = ?", true).Updates(map[string]any{"sync_status": "failed", "sync_error": failureClass}).Error != nil ||
					tx.Model(&Proxy{}).Where("node_id IS NOT NULL").Update("status", "disabled").Error != nil {
					return ErrProxyStorage
				}
				ClearLocalMihomoReady()
			}
			return nil
		}
		if tx.Model(&ProxyNode{}).Where("enabled = ?", true).Updates(map[string]any{"sync_status": status, "sync_error": failureClass}).Error != nil ||
			tx.Model(&Proxy{}).Where("node_id IS NOT NULL").Update("status", proxyStatus).Error != nil {
			return ErrProxyStorage
		}
		return nil
	})
	if err != nil {
		return err
	}
	if conflict {
		return ErrProxyConflict
	}
	return nil
}
