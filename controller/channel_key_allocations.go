package controller

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/authz"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

func handleRetireChannelCapacityBoot(c *gin.Context, request MultiKeyManageRequest) {
	if c.GetInt("role") != common.RoleRootUser {
		common.ApiErrorT(c, "Unauthorized, insufficient privileges")
		return
	}
	boot, err := uuid.Parse(request.CapacityBootID)
	if err != nil || boot.String() != request.CapacityBootID || request.ExpectedCapacityGeneration == nil ||
		*request.ExpectedCapacityGeneration <= 0 || !request.ConfirmBootStopped {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	actor := snapshotAuditActor(c)
	err = model.ChannelBudgetTransaction(c.Request.Context(), request.ChannelId, func(tx *gorm.DB) error {
		if err := model.RetireChannelCapacityParticipantTx(tx, request.ChannelId, request.CapacityBootID, *request.ExpectedCapacityGeneration); err != nil {
			return err
		}
		draft := buildAuditDraft(actor, "channel.multi_key_manage", map[string]any{
			"id": request.ChannelId, "action": request.Action, "boot_id": request.CapacityBootID,
			"capacity_generation": *request.ExpectedCapacityGeneration, "confirmed_stopped": true,
		})
		_, err := model.EnqueueAuditEventTx(tx, draft)
		return err
	})
	if err != nil {
		channelKeyManageError(c, err)
		return
	}
	markAuditLogged(c)
	if err := service.FenceRetiredChannelCapacityBoot(c.Request.Context(), request.ChannelId, request.CapacityBootID); err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{"capacity_boot_id": request.CapacityBootID, "retired": true})
}

func channelKeyManageError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, model.ErrChannelKeyEntryRevisionStale), errors.Is(err, model.ErrChannelKeyEntriesAmbiguous), errors.Is(err, model.ErrBudgetStaleVersion), errors.Is(err, model.ErrBudgetAttemptConflict):
		common.ApiErrorStatus(c, http.StatusConflict, common.NewMessage("Channel key configuration changed, reload and retry"), gin.H{"error_code": "channel_key_revision_conflict"})
	default:
		common.ApiError(c, err)
	}
}

// applyManagedChannelStatus reproduces the legacy channel transitions for one
// Key management action inside the caller's locked entry mutation: losing every
// enabled allocation marks the channel unavailable (a manual channel disable is
// kept), and enabling an allocation restores a channel that only the all-keys
// rule disabled. The entry set passed in is the authoritative post-change
// projection, so the reason written never contradicts the resulting status.
func applyManagedChannelStatus(current *model.Channel, entries []model.ChannelKeyEntry, disabling bool) {
	if !current.ChannelInfo.IsMultiKey {
		return
	}
	enabled := slices.ContainsFunc(entries, func(entry model.ChannelKeyEntry) bool {
		return entry.Status == common.ChannelStatusEnabled
	})
	info := current.GetOtherInfo()
	if !enabled {
		// Same rule as the legacy disable helper: only an enabled channel turns
		// into the all-keys-disabled state, and only then is that reason written.
		// A manual or unrelated automatic disable keeps its own status and reason,
		// so a later enable cannot mistake it for key exhaustion.
		if current.Status != common.ChannelStatusEnabled {
			return
		}
		current.Status = common.ChannelStatusManuallyDisabled
		info["status_reason"] = model.ChannelStatusReasonAllKeysDisabled
		info["status_time"] = common.GetTimestamp()
		current.SetOtherInfo(info)
		return
	}
	if disabling || info["status_reason"] != model.ChannelStatusReasonAllKeysDisabled {
		return
	}
	if current.Status == common.ChannelStatusManuallyDisabled || current.Status == common.ChannelStatusAutoDisabled {
		current.Status = common.ChannelStatusEnabled
		info["status_reason"] = ""
		info["status_time"] = common.GetTimestamp()
		current.SetOtherInfo(info)
	}
}

// decodeKeyRoutingInt validates a JSON number from a routing settings payload:
// only integral values inside the exact integer range are accepted, so null
// (clearing an override), 0 and fractional or out-of-range numbers differ.
func decodeKeyRoutingInt(value any) (int64, bool) {
	var text string
	switch number := value.(type) {
	case json.Number:
		text = number.String()
	case float64:
		if math.IsNaN(number) || math.IsInf(number, 0) || number != math.Trunc(number) || math.Abs(number) > 9007199254740992 {
			return 0, false
		}
		return int64(number), true
	default:
		return 0, false
	}
	if integer, err := strconv.ParseInt(text, 10, 64); err == nil {
		return integer, true
	}
	float, err := strconv.ParseFloat(text, 64)
	if err != nil || float != math.Trunc(float) || math.Abs(float) > 9007199254740992 {
		return 0, false
	}
	return int64(float), true
}

func channelKeyRequestIndex(request MultiKeyManageRequest, entries []model.ChannelKeyEntry) (int, error) {
	if request.KeyEntryID != "" {
		id, err := strconv.ParseInt(request.KeyEntryID, 10, 64)
		if err != nil || id <= 0 || strconv.FormatInt(id, 10) != request.KeyEntryID {
			return -1, common.NewMessage("Invalid channel key allocation ID")
		}
		for i := range entries {
			if entries[i].Id == id {
				if request.ExpectedRev == nil || *request.ExpectedRev <= 0 || entries[i].ConfigRevision != *request.ExpectedRev {
					return -1, model.ErrChannelKeyEntryRevisionStale
				}
				return i, nil
			}
		}
		return -1, model.ErrChannelKeyEntryNotFound
	}
	if request.KeyIndex == nil || *request.KeyIndex < 0 || *request.KeyIndex >= len(entries) {
		return -1, common.NewMessage("Key index out of range")
	}
	seen := map[string]bool{}
	for _, entry := range entries {
		if seen[entry.Key] {
			return -1, model.ErrChannelKeyEntriesAmbiguous
		}
		seen[entry.Key] = true
	}
	return *request.KeyIndex, nil
}

type channelKeyDedupGroup struct {
	SurvivorID         string                   `json:"survivor_id"`
	EntryIDs           []string                 `json:"entry_ids"`
	MergedPeriodUsed   int64                    `json:"merged_period_used"`
	MergedLifetimeUsed int64                    `json:"merged_lifetime_used"`
	LimitQuota         *int64                   `json:"limit_quota,omitempty"`
	Skipped            []channelKeyDedupSkipped `json:"skipped"`
}
type channelKeyDedupSkipped struct {
	ID     string `json:"id"`
	Reason string `json:"reason"`
}
type channelKeyDedupPlan struct {
	Revision       int64                  `json:"revision"`
	PreviewToken   string                 `json:"preview_token"`
	Applied        bool                   `json:"applied"`
	Groups         []channelKeyDedupGroup `json:"groups"`
	SkippedEntries int                    `json:"skipped_entries"`
	RetiredEntries int                    `json:"retired_entries"`
	MergedGroups   int                    `json:"merged_groups"`
}

func channelKeyDedupPreview(tx *gorm.DB, ch *model.Channel, entries []model.ChannelKeyEntry) (channelKeyDedupPlan, map[int64]model.ChannelBudgetAccount, error) {
	plan := channelKeyDedupPlan{Revision: ch.ChannelInfo.KeyEntryRevision, Groups: []channelKeyDedupGroup{}}
	var rows []model.ChannelBudgetAccount
	if err := tx.Where("channel_id = ? AND scope_type = ?", ch.Id, model.BudgetScopeKey).Order("scope_id").Find(&rows).Error; err != nil {
		return plan, nil, err
	}
	accounts := map[int64]model.ChannelBudgetAccount{}
	for _, row := range rows {
		accounts[row.ScopeId] = row
	}
	grouped := map[string][]model.ChannelKeyEntry{}
	var order []string
	for _, entry := range entries {
		account := accounts[entry.Id]
		models := entry.KeyModels()
		slices.Sort(models)
		protocol, err := dto.NormalizeChannelUpstreamProtocol(entry.UpstreamProtocol)
		if err != nil {
			return plan, nil, err
		}
		mappingMode, err := model.NormalizeKeyModelMappingMode(entry.ModelMappingMode, entry.ModelMapping)
		if err != nil {
			return plan, nil, err
		}
		var mapping map[string]string
		if entry.ModelMapping != "" {
			if err := common.UnmarshalJsonStr(entry.ModelMapping, &mapping); err != nil {
				return plan, nil, err
			}
		}
		policy := struct {
			Protocol    string
			MappingMode string
			Key         string
			Owner       int
			Scope       string
			Models      []string
			Mapping     map[string]string
			Name        string
			Remark      string
			Concurrency *int
			Status      int
			Reason      string
			Enabled     bool
			Limit       int64
		}{protocol, mappingMode, entry.Key, entry.BoundUserId, entry.ScopeMode, models, mapping, entry.Name, entry.Remark, entry.MaxConcurrentRequests, entry.Status, entry.DisabledReason, account.Enabled, account.LimitQuota}
		data, err := common.Marshal(policy)
		if err != nil {
			return plan, nil, err
		}
		hash := sha256.Sum256(data)
		key := hex.EncodeToString(hash[:])
		if _, ok := grouped[key]; !ok {
			order = append(order, key)
		}
		grouped[key] = append(grouped[key], entry)
	}
	for _, key := range order {
		group := grouped[key]
		if len(group) < 2 {
			continue
		}
		slices.SortFunc(group, func(a, b model.ChannelKeyEntry) int {
			if a.Id < b.Id {
				return -1
			}
			if a.Id > b.Id {
				return 1
			}
			return 0
		})
		preview := channelKeyDedupGroup{EntryIDs: []string{}, Skipped: []channelKeyDedupSkipped{}}
		for _, entry := range group {
			live, err := model.HasLiveChannelBudgetReservationsTx(tx, entry.Id)
			if err != nil {
				return plan, nil, err
			}
			if live || accounts[entry.Id].ReservedQuota > 0 {
				preview.Skipped = append(preview.Skipped, channelKeyDedupSkipped{strconv.FormatInt(entry.Id, 10), "Key allocation has active requests or tasks"})
				plan.SkippedEntries++
				continue
			}
			preview.EntryIDs = append(preview.EntryIDs, strconv.FormatInt(entry.Id, 10))
			account := accounts[entry.Id]
			if preview.MergedPeriodUsed > common.MaxWalletQuota-account.PeriodUsedQuota || preview.MergedLifetimeUsed > common.MaxWalletQuota-account.LifetimeUsedQuota {
				return plan, nil, model.ErrBudgetConfigInvalid
			}
			preview.MergedPeriodUsed += account.PeriodUsedQuota
			preview.MergedLifetimeUsed += account.LifetimeUsedQuota
		}
		if len(preview.EntryIDs) > 0 {
			preview.SurvivorID = preview.EntryIDs[0]
		}
		if accounts[group[0].Id].Enabled {
			limit := accounts[group[0].Id].LimitQuota
			preview.LimitQuota = &limit
		}
		plan.Groups = append(plan.Groups, preview)
	}
	// Snapshot token hashes credential fingerprints and current accounting state;
	// no raw credential enters the token or response. Apply recomputes under lock.
	type state struct {
		ID          int64
		Revision    int64
		Fingerprint string
		Account     model.ChannelBudgetAccount
	}
	snapshot := make([]state, 0, len(entries))
	for _, entry := range entries {
		snapshot = append(snapshot, state{entry.Id, entry.ConfigRevision, model.ChannelKeyFingerprint(entry.Key), accounts[entry.Id]})
	}
	data, err := common.Marshal(struct {
		Revision int64
		Entries  []state
		Groups   []channelKeyDedupGroup
	}{ch.ChannelInfo.KeyEntryRevision, snapshot, plan.Groups})
	if err != nil {
		return plan, nil, err
	}
	hash := sha256.Sum256(data)
	plan.PreviewToken = hex.EncodeToString(hash[:])
	return plan, accounts, nil
}

func isChannelKeyAllocationAction(action string) bool {
	switch action {
	case "set_key_configuration":
		return true
	case "append_keys":
		return true
	case "disable_key", "enable_key", "enable_all_keys", "disable_all_keys", "delete_key", "delete_disabled_keys", "set_key_models", "set_key_model_mapping", "set_key_name", "set_key_remark", "set_key_protocol", "set_key_concurrency", "set_key_routing", "set_key_user", "set_key_quota", "reset_key_quota", "deduplicate_keys", "reorder_keys":
		return true
	default:
		return false
	}
}

func handleChannelKeyAllocationAction(c *gin.Context, channel *model.Channel, request MultiKeyManageRequest) bool {
	if !isChannelKeyAllocationAction(request.Action) {
		return false
	}
	if request.Action == "set_key_configuration" {
		handleChannelKeyConfiguration(c, channel, request)
		return true
	}
	if request.Action == "append_keys" {
		if !authz.Can(c.GetInt("id"), c.GetInt("role"), authz.ChannelWrite) {
			common.ApiErrorStatus(c, http.StatusForbidden, common.NewMessage("No permission to perform this action"), nil)
			return true
		}
		if !middleware.RequireAccessTokenScope(c, authz.ChannelWrite) {
			return true
		}
		if len(request.AppendKeys) == 0 || len(request.AppendKeys) > 100 || request.ExpectedRevision == nil || *request.ExpectedRevision <= 0 {
			common.ApiErrorT(c, "Invalid parameters")
			return true
		}
	}
	if request.Action == "set_key_model_mapping" && (request.KeyEntryID == "" || request.ModelMapping == nil) {
		common.ApiErrorT(c, "Invalid parameters")
		return true
	}
	if request.Action == "set_key_name" && (request.KeyEntryID == "" || request.Name == nil || request.ExpectedRev == nil || *request.ExpectedRev <= 0 ||
		(request.ExpectedRevision != nil && *request.ExpectedRevision <= 0)) {
		common.ApiErrorT(c, "Invalid parameters")
		return true
	}
	if request.Action == "set_key_remark" && (request.KeyEntryID == "" || request.Remark == nil || request.ExpectedRev == nil || *request.ExpectedRev <= 0 ||
		(request.ExpectedRevision != nil && *request.ExpectedRevision <= 0)) {
		common.ApiErrorT(c, "Invalid parameters")
		return true
	}
	var concurrency *int
	var routingPriority *int64
	var routingWeight *uint
	if request.Action == "set_key_routing" {
		if request.KeyEntryID == "" || request.ExpectedRev == nil || *request.ExpectedRev <= 0 ||
			(request.ExpectedRevision != nil && *request.ExpectedRevision <= 0) || len(request.Priority) == 0 || len(request.Weight) == 0 {
			common.ApiErrorT(c, "Invalid parameters")
			return true
		}
		decodeSetting := func(raw json.RawMessage) (any, bool) {
			if string(bytes.TrimSpace(raw)) == "null" {
				return nil, true
			}
			decoder := json.NewDecoder(bytes.NewReader(raw))
			decoder.UseNumber()
			var value any
			if err := decoder.Decode(&value); err != nil {
				return nil, false
			}
			if _, ok := value.(json.Number); !ok {
				return nil, false
			}
			return value, true
		}
		priority, priorityOK := decodeSetting(request.Priority)
		weight, weightOK := decodeSetting(request.Weight)
		if !priorityOK || !weightOK {
			common.ApiErrorT(c, "Invalid parameters")
			return true
		}
		if priority != nil {
			value, ok := decodeKeyRoutingInt(priority)
			if !ok || value < -model.MaxKeyRoutingPriority || value > model.MaxKeyRoutingPriority {
				common.ApiErrorT(c, "Invalid parameters")
				return true
			}
			routingPriority = &value
		}
		if weight != nil {
			value, ok := decodeKeyRoutingInt(weight)
			if !ok || value < 0 || value > model.MaxKeyRoutingWeight {
				common.ApiErrorT(c, "Invalid parameters")
				return true
			}
			converted := uint(value)
			routingWeight = &converted
		}
	}
	if request.Action == "set_key_concurrency" {
		if request.KeyEntryID == "" || request.ExpectedRev == nil || *request.ExpectedRev <= 0 ||
			(request.ExpectedRevision != nil && *request.ExpectedRevision <= 0) || len(request.MaxConcurrentRequests) == 0 ||
			common.Unmarshal(request.MaxConcurrentRequests, &concurrency) != nil ||
			(concurrency != nil && (*concurrency < 0 || *concurrency > dto.MaxChannelConcurrentRequests)) {
			common.ApiErrorT(c, "Invalid parameters")
			return true
		}
	}
	gated := request.Action == "set_key_quota" || request.Action == "reset_key_quota" || request.Action == "deduplicate_keys"
	if gated && !model.ChannelBudgetsEnabled() {
		channelKeyManageError(c, model.ErrChannelAllocationsInactive)
		return true
	}
	expected := int64(0)
	if request.ExpectedRevision != nil {
		expected = *request.ExpectedRevision
	}
	switch request.Action {
	case "enable_all_keys", "disable_all_keys", "delete_disabled_keys", "reorder_keys":
		if request.ExpectedRevision == nil || expected <= 0 {
			channelKeyManageError(c, model.ErrChannelKeyEntryRevisionStale)
			return true
		}
	case "deduplicate_keys":
		if request.Apply && (request.ExpectedRevision == nil || expected <= 0) {
			channelKeyManageError(c, model.ErrChannelKeyEntryRevisionStale)
			return true
		}
	}
	protocol := ""
	if request.Action == "set_key_protocol" {
		// This action never falls back to positional legacy mutation.
		if request.KeyEntryID == "" || request.ExpectedRev == nil || *request.ExpectedRev <= 0 || request.UpstreamProtocol == nil ||
			(request.ExpectedRevision != nil && *request.ExpectedRevision <= 0) {
			common.ApiErrorT(c, "Invalid parameters")
			return true
		}
		var err error
		protocol, err = dto.NormalizeChannelUpstreamProtocol(*request.UpstreamProtocol)
		if err != nil {
			common.ApiErrorT(c, "Invalid parameters")
			return true
		}
	}
	var budget *model.ChannelBudgetView
	var preview channelKeyDedupPlan
	var removedKeys []string
	var protocolResult gin.H
	var nameResult gin.H
	var remarkResult gin.H
	var concurrencyResult gin.H
	var routingResult gin.H
	auditActor := snapshotAuditActor(c)
	updated, err := model.MutateChannelKeyEntries(c.Request.Context(), channel.Id, expected, func(tx *gorm.DB, current *model.Channel, entries []model.ChannelKeyEntry) ([]model.ChannelKeyEntry, []model.ChannelKeyEntry, error) {
		if request.Action == "append_keys" {
			// Match the static-allocation shortcut's capability gate on the locked
			// provider. Managed logins and single-only providers keep their own flow.
			if current.Type == constant.ChannelTypeTaskPlugin || current.Type == constant.ChannelTypeCodex ||
				(current.Type == constant.ChannelTypeVertexAi && current.GetOtherSettings().VertexKeyType == dto.VertexKeyTypeAPIKey) {
				return nil, nil, common.NewMessage("This channel type does not support multiple keys")
			}
			next := slices.Clone(entries)
			for _, input := range request.AppendKeys {
				key := strings.TrimSpace(input.Key)
				if key == "" {
					return nil, nil, common.NewMessage("Invalid parameters")
				}
				if current.Type == constant.ChannelTypeVertexAi {
					var object map[string]any
					if err := common.UnmarshalJsonStr(key, &object); err != nil || object == nil {
						return nil, nil, common.NewMessage("Invalid parameters")
					}
					encoded, err := common.Marshal(object)
					if err != nil {
						return nil, nil, err
					}
					key = string(encoded)
				} else if strings.ContainsAny(key, "\r\n") {
					return nil, nil, common.NewMessage("Invalid parameters")
				}
				if err := service.CheckSubmittedPluginCredentials(current.Type, current.GetSetting().TaskPluginKey, key, current.Key); err != nil {
					return nil, nil, err
				}
				entry := model.ChannelKeyEntry{Key: key, Status: common.ChannelStatusEnabled}
				if err := entry.SetName(input.Name); err != nil {
					return nil, nil, err
				}
				if err := entry.SetRemark(input.Remark); err != nil {
					return nil, nil, err
				}
				next = append(next, entry)
			}
			current.ChannelInfo.IsMultiKey = true
			if current.ChannelInfo.MultiKeyMode == "" {
				current.ChannelInfo.MultiKeyMode = constant.MultiKeyModeRandom
			}
			// No credential or free-form metadata enters the audit. An audit or
			// allocation failure rolls back the entire batch, including conversion.
			draft := buildAuditDraft(auditActor, "channel.multi_key_manage", map[string]any{"id": current.Id, "action": request.Action, "added_count": len(request.AppendKeys), "revision": current.ChannelInfo.KeyEntryRevision + 1})
			if _, err := model.EnqueueAuditEventTx(tx, draft); err != nil {
				return nil, nil, err
			}
			return next, nil, nil
		}
		if request.Action == "deduplicate_keys" {
			var accounts map[int64]model.ChannelBudgetAccount
			var err error
			preview, accounts, err = channelKeyDedupPreview(tx, current, entries)
			if err != nil {
				return nil, nil, err
			}
			if !request.Apply {
				return nil, nil, nil
			}
			if request.PreviewToken == "" || request.PreviewToken != preview.PreviewToken {
				return nil, nil, model.ErrChannelKeyEntryRevisionStale
			}
			retire := map[int64]int64{}
			// Establish the common account before sorted key-account merge operations.
			if _, err := model.EnsureChannelBudgetAccountTx(tx, model.BudgetScopeChannel, int64(current.Id), current.Id); err != nil {
				return nil, nil, err
			}
			for _, group := range preview.Groups {
				if len(group.EntryIDs) < 2 {
					continue
				}
				target, _ := strconv.ParseInt(group.SurvivorID, 10, 64)
				for _, idString := range group.EntryIDs[1:] {
					source, _ := strconv.ParseInt(idString, 10, 64)
					if _, err := model.MergeChannelBudgetAccountsTx(tx, model.BudgetMergeRequest{SourceScope: model.BudgetScopeKey, SourceID: source, TargetScope: model.BudgetScopeKey, TargetID: target, SourceEpoch: accounts[source].ResetEpoch, TargetEpoch: accounts[target].ResetEpoch}); err != nil {
						return nil, nil, err
					}
					retire[source] = target
					preview.RetiredEntries++
				}
				preview.MergedGroups++
			}
			next := make([]model.ChannelKeyEntry, 0, len(entries))
			var retired []model.ChannelKeyEntry
			for _, entry := range entries {
				if target, ok := retire[entry.Id]; ok {
					entry.MergedIntoId = target
					retired = append(retired, entry)
				} else {
					next = append(next, entry)
				}
			}
			preview.Applied = true
			return next, retired, nil
		}
		if request.Action == "reorder_keys" {
			if request.KeyEntryIDs == nil || len(*request.KeyEntryIDs) != len(entries) {
				return nil, nil, model.ErrChannelKeyEntryRevisionStale
			}
			byID := map[string]model.ChannelKeyEntry{}
			for _, entry := range entries {
				byID[strconv.FormatInt(entry.Id, 10)] = entry
			}
			next := make([]model.ChannelKeyEntry, 0, len(entries))
			for _, id := range *request.KeyEntryIDs {
				entry, ok := byID[id]
				if !ok {
					return nil, nil, model.ErrChannelKeyEntryRevisionStale
				}
				delete(byID, id)
				next = append(next, entry)
			}
			return next, nil, nil
		}
		if request.Action == "enable_all_keys" || request.Action == "disable_all_keys" || request.Action == "delete_disabled_keys" {
			next := make([]model.ChannelKeyEntry, 0, len(entries))
			var retired []model.ChannelKeyEntry
			for _, entry := range entries {
				if request.Action == "delete_disabled_keys" && entry.Status == common.ChannelStatusAutoDisabled {
					retired = append(retired, entry)
					removedKeys = append(removedKeys, entry.Key)
					continue
				}
				if request.Action != "delete_disabled_keys" {
					entry.Status = common.ChannelStatusEnabled
					if request.Action == "disable_all_keys" {
						entry.Status = common.ChannelStatusManuallyDisabled
					}
					entry.DisabledReason = ""
					entry.DisabledTime = 0
					entry.ConfigRevision++
				}
				next = append(next, entry)
			}
			if request.Action != "delete_disabled_keys" {
				applyManagedChannelStatus(current, next, request.Action == "disable_all_keys")
			}
			return next, retired, nil
		}
		index, err := channelKeyRequestIndex(request, entries)
		if err != nil {
			return nil, nil, err
		}
		if (request.Action == "set_key_protocol" || request.Action == "set_key_name" || request.Action == "set_key_remark" || request.Action == "set_key_concurrency") && request.KeyIndex != nil && *request.KeyIndex != index {
			return nil, nil, model.ErrChannelKeyEntryRevisionStale
		}
		entry := &entries[index]
		switch request.Action {
		case "disable_key":
			entry.Status = common.ChannelStatusManuallyDisabled
			entry.DisabledReason = ""
			entry.DisabledTime = common.GetTimestamp()
			applyManagedChannelStatus(current, entries, true)
		case "enable_key":
			entry.Status = common.ChannelStatusEnabled
			entry.DisabledReason = ""
			entry.DisabledTime = 0
			applyManagedChannelStatus(current, entries, false)
		case "delete_key":
			removedKeys = append(removedKeys, entry.Key)
			retired := *entry
			return append(entries[:index:index], entries[index+1:]...), []model.ChannelKeyEntry{retired}, nil
		case "set_key_models":
			if request.ScopeMode != nil && *request.ScopeMode != "all" && *request.ScopeMode != "allowlist" {
				return nil, nil, common.NewMessage("invalid channel key model scope")
			}
			if request.AddModels && (request.KeyEntryID == "" || request.ExpectedRev == nil) {
				return nil, nil, model.ErrChannelKeyEntryRevisionStale
			}
			previousScopeMode := entry.ScopeMode
			previousModels := entry.KeyModels()
			models := normalizeModelNames(request.Models)
			if request.AddModels {
				models = mergeModelNames(previousModels, models)
			}
			// Additions expand the channel catalog, but must not create an owned
			// list on a list-free all-mode Key: every nonempty list is a scope.
			if !request.AddModels || previousScopeMode != "all" || len(previousModels) > 0 {
				if err := entry.SetKeyModels(models); err != nil {
					return nil, nil, err
				}
				if request.AddModels {
					entry.ScopeMode = previousScopeMode
				}
			}
			if request.ScopeMode != nil && !request.AddModels {
				// SetKeyModels infers legacy empty selections as all. An explicit
				// empty allowlist instead stays deny-all.
				entry.ScopeMode = *request.ScopeMode
			}
			if (entry.ScopeMode == "allowlist" || request.AddModels) && len(models) > 0 {
				// Preserve manual models and their order; only the selected Key's
				// explicit allowlist adds names to the shared catalog.
				current.Models = strings.Join(mergeModelNames(current.GetModels(), models), ",")
			}
		case "set_key_model_mapping":
			var modes []string
			if request.ModelMappingMode != nil {
				modes = []string{*request.ModelMappingMode}
			}
			if err := entry.SetModelMapping(*request.ModelMapping, current, modes...); err != nil {
				return nil, nil, err
			}
			if request.Models != nil {
				// An explicit prefix-conversion draft replaces only this Key's
				// allowlist in the same transaction as its mapping. Shared
				// catalog IDs stay available to sibling allocations.
				models := normalizeModelNames(request.Models)
				encoded, err := common.Marshal(models)
				if err != nil {
					return nil, nil, err
				}
				entry.Models = string(encoded)
				entry.ScopeMode = "allowlist"
				current.Models = strings.Join(mergeModelNames(current.GetModels(), models), ",")
			} else if entry.ModelMapping != "" && (request.PreserveModels == nil || !*request.PreserveModels) {
				var mapping map[string]string
				if err := common.UnmarshalJsonStr(entry.ModelMapping, &mapping); err != nil {
					return nil, nil, err
				}
				sources := make([]string, 0, len(mapping))
				for source := range mapping {
					sources = append(sources, source)
				}
				slices.Sort(sources)
				// A mapping Save on an all-mode Key with no saved list must not
				// write the aliases as its own allowlist, which would narrow the
				// Key to those names. The aliases still join the channel catalog
				// below, so the Key keeps serving them. Keys that already own a
				// list (or an explicit allowlist) keep today's merge.
				if entry.ScopeMode == "allowlist" || len(entry.KeyModels()) > 0 {
					models, err := common.Marshal(mergeModelNames(entry.KeyModels(), sources))
					if err != nil {
						return nil, nil, err
					}
					// Keep existing order and scope: SetKeyModels sorts the whole
					// list and infers a scope, while a mapping Save only adds
					// source IDs.
					entry.Models = string(models)
				}
				current.Models = strings.Join(mergeModelNames(current.GetModels(), sources), ",")
			}
		case "set_key_concurrency":
			entry.MaxConcurrentRequests = concurrency
			// An independent Key pool and a shared group are mutually exclusive
			// capacity identities; setting one clears the other so a Key never
			// spends two pools at once. The membership map is pruned here, inside
			// the same locked mutation that persists the new limit.
			if concurrency != nil {
				delete(current.ChannelInfo.KeyConcurrencyGroups, strconv.FormatInt(entry.Id, 10))
				if len(current.ChannelInfo.KeyConcurrencyGroups) == 0 {
					current.ChannelInfo.KeyConcurrencyGroups = nil
				}
			}
		case "set_key_routing":
			entry.Priority = routingPriority
			entry.Weight = routingWeight
		case "set_key_name":
			if err := entry.SetName(*request.Name); err != nil {
				return nil, nil, err
			}
		case "set_key_remark":
			if err := entry.SetRemark(*request.Remark); err != nil {
				return nil, nil, err
			}
			if request.Reason != nil {
				// MySQL TEXT is limited to 65,535 bytes; never accept a value
				// that one supported database would truncate or reject.
				if len(*request.Reason) > 65535 || !utf8.ValidString(*request.Reason) || strings.ContainsRune(*request.Reason, '\x00') {
					return nil, nil, common.NewMessage("Invalid parameters")
				}
				// Enabled allocations clear disabled metadata when projected back
				// into legacy channel edits. Reject rather than silently lose input.
				if entry.Status == common.ChannelStatusEnabled && *request.Reason != "" {
					return nil, nil, common.NewMessage("Disable this key before editing its disabled reason.")
				}
				entry.DisabledReason = *request.Reason
			}
		case "set_key_protocol":
			if current.Type != constant.ChannelTypeOpenAI && current.Type != constant.ChannelTypeAnthropic {
				return nil, nil, common.NewMessage("Invalid parameters")
			}
			entry.UpstreamProtocol = protocol
		case "set_key_user":
			if request.UserId == nil || *request.UserId < 0 {
				return nil, nil, common.NewMessage("No user specified to bind")
			}
			if *request.UserId > 0 {
				var count int64
				if err := tx.Model(&model.User{}).Where("id = ?", *request.UserId).Count(&count).Error; err != nil {
					return nil, nil, err
				}
				if count != 1 {
					return nil, nil, common.NewMessage("User does not exist")
				}
			}
			entry.BoundUserId = *request.UserId
		case "set_key_quota", "reset_key_quota":
			if request.KeyEntryID == "" || request.ExpectedConfigVersion == nil || *request.ExpectedConfigVersion < 0 {
				return nil, nil, model.ErrBudgetConfigInvalid
			}
			if _, err := model.EnsureChannelBudgetAccountTx(tx, model.BudgetScopeChannel, int64(current.Id), current.Id); err != nil {
				return nil, nil, err
			}
			if request.Action == "set_key_quota" {
				if request.Enabled == nil || request.LimitQuota == nil {
					return nil, nil, model.ErrBudgetConfigInvalid
				}
				budget, err = model.SetChannelBudgetLimitTx(tx, model.BudgetScopeKey, entry.Id, *request.ExpectedConfigVersion, *request.Enabled, *request.LimitQuota)
			} else {
				budget, err = model.ResetChannelBudgetUsageTx(tx, model.BudgetResetRequest{Scope: model.BudgetScopeKey, ScopeID: entry.Id, ExpectedVersion: *request.ExpectedConfigVersion, OperationID: request.OperationID})
			}
			if err != nil {
				return nil, nil, err
			}
			return nil, nil, nil
		}
		entry.ConfigRevision++
		ensureAudit := request.Action == "set_key_models" || request.Action == "set_key_model_mapping" || request.Action == "set_key_protocol" || request.Action == "set_key_name" || request.Action == "set_key_remark" || request.Action == "set_key_concurrency" || request.Action == "set_key_routing"
		if ensureAudit {
			// persistKeyEntries advances the list revision once after this callback.
			// The audit, catalog, scope and abilities share its transaction, so any
			// later persistence failure also removes this audit obligation.
			params := map[string]any{
				"id":       current.Id,
				"action":   request.Action,
				"entry_id": strconv.FormatInt(entry.Id, 10),
				"revision": current.ChannelInfo.KeyEntryRevision + 1,
			}
			if request.Action == "set_key_model_mapping" {
				params["fields"] = []string{"model_mapping", "model_mapping_mode"}
				params["mode"] = entry.ModelMappingMode
				if request.Models != nil {
					params["fields"] = []string{"model_mapping", "model_mapping_mode", "models", "scope_mode"}
				}
			}
			if request.Action == "set_key_protocol" {
				params["upstream_protocol"] = entry.UpstreamProtocol
				params["rev"] = entry.ConfigRevision
				protocolResult = gin.H{"revision": current.ChannelInfo.KeyEntryRevision + 1, "key_entry_id": request.KeyEntryID, "rev": entry.ConfigRevision, "upstream_protocol": entry.UpstreamProtocol}
			}
			if request.Action == "set_key_name" {
				params["fields"] = []string{"name"}
				params["rev"] = entry.ConfigRevision
				nameResult = gin.H{"revision": current.ChannelInfo.KeyEntryRevision + 1, "key_entry_id": request.KeyEntryID, "rev": entry.ConfigRevision, "name": entry.Name}
			}
			if request.Action == "set_key_remark" {
				fields := []string{"remark"}
				if request.Reason != nil {
					fields = append(fields, "reason")
				}
				params["fields"] = fields
				params["rev"] = entry.ConfigRevision
				remarkResult = gin.H{"revision": current.ChannelInfo.KeyEntryRevision + 1, "key_entry_id": request.KeyEntryID, "rev": entry.ConfigRevision, "remark": entry.Remark, "reason": entry.DisabledReason}
			}
			if request.Action == "set_key_concurrency" {
				params["fields"] = []string{"max_concurrent_requests"}
				params["rev"] = entry.ConfigRevision
				concurrencyResult = gin.H{"revision": current.ChannelInfo.KeyEntryRevision + 1, "key_entry_id": request.KeyEntryID, "rev": entry.ConfigRevision, "max_concurrent_requests": entry.MaxConcurrentRequests}
			}
			if request.Action == "set_key_routing" {
				params["fields"] = []string{"priority", "weight"}
				params["rev"] = entry.ConfigRevision
				routingResult = gin.H{"revision": current.ChannelInfo.KeyEntryRevision + 1, "key_entry_id": request.KeyEntryID, "rev": entry.ConfigRevision, "priority": entry.Priority, "weight": entry.Weight}
			}
			draft := buildAuditDraft(auditActor, "channel.multi_key_manage", params)
			if _, err := model.EnqueueAuditEventTx(tx, draft); err != nil {
				return nil, nil, err
			}
		}
		return entries, nil, nil
	})
	if err != nil {
		channelKeyManageError(c, err)
		return true
	}
	if request.Action == "deduplicate_keys" && !request.Apply {
		markAuditLogged(c)
		common.ApiSuccess(c, preview)
		return true
	}
	if request.Action == "append_keys" || request.Action == "set_key_models" || request.Action == "set_key_model_mapping" || request.Action == "set_key_protocol" || request.Action == "set_key_name" || request.Action == "set_key_remark" || request.Action == "set_key_concurrency" || request.Action == "set_key_routing" {
		markAuditLogged(c)
	} else {
		recordManageAudit(c, "channel.multi_key_manage", map[string]any{"id": channel.Id, "action": request.Action, "entry_id": request.KeyEntryID, "revision": updated.ChannelInfo.KeyEntryRevision})
	}
	if request.Action != "append_keys" {
		closeActiveChannelWebSockets([]int{channel.Id})
	}
	if len(removedKeys) > 0 {
		service.RevokeRemovedChannelCredentials(updated, channel.Key, updated.Key)
	}
	if budget != nil {
		common.ApiSuccess(c, budget)
	} else if request.Action == "deduplicate_keys" {
		common.ApiSuccess(c, preview)
	} else if request.Action == "set_key_model_mapping" {
		for i, id := range updated.KeyEntryIDs {
			if strconv.FormatInt(id, 10) == request.KeyEntryID {
				scopeMode := updated.ChannelInfo.MultiKeyScopeModes[i]
				if scopeMode == "" {
					scopeMode = "all"
				}
				effectiveMapping, err := updated.GetModelMappingForKey(i)
				if err != nil {
					channelKeyManageError(c, err)
					return true
				}
				common.ApiSuccess(c, gin.H{"revision": updated.ChannelInfo.KeyEntryRevision, "key_entry_id": request.KeyEntryID,
					"rev": updated.KeyEntryRevisions[i], "model_mapping": updated.ChannelInfo.MultiKeyModelMappings[i],
					"model_mapping_mode": updated.ChannelInfo.MultiKeyModelMappingModes[i], "effective_model_mapping": effectiveMapping,
					"models": append([]string{}, updated.ChannelInfo.MultiKeyModels[i]...), "scope_mode": scopeMode,
					"channel_models": append([]string{}, normalizeModelNames(updated.GetModels())...)})
				return true
			}
		}
	} else if request.Action == "set_key_concurrency" {
		common.ApiSuccess(c, concurrencyResult)
	} else if request.Action == "set_key_routing" {
		common.ApiSuccess(c, routingResult)
	} else if request.Action == "set_key_name" {
		common.ApiSuccess(c, nameResult)
	} else if request.Action == "set_key_remark" {
		common.ApiSuccess(c, remarkResult)
	} else if request.Action == "set_key_protocol" {
		common.ApiSuccess(c, protocolResult)
	} else if request.Action == "set_key_models" {
		common.ApiSuccess(c, gin.H{"revision": updated.ChannelInfo.KeyEntryRevision, "channel_models": normalizeModelNames(updated.GetModels())})
	} else {
		common.ApiSuccess(c, gin.H{"revision": updated.ChannelInfo.KeyEntryRevision})
	}
	return true
}
