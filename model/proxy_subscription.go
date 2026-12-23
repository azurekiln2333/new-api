package model

import (
	"context"
	"errors"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// Subscription URLs often contain bearer tokens. Only the source kind and a
// configured flag belong in management JSON; URL is an allocated-row envelope.
// Groups is the display list; GroupSource keeps the parsed proxy-groups so the
// engine group plan can be rebuilt after a restart. ProvidersJson keeps the
// normalized proxy-providers (remote node lists are filled at import).
type ProxySubscription struct {
	Id            int            `gorm:"primaryKey" json:"id"`
	Name          string         `gorm:"type:varchar(100);not null" json:"name"`
	Source        string         `gorm:"type:varchar(16);not null" json:"source"`
	URL           string         `gorm:"type:text" json:"-"`
	LastFetchedAt int64          `json:"last_fetched_at"`
	NodeCount     int            `json:"node_count"`
	Groups        string         `gorm:"type:text" json:"-"`
	GroupSource   string         `gorm:"type:text" json:"-"`
	ProvidersJson string         `gorm:"type:text" json:"-"`
	CreatedTime   int64          `json:"created_time"`
	UpdatedTime   int64          `json:"updated_time"`
	DeletedAt     gorm.DeletedAt `gorm:"index" json:"-"`
}

type ProxySubscriptionInput struct {
	Name          string
	Source        string
	URL           string
	Groups        string
	GroupSource   string
	ProvidersJson string
}

func (subscription *ProxySubscription) OpenURL() ([]byte, error) {
	if subscription.Id <= 0 {
		return nil, common.ErrSecretBoxInvalid
	}
	if subscription.URL == "" {
		return nil, nil
	}
	return common.OpenSecret(subscription.URL, "proxy_subscriptions/url/"+strconv.Itoa(subscription.Id))
}

func CreateProxySubscription(ctx context.Context, input ProxySubscriptionInput) (*ProxySubscription, error) {
	var subscription *ProxySubscription
	err := ProxyTransaction(ctx, func(tx *gorm.DB) error {
		var err error
		subscription, err = SaveProxySubscriptionTx(tx, 0, input)
		return err
	})
	if err != nil {
		return nil, err
	}
	return subscription, nil
}

// SaveProxySubscriptionTx updates a source and its display groups on the same
// transaction as the imported nodes. Zero creates; positive IDs lock/reload.
func SaveProxySubscriptionTx(tx *gorm.DB, id int, input ProxySubscriptionInput) (*ProxySubscription, error) {
	if tx == nil || id < 0 {
		return nil, ErrProxyInvalid
	}
	tx = tx.Session(&gorm.Session{Logger: logger.Discard})
	input.Name = strings.TrimSpace(input.Name)
	if input.Name == "" || utf8.RuneCountInString(input.Name) > 100 || !utf8.ValidString(input.Name) || strings.ContainsRune(input.Name, '\x00') ||
		(input.Source != "file" && input.Source != "url") || len(input.URL) > 8192 || strings.ContainsFunc(input.URL, unicode.IsControl) {
		return nil, ErrProxyInvalid
	}
	if input.Source == "url" {
		parsed, err := url.Parse(input.URL)
		if err != nil || parsed.Scheme != "https" || parsed.Hostname() == "" || parsed.User != nil || parsed.Fragment != "" || parsed.Opaque != "" || strings.ContainsRune(input.URL, '\\') {
			return nil, ErrProxyInvalid
		}
		if port := parsed.Port(); port != "" {
			value, err := strconv.Atoi(port)
			if err != nil || value < 1 || value > 65535 {
				return nil, ErrProxyInvalid
			}
		}
	} else if input.URL != "" {
		return nil, ErrProxyInvalid
	}
	if input.Groups == "" {
		input.Groups = "[]"
	}
	if len(input.GroupSource) > 1<<20 || len(input.ProvidersJson) > 4<<20 {
		return nil, ErrProxyInvalid
	}
	var groups []common.RawMessage
	if len(input.Groups) > 40000 || common.UnmarshalJsonStr(input.Groups, &groups) != nil || groups == nil {
		return nil, ErrProxyInvalid
	}
	if _, err := common.SealSecret(nil, "proxy_subscriptions/configuration-check"); err != nil {
		return nil, err
	}
	subscription := &ProxySubscription{CreatedTime: time.Now().Unix()}
	if id > 0 {
		if err := lockForUpdate(tx).First(subscription, id).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil, err
			}
			return nil, ErrProxyStorage
		}
	}
	subscription.Name, subscription.Source, subscription.Groups = input.Name, input.Source, input.Groups
	subscription.GroupSource, subscription.ProvidersJson = input.GroupSource, input.ProvidersJson
	subscription.UpdatedTime = time.Now().Unix()
	if id == 0 && tx.Create(subscription).Error != nil {
		return nil, ErrProxyStorage
	}
	subscription.URL = ""
	if input.Source == "url" {
		plain := []byte(input.URL)
		defer clear(plain)
		var err error
		subscription.URL, err = common.SealSecret(plain, "proxy_subscriptions/url/"+strconv.Itoa(subscription.Id))
		if err != nil {
			return nil, err
		}
	}
	if tx.Save(subscription).Error != nil {
		return nil, ErrProxyStorage
	}
	return subscription, nil
}

func GetProxySubscription(ctx context.Context, id int) (*ProxySubscription, error) {
	if id <= 0 {
		return nil, ErrProxyInvalid
	}
	if DB == nil {
		return nil, ErrProxyStorage
	}
	var subscription ProxySubscription
	err := DB.WithContext(ctx).Session(&gorm.Session{Logger: logger.Discard}).First(&subscription, id).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	if err != nil {
		return nil, ErrProxyStorage
	}
	return &subscription, nil
}

func ListProxySubscriptions(ctx context.Context, offset, limit int) ([]ProxySubscription, int64, error) {
	if DB == nil {
		return nil, 0, ErrProxyStorage
	}
	query := DB.WithContext(ctx).Session(&gorm.Session{Logger: logger.Discard}).Model(&ProxySubscription{})
	var total int64
	if query.Count(&total).Error != nil {
		return nil, 0, ErrProxyStorage
	}
	rows := make([]ProxySubscription, 0)
	if query.Order("id DESC").Offset(max(0, offset)).Limit(max(1, min(limit, 1000))).Find(&rows).Error != nil {
		return nil, 0, ErrProxyStorage
	}
	return rows, total, nil
}
