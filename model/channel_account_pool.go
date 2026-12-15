package model

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

var (
	ErrChannelAccountPoolInvalid = errors.New("Invalid parameters")
	ErrChannelAccountPoolRevisionStale = errors.New("Please try again later.")
	ErrChannelAccountPoolStaging = errors.New("Unsupported operation")
	ErrChannelAccountPoolStorage = errors.New("Database error, please contact the administrator")
)

// ChannelAccountPoolView describes saved staging configuration, not relay support.
type ChannelAccountPoolView struct {
	ChannelID int `json:"channel_id"`
	Revision string `json:"revision"`
	AccountPool *dto.ChannelAccountPool `json:"account_pool"`
	RelayReady bool `json:"relay_ready"`
}

// AccountPoolSettings reads without GetSetting's repair write or any account read.
func (channel *Channel) AccountPoolSettings() (*dto.ChannelAccountPool, error) {
	if channel == nil || channel.Setting == nil || strings.TrimSpace(*channel.Setting) == "" {
		return nil, nil
	}
	var raw map[string]common.RawMessage
	if common.UnmarshalJsonStr(*channel.Setting, &raw) != nil {
		return nil, ErrChannelAccountPoolInvalid
	}
	value, present := raw["account_pool"]
	if !present {
		return nil, nil
	}
	var pool *dto.ChannelAccountPool
	if common.Unmarshal(value, &pool) != nil {
		return nil, ErrChannelAccountPoolInvalid
	}
	if pool != nil {
		// A staged pool must never reach GetSetting's invalid-settings repair,
		// which would erase the pool before a status transition is checked.
		var settings dto.ChannelSettings
		if common.UnmarshalJsonStr(*channel.Setting, &settings) != nil {
			return nil, ErrChannelAccountPoolInvalid
		}
	}
	if _, err := ChannelAccountPoolRevision(pool); err != nil {
		return nil, err
	}
	return pool, nil
}

// ChannelAccountPoolRevision hashes the semantic configuration only. Legacy IDs,
// ordering and explicit default weight/enabled values have the same revision;
// an inherited priority remains distinct from an explicit zero priority.
func ChannelAccountPoolRevision(pool *dto.ChannelAccountPool) (string, error) {
	canonical := []byte("null")
	if pool != nil {
		if pool.Platform != "anthropic" && pool.Platform != "openai" {
			return "", ErrChannelAccountPoolInvalid
		}
		bindings, err := pool.NormalizedBindings()
		if err != nil || len(bindings) == 0 {
			return "", ErrChannelAccountPoolInvalid
		}
		for i := range bindings {
			if bindings[i].Weight == nil {
				bindings[i].Weight = common.GetPointer(1)
			}
			if bindings[i].Enabled == nil {
				bindings[i].Enabled = common.GetPointer(true)
			}
		}
		canonical, err = common.Marshal(struct {
			Platform string `json:"platform"`
			Bindings []dto.ChannelAccountBinding `json:"bindings"`
		}{Platform: pool.Platform, Bindings: bindings})
		if err != nil {
			return "", ErrChannelAccountPoolInvalid
		}
	}
	sum := sha256.Sum256(canonical)
	return hex.EncodeToString(sum[:]), nil
}

// ValidateAccountPoolSettings keeps old provider types staging-only. Type-zero
// partial requests defer this check until merged onto the owning locked row.
func (channel *Channel) ValidateAccountPoolSettings() error {
	pool, err := channel.AccountPoolSettings()
	if err != nil || pool == nil {
		return err
	}
	if channel.Status != common.ChannelStatusManuallyDisabled ||
		!(channel.Type == constant.ChannelTypeAnthropic && pool.Platform == "anthropic" ||
			channel.Type == constant.ChannelTypeCodex && pool.Platform == "openai") {
		return ErrChannelAccountPoolStaging
	}
	// channels.setting is portable TEXT, including on MySQL 5.7.
	if len(*channel.Setting) > 65535 {
		return ErrChannelAccountPoolInvalid
	}
	return nil
}

// ValidateChannelAccountPoolEnableTransition rejects a staged channel key or
// channel becoming usable through an allocation mutation, even when the channel
// itself remains manually disabled. Allocation identity, not list position,
// correlates per-key status across reorder operations.
func ValidateChannelAccountPoolEnableTransition(before *Channel, beforeEntries []ChannelKeyEntry, after *Channel, afterEntries []ChannelKeyEntry) error {
	if before == nil || after == nil ||
		before.Type != constant.ChannelTypeAnthropic && before.Type != constant.ChannelTypeCodex &&
		after.Type != constant.ChannelTypeAnthropic && after.Type != constant.ChannelTypeCodex {
		return nil
	}
	beforePool, err := before.AccountPoolSettings()
	if err != nil {
		return err
	}
	afterPool, err := after.AccountPoolSettings()
	if err != nil {
		return err
	}
	if beforePool == nil && afterPool == nil {
		return nil
	}
	becameEnabled := before.Status != common.ChannelStatusEnabled && after.Status == common.ChannelStatusEnabled
	previous := make(map[int64]int, len(beforeEntries))
	for i := range beforeEntries {
		previous[beforeEntries[i].Id] = beforeEntries[i].Status
	}
	for i := range afterEntries {
		status, existed := previous[afterEntries[i].Id]
		if afterEntries[i].Status == common.ChannelStatusEnabled && (!existed || status != common.ChannelStatusEnabled) {
			becameEnabled = true
		}
	}
	if becameEnabled {
		return ErrChannelAccountPoolStaging
	}
	return nil
}

// ValidateChannelAccountPoolStatus guards old provider status paths without
// loading accounts. Manual disable remains available even for damaged settings.
func ValidateChannelAccountPoolStatus(channel *Channel, status int) error {
	if channel == nil || status == common.ChannelStatusManuallyDisabled ||
		channel.Type != constant.ChannelTypeAnthropic && channel.Type != constant.ChannelTypeCodex {
		return nil
	}
	pool, err := channel.AccountPoolSettings()
	if err != nil {
		return err
	}
	if pool != nil {
		return ErrChannelAccountPoolStaging
	}
	return nil
}

// ValidateChannelAccountPool validates references on the caller's transaction,
// after the owning channel is locked. No credential column is read or opened.
func ValidateChannelAccountPool(tx *gorm.DB, channel *Channel) error {
	if err := channel.ValidateAccountPoolSettings(); err != nil {
		return err
	}
	pool, err := channel.AccountPoolSettings()
	if err != nil || pool == nil {
		return err
	}
	bindings, err := pool.NormalizedBindings()
	if err != nil || tx == nil {
		return ErrChannelAccountPoolInvalid
	}
	ids := make([]int, len(bindings))
	for i := range bindings {
		ids[i] = bindings[i].AccountID
	}
	var accounts []Account
	scope := tx.Session(&gorm.Session{Logger: logger.Discard})
	if lockForUpdate(scope).Select("id", "platform", "type").Where("id IN ?", ids).Order("id").Find(&accounts).Error != nil {
		return ErrChannelAccountPoolStorage
	}
	if len(accounts) != len(ids) {
		return ErrChannelAccountPoolInvalid
	}
	for _, account := range accounts {
		if account.Platform != pool.Platform ||
			!(pool.Platform == "anthropic" && (account.Type == "oauth" || account.Type == "setup-token") ||
				pool.Platform == "openai" && account.Type == "oauth") {
			return ErrChannelAccountPoolInvalid
		}
	}
	return nil
}

// replaceChannelAccountPool changes one raw member, retaining unknown settings.
// An explicit null is retained so the legacy-preservation merge cannot revive it.
func replaceChannelAccountPool(channel *Channel, pool *dto.ChannelAccountPool) error {
	settings := make(map[string]common.RawMessage)
	if channel.Setting != nil && strings.TrimSpace(*channel.Setting) != "" {
		if common.UnmarshalJsonStr(*channel.Setting, &settings) != nil {
			return ErrChannelAccountPoolInvalid
		}
		if settings == nil {
			settings = make(map[string]common.RawMessage)
		}
	}
	encodedPool, err := common.Marshal(pool)
	if err != nil {
		return ErrChannelAccountPoolInvalid
	}
	settings["account_pool"] = encodedPool
	encoded, err := common.Marshal(settings)
	if err != nil {
		return ErrChannelAccountPoolInvalid
	}
	channel.Setting = common.GetPointer(string(encoded))
	return nil
}

func GetChannelAccountPool(ctx context.Context, channelID int) (*ChannelAccountPoolView, error) {
	if channelID <= 0 {
		return nil, ErrChannelAccountPoolInvalid
	}
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if DB == nil {
		return nil, ErrChannelAccountPoolStorage
	}
	var channel Channel
	err := dbWithContext(ctx).Session(&gorm.Session{Logger: logger.Discard}).
		Select("id", "type", "status", "setting").First(&channel, channelID).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	if err != nil {
		return nil, ErrChannelAccountPoolStorage
	}
	if err := channel.ValidateAccountPoolSettings(); err != nil {
		return nil, err
	}
	pool, err := channel.AccountPoolSettings()
	if err != nil {
		return nil, err
	}
	revision, err := ChannelAccountPoolRevision(pool)
	if err != nil {
		return nil, err
	}
	return &ChannelAccountPoolView{ChannelID: channelID, Revision: revision, AccountPool: pool}, nil
}

func SetChannelAccountPool(ctx context.Context, channelID int, expectedRevision string, pool *dto.ChannelAccountPool, audit AuditEventDraft) (*ChannelAccountPoolView, error) {
	if channelID <= 0 || expectedRevision == "" || len(expectedRevision) > 128 {
		return nil, ErrChannelAccountPoolInvalid
	}
	if _, err := ChannelAccountPoolRevision(pool); err != nil {
		return nil, err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if DB == nil {
		return nil, ErrChannelAccountPoolStorage
	}
	// Detach caller-owned slices and scalar pointers before entering callbacks.
	encoded, err := common.Marshal(pool)
	if err != nil {
		return nil, ErrChannelAccountPoolInvalid
	}
	var submitted *dto.ChannelAccountPool
	if common.Unmarshal(encoded, &submitted) != nil {
		return nil, ErrChannelAccountPoolInvalid
	}
	revision, err := ChannelAccountPoolRevision(submitted)
	if err != nil {
		return nil, err
	}
	stored, err := UpdateChannelConfigAtomic(channelID, ChannelConfigEdit{
		Context: ctx,
		Audit: audit,
		EditKeys: func(tx *gorm.DB, channel *Channel) error {
			current, err := channel.AccountPoolSettings()
			if err != nil {
				return err
			}
			currentRevision, err := ChannelAccountPoolRevision(current)
			if err != nil {
				return err
			}
			if currentRevision != expectedRevision {
				return ErrChannelAccountPoolRevisionStale
			}
			if err := replaceChannelAccountPool(channel, submitted); err != nil {
				return err
			}
			return ValidateChannelAccountPool(tx, channel)
		},
		Apply: func(_ *Channel, channel *Channel) error {
			return channel.ValidateAccountPoolSettings()
		},
	})
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) || errors.Is(err, ErrChannelAccountPoolInvalid) ||
			errors.Is(err, ErrChannelAccountPoolRevisionStale) || errors.Is(err, ErrChannelAccountPoolStaging) {
			return nil, err
		}
		return nil, ErrChannelAccountPoolStorage
	}
	return &ChannelAccountPoolView{ChannelID: stored.Id, Revision: revision, AccountPool: submitted}, nil
}
