// Proxy management semantics adapted from github.com/Wei-Shaw/sub2api.
// Copyright (c) 2026 Wesley Liddick
// SPDX-License-Identifier: LGPL-3.0-or-later
package model

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net"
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

var (
	ErrProxyInvalid = errors.New("Invalid proxy data")
	ErrProxyStorage = errors.New("Proxy storage is unavailable")
	ErrProxyInUse   = errors.New("Proxy is in use by accounts or other proxies")
)

// Password is a row-bound envelope, not a management response field. New proxy
// tables are independent of channels and never alter an existing channel proxy.
type Proxy struct {
	Id              int            `gorm:"primaryKey" json:"id"`
	Name            string         `gorm:"type:varchar(100);not null" json:"name"`
	NameKey         *string        `gorm:"type:char(64);uniqueIndex" json:"-"`
	Protocol        string         `gorm:"type:varchar(20);not null;index" json:"protocol"`
	Host            string         `gorm:"type:varchar(255);not null" json:"host"`
	Port            int            `json:"port"`
	Username        string         `gorm:"type:text" json:"-"`
	Password        string         `gorm:"type:text" json:"-"`
	Status          string         `gorm:"type:varchar(20);index" json:"status"`
	ExpiresAt       int64          `gorm:"index" json:"expires_at"`
	FallbackMode    string         `gorm:"type:varchar(20)" json:"fallback_mode"`
	BackupProxyId   *int           `gorm:"index" json:"backup_proxy_id"`
	ExpiryWarnDays  int            `json:"expiry_warn_days"`
	NodeId          *int           `gorm:"uniqueIndex" json:"node_id"`
	LastLatencyMs   *int64         `json:"last_latency_ms"`
	LastExitIp      string         `gorm:"type:varchar(64)" json:"last_exit_ip"`
	LastCountry     string         `gorm:"type:varchar(100)" json:"last_country"`
	LastCountryCode string         `gorm:"type:varchar(8)" json:"last_country_code"`
	LastRegion      string         `gorm:"type:varchar(100)" json:"last_region"`
	LastCity        string         `gorm:"type:varchar(100)" json:"last_city"`
	LastCheckedAt   int64          `json:"last_checked_at"`
	LastProbeStatus string         `gorm:"type:varchar(24)" json:"last_probe_status"`
	LastQuality     string         `gorm:"type:text" json:"-"`
	CreatedTime     int64          `json:"created_time"`
	UpdatedTime     int64          `json:"updated_time"`
	DeletedAt       gorm.DeletedAt `gorm:"index" json:"-"`
}

type ProxyInput struct {
	Name           *string `json:"name"`
	Protocol       *string `json:"protocol"`
	Host           *string `json:"host"`
	Port           *int    `json:"port"`
	Username       *string `json:"username"`
	ClearUsername  bool    `json:"clear_username"`
	Password       *string `json:"password"`
	ClearPassword  bool    `json:"clear_password"`
	Status         *string `json:"status"`
	ExpiresAt      *int64  `json:"expires_at"`
	FallbackMode   *string `json:"fallback_mode"`
	BackupProxyId  *int    `json:"backup_proxy_id"`
	ExpiryWarnDays *int    `json:"expiry_warn_days"`
}

type ProxyFilter struct {
	Keyword  string
	Protocol string
	Status   string
}

func (proxy *Proxy) OpenUsername() ([]byte, error) {
	if proxy.Id <= 0 {
		return nil, common.ErrSecretBoxInvalid
	}
	if proxy.Username == "" {
		return []byte{}, nil
	}
	return common.OpenSecret(proxy.Username, "proxies/username/"+strconv.Itoa(proxy.Id))
}

func (proxy *Proxy) OpenPassword() ([]byte, error) {
	if proxy.Id <= 0 {
		return nil, common.ErrSecretBoxInvalid
	}
	return common.OpenSecret(proxy.Password, "proxies/password/"+strconv.Itoa(proxy.Id))
}

func (proxy *Proxy) IsExpired(now int64) bool {
	return proxy.ExpiresAt > 0 && proxy.ExpiresAt <= now
}

func (proxy *Proxy) IsExpiringSoon(now int64) bool {
	return proxy.ExpiresAt > now && proxy.ExpiresAt-now <= int64(proxy.ExpiryWarnDays)*86400
}

func (proxy *Proxy) applyInput(input ProxyInput) error {
	if input.Name != nil {
		proxy.Name = strings.TrimSpace(*input.Name)
	}
	if input.Protocol != nil {
		proxy.Protocol = strings.ToLower(strings.TrimSpace(*input.Protocol))
	}
	if input.Host != nil {
		proxy.Host = strings.TrimSpace(*input.Host)
	}
	if input.Port != nil {
		proxy.Port = *input.Port
	}
	if input.Username != nil {
		proxy.Username = *input.Username
	} else if input.ClearUsername {
		proxy.Username = ""
	}
	if input.Status != nil {
		proxy.Status = *input.Status
	}
	if input.ExpiresAt != nil {
		proxy.ExpiresAt = *input.ExpiresAt
	}
	if input.FallbackMode != nil {
		proxy.FallbackMode = *input.FallbackMode
	}
	if input.BackupProxyId != nil {
		if *input.BackupProxyId < 0 {
			return ErrProxyInvalid
		}
		proxy.BackupProxyId = nil
		if *input.BackupProxyId > 0 {
			proxy.BackupProxyId = common.GetPointer(*input.BackupProxyId)
		}
	}
	if input.ExpiryWarnDays != nil {
		proxy.ExpiryWarnDays = *input.ExpiryWarnDays
	}
	if proxy.Name == "" || utf8.RuneCountInString(proxy.Name) > 100 || !utf8.ValidString(proxy.Name) || strings.ContainsRune(proxy.Name, '\x00') ||
		!slices.Contains([]string{"http", "https", "socks5", "socks5h"}, proxy.Protocol) || !validProxyHost(proxy.Host) ||
		proxy.Port < 1 || proxy.Port > 65535 || len(proxy.Username) > 8192 || !utf8.ValidString(proxy.Username) || strings.ContainsRune(proxy.Username, '\x00') ||
		!slices.Contains([]string{"active", "disabled"}, proxy.Status) || proxy.ExpiresAt < 0 || proxy.ExpiresAt > 253402300799 ||
		!slices.Contains([]string{"none", "direct", "proxy"}, proxy.FallbackMode) || proxy.ExpiryWarnDays < 0 || proxy.ExpiryWarnDays > 36500 ||
		proxy.FallbackMode == "proxy" && proxy.BackupProxyId == nil || proxy.BackupProxyId != nil && *proxy.BackupProxyId == proxy.Id {
		return ErrProxyInvalid
	}
	if input.Password != nil && (len(*input.Password) > 8192 || !utf8.ValidString(*input.Password) || strings.ContainsRune(*input.Password, '\x00')) {
		return ErrProxyInvalid
	}
	if input.Username != nil && (len(*input.Username) > 8192 || !utf8.ValidString(*input.Username)) {
		return ErrProxyInvalid
	}
	if proxy.Protocol == "socks5" || proxy.Protocol == "socks5h" {
		if input.Username != nil && len(*input.Username) > 255 || !input.ClearPassword && input.Password != nil && len(*input.Password) > 255 {
			return ErrProxyInvalid
		}
		if proxy.Id > 0 && input.Username == nil && !input.ClearUsername {
			username, err := proxy.OpenUsername()
			if err != nil {
				return err
			}
			length := len(username)
			clear(username)
			if length > 255 {
				return ErrProxyInvalid
			}
		}
		if proxy.Id > 0 && !input.ClearPassword && (input.Password == nil || *input.Password == "") {
			password, err := proxy.OpenPassword()
			if err != nil {
				return err
			}
			length := len(password)
			clear(password)
			if length > 255 {
				return ErrProxyInvalid
			}
		}
	}
	proxy.NameKey = common.GetPointer(proxyNameKey(proxy.Name))
	return nil
}

// Hash exact display-name bytes so uniqueness does not depend on a database's
// collation. A deleted row releases its nullable identity, not its history.
func proxyNameKey(name string) string {
	digest := sha256.Sum256([]byte(name))
	return hex.EncodeToString(digest[:])
}

func validProxyHost(host string) bool {
	if host == "" || len(host) > 255 || strings.ContainsAny(host, "/\\@?#%[]") || strings.ContainsFunc(host, unicode.IsSpace) || strings.ContainsFunc(host, unicode.IsControl) {
		return false
	}
	if net.ParseIP(host) != nil {
		return true
	}
	for _, character := range host {
		if character != '.' && character != '-' && character != '_' && (character < 'a' || character > 'z') && (character < 'A' || character > 'Z') && (character < '0' || character > '9') {
			return false
		}
	}
	return true
}

// ProxyTransaction is the short write boundary shared by CRUD, account binding,
// escrow linking and mihomo listener changes. Callbacks must not perform I/O.
// Reserve SQLite's writer before any snapshot; row locks are not supported there.
func ProxyTransaction(ctx context.Context, apply func(*gorm.DB) error) error {
	if DB == nil || apply == nil {
		return ErrProxyStorage
	}
	err := DB.WithContext(ctx).Session(&gorm.Session{Logger: logger.Discard}).Transaction(func(tx *gorm.DB) error {
		if common.UsingMainDatabase(common.DatabaseTypeSQLite) {
			if tx.Model(&Proxy{}).Where("1 = 0").UpdateColumn("id", gorm.Expr("id")).Error != nil {
				return ErrProxyStorage
			}
		}
		return apply(tx)
	})
	switch {
	case err == nil, errors.Is(err, ErrProxyInvalid), errors.Is(err, ErrProxyStorage), errors.Is(err, ErrProxyInUse),
		errors.Is(err, ErrProxyNodeNotFound), errors.Is(err, gorm.ErrRecordNotFound), errors.Is(err, ErrUserSessionInactive),
		errors.Is(err, ErrProxyMihomoDisabled), errors.Is(err, ErrProxyMihomoBusy), errors.Is(err, ErrProxyConflict),
		errors.Is(err, common.ErrSecretBoxInvalid), errors.Is(err, common.ErrSecretBoxUnconfigured),
		errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return err
	default:
		// Commit and driver failures can contain bound credentials too.
		return ErrProxyStorage
	}
}

func CreateProxy(ctx context.Context, input ProxyInput) (*Proxy, error) {
	var proxy *Proxy
	err := ProxyTransaction(ctx, func(tx *gorm.DB) error {
		var err error
		proxy, err = CreateProxyTx(tx, input)
		return err
	})
	if err != nil {
		return nil, err
	}
	return proxy, nil
}

// CreateProxyTx allows import/link operations to commit the row, its envelope
// and account references atomically on the caller's existing transaction.
func CreateProxyTx(tx *gorm.DB, input ProxyInput) (*Proxy, error) {
	if tx == nil {
		return nil, ErrProxyStorage
	}
	tx = tx.Session(&gorm.Session{Logger: logger.Discard})
	proxy := &Proxy{Status: "active", FallbackMode: "none", ExpiryWarnDays: 7}
	if err := proxy.applyInput(input); err != nil {
		return nil, err
	}
	if err := validateProxyBackupTx(tx, proxy); err != nil {
		return nil, err
	}
	username := []byte(proxy.Username)
	defer clear(username)
	password := []byte{}
	if input.Password != nil && !input.ClearPassword {
		password = []byte(*input.Password)
	}
	defer clear(password)
	if _, err := common.SealSecret(nil, "proxies/configuration-check"); err != nil {
		return nil, err
	}
	now := time.Now().Unix()
	proxy.CreatedTime, proxy.UpdatedTime = now, now
	if tx.Create(proxy).Error != nil {
		return nil, ErrProxyStorage
	}
	usernameEnvelope, err := common.SealSecret(username, "proxies/username/"+strconv.Itoa(proxy.Id))
	if err != nil {
		return nil, err
	}
	passwordEnvelope, err := common.SealSecret(password, "proxies/password/"+strconv.Itoa(proxy.Id))
	if err != nil {
		return nil, err
	}
	if tx.Model(proxy).Updates(map[string]any{"username": usernameEnvelope, "password": passwordEnvelope}).Error != nil {
		return nil, ErrProxyStorage
	}
	proxy.Username, proxy.Password = usernameEnvelope, passwordEnvelope
	return proxy, nil
}

func validateProxyBackupTx(tx *gorm.DB, proxy *Proxy) error {
	if proxy.BackupProxyId == nil {
		return nil
	}
	var backup Proxy
	if err := lockForUpdate(tx).First(&backup, *proxy.BackupProxyId).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrProxyInvalid
		}
		return ErrProxyStorage
	}
	return nil
}

func GetProxy(ctx context.Context, id int) (*Proxy, error) {
	if id <= 0 {
		return nil, ErrProxyInvalid
	}
	if DB == nil {
		return nil, ErrProxyStorage
	}
	var proxy Proxy
	err := DB.WithContext(ctx).Session(&gorm.Session{Logger: logger.Discard}).First(&proxy, id).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, err
		}
		return nil, ErrProxyStorage
	}
	return &proxy, nil
}

func ListProxies(ctx context.Context, filter ProxyFilter, offset, limit int) ([]Proxy, int64, error) {
	if DB == nil {
		return nil, 0, ErrProxyStorage
	}
	query := DB.WithContext(ctx).Session(&gorm.Session{Logger: logger.Discard}).Model(&Proxy{})
	if filter.Keyword != "" {
		query = query.Where("LOWER(name) LIKE ?", "%"+strings.ToLower(filter.Keyword)+"%")
	}
	if filter.Protocol != "" {
		query = query.Where("protocol = ?", filter.Protocol)
	}
	if filter.Status != "" {
		query = query.Where("status = ?", filter.Status)
	}
	var total int64
	if query.Count(&total).Error != nil {
		return nil, 0, ErrProxyStorage
	}
	rows := make([]Proxy, 0)
	if query.Order("id DESC").Offset(max(0, offset)).Limit(max(1, min(limit, 1000))).Find(&rows).Error != nil {
		return nil, 0, ErrProxyStorage
	}
	return rows, total, nil
}

func UpdateProxy(ctx context.Context, id int, input ProxyInput) (*Proxy, error) {
	if id <= 0 {
		return nil, ErrProxyInvalid
	}
	var proxy *Proxy
	err := ProxyTransaction(ctx, func(tx *gorm.DB) error {
		var err error
		proxy, err = UpdateProxyTx(tx, id, input)
		return err
	})
	return proxy, err
}

// UpdateProxyTx shares the same locked edit with audited management batches.
func UpdateProxyTx(tx *gorm.DB, id int, input ProxyInput) (*Proxy, error) {
	if tx == nil || id <= 0 {
		return nil, ErrProxyInvalid
	}
	tx = tx.Session(&gorm.Session{Logger: logger.Discard})
	var proxy Proxy
	if err := lockForUpdate(tx).First(&proxy, id).Error; err != nil {
		return nil, err
	}
	if proxy.NodeId != nil {
		return nil, ErrProxyInvalid // Listener configuration is owned by mihomo sync.
	}
	before := proxy
	if err := proxy.applyInput(input); err != nil {
		return nil, err
	}
	if err := validateProxyBackupTx(tx, &proxy); err != nil {
		return nil, err
	}
	if input.Username != nil || input.ClearUsername {
		username := []byte(proxy.Username)
		defer clear(username)
		var err error
		proxy.Username, err = common.SealSecret(username, "proxies/username/"+strconv.Itoa(id))
		if err != nil {
			return nil, err
		}
	}
	if input.ClearPassword || input.Password != nil && *input.Password != "" {
		password := []byte{}
		if !input.ClearPassword {
			password = []byte(*input.Password)
		}
		defer clear(password)
		var err error
		proxy.Password, err = common.SealSecret(password, "proxies/password/"+strconv.Itoa(id))
		if err != nil {
			return nil, err
		}
	}
	if proxy.Protocol != before.Protocol || proxy.Host != before.Host || proxy.Port != before.Port || proxy.Username != before.Username || proxy.Password != before.Password {
		proxy.LastLatencyMs, proxy.LastCheckedAt = nil, 0
		proxy.LastExitIp, proxy.LastCountry, proxy.LastCountryCode, proxy.LastRegion, proxy.LastCity, proxy.LastProbeStatus, proxy.LastQuality = "", "", "", "", "", "", ""
	}
	proxy.UpdatedTime = time.Now().Unix()
	if tx.Save(&proxy).Error != nil {
		return nil, ErrProxyStorage
	}
	return &proxy, nil
}

func DeleteProxy(ctx context.Context, id int) error {
	if id <= 0 {
		return ErrProxyInvalid
	}
	return ProxyTransaction(ctx, func(tx *gorm.DB) error {
		return DeleteProxyTx(tx, id)
	})
}

// DeleteProxyTx keeps references, erasure and retirement on the caller's tx.
func DeleteProxyTx(tx *gorm.DB, id int) error {
	if tx == nil || id <= 0 {
		return ErrProxyInvalid
	}
	tx = tx.Session(&gorm.Session{Logger: logger.Discard})
	var proxy Proxy
	if err := lockForUpdate(tx).First(&proxy, id).Error; err != nil {
		return err
	}
	var backups int64
	if tx.Model(&Proxy{}).Where("backup_proxy_id = ?", id).Count(&backups).Error != nil {
		return ErrProxyStorage
	}
	if backups > 0 || proxy.NodeId != nil {
		return ErrProxyInUse
	}
	if tx.Migrator().HasTable("accounts") {
		var accounts int64
		if tx.Table("accounts").Where("proxy_id = ? AND deleted_at IS NULL", id).Count(&accounts).Error != nil {
			return ErrProxyStorage
		}
		if accounts > 0 {
			return ErrProxyInUse
		}
	}
	if tx.Model(&proxy).Updates(map[string]any{"username": "", "password": "", "last_quality": "", "name_key": nil}).Error != nil || tx.Delete(&proxy).Error != nil {
		return ErrProxyStorage
	}
	return nil
}
