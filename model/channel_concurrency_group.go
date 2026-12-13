package model

import (
	"math"
	"reflect"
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

// ReconcileAuthorizationEpoch runs on the freshly locked channel snapshot.
// Only channel-wide eligibility/transport changes advance it; allocation-level
// edits retain their existing strict ConfigRevision. Capacity and presentation
// fields do not invalidate an otherwise identical upstream credential pin.
func (channel *Channel) ReconcileAuthorizationEpoch(previous *Channel) error {
	if previous == nil || previous.ChannelInfo.AuthorizationEpoch < 0 {
		return ErrChannelKeyEntryRevisionStale
	}
	channel.ChannelInfo.AuthorizationEpoch = previous.ChannelInfo.AuthorizationEpoch
	changed := channel.Type != previous.Type || channel.Status != previous.Status || channel.Models != previous.Models || channel.Group != previous.Group ||
		!reflect.DeepEqual(channel.BaseURL, previous.BaseURL) || !reflect.DeepEqual(channel.ModelMapping, previous.ModelMapping) ||
		!reflect.DeepEqual(channel.ParamOverride, previous.ParamOverride) || !reflect.DeepEqual(channel.HeaderOverride, previous.HeaderOverride) ||
		!reflect.DeepEqual(channel.OpenAIOrganization, previous.OpenAIOrganization) || channel.Other != previous.Other
	for index, documents := range [][2]*string{{previous.Setting, channel.Setting}, {&previous.OtherSettings, &channel.OtherSettings}} {
		values := [2]map[string]common.RawMessage{}
		for side, document := range documents {
			raw := ""
			if document != nil {
				raw = *document
			}
			if strings.TrimSpace(raw) == "" {
				continue
			}
			if common.UnmarshalJsonStr(raw, &values[side]) != nil || values[side] == nil {
				if !reflect.DeepEqual(documents[0], documents[1]) {
					changed = true
				}
				continue
			}
			if index == 0 {
				delete(values[side], "max_concurrent_requests")
				delete(values[side], "homepage_url")
			} else {
				for key := range values[side] {
					if strings.HasPrefix(key, "upstream_model_update_") {
						delete(values[side], key)
					}
				}
			}
			// SetSetting always emits an empty proxy; omitted and empty both
			// select the direct transport. Preserve false/zero/unknown values:
			// pointer-valued policy fields distinguish them from inheritance.
			if index == 0 && string(values[side]["proxy"]) == `""` {
				delete(values[side], "proxy")
			}
			if len(values[side]) == 0 {
				values[side] = nil
			}
		}
		changed = changed || !reflect.DeepEqual(values[0], values[1])
	}
	if !changed {
		return nil
	}
	if previous.ChannelInfo.AuthorizationEpoch == math.MaxInt64 {
		return ErrChannelKeyEntryRevisionStale
	}
	channel.ChannelInfo.AuthorizationEpoch++
	channel.ChannelInfo.CapacityRevisions = nil
	return nil
}

func (channel *Channel) ConcurrencyGroup(id int64) (ChannelConcurrencyGroup, bool) {
	for _, group := range channel.ChannelInfo.ConcurrencyGroups {
		if group.ID == id {
			return group, true
		}
	}
	return ChannelConcurrencyGroup{}, false
}

// ChannelPinRevisionRange attests uninterrupted capacity and presentation
// revisions that preserve credential authorization. Security/policy changes
// break continuity. The legacy capacity_revisions JSON field is retained, and
// both bounds remain strings to preserve their int64 values exactly.
type ChannelPinRevisionRange struct {
	Base int64 `json:"base,string"`
	Last int64 `json:"last,string"`
}

// AdvancePinCompatibleRevision advances strict management CAS and attests only
// an explicitly safe limit, pool-membership or presentation change. It does not
// replace the exact channel authorization-epoch check at the reuse boundary.
func (channel *Channel) AdvancePinCompatibleRevision(entry *ChannelKeyEntry) error {
	if entry == nil || entry.Id <= 0 || entry.ConfigRevision <= 0 || entry.ConfigRevision == math.MaxInt64 {
		return ErrChannelKeyEntryRevisionStale
	}
	id := formatKeyEntryID(entry.Id)
	interval := channel.ChannelInfo.CapacityRevisions[id]
	if interval.Base <= 0 || interval.Last != entry.ConfigRevision || interval.Base > interval.Last {
		interval.Base = entry.ConfigRevision
	}
	entry.ConfigRevision++
	interval.Last = entry.ConfigRevision
	if channel.ChannelInfo.CapacityRevisions == nil {
		channel.ChannelInfo.CapacityRevisions = make(map[string]ChannelPinRevisionRange)
	}
	channel.ChannelInfo.CapacityRevisions[id] = interval
	return nil
}

// AcceptsPinCompatibleRevision never treats an arbitrary same-key revision as
// safe. Credential/status/owner/scope/protocol edits break the attested range;
// later capacity or metadata changes cannot bridge that intervening revision.
func (channel *Channel) AcceptsPinCompatibleRevision(entryID, previous, current int64) bool {
	if previous <= 0 || current <= 0 || previous > current {
		return false
	}
	if previous == current {
		return true
	}
	interval := channel.ChannelInfo.CapacityRevisions[formatKeyEntryID(entryID)]
	return interval.Base > 0 && interval.Last == current && interval.Base <= previous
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
