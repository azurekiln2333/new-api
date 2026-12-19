package model

import (
	"math"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
)

const MaxChannelConcurrencyGroups = 100

// ChannelConcurrencyGroup is persisted in the existing channel_info document.
// IDs are monotonic within a channel and never reused after deletion.
type ChannelConcurrencyGroup struct {
	ID                    int64  `json:"id,string"`
	Name                  string `json:"name"`
	MaxConcurrentRequests int    `json:"max_concurrent_requests"`
}

func (channel *Channel) ConcurrencyGroup(id int64) (ChannelConcurrencyGroup, bool) {
	for _, group := range channel.ChannelInfo.ConcurrencyGroups {
		if group.ID == id {
			return group, true
		}
	}
	return ChannelConcurrencyGroup{}, false
}

// AllocationCapacityPoolID reserves zero for the inherited channel pool,
// positive IDs for independent Keys and negative IDs for named shared groups.
// A revision, name or credential is never a new capacity identity.
func (allocation ChannelAllocation) CapacityPoolID() int64 {
	if allocation.ConcurrencyGroupID > 0 {
		return -allocation.ConcurrencyGroupID
	}
	if allocation.MaxConcurrentRequests != nil {
		return allocation.EntryID
	}
	return 0
}

func (allocation ChannelAllocation) CapacityLimit(channelLimit *int) *int {
	if allocation.ConcurrencyGroupID > 0 {
		return allocation.ConcurrencyGroupLimit
	}
	if allocation.MaxConcurrentRequests != nil {
		return allocation.MaxConcurrentRequests
	}
	return channelLimit
}

// ValidateConcurrencyGroups enforces a bounded, portable document. Membership
// cannot refer to a removed group or an allocation from another channel.
func (channel *Channel) ValidateConcurrencyGroups() error {
	info := &channel.ChannelInfo
	if len(info.ConcurrencyGroups) > MaxChannelConcurrencyGroups || info.ConcurrencyGroupSequence < 0 {
		return common.NewMessage("Invalid parameters")
	}
	ids := make(map[int64]bool, len(info.ConcurrencyGroups))
	names := make(map[string]bool, len(info.ConcurrencyGroups))
	for _, group := range info.ConcurrencyGroups {
		if group.ID <= 0 || group.ID > info.ConcurrencyGroupSequence || ids[group.ID] ||
			group.Name == "" || strings.TrimSpace(group.Name) != group.Name || !utf8.ValidString(group.Name) ||
			utf8.RuneCountInString(group.Name) > 64 || strings.ContainsRune(group.Name, '\x00') || names[group.Name] ||
			group.MaxConcurrentRequests < 1 || group.MaxConcurrentRequests > dto.MaxChannelConcurrentRequests {
			return common.NewMessage("Invalid parameters")
		}
		ids[group.ID], names[group.Name] = true, true
	}
	if len(info.KeyConcurrencyGroups) == 0 {
		return nil
	}
	entries := make(map[int64]bool, len(channel.KeyEntryIDs))
	for _, id := range channel.KeyEntryIDs {
		entries[id] = true
	}
	for rawID, groupID := range info.KeyConcurrencyGroups {
		entryID, err := strconv.ParseInt(rawID, 10, 64)
		if err != nil || entryID <= 0 || strconv.FormatInt(entryID, 10) != rawID || !ids[groupID] || !entries[entryID] {
			return common.NewMessage("Invalid parameters")
		}
	}
	return nil
}

// AdvanceConcurrencyGroupRevision advances strict management CAS for a Key
// whose capacity pool membership or shared group limit changed. ConfigRevision
// stays the authoritative CAS fence; no pin-continuity attestation is kept.
func AdvanceConcurrencyGroupRevision(entry *ChannelKeyEntry) error {
	if entry == nil || entry.Id <= 0 || entry.ConfigRevision <= 0 || entry.ConfigRevision == math.MaxInt64 {
		return ErrChannelKeyEntryRevisionStale
	}
	entry.ConfigRevision++
	return nil
}
