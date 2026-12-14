// Clash proxy-node storage adapted from github.com/Wei-Shaw/sub2api.
// Copyright (c) 2026 Wesley Liddick
// SPDX-License-Identifier: LGPL-3.0-or-later
package model

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

var ErrProxyNodeNotFound = errors.New("Proxy node was not found")

// Config is a sealed copy of the complete Clash proxy mapping, including UUID,
// cipher password, plugin options and transport paths. The plaintext value is
// never serialized by the model.
type ProxyNode struct {
	Id                int            `gorm:"primaryKey" json:"id"`
	SubscriptionId    int            `gorm:"not null;uniqueIndex:ux_proxy_node_subscription_name,priority:1;index" json:"subscription_id"`
	Name              string         `gorm:"type:varchar(255);not null" json:"name"`
	NameKey           string         `gorm:"type:char(64);not null;uniqueIndex:ux_proxy_node_subscription_name,priority:2" json:"-"`
	Type              string         `gorm:"type:varchar(32);not null;index" json:"type"`
	Server            string         `gorm:"type:varchar(255);not null" json:"server"`
	Port              int            `json:"port"`
	Config            string         `gorm:"type:text;not null" json:"-"`
	Supported         bool           `gorm:"not null" json:"supported"`
	UnsupportedReason string         `gorm:"type:varchar(255)" json:"unsupported_reason"`
	ListenerPort      *int           `json:"listener_port"`
	Enabled           bool           `gorm:"not null;index" json:"enabled"`
	SyncStatus        string         `gorm:"type:varchar(24)" json:"sync_status"`
	SyncError         string         `gorm:"type:varchar(64)" json:"sync_error"`
	CreatedTime       int64          `json:"created_time"`
	UpdatedTime       int64          `json:"updated_time"`
	DeletedAt         gorm.DeletedAt `gorm:"index" json:"-"`
}

type ProxyNodeInput struct {
	SubscriptionId    int
	Name              string
	Type              string
	Server            string
	Port              int
	Config            []byte
	Supported         bool
	UnsupportedReason string
}

func (node *ProxyNode) OpenConfig() ([]byte, error) {
	if node.Id <= 0 {
		return nil, common.ErrSecretBoxInvalid
	}
	return common.OpenSecret(node.Config, "proxy_nodes/config/"+strconv.Itoa(node.Id))
}

func proxyNodeNameKey(name string) string {
	digest := sha256.Sum256([]byte(name))
	return hex.EncodeToString(digest[:])
}

func UpsertProxyNode(ctx context.Context, input ProxyNodeInput) (*ProxyNode, bool, error) {
	var node *ProxyNode
	var created bool
	err := ProxyTransaction(ctx, func(tx *gorm.DB) error {
		var err error
		node, created, err = UpsertProxyNodeTx(tx, input)
		return err
	})
	if err != nil {
		return nil, false, err
	}
	return node, created, nil
}

// UpsertProxyNodeTx lets one subscription import commit its entire inventory,
// groups and sealed source in one short transaction. It performs no network I/O.
func UpsertProxyNodeTx(tx *gorm.DB, input ProxyNodeInput) (*ProxyNode, bool, error) {
	if tx == nil {
		return nil, false, ErrProxyStorage
	}
	tx = tx.Session(&gorm.Session{Logger: logger.Discard})
	if err := validateProxyNodeInput(input); err != nil {
		return nil, false, err
	}
	if _, err := common.SealSecret(nil, "proxy_nodes/configuration-check"); err != nil {
		return nil, false, err
	}
	var subscription ProxySubscription
	if err := lockForUpdate(tx).First(&subscription, input.SubscriptionId).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, false, ErrProxyInvalid
		}
		return nil, false, ErrProxyStorage
	}
	var node ProxyNode
	created := false
	err := lockForUpdate(tx).Where("subscription_id = ? AND name_key = ?", input.SubscriptionId, proxyNodeNameKey(input.Name)).First(&node).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		node = ProxyNode{
			SubscriptionId: input.SubscriptionId, Name: input.Name, NameKey: proxyNodeNameKey(input.Name),
			Type: input.Type, Server: input.Server, Port: input.Port, Config: "", Supported: input.Supported,
			SyncStatus: "disabled", CreatedTime: time.Now().Unix(),
		}
		if tx.Create(&node).Error != nil {
			return nil, false, ErrProxyStorage
		}
		created = true
	} else if err != nil {
		return nil, false, ErrProxyStorage
	}
	config, err := common.SealSecret(input.Config, "proxy_nodes/config/"+strconv.Itoa(node.Id))
	if err != nil {
		return nil, false, err
	}
	node.Name, node.Type, node.Server, node.Port = input.Name, input.Type, input.Server, input.Port
	node.Config, node.Supported, node.UnsupportedReason = config, input.Supported, input.UnsupportedReason
	if node.Enabled {
		node.SyncStatus, node.SyncError = "pending", ""
		if tx.Model(&Proxy{}).Where("node_id = ?", node.Id).Update("status", "disabled").Error != nil {
			return nil, false, ErrProxyStorage
		}
	}
	node.UpdatedTime = time.Now().Unix()
	if tx.Save(&node).Error != nil {
		return nil, false, ErrProxyStorage
	}
	if err := refreshProxySubscriptionNodeCount(tx, input.SubscriptionId); err != nil {
		return nil, false, err
	}
	return &node, created, nil
}

func validateProxyNodeInput(input ProxyNodeInput) error {
	if input.SubscriptionId <= 0 || input.Name == "" || !utf8.ValidString(input.Name) || utf8.RuneCountInString(input.Name) > 255 || strings.ContainsRune(input.Name, '\x00') ||
		input.Type == "" || len(input.Type) > 32 || !utf8.ValidString(input.Type) || strings.ContainsFunc(input.Type, unicode.IsControl) ||
		(input.Server != "" && !validProxyHost(input.Server)) || input.Port < 0 || input.Port > 65535 ||
		(input.Supported && (input.Server == "" || input.Port == 0)) || len(input.Config) == 0 || len(input.Config) > 40000 ||
		len(input.UnsupportedReason) > 255 || !utf8.ValidString(input.UnsupportedReason) || strings.ContainsFunc(input.UnsupportedReason, unicode.IsControl) {
		return ErrProxyInvalid
	}
	var config map[string]common.RawMessage
	if common.GetJsonType(common.RawMessage(input.Config)) != "object" || common.Unmarshal(input.Config, &config) != nil || config == nil {
		return ErrProxyInvalid
	}
	return nil
}

func GetProxyNode(ctx context.Context, id int) (*ProxyNode, error) {
	if id <= 0 {
		return nil, ErrProxyInvalid
	}
	if DB == nil {
		return nil, ErrProxyStorage
	}
	var node ProxyNode
	err := DB.WithContext(ctx).Session(&gorm.Session{Logger: logger.Discard}).First(&node, id).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrProxyNodeNotFound
	}
	if err != nil {
		return nil, ErrProxyStorage
	}
	return &node, nil
}

func ListProxyNodes(ctx context.Context, subscriptionId, offset, limit int) ([]ProxyNode, int64, error) {
	if subscriptionId < 0 {
		return nil, 0, ErrProxyInvalid
	}
	if DB == nil {
		return nil, 0, ErrProxyStorage
	}
	query := DB.WithContext(ctx).Session(&gorm.Session{Logger: logger.Discard}).Model(&ProxyNode{})
	if subscriptionId > 0 {
		query = query.Where("subscription_id = ?", subscriptionId)
	}
	var total int64
	if query.Count(&total).Error != nil {
		return nil, 0, ErrProxyStorage
	}
	rows := make([]ProxyNode, 0)
	if query.Order("subscription_id, name_key").Offset(max(0, offset)).Limit(max(1, min(limit, 1000))).Find(&rows).Error != nil {
		return nil, 0, ErrProxyStorage
	}
	return rows, total, nil
}

// RetireMissingProxyNodesTx removes nodes that disappeared from a subscription
// refresh. Managed listener proxies are removed with their node after the same
// reference checks used by ordinary proxy deletion.
func RetireMissingProxyNodesTx(tx *gorm.DB, subscriptionId int, activeNames []string) error {
	if tx == nil || subscriptionId <= 0 {
		return ErrProxyInvalid
	}
	activeKeys := make([]string, 0, len(activeNames))
	seen := make(map[string]struct{}, len(activeNames))
	for _, name := range activeNames {
		key := proxyNodeNameKey(name)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		activeKeys = append(activeKeys, key)
	}
	query := lockForUpdate(tx).Where("subscription_id = ?", subscriptionId)
	if len(activeKeys) > 0 {
		query = query.Where("name_key NOT IN ?", activeKeys)
	}
	var stale []ProxyNode
	if err := query.Find(&stale).Error; err != nil {
		return ErrProxyStorage
	}
	for i := range stale {
		node := &stale[i]
		var managed Proxy
		err := lockForUpdate(tx).Where("node_id = ?", node.Id).First(&managed).Error
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrProxyStorage
		}
		if err == nil {
			var references int64
			if tx.Model(&Proxy{}).Where("backup_proxy_id = ?", managed.Id).Count(&references).Error != nil {
				return ErrProxyStorage
			}
			if references > 0 {
				return ErrProxyInUse
			}
			if tx.Migrator().HasTable(&Account{}) && tx.Model(&Account{}).Where("proxy_id = ?", managed.Id).Count(&references).Error != nil {
				return ErrProxyStorage
			}
			if references > 0 {
				return ErrProxyInUse
			}
			if tx.Model(&managed).Updates(map[string]any{"password": "", "name_key": nil, "node_id": nil, "status": "disabled"}).Error != nil || tx.Delete(&managed).Error != nil {
				return ErrProxyStorage
			}
		}
		// Live names use hex digests. Keep tombstones outside that namespace
		// and reserve their listener ports for suspended clients.
		if tx.Model(node).Updates(map[string]any{
			"config": "", "name_key": "retired:" + strconv.Itoa(node.Id),
			"enabled": false, "sync_status": "disabled", "sync_error": "",
		}).Error != nil || tx.Delete(node).Error != nil {
			return ErrProxyStorage
		}
	}
	return refreshProxySubscriptionNodeCount(tx, subscriptionId)
}

func refreshProxySubscriptionNodeCount(tx *gorm.DB, subscriptionId int) error {
	var count int64
	if tx.Model(&ProxyNode{}).Where("subscription_id = ?", subscriptionId).Count(&count).Error != nil {
		return ErrProxyStorage
	}
	if tx.Model(&ProxySubscription{}).Where("id = ?", subscriptionId).Updates(map[string]any{"node_count": count, "updated_time": time.Now().Unix()}).Error != nil {
		return ErrProxyStorage
	}
	return nil
}
