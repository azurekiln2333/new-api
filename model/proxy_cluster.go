package model

import (
	"context"
	"errors"
	"maps"
	"math"
	"net"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/logger"
)

const (
	// ProxyEgressNodeDomainsKey stores the cluster node relay domain map
	// (node_name -> normalized https://host[:port]) outside ordinary options.
	ProxyEgressNodeDomainsKey = "internal.proxy_egress.node_domains"
	// ProxyEgressClusterSecretKey stores the sealed shared cluster secret used
	// by domain-mode node egress when NODE_RELAY_SECRET is not explicitly set.
	ProxyEgressClusterSecretKey     = "internal.proxy_egress.cluster_secret"
	proxyEgressClusterSecretPurpose = "options/" + ProxyEgressClusterSecretKey
)

// NormalizeNodeRelayDomain validates and normalizes an operator-supplied cluster
// node domain. An empty input clears the domain. Bare domains (for example
// "hk.example.com" or "hk.example.com:8443") are normalized to "https://...".
// Plain HTTP, userinfo, paths, queries, fragments and control characters are
// rejected.
func NormalizeNodeRelayDomain(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	if len(trimmed) > 2048 || strings.ContainsAny(trimmed, "\\?#%") || strings.ContainsFunc(trimmed, unicode.IsControl) {
		return "", ErrEgressInvalid
	}
	candidate := trimmed
	if strings.Contains(candidate, "://") {
		if !strings.HasPrefix(strings.ToLower(candidate), "https://") {
			return "", ErrEgressInvalid
		}
		candidate = "https://" + candidate[len("https://"):]
	} else {
		if strings.ContainsAny(candidate, "/@") {
			return "", ErrEgressInvalid
		}
		candidate = "https://" + candidate
	}
	parsed, err := url.Parse(candidate)
	if err != nil || parsed.Scheme != "https" || parsed.Hostname() == "" || parsed.User != nil ||
		parsed.Opaque != "" || (parsed.Path != "" && parsed.Path != "/") || parsed.RawQuery != "" || parsed.ForceQuery || parsed.Fragment != "" {
		return "", ErrEgressInvalid
	}
	if port := parsed.Port(); port != "" {
		value, err := strconv.Atoi(port)
		if err != nil || value < 1 || value > 65535 || strconv.Itoa(value) != port {
			return "", ErrEgressInvalid
		}
	}
	host := parsed.Hostname()
	if ip := net.ParseIP(host); ip != nil {
		if ip.IsUnspecified() {
			return "", ErrEgressInvalid
		}
	} else {
		if strings.HasPrefix(host, ".") || strings.HasSuffix(host, ".") || strings.Contains(host, "..") {
			return "", ErrEgressInvalid
		}
		for _, char := range host {
			if char > unicode.MaxASCII || !(char >= 'a' && char <= 'z' || char >= 'A' && char <= 'Z' || char >= '0' && char <= '9' || char == '.' || char == '-') {
				return "", ErrEgressInvalid
			}
		}
	}
	return "https://" + strings.ToLower(parsed.Host), nil
}

func loadNodeRelayDomainsTx(tx *gorm.DB) (map[string]string, error) {
	domains := make(map[string]string)
	if tx == nil {
		return domains, ErrProxyStorage
	}
	var options []Option
	if tx.Session(&gorm.Session{Logger: logger.Discard}).
		Where(map[string]any{"key": []string{ProxyEgressNodeDomainsKey}}).Find(&options).Error != nil {
		return nil, ErrProxyStorage
	}
	for _, option := range options {
		if option.Key != ProxyEgressNodeDomainsKey {
			return nil, ErrProxyStorage
		}
		if strings.TrimSpace(option.Value) == "" {
			return domains, nil
		}
		var stored map[string]string
		if common.UnmarshalJsonStr(option.Value, &stored) != nil {
			return nil, ErrProxyStorage
		}
		for nodeName, rawDomain := range stored {
			if strings.TrimSpace(nodeName) == "" || len(nodeName) > 128 {
				continue
			}
			normalized, err := NormalizeNodeRelayDomain(rawDomain)
			if err != nil || normalized == "" {
				continue
			}
			domains[nodeName] = normalized
		}
		return domains, nil
	}
	return domains, nil
}

// LoadNodeRelayDomains reads the configured cluster node relay domains.
func LoadNodeRelayDomains(ctx context.Context) (map[string]string, error) {
	if DB == nil {
		return nil, ErrProxyStorage
	}
	return loadNodeRelayDomainsTx(DB.WithContext(ctx))
}

func loadNodeRelayClusterSecretEnvelopeTx(tx *gorm.DB) (string, error) {
	if tx == nil {
		return "", ErrProxyStorage
	}
	var options []Option
	if tx.Session(&gorm.Session{Logger: logger.Discard}).
		Where(map[string]any{"key": []string{ProxyEgressClusterSecretKey}}).Find(&options).Error != nil {
		return "", ErrProxyStorage
	}
	for _, option := range options {
		if option.Key != ProxyEgressClusterSecretKey {
			return "", ErrProxyStorage
		}
		return option.Value, nil
	}
	return "", nil
}

func ensureNodeRelayClusterSecretTx(tx *gorm.DB) (string, error) {
	stored, err := loadNodeRelayClusterSecretEnvelopeTx(tx)
	if err != nil {
		return "", err
	}
	if stored != "" {
		secret, openErr := common.OpenSecret(stored, proxyEgressClusterSecretPurpose)
		valid := openErr == nil && len(secret) >= 32
		clear(secret)
		if !valid {
			return "", common.ErrSecretBoxInvalid
		}
		return stored, nil
	}
	plain, genErr := common.GenerateRandomCharsKey(48)
	if genErr != nil {
		return "", ErrProxyStorage
	}
	plainBytes := []byte(plain)
	envelope, sealErr := common.SealSecret(plainBytes, proxyEgressClusterSecretPurpose)
	clear(plainBytes)
	if sealErr != nil {
		return "", sealErr
	}
	if tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "key"}}, DoNothing: true}).
		Create(&Option{Key: ProxyEgressClusterSecretKey, Value: envelope}).Error != nil {
		return "", ErrProxyStorage
	}
	return loadNodeRelayClusterSecretEnvelopeTx(tx)
}

// OpenNodeRelayClusterSecret opens the sealed cluster relay secret envelope.
// Callers must clear the returned bytes after use.
func OpenNodeRelayClusterSecret(envelope string) ([]byte, error) {
	if envelope == "" {
		return nil, nil
	}
	secret, err := common.OpenSecret(envelope, proxyEgressClusterSecretPurpose)
	if err != nil {
		clear(secret)
		return nil, err
	}
	if len(secret) < 32 {
		clear(secret)
		return nil, common.ErrSecretBoxInvalid
	}
	return secret, nil
}

// SetEgressEndpointDomain binds or clears the dedicated HTTPS relay domain for
// a cluster_node egress endpoint and bumps SyncTopicEgress so every node reloads
// its trusted local snapshot within seconds.
func SetEgressEndpointDomain(ctx context.Context, endpointID int, rawDomain string, identity AuthSessionIdentity, audit AuditEventDraft) (string, error) {
	if endpointID <= 0 {
		return "", ErrEgressInvalid
	}
	normalized, err := NormalizeNodeRelayDomain(rawDomain)
	if err != nil {
		return "", err
	}
	err = egressTransaction(ctx, func(tx *gorm.DB) error {
		var endpoint EgressEndpoint
		if err := lockForUpdate(tx).First(&endpoint, endpointID).Error; err != nil {
			return err
		}
		if endpoint.Kind != EgressEndpointKindClusterNode {
			return ErrEgressInvalid
		}
		domains, err := loadNodeRelayDomainsTx(tx)
		if err != nil {
			return err
		}
		if normalized == "" {
			delete(domains, endpoint.SourceKey)
		} else {
			if _, err := ensureNodeRelayClusterSecretTx(tx); err != nil {
				return err
			}
			domains[endpoint.SourceKey] = normalized
		}
		encoded, err := common.Marshal(domains)
		if err != nil {
			return ErrProxyStorage
		}
		if tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "key"}}, DoUpdates: clause.AssignmentColumns([]string{"value"})}).
			Create(&Option{Key: ProxyEgressNodeDomainsKey, Value: string(encoded)}).Error != nil {
			return ErrProxyStorage
		}
		if bumpSyncTopic(tx, SyncTopicEgress) != nil {
			return ErrProxyStorage
		}
		return nil
	}, egressAuditContext{Identity: identity, Draft: audit})
	if err != nil {
		return "", err
	}
	return normalized, nil
}

// SetClusterLocalMihomoEnabled atomically switches per-instance managed mihomo
// mode on or off under the shared mihomo state lock, validates the live root
// session, records a durable audit event, aligns stable listener credentials
// without rotating passwords per replica, and bumps SyncTopicEgress so every
// node converges automatically.
func SetClusterLocalMihomoEnabled(ctx context.Context, enabled bool, identity AuthSessionIdentity, audit AuditEventDraft) error {
	if audit.EventId == "" {
		return ErrProxyInvalid
	}
	err := proxyMihomoTransaction(ctx, func(tx *gorm.DB, state *proxyMihomoState) error {
		if err := ValidateEgressRootSessionTx(tx, identity); err != nil {
			return ErrUserSessionInactive
		}
		if state.Lease != "" && state.LeaseUntil > time.Now().Unix() {
			return ErrProxyMihomoBusy
		}
		state.Lease, state.LeaseUntil = "", 0
		settings, err := loadProxyMihomoSettings(tx)
		if err != nil {
			return err
		}
		value := "false"
		if enabled {
			value = "true"
			settings.ControllerURL = ProxyMihomoLocalController
			settings.ListenHost = "127.0.0.1"
			settings.PortBase = ProxyMihomoLocalPortBase
			stored, readErr := readLocalMihomoSecret(tx)
			if readErr != nil {
				return readErr
			}
			if stored == "" {
				generated, genErr := common.GenerateRandomCharsKey(48)
				if genErr != nil {
					return ErrProxyStorage
				}
				stored, readErr = LocalMihomoSharedSecretInTx(tx, generated)
				clear([]byte(generated))
				if readErr != nil {
					return readErr
				}
			}
			localSecret, openErr := OpenLocalMihomoSharedSecret(stored)
			if openErr != nil {
				return openErr
			}
			defer clear(localSecret)
			var proxies []Proxy
			if lockForUpdate(tx).Where("node_id IS NOT NULL").Order("id").Limit(2001).Find(&proxies).Error != nil || len(proxies) > 2000 {
				return ErrProxyStorage
			}
			for i := range proxies {
				if err := ensureLocalListenerIdentity(tx, &proxies[i], string(localSecret)); err != nil {
					return err
				}
				if tx.Model(&proxies[i]).Updates(map[string]any{"host": settings.ListenHost, "status": "active"}).Error != nil {
					return ErrProxyStorage
				}
			}
			if tx.Model(&ProxyNode{}).Where("enabled = ?", true).Updates(map[string]any{"sync_status": "synced", "sync_error": ""}).Error != nil {
				return ErrProxyStorage
			}
		} else {
			if settings.IsLocalController() {
				settings.ControllerURL = ""
				if tx.Model(&ProxyNode{}).Where("enabled = ?", true).Updates(map[string]any{"sync_status": "pending", "sync_error": ""}).Error != nil ||
					tx.Model(&Proxy{}).Where("node_id IS NOT NULL").Update("status", "disabled").Error != nil {
					return ErrProxyStorage
				}
			}
		}
		if state.Generation == math.MaxInt64 {
			return ErrProxyStorage
		}
		state.Generation++
		state.ErrorClass = ""
		updates := map[string]string{
			ProxyMihomoLocalOptionKey:     value,
			"proxy.mihomo_controller_url": settings.ControllerURL,
			"proxy.mihomo_listen_host":    settings.ListenHost,
			"proxy.mihomo_port_base":      strconv.Itoa(settings.PortBase),
		}
		for key, itemValue := range updates {
			if tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "key"}}, DoUpdates: clause.AssignmentColumns([]string{"value"})}).
				Create(&Option{Key: key, Value: itemValue}).Error != nil {
				return ErrProxyStorage
			}
		}
		if _, err := EnqueueAuditEventTx(tx, audit); err != nil {
			return ErrProxyStorage
		}
		if bumpSyncTopic(tx, SyncTopicEgress) != nil {
			return ErrProxyStorage
		}
		return nil
	})
	if err != nil {
		if errors.Is(err, ErrEgressForbidden) {
			return ErrUserSessionInactive
		}
		return err
	}
	ClearLocalMihomoReady()
	return nil
}

// cloneNodeDomains returns a detached shallow copy of a domain map.
func cloneNodeDomains(domains map[string]string) map[string]string {
	if len(domains) == 0 {
		return map[string]string{}
	}
	return maps.Clone(domains)
}
