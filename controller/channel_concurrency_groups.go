package controller

import (
	"math"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// channelConcurrencyGroupView is one named shared pool of a multi-key channel.
// Current stays nil when the coordinator sample is unavailable, never zero.
// MemberKeyIDs lists every assigned allocation as a sorted decimal string so an
// editor can echo the whole membership beyond the paginated Key table.
type channelConcurrencyGroupView struct {
	model.ChannelConcurrencyGroup
	AssignedKeys int      `json:"assigned_keys"`
	MemberKeyIDs []string `json:"member_key_ids"`
	Current      *int     `json:"current"`
	Scope        string   `json:"scope"`
	SampleTime   int64    `json:"sample_time"`
}

// channelConcurrencyGroupID renders the group a Key entry belongs to as a
// decimal string, or "" when it keeps its own policy.
func channelConcurrencyGroupID(channel *model.Channel, entryID int64) string {
	if id := channel.ChannelInfo.KeyConcurrencyGroups[strconv.FormatInt(entryID, 10)]; id > 0 {
		return strconv.FormatInt(id, 10)
	}
	return ""
}

// channelConcurrencyGroupViews projects every group with its assigned Key count
// and one live concurrency sample. Members are read from the same snapshot the
// caller already holds, so assigned_keys can never name a retired allocation.
func channelConcurrencyGroupViews(c *gin.Context, channel *model.Channel) []channelConcurrencyGroupView {
	groups := channel.ChannelInfo.ConcurrencyGroups
	result := make([]channelConcurrencyGroupView, 0, len(groups))
	if len(groups) == 0 {
		return result
	}
	ids := make([]int64, 0, len(groups))
	members := make(map[int64][]int64, len(groups))
	for _, group := range groups {
		ids = append(ids, group.ID)
	}
	memberViews := make(map[int64][]string, len(groups))
	for rawID, groupID := range channel.ChannelInfo.KeyConcurrencyGroups {
		entryID, err := strconv.ParseInt(rawID, 10, 64)
		if err != nil || entryID <= 0 {
			continue
		}
		members[groupID] = append(members[groupID], entryID)
		memberViews[groupID] = append(memberViews[groupID], rawID)
	}
	// Stable decimal ordering makes the editor's echo independent of map order.
	for groupID := range memberViews {
		slices.Sort(memberViews[groupID])
	}
	samples := service.ReadChannelConcurrencyGroups(c.Request.Context(), channel.Id, ids, members)
	for _, group := range groups {
		sample := samples[group.ID]
		memberKeyIDs := memberViews[group.ID]
		if memberKeyIDs == nil {
			memberKeyIDs = []string{}
		}
		result = append(result, channelConcurrencyGroupView{
			ChannelConcurrencyGroup: group,
			AssignedKeys:            len(members[group.ID]),
			MemberKeyIDs:            memberKeyIDs,
			Current:                 sample.Current,
			Scope:                   sample.Scope,
			SampleTime:              sample.SampleTime.UnixMilli(),
		})
	}
	return result
}

// isChannelConcurrencyGroupAction reports the actions that mutate the channel's
// group document inside the Key-entry CAS transaction.
func isChannelConcurrencyGroupAction(action string) bool {
	switch action {
	case "create_concurrency_group", "update_concurrency_group", "delete_concurrency_group", "set_key_concurrency_group", "batch_create_concurrency_groups":
		return true
	default:
		return false
	}
}

// channelConcurrencyGroupRequestedKeys validates a submitted membership list
// against the allocation rows the locked mutation holds. A nil list means the
// caller did not specify membership; an explicit empty list is an empty set.
func channelConcurrencyGroupRequestedKeys(ids *[]string, entries []model.ChannelKeyEntry) (map[string]bool, error) {
	if ids == nil {
		return nil, nil
	}
	known := make(map[string]struct{}, len(entries))
	for i := range entries {
		known[strconv.FormatInt(entries[i].Id, 10)] = struct{}{}
	}
	wanted := make(map[string]bool, len(*ids))
	for _, id := range *ids {
		if _, exists := known[id]; !exists {
			return nil, common.NewMessage("Invalid parameters")
		}
		wanted[id] = true
	}
	return wanted, nil
}

// channelConcurrencyGroupAppendKeys trims the submitted credentials and applies
// the same capability gate as append_keys: a provider that cannot hold static
// allocations keeps its managed flow.
func channelConcurrencyGroupAppendKeys(current *model.Channel, appended []ChannelKeyAppend) ([]string, error) {
	if len(appended) == 0 {
		return nil, nil
	}
	if len(appended) > 100 ||
		current.Type == constant.ChannelTypeTaskPlugin ||
		current.Type == constant.ChannelTypeCodex ||
		(current.Type == constant.ChannelTypeVertexAi && current.GetOtherSettings().VertexKeyType == dto.VertexKeyTypeAPIKey) {
		return nil, common.NewMessage("This channel type does not support multiple keys")
	}
	keys := make([]string, 0, len(appended))
	for _, item := range appended {
		key := strings.TrimSpace(item.Key)
		if key == "" {
			return nil, common.NewMessage("Invalid parameters")
		}
		if current.Type == constant.ChannelTypeVertexAi {
			var object map[string]any
			if err := common.UnmarshalJsonStr(key, &object); err != nil || object == nil {
				return nil, common.NewMessage("Invalid parameters")
			}
			encoded, err := common.Marshal(object)
			if err != nil {
				return nil, err
			}
			key = string(encoded)
		} else if strings.ContainsAny(key, "\r\n") {
			return nil, common.NewMessage("Invalid parameters")
		}
		if err := service.CheckSubmittedPluginCredentials(current.Type, current.GetSetting().TaskPluginKey, key, current.Key); err != nil {
			return nil, err
		}
		keys = append(keys, key)
	}
	return keys, nil
}

// appendChannelConcurrencyGroupEntries inserts the submitted credentials inside
// the locked transaction and extends the allocation projection with them. The
// generated IDs are known immediately, so the same transaction can place the
// new rows in a concurrency group.
func appendChannelConcurrencyGroupEntries(tx *gorm.DB, current *model.Channel, entries []model.ChannelKeyEntry, keys []string) ([]model.ChannelKeyEntry, error) {
	if len(keys) == 0 {
		return entries, nil
	}
	next := entries
	for _, key := range keys {
		entry := model.ChannelKeyEntry{Key: key, Status: common.ChannelStatusEnabled}
		if err := model.AppendChannelKeyEntryTx(tx, current, &entry, len(next)); err != nil {
			return nil, err
		}
		next = append(next, entry)
		// ValidateConcurrencyGroups runs inside this same transaction, before
		// persistKeyEntries rebuilds the projection, so the appended allocation
		// must already be visible as a member of this channel.
		current.KeyEntryIDs = append(current.KeyEntryIDs, entry.Id)
		current.KeyEntryRevisions = append(current.KeyEntryRevisions, entry.ConfigRevision)
	}
	return next, nil
}

// assignChannelConcurrencyGroupMembers points every listed entry at groupID and
// reports the entries whose capacity pool changed. Moving an entry out of
// another group rewrites its membership; adopting an entry that kept its own
// pool clears that independent limit so a Key never owns two pools at once.
func assignChannelConcurrencyGroupMembers(entries []model.ChannelKeyEntry, membership map[string]int64, ids map[string]bool, groupID int64) map[string]bool {
	changed := make(map[string]bool, len(ids))
	for i := range entries {
		id := strconv.FormatInt(entries[i].Id, 10)
		if !ids[id] {
			continue
		}
		if membership[id] != groupID {
			changed[id] = true
		}
		membership[id] = groupID
		if entries[i].MaxConcurrentRequests != nil {
			entries[i].MaxConcurrentRequests = nil
			changed[id] = true
		}
	}
	return changed
}

// advanceChannelConcurrencyGroupRevisions bumps strict management CAS for every
// entry whose membership, shared group limit or own limit changed.
func advanceChannelConcurrencyGroupRevisions(entries []model.ChannelKeyEntry, changed map[string]bool) error {
	for i := range entries {
		if !changed[strconv.FormatInt(entries[i].Id, 10)] {
			continue
		}
		if err := model.AdvanceConcurrencyGroupRevision(&entries[i]); err != nil {
			return err
		}
	}
	return nil
}

// channelConcurrencyGroupBatchItems validates a batch create request and returns
// per-item membership sets, rejecting a Key that two items both claim because
// the second assignment would silently overwrite the first.
func channelConcurrencyGroupBatchItems(items []BatchCreateConcurrencyGroupItem, existing []model.ChannelConcurrencyGroup, entries []model.ChannelKeyEntry, sequence int64) ([]map[string]bool, error) {
	if len(items) == 0 || len(items) > model.MaxChannelConcurrencyGroups ||
		len(existing)+len(items) > model.MaxChannelConcurrencyGroups ||
		sequence > math.MaxInt64-int64(len(items)) {
		return nil, common.NewMessage("Invalid parameters")
	}
	taken := make(map[string]bool, len(existing)+len(items))
	for _, group := range existing {
		taken[group.Name] = true
	}
	owner := make(map[string]int)
	result := make([]map[string]bool, len(items))
	for i, item := range items {
		name := strings.TrimSpace(item.Name)
		if name == "" || name != item.Name || taken[name] || utf8.RuneCountInString(name) > 64 ||
			strings.ContainsRune(name, '\x00') ||
			item.MaxConcurrentRequests < 1 || item.MaxConcurrentRequests > dto.MaxChannelConcurrentRequests {
			return nil, common.NewMessage("Invalid parameters")
		}
		taken[name] = true
		wanted, err := channelConcurrencyGroupRequestedKeys(item.KeyEntryIDs, entries)
		if err != nil {
			return nil, err
		}
		if wanted == nil {
			wanted = map[string]bool{}
		}
		for id := range wanted {
			if previous, duplicate := owner[id]; duplicate && previous != i {
				return nil, common.NewMessage("Invalid parameters")
			}
			owner[id] = i
		}
		result[i] = wanted
	}
	return result, nil
}

// handleChannelConcurrencyGroupAction owns every group write. The mutation runs
// inside model.MutateChannelKeyEntries, which is the management CAS path: it
// locks the channel row, checks the expected revision, advances each affected
// Key's ConfigRevision and queues the audit event in the same transaction. New
// admissions resolve the committed pool on their next request; no drain, boot
// retirement or participant state is involved.
func handleChannelConcurrencyGroupAction(c *gin.Context, request MultiKeyManageRequest) {
	if request.ExpectedRevision == nil || *request.ExpectedRevision <= 0 {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	var groupID int64
	switch request.Action {
	case "set_key_concurrency_group":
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
	case "batch_create_concurrency_groups":
		if len(request.ConcurrencyGroups) == 0 || len(request.ConcurrencyGroups) > model.MaxChannelConcurrencyGroups {
			common.ApiErrorT(c, "Invalid parameters")
			return
		}
	case "create_concurrency_group", "update_concurrency_group":
		if request.Name == nil || len(request.MaxConcurrentRequests) == 0 {
			common.ApiErrorT(c, "Invalid parameters")
			return
		}
		if request.Action == "update_concurrency_group" {
			parsed, err := strconv.ParseInt(request.GroupID, 10, 64)
			if err != nil || parsed <= 0 || strconv.FormatInt(parsed, 10) != request.GroupID {
				common.ApiErrorT(c, "Invalid parameters")
				return
			}
			groupID = parsed
		}
	default:
		parsed, err := strconv.ParseInt(request.GroupID, 10, 64)
		if err != nil || parsed <= 0 || strconv.FormatInt(parsed, 10) != request.GroupID {
			common.ApiErrorT(c, "Invalid parameters")
			return
		}
		groupID = parsed
	}
	var limit *int
	if request.Action == "create_concurrency_group" || request.Action == "update_concurrency_group" {
		if common.Unmarshal(request.MaxConcurrentRequests, &limit) != nil || limit == nil ||
			*limit < 1 || *limit > dto.MaxChannelConcurrentRequests {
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
		// Copy the mutable collections before editing the locked snapshot; the
		// transaction must never share a map or slice with a reader snapshot.
		info.ConcurrencyGroups = slices.Clone(info.ConcurrencyGroups)
		membership := make(map[string]int64, len(info.KeyConcurrencyGroups))
		for id, group := range info.KeyConcurrencyGroups {
			membership[id] = group
		}
		info.KeyConcurrencyGroups = membership
		index := slices.IndexFunc(info.ConcurrencyGroups, func(group model.ChannelConcurrencyGroup) bool { return group.ID == groupID })
		if request.Action != "create_concurrency_group" && request.Action != "batch_create_concurrency_groups" && index < 0 {
			return nil, nil, model.ErrChannelKeyEntryRevisionStale
		}
		var params map[string]any
		switch request.Action {
		case "create_concurrency_group", "update_concurrency_group":
			if request.Action == "create_concurrency_group" && (len(info.ConcurrencyGroups) >= model.MaxChannelConcurrencyGroups || info.ConcurrencyGroupSequence == math.MaxInt64) {
				return nil, nil, common.NewMessage("Invalid parameters")
			}
			keys, err := channelConcurrencyGroupAppendKeys(current, request.AppendKeys)
			if err != nil {
				return nil, nil, err
			}
			next, err := appendChannelConcurrencyGroupEntries(tx, current, entries, keys)
			if err != nil {
				return nil, nil, err
			}
			entries = next
			changed := map[string]bool{}
			if request.Action == "create_concurrency_group" {
				info.ConcurrencyGroupSequence++
				groupID = info.ConcurrencyGroupSequence
				info.ConcurrencyGroups = append(info.ConcurrencyGroups, model.ChannelConcurrencyGroup{
					ID:                    groupID,
					Name:                  strings.TrimSpace(*request.Name),
					MaxConcurrentRequests: *limit,
				})
			} else {
				info.ConcurrencyGroups[index].Name = strings.TrimSpace(*request.Name)
				info.ConcurrencyGroups[index].MaxConcurrentRequests = *limit
				// A changed group limit is a capacity change for every member Key:
				// advance their strict CAS revision so a queued request holding the
				// old pool size re-resolves instead of spending a stale limit.
				for i := range entries {
					if membership[strconv.FormatInt(entries[i].Id, 10)] == groupID {
						changed[strconv.FormatInt(entries[i].Id, 10)] = true
					}
				}
			}
			wanted, err := channelConcurrencyGroupRequestedKeys(request.KeyEntryIDs, entries)
			if err != nil {
				return nil, nil, err
			}
			if wanted != nil {
				if request.Action == "update_concurrency_group" {
					// An explicit membership list replaces the current set: a Key that
					// is absent returns to its own saved policy.
					for rawID := range membership {
						if membership[rawID] == groupID && !wanted[rawID] {
							delete(membership, rawID)
							changed[rawID] = true
						}
					}
				}
				for id := range assignChannelConcurrencyGroupMembers(entries, membership, wanted, groupID) {
					changed[id] = true
				}
			}
			if len(keys) > 0 {
				// Rows appended by this write join the same pool they were created
				// for, so one save yields a group with its Keys already inside.
				appended := make(map[string]bool, len(keys))
				for i := len(entries) - len(keys); i < len(entries); i++ {
					appended[strconv.FormatInt(entries[i].Id, 10)] = true
				}
				for id := range assignChannelConcurrencyGroupMembers(entries, membership, appended, groupID) {
					changed[id] = true
				}
			}
			if err := advanceChannelConcurrencyGroupRevisions(entries, changed); err != nil {
				return nil, nil, err
			}
			params = map[string]any{
				"id":       current.Id,
				"action":   request.Action,
				"group_id": strconv.FormatInt(groupID, 10),
				"revision": current.ChannelInfo.KeyEntryRevision + 1,
			}
			if len(keys) > 0 {
				params["added_count"] = len(keys)
			}
			if request.KeyEntryIDs != nil {
				params["requested_members"] = len(*request.KeyEntryIDs)
			}
		case "batch_create_concurrency_groups":
			items := request.ConcurrencyGroups
			assignments, err := channelConcurrencyGroupBatchItems(items, info.ConcurrencyGroups, entries, info.ConcurrencyGroupSequence)
			if err != nil {
				return nil, nil, err
			}
			// Collect top-level and per-row appended credentials together so the
			// combined batch enforces the same 100-key limit and capability gate.
			combinedAppends := make([]ChannelKeyAppend, 0, len(request.AppendKeys))
			combinedAppends = append(combinedAppends, request.AppendKeys...)
			rowAppendCounts := make([]int, len(items))
			for i, item := range items {
				rowAppendCounts[i] = len(item.AppendKeys)
				combinedAppends = append(combinedAppends, item.AppendKeys...)
			}
			keys, err := channelConcurrencyGroupAppendKeys(current, combinedAppends)
			if err != nil {
				return nil, nil, err
			}
			prevEntryCount := len(entries)
			next, err := appendChannelConcurrencyGroupEntries(tx, current, entries, keys)
			if err != nil {
				return nil, nil, err
			}
			entries = next
			createdIDs := make([]string, 0, len(items))
			groupIDs := make([]int64, 0, len(items))
			for _, item := range items {
				info.ConcurrencyGroupSequence++
				info.ConcurrencyGroups = append(info.ConcurrencyGroups, model.ChannelConcurrencyGroup{
					ID:                    info.ConcurrencyGroupSequence,
					Name:                  strings.TrimSpace(item.Name),
					MaxConcurrentRequests: item.MaxConcurrentRequests,
				})
				groupIDs = append(groupIDs, info.ConcurrencyGroupSequence)
				createdIDs = append(createdIDs, strconv.FormatInt(info.ConcurrencyGroupSequence, 10))
			}
			changed := map[string]bool{}
			for i := range assignments {
				for id := range assignChannelConcurrencyGroupMembers(entries, membership, assignments[i], groupIDs[i]) {
					changed[id] = true
				}
			}
			cursor := prevEntryCount
			if topCount := len(request.AppendKeys); topCount > 0 {
				// Top-level appended credentials land in the first created pool for
				// compatibility with callers that submit one shared append list.
				appended := make(map[string]bool, topCount)
				for i := cursor; i < cursor+topCount; i++ {
					appended[strconv.FormatInt(entries[i].Id, 10)] = true
				}
				for id := range assignChannelConcurrencyGroupMembers(entries, membership, appended, groupIDs[0]) {
					changed[id] = true
				}
				cursor += topCount
			}
			for i, count := range rowAppendCounts {
				if count == 0 {
					continue
				}
				appended := make(map[string]bool, count)
				for j := cursor; j < cursor+count; j++ {
					appended[strconv.FormatInt(entries[j].Id, 10)] = true
				}
				for id := range assignChannelConcurrencyGroupMembers(entries, membership, appended, groupIDs[i]) {
					changed[id] = true
				}
				cursor += count
			}
			if err := advanceChannelConcurrencyGroupRevisions(entries, changed); err != nil {
				return nil, nil, err
			}
			groupID = groupIDs[0]
			params = map[string]any{
				"id":          current.Id,
				"action":      request.Action,
				"group_ids":   createdIDs,
				"group_id":    createdIDs[0],
				"group_count": len(createdIDs),
				"revision":    current.ChannelInfo.KeyEntryRevision + 1,
			}
			if len(keys) > 0 {
				params["added_count"] = len(keys)
			}
		case "delete_concurrency_group":
			for _, assigned := range membership {
				if assigned == groupID && !request.ConfirmAssigned {
					return nil, nil, common.NewMessage("Confirm deletion of the assigned concurrency group")
				}
			}
			changed := map[string]bool{}
			for i := range entries {
				id := strconv.FormatInt(entries[i].Id, 10)
				if membership[id] == groupID {
					delete(membership, id)
					changed[id] = true
				}
			}
			if err := advanceChannelConcurrencyGroupRevisions(entries, changed); err != nil {
				return nil, nil, err
			}
			info.ConcurrencyGroups = slices.Delete(info.ConcurrencyGroups, index, index+1)
			params = map[string]any{
				"id":       current.Id,
				"action":   request.Action,
				"group_id": strconv.FormatInt(groupID, 10),
				"revision": current.ChannelInfo.KeyEntryRevision + 1,
			}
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
				if _, exists := current.ConcurrencyGroup(groupID); !exists {
					return nil, nil, model.ErrChannelKeyEntryRevisionStale
				}
				membership[request.KeyEntryID] = groupID
				// Group membership and an independent Key limit are mutually
				// exclusive: the group's shared pool replaces the Key's own.
				entries[position].MaxConcurrentRequests = nil
			}
			if err := model.AdvanceConcurrencyGroupRevision(&entries[position]); err != nil {
				return nil, nil, err
			}
			params = map[string]any{
				"id":       current.Id,
				"action":   request.Action,
				"group_id": strconv.FormatInt(groupID, 10),
				"revision": current.ChannelInfo.KeyEntryRevision + 1,
			}
			if request.KeyEntryID != "" {
				params["entry_id"] = request.KeyEntryID
			}
		}
		if err := current.ValidateConcurrencyGroups(); err != nil {
			return nil, nil, err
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
