// Clash proxy-node storage adapted from github.com/Wei-Shaw/sub2api.
// Copyright (c) 2026 Wesley Liddick
// SPDX-License-Identifier: LGPL-3.0-or-later
package model

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"slices"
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

// proxyNodeGroupTypes are the proxy-group kinds the engine can run. A group is
// stored as a row next to its nodes, so it gets a listener, an enabled state and
// a bindable managed proxy the same way a node does.
var proxyNodeGroupTypes = []string{"select", "url-test", "fallback", "load-balance"}

func IsProxyNodeGroupType(kind string) bool { return slices.Contains(proxyNodeGroupTypes, kind) }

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

// ChainNext returns the dialer-proxy target declared by the node config, or
// "". Only a plain string value is read; nothing else in the sealed config
// leaves the model.
func (node *ProxyNode) ChainNext() string {
	if node == nil || node.Id <= 0 {
		return ""
	}
	plain, err := node.OpenConfig()
	if err != nil {
		return ""
	}
	defer clear(plain)
	var mapping map[string]any
	if common.Unmarshal(plain, &mapping) != nil {
		return ""
	}
	target, _ := mapping["dialer-proxy"].(string)
	return target
}

func validateProxyNodeInput(input ProxyNodeInput) error {
	if input.SubscriptionId <= 0 || input.Name == "" || !utf8.ValidString(input.Name) || utf8.RuneCountInString(input.Name) > 255 || strings.ContainsRune(input.Name, '\x00') ||
		input.Type == "" || len(input.Type) > 32 || !utf8.ValidString(input.Type) || strings.ContainsFunc(input.Type, unicode.IsControl) ||
		(input.Server != "" && !validProxyHost(input.Server)) || input.Port < 0 || input.Port > 65535 ||
		(input.Supported && !IsProxyNodeGroupType(input.Type) && (input.Server == "" || input.Port == 0)) || len(input.Config) == 0 || len(input.Config) > 40000 ||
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

// ListProxyNodes returns one subscription's nodes. Ordering is applied in Go
// after a deterministic fetch so natural name order ("香港 2" before "香港 10")
// is consistent across SQLite, MySQL and PostgreSQL and across pages.
func ListProxyNodes(ctx context.Context, subscriptionId, offset, limit int) ([]ProxyNode, int64, error) {
	return ListProxyNodesSorted(ctx, subscriptionId, offset, limit, "name", "asc")
}

// ListProxyNodesSorted supports the node list column sort. sort is one of
// name, type, status, latency; order is asc or desc. The whole subscription is
// ordered before slicing so every page uses the same order.
func ListProxyNodesSorted(ctx context.Context, subscriptionId, offset, limit int, sort, order string) ([]ProxyNode, int64, error) {
	if subscriptionId < 0 {
		return nil, 0, ErrProxyInvalid
	}
	if DB == nil {
		return nil, 0, ErrProxyStorage
	}
	validSort := map[string]bool{"": true, "name": true, "type": true, "status": true, "latency": true}
	if !validSort[sort] {
		return nil, 0, ErrProxyInvalid
	}
	descending := strings.EqualFold(order, "desc")
	query := DB.WithContext(ctx).Session(&gorm.Session{Logger: logger.Discard}).Model(&ProxyNode{}).Where("type NOT IN ?", proxyNodeGroupTypes)
	if subscriptionId > 0 {
		query = query.Where("subscription_id = ?", subscriptionId)
	}
	rows := make([]ProxyNode, 0)
	if query.Order("subscription_id, id").Find(&rows).Error != nil {
		return nil, 0, ErrProxyStorage
	}
	total := int64(len(rows))
	// Latency is reported by the node's proxy row; sort by the best non-nil
	// latency of each node's proxies so the column reflects live data.
	latency := map[int]int64{}
	if sort == "latency" && len(rows) > 0 {
		ids := make([]int, 0, len(rows))
		for i := range rows {
			ids = append(ids, rows[i].Id)
		}
		var proxies []Proxy
		if DB.WithContext(ctx).Session(&gorm.Session{Logger: logger.Discard}).Select("id", "node_id", "last_latency_ms").Where("node_id IN ?", ids).Find(&proxies).Error != nil {
			return nil, 0, ErrProxyStorage
		}
		for _, proxy := range proxies {
			if proxy.NodeId == nil || proxy.LastLatencyMs == nil {
				continue
			}
			if current, ok := latency[*proxy.NodeId]; !ok || *proxy.LastLatencyMs < current {
				latency[*proxy.NodeId] = *proxy.LastLatencyMs
			}
		}
	}
	slices.SortStableFunc(rows, func(left, right ProxyNode) int {
		var compare int
		switch sort {
		case "type":
			compare = compareNatural(left.Type, right.Type)
		case "status":
			compare = compareNatural(left.SyncStatus, right.SyncStatus)
		case "latency":
			leftLatency, leftOK := latency[left.Id]
			rightLatency, rightOK := latency[right.Id]
			if leftOK != rightOK {
				if leftOK {
					compare = -1
				} else {
					compare = 1
				}
			} else if leftOK && leftLatency != rightLatency {
				compare = int(leftLatency - rightLatency)
			}
		default:
			compare = compareNatural(left.Name, right.Name)
		}
		if compare == 0 {
			compare = compareNatural(left.Name, right.Name)
		}
		if compare == 0 {
			compare = left.Id - right.Id
		}
		if descending {
			return -compare
		}
		return compare
	})
	start := max(0, offset)
	if start >= len(rows) {
		return []ProxyNode{}, total, nil
	}
	end := min(start+max(1, min(limit, 1000)), len(rows))
	return rows[start:end], total, nil
}

// compareNatural orders names the way people read them: runs of digits compare
// by numeric value ("香港 2" before "香港 10"), letters compare case-insensitively
// and other scripts compare by code point, which is stable for mixed Chinese and
// English names across all three databases.
var compareNatural = naturalCompare

// NaturalCompare orders names the way people read them: runs of digits compare
// numerically and letters compare case-insensitively with a stable tiebreak.
func NaturalCompare(left, right string) int {
	return compareNatural(left, right)
}

func naturalCompare(left, right string) int {
	leftRunes, rightRunes := []rune(left), []rune(right)
	i, j := 0, 0
	for i < len(leftRunes) && j < len(rightRunes) {
		leftDigit, rightDigit := leftRunes[i] >= '0' && leftRunes[i] <= '9', rightRunes[j] >= '0' && rightRunes[j] <= '9'
		if leftDigit && rightDigit {
			startI, startJ := i, j
			for i < len(leftRunes) && leftRunes[i] >= '0' && leftRunes[i] <= '9' {
				i++
			}
			for j < len(rightRunes) && rightRunes[j] >= '0' && rightRunes[j] <= '9' {
				j++
			}
			leftNumber, rightNumber := strings.TrimLeft(string(leftRunes[startI:i]), "0"), strings.TrimLeft(string(rightRunes[startJ:j]), "0")
			if len(leftNumber) != len(rightNumber) {
				return len(leftNumber) - len(rightNumber)
			}
			if leftNumber != rightNumber {
				return strings.Compare(leftNumber, rightNumber)
			}
			continue
		}
		leftLower, rightLower := unicode.ToLower(leftRunes[i]), unicode.ToLower(rightRunes[j])
		if leftLower != rightLower {
			return int(leftLower - rightLower)
		}
		i++
		j++
	}
	if len(leftRunes)-i != len(rightRunes)-j {
		return (len(leftRunes) - i) - (len(rightRunes) - j)
	}
	return strings.Compare(left, right)
}

// GetProxyNodeIDsBySubscription lists every node ID of a subscription.
func GetProxyNodeIDsBySubscription(ctx context.Context, subscriptionId int) ([]int, error) {
	if subscriptionId <= 0 || DB == nil {
		return nil, ErrProxyInvalid
	}
	ids := make([]int, 0)
	if DB.WithContext(ctx).Session(&gorm.Session{Logger: logger.Discard}).Model(&ProxyNode{}).Where("subscription_id = ? AND type NOT IN ?", subscriptionId, proxyNodeGroupTypes).Order("id").Pluck("id", &ids).Error != nil {
		return nil, ErrProxyStorage
	}
	return ids, nil
}

// ListProxyNodeGroups returns the group rows of one subscription.
func ListProxyNodeGroups(ctx context.Context, subscriptionId int) ([]ProxyNode, error) {
	if subscriptionId <= 0 || DB == nil {
		return nil, ErrProxyInvalid
	}
	rows := make([]ProxyNode, 0)
	if DB.WithContext(ctx).Session(&gorm.Session{Logger: logger.Discard}).
		Where("subscription_id = ? AND type IN ?", subscriptionId, proxyNodeGroupTypes).Order("id").Find(&rows).Error != nil {
		return nil, ErrProxyStorage
	}
	return rows, nil
}

// SupportedProxyNodeNames returns the nodes and groups of a subscription the
// engine can run, by name and without their sealed configuration.
func SupportedProxyNodeNames(ctx context.Context, subscriptionId int) (map[string]bool, error) {
	if subscriptionId <= 0 || DB == nil {
		return nil, ErrProxyInvalid
	}
	var names []string
	if DB.WithContext(ctx).Session(&gorm.Session{Logger: logger.Discard}).Model(&ProxyNode{}).
		Where("subscription_id = ? AND supported = ?", subscriptionId, true).Pluck("name", &names).Error != nil {
		return nil, ErrProxyStorage
	}
	supported := make(map[string]bool, len(names))
	for _, name := range names {
		supported[name] = true
	}
	return supported, nil
}

// GetProxySubscriptionPlan loads every node and group of a subscription plus the
// member picked for each select group, keyed by the group name in the source.
func GetProxySubscriptionPlan(ctx context.Context, subscriptionId int) ([]ProxyNode, map[string]string, error) {
	if subscriptionId <= 0 || DB == nil {
		return nil, nil, ErrProxyInvalid
	}
	db := DB.WithContext(ctx).Session(&gorm.Session{Logger: logger.Discard})
	var rows []ProxyNode
	var groups []EgressGroup
	if db.Where("subscription_id = ?", subscriptionId).Order("id").Find(&rows).Error != nil ||
		db.Where("source_subscription_id = ?", subscriptionId).Find(&groups).Error != nil {
		return nil, nil, ErrProxyStorage
	}
	picked := make(map[string]string, len(groups))
	for _, group := range groups {
		if group.Direct {
			picked[group.SourceNameKey] = "DIRECT"
		} else if group.Selected != "" {
			picked[group.SourceNameKey] = group.Selected
		}
	}
	choices := make(map[string]string, len(picked))
	for i := range rows {
		if choice, ok := picked[EgressGroupNameKey(rows[i].Name)]; ok && rows[i].Type == "select" {
			choices[rows[i].Name] = choice
		}
	}
	return rows, choices, nil
}

func refreshProxySubscriptionNodeCount(tx *gorm.DB, subscriptionId int) error {
	var count int64
	if tx.Model(&ProxyNode{}).Where("subscription_id = ? AND type NOT IN ?", subscriptionId, proxyNodeGroupTypes).Count(&count).Error != nil {
		return ErrProxyStorage
	}
	if tx.Model(&ProxySubscription{}).Where("id = ?", subscriptionId).Updates(map[string]any{"node_count": count, "updated_time": time.Now().Unix()}).Error != nil {
		return ErrProxyStorage
	}
	return nil
}
