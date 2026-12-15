package controller

import (
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

type channelConcurrencyGroupView struct {
	model.ChannelConcurrencyGroup
	AssignedKeys int    `json:"assigned_keys"`
	Current      *int   `json:"current"`
	Scope        string `json:"scope"`
	SampleTime   int64  `json:"sample_time"`
}

func channelConcurrencyGroupID(channel *model.Channel, entryID int64) string {
	id := channel.ChannelInfo.KeyConcurrencyGroups[strconv.FormatInt(entryID, 10)]
	if id <= 0 {
		return ""
	}
	return strconv.FormatInt(id, 10)
}

func channelConcurrencyGroupViews(c *gin.Context, channel *model.Channel) []channelConcurrencyGroupView {
	groups := channel.ChannelInfo.ConcurrencyGroups
	result := make([]channelConcurrencyGroupView, 0, len(groups))
	if len(groups) == 0 {
		return result
	}
	ids := make([]int64, 0, len(groups))
	counts := make(map[int64]int, len(groups))
	for _, group := range groups {
		ids = append(ids, group.ID)
	}
	for _, groupID := range channel.ChannelInfo.KeyConcurrencyGroups {
		counts[groupID]++
	}
	samples := service.ReadChannelConcurrencyGroups(c.Request.Context(), channel.Id, ids)
	for _, group := range groups {
		sample := samples[group.ID]
		result = append(result, channelConcurrencyGroupView{ChannelConcurrencyGroup: group, AssignedKeys: counts[group.ID], Current: sample.Current, Scope: sample.Scope, SampleTime: sample.SampleTime.UnixMilli()})
	}
	return result
}

func isChannelConcurrencyGroupAction(action string) bool {
	switch action {
	case "create_concurrency_group", "update_concurrency_group", "delete_concurrency_group", "set_key_concurrency_group":
		return true
	default:
		return false
	}
}

// Group writes share allocation locking, CAS, transactional audit and cache
// publication. New admissions immediately resolve the committed pool; admitted
// owners keep their immutable resource identities until physical cleanup.
func handleChannelConcurrencyGroupAction(c *gin.Context, request MultiKeyManageRequest) {
	if request.ExpectedRevision == nil || *request.ExpectedRevision <= 0 {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	var groupID int64
	if request.Action == "set_key_concurrency_group" {
		if request.KeyEntryID == "" || request.ExpectedRev == nil || *request.ExpectedRev <= 0 || request.ConcurrencyGroupID == nil {
			common.ApiErrorT(c, "Invalid parameters")
			return
		}
		if *request.ConcurrencyGroupID != "" {
			parsed, err := strconv.ParseInt(*request.ConcurrencyGroupID, 10, 64)
			if err != nil || parsed <= 0 || strconv.FormatInt(parsed, 10) != *request.ConcurrencyGroupID {
				common.ApiErrorT(c, "Invalid parameters")
				return
			}
			groupID = parsed
		}
	} else if request.Action != "create_concurrency_group" {
		parsed, err := strconv.ParseInt(request.GroupID, 10, 64)
		if err != nil || parsed <= 0 || strconv.FormatInt(parsed, 10) != request.GroupID {
			common.ApiErrorT(c, "Invalid parameters")
			return
		}
		groupID = parsed
	}
	var limit *int
	if request.Action == "create_concurrency_group" || request.Action == "update_concurrency_group" {
		if request.Name == nil || len(request.MaxConcurrentRequests) == 0 || common.Unmarshal(request.MaxConcurrentRequests, &limit) != nil || limit == nil || *limit < 1 || *limit > dto.MaxChannelConcurrentRequests {
			common.ApiErrorT(c, "Invalid parameters")
			return
		}
	}
	actor := snapshotAuditActor(c)
	updated, err := model.MutateChannelKeyEntries(c.Request.Context(), request.ChannelId, *request.ExpectedRevision, func(tx *gorm.DB, current *model.Channel, entries []model.ChannelKeyEntry) ([]model.ChannelKeyEntry, []model.ChannelKeyEntry, error) {
		if !current.ChannelInfo.IsMultiKey {
			return nil, nil, common.NewMessage("This channel is not in multi-key mode")
		}
		info := &current.ChannelInfo
		// Copy the mutable collections before editing the locked snapshot.
		info.ConcurrencyGroups = slices.Clone(info.ConcurrencyGroups)
		membership := make(map[string]int64, len(info.KeyConcurrencyGroups))
		for id, group := range info.KeyConcurrencyGroups {
			membership[id] = group
		}
		info.KeyConcurrencyGroups = membership
		index := slices.IndexFunc(info.ConcurrencyGroups, func(group model.ChannelConcurrencyGroup) bool { return group.ID == groupID })
		if request.Action != "create_concurrency_group" && groupID != 0 && index < 0 {
			return nil, nil, model.ErrChannelKeyEntryRevisionStale
		}
		switch request.Action {
		case "create_concurrency_group":
			if len(info.ConcurrencyGroups) >= model.MaxChannelConcurrencyGroups || info.ConcurrencyGroupSequence == math.MaxInt64 {
				return nil, nil, common.NewMessage("Invalid parameters")
			}
			info.ConcurrencyGroupSequence++
			groupID = info.ConcurrencyGroupSequence
			info.ConcurrencyGroups = append(info.ConcurrencyGroups, model.ChannelConcurrencyGroup{ID: groupID, Name: strings.TrimSpace(*request.Name), MaxConcurrentRequests: *limit})
		case "update_concurrency_group":
			previous := info.ConcurrencyGroups[index]
			info.ConcurrencyGroups[index].Name = strings.TrimSpace(*request.Name)
			info.ConcurrencyGroups[index].MaxConcurrentRequests = *limit
			if previous.MaxConcurrentRequests != *limit {
				for i := range entries {
					if membership[strconv.FormatInt(entries[i].Id, 10)] == groupID {
						if err := current.AdvancePinCompatibleRevision(&entries[i]); err != nil {
							return nil, nil, err
						}
					}
				}
			}
		case "delete_concurrency_group":
			for _, assigned := range membership {
				if assigned == groupID && !request.ConfirmAssigned {
					return nil, nil, common.NewMessage("Confirm deletion of the assigned concurrency group")
				}
			}
			for i := range entries {
				id := strconv.FormatInt(entries[i].Id, 10)
				if membership[id] == groupID {
					delete(membership, id)
					if err := current.AdvancePinCompatibleRevision(&entries[i]); err != nil {
						return nil, nil, err
					}
				}
			}
			info.ConcurrencyGroups = slices.Delete(info.ConcurrencyGroups, index, index+1)
		case "set_key_concurrency_group":
			position, err := channelKeyRequestIndex(request, entries)
			if err != nil {
				return nil, nil, err
			}
			if request.KeyIndex != nil && *request.KeyIndex != position {
				return nil, nil, model.ErrChannelKeyEntryRevisionStale
			}
			if groupID == 0 {
				delete(membership, request.KeyEntryID)
			} else {
				membership[request.KeyEntryID] = groupID
			}
			if err := current.AdvancePinCompatibleRevision(&entries[position]); err != nil {
				return nil, nil, err
			}
		}
		if err := current.ValidateConcurrencyGroups(); err != nil {
			return nil, nil, err
		}
		params := map[string]any{"id": current.Id, "action": request.Action, "group_id": strconv.FormatInt(groupID, 10), "revision": current.ChannelInfo.KeyEntryRevision + 1}
		if request.KeyEntryID != "" {
			params["entry_id"] = request.KeyEntryID
		}
		if _, err := model.EnqueueAuditEventTx(tx, buildAuditDraft(actor, "channel.multi_key_manage", params)); err != nil {
			return nil, nil, err
		}
		return entries, nil, nil
	})
	if err != nil {
		channelKeyManageError(c, err)
		return
	}
	markAuditLogged(c)
	common.ApiSuccess(c, gin.H{"revision": updated.ChannelInfo.KeyEntryRevision, "group_id": strconv.FormatInt(groupID, 10)})
}
