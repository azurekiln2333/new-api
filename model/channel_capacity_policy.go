package model

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// A participant is one process boot's active epoch on a channel. It is durable:
// a dead or partitioned participant is never declared drained from its age.
// The process registers before its first local owner and clears only after its
// last owner, including detached continuations, has actually finished.
type ChannelCapacityParticipant struct {
	ChannelID int    `gorm:"primaryKey;autoIncrement:false"`
	BootID    string `gorm:"type:varchar(36);primaryKey"`
	Active    bool   `gorm:"not null"`
	Retired   bool   `gorm:"not null"`
}

type ChannelCapacityPolicy struct {
	ChannelID          int    `gorm:"primaryKey;autoIncrement:false"`
	Generation         int64  `gorm:"not null"`
	Fingerprint        string `gorm:"type:varchar(64);not null"`
	PendingFingerprint string `gorm:"type:varchar(64);not null"`
}

type ChannelCapacityPolicyState struct {
	Generation               int64
	Pending                  bool
	ChannelLimit             int
	EntryLimits              map[int64]*int
	EntryIDs                 map[int64]bool
	Allocations              map[int64]ChannelAllocation
	MayInitializeCoordinator bool
}

var ErrChannelCapacityBootRetired = errors.New("channel capacity boot was retired")

func channelCapacityFingerprint(channel *Channel) string {
	limit := 0
	if configured := channel.GetSetting().MaxConcurrentRequests; configured != nil {
		limit = *configured
	}
	ids := slices.Clone(channel.KeyEntryIDs)
	slices.Sort(ids)
	var fingerprint strings.Builder
	fmt.Fprintf(&fingerprint, "%d;", limit)
	for _, id := range ids {
		if configured := channel.KeyEntryConcurrentRequests[id]; configured != nil {
			fmt.Fprintf(&fingerprint, "%d:%d;", id, *configured)
		} else {
			fmt.Fprintf(&fingerprint, "%d:inherit;", id)
		}
	}
	digest := sha256.Sum256([]byte(fingerprint.String()))
	return hex.EncodeToString(digest[:])
}

// markChannelCapacityPolicyPendingTx runs in the configuration transaction.
// Only serving channels have a policy row; fresh, never-served allocations do
// not need a drain. Older migration fixtures can lack the additive policy table.
func markChannelCapacityPolicyPendingTx(tx *gorm.DB, channel *Channel) error {
	if !tx.Migrator().HasTable(&ChannelCapacityPolicy{}) {
		return nil
	}
	desired := channelCapacityFingerprint(channel)
	return tx.Model(&ChannelCapacityPolicy{}).Where("channel_id = ? AND fingerprint <> ?", channel.Id, desired).Update("pending_fingerprint", desired).Error
}

// EnsureChannelCapacityParticipant records this boot's participant row without
// reading or locking the channel row and without touching policy state. The
// row is visibility metadata only: registration must never gate admission or
// wait on a channel row lock held by another transaction.
func EnsureChannelCapacityParticipant(ctx context.Context, channelID int, bootID string, database *gorm.DB) error {
	if database == nil {
		database = DB
	}
	participant := ChannelCapacityParticipant{ChannelID: channelID, BootID: bootID, Active: true}
	return database.WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).Create(&participant).Error
}

// UpdateChannelCapacityParticipant serializes new local active epochs with
// policy changes on the channel's existing row lock. Policy activation requires
// every durable participant to be inactive; no heartbeat, Redis expiry or empty
// sample substitutes for that drain proof. forceDrain fences a lost Redis set.
func UpdateChannelCapacityParticipant(ctx context.Context, channelID int, bootID string, active, forceDrain bool, databases ...*gorm.DB) (ChannelCapacityPolicyState, error) {
	var state ChannelCapacityPolicyState
	var database *gorm.DB
	if len(databases) > 0 {
		database = databases[0]
	} else {
		database = DB
	}
	err := database.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// Reserve SQLite's writer before reading the policy snapshot, as the
		// allocation mutation transaction does. A deferred read cannot upgrade
		// while a concurrent writer owns the lock, even with a busy timeout.
		if common.UsingMainDatabase(common.DatabaseTypeSQLite) {
			if err := tx.Model(&Channel{}).Where("1 = 0").UpdateColumn("id", gorm.Expr("id")).Error; err != nil {
				return err
			}
		}
		var channel Channel
		if err := lockForUpdate(tx).Where("id = ?", channelID).First(&channel).Error; err != nil {
			return err
		}
		state.EntryLimits = channel.KeyEntryConcurrentRequests
		if limit := channel.GetSetting().MaxConcurrentRequests; limit != nil {
			state.ChannelLimit = *limit
		}
		state.EntryIDs = make(map[int64]bool, len(channel.KeyEntryIDs))
		state.Allocations = make(map[int64]ChannelAllocation, len(channel.KeyEntryIDs))
		for index, id := range channel.KeyEntryIDs {
			state.EntryIDs[id] = true
			if allocation, ok := channel.ChannelAllocationByPosition(index); ok {
				state.Allocations[id] = allocation
			}
		}
		desired := channelCapacityFingerprint(&channel)
		var policy ChannelCapacityPolicy
		err := tx.Where("channel_id = ?", channelID).First(&policy).Error
		if err == gorm.ErrRecordNotFound {
			policy = ChannelCapacityPolicy{ChannelID: channelID, Generation: 1, Fingerprint: desired}
			if err := tx.Create(&policy).Error; err != nil {
				return err
			}
		} else if err != nil {
			return err
		}
		if policy.Fingerprint != desired || forceDrain || policy.PendingFingerprint != "" {
			policy.PendingFingerprint = desired
		}
		var participant ChannelCapacityParticipant
		err = tx.Where("channel_id = ? AND boot_id = ?", channelID, bootID).First(&participant).Error
		if err == gorm.ErrRecordNotFound {
			participant = ChannelCapacityParticipant{ChannelID: channelID, BootID: bootID}
			if err := tx.Create(&participant).Error; err != nil {
				return err
			}
		} else if err != nil {
			return err
		}
		if participant.Retired {
			return ErrChannelCapacityBootRetired
		}
		// Pending is advisory for admission. Every admitted boot must stay active
		// so retiring an old boot cannot reset live owners' pool generation.
		var peers int64
		if err := tx.Model(&ChannelCapacityParticipant{}).Where("channel_id = ? AND active = ? AND boot_id <> ?", channelID, true, bootID).Count(&peers).Error; err != nil {
			return err
		}
		state.MayInitializeCoordinator = peers == 0
		participant.Active = active
		if err := tx.Model(&participant).Update("active", active).Error; err != nil {
			return err
		}
		if policy.PendingFingerprint != "" {
			var live int64
			if err := tx.Model(&ChannelCapacityParticipant{}).Where("channel_id = ? AND active = ?", channelID, true).Count(&live).Error; err != nil {
				return err
			}
			if live == 0 {
				policy.Generation++
				policy.Fingerprint = policy.PendingFingerprint
				policy.PendingFingerprint = ""
				if active {
					if err := tx.Model(&participant).Update("active", true).Error; err != nil {
						return err
					}
				}
			}
		}
		if err := tx.Model(&policy).Select("generation", "fingerprint", "pending_fingerprint").Updates(&policy).Error; err != nil {
			return err
		}
		state.Generation = policy.Generation
		state.Pending = policy.PendingFingerprint != ""
		return nil
	})
	return state, err
}

// RetireChannelCapacityParticipantTx is an explicit administrator assertion that
// this boot has stopped. It never infers process death from an expired heartbeat.
// The tombstone is retained: a delayed or partitioned process cannot rejoin.
func RetireChannelCapacityParticipantTx(tx *gorm.DB, channelID int, bootID string, expectedGeneration int64) error {
	var policy ChannelCapacityPolicy
	if err := tx.Where("channel_id = ?", channelID).First(&policy).Error; err != nil {
		return err
	}
	if policy.Generation != expectedGeneration || policy.PendingFingerprint == "" {
		return ErrChannelKeyEntryRevisionStale
	}
	var participant ChannelCapacityParticipant
	if err := tx.Where("channel_id = ? AND boot_id = ?", channelID, bootID).First(&participant).Error; err != nil {
		return err
	}
	if participant.Retired {
		return ErrChannelKeyEntryRevisionStale
	}
	return tx.Model(&participant).Updates(map[string]any{"active": false, "retired": true}).Error
}
